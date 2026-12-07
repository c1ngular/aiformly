package api

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/c1ngular/aiformly/internal/db"
	"github.com/c1ngular/aiformly/internal/middleware"
	"github.com/c1ngular/aiformly/internal/permissions"
	"github.com/c1ngular/aiformly/migrations"

	_ "modernc.org/sqlite"
)

// newSStatsDB 建文件库（t.TempDir 下）并全量迁移，预置统计场景：
// 类型 t1/t2（启用）、t3（停用）；t1 有文本字段 f1、选项字段 f2（选项集 1）、
// 停用文本字段 f5；t2 有文本字段 f4。
// 记录（created_at 用远古日期保证与运行日期无关）：
//
//	e1（t1,u1,now）e2（t1,u2,2001-01-01 10:00）e3（t1,u1,2001-01-02 12:00）
//	e4（t2,u1,2001-01-15 12:00）e5（t3,u1,now）e6（t1,u2,2001-01-01 12:00）。
//
// 用文件库而非 :memory:：Recent/Distribution 存在「行集未关闭时再开查询」
// 的嵌套访问，:memory: 下第二个连接拿到的是空库。
func newSStatsDB(t *testing.T) *sql.DB {
	t.Helper()
	handle, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatalf("打开文件库: %v", err)
	}
	t.Cleanup(func() { handle.Close() })
	if err := db.Migrate(handle, migrations.FS); err != nil {
		t.Fatalf("全量迁移: %v", err)
	}
	seed := []string{
		`INSERT INTO users (id, username, password_hash, display_name, role) VALUES
			(1, 'alice', 'x', '阿花', 'admin'), (2, 'bob', 'x', '阿伟', 'normal')`,
		`INSERT INTO registry_types (id, code, name, enabled, config) VALUES
			(1, 'demo', '示例类型', 1, ''),
			(2, 'other', '其他类型', 1, ''),
			(3, 'off', '停用类型', 0, '')`,
		`INSERT INTO option_sets (id, code, name) VALUES (1, 'level', '级别')`,
		`INSERT INTO options (id, option_set_id, label, value) VALUES
			(1, 1, '高', 'high'), (2, 1, '低', 'low')`,
		`INSERT INTO fields (id, registry_type_id, key, name, field_type, option_set_id, sort_order, enabled) VALUES
			(1, 1, 'name', '姓名', 'text', NULL, 0, 1),
			(2, 1, 'level', '级别', 'select', 1, 1, 1),
			(4, 2, 'title', '标题', 'text', NULL, 0, 1),
			(5, 1, 'hidden', '隐藏', 'text', NULL, 2, 0)`,
		`INSERT INTO entries (id, registry_type_id, created_by, updated_by, created_at, updated_at) VALUES
			(1, 1, 1, 1, datetime('now'), datetime('now')),
			(2, 1, 2, 2, '2001-01-01 10:00:00', '2001-01-01 10:00:00'),
			(3, 1, 1, 1, '2001-01-02 12:00:00', '2001-01-02 12:00:00'),
			(4, 2, 1, 1, '2001-01-15 12:00:00', '2001-01-15 12:00:00'),
			(5, 3, 1, 1, datetime('now'), datetime('now')),
			(6, 1, 2, 2, '2001-01-01 12:00:00', '2001-01-01 12:00:00')`,
		`INSERT INTO entry_values (entry_id, field_id, value) VALUES
			(1, 1, '陈晓'), (2, 1, '旧值2'), (3, 1, '旧值3'), (4, 4, '其他标题'), (6, 1, '老值6'),
			(1, 2, 'high'), (2, 2, 'high,low'), (3, 2, 'high')`,
	}
	for _, s := range seed {
		if _, err := handle.Exec(s); err != nil {
			t.Fatalf("预置数据: %v: %s", err, s)
		}
	}
	return handle
}

// newSStatsHandler 构造 Stats handler（全量迁移后种子矩阵即生效）。
func newSStatsHandler(t *testing.T, handle *sql.DB) *Stats {
	t.Helper()
	pm, err := permissions.NewManager(handle)
	if err != nil {
		t.Fatalf("加载权限矩阵: %v", err)
	}
	return NewStats(handle, pm)
}

// newSStatsDo 以指定用户身份调用 Stats handler 方法并返回响应记录器。
func newSStatsDo(t *testing.T, h *Stats, u *middleware.User, target string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, target, nil)
	if u != nil {
		req = req.WithContext(middleware.ContextWithUser(req.Context(), u))
	}
	rec := httptest.NewRecorder()
	h.newSStatsServe(rec, req)
	return rec
}

// newSStatsServe 按路径前缀分发到对应方法（测试内部路由器）。
func (h *Stats) newSStatsServe(w http.ResponseWriter, r *http.Request) {
	switch {
	case newSHasPrefix(r, "/api/stats/summary"):
		h.Summary(w, r)
	case newSHasPrefix(r, "/api/stats/trend"):
		h.Trend(w, r)
	case newSHasPrefix(r, "/api/stats/by-user"):
		h.ByUser(w, r)
	case newSHasPrefix(r, "/api/stats/distribution"):
		h.Distribution(w, r)
	case newSHasPrefix(r, "/api/stats/recent"):
		h.Recent(w, r)
	default:
		panic("未知统计路径: " + r.URL.Path)
	}
}

func newSHasPrefix(r *http.Request, prefix string) bool {
	return len(r.URL.Path) >= len(prefix) && r.URL.Path[:len(prefix)] == prefix
}

// getSStatsDecode 解析响应体 JSON 到 v（非 2xx 时先报错）。
func getSStatsDecode(t *testing.T, rec *httptest.ResponseRecorder, wantCode int, v any) {
	t.Helper()
	if rec.Code != wantCode {
		t.Fatalf("状态码 = %d, want %d: %s", rec.Code, wantCode, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), v); err != nil {
		t.Fatalf("解析响应: %v: %s", err, rec.Body.String())
	}
}

type newSStatsCard struct {
	Total int `json:"total"`
	Today int `json:"today"`
	Week  int `json:"week"`
	Month int `json:"month"`
}

type newSStatsSummaryResp struct {
	Global      newSStatsCard `json:"global"`
	Mine        newSStatsCard `json:"mine"`
	ActiveUsers int           `json:"active_users"`
	MonthRatio  *float64      `json:"month_ratio"`
}

// TestStatsSummaryCards 概览卡片：总量/个人量/活跃人数/typeFilter/环比 null。
func TestStatsSummaryCards(t *testing.T) {
	handle := newSStatsDB(t)
	h := newSStatsHandler(t, handle)
	u := &middleware.User{ID: 1, Role: middleware.RoleAdmin}

	rec := newSStatsDo(t, h, u, "/api/stats/summary")
	var resp newSStatsSummaryResp
	getSStatsDecode(t, rec, http.StatusOK, &resp)

	if resp.Global.Total != 6 {
		t.Errorf("global.total = %d, want 6", resp.Global.Total)
	}
	if resp.Mine.Total != 4 {
		t.Errorf("mine.total = %d, want 4（用户 1 的记录）", resp.Mine.Total)
	}
	// e1/e5 建于 now，必然落在今日/本周/本月窗口内
	if resp.Global.Today < 2 || resp.Global.Week < 2 || resp.Global.Month < 2 {
		t.Errorf("now 记录应计入今日/本周/本月: %+v", resp.Global)
	}
	if resp.Global.Today > resp.Global.Week || resp.Global.Week > resp.Global.Month {
		t.Errorf("窗口计数应单调: %+v", resp.Global)
	}
	if resp.Mine.Today < 1 || resp.Mine.Month < 1 {
		t.Errorf("mine 窗口计数应含 now 记录: %+v", resp.Mine)
	}
	if resp.ActiveUsers != 1 {
		t.Errorf("active_users = %d, want 1（本月仅用户 1 有 now 记录）", resp.ActiveUsers)
	}
	if resp.MonthRatio != nil {
		t.Errorf("上月为 0 时 month_ratio 应为 null, got %v", *resp.MonthRatio)
	}
}

// TestStatsSummaryTypeFilter type_id 过滤、非法值静默忽略，以及不可见类型 403。
//
// 汇总类接口保持团队全局口径，但 type_id 必须指向可见类型：view=deny 的类型与
// 不存在的类型一律 403（两者返回同一状态码，避免成为「类型是否存在」的探针）。
// 停用类型的历史数据可读，故仍计入。
func TestStatsSummaryTypeFilter(t *testing.T) {
	handle := newSStatsDB(t)
	h := newSStatsHandler(t, handle)
	u := &middleware.User{ID: 1, Role: middleware.RoleAdmin}

	cases := []struct {
		query string
		want  int
	}{
		{"?type_id=1", 4},   // t1：e1/e2/e3/e6
		{"?type_id=2", 1},   // t2：e4
		{"?type_id=3", 1},   // t3 停用：历史数据仍可读可统计
		{"?type_id=abc", 6}, // 非法值忽略 → 全量
		{"?type_id=-1", 6},  // 负数忽略
	}
	for _, c := range cases {
		rec := newSStatsDo(t, h, u, "/api/stats/summary"+c.query)
		var resp newSStatsSummaryResp
		getSStatsDecode(t, rec, http.StatusOK, &resp)
		if resp.Global.Total != c.want {
			t.Errorf("%s: global.total = %d, want %d", c.query, resp.Global.Total, c.want)
		}
	}

	// 不存在的类型：403（与 view=deny 的类型同一状态码，不构成存在性探针）。
	rec := newSStatsDo(t, h, u, "/api/stats/summary?type_id=99")
	if rec.Code != http.StatusForbidden {
		t.Errorf("?type_id=99: 状态码 = %d, want 403: %s", rec.Code, rec.Body.String())
	}
}

type newSStatsTrendResp struct {
	Granularity string   `json:"granularity"`
	Labels      []string `json:"labels"`
	Global      []int    `json:"global"`
	Mine        []int    `json:"mine"`
}

// TestStatsTrendDayBuckets 日粒度：自定义范围分桶、全局/个人序列等长补零。
func TestStatsTrendDayBuckets(t *testing.T) {
	handle := newSStatsDB(t)
	h := newSStatsHandler(t, handle)
	u := &middleware.User{ID: 1, Role: middleware.RoleAdmin}

	rec := newSStatsDo(t, h, u, "/api/stats/trend?granularity=day&from=2001-01-01&to=2001-01-03")
	var resp newSStatsTrendResp
	getSStatsDecode(t, rec, http.StatusOK, &resp)

	if resp.Granularity != "day" {
		t.Errorf("granularity = %s, want day", resp.Granularity)
	}
	if len(resp.Labels) != 3 || len(resp.Global) != 3 || len(resp.Mine) != 3 {
		t.Fatalf("labels/global/mine 长度 = %d/%d/%d, want 3/3/3",
			len(resp.Labels), len(resp.Global), len(resp.Mine))
	}
	wantLabels := []string{"2001-01-01", "2001-01-02", "2001-01-03"}
	for i, w := range wantLabels {
		if resp.Labels[i] != w {
			t.Errorf("labels[%d] = %s, want %s", i, resp.Labels[i], w)
		}
	}
	if resp.Global[0] != 2 || resp.Global[1] != 1 || resp.Global[2] != 0 {
		t.Errorf("global = %v, want [2 1 0]", resp.Global)
	}
	if resp.Mine[0] != 0 || resp.Mine[1] != 1 || resp.Mine[2] != 0 {
		t.Errorf("mine = %v, want [0 1 0]", resp.Mine)
	}
}

// TestStatsTrendMonthBuckets 月粒度：按月分桶，YYYY-MM 标签。
func TestStatsTrendMonthBuckets(t *testing.T) {
	handle := newSStatsDB(t)
	h := newSStatsHandler(t, handle)
	u := &middleware.User{ID: 1, Role: middleware.RoleAdmin}

	rec := newSStatsDo(t, h, u, "/api/stats/trend?granularity=month&from=2001-01-01&to=2001-03-31")
	var resp newSStatsTrendResp
	getSStatsDecode(t, rec, http.StatusOK, &resp)

	if resp.Granularity != "month" {
		t.Errorf("granularity = %s, want month", resp.Granularity)
	}
	if len(resp.Labels) != 3 {
		t.Fatalf("labels 长度 = %d, want 3", len(resp.Labels))
	}
	want := []string{"2001-01", "2001-02", "2001-03"}
	for i, w := range want {
		if resp.Labels[i] != w {
			t.Errorf("labels[%d] = %s, want %s", i, resp.Labels[i], w)
		}
	}
	// 2001-01 月桶：e2/e6（用户 2）+ e3/e4（用户 1）
	if resp.Global[0] != 4 || resp.Global[1] != 0 || resp.Global[2] != 0 {
		t.Errorf("global = %v, want [4 0 0]", resp.Global)
	}
	if resp.Mine[0] != 2 {
		t.Errorf("mine[0] = %d, want 2", resp.Mine[0])
	}
}

// TestStatsTrendDefaultRange 缺省日粒度近 30 日，now 记录落在最后一个桶。
func TestStatsTrendDefaultRange(t *testing.T) {
	handle := newSStatsDB(t)
	h := newSStatsHandler(t, handle)
	u := &middleware.User{ID: 1, Role: middleware.RoleAdmin}

	rec := newSStatsDo(t, h, u, "/api/stats/trend")
	var resp newSStatsTrendResp
	getSStatsDecode(t, rec, http.StatusOK, &resp)

	if resp.Granularity != "day" || len(resp.Labels) != 30 {
		t.Fatalf("缺省应为 day/30 桶, got %s/%d", resp.Granularity, len(resp.Labels))
	}
	if resp.Global[len(resp.Global)-1] < 2 {
		t.Errorf("最后一个桶应含 now 记录（≥2）: %v", resp.Global)
	}
	if resp.Mine[len(resp.Mine)-1] < 2 {
		t.Errorf("mine 最后一个桶应含 now 记录（≥2）: %v", resp.Mine)
	}
}

// TestStatsTrendValidation 非法日期/倒序范围/超长范围均 400。
func TestStatsTrendValidation(t *testing.T) {
	handle := newSStatsDB(t)
	h := newSStatsHandler(t, handle)
	u := &middleware.User{ID: 1, Role: middleware.RoleAdmin}

	cases := []struct{ query, hint string }{
		{"?granularity=day&from=2001-13-99&to=2001-12-31", "非法起始日期"},
		{"?granularity=day&from=2001-01-01&to=2001-01-xx", "非法截止日期"},
		{"?granularity=day&from=2001-01-05&to=2001-01-01", "起始晚于截止"},
		{"?granularity=day&from=1999-01-01&to=2001-12-31", "day 超过一年"},
		{"?granularity=month&from=1990-01-01&to=2001-12-31", "month 超过五年"},
	}
	for _, c := range cases {
		rec := newSStatsDo(t, h, u, "/api/stats/trend"+c.query)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s（%s）应 400, got %d: %s", c.query, c.hint, rec.Code, rec.Body.String())
		}
	}
	// 非法 granularity 值回退 day
	rec := newSStatsDo(t, h, u, "/api/stats/trend?granularity=week&from=2001-01-01&to=2001-01-03")
	var resp newSStatsTrendResp
	getSStatsDecode(t, rec, http.StatusOK, &resp)
	if resp.Granularity != "day" {
		t.Errorf("非法 granularity 应回退 day, got %s", resp.Granularity)
	}
}

type newSStatsByUserItem struct {
	ID          int64  `json:"id"`
	DisplayName string `json:"display_name"`
	Username    string `json:"username"`
	Count       int    `json:"count"`
}

// TestStatsByUserRanking 排行按提交量倒序，from/to 范围与 type_id 过滤生效。
func TestStatsByUserRanking(t *testing.T) {
	handle := newSStatsDB(t)
	h := newSStatsHandler(t, handle)
	u := &middleware.User{ID: 1, Role: middleware.RoleAdmin}

	rec := newSStatsDo(t, h, u, "/api/stats/by-user")
	var items []newSStatsByUserItem
	getSStatsDecode(t, rec, http.StatusOK, &items)
	if len(items) != 2 {
		t.Fatalf("排行长度 = %d, want 2", len(items))
	}
	if items[0].ID != 1 || items[0].Count != 4 || items[0].Username != "alice" || items[0].DisplayName != "阿花" {
		t.Errorf("第一名 = %+v, want 用户 1 alice/阿花/4", items[0])
	}
	if items[1].ID != 2 || items[1].Count != 2 {
		t.Errorf("第二名 = %+v, want 用户 2/2", items[1])
	}

	// 范围 2001-01-01..2001-01-10：用户 2 两笔（e2/e6）多于用户 1 一笔（e3）
	rec = newSStatsDo(t, h, u, "/api/stats/by-user?from=2001-01-01&to=2001-01-10")
	items = nil
	getSStatsDecode(t, rec, http.StatusOK, &items)
	if len(items) != 2 || items[0].ID != 2 || items[0].Count != 2 || items[1].ID != 1 || items[1].Count != 1 {
		t.Errorf("范围过滤排行 = %+v, want [用户2:2, 用户1:1]", items)
	}

	// type_id=2：仅 e4（用户 1）
	rec = newSStatsDo(t, h, u, "/api/stats/by-user?type_id=2")
	items = nil
	getSStatsDecode(t, rec, http.StatusOK, &items)
	if len(items) != 1 || items[0].ID != 1 || items[0].Count != 1 {
		t.Errorf("类型过滤排行 = %+v, want [用户1:1]", items)
	}
}

type newSStatsDistItem struct {
	Value string `json:"value"`
	Label string `json:"label"`
	Count int    `json:"count"`
}

// TestStatsDistributionOptions 选项字段分布：值聚合、token 拆分、label 映射、
// 范围过滤；结果按 count 倒序。
func TestStatsDistributionOptions(t *testing.T) {
	handle := newSStatsDB(t)
	h := newSStatsHandler(t, handle)
	u := &middleware.User{ID: 1, Role: middleware.RoleAdmin}

	rec := newSStatsDo(t, h, u, "/api/stats/distribution?field_id=2")
	var items []newSStatsDistItem
	getSStatsDecode(t, rec, http.StatusOK, &items)
	if len(items) != 2 {
		t.Fatalf("分布长度 = %d, want 2: %s", len(items), rec.Body.String())
	}
	if items[0].Value != "high" || items[0].Label != "高" || items[0].Count != 3 {
		t.Errorf("第一项 = %+v, want high/高/3", items[0])
	}
	if items[1].Value != "low" || items[1].Label != "低" || items[1].Count != 1 {
		t.Errorf("第二项 = %+v, want low/低/1（逗号分隔多选拆分）", items[1])
	}

	// 范围 2001-01：仅 e2/e3 → high=2, low=1
	rec = newSStatsDo(t, h, u, "/api/stats/distribution?field_id=2&from=2001-01-01&to=2001-01-31")
	items = nil
	getSStatsDecode(t, rec, http.StatusOK, &items)
	if len(items) != 2 || items[0].Count != 2 || items[1].Count != 1 {
		t.Errorf("范围过滤分布 = %+v, want high:2 low:1", items)
	}
}

// TestStatsDistributionValidation 分布统计参数校验：字段 ID 非法/不存在/
// 未启用/非选项类。
func TestStatsDistributionValidation(t *testing.T) {
	handle := newSStatsDB(t)
	h := newSStatsHandler(t, handle)
	u := &middleware.User{ID: 1, Role: middleware.RoleAdmin}

	cases := []struct {
		query string
		code  int
		hint  string
	}{
		{"/api/stats/distribution", http.StatusBadRequest, "缺 field_id"},
		{"/api/stats/distribution?field_id=abc", http.StatusBadRequest, "非数字"},
		{"/api/stats/distribution?field_id=999", http.StatusNotFound, "字段不存在"},
		{"/api/stats/distribution?field_id=5", http.StatusNotFound, "字段已停用"},
		{"/api/stats/distribution?field_id=1", http.StatusBadRequest, "文本字段不支持分布"},
	}
	for _, c := range cases {
		rec := newSStatsDo(t, h, u, c.query)
		if rec.Code != c.code {
			t.Errorf("%s（%s）应 %d, got %d: %s", c.query, c.hint, c.code, rec.Code, rec.Body.String())
		}
	}
}

type newSStatsRecentItem struct {
	ID            int64  `json:"id"`
	CreatedAt     string `json:"created_at"`
	CreatedByName string `json:"created_by_name"`
	TypeID        int64  `json:"type_id"`
	TypeName      string `json:"type_name"`
	Summary       string `json:"summary"`
}

// TestStatsRecentList 最近动态：停用类型剔除、按时间倒序、摘要取首个文本
// 字段值、limit 钳制与 type_id 过滤。
func TestStatsRecentList(t *testing.T) {
	handle := newSStatsDB(t)
	h := newSStatsHandler(t, handle)
	u := &middleware.User{ID: 2, Role: middleware.RoleNormal}

	rec := newSStatsDo(t, h, u, "/api/stats/recent")
	var items []newSStatsRecentItem
	getSStatsDecode(t, rec, http.StatusOK, &items)
	if len(items) != 6 {
		t.Fatalf("最近动态长度 = %d, want 6（停用类型 e5 的历史数据仍可见）: %s", len(items), rec.Body.String())
	}
	wantOrder := []int64{5, 1, 4, 3, 6, 2} // now 最先（e5/e1 同秒按 id 倒序）；2001 内按时间倒序
	for i, w := range wantOrder {
		if items[i].ID != w {
			t.Errorf("items[%d].ID = %d, want %d", i, items[i].ID, w)
		}
	}
	// 首项是 e5（停用类型，历史数据仍可见；该类型无文本字段故摘要为空）
	if items[0].ID != 5 || items[0].CreatedByName != "阿花" || items[0].TypeName != "停用类型" {
		t.Errorf("首项 = %d/%s/%s, want 5/阿花/停用类型",
			items[0].ID, items[0].CreatedByName, items[0].TypeName)
	}
	if items[1].Summary != "陈晓" || items[2].Summary != "其他标题" || items[3].Summary != "旧值3" {
		t.Errorf("摘要 = %s/%s/%s, want 陈晓/其他标题/旧值3",
			items[1].Summary, items[2].Summary, items[3].Summary)
	}

	// type_id 过滤
	rec = newSStatsDo(t, h, u, "/api/stats/recent?type_id=1")
	items = nil
	getSStatsDecode(t, rec, http.StatusOK, &items)
	if len(items) != 4 || items[0].ID != 1 || items[1].ID != 3 || items[2].ID != 6 || items[3].ID != 2 {
		t.Errorf("type_id=1 最近动态 = %v, want [1 3 6 2]", newSItemIDs(items))
	}

	// limit 钳制：0 与 100 均回退 10（数据只有 6 条）
	for _, q := range []string{"?limit=0", "?limit=100", "?limit=-5"} {
		rec = newSStatsDo(t, h, u, "/api/stats/recent"+q)
		items = nil
		getSStatsDecode(t, rec, http.StatusOK, &items)
		if len(items) != 6 {
			t.Errorf("%s 应返回全部 6 条, got %d", q, len(items))
		}
	}
	// limit=2 生效
	rec = newSStatsDo(t, h, u, "/api/stats/recent?limit=2")
	items = nil
	getSStatsDecode(t, rec, http.StatusOK, &items)
	if len(items) != 2 || items[0].ID != 5 {
		t.Errorf("limit=2 = %v, want [5 1]", newSItemIDs(items))
	}
}

// TestStatsRecentOwnScope 矩阵 entries.view=own 时普通用户仅见本人记录；
// 系统管理员地板全量不受矩阵影响。
func TestStatsRecentOwnScope(t *testing.T) {
	handle := newSStatsDB(t)
	h := newSStatsHandler(t, handle)
	if _, err := handle.Exec(`UPDATE role_module_permissions SET value = 'own'
		WHERE role = 'normal' AND module = 'entries' AND action = 'view'`); err != nil {
		t.Fatalf("改矩阵: %v", err)
	}
	pm, err := permissions.NewManager(handle)
	if err != nil {
		t.Fatalf("重载矩阵: %v", err)
	}
	h.pm = pm

	u2 := &middleware.User{ID: 2, Role: middleware.RoleNormal}
	rec := newSStatsDo(t, h, u2, "/api/stats/recent")
	var items []newSStatsRecentItem
	getSStatsDecode(t, rec, http.StatusOK, &items)
	if len(items) != 2 || items[0].ID != 6 || items[1].ID != 2 {
		t.Errorf("own 作用域用户 2 = %v, want [6 2]（仅本人记录）", newSItemIDs(items))
	}

	sys := &middleware.User{ID: 1, Role: middleware.RoleSystemAdmin}
	rec = newSStatsDo(t, h, sys, "/api/stats/recent")
	items = nil
	getSStatsDecode(t, rec, http.StatusOK, &items)
	if len(items) != 6 {
		t.Errorf("系统管理员应地板全量 6 条（含停用类型历史）, got %d", len(items))
	}
}

// TestStatsRecentDeny 矩阵 entries.view=deny 时普通用户返回空列表；
// 系统管理员不受影响。
func TestStatsRecentDeny(t *testing.T) {
	handle := newSStatsDB(t)
	h := newSStatsHandler(t, handle)
	if _, err := handle.Exec(`UPDATE role_module_permissions SET value = 'deny'
		WHERE role = 'normal' AND module = 'entries' AND action = 'view'`); err != nil {
		t.Fatalf("改矩阵: %v", err)
	}
	pm, err := permissions.NewManager(handle)
	if err != nil {
		t.Fatalf("重载矩阵: %v", err)
	}
	h.pm = pm

	rec := newSStatsDo(t, h, &middleware.User{ID: 2, Role: middleware.RoleNormal}, "/api/stats/recent")
	var items []newSStatsRecentItem
	getSStatsDecode(t, rec, http.StatusOK, &items)
	if items == nil || len(items) != 0 {
		t.Errorf("deny 应返回空数组, got %v", items)
	}

	rec = newSStatsDo(t, h, &middleware.User{ID: 1, Role: middleware.RoleSystemAdmin}, "/api/stats/recent")
	items = nil
	getSStatsDecode(t, rec, http.StatusOK, &items)
	if len(items) != 6 {
		t.Errorf("系统管理员应不受 deny 影响（含停用类型历史）, got %d", len(items))
	}
}

func newSItemIDs(items []newSStatsRecentItem) []int64 {
	out := make([]int64, 0, len(items))
	for _, it := range items {
		out = append(out, it.ID)
	}
	return out
}

// newSStatsWithView 把 normal 行的 entries.view 改成指定作用域后构造 handler
// （矩阵须在 NewManager 之前改，否则内存快照仍是旧值）。
func newSStatsWithView(t *testing.T, view string) (*sql.DB, *Stats) {
	t.Helper()
	handle := newSStatsDB(t)
	if _, err := handle.Exec(`UPDATE role_module_permissions SET value = ?
		WHERE role = 'normal' AND module = 'entries' AND action = 'view'`, view); err != nil {
		t.Fatalf("改矩阵 entries.view=%s: %v", view, err)
	}
	return handle, newSStatsHandler(t, handle)
}

// TestStatsSummaryOwnScope entries.view=own：计数只含本人记录（所有接口同口径，
// 不再有「计数类接口保留团队全局视角」的特例）。
func TestStatsSummaryOwnScope(t *testing.T) {
	handle, h := newSStatsWithView(t, permissions.ValueOwn)
	_ = handle

	// bob(2)：t1 的 e2/e6
	rec := newSStatsDo(t, h, &middleware.User{ID: 2, Role: middleware.RoleNormal}, "/api/stats/summary")
	var resp newSStatsSummaryResp
	getSStatsDecode(t, rec, http.StatusOK, &resp)
	if resp.Global.Total != 2 || resp.Mine.Total != 2 {
		t.Errorf("own 作用域 bob: global=%d mine=%d, want 2/2", resp.Global.Total, resp.Mine.Total)
	}
	if resp.ActiveUsers != 0 {
		t.Errorf("own 作用域 bob 本月无记录, active_users = %d, want 0", resp.ActiveUsers)
	}

	// alice(1)：e1(t1,now) e3(t1) e4(t2) e5(t3 停用类型，历史仍计入)
	rec = newSStatsDo(t, h, &middleware.User{ID: 1, Role: middleware.RoleNormal}, "/api/stats/summary")
	resp = newSStatsSummaryResp{}
	getSStatsDecode(t, rec, http.StatusOK, &resp)
	if resp.Global.Total != 4 || resp.Mine.Total != 4 {
		t.Errorf("own 作用域 alice: global=%d mine=%d, want 4/4（含停用类型历史）",
			resp.Global.Total, resp.Mine.Total)
	}
	if resp.Global.Today < 2 {
		t.Errorf("now 记录（e1/e5）应计入今日: %+v", resp.Global)
	}

	// type_id 过滤仍按 own 收口：停用类型 3 的历史记录可统计
	rec = newSStatsDo(t, h, &middleware.User{ID: 1, Role: middleware.RoleNormal},
		"/api/stats/summary?type_id=3")
	resp = newSStatsSummaryResp{}
	getSStatsDecode(t, rec, http.StatusOK, &resp)
	if resp.Global.Total != 1 {
		t.Errorf("停用类型 type_id=3（own）= %d, want 1", resp.Global.Total)
	}
	// 别人的类型不可见时 type_id 仍可见（own 非 deny），但只计本人
	rec = newSStatsDo(t, h, &middleware.User{ID: 2, Role: middleware.RoleNormal},
		"/api/stats/summary?type_id=1")
	resp = newSStatsSummaryResp{}
	getSStatsDecode(t, rec, http.StatusOK, &resp)
	if resp.Global.Total != 2 {
		t.Errorf("type_id=1（own, bob）= %d, want 2", resp.Global.Total)
	}
}

// TestStatsSummaryDenyScope entries.view=deny：计数全零（条件恒假），
// type_id 指向不可见类型一律 403，systemadmin 地板不受影响。
func TestStatsSummaryDenyScope(t *testing.T) {
	_, h := newSStatsWithView(t, permissions.ValueDeny)
	deny := &middleware.User{ID: 2, Role: middleware.RoleNormal}

	rec := newSStatsDo(t, h, deny, "/api/stats/summary")
	var resp newSStatsSummaryResp
	getSStatsDecode(t, rec, http.StatusOK, &resp)
	if resp.Global != (newSStatsCard{}) || resp.Mine != (newSStatsCard{}) {
		t.Errorf("deny 作用域应全零: global=%+v mine=%+v", resp.Global, resp.Mine)
	}
	if resp.ActiveUsers != 0 || resp.MonthRatio != nil {
		t.Errorf("deny 作用域 active_users=%d month_ratio=%v, want 0/nil",
			resp.ActiveUsers, resp.MonthRatio)
	}
	if rec := newSStatsDo(t, h, deny, "/api/stats/summary?type_id=1"); rec.Code != http.StatusForbidden {
		t.Errorf("deny 下 type_id=1 = %d %s, want 403", rec.Code, rec.Body.String())
	}

	rec = newSStatsDo(t, h, &middleware.User{ID: 1, Role: middleware.RoleSystemAdmin}, "/api/stats/summary")
	resp = newSStatsSummaryResp{}
	getSStatsDecode(t, rec, http.StatusOK, &resp)
	if resp.Global.Total != 6 {
		t.Errorf("systemadmin 地板应全量 6 条（含停用类型历史）, got %d", resp.Global.Total)
	}
}

// TestStatsTrendOwnScope entries.view=own：global 与 mine 两条序列都只含本人记录。
func TestStatsTrendOwnScope(t *testing.T) {
	_, h := newSStatsWithView(t, permissions.ValueOwn)
	const q = "/api/stats/trend?granularity=day&from=2001-01-01&to=2001-01-03"

	rec := newSStatsDo(t, h, &middleware.User{ID: 2, Role: middleware.RoleNormal}, q)
	var resp newSStatsTrendResp
	getSStatsDecode(t, rec, http.StatusOK, &resp)
	if len(resp.Global) != 3 || resp.Global[0] != 2 || resp.Global[1] != 0 || resp.Global[2] != 0 {
		t.Errorf("own 作用域 bob global = %v, want [2 0 0]（e2/e6）", resp.Global)
	}
	if resp.Mine[0] != 2 {
		t.Errorf("own 作用域 bob mine = %v, want [2 0 0]", resp.Mine)
	}

	rec = newSStatsDo(t, h, &middleware.User{ID: 1, Role: middleware.RoleNormal}, q)
	resp = newSStatsTrendResp{}
	getSStatsDecode(t, rec, http.StatusOK, &resp)
	if resp.Global[0] != 0 || resp.Global[1] != 1 || resp.Global[2] != 0 {
		t.Errorf("own 作用域 alice global = %v, want [0 1 0]（仅 e3）", resp.Global)
	}
}

// TestStatsTrendDenyScope entries.view=deny：序列等长但全零。
func TestStatsTrendDenyScope(t *testing.T) {
	_, h := newSStatsWithView(t, permissions.ValueDeny)

	rec := newSStatsDo(t, h, &middleware.User{ID: 2, Role: middleware.RoleNormal},
		"/api/stats/trend?granularity=day&from=2001-01-01&to=2001-01-03")
	var resp newSStatsTrendResp
	getSStatsDecode(t, rec, http.StatusOK, &resp)
	if len(resp.Labels) != 3 || len(resp.Global) != 3 || len(resp.Mine) != 3 {
		t.Fatalf("deny 下序列仍应等长 3: labels=%d global=%d mine=%d",
			len(resp.Labels), len(resp.Global), len(resp.Mine))
	}
	for i := range resp.Global {
		if resp.Global[i] != 0 || resp.Mine[i] != 0 {
			t.Errorf("deny 下序列应全零: global=%v mine=%v", resp.Global, resp.Mine)
			break
		}
	}
	if rec := newSStatsDo(t, h, &middleware.User{ID: 2, Role: middleware.RoleNormal},
		"/api/stats/trend?type_id=1"); rec.Code != http.StatusForbidden {
		t.Errorf("deny 下 type_id=1 = %d %s, want 403", rec.Code, rec.Body.String())
	}
}

// TestStatsByUserScoped 用户排行同样按 view 作用域收口：own 只列本人，deny 返回空数组。
func TestStatsByUserScoped(t *testing.T) {
	_, h := newSStatsWithView(t, permissions.ValueOwn)
	rec := newSStatsDo(t, h, &middleware.User{ID: 2, Role: middleware.RoleNormal}, "/api/stats/by-user")
	var items []newSStatsByUserItem
	getSStatsDecode(t, rec, http.StatusOK, &items)
	if len(items) != 1 || items[0].ID != 2 || items[0].Count != 2 {
		t.Errorf("own 作用域排行 = %+v, want 仅 bob:2", items)
	}

	_, h = newSStatsWithView(t, permissions.ValueDeny)
	rec = newSStatsDo(t, h, &middleware.User{ID: 2, Role: middleware.RoleNormal}, "/api/stats/by-user")
	items = nil
	getSStatsDecode(t, rec, http.StatusOK, &items)
	if items == nil || len(items) != 0 {
		t.Errorf("deny 作用域排行应为空数组, got %+v", items)
	}
}
