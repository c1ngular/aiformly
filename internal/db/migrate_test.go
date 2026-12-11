package db

import (
	"database/sql"
	"io/fs"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/c1ngular/aiformly/migrations"
	_ "modernc.org/sqlite"
)

// TestMigrateFieldTypesRebuild 验证迁移 0002：fields 重建（去 CHECK、加 config 列）
// 在外键开启的连接上执行，uploads 表创建、迁移版本记录完整、外键自检通过。
func TestMigrateFieldTypesRebuild(t *testing.T) {
	handle, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer handle.Close()
	if _, err := handle.Exec(`PRAGMA foreign_keys = ON`); err != nil {
		t.Fatal(err)
	}
	if err := Migrate(handle, migrations.FS); err != nil {
		t.Fatalf("全量迁移: %v", err)
	}

	if _, err := handle.Exec(`INSERT INTO registry_types (code, name) VALUES ('demo', '示例类型')`); err != nil {
		t.Fatal(err)
	}

	var configExists int
	if err := handle.QueryRow(
		`SELECT COUNT(*) FROM pragma_table_info('fields') WHERE name = 'config'`).
		Scan(&configExists); err != nil || configExists != 1 {
		t.Fatalf("fields.config 列缺失: %v", err)
	}

	// CHECK 约束已移除：注册表外的类型串应可写入（合法性由 Go 侧校验）
	if _, err := handle.Exec(`
		INSERT INTO fields (registry_type_id, key, name, field_type, config)
		VALUES (1, 'owner', '经办人', 'user', '{"multiple":1}')`); err != nil {
		t.Fatalf("任意 field_type 应可写入（CHECK 已移除）: %v", err)
	}

	var uploadTables int
	if err := handle.QueryRow(
		`SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = 'uploads'`).
		Scan(&uploadTables); err != nil || uploadTables != 1 {
		t.Fatalf("uploads 表缺失: %v", err)
	}

	rows, err := handle.Query(`PRAGMA foreign_key_check`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	if rows.Next() {
		t.Fatal("外键自检发现不一致")
	}

	// 迁移版本已记录
	var versions int
	if err := handle.QueryRow(
		`SELECT COUNT(*) FROM schema_migrations WHERE version IN ('0001_init', '0002_field_types')`).
		Scan(&versions); err != nil || versions != 2 {
		t.Fatalf("迁移版本记录不完整: %v", err)
	}
}

// TestMigrateOptionsColumns 防回归：0005 重建 options 表时曾丢失 0003 的
// parent_id 列与 value 唯一索引，迁移链全量执行后必须两者都在。
func TestMigrateOptionsColumns(t *testing.T) {
	handle, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer handle.Close()
	if _, err := handle.Exec(`PRAGMA foreign_keys = ON`); err != nil {
		t.Fatal(err)
	}
	if err := Migrate(handle, migrations.FS); err != nil {
		t.Fatalf("全量迁移: %v", err)
	}

	var parentExists int
	if err := handle.QueryRow(
		`SELECT COUNT(*) FROM pragma_table_info('options') WHERE name = 'parent_id'`).
		Scan(&parentExists); err != nil || parentExists != 1 {
		t.Fatalf("options.parent_id 列缺失（0005 重建表遗漏）: %v", err)
	}

	var uniqueIdx int
	if err := handle.QueryRow(
		`SELECT COUNT(*) FROM sqlite_master WHERE type = 'index' AND name = 'idx_options_set_value'`).
		Scan(&uniqueIdx); err != nil || uniqueIdx != 1 {
		t.Fatalf("唯一索引 idx_options_set_value 缺失（0005 重建表遗漏）: %v", err)
	}

	// 0022：parent_id 自引用外键的级联删除/树形读取需要索引支撑
	var parentIdx int
	if err := handle.QueryRow(
		`SELECT COUNT(*) FROM sqlite_master WHERE type = 'index' AND name = 'idx_options_parent_id'`).
		Scan(&parentIdx); err != nil || parentIdx != 1 {
		t.Fatalf("索引 idx_options_parent_id 缺失: %v", err)
	}

	// 唯一索引应实际生效：同选项集内重复 value 必须被拒绝
	if _, err := handle.Exec(
		`INSERT INTO option_sets (code, name, kind) VALUES ('t1', '测试集', 'list')`); err != nil {
		t.Fatal(err)
	}
	if _, err := handle.Exec(
		`INSERT INTO options (option_set_id, label, value) VALUES (1, '甲', 'a')`); err != nil {
		t.Fatal(err)
	}
	if _, err := handle.Exec(
		`INSERT INTO options (option_set_id, label, value) VALUES (1, '甲2', 'a')`); err == nil {
		t.Fatal("同选项集重复 value 应被唯一索引拒绝")
	}

	// parent_id 自引用应可写入（tree 结构）
	if _, err := handle.Exec(`
		INSERT INTO options (option_set_id, parent_id, label, value)
		VALUES (1, 1, '甲-子', 'a1')`); err != nil {
		t.Fatalf("parent_id 自引用写入失败: %v", err)
	}

	// 级联删除应生效：删除父节点后子节点随之移除
	if _, err := handle.Exec(`DELETE FROM options WHERE id = 1`); err != nil {
		t.Fatal(err)
	}
	var remaining int
	if err := handle.QueryRow(`SELECT COUNT(*) FROM options`).Scan(&remaining); err != nil {
		t.Fatal(err)
	}
	if remaining != 0 {
		t.Fatalf("删除父节点后子节点应级联删除，仍剩 %d 行", remaining)
	}
}

// TestMigrateEntryWorkflowState 验证迁移 0023：entries.state 列（缺省 ”
// = 未启用工作流）与 (registry_type_id, state) 复合索引存在。
func TestMigrateEntryWorkflowState(t *testing.T) {
	handle, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer handle.Close()
	if _, err := handle.Exec(`PRAGMA foreign_keys = ON`); err != nil {
		t.Fatal(err)
	}
	if err := Migrate(handle, migrations.FS); err != nil {
		t.Fatalf("全量迁移: %v", err)
	}

	var stateExists int
	if err := handle.QueryRow(
		`SELECT COUNT(*) FROM pragma_table_info('entries') WHERE name = 'state'`).
		Scan(&stateExists); err != nil || stateExists != 1 {
		t.Fatalf("entries.state 列缺失: %v", err)
	}
	var stateIdx int
	if err := handle.QueryRow(
		`SELECT COUNT(*) FROM sqlite_master WHERE type = 'index' AND name = 'idx_entries_type_state'`).
		Scan(&stateIdx); err != nil || stateIdx != 1 {
		t.Fatalf("索引 idx_entries_type_state 缺失: %v", err)
	}

	// 存量行为不变：未显式指定 state 的记录保持 ''（未启用工作流语义）
	if _, err := handle.Exec(`
		INSERT INTO users (username, password_hash) VALUES ('u1', 'x')`); err != nil {
		t.Fatal(err)
	}
	if _, err := handle.Exec(`INSERT INTO registry_types (code, name) VALUES ('w', '流转类型')`); err != nil {
		t.Fatal(err)
	}
	if _, err := handle.Exec(`
		INSERT INTO entries (registry_type_id, created_by, updated_by)
		VALUES (1, 1, 1)`); err != nil {
		t.Fatal(err)
	}
	var state string
	if err := handle.QueryRow(`SELECT state FROM entries WHERE id = 1`).Scan(&state); err != nil {
		t.Fatal(err)
	}
	if state != "" {
		t.Fatalf("state 缺省应为空串, got %q", state)
	}
}

// TestMigrateGlobalSearch 验证迁移 0024：entries_fts FTS5 表（trigram 分词）
// 存在、存量字段 config 一次性补全 searchable 缺省值（已显式设置的键保留）。
func TestMigrateGlobalSearch(t *testing.T) {
	handle, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer handle.Close()
	if _, err := handle.Exec(`PRAGMA foreign_keys = ON`); err != nil {
		t.Fatal(err)
	}
	if err := Migrate(handle, migrations.FS); err != nil {
		t.Fatalf("全量迁移: %v", err)
	}

	// FTS 表存在且分词器为 trigram
	var ftsSQL string
	if err := handle.QueryRow(
		`SELECT sql FROM sqlite_master WHERE type = 'table' AND name = 'entries_fts'`).
		Scan(&ftsSQL); err != nil {
		t.Fatalf("entries_fts 表缺失: %v", err)
	}
	if !strings.Contains(ftsSQL, "trigram") {
		t.Fatalf("entries_fts 分词器应为 trigram: %s", ftsSQL)
	}

	// searchable 回填：文本类缺省 1；switch/rate/color 缺省 0；已设值保留
	if _, err := handle.Exec(`
		INSERT INTO users (username, password_hash) VALUES ('u1', 'x')`); err != nil {
		t.Fatal(err)
	}
	if _, err := handle.Exec(`
		INSERT INTO registry_types (code, name) VALUES ('s', '搜索类型')`); err != nil {
		t.Fatal(err)
	}
	seedField := func(key, ftype, cfg string) {
		t.Helper()
		if _, err := handle.Exec(`
			INSERT INTO fields (registry_type_id, key, name, field_type, config)
			VALUES (1, ?, ?, ?, ?)`, key, key, ftype, cfg); err != nil {
			t.Fatalf("预置字段 %s: %v", key, err)
		}
	}
	// 空 config 的存量行（迁移归一为 {} 后补键）
	seedField("plain", "text", "")
	seedField("preset", "text", `{"max_length":100,"searchable":0}`) // 显式关闭保留
	seedField("sw", "switch", "")
	seedField("rt", "richtext", "")

	// 迁移已执行完，0024 的 UPDATE 是迁移内一次性语句——这里用同款语句模拟
	// 「存量行在迁移前已存在」的场景：手动重放 0024 的回填语句验证语义
	_, err = handle.Exec(`UPDATE fields SET config = '{}' WHERE TRIM(COALESCE(config, '')) = ''`)
	if err != nil {
		t.Fatal(err)
	}
	_, err = handle.Exec(`UPDATE fields SET config = json_set(
		config, '$.searchable', CASE
			WHEN field_type IN ('text', 'textarea', 'richtext', 'url', 'email', 'phone',
								'landline', 'idcard', 'time', 'daterange', 'timerange', 'select',
								'multiselect', 'user', 'number', 'date', 'datetime',
								'image', 'video', 'audio', 'document', 'archive')
				THEN COALESCE(json_extract(config, '$.searchable'), 1)
			ELSE COALESCE(json_extract(config, '$.searchable'), 0)
		END)`)
	if err != nil {
		t.Fatal(err)
	}

	searchableOf := func(key string) int {
		t.Helper()
		var v int
		if err := handle.QueryRow(
			`SELECT json_extract(config, '$.searchable') FROM fields WHERE key = ?`, key).
			Scan(&v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	if got := searchableOf("plain"); got != 1 {
		t.Fatalf("text 缺省 searchable 应为 1, got %d", got)
	}
	if got := searchableOf("preset"); got != 0 {
		t.Fatalf("显式设置的 searchable 应保留 0, got %d", got)
	}
	if got := searchableOf("sw"); got != 0 {
		t.Fatalf("switch 缺省 searchable 应为 0, got %d", got)
	}
	if got := searchableOf("rt"); got != 1 {
		t.Fatalf("richtext 缺省 searchable 应为 1, got %d", got)
	}

	// 中文子串检索在 trigram 下可命中（写索引行 → MATCH）
	tx, err := handle.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(`
		INSERT INTO entries (registry_type_id, created_by, updated_by) VALUES (1, 1, 1)`); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(`
		INSERT INTO entry_values (entry_id, field_id, value)
		SELECT 1, id, '舆情值班登记手册' FROM fields WHERE key = 'plain'`); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	// 索引行由 search 包写入（db 包不 import search，这里直接插入验证 FTS 可用）
	if _, err := handle.Exec(`
		INSERT INTO entries_fts (content, title, entry_id) VALUES ('舆情值班登记手册', '舆情值班登记手册', 1)`); err != nil {
		t.Fatalf("写入 FTS 行: %v", err)
	}
	var hits int
	if err := handle.QueryRow(
		`SELECT COUNT(*) FROM entries_fts WHERE entries_fts MATCH '"值班登记"'`).Scan(&hits); err != nil {
		t.Fatalf("trigram MATCH: %v", err)
	}
	if hits != 1 {
		t.Fatalf("中文子串应命中 1 行, got %d", hits)
	}
}

// TestMigrateUploadKindsSplit 验证迁移 0011：泛型 file 上传类型拆分为
// document/archive。先在 0010 为止的 schema 上构造存量数据（file 字段 +
// kind='file' 的上传行），再补跑 0011，断言 kind 映射、CHECK 更新与索引重建。
func TestMigrateUploadKindsSplit(t *testing.T) {
	// 构造不含 0011 的迁移文件系统（模拟已升级到 0010 的存量库）
	entries, err := fs.Glob(migrations.FS, "*.sql")
	if err != nil {
		t.Fatal(err)
	}
	legacy := fstest.MapFS{}
	for _, name := range entries {
		if name == "0011_upload_kinds.sql" {
			continue
		}
		data, err := fs.ReadFile(migrations.FS, name)
		if err != nil {
			t.Fatal(err)
		}
		legacy[name] = &fstest.MapFile{Data: data}
	}

	handle, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer handle.Close()
	if _, err := handle.Exec(`PRAGMA foreign_keys = ON`); err != nil {
		t.Fatal(err)
	}
	if err := Migrate(handle, legacy); err != nil {
		t.Fatalf("迁移至 0010: %v", err)
	}

	// 构造存量数据：file 类型字段 + 两笔 kind='file' 的上传（pdf 与 zip）
	if _, err := handle.Exec(`INSERT INTO registry_types (code, name) VALUES ('demo', '示例类型')`); err != nil {
		t.Fatal(err)
	}
	if _, err := handle.Exec(`
		INSERT INTO fields (registry_type_id, key, name, field_type, config)
		VALUES (1, 'att', '附件', 'file', '{"max_size_mb":50,"max_count":10}')`); err != nil {
		t.Fatal(err)
	}
	if _, err := handle.Exec(`
		INSERT INTO uploads (stored_name, original_name, mime, size, kind)
		VALUES ('aaa.pdf', '报告.pdf', 'application/pdf', 10, 'file'),
		       ('bbb.zip', '材料.zip', 'application/zip', 20, 'file')`); err != nil {
		t.Fatal(err)
	}

	// 补跑 0011
	if err := Migrate(handle, migrations.FS); err != nil {
		t.Fatalf("应用 0011: %v", err)
	}

	// 字段类型已映射为 document，config 原样保留
	var fieldTypes int
	if err := handle.QueryRow(
		`SELECT COUNT(*) FROM fields WHERE field_type = 'document' AND config = '{"max_size_mb":50,"max_count":10}'`).
		Scan(&fieldTypes); err != nil || fieldTypes != 1 {
		t.Fatalf("fields.file 应映射为 document 且 config 不变: %v (%d)", err, fieldTypes)
	}

	// 存量上传行 kind 全部映射为 document（zip 附件同样迁入 document）
	var kindCount int
	if err := handle.QueryRow(
		`SELECT COUNT(*) FROM uploads WHERE kind = 'document'`).Scan(&kindCount); err != nil || kindCount != 2 {
		t.Fatalf("uploads.kind=file 应映射为 document: %v (%d)", err, kindCount)
	}

	// 新 CHECK 生效：kind='file' 拒绝，'archive' 接受
	if _, err := handle.Exec(
		`INSERT INTO uploads (stored_name, original_name, kind) VALUES ('c.pdf', 'x.pdf', 'file')`); err == nil {
		t.Fatal("kind='file' 应被新 CHECK 约束拒绝")
	}
	if _, err := handle.Exec(
		`INSERT INTO uploads (stored_name, original_name, mime, size, kind)
		 VALUES ('ccc.zip', '材料.zip', 'application/zip', 20, 'archive')`); err != nil {
		t.Fatalf("kind='archive' 应可写入: %v", err)
	}

	// 重建后唯一索引仍在：重复 stored_name 拒绝
	if _, err := handle.Exec(
		`INSERT INTO uploads (stored_name, original_name, mime, size, kind)
		 VALUES ('aaa.pdf', '重名.pdf', 'application/pdf', 10, 'document')`); err == nil {
		t.Fatal("重建后 stored_name 唯一索引应仍然生效")
	}

	rows, err := handle.Query(`PRAGMA foreign_key_check`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	if rows.Next() {
		t.Fatal("外键自检发现不一致")
	}
}

// TestMigrateFieldPrintExportConfig 验证迁移 0014：存量 fields.config 一次性补全
// 打印/导出公共键与类型级呈现键——已存在的键保留原值，缺键落默认，使 config 与
// 字段类型 schema 完全一致（此后前端不做任何缺键兜底）。
func TestMigrateFieldPrintExportConfig(t *testing.T) {
	// 构造不含 0014 的迁移文件系统（模拟已升级到 0013 的存量库）
	entries, err := fs.Glob(migrations.FS, "*.sql")
	if err != nil {
		t.Fatal(err)
	}
	legacy := fstest.MapFS{}
	for _, name := range entries {
		if name == "0014_field_print_export_config.sql" {
			continue
		}
		data, err := fs.ReadFile(migrations.FS, name)
		if err != nil {
			t.Fatal(err)
		}
		legacy[name] = &fstest.MapFile{Data: data}
	}

	handle, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer handle.Close()
	if err := Migrate(handle, legacy); err != nil {
		t.Fatalf("迁移至 0013: %v", err)
	}

	if _, err := handle.Exec(`INSERT INTO registry_types (code, name) VALUES ('demo', '示例类型')`); err != nil {
		t.Fatal(err)
	}
	// 存量字段：已设键 + 缺键混合（text 缺全部新键；image 已设 print_visible=0；
	// color 已设 print_style；空 config 列）。key 需互异（(registry_type_id, key) 唯一）。
	rows := []struct{ ftype, config string }{
		{"text", `{"max_length":100}`},
		{"image", `{"print_visible":0}`},
		{"color", `{"print_style":"text"}`},
		{"richtext", ``},
	}
	for i, r := range rows {
		if _, err := handle.Exec(
			`INSERT INTO fields (registry_type_id, key, name, field_type, config) VALUES (1, ?, '字段', ?, ?)`,
			"k"+string(rune('a'+i)), r.ftype, r.config); err != nil {
			t.Fatalf("插入存量字段 %s: %v", r.ftype, err)
		}
	}

	// 补跑 0014
	if err := Migrate(handle, migrations.FS); err != nil {
		t.Fatalf("应用 0014: %v", err)
	}

	assert := func(key, ftype string, want any) {
		t.Helper()
		var got any
		if err := handle.QueryRow(
			`SELECT json_extract(config, '$.'||?) FROM fields WHERE field_type = ?`, key, ftype,
		).Scan(&got); err != nil {
			t.Fatalf("读取 %s(%s).%s: %v", ftype, key, key, err)
		}
		gotStr, _ := got.(string)
		var gotNum float64
		switch n := got.(type) {
		case float64:
			gotNum = n
		case int64:
			gotNum = float64(n)
		}
		switch w := want.(type) {
		case string:
			if gotStr != w {
				t.Fatalf("%s.%s = %v, want %q", ftype, key, got, w)
			}
		case float64:
			if gotNum != w {
				t.Fatalf("%s.%s = %v, want %v", ftype, key, got, w)
			}
		}
	}

	// 公共键：缺键落默认、已有键保留、full_width 按类型
	assert("print_visible", "text", 1.0)
	assert("export_visible", "text", 1.0)
	assert("full_width", "text", 0.0)
	assert("full_width", "richtext", 1.0)
	assert("print_visible", "image", 0.0) // 已设值保留
	// 类型级键：仅对应类型注册，默认与既有行为一致，已设值保留
	assert("print_style", "image", "thumb")
	assert("export_style", "image", "name")
	assert("print_style", "richtext", "rich")
	assert("print_style", "color", "text") // 已设值保留
	assert("export_style", "color", "text")
	// 空 config 列也要补全
	assert("print_visible", "richtext", 1.0)
}

// TestMigrateFieldSortableConfig 验证迁移 0016：存量 fields.config 一次性补全
// 列表排序键 sortable——单值有序类型默认 1，长文/多值/富文本/上传默认 0，
// 已存在的键保留原值。
func TestMigrateFieldSortableConfig(t *testing.T) {
	// 构造不含 0016 的迁移文件系统（模拟已升级到 0015 的存量库）
	sqls, err := fs.Glob(migrations.FS, "*.sql")
	if err != nil {
		t.Fatal(err)
	}
	legacy := fstest.MapFS{}
	for _, name := range sqls {
		if name == "0016_field_sortable_config.sql" {
			continue
		}
		data, err := fs.ReadFile(migrations.FS, name)
		if err != nil {
			t.Fatal(err)
		}
		legacy[name] = &fstest.MapFile{Data: data}
	}

	handle, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer handle.Close()
	if err := Migrate(handle, legacy); err != nil {
		t.Fatalf("迁移至 0015: %v", err)
	}

	if _, err := handle.Exec(`INSERT INTO registry_types (code, name) VALUES ('demo', '示例类型')`); err != nil {
		t.Fatal(err)
	}
	// 存量字段：text 缺键（应落默认 1）、multiselect 已显式关闭（保留 0）、
	// rate 已显式开启（保留 1）、richtext 空 config（应落默认 0）。key 需互异。
	rows := []struct{ key, ftype, config string }{
		{"ka", "text", ``},
		{"kb", "multiselect", `{"sortable":0}`},
		{"kc", "rate", `{"sortable":1}`},
		{"kd", "richtext", ``},
	}
	for i, r := range rows {
		if _, err := handle.Exec(
			`INSERT INTO fields (registry_type_id, key, name, field_type, config) VALUES (1, ?, '字段', ?, ?)`,
			r.key, r.ftype, r.config); err != nil {
			t.Fatalf("插入存量字段 %s: %v", r.ftype, err)
		}
		_ = i
	}

	if err := Migrate(handle, migrations.FS); err != nil {
		t.Fatalf("应用 0016: %v", err)
	}

	assert := func(key, ftype string, want float64) {
		t.Helper()
		var got any
		if err := handle.QueryRow(
			`SELECT json_extract(config, '$.sortable') FROM fields WHERE field_type = ?`, ftype,
		).Scan(&got); err != nil {
			t.Fatalf("读取 %s.sortable: %v", ftype, err)
		}
		gotNum := float64(0)
		switch n := got.(type) {
		case float64:
			gotNum = n
		case int64:
			gotNum = float64(n)
		}
		if gotNum != want {
			t.Fatalf("%s.sortable = %v, want %v", ftype, got, want)
		}
	}

	assert("sortable", "text", 1.0)        // 缺键落类型默认（开启）
	assert("sortable", "multiselect", 0.0) // 已设值保留（关闭）
	assert("sortable", "rate", 1.0)        // 已设值保留（开启）
	assert("sortable", "richtext", 0.0)    // 缺键落类型默认（关闭）
}

// TestMigrateFieldFilterableConfig 验证迁移 0027：存量单选/多选 fields.config
// 一次性补全列表筛选键 filterable（缺键落默认 1，已设值保留）；其余类型
// （能力未注册）不补键——前端以 config.filterable === 1 判定，未注册类型
// 天然为假。
func TestMigrateFieldFilterableConfig(t *testing.T) {
	// 构造不含 0027 的迁移文件系统（模拟已升级到 0026 的存量库）
	sqls, err := fs.Glob(migrations.FS, "*.sql")
	if err != nil {
		t.Fatal(err)
	}
	legacy := fstest.MapFS{}
	for _, name := range sqls {
		if name == "0027_field_filterable_config.sql" {
			continue
		}
		data, err := fs.ReadFile(migrations.FS, name)
		if err != nil {
			t.Fatal(err)
		}
		legacy[name] = &fstest.MapFile{Data: data}
	}

	handle, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer handle.Close()
	if err := Migrate(handle, legacy); err != nil {
		t.Fatalf("迁移至 0026: %v", err)
	}

	if _, err := handle.Exec(`INSERT INTO registry_types (code, name) VALUES ('demo', '示例类型')`); err != nil {
		t.Fatal(err)
	}
	// 存量字段：select 缺键（应落默认 1）、multiselect 已显式关闭（保留 0）、
	// select 已显式开启（保留 1）、text 空 config（不补键）。key 需互异。
	rows := []struct{ key, ftype, config string }{
		{"ka", "select", ``},
		{"kb", "multiselect", `{"filterable":0}`},
		{"kc", "select", `{"filterable":1}`},
		{"kd", "text", ``},
	}
	for _, r := range rows {
		if _, err := handle.Exec(
			`INSERT INTO fields (registry_type_id, key, name, field_type, config) VALUES (1, ?, '字段', ?, ?)`,
			r.key, r.ftype, r.config); err != nil {
			t.Fatalf("插入存量字段 %s: %v", r.ftype, err)
		}
	}

	if err := Migrate(handle, migrations.FS); err != nil {
		t.Fatalf("应用 0027: %v", err)
	}

	assert := func(key string, want any) {
		t.Helper()
		var got any
		if err := handle.QueryRow(
			`SELECT json_extract(config, '$.filterable') FROM fields WHERE key = ?`, key,
		).Scan(&got); err != nil {
			t.Fatalf("读取 %s.filterable: %v", key, err)
		}
		if want == nil {
			if got != nil {
				t.Fatalf("%s.filterable = %v, want nil（不可筛选类型不补键）", key, got)
			}
			return
		}
		gotNum := float64(0)
		switch n := got.(type) {
		case float64:
			gotNum = n
		case int64:
			gotNum = float64(n)
		default:
			t.Fatalf("%s.filterable = %v（非数值）, want %v", key, got, want)
		}
		if gotNum != want {
			t.Fatalf("%s.filterable = %v, want %v", key, got, want)
		}
	}

	assert("ka", 1.0) // 缺键落默认（开启）
	assert("kb", 0.0) // 已设值保留（关闭）
	assert("kc", 1.0) // 已设值保留（开启）
	assert("kd", nil) // 不可筛选类型不补键
}

// TestMigrateFTSRowidAndUploadRefs 验证迁移 0028/0029 在存量数据上正确（既有测试
// 多在空库上跑全量迁移，覆盖不到「带着历史数据升级」这条路径）：
//   - 0028：FTS 行按 rowid=entry_id 重建，历史重复 entry_id 去重（保留最早一行），
//     重建后仍可 trigram 检索；
//   - 0029：附件引用按填报值回填，多值/空格/脏 token 处理正确，非上传类字段不产生引用。
func TestMigrateFTSRowidAndUploadRefs(t *testing.T) {
	all, err := fs.Glob(migrations.FS, "*.sql")
	if err != nil {
		t.Fatal(err)
	}
	legacy := fstest.MapFS{}
	for _, name := range all {
		if name == "0028_fts_rowid_entry_id.sql" || name == "0029_entry_upload_refs.sql" {
			continue
		}
		data, err := fs.ReadFile(migrations.FS, name)
		if err != nil {
			t.Fatal(err)
		}
		legacy[name] = &fstest.MapFile{Data: data}
	}
	handle, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer handle.Close()
	if _, err := handle.Exec(`PRAGMA foreign_keys = ON`); err != nil {
		t.Fatal(err)
	}
	if err := Migrate(handle, legacy); err != nil {
		t.Fatalf("迁移到 0027: %v", err)
	}
	seed := []string{
		`INSERT INTO users (id, username, password_hash, display_name) VALUES (1, 'alice', 'x', '阿花')`,
		`INSERT INTO registry_types (id, code, name, enabled) VALUES (1, 'demo', '示例', 1)`,
		`INSERT INTO fields (id, registry_type_id, key, name, field_type) VALUES
			(1, 1, 'photo', '照片', 'image'), (2, 1, 'note', '备注', 'text')`,
		`INSERT INTO entries (id, registry_type_id, created_by, updated_by) VALUES
			(10, 1, 1, 1), (11, 1, 1, 1)`,
		`INSERT INTO uploads (id, stored_name, original_name, mime, size, kind, uploaded_by) VALUES
			(100, 'a.png', 'a.png', 'image/png', 1, 'image', 1),
			(101, 'b.png', 'b.png', 'image/png', 1, 'image', 1),
			(102, 'c.png', 'c.png', 'image/png', 1, 'image', 1)`,
		// 记录 10：多值 + 空格 + 脏 token；记录 11：只有非上传类字段值（不应产生引用）
		`INSERT INTO entry_values (entry_id, field_id, value) VALUES
			(10, 1, '100, 101 ,abc'), (11, 2, '值班登记备注')`,
		// FTS：entry_id=10 有两行（历史漂移重复），11 一行
		`INSERT INTO entries_fts (content, title, entry_id) VALUES
			('舆情值班登记手册', '舆情值班登记手册', 10),
			('重复残留行', '重复残留行', 10),
			('值班登记备注', '值班登记备注', 11)`,
	}
	for _, s := range seed {
		if _, err := handle.Exec(s); err != nil {
			t.Fatalf("预置存量: %v: %s", err, s)
		}
	}

	if err := Migrate(handle, migrations.FS); err != nil {
		t.Fatalf("补跑 0028/0029: %v", err)
	}

	// 0028：重复去重 + rowid 对齐 entry_id
	var ftsCount int
	if err := handle.QueryRow(`SELECT COUNT(*) FROM entries_fts`).Scan(&ftsCount); err != nil {
		t.Fatal(err)
	}
	if ftsCount != 2 {
		t.Errorf("FTS 行数 = %d, want 2（重复 entry_id 去重）", ftsCount)
	}
	rows, err := handle.Query(`SELECT rowid, entry_id, content FROM entries_fts ORDER BY rowid`)
	if err != nil {
		t.Fatal(err)
	}
	type ftsRow struct {
		rowid, entryID int64
		content        string
	}
	var ftsRows []ftsRow
	for rows.Next() {
		var r ftsRow
		if err := rows.Scan(&r.rowid, &r.entryID, &r.content); err != nil {
			t.Fatal(err)
		}
		ftsRows = append(ftsRows, r)
	}
	rows.Close()
	for _, r := range ftsRows {
		if r.rowid != r.entryID {
			t.Errorf("rowid(%d) 应等于 entry_id(%d)", r.rowid, r.entryID)
		}
	}
	if len(ftsRows) == 2 && ftsRows[0].content != "舆情值班登记手册" {
		t.Errorf("去重应保留最早一行, got %q", ftsRows[0].content)
	}
	var hits int
	if err := handle.QueryRow(
		`SELECT COUNT(*) FROM entries_fts WHERE entries_fts MATCH '"值班登记"'`).Scan(&hits); err != nil {
		t.Fatalf("重建后 trigram MATCH: %v", err)
	}
	if hits != 2 {
		t.Errorf("重建后中文子串应命中 2 行, got %d", hits)
	}

	// 0029：引用回填（多值/空格/脏 token；非上传类字段不产生引用）
	refRows, err := handle.Query(
		`SELECT upload_id, entry_id, field_id FROM entry_upload_refs ORDER BY upload_id`)
	if err != nil {
		t.Fatal(err)
	}
	type refRow struct{ uploadID, entryID, fieldID int64 }
	var refs []refRow
	for refRows.Next() {
		var r refRow
		if err := refRows.Scan(&r.uploadID, &r.entryID, &r.fieldID); err != nil {
			t.Fatal(err)
		}
		refs = append(refs, r)
	}
	refRows.Close()
	want := []refRow{{100, 10, 1}, {101, 10, 1}}
	if len(refs) != len(want) {
		t.Fatalf("引用行 = %+v, want %+v（脏 token 与非上传类字段不应入表）", refs, want)
	}
	for i, w := range want {
		if refs[i] != w {
			t.Errorf("引用行[%d] = %+v, want %+v", i, refs[i], w)
		}
	}
}
