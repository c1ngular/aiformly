//go:build windows

package sysstats

import "golang.org/x/sys/windows"

// diskUsage GetDiskFreeSpaceEx：Windows 实现。
func diskUsage(path string) (DiskUsage, bool) {
	var freeToCaller, total, totalFree uint64
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return DiskUsage{}, false
	}
	if err := windows.GetDiskFreeSpaceEx(p, &freeToCaller, &total, &totalFree); err != nil {
		return DiskUsage{}, false
	}
	if total == 0 {
		return DiskUsage{}, false
	}
	return DiskUsage{
		TotalBytes:  total,
		FreeBytes:   freeToCaller,
		UsedPercent: float64(total-freeToCaller) * 100 / float64(total),
	}, true
}
