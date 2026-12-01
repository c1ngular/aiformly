package db

import (
	"database/sql"
	"testing"
	"testing/fstest"

	"github.com/c1ngular/aiformly/migrations"
	_ "modernc.org/sqlite"
)

// TestMigrateIdempotentAndSchemaVersion 验证 Migrate 重复执行幂等、
// SchemaVersion 随迁移推进且取最新版本。
func TestMigrateIdempotentAndSchemaVersion(t *testing.T) {
	handle, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer handle.Close()

	// 迁移前无版本表，SchemaVersion 应报错而非误返回空串。
	if _, err := SchemaVersion(handle); err == nil {
		t.Error("schema_migrations 不存在时 SchemaVersion 应报错")
	}

	if err := Migrate(handle, migrations.FS); err != nil {
		t.Fatalf("全量迁移: %v", err)
	}
	v1, err := SchemaVersion(handle)
	if err != nil {
		t.Fatal(err)
	}
	if v1 != "0019_view_scope_matrix" {
		t.Fatalf("最新版本应为 0019_view_scope_matrix, got %q", v1)
	}
	var applied1 int
	if err := handle.QueryRow(`SELECT COUNT(*) FROM schema_migrations`).Scan(&applied1); err != nil {
		t.Fatal(err)
	}

	// 重复执行必须幂等：不报错、版本与记录数不变。
	if err := Migrate(handle, migrations.FS); err != nil {
		t.Fatalf("重复迁移应幂等: %v", err)
	}
	if v2, _ := SchemaVersion(handle); v2 != v1 {
		t.Errorf("重复迁移后版本应不变, got %q want %q", v2, v1)
	}
	var applied2 int
	if err := handle.QueryRow(`SELECT COUNT(*) FROM schema_migrations`).Scan(&applied2); err != nil {
		t.Fatal(err)
	}
	if applied2 != applied1 {
		t.Errorf("重复迁移不应新增版本记录: %d -> %d", applied1, applied2)
	}

	// 空脚本目录是无操作（覆盖无 .sql 文件的分支）。
	if err := Migrate(handle, fstest.MapFS{}); err != nil {
		t.Fatalf("空目录迁移应无操作: %v", err)
	}
}

// TestSchemaVersionEmpty 验证零迁移场景返回空串。
func TestSchemaVersionEmpty(t *testing.T) {
	handle, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer handle.Close()
	if err := Migrate(handle, fstest.MapFS{}); err != nil {
		t.Fatal(err)
	}
	if v, err := SchemaVersion(handle); err != nil || v != "" {
		t.Errorf("无迁移时 SchemaVersion 应为空串, got %q (err=%v)", v, err)
	}
}

// TestMigrateBadScript 验证迁移脚本执行失败时中止且不记录版本（事务回滚）。
func TestMigrateBadScript(t *testing.T) {
	handle, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer handle.Close()
	broken := fstest.MapFS{
		"0001_broken.sql": &fstest.MapFile{Data: []byte(`INSERT INTO missing_table (a) VALUES (1)`)},
	}
	if err := Migrate(handle, broken); err == nil {
		t.Error("坏脚本应报错")
	}
	var n int
	if err := handle.QueryRow(`SELECT COUNT(*) FROM schema_migrations`).Scan(&n); err != nil || n != 0 {
		t.Errorf("失败迁移不应记录版本: %d (%v)", n, err)
	}
}
