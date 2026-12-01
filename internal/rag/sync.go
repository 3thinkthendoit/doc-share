package rag

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"doc-share/internal/config"
	"doc-share/internal/database"
	"doc-share/internal/llm"
	"doc-share/internal/model"
	"doc-share/internal/search"

	"github.com/pgvector/pgvector-go"
	"gorm.io/gorm"
)

// queueCap 写时投递队列上限。超出即丢弃，由定时增量兜底，绝不阻塞请求。
const queueCap = 1024

// scanBatch 全量 / 增量扫描时每批读取的文档数
const scanBatch = 100

// Embedder 向量化提供方。
type Embedder interface {
	// Configured 是否已配置（未配置时同步器等待，不报错）
	Configured() bool
	// Model 当前 embedding 模型标识，写入 doc_chunks.embedding_model
	Model() string
	Embed(ctx context.Context, texts []string) ([][]float32, error)
}

// Syncer 文档向量化同步器：写时投递 → 有界队列 → 固定 worker 消费；启动全量 + 定时增量兜底。
type Syncer struct {
	db     *gorm.DB
	cfg    config.SearchConfig
	emb    Embedder
	search *search.Service // 混合召回的全文腿

	queue chan uint
	mu    sync.Mutex
	pend  map[uint]bool // true = 已在队列中等待；false = 正在处理

	ready     atomic.Bool
	curDim    int
	lastSync  atomic.Value // time.Time：上次扫描水位
	forceFull atomic.Bool  // bootstrap 刚清空过向量：下一轮必须全量而非增量

	stop       chan struct{}
	stopOnce   sync.Once
	wg         sync.WaitGroup
	running    atomic.Bool // Run 已启动：Stop 只在此时等待，避免未启动时 Wait 永久阻塞
	stopCtx    context.Context
	stopCancel context.CancelFunc // 让进行中的 embedding 请求随 Stop 立即取消
}

// New 构造同步器。非 PostgreSQL 时返回 nil（调用方判空即可）。
func New(cfg *config.Config, db *gorm.DB, svc *search.Service) *Syncer {
	if cfg == nil || db == nil || !database.IsPostgres(db) {
		return nil
	}
	s := &Syncer{
		db:  db,
		cfg: cfg.Search,
		emb: newLlmEmbedder(db, llm.Config{
			BaseURL: cfg.Search.EmbeddingBaseURL,
			APIKey:  cfg.Search.EmbeddingAPIKey,
			Model:   cfg.Search.EmbeddingModel,
		}),
		search: svc,
		queue:  make(chan uint, queueCap),
		pend:   map[uint]bool{},
		stop:   make(chan struct{}),
	}
	s.stopCtx, s.stopCancel = context.WithCancel(context.Background())
	return s
}

// Enabled 是否可尝试启动（已构造即表示 PG 环境）；Ready 表示已完成首轮全量同步，可接管查询。
func (s *Syncer) Enabled() bool { return s != nil }
func (s *Syncer) Ready() bool   { return s != nil && s.ready.Load() }

// ragLockKey 为 pg_advisory_xact_lock 的键空间基址，与文档 ID 相加避免与其他业务冲突。
const ragLockKey = int64(0x446f6353) // "DocS"

// Enqueue 写时投递。非阻塞：队列满直接丢弃，由增量同步兜底。
// 处理期间再次投递会重新入队，保证最后一次变更总能被索引到。
func (s *Syncer) Enqueue(docID uint) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.pend[docID] {
		return // 已在队列中
	}
	s.pend[docID] = true
	select {
	case s.queue <- docID:
	default:
		delete(s.pend, docID) // 队列满，放弃本次投递
	}
}

func (s *Syncer) worker() {
	defer s.wg.Done()
	for {
		select {
		case <-s.stop:
			return
		case id := <-s.queue:
			s.mu.Lock()
			s.pend[id] = false // 进入处理态：此期间的再次投递会重新入队
			s.mu.Unlock()
			if s.emb.Configured() {
				if err := s.indexDoc(s.stopCtx, id); err != nil {
					if s.stopCtx.Err() != nil {
						return // 正在停机：不再重试
					}
					log.Printf("[rag] 向量化文档 %d 失败（将由增量同步重试）: %v", id, err)
				}
			}
			s.mu.Lock()
			delete(s.pend, id)
			s.mu.Unlock()
		}
	}
}

// Run 启动同步器。应在 goroutine 中运行，永不阻塞启动：
// 建表 → 等待 embedding 配置 → 探测维度并定型列 / 建 HNSW → 全量 → 就绪 → 定时增量。
func Run(s *Syncer) {
	if s == nil {
		return
	}
	s.running.Store(true)
	s.wg.Add(1)
	defer s.wg.Done()
	if err := ensureChunksTable(s.db); err != nil {
		log.Printf("[rag] 建表失败，RAG 关闭: %v", err)
		return
	}
	s.startWorkers()
	loggedWait := false
	for !s.emb.Configured() {
		if !loggedWait {
			log.Printf("[rag] 未配置向量模型，RAG 暂未启用。启用方式：控制台 → LLM 配置为默认配置填写「向量模型」，" +
				"或设置 DOC_SHARE_EMBED_BASE_URL + DOC_SHARE_EMBED_MODEL（Docker 镜像默认内置 sidecar，配置后 ≤30s 自动开始）")
			loggedWait = true
		}
		select {
		case <-s.stop:
			return
		case <-time.After(30 * time.Second):
		}
	}
	minutes := s.cfg.RAGSyncMinutes
	if minutes <= 0 {
		minutes = 5
	}
	t := time.NewTicker(time.Duration(minutes) * time.Minute)
	defer t.Stop()

	// 首次全量：失败不退出，按退避快速重试直到就绪——内置 sidecar 冷启动时应用往往先于向量服务就绪，
	// 等满一个同步周期（默认 5 分钟）会让语义检索在每次重启后都缺席；就绪后的失败才交给定时轮兜底
	for attempt := 1; ; attempt++ {
		err := s.bootstrap()
		if err == nil {
			err = s.scan(time.Time{})
		}
		if err == nil {
			s.markReady()
			log.Printf("[rag] RAG 已就绪：embedding=%s 维度=%d", s.emb.Model(), s.curDim)
			break
		}
		delay := s.retryDelay(attempt)
		log.Printf("[rag] 初始化向量索引失败（%s 后重试）: %v", delay, err)
		select {
		case <-s.stop:
			return
		case <-time.After(delay):
		}
	}

	for {
		select {
		case <-s.stop:
			return
		case <-t.C:
			if !s.emb.Configured() {
				s.ready.Store(false) // 配置被删：暂停查询，等待重新配置
				continue
			}
			if err := s.bootstrap(); err != nil {
				log.Printf("[rag] 校正向量索引失败（暂停）: %v", err)
				s.ready.Store(false)
				continue
			}
			// 留 1 分钟余量，覆盖事务提交时刻与 updated_at 的时钟偏差。
			// 未就绪（含模型切换刚清空、上游曾失败）时必须扫全部陈旧文档：增量水位会把失败过的文档永远跳过
			since := time.Time{}
			if s.ready.Load() && !s.forceFull.Swap(false) {
				last, _ := s.lastSync.Load().(time.Time)
				since = last.Add(-time.Minute)
			}
			if err := s.scan(since); err != nil {
				log.Printf("[rag] 同步失败: %v", err)
				s.ready.Store(false)
				continue
			}
			s.markReady()
		}
	}
}

// retryInitial 首次就绪前失败后的首次重试间隔；逐次翻倍，封顶为同步周期。
// 配置错误时日志按 15s/30s/60s… 递增退避，不会无限刷屏。
const retryInitial = 15 * time.Second

// retryDelay 第 attempt 次（从 1 起）失败后的等待时长。
func (s *Syncer) retryDelay(attempt int) time.Duration {
	maxDelay := time.Duration(s.cfg.RAGSyncMinutes) * time.Minute
	if s.cfg.RAGSyncMinutes <= 0 {
		maxDelay = 5 * time.Minute
	}
	d := retryInitial
	for i := 1; i < attempt && d < maxDelay; i++ {
		d *= 2
	}
	if d > maxDelay {
		return maxDelay
	}
	return d
}

// markReady 只在「无陈旧文档」时置位就绪，避免半量结果接管查询。
func (s *Syncer) markReady() {
	s.lastSync.Store(time.Now())
	n, err := countStale(s.db, s.emb.Model(), s.curDim)
	if err != nil {
		log.Printf("[rag] 统计陈旧文档失败: %v", err)
		s.ready.Store(false)
		return
	}
	if n > 0 {
		log.Printf("[rag] 仍有 %d 篇文档待向量化（上游失败或未配置），RAG 暂未就绪", n)
		s.ready.Store(false)
		return
	}
	s.ready.Store(true)
}

// bootstrap 探测向量维度、定型 embedding 列并建索引；检测模型 / 维度切换则清空旧向量。
func (s *Syncer) bootstrap() error {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	vecs, err := s.emb.Embed(ctx, []string{"dimension probe"})
	if err != nil {
		return fmt.Errorf("探测向量维度: %w", err)
	}
	if len(vecs) == 0 || len(vecs[0]) == 0 {
		return errors.New("上游返回空向量")
	}
	dim := len(vecs[0])
	if s.curDim != 0 && s.curDim != dim {
		log.Printf("[rag] 向量维度由 %d 变为 %d，将全量重建", s.curDim, dim)
	}
	s.curDim = dim
	cleared, err := ensureEmbeddingDim(s.db, dim)
	if err != nil {
		return err
	}
	if cleared {
		log.Printf("[rag] embedding 列已定型为 vector(%d)，旧向量已清空", dim)
		s.forceFull.Store(true)
	}
	// 维度未变但模型变了：向量空间不同，同样必须重建
	configs, err := vectorConfigs(s.db)
	if err != nil {
		return err
	}
	for c := range configs {
		if c[0] != s.emb.Model() || c[1] != dim {
			if err := s.db.Exec("DELETE FROM doc_chunks").Error; err != nil {
				return err
			}
			log.Printf("[rag] 检测到 embedding 模型变化，已清空旧向量，将全量重建")
			s.forceFull.Store(true)
			break
		}
	}
	return nil
}

// scan 按游标分批处理陈旧文档：since 零值即全量，否则只看 updated_at > since。
// 用游标而非「重复查前 N 条」，失败文档不会让同一轮扫描反复命中。
func (s *Syncer) scan(since time.Time) error {
	var after uint
	for {
		// 停机：立即返回，未处理完的文档由下次启动的全量扫描补齐
		select {
		case <-s.stop:
			return nil
		default:
		}
		var ids []uint
		var err error
		if since.IsZero() {
			ids, err = staleDocIDs(s.db, nil, after, scanBatch)
		} else {
			ids, err = staleDocIDs(s.db, since, after, scanBatch)
		}
		if err != nil {
			return err
		}
		for _, id := range ids {
			if err := s.indexDoc(s.stopCtx, id); err != nil {
				if s.stopCtx.Err() != nil {
					return nil
				}
				log.Printf("[rag] 向量化文档 %d 失败（将由增量同步重试）: %v", id, err)
			}
		}
		if len(ids) < scanBatch {
			return nil
		}
		after = ids[len(ids)-1]
	}
}

func (s *Syncer) startWorkers() {
	n := s.cfg.RAGWorkers
	if n <= 0 {
		n = 4
	}
	for i := 0; i < n; i++ {
		s.wg.Add(1)
		go s.worker()
	}
}

// Stop 关闭 worker 与定时器，并等待 Run 与 worker 退出（测试 / 优雅退出用）。
// 进行中的 embedding 请求随 stopCtx 立即取消；最多等待 stopTimeout，避免拖住进程退出。
const stopTimeout = 10 * time.Second

func (s *Syncer) Stop() {
	if s == nil {
		return
	}
	s.stopOnce.Do(func() {
		close(s.stop)
		if s.stopCancel != nil { // 测试可能手工构造 Syncer 而不经 New
			s.stopCancel()
		}
	})
	if !s.running.Load() {
		return
	}
	done := make(chan struct{})
	go func() {
		s.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(stopTimeout):
		log.Printf("[rag] Stop 等待 %s 仍未退出，放弃等待", stopTimeout)
	}
}

// indexDoc 对单篇文档分块并向量化，原子替换其全部块。
// 硬删 / 软删 / 非 markdown / 空正文 → 仅清理旧块。
func (s *Syncer) indexDoc(ctx context.Context, id uint) error {
	var doc model.Document
	err := s.db.Unscoped().First(&doc, id).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return dropChunks(s.db, id)
	}
	if err != nil {
		return err
	}
	if doc.DeletedAt.Valid || doc.Type != model.DocTypeMarkdown || strings.TrimSpace(doc.Content) == "" {
		return dropChunks(s.db, id)
	}
	chunks := ChunkMarkdown("# " + strings.TrimSpace(doc.Title) + "\n\n" + doc.Content)
	if len(chunks) == 0 {
		return dropChunks(s.db, id)
	}
	texts := make([]string, len(chunks))
	for i, c := range chunks {
		texts[i] = c.Text
	}
	vecs, err := s.emb.Embed(ctx, texts)
	if err != nil {
		return err
	}
	if len(vecs) != len(chunks) {
		return fmt.Errorf("向量数量 %d 与分块数 %d 不一致", len(vecs), len(chunks))
	}
	dim := len(vecs[0])
	for _, v := range vecs {
		if len(v) != dim || dim == 0 {
			return fmt.Errorf("向量维度不一致或为空")
		}
	}
	// 同一篇文档可能被写时队列与定时扫描同时处理：按文档 ID 加事务级咨询锁，
	// 避免「两个事务都 DELETE 不到旧块 → 各插一份」造成重复块
	return s.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec("SELECT pg_advisory_xact_lock(?)", ragLockKey+int64(id)).Error; err != nil {
			return err
		}
		if err := dropChunks(tx, id); err != nil {
			return err
		}
		for i, c := range chunks {
			v := pgvector.NewVector(vecs[i])
			if err := insertChunk(tx, c, id, doc.ContentVersion, s.emb.Model(), dim, v.String()); err != nil {
				return err
			}
		}
		return nil
	})
}
