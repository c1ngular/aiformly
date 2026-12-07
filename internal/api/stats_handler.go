package api

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/c1ngular/aiformly/internal/middleware"
	"github.com/c1ngular/aiformly/internal/permissions"
	"github.com/c1ngular/aiformly/internal/policy"
)

// Stats 概览统计接口。
// 时间口径：entries.created_at 由 SQLite datetime('now') 写入，为 UTC 文本；
// 各类边界（今日/本周/本月）按服务器本地时区换算为 UTC 后比较；
// 趋势分桶用 datetime(created_at, '+08:00') 形式的本地时区修正后截取，
// 保证「今日」等口径与用户直觉一致。
type Stats struct {
	handle *sql.DB
	pm     *permissions.Manager
}

func NewStats(handle *sql.DB, pm *permissions.Manager) *Stats {
	return &Stats{handle: handle, pm: pm}
}

// pol 按当前 pm 构造判定器。Policy 只持两个指针，构造无实质开销；
// 不缓存成字段是为了避免 pm 被替换/重载后判定器仍持有旧引用。
func (h *Stats) pol() *policy.Policy { return policy.New(h.handle, h.pm) }

const layoutSec = "2006-01-02 15:04:05"

// tzModifier 服务器时区的 SQLite 修正串，如 "+08:00"。
func tzModifier() string {
	_, off := time.Now().Zone()
	sign := "+"
	if off < 0 {
		sign, off = "-", -off
	}
	return fmt.Sprintf("%s%02d:%02d", sign, off/3600, off%3600/60)
}

// boundaryUTC 本地时刻 → UTC 文本（与 created_at 存储口径一致）。
func boundaryUTC(t time.Time) string {
	return t.In(time.UTC).Format(layoutSec)
}

// localBoundaries 今日/本周/本月/上月的本地零点边界（周一为一周起点）。
func localBoundaries(now time.Time) (today, weekStart, monthStart, prevMonthStart time.Time) {
	y, m, d := now.Date()
	today = time.Date(y, m, d, 0, 0, 0, 0, now.Location())
	wd := int(now.Weekday())
	if wd == 0 {
		wd = 7
	}
	weekStart = today.AddDate(0, 0, -(wd - 1))
	monthStart = time.Date(y, m, 1, 0, 0, 0, 0, now.Location())
	prevMonthStart = monthStart.AddDate(0, -1, 0)
	return
}

func (h *Stats) count(where string, args ...any) (int, error) {
	var n int
	err := h.handle.QueryRow(`SELECT COUNT(*) FROM entries e WHERE `+where, args...).Scan(&n)
	return n, err
}

// scopeClause 当前用户可见记录的 SQL 条件与参数：
// view=all 的类型全量可见，view=own 的类型仅本人记录，deny 类型不入列。
//
// 概览统计原先对计数类接口（summary/trend）保留「团队全局视角」特例，
// 只限制 type_id。现在统一为一条规则——所有接口都按 view 作用域收口。
// 特例的代价是永久的认知负担：全项目其他入口都按作用域收口，只有这里不是，
// 下一个开发者必然再次踩坑；而「全局视角」本就由 view=all 正式表达。
func (h *Stats) scopeClause(u *middleware.User) (string, []any, error) {
	vis, err := h.pol().VisibleTypes(u.Role, u.ID)
	if err != nil {
		return "", nil, err
	}
	var clauses []string
	var args []any
	if len(vis.AllTypes) > 0 {
		ph, ids := inPlaceholders(vis.AllTypes)
		clauses = append(clauses, "e.registry_type_id IN ("+ph+")")
		args = append(args, ids...)
	}
	if len(vis.OwnTypes) > 0 {
		ph, ids := inPlaceholders(vis.OwnTypes)
		clauses = append(clauses, "(e.registry_type_id IN ("+ph+") AND e.created_by = ?)")
		args = append(args, ids...)
		args = append(args, u.ID)
	}
	if len(clauses) == 0 {
		return "1=0", nil, nil // 无可见类型：条件恒假
	}
	return "(" + strings.Join(clauses, " OR ") + ")", args, nil
}

// typeFilter 解析可选 type_id 查询参数（多类型概览按类型过滤）。
// 非法值静默忽略（回退全类型）。
//
// 指定类型时校验当前用户对该类型可见：deny / 不存在一律 403。
// 停用与归档类型的历史数据可读，故仍可统计（见 internal/policy 生命周期说明）。
func (h *Stats) typeFilter(w http.ResponseWriter, r *http.Request) (string, []any, bool) {
	v := r.URL.Query().Get("type_id")
	if v == "" {
		return "", nil, true
	}
	id, err := strconv.ParseInt(v, 10, 64)
	if err != nil || id < 1 {
		return "", nil, true
	}
	u := currentUser(r)
	visible, err := h.pol().CanViewType(u.Role, id)
	if err != nil {
		Error(w, http.StatusInternalServerError, "校验类型权限失败")
		return "", nil, false
	}
	if !visible {
		Error(w, http.StatusForbidden, "没有查看该类型信息数据的权限")
		return "", nil, false
	}
	return "AND e.registry_type_id = ?", []any{id}, true
}

// Summary GET /api/stats/summary —— 概览统计卡片。
// 返回 global（当前用户可见范围内的全部记录）与 mine（本人）两块；
// 用户排行等明细由独立的管理员接口提供。
func (h *Stats) Summary(w http.ResponseWriter, r *http.Request) {
	now := time.Now()
	today, weekStart, monthStart, prevMonthStart := localBoundaries(now)
	typeWhere, typeArgs, ok := h.typeFilter(w, r)
	if !ok {
		return
	}
	u := currentUser(r)
	scope, scopeArgs, err := h.scopeClause(u)
	if err != nil {
		Error(w, http.StatusInternalServerError, "校验类型权限失败")
		return
	}

	type card struct {
		Total int `json:"total"`
		Today int `json:"today"`
		Week  int `json:"week"`
		Month int `json:"month"`
	}
	load := func(mineFilter string, mineArgs ...any) (card, error) {
		var c card
		var err error
		if c.Total, err = h.count("1=1 "+mineFilter, mineArgs...); err != nil {
			return c, err
		}
		if c.Today, err = h.count("e.created_at >= ? "+mineFilter,
			append([]any{boundaryUTC(today)}, mineArgs...)...); err != nil {
			return c, err
		}
		if c.Week, err = h.count("e.created_at >= ? "+mineFilter,
			append([]any{boundaryUTC(weekStart)}, mineArgs...)...); err != nil {
			return c, err
		}
		if c.Month, err = h.count("e.created_at >= ? "+mineFilter,
			append([]any{boundaryUTC(monthStart)}, mineArgs...)...); err != nil {
			return c, err
		}
		return c, nil
	}

	var global, mine card
	if global, err = load("AND "+scope+" "+typeWhere,
		append(append([]any{}, scopeArgs...), typeArgs...)...); err != nil {
		Error(w, http.StatusInternalServerError, "统计填报总量失败")
		return
	}
	if mine, err = load("AND e.created_by = ? AND "+scope+" "+typeWhere,
		append(append([]any{u.ID}, scopeArgs...), typeArgs...)...); err != nil {
		Error(w, http.StatusInternalServerError, "统计个人填报失败")
		return
	}

	var prevMonth, activeUsers int
	if err := h.handle.QueryRow(
		`SELECT COUNT(*) FROM entries e WHERE e.created_at >= ? AND e.created_at < ? AND `+scope+" "+typeWhere,
		append(append([]any{boundaryUTC(prevMonthStart), boundaryUTC(monthStart)}, scopeArgs...), typeArgs...)...).Scan(&prevMonth); err != nil {
		Error(w, http.StatusInternalServerError, "统计上月填报失败")
		return
	}
	if err := h.handle.QueryRow(
		`SELECT COUNT(DISTINCT e.created_by) FROM entries e WHERE e.created_at >= ? AND `+scope+" "+typeWhere,
		append(append([]any{boundaryUTC(monthStart)}, scopeArgs...), typeArgs...)...).Scan(&activeUsers); err != nil {
		Error(w, http.StatusInternalServerError, "统计活跃人数失败")
		return
	}

	// 环比：本月 vs 上月，百分比 1 位小数；上月为 0 时返回 null（前端显示 —）
	var monthRatio *float64
	if prevMonth > 0 {
		v := float64(global.Month-prevMonth) / float64(prevMonth) * 100
		monthRatio = &v
	}

	JSON(w, http.StatusOK, map[string]any{
		"global": global, "mine": mine,
		"active_users": activeUsers, "month_ratio": monthRatio,
	})
}

// Trend GET /api/stats/trend?granularity=day|month&from=&to=
// 返回 global（当前用户可见范围）与 mine（本人）两条等长序列；
// 缺省 day=近30日、month=近12个月。
func (h *Stats) Trend(w http.ResponseWriter, r *http.Request) {
	granularity := r.URL.Query().Get("granularity")
	if granularity != "day" && granularity != "month" {
		granularity = "day"
	}
	typeWhere, typeArgs, ok := h.typeFilter(w, r)
	if !ok {
		return
	}
	u := currentUser(r)
	scope, scopeArgs, err := h.scopeClause(u)
	if err != nil {
		Error(w, http.StatusInternalServerError, "校验类型权限失败")
		return
	}
	subLen := 10 // day 桶截取 YYYY-MM-DD
	defRange := 30
	if granularity == "month" {
		subLen, defRange = 7, 12
	}

	// 时间范围：from/to 为本地日期（YYYY-MM-DD）；缺省用快捷范围
	now := time.Now()
	var from, to time.Time
	if f := r.URL.Query().Get("from"); f != "" {
		t, err := time.ParseInLocation("2006-01-02", f, now.Location())
		if err != nil {
			Error(w, http.StatusBadRequest, "无效的起始日期")
			return
		}
		from = t
	} else if granularity == "month" {
		y, m, _ := now.Date()
		from = time.Date(y, m, 1, 0, 0, 0, 0, now.Location()).AddDate(0, -(defRange - 1), 0)
	} else {
		from = now.AddDate(0, 0, -(defRange - 1))
	}
	if t := r.URL.Query().Get("to"); t != "" {
		parsed, err := time.ParseInLocation("2006-01-02", t, now.Location())
		if err != nil {
			Error(w, http.StatusBadRequest, "无效的截止日期")
			return
		}
		to = parsed
	} else {
		to = now
	}
	to = endOfDay(to)
	if from.After(to) {
		Error(w, http.StatusBadRequest, "起始日期不能晚于截止日期")
		return
	}
	// 桶起点与步进：month 粒度从月初起步、按月推进；day 粒度按日推进
	fromBucket := truncateDay(from)
	monthStep, dayStep := 0, 1
	if granularity == "month" {
		y, m, _ := fromBucket.Date()
		fromBucket = time.Date(y, m, 1, 0, 0, 0, 0, now.Location())
		monthStep, dayStep = 1, 0
	}
	toBucket := truncateDay(to)

	// 自定义范围上限：day ≤ 366 个桶、month ≤ 60 个桶
	days := int(toBucket.Sub(fromBucket).Hours()/24) + 1
	if granularity == "day" && days > 366 {
		Error(w, http.StatusBadRequest, "自定义范围不能超过一年")
		return
	}
	if granularity == "month" && monthsBetween(from, to) > 60 {
		Error(w, http.StatusBadRequest, "自定义范围不能超过五年")
		return
	}

	// 桶标签（本地时区）
	labels := []string{}
	for cur := fromBucket; !cur.After(toBucket); cur = cur.AddDate(0, monthStep, dayStep) {
		labels = append(labels, cur.Format("2006-01-02")[:subLen])
		if len(labels) > 800 { // 防御性上限
			break
		}
	}

	bucket := "substr(datetime(e.created_at, '" + tzModifier() + "'), 1, " + strconv.Itoa(subLen) + ")"
	fill := func(extraWhere string, extra ...any) ([]int, error) {
		rows, err := h.handle.Query(`
			SELECT `+bucket+` AS b, COUNT(*)
			FROM entries e
			WHERE e.created_at >= ? AND e.created_at <= ? `+extraWhere+`
			GROUP BY `+bucket,
			append([]any{boundaryUTC(from), boundaryUTC(to)}, extra...)...)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		m := map[string]int{}
		for rows.Next() {
			var b string
			var n int
			if err := rows.Scan(&b, &n); err != nil {
				return nil, err
			}
			m[b] = n
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
		// 按时间轴补零，输出与 labels 等长的序列
		out := make([]int, len(labels))
		for i, label := range labels {
			out[i] = m[label]
		}
		return out, nil
	}

	global, err := fill("AND "+scope+" "+typeWhere,
		append(append([]any{}, scopeArgs...), typeArgs...)...)
	if err != nil {
		Error(w, http.StatusInternalServerError, "统计填报趋势失败")
		return
	}
	mine, err := fill("AND e.created_by = ? AND "+scope+" "+typeWhere,
		append(append([]any{u.ID}, scopeArgs...), typeArgs...)...)
	if err != nil {
		Error(w, http.StatusInternalServerError, "统计个人趋势失败")
		return
	}

	JSON(w, http.StatusOK, map[string]any{
		"granularity": granularity,
		"labels":      labels,
		"global":      global,
		"mine":        mine,
	})
}

// ByUser GET /api/stats/by-user?from=&to=&type_id= —— 用户提交量排行（仅管理员）。
func (h *Stats) ByUser(w http.ResponseWriter, r *http.Request) {
	where := "WHERE 1=1"
	args := []any{}
	if b := rangeClause(r); b != "" {
		where += " AND " + b
		args = rangeArgs(r)
	}
	tw, ta, ok := h.typeFilter(w, r)
	if !ok {
		return
	}
	if tw != "" {
		where += " " + tw
		args = append(args, ta...)
	}
	// 与其他统计接口同口径按 view 作用域收口：仅 users.view 不足以看到
	// view=deny 类型的逐人条数。
	scope, scopeArgs, err := h.scopeClause(currentUser(r))
	if err != nil {
		Error(w, http.StatusInternalServerError, "校验类型权限失败")
		return
	}
	where += " AND " + scope
	args = append(args, scopeArgs...)
	rows, err := h.handle.Query(`
		SELECT u.id, u.display_name, u.username, COUNT(*) AS cnt
		FROM entries e JOIN users u ON u.id = e.created_by
		`+where+`
		GROUP BY u.id ORDER BY cnt DESC LIMIT 10`, args...)
	if err != nil {
		Error(w, http.StatusInternalServerError, "统计用户排行失败")
		return
	}
	defer rows.Close()
	type rankRow struct {
		ID          int64  `json:"id"`
		DisplayName string `json:"display_name"`
		Username    string `json:"username"`
		Count       int    `json:"count"`
	}
	items := []rankRow{}
	for rows.Next() {
		var it rankRow
		if err := rows.Scan(&it.ID, &it.DisplayName, &it.Username, &it.Count); err != nil {
			Error(w, http.StatusInternalServerError, "读取用户排行失败")
			return
		}
		items = append(items, it)
	}
	if err := rows.Err(); err != nil {
		Error(w, http.StatusInternalServerError, "读取用户排行失败")
		return
	}
	JSON(w, http.StatusOK, items)
}

// Distribution GET /api/stats/distribution?field_id=&from=&to=
// 选项字段值分布（select/multiselect），按选项 label 聚合，返回 Top 10。
//
// 权限：值分布可反推敏感取值（某选项被谁选了多少次），因此按字段所属类型的
// view 作用域收口——deny/停用 403，own 追加 created_by。不做校验时任意登录
// 用户可拿到 view=deny 类型字段的全量分布。
func (h *Stats) Distribution(w http.ResponseWriter, r *http.Request) {
	fieldID, err := strconv.ParseInt(r.URL.Query().Get("field_id"), 10, 64)
	if err != nil || fieldID < 1 {
		Error(w, http.StatusBadRequest, "无效的字段 ID")
		return
	}
	var fieldType string
	var optionSetID sql.NullInt64
	var fieldTypeID int64
	err = h.handle.QueryRow(
		`SELECT field_type, option_set_id, registry_type_id FROM fields WHERE id = ? AND enabled = 1`,
		fieldID).Scan(&fieldType, &optionSetID, &fieldTypeID)
	if err == sql.ErrNoRows {
		Error(w, http.StatusNotFound, "字段不存在或未启用")
		return
	} else if err != nil {
		Error(w, http.StatusInternalServerError, "读取字段定义失败")
		return
	}
	if fieldType != "select" && fieldType != "multiselect" {
		Error(w, http.StatusBadRequest, "仅选项类字段支持分布统计")
		return
	}

	u := currentUser(r)
	scope, err := h.pol().EntryScopeForType(u.Role, fieldTypeID, "view")
	if err != nil {
		Error(w, http.StatusInternalServerError, "校验类型权限失败")
		return
	}
	if scope == permissions.ValueDeny {
		Error(w, http.StatusForbidden, "没有查看该类型信息数据的权限")
		return
	}

	where := "v.field_id = ?"
	args := []any{fieldID}
	if b := rangeClause(r); b != "" {
		where += " AND e.created_at >= ? AND e.created_at <= ?"
		args = append(args, rangeArgs(r)...)
	}
	if scope == permissions.ValueOwn {
		where += " AND e.created_by = ?"
		args = append(args, u.ID)
	}
	tw, ta, ok := h.typeFilter(w, r)
	if !ok {
		return
	}
	if tw != "" {
		// 别名 e 指向 entries（JOIN），与 range 条件同源
		where += " " + tw
		args = append(args, ta...)
	}
	rows, err := h.handle.Query(`
		SELECT v.value FROM entry_values v
		JOIN entries e ON e.id = v.entry_id
		WHERE `+where, args...)
	if err != nil {
		Error(w, http.StatusInternalServerError, "统计字段分布失败")
		return
	}
	defer rows.Close()
	counts := map[string]int{}
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			Error(w, http.StatusInternalServerError, "读取字段分布失败")
			return
		}
		for _, token := range strings.Split(v, ",") {
			token = strings.TrimSpace(token)
			if token != "" {
				counts[token]++
			}
		}
	}
	if err := rows.Err(); err != nil {
		Error(w, http.StatusInternalServerError, "读取字段分布失败")
		return
	}

	// value → label 映射（含停用项，历史数据仍可展示）
	labels := map[string]string{}
	if optionSetID.Valid {
		lrows, err := h.handle.Query(
			`SELECT value, label FROM options WHERE option_set_id = ?`, optionSetID.Int64)
		if err == nil {
			for lrows.Next() {
				var val, lab string
				if err := lrows.Scan(&val, &lab); err == nil {
					labels[val] = lab
				}
			}
			lrows.Close()
		}
	}

	type distItem struct {
		Value string `json:"value"`
		Label string `json:"label"`
		Count int    `json:"count"`
	}
	items := []distItem{}
	for val, cnt := range counts {
		lab := val
		if labels[val] != "" {
			lab = labels[val]
		}
		items = append(items, distItem{Value: val, Label: lab, Count: cnt})
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Count > items[j].Count })
	if len(items) > 10 {
		items = items[:10]
	}
	JSON(w, http.StatusOK, items)
}

// Recent GET /api/stats/recent?limit=10&type_id= —— 最近填报动态。
// summary 取该类型排序最前的文本类字段值（截断 40 字）。
//
// 权限：摘要即记录内容，必须逐类型按 view 作用域收口——deny/停用类型剔除，
// own 类型仅本人。此前只判模块级矩阵（EntryScope(role, nil, "view")），
// 类型级 view=deny 的记录摘要仍会下发。
func (h *Stats) Recent(w http.ResponseWriter, r *http.Request) {
	limit := queryInt(r, "limit", 10)
	if limit < 1 || limit > 50 {
		limit = 10
	}
	type recentRow struct {
		ID            int64  `json:"id"`
		CreatedAt     string `json:"created_at"`
		CreatedBy     int64  `json:"-"`
		CreatedByName string `json:"created_by_name"`
		TypeID        int64  `json:"type_id"`
		TypeName      string `json:"type_name"`
		Summary       string `json:"summary"`
	}
	u := currentUser(r)
	vis, err := h.pol().VisibleTypes(u.Role, u.ID)
	if err != nil {
		Error(w, http.StatusInternalServerError, "校验类型权限失败")
		return
	}
	tw, ta, ok := h.typeFilter(w, r)
	if !ok {
		return
	}

	// 可见性条件：all 类型全量；own 类型限本人；deny/停用不入列。
	clauses := []string{}
	args := []any{}
	if len(vis.AllTypes) > 0 {
		ph, ids := inPlaceholders(vis.AllTypes)
		clauses = append(clauses, "e.registry_type_id IN ("+ph+")")
		args = append(args, ids...)
	}
	if len(vis.OwnTypes) > 0 {
		ph, ids := inPlaceholders(vis.OwnTypes)
		clauses = append(clauses, "(e.registry_type_id IN ("+ph+") AND e.created_by = ?)")
		args = append(args, ids...)
		args = append(args, u.ID)
	}
	if len(clauses) == 0 {
		JSON(w, http.StatusOK, []recentRow{})
		return
	}
	// 不加 rt.enabled = 1：停用与归档类型的历史数据仍属「最近填报」，
	// 与 Summary/Trend/搜索/我的填报同口径（否则记录在计数里出现、在动态里消失）。
	where := "(" + strings.Join(clauses, " OR ") + ")"
	if tw != "" {
		where += " " + tw
		args = append(args, ta...)
	}
	rows, err := h.handle.Query(`
		SELECT e.id, e.created_at, e.created_by, cu.display_name, rt.id, rt.name
		FROM entries e
		JOIN users cu ON cu.id = e.created_by
		JOIN registry_types rt ON rt.id = e.registry_type_id
		WHERE `+where+`
		ORDER BY e.created_at DESC, e.id DESC LIMIT ?`,
		append(args, limit)...)
	if err != nil {
		Error(w, http.StatusInternalServerError, "查询最近填报失败")
		return
	}
	defer rows.Close()

	items := []recentRow{}
	ids := []int64{}
	for rows.Next() {
		var it recentRow
		if err := rows.Scan(&it.ID, &it.CreatedAt, &it.CreatedBy, &it.CreatedByName,
			&it.TypeID, &it.TypeName); err != nil {
			Error(w, http.StatusInternalServerError, "读取最近填报失败")
			return
		}
		items = append(items, it)
		ids = append(ids, it.ID)
	}
	if err := rows.Err(); err != nil {
		Error(w, http.StatusInternalServerError, "读取最近填报失败")
		return
	}

	valueMaps, err := h.loadEntryValues(ids)
	if err != nil {
		Error(w, http.StatusInternalServerError, "读取字段值失败")
		return
	}
	// 各类型的文本类字段（按 sort_order 取第一个值作摘要）
	summaryField := map[int64]string{}
	for _, it := range items {
		tid := it.TypeID
		if _, ok := summaryField[tid]; ok {
			continue
		}
		frows, err := h.handle.Query(`
			SELECT id FROM fields
			WHERE registry_type_id = ? AND enabled = 1
			  AND field_type IN ('text', 'textarea', 'url', 'email')
			ORDER BY sort_order, id LIMIT 1`, tid)
		if err != nil {
			continue
		}
		var fid int64
		if frows.Next() {
			_ = frows.Scan(&fid)
			summaryField[tid] = strconvFormatInt(fid)
		}
		frows.Close()
	}
	for i := range items {
		var vals map[string]string
		if raw := valueMaps[items[i].ID]; raw != nil {
			_ = json.Unmarshal(raw, &vals)
		}
		if key, ok := summaryField[items[i].TypeID]; ok {
			items[i].Summary = truncateRunes(vals[key], 40)
		}
	}
	JSON(w, http.StatusOK, items)
}

// ---------- 内部辅助 ----------

// inPlaceholders 生成 "?,?,?" 占位符与对应参数。
func inPlaceholders(ids []int64) (string, []any) {
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	return strings.TrimSuffix(strings.Repeat("?,", len(ids)), ","), args
}

// rangeClause 解析 from/to 本地日期并生成 UTC 比较条件（空范围返回空串）。
func rangeClause(r *http.Request) string {
	if r.URL.Query().Get("from") == "" && r.URL.Query().Get("to") == "" {
		return ""
	}
	return "e.created_at >= ? AND e.created_at <= ?"
}

// rangeArgs from/to 本地日期 → UTC 边界参数；非法值回退为近一年/当前时刻。
func rangeArgs(r *http.Request) []any {
	now := time.Now()
	from, to := r.URL.Query().Get("from"), r.URL.Query().Get("to")
	var f, t time.Time
	var err error
	if f, err = time.ParseInLocation("2006-01-02", from, now.Location()); err != nil {
		f = now.AddDate(-1, 0, 0)
	}
	if t, err = time.ParseInLocation("2006-01-02", to, now.Location()); err != nil {
		t = now
	}
	return []any{boundaryUTC(f), boundaryUTC(endOfDay(t))}
}

func endOfDay(t time.Time) time.Time {
	y, m, d := t.Date()
	return time.Date(y, m, d, 23, 59, 59, int(time.Second-1), t.Location())
}

func truncateDay(t time.Time) time.Time {
	y, m, d := t.Date()
	return time.Date(y, m, d, 0, 0, 0, 0, t.Location())
}

func monthsBetween(from, to time.Time) int {
	y1, m1, _ := from.Date()
	y2, m2, _ := to.Date()
	return (y2-y1)*12 + int(m2) - int(m1) + 1
}

// truncateRunes 按 rune 截断并追加省略号。
func truncateRunes(s string, n int) string {
	s = strings.TrimSpace(s)
	rs := []rune(s)
	if len(rs) <= n {
		return s
	}
	return string(rs[:n]) + "…"
}

// loadEntryValues 批量取字段值，聚合为 entryID → {"字段ID": 值} 的 JSON。
func (h *Stats) loadEntryValues(ids []int64) (map[int64]json.RawMessage, error) {
	out := make(map[int64]json.RawMessage, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	ph := strings.Repeat("?,", len(ids))
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	rows, err := h.handle.Query(
		`SELECT entry_id, field_id, value FROM entry_values
		 WHERE entry_id IN (`+ph[:len(ph)-1]+`)`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	raw := map[int64]map[string]string{}
	for _, id := range ids {
		raw[id] = map[string]string{}
	}
	for rows.Next() {
		var entryID, fieldID int64
		var value string
		if err := rows.Scan(&entryID, &fieldID, &value); err != nil {
			return nil, err
		}
		raw[entryID][strconvFormatInt(fieldID)] = value
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for id, m := range raw {
		b, err := json.Marshal(m)
		if err != nil {
			return nil, err
		}
		out[id] = b
	}
	return out, nil
}
