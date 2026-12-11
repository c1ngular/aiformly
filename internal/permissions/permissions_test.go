package permissions

import (
	"database/sql"
	"testing"

	_ "modernc.org/sqlite"
)

func newTestDB(t *testing.T) *sql.DB {
	t.Helper()
	handle, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("打开内存库: %v", err)
	}
	t.Cleanup(func() { handle.Close() })
	// role 不再带写死 CHECK（0026 改为引用 roles.key），否则自定义角色无法入库。
	if _, err := handle.Exec(`CREATE TABLE role_module_permissions (
		role   TEXT NOT NULL,
		module TEXT NOT NULL,
		action TEXT NOT NULL,
		value  TEXT NOT NULL CHECK (value IN ('allow', 'deny', 'own', 'all')),
		PRIMARY KEY (role, module, action)
	)`); err != nil {
		t.Fatalf("建表: %v", err)
	}
	if _, err := handle.Exec(`CREATE TABLE registry_types (
		id       INTEGER PRIMARY KEY AUTOINCREMENT,
		code     TEXT NOT NULL,
		enabled  INTEGER NOT NULL DEFAULT 1,
		archived INTEGER NOT NULL DEFAULT 0,
		config   TEXT NOT NULL DEFAULT '{}'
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

// TestControlledModules 管辖范围：admin 只能看到自身非 deny 的模块
// （不能授权自己没有的权限）；systemadmin 全量。
func TestControlledModules(t *testing.T) {
	handle := newTestDB(t)
	pm, err := NewManager(handle)
	if err != nil {
		t.Fatalf("加载: %v", err)
	}
	got := map[string]bool{}
	for _, mod := range pm.ControlledModules(RoleAdmin) {
		got[mod] = true
	}
	for _, want := range []string{ModuleEntries, ModuleFields, ModuleOptions, ModuleUsers, "license", "perm_admin"} {
		if !got[want] {
			t.Errorf("admin 应管辖 %s（自身 allow/all），未包含", want)
		}
	}
	for _, denied := range []string{ModuleTypeAdmin, ModuleSystem, "backups"} {
		if got[denied] {
			t.Errorf("admin 不应管辖 %s（自身 deny）", denied)
		}
	}
	// systemadmin 地板全量
	all := pm.ControlledModules(RoleSystemAdmin)
	if len(all) != len(Catalog) {
		t.Errorf("systemadmin 管辖 %d 个模块, want %d", len(all), len(Catalog))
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
	// 角色键不做白名单过滤：自定义角色与内置角色一视同仁，是否已定义由
	// Manager 侧查 roles 表校验（未知角色在 EntryScope 里永远不会被查到）。
	if tp["boss"]["view"] != ValueAll {
		t.Errorf("自定义角色的类型级覆盖应被保留, got %#v", tp["boss"])
	}
	if tp2 := ParseTypeConfig(`{"other":1}`); tp2 != nil {
		t.Errorf("无 permissions 键应返回 nil, got %#v", tp2)
	}
	if tp3 := ParseTypeConfig(`not json`); tp3 != nil {
		t.Errorf("非法 JSON 应返回 nil, got %#v", tp3)
	}

	// 角色存在性由调用方注入；此处用「内置三角色 + 自定义角色 reviewer 都存在」。
	roleExists := func(k string) bool {
		return k == RoleSystemAdmin || k == RoleAdmin || k == RoleNormal || k == "reviewer"
	}
	// 授权校验由调用方注入；nil = 不校验（systemadmin 地板）。
	// 镜像 registry_handler.coversFor：作用域型动作取 own，开关型取 allow。
	// 故调用者（view=own）提交 view=all 必须被拒——类型覆盖优先于模块矩阵，
	// 不校验即等于允许 type_admin 持有者自我提权。
	coversOwn := func(action, value string) bool {
		actor := ValueAllow
		if IsScopeAction(ModuleEntries, action) {
			actor = ValueOwn
		}
		return Covers(actor, value)
	}

	if err := ValidateTypePerms(map[string]map[string]string{
		RoleNormal: {"view": ValueOwn, "create": ValueDeny},
	}, roleExists, coversOwn); err != nil {
		t.Errorf("合法配置不应报错: %v", err)
	}
	// 自定义角色与内置角色一视同仁（原先只接受 admin/normal）
	if err := ValidateTypePerms(map[string]map[string]string{
		"reviewer": {"view": ValueOwn, "update": ValueDeny},
	}, roleExists, coversOwn); err != nil {
		t.Errorf("自定义角色的类型级覆盖不应报错: %v", err)
	}
	// 类型覆盖优先于模块矩阵：不校验授权等于允许 type_admin 持有者自我提权
	if err := ValidateTypePerms(map[string]map[string]string{
		RoleNormal: {"view": ValueAll},
	}, roleExists, coversOwn); err == nil {
		t.Error("提交值超出调用者自身权限应报错（否则可把 own 放宽到 all）")
	}
	if err := ValidateTypePerms(map[string]map[string]string{
		"ghost": {"view": ValueOwn},
	}, roleExists, coversOwn); err == nil {
		t.Error("引用未定义角色应报错")
	}
	if err := ValidateTypePerms(map[string]map[string]string{
		RoleNormal: {"admin": ValueAllow},
	}, roleExists, coversOwn); err == nil {
		t.Error("类型级不支持 admin 动作，应报错")
	}
	if err := ValidateTypePerms(map[string]map[string]string{
		RoleNormal: {"view": "sometimes"},
	}, roleExists, coversOwn); err == nil {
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
	// view 取值即作用域：种子 all；t1 类型覆盖 view=own 合并生效
	if entries["view"] != ValueAll {
		t.Errorf("种子 view 作用域 = %s, want all", entries["view"])
	}
	if got := s.Types["1"]["view"]; got != ValueOwn {
		t.Errorf("t1 view = %s, want own（类型覆盖优先）", got)
	}
	if got := s.Types["1"]["export"]; got != ValueDeny {
		t.Errorf("t1 export = %s, want deny", got)
	}
	if _, ok := s.Types["2"]; ok {
		t.Error("无覆盖的类型不应出现在快照中")
	}
}

// TestSnapshotMatrixViewScope 模块矩阵 view=own 时快照作用域随之变化
// （0019：view 与 update/delete 同域，无独立可见性设置）。
func TestSnapshotMatrixViewScope(t *testing.T) {
	handle := newTestDB(t)
	if _, err := handle.Exec(
		`INSERT INTO role_module_permissions (role, module, action, value)
		 VALUES ('normal', 'entries', 'view', 'own')`); err != nil {
		t.Fatalf("写入矩阵: %v", err)
	}
	pm, err := NewManager(handle)
	if err != nil {
		t.Fatalf("加载: %v", err)
	}
	s, err := pm.Snapshot(handle, RoleNormal)
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	entries := s.Modules[ModuleEntries].(map[string]string)
	if entries["view"] != ValueOwn {
		t.Errorf("矩阵 view=own 时快照 = %s, want own", entries["view"])
	}
}

// newCustomRole 建一个自定义角色并写入矩阵行（0026 起 roles 表可扩展）。
func newCustomRole(t *testing.T, handle *sql.DB, key string, cells map[string]string) {
	t.Helper()
	if _, err := handle.Exec(
		`INSERT INTO roles (key, name, builtin, sort_order) VALUES (?, ?, 0, 9)`, key, key); err != nil {
		t.Fatalf("建自定义角色 %s: %v", key, err)
	}
	for k, v := range cells {
		module, action, ok := ModuleAction(k)
		if !ok {
			t.Fatalf("非法格子键 %q", k)
		}
		if _, err := handle.Exec(
			`INSERT INTO role_module_permissions (role, module, action, value) VALUES (?, ?, ?, ?)`,
			key, module, action, v); err != nil {
			t.Fatalf("写矩阵 %s.%s: %v", key, k, err)
		}
	}
}

// TestSaveRolePerCellReplacement 逐格替换回归：提交 {"entries.view":"own"}
// 不得清空同模块其余动作的存量行。
//
// 若 SaveRole 按 module 整块 DELETE，内置角色因回退代码种子恰好等于原值而看不出
// 差异，但自定义角色没有种子——create/update/delete/export 会被静默清成 deny，
// 一次只改一个格子的保存就等于把整个角色废掉。
func TestSaveRolePerCellReplacement(t *testing.T) {
	handle := newTestDB(t)
	newCustomRole(t, handle, "reviewer", map[string]string{
		ModuleEntries + ".view":        ValueAll,
		ModuleEntries + ".create":      ValueDeny,
		ModuleEntries + ".update":      ValueDeny,
		ModuleEntries + ".delete":      ValueDeny,
		ModuleEntries + ".export":      ValueAllow,
		ModuleWorkflow + ".transition": ValueAllow,
	})
	pm, err := NewManager(handle)
	if err != nil {
		t.Fatalf("加载: %v", err)
	}

	reload, err := pm.SaveRole("reviewer", map[string]string{ModuleEntries + ".view": ValueOwn})
	if err != nil {
		t.Fatalf("SaveRole: %v", err)
	}
	if err := reload(); err != nil {
		t.Fatalf("Reload: %v", err)
	}

	if got := pm.Access("reviewer", ModuleEntries, "view"); got != ValueOwn {
		t.Errorf("提交的格子应被替换: entries.view = %s, want own", got)
	}
	for action, want := range map[string]string{
		"create": ValueDeny, "update": ValueDeny, "delete": ValueDeny, "export": ValueAllow,
	} {
		if got := pm.Access("reviewer", ModuleEntries, action); got != want {
			t.Errorf("未提交的格子应保留存量: entries.%s = %s, want %s", action, got, want)
		}
	}
	if got := pm.Access("reviewer", ModuleWorkflow, "transition"); got != ValueAllow {
		t.Errorf("其他模块的格子应保留存量: workflow.transition = %s, want allow", got)
	}
	if n := countMatrixRows(t, handle, "reviewer"); n != 6 {
		t.Errorf("矩阵行数 = %d, want 6（只替换 1 格，其余 5 行保留）", n)
	}
}

// countMatrixRows 某角色的矩阵行数（先收齐再关闭，避免 :memory: 嵌套查询）。
func countMatrixRows(t *testing.T, handle *sql.DB, role string) int {
	t.Helper()
	var n int
	if err := handle.QueryRow(
		`SELECT COUNT(*) FROM role_module_permissions WHERE role = ?`, role).Scan(&n); err != nil {
		t.Fatalf("统计矩阵行: %v", err)
	}
	return n
}

// TestCanGrantRoleSameLevelBlock 授权规则：actor ⊇ target 且不与 target 权限集合
// 完全相同。相同即拒绝——同级授予等于允许自我复制账号（横向扩散）。
func TestCanGrantRoleSameLevelBlock(t *testing.T) {
	handle := newTestDB(t)
	// 自建角色：审核员（admin 的严格子集）与 admin_clone（与 admin 权限集合完全相同）
	newCustomRole(t, handle, "reviewer", map[string]string{
		ModuleEntries + ".view":        ValueAll,
		ModuleEntries + ".create":      ValueDeny,
		ModuleEntries + ".update":      ValueDeny,
		ModuleEntries + ".delete":      ValueDeny,
		ModuleEntries + ".export":      ValueAllow,
		ModuleWorkflow + ".transition": ValueAllow,
	})
	clone := map[string]string{}
	for _, mod := range Catalog {
		for _, a := range mod.Actions {
			clone[mod.Name+"."+a.Name] = DefaultValue(RoleAdmin, mod.Name, a.Name)
		}
	}
	newCustomRole(t, handle, "admin_clone", clone)

	pm, err := NewManager(handle)
	if err != nil {
		t.Fatalf("加载: %v", err)
	}

	cases := []struct {
		name          string
		actor, target string
		want          bool
	}{
		{"admin→admin 同级", RoleAdmin, RoleAdmin, false},
		{"normal→normal 同级", RoleNormal, RoleNormal, false},
		{"admin→normal 严格更大", RoleAdmin, RoleNormal, true},
		{"normal→admin 不覆盖", RoleNormal, RoleAdmin, false},
		{"admin→reviewer 严格子集", RoleAdmin, "reviewer", true},
		{"reviewer→admin 不覆盖", "reviewer", RoleAdmin, false},
		{"admin→admin_clone 权限集合相同", RoleAdmin, "admin_clone", false},
		{"admin_clone→admin 权限集合相同", "admin_clone", RoleAdmin, false},
		{"systemadmin→admin 地板", RoleSystemAdmin, RoleAdmin, true},
		{"systemadmin→normal 地板", RoleSystemAdmin, RoleNormal, true},
		{"systemadmin→systemadmin 地板", RoleSystemAdmin, RoleSystemAdmin, true},
	}
	for _, c := range cases {
		if got := pm.CanGrantRole(c.actor, c.target); got != c.want {
			t.Errorf("%s: CanGrantRole(%s, %s) = %v, want %v", c.name, c.actor, c.target, got, c.want)
		}
	}
}

// TestVisibleRoles 可见角色列表：可见 = 自己 ∪ 可授予者，grantable 与
// CanGrantRole 同源；systemadmin 地板全量可见且全部可授予。
func TestVisibleRoles(t *testing.T) {
	handle := newTestDB(t)
	// reviewer：admin 的严格子集；admin_clone：与 admin 权限集合完全相同
	newCustomRole(t, handle, "reviewer", map[string]string{
		ModuleEntries + ".view":        ValueAll,
		ModuleEntries + ".create":      ValueDeny,
		ModuleEntries + ".update":      ValueDeny,
		ModuleEntries + ".delete":      ValueDeny,
		ModuleEntries + ".export":      ValueAllow,
		ModuleWorkflow + ".transition": ValueAllow,
	})
	clone := map[string]string{}
	for _, mod := range Catalog {
		for _, a := range mod.Actions {
			clone[mod.Name+"."+a.Name] = DefaultValue(RoleAdmin, mod.Name, a.Name)
		}
	}
	newCustomRole(t, handle, "admin_clone", clone)

	pm, err := NewManager(handle)
	if err != nil {
		t.Fatalf("加载: %v", err)
	}

	// admin 视角：自己（grantable=false）+ normal/reviewer（grantable=true）；
	// systemadmin（越宽）与 admin_clone（同级同权限）不可见。
	visible := map[string]bool{}
	grantable := map[string]bool{}
	for _, vr := range pm.VisibleRoles(RoleAdmin) {
		visible[vr.Key] = true
		grantable[vr.Key] = vr.Grantable
	}
	for _, key := range []string{RoleAdmin, RoleNormal, "reviewer"} {
		if !visible[key] {
			t.Errorf("admin 视角应含 %s, got %v", key, visible)
		}
	}
	for _, key := range []string{RoleSystemAdmin, "admin_clone"} {
		if visible[key] {
			t.Errorf("admin 视角不应含 %s（越宽/同级同权限的角色不可见）", key)
		}
	}
	if grantable[RoleAdmin] {
		t.Error("自己所属角色 grantable 应为 false（同级授予 = 自我复制）")
	}
	if !grantable[RoleNormal] || !grantable["reviewer"] {
		t.Errorf("下级角色 grantable 应为 true: normal=%v reviewer=%v",
			grantable[RoleNormal], grantable["reviewer"])
	}

	// normal 视角：自己（不可授予）+ reviewer（种子覆盖其全部非 deny 格子，
	// 可授予）；admin/admin_clone（越宽或同级同权限）与 systemadmin 不可见。
	normalRoles := pm.VisibleRoles(RoleNormal)
	nVisible := map[string]bool{}
	nGrantable := map[string]bool{}
	for _, vr := range normalRoles {
		nVisible[vr.Key] = true
		nGrantable[vr.Key] = vr.Grantable
	}
	if !nVisible[RoleNormal] || nGrantable[RoleNormal] {
		t.Errorf("normal 视角应含自己且 grantable=false, got %v", nGrantable)
	}
	if !nVisible["reviewer"] || !nGrantable["reviewer"] {
		t.Errorf("normal 视角应含可授予的 reviewer, got %v", nGrantable)
	}
	for _, key := range []string{RoleAdmin, "admin_clone", RoleSystemAdmin} {
		if nVisible[key] {
			t.Errorf("normal 视角不应含 %s（越宽/同级/systemadmin 地板）", key)
		}
	}

	// systemadmin 视角：全部可见且全部可授予（含自己，地板特权）
	sysRoles := pm.VisibleRoles(RoleSystemAdmin)
	if len(sysRoles) != 5 {
		t.Fatalf("systemadmin 视角色数 = %d, want 5（3 内置 + 2 自建）", len(sysRoles))
	}
	for _, vr := range sysRoles {
		if !vr.Grantable {
			t.Errorf("systemadmin 视角 %s grantable 应为 true（地板全量）", vr.Key)
		}
	}
}

// TestSnapshotIncludesDisabledAndArchivedTypes 快照不过滤 enabled/archived：
// 停用与归档类型的类型级覆盖仍须下发，否则前端回落模块级（偏宽），
// 与服务端按覆盖拦截不一致。
func TestSnapshotIncludesDisabledAndArchivedTypes(t *testing.T) {
	handle := newTestDB(t)
	if _, err := handle.Exec(`INSERT INTO registry_types (code, enabled, archived, config) VALUES
		('t1', 1, 0, '{"permissions":{"normal":{"view":"own"}}}'),
		('t2', 0, 0, '{"permissions":{"normal":{"export":"deny"}}}'),
		('t3', 0, 1, '{"permissions":{"normal":{"update":"deny"}}}')`); err != nil {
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
	if got := s.Types["1"]["view"]; got != ValueOwn {
		t.Errorf("启用类型 t1 view = %s, want own", got)
	}
	if got := s.Types["2"]["export"]; got != ValueDeny {
		t.Errorf("停用类型 t2 的覆盖应下发: export = %s, want deny", got)
	}
	if got := s.Types["3"]["update"]; got != ValueDeny {
		t.Errorf("归档类型 t3 的覆盖应下发: update = %s, want deny", got)
	}
}
