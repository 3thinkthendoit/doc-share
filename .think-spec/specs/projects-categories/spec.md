# projects-categories

## Purpose
文档的组织维度：项目（含成员与共享）与分类（用户级标签）。

## Requirements

### Requirement: 项目管理
系统应允许用户创建、编辑、删除自己的项目，文档归入项目；管理员可按名称 / 拥有者筛选全部项目。

#### Scenario: 删除项目
- **WHEN** 属主删除仍有文档的项目
- **THEN** 按系统规则处理（文档解除项目归属或拒绝删除），并返回明确提示

### Requirement: 项目成员
系统应允许仅属主邀请成员，角色为查看 / 编辑；成员可见项目内文档（编辑角色可改），成员可主动退出（`DELETE /console/api/projects/:id/members/me`）。

#### Scenario: 查看角色成员编辑
- **WHEN** 查看角色的成员尝试保存项目内他人文档
- **THEN** 请求被拒绝

### Requirement: 分类管理
系统应提供用户级分类的增删改与排序；分类跨项目共享，删除后文档变为未分类。

#### Scenario: 删除分类
- **WHEN** 用户删除一个已挂有文档的分类
- **THEN** 文档保留，`category_id` 清空
