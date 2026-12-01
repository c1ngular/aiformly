package settings

import (
	"database/sql"
	"testing"
	"time"

	_ "modernc.org/sqlite"
)

func newTestDB(t *testing.T) *sql.DB {
	t.Helper()
	handle, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("打开内存库: %v", err)
	}
	t.Cleanup(func() { handle.Close() })
	// 与 migrations/0009_settings.sql 保持一致的表结构
	if _, err := handle.Exec(`CREATE TABLE settings (
		key        TEXT PRIMARY KEY,
		value      TEXT NOT NULL,
		updated_at TEXT NOT NULL DEFAULT (datetime('now'))
	)`); err != nil {
		t.Fatalf("建表: %v", err)
	}
	return handle
}

// TestGetDefault 键不存在时返回缺省值。
func TestGetDefault(t *testing.T) {
	handle := newTestDB(t)
	v, err := Get(handle, KeyFirstDayOfWeek, "1")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if v != "1" {
		t.Errorf("缺省周起始日 = %q, want %q", v, "1")
	}
}

// TestSetGetRoundtrip 写入后读取一致；重复写入（upsert）取最新值。
func TestSetGetRoundtrip(t *testing.T) {
	handle := newTestDB(t)
	if err := Set(handle, KeyFirstDayOfWeek, "0"); err != nil {
		t.Fatalf("Set: %v", err)
	}
	v, err := Get(handle, KeyFirstDayOfWeek, "1")
	if err != nil || v != "0" {
		t.Fatalf("roundtrip: v=%q err=%v, want 0", v, err)
	}
	if err := Set(handle, KeyFirstDayOfWeek, "1"); err != nil {
		t.Fatalf("Set again: %v", err)
	}
	if v, _ = Get(handle, KeyFirstDayOfWeek, "0"); v != "1" {
		t.Errorf("upsert 后 v=%q, want 1", v)
	}
}

// TestFirstDayOfWeekFallback 值非法时回退 1（行为可预期）。
func TestFirstDayOfWeekFallback(t *testing.T) {
	handle := newTestDB(t)
	if err := Set(handle, KeyFirstDayOfWeek, "bogus"); err != nil {
		t.Fatalf("Set: %v", err)
	}
	if v := FirstDayOfWeek(handle); v != 1 {
		t.Errorf("非法值回退 = %d, want 1", v)
	}
}

// TestFirstDayOfWeekDefault 表不存在（未迁移的旧库）时回退 1，不 panic。
func TestFirstDayOfWeekDefault(t *testing.T) {
	handle, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("打开内存库: %v", err)
	}
	defer handle.Close()
	if v := FirstDayOfWeek(handle); v != 1 {
		t.Errorf("无表回退 = %d, want 1", v)
	}
}

// TestBackupGetters 备份保留天数/间隔：未设置回落 base，合法值覆盖，
// 非法值（非数字/≤0）与读取失败均回落 base；Delete 后恢复回落。
func TestBackupGetters(t *testing.T) {
	handle := newTestDB(t)
	if got := BackupRetentionDays(handle, 30); got != 30 {
		t.Errorf("未设置保留天数 = %d, want 30", got)
	}
	if got := BackupInterval(handle, 24*time.Hour); got != 24*time.Hour {
		t.Errorf("未设置间隔 = %v, want 24h", got)
	}

	if err := Set(handle, KeyBackupRetentionDays, "7"); err != nil {
		t.Fatalf("Set retention: %v", err)
	}
	if err := Set(handle, KeyBackupIntervalHours, "6"); err != nil {
		t.Fatalf("Set interval: %v", err)
	}
	if got := BackupRetentionDays(handle, 30); got != 7 {
		t.Errorf("覆盖后保留天数 = %d, want 7", got)
	}
	if got := BackupInterval(handle, 24*time.Hour); got != 6*time.Hour {
		t.Errorf("覆盖后间隔 = %v, want 6h", got)
	}

	for _, bad := range []string{"bogus", "0", "-3"} {
		if err := Set(handle, KeyBackupRetentionDays, bad); err != nil {
			t.Fatalf("Set bad %q: %v", bad, err)
		}
		if got := BackupRetentionDays(handle, 30); got != 30 {
			t.Errorf("非法值 %q 回落 = %d, want 30", bad, got)
		}
	}

	if err := Delete(handle, KeyBackupRetentionDays); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if got := BackupRetentionDays(handle, 30); got != 30 {
		t.Errorf("删除后保留天数 = %d, want 30", got)
	}
	// 删除不存在的键不报错
	if err := Delete(handle, KeyBackupRetentionDays); err != nil {
		t.Errorf("重复 Delete: %v", err)
	}
}
