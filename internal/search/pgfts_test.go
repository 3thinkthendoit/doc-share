package search

import (
	"strings"
	"testing"

	"gorm.io/gorm"

	"doc-share/internal/model"
)

// TestPGFTSPageQueryShape 不依赖 PG：用 DryRun 校验分页 SQL 的形态——只选 id、
// 相关度表达式参数化在 ORDER BY、查询词不拼进 SQL 文本。
func TestPGFTSPageQueryShape(t *testing.T) {
	db := newTestDB(t).Session(&gorm.Session{DryRun: true})
	f := &pgFTS{db: db}
	q := "x'); DROP TABLE documents; --"
	tx := f.pageQuery(db.Model(&model.Document{}), q, "updated_at", 20, 5)
	var ids []uint
	stmt := tx.Find(&ids).Statement
	sql := stmt.SQL.String()
	for _, want := range []string{"SELECT `id` FROM `documents`", "ORDER BY ts_rank_cd(content_tsv, plainto_tsquery('chinese', ?)) DESC, updated_at DESC, id DESC", "LIMIT 5", "OFFSET 20"} {
		if !strings.Contains(sql, want) {
			t.Fatalf("SQL 应包含 %q，实际: %s", want, sql)
		}
	}
	if strings.Contains(sql, "DROP TABLE") {
		t.Fatalf("查询词不得拼进 SQL: %s", sql)
	}
	// 相关度排序是独立的 OrderBy 子句，且查询词作为绑定变量出现
	if len(stmt.Vars) < 1 || stmt.Vars[len(stmt.Vars)-1] != q {
		t.Fatalf("ORDER BY 表达式应参数化: vars=%v", stmt.Vars)
	}
}
