# admin-settings

## Purpose
管理员的用户管理、系统设置、LLM 配置，以及所有登录用户可见的仪表盘。

## Requirements

### Requirement: 用户管理
系统应允许管理员创建、编辑、删除用户、重置密码、改角色与状态、解锁、重置 TOTP；管理员可查看全部用户选项用于成员 / 转让选择。

#### Scenario: 停用用户
- **WHEN** 管理员把某用户状态设为停用
- **THEN** 该用户无法登录，已登录会话失效

### Requirement: 系统设置
系统应允许管理员在 `/console/settings` 配置站点名称、Logo、对外域名、drawio 地址、申请查看开关、注册方式、第三方登录、SMTP、文件存储（本地 / RustFS / COS）与 OAuth 代理，并提供 SMTP / RustFS / COS / OAuth 代理连通性测试；系统设置非空时优先于环境变量 / config.yaml。

#### Scenario: 测试发信
- **WHEN** 管理员填写 SMTP 后点击「测试发信」
- **THEN** 系统发送测试邮件并返回成功或具体错误

### Requirement: LLM 配置
系统应允许管理员维护多个 LLM 配置（对话接口与可选的独立向量模型），测试连通、拉取模型列表、设置默认配置。

#### Scenario: 设置默认配置
- **WHEN** 管理员把某配置设为默认
- **THEN** AI 对话与向量模型均使用该配置（向量模型可单独覆盖）

### Requirement: 仪表盘
系统应向用户展示文档数、分享数、关联项目数，管理员额外看到用户数；显示最近更新文档与待审申请，可直接通过 / 拒绝。

#### Scenario: 待审申请弹窗
- **WHEN** 用户有待处理的访问申请并进入仪表盘
- **THEN** 弹出待审列表，点击「通过」即完成审批
