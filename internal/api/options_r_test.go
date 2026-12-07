package api

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/c1ngular/aiformly/internal/config"
	"github.com/c1ngular/aiformly/internal/db"
	"github.com/c1ngular/aiformly/internal/permissions"
	"github.com/c1ngular/aiformly/migrations"

	_ "modernc.org/sqlite"
)

// newROptionsDB 建内存库并全量迁移，预置选项管理场景：
// 集合 1 status(list, 被字段引用)、2 org(tree, 三层)、3 free(list, 无引用)；
// set1 选项 todo/doing/off(停用)；set2 选项 company→rd→backend（深度 1→3）；
// 字段 1 select→set1、字段 2 multiselect→set1；记录 1 携带 todo 与 doing,todo。
func newROptionsDB(t *testing.T) *sql.DB {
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
		`INSERT INTO registry_types (id, code, name) VALUES (1, 'demo', '演示')`,
		`INSERT INTO option_sets (id, code, name, kind) VALUES
			(1, 'status', '状态', 'list'), (2, 'org', '组织', 'tree'), (3, 'free', '未用', 'list')`,
		`INSERT INTO options (id, option_set_id, parent_id, label, value, color, sort_order, enabled) VALUES
			(11, 1, NULL, '待处理', 'todo', '#FF0000', 0, 1),
			(12, 1, NULL, '进行中', 'doing', '', 1, 1),
			(13, 1, NULL, '已停用', 'off', '', 2, 0),
			(21, 2, NULL, '公司', 'company', '', 0, 1),
			(22, 2, 21, '研发部', 'rd', '', 1, 1),
			(23, 2, 22, '后端组', 'backend', '', 2, 1)`,
		`INSERT INTO fields (id, registry_type_id, key, name, field_type, option_set_id) VALUES
			(1, 1, 'state', '状态', 'select', 1), (2, 1, 'tags', '标签', 'multiselect', 1)`,
		`INSERT INTO entries (id, registry_type_id, created_by, updated_by) VALUES (1, 1, 1, 1)`,
		`INSERT INTO entry_values (entry_id, field_id, value) VALUES (1, 1, 'todo'), (1, 2, 'doing,todo')`,
	}
	for _, s := range seed {
		if _, err := handle.Exec(s); err != nil {
			t.Fatalf("预置数据: %v: %s", err, s)
		}
	}
	return handle
}

// newROptions 构造 Options 处理器（审计关闭）。
func newROptions(t *testing.T, handle *sql.DB) *Options {
	t.Helper()
	pm, err := permissions.NewManager(handle)
	if err != nil {
		t.Fatalf("加载权限矩阵: %v", err)
	}
	return NewOptions(&config.Config{}, handle, pm)
}

// getRSetList 调 ListSets 并解析集合数组。
func getRSetList(t *testing.T, h *Options) []OptionSet {
	t.Helper()
	w := rec(t)
	h.ListSets(w, httptest.NewRequest(http.MethodGet, "/api/option-sets", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("ListSets = %d: %s", w.Code, w.Body.String())
	}
	var list []OptionSet
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil {
		t.Fatalf("解析响应: %v", err)
	}
	return list
}

// getROptionList 调 ListOptions 并解析选项数组。
func getROptionList(t *testing.T, h *Options, setID string) []Option {
	t.Helper()
	w := getRCall(t, h.ListOptions, http.MethodGet, "/api/option-sets/{id}/options", setID, nil, "")
	if w.Code != http.StatusOK {
		t.Fatalf("ListOptions = %d: %s", w.Code, w.Body.String())
	}
	var list []Option
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil {
		t.Fatalf("解析响应: %v", err)
	}
	return list
}

// getROptionIDs 提取选项 ID 列表（断言用）。
func getROptionIDs(list []Option) []int64 {
	out := make([]int64, 0, len(list))
	for _, o := range list {
		out = append(out, o.ID)
	}
	return out
}

// TestROptionsListSets 集合列表：选项计数、in_use 标记、kind/leaf_only 透传。
func TestROptionsListSets(t *testing.T) {
	handle := newROptionsDB(t)
	h := newROptions(t, handle)
	list := getRSetList(t, h)
	if len(list) != 3 {
		t.Fatalf("集合数 = %d, want 3", len(list))
	}
	byID := map[int64]OptionSet{}
	for _, s := range list {
		byID[s.ID] = s
	}
	if s1 := byID[1]; s1.Code != "status" || s1.Kind != "list" || !s1.LeafOnly || s1.OptionCount != 3 || !s1.InUse {
		t.Errorf("set1 = %+v", s1)
	}
	if s2 := byID[2]; s2.Kind != "tree" || s2.OptionCount != 3 || s2.InUse {
		t.Errorf("set2 = %+v", s2)
	}
	if s3 := byID[3]; s3.InUse || s3.OptionCount != 0 {
		t.Errorf("set3 = %+v", s3)
	}
}

// TestROptionsGetSet 集合详情：存在/404/非法 ID。
func TestROptionsGetSet(t *testing.T) {
	handle := newROptionsDB(t)
	h := newROptions(t, handle)
	w := getRCall(t, h.GetSet, http.MethodGet, "/api/option-sets/{id}", "2", nil, "")
	if w.Code != http.StatusOK {
		t.Fatalf("GetSet = %d: %s", w.Code, w.Body.String())
	}
	var s OptionSet
	if err := json.Unmarshal(w.Body.Bytes(), &s); err != nil {
		t.Fatalf("解析: %v", err)
	}
	if s.ID != 2 || s.Code != "org" || s.Kind != "tree" || !s.LeafOnly {
		t.Errorf("响应 = %+v", s)
	}
	if w := getRCall(t, h.GetSet, http.MethodGet, "/api/option-sets/{id}", "999", nil, ""); w.Code != http.StatusNotFound {
		t.Errorf("不存在集合 = %d, want 404", w.Code)
	}
	if w := getRCall(t, h.GetSet, http.MethodGet, "/api/option-sets/{id}", "abc", nil, ""); w.Code != http.StatusBadRequest {
		t.Errorf("非法 ID = %d, want 400", w.Code)
	}
}

// TestROptionsCreateSet 集合创建：kind 缺省 list、leaf_only 缺省开、
// tree+leaf_only=false 落库；空 code/name/非法 kind 400；重复 code 409。
func TestROptionsCreateSet(t *testing.T) {
	handle := newROptionsDB(t)
	h := newROptions(t, handle)

	w := getRCall(t, h.CreateSet, http.MethodPost, "/api/option-sets", "", nil, `{"code":"new","name":"新集合"}`)
	if w.Code != http.StatusOK {
		t.Fatalf("CreateSet = %d: %s", w.Code, w.Body.String())
	}
	var resp struct {
		ID     int64  `json:"id"`
		Status string `json:"status"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("解析: %v", err)
	}
	if resp.ID == 0 || resp.Status != "ok" {
		t.Errorf("响应 = %+v", resp)
	}
	var kind string
	var leaf int
	if err := handle.QueryRow(`SELECT kind, leaf_only FROM option_sets WHERE id = ?`, resp.ID).Scan(&kind, &leaf); err != nil {
		t.Fatalf("回读: %v", err)
	}
	if kind != "list" || leaf != 1 {
		t.Errorf("缺省值 kind/leaf_only = %s/%d, want list/1", kind, leaf)
	}

	if w := getRCall(t, h.CreateSet, http.MethodPost, "/api/option-sets", "", nil,
		`{"code":"tree2","name":"树","kind":"tree","leaf_only":false}`); w.Code != http.StatusOK {
		t.Fatalf("tree 创建 = %d: %s", w.Code, w.Body.String())
	}
	if err := handle.QueryRow(`SELECT kind, leaf_only FROM option_sets WHERE code = 'tree2'`).Scan(&kind, &leaf); err != nil {
		t.Fatalf("回读: %v", err)
	}
	if kind != "tree" || leaf != 0 {
		t.Errorf("tree kind/leaf_only = %s/%d, want tree/0", kind, leaf)
	}

	for _, c := range []struct{ name, body, msg string }{
		{"空code", `{"code":" ","name":"n"}`, "不能为空"},
		{"空名称", `{"code":"c1","name":""}`, "不能为空"},
		{"非法kind", `{"code":"c2","name":"n","kind":"grid"}`, "无效的选项集结构"},
	} {
		if w := getRCall(t, h.CreateSet, http.MethodPost, "/api/option-sets", "", nil, c.body); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), c.msg) {
			t.Errorf("%s: = %d %s, want 400 含 %q", c.name, w.Code, w.Body.String(), c.msg)
		}
	}
	if w := getRCall(t, h.CreateSet, http.MethodPost, "/api/option-sets", "", nil, `{"code":"status","name":"重复"}`); w.Code != http.StatusConflict {
		t.Errorf("重复 code = %d, want 409", w.Code)
	}
}

// TestROptionsUpdateSet 集合更新：name/description/leaf_only 落库；
// 未提供 leaf_only 保持不变；code/kind 不可变（不在请求体中）；404/400 分支。
func TestROptionsUpdateSet(t *testing.T) {
	handle := newROptionsDB(t)
	h := newROptions(t, handle)

	w := getRCall(t, h.UpdateSet, http.MethodPut, "/api/option-sets/{id}", "3", nil,
		`{"name":"新名","description":"备注","leaf_only":false}`)
	if w.Code != http.StatusOK {
		t.Fatalf("UpdateSet = %d: %s", w.Code, w.Body.String())
	}
	var name, code, desc string
	var leaf int
	if err := handle.QueryRow(`SELECT name, code, description, leaf_only FROM option_sets WHERE id = 3`).
		Scan(&name, &code, &desc, &leaf); err != nil {
		t.Fatalf("回读: %v", err)
	}
	if name != "新名" || desc != "备注" || code != "free" || leaf != 0 {
		t.Errorf("落库 = %s/%s/%s/%d, want 新名/free/备注/0", name, code, desc, leaf)
	}
	if w := getRCall(t, h.UpdateSet, http.MethodPut, "/api/option-sets/{id}", "3", nil, `{"name":"n2"}`); w.Code != http.StatusOK {
		t.Errorf("仅改名 = %d: %s", w.Code, w.Body.String())
	}
	if n := getRCount(t, handle, `SELECT leaf_only FROM option_sets WHERE id = 3`); n != 0 {
		t.Errorf("未提供 leaf_only 应保持 0, got %d", n)
	}
	if w := getRCall(t, h.UpdateSet, http.MethodPut, "/api/option-sets/{id}", "999", nil, `{"name":"x"}`); w.Code != http.StatusNotFound {
		t.Errorf("不存在集合 = %d, want 404", w.Code)
	}
	if w := getRCall(t, h.UpdateSet, http.MethodPut, "/api/option-sets/{id}", "3", nil, `{"name":" "}`); w.Code != http.StatusBadRequest {
		t.Errorf("空名称 = %d, want 400", w.Code)
	}
}

// TestROptionsDeleteSet 集合删除：被字段引用 409 保护；未引用删除；404 分支。
func TestROptionsDeleteSet(t *testing.T) {
	handle := newROptionsDB(t)
	h := newROptions(t, handle)

	if w := getRCall(t, h.DeleteSet, http.MethodDelete, "/api/option-sets/{id}", "1", nil, ""); w.Code != http.StatusConflict {
		t.Errorf("被引用集合删除 = %d %s, want 409", w.Code, w.Body.String())
	}
	if n := getRCount(t, handle, `SELECT COUNT(*) FROM option_sets WHERE id = 1`); n != 1 {
		t.Error("409 后集合不应被删除")
	}
	if w := getRCall(t, h.DeleteSet, http.MethodDelete, "/api/option-sets/{id}", "3", nil, ""); w.Code != http.StatusOK {
		t.Fatalf("删除未引用集合 = %d: %s", w.Code, w.Body.String())
	}
	if n := getRCount(t, handle, `SELECT COUNT(*) FROM option_sets WHERE id = 3`); n != 0 {
		t.Error("集合应已删除")
	}
	if w := getRCall(t, h.DeleteSet, http.MethodDelete, "/api/option-sets/{id}", "999", nil, ""); w.Code != http.StatusNotFound {
		t.Errorf("不存在集合 = %d, want 404", w.Code)
	}
}

// TestROptionsListOptions 选项列表：按 sort_order 排序、含停用项、color/parent 透传。
func TestROptionsListOptions(t *testing.T) {
	handle := newROptionsDB(t)
	h := newROptions(t, handle)

	list := getROptionList(t, h, "1")
	if len(list) != 3 {
		t.Fatalf("选项数 = %d, want 3（含停用）", len(list))
	}
	if got := getROptionIDs(list); got[0] != 11 || got[1] != 12 || got[2] != 13 {
		t.Errorf("顺序 = %v, want [11 12 13]", got)
	}
	if list[0].Color != "#FF0000" {
		t.Errorf("color = %s, want #FF0000", list[0].Color)
	}
	if list[2].Enabled {
		t.Error("停用项应保留 Enabled=false")
	}
	tree := getROptionList(t, h, "2")
	if tree[2].ParentID == nil || *tree[2].ParentID != 22 {
		t.Errorf("parent_id = %v, want 22", tree[2].ParentID)
	}
	if w := getRCall(t, h.ListOptions, http.MethodGet, "/api/option-sets/{id}/options", "999", nil, ""); w.Code != http.StatusNotFound {
		t.Errorf("不存在集合 = %d, want 404", w.Code)
	}
}

// TestROptionsCreateOptions 批量创建：追加排序、list 禁 parent、tree 父级/
// 层级/跨集合校验、重复 value 409、逐项校验定位到第 N 项、404 分支。
func TestROptionsCreateOptions(t *testing.T) {
	handle := newROptionsDB(t)
	h := newROptions(t, handle)

	w := getRCall(t, h.CreateOptions, http.MethodPost, "/api/option-sets/{id}/options", "1", nil,
		`{"items":[{"label":"已完成","value":"done","color":"#00FF00"},{"label":"阻塞","value":"blocked"}]}`)
	if w.Code != http.StatusOK {
		t.Fatalf("批量创建 = %d: %s", w.Code, w.Body.String())
	}
	var resp struct {
		IDs []int64 `json:"ids"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("解析: %v", err)
	}
	if len(resp.IDs) != 2 {
		t.Fatalf("ids = %v, want 2 个", resp.IDs)
	}
	for id, want := range map[int64]int{resp.IDs[0]: 3, resp.IDs[1]: 4} {
		var order int
		if err := handle.QueryRow(`SELECT sort_order FROM options WHERE id = ?`, id).Scan(&order); err != nil {
			t.Fatalf("回读: %v", err)
		}
		if order != want {
			t.Errorf("选项 %d sort_order = %d, want %d", id, order, want)
		}
	}

	cases := []struct{ name, setID, body, msg string }{
		{"空items", "1", `{"items":[]}`, "至少提供一个选项"},
		{"值含逗号", "1", `{"items":[{"label":"L","value":"a,b"}]}`, "第 1 项"},
		{"颜色非法", "1", `{"items":[{"label":"L","value":"ok","color":"red"}]}`, "颜色"},
		{"list带parent", "1", `{"items":[{"label":"L","value":"ok","parent_id":11}]}`, "不支持子选项"},
		{"父不存在", "2", `{"items":[{"label":"L","value":"ok","parent_id":999}]}`, "父选项不存在"},
		{"父跨集合", "2", `{"items":[{"label":"L","value":"ok","parent_id":11}]}`, "不属于该选项集"},
		{"层级超限", "2", `{"items":[{"label":"L","value":"ok","parent_id":23}]}`, "层级"},
	}
	for _, c := range cases {
		w := getRCall(t, h.CreateOptions, http.MethodPost, "/api/option-sets/{id}/options", c.setID, nil, c.body)
		if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), c.msg) {
			t.Errorf("%s: = %d %s, want 400 含 %q", c.name, w.Code, w.Body.String(), c.msg)
		}
	}
	if w := getRCall(t, h.CreateOptions, http.MethodPost, "/api/option-sets/{id}/options", "1", nil,
		`{"items":[{"label":"重复","value":"todo"}]}`); w.Code != http.StatusConflict {
		t.Errorf("重复 value = %d, want 409", w.Code)
	}
	if w := getRCall(t, h.CreateOptions, http.MethodPost, "/api/option-sets/{id}/options", "999", nil,
		`{"items":[{"label":"L","value":"v"}]}`); w.Code != http.StatusNotFound {
		t.Errorf("不存在集合 = %d, want 404", w.Code)
	}
	// tree 合法节点：parent=22（深度 2）→ 新选项深度 3
	if w := getRCall(t, h.CreateOptions, http.MethodPost, "/api/option-sets/{id}/options", "2", nil,
		`{"items":[{"label":"测试组","value":"qa","parent_id":22}]}`); w.Code != http.StatusOK {
		t.Errorf("合法树节点 = %d: %s, want 200", w.Code, w.Body.String())
	}
}

// TestROptionsUpdateOption 选项更新：label/color/sort/enabled 落库；
// value 创建后不可变；404/空 label/非法颜色分支。
func TestROptionsUpdateOption(t *testing.T) {
	handle := newROptionsDB(t)
	h := newROptions(t, handle)

	w := getRCall(t, h.UpdateOption, http.MethodPut, "/api/options/{id}", "12", nil,
		`{"label":"进行中改","color":"#123ABC","sort_order":7,"enabled":false}`)
	if w.Code != http.StatusOK {
		t.Fatalf("UpdateOption = %d: %s", w.Code, w.Body.String())
	}
	var label, color, value string
	var order, enabled int
	if err := handle.QueryRow(`SELECT label, color, value, sort_order, enabled FROM options WHERE id = 12`).
		Scan(&label, &color, &value, &order, &enabled); err != nil {
		t.Fatalf("回读: %v", err)
	}
	if label != "进行中改" || color != "#123ABC" || order != 7 || enabled != 0 {
		t.Errorf("落库 = %s/%s/%d/%d, want 进行中改/#123ABC/7/0", label, color, order, enabled)
	}
	if value != "doing" {
		t.Errorf("value 不可变, got %s", value)
	}
	if w := getRCall(t, h.UpdateOption, http.MethodPut, "/api/options/{id}", "999", nil,
		`{"label":"x"}`); w.Code != http.StatusNotFound {
		t.Errorf("不存在选项 = %d, want 404", w.Code)
	}
	if w := getRCall(t, h.UpdateOption, http.MethodPut, "/api/options/{id}", "12", nil,
		`{"label":" "}`); w.Code != http.StatusBadRequest {
		t.Errorf("空 label = %d, want 400", w.Code)
	}
	if w := getRCall(t, h.UpdateOption, http.MethodPut, "/api/options/{id}", "12", nil,
		`{"label":"x","color":"#12G"}`); w.Code != http.StatusBadRequest {
		t.Errorf("非法颜色 = %d, want 400", w.Code)
	}
}

// TestROptionsDeleteOption 删除保护：有子节点/被数据引用 409（含多选 token
// 精确命中）；未引用停用项可删除；404 分支。
func TestROptionsDeleteOption(t *testing.T) {
	handle := newROptionsDB(t)
	h := newROptions(t, handle)

	if w := getRCall(t, h.DeleteOption, http.MethodDelete, "/api/options/{id}", "21", nil, ""); w.Code != http.StatusConflict {
		t.Errorf("有子选项 = %d %s, want 409", w.Code, w.Body.String())
	}
	if w := getRCall(t, h.DeleteOption, http.MethodDelete, "/api/options/{id}", "11", nil, ""); w.Code != http.StatusConflict {
		t.Errorf("被引用选项 = %d %s, want 409", w.Code, w.Body.String())
	}
	// doing 仅出现在多选值 'doing,todo' 中：token 精确命中也算引用
	if w := getRCall(t, h.DeleteOption, http.MethodDelete, "/api/options/{id}", "12", nil, ""); w.Code != http.StatusConflict {
		t.Errorf("多选 token 引用 = %d %s, want 409", w.Code, w.Body.String())
	}
	if w := getRCall(t, h.DeleteOption, http.MethodDelete, "/api/options/{id}", "13", nil, ""); w.Code != http.StatusOK {
		t.Fatalf("删除未引用选项 = %d: %s", w.Code, w.Body.String())
	}
	if n := getRCount(t, handle, `SELECT COUNT(*) FROM options WHERE id = 13`); n != 0 {
		t.Error("选项应已删除")
	}
	if w := getRCall(t, h.DeleteOption, http.MethodDelete, "/api/options/{id}", "999", nil, ""); w.Code != http.StatusNotFound {
		t.Errorf("不存在选项 = %d, want 404", w.Code)
	}
}

// TestROptionsSort 选项排序：按提交顺序重排；跨集合选项 400 且回滚；404 分支。
func TestROptionsSort(t *testing.T) {
	handle := newROptionsDB(t)
	h := newROptions(t, handle)

	w := getRCall(t, h.Sort, http.MethodPut, "/api/option-sets/{id}/options/sort", "1", nil, `{"ids":[12,11,13]}`)
	if w.Code != http.StatusOK {
		t.Fatalf("Sort = %d: %s", w.Code, w.Body.String())
	}
	for id, want := range map[int64]int{12: 0, 11: 1, 13: 2} {
		var order int
		if err := handle.QueryRow(`SELECT sort_order FROM options WHERE id = ?`, id).Scan(&order); err != nil {
			t.Fatalf("回读: %v", err)
		}
		if order != want {
			t.Errorf("选项 %d sort_order = %d, want %d", id, order, want)
		}
	}
	// 跨集合选项：400 且回滚（失败事务内 13 已改为 0，回滚后应恢复为 2）
	w = getRCall(t, h.Sort, http.MethodPut, "/api/option-sets/{id}/options/sort", "1", nil, `{"ids":[13,21]}`)
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "不属于该选项集") {
		t.Errorf("跨集合排序 = %d %s, want 400", w.Code, w.Body.String())
	}
	var order int
	if err := handle.QueryRow(`SELECT sort_order FROM options WHERE id = 13`).Scan(&order); err != nil {
		t.Fatalf("回读: %v", err)
	}
	if order != 2 {
		t.Errorf("失败排序应回滚, 选项 13 sort_order = %d, want 2", order)
	}
	if w := getRCall(t, h.Sort, http.MethodPut, "/api/option-sets/{id}/options/sort", "999", nil, `{"ids":[11]}`); w.Code != http.StatusNotFound {
		t.Errorf("不存在集合 = %d, want 404", w.Code)
	}
}

// TestROptionHelpers validOptionColor/optionDepth/optionValueInUse 单元行为。
func TestROptionHelpers(t *testing.T) {
	handle := newROptionsDB(t)
	h := newROptions(t, handle)

	for c, want := range map[string]bool{
		"": true, "#FF00AA": true, "#ff00aa": true,
		"#F00": false, "FF0000": false, "#GGGGGG": false, "#12345": false,
	} {
		if got := validOptionColor(c); got != want {
			t.Errorf("validOptionColor(%q) = %v, want %v", c, got, want)
		}
	}

	depth := func(setID, optID int64) int {
		t.Helper()
		d, err := h.optionDepth(setID, optID)
		if err != nil {
			t.Fatalf("optionDepth(%d,%d): %v", setID, optID, err)
		}
		return d
	}
	if got := depth(2, 21); got != 1 {
		t.Errorf("根节点深度 = %d, want 1", got)
	}
	if got := depth(2, 22); got != 2 {
		t.Errorf("二层深度 = %d, want 2", got)
	}
	if got := depth(2, 23); got != 3 {
		t.Errorf("三层深度 = %d, want 3", got)
	}
	if _, err := h.optionDepth(1, 21); !errors.Is(err, sql.ErrNoRows) {
		t.Errorf("跨集合父选项应返回 ErrNoRows, got %v", err)
	}
	if _, err := h.optionDepth(2, 999); !errors.Is(err, sql.ErrNoRows) {
		t.Errorf("不存在父选项应返回 ErrNoRows, got %v", err)
	}

	for value, want := range map[string]bool{"todo": true, "doing": true, "off": false, "od": false} {
		got, err := h.optionValueInUse(1, value)
		if err != nil {
			t.Fatalf("optionValueInUse(%s): %v", value, err)
		}
		if got != want {
			t.Errorf("optionValueInUse(%q) = %v, want %v", value, got, want)
		}
	}
}
