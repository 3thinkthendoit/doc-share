package database

import (
	"strings"

	"gorm.io/gorm"
)

// 支持的数据库驱动名（config database.driver）
const (
	DriverMySQL    = "mysql"
	DriverPostgres = "postgres"
)

// DriverOf 解析数据库驱动：显式配置优先（兼容 postgresql/pg 等写法），
// 否则按 DSN 形态识别，存量 MySQL 部署无需改动配置。
func DriverOf(driver, dsn string) string {
	switch strings.ToLower(strings.TrimSpace(driver)) {
	case DriverMySQL:
		return DriverMySQL
	case "postgres", "postgresql", "pg":
		return DriverPostgres
	}
	return driverFromDSN(dsn)
}

// driverFromDSN 按 DSN 形态识别驱动：
// postgres:// 或 postgresql:// URL、或 key=value 连接串（host= / dbname=）视为 PostgreSQL，
// 其余（user:pass@tcp(host)/db）视为 MySQL。
func driverFromDSN(dsn string) string {
	s := strings.ToLower(strings.TrimSpace(dsn))
	if strings.HasPrefix(s, "postgres://") || strings.HasPrefix(s, "postgresql://") {
		return DriverPostgres
	}
	if strings.Contains(s, "host=") || strings.Contains(s, "dbname=") {
		return DriverPostgres
	}
	return DriverMySQL
}

// IsPostgres 当前连接是否为 PostgreSQL
func IsPostgres(db *gorm.DB) bool {
	return db != nil && db.Dialector != nil && db.Dialector.Name() == "postgres"
}

// LikeOp 返回大小写不敏感的模糊匹配运算符。
// MySQL 默认排序规则（utf8mb4_general_ci / unicode_ci）下 LIKE 本身不区分大小写；
// PostgreSQL 的 LIKE 区分大小写，需改用 ILIKE 以保持两库行为一致。
func LikeOp(db *gorm.DB) string {
	if IsPostgres(db) {
		return "ILIKE"
	}
	return "LIKE"
}

// EqCI 生成大小写不敏感的等值比较 SQL 片段，调用方追加参数：
//
//	a.DB.Where(database.EqCI(a.DB, "username"), name).First(&user)
//
// MySQL 的 ci 排序规则下 `col = ?` 本身不区分大小写，保持原 SQL 不变；
// PostgreSQL 需用 LOWER() 包裹，配合 LOWER(col) 唯一索引（见 pg_init.go）与 MySQL 的唯一约束行为对齐。
// column 必须是代码内的字面量列名，绝不能来自用户输入。
func EqCI(db *gorm.DB, column string) string {
	if IsPostgres(db) {
		return "LOWER(" + column + ") = LOWER(?)"
	}
	return column + " = ?"
}
