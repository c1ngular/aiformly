package permissions

import (
	"database/sql"
	"testing"

	"github.com/c1ngular/aiformly/internal/settings"

	_ "modernc.org/sqlite"
)

func newTestDB(t *testing.T) *sql.DB {
	t.Helper()
	handle, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("打开内存库: %v", err)
	}
	t.Cleanup(func() { handle.Close() })
	if _, err := handle.Exec(`CREATE TABLE role_module_permissions (
		role   TEXT NOT NULL CHECK (role IN ('admin', 'normal')),
		module TEXT NOT NULL,
		action TEXT NOT NULL,
		value  TEXT NOT NULL CHECK (value IN ('allow', 'deny', 'own', 'all')),
		PRIMARY KEY (role, module, action)
	)`); err != nil {
		t.Fatalf("建表: %v", err)
	}
	if _, err := handle.Exec(`CREATE TABLE registry_types (
		id      INTEGER PRIMARY KEY AUTOINCREMENT,
		code    TEXT NOT NULL,
		enabled INTEGER NOT NULL DEFAULT 1,
		config  TEXT NOT NULL DEFAULT '{}'
	)`); err != nil {
		t.Fatalf("建类型表: %v", err)
	}
	if _, err := handle.Exec(`CREATE TABLE settings (
		key        TEXT PRIMARY KEY,
		value      TEXT NOT NULL,
		updated_at TEXT NOT NULL DEFAULT (datetime('now'))
	)`); err != nil {
		t.Fatalf("建设置表: %v", err)
	}
	return handle
}

// TestSeedDefaultsMatchLegacy 种子必须与历史硬编码行为完全一致（升级零变化）：
// admin 行 = 原 adminOnly/systemAdminOnly 路由语义；user 行 = 填报本人范围。
func TestSeedDefaultsMatchLegacy(t *testing.T) {
	admin := DefaultValue(RoleAdmin, ModuleEntries, "update")
	if admin != ValueAll {
		t.Errorf("admin entries.update = %s, want all（历史：管理员可编辑任意记录）", admin)
	}
	if v := DefaultValue(RoleNormal, ModuleEntries, "update"); v != ValueOwn {
		t.Errorf("user entries.update = %s, want own（历史：仅本人）", v)
	}
	if v := DefaultValue(RoleAdmin, ModuleSystem, "admin"); v != ValueDeny {
		t.Errorf("admin system.admin = %s, want deny（历史：systemAdminOnly）", v)
	}
	if v := DefaultValue(RoleAdmin, ModuleFields, "admin"); v != ValueAllow {
		t.Errorf("admin field_admin.admin = %s, want allow（历史：adminOnly）", v)
	}
	if v := DefaultValue(RoleAdmin, ModuleOptions, "admin"); v != ValueAllow {
		t.Errorf("admin option_admin.admin = %s, want allow（0018 拆分种子与 field_admin 同值）", v)
	}
	if v := DefaultValue(RoleNormal, ModuleOptions, "admin"); v != ValueDeny {
		t.Errorf("user option_admin.admin = %s, want deny", v)
	}
	if v := DefaultValue(RoleNormal, ModuleUsers, "view"); v != ValueDeny {
		t.Errorf("user users.view = %s, want deny（历史：adminOnly）", v)
	}
	// 未知格子一律 deny（deny-by-default）
	if v := DefaultValue(RoleAdmin, "future_module", "admin"); v != ValueDeny {
		t.Errorf("未知格子应 deny-by-default，got %s", v)
	}
}

// TestManagerRoundTrip 保存→重载→查表闭环，以及非法输入拒绝。
func TestManagerRoundTrip(t *testing.T) {
	handle := newTestDB(t)
	pm, err := NewManager(handle)
	if err != nil {
		t.Fatalf("加载: %v", err)
	}

	// 种子行为（空表 = 全缺省）
	if got := pm.Access(RoleAdmin, ModuleUsers, "view"); got != ValueAllow {
		t.Errorf("缺省 admin users.view = %s, want allow", got)
	}

	// 收走 admin 的用户管理权并放开类型管理
	cells := map[string]string{
		ModuleUsers + ".view":      ValueDeny,
		ModuleUsers + ".admin":     ValueDeny,
		ModuleTypeAdmin + ".admin": ValueAllow,
	}
	reload, err := pm.SaveRole(RoleAdmin, cells)
	if err != nil {
		t.Fatalf("SaveRole: %v", err)
	}
	if err := reload(); err != nil {
		t.Fatalf("Reload: %v", err)
	}
	if got := pm.Access(RoleAdmin, ModuleUsers, "view"); got != ValueDeny {
		t.Errorf("保存后 admin users.view = %s, want deny", got)
	}
	if got := pm.Access(RoleAdmin, ModuleTypeAdmin, "admin"); got != ValueAllow {
		t.Errorf("保存后 admin type_admin.admin = %s, want allow", got)
	}
	// 未提供的格子被清除 → 回退种子缺省
	if got := pm.Access(RoleAdmin, ModuleFields, "admin"); got != ValueAllow {
		t.Errorf("未提供格子应回退种子缺省，got %s", got)
	}

	// 非法角色拒绝
	if _, err := pm.SaveRole(RoleSystemAdmin, map[string]string{}); err == nil {
		t.Error("systemadmin 行不可写入（地板），应报错")
	}
	// 非法格子拒绝
	if _, err := pm.SaveRole(RoleAdmin, map[string]string{"badkey": ValueAllow}); err == nil {
		t.Error("非法格子键应报错")
	}
	if _, err := pm.SaveRole(RoleAdmin, map[string]string{
		ModuleUsers + ".view": "sometimes"}); err == nil {
		t.Error("非法取值应报错")
	}
}

// TestFloor systemadmin 地板：矩阵无法影响，作用域型动作返回 all。
func TestFloor(t *testing.T) {
	handle := newTestDB(t)
	pm, err := NewManager(handle)
	if err != nil {
		t.Fatalf("加载: %v", err)
	}
	if got := pm.Access(RoleSystemAdmin, ModuleEntries, "update"); got != ValueAll {
		t.Errorf("systemadmin entries.update = %s, want all", got)
	}
	if got := pm.Access(RoleSystemAdmin, ModuleSystem, "admin"); got != ValueAllow {
		t.Errorf("systemadmin system.admin = %s, want allow", got)
	}
	if got := pm.Access(RoleSystemAdmin, ModuleUsers, "view"); got != ValueAllow {
		t.Errorf("systemadmin users.view = %s, want allow（开关型地板为 allow）", got)
	}
}

// TestTypePerms 类型级配置解析 / 校验 / 合并。
func TestTypePerms(t *testing.T) {
	tp := ParseTypeConfig(`{"permissions":{"normal":{"view":"own","export":"deny"},"boss":{"view":"all"}}}`)
	if tp == nil || tp[RoleNormal]["view"] != ValueOwn || tp[RoleNormal]["export"] != ValueDeny {
		t.Fatalf("解析结果不符: %#v", tp)
	}
	if _, ok := tp["boss"]; ok {
		t.Error("未知角色应被清洗掉")
	}
	if tp2 := ParseTypeConfig(`{"other":1}`); tp2 != nil {
		t.Errorf("无 permissions 键应返回 nil, got %#v", tp2)
	}
	if tp3 := ParseTypeConfig(`not json`); tp3 != nil {
		t.Errorf("非法 JSON 应返回 nil, got %#v", tp3)
	}

	if err := ValidateTypePerms(map[string]map[string]string{
		RoleNormal: {"view": ValueOwn, "create": ValueDeny},
	}); err != nil {
		t.Errorf("合法配置不应报错: %v", err)
	}
	if err := ValidateTypePerms(map[string]map[string]string{
		RoleNormal: {"admin": ValueAllow},
	}); err == nil {
		t.Error("类型级不支持 admin 动作，应报错")
	}
	if err := ValidateTypePerms(map[string]map[string]string{
		RoleNormal: {"view": "sometimes"},
	}); err == nil {
		t.Error("非法取值应报错")
	}

	// MergeTypeConfig 保留其余配置键，permissions 可整替/清除
	merged, err := MergeTypeConfig(`{"keep":"x","permissions":{"user":{"view":"all"}}}`,
		map[string]map[string]string{RoleNormal: {"view": ValueOwn}})
	if err != nil {
		t.Fatalf("合并: %v", err)
	}
	want := `{"keep":"x","permissions":{"normal":{"view":"own"}}}`
	if merged != want {
		t.Errorf("合并结果 = %s, want %s", merged, want)
	}
	cleared, err := MergeTypeConfig(merged, nil)
	if err != nil {
		t.Fatalf("清除: %v", err)
	}
	if cleared != `{"keep":"x"}` {
		t.Errorf("清除结果 = %s, want {\"keep\":\"x\"}", cleared)
	}
}

// TestSnapshot 快照合并：模块级 + 类型级覆盖，且 entries 为对象、其余为字符串。
func TestSnapshot(t *testing.T) {
	handle := newTestDB(t)
	if _, err := handle.Exec(`INSERT INTO registry_types (code, enabled, config)
		VALUES ('t1', 1, '{"permissions":{"normal":{"view":"own","export":"deny"}}}')`); err != nil {
		t.Fatalf("建类型: %v", err)
	}
	if _, err := handle.Exec(`INSERT INTO registry_types (code, enabled, config)
		VALUES ('t2', 1, '{}')`); err != nil {
		t.Fatalf("建类型: %v", err)
	}
	pm, err := NewManager(handle)
	if err != nil {
		t.Fatalf("加载: %v", err)
	}
	s, err := pm.Snapshot(handle, RoleNormal)
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	entries, ok := s.Modules[ModuleEntries].(map[string]string)
	if !ok || entries["update"] != ValueOwn {
		t.Errorf("entries 快照不符: %#v", s.Modules[ModuleEntries])
	}
	if s.Modules[ModuleSystem] != ValueDeny {
		t.Errorf("system 快照 = %v, want deny", s.Modules[ModuleSystem])
	}
	// view 输出解析后的作用域：缺省设置（all）→ all
	if entries["view"] != ValueAll {
		t.Errorf("缺省设置下 view 作用域 = %s, want all", entries["view"])
	}
	// own 设置下：模块级 view 作用域回落为 own
	if err := settings.Set(handle, settings.KeyEntriesVisibility, settings.VisibilityOwn); err != nil {
		t.Fatalf("Set: %v", err)
	}
	s2, err := pm.Snapshot(handle, RoleNormal)
	if err != nil {
		t.Fatalf("Snapshot(own): %v", err)
	}
	entries2 := s2.Modules[ModuleEntries].(map[string]string)
	if entries2["view"] != ValueOwn {
		t.Errorf("own 设置下 view 作用域 = %s, want own", entries2["view"])
	}
	// admin 不受设置影响
	s3, err := pm.Snapshot(handle, RoleAdmin)
	if err != nil {
		t.Fatalf("Snapshot(admin): %v", err)
	}
	if got := s3.Modules[ModuleEntries].(map[string]string)["view"]; got != ValueAll {
		t.Errorf("admin view 作用域 = %s, want all（设置不影响管理员）", got)
	} // t1 的类型覆盖已合并（view own 覆盖模块 allow），t2 无覆盖不出现
	if got := s.Types["1"]["export"]; got != ValueDeny {
		t.Errorf("t1 export = %s, want deny", got)
	}
	if got := s.Types["1"]["view"]; got != ValueOwn {
		t.Errorf("t1 view = %s, want own", got)
	}
	if _, ok := s.Types["2"]; ok {
		t.Error("无覆盖的类型不应出现在快照中")
	}
}
