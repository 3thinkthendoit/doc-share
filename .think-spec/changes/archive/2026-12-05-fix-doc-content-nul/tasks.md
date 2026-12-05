# 任务: fix-doc-content-nul

## 1. 准备

- [x] 1.1 `internal/handler/errmsg.go` 新增 `errContentNUL`，`doc.go` 新增 `hasNUL`
  - **Requirements**: 文档增删改查

## 2. 实现

- [x] 2.1 `CreateDoc` / `UpdateDoc` 在 `content` 含 NUL 时返回 400
  - **Requirements**: 文档增删改查
- [x] 2.2 `internal/handler/apidoc.go` 补充开放 API 文档说明
  - **Requirements**: 文档增删改查

## 3. 测试与收尾

- [x] 3.1 新增 `internal/handler/doc_nul_test.go`：更新含 NUL 被拒、创建含 NUL 被拒、不带 content 的更新正常、正常内容更新正常、`hasNUL` 表驱动
  - **Requirements**: 文档增删改查
- [x] 3.2 `go build ./...`、`go vet ./internal/handler/`、`go test ./internal/handler/ -run NUL` 通过
  - **Requirements**: 文档增删改查
