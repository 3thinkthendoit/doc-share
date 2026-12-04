# mcp-server

## MODIFIED Requirements

### Requirement: 工具集
系统应提供以下工具（均以 `docshare_` 前缀）：`whoami`；`list_projects` / `create_project` / `update_project` / `delete_project`；`list_categories` / `create_category` / `update_category` / `delete_category`；`list_docs` / `search_docs` / `get_doc` / `create_doc` / `update_doc` / `delete_doc` / `import_from_url`；`create_html_page` / `get_html_page` / `replace_html_page` / `upload_html`；`create_template` / `get_template` / `update_template` / `delete_template` / `list_templates`；`set_share` / `get_share`。

#### Scenario: 列出知识库
- **WHEN** 调用 `docshare_list_projects`
- **THEN** 返回密钥属主可见的全部项目（含文档数、成员数）

#### Scenario: 查询当前身份
- **WHEN** 调用 `docshare_whoami`
- **THEN** 返回开放 API `/openapi/v1/me` 的原始 JSON，含密钥属主的 `id / username / nickname / role / status` 与 `app_key`

#### Scenario: whoami 未配置密钥
- **WHEN** 环境变量与 `mcp.config.json` 都没有密钥时调用 `docshare_whoami`
- **THEN** 返回「未配置密钥」的错误，而不是崩溃
