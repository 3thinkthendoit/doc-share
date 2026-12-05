# 提案: fix-doc-content-nul

## 现象
用 UTF-16 编码的文本（Windows 下 PowerShell 重定向输出的默认编码）创建或更新文档时，请求会被当作 UTF-8 提交，正文里带 `\x00`。PostgreSQL 的 `text` 列不接受 NUL，落库得到笼统的 500，调用方无从判断原因。

## 期望行为
- 创建与更新文档时，若 `content` 含 NUL 字符，返回 400 并说明原因（NUL、常见成因是 UTF-16 编码、请转为 UTF-8），不创建文档、不改动原正文与 `content_version`。
- 未携带 `content` 的更新（只改标题或归属）不受影响。

## 涉及的 capability
- docs-management

## 外部同步
- 验收依据：`internal/handler/doc_nul_test.go` 的 `TestDocContentRejectsNUL`（更新含 NUL 被拒、创建含 NUL 被拒、不带 content 的更新正常、正常内容更新正常）与 `TestHasNUL`；`go build ./...`、`go vet ./internal/handler/` 通过。
