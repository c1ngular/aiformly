package bootstrap

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"

	"github.com/c1ngular/aiformly/internal/auth"
	"github.com/c1ngular/aiformly/internal/config"
	"github.com/c1ngular/aiformly/internal/db"
	"github.com/c1ngular/aiformly/migrations"
	_ "modernc.org/sqlite"
)

// newTestDB 内存库 + 全量迁移 + 外键开启。
func newTestDB(t *testing.T) *sql.DB {
	t.Helper()
	handle, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { handle.Close() })
	if _, err := handle.Exec(`PRAGMA foreign_keys = ON`); err != nil {
		t.Fatal(err)
	}
	if err := db.Migrate(handle, migrations.FS); err != nil {
		t.Fatalf("全量迁移: %v", err)
	}
	return handle
}

// testCfg 测试用配置（argon2id 参数与生产 app.yaml 一致）。
func testCfg(admin config.BootstrapAdminConfig) *config.Config {
	return &config.Config{
		Security: config.SecurityConfig{
			PasswordHash: config.PasswordHashConfig{
				Algorithm: "argon2id", MemoryKiB: 65536, Iterations: 3,
				Parallelism: 2, SaltLength: 16, KeyLength: 32,
			},
		},
		Bootstrap: config.BootstrapConfig{Admin: admin},
	}
}

func userRow(t *testing.T, handle *sql.DB) (username, displayName, email, phone, role string, isBuiltin int, hash string) {
	t.Helper()
	err := handle.QueryRow(`
		SELECT username, display_name, email, phone, role, is_builtin, password_hash FROM users`).
		Scan(&username, &displayName, &email, &phone, &role, &isBuiltin, &hash)
	if err != nil {
		t.Fatalf("读取用户: %v", err)
	}
	return
}

// TestRunCreatesDefaultAdmin 空库 + 未配置段：按缺省创建 admin/systemadmin，随机密码可验证。
func TestRunCreatesDefaultAdmin(t *testing.T) {
	handle := newTestDB(t)
	cfg := testCfg(config.BootstrapAdminConfig{
		Username:    config.DefaultBuiltinAdminUsername,
		DisplayName: config.DefaultBuiltinAdminDisplayName,
	})
	created, initialPassword, err := Run(handle, cfg)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !created || initialPassword == "" {
		t.Fatalf("created=%v initialPassword 非空=%v, want true/true", created, initialPassword != "")
	}
	username, displayName, email, phone, role, isBuiltin, hash := userRow(t, handle)
	if username != "admin" || displayName != "系统管理员" || email != "" || phone != "" {
		t.Fatalf("用户列不符: %s/%s/%s/%s", username, displayName, email, phone)
	}
	if role != "systemadmin" || isBuiltin != 1 {
		t.Fatalf("role=%s is_builtin=%d, want systemadmin/1", role, isBuiltin)
	}
	if ok, err := auth.VerifyPassword(initialPassword, hash); err != nil || !ok {
		t.Fatalf("随机密码验证失败: ok=%v err=%v", ok, err)
	}
}

// TestRunConfiguredAdmin 按 bootstrap.admin 配置创建：密码不回显，各列落库正确。
func TestRunConfiguredAdmin(t *testing.T) {
	handle := newTestDB(t)
	cfg := testCfg(config.BootstrapAdminConfig{
		Username:    "opsadmin",
		DisplayName: "运维 root",
		Email:       "ops@example.com",
		Phone:       "13800138000",
		Password:    "SuperSecret123",
	})
	created, initialPassword, err := Run(handle, cfg)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !created {
		t.Fatal("created = false, want true")
	}
	if initialPassword != "" {
		t.Fatalf("配置来源密码不应回显, got %q", initialPassword)
	}
	username, displayName, email, phone, _, _, hash := userRow(t, handle)
	if username != "opsadmin" || displayName != "运维 root" ||
		email != "ops@example.com" || phone != "13800138000" {
		t.Fatalf("用户列不符: %s/%s/%s/%s", username, displayName, email, phone)
	}
	if ok, err := auth.VerifyPassword("SuperSecret123", hash); err != nil || !ok {
		t.Fatalf("配置密码验证失败: ok=%v err=%v", ok, err)
	}
}

// TestRunPasswordFilePrecedence password 与 password_file 同配时文件优先。
func TestRunPasswordFilePrecedence(t *testing.T) {
	handle := newTestDB(t)
	file := filepath.Join(t.TempDir(), "bootstrap.password")
	if err := os.WriteFile(file, []byte("FilePass12345\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := testCfg(config.BootstrapAdminConfig{
		Username:     "opsadmin",
		Password:     "SuperSecret123",
		PasswordFile: file,
	})
	created, initialPassword, err := Run(handle, cfg)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !created || initialPassword != "" {
		t.Fatalf("created=%v initialPassword=%q, want true/空", created, initialPassword)
	}
	_, _, _, _, _, _, hash := userRow(t, handle)
	if ok, err := auth.VerifyPassword("FilePass12345", hash); err != nil || !ok {
		t.Fatalf("密码文件应优先生效: ok=%v err=%v", ok, err)
	}
	if ok, _ := auth.VerifyPassword("SuperSecret123", hash); ok {
		t.Fatal("明文 password 不应生效")
	}
}

// TestRunPasswordFileMissing 密码文件缺失：报错且不落任何用户（事务回滚）。
func TestRunPasswordFileMissing(t *testing.T) {
	handle := newTestDB(t)
	cfg := testCfg(config.BootstrapAdminConfig{
		Username:     "opsadmin",
		PasswordFile: filepath.Join(t.TempDir(), "not-exist"),
	})
	if _, _, err := Run(handle, cfg); err == nil {
		t.Fatal("密码文件缺失应报错")
	}
	var n int
	if err := handle.QueryRow(`SELECT COUNT(*) FROM users`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("失败引导不应落库, users=%d", n)
	}
}

// TestRunExistingAdminNoop 已有管理员：整段忽略，连密码文件缺失都不报错。
func TestRunExistingAdminNoop(t *testing.T) {
	handle := newTestDB(t)
	if _, err := handle.Exec(`
		INSERT INTO users (username, password_hash, display_name, role)
		VALUES ('root', 'x', 'R', 'systemadmin')`); err != nil {
		t.Fatal(err)
	}
	cfg := testCfg(config.BootstrapAdminConfig{
		Username:     "opsadmin",
		PasswordFile: filepath.Join(t.TempDir(), "not-exist"),
	})
	created, initialPassword, err := Run(handle, cfg)
	if err != nil {
		t.Fatalf("已有管理员时不应触碰 bootstrap 段: %v", err)
	}
	if created || initialPassword != "" {
		t.Fatalf("created=%v initialPassword=%q, want false/空", created, initialPassword)
	}
	var n int
	if err := handle.QueryRow(`SELECT COUNT(*) FROM users`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("不应新增用户, users=%d", n)
	}
}

// TestRunIdempotent 连续两次 Run，第二次不再创建。
func TestRunIdempotent(t *testing.T) {
	handle := newTestDB(t)
	cfg := testCfg(config.BootstrapAdminConfig{
		Username: config.DefaultBuiltinAdminUsername,
		Password: "SuperSecret123",
	})
	if _, _, err := Run(handle, cfg); err != nil {
		t.Fatalf("首次 Run: %v", err)
	}
	created, initialPassword, err := Run(handle, cfg)
	if err != nil {
		t.Fatalf("二次 Run: %v", err)
	}
	if created || initialPassword != "" {
		t.Fatalf("二次 Run created=%v initialPassword=%q, want false/空", created, initialPassword)
	}
}
