package api

import (
	"bytes"
	"database/sql"
	"encoding/binary"
	"encoding/json"
	"hash/crc32"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/c1ngular/aiformly/internal/config"
	"github.com/c1ngular/aiformly/internal/db"
	"github.com/c1ngular/aiformly/internal/middleware"
	"github.com/c1ngular/aiformly/internal/permissions"
	"github.com/c1ngular/aiformly/migrations"

	_ "modernc.org/sqlite"
)

// newSUploadsPM 权限矩阵（附件访问校验依赖：上传者本人 OR 可见引用记录）。
func newSUploadsPM(t *testing.T, handle *sql.DB) *permissions.Manager {
	t.Helper()
	pm, err := permissions.NewManager(handle)
	if err != nil {
		t.Fatalf("加载权限矩阵: %v", err)
	}
	return pm
}

// newSUploadsDB 建内存库并全量迁移，预置三条上传元数据（Content/BatchMeta 用）。
func newSUploadsDB(t *testing.T) *sql.DB {
	t.Helper()
	handle, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("打开内存库: %v", err)
	}
	t.Cleanup(func() { handle.Close() })
	if err := db.Migrate(handle, migrations.FS); err != nil {
		t.Fatalf("全量迁移: %v", err)
	}
	if _, err := handle.Exec(`INSERT INTO users (id, username, password_hash, display_name)
		VALUES (1, 'alice', 'x', '阿花')`); err != nil {
		t.Fatalf("预置用户: %v", err)
	}
	if _, err := handle.Exec(`INSERT INTO uploads (id, stored_name, original_name, mime, size, kind, uploaded_by) VALUES
		(1, 'aaaa1111.png', '截图.png', 'image/png', 100, 'image', 1),
		(2, 'bbbb2222.pdf', '报告.pdf', 'application/pdf', 200, 'document', 1),
		(3, 'cccc3333.zip', '打包.zip', 'application/zip', 300, 'archive', 1)`); err != nil {
		t.Fatalf("预置上传: %v", err)
	}
	return handle
}

// newSUploadsCfg 上传配置：启用、目录与上限落在临时目录（image 1MB）。
func newSUploadsCfg(t *testing.T) *config.Config {
	t.Helper()
	return &config.Config{
		Security: config.SecurityConfig{
			Upload: config.UploadConfig{
				Enabled:     true,
				Dir:         filepath.Join(t.TempDir(), "uploads"),
				MaxFileSize: 2 << 20, // 2MB
				MaxSizeMB:   map[string]int{"image": 1, "document": 1, "video": 1, "audio": 1, "archive": 1},
			},
		},
	}
}

// newSPNG 构造最小合法 PNG（签名 + IHDR + IEND，含 CRC），
// http.DetectContentType 按魔数识别为 image/png。
func newSPNG() []byte {
	var buf bytes.Buffer
	buf.Write([]byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a})
	chunk := func(typ string, data []byte) {
		var head [4]byte
		binary.BigEndian.PutUint32(head[:], uint32(len(data)))
		buf.Write(head[:])
		buf.WriteString(typ)
		buf.Write(data)
		binary.BigEndian.PutUint32(head[:], crc32.ChecksumIEEE(append([]byte(typ), data...)))
		buf.Write(head[:])
	}
	ihdr := make([]byte, 13)
	binary.BigEndian.PutUint32(ihdr[0:4], 1) // 宽
	binary.BigEndian.PutUint32(ihdr[4:8], 1) // 高
	ihdr[8] = 8                              // 位深
	ihdr[9] = 6                              // RGBA
	chunk("IHDR", ihdr)
	chunk("IEND", nil)
	return buf.Bytes()
}

// newSMultipartFile 构造 multipart 请求体：file 字段（可为空文件名）+ 附加表单字段。
func newSMultipartFile(t *testing.T, filename string, content []byte, fields map[string]string) (*bytes.Buffer, string) {
	t.Helper()
	body := &bytes.Buffer{}
	w := multipart.NewWriter(body)
	for k, v := range fields {
		if err := w.WriteField(k, v); err != nil {
			t.Fatalf("写表单字段: %v", err)
		}
	}
	fw, err := w.CreateFormFile("file", filename)
	if err != nil {
		t.Fatalf("创建表单文件: %v", err)
	}
	if _, err := fw.Write(content); err != nil {
		t.Fatalf("写文件内容: %v", err)
	}
	if err := w.Close(); err != nil {
		t.Fatalf("关闭 multipart: %v", err)
	}
	return body, w.FormDataContentType()
}

// newSUploadsCreate 调用 Create 并返回响应记录器。
func newSUploadsCreate(t *testing.T, h *Uploads, filename string, content []byte, fields map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	body, ctype := newSMultipartFile(t, filename, content, fields)
	req := httptest.NewRequest(http.MethodPost, "/api/uploads", body)
	req.Header.Set("Content-Type", ctype)
	req = req.WithContext(middleware.ContextWithUser(req.Context(),
		&middleware.User{ID: 1, Role: middleware.RoleNormal, Username: "alice"}))
	rec := httptest.NewRecorder()
	h.Create(rec, req)
	return rec
}

// TestUploadsCreatePNGSuccess 合法 PNG 上传：响应字段、落盘文件、入库记录。
func TestUploadsCreatePNGSuccess(t *testing.T) {
	handle := newSUploadsDB(t)
	cfg := newSUploadsCfg(t)
	h := NewUploads(cfg, handle, newSUploadsPM(t, handle))
	png := newSPNG()

	rec := newSUploadsCreate(t, h, "截图 一.png", png, map[string]string{"kind": "image"})
	if rec.Code != http.StatusOK {
		t.Fatalf("上传应 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var resp struct {
		ID   int64  `json:"id"`
		Name string `json:"name"`
		Size int64  `json:"size"`
		Mime string `json:"mime"`
		URL  string `json:"url"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("解析响应: %v", err)
	}
	if resp.ID <= 0 {
		t.Errorf("id = %d, 应为正", resp.ID)
	}
	if resp.Name != "截图 一.png" {
		t.Errorf("name = %q, want 原始文件名快照", resp.Name)
	}
	if resp.Size != int64(len(png)) {
		t.Errorf("size = %d, want %d", resp.Size, len(png))
	}
	if resp.Mime != "image/png" {
		t.Errorf("mime = %q, want image/png", resp.Mime)
	}
	if resp.URL != "/api/uploads/"+strconvFormatInt(resp.ID)+"/content" {
		t.Errorf("url = %q", resp.URL)
	}

	// 入库记录与磁盘文件一致
	var stored, original, mime string
	var size int64
	if err := handle.QueryRow(
		`SELECT stored_name, original_name, mime, size FROM uploads WHERE id = ?`, resp.ID).
		Scan(&stored, &original, &mime, &size); err != nil {
		t.Fatalf("查上传记录: %v", err)
	}
	if original != "截图 一.png" || mime != "image/png" || size != int64(len(png)) {
		t.Errorf("入库 = %s/%s/%d", original, mime, size)
	}
	if !strings.HasSuffix(stored, ".png") || strings.ContainsAny(stored, "/\\") {
		t.Errorf("落盘名异常: %q", stored)
	}
	data, err := os.ReadFile(filepath.Join(cfg.Security.Upload.Dir, stored))
	if err != nil {
		t.Fatalf("读落盘文件: %v", err)
	}
	if !bytes.Equal(data, png) {
		t.Error("落盘内容应与上传内容一致")
	}
}

// TestUploadsCreateOversize 超限拒绝：字段级上限与请求体硬上限两层。
func TestUploadsCreateOversize(t *testing.T) {
	handle := newSUploadsDB(t)
	cfg := newSUploadsCfg(t) // MaxFileSize=2MB, image=1MB
	h := NewUploads(cfg, handle, newSUploadsPM(t, handle))

	// 字段级：1.5MB > image 1MB，但 < 请求硬上限 2MB+64KiB → 流式读到超限即拒绝
	big := append(newSPNG(), bytes.Repeat([]byte{0}, 1<<20+512<<10)...)
	rec := newSUploadsCreate(t, h, "big.png", big, map[string]string{"kind": "image"})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("超字段上限应 400, got %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "文件超过大小上限") {
		t.Errorf("错误文案异常: %s", rec.Body.String())
	}

	// 请求体硬上限：小文件 + 3MB 附加字段 > 2MB+64KiB → multipart 读取失败
	rec = newSUploadsCreate(t, h, "ok.png", newSPNG(),
		map[string]string{"kind": "image", "pad": strings.Repeat("x", 3<<20)})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("超请求上限应 400, got %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "上传请求格式错误或超过大小上限") {
		t.Errorf("错误文案异常: %s", rec.Body.String())
	}
	// 两次失败都不应残留落盘文件
	entries, _ := os.ReadDir(cfg.Security.Upload.Dir)
	for _, e := range entries {
		t.Errorf("失败上传不应落盘: %s", e.Name())
	}
}

// TestUploadsCreateDeniedTypes 各类拒绝：可执行扩展名、kind 白名单外扩展名、
// 内容与类别不符（HTML 伪装 PNG）、无效 kind、缺文件、空文件名。
func TestUploadsCreateDeniedTypes(t *testing.T) {
	handle := newSUploadsDB(t)
	cfg := newSUploadsCfg(t)
	h := NewUploads(cfg, handle, newSUploadsPM(t, handle))

	cases := []struct {
		name    string
		file    string
		content []byte
		fields  map[string]string
		hint    string
	}{
		{"exe", "evil.exe", []byte("MZ"), map[string]string{"kind": "document"}, "可执行扩展名"},
		{"gif-in-document", "movie.gif", []byte("GIF8"), map[string]string{"kind": "document"}, "kind 白名单外扩展名"},
		{"html-disguise", "page.png", []byte("<html><body>x</body></html>"), map[string]string{"kind": "image"}, "HTML 内容伪装 PNG"},
		{"bad-kind", "a.png", newSPNG(), map[string]string{"kind": "hacker"}, "无效 kind"},
		{"no-kind", "a.png", newSPNG(), map[string]string{}, "缺 kind"},
	}
	for _, c := range cases {
		rec := newSUploadsCreate(t, h, c.file, c.content, c.fields)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s（%s）应 400, got %d: %s", c.name, c.hint, rec.Code, rec.Body.String())
		}
	}
	// 缺文件字段：仅 kind 的 multipart
	body2 := &bytes.Buffer{}
	w := multipart.NewWriter(body2)
	_ = w.WriteField("kind", "image")
	w.Close()
	req := httptest.NewRequest(http.MethodPost, "/api/uploads", body2)
	req.Header.Set("Content-Type", w.FormDataContentType())
	req = req.WithContext(middleware.ContextWithUser(req.Context(), &middleware.User{ID: 1}))
	rec := httptest.NewRecorder()
	h.Create(rec, req)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "缺少上传文件") {
		t.Errorf("缺文件应 400, got %d: %s", rec.Code, rec.Body.String())
	}
	// 空文件名：Go multipart 将空 filename 视为普通表单值 → 等价于缺文件
	rec = newSUploadsCreate(t, h, "", newSPNG(), map[string]string{"kind": "image"})
	if rec.Code != http.StatusBadRequest {
		t.Errorf("空文件名应 400, got %d: %s", rec.Code, rec.Body.String())
	}
}

// TestUploadsCreateDisabled 上传功能关闭 → 403。
func TestUploadsCreateDisabled(t *testing.T) {
	handle := newSUploadsDB(t)
	cfg := newSUploadsCfg(t)
	cfg.Security.Upload.Enabled = false
	h := NewUploads(cfg, handle, newSUploadsPM(t, handle))
	rec := newSUploadsCreate(t, h, "a.png", newSPNG(), map[string]string{"kind": "image"})
	if rec.Code != http.StatusForbidden {
		t.Fatalf("关闭上传应 403, got %d: %s", rec.Code, rec.Body.String())
	}
}

type newSUploadMeta struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
	Kind string `json:"kind"`
}

// urlQueryEscape 查询参数转义（含空格/逗号场景）。
func urlQueryEscape(s string) string {
	return strings.ReplaceAll(strings.ReplaceAll(s, " ", "%20"), ",", "%2C")
}

// TestUploadsBatchMeta 批量元数据：去重/垃圾段忽略、空集返回 []、
// 超过 100 个 ID 拒绝。
func TestUploadsBatchMeta(t *testing.T) {
	handle := newSUploadsDB(t)
	h := NewUploads(newSUploadsCfg(t), handle, newSUploadsPM(t, handle))

	call := func(ids string) (*httptest.ResponseRecorder, []newSUploadMeta) {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/api/uploads/batch-meta?ids="+urlQueryEscape(ids), nil)
		req = req.WithContext(middleware.ContextWithUser(req.Context(), &middleware.User{ID: 1}))
		rec := httptest.NewRecorder()
		h.BatchMeta(rec, req)
		var items []newSUploadMeta
		if rec.Code == http.StatusOK {
			if err := json.Unmarshal(rec.Body.Bytes(), &items); err != nil {
				t.Fatalf("解析响应: %v: %s", err, rec.Body.String())
			}
		}
		return rec, items
	}

	rec, items := call("1,3")
	if rec.Code != http.StatusOK || len(items) != 2 {
		t.Fatalf("ids=1,3 → %d 条, want 2: %s", len(items), rec.Body.String())
	}
	if items[0].ID != 1 || items[0].Name != "截图.png" || items[0].Kind != "image" {
		t.Errorf("首项 = %+v", items[0])
	}
	if items[1].ID != 3 || items[1].Kind != "archive" {
		t.Errorf("次项 = %+v", items[1])
	}

	// 空格/垃圾段/重复 id 容错
	_, items = call(" 2 , xyz , 2 , -1 , 0 ")
	if len(items) != 1 || items[0].ID != 2 || items[0].Kind != "document" {
		t.Errorf("容错解析 = %+v, want 仅 id 2", items)
	}
	// 空参数 → 空数组
	rec, items = call("")
	if rec.Code != http.StatusOK || items == nil || len(items) != 0 {
		t.Errorf("空 ids 应返回空数组, got %s", rec.Body.String())
	}
	// 不存在 id → 空数组
	rec, items = call("999")
	if rec.Code != http.StatusOK || len(items) != 0 {
		t.Errorf("不存在 id 应返回空数组, got %s", rec.Body.String())
	}
	// 超过 100 个 → 400
	var sb strings.Builder
	for i := 0; i < 101; i++ {
		if i > 0 {
			sb.WriteString(",")
		}
		sb.WriteString(strconvFormatInt(int64(i + 1)))
	}
	if rec, _ := call(sb.String()); rec.Code != http.StatusBadRequest {
		t.Errorf("101 个 id 应 400, got %d", rec.Code)
	}
}

// TestUploadsContent 内容访问：内联/强制下载、404 与非法 ID。
func TestUploadsContent(t *testing.T) {
	handle := newSUploadsDB(t)
	cfg := newSUploadsCfg(t)
	if err := os.MkdirAll(cfg.Security.Upload.Dir, 0o750); err != nil {
		t.Fatalf("建上传目录: %v", err)
	}
	png := newSPNG()
	for name, content := range map[string][]byte{
		"aaaa1111.png": png,
		"bbbb2222.pdf": []byte("%PDF-1.4 dummy"),
		"cccc3333.zip": []byte("PK\x03\x04 dummy"),
	} {
		if err := os.WriteFile(filepath.Join(cfg.Security.Upload.Dir, name), content, 0o600); err != nil {
			t.Fatalf("写文件 %s: %v", name, err)
		}
	}
	h := NewUploads(cfg, handle, newSUploadsPM(t, handle))

	call := func(id string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/api/uploads/"+id+"/content", nil)
		req.SetPathValue("id", id)
		req = req.WithContext(middleware.ContextWithUser(req.Context(), &middleware.User{ID: 1}))
		rec := httptest.NewRecorder()
		h.Content(rec, req)
		return rec
	}

	// image 类：内联预览
	rec := call("1")
	if rec.Code != http.StatusOK {
		t.Fatalf("应 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); ct != "image/png" {
		t.Errorf("Content-Type = %q, want image/png", ct)
	}
	if rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Error("应带 nosniff")
	}
	if cd := rec.Header().Get("Content-Disposition"); !strings.HasPrefix(cd, "inline") {
		t.Errorf("image 类应内联: %q", cd)
	}
	if !bytes.Equal(rec.Body.Bytes(), png) {
		t.Error("响应体应与文件内容一致")
	}

	// document/archive 类：强制下载防 XSS
	for _, id := range []string{"2", "3"} {
		rec := call(id)
		if rec.Code != http.StatusOK {
			t.Fatalf("id %s 应 200, got %d: %s", id, rec.Code, rec.Body.String())
		}
		if cd := rec.Header().Get("Content-Disposition"); !strings.HasPrefix(cd, "attachment") {
			t.Errorf("id %s 应强制下载, got %q", id, cd)
		}
	}

	// 文件不存在 → 404
	if rec := call("999"); rec.Code != http.StatusNotFound {
		t.Errorf("不存在应 404, got %d", rec.Code)
	}
	// 非法 ID → 400
	if rec := call("abc"); rec.Code != http.StatusBadRequest {
		t.Errorf("非法 ID 应 400, got %d", rec.Code)
	}
	// 磁盘文件被删 → 404
	if err := os.Remove(filepath.Join(cfg.Security.Upload.Dir, "aaaa1111.png")); err != nil {
		t.Fatalf("删文件: %v", err)
	}
	if rec := call("1"); rec.Code != http.StatusNotFound {
		t.Errorf("磁盘缺失应 404, got %d", rec.Code)
	}
}

// TestUploadsCreateFileBeforeKind file part 先于 kind 到达时：先按全局上限接收，
// 循环结束后仍按类别上限复核并拒绝（不得因字段顺序绕过类别上限），且不留临时文件。
func TestUploadsCreateFileBeforeKind(t *testing.T) {
	handle := newSUploadsDB(t)
	cfg := newSUploadsCfg(t) // MaxFileSize=2MB, image=1MB
	h := NewUploads(cfg, handle, newSUploadsPM(t, handle))

	body := &bytes.Buffer{}
	w := multipart.NewWriter(body)
	fw, err := w.CreateFormFile("file", "big.png")
	if err != nil {
		t.Fatalf("创建表单文件: %v", err)
	}
	// PNG 头 + 1MB 填充：超过 image 1MB 上限，但低于全局 2MB
	content := append(newSPNG(), bytes.Repeat([]byte("x"), 1<<20)...)
	if _, err := fw.Write(content); err != nil {
		t.Fatalf("写文件内容: %v", err)
	}
	if err := w.WriteField("kind", "image"); err != nil {
		t.Fatalf("写表单字段: %v", err)
	}
	if err := w.Close(); err != nil {
		t.Fatalf("关闭 multipart: %v", err)
	}

	req := httptest.NewRequest(http.MethodPost, "/api/uploads", body)
	req.Header.Set("Content-Type", w.FormDataContentType())
	req = req.WithContext(middleware.ContextWithUser(req.Context(),
		&middleware.User{ID: 1, Role: middleware.RoleNormal, Username: "alice"}))
	rec := httptest.NewRecorder()
	h.Create(rec, req)

	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "文件超过大小上限") {
		t.Fatalf("file 先到时仍应按类别上限拒绝, got %d: %s", rec.Code, rec.Body.String())
	}
	entries, err := os.ReadDir(cfg.Security.Upload.Dir)
	if err != nil {
		t.Fatalf("读上传目录: %v", err)
	}
	if len(entries) != 0 {
		t.Errorf("失败路径不应残留临时文件: %v", entries)
	}
}
