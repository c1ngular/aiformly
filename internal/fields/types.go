// Package fields 定义字段类型注册表：类型清单、配置 schema、值校验。
// 本包是字段类型的唯一事实来源；新增类型在此注册即可，无需数据库迁移。
// DB 层不枚举合法类型（迁移 0002 已去掉 CHECK 约束），由本包统一校验。
package fields

import (
	"encoding/json"
	"fmt"
	"math"
	"net/mail"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// ConfigParam 配置项 schema：既用于服务端校验/规范化 fields.config，
// 也由 GET /api/field-types 输出，供前端动态渲染"字段配置"表单。
type ConfigParam struct {
	Key     string   `json:"key"`
	Type    string   `json:"type"`              // number / string
	Label   string   `json:"label"`             // 前端表单标签
	Control string   `json:"control,omitempty"` // 控件提示：switch / date / select（缺省按 Type 推导）
	Kind    string   `json:"kind,omitempty"`    // string 附加格式约束：regex / date（保存时校验）
	Enum    []string `json:"enum,omitempty"`    // string：可选值枚举（保存时校验，前端渲染下拉）
	// EnumLabels 枚举值 → 显示标签（前端下拉渲染；缺省显示原始值）
	EnumLabels map[string]string `json:"enum_labels,omitempty"`
	Min        *float64          `json:"min,omitempty"` // number：取值下限；string：无意义
	Max        *float64          `json:"max,omitempty"` // number：取值上限；string：最大长度
	Default    any               `json:"default,omitempty"`
	// Group 配置分组：空 = 基础配置；"print" = 打印设置卡；"export" = 导出设置卡；
	// "list" = 列表设置卡。前端按分组渲染卡片，服务端仅作 schema 组织，不影响校验逻辑。
	Group string `json:"group,omitempty"`
	// Hint 控件下方的补充说明（如「留空表示不限制」）；标签保持简短，语义细节放这里。
	Hint string `json:"hint,omitempty"`
}

// FieldTypeDef 字段类型定义。
type FieldTypeDef struct {
	Code           string        `json:"code"`
	Name           string        `json:"name"`    // 显示名（单行文本）
	Storage        string        `json:"storage"` // text / number / date / html / file / user
	NeedsOptionSet bool          `json:"needs_option_set"`
	SupportsUnique bool          `json:"supports_unique"` // 单值类型才支持唯一开关（user 另需 multiple=0）
	ConfigSchema   []ConfigParam `json:"config_schema"`
	// InstantRE 前端即时校验正则（RE2 子集，JS RegExp 可用）：纯格式类类型声明，
	// 随 /api/field-types 下发，填报表单据此做失焦即时反馈——新增格式类类型只改
	// 服务端，前端正则零硬编码。服务端 validate 是唯一权威，本正则只是其格式
	// 层的 UX 镜像（email/url 服务端用标准库解析器，正则为保守近似）。空 = 无格式语义。
	InstantRE string `json:"instant_re,omitempty"`
	validate  func(value string, cfg map[string]any) error
}

// UploadKind 上传类字段对应的 uploads.kind；非上传类型返回空串。
func (d *FieldTypeDef) UploadKind() string {
	if d.Storage == "file" {
		return d.Code // image/video/audio/document/archive 类型 code 与 uploads.kind 一致
	}
	return ""
}

func (d *FieldTypeDef) isUpload() bool { return d.Storage == "file" }

var (
	catalog  []*FieldTypeDef
	registry map[string]*FieldTypeDef
)

func fl(f float64) *float64 { return &f }

// 日期快捷项词表（presets 配置项；前端按 token 映射 TDesign presets 对象）。
var presetTokenList = []string{"today", "yesterday", "this_week", "last_week", "this_month", "last_month"}

var presetTokens = func() map[string]bool {
	m := make(map[string]bool, len(presetTokenList))
	for _, t := range presetTokenList {
		m[t] = true
	}
	return m
}()

// expandLevelEnum 树形默认展开层级的下拉选项（0-10）：数字型配置项带 Enum
// 时前端渲染为友好下拉（全部收起 / 展开前 N 层），替代裸数字输入。
var expandLevelEnum = func() []string {
	out := make([]string, 11)
	for i := range out {
		out[i] = strconv.Itoa(i)
	}
	return out
}()

var expandLevelLabels = func() map[string]string {
	m := make(map[string]string, len(expandLevelEnum))
	m["0"] = "全部收起"
	for i := 1; i < len(expandLevelEnum); i++ {
		m[strconv.Itoa(i)] = fmt.Sprintf("展开前 %d 层", i)
	}
	return m
}()

// maxSelectedEnum 多选「最多可选数」下拉选项（0-20）：0 = 不限，替代裸数字输入。
var maxSelectedEnum = func() []string {
	out := make([]string, 21)
	for i := range out {
		out[i] = strconv.Itoa(i)
	}
	return out
}()

var maxSelectedLabels = func() map[string]string {
	m := make(map[string]string, len(maxSelectedEnum))
	m["0"] = "不限"
	for i := 1; i < len(maxSelectedEnum); i++ {
		m[strconv.Itoa(i)] = fmt.Sprintf("最多 %d 项", i)
	}
	return m
}()

// printVisibleParam 公共配置项（print 组）：详情页打印视图的字段级可见开关
// （0 隐藏 / 1 显示，默认显示）。注册进全部字段类型的 ConfigSchema（buildCatalog 统一追加），
// 字段编辑抽屉按 schema 自动渲染，NormalizeConfig/ParseConfig 自动校验并补默认值。
var printVisibleParam = ConfigParam{
	Key:     "print_visible",
	Type:    "number",
	Control: "switch",
	Label:   "打印时可见",
	Min:     fl(0),
	Max:     fl(1),
	Default: float64(1),
	Group:   "print",
}

// fullWidthParam 公共配置项（print 组）：卡片式布局中独占整行
// （0 共享半行 / 1 独占整行）。作用域：详情页双列网格、打印/PDF（所见即所得）、
// 未来 .doc 导出；Excel 为列式表格，该概念不适用。
// 默认值按类型适配（wideByDefault），字段可按需覆盖。
var fullWidthParam = ConfigParam{
	Key:     "full_width",
	Type:    "number",
	Control: "switch",
	Label:   "独占整行",
	Min:     fl(0),
	Max:     fl(1),
	Default: float64(0),
	Group:   "print",
}

// exportVisibleParam 公共配置项（export 组）：导出对话框「导出字段」的字段级
// 默认预选开关（0 不预选 / 1 预选，默认预选）。语义为软默认——用户导出时可手动增删；
// 未来 .doc 导出同样遵循。
var exportVisibleParam = ConfigParam{
	Key:     "export_visible",
	Type:    "number",
	Control: "switch",
	Label:   "导出时可见",
	Min:     fl(0),
	Max:     fl(1),
	Default: float64(1),
	Group:   "export",
}

// listSortableParam 公共配置项（list 组）：数据填报列表的字段级排序开关
// （0 关 / 1 开）。默认值按类型适配（sortableByDefault），字段可按需覆盖；
// 关闭后列表该列不显示排序箭头，服务端排序白名单同样拒绝该字段。
var listSortableParam = ConfigParam{
	Key:     "sortable",
	Type:    "number",
	Control: "switch",
	Label:   "列表可排序",
	Min:     fl(0),
	Max:     fl(1),
	Default: float64(1),
	Group:   "list",
}

// listFilterableParam 公共配置项（list 组）：数据填报列表筛选栏的字段级开关
// （0 关 / 1 开）。仅注册给存在筛选控件能力的类型（filterableByDefault）；
// 关闭后前端筛选栏不渲染该字段，服务端 f_{field_id} 筛选同样拒绝（同口径）。
var listFilterableParam = ConfigParam{
	Key:     "filterable",
	Type:    "number",
	Control: "switch",
	Label:   "列表可筛选",
	Min:     fl(0),
	Max:     fl(1),
	Default: float64(1),
	Group:   "list",
	Hint:    "关闭后数据列表筛选栏不显示该字段",
}

// searchVisibleParam 公共配置项（search 组）：全局搜索的字段级可检索开关
// （0 关 / 1 开）。默认值按类型适配（searchableByDefault），关闭后该字段值
// 不进入 FTS 索引（写入与全量重建同口径）。
var searchVisibleParam = ConfigParam{
	Key:     "searchable",
	Type:    "number",
	Control: "switch",
	Label:   "可被搜索",
	Min:     fl(0),
	Max:     fl(1),
	Default: float64(1),
	Group:   "search",
}

// searchableByDefault 默认可被全局搜索的类型：渲染后是用户可读文本、
// 搜索有价值的类型——文本类（含富文本去标签）/日期时间/区间/单选标签/
// 多选标签/人员姓名/数字/上传文件名默认开启；switch（是/否）、rate（数字
// 评分）、color（HEX）关键字搜索无意义，默认关闭（管理员可手动开启）。
var searchableByDefault = map[string]bool{
	"text": true, "textarea": true, "richtext": true, "url": true, "email": true,
	"phone": true, "landline": true, "idcard": true, "time": true, "daterange": true,
	"timerange": true, "select": true, "multiselect": true, "user": true,
	"number": true, "date": true, "datetime": true,
	"image": true, "video": true, "audio": true, "document": true, "archive": true,
}

// SearchableDefault 返回字段类型的全局搜索缺省开关（未注册类型按关闭处理）。
func SearchableDefault(code string) bool { return searchableByDefault[code] }

// sortableByDefault 默认开启列排序的类型：单值且值序有意义——
// 数字/评分按数值序，日期/时间/区间按零填充文本序，单选按选项集定义顺序，
// 文本类/颜色按字典序。textarea（长文排序无意义）、multiselect/user（多值）、
// uploads/richtext（文件 id/HTML）默认关闭；管理员开启后按原串文本序，确定性不破。
var sortableByDefault = map[string]bool{
	"text": true, "url": true, "email": true, "phone": true, "landline": true,
	"idcard": true, "number": true, "rate": true, "date": true, "datetime": true,
	"time": true, "daterange": true, "timerange": true, "switch": true,
	"select": true, "color": true,
}

// filterableByDefault 可进列表筛选栏的类型：值域有限、筛选语义为选项值的
// 精确/token 匹配（单选/多选）。该 map 同时是能力声明——filterable 配置项
// 只注册给这些类型（其余类型没有筛选控件，不注册避免「开了没反应」的
// 迷惑项）。将来补齐人员/数字区间等筛选控件后在此追加即可（additive 演进）。
var filterableByDefault = map[string]bool{
	"select":      true,
	"multiselect": true,
}

// wideByDefault 默认独占整行的类型：内容宽（长文本/富文本）或媒体/文件展示
// 在半行宽度下体验差；其余类型默认共享半行。
var wideByDefault = map[string]bool{
	"richtext": true,
	"textarea": true,
	"image":    true,
	"video":    true,
	"audio":    true,
	"document": true,
	"archive":  true,
}

// printStyleParam 类型级呈现选项（print 组）：该类型字段在打印/PDF 中的呈现形态。
// 仅存在真实呈现分歧的类型注册（见 printStyleByType）。
func printStyleParam(key, label string, enum []string, labels map[string]string, def string) ConfigParam {
	return ConfigParam{
		Key: key, Type: "string", Control: "select", Label: label,
		Enum: enum, EnumLabels: labels, Default: def, Group: "print",
	}
}

// exportStyleParam 类型级呈现选项（export 组）：该类型字段在 .xlsx 导出中的呈现形态。
func exportStyleParam(key, label string, enum []string, labels map[string]string, def string) ConfigParam {
	return ConfigParam{
		Key: key, Type: "string", Control: "select", Label: label,
		Enum: enum, EnumLabels: labels, Default: def, Group: "export",
	}
}

// printStyleByType 各类型在打印/PDF 中的呈现选项（固定退化形态的类型不注册）。
// 默认值与既有打印行为一致。
var printStyleByType = map[string]ConfigParam{
	// 图片：缩略图（默认）或退化为文件名链接（轻量文本 PDF）
	"image": printStyleParam("print_style", "打印呈现",
		[]string{"thumb", "link"},
		map[string]string{"thumb": "缩略图", "link": "文件名链接"},
		"thumb"),
	// 富文本：保留排版（默认）或去样式纯文本
	"richtext": printStyleParam("print_style", "打印呈现",
		[]string{"rich", "plain"},
		map[string]string{"rich": "富文本", "plain": "纯文本"},
		"rich"),
	// 评分：文本「3 / 5」（默认，纸面不失真）或星级
	"rate": printStyleParam("print_style", "打印呈现",
		[]string{"text", "stars"},
		map[string]string{"text": "文本（3 / 5）", "stars": "星级"},
		"text"),
	// 颜色：色块+HEX（默认）或纯 HEX 文本（省墨）
	"color": printStyleParam("print_style", "打印呈现",
		[]string{"swatch", "text"},
		map[string]string{"swatch": "色块 + HEX", "text": "纯 HEX 文本"},
		"swatch"),
	// 链接：可点击（默认，PDF 数字分发可用）或纯文本
	"url": printStyleParam("print_style", "打印呈现",
		[]string{"link", "text"},
		map[string]string{"link": "可点击链接", "text": "纯文本"},
		"link"),
}

// exportStyleByType 各类型在 .xlsx 导出中的呈现选项（固定口径的类型不注册）。
// 默认值与既有 labeler 口径一致。
var exportStyleByType = map[string]ConfigParam{
	// 链接：纯文本（默认）或单元格超链接
	"url": exportStyleParam("export_style", "导出呈现",
		[]string{"text", "hyperlink"},
		map[string]string{"text": "纯文本", "hyperlink": "单元格超链接"},
		"text"),
	// 颜色：HEX 文本（默认）或单元格填充色块 + HEX 文本
	"color": exportStyleParam("export_style", "导出呈现",
		[]string{"text", "fill"},
		map[string]string{"text": "HEX 文本", "fill": "单元格填充色块"},
		"text"),
}

// exportLinkStyleByType 上传类导出选项：文件名（默认）或文件名 + 单元格超链接
// （多值单元格只显示文本，单值时才可点击）。
var exportLinkStyleByType = func() ConfigParam {
	return exportStyleParam("export_style", "导出呈现",
		[]string{"name", "link"},
		map[string]string{"name": "文件名", "link": "文件名 + 超链接"},
		"name")
}()

// exportLinkTypes 注册「文件名 + 超链接」导出选项的上传类类型。
var exportLinkTypes = []string{"image", "video", "audio", "document", "archive"}

// url/email 的即时校验正则：服务端权威校验用标准库解析器（url.Parse /
// mail.ParseAddress），正则只是前端即时反馈的近似镜像——镜像测试只取两端
// 判定一致的保守样本（见 instant_re_test.go）。
const urlInstantRE = `^https?://\S+$`
const emailInstantRE = `^[\w.+-]+@[\w-]+(\.[\w-]+)+$`

// buildCatalog 声明全部内置字段类型。
// 值校验只做纯格式检查；选项集/用户/上传 id 的引用有效性由 ValidateValueFull 查库校验。
func buildCatalog() []*FieldTypeDef {
	uploadCfg := func(defaultMaxSizeMB, defaultMaxCount int, withDraggable bool) []ConfigParam {
		params := []ConfigParam{
			{Key: "max_size_mb", Type: "number", Label: "单文件上限 (MB)", Min: fl(1), Max: fl(1024), Default: float64(defaultMaxSizeMB)},
			{Key: "max_count", Type: "number", Label: "最多文件数", Min: fl(1), Max: fl(20), Default: float64(defaultMaxCount)},
		}
		// 文档/压缩包支持拖拽上传区（图片走缩略图墙无需拖拽开关）
		if withDraggable {
			params = append(params, ConfigParam{Key: "draggable", Type: "number", Control: "switch", Label: "支持拖拽上传", Min: fl(0), Max: fl(1), Default: float64(1)})
		}
		return params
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
	defs := []*FieldTypeDef{
		{
			Code: "text", Name: "单行文本", Storage: "text",
			SupportsUnique: true,
			ConfigSchema: []ConfigParam{
				{Key: "max_length", Type: "number", Label: "最大长度", Min: fl(1), Max: fl(10000), Default: float64(200)},
				{Key: "placeholder", Type: "string", Label: "占位提示", Max: fl(100)},
				{Key: "pattern", Type: "string", Kind: "regex", Label: "正则校验", Max: fl(200)},
			},
			validate: func(v string, cfg map[string]any) error {
				if err := checkMaxLength(v, cfg, "max_length"); err != nil {
					return err
				}
				return checkPattern(v, cfg)
			},
		},
		{
			Code: "textarea", Name: "多行文本", Storage: "text",
			SupportsUnique: true,
			ConfigSchema: []ConfigParam{
				{Key: "max_length", Type: "number", Label: "最大长度", Min: fl(1), Max: fl(65535), Default: float64(2000)},
				{Key: "placeholder", Type: "string", Label: "占位提示", Max: fl(100)},
				{Key: "pattern", Type: "string", Kind: "regex", Label: "正则校验", Max: fl(200)},
				{Key: "min_rows", Type: "number", Label: "最小行数", Min: fl(1), Max: fl(20), Default: float64(3)},
				{Key: "max_rows", Type: "number", Label: "最大行数（0 为不限）", Min: fl(0), Max: fl(40), Default: float64(0)},
			},
			validate: func(v string, cfg map[string]any) error {
				if err := checkMaxLength(v, cfg, "max_length"); err != nil {
					return err
				}
				return checkPattern(v, cfg)
			},
		},
		{
			Code: "number", Name: "数字", Storage: "number",
			SupportsUnique: true,
			ConfigSchema: []ConfigParam{
				{Key: "min", Type: "number", Label: "最小值", Hint: "留空表示不限制"},
				{Key: "max", Type: "number", Label: "最大值", Hint: "留空表示不限制"},
				{Key: "decimal_places", Type: "number", Label: "小数位数（0 为整数）", Min: fl(0), Max: fl(6), Default: float64(2)},
				{Key: "step", Type: "number", Label: "步长（点按增减幅度）", Min: fl(0.01), Max: fl(100000)},
				{Key: "suffix", Type: "string", Label: "单位后缀（如 万元）", Max: fl(20)},
			},
			validate: validateNumber,
		},
		{
			Code: "date", Name: "日期", Storage: "date",
			SupportsUnique: true,
			ConfigSchema: []ConfigParam{
				{Key: "min_date", Type: "string", Kind: "date", Control: "date", Label: "最早日期"},
				{Key: "max_date", Type: "string", Kind: "date", Control: "date", Label: "最晚日期"},
				{Key: "presets", Type: "string", Kind: "presets", Label: "快捷项（逗号分隔）", Max: fl(120)},
			},
			validate: validateDate,
		},
		{
			Code: "datetime", Name: "日期时间", Storage: "date",
			SupportsUnique: true,
			ConfigSchema: []ConfigParam{
				{Key: "min_date", Type: "string", Kind: "date", Control: "date", Label: "最早日期"},
				{Key: "max_date", Type: "string", Kind: "date", Control: "date", Label: "最晚日期"},
				{Key: "presets", Type: "string", Kind: "presets", Label: "快捷项（逗号分隔）", Max: fl(120)},
			},
			validate: validateDatetime,
		},
		{
			Code: "select", Name: "单选", Storage: "text", NeedsOptionSet: true,
			SupportsUnique: true,
			ConfigSchema: []ConfigParam{
				{Key: "layout", Type: "string", Control: "select", Label: "控件布局", Enum: []string{"dropdown", "radio"},
					EnumLabels: map[string]string{"dropdown": "下拉选择", "radio": "平铺单选按钮"}, Default: "dropdown"},
				{Key: "expand_level", Type: "number", Label: "树形默认展开层级", Min: fl(0), Max: fl(10), Default: float64(0),
					Enum: expandLevelEnum, EnumLabels: expandLevelLabels},
			},
		},
		{
			Code: "multiselect", Name: "多选", Storage: "text", NeedsOptionSet: true,
			ConfigSchema: []ConfigParam{
				{Key: "layout", Type: "string", Control: "select", Label: "控件布局", Enum: []string{"dropdown", "checkbox"},
					EnumLabels: map[string]string{"dropdown": "下拉选择", "checkbox": "平铺多选框"}, Default: "dropdown"},
				{Key: "max_selected", Type: "number", Label: "最多可选数", Min: fl(0), Max: fl(20), Default: float64(0),
					Enum: maxSelectedEnum, EnumLabels: maxSelectedLabels},
				{Key: "expand_level", Type: "number", Label: "树形默认展开层级", Min: fl(0), Max: fl(10), Default: float64(0),
					Enum: expandLevelEnum, EnumLabels: expandLevelLabels},
			},
			validate: validateMultiselect,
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
			InstantRE:      urlInstantRE,
			validate:       validateURL,
		},
		{
			Code: "email", Name: "邮箱", Storage: "text",
			SupportsUnique: true,
			InstantRE:      emailInstantRE,
			validate:       validateEmail,
		},
		{
			Code: "phone", Name: "手机号", Storage: "text",
			SupportsUnique: true,
			InstantRE:      phoneRe.String(),
			validate:       validatePhone,
		},
		{
			Code: "landline", Name: "固定电话", Storage: "text",
			SupportsUnique: true,
			InstantRE:      landlineRe.String(),
			validate:       validateLandline,
		},
		{
			Code: "idcard", Name: "身份证号", Storage: "text",
			SupportsUnique: true,
			InstantRE:      idcardRe.String(),
			validate:       validateIDCard,
		},
		{
			Code: "time", Name: "时间", Storage: "text",
			SupportsUnique: true,
			ConfigSchema: []ConfigParam{
				{Key: "with_seconds", Type: "number", Control: "switch", Label: "包含秒", Min: fl(0), Max: fl(1), Default: float64(0)},
			},
			validate: validateTime,
		},
		{
			Code: "daterange", Name: "日期区间", Storage: "text",
			ConfigSchema: []ConfigParam{
				{Key: "presets", Type: "string", Kind: "presets", Label: "快捷项（逗号分隔）", Max: fl(120)},
			},
			validate: validateDateRange,
		},
		{
			Code: "timerange", Name: "时间区间", Storage: "text",
			ConfigSchema: []ConfigParam{
				{Key: "with_seconds", Type: "number", Control: "switch", Label: "包含秒", Min: fl(0), Max: fl(1), Default: float64(0)},
			},
			validate: validateTimeRange,
		},
		{
			Code: "color", Name: "颜色", Storage: "text",
			SupportsUnique: true,
			InstantRE:      colorRe.String(),
			validate:       validateColor,
		},
		{
			Code: "switch", Name: "是否", Storage: "text",
			validate: validateSwitch,
		},
		{
			Code: "rate", Name: "评分", Storage: "number",
			// 值域小（≤10 档），不支持唯一约束（同 switch 的取舍）
			ConfigSchema: []ConfigParam{
				{Key: "max", Type: "number", Label: "最高分值", Min: fl(1), Max: fl(10), Default: float64(5)},
				{Key: "allow_half", Type: "number", Control: "switch", Label: "允许半星", Min: fl(0), Max: fl(1), Default: float64(0)},
			},
			validate: validateRate,
		},
		{
			Code: "richtext", Name: "富文本", Storage: "html",
			SupportsUnique: true,
			ConfigSchema: []ConfigParam{
				{Key: "max_length", Type: "number", Label: "最大长度", Min: fl(1), Max: fl(200000), Default: float64(20000)},
				{Key: "toolbar", Type: "string", Label: "工具栏", Enum: []string{"full", "simple"}, Default: "full"},
				{Key: "height", Type: "number", Label: "编辑器高度（px）", Min: fl(100), Max: fl(1000), Default: float64(300)},
				{Key: "placeholder", Type: "string", Label: "占位提示", Max: fl(100)},
			},
			validate: func(v string, cfg map[string]any) error { return checkMaxLength(v, cfg, "max_length") },
		},
		{
			Code: "image", Name: "图片上传", Storage: "file",
			ConfigSchema: uploadCfg(5, 5, false),
			validate:     uploadValidate,
		},
		{
			Code: "video", Name: "视频上传", Storage: "file",
			ConfigSchema: uploadCfg(200, 3, false),
			validate:     uploadValidate,
		},
		{
			Code: "audio", Name: "音频上传", Storage: "file",
			ConfigSchema: uploadCfg(20, 5, false),
			validate:     uploadValidate,
		},
		{
			Code: "document", Name: "文档上传", Storage: "file",
			ConfigSchema: uploadCfg(50, 10, true),
			validate:     uploadValidate,
		},
		{
			Code: "archive", Name: "压缩包上传", Storage: "file",
			ConfigSchema: uploadCfg(200, 5, true),
			validate:     uploadValidate,
		},
	}
	// 公共配置项统一注册（print 组：打印可见/独占整行；export 组：导出可见；
	// list 组：列表排序开关；search 组：可被搜索）。
	// full_width/sortable/searchable 默认值按类型适配，ConfigParam 为值类型，可安全改 Default 后再追加；
	// 类型级呈现选项（print_style/export_style）仅注册给存在呈现分歧的类型。
	for _, def := range defs {
		def.ConfigSchema = append(def.ConfigSchema, printVisibleParam)
		p := fullWidthParam
		if wideByDefault[def.Code] {
			p.Default = float64(1)
		}
		sp := listSortableParam
		if !sortableByDefault[def.Code] {
			sp.Default = float64(0)
		}
		se := searchVisibleParam
		if !searchableByDefault[def.Code] {
			se.Default = float64(0)
		}
		def.ConfigSchema = append(def.ConfigSchema, p, exportVisibleParam, sp, se)
		// filterable 仅注册给可筛选类型（能力声明见 filterableByDefault）；
		// 这些类型默认开启，与既有列表行为一致（存量由迁移 0027 补键）
		if filterableByDefault[def.Code] {
			def.ConfigSchema = append(def.ConfigSchema, listFilterableParam)
		}
		if sp, ok := printStyleByType[def.Code]; ok {
			def.ConfigSchema = append(def.ConfigSchema, sp)
		}
		if sp, ok := exportStyleByType[def.Code]; ok {
			def.ConfigSchema = append(def.ConfigSchema, sp)
		}
		if slices.Contains(exportLinkTypes, def.Code) {
			sp := exportLinkStyleByType
			def.ConfigSchema = append(def.ConfigSchema, sp)
		}
	}
	return defs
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
			// 数字型配置项可带枚举（如 expand_level 的友好下拉）：校验落在枚举内
			if len(p.Enum) > 0 {
				valid := false
				for _, e := range p.Enum {
					if en, err := strconv.ParseFloat(e, 64); err == nil && n == en {
						valid = true
						break
					}
				}
				if !valid {
					if p.EnumLabels != nil {
						labeled := make([]string, 0, len(p.Enum))
						for _, e := range p.Enum {
							labeled = append(labeled, p.EnumLabels[e])
						}
						return "", fmt.Errorf("配置项 %q 取值须为：%s", k, strings.Join(labeled, " / "))
					}
					return "", fmt.Errorf("配置项 %q 取值须为：%s", k, strings.Join(p.Enum, " / "))
				}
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
			switch p.Kind {
			case "regex":
				if _, err := regexp.Compile(s); err != nil {
					return "", fmt.Errorf("配置项 %q 不是合法的正则表达式: %v", k, err)
				}
			case "date":
				if s != "" {
					if _, err := time.Parse("2006-01-02", s); err != nil {
						return "", fmt.Errorf("配置项 %q 须为 YYYY-MM-DD 格式日期", k)
					}
				}
			case "presets":
				if s != "" {
					for _, tok := range strings.Split(s, ",") {
						if !presetTokens[strings.TrimSpace(tok)] {
							return "", fmt.Errorf("配置项 %q 含非法快捷项: %s（可选：%s）",
								k, tok, strings.Join(presetTokenList, "、"))
						}
					}
				}
			}
			if len(p.Enum) > 0 && s != "" {
				found := false
				for _, e := range p.Enum {
					if s == e {
						found = true
						break
					}
				}
				if !found {
					return "", fmt.Errorf("配置项 %q 取值须为：%s", k, strings.Join(p.Enum, " / "))
				}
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
	if min, _ := cfg["min_date"].(string); min != "" && v < min {
		return fmt.Errorf("日期不能早于 %s", min)
	}
	if max, _ := cfg["max_date"].(string); max != "" && v > max {
		return fmt.Errorf("日期不能晚于 %s", max)
	}
	return nil
}

func validateDatetime(v string, cfg map[string]any) error {
	// 兼容 ISO（T 分隔）与常见空格分隔两种写法，两者按文本排序均正确
	for _, layout := range []string{"2006-01-02T15:04:05", "2006-01-02 15:04:05"} {
		if _, err := time.Parse(layout, v); err == nil {
			// 日期部分（前 10 位两种写法一致）对照 min/max 日期粒度约束
			day := v[:10]
			if min, _ := cfg["min_date"].(string); min != "" && day < min {
				return fmt.Errorf("日期不能早于 %s", min)
			}
			if max, _ := cfg["max_date"].(string); max != "" && day > max {
				return fmt.Errorf("日期不能晚于 %s", max)
			}
			return nil
		}
	}
	return fmt.Errorf("不是合法的日期时间，格式应为 YYYY-MM-DD HH:mm:ss")
}

func validateURL(v string, cfg map[string]any) error {
	if utf8.RuneCountInString(v) > 2000 {
		return fmt.Errorf("链接长度不能超过 2000 个字符")
	}
	u, err := url.Parse(v)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("不是合法的链接，须以 http:// 或 https:// 开头")
	}
	return nil
}

func validateEmail(v string, cfg map[string]any) error {
	if utf8.RuneCountInString(v) > 254 {
		return fmt.Errorf("邮箱长度不能超过 254 个字符")
	}
	addr, err := mail.ParseAddress(v)
	if err != nil || addr.Address != v {
		return fmt.Errorf("不是合法的邮箱地址")
	}
	return nil
}

// validateMultiselect 多选：通用多值规则 + max_selected 上限（0 = 不限）。
func validateMultiselect(v string, cfg map[string]any) error {
	parts, err := valueParts(v)
	if err != nil {
		return err
	}
	if maxSel, _ := cfg["max_selected"].(float64); maxSel > 0 && float64(len(parts)) > maxSel {
		return fmt.Errorf("最多选择 %d 项", int(maxSel))
	}
	return nil
}

// ---------- 新增类型校验 ----------

var phoneRe = regexp.MustCompile(`^1[3-9]\d{9}$`)

func validatePhone(v string, cfg map[string]any) error {
	if !phoneRe.MatchString(v) {
		return fmt.Errorf("不是合法的手机号（1 开头的 11 位数字）")
	}
	return nil
}

// 固定电话：区号（0 开头 3-4 位）- 号码（7-8 位），可带分机（-1~6 位）。
var landlineRe = regexp.MustCompile(`^0\d{2,3}-\d{7,8}(-\d{1,6})?$`)

func validateLandline(v string, cfg map[string]any) error {
	if !landlineRe.MatchString(v) {
		return fmt.Errorf("不是合法的固定电话（如 010-88886666、0755-1234567-801）")
	}
	return nil
}

var timeRe = regexp.MustCompile(`^([01]\d|2[0-3]):[0-5]\d$`)

// 含秒格式：HH:mm:ss 可选（with_seconds=1 时放行两种写法，零填充文本排序均正确）
var timeSecondsRe = regexp.MustCompile(`^([01]\d|2[0-3]):[0-5]\d(:[0-5]\d)?$`)

func validateTime(v string, cfg map[string]any) error {
	re := timeRe
	if withSeconds, _ := cfg["with_seconds"].(float64); withSeconds == 1 {
		re = timeSecondsRe
	}
	if !re.MatchString(v) {
		return fmt.Errorf("不是合法的时间，格式应为 HH:mm")
	}
	return nil
}

// 身份证号（GB 11643-1999）：18 位，末位校验码按前 17 位加权模 11 计算。
var idcardRe = regexp.MustCompile(`^\d{17}[0-9Xx]$`)

var idcardWeights = [...]int{7, 9, 10, 5, 8, 4, 2, 1, 6, 3, 7, 9, 10, 5, 8, 4, 2}
var idcardCheckcodes = [...]byte{'1', '0', 'X', '9', '8', '7', '6', '5', '4', '3', '2'}

func validateIDCard(v string, cfg map[string]any) error {
	if !idcardRe.MatchString(v) {
		return fmt.Errorf("不是合法的身份证号（18 位，末位可为 X）")
	}
	sum := 0
	for i := 0; i < 17; i++ {
		sum += int(v[i]-'0') * idcardWeights[i]
	}
	if idcardCheckcodes[sum%11] != byte(unicode.ToUpper(rune(v[17]))) {
		return fmt.Errorf("身份证校验码不正确")
	}
	if _, err := time.Parse("20060102", v[6:14]); err != nil {
		return fmt.Errorf("身份证出生日期段不合法")
	}
	return nil
}

var colorRe = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)

func validateColor(v string, cfg map[string]any) error {
	if !colorRe.MatchString(v) {
		return fmt.Errorf("不是合法的颜色值，格式应为 #RRGGBB")
	}
	return nil
}

func validateSwitch(v string, cfg map[string]any) error {
	if v != "1" && v != "0" {
		return fmt.Errorf("取值只能为 1 或 0")
	}
	return nil
}

// validateRate 评分：0 ~ max（0 = 清除态），整数或 0.5 步进（按 allow_half）。
func validateRate(v string, cfg map[string]any) error {
	n, err := strconv.ParseFloat(v, 64)
	if err != nil {
		return fmt.Errorf("不是合法的评分")
	}
	max := float64(5)
	if m, ok := cfg["max"].(float64); ok && m > 0 {
		max = m
	}
	if n < 0 || n > max {
		return fmt.Errorf("评分须在 0 ~ %g 之间", max)
	}
	if allowHalf, _ := cfg["allow_half"].(float64); allowHalf == 1 {
		if math.Mod(n*2, 1) != 0 {
			return fmt.Errorf("开启半星后评分须为 0.5 的整数倍")
		}
	} else if n != float64(int(n)) {
		return fmt.Errorf("未开启允许半星，评分须为整数")
	}
	return nil
}

// 区间类型：逗号分隔恰好两段（端点相同合法，故不走 valueParts 的去重校验），
// 文本比较即可判定先后（零填充格式排序正确）。
func validateDateRange(v string, cfg map[string]any) error {
	parts := strings.Split(v, ",")
	if len(parts) != 2 {
		return fmt.Errorf("值应为「开始日期,结束日期」两段")
	}
	if err := validateDate(parts[0], cfg); err != nil {
		return fmt.Errorf("开始日期: %v", err)
	}
	if err := validateDate(parts[1], cfg); err != nil {
		return fmt.Errorf("结束日期: %v", err)
	}
	if parts[0] > parts[1] {
		return fmt.Errorf("开始日期不能晚于结束日期")
	}
	return nil
}

func validateTimeRange(v string, cfg map[string]any) error {
	parts := strings.Split(v, ",")
	if len(parts) != 2 {
		return fmt.Errorf("值应为「开始时间,结束时间」两段")
	}
	if err := validateTime(parts[0], cfg); err != nil {
		return fmt.Errorf("开始时间: %v", err)
	}
	if err := validateTime(parts[1], cfg); err != nil {
		return fmt.Errorf("结束时间: %v", err)
	}
	if parts[0] > parts[1] {
		return fmt.Errorf("开始时间不能晚于结束时间")
	}
	return nil
}

// checkPattern 自定义正则校验（text/textarea 的 pattern 配置项；RE2 无灾难回溯）。
func checkPattern(v string, cfg map[string]any) error {
	p, _ := cfg["pattern"].(string)
	if p == "" {
		return nil
	}
	re, err := regexp.Compile(p)
	if err != nil {
		return fmt.Errorf("正则非法")
	}
	if !re.MatchString(v) {
		return fmt.Errorf("不符合自定义格式规则")
	}
	return nil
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
