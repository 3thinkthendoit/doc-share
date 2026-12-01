# 提案: change-mcp-list-compact-owner

## 为什么
`mcp/mcp-server.js` 的列表类工具把开放 API 的 JSON 原样返回，每条记录都带完整的 `owner` 对象（`email / phone / role / status / last_active_at / created_at / updated_at …` 共 12 个字段）。生产实测 `docshare_list_categories` 一条分类 551 字节，其中 `owner` 占 394 字节（71%）；`docshare_list_projects`、`docshare_list_docs` 同样。AI 调用方拿到列表后几乎只用得到属主的名字，剩余字段是纯 token 开销，而且邮箱、手机号这类信息也没必要在每次列库里重复下发。

## 目标
- 列表类工具返回的每条记录里，`owner` 只保留 `id / username / nickname` 三个字段。
- 详情类工具（`get_doc` / `get_template` / `get_share` 等）返回内容保持不变。
- 不改开放 API 本身（`/openapi/v1` 响应不变），只改 MCP 层。

## 非目标
- 不裁剪 `owner` 以外的字段（如 `list_docs` 的 `content`）——是否有用取决于调用方，留作后续变更。
- 不增加「完整 / 精简」开关参数。
- 不改 `/console/mcpdoc` 以外的任何站内文档。

## 需求

### 需求 1
当调用 `docshare_list_projects / docshare_list_categories / docshare_list_docs / docshare_list_templates` 时，系统应把返回列表（`data[]`）中每条记录的 `owner` 对象精简为只含 `id、username、nickname`。

**验收标准:**
- [x] `docshare_list_categories` 返回的每个分类 `owner` 只有 `id / username / nickname` 三个键
- [x] 分页信息（`page / size / total`）与其余字段不变
- [x] `owner` 为 `null` 或缺失的记录不出错、保持原样

### 需求 2
当调用非列表类工具时，系统应原样返回开放 API 响应，不做任何裁剪。

**验收标准:**
- [x] `docshare_get_doc` 返回的 `owner` 仍包含全部字段
- [x] `docshare_search_docs` 的命中结果不受影响

## 涉及的 capability
- mcp-server

## 开放问题
无
