package rag

// 真实 sidecar + PG/pgvector 的端到端集成测试：设置 DOC_SHARE_TEST_PG_DSN（需已有 vector 列或可建表）
// 与 DOC_SHARE_TEST_EMBED_URL（OpenAI 兼容 /v1 地址）时运行，否则跳过。
// 与 TestPostgresSyncRetrieve 不同，本测试只创建并硬删除自己写的 e2e-embed-* 文档，可对共享库运行。
// 覆盖：写时 Enqueue → 真实向量化 → 同义改写（不含原词）召回 top1 → 软删清块。

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"doc-share/internal/config"
	"doc-share/internal/database"
	"doc-share/internal/llm"
	"doc-share/internal/model"
	"doc-share/internal/search"
)

func TestPostgresSidecarE2E(t *testing.T) {
	dsn := os.Getenv("DOC_SHARE_TEST_PG_DSN")
	base := os.Getenv("DOC_SHARE_TEST_EMBED_URL")
	if dsn == "" || base == "" {
		t.Skip("未设置 DOC_SHARE_TEST_PG_DSN / DOC_SHARE_TEST_EMBED_URL，跳过")
	}
	db, err := database.Open(&config.DatabaseConfig{Driver: "postgres", DSN: dsn, MaxOpenConn: 8, MaxIdleConn: 4})
	if err != nil {
		t.Fatalf("open pg: %v", err)
	}
	sqlDB, _ := db.DB()
	defer sqlDB.Close()

	emb := newLlmEmbedder(db, llm.Config{BaseURL: base, Model: "BAAI/bge-small-zh-v1.5"})
	if !emb.Configured() {
		t.Fatal("embedder 未配置")
	}
	ctx := context.Background()
	t0 := time.Now()
	v, err := emb.Embed(ctx, []string{"连通性测试"})
	if err != nil {
		t.Fatalf("embed: %v", err)
	}
	fmt.Printf("[e2e] embed ok: dim=%d ms=%d model=%s\n", len(v[0]), time.Since(t0).Milliseconds(), emb.Model())

	if err := ensureChunksTable(db); err != nil {
		t.Fatalf("ensure table: %v", err)
	}
	var typ string
	db.Raw("SELECT format_type(atttypid, atttypmod) FROM pg_attribute WHERE attrelid='doc_chunks'::regclass AND attname='embedding'").Scan(&typ)
	fmt.Printf("[e2e] embedding column: %s\n", typ)

	svc := search.New(config.SearchConfig{PGFTS: true}, db)
	s := &Syncer{
		db: db, cfg: config.SearchConfig{RAGWorkers: 2, RAGSyncMinutes: 1}, emb: emb, search: svc,
		queue: make(chan uint, queueCap), pend: map[uint]bool{}, stop: make(chan struct{}),
	}
	s.stopCtx, s.stopCancel = context.WithCancel(context.Background())
	defer s.Stop()

	ts := time.Now().Format("150405.000000")
	// 预清理：上次中断可能遗留
	db.Exec("DELETE FROM doc_chunks WHERE document_id IN (SELECT id FROM documents WHERE slug LIKE 'e2e-embed-%')")
	db.Unscoped().Where("slug LIKE 'e2e-embed-%'").Delete(&model.Document{})
	mk := func(i int, title, content string) *model.Document {
		d := &model.Document{Title: title, Slug: fmt.Sprintf("e2e-embed-%s-%d", ts, i), Type: model.DocTypeMarkdown, Content: content, OwnerID: 1}
		if err := db.Create(d).Error; err != nil {
			t.Fatalf("seed %s: %v", title, err)
		}
		return d
	}
	expense := mk(1, "E2E 员工报销流程", "差旅费用报销需要在出差结束后七个工作日内提交发票与行程单，由部门主管审批后交财务部打款；超过期限需书面说明原因，并经财务总监批准后方可受理。住宿标准按职级确定，一线以上城市每晚不超过六百元。")
	venv := mk(2, "E2E Python 虚拟环境", "使用 python -m venv .venv 创建虚拟环境，Windows 下执行 .venv\\Scripts\\activate 激活，macOS/Linux 下执行 source .venv/bin/activate；激活后用 pip install -r requirements.txt 安装依赖，退出用 deactivate。")
	pork := mk(3, "E2E 红烧肉菜谱", "五花肉切三厘米方块，冷水下锅焯水去腥；锅内少油放冰糖小火炒出糖色，下肉块翻炒上色，加生抽老抽料酒与热水，小火慢炖四十分钟后大火收汁。")
	docs := []*model.Document{expense, venv, pork}
	ids := []uint{expense.ID, venv.ID, pork.ID}
	t.Cleanup(func() {
		db.Exec("DELETE FROM doc_chunks WHERE document_id IN ?", ids)
		db.Unscoped().Delete(&model.Document{}, ids)
		fmt.Printf("[e2e] cleanup: removed docs %v and their chunks\n", ids)
	})

	// 写时投递 → worker → 真实 sidecar 向量化 → pgvector
	s.startWorkers()
	for _, d := range docs {
		s.Enqueue(d.ID)
	}
	deadline := time.Now().Add(60 * time.Second)
	for {
		var pending int64
		db.Raw("SELECT COUNT(*) FROM documents WHERE id IN ? AND id NOT IN (SELECT DISTINCT document_id FROM doc_chunks)", ids).Scan(&pending)
		if pending == 0 {
			break
		}
		if time.Now().After(deadline) {
			var n int64
			db.Raw("SELECT COUNT(*) FROM doc_chunks WHERE document_id IN ?", ids).Scan(&n)
			t.Fatalf("60s 内未全部向量化，已有块 %d", n)
		}
		time.Sleep(200 * time.Millisecond)
	}
	var n int64
	db.Raw("SELECT COUNT(*) FROM doc_chunks WHERE document_id IN ?", ids).Scan(&n)
	var m string
	db.Raw("SELECT embedding_model FROM doc_chunks WHERE document_id = ?", expense.ID).Limit(1).Scan(&m)
	fmt.Printf("[e2e] indexed: %d chunks for %d docs, model=%s\n", n, len(docs), m)

	// 本测试不跑全量 bootstrap（避免索引库内其他陈旧文档），直接按探测到的维度置就绪以便 Retrieve
	s.curDim = len(v[0])
	s.ready.Store(true)

	cases := []struct {
		q    string // 同义改写，不含正文关键原词
		want uint
	}{
		{"出差回来发票最晚什么时候交", expense.ID},
		{"怎么创建 venv 并安装依赖", venv.ID},
		{"糖色怎么炒", pork.ID},
	}
	pass := 0
	for _, c := range cases {
		p := search.DefaultParams()
		p.IsAdmin, p.Query = true, c.q
		hits, err := s.Retrieve(ctx, p, 3)
		if err != nil {
			t.Fatalf("retrieve %q: %v", c.q, err)
		}
		got := []string{}
		for _, h := range hits {
			got = append(got, fmt.Sprintf("%d:%s", h.DocumentID, h.Title))
		}
		ok := len(hits) > 0 && hits[0].DocumentID == c.want
		if ok {
			pass++
		}
		fmt.Printf("[e2e] query=%q top1=%v -> %s\n", c.q, got, map[bool]string{true: "HIT", false: "MISS"}[ok])
	}
	if pass != len(cases) {
		t.Fatalf("语义命中 %d/%d", pass, len(cases))
	}

	// 软删后清块
	if err := db.Delete(&model.Document{}, pork.ID).Error; err != nil {
		t.Fatalf("soft delete: %v", err)
	}
	s.Enqueue(pork.ID)
	deadline = time.Now().Add(30 * time.Second)
	for {
		db.Raw("SELECT COUNT(*) FROM doc_chunks WHERE document_id = ?", pork.ID).Scan(&n)
		if n == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("软删后 30s 内未清块")
		}
		time.Sleep(200 * time.Millisecond)
	}
	fmt.Printf("[e2e] soft-deleted doc %d: chunks cleared\n", pork.ID)
}
