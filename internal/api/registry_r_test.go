package api

import (
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/c1ngular/aiformly/internal/config"
	"github.com/c1ngular/aiformly/internal/db"
	"github.com/c1ngular/aiformly/internal/fields"
	"github.com/c1ngular/aiformly/internal/middleware"
	"github.com/c1ngular/aiformly/internal/permissions"
	"github.com/c1ngular/aiformly/migrations"

	_ "modernc.org/sqlite"
)

// ---------- 共享辅助（registry/fields/options 三个测试文件共用） ----------

// getRCall 调用任意 handler 方法并返回响应记录器。
// id 为路径参数（可空）；u 为 nil 时不注入登录态；body 为 JSON 请求体（可空）。
func getRCall(t *testing.T, fn func(http.ResponseWriter, *http.Request), method, target, id string, u *middleware.User, body string) *httptest.ResponseRecorder {
	t.Helper()
	var rd io.Reader
	if body != "" {
		rd = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, target, rd)
	if id != "" {
		req.SetPathValue("id", id)
	}
	if u != nil {
		req = req.WithContext(middleware.ContextWithUser(req.Context(), u))
	}
	w := rec(t)
	fn(w, req)
	return w
}

// getRCount 查询单值整数（COUNT/标量整数列）。
func getRCount(t *testing.T, handle *sql.DB, query string, args ...any) int {
	t.Helper()
	var n int
	if err := handle.QueryRow(query, args...).Scan(&n); err != nil {
		t.Fatalf("查询 %s: %v", query, err)
	}
	return n
}

// getRText 查询单值文本列。
func getRText(t *testing.T, handle *sql.DB, query string, args ...any) string {
	t.Helper()
	var s string
	if err := handle.QueryRow(query, args...).Scan(&s); err != nil {
		t.Fatalf("查询 %s: %v", query, err)
	}
	return s
}

// ---------- Registry 测试 ----------

// newRRegistryDB 建内存库并全量迁移，预置类型管理场景：
// 类型 1 alpha（启用，config 空，含 1 字段 1 记录）、2 beta（启用，normal view
// deny 类型级覆盖）、3 gamma（停用）、4 delta（启用，含非 permissions 扩展键）。
func newRRegistryDB(t *testing.T) *sql.DB {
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
		`INSERT INTO users (id, username, password_hash, display_name) VALUES (1, 'alice', 'x', '阿花')`,
		`INSERT INTO registry_types (id, code, name, description, sort_order, enabled, config) VALUES
			(1, 'alpha', '类型一', '第一个', 0, 1, ''),
			(2, 'beta', '类型二', '', 1, 1, '{"permissions":{"normal":{"view":"deny"}}}'),
			(3, 'gamma', '类型三', '', 2, 0, ''),
			(4, 'delta', '类型四', '', 3, 1, '{"extra_key":42}')`,
		`INSERT INTO fields (id, registry_type_id, key, name, field_type) VALUES (1, 1, 'name', '姓名', 'text')`,
		`INSERT INTO entries (id, registry_type_id, created_by, updated_by) VALUES (1, 1, 1, 1)`,
	}
	for _, s := range seed {
		if _, err := handle.Exec(s); err != nil {
			t.Fatalf("预置数据: %v: %s", err, s)
		}
	}
	return handle
}

// newRRegistryManager 加载权限矩阵（迁移种子缺省即可用）。
func newRRegistryManager(t *testing.T, handle *sql.DB) *permissions.Manager {
	t.Helper()
	pm, err := permissions.NewManager(handle)
	if err != nil {
		t.Fatalf("加载权限矩阵: %v", err)
	}
	return pm
}

// newRRegistry 构造 Registry 处理器（审计关闭）。
func newRRegistry(t *testing.T, handle *sql.DB, pm *permissions.Manager) *Registry {
	t.Helper()
	return NewRegistry(&config.Config{}, handle, pm)
}

// getRRegistryList 以指定用户调 List 并解析类型数组。
func getRRegistryList(t *testing.T, h *Registry, u *middleware.User) []RegistryType {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/api/registry-types", nil)
	if u != nil {
		req = req.WithContext(middleware.ContextWithUser(req.Context(), u))
	}
	w := rec(t)
	h.List(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("List 应 200，得到 %d: %s", w.Code, w.Body.String())
	}
	var list []RegistryType
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil {
		t.Fatalf("解析响应: %v", err)
	}
	return list
}

// getRTypeIDs 提取类型 ID 列表（断言用）。
func getRTypeIDs(list []RegistryType) []int64 {
	out := make([]int64, 0, len(list))
	for _, ty := range list {
		out = append(out, ty.ID)
	}
	return out
}

// TestRRegistryListSystemAdmin 系统管理员为类型管理视角：返回全部类型
// （含停用与 deny 覆盖），按 sort_order 排序，fields_count/config 正确。
func TestRRegistryListSystemAdmin(t *testing.T) {
	handle := newRRegistryDB(t)
	h := newRRegistry(t, handle, newRRegistryManager(t, handle))
	list := getRRegistryList(t, h, &middleware.User{ID: 1, Role: middleware.RoleSystemAdmin})
	if len(list) != 4 {
		t.Fatalf("系统管理员可见类型数 = %d, want 4", len(list))
	}
	if got := getRTypeIDs(list); got[0] != 1 || got[1] != 2 || got[2] != 3 || got[3] != 4 {
		t.Errorf("类型顺序 = %v, want [1 2 3 4]", got)
	}
	if !list[0].Enabled || list[2].Enabled {
		t.Errorf("enabled = %v/%v, want true/false", list[0].Enabled, list[2].Enabled)
	}
	if list[0].FieldsCount != 1 || list[1].FieldsCount != 0 {
		t.Errorf("fields_count = %d/%d, want 1/0", list[0].FieldsCount, list[1].FieldsCount)
	}
	if string(list[0].Config) != "{}" {
		t.Errorf("空 config 应输出 {}, got %s", list[0].Config)
	}
	if string(list[3].Config) != `{"extra_key":42}` {
		t.Errorf("扩展 config 应原样透传, got %s", list[3].Config)
	}
}

// TestRRegistryListNormal 普通用户：停用类型与 normal view deny 覆盖类型剔除。
func TestRRegistryListNormal(t *testing.T) {
	handle := newRRegistryDB(t)
	h := newRRegistry(t, handle, newRRegistryManager(t, handle))
	list := getRRegistryList(t, h, &middleware.User{ID: 1, Role: middleware.RoleNormal})
	got := getRTypeIDs(list)
	if len(got) != 2 || got[0] != 1 || got[1] != 4 {
		t.Fatalf("普通用户可见类型 = %v, want [1 4]（beta deny、gamma 停用剔除）", got)
	}
}

// TestRRegistryListAdminMatrix 矩阵种子下 admin 的 type_admin 为 deny：
// 非管理视角，停用类型剔除；beta（启用且无 admin 覆盖）对 admin 可见。
func TestRRegistryListAdminMatrix(t *testing.T) {
	handle := newRRegistryDB(t)
	h := newRRegistry(t, handle, newRRegistryManager(t, handle))
	list := getRRegistryList(t, h, &middleware.User{ID: 1, Role: middleware.RoleAdmin})
	got := getRTypeIDs(list)
	if len(got) != 3 || got[0] != 1 || got[1] != 2 || got[2] != 4 {
		t.Fatalf("admin 可见类型 = %v, want [1 2 4]（gamma 停用剔除）", got)
	}
}

// TestRRegistryListAdminWithTypeAdmin 矩阵授予 admin type_admin 后：
// admin 进入管理视角，停用类型同样返回。
func TestRRegistryListAdminWithTypeAdmin(t *testing.T) {
	handle := newRRegistryDB(t)
	if _, err := handle.Exec(`INSERT OR REPLACE INTO role_module_permissions (role, module, action, value)
		VALUES ('admin', 'type_admin', 'admin', 'allow')`); err != nil {
		t.Fatalf("改矩阵: %v", err)
	}
	h := newRRegistry(t, handle, newRRegistryManager(t, handle))
	list := getRRegistryList(t, h, &middleware.User{ID: 1, Role: middleware.RoleAdmin})
	if got := getRTypeIDs(list); len(got) != 4 {
		t.Fatalf("授予 type_admin 后 admin 可见类型 = %v, want 4 个（含停用）", got)
	}
}

// TestRRegistryCreate 创建类型：落库、sort_order 自动 MAX+1、enabled 默认开、
// permissions 合入 config。
func TestRRegistryCreate(t *testing.T) {
	handle := newRRegistryDB(t)
	h := newRRegistry(t, handle, newRRegistryManager(t, handle))
	sys := &middleware.User{ID: 1, Role: middleware.RoleSystemAdmin}

	body := `{"code":"news","name":"新闻","description":"动态","permissions":{"normal":{"view":"own"}}}`
	w := getRCall(t, h.Create, http.MethodPost, "/api/registry-types", "", sys, body)
	if w.Code != http.StatusOK {
		t.Fatalf("Create = %d: %s", w.Code, w.Body.String())
	}
	var created RegistryType
	if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil {
		t.Fatalf("解析响应: %v", err)
	}
	if created.ID == 0 || created.Code != "news" || created.Name != "新闻" || !created.Enabled {
		t.Errorf("响应 = %+v, want id>0/news/新闻/enabled", created)
	}
	if created.SortOrder != 4 {
		t.Errorf("sort_order = %d, want 4（MAX+1）", created.SortOrder)
	}
	cfg := getRText(t, handle, `SELECT config FROM registry_types WHERE id = ?`, created.ID)
	if !strings.Contains(cfg, `"view":"own"`) {
		t.Errorf("permissions 未合入 config: %s", cfg)
	}
}

// TestRRegistryCreateExplicitFlags 显式 sort_order 与 enabled=false 落库生效。
func TestRRegistryCreateExplicitFlags(t *testing.T) {
	handle := newRRegistryDB(t)
	h := newRRegistry(t, handle, newRRegistryManager(t, handle))
	sys := &middleware.User{ID: 1, Role: middleware.RoleSystemAdmin}

	w := getRCall(t, h.Create, http.MethodPost, "/api/registry-types", "", sys,
		`{"code":"zz","name":"末尾","sort_order":99,"enabled":false}`)
	if w.Code != http.StatusOK {
		t.Fatalf("Create = %d: %s", w.Code, w.Body.String())
	}
	var created RegistryType
	if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil {
		t.Fatalf("解析响应: %v", err)
	}
	if created.SortOrder != 99 || created.Enabled {
		t.Errorf("sort_order/enabled = %d/%v, want 99/false", created.SortOrder, created.Enabled)
	}
	if enabled := getRCount(t, handle, `SELECT enabled FROM registry_types WHERE code = 'zz'`); enabled != 0 {
		t.Errorf("enabled 落库 = %d, want 0", enabled)
	}
}

// TestRRegistryCreateErrors 校验分支：空 code/name、非法 permissions、
// 重复 code 409、坏 JSON 400。
func TestRRegistryCreateErrors(t *testing.T) {
	handle := newRRegistryDB(t)
	h := newRRegistry(t, handle, newRRegistryManager(t, handle))
	sys := &middleware.User{ID: 1, Role: middleware.RoleSystemAdmin}
	cases := []struct {
		name     string
		body     string
		wantCode int
		wantMsg  string
	}{
		{"空编码", `{"code":"  ","name":"n"}`, 400, "编码和名称"},
		{"空名称", `{"code":"c1","name":""}`, 400, "编码和名称"},
		{"未定义角色", `{"code":"c2","name":"n","permissions":{"guest":{"view":"deny"}}}`, 400, "未定义的角色"},
		{"非法取值", `{"code":"c3","name":"n","permissions":{"normal":{"view":"wtf"}}}`, 400, "取值"},
		{"重复编码", `{"code":"alpha","name":"重名"}`, 409, "已存在"},
		{"坏JSON", `{`, 400, "请求体格式错误"},
	}
	for _, c := range cases {
		w := getRCall(t, h.Create, http.MethodPost, "/api/registry-types", "", sys, c.body)
		if w.Code != c.wantCode || !strings.Contains(w.Body.String(), c.wantMsg) {
			t.Errorf("%s: = %d %s, want %d 含 %q", c.name, w.Code, w.Body.String(), c.wantCode, c.wantMsg)
		}
	}
}

// TestRRegistryUpdate 更新基本字段并落库；404/空名称/非法 ID 分支。
func TestRRegistryUpdate(t *testing.T) {
	handle := newRRegistryDB(t)
	h := newRRegistry(t, handle, newRRegistryManager(t, handle))
	sys := &middleware.User{ID: 1, Role: middleware.RoleSystemAdmin}

	body := `{"name":"类型三改","description":"已启用","sort_order":9,"enabled":true}`
	w := getRCall(t, h.Update, http.MethodPut, "/api/registry-types/{id}", "3", sys, body)
	if w.Code != http.StatusOK {
		t.Fatalf("Update = %d: %s", w.Code, w.Body.String())
	}
	var name string
	var order, enabled int
	if err := handle.QueryRow(`SELECT name, sort_order, enabled FROM registry_types WHERE id = 3`).
		Scan(&name, &order, &enabled); err != nil {
		t.Fatalf("回读: %v", err)
	}
	if name != "类型三改" || order != 9 || enabled != 1 {
		t.Errorf("落库 = %s/%d/%d, want 类型三改/9/1", name, order, enabled)
	}

	if w := getRCall(t, h.Update, http.MethodPut, "/api/registry-types/{id}", "999", sys, `{"name":"x"}`); w.Code != http.StatusNotFound {
		t.Errorf("更新不存在类型 = %d, want 404", w.Code)
	}
	if w := getRCall(t, h.Update, http.MethodPut, "/api/registry-types/{id}", "3", sys, `{"name":"  "}`); w.Code != http.StatusBadRequest {
		t.Errorf("空名称 = %d, want 400", w.Code)
	}
	if w := getRCall(t, h.Update, http.MethodPut, "/api/registry-types/{id}", "abc", sys, `{"name":"x"}`); w.Code != http.StatusBadRequest {
		t.Errorf("非法 ID = %d, want 400", w.Code)
	}
}

// TestRRegistryUpdatePermissions permissions 语义：未提供保持存量；空对象拒绝、
// 显式 clear_permissions 才清除；提供新值整体替换（非合并）；非法值 400 且不落库。
func TestRRegistryUpdatePermissions(t *testing.T) {
	handle := newRRegistryDB(t)
	h := newRRegistry(t, handle, newRRegistryManager(t, handle))
	sys := &middleware.User{ID: 1, Role: middleware.RoleSystemAdmin}

	// 未提供 permissions：存量 deny 覆盖保持
	w := getRCall(t, h.Update, http.MethodPut, "/api/registry-types/{id}", "2", sys, `{"name":"beta2"}`)
	if w.Code != http.StatusOK {
		t.Fatalf("Update = %d: %s", w.Code, w.Body.String())
	}
	if cfg := getRText(t, handle, `SELECT config FROM registry_types WHERE id = 2`); !strings.Contains(cfg, `"deny"`) {
		t.Errorf("未提供 permissions 应保持存量覆盖: %s", cfg)
	}

	// 空对象：拒绝（会静默清空该类型全部权限覆盖），且存量不变
	w = getRCall(t, h.Update, http.MethodPut, "/api/registry-types/{id}", "2", sys,
		`{"name":"beta2","enabled":true,"permissions":{}}`)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("空 permissions 应 400（清空须显式确认）, got %d: %s", w.Code, w.Body.String())
	}
	if cfg := getRText(t, handle, `SELECT config FROM registry_types WHERE id = 2`); !strings.Contains(cfg, `"deny"`) {
		t.Errorf("被拒绝的清空不应改写 config: %s", cfg)
	}

	// clear_permissions 与非空 permissions 同时提交：意图矛盾，400
	w = getRCall(t, h.Update, http.MethodPut, "/api/registry-types/{id}", "2", sys,
		`{"name":"beta2","enabled":true,"clear_permissions":true,"permissions":{"admin":{"view":"own"}}}`)
	if w.Code != http.StatusBadRequest {
		t.Errorf("clear_permissions + 非空 permissions = %d, want 400", w.Code)
	}

	// 显式 clear_permissions：清除类型覆盖，normal 恢复矩阵 all → List 可见 beta
	w = getRCall(t, h.Update, http.MethodPut, "/api/registry-types/{id}", "2", sys,
		`{"name":"beta2","enabled":true,"clear_permissions":true}`)
	if w.Code != http.StatusOK {
		t.Fatalf("Update = %d: %s", w.Code, w.Body.String())
	}
	if cfg := getRText(t, handle, `SELECT config FROM registry_types WHERE id = 2`); cfg != "{}" {
		t.Errorf("clear_permissions 应清空覆盖: %s", cfg)
	}
	list := getRRegistryList(t, h, &middleware.User{ID: 1, Role: middleware.RoleNormal})
	if got := getRTypeIDs(list); len(got) != 3 || got[1] != 2 {
		t.Fatalf("清除覆盖后 normal 可见类型 = %v, want [1 2 4]", got)
	}

	// 提供新值：整体替换而非合并
	w = getRCall(t, h.Update, http.MethodPut, "/api/registry-types/{id}", "2", sys,
		`{"name":"beta2","enabled":true,"permissions":{"admin":{"view":"own"}}}`)
	if w.Code != http.StatusOK {
		t.Fatalf("Update = %d: %s", w.Code, w.Body.String())
	}
	cfg := getRText(t, handle, `SELECT config FROM registry_types WHERE id = 2`)
	if !strings.Contains(cfg, `"own"`) || strings.Contains(cfg, "normal") {
		t.Errorf("permissions 应整体替换: %s", cfg)
	}

	// 非法取值：400 且存量不变
	w = getRCall(t, h.Update, http.MethodPut, "/api/registry-types/{id}", "2", sys,
		`{"name":"beta2","enabled":true,"permissions":{"admin":{"view":"bogus"}}}`)
	if w.Code != http.StatusBadRequest {
		t.Errorf("非法 permissions = %d, want 400", w.Code)
	}
	if cfg := getRText(t, handle, `SELECT config FROM registry_types WHERE id = 2`); !strings.Contains(cfg, `"own"`) {
		t.Errorf("校验失败不应改写 config: %s", cfg)
	}
}

// TestRRegistryUpdateOmittedEnabled Update 省略 enabled：保持数据库现值
// （部分更新语义，启用/停用类型均不因省略而被改动）。
func TestRRegistryUpdateOmittedEnabled(t *testing.T) {
	handle := newRRegistryDB(t)
	h := newRRegistry(t, handle, newRRegistryManager(t, handle))
	sys := &middleware.User{ID: 1, Role: middleware.RoleSystemAdmin}

	// 启用类型（2 beta）：省略 enabled 保持启用
	w := getRCall(t, h.Update, http.MethodPut, "/api/registry-types/{id}", "2", sys,
		`{"name":"beta3","description":"改","sort_order":8}`)
	if w.Code != http.StatusOK {
		t.Fatalf("Update 启用类型 = %d: %s", w.Code, w.Body.String())
	}
	if enabled := getRCount(t, handle, `SELECT enabled FROM registry_types WHERE id = 2`); enabled != 1 {
		t.Errorf("省略 enabled 启用类型应保持 1, got %d", enabled)
	}

	// 停用类型（3 gamma）：省略 enabled 保持停用
	w = getRCall(t, h.Update, http.MethodPut, "/api/registry-types/{id}", "3", sys, `{"name":"gamma2"}`)
	if w.Code != http.StatusOK {
		t.Fatalf("Update 停用类型 = %d: %s", w.Code, w.Body.String())
	}
	if enabled := getRCount(t, handle, `SELECT enabled FROM registry_types WHERE id = 3`); enabled != 0 {
		t.Errorf("省略 enabled 停用类型应保持 0, got %d", enabled)
	}
}

// TestRRegistryDelete 删除：有记录 409 保护；空类型删除成功；404/400 分支。
func TestRRegistryDelete(t *testing.T) {
	handle := newRRegistryDB(t)
	h := newRRegistry(t, handle, newRRegistryManager(t, handle))
	sys := &middleware.User{ID: 1, Role: middleware.RoleSystemAdmin}

	if w := getRCall(t, h.Delete, http.MethodDelete, "/api/registry-types/{id}", "1", sys, ""); w.Code != http.StatusConflict {
		t.Errorf("有记录类型删除 = %d %s, want 409", w.Code, w.Body.String())
	}
	if n := getRCount(t, handle, `SELECT COUNT(*) FROM registry_types WHERE id = 1`); n != 1 {
		t.Error("409 后类型不应被删除")
	}
	if w := getRCall(t, h.Delete, http.MethodDelete, "/api/registry-types/{id}", "4", sys, ""); w.Code != http.StatusOK {
		t.Fatalf("删除空类型 = %d: %s, want 200", w.Code, w.Body.String())
	}
	if n := getRCount(t, handle, `SELECT COUNT(*) FROM registry_types WHERE id = 4`); n != 0 {
		t.Error("类型应已删除")
	}
	if w := getRCall(t, h.Delete, http.MethodDelete, "/api/registry-types/{id}", "999", sys, ""); w.Code != http.StatusNotFound {
		t.Errorf("删除不存在类型 = %d, want 404", w.Code)
	}
	if w := getRCall(t, h.Delete, http.MethodDelete, "/api/registry-types/{id}", "x", sys, ""); w.Code != http.StatusBadRequest {
		t.Errorf("非法 ID = %d, want 400", w.Code)
	}
}

// TestRRegistryDeleteDropsUniqueIndex 删除类型时同步清理字段唯一索引，
// 不留孤儿索引（字段行随 CASCADE 删除，索引不会）。
func TestRRegistryDeleteDropsUniqueIndex(t *testing.T) {
	handle := newRRegistryDB(t)
	h := newRRegistry(t, handle, newRRegistryManager(t, handle))
	sys := &middleware.User{ID: 1, Role: middleware.RoleSystemAdmin}
	seed := []string{
		`INSERT INTO registry_types (id, code, name) VALUES (9, 'uniq', '唯一类型')`,
		`INSERT INTO fields (id, registry_type_id, key, name, field_type, unique_flag)
			VALUES (9, 9, 'mail', '邮箱', 'email', 1)`,
		fields.CreateUniqueIndexSQL(9, "email"),
	}
	for _, s := range seed {
		if _, err := handle.Exec(s); err != nil {
			t.Fatalf("预置: %v: %s", err, s)
		}
	}
	if n := getRCount(t, handle, `SELECT COUNT(*) FROM sqlite_master WHERE type='index' AND name='idx_ev_uniq_9'`); n != 1 {
		t.Fatal("前置：唯一索引应存在")
	}
	w := getRCall(t, h.Delete, http.MethodDelete, "/api/registry-types/{id}", "9", sys, "")
	if w.Code != http.StatusOK {
		t.Fatalf("删除 = %d: %s", w.Code, w.Body.String())
	}
	if n := getRCount(t, handle, `SELECT COUNT(*) FROM sqlite_master WHERE type='index' AND name='idx_ev_uniq_9'`); n != 0 {
		t.Error("唯一索引应随类型删除被清理")
	}
	if n := getRCount(t, handle, `SELECT COUNT(*) FROM fields WHERE id = 9`); n != 0 {
		t.Error("字段应随类型级联删除")
	}
}

// TestRRegistryTypeConfigOrDefault config 缺失/空串回退 "{}"，有值原样返回。
func TestRRegistryTypeConfigOrDefault(t *testing.T) {
	handle := newRRegistryDB(t)
	h := newRRegistry(t, handle, newRRegistryManager(t, handle))
	if got := h.typeConfigOrDefault(1); got != "{}" {
		t.Errorf("空 config = %s, want {}", got)
	}
	if got := h.typeConfigOrDefault(4); got != `{"extra_key":42}` {
		t.Errorf("有值 config = %s, want 原样透传", got)
	}
	if got := h.typeConfigOrDefault(999); got != "{}" {
		t.Errorf("不存在类型 = %s, want {}", got)
	}
}

// TestRRegistryArchivedConflict 归档是停用的强化态：enabled 与 archived 同时为真
// 语义矛盾，创建与更新都须 400（且不落库）。
func TestRRegistryArchivedConflict(t *testing.T) {
	handle := newRRegistryDB(t)
	h := newRRegistry(t, handle, newRRegistryManager(t, handle))
	sys := &middleware.User{ID: 1, Role: middleware.RoleSystemAdmin}

	w := getRCall(t, h.Create, http.MethodPost, "/api/registry-types", "", sys,
		`{"code":"both","name":"矛盾类型","enabled":true,"archived":true}`)
	if w.Code != http.StatusBadRequest ||
		!strings.Contains(w.Body.String(), "启用与归档不能同时开启") {
		t.Errorf("创建 enabled+archived = %d %s, want 400", w.Code, w.Body.String())
	}
	if n := getRCount(t, handle, `SELECT COUNT(*) FROM registry_types WHERE code = 'both'`); n != 0 {
		t.Error("400 后类型不应落库")
	}

	// 存量启用类型（1 alpha）提交 archived=true → 400，存量不变
	w = getRCall(t, h.Update, http.MethodPut, "/api/registry-types/{id}", "1", sys,
		`{"name":"类型一","archived":true}`)
	if w.Code != http.StatusBadRequest ||
		!strings.Contains(w.Body.String(), "启用与归档不能同时开启") {
		t.Errorf("更新 enabled+archived = %d %s, want 400", w.Code, w.Body.String())
	}
	if n := getRCount(t, handle, `SELECT archived FROM registry_types WHERE id = 1`); n != 0 {
		t.Errorf("400 后 archived 应保持 0, got %d", n)
	}

	// 存量归档类型（先建一个）提交 enabled=true → 400
	if _, err := handle.Exec(
		`INSERT INTO registry_types (id, code, name, enabled, archived) VALUES (9, 'arch', '归档类型', 0, 1)`); err != nil {
		t.Fatalf("预置归档类型: %v", err)
	}
	w = getRCall(t, h.Update, http.MethodPut, "/api/registry-types/{id}", "9", sys,
		`{"name":"归档类型","enabled":true}`)
	if w.Code != http.StatusBadRequest {
		t.Errorf("归档类型改启用 = %d %s, want 400", w.Code, w.Body.String())
	}
	if n := getRCount(t, handle, `SELECT archived FROM registry_types WHERE id = 9`); n != 1 {
		t.Errorf("400 后 archived 应保持 1, got %d", n)
	}
}

// TestRRegistryArchivedRoundTrip archived 在创建与更新两条路径都可写，
// 且未提供时保持存量（部分更新语义）。
func TestRRegistryArchivedRoundTrip(t *testing.T) {
	handle := newRRegistryDB(t)
	h := newRRegistry(t, handle, newRRegistryManager(t, handle))
	sys := &middleware.User{ID: 1, Role: middleware.RoleSystemAdmin}

	w := getRCall(t, h.Create, http.MethodPost, "/api/registry-types", "", sys,
		`{"code":"arch2","name":"新建归档","enabled":false,"archived":true}`)
	if w.Code != http.StatusOK {
		t.Fatalf("创建归档类型 = %d: %s", w.Code, w.Body.String())
	}
	var created RegistryType
	if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil {
		t.Fatalf("解析响应: %v", err)
	}
	if created.Enabled {
		t.Errorf("enabled 应为 false, got %+v", created)
	}
	if n := getRCount(t, handle, `SELECT archived FROM registry_types WHERE id = ?`, created.ID); n != 1 {
		t.Errorf("创建时 archived 落库 = %d, want 1", n)
	}

	// 更新：archived 可写回 false
	w = getRCall(t, h.Update, http.MethodPut, "/api/registry-types/{id}",
		strconv.FormatInt(created.ID, 10), sys, `{"name":"新建归档","archived":false}`)
	if w.Code != http.StatusOK {
		t.Fatalf("取消归档 = %d: %s", w.Code, w.Body.String())
	}
	if n := getRCount(t, handle, `SELECT archived FROM registry_types WHERE id = ?`, created.ID); n != 0 {
		t.Errorf("取消归档后 archived = %d, want 0", n)
	}

	// 更新：未提供 archived → 保持存量
	if _, err := handle.Exec(
		`UPDATE registry_types SET archived = 1, enabled = 0 WHERE id = ?`, created.ID); err != nil {
		t.Fatalf("预置归档: %v", err)
	}
	w = getRCall(t, h.Update, http.MethodPut, "/api/registry-types/{id}",
		strconv.FormatInt(created.ID, 10), sys, `{"name":"新建归档改"}`)
	if w.Code != http.StatusOK {
		t.Fatalf("仅改名 = %d: %s", w.Code, w.Body.String())
	}
	if n := getRCount(t, handle, `SELECT archived FROM registry_types WHERE id = ?`, created.ID); n != 1 {
		t.Errorf("未提供 archived 应保持 1, got %d", n)
	}
}

// TestRRegistryListExcludesArchivedForNonManager 非类型管理视角：归档类型与停用
// 类型一样不进菜单（历史数据仍可经搜索/统计访问），管理视角则全部返回。
func TestRRegistryListExcludesArchivedForNonManager(t *testing.T) {
	handle := newRRegistryDB(t)
	if _, err := handle.Exec(
		`INSERT INTO registry_types (id, code, name, enabled, archived) VALUES (9, 'arch', '归档类型', 0, 1)`); err != nil {
		t.Fatalf("预置归档类型: %v", err)
	}
	h := newRRegistry(t, handle, newRRegistryManager(t, handle))

	normal := getRRegistryList(t, h, &middleware.User{ID: 1, Role: middleware.RoleNormal})
	if got := getRTypeIDs(normal); len(got) != 2 || got[0] != 1 || got[1] != 4 {
		t.Errorf("普通用户可见类型 = %v, want [1 4]（停用与归档类型均剔除）", got)
	}
	sys := getRRegistryList(t, h, &middleware.User{ID: 1, Role: middleware.RoleSystemAdmin})
	if got := getRTypeIDs(sys); len(got) != 5 {
		t.Errorf("管理视角应返回全部 5 个类型（含停用与归档）, got %v", got)
	}
}

// TestRRegistryTypeOverrideEscalation 类型级权限覆盖必须做授权校验：
// 类型覆盖优先于模块矩阵，不校验即等于允许 type_admin 持有者把自己的作用域
// 从 own 放宽到 all（配置能力隐含数据面提权）。
func TestRRegistryTypeOverrideEscalation(t *testing.T) {
	handle := newRRegistryDB(t)
	// 调用者（admin）：type_admin.admin=allow，但模块级 entries.view=own
	if _, err := handle.Exec(`INSERT OR REPLACE INTO role_module_permissions (role, module, action, value)
		VALUES ('admin', 'type_admin', 'admin', 'allow'),
		       ('admin', 'entries', 'view', 'own')`); err != nil {
		t.Fatalf("改矩阵: %v", err)
	}
	h := newRRegistry(t, handle, newRRegistryManager(t, handle))
	caller := &middleware.User{ID: 1, Role: middleware.RoleAdmin}

	// 越权：把自身作用域 own 放宽到 all → 400
	w := getRCall(t, h.Update, http.MethodPut, "/api/registry-types/{id}", "1", caller,
		`{"name":"类型一","permissions":{"admin":{"view":"all"}}}`)
	if w.Code != http.StatusBadRequest ||
		!strings.Contains(w.Body.String(), "不能授予自己没有的权限") {
		t.Errorf("越权覆盖 = %d %s, want 400", w.Code, w.Body.String())
	}
	if cfg := getRText(t, handle, `SELECT config FROM registry_types WHERE id = 1`); strings.Contains(cfg, "all") {
		t.Errorf("校验失败不应改写 config: %s", cfg)
	}
	// 创建路径同样校验
	w = getRCall(t, h.Create, http.MethodPost, "/api/registry-types", "", caller,
		`{"code":"esc","name":"提权类型","permissions":{"admin":{"view":"all"}}}`)
	if w.Code != http.StatusBadRequest {
		t.Errorf("创建路径越权覆盖 = %d %s, want 400", w.Code, w.Body.String())
	}

	// 自身权限范围内（own）→ 200 并落库
	w = getRCall(t, h.Update, http.MethodPut, "/api/registry-types/{id}", "1", caller,
		`{"name":"类型一","permissions":{"admin":{"view":"own"}}}`)
	if w.Code != http.StatusOK {
		t.Fatalf("范围内覆盖 = %d: %s", w.Code, w.Body.String())
	}
	if cfg := getRText(t, handle, `SELECT config FROM registry_types WHERE id = 1`); !strings.Contains(cfg, `"own"`) {
		t.Errorf("覆盖应落库: %s", cfg)
	}
	// 收窄到 deny 恒被覆盖 → 允许
	if w := getRCall(t, h.Update, http.MethodPut, "/api/registry-types/{id}", "1", caller,
		`{"name":"类型一","permissions":{"admin":{"view":"deny"}}}`); w.Code != http.StatusOK {
		t.Errorf("收窄覆盖 = %d %s, want 200", w.Code, w.Body.String())
	}
	// systemadmin 地板不校验
	if w := getRCall(t, h.Update, http.MethodPut, "/api/registry-types/{id}", "1",
		&middleware.User{ID: 1, Role: middleware.RoleSystemAdmin},
		`{"name":"类型一","permissions":{"admin":{"view":"all"}}}`); w.Code != http.StatusOK {
		t.Errorf("systemadmin 覆盖 = %d %s, want 200", w.Code, w.Body.String())
	}
}

// TestRRegistryTypeOverrideEffectiveValue 类型覆盖的授权基准必须是调用者的
// **生效值**（类型覆盖 > 模块矩阵），且提交结果不得让调用者自身变宽：
// 模块级 all、类型级 own 的调用者，既不能显式把自己放宽回 all，也不能靠
// 「省略自己的角色 / 清空整键」让类型级收窄消失（整体替换语义）。
func TestRRegistryTypeOverrideEffectiveValue(t *testing.T) {
	handle := newRRegistryDB(t)
	// admin：type_admin.admin=allow、模块级 entries.view=all；类型 1 上已有
	// admin 的类型级收窄 view=own（生效值 = own）
	if _, err := handle.Exec(`INSERT OR REPLACE INTO role_module_permissions (role, module, action, value)
		VALUES ('admin', 'type_admin', 'admin', 'allow'),
		       ('admin', 'entries', 'view', 'all')`); err != nil {
		t.Fatalf("改矩阵: %v", err)
	}
	if _, err := handle.Exec(
		`UPDATE registry_types SET config = '{"permissions":{"admin":{"view":"own"}}}' WHERE id = 1`); err != nil {
		t.Fatalf("预置类型级收窄: %v", err)
	}
	h := newRRegistry(t, handle, newRRegistryManager(t, handle))
	caller := &middleware.User{ID: 1, Role: middleware.RoleAdmin}

	// 1. 显式把自己从 own 放宽到 all：按模块矩阵（all）会放行，按生效值（own）必须拒绝
	w := getRCall(t, h.Update, http.MethodPut, "/api/registry-types/{id}", "1", caller,
		`{"name":"类型一","permissions":{"admin":{"view":"all"}}}`)
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "不能授予自己没有的权限") {
		t.Errorf("按生效值校验 = %d %s, want 400", w.Code, w.Body.String())
	}
	if cfg := getRText(t, handle, `SELECT config FROM registry_types WHERE id = 1`); !strings.Contains(cfg, `"own"`) {
		t.Errorf("被拒提交不应改写 config: %s", cfg)
	}

	// 2. 省略自己的角色：整体替换会删掉 admin 的收窄 → 自身变宽，403
	w = getRCall(t, h.Update, http.MethodPut, "/api/registry-types/{id}", "1", caller,
		`{"name":"类型一","permissions":{"normal":{"view":"own"}}}`)
	if w.Code != http.StatusForbidden ||
		!strings.Contains(w.Body.String(), "会使你自己的 view 从 own 变为 all") {
		t.Errorf("省略自身角色 = %d %s, want 403", w.Code, w.Body.String())
	}

	// 3. 显式清空同样让自己变宽 → 403
	w = getRCall(t, h.Update, http.MethodPut, "/api/registry-types/{id}", "1", caller,
		`{"name":"类型一","clear_permissions":true}`)
	if w.Code != http.StatusForbidden {
		t.Errorf("清空致自身变宽 = %d %s, want 403", w.Code, w.Body.String())
	}
	if cfg := getRText(t, handle, `SELECT config FROM registry_types WHERE id = 1`); !strings.Contains(cfg, `"own"`) {
		t.Errorf("被拒提交不应改写 config: %s", cfg)
	}

	// 4. 维持 own（不变宽）→ 允许
	w = getRCall(t, h.Update, http.MethodPut, "/api/registry-types/{id}", "1", caller,
		`{"name":"类型一","permissions":{"admin":{"view":"own"}}}`)
	if w.Code != http.StatusOK {
		t.Errorf("维持自身收窄 = %d %s, want 200", w.Code, w.Body.String())
	}
}
