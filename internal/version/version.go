// Package version 应用版本号。
// 发布构建通过 -ldflags "-X gitea.f.lijiang.cn/ushow/dutymgr/internal/version.Version=<git describe>" 注入；
// 未注入时回退 Go 工具链烙印的 VCS 信息（go build 在 git 仓库内自动记录），
// 仍取不到则为 "dev"。
package version

import "runtime/debug"

// Version 构建期注入的版本号（git describe --tags --always --dirty）。
var Version = ""

// Current 返回当前版本号：ldflags 注入值优先，其次 VCS 烙印（短哈希，
// 工作区有未提交改动时追加 -dirty），兜底 "dev"。
func Current() string {
	if Version != "" {
		return Version
	}
	if bi, ok := debug.ReadBuildInfo(); ok {
		rev := ""
		dirty := false
		for _, s := range bi.Settings {
			switch s.Key {
			case "vcs.revision":
				rev = s.Value
			case "vcs.modified":
				dirty = s.Value == "true"
			}
		}
		if len(rev) > 7 {
			rev = rev[:7]
		}
		if rev != "" {
			if dirty {
				return "git-" + rev + "-dirty"
			}
			return "git-" + rev
		}
	}
	return "dev"
}
