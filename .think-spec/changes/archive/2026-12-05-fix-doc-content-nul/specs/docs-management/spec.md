# docs-management

## MODIFIED Requirements

### Requirement: 文档增删改查
系统应允许登录用户创建、读取、更新、删除自己的 Markdown 文档，并可指定归属的项目与分类；项目成员按角色可见项目内文档。

#### Scenario: 创建文档
- **WHEN** 用户在 `/console/docs/new` 提交标题与 Markdown 正文
- **THEN** 文档保存成功并进入列表，内容版本为 1

#### Scenario: 删除他人文档
- **WHEN** 用户请求 `DELETE /console/api/docs/:id` 且不是文档属主或管理员
- **THEN** 返回 403 / 404，文档不变

#### Scenario: 正文含 NUL 字符被拒绝
- **WHEN** 创建或更新文档的请求中 `content` 含 NUL 字符（`\x00`），典型成因是 UTF-16 编码的文本被当作 UTF-8 提交
- **THEN** 返回 400 与说明 NUL 原因及转为 UTF-8 的提示，不创建文档、不改变原正文与 `content_version`；未携带 `content` 的更新（只改标题或归属）不受影响
