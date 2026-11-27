//go:build darwin

package sysstats

// memory / loadAvg macOS 开发机不实现，返回 N/A（生产目标为 Linux 服务器）。
func memory() (Memory, bool)   { return Memory{}, false }
func loadAvg() (float64, bool) { return 0, false }
