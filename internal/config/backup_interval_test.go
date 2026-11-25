package config

import (
	"os"
	"testing"
	"time"
)

func TestBackupIntervalParsing(t *testing.T) {
	y := "server:\n  host: 0.0.0.0\n  port: 443\ndatabase:\n  driver: sqlite\n  path: /tmp/x.db\nbackup:\n  enabled: true\n  interval: 24h\n"
	p, _ := os.CreateTemp("", "cfg-*.yaml")
	defer os.Remove(p.Name())
	_ = os.WriteFile(p.Name(), []byte(y), 0600)
	cfg, err := Load(p.Name())
	if err != nil {
		t.Fatalf("Load 失败: %v", err)
	}
	if cfg.Backup.Interval != 24*time.Hour {
		t.Fatalf("interval 解析错误: %v", cfg.Backup.Interval)
	}
}
