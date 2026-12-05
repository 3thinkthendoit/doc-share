# 任务: add-mcp-replace-doc-from-file

## 1. 准备

- [x] 1.1 在 `mcp/mcp-server.js` 定义 `REPLACE_BODY_MAX_BYTES` / `REPLACE_FILE_MAX_BYTES` 常量与 `summarizeDocResult`
  - **Requirements**: 本地文件全量替换文档

## 2. 实现

- [x] 2.1 在 `TOOLS` 中 `docshare_update_doc` 之后新增 `docshare_replace_doc_from_file`（参数校验、BOM 处理、请求体二次校验、精简响应）
  - **Requirements**: 本地文件全量替换文档, 工具集
- [x] 2.2 `web/templates/mcpdoc.html` 工具表加一行；`web/locales/{zh-CN,zh-TW,en-US}.json` 加 `mcpdoc.tReplaceFile` 并把 `mcpdoc.toolsLead` 改为 28
  - **Requirements**: 工具集
- [x] 2.3 同步到分发副本 `D:\code\mcp\doc-share\mcp-server.js`
  - **Requirements**: 工具集

## 3. 测试与收尾

- [x] 3.1 本地假服务端端到端测试：读文件、BOM、签名、不回显正文、相对路径 / 不存在 / 目录 / 空文件 / 超限拒绝
  - **Requirements**: 本地文件全量替换文档
- [x] 3.2 `node --check mcp/mcp-server.js`，三份 locale JSON 可解析，`go build ./...` 通过
  - **Requirements**: 本地文件全量替换文档, 工具集
- [x] 3.3 用该工具把 think-tpad 的 `work-items` 主规格完整推送到文档 172，核对 23 条需求与场景齐全
  - **Requirements**: 本地文件全量替换文档
