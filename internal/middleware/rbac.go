package middleware

import (
	"net/http"

	"gitea.f.lijiang.cn/ushow/dutymgr/internal/config"
)

// RequireAdmin 校验当前用户为管理员及以上（superadmin / admin，普通用户 403）。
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

// RequireSuperAdmin 校验当前用户为超级管理员（管理员/普通用户 403）。
// 用于类型管理、用户管理（全角色分配）、系统管理等配置类操作。
func RequireSuperAdmin(cfg *config.Config) Middleware {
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
			if !u.IsSuperAdmin() {
				writeError(w, http.StatusForbidden, "仅超级管理员可执行此操作")
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}
