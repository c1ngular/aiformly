package api

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/c1ngular/aiformly/internal/middleware"
)

// ========== 工作流 fixture（复用 newEEntriesDB 种子，追加流转类型） ==========

// workflowConfigJSON 标准三态配置：draft → submitted → approved（终态+锁定）。
const workflowConfigJSON = `{"workflow":{"states":[
	{"key":"draft","label":"草稿","initial":true},
	{"key":"submitted","label":"已提交"},
	{"key":"approved","label":"已通过","terminal":true,"locked":true}],
	"transitions":[
	{"from":"draft","to":"submitted","roles":["normal","admin"]},
	{"from":"submitted","to":"approved","roles":["admin"]}]}}`

// newWFixture 在 newEEntriesDB 之上追加：
//   - 类型 7 flow（workflow 配置 + text 字段），类型 8 flowlate（同配置，供编辑护栏用例）；
//   - 记录 e9(用户1,t7,draft)、e10(用户2,t7,approved)。
func newWFixture(t *testing.T) (*sql.DB, *Entries, *Registry, *middleware.User, *middleware.User, *middleware.User) {
	t.Helper()
	handle := newEEntriesDB(t)
	seed := []string{
		`INSERT INTO registry_types (id, code, name, enabled, config) VALUES
			(7, 'flow', '流转类型', 1, '` + workflowConfigJSON + `'),
			(8, 'flowlate', '流转类型二', 1, '` + workflowConfigJSON + `')`,
		`INSERT INTO fields (id, registry_type_id, key, name, field_type, config, sort_order, enabled) VALUES
			(14, 7, 'title', '标题', 'text', '{}', 0, 1),
			(15, 8, 'title', '标题', 'text', '{}', 0, 1)`,
		`INSERT INTO entries (id, registry_type_id, created_by, updated_by, state) VALUES
			(9, 7, 1, 1, 'draft'),
			(10, 7, 2, 2, 'approved')`,
	}
	for _, s := range seed {
		if _, err := handle.Exec(s); err != nil {
			t.Fatalf("预置工作流数据: %v", err)
		}
	}
	eh := newEEntries(t, handle)
	rh := newRRegistry(t, handle, newRRegistryManager(t, handle))
	normal1 := &middleware.User{ID: 1, Username: "alice", DisplayName: "阿花", Role: "normal"}
	normal2 := &middleware.User{ID: 2, Username: "bob", DisplayName: "阿伟", Role: "normal"}
	// sysadmin 借用已有用户行（流转会写 updated_by，FK 必须存在）
	sysadmin := &middleware.User{ID: 3, Username: "carol", DisplayName: "超管", Role: "systemadmin"}
	return handle, eh, rh, normal1, normal2, sysadmin
}

// newWTransition 调用 Transition 并返回 recorder（由用例自行断言状态码）。
func newWTransition(eh *Entries, u *middleware.User, entryID int64, to string) *httptest.ResponseRecorder {
	t := httptest.NewRecorder()
	req := newEReq(u, http.MethodPost, "/api/entries/x/transition", `{"to":"`+to+`"}`)
	req.SetPathValue("id", itoa64(entryID))
	eh.Transition(t, req)
	return t
}

func itoa64(n int64) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		b[i] = '-'
	}
	return string(b[i:])
}

func TestWTransitionHappyPath(t *testing.T) {
	_, eh, _, normal1, _, _ := newWFixture(t)
	rec := newWTransition(eh, normal1, 9, "submitted")
	getECheck(t, rec, http.StatusOK, "normal 提交")
	// 状态与 updated_by 已更新
	handle := eh.handle
	var state string
	var updatedBy int64
	if err := handle.QueryRow(`SELECT state, updated_by FROM entries WHERE id = 9`).
		Scan(&state, &updatedBy); err != nil {
		t.Fatal(err)
	}
	if state != "submitted" || updatedBy != 1 {
		t.Fatalf("state=%q updated_by=%d", state, updatedBy)
	}
}

func TestWTransitionForbidden(t *testing.T) {
	_, eh, _, _, normal2, _ := newWFixture(t)
	// 无此流转（normal 不能直接批准）
	getECheck(t, newWTransition(eh, normal2, 9, "approved"), http.StatusForbidden, "normal 越级批准")
	// 目标状态不存在
	getECheck(t, newWTransition(eh, normal2, 9, "ghost"), http.StatusBadRequest, "无效目标状态")
	// 终态不可再流转（记录属主，view 作用域 all 可见）
	getECheck(t, newWTransition(eh, normal2, 10, "draft"), http.StatusBadRequest, "终态再流转")
	// 未启用工作流的类型
	getECheck(t, newWTransition(eh, normal2, 1, "draft"), http.StatusBadRequest, "未启用工作流")
}

func TestWTransitionViewDeny(t *testing.T) {
	_, eh, _, _, _, _ := newWFixture(t)
	denyUser := &middleware.User{ID: 1, Username: "alice", Role: "normal"}
	// 类型 2 对 normal view=deny：看不到的记录谈不上流转（e4 属类型 2，无 workflow）
	rec := newWTransition(eh, denyUser, 4, "draft")
	getECheck(t, rec, http.StatusForbidden, "view deny")
}

func TestWTransitionMatrixGate(t *testing.T) {
	handle, _, _, normal1, _, sysadmin := newWFixture(t)
	// 矩阵 normal 行 workflow.transition = deny → 总闸拦下
	// （0025 已种子该行 allow，此处改为 UPDATE 覆盖）
	if _, err := handle.Exec(`UPDATE role_module_permissions SET value = 'deny'
		WHERE role = 'normal' AND module = 'workflow' AND action = 'transition'`); err != nil {
		t.Fatal(err)
	}
	eh := newEEntries(t, handle)
	getECheck(t, newWTransition(eh, normal1, 9, "submitted"), http.StatusForbidden, "矩阵总闸 deny")
	// systemadmin 地板不受矩阵影响
	getECheck(t, newWTransition(eh, sysadmin, 9, "submitted"), http.StatusOK, "systemadmin 直通")
}

func TestWCreateSetsInitialState(t *testing.T) {
	_, eh, _, normal1, _, _ := newWFixture(t)
	req := newEReq(normal1, http.MethodPost, "/api/registry-types/7/entries", `{"values":{"14":"新记录"}}`)
	req.SetPathValue("id", "7")
	rec := httptest.NewRecorder()
	eh.Create(rec, req)
	getECheck(t, rec, http.StatusOK, "创建流转类型记录")
	var resp newECreateResp
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	var state string
	if err := eh.handle.QueryRow(`SELECT state FROM entries WHERE id = ?`, resp.ID).Scan(&state); err != nil {
		t.Fatal(err)
	}
	if state != "draft" {
		t.Fatalf("新记录应落在初始状态 draft, got %q", state)
	}
}

func TestWLockedBlocksUpdateDelete(t *testing.T) {
	_, eh, _, normal1, normal2, sysadmin := newWFixture(t)
	// e10 处于 approved（locked）：属主编辑/删除被锁
	req := newEReq(normal2, http.MethodPut, "/api/entries/10", `{"values":{}}`)
	req.SetPathValue("id", "10")
	rec := httptest.NewRecorder()
	eh.Update(rec, req)
	getECheck(t, rec, http.StatusForbidden, "locked 编辑")
	req = newEReq(normal2, http.MethodDelete, "/api/entries/10", "")
	req.SetPathValue("id", "10")
	rec = httptest.NewRecorder()
	eh.Delete(rec, req)
	getECheck(t, rec, http.StatusForbidden, "locked 删除")
	// systemadmin 地板不受 locked 限制
	req = newEReq(sysadmin, http.MethodPut, "/api/entries/10", `{"values":{}}`)
	req.SetPathValue("id", "10")
	rec = httptest.NewRecorder()
	eh.Update(rec, req)
	getECheck(t, rec, http.StatusOK, "systemadmin 编辑 locked")
	// 非锁定记录（e9 draft，属主 normal1）编辑正常
	req = newEReq(normal1, http.MethodPut, "/api/entries/9", `{"values":{}}`)
	req.SetPathValue("id", "9")
	rec = httptest.NewRecorder()
	eh.Update(rec, req)
	getECheck(t, rec, http.StatusOK, "draft 编辑")
}

func TestWListStateFilter(t *testing.T) {
	_, eh, _, normal1, _, _ := newWFixture(t)
	resp := getEList(t, eh, normal1, "7", "?state=draft")
	if resp.Total != 1 || len(resp.Items) != 1 || resp.Items[0].ID != 9 {
		t.Fatalf("state=draft 应只命中 e9: %+v", resp.Items)
	}
	// 非法状态 → 400
	req := newEReq(normal1, http.MethodGet, "/api/registry-types/7/entries?state=bogus", "")
	req.SetPathValue("id", "7")
	rec := httptest.NewRecorder()
	eh.List(rec, req)
	getECheck(t, rec, http.StatusBadRequest, "非法状态筛选")
	// 未启用 workflow 的类型忽略 state 参数（兼容旧客户端）
	resp = getEList(t, eh, normal1, "1", "?state=draft")
	if resp.Total != 3 {
		t.Fatalf("无 workflow 类型应忽略 state 参数: total=%d", resp.Total)
	}
}

func TestWBatchDeleteRejectsLocked(t *testing.T) {
	handle, _, _, _, _, sysadmin := newWFixture(t)
	ex := newEExport(t, handle)
	admin := &middleware.User{ID: 8, Username: "op", DisplayName: "运营", Role: "admin"}
	call := func(u *middleware.User, want int, ctx string) {
		req := newEReq(u, http.MethodPost, "/api/registry-types/7/entries/batch-delete",
			`{"ids":[9,10]}`)
		req.SetPathValue("id", "7")
		rec := httptest.NewRecorder()
		ex.BatchDelete(rec, req)
		getECheck(t, rec, want, ctx)
	}
	// e10 处于 locked 状态（approved）：admin（delete=all）整批拒绝
	call(admin, http.StatusForbidden, "批量删除 locked")
	// systemadmin 地板不受限，两条一起删
	call(sysadmin, http.StatusOK, "systemadmin 批量删除")
	var n int
	if err := handle.QueryRow(`SELECT COUNT(*) FROM entries WHERE id IN (9, 10)`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("应已删除 2 条, 剩 %d", n)
	}
}

func TestWRegistryWorkflowEndpoint(t *testing.T) {
	_, _, rh, normal1, _, _ := newWFixture(t)
	adminUser := &middleware.User{ID: 8, Username: "op", DisplayName: "运营", Role: "admin"}

	fetch := func(u *middleware.User) map[string]any {
		req := newEReq(u, http.MethodGet, "/api/registry-types/7/workflow", "")
		req.SetPathValue("id", "7")
		rec := httptest.NewRecorder()
		rh.Workflow(rec, req)
		getECheck(t, rec, http.StatusOK, "GET workflow")
		var m map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil {
			t.Fatal(err)
		}
		return m
	}
	allowedOf := func(m map[string]any, from, to string) bool {
		ts := m["transitions"].([]any)
		for _, raw := range ts {
			tr := raw.(map[string]any)
			if tr["from"] == from && tr["to"] == to {
				return tr["allowed"].(bool)
			}
		}
		t.Fatalf("缺少流转 %s→%s", from, to)
		return false
	}
	nm := fetch(normal1)
	if !allowedOf(nm, "draft", "submitted") || allowedOf(nm, "submitted", "approved") {
		t.Fatalf("normal allowed 计算错误: %v", nm["transitions"])
	}
	am := fetch(adminUser)
	if !allowedOf(am, "draft", "submitted") || !allowedOf(am, "submitted", "approved") {
		t.Fatalf("admin allowed 计算错误: %v", am["transitions"])
	}
	// 未启用 workflow 的类型 404
	req := newEReq(normal1, http.MethodGet, "/api/registry-types/1/workflow", "")
	req.SetPathValue("id", "1")
	rec := httptest.NewRecorder()
	rh.Workflow(rec, req)
	getECheck(t, rec, http.StatusNotFound, "未启用 workflow 404")
}

func TestWRegistryUpdateGuardrail(t *testing.T) {
	_, _, rh, _, _, _ := newWFixture(t)
	sysadmin := &middleware.User{ID: 3, Username: "carol", Role: "systemadmin"}
	// 类型 7 删除仍有记录停留的状态 approved（e10 在 approved）→ 409
	body := `{"name":"流转类型","workflow":{"states":[
		{"key":"draft","label":"草稿","initial":true},
		{"key":"submitted","label":"已提交"}],
		"transitions":[{"from":"draft","to":"submitted","roles":["normal","admin"]}]}}`
	req := newEReq(sysadmin, http.MethodPut, "/api/registry-types/7", body)
	req.SetPathValue("id", "7")
	rec := httptest.NewRecorder()
	rh.Update(rec, req)
	getECheck(t, rec, http.StatusConflict, "删除有记录状态")
	if !strings.Contains(rec.Body.String(), "approved") {
		t.Fatalf("409 文案应指出状态 key: %s", rec.Body.String())
	}

	// 类型 8 无记录 → 可整删 workflow 键（null = 停用）
	req = newEReq(sysadmin, http.MethodPut, "/api/registry-types/8",
		`{"name":"流转类型二","workflow":null}`)
	req.SetPathValue("id", "8")
	rec = httptest.NewRecorder()
	rh.Update(rec, req)
	getECheck(t, rec, http.StatusOK, "停用 workflow")
	var cfg string
	if err := rh.handle.QueryRow(
		`SELECT config FROM registry_types WHERE id = 8`).Scan(&cfg); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(cfg, "workflow") {
		t.Fatalf("workflow 键应被删除: %s", cfg)
	}

	// 非法配置（无初始状态）→ 400
	req = newEReq(sysadmin, http.MethodPut, "/api/registry-types/8",
		`{"name":"流转类型二","workflow":{"states":[{"key":"a","label":"甲"}],"transitions":[]}}`)
	req.SetPathValue("id", "8")
	rec = httptest.NewRecorder()
	rh.Update(rec, req)
	getECheck(t, rec, http.StatusBadRequest, "非法 workflow 配置")
}

func TestWPermissionsCatalogEntry(t *testing.T) {
	handle, _, _, _, _, _ := newWFixture(t)
	pm := newMeManager(t, handle)
	// 矩阵目录含 workflow.transition；种子缺省 admin/normal=allow（总闸放行，
	// 细粒度在类型级 roles），systemadmin 地板 allow
	for role, want := range map[string]string{
		"admin": "allow", "normal": "allow", "systemadmin": "allow",
	} {
		if got := pm.Access(role, "workflow", "transition"); got != want {
			t.Fatalf("%s 的 workflow.transition 应为 %s, got %s", role, want, got)
		}
	}
}
