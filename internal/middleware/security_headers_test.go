package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"gitea.f.lijiang.cn/ushow/dutymgr/internal/config"
)

func headersCfg() *config.Config {
	var c config.Config
	c.TLS.Enabled = true
	c.Security.Headers = config.HeadersConfig{
		HSTSEnabled:        true,
		HSTSMaxAge:         31536000,
		ContentTypeOptions: true,
		FrameOptions:       "DENY",
		ReferrerPolicy:     "strict-origin-when-cross-origin",
	}
	return &c
}

// TestSecurityHeaders 安全响应头：TLS 开启时设置 HSTS，其余按配置。
func TestSecurityHeaders(t *testing.T) {
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) })
	rec := runHandler(SecurityHeaders(headersCfg())(next), httptest.NewRequest("GET", "/", nil))

	hsts := rec.Header().Get("Strict-Transport-Security")
	if hsts != "max-age=31536000; includeSubDomains" {
		t.Errorf("HSTS = %q", hsts)
	}
	if rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Error("应设置 nosniff")
	}
	if rec.Header().Get("X-Frame-Options") != "DENY" {
		t.Error("应设置 X-Frame-Options")
	}
	if rec.Header().Get("Referrer-Policy") != "strict-origin-when-cross-origin" {
		t.Error("应设置 Referrer-Policy")
	}
}

// TestSecurityHeadersNoTLS 非 TLS 下不设置 HSTS（HTTP 明文场景 header 无意义且有害）。
func TestSecurityHeadersNoTLS(t *testing.T) {
	cfg := headersCfg()
	cfg.TLS.Enabled = false
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) })
	rec := runHandler(SecurityHeaders(cfg)(next), httptest.NewRequest("GET", "/", nil))

	if rec.Header().Get("Strict-Transport-Security") != "" {
		t.Error("非 TLS 不应设置 HSTS")
	}
	if rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Error("其余头不受 TLS 开关影响")
	}
}

// TestSecurityHeadersEmptyConfig 空配置不设置任何头。
func TestSecurityHeadersEmptyConfig(t *testing.T) {
	var c config.Config
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) })
	rec := runHandler(SecurityHeaders(&c)(next), httptest.NewRequest("GET", "/", nil))

	for _, k := range []string{"Strict-Transport-Security", "X-Content-Type-Options", "X-Frame-Options", "Referrer-Policy"} {
		if rec.Header().Get(k) != "" {
			t.Errorf("空配置不应设置 %s", k)
		}
	}
}
