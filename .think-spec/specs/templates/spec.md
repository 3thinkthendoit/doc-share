# templates

## Purpose
维护可复用的文档初始内容，让新建文档 / 画布文档从统一结构开始。

## Requirements

### Requirement: 模板管理
系统应在 `/console/templates` 提供模板的增删改查，编辑体验与新建文档同构（Markdown / 思维导图 / 画板 / drawio），模板无分享能力；HTML 整站文档不支持模板。

#### Scenario: 创建 Markdown 模板
- **WHEN** 用户在 `/console/templates/new` 保存标题与 Markdown 正文
- **THEN** 模板出现在列表，可在新建文档时选用

### Requirement: 模板绑定归属
系统应允许模板可选绑定项目与分类；绑定项目后项目内所有成员（查看 / 编辑角色）创建文档时可共用该模板；绑定分类后从模板创建时默认带入分类。

#### Scenario: 项目成员使用模板
- **WHEN** 项目成员在新建文档页选择绑定到该项目的模板
- **THEN** 新文档带入模板内容与默认分类

### Requirement: 从模板创建
系统应支持在新建文档页选择模板（画布类模板自动进入对应编辑器），或在模板列表一键「使用」（`GET /console/api/templates/:id/apply`）。

#### Scenario: 一键使用画布模板
- **WHEN** 用户对思维导图模板点击「使用」
- **THEN** 创建一篇思维导图文档并进入对应编辑页
