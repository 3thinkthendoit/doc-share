package rag

import (
	"context"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"doc-share/internal/model"
)

// TestLlmEmbedderCache 验证配置缓存：未配置→已配置在 TTL 内可感知（首次读库），
// TTL 内重复调用不再查库（修改行后结果不变），TTL 过期后读取新值。
func TestLlmEmbedderCache(t *testing.T) {
	db, err := gorm.Open(sqlite.Open("file::memory:?cache=private"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if err := db.AutoMigrate(&model.LLMConfig{}); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	e := newLlmEmbedder(db)
	if e.Configured() || e.Model() != "" {
		t.Fatal("无默认配置时不应 Configured")
	}
	if _, err := e.Embed(context.Background(), []string{"x"}); err != errNotConfigured {
		t.Fatalf("未配置应返回 errNotConfigured，实际 %v", err)
	}

	// 未配置的结果也被缓存：刚插入配置在 TTL 内仍不可见
	row := model.LLMConfig{Name: "n", BaseURL: "https://x", Model: "m", EmbeddingModel: "text-embedding-3-small", IsDefault: true}
	if err := db.Create(&row).Error; err != nil {
		t.Fatalf("seed: %v", err)
	}
	if e.Configured() {
		t.Fatal("TTL 内不应刷新缓存")
	}

	e.cache.at = time.Now().Add(-embedCacheTTL - time.Second) // 模拟过期
	if !e.Configured() || e.Model() != "text-embedding-3-small" {
		t.Fatalf("过期后应读到配置: ok=%v model=%q", e.Configured(), e.Model())
	}

	// TTL 内改库不感知；过期后感知
	if err := db.Model(&model.LLMConfig{}).Where("id = ?", row.ID).Update("embedding_model", "other").Error; err != nil {
		t.Fatalf("update: %v", err)
	}
	if e.Model() != "text-embedding-3-small" {
		t.Fatal("TTL 内应命中缓存")
	}
	e.cache.at = time.Now().Add(-embedCacheTTL - time.Second)
	if e.Model() != "other" {
		t.Fatalf("过期后应读到新模型，实际 %q", e.Model())
	}

	// 清空 embedding_model → 回到未配置
	db.Model(&model.LLMConfig{}).Where("id = ?", row.ID).Update("embedding_model", "")
	e.cache.at = time.Now().Add(-embedCacheTTL - time.Second)
	if e.Configured() {
		t.Fatal("清空向量模型后不应 Configured")
	}
}

// TestSyncerStopWithoutRun 未调用 Run 时 Stop 不应阻塞（之前会 wg.Wait 永久挂起）。
func TestSyncerStopWithoutRun(t *testing.T) {
	s := &Syncer{stop: make(chan struct{}), queue: make(chan uint, 1)}
	s.stopCtx, s.stopCancel = context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		s.Stop()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Stop 在未 Run 时不应阻塞")
	}
}
