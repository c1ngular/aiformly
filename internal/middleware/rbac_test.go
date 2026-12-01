package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// runHandler 执行 handler 并返回响应记录器（middleware 测试共用）。
func runHandler(h http.Handler, r *http.Request) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	return rec
}

// TestUserHelpers IsAdmin / IsSystemAdmin 层级语义。
func TestUserHelpers(t *testing.T) {
	sys := &User{Role: RoleSystemAdmin}
	admin := &User{Role: RoleAdmin}
	normal := &User{Role: RoleNormal}

	if !sys.IsSystemAdmin() || !sys.IsAdmin() {
		t.Error("systemadmin 应同时满足 IsSystemAdmin/IsAdmin")
	}
	if admin.IsSystemAdmin() || !admin.IsAdmin() {
		t.Error("admin 应满足 IsAdmin 但不满足 IsSystemAdmin")
	}
	if normal.IsAdmin() || normal.IsSystemAdmin() {
		t.Error("normal 不应满足任何管理判定")
	}
}
