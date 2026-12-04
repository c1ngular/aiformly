package search

import (
	"database/sql"
	"strings"
	"testing"

	"github.com/c1ngular/aiformly/migrations"
	_ "modernc.org/sqlite"
)

// newTestDB 全量迁移后的内存库。modernc 的 :memory: 每连接是独立库，
// 固定单连接（Query 的行集迭代期间不嵌套开新查询，单连接安全）。
func newTestDB(t *testing.T) *sql.DB {
	t.Helper()
	handle, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { handle.Close() })
	handle.SetMaxOpenConns(1)
	if _, err := handle.Exec(`PRAGMA foreign_keys = ON`); err != nil {
		t.Fatal(err)
	}
	if err := migrateAll(handle); err != nil {
		t.Fatalf("全量迁移: %v", err)
	}
	return handle
}

// migrateAll 全量迁移（test file 内私有，避免引入 db 包依赖环）。
// 迁移 runner 固定单连接执行脚本，逐文件复制语义。
func migrateAll(handle *sql.DB) error {
	if _, err := handle.Exec(`CREATE TABLE IF NOT EXISTS schema_migrations (
		version TEXT PRIMARY KEY, applied_at TEXT NOT NULL DEFAULT (datetime('now')))`); err != nil {
		return err
	}
	entries, err := migrations.FS.ReadDir(".")
	if err != nil {
		return err
	}
	for _, e := range entries {
		script, err := migrations.FS.ReadFile(e.Name())
		if err != nil {
			return err
		}
		if _, err := handle.Exec(string(script)); err != nil {
			return err
		}
	}
	return nil
}

// seed 基础数据：两个用户、一个类型、文本+单选（挂选项集）+富文本+上传字段，
// 选项集含两个选项。返回 typeID / 字段 id / 选项值映射 / upload id。
type fixture struct {
	typeID       int64
	textField    int64
	selectField  int64
	richField    int64
	uploadField  int64
	numberField  int64
	optionLabels map[string]string // value → label
	uploadID     int64
}

func seed(t *testing.T, handle *sql.DB) fixture {
	t.Helper()
	must := func(res sql.Result, err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(handle.Exec(`INSERT INTO users (username, password_hash, display_name) VALUES ('alice', 'x', '张三')`))
	must(handle.Exec(`INSERT INTO users (username, password_hash, display_name) VALUES ('bob', 'x', '李四')`))
	must(handle.Exec(`INSERT INTO option_sets (code, name, kind) VALUES ('status', '状态', 'list')`))
	res, err := handle.Exec(`INSERT INTO options (option_set_id, label, value, sort_order) VALUES (1, '草稿', 'draft', 0)`)
	must(res, err)
	_ = res
	res, err = handle.Exec(`INSERT INTO options (option_set_id, label, value, sort_order) VALUES (1, '已归档', 'archived', 1)`)
	must(res, err)
	_ = res
	must(handle.Exec(`INSERT INTO uploads (stored_name, original_name, mime, kind) VALUES ('u1.png', '现场照片.png', 'image/png', 'image')`))
	must(handle.Exec(`INSERT INTO registry_types (code, name) VALUES ('demo', '示例类型')`))
	typeID := int64(1)

	addField := func(key, name, ftype, cfg string, optionSet any) int64 {
		res, err := handle.Exec(`
			INSERT INTO fields (registry_type_id, key, name, field_type, option_set_id, config)
			VALUES (?, ?, ?, ?, ?, ?)`, typeID, key, name, ftype, optionSet, cfg)
		must(res, err)
		id, _ := res.LastInsertId()
		return id
	}
	f := fixture{
		typeID:       typeID,
		textField:    addField("title", "标题", "text", `{"max_length":200}`, nil),
		selectField:  addField("status", "状态", "select", `{}`, any(int64(1))),
		richField:    addField("body", "正文", "richtext", `{"max_length":20000}`, nil),
		uploadField:  addField("pic", "照片", "image", `{"max_size_mb":5,"max_count":3}`, nil),
		numberField:  addField("amount", "金额", "number", `{"decimal_places":2}`, nil),
		optionLabels: map[string]string{"draft": "草稿", "archived": "已归档"},
		uploadID:     1,
	}
	return f
}

// createEntry 直接构造记录 + 值，随后 IndexEntry 同步（与生产写入路径同序）。
func createEntry(t *testing.T, handle *sql.DB, values map[int64]string) int64 {
	return createEntryAs(t, handle, 1, values)
}

func createEntryAs(t *testing.T, handle *sql.DB, creatorID int64, values map[int64]string) int64 {
	t.Helper()
	res, err := handle.Exec(
		`INSERT INTO entries (registry_type_id, created_by, updated_by) VALUES (1, ?, ?)`,
		creatorID, creatorID)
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

// allScope 全可见作用域。
func allScope() Scope { return Scope{AllTypes: []int64{1}, Limit: 20} }

func TestIndexAndQueryChinese(t *testing.T) {
	handle := newTestDB(t)
	f := seed(t, handle)

	// 中文子串：trigram 的核心验证点（unicode61 下「登记」匹配不到整段）
	id1 := createEntry(t, handle, map[int64]string{
		f.textField: "舆情值班登记管理系统操作手册",
	})
	_ = createEntry(t, handle, map[int64]string{
		f.textField: "完全无关的内容",
	})

	results, total, err := Query(handle, "值班登记", allScope())
	if err != nil {
		t.Fatal(err)
	}
	if total != 1 || len(results) != 1 {
		t.Fatalf("期望 1 条命中，got total=%d len=%d", total, len(results))
	}
	if results[0].EntryID != id1 {
		t.Fatalf("命中记录不符: %d", results[0].EntryID)
	}
	if !strings.Contains(results[0].Snippet, snippetOpen) {
		t.Fatalf("snippet 应含命中标记: %q", results[0].Snippet)
	}
	if results[0].Title != "舆情值班登记管理系统操作手册" {
		t.Fatalf("title 不符: %q", results[0].Title)
	}
}

func TestQueryShortTermLikeFallback(t *testing.T) {
	handle := newTestDB(t)
	f := seed(t, handle)
	id1 := createEntry(t, handle, map[int64]string{f.textField: "值班安排表"})
	_ = createEntry(t, handle, map[int64]string{f.textField: "无关内容"})

	// 两字词低于 trigram 最短词长 → LIKE 兜底仍可命中
	results, total, err := Query(handle, "值班", allScope())
	if err != nil {
		t.Fatal(err)
	}
	if total != 1 || len(results) != 1 || results[0].EntryID != id1 {
		t.Fatalf("LIKE 兜底未命中: total=%d results=%v", total, results)
	}

	// LIKE 通配符按字面语义：搜索 % 不应全量命中
	_, total, err = Query(handle, "%", allScope())
	if err != nil {
		t.Fatal(err)
	}
	if total != 0 {
		t.Fatalf("LIKE 通配符未转义: total=%d", total)
	}
}

func TestQueryFTSSyntaxInjection(t *testing.T) {
	handle := newTestDB(t)
	f := seed(t, handle)
	createEntry(t, handle, map[int64]string{f.textField: "值班安排表"})

	// FTS5 语法字符（NEAR/AND/引号）必须按字面词处理，不得注入或 500
	for _, q := range []string{`NEAR(`, `" AND `, ` OR *`, `值班"登录`, `col:val`} {
		if _, _, err := Query(handle, q, allScope()); err != nil {
			t.Fatalf("查询 %q 报错: %v", q, err)
		}
	}
}

func TestRenderOptionUserUploadRichtext(t *testing.T) {
	handle := newTestDB(t)
	f := seed(t, handle)

	// 单选按标签、富文本去标签、上传按文件名、数字原值
	createEntry(t, handle, map[int64]string{
		f.selectField: "draft",
		f.richField:   "<p>处理<b>完成</b></p><script>alert(1)</script>",
		f.uploadField: "1",
		f.numberField: "12800.50",
	})

	// 搜选项标签「草稿」
	_, total, err := Query(handle, "草稿", allScope())
	if err != nil {
		t.Fatal(err)
	}
	if total != 1 {
		t.Fatalf("选项标签未入索引: total=%d", total)
	}

	// 搜富文本去标签后的词
	_, total, err = Query(handle, "处理完成", allScope())
	if err != nil {
		t.Fatal(err)
	}
	if total != 1 {
		t.Fatalf("富文本去标签未入索引: total=%d", total)
	}

	// 搜上传文件名
	_, total, err = Query(handle, "现场照片", allScope())
	if err != nil {
		t.Fatal(err)
	}
	if total != 1 {
		t.Fatalf("上传文件名未入索引: total=%d", total)
	}

	// 数字原值
	_, total, err = Query(handle, "12800", allScope())
	if err != nil {
		t.Fatal(err)
	}
	if total != 1 {
		t.Fatalf("数字未入索引: total=%d", total)
	}
}

func TestSearchableConfigOff(t *testing.T) {
	handle := newTestDB(t)
	f := seed(t, handle)
	// 关闭文本字段的可检索开关（config.searchable=0）
	if _, err := handle.Exec(
		`UPDATE fields SET config = '{"max_length":200,"searchable":0}' WHERE id = ?`,
		f.textField); err != nil {
		t.Fatal(err)
	}
	createEntry(t, handle, map[int64]string{f.textField: "值班安排表"})

	_, total, err := Query(handle, "值班安排表", allScope())
	if err != nil {
		t.Fatal(err)
	}
	if total != 0 {
		t.Fatalf("searchable=0 的字段不应入索引: total=%d", total)
	}
}

func TestRemoveEntry(t *testing.T) {
	handle := newTestDB(t)
	f := seed(t, handle)
	id := createEntry(t, handle, map[int64]string{f.textField: "值班安排表"})

	tx, err := handle.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(`DELETE FROM entries WHERE id = ?`, id); err != nil {
		t.Fatal(err)
	}
	if err := RemoveEntry(tx, id); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	_, total, err := Query(handle, "值班", allScope())
	if err != nil {
		t.Fatal(err)
	}
	if total != 0 {
		t.Fatalf("删除后仍命中: total=%d", total)
	}
}

func TestRebuildAllAndBackfill(t *testing.T) {
	handle := newTestDB(t)
	f := seed(t, handle)
	createEntry(t, handle, map[int64]string{f.textField: "值班安排表"})
	createEntry(t, handle, map[int64]string{f.textField: "会议纪要"})

	// 人为清空索引模拟漂移
	if _, err := handle.Exec(`DELETE FROM entries_fts`); err != nil {
		t.Fatal(err)
	}
	n, err := BackfillIfNeeded(handle)
	if err != nil {
		t.Fatal(err)
	}
	if n != 2 {
		t.Fatalf("回填数不符: %d", n)
	}

	// 行数一致后跳过（幂等）
	n, err = BackfillIfNeeded(handle)
	if err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("幂等回填应为 0: %d", n)
	}

	// 重建后内容可检索
	_, total, err := Query(handle, "会议纪要", allScope())
	if err != nil {
		t.Fatal(err)
	}
	if total != 1 {
		t.Fatalf("重建后未命中: total=%d", total)
	}
}

func TestRebuildTypeAfterFieldChange(t *testing.T) {
	handle := newTestDB(t)
	f := seed(t, handle)
	createEntry(t, handle, map[int64]string{f.textField: "值班安排表"})

	// 停用字段（值为保留行但渲染剔除）→ RebuildType 后不再命中
	if _, err := handle.Exec(`UPDATE fields SET enabled = 0 WHERE id = ?`, f.textField); err != nil {
		t.Fatal(err)
	}
	if _, err := RebuildType(handle, f.typeID); err != nil {
		t.Fatal(err)
	}
	_, total, err := Query(handle, "值班安排表", allScope())
	if err != nil {
		t.Fatal(err)
	}
	if total != 0 {
		t.Fatalf("停用字段值不应命中: total=%d", total)
	}
}

func TestPermissionScope(t *testing.T) {
	handle := newTestDB(t)
	f := seed(t, handle)
	// 记录 1 由 user 1 创建，记录 2 由 user 2 创建
	id1 := createEntryAs(t, handle, 1, map[int64]string{f.textField: "值班安排表"})
	_ = createEntryAs(t, handle, 2, map[int64]string{f.textField: "值班安排表"})

	// all 类型：两条全命中
	_, total, err := Query(handle, "值班", Scope{AllTypes: []int64{1}, Limit: 20})
	if err != nil {
		t.Fatal(err)
	}
	if total != 2 {
		t.Fatalf("all 作用域应命中 2 条: %d", total)
	}

	// own 类型：仅本人
	results, total, err := Query(handle, "值班", Scope{OwnTypes: []int64{1}, UserID: 1, Limit: 20})
	if err != nil {
		t.Fatal(err)
	}
	if total != 1 || results[0].EntryID != id1 {
		t.Fatalf("own 作用域应仅命中本人记录: total=%d results=%v", total, results)
	}

	// deny 类型（空集合）：零结果
	_, total, err = Query(handle, "值班", Scope{UserID: 1, Limit: 20})
	if err != nil {
		t.Fatal(err)
	}
	if total != 0 {
		t.Fatalf("deny 应零结果: %d", total)
	}
}

func TestTypeAndStateFilter(t *testing.T) {
	handle := newTestDB(t)
	f := seed(t, handle)
	// 记录 1 state='draft'，记录 2 state='archived'
	// （state 不参与索引渲染，改状态无需重建索引行）
	id1 := createEntry(t, handle, map[int64]string{f.textField: "值班安排表"})
	if _, err := handle.Exec(`UPDATE entries SET state = 'draft' WHERE id = ?`, id1); err != nil {
		t.Fatal(err)
	}
	id2 := createEntry(t, handle, map[int64]string{f.textField: "值班安排表"})
	if _, err := handle.Exec(`UPDATE entries SET state = 'archived' WHERE id = ?`, id2); err != nil {
		t.Fatal(err)
	}

	results, total, err := Query(handle, "值班", Scope{AllTypes: []int64{1}, State: "draft", Limit: 20})
	if err != nil {
		t.Fatal(err)
	}
	if total != 1 || results[0].EntryID != id1 {
		t.Fatalf("state 筛选不符: total=%d results=%v", total, results)
	}
}

func TestSnippetHTMLEscape(t *testing.T) {
	raw := "值包含<b>标签" + snippetOpen + "值班" + snippetClose + "结束"
	out := SnippetHTML(raw)
	if strings.Contains(out, "<b>") {
		t.Fatalf("HTML 未转义: %q", out)
	}
	if !strings.Contains(out, "&lt;b&gt;") || !strings.Contains(out, "<mark>值班</mark>") {
		t.Fatalf("转义/标记替换不符: %q", out)
	}
}

func TestUpdateResyncsIndex(t *testing.T) {
	handle := newTestDB(t)
	f := seed(t, handle)
	id := createEntry(t, handle, map[int64]string{f.textField: "旧标题内容"})

	// 模拟编辑：改值后重新 IndexEntry（与 Update 路径同序）
	tx, err := handle.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(`UPDATE entry_values SET value = '新值班日志' WHERE entry_id = ? AND field_id = ?`,
		id, f.textField); err != nil {
		t.Fatal(err)
	}
	if err := IndexEntry(tx, id); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	_, total, err := Query(handle, "旧标题", allScope())
	if err != nil {
		t.Fatal(err)
	}
	if total != 0 {
		t.Fatalf("旧值不应命中: total=%d", total)
	}
	_, total, err = Query(handle, "新值班日志", allScope())
	if err != nil {
		t.Fatal(err)
	}
	if total != 1 {
		t.Fatalf("新值未命中: total=%d", total)
	}
}
