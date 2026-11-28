package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLicenseConfigTrimAndDefault(t *testing.T) {
	t.Run("缺省留空即disabled", func(t *testing.T) {
		cfg := defaultConfig(t)
		if cfg.License.File != "" {
			t.Errorf("缺省 license.file 应为空（disabled）, got %q", cfg.License.File)
		}
	})

	t.Run("路径去除首尾空白", func(t *testing.T) {
		cfg := defaultConfig(t)
		cfg.License.File = "  /etc/aiformly/keys/license  "
		if err := cfg.validate(); err != nil {
			t.Fatalf("validate: %v", err)
		}
		if cfg.License.File != "/etc/aiformly/keys/license" {
			t.Errorf("license.file 应去除首尾空白, got %q", cfg.License.File)
		}
	})
}

// defaultConfig 构造可通过 validate 的最小合法配置（sqlite 路径必填）。
func defaultConfig(t *testing.T) *Config {
	t.Helper()
	return &Config{Database: DatabaseConfig{Driver: "sqlite", Path: filepath.Join(t.TempDir(), "test.db")}}
}

func TestLicenseConfigFromYAML(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "app.yaml")
	yaml := `
database:
  driver: sqlite
  path: /tmp/x.db
license:
  file: /etc/aiformly/keys/license
`
	if err := os.WriteFile(path, []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.License.File != "/etc/aiformly/keys/license" {
		t.Errorf("license.file 未正确解析: %q", cfg.License.File)
	}
}
