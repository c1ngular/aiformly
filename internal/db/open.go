// Package db 负责 SQLite 连接管理与迁移执行。
package db

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"

	"github.com/c1ngular/aiformly/internal/config"
)

// 连接池上限：SQLite 是单写多读（WAL），写冲突由 busy_timeout 排队、读并发靠 WAL，
// 连接数无界增长只会耗尽内存与文件句柄。MaxOpenConns 取 32 作为硬顶（内部系统
// 并发远低于此，正常不会被卡住）；空闲连接与生命周期另行收敛，避免长跑后堆积。
const (
	maxOpenConns    = 32
	maxIdleConns    = 8
	connMaxLifetime = 30 * time.Minute
)

// Open 按配置打开 SQLite 连接。
// busy_timeout / journal_mode / foreign_keys / synchronous 通过 DSN 参数设置，
// 保证连接池中每个新连接都自动生效。
func Open(cfg config.DatabaseConfig) (*sql.DB, error) {
	if err := os.MkdirAll(filepath.Dir(cfg.Path), 0o750); err != nil {
		return nil, fmt.Errorf("创建数据库目录: %w", err)
	}

	// synchronous=NORMAL 是 WAL 模式的标准搭配：崩溃安全语义不变
	// （WAL 保证不损坏，NORMAL 仅在 OS 级断电时可能丢最近事务），写吞吐显著提升。
	// 非 WAL 模式维持 SQLite 默认 FULL。
	synchronous := "FULL"
	if strings.EqualFold(cfg.JournalMode, "WAL") {
		synchronous = "NORMAL"
	}

	dsn := fmt.Sprintf(
		"file:%s?_pragma=busy_timeout(%d)&_pragma=journal_mode(%s)&_pragma=foreign_keys(%d)&_pragma=synchronous(%s)",
		cfg.Path, cfg.BusyTimeout.Milliseconds(), cfg.JournalMode, boolToInt(cfg.ForeignKeys), synchronous)

	handle, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("打开数据库: %w", err)
	}
	handle.SetMaxOpenConns(maxOpenConns)
	handle.SetMaxIdleConns(maxIdleConns)
	handle.SetConnMaxLifetime(connMaxLifetime)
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
