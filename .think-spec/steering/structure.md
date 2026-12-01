# 结构约定

## 目录组织

- `main.go`、`cmd/`：入口与启动；`internal/config` 读 `config.yaml` / 环境变量
- `internal/router/router.go`：全部 HTTP 路由（`/console` 管理端、`/s/:token` 分享页、`/ps/:token` 项目分享、`/openapi/v1` 开放 API、`/auth/*`、`/oauth/*`）
- `internal/handler/`：HTTP 处理器，按领域一文件（`doc.go`、`share.go`、`openapi.go`、`chat.go`、`oauth*.go`…）；`errmsg.go` 统一错误文案
- `internal/model`、`internal/database`：GORM 模型与迁移
- `internal/search`（ES / PG 全文 / 同步）、`internal/rag`（分块 + 向量召回）、`internal/llm`（LLM 配置与调用）
- `internal/session`、`internal/middleware`：会话 HMAC、鉴权、分享门禁
- `internal/storage`、`internal/convert`、`internal/export`、`internal/webfetch`、`internal/proxy`、`internal/geoip`、`internal/i18n`、`internal/util`
- `web/`：`templates`（Go 模板）、`static`（JS / CSS）、`locales`（多语言词典）
- `mcp/`：`mcp-server.js`（stdio MCP）、`mcp.config.json`、`mcp.config.example.json`
- `docker/`、`deploy/`、`Dockerfile*`、`docker-compose.pg.yml`：镜像与部署；`deploy/embed/` 内置向量服务

## 新代码放哪里

- 新页面：`web/templates/<页面>.html` + `web/static` 下的 JS / CSS + `internal/handler/page.go` 或领域文件的渲染 handler
- 新站内接口：领域 handler 文件 + `router.go` 的 `admin`（`/console/api/...`）组注册 + `routes_register_test.go`
- 新开放接口：`internal/handler/openapi.go`，同时更新 `/console/apidoc` 文案；需要暴露给 AI 工具时同步 `mcp/mcp-server.js` 与 `/console/mcpdoc`
- 新检索能力：`internal/search`（索引 / 同步）或 `internal/rag`（分块 / 召回）
- 新存储后端：`internal/storage`

## 命名规则

- handler 方法 `func (a *App) <动词><对象>`（`CreateDoc`、`OpenSearchDocs`）；开放 API 统一 `Open` 前缀或挂在 `open` 组
- 环境变量 `DOC_SHARE_<段>_<名>`；配置键在 `config.yaml` 同名小写
- MCP 工具名 `docshare_<动词>_<对象>`（`docshare_search_docs`、`docshare_create_doc`）

## 与 specs 的对应

| capability | 主要目录 |
|---|---|
| `account-auth` | `handler/auth.go`、`oauth*.go`、`totp_login.go`、`account_recovery.go`、`internal/session`、`internal/middleware` |
| `docs-management` | `handler/doc.go`、`upload.go`、`convert.go`、`export.go`、`import_*.go`、`internal/convert`、`internal/export`、`internal/storage` |
| `canvas-and-html-docs` | `handler/ai_canvas.go`、`htmldoc.go` |
| `sharing` | `handler/share.go`、`share_gate.go`、`collab.go`、`comment_agent.go`、`mention.go`、`notify.go`、`message.go`、`internal/middleware/share.go` |
| `projects-categories` | `handler/project.go`、`project_share.go`、`category.go` |
| `templates` | `handler/template.go` |
| `search` | `internal/search`、`internal/rag`、`handler/openapi.go`（`OpenSearchDocs`） |
| `openapi` | `handler/openapi.go`、`handler/apikey.go`、`apidoc.go`、`internal/middleware/auth.go` |
| `mcp-server` | `mcp/mcp-server.js` |
| `admin-settings` | `handler/user.go`、`settings.go`、`llm_config.go`、`page.go`（仪表盘） |
| `ai-chat` | `handler/chat*.go`、`aitools.go`、`internal/llm` |
