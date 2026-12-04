# 提案: add-openapi-whoami

## 为什么
外部脚本与 AI 工具持有 AppKey 后，无法确认这把密钥属于哪个用户、是什么角色，只能靠调用别的接口间接推断。排查「为什么看不到某个项目 / 为什么写入被拒」时尤其需要先确认身份。同时 think-spec-init 需要自动取得「密钥所属用户」，不应再每次问用户。

## 目标
- 开放 API 新增 `GET /openapi/v1/me`，返回当前 AppKey 对应用户的最小身份信息。
- MCP 新增 `docshare_whoami` 工具，调用该接口并原样返回。
- 站内 `/console/apidoc`、`/console/mcpdoc` 补充说明（zh-CN / en-US / zh-TW）。

## 非目标
- 不返回邮箱、手机号、头像等个人资料，与列表接口精简 `owner` 的口径一致。
- 不返回 Secret，也不提供修改身份的能力。
- 不改变现有接口的签名与权限规则。

## 需求

### 需求 1
当已通过签名认证的请求调用 `GET /openapi/v1/me` 时，系统应返回密钥属主的 `id / username / nickname / role / status` 以及本次使用的 `app_key`。

**验收标准:**
- [x] 返回 `data` 恰好含 `id / username / nickname / role / status / app_key` 六个字段
- [x] 不含 `email / phone / avatar` 等其他个人资料，不含 Secret
- [x] 未携带签名头或密钥已停用时，与其他开放接口一样被拒（401）

### 需求 2
当调用 `docshare_whoami` 时，系统应请求 `/openapi/v1/me` 并原样返回响应。

**验收标准:**
- [x] `docshare_whoami` 无需参数，返回开放 API 的 JSON 原文
- [x] 未配置密钥时返回「未配置密钥」的明确错误

## 涉及的 capability
- openapi
- mcp-server

## 开放问题
无

## 外部同步
- think-tpad：工作项 21（`TEST-17`）。
- 验收依据：`internal/handler/openapi_me_test.go`（经真实签名中间件，覆盖 6 字段、无敏感信息、停用密钥 / 属主 / 缺签名头 401）；MCP 经 stdio 对临时内存库服务实测（有效密钥、错误 Secret、未配置密钥）。
