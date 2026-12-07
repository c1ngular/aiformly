package api

import (
	"database/sql"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/c1ngular/aiformly/internal/db"
	"github.com/c1ngular/aiformly/internal/middleware"
	"github.com/c1ngular/aiformly/migrations"

	_ "modernc.org/sqlite"
)

// newOptDelDB 建内存库并全量迁移，预置选项集删除场景：
// 集合 1（平铺，被类型 1 的字段 f1 引用）、集合 2（树形，无任何字段引用）。
func newOptDelDB(t *testing.T) *sql.DB {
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
		`INSERT INTO users (id, username, password_hash, display_name, role) VALUES
			(1, 'admin', 'x', '系统管理员', 'systemadmin')`,
		`INSERT INTO registry_types (id, code, name, enabled) VALUES (1, 'demo', '示例类型', 1)`,
		`INSERT INTO option_sets (id, code, name, kind) VALUES
			(1, 'dept', '部门', 'list'), (2, 'spare', '备用', 'tree')`,
		`INSERT INTO fields (id, registry_type_id, key, name, field_type, option_set_id) VALUES
			(1, 1, 'dept', '部门', 'select', 1)`,
	}
	for _, s := range seed {
		if _, err := handle.Exec(s); err != nil {
			t.Fatalf("预置数据: %v: %s", err, s)
		}
	}
	return handle
}

// newOptDel 构造 Options 处理器（审计开启，便于断言 option_set:delete 审计行）。
func newOptDel(t *testing.T, handle *sql.DB) *Options {
	t.Helper()
	return NewOptions(newUConfig(), handle, newMeManager(t, handle))
}

// newOptDelCall 以系统管理员身份调用 DeleteSet。
func newOptDelCall(t *testing.T, h *Options, id string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodDelete, "/api/option-sets/"+id, nil)
	req.SetPathValue("id", id)
	req = req.WithContext(middleware.ContextWithUser(req.Context(),
		&middleware.User{ID: 1, Role: middleware.RoleSystemAdmin, Username: "admin"}))
	rec := httptest.NewRecorder()
	h.DeleteSet(rec, req)
	return rec
}

// TestOptDeleteSetReferenced 被字段引用的选项集删除 → 409，集合保留。
func TestOptDeleteSetReferenced(t *testing.T) {
	handle := newOptDelDB(t)
	h := newOptDel(t, handle)

	rec := newOptDelCall(t, h, "1")
	if rec.Code != http.StatusConflict {
		t.Fatalf("被引用集合应 409, got %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "该选项集被字段引用") {
		t.Errorf("错误文案 = %s", rec.Body.String())
	}
	var n int
	if err := handle.QueryRow(`SELECT COUNT(*) FROM option_sets WHERE id = 1`).Scan(&n); err != nil || n != 1 {
		t.Errorf("409 后集合应保留, count=%d err=%v", n, err)
	}
}

// TestOptDeleteSetOK 无引用集合删除成功：行删除、写 option_set:delete 审计
// （detail 落集合 code）。
func TestOptDeleteSetOK(t *testing.T) {
	handle := newOptDelDB(t)
	h := newOptDel(t, handle)

	rec := newOptDelCall(t, h, "2")
	if rec.Code != http.StatusOK {
		t.Fatalf("无引用集合应 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var n int
	if err := handle.QueryRow(`SELECT COUNT(*) FROM option_sets WHERE id = 2`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("集合行应已删除, count=%d err=%v", n, err)
	}
	var detail string
	if err := handle.QueryRow(
		`SELECT detail FROM audit_logs WHERE action = 'option_set:delete'`).Scan(&detail); err != nil {
		t.Fatalf("应写 option_set:delete 审计: %v", err)
	}
	if detail != "spare" {
		t.Errorf("审计 detail = %q, want 集合 code spare", detail)
	}
}

// TestOptDeleteSetUnknownAndBadID 不存在的集合 404、非法 ID 400。
func TestOptDeleteSetUnknownAndBadID(t *testing.T) {
	handle := newOptDelDB(t)
	h := newOptDel(t, handle)

	if rec := newOptDelCall(t, h, "99"); rec.Code != http.StatusNotFound {
		t.Errorf("不存在集合应 404, got %d: %s", rec.Code, rec.Body.String())
	}
	if rec := newOptDelCall(t, h, "abc"); rec.Code != http.StatusBadRequest {
		t.Errorf("非法 ID 应 400, got %d: %s", rec.Code, rec.Body.String())
	}
	// 失败路径不写审计
	if n := getUCount(t, handle, `SELECT COUNT(*) FROM audit_logs WHERE action = 'option_set:delete'`); n != 0 {
		t.Errorf("失败路径不应写审计, got %d 行", n)
	}
}
