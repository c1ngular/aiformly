package api

import (
	"database/sql"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/c1ngular/aiformly/internal/db"
	"github.com/c1ngular/aiformly/migrations"

	_ "modernc.org/sqlite"
)

// TestLikeEscape LIKE 通配符转义：%、_、\。
func TestLikeEscape(t *testing.T) {
	if got := likeEscape("plain"); got != "plain" {
		t.Errorf("普通字符不应转义: %q", got)
	}
	if got := likeEscape("100%"); got != `100\%` {
		t.Errorf("%% 应转义: %q", got)
	}
	if got := likeEscape("a_b"); got != `a\_b` {
		t.Errorf("_ 应转义: %q", got)
	}
	if got := likeEscape(`a\b`); got != `a\\b` {
		t.Errorf("反斜杠应转义: %q", got)
	}
	if got := likeEscape(`%\_`); got != `\%\\\_` {
		t.Errorf("组合转义异常（反斜杠须最先转义）: %q", got)
	}
}

// TestValueUnchanged 值变更检测：文本精确比较；多选按 token 集合（忽略顺序与空段）。
func TestValueUnchanged(t *testing.T) {
	if !valueUnchanged("text", "abc", "abc") {
		t.Error("相同文本应视为未变更")
	}
	if valueUnchanged("text", "abc", "abd") {
		t.Error("不同文本应视为变更")
	}
	// 多选：顺序无关
	if !valueUnchanged("multiselect", "a,b,c", "c,a,b") {
		t.Error("多选 token 集合相同应视为未变更")
	}
	// 多选：空白差异忽略
	if !valueUnchanged("multiselect", "a, b ,c", "a,b,c") {
		t.Error("多选空白差异应忽略")
	}
	// 多选：集合不同
	if valueUnchanged("multiselect", "a,b", "a,c") {
		t.Error("多选集合不同应视为变更")
	}
	if valueUnchanged("multiselect", "a,b", "a,b,c") {
		t.Error("多选元素增减应视为变更")
	}
	// 非 multiselect 不走集合比较
	if valueUnchanged("select", "a,b", "b,a") {
		t.Error("单选应精确比较，不拆 token")
	}
}

// TestFieldSortExpr 排序表达式按字段类型映射：数值型 CAST，单选按选项序，其余文本序。
func TestFieldSortExpr(t *testing.T) {
	cases := map[string]string{
		"number": "CAST(sv.value AS REAL)",
		"rate":   "CAST(sv.value AS REAL)",
		"select": "COALESCE(o.sort_order, 1000000)",
		"text":   "sv.value COLLATE NOCASE",
		"date":   "sv.value COLLATE NOCASE",
		"switch": "sv.value COLLATE NOCASE",
	}
	for ftype, want := range cases {
		if got := fieldSortExpr(Field{FieldType: ftype}); got != want {
			t.Errorf("fieldSortExpr(%s) = %q, want %q", ftype, got, want)
		}
	}
}

// newEntrySortDB 建内存库并全量迁移，预置选项集/字段/记录：
// 字段 f1=评分(number, sortable) f2=姓名(text, sortable) f3=部门(select, sortable,
// 选项序 研发rd0 < 产品pd1 < 设计ds2 < 市场mk3) f4=标签(multiselect, 不可排序)；
// 记录 e1..e4 按创建时间递增，e2 缺评分值（NULL 用例），创建人交叉（测创建人排序）。
func newEntrySortDB(t *testing.T) *sql.DB {
	t.Helper()
	handle, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("打开内存库: %v", err)
	}
	t.Cleanup(func() { handle.Close() })
	if err := db.Migrate(handle, migrations.FS); err != nil {
		t.Fatalf("全量迁移: %v", err)
	}
	seed := []string{
		`INSERT INTO users (username, password_hash, display_name) VALUES ('alice', 'x', '阿花')`,
		`INSERT INTO users (username, password_hash, display_name) VALUES ('bob', 'x', '阿伟')`,
		`INSERT INTO registry_types (code, name) VALUES ('demo', '示例类型')`,
		`INSERT INTO option_sets (id, code, name) VALUES (1, 'dept', '部门')`,
		`INSERT INTO options (option_set_id, label, value, sort_order) VALUES
			(1, '研发部', 'rd', 0), (1, '产品部', 'pd', 1), (1, '设计部', 'ds', 2), (1, '市场部', 'mk', 3)`,
		`INSERT INTO fields (id, registry_type_id, key, name, field_type, option_set_id, config) VALUES
			(1, 1, 'score', '评分', 'number', NULL, '{"sortable":1}'),
			(2, 1, 'name', '姓名', 'text', NULL, '{"sortable":1}'),
			(3, 1, 'dept', '部门', 'select', 1, '{"sortable":1}'),
			(4, 1, 'tags', '标签', 'multiselect', 1, '{"sortable":0}')`,
		`INSERT INTO entries (id, registry_type_id, created_by, updated_by, created_at, updated_at) VALUES
			(1, 1, 1, 1, '2026-11-25 10:00:00', '2026-11-25 10:00:00'),
			(2, 1, 2, 2, '2026-11-26 10:00:00', '2026-11-26 10:00:00'),
			(3, 1, 1, 1, '2026-11-27 10:00:00', '2026-11-27 10:00:00'),
			(4, 1, 2, 2, '2026-11-28 10:00:00', '2026-11-28 10:00:00')`,
		`INSERT INTO entry_values (entry_id, field_id, value) VALUES
			(1, 1, '4.5'), (1, 2, '陈晓'), (1, 3, 'pd'),
			(2, 2, '李成蹊'), (2, 3, 'rd'),
			(3, 1, '3'), (3, 2, '王一诺'), (3, 3, 'ds'),
			(4, 1, '5'), (4, 2, '赵牧'), (4, 3, 'mk')`,
	}
	for _, s := range seed {
		if _, err := handle.Exec(s); err != nil {
			t.Fatalf("预置数据: %v: %s", err, s)
		}
	}
	return handle
}

// sortedIDs 以 List 同形（表源 + users JOIN + sortJoin + WHERE + sortOrder）执行查询取 ID 序。
func sortedIDs(t *testing.T, h *Entries, query string) []int64 {
	t.Helper()
	req := httptest.NewRequest("GET", "/api/registry-types/1/entries", nil)
	req.URL.RawQuery = query // 直接赋 RawQuery，注入风格用例（含空格）不经过请求行解析
	sortJoin, sortOrder, sortArgs, err := h.entrySortClause(req, 1)
	if err != nil {
		t.Fatalf("entrySortClause: %v", err)
	}
	rows, err := h.handle.Query(`SELECT e.id FROM entries e
		JOIN users cu ON cu.id = e.created_by
		JOIN users uu ON uu.id = e.updated_by `+sortJoin+`
		WHERE e.registry_type_id = 1 `+sortOrder, sortArgs...)
	if err != nil {
		t.Fatalf("查询: %v", err)
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return ids
}

func wantIDs(t *testing.T, got, want []int64, query string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Errorf("sort=%q 得到 %v, want %v", query, got, want)
	}
}

// TestEntrySortOrdering 排序行为矩阵：数值序、选项序、文本序、系统列、
// NULL 恒末位、非法/未授权键回退默认、分页切片稳定。
func TestEntrySortOrdering(t *testing.T) {
	handle := newEntrySortDB(t)
	h := &Entries{handle: handle}

	// 缺省：默认排序（创建时间倒序）
	wantIDs(t, sortedIDs(t, h, ""), []int64{4, 3, 2, 1}, "(默认)")
	// 评分数值序：3 < 4.5 < 5，缺失值 e2 恒末位（两种方向一致）
	wantIDs(t, sortedIDs(t, h, "sort=f_1"), []int64{3, 1, 4, 2}, "f_1")
	wantIDs(t, sortedIDs(t, h, "sort=f_1&order=desc"), []int64{4, 1, 3, 2}, "f_1&order=desc")
	// 单选按选项集定义顺序（非 value 字典序）
	wantIDs(t, sortedIDs(t, h, "sort=f_3"), []int64{2, 1, 3, 4}, "f_3")
	wantIDs(t, sortedIDs(t, h, "sort=f_3&order=desc"), []int64{4, 3, 1, 2}, "f_3&order=desc")
	// 文本 NOCASE：中文按 UTF-8 字节序 李 < 王 < 赵 < 陈
	wantIDs(t, sortedIDs(t, h, "sort=f_2"), []int64{2, 3, 4, 1}, "f_2")
	// 系统列
	wantIDs(t, sortedIDs(t, h, "sort=id&order=desc"), []int64{4, 3, 2, 1}, "id&order=desc")
	// 创建人显示名字节序：阿伟(伟 U+4F1F) < 阿花(花 U+82B1)；同人并列按 e.id DESC 兜底
	wantIDs(t, sortedIDs(t, h, "sort=created_by"), []int64{4, 2, 3, 1}, "created_by")
	// 回退默认：不可排序字段 / 不存在的字段 / 非 f_ 前缀注入串
	for _, q := range []string{"sort=f_4", "sort=f_99", "sort=id--", "sort=1;DROP TABLE x", "sort=created_by--"} {
		wantIDs(t, sortedIDs(t, h, q), []int64{4, 3, 2, 1}, q)
	}
	// 分页切片稳定：评分升序第 2~3 条
	req := httptest.NewRequest("GET", "/api/registry-types/1/entries?sort=f_1", nil)
	sortJoin, sortOrder, sortArgs, err := h.entrySortClause(req, 1)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := handle.Query(`SELECT e.id FROM entries e
		JOIN users cu ON cu.id = e.created_by
		JOIN users uu ON uu.id = e.updated_by `+sortJoin+`
		WHERE e.registry_type_id = 1 `+sortOrder+` LIMIT 2 OFFSET 1`, sortArgs...)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var page2 []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		page2 = append(page2, id)
	}
	wantIDs(t, page2, []int64{1, 4}, "f_1 分页")
}

// TestEntrySortClauseWhitelist 子句构造：JOIN 参数次序（JOIN 占位符先于 WHERE）与回退形态。
func TestEntrySortClauseWhitelist(t *testing.T) {
	handle := newEntrySortDB(t)
	h := &Entries{handle: handle}
	req := httptest.NewRequest("GET", "/api/registry-types/1/entries?sort=f_3&order=DESC", nil)
	join, order, args, err := h.entrySortClause(req, 1)
	if err != nil {
		t.Fatal(err)
	}
	if join != "LEFT JOIN entry_values sv ON sv.entry_id = e.id AND sv.field_id = ? LEFT JOIN options o ON o.option_set_id = ? AND o.value = sv.value" {
		t.Errorf("单选排序 JOIN: %s", join)
	}
	if !slices.Equal(args, []any{int64(3), int64(1)}) {
		t.Errorf("JOIN 参数 = %v, want [3 1]（字段 ID 先于选项集 ID）", args)
	}
	if order != "ORDER BY (sv.value IS NULL), COALESCE(o.sort_order, 1000000) DESC, e.id DESC" {
		t.Errorf("单选排序 ORDER BY: %s", order)
	}
	// order 大小写不敏感、缺省为升序
	req = httptest.NewRequest("GET", "/api/registry-types/1/entries?sort=id", nil)
	_, order, _, err = h.entrySortClause(req, 1)
	if err != nil {
		t.Fatal(err)
	}
	if order != "ORDER BY e.id ASC, e.id DESC" {
		t.Errorf("缺省方向应为升序: %s", order)
	}
}

// TestExportIDsByFilterSorted 导出 idsByFilter 与列表同口径排序：含 users JOIN
// （sort=created_by 引用 cu.display_name）与字段 JOIN 参数次序，防止列缺失回归。
func TestExportIDsByFilterSorted(t *testing.T) {
	handle := newEntrySortDB(t)
	e := &Entries{handle: handle}
	x := NewExport(e)

	cases := []string{"sort=created_by", "sort=f_1&order=desc", "sort=f_3"}
	for _, q := range cases {
		req := httptest.NewRequest("POST", "/api/registry-types/1/entries/export", nil)
		req.URL.RawQuery = q
		ids, err := x.idsByFilter(req, 1, false, 0)
		if err != nil {
			t.Fatalf("idsByFilter(%q): %v", q, err)
		}
		if len(ids) != 4 {
			t.Fatalf("idsByFilter(%q) 应返回全部 4 条, got %v", q, ids)
		}
	}
}
