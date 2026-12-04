# 任务: add-openapi-whoami

## 1. 准备

- [x] 1.1 在 `internal/handler/openapi.go` 的 `RequireAppKey` 校验通过处 `c.Set(ctxOpenAppKey, appKey)`，并定义常量 `ctxOpenAppKey`
  - **Requirements**: 当前身份查询

## 2. 实现

- [x] 2.1 在 `internal/handler/openapi.go` 新增 `(*App).OpenMe`：字段白名单 `id / username / nickname / role / status / app_key`，不直接序列化 `User`
  - **Requirements**: 当前身份查询
- [x] 2.2 在 `internal/router/router.go` 的 `open` 组最前面注册 `open.GET("/me", app.OpenMe)`
  - **Requirements**: 当前身份查询
- [x] 2.3 在 `mcp/mcp-server.js` 的 `TOOLS` 最前面新增 `docshare_whoami`（无参数，`apiCall('GET', '/openapi/v1/me')`），并同步到分发副本 `D:\code\mcp\doc-share\mcp-server.js`
  - **Requirements**: 工具集
- [x] 2.4 `internal/handler/apidoc.go` 新增分组 `apidoc.gMe`（含响应示例）；`web/templates/mcpdoc.html` 工具表加 `docshare_whoami` 一行；`web/locales/zh-CN.json`、`en-US.json`、`zh-TW.json` 补 `apidoc.gMe / ep.me / ep.tMe / mcpdoc.tWhoami`
  - **Requirements**: 当前身份查询, 工具集

## 3. 测试与收尾

- [x] 3.1 新增 `internal/handler/openapi_me_test.go`：有效密钥返回恰好六个字段、不含邮箱 / 手机号 / Secret；停用密钥被拒
  - **Requirements**: 当前身份查询
- [x] 3.2 `go build ./...`、`go test ./internal/...`、`node --check mcp/mcp-server.js`，三个 locale JSON 可解析
  - **Requirements**: 当前身份查询, 工具集
- [x] 3.3 stdio 驱动 MCP 调用 `docshare_whoami`：返回开放 API 原文，字段与 3.1 一致；清空密钥配置后调用返回「未配置密钥」错误而不崩溃
  - **Requirements**: 工具集
- [x] 3.4 本地渲染 `/console/apidoc` 与 `/console/mcpdoc`，确认「当前身份」分组与 `docshare_whoami` 行在三种语言下显示正常
  - **Requirements**: 当前身份查询, 工具集
