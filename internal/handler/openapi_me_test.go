package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"doc-share/internal/middleware"
	"doc-share/internal/model"

	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
)

// OpenMe 只返回身份标识与角色，不得泄露邮箱、手机号、头像等个人资料。
func TestOpenMeReturnsMinimalIdentity(t *testing.T) {
	u := &model.User{
		ID: 3, Username: "okgogogo", Nickname: "我是一个动词",
		Email: "secret@example.com", Phone: "13800000000", Avatar: "/uploads/a.png",
		Role: model.RoleViewer, Status: model.StatusEnabled,
	}
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/openapi/v1/me", nil)
	c.Set(middleware.ContextUser, u)
	c.Set(ctxOpenAppKey, "ak_demo")
	(&App{}).OpenMe(c)

	if w.Code != http.StatusOK {
		t.Fatalf("status %d body=%s", w.Code, w.Body.String())
	}
	var body struct {
		Data map[string]any `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Data["id"] != float64(3) || body.Data["username"] != "okgogogo" ||
		body.Data["nickname"] != "我是一个动词" || body.Data["role"] != "viewer" ||
		body.Data["status"] != float64(1) || body.Data["app_key"] != "ak_demo" {
		t.Fatalf("unexpected identity: %v", body.Data)
	}
	raw := w.Body.String()
	for _, banned := range []string{"secret@example.com", "13800000000", "/uploads/a.png", "email", "phone", "avatar", "password"} {
		if strings.Contains(strings.ToLower(raw), strings.ToLower(banned)) {
			t.Fatalf("response must not contain %q: %s", banned, raw)
		}
	}
	if len(body.Data) != 6 {
		t.Fatalf("expected exactly 6 fields, got %d: %v", len(body.Data), body.Data)
	}
}

// 经过真实的 RequireAppKey 签名中间件：有效密钥返回身份与 app_key；停用密钥、停用属主、缺签名头均 401。
func TestOpenMeThroughSignatureMiddleware(t *testing.T) {
	db, err := gorm.Open(sqlite.Open("file:openapi_me_"+strconv.FormatInt(time.Now().UnixNano(), 10)+"?mode=memory&cache=shared"), &gorm.Config{TranslateError: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&model.User{}, &model.ApiKey{}, &model.OpenAPINonce{}); err != nil {
		t.Fatal(err)
	}
	owner := model.User{Username: "okgogogo", Nickname: "我是一个动词", Email: "secret@example.com",
		Phone: "13800000000", Role: model.RoleViewer, Status: model.StatusEnabled, PasswordHash: "x"}
	if err := db.Create(&owner).Error; err != nil {
		t.Fatal(err)
	}
	// Status 带 default:1 标签，零值会被 GORM 当作缺省写成 1，所以停用状态要建好后再更新
	newKey := func(appKey string, enabled bool) {
		k := model.ApiKey{Name: appKey, AppKey: appKey, Secret: "s3cret-" + appKey, OwnerID: owner.ID, Status: model.StatusEnabled}
		if err := db.Create(&k).Error; err != nil {
			t.Fatal(err)
		}
		if !enabled {
			if err := db.Model(&k).UpdateColumn("status", 0).Error; err != nil {
				t.Fatal(err)
			}
		}
	}
	newKey("ak_enabled", true)
	newKey("ak_disabled", false)

	gin.SetMode(gin.TestMode)
	a := &App{DB: db}
	r := gin.New()
	r.GET("/openapi/v1/me", a.RequireAppKey(), a.OpenMe)

	call := func(appKey, secret string, signed bool) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "/openapi/v1/me", nil)
		if signed {
			ts := strconv.FormatInt(time.Now().Unix(), 10)
			nonce := "nonce-" + strconv.FormatInt(time.Now().UnixNano(), 10)
			sig := calcSignature(secret, stringToSign(appKey, http.MethodGet, "/openapi/v1/me", ts, nonce, nil))
			req.Header.Set("X-App-Key", appKey)
			req.Header.Set("X-Timestamp", ts)
			req.Header.Set("X-Nonce", nonce)
			req.Header.Set("X-Signature", sig)
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}

	w := call("ak_enabled", "s3cret-ak_enabled", true)
	if w.Code != http.StatusOK {
		t.Fatalf("enabled key: status %d body=%s", w.Code, w.Body.String())
	}
	var body struct {
		Data map[string]any `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Data["id"] != float64(owner.ID) || body.Data["username"] != "okgogogo" ||
		body.Data["role"] != "viewer" || body.Data["app_key"] != "ak_enabled" || len(body.Data) != 6 {
		t.Fatalf("unexpected identity: %v", body.Data)
	}
	for _, banned := range []string{"secret@example.com", "13800000000", "s3cret", "password"} {
		if strings.Contains(w.Body.String(), banned) {
			t.Fatalf("response must not contain %q: %s", banned, w.Body.String())
		}
	}

	if w := call("ak_disabled", "s3cret-ak_disabled", true); w.Code != http.StatusUnauthorized {
		t.Fatalf("disabled key must be 401, got %d body=%s", w.Code, w.Body.String())
	}
	if w := call("", "", false); w.Code != http.StatusUnauthorized {
		t.Fatalf("missing signature headers must be 401, got %d", w.Code)
	}

	if err := db.Model(&owner).UpdateColumn("status", 0).Error; err != nil {
		t.Fatal(err)
	}
	if w := call("ak_enabled", "s3cret-ak_enabled", true); w.Code != http.StatusUnauthorized {
		t.Fatalf("disabled owner must be 401, got %d body=%s", w.Code, w.Body.String())
	}
}

func TestOpenMeWithoutAppKeyContext(t *testing.T) {
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/openapi/v1/me", nil)
	c.Set(middleware.ContextUser, &model.User{ID: 1, Username: "a"})
	(&App{}).OpenMe(c)
	if w.Code != http.StatusOK {
		t.Fatalf("status %d", w.Code)
	}
}
