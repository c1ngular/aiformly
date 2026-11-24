package middleware

import (
	"net/http"

	"gitea.f.lijiang.cn/ushow/dutymgr/internal/auth"
	"gitea.f.lijiang.cn/ushow/dutymgr/internal/config"
)

// CSRF 防护：对写操作校验 X-CSRF-Token 头与 Cookie 中的 token 一致（double-submit）。
// 登录时由服务端同时下发会话 Cookie 与 CSRF Cookie。
func CSRF(cfg *config.Config) Middleware {
	csrfCookie := cfg.Security.Session.CookieName + "_csrf"
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !cfg.Security.CSRF.Enabled {
				next.ServeHTTP(w, r)
				return
			}
			switch r.Method {
			case http.MethodGet, http.MethodHead, http.MethodOptions:
				next.ServeHTTP(w, r)
				return
			}

			cookie, err := r.Cookie(csrfCookie)
			token := r.Header.Get("X-CSRF-Token")
			if err != nil || token == "" || !auth.CSRFTokenEqual(cookie.Value, token) {
				writeError(w, http.StatusForbidden, "CSRF 校验失败")
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}
