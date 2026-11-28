package config

import (
	"os"
	"strings"
	"testing"
)

// loadYAMLAllowErr 加载可能校验失败的配置，返回原始 error 供表断言。
func loadYAMLAllowErr(t *testing.T, extra string) (*Config, error) {
	t.Helper()
	y := "database:\n  driver: sqlite\n  path: /tmp/x.db\n" + extra
	p, err := os.CreateTemp("", "cfg-*.yaml")
	if err != nil {
		t.Fatalf("创建临时文件: %v", err)
	}
	defer os.Remove(p.Name())
	if err := os.WriteFile(p.Name(), []byte(y), 0o600); err != nil {
		t.Fatalf("写入临时文件: %v", err)
	}
	return Load(p.Name())
}

// TestBootstrapAdminDefaults 未配置 bootstrap 段时回填缺省用户名与姓名。
func TestBootstrapAdminDefaults(t *testing.T) {
	cfg := loadYAML(t, "")
	a := cfg.Bootstrap.Admin
	if a.Username != DefaultBuiltinAdminUsername {
		t.Errorf("缺省 username = %q, want %q", a.Username, DefaultBuiltinAdminUsername)
	}
	if a.DisplayName != DefaultBuiltinAdminDisplayName {
		t.Errorf("缺省 display_name = %q, want %q", a.DisplayName, DefaultBuiltinAdminDisplayName)
	}
	if a.Password != "" || a.PasswordFile != "" {
		t.Errorf("缺省不应有密码来源, password=%q password_file=%q", a.Password, a.PasswordFile)
	}
}

// TestBootstrapAdminExplicit 显式配置保留（含首尾空白清洗）。
func TestBootstrapAdminExplicit(t *testing.T) {
	cfg := loadYAML(t, ""+
		"bootstrap:\n"+
		"  admin:\n"+
		"    username: \" opsadmin \"\n"+
		"    display_name: \" 运维 root \"\n"+
		"    email: \" ops@example.com \"\n"+
		"    phone: \" 13800138000 \"\n"+
		"    password: \" SuperSecret123 \"\n")
	a := cfg.Bootstrap.Admin
	if a.Username != "opsadmin" {
		t.Errorf("username = %q, want opsadmin", a.Username)
	}
	if a.DisplayName != "运维 root" {
		t.Errorf("display_name = %q, want 运维 root", a.DisplayName)
	}
	if a.Email != "ops@example.com" {
		t.Errorf("email = %q", a.Email)
	}
	if a.Phone != "13800138000" {
		t.Errorf("phone = %q", a.Phone)
	}
	if a.Password != "SuperSecret123" {
		t.Errorf("password = %q", a.Password)
	}
}

// TestBootstrapAdminValidation fail-fast 校验：非法配置必须拒绝启动。
func TestBootstrapAdminValidation(t *testing.T) {
	longUser := strings.Repeat("a", 65)
	cases := []struct {
		name  string
		extra string
	}{
		{"用户名含中文", "bootstrap:\n  admin:\n    username: \"管理员\"\n"},
		{"用户名含空格", "bootstrap:\n  admin:\n    username: \"op sadmin\"\n"},
		{"用户名超长", "bootstrap:\n  admin:\n    username: \"" + longUser + "\"\n"},
		{"手机号非法", "bootstrap:\n  admin:\n    phone: \"123\"\n"},
		{"密码与密码文件互斥", "bootstrap:\n  admin:\n    password: \"SuperSecret123\"\n" +
			"    password_file: \"/tmp/pass\"\n"},
		{"密码短于 min_length", "security:\n  password:\n    min_length: 12\n" +
			"bootstrap:\n  admin:\n    password: \"short7x\"\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := loadYAMLAllowErr(t, tc.extra); err == nil {
				t.Fatalf("期望 Load 报错，实际通过")
			}
		})
	}
	// 正向：显式 min_length 下足够长的密码应通过
	if _, err := loadYAMLAllowErr(t, "security:\n  password:\n    min_length: 12\n"+
		"bootstrap:\n  admin:\n    password: \"SuperSecret123\"\n"); err != nil {
		t.Fatalf("合法配置不应报错: %v", err)
	}
}
