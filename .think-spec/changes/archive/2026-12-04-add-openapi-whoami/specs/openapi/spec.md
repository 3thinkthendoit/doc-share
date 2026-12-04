# openapi

## ADDED Requirements

### Requirement: 当前身份查询
系统应提供 `GET /openapi/v1/me`，返回当前 AppKey 属主的 `id / username / nickname / role / status` 与本次请求使用的 `app_key`；不得返回邮箱、手机号、头像等其他个人资料，也不得返回 Secret。

#### Scenario: 查询当前身份
- **WHEN** 以有效密钥签名请求 `GET /openapi/v1/me`
- **THEN** 返回 200，`data` 只含 `id / username / nickname / role / status / app_key`

#### Scenario: 密钥已停用
- **WHEN** 用已停用的密钥签名请求 `GET /openapi/v1/me`
- **THEN** 请求被拒绝，与其他开放接口一致
