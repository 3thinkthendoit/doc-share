# canvas-and-html-docs

## Purpose
除 Markdown 外的文档形态：思维导图 / 画板 / drawio 画布文档，以及可整站上传的 HTML 文档。

## Requirements

### Requirement: 画布文档
系统应支持思维导图（simple-mind-map）、画板（Excalidraw）、drawio 流程图三类结构化文档，各有专用编辑页实时渲染；drawio 编辑器独立部署，地址在系统设置配置。

#### Scenario: 新建思维导图
- **WHEN** 用户在新建文档页选择思维导图
- **THEN** 进入思维导图编辑器，保存后成为画布类文档

### Requirement: 画布文档的分享编辑
系统应允许画布类文档像 Markdown 一样分享，并在分享开启「可编辑」时由访客在阅读页直接修改。

#### Scenario: 访客修改画布
- **WHEN** 访客在允许编辑的分享页修改画布并保存
- **THEN** 覆盖前生成修订，画布内容更新

### Requirement: HTML 整站文档
系统应支持上传 zip 整站（大小 / 文件数受上传上限约束）创建 HTML 文档，也可新建 HTML 单页；分享后通过 `/s/:token/raw/*path` 访问站点内文件，文件访问凭短时签名控制。

#### Scenario: 上传整站
- **WHEN** 属主上传含 `index.html` 的 zip
- **THEN** 生成 HTML 整站文档，分享后访客可浏览并访问其中的资源文件

### Requirement: HTML 文档不参与模板与 Markdown 导出
系统应拒绝把 HTML 整站文档用作模板来源，其导出 PDF 依赖无头 Chromium。

#### Scenario: HTML 整站导出
- **WHEN** 运行环境没有 Chromium
- **THEN** HTML 导出不可用并提示；设置 `DOC_SHARE_HTML_PDF_LEGACY=1` 时回退纯 Go 渲染（排版较差）
