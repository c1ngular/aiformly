package middleware

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/c1ngular/aiformly/internal/config"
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

// TestSecurityHeadersCSP CSP 缺省开启（nil = 未配置）：下发内置默认策略；
// 显式 csp_enabled: false 关闭；csp 字段可整体覆盖。
func TestSecurityHeadersCSP(t *testing.T) {
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) })

	// 未配置：下发内置策略
	rec := runHandler(SecurityHeaders(headersCfg())(next), httptest.NewRequest("GET", "/", nil))
	csp := rec.Header().Get("Content-Security-Policy")
	if csp == "" {
		t.Fatal("未配置时应下发默认 CSP")
	}
	for _, must := range []string{"default-src 'self'", "script-src 'self'", "frame-ancestors 'none'", "object-src 'none'"} {
		if !strings.Contains(csp, must) {
			t.Errorf("默认 CSP 应含 %q: %s", must, csp)
		}
	}

	// 显式关闭
	off := headersCfg()
	no := false
	off.Security.Headers.CSPEnabled = &no
	rec = runHandler(SecurityHeaders(off)(next), httptest.NewRequest("GET", "/", nil))
	if rec.Header().Get("Content-Security-Policy") != "" {
		t.Error("csp_enabled=false 不应下发 CSP")
	}

	// 自定义策略覆盖
	custom := headersCfg()
	custom.Security.Headers.CSP = "default-src 'none'"
	rec = runHandler(SecurityHeaders(custom)(next), httptest.NewRequest("GET", "/", nil))
	if got := rec.Header().Get("Content-Security-Policy"); got != "default-src 'none'" {
		t.Errorf("自定义 CSP = %q", got)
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
