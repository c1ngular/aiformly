package db

import (
	"database/sql"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/c1ngular/aiformly/internal/config"
)

// newDPragmaValue 读取当前连接上的 PRAGMA 标量值并转为字符串。
func newDPragmaValue(t *testing.T, handle *sql.DB, name string) string {
	t.Helper()
	var v any
	if err := handle.QueryRow(`PRAGMA ` + name).Scan(&v); err != nil {
		t.Fatalf("查询 PRAGMA %s: %v", name, err)
	}
	switch n := v.(type) {
	case string:
		return n
	case int64:
		return strconv.FormatInt(n, 10)
	default:
		t.Fatalf("PRAGMA %s 返回意外类型 %T", name, v)
		return ""
	}
}

// TestOpenPragmas 验证 DSN 传递的 pragma 在打开的连接上实际生效。
func TestOpenPragmas(t *testing.T) {
	dir := t.TempDir()
	cfg := config.DatabaseConfig{
		Path:        filepath.Join(dir, "data", "app.db"),
		BusyTimeout: 5 * time.Second,
		JournalMode: "WAL",
		ForeignKeys: true,
	}
	handle, err := Open(cfg)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer handle.Close()

	if got := newDPragmaValue(t, handle, "journal_mode"); got != "wal" {
		t.Errorf("journal_mode = %q, want wal", got)
	}
	if got := newDPragmaValue(t, handle, "foreign_keys"); got != "1" {
		t.Errorf("foreign_keys = %q, want 1", got)
	}
	if got := newDPragmaValue(t, handle, "busy_timeout"); got != "5000" {
		t.Errorf("busy_timeout = %q, want 5000", got)
	}
	// WAL 模式标准搭配 synchronous=NORMAL(1)。
	if got := newDPragmaValue(t, handle, "synchronous"); got != "1" {
		t.Errorf("synchronous = %q, want 1(NORMAL)", got)
	}

	// 非 WAL：外键关闭且 synchronous 保持 FULL(2)。
	cfg.JournalMode = "DELETE"
	cfg.ForeignKeys = false
	cfg.Path = filepath.Join(dir, "plain.db")
	handle2, err := Open(cfg)
	if err != nil {
		t.Fatalf("Open(DELETE): %v", err)
	}
	defer handle2.Close()

	if got := newDPragmaValue(t, handle2, "journal_mode"); got != "delete" {
		t.Errorf("journal_mode = %q, want delete", got)
	}
	if got := newDPragmaValue(t, handle2, "foreign_keys"); got != "0" {
		t.Errorf("foreign_keys = %q, want 0", got)
	}
	if got := newDPragmaValue(t, handle2, "synchronous"); got != "2" {
		t.Errorf("synchronous = %q, want 2(FULL)", got)
	}
}

// TestOpenMkdirFailure 以普通文件充当父目录，目录创建必须失败。
func TestOpenMkdirFailure(t *testing.T) {
	blocker := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := config.DatabaseConfig{Path: filepath.Join(blocker, "sub", "app.db")}
	if handle, err := Open(cfg); err == nil {
		handle.Close()
		t.Error("目录创建失败时 Open 应报错")
	}
}
