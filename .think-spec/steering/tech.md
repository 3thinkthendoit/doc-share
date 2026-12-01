# 技术约定

## 技术栈

- Go 1.26 + Gin v1.12；GORM v1.31，驱动 MySQL 8（默认）或 PostgreSQL（`DOC_SHARE_DB_DRIVER=postgres`，含 pgvector 全文 / 向量检索）
- 前端：服务端渲染 HTML 模板 + 原生 JS / CSS，无前端构建步骤；`web/templates`、`web/static`、`web/locales` 通过 `go:embed` 嵌入
- 检索：`internal/search` 链路 ES（可选）→ PG 全文（`pgfts.go`）→ MySQL `LIKE`；`internal/rag` 负责 Markdown 分块与向量召回（RRF 融合）
- 向量服务：Docker all-in-one 内置 `deploy/embed/`（fastembed + bge-small-zh），或控制台「LLM 配置」的向量模型
- 配置：`config.yaml`，环境变量 `DOC_SHARE_*` 覆盖，支持 `${VAR:-默认值}` 占位符
- MCP：`mcp/mcp-server.js` 零依赖 Node stdio 服务

## 编码约定

- 路由统一注册在 `internal/router/router.go`；新路由要同步补 `routes_register_test.go` 的断言
- handler 在 `internal/handler/<领域>.go`，业务尽量下沉到 `internal/<领域>` 包（`search` / `rag` / `session` / `storage` / `llm` / `convert` / `export`）
- 开放 API：请求体严格解码（`openapi.go`），错误用统一错误码 / HTTP 状态，不在响应里回显密钥或绝对路径
- 所有内容写入走乐观锁：客户端带 `base_version`（= `content_version`），不匹配返回 409；`force` 只供用户明确选择「覆盖」时使用
- 日志用标准 `log`，前缀 `[模块名]`（如 `[openapi]`、`[chat-trash]`）；中文注释
- i18n：新增界面文案同时补 `web/locales` 三种语言

## 测试策略

- `go test ./...`（85 个 `_test.go`，`internal/...`）；handler 测试用 httptest + 内存 / 测试库
- `internal/router/routes_register_test.go` 守护路由注册；`mcp/mcp-server.js` 的行为改动至少手动用 stdio 驱动验证一次工具调用
- 新增 / 修改接口必须带 handler 测试：正常路径 + 至少一条异常路径（鉴权、参数校验、版本冲突）
- 导出 / 导入相关改动需在官方 Docker 镜像里复验（Chromium、字体依赖）

## 禁止事项

- 不引入前端构建步骤与重型前端框架
- 不把密钥、本机绝对路径写进对外文档或日志
- 不绕过乐观锁静默覆盖内容；不在 MySQL 权限校验之外直接信任 ES / 向量结果（检索结果必须回表按权限过滤）
- 不在 Docker 镜像外依赖 Pandoc / Chromium 做 Markdown 导出
