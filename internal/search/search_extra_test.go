package search

import (
	"database/sql"
	"testing"

	_ "modernc.org/sqlite"
)

// insertEntryOfType 在指定类型下直接构造记录 + 值，随后 IndexEntry 同步
// （createEntryAs 固定类型 1，本函数供多类型场景使用）。
func insertEntryOfType(t *testing.T, handle *sql.DB, typeID int64, creatorID int64, values map[int64]string) int64 {
	t.Helper()
	res, err := handle.Exec(
		`INSERT INTO entries (registry_type_id, created_by, updated_by) VALUES (?, ?, ?)`,
		typeID, creatorID, creatorID)
	if err != nil {
		t.Fatal(err)
	}
	id, _ := res.LastInsertId()
	for fid, v := range values {
		if _, err := handle.Exec(
			`INSERT INTO entry_values (entry_id, field_id, value) VALUES (?, ?, ?)`, id, fid, v); err != nil {
			t.Fatal(err)
		}
	}
	tx, err := handle.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if err := IndexEntry(tx, id); err != nil {
		tx.Rollback()
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	return id
}

func ftsRowCount(t *testing.T, handle *sql.DB) int {
	t.Helper()
	var n int
	if err := handle.QueryRow(`SELECT COUNT(*) FROM entries_fts`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func hitTotal(t *testing.T, handle *sql.DB, q string) int {
	t.Helper()
	_, total, err := Query(handle, q, allScope())
	if err != nil {
		t.Fatalf("查询 %q: %v", q, err)
	}
	return total
}

// hitTotalTypes 限定可见类型集合的命中总数（多类型场景用）。
func hitTotalTypes(t *testing.T, handle *sql.DB, q string, typeIDs ...int64) int {
	t.Helper()
	_, total, err := Query(handle, q, Scope{AllTypes: typeIDs, Limit: 20})
	if err != nil {
		t.Fatalf("查询 %q: %v", q, err)
	}
	return total
}

// TestRemoveEntries 批量删除索引行：删指定的、留其余的；空集合为无操作。
func TestRemoveEntries(t *testing.T) {
	handle := newTestDB(t)
	f := seed(t, handle)
	id1 := createEntry(t, handle, map[int64]string{f.textField: "值班安排表"})
	id2 := createEntry(t, handle, map[int64]string{f.textField: "会议纪要"})
	id3 := createEntry(t, handle, map[int64]string{f.textField: "项目周报"})
	if ftsRowCount(t, handle) != 3 {
		t.Fatalf("前置条件：应有 3 行索引, got %d", ftsRowCount(t, handle))
	}

	// 批量删除 id1/id2
	if err := RemoveEntries(handle, []int64{id1, id2}); err != nil {
		t.Fatalf("RemoveEntries: %v", err)
	}
	if ftsRowCount(t, handle) != 1 {
		t.Fatalf("批量删除后应剩 1 行索引, got %d", ftsRowCount(t, handle))
	}
	if total := hitTotal(t, handle, "值班"); total != 0 {
		t.Errorf("被批删的记录不应命中: total=%d", total)
	}
	if total := hitTotal(t, handle, "周报"); total != 1 {
		t.Errorf("未删除的记录应仍命中: total=%d", total)
	}

	// 空集合：无操作且不报错
	if err := RemoveEntries(handle, nil); err != nil {
		t.Errorf("空集合 RemoveEntries 不应报错: %v", err)
	}
	if err := RemoveEntries(handle, []int64{}); err != nil {
		t.Errorf("空切片 RemoveEntries 不应报错: %v", err)
	}
	if ftsRowCount(t, handle) != 1 {
		t.Errorf("空集合不应删除任何索引行, got %d", ftsRowCount(t, handle))
	}

	// 批量清空
	if err := RemoveEntries(handle, []int64{id3}); err != nil {
		t.Fatalf("RemoveEntries: %v", err)
	}
	if ftsRowCount(t, handle) != 0 {
		t.Fatalf("应清空索引, got %d", ftsRowCount(t, handle))
	}
}

// TestRebuildTypesForOptionSet 选项标签变更后重建引用该选项集的全部类型：
// 类型 A 与 B 的 select 字段均挂选项集 1，改标签重建后新旧标签可检索性翻转；
// 无字段引用的选项集为无操作。
func TestRebuildTypesForOptionSet(t *testing.T) {
	handle := newTestDB(t)
	f := seed(t, handle)

	// 类型 2：同挂选项集 1 的 select 字段
	if _, err := handle.Exec(`INSERT INTO registry_types (code, name) VALUES ('demo2', '类型二')`); err != nil {
		t.Fatal(err)
	}
	var type2Field int64
	if err := handle.QueryRow(`
		INSERT INTO fields (registry_type_id, key, name, field_type, option_set_id, config)
		VALUES (2, 'status', '状态', 'select', 1, '{}')
		RETURNING id`).Scan(&type2Field); err != nil {
		t.Fatal(err)
	}

	createEntry(t, handle, map[int64]string{f.textField: "类型一的记录", f.selectField: "draft"})
	insertEntryOfType(t, handle, 2, 1, map[int64]string{type2Field: "draft"})

	if total := hitTotalTypes(t, handle, "草稿", 1, 2); total != 2 {
		t.Fatalf("前置条件：两个类型均应命中旧标签, total=%d", total)
	}

	// 修改选项标签后按选项集重建
	if _, err := handle.Exec(`UPDATE options SET label = '初始稿' WHERE option_set_id = 1 AND value = 'draft'`); err != nil {
		t.Fatal(err)
	}
	if err := RebuildTypesForOptionSet(handle, 1); err != nil {
		t.Fatalf("RebuildTypesForOptionSet: %v", err)
	}
	if total := hitTotalTypes(t, handle, "草稿", 1, 2); total != 0 {
		t.Errorf("重建后旧标签不应命中: total=%d", total)
	}
	if total := hitTotalTypes(t, handle, "初始稿", 1, 2); total != 2 {
		t.Errorf("重建后新标签应命中两个类型的记录: total=%d", total)
	}

	// 无字段引用的选项集：无操作、不报错
	if err := RebuildTypesForOptionSet(handle, 999); err != nil {
		t.Errorf("无引用选项集不应报错: %v", err)
	}
}

// TestIndexEntryIdempotentAndMissing IndexEntry 幂等重索引（始终一条索引行）；
// 记录不存在时清理索引行且不报错；RemoveEntry 对不存在的 id 为无操作。
func TestIndexEntryIdempotentAndMissing(t *testing.T) {
	handle := newTestDB(t)
	f := seed(t, handle)
	id := createEntry(t, handle, map[int64]string{f.textField: "值班安排表"})
	if ftsRowCount(t, handle) != 1 {
		t.Fatalf("前置条件：应 1 行索引, got %d", ftsRowCount(t, handle))
	}

	// 重复重索引：仍一条索引行（先 DELETE 后 INSERT），不报错
	for i := 0; i < 3; i++ {
		if err := IndexEntry(handle, id); err != nil {
			t.Fatalf("第 %d 次 IndexEntry: %v", i+1, err)
		}
	}
	if ftsRowCount(t, handle) != 1 {
		t.Fatalf("幂等重索引后应仍 1 行, got %d", ftsRowCount(t, handle))
	}
	if total := hitTotal(t, handle, "值班"); total != 1 {
		t.Errorf("重索引后应仍可命中: total=%d", total)
	}

	// 不存在的记录：IndexEntry 走删除路径，无索引行残留
	if err := IndexEntry(handle, 9999); err != nil {
		t.Fatalf("IndexEntry(9999) 不应报错: %v", err)
	}
	if ftsRowCount(t, handle) != 1 {
		t.Errorf("不存在的记录不应产生索引行, got %d", ftsRowCount(t, handle))
	}

	// RemoveEntry 删除不存在的 id：无操作
	if err := RemoveEntry(handle, 9999); err != nil {
		t.Fatalf("RemoveEntry(9999) 不应报错: %v", err)
	}
	if ftsRowCount(t, handle) != 1 {
		t.Errorf("RemoveEntry(9999) 不应删除既有索引行, got %d", ftsRowCount(t, handle))
	}
}

// TestBackfillEmptyIndexSkip 空库（无记录、无索引行）行数一致直接跳过，
// 返回 0 且不报错。
func TestBackfillEmptyIndexSkip(t *testing.T) {
	handle := newTestDB(t)
	seed(t, handle) // 只建定义，不建记录
	n, err := BackfillIfNeeded(handle)
	if err != nil {
		t.Fatalf("BackfillIfNeeded: %v", err)
	}
	if n != 0 {
		t.Fatalf("空库应跳过回填, got %d", n)
	}
}

// TestSearchErrorPaths 底层读写失败的错误路径（以关闭句柄触发）：
// IndexEntry / RemoveEntry / RemoveEntries / BackfillIfNeeded 统一报错而非 panic。
func TestSearchErrorPaths(t *testing.T) {
	handle, err := openMigratedDB(t)
	if err != nil {
		t.Fatal(err)
	}
	handle.Close()

	if err := IndexEntry(handle, 1); err == nil {
		t.Error("IndexEntry 句柄已关闭时应返回错误")
	}
	if err := RemoveEntry(handle, 1); err == nil {
		t.Error("RemoveEntry 句柄已关闭时应返回错误")
	}
	if err := RemoveEntries(handle, []int64{1}); err == nil {
		t.Error("RemoveEntries 句柄已关闭时应返回错误")
	}
	if _, err := BackfillIfNeeded(handle); err == nil {
		t.Error("BackfillIfNeeded 句柄已关闭时应返回错误")
	}
}

// openMigratedDB 建内存库并全量迁移（错误路径测试用，由测试自行关闭句柄）。
func openMigratedDB(t *testing.T) (*sql.DB, error) {
	t.Helper()
	handle, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		return nil, err
	}
	t.Cleanup(func() { handle.Close() })
	handle.SetMaxOpenConns(1)
	if _, err := handle.Exec(`PRAGMA foreign_keys = ON`); err != nil {
		return nil, err
	}
	if err := migrateAll(handle); err != nil {
		return nil, err
	}
	return handle, nil
}

// TestRenderValue 单字段值 → 可检索文本的渲染口径（选项标签、人员姓名、
// 文件名、开关、区间、富文本、缺省原值；映射失效段保留原值）。
func TestRenderValue(t *testing.T) {
	labels := map[string]string{"draft": "草稿", "archived": "已归档"}
	users := map[string]string{"1": "张三", "2": "李四"}
	uploads := map[string]string{"5": "现场照片.png"}

	cases := []struct {
		name    string
		ft      string
		raw     string
		labels  map[string]string
		users   map[string]string
		uploads map[string]string
		want    string
	}{
		{"单选按标签渲染", "select", "draft", labels, nil, nil, "草稿"},
		{"多选以顿号连接", "multiselect", "draft,archived", labels, nil, nil, "草稿、已归档"},
		{"选项引用失效保留原值", "select", "draft,gone", labels, nil, nil, "草稿、gone"},
		{"人员按显示名渲染", "user", "1,2", nil, users, nil, "张三、李四"},
		{"人员 id 失效保留原值", "user", "1,99", nil, users, nil, "张三、99"},
		{"文件按原始名渲染", "image", "5", nil, nil, uploads, "现场照片.png"},
		{"文档类型同口径", "document", "5,abc", nil, nil, uploads, "现场照片.png、abc"},
		{"开关联动文案", "switch", "1", nil, nil, nil, "是"},
		{"开关关闭文案", "switch", "0", nil, nil, nil, "否"},
		{"日期区间以波浪线连接", "daterange", "2026-01-01,2026-02-01", nil, nil, nil, "2026-01-01 ~ 2026-02-01"},
		{"时间区间同口径", "timerange", "08:00,18:00", nil, nil, nil, "08:00 ~ 18:00"},
		{"区间格式异常保留原值", "daterange", "2026-01-01", nil, nil, nil, "2026-01-01"},
		{"富文本去标签并反转义", "richtext", "<p>处理<b>完成</b>&amp;验收</p>", nil, nil, nil, "处理完成&验收"},
		{"普通文本原值", "text", "值班安排表", nil, nil, nil, "值班安排表"},
		{"数字原值", "number", "12800.50", nil, nil, nil, "12800.50"},
	}
	mk := func(name string) fieldDef { return fieldDef{ID: 1, Name: "字段", FieldType: name} }
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := renderValue(mk(c.ft), c.raw, c.labels, c.users, c.uploads)
			if got != c.want {
				t.Errorf("renderValue(%s, %q) = %q, want %q", c.ft, c.raw, got, c.want)
			}
		})
	}
}

// TestNeedUsers 人员引用按需解析显示名：合法 id 查库、非法段与缺失 id 保留原值、
// 已解析过的 id 不再重复查询、空值为无操作。
func TestNeedUsers(t *testing.T) {
	handle := newTestDB(t)
	seed(t, handle) // 用户 1 张三 / 2 李四

	m := map[string]string{}
	needUsers(handle, "1, 2", m)
	if m["1"] != "张三" || m["2"] != "李四" {
		t.Fatalf("应解析出显示名: %v", m)
	}

	// 非法 id 段与不存在的用户：不写入、不报错
	needUsers(handle, "abc,99", m)
	if _, ok := m["abc"]; ok {
		t.Error("非法 id 段不应写入映射")
	}
	if _, ok := m["99"]; ok {
		t.Error("不存在的用户不应写入映射")
	}

	// 已解析过的 id 跳过，仅增量补查（m 中 1/2 已有，3 不存在）
	needUsers(handle, "1,2,3", m)
	if m["1"] != "张三" || m["2"] != "李四" {
		t.Error("已解析的映射不应被覆盖")
	}

	// 空值与纯空白：无操作
	needUsers(handle, "", m)
	needUsers(handle, " , ", m)
	if len(m) != 2 {
		t.Errorf("映射不应有新增: %v", m)
	}
}

// TestQueryErrorClosedHandle 查询侧底层失败时返回错误（以关闭句柄触发）。
func TestQueryErrorClosedHandle(t *testing.T) {
	handle, err := openMigratedDB(t)
	if err != nil {
		t.Fatal(err)
	}
	handle.Close()
	if _, _, err := Query(handle, "值班", allScope()); err == nil {
		t.Error("句柄已关闭时应返回错误")
	}
}
