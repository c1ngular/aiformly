// Package bootstrap 负责服务端首次启动引导：确保存在内置管理员账号。
package bootstrap

import (
	"database/sql"
	"fmt"

	"gitea.f.lijiang.cn/ushow/dutymgr/internal/auth"
	"gitea.f.lijiang.cn/ushow/dutymgr/internal/config"
)

// builtinAdminUsername 内置管理员的登录名（不可删除/停用/降级）。
const builtinAdminUsername = "admin"

// Run 执行引导逻辑，幂等可重复执行。
// 数据库中不存在任何管理员（role 为 superadmin/admin）时，创建内置超级管理员账号，
// 生成随机初始密码并返回（仅打印一次）。
func Run(handle *sql.DB, cfg *config.Config) (createdAdmin bool, initialPassword string, err error) {
	tx, err := handle.Begin()
	if err != nil {
		return false, "", fmt.Errorf("开启事务: %w", err)
	}
	defer tx.Rollback()

	var adminCount int
	if err = tx.QueryRow(
		`SELECT COUNT(*) FROM users WHERE role IN ('superadmin', 'admin')`).Scan(&adminCount); err != nil {
		return false, "", fmt.Errorf("统计管理员数量: %w", err)
	}

	if adminCount == 0 {
		initialPassword, err = auth.RandomPassword(12)
		if err != nil {
			return false, "", err
		}
		hash, errHash := auth.HashPassword(initialPassword, cfg.Security.PasswordHash)
		if errHash != nil {
			return false, "", errHash
		}
		if _, err = tx.Exec(`
			INSERT INTO users (username, password_hash, display_name, role, is_builtin)
			VALUES (?, ?, '系统管理员', 'superadmin', 1)`,
			builtinAdminUsername, hash); err != nil {
			return false, "", fmt.Errorf("创建内置管理员: %w", err)
		}
		createdAdmin = true
	}

	if err = tx.Commit(); err != nil {
		return false, "", fmt.Errorf("提交引导事务: %w", err)
	}
	return createdAdmin, initialPassword, nil
}
