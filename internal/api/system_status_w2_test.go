package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/c1ngular/aiformly/internal/middleware"
)

// TestW2NewestBackupTime newestBackupTime 判定：目录缺失/为空 → false；
// 目录含文件 → 返回最新 mtime；子目录不参与。
func TestW2NewestBackupTime(t *testing.T) {
	// 目录不存在
	if _, ok := newestBackupTime(filepath.Join(t.TempDir(), "missing")); ok {
		t.Error("目录不存在应返回 false")
	}
	// 空目录
	if _, ok := newestBackupTime(t.TempDir()); ok {
		t.Error("空目录应返回 false")
	}
	// 含文件：取最新 mtime；子目录里的文件不参与比较
	dir := t.TempDir()
	newest := time.Now().Add(-time.Minute)
	old := newest.Add(-time.Hour)
	if err := os.WriteFile(filepath.Join(dir, "backup-old.db"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(filepath.Join(dir, "backup-old.db"), old, old); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "backup-new.db"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(filepath.Join(dir, "backup-new.db"), newest, newest); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "sub"), 0o700); err != nil {
		t.Fatal(err)
	}
	got, ok := newestBackupTime(dir)
	if !ok {
		t.Fatal("含文件目录应返回 true")
	}
	if !got.Equal(newest) {
		t.Errorf("最新 mtime = %v, want %v", got, newest)
	}
}

// TestW2StatsBackupFreshness Stats 备份新鲜度：备份目录有产物时
// last_backup_age_sec 为非负整数；目录为空时为 null。
func TestW2StatsBackupFreshness(t *testing.T) {
	handle := newSSystemDB(t)
	cfg := newSSystemCfg(t)
	if err := os.MkdirAll(cfg.Backup.Directory, 0o700); err != nil {
		t.Fatal(err)
	}

	callStats := func() map[string]any {
		h := NewStatus(cfg, handle, middleware.NewRequestMetrics(time.Now()))
		rec := httptest.NewRecorder()
		h.Stats(rec, newSSystemReq(&middleware.User{ID: 1, Role: middleware.RoleSystemAdmin},
			http.MethodGet, "/api/system/stats"))
		if rec.Code != http.StatusOK {
			t.Fatalf("Stats = %d: %s", rec.Code, rec.Body.String())
		}
		var resp struct {
			App map[string]any `json:"app"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatal(err)
		}
		return resp.App
	}

	// 空目录 → null（不伪造数值）
	if v := callStats()["last_backup_age_sec"]; v != nil {
		t.Errorf("空备份目录 last_backup_age_sec = %v, want null", v)
	}

	// 写入备份产物 → 非负整数秒
	backupFile := filepath.Join(cfg.Backup.Directory, "backup-w2.db")
	if err := os.WriteFile(backupFile, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	age, ok := callStats()["last_backup_age_sec"].(float64)
	if !ok {
		t.Fatal("有备份产物时 last_backup_age_sec 应为数值")
	}
	if age < 0 || age > 60 {
		t.Errorf("备份时长秒数异常: %v", age)
	}
}

// TestW2CreateBackupAppearsInList 手动备份闭环：POST /api/system/backups 产生
// 备份文件落盘，且 GET /api/system/backups 列表中出现该文件。
func TestW2CreateBackupAppearsInList(t *testing.T) {
	handle := newSSystemDB(t)
	cfg := newSSystemCfg(t)
	h := NewSystem(cfg, handle)
	u := &middleware.User{ID: 1, Role: middleware.RoleSystemAdmin}

	rec := httptest.NewRecorder()
	h.CreateBackup(rec, newSSystemReq(u, http.MethodPost, "/api/system/backups"))
	var created struct {
		Status string `json:"status"`
	}
	getSSystemJSON(t, rec, http.StatusOK, &created)
	if created.Status != "ok" {
		t.Fatalf("创建备份应成功: %s", rec.Body.String())
	}
	entries, err := os.ReadDir(cfg.Backup.Directory)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) == 0 {
		t.Fatal("创建备份后备份目录应有产物")
	}

	// 列表中应出现刚创建的备份（size > 0）
	rec = httptest.NewRecorder()
	h.Backups(rec, newSSystemReq(u, http.MethodGet, "/api/system/backups"))
	var resp struct {
		Items []struct {
			Name      string `json:"name"`
			SizeBytes int64  `json:"size_bytes"`
		} `json:"items"`
	}
	getSSystemJSON(t, rec, http.StatusOK, &resp)
	if len(resp.Items) != len(entries) {
		t.Errorf("备份列表条数 = %d, want %d", len(resp.Items), len(entries))
	}
	for _, it := range resp.Items {
		if !strings.HasPrefix(it.Name, "backup-") || it.SizeBytes == 0 {
			t.Errorf("备份条目异常: %+v", it)
		}
	}
}
