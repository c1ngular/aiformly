// 一次性运维工具：重置内置管理员（is_builtin=1，用户名由 bootstrap.admin 配置决定）
// 的密码。用法: go run ./cmd/reset-admin -db /var/lib/aiformly/aiformly.db -password '新密码'
// 仅本地排障使用，不入库到发布流程。
package main

import (
	"database/sql"
	"flag"
	"fmt"
	"log"
	"os"

	_ "modernc.org/sqlite"

	"github.com/c1ngular/aiformly/internal/auth"
	"github.com/c1ngular/aiformly/internal/config"
)

func main() {
	dbPath := flag.String("db", "/var/lib/aiformly/aiformly.db", "SQLite 库文件路径")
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

	var id int64
	var username string
	if err := handle.QueryRow(
		`SELECT id, username FROM users WHERE is_builtin = 1`).Scan(&id, &username); err != nil {
		if err == sql.ErrNoRows {
			log.Fatalf("未找到内置管理员账号（is_builtin=1）")
		}
		log.Fatalf("查询内置管理员: %v", err)
	}

	if _, err := handle.Exec(
		`UPDATE users SET password_hash = ?, failed_login_attempts = 0, locked_until = NULL
		 WHERE id = ?`, hash, id); err != nil {
		log.Fatalf("更新密码: %v", err)
	}
	fmt.Printf("内置管理员 %s 密码已重置: %s\n", username, pwd)
	os.Exit(0)
}
