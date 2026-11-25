package middleware

import (
	"net/http"

	"gitea.f.lijiang.cn/ushow/dutymgr/internal/config"
)

// RequireAdmin 校验当前用户为管理员（普通用户返回 403）。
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
