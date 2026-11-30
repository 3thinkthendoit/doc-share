package rag

import (
	"context"
	"strings"
	"sync"
	"time"

	"doc-share/internal/llm"
	"doc-share/internal/model"

	"gorm.io/gorm"
)

// embedCacheTTL 默认 LLM 配置的缓存时长：索引一篇文档要读 3 次配置（Configured/Model/Embed），
// 定时扫描上千篇时就是数千次单行查询。缓存后管理员改配置最多 30s 生效，
// 模型 / 维度切换仍由 Syncer.bootstrap 在每轮同步前检测并全量重建。
const embedCacheTTL = 30 * time.Second

type embedCache struct {
	cfg     llm.Config
	modelID string
	ok      bool
	at      time.Time
}

// llmEmbedder 以站点默认 llm_configs（is_default = true）的 embedding_model 作为唯一 embedding 来源。
// 读库结果缓存 embedCacheTTL：管理员改配置无需重启即生效（≤30s）。
type llmEmbedder struct {
	db    *gorm.DB
	mu    sync.Mutex
	cache embedCache
}

func newLlmEmbedder(db *gorm.DB) *llmEmbedder { return &llmEmbedder{db: db} }

// load 读取默认 LLM 配置（带 TTL 缓存）；未配置返回 ok=false。
// 「未配置」同样缓存：避免 RAG 等待配置期间每 30s 轮询之外的额外查询。
func (e *llmEmbedder) load() (cfg llm.Config, modelID string, ok bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if time.Since(e.cache.at) < embedCacheTTL {
		return e.cache.cfg, e.cache.modelID, e.cache.ok
	}
	var row model.LLMConfig
	c := embedCache{at: time.Now()}
	if err := e.db.Where("is_default = ?", true).Order("id ASC").First(&row).Error; err == nil {
		modelID = strings.TrimSpace(row.EmbeddingModel)
		c.cfg = llm.Config{BaseURL: strings.TrimSpace(row.BaseURL), APIKey: row.APIKey}
		if modelID != "" && strings.TrimSpace(c.cfg.BaseURL) != "" {
			c.modelID, c.ok = modelID, true
		}
	}
	e.cache = c
	return c.cfg, c.modelID, c.ok
}

func (e *llmEmbedder) Configured() bool { _, _, ok := e.load(); return ok }

func (e *llmEmbedder) Model() string {
	_, m, _ := e.load()
	return m
}

func (e *llmEmbedder) Embed(ctx context.Context, texts []string) ([][]float32, error) {
	cfg, modelID, ok := e.load()
	if !ok {
		return nil, errNotConfigured
	}
	return cfg.Embed(ctx, modelID, texts)
}
