package middleware

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/c1ngular/aiformly/internal/config"
)

// DefaultCSP 内置默认策略：脚本仅同源（index.html 无内联脚本），样式允许内联
// （Vue/TDesign 运行时注入 style 属性与 <style>），图片/字体允许 data: 与 blob:，
// 禁止被嵌套与插件，表单与 base 仅同源。部署可用 security.headers.csp 覆盖。
const DefaultCSP = "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; " +
	"img-src 'self' data: blob:; font-src 'self' data:; connect-src 'self'; " +
	"object-src 'none'; base-uri 'self'; form-action 'self'; frame-ancestors 'none'"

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
			// CSP 缺省开启（nil = 未配置）；显式 csp_enabled: false 才关闭
			if cfg.Security.Headers.CSPEnabled == nil || *cfg.Security.Headers.CSPEnabled {
				policy := strings.TrimSpace(cfg.Security.Headers.CSP)
				if policy == "" {
					policy = DefaultCSP
				}
				h.Set("Content-Security-Policy", policy)
			}
			next.ServeHTTP(w, r)
		})
	}
}
