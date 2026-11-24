// Package db 负责 SQLite 连接管理与迁移执行。
package db

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"

	_ "modernc.org/sqlite"

	"gitea.f.lijiang.cn/ushow/dutymgr/internal/config"
)

// Open 按配置打开 SQLite 连接。
// busy_timeout / journal_mode / foreign_keys 通过 DSN 参数设置，
// 保证连接池中每个新连接都自动生效。
func Open(cfg config.DatabaseConfig) (*sql.DB, error) {
	if err := os.MkdirAll(filepath.Dir(cfg.Path), 0o750); err != nil {
		return nil, fmt.Errorf("创建数据库目录: %w", err)
	}

	dsn := fmt.Sprintf("file:%s?_pragma=busy_timeout(%d)&_pragma=journal_mode(%s)&_pragma=foreign_keys(%d)",
		cfg.Path, cfg.BusyTimeout.Milliseconds(), cfg.JournalMode, boolToInt(cfg.ForeignKeys))

	handle, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("打开数据库: %w", err)
	}
	if err := handle.Ping(); err != nil {
		handle.Close()
		return nil, fmt.Errorf("连接数据库: %w", err)
	}
	return handle, nil
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
