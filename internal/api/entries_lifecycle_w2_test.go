package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/c1ngular/aiformly/internal/config"
	"github.com/c1ngular/aiformly/internal/middleware"
)

// TestW2EntriesDisabledTypeLifecycle 停用类型（enabled=0）：不再接受新填报
// （create → 403），历史数据仍可编辑与删除（与 policy 口径一致）。
func TestW2EntriesDisabledTypeLifecycle(t *testing.T) {
	handle := newEEntriesDB(t)
	h := newEEntries(t, handle)
	u1 := &middleware.User{ID: 1, Role: middleware.RoleNormal}

	if _, err := handle.Exec(`UPDATE registry_types SET enabled = 0 WHERE id = 1`); err != nil {
		t.Fatal(err)
	}

	// 停用后新建 → 403
	var before int
	if err := handle.QueryRow(`SELECT COUNT(*) FROM entries`).Scan(&before); err != nil {
		t.Fatal(err)
	}
	rec := getECreate(t, h, u1, "1", `{"values":{"5":"新填报"}}`)
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "没有填报该类型信息数据的权限") {
		t.Fatalf("停用类型新建应 403，得到 %d: %s", rec.Code, rec.Body.String())
	}
	var after int
	if err := handle.QueryRow(`SELECT COUNT(*) FROM entries`).Scan(&after); err != nil {
		t.Fatal(err)
	}
	if after != before {
		t.Errorf("403 后记录数应不变, before=%d after=%d", before, after)
	}

	// 历史数据仍可编辑（记录 1 为用户 1 创建）
	getECheck(t, getEUpdate(t, h, u1, "1", `{"values":{"5":"停用后修改"}}`),
		http.StatusOK, "停用类型编辑历史记录")
	var v string
	if err := handle.QueryRow(`SELECT value FROM entry_values WHERE entry_id = 1 AND field_id = 5`).
		Scan(&v); err != nil || v != "停用后修改" {
		t.Errorf("停用类型历史可编辑: %q/%v", v, err)
	}
}

// TestW2EntriesArchivedTypeLifecycle 归档类型（archived=1）：历史只读——
// 编辑/删除/流转一律 403（视图与导出不受影响）。
func TestW2EntriesArchivedTypeLifecycle(t *testing.T) {
	handle := newEEntriesDB(t)
	h := newEEntries(t, handle)
	u1 := &middleware.User{ID: 1, Role: middleware.RoleNormal}

	if _, err := handle.Exec(`UPDATE registry_types SET archived = 1 WHERE id = 1`); err != nil {
		t.Fatal(err)
	}

	// 编辑 → 403
	rec := getEUpdate(t, h, u1, "1", `{"values":{"5":"归档后修改"}}`)
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "没有执行此操作的权限") {
		t.Fatalf("归档类型编辑应 403，得到 %d: %s", rec.Code, rec.Body.String())
	}
	// 删除 → 403
	rec = getEDelete(t, h, u1, "1")
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "没有执行此操作的权限") {
		t.Fatalf("归档类型删除应 403，得到 %d: %s", rec.Code, rec.Body.String())
	}
	// 记录仍完整保留
	if n := getUCount(t, handle, `SELECT COUNT(*) FROM entries WHERE id = 1`); n != 1 {
		t.Error("归档类型记录不应被删除")
	}
	// 查看/搜索不受归档影响
	req := newEReq(u1, http.MethodGet, "/api/entries/1", "")
	req.SetPathValue("id", "1")
	rec = httptest.NewRecorder()
	h.Get(rec, req)
	getECheck(t, rec, http.StatusOK, "归档类型查看")
}

// TestW2EntriesTransitionArchivedAndAudit 流转护栏与审计：归档类型流转 403
// （流转属写操作，用 IsArchived 显式判定）；开启审计后流转写 entry:transition。
func TestW2EntriesTransitionArchivedAndAudit(t *testing.T) {
	handle, _, _, normal1, _, _ := newWFixture(t)
	cfg := &config.Config{}
	cfg.Audit = config.AuditConfig{Enabled: true, RecordDataChanges: true}
	eh := NewEntries(cfg, handle, newMeManager(t, handle))

	// 归档类型 7 后流转 e9 → 403（在目标状态校验之前判定）
	if _, err := handle.Exec(`UPDATE registry_types SET archived = 1 WHERE id = 7`); err != nil {
		t.Fatal(err)
	}
	getECheck(t, newWTransition(eh, normal1, 9, "submitted"), http.StatusForbidden, "归档类型流转")
	var state string
	if err := handle.QueryRow(`SELECT state FROM entries WHERE id = 9`).Scan(&state); err != nil || state != "draft" {
		t.Errorf("归档类型流转不应改状态: %q/%v", state, err)
	}

	// 解除归档后流转成功并写审计
	if _, err := handle.Exec(`UPDATE registry_types SET archived = 0 WHERE id = 7`); err != nil {
		t.Fatal(err)
	}
	getECheck(t, newWTransition(eh, normal1, 9, "submitted"), http.StatusOK, "正常流转")
	if n := getUCount(t, handle,
		`SELECT COUNT(*) FROM audit_logs WHERE action = 'entry:transition' AND object_id = '9'`); n != 1 {
		t.Errorf("entry:transition 审计条数 = %d, want 1", n)
	}
}

// TestW2EntriesCreateBadRequests 新建入参校验：非法类型 ID 400、坏 JSON 400。
func TestW2EntriesCreateBadRequests(t *testing.T) {
	h := newEEntries(t, newEEntriesDB(t))
	u1 := &middleware.User{ID: 1, Role: middleware.RoleNormal}

	req := newEReq(u1, http.MethodPost, "/api/registry-types/abc/entries", `{"values":{}}`)
	req.SetPathValue("id", "abc")
	rec := httptest.NewRecorder()
	h.Create(rec, req)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "无效的信息类型 ID") {
		t.Fatalf("非法类型 ID: code=%d body=%s, want 400", rec.Code, rec.Body.String())
	}

	rec = getECreate(t, h, u1, "1", `{not-json`)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "请求体格式错误") {
		t.Fatalf("坏 JSON: code=%d body=%s, want 400", rec.Code, rec.Body.String())
	}
}
