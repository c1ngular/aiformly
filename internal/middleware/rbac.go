package middleware

import (
	"net/http"
	"slices"

	"gitea.f.lijiang.cn/ushow/dutymgr/internal/config"
)

// RequirePermission 按 RBAC 权限码校验当前用户，默认拒绝。
// 需在 Session 中间件之后使用（依赖 context 中的用户信息）。
func RequirePermission(cfg *config.Config, code string) Middleware {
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
			if !slices.Contains(u.Permissions, code) {
				writeError(w, http.StatusForbidden, "无权限执行此操作")
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}
