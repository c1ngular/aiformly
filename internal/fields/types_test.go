package fields

import (
	"encoding/json"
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
