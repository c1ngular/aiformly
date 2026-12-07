package api

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/c1ngular/aiformly/internal/auth"
	"github.com/c1ngular/aiformly/internal/config"
	"github.com/c1ngular/aiformly/internal/db"
	"github.com/c1ngular/aiformly/internal/middleware"
	"github.com/c1ngular/aiformly/internal/permissions"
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

// TestCanAssignRole 统一的授权规则：不能授予自己没有的权限。
// 取代了角色固定时期的「运营管理员只能分配 normal」特例。
func TestCanAssignRole(t *testing.T) {
	handle := newUUsersDB(t)
	pm, err := permissions.NewManager(handle)
	if err != nil {
		t.Fatalf("加载矩阵: %v", err)
	}
	h := NewUsers(&config.Config{}, handle, pm)

	sys := &middleware.User{Role: middleware.RoleSystemAdmin}
	admin := &middleware.User{Role: middleware.RoleAdmin}
	normal := &middleware.User{Role: middleware.RoleNormal}

	// 系统管理员为地板，可授予任何已定义角色
	for _, role := range []string{middleware.RoleSystemAdmin, middleware.RoleAdmin, middleware.RoleNormal} {
		if ok, exists := h.canAssignRole(role, sys); !exists || !ok {
			t.Errorf("系统管理员应可分配 %s (ok=%v exists=%v)", role, ok, exists)
		}
	}
	// 运营管理员可分配 normal（权限为其子集），不可分配 admin/systemadmin
	if ok, _ := h.canAssignRole(middleware.RoleNormal, admin); !ok {
		t.Error("运营管理员应可分配 normal")
	}
	if ok, _ := h.canAssignRole(middleware.RoleAdmin, admin); ok {
		t.Error("运营管理员不可分配 admin（admin 持有 normal 没有的权限）")
	}
	if ok, _ := h.canAssignRole(middleware.RoleSystemAdmin, admin); ok {
		t.Error("运营管理员不可分配 systemadmin")
	}
	// 普通用户不可分配任何角色
	if ok, _ := h.canAssignRole(middleware.RoleNormal, normal); ok {
		t.Error("普通用户不可分配角色")
	}
	// 未定义角色：exists=false（调用方返回 400 而非 403）
	if _, exists := h.canAssignRole("bogus", sys); exists {
		t.Error("未定义角色应 exists=false")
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

	h := NewUsers(nil, handle, nil)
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

// ---------- 用户管理 handler 白盒测试（fixture 均带 newU/getU 前缀） ----------

// newUConfig 测试用配置：密码策略 12 位（与 config/app.yaml 生产一致）、
// 低成本 argon2id 参数（内存库测试提速）、审计全开、内置管理员用户名 admin。
func newUConfig() *config.Config {
	cfg := &config.Config{}
	cfg.Bootstrap.Admin.Username = "admin"
	cfg.Security.Password.MinLength = 12
	cfg.Security.PasswordHash = config.PasswordHashConfig{
		Algorithm: "argon2id", MemoryKiB: 8192, Iterations: 1, Parallelism: 1,
		SaltLength: 16, KeyLength: 32,
	}
	cfg.Security.Session = config.SessionConfig{
		Timeout:         30 * time.Minute,
		AbsoluteTimeout: 8 * time.Hour,
		CookieName:      "aiformly_session",
		CookieHTTPOnly:  true,
		CookieSameSite:  "Lax",
	}
	cfg.Security.Login = config.LoginConfig{MaxAttempts: 5, LockDuration: 15 * time.Minute}
	cfg.Audit = config.AuditConfig{
		Enabled: true, RecordLogin: true, RecordLogout: true,
		RecordFailedLogin: true, RecordDataChanges: true,
	}
	return cfg
}

// newUUsersDB 建内存库并预置用户层级场景：
// 1 admin 内置系统管理员、2 ops 运营管理员、3 carol 普通用户（有失败计数与锁定）、
// 4 dave 停用普通用户、5 root2 非内置系统管理员；carol 名下有一条信息记录。
func newUUsersDB(t *testing.T) *sql.DB {
	t.Helper()
	handle, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("打开内存库: %v", err)
	}
	t.Cleanup(func() { handle.Close() })
	if err := db.Migrate(handle, migrations.FS); err != nil {
		t.Fatalf("全量迁移: %v", err)
	}
	seed := []string{
		`INSERT INTO users (id, username, password_hash, display_name, email, phone, role, status, is_builtin, failed_login_attempts, locked_until) VALUES
			(1, 'admin', 'x', '系统管理员', '', '', 'systemadmin', 'active', 1, 0, NULL),
			(2, 'ops', 'x', '运营管理员', 'ops@x.com', '13800000002', 'admin', 'active', 0, 0, NULL),
			(3, 'carol', 'x', '小赵', 'carol@x.com', '13800000003', 'normal', 'active', 0, 3, '2026-01-01T00:00:00Z'),
			(4, 'dave', 'x', '小钱', '', '', 'normal', 'disabled', 0, 0, NULL),
			(5, 'root2', 'x', '备用管理员', '', '', 'systemadmin', 'active', 0, 0, NULL)`,
		`INSERT INTO registry_types (id, code, name, enabled, config) VALUES (1, 'demo', '示例类型', 1, '')`,
		`INSERT INTO entries (id, registry_type_id, created_by, updated_by, created_at, updated_at) VALUES
			(1, 1, 3, 3, '2026-11-25 10:00:00', '2026-11-25 10:00:00')`,
	}
	for _, s := range seed {
		if _, err := handle.Exec(s); err != nil {
			t.Fatalf("预置数据: %v: %s", err, s)
		}
	}
	return handle
}

// newUUsers 构造带测试配置的用户 handler。
func newUUsers(t *testing.T, handle *sql.DB) *Users {
	t.Helper()
	pm, err := permissions.NewManager(handle)
	if err != nil {
		t.Fatalf("加载权限矩阵: %v", err)
	}
	return NewUsers(newUConfig(), handle, pm)
}

// getUUsersCall 直接调用 Users handler 方法并返回响应记录器。
// verb: list/create/update/reset/delete；id 非空时注入路径参数 {id}；
// u 为登录态（可空）；body 为 JSON 请求体（可空）。
func getUUsersCall(t *testing.T, h *Users, verb, id string, u *middleware.User, body string) *httptest.ResponseRecorder {
	t.Helper()
	methods := map[string]string{
		"list": http.MethodGet, "create": http.MethodPost, "update": http.MethodPut,
		"reset": http.MethodPut, "delete": http.MethodDelete,
	}
	m, ok := methods[verb]
	if !ok {
		t.Fatalf("未知 verb: %s", verb)
	}
	path := "/api/users"
	if id != "" {
		path += "/" + id
	}
	var req *http.Request
	if body != "" {
		req = httptest.NewRequest(m, path, strings.NewReader(body))
	} else {
		req = httptest.NewRequest(m, path, nil)
	}
	if id != "" {
		req.SetPathValue("id", id)
	}
	if u != nil {
		req = req.WithContext(middleware.ContextWithUser(req.Context(), u))
	}
	rec := httptest.NewRecorder()
	switch verb {
	case "list":
		h.List(rec, req)
	case "create":
		h.Create(rec, req)
	case "update":
		h.Update(rec, req)
	case "reset":
		h.ResetPassword(rec, req)
	case "delete":
		h.Delete(rec, req)
	}
	return rec
}

// getUUsersRow users 表原始行快照，供落库断言。
type getUUsersRow struct {
	Username    string
	DisplayName string
	Email       string
	Phone       string
	Role        string
	Status      string
	Hash        string
	Attempts    int
	Locked      sql.NullString
}

// getUUsersRowOf 按 id 读取用户行，不存在时 Fatal。
func getUUsersRowOf(t *testing.T, handle *sql.DB, id int64) getUUsersRow {
	t.Helper()
	var r getUUsersRow
	err := handle.QueryRow(
		`SELECT username, display_name, email, phone, role, status, password_hash,
		        failed_login_attempts, COALESCE(locked_until, '')
		 FROM users WHERE id = ?`, id).
		Scan(&r.Username, &r.DisplayName, &r.Email, &r.Phone, &r.Role, &r.Status,
			&r.Hash, &r.Attempts, &r.Locked)
	if err != nil {
		t.Fatalf("读取用户 %d: %v", id, err)
	}
	return r
}

// getUCount 通用 SQL 计数断言辅助。
func getUCount(t *testing.T, handle *sql.DB, query string, args ...any) int {
	t.Helper()
	var n int
	if err := handle.QueryRow(query, args...).Scan(&n); err != nil {
		t.Fatalf("计数 %s: %v", query, err)
	}
	return n
}

// TestUUsersListAdminRestricted 运营管理员受限视角：仅返回普通用户账号（含停用）。
func TestUUsersListAdminRestricted(t *testing.T) {
	handle := newUUsersDB(t)
	h := newUUsers(t, handle)
	ops := &middleware.User{ID: 2, Username: "ops", Role: middleware.RoleAdmin}

	rec := getUUsersCall(t, h, "list", "", ops, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("List 应 200，得到 %d: %s", rec.Code, rec.Body.String())
	}
	var resp struct {
		Items []struct {
			ID       int64  `json:"id"`
			Username string `json:"username"`
			Role     string `json:"role"`
		} `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("解析响应: %v", err)
	}
	if len(resp.Items) != 2 {
		t.Fatalf("运营管理员可见用户数 = %d, want 2（仅普通用户）", len(resp.Items))
	}
	if resp.Items[0].ID != 3 || resp.Items[0].Username != "carol" ||
		resp.Items[1].ID != 4 || resp.Items[1].Username != "dave" {
		t.Errorf("可见用户 = %+v, want carol(3)/dave(4)", resp.Items)
	}
}

// TestUUsersListSystemAdminFull 系统管理员全量视角：内置管理员排序最前。
func TestUUsersListSystemAdminFull(t *testing.T) {
	handle := newUUsersDB(t)
	h := newUUsers(t, handle)
	sys := &middleware.User{ID: 1, Username: "admin", Role: middleware.RoleSystemAdmin}

	rec := getUUsersCall(t, h, "list", "", sys, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("List 应 200，得到 %d: %s", rec.Code, rec.Body.String())
	}
	var resp struct {
		Items []struct {
			ID        int64  `json:"id"`
			Username  string `json:"username"`
			Role      string `json:"role"`
			Status    string `json:"status"`
			IsBuiltin bool   `json:"is_builtin"`
		} `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("解析响应: %v", err)
	}
	if len(resp.Items) != 5 {
		t.Fatalf("系统管理员可见用户数 = %d, want 5", len(resp.Items))
	}
	if resp.Items[0].ID != 1 || !resp.Items[0].IsBuiltin || resp.Items[0].Role != middleware.RoleSystemAdmin {
		t.Errorf("首条 = %+v, want 内置系统管理员 admin(1)", resp.Items[0])
	}
	if resp.Items[1].ID != 2 || resp.Items[2].ID != 3 || resp.Items[3].ID != 4 || resp.Items[4].ID != 5 {
		t.Errorf("排序 = %d/%d/%d/%d, want 2/3/4/5",
			resp.Items[1].ID, resp.Items[2].ID, resp.Items[3].ID, resp.Items[4].ID)
	}
}

// TestUUsersCreateByAdmin 运营管理员创建普通用户：落库字段、密码可校验、审计落库。
func TestUUsersCreateByAdmin(t *testing.T) {
	handle := newUUsersDB(t)
	h := newUUsers(t, handle)
	ops := &middleware.User{ID: 2, Username: "ops", Role: middleware.RoleAdmin}

	rec := getUUsersCall(t, h, "create", "", ops,
		`{"username":"newbie","password":"SafePass123456","display_name":"新用户","phone":"13900000001"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("创建应 200，得到 %d: %s", rec.Code, rec.Body.String())
	}
	var resp struct {
		ID     int64  `json:"id"`
		Status string `json:"status"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("解析响应: %v", err)
	}
	if resp.ID == 0 || resp.Status != "ok" {
		t.Fatalf("响应 = %+v, want id>0 且 status=ok", resp)
	}
	row := getUUsersRowOf(t, handle, resp.ID)
	if row.Role != middleware.RoleNormal || row.Status != "active" {
		t.Errorf("角色/状态 = %s/%s, want normal/active（缺省值）", row.Role, row.Status)
	}
	if row.DisplayName != "新用户" || row.Phone != "13900000001" {
		t.Errorf("姓名/手机号 = %s/%s, want 新用户/13900000001", row.DisplayName, row.Phone)
	}
	if ok, err := auth.VerifyPassword("SafePass123456", row.Hash); err != nil || !ok {
		t.Errorf("落库密码哈希应可校验新密码: ok=%v err=%v", ok, err)
	}
	if n := getUCount(t, handle, `SELECT COUNT(*) FROM audit_logs WHERE action = 'user:create'`); n != 1 {
		t.Errorf("user:create 审计条数 = %d, want 1", n)
	}
}

// TestUUsersCreateValidation 建号校验：必填/格式/层级/保留用户名/密码长度逐项拒绝。
func TestUUsersCreateValidation(t *testing.T) {
	handle := newUUsersDB(t)
	h := newUUsers(t, handle)
	ops := &middleware.User{ID: 2, Username: "ops", Role: middleware.RoleAdmin}
	sys := &middleware.User{ID: 1, Username: "admin", Role: middleware.RoleSystemAdmin}

	cases := []struct {
		name     string
		u        *middleware.User
		body     string
		wantCode int
		msg      string
	}{
		{"缺姓名", ops, `{"username":"u1","password":"SafePass123456","phone":"13900000001"}`, 400, "请填写姓名"},
		{"缺手机号", ops, `{"username":"u1","password":"SafePass123456","display_name":"甲"}`, 400, "手机号格式不正确"},
		{"坏手机号", ops, `{"username":"u1","password":"SafePass123456","display_name":"甲","phone":"23900000001"}`, 400, "手机号格式不正确"},
		{"坏邮箱", ops, `{"username":"u1","password":"SafePass123456","display_name":"甲","phone":"13900000001","email":"bad@@x"}`, 400, "邮箱格式不正确"},
		{"坏用户名", ops, `{"username":"张三!","password":"SafePass123456","display_name":"甲","phone":"13900000001"}`, 400, "用户名只能包含"},
		{"密码过短", ops, `{"username":"u1","password":"short12pass","display_name":"甲","phone":"13900000001"}`, 400, "密码长度至少 12 位"},
		{"未定义角色", ops, `{"username":"u1","password":"SafePass123456","display_name":"甲","phone":"13900000001","role":"ghost"}`, 400, "角色不存在"},
		{"保留用户名", sys, `{"username":"admin","password":"SafePass123456","display_name":"甲","phone":"13900000001"}`, 400, "该用户名保留"},
		// 提权是授权拒绝（403），不是入参错误（400）
		{"提权 admin 被拒", ops, `{"username":"u1","password":"SafePass123456","display_name":"甲","phone":"13900000001","role":"admin"}`, 403, "不能授予自己没有的权限"},
		{"提权 systemadmin 被拒", ops, `{"username":"u1","password":"SafePass123456","display_name":"甲","phone":"13900000001","role":"systemadmin"}`, 403, "不能授予自己没有的权限"},
	}
	for _, c := range cases {
		rec := getUUsersCall(t, h, "create", "", c.u, c.body)
		if rec.Code != c.wantCode || !strings.Contains(rec.Body.String(), c.msg) {
			t.Errorf("%s: code=%d body=%s, want %d 含 %q", c.name, rec.Code, rec.Body.String(), c.wantCode, c.msg)
		}
	}
	if n := getUCount(t, handle, `SELECT COUNT(*) FROM users`); n != 5 {
		t.Errorf("全部拒绝后用户数 = %d, want 5", n)
	}
}

// TestUUsersCreateDuplicateUsername 重复用户名返回 409 与细分文案。
func TestUUsersCreateDuplicateUsername(t *testing.T) {
	handle := newUUsersDB(t)
	h := newUUsers(t, handle)
	ops := &middleware.User{ID: 2, Username: "ops", Role: middleware.RoleAdmin}

	rec := getUUsersCall(t, h, "create", "", ops,
		`{"username":"carol","password":"SafePass123456","display_name":"甲","phone":"13900000001"}`)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "用户名已存在") {
		t.Errorf("重复用户名: code=%d body=%s, want 409 用户名已存在", rec.Code, rec.Body.String())
	}
}

// TestUUsersCreateEmailPhoneUnique 0020 起邮箱/手机号有部分唯一索引，
// 0020 前 uniqueConflictMessage 的邮箱/手机号分支因约束不存在而不可达。
func TestUUsersCreateEmailPhoneUnique(t *testing.T) {
	handle := newUUsersDB(t)
	h := newUUsers(t, handle)
	ops := &middleware.User{ID: 2, Username: "ops", Role: middleware.RoleAdmin}

	// 邮箱与 ops 完全相同
	rec := getUUsersCall(t, h, "create", "", ops,
		`{"username":"eve1","password":"SafePass123456","display_name":"甲","email":"ops@x.com","phone":"13900000001"}`)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "该邮箱已被其他用户使用") {
		t.Errorf("重复邮箱: code=%d body=%s, want 409 该邮箱已被其他用户使用", rec.Code, rec.Body.String())
	}
	// 邮箱大小写不同（索引 NOCASE，与冲突定位查询同口径）
	rec = getUUsersCall(t, h, "create", "", ops,
		`{"username":"eve2","password":"SafePass123456","display_name":"乙","email":"Carol@X.COM","phone":"13900000002"}`)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "该邮箱已被其他用户使用") {
		t.Errorf("邮箱大小写冲突: code=%d body=%s, want 409 该邮箱已被其他用户使用", rec.Code, rec.Body.String())
	}
	// 手机号与 carol 相同
	rec = getUUsersCall(t, h, "create", "", ops,
		`{"username":"eve3","password":"SafePass123456","display_name":"丙","email":"eve3@x.com","phone":"13800000003"}`)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "该手机号已被其他用户使用") {
		t.Errorf("重复手机号: code=%d body=%s, want 409 该手机号已被其他用户使用", rec.Code, rec.Body.String())
	}
	// 邮箱留空不受唯一性约束（部分索引 WHERE <> ''；手机号为必填项）
	for i, name := range []string{"blank1", "blank2"} {
		rec = getUUsersCall(t, h, "create", "", ops,
			`{"username":"`+name+`","password":"SafePass123456","display_name":"`+name+`","phone":"1390000001`+string(rune('0'+i))+`"}`)
		if rec.Code != http.StatusOK {
			t.Errorf("留空邮箱的用户 %d 应创建成功: code=%d body=%s", i+1, rec.Code, rec.Body.String())
		}
	}
}

// TestUUsersUpdateBySystemAdmin 系统管理员编辑普通用户：落库生效、审计含变更明细。
func TestUUsersUpdateBySystemAdmin(t *testing.T) {
	handle := newUUsersDB(t)
	h := newUUsers(t, handle)
	sys := &middleware.User{ID: 1, Username: "admin", Role: middleware.RoleSystemAdmin}

	rec := getUUsersCall(t, h, "update", "3", sys,
		`{"display_name":"赵新","email":"zhao@x.com","phone":"13900000003","status":"active","role":"normal"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("更新应 200，得到 %d: %s", rec.Code, rec.Body.String())
	}
	row := getUUsersRowOf(t, handle, 3)
	if row.DisplayName != "赵新" || row.Email != "zhao@x.com" || row.Phone != "13900000003" {
		t.Errorf("落库 = %s/%s/%s, want 赵新/zhao@x.com/13900000003",
			row.DisplayName, row.Email, row.Phone)
	}
	if n := getUCount(t, handle, `SELECT COUNT(*) FROM audit_logs WHERE action = 'user:update' AND object_id = '3'`); n != 1 {
		t.Errorf("user:update 审计条数 = %d, want 1", n)
	}
}

// TestUUsersUpdateHierarchy 运营管理员层级受限：不可管理 admin/systemadmin 账号、
// 不可给普通用户分配管理角色；目标不存在返回 404。
func TestUUsersUpdateHierarchy(t *testing.T) {
	handle := newUUsersDB(t)
	h := newUUsers(t, handle)
	ops := &middleware.User{ID: 2, Username: "ops", Role: middleware.RoleAdmin}
	valid := `{"display_name":"甲","phone":"13800000009","status":"active","role":"normal"}`

	// 运营管理员 → 运营管理员目标（同级，不可管理）
	rec := getUUsersCall(t, h, "update", "2", ops, valid)
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "不能管理权限高于自己的账号") {
		t.Errorf("改 admin 目标: code=%d body=%s, want 403 层级拒绝", rec.Code, rec.Body.String())
	}
	// 运营管理员 → 系统管理员目标
	rec = getUUsersCall(t, h, "update", "1", ops, valid)
	if rec.Code != http.StatusForbidden {
		t.Errorf("改 systemadmin 目标: code=%d body=%s, want 403", rec.Code, rec.Body.String())
	}
	// 运营管理员给普通用户分配 admin/systemadmin 角色 → 403（授权拒绝）
	for _, role := range []string{middleware.RoleAdmin, middleware.RoleSystemAdmin} {
		body := `{"display_name":"甲","phone":"13800000003","status":"active","role":"` + role + `"}`
		rec = getUUsersCall(t, h, "update", "3", ops, body)
		if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "不能授予自己没有的权限") {
			t.Errorf("提权 %s: code=%d body=%s, want 403", role, rec.Code, rec.Body.String())
		}
	}
	// 目标不存在
	rec = getUUsersCall(t, h, "update", "999", ops, valid)
	if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), "用户不存在") {
		t.Errorf("目标不存在: code=%d body=%s, want 404", rec.Code, rec.Body.String())
	}
	// carol 不得被改坏
	if row := getUUsersRowOf(t, handle, 3); row.Role != middleware.RoleNormal {
		t.Errorf("carol 角色被误改: %s", row.Role)
	}
}

// TestUUsersUpdateValidation 更新表单校验：状态/姓名/手机号/邮箱逐项拒绝。
func TestUUsersUpdateValidation(t *testing.T) {
	handle := newUUsersDB(t)
	h := newUUsers(t, handle)
	sys := &middleware.User{ID: 1, Username: "admin", Role: middleware.RoleSystemAdmin}

	cases := []struct {
		name string
		body string
		msg  string
	}{
		{"坏状态", `{"display_name":"甲","phone":"13800000003","status":"paused","role":"normal"}`, "状态只能是 active 或 disabled"},
		{"缺姓名", `{"display_name":"  ","phone":"13800000003","status":"active","role":"normal"}`, "请填写姓名"},
		{"坏手机号", `{"display_name":"甲","phone":"abc","status":"active","role":"normal"}`, "手机号格式不正确"},
		{"坏邮箱", `{"display_name":"甲","phone":"13800000003","email":"no-at-mark","status":"active","role":"normal"}`, "邮箱格式不正确"},
	}
	for _, c := range cases {
		rec := getUUsersCall(t, h, "update", "3", sys, c.body)
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), c.msg) {
			t.Errorf("%s: code=%d body=%s, want 400 含 %q", c.name, rec.Code, rec.Body.String(), c.msg)
		}
	}
}

// TestUUsersUpdateBuiltinProtected 内置管理员不可停用或降级。
func TestUUsersUpdateBuiltinProtected(t *testing.T) {
	handle := newUUsersDB(t)
	h := newUUsers(t, handle)
	sys := &middleware.User{ID: 1, Username: "admin", Role: middleware.RoleSystemAdmin}

	for _, c := range []struct {
		name string
		body string
	}{
		{"停用内置管理员", `{"display_name":"系统管理员","phone":"13800000001","status":"disabled","role":"systemadmin"}`},
		{"降级内置管理员", `{"display_name":"系统管理员","phone":"13800000001","status":"active","role":"normal"}`},
	} {
		rec := getUUsersCall(t, h, "update", "1", sys, c.body)
		if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "内置管理员不可停用或降级") {
			t.Errorf("%s: code=%d body=%s, want 403", c.name, rec.Code, rec.Body.String())
		}
	}
}

// TestUUsersUpdateDemoteSysadmin 存在两个活跃系统管理员时可降级其一。
func TestUUsersUpdateDemoteSysadmin(t *testing.T) {
	handle := newUUsersDB(t)
	h := newUUsers(t, handle)
	sys := &middleware.User{ID: 1, Username: "admin", Role: middleware.RoleSystemAdmin}

	rec := getUUsersCall(t, h, "update", "5", sys,
		`{"display_name":"备用管理员","phone":"13800000005","status":"active","role":"normal"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("降级第二个系统管理员应 200，得到 %d: %s", rec.Code, rec.Body.String())
	}
	if row := getUUsersRowOf(t, handle, 5); row.Role != middleware.RoleNormal {
		t.Errorf("root2 角色 = %s, want normal", row.Role)
	}
}

// TestUUsersUpdateLastSystemadminProtected 最后一个活跃系统管理员守卫（统计
// 排除目标本人）：已停用超管可正常降级不再误拦；活跃超管仅剩目标时仍 409。
func TestUUsersUpdateLastSystemadminProtected(t *testing.T) {
	handle := newUUsersDB(t)
	h := newUUsers(t, handle)
	sys := &middleware.User{ID: 1, Username: "admin", Role: middleware.RoleSystemAdmin}

	// 第一步：先停用 root2（仍有内置管理员兜底，允许）
	rec := getUUsersCall(t, h, "update", "5", sys,
		`{"display_name":"备用管理员","phone":"13800000005","status":"disabled","role":"systemadmin"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("停用第二个系统管理员应 200，得到 %d: %s", rec.Code, rec.Body.String())
	}
	// 第二步：已停用的 root2 降级不再被守卫误拦（统计排除目标本人，内置管理员
	// 仍活跃，本次操作不会使活跃系统管理员低于下限）
	rec = getUUsersCall(t, h, "update", "5", sys,
		`{"display_name":"备用管理员","phone":"13800000005","status":"active","role":"normal"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("降级已停用系统管理员应 200，得到 %d: %s", rec.Code, rec.Body.String())
	}
	if row := getUUsersRowOf(t, handle, 5); row.Role != middleware.RoleNormal {
		t.Errorf("root2 角色 = %s, want normal", row.Role)
	}

	// 第三步：活跃系统管理员仅剩目标本人时守卫仍生效：直接置内置管理员停用并
	// 恢复 root2 为活跃系统管理员（绕过内置/表单校验构造边界状态）后降级应 409
	if _, err := handle.Exec(`UPDATE users SET status = 'disabled' WHERE id = 1`); err != nil {
		t.Fatalf("置内置管理员停用: %v", err)
	}
	if _, err := handle.Exec(`UPDATE users SET role = 'systemadmin', status = 'active' WHERE id = 5`); err != nil {
		t.Fatalf("恢复 root2 活跃系统管理员: %v", err)
	}
	rec = getUUsersCall(t, h, "update", "5", sys,
		`{"display_name":"备用管理员","phone":"13800000005","status":"active","role":"normal"}`)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "至少需要保留一个系统管理员") {
		t.Errorf("降级唯一活跃系统管理员: code=%d body=%s, want 409", rec.Code, rec.Body.String())
	}
}

// TestUUsersUpdateDisableKillsSessions 停用用户立即踢出全部会话。
func TestUUsersUpdateDisableKillsSessions(t *testing.T) {
	handle := newUUsersDB(t)
	h := newUUsers(t, handle)
	sys := &middleware.User{ID: 1, Username: "admin", Role: middleware.RoleSystemAdmin}

	if _, err := auth.CreateSession(handle, 3, "127.0.0.1:1000", "ua", time.Hour, time.Hour); err != nil {
		t.Fatalf("创建会话: %v", err)
	}
	rec := getUUsersCall(t, h, "update", "3", sys,
		`{"display_name":"小赵","email":"carol@x.com","phone":"13800000003","status":"disabled","role":"normal"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("停用应 200，得到 %d: %s", rec.Code, rec.Body.String())
	}
	if row := getUUsersRowOf(t, handle, 3); row.Status != "disabled" {
		t.Errorf("carol 状态 = %s, want disabled", row.Status)
	}
	if n := getUCount(t, handle, `SELECT COUNT(*) FROM sessions WHERE user_id = 3`); n != 0 {
		t.Errorf("停用后会话数 = %d, want 0", n)
	}
}

// TestUUsersResetPassword 重置密码：新密码可校验、失败计数/锁定清零、会话踢出。
func TestUUsersResetPassword(t *testing.T) {
	handle := newUUsersDB(t)
	h := newUUsers(t, handle)
	sys := &middleware.User{ID: 1, Username: "admin", Role: middleware.RoleSystemAdmin}

	if _, err := auth.CreateSession(handle, 3, "127.0.0.1:1000", "ua", time.Hour, time.Hour); err != nil {
		t.Fatalf("创建会话: %v", err)
	}
	rec := getUUsersCall(t, h, "reset", "3", sys, `{"new_password":"BrandNewPass123"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("重置应 200，得到 %d: %s", rec.Code, rec.Body.String())
	}
	row := getUUsersRowOf(t, handle, 3)
	if ok, err := auth.VerifyPassword("BrandNewPass123", row.Hash); err != nil || !ok {
		t.Errorf("新密码应可校验: ok=%v err=%v", ok, err)
	}
	if row.Attempts != 0 || row.Locked.String != "" {
		t.Errorf("失败计数/锁定 = %d/%q, want 0/空", row.Attempts, row.Locked.String)
	}
	if n := getUCount(t, handle, `SELECT COUNT(*) FROM sessions WHERE user_id = 3`); n != 0 {
		t.Errorf("重置后会话数 = %d, want 0", n)
	}
	if n := getUCount(t, handle, `SELECT COUNT(*) FROM audit_logs WHERE action = 'user:reset_password'`); n != 1 {
		t.Errorf("user:reset_password 审计条数 = %d, want 1", n)
	}
}

// TestUUsersResetPasswordHierarchy 重置密码层级受限：admin 目标 403、目标不存在 404、密码过短 400。
func TestUUsersResetPasswordHierarchy(t *testing.T) {
	handle := newUUsersDB(t)
	h := newUUsers(t, handle)
	ops := &middleware.User{ID: 2, Username: "ops", Role: middleware.RoleAdmin}
	sys := &middleware.User{ID: 1, Username: "admin", Role: middleware.RoleSystemAdmin}

	rec := getUUsersCall(t, h, "reset", "2", ops, `{"new_password":"BrandNewPass123"}`)
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "不能管理权限高于自己的账号") {
		t.Errorf("admin 重置 admin 密码: code=%d body=%s, want 403", rec.Code, rec.Body.String())
	}
	rec = getUUsersCall(t, h, "reset", "1", ops, `{"new_password":"BrandNewPass123"}`)
	if rec.Code != http.StatusForbidden {
		t.Errorf("admin 重置 systemadmin 密码: code=%d, want 403", rec.Code)
	}
	rec = getUUsersCall(t, h, "reset", "999", sys, `{"new_password":"BrandNewPass123"}`)
	if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), "用户不存在") {
		t.Errorf("目标不存在: code=%d body=%s, want 404", rec.Code, rec.Body.String())
	}
	rec = getUUsersCall(t, h, "reset", "3", sys, `{"new_password":"short12pass"}`)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "密码长度至少 12 位") {
		t.Errorf("密码过短: code=%d body=%s, want 400", rec.Code, rec.Body.String())
	}
}

// TestUUsersDeleteSuccess 删除普通用户：行删除、会话踢出、审计落库。
func TestUUsersDeleteSuccess(t *testing.T) {
	handle := newUUsersDB(t)
	h := newUUsers(t, handle)
	sys := &middleware.User{ID: 1, Username: "admin", Role: middleware.RoleSystemAdmin}

	if _, err := auth.CreateSession(handle, 4, "127.0.0.1:1000", "ua", time.Hour, time.Hour); err != nil {
		t.Fatalf("创建会话: %v", err)
	}
	rec := getUUsersCall(t, h, "delete", "4", sys, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("删除应 200，得到 %d: %s", rec.Code, rec.Body.String())
	}
	if n := getUCount(t, handle, `SELECT COUNT(*) FROM users WHERE id = 4`); n != 0 {
		t.Errorf("用户行未删除: %d", n)
	}
	if n := getUCount(t, handle, `SELECT COUNT(*) FROM sessions WHERE user_id = 4`); n != 0 {
		t.Errorf("删除后会话数 = %d, want 0", n)
	}
	if n := getUCount(t, handle, `SELECT COUNT(*) FROM audit_logs WHERE action = 'user:delete'`); n != 1 {
		t.Errorf("user:delete 审计条数 = %d, want 1", n)
	}
}

// TestUUsersDeleteGuards 删除防护：不能删自己、内置管理员不可删、
// 有信息记录的用户不可删、层级越权 403、目标不存在 404。
func TestUUsersDeleteGuards(t *testing.T) {
	handle := newUUsersDB(t)
	h := newUUsers(t, handle)
	sys := &middleware.User{ID: 1, Username: "admin", Role: middleware.RoleSystemAdmin}
	sys2 := &middleware.User{ID: 5, Username: "root2", Role: middleware.RoleSystemAdmin}
	// admin 层级越权场景需避开「删除自己」前置检查，actor ID 与目标不重叠
	opsOther := &middleware.User{ID: 99, Username: "ops2", Role: middleware.RoleAdmin}

	cases := []struct {
		name string
		id   string
		u    *middleware.User
		code int
		msg  string
	}{
		{"删除自己", "1", sys, http.StatusBadRequest, "不能删除自己"},
		{"删除内置管理员", "1", sys2, http.StatusForbidden, "内置管理员不可删除"},
		{"删除有记录用户", "3", sys, http.StatusConflict, "该用户名下有信息记录，不能删除"},
		{"运营管理员删 admin 账号", "2", opsOther, http.StatusForbidden, "不能管理权限高于自己的账号"},
		{"目标不存在", "999", sys, http.StatusNotFound, "用户不存在"},
	}
	for _, c := range cases {
		rec := getUUsersCall(t, h, "delete", c.id, c.u, "")
		if rec.Code != c.code || !strings.Contains(rec.Body.String(), c.msg) {
			t.Errorf("%s: code=%d body=%s, want %d 含 %q", c.name, rec.Code, rec.Body.String(), c.code, c.msg)
		}
	}
}

// TestUUsersDeleteDisabledSystemadmin 删除已停用系统管理员不再被「最后一个
// 系统管理员」守卫误拦（统计排除目标本人）；活跃超管仅剩目标时仍 409。
func TestUUsersDeleteDisabledSystemadmin(t *testing.T) {
	handle := newUUsersDB(t)
	h := newUUsers(t, handle)
	sys := &middleware.User{ID: 1, Username: "admin", Role: middleware.RoleSystemAdmin}

	// 停用 root2 后删除：内置管理员仍活跃，删除停用超管不应 409
	rec := getUUsersCall(t, h, "update", "5", sys,
		`{"display_name":"备用管理员","phone":"13800000005","status":"disabled","role":"systemadmin"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("停用 root2 应 200，得到 %d: %s", rec.Code, rec.Body.String())
	}
	rec = getUUsersCall(t, h, "delete", "5", sys, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("删除已停用系统管理员应 200，得到 %d: %s", rec.Code, rec.Body.String())
	}
	if n := getUCount(t, handle, `SELECT COUNT(*) FROM users WHERE id = 5`); n != 0 {
		t.Error("用户行应已删除")
	}

	// 活跃系统管理员仅剩目标本人时守卫仍生效：直接置内置管理员停用并新建
	// 活跃超管（绕过内置/表单校验构造边界状态）后删除应 409
	if _, err := handle.Exec(`UPDATE users SET status = 'disabled' WHERE id = 1`); err != nil {
		t.Fatalf("置内置管理员停用: %v", err)
	}
	if _, err := handle.Exec(`INSERT INTO users (id, username, password_hash, display_name, role, status)
		VALUES (6, 'root3', 'x', '临时管理员', 'systemadmin', 'active')`); err != nil {
		t.Fatalf("新建活跃系统管理员: %v", err)
	}
	rec = getUUsersCall(t, h, "delete", "6", sys, "")
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "至少需要保留一个系统管理员") {
		t.Errorf("删除唯一活跃系统管理员: code=%d body=%s, want 409", rec.Code, rec.Body.String())
	}
}
