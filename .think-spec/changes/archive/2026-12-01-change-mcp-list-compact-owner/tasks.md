# 任务: change-mcp-list-compact-owner

## 1. 准备

- [x] 1.1 记录基线：用 stdio 驱动生产 / 本地 MCP 调一次 `docshare_list_categories`，记下每条 `owner` 的字段数与字节数，作为改后对比
  - **Requirements**: 列表类工具精简属主字段
- [x] 1.2 在 `mcp/mcp-server.js` 的 `apiCall` 之前新增纯函数 `compactOwners(result)`：非对象或 `data` 非数组时原样返回；每条 `owner` 为对象时替换为 `{id, username, nickname}`，否则该条原样返回
  - **Requirements**: 列表类工具精简属主字段

## 2. 实现

- [x] 2.1 把 `docshare_list_docs`、`docshare_list_projects`、`docshare_list_categories`、`docshare_list_templates` 四个工具的 `run()` 改为 `return compactOwners(await apiCall(...))`；其余工具不动
  - **Requirements**: 列表类工具精简属主字段, 工具返回开放 API 原始响应
- [x] 2.2 在 `web/templates/mcpdoc.html` 工具表下方加一行说明（key `mcpdoc.tOwnerCompact`），并在 `web/locales/zh-CN.json`、`zh-TW.json`、`en-US.json` 补文案
  - **Requirements**: 列表类工具精简属主字段

## 3. 测试与收尾

- [x] 3.1 `node --check mcp/mcp-server.js`；用 Node 直接单测 `compactOwners`：正常列表、`owner` 为 `null`、`owner` 缺失、`data` 非数组、`data` 为空数组五种输入
  - **Requirements**: 列表类工具精简属主字段
- [x] 3.2 stdio 驱动 MCP 对本地或生产实例调用 `docshare_list_categories` / `docshare_list_docs project_id=14` / `docshare_list_projects`：每个 `owner` 只有 `id / username / nickname`，`page / size / total` 不变，字节数较 1.1 基线下降
  - **Requirements**: 列表类工具精简属主字段
- [x] 3.3 stdio 驱动 MCP 调用 `docshare_get_doc`（`owner` 仍为完整字段）与一次不存在的文档 ID（错误原样抛出，`isError=true`）；`docshare_search_docs q=约定` 结果结构不变
  - **Requirements**: 工具返回开放 API 原始响应
- [x] 3.4 `go test ./internal/router/ ./internal/handler/ -run 'McpDoc|Routes' `（模板与 i18n 改动的回归）并本地渲染 `/console/mcpdoc` 确认新行三语言显示正常
  - **Requirements**: 列表类工具精简属主字段
- [x] 3.5 同步改动到 `D:\code\mcp\doc-share\mcp-server.js`（IDE 实际加载的副本），用 3.2 的调用再验一次
  - **Requirements**: 列表类工具精简属主字段
