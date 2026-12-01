package rag

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"doc-share/internal/config"
	"doc-share/internal/database"
	"doc-share/internal/model"
	"doc-share/internal/search"
)

// fakeEmbedder 确定性假向量（4 维）：按关键词命中给维度赋权，不依赖上游即可验证整条向量链路。
type fakeEmbedder struct{ model string }

func (f *fakeEmbedder) Configured() bool { return true }
func (f *fakeEmbedder) Model() string    { return f.model }
func (f *fakeEmbedder) Embed(_ context.Context, texts []string) ([][]float32, error) {
	out := make([][]float32, len(texts))
	for i, t := range texts {
		v := []float32{0.01, 0.01, 0.01, 0.01}
		for j, kw := range []string{"向量", "检索", "菜谱"} {
			if strings.Contains(t, kw) {
				v[j] += 1
			}
		}
		out[i] = v
	}
	return out, nil
}

// TestPostgresSyncRetrieve PG 集成测试：设置 DOC_SHARE_TEST_PG_DSN（需 pgvector）时运行，否则跳过。
// 覆盖：建表 / 定型 vector(4) / HNSW、全量同步、写时 Enqueue、软删清块、模型切换重建、Retrieve 混合召回。
func TestPostgresSyncRetrieve(t *testing.T) {
	dsn := os.Getenv("DOC_SHARE_TEST_PG_DSN")
	if dsn == "" {
		t.Skip("未设置 DOC_SHARE_TEST_PG_DSN，跳过 PG 集成测试")
	}
	db, err := database.Open(&config.DatabaseConfig{Driver: "postgres", DSN: dsn, MaxOpenConn: 8, MaxIdleConn: 4})
	if err != nil {
		t.Fatalf("open pg: %v", err)
	}
	sqlDB, _ := db.DB()
	defer sqlDB.Close()
	t.Cleanup(func() {
		_ = db.Exec("DROP TABLE IF EXISTS doc_chunks").Error
		_ = db.Migrator().DropTable(&model.Document{})
	})
	if err := database.Migrate(db); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	_ = db.Exec("TRUNCATE TABLE documents").Error
	_ = db.Exec("DROP TABLE IF EXISTS doc_chunks").Error

	mk := func(title, content string) *model.Document {
		d := &model.Document{Title: title, Slug: "rag-" + strings.ToLower(title) + "-" + time.Now().Format("150405.000000"), Type: model.DocTypeMarkdown, Content: content, OwnerID: 1}
		if err := db.Create(d).Error; err != nil {
			t.Fatalf("seed %s: %v", title, err)
		}
		return d
	}
	vecDoc := mk("向量检索指南", strings.Repeat("向量检索与混合召回的说明。", 10))
	other := mk("烹饪菜谱", strings.Repeat("红烧肉的做法与步骤。", 10))
	htmlDoc := &model.Document{Title: "站点", Slug: "rag-html-" + time.Now().Format("150405.000000"), Type: "html", Content: `{"向量检索"}`, OwnerID: 1}
	if err := db.Create(htmlDoc).Error; err != nil {
		t.Fatalf("seed html: %v", err)
	}

	emb := &fakeEmbedder{model: "fake-embed"}
	svc := search.New(config.SearchConfig{PGFTS: true}, db)
	s := &Syncer{
		db: db, cfg: config.SearchConfig{RAGWorkers: 2, RAGSyncMinutes: 1}, emb: emb, search: svc,
		queue: make(chan uint, queueCap), pend: map[uint]bool{}, stop: make(chan struct{}),
	}
	// indexDoc 从 stopCtx 派生超时：手工构造时必须初始化，否则 WithTimeout(nil) panic
	s.stopCtx, s.stopCancel = context.WithCancel(context.Background())
	defer s.Stop()
	if err := ensureChunksTable(db); err != nil {
		t.Fatalf("ensure table: %v", err)
	}
	if err := s.bootstrap(); err != nil {
		t.Fatalf("bootstrap: %v", err)
	}
	if err := s.scan(time.Time{}); err != nil {
		t.Fatalf("scan: %v", err)
	}
	s.markReady()
	if !s.Ready() {
		t.Fatal("全量同步后应就绪")
	}
	var typ string
	db.Raw("SELECT format_type(atttypid, atttypmod) FROM pg_attribute WHERE attrelid='doc_chunks'::regclass AND attname='embedding'").Scan(&typ)
	if typ != "vector(4)" {
		t.Fatalf("embedding 列应定型为 vector(4): %s", typ)
	}
	var n int64
	db.Raw("SELECT COUNT(*) FROM doc_chunks WHERE document_id = ?", htmlDoc.ID).Scan(&n)
	if n != 0 {
		t.Fatal("html 文档不应向量化")
	}

	// 写时投递：worker 消费
	s.startWorkers()
	late := mk("补充向量笔记", strings.Repeat("向量检索补充内容，足够长以便成块。", 10))
	s.Enqueue(late.ID)
	deadline := time.Now().Add(10 * time.Second)
	for {
		db.Raw("SELECT COUNT(*) FROM doc_chunks WHERE document_id = ?", late.ID).Scan(&n)
		if n > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("Enqueue 后 10s 内未向量化")
		}
		time.Sleep(100 * time.Millisecond)
	}

	// 混合召回：查询「向量检索」应首推 vecDoc；每篇只返回一个片段
	p := search.DefaultParams()
	p.IsAdmin, p.Query = true, "向量检索"
	hits, err := s.Retrieve(context.Background(), p, 5)
	if err != nil {
		t.Fatalf("retrieve: %v", err)
	}
	if len(hits) == 0 || hits[0].DocumentID != vecDoc.ID {
		t.Fatalf("首条应为 vecDoc: %+v", hits)
	}
	seen := map[uint]bool{}
	for _, h := range hits {
		if seen[h.DocumentID] {
			t.Fatalf("文档 %d 重复出现", h.DocumentID)
		}
		seen[h.DocumentID] = true
		if h.Snippet == "" && h.DocumentID != other.ID {
			t.Fatalf("应带片段: %+v", h)
		}
	}

	// 软删：投递后清块
	if err := db.Delete(&model.Document{}, other.ID).Error; err != nil {
		t.Fatalf("soft delete: %v", err)
	}
	s.Enqueue(other.ID)
	deadline = time.Now().Add(10 * time.Second)
	for {
		db.Raw("SELECT COUNT(*) FROM doc_chunks WHERE document_id = ?", other.ID).Scan(&n)
		if n == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("软删后应清块")
		}
		time.Sleep(100 * time.Millisecond)
	}

	// 模型切换：bootstrap 检测到旧模型即清空，等待全量重建
	emb.model = "fake-embed-v2"
	if err := s.bootstrap(); err != nil {
		t.Fatalf("bootstrap after model change: %v", err)
	}
	db.Raw("SELECT COUNT(*) FROM doc_chunks").Scan(&n)
	if n != 0 {
		t.Fatalf("模型切换应清空旧向量: %d", n)
	}
}
