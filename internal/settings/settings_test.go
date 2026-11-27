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
	v, err := Get(handle, KeyEntriesVisibility, VisibilityAll)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if v != VisibilityAll {
		t.Errorf("缺省可见性 = %q, want %q", v, VisibilityAll)
	}
}

// TestSetGetRoundtrip 写入后读取一致；重复写入（upsert）取最新值。
func TestSetGetRoundtrip(t *testing.T) {
	handle := newTestDB(t)
	if err := Set(handle, KeyEntriesVisibility, VisibilityOwn); err != nil {
		t.Fatalf("Set: %v", err)
	}
	v, err := Get(handle, KeyEntriesVisibility, VisibilityAll)
	if err != nil || v != VisibilityOwn {
		t.Fatalf("roundtrip: v=%q err=%v, want own", v, err)
	}
	if err := Set(handle, KeyEntriesVisibility, VisibilityAll); err != nil {
		t.Fatalf("Set again: %v", err)
	}
	if v, _ = Get(handle, KeyEntriesVisibility, VisibilityOwn); v != VisibilityAll {
		t.Errorf("upsert 后 v=%q, want all", v)
	}
}

// TestEntriesVisibilityFallback 值非法时回退 all（行为可预期）。
func TestEntriesVisibilityFallback(t *testing.T) {
	handle := newTestDB(t)
	if err := Set(handle, KeyEntriesVisibility, "bogus"); err != nil {
		t.Fatalf("Set: %v", err)
	}
	if v := EntriesVisibility(handle); v != VisibilityAll {
		t.Errorf("非法值回退 = %q, want %q", v, VisibilityAll)
	}
}

// TestEntriesVisibilityDefault 表不存在（未迁移的旧库）时回退 all，不 panic。
func TestEntriesVisibilityDefault(t *testing.T) {
	handle, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("打开内存库: %v", err)
	}
	defer handle.Close()
	if v := EntriesVisibility(handle); v != VisibilityAll {
		t.Errorf("无表回退 = %q, want %q", v, VisibilityAll)
	}
}
