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

// newRoRolesDB 建内存库并全量迁移，预置三个内置角色对应的用户（审计外键需要）。
func newRoRolesDB(t *testing.T) *sql.DB {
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
			(1, 'root', 'x', '系统管理员', 'systemadmin'),
			(2, 'ops', 'x', '运营管理员', 'admin'),
			(3, 'alice', 'x', '阿花', 'normal')`); err != nil {
		t.Fatalf("预置用户: %v", err)
	}
	return handle
}

// newRoRoles 构造 Roles 处理器（审计开启，便于断言 role:* 审计行）。
func newRoRoles(t *testing.T, handle *sql.DB) *Roles {
	t.Helper()
	return NewRoles(newUConfig(), handle, newMeManager(t, handle))
}

// getRoRolesCall 调用 Roles 的某个方法（key 为路径参数，可空）。
func getRoRolesCall(t *testing.T, h *Roles, fn func(http.ResponseWriter, *http.Request),
	method, target, key string, u *middleware.User, body string) *httptest.ResponseRecorder {
	t.Helper()
	var rd *strings.Reader
	if body != "" {
		rd = strings.NewReader(body)
	}
	var req *http.Request
	if rd != nil {
		req = httptest.NewRequest(method, target, rd)
	} else {
		req = httptest.NewRequest(method, target, nil)
	}
	if key != "" {
		req.SetPathValue("key", key)
	}
	if u != nil {
		req = req.WithContext(middleware.ContextWithUser(req.Context(), u))
	}
	w := httptest.NewRecorder()
	fn(w, req)
	return w
}

// newRoCreate 调用 Create 并返回 recorder。
func newRoCreate(t *testing.T, h *Roles, u *middleware.User, body string) *httptest.ResponseRecorder {
	t.Helper()
	return getRoRolesCall(t, h, h.Create, http.MethodPost, "/api/roles", "", u, body)
}

// newRoMustCreate 创建角色并断言 201。
func newRoMustCreate(t *testing.T, h *Roles, u *middleware.User, key, name string) {
	t.Helper()
	w := newRoCreate(t, h, u, `{"key":"`+key+`","name":"`+name+`"}`)
	if w.Code != http.StatusCreated {
		t.Fatalf("创建角色 %s 应 201，得到 %d: %s", key, w.Code, w.Body.String())
	}
}

// getRoRoleNames 解析 List 响应为 key → {name, grantable}（VisibleRole 形状）。
func getRoRoleNames(t *testing.T, w *httptest.ResponseRecorder) map[string]permissions.VisibleRole {
	t.Helper()
	if w.Code != http.StatusOK {
		t.Fatalf("List 应 200，得到 %d: %s", w.Code, w.Body.String())
	}
	var list []permissions.VisibleRole
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil {
		t.Fatalf("解析角色列表: %v", err)
	}
	out := map[string]permissions.VisibleRole{}
	for _, r := range list {
		out[r.Key] = r
	}
	return out
}

func newRoSys() *middleware.User {
	return &middleware.User{ID: 1, Username: "root", Role: middleware.RoleSystemAdmin}
}

func newRoOps() *middleware.User {
	return &middleware.User{ID: 2, Username: "ops", Role: middleware.RoleAdmin}
}

func newRoNormal() *middleware.User {
	return &middleware.User{ID: 3, Username: "alice", Role: middleware.RoleNormal}
}

// TestRoRolesCreateValid 创建自定义角色：201、落库 builtin=0、sort_order=MAX+1、审计。
func TestRoRolesCreateValid(t *testing.T) {
	handle := newRoRolesDB(t)
	h := newRoRoles(t, handle)

	w := newRoCreate(t, h, newRoSys(), `{"key":" reviewer ","name":" 审核员 "}`)
	if w.Code != http.StatusCreated {
		t.Fatalf("Create = %d: %s", w.Code, w.Body.String())
	}
	var resp struct {
		Key  string `json:"key"`
		Name string `json:"name"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("解析响应: %v", err)
	}
	if resp.Key != "reviewer" || resp.Name != "审核员" {
		t.Errorf("响应 = %+v, want reviewer/审核员（首尾空白应被裁剪）", resp)
	}
	var name string
	var builtin, sortOrder int
	if err := handle.QueryRow(`SELECT name, builtin, sort_order FROM roles WHERE key = 'reviewer'`).
		Scan(&name, &builtin, &sortOrder); err != nil {
		t.Fatalf("回读角色: %v", err)
	}
	if name != "审核员" || builtin != 0 || sortOrder != 3 {
		t.Errorf("落库 = %s/%d/%d, want 审核员/0/3（内置最大 sort_order=2，MAX+1=3）", name, builtin, sortOrder)
	}
	if !h.pm.RoleExists("reviewer") {
		t.Error("创建后 pm 应已 Reload，RoleExists 应为 true")
	}
	if n := getUCount(t, handle, `SELECT COUNT(*) FROM audit_logs WHERE action = 'role:create'`); n != 1 {
		t.Errorf("role:create 审计条数 = %d, want 1", n)
	}
}

// TestRoRolesCreateValidation 校验分支：key 格式、名称非空、坏 JSON、显式 sort_order。
func TestRoRolesCreateValidation(t *testing.T) {
	handle := newRoRolesDB(t)
	h := newRoRoles(t, handle)

	badKeys := []struct{ key, why string }{
		{"", "空"},
		{"   ", "纯空白裁剪后为空"},
		{"1reviewer", "须小写字母开头"},
		{"_reviewer", "须小写字母开头"},
		{"Reviewer", "不允许大写"},
		{"review-er", "不允许连字符"},
		{"review er", "不允许空格"},
		{"审核员", "须 ASCII"},
		{strings.Repeat("a", 33), "超过 32 字符"},
	}
	for _, c := range badKeys {
		w := newRoCreate(t, h, newRoSys(), `{"key":"`+c.key+`","name":"n"}`)
		if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "角色标识") {
			t.Errorf("key=%q（%s）: = %d %s, want 400 含「角色标识」", c.key, c.why, w.Code, w.Body.String())
		}
	}
	// 32 字符恰好合法
	ok32 := strings.Repeat("a", 32)
	if w := newRoCreate(t, h, newRoSys(), `{"key":"`+ok32+`","name":"三十二"}`); w.Code != http.StatusCreated {
		t.Errorf("32 字符 key 应合法，得到 %d: %s", w.Code, w.Body.String())
	}
	// 名称为空
	for _, body := range []string{`{"key":"noname","name":""}`, `{"key":"noname","name":"  "}`, `{"key":"noname"}`} {
		w := newRoCreate(t, h, newRoSys(), body)
		if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "角色名称不能为空") {
			t.Errorf("%s: = %d %s, want 400 含「角色名称不能为空」", body, w.Code, w.Body.String())
		}
	}
	// 坏 JSON / 未知字段
	if w := newRoCreate(t, h, newRoSys(), `{`); w.Code != http.StatusBadRequest {
		t.Errorf("坏 JSON = %d, want 400", w.Code)
	}
	if w := newRoCreate(t, h, newRoSys(), `{"key":"x1","name":"n","bogus":1}`); w.Code != http.StatusBadRequest {
		t.Errorf("未知字段 = %d, want 400", w.Code)
	}
	// 显式 sort_order 生效
	if w := newRoCreate(t, h, newRoSys(), `{"key":"ordered","name":"排序","sort_order":42}`); w.Code != http.StatusCreated {
		t.Fatalf("显式 sort_order 创建 = %d: %s", w.Code, w.Body.String())
	}
	if n := getRCount(t, handle, `SELECT sort_order FROM roles WHERE key = 'ordered'`); n != 42 {
		t.Errorf("显式 sort_order 落库 = %d, want 42", n)
	}
	// 失败分支不应写审计
	if n := getUCount(t, handle, `SELECT COUNT(*) FROM audit_logs WHERE action = 'role:create'`); n != 2 {
		t.Errorf("role:create 审计条数 = %d, want 2（仅两次成功创建）", n)
	}
}

// TestRoRolesCreateDuplicateKey 重复 key（自定义与内置）一律 409。
func TestRoRolesCreateDuplicateKey(t *testing.T) {
	handle := newRoRolesDB(t)
	h := newRoRoles(t, handle)

	newRoMustCreate(t, h, newRoSys(), "reviewer", "审核员")
	w := newRoCreate(t, h, newRoSys(), `{"key":"reviewer","name":"另一个审核员"}`)
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "角色标识已存在") {
		t.Errorf("重复自定义 key = %d %s, want 409", w.Code, w.Body.String())
	}
	for _, builtin := range []string{"systemadmin", "admin", "normal"} {
		w := newRoCreate(t, h, newRoSys(), `{"key":"`+builtin+`","name":"冒牌"}`)
		if w.Code != http.StatusConflict {
			t.Errorf("重复内置 key %s = %d %s, want 409", builtin, w.Code, w.Body.String())
		}
	}
	if n := getRCount(t, handle, `SELECT COUNT(*) FROM roles`); n != 4 {
		t.Errorf("角色数 = %d, want 4（3 内置 + 1 自定义）", n)
	}
}

// TestRoRolesNewRoleHasNoPermissions 新建角色不携带任何权限：deny-by-default，
// 目录里每一格都回退代码缺省（未知角色 → deny）。
func TestRoRolesNewRoleHasNoPermissions(t *testing.T) {
	handle := newRoRolesDB(t)
	h := newRoRoles(t, handle)
	newRoMustCreate(t, h, newRoSys(), "reviewer", "审核员")

	for _, mod := range permissions.Catalog {
		for _, a := range mod.Actions {
			if got := h.pm.Access("reviewer", mod.Name, a.Name); got != permissions.ValueDeny {
				t.Errorf("新角色 %s.%s = %s, want deny（deny-by-default）", mod.Name, a.Name, got)
			}
		}
	}
	// 矩阵页渲染同样全 deny
	matrix := h.pm.Matrix()
	cells, ok := matrix["reviewer"]
	if !ok {
		t.Fatal("Matrix() 应含新建角色行")
	}
	for k, v := range cells {
		if v != permissions.ValueDeny {
			t.Errorf("矩阵行 %s = %s, want deny", k, v)
		}
	}
	// 无任何矩阵行落库
	if n := getRCount(t, handle,
		`SELECT COUNT(*) FROM role_module_permissions WHERE role = 'reviewer'`); n != 0 {
		t.Errorf("新角色矩阵行数 = %d, want 0", n)
	}
}

// TestRoRolesBuiltinImmutable 内置角色不可改、不可删（403 而非 404）。
func TestRoRolesBuiltinImmutable(t *testing.T) {
	handle := newRoRolesDB(t)
	h := newRoRoles(t, handle)

	for _, key := range []string{"systemadmin", "admin", "normal"} {
		w := getRoRolesCall(t, h, h.Update, http.MethodPut, "/api/roles/"+key, key, newRoSys(),
			`{"name":"改名"}`)
		if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "内置角色不可修改") {
			t.Errorf("PUT %s = %d %s, want 403 含「内置角色不可修改」", key, w.Code, w.Body.String())
		}
		w = getRoRolesCall(t, h, h.Delete, http.MethodDelete, "/api/roles/"+key, key, newRoSys(), "")
		if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "内置角色不可删除") {
			t.Errorf("DELETE %s = %d %s, want 403 含「内置角色不可删除」", key, w.Code, w.Body.String())
		}
	}
	if n := getRCount(t, handle, `SELECT COUNT(*) FROM roles`); n != 3 {
		t.Errorf("内置角色数 = %d, want 3（未被改动）", n)
	}
	if n := getUCount(t, handle, `SELECT COUNT(*) FROM audit_logs WHERE action LIKE 'role:%'`); n != 0 {
		t.Errorf("内置角色被拒不应写审计, got %d", n)
	}
}

// TestRoRolesUpdateRename 改名/排序落库 + 审计；空名称 400；未知角色 404；缺 key 400。
func TestRoRolesUpdateRename(t *testing.T) {
	handle := newRoRolesDB(t)
	h := newRoRoles(t, handle)
	newRoMustCreate(t, h, newRoSys(), "reviewer", "审核员")

	w := getRoRolesCall(t, h, h.Update, http.MethodPut, "/api/roles/reviewer", "reviewer", newRoSys(),
		`{"name":" 高级审核员 ","sort_order":7}`)
	if w.Code != http.StatusOK {
		t.Fatalf("Update = %d: %s", w.Code, w.Body.String())
	}
	var name string
	var sortOrder int
	if err := handle.QueryRow(`SELECT name, sort_order FROM roles WHERE key = 'reviewer'`).
		Scan(&name, &sortOrder); err != nil {
		t.Fatalf("回读: %v", err)
	}
	if name != "高级审核员" || sortOrder != 7 {
		t.Errorf("落库 = %s/%d, want 高级审核员/7", name, sortOrder)
	}
	// 省略 sort_order：只改名
	w = getRoRolesCall(t, h, h.Update, http.MethodPut, "/api/roles/reviewer", "reviewer", newRoSys(),
		`{"name":"审核员"}`)
	if w.Code != http.StatusOK {
		t.Fatalf("仅改名 = %d: %s", w.Code, w.Body.String())
	}
	if n := getRCount(t, handle, `SELECT sort_order FROM roles WHERE key = 'reviewer'`); n != 7 {
		t.Errorf("未提供 sort_order 应保持 7, got %d", n)
	}
	if n := getUCount(t, handle, `SELECT COUNT(*) FROM audit_logs WHERE action = 'role:update'`); n != 2 {
		t.Errorf("role:update 审计条数 = %d, want 2", n)
	}

	if w := getRoRolesCall(t, h, h.Update, http.MethodPut, "/api/roles/reviewer", "reviewer",
		newRoSys(), `{"name":"  "}`); w.Code != http.StatusBadRequest {
		t.Errorf("空名称 = %d, want 400", w.Code)
	}
	if w := getRoRolesCall(t, h, h.Update, http.MethodPut, "/api/roles/ghost", "ghost",
		newRoSys(), `{"name":"x"}`); w.Code != http.StatusNotFound {
		t.Errorf("未知角色 = %d, want 404", w.Code)
	}
	if w := getRoRolesCall(t, h, h.Update, http.MethodPut, "/api/roles/", "",
		newRoSys(), `{"name":"x"}`); w.Code != http.StatusBadRequest {
		t.Errorf("缺 key = %d, want 400", w.Code)
	}
}

// TestRoRolesDeleteInUse 仍有用户属于该角色 → 409，角色与矩阵行均保留。
func TestRoRolesDeleteInUse(t *testing.T) {
	handle := newRoRolesDB(t)
	h := newRoRoles(t, handle)
	newRoMustCreate(t, h, newRoSys(), "reviewer", "审核员")
	if _, err := handle.Exec(
		`INSERT INTO users (id, username, password_hash, display_name, role)
		 VALUES (4, 'rev', 'x', '审核员甲', 'reviewer')`); err != nil {
		t.Fatalf("预置占用用户: %v", err)
	}

	w := getRoRolesCall(t, h, h.Delete, http.MethodDelete, "/api/roles/reviewer", "reviewer", newRoSys(), "")
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "仍有用户属于该角色") {
		t.Fatalf("被占用角色删除 = %d %s, want 409", w.Code, w.Body.String())
	}
	if !h.pm.RoleExists("reviewer") {
		t.Error("409 后角色不应被删除")
	}
}

// TestRoRolesDeleteTypePermissionsRef 类型级 permissions 键引用该角色 → 409。
func TestRoRolesDeleteTypePermissionsRef(t *testing.T) {
	handle := newRoRolesDB(t)
	h := newRoRoles(t, handle)
	newRoMustCreate(t, h, newRoSys(), "reviewer", "审核员")
	if _, err := handle.Exec(
		`INSERT INTO registry_types (id, code, name, config)
		 VALUES (1, 'demo', '引用类型', '{"permissions":{"reviewer":{"view":"own"}}}')`); err != nil {
		t.Fatalf("预置类型: %v", err)
	}

	w := getRoRolesCall(t, h, h.Delete, http.MethodDelete, "/api/roles/reviewer", "reviewer", newRoSys(), "")
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "引用类型") {
		t.Fatalf("类型权限引用删除 = %d %s, want 409 且指出类型名", w.Code, w.Body.String())
	}
	if n := getRCount(t, handle, `SELECT COUNT(*) FROM roles WHERE key = 'reviewer'`); n != 1 {
		t.Error("409 后角色不应被删除")
	}
}

// TestRoRolesDeleteWorkflowRolesRef 类型 workflow.transitions[].roles 引用该角色 → 409。
func TestRoRolesDeleteWorkflowRolesRef(t *testing.T) {
	handle := newRoRolesDB(t)
	h := newRoRoles(t, handle)
	newRoMustCreate(t, h, newRoSys(), "reviewer", "审核员")
	cfg := `{"workflow":{"states":[{"key":"draft","label":"草稿","initial":true},` +
		`{"key":"done","label":"完成","terminal":true}],` +
		`"transitions":[{"from":"draft","to":"done","roles":["reviewer"]}]}}`
	if _, err := handle.Exec(
		`INSERT INTO registry_types (id, code, name, config) VALUES (2, 'flow', '流转类型', ?)`, cfg); err != nil {
		t.Fatalf("预置类型: %v", err)
	}

	w := getRoRolesCall(t, h, h.Delete, http.MethodDelete, "/api/roles/reviewer", "reviewer", newRoSys(), "")
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "流转类型") {
		t.Fatalf("流程角色引用删除 = %d %s, want 409 且指出类型名", w.Code, w.Body.String())
	}
	if n := getRCount(t, handle, `SELECT COUNT(*) FROM roles WHERE key = 'reviewer'`); n != 1 {
		t.Error("409 后角色不应被删除")
	}
}

// TestRoRolesDeleteClean 无占用删除：角色行与矩阵行同事务清除，Reload 后 RoleExists=false。
func TestRoRolesDeleteClean(t *testing.T) {
	handle := newRoRolesDB(t)
	h := newRoRoles(t, handle)
	newRoMustCreate(t, h, newRoSys(), "reviewer", "审核员")
	if _, err := handle.Exec(`INSERT INTO role_module_permissions (role, module, action, value) VALUES
		('reviewer', 'entries', 'view', 'all'),
		('reviewer', 'entries', 'update', 'deny'),
		('reviewer', 'workflow', 'transition', 'allow')`); err != nil {
		t.Fatalf("写矩阵: %v", err)
	}
	if err := h.pm.Reload(); err != nil {
		t.Fatalf("Reload: %v", err)
	}
	if !h.pm.RoleExists("reviewer") {
		t.Fatal("前置：角色应存在")
	}

	w := getRoRolesCall(t, h, h.Delete, http.MethodDelete, "/api/roles/reviewer", "reviewer", newRoSys(), "")
	if w.Code != http.StatusOK {
		t.Fatalf("Delete = %d: %s", w.Code, w.Body.String())
	}
	if n := getRCount(t, handle, `SELECT COUNT(*) FROM roles WHERE key = 'reviewer'`); n != 0 {
		t.Error("角色行应已删除")
	}
	if n := getRCount(t, handle,
		`SELECT COUNT(*) FROM role_module_permissions WHERE role = 'reviewer'`); n != 0 {
		t.Error("角色的矩阵行应随角色同事务删除")
	}
	if h.pm.RoleExists("reviewer") {
		t.Error("Reload 后 RoleExists 应为 false")
	}
	if _, ok := h.pm.Matrix()["reviewer"]; ok {
		t.Error("Reload 后矩阵不应再含该角色行")
	}
	if n := getUCount(t, handle, `SELECT COUNT(*) FROM audit_logs WHERE action = 'role:delete'`); n != 1 {
		t.Errorf("role:delete 审计条数 = %d, want 1", n)
	}

	// 未知角色 404；缺 key 400
	if w := getRoRolesCall(t, h, h.Delete, http.MethodDelete, "/api/roles/ghost", "ghost",
		newRoSys(), ""); w.Code != http.StatusNotFound {
		t.Errorf("删除未知角色 = %d, want 404", w.Code)
	}
	if w := getRoRolesCall(t, h, h.Delete, http.MethodDelete, "/api/roles/", "",
		newRoSys(), ""); w.Code != http.StatusBadRequest {
		t.Errorf("缺 key = %d, want 400", w.Code)
	}
}

// TestRoRolesListGating 列表需 users.admin 或 perm_admin.admin 之一（systemadmin 直通）。
func TestRoRolesListGating(t *testing.T) {
	handle := newRoRolesDB(t)
	h := newRoRoles(t, handle)
	newRoMustCreate(t, h, newRoSys(), "reviewer", "审核员")

	// 种子下 normal 两个开关皆 deny → 403
	w := getRoRolesCall(t, h, h.List, http.MethodGet, "/api/roles", "", newRoNormal(), "")
	if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "没有查看角色列表的权限") {
		t.Errorf("normal 列表 = %d %s, want 403", w.Code, w.Body.String())
	}
	// 匿名（无登录态）同样 403
	if w := getRoRolesCall(t, h, h.List, http.MethodGet, "/api/roles", "", nil, ""); w.Code != http.StatusForbidden {
		t.Errorf("匿名列表 = %d, want 403", w.Code)
	}

	// admin：可见 = 自己（grantable=false）+ 可授予的 normal/reviewer；
	// systemadmin 越宽不可见（读侧收口 = 写权限镜像）
	names := getRoRoleNames(t, getRoRolesCall(t, h, h.List, http.MethodGet, "/api/roles", "", newRoOps(), ""))
	if len(names) != 3 || names["admin"].Name == "" || names["normal"].Name == "" ||
		names["reviewer"].Name != "审核员" {
		t.Errorf("admin 列表 = %v, want admin/normal/reviewer（不含 systemadmin）", names)
	}
	if _, ok := names["systemadmin"]; ok {
		t.Errorf("admin 列表不应含 systemadmin（越宽角色不可见）: %v", names)
	}
	if names["admin"].Grantable || !names["normal"].Grantable || !names["reviewer"].Grantable {
		t.Errorf("grantable 标记 = %v, want 自己 false、下级 true", names)
	}
	// systemadmin 直通：全部角色可见且全部 grantable（含自己，地板特权）
	sysList := getRoRoleNames(t, getRoRolesCall(t, h, h.List, http.MethodGet, "/api/roles", "", newRoSys(), ""))
	if len(sysList) != 4 {
		t.Errorf("systemadmin 列表数 = %d, want 4", len(sysList))
	}
	for key, r := range sysList {
		if !r.Grantable {
			t.Errorf("systemadmin 列表 %s grantable 应为 true（地板全量）, got %v", key, sysList)
		}
	}
	if w := getRoRolesCall(t, h, h.List, http.MethodGet, "/api/roles", "", newRoSys(), ""); w.Code != http.StatusOK {
		t.Errorf("systemadmin 列表 = %d, want 200", w.Code)
	}

	// 仅 perm_admin.admin（非 users.admin）→ 200
	if _, err := handle.Exec(`INSERT OR REPLACE INTO role_module_permissions (role, module, action, value)
		VALUES ('normal', 'perm_admin', 'admin', 'allow')`); err != nil {
		t.Fatalf("改矩阵: %v", err)
	}
	if err := h.pm.Reload(); err != nil {
		t.Fatalf("Reload: %v", err)
	}
	if w := getRoRolesCall(t, h, h.List, http.MethodGet, "/api/roles", "", newRoNormal(), ""); w.Code != http.StatusOK {
		t.Errorf("perm_admin.admin 持有者列表 = %d %s, want 200", w.Code, w.Body.String())
	}

	// 仅 users.admin（非 perm_admin.admin）→ 200
	if _, err := handle.Exec(`UPDATE role_module_permissions SET value = 'deny'
		WHERE role = 'normal' AND module = 'perm_admin' AND action = 'admin'`); err != nil {
		t.Fatalf("改矩阵: %v", err)
	}
	if _, err := handle.Exec(`INSERT OR REPLACE INTO role_module_permissions (role, module, action, value)
		VALUES ('normal', 'users', 'admin', 'allow')`); err != nil {
		t.Fatalf("改矩阵: %v", err)
	}
	if err := h.pm.Reload(); err != nil {
		t.Fatalf("Reload: %v", err)
	}
	if w := getRoRolesCall(t, h, h.List, http.MethodGet, "/api/roles", "", newRoNormal(), ""); w.Code != http.StatusOK {
		t.Errorf("users.admin 持有者列表 = %d %s, want 200", w.Code, w.Body.String())
	}
}

// TestRoTypeConfigReferencesRole 引用判定单元行为：permissions 键 / transitions.roles。
func TestRoTypeConfigReferencesRole(t *testing.T) {
	cases := []struct {
		name, cfg, role string
		want            bool
	}{
		{"空配置", "", "reviewer", false},
		{"空对象", "{}", "reviewer", false},
		{"非法 JSON", "not json", "reviewer", false},
		{"permissions 键命中", `{"permissions":{"reviewer":{"view":"own"}}}`, "reviewer", true},
		{"permissions 键未命中", `{"permissions":{"normal":{"view":"own"}}}`, "reviewer", false},
		{"transitions.roles 命中", `{"workflow":{"states":[],"transitions":[` +
			`{"from":"a","to":"b","roles":["admin","reviewer"]}]}}`, "reviewer", true},
		{"transitions.roles 未命中", `{"workflow":{"states":[],"transitions":[` +
			`{"from":"a","to":"b","roles":["admin"]}]}}`, "reviewer", false},
		{"无 workflow 键", `{"extra":1}`, "reviewer", false},
	}
	for _, c := range cases {
		if got := typeConfigReferencesRole(c.cfg, c.role); got != c.want {
			t.Errorf("%s: typeConfigReferencesRole(%q, %q) = %v, want %v",
				c.name, c.cfg, c.role, got, c.want)
		}
	}
}

// TestRoRolesManageGate 非 systemadmin 只能管理自己可授予的角色
// （CanGrantRole 门禁，与读侧可见性同源）：改名/删除越宽角色 403；
// 自己所属的内置角色走门禁 403（先于「内置角色不可修改」）；
// 可授予的下级角色改名/删除正常放行。
func TestRoRolesManageGate(t *testing.T) {
	handle := newRoRolesDB(t)
	h := newRoRoles(t, handle)
	newRoMustCreate(t, h, newRoOps(), "reviewer", "审核员")
	// 越宽角色：持有 admin 没有的 system.admin
	if _, err := handle.Exec(`INSERT INTO roles (key, name, builtin, sort_order)
		VALUES ('supervisor', '超级审核', 0, 9)`); err != nil {
		t.Fatalf("建越宽角色: %v", err)
	}
	if _, err := handle.Exec(`INSERT INTO role_module_permissions (role, module, action, value)
		VALUES ('supervisor', 'system', 'admin', 'allow')`); err != nil {
		t.Fatalf("写矩阵: %v", err)
	}
	if err := h.pm.Reload(); err != nil {
		t.Fatalf("Reload: %v", err)
	}
	ops := newRoOps()

	// 改名越宽角色 → 403 无权管理
	w := getRoRolesCall(t, h, h.Update, http.MethodPut, "/api/roles/supervisor", "supervisor",
		ops, `{"name":"改名"}`)
	if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "无权管理该角色") {
		t.Errorf("改名越宽角色 = %d %s, want 403 含「无权管理该角色」", w.Code, w.Body.String())
	}
	// 删除越宽角色 → 403 无权管理
	w = getRoRolesCall(t, h, h.Delete, http.MethodDelete, "/api/roles/supervisor", "supervisor",
		ops, "")
	if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "无权管理该角色") {
		t.Errorf("删除越宽角色 = %d %s, want 403 含「无权管理该角色」", w.Code, w.Body.String())
	}
	// 改名自己所属的内置角色 → CanGrantRole(自己,自己)=false，门禁先于内置检查
	w = getRoRolesCall(t, h, h.Update, http.MethodPut, "/api/roles/admin", "admin",
		ops, `{"name":"改名"}`)
	if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "无权管理该角色") {
		t.Errorf("改名自己所属角色 = %d %s, want 403 含「无权管理该角色」", w.Code, w.Body.String())
	}
	// 失败分支不写审计（基线已有 1 条 role:create）
	if n := getUCount(t, handle, `SELECT COUNT(*) FROM audit_logs WHERE action LIKE 'role:%'`); n != 1 {
		t.Errorf("被拒请求不应写审计, got %d, want 1（仅 role:create）", n)
	}
	// 可授予的下级角色（reviewer 全 deny，admin 严格更宽）改名/删除放行
	w = getRoRolesCall(t, h, h.Update, http.MethodPut, "/api/roles/reviewer", "reviewer",
		ops, `{"name":"审核员甲"}`)
	if w.Code != http.StatusOK {
		t.Errorf("改名下级角色 = %d %s, want 200", w.Code, w.Body.String())
	}
	w = getRoRolesCall(t, h, h.Delete, http.MethodDelete, "/api/roles/reviewer", "reviewer",
		ops, "")
	if w.Code != http.StatusOK {
		t.Errorf("删除下级角色 = %d %s, want 200", w.Code, w.Body.String())
	}
	if n := getUCount(t, handle, `SELECT COUNT(*) FROM audit_logs WHERE action LIKE 'role:%'`); n != 3 {
		t.Errorf("role:* 审计条数 = %d, want 3（1 创建 + 1 改名 + 1 删除）", n)
	}
}
