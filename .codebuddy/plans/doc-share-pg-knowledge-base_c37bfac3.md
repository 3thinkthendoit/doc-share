---
name: doc-share-pg-knowledge-base
overview: 把 doc-share 从 MySQL 单库扩展为 MySQL/PostgreSQL 双支持，并以 PG 为一站式底座（存储 + zhparser 中文全文 + pgvector 向量）建成知识库：RAG 入口复用现有 AI 对话的 search_documents 工具；PG 下大小写不敏感与 MySQL 对齐；提供一次性 MySQL→PG 数据迁移工具。
todos:
  - id: pg-driver-port
    content: 用 [subagent:code-explorer] 定位全部 LIKE 与 ReindexDoc 调用点，完成 PG 驱动开关、LongText、clause.Column、Migrator 索引清理与 LikeI helper
    status: completed
  - id: pg-integration-test
    content: 新增 PG 集成测试并跑通 go build/vet/test（SQLite 全绿）
    status: completed
    dependencies:
      - pg-driver-port
  - id: pg-fulltext
    content: 实现 zhparser tsvector 初始化、回填与 pgfts 后端，接入 ES → PG 全文 → LIKE 降级链
    status: completed
    dependencies:
      - pg-driver-port
  - id: rag-pipeline
    content: 实现 llm.Embed、rag 分块/同步/RRF 召回，建 doc_chunks 与 HNSW 索引
    status: completed
    dependencies:
      - pg-fulltext
  - id: rag-tool-llmconfig
    content: 升级 search_documents 工具输出片段与引用；llm_configs 增加 embedding_model 并更新配置表单
    status: completed
    dependencies:
      - rag-pipeline
  - id: migration-tool
    content: 实现 cmd/migrate-mysql-pg 逐表迁移、序列重置与对账，支持 --dry-run
    status: completed
    dependencies:
      - pg-driver-port
  - id: docs-deploy
    content: 更新 config.yaml、docker-compose.pg.yml 与 README 的 PG/扩展/迁移/RAG 说明
    status: completed
    dependencies:
      - pg-fulltext
      - rag-pipeline
      - migration-tool
---

# doc-share PostgreSQL 支持与知识库（RAG）实施计划 — CR 修正版

## 用户需求

将 doc-share 文档系统在保留 MySQL 支持的基础上新增 PostgreSQL 支持，并把系统作为知识库使用。

## 产品概述

同一份代码通过配置切换 MySQL / PostgreSQL；在 PostgreSQL 上具备零行为差异的全部现有功能（含大小写不敏感的搜索、登录与唯一约束），并额外获得中文全文检索与基于向量召回的 RAG 问答能力；提供一次性 MySQL→PG 数据迁移工具。

## 核心功能

- **数据库双支持**：`database.driver` 选择 mysql / postgres，为空时按 DSN 形态自动识别；现有功能在两种库上行为一致
- **PG 原生全文检索**：zhparser 中文分词 + tsvector GIN 索引，正文任意词命中；ES 仍可选，检索链路为 ES → PG 全文 → LIKE 自动降级
- **RAG 问答**：pgvector 存储 embedding，Markdown 标题感知分块；复用现有 AI 对话的 `search_documents` 工具，向量 + 全文混合召回并附带 `{{doc:N}}` 引用；embedding 模型取默认 `llm_configs` 的 `embedding_model`
- **数据迁移**：一次性 Go 命令行工具，把 MySQL 全表数据（含 ID、时间戳、软删标记）迁入 PG 并对账
- **文档与部署**：README、config.yaml 注释、docker-compose PG 编排更新

## 技术栈

- 沿用现有：Go 1.26、Gin、GORM v1.31.2、`gopkg.in/yaml.v3`
- 新增依赖：`gorm.io/driver/postgres`（pgx）、`github.com/pgvector/pgvector-go`
- PG 扩展：`vector`（pgvector）、`zhparser`、`citext`（contrib 自带）；缺失时仅告警并软降级，不阻断启动
- 测试：现有 SQLite 内存库测试保持全绿；新增 PG 集成测试在 `DOC_SHARE_TEST_PG_DSN` 存在时运行，否则 skip

## 实现方案

**策略**：业务层已方言中立（所有测试均跑在 SQLite 上），只修补 5 处 MySQL 耦合点并引入驱动开关，不改变任何模型的 Go 字段类型；搜索与 RAG 复刻现有 `search.Syncer` 三层同步模式与「只产出文档 ID、调用方回表 + ScopeQuery 兜底」的权限原则；PG 专有对象（citext / tsvector / vector）全部由原生 DDL 创建，MySQL 路径完全不触碰。

**关键技术决策（CR 修正后）**

1. **驱动选择**：`cfg.Database.Driver` 为 mysql / postgres；为空时按 DSN 自动识别：`postgres://`、`postgresql://`、含 `host=` → postgres；`file:` → sqlite（仅测试）；其余 → mysql。现有部署无需改配置
2. **longtext 方言映射不改 Go 类型**：模型保持 `string` + `gorm:"type:longtext"` 不动。PG 下在 AutoMigrate 前对 GORM 缓存 schema 做一次后处理：`schema.Parse(model, db.CacheStore, db.NamingStrategy)` 取得与运行期相同的缓存对象，把 `DataType == "longtext"` 的字段 `DBDataType` 改为 `text`。Migrator 的 `DataTypeOf` 优先取 `DBDataType`，因此 DDL 为 `text`，而 handler 中 `doc.Content` 仍是 `string`，零传导。用单测断言两种方言下的 DDL 类型
3. **大小写不敏感的等值匹配与唯一约束**：MySQL `utf8mb4_general_ci` 下 `username = 'Admin'` 命中 `admin`、唯一索引拒绝仅大小写不同的重复；PG 默认区分。为此 `users.username` / `users.email` 在 PG 下使用 `citext`（contrib 自带）。实现方式同第 2 条：对这两个字段在 PG 下把 `DBDataType` 改为 `citext`，并用 DDL `ALTER COLUMN ... TYPE citext` 修正已存在为 varchar 的列（AutoMigrate 不会自动改类型）。MySQL 下仍为 `varchar(n)`，行为不变。其余字段（slug、share_token 等）均由程序生成为小写/随机，无需处理
4. **LIKE → ILIKE**：新增 `search.LikeI(tx, cols []string, pattern string)`，postgres 生成 `ILIKE ?`，其余 `LIKE ?`，替换全部 10+ 处调用点
5. `` `key` `` 改用 `clause.IN{Column: clause.Column{Name: "key"}, ...}` 由 GORM 按方言加引号
6. `dropLegacyIndexes` 改用 `db.Migrator().HasIndex / DropIndex`，彻底移除 `information_schema.statistics` 与 `DATABASE()`
7. **全文检索**用 zhparser + tsvector + GIN（非 pg_trgm），用户已确认自建 PG
8. **排除非文本文档**：`html` 类型的 Content 是整站 manifest JSON（见 `search/es.go:94`、`search.go:148`），`mindmap / board / drawio` 的 Content 是 JSON/XML（`model.go:153`）。tsvector 与 RAG 一律**排除**这些类型，只索引 `type = 'markdown'`，与 ES 口径一致。不做「HTML 剥标签」
9. **向量同步**复刻 ES Syncer：写时投递 → 定时增量（`updated_at` 水位 + `content_version` 判陈旧）→ 启动全量；就绪门闩避免半量结果
10. **写时钩子的位置**：`search.Service.Reindex` 内部 `s.es == nil` 即返回、`App.reindexDocAsync` 开头 `!s.ESEnabled()` 即返回（`handler/app.go:101-130`）。RAG 钩子必须挂在 **`App.reindexDocAsync / deindexDocAsync` 这一层**，在 ES 判断之前独立调用 `rag.Syncer.Enqueue(id)`，否则未配 ES 时 RAG 永远不同步
11. **向量化并发受控**：`rag.Syncer` 内部为有界队列 + 固定 worker（默认 4），写时钩子只投递 `doc_id`，增量与全量同步共用同一队列；批量导入 1000 篇不会产生 1000 个并发 embedding 请求
12. **embedding 来源唯一**：取站点默认 `llm_configs`（`is_default = true`）的 `embedding_model`；`doc_chunks` 记录 `embedding_model` 与 `dim`，检测到与当前配置不一致即清空并全量重建，防止不同维度向量混存导致查询报错
13. **混合召回**用 RRF 合并向量与全文两路 topK。全文腿**复用 `search.Service` 的 PG FTS 查询**（返回文档 ID），不另写一份 tsvector SQL；向量腿单独查询
14. RAG 入口只升级 `search_documents` 工具，不新建页面与路由

**PG 全文排序口径**：`ts_rank_cd DESC, orderCol DESC`（`orderCol` 与 `search.Params.orderCol()` 一致：回收站 `deleted_at`，其余 `updated_at`），保证降级前后顺序稳定。

**性能与可靠性**

- 分块：单块约 1000 字 + 重叠；embedding 批量 ≤16 条/请求，带超时与失败重试；增量同步每批 100 篇
- HNSW 索引（余弦距离）支撑向量 topK；tsvector GIN 支撑全文；`doc_chunks(document_id, content_version)` 索引用于增量水位
- 权限：RAG 结果同样回表并套 `ScopeQuery`，向量副本过期也绝不越权
- 扩展缺失、embedding 未配置、供应商不支持 `/embeddings`：均日志告警并回退现有搜索，不影响启动

**实施注意事项**

- PG 专有对象**不进 AutoMigrate**：`documents.content_tsv`、`doc_chunks` 表及 `embedding vector(n)` 列、HNSW 索引、zhparser 配置与触发器全部由 `pg_init.go` 原生 DDL 在 PG 下创建；模型字段标 `gorm:"-:migration"`（可读写、不参与迁移）。否则 MySQL/SQLite 上 AutoMigrate 会因 `tsvector` / `vector` 类型不存在而失败
- 保留 `TranslateError: true`（pgx 驱动翻译 23505 为 `ErrDuplicatedKey`），`OnConflict` 由 GORM 按方言生成无需改
- `handler/totp_login.go:158-181` 的 Raw/Exec 已核对为标准 SQL，无需改
- 日志复用 `log.Printf("[search]/[rag]")` 前缀；不打印 embedding 响应体与 API Key
- 迁移工具只在 PG 执行 AutoMigrate + pg_init（不执行 seedAdmin / backfill），再按模型顺序批量插入；`Session{SkipHooks: true}`；MySQL DSN 需 `parseTime=True`；目标表列以 PG 为准（MySQL 无 `content_tsv`，map 缺列不影响）；完成后对每张表 `setval` 重置序列并输出行数对账；支持 `--dry-run`
- 不触碰无关模块；MySQL 默认路径必须与改动前完全一致

## 架构设计

```mermaid
flowchart LR
  A[文档写入 handler] --> B[(documents)]
  A -.-> H[App.reindexDocAsync / deindexDocAsync]
  H -.ES 启用.-> S1[search.Syncer → ES]
  H -.PG 启用.-> Q[rag 有界队列 → worker ×4]
  Q --> S2[(doc_chunks + pgvector)]
  B -.触发器.-> TSV[content_tsv GIN]
  T[search_documents 工具] --> R{RAG 就绪?}
  R -- 是 --> V[向量 topK] & F[search.Service PG FTS topK]
  V & F --> RRF[RRF 融合]
  RRF --> G[回表 + ScopeQuery 权限兜底]
  R -- 否 --> E{ES ready?} -- 是 --> G
  E -- 否 --> P[PG FTS 就绪?] -- 是 --> G
  P -- 否 --> L[LIKE / ILIKE] --> G
  G --> O[文档 ID 列表 + 片段 + {{doc:N}} 引用]
```

## 目录结构

```
d:/code/go/doc-share/
├── internal/config/config.go                 # [MODIFY] DatabaseConfig 增加 Driver；SearchConfig 增加 PGFTS、EmbeddingDim、RAGSyncMinutes、RAGWorkers
├── internal/database/dialect.go             # [NEW] 按 DSN 自动识别 driver；IsPostgres(db)
├── internal/database/schema_patch.go        # [NEW] PG 下对缓存 schema 做后处理：longtext→text、users.username/email→citext；附单测断言两种方言 DDL 类型
├── internal/database/db.go                  # [MODIFY] 按 driver 选 gorm.Open；dropLegacyIndexes 改 Migrator；`key` 改 clause.Column；抽出 Migrate(db) 供迁移工具复用；PG 下调用 schema_patch 与 pg_init
├── internal/database/pg_init.go             # [NEW] PG 专有 DDL：CREATE EXTENSION(vector/zhparser/citext)、ALTER 列类型为 citext、tsvector 配置 chinese、content_tsv 列 + 触发器 + GIN、doc_chunks 表 + embedding vector(dim) + HNSW；非 PG 时 no-op；扩展缺失软降级
├── internal/database/db_pg_test.go          # [NEW] PG 集成测试（DOC_SHARE_TEST_PG_DSN 缺失则 skip）：Init、longtext 映射、citext 大小写不敏感登录/唯一、ILIKE、OnConflict
├── internal/model/model.go                  # [MODIFY] Document 增加 ContentTSV（gorm:"-:migration"）；新增 DocChunk（Embedding 标 "-:migration"，含 EmbeddingModel/Dim/ContentVersion）；User.Username/Email 类型注释说明 citext
├── internal/model/llm.go                    # [MODIFY] LLMConfig 增加 EmbeddingModel string (size:128, default '')
├── internal/search/search.go                # [MODIFY] 新增 LikeI；Count/Page 降级链插入 PG 全文后端；applyQuery 改用 LikeI；暴露 PGFTS(p) 供 RAG 复用
├── internal/search/pgfts.go                 # [NEW] PG 全文后端：ensureConfig、回填 tsv、Count/Page（ts_rank_cd DESC, orderCol DESC）、ready 门闩；仅索引 type='markdown'
├── internal/search/search_test.go           # [MODIFY] 增加 LikeI 在 SQLite 下的回归用例
├── internal/llm/client.go                   # [MODIFY] 新增 Embed(ctx, model, texts) ([][]float32, error)，批量 ≤16
├── internal/llm/client_test.go              # [MODIFY] 增加 Embed 用例（httptest 模拟 /embeddings）
├── internal/rag/chunker.go                  # [NEW] Markdown 标题感知分块（~1000 字 + 重叠）；仅处理 markdown 类型
├── internal/rag/sync.go                     # [NEW] Syncer：有界队列 + 固定 worker；Enqueue 写时投递；增量；启动全量；model/dim 变更检测重建；ready 门闩
├── internal/rag/retrieve.go                 # [NEW] Retrieve：向量 topK + search.Service PG FTS topK → RRF → 文档 ID 及片段
├── internal/rag/chunker_test.go             # [NEW] 分块与 RRF 单测
├── internal/handler/app.go                  # [MODIFY] reindexDocAsync/deindexDocAsync 在 ES 判断之前独立调用 rag.Enqueue
├── internal/handler/aitools.go               # [MODIFY] search_documents：RAG 就绪时走 rag.Retrieve，输出片段 + {{doc:N}} 引用；否则回退 search.Service
├── internal/handler/category.go             # [MODIFY] LIKE → search.LikeI
├── internal/handler/apikey.go               # [MODIFY] 同上
├── internal/handler/template.go             # [MODIFY] 同上
├── internal/handler/project.go              # [MODIFY] 同上（4 处）
├── internal/handler/doc.go                   # [MODIFY] LIKE 改用 helper
├── internal/handler/llm_config.go            # [MODIFY] 允许读写 embedding_model
├── web/（LLM 配置模板与 JS）                 # [MODIFY] LLM 配置表单增加「Embedding 模型」输入框
├── main.go 或 router 装配处                  # [MODIFY] 构造 rag.Syncer 并在 PG 启用时 Start
├── cmd/migrate-mysql-pg/main.go             # [NEW] 迁移工具：MYSQL_DSN/PG_DSN，PG 建表，逐表批量复制（SkipHooks），setval，对账，--dry-run
├── config.yaml                               # [MODIFY] database.driver 及 PG 示例；search 增加 pg_fts/embedding_dim/rag_sync_minutes/rag_workers
├── deploy/docker-compose.pg.yml              # [NEW] PG + pgvector + zhparser 镜像编排
├── README.md / README.zh-CN.md               # [MODIFY] PG 配置、扩展前置条件、迁移步骤、RAG 配置说明
├── go.mod / go.sum                           # [MODIFY] 新增 postgres 驱动与 pgvector-go
```

## 关键代码结构

```
// internal/database/dialect.go
func DriverOf(driver, dsn string) string        // 自动识别：postgres / sqlite / mysql
func IsPostgres(db *gorm.DB) bool

// internal/database/schema_patch.go
func patchSchemaForPostgres(db *gorm.DB, models []any) error // longtext→text；users.username/email→citext

// internal/search/search.go
func LikeI(tx *gorm.DB, cols []string, pattern string) *gorm.DB // postgres→ILIKE，其余→LIKE

// internal/llm/client.go
func (c *Client) Embed(ctx context.Context, model string, texts []string) ([][]float32, error)

// internal/rag
type Syncer struct{ /* db, llm, cfg, queue chan uint, ready atomic.Bool, watermark */ }
func (s *Syncer) Start()
func (s *Syncer) Enqueue(docID uint)   // 非阻塞，满则丢弃由增量兜底
func (s *Syncer) Ready() bool

type Hit struct { DocumentID uint; ChunkIndex int; Heading, Snippet string }
func (s *Syncer) Retrieve(query string, topK int) ([]Hit, error)
```

## Agent Extensions

### SubAgent

- **code-explorer**
- Purpose: 以 medium 深度定位所有 `LIKE` 调用点、`reindexDocAsync/deindexDocAsync` 全部调用处、以及 LLM 配置表单对应的 web 模板与 JS 文件
- Expected outcome: 输出精确的文件路径与行号清单，确保 LikeI 替换与 RAG 钩子无遗漏

## CR 修正清单（已全部纳入）

| # | 修正 | 纳入位置 |
| --- | --- | --- |
| 1 | html/canvas 类型排除出 tsvector 与 RAG | 决策 8、pgfts.go、chunker.go |
| 2 | users.username/email 在 PG 用 citext | 决策 3、schema_patch.go、pg_init.go |
| 3 | PG 专有对象走原生 DDL，标 `-:migration` | 实施注意事项、pg_init.go、model.go |
| 4 | longtext 不改 Go 类型，patch 缓存 schema | 决策 2、schema_patch.go |
| 5 | RAG 钩子挂 App 层，不被 ES 短路 | 决策 10、handler/app.go |
| 6 | 有界队列 + 固定 worker | 决策 11、rag/sync.go |
| 7 | 默认 LLMConfig 的 embedding_model；model/dim 变更重建 | 决策 12、model.go DocChunk |
| 8 | FTS 排序 ts_rank_cd DESC, orderCol DESC | 「PG 全文排序口径」 |
| 9 | RAG 全文腿复用 search.Service | 决策 13、search.go 暴露 PGFTS |
| + | driver 按 DSN 自动识别 | 决策 1、dialect.go |
| + | 迁移 SkipHooks、不执行 seed/backfill | 实施注意事项 |