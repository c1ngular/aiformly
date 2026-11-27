package api

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gitea.f.lijiang.cn/ushow/dutymgr/internal/config"
)

// newThemeFixture 建临时主题目录并写入样例主题，返回配置好的 handler。
func newThemeFixture(t *testing.T, theme string) *Theme {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "green.css"),
		[]byte(":root { --td-brand-color-7: #006e3c; }"), 0o644); err != nil {
		t.Fatalf("写主题文件: %v", err)
	}
	cfg := &config.Config{}
	cfg.App.Theme = theme
	cfg.App.ThemeDir = dir
	return NewTheme(cfg)
}

func serveTheme(t *testing.T, h *Theme, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/theme.css", nil)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.Serve(rec, req)
	return rec
}

// TestThemeEmptyConfigServesBuiltinDefault 未配置主题：空响应 = 内置默认。
func TestThemeEmptyConfigServesBuiltinDefault(t *testing.T) {
	rec := serveTheme(t, newThemeFixture(t, ""), nil)
	if rec.Code != http.StatusOK {
		t.Errorf("未配置主题应 200，得到 %d", rec.Code)
	}
	if body := rec.Body.String(); body != "" {
		t.Errorf("未配置主题应返回空响应，得到 %q", body)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "text/css") {
		t.Errorf("Content-Type 应为 text/css，得到 %q", ct)
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "no-cache" {
		t.Errorf("Cache-Control 应为 no-cache，得到 %q", cc)
	}
	if rec.Header().Get("ETag") != "" {
		t.Error("空响应不应携带 ETag")
	}
}

// TestThemeServesConfiguredFile 配置有效主题：返回文件内容与 ETag。
func TestThemeServesConfiguredFile(t *testing.T) {
	rec := serveTheme(t, newThemeFixture(t, "green"), nil)
	if rec.Code != http.StatusOK {
		t.Errorf("有效主题应 200，得到 %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "--td-brand-color-7") {
		t.Errorf("应返回主题文件内容，得到 %q", rec.Body.String())
	}
	if etag := rec.Header().Get("ETag"); etag == "" {
		t.Error("有效主题应携带 ETag")
	}
}

// TestThemeSelectorSpecificityBumped 级联修复：`:root` 必须升档为
// `html:root:root`（0,2,1 > TDesign 内置默认的 0,2,0），否则 Vite 打包的
// 组件库样式排在 /theme.css 之后，同优先级下默认蓝永远覆盖主题。
func TestThemeSelectorSpecificityBumped(t *testing.T) {
	rec := serveTheme(t, newThemeFixture(t, "green"), nil)
	body := rec.Body.String()
	if !strings.Contains(body, "html:root:root") {
		t.Error("选择器应升档为 html:root:root")
	}
	if strings.Contains(body, "\n:root") || strings.HasPrefix(body, ":root") {
		t.Errorf("不应残留未升档的 :root 选择器: %q", body)
	}
}

// TestThemeNotModified ETag 命中时返回 304 无响应体。
func TestThemeNotModified(t *testing.T) {
	h := newThemeFixture(t, "green")
	first := serveTheme(t, h, nil)
	rec := serveTheme(t, h, map[string]string{"If-None-Match": first.Header().Get("ETag")})
	if rec.Code != http.StatusNotModified {
		t.Errorf("ETag 命中应 304，得到 %d", rec.Code)
	}
	if rec.Body.Len() != 0 {
		t.Errorf("304 不应携带响应体，得到 %d 字节", rec.Body.Len())
	}
}

// TestThemeNotModifiedStaleETag ETag 不匹配时返回完整内容。
func TestThemeNotModifiedStaleETag(t *testing.T) {
	rec := serveTheme(t, newThemeFixture(t, "green"),
		map[string]string{"If-None-Match": `"stale-etag"`})
	if rec.Code != http.StatusOK {
		t.Errorf("ETag 不匹配应 200，得到 %d", rec.Code)
	}
	if rec.Body.Len() == 0 {
		t.Error("ETag 不匹配应返回完整内容")
	}
}

// TestThemeInvalidNameFallsBack 非法/别名主题名一律回退空响应（fail-open）。
func TestThemeInvalidNameFallsBack(t *testing.T) {
	for _, name := range []string{
		"../etc/passwd", "%2e%2e", "..", "a/b", "a b", "WeChat Green",
		"-abc", ".hidden", "default", "none", "含中文", strings.Repeat("a", 65),
	} {
		rec := serveTheme(t, newThemeFixture(t, name), nil)
		if rec.Code != http.StatusOK || rec.Body.Len() != 0 {
			t.Errorf("非法主题 %q 应回退空 200 响应，得到 %d/%q", name, rec.Code, rec.Body.String())
		}
	}
}

// TestThemeMixedCaseNormalizes 配置值大小写与空白被清洗（WeChat-Green → wechat-green）。
func TestThemeMixedCaseNormalizes(t *testing.T) {
	rec := serveTheme(t, newThemeFixture(t, "  Green "), nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "--td-brand-color-7") {
		t.Errorf("清洗后应命中 green.css，得到 %d/%q", rec.Code, rec.Body.String())
	}
}

// TestThemeMissingFileFallsBack 配置了主题但文件缺失：空响应 + fail-open。
func TestThemeMissingFileFallsBack(t *testing.T) {
	rec := serveTheme(t, newThemeFixture(t, "nonexistent"), nil)
	if rec.Code != http.StatusOK || rec.Body.Len() != 0 {
		t.Errorf("文件缺失应回退空 200 响应，得到 %d/%q", rec.Code, rec.Body.String())
	}
}
