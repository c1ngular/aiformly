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

// archiveWorkflowJSON 三态工作流，流转白名单含自建角色 reviewer（审核员）。
const archiveWorkflowJSON = `{"workflow":{"states":[
	{"key":"draft","label":"草稿","initial":true},
	{"key":"submitted","label":"已提交"},
	{"key":"approved","label":"已通过","terminal":true,"locked":true}],
	"transitions":[
	{"from":"draft","to":"submitted","roles":["normal","admin","reviewer"]},
	{"from":"submitted","to":"approved","roles":["admin","reviewer"]}]}}`

// newArFixture 在 newEEntriesDB 之上追加归档生命周期场景：
//   - 自建角色 reviewer（审核员）：entries.view=all、create/update/delete=deny、
//     export=allow、workflow.transition=allow；
//   - 类型 7 flow（启用，含工作流）、8 flowarch（归档，含工作流）、
//     9 offtype（停用）、10 archtype（归档，无工作流）；
//   - 记录 e9(t7,draft) e10(t8,draft) e11(t9) e12(t10)，均属用户 1。
func newArFixture(t *testing.T) (*sql.DB, *Entries, *Registry) {
	t.Helper()
	handle := newEEntriesDB(t)
	seed := []string{
		`INSERT INTO roles (key, name, builtin, sort_order) VALUES ('reviewer', '审核员', 0, 3)`,
		`INSERT INTO role_module_permissions (role, module, action, value) VALUES
			('reviewer', 'entries', 'view', 'all'),
			('reviewer', 'entries', 'create', 'deny'),
			('reviewer', 'entries', 'update', 'deny'),
			('reviewer', 'entries', 'delete', 'deny'),
			('reviewer', 'entries', 'export', 'allow'),
			('reviewer', 'workflow', 'transition', 'allow')`,
		`INSERT INTO registry_types (id, code, name, enabled, archived, config) VALUES
			(7, 'flow', '流转类型', 1, 0, '` + archiveWorkflowJSON + `'),
			(8, 'flowarch', '归档流转类型', 0, 1, '` + archiveWorkflowJSON + `'),
			(9, 'offtype', '停用类型', 0, 0, ''),
			(10, 'archtype', '归档类型', 0, 1, '')`,
		`INSERT INTO fields (id, registry_type_id, key, name, field_type, required, unique_flag, option_set_id, config, sort_order, enabled) VALUES
			(14, 7, 'title', '标题', 'text', 0, 0, NULL, '{}', 0, 1),
			(15, 8, 'title', '标题', 'text', 0, 0, NULL, '{}', 0, 1),
			(16, 9, 'title', '标题', 'text', 0, 0, NULL, '{}', 0, 1),
			(17, 10, 'title', '标题', 'text', 0, 0, NULL, '{}', 0, 1)`,
		`INSERT INTO entries (id, registry_type_id, created_by, updated_by, state) VALUES
			(9, 7, 1, 1, 'draft'),
			(10, 8, 1, 1, 'draft'),
			(11, 9, 1, 1, ''),
			(12, 10, 1, 1, '')`,
	}
	for _, s := range seed {
		if _, err := handle.Exec(s); err != nil {
			t.Fatalf("预置归档场景: %v: %s", err, s)
		}
	}
	return handle, newEEntries(t, handle), newRRegistry(t, handle, newRRegistryManager(t, handle))
}

func newArNormal() *middleware.User {
	return &middleware.User{ID: 1, Username: "alice", DisplayName: "阿花", Role: middleware.RoleNormal}
}

func newArSys() *middleware.User {
	return &middleware.User{ID: 1, Username: "alice", DisplayName: "阿花", Role: middleware.RoleSystemAdmin}
}

func newArReviewer() *middleware.User {
	return &middleware.User{ID: 1, Username: "alice", DisplayName: "阿花", Role: "reviewer"}
}

// newArCreateEntry 调用 Entries.Create。
func newArCreateEntry(h *Entries, u *middleware.User, typeID string, body string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	req := newEReq(u, http.MethodPost, "/api/registry-types/"+typeID+"/entries", body)
	req.SetPathValue("id", typeID)
	h.Create(rec, req)
	return rec
}

// newArCallEntry 调用 Entries 的 Get/Update/Delete。
func newArCallEntry(h *Entries, fn func(http.ResponseWriter, *http.Request), u *middleware.User,
	method string, entryID int64, body string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	req := newEReq(u, method, "/api/entries/"+itoa64(entryID), body)
	req.SetPathValue("id", itoa64(entryID))
	fn(rec, req)
	return rec
}

// TestArArchivedBlocksWrites 归档（enabled=0,archived=1）：create/update/delete 全拒，
// view 仍放行；停用（enabled=0,archived=0）只拒 create。
func TestArArchivedBlocksWrites(t *testing.T) {
	handle, eh, _ := newArFixture(t)
	normal := newArNormal()

	// 归档类型：写操作全 403
	getECheck(t, newArCreateEntry(eh, normal, "10", `{"values":{"17":"新记录"}}`),
		http.StatusForbidden, "归档类型填报")
	getECheck(t, newArCallEntry(eh, eh.Update, normal, http.MethodPut, 12, `{"values":{"17":"改"}}`),
		http.StatusForbidden, "归档类型编辑")
	getECheck(t, newArCallEntry(eh, eh.Delete, normal, http.MethodDelete, 12, ""),
		http.StatusForbidden, "归档类型删除")
	// 归档类型的历史数据仍可读
	getECheck(t, newArCallEntry(eh, eh.Get, normal, http.MethodGet, 12, ""),
		http.StatusOK, "归档类型查看")

	// 停用类型：仅禁新增，历史数据仍可改可删
	getECheck(t, newArCreateEntry(eh, normal, "9", `{"values":{"16":"新记录"}}`),
		http.StatusForbidden, "停用类型填报")
	getECheck(t, newArCallEntry(eh, eh.Update, normal, http.MethodPut, 11, `{"values":{"16":"改"}}`),
		http.StatusOK, "停用类型编辑")
	getECheck(t, newArCallEntry(eh, eh.Delete, normal, http.MethodDelete, 11, ""),
		http.StatusOK, "停用类型删除")

	// 归档类型上的工作流流转同样被拒（policy.IsArchived，而非 update 作用域）
	getECheck(t, newArCallEntry(eh, eh.Transition, normal, http.MethodPost, 10, `{"to":"submitted"}`),
		http.StatusForbidden, "归档类型流转")
	if state := getRText(t, handle, `SELECT state FROM entries WHERE id = 10`); state != "draft" {
		t.Errorf("被拒流转不应改状态, got %q", state)
	}
}

// TestArSystemAdminExemptFromLifecycle systemadmin 为代码地板，不受停用/归档限制——
// 含工作流流转：Transition 的归档判定与 policy.EntryScopeForType 及
// Registry.Workflow 的 allowed 计算口径必须一致，否则前端会显示必然 403 的按钮。
func TestArSystemAdminExemptFromLifecycle(t *testing.T) {
	handle, eh, _ := newArFixture(t)
	sys := newArSys()

	getECheck(t, newArCreateEntry(eh, sys, "10", `{"values":{"17":"补录"}}`),
		http.StatusOK, "systemadmin 归档类型填报")
	getECheck(t, newArCreateEntry(eh, sys, "9", `{"values":{"16":"补录"}}`),
		http.StatusOK, "systemadmin 停用类型填报")
	getECheck(t, newArCallEntry(eh, eh.Update, sys, http.MethodPut, 12, `{"values":{"17":"改"}}`),
		http.StatusOK, "systemadmin 归档类型编辑")
	getECheck(t, newArCallEntry(eh, eh.Delete, sys, http.MethodDelete, 12, ""),
		http.StatusOK, "systemadmin 归档类型删除")
	if n := getRCount(t, handle, `SELECT COUNT(*) FROM entries WHERE id = 12`); n != 0 {
		t.Error("systemadmin 删除归档类型记录应生效")
	}
	// 归档类型上的流转对 systemadmin 同样放行（地板不受生命周期限制）
	getECheck(t, newArCallEntry(eh, eh.Transition, sys, http.MethodPost, 10, `{"to":"submitted"}`),
		http.StatusOK, "systemadmin 归档类型流转")
	if state := getRText(t, handle, `SELECT state FROM entries WHERE id = 10`); state != "submitted" {
		t.Errorf("systemadmin 流转应生效, state = %q", state)
	}
}

// TestArReviewerCanTransition 审核员回归：entries.update=deny 的角色必须仍能流转
// 非归档类型；只有归档类型才因 policy.IsArchived 被拒。
//
// 若把「update 作用域 = deny」当作归档的代理判定，审核员会在任何类型上都被误拒
// ——正是自定义角色要表达的核心场景。
func TestArReviewerCanTransition(t *testing.T) {
	handle, eh, rh := newArFixture(t)
	reviewer := newArReviewer()

	// 前置：审核员确实没有编辑权（update=deny），也不是 systemadmin
	getECheck(t, newArCallEntry(eh, eh.Update, reviewer, http.MethodPut, 9, `{"values":{"14":"改"}}`),
		http.StatusForbidden, "审核员编辑应被拒（update=deny）")
	getECheck(t, newArCreateEntry(eh, reviewer, "7", `{"values":{"14":"新"}}`),
		http.StatusForbidden, "审核员填报应被拒（create=deny）")

	// 非归档类型：流转成功（这是回归的核心断言）
	rec := newArCallEntry(eh, eh.Transition, reviewer, http.MethodPost, 9, `{"to":"submitted"}`)
	getECheck(t, rec, http.StatusOK, "审核员在普通类型上流转")
	if state := getRText(t, handle, `SELECT state FROM entries WHERE id = 9`); state != "submitted" {
		t.Errorf("流转后 state = %q, want submitted", state)
	}
	// 二次流转（submitted → approved，roles 含 reviewer）
	getECheck(t, newArCallEntry(eh, eh.Transition, reviewer, http.MethodPost, 9, `{"to":"approved"}`),
		http.StatusOK, "审核员二次流转")

	// 归档类型：403，且状态不变
	rec = newArCallEntry(eh, eh.Transition, reviewer, http.MethodPost, 10, `{"to":"submitted"}`)
	getECheck(t, rec, http.StatusForbidden, "审核员在归档类型上流转")
	if !strings.Contains(rec.Body.String(), "已归档") {
		t.Errorf("403 文案应指出归档: %s", rec.Body.String())
	}
	if state := getRText(t, handle, `SELECT state FROM entries WHERE id = 10`); state != "draft" {
		t.Errorf("被拒流转不应改状态, got %q", state)
	}

	// 流转白名单之外的流转仍被拒（细粒度由类型级 roles 控制）
	getECheck(t, newArCallEntry(eh, eh.Transition, reviewer, http.MethodPost, 10, `{"to":"ghost"}`),
		http.StatusForbidden, "归档优先于目标状态校验")

	// GET /api/registry-types/{id}/workflow 的 allowed 与服务端判定一致：
	// 非归档类型为 true，归档类型为 false（避免前端渲染必然 403 的按钮）
	newArAllowed := func(typeID string) bool {
		w := httptest.NewRecorder()
		req := newEReq(reviewer, http.MethodGet, "/api/registry-types/"+typeID+"/workflow", "")
		req.SetPathValue("id", typeID)
		rh.Workflow(w, req)
		getECheck(t, w, http.StatusOK, "GET workflow")
		var m struct {
			Transitions []struct {
				From    string `json:"from"`
				To      string `json:"to"`
				Allowed bool   `json:"allowed"`
			} `json:"transitions"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &m); err != nil {
			t.Fatalf("解析 workflow 响应: %v", err)
		}
		for _, tr := range m.Transitions {
			if tr.From == "draft" && tr.To == "submitted" {
				return tr.Allowed
			}
		}
		t.Fatalf("缺少 draft→submitted 流转")
		return false
	}
	if !newArAllowed("7") {
		t.Error("非归档类型上审核员的 allowed 应为 true")
	}
	if newArAllowed("8") {
		t.Error("归档类型上审核员的 allowed 应为 false")
	}
}
