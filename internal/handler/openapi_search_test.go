package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"doc-share/internal/middleware"
	"doc-share/internal/model"

	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
)

// OpenSearchDocs 关键词链路：RAG 未启用（非 PG）时必须退回关键词搜索，
// 响应 mode=keyword，并保持与 OpenListDocs 相同的可见范围与 project_id 过滤。
func TestOpenSearchDocsKeywordFallback(t *testing.T) {
	db, err := gorm.Open(sqlite.Open("file:open_search_"+strconv.FormatInt(time.Now().UnixNano(), 10)+"?mode=memory&cache=shared"), &gorm.Config{TranslateError: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&model.Document{}, &model.User{}); err != nil {
		t.Fatal(err)
	}
	a := &App{DB: db}
	seed := []model.Document{
		{Title: "邮箱登录主规格", Slug: "s-auth", ProjectID: 2, OwnerID: 1},
		{Title: "购物车优惠券", Slug: "s-cart", ProjectID: 3, OwnerID: 1},
		{Title: "别人的邮箱登录", Slug: "s-other", ProjectID: 2, OwnerID: 9},
	}
	for i := range seed {
		if err := db.Create(&seed[i]).Error; err != nil {
			t.Fatal(err)
		}
	}

	call := func(url string) (*httptest.ResponseRecorder, map[string]any) {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodGet, url, nil)
		c.Set(middleware.ContextUser, &model.User{ID: 1})
		a.OpenSearchDocs(c)
		var body map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &body)
		return w, body
	}

	// 空 q → 400
	if w, _ := call("/openapi/v1/docs/search"); w.Code != http.StatusBadRequest {
		t.Fatalf("empty q: want 400, got %d body=%s", w.Code, w.Body.String())
	}

	// 只看到自己的；关键词命中
	w, body := call("/openapi/v1/docs/search?q=邮箱登录")
	if w.Code != http.StatusOK {
		t.Fatalf("status %d body=%s", w.Code, w.Body.String())
	}
	if body["mode"] != "keyword" {
		t.Fatalf("mode = %v, want keyword", body["mode"])
	}
	hits := body["hits"].([]any)
	if len(hits) != 1 {
		t.Fatalf("hits = %d, want 1 (owner scope) body=%s", len(hits), w.Body.String())
	}
	if hits[0].(map[string]any)["title"] != "邮箱登录主规格" {
		t.Fatalf("unexpected hit %v", hits[0])
	}

	// project_id 过滤
	_, body = call("/openapi/v1/docs/search?q=规格&project_id=3")
	if len(body["hits"].([]any)) != 0 {
		t.Fatalf("project filter should exclude project 2, got %v", body["hits"])
	}

	// limit 上限：传 999 不报错
	if w, _ := call("/openapi/v1/docs/search?q=规格&limit=999"); w.Code != http.StatusOK {
		t.Fatalf("limit clamp: status %d", w.Code)
	}
	// 未认证 → 401
	w = httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/openapi/v1/docs/search?q=x", nil)
	a.OpenSearchDocs(c)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated: want 401, got %d", w.Code)
	}
}
