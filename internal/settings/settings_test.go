package settings

import (
	"database/sql"
	"testing"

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
