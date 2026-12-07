package api

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/c1ngular/aiformly/internal/middleware"
)

// TestNewEEntryDocFileLinks Word 导出的文件下载链接（fileLinksHTML 全链路）：
// 附件字段（document）值里的每个 upload id 渲染为「原始文件名 + 绝对地址」链接，
// 多值逐行 <br> 连接、未知 id 回退「文件#id」。
func TestNewEEntryDocFileLinks(t *testing.T) {
	handle := newEEntriesDB(t)
	// e1 的附件字段 f4 引用上传 1（合同.pdf）与 2（截图.png），带空格测裁剪
	if _, err := handle.Exec(
		`INSERT INTO entry_values (entry_id, field_id, value) VALUES (1, 4, '1, 2')`); err != nil {
		t.Fatalf("预置附件值: %v", err)
	}
	// e2 引用不存在的上传 9：链接文本回退「文件#9」
	if _, err := handle.Exec(
		`INSERT INTO entry_values (entry_id, field_id, value) VALUES (2, 4, '9')`); err != nil {
		t.Fatalf("预置失效附件值: %v", err)
	}
	x := newEExport(t, handle)
	admin := &middleware.User{ID: 1, Role: middleware.RoleSystemAdmin}

	body := getEDocBody(t, x, admin, "1", "")
	for _, frag := range []string{
		`<a href="http://example.com/api/uploads/1/content">合同.pdf</a>`,
		`<a href="http://example.com/api/uploads/2/content">截图.png</a>`,
	} {
		if !strings.Contains(body, frag) {
			t.Errorf("导出正文应含下载链接 %q", frag)
		}
	}
	// 两个链接逐行输出：同行内 <br> 连接
	if !strings.Contains(body, `合同.pdf</a><br><a href="http://example.com/api/uploads/2/content"`) {
		t.Errorf("多附件应以 <br> 连接, body=%s", body)
	}

	// 失效引用：链接仍指向端点，文本回退「文件#9」
	body = getEDocBody(t, x, admin, "2", "")
	if !strings.Contains(body, `<a href="http://example.com/api/uploads/9/content">文件#9</a>`) {
		t.Errorf("未知上传应回退文件#9, body=%s", body)
	}
}

// TestNewEFileLinksHTML fileLinksHTML 直测：多值裁剪空白、空段跳过、
// labeler 命中原始文件名、未命中回退「文件#id」。
func TestNewEFileLinksHTML(t *testing.T) {
	handle := newEEntriesDB(t)
	d := &docRenderer{
		handle: handle,
		labeler: &labeler{uploads: map[string]string{
			"1": "合同.pdf", "2": "截图.png",
		}},
		baseURL: "http://example.com",
	}
	got := d.fileLinksHTML("1, 2 ,")
	want := `<a href="http://example.com/api/uploads/1/content">合同.pdf</a>` +
		`<br><a href="http://example.com/api/uploads/2/content">截图.png</a>`
	if got != want {
		t.Errorf("fileLinksHTML = %q, want %q", got, want)
	}
	// 空/纯空白值：无链接输出
	if got := d.fileLinksHTML(""); got != "" {
		t.Errorf("空值 = %q, want 空串", got)
	}
	if got := d.fileLinksHTML(" , "); got != "" {
		t.Errorf("纯空白段 = %q, want 空串", got)
	}
}

// TestNewEEntryDocImageLinkStyle 图片字段 link 打印形态：走 fileLinksHTML
// 输出文件名链接而非内嵌 base64（与 imageHTML 缩略图形态相对）。
func TestNewEEntryDocImageLinkStyle(t *testing.T) {
	handle := newEEntriesDB(t)
	// 预置一张真图（可内嵌）以证明 link 形态确实绕开 imageHTML：
	// 若误走 imageHTML，会输出 <img> 而非链接
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "b2.png"), []byte("fake-png"), 0o644); err != nil {
		t.Fatalf("写上传文件: %v", err)
	}
	d := &docRenderer{
		handle:    handle,
		labeler:   &labeler{uploads: map[string]string{"2": "截图.png"}},
		baseURL:   "http://example.com",
		uploadDir: dir,
	}
	fd := fieldBrief{
		FieldType: "image",
		Storage:   "file",
		Config:    map[string]any{"print_style": "link"},
	}
	got := d.cellHTML(fd, "2")
	if strings.Contains(got, "<img") {
		t.Errorf("link 形态不应内嵌图片: %s", got)
	}
	if got != `<a href="http://example.com/api/uploads/2/content">截图.png</a>` {
		t.Errorf("link 形态应输出文件名链接: %q", got)
	}

	// 对照：image 缺省形态（print_style 空）走内嵌——fixture 的上传 2
	// 落盘名 '../evil.png' 触发路径穿越防御会退化为链接，改成本法落盘名
	if _, err := handle.Exec(
		`UPDATE uploads SET stored_name = 'b2.png' WHERE id = 2`); err != nil {
		t.Fatalf("改落盘名: %v", err)
	}
	got = d.cellHTML(fieldBrief{FieldType: "image", Storage: "file"}, "2")
	if !strings.Contains(got, `<img src="data:image/png;base64,`) {
		t.Errorf("缺省形态应内嵌 base64: %s", got)
	}
}
