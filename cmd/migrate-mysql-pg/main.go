// migrate-mysql-pg 一次性把 MySQL 全表数据迁入 PostgreSQL。
//
// MYSQL_DSN='root:pass@tcp(127.0.0.1:3306)/docshare?parseTime=True&charset=utf8mb4' \
// PG_DSN='postgres://user:pass@127.0.0.1:5432/docshare?sslmode=disable' \
// go run ./cmd/migrate-mysql-pg --dry-run
//
// 步骤：PG 端 AutoMigrate（不种管理员、不跑回填）→ 按模型顺序逐表分批复制 → 重置序列 → 逐表行数对账。
// 目标表非空时拒绝，避免半量数据；--force 先清空目标表。--dry-run 只统计不写入。
package main

import (
	"flag"
	"fmt"
	"log"
	"os"
	"text/tabwriter"

	"doc-share/internal/config"
	"doc-share/internal/database"
)

func main() {
	var (
		mysqlDSN = flag.String("mysql", os.Getenv("MYSQL_DSN"), "MySQL 源 DSN（需 parseTime=True）；默认取环境变量 MYSQL_DSN")
		pgDSN    = flag.String("pg", os.Getenv("PG_DSN"), "PostgreSQL 目标 DSN；默认取环境变量 PG_DSN")
		dryRun   = flag.Bool("dry-run", false, "只统计源/目标行数，不写入")
		force    = flag.Bool("force", false, "先清空目标库全部业务表再复制")
		batch    = flag.Int("batch", 500, "每批复制的行数")
	)
	flag.Parse()
	log.SetFlags(log.LstdFlags)
	if *mysqlDSN == "" || *pgDSN == "" {
		fmt.Fprintln(os.Stderr, "需要同时提供 MySQL 与 PostgreSQL 连接串（-mysql/-pg 或 MYSQL_DSN/PG_DSN）")
		flag.Usage()
		os.Exit(2)
	}

	src, err := database.Open(&config.DatabaseConfig{Driver: database.DriverMySQL, DSN: *mysqlDSN, MaxOpenConn: 4, MaxIdleConn: 2})
	if err != nil {
		log.Fatalf("连接 MySQL 失败: %v", err)
	}
	defer src.DB()
	dst, err := database.Open(&config.DatabaseConfig{Driver: database.DriverPostgres, DSN: *pgDSN, MaxOpenConn: 8, MaxIdleConn: 4})
	if err != nil {
		log.Fatalf("连接 PostgreSQL 失败: %v", err)
	}
	if !database.IsPostgres(dst) {
		log.Fatal("目标库不是 PostgreSQL")
	}
	models := database.Models()

	if *dryRun {
		log.Printf("[migrate] dry-run：仅统计，目标库不做任何写入")
	} else {
		log.Printf("[migrate] 在 PostgreSQL 上建表 / 补列")
		if err := database.Migrate(dst); err != nil {
			log.Fatalf("PG 迁移建表失败: %v", err)
		}
		if *force {
			log.Printf("[migrate] --force：清空目标库全部业务表")
			if err := database.TruncateAll(dst, models); err != nil {
				log.Fatalf("清空目标表失败: %v", err)
			}
		}
	}

	reports, err := database.CopyAll(src, dst, models, *batch, *dryRun)
	printReport(reports)
	if err != nil {
		if *dryRun {
			log.Fatalf("dry-run 统计失败: %v", err)
		}
		// CopyAll 在单个事务内复制，失败即全部回滚，目标库不会残留半量数据
		log.Fatalf("复制失败（目标库已回滚，无残留）: %v", err)
	}
	if *dryRun {
		log.Printf("[migrate] dry-run 完成，未写入任何数据；目标行数为「缺表」的表会在正式迁移时自动建表")
		return
	}
	if err := database.ResetSequences(dst, models); err != nil {
		log.Fatalf("重置序列失败: %v", err)
	}
	log.Printf("[migrate] 全部 %d 张表迁移完成，行数对账一致；请切换 database.driver=postgres 后启动服务", len(reports))
}

func printReport(reports []database.CopyReport) {
	w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "表\t源行数\t目标行数\t本次写入")
	for _, r := range reports {
		target := fmt.Sprintf("%d", r.Target)
		if r.Target < 0 {
			target = "缺表"
		}
		fmt.Fprintf(w, "%s\t%d\t%s\t%d\n", r.Table, r.Source, target, r.Copied)
	}
	w.Flush()
}
