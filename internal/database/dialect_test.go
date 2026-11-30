package database

import (
	"os"
	"strings"
	"testing"

	"doc-share/internal/config"
	"doc-share/internal/model"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// upsert 与 handler 层 SystemSetting 的写法一致：按 key 冲突时更新 value
func upsert() clause.OnConflict {
	return clause.OnConflict{
		Columns:   []clause.Column{{Name: "key"}},
		DoUpdates: clause.AssignmentColumns([]string{"value"}),
	}
}

func TestDriverOf(t *testing.T) {
	cases := []struct{ driver, dsn, want string }{
		{"", "", DriverMySQL}, // 存量部署：无 driver、无 DSN → MySQL 默认
		{"", "root:pass@tcp(127.0.0.1:3306)/docshare?charset=utf8mb4&parseTime=True", DriverMySQL},
		{"", "postgres://user:pass@127.0.0.1:5432/docshare", DriverPostgres},
		{"", "postgresql://user@localhost/docshare?sslmode=disable", DriverPostgres},
		{"", "host=localhost user=gorm password=gorm dbname=gorm port=5432", DriverPostgres},
		{"mysql", "postgres://x/y", DriverMySQL},     // 显式配置优先
		{"Postgres", "root@tcp(x)/y", DriverPostgres}, // 大小写不敏感
		{"postgresql", "", DriverPostgres},
		{"pg", "", DriverPostgres},
	}
	for _, c := range cases {
		if got := DriverOf(c.driver, c.dsn); got != c.want {
			t.Errorf("DriverOf(%q,%q)=%q want %q", c.driver, c.dsn, got, c.want)
		}
	}
}

// TestPostgresIntegration 在 DOC_SHARE_TEST_PG_DSN 指向一个可丢弃的 PostgreSQL 库时运行，
// 否则跳过。验证方言映射、大小写不敏感与唯一约束与 MySQL 行为对齐。
func TestPostgresIntegration(t *testing.T) {
	dsn := os.Getenv("DOC_SHARE_TEST_PG_DSN")
	if dsn == "" {
		t.Skip("DOC_SHARE_TEST_PG_DSN 未设置，跳过 PG 集成测试")
	}
	cfg := &config.DatabaseConfig{Driver: DriverPostgres, DSN: dsn, MaxOpenConn: 4, MaxIdleConn: 2}
	db, err := Open(cfg)
	if err != nil {
		t.Fatalf("open postgres: %v", err)
	}
	if !IsPostgres(db) {
		t.Fatal("expected postgres dialect")
	}
	// 干净起点：仅清理本测试会写入的表与配置
	t.Cleanup(func() {
		_ = db.Where("key = ?", "pg_test_key").Delete(&model.SystemSetting{}).Error
		_ = db.Exec("DROP TEXT SEARCH CONFIGURATION IF EXISTS chinese").Error
		_ = db.Migrator().DropTable(&model.User{}, &model.Document{})
	})
	_ = db.Migrator().DropTable(&model.Document{}, &model.User{})
	if err := Migrate(db); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	// 1. 无 size 的 string 字段在 PG 上映射为 text（而非 MySQL 的 longtext）
	ct, err := db.Migrator().ColumnTypes(&model.Document{})
	if err != nil {
		t.Fatalf("column types: %v", err)
	}
	var contentIsText bool
	for _, c := range ct {
		if c.Name() == "content" {
			contentIsText = strings.EqualFold(c.DatabaseTypeName(), "text")
		}
	}
	if !contentIsText {
		t.Fatalf("documents.content 在 PG 上应为 text")
	}

	// 2. 大容量正文（> 64KB）可写入并读回
	big := strings.Repeat("知识库", 30000) // 90KB
	doc := &model.Document{Title: "pg-big", Slug: "pg-big", Type: model.DocTypeMarkdown, Content: big}
	if err := db.Create(doc).Error; err != nil {
		t.Fatalf("create big doc: %v", err)
	}
	var got model.Document
	if err := db.First(&got, doc.ID).Error; err != nil || len(got.Content) != len(big) {
		t.Fatalf("read back big doc: err=%v len=%d", err, len(got.Content))
	}

	// 3. ILIKE：大小写不敏感模糊匹配（与 MySQL ci 排序规则一致）
	u := &model.User{Username: "AlicePG", Nickname: "Alice", PasswordHash: "x", Status: model.StatusEnabled}
	if err := db.Create(u).Error; err != nil {
		t.Fatalf("create user: %v", err)
	}
	var n int64
	db.Model(&model.User{}).Where("username "+LikeOp(db)+" ?", "%alicepg%").Count(&n)
	if n != 1 {
		t.Fatalf("ILIKE 应命中 1 条，实际 %d", n)
	}

	// 4. EqCI：大小写不敏感等值（登录路径）
	var found model.User
	if err := db.Where(EqCI(db, "username"), "alicepg").First(&found).Error; err != nil || found.ID != u.ID {
		t.Fatalf("EqCI 应按大小写不敏感命中，err=%v", err)
	}

	// 5. 唯一约束：仅大小写不同的用户名被拒绝（MySQL ci 排序规则下同样拒绝），并翻译为 ErrDuplicatedKey
	dup := &model.User{Username: "ALICEPG", PasswordHash: "x", Status: model.StatusEnabled}
	err = db.Create(dup).Error
	if err == nil || err != gorm.ErrDuplicatedKey {
		t.Fatalf("大小写重复用户名应返回 gorm.ErrDuplicatedKey，实际 %v", err)
	}

	// 6. OnConflict 在 PG 上按方言生成
	row := &model.SystemSetting{Key: "pg_test_key", Value: "1"}
	if err := db.Clauses(upsert()).Create(row).Error; err != nil {
		t.Fatalf("upsert: %v", err)
	}
	row.Value = "2"
	if err := db.Clauses(upsert()).Create(row).Error; err != nil {
		t.Fatalf("upsert again: %v", err)
	}
	var v model.SystemSetting
	db.Where(clause.Eq{Column: "key", Value: "pg_test_key"}).First(&v)
	if v.Value != "2" {
		t.Fatalf("upsert 后值应为 2，实际 %q", v.Value)
	}

	// 7. MySQL→PG 迁移工具链路：清空目标表后从 sqlite 源复制，保留 ID，序列重置后新插入不与旧 ID 冲突
	models := []any{&model.User{}, &model.SystemSetting{}}
	if err := TruncateAll(db, models); err != nil {
		t.Fatalf("truncate: %v", err)
	}
	src := openSQLite(t)
	if err := src.AutoMigrate(models...); err != nil {
		t.Fatalf("sqlite migrate: %v", err)
	}
	for i := 1; i <= 3; i++ {
		if err := src.Create(&model.User{Username: "m" + string(rune('0'+i)), PasswordHash: "x", Status: model.StatusEnabled}).Error; err != nil {
			t.Fatalf("seed sqlite: %v", err)
		}
	}
	if _, err := CopyAll(src, db, models, 2, false); err != nil {
		t.Fatalf("copy to pg: %v", err)
	}
	if err := ResetSequences(db, models); err != nil {
		t.Fatalf("reset sequences: %v", err)
	}
	fresh := &model.User{Username: "fresh-after-migrate", PasswordHash: "x", Status: model.StatusEnabled}
	if err := db.Create(fresh).Error; err != nil {
		t.Fatalf("create after migrate: %v", err)
	}
	if fresh.ID != 4 {
		t.Fatalf("序列应从迁移最大 ID 之后继续，实际新 ID=%d", fresh.ID)
	}
}
