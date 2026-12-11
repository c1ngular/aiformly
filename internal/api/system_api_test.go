package api

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/c1ngular/aiformly/internal/config"
	"github.com/c1ngular/aiformly/internal/db"
	"github.com/c1ngular/aiformly/internal/middleware"
	"github.com/c1ngular/aiformly/internal/settings"
	"github.com/c1ngular/aiformly/internal/version"
	"github.com/c1ngular/aiformly/migrations"

	_ "modernc.org/sqlite"
)

// newSSystemDB 建内存库并全量迁移，预置会话场景：
// 用户 1 alice（admin）、2 bob（normal）；
// sess-a（用户 1，活跃，last_seen 较早）、sess-b（用户 2，活跃，last_seen 最新）、
// sess-old（用户 1，滑动已过期）。
func newSSystemDB(t *testing.T) *sql.DB {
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
	past := time.Now().UTC().Add(-time.Hour).Format(time.RFC3339)
	seed := []string{
		`INSERT INTO users (id, username, password_hash, display_name, role) VALUES
			(1, 'alice', 'x', '阿花', 'admin'), (2, 'bob', 'x', '阿伟', 'normal')`,
		`INSERT INTO sessions (id, user_id, created_at, last_seen_at, expires_at, absolute_expires_at, ip, user_agent) VALUES
			('sess-a', 1, '` + past + `', '2026-01-02T10:00:00Z', '` + future + `', '` + future + `', '10.0.0.1', 'ua-a'),
			('sess-b', 2, '` + past + `', '2026-01-03T09:00:00Z', '` + future + `', '` + future + `', '10.0.0.2', 'ua-b'),
			('sess-old', 1, '` + past + `', '2026-01-01T00:00:00Z', '` + past + `', '` + future + `', '10.0.0.3', 'ua-old')`,
	}
	for _, s := range seed {
		if _, err := handle.Exec(s); err != nil {
			t.Fatalf("预置数据: %v: %s", err, s)
		}
	}
	return handle
}

// newSSystemCfg 最小可用配置：数据库/备份/上传路径全部落在 t.TempDir。
func newSSystemCfg(t *testing.T) *config.Config {
	t.Helper()
	dir := t.TempDir()
	return &config.Config{
		Database: config.DatabaseConfig{Driver: "sqlite", Path: filepath.Join(dir, "main.db")},
		Backup: config.BackupConfig{
			Enabled:       true,
			Directory:     filepath.Join(dir, "backups"),
			RetentionDays: 30,
		},
	}
}

// getSSystemJSON 解析响应体 JSON（非期望状态码时先报错）。
func getSSystemJSON(t *testing.T, rec *httptest.ResponseRecorder, wantCode int, v any) {
	t.Helper()
	if rec.Code != wantCode {
		t.Fatalf("状态码 = %d, want %d: %s", rec.Code, wantCode, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), v); err != nil {
		t.Fatalf("解析响应: %v: %s", err, rec.Body.String())
	}
}

func newSSystemReq(u *middleware.User, method, target string) *http.Request {
	req := httptest.NewRequest(method, target, nil)
	if u != nil {
		req = req.WithContext(middleware.ContextWithUser(req.Context(), u))
	}
	return req
}

type newSSessionItem struct {
	ID          string `json:"id"`
	UserID      int64  `json:"user_id"`
	Username    string `json:"username"`
	DisplayName string `json:"display_name"`
	Role        string `json:"role"`
	IP          string `json:"ip"`
	UserAgent   string `json:"user_agent"`
}

// TestSystemSessionsList 会话列表：过期会话剔除、join 用户信息、按
// last_seen 倒序。
func TestSystemSessionsList(t *testing.T) {
	handle := newSSystemDB(t)
	h := NewSystem(newSSystemCfg(t), handle)

	rec := httptest.NewRecorder()
	h.Sessions(rec, newSSystemReq(&middleware.User{ID: 1, Role: middleware.RoleSystemAdmin},
		http.MethodGet, "/api/sessions"))
	var resp struct {
		Items []newSSessionItem `json:"items"`
	}
	getSSystemJSON(t, rec, http.StatusOK, &resp)
	if len(resp.Items) != 2 {
		t.Fatalf("活跃会话数 = %d, want 2（过期剔除）: %s", len(resp.Items), rec.Body.String())
	}
	if resp.Items[0].ID != "sess-b" || resp.Items[1].ID != "sess-a" {
		t.Errorf("顺序 = [%s %s], want [sess-b sess-a]（last_seen 倒序）",
			resp.Items[0].ID, resp.Items[1].ID)
	}
	a := resp.Items[1]
	if a.UserID != 1 || a.Username != "alice" || a.DisplayName != "阿花" || a.Role != "admin" ||
		a.IP != "10.0.0.1" || a.UserAgent != "ua-a" {
		t.Errorf("会话字段 = %+v", a)
	}
}

// TestSystemKillSession 强制下线：他人会话删除成功；自己的会话拒绝；
// 不存在的会话 404；空 ID 400。
func TestSystemKillSession(t *testing.T) {
	handle := newSSystemDB(t)
	cfg := newSSystemCfg(t)
	cfg.Audit = config.AuditConfig{} // 审计关闭
	h := NewSystem(cfg, handle)
	u1 := &middleware.User{ID: 1, Role: middleware.RoleSystemAdmin}

	// 他人会话 → 删除
	rec := httptest.NewRecorder()
	req := newSSystemReq(u1, http.MethodDelete, "/api/sessions/sess-b")
	req.SetPathValue("id", "sess-b")
	h.KillSession(rec, req)
	var resp map[string]string
	getSSystemJSON(t, rec, http.StatusOK, &resp)
	if resp["status"] != "ok" {
		t.Errorf("status = %s, want ok", resp["status"])
	}
	var n int
	if err := handle.QueryRow(`SELECT COUNT(*) FROM sessions WHERE id = 'sess-b'`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("sess-b 应已删除, count=%d err=%v", n, err)
	}

	// 自己的会话 → 400 且不删除
	rec = httptest.NewRecorder()
	req = newSSystemReq(u1, http.MethodDelete, "/api/sessions/sess-a")
	req.SetPathValue("id", "sess-a")
	h.KillSession(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("自踢应 400, got %d: %s", rec.Code, rec.Body.String())
	}
	if err := handle.QueryRow(`SELECT COUNT(*) FROM sessions WHERE id = 'sess-a'`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("sess-a 应保留, count=%d err=%v", n, err)
	}

	// 不存在 → 404
	rec = httptest.NewRecorder()
	req = newSSystemReq(u1, http.MethodDelete, "/api/sessions/nope")
	req.SetPathValue("id", "nope")
	h.KillSession(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("不存在会话应 404, got %d", rec.Code)
	}

	// 空 ID → 400
	rec = httptest.NewRecorder()
	req = newSSystemReq(u1, http.MethodDelete, "/api/sessions/")
	req.SetPathValue("id", "")
	h.KillSession(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("空 ID 应 400, got %d", rec.Code)
	}
}

// TestSystemKillSessionAudit 开启审计时强踢写审计日志。
func TestSystemKillSessionAudit(t *testing.T) {
	handle := newSSystemDB(t)
	cfg := newSSystemCfg(t)
	cfg.Audit = config.AuditConfig{Enabled: true, RecordDataChanges: true}
	h := NewSystem(cfg, handle)
	req := newSSystemReq(&middleware.User{ID: 1, Role: middleware.RoleSystemAdmin, Username: "alice"},
		http.MethodDelete, "/api/sessions/sess-b")
	req.SetPathValue("id", "sess-b")
	rec := httptest.NewRecorder()
	h.KillSession(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("应 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var action, objectID string
	if err := handle.QueryRow(
		`SELECT action, object_id FROM audit_logs WHERE action = 'session:kill'`).
		Scan(&action, &objectID); err != nil {
		t.Fatalf("应写入审计: %v", err)
	}
	if objectID != "2" {
		t.Errorf("审计 object_id = %s, want 2（被踢用户 ID）", objectID)
	}
}

// TestSystemBackupsList 备份列表：仅列 backup-*.db(.enc)，加密标记正确。
func TestSystemBackupsList(t *testing.T) {
	cfg := newSSystemCfg(t)
	if err := os.MkdirAll(cfg.Backup.Directory, 0o700); err != nil {
		t.Fatalf("建备份目录: %v", err)
	}
	for _, name := range []string{
		"backup-20260101T000000.db",
		"backup-20260102T000000.db.enc",
		"notes.txt",           // 非备份产物
		"backup-broken.index", // 前缀符合但后缀不符
	} {
		if err := os.WriteFile(filepath.Join(cfg.Backup.Directory, name), []byte("x"), 0o600); err != nil {
			t.Fatalf("写备份文件: %v", err)
		}
	}
	h := NewSystem(cfg, newSSystemDB(t))
	rec := httptest.NewRecorder()
	h.Backups(rec, newSSystemReq(nil, http.MethodGet, "/api/backups"))
	var resp struct {
		Items []struct {
			Name      string `json:"name"`
			SizeBytes int64  `json:"size_bytes"`
			Encrypted bool   `json:"encrypted"`
		} `json:"items"`
	}
	getSSystemJSON(t, rec, http.StatusOK, &resp)
	if len(resp.Items) != 2 {
		t.Fatalf("备份条数 = %d, want 2: %s", len(resp.Items), rec.Body.String())
	}
	byName := map[string]bool{}
	for _, it := range resp.Items {
		byName[it.Name] = it.Encrypted
		if it.SizeBytes != 1 {
			t.Errorf("%s size = %d, want 1", it.Name, it.SizeBytes)
		}
	}
	if byName["backup-20260101T000000.db"] {
		t.Error("明文备份 encrypted 应为 false")
	}
	if !byName["backup-20260102T000000.db.enc"] {
		t.Error(".enc 备份 encrypted 应为 true")
	}
}

// TestSystemBackupsDirErrors 目录缺失 → 500（错误信息透传）。
func TestSystemBackupsDirErrors(t *testing.T) {
	h := NewSystem(newSSystemCfg(t), newSSystemDB(t))
	rec := httptest.NewRecorder()
	h.Backups(rec, newSSystemReq(nil, http.MethodGet, "/api/backups"))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("目录缺失应 500, got %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "读取备份目录失败") {
		t.Errorf("错误文案异常: %s", rec.Body.String())
	}
}

// TestSystemCreateBackup 手动备份：功能关闭 400；开启后产物落盘；保留期
// 走运行设置并清理过期备份；审计开启时写审计。
func TestSystemCreateBackup(t *testing.T) {
	handle := newSSystemDB(t)
	cfg := newSSystemCfg(t)
	h := NewSystem(cfg, handle)
	u := &middleware.User{ID: 1, Role: middleware.RoleSystemAdmin, Username: "alice"}

	// 未启用 → 400
	cfg.Backup.Enabled = false
	rec := httptest.NewRecorder()
	h.CreateBackup(rec, newSSystemReq(u, http.MethodPost, "/api/backups"))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("未启用应 400, got %d", rec.Code)
	}

	// 启用 → 产物 backup-*.db 落盘
	cfg.Backup.Enabled = true
	rec = httptest.NewRecorder()
	h.CreateBackup(rec, newSSystemReq(u, http.MethodPost, "/api/backups"))
	getSSystemJSON(t, rec, http.StatusOK, &map[string]string{})
	entries, err := os.ReadDir(cfg.Backup.Directory)
	if err != nil {
		t.Fatalf("读备份目录: %v", err)
	}
	var fresh string
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "backup-") && strings.HasSuffix(e.Name(), ".db") {
			fresh = e.Name()
		}
	}
	if fresh == "" {
		t.Fatal("应生成 backup-*.db 产物")
	}

	// 保留期：settings 覆盖为 30 天 → mtime 40 天前的旧备份被清理
	if err := settings.Set(handle, settings.KeyBackupRetentionDays, "30"); err != nil {
		t.Fatalf("写设置: %v", err)
	}
	stale := filepath.Join(cfg.Backup.Directory, "backup-20200101T000000.db")
	if err := os.WriteFile(stale, []byte("old"), 0o600); err != nil {
		t.Fatalf("写旧备份: %v", err)
	}
	old := time.Now().AddDate(0, 0, -40)
	if err := os.Chtimes(stale, old, old); err != nil {
		t.Fatalf("改 mtime: %v", err)
	}
	rec = httptest.NewRecorder()
	h.CreateBackup(rec, newSSystemReq(u, http.MethodPost, "/api/backups"))
	getSSystemJSON(t, rec, http.StatusOK, &map[string]string{})
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Errorf("过期备份应被清理, err=%v", err)
	}
	if _, err := os.Stat(filepath.Join(cfg.Backup.Directory, fresh)); err != nil {
		t.Errorf("新备份应保留: %v", err)
	}
}

// TestSystemCreateBackupAudit 开启审计时手动备份写审计日志。
func TestSystemCreateBackupAudit(t *testing.T) {
	handle := newSSystemDB(t)
	cfg := newSSystemCfg(t)
	cfg.Backup.Enabled = true
	cfg.Audit = config.AuditConfig{Enabled: true, RecordDataChanges: true}
	h := NewSystem(cfg, handle)
	rec := httptest.NewRecorder()
	h.CreateBackup(rec, newSSystemReq(
		&middleware.User{ID: 1, Role: middleware.RoleSystemAdmin, Username: "alice"},
		http.MethodPost, "/api/backups"))
	if rec.Code != http.StatusOK {
		t.Fatalf("应 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var n int
	if err := handle.QueryRow(
		`SELECT COUNT(*) FROM audit_logs WHERE action = 'backup:create'`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("应写审计 backup:create, count=%d err=%v", n, err)
	}
}

// TestSystemDownloadBackup 下载备份：合法名回传内容与 attachment 头；
// 非法名 400；合法名但文件缺失 404。
func TestSystemDownloadBackup(t *testing.T) {
	cfg := newSSystemCfg(t)
	if err := os.MkdirAll(cfg.Backup.Directory, 0o700); err != nil {
		t.Fatalf("建目录: %v", err)
	}
	content := "sqlite-backup-bytes"
	name := "backup-20260101T000000.db"
	if err := os.WriteFile(filepath.Join(cfg.Backup.Directory, name), []byte(content), 0o600); err != nil {
		t.Fatalf("写备份: %v", err)
	}
	h := NewSystem(cfg, newSSystemDB(t))

	rec := httptest.NewRecorder()
	req := newSSystemReq(nil, http.MethodGet, "/api/backups/"+name+"/download")
	req.SetPathValue("name", name)
	h.DownloadBackup(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("下载应 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if got := rec.Body.String(); got != content {
		t.Errorf("内容 = %q, want %q", got, content)
	}
	if cd := rec.Header().Get("Content-Disposition"); !strings.Contains(cd, "attachment") || !strings.Contains(cd, name) {
		t.Errorf("Content-Disposition = %q", cd)
	}

	// 非法文件名（含路径穿越）
	for _, bad := range []string{"evil.db", "../main.db", "backup-2026xxxx.db"} {
		rec = httptest.NewRecorder()
		req = newSSystemReq(nil, http.MethodGet, "/api/backups/"+bad+"/download")
		req.SetPathValue("name", bad)
		h.DownloadBackup(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("非法名 %q 应 400, got %d", bad, rec.Code)
		}
	}

	// 合法名但文件缺失 → 404
	rec = httptest.NewRecorder()
	req = newSSystemReq(nil, http.MethodGet, "/api/backups/x/download")
	req.SetPathValue("name", "backup-29991231T235959.db")
	h.DownloadBackup(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Errorf("缺失文件应 404, got %d", rec.Code)
	}
}

// TestSystemRestoreBackup 恢复成功路径：先备份出真实产物再恢复，
// 校验主库文件落盘、安全备份生成与响应字段；非法名 400；缺失文件 500。
func TestSystemRestoreBackup(t *testing.T) {
	handle := newSSystemDB(t)
	cfg := newSSystemCfg(t)
	cfg.Audit = config.AuditConfig{} // 关审计，聚焦恢复本身
	// 恢复前校验要求 users / registry_types 非空（空实例快照会静默清空数据）
	if _, err := handle.Exec(`INSERT INTO registry_types (id, code, name) VALUES (1, 'demo', '示例类型')`); err != nil {
		t.Fatalf("预置信息类型: %v", err)
	}
	// 先产出一份真实备份
	if err := db.TryRunBackup(handle, cfg.Backup); err != nil {
		t.Fatalf("预置备份: %v", err)
	}
	entries, _ := os.ReadDir(cfg.Backup.Directory)
	var name string
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".db") {
			name = e.Name()
		}
	}
	if name == "" {
		t.Fatal("预置备份缺失")
	}
	h := NewSystem(cfg, handle)

	rec := httptest.NewRecorder()
	req := newSSystemReq(&middleware.User{ID: 1, Role: middleware.RoleSystemAdmin},
		http.MethodPost, "/api/backups/"+name+"/restore")
	req.SetPathValue("name", name)
	h.RestoreBackup(rec, req)
	var resp struct {
		Status       string `json:"status"`
		SafetyBackup string `json:"safety_backup"`
		Message      string `json:"message"`
	}
	getSSystemJSON(t, rec, http.StatusOK, &resp)
	if resp.Status != "ok" {
		t.Errorf("status = %s, want ok", resp.Status)
	}
	if !strings.Contains(resp.Message, "重启") {
		t.Errorf("响应应提示重启: %s", resp.Message)
	}
	re := regexp.MustCompile(`^backup-\d{8}T\d{6}-pre-restore\.db$`)
	if !re.MatchString(resp.SafetyBackup) {
		t.Errorf("安全备份名 = %q", resp.SafetyBackup)
	}
	if _, err := os.Stat(filepath.Join(cfg.Backup.Directory, resp.SafetyBackup)); err != nil {
		t.Errorf("安全备份应落盘: %v", err)
	}
	if _, err := os.Stat(cfg.Database.Path); err != nil {
		t.Errorf("主库文件应已替换落盘: %v", err)
	}

	// 非法名 → 400
	rec = httptest.NewRecorder()
	req = newSSystemReq(nil, http.MethodPost, "/api/backups/x/restore")
	req.SetPathValue("name", "../evil")
	h.RestoreBackup(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("非法名应 400, got %d", rec.Code)
	}

	// 合法名但缺失 → 500
	rec = httptest.NewRecorder()
	req = newSSystemReq(nil, http.MethodPost, "/api/backups/x/restore")
	req.SetPathValue("name", "backup-29991231T235959.db")
	h.RestoreBackup(rec, req)
	if rec.Code != http.StatusInternalServerError {
		t.Errorf("缺失备份应 500, got %d: %s", rec.Code, rec.Body.String())
	}
}

// TestSystemAppConfig 应用展示配置：名称/公司/版本/密码最小长度/周起始日。
func TestSystemAppConfig(t *testing.T) {
	handle := newSSystemDB(t)
	cfg := newSSystemCfg(t)
	cfg.App.Name = "测试系统"
	cfg.App.Company = "  ACME  "
	cfg.App.LogoFile = "/etc/aiformly/branding/logo.png"
	cfg.Security.Password.MinLength = 8
	if err := settings.Set(handle, settings.KeyFirstDayOfWeek, "0"); err != nil {
		t.Fatalf("写设置: %v", err)
	}
	h := NewSystem(cfg, handle)
	rec := httptest.NewRecorder()
	h.AppConfig(rec, newSSystemReq(nil, http.MethodGet, "/api/app-config"))
	var resp struct {
		Name           string `json:"name"`
		Company        string `json:"company"`
		LogoURL        string `json:"logo_url"`
		Version        string `json:"version"`
		PasswordMinLen int    `json:"password_min_length"`
		FirstDayOfWeek int    `json:"first_day_of_week"`
	}
	getSSystemJSON(t, rec, http.StatusOK, &resp)
	if resp.Name != "测试系统" || resp.Company != "ACME" {
		t.Errorf("name/company = %s/%s", resp.Name, resp.Company)
	}
	if resp.LogoURL != "/logo" {
		t.Errorf("logo_url = %q, want /logo", resp.LogoURL)
	}
	if resp.Version == "" || resp.Version != version.Current() {
		t.Errorf("version = %q, want %q", resp.Version, version.Current())
	}
	if resp.PasswordMinLen != 8 || resp.FirstDayOfWeek != 0 {
		t.Errorf("min_len/first_day = %d/%d, want 8/0", resp.PasswordMinLen, resp.FirstDayOfWeek)
	}

	// 空配置回退缺省名（先清掉上面写入的周起始日设置）
	if err := settings.Delete(handle, settings.KeyFirstDayOfWeek); err != nil {
		t.Fatalf("删设置: %v", err)
	}
	cfg2 := newSSystemCfg(t)
	h2 := NewSystem(cfg2, handle)
	rec = httptest.NewRecorder()
	h2.AppConfig(rec, newSSystemReq(nil, http.MethodGet, "/api/app-config"))
	resp = struct {
		Name           string `json:"name"`
		Company        string `json:"company"`
		LogoURL        string `json:"logo_url"`
		Version        string `json:"version"`
		PasswordMinLen int    `json:"password_min_length"`
		FirstDayOfWeek int    `json:"first_day_of_week"`
	}{}
	getSSystemJSON(t, rec, http.StatusOK, &resp)
	if resp.Name != "内部信息管理系统" {
		t.Errorf("缺省名 = %q", resp.Name)
	}
	if resp.LogoURL != "" {
		t.Errorf("未配置 logo_file 时 logo_url 应为空, got %q", resp.LogoURL)
	}
	if resp.FirstDayOfWeek != 1 {
		t.Errorf("未设置时周起始日应回退 1, got %d", resp.FirstDayOfWeek)
	}
}

// TestSystemConfig 脱敏运行配置：分段字段、备份间隔缺省展示、schema 版本。
func TestSystemConfig(t *testing.T) {
	handle := newSSystemDB(t)
	cfg := newSSystemCfg(t)
	cfg.Backup.Interval = 2 * time.Hour
	cfg.Backup.Encrypt = true
	cfg.Backup.RetentionDays = 7
	cfg.Security.Session.Timeout = 30 * time.Minute
	cfg.Security.Session.AbsoluteTimeout = 8 * time.Hour
	cfg.Security.Session.CookieSecure = true
	cfg.Audit = config.AuditConfig{Enabled: true, RecordLogin: true}
	cfg.Limits.MaxRequestBodySize = 12345
	cfg.Security.PasswordHash.Algorithm = "argon2id"
	cfg.Security.Login.MaxAttempts = 5
	cfg.Security.Login.LockDuration = 5 * time.Minute
	cfg.Database.JournalMode = "WAL"
	cfg.TLS = config.TLSConfig{Enabled: true, CertFile: "/cert.pem", MinVersion: "tls1.2"}
	h := NewSystem(cfg, handle)

	rec := httptest.NewRecorder()
	h.Config(rec, newSSystemReq(nil, http.MethodGet, "/api/system/config"))
	var resp map[string]any
	getSSystemJSON(t, rec, http.StatusOK, &resp)

	session := resp["session"].(map[string]any)
	if session["sliding_timeout"] != "30m0s" || session["absolute_timeout"] != "8h0m0s" {
		t.Errorf("session 超时 = %v/%v", session["sliding_timeout"], session["absolute_timeout"])
	}
	if session["secure_cookie"] != true {
		t.Errorf("secure_cookie = %v", session["secure_cookie"])
	}
	backup := resp["backup"].(map[string]any)
	if backup["interval"] != "2h0m0s" || backup["enabled"] != true ||
		backup["encrypt"] != true || backup["retention_days"] != float64(7) {
		t.Errorf("backup 段 = %v", backup)
	}
	database := resp["database"].(map[string]any)
	if database["driver"] != "sqlite" || database["journal_mode"] != "WAL" {
		t.Errorf("database 段 = %v", database)
	}
	if v, _ := database["schema_version"].(string); v == "" {
		t.Errorf("已迁移库 schema_version 应非空: %v", database["schema_version"])
	}
	tls := resp["tls"].(map[string]any)
	if tls["cert_set"] != true || tls["key_set"] != false {
		t.Errorf("tls 段 = %v", tls)
	}
	audit := resp["audit"].(map[string]any)
	if audit["enabled"] != true || audit["record_login"] != true {
		t.Errorf("audit 段 = %v", audit)
	}
	if resp["limits"].(map[string]any)["max_request_body_size"] != float64(12345) {
		t.Errorf("limits 段 = %v", resp["limits"])
	}
}

// TestSystemConfigBackupIntervalDefault 备份间隔未配置时展示默认 24h 文案。
func TestSystemConfigBackupIntervalDefault(t *testing.T) {
	handle := newSSystemDB(t)
	cfg := newSSystemCfg(t) // Interval 为零值
	h := NewSystem(cfg, handle)
	rec := httptest.NewRecorder()
	h.Config(rec, newSSystemReq(nil, http.MethodGet, "/api/system/config"))
	var resp map[string]any
	getSSystemJSON(t, rec, http.StatusOK, &resp)
	backup := resp["backup"].(map[string]any)
	if backup["interval"] != "24h（默认）" {
		t.Errorf("interval = %v, want 24h（默认）", backup["interval"])
	}
}
