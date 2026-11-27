package api

import (
	"strings"
	"testing"

	"gitea.f.lijiang.cn/ushow/dutymgr/internal/middleware"
)

// TestValidUsername 用户名规则：字母开头不强制，但仅限字母/数字/_-.，≤64 字符。
func TestValidUsername(t *testing.T) {
	ok := []string{"a", "admin", "user_01", "A-b.c9", "z"}
	for _, s := range ok {
		if !validUsername(s) {
			t.Errorf("%q 应合法", s)
		}
	}
	bad := []string{
		"",                      // 空
		" user",                 // 空格
		"中文",                    // 汉字
		"user!",                 // 非法字符
		"user name",             // 空格
		strings.Repeat("a", 65), // 超长
	}
	for _, s := range bad {
		if validUsername(s) {
			t.Errorf("%q 应不合法", s)
		}
	}
	// 64 字符恰好合法
	if !validUsername(strings.Repeat("a", 64)) {
		t.Error("64 字符应合法")
	}
}

// TestValidRole 角色层级：超管可分配任意角色；管理员仅能分配 normal。
func TestValidRole(t *testing.T) {
	super := &middleware.User{Role: middleware.RoleSuperAdmin}
	admin := &middleware.User{Role: middleware.RoleAdmin}
	normal := &middleware.User{Role: middleware.RoleNormal}

	if !validRole(middleware.RoleSuperAdmin, super) ||
		!validRole(middleware.RoleAdmin, super) ||
		!validRole(middleware.RoleNormal, super) {
		t.Error("超管可分配任意角色")
	}
	if !validRole(middleware.RoleNormal, admin) {
		t.Error("管理员可分配 normal")
	}
	if validRole(middleware.RoleAdmin, admin) || validRole(middleware.RoleSuperAdmin, admin) {
		t.Error("管理员不可分配 admin/superadmin")
	}
	if validRole(middleware.RoleAdmin, normal) || validRole("bogus", super) {
		t.Error("普通用户不可分配任何角色；未知角色一律拒绝")
	}
}
