package api

import (
	"database/sql"
	"encoding/json"
	"net/http/httptest"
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

// newFieldsPM 权限矩阵（ListByType 需按 view 作用域收口）。
func newFieldsPM(t *testing.T, handle *sql.DB) *permissions.Manager {
	t.Helper()
	pm, err := permissions.NewManager(handle)
	if err != nil {
		t.Fatalf("加载权限矩阵: %v", err)
	}
	return pm
}

// TestCheckUploadSizeCap 上传类字段 config.max_size_mb ≤ 对应类别全局上限
// （字段保存时拒绝；非上传类型与未配置全局上限的类别放行）。
func TestCheckUploadSizeCap(t *testing.T) {
	cfg := &config.Config{}
	cfg.Security.Upload.MaxSizeMB = map[string]int{"document": 50}
	h := NewFields(cfg, nil, nil)
	docDef, _ := fields.Get("document")
	textDef, _ := fields.Get("text")

	// 非上传类型：放行
	if w := rec(t); !h.checkUploadSizeCap(w, textDef, `{"max_length":200}`) || w.Body.Len() != 0 {
		t.Error("非上传类型应放行")
	}

	// document 恰在全局上限：放行
	if w := rec(t); !h.checkUploadSizeCap(w, docDef, `{"max_size_mb":50,"max_count":5}`) || w.Body.Len() != 0 {
		t.Error("字段上限 = 全局上限应放行")
	}

	// 超过全局上限：400 + 提示文案
	w := rec(t)
	if h.checkUploadSizeCap(w, docDef, `{"max_size_mb":51,"max_count":5}`) {
		t.Error("字段上限超过全局上限应拒绝")
	}
	if w.Code != 400 || !strings.Contains(w.Body.String(), "全局上限") {
		t.Errorf("拒绝响应 = %d %s, want 400 + 全局上限提示", w.Code, w.Body.String())
	}
}

// rec 干净的响应记录器（Code=0 表示尚未写入，即校验通过未触发响应）。
func rec(t *testing.T) *httptest.ResponseRecorder {
	t.Helper()
	return httptest.NewRecorder()
}

// TestFieldsListByType 列表接口回归：SELECT 列数必须与 scanField 一致
// （曾因多写一列 tips 导致 Scan 失败、列表恒 500）。
func TestFieldsListByType(t *testing.T) {
	handle, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("打开内存库: %v", err)
	}
	defer handle.Close()
	if err := db.Migrate(handle, migrations.FS); err != nil {
		t.Fatalf("迁移: %v", err)
	}
	res, err := handle.Exec(`INSERT INTO registry_types (code, name) VALUES ('demo', '演示')`)
	if err != nil {
		t.Fatalf("建类型: %v", err)
	}
	typeID, _ := res.LastInsertId()
	if _, err := handle.Exec(`
		INSERT INTO fields (registry_type_id, key, name, tips, default_value, field_type, required, unique_flag, option_set_id, config, sort_order, enabled)
		VALUES (?, 'title', '标题', '必填项', '默认值', 'text', 0, 0, NULL, '{}', 0, 1),
		       (?, 'count', '数量', '', '', 'number', 0, 0, NULL, '{}', 1, 1)`,
		typeID, typeID); err != nil {
		t.Fatalf("建字段: %v", err)
	}

	h := NewFields(&config.Config{}, handle, newFieldsPM(t, handle))
	w := httptest.NewRecorder()
	r := httptest.NewRequest("GET", "/api/registry-types/1/fields", nil)
	r.SetPathValue("id", "1")
	r = r.WithContext(middleware.ContextWithUser(r.Context(),
		&middleware.User{ID: 1, Role: middleware.RoleAdmin}))
	h.ListByType(w, r)
	if w.Code != 200 {
		t.Fatalf("ListByType = %d %s, want 200", w.Code, w.Body.String())
	}
	var list []map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil {
		t.Fatalf("响应不是 JSON 数组: %v", err)
	}
	if len(list) != 2 {
		t.Fatalf("返回 %d 个字段, want 2", len(list))
	}
	for _, f := range list {
		if _, ok := f["tips"]; !ok {
			t.Error("响应缺少 tips 字段")
		}
		if _, ok := f["default_value"]; !ok {
			t.Error("响应缺少 default_value 字段")
		}
	}
	if list[0]["tips"] != "必填项" || list[0]["default_value"] != "默认值" {
		t.Errorf("tips/default_value 回读不一致: %v", list[0])
	}
	if !strings.Contains(w.Body.String(), `"field_type":"text"`) {
		t.Errorf("响应缺少 field_type: %s", w.Body.String())
	}
}
