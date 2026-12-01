package handler

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"doc-share/internal/model"

	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
)

func newLLMApp(t *testing.T) *App {
	t.Helper()
	gin.SetMode(gin.TestMode)
	db, err := gorm.Open(sqlite.Open("file::memory:?cache=private"), &gorm.Config{TranslateError: true})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	if err := db.AutoMigrate(&model.LLMConfig{}); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	return &App{DB: db}
}

func callLLM(a *App, method, id string, body any, h func(*gin.Context)) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	var buf bytes.Buffer
	if body != nil {
		_ = json.NewEncoder(&buf).Encode(body)
	}
	c.Request = httptest.NewRequest(method, "/", &buf)
	c.Request.Header.Set("Content-Type", "application/json")
	if id != "" {
		c.Params = gin.Params{{Key: "id", Value: id}}
	}
	h(c)
	return w
}

func TestAssembleTestLLMDoesNotBorrowOtherKey(t *testing.T) {
	row := &model.LLMConfig{BaseURL: "https://saved.example", APIKey: "saved-secret", Model: "saved-model"}
	cfg, msg := assembleTestLLM(llmTestReq{
		BaseURL: "https://new.example",
		Model:   "new-model",
	}, nil)
	if msg != "" {
		t.Fatal(msg)
	}
	if cfg.APIKey != "" {
		t.Fatalf("new config borrowed key %q", cfg.APIKey)
	}
	if cfg.BaseURL != "https://new.example" || cfg.Model != "new-model" {
		t.Fatalf("cfg=%+v", cfg)
	}

	cfg, msg = assembleTestLLM(llmTestReq{BaseURL: "https://edited.example"}, row)
	if msg != "" {
		t.Fatal(msg)
	}
	if cfg.APIKey != "saved-secret" || cfg.Model != "saved-model" {
		t.Fatalf("edit should keep this row only: %+v", cfg)
	}
	if cfg.BaseURL != "https://edited.example" {
		t.Fatalf("base=%s", cfg.BaseURL)
	}
}

func TestLLMConfigJSONOmitsAPIKey(t *testing.T) {
	a := newLLMApp(t)
	w := callLLM(a, http.MethodPost, "", map[string]any{
		"name": "DeepSeek", "base_url": "https://api.deepseek.com", "api_key": "sk-secret", "model": "deepseek-chat",
	}, a.CreateLLMConfig)
	if w.Code != http.StatusOK {
		t.Fatalf("create %d %s", w.Code, w.Body.String())
	}
	if bytes.Contains(w.Body.Bytes(), []byte("sk-secret")) || bytes.Contains(w.Body.Bytes(), []byte("api_key")) {
		t.Fatalf("create response leaked key: %s", w.Body.String())
	}

	w = callLLM(a, http.MethodGet, "", nil, a.ListLLMConfigs)
	if w.Code != http.StatusOK {
		t.Fatalf("list %d %s", w.Code, w.Body.String())
	}
	if bytes.Contains(w.Body.Bytes(), []byte("sk-secret")) {
		t.Fatalf("list leaked key: %s", w.Body.String())
	}

	var rows []model.LLMConfig
	if err := a.DB.Find(&rows).Error; err != nil || len(rows) != 1 || rows[0].APIKey != "sk-secret" || !rows[0].IsDefault {
		t.Fatalf("stored=%+v err=%v", rows, err)
	}
}

// TestLLMConfigEmbeddingModel embedding_model 随创建/编辑保存、超长被拒；连通性测试改走 /embeddings。
func TestLLMConfigEmbeddingModel(t *testing.T) {
	a := newLLMApp(t)
	w := callLLM(a, http.MethodPost, "", map[string]any{
		"name": "OpenAI", "base_url": "https://api.example", "api_key": "k", "model": "gpt-4o",
		"embedding_model": " text-embedding-3-small ",
	}, a.CreateLLMConfig)
	if w.Code != http.StatusOK {
		t.Fatalf("create %d %s", w.Code, w.Body.String())
	}
	var row model.LLMConfig
	if err := a.DB.First(&row).Error; err != nil || row.EmbeddingModel != "text-embedding-3-small" {
		t.Fatalf("embedding_model 未保存: %+v err=%v", row, err)
	}
	w = callLLM(a, http.MethodPut, "1", map[string]any{
		"name": "OpenAI", "base_url": "https://api.example", "model": "gpt-4o",
		"embedding_model": strings.Repeat("x", 129),
	}, a.UpdateLLMConfig)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("超长向量模型名应 400: %d %s", w.Code, w.Body.String())
	}
	w = callLLM(a, http.MethodPut, "1", map[string]any{
		"name": "OpenAI", "base_url": "https://api.example", "model": "gpt-4o",
	}, a.UpdateLLMConfig)
	if w.Code != http.StatusOK {
		t.Fatalf("update %d %s", w.Code, w.Body.String())
	}
	if err := a.DB.First(&row).Error; err != nil || row.EmbeddingModel != "" {
		t.Fatalf("编辑时留空应清除 embedding_model: %+v", row)
	}

	// 填写 embedding_model 时测试接口应请求 /embeddings 并返回维度，而不是 /chat/completions
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/embeddings" {
			t.Errorf("应请求 /v1/embeddings，实际 %s", r.URL.Path)
		}
		_, _ = rw.Write([]byte(`{"data":[{"embedding":[0.1,0.2,0.3],"index":0}]}`))
	}))
	defer srv.Close()
	w = callLLM(a, http.MethodPost, "", map[string]any{
		"base_url": srv.URL + "/v1", "api_key": "k", "model": "gpt-4o", "embedding_model": "text-embedding-3-small",
	}, a.TestLLMConfig)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"dim":3`) {
		t.Fatalf("embedding 测试应返回维度: %d %s", w.Code, w.Body.String())
	}
}

// TestLLMConfigEmbeddingBaseURL 向量服务独立地址 / Key：
// 随创建/编辑保存并去空白、超长被拒、编辑留空保留原向量 Key；连通性测试发往向量地址而非对话地址，
// 向量 Key 留空时使用对话 Key；ListLLMConfigs 不泄露两个 Key。
func TestLLMConfigEmbeddingBaseURL(t *testing.T) {
	a := newLLMApp(t)
	w := callLLM(a, http.MethodPost, "", map[string]any{
		"name": "OpenAI", "base_url": "https://api.example", "api_key": "chat-key", "model": "gpt-4o",
		"embedding_model": "text-embedding-3-small", "embedding_base_url": " http://embed:8000/v1 ", "embedding_api_key": "emb-key",
	}, a.CreateLLMConfig)
	if w.Code != http.StatusOK {
		t.Fatalf("create %d %s", w.Code, w.Body.String())
	}
	var row model.LLMConfig
	if err := a.DB.First(&row).Error; err != nil || row.EmbeddingBaseURL != "http://embed:8000/v1" || row.EmbeddingAPIKey != "emb-key" {
		t.Fatalf("向量地址/Key 未保存: %+v err=%v", row, err)
	}
	if strings.Contains(w.Body.String(), "emb-key") || strings.Contains(w.Body.String(), "chat-key") {
		t.Fatalf("响应不应泄露 Key: %s", w.Body.String())
	}

	// 超长向量地址 / Key 应 400
	for k, v := range map[string]string{"embedding_base_url": strings.Repeat("x", 301), "embedding_api_key": strings.Repeat("x", 501)} {
		w = callLLM(a, http.MethodPut, "1", map[string]any{"name": "OpenAI", "base_url": "https://api.example", "model": "gpt-4o", k: v}, a.UpdateLLMConfig)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("超长 %s 应 400: %d %s", k, w.Code, w.Body.String())
		}
	}

	// 编辑时向量 Key 留空 → 保留原值（与对话 Key 行为一致）
	w = callLLM(a, http.MethodPut, "1", map[string]any{
		"name": "OpenAI", "base_url": "https://api.example/v1", "model": "gpt-4o",
		"embedding_model": "text-embedding-3-small", "embedding_base_url": "http://embed:8000/v1",
	}, a.UpdateLLMConfig)
	if w.Code != http.StatusOK {
		t.Fatalf("update %d %s", w.Code, w.Body.String())
	}
	if err := a.DB.First(&row).Error; err != nil || row.EmbeddingAPIKey != "emb-key" || row.EmbeddingBaseURL != "http://embed:8000/v1" {
		t.Fatalf("编辑留空应保留向量 Key: %+v", row)
	}

	// 连通性测试：编辑已有行且向量地址留空 → 沿用该行向量地址与向量 Key，而不是对话地址
	var gotPath, gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		gotPath, gotAuth = r.URL.Path, r.Header.Get("Authorization")
		_, _ = rw.Write([]byte(`{"data":[{"embedding":[0.1,0.2],"index":0}]}`))
	}))
	defer srv.Close()
	if err := a.DB.Model(&model.LLMConfig{}).Where("id = ?", row.ID).Update("embedding_base_url", srv.URL+"/v1").Error; err != nil {
		t.Fatalf("seed: %v", err)
	}
	w = callLLM(a, http.MethodPost, "", map[string]any{
		"id": row.ID, "base_url": "https://api.example/v1", "api_key": "chat-key", "model": "gpt-4o", "embedding_model": "text-embedding-3-small",
	}, a.TestLLMConfig)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"dim":2`) {
		t.Fatalf("embedding 测试应返回维度: %d %s", w.Code, w.Body.String())
	}
	if gotPath != "/v1/embeddings" {
		t.Fatalf("应请求向量地址 /v1/embeddings，实际 %s", gotPath)
	}
	if gotAuth != "Bearer emb-key" {
		t.Fatalf("应使用向量 Key，实际 %q", gotAuth)
	}

	// 列表接口只暴露向量地址，不暴露向量 Key
	w = callLLM(a, http.MethodGet, "", nil, a.ListLLMConfigs)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"embedding_base_url":"`+srv.URL+`/v1"`) {
		t.Fatalf("列表应包含向量地址: %d %s", w.Code, w.Body.String())
	}
	if strings.Contains(w.Body.String(), "emb-key") || strings.Contains(w.Body.String(), "chat-key") {
		t.Fatalf("列表不应泄露 Key: %s", w.Body.String())
	}
}

func TestDeleteOnlyLLMRejected(t *testing.T) {
	a := newLLMApp(t)
	row := model.LLMConfig{Name: "only", BaseURL: "https://a.example", Model: "m", APIKey: "k", IsDefault: true}
	if err := a.DB.Create(&row).Error; err != nil {
		t.Fatal(err)
	}
	w := callLLM(a, http.MethodDelete, strconv.FormatUint(uint64(row.ID), 10), nil, a.DeleteLLMConfig)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("want 400 got %d %s", w.Code, w.Body.String())
	}
	var n int64
	a.DB.Model(&model.LLMConfig{}).Count(&n)
	if n != 1 {
		t.Fatalf("count=%d", n)
	}
}

func TestDeleteDefaultPromotesNext(t *testing.T) {
	a := newLLMApp(t)
	first := model.LLMConfig{Name: "a", BaseURL: "https://a.example", Model: "m", IsDefault: true}
	second := model.LLMConfig{Name: "b", BaseURL: "https://b.example", Model: "m"}
	if err := a.DB.Create(&first).Error; err != nil {
		t.Fatal(err)
	}
	if err := a.DB.Create(&second).Error; err != nil {
		t.Fatal(err)
	}
	w := callLLM(a, http.MethodDelete, strconv.FormatUint(uint64(first.ID), 10), nil, a.DeleteLLMConfig)
	if w.Code != http.StatusOK {
		t.Fatalf("delete %d %s", w.Code, w.Body.String())
	}
	var left model.LLMConfig
	if err := a.DB.First(&left, second.ID).Error; err != nil {
		t.Fatal(err)
	}
	if !left.IsDefault || left.DefaultMark == nil || *left.DefaultMark != 1 {
		t.Fatalf("remaining row should become the only default: %+v", left)
	}
	cfg := a.DefaultLLM()
	if cfg.BaseURL != "https://b.example" {
		t.Fatalf("default=%+v", cfg)
	}
}
