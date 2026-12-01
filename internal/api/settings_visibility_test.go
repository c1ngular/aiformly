package api

import (
	"database/sql"
	"testing"

	"github.com/c1ngular/aiformly/internal/middleware"
	"github.com/c1ngular/aiformly/internal/permissions"
	"github.com/c1ngular/aiformly/internal/settings"

	_ "modernc.org/sqlite"
)

// newVisibilityTestDB 建内存库并预置 settings 与权限矩阵表（结构同 migrations）。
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
	if _, err := handle.Exec(`CREATE TABLE role_module_permissions (
		role   TEXT NOT NULL CHECK (role IN ('admin', 'normal')),
		module TEXT NOT NULL,
		action TEXT NOT NULL,
		value  TEXT NOT NULL CHECK (value IN ('allow', 'deny', 'own', 'all')),
		PRIMARY KEY (role, module, action)
	)`); err != nil {
		t.Fatalf("建权限矩阵表: %v", err)
	}
	return handle
}

// TestEntryViewScope 查看作用域判定矩阵（权限矩阵 + 类型覆盖 + 运行时设置）：
// systemadmin 地板全量；admin 全量；普通用户回落 entries_visibility 设置，
// 类型级 view 覆盖（own/all/deny）优先于设置与矩阵。
func TestEntryViewScope(t *testing.T) {
	handle := newVisibilityTestDB(t)
	pm, err := permissions.NewManager(handle)
	if err != nil {
		t.Fatalf("加载权限矩阵: %v", err)
	}

	sys := middleware.RoleSystemAdmin
	admin := middleware.RoleAdmin
	normal := middleware.RoleNormal

	// 缺省（无设置行= all，矩阵种子无覆盖）：管理员/系统管理员全量，
	// 普通用户按设置（all）
	if got := pm.EntryScope(normal, nil, "view", settings.EntriesVisibility(handle)); got != permissions.ValueAll {
		t.Errorf("缺省 all 模式下普通用户应可见全部，got %s", got)
	}
	if got := pm.EntryScope(admin, nil, "view", settings.EntriesVisibility(handle)); got != permissions.ValueAll {
		t.Errorf("管理员应始终可见全部，got %s", got)
	}
	if got := pm.EntryScope(sys, nil, "view", ""); got != permissions.ValueAll {
		t.Errorf("systemadmin 地板应可见全部，got %s", got)
	}

	// own 设置：普通用户受限，管理员/系统管理员不受限
	if err := settings.Set(handle, settings.KeyEntriesVisibility, settings.VisibilityOwn); err != nil {
		t.Fatalf("Set: %v", err)
	}
	own := settings.EntriesVisibility(handle)
	if got := pm.EntryScope(normal, nil, "view", own); got != permissions.ValueOwn {
		t.Errorf("own 设置下普通用户应仅限本人，got %s", got)
	}
	if got := pm.EntryScope(admin, nil, "view", own); got != permissions.ValueAll {
		t.Errorf("own 设置下管理员仍应可见全部，got %s", got)
	}

	// 类型级覆盖优先于设置
	tp := permissions.TypePerms{normal: {"view": permissions.ValueAll}}
	if got := pm.EntryScope(normal, tp, "view", own); got != permissions.ValueAll {
		t.Errorf("类型级 view=all 覆盖应使普通用户可见全部，got %s", got)
	}
	tpDeny := permissions.TypePerms{admin: {"view": permissions.ValueDeny}}
	if got := pm.EntryScope(admin, tpDeny, "view", own); got != permissions.ValueDeny {
		t.Errorf("类型级 view=deny 覆盖应拒绝管理员，got %s", got)
	}
}

// TestEntryViewScopeMatrixDeny 矩阵 entries.view=deny 时普通用户被拒绝
// （设置与类型覆盖不再放大权限之外的动作开关）。
func TestEntryViewScopeMatrixDeny(t *testing.T) {
	handle := newVisibilityTestDB(t)
	if _, err := handle.Exec(
		`INSERT INTO role_module_permissions (role, module, action, value)
		 VALUES ('normal', 'entries', 'view', 'deny')`); err != nil {
		t.Fatalf("写入矩阵: %v", err)
	}
	pm, err := permissions.NewManager(handle)
	if err != nil {
		t.Fatalf("加载权限矩阵: %v", err)
	}
	if got := pm.EntryScope(middleware.RoleNormal, nil, "view", "all"); got != permissions.ValueDeny {
		t.Errorf("矩阵 view=deny 应拒绝普通用户，got %s", got)
	}
	// 类型级覆盖可以比矩阵更宽（覆盖优先）：view=own 放开为本人范围
	tp := permissions.TypePerms{middleware.RoleNormal: {"view": permissions.ValueOwn}}
	if got := pm.EntryScope(middleware.RoleNormal, tp, "view", "all"); got != permissions.ValueOwn {
		t.Errorf("类型级 view=own 覆盖应优先于矩阵 deny，got %s", got)
	}
}
