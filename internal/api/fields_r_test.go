package api

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/c1ngular/aiformly/internal/config"
	"github.com/c1ngular/aiformly/internal/db"
	"github.com/c1ngular/aiformly/internal/fields"
	"github.com/c1ngular/aiformly/internal/middleware"
	"github.com/c1ngular/aiformly/migrations"

	_ "modernc.org/sqlite"
)

// newRFieldsDB 建内存库并全量迁移，预置字段管理场景：
// 类型 1 demo / 类型 2 other；选项集 10 colors(list: red/blue)、11 org(tree)；
// 字段：1 title(text, 有值)、2 dup(text, 两条重复值)、3 mail(email, 无值)、
// 4 color(select→colors, 有值)、5 other(text, 属类型 2)。
func newRFieldsDB(t *testing.T) *sql.DB {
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
		`INSERT INTO registry_types (id, code, name) VALUES (1, 'demo', '演示'), (2, 'other', '另一类型')`,
		`INSERT INTO option_sets (id, code, name, kind) VALUES (10, 'colors', '颜色', 'list'), (11, 'org', '组织', 'tree')`,
		`INSERT INTO options (id, option_set_id, label, value, sort_order) VALUES
			(101, 10, '红色', 'red', 0), (102, 10, '蓝色', 'blue', 1)`,
		`INSERT INTO fields (id, registry_type_id, key, name, field_type, option_set_id, sort_order) VALUES
			(1, 1, 'title', '标题', 'text', NULL, 0),
			(2, 1, 'dup', '重复', 'text', NULL, 1),
			(3, 1, 'mail', '邮箱', 'email', NULL, 2),
			(4, 1, 'color', '颜色', 'select', 10, 3),
			(5, 2, 'other', '其他', 'text', NULL, 0)`,
		`INSERT INTO entries (id, registry_type_id, created_by, updated_by) VALUES (1, 1, 1, 1), (2, 1, 1, 1)`,
		`INSERT INTO entry_values (entry_id, field_id, value) VALUES
			(1, 1, '陈晓'), (1, 2, 'dup'), (2, 2, 'dup'), (1, 4, 'red')`,
	}
	for _, s := range seed {
		if _, err := handle.Exec(s); err != nil {
			t.Fatalf("预置数据: %v: %s", err, s)
		}
	}
	return handle
}

// newRFieldsCfg 字段处理器配置：上传全局上限 document 50MB / image 10MB，审计关闭。
func newRFieldsCfg() *config.Config {
	cfg := &config.Config{}
	cfg.Security.Upload.MaxSizeMB = map[string]int{"document": 50, "image": 10}
	return cfg
}

// newRFields 构造 Fields 处理器。
func newRFields(t *testing.T, handle *sql.DB) *Fields {
	t.Helper()
	return NewFields(newRFieldsCfg(), handle, newFieldsPM(t, handle))
}

// getRFieldBody 解析字段对象响应。
func getRFieldBody(t *testing.T, w *httptest.ResponseRecorder) Field {
	t.Helper()
	var f Field
	if err := json.Unmarshal(w.Body.Bytes(), &f); err != nil {
		t.Fatalf("解析响应: %v", err)
	}
	return f
}

// TestRFieldsCreateText 创建文本字段：类型内自动排序、默认启用、
// tips 去空白、config 按 schema 规范化。
func TestRFieldsCreateText(t *testing.T) {
	handle := newRFieldsDB(t)
	h := newRFields(t, handle)
	sys := &middleware.User{ID: 1, Role: middleware.RoleSystemAdmin}

	body := `{"key":"nickname","name":"昵称","tips":" 提示 ","field_type":"text","required":true,"config":{"max_length":100}}`
	w := getRCall(t, h.Create, http.MethodPost, "/api/registry-types/{id}/fields", "1", sys, body)
	if w.Code != http.StatusOK {
		t.Fatalf("Create = %d: %s", w.Code, w.Body.String())
	}
	f := getRFieldBody(t, w)
	if f.ID == 0 || f.Key != "nickname" || f.RegistryTypeID != 1 {
		t.Errorf("响应 = %+v", f)
	}
	if f.SortOrder != 4 {
		t.Errorf("sort_order = %d, want 4（类型内 MAX+1）", f.SortOrder)
	}
	if !f.Required || !f.Enabled || f.Unique {
		t.Errorf("required/enabled/unique = %v/%v/%v, want true/true/false", f.Required, f.Enabled, f.Unique)
	}
	if f.Tips != "提示" {
		t.Errorf("tips 应去空白: %q", f.Tips)
	}
	if !strings.Contains(string(f.Config), `"max_length":100`) {
		t.Errorf("config 未规范化: %s", f.Config)
	}
}

// TestRFieldsCreateErrors 字段创建校验分支：名称/key/类型/config/重复 key、
// 选项集引用、唯一白名单、上传上限、默认值合法性。
func TestRFieldsCreateErrors(t *testing.T) {
	handle := newRFieldsDB(t)
	h := newRFields(t, handle)
	sys := &middleware.User{ID: 1, Role: middleware.RoleSystemAdmin}
	cases := []struct {
		name     string
		body     string
		wantCode int
		wantMsg  string
	}{
		{"名称空白", `{"key":"a1","name":" ","field_type":"text"}`, 400, "字段名称"},
		{"key数字开头", `{"key":"1abc","name":"n","field_type":"text"}`, 400, "字段标识"},
		{"key含连字符", `{"key":"a-b","name":"n","field_type":"text"}`, 400, "字段标识"},
		{"key超长", `{"key":"` + strings.Repeat("a", 65) + `","name":"n","field_type":"text"}`, 400, "字段标识"},
		{"tips超长", `{"key":"a2","name":"n","field_type":"text","tips":"` + strings.Repeat("字", 201) + `"}`, 400, "字段说明"},
		{"类型不存在", `{"key":"a3","name":"n","field_type":"nope"}`, 400, "不支持的字段类型"},
		{"未知config键", `{"key":"a4","name":"n","field_type":"text","config":{"bogus":1}}`, 400, "不支持配置项"},
		{"config越界", `{"key":"a5","name":"n","field_type":"text","config":{"max_length":0}}`, 400, "不能小于"},
		{"重复key", `{"key":"title","name":"n","field_type":"text"}`, 409, "已存在"},
		{"单选缺选项集", `{"key":"a6","name":"n","field_type":"select"}`, 400, "必须关联选项集"},
		{"选项集不存在", `{"key":"a7","name":"n","field_type":"select","option_set_id":999}`, 400, "关联的选项集不存在"},
		{"唯一白名单", `{"key":"a8","name":"n","field_type":"rate","unique":true}`, 400, "不支持唯一约束"},
		{"上传超全局上限", `{"key":"a9","name":"n","field_type":"document","config":{"max_size_mb":51}}`, 400, "全局上限"},
		{"多选不支持默认值", `{"key":"b1","name":"n","field_type":"multiselect","option_set_id":10,"default_value":"red"}`, 400, "不支持默认值"},
		{"单选默认值不在集合", `{"key":"b2","name":"n","field_type":"select","option_set_id":10,"default_value":"purple"}`, 400, "默认值不合法"},
		{"上传不支持默认值", `{"key":"b3","name":"n","field_type":"image","default_value":"1"}`, 400, "不支持默认值"},
	}
	for _, c := range cases {
		w := getRCall(t, h.Create, http.MethodPost, "/api/registry-types/{id}/fields", "1", sys, c.body)
		if w.Code != c.wantCode || !strings.Contains(w.Body.String(), c.wantMsg) {
			t.Errorf("%s: = %d %s, want %d 含 %q", c.name, w.Code, w.Body.String(), c.wantCode, c.wantMsg)
		}
	}
}

// TestRFieldsCreateSelect 选项集引用语义：单选挂集合并校验默认值；
// 其他类型即使传入 option_set_id 也被清空；上传类恰在全局上限放行。
func TestRFieldsCreateSelect(t *testing.T) {
	handle := newRFieldsDB(t)
	h := newRFields(t, handle)
	sys := &middleware.User{ID: 1, Role: middleware.RoleSystemAdmin}

	w := getRCall(t, h.Create, http.MethodPost, "/api/registry-types/{id}/fields", "1", sys,
		`{"key":"pick","name":"单选","field_type":"select","option_set_id":10,"default_value":"red"}`)
	if w.Code != http.StatusOK {
		t.Fatalf("单选创建 = %d: %s", w.Code, w.Body.String())
	}
	if f := getRFieldBody(t, w); f.OptionSetID == nil || *f.OptionSetID != 10 {
		t.Errorf("option_set_id = %v, want 10", f.OptionSetID)
	}

	w = getRCall(t, h.Create, http.MethodPost, "/api/registry-types/{id}/fields", "1", sys,
		`{"key":"plain","name":"文本","field_type":"text","option_set_id":10}`)
	if w.Code != http.StatusOK {
		t.Fatalf("文本创建 = %d: %s", w.Code, w.Body.String())
	}
	if f := getRFieldBody(t, w); f.OptionSetID != nil {
		t.Errorf("非选项类型 option_set_id 应清空, got %v", f.OptionSetID)
	}

	w = getRCall(t, h.Create, http.MethodPost, "/api/registry-types/{id}/fields", "1", sys,
		`{"key":"docok","name":"文档","field_type":"document","config":{"max_size_mb":50,"max_count":5}}`)
	if w.Code != http.StatusOK {
		t.Errorf("等于全局上限应放行: %d %s", w.Code, w.Body.String())
	}
}

// TestRFieldsUpdateBasics 更新落库；404/空名称/非法类型分支。
func TestRFieldsUpdateBasics(t *testing.T) {
	handle := newRFieldsDB(t)
	h := newRFields(t, handle)
	sys := &middleware.User{ID: 1, Role: middleware.RoleSystemAdmin}

	body := `{"key":"title","name":"标题改","tips":"说明","field_type":"text","required":true,"config":{"max_length":50},"sort_order":7,"enabled":true}`
	w := getRCall(t, h.Update, http.MethodPut, "/api/fields/{id}", "1", sys, body)
	if w.Code != http.StatusOK {
		t.Fatalf("Update = %d: %s", w.Code, w.Body.String())
	}
	var name, tips string
	var required, order, enabled int
	if err := handle.QueryRow(`SELECT name, tips, required, sort_order, enabled FROM fields WHERE id = 1`).
		Scan(&name, &tips, &required, &order, &enabled); err != nil {
		t.Fatalf("回读: %v", err)
	}
	if name != "标题改" || tips != "说明" || required != 1 || order != 7 || enabled != 1 {
		t.Errorf("落库 = %s/%s/%d/%d/%d", name, tips, required, order, enabled)
	}

	if w := getRCall(t, h.Update, http.MethodPut, "/api/fields/{id}", "999", sys, body); w.Code != http.StatusNotFound {
		t.Errorf("不存在字段 = %d, want 404", w.Code)
	}
	if w := getRCall(t, h.Update, http.MethodPut, "/api/fields/{id}", "1", sys, `{"key":"t","name":" ","field_type":"text"}`); w.Code != http.StatusBadRequest {
		t.Errorf("空名称 = %d, want 400", w.Code)
	}
	if w := getRCall(t, h.Update, http.MethodPut, "/api/fields/{id}", "1", sys, `{"key":"t","name":"n","field_type":"nope"}`); w.Code != http.StatusBadRequest {
		t.Errorf("非法类型 = %d, want 400", w.Code)
	}
}

// TestRFieldsUpdateTypeChange 有存量值禁止变更类型（409）；无值可换类型。
func TestRFieldsUpdateTypeChange(t *testing.T) {
	handle := newRFieldsDB(t)
	h := newRFields(t, handle)
	sys := &middleware.User{ID: 1, Role: middleware.RoleSystemAdmin}

	w := getRCall(t, h.Update, http.MethodPut, "/api/fields/{id}", "1", sys,
		`{"key":"title","name":"标题","field_type":"number"}`)
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "不能变更类型") {
		t.Errorf("有值换类型 = %d %s, want 409", w.Code, w.Body.String())
	}
	w = getRCall(t, h.Update, http.MethodPut, "/api/fields/{id}", "5", sys,
		`{"key":"other","name":"其他","field_type":"email"}`)
	if w.Code != http.StatusOK {
		t.Fatalf("无值换类型 = %d: %s, want 200", w.Code, w.Body.String())
	}
	if got := getRText(t, handle, `SELECT field_type FROM fields WHERE id = 5`); got != "email" {
		t.Errorf("field_type = %s, want email", got)
	}
}

// TestRFieldsUpdateUniqueIndex 唯一开关与索引生命周期：
// 存量重复值 409 且给出样例；无重复开启建索引；关闭删索引。
func TestRFieldsUpdateUniqueIndex(t *testing.T) {
	handle := newRFieldsDB(t)
	h := newRFields(t, handle)
	sys := &middleware.User{ID: 1, Role: middleware.RoleSystemAdmin}

	w := getRCall(t, h.Update, http.MethodPut, "/api/fields/{id}", "2", sys,
		`{"key":"dup","name":"重复","field_type":"text","unique":true}`)
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "dup") {
		t.Errorf("重复值开启唯一 = %d %s, want 409 含样例", w.Code, w.Body.String())
	}

	w = getRCall(t, h.Update, http.MethodPut, "/api/fields/{id}", "3", sys,
		`{"key":"mail","name":"邮箱","field_type":"email","unique":true}`)
	if w.Code != http.StatusOK {
		t.Fatalf("开启唯一 = %d: %s", w.Code, w.Body.String())
	}
	if n := getRCount(t, handle, `SELECT COUNT(*) FROM sqlite_master WHERE type='index' AND name='idx_ev_uniq_3'`); n != 1 {
		t.Fatal("唯一索引应已创建")
	}
	w = getRCall(t, h.Update, http.MethodPut, "/api/fields/{id}", "3", sys,
		`{"key":"mail","name":"邮箱","field_type":"email","unique":false}`)
	if w.Code != http.StatusOK {
		t.Fatalf("关闭唯一 = %d: %s", w.Code, w.Body.String())
	}
	if n := getRCount(t, handle, `SELECT COUNT(*) FROM sqlite_master WHERE type='index' AND name='idx_ev_uniq_3'`); n != 0 {
		t.Error("唯一索引应已删除")
	}
}

// TestRFieldsUpdateOptionSetRebind 单选换绑选项集：有存量值 409；同集合更新放行。
func TestRFieldsUpdateOptionSetRebind(t *testing.T) {
	handle := newRFieldsDB(t)
	h := newRFields(t, handle)
	sys := &middleware.User{ID: 1, Role: middleware.RoleSystemAdmin}

	w := getRCall(t, h.Update, http.MethodPut, "/api/fields/{id}", "4", sys,
		`{"key":"color","name":"颜色","field_type":"select","option_set_id":11}`)
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "不能换绑选项集") {
		t.Errorf("换绑选项集 = %d %s, want 409", w.Code, w.Body.String())
	}
	w = getRCall(t, h.Update, http.MethodPut, "/api/fields/{id}", "4", sys,
		`{"key":"color","name":"颜色改","field_type":"select","option_set_id":10}`)
	if w.Code != http.StatusOK {
		t.Errorf("同集合更新 = %d: %s, want 200", w.Code, w.Body.String())
	}
}

// TestRFieldsUpdateOmittedEnabled Update 省略 enabled：保持数据库现值
// （部分更新语义，启用/停用字段均不因省略而被改动）。
func TestRFieldsUpdateOmittedEnabled(t *testing.T) {
	handle := newRFieldsDB(t)
	h := newRFields(t, handle)
	sys := &middleware.User{ID: 1, Role: middleware.RoleSystemAdmin}

	// 启用字段（3 mail）：省略 enabled 保持启用
	w := getRCall(t, h.Update, http.MethodPut, "/api/fields/{id}", "3", sys,
		`{"key":"mail","name":"邮箱改","field_type":"email"}`)
	if w.Code != http.StatusOK {
		t.Fatalf("Update 启用字段 = %d: %s", w.Code, w.Body.String())
	}
	if enabled := getRCount(t, handle, `SELECT enabled FROM fields WHERE id = 3`); enabled != 1 {
		t.Errorf("省略 enabled 启用字段应保持 1, got %d", enabled)
	}

	// 停用字段（5 other 置停用后）：省略 enabled 保持停用
	if _, err := handle.Exec(`UPDATE fields SET enabled = 0 WHERE id = 5`); err != nil {
		t.Fatalf("置停用: %v", err)
	}
	w = getRCall(t, h.Update, http.MethodPut, "/api/fields/{id}", "5", sys,
		`{"key":"other","name":"其他改","field_type":"text"}`)
	if w.Code != http.StatusOK {
		t.Fatalf("Update 停用字段 = %d: %s", w.Code, w.Body.String())
	}
	if enabled := getRCount(t, handle, `SELECT enabled FROM fields WHERE id = 5`); enabled != 0 {
		t.Errorf("省略 enabled 停用字段应保持 0, got %d", enabled)
	}
}

// TestRFieldsDelete 删除：有存量值 409；无值删除并同步清理唯一索引；404/400 分支。
func TestRFieldsDelete(t *testing.T) {
	handle := newRFieldsDB(t)
	h := newRFields(t, handle)
	sys := &middleware.User{ID: 1, Role: middleware.RoleSystemAdmin}

	if w := getRCall(t, h.Delete, http.MethodDelete, "/api/fields/{id}", "1", sys, ""); w.Code != http.StatusConflict {
		t.Errorf("有值字段删除 = %d %s, want 409", w.Code, w.Body.String())
	}
	if w := getRCall(t, h.Update, http.MethodPut, "/api/fields/{id}", "3", sys,
		`{"key":"mail","name":"邮箱","field_type":"email","unique":true}`); w.Code != http.StatusOK {
		t.Fatalf("前置开启唯一 = %d: %s", w.Code, w.Body.String())
	}
	w := getRCall(t, h.Delete, http.MethodDelete, "/api/fields/{id}", "3", sys, "")
	if w.Code != http.StatusOK {
		t.Fatalf("删除 = %d: %s", w.Code, w.Body.String())
	}
	if n := getRCount(t, handle, `SELECT COUNT(*) FROM fields WHERE id = 3`); n != 0 {
		t.Error("字段应已删除")
	}
	if n := getRCount(t, handle, `SELECT COUNT(*) FROM sqlite_master WHERE type='index' AND name='idx_ev_uniq_3'`); n != 0 {
		t.Error("唯一索引应同步删除")
	}
	if w := getRCall(t, h.Delete, http.MethodDelete, "/api/fields/{id}", "999", sys, ""); w.Code != http.StatusNotFound {
		t.Errorf("不存在字段 = %d, want 404", w.Code)
	}
	if w := getRCall(t, h.Delete, http.MethodDelete, "/api/fields/{id}", "x", sys, ""); w.Code != http.StatusBadRequest {
		t.Errorf("非法 ID = %d, want 400", w.Code)
	}
}

// TestRFieldsSort 排序：按提交顺序重排 sort_order；跨类型字段 400 且回滚。
func TestRFieldsSort(t *testing.T) {
	handle := newRFieldsDB(t)
	h := newRFields(t, handle)
	sys := &middleware.User{ID: 1, Role: middleware.RoleSystemAdmin}

	w := getRCall(t, h.Sort, http.MethodPut, "/api/registry-types/{id}/fields/sort", "1", sys, `{"ids":[3,1,4]}`)
	if w.Code != http.StatusOK {
		t.Fatalf("Sort = %d: %s", w.Code, w.Body.String())
	}
	for id, want := range map[int64]int{3: 0, 1: 1, 4: 2} {
		var order int
		if err := handle.QueryRow(`SELECT sort_order FROM fields WHERE id = ?`, id).Scan(&order); err != nil {
			t.Fatalf("回读: %v", err)
		}
		if order != want {
			t.Errorf("字段 %d sort_order = %d, want %d", id, order, want)
		}
	}

	// 跨类型字段：400 且整体回滚（字段 2 排序回到原值 1）
	w = getRCall(t, h.Sort, http.MethodPut, "/api/registry-types/{id}/fields/sort", "1", sys, `{"ids":[2,5]}`)
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "不属于该信息类型") {
		t.Errorf("跨类型排序 = %d %s, want 400", w.Code, w.Body.String())
	}
	var order int
	if err := handle.QueryRow(`SELECT sort_order FROM fields WHERE id = 2`).Scan(&order); err != nil {
		t.Fatalf("回读: %v", err)
	}
	if order != 1 {
		t.Errorf("失败排序应回滚, 字段 2 sort_order = %d, want 1", order)
	}
	// 不存在的字段：400
	if w := getRCall(t, h.Sort, http.MethodPut, "/api/registry-types/{id}/fields/sort", "1", sys, `{"ids":[999]}`); w.Code != http.StatusBadRequest {
		t.Errorf("不存在字段 = %d, want 400", w.Code)
	}
}

// TestRFieldsHelpers typeExists/optionSetExists/defaultAllowed 行为。
func TestRFieldsHelpers(t *testing.T) {
	handle := newRFieldsDB(t)
	h := newRFields(t, handle)

	if !h.typeExists(rec(t), 1) {
		t.Error("存在的类型应返回 true")
	}
	w := rec(t)
	if h.typeExists(w, 999) || w.Code != http.StatusNotFound {
		t.Errorf("不存在类型应写 404, got %d", w.Code)
	}
	if !h.optionSetExists(rec(t), 10) {
		t.Error("存在的选项集应返回 true")
	}
	w = rec(t)
	if h.optionSetExists(w, 999) || w.Code != http.StatusBadRequest {
		t.Errorf("不存在选项集应写 400, got %d", w.Code)
	}

	textDef, _ := fields.Get("text")
	msDef, _ := fields.Get("multiselect")
	drDef, _ := fields.Get("daterange")
	trDef, _ := fields.Get("timerange")
	imgDef, _ := fields.Get("image")
	if !defaultAllowed(textDef) {
		t.Error("text 应支持默认值")
	}
	for name, def := range map[string]*fields.FieldTypeDef{
		"multiselect": msDef, "daterange": drDef, "timerange": trDef, "image": imgDef,
	} {
		if defaultAllowed(def) {
			t.Errorf("%s 不应支持默认值", name)
		}
	}
}
