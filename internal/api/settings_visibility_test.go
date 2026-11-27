package api

import (
	"database/sql"
	"testing"

	"gitea.f.lijiang.cn/ushow/dutymgr/internal/middleware"
	"gitea.f.lijiang.cn/ushow/dutymgr/internal/settings"

	_ "modernc.org/sqlite"
)

// newVisibilityTestDB 建内存库并预置 settings 表（结构同 migrations/0009）。
func newVisibilityTestDB(t *testing.T) *sql.DB {
	t.Helper()
	handle, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("打开内存库: %v", err)
	}
	t.Cleanup(func() { handle.Close() })
	if _, err := handle.Exec(`CREATE TABLE settings (
		key        TEXT PRIMARY KEY,
		value      TEXT NOT NULL,
		updated_at TEXT NOT NULL DEFAULT (datetime('now'))
	)`); err != nil {
		t.Fatalf("建表: %v", err)
	}
	return handle
}

// TestCanViewAllEntries 可见性开关判定矩阵：
// 管理员始终可见全部；普通用户由 entries_visibility 决定（缺省 all）。
func TestCanViewAllEntries(t *testing.T) {
	handle := newVisibilityTestDB(t)

	super := &middleware.User{Role: middleware.RoleSuperAdmin}
	admin := &middleware.User{Role: middleware.RoleAdmin}
	normal := &middleware.User{Role: middleware.RoleNormal}

	// 缺省（无设置行）：所有人可见全部
	if !canViewAllEntries(handle, normal) {
		t.Error("缺省 all 模式下普通用户应可见全部")
	}
	if !canViewAllEntries(handle, admin) || !canViewAllEntries(handle, super) {
		t.Error("管理员应始终可见全部")
	}

	// own 模式：普通用户受限，管理员不受限
	if err := settings.Set(handle, settings.KeyEntriesVisibility, settings.VisibilityOwn); err != nil {
		t.Fatalf("Set: %v", err)
	}
	if canViewAllEntries(handle, normal) {
		t.Error("own 模式下普通用户不应可见全部")
	}
	if !canViewAllEntries(handle, admin) || !canViewAllEntries(handle, super) {
		t.Error("own 模式下管理员仍应可见全部")
	}

	// 切回 all：普通用户恢复可见
	if err := settings.Set(handle, settings.KeyEntriesVisibility, settings.VisibilityAll); err != nil {
		t.Fatalf("Set: %v", err)
	}
	if !canViewAllEntries(handle, normal) {
		t.Error("切回 all 后普通用户应可见全部")
	}
}
