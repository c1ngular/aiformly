package fields

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
)

func def(t *testing.T, code string) *FieldTypeDef {
	t.Helper()
	d, ok := Get(code)
	if !ok {
		t.Fatalf("类型 %s 未注册", code)
	}
	return d
}

// ---------- NormalizeConfig ----------

func TestNormalizeConfigDefaults(t *testing.T) {
	out, err := def(t, "text").NormalizeConfig(nil)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(out), &m); err != nil {
		t.Fatal(err)
	}
	if m["max_length"].(float64) != 200 {
		t.Fatalf("max_length 默认值 = %v, want 200", m["max_length"])
	}
	if _, ok := m["placeholder"]; ok {
		t.Fatalf("placeholder 不应有默认值")
	}
}

func TestNormalizeConfigUnknownKey(t *testing.T) {
	_, err := def(t, "number").NormalizeConfig(json.RawMessage(`{"foo":1}`))
	if err == nil || !strings.Contains(err.Error(), "不支持") {
		t.Fatalf("未知键应报错, got %v", err)
	}
}

func TestNormalizeConfigRange(t *testing.T) {
	if _, err := def(t, "image").NormalizeConfig(json.RawMessage(`{"max_count": 0}`)); err == nil {
		t.Fatal("max_count=0 应低于下限报错")
	}
	out, err := def(t, "image").NormalizeConfig(json.RawMessage(`{"max_count": 3}`))
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	_ = json.Unmarshal([]byte(out), &m)
	if m["max_count"].(float64) != 3 || m["max_size_mb"].(float64) != 5 {
		t.Fatalf("规范化结果错误: %v", m)
	}
}

func TestNormalizeConfigTypeMismatch(t *testing.T) {
	if _, err := def(t, "text").NormalizeConfig(json.RawMessage(`{"max_length": "abc"}`)); err == nil {
		t.Fatal("max_length 传字符串应报错")
	}
}

func TestPrintVisibleConfigAllTypes(t *testing.T) {
	// 公共配置项：所有类型 schema 均含 print_visible（print 分组），缺省默认显示
	for _, d := range catalog {
		found := false
		for _, p := range d.ConfigSchema {
			if p.Key == "print_visible" {
				found = true
				if p.Default == nil || p.Default != float64(1) {
					t.Fatalf("类型 %s print_visible 默认值 = %v, want 1", d.Code, p.Default)
				}
				if p.Group != "print" {
					t.Fatalf("类型 %s print_visible 分组 = %q, want print", d.Code, p.Group)
				}
			}
		}
		if !found {
			t.Fatalf("类型 %s 缺少公共配置项 print_visible", d.Code)
		}
	}
	// 缺省补默认值 1
	out, err := def(t, "text").NormalizeConfig(nil)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	_ = json.Unmarshal([]byte(out), &m)
	if m["print_visible"].(float64) != 1 {
		t.Fatalf("print_visible 默认 = %v, want 1", m["print_visible"])
	}
	// 显式 0（打印隐藏）合法；2 越界报错
	out, err = def(t, "text").NormalizeConfig(json.RawMessage(`{"print_visible": 0}`))
	if err != nil {
		t.Fatal(err)
	}
	_ = json.Unmarshal([]byte(out), &m)
	if m["print_visible"].(float64) != 0 {
		t.Fatalf("print_visible 显式 0 被改写: %v", m["print_visible"])
	}
	if _, err := def(t, "document").NormalizeConfig(json.RawMessage(`{"print_visible": 2}`)); err == nil {
		t.Fatal("print_visible=2 应越界报错")
	}
	// 存量数据兜底：ParseConfig 对缺省 print_visible 补默认值
	cfg, err := ParseConfig(def(t, "text"), `{"max_length":100}`)
	if err != nil {
		t.Fatal(err)
	}
	if cfg["print_visible"].(float64) != 1 {
		t.Fatalf("ParseConfig print_visible 兜底 = %v, want 1", cfg["print_visible"])
	}
}

func TestFullWidthConfigDefaultsByType(t *testing.T) {
	// 公共配置项 full_width：全部类型注册，默认值按类型适配
	// （richtext/textarea/上传类默认独占整行，其余默认共享半行）
	want := map[string]float64{
		"richtext": 1, "textarea": 1, "image": 1, "video": 1, "audio": 1, "document": 1, "archive": 1,
		"text": 0, "number": 0, "select": 0,
	}
	for code, exp := range want {
		d := def(t, code)
		var got *float64
		for _, p := range d.ConfigSchema {
			if p.Key == "full_width" {
				v := p.Default.(float64)
				got = &v
			}
		}
		if got == nil {
			t.Fatalf("类型 %s 缺少公共配置项 full_width", code)
		}
		if *got != exp {
			t.Fatalf("类型 %s full_width 默认 = %v, want %v", code, *got, exp)
		}
	}
	// 显式覆盖：文本字段设 1（独占整行）、图片字段设 0（共享半行）
	for _, tc := range []struct {
		code string
		val  float64
	}{{"text", 1}, {"image", 0}} {
		out, err := def(t, tc.code).NormalizeConfig(json.RawMessage(fmt.Sprintf(`{"full_width": %v}`, tc.val)))
		if err != nil {
			t.Fatalf("类型 %s full_width=%v 应合法: %v", tc.code, tc.val, err)
		}
		var m map[string]any
		_ = json.Unmarshal([]byte(out), &m)
		if m["full_width"].(float64) != tc.val {
			t.Fatalf("类型 %s full_width 显式值被改写: %v", tc.code, m["full_width"])
		}
	}
}

// TestConfigGroups 分组归属：print 组 = print_visible + full_width（+ 类型级 print_style），
// export 组 = export_visible（+ 类型级 export_style）；基础组不含这些键。
func TestConfigGroups(t *testing.T) {
	for _, d := range catalog {
		groups := map[string][]string{}
		for _, p := range d.ConfigSchema {
			groups[p.Group] = append(groups[p.Group], p.Key)
		}
		has := func(keys []string, key string) bool {
			return slices.Contains(keys, key)
		}
		if !has(groups["print"], "print_visible") || !has(groups["print"], "full_width") {
			t.Fatalf("类型 %s print 组缺公共键: %v", d.Code, groups["print"])
		}
		if !has(groups["export"], "export_visible") {
			t.Fatalf("类型 %s export 组缺公共键: %v", d.Code, groups["export"])
		}
	}
}

func TestExportVisibleConfigAllTypes(t *testing.T) {
	// 公共配置项 export_visible：全部类型注册（export 分组），默认预选
	for _, d := range catalog {
		found := false
		for _, p := range d.ConfigSchema {
			if p.Key == "export_visible" {
				found = true
				if p.Default != float64(1) {
					t.Fatalf("类型 %s export_visible 默认值 = %v, want 1", d.Code, p.Default)
				}
				if p.Group != "export" {
					t.Fatalf("类型 %s export_visible 分组 = %q, want export", d.Code, p.Group)
				}
			}
		}
		if !found {
			t.Fatalf("类型 %s 缺少公共配置项 export_visible", d.Code)
		}
	}
	// 显式 0（不预选）合法；2 越界报错
	out, err := def(t, "text").NormalizeConfig(json.RawMessage(`{"export_visible": 0}`))
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	_ = json.Unmarshal([]byte(out), &m)
	if m["export_visible"].(float64) != 0 {
		t.Fatalf("export_visible 显式 0 被改写: %v", m["export_visible"])
	}
	if _, err := def(t, "text").NormalizeConfig(json.RawMessage(`{"export_visible": 2}`)); err == nil {
		t.Fatal("export_visible=2 应越界报错")
	}
}

// TestExpandLevelEnumConfig 树形展开层级配置：枚举下拉语义（0-10），
// 数字型配置项带 Enum 时 NormalizeConfig 须校验取值落在枚举内。
func TestExpandLevelEnumConfig(t *testing.T) {
	schema := def(t, "select")
	for _, p := range schema.ConfigSchema {
		if p.Key == "expand_level" {
			if len(p.Enum) != 11 || p.Enum[0] != "0" || p.Enum[10] != "10" {
				t.Fatalf("expand_level 枚举 = %v, want 0..10 共 11 项", p.Enum)
			}
			if p.EnumLabels["0"] != "全部收起" || p.EnumLabels["2"] != "展开前 2 层" {
				t.Fatalf("expand_level 标签不符: %v", p.EnumLabels)
			}
			if p.Label != "树形默认展开层级" {
				t.Fatalf("expand_level 标签文案 = %q（应去掉括号说明，由下拉选项自解释）", p.Label)
			}
		}
	}
	// 合法：枚举边界值 0 与 10
	if _, err := schema.NormalizeConfig(json.RawMessage(`{"expand_level": 0}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := schema.NormalizeConfig(json.RawMessage(`{"expand_level": 10}`)); err != nil {
		t.Fatal(err)
	}
	// 越界：11 在范围内但不在枚举 → 报错
	if _, err := schema.NormalizeConfig(json.RawMessage(`{"expand_level": 11}`)); err == nil {
		t.Fatal("expand_level=11 应被枚举校验拒绝")
	}
	// 字符串 "2" 不落库（前端下拉发数值）
	if _, err := schema.NormalizeConfig(json.RawMessage(`{"expand_level": "2"}`)); err == nil {
		t.Fatal("expand_level 字符串值应报错")
	}
	// 多选类型的 expand_level 同样带枚举
	ms := def(t, "multiselect")
	found := false
	for _, p := range ms.ConfigSchema {
		if p.Key == "expand_level" && len(p.Enum) == 11 {
			found = true
		}
	}
	if !found {
		t.Fatal("multiselect 缺少 expand_level 枚举")
	}
}

// TestMaxSelectedEnumConfig 多选「最多可选数」枚举下拉语义（0=不限），
// 数字字段 min/max 带「留空不限」提示。
func TestMaxSelectedEnumConfig(t *testing.T) {
	ms := def(t, "multiselect")
	var p *ConfigParam
	for i := range ms.ConfigSchema {
		if ms.ConfigSchema[i].Key == "max_selected" {
			p = &ms.ConfigSchema[i]
			break
		}
	}
	if p == nil {
		t.Fatal("multiselect 缺少 max_selected 配置项")
	}
	if len(p.Enum) != 21 || p.Enum[0] != "0" || p.Enum[20] != "20" {
		t.Fatalf("max_selected 枚举 = %d 项, want 0..20 共 21 项", len(p.Enum))
	}
	if p.EnumLabels["0"] != "不限" || p.EnumLabels["3"] != "最多 3 项" {
		t.Fatalf("max_selected 标签不符: %v", p.EnumLabels)
	}
	if p.Label != "最多可选数" {
		t.Fatalf("max_selected 标签文案 = %q（0 语义已由下拉自解释）", p.Label)
	}
	// 枚举校验：22 被拒，显式 0（不限）合法
	if _, err := ms.NormalizeConfig(json.RawMessage(`{"max_selected": 22}`)); err == nil {
		t.Fatal("max_selected=22 应被枚举校验拒绝")
	}
	if _, err := ms.NormalizeConfig(json.RawMessage(`{"max_selected": 0}`)); err != nil {
		t.Fatal(err)
	}

	// 数字字段 min/max：留空不限语义以 Hint 呈现
	num := def(t, "number")
	for _, cp := range num.ConfigSchema {
		if cp.Key == "min" || cp.Key == "max" {
			if cp.Hint == "" {
				t.Fatalf("number.%s 缺少「留空不限」提示", cp.Key)
			}
			if cp.Default != nil {
				t.Fatalf("number.%s 不应带默认值（缺键 = 不限制）", cp.Key)
			}
		}
	}
}

// TestFilterableConfigByType 列表筛选开关：能力声明型配置项——仅
// filterableByDefault 中的类型（单选/多选）注册，默认 1；其余类型 schema
// 无此键，NormalizeConfig 按未知键拒绝，ParseConfig 缺键不兜底（后端
// fieldFilterable 按关闭处理）。
func TestFilterableConfigByType(t *testing.T) {
	// 可筛选类型：注册 + 默认 1 + list 分组
	for _, code := range []string{"select", "multiselect"} {
		d := def(t, code)
		var p *ConfigParam
		for i := range d.ConfigSchema {
			if d.ConfigSchema[i].Key == "filterable" {
				p = &d.ConfigSchema[i]
				break
			}
		}
		if p == nil {
			t.Fatalf("类型 %s 缺少 filterable 配置项", code)
		}
		if p.Default != float64(1) || p.Group != "list" {
			t.Fatalf("类型 %s filterable = def:%v group:%q, want 1/list", code, p.Default, p.Group)
		}
	}
	// 其余类型一律不注册；传入该键按未知键拒绝（与 schema 驱动校验一致）
	for _, d := range catalog {
		if filterableByDefault[d.Code] {
			continue
		}
		for _, p := range d.ConfigSchema {
			if p.Key == "filterable" {
				t.Fatalf("类型 %s 不应注册 filterable", d.Code)
			}
		}
		if _, err := d.NormalizeConfig(json.RawMessage(`{"filterable":0}`)); err == nil {
			t.Fatalf("类型 %s 传 filterable 应被未知键拒绝", d.Code)
		}
	}
	// 可筛选类型缺省补 1；显式 0 合法保留
	var m map[string]any
	out, err := def(t, "select").NormalizeConfig(nil)
	if err != nil {
		t.Fatal(err)
	}
	_ = json.Unmarshal([]byte(out), &m)
	if m["filterable"].(float64) != 1 {
		t.Fatalf("select filterable 默认 = %v, want 1", m["filterable"])
	}
	out, err = def(t, "select").NormalizeConfig(json.RawMessage(`{"filterable":0}`))
	if err != nil {
		t.Fatal(err)
	}
	_ = json.Unmarshal([]byte(out), &m)
	if m["filterable"].(float64) != 0 {
		t.Fatalf("select filterable 显式 0 被改写: %v", m["filterable"])
	}
	// ParseConfig 对缺键不兜底（text schema 无此键）——后端缺键按关闭处理
	cfg, err := ParseConfig(def(t, "text"), `{}`)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := cfg["filterable"]; ok {
		t.Fatal("text ParseConfig 不应出现 filterable 键")
	}
}

func TestStyleParamsByType(t *testing.T) {
	// 类型级呈现选项：仅存在呈现分歧的类型注册；枚举与默认值固定
	want := map[string]map[string]struct {
		enum []string
		def  string
	}{
		"image": {
			"print_style":  {[]string{"thumb", "link"}, "thumb"},
			"export_style": {[]string{"name", "link"}, "name"},
		},
		"richtext": {
			"print_style": {[]string{"rich", "plain"}, "rich"},
		},
		"rate": {
			"print_style": {[]string{"text", "stars"}, "text"},
		},
		"color": {
			"print_style":  {[]string{"swatch", "text"}, "swatch"},
			"export_style": {[]string{"text", "fill"}, "text"},
		},
		"url": {
			"print_style":  {[]string{"link", "text"}, "link"},
			"export_style": {[]string{"text", "hyperlink"}, "text"},
		},
		"video":    {"export_style": {[]string{"name", "link"}, "name"}},
		"audio":    {"export_style": {[]string{"name", "link"}, "name"}},
		"document": {"export_style": {[]string{"name", "link"}, "name"}},
		"archive":  {"export_style": {[]string{"name", "link"}, "name"}},
	}
	// 固定形态类型不得注册呈现选项（video 等上传类除外）
	for _, d := range catalog {
		styleKeys := map[string]bool{}
		for _, p := range d.ConfigSchema {
			if p.Key == "print_style" || p.Key == "export_style" {
				styleKeys[p.Key] = true
			}
		}
		expect, registered := want[d.Code]
		if !registered {
			if len(styleKeys) > 0 {
				t.Fatalf("类型 %s 不应有呈现选项，实际注册: %v", d.Code, styleKeys)
			}
			continue
		}
		for key, exp := range expect {
			if !styleKeys[key] {
				t.Fatalf("类型 %s 缺少 %s", d.Code, key)
			}
			for _, p := range d.ConfigSchema {
				if p.Key != key {
					continue
				}
				if !slices.Equal(p.Enum, exp.enum) || p.Default != exp.def {
					t.Fatalf("类型 %s %s = enum:%v def:%v, want enum:%v def:%v",
						d.Code, key, p.Enum, p.Default, exp.enum, exp.def)
				}
				wantGroup := "print"
				if key == "export_style" {
					wantGroup = "export"
				}
				if p.Group != wantGroup {
					t.Fatalf("类型 %s %s 分组 = %q, want %q", d.Code, key, p.Group, wantGroup)
				}
			}
		}
	}
	// 枚举校验：非法取值保存时拒绝，合法取值保留
	if _, err := def(t, "image").NormalizeConfig(json.RawMessage(`{"print_style": "bogus"}`)); err == nil {
		t.Fatal("image print_style=bogus 应拒绝")
	}
	out, err := def(t, "image").NormalizeConfig(json.RawMessage(`{"print_style": "link"}`))
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	_ = json.Unmarshal([]byte(out), &m)
	if m["print_style"] != "link" {
		t.Fatalf("image print_style 显式值被改写: %v", m["print_style"])
	}
}

// ---------- ValidateValue（纯格式） ----------

func TestValidateText(t *testing.T) {
	d := def(t, "text")
	if err := d.ValidateValue("已完成"); err != nil {
		t.Fatal(err)
	}
	if err := d.ValidateValue(strings.Repeat("字", 201)); err == nil {
		t.Fatal("超过默认 200 长度应报错")
	}
}

func TestValidateNumber(t *testing.T) {
	d := def(t, "number")
	for _, ok := range []string{"1", "-3.5", ".5", "100", "1.25"} {
		if err := d.ValidateValue(ok); err != nil {
			t.Fatalf("%q 应通过: %v", ok, err)
		}
	}
	for _, bad := range []string{"1e3", "abc", "", "NaN", "1.2.3", "0x10", "1.234"} {
		if err := d.ValidateValue(bad); err == nil {
			t.Fatalf("%q 应拒绝", bad)
		}
	}
}

func TestValidateDateDatetime(t *testing.T) {
	if err := def(t, "date").ValidateValue("2026-02-30"); err == nil {
		t.Fatal("2026-02-30 应拒绝（不存在日期）")
	}
	if err := def(t, "date").ValidateValue("2026-11-25"); err != nil {
		t.Fatal(err)
	}
	if err := def(t, "datetime").ValidateValue("2026-11-25T08:30:00"); err != nil {
		t.Fatal(err)
	}
	if err := def(t, "datetime").ValidateValue("2026-11-25 08:30:00"); err != nil {
		t.Fatal(err)
	}
	if err := def(t, "datetime").ValidateValue("2026-11-25"); err == nil {
		t.Fatal("datetime 缺时间部分应拒绝")
	}
}

func TestValidateURLEmail(t *testing.T) {
	if err := def(t, "url").ValidateValue("https://example.com/a?b=1"); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"ftp://a.com", "https://", "example.com"} {
		if err := def(t, "url").ValidateValue(bad); err == nil {
			t.Fatalf("url %q 应拒绝", bad)
		}
	}
	if err := def(t, "email").ValidateValue("a.b@example.com"); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"a@b@c", "not-an-email", `"Name" <a@b.com>`} {
		if err := def(t, "email").ValidateValue(bad); err == nil {
			t.Fatalf("email %q 应拒绝", bad)
		}
	}
}

func TestValidateMultiselectParts(t *testing.T) {
	d := def(t, "multiselect")
	if err := d.ValidateValue("day,night"); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"a,,b", "a,a", ""} {
		if err := d.ValidateValue(bad); err == nil {
			t.Fatalf("multiselect %q 应拒绝", bad)
		}
	}
}

func TestValidateUser(t *testing.T) {
	d := def(t, "user")
	if err := d.ValidateValue("1"); err != nil {
		t.Fatal(err)
	}
	if err := d.ValidateValue("1,2,3"); err == nil {
		t.Fatal("默认单选传多值应拒绝")
	}
}

func TestValidateUploadCount(t *testing.T) {
	if err := def(t, "video").ValidateValue("1,2,3,4"); err == nil {
		t.Fatal("视频默认 max_count=3，传 4 个应拒绝")
	}
	if err := def(t, "document").ValidateValue("1,2,3"); err != nil {
		t.Fatal(err)
	}
}

// TestValidateNewTypes 2026-11-29 新增类型矩阵：phone/landline/idcard/time/
// daterange/timerange/color/switch。
func TestValidateNewTypes(t *testing.T) {
	ok := map[string][]string{
		"phone":     {"13800138000", "19912345678"},
		"landline":  {"010-88886666", "0755-1234567", "0755-1234567-801"},
		"time":      {"00:00", "08:30", "23:59"},
		"daterange": {"2026-01-01,2026-01-31", "2026-05-05,2026-05-05"},
		"timerange": {"08:30,17:30", "09:00,09:00"},
		"color":     {"#FF0000", "#00ff00", "#AbCdEf"},
		"switch":    {"1", "0"},
	}
	for code, values := range ok {
		for _, v := range values {
			if err := def(t, code).ValidateValue(v); err != nil {
				t.Errorf("%s 合法值 %q 应放行: %v", code, v, err)
			}
		}
	}

	bad := map[string][]string{
		"phone":     {"12800138000", "1380013800", "138001380001", "138-0013-8000"},
		"landline":  {"13800138000", "010-123456", "755-1234567", "01088886666", "010-12345678-12345678"},
		"time":      {"8:30", "24:00", "08:60", "0830", "08:30:15"},
		"daterange": {"2026-01-01", "2026-01-01,2026-01-31,2026-02-01", "2026-13-01,2026-01-02", "2026-01-31,2026-01-01", "2026-01-01,,2026-01-31"},
		"timerange": {"08:30", "08:30,17:30,22:00", "17:30,08:30", "08:60,09:00"},
		"color":     {"FF0000", "#F00", "#GGGGGG", "#FF00000", "rgb(0,0,0)"},
		"switch":    {"true", "on", "2", "yes", ""},
	}
	for code, values := range bad {
		for _, v := range values {
			if err := def(t, code).ValidateValue(v); err == nil {
				t.Errorf("%s 非法值 %q 应拒绝", code, v)
			}
		}
	}

	// 身份证号：合法样例（校验码按 GB 11643 加权算出）+ 校验码错误/出生日期非法
	idOK := []string{"11010519491231002X", "440524188001010014"}
	for _, v := range idOK {
		if err := def(t, "idcard").ValidateValue(v); err != nil {
			t.Errorf("合法身份证 %q 应放行: %v", v, err)
		}
	}
	if err := def(t, "idcard").ValidateValue("110105194912310021"); err == nil {
		t.Error("校验码错误的身份证应拒绝")
	}
	if err := def(t, "idcard").ValidateValue("11010519501331002X"); err == nil {
		t.Error("出生日期段非法（13 月）的身份证应拒绝")
	}
	if err := def(t, "idcard").ValidateValue("11010519491231002"); err == nil {
		t.Error("17 位身份证应拒绝")
	}
}

// TestValidateRate 评分：0~max 范围、整数/半星步进按配置。
func TestValidateRate(t *testing.T) {
	d := def(t, "rate") // 默认 max=5、不允许半星
	for _, v := range []string{"1", "3", "5", "0"} {
		if err := d.ValidateValue(v); err != nil {
			t.Errorf("默认配置合法评分 %q 应放行: %v", v, err)
		}
	}
	for _, v := range []string{"6", "-1", "3.5", "abc"} {
		if err := d.ValidateValue(v); err == nil {
			t.Errorf("默认配置非法评分 %q 应拒绝", v)
		}
	}

	// 允许半星：0.5 步进放行，0.3 步进拒绝；max 生效
	parsed, err := ParseConfig(d, `{"max":10,"allow_half":1}`)
	if err != nil {
		t.Fatal(err)
	}
	if err := d.validate("7.5", parsed); err != nil {
		t.Fatalf("半星 7.5 应放行: %v", err)
	}
	if err := d.validate("7.3", parsed); err == nil {
		t.Error("7.3 非 0.5 步进应拒绝")
	}
	if err := d.validate("10", parsed); err != nil {
		t.Fatalf("max=10 时 10 分应放行: %v", err)
	}
	if err := d.validate("10.5", parsed); err == nil {
		t.Error("超过 max 应拒绝")
	}

	// 非法配置在字段保存时被 NormalizeConfig 拒绝
	if _, err := d.NormalizeConfig(json.RawMessage(`{"max":11}`)); err == nil {
		t.Fatal("max 超出 1-10 应被拒绝")
	}
}

// TestValidateDateRangeBounds 区间字段不支持唯一（复合值）。
func TestValidateDateRangeUniqueUnsupported(t *testing.T) {
	if def(t, "daterange").SupportsUnique || def(t, "timerange").SupportsUnique || def(t, "switch").SupportsUnique {
		t.Error("区间/是否类型不应支持唯一约束")
	}
}

// TestValidatePatternConfig text/textarea 自定义正则：配置非法正则在保存时拒绝，
// 值不匹配时报「不符合自定义格式规则」。
func TestValidatePatternConfig(t *testing.T) {
	// 非法正则：NormalizeConfig 拒绝（配置即校验）
	if _, err := def(t, "text").NormalizeConfig(json.RawMessage(`{"pattern":"[a-"}`)); err == nil {
		t.Fatal("非法正则配置应被拒绝")
	}
	// 合法正则：值匹配放行、不匹配拒绝
	cfg := `{"max_length":200,"pattern":"^A[0-9]{3}$"}`
	d := def(t, "text")
	parsed, err := ParseConfig(d, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := d.validate("A123", parsed); err != nil {
		t.Fatalf("匹配值应放行: %v", err)
	}
	if err := d.validate("B123", parsed); err == nil || !strings.Contains(err.Error(), "自定义格式") {
		t.Fatalf("不匹配值应报自定义格式错误, got %v", err)
	}
	// 空 pattern 不参与校验
	parsed2, _ := ParseConfig(d, `{"max_length":200}`)
	if err := d.validate("任意文本", parsed2); err != nil {
		t.Fatalf("无 pattern 时应只受长度约束: %v", err)
	}
}

// TestValidateMultiselectMaxSelected 多选上限：max_selected>0 时强制，0 不限。
func TestValidateMultiselectMaxSelected(t *testing.T) {
	d := def(t, "multiselect")
	// 默认不限
	parsed0, _ := ParseConfig(d, `{"layout":"dropdown"}`)
	if err := d.validate("a,b,c,d,e", parsed0); err != nil {
		t.Fatalf("未配置上限应不限: %v", err)
	}
	// 上限 3：3 项放行，4 项拒绝
	parsed3, _ := ParseConfig(d, `{"layout":"dropdown","max_selected":3}`)
	if err := d.validate("a,b,c", parsed3); err != nil {
		t.Fatalf("恰好 3 项应放行: %v", err)
	}
	if err := d.validate("a,b,c,d", parsed3); err == nil || !strings.Contains(err.Error(), "最多选择 3 项") {
		t.Fatalf("4 项应拒绝, got %v", err)
	}
}

// TestLayoutEnumConfig layout 枚举配置：非法值在字段保存时被 NormalizeConfig 拒绝。
func TestLayoutEnumConfig(t *testing.T) {
	if _, err := def(t, "select").NormalizeConfig(json.RawMessage(`{"layout":"grid"}`)); err == nil {
		t.Fatal("select.layout 非法枚举应被拒绝")
	}
	if _, err := def(t, "multiselect").NormalizeConfig(json.RawMessage(`{"layout":"radio"}`)); err == nil {
		t.Fatal("multiselect.layout 不含 radio 应被拒绝")
	}
	out, err := def(t, "select").NormalizeConfig(nil)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(out), &m); err != nil {
		t.Fatal(err)
	}
	if m["layout"] != "dropdown" {
		t.Fatalf("layout 默认值 = %v, want dropdown", m["layout"])
	}
}

// TestNumberStepSuffixConfig 数字步长/单位：step 范围校验、suffix 长度校验。
func TestNumberStepSuffixConfig(t *testing.T) {
	if _, err := def(t, "number").NormalizeConfig(json.RawMessage(`{"step":0}`)); err == nil {
		t.Fatal("step=0 应被拒绝（min 0.01）")
	}
	out, err := def(t, "number").NormalizeConfig(json.RawMessage(`{"step":0.5,"suffix":"万元"}`))
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(out), &m); err != nil {
		t.Fatal(err)
	}
	if m["step"].(float64) != 0.5 || m["suffix"] != "万元" {
		t.Fatalf("step/suffix 规范化错误: %v", m)
	}
}

// TestValidateDateBounds date/datetime 最早/最晚日期约束。
func TestValidateDateBounds(t *testing.T) {
	d := def(t, "date")
	parsed, err := ParseConfig(d, `{"min_date":"2026-01-01","max_date":"2026-12-31"}`)
	if err != nil {
		t.Fatal(err)
	}
	if err := d.validate("2026-06-15", parsed); err != nil {
		t.Fatalf("范围内日期应放行: %v", err)
	}
	if err := d.validate("2025-12-31", parsed); err == nil || !strings.Contains(err.Error(), "早于") {
		t.Fatalf("早于最早日期应拒绝, got %v", err)
	}
	if err := d.validate("2027-01-01", parsed); err == nil || !strings.Contains(err.Error(), "晚于") {
		t.Fatalf("晚于最晚日期应拒绝, got %v", err)
	}

	// datetime：日期粒度约束（T 分隔与空格分隔两种写法）
	dt := def(t, "datetime")
	parsedDT, _ := ParseConfig(dt, `{"min_date":"2026-01-01"}`)
	if err := dt.validate("2026-01-01T08:00:00", parsedDT); err != nil {
		t.Fatalf("datetime 边界日期应放行: %v", err)
	}
	if err := dt.validate("2025-12-31 23:59:59", parsedDT); err == nil {
		t.Fatal("datetime 早于最小日期应拒绝")
	}

	// 非法日期配置在字段保存时被 NormalizeConfig 拒绝
	if _, err := d.NormalizeConfig(json.RawMessage(`{"min_date":"2026/01/01"}`)); err == nil {
		t.Fatal("非 YYYY-MM-DD 的日期配置应被拒绝")
	}
}

// TestValidateURLAndEmailCaps 链接/邮箱长度上限（审计修复）。
func TestValidateURLAndEmailCaps(t *testing.T) {
	if err := def(t, "url").ValidateValue("https://example.com/" + strings.Repeat("a", 2001)); err == nil {
		t.Fatal("超过 2000 字符的链接应拒绝")
	}
	if err := def(t, "url").ValidateValue("https://example.com/ok"); err != nil {
		t.Fatalf("正常链接应放行: %v", err)
	}
	if err := def(t, "email").ValidateValue(strings.Repeat("a", 250) + "@example.com"); err == nil {
		t.Fatal("超过 254 字符的邮箱应拒绝")
	}
	if err := def(t, "email").ValidateValue("user@example.com"); err != nil {
		t.Fatalf("正常邮箱应放行: %v", err)
	}
}

// ---------- 上传 kind 映射 ----------

func TestUploadKind(t *testing.T) {
	if got := def(t, "image").UploadKind(); got != "image" {
		t.Fatalf("image UploadKind = %q", got)
	}
	if got := def(t, "text").UploadKind(); got != "" {
		t.Fatalf("text UploadKind = %q, want 空", got)
	}
}

// ---------- ParseConfig 兜底 ----------

func TestParseConfigFillsDefaults(t *testing.T) {
	cfg, err := ParseConfig(def(t, "number"), `{}`)
	if err != nil {
		t.Fatal(err)
	}
	if cfg["decimal_places"].(float64) != 2 {
		t.Fatalf("decimal_places 默认 = %v", cfg["decimal_places"])
	}
}
