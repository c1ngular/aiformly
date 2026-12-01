// Package settings 提供运行时可变的系统设置（存储于 settings 表，
// 系统管理员经 API 在线修改，无需重启）。
// 与 app.yaml 的边界：需要重启生效的静态配置放 yaml；
// 管理员可在线调整的行为开关放这里。
package settings

import (
	"database/sql"
	"fmt"
	"strconv"
	"time"
)

// 已知设置键与取值。
const (
	// KeyFirstDayOfWeek 日期选择器周起始日：0=周日，1=周一（缺省 1）。
	KeyFirstDayOfWeek = "first_day_of_week"
	// KeyBackupRetentionDays 数据库备份保留天数（正整数；未设置回落 yaml/内置默认）。
	KeyBackupRetentionDays = "backup_retention_days"
	// KeyBackupIntervalHours 自动备份间隔小时数（正整数；未设置回落 yaml/内置默认）。
	KeyBackupIntervalHours = "backup_interval_hours"
)

// Get 读取设置值；键不存在时返回 def。
func Get(handle *sql.DB, key, def string) (string, error) {
	var v string
	err := handle.QueryRow(`SELECT value FROM settings WHERE key = ?`, key).Scan(&v)
	if err == sql.ErrNoRows {
		return def, nil
	}
	if err != nil {
		return "", fmt.Errorf("读取设置 %s: %w", key, err)
	}
	return v, nil
}

// Set 写入（upsert）设置值。
func Set(handle *sql.DB, key, value string) error {
	_, err := handle.Exec(`
		INSERT INTO settings (key, value) VALUES (?, ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value,
		                       updated_at = datetime('now')`,
		key, value)
	if err != nil {
		return fmt.Errorf("写入设置 %s: %w", key, err)
	}
	return nil
}

// Delete 删除设置（恢复回落默认值）；键不存在时不报错。
func Delete(handle *sql.DB, key string) error {
	_, err := handle.Exec(`DELETE FROM settings WHERE key = ?`, key)
	if err != nil {
		return fmt.Errorf("删除设置 %s: %w", key, err)
	}
	return nil
}

// FirstDayOfWeek 返回日期选择器周起始日（0=周日，1=周一，缺省 1；
// 值非法或读取失败时回退 1，保证行为可预期）。
func FirstDayOfWeek(handle *sql.DB) int {
	v, err := Get(handle, KeyFirstDayOfWeek, "1")
	if err != nil || (v != "0" && v != "1") {
		return 1
	}
	if v == "0" {
		return 0
	}
	return 1
}

// BackupRetentionDays 返回备份保留天数：settings 值（正整数）优先，
// 未设置/非法/读取失败回落 base（yaml 值，≤0 时由调用方再兜内置默认）。
func BackupRetentionDays(handle *sql.DB, base int) int {
	v, err := Get(handle, KeyBackupRetentionDays, "")
	if err != nil {
		return base
	}
	if n, perr := strconv.Atoi(v); perr == nil && n > 0 {
		return n
	}
	return base
}

// BackupInterval 返回自动备份间隔：settings 值（正整数小时）优先，
// 未设置/非法/读取失败回落 base（yaml 值，≤0 时由调用方再兜内置默认）。
func BackupInterval(handle *sql.DB, base time.Duration) time.Duration {
	v, err := Get(handle, KeyBackupIntervalHours, "")
	if err != nil {
		return base
	}
	if n, perr := strconv.Atoi(v); perr == nil && n > 0 {
		return time.Duration(n) * time.Hour
	}
	return base
}
