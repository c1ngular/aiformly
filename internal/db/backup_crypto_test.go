package db

import (
	"bytes"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/c1ngular/aiformly/internal/config"
)

// newDKeyFile 在临时目录生成 hex 格式密钥文件，返回路径与 32 字节密钥。
func newDKeyFile(t *testing.T) (string, []byte) {
	t.Helper()
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "backup.key")
	if err := os.WriteFile(path, []byte(hex.EncodeToString(key)), 0o600); err != nil {
		t.Fatal(err)
	}
	return path, key
}

// newDPlain 在指定目录写入明文样本文件，返回路径与内容。
func newDPlain(t *testing.T, dir, name string) (string, []byte) {
	t.Helper()
	content := []byte("plain-" + name + "-" + strings.Repeat("x", 100))
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, content, 0o600); err != nil {
		t.Fatal(err)
	}
	return path, content
}

func TestParseKey(t *testing.T) {
	raw := make([]byte, 32)
	for i := range raw {
		raw[i] = byte(i)
	}
	// 64 位 hex。
	key, err := parseKey([]byte(hex.EncodeToString(raw)))
	if err != nil || !bytes.Equal(key, raw) {
		t.Errorf("hex 密钥解析错误: %v", err)
	}
	// 首尾空白应被容忍。
	if key, err = parseKey([]byte("  " + hex.EncodeToString(raw) + "\n")); err != nil || !bytes.Equal(key, raw) {
		t.Errorf("带空白的 hex 密钥解析错误: %v", err)
	}
	// 32 字节原始密钥。
	if key, err = parseKey(raw); err != nil || !bytes.Equal(key, raw) {
		t.Errorf("原始密钥解析错误: %v", err)
	}
	// 非法输入：长度不足 / 64 字符但非 hex / 16 字节原始数据。
	for _, bad := range [][]byte{[]byte("short"), []byte(strings.Repeat("zz", 32)), raw[:16]} {
		if _, err := parseKey(bad); err == nil {
			t.Errorf("非法密钥 %q 应报错", bad)
		}
	}
}

// TestEncryptFileMissingKeyFailsClosed 密钥文件缺失时必须失败且绝不自动
// 生成新密钥：自动生成会让此前全部历史加密备份永久不可解密。
func TestEncryptFileMissingKeyFailsClosed(t *testing.T) {
	dir := t.TempDir()
	keyFile := filepath.Join(dir, "absent.key")
	plainPath, _ := newDPlain(t, dir, "backup-20260101T000000.db")

	if err := encryptFile(plainPath, keyFile); err == nil {
		t.Fatal("密钥文件缺失时加密应失败")
	}
	if _, err := os.Stat(keyFile); !os.IsNotExist(err) {
		t.Fatalf("不得自动生成密钥文件: %v", err)
	}
	if _, err := os.Stat(plainPath); err != nil {
		t.Errorf("加密失败时明文应保留: %v", err)
	}
	if _, err := os.Stat(plainPath + ".enc"); !os.IsNotExist(err) {
		t.Error("加密失败不应产生密文")
	}
}

// TestRunBackupMissingKeyLeavesNothing 启用加密但密钥文件缺失时 RunBackup
// 报错，且目录内不残留明文快照（不静默降级为明文备份）。
func TestRunBackupMissingKeyLeavesNothing(t *testing.T) {
	handle := testHandle(t)
	if _, err := handle.Exec(`CREATE TABLE t (v TEXT)`); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	bkDir := filepath.Join(dir, "bk")
	err := RunBackup(handle, config.BackupConfig{
		Enabled:           true,
		Directory:         bkDir,
		Encrypt:           true,
		EncryptionKeyFile: filepath.Join(dir, "absent.key"),
	})
	if err == nil {
		t.Fatal("密钥文件缺失时 RunBackup 应报错")
	}
	entries, readErr := os.ReadDir(bkDir)
	if readErr != nil {
		t.Fatalf("备份目录应已创建: %v", readErr)
	}
	if len(entries) != 0 {
		t.Fatalf("加密失败不应残留任何产物: %v", entries)
	}
}

func TestLoadKeyMissing(t *testing.T) {
	if _, err := loadKey(filepath.Join(t.TempDir(), "none.key")); err == nil {
		t.Error("密钥文件缺失时 loadKey 应报错")
	}
}

func TestEncryptDecryptFileRoundTrip(t *testing.T) {
	dir := t.TempDir()
	keyFile, _ := newDKeyFile(t)
	plainPath, plain := newDPlain(t, dir, "backup-20260101T000000.db")

	if err := encryptFile(plainPath, keyFile); err != nil {
		t.Fatalf("encryptFile: %v", err)
	}
	if _, err := os.Stat(plainPath); !os.IsNotExist(err) {
		t.Error("加密后明文应删除")
	}
	encPath := plainPath + ".enc"
	if _, err := os.Stat(encPath); err != nil {
		t.Fatalf("应生成 .enc 文件: %v", err)
	}

	// 正确密钥解密还原明文。
	got, err := decryptFile(encPath, keyFile)
	if err != nil || !bytes.Equal(got, plain) {
		t.Fatalf("解密结果不符: %v", err)
	}

	// 错误密钥解密必须失败。
	badKey := filepath.Join(dir, "bad.key")
	other := make([]byte, 32)
	other[0] = 0xAA
	if err := os.WriteFile(badKey, other, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := decryptFile(encPath, badKey); err == nil {
		t.Error("错误密钥解密应失败")
	}

	// 长度不足（nonce 都不够）应报损坏。
	short := filepath.Join(dir, "short.db.enc")
	if err := os.WriteFile(short, []byte("ab"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := decryptFile(short, keyFile); err == nil {
		t.Error("过短文件应报损坏")
	}
}

func TestRunBackupEncrypted(t *testing.T) {
	handle := testHandle(t)
	if _, err := handle.Exec(`CREATE TABLE t (v TEXT)`); err != nil {
		t.Fatal(err)
	}
	if _, err := handle.Exec(`INSERT INTO t (v) VALUES ('v1')`); err != nil {
		t.Fatal(err)
	}

	dir := t.TempDir()
	keyFile, _ := newDKeyFile(t)
	cfg := config.BackupConfig{
		Enabled:           true,
		Directory:         dir,
		Encrypt:           true,
		EncryptionKeyFile: keyFile,
	}
	if err := RunBackup(handle, cfg); err != nil {
		t.Fatalf("RunBackup: %v", err)
	}

	// 只落盘 .enc 产物，明文 .db 不残留。
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	encName := ""
	for _, e := range entries {
		switch {
		case strings.HasSuffix(e.Name(), ".db.enc"):
			encName = e.Name()
		case strings.HasSuffix(e.Name(), ".db"):
			t.Fatalf("加密备份不应残留明文: %s", e.Name())
		}
	}
	if encName == "" {
		t.Fatal("应生成 .enc 加密备份")
	}

	// 解密后应可作为 SQLite 打开并读到备份数据。
	plain, err := decryptFile(filepath.Join(dir, encName), keyFile)
	if err != nil {
		t.Fatal(err)
	}
	snap := filepath.Join(t.TempDir(), "snap.db")
	if err := os.WriteFile(snap, plain, 0o600); err != nil {
		t.Fatal(err)
	}
	opened, err := sql.Open("sqlite", snap)
	if err != nil {
		t.Fatal(err)
	}
	defer opened.Close()
	var v string
	if err := opened.QueryRow(`SELECT v FROM t`).Scan(&v); err != nil || v != "v1" {
		t.Fatalf("备份快照内容错误: %v (%q)", err, v)
	}

	// Enabled=false 时直接返回，不产生任何产物。
	dir2 := t.TempDir()
	if err := RunBackup(handle, config.BackupConfig{Directory: dir2}); err != nil {
		t.Fatalf("未启用时 RunBackup 不应报错: %v", err)
	}
	if entries, err := os.ReadDir(dir2); err != nil || len(entries) != 0 {
		t.Errorf("未启用时不应产生备份: %v", err)
	}
}

func TestRunBackupCleanExpired(t *testing.T) {
	handle := testHandle(t)
	dir := t.TempDir()

	// 40 天前的过期备份（保留 30 天应清理）。
	oldPath, _ := newDPlain(t, dir, "backup-20250101T000000.db")
	stale := time.Now().AddDate(0, 0, -40)
	if err := os.Chtimes(oldPath, stale, stale); err != nil {
		t.Fatal(err)
	}
	// 保留期内的加密备份不应清理（未来时间戳保证留在期内）。
	recentPath, _ := newDPlain(t, dir, "backup-20990101T000000.db.enc")
	// 非 backup- 前缀的同龄旧文件不应清理。
	otherPath, _ := newDPlain(t, dir, "important.txt")
	if err := os.Chtimes(otherPath, stale, stale); err != nil {
		t.Fatal(err)
	}

	if err := RunBackup(handle, config.BackupConfig{
		Enabled:       true,
		Directory:     dir,
		RetentionDays: 30,
	}); err != nil {
		t.Fatalf("RunBackup: %v", err)
	}

	if _, err := os.Stat(oldPath); !os.IsNotExist(err) {
		t.Error("超过保留期的备份应被清理")
	}
	if _, err := os.Stat(recentPath); err != nil {
		t.Errorf("保留期内的备份不应被清理: %v", err)
	}
	if _, err := os.Stat(otherPath); err != nil {
		t.Errorf("非 backup- 前缀文件不应被清理: %v", err)
	}
}

func TestCleanExpiredDefaultRetention(t *testing.T) {
	dir := t.TempDir()
	path, _ := newDPlain(t, dir, "backup-20250101T000000.db")
	mt := time.Now().AddDate(0, 0, -BackupDefaultRetentionDays-1)
	if err := os.Chtimes(path, mt, mt); err != nil {
		t.Fatal(err)
	}
	// RetentionDays<=0 走内置默认 30 天。
	cleanExpired(config.BackupConfig{Directory: dir})
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Error("RetentionDays<=0 应按默认 30 天清理过期备份")
	}
}

func TestRestoreBackupEncrypted(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "main.db")
	handle := newRestorableDB(t, dbPath)

	keyFile, _ := newDKeyFile(t)
	cfg := config.BackupConfig{
		Enabled:           true,
		Directory:         filepath.Join(dir, "bk"),
		Encrypt:           true,
		EncryptionKeyFile: keyFile,
	}
	if err := TryRunBackup(handle, cfg); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(cfg.Directory)
	if err != nil || len(entries) != 1 {
		t.Fatalf("应产生 1 个加密备份: %v", err)
	}
	name := entries[0].Name()

	// 备份后追加数据，再从加密备份恢复回快照点。
	if _, err := handle.Exec(`INSERT INTO registry_types (code, name) VALUES ('after', '备份后新增')`); err != nil {
		t.Fatal(err)
	}
	safety, err := RestoreBackup(handle, cfg, dbPath, name)
	if err != nil {
		t.Fatalf("恢复加密备份: %v", err)
	}
	if !strings.HasSuffix(safety, "-pre-restore.db") {
		t.Errorf("安全备份名错误: %s", safety)
	}

	reopened, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	var n int
	if err := reopened.QueryRow(`SELECT COUNT(*) FROM registry_types`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("恢复后应回到快照点 1 行, got %d", n)
	}

	// 密钥不匹配时必须在替换主库前失败：主库文件保持完好，且备份目录
	// 不残留新的 *-pre-restore.db（先解密校验、后安全备份的顺序保证）。
	dirEntries, err := os.ReadDir(cfg.Directory)
	if err != nil {
		t.Fatal(err)
	}
	before := len(dirEntries)
	badKey := filepath.Join(dir, "bad.key")
	other := make([]byte, 32)
	other[0] = 0xAA
	if err := os.WriteFile(badKey, other, 0o600); err != nil {
		t.Fatal(err)
	}
	badCfg := cfg
	badCfg.EncryptionKeyFile = badKey
	if _, err := RestoreBackup(handle, badCfg, dbPath, name); err == nil {
		t.Error("密钥不匹配的恢复应失败")
	}
	dirEntries, err = os.ReadDir(cfg.Directory)
	if err != nil {
		t.Fatal(err)
	}
	if len(dirEntries) != before {
		t.Errorf("失败的恢复不应在备份目录留残留: before=%d after=%d", before, len(dirEntries))
	}
	for _, e := range dirEntries {
		if strings.HasSuffix(e.Name(), "-pre-restore.db") && e.Name() != safety {
			t.Errorf("密钥错误的恢复尝试不应产生 pre-restore 残留: %s", e.Name())
		}
	}
	check, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer check.Close()
	if err := check.QueryRow(`SELECT COUNT(*) FROM registry_types`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("恢复失败后主库不应被破坏: %v (%d)", err, n)
	}

	// 备份文件不存在应报错。
	if _, err := RestoreBackup(handle, cfg, dbPath, "backup-19990101T000000.db"); err == nil {
		t.Error("不存在的备份应报错")
	}
}

// TestRestoreBackupSafetyFailureNoResidue 恢复前安全备份自身失败
// （以关闭库句柄模拟 VACUUM INTO 必败）时：返回错误且不留任何
// pre-restore 半成品残留。
func TestRestoreBackupSafetyFailureNoResidue(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "main.db")
	handle := newRestorableDB(t, dbPath)
	cfg := config.BackupConfig{Enabled: true, Directory: filepath.Join(dir, "bk")}
	if err := TryRunBackup(handle, cfg); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(cfg.Directory)
	if err != nil || len(entries) != 1 {
		t.Fatalf("应产生 1 个备份: %v", err)
	}
	name := entries[0].Name()

	// 句柄关闭 → VACUUM INTO 必败，恢复应在安全备份阶段失败
	handle.Close()
	if _, err := RestoreBackup(handle, cfg, dbPath, name); err == nil {
		t.Error("安全备份失败应返回错误")
	}
	entries, err = os.ReadDir(cfg.Directory)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != name {
		t.Errorf("失败路径不应残留 pre-restore 半成品: %v", entries)
	}
}
