package app

import (
	"crypto/tls"
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	"github.com/c1ngular/aiformly/internal/config"
	"github.com/c1ngular/aiformly/internal/db"
	"github.com/c1ngular/aiformly/internal/settings"
	"github.com/c1ngular/aiformly/migrations"

	_ "modernc.org/sqlite"
)

// 生命周期装配纯函数的单元测试：备份配置叠加与 TLS 版本解析。
// 两者都是启动路径上的小而关键的缺省值逻辑（此前零覆盖）。

// newLifecycleDB 建临时库并跑全量迁移（settings 表由迁移创建）。
func newLifecycleDB(t *testing.T) *sql.DB {
	t.Helper()
	handle, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "lifecycle.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { handle.Close() })
	if err := db.Migrate(handle, migrations.FS); err != nil {
		t.Fatalf("迁移: %v", err)
	}
	return handle
}

// TestEffectiveBackupCfg 备份配置叠加运行设置：settings 表的
// backup_retention_days 优先于 yaml 基准值，其余字段原样保留；
// 未设置/非正数/非法值回落基准（deny-by-fallback 语义）。
func TestEffectiveBackupCfg(t *testing.T) {
	handle := newLifecycleDB(t)
	base := config.BackupConfig{
		Enabled:           true,
		Interval:          2 * time.Hour,
		Directory:         "/tmp/backup-dir",
		RetentionDays:     30,
		Encrypt:           true,
		EncryptionKeyFile: "/tmp/backup.key",
	}

	// 未设置运行设置 → 原样回落 yaml 基准
	got := effectiveBackupCfg(handle, base)
	if got.RetentionDays != 30 {
		t.Errorf("未设置时 RetentionDays = %d, want 30（回落 yaml）", got.RetentionDays)
	}

	// 已设置运行设置 → 覆盖保留天数
	if err := settings.Set(handle, settings.KeyBackupRetentionDays, "7"); err != nil {
		t.Fatal(err)
	}
	got = effectiveBackupCfg(handle, base)
	if got.RetentionDays != 7 {
		t.Errorf("设置 7 后 RetentionDays = %d, want 7", got.RetentionDays)
	}
	// 其余字段不受影响（effectiveBackupCfg 只允许覆盖保留天数这一格）
	if got.Directory != base.Directory || !got.Encrypt || got.Interval != base.Interval ||
		got.Enabled != base.Enabled || got.EncryptionKeyFile != base.EncryptionKeyFile {
		t.Errorf("其余字段被意外改动: %+v, want 基于 %+v 仅改 RetentionDays", got, base)
	}

	// 非法值回落基准（settings.BackupRetentionDays 对非正数/非数字回退）
	for _, bad := range []string{"0", "-5", "abc", ""} {
		if err := settings.Set(handle, settings.KeyBackupRetentionDays, bad); err != nil {
			t.Fatal(err)
		}
		if got := effectiveBackupCfg(handle, base); got.RetentionDays != 30 {
			t.Errorf("非法值 %q 时 RetentionDays = %d, want 30（回落 yaml）", bad, got.RetentionDays)
		}
	}
}

// TestParseTLSVersion TLS 最低版本解析：仅 "TLS1.3" 升到 1.3，
// 其余一切取值（含空串/小写/未知值）缺省 1.2（保守地板，fail-safe）。
func TestParseTLSVersion(t *testing.T) {
	cases := []struct {
		in   string
		want uint16
	}{
		{"TLS1.3", tls.VersionTLS13},
		{"TLS1.2", tls.VersionTLS12},
		{"", tls.VersionTLS12},
		{"tls1.3", tls.VersionTLS12}, // 大小写敏感：未精确匹配走缺省
		{"SSLv3", tls.VersionTLS12},  // 未知值不降级到更弱协议
	}
	for _, c := range cases {
		if got := parseTLSVersion(c.in); got != c.want {
			t.Errorf("parseTLSVersion(%q) = %#x, want %#x", c.in, got, c.want)
		}
	}
}
