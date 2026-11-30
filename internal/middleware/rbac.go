package middleware

import (
	"net/http"

	"github.com/c1ngular/aiformly/internal/config"
)

// RequireAdmin 校验当前用户为运营管理员及以上（systemadmin / admin，普通用户 403）。
// 需在 Session 中间件之后使用（依赖 context 中的用户信息）。
func RequireAdmin(cfg *config.Config) Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !cfg.Authorization.Enabled {
				// 开发模式关闭鉴权时放行（与原权限开关语义一致）
				next.ServeHTTP(w, r)
				return
			}
			u := FromContextUser(r.Context())
			if u == nil {
				writeError(w, http.StatusUnauthorized, "未登录")
				return
			}
			if !u.IsAdmin() {
				writeError(w, http.StatusForbidden, "仅管理员可执行此操作")
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// RequireSystemAdmin 校验当前用户为系统管理员（全权），
// 运营管理员/普通用户 403。需在 Session 中间件之后使用（依赖 context 用户）。
func RequireSystemAdmin(cfg *config.Config) Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !cfg.Authorization.Enabled {
				next.ServeHTTP(w, r)
				return
			}
			u := FromContextUser(r.Context())
			if u == nil {
				writeError(w, http.StatusUnauthorized, "未登录")
				return
			}
			if !u.IsSystemAdmin() {
				writeError(w, http.StatusForbidden, "仅系统管理员可执行此操作")
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}
