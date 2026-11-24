package middleware

import (
	"net/http"
	"strconv"

	"gitea.f.lijiang.cn/ushow/dutymgr/internal/config"
)

// SecurityHeaders 按 app.yaml security.headers 设置安全响应头。
func SecurityHeaders(cfg *config.Config) Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			h := w.Header()
			if cfg.TLS.Enabled && cfg.Security.Headers.HSTSEnabled {
				h.Set("Strict-Transport-Security",
					"max-age="+strconv.Itoa(cfg.Security.Headers.HSTSMaxAge)+"; includeSubDomains")
			}
			if cfg.Security.Headers.ContentTypeOptions {
				h.Set("X-Content-Type-Options", "nosniff")
			}
			if cfg.Security.Headers.FrameOptions != "" {
				h.Set("X-Frame-Options", cfg.Security.Headers.FrameOptions)
			}
			if cfg.Security.Headers.ReferrerPolicy != "" {
				h.Set("Referrer-Policy", cfg.Security.Headers.ReferrerPolicy)
			}
			next.ServeHTTP(w, r)
		})
	}
}
