//go:build !linux && !windows && !darwin

package sysstats

// memory / loadAvg / hostUptime 其余平台不实现，返回 N/A。
func memory() (Memory, bool)    { return Memory{}, false }
func loadAvg() (float64, bool)  { return 0, false }
func hostUptime() (int64, bool) { return 0, false }
