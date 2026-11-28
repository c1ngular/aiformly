package config

import (
	"strings"
	"testing"
)

// TestAppTheme 主题预设名清洗与白名单校验矩阵：
// 空/内置别名/非法值一律返回空串（使用内置默认主题，fail-open）。
func TestAppTheme(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"", ""},
		{"   ", ""},
		{"default", ""},
		{"Default", ""},
		{"none", ""},
		{"wechat-green", "wechat-green"},
		{"  WeChat-Green  ", "wechat-green"}, // 大小写与空白清洗
		{"tcloud_black", "tcloud_black"},     // 下划线允许
		{"../etc/passwd", ""},
		{"a/b", ""},
		{"a\\b", ""},
		{"a b", ""},
		{"a.b", ""},
		{"-abc", ""},
		{".hidden", ""},
		{"含中文", ""},
		{strings.Repeat("a", 65), ""}, // 超 64 位上限
		{strings.Repeat("a", 64), strings.Repeat("a", 64)},
	}
	cfg := &Config{}
	for _, tc := range cases {
		cfg.App.Theme = tc.in
		if got := cfg.AppTheme(); got != tc.want {
			t.Errorf("AppTheme(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

// TestAppThemeDir 主题目录：显式配置优先并清洗空白，缺省 themes/。
func TestAppThemeDir(t *testing.T) {
	cfg := &Config{}
	if got := cfg.AppThemeDir(); got != "themes" {
		t.Errorf("缺省主题目录 = %q, want %q", got, "themes")
	}
	cfg.App.ThemeDir = " /opt/aiformly/themes "
	if got := cfg.AppThemeDir(); got != "/opt/aiformly/themes" {
		t.Errorf("显式目录应清洗空白 = %q, want %q", got, "/opt/aiformly/themes")
	}
}
