package db

import (
	"database/sql"
	"io/fs"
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
	if v1 != "0026_custom_roles_and_archive" {
		t.Fatalf("最新版本应为 0026_custom_roles_and_archive, got %q", v1)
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

// TestMigrate0020UniqueUsersContact 验证 0020：users 邮箱/手机号存量去重
// 与部分唯一索引（NOCASE 邮箱、留空不参与唯一性）。
func TestMigrate0020UniqueUsersContact(t *testing.T) {
	handle, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer handle.Close()

	// 阶段一：只迁移 0020 之前的脚本（模拟升级前时点），
	// 灌入存量脏数据：2/3 与 1 同邮箱（大小写不同）、2 与 1 同手机号。
	pre0020, err := fsBefore(migrations.FS, "0020")
	if err != nil {
		t.Fatal(err)
	}
	if err := Migrate(handle, pre0020); err != nil {
		t.Fatalf("迁移至 0019: %v", err)
	}
	if _, err := handle.Exec(`INSERT INTO users (id, username, password_hash, role, email, phone) VALUES
		(1, 'a', 'x', 'normal', 'dup@x.com', '13800000001'),
		(2, 'b', 'x', 'normal', 'DUP@X.com', '13800000001'),
		(3, 'c', 'x', 'normal', 'dup@x.com', '13800000002'),
		(4, 'd', 'x', 'normal', '', '')`); err != nil {
		t.Fatalf("预置脏数据: %v", err)
	}

	// 阶段二：应用全量迁移（含 0020）。
	if err := Migrate(handle, migrations.FS); err != nil {
		t.Fatalf("应用 0020: %v", err)
	}

	// 去重：同邮箱（NOCASE）与同手机号仅保留最早账号，其余置空；
	// 用户 3 手机号本就唯一，仅邮箱被去重。
	want := map[int64][2]string{
		1: {"dup@x.com", "13800000001"},
		2: {"", ""},
		3: {"", "13800000002"},
		4: {"", ""},
	}
	for id, wantEP := range want {
		var email, phone string
		if err := handle.QueryRow(`SELECT email, phone FROM users WHERE id = ?`, id).Scan(&email, &phone); err != nil {
			t.Fatalf("读取用户 %d: %v", id, err)
		}
		if email != wantEP[0] || phone != wantEP[1] {
			t.Errorf("用户 %d = (%q,%q), want (%q,%q)", id, email, phone, wantEP[0], wantEP[1])
		}
	}

	// 唯一性：完整邮箱/手机号冲突报错；大小写不同也算冲突；留空不受限。
	for _, s := range []string{
		`INSERT INTO users (username, password_hash, role, email, phone) VALUES ('u1', 'x', 'normal', 'dup@x.com', '13800000009')`,
		`INSERT INTO users (username, password_hash, role, email, phone) VALUES ('u2', 'x', 'normal', 'DUP@x.com', '13800000009')`,
		`INSERT INTO users (username, password_hash, role, email, phone) VALUES ('u3', 'x', 'normal', 'free@x.com', '13800000001')`,
	} {
		if _, err := handle.Exec(s); err == nil {
			t.Errorf("应触发唯一约束: %s", s)
		}
	}
	if _, err := handle.Exec(`INSERT INTO users (username, password_hash, role, email, phone) VALUES ('u4', 'x', 'normal', '', '13800000010'),
	                                                                                 ('u5', 'x', 'normal', '', '13800000011')`); err != nil {
		t.Errorf("留空邮箱的多用户应放行: %v", err)
	}
}

// fsSub 返回 fsys 中去掉指定文件后的副本（测试模拟「0020 之前的时点」）。
// fsBefore 复制迁移目录但只保留版本号小于 fromVersion 的脚本，
// 用于模拟「升级到 fromVersion 之前」的时点。
// 按版本前缀截断而非排除单个文件：后续迁移若也重建 users/建唯一索引
// （如 0026），必须一并排除，否则预置脏数据会撞上已存在的唯一约束。
func fsBefore(fsys fs.FS, fromVersion string) (fs.FS, error) {
	out := fstest.MapFS{}
	entries, err := fs.ReadDir(fsys, ".")
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		if e.IsDir() || e.Name() >= fromVersion {
			continue
		}
		data, err := fs.ReadFile(fsys, e.Name())
		if err != nil {
			return nil, err
		}
		out[e.Name()] = &fstest.MapFile{Data: data}
	}
	return out, nil
}
