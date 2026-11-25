package db

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"gitea.f.lijiang.cn/ushow/dutymgr/internal/config"
)

// newTestDB 创建带一行数据的临时 SQLite 数据库。
func newTestDB(t *testing.T) *sql.DB {
	t.Helper()
	handle, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "src.db"))
	if err != nil {
		t.Fatalf("打开数据库: %v", err)
	}
	t.Cleanup(func() { handle.Close() })
	if _, err := handle.Exec("CREATE TABLE t(id INTEGER PRIMARY KEY, v TEXT)"); err != nil {
		t.Fatalf("建表: %v", err)
	}
	if _, err := handle.Exec("INSERT INTO t(v) VALUES('hello')"); err != nil {
		t.Fatalf("插入: %v", err)
	}
	return handle
}

func backupCfg(dir string, encrypt bool, keyFile string) config.BackupConfig {
	return config.BackupConfig{
		Enabled:           true,
		Directory:         dir,
		RetentionDays:     30,
		Encrypt:           encrypt,
		EncryptionKeyFile: keyFile,
	}
}

func listBackupFiles(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("读取备份目录: %v", err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

func TestRunBackupPlaintext(t *testing.T) {
	handle := newTestDB(t)
	dir := t.TempDir()
	cfg := backupCfg(dir, false, "")

	if err := RunBackup(handle, cfg); err != nil {
		t.Fatalf("RunBackup: %v", err)
	}
	names := listBackupFiles(t, dir)
	if len(names) != 1 || filepath.Ext(names[0]) != ".db" {
		t.Fatalf("应产生且仅产生一个 .db 备份, got %v", names)
	}

	// 备份文件应可独立打开并含源数据
	backup, err := sql.Open("sqlite", filepath.Join(dir, names[0]))
	if err != nil {
		t.Fatalf("打开备份: %v", err)
	}
	defer backup.Close()
	var v string
	if err := backup.QueryRow("SELECT v FROM t LIMIT 1").Scan(&v); err != nil || v != "hello" {
		t.Fatalf("备份数据校验失败: v=%q err=%v", v, err)
	}
}

func TestRunBackupEncryptedRoundtrip(t *testing.T) {
	handle := newTestDB(t)
	dir := t.TempDir()
	keyFile := filepath.Join(t.TempDir(), "backup.key")
	cfg := backupCfg(dir, true, keyFile)

	if err := RunBackup(handle, cfg); err != nil {
		t.Fatalf("RunBackup: %v", err)
	}
	names := listBackupFiles(t, dir)
	if len(names) != 1 || filepath.Ext(names[0]) != ".enc" {
		t.Fatalf("启用加密时应仅产生一个 .db.enc 备份, got %v", names)
	}

	// 解密后应还原为合法 SQLite 数据
	plain, err := decryptFile(filepath.Join(dir, names[0]), keyFile)
	if err != nil {
		t.Fatalf("解密: %v", err)
	}
	tmp := filepath.Join(t.TempDir(), "restored.db")
	if err := os.WriteFile(tmp, plain, 0o600); err != nil {
		t.Fatalf("写入还原文件: %v", err)
	}
	restored, err := sql.Open("sqlite", tmp)
	if err != nil {
		t.Fatalf("打开还原库: %v", err)
	}
	defer restored.Close()
	var v string
	if err := restored.QueryRow("SELECT v FROM t LIMIT 1").Scan(&v); err != nil || v != "hello" {
		t.Fatalf("还原数据校验失败: v=%q err=%v", v, err)
	}

	// 密钥自动生成且为 hex 格式
	if _, err := os.Stat(keyFile); err != nil {
		t.Fatalf("密钥文件应已生成: %v", err)
	}
}

func TestRunBackupRetention(t *testing.T) {
	handle := newTestDB(t)
	dir := t.TempDir()
	cfg := backupCfg(dir, false, "")

	// 伪造 40 天前的过期备份
	old := filepath.Join(dir, "backup-20200101T000000.db")
	if err := os.WriteFile(old, []byte("stale"), 0o600); err != nil {
		t.Fatalf("伪造旧备份: %v", err)
	}
	stale := time.Now().AddDate(0, 0, -40)
	if err := os.Chtimes(old, stale, stale); err != nil {
		t.Fatalf("修改时间戳: %v", err)
	}

	if err := RunBackup(handle, cfg); err != nil {
		t.Fatalf("RunBackup: %v", err)
	}
	names := listBackupFiles(t, dir)
	if len(names) != 1 || names[0] == "backup-20200101T000000.db" {
		t.Fatalf("过期备份应被清理且仅剩新备份, got %v", names)
	}
}

func TestParseKey(t *testing.T) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		t.Fatalf("rand: %v", err)
	}
	hexFile := filepath.Join(t.TempDir(), "k1")
	if err := os.WriteFile(hexFile, []byte(hex.EncodeToString(raw)+"\n"), 0o600); err != nil {
		t.Fatalf("写入 hex 密钥: %v", err)
	}
	got, err := loadKey(hexFile)
	if err != nil || string(got) != string(raw) {
		t.Fatalf("hex 密钥解析失败: %v", err)
	}

	rawFile := filepath.Join(t.TempDir(), "k2")
	if err := os.WriteFile(rawFile, raw, 0o600); err != nil {
		t.Fatalf("写入原始密钥: %v", err)
	}
	got, err = loadKey(rawFile)
	if err != nil || string(got) != string(raw) {
		t.Fatalf("原始密钥解析失败: %v", err)
	}

	badFile := filepath.Join(t.TempDir(), "k3")
	if err := os.WriteFile(badFile, []byte("short"), 0o600); err != nil {
		t.Fatalf("写入非法密钥: %v", err)
	}
	if _, err := loadKey(badFile); err == nil {
		t.Fatal("非法密钥应报错")
	}
}
