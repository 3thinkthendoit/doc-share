package handler

import (
	"errors"
	"fmt"
	"html"
	"html/template"
	"log"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"doc-share/internal/database"
	"doc-share/internal/middleware"
	"doc-share/internal/model"
	"doc-share/internal/search"
	"doc-share/internal/util"

	"github.com/gin-gonic/gin"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"
)

// DocsPage 文档列表页（搜索 + 分页 + 来源筛选）
// 可见范围：自己的文档 ∪ 所参与项目内的他人文档（未挂项目的他人文档不可见）
func (a *App) DocsPage(c *gin.Context) {
	q := strings.TrimSpace(c.Query("q"))
	origin := c.Query("origin")      // ""=全部 mine=我创建的 shared=项目共享
	trash := c.Query("trash") == "1" // 回收站视图：仅软删文档，30 天内可还原
	pg := parseWebPage(c)

	user := middleware.CurrentUser(c)
	// 当前用户参与的项目（owner ∪ 项目成员，与 search.Params 注释一致）
	var memberPids []uint
	if user != nil && !user.IsAdmin() {
		a.DB.Model(&model.ProjectMember{}).Where("user_id = ?", user.ID).Pluck("project_id", &memberPids)
		var ownedPids []uint
		a.DB.Model(&model.Project{}).Where("owner_id = ?", user.ID).Pluck("id", &ownedPids)
		seen := make(map[uint]bool, len(memberPids)+len(ownedPids))
		for _, id := range memberPids {
			seen[id] = true
		}
		for _, id := range ownedPids {
			if !seen[id] {
				memberPids = append(memberPids, id)
				seen[id] = true
			}
		}
	}

	// 组装统一搜索参数（Web 文档列表 / AI search_documents / MCP-OpenAPI 共用 search.Service）
	params := search.DefaultParams()
	params.Query = q
	params.Origin = origin
	params.Trash = trash
	params.MemberPids = memberPids
	if user != nil {
		params.UserID = user.ID
		params.IsAdmin = user.IsAdmin()
	}
	// 项目/分类筛选："0" 表示未分组/未分类，Atoi 后即为 0，与 ScopeQuery 语义一致
	if p := c.Query("project"); p != "" {
		if pid, err := strconv.Atoi(p); err == nil {
			params.ProjectID = pid
		}
	}
	if ct := c.Query("category"); ct != "" {
		if cid, err := strconv.Atoi(ct); err == nil {
			params.CategoryID = cid
		}
	}
	// 分享状态筛选：1=已分享 0=未分享
	if sh := c.Query("shared"); sh == "1" {
		params.Shared = 1
	} else if sh == "0" {
		params.Shared = 0
	}

	// 先统计总数以校正分页（页码越界时 withTotal 会钳到最后一页），再取当前页 ID
	total, cerr := a.searchSvc().Count(params)
	if cerr != nil {
		log.Printf("[docs] 搜索统计失败: %v", cerr)
	}
	pg = pg.withTotal(total)
	params.Offset = pg.Offset
	params.Size = pg.Size
	ids, hlFrags, perr := a.searchSvc().PageWithHighlight(params)
	if perr != nil {
		log.Printf("[docs] 搜索失败: %v", perr)
	}

	// 回表 hydration：用 ScopeQuery 再套一次权限/过滤兜底（即使 ES 权限副本过期也绝不越权），
	// 列表不拉 Content（longtext）；按搜索返回的 ID 顺序重排，保持 ES/MySQL 一致的排序。
	var docs []model.Document
	if len(ids) > 0 {
		a.searchSvc().ScopeQuery(params).Where("id IN ?", ids).
			Omit("Content").Preload("Owner").Preload("Share").Preload("Project").Preload("Category").Preload("UpdatedBy").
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

	// 搜索高亮：标题标黄（两后端都做，纯展示）+ 正文摘要片段（ES 用 ES 高亮，降级本地切窗；无命中则空）
	hlTitle := make(map[uint]template.HTML, len(docs))
	snippets := make(map[uint]template.HTML, len(docs))
	markTitle := titleHighlighter(q)
	for _, d := range docs {
		if markTitle != nil {
			hlTitle[d.ID] = markTitle(d.Title)
		} else {
			hlTitle[d.ID] = template.HTML(html.EscapeString(d.Title))
		}
		if frag, ok := hlFrags[d.ID]; ok && frag != "" {
			snippets[d.ID] = template.HTML(search.RenderHighlight(frag))
		}
	}

	embedTags := detectEmbedTags(a.DB, docs)

	// 逐行编辑权限（批量取成员角色，避免逐条查询）：
	// 属主/管理员可编辑；项目属主与 edit 角色成员可编辑项目内他人文档
	canEdit := make(map[uint]bool, len(docs))
	if user != nil {
		roleByPid := make(map[uint]string)
		if !user.IsAdmin() {
			var ms []model.ProjectMember
			a.DB.Where("user_id = ?", user.ID).Find(&ms)
			for _, m := range ms {
				roleByPid[m.ProjectID] = m.Role
			}
			var ownedPids []uint
			a.DB.Model(&model.Project{}).Where("owner_id = ?", user.ID).Pluck("id", &ownedPids)
			for _, pid := range ownedPids {
				roleByPid[pid] = model.MemberRoleEdit
			}
		}
		for _, d := range docs {
			if user.IsAdmin() || d.OwnerID == user.ID {
				canEdit[d.ID] = true
			} else if roleByPid[d.ProjectID] == model.MemberRoleEdit {
				canEdit[d.ID] = true
			}
		}
	}

	projects, categories := a.filterOptions(c)
	// 项目筛选补上参与的项目（他人项目仅用于筛选，不进入新建/导入的归属下拉）
	linked := map[uint]bool{}
	if user != nil && !user.IsAdmin() && len(memberPids) > 0 {
		var extra []model.Project
		a.DB.Where("id IN ? AND owner_id <> ?", memberPids, user.ID).Order("name asc").Find(&extra)
		for i := range extra {
			extra[i].Linked = true
			linked[extra[i].ID] = true
		}
		projects = append(projects, extra...)
	}
	for _, d := range docs {
		if d.Project != nil && linked[d.Project.ID] {
			d.Project.Linked = true
		}
	}
	// 侧栏项目文档数：同权限 + 回收站 + origin；不受当前 project/category/关键词/分享筛选影响
	projCounts, docCountAll := a.projectDocCounts(params)
	for i := range projects {
		projects[i].DocCount = projCounts[projects[i].ID]
	}
	docCountUngrouped := projCounts[0]
	extra := ""
	if q != "" {
		extra += "&q=" + url.QueryEscape(q)
	}
	if p := c.Query("project"); p != "" {
		extra += "&project=" + url.QueryEscape(p)
	}
	if ct := c.Query("category"); ct != "" {
		extra += "&category=" + url.QueryEscape(ct)
	}
	if sh := c.Query("shared"); sh != "" {
		extra += "&shared=" + url.QueryEscape(sh)
	}
	if origin != "" {
		extra += "&origin=" + url.QueryEscape(origin)
	}
	if trash {
		extra += "&trash=1"
	}
	// 侧栏切换项目时保留其它筛选（不含 project）；无前导 &
	sideParts := []string{"size=" + strconv.Itoa(pg.Size)}
	if trash {
		sideParts = append(sideParts, "trash=1")
	}
	if q != "" {
		sideParts = append(sideParts, "q="+url.QueryEscape(q))
	}
	if ct := c.Query("category"); ct != "" {
		sideParts = append(sideParts, "category="+url.QueryEscape(ct))
	}
	if sh := c.Query("shared"); sh != "" {
		sideParts = append(sideParts, "shared="+url.QueryEscape(sh))
	}
	if origin != "" {
		sideParts = append(sideParts, "origin="+url.QueryEscape(origin))
	}
	sideQS := strings.Join(sideParts, "&")

	data := gin.H{
		"title":             "文档管理",
		"docs":              docs,
		"q":                 q,
		"origin":            origin,
		"project":           c.Query("project"),
		"category":          c.Query("category"),
		"shared":            c.Query("shared"),
		"trash":             trash,
		"projects":          projects,
		"categories":        categories,
		"canEdit":           canEdit,
		"hlTitle":           hlTitle,
		"snippets":          snippets,
		"embedTags":         embedTags,
		"sideQS":            sideQS,
		"docCountAll":       docCountAll,
		"docCountUngrouped": docCountUngrouped,
	}
	for k, v := range pagerFields(pg, "/console/docs", extra) {
		data[k] = v
	}
	a.render(c, "docs.html", data)
}

// projectDocCounts 按 project_id 统计可见文档数（侧栏用）。
// 保留 Trash/Origin/权限；忽略 ProjectID/CategoryID/Shared/关键词，避免侧栏数字随筛选项乱跳。
// 返回 map[projectID]count 与全部合计；未分组为 key 0。
func (a *App) projectDocCounts(params search.Params) (map[uint]int64, int64) {
	p := params
	p.ProjectID = -1
	p.CategoryID = -1
	p.Shared = -1
	p.Query = ""
	var rows []struct {
		K   uint
		Cnt int64
	}
	a.searchSvc().ScopeQuery(p).Select("project_id AS k, COUNT(*) AS cnt").Group("project_id").Scan(&rows)
	out := make(map[uint]int64, len(rows))
	var total int64
	for _, r := range rows {
		out[r.K] = r.Cnt
		total += r.Cnt
	}
	return out, total
}

// titleHighlighter 返回一个「给标题打高亮」的闭包：正则只编译一次，逐篇调用仅做替换。
// 在**原文**上打占位标记再整体转义（search.MarkMatches + RenderHighlight），
// 避免查询词切中 &amp; 等转义实体内部导致标题被改写；无查询词/编译失败返回 nil（标题仅转义）。
// 标题标黄不依赖后端高亮（ES/MySQL 降级都能做），保证两路径标题展示一致。
func titleHighlighter(q string) func(string) template.HTML {
	toks := strings.Fields(q)
	if len(toks) == 0 {
		return nil
	}
	pats := make([]string, 0, len(toks))
	for _, t := range toks {
		pats = append(pats, regexp.QuoteMeta(t))
	}
	re, err := regexp.Compile("(?i)(" + strings.Join(pats, "|") + ")")
	if err != nil {
		return nil
	}
	return func(title string) template.HTML {
		return template.HTML(search.RenderHighlight(search.MarkMatches(title, re)))
	}
}

// filterOptions 当前用户自己的项目与分类（个人所有，admin 亦然；
// 文档归属跟随作者，任何人都不能把文档挂到他人的项目/分类下）
func (a *App) filterOptions(c *gin.Context) ([]model.Project, []model.Category) {
	var projects []model.Project
	var categories []model.Category
	user := middleware.CurrentUser(c)
	pTx := a.DB.Model(&model.Project{})
	cTx := a.DB.Model(&model.Category{})
	if user != nil {
		pTx = pTx.Where("owner_id = ?", user.ID)
		cTx = cTx.Where("owner_id = ?", user.ID)
	}
	pTx.Order("name asc").Find(&projects)
	cTx.Order("sort asc, id asc").Find(&categories)
	return projects, categories
}

// NewDocPage 新建文档页；?type=mindmap|board|drawio 时进入结构化画布编辑页；
// ?template=ID 时从模板创建（画布类模板进入对应编辑器并预填内容）
func (a *App) NewDocPage(c *gin.Context) {
	docType := c.Query("type")
	if model.IsCanvasType(docType) {
		a.render(c, "json_edit.html", gin.H{
			"title":         "新建文档",
			"rawTitle":      true,
			"doc":           nil,
			"docKind":       docType,
			"canEditDoc":    true,
			"isOwner":       true,
			"tplContent":    "",
			"tplProjectId":  0,
			"tplCategoryId": 0,
		})
		return
	}
	// 从模板创建：校验可见性（属主/绑定项目的成员/admin）
	var tpl *model.DocTemplate
	tplWarn := false
	if tid, err := strconv.Atoi(c.Query("template")); err == nil && tid > 0 {
		var t model.DocTemplate
		if err := a.DB.First(&t, tid).Error; err == nil && a.canUseTemplate(c, &t) {
			tpl = &t
			if model.IsCanvasType(t.Type) {
				projectID, categoryID := a.tplOwnershipFor(c, &t)
				a.render(c, "json_edit.html", gin.H{
					"title":         "新建文档",
					"rawTitle":      true,
					"doc":           nil,
					"docKind":       t.Type,
					"canEditDoc":    true,
					"isOwner":       true,
					"tplContent":    t.Content,
					"tplProjectId":  projectID,
					"tplCategoryId": categoryID,
				})
				return
			}
		} else {
			tplWarn = true // 模板不存在或无权使用：页面提示，其余按普通新建处理
		}
	}
	projects, categories := a.filterOptions(c)
	// 模板下拉（新建页用，不含内容）
	var templates []model.DocTemplate
	a.visibleTemplateScope(c).Select("id, name, type").Order("updated_at desc").Find(&templates)
	var tplData gin.H
	if tpl != nil {
		projectID, categoryID := a.tplOwnershipFor(c, tpl)
		tplData = gin.H{
			"id":          tpl.ID,
			"name":        tpl.Name,
			"type":        tpl.Type,
			"content":     tpl.Content,
			"project_id":  projectID,
			"category_id": categoryID,
		}
	}
	a.render(c, "doc_edit.html", gin.H{
		"title":      "新建文档",
		"doc":        nil,
		"share":      nil,
		"canEditDoc": true, // 新建页无权限问题，保存按钮始终可见
		"projects":   projects,
		"categories": categories,
		"templates":  templates,
		"tpl":        tplData,
		"tplWarn":    tplWarn,
	})
}

// EditDocPage 编辑文档页
func (a *App) EditDocPage(c *gin.Context) {
	doc := a.loadDoc(c)
	if doc == nil {
		return
	}
	var share model.Share
	hasShare := a.DB.Where("document_id = ?", doc.ID).First(&share).Error == nil
	projects, categories := a.filterOptions(c)
	// 只读成员进入编辑页时仅可浏览：分享设置属主专属，前端据此隐藏入口
	user := middleware.CurrentUser(c)
	canEditDoc := user == nil || user.IsAdmin() || doc.OwnerID == user.ID ||
		a.projectRole(doc, user.ID) == model.MemberRoleEdit
	// M-1：若文档当前挂在可选列表之外的项目/分类（如 admin 分配的），补进下拉，避免 viewer 保存时丢归属
	if doc.ProjectID != 0 {
		found := false
		for _, p := range projects {
			if p.ID == doc.ProjectID {
				found = true
				break
			}
		}
		if !found {
			var cur model.Project
			if a.DB.First(&cur, doc.ProjectID).Error == nil {
				projects = append(projects, cur)
			}
		}
	}
	if doc.CategoryID != 0 {
		found := false
		for _, ct := range categories {
			if ct.ID == doc.CategoryID {
				found = true
				break
			}
		}
		if !found {
			var cur model.Category
			if a.DB.First(&cur, doc.CategoryID).Error == nil {
				categories = append(categories, cur)
			}
		}
	}
	// HTML 整站文档：进入替换/设置页（不可编辑正文）
	if doc.Type == model.DocTypeHTML {
		a.renderHTMLDocEdit(c, doc, shareOrNil(hasShare, &share), shareURL(c, &share, hasShare), canEditDoc, projects, categories)
		return
	}
	// 结构化画布（思维导图/画板/drawio 图表）：专用编辑页
	if model.IsCanvasType(doc.Type) {
		a.render(c, "json_edit.html", gin.H{
			"title":         doc.Title,
			"rawTitle":      true,
			"doc":           doc,
			"docKind":       doc.Type,
			"share":         shareOrNil(hasShare, &share),
			"shareURL":      shareURL(c, &share, hasShare),
			"canEditDoc":    canEditDoc,
			"isOwner":       user != nil && (user.IsAdmin() || user.ID == doc.OwnerID),
			"tplProjectId":  0,
			"tplCategoryId": 0,
		})
		return
	}
	a.render(c, "doc_edit.html", gin.H{
		"title":      "编辑文档",
		"doc":        doc,
		"share":      shareOrNil(hasShare, &share),
		"shareURL":   shareURL(c, &share, hasShare),
		"canEditDoc": canEditDoc,
		"projects":   projects,
		"categories": categories,
	})
}

func shareOrNil(ok bool, s *model.Share) *model.Share {
	if ok {
		return s
	}
	return nil
}

// renderHTMLDocEdit HTML 整站文档的编辑页（替换 / 标题与归属 / 分享设置）
func (a *App) renderHTMLDocEdit(c *gin.Context, doc *model.Document, share *model.Share, shareURL string, canEditDoc bool, projects []model.Project, categories []model.Category) {
	manifest, _ := parseHTMLManifest(doc.Content)
	// 整站替换与分享设置为属主级操作
	isOwner := false
	if user := middleware.CurrentUser(c); user != nil && (user.IsAdmin() || user.ID == doc.OwnerID) {
		isOwner = true
	}
	a.render(c, "html_edit.html", gin.H{
		"title":            doc.Title,
		"rawTitle":         true,
		"doc":              doc,
		"share":            share,
		"shareURL":         shareURL,
		"canEditDoc":       canEditDoc,
		"isOwner":          isOwner,
		"projects":         projects,
		"categories":       categories,
		"manifest":         manifest,
		"ShareLockCanEdit": true, // HTML 整站不可分享页编辑：隐藏「可编辑」选项
	})
}

func shareURL(c *gin.Context, s *model.Share, ok bool) string {
	if !ok {
		return ""
	}
	return scheme(c) + "://" + c.Request.Host + "/s/" + s.ShareToken
}

func scheme(c *gin.Context) string {
	if c.Request.TLS != nil {
		return "https"
	}
	return "http"
}

// loadDoc 按 id 加载文档，找不到时写响应并返回 nil；
// 可见范围：属主 / 管理员 / 挂项目文档的项目成员（写操作再由 requireDocEdit 细分角色）
func (a *App) loadDoc(c *gin.Context) *model.Document {
	id, _ := strconv.Atoi(c.Param("id"))
	var doc model.Document
	// Preload Owner：阅读预览/编辑页展示作者头像与昵称
	if err := a.DB.Preload("Owner").First(&doc, id).Error; err != nil {
		if isAjax(c) {
			c.JSON(http.StatusNotFound, gin.H{"error": errDocNotFound})
		} else {
			c.String(http.StatusNotFound, errDocNotFound)
		}
		return nil
	}
	if user := middleware.CurrentUser(c); user != nil && !user.IsAdmin() && doc.OwnerID != user.ID {
		if a.projectRole(&doc, user.ID) == "" {
			if isAjax(c) {
				c.JSON(http.StatusForbidden, gin.H{"error": errDocForbidden})
			} else {
				c.String(http.StatusForbidden, errDocForbidden)
			}
			return nil
		}
	}
	return &doc
}

// projectRole 用户在文档所属项目中的成员角色；""=非成员或文档未挂项目。
// 项目属主对项目内文档等同 edit（无需写入 project_members）。
func (a *App) projectRole(doc *model.Document, userID uint) string {
	if doc == nil || doc.ProjectID == 0 || userID == 0 {
		return ""
	}
	var proj model.Project
	if a.DB.Select("owner_id").First(&proj, doc.ProjectID).Error == nil && proj.OwnerID == userID {
		return model.MemberRoleEdit
	}
	var m model.ProjectMember
	if err := a.DB.Where("project_id = ? AND user_id = ?", doc.ProjectID, userID).First(&m).Error; err != nil {
		return ""
	}
	return m.Role
}

// requireDocEdit 文档写操作权限（改/删/回滚/评论）：属主 / 管理员 / edit 角色项目成员；不通过时写 403
func (a *App) requireDocEdit(c *gin.Context, doc *model.Document) bool {
	user := middleware.CurrentUser(c)
	if user != nil && (user.IsAdmin() || doc.OwnerID == user.ID || a.projectRole(doc, user.ID) == model.MemberRoleEdit) {
		return true
	}
	if isAjax(c) {
		c.JSON(http.StatusForbidden, gin.H{"error": errDocForbidden})
	} else {
		c.String(http.StatusForbidden, errDocForbidden)
	}
	return false
}

// requireDocOwner 文档属主级操作（分享设置、评论管理）：仅属主 / 管理员；不通过时写 403
func (a *App) requireDocOwner(c *gin.Context, doc *model.Document) bool {
	user := middleware.CurrentUser(c)
	if user != nil && (user.IsAdmin() || doc.OwnerID == user.ID) {
		return true
	}
	if isAjax(c) {
		c.JSON(http.StatusForbidden, gin.H{"error": errDocForbidden})
	} else {
		c.String(http.StatusForbidden, errDocForbidden)
	}
	return false
}

func isAjax(c *gin.Context) bool {
	return c.GetHeader("X-Requested-With") == "XMLHttpRequest" ||
		c.GetHeader("Accept") == "application/json"
}

// openapiVia 更新来源标记：经开放平台密钥调用的请求返回 "api"，其余为空（Web 端）
func openapiVia(c *gin.Context) string {
	if c.GetBool("viaOpenAPI") {
		return "api"
	}
	return ""
}

type docReq struct {
	Title       string  `json:"title" form:"title"`
	Version     *string `json:"version" form:"version"`         // 已废弃：版本号由系统按内容保存次数自动生成（v1.0.N），传入值被忽略
	Content     *string `json:"content" form:"content"`         // nil = 未传：更新时不修改；传值 = 整体覆盖
	Type        string  `json:"type" form:"type"`               // 创建时可选：markdown（默认）/ mindmap / board / drawio；html 走专用上传接口
	ProjectID   *uint   `json:"project_id" form:"project_id"`   // nil 表示未传，不修改；0 表示清空
	CategoryID  *uint   `json:"category_id" form:"category_id"` // 同上
	BaseVersion *int64  `json:"base_version"`                   // 乐观锁：内容更新时校验，不一致返回 409
	Force       bool    `json:"force"`                          // true = 忽略版本冲突强制覆盖
}

// hasNUL 正文是否含 NUL 字节：PostgreSQL 的 text 列不接受 \x00，落库会得到笼统的 500；
// 最常见成因是 UTF-16 编码的文本被当作 UTF-8 提交，在入口处明确拒绝并给出原因。
func hasNUL(s string) bool {
	return strings.IndexByte(s, 0) >= 0
}

// derivedDocVersion 业务版本号由系统派生（v1.0.N），规则集中在 model.DerivedVersion（与启动回填共用）。
// 新文档为 v1.0.0，每次内容真实落库（控制台保存 / 分享页编辑 / 回滚 / 整站替换）自动 +1，
// 不再接受手工填写；与内容写入同事务更新，保证版本与内容严格同步
func derivedDocVersion(contentVersion int64) string {
	return model.DerivedVersion(contentVersion)
}

// validProjectRef 项目引用校验：0 合法；与当前值相同（未改动）合法；否则必须存在且非 admin 只能用自己的
func (a *App) validProjectRef(c *gin.Context, projectID, current uint) bool {
	if projectID == 0 || projectID == current {
		return true
	}
	var project model.Project
	if a.DB.First(&project, projectID).Error != nil {
		return false
	}
	// 只能归属到自己的项目（admin 亦然）；与当前值相同（未改动）在入口处已放行
	if user := middleware.CurrentUser(c); user != nil && project.OwnerID != user.ID {
		return false
	}
	return true
}

// validCategoryRef 分类引用校验：0 合法；与当前值相同（未改动）合法；否则必须存在且只能用自己的（与 validProjectRef 同构）
func (a *App) validCategoryRef(c *gin.Context, categoryID, current uint) bool {
	if categoryID == 0 || categoryID == current {
		return true
	}
	var category model.Category
	if err := a.DB.First(&category, categoryID).Error; err != nil {
		return false
	}
	// 只能归属到自己的分类（admin 亦然）
	if user := middleware.CurrentUser(c); user != nil && category.OwnerID != user.ID {
		return false
	}
	return true
}

// CreateDoc 新建文档；标题留空时写入「未命名文档」。
// type 可选：markdown（默认）/ mindmap / board；html 整站走专用上传接口，此处拒绝。
func (a *App) CreateDoc(c *gin.Context) {
	var req docReq
	if err := c.ShouldBind(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": errParam})
		return
	}
	docType := strings.TrimSpace(req.Type)
	if docType == "" {
		docType = model.DocTypeMarkdown
	}
	switch docType {
	case model.DocTypeMarkdown, model.DocTypeMindmap, model.DocTypeBoard, model.DocTypeDrawio:
	default:
		c.JSON(http.StatusBadRequest, gin.H{"error": "不支持的文档类型"})
		return
	}
	title := strings.TrimSpace(req.Title)
	if title == "" {
		title = a.tr(c, "edit.untitled")
	}
	user := middleware.CurrentUser(c)
	content := ""
	if req.Content != nil {
		if hasNUL(*req.Content) {
			c.JSON(http.StatusBadRequest, gin.H{"error": errContentNUL})
			return
		}
		content = *req.Content
	}
	doc := model.Document{
		Title:       title,
		Version:     derivedDocVersion(0), // 版本号自动生成，从 v1.0.0 起算
		Slug:        util.RandomSlug(8),
		Type:        docType,
		Content:     content,
		OwnerID:     user.ID,
		UpdatedByID: user.ID,
		UpdatedVia:  openapiVia(c),
	}
	stampCreatorGeoFromCtx(c, &doc)
	if req.ProjectID != nil {
		doc.ProjectID = *req.ProjectID
	}
	if req.CategoryID != nil {
		doc.CategoryID = *req.CategoryID
	}
	if !a.validProjectRef(c, doc.ProjectID, 0) || !a.validCategoryRef(c, doc.CategoryID, 0) {
		c.JSON(http.StatusBadRequest, gin.H{"error": errProjCatBad})
		return
	}
	for {
		var n int64
		// Unscoped：同时避开回收站文档占用的 slug，否则撞唯一索引导致插入失败
		a.DB.Unscoped().Model(&model.Document{}).Where("slug = ?", doc.Slug).Count(&n)
		if n == 0 {
			break
		}
		doc.Slug = util.RandomSlug(8)
	}
	if err := a.DB.Create(&doc).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "创建失败"})
		return
	}
	a.reindexDocAsync(doc.ID) // 写时双写到 ES（best-effort）
	c.JSON(http.StatusOK, gin.H{"data": doc})
}

// UpdateDoc 更新文档
func (a *App) UpdateDoc(c *gin.Context) {
	doc := a.loadDoc(c)
	if doc == nil {
		return
	}
	if !a.requireDocEdit(c, doc) {
		return
	}
	actor := middleware.CurrentUser(c)
	oldTitle, oldContent := doc.Title, doc.Content
	oldProj, oldCat := doc.ProjectID, doc.CategoryID
	var req docReq
	if err := c.ShouldBind(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": errParam})
		return
	}
	// 版本号不再接受手工修改（req.Version 忽略），由内容落库时自动派生 v1.0.N
	// 内容更新语义：未传 content = 不修改（防止 MCP 等客户端只改标题时清空正文/画布）；
	// 显式传值 = 整体覆盖。HTML 整站的内容（manifest）只经整站替换接口变更。
	var newContent *string
	if req.Content != nil {
		if hasNUL(*req.Content) {
			c.JSON(http.StatusBadRequest, gin.H{"error": errContentNUL})
			return
		}
		if doc.Type == model.DocTypeHTML {
			if *req.Content != doc.Content {
				c.JSON(http.StatusBadRequest, gin.H{"error": "HTML 整站文档不支持在线编辑内容，请使用整站替换"})
				return
			}
		} else {
			newContent = req.Content
		}
	}
	if req.Title != "" {
		doc.Title = strings.TrimSpace(req.Title)
	}
	if newContent != nil {
		doc.Content = *newContent
	}
	// 指针语义：未传 = 不修改，传 0 = 清空；项目未改动时跳过归属校验（M-1：避免 viewer 保存他人项目下的文档被拒）
	if req.ProjectID != nil && *req.ProjectID != doc.ProjectID {
		if !a.validProjectRef(c, *req.ProjectID, doc.ProjectID) {
			c.JSON(http.StatusBadRequest, gin.H{"error": errProjRefBad})
			return
		}
		doc.ProjectID = *req.ProjectID
	}
	if req.CategoryID != nil && *req.CategoryID != doc.CategoryID {
		if !a.validCategoryRef(c, *req.CategoryID, doc.CategoryID) {
			c.JSON(http.StatusBadRequest, gin.H{"error": errCatRefBad})
			return
		}
		doc.CategoryID = *req.CategoryID
	}
	// 乐观锁 + 字段更新 + 修订快照在同一事务：内容变化时带 content_version 守卫写入
	// （校验与更新是同一条 SQL，无竞态窗口），冲突返回 409；未传 base_version 的旧
	// 客户端 / MCP 不做前置校验，但仍受守卫保护——他人抢先提交时同样得到 409
	// 而非静默覆盖。守卫 UPDATE 同时是行锁获取点，与 RollbackRevision / 分享保存
	// 顺序统一，避免交错写入导致 pruneRevisions 误删对方刚写的修订。
	hasConflict := false
	conflictVersion := int64(0)
	err := a.DB.Transaction(func(tx *gorm.DB) error {
		var fresh model.Document
		if err := tx.Select("id", "content", "content_version").First(&fresh, doc.ID).Error; err != nil {
			return err
		}
		updates := map[string]any{}
		contentWrite := newContent
		if contentWrite != nil && blockImportContentWrite(fresh.Content, *contentWrite) {
			contentWrite = nil
		}
		if contentWrite != nil {
			if !req.Force && req.BaseVersion != nil && fresh.ContentVersion != *req.BaseVersion {
				hasConflict = true
				conflictVersion = fresh.ContentVersion
				return nil
			}
			updates["content"] = *contentWrite
			updates["content_version"] = fresh.ContentVersion + 1
			updates["version"] = derivedDocVersion(fresh.ContentVersion + 1) // 版本号随内容保存自动递增
		}
		if actor != nil {
			updates["updated_by_id"] = actor.ID
			updates["updated_via"] = openapiVia(c)
		}
		if doc.Title != oldTitle {
			updates["title"] = doc.Title
		}
		if doc.ProjectID != oldProj {
			updates["project_id"] = doc.ProjectID
		}
		if doc.CategoryID != oldCat {
			updates["category_id"] = doc.CategoryID
		}
		if len(updates) == 0 {
			return nil
		}
		q := tx.Model(&model.Document{}).Where("id = ?", doc.ID)
		if contentWrite != nil {
			q = q.Where("content_version = ?", fresh.ContentVersion)
		}
		res := q.Updates(updates)
		if res.Error != nil {
			return res.Error
		}
		if contentWrite != nil && res.RowsAffected == 0 {
			// 守卫落空 = 未传 base_version 的写入者也撞上了并发提交；
			// 此时事务内读到的版本已过期，conflictVersion 置 0 由响应前回读
			hasConflict = true
			return nil
		}
		// 内容实际变化时同事务快照覆盖前正文（历史版本）；仅改标题/归属不产生修订
		if contentWrite != nil && *contentWrite != fresh.Content {
			editorID, editorName := uint(0), "系统"
			if actor != nil {
				editorID, editorName = actor.ID, actor.DisplayName()
			}
			if err := tx.Create(&model.DocumentRevision{
				DocumentID: doc.ID, EditorID: editorID, EditorName: editorName, Content: fresh.Content,
			}).Error; err != nil {
				return err
			}
			return pruneRevisions(tx, doc.ID)
		}
		return nil
	})
	if err != nil {
		log.Printf("[doc] 更新失败 doc=%d: %v", doc.ID, err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "更新失败"})
		return
	}
	if hasConflict {
		if conflictVersion == 0 {
			conflictVersion = a.currentContentVersion(doc.ID)
		}
		c.JSON(http.StatusConflict, gin.H{"error": "内容已被其他人修改", "current_version": conflictVersion})
		return
	}
	// 回读最新状态（版本号/并发写入者的其他字段）用于响应
	if err := a.DB.First(doc, doc.ID).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "更新失败"})
		return
	}
	if actor != nil && (doc.Title != oldTitle || doc.Content != oldContent) {
		a.notifyDocUpdated(doc, actor.DisplayName(), actor.ID)
	}
	a.reindexDocAsync(doc.ID) // 写时双写到 ES（标题/正文/归属变更）
	c.JSON(http.StatusOK, gin.H{"data": doc})
}

// DeleteDoc 将文档移入回收站（软删除）：仅置 deleted_at，不销毁分享配置/修订/站点文件，
// 30 天内可还原；到期由 StartTrashSweeper 调 purgeDoc 执行真正销毁
func (a *App) DeleteDoc(c *gin.Context) {
	doc := a.loadDoc(c)
	if doc == nil {
		return
	}
	if !a.requireDocEdit(c, doc) {
		return
	}
	if err := a.DB.Delete(&model.Document{}, doc.ID).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": errDeleteFail})
		return
	}
	a.reindexDocAsync(doc.ID) // 软删后重索：带上 deleted 标记，供回收站视图搜索
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// loadDocTrashed 按 id 加载回收站文档（Unscoped + 已删过滤）；找不到时写响应并返回 nil
func (a *App) loadDocTrashed(c *gin.Context) *model.Document {
	id, _ := strconv.Atoi(c.Param("id"))
	var doc model.Document
	if err := a.DB.Unscoped().Preload("Owner").Where("deleted_at IS NOT NULL").First(&doc, id).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": errDocNotFound})
		return nil
	}
	return &doc
}

// RestoreDoc 还原回收站文档；slug 恰被活跃文档占用时返回 409（随机 slug 概率极低，仍严格校验）
func (a *App) RestoreDoc(c *gin.Context) {
	doc := a.loadDocTrashed(c)
	if doc == nil {
		return
	}
	if !a.requireDocEdit(c, doc) {
		return
	}
	var n int64
	a.DB.Model(&model.Document{}).Where("slug = ?", doc.Slug).Count(&n)
	if n > 0 {
		c.JSON(http.StatusConflict, gin.H{"error": a.tr(c, "docs.restoreSlugTaken")})
		return
	}
	if err := a.DB.Unscoped().Model(&model.Document{}).Where("id = ?", doc.ID).
		Update("deleted_at", nil).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": errDeleteFail})
		return
	}
	a.reindexDocAsync(doc.ID) // 恢复后重索：清除 deleted 标记，重新进入普通搜索
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// PurgeDoc 彻底删除回收站文档：立即执行完整销毁链
func (a *App) PurgeDoc(c *gin.Context) {
	doc := a.loadDocTrashed(c)
	if doc == nil {
		return
	}
	if !a.requireDocEdit(c, doc) {
		return
	}
	if err := a.purgeDoc(doc); err != nil {
		log.Printf("[trash] 彻底删除失败 doc=%d: %v", doc.ID, err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": errDeleteFail})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// emptyTrashChunkSize 清空回收站时每批 IN 删除的文档数，避免超大 IN 列表。
const emptyTrashChunkSize = 500

// EmptyTrash 清空回收站：彻底删除当前用户有权编辑的全部软删文档（忽略列表筛选/分页）。
// 权限过滤后按批 IN 删除关联表与文档行，避免逐篇开事务。
func (a *App) EmptyTrash(c *gin.Context) {
	user := middleware.CurrentUser(c)
	if user == nil {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "未登录"})
		return
	}
	// 只拉鉴权与类型元数据；HTML Content 在批量站点清理时按需再查。
	var docs []model.Document
	if err := a.DB.Unscoped().Select("id", "owner_id", "project_id", "type").
		Where("deleted_at IS NOT NULL").Find(&docs).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": errDeleteFail})
		return
	}
	// 与 requireDocEdit 同权：属主 / 管理员 / 项目属主或 edit 成员。
	editPids := map[uint]bool{}
	if !user.IsAdmin() {
		var owned []uint
		a.DB.Model(&model.Project{}).Where("owner_id = ?", user.ID).Pluck("id", &owned)
		for _, pid := range owned {
			editPids[pid] = true
		}
		var ms []model.ProjectMember
		a.DB.Where("user_id = ? AND role = ?", user.ID, model.MemberRoleEdit).Find(&ms)
		for _, m := range ms {
			editPids[m.ProjectID] = true
		}
	}
	canPurge := func(doc *model.Document) bool {
		if user.IsAdmin() || doc.OwnerID == user.ID {
			return true
		}
		return doc.ProjectID != 0 && editPids[doc.ProjectID]
	}
	ids := make([]uint, 0, len(docs))
	htmlSet := map[uint]bool{}
	for i := range docs {
		if !canPurge(&docs[i]) {
			continue
		}
		ids = append(ids, docs[i].ID)
		if docs[i].Type == model.DocTypeHTML {
			htmlSet[docs[i].ID] = true
		}
	}
	if len(ids) == 0 {
		c.JSON(http.StatusOK, gin.H{"ok": true, "purged": 0, "failed": 0})
		return
	}
	purged, failed := 0, 0
	for start := 0; start < len(ids); start += emptyTrashChunkSize {
		end := start + emptyTrashChunkSize
		if end > len(ids) {
			end = len(ids)
		}
		chunk := ids[start:end]
		// 站点清理与本批硬删同批进行，避免后批失败时已删光全量 HTML 文件
		htmlChunk := make([]uint, 0)
		for _, id := range chunk {
			if htmlSet[id] {
				htmlChunk = append(htmlChunk, id)
			}
		}
		a.cleanupHTMLDocsByIDs(htmlChunk)
		if err := a.purgeDocs(chunk); err != nil {
			log.Printf("[trash] 批量清空失败 n=%d: %v", len(chunk), err)
			failed += len(chunk)
			continue
		}
		purged += len(chunk)
	}
	c.JSON(http.StatusOK, gin.H{"ok": true, "purged": purged, "failed": failed})
}

// purgeDoc 真正销毁链：「彻底删除」端点与 30 天到期清扫共用；
// 站点文件 → 分享配置/分享申请/修订/访客/评论 → 文档行本身
func (a *App) purgeDoc(doc *model.Document) error {
	a.cleanupHTMLDoc(doc)
	return a.purgeDocs([]uint{doc.ID})
}

// purgeDocs 按 id 集合批量硬删：关联表 WHERE document_id IN (?)，再删文档行；成功后异步去索引。
func (a *App) purgeDocs(ids []uint) error {
	if len(ids) == 0 {
		return nil
	}
	err := a.DB.Transaction(func(tx *gorm.DB) error {
		for _, m := range []any{
			&model.Share{}, &model.ShareAccessRequest{}, &model.DocumentRevision{},
			&model.DocumentVisitor{}, &model.Comment{},
		} {
			if err := tx.Where("document_id IN ?", ids).Delete(m).Error; err != nil {
				return err
			}
		}
		return tx.Unscoped().Where("id IN ?", ids).Delete(&model.Document{}).Error
	})
	if err != nil {
		return err
	}
	for _, id := range ids {
		a.deindexDocAsync(id)
	}
	return nil
}

// StartTrashSweeper 回收站 30 天到期清扫：启动即扫一次，之后每小时一轮
func (a *App) StartTrashSweeper() {
	go func() {
		for {
			a.sweepTrash()
			time.Sleep(time.Hour)
		}
	}()
}

// sweepTrash 销毁所有 deleted_at 早于 30 天前的回收站文档
func (a *App) sweepTrash() {
	var docs []model.Document
	if err := a.DB.Unscoped().Select("id", "owner_id", "project_id", "type").
		Where("deleted_at < ?", time.Now().AddDate(0, 0, -30)).Find(&docs).Error; err != nil {
		log.Printf("[trash] 查询到期回收站失败: %v", err)
		return
	}
	purged := 0
	for i := range docs {
		if err := a.purgeDoc(&docs[i]); err != nil {
			log.Printf("[trash] 清扫失败 doc=%d: %v", docs[i].ID, err)
			continue
		}
		purged++
	}
	if purged > 0 {
		log.Printf("[trash] 已清扫 %d 篇超 30 天文档", purged)
	}
}

type shareReq struct {
	Enabled        bool   `json:"enabled" form:"enabled"`
	CanEdit        bool   `json:"can_edit" form:"can_edit"`               // 登录用户可编辑
	Password       string `json:"password" form:"password"`               // 非空 = 设置密码；空 = 不修改（新建时无密码）
	RemovePassword bool   `json:"remove_password" form:"remove_password"` // true = 清除已设密码（优先级低于 Password 非空）
	ExpireDays     int    `json:"expire_days" form:"expire_days"`         // 0 表示永不过期
}

// ---- 编辑占用心跳（HTTP 轮询）：提示他人正在编辑同一文档 ----

const editPresenceTTL = 30 * time.Second

type editEntry struct {
	name string
	at   time.Time
}

var editPresence = struct {
	sync.Mutex
	m map[uint]map[uint]editEntry // docID -> userID -> 心跳
}{m: map[uint]map[uint]editEntry{}}

// MarkEditing 编辑页心跳：POST /console/api/docs/:id/editing
// 登记本人心跳并返回其他正在编辑者的名字（30 秒内心跳有效）
func (a *App) MarkEditing(c *gin.Context) {
	doc := a.loadDoc(c)
	if doc == nil {
		return
	}
	user := middleware.CurrentUser(c)
	if user == nil {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "未登录"})
		return
	}
	now := time.Now()
	editPresence.Lock()
	entries, ok := editPresence.m[doc.ID]
	if !ok {
		entries = map[uint]editEntry{}
		editPresence.m[doc.ID] = entries
	}
	for uid, e := range entries { // 清理过期心跳
		if now.Sub(e.at) > editPresenceTTL {
			delete(entries, uid)
		}
	}
	entries[user.ID] = editEntry{name: user.DisplayName(), at: now}
	var others []string
	for uid, e := range entries {
		if uid != user.ID {
			others = append(others, e.name)
		}
	}
	editPresence.Unlock()
	c.JSON(http.StatusOK, gin.H{"editors": others})
}

// PreviewDoc 管理端阅读预览：作者/管理员/项目成员以读者视图查看文档，
// 不要求开启分享、不写分享凭证、不计浏览数
func (a *App) PreviewDoc(c *gin.Context) {
	id, _ := strconv.Atoi(c.Param("id"))
	var doc model.Document
	// Preload Owner：阅读页展示作者信息
	if err := a.DB.Preload("Owner").First(&doc, id).Error; err != nil {
		c.String(http.StatusNotFound, "文档不存在")
		return
	}
	user := middleware.CurrentUser(c)
	allowed := user != nil && (user.IsAdmin() || doc.OwnerID == user.ID)
	// 项目成员（view/edit 角色）可读属主文档
	if !allowed && user != nil && doc.ProjectID != 0 {
		var n int64
		a.DB.Model(&model.ProjectMember{}).Where("project_id = ? AND user_id = ?", doc.ProjectID, user.ID).Count(&n)
		allowed = n > 0
	}
	if !allowed {
		c.String(http.StatusForbidden, "无权查看该文档")
		return
	}
	a.prepareCreatorRegion(&doc)
	// 结构化画布（思维导图/画板/drawio 图表）：预览页固定只读（编辑走 /edit 页）
	if model.IsCanvasType(doc.Type) {
		a.render(c, "json_view.html", gin.H{
			"title":        doc.Title,
			"rawTitle":     true,
			"doc":          doc,
			"docKind":      doc.Type,
			"user":         user,
			"shareCanEdit": false,
			"token":        "",
			"metaURL":      contentMetaPath(doc.ID, "", ""),
		})
		return
	}
	// HTML 整站：iframe sandbox 渲染，入口用短时签名（无需会话 cookie，子资源同前缀继承）
	if doc.Type == model.DocTypeHTML {
		a.render(c, "html_view.html", gin.H{
			"title":       doc.Title,
			"rawTitle":    true, // 用户文档标题，跳过词典反查避免误译
			"doc":         doc,
			"share":       nil,
			"token":       "",
			"user":        user,
			"canModerate": user != nil && (user.ID == doc.OwnerID || user.IsAdmin()),
			"entryURL":    a.adminEntryURL(doc.ID),
			// 预览承诺“不计浏览数”，只读展示最近访客，不写访客记录
			"visitors":   a.recentVisitors(doc.ID),
			"metaURL":    contentMetaPath(doc.ID, "", ""),
			"canExport":  true,
			"exportBase": fmt.Sprintf("/console/api/docs/%d/export", doc.ID),
		})
		return
	}
	a.render(c, "share_view.html", gin.H{
		"title":       doc.Title,
		"rawTitle":    true, // 用户文档标题，跳过词典反查避免误译
		"doc":         doc,
		"share":       nil,
		"token":       "",
		"user":        user,
		"canEdit":     false, // 编辑走后台编辑器，预览页只读
		"canModerate": user != nil && (user.ID == doc.OwnerID || user.IsAdmin()),
		// 预览承诺“不计浏览数”，只读展示最近访客，不写访客记录
		"visitors":   a.recentVisitors(doc.ID),
		"canExport":  true,
		"exportBase": fmt.Sprintf("/console/api/docs/%d/export", doc.ID),
	})
}

// UpsertShare 开启/更新文档分享（属主级操作：分享一经开启即对公网可见）
func (a *App) UpsertShare(c *gin.Context) {
	doc := a.loadDoc(c)
	if doc == nil {
		return
	}
	if !a.requireDocOwner(c, doc) {
		return
	}
	var req shareReq
	if err := c.ShouldBind(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "参数错误"})
		return
	}

	var share model.Share
	found := a.DB.Where("document_id = ?", doc.ID).First(&share).Error == nil

	if !req.Enabled {
		// 关闭分享
		if found {
			a.DB.Delete(&share)
			a.DB.Where("document_id = ?", doc.ID).Delete(&model.ShareAccessRequest{})
		}
		doc.IsShared = false
		a.DB.Save(doc)
		a.reindexDocAsync(doc.ID) // is_shared 变更写时双写（与开启分享分支对称）
		c.JSON(http.StatusOK, gin.H{"ok": true, "enabled": false})
		return
	}

	if !found {
		share = model.Share{DocumentID: doc.ID, ShareToken: util.RandomHex(16)}
	}
	share.CanEdit = req.CanEdit // 编辑权限每次按当前设置覆盖
	// 密码：非空 = 设置密码；空 + remove_password = 清除已设密码；空 = 不修改（新建时无密码）
	pwdChanged := false
	if req.Password != "" {
		hash, _ := bcrypt.GenerateFromPassword([]byte(req.Password), bcrypt.DefaultCost)
		share.Password = string(hash)
		pwdChanged = true
	} else if req.RemovePassword {
		if share.Password != "" {
			pwdChanged = true
		}
		share.Password = ""
	} else if !found {
		share.Password = ""
	}
	// 有效期
	if req.ExpireDays > 0 {
		t := time.Now().Add(time.Duration(req.ExpireDays) * 24 * time.Hour)
		share.ExpireAt = &t
	} else {
		share.ExpireAt = nil
	}

	if err := a.DB.Save(&share).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "分享设置失败"})
		return
	}
	if pwdChanged {
		a.revokeApprovedDocAccess(doc.ID)
	}
	doc.IsShared = true
	a.DB.Save(doc)
	a.reindexDocAsync(doc.ID) // is_shared 变更写时双写

	c.JSON(http.StatusOK, gin.H{
		"ok":          true,
		"enabled":     true,
		"url":         a.siteBaseURL(c) + "/s/" + share.ShareToken,
		"hasPassword": share.HasPassword(),
	})
}

// DuplicateDoc 复制文档（编辑权限）：复制标题（加「副本」后缀）/类型/内容/归属，
// 不复制分享配置与浏览数据，新文档默认未分享。
// 归属跟随复制者裁剪：项目仅当复制者拥有或为成员时保留，分类仅当复制者拥有时保留
// ——与 CreateDoc/UpdateDoc 的 validProjectRef/validCategoryRef 约定一致
func (a *App) DuplicateDoc(c *gin.Context) {
	doc := a.loadDoc(c)
	if doc == nil {
		return
	}
	if !a.requireDocEdit(c, doc) {
		return
	}
	user := middleware.CurrentUser(c)
	newProjectID := doc.ProjectID
	if newProjectID != 0 {
		var proj model.Project
		if a.DB.First(&proj, newProjectID).Error != nil {
			newProjectID = 0
		} else if proj.OwnerID != user.ID {
			var n int64
			a.DB.Model(&model.ProjectMember{}).Where("project_id = ? AND user_id = ?", newProjectID, user.ID).Count(&n)
			if n == 0 {
				newProjectID = 0
			}
		}
	}
	newCategoryID := doc.CategoryID
	if newCategoryID != 0 {
		var cat model.Category
		if a.DB.First(&cat, newCategoryID).Error != nil || cat.OwnerID != user.ID {
			newCategoryID = 0
		}
	}
	r := []rune(doc.Title)
	if len(r) > 250 {
		r = r[:250]
	}
	newDoc := model.Document{
		Title:       string(r) + "（副本）",
		Version:     derivedDocVersion(0), // 副本从 v1.0.0 重新起算
		Slug:        util.RandomSlug(8),
		Type:        doc.Type,
		Content:     doc.Content,
		OwnerID:     user.ID,
		UpdatedByID: user.ID,
		UpdatedVia:  openapiVia(c),
		ProjectID:   newProjectID,
		CategoryID:  newCategoryID,
	}
	stampCreatorGeoFromCtx(c, &newDoc)
	for {
		var n int64
		a.DB.Unscoped().Model(&model.Document{}).Where("slug = ?", newDoc.Slug).Count(&n)
		if n == 0 {
			break
		}
		newDoc.Slug = util.RandomSlug(8)
	}
	if err := a.DB.Create(&newDoc).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "复制失败"})
		return
	}
	// HTML 整站：站点文件按原文档前缀存储，需复制到新前缀并重写 manifest，
	// 否则删除原文档或整站替换时会连坐副本（站点文件 404）
	if doc.Type == model.DocTypeHTML {
		if err := a.duplicateHTMLSite(c, doc, &newDoc); err != nil {
			// 复制残品物理删除（duplicateHTMLSite 已自清站点文件），不进回收站
			a.DB.Unscoped().Delete(&model.Document{}, newDoc.ID)
			log.Printf("[doc] 复制 HTML 整站失败 doc=%d -> %d: %v", doc.ID, newDoc.ID, err)
			c.JSON(http.StatusInternalServerError, gin.H{"error": "复制站点文件失败"})
			return
		}
	}
	a.reindexDocAsync(newDoc.ID) // 写时双写新副本
	c.JSON(http.StatusOK, gin.H{"data": gin.H{"id": newDoc.ID, "title": newDoc.Title}})
}

// TransferDoc 文档转让（仅文档属主）：将 OwnerID 改为目标项目成员，原属主降为项目 edit。
// 请求体 {user_id}；文档须归属项目，目标须为该项目属主或成员且非本人。
func (a *App) TransferDoc(c *gin.Context) {
	doc := a.loadDoc(c)
	if doc == nil {
		return
	}
	user := middleware.CurrentUser(c)
	if user == nil || user.ID != doc.OwnerID {
		c.JSON(http.StatusForbidden, gin.H{"error": errDocForbidden})
		return
	}
	if doc.ProjectID == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "仅项目内文档可转让"})
		return
	}
	var req struct {
		UserID uint `json:"user_id"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || req.UserID == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": errParam})
		return
	}
	if req.UserID == user.ID {
		c.JSON(http.StatusBadRequest, gin.H{"error": "不能转让给自己"})
		return
	}
	var project model.Project
	if a.DB.First(&project, doc.ProjectID).Error != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "文档所属项目不存在"})
		return
	}
	var target model.User
	if err := a.DB.Where("id = ? AND status = ?", req.UserID, model.StatusEnabled).First(&target).Error; err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "用户不存在或已禁用"})
		return
	}
	if !a.isProjectParticipant(project.ID, target.ID) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "目标用户不是当前项目成员"})
		return
	}
	formerOwnerID := doc.OwnerID
	err := a.DB.Transaction(func(tx *gorm.DB) error {
		// 按 id 更新，避免 Model(doc) 带上 Preload 的 Owner 关联把 owner_id 写回旧值
		if err := tx.Model(&model.Document{}).Where("id = ?", doc.ID).Updates(map[string]any{
			"owner_id":      target.ID,
			"updated_by_id": user.ID,
			"updated_via":   openapiVia(c),
		}).Error; err != nil {
			return err
		}
		// 原属主若已是项目属主，projectRole 已等同 edit，无需写入成员表
		if formerOwnerID == project.OwnerID {
			return nil
		}
		var m model.ProjectMember
		err := tx.Where("project_id = ? AND user_id = ?", project.ID, formerOwnerID).First(&m).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return tx.Create(&model.ProjectMember{
				ProjectID: project.ID, UserID: formerOwnerID, Role: model.MemberRoleEdit,
			}).Error
		}
		if err != nil {
			return err
		}
		if m.Role != model.MemberRoleEdit {
			return tx.Model(&m).Update("role", model.MemberRoleEdit).Error
		}
		return nil
	})
	if err != nil {
		log.Printf("[doc] 转让失败 doc=%d -> user=%d: %v", doc.ID, target.ID, err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "转让失败"})
		return
	}
	doc.OwnerID = target.ID
	a.reindexDocAsync(doc.ID)
	c.JSON(http.StatusOK, gin.H{"data": gin.H{
		"id": doc.ID, "owner_id": target.ID,
		"owner_username": target.Username, "owner_nickname": target.DisplayName(),
	}})
}

// isProjectParticipant 是否为项目属主或 project_members 表中的成员
func (a *App) isProjectParticipant(projectID, userID uint) bool {
	if projectID == 0 || userID == 0 {
		return false
	}
	var proj model.Project
	if a.DB.Select("owner_id").First(&proj, projectID).Error != nil {
		return false
	}
	if proj.OwnerID == userID {
		return true
	}
	var n int64
	a.DB.Model(&model.ProjectMember{}).Where("project_id = ? AND user_id = ?", projectID, userID).Count(&n)
	return n > 0
}

// DeleteShare 关闭分享（属主级操作）
func (a *App) DeleteShare(c *gin.Context) {
	doc := a.loadDoc(c)
	if doc == nil {
		return
	}
	if !a.requireDocOwner(c, doc) {
		return
	}
	a.DB.Where("document_id = ?", doc.ID).Delete(&model.Share{})
	a.DB.Where("document_id = ?", doc.ID).Delete(&model.ShareAccessRequest{})
	doc.IsShared = false
	a.DB.Save(doc)
	a.reindexDocAsync(doc.ID) // is_shared 变更写时双写
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// contentHasFence 判断 Markdown 是否含指定语言的围栏块（行首 ```lang）
func contentHasFence(content, lang string) bool {
	if content == "" || lang == "" {
		return false
	}
	needle := "```" + lang
	for i := 0; i < len(content); {
		j := strings.Index(content[i:], needle)
		if j < 0 {
			return false
		}
		abs := i + j
		atLineStart := abs == 0 || content[abs-1] == '\n'
		rest := abs + len(needle)
		okTail := rest >= len(content) || content[rest] == '\n' || content[rest] == '\r' || content[rest] == ' ' || content[rest] == '\t'
		if atLineStart && okTail {
			return true
		}
		i = abs + 1
	}
	return false
}

// detectEmbedTags 按当前页文档 ID 用 LIKE 探测围栏，不把 Content 拉进列表实体
func detectEmbedTags(db *gorm.DB, docs []model.Document) map[uint][]string {
	out := make(map[uint][]string, len(docs))
	if db == nil || len(docs) == 0 {
		return out
	}
	ids := make([]uint, len(docs))
	for i, d := range docs {
		ids[i] = d.ID
	}
	mark := func(lang, tag string) {
		var hit []uint
		// 只取 id：LIKE/ILIKE 在服务端过滤，避免 SELECT content
		op := database.LikeOp(db)
		db.Model(&model.Document{}).
			Where("id IN ? AND (content "+op+" ? OR content "+op+" ?)", ids, "```"+lang+"%", "%\n```"+lang+"%").
			Pluck("id", &hit)
		for _, id := range hit {
			out[id] = append(out[id], tag)
		}
	}
	mark("mindmap", "docs.tagMindmap")
	mark("excalidraw", "docs.tagBoard")
	mark("drawio", "docs.tagDrawio")
	return out
}
