package db

import (
	"database/sql"
	"testing"

	"gitea.f.lijiang.cn/ushow/dutymgr/migrations"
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

	if _, err := handle.Exec(`INSERT INTO registry_types (code, name) VALUES ('duty', '值班')`); err != nil {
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
		VALUES (1, 'owner', '值班人', 'user', '{"multiple":1}')`); err != nil {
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
}
