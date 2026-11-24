package db

import (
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

	tx, err := handle.Begin()
	if err != nil {
		return fmt.Errorf("开启事务: %w", err)
	}
	defer tx.Rollback()

	if _, err := tx.Exec(string(script)); err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT INTO schema_migrations (version) VALUES (?)`, version); err != nil {
		return err
	}
	return tx.Commit()
}
