package version

import (
	"regexp"
	"testing"
)

// TestCurrentPriority 验证版本号来源优先级：ldflags 注入 > VCS 烙印 > dev。
func TestCurrentPriority(t *testing.T) {
	// 注入值必须原样返回（恢复现场避免污染其他测试）。
	orig := Version
	t.Cleanup(func() { Version = orig })

	Version = "v1.2.3-test"
	if got := Current(); got != "v1.2.3-test" {
		t.Fatalf("注入 Version=%q 时 Current() = %q，应原样返回", "v1.2.3-test", got)
	}

	// 未注入时在 git 仓库内构建应得到 VCS 烙印（git-短哈希[-dirty]）；
	// 取不到烙印则兜底 "dev"。两种结果都合法，但必须是其一。
	Version = ""
	got := Current()
	valid := regexp.MustCompile(`^(git-[0-9a-f]{7}(-dirty)?|dev)$`)
	if !valid.MatchString(got) {
		t.Fatalf("Version 未注入时 Current() = %q，应匹配 git-短哈希[-dirty] 或 dev", got)
	}
}
