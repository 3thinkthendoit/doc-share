# 设计: add-mcp-replace-doc-from-file

## 现状
- `mcp/mcp-server.js` 的 `TOOLS` 数组里每个工具是 `{name, description, schema, run}`，`run` 里调 `apiCall(method, path, query, body)`，响应以 JSON 文本输出。
- `PUT /openapi/v1/docs/:id` 对应 `UpdateDoc`：请求带 `content` 即整体覆盖，不带则不改；支持 `base_version` 乐观锁（冲突 409 并带 `current_version`）；覆盖前做修订快照，`content_version` 加 1，重建索引。
- 开放 API 请求体上限 2MB（`openBodyLimit`），按序列化后的 JSON 字节数计。

## 方案
1. 新增工具 `docshare_replace_doc_from_file`，放在 `docshare_update_doc` 之后。`run` 内：校验 `id` 为正整数、`file_path` 为绝对路径的非空普通文件；文件大小粗筛 ≤ `REPLACE_FILE_MAX_BYTES`；`fs.readFileSync` 读取并去掉 UTF-8 BOM。
2. 组装 `{title, content, base_version, project_id, category_id}`（`clean` 剔除 `undefined / null / ''`，保留显式的 0），再以 `Buffer.byteLength(JSON.stringify(body))` 二次校验不超过 `REPLACE_BODY_MAX_BYTES`（留 4KB 余量）——换行与引号转义会让 JSON 比文件更大。
3. 调 `apiCall('PUT', '/openapi/v1/docs/:id')`，用 `summarizeDocResult` 把响应精简为元信息 + `content_length`。
4. 不改 Go 后端。`mcpdoc.html` 加一行、三份 locale 加 `mcpdoc.tReplaceFile` 并把 `mcpdoc.toolsLead` 的数量更正为 28（原写 25 与实际不符）。

## 取舍
- 读文件发生在 MCP 进程所在机器：只适用于 MCP 与文件同机的 stdio 场景，与 `docshare_upload_html`（传本地路径）一致。
- 拒绝空文件覆盖，防止误清空文档。
- 不回显正文属于对「工具返回开放 API 原始响应」的例外，需在该需求中声明。

## 风险
- 文件含非 UTF-8（如 UTF-16）内容会被按 UTF-8 读成乱码，由 `fix-doc-content-nul` 在服务端以 400 拒绝含 NUL 的正文。
