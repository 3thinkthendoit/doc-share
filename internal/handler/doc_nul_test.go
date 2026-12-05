package handler

import (
	"net/http"
	"strings"
	"testing"

	"doc-share/internal/model"

	"github.com/gin-gonic/gin"
)

// TestDocContentRejectsNUL 正文含 NUL（典型成因：UTF-16 文本被当 UTF-8 提交）时，
// 创建与更新都应在入口返回 400 + 明确原因，而不是落库失败后的笼统 500；
// 被拒后原正文不变，正常内容不受影响。
func TestDocContentRejectsNUL(t *testing.T) {
	a, doc := newAuthApp(t)
	users, err := loadTestUsers(a)
	if err != nil {
		t.Fatalf("load users: %v", err)
	}
	owner := users["owner"]
	docID := itoa(int(doc.ID))

	const nulBody = `{"content":"# a\u0000b\u0000"}`

	t.Run("update_rejects_nul", func(t *testing.T) {
		w, c := newCtx()
		c.Params = gin.Params{{Key: "id", Value: docID}}
		asUser(c, owner, http.MethodPut, "/openapi/v1/docs/"+docID, nulBody)
		a.UpdateDoc(c)
		assertCode(t, w, http.StatusBadRequest)
		if !strings.Contains(w.Body.String(), "NUL") {
			t.Fatalf("响应应说明 NUL 原因: %s", w.Body.String())
		}
		var fresh model.Document
		if err := a.DB.First(&fresh, doc.ID).Error; err != nil {
			t.Fatalf("reload: %v", err)
		}
		if fresh.Content != "hello" || fresh.ContentVersion != doc.ContentVersion {
			t.Fatalf("被拒后正文/版本不应变化: content=%q version=%d", fresh.Content, fresh.ContentVersion)
		}
	})

	t.Run("create_rejects_nul", func(t *testing.T) {
		var before int64
		a.DB.Model(&model.Document{}).Count(&before)
		w, c := newCtx()
		asUser(c, owner, http.MethodPost, "/openapi/v1/docs", `{"title":"t","content":"x\u0000y"}`)
		a.CreateDoc(c)
		assertCode(t, w, http.StatusBadRequest)
		var after int64
		a.DB.Model(&model.Document{}).Count(&after)
		if after != before {
			t.Fatalf("被拒后不应创建文档: before=%d after=%d", before, after)
		}
	})

	t.Run("update_without_content_still_ok", func(t *testing.T) {
		w, c := newCtx()
		c.Params = gin.Params{{Key: "id", Value: docID}}
		asUser(c, owner, http.MethodPut, "/openapi/v1/docs/"+docID, `{"title":"只改标题"}`)
		a.UpdateDoc(c)
		assertCode(t, w, http.StatusOK)
	})

	t.Run("update_normal_content_ok", func(t *testing.T) {
		w, c := newCtx()
		c.Params = gin.Params{{Key: "id", Value: docID}}
		asUser(c, owner, http.MethodPut, "/openapi/v1/docs/"+docID, `{"content":"# 正常\n中文内容"}`)
		a.UpdateDoc(c)
		assertCode(t, w, http.StatusOK)
	})
}

func TestHasNUL(t *testing.T) {
	cases := map[string]bool{
		"":             false,
		"plain":        false,
		"中文\r\n换行":     false,
		"a\x00b":       true,
		"\x00":         true,
		"\ufffd\ufeff": false,
	}
	for in, want := range cases {
		if got := hasNUL(in); got != want {
			t.Errorf("hasNUL(%q)=%v want %v", in, got, want)
		}
	}
}
