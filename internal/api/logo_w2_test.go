package api

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/c1ngular/aiformly/internal/config"
)

// TestW2LogoServeConfiguredPNG 配置 logo_file 指向 PNG：按扩展名推断
// image/png 原样返回，Cache-Control no-cache（换图后普通刷新即生效）。
func TestW2LogoServeConfiguredPNG(t *testing.T) {
	dir := t.TempDir()
	logoPath := filepath.Join(dir, "logo.png")
	// PNG 魔数头（内容不校验像素，仅测内容类型与透传）
	data := []byte{
		0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n',
		0x00, 0x00, 0x00, 0x0d, 'I', 'H', 'D', 'R',
	}
	if err := os.WriteFile(logoPath, data, 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{}
	cfg.App.LogoFile = logoPath
	h := NewLogo(cfg)

	rec := httptest.NewRecorder()
	h.Serve(rec, httptest.NewRequest(http.MethodGet, "/logo", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("Serve = %d: %s", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "image/png") {
		t.Errorf("Content-Type = %q, want image/png", ct)
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "no-cache" {
		t.Errorf("Cache-Control = %q, want no-cache", cc)
	}
	body, err := io.ReadAll(rec.Body)
	if err != nil {
		t.Fatal(err)
	}
	if string(body) != string(data) {
		t.Error("Logo 内容应原样透传")
	}
}

// TestW2LogoServeFailOpenFallback logo_file 缺失：fail-open 回退内嵌缺省图标
// （image/svg+xml），公开端点不因装饰性配置阻断。
func TestW2LogoServeFailOpenFallback(t *testing.T) {
	cfg := &config.Config{}
	cfg.App.LogoFile = filepath.Join(t.TempDir(), "absent-logo.png")
	h := NewLogo(cfg)

	rec := httptest.NewRecorder()
	h.Serve(rec, httptest.NewRequest(http.MethodGet, "/logo", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("回退应 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); ct != "image/svg+xml" {
		t.Errorf("回退 Content-Type = %q, want image/svg+xml", ct)
	}
	body, err := io.ReadAll(rec.Body)
	if err != nil {
		t.Fatal(err)
	}
	if len(body) == 0 || !strings.Contains(strings.ToLower(string(body)), "<svg") {
		t.Errorf("回退应为内嵌 SVG 图标, got %d bytes", len(body))
	}
}
