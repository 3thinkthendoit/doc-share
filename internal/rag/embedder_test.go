package rag

import (
	"context"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"doc-share/internal/config"
	"doc-share/internal/llm"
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
	e := newLlmEmbedder(db, llm.Config{})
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

// TestLlmEmbedderFallbackAndSeparateBaseURL 验证向量配置的优先级与地址解析：
//   - 控制台未配置 → 部署级兜底（DOC_SHARE_EMBED_*）生效
//   - 控制台配置了向量模型 → 以控制台为准，兜底被忽略
//   - 控制台填了 embedding_base_url → 请求发往该地址，Key 取 embedding_api_key（为空回退对话 Key）
//   - 控制台未填 embedding_base_url → 与对话接口共用地址与 Key（存量行为）
//   - 控制台清空向量模型 → 回退到兜底
func TestLlmEmbedderFallbackAndSeparateBaseURL(t *testing.T) {
	db, err := gorm.Open(sqlite.Open("file::memory:?cache=private"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if err := db.AutoMigrate(&model.LLMConfig{}); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	fallback := llm.Config{BaseURL: "http://embed:8000/v1", APIKey: "sidecar", Model: "BAAI/bge-small-zh-v1.5"}
	e := newLlmEmbedder(db, fallback)
	expire := func() { e.cache.at = time.Now().Add(-embedCacheTTL - time.Second) }

	// 1. 控制台无默认配置 → 兜底生效
	if !e.Configured() || e.Model() != "BAAI/bge-small-zh-v1.5" {
		t.Fatalf("无控制台配置时应使用兜底: ok=%v model=%q", e.Configured(), e.Model())
	}
	if cfg, _, _ := e.load(); cfg.BaseURL != fallback.BaseURL || cfg.APIKey != "sidecar" {
		t.Fatalf("兜底地址/Key 应原样使用，实际 %+v", cfg)
	}
	if e.Source() == "" {
		t.Fatal("生效来源不应为空（供日志）")
	}

	// 2. 控制台配置向量模型但未单独填向量地址 → 共用对话地址与 Key，兜底被忽略
	row := model.LLMConfig{Name: "n", BaseURL: "https://chat.example/v1", APIKey: "chat-key", Model: "gpt", EmbeddingModel: "text-embedding-3-small", IsDefault: true}
	if err := db.Create(&row).Error; err != nil {
		t.Fatalf("seed: %v", err)
	}
	expire()
	cfg, modelID, ok := e.load()
	if !ok || modelID != "text-embedding-3-small" {
		t.Fatalf("控制台配置应优先: ok=%v model=%q", ok, modelID)
	}
	if cfg.BaseURL != "https://chat.example/v1" || cfg.APIKey != "chat-key" {
		t.Fatalf("未填向量地址时应共用对话地址与 Key，实际 %+v", cfg)
	}

	// 3. 单独填向量地址 → 请求发往该地址，Key 取向量 Key
	if err := db.Model(&model.LLMConfig{}).Where("id = ?", row.ID).Updates(map[string]any{
		"embedding_base_url": " http://embed:8000/v1 ", "embedding_api_key": "emb-key",
	}).Error; err != nil {
		t.Fatalf("update: %v", err)
	}
	expire()
	if cfg, _, _ = e.load(); cfg.BaseURL != "http://embed:8000/v1" || cfg.APIKey != "emb-key" {
		t.Fatalf("应使用向量地址与向量 Key，实际 %+v", cfg)
	}

	// 4. 向量 Key 清空 → 回退对话 Key
	if err := db.Model(&model.LLMConfig{}).Where("id = ?", row.ID).Update("embedding_api_key", "").Error; err != nil {
		t.Fatalf("update: %v", err)
	}
	expire()
	if cfg, _, _ = e.load(); cfg.BaseURL != "http://embed:8000/v1" || cfg.APIKey != "chat-key" {
		t.Fatalf("向量 Key 为空应回退对话 Key，实际 %+v", cfg)
	}

	// 5. 清空向量模型 → 回退兜底
	if err := db.Model(&model.LLMConfig{}).Where("id = ?", row.ID).Update("embedding_model", "").Error; err != nil {
		t.Fatalf("update: %v", err)
	}
	expire()
	if !e.Configured() || e.Model() != "BAAI/bge-small-zh-v1.5" {
		t.Fatalf("清空向量模型后应回退兜底: ok=%v model=%q", e.Configured(), e.Model())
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

// TestSyncerRetryDelay 首次就绪前的重试退避：15s 起逐次翻倍，封顶为同步周期（内置 sidecar 冷启动不应等满 5 分钟）。
func TestSyncerRetryDelay(t *testing.T) {
	s := &Syncer{cfg: config.SearchConfig{RAGSyncMinutes: 1}}
	want := []time.Duration{15 * time.Second, 30 * time.Second, time.Minute, time.Minute}
	for i, w := range want {
		if got := s.retryDelay(i + 1); got != w {
			t.Fatalf("第 %d 次失败后应等待 %s，实际 %s", i+1, w, got)
		}
	}
	// 周期非法 → 封顶 5 分钟；极大 attempt 不得溢出为负数
	s.cfg.RAGSyncMinutes = 0
	if got := s.retryDelay(200); got != 5*time.Minute || got <= 0 {
		t.Fatalf("封顶应为 5 分钟且不溢出，实际 %s", got)
	}
}
