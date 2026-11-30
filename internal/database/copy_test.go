package database

import (
	"testing"
	"time"

	"doc-share/internal/model"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
)

func openSQLite(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open("file::memory:?cache=private"), &gorm.Config{
		DisableForeignKeyConstraintWhenMigrating: true,
	})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	sqlDB, _ := db.DB()
	sqlDB.SetMaxOpenConns(1)
	return db
}

// TestCopyAll 用 sqlite→sqlite 验证逐表复制：保留 ID / 时间戳，小批量分页正确，
// dry-run 不写入，目标非空拒绝，--force 清空后可重迁，字符串主键表也能走游标。
func TestCopyAll(t *testing.T) {
	src, dst := openSQLite(t), openSQLite(t)
	models := []any{&model.User{}, &model.SystemSetting{}}
	for _, db := range []*gorm.DB{src, dst} {
		if err := db.AutoMigrate(models...); err != nil {
			t.Fatalf("migrate: %v", err)
		}
	}
	ts := time.Date(2024, 3, 4, 5, 6, 7, 0, time.UTC)
	for i := 1; i <= 7; i++ {
		u := &model.User{Username: string(rune('a' + i)), Nickname: "n", PasswordHash: "x", Status: model.StatusEnabled, CreatedAt: ts}
		if err := src.Create(u).Error; err != nil {
			t.Fatalf("seed user: %v", err)
		}
	}
	if err := src.Create(&model.SystemSetting{Key: "k1", Value: "v1", UpdatedAt: ts}).Error; err != nil {
		t.Fatalf("seed setting: %v", err)
	}

	// dry-run：只统计不写入
	reports, err := CopyAll(src, dst, models, 3, true)
	if err != nil {
		t.Fatalf("dry-run: %v", err)
	}
	if reports[0].Source != 7 || reports[0].Target != 0 || reports[0].Copied != 0 {
		t.Fatalf("dry-run 报告错误: %+v", reports[0])
	}
	var n int64
	dst.Model(&model.User{}).Count(&n)
	if n != 0 {
		t.Fatalf("dry-run 不应写入，实际 %d 行", n)
	}

	// 正式复制：batch=3 覆盖多页与不足一页的情形
	reports, err = CopyAll(src, dst, models, 3, false)
	if err != nil {
		t.Fatalf("copy: %v", err)
	}
	for _, r := range reports {
		if r.Source != r.Target || r.Source != r.Copied {
			t.Fatalf("%s 对账不一致: %+v", r.Table, r)
		}
	}
	var u model.User
	if err := dst.First(&u, 5).Error; err != nil {
		t.Fatalf("read copied user: %v", err)
	}
	if u.CreatedAt.UTC().Format(time.RFC3339) != ts.Format(time.RFC3339) {
		t.Fatalf("时间戳未保留: %v", u.CreatedAt)
	}
	var s model.SystemSetting
	if err := dst.Where("key = ?", "k1").First(&s).Error; err != nil || s.Value != "v1" {
		t.Fatalf("字符串主键表复制失败: err=%v v=%q", err, s.Value)
	}

	// 目标非空：拒绝
	if _, err := CopyAll(src, dst, models, 3, false); err == nil {
		t.Fatal("目标表非空应拒绝")
	}
	// --force 清空后可重迁
	if err := TruncateAll(dst, models); err != nil {
		t.Fatalf("truncate: %v", err)
	}
	if _, err := CopyAll(src, dst, models, 3, false); err != nil {
		t.Fatalf("re-copy: %v", err)
	}
	// 序列重置在非 PG 下为 no-op
	if err := ResetSequences(dst, models); err != nil {
		t.Fatalf("reset sequences on sqlite should be no-op: %v", err)
	}

	// 软删行（回收站）必须一起迁，否则还原时数据已丢
	dmodels := []any{&model.Document{}}
	if err := src.AutoMigrate(dmodels...); err != nil || dst.AutoMigrate(dmodels...) != nil {
		t.Fatalf("migrate documents: %v", err)
	}
	deleted := model.Document{Title: "已删除", Slug: "del-slug", Type: model.DocTypeMarkdown, Content: "x"}
	deleted.DeletedAt = gorm.DeletedAt{Time: ts, Valid: true}
	if err := src.Create(&deleted).Error; err != nil {
		t.Fatalf("seed deleted doc: %v", err)
	}
	if err := src.Create(&model.Document{Title: "正常", Slug: "live-slug", Type: model.DocTypeMarkdown, Content: "y"}).Error; err != nil {
		t.Fatalf("seed live doc: %v", err)
	}
	reps, err := CopyAll(src, dst, dmodels, 10, false)
	if err != nil {
		t.Fatalf("copy documents: %v", err)
	}
	if reps[0].Source != 2 || reps[0].Target != 2 {
		t.Fatalf("软删行未迁移: %+v", reps[0])
	}
	var got model.Document
	if err := dst.Unscoped().First(&got, deleted.ID).Error; err != nil || !got.DeletedAt.Valid {
		t.Fatalf("回收站文档应保留 deleted_at: err=%v valid=%v", err, got.DeletedAt.Valid)
	}

	// dry-run：目标库缺表时不报错，目标行数记为 -1
	empty := openSQLite(t)
	reps, err = CopyAll(src, empty, dmodels, 10, true)
	if err != nil || reps[0].Target != -1 || reps[0].Source != 2 {
		t.Fatalf("dry-run 缺表应容错: err=%v %+v", err, reps)
	}
	// 复制失败时整个事务回滚：第二张表非空被拒绝，第一张表已写入的行也必须撤回
	src.Create(&model.Document{Title: "第三篇", Slug: "third-slug", Type: model.DocTypeMarkdown, Content: "z"})
	fresh := openSQLite(t)
	if err := fresh.AutoMigrate(&model.Document{}, &model.User{}); err != nil {
		t.Fatalf("migrate fresh: %v", err)
	}
	if err := fresh.Create(&model.User{Username: "pre-existing", PasswordHash: "x", Status: model.StatusEnabled}).Error; err != nil {
		t.Fatalf("seed fresh: %v", err)
	}
	if _, err := CopyAll(src, fresh, []any{&model.Document{}, &model.User{}}, 10, false); err == nil {
		t.Fatal("目标表非空应拒绝")
	}
	var leaked int64
	fresh.Unscoped().Model(&model.Document{}).Count(&leaked)
	if leaked != 0 {
		t.Fatalf("事务应回滚，documents 残留 %d 行", leaked)
	}
}
