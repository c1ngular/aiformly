package fields

import (
	"database/sql"
	"fmt"
	"strconv"
	"strings"
)

// FieldRef 值校验上下文：字段类型 + 已规范化的 config + 选项集引用。
type FieldRef struct {
	FieldType   string
	Config      string // 规范化后的 config JSON；空串按 schema 默认值
	OptionSetID *int64 // select/multiselect 必填
}

// ValidateValueFull 完整值校验：纯格式（ValidateValue）+ 引用有效性查库
// （select/multiselect ∈ 选项集启用项、user id 存在、upload id 存在且 kind 匹配）。
// required 的空值语义由调用方先行处理。
func ValidateValueFull(handle *sql.DB, ref FieldRef, value string) error {
	def, ok := Get(ref.FieldType)
	if !ok {
		return fmt.Errorf("不支持的字段类型: %s", ref.FieldType)
	}
	cfg, err := ParseConfig(def, ref.Config)
	if err != nil {
		return err
	}
	if def.validate != nil {
		if err := def.validate(value, cfg); err != nil {
			return err
		}
	}

	switch {
	case def.Code == "select":
		if ref.OptionSetID == nil {
			return fmt.Errorf("字段未关联选项集")
		}
		allowed, err := enabledOptionValues(handle, *ref.OptionSetID)
		if err != nil {
			return fmt.Errorf("校验选项值失败: %w", err)
		}
		if !allowed[value] {
			return fmt.Errorf("值 %q 不在选项集中", value)
		}
	case def.Code == "multiselect":
		if ref.OptionSetID == nil {
			return fmt.Errorf("字段未关联选项集")
		}
		allowed, err := enabledOptionValues(handle, *ref.OptionSetID)
		if err != nil {
			return fmt.Errorf("校验选项值失败: %w", err)
		}
		parts, _ := valueParts(value) // 重复/空段已由 def.validate 保证
		for _, p := range parts {
			if !allowed[p] {
				return fmt.Errorf("值 %q 不在选项集中", p)
			}
		}
	case def.Code == "user":
		parts, _ := idParts(value)
		if err := usersExist(handle, parts); err != nil {
			return err
		}
	case def.isUpload():
		parts, _ := idParts(value)
		// 字段级单文件上限：对照 uploads.size 强制（上传接口先于字段提交，
		// 全局类别上限在 /api/uploads 把关，字段级上限在此把关）
		maxBytes := int64(0)
		if mb, ok := cfg["max_size_mb"].(float64); ok && mb > 0 {
			maxBytes = int64(mb) << 20
		}
		if err := uploadsExist(handle, def.UploadKind(), maxBytes, parts); err != nil {
			return err
		}
	}
	return nil
}

func enabledOptionValues(handle *sql.DB, optionSetID int64) (map[string]bool, error) {
	rows, err := handle.Query(
		`SELECT value FROM options WHERE option_set_id = ? AND enabled = 1`, optionSetID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	allowed := map[string]bool{}
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			return nil, err
		}
		allowed[v] = true
	}
	return allowed, rows.Err()
}

func usersExist(handle *sql.DB, ids []string) error {
	placeholders := strings.Repeat("?,", len(ids))
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	var n int
	err := handle.QueryRow(
		`SELECT COUNT(*) FROM users WHERE id IN (`+placeholders[:len(placeholders)-1]+`)`,
		args...).Scan(&n)
	if err != nil {
		return fmt.Errorf("校验用户失败: %w", err)
	}
	if n != len(ids) {
		return fmt.Errorf("包含不存在的用户")
	}
	return nil
}

func uploadsExist(handle *sql.DB, kind string, maxBytes int64, ids []string) error {
	placeholders := strings.Repeat("?,", len(ids))
	args := make([]any, 0, len(ids)+1)
	for _, id := range ids {
		args = append(args, id)
	}
	rows, err := handle.Query(
		`SELECT id, kind, size FROM uploads WHERE id IN (`+placeholders[:len(placeholders)-1]+`)`,
		args...)
	if err != nil {
		return fmt.Errorf("校验上传文件失败: %w", err)
	}
	defer rows.Close()
	type uploadRow struct {
		kind string
		size int64
	}
	uploads := map[int64]uploadRow{}
	for rows.Next() {
		var id int64
		var u uploadRow
		if err := rows.Scan(&id, &u.kind, &u.size); err != nil {
			return fmt.Errorf("校验上传文件失败: %w", err)
		}
		uploads[id] = u
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("校验上传文件失败: %w", err)
	}
	if len(uploads) != len(ids) {
		return fmt.Errorf("包含不存在或无效的上传文件")
	}
	for _, id := range ids {
		idNum, err := strconv.ParseInt(id, 10, 64)
		if err != nil || uploads[idNum].kind != kind {
			return fmt.Errorf("文件 id %s 的类型与字段不符", id)
		}
		// maxBytes<=0 视为不限制（config 异常时兜底，不误伤存量值）
		if maxBytes > 0 && uploads[idNum].size > maxBytes {
			return fmt.Errorf("文件 %s 超过字段单文件上限（%d MB）", id, maxBytes>>20)
		}
	}
	return nil
}
