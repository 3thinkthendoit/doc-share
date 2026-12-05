# docs-management

## Purpose
Markdown 文档的编辑、导入、导出、回收站与并发保护，是平台的核心数据能力。

## Requirements

### Requirement: 文档增删改查
系统应允许登录用户创建、读取、更新、删除自己的 Markdown 文档，并可指定归属的项目与分类；项目成员按角色可见项目内文档。

#### Scenario: 创建文档
- **WHEN** 用户在 `/console/docs/new` 提交标题与 Markdown 正文
- **THEN** 文档保存成功并进入列表，内容版本为 1

#### Scenario: 删除他人文档
- **WHEN** 用户请求 `DELETE /console/api/docs/:id` 且不是文档属主或管理员
- **THEN** 返回 403 / 404，文档不变

#### Scenario: 正文含 NUL 字符被拒绝
- **WHEN** 创建或更新文档的请求中 `content` 含 NUL 字符（`\x00`），典型成因是 UTF-16 编码的文本被当作 UTF-8 提交
- **THEN** 返回 400 与说明 NUL 原因及转为 UTF-8 的提示，不创建文档、不改变原正文与 `content_version`；未携带 `content` 的更新（只改标题或归属）不受影响

### Requirement: 内容乐观锁
系统应在内容写入时校验 `base_version`（等于当前 `content_version`）；不匹配时拒绝写入并提示「覆盖」或「加载最新」，绝不静默覆盖；`force=true` 表示用户明确选择覆盖。

#### Scenario: 版本冲突
- **WHEN** 两名用户基于 `content_version=3` 编辑，后者先保存
- **THEN** 先保存者成功（`content_version` 变 4），后保存者收到冲突提示，需选择覆盖或加载最新

### Requirement: 修订历史
系统应在分享编辑覆盖前自动生成修订快照，属主可在编辑器内查看并回滚到任一修订，可为修订打标签。

#### Scenario: 回滚修订
- **WHEN** 属主对修订 `rid` 调用 `POST /console/api/docs/:id/revisions/:rid/rollback`
- **THEN** 文档正文恢复为该修订内容，并产生一条新的修订

### Requirement: 回收站
系统应把删除的文档放入回收站，支持恢复（`restore`）与彻底删除（`purge`），以及清空回收站。

#### Scenario: 恢复已删除文档
- **WHEN** 用户对回收站中的文档调用 restore
- **THEN** 文档回到列表，内容与删除前一致

### Requirement: 编辑占用提示
系统应通过心跳（`POST /console/api/docs/:id/editing`）提示有他人正在编辑同一文档。

#### Scenario: 他人正在编辑
- **WHEN** 另一用户在有效心跳窗口内编辑同一文档
- **THEN** 当前用户在编辑器看到「xxx 正在编辑」提示

### Requirement: 导入
系统应支持上传 PDF / doc / docx 在内存中转为 Markdown 文档，支持从 URL 抓取（`/console/api/docs/from-url`），并支持图片随导入迁移。

#### Scenario: 上传 docx
- **WHEN** 用户在控制台上传 `.docx`
- **THEN** 生成一篇 Markdown 文档，图片被上传到存储并在正文中引用，不落盘临时文件

### Requirement: 导出
系统应把 Markdown 文档导出为 PDF / DOCX（纯 Go），HTML 整站文档导出 PDF 需无头 Chromium（镜像内置）；本机缺少字体时 Markdown PDF 不可用而 DOCX 不受影响。

#### Scenario: 导出 DOCX
- **WHEN** 用户请求 `GET /console/api/docs/:id/export?format=docx`
- **THEN** 返回可下载的 `.docx` 文件

### Requirement: 文档传输与复制
系统应支持文档复制（`duplicate`）与转让属主（`transfer`）。

#### Scenario: 转让属主
- **WHEN** 属主把文档转让给另一用户
- **THEN** 文档 `owner` 变为目标用户，原属主失去编辑权（除非是项目成员）
