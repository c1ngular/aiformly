// 一次性运维工具：重置 docker 测试卷中 admin 账号的密码。
// 用法: go run ./cmd/reset-admin -db /var/lib/dutymgr/dutymgr.db -password '新密码'
// 仅本地排障使用，不入库到发布流程。
package main

import (
	"database/sql"
	"flag"
	"fmt"
	"log"
	"os"

	_ "modernc.org/sqlite"

	"gitea.f.lijiang.cn/ushow/dutymgr/internal/auth"
	"gitea.f.lijiang.cn/ushow/dutymgr/internal/config"
)

func main() {
	dbPath := flag.String("db", "/var/lib/dutymgr/dutymgr.db", "SQLite 库文件路径")
	password := flag.String("password", "", "新密码（留空则随机生成并打印）")
	flag.Parse()

	pwd := *password
	if pwd == "" {
		var err error
		pwd, err = auth.RandomPassword(18)
		if err != nil {
			log.Fatalf("生成随机密码: %v", err)
		}
	}

	hash, err := auth.HashPassword(pwd, config.PasswordHashConfig{
		Algorithm:   "argon2id",
		MemoryKiB:   65536,
		Iterations:  3,
		Parallelism: 2,
		SaltLength:  16,
		KeyLength:   32,
	})
	if err != nil {
		log.Fatalf("生成密码哈希: %v", err)
	}

	handle, err := sql.Open("sqlite", *dbPath)
	if err != nil {
		log.Fatalf("打开数据库: %v", err)
	}
	defer handle.Close()

	res, err := handle.Exec(
		`UPDATE users SET password_hash = ?, failed_login_attempts = 0, locked_until = NULL
		 WHERE username = 'admin'`, hash)
	if err != nil {
		log.Fatalf("更新密码: %v", err)
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		log.Fatalf("未找到 admin 账号")
	}
	fmt.Printf("admin 密码已重置: %s\n", pwd)
	os.Exit(0)
}
