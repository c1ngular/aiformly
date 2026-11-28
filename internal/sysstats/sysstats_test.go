package sysstats

import "testing"

// TestSnapshotCoherence 各指标冒烟测试：当前平台取得到则数值必须自洽，
// 取不到（ok=false）也合法——原则是"能取到的必须可信，取不到的显示 N/A"。
func TestSnapshotCoherence(t *testing.T) {
	if du, ok := Disk(t.TempDir()); ok {
		if du.TotalBytes == 0 {
			t.Error("Disk ok 时 TotalBytes 不应为 0")
		}
		if du.FreeBytes > du.TotalBytes {
			t.Errorf("FreeBytes(%d) 不应大于 TotalBytes(%d)", du.FreeBytes, du.TotalBytes)
		}
		if du.UsedPercent < 0 || du.UsedPercent > 100 {
			t.Errorf("UsedPercent=%v 超出 [0,100]", du.UsedPercent)
		}
	}

	if m, ok := MemoryInfo(); ok {
		if m.TotalBytes == 0 {
			t.Error("Memory ok 时 TotalBytes 不应为 0")
		}
		if m.AvailableBytes > m.TotalBytes {
			t.Errorf("AvailableBytes(%d) 不应大于 TotalBytes(%d)", m.AvailableBytes, m.TotalBytes)
		}
	}

	if load, ok := Load(); ok && load < 0 {
		t.Errorf("Load=%v 不应为负", load)
	}

	if up, ok := Uptime(); ok && up <= 0 {
		t.Errorf("Uptime=%d 应为正数", up)
	}
}
