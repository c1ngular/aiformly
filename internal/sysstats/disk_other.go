//go:build !unix && !windows

package sysstats

// diskUsage 其余平台不实现，返回 N/A。
func diskUsage(path string) (DiskUsage, bool) { return DiskUsage{}, false }
