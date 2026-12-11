package api

import (
	"bytes"
	"os"
	"path/filepath"
	"regexp"
	"sort"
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

// TestPurgeUploadsSkipsWhileReferenceInFlight 并发写入尚未提交时，清扫不得
// 删除它引用的附件：引用扫描与删行同处一个 BEGIN IMMEDIATE 写事务，写锁被
// 占用时整体跳过（宁留孤儿，不误删在用文件）；引用提交后扫描必须可见。
func TestPurgeUploadsSkipsWhileReferenceInFlight(t *testing.T) {
	handle := newSMaintDB(t)
	cfg := newSMaintCfg(t)
	dir := cfg.Security.Upload.Dir
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "orphan.png"), bytes.Repeat([]byte("x"), 100), 0o600); err != nil {
		t.Fatal(err)
	}

	// 另一连接开启写事务，引用 u1（孤儿候选）但尚未提交
	tx, err := handle.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(`INSERT INTO entries (id, registry_type_id, created_by, updated_by) VALUES (2, 1, 1, 1)`); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(`INSERT INTO entry_values (entry_id, field_id, value) VALUES (2, 10, '1')`); err != nil {
		t.Fatal(err)
	}
	// 引用表与字段值同事务写入（生产由 entries 创建/更新维护）
	if _, err := tx.Exec(
		`INSERT INTO entry_upload_refs (upload_id, entry_id, field_id) VALUES (1, 2, 10)`); err != nil {
		t.Fatal(err)
	}

	purged, reclaimed := purgeUploads(handle, dir, map[int64]bool{1: true})
	if purged != 0 || reclaimed != 0 {
		t.Fatalf("写锁被占用时清扫应整体跳过, got %d/%d", purged, reclaimed)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	// 引用已提交：扫描必须看见它，u1 的行与文件都不得被清
	if purged, _ := purgeUploads(handle, dir, map[int64]bool{1: true}); purged != 0 {
		t.Fatalf("已提交引用可见时不得清扫, got %d", purged)
	}
	var n int
	if err := handle.QueryRow(`SELECT COUNT(*) FROM uploads WHERE id = 1`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("在用附件行不得被清扫: %v (%d)", err, n)
	}
	if _, err := os.Stat(filepath.Join(dir, "orphan.png")); err != nil {
		t.Fatalf("在用附件文件不得被删除: %v", err)
	}
}

// TestUploadsStillExist 写事务内的附件存在性复核：全部存在 → true；
// 任一缺失（并发清扫已提交）→ false；空集合 → true。
func TestUploadsStillExist(t *testing.T) {
	handle := newSMaintDB(t)
	tx, err := handle.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if ok, err := uploadsStillExist(tx, []int64{1, 2, 3}); err != nil || !ok {
		t.Fatalf("全部存在应返回 true: %v (%v)", ok, err)
	}
	if ok, err := uploadsStillExist(tx, []int64{1, 999}); err != nil || ok {
		t.Fatalf("含缺失 id 应返回 false: %v (%v)", ok, err)
	}
	if ok, err := uploadsStillExist(tx, nil); err != nil || !ok {
		t.Fatalf("空集合应返回 true: %v (%v)", ok, err)
	}
}

// TestNewUploadRefsOnlyNewIDs 只复核本次新增引用的附件：存量值里已引用的
// id（哪怕附件早已被清）不得阻塞保存。
func TestNewUploadRefsOnlyNewIDs(t *testing.T) {
	enabled := []Field{
		{ID: 10, FieldType: "image"},
		{ID: 11, FieldType: "text"},
	}
	old := map[int64]string{10: "1"}
	got := newUploadRefs(enabled, map[int64]string{10: "1,2,3", 11: "文本"}, old)
	sort.Slice(got, func(i, j int) bool { return got[i] < got[j] })
	if len(got) != 2 || got[0] != 2 || got[1] != 3 {
		t.Fatalf("应只返回新增引用 [2 3], got %v", got)
	}
	if ids := newUploadRefs(enabled, map[int64]string{10: "1"}, old); len(ids) != 0 {
		t.Fatalf("未新增引用应返回空, got %v", ids)
	}
	if ids := newUploadRefs(enabled, map[int64]string{10: "2"}, nil); len(ids) != 1 || ids[0] != 2 {
		t.Fatalf("新建记录应复核全部引用, got %v", ids)
	}
}
