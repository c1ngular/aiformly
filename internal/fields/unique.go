// 字段级唯一约束：白名单判定 + 按字段唯一索引 DDL。
// 设计见 docs/unique_constraint_design.md：
// 用户选语义（开关），代码管机制（索引生命周期），数据库做保证（UNIQUE INDEX）。
package fields

import (
	"database/sql"
	"fmt"
)

// UniqueSupported 判断字段类型（含 config）是否支持唯一开关。
// 判据：单值类型才可唯一；逗号拼接的多值类型一律排除。
// user 类型仅单选（multiple=0）支持。cfg 为已规范化 config（可空，按 schema 默认值）。
func UniqueSupported(def *FieldTypeDef, cfg map[string]any) bool {
	if def == nil || !def.SupportsUnique {
		return false
	}
	if def.Code == "user" {
		multiple, _ := asFloat(cfg["multiple"])
		return multiple == 0
	}
	return true
}

// UniqueSupportedJSON 便捷封装：config 为已规范化 JSON 串（空串按 schema 默认值）。
func UniqueSupportedJSON(def *FieldTypeDef, configJSON string) bool {
	cfg, err := ParseConfig(def, configJSON)
	if err != nil {
		return false
	}
	return UniqueSupported(def, cfg)
}

// UniqueIndexName 字段值唯一索引名：固定前缀 + 字段 id，可重放、可清理。
func UniqueIndexName(fieldID int64) string {
	return fmt.Sprintf("idx_ev_uniq_%d", fieldID)
}

// CreateUniqueIndexSQL 生成 entry_values 按字段的部分唯一索引 DDL。
// email 类型 COLLATE NOCASE（A@x.com 与 a@x.com 视为同一值）；
// 空值豁免：非必填字段允许多条空值。
func CreateUniqueIndexSQL(fieldID int64, code string) string {
	collate := ""
	if code == "email" {
		collate = " COLLATE NOCASE"
	}
	return fmt.Sprintf(
		"CREATE UNIQUE INDEX IF NOT EXISTS %[1]s ON entry_values (value%[2]s) WHERE field_id = %[3]d AND value <> ''",
		UniqueIndexName(fieldID), collate, fieldID)
}

// DropUniqueIndexSQL 生成删除字段唯一索引的 DDL。
func DropUniqueIndexSQL(fieldID int64) string {
	return fmt.Sprintf("DROP INDEX IF EXISTS %s", UniqueIndexName(fieldID))
}

// DuplicateValues 查询字段在填报数据中的重复值样例（最多 limit 条），供开启
// 唯一开关时的 409 提示。无重复返回空切片。
func DuplicateValues(handle queryRower, fieldID int64, limit int) ([]string, error) {
	rows, err := handle.Query(
		`SELECT value FROM entry_values WHERE field_id = ? AND value <> ''
		 GROUP BY value HAVING COUNT(*) > 1 LIMIT ?`, fieldID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var values []string
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			return nil, err
		}
		values = append(values, v)
	}
	return values, rows.Err()
}

// queryRower DuplicateValues 所需的最小查询接口（便于测试桩替换）。
type queryRower interface {
	Query(query string, args ...any) (*sql.Rows, error)
}
