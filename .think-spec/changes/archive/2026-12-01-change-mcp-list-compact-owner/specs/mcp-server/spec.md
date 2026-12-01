# mcp-server 增量: change-mcp-list-compact-owner

## ADDED Requirements

### Requirement: 列表类工具精简属主字段
当 `docshare_list_projects / docshare_list_categories / docshare_list_docs / docshare_list_templates` 返回成功响应时，系统应把 `data[]` 中每条记录的 `owner` 对象精简为仅含 `id、username、nickname` 三个字段；`owner` 为 `null` 或缺失的记录保持原样；分页信息与其余字段不变。

#### Scenario: 列出分类
- **WHEN** 调用 `docshare_list_categories` 且服务端返回的分类带完整 `owner`
- **THEN** 每个分类的 `owner` 只含 `id / username / nickname`，`page / size / total` 与分类自身字段不变

#### Scenario: 属主缺失
- **WHEN** 某条记录的 `owner` 为 `null`
- **THEN** 该记录原样返回，不报错，其他记录照常精简

#### Scenario: 列出项目内文档
- **WHEN** 调用 `docshare_list_docs project_id=14`
- **THEN** 返回的每篇文档 `owner` 只含 `id / username / nickname`

## MODIFIED Requirements

### Requirement: 工具返回开放 API 原始响应
系统应把开放 API 的 JSON 响应作为工具结果文本返回（成功与错误都是），除「列表类工具精简属主字段」所列的列表工具外，不裁剪、不改写字段。

#### Scenario: 读取单篇文档
- **WHEN** 调用 `docshare_get_doc`
- **THEN** 返回的文档 `owner` 仍包含服务端给出的全部字段

#### Scenario: 错误响应
- **WHEN** 服务端返回 404 文档不存在
- **THEN** 工具原样返回该错误 JSON
