package handler

import (
	"strings"

	"github.com/gin-gonic/gin"
)

// apiParam 接口参数说明（In: path / query / body）
type apiParam struct {
	Name    string
	In      string
	DescKey string
}

// apiEndpoint 单个接口：方法徽章、路径、说明（i18n key）、参数表、请求/响应示例
type apiEndpoint struct {
	Method      string
	Class       string // 方法小写，用于 CSS 配色
	Path        string
	DescKey     string // 卡片说明（较详细）
	LabelKey    string // 侧边目录短标签（业务化命名，如「新增分类」）
	Anchor      string // 页内锚点 id，供侧边目录跳转/滚动高亮
	Params      []apiParam
	ReqExample  string // 请求示例（格式化 JSON；非 JSON 格式时设 CodeLang）
	RespExample string // 响应示例（格式化 JSON）
	CodeLang    string // 示例代码语言标签（默认 JSON；multipart 等非 JSON 示例设为 HTTP，不做 JSON 高亮）
}

// apiGroup 按资源分组的接口列表
type apiGroup struct {
	GroupKey string
	Anchor   string // 分组标题锚点
	Items    []apiEndpoint
}

// apiErrorRow 错误码表行：HTTP 状态码 + error 原文
type apiErrorRow struct {
	Code int
	Msg  string
}

// apiErrorGroup 错误码分组（通用 / 业务）
type apiErrorGroup struct {
	Key  string
	Rows []apiErrorRow
}

const openAPIBase = "/openapi/v1"

// openAPIGroups 开放平台接口清单，与 router.go 的 /openapi/v1 路由一一对应。
// 新增接口时同步维护此表即可，模板自动渲染。
func openAPIGroups() []apiGroup {
	return []apiGroup{
		{GroupKey: "apidoc.gMe", Items: []apiEndpoint{
			{Method: "GET", Path: openAPIBase + "/me", DescKey: "ep.me", LabelKey: "ep.tMe",
				RespExample: `{
  "data": {
    "id": 3,
    "username": "okgogogo",
    "nickname": "我是一个动词",
    "role": "viewer",
    "status": 1,
    "app_key": "ak_xxxxxxxx"
  }
}`},
		}},
		{GroupKey: "apidoc.gCats", Items: []apiEndpoint{
			{Method: "GET", Path: openAPIBase + "/categories", DescKey: "ep.catList", LabelKey: "ep.tCatList",
				RespExample: `{
  "data": [
    {
      "id": 1,
      "name": "产品文档",
      "sort": 0,
      "owner_id": 2,
      "doc_count": 5
    }
  ]
}`},
			{Method: "POST", Path: openAPIBase + "/categories", DescKey: "ep.catCreate", LabelKey: "ep.tCatCreate",
				ReqExample: `{
  "name": "产品文档",
  "sort": 0
}`,
				RespExample: `{
  "data": {
    "id": 1,
    "name": "产品文档",
    "sort": 0,
    "owner_id": 2,
    "doc_count": 0
  }
}`},
			{Method: "PUT", Path: openAPIBase + "/categories/:id", DescKey: "ep.catUpdate", LabelKey: "ep.tCatUpdate",
				ReqExample: `{
  "name": "产品文档（改名）",
  "sort": 10
}`,
				RespExample: `{
  "data": {
    "id": 1,
    "name": "产品文档（改名）",
    "sort": 10,
    "owner_id": 2,
    "doc_count": 5
  }
}`},
			{Method: "DELETE", Path: openAPIBase + "/categories/:id", DescKey: "ep.catDelete", LabelKey: "ep.tCatDelete",
				RespExample: `{
  "ok": true
}`},
		}},
		{GroupKey: "apidoc.gProjects", Items: []apiEndpoint{
			{Method: "GET", Path: openAPIBase + "/projects", DescKey: "ep.projList", LabelKey: "ep.tProjList",
				RespExample: `{
  "data": [
    {
      "id": 3,
      "name": "2026 规划",
      "description": "年度规划文档",
      "owner_id": 2,
      "doc_count": 8,
      "created_at": "2026-01-05T10:00:00+08:00",
      "updated_at": "2026-09-01T14:30:00+08:00"
    }
  ]
}`},
			{Method: "POST", Path: openAPIBase + "/projects", DescKey: "ep.projCreate", LabelKey: "ep.tProjCreate",
				ReqExample: `{
  "name": "2026 规划",
  "description": "年度规划文档"
}`,
				RespExample: `{
  "data": {
    "id": 3,
    "name": "2026 规划",
    "description": "年度规划文档",
    "owner_id": 2,
    "doc_count": 0,
    "created_at": "2026-09-24T09:00:00+08:00",
    "updated_at": "2026-09-24T09:00:00+08:00"
  }
}`},
			{Method: "PUT", Path: openAPIBase + "/projects/:id", DescKey: "ep.projUpdate", LabelKey: "ep.tProjUpdate",
				ReqExample: `{
  "name": "2026 规划（修订）",
  "description": "年度规划与里程碑"
}`,
				RespExample: `{
  "data": {
    "id": 3,
    "name": "2026 规划（修订）",
    "description": "年度规划与里程碑",
    "owner_id": 2,
    "doc_count": 8,
    "updated_at": "2026-09-24T10:00:00+08:00"
  }
}`},
			{Method: "DELETE", Path: openAPIBase + "/projects/:id", DescKey: "ep.projDelete", LabelKey: "ep.tProjDelete",
				RespExample: `{
  "ok": true
}`},
		}},
		{GroupKey: "apidoc.gDocs", Items: []apiEndpoint{
			{Method: "GET", Path: openAPIBase + "/docs", DescKey: "ep.docList", LabelKey: "ep.tDocList",
				RespExample: `{
  "data": [
    {
      "id": 12,
      "title": "接入指南",
      "version": "v1.0.0",
      "slug": "aB3xY9kQ",
      "owner_id": 2,
      "project_id": 3,
      "category_id": 1,
      "is_shared": false,
      "view_count": 16,
      "created_at": "2026-08-12T09:20:00+08:00",
      "updated_at": "2026-09-20T18:02:00+08:00"
    }
  ],
  "total": 42,
  "page": 1,
  "size": 20
}`},
			{Method: "GET", Path: openAPIBase + "/docs/:id", DescKey: "ep.docGet", LabelKey: "ep.tDocGet",
				RespExample: `{
  "data": {
    "id": 12,
    "title": "接入指南",
    "version": "v1.0.0",
    "slug": "aB3xY9kQ",
    "type": "markdown",
    "content": "# 接入指南\n\n正文 Markdown…",
    "owner_id": 2,
    "project_id": 3,
    "category_id": 1,
    "is_shared": false,
    "view_count": 16,
    "created_at": "2026-08-12T09:20:00+08:00",
    "updated_at": "2026-09-20T18:02:00+08:00"
  }
}`},
			{Method: "POST", Path: openAPIBase + "/docs", DescKey: "ep.docCreate", LabelKey: "ep.tDocCreate",
				ReqExample: `{
  "title": "接入指南",
  "type": "markdown",
  "content": "# 接入指南\n\n正文 Markdown…",
  "project_id": 3,
  "category_id": 1
}`,
				RespExample: `{
  "data": {
    "id": 12,
    "title": "接入指南",
    "version": "v1.0.0",
    "slug": "aB3xY9kQ",
    "content": "# 接入指南\n\n正文 Markdown…",
    "owner_id": 2,
    "project_id": 3,
    "category_id": 1,
    "is_shared": false,
    "view_count": 0
  }
}`},
			{Method: "POST", Path: openAPIBase + "/docs/from-url", DescKey: "ep.docImportURL", LabelKey: "ep.tDocImportURL",
				ReqExample: `{
  "url": "https://example.com/guide",
  "title": "接入指南",
  "project_id": 3,
  "category_id": 1
}`,
				RespExample: `{
  "data": {
    "id": 14,
    "title": "接入指南",
    "version": "v1.0.0",
    "slug": "mN4pQ8sT",
    "type": "markdown",
    "content": "正在从链接导入，完成后正文会自动出现。\n\n> 来源：https://example.com/guide\n",
    "owner_id": 2,
    "project_id": 3,
    "category_id": 1,
    "is_shared": false,
    "view_count": 0
  },
  "importing": true
}`},
			{Method: "POST", Path: openAPIBase + "/docs/html", DescKey: "ep.docCreateHTML", LabelKey: "ep.tDocCreateHTML", CodeLang: "HTTP",
				ReqExample: `Content-Type: multipart/form-data; boundary=----docshare

------docshare
Content-Disposition: form-data; name="title"

产品官网
------docshare
Content-Disposition: form-data; name="file"; filename="dist.zip"
Content-Type: application/zip

<zip 二进制内容>
------docshare--`,
				RespExample: `{
  "data": {
    "id": 13,
    "title": "产品官网",
    "slug": "kQ3xZ9mP",
    "type": "html",
    "content": "{\"prefix\":\"html/13/ab3f/\",\"entry\":\"index.html\",\"files\":[\"index.html\"]}",
    "owner_id": 2,
    "project_id": 3,
    "category_id": 1,
    "is_shared": false,
    "view_count": 0
  }
}`},
			{Method: "POST", Path: openAPIBase + "/docs/html-page", DescKey: "ep.docCreateHTMLPage", LabelKey: "ep.tDocCreateHTMLPage",
				ReqExample: `{
  "title": "一年级数学卷",
  "html": "<!DOCTYPE html><html><head><meta charset=\"utf-8\"><style>body{font-family:sans-serif}</style></head><body><h1>试卷</h1></body></html>",
  "project_id": 3,
  "category_id": 1
}`,
				RespExample: `{
  "data": {
    "id": 15,
    "title": "一年级数学卷",
    "slug": "pL7nR2wX",
    "type": "html",
    "content": "{\"prefix\":\"html/15/cd9e/\",\"entry\":\"index.html\",\"files\":[\"index.html\"],\"size\":120,\"count\":1}",
    "owner_id": 2,
    "project_id": 3,
    "category_id": 1,
    "is_shared": false,
    "view_count": 0
  }
}`},
			{Method: "GET", Path: openAPIBase + "/docs/:id/html-page", DescKey: "ep.docGetHTMLPage", LabelKey: "ep.tDocGetHTMLPage",
				ReqExample: ``,
				RespExample: `{
  "data": {
    "id": 15,
    "title": "一年级数学卷",
    "type": "html",
    "html": "<!DOCTYPE html><html>…</html>",
    "content_version": 0,
    "version": "v1.0.0",
    "project_id": 3,
    "category_id": 1
  }
}`},
			{Method: "PUT", Path: openAPIBase + "/docs/:id/html-page", DescKey: "ep.docReplaceHTMLPage", LabelKey: "ep.tDocReplaceHTMLPage",
				ReqExample: `{
  "html": "<!DOCTYPE html><html><head><meta charset=\"utf-8\"></head><body><h1>修订版</h1></body></html>",
  "base_version": 0
}`,
				RespExample: `{
  "data": {
    "id": 15,
    "content_version": 1,
    "version": "v1.0.1",
    "manifest": {
      "prefix": "html/15/ef12/",
      "entry": "index.html",
      "files": ["index.html"],
      "size": 98,
      "count": 1
    }
  }
}`},
			{Method: "PUT", Path: openAPIBase + "/docs/:id", DescKey: "ep.docUpdate", LabelKey: "ep.tDocUpdate",
				ReqExample: `{
  "title": "接入指南（修订）",
  "content": "# 接入指南 v2\n\n更新后的正文…",
  "project_id": 0,
  "category_id": 1
}`,
				RespExample: `{
  "data": {
    "id": 12,
    "title": "接入指南（修订）",
    "version": "v1.0.1",
    "slug": "aB3xY9kQ",
    "type": "markdown",
    "content": "# 接入指南 v2\n\n更新后的正文…",
    "owner_id": 2,
    "project_id": 0,
    "category_id": 1,
    "is_shared": false,
    "view_count": 16
  }
}`},
			{Method: "DELETE", Path: openAPIBase + "/docs/:id", DescKey: "ep.docDelete", LabelKey: "ep.tDocDelete",
				RespExample: `{
  "ok": true
}`},
			{Method: "GET", Path: openAPIBase + "/docs/:id/share", DescKey: "ep.shareGet", LabelKey: "ep.tShareGet",
				RespExample: `{
  "data": {
    "enabled": true,
    "url": "https://example.com/s/0123abcd0123abcd0123abcd0123abcd",
    "share_token": "0123abcd0123abcd0123abcd0123abcd",
    "has_password": true,
    "can_edit": false,
    "expire_at": null
  }
}`},
			{Method: "POST", Path: openAPIBase + "/docs/:id/share", DescKey: "ep.shareSet", LabelKey: "ep.tShareSet",
				ReqExample: `{
  "enabled": true,
  "can_edit": false,
  "password": "a1b2c3",
  "expire_days": 7
}`,
				RespExample: `{
  "ok": true,
  "enabled": true,
  "url": "https://example.com/s/0123abcd0123abcd0123abcd0123abcd",
  "hasPassword": false
}`},
			{Method: "DELETE", Path: openAPIBase + "/docs/:id/share", DescKey: "ep.shareDelete", LabelKey: "ep.tShareDel",
				RespExample: `{
  "ok": true
}`},
		}},
		{GroupKey: "apidoc.gTemplates", Items: []apiEndpoint{
			{Method: "GET", Path: openAPIBase + "/templates", DescKey: "ep.tplList", LabelKey: "ep.tTplList",
				RespExample: `{
  "data": [
    {
      "id": 5,
      "name": "周报模板",
      "type": "markdown",
      "owner_id": 2,
      "project_id": 3,
      "category_id": 1,
      "created_at": "2026-09-28T10:00:00+08:00",
      "updated_at": "2026-09-28T10:00:00+08:00"
    }
  ],
  "total": 1,
  "page": 1,
  "size": 20
}`},
			{Method: "GET", Path: openAPIBase + "/templates/:id", DescKey: "ep.tplGet", LabelKey: "ep.tTplGet",
				RespExample: `{
  "data": {
    "id": 5,
    "name": "周报模板",
    "type": "markdown",
    "content": "# 周报\n\n## 本周进展\n…",
    "owner_id": 2,
    "project_id": 3,
    "category_id": 1
  }
}`},
			{Method: "POST", Path: openAPIBase + "/templates", DescKey: "ep.tplCreate", LabelKey: "ep.tTplCreate",
				ReqExample: `{
  "name": "周报模板",
  "type": "markdown",
  "content": "# 周报\n\n## 本周进展\n…",
  "project_id": 3,
  "category_id": 1
}`,
				RespExample: `{
  "data": {
    "id": 5,
    "name": "周报模板",
    "type": "markdown",
    "owner_id": 2,
    "project_id": 3,
    "category_id": 1
  }
}`},
			{Method: "PUT", Path: openAPIBase + "/templates/:id", DescKey: "ep.tplUpdate", LabelKey: "ep.tTplUpdate",
				ReqExample: `{
  "name": "周报模板（修订）",
  "content": "# 周报 v2\n…"
}`,
				RespExample: `{
  "data": {
    "id": 5,
    "name": "周报模板（修订）",
    "type": "markdown",
    "owner_id": 2,
    "project_id": 3,
    "category_id": 1
  }
}`},
			{Method: "DELETE", Path: openAPIBase + "/templates/:id", DescKey: "ep.tplDelete", LabelKey: "ep.tTplDelete",
				RespExample: `{
  "ok": true
}`},
		}},
	}
}

// openAPIErrors 错误码清单：文案引用 errmsg.go 共享常量，与 handler 返回自动同步。
func openAPIErrors() []apiErrorGroup {
	return []apiErrorGroup{
		{Key: "apidoc.errCommon", Rows: []apiErrorRow{
			{401, errMissingSigHeaders},
			{401, errTimestampBad},
			{401, errNonceLen},
			{401, errAppKeyBad},
			{400, errBodyTooLarge},
			{401, errSigBad},
			{401, errNonceReplay},
			{401, errOwnerBad},
		}},
		{Key: "apidoc.errBiz", Rows: []apiErrorRow{
			{400, errParam},
			{400, errTitleEmpty},
			{400, errProjCatBad},
			{400, errProjRefBad},
			{400, errCatRefBad},
			{400, errContentNUL},
			{400, errCatDupCreate},
			{400, errCatDupUpdate},
			{400, errCatIDBad},
			{400, errProjIDBad},
			{403, errCatForbidden},
			{403, errProjForbidden},
			{403, errDocForbidden},
			{404, errCatNotFound},
			{404, errProjNotFound},
			{404, errDocNotFound},
			{400, errTplNameEmpty},
			{400, errTplNameLong},
			{400, errTplTypeBad},
			{400, errTplContentBig},
			{400, errTplIDBad},
			{403, errTplForbidden},
			{404, errTplNotFound},
			{500, errCreateFail},
			{500, errUpdateFail},
			{500, errDeleteFail},
		}},
	}
}

// buildAPIGroups 为接口与分组生成页内锚点
func buildAPIGroups() []apiGroup {
	groups := openAPIGroups()
	for gi := range groups {
		g := &groups[gi]
		g.Anchor = "epg-" + strings.ToLower(strings.TrimPrefix(g.GroupKey, "apidoc.g"))
		for ii := range g.Items {
			it := &g.Items[ii]
			suffix := strings.TrimPrefix(it.Path, openAPIBase) // 如 /categories/:id
			anchor := strings.ToLower(strings.ReplaceAll(it.Method+suffix, "/", "-"))
			anchor = strings.ReplaceAll(anchor, ":", "")
			it.Anchor = anchor
			it.Class = strings.ToLower(it.Method)
		}
	}
	return groups
}

// APIDocPage 开放平台 API 对接文档页
func (a *App) APIDocPage(c *gin.Context) {
	a.render(c, "apidoc.html", gin.H{
		"title":     "API 文档",
		"groups":    buildAPIGroups(),
		"errGroups": openAPIErrors(),
		"BaseURL":   a.siteBaseURL(c), // 系统设置的系统域名，留空取当前访问域名
	})
}

// MCPDocPage MCP 使用文档页（AI 客户端接入指引）
func (a *App) MCPDocPage(c *gin.Context) {
	a.render(c, "mcpdoc.html", gin.H{
		"title":   "MCP 使用文档",
		"BaseURL": a.siteBaseURL(c), // 配置示例里的站点地址，留空取当前访问域名
	})
}
