package handler

import (
	"crypto/rsa"
	"fmt"
	"html/template"
	"io/fs"
	"log"
	"net/http"
	"net/url"
	"path"
	"strings"
	"sync"
	"time"

	"doc-share/internal/config"
	"doc-share/internal/i18n"
	"doc-share/internal/middleware"
	"doc-share/internal/proxy"
	"doc-share/internal/rag"
	"doc-share/internal/search"
	"doc-share/internal/session"

	"github.com/gin-gonic/gin"
	"github.com/mojocn/base64Captcha"
	"gorm.io/gorm"
)

// 一次性错误提示 Cookie：Redirect 后展示，读完即清，避免 ?error=/?err= 挂在地址栏
const flashCookie = "ds_flash"

// App 汇总各 handler 共享的依赖
type App struct {
	Cfg        *config.Config
	DB         *gorm.DB
	Signer     *session.Signer
	Tmpl       *template.Template
	TmplRoot   fs.FS // 模板根目录；dev 模式下每次渲染据此重新解析，实现改模板不重启
	I18N       *i18n.Bundle
	Limiter    *middleware.ShareLimiter
	CaptchaMgr *base64Captcha.Captcha
	Search     *search.Service // 文档搜索唯一底层实现（ES + PG 全文 + LIKE 降级），Web/AI/MCP 共用
	RAG        *rag.Syncer     // 知识库向量同步器（仅 PG；nil = 未启用）

	setMu    sync.RWMutex  // 站点设置缓存锁
	setCache *SiteSettings // nil 表示未加载

	searchOnce sync.Once // 保障 Search 惰性初始化（仅测试/手动构造 App 时生效）

	proxyOnce sync.Once      // 第三方登录出站代理管理器惰性初始化
	proxyMgr  *proxy.Manager // GitHub / Google / gitlab.com OAuth 出站代理（vless 内嵌 xray / http / socks5）

	oidcKeyMu sync.Mutex      // OIDC id_token 签名密钥（RSA）惰性加载 / 生成
	oidcKey   *rsa.PrivateKey // 加密存于 system_settings，多实例共用
	oidcKid   string

	approvals sync.Map // AI 敏感操作待审批表：approvalID -> chatApproval
	chatGens  sync.Map // 会话级生成取消：sessionID(uint) -> *chatGenToken；刷新不断开生成，停止按钮显式取消
	userGenMu sync.Mutex // 保护「每用户并发生成数」的登记/释放，避免超限竞态
}

// chatApproval 一次待用户确认的敏感工具调用
type chatApproval struct {
	UserID    uint
	SessionID uint
	Tool      string
	Args      string
	ItemsJSON string // 前端重放审批卡用的 items JSON 数组
	Ch        chan bool
	Expire    time.Time
}

// NewApp 构造 App
func NewApp(cfg *config.Config, db *gorm.DB, signer *session.Signer, tmpl *template.Template, bundle *i18n.Bundle) *App {
	// 数字图形验证码：80x240、4 位、内存存储（5 分钟过期，一次性）
	driver := base64Captcha.NewDriverDigit(80, 240, 4, 0.7, 80)
	app := &App{
		Cfg:        cfg,
		DB:         db,
		Signer:     signer,
		Tmpl:       tmpl,
		I18N:       bundle,
		Limiter:    middleware.NewShareLimiter(5, 10*time.Minute),
		CaptchaMgr: base64Captcha.NewCaptcha(driver, base64Captcha.DefaultMemStore),
		Search:     search.New(cfg.Search, db),
	}
	// RAG 向量同步器：仅 PG 生效，其它方言为 nil（判空即可）
	app.RAG = rag.New(cfg, db, app.Search)
	return app
}

// ragSvc 返回 RAG 同步器；手动构造 App 时惰性创建（非 PG 返回 nil）。
func (a *App) ragSvc() *rag.Syncer {
	if a.RAG == nil {
		a.RAG = rag.New(a.Cfg, a.DB, a.searchSvc())
	}
	return a.RAG
}

// searchSvc 返回文档搜索服务。生产经 NewApp 已注入；若 App 被手动/测试构造而
// Search 为 nil，则惰性初始化为「仅 MySQL」服务（ESURL 空），保证任何搜索调用不会 nil panic。
func (a *App) searchSvc() *search.Service {
	a.searchOnce.Do(func() {
		if a.Search == nil {
			a.Search = search.New(config.SearchConfig{}, a.DB)
		}
	})
	return a.Search
}

// reindexDocAsync 写时双写：文档变更后异步把最新状态同步进 ES 与向量索引（含软删标记）。
// best-effort，绝不阻塞或影响主流程；goroutine 内 recover 防止内部 panic 带走整个进程；
// 漏网由后台定时增量同步兜底。
// 注意：RAG 投递放在 ES 判断之前——否则未配置 ES 时向量索引永远不会同步。
func (a *App) reindexDocAsync(id uint) {
	a.ragSvc().Enqueue(id)
	s := a.searchSvc()
	if !s.ESEnabled() {
		return
	}
	go func() {
		defer func() {
			if r := recover(); r != nil {
				log.Printf("[search] 异步 reindex 文档 %d panic（已忽略）: %v", id, r)
			}
		}()
		s.Reindex(id)
	}()
}

// deindexDocAsync 硬删除/彻底销毁后异步从 ES 与向量索引移除文档。best-effort，同样带 recover。
// 向量索引由 worker 读取文档：硬删后查不到即删块，软删同理，因此与 reindex 共用 Enqueue。
func (a *App) deindexDocAsync(id uint) {
	a.ragSvc().Enqueue(id)
	s := a.searchSvc()
	if !s.ESEnabled() {
		return
	}
	go func() {
		defer func() {
			if r := recover(); r != nil {
				log.Printf("[search] 异步 deindex 文档 %d panic（已忽略）: %v", id, r)
			}
		}()
		s.Deindex(id)
	}()
}

// StartSearchSync 启动 ES 全量+定时增量同步（未配置 ES 时为 no-op），并在 PG 上启动 RAG 向量同步。
func (a *App) StartSearchSync() {
	a.searchSvc().StartSync()
	if r := a.ragSvc(); r.Enabled() {
		go rag.Run(r)
	}
}

// View 页面模板数据。仍是 map（模板里 {{.user}} / {{range .docs}} 等按键取值不变），
// 但翻译函数必须以方法形式暴露：html/template 不允许把 map 值或结构体字段
// 当函数带参调用（会报 “T is not a method but has arguments”），只有方法可以。
// 因此模板里写 {{.T "key"}} / {{$.T "key"}}，lang 与词典从 map 里取。
type View map[string]any

const viewBundleKey = "_bundle" // 仅内部使用，模板不渲染该键

// T 翻译页面文案：接受 i18n key 或中文原文，未收录时原样输出
func (v View) T(source string, args ...any) string {
	b, _ := v[viewBundleKey].(*i18n.Bundle)
	if b == nil {
		return i18n.Format(source, args...)
	}
	lang, _ := v["Lang"].(string)
	return b.TZ(lang, source, args...)
}

// TH 与 T 相同但不做 HTML 转义——只用于词典中含标签的整段文案（如 API 对接说明）
func (v View) TH(source string, args ...any) template.HTML {
	return template.HTML(v.T(source, args...))
}

// tr 按请求协商出的语言翻译 i18n key（供 handler 直接构造消息）
func (a *App) tr(c *gin.Context, key string, args ...any) string {
	if a.I18N == nil {
		return key
	}
	return a.I18N.T(middleware.Lang(c), key, args...)
}

// dictJSON “中文原文 → 译文”映射，供前端注入 window.__L10N（UI.t 直接按字面量查表）
func (a *App) dictJSON(lang string) string {
	if a.I18N == nil {
		return "{}"
	}
	return a.I18N.SourceJSON(lang)
}

// i18nText 将 handler 传入的中文文案（页面标题、表单错误）按原文反查词典
func (a *App) i18nText(lang, text string) string {
	if a.I18N == nil {
		return text
	}
	return a.I18N.TZ(lang, text)
}

// funcMap 供模板使用的辅助函数
func funcMap() template.FuncMap {
	return template.FuncMap{
		"now":      time.Now,
		"add":      func(a, b int) int { return a + b },
		"sub":      func(a, b int) int { return a - b },
		"pageNums": pageNums,
		"eqInt":    func(a, b int) bool { return a == b },
		// avatar 返回首个非空字符串的首字符（按 rune 切，中文安全），全空时返回 "U"
		"avatar": func(names ...string) string {
			for _, n := range names {
				if r := []rune(strings.TrimSpace(n)); len(r) > 0 {
					return string(r[0])
				}
			}
			return "U"
		},
	}
}

// ParseTemplates 从嵌入的模板 FS 解析所有页面模板到一个模板集合。
// templatesFS 的根目录应直接包含 *.html 文件。
func ParseTemplates(templatesFS fs.FS) (*template.Template, error) {
	t := template.New("").Funcs(funcMap())
	entries, err := fs.ReadDir(templatesFS, ".")
	if err != nil {
		return nil, err
	}
	patterns := make([]string, 0, len(entries))
	for _, e := range entries {
		if !e.IsDir() && path.Ext(e.Name()) == ".html" {
			patterns = append(patterns, e.Name())
		}
	}
	if len(patterns) == 0 {
		return nil, fmt.Errorf("no templates found")
	}
	return t.ParseFS(templatesFS, patterns...)
}

// setCookie 统一设置 Cookie：HttpOnly + SameSite=Lax；Secure 由配置决定（HTTPS 生产务必开启）。
func (a *App) setCookie(c *gin.Context, name, value string, maxAge int) {
	secure := false
	if a != nil && a.Cfg != nil {
		secure = a.Cfg.Auth.CookieSecure
	}
	c.SetSameSite(http.SameSiteLaxMode)
	c.SetCookie(name, value, maxAge, "/", "", secure, true)
}

func (a *App) setFlash(c *gin.Context, msg string) {
	msg = strings.TrimSpace(msg)
	if msg == "" {
		a.setCookie(c, flashCookie, "", -1)
		return
	}
	a.setCookie(c, flashCookie, url.QueryEscape(msg), 120)
}

func (a *App) takeFlash(c *gin.Context) string {
	raw, err := c.Cookie(flashCookie)
	a.setCookie(c, flashCookie, "", -1)
	if err != nil || strings.TrimSpace(raw) == "" {
		return ""
	}
	msg, uerr := url.QueryUnescape(raw)
	if uerr != nil {
		return strings.TrimSpace(raw)
	}
	return strings.TrimSpace(msg)
}

// consumeQueryFlash 若 URL 带旧版错误参数，转入 flash 并 302 到干净路径；已跳转返回 true。
func (a *App) consumeQueryFlash(c *gin.Context, queryKey, cleanPath string, mapCode func(string) string) bool {
	q := strings.TrimSpace(c.Query(queryKey))
	if q == "" {
		return false
	}
	msg := q
	if mapCode != nil {
		if mapped := mapCode(q); mapped != "" {
			msg = mapped
		}
	}
	a.setFlash(c, msg)
	c.Redirect(http.StatusFound, cleanPath)
	return true
}
