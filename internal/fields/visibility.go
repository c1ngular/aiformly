// 字段显示条件模型：解析/规范化 fields.visibility 列、判断源字段值是否命中。
// 本文件是条件结构的唯一事实来源；引用有效性（源字段存在/类型/选项归属）
// 依赖数据库，由 api 层校验（fields_handler.normalizeVisibility）。
package fields

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"
)

// Visibility 字段显示条件：{"source_field_id": 12, "values": ["opt1"]}。
// 当前字段仅当源字段提交值命中 values 中任一取值时在填报表单中显示；
// 空条件 = 恒显示。单条件、无链式（源字段不得再配置条件）——评估恒为
// 一层，天然无循环。
type Visibility struct {
	SourceFieldID int64    `json:"source_field_id"`
	Values        []string `json:"values"`
}

// maxVisibilityValues 条件取值上限（防御性；实际受源字段选项数约束）。
const maxVisibilityValues = 50

// maxVisibilityValueLen 单个取值长度上限（与选项 value 常规规模对齐）。
const maxVisibilityValueLen = 100

// ParseVisibility 解析 DB 列值（'' 或空白 = 无条件，返回 nil, nil）。
// 严格校验：键集固定（未知键拒绝）、source_field_id 为正、values 非空且
// 无重复空段；取值去除首尾空白后规范化。DB 数据损坏时返回错误。
func ParseVisibility(raw string) (*Visibility, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil, nil
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal([]byte(s), &obj); err != nil {
		return nil, fmt.Errorf("visibility 不是合法 JSON: %w", err)
	}
	for k := range obj {
		if k != "source_field_id" && k != "values" {
			return nil, fmt.Errorf("visibility 含未知键 %q", k)
		}
	}
	var v Visibility
	if r, ok := obj["source_field_id"]; !ok {
		return nil, fmt.Errorf("visibility 缺少 source_field_id")
	} else if err := json.Unmarshal(r, &v.SourceFieldID); err != nil {
		return nil, fmt.Errorf("visibility.source_field_id 须为数字: %w", err)
	}
	if r, ok := obj["values"]; !ok {
		return nil, fmt.Errorf("visibility 缺少 values")
	} else if err := json.Unmarshal(r, &v.Values); err != nil {
		return nil, fmt.Errorf("visibility.values 须为字符串数组: %w", err)
	}
	return normalizeVisibility(&v)
}

// NormalizeVisibility 校验并规范化 API 提交的显示条件（纯结构校验，
// 不含引用有效性）。nil 或全零条件返回 nil（无条件）。
func NormalizeVisibility(v *Visibility) (*Visibility, error) {
	if v == nil || (v.SourceFieldID == 0 && len(v.Values) == 0) {
		return nil, nil
	}
	return normalizeVisibility(v)
}

func normalizeVisibility(v *Visibility) (*Visibility, error) {
	if v.SourceFieldID <= 0 {
		return nil, fmt.Errorf("visibility.source_field_id 须为正整数字段 ID")
	}
	if len(v.Values) == 0 {
		return nil, fmt.Errorf("visibility.values 不能为空")
	}
	if len(v.Values) > maxVisibilityValues {
		return nil, fmt.Errorf("visibility.values 不能超过 %d 项", maxVisibilityValues)
	}
	out := make([]string, 0, len(v.Values))
	seen := make(map[string]bool, len(v.Values))
	for _, val := range v.Values {
		val = strings.TrimSpace(val)
		if val == "" {
			return nil, fmt.Errorf("visibility.values 含空取值")
		}
		if utf8.RuneCountInString(val) > maxVisibilityValueLen {
			return nil, fmt.Errorf("visibility.values 单项不能超过 %d 个字符", maxVisibilityValueLen)
		}
		if seen[val] {
			continue // 去重：重复取值无意义
		}
		seen[val] = true
		out = append(out, val)
	}
	return &Visibility{SourceFieldID: v.SourceFieldID, Values: out}, nil
}

// Matches 判断源字段提交值是否命中条件（多值按逗号拆 token，任一命中即可；
// 与 entry_values 的多值存储口径一致）。nil 条件恒显示。
func (v *Visibility) Matches(sourceValue string) bool {
	if v == nil {
		return true
	}
	for _, tok := range strings.Split(sourceValue, ",") {
		if slices.Contains(v.Values, strings.TrimSpace(tok)) {
			return true
		}
	}
	return false
}
