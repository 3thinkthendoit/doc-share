package handler

import (
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"doc-share/internal/middleware"
)

// 「当前身份」分组与 docshare_whoami 工具行在三种语言下都能渲染，且没有残留未翻译 key。
func TestAPIDocAndMCPDocShowWhoami(t *testing.T) {
	a, _ := oauthSrvApp(t)
	a.setCache = &SiteSettings{SiteName: "DocShare", RegMethod: "username", SiteDomain: "https://docs.example.com"}
	l10n := regexp.MustCompile(`(?s)<script>window\.__LANG=.*?</script>`)
	rawKey := regexp.MustCompile(`\b(apidoc|mcpdoc|ep)\.[A-Za-z]+\b`)

	groupTitle := map[string]string{"zh-CN": "当前身份", "zh-TW": "目前身分", "en-US": "Current identity"}
	toolDesc := map[string]string{
		"zh-CN": "查询当前密钥对应的用户与角色",
		"zh-TW": "查詢目前金鑰對應的使用者與角色",
		"en-US": "Show the user and role behind the current key",
	}

	for _, lang := range []string{"zh-CN", "zh-TW", "en-US"} {
		w, c := newCtx()
		c.Request = httptest.NewRequest(http.MethodGet, "/console/apidoc", nil)
		c.Set(middleware.ContextLang, lang)
		a.APIDocPage(c)
		assertCode(t, w, http.StatusOK)
		body := l10n.ReplaceAllString(w.Body.String(), "")
		if m := rawKey.FindAllString(body, 5); len(m) > 0 {
			t.Errorf("%s apidoc 残留未翻译 key: %v", lang, m)
		}
		for _, want := range []string{groupTitle[lang], "/openapi/v1/me", "ak_xxxxxxxx"} {
			if !strings.Contains(body, want) {
				t.Errorf("%s apidoc 缺 %q", lang, want)
			}
		}

		w, c = newCtx()
		c.Request = httptest.NewRequest(http.MethodGet, "/console/mcpdoc", nil)
		c.Set(middleware.ContextLang, lang)
		a.MCPDocPage(c)
		assertCode(t, w, http.StatusOK)
		body = l10n.ReplaceAllString(w.Body.String(), "")
		if m := rawKey.FindAllString(body, 5); len(m) > 0 {
			t.Errorf("%s mcpdoc 残留未翻译 key: %v", lang, m)
		}
		for _, want := range []string{"docshare_whoami", toolDesc[lang]} {
			if !strings.Contains(body, want) {
				t.Errorf("%s mcpdoc 缺 %q", lang, want)
			}
		}
	}
}
