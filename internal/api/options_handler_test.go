package api

import "testing"

// TestValidateOptionBody 选项 label/value 校验：非空、禁逗号（半/全角，多选存储分隔符）。
func TestValidateOptionBody(t *testing.T) {
	if msg := validateOptionBody("正常", "normal"); msg != "" {
		t.Errorf("合法选项不应报错: %s", msg)
	}
	for _, c := range []struct{ label, value string }{
		{"", "v"},    // label 空
		{"  ", "v"},  // label 纯空白
		{"L", ""},    // value 空
		{"L", "  "},  // value 纯空白
		{"L", "a,b"}, // 半角逗号
		{"L", "a，b"}, // 全角逗号
	} {
		if msg := validateOptionBody(c.label, c.value); msg == "" {
			t.Errorf("label=%q value=%q 应报错", c.label, c.value)
		}
	}
}
