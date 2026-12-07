package app

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/c1ngular/aiformly/internal/license"
	"github.com/c1ngular/aiformly/internal/middleware"
	"github.com/c1ngular/aiformly/internal/permissions"
)

// CSRF 矩阵：每条写路由（POST/PUT/DELETE）在「缺 CSRF 头」与「头与 Cookie
// 不一致」两种情况下都必须 403；公开登录端点豁免（无会话无 CSRF）。
// 从路由声明表（newRouter 返回的 routeRegistry.specs）驱动，新增写路由
// 未做 CSRF 校验即测试失败——与 RoleMatrix 的完整性门禁同一思路。

// TestRouterCSRFMatrix 逐写路由断言 CSRF double-submit 校验。
func TestRouterCSRFMatrix(t *testing.T) {
	cfg, _, handle := newTestEnv(t)

	pm, err := permissions.NewManager(handle)
	if err != nil {
		t.Fatalf("加载权限矩阵: %v", err)
	}
	router, rr := newRouter(cfg, handle, license.NewManager(nil, cfg.License.File, nil), pm)

	// systemadmin 会话：守卫全放行，确保 CSRF 检查先于一切业务逻辑被触发
	id := seedUser(t, handle, "csrf_matrix_sa", middleware.RoleSystemAdmin)
	token, csrf := makeSession(t, handle, cfg, id)

	// resolvedPath 把路由声明的路径参数替换为占位实参：
	// CSRF 中间件位于 /api/ 链的 Session 之后、业务 handler 之前，
	// 校验失败时请求不会进入 handler，路径参数无需真实存在。
	resolvedPath := func(pattern string) string {
		repl := map[string]string{
			"{id}":   "999999",
			"{key}":  "csrf-no-such-role",
			"{name}": "backup-20260101T000000.db",
		}
		for k, v := range repl {
			pattern = strings.ReplaceAll(pattern, k, v)
		}
		return pattern
	}

	var writeRoutes int
	for _, s := range rr.specs {
		if s.Guard == guardPublic {
			continue // 公开登录端点豁免，单独验证
		}
		if s.Method != http.MethodPost && s.Method != http.MethodPut && s.Method != http.MethodDelete {
			continue
		}
		writeRoutes++
		target := resolvedPath(s.Pattern)

		// 情形一：有会话 Cookie 但完全没有 CSRF 头 → 403
		req := httptest.NewRequest(s.Method, target, nil)
		req.AddCookie(&http.Cookie{Name: cfg.Security.Session.CookieName, Value: token})
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Errorf("%s %s 缺 CSRF 头 = %d, want 403", s.Method, s.Pattern, rec.Code)
		}

		// 情形二：Cookie 携带正确 CSRF 值但请求头值与之不一致 → 403
		req = httptest.NewRequest(s.Method, target, nil)
		req.AddCookie(&http.Cookie{Name: cfg.Security.Session.CookieName, Value: token})
		req.AddCookie(&http.Cookie{Name: cfg.Security.Session.CookieName + "_csrf", Value: csrf})
		req.Header.Set("X-CSRF-Token", "mismatched-csrf-value")
		rec = httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Errorf("%s %s CSRF 头不一致 = %d, want 403", s.Method, s.Pattern, rec.Code)
		}
	}
	if writeRoutes == 0 {
		t.Fatal("未从路由声明中解析到任何写路由（路由装配异常？）")
	}

	// 对照组：头与 Cookie 一致时写路由可达（Logout 200 且会话随之失效）
	req := httptest.NewRequest(http.MethodPost, "/api/auth/logout", nil)
	req.AddCookie(&http.Cookie{Name: cfg.Security.Session.CookieName, Value: token})
	req.AddCookie(&http.Cookie{Name: cfg.Security.Session.CookieName + "_csrf", Value: csrf})
	req.Header.Set("X-CSRF-Token", csrf)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Errorf("带正确 CSRF 的注销 = %d, want 200", rec.Code)
	}
}

// TestRouterCSRFMatrixPublicLoginExempt 公开登录端点不走 authed 链，
// 无 CSRF 头时直达业务层（坏凭据 401 而非 CSRF 403）。
func TestRouterCSRFMatrixPublicLoginExempt(t *testing.T) {
	cfg, router, handle := newTestEnv(t)

	seedUser(t, handle, "csrf_login_sa", middleware.RoleSystemAdmin)
	rec := doReq(t, router, cfg, http.MethodPost, "/api/auth/login", "", "",
		`{"username":"csrf_login_sa","password":"wrong-password"}`)
	if rec.Code == http.StatusForbidden {
		t.Error("公开登录不应被 CSRF 拦截（登录前无会话可保护）")
	}
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("公开登录坏凭据 = %d, want 401", rec.Code)
	}
}
