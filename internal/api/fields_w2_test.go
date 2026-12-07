package api

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/c1ngular/aiformly/internal/config"
	"github.com/c1ngular/aiformly/internal/middleware"
)

// TestW2FieldsListByTypeAccess ListByType 访问控制与生命周期：
// deny 类型 403；停用/归档类型历史字段定义仍可读；类型不存在 404；非法 ID 400。
func TestW2FieldsListByTypeAccess(t *testing.T) {
	handle := newRFieldsDB(t)
	seed := []string{
		`UPDATE registry_types SET config = '{"permissions":{"normal":{"view":"deny"}}}' WHERE id = 2`,
		`INSERT INTO registry_types (id, code, name, enabled) VALUES (3, 'off', '停用类型', 0)`,
		`INSERT INTO registry_types (id, code, name, enabled, archived) VALUES (4, 'arch', '归档类型', 1, 1)`,
		`INSERT INTO fields (id, registry_type_id, key, name, field_type, sort_order, enabled) VALUES
			(6, 3, 'hist', '历史字段', 'text', 0, 1),
			(7, 4, 'cold', '归档字段', 'text', 0, 1)`,
	}
	for _, s := range seed {
		if _, err := handle.Exec(s); err != nil {
			t.Fatalf("预置: %v: %s", err, s)
		}
	}
	h := newRFields(t, handle)
	normal := &middleware.User{ID: 1, Role: middleware.RoleNormal}

	// deny 类型：字段定义属类型配置，view=deny 不得泄漏
	w := getRCall(t, h.ListByType, http.MethodGet, "/api/registry-types/{id}/fields", "2", normal, "")
	if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "没有查看该类型信息数据的权限") {
		t.Fatalf("deny 类型应 403，得到 %d: %s", w.Code, w.Body.String())
	}
	// 停用/归档类型的历史数据可读（不因生命周期 deny）：字段定义仍返回
	for _, typeID := range []string{"3", "4"} {
		w = getRCall(t, h.ListByType, http.MethodGet, "/api/registry-types/{id}/fields", typeID, normal, "")
		if w.Code != http.StatusOK {
			t.Fatalf("类型 %s（停用/归档）字段列表应 200，得到 %d: %s", typeID, w.Code, w.Body.String())
		}
		var list []Field
		if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil {
			t.Fatal(err)
		}
		if len(list) != 1 {
			t.Errorf("类型 %s 字段数 = %d, want 1", typeID, len(list))
		}
	}
	// 类型不存在 → 404；非法 ID → 400
	if w := getRCall(t, h.ListByType, http.MethodGet, "/api/registry-types/{id}/fields", "999", normal, ""); w.Code != http.StatusNotFound {
		t.Errorf("类型不存在 = %d, want 404", w.Code)
	}
	if w := getRCall(t, h.ListByType, http.MethodGet, "/api/registry-types/{id}/fields", "abc", normal, ""); w.Code != http.StatusBadRequest {
		t.Errorf("非法 ID = %d, want 400", w.Code)
	}
}

// newW2AuditFields 构造审计开启的 Fields 处理器（沿用上传上限配置）。
func newW2AuditFields(t *testing.T, handle *sql.DB) *Fields {
	t.Helper()
	cfg := newRFieldsCfg()
	cfg.Audit = config.AuditConfig{Enabled: true, RecordDataChanges: true}
	return NewFields(cfg, handle, newFieldsPM(t, handle))
}

// TestW2FieldsDeleteLifecycle 字段删除：有存量值 409（建议停用）、无值成功
// （含审计）、不存在 404、非法 ID 400。
func TestW2FieldsDeleteLifecycle(t *testing.T) {
	handle := newRFieldsDB(t)
	h := newW2AuditFields(t, handle)
	sys := &middleware.User{ID: 1, Role: middleware.RoleSystemAdmin}

	// 字段 1（title）有存量值 → 409
	w := getRCall(t, h.Delete, http.MethodDelete, "/api/fields/{id}", "1", sys, "")
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "该字段已有信息数据") {
		t.Fatalf("有值字段删除: code=%d body=%s, want 409", w.Code, w.Body.String())
	}
	if n := getRCount(t, handle, `SELECT COUNT(*) FROM fields WHERE id = 1`); n != 1 {
		t.Error("409 后字段不应被删除")
	}

	// 字段 3（mail）无存量值 → 200 + 审计
	w = getRCall(t, h.Delete, http.MethodDelete, "/api/fields/{id}", "3", sys, "")
	if w.Code != http.StatusOK {
		t.Fatalf("无值字段删除: code=%d body=%s, want 200", w.Code, w.Body.String())
	}
	if n := getRCount(t, handle, `SELECT COUNT(*) FROM fields WHERE id = 3`); n != 0 {
		t.Error("字段应被删除")
	}
	if n := getRCount(t, handle,
		`SELECT COUNT(*) FROM audit_logs WHERE action = 'field:delete' AND object_id = '3'`); n != 1 {
		t.Errorf("field:delete 审计条数 = %d, want 1", n)
	}

	// 不存在 404 / 非法 ID 400
	if w := getRCall(t, h.Delete, http.MethodDelete, "/api/fields/{id}", "999", sys, ""); w.Code != http.StatusNotFound {
		t.Errorf("字段不存在 = %d, want 404", w.Code)
	}
	if w := getRCall(t, h.Delete, http.MethodDelete, "/api/fields/{id}", "abc", sys, ""); w.Code != http.StatusBadRequest {
		t.Errorf("非法 ID = %d, want 400", w.Code)
	}
}

// TestW2FieldsUpdateBasics 字段编辑：改名/改默认值落库 + 审计；key 冲突 409；
// 单选缺选项集 400；不存在 404。
func TestW2FieldsUpdateBasics(t *testing.T) {
	handle := newRFieldsDB(t)
	h := newW2AuditFields(t, handle)
	sys := &middleware.User{ID: 1, Role: middleware.RoleSystemAdmin}

	// 改名 + 改默认值
	body := `{"key":"mail","name":"工作邮箱","tips":"填写工作邮箱","field_type":"email","default_value":"a@x.com","sort_order":2}`
	w := getRCall(t, h.Update, http.MethodPut, "/api/fields/{id}", "3", sys, body)
	if w.Code != http.StatusOK {
		t.Fatalf("Update = %d: %s", w.Code, w.Body.String())
	}
	var name, dv string
	if err := handle.QueryRow(`SELECT name, default_value FROM fields WHERE id = 3`).
		Scan(&name, &dv); err != nil {
		t.Fatal(err)
	}
	if name != "工作邮箱" || dv != "a@x.com" {
		t.Errorf("落库 = %s/%s, want 工作邮箱/a@x.com", name, dv)
	}
	if n := getRCount(t, handle,
		`SELECT COUNT(*) FROM audit_logs WHERE action = 'field:update' AND object_id = '3'`); n != 1 {
		t.Errorf("field:update 审计条数 = %d, want 1", n)
	}

	// key 冲突（改为已存在的 title）→ 409
	w = getRCall(t, h.Update, http.MethodPut, "/api/fields/{id}", "3", sys,
		`{"key":"title","name":"冲突","field_type":"email"}`)
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "字段 key 已存在") {
		t.Errorf("key 冲突: code=%d body=%s, want 409", w.Code, w.Body.String())
	}

	// 单选缺选项集 → 400
	w = getRCall(t, h.Update, http.MethodPut, "/api/fields/{id}", "3", sys,
		`{"key":"mail","name":"邮箱","field_type":"select"}`)
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "必须关联选项集") {
		t.Errorf("select 缺选项集: code=%d body=%s, want 400", w.Code, w.Body.String())
	}

	// 不存在字段 → 404
	w = getRCall(t, h.Update, http.MethodPut, "/api/fields/{id}", "999", sys,
		`{"key":"nope","name":"缺失","field_type":"text"}`)
	if w.Code != http.StatusNotFound {
		t.Errorf("字段不存在 = %d, want 404", w.Code)
	}
}

// TestW2FieldsUpdateValidation Update 入参校验：坏 JSON / 空 name / 超长 tips /
// 非法 key / 不支持的类型 / 非法 ID。
func TestW2FieldsUpdateValidation(t *testing.T) {
	handle := newRFieldsDB(t)
	h := newRFields(t, handle)
	sys := &middleware.User{ID: 1, Role: middleware.RoleSystemAdmin}

	longTips := strings.Repeat("长", 201)
	cases := []struct {
		name string
		id   string
		body string
		want int
		hint string
	}{
		{"坏JSON", "3", `{not-json`, 400, "请求体格式错误"},
		{"空名称", "3", `{"key":"mail","name":"  ","field_type":"text"}`, 400, "字段名称不能为空"},
		{"超长tips", "3", `{"key":"mail","name":"邮箱","tips":"` + longTips + `","field_type":"text"}`, 400, "字段说明不能超过"},
		{"非法key", "3", `{"key":"9bad","name":"邮箱","field_type":"text"}`, 400, "字段标识"},
		{"不支持类型", "3", `{"key":"mail","name":"邮箱","field_type":"quantum"}`, 400, "不支持的字段类型"},
		{"非法ID", "abc", `{"key":"mail","name":"邮箱","field_type":"text"}`, 400, "无效的字段 ID"},
	}
	for _, c := range cases {
		w := getRCall(t, h.Update, http.MethodPut, "/api/fields/{id}", c.id, sys, c.body)
		if w.Code != c.want || !strings.Contains(w.Body.String(), c.hint) {
			t.Errorf("%s: code=%d body=%s, want %d 含 %q", c.name, w.Code, w.Body.String(), c.want, c.hint)
		}
	}
}

// TestW2FieldsSort 字段排序：新顺序持久化；不属于该类型的字段 400 且整体回滚；
// 类型不存在 404；非法类型 ID 400；坏 JSON 400。
func TestW2FieldsSort(t *testing.T) {
	handle := newRFieldsDB(t)
	h := newRFields(t, handle)
	sys := &middleware.User{ID: 1, Role: middleware.RoleSystemAdmin}

	// 重排类型 1 的字段 1/2/3
	w := getRCall(t, h.Sort, http.MethodPut, "/api/registry-types/{id}/fields/sort", "1", sys,
		`{"ids":[3,1,2]}`)
	if w.Code != http.StatusOK {
		t.Fatalf("Sort = %d: %s", w.Code, w.Body.String())
	}
	var f1, f2, f3 int
	if err := handle.QueryRow(
		`SELECT MAX(CASE WHEN id = 1 THEN sort_order END),
		        MAX(CASE WHEN id = 2 THEN sort_order END),
		        MAX(CASE WHEN id = 3 THEN sort_order END)
		 FROM fields WHERE registry_type_id = 1`).
		Scan(&f1, &f2, &f3); err != nil {
		t.Fatal(err)
	}
	if f1 != 1 || f2 != 2 || f3 != 0 {
		t.Errorf("新顺序 = %d/%d/%d, want 1/2/0（ids=[3,1,2]）", f1, f2, f3)
	}

	// 含跨类型字段（5 属类型 2）→ 400 且事务回滚、排序不变
	w = getRCall(t, h.Sort, http.MethodPut, "/api/registry-types/{id}/fields/sort", "1", sys,
		`{"ids":[1,5]}`)
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "字段不属于该信息类型") {
		t.Errorf("跨类型字段: code=%d body=%s, want 400", w.Code, w.Body.String())
	}
	var after int
	if err := handle.QueryRow(`SELECT sort_order FROM fields WHERE id = 1`).Scan(&after); err != nil || after != 1 {
		t.Errorf("回滚后字段 1 排序 = %d/%v, want 1", after, err)
	}

	// 类型不存在 404 / 非法类型 ID 400 / 坏 JSON 400
	if w := getRCall(t, h.Sort, http.MethodPut, "/api/registry-types/{id}/fields/sort", "999", sys, `{"ids":[1]}`); w.Code != http.StatusNotFound {
		t.Errorf("类型不存在 = %d, want 404", w.Code)
	}
	if w := getRCall(t, h.Sort, http.MethodPut, "/api/registry-types/{id}/fields/sort", "abc", sys, `{"ids":[1]}`); w.Code != http.StatusBadRequest {
		t.Errorf("非法类型 ID = %d, want 400", w.Code)
	}
	if w := getRCall(t, h.Sort, http.MethodPut, "/api/registry-types/{id}/fields/sort", "1", sys, `{not-json`); w.Code != http.StatusBadRequest {
		t.Errorf("坏 JSON = %d, want 400", w.Code)
	}
}
