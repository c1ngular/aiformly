//go:build linux

package sysstats

import (
	"os"
	"strconv"
	"strings"
)

// memory /proc/meminfo：MemTotal / MemAvailable（kB）。
func memory() (Memory, bool) {
	data, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return Memory{}, false
	}
	fields := map[string]uint64{}
	for _, line := range strings.Split(string(data), "\n") {
		name, value, found := strings.Cut(line, ":")
		if !found {
			continue
		}
		kb, err := strconv.ParseUint(strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(value), " kB")), 10, 64)
		if err != nil {
			continue
		}
		fields[strings.TrimSpace(name)] = kb * 1024
	}
	total, avail := fields["MemTotal"], fields["MemAvailable"]
	if total == 0 {
		return Memory{}, false
	}
	return Memory{TotalBytes: total, AvailableBytes: avail}, true
}

// loadAvg /proc/loadavg 首字段（1 分钟均值）。
func loadAvg() (float64, bool) {
	data, err := os.ReadFile("/proc/loadavg")
	if err != nil {
		return 0, false
	}
	v, err := strconv.ParseFloat(strings.Split(strings.TrimSpace(string(data)), " ")[0], 64)
	if err != nil {
		return 0, false
	}
	return v, true
}

// hostUptime /proc/uptime 首字段（秒）。
func hostUptime() (int64, bool) {
	data, err := os.ReadFile("/proc/uptime")
	if err != nil {
		return 0, false
	}
	f, err := strconv.ParseFloat(strings.Fields(strings.TrimSpace(string(data)))[0], 64)
	if err != nil {
		return 0, false
	}
	return int64(f), true
}
