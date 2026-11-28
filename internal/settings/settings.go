// Package settings 提供运行时可变的系统设置（存储于 settings 表，
// 超级管理员经 API 在线修改，无需重启）。
// 与 app.yaml 的边界：需要重启生效的静态配置放 yaml；
// 管理员可在线调整的行为开关放这里。
package settings

import (
	"database/sql"
	"fmt"
)

// 已知设置键与取值。
const (
	// KeyEntriesVisibility 信息数据可见性：
	// all（缺省）= 登录用户可查看全部信息记录；
	// own = 普通用户仅可查看/导出本人创建的记录（管理员不受限）。
	// 编辑/删除权限不受此开关影响（始终仅本人或管理员）。
	KeyEntriesVisibility = "entries_visibility"

	VisibilityAll = "all"
	VisibilityOwn = "own"

	// KeyFirstDayOfWeek 日期选择器周起始日：0=周日，1=周一（缺省 1）。
	KeyFirstDayOfWeek = "first_day_of_week"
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

// EntriesVisibility 返回当前信息数据可见性（缺省 all；
// 值非法或读取失败时同样回退 all，保证行为可预期）。
func EntriesVisibility(handle *sql.DB) string {
	v, err := Get(handle, KeyEntriesVisibility, VisibilityAll)
	if err != nil || (v != VisibilityAll && v != VisibilityOwn) {
		return VisibilityAll
	}
	return v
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
