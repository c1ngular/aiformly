//go:build windows

package sysstats

import (
	"time"

	"golang.org/x/sys/windows"
)

// memory x/sys/windows 未封装 GlobalMemoryStatusEx，诚实返回 N/A
// （部署目标为 Linux，Windows 仅 CA 客户端场景）。
func memory() (Memory, bool) { return Memory{}, false }

// loadAvg Windows 无负载均值概念，N/A。
func loadAvg() (float64, bool) { return 0, false }

// hostUptime DurationSinceBoot（内核自开机毫秒）。
func hostUptime() (int64, bool) {
	return int64(windows.DurationSinceBoot() / time.Millisecond), true
}
