//go:build darwin

package sysstats

import (
	"time"

	"golang.org/x/sys/unix"
)

// hostUptime kern.boottime：macOS/BSD 实现。
func hostUptime() (int64, bool) {
	tv, err := unix.SysctlTimeval("kern.boottime")
	if err != nil {
		return 0, false
	}
	uptime := time.Now().Unix() - int64(tv.Sec)
	if uptime < 0 {
		return 0, false
	}
	return uptime, true
}
