//go:build unix

package sysstats

import "golang.org/x/sys/unix"

// diskUsage statfs：Unix 全家（Linux/macOS/BSD）统一实现。
func diskUsage(path string) (DiskUsage, bool) {
	var st unix.Statfs_t
	if err := unix.Statfs(path, &st); err != nil {
		return DiskUsage{}, false
	}
	bsize := uint64(st.Bsize)
	total := st.Blocks * bsize
	free := st.Bavail * bsize // 非特权用户可用（与应用同视角）
	if total == 0 {
		return DiskUsage{}, false
	}
	return DiskUsage{
		TotalBytes:  total,
		FreeBytes:   free,
		UsedPercent: float64(total-free) * 100 / float64(total),
	}, true
}
