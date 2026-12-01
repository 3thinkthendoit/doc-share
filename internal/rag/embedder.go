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
	source  string // 生效来源，仅供日志
	at      time.Time
}

// llmEmbedder 站点默认 llm_configs（is_default = true）的「向量模型」为第一来源，
// 其 embedding_base_url 可单独指向向量服务（留空则与对话接口共用地址与 Key）。
// 控制台未配置时回退到部署级兜底 fallback（DOC_SHARE_EMBED_*，Docker 内置 sidecar）。
// 读库结果缓存 embedCacheTTL：管理员改配置无需重启即生效（≤30s）。
type llmEmbedder struct {
	db       *gorm.DB
	fallback llm.Config // 部署级兜底；Model 为空 = 无兜底
	mu       sync.Mutex
	cache    embedCache
}

func newLlmEmbedder(db *gorm.DB, fallback llm.Config) *llmEmbedder {
	return &llmEmbedder{db: db, fallback: fallback}
}

// fallbackConfigured 兜底配置是否可用（地址与模型名都非空）
func fallbackConfigured(c llm.Config) bool {
	return strings.TrimSpace(c.Model) != "" && strings.TrimSpace(c.BaseURL) != ""
}

// load 读取默认 LLM 配置（带 TTL 缓存）；控制台未配置时回退部署级兜底；均无则 ok=false。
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
		if modelID = strings.TrimSpace(row.EmbeddingModel); modelID != "" {
			c.cfg = llm.EmbeddingConfig(row.BaseURL, row.APIKey, row.EmbeddingBaseURL, row.EmbeddingAPIKey)
			if strings.TrimSpace(c.cfg.BaseURL) != "" {
				c.modelID, c.ok, c.source = modelID, true, "控制台 LLM 配置"
			}
		}
	}
	if !c.ok && fallbackConfigured(e.fallback) {
		c.cfg, c.modelID, c.ok, c.source = e.fallback, strings.TrimSpace(e.fallback.Model), true, "部署级 DOC_SHARE_EMBED_* 配置"
	}
	e.cache = c
	return c.cfg, c.modelID, c.ok
}

func (e *llmEmbedder) Configured() bool { _, _, ok := e.load(); return ok }

func (e *llmEmbedder) Model() string {
	_, m, _ := e.load()
	return m
}

// Source 当前生效的配置来源，仅用于日志；未配置返回空。
func (e *llmEmbedder) Source() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.cache.source
}

func (e *llmEmbedder) Embed(ctx context.Context, texts []string) ([][]float32, error) {
	cfg, modelID, ok := e.load()
	if !ok {
		return nil, errNotConfigured
	}
	return cfg.Embed(ctx, modelID, texts)
}
