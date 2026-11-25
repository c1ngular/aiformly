// Package bootstrap 负责服务端首次启动引导：内置权限、系统管理员角色、admin 账号。
package bootstrap

import (
	"database/sql"
	"fmt"

	"gitea.f.lijiang.cn/ushow/dutymgr/internal/auth"
	"gitea.f.lijiang.cn/ushow/dutymgr/internal/config"
)

// builtinPermissions 内置权限清单（模块:动作）。
var builtinPermissions = []struct {
	Code, Name, Module, Description string
}{
	{"user:read", "查看用户", "users", ""},
	{"user:create", "创建用户", "users", ""},
	{"user:update", "编辑用户", "users", ""},
	{"user:delete", "删除用户", "users", ""},

	{"role:read", "查看角色", "roles", ""},
	{"role:create", "创建角色", "roles", ""},
	{"role:update", "编辑角色", "roles", ""},
	{"role:delete", "删除角色", "roles", ""},

	{"permission:read", "查看权限", "permissions", ""},

	{"field:read", "查看字段", "fields", ""},
	{"field:create", "创建字段", "fields", ""},
	{"field:update", "编辑字段", "fields", ""},
	{"field:delete", "删除字段", "fields", ""},

	{"option:read", "查看选项集", "options", ""},
	{"option:create", "创建选项集", "options", ""},
	{"option:update", "编辑选项集", "options", ""},
	{"option:delete", "删除选项集", "options", ""},

	{"registry_type:read", "查看登记类型", "registry", ""},
	{"registry_type:create", "创建登记类型", "registry", ""},
	{"registry_type:update", "编辑登记类型", "registry", ""},
	{"registry_type:delete", "删除登记类型", "registry", ""},

	{"entry:read", "查看登记记录", "entries", ""},
	{"entry:create", "新增登记记录", "entries", ""},
	{"entry:update", "编辑登记记录", "entries", ""},
	{"entry:delete", "删除登记记录", "entries", ""},

	{"upload:create", "上传文件", "uploads", ""},

	{"audit:read", "查看审计日志", "audit", ""},

	{"system:read", "查看系统设置", "system", ""},
	{"system:update", "修改系统设置", "system", ""},
}

const adminRoleCode = "admin"
const adminUsername = "admin"

// Run 执行引导逻辑，幂等可重复执行。
// 返回值 createdAdmin 表示本次是否新建了 admin 账号。
func Run(handle *sql.DB, cfg *config.Config) (createdAdmin bool, initialPassword string, err error) {
	tx, err := handle.Begin()
	if err != nil {
		return false, "", fmt.Errorf("开启事务: %w", err)
	}
	defer tx.Rollback()

	for _, p := range builtinPermissions {
		if _, err = tx.Exec(`
			INSERT INTO permissions (code, name, module, description)
			VALUES (?, ?, ?, ?)
			ON CONFLICT(code) DO NOTHING`,
			p.Code, p.Name, p.Module, p.Description); err != nil {
			return false, "", fmt.Errorf("写入权限 %s: %w", p.Code, err)
		}
	}

	if _, err = tx.Exec(`
		INSERT INTO roles (code, name, description, is_system)
		VALUES (?, '系统管理员', '内置角色，拥有全部权限', 1)
		ON CONFLICT(code) DO NOTHING`,
		adminRoleCode); err != nil {
		return false, "", fmt.Errorf("写入内置角色: %w", err)
	}

	if _, err = tx.Exec(`
		INSERT INTO role_permissions (role_id, permission_id)
		SELECT r.id, p.id
		FROM roles r CROSS JOIN permissions p
		WHERE r.code = ?
		ON CONFLICT(role_id, permission_id) DO NOTHING`,
		adminRoleCode); err != nil {
		return false, "", fmt.Errorf("授权内置角色: %w", err)
	}

	var userCount int
	if err = tx.QueryRow(`SELECT COUNT(*) FROM users`).Scan(&userCount); err != nil {
		return false, "", fmt.Errorf("统计用户数: %w", err)
	}

	if userCount == 0 {
		initialPassword, err = auth.RandomPassword(12)
		if err != nil {
			return false, "", err
		}
		hash, errHash := auth.HashPassword(initialPassword, cfg.Security.PasswordHash)
		if errHash != nil {
			return false, "", errHash
		}
		if _, err = tx.Exec(`
			INSERT INTO users (username, password_hash, display_name)
			VALUES (?, ?, '系统管理员')`,
			adminUsername, hash); err != nil {
			return false, "", fmt.Errorf("创建初始管理员: %w", err)
		}
		if _, err = tx.Exec(`
			INSERT INTO user_roles (user_id, role_id)
			SELECT u.id, r.id FROM users u, roles r
			WHERE u.username = ? AND r.code = ?`,
			adminUsername, adminRoleCode); err != nil {
			return false, "", fmt.Errorf("绑定管理员角色: %w", err)
		}
		createdAdmin = true
	}

	if err = tx.Commit(); err != nil {
		return false, "", fmt.Errorf("提交引导事务: %w", err)
	}
	return createdAdmin, initialPassword, nil
}
