package search

import (
	"errors"
	"fmt"
	"log"
	"strings"
	"sync/atomic"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// pgFTS PostgreSQL 原生全文后端（zhparser + tsvector + GIN）。
//
// 定位介于 ES 与 LIKE 之间：ES 就绪时优先 ES；ES 未配置时若本后端就绪则走全文；
// 否则退回 title/slug LIKE。与 ES 一样只产出「有序文档 ID」，权限由调用方回表 + ScopeQuery 兜底。
//
// 索引口径与 ES 一致：只索引 type = 'markdown' 的正文（html 整站的正文是 manifest，mindmap/board/drawio 是 JSON/XML）。
// 非 markdown 文档仍可通过标题命中（查询同时保留 title ILIKE）。
type pgFTS struct {
	db    *gorm.DB
	ready atomic.Bool // 建列 / 触发器 / 索引 / 存量回填全部完成后才置位，避免半量结果接管查询
}

// ftsConfig text search configuration 名（由 database.initPostgres 创建，zhparser 分词）
const ftsConfig = "chinese"

// ftsQuery 生成 tsquery 的 SQL 片段：plainto_tsquery 把用户输入按分词器切词并 AND 组合，
// 不解析 AND/OR/! 等操作符语法，用户原样输入的关键词不会被当成语法出错。
const ftsQuery = "plainto_tsquery('" + ftsConfig + "', ?)"

// errNotApplicable 查询为空，无需全文后端，调用方走基础查询。
var errNotApplicable = errors.New("pgfts: 查询为空")

func newPGFTS(db *gorm.DB) *pgFTS { return &pgFTS{db: db} }

// pgQuoteIdent 以双引号包裹 PostgreSQL 标识符，内部引号翻倍；空串不会被包裹（调用方须自行判空）。
func pgQuoteIdent(s string) string {
	if s == "" {
		return ""
	}
	return `"` + strings.ReplaceAll(s, `"`, `""`) + `"`
}

// Start 建列、触发器、GIN 索引并回填存量数据。应在后台 goroutine 中执行，不阻塞启动；
// 任一步失败仅记录日志并保持未就绪（降级 LIKE）。
func (f *pgFTS) Start() {
	if err := f.init(); err != nil {
		log.Printf("[search] PG 全文索引初始化失败（降级为 LIKE）: %v", err)
		return
	}
	if err := f.backfill(); err != nil {
		log.Printf("[search] PG 全文存量回填失败（降级为 LIKE）: %v", err)
		return
	}
	f.ready.Store(true)
	log.Printf("[search] PG 全文检索已就绪（zhparser + tsvector GIN，仅索引 markdown 正文）")
}

// Ready 是否已就绪可接管查询。
func (f *pgFTS) Ready() bool { return f != nil && f.ready.Load() }

// init 幂等执行 DDL。CONCURRENTLY 建索引不阻塞写入，但要求不在事务内（db.Exec 为自动提交）。
func (f *pgFTS) init() error {
	// 配置由 initPostgres 以不带 schema 的名字创建，落在当时的 search_path（通常是 public），
	// 不一定在 pg_catalog。先用 regconfig 解析 OID（与非限定名引用同一套 search_path 规则，
	// 多 schema 同名不会取错行），再联 pg_namespace 取出 schema 拼限定名。
	// 注意：触发器的 regconfig 实参在 INSERT 时才求值，必须 schema 限定，
	// 否则报 22023 "text search configuration name must be schema-qualified"（regconfig::text 会因 search_path 命中而省略 schema，不可直接用）。
	var schema string
	if err := f.db.Raw(
		"SELECT n.nspname FROM pg_ts_config c JOIN pg_namespace n ON n.oid = c.cfgnamespace WHERE c.oid = ?::regconfig",
		ftsConfig,
	).Scan(&schema).Error; err != nil || schema == "" {
		return fmt.Errorf("text search configuration %q 不存在或不可解析（需 zhparser 扩展，由启动迁移创建）: %w", ftsConfig, err)
	}
	qualified := pgQuoteIdent(schema) + "." + pgQuoteIdent(ftsConfig)
	steps := []string{
		// 不进 AutoMigrate：MySQL / SQLite 没有 tsvector 类型
		"ALTER TABLE documents ADD COLUMN IF NOT EXISTS content_tsv tsvector",
		// 写时维护：仅 markdown 行计算，避免对 html 整站 manifest 做无意义的分词
		"DROP TRIGGER IF EXISTS trg_documents_tsv ON documents",
		"CREATE TRIGGER trg_documents_tsv BEFORE INSERT OR UPDATE OF title, content, type ON documents " +
			"FOR EACH ROW WHEN (NEW.type = 'markdown') " +
			"EXECUTE FUNCTION tsvector_update_trigger(content_tsv, '" + qualified + "', title, content)",
		// markdown 改成其他类型时清掉旧向量，否则残留的词会让该文档继续被全文命中
		"CREATE OR REPLACE FUNCTION doc_share_clear_tsv() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN NEW.content_tsv := NULL; RETURN NEW; END $$",
		"DROP TRIGGER IF EXISTS trg_documents_tsv_clear ON documents",
		"CREATE TRIGGER trg_documents_tsv_clear BEFORE INSERT OR UPDATE OF type ON documents " +
			"FOR EACH ROW WHEN (NEW.type <> 'markdown') EXECUTE FUNCTION doc_share_clear_tsv()",
		"CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_documents_content_tsv ON documents USING gin(content_tsv)",
	}
	for _, sql := range steps {
		if err := f.db.Exec(sql).Error; err != nil {
			return fmt.Errorf("%s: %w", firstWord(sql), err)
		}
	}
	return nil
}

// backfill 分批回填存量 markdown 文档（新写入由触发器维护）。小批次避免长事务与表级锁。
func (f *pgFTS) backfill() error {
	const batch = 500
	for {
		res := f.db.Exec(
			`UPDATE documents SET content_tsv = to_tsvector('`+ftsConfig+`', coalesce(title, '') || ' ' || content)
			 WHERE id IN (SELECT id FROM documents WHERE type = 'markdown' AND content_tsv IS NULL LIMIT ?)`,
			batch)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return nil
		}
	}
}

func firstWord(s string) string {
	for i := 0; i < len(s); i++ {
		if s[i] == ' ' {
			return s[:i]
		}
	}
	return s
}

// apply 在权限/过滤查询上叠加全文匹配；q 为空返回 nil（调用方走基础查询）。
func (f *pgFTS) apply(tx *gorm.DB, q string) *gorm.DB {
	if q == "" {
		return nil
	}
	// 全文命中 OR 标题 ILIKE：后者兼顾非 markdown 文档与分词器未切开的部分词
	return tx.Where("("+ftsQuery+" @@ content_tsv OR title ILIKE ?)", q, "%"+q+"%")
}

// Count 全文命中总数（权限范围已由 base 带入）。
func (f *pgFTS) Count(base *gorm.DB, q string) (int64, error) {
	tx := f.apply(base, q)
	if tx == nil {
		return 0, errNotApplicable
	}
	var n int64
	err := tx.Count(&n).Error
	return n, err
}

// Page 全文命中的一页有序文档 ID：相关度优先，其次与 LIKE 后端一致的 orderCol DESC, id DESC。
func (f *pgFTS) Page(base *gorm.DB, q, orderCol string, offset, limit int) ([]uint, error) {
	tx := f.pageQuery(base, q, orderCol, offset, limit)
	if tx == nil {
		return nil, errNotApplicable
	}
	var ids []uint
	err := tx.Pluck("id", &ids).Error
	return ids, err
}

// pageQuery 组装全文分页查询：只选 id 单列，相关度排序表达式参数化后写在 ORDER BY
// （多列结果会让 Pluck 的 database/sql 扫描失败）。不可用时返回 nil。
func (f *pgFTS) pageQuery(base *gorm.DB, q, orderCol string, offset, limit int) *gorm.DB {
	tx := f.apply(base, q)
	if tx == nil {
		return nil
	}
	// 必须放进同一个 OrderBy：GORM 合并多个 Order 时会丢掉前一个的 Expression，
	// 导致相关度排序静默失效。orderCol 来自白名单常量，不涉及用户输入。
	return tx.Select("id").
		Order(clause.OrderBy{Expression: clause.Expr{
			SQL:  "ts_rank_cd(content_tsv, " + ftsQuery + ") DESC, " + orderCol + " DESC, id DESC",
			Vars: []any{q},
		}}).
		Offset(offset).Limit(limit)
}
