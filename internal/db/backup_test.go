package db

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/c1ngular/aiformly/internal/config"
	"github.com/c1ngular/aiformly/migrations"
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

// newRestorableDB 在 path 建一个能通过严格恢复校验的库：全量迁移 + 至少
// 一个用户与一个信息类型（verifySQLiteFile 要求 schema_migrations 可读、
// 且 users / registry_types 非空）。
func newRestorableDB(t *testing.T, path string) *sql.DB {
	t.Helper()
	handle, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { handle.Close() })
	if err := Migrate(handle, migrations.FS); err != nil {
		t.Fatalf("全量迁移: %v", err)
	}
	seed := []string{
		`INSERT INTO users (id, username, password_hash, display_name) VALUES (1, 'alice', 'x', '阿花')`,
		`INSERT INTO registry_types (id, code, name) VALUES (1, 'demo', '示例类型')`,
	}
	for _, s := range seed {
		if _, err := handle.Exec(s); err != nil {
			t.Fatalf("预置数据: %v: %s", err, s)
		}
	}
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

// TestRestoreBackup 验证：备份 → 修改数据 → 恢复 → 主库文件回到备份时点，
// 且恢复成功后原连接池已关闭（fail-closed，不允许继续往旧 inode 写入）。
func TestRestoreBackup(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "main.db")
	handle := newRestorableDB(t, dbPath)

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
	if _, err := handle.Exec(`INSERT INTO registry_types (code, name) VALUES ('after', '备份后新增')`); err != nil {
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
	// 恢复已关闭连接池：此后任何写入都必须失败，而不是落到已被替换的旧文件
	if err := handle.Ping(); err == nil {
		t.Fatal("恢复成功后原连接池应已关闭（继续写入会静默丢失）")
	}

	// 重新打开主库验证内容回到备份时点
	reopened, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	var count int
	if err := reopened.QueryRow(`SELECT COUNT(*) FROM registry_types`).Scan(&count); err != nil {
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
	handle := newRestorableDB(t, dbPath)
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

// TestRunSnapshotIgnoresEnabled 升级前快照必须忽略 backup.enabled：
// 站点关闭日常备份时，部署脚本仍要拿到真实的回退点。
func TestRunSnapshotIgnoresEnabled(t *testing.T) {
	handle := testHandle(t)
	if _, err := handle.Exec(`CREATE TABLE t (v TEXT)`); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "bk")
	cfg := config.BackupConfig{Enabled: false, Directory: dir}

	if err := RunBackup(handle, cfg); err != nil {
		t.Fatalf("RunBackup: %v", err)
	}
	if entries, err := os.ReadDir(dir); err == nil && len(entries) != 0 {
		t.Fatalf("Enabled=false 时 RunBackup 不应产生产物: %v", entries)
	}

	if err := RunSnapshot(handle, cfg); err != nil {
		t.Fatalf("RunSnapshot: %v", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 {
		t.Fatalf("RunSnapshot 应产生 1 个产物: %v", err)
	}
}

// TestVerifySQLiteFileAcceptsMigratedDB 全量迁移且关键表非空的快照应通过校验。
func TestVerifySQLiteFileAcceptsMigratedDB(t *testing.T) {
	path := filepath.Join(t.TempDir(), "snap.db")
	handle := newRestorableDB(t, path)
	if err := handle.Close(); err != nil {
		t.Fatal(err)
	}
	if err := verifySQLiteFile(path); err != nil {
		t.Fatalf("合规快照应通过校验: %v", err)
	}
}

// TestVerifySQLiteFileRejectsUnknownMigration 备份含当前二进制未内嵌的迁移
// （来自更新的版本）时必须拒绝：旧二进制无法安全承载更新的 schema。
func TestVerifySQLiteFileRejectsUnknownMigration(t *testing.T) {
	path := filepath.Join(t.TempDir(), "snap.db")
	handle, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	stmts := []string{
		`CREATE TABLE schema_migrations (version TEXT PRIMARY KEY, applied_at TEXT NOT NULL DEFAULT (datetime('now')), checksum TEXT)`,
		`CREATE TABLE users (id INTEGER PRIMARY KEY, username TEXT)`,
		`CREATE TABLE registry_types (id INTEGER PRIMARY KEY, code TEXT)`,
		`INSERT INTO schema_migrations (version) VALUES ('9999_from_newer_binary')`,
		`INSERT INTO users (id, username) VALUES (1, 'alice')`,
		`INSERT INTO registry_types (id, code) VALUES (1, 'demo')`,
	}
	for _, s := range stmts {
		if _, err := handle.Exec(s); err != nil {
			t.Fatalf("构造快照: %v: %s", err, s)
		}
	}
	if err := handle.Close(); err != nil {
		t.Fatal(err)
	}
	if err := verifySQLiteFile(path); err == nil {
		t.Fatal("含未知迁移版本的快照应被拒绝")
	}
}

// TestVerifySQLiteFileRejectsEmptyKeyTables users 为空的快照（空实例/未初始化）
// 必须拒绝：覆盖主库等于静默清空全部业务数据。
func TestVerifySQLiteFileRejectsEmptyKeyTables(t *testing.T) {
	path := filepath.Join(t.TempDir(), "snap.db")
	handle, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if err := Migrate(handle, migrations.FS); err != nil {
		t.Fatalf("全量迁移: %v", err)
	}
	if _, err := handle.Exec(`INSERT INTO registry_types (id, code, name) VALUES (1, 'demo', '示例类型')`); err != nil {
		t.Fatal(err)
	}
	if err := handle.Close(); err != nil {
		t.Fatal(err)
	}
	if err := verifySQLiteFile(path); err == nil {
		t.Fatal("users 为空的快照应被拒绝")
	}
}

// TestVerifySQLiteFileRejectsForeignKeyViolation 外键不一致的快照必须拒绝
// （foreign_key_check 有违规行）。
func TestVerifySQLiteFileRejectsForeignKeyViolation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "snap.db")
	handle := newRestorableDB(t, path)
	// 关闭外键约束写入悬空引用（同连接内执行，避免连接池换连接导致 pragma 失效）
	conn, err := handle.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(context.Background(), `PRAGMA foreign_keys = OFF`); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(context.Background(),
		`INSERT INTO entries (id, registry_type_id, created_by, updated_by) VALUES (1, 999, 1, 1)`); err != nil {
		t.Fatalf("写入悬空外键行: %v", err)
	}
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	if err := handle.Close(); err != nil {
		t.Fatal(err)
	}
	if err := verifySQLiteFile(path); err == nil {
		t.Fatal("外键不一致的快照应被拒绝")
	}
}
