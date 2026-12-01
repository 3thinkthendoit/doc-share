package llm

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// MaxEmbedBatch 单次 /embeddings 请求的最多文本条数（主流服务上限 16～2048，取保守值）
const MaxEmbedBatch = 16

// embedTimeout 单次 embedding 请求的最长等待
const embedTimeout = 60 * time.Second

type embedRequest struct {
	Model string   `json:"model"`
	Input []string `json:"input"`
}

type embedItem struct {
	Embedding []float64 `json:"embedding"`
	Index     int       `json:"index"`
}

type embedResponse struct {
	Data  []embedItem `json:"data"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error"`
}

// EmbeddingConfig 组装向量模型请求配置。
// 向量服务可与对话服务分离：embeddingBaseURL 非空时优先（API Key 取 embeddingAPIKey，
// 为空则回退对话 Key）；未单独配置时与对话共用地址与 Key，兼容存量配置。
func EmbeddingConfig(chatBaseURL, chatAPIKey, embeddingBaseURL, embeddingAPIKey string) Config {
	if strings.TrimSpace(embeddingBaseURL) == "" {
		return Config{BaseURL: chatBaseURL, APIKey: chatAPIKey}
	}
	apiKey := strings.TrimSpace(embeddingAPIKey)
	if apiKey == "" {
		apiKey = chatAPIKey
	}
	return Config{BaseURL: strings.TrimSpace(embeddingBaseURL), APIKey: apiKey}
}

// Embed 调用 OpenAI 兼容的 POST /embeddings，把 texts 向量化；返回顺序与输入一致。
// 自动按 MaxEmbedBatch 分批；上游返回维度不一致时直接报错（不同维度向量混存会导致检索报错）。
// 不记录响应体与 API Key。
func (c Config) Embed(ctx context.Context, model string, texts []string) ([][]float32, error) {
	model = strings.TrimSpace(model)
	if strings.TrimSpace(c.BaseURL) == "" || model == "" {
		return nil, fmt.Errorf("embedding 配置不完整（base_url / embedding_model）")
	}
	if len(texts) == 0 {
		return nil, nil
	}
	out := make([][]float32, 0, len(texts))
	dim := 0
	for start := 0; start < len(texts); start += MaxEmbedBatch {
		end := start + MaxEmbedBatch
		if end > len(texts) {
			end = len(texts)
		}
		batch, err := c.embedBatch(ctx, model, texts[start:end])
		if err != nil {
			return nil, err
		}
		for _, v := range batch {
			if dim == 0 {
				dim = len(v)
			} else if len(v) != dim {
				return nil, fmt.Errorf("上游返回的向量维度不一致（%d 与 %d）", dim, len(v))
			}
		}
		out = append(out, batch...)
	}
	return out, nil
}

func (c Config) embedBatch(ctx context.Context, model string, texts []string) ([][]float32, error) {
	ctx, cancel := context.WithTimeout(ctx, embedTimeout)
	defer cancel()
	buf, err := json.Marshal(embedRequest{Model: model, Input: texts})
	if err != nil {
		return nil, err
	}
	url := strings.TrimRight(strings.TrimSpace(c.BaseURL), "/") + "/embeddings"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, strings.NewReader(string(buf)))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if strings.TrimSpace(c.APIKey) != "" {
		req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(c.APIKey))
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("无法连接 embedding 服务: %w", err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if resp.StatusCode != http.StatusOK {
		msg := strings.TrimSpace(string(data))
		if len(msg) > 300 {
			msg = msg[:300]
		}
		return nil, fmt.Errorf("embedding 服务返回 %d: %s", resp.StatusCode, msg)
	}
	var er embedResponse
	if err := json.Unmarshal(data, &er); err != nil {
		return nil, fmt.Errorf("embedding 响应解析失败: %w", err)
	}
	if er.Error != nil && er.Error.Message != "" {
		return nil, fmt.Errorf("embedding 上游错误: %s", er.Error.Message)
	}
	// 上游可能乱序返回，按 index 归位
	out := make([][]float32, len(texts))
	for _, it := range er.Data {
		if it.Index < 0 || it.Index >= len(out) {
			return nil, fmt.Errorf("embedding 返回越界 index %d", it.Index)
		}
		v := make([]float32, len(it.Embedding))
		for i, f := range it.Embedding {
			v[i] = float32(f)
		}
		out[it.Index] = v
	}
	for i, v := range out {
		if len(v) == 0 {
			return nil, fmt.Errorf("embedding 第 %d 条缺失", i)
		}
	}
	return out, nil
}
