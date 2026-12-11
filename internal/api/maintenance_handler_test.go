package api

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/c1ngular/aiformly/internal/config"
	"github.com/c1ngular/aiformly/internal/db"
	"github.com/c1ngular/aiformly/internal/middleware"
	"github.com/c1ngular/aiformly/migrations"

	_ "modernc.org/sqlite"
)

// newSMaintDB 建文件库（t.TempDir 下）并全量迁移，预置维护场景：
// 用户 1、类型 t1、图片字段 f10；上传记录 u1（旧·孤儿）、u2（新）、
// u3（旧·被 e1 引用）；审计日志 a1（500 天前）、a2（100 天前）、a3（now）。
// 用文件库：DBCheck 需要跨连接可见的外键悬空数据（:memory: 每连接独立）。
func newSMaintDB(t *testing.T) *sql.DB {
	t.Helper()
	handle, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatalf("打开文件库: %v", err)
	}
	t.Cleanup(func() { handle.Close() })
	if err := db.Migrate(handle, migrations.FS); err != nil {
		t.Fatalf("全量迁移: %v", err)
	}
	seed := []string{
		`INSERT INTO users (id, username, password_hash, display_name) VALUES (1, 'alice', 'x', '阿花')`,
		`INSERT INTO registry_types (id, code, name, enabled) VALUES (1, 'demo', '示例类型', 1)`,
		`INSERT INTO fields (id, registry_type_id, key, name, field_type) VALUES
			(10, 1, 'photo', '照片', 'image')`,
		`INSERT INTO entries (id, registry_type_id, created_by, updated_by) VALUES (1, 1, 1, 1)`,
		`INSERT INTO entry_values (entry_id, field_id, value) VALUES (1, 10, '3')`,
		// 附件引用表与 entry_values 同步（生产由 entries 创建/更新同事务维护）
		`INSERT INTO entry_upload_refs (upload_id, entry_id, field_id) VALUES (3, 1, 10)`,
		`INSERT INTO uploads (id, stored_name, original_name, mime, size, kind, uploaded_by, created_at) VALUES
			(1, 'orphan.png', '孤儿.png', 'image/png', 100, 'image', 1, datetime('now', '-48 hours')),
			(2, 'fresh.png', '新文件.png', 'image/png', 50, 'image', 1, datetime('now')),
			(3, 'used.png', '在用.png', 'image/png', 30, 'image', 1, datetime('now', '-48 hours'))`,
		`INSERT INTO audit_logs (id, username, action, created_at) VALUES
			(1, 'alice', 'login', datetime('now', '-400 days')),
			(2, 'alice', 'login', datetime('now', '-100 days')),
			(3, 'alice', 'login', datetime('now'))`,
	}
	for _, s := range seed {
		if _, err := handle.Exec(s); err != nil {
			t.Fatalf("预置数据: %v: %s", err, s)
		}
	}
	return handle
}

// newSMaintCfg 最小维护配置：库文件/上传目录落在 t.TempDir，审计默认关闭。
func newSMaintCfg(t *testing.T) *config.Config {
	t.Helper()
	dir := t.TempDir()
	return &config.Config{
		Database: config.DatabaseConfig{Driver: "sqlite", Path: filepath.Join(dir, "main.db")},
		Security: config.SecurityConfig{
			Upload: config.UploadConfig{Enabled: true, Dir: filepath.Join(dir, "uploads")},
		},
	}
}

// newSMaintPost 以管理员身份 POST JSON 体并执行维护方法。
func newSMaintPost(t *testing.T, fn func(http.ResponseWriter, *http.Request), body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/maintenance/x",
		bytes.NewBufferString(body))
	req = req.WithContext(middleware.ContextWithUser(req.Context(),
		&middleware.User{ID: 1, Role: middleware.RoleSystemAdmin, Username: "alice"}))
	rec := httptest.NewRecorder()
	fn(rec, req)
	return rec
}

// getSMaintJSON 解析 JSON 响应（先校验状态码）。
func getSMaintJSON(t *testing.T, rec *httptest.ResponseRecorder, wantCode int, v any) {
	t.Helper()
	if rec.Code != wantCode {
		t.Fatalf("状态码 = %d, want %d: %s", rec.Code, wantCode, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), v); err != nil {
		t.Fatalf("解析响应: %v: %s", err, rec.Body.String())
	}
}

func newSMaintAuditCount(t *testing.T, handle *sql.DB, action string) int {
	t.Helper()
	var n int
	if err := handle.QueryRow(
		`SELECT COUNT(*) FROM audit_logs WHERE action = ?`, action).Scan(&n); err != nil {
		t.Fatalf("查审计: %v", err)
	}
	return n
}

// TestMaintenanceDBCheck 完整性诊断：健康库 healthy=true；人为制造
// 外键悬空后 healthy=false 并采样问题行。
func TestMaintenanceDBCheck(t *testing.T) {
	handle := newSMaintDB(t)
	cfg := newSMaintCfg(t)
	h := NewMaintenance(cfg, handle)

	rec := httptest.NewRecorder()
	h.DBCheck(rec, httptest.NewRequest(http.MethodGet, "/api/maintenance/db/check", nil))
	var resp struct {
		Healthy          bool     `json:"healthy"`
		Integrity        []string `json:"integrity"`
		FKViolations     int      `json:"fk_violations"`
		FKIssuesSample   []string `json:"fk_issues_sample"`
		DBSize           int64    `json:"db_size"`
		WalSize          int64    `json:"wal_size"`
		ReclaimableBytes int64    `json:"reclaimable_bytes"`
	}
	getSMaintJSON(t, rec, http.StatusOK, &resp)
	if !resp.Healthy {
		t.Fatalf("健康库应 healthy=true: %s", rec.Body.String())
	}
	if len(resp.Integrity) != 1 || resp.Integrity[0] != "ok" {
		t.Errorf("integrity = %v, want [ok]", resp.Integrity)
	}
	if resp.FKViolations != 0 || len(resp.FKIssuesSample) != 0 {
		t.Errorf("fk = %d/%v, want 0/空", resp.FKViolations, resp.FKIssuesSample)
	}
	if resp.DBSize != 0 {
		t.Errorf("不存在的库文件 size = %d, want 0", resp.DBSize)
	}
	if resp.ReclaimableBytes < 0 {
		t.Errorf("reclaimable_bytes = %d, 不应为负", resp.ReclaimableBytes)
	}

	// 制造外键悬空（registry_type_id=999）：单独连接临时关闭外键后写入，
	// healthy 翻转为 false
	conn, err := handle.Conn(t.Context())
	if err != nil {
		t.Fatalf("取连接: %v", err)
	}
	defer conn.Close()
	if _, err := conn.ExecContext(t.Context(), `PRAGMA foreign_keys=OFF`); err != nil {
		t.Fatalf("关外键: %v", err)
	}
	if _, err := conn.ExecContext(t.Context(),
		`INSERT INTO entries (registry_type_id, created_by, updated_by) VALUES (999, 1, 1)`); err != nil {
		t.Fatalf("造脏数据: %v", err)
	}
	rec = httptest.NewRecorder()
	h.DBCheck(rec, httptest.NewRequest(http.MethodGet, "/api/maintenance/db/check", nil))
	getSMaintJSON(t, rec, http.StatusOK, &resp)
	if resp.Healthy {
		t.Error("存在外键悬空时 healthy 应为 false")
	}
	if resp.FKViolations != 1 {
		t.Errorf("fk_violations = %d, want 1", resp.FKViolations)
	}
	if len(resp.FKIssuesSample) != 1 || !strings.Contains(resp.FKIssuesSample[0], "entries#") {
		t.Errorf("fk_issues_sample = %v", resp.FKIssuesSample)
	}
}

// TestMaintenanceWALCheckpointAndVacuum WAL 截断与 VACUUM 均返回 200 且
// 带前后大小字段。
func TestMaintenanceWALCheckpointAndVacuum(t *testing.T) {
	handle := newSMaintDB(t)
	cfg := newSMaintCfg(t)
	h := NewMaintenance(cfg, handle)

	rec := httptest.NewRecorder()
	h.WALCheckpoint(rec, httptest.NewRequest(http.MethodPost, "/api/maintenance/db/wal-checkpoint", nil))
	var resp struct {
		Busy          int64 `json:"busy"`
		WalSizeBefore int64 `json:"wal_size_before"`
		WalSizeAfter  int64 `json:"wal_size_after"`
	}
	getSMaintJSON(t, rec, http.StatusOK, &resp)
	if resp.Busy != 0 {
		t.Errorf("busy = %d, want 0（无并发）", resp.Busy)
	}
	if resp.WalSizeBefore != 0 || resp.WalSizeAfter != 0 {
		t.Errorf("内存库无 WAL 文件, before/after = %d/%d, want 0/0",
			resp.WalSizeBefore, resp.WalSizeAfter)
	}

	rec = httptest.NewRecorder()
	h.Vacuum(rec, httptest.NewRequest(http.MethodPost, "/api/maintenance/db/vacuum", nil))
	var vac struct {
		SizeBefore int64 `json:"size_before"`
		SizeAfter  int64 `json:"size_after"`
	}
	getSMaintJSON(t, rec, http.StatusOK, &vac)
	if vac.SizeBefore != 0 || vac.SizeAfter != 0 {
		t.Errorf("vacuum size = %d/%d, want 0/0（库文件路径未真实落盘）",
			vac.SizeBefore, vac.SizeAfter)
	}
}

// TestMaintenanceVacuumAudit 开启审计时维护动作写审计日志。
func TestMaintenanceVacuumAudit(t *testing.T) {
	handle := newSMaintDB(t)
	cfg := newSMaintCfg(t)
	cfg.Audit = config.AuditConfig{Enabled: true, RecordDataChanges: true}
	h := NewMaintenance(cfg, handle)
	rec := httptest.NewRecorder()
	h.Vacuum(rec, httptest.NewRequest(http.MethodPost, "/api/maintenance/db/vacuum", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("应 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if n := newSMaintAuditCount(t, handle, "system:vacuum"); n != 1 {
		t.Errorf("system:vacuum 审计条数 = %d, want 1", n)
	}
}

// TestMaintenancePurgeOrphanUploadsHandler 请求体校验与清理生效：
// 坏 JSON 400；合法请求应真正清理——旧孤儿上传（行 + 磁盘文件）被清，
// 新上传与仍被引用的上传保留。此前实现 SELECT 三列却按两列 Scan 且
// 第二参漏传指针，Scan 恒失败被静默忽略，候选集恒空、清理从未生效，
// 本测试曾按该缺陷固化（purged 恒 0），现断言修复后的正确行为。
func TestMaintenancePurgeOrphanUploadsHandler(t *testing.T) {
	handle := newSMaintDB(t)
	cfg := newSMaintCfg(t)
	dir := cfg.Security.Upload.Dir
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatalf("建上传目录: %v", err)
	}
	writeFile := func(name string, size int) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), bytes.Repeat([]byte("x"), size), 0o600); err != nil {
			t.Fatalf("写 %s: %v", name, err)
		}
	}
	writeFile("orphan.png", 100)
	writeFile("fresh.png", 50)
	writeFile("used.png", 30)
	h := NewMaintenance(cfg, handle)

	// 坏 JSON → 400
	if rec := newSMaintPost(t, h.PurgeOrphanUploads, `{`); rec.Code != http.StatusBadRequest {
		t.Fatalf("坏 JSON 应 400, got %d: %s", rec.Code, rec.Body.String())
	}

	// older_than_hours=0 钳制为缺省 24：u1（旧·孤儿）应被清，
	// u2（新）、u3（旧·被 e1 引用）保留
	rec := newSMaintPost(t, h.PurgeOrphanUploads, `{"older_than_hours":0}`)
	var resp struct {
		Purged         int   `json:"purged"`
		ReclaimedBytes int64 `json:"reclaimed_bytes"`
	}
	getSMaintJSON(t, rec, http.StatusOK, &resp)
	if resp.Purged != 1 || resp.ReclaimedBytes != 100 {
		t.Errorf("purged/reclaimed = %d/%d, want 1/100（孤儿清理应生效）", resp.Purged, resp.ReclaimedBytes)
	}
	var n int
	if err := handle.QueryRow(`SELECT COUNT(*) FROM uploads`).Scan(&n); err != nil || n != 2 {
		t.Errorf("uploads 剩余行数 = %d err=%v, want 2", n, err)
	}
	for name, want := range map[string]bool{"orphan.png": false, "fresh.png": true, "used.png": true} {
		if _, err := os.Stat(filepath.Join(dir, name)); (err == nil) != want {
			t.Errorf("文件 %s 存在性 = %v, want %v", name, err == nil, want)
		}
	}
}

// TestMaintenancePurgeOrphanUploadsLogic 直测 purgeUploads 清理逻辑
// （绕开 handler 的 Scan 缺陷）：候选集中仍被引用的剔除，其余删行删盘。
func TestMaintenancePurgeOrphanUploadsLogic(t *testing.T) {
	handle := newSMaintDB(t)
	cfg := newSMaintCfg(t)
	dir := cfg.Security.Upload.Dir
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatalf("建上传目录: %v", err)
	}
	writeFile := func(name string, size int) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), bytes.Repeat([]byte("x"), size), 0o600); err != nil {
			t.Fatalf("写 %s: %v", name, err)
		}
	}
	writeFile("orphan.png", 100)
	writeFile("fresh.png", 50)
	writeFile("used.png", 30)

	// 候选 {1 孤儿, 3 在用}：3 被 e1 的 image 字段引用 → 只清 1
	purged, reclaimed := purgeUploads(handle, dir, map[int64]bool{1: true, 3: true})
	if purged != 1 || reclaimed != 100 {
		t.Errorf("purged/reclaimed = %d/%d, want 1/100", purged, reclaimed)
	}
	var names []string
	rows, err := handle.Query(`SELECT stored_name FROM uploads ORDER BY id`)
	if err != nil {
		t.Fatalf("查 uploads: %v", err)
	}
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatalf("扫描: %v", err)
		}
		names = append(names, s)
	}
	rows.Close()
	if len(names) != 2 || names[0] != "fresh.png" || names[1] != "used.png" {
		t.Errorf("剩余 uploads = %v, want [fresh.png used.png]", names)
	}
	for name, want := range map[string]bool{"orphan.png": false, "fresh.png": true, "used.png": true} {
		_, err := os.Stat(filepath.Join(dir, name))
		if (err == nil) != want {
			t.Errorf("文件 %s 存在性 = %v, want %v", name, err == nil, want)
		}
	}

	// 空候选集：直接返回 0
	if p, r := purgeUploads(handle, dir, map[int64]bool{}); p != 0 || r != 0 {
		t.Errorf("空候选集应 0/0, got %d/%d", p, r)
	}
	// 空目录：跳过删盘但仍 0
	if p, r := purgeUploads(handle, "", map[int64]bool{2: true}); p != 0 || r != 0 {
		t.Errorf("空目录应 0/0, got %d/%d", p, r)
	}
}

// TestMaintenancePurgeAuditLogs 审计清理：保留天数钳制（0→365、10→30、
// 上限 36500）、坏请求体 400、清理动作自身写审计且不被误删。
func TestMaintenancePurgeAuditLogs(t *testing.T) {
	handle := newSMaintDB(t)
	cfg := newSMaintCfg(t)
	cfg.Audit = config.AuditConfig{Enabled: true, RecordDataChanges: true}
	h := NewMaintenance(cfg, handle)

	// 坏 JSON → 400
	if rec := newSMaintPost(t, h.PurgeAuditLogs, `{bad`); rec.Code != http.StatusBadRequest {
		t.Fatalf("坏 JSON 应 400, got %d", rec.Code)
	}

	// resetAudit 重建三行审计：a1（500 天前）、a2（100 天前）、a3（now）。
	resetAudit := func() {
		t.Helper()
		if _, err := handle.Exec(`DELETE FROM audit_logs`); err != nil {
			t.Fatalf("清审计: %v", err)
		}
		if _, err := handle.Exec(`INSERT INTO audit_logs (username, action, created_at) VALUES
			('alice', 'login', datetime('now', '-500 days')),
			('alice', 'login', datetime('now', '-100 days')),
			('alice', 'login', datetime('now'))`); err != nil {
			t.Fatalf("重建审计: %v", err)
		}
	}

	cases := []struct {
		body      string
		wantPurge int
		hint      string
	}{
		{`{"older_than_days":0}`, 1, "0 钳制为默认 365 → 仅 500 天前行"},
		{`{}`, 1, "未提供同样回默认 365"},
		{`{"older_than_days":10}`, 2, "10 钳制为下限 30 → 100 天前行也清"},
		{`{"older_than_days":40000}`, 0, "钳制为上限 36500（约百年）→ 全部保留"},
		{`{"older_than_days":400}`, 1, "合法值直通 → 500 天前行清、100 天前行留"},
	}
	for _, c := range cases {
		resetAudit()
		rec := newSMaintPost(t, h.PurgeAuditLogs, c.body)
		var resp struct {
			Purged int64 `json:"purged"`
		}
		getSMaintJSON(t, rec, http.StatusOK, &resp)
		if resp.Purged != int64(c.wantPurge) {
			t.Errorf("%s（%s）purged = %d, want %d", c.body, c.hint, resp.Purged, c.wantPurge)
		}
		// 清理动作自身写审计（晚于删除窗口，天然存活）
		if n := newSMaintAuditCount(t, handle, "system:audit_purge"); n != 1 {
			t.Errorf("%s 后 audit_purge 审计条数 = %d, want 1", c.body, n)
		}
	}
}
