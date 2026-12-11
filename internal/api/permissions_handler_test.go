package api

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/c1ngular/aiformly/internal/db"
	"github.com/c1ngular/aiformly/internal/middleware"
	"github.com/c1ngular/aiformly/internal/permissions"
	"github.com/c1ngular/aiformly/migrations"

	_ "modernc.org/sqlite"
)

// newUPermDB 建内存库（全量迁移，role_module_permissions 种子缺省即生效），
// 并预置 1/2 两个用户供审计外键引用。
func newUPermDB(t *testing.T) *sql.DB {
	t.Helper()
	handle, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("打开内存库: %v", err)
	}
	t.Cleanup(func() { handle.Close() })
	if err := db.Migrate(handle, migrations.FS); err != nil {
		t.Fatalf("全量迁移: %v", err)
	}
	if _, err := handle.Exec(`
		INSERT INTO users (id, username, password_hash, display_name, role) VALUES
			(1, 'admin', 'x', '系统管理员', 'systemadmin'),
			(2, 'ops', 'x', '运营管理员', 'admin')`); err != nil {
		t.Fatalf("预置用户: %v", err)
	}
	return handle
}

// newUPermissions 构造带权限矩阵的 handler（复用 me_handler_test.go 的既有 helper）。
func newUPermissions(t *testing.T, handle *sql.DB) *Permissions {
	t.Helper()
	return NewPermissions(newUConfig(), handle, newMeManager(t, handle))
}

// getUPermGetResp 权限矩阵 GET 响应结构。
type getUPermGetResp struct {
	Catalog []struct {
		Module string `json:"module"`
		Label  string `json:"label"`
		Items  []struct {
			Action string   `json:"action"`
			Label  string   `json:"label"`
			Values []string `json:"values"`
		} `json:"items"`
	} `json:"catalog"`
	Matrix     map[string]map[string]string `json:"matrix"`
	Controlled []string                     `json:"controlled"`
	Roles      []struct {
		Key       string `json:"key"`
		Name      string `json:"name"`
		Grantable bool   `json:"grantable"`
	} `json:"roles"`
}

// getUPermGet 调用权限矩阵 Get 并解析响应。
func getUPermGet(t *testing.T, h *Permissions, u *middleware.User) getUPermGetResp {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/api/permissions", nil)
	req = req.WithContext(middleware.ContextWithUser(req.Context(), u))
	rec := httptest.NewRecorder()
	h.Get(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("Get 应 200，得到 %d: %s", rec.Code, rec.Body.String())
	}
	var resp getUPermGetResp
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("解析响应: %v", err)
	}
	return resp
}

// getUPermUpdate 调用权限矩阵 Update 并返回响应记录器。
func getUPermUpdate(t *testing.T, h *Permissions, u *middleware.User, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPut, "/api/permissions", strings.NewReader(body))
	req = req.WithContext(middleware.ContextWithUser(req.Context(), u))
	rec := httptest.NewRecorder()
	h.Update(rec, req)
	return rec
}

// getUPermControlled 判断模块是否在管辖列表内。
func getUPermControlled(resp getUPermGetResp, module string) bool {
	for _, m := range resp.Controlled {
		if m == module {
			return true
		}
	}
	return false
}

// getUPermRoleKeys 响应 roles 字段的 key → grantable 集合。
func getUPermRoleKeys(resp getUPermGetResp) map[string]bool {
	out := make(map[string]bool, len(resp.Roles))
	for _, r := range resp.Roles {
		out[r.Key] = r.Grantable
	}
	return out
}

// TestUPermissionsGetSystemAdmin 系统管理员：全模块可管辖、矩阵含 admin/user 两行、目录完整。
func TestUPermissionsGetSystemAdmin(t *testing.T) {
	handle := newUPermDB(t)
	h := newUPermissions(t, handle)
	sys := &middleware.User{ID: 1, Username: "admin", Role: middleware.RoleSystemAdmin}

	resp := getUPermGet(t, h, sys)
	if len(resp.Catalog) != len(permissions.Catalog) {
		t.Fatalf("目录模块数 = %d, want %d", len(resp.Catalog), len(permissions.Catalog))
	}
	if len(resp.Controlled) != len(permissions.Catalog) {
		t.Errorf("管辖模块数 = %d, want %d（系统管理员全量）", len(resp.Controlled), len(permissions.Catalog))
	}
	if !getUPermControlled(resp, permissions.ModuleBackups) ||
		!getUPermControlled(resp, permissions.ModuleSystem) {
		t.Errorf("系统admin 管辖应含 backups/system: %v", resp.Controlled)
	}
	if _, ok := resp.Matrix["admin"]; !ok {
		t.Error("矩阵应含 admin 行")
	}
	if _, ok := resp.Matrix["normal"]; !ok {
		t.Error("矩阵应含 normal 行（普通用户行）")
	}
	if _, ok := resp.Matrix["systemadmin"]; ok {
		t.Error("systemadmin 为代码地板，不应出现在矩阵中")
	}
	// entries 目录：5 个动作，含取值域
	for _, item := range resp.Catalog {
		if item.Module == permissions.ModuleEntries {
			if len(item.Items) != 5 {
				t.Errorf("entries 动作数 = %d, want 5", len(item.Items))
			}
			break
		}
	}
	// roles = 全部可见角色（systemadmin 地板全量可见），且全部 grantable
	roleGrantable := getUPermRoleKeys(resp)
	if len(roleGrantable) != 3 {
		t.Errorf("roles 数 = %d, want 3", len(roleGrantable))
	}
	for _, key := range []string{"systemadmin", "admin", "normal"} {
		g, ok := roleGrantable[key]
		if !ok || !g {
			t.Errorf("systemadmin 视角 roles 应含 %s 且 grantable=true, got %v", key, roleGrantable)
		}
	}
	// matrix 行键 ⊆ 可见角色
	for role := range resp.Matrix {
		if _, ok := roleGrantable[role]; !ok {
			t.Errorf("矩阵行 %s 不在 roles 可见集合中", role)
		}
	}
}

// TestUPermissionsGetAdminView 运营管理员：仅自身非 deny 模块可管辖
// （种子下 type_admin/system/backups 为 deny，不可见）。
func TestUPermissionsGetAdminView(t *testing.T) {
	handle := newUPermDB(t)
	h := newUPermissions(t, handle)
	ops := &middleware.User{ID: 2, Username: "ops", Role: middleware.RoleAdmin}

	resp := getUPermGet(t, h, ops)
	for _, denied := range []string{
		permissions.ModuleTypeAdmin, permissions.ModuleSystem, permissions.ModuleBackups,
	} {
		if getUPermControlled(resp, denied) {
			t.Errorf("admin 不应管辖 %s: %v", denied, resp.Controlled)
		}
	}
	for _, allowed := range []string{
		permissions.ModuleEntries, permissions.ModuleFields, permissions.ModuleOptions,
		permissions.ModuleUsers, permissions.ModuleLicense, permissions.ModulePermAdmin,
	} {
		if !getUPermControlled(resp, allowed) {
			t.Errorf("admin 应管辖 %s: %v", allowed, resp.Controlled)
		}
	}
	if resp.Matrix["admin"][permissions.ModuleUsers+".view"] != permissions.ValueAllow {
		t.Errorf("admin 行 users.view = %s, want allow",
			resp.Matrix["admin"][permissions.ModuleUsers+".view"])
	}
	// 读侧收口：矩阵只下发管辖模块的格子（type_admin/system/backups 已剔除）
	for role, cells := range resp.Matrix {
		for key := range cells {
			if strings.HasPrefix(key, permissions.ModuleTypeAdmin+".") ||
				strings.HasPrefix(key, permissions.ModuleSystem+".") ||
				strings.HasPrefix(key, permissions.ModuleBackups+".") {
				t.Errorf("admin 视角矩阵 %s 行含未管辖模块格子 %s", role, key)
			}
		}
	}
	// 读侧收口 = 写权限镜像：roles = 可见角色（自己 grantable=false + 可授予的
	// normal grantable=true）；systemadmin 越宽不可见；matrix 行键 ⊆ 可见集合。
	roleGrantable := getUPermRoleKeys(resp)
	if len(roleGrantable) != 2 {
		t.Errorf("admin 视角 roles 数 = %d, want 2（自己 + normal）: %v",
			len(roleGrantable), roleGrantable)
	}
	if g, ok := roleGrantable["admin"]; !ok || g {
		t.Errorf("admin 视角应含自己且 grantable=false, got %v", roleGrantable)
	}
	if g, ok := roleGrantable["normal"]; !ok || !g {
		t.Errorf("admin 视角应含可授予的 normal 且 grantable=true, got %v", roleGrantable)
	}
	if _, ok := roleGrantable["systemadmin"]; ok {
		t.Error("admin 视角 roles 不应含 systemadmin（越宽角色不可见）")
	}
	for role := range resp.Matrix {
		if _, ok := roleGrantable[role]; !ok {
			t.Errorf("admin 视角矩阵行 %s 不在 roles 可见集合中", role)
		}
	}
	// 目录 = 管辖模块：type_admin/system/backups 不再下发定义
	if len(resp.Catalog) != len(resp.Controlled) {
		t.Errorf("目录模块数 = %d, want %d（与 controlled 对齐）",
			len(resp.Catalog), len(resp.Controlled))
	}
	for _, item := range resp.Catalog {
		if !getUPermControlled(resp, item.Module) {
			t.Errorf("目录含未管辖模块 %s", item.Module)
		}
	}
}

// TestUPermissionsUpdateAdminCannotWriteAdminRow 运营管理员提交 role=admin 必须 403。
// 规则已从「admin 只能写 normal 行」改为统一的「不能改自己所属角色行」。
func TestUPermissionsUpdateAdminCannotWriteAdminRow(t *testing.T) {
	handle := newUPermDB(t)
	h := newUPermissions(t, handle)
	ops := &middleware.User{ID: 2, Username: "ops", Role: middleware.RoleAdmin}

	rec := getUPermUpdate(t, h, ops, `{"role":"admin","cells":{"users.view":"deny"}}`)
	if rec.Code != http.StatusForbidden ||
		!strings.Contains(rec.Body.String(), "不能修改自己所属角色的权限行") {
		t.Errorf("admin 写 admin 行: code=%d body=%s, want 403", rec.Code, rec.Body.String())
	}
	// systemadmin 为代码地板，不可配置（403 而非 400：这是授权拒绝，不是入参错误）
	rec = getUPermUpdate(t, h, ops, `{"role":"systemadmin","cells":{"users.view":"deny"}}`)
	if rec.Code != http.StatusForbidden ||
		!strings.Contains(rec.Body.String(), "代码地板") {
		t.Errorf("admin 写 systemadmin 行: code=%d body=%s, want 403", rec.Code, rec.Body.String())
	}
}

// TestUPermissionsUpdateAdminOutsideScope 运营管理员不可授予自己没有的权限。
func TestUPermissionsUpdateAdminOutsideScope(t *testing.T) {
	handle := newUPermDB(t)
	h := newUPermissions(t, handle)
	ops := &middleware.User{ID: 2, Username: "ops", Role: middleware.RoleAdmin}

	rec := getUPermUpdate(t, h, ops, `{"role":"normal","cells":{"system.admin":"allow"}}`)
	if rec.Code != http.StatusForbidden ||
		!strings.Contains(rec.Body.String(), "不能配置自己没有的模块") {
		t.Errorf("越界配置: code=%d body=%s, want 403", rec.Code, rec.Body.String())
	}
}

// TestUPermissionsUpdateAdminUserRow 运营管理员整页替换 user 行：落库 + 矩阵回显 + 审计。
func TestUPermissionsUpdateAdminUserRow(t *testing.T) {
	handle := newUPermDB(t)
	h := newUPermissions(t, handle)
	ops := &middleware.User{ID: 2, Username: "ops", Role: middleware.RoleAdmin}

	rec := getUPermUpdate(t, h, ops,
		`{"role":"normal","cells":{"users.view":"deny","users.admin":"deny","entries.view":"own"}}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("写 user 行应 200，得到 %d: %s", rec.Code, rec.Body.String())
	}
	var resp struct {
		Status string                       `json:"status"`
		Matrix map[string]map[string]string `json:"matrix"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("解析响应: %v", err)
	}
	if resp.Status != "ok" {
		t.Errorf("status = %s, want ok", resp.Status)
	}
	if resp.Matrix["normal"]["users.view"] != permissions.ValueDeny ||
		resp.Matrix["normal"]["entries.view"] != permissions.ValueOwn {
		t.Errorf("回显矩阵 normal 行 = %v", resp.Matrix["normal"])
	}
	// 未提交的格子被整页替换后回退种子缺省（normal 行 users.admin 种子为 deny）
	if resp.Matrix["normal"]["users.admin"] != permissions.ValueDeny {
		t.Errorf("users.admin 回退种子 = %s, want deny", resp.Matrix["normal"]["users.admin"])
	}
	var value string
	if err := handle.QueryRow(
		`SELECT value FROM role_module_permissions WHERE role = 'normal' AND module = 'users' AND action = 'view'`).
		Scan(&value); err != nil || value != permissions.ValueDeny {
		t.Errorf("落库 users.view = %s (err=%v), want deny", value, err)
	}
	// admin 行未被触碰：users.view 仍为种子值 allow
	if err := handle.QueryRow(
		`SELECT value FROM role_module_permissions WHERE role = 'admin' AND module = 'users' AND action = 'view'`).
		Scan(&value); err != nil || value != permissions.ValueAllow {
		t.Errorf("admin 行 users.view = %s (err=%v), want allow（未被触碰）", value, err)
	}
	if n := getUCount(t, handle, `SELECT COUNT(*) FROM audit_logs WHERE action = 'permissions:update'`); n != 1 {
		t.Errorf("permissions:update 审计条数 = %d, want 1", n)
	}
}

// TestUPermissionsUpdateSystemadminFullRow 系统管理员可写 admin 行；保存后管辖范围联动刷新。
func TestUPermissionsUpdateSystemadminFullRow(t *testing.T) {
	handle := newUPermDB(t)
	h := newUPermissions(t, handle)
	sys := &middleware.User{ID: 1, Username: "admin", Role: middleware.RoleSystemAdmin}
	ops := &middleware.User{ID: 2, Username: "ops", Role: middleware.RoleAdmin}

	rec := getUPermUpdate(t, h, sys, `{"role":"admin","cells":{"backups.admin":"allow"}}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("systemadmin 写 admin 行应 200，得到 %d: %s", rec.Code, rec.Body.String())
	}
	var resp struct {
		Matrix map[string]map[string]string `json:"matrix"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("解析响应: %v", err)
	}
	if resp.Matrix["admin"]["backups.admin"] != permissions.ValueAllow {
		t.Errorf("admin 行 backups.admin = %s, want allow", resp.Matrix["admin"]["backups.admin"])
	}
	// reload 后 admin 的管辖模块包含 backups（原本 deny 不可管辖）
	view := getUPermGet(t, h, ops)
	if !getUPermControlled(view, permissions.ModuleBackups) {
		t.Errorf("授权后 admin 应管辖 backups: %v", view.Controlled)
	}
}

// TestUPermissionsUpdateValidation Update 校验：非法角色/空 cells/非法格子取值与键名。
func TestUPermissionsUpdateValidation(t *testing.T) {
	handle := newUPermDB(t)
	h := newUPermissions(t, handle)
	sys := &middleware.User{ID: 1, Username: "admin", Role: middleware.RoleSystemAdmin}

	// 迁移种子本身已含 admin/user 两行格子，失败保存不得改动行数
	before := getUCount(t, handle, `SELECT COUNT(*) FROM role_module_permissions`)
	if before == 0 {
		t.Fatal("迁移种子应已写入矩阵行")
	}

	cases := []struct {
		name string
		body string
		msg  string
	}{
		{"未定义角色", `{"role":"superadmin","cells":{"users.view":"deny"}}`, "角色不存在"},
		{"cells 为空", `{"role":"normal"}`, "cells 不能为空"},
		{"取值非法", `{"role":"normal","cells":{"users.view":"maybe"}}`, "users.view"},
		{"键名非法", `{"role":"normal","cells":{"usersview":"deny"}}`, "usersview"},
	}
	for _, c := range cases {
		rec := getUPermUpdate(t, h, sys, c.body)
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), c.msg) {
			t.Errorf("%s: code=%d body=%s, want 400 含 %q", c.name, rec.Code, rec.Body.String(), c.msg)
		}
	}
	// 全部失败后矩阵无任何改动
	if n := getUCount(t, handle, `SELECT COUNT(*) FROM role_module_permissions`); n != before {
		t.Errorf("失败保存后矩阵行数 = %d, want %d（保持种子不变）", n, before)
	}
}

// TestUPermUpdateRejectsNonGrantableRole 写侧必须与读侧同口径：读侧只暴露
// 「自己 + 可授予的下级」（VisibleRoles），写侧缺 CanGrantRole 时可以改写读侧
// 根本看不到的角色行。ops 完整管辖 entries 模块（模块管辖 + 逐格 Covers 都满足），
// 但 admin 持有 ops 没有的权限 → 对 ops 不可授予，写侧必须同样 403。
func TestUPermUpdateRejectsNonGrantableRole(t *testing.T) {
	handle := newUPermDB(t)
	if _, err := handle.Exec(`INSERT INTO roles (key, name, builtin, sort_order) VALUES ('ops', '运营', 0, 9)`); err != nil {
		t.Fatalf("预置角色: %v", err)
	}
	if _, err := handle.Exec(`INSERT INTO role_module_permissions (role, module, action, value) VALUES
		('ops', 'perm_admin', 'admin', 'allow'),
		('ops', 'entries', 'view', 'all'),
		('ops', 'entries', 'create', 'allow'),
		('ops', 'entries', 'update', 'all'),
		('ops', 'entries', 'delete', 'all'),
		('ops', 'entries', 'export', 'allow')`); err != nil {
		t.Fatalf("预置矩阵: %v", err)
	}
	h := newUPermissions(t, handle)
	if h.pm.CanGrantRole("ops", middleware.RoleAdmin) {
		t.Fatal("前提不成立：admin 持有 ops 没有的权限，应不可授予")
	}
	caller := &middleware.User{ID: 2, Username: "ops", Role: "ops"}

	// 读侧：admin 不可见
	roles := getUPermRoleKeys(getUPermGet(t, h, caller))
	if _, ok := roles[middleware.RoleAdmin]; ok {
		t.Fatalf("读侧不应暴露不可授予的角色: %v", roles)
	}

	// 写侧：必须同样 403（此前会通过并落库）
	w := getUPermUpdate(t, h, caller, `{"role":"admin","cells":{"entries.view":"all"}}`)
	if w.Code != http.StatusForbidden ||
		!strings.Contains(w.Body.String(), "不能授予自己没有或与自己同级的权限") {
		t.Errorf("改写不可授予角色 = %d %s, want 403", w.Code, w.Body.String())
	}
}
