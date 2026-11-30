// Package bootstrap 负责服务端首次启动引导：确保存在内置管理员账号。
package bootstrap

import (
	"database/sql"
	"fmt"
	"os"
	"strings"

	"github.com/c1ngular/aiformly/internal/auth"
	"github.com/c1ngular/aiformly/internal/config"
)

// passwordFileMaxBytes 密码文件大小上限：密码远小于此值，超限视为配错文件。
const passwordFileMaxBytes = 4096

// resolveInitialPassword 解析内置管理员初始密码，优先级：
// password_file > password > 随机生成。密码文件在引导时读取（与备份加密密钥
// 的用时读取模式一致）；文件缺失/为空/超限即报错，绝不静默回退其他来源。
// random 标记密码为随机生成（由调用方决定是否回显）。
func resolveInitialPassword(cfg *config.Config) (password string, random bool, err error) {
	a := cfg.Bootstrap.Admin
	if a.PasswordFile != "" {
		data, err := os.ReadFile(a.PasswordFile)
		if err != nil {
			return "", false, fmt.Errorf("读取 bootstrap.admin.password_file %s: %w", a.PasswordFile, err)
		}
		if len(data) > passwordFileMaxBytes {
			return "", false, fmt.Errorf("bootstrap.admin.password_file %s 超过 %d 字节，疑似配错文件",
				a.PasswordFile, passwordFileMaxBytes)
		}
		pwd := strings.TrimSpace(string(data))
		if pwd == "" {
			return "", false, fmt.Errorf("bootstrap.admin.password_file %s 内容为空", a.PasswordFile)
		}
		return pwd, false, nil
	}
	if a.Password != "" {
		return a.Password, false, nil
	}
	pwd, err := auth.RandomPassword(12)
	if err != nil {
		return "", false, fmt.Errorf("生成随机初始密码: %w", err)
	}
	return pwd, true, nil
}

// Run 执行引导逻辑，幂等可重复执行。
// 数据库中不存在任何管理员（role 为 systemadmin/admin）时，按 bootstrap.admin
// 配置创建内置系统管理员账号（角色固定 systemadmin，is_builtin=1）；
// initialPassword 仅在密码为随机生成时非空（来自配置/文件时返回空串，不回显）。
func Run(handle *sql.DB, cfg *config.Config) (createdAdmin bool, initialPassword string, err error) {
	tx, err := handle.Begin()
	if err != nil {
		return false, "", fmt.Errorf("开启事务: %w", err)
	}
	defer tx.Rollback()

	var adminCount int
	if err = tx.QueryRow(
		`SELECT COUNT(*) FROM users WHERE role IN ('systemadmin', 'admin')`).Scan(&adminCount); err != nil {
		return false, "", fmt.Errorf("统计管理员数量: %w", err)
	}

	if adminCount == 0 {
		// 密码在确认需要创建后才解析：已有管理员时整段忽略，不读密码文件/字段
		password, random, err := resolveInitialPassword(cfg)
		if err != nil {
			return false, "", err
		}
		if random {
			initialPassword = password
		}
		hash, errHash := auth.HashPassword(password, cfg.Security.PasswordHash)
		if errHash != nil {
			return false, "", errHash
		}
		a := cfg.Bootstrap.Admin
		if _, err = tx.Exec(`
			INSERT INTO users (username, password_hash, display_name, email, phone, role, is_builtin)
			VALUES (?, ?, ?, ?, ?, 'systemadmin', 1)`,
			a.Username, hash, a.DisplayName, a.Email, a.Phone); err != nil {
			return false, "", fmt.Errorf("创建内置管理员: %w", err)
		}
		createdAdmin = true
	}

	if err = tx.Commit(); err != nil {
		return false, "", fmt.Errorf("提交引导事务: %w", err)
	}
	return createdAdmin, initialPassword, nil
}
