package fields

import (
	"regexp"
	"testing"
)

// TestInstantREConsistency 即时校验正则（instant_re）与类型目录的一致性：
//  1. 目录中声明的全部正则可编译（RE2 子集即 JS RegExp 可用，环视等 Go/JS
//     都不支持的语法会在编译期暴露）；
//  2. 六个纯格式类类型必须声明——防止新增格式类类型时漏配（漏配的后果是
//     前端失去即时反馈，只剩服务端 400，属回归面）。
func TestInstantREConsistency(t *testing.T) {
	for _, def := range Catalog() {
		if def.InstantRE == "" {
			continue
		}
		if _, err := regexp.Compile(def.InstantRE); err != nil {
			t.Errorf("类型 %s 的 instant_re 编译失败: %v", def.Code, err)
		}
	}
	for _, code := range []string{"url", "email", "phone", "landline", "idcard", "color"} {
		def, ok := Get(code)
		if !ok {
			t.Fatalf("类型 %s 不在目录中", code)
		}
		if def.InstantRE == "" {
			t.Errorf("格式类类型 %s 应声明 instant_re（前端即时校验镜像）", code)
		}
	}
}

// TestInstantREMirror 即时正则与服务端 validate 的行为镜像：同一组样本在两端
// 判定一致。url/email 服务端用标准库解析器（url.Parse / mail.ParseAddress），
// 正则只是保守近似，样本取两端判定必然相同的值；idcard 服务端在格式之外
// 还校验校验码与出生段（增强层），不参与镜像，仅校验格式层一致。
func TestInstantREMirror(t *testing.T) {
	cases := []struct {
		code         string
		valid, bad   string
		mirrorServer bool
	}{
		{"url", "https://example.com/a?b=1", "example.com", true},
		{"email", "a.b+c@example.com", "not-an-email", true},
		{"phone", "13912345678", "12345678901", true},
		{"landline", "010-88886666", "12345678", true},
		{"color", "#A1B2C3", "red", true},
		{"idcard", "11010519491231002X", "123", false},
	}
	for _, c := range cases {
		def, ok := Get(c.code)
		if !ok || def.InstantRE == "" {
			t.Fatalf("类型 %s 缺失 instant_re", c.code)
		}
		re := regexp.MustCompile(def.InstantRE)
		if !re.MatchString(c.valid) {
			t.Errorf("%s: 即时正则应匹配合法样本 %s", c.code, c.valid)
		}
		if re.MatchString(c.bad) {
			t.Errorf("%s: 即时正则不应匹配非法样本 %s", c.code, c.bad)
		}
		if !c.mirrorServer {
			continue
		}
		if err := def.validate(c.valid, nil); err != nil {
			t.Errorf("%s: 服务端校验应放行 %s: %v", c.code, c.valid, err)
		}
		if err := def.validate(c.bad, nil); err == nil {
			t.Errorf("%s: 服务端校验应拒绝 %s", c.code, c.bad)
		}
	}
}
