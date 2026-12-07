package db

import (
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/c1ngular/aiformly/internal/config"
)

func testHandle(t *testing.T) *sql.DB {
	t.Helper()
	handle, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { handle.Close() })
	return handle
}

func TestTryRunBackupConcurrency(t *testing.T) {
	handle := testHandle(t)
	cfg := config.BackupConfig{
		Enabled:       true,
		Directory:     filepath.Join(t.TempDir(), "bk"),
		RetentionDays: 1,
	}
	if err := TryRunBackup(handle, cfg); err != nil {
		t.Fatal(err)
	}
	// 占住互斥标记时应拒绝并发备份
	backupRunning.Store(true)
	defer backupRunning.Store(false)
	if err := TryRunBackup(handle, cfg); !errors.Is(err, ErrBackupInProgress) {
		t.Fatalf("并发备份应返回 ErrBackupInProgress, got %v", err)
	}
}

func TestListBackups(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{
		"backup-20260101T000000.db", "backup-20260102T000000.db.enc",
		"other.db", "notes.txt", "backup-partial",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	list, err := ListBackups(config.BackupConfig{Directory: dir})
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 {
		t.Fatalf("应只列出 2 个备份产物, got %d: %+v", len(list), list)
	}
	for _, b := range list {
		if b.Name == "backup-20260102T000000.db.enc" && !b.Encrypted {
			t.Fatal("加密备份 encrypted 标记错误")
		}
		if b.SizeBytes != 1 || b.Mtime == "" {
			t.Fatalf("备份信息不完整: %+v", b)
		}
	}
}

func TestListBackupsMissingDir(t *testing.T) {
	if _, err := ListBackups(config.BackupConfig{Directory: filepath.Join(t.TempDir(), "none")}); err == nil {
		t.Fatal("目录不存在应返回错误")
	}
}

// TestRestoreBackup 验证：备份 → 修改数据 → 恢复 → 主库文件回到备份时点。
func TestRestoreBackup(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "main.db")
	handle, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer handle.Close()
	if _, err := handle.Exec(`CREATE TABLE t (id INTEGER PRIMARY KEY, v TEXT)`); err != nil {
		t.Fatal(err)
	}
	if _, err := handle.Exec(`INSERT INTO t (v) VALUES ('v1')`); err != nil {
		t.Fatal(err)
	}

	cfg := config.BackupConfig{
		Enabled:   true,
		Directory: filepath.Join(dir, "bk"),
	}
	if err := TryRunBackup(handle, cfg); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(cfg.Directory)
	if err != nil || len(entries) != 1 {
		t.Fatalf("应产生 1 个备份: %v", err)
	}
	backupName := entries[0].Name()

	// 备份后修改数据
	if _, err := handle.Exec(`INSERT INTO t (v) VALUES ('v2')`); err != nil {
		t.Fatal(err)
	}

	// 恢复
	safety, err := RestoreBackup(handle, cfg, dbPath, backupName)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(safety, backupPrefix) || !strings.HasSuffix(safety, ".db") {
		t.Fatalf("安全备份名不合法: %s", safety)
	}

	// 重新打开主库验证内容回到备份时点
	reopened, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	var count int
	if err := reopened.QueryRow(`SELECT COUNT(*) FROM t`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("恢复后应只剩 1 行, got %d", count)
	}
}

// TestRestoreBackupRejectsCorruptBackup 损坏的明文备份不得覆盖主库：
// 校验先于安全备份，失败时主库原样保留、也不产生 *-pre-restore.db 残留。
func TestRestoreBackupRejectsCorruptBackup(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "main.db")
	handle, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer handle.Close()
	if _, err := handle.Exec(`CREATE TABLE t (id INTEGER PRIMARY KEY, v TEXT)`); err != nil {
		t.Fatal(err)
	}
	if _, err := handle.Exec(`INSERT INTO t (v) VALUES ('v1')`); err != nil {
		t.Fatal(err)
	}

	bkDir := filepath.Join(dir, "bk")
	if err := os.MkdirAll(bkDir, 0o700); err != nil {
		t.Fatal(err)
	}
	name := backupPrefix + "20260101T000000.db"
	if err := os.WriteFile(filepath.Join(bkDir, name), []byte("not a sqlite database"), 0o600); err != nil {
		t.Fatal(err)
	}

	if _, err := RestoreBackup(handle, config.BackupConfig{Directory: bkDir}, dbPath, name); err == nil {
		t.Fatal("损坏备份应被拒绝")
	}

	// 主库内容未被覆盖
	var count int
	if err := handle.QueryRow(`SELECT COUNT(*) FROM t`).Scan(&count); err != nil {
		t.Fatalf("主库应仍可读: %v", err)
	}
	if count != 1 {
		t.Fatalf("主库不应被损坏备份替换, got %d 行", count)
	}
	// 校验先于安全备份：不应留下 pre-restore 残留
	entries, err := os.ReadDir(bkDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.Contains(e.Name(), "pre-restore") {
			t.Fatalf("校验失败不应产生安全备份残留: %s", e.Name())
		}
	}
}

// TestRestoreBackupLeavesNoTempFile 成功恢复后不得留下 .restore-*.tmp 残留。
func TestRestoreBackupLeavesNoTempFile(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "main.db")
	handle, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer handle.Close()
	if _, err := handle.Exec(`CREATE TABLE t (v TEXT)`); err != nil {
		t.Fatal(err)
	}
	cfg := config.BackupConfig{Enabled: true, Directory: filepath.Join(dir, "bk")}
	if err := RunBackup(handle, cfg); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(cfg.Directory)
	if err != nil || len(entries) != 1 {
		t.Fatalf("应产生 1 个备份: %v", err)
	}
	if _, err := RestoreBackup(handle, cfg, dbPath, entries[0].Name()); err != nil {
		t.Fatal(err)
	}
	left, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range left {
		if strings.Contains(e.Name(), ".restore-") {
			t.Fatalf("恢复后不应留下临时文件: %s", e.Name())
		}
	}
}

// TestRestoreBackupInvalidName 验证路径穿越防护。
func TestRestoreBackupInvalidName(t *testing.T) {
	cfg := config.BackupConfig{Directory: t.TempDir()}
	handle := testHandle(t)
	for _, bad := range []string{"../main.db", "x.db", "backup-../../etc.db"} {
		if _, err := RestoreBackup(handle, cfg, filepath.Join(t.TempDir(), "m.db"), bad); err == nil {
			t.Fatalf("非法名 %q 应被拒绝", bad)
		}
	}
}

// TestValidBackupName 覆盖下载/恢复接口共用的文件名校验。
func TestValidBackupName(t *testing.T) {
	for _, ok := range []string{
		"backup-20260101T000000.db", "backup-20260101T000000.db.enc",
		"backup-20260101T120000-pre-restore.db",
	} {
		if !ValidBackupName(ok) {
			t.Fatalf("%q 应合法", ok)
		}
	}
	for _, bad := range []string{"main.db", "backup-x.db", "../backup-20260101T000000.db", ""} {
		if ValidBackupName(bad) {
			t.Fatalf("%q 应非法", bad)
		}
	}
}

// TestUniqueBackupTarget 同秒撞名时生成唯一名而非复用已存在路径：
// 时间戳精确到秒，旧实现直接 os.Remove 先删旧产物会造成静默覆盖。
func TestUniqueBackupTarget(t *testing.T) {
	dir := t.TempDir()
	stem := backupPrefix + "20260101T000000"

	// 目标不存在：直接返回原名
	first := uniqueBackupTarget(dir, stem)
	if first != filepath.Join(dir, stem+".db") {
		t.Fatalf("无撞名时应返回原名, got %s", first)
	}
	// 占住目标：第二次必须返回带后缀的唯一名，且仍满足命名规则
	if err := os.WriteFile(first, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	second := uniqueBackupTarget(dir, stem)
	if second == first {
		t.Fatal("目标已存在时应生成唯一名")
	}
	if !ValidBackupName(filepath.Base(second)) {
		t.Errorf("唯一名应满足备份命名规则: %s", second)
	}
	// 第三个同样唯一
	if err := os.WriteFile(second, []byte("new"), 0o600); err != nil {
		t.Fatal(err)
	}
	third := uniqueBackupTarget(dir, stem)
	if third == first || third == second {
		t.Fatalf("第三次撞名仍应唯一: %s", third)
	}
	if !ValidBackupName(filepath.Base(third)) {
		t.Errorf("唯一名应满足备份命名规则: %s", third)
	}
}

// TestRunBackupSameSecondNoOverwrite 同秒撞名时 RunBackup 不删除/覆盖
// 旧快照：预置与当前秒同名的目标文件，备份后旧内容原样保留、新快照
// 另落唯一名（修复前 os.Remove(target) 会先删旧产物再静默覆盖）。
func TestRunBackupSameSecondNoOverwrite(t *testing.T) {
	handle := testHandle(t)
	if _, err := handle.Exec(`CREATE TABLE t (v TEXT)`); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	stem := backupPrefix + time.Now().Format("20060102T150405")
	oldPath := filepath.Join(dir, stem+".db")
	if err := os.WriteFile(oldPath, []byte("old-snapshot"), 0o600); err != nil {
		t.Fatal(err)
	}

	cfg := config.BackupConfig{Enabled: true, Directory: dir, RetentionDays: 30}
	if err := RunBackup(handle, cfg); err != nil {
		t.Fatalf("RunBackup: %v", err)
	}

	data, err := os.ReadFile(oldPath)
	if err != nil || string(data) != "old-snapshot" {
		t.Fatalf("同名旧快照被覆盖或删除: %v (%q)", err, data)
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 2 {
		t.Fatalf("新旧备份应共存 2 个产物: %v", err)
	}
}
