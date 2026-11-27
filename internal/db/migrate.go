package db

import (
	"context"
	"database/sql"
	"fmt"
	"io/fs"
	"strings"
)

// Migrate 顺序执行 fsys 中尚未应用的 *.sql 迁移脚本。
// schema_migrations 由本函数创建并维护，迁移脚本内不要再建该表。
func Migrate(handle *sql.DB, fsys fs.FS) error {
	if _, err := handle.Exec(`CREATE TABLE IF NOT EXISTS schema_migrations (
		version    TEXT PRIMARY KEY,
		applied_at TEXT NOT NULL DEFAULT (datetime('now'))
	)`); err != nil {
		return fmt.Errorf("创建迁移版本表: %w", err)
	}

	applied := make(map[string]bool)
	rows, err := handle.Query(`SELECT version FROM schema_migrations`)
	if err != nil {
		return fmt.Errorf("查询已应用迁移: %w", err)
	}
	for rows.Next() {
		var version string
		if err := rows.Scan(&version); err != nil {
			rows.Close()
			return fmt.Errorf("读取迁移版本: %w", err)
		}
		applied[version] = true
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
		version := strings.TrimSuffix(name, ".sql")
		if applied[version] {
			continue
		}
		if err := applyOne(handle, fsys, name, version); err != nil {
			return fmt.Errorf("应用迁移 %s: %w", version, err)
		}
	}
	return nil
}

func applyOne(handle *sql.DB, fsys fs.FS, name, version string) error {
	script, err := fs.ReadFile(fsys, name)
	if err != nil {
		return fmt.Errorf("读取脚本: %w", err)
	}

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
	if _, err := tx.Exec(`INSERT INTO schema_migrations (version) VALUES (?)`, version); err != nil {
		return err
	}
	return tx.Commit()
}

// SchemaVersion 返回已应用的最新迁移版本（version 即迁移文件名去 .sql，
// 前缀序号保证字典序 = 应用顺序，取 MAX 即最新）。
// 尚无任何迁移时返回空串。
func SchemaVersion(handle *sql.DB) (string, error) {
	var v sql.NullString
	if err := handle.QueryRow(`SELECT MAX(version) FROM schema_migrations`).Scan(&v); err != nil {
		return "", err
	}
	return v.String, nil
}
