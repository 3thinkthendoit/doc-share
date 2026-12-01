# search

## Purpose
让用户与 AI 工具能按关键词或语义找到文档：站内列表搜索与开放 API 的 `search_docs`。

## Requirements

### Requirement: 站内文档筛选
系统应在控制台文档列表提供按标题搜索，并按项目、分类、分享状态、归属（我的 / 项目共享）过滤，分页浏览。

#### Scenario: 按项目过滤
- **WHEN** 用户在文档列表选择某项目
- **THEN** 列表只显示归属该项目的文档（含作为成员可见的）

### Requirement: 全文检索逐级降级
系统应按部署能力选择检索后端：配置 ES 时用 ES（编辑双写 + 启动全量重建 + 定时增量同步，超时 / 报错回退）；PG 下用 `zhparser` 全文索引；否则退回 MySQL `LIKE`。MySQL 始终是权限真相源，检索结果回表后再按权限过滤一次。

#### Scenario: ES 不可达
- **WHEN** ES 配置存在但请求超时（默认 2000 ms）或报错
- **THEN** 本次查询透明回退到 MySQL `LIKE`，不向用户报错

### Requirement: 开放 API 文档检索
系统应提供 `GET /openapi/v1/docs/search`：`q` 必填（空则 400）；未指定 `mode=keyword` 且 RAG 就绪时走向量 + 全文混合召回并返回命中片段，响应 `mode=rag`；否则关键词搜索，响应 `mode=keyword`；可用 `project_id` 限定范围。

#### Scenario: 语义检索命中
- **WHEN** RAG 就绪且用户以自然语言查询（如「出差回来发票最晚什么时候交」）
- **THEN** 返回 `mode=rag`，hits 含文档 ID、标题与最相关片段，按相关度排序

#### Scenario: 向量服务未启用
- **WHEN** 既无控制台向量模型也无 `DOC_SHARE_EMBED_BASE_URL`
- **THEN** 语义检索关闭，`search_docs` 返回 `mode=keyword`

### Requirement: 文档分块与向量化
系统应在 Markdown 文档写入后按标题分块、向量化并存入 `doc_chunks`（pgvector）；分块保证标题与正文不分离、末尾短节不丢失。

#### Scenario: 写入后可被命中
- **WHEN** 文档保存数秒后进行语义检索
- **THEN** 新内容可被检索到

### Requirement: AI 知识库对话
系统应在 RAG 就绪时支持基于知识库检索的 AI 对话，并返回引用来源。

#### Scenario: 提问命中知识库
- **WHEN** 用户在 AI 对话中提问且命中知识库文档
- **THEN** 回答附带引用的文档与片段
