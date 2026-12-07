package api

import (
	"net/http"
	"testing"
	"time"

	"github.com/c1ngular/aiformly/internal/middleware"
)

// TestStatsSummaryMonthRatio 概览卡片的环比分支：上月与本月各有可见记录时
// month_ratio 非 null、本月计数 ≥ 上月计数对应的合理下界、活跃人数正确。
func TestStatsSummaryMonthRatio(t *testing.T) {
	handle := newSStatsDB(t)
	h := newSStatsHandler(t, handle)

	// 与 handler 同口径计算边界：上月月初 +2 天、本月今天零点各补一条记录
	//（用户 1，类型 1），保证无论运行日期如何都分别落在上月/本月窗口内
	today, _, _, prevMonthStart := localBoundaries(time.Now())
	inPrev := boundaryUTC(prevMonthStart.AddDate(0, 0, 2))
	inMonth := boundaryUTC(today)
	seed := []string{
		`INSERT INTO entries (id, registry_type_id, created_by, updated_by, created_at, updated_at) VALUES
			(7, 1, 1, 1, '` + inPrev + `', '` + inPrev + `'),
			(8, 1, 1, 1, '` + inMonth + `', '` + inMonth + `')`,
	}
	for _, s := range seed {
		if _, err := handle.Exec(s); err != nil {
			t.Fatalf("预置环比记录: %v: %s", err, s)
		}
	}

	u := &middleware.User{ID: 1, Role: middleware.RoleAdmin}
	rec := newSStatsDo(t, h, u, "/api/stats/summary")
	var resp newSStatsSummaryResp
	getSStatsDecode(t, rec, http.StatusOK, &resp)

	// fixture：t1 可见记录 e1(用户1) e2/e3/e6(用户2)；本测试补 7/8（用户1）
	if resp.Global.Total != 8 {
		t.Errorf("global.total = %d, want 8", resp.Global.Total)
	}
	if resp.Mine.Total != 6 {
		t.Errorf("mine.total = %d, want 6（用户 1：e1/e3/e4/e5 + 7/8）", resp.Mine.Total)
	}
	// 上月记录使 month_ratio 从 null 翻转为数值
	if resp.MonthRatio == nil {
		t.Fatalf("上月有记录时 month_ratio 不应为 null")
	}
	if *resp.MonthRatio < 0 {
		t.Errorf("month_ratio = %v, 不应为负（本月 ≥ 1、上月 ≥ 1）", *resp.MonthRatio)
	}
	if resp.Global.Month < 2 {
		t.Errorf("本月计数应含 e1/e5/e8: %+v", resp.Global)
	}
	if resp.Global.Week < 1 {
		t.Errorf("本周计数应含今天零点的记录: %+v", resp.Global)
	}
	if resp.ActiveUsers != 1 {
		t.Errorf("active_users = %d, want 1（本月仅用户 1 有记录）", resp.ActiveUsers)
	}
}

// TestStatsSummaryScopeError 权限作用域解析失败（库连接不可用）时概览卡片
// 诚实返回 500 而非全零假成功。
func TestStatsSummaryScopeError(t *testing.T) {
	handle := newSStatsDB(t)
	h := newSStatsHandler(t, handle)
	if err := handle.Close(); err != nil {
		t.Fatalf("关闭库: %v", err)
	}
	rec := newSStatsDo(t, h, &middleware.User{ID: 1, Role: middleware.RoleAdmin}, "/api/stats/summary")
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("库不可用应 500, got %d: %s", rec.Code, rec.Body.String())
	}
	if rec.Body.String() == "" {
		t.Error("应带错误文案")
	}
}
