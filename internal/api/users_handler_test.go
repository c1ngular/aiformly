package api

import (
	"database/sql"
	"strings"
	"testing"

	"github.com/c1ngular/aiformly/internal/db"
	"github.com/c1ngular/aiformly/internal/middleware"
	"github.com/c1ngular/aiformly/migrations"

	_ "modernc.org/sqlite"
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

// TestValidRole 角色层级：系统管理员可分配任意角色；运营管理员仅能分配 normal。
func TestValidRole(t *testing.T) {
	sys := &middleware.User{Role: middleware.RoleSystemAdmin}
	admin := &middleware.User{Role: middleware.RoleAdmin}
	normal := &middleware.User{Role: middleware.RoleNormal}

	if !validRole(middleware.RoleSystemAdmin, sys) ||
		!validRole(middleware.RoleAdmin, sys) ||
		!validRole(middleware.RoleNormal, sys) {
		t.Error("系统管理员可分配任意角色")
	}
	if !validRole(middleware.RoleNormal, admin) {
		t.Error("运营管理员可分配 normal")
	}
	if validRole(middleware.RoleAdmin, admin) || validRole(middleware.RoleSystemAdmin, admin) {
		t.Error("运营管理员不可分配 admin/systemadmin")
	}
	if validRole(middleware.RoleAdmin, normal) || validRole("bogus", sys) {
		t.Error("普通用户不可分配任何角色；未知角色一律拒绝")
	}
}

// TestUniqueConflictMessage UNIQUE 冲突细分文案：按冲突列给出对应提示；
// 编辑时排除自身；email 大小写不敏感匹配。
func TestUniqueConflictMessage(t *testing.T) {
	handle, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer handle.Close()
	if err := db.Migrate(handle, migrations.FS); err != nil {
		t.Fatal(err)
	}
	seed := func(username, email, phone string) {
		if _, err := handle.Exec(
			`INSERT INTO users (username, password_hash, display_name, email, phone)
			 VALUES (?, 'x', '用户', ?, ?)`, username, email, phone); err != nil {
			t.Fatal(err)
		}
	}
	seed("alice", "alice@x.com", "13800000001")
	seed("bob", "", "13800000002")

	h := NewUsers(nil, handle)
	cases := []struct {
		name      string
		username  string
		email     string
		phone     string
		excludeID int64
		want      string
	}{
		{"用户名冲突", "alice", "new@x.com", "", 0, "用户名已存在"},
		{"邮箱冲突精确匹配", "carol", "alice@x.com", "", 0, "该邮箱已被其他用户使用"},
		{"邮箱冲突大小写不敏感", "carol", "ALICE@X.COM", "", 0, "该邮箱已被其他用户使用"},
		{"手机号冲突", "carol", "", "13800000001", 0, "该手机号已被其他用户使用"},
		{"编辑时排除自身", "alice", "", "13800000001", 1, "用户信息与现有数据冲突"},
		{"无冲突兜底", "carol", "", "", 0, "用户信息与现有数据冲突"},
	}
	for _, c := range cases {
		if got := h.uniqueConflictMessage(c.username, c.email, c.phone, c.excludeID); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}
