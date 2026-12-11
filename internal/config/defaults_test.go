package config

import (
	"os"
	"testing"
	"time"
)

// loadYAML 写临时配置文件并加载（最小合法配置 + 追加段）。
func loadYAML(t *testing.T, extra string) *Config {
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
	cfg, err := Load(p.Name())
	if err != nil {
		t.Fatalf("Load 失败: %v", err)
	}
	return cfg
}

// TestPasswordMinLengthDefault 未配置 min_length 时补缺省 8（NIST 800-63B）；
// 显式配置优先。
func TestPasswordMinLengthDefault(t *testing.T) {
	cfg := loadYAML(t, "")
	if cfg.Security.Password.MinLength != 8 {
		t.Errorf("缺省 min_length = %d, want 8", cfg.Security.Password.MinLength)
	}
	cfg = loadYAML(t, "security:\n  password:\n    min_length: 12\n")
	if cfg.Security.Password.MinLength != 12 {
		t.Errorf("显式 min_length = %d, want 12", cfg.Security.Password.MinLength)
	}
	// 非法值（0/负数）同样回退缺省
	cfg = loadYAML(t, "security:\n  password:\n    min_length: 0\n")
	if cfg.Security.Password.MinLength != 8 {
		t.Errorf("min_length=0 应回退缺省, got %d", cfg.Security.Password.MinLength)
	}
}

// TestAuthorizationDefaultEnabled 授权开关缺省开启（fail-closed）：未写
// authorization 段、段为空或未写 enabled 时均为 true，只有显式 false 才关闭——
// 漏配不应让部署无声地失去全部权限校验。
func TestAuthorizationDefaultEnabled(t *testing.T) {
	if cfg := loadYAML(t, ""); !cfg.Authorization.Enabled {
		t.Error("未配置 authorization 段时应默认开启")
	}
	if cfg := loadYAML(t, "authorization:\n"); !cfg.Authorization.Enabled {
		t.Error("authorization 段为空时应默认开启")
	}
	if cfg := loadYAML(t, "authorization: {}\n"); !cfg.Authorization.Enabled {
		t.Error("authorization 为空映射时应默认开启")
	}
	if cfg := loadYAML(t, "authorization:\n  enabled: true\n"); !cfg.Authorization.Enabled {
		t.Error("显式 true 应开启")
	}
	if cfg := loadYAML(t, "authorization:\n  enabled: false\n"); cfg.Authorization.Enabled {
		t.Error("显式 false 应关闭")
	}
}

// TestLoginRateLimitWindowDefault 开启限流但未配窗口时补缺省 1m；
// 关闭限流（rate_limit=0）时不强制窗口。
func TestLoginRateLimitWindowDefault(t *testing.T) {
	cfg := loadYAML(t, "security:\n  login:\n    rate_limit: 5\n")
	if cfg.Security.Login.RateLimitWindow != time.Minute {
		t.Errorf("缺省 rate_limit_window = %v, want 1m", cfg.Security.Login.RateLimitWindow)
	}
	cfg = loadYAML(t, "security:\n  login:\n    rate_limit: 0\n")
	if cfg.Security.Login.RateLimitWindow != 0 {
		t.Errorf("rate_limit=0 时不应补窗口, got %v", cfg.Security.Login.RateLimitWindow)
	}
}
