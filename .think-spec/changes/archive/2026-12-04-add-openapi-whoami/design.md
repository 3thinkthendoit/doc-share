# 设计: add-openapi-whoami

## 现状
- 开放 API 挂在 `internal/router/router.go` 的 `open` 路由组（`/openapi/v1`），统一经 `handler.RequireAppKey` 做签名校验：通过后把用户写进上下文（`middleware.CurrentUser(c)` 可取），并设置 `viaOpenAPI`。目前没有任何接口能回答「这把密钥是谁的」。
- `mcp/mcp-server.js` 的 `TOOLS` 数组里每个工具是 `{name, description, schema, run}`，`run` 里调 `apiCall(method, path, ...)`，响应 `JSON.parse` 后以 JSON 文本输出；未配置密钥时 `apiCall` 抛「未配置密钥」类错误，走 `isError`。
- 站内文档：`/console/apidoc` 由 `internal/handler/apidoc.go` 的 `apiGroup` 列表渲染，文案走 `web/locales/*.json`；`/console/mcpdoc` 的工具表在 `web/templates/mcpdoc.html`。

## 方案
1. `RequireAppKey` 校验通过后，额外 `c.Set(ctxOpenAppKey, appKey)`，记下本次使用的 AppKey（公开标识，不是 Secret）。
2. 新增 `(*App).OpenMe`（`internal/handler/openapi.go`）：取 `middleware.CurrentUser(c)` 与上面的 AppKey，返回

   ```json
   {"data": {"id": 3, "username": "...", "nickname": "...", "role": "viewer", "status": 1, "app_key": "ak_..."}}
   ```

   字段用白名单逐个列出，不直接序列化 `User` 模型，避免模型以后加字段时被带出（邮箱、手机号、密码哈希等）。
3. 路由：`open.GET("/me", app.OpenMe)`，放在 `open` 组最前面，沿用该组的签名中间件，不另开认证分支。
4. MCP：`mcp-server.js` 的 `TOOLS` 最前面加 `docshare_whoami`，无参数，`run` 里 `return apiCall('GET', '/openapi/v1/me')`。不改 `apiCall`，错误路径与其他工具一致。
5. 文档：`apidoc.go` 新增分组 `apidoc.gMe`（含 `GET /openapi/v1/me` 及响应示例），`mcpdoc.html` 工具表加一行 `docshare_whoami`；新增 i18n key `apidoc.gMe / ep.me / ep.tMe / mcpdoc.tWhoami`，补 zh-CN / en-US / zh-TW。
6. 副本：`D:\code\mcp\doc-share\mcp-server.js` 是 `mcp/mcp-server.js` 的分发副本，改完整文件同步。

选择理由：
- 做成独立的 `/me` 而不是在现有列表里附带：身份查询与资源列表无关，独立接口语义清楚，也不改任何既有响应。
- 返回 `app_key`：便于调用方把「服务端看到的密钥」与本地配置对照，排查配错环境；它是公开标识，泄露风险与请求头里本来就带的值相同。
- 复用 `RequireAppKey`，权限、停用、签名过期等判断与其他接口保持一致，不需要重复实现。

## 数据与接口变更
- 数据库：无。
- 开放 API：新增 `GET /openapi/v1/me`；既有接口无变更。
- MCP：新增工具 `docshare_whoami`（无参数）；既有工具签名与返回值无变更。
- 站内页面：`/console/apidoc` 多一个「当前身份」分组，`/console/mcpdoc` 工具表多一行。

## 对现有规格的影响
与 `specs/` 增量一致：
- `openapi`：ADDED「当前身份查询」。
- `mcp-server`：MODIFIED「工具集」，工具清单加入 `whoami`。

## 风险与权衡
- 信息暴露：响应只含 `id / username / nickname / role / status / app_key`，且只能查自己；风险低于既有的列表接口（后者含他人 `owner`）。白名单写法保证以后加字段不会外泄。
- 兼容性：纯新增，老版 MCP 没有该工具也不受影响；新版 MCP 连接未升级的服务端会得到 404，由调用方（如 think-spec-init）退回到手动询问。
- 副本漂移：`D:\code\mcp\doc-share\mcp-server.js` 与仓库文件需同步，已核对此前仅差本次新增的 8 行。

## 未决事项
无
