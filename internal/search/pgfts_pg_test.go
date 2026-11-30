package search

import (
	"os"
	"testing"
	"time"

	"doc-share/internal/config"
	"doc-share/internal/database"
	"doc-share/internal/model"

	"gorm.io/gorm"
)

// TestPostgresFullText PG 集成测试：设置 DOC_SHARE_TEST_PG_DSN（需可丢弃的库、zhparser 扩展）时运行，否则跳过。
// 覆盖：触发器写时维护、仅索引 markdown 正文、title ILIKE 兜底、权限范围、软删排除、空查询降级。
func TestPostgresFullText(t *testing.T) {
	dsn := os.Getenv("DOC_SHARE_TEST_PG_DSN")
	if dsn == "" {
		t.Skip("未设置 DOC_SHARE_TEST_PG_DSN，跳过 PG 集成测试")
	}
	cfg := &config.DatabaseConfig{Driver: "postgres", DSN: dsn, MaxOpenConn: 8, MaxIdleConn: 4}
	db, err := database.Open(cfg)
	if err != nil {
		t.Fatalf("open pg: %v", err)
	}
	sqlDB, _ := db.DB()
	defer sqlDB.Close()
	t.Cleanup(func() {
		_ = db.Migrator().DropTable(&model.Document{})
	})
	if err := database.Migrate(db); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	// 清空残留数据（含软删行）并重置序列；content_tsv 列与触发器随表保留，由 Start 幂等重建
	if err := db.Exec("TRUNCATE TABLE documents").Error; err != nil {
		t.Fatalf("truncate: %v", err)
	}

	docA := &model.Document{Title: "检索手册", Slug: "fts-a", Type: model.DocTypeMarkdown, Content: "知识库检索引擎使用向量召回与倒数排名融合", OwnerID: 1}
	docB := &model.Document{Title: "烹饪菜谱", Slug: "fts-b", Type: model.DocTypeMarkdown, Content: "完全无关的内容：红烧肉的做法", OwnerID: 1}
	docC := &model.Document{Title: "站点入口", Slug: "fts-c", Type: "html", Content: `{"pages":[{"body":"知识库向量召回"}]}`, OwnerID: 1}
	docD := &model.Document{Title: "已删除的向量笔记", Slug: "fts-d", Type: model.DocTypeMarkdown, Content: "向量召回", OwnerID: 1}
	docD.DeletedAt = gorm.DeletedAt{Time: time.Now(), Valid: true}
	for _, d := range []*model.Document{docA, docB, docC, docD} {
		if err := db.Create(d).Error; err != nil {
			t.Fatalf("seed %s: %v", d.Slug, err)
		}
	}

	svc := New(config.SearchConfig{PGFTS: true}, db)
	if !svc.PGFTSEnabled() {
		t.Fatal("PG 下应启用全文后端")
	}
	if svc.PGFTSReady() {
		t.Fatal("未 Start 前不应就绪")
	}
	go svc.fts.Start()
	deadline := time.Now().Add(20 * time.Second)
	for !svc.PGFTSReady() {
		if time.Now().After(deadline) {
			t.Fatal("全文后端 20s 内未就绪")
		}
		time.Sleep(100 * time.Millisecond)
	}

	all := DefaultParams()
	all.IsAdmin = true
	// 1. 正文任意词命中：只有 markdown 的 docA；html 的 docC 不索引正文，标题也不含该词；软删的 docD 排除
	p := all
	p.Query = "向量"
	if ids, err := svc.Page(p); err != nil || len(ids) != 1 || ids[0] != docA.ID {
		t.Fatalf("正文命中应只有 docA: ids=%v err=%v", ids, err)
	}
	if n, err := svc.Count(p); err != nil || n != 1 {
		t.Fatalf("Count 应为 1: n=%d err=%v", n, err)
	}
	// 2. 非 markdown 文档靠标题 ILIKE 命中
	p.Query = "菜谱"
	if ids, _ := svc.Page(p); len(ids) != 1 || ids[0] != docB.ID {
		t.Fatalf("标题命中应只有 docB: ids=%v", ids)
	}
	// 3. 权限：非 owner 看不到
	p.Query = "向量"
	p.IsAdmin = false
	p.UserID = 999
	if n, _ := svc.Count(p); n != 0 {
		t.Fatalf("越权可见 %d 条", n)
	}
	// 4. 空查询不走全文，由基础查询接管
	p = all
	if ids, _ := svc.ftsPage(p); ids != nil {
		t.Fatal("空查询 ftsPage 应返回 nil")
	}
	// 5. 触发器写时维护：更新正文后立即可搜
	if err := db.Model(&model.Document{}).Where("id = ?", docB.ID).Update("content", "后来补充了向量召回的说明").Error; err != nil {
		t.Fatalf("update: %v", err)
	}
	p.Query = "向量"
	if n, _ := svc.Count(p); n != 2 {
		t.Fatalf("更新后应命中 docA/docB 共 2 条，实际 %d", n)
	}
	// 6. FTSIDs 供 RAG 复用，返回相关度序 topK
	if ids, err := svc.FTSIDs(p, 1); err != nil || len(ids) != 1 {
		t.Fatalf("FTSIDs topK=1 应返回 1 条: ids=%v err=%v", ids, err)
	}
}
