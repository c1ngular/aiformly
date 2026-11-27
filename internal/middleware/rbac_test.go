package middleware

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"gitea.f.lijiang.cn/ushow/dutymgr/internal/config"
)

func authzCfg(enabled bool) *config.Config {
	return &config.Config{Authorization: config.AuthorizationConfig{Enabled: enabled}}
}

func requestWithUser(u *User) *http.Request {
	r := httptest.NewRequest("GET", "/", nil)
	if u != nil {
		r = r.WithContext(context.WithValue(r.Context(), ctxKeyUser, u))
	}
	return r
}

func runHandler(h http.Handler, r *http.Request) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	return rec
}

// TestRequireAdmin 管理员校验：关闭鉴权全放行；开启后 normal 403、admin 放行、无用户 401。
func TestRequireAdmin(t *testing.T) {
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) })

	// 开关关闭：不做校验（开发模式）
	rec := runHandler(RequireAdmin(authzCfg(false))(next), requestWithUser(&User{Role: RoleNormal}))
	if rec.Code != http.StatusOK {
		t.Errorf("鉴权关闭时应放行, got %d", rec.Code)
	}

	cfg := authzCfg(true)
	h := RequireAdmin(cfg)(next)

	rec = runHandler(h, requestWithUser(&User{Role: RoleNormal}))
	if rec.Code != http.StatusForbidden {
		t.Errorf("normal 应 403, got %d", rec.Code)
	}
	rec = runHandler(h, requestWithUser(&User{Role: RoleAdmin}))
	if rec.Code != http.StatusOK {
		t.Errorf("admin 应放行, got %d", rec.Code)
	}
	rec = runHandler(h, requestWithUser(&User{Role: RoleSuperAdmin}))
	if rec.Code != http.StatusOK {
		t.Errorf("superadmin 应放行（管理员及以上）, got %d", rec.Code)
	}
	rec = runHandler(h, requestWithUser(nil))
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("无用户上下文应 401, got %d", rec.Code)
	}
}

// TestRequireSuperAdmin 超管校验：admin 与 normal 均 403。
func TestRequireSuperAdmin(t *testing.T) {
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) })
	cfg := authzCfg(true)
	h := RequireSuperAdmin(cfg)(next)

	if rec := runHandler(h, requestWithUser(&User{Role: RoleAdmin})); rec.Code != http.StatusForbidden {
		t.Errorf("admin 应 403, got %d", rec.Code)
	}
	if rec := runHandler(h, requestWithUser(&User{Role: RoleNormal})); rec.Code != http.StatusForbidden {
		t.Errorf("normal 应 403, got %d", rec.Code)
	}
	if rec := runHandler(h, requestWithUser(&User{Role: RoleSuperAdmin})); rec.Code != http.StatusOK {
		t.Errorf("superadmin 应放行, got %d", rec.Code)
	}
	// 关闭鉴权时放行
	if rec := runHandler(RequireSuperAdmin(authzCfg(false))(next), requestWithUser(nil)); rec.Code != http.StatusOK {
		t.Errorf("鉴权关闭时应放行, got %d", rec.Code)
	}
}

// TestUserHelpers IsAdmin / IsSuperAdmin 层级语义。
func TestUserHelpers(t *testing.T) {
	super := &User{Role: RoleSuperAdmin}
	admin := &User{Role: RoleAdmin}
	normal := &User{Role: RoleNormal}

	if !super.IsSuperAdmin() || !super.IsAdmin() {
		t.Error("superadmin 应同时满足 IsSuperAdmin/IsAdmin")
	}
	if admin.IsSuperAdmin() || !admin.IsAdmin() {
		t.Error("admin 应满足 IsAdmin 但不满足 IsSuperAdmin")
	}
	if normal.IsAdmin() || normal.IsSuperAdmin() {
		t.Error("normal 不应满足任何管理判定")
	}
}
