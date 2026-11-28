package fields

import (
	"database/sql"
	"testing"

	"github.com/c1ngular/aiformly/internal/db"
	"github.com/c1ngular/aiformly/migrations"
	_ "modernc.org/sqlite"
)

// TestUniqueSupported 唯一白名单：单值类型支持；多值（逗号拼接）/复合值/值域
// 过小的类型排除；user 仅 multiple=0 支持。
// 名单与类型目录逐一对照（防目录调整后 unique 元数据漏改）。
func TestUniqueSupported(t *testing.T) {
	supported := []string{
		"text", "textarea", "number", "date", "datetime", "select", "url", "email",
		"richtext",
		// 2026-11-29 扩编的单值类型
		"phone", "landline", "idcard", "time", "color",
	}
	for _, code := range supported {
		def, ok := Get(code)
		if !ok {
			t.Fatalf("类型 %s 未注册", code)
		}
		if !UniqueSupportedJSON(def, "{}") {
			t.Errorf("类型 %s 应支持唯一", code)
		}
		if !def.SupportsUnique {
			t.Errorf("类型 %s 的 supports_unique 元数据缺失", code)
		}
	}

	unsupported := []string{
		// 逗号拼接多值
		"multiselect", "image", "video", "audio", "document", "archive",
		// 复合值（start,end）与值域过小（0/1、≤10 档评分）
		"daterange", "timerange", "switch", "rate",
	}
	for _, code := range unsupported {
		def, ok := Get(code)
		if !ok {
			t.Fatalf("类型 %s 未注册", code)
		}
		if UniqueSupportedJSON(def, "{}") {
			t.Errorf("类型 %s 不应支持唯一", code)
		}
		if def.SupportsUnique {
			t.Errorf("类型 %s 的 supports_unique 元数据应为 false", code)
		}
	}

	// user：multiple=0 支持，multiple=1 不支持
	userDef, _ := Get("user")
	if !UniqueSupportedJSON(userDef, `{"multiple":0}`) {
		t.Error("user multiple=0 应支持唯一")
	}
	if !UniqueSupportedJSON(userDef, "{}") {
		t.Error("user 缺省（默认单选）应支持唯一")
	}
	if UniqueSupportedJSON(userDef, `{"multiple":1}`) {
		t.Error("user multiple=1 不应支持唯一")
	}
}

// TestUniqueIndexSQL 索引 DDL 生成：email 加 NOCASE，其余原样；空值豁免；按字段隔离。
func TestUniqueIndexSQL(t *testing.T) {
	got := CreateUniqueIndexSQL(7, "email")
	want := "CREATE UNIQUE INDEX IF NOT EXISTS idx_ev_uniq_7 ON entry_values (value COLLATE NOCASE) WHERE field_id = 7 AND value <> ''"
	if got != want {
		t.Errorf("email 索引 DDL:\n got: %s\nwant: %s", got, want)
	}

	got = CreateUniqueIndexSQL(3, "text")
	want = "CREATE UNIQUE INDEX IF NOT EXISTS idx_ev_uniq_3 ON entry_values (value) WHERE field_id = 3 AND value <> ''"
	if got != want {
		t.Errorf("text 索引 DDL:\n got: %s\nwant: %s", got, want)
	}

	if DropUniqueIndexSQL(9) != "DROP INDEX IF EXISTS idx_ev_uniq_9" {
		t.Errorf("删除 DDL 异常: %s", DropUniqueIndexSQL(9))
	}
}

// TestUniqueIndexEnforced 端到端：全量迁移后按字段唯一索引真实生效——
// 同字段重复值被拒、空值多条放行、不同字段互不影响。
func TestUniqueIndexEnforced(t *testing.T) {
	handle, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer handle.Close()
	if _, err := handle.Exec(`PRAGMA foreign_keys = ON`); err != nil {
		t.Fatal(err)
	}
	if err := db.Migrate(handle, migrations.FS); err != nil {
		t.Fatalf("全量迁移: %v", err)
	}

	if _, err := handle.Exec(`INSERT INTO registry_types (code, name) VALUES ('demo', '示例')`); err != nil {
		t.Fatal(err)
	}
	// entries.created_by/updated_by NOT NULL，先备一个用户
	if _, err := handle.Exec(`
		INSERT INTO users (username, password_hash, display_name, email, phone)
		VALUES ('tester', 'x', '测试', '', '')`); err != nil {
		t.Fatal(err)
	}
	newEntry := func(t *testing.T) int64 {
		t.Helper()
		res, err := handle.Exec(`INSERT INTO entries (registry_type_id, created_by, updated_by)
			VALUES (1, 1, 1)`)
		if err != nil {
			t.Fatal(err)
		}
		id, _ := res.LastInsertId()
		return id
	}
	if _, err := handle.Exec(`
		INSERT INTO fields (registry_type_id, key, name, field_type)
		VALUES (1, 'phone', '手机号', 'text')`); err != nil {
		t.Fatal(err)
	}

	if _, err := handle.Exec(CreateUniqueIndexSQL(1, "text")); err != nil {
		t.Fatalf("创建唯一索引: %v", err)
	}

	e1 := newEntry(t)
	if _, err := handle.Exec(
		`INSERT INTO entry_values (entry_id, field_id, value) VALUES (?, 1, '13800000000')`, e1); err != nil {
		t.Fatalf("首条值写入: %v", err)
	}

	e2 := newEntry(t)
	if _, err := handle.Exec(
		`INSERT INTO entry_values (entry_id, field_id, value) VALUES (?, 1, '13800000000')`, e2); err == nil {
		t.Fatal("同字段重复值应被唯一索引拒绝")
	}

	// 空值豁免：多条空值放行（须落在尚无该字段值的记录上，PK 是 (entry_id, field_id)）
	e3 := newEntry(t)
	for _, id := range []int64{e2, e3} {
		if _, err := handle.Exec(
			`INSERT INTO entry_values (entry_id, field_id, value) VALUES (?, 1, '')`, id); err != nil {
			t.Fatalf("空值应放行: %v", err)
		}
	}

	// 不同字段互不影响
	if _, err := handle.Exec(`
		INSERT INTO fields (registry_type_id, key, name, field_type)
		VALUES (1, 'memo', '备注', 'text')`); err != nil {
		t.Fatal(err)
	}
	if _, err := handle.Exec(
		`INSERT INTO entry_values (entry_id, field_id, value) VALUES (?, 2, '13800000000')`, e2); err != nil {
		t.Fatalf("其他字段同值不应受影响: %v", err)
	}

	// 关闭开关 = 删索引，重复值放行（须落在尚无该字段值的记录上）
	e4 := newEntry(t)
	if _, err := handle.Exec(DropUniqueIndexSQL(1)); err != nil {
		t.Fatal(err)
	}
	if _, err := handle.Exec(
		`INSERT INTO entry_values (entry_id, field_id, value) VALUES (?, 1, '13800000000')`, e4); err != nil {
		t.Fatalf("删除索引后重复值应放行: %v", err)
	}
}

// TestDuplicateValues 查重样例：仅返回重复值且带 LIMIT。
func TestDuplicateValues(t *testing.T) {
	handle, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer handle.Close()
	if err := db.Migrate(handle, migrations.FS); err != nil {
		t.Fatal(err)
	}
	if _, err := handle.Exec(`INSERT INTO registry_types (code, name) VALUES ('demo', '示例')`); err != nil {
		t.Fatal(err)
	}
	if _, err := handle.Exec(`
		INSERT INTO users (username, password_hash, display_name, email, phone)
		VALUES ('tester', 'x', '测试', '', '')`); err != nil {
		t.Fatal(err)
	}
	if _, err := handle.Exec(`
		INSERT INTO fields (registry_type_id, key, name, field_type)
		VALUES (1, 'memo', '备注', 'text')`); err != nil {
		t.Fatal(err)
	}
	// 3 条记录：a 两次、b 一次、空值两次
	seed := []string{"a", "a", "b", "", ""}
	for i, v := range seed {
		if _, err := handle.Exec(`
			INSERT INTO entries (registry_type_id, created_by, updated_by)
			VALUES (1, 1, 1)`); err != nil {
			t.Fatal(err)
		}
		if _, err := handle.Exec(
			`INSERT INTO entry_values (entry_id, field_id, value) VALUES (?, 1, ?)`, i+1, v); err != nil {
			t.Fatal(err)
		}
	}
	dups, err := DuplicateValues(handle, 1, 5)
	if err != nil {
		t.Fatal(err)
	}
	if len(dups) != 1 || dups[0] != "a" {
		t.Errorf("应仅返回重复值 [a]，得到 %v", dups)
	}
	dups, err = DuplicateValues(handle, 1, 0)
	if err != nil || len(dups) != 0 {
		t.Errorf("LIMIT 0 应返回空，得到 %v", dups)
	}
}
