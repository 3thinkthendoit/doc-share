package llm

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestEmbedBatchesAndReorders 上游乱序返回时按 index 归位；超过 16 条自动分批。
func TestEmbedBatchesAndReorders(t *testing.T) {
	var calls []int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/embeddings" || r.Header.Get("Authorization") != "Bearer k" {
			t.Errorf("请求错误: %s %q", r.URL.Path, r.Header.Get("Authorization"))
		}
		var req embedRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		if req.Model != "emb-1" {
			t.Errorf("model 应为 emb-1: %q", req.Model)
		}
		calls = append(calls, len(req.Input))
		data := make([]embedItem, len(req.Input))
		// 倒序返回但 Index 正确（index 为批内下标），客户端应据此归位
		for p := range req.Input {
			data[p] = embedItem{Embedding: []float64{float64(len(req.Input) - 1 - p), 2, 3}, Index: len(req.Input) - 1 - p}
		}
		_ = json.NewEncoder(w).Encode(embedResponse{Data: data})
	}))
	defer srv.Close()

	texts := make([]string, 20)
	for i := range texts {
		texts[i] = fmt.Sprintf("t%d", i)
	}
	out, err := Config{BaseURL: srv.URL + "/v1", APIKey: "k"}.Embed(context.Background(), "emb-1", texts)
	if err != nil {
		t.Fatalf("embed: %v", err)
	}
	if len(out) != 20 || len(calls) != 2 || calls[0] != 16 || calls[1] != 4 {
		t.Fatalf("分批错误: out=%d calls=%v", len(out), calls)
	}
	for i, v := range out {
		if len(v) != 3 || v[0] != float32(i%16) {
			t.Fatalf("第 %d 条未按 index 归位: %v", i, v)
		}
	}
}

func TestEmbedErrors(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		// 第 1 批返回 2 维，第 2 批返回 3 维 → 维度不一致应报错
		dim := 1 + calls
		var req embedRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		data := make([]embedItem, len(req.Input))
		for i := range data {
			data[i] = embedItem{Embedding: make([]float64, dim), Index: i}
		}
		_ = json.NewEncoder(w).Encode(embedResponse{Data: data})
	}))
	defer srv.Close()
	c := Config{BaseURL: srv.URL, APIKey: "k"}
	if _, err := c.Embed(context.Background(), "m", make([]string, 17)); err == nil || !strings.Contains(err.Error(), "维度") {
		t.Fatalf("维度不一致应报错: %v", err)
	}
	if out, err := c.Embed(context.Background(), "m", nil); err != nil || out != nil {
		t.Fatalf("空输入应返回 nil: %v %v", out, err)
	}
	if _, err := c.Embed(context.Background(), "", []string{"a"}); err == nil {
		t.Fatal("缺少 model 应报错")
	}
	if _, err := (Config{}).Embed(context.Background(), "m", []string{"a"}); err == nil {
		t.Fatal("缺少 base_url 应报错")
	}
}

func TestEmbedUpstreamHTTPError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":{"message":"bad key"}}`))
	}))
	defer srv.Close()
	_, err := Config{BaseURL: srv.URL, APIKey: "sk-secret"}.Embed(context.Background(), "m", []string{"a"})
	if err == nil || !strings.Contains(err.Error(), "401") {
		t.Fatalf("应透传状态码: %v", err)
	}
	if strings.Contains(err.Error(), "sk-secret") {
		t.Fatalf("不应泄露 API Key: %v", err)
	}
}

// TestEmbeddingConfig 向量服务地址 / Key 的解析规则：
// 未单独配置 → 共用对话；单独配置 → 优先向量地址，向量 Key 为空回退对话 Key。
func TestEmbeddingConfig(t *testing.T) {
	cases := []struct {
		name, chatBase, chatKey, embBase, embKey string
		wantBase, wantKey                        string
	}{
		{"共用对话", "https://c/v1", "ck", "", "", "https://c/v1", "ck"},
		{"向量地址为空白视为未配置", "https://c/v1", "ck", "  ", "ek", "https://c/v1", "ck"},
		{"向量地址+向量Key", "https://c/v1", "ck", " http://embed:8000/v1 ", "ek", "http://embed:8000/v1", "ek"},
		{"向量Key为空回退对话Key", "https://c/v1", "ck", "http://embed:8000/v1", "", "http://embed:8000/v1", "ck"},
		{"向量Key为空白回退对话Key", "https://c/v1", "ck", "http://embed:8000/v1", "  ", "http://embed:8000/v1", "ck"},
	}
	for _, tc := range cases {
		got := EmbeddingConfig(tc.chatBase, tc.chatKey, tc.embBase, tc.embKey)
		if got.BaseURL != tc.wantBase || got.APIKey != tc.wantKey {
			t.Errorf("%s: got %+v, want base=%s key=%s", tc.name, got, tc.wantBase, tc.wantKey)
		}
	}
}
