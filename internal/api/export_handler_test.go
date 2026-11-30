package api

import (
	"strings"
	"testing"
)

// TestExportFilename 导出文件名清洗：非法字符剔除、去重复后缀、限长、空回退。
func TestExportFilename(t *testing.T) {
	cases := []struct{ in, wantPrefix, wantSuffix string }{
		{"信息记录", "信息记录", ".xlsx"},
		{"报告.xlsx", "报告", ".xlsx"},                     // 不产生 .xlsx.xlsx
		{`a/b\c:d*e?f"g<h>i|j`, "abcdefghij", ".xlsx"}, // Windows 非法字符剔除
	}
	for _, c := range cases {
		got := exportFilename(c.in, "fallback.xlsx", ".xlsx")
		if !strings.HasPrefix(got, c.wantPrefix) || !strings.HasSuffix(got, c.wantSuffix) {
			t.Errorf("exportFilename(%q) = %q, want %q…%q", c.in, got, c.wantPrefix, c.wantSuffix)
		}
	}
	if got := exportFilename("", "默认_2026.xlsx", ".xlsx"); got != "默认_2026.xlsx" {
		t.Errorf("空名应回退 fallback, got %q", got)
	}
	if got := exportFilename(strings.Repeat("长", 150), "f.xlsx", ".xlsx"); len([]rune(strings.TrimSuffix(got, ".xlsx"))) != 100 {
		t.Errorf("超长应截断到 100 字符（不含后缀）, got %d", len([]rune(strings.TrimSuffix(got, ".xlsx"))))
	}
	if got := exportFilename("  ", "fallback.xlsx", ".xlsx"); got != "fallback.xlsx" {
		t.Errorf("纯空白应回退, got %q", got)
	}
	// .doc 后缀：同样不产生 xx.doc.doc
	if got := exportFilename("详情.doc", "回退.doc", ".doc"); got != "详情.doc" {
		t.Errorf("doc 后缀不应重复, got %q", got)
	}
}
