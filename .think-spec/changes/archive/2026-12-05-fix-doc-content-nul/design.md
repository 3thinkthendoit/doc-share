# 设计: fix-doc-content-nul

## 现状
`CreateDoc` / `UpdateDoc`（`internal/handler/doc.go`）直接把请求中的 `content` 写库。含 `\x00` 时 PostgreSQL 报错，被统一包装成「创建失败 / 更新失败」的 500。

## 方案
1. `doc.go` 新增 `hasNUL(s string) bool`（`strings.IndexByte(s, 0) >= 0`）。
2. `errmsg.go` 新增常量 `errContentNUL`，说明 NUL 与转 UTF-8 的提示。
3. `CreateDoc`：`req.Content != nil` 且含 NUL 时返回 400；`UpdateDoc`：在判断 HTML 类型之前做同样检查，返回 400。
4. `apidoc.go` 在开放 API 文档的错误说明中补充该情形。
5. 新增 `internal/handler/doc_nul_test.go` 覆盖 `hasNUL` 与四个接口场景。

## 取舍
- 只在入口拒绝，不静默剥离 NUL：剥离会掩盖编码错误，得到乱码正文。
- 检查放在入口而非存储层，所有写路径（控制台与开放 API）共用同一处 handler。
