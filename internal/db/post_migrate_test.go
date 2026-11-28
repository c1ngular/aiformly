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

// TestPostMigrateContactIndexes users.email/phone 唯一索引 fail-open：
// 干净库创建成功；存量重复时跳过不阻断；清理后重启补建。
func TestPostMigrateContactIndexes(t *testing.T) {
	newDB := func(t *testing.T) *sql.DB {
		t.Helper()
		handle, err := sql.Open("sqlite", ":memory:")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { handle.Close() })
		if err := Migrate(handle, migrations.FS); err != nil {
			t.Fatal(err)
		}
		return handle
	}
	indexExists := func(t *testing.T, handle *sql.DB, name string) bool {
		t.Helper()
		var n int
		if err := handle.QueryRow(
			`SELECT COUNT(*) FROM sqlite_master WHERE type = 'index' AND name = ?`, name).
			Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n == 1
	}
	seedUser := func(t *testing.T, handle *sql.DB, username, email, phone string) {
		t.Helper()
		if _, err := handle.Exec(
			`INSERT INTO users (username, password_hash, display_name, email, phone)
			 VALUES (?, 'x', '用户', ?, ?)`, username, email, phone); err != nil {
			t.Fatal(err)
		}
	}

	// 干净库：索引创建成功
	handle := newDB(t)
	PostMigrate(handle)
	if !indexExists(t, handle, "idx_users_email") || !indexExists(t, handle, "idx_users_phone") {
		t.Fatal("干净库应创建联系方式唯一索引")
	}
	// 唯一性实际生效（email 大小写不敏感）
	seedUser(t, handle, "u1", "a@x.com", "13800000001")
	if _, err := handle.Exec(
		`INSERT INTO users (username, password_hash, display_name, email, phone)
		 VALUES ('u2', 'x', '用户', 'A@X.COM', '13800000002')`); err == nil {
		t.Fatal("大小写不同的重复邮箱应被拒绝")
	}
	if _, err := handle.Exec(
		`INSERT INTO users (username, password_hash, display_name, email, phone)
		 VALUES ('u3', 'x', '用户', '', '')`); err != nil {
		t.Fatalf("空邮箱/手机号应放行: %v", err)
	}

	// 存量重复：跳过建索引，应用照常启动（fail-open）
	handle2 := newDB(t)
	seedUser(t, handle2, "u1", "dup@x.com", "")
	seedUser(t, handle2, "u2", "DUP@x.com", "")
	PostMigrate(handle2)
	if indexExists(t, handle2, "idx_users_email") {
		t.Fatal("存在重复邮箱时不应创建邮箱唯一索引")
	}
	if !indexExists(t, handle2, "idx_users_phone") {
		t.Fatal("手机号无重复应正常创建唯一索引")
	}
	// 清理重复后重跑（下次重启语义）→ 补建成功
	if _, err := handle2.Exec(`DELETE FROM users WHERE username = 'u2'`); err != nil {
		t.Fatal(err)
	}
	PostMigrate(handle2)
	if !indexExists(t, handle2, "idx_users_email") {
		t.Fatal("清理后重跑应补建邮箱唯一索引")
	}
}
