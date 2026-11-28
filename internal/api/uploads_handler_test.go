package api

import (
	"regexp"
	"strings"
	"testing"
)

// TestSanitizeFilename 原始文件名快照：路径穿越剥离、控制字符剔除、空白裁剪。
func TestSanitizeFilename(t *testing.T) {
	cases := []struct{ in, want string }{
		{"../../etc/passwd", "passwd"},                 // 路径取最后一段
		{`..\..\windows\evil.txt`, "evil.txt"},         // 反斜杠按路径分隔符处理
		{"report\n\v\x00final.pdf", "reportfinal.pdf"}, // 控制字符剔除
		{"  spaced.png  ", "spaced.png"},               // 空白裁剪
		{"图 片.jpg", "图 片.jpg"},                         // 普通中文与空格保留
	}
	for _, c := range cases {
		if got := sanitizeFilename(c.in); got != c.want {
			t.Errorf("sanitizeFilename(%q) = %q, want %q", c.in, got, c.want)
		}
	}
	for _, in := range []string{"", "   ", "\x01\x02"} {
		if got := sanitizeFilename(in); got != "" {
			t.Errorf("sanitizeFilename(%q) 应为空, got %q", in, got)
		}
	}
}

// TestSniffAllowed 内容探测：拒绝清单优先（任何 kind），类别前缀其次，
// document/archive 类宽放行（只挡拒绝清单）。
func TestSniffAllowed(t *testing.T) {
	if sniffAllowed("image", "text/html; charset=utf-8") {
		t.Error("HTML 内容任何类别都应拒绝")
	}
	if sniffAllowed("document", "image/svg+xml") {
		t.Error("SVG（XSS 向量）应拒绝")
	}
	if !sniffAllowed("image", "image/png") {
		t.Error("image 类别应放行 image/*")
	}
	if sniffAllowed("image", "video/mp4") {
		t.Error("image 类别不应放行 video/*")
	}
	if !sniffAllowed("document", "application/pdf") {
		t.Error("document 类别应放行非拒绝清单内容")
	}
	if !sniffAllowed("archive", "application/zip") {
		t.Error("archive 类别应放行非拒绝清单内容")
	}
	if !sniffAllowed("audio", "application/ogg") {
		t.Error("audio 类别应放行 application/ogg")
	}
}

// TestIsExecutableMime 强制下载判定：可执行/含 XSS 向量的 MIME。
func TestIsExecutableMime(t *testing.T) {
	for _, m := range []string{"text/html", "application/xhtml+xml", "image/svg+xml", "text/javascript", "application/javascript"} {
		if !isExecutableMime(m) {
			t.Errorf("%s 应判定为可执行", m)
		}
	}
	if isExecutableMime("image/png") || isExecutableMime("application/pdf") {
		t.Error("普通 MIME 不应判定为可执行")
	}
}

// TestRandomStoredName 落盘名：32 位十六进制 + 白名单扩展名，随机不重复。
func TestRandomStoredName(t *testing.T) {
	re := regexp.MustCompile(`^[0-9a-f]{32}\.png$`)
	a, err := randomStoredName("png")
	if err != nil {
		t.Fatalf("randomStoredName: %v", err)
	}
	if !re.MatchString(a) {
		t.Errorf("落盘名格式异常: %q", a)
	}
	b, _ := randomStoredName("png")
	if a == b {
		t.Error("两次生成不应相同")
	}
}

// TestContentDisposition 带 UTF-8 文件名；控制字符被 RFC5987 百分号编码
// （无原始换行 → 无响应头注入），编码失败时回退裸 disposition。
func TestContentDisposition(t *testing.T) {
	got := contentDisposition("inline", "报告.png")
	if !strings.Contains(got, "inline") || !strings.Contains(got, "utf-8") {
		t.Errorf("应含 RFC5987 编码的文件名: %q", got)
	}
	// 换行符被百分号编码，不会以原始字节进入响应头
	encoded := contentDisposition("attachment", "bad\nname.txt")
	if strings.Contains(encoded, "\n") || !strings.Contains(encoded, "%0A") {
		t.Errorf("换行应被安全编码: %q", encoded)
	}
	// disposition 本身非法（含空格非 token）→ 回退裸值
	if got := contentDisposition("bad disposition", "f.txt"); got != "bad disposition" {
		t.Errorf("编码失败应回退裸 disposition, got %q", got)
	}
}
