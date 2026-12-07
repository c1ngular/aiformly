package api

import (
	"database/sql"
	"testing"

	"github.com/c1ngular/aiformly/internal/middleware"
	"github.com/c1ngular/aiformly/internal/permissions"

	_ "modernc.org/sqlite"
)

// newVisibilityTestDB 建内存库并预置角色表与权限矩阵表（结构同 migrations 0026/0017）。
func newVisibilityTestDB(t *testing.T) *sql.DB {
	t.Helper()
	handle, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("打开内存库: %v", err)
	}
	t.Cleanup(func() { handle.Close() })
	if _, err := handle.Exec(`CREATE TABLE roles (
		key        TEXT PRIMARY KEY,
		name       TEXT    NOT NULL,
		builtin    INTEGER NOT NULL DEFAULT 0,
		sort_order INTEGER NOT NULL DEFAULT 0,
		created_at TEXT    NOT NULL DEFAULT (datetime('now'))
	)`); err != nil {
		t.Fatalf("建角色表: %v", err)
	}
	if _, err := handle.Exec(`INSERT INTO roles (key, name, builtin, sort_order) VALUES
		('systemadmin', '系统管理员', 1, 0),
		('admin',       '运营管理员', 1, 1),
		('normal',      '普通用户',   1, 2)`); err != nil {
		t.Fatalf("种子角色: %v", err)
	}
	if _, err := handle.Exec(`CREATE TABLE role_module_permissions (
		role   TEXT NOT NULL,
		module TEXT NOT NULL,
		action TEXT NOT NULL,
		value  TEXT NOT NULL CHECK (value IN ('allow', 'deny', 'own', 'all')),
		PRIMARY KEY (role, module, action)
	)`); err != nil {
		t.Fatalf("建权限矩阵表: %v", err)
	}
	return handle
}

// TestEntryViewScope 查看作用域判定矩阵（0019 起 view 与 update/delete 同域，
// 模块矩阵取值即作用域，entries_visibility 设置已废弃）：
// systemadmin 地板全量；admin/normal 取矩阵值（种子 all=全部可见）。
func TestEntryViewScope(t *testing.T) {
	handle := newVisibilityTestDB(t)
	pm, err := permissions.NewManager(handle)
	if err != nil {
		t.Fatalf("加载权限矩阵: %v", err)
	}

	sys := middleware.RoleSystemAdmin
	admin := middleware.RoleAdmin
	normal := middleware.RoleNormal

	// 种子（无覆盖、无设置行）：三类角色全部可见（历史缺省 all）
	if got := pm.EntryScope(normal, nil, "view"); got != permissions.ValueAll {
		t.Errorf("种子 view 应为 all，got %s", got)
	}
	if got := pm.EntryScope(admin, nil, "view"); got != permissions.ValueAll {
		t.Errorf("admin 种子 view 应为 all，got %s", got)
	}
	if got := pm.EntryScope(sys, nil, "view"); got != permissions.ValueAll {
		t.Errorf("systemadmin 地板应可见全部，got %s", got)
	}
	// update/delete 种子作用域（admin=all / normal=own）
	if got := pm.EntryScope(normal, nil, "update"); got != permissions.ValueOwn {
		t.Errorf("normal update 应为 own，got %s", got)
	}
	if got := pm.EntryScope(admin, nil, "update"); got != permissions.ValueAll {
		t.Errorf("admin update 应为 all，got %s", got)
	}
}

// TestEntryViewScopeMatrix 模块矩阵 view=own / deny 与类型级覆盖优先级。
func TestEntryViewScopeMatrix(t *testing.T) {
	handle := newVisibilityTestDB(t)
	if _, err := handle.Exec(
		`INSERT INTO role_module_permissions (role, module, action, value)
		 VALUES ('normal', 'entries', 'view', 'own')`); err != nil {
		t.Fatalf("写入矩阵: %v", err)
	}
	pm, err := permissions.NewManager(handle)
	if err != nil {
		t.Fatalf("加载权限矩阵: %v", err)
	}
	normal := middleware.RoleNormal
	if got := pm.EntryScope(normal, nil, "view"); got != permissions.ValueOwn {
		t.Errorf("矩阵 view=own 应生效，got %s", got)
	}
	if got := pm.EntryScope(normal, nil, "update"); got != permissions.ValueOwn {
		t.Errorf("own 应不影响其他动作取值（update 种子 own）——got %s", got)
	}

	// 类型级覆盖优先于模块矩阵
	tp := permissions.TypePerms{normal: {"view": permissions.ValueAll}}
	if got := pm.EntryScope(normal, tp, "view"); got != permissions.ValueAll {
		t.Errorf("类型级 view=all 覆盖应优先于矩阵 own，got %s", got)
	}
	// 类型级 deny 收窄（对管理员亦生效——覆盖双向）
	tpDeny := permissions.TypePerms{"admin": {"view": permissions.ValueDeny}}
	if got := pm.EntryScope(middleware.RoleAdmin, tpDeny, "view"); got != permissions.ValueDeny {
		t.Errorf("类型级 view=deny 覆盖应拒绝管理员，got %s", got)
	}
	// systemadmin 地板不受类型覆盖影响
	if got := pm.EntryScope(middleware.RoleSystemAdmin, tpDeny, "view"); got != permissions.ValueAll {
		t.Errorf("systemadmin 地板应始终全量，got %s", got)
	}
}
