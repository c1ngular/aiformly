package db

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"io/fs"
	"regexp"
	"strings"
)

// migrationNameRE 迁移文件名格式：4 位零填充序号 + 下划线 + 描述。
// 强制该格式使 version 的字典序 == 应用顺序，SchemaVersion 的 MAX(version)
// 因此可靠（否则 10000_x.sql 会排在 0024 之前）。
var migrationNameRE = regexp.MustCompile(`^\d{4}_[A-Za-z0-9_]+\.sql$`)

// Migrate 顺序执行 fsys 中尚未应用的 *.sql 迁移脚本。
// schema_migrations 由本函数创建并维护，迁移脚本内不要再建该表。
//
// 完整性保护：每条已应用迁移记录脚本内容的 SHA-256。启动时逐条复核，
// 已应用脚本被改动即 fail-fast——否则「改了跑过的迁移」会让各站点 schema
// 静默分叉，而分叉只在某个站点跑出诡异行为时才暴露。
// 历史行（checksum 为 NULL，早于本机制）首次启动时回填，不视为错误。
func Migrate(handle *sql.DB, fsys fs.FS) error {
	if _, err := handle.Exec(`CREATE TABLE IF NOT EXISTS schema_migrations (
		version    TEXT PRIMARY KEY,
		applied_at TEXT NOT NULL DEFAULT (datetime('now')),
		checksum   TEXT
	)`); err != nil {
		return fmt.Errorf("创建迁移版本表: %w", err)
	}
	// 存量库（无 checksum 列）补列；已存在则忽略 duplicate column。
	if _, err := handle.Exec(`ALTER TABLE schema_migrations ADD COLUMN checksum TEXT`); err != nil &&
		!strings.Contains(strings.ToLower(err.Error()), "duplicate column") {
		return fmt.Errorf("补齐迁移版本表 checksum 列: %w", err)
	}

	applied := make(map[string]string) // version → checksum（空串表示未记录）
	rows, err := handle.Query(`SELECT version, COALESCE(checksum, '') FROM schema_migrations`)
	if err != nil {
		return fmt.Errorf("查询已应用迁移: %w", err)
	}
	for rows.Next() {
		var version, sum string
		if err := rows.Scan(&version, &sum); err != nil {
			rows.Close()
			return fmt.Errorf("读取迁移版本: %w", err)
		}
		applied[version] = sum
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()

	entries, err := fs.ReadDir(fsys, ".")
	if err != nil {
		return fmt.Errorf("读取迁移目录: %w", err)
	}
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasSuffix(name, ".sql") {
			continue
		}
		if !migrationNameRE.MatchString(name) {
			return fmt.Errorf("迁移文件名不合规（须为 4 位零填充序号_描述.sql）: %s", name)
		}
		version := strings.TrimSuffix(name, ".sql")
		script, err := fs.ReadFile(fsys, name)
		if err != nil {
			return fmt.Errorf("读取迁移脚本 %s: %w", name, err)
		}
		sum := checksumOf(script)

		if recorded, ok := applied[version]; ok {
			switch {
			case recorded == "":
				// 历史行：回填 checksum，不视为篡改。
				if _, err := handle.Exec(
					`UPDATE schema_migrations SET checksum = ? WHERE version = ?`, sum, version); err != nil {
					return fmt.Errorf("回填迁移 %s 校验和: %w", version, err)
				}
			case recorded != sum:
				return fmt.Errorf("迁移 %s 内容与已应用版本不一致（校验和 %s ≠ %s）——"+
					"已应用的迁移不可修改，请新增迁移修正", version, recorded, sum)
			}
			continue
		}
		if err := applyOne(handle, script, version, sum); err != nil {
			return fmt.Errorf("应用迁移 %s: %w", version, err)
		}
	}
	return nil
}

// checksumOf 脚本内容的 SHA-256（十六进制）。
func checksumOf(script []byte) string {
	sum := sha256.Sum256(script)
	return hex.EncodeToString(sum[:])
}

func applyOne(handle *sql.DB, script []byte, version, sum string) error {
	// 脚本可能重建表（DROP 被 FK 引用的表），需在事务外临时关闭外键。
	// PRAGMA foreign_keys 在事务内是 no-op，且只对当前连接生效，
	// 因此固定走单连接执行；结束后恢复外键并做完整性自检。
	conn, err := handle.Conn(context.Background())
	if err != nil {
		return fmt.Errorf("获取连接: %w", err)
	}
	defer conn.Close()

	if _, err := conn.ExecContext(context.Background(), `PRAGMA foreign_keys = OFF`); err != nil {
		return fmt.Errorf("关闭外键: %w", err)
	}
	defer func() {
		_, _ = conn.ExecContext(context.Background(), `PRAGMA foreign_keys = ON`)
	}()

	tx, err := conn.BeginTx(context.Background(), nil)
	if err != nil {
		return fmt.Errorf("开启事务: %w", err)
	}
	defer tx.Rollback()

	if _, err := tx.Exec(string(script)); err != nil {
		return err
	}
	// 提交前自检外键一致性，避免重建表破坏引用
	rows, err := tx.Query(`PRAGMA foreign_key_check`)
	if err != nil {
		return fmt.Errorf("外键自检: %w", err)
	}
	hasViolation := rows.Next()
	if err := rows.Close(); err != nil {
		return fmt.Errorf("外键自检: %w", err)
	}
	if hasViolation {
		return fmt.Errorf("外键自检发现不一致数据")
	}
	if _, err := tx.Exec(
		`INSERT INTO schema_migrations (version, checksum) VALUES (?, ?)`, version, sum); err != nil {
		return err
	}
	return tx.Commit()
}

// SchemaVersion 返回已应用的最新迁移版本（version 即迁移文件名去 .sql）。
// 文件名格式由 migrationNameRE 强制为 4 位零填充序号，字典序即应用顺序，
// 取 MAX 即最新。尚无任何迁移时返回空串。
func SchemaVersion(handle *sql.DB) (string, error) {
	var v sql.NullString
	if err := handle.QueryRow(`SELECT MAX(version) FROM schema_migrations`).Scan(&v); err != nil {
		return "", err
	}
	return v.String, nil
}
