package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"gitea.f.lijiang.cn/ushow/dutymgr/internal/config"
)

func csrfCfg(enabled bool) *config.Config {
	c := &config.Config{}
	c.Security.CSRF.Enabled = enabled
	c.Security.Session.CookieName = "dutymgr_session"
	return c
}

func csrfRequest(method, cookie, header string) *http.Request {
	r := httptest.NewRequest(method, "/api/x", nil)
	if cookie != "" {
		r.Header.Set("Cookie", "dutymgr_session_csrf="+cookie)
	}
	if header != "" {
		r.Header.Set("X-CSRF-Token", header)
	}
	return r
}

// TestCSRF double-submit 校验：读方法放行；写方法校验 Cookie 与头一致。
func TestCSRF(t *testing.T) {
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) })
	h := CSRF(csrfCfg(true))(next)

	// 读方法：无任何 token 也放行
	for _, m := range []string{"GET", "HEAD", "OPTIONS"} {
		if rec := runHandler(h, csrfRequest(m, "", "")); rec.Code != http.StatusOK {
			t.Errorf("%s 无 token 应放行, got %d", m, rec.Code)
		}
	}

	// 写方法：缺 Cookie / 缺头 / 不一致 → 403
	if rec := runHandler(h, csrfRequest("POST", "", "")); rec.Code != http.StatusForbidden {
		t.Errorf("缺 token 应 403, got %d", rec.Code)
	}
	if rec := runHandler(h, csrfRequest("POST", "tok", "")); rec.Code != http.StatusForbidden {
		t.Errorf("缺头应 403, got %d", rec.Code)
	}
	if rec := runHandler(h, csrfRequest("PUT", "tok-a", "tok-b")); rec.Code != http.StatusForbidden {
		t.Errorf("不一致应 403, got %d", rec.Code)
	}

	// 一致 → 放行（所有写方法）
	for _, m := range []string{"POST", "PUT", "DELETE"} {
		if rec := runHandler(h, csrfRequest(m, "tok", "tok")); rec.Code != http.StatusOK {
			t.Errorf("%s token 一致应放行, got %d", m, rec.Code)
		}
	}

	// 开关关闭：写方法无 token 也放行
	off := CSRF(csrfCfg(false))(next)
	if rec := runHandler(off, csrfRequest("POST", "", "")); rec.Code != http.StatusOK {
		t.Errorf("CSRF 关闭时应放行, got %d", rec.Code)
	}
}
