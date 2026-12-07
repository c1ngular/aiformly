package api

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/c1ngular/aiformly/internal/config"
	"github.com/c1ngular/aiformly/internal/permissions"
)

// newW2AuditOptions 构造审计开启的 Options 处理器。
func newW2AuditOptions(t *testing.T, handle *sql.DB) *Options {
	t.Helper()
	cfg := &config.Config{}
	cfg.Audit = config.AuditConfig{Enabled: true, RecordDataChanges: true}
	pm, err := permissions.NewManager(handle)
	if err != nil {
		t.Fatalf("加载权限矩阵: %v", err)
	}
	return NewOptions(cfg, handle, pm)
}

// TestW2OptionsUpdateSet 集合编辑：改名/描述/leaf_only 持久化 + 审计；
// 名称空白 400、不存在 404、非法 ID 400、坏 JSON 400；code/kind 不可变。
func TestW2OptionsUpdateSet(t *testing.T) {
	handle := newROptionsDB(t)
	h := newW2AuditOptions(t, handle)

	// 改名 + 关闭 leaf_only
	w := getRCall(t, h.UpdateSet, http.MethodPut, "/api/option-sets/{id}", "2", nil,
		`{"name":"组织架构","description":"公司部门树","leaf_only":false}`)
	if w.Code != http.StatusOK {
		t.Fatalf("UpdateSet = %d: %s", w.Code, w.Body.String())
	}
	var name, desc string
	var leaf int
	if err := handle.QueryRow(`SELECT name, description, leaf_only FROM option_sets WHERE id = 2`).
		Scan(&name, &desc, &leaf); err != nil {
		t.Fatal(err)
	}
	if name != "组织架构" || desc != "公司部门树" || leaf != 0 {
		t.Errorf("落库 = %s/%s/%d, want 组织架构/公司部门树/0", name, desc, leaf)
	}
	if n := getRCount(t, handle,
		`SELECT COUNT(*) FROM audit_logs WHERE action = 'option_set:update' AND object_id = '2'`); n != 1 {
		t.Errorf("option_set:update 审计条数 = %d, want 1", n)
	}

	// code 不可变：name 更新后 code 保持
	if code := getRText(t, handle, `SELECT code FROM option_sets WHERE id = 2`); code != "org" {
		t.Errorf("code 应不可变, got %s", code)
	}

	// 校验分支
	if w := getRCall(t, h.UpdateSet, http.MethodPut, "/api/option-sets/{id}", "2", nil, `{"name":"  "}`); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "名称不能为空") {
		t.Errorf("空名称 = %d %s, want 400", w.Code, w.Body.String())
	}
	if w := getRCall(t, h.UpdateSet, http.MethodPut, "/api/option-sets/{id}", "999", nil, `{"name":"x"}`); w.Code != http.StatusNotFound {
		t.Errorf("不存在集合 = %d, want 404", w.Code)
	}
	if w := getRCall(t, h.UpdateSet, http.MethodPut, "/api/option-sets/{id}", "abc", nil, `{"name":"x"}`); w.Code != http.StatusBadRequest {
		t.Errorf("非法 ID = %d, want 400", w.Code)
	}
	if w := getRCall(t, h.UpdateSet, http.MethodPut, "/api/option-sets/{id}", "2", nil, `{not-json`); w.Code != http.StatusBadRequest {
		t.Errorf("坏 JSON = %d, want 400", w.Code)
	}
}

// TestW2OptionsDeleteOptionGuards 选项删除护栏：被信息数据引用 409（建议停用）、
// 含子选项 409、不存在 404、非法 ID 400；未被引用的选项删除成功 + 审计。
func TestW2OptionsDeleteOptionGuards(t *testing.T) {
	handle := newROptionsDB(t)
	h := newW2AuditOptions(t, handle)

	// 选项 11（todo）被记录 1 引用 → 409
	w := getRCall(t, h.DeleteOption, http.MethodDelete, "/api/options/{id}", "11", nil, "")
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "已被信息数据引用") {
		t.Fatalf("被引用选项: code=%d body=%s, want 409", w.Code, w.Body.String())
	}
	// 选项 21（company）含子选项 22 → 409
	w = getRCall(t, h.DeleteOption, http.MethodDelete, "/api/options/{id}", "21", nil, "")
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "包含子选项") {
		t.Fatalf("含子选项: code=%d body=%s, want 409", w.Code, w.Body.String())
	}
	// 选项 13（off，停用且未被引用）→ 删除成功 + 审计
	w = getRCall(t, h.DeleteOption, http.MethodDelete, "/api/options/{id}", "13", nil, "")
	if w.Code != http.StatusOK {
		t.Fatalf("未引用选项删除: code=%d body=%s, want 200", w.Code, w.Body.String())
	}
	if n := getRCount(t, handle, `SELECT COUNT(*) FROM options WHERE id = 13`); n != 0 {
		t.Error("选项应被删除")
	}
	if n := getRCount(t, handle,
		`SELECT COUNT(*) FROM audit_logs WHERE action = 'option:delete' AND object_id = '13'`); n != 1 {
		t.Errorf("option:delete 审计条数 = %d, want 1", n)
	}
	// 不存在 404 / 非法 ID 400
	if w := getRCall(t, h.DeleteOption, http.MethodDelete, "/api/options/{id}", "999", nil, ""); w.Code != http.StatusNotFound {
		t.Errorf("选项不存在 = %d, want 404", w.Code)
	}
	if w := getRCall(t, h.DeleteOption, http.MethodDelete, "/api/options/{id}", "abc", nil, ""); w.Code != http.StatusBadRequest {
		t.Errorf("非法 ID = %d, want 400", w.Code)
	}
}

// TestW2OptionsCreateOptionsDuplicates 选项批量创建：重复 value 409 + 审计
// （成功路径）、空 items 400、非法颜色 400、list 集合不支持子选项 400、
// 集合不存在 404。
func TestW2OptionsCreateOptionsDuplicates(t *testing.T) {
	handle := newROptionsDB(t)
	h := newW2AuditOptions(t, handle)

	// 集合 3（free）成功创建两个选项：sort 追加、审计写 option:create
	w := getRCall(t, h.CreateOptions, http.MethodPost, "/api/option-sets/{id}/options", "3", nil,
		`{"items":[{"label":"待定","value":"pending","color":"#00FF00"},{"label":"取消","value":"cancelled"}]}`)
	if w.Code != http.StatusOK {
		t.Fatalf("CreateOptions = %d: %s", w.Code, w.Body.String())
	}
	var resp struct {
		IDs []int64 `json:"ids"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.IDs) != 2 {
		t.Fatalf("应创建 2 个选项: %v", resp.IDs)
	}
	var v1, v2 string
	var o1, o2 int
	if err := handle.QueryRow(`SELECT value, sort_order FROM options WHERE id = ?`, resp.IDs[0]).
		Scan(&v1, &o1); err != nil {
		t.Fatal(err)
	}
	if err := handle.QueryRow(`SELECT value, sort_order FROM options WHERE id = ?`, resp.IDs[1]).
		Scan(&v2, &o2); err != nil {
		t.Fatal(err)
	}
	if v1 != "pending" || v2 != "cancelled" || o2 != o1+1 {
		t.Errorf("落库 = %s(%d)/%s(%d), 追加排序应连续", v1, o1, v2, o2)
	}
	if n := getRCount(t, handle,
		`SELECT COUNT(*) FROM audit_logs WHERE action = 'option:create' AND object_id = '3'`); n != 1 {
		t.Errorf("option:create 审计条数 = %d, want 1", n)
	}

	// 同集合重复 value → 409
	w = getRCall(t, h.CreateOptions, http.MethodPost, "/api/option-sets/{id}/options", "3", nil,
		`{"items":[{"label":"重复","value":"pending"}]}`)
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "已存在") {
		t.Errorf("重复 value: code=%d body=%s, want 409", w.Code, w.Body.String())
	}

	// 校验分支
	if w := getRCall(t, h.CreateOptions, http.MethodPost, "/api/option-sets/{id}/options", "3", nil, `{"items":[]}`); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "至少提供一个选项") {
		t.Errorf("空 items = %d %s", w.Code, w.Body.String())
	}
	if w := getRCall(t, h.CreateOptions, http.MethodPost, "/api/option-sets/{id}/options", "3", nil,
		`{"items":[{"label":"坏色","value":"badc","color":"red"}]}`); w.Code != http.StatusBadRequest {
		t.Errorf("非法颜色 = %d, want 400", w.Code)
	}
	// list 集合（set 1）提交带 parent_id → 400
	if w := getRCall(t, h.CreateOptions, http.MethodPost, "/api/option-sets/{id}/options", "1", nil,
		`{"items":[{"label":"子项","value":"sub","parent_id":11}]}`); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "不支持子选项") {
		t.Errorf("list 集合子选项 = %d %s", w.Code, w.Body.String())
	}
	// 集合不存在 → 404
	if w := getRCall(t, h.CreateOptions, http.MethodPost, "/api/option-sets/{id}/options", "999", nil,
		`{"items":[{"label":"x","value":"x"}]}`); w.Code != http.StatusNotFound {
		t.Errorf("集合不存在 = %d, want 404", w.Code)
	}
}

// TestW2OptionsSort 选项排序：新顺序持久化；跨集合选项 400 且回滚；坏 JSON 400。
func TestW2OptionsSort(t *testing.T) {
	handle := newROptionsDB(t)
	h := newROptions(t, handle)

	// 集合 1 三个选项倒序
	w := getRCall(t, h.Sort, http.MethodPut, "/api/option-sets/{id}/options/sort", "1", nil,
		`{"ids":[13,12,11]}`)
	if w.Code != http.StatusOK {
		t.Fatalf("Sort = %d: %s", w.Code, w.Body.String())
	}
	var o11, o13 int
	if err := handle.QueryRow(`SELECT sort_order FROM options WHERE id = 11`).Scan(&o11); err != nil {
		t.Fatal(err)
	}
	if err := handle.QueryRow(`SELECT sort_order FROM options WHERE id = 13`).Scan(&o13); err != nil {
		t.Fatal(err)
	}
	if o11 != 2 || o13 != 0 {
		t.Errorf("新顺序 = 11:%d 13:%d, want 11:2 13:0", o11, o13)
	}

	// 含其它集合的选项（21 属集合 2）→ 400 且回滚
	w = getRCall(t, h.Sort, http.MethodPut, "/api/option-sets/{id}/options/sort", "1", nil,
		`{"ids":[11,21]}`)
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "选项不属于该选项集") {
		t.Errorf("跨集合选项: code=%d body=%s, want 400", w.Code, w.Body.String())
	}
	if v := getRCount(t, handle, `SELECT sort_order FROM options WHERE id = 11`); v != 2 {
		t.Errorf("回滚后选项 11 排序 = %d, want 2", v)
	}

	// 坏 JSON 400
	if w := getRCall(t, h.Sort, http.MethodPut, "/api/option-sets/{id}/options/sort", "1", nil, `{not-json`); w.Code != http.StatusBadRequest {
		t.Errorf("坏 JSON = %d, want 400", w.Code)
	}
}
