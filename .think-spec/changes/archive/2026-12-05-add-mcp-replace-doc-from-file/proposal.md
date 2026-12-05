# 提案: add-mcp-replace-doc-from-file

## 为什么
`docshare_update_doc` 要把文档全文放进工具参数。AI 客户端推送几十 KB 的长文档（例如 think-spec 的主规格）时，全文要经过模型输出，会超出单次输出上限而被截断或被迫压缩，导致知识库内容与仓库不一致（实际发生过：work-items 主规格 18KB，只能推送有损摘要）。

## 目标
- MCP 新增 `docshare_replace_doc_from_file`：由 MCP 进程直接读取本机文件并整体覆盖文档正文，全文不经过模型输出。
- 响应只返回元信息，不回显正文，避免长文占满上下文。
- 站内 `/console/mcpdoc` 工具表补充该工具，并把工具总数更正为实际数量。

## 非目标
- 不改 Go 后端：复用现有 `PUT /openapi/v1/docs/:id`（整体覆盖、乐观锁、修订快照、版本递增均已具备）。
- 不支持 HTML 整站文档（其内容只经整站替换接口变更）。
- 不新增只传原始正文的接口；请求体仍受开放 API 2MB 上限约束。

## 需求

### 需求 1
当调用方提供文档 ID 与本地文件绝对路径时，系统应读取该 UTF-8 文件（去除 BOM）并整体覆盖文档正文，正文不经过模型输出。

**验收标准:**
- [x] 参数为 `id`、`file_path`，可选 `base_version`、`title`、`project_id`、`category_id`
- [x] 相对路径、不存在、目录、空文件、超过大小上限、`id` 非法时，在发起请求前返回明确错误
- [x] 序列化后的请求体超过开放 API 上限时，在发起请求前返回明确错误
- [x] 传入 `base_version` 且与当前 `content_version` 不一致时，服务端返回 409，正文不变

### 需求 2
当覆盖成功时，系统应只返回定位与版本信息，不回显正文。

**验收标准:**
- [x] 响应只含 `id / title / type / version / content_version / project_id / category_id / slug / updated_at / updated_via / content_length`
- [x] 站内 `/console/mcpdoc` 工具表出现该工具，三种语言文案齐全，工具总数为 28

## 涉及的 capability
- mcp-server

## 开放问题
无

## 外部同步
- 验收依据：本地假服务端对 MCP 进程做端到端测试，12 项检查通过（读文件、BOM、签名、不回显正文、无效路径拒绝）；`node --check mcp/mcp-server.js`、三份 locale JSON 可解析。
- 实用验证：用该工具把 work-items 主规格（18KB，23 条需求）完整推送到文档 172，`content_length` 与本地导出一致。
