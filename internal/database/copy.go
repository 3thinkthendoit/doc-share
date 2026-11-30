package database

import (
	"fmt"
	"reflect"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// CopyReport 单表的迁移结果。
type CopyReport struct {
	Table  string
	Source int64 // 源表行数
	Target int64 // 迁移后目标表行数
	Copied int64 // 本次实际写入行数
}

// CopyAll 把 src 的全部业务表按主键顺序分批复制到 dst，保留 ID / 时间戳 / 软删标记（含回收站中的行）。
// 目标表非空时拒绝，避免主键冲突造成半量数据。整个复制在一个目标库事务内完成，任一表失败全部回滚。
// dryRun 只统计行数不写入，用于迁移前对账；目标库尚未建表时目标行数记为 -1（显示「缺表」）。
// SkipHooks：模型当前没有 Create 钩子，显式关闭以防将来新增钩子改写历史数据。
func CopyAll(src, dst *gorm.DB, models []any, batch int, dryRun bool) ([]CopyReport, error) {
	if batch <= 0 {
		batch = 500
	}
	reports := make([]CopyReport, 0, len(models))
	if dryRun {
		for _, m := range models {
			stmt := &gorm.Statement{DB: dst}
			if err := stmt.Parse(m); err != nil {
				return reports, fmt.Errorf("parse %T: %w", m, err)
			}
			rep := CopyReport{Table: stmt.Schema.Table, Target: -1}
			if err := src.Unscoped().Model(m).Count(&rep.Source).Error; err != nil {
				return reports, fmt.Errorf("count %s: %w", rep.Table, err)
			}
			// 目标表不存在是 dry-run 的正常情形（尚未建表），不视为错误
			if dst.Migrator().HasTable(m) {
				_ = dst.Unscoped().Model(m).Count(&rep.Target).Error
			}
			reports = append(reports, rep)
		}
		return reports, nil
	}

	err := dst.Transaction(func(tx *gorm.DB) error {
		for _, m := range models {
			stmt := &gorm.Statement{DB: tx}
			if err := stmt.Parse(m); err != nil {
				return fmt.Errorf("parse %T: %w", m, err)
			}
			table := stmt.Schema.Table

			// Unscoped：回收站中的软删行同样要迁，否则用户还原时数据已丢
			var srcN, dstN int64
			if err := src.Unscoped().Model(m).Count(&srcN).Error; err != nil {
				return fmt.Errorf("count %s: %w", table, err)
			}
			if err := tx.Unscoped().Model(m).Count(&dstN).Error; err != nil {
				return fmt.Errorf("count %s: %w", table, err)
			}
			if dstN > 0 {
				return fmt.Errorf("目标表 %s 已有 %d 行，请先清空或使用 --force", table, dstN)
			}
			rep := CopyReport{Table: table, Source: srcN}
			copied, err := copyTable(src, tx, m, stmt, batch)
			if err != nil {
				return fmt.Errorf("copy %s: %w", table, err)
			}
			if err := tx.Unscoped().Model(m).Count(&rep.Target).Error; err != nil {
				return fmt.Errorf("count %s: %w", table, err)
			}
			rep.Copied = copied
			reports = append(reports, rep)
		}
		return nil
	})
	if err != nil {
		return reports, err
	}
	for i := range reports {
		if reports[i].Source != reports[i].Target {
			return reports, fmt.Errorf("对账失败：%s 源 %d 行 / 目标 %d 行", reports[i].Table, reports[i].Source, reports[i].Target)
		}
	}
	return reports, nil
}

// copyTable 按主键游标分批复制单表（含软删行），返回写入行数。
func copyTable(src, dst *gorm.DB, model any, stmt *gorm.Statement, batch int) (int64, error) {
	sliceType := reflect.SliceOf(reflect.TypeOf(model))
	pk := stmt.Schema.PrioritizedPrimaryField
	var total int64
	var cursor any
	for {
		items := reflect.New(sliceType)
		q := src.Unscoped().Session(&gorm.Session{SkipHooks: true})
		if pk != nil {
			col := clause.Column{Name: pk.DBName}
			if total > 0 || cursor != nil {
				q = q.Where(clause.Gt{Column: col, Value: cursor})
			}
			q = q.Order(clause.OrderByColumn{Column: col})
		}
		if err := q.Limit(batch).Find(items.Interface()).Error; err != nil {
			return total, err
		}
		n := items.Elem().Len()
		if n == 0 {
			return total, nil
		}
		if err := dst.Session(&gorm.Session{SkipHooks: true}).Create(items.Interface()).Error; err != nil {
			return total, err
		}
		total += int64(n)
		if pk == nil || n < batch {
			return total, nil
		}
		v, _ := pk.ValueOf(stmt.Context, items.Elem().Index(n-1))
		cursor = v
	}
}

// ResetSequences 把 PG 每张表的自增序列推进到当前最大 ID，之后插入由序列分配、不会与迁移来的 ID 冲突。
// 仅 PostgreSQL 生效，其它方言 no-op。
func ResetSequences(db *gorm.DB, models []any) error {
	if !IsPostgres(db) {
		return nil
	}
	for _, m := range models {
		stmt := &gorm.Statement{DB: db}
		if err := stmt.Parse(m); err != nil {
			return fmt.Errorf("parse %T: %w", m, err)
		}
		pk := stmt.Schema.PrioritizedPrimaryField
		if pk == nil || !pk.AutoIncrement {
			continue
		}
		table := stmt.Quote(stmt.Schema.Table)
		col := stmt.Quote(pk.DBName)
		// pg_get_serial_sequence 的两个参数必须是字符串字面量（单引号），传标识符会报 column does not exist；
		// 用绑定参数传入未加引号的原始名称，由 PG 自行按 search_path 解析
		if err := db.Exec("SELECT setval(pg_get_serial_sequence(?, ?), COALESCE((SELECT MAX("+col+") FROM "+table+"), 1))",
			stmt.Schema.Table, pk.DBName).Error; err != nil {
			return fmt.Errorf("setval %s: %w", stmt.Schema.Table, err)
		}
	}
	return nil
}

// TruncateAll 清空目标库中全部业务表（--force 时使用）。表间无外键，顺序无关。
func TruncateAll(db *gorm.DB, models []any) error {
	names := make([]string, 0, len(models))
	for _, m := range models {
		stmt := &gorm.Statement{DB: db}
		if err := stmt.Parse(m); err != nil {
			return fmt.Errorf("parse %T: %w", m, err)
		}
		names = append(names, stmt.Quote(stmt.Schema.Table))
	}
	if IsPostgres(db) {
		// 单条 TRUNCATE 重置表与序列，速度远快于逐表 DELETE
		return db.Exec("TRUNCATE TABLE " + join(names, ", ")).Error
	}
	// 非 PG（测试用 sqlite）逐表 DELETE
	for _, n := range names {
		if err := db.Exec("DELETE FROM " + n).Error; err != nil {
			return err
		}
	}
	return nil
}

func join(parts []string, sep string) string {
	out := ""
	for i, p := range parts {
		if i > 0 {
			out += sep
		}
		out += p
	}
	return out
}
