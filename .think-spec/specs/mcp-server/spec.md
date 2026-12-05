# mcp-server

## Purpose
`mcp/mcp-server.js`：零依赖的 Node stdio MCP 服务，把开放 API 包装成 AI 客户端可直接调用的工具。

## Requirements

### Requirement: stdio MCP 服务与配置加载
系统应作为 stdio MCP 服务运行（Node ≥ 18，无第三方依赖），密钥配置优先取环境变量 `DOC_SHARE_BASE_URL / DOC_SHARE_APP_KEY / DOC_SHARE_SECRET`，其次脚本同目录的 `mcp.config.json`；未配置密钥时调用工具返回明确错误。

#### Scenario: 未配置密钥
- **WHEN** 环境变量与 `mcp.config.json` 都没有密钥
- **THEN** 工具调用返回「未配置密钥」的错误，而不是崩溃或静默失败

### Requirement: 签名请求
系统应使用与服务端一致的 HMAC-SHA256 签名（appKey、METHOD、path 不含 query、timestamp、nonce、hex(sha256(body))）调用 `/openapi/v1`。

#### Scenario: 签名通过
- **WHEN** 以有效密钥调用 `docshare_list_projects`
- **THEN** 服务端返回 200，工具返回项目列表

### Requirement: 工具集
系统应提供以下工具（均以 `docshare_` 前缀）：`whoami`；`list_projects` / `create_project` / `update_project` / `delete_project`；`list_categories` / `create_category` / `update_category` / `delete_category`；`list_docs` / `search_docs` / `get_doc` / `create_doc` / `update_doc` / `replace_doc_from_file` / `delete_doc` / `import_from_url`；`create_html_page` / `get_html_page` / `replace_html_page` / `upload_html`；`create_template` / `get_template` / `update_template` / `delete_template` / `list_templates`；`set_share` / `get_share`。

#### Scenario: 列出知识库
- **WHEN** 调用 `docshare_list_projects`
- **THEN** 返回密钥属主可见的全部项目（含文档数、成员数）

#### Scenario: 查询当前身份
- **WHEN** 调用 `docshare_whoami`
- **THEN** 返回开放 API `/openapi/v1/me` 的原始 JSON，含密钥属主的 `id / username / nickname / role / status` 与 `app_key`

#### Scenario: whoami 未配置密钥
- **WHEN** 环境变量与 `mcp.config.json` 都没有密钥时调用 `docshare_whoami`
- **THEN** 返回「未配置密钥」的错误，而不是崩溃

### Requirement: 工具返回开放 API 原始响应
系统应把开放 API 的 JSON 响应作为工具结果文本返回（成功与错误都是），除「列表类工具精简属主字段」所列的列表工具与「本地文件全量替换文档」的成功响应外，不裁剪、不改写字段。

#### Scenario: 读取单篇文档
- **WHEN** 调用 `docshare_get_doc`
- **THEN** 返回的文档 `owner` 仍包含服务端给出的全部字段

#### Scenario: 错误响应
- **WHEN** 服务端返回 404 文档不存在
- **THEN** 工具原样返回该错误 JSON

### Requirement: 搜索工具
系统应提供 `docshare_search_docs`（参数 `q`、可选 `limit`、`project_id`、`mode`），透传服务端 `mode=rag|keyword` 的检索结果。

#### Scenario: 语义检索
- **WHEN** 服务端 RAG 就绪且调用 `docshare_search_docs q=报销`
- **THEN** 返回 `mode=rag` 的命中片段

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

### Requirement: 本地文件全量替换文档
系统应提供 `docshare_replace_doc_from_file`（参数 `id`、`file_path`，可选 `base_version`、`title`、`project_id`、`category_id`）：由 MCP 进程读取本地 UTF-8 文件（去除 BOM），经 `PUT /openapi/v1/docs/:id` 整体覆盖正文，正文不经过模型输出。`file_path` 须为绝对路径的非空文件，序列化后的请求体不超过开放 API 请求体上限；成功响应只返回 `id / title / type / version / content_version / project_id / category_id / slug / updated_at / updated_via / content_length`，不回显正文。

#### Scenario: 长文档整体覆盖
- **WHEN** 调用 `docshare_replace_doc_from_file id=172 file_path=D:/tmp/spec.md`，文件 18KB
- **THEN** 文档正文被文件内容整体覆盖，`content_version` 加 1，响应不含正文

#### Scenario: 乐观锁冲突
- **WHEN** 传入的 `base_version` 与文档当前 `content_version` 不一致
- **THEN** 服务端返回 409，工具原样返回该错误，正文不被修改

#### Scenario: 文件无效
- **WHEN** `file_path` 为相对路径、不存在、是目录、为空文件或超过大小上限
- **THEN** 工具在发起请求前返回明确错误，文档不被修改

