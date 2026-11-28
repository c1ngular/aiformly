// Package fields 定义字段类型注册表：类型清单、配置 schema、值校验。
// 本包是字段类型的唯一事实来源；新增类型在此注册即可，无需数据库迁移。
// DB 层不枚举合法类型（迁移 0002 已去掉 CHECK 约束），由本包统一校验。
package fields

import (
	"encoding/json"
	"fmt"
	"net/mail"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// ConfigParam 配置项 schema：既用于服务端校验/规范化 fields.config，
// 也由 GET /api/field-types 输出，供前端动态渲染"字段配置"表单。
type ConfigParam struct {
	Key     string   `json:"key"`
	Type    string   `json:"type"`              // number / string
	Label   string   `json:"label"`             // 前端表单标签
	Control string   `json:"control,omitempty"` // 控件提示：switch（缺省按 Type 推导）
	Min     *float64 `json:"min,omitempty"`     // number：取值下限；string：无意义
	Max     *float64 `json:"max,omitempty"`     // number：取值上限；string：最大长度
	Default any      `json:"default,omitempty"`
}

// FieldTypeDef 字段类型定义。
type FieldTypeDef struct {
	Code           string        `json:"code"`
	Name           string        `json:"name"`    // 显示名（单行文本）
	Storage        string        `json:"storage"` // text / number / date / html / file / user
	NeedsOptionSet bool          `json:"needs_option_set"`
	SupportsUnique bool          `json:"supports_unique"` // 单值类型才支持唯一开关（user 另需 multiple=0）
	ConfigSchema   []ConfigParam `json:"config_schema"`
	validate       func(value string, cfg map[string]any) error
}

// UploadKind 上传类字段对应的 uploads.kind；非上传类型返回空串。
func (d *FieldTypeDef) UploadKind() string {
	if d.Storage == "file" {
		return d.Code // image/video/audio/document/archive 类型 code 与 uploads.kind 一致
	}
	return ""
}

// 是传多值（逗号分隔）的类型。
func (d *FieldTypeDef) isMultiValue() bool {
	return d.Code == "multiselect" || d.isUpload() || d.Code == "user"
}

func (d *FieldTypeDef) isUpload() bool { return d.Storage == "file" }

var (
	catalog  []*FieldTypeDef
	registry map[string]*FieldTypeDef
)

func fl(f float64) *float64 { return &f }

// buildCatalog 声明全部内置字段类型。
// 值校验只做纯格式检查；选项集/用户/上传 id 的引用有效性由 ValidateValueFull 查库校验。
func buildCatalog() []*FieldTypeDef {
	uploadCfg := func(defaultMaxSizeMB, defaultMaxCount int) []ConfigParam {
		return []ConfigParam{
			{Key: "max_size_mb", Type: "number", Label: "单文件上限 (MB)", Min: fl(1), Max: fl(1024), Default: float64(defaultMaxSizeMB)},
			{Key: "max_count", Type: "number", Label: "最多文件数", Min: fl(1), Max: fl(20), Default: float64(defaultMaxCount)},
		}
	}
	uploadValidate := func(v string, cfg map[string]any) error {
		parts, err := idParts(v)
		if err != nil {
			return err
		}
		if len(parts) > int(cfg["max_count"].(float64)) {
			return fmt.Errorf("最多 %d 个文件", int(cfg["max_count"].(float64)))
		}
		return nil
	}
	return []*FieldTypeDef{
		{
			Code: "text", Name: "单行文本", Storage: "text",
			SupportsUnique: true,
			ConfigSchema: []ConfigParam{
				{Key: "max_length", Type: "number", Label: "最大长度", Min: fl(1), Max: fl(10000), Default: float64(200)},
				{Key: "placeholder", Type: "string", Label: "占位提示", Max: fl(100)},
			},
			validate: func(v string, cfg map[string]any) error { return checkMaxLength(v, cfg, "max_length") },
		},
		{
			Code: "textarea", Name: "多行文本", Storage: "text",
			SupportsUnique: true,
			ConfigSchema: []ConfigParam{
				{Key: "max_length", Type: "number", Label: "最大长度", Min: fl(1), Max: fl(65535), Default: float64(2000)},
				{Key: "placeholder", Type: "string", Label: "占位提示", Max: fl(100)},
			},
			validate: func(v string, cfg map[string]any) error { return checkMaxLength(v, cfg, "max_length") },
		},
		{
			Code: "number", Name: "数字", Storage: "number",
			SupportsUnique: true,
			ConfigSchema: []ConfigParam{
				{Key: "min", Type: "number", Label: "最小值"},
				{Key: "max", Type: "number", Label: "最大值"},
				{Key: "decimal_places", Type: "number", Label: "小数位数（0 为整数）", Min: fl(0), Max: fl(6), Default: float64(2)},
			},
			validate: validateNumber,
		},
		{
			Code: "date", Name: "日期", Storage: "date",
			SupportsUnique: true,
			validate:       validateDate,
		},
		{
			Code: "datetime", Name: "日期时间", Storage: "date",
			SupportsUnique: true,
			validate:       validateDatetime,
		},
		{
			Code: "select", Name: "单选", Storage: "text", NeedsOptionSet: true,
			SupportsUnique: true,
		},
		{
			Code: "multiselect", Name: "多选", Storage: "text", NeedsOptionSet: true,
			validate: validateValueParts,
		},
		{
			Code: "user", Name: "人员", Storage: "user",
			SupportsUnique: true, // 仅 multiple=0 时可唯一（UniqueSupported 运行时判定）
			ConfigSchema: []ConfigParam{
				{Key: "multiple", Type: "number", Control: "switch", Label: "允许多选", Min: fl(0), Max: fl(1), Default: float64(0)},
			},
			validate: func(v string, cfg map[string]any) error {
				parts, err := idParts(v)
				if err != nil {
					return err
				}
				if cfg["multiple"].(float64) == 0 && len(parts) > 1 {
					return fmt.Errorf("该字段只允许选择一个人员")
				}
				return nil
			},
		},
		{
			Code: "url", Name: "链接", Storage: "text",
			SupportsUnique: true,
			validate:       validateURL,
		},
		{
			Code: "email", Name: "邮箱", Storage: "text",
			SupportsUnique: true,
			validate:       validateEmail,
		},
		{
			Code: "richtext", Name: "富文本", Storage: "html",
			SupportsUnique: true,
			ConfigSchema: []ConfigParam{
				{Key: "max_length", Type: "number", Label: "最大长度", Min: fl(1), Max: fl(200000), Default: float64(20000)},
			},
			validate: func(v string, cfg map[string]any) error { return checkMaxLength(v, cfg, "max_length") },
		},
		{
			Code: "image", Name: "图片上传", Storage: "file",
			ConfigSchema: uploadCfg(5, 5),
			validate:     uploadValidate,
		},
		{
			Code: "video", Name: "视频上传", Storage: "file",
			ConfigSchema: uploadCfg(200, 3),
			validate:     uploadValidate,
		},
		{
			Code: "audio", Name: "音频上传", Storage: "file",
			ConfigSchema: uploadCfg(20, 5),
			validate:     uploadValidate,
		},
		{
			Code: "document", Name: "文档上传", Storage: "file",
			ConfigSchema: uploadCfg(50, 10),
			validate:     uploadValidate,
		},
		{
			Code: "archive", Name: "压缩包上传", Storage: "file",
			ConfigSchema: uploadCfg(200, 5),
			validate:     uploadValidate,
		},
	}
}

func init() {
	catalog = buildCatalog()
	registry = make(map[string]*FieldTypeDef, len(catalog))
	for _, def := range catalog {
		registry[def.Code] = def
	}
}

// Get 按类型 code 取定义；未注册的类型返回 false。
func Get(code string) (*FieldTypeDef, bool) {
	def, ok := registry[code]
	return def, ok
}

// Catalog 返回全部类型定义（顺序固定），供 /api/field-types 输出。
func Catalog() []*FieldTypeDef {
	out := make([]*FieldTypeDef, len(catalog))
	copy(out, catalog)
	return out
}

// ---------- config 规范化 ----------

// NormalizeConfig 按 schema 校验并规范化 config JSON：
// 未知键拒绝、类型/范围校验、缺省键填充默认值。返回规范化后的 JSON 串（入库）。
func (d *FieldTypeDef) NormalizeConfig(raw json.RawMessage) (string, error) {
	schema := make(map[string]ConfigParam, len(d.ConfigSchema))
	for _, p := range d.ConfigSchema {
		schema[p.Key] = p
	}

	src := map[string]any{}
	if len(raw) > 0 && string(raw) != "null" {
		dec := json.NewDecoder(strings.NewReader(string(raw)))
		if err := dec.Decode(&src); err != nil {
			return "", fmt.Errorf("config 必须是 JSON 对象: %w", err)
		}
	}

	out := make(map[string]any, len(d.ConfigSchema))
	for k, v := range src {
		p, ok := schema[k]
		if !ok {
			return "", fmt.Errorf("类型 %s 不支持配置项 %q", d.Code, k)
		}
		switch p.Type {
		case "number":
			n, ok := asFloat(v)
			if !ok {
				return "", fmt.Errorf("配置项 %q 必须为数字", k)
			}
			if p.Min != nil && n < *p.Min {
				return "", fmt.Errorf("配置项 %q 不能小于 %g", k, *p.Min)
			}
			if p.Max != nil && n > *p.Max {
				return "", fmt.Errorf("配置项 %q 不能大于 %g", k, *p.Max)
			}
			out[k] = n
		case "string":
			s, ok := v.(string)
			if !ok {
				return "", fmt.Errorf("配置项 %q 必须为字符串", k)
			}
			if p.Max != nil && utf8.RuneCountInString(s) > int(*p.Max) {
				return "", fmt.Errorf("配置项 %q 长度不能超过 %d", k, int(*p.Max))
			}
			out[k] = s
		default:
			return "", fmt.Errorf("配置项 %q 的类型 %q 非法", k, p.Type)
		}
	}
	for _, p := range d.ConfigSchema {
		if _, ok := out[p.Key]; !ok && p.Default != nil {
			out[p.Key] = p.Default
		}
	}
	b, err := json.Marshal(out)
	if err != nil {
		return "", fmt.Errorf("序列化 config: %w", err)
	}
	return string(b), nil
}

// ParseConfig 解析已规范化的 config JSON 为 map（含默认值），供值校验使用。
func ParseConfig(def *FieldTypeDef, raw string) (map[string]any, error) {
	cfg := map[string]any{}
	if strings.TrimSpace(raw) != "" {
		if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
			return nil, fmt.Errorf("config 不是合法 JSON: %w", err)
		}
	}
	// 兜底补默认值（存量数据可能早于 schema 变更）
	for _, p := range def.ConfigSchema {
		if _, ok := cfg[p.Key]; !ok && p.Default != nil {
			cfg[p.Key] = p.Default
		}
	}
	return cfg, nil
}

// ---------- 值校验（纯格式，不依赖数据库） ----------

// ValidateValue 校验字段值的格式与类型级约束。
// required 的空值语义由调用方处理；引用有效性（选项集/用户/上传）由 ValidateValueFull 处理。
func (d *FieldTypeDef) ValidateValue(value string) error {
	if d.validate == nil {
		return nil
	}
	cfg, err := ParseConfig(d, "{}") // schema 默认值
	if err != nil {
		return err
	}
	return d.validate(value, cfg)
}

var numberRe = regexp.MustCompile(`^[+-]?(\d+(\.\d+)?|\.\d+)$`)

func validateNumber(v string, cfg map[string]any) error {
	if !numberRe.MatchString(v) {
		return fmt.Errorf("不是合法的数字")
	}
	n, err := strconv.ParseFloat(v, 64)
	if err != nil {
		return fmt.Errorf("不是合法的数字")
	}
	if min, ok := cfg["min"]; ok {
		if mn, _ := asFloat(min); n < mn {
			return fmt.Errorf("不能小于 %v", min)
		}
	}
	if max, ok := cfg["max"]; ok {
		if mx, _ := asFloat(max); n > mx {
			return fmt.Errorf("不能大于 %v", max)
		}
	}
	dp := int(cfg["decimal_places"].(float64))
	if dot := strings.IndexByte(v, '.'); dot >= 0 && len(v)-dot-1 > dp {
		return fmt.Errorf("小数位数不能超过 %d 位", dp)
	}
	return nil
}

func validateDate(v string, cfg map[string]any) error {
	if _, err := time.Parse("2006-01-02", v); err != nil {
		return fmt.Errorf("不是合法的日期，格式应为 YYYY-MM-DD")
	}
	return nil
}

func validateDatetime(v string, cfg map[string]any) error {
	// 兼容 ISO（T 分隔）与常见空格分隔两种写法，两者按文本排序均正确
	for _, layout := range []string{"2006-01-02T15:04:05", "2006-01-02 15:04:05"} {
		if _, err := time.Parse(layout, v); err == nil {
			return nil
		}
	}
	return fmt.Errorf("不是合法的日期时间，格式应为 YYYY-MM-DD HH:mm:ss")
}

func validateURL(v string, cfg map[string]any) error {
	u, err := url.Parse(v)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("不是合法的链接，须以 http:// 或 https:// 开头")
	}
	return nil
}

func validateEmail(v string, cfg map[string]any) error {
	addr, err := mail.ParseAddress(v)
	if err != nil || addr.Address != v {
		return fmt.Errorf("不是合法的邮箱地址")
	}
	return nil
}

// validateValueParts 多值类型通用校验：逗号分隔、无空段、无重复。
func validateValueParts(v string, cfg map[string]any) error {
	_, err := valueParts(v)
	return err
}

// ---------- 内部辅助 ----------

func checkMaxLength(v string, cfg map[string]any, key string) error {
	maxLen := int(cfg[key].(float64))
	if utf8.RuneCountInString(v) > maxLen {
		return fmt.Errorf("长度不能超过 %d 个字符", maxLen)
	}
	return nil
}

// valueParts 拆分逗号分隔的多值，校验无空段、无重复。
func valueParts(v string) ([]string, error) {
	parts := strings.Split(v, ",")
	seen := make(map[string]bool, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			return nil, fmt.Errorf("值不能包含空段")
		}
		if seen[p] {
			return nil, fmt.Errorf("值存在重复项: %s", p)
		}
		seen[p] = true
	}
	return parts, nil
}

// idParts 校验多值均为正整数 id（用户/上传文件类型）。
func idParts(v string) ([]string, error) {
	parts, err := valueParts(v)
	if err != nil {
		return nil, err
	}
	for _, p := range parts {
		if n, err := strconv.ParseInt(p, 10, 64); err != nil || n <= 0 {
			return nil, fmt.Errorf("包含非法 id: %s", p)
		}
	}
	return parts, nil
}

// asFloat 把 JSON 解码出的数值安全转为 float64。
func asFloat(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case json.Number:
		f, err := n.Float64()
		return f, err == nil
	}
	return 0, false
}
