package database

import (
	"log"

	"gorm.io/gorm"
)

// initPostgres 执行 PostgreSQL 专有初始化。AutoMigrate 之后调用。
// 任一步失败只记录日志，不阻断启动：缺扩展时只是失去 PG 专有能力（全文 / 向量），业务自动走通用路径。
func initPostgres(db *gorm.DB) error {
	// 1. 预装扩展（幂等）。需要数据库超级用户或扩展已预建；失败不致命。
	for _, ext := range []string{"vector", "zhparser"} {
		if err := db.Exec("CREATE EXTENSION IF NOT EXISTS " + ext).Error; err != nil {
			log.Printf("[migrate] 创建扩展 %s 失败（相关能力将降级）: %v", ext, err)
		}
	}

	// 2. 用户名大小写不敏感唯一约束，对齐 MySQL ci 排序规则的行为。
	// GORM AutoMigrate 创建的 uniqueIndex 区分大小写，这里补一个 LOWER(username) 函数唯一索引。
	// email 不需要：写入前已统一转小写，所有比较均走 LOWER(email)。
	// 若存量数据存在仅大小写不同的重复用户名，建索引会失败——此时仅告警，由运维处理数据。
	if err := db.Exec("CREATE UNIQUE INDEX IF NOT EXISTS uk_users_username_ci ON users (LOWER(username))").Error; err != nil {
		log.Printf("[migrate] 创建用户名大小写不敏感唯一索引失败: %v", err)
	}

	// 3. 全文检索（zhparser + tsvector）的 text search 配置；tsvector 列与索引由 search 包启用时创建。
	if err := ensureZhparserConfig(db); err != nil {
		log.Printf("[migrate] zhparser 全文配置初始化失败（全文检索将降级）: %v", err)
	}

	// 4. 向量表 doc_chunks 由 rag 包在 PG 启用时创建（见 pg_vector.go），此处无需处理。
	return nil
}

// ensureZhparserConfig 创建名为 chinese 的 text search configuration（PARSER=zhparser），
// 并把 token 类型映射到 simple 词典。已存在则不动（ADD MAPPING 是追加语义，重复执行会累积）。
func ensureZhparserConfig(db *gorm.DB) error {
	var exists bool
	if err := db.Raw("SELECT EXISTS (SELECT 1 FROM pg_ts_config WHERE cfgname = 'chinese')").Scan(&exists).Error; err != nil {
		return err
	}
	if exists {
		return nil
	}
	if err := db.Exec("CREATE TEXT SEARCH CONFIGURATION chinese (PARSER = zhparser)").Error; err != nil {
		return err
	}
	// 名词 / 形容词 / 动词 / 代词 / 副词 / 习语 / 缩写；其余 token 不索引
	for _, tok := range []string{"n", "a", "v", "i", "e", "l", "j"} {
		if err := db.Exec("ALTER TEXT SEARCH CONFIGURATION chinese ADD MAPPING FOR " + tok + " WITH simple").Error; err != nil {
			return err
		}
	}
	return nil
}
