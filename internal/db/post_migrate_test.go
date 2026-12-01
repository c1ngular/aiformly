package db

import (
	"database/sql"
	"testing"

	"github.com/c1ngular/aiformly/migrations"
	_ "modernc.org/sqlite"
)

// TestMigrateUniqueConstraints 迁移 0010：fields.unique_flag 列、uploads.stored_name
// 唯一索引、冗余索引 idx_options_option_set_id 删除。
func TestMigrateUniqueConstraints(t *testing.T) {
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

	var colExists int
	if err := handle.QueryRow(
		`SELECT COUNT(*) FROM pragma_table_info('fields') WHERE name = 'unique_flag'`).
		Scan(&colExists); err != nil || colExists != 1 {
		t.Fatalf("fields.unique_flag 列缺失: %v", err)
	}

	var storedNameIdx int
	if err := handle.QueryRow(
		`SELECT COUNT(*) FROM sqlite_master WHERE type = 'index' AND name = 'idx_uploads_stored_name'`).
		Scan(&storedNameIdx); err != nil || storedNameIdx != 1 {
		t.Fatalf("uploads.stored_name 唯一索引缺失: %v", err)
	}
	if _, err := handle.Exec(`
		INSERT INTO uploads (stored_name, original_name, kind) VALUES ('a.png', 'a.png', 'image')`); err != nil {
		t.Fatal(err)
	}
	if _, err := handle.Exec(`
		INSERT INTO uploads (stored_name, original_name, kind) VALUES ('a.png', 'a2.png', 'image')`); err == nil {
		t.Fatal("重复 stored_name 应被唯一索引拒绝")
	}

	var redundantIdx int
	if err := handle.QueryRow(
		`SELECT COUNT(*) FROM sqlite_master WHERE type = 'index' AND name = 'idx_options_option_set_id'`).
		Scan(&redundantIdx); err != nil || redundantIdx != 0 {
		t.Fatalf("冗余索引 idx_options_option_set_id 应已删除: %v", err)
	}

	// 存量行为不变：unique_flag 缺省 0
	if _, err := handle.Exec(`INSERT INTO registry_types (code, name) VALUES ('demo', '示例')`); err != nil {
		t.Fatal(err)
	}
	if _, err := handle.Exec(`
		INSERT INTO fields (registry_type_id, key, name, field_type)
		VALUES (1, 'k', '字段', 'text')`); err != nil {
		t.Fatal(err)
	}
	var flag int
	if err := handle.QueryRow(`SELECT unique_flag FROM fields WHERE id = 1`).Scan(&flag); err != nil || flag != 0 {
		t.Fatalf("unique_flag 应缺省 0: %v (got %d)", err, flag)
	}
}

// TestPostMigrateContactIndexes 已随 fail-open 兜底机制移除而删除：
// 0020 迁移以「存量去重 + 部分唯一索引」保证联系方式唯一性，
// 行为由 TestMigrate0020UniqueUsersContact 覆盖。
