# account-auth

## Purpose
用户注册、登录、第三方登录与账号找回；会话与分享凭证使用 HMAC 签名。

## Requirements

### Requirement: 注册方式由系统设置控制
系统应按管理员配置的注册方式（用户名 / 邮箱验证码 / 手机号）开放注册，并要求图形验证码。

#### Scenario: 邮箱验证码注册
- **WHEN** 管理员开启邮箱注册且用户请求 `/register/email-code`
- **THEN** 系统经 SMTP 发送验证码，注册时校验验证码

#### Scenario: 注册关闭
- **WHEN** 管理员未开启任何注册方式
- **THEN** 注册页不可提交，接口返回错误提示

### Requirement: 密码登录
系统应支持用户名 / 邮箱 + 密码登录；开启了 TOTP 的账号在密码校验后还需提交动态口令（`/login/totp`）。

#### Scenario: 凭据错误
- **WHEN** 用户提交错误的用户名或密码
- **THEN** 返回统一的「用户名或密码错误」，不区分是哪一项错误

#### Scenario: 连续失败锁定
- **WHEN** 同一账号连续失败达到阈值
- **THEN** 账号被锁定，需管理员在用户管理中解锁（`/api/users/:id/unlock`）

### Requirement: 第三方登录
系统应支持 GitHub、Google、Gitee、GitLab、QQ、OIDC 与 OAuth 代理登录，开关与凭据在系统设置配置；提供方已验证邮箱可与本地已验证的同邮箱账号合并。

#### Scenario: 回调命中已验证邮箱
- **WHEN** 提供方回调返回的邮箱与本地账号一致且双方均已验证
- **THEN** 登录本地账号并绑定该提供方

### Requirement: 账号找回
系统应提供忘记用户名、忘记密码、重置密码页面，经邮箱验证码找回。

#### Scenario: 忘记密码
- **WHEN** 用户在 `/forgot-password` 提交已注册邮箱
- **THEN** 系统发送重置凭证，用户在 `/reset-password` 设置新密码

### Requirement: 角色与会话
系统应区分 `admin`（全站管理）与 `viewer`（管理自己的文档与空间）两种角色；会话 Cookie 由 `DOC_SHARE_SESSION_SECRET` HMAC 签名，HTTPS 下可加 `Secure`。

#### Scenario: 未设置会话密钥
- **WHEN** 启动时 `DOC_SHARE_SESSION_SECRET` 为空且未开启 `DOC_SHARE_ALLOW_INSECURE_DEFAULTS`
- **THEN** 服务拒绝启动
