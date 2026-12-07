package db

import (
	"database/sql"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/c1ngular/aiformly/migrations"

	_ "modernc.org/sqlite"
)

// copyMigrationsFS 复制真实迁移目录为 fstest.MapFS，便于构造「已应用后被改动」的
// 场景（不触碰仓库里的真实迁移文件）。
func copyMigrationsFS(t *testing.T) fstest.MapFS {
	t.Helper()
	entries, err := migrations.FS.ReadDir(".")
	if err != nil {
		t.Fatalf("读取迁移目录: %v", err)
	}
	out := fstest.MapFS{}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		b, err := migrations.FS.ReadFile(e.Name())
		if err != nil {
			t.Fatalf("读取 %s: %v", e.Name(), err)
		}
		out[e.Name()] = &fstest.MapFile{Data: b}
	}
	return out
}

// TestMigrateChecksumDetectsTampering 已应用的迁移被改动后必须 fail-fast。
//
// 没有校验和时，「改了跑过的迁移」会让各站点 schema 静默分叉，而分叉只在某个
// 站点跑出诡异行为时才暴露——这是多站点交付里最难排查的一类问题。
func TestMigrateChecksumDetectsTampering(t *testing.T) {
	fsys := copyMigrationsFS(t)
	handle, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("打开内存库: %v", err)
	}
	t.Cleanup(func() { handle.Close() })

	if err := Migrate(handle, fsys); err != nil {
		t.Fatalf("首次迁移: %v", err)
	}
	// 重复执行幂等
	if err := Migrate(handle, fsys); err != nil {
		t.Fatalf("重复迁移应幂等: %v", err)
	}

	// 篡改一条已应用的迁移（追加一条注释，语义不变但字节变了）
	const target = "0001_init.sql"
	orig := fsys[target].Data
	fsys[target] = &fstest.MapFile{Data: append(append([]byte{}, orig...), []byte("\n-- tampered\n")...)}

	err = Migrate(handle, fsys)
	if err == nil {
		t.Fatal("已应用迁移被改动后应报错，实际成功——校验和未生效")
	}
	if !strings.Contains(err.Error(), "内容与已应用版本不一致") {
		t.Errorf("错误信息应指明校验和不一致, got: %v", err)
	}
}

// TestMigrateBackfillsLegacyChecksum 历史行（checksum 为 NULL）首次启动回填，
// 不视为篡改——否则存量库升级即无法启动。
func TestMigrateBackfillsLegacyChecksum(t *testing.T) {
	fsys := copyMigrationsFS(t)
	handle, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("打开内存库: %v", err)
	}
	t.Cleanup(func() { handle.Close() })

	if err := Migrate(handle, fsys); err != nil {
		t.Fatalf("首次迁移: %v", err)
	}
	// 模拟早于校验和机制的历史库：清空 checksum
	if _, err := handle.Exec(`UPDATE schema_migrations SET checksum = NULL`); err != nil {
		t.Fatalf("清空 checksum: %v", err)
	}

	if err := Migrate(handle, fsys); err != nil {
		t.Fatalf("历史行应回填而非报错: %v", err)
	}
	var nulls int
	if err := handle.QueryRow(
		`SELECT COUNT(*) FROM schema_migrations WHERE checksum IS NULL OR checksum = ''`).Scan(&nulls); err != nil {
		t.Fatalf("统计空 checksum: %v", err)
	}
	if nulls != 0 {
		t.Errorf("回填后仍有 %d 条空 checksum", nulls)
	}
}

// TestMigrateRejectsBadFilename 文件名不合规必须拒绝：4 位零填充序号是
// SchemaVersion 依赖「字典序 == 应用顺序」的前提。
func TestMigrateRejectsBadFilename(t *testing.T) {
	fsys := fstest.MapFS{
		"10000_too_big.sql": &fstest.MapFile{Data: []byte(`SELECT 1;`)},
	}
	handle, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("打开内存库: %v", err)
	}
	t.Cleanup(func() { handle.Close() })

	if err := Migrate(handle, fsys); err == nil {
		t.Fatal("5 位序号的迁移文件名应被拒绝（会破坏字典序 == 应用顺序）")
	}
}
