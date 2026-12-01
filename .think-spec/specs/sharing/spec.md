# sharing

## Purpose
把文档或整个项目通过带令牌的链接对外分享，并提供密码、有效期、申请查看、评论与修订等访问控制与协作能力。

## Requirements

### Requirement: 分享链接
系统应为文档生成 `/s/:token` 公开链接，属主可随时关闭撤销（`DELETE /console/api/docs/:id/share`）。

#### Scenario: 开启分享
- **WHEN** 属主调用 `POST /console/api/docs/:id/share`
- **THEN** 返回分享 token，访客可通过 `/s/:token` 访问

#### Scenario: 撤销分享
- **WHEN** 属主关闭分享后访客再访问旧链接
- **THEN** 页面提示分享不存在或已关闭

### Requirement: 访问密码与有效期
系统应支持为分享设置密码（可生成 / 重置）与有效期（永久 / 1 天 / 7 天 / 30 天）；访客提交正确密码后可阅读。

#### Scenario: 密码错误
- **WHEN** 访客在 `/s/:token` 提交错误密码
- **THEN** 页面提示密码错误并保持门禁，不返回正文

#### Scenario: 已过期
- **WHEN** 分享超过有效期
- **THEN** 访客看到「链接已过期」，属主可重设有效期

### Requirement: 申请查看
当站点开启「申请查看」且分享带密码时，系统应允许登录用户或游客填写称呼申请访问；属主在分享设置或仪表盘审批；通过后免密阅读、评论，若分享允许编辑则可保存。

#### Scenario: 审批通过
- **WHEN** 属主对申请 `rid` 调用 `POST /console/api/docs/:id/access-requests/:rid` 通过
- **THEN** 申请人获得访问凭证 Cookie（30 天），再次访问无需密码

### Requirement: 登录可编辑
系统应允许分享开启「已登录用户可编辑」，访客在阅读页直接保存内容（`PUT /s/:token/content`），画布类文档同样支持。

#### Scenario: 访客保存
- **WHEN** 已登录访客在允许编辑的分享页保存内容
- **THEN** 覆盖前自动生成修订，正文更新，`content_version` 递增

### Requirement: 分享评论
系统应支持分享页的登录用户与游客评论（限流），文档属主 / 管理员可删除评论，支持 @ 提及。

#### Scenario: 游客评论
- **WHEN** 游客填写称呼并提交评论
- **THEN** 评论出现在评论列表，属主可在控制台删除

### Requirement: 浏览量
系统应在阅读页累计访问次数；控制台「预览」不计浏览数。

#### Scenario: 控制台预览
- **WHEN** 属主打开 `/console/docs/:id/preview`
- **THEN** 以读者视图渲染，浏览量不变

### Requirement: 项目分享
系统应支持把整个项目对外分享（`/ps/:token`），具备密码、申请查看、评论、导出等与文档分享同等的访问控制，项目内文档经 `/ps/:token/d/:docId` 访问。

#### Scenario: 访客浏览项目
- **WHEN** 访客通过密码门禁后打开 `/ps/:token`
- **THEN** 看到项目内文档列表，可逐篇阅读

### Requirement: 站内消息
系统应把评论、@提及、访问申请、审批结果等事件以站内消息通知相关用户，支持未读数与全部已读。

#### Scenario: 评论提及
- **WHEN** 访客在评论中 @ 某用户
- **THEN** 该用户收到未读消息，`/console/api/messages/unread-count` 加 1
