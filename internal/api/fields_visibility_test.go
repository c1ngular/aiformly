package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/c1ngular/aiformly/internal/middleware"
)

func itoa(n int64) string {
	b, _ := json.Marshal(n)
	return string(b)
}

// ---------- 字段保存：显示条件校验与回读 ----------

// TestVisibilityCreateAndRoundTrip 创建带显示条件的字段：条件随响应回读、
// 入库 JSON 与提交一致。
func TestVisibilityCreateAndRoundTrip(t *testing.T) {
	handle := newRFieldsDB(t)
	h := newRFields(t, handle)
	sys := &middleware.User{ID: 1, Role: middleware.RoleSystemAdmin}

	body := `{"key":"detail","name":"详情","field_type":"text","visibility":{"source_field_id":4,"values":["red"]}}`
	w := getRCall(t, h.Create, http.MethodPost, "/api/registry-types/{id}/fields", "1", sys, body)
	if w.Code != http.StatusOK {
		t.Fatalf("Create = %d: %s", w.Code, w.Body.String())
	}
	f := getRFieldBody(t, w)
	if f.Visibility == nil || f.Visibility.SourceFieldID != 4 || len(f.Visibility.Values) != 1 || f.Visibility.Values[0] != "red" {
		t.Fatalf("visibility 回读 = %+v", f.Visibility)
	}
	var raw string
	if err := handle.QueryRow(`SELECT visibility FROM fields WHERE id = ?`, f.ID).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	if raw == "" {
		t.Error("visibility 未入库")
	}

	// 无条件创建：visibility 输出 null
	w = getRCall(t, h.Create, http.MethodPost, "/api/registry-types/{id}/fields", "1", sys,
		`{"key":"plain","name":"普通","field_type":"text"}`)
	if w.Code != http.StatusOK {
		t.Fatalf("无条件创建 = %d: %s", w.Code, w.Body.String())
	}
	if f := getRFieldBody(t, w); f.Visibility != nil {
		t.Errorf("无条件字段 visibility 应为 nil, got %+v", f.Visibility)
	}
}

// TestVisibilityCreateValidation 创建时的引用校验：源字段不存在/类型不符/
// 跨类型/停用/取值不在选项集/停用选项/链式引用/switch 非法取值，一律 400。
func TestVisibilityCreateValidation(t *testing.T) {
	handle := newRFieldsDB(t)
	h := newRFields(t, handle)
	sys := &middleware.User{ID: 1, Role: middleware.RoleSystemAdmin}

	// 准备：源 src2（select→10，无条件）、带条件的字段 4（→src2）、
	// 停用的源（字段 3）、停用选项 blue
	w := getRCall(t, h.Create, http.MethodPost, "/api/registry-types/{id}/fields", "1", sys,
		`{"key":"src2","name":"源二","field_type":"select","option_set_id":10}`)
	if w.Code != http.StatusOK {
		t.Fatalf("创建 src2 = %d: %s", w.Code, w.Body.String())
	}
	src2ID := getRFieldBody(t, w).ID
	if w = getRCall(t, h.Update, http.MethodPut, "/api/fields/{id}", "4", sys,
		`{"key":"color","name":"颜色","field_type":"select","option_set_id":10,"sort_order":3,"enabled":true,
		  "visibility":{"source_field_id":` + itoa(src2ID) + `,"values":["red"]}}`); w.Code != http.StatusOK {
		t.Fatalf("预置字段 4 条件 = %d: %s", w.Code, w.Body.String())
	}
	if _, err := handle.Exec(`UPDATE fields SET enabled = 0 WHERE id = 3`); err != nil {
		t.Fatal(err)
	}
	if _, err := handle.Exec(`UPDATE options SET enabled = 0 WHERE value = 'blue'`); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name string
		body string
	}{
		{"源字段不存在", `{"key":"a1","name":"甲","field_type":"text","visibility":{"source_field_id":999,"values":["red"]}}`},
		{"源字段类型不符", `{"key":"a2","name":"乙","field_type":"text","visibility":{"source_field_id":1,"values":["x"]}}`},
		{"源字段跨类型", `{"key":"a3","name":"丙","field_type":"text","visibility":{"source_field_id":5,"values":["x"]}}`},
		{"源字段已停用", `{"key":"a4","name":"丁","field_type":"text","visibility":{"source_field_id":3,"values":["x"]}}`},
		{"链式引用", `{"key":"a7","name":"庚","field_type":"text","visibility":{"source_field_id":4,"values":["red"]}}`},
		{"取值不在选项集", `{"key":"a5","name":"戊","field_type":"text","visibility":{"source_field_id":` + itoa(src2ID) + `,"values":["green"]}}`},
		{"取值是停用选项", `{"key":"a6","name":"己","field_type":"text","visibility":{"source_field_id":` + itoa(src2ID) + `,"values":["blue"]}}`},
		{"空取值", `{"key":"a8","name":"辛","field_type":"text","visibility":{"source_field_id":` + itoa(src2ID) + `,"values":[]}}`},
	}
	for _, tc := range cases {
		w := getRCall(t, h.Create, http.MethodPost, "/api/registry-types/{id}/fields", "1", sys, tc.body)
		if w.Code != http.StatusBadRequest {
			t.Errorf("%s: 应 400，得到 %d: %s", tc.name, w.Code, w.Body.String())
		}
	}

	// 是否类型源字段：取值只能为 1/0
	w = getRCall(t, h.Create, http.MethodPost, "/api/registry-types/{id}/fields", "1", sys,
		`{"key":"flag","name":"开关","field_type":"switch"}`)
	if w.Code != http.StatusOK {
		t.Fatalf("创建 switch = %d: %s", w.Code, w.Body.String())
	}
	flagID := getRFieldBody(t, w).ID
	w = getRCall(t, h.Create, http.MethodPost, "/api/registry-types/{id}/fields", "1", sys,
		`{"key":"a9","name":"壬","field_type":"text","visibility":{"source_field_id":` + itoa(flagID) + `,"values":["yes"]}}`)
	if w.Code != http.StatusBadRequest {
		t.Errorf("switch 非法取值: 应 400，得到 %d", w.Code)
	}
	w = getRCall(t, h.Create, http.MethodPost, "/api/registry-types/{id}/fields", "1", sys,
		`{"key":"a10","name":"癸","field_type":"text","visibility":{"source_field_id":` + itoa(flagID) + `,"values":["1"]}}`)
	if w.Code != http.StatusOK {
		t.Errorf("switch 合法取值: 应 200，得到 %d: %s", w.Code, w.Body.String())
	}
}

// TestVisibilityUpdateSelfRef 更新字段自身时引用自身，拒绝。
func TestVisibilityUpdateSelfRef(t *testing.T) {
	handle := newRFieldsDB(t)
	h := newRFields(t, handle)
	sys := &middleware.User{ID: 1, Role: middleware.RoleSystemAdmin}

	w := getRCall(t, h.Update, http.MethodPut, "/api/fields/{id}", "4", sys,
		`{"key":"color","name":"颜色","field_type":"select","option_set_id":10,"sort_order":3,"enabled":true,
		  "visibility":{"source_field_id":4,"values":["red"]}}`)
	if w.Code != http.StatusBadRequest {
		t.Errorf("自引用: 应 400，得到 %d: %s", w.Code, w.Body.String())
	}
}

// ---------- 更新/删除级联保护 ----------

// TestVisibilityUpdateSourceGuards 字段被显示条件引用为源时：
// 变更类型/停用/换绑选项集/新增自身条件一律 409；解除引用后放行。
func TestVisibilityUpdateSourceGuards(t *testing.T) {
	handle := newRFieldsDB(t)
	h := newRFields(t, handle)
	sys := &middleware.User{ID: 1, Role: middleware.RoleSystemAdmin}

	w := getRCall(t, h.Create, http.MethodPost, "/api/registry-types/{id}/fields", "1", sys,
		`{"key":"state","name":"状态","field_type":"select","option_set_id":10}`)
	if w.Code != http.StatusOK {
		t.Fatalf("创建源字段 = %d: %s", w.Code, w.Body.String())
	}
	srcID := getRFieldBody(t, w).ID
	w = getRCall(t, h.Create, http.MethodPost, "/api/registry-types/{id}/fields", "1", sys,
		`{"key":"reason","name":"原因","field_type":"text","visibility":{"source_field_id":` + itoa(srcID) + `,"values":["red"]}}`)
	if w.Code != http.StatusOK {
		t.Fatalf("创建条件字段 = %d: %s", w.Code, w.Body.String())
	}
	depID := getRFieldBody(t, w).ID
	dep := func(extra string) string {
		return `{"key":"state","name":"状态","field_type":"select","option_set_id":10,"sort_order":5,"enabled":true` + extra + `}`
	}
	if w := getRCall(t, h.Update, http.MethodPut, "/api/fields/{id}", itoa(srcID), sys,
		`{"key":"state","name":"状态","field_type":"text","sort_order":5,"enabled":true}`); w.Code != http.StatusConflict {
		t.Errorf("变更类型: 应 409，得到 %d: %s", w.Code, w.Body.String())
	}
	if w := getRCall(t, h.Update, http.MethodPut, "/api/fields/{id}", itoa(srcID), sys,
		strings.Replace(dep(""), `"enabled":true`, `"enabled":false`, 1)); w.Code != http.StatusConflict {
		t.Errorf("停用: 应 409，得到 %d: %s", w.Code, w.Body.String())
	}
	if w := getRCall(t, h.Update, http.MethodPut, "/api/fields/{id}", itoa(srcID), sys,
		strings.Replace(dep(""), `"option_set_id":10`, `"option_set_id":11`, 1)); w.Code != http.StatusConflict {
		t.Errorf("换绑选项集: 应 409，得到 %d: %s", w.Code, w.Body.String())
	}
	if w := getRCall(t, h.Update, http.MethodPut, "/api/fields/{id}", itoa(srcID), sys,
		dep(`,"visibility":{"source_field_id":4,"values":["red"]}`)); w.Code != http.StatusConflict {
		t.Errorf("新增自身条件: 应 409，得到 %d: %s", w.Code, w.Body.String())
	}

	// 条件字段改指向字段 4 后，源字段操作放行
	if w := getRCall(t, h.Update, http.MethodPut, "/api/fields/{id}", itoa(depID), sys,
		`{"key":"reason","name":"原因","field_type":"text","sort_order":6,"enabled":true,
		  "visibility":{"source_field_id":4,"values":["red"]}}`); w.Code != http.StatusOK {
		t.Fatalf("调整条件字段 = %d: %s", w.Code, w.Body.String())
	}
	if w := getRCall(t, h.Update, http.MethodPut, "/api/fields/{id}", itoa(srcID), sys,
		strings.Replace(dep(""), `"enabled":true`, `"enabled":false`, 1)); w.Code != http.StatusOK {
		t.Errorf("无引用后停用: 应 200，得到 %d: %s", w.Code, w.Body.String())
	}
}

// TestVisibilityDeleteCascade 删除源字段：引用它的条件字段保留，条件被清空。
func TestVisibilityDeleteCascade(t *testing.T) {
	handle := newRFieldsDB(t)
	h := newRFields(t, handle)
	sys := &middleware.User{ID: 1, Role: middleware.RoleSystemAdmin}

	w := getRCall(t, h.Create, http.MethodPost, "/api/registry-types/{id}/fields", "1", sys,
		`{"key":"state","name":"状态","field_type":"select","option_set_id":10}`)
	srcID := getRFieldBody(t, w).ID
	w = getRCall(t, h.Create, http.MethodPost, "/api/registry-types/{id}/fields", "1", sys,
		`{"key":"reason","name":"原因","field_type":"text","visibility":{"source_field_id":` + itoa(srcID) + `,"values":["red"]}}`)
	depID := getRFieldBody(t, w).ID

	if w := getRCall(t, h.Delete, http.MethodDelete, "/api/fields/{id}", itoa(srcID), sys, ""); w.Code != http.StatusOK {
		t.Fatalf("删除源字段 = %d: %s", w.Code, w.Body.String())
	}
	var vis string
	if err := handle.QueryRow(`SELECT visibility FROM fields WHERE id = ?`, depID).Scan(&vis); err != nil {
		t.Fatalf("条件字段应保留: %v", err)
	}
	if vis != "" {
		t.Errorf("条件应被级联清空, got %q", vis)
	}
}

// ---------- 选项保护 ----------

// TestVisibilityOptionGuards 选项被显示条件引用时删除/停用拒绝；改标签放行。
func TestVisibilityOptionGuards(t *testing.T) {
	handle := newRFieldsDB(t)
	oh := newROptions(t, handle)
	fh := newRFields(t, handle)
	sys := &middleware.User{ID: 1, Role: middleware.RoleSystemAdmin}

	w := getRCall(t, oh.CreateSet, http.MethodPost, "/api/option-sets", "", sys,
		`{"code":"levels","name":"等级","kind":"list"}`)
	if w.Code != http.StatusOK {
		t.Fatalf("创建选项集 = %d: %s", w.Code, w.Body.String())
	}
	var set struct {
		ID int64 `json:"id"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &set); err != nil {
		t.Fatal(err)
	}
	w = getRCall(t, oh.CreateOptions, http.MethodPost, "/api/option-sets/{id}/options", itoa(set.ID), sys,
		`{"items":[{"label":"高","value":"high"},{"label":"低","value":"low"}]}`)
	if w.Code != http.StatusOK {
		t.Fatalf("创建选项 = %d: %s", w.Code, w.Body.String())
	}
	var highID int64
	if err := handle.QueryRow(`SELECT id FROM options WHERE option_set_id = ? AND value = 'high'`, set.ID).Scan(&highID); err != nil {
		t.Fatal(err)
	}
	w = getRCall(t, fh.Create, http.MethodPost, "/api/registry-types/{id}/fields", "1", sys,
		`{"key":"level","name":"等级","field_type":"select","option_set_id":` + itoa(set.ID) + `}`)
	srcID := getRFieldBody(t, w).ID
	w = getRCall(t, fh.Create, http.MethodPost, "/api/registry-types/{id}/fields", "1", sys,
		`{"key":"why","name":"说明","field_type":"text","visibility":{"source_field_id":` + itoa(srcID) + `,"values":["high"]}}`)
	if w.Code != http.StatusOK {
		t.Fatalf("创建条件字段 = %d: %s", w.Code, w.Body.String())
	}

	if w := getRCall(t, oh.DeleteOption, http.MethodDelete, "/api/options/{id}", itoa(highID), sys, ""); w.Code != http.StatusConflict {
		t.Errorf("删除被引用选项: 应 409，得到 %d: %s", w.Code, w.Body.String())
	}
	if w := getRCall(t, oh.UpdateOption, http.MethodPut, "/api/options/{id}", itoa(highID), sys,
		`{"label":"高","color":"","sort_order":0,"enabled":false}`); w.Code != http.StatusConflict {
		t.Errorf("停用被引用选项: 应 409，得到 %d: %s", w.Code, w.Body.String())
	}
	if w := getRCall(t, oh.UpdateOption, http.MethodPut, "/api/options/{id}", itoa(highID), sys,
		`{"label":"高等级","color":"","sort_order":0,"enabled":true}`); w.Code != http.StatusOK {
		t.Errorf("改标签: 应 200，得到 %d: %s", w.Code, w.Body.String())
	}
}

// ---------- 填报校验：条件必填 ----------

// TestVisibilityEntryRequired 条件字段（required）：
// 条件命中 → 空值必填报错；未命中 → 空值放行不写行；隐藏时提交值仍入库。
func TestVisibilityEntryRequired(t *testing.T) {
	handle := newEEntriesDB(t)
	h := newEEntries(t, handle)
	u := &middleware.User{ID: 1, Role: middleware.RoleSystemAdmin}

	// 备注字段 5（required）挂条件：部门 3 = 'rd' 时显示
	if _, err := handle.Exec(
		`UPDATE fields SET visibility = '{"source_field_id":3,"values":["rd"]}' WHERE id = 5`); err != nil {
		t.Fatal(err)
	}
	maxEntry := func() int64 {
		var id int64
		if err := handle.QueryRow(`SELECT COALESCE(MAX(id), 0) FROM entries`).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}

	// 条件命中且为空 → 必填报错
	if w := getECreate(t, h, u, "1", `{"values":{"1":"甲","3":"rd","5":""}}`); w.Code != http.StatusBadRequest {
		t.Errorf("命中且空: 应 400，得到 %d: %s", w.Code, w.Body.String())
	}

	// 条件未命中且为空 → 放行，不写值行
	if w := getECreate(t, h, u, "1", `{"values":{"1":"乙","3":"pd","5":""}}`); w.Code != http.StatusOK {
		t.Fatalf("未命中且空: 应 200，得到 %d: %s", w.Code, w.Body.String())
	}
	if v := getEEntryValues(t, handle, maxEntry()); func() bool { _, ok := v["5"]; return ok }() {
		t.Errorf("隐藏字段的空值不应写行: %v", v)
	}

	// 隐藏时提交非空值 → 正常入库（隐藏 ≠ 禁止）
	if w := getECreate(t, h, u, "1", `{"values":{"1":"丙","5":"无条件提交"}}`); w.Code != http.StatusOK {
		t.Fatalf("隐藏但提交: 应 200，得到 %d: %s", w.Code, w.Body.String())
	}
	if v := getEEntryValues(t, handle, maxEntry()); v["5"] != "无条件提交" {
		t.Errorf("隐藏字段提交值应入库, got %q", v["5"])
	}

	// 更新路径：命中时清空必填值 → 拒绝
	if w := getECreate(t, h, u, "1", `{"values":{"1":"丁","3":"rd","5":"原因说明"}}`); w.Code != http.StatusOK {
		t.Fatalf("命中且填值: 应 200，得到 %d: %s", w.Code, w.Body.String())
	}
	entryID := maxEntry()
	if w := getEUpdate(t, h, u, itoa(entryID), `{"values":{"1":"丁","3":"rd","5":""}}`); w.Code != http.StatusBadRequest {
		t.Errorf("更新命中且清空: 应 400，得到 %d: %s", w.Code, w.Body.String())
	}
	if w := getEUpdate(t, h, u, itoa(entryID), `{"values":{"1":"丁","3":"pd","5":""}}`); w.Code != http.StatusOK {
		t.Errorf("更新未命中且清空: 应 200，得到 %d: %s", w.Code, w.Body.String())
	}
}
