package database

import (
	"errors"
	"fmt"
	"log"
	"os"
	"strings"
	"time"

	"doc-share/internal/config"
	"doc-share/internal/model"

	"golang.org/x/crypto/bcrypt"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/logger"
)

// Init 连接数据库、执行迁移并种子管理员账号
func Init(cfg *config.Config) (*gorm.DB, error) {
	db, err := Open(&cfg.Database)
	if err != nil {
		return nil, err
	}

	if err := Migrate(db); err != nil {
		return nil, err
	}

	// 回填失败则中断启动：聊天已不再读 system_settings 的 llm_*，漏迁会表现为「未配置」。
	if err := backfillLLMConfigs(db); err != nil {
		return nil, fmt.Errorf("backfill llm configs: %w", err)
	}
	if err := ensureSingleLLMDefault(db); err != nil {
		return nil, fmt.Errorf("ensure llm default: %w", err)
	}

	if err := backfillDocVersions(db); err != nil {
		log.Printf("[migrate] 回填文档版本号失败（可手动处理）: %v", err)
	}

	// 存量非空邮箱视为已验证（列新增前无法区分来源）；之后改邮箱会清零，避免 OAuth 误合并。
	if err := backfillEmailVerified(db); err != nil {
		log.Printf("[migrate] 回填邮箱验证标记失败（可手动处理）: %v", err)
	}

	// 分类时间列是后加的：旧行可能为 NULL，扫进 time.Time 会变成零值并在页面显示 0001-01-01。
	// 回填失败则中断启动，避免带着坏数据对外服务。
	if err := backfillCategoryTimes(db); err != nil {
		return nil, fmt.Errorf("backfill category times: %w", err)
	}

	if err := seedAdmin(db, cfg); err != nil {
		return nil, err
	}

	return db, nil
}

// Open 按 database.driver（或 DSN 形态）连接 MySQL / PostgreSQL。
func Open(cfg *config.DatabaseConfig) (*gorm.DB, error) {
	level := logger.Warn
	if cfg.ShowLog {
		level = logger.Info
	}
	gormCfg := &gorm.Config{
		Logger: logger.Default.LogMode(level),
		// 翻译驱动错误（如唯一键冲突 → gorm.ErrDuplicatedKey），供业务层精确归因
		TranslateError: true,
		// 不建数据库外键：project_id/category_id 用 0 表示未分组，与 FK 冲突；
		// 引用完整性由应用层 validProjectRef/validCategoryRef 校验保证
		DisableForeignKeyConstraintWhenMigrating: true,
	}

	var dialector gorm.Dialector
	driver := DriverOf(cfg.Driver, cfg.DSN)
	switch driver {
	case DriverPostgres:
		dialector = postgres.Open(cfg.DSN)
	default:
		dialector = mysql.Open(cfg.DSN)
	}
	db, err := gorm.Open(dialector, gormCfg)
	if err != nil {
		return nil, fmt.Errorf("connect %s: %w", driver, err)
	}

	sqlDB, err := db.DB()
	if err != nil {
		return nil, err
	}
	sqlDB.SetMaxOpenConns(cfg.MaxOpenConn)
	sqlDB.SetMaxIdleConns(cfg.MaxIdleConn)
	// 避免空闲连接超过 MySQL wait_timeout 后仍被复用导致偶发握手失败
	sqlDB.SetConnMaxLifetime(time.Hour)
	sqlDB.SetConnMaxIdleTime(10 * time.Minute)
	return db, nil
}

// allModels 参与自动迁移的全部模型。数据迁移工具复用此列表逐表复制。
func allModels() []any {
	return []any{
		&model.User{}, &model.Project{}, &model.Category{}, &model.ApiKey{}, &model.Document{}, &model.Share{}, &model.ProjectShare{}, &model.ShareAccessRequest{}, &model.SystemSetting{},
		&model.DocumentRevision{}, &model.Comment{}, &model.DocumentVisitor{}, &model.ProjectMember{}, &model.Message{}, &model.DocTemplate{},
		&model.ChatSession{}, &model.ChatMessage{}, &model.ChatSkill{}, &model.LLMConfig{}, &model.OpenAPINonce{}, &model.OAuthIdentity{},
		&model.OAuthClient{}, &model.OAuthCode{}, &model.OAuthConsent{}, &model.OAuthRefreshToken{},
	}
}

// Models 参与自动迁移的全部模型（按迁移顺序），供迁移工具逐表复制。
func Models() []any { return allModels() }

// Migrate 建表 / 补列并执行方言相关的初始化。幂等，应用启动与数据迁移工具共用。
func Migrate(db *gorm.DB) error {
	if err := db.AutoMigrate(allModels()...); err != nil {
		return fmt.Errorf("auto migrate: %w", err)
	}
	if err := dropLegacyIndexes(db); err != nil {
		log.Printf("[migrate] 清理旧索引失败（可手动处理）: %v", err)
	}
	if IsPostgres(db) {
		if err := initPostgres(db); err != nil {
			// 扩展缺失等不阻断启动：仅失去 PG 专有能力，业务降级到通用路径
			log.Printf("[migrate] PostgreSQL 专有初始化未完成（已降级）: %v", err)
		}
	}
	return nil
}

// dropLegacyIndexes 清理历史遗留索引：AutoMigrate 只建不删。
// categories 改为个人所有后，旧的全局唯一索引 idx_categories_name 会阻止不同用户的同名分类。
// 经 Migrator 判断与删除，MySQL / PostgreSQL / SQLite 均适用。
func dropLegacyIndexes(db *gorm.DB) error {
	const legacy = "idx_categories_name"
	m := db.Migrator()
	if !m.HasIndex(&model.Category{}, legacy) {
		return nil
	}
	if err := m.DropIndex(&model.Category{}, legacy); err != nil {
		return err
	}
	log.Printf("[migrate] 已删除旧索引 categories.%s（分类改为个人唯一）", legacy)
	return nil
}

// backfillLLMConfigs 将旧 system_settings 的 llm_* 单槽配置迁入 llm_configs（仅表空时执行一次）。
func backfillLLMConfigs(db *gorm.DB) error {
	var n int64
	if err := db.Model(&model.LLMConfig{}).Count(&n).Error; err != nil {
		return err
	}
	if n > 0 {
		return nil
	}
	keys := []string{"llm_base_url", "llm_api_key", "llm_model", "llm_temperature"}
	keyArgs := make([]interface{}, len(keys))
	for i, k := range keys {
		keyArgs[i] = k
	}
	var rows []model.SystemSetting
	if err := db.Where(clause.IN{Column: clause.Column{Name: "key"}, Values: keyArgs}).Find(&rows).Error; err != nil {
		return err
	}
	vals := map[string]string{}
	for _, r := range rows {
		vals[r.Key] = r.Value
	}
	baseURL := strings.TrimSpace(vals["llm_base_url"])
	modelName := strings.TrimSpace(vals["llm_model"])
	// 缺地址或缺模型的半成品不能当默认：聊天会判未配置，又因为是唯一一条而删不掉
	if baseURL == "" || modelName == "" {
		return nil
	}
	cfg := model.LLMConfig{
		Name:        "默认",
		BaseURL:     baseURL,
		APIKey:      strings.TrimSpace(vals["llm_api_key"]),
		Model:       modelName,
		Temperature: strings.TrimSpace(vals["llm_temperature"]),
		IsDefault:   true,
		DefaultMark: model.LLMDefaultMark(true),
	}
	if err := db.Create(&cfg).Error; err != nil {
		return err
	}
	log.Printf("[migrate] 已从 system_settings 回填 1 条 LLM 配置（id=%d）", cfg.ID)
	return nil
}

// ensureSingleLLMDefault 把默认收敛成至多一条，并写上唯一槽。无默认但有配置时提升最早一条。
func ensureSingleLLMDefault(db *gorm.DB) error {
	var rows []model.LLMConfig
	if err := db.Order("is_default DESC, id ASC").Find(&rows).Error; err != nil {
		return err
	}
	if len(rows) == 0 {
		return nil
	}
	var winner uint
	defaults := 0
	for _, r := range rows {
		if r.IsDefault {
			defaults++
			if winner == 0 {
				winner = r.ID
			}
		}
	}
	if winner == 0 {
		winner = rows[0].ID
	}
	if defaults == 1 && rows[0].IsDefault && rows[0].DefaultMark != nil && *rows[0].DefaultMark == 1 {
		ok := true
		for _, r := range rows[1:] {
			if r.IsDefault || r.DefaultMark != nil {
				ok = false
				break
			}
		}
		if ok {
			return nil
		}
	}
	return db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&model.LLMConfig{}).Where("1 = 1").
			Updates(map[string]any{"is_default": false, "default_mark": nil}).Error; err != nil {
			return err
		}
		res := tx.Model(&model.LLMConfig{}).Where("id = ?", winner).
			Updates(map[string]any{"is_default": true, "default_mark": 1})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return fmt.Errorf("llm default row %d missing", winner)
		}
		return nil
	})
}

// backfillDocVersions 全量回填业务版本号：version = v1.0.{content_version}（规则见 model.DerivedVersion）。
// 版本号改为系统自动派生后，历史文档的手填值 / 空值在启动时统一归一；幂等操作，重复执行无副作用。
// 按派生值分组批量 UPDATE（而非逐行），且不用 SQL CONCAT——SQLite 无该函数，Go 层拼接保证跨方言一致
func backfillDocVersions(db *gorm.DB) error {
	var docs []struct {
		ID             uint
		ContentVersion int64
		Version        string
	}
	if err := db.Model(&model.Document{}).Select("id", "content_version", "version").Find(&docs).Error; err != nil {
		return err
	}
	// 仅收集与派生值不一致的行，按目标版本号聚合 id，每组一条 UPDATE
	byVersion := make(map[string][]uint)
	for _, d := range docs {
		if want := model.DerivedVersion(d.ContentVersion); d.Version != want {
			byVersion[want] = append(byVersion[want], d.ID)
		}
	}
	total := 0
	for ver, ids := range byVersion {
		if err := db.Model(&model.Document{}).Where("id IN ?", ids).Update("version", ver).Error; err != nil {
			return err
		}
		total += len(ids)
	}
	if total > 0 {
		log.Printf("[migrate] 已回填 %d 篇文档的版本号（自动派生 v1.0.N）", total)
	}
	return nil
}

const keyMigrateEmailVerified = "migrate_email_verified_v1"

// backfillEmailVerified 一次性：存量非空邮箱标为已验证。之后资料/管理端改邮箱会清零，OAuth 仅合并已验证邮箱。
func backfillEmailVerified(db *gorm.DB) error {
	var flag model.SystemSetting
	err := db.Where(clause.Eq{Column: "key", Value: keyMigrateEmailVerified}).First(&flag).Error
	if err == nil {
		return nil
	}
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	res := db.Model(&model.User{}).Where("email <> '' AND email_verified = ?", false).Update("email_verified", true)
	if res.Error != nil {
		return res.Error
	}
	if err := db.Create(&model.SystemSetting{Key: keyMigrateEmailVerified, Value: "1"}).Error; err != nil {
		return err
	}
	if res.RowsAffected > 0 {
		log.Printf("[migrate] 已将 %d 个存量邮箱标为已验证（仅执行一次）", res.RowsAffected)
	}
	return nil
}

// backfillCategoryTimes 给历史分类补上创建/更新时间。
// 这两列是后加的：AutoMigrate ADD COLUMN 后旧行多为 NULL；GORM 扫 NULL 进 time.Time 会得到零值
// （不是报错），页面会显示 0001-01-01。没有真实历史，只能记为本次启动时刻；已有值的行不改。幂等。
func backfillCategoryTimes(db *gorm.DB) error {
	if !db.Migrator().HasColumn(&model.Category{}, "CreatedAt") {
		return nil
	}
	now := time.Now()
	// 同时覆盖 NULL 与已写入的零值时间（如 '0001-01-01'），避免漏填
	zero := time.Time{}
	res := db.Exec("UPDATE categories SET created_at = ? WHERE created_at IS NULL OR created_at <= ?", now, zero)
	if res.Error != nil {
		return res.Error
	}
	n := res.RowsAffected
	res = db.Exec("UPDATE categories SET updated_at = ? WHERE updated_at IS NULL OR updated_at <= ?", now, zero)
	if res.Error != nil {
		return res.Error
	}
	if n += res.RowsAffected; n > 0 {
		log.Printf("[migrate] 已回填 %d 处分类创建/更新时间（历史行无真实时间戳，记为启动时刻）", n)
	}
	return nil
}

const weakDefaultAdminPassword = "admin123"

// seedAdmin 首次运行时创建默认管理员
func seedAdmin(db *gorm.DB, cfg *config.Config) error {
	var count int64
	if err := db.Model(&model.User{}).Where("role = ?", model.RoleAdmin).Count(&count).Error; err != nil {
		return err
	}
	if count > 0 {
		return nil
	}
	// 拒绝弱默认口令落库（已有管理员的存量部署不受影响）
	if cfg.Auth.DefaultPassword == "" || cfg.Auth.DefaultPassword == weakDefaultAdminPassword {
		if os.Getenv("DOC_SHARE_ALLOW_INSECURE_DEFAULTS") != "true" {
			return fmt.Errorf("首次创建管理员拒绝使用弱默认口令 admin123；请设置 DOC_SHARE_ADMIN_PASSWORD，本地调试可设 DOC_SHARE_ALLOW_INSECURE_DEFAULTS=true")
		}
	}

	hash, err := bcrypt.GenerateFromPassword([]byte(cfg.Auth.DefaultPassword), bcrypt.DefaultCost)
	if err != nil {
		return err
	}
	admin := model.User{
		Username:     cfg.Auth.DefaultAdmin,
		PasswordHash: string(hash),
		Nickname:     "管理员",
		Role:         model.RoleAdmin,
		Status:       model.StatusEnabled,
	}
	if err := db.Create(&admin).Error; err != nil {
		return err
	}
	log.Printf("[seed] 已创建默认管理员账号: %s / %s (请尽快修改密码)", cfg.Auth.DefaultAdmin, cfg.Auth.DefaultPassword)
	return nil
}
