# openapi

## Purpose
`/openapi/v1` 签名开放 API，让外部脚本与 AI 工具以 API 密钥属主的权限管理文档、项目、分类、模板与分享。

## Requirements

### Requirement: HMAC 签名认证
系统应要求开放 API 请求携带 `X-App-Key / X-Timestamp / X-Nonce / X-Signature`；签名 = HMAC-SHA256(secret, appKey、METHOD、path（不含 query）、timestamp、nonce、hex(sha256(body)) 以换行连接)；nonce 长度 8~64 且不可重放；密钥停用后请求被拒。

#### Scenario: 缺少签名头
- **WHEN** 请求未携带任一签名头
- **THEN** 返回 401「缺少签名头：X-App-Key / X-Timestamp / X-Nonce / X-Signature」

#### Scenario: 重放 nonce
- **WHEN** 同一 nonce 再次使用
- **THEN** 返回 401「nonce 已使用，疑似重放请求」

### Requirement: 资源完整 CRUD
系统应在开放 API 提供分类、项目、文档、模板、分享的列表 / 创建 / 更新 / 删除接口，权限等同密钥属主（viewer 的密钥只能操作自己的资源）。

#### Scenario: 操作他人文档
- **WHEN** 密钥属主不是文档属主且无项目成员权限
- **THEN** 返回 404 文档不存在

### Requirement: 文档导入与 HTML 单页
系统应提供 `POST /docs/from-url`（从 URL 抓取）与 HTML 单页接口：创建（`POST /docs/html-page`）、读取（`GET`）、整体替换（`PUT`，须带当前 `content_version` 作为 `base_version`，不匹配返回 409 且保留旧文件）。

#### Scenario: 过期 base_version
- **WHEN** 替换 HTML 单页时 `base_version` 不等于当前 `content_version`
- **THEN** 返回 409 冲突，旧页面文件不变

### Requirement: 分享管理
系统应允许通过开放 API 开启（可带密码）、读取、关闭文档分享。

#### Scenario: 开启带密码分享
- **WHEN** `POST /docs/:id/share` 带密码
- **THEN** 返回分享 token，访客需密码才能阅读

### Requirement: 站内 API 文档
系统应提供 `/console/apidoc`（签名算法与接口）、`/console/mcpdoc`、`/console/oauthdoc` 说明页。

#### Scenario: 查看签名说明
- **WHEN** 登录用户打开 `/console/apidoc`
- **THEN** 看到签名算法、错误码与各接口说明

### Requirement: API 密钥管理
系统应允许用户在 `/console/apikeys` 创建密钥（Secret 仅显示一次）、启用 / 停用、重置 Secret、删除。

#### Scenario: 停用密钥
- **WHEN** 用户停用某密钥后用其签名请求
- **THEN** 请求被拒绝

### Requirement: 当前身份查询
系统应提供 `GET /openapi/v1/me`，返回当前 AppKey 属主的 `id / username / nickname / role / status` 与本次请求使用的 `app_key`；不得返回邮箱、手机号、头像等其他个人资料，也不得返回 Secret。

#### Scenario: 查询当前身份
- **WHEN** 以有效密钥签名请求 `GET /openapi/v1/me`
- **THEN** 返回 200，`data` 只含 `id / username / nickname / role / status / app_key`

#### Scenario: 密钥已停用
- **WHEN** 用已停用的密钥签名请求 `GET /openapi/v1/me`
- **THEN** 请求被拒绝，与其他开放接口一致

