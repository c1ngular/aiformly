package api

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/c1ngular/aiformly/internal/config"
	"github.com/c1ngular/aiformly/internal/db"
	"github.com/c1ngular/aiformly/internal/middleware"
	"github.com/c1ngular/aiformly/migrations"

	_ "modernc.org/sqlite"
)

// newSMiscDB 建内存库并全量迁移，预置状态页场景：
// 2 条记录、1 条审计、1 个活跃会话 + 1 个过期会话。
func newSMiscDB(t *testing.T) *sql.DB {
	t.Helper()
	handle, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("打开内存库: %v", err)
	}
	t.Cleanup(func() { handle.Close() })
	if err := db.Migrate(handle, migrations.FS); err != nil {
		t.Fatalf("全量迁移: %v", err)
	}
	future := time.Now().UTC().Add(time.Hour).Format(time.RFC3339)
	// 今天早些时候（2 小时前）已过期的会话，与写入格式一致的 RFC3339：
	// 旧实现用 datetime('now')（"YYYY-MM-DD HH:MM:SS"）比较，同日内
	// 'T' > ' ' 会把它误判为活跃；修复后必须被剔除。
	todayExpired := time.Now().UTC().Add(-2 * time.Hour).Format(time.RFC3339)
	seed := []string{
		`INSERT INTO users (id, username, password_hash, display_name) VALUES (1, 'alice', 'x', '阿花')`,
		`INSERT INTO registry_types (id, code, name, enabled) VALUES (1, 'demo', '示例类型', 1)`,
		`INSERT INTO entries (registry_type_id, created_by, updated_by) VALUES (1, 1, 1), (1, 1, 1)`,
		`INSERT INTO audit_logs (username, action) VALUES ('alice', 'login')`,
		`INSERT INTO sessions (id, user_id, expires_at, absolute_expires_at) VALUES
			('s-active', 1, '` + future + `', '` + future + `'),
			('s-today-expired', 1, '` + todayExpired + `', '` + future + `'),
			('s-expired', 1, '2020-01-01T00:00:00Z', '` + future + `')`,
	}
	for _, s := range seed {
		if _, err := handle.Exec(s); err != nil {
			t.Fatalf("预置数据: %v: %s", err, s)
		}
	}
	return handle
}

// newSMiscCfg 状态页最小配置。
func newSMiscCfg(t *testing.T) *config.Config {
	t.Helper()
	dir := t.TempDir()
	return &config.Config{
		App:      config.AppConfig{Name: "测试系统"},
		Database: config.DatabaseConfig{Driver: "sqlite", Path: filepath.Join(dir, "main.db")},
		Backup:   config.BackupConfig{Directory: filepath.Join(dir, "backups")},
	}
}

// TestFaviconServeConfigured 配置图标存在：回传文件内容与 SVG 类型，
// 带 no-cache。
func TestFaviconServeConfigured(t *testing.T) {
	dir := t.TempDir()
	icon := filepath.Join(dir, "brand.svg")
	content := "<svg xmlns=\"http://www.w3.org/2000/svg\"></svg>"
	if err := os.WriteFile(icon, []byte(content), 0o600); err != nil {
		t.Fatalf("写图标: %v", err)
	}
	cfg := &config.Config{App: config.AppConfig{FaviconFile: icon}}
	h := NewFavicon(cfg)

	rec := httptest.NewRecorder()
	h.Serve(rec, httptest.NewRequest(http.MethodGet, "/favicon.svg", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("应 200, got %d", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "image/svg+xml" {
		t.Errorf("Content-Type = %q, want image/svg+xml", ct)
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "no-cache" {
		t.Errorf("Cache-Control = %q, want no-cache", cc)
	}
	if got := rec.Body.String(); got != content {
		t.Errorf("内容 = %q, want %q", got, content)
	}
}

// TestFaviconServeUnknownExt 无扩展名文件：mime 无法识别时按 SVG 回退
// （路由名即语义；带扩展名时走系统 mime 表，不做断言）。
func TestFaviconServeUnknownExt(t *testing.T) {
	icon := filepath.Join(t.TempDir(), "icon") // 无扩展名
	if err := os.WriteFile(icon, []byte("<svg/>"), 0o600); err != nil {
		t.Fatalf("写图标: %v", err)
	}
	cfg := &config.Config{App: config.AppConfig{FaviconFile: icon}}
	rec := httptest.NewRecorder()
	NewFavicon(cfg).Serve(rec, httptest.NewRequest(http.MethodGet, "/favicon.svg", nil))
	if ct := rec.Header().Get("Content-Type"); ct != "image/svg+xml" {
		t.Errorf("无扩展名应回退 image/svg+xml, got %q", ct)
	}
}

// TestFaviconServeFallback 图标不可读：回退内嵌缺省图标（fail-open）。
func TestFaviconServeFallback(t *testing.T) {
	cfg := &config.Config{App: config.AppConfig{FaviconFile: filepath.Join(t.TempDir(), "missing.svg")}}
	rec := httptest.NewRecorder()
	NewFavicon(cfg).Serve(rec, httptest.NewRequest(http.MethodGet, "/favicon.svg", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("回退应 200, got %d", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "image/svg+xml" {
		t.Errorf("Content-Type = %q", ct)
	}
	if rec.Body.Len() == 0 {
		t.Error("内嵌缺省图标应为非空内容")
	}
}

// TestHealthHealth 健康检查：库可达 200 ok；句柄关闭 503 unavailable。
func TestHealthHealth(t *testing.T) {
	handle := newSMiscDB(t)
	h := NewHealth(&config.Config{}, handle)

	rec := httptest.NewRecorder()
	h.Health(rec, httptest.NewRequest(http.MethodGet, "/api/health", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("健康库应 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var resp map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("解析响应: %v", err)
	}
	if resp["status"] != "ok" {
		t.Errorf("status = %q, want ok", resp["status"])
	}

	// 句柄关闭 → 数据库不可达
	handle.Close()
	rec = httptest.NewRecorder()
	h.Health(rec, httptest.NewRequest(http.MethodGet, "/api/health", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("库不可达应 503, got %d", rec.Code)
	}
	resp = nil
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("解析响应: %v", err)
	}
	if resp["status"] != "unavailable" || resp["error"] != "database unreachable" {
		t.Errorf("响应 = %v", resp)
	}
}

// TestFieldTypesList 字段类型目录：非空数组、含文本/选项/上传类类型。
func TestFieldTypesList(t *testing.T) {
	rec := httptest.NewRecorder()
	FieldTypesList(rec, httptest.NewRequest(http.MethodGet, "/api/field-types", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("应 200, got %d", rec.Code)
	}
	var items []map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &items); err != nil {
		t.Fatalf("解析响应: %v: %s", err, rec.Body.String())
	}
	if len(items) == 0 {
		t.Fatal("目录不应为空")
	}
	codes := map[string]bool{}
	for _, it := range items {
		code, _ := it["code"].(string)
		if code == "" {
			t.Errorf("条目缺 code: %v", it)
		}
		codes[code] = true
	}
	for _, want := range []string{"text", "select", "multiselect", "image"} {
		if !codes[want] {
			t.Errorf("目录缺类型 %s: %v", want, codes)
		}
	}
}

// TestStatusStats 状态快照：应用计数按种子数据、流量计数零值、schema 版本非空。
func TestStatusStats(t *testing.T) {
	handle := newSMiscDB(t)
	cfg := newSMiscCfg(t)
	metrics := middleware.NewRequestMetrics(time.Now().Add(-90 * time.Second))
	h := NewStatus(cfg, handle, metrics)

	rec := httptest.NewRecorder()
	h.Stats(rec, httptest.NewRequest(http.MethodGet, "/api/system/stats", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("应 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var resp struct {
		App map[string]any `json:"app"`
		Sys map[string]any `json:"system"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("解析响应: %v: %s", err, rec.Body.String())
	}
	app := resp.App
	if app == nil {
		t.Fatal("app 段缺失")
	}
	checkNum := func(key string, want float64, hint string) {
		t.Helper()
		got, _ := app[key].(float64)
		if got != want {
			t.Errorf("app.%s = %v, want %v（%s）", key, app[key], want, hint)
		}
	}
	checkNum("entries_count", 2, "记录数")
	checkNum("audit_logs_count", 1, "审计数")
	// s-active 活跃；s-today-expired（当天早些时候过期的 RFC3339 会话）
	// 与 s-expired（远期过期，absolute 未过期）都必须被剔除
	checkNum("sessions_active", 1, "活跃会话数（过期剔除，含当天 RFC3339 过期会话）")
	checkNum("requests_total", 0, "流量计数零值")
	checkNum("status_4xx", 0, "4xx 计数")
	checkNum("status_5xx", 0, "5xx 计数")
	checkNum("failed_logins_24h", 0, "24h 失败登录")
	if uptime, _ := app["uptime_sec"].(float64); uptime < 89 {
		t.Errorf("uptime_sec = %v, want ≥ 89", app["uptime_sec"])
	}
	if v, _ := app["version"].(string); v == "" {
		t.Error("version 应非空")
	}
	if v, _ := app["db_schema"].(string); v == "" {
		t.Error("db_schema 应非空（已迁移库）")
	}
	if _, ok := app["last_5xx"]; !ok {
		t.Error("last_5xx 键应存在（从未发生时为 null）")
	}
	if _, ok := app["last_backup_age_sec"]; !ok {
		t.Error("last_backup_age_sec 键应存在（空备份目录为 null）")
	}
	if resp.Sys == nil {
		t.Error("system 段缺失")
	}
}

// TestRespondErrorShape 统一错误结构：状态码、Content-Type 与 {"error"} 体。
func TestRespondErrorShape(t *testing.T) {
	rec := httptest.NewRecorder()
	Error(rec, http.StatusBadRequest, "参数错误")
	if rec.Code != http.StatusBadRequest {
		t.Errorf("状态码 = %d", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "application/json") {
		t.Errorf("Content-Type = %q", ct)
	}
	var resp map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("解析响应: %v", err)
	}
	if len(resp) != 1 || resp["error"] != "参数错误" {
		t.Errorf("错误体 = %v, want 仅 error 键", resp)
	}
}

// TestRespondJSONNilData data 为 nil 时不写响应体（如 204 场景）。
func TestRespondJSONNilData(t *testing.T) {
	rec := httptest.NewRecorder()
	JSON(rec, http.StatusNoContent, nil)
	if rec.Code != http.StatusNoContent {
		t.Errorf("状态码 = %d", rec.Code)
	}
	if rec.Body.Len() != 0 {
		t.Errorf("nil data 不应写体, got %q", rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "application/json") {
		t.Errorf("Content-Type = %q", ct)
	}
}

// TestSCurrentUserFallback 无登录态时回退零值用户（不 panic、ID 为 0）。
func TestSCurrentUserFallback(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	u := currentUser(req)
	if u == nil {
		t.Fatal("currentUser 不应返回 nil（中间件保证语义）")
	}
	if u.ID != 0 {
		t.Errorf("回退用户 ID = %d, want 0", u.ID)
	}
}
