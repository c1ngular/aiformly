// Package sysstats 跨平台读取系统级指标：磁盘、内存、负载、主机运行时长。
// 原则：每个平台只实现能可靠获取的指标，取不到时返回 ok=false（前端显示 N/A），
// 不引入第三方依赖（磁盘/Windows 内存用 golang.org/x/sys，已在依赖树内）。
package sysstats

// DiskUsage 数据卷磁盘用量（DB/备份所在卷，最关键的系统指标）。
type DiskUsage struct {
	TotalBytes  uint64  `json:"total_bytes"`
	FreeBytes   uint64  `json:"free_bytes"`
	UsedPercent float64 `json:"used_percent"`
}

// Memory 主机内存总量/可用量。
type Memory struct {
	TotalBytes     uint64 `json:"total_bytes"`
	AvailableBytes uint64 `json:"available_bytes"`
}

// Disk 返回 path 所在卷的用量；平台不支持时 ok=false。
func Disk(path string) (DiskUsage, bool) {
	return diskUsage(path)
}

// MemoryInfo 返回主机内存信息；平台不支持时 ok=false。
// 注意：容器内通常读到宿主机数值（cgroup 限额未解析）。
func MemoryInfo() (Memory, bool) {
	return memory()
}

// Load 返回 1 分钟负载均值；平台不支持时 ok=false。
func Load() (float64, bool) {
	return loadAvg()
}

// Uptime 返回主机开机时长（秒）；平台不支持时 ok=false。
func Uptime() (int64, bool) {
	return hostUptime()
}
