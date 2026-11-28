package db

import (
	"database/sql"
	"io/fs"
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
