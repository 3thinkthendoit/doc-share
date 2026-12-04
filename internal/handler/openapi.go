package handler

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"doc-share/internal/middleware"
	"doc-share/internal/model"
	"doc-share/internal/search"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// ---------- 签名协议 ----------
// 请求头：X-App-Key / X-Timestamp(秒) / X-Nonce(8~64位随机串) / X-Signature
// 待签串 = appKey \n METHOD \n path \n timestamp \n nonce \n hex(sha256(body))
// 签名   = hex( HMAC-SHA256(secret, 待签串) )

const (
	openSigWindow   = 5 * 60 // 时间戳允许偏差（秒），防重放窗口
	openBodyLimit   = 2 << 20
	openNonceMin    = 8
	openNonceMax    = 64
	openNonceMaxLen = 10000 // nonce 缓存条数上限，超出触发清理
)

// nonceCache 进程内快路径；落库 OpenAPINonce 以覆盖多实例重放。
var nonceCache = struct {
	sync.Mutex
	m map[string]time.Time
}{m: make(map[string]time.Time)}

// nonceRemember 写入进程内快路径（仅在 DB 已确认占用后调用）。
func nonceRemember(key string, at time.Time) {
	nonceCache.Lock()
	defer nonceCache.Unlock()
	if len(nonceCache.m) > openNonceMaxLen {
		for k, t := range nonceCache.m {
			if at.Sub(t) > openSigWindow*time.Second {
				delete(nonceCache.m, k)
			}
		}
	}
	nonceCache.m[key] = at
}

func nonceCached(key string) bool {
	nonceCache.Lock()
	defer nonceCache.Unlock()
	_, ok := nonceCache.m[key]
	return ok
}

// nonceSeen 记录并判断 nonce 是否已用过。true = 重放（应拒绝）。
// 先查内存，再落库；仅 DB 成功或唯一键冲突后才写入内存，避免 DB 抖动误伤同 nonce 重试。
func (a *App) nonceSeen(key string) bool {
	if nonceCached(key) {
		return true
	}
	now := time.Now()
	row := model.OpenAPINonce{NonceKey: key, CreatedAt: now}
	if err := a.DB.Create(&row).Error; err != nil {
		if errors.Is(err, gorm.ErrDuplicatedKey) || isDupKey(err) {
			nonceRemember(key, now)
			return true
		}
		// 其它 DB 错误：拒绝本次请求，但不污染内存，客户端可用同一 nonce 重试
		log.Printf("[openapi] nonce 落库失败 key=%s: %v", key, err)
		return true
	}
	nonceRemember(key, now)
	if now.Unix()%17 == 0 {
		cutoff := now.Add(-time.Duration(openSigWindow) * time.Second)
		a.DB.Where("created_at < ?", cutoff).Delete(&model.OpenAPINonce{})
	}
	return false
}

func stringToSign(appKey, method, path, timestamp, nonce string, body []byte) string {
	sum := sha256.Sum256(body)
	return appKey + "\n" + method + "\n" + path + "\n" + timestamp + "\n" + nonce + "\n" + hex.EncodeToString(sum[:])
}

func calcSignature(secret, sts string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(sts))
	return hex.EncodeToString(mac.Sum(nil))
}

func intAbs(x int) int {
	if x < 0 {
		return -x
	}
	return x
}

func openAbort(c *gin.Context, status int, msg string) {
	c.AbortWithStatusJSON(status, gin.H{"error": msg})
}

// RequireAppKey openapi 签名认证中间件。
// 验证通过后将密钥属主注入 ContextUser，直接复用后台的分类/项目/文档 CRUD handler，
// 所有权校验逻辑天然生效（viewer 的密钥只能操作 viewer 自己的资源）
func (a *App) RequireAppKey() gin.HandlerFunc {
	return func(c *gin.Context) {
		appKey := c.GetHeader("X-App-Key")
		ts := c.GetHeader("X-Timestamp")
		nonce := c.GetHeader("X-Nonce")
		sig := c.GetHeader("X-Signature")
		if appKey == "" || ts == "" || nonce == "" || sig == "" {
			openAbort(c, http.StatusUnauthorized, errMissingSigHeaders)
			return
		}
		tsInt, err := strconv.ParseInt(ts, 10, 64)
		if err != nil || intAbs(int(time.Now().Unix())-int(tsInt)) > openSigWindow {
			openAbort(c, http.StatusUnauthorized, errTimestampBad)
			return
		}
		if len(nonce) < openNonceMin || len(nonce) > openNonceMax {
			openAbort(c, http.StatusUnauthorized, errNonceLen)
			return
		}
		var key model.ApiKey
		if err := a.DB.Where("app_key = ?", appKey).First(&key).Error; err != nil || key.Status != model.StatusEnabled {
			openAbort(c, http.StatusUnauthorized, errAppKeyBad)
			return
		}
		// HTML 整站上传（POST /docs/html）body 为 multipart zip，按配置放宽限制；
		// 其余接口维持 2MB 上限
		limit := int64(openBodyLimit)
		if c.Request.Method == http.MethodPost && c.Request.URL.Path == openAPIBase+"/docs/html" {
			limit = int64(a.Cfg.Upload.HTMLMaxSizeMB)<<20 + (8 << 20)
		}
		body, err := io.ReadAll(io.LimitReader(c.Request.Body, limit+1))
		if err != nil || int64(len(body)) > limit {
			openAbort(c, http.StatusBadRequest, errBodyTooLarge)
			return
		}
		c.Request.Body = io.NopCloser(bytes.NewBuffer(body))
		// 先验签再消费 nonce，避免伪造请求污染去重缓存
		sts := stringToSign(appKey, c.Request.Method, c.Request.URL.Path, ts, nonce, body)
		if !hmac.Equal([]byte(calcSignature(key.Secret, sts)), []byte(strings.ToLower(sig))) {
			openAbort(c, http.StatusUnauthorized, errSigBad)
			return
		}
		if a.nonceSeen(appKey + ":" + nonce) {
			openAbort(c, http.StatusUnauthorized, errNonceReplay)
			return
		}
		var owner model.User
		if err := a.DB.First(&owner, key.OwnerID).Error; err != nil || owner.Status != model.StatusEnabled {
			openAbort(c, http.StatusUnauthorized, errOwnerBad)
			return
		}
		a.DB.Model(&key).UpdateColumn("last_used_at", time.Now())
		c.Set(middleware.ContextUser, &owner)
		c.Set("viaOpenAPI", true) // handler 据此在 updated_via 中标记「开放平台更新」
		c.Set(ctxOpenAppKey, appKey)
		c.Next()
	}
}

// ctxOpenAppKey 保存本次请求使用的 AppKey（公开标识，非密钥），供 /me 回显。
const ctxOpenAppKey = "openAppKey"

// OpenMe 返回当前 AppKey 对应的用户（GET /openapi/v1/me）。
// 只给身份标识与站内角色，不含邮箱、手机号、头像等个人资料，与列表接口的精简口径一致。
func (a *App) OpenMe(c *gin.Context) {
	user := middleware.CurrentUser(c)
	appKey, _ := c.Get(ctxOpenAppKey)
	key, _ := appKey.(string)
	c.JSON(http.StatusOK, gin.H{"data": gin.H{
		"id":       user.ID,
		"username": user.Username,
		"nickname": user.Nickname,
		"role":     user.Role,
		"status":   user.Status,
		"app_key":  key,
	}})
}

// ---------- openapi 专用查询接口（写接口直接复用后台 handler） ----------

// OpenListCategories 分类列表（密钥属主自己的，分页）
func (a *App) OpenListCategories(c *gin.Context) {
	user := middleware.CurrentUser(c)
	pg := parseOpenPage(c)
	tx := a.DB.Model(&model.Category{}).Where("owner_id = ?", user.ID)
	var total int64
	tx.Count(&total)
	pg = pg.withTotal(total)

	var items []model.Category
	tx.Preload("Owner").Order("sort asc, id asc").Offset(pg.Offset).Limit(pg.Size).Find(&items)

	// 回填当前页分类的文档数（与 Web 端一致：viewer 只算自己的文档）
	pageIDs := make([]uint, len(items))
	for i := range items {
		pageIDs[i] = items[i].ID
	}
	countMap := make(map[uint]int64, len(pageIDs))
	if len(pageIDs) > 0 {
		var counts []struct {
			K   uint
			Cnt int64
		}
		a.DB.Model(&model.Document{}).Select("category_id AS k, COUNT(*) AS cnt").
			Where("owner_id = ? AND category_id IN ?", user.ID, pageIDs).
			Group("category_id").Scan(&counts)
		for _, row := range counts {
			countMap[row.K] = row.Cnt
		}
	}
	for i := range items {
		items[i].DocCount = countMap[items[i].ID]
	}
	c.JSON(http.StatusOK, gin.H{"data": items, "total": pg.Total, "page": pg.Page, "size": pg.Size})
}

// OpenListProjects 项目列表（密钥属主自己的，分页）
func (a *App) OpenListProjects(c *gin.Context) {
	user := middleware.CurrentUser(c)
	pg := parseOpenPage(c)
	tx := a.DB.Model(&model.Project{}).Where("owner_id = ?", user.ID)
	var total int64
	tx.Count(&total)
	pg = pg.withTotal(total)

	var items []model.Project
	tx.Preload("Owner").Order("updated_at desc").Offset(pg.Offset).Limit(pg.Size).Find(&items)

	// 回填当前页项目的文档数与成员数（与 Web 端一致，属主固定 +1）
	pageIDs := make([]uint, len(items))
	for i := range items {
		pageIDs[i] = items[i].ID
	}
	countMap := make(map[uint]int64, len(pageIDs))
	memberMap := make(map[uint]int64, len(pageIDs))
	if len(pageIDs) > 0 {
		var counts []struct {
			K   uint
			Cnt int64
		}
		a.DB.Model(&model.Document{}).Select("project_id AS k, COUNT(*) AS cnt").
			Where("owner_id = ? AND project_id IN ?", user.ID, pageIDs).
			Group("project_id").Scan(&counts)
		for _, row := range counts {
			countMap[row.K] = row.Cnt
		}
		var mcounts []struct {
			K   uint
			Cnt int64
		}
		a.DB.Model(&model.ProjectMember{}).Select("project_id AS k, COUNT(*) AS cnt").
			Where("project_id IN ?", pageIDs).Group("project_id").Scan(&mcounts)
		for _, row := range mcounts {
			memberMap[row.K] = row.Cnt
		}
	}
	for i := range items {
		items[i].DocCount = countMap[items[i].ID]
		items[i].MemberCount = memberMap[items[i].ID] + 1
	}
	c.JSON(http.StatusOK, gin.H{"data": items, "total": pg.Total, "page": pg.Page, "size": pg.Size})
}

// OpenListTemplates 模板列表（密钥属主可见范围：自己创建 + 绑定到参与项目的，分页；不含内容）
func (a *App) OpenListTemplates(c *gin.Context) {
	pg := parseOpenPage(c)
	tx := a.visibleTemplateScope(c)
	var total int64
	tx.Count(&total)
	pg = pg.withTotal(total)

	var items []model.DocTemplate
	tx.Omit("Content").Preload("Owner").Preload("Project").Preload("Category").
		Order("updated_at desc").Offset(pg.Offset).Limit(pg.Size).Find(&items)
	c.JSON(http.StatusOK, gin.H{"data": items, "total": pg.Total, "page": pg.Page, "size": pg.Size})
}

// OpenGetTemplate 模板详情（含内容）：可见即可读（属主 / 绑定项目的成员 / admin）
func (a *App) OpenGetTemplate(c *gin.Context) {
	tpl := a.loadTemplate(c)
	if tpl == nil {
		return
	}
	if !a.canUseTemplate(c, tpl) {
		c.JSON(http.StatusForbidden, gin.H{"error": errTplForbidden})
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": tpl})
}

// OpenGetShare 查询文档分享状态（属主/管理员）：GET /openapi/v1/docs/:id/share
func (a *App) OpenGetShare(c *gin.Context) {
	doc := a.loadDoc(c)
	if doc == nil {
		return
	}
	if !a.requireDocOwner(c, doc) {
		return
	}
	var share model.Share
	if a.DB.Where("document_id = ?", doc.ID).First(&share).Error != nil {
		c.JSON(http.StatusOK, gin.H{"data": gin.H{"enabled": false}})
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": gin.H{
		"enabled":      true,
		"url":          a.siteBaseURL(c) + "/s/" + share.ShareToken,
		"share_token":  share.ShareToken,
		"has_password": share.HasPassword(),
		"can_edit":     share.CanEdit,
		"expire_at":    share.ExpireAt,
	}})
}

// OpenListDocs 文档分页列表；可按 project_id / category_id 过滤，支持 q 关键词搜索；不返回正文。
// 搜索走与 Web 文档列表 / AI 智能体同一套底层（ES 优先、未配置/报错降级 MySQL）。
func (a *App) OpenListDocs(c *gin.Context) {
	user := middleware.CurrentUser(c)
	pg := parseOpenPage(c)
	// OpenAPI 以密钥属主身份操作，可见范围仅自己的文档（admin 全部）；
	// MemberPids 留 nil 时非管理员默认分支即 owner_id = 自己，与原语义一致。
	params := search.DefaultParams()
	params.Query = c.Query("q")
	params.UserID = user.ID
	params.IsAdmin = user.IsAdmin()
	if p := c.Query("project_id"); p != "" {
		if pid, err := strconv.Atoi(p); err == nil {
			params.ProjectID = pid
		}
	}
	if ct := c.Query("category_id"); ct != "" {
		if cid, err := strconv.Atoi(ct); err == nil {
			params.CategoryID = cid
		}
	}
	// Count/Page 内部已做 ES→MySQL 降级；返回 err 意味着两个后端都失败（通常 DB 异常），
	// 此时不能静默返回 200+空列表（调用方无法区分「确实没文档」与「后端故障」），记日志并返 5xx。
	total, err := a.searchSvc().Count(params)
	if err != nil {
		log.Printf("[openapi] list_docs 统计失败 user=%d: %v", user.ID, err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "搜索失败"})
		return
	}
	pg = pg.withTotal(total)
	params.Offset = pg.Offset
	params.Size = pg.Size
	ids, err := a.searchSvc().Page(params)
	if err != nil {
		log.Printf("[openapi] list_docs 搜索失败 user=%d: %v", user.ID, err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "搜索失败"})
		return
	}
	var docs []model.Document
	if len(ids) > 0 {
		// 回表兼底：再套一层权限范围，并按搜索返回的 ID 顺序重排
		a.searchSvc().ScopeQuery(params).Where("id IN ?", ids).
			Select("id, title, version, slug, type, owner_id, project_id, category_id, is_shared, view_count, created_at, updated_at").
			Find(&docs)
		byID := make(map[uint]model.Document, len(docs))
		for _, d := range docs {
			byID[d.ID] = d
		}
		docs = docs[:0]
		for _, id := range ids {
			if d, ok := byID[id]; ok {
				docs = append(docs, d)
			}
		}
	}
	c.JSON(http.StatusOK, gin.H{"data": docs, "total": pg.Total, "page": pg.Page, "size": pg.Size})
}

const openSearchDefaultLimit = 5
const openSearchMaxLimit = 20

type openSearchHit struct {
	DocumentID uint   `json:"document_id"`
	Title      string `json:"title"`
	Version    string `json:"version,omitempty"`
	Heading    string `json:"heading,omitempty"`
	Snippet    string `json:"snippet,omitempty"`
}

// OpenSearchDocs 文档检索：RAG 就绪时走向量 + 全文混合召回并带命中片段，否则退回关键词搜索。
// 响应里的 mode 标明实际走的链路（rag / keyword），调用方据此决定是否还要读全文。
// 可见范围与 OpenListDocs 一致：密钥属主自己的文档（admin 全部），MemberPids 留 nil。
func (a *App) OpenSearchDocs(c *gin.Context) {
	user := middleware.CurrentUser(c)
	if user == nil {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "未认证"})
		return
	}
	q := strings.TrimSpace(c.Query("q"))
	if q == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "q 不能为空"})
		return
	}
	limit := openSearchDefaultLimit
	if l := c.Query("limit"); l != "" {
		if n, err := strconv.Atoi(l); err == nil && n > 0 {
			limit = n
		}
	}
	if limit > openSearchMaxLimit {
		limit = openSearchMaxLimit
	}

	p := search.DefaultParams()
	p.Query = q
	p.UserID = user.ID
	p.IsAdmin = user.IsAdmin()
	if v := c.Query("project_id"); v != "" {
		if id, err := strconv.Atoi(v); err == nil {
			p.ProjectID = id
		}
	}
	if v := c.Query("category_id"); v != "" {
		if id, err := strconv.Atoi(v); err == nil {
			p.CategoryID = id
		}
	}

	if c.Query("mode") != "keyword" {
		if r := a.ragSvc(); r != nil && r.Enabled() && r.Ready() {
			hits, err := r.Retrieve(context.Background(), p, limit)
			if err != nil {
				log.Printf("[openapi] search_docs RAG 检索失败，退回关键词搜索 user=%d: %v", user.ID, err)
			} else if len(hits) > 0 {
				out := make([]openSearchHit, 0, len(hits))
				for _, h := range hits {
					out = append(out, openSearchHit{
						DocumentID: h.DocumentID, Title: h.Title, Version: h.Version,
						Heading: h.Heading, Snippet: h.Snippet,
					})
				}
				c.JSON(http.StatusOK, gin.H{"mode": "rag", "query": q, "hits": out})
				return
			} else {
				// 语义召回为空（常见于标识符、错误码等精确词），退回关键词链路
				log.Printf("[openapi] search_docs RAG 无命中，退回关键词搜索 user=%d", user.ID)
			}
		}
	}

	// 关键词链路：与 OpenListDocs 相同的范围过滤与回表逻辑
	p.Offset = 0
	p.Size = limit
	ids, err := a.searchSvc().Page(p)
	if err != nil {
		log.Printf("[openapi] search_docs 搜索失败 user=%d: %v", user.ID, err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "搜索失败"})
		return
	}
	out := make([]openSearchHit, 0, len(ids))
	if len(ids) > 0 {
		var docs []model.Document
		a.searchSvc().ScopeQuery(p).Where("id IN ?", ids).
			Select("id, title, version, slug, project_id, category_id, updated_at").
			Find(&docs)
		byID := make(map[uint]model.Document, len(docs))
		for _, d := range docs {
			byID[d.ID] = d
		}
		for _, id := range ids {
			if d, ok := byID[id]; ok {
				out = append(out, openSearchHit{DocumentID: d.ID, Title: d.Title, Version: d.Version})
			}
		}
	}
	c.JSON(http.StatusOK, gin.H{"mode": "keyword", "query": q, "hits": out})
}

// OpenGetDoc 文档详情（含正文）；loadDoc 自带所有权校验
func (a *App) OpenGetDoc(c *gin.Context) {
	doc := a.loadDoc(c)
	if doc == nil {
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": doc})
}
