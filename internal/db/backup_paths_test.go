package db

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"

	"github.com/c1ngular/aiformly/internal/config"
	"github.com/c1ngular/aiformly/migrations"
	_ "modernc.org/sqlite"
)

// TestPostMigrateIdempotentPostRun 全量迁移后的库上 PostMigrate 可安全执行
// 且幂等：重复调用不报错、不改动业务数据与迁移记录（PRAGMA optimize 仅
// 维护查询计划统计，属守护式收尾，语义必须是「可任意重放」）。
func TestPostMigrateIdempotentPostRun(t *testing.T) {
	handle, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { handle.Close() })
	if err := Migrate(handle, migrations.FS); err != nil {
		t.Fatalf("全量迁移: %v", err)
	}
	if _, err := handle.Exec(`INSERT INTO registry_types (code, name) VALUES ('demo', '示例')`); err != nil {
		t.Fatal(err)
	}

	PostMigrate(handle)
	PostMigrate(handle) // 幂等：重复执行

	var types, versions int
	if err := handle.QueryRow(`SELECT COUNT(*) FROM registry_types`).Scan(&types); err != nil || types != 1 {
		t.Fatalf("业务数据不应被改动: %v (%d)", err, types)
	}
	if err := handle.QueryRow(`SELECT COUNT(*) FROM schema_migrations`).Scan(&versions); err != nil || versions == 0 {
		t.Fatalf("迁移记录不应被改动: %v (%d)", err, versions)
	}
}

// TestPostMigrateFailOpenOnClosedHandle PostMigrate 是 fail-open 收尾：
// PRAGMA 执行失败（以关闭句柄触发）仅记日志，不 panic、不上抛。
func TestPostMigrateFailOpenOnClosedHandle(t *testing.T) {
	handle, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	if err := Migrate(handle, migrations.FS); err != nil {
		t.Fatalf("全量迁移: %v", err)
	}
	handle.Close()

	PostMigrate(handle) // 不应 panic
}

// TestRestoreBackupEmptyDBPath 主库路径未配置时拒绝恢复（即使备份文件存在）。
func TestRestoreBackupEmptyDBPath(t *testing.T) {
	dir := t.TempDir()
	handle := testHandle(t)
	if _, err := handle.Exec(`CREATE TABLE t (v TEXT)`); err != nil {
		t.Fatal(err)
	}
	cfg := config.BackupConfig{Enabled: true, Directory: dir}
	if err := RunBackup(handle, cfg); err != nil {
		t.Fatalf("RunBackup: %v", err)
	}
	entries, err := os.ReadDir(cfg.Directory)
	if err != nil || len(entries) != 1 {
		t.Fatalf("应产生 1 个备份: %v", err)
	}
	if _, err := RestoreBackup(handle, cfg, "", entries[0].Name()); err == nil {
		t.Error("未配置主库路径应报错")
	}
}

// TestRunBackupEncryptFailureLeavesNothing 加密失败（密钥文件格式非法）时
// RunBackup 返回错误，且目录内不残留明文快照或半成品密文。
func TestRunBackupEncryptFailureLeavesNothing(t *testing.T) {
	handle := testHandle(t)
	if _, err := handle.Exec(`CREATE TABLE t (v TEXT)`); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	badKey := filepath.Join(dir, "bad.key")
	if err := os.WriteFile(badKey, []byte("not-a-key"), 0o600); err != nil {
		t.Fatal(err)
	}
	bkDir := filepath.Join(dir, "bk")
	err := RunBackup(handle, config.BackupConfig{
		Enabled:           true,
		Directory:         bkDir,
		Encrypt:           true,
		EncryptionKeyFile: badKey,
	})
	if err == nil {
		t.Fatal("密钥非法时 RunBackup 应报错")
	}
	entries, readErr := os.ReadDir(bkDir)
	if readErr != nil {
		t.Fatalf("备份目录应已创建: %v", readErr)
	}
	if len(entries) != 0 {
		t.Fatalf("加密失败不应残留任何产物: %v", entries)
	}
}

// TestRunBackupMkdirFailure 备份目录无法创建（父路径被文件占用）时报错。
func TestRunBackupMkdirFailure(t *testing.T) {
	handle := testHandle(t)
	dir := t.TempDir()
	blocker := filepath.Join(dir, "blocker")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	err := RunBackup(handle, config.BackupConfig{
		Enabled:   true,
		Directory: filepath.Join(blocker, "sub"),
	})
	if err == nil {
		t.Fatal("目录创建失败应报错")
	}
}

// TestRunBackupVacuumFailure 在线备份底层失败（以关闭句柄触发）时报错。
func TestRunBackupVacuumFailure(t *testing.T) {
	handle, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := handle.Exec(`CREATE TABLE t (v TEXT)`); err != nil {
		t.Fatal(err)
	}
	handle.Close()
	if err := RunBackup(handle, config.BackupConfig{Enabled: true, Directory: t.TempDir()}); err == nil {
		t.Error("句柄已关闭时 RunBackup 应报错")
	}
}

// TestCleanExpiredMissingDir 备份目录不可读时 cleanExpired 仅记日志不 panic。
func TestCleanExpiredMissingDir(t *testing.T) {
	cleanExpired(config.BackupConfig{Directory: filepath.Join(t.TempDir(), "none")}) // 不应 panic
}

// TestDecryptFileFailureModes 解密失败模式：备份文件缺失 / 密钥文件缺失，
// 均返回错误而非 panic。
func TestDecryptFileFailureModes(t *testing.T) {
	dir := t.TempDir()
	keyFile, _ := newDKeyFile(t)

	// 备份文件不存在
	if _, err := decryptFile(filepath.Join(dir, "none.db.enc"), keyFile); err == nil {
		t.Error("备份文件缺失应报错")
	}

	// 密钥文件不存在
	plainPath, _ := newDPlain(t, dir, "backup-20260101T000000.db")
	if err := encryptFile(plainPath, keyFile); err != nil {
		t.Fatalf("encryptFile: %v", err)
	}
	if _, err := decryptFile(plainPath+".enc", filepath.Join(dir, "missing.key")); err == nil {
		t.Error("密钥文件缺失应报错")
	}
}

// TestEncryptFileFailureModes 加密失败模式：明文缺失 / 密钥文件格式非法，
// 均返回错误而非 panic（明文 .db 原样保留，供后续人工排查）。
func TestEncryptFileFailureModes(t *testing.T) {
	dir := t.TempDir()
	keyFile, _ := newDKeyFile(t)

	// 明文文件不存在
	if err := encryptFile(filepath.Join(dir, "none.db"), keyFile); err == nil {
		t.Error("明文缺失应报错")
	}

	// 密钥文件格式非法
	plainPath, _ := newDPlain(t, dir, "backup-20260101T000000.db")
	badKey := filepath.Join(dir, "bad.key")
	if err := os.WriteFile(badKey, []byte("not-a-key"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := encryptFile(plainPath, badKey); err == nil {
		t.Error("密钥非法应报错")
	}
	if _, err := os.Stat(plainPath); err != nil {
		t.Errorf("加密失败时明文应保留: %v", err)
	}
}

// TestCopyFileFailureModes 按块复制失败模式：源缺失 / 目标目录不可创建。
func TestCopyFileFailureModes(t *testing.T) {
	dir := t.TempDir()
	if err := copyFile(filepath.Join(dir, "missing"), filepath.Join(dir, "dst")); err == nil {
		t.Error("源文件缺失应报错")
	}
	src, _ := newDPlain(t, dir, "backup-20260101T000000.db")
	if err := copyFile(src, filepath.Join(dir, "missing-dir", "dst")); err == nil {
		t.Error("目标目录不存在应报错")
	}
}
