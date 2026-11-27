package api

import (
	"regexp"
	"testing"
	"time"
)

// TestLocalBoundaries 今日/本周（周一起）/本月/上月边界计算。
func TestLocalBoundaries(t *testing.T) {
	// 2026-11-27 是周五
	now := time.Date(2026, 11, 27, 15, 4, 5, 0, time.UTC)
	today, weekStart, monthStart, prevMonthStart := localBoundaries(now)

	if got := today.Format("2006-01-02"); got != "2026-11-27" {
		t.Errorf("today = %s, want 2026-11-27", got)
	}
	if today.Hour() != 0 || today.Minute() != 0 {
		t.Error("today 应为当日零点")
	}
	if got := weekStart.Format("2006-01-02"); got != "2026-11-23" {
		t.Errorf("weekStart（周一）= %s, want 2026-11-23", got)
	}
	if got := monthStart.Format("2006-01-02"); got != "2026-11-01" {
		t.Errorf("monthStart = %s", got)
	}
	if got := prevMonthStart.Format("2006-01-02"); got != "2026-10-01" {
		t.Errorf("prevMonthStart = %s", got)
	}

	// 周日：2026-11-29（周日）的周起点应为 11-23
	_, weekStartSun, _, _ := localBoundaries(time.Date(2026, 11, 29, 8, 0, 0, 0, time.UTC))
	if got := weekStartSun.Format("2006-01-02"); got != "2026-11-23" {
		t.Errorf("周日的周起点 = %s, want 2026-11-23", got)
	}
}

// TestEndOfDayTruncateDay 日末/日零点转换。
func TestEndOfDayTruncateDay(t *testing.T) {
	in := time.Date(2026, 11, 27, 13, 45, 30, 0, time.UTC)
	end := endOfDay(in)
	if end.Hour() != 23 || end.Minute() != 59 || end.Second() != 59 {
		t.Errorf("endOfDay = %v", end)
	}
	start := truncateDay(in)
	if start.Hour() != 0 || start.Minute() != 0 || start.Second() != 0 {
		t.Errorf("truncateDay = %v", start)
	}
}

// TestMonthsBetween 月份跨度（含首尾月）。
func TestMonthsBetween(t *testing.T) {
	cases := []struct {
		from, to string
		want     int
	}{
		{"2026-11-01", "2026-11-30", 1},
		{"2026-01-01", "2026-12-31", 12},
		{"2025-11-01", "2026-11-30", 13},
		{"2026-11-30", "2026-11-01", 1}, // 倒序月份分量相同
	}
	for _, c := range cases {
		f, _ := time.Parse("2006-01-02", c.from)
		t2, _ := time.Parse("2006-01-02", c.to)
		if got := monthsBetween(f, t2); got != c.want {
			t.Errorf("monthsBetween(%s, %s) = %d, want %d", c.from, c.to, got, c.want)
		}
	}
}

// TestTruncateRunes 按 rune 截断并追加省略号。
func TestTruncateRunes(t *testing.T) {
	if got := truncateRunes("  hello  ", 10); got != "hello" {
		t.Errorf("短文本应裁剪空白: %q", got)
	}
	if got := truncateRunes("你好世界", 2); got != "你好…" {
		t.Errorf("截断应保留省略号: %q", got)
	}
	if got := truncateRunes("", 5); got != "" {
		t.Errorf("空串: %q", got)
	}
	if got := truncateRunes("abc", 3); got != "abc" {
		t.Errorf("恰好等于上限不截断: %q", got)
	}
}

// TestBoundaryUTC 本地时刻 → UTC 存储口径文本。
func TestBoundaryUTC(t *testing.T) {
	in := time.Date(2026, 11, 27, 8, 0, 0, 0, time.UTC)
	if got := boundaryUTC(in); got != "2026-11-27 08:00:00" {
		t.Errorf("boundaryUTC = %q", got)
	}
}

// TestTZModifier 时区修正串格式（+HH:MM / -HH:MM）。
func TestTZModifier(t *testing.T) {
	re := regexp.MustCompile(`^[+-]\d{2}:\d{2}$`)
	if !re.MatchString(tzModifier()) {
		t.Errorf("tzModifier 格式异常: %q", tzModifier())
	}
}
