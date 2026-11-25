package api

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"gitea.f.lijiang.cn/ushow/dutymgr/internal/config"
)

// Uploads 上传文件接口：上传落盘 + 内容下载/预览。
// 安全策略：扩展名+MIME 双白名单、拒绝清单优先、随机落盘文件名、
// file 类强制下载（Content-Disposition: attachment）防存储型 XSS。
type Uploads struct {
	cfg    *config.Config
	handle *sql.DB
}

func NewUploads(cfg *config.Config, handle *sql.DB) *Uploads {
	return &Uploads{cfg: cfg, handle: handle}
}

// 各 kind 允许的扩展名（小写，不含点）。
var uploadExtWhitelist = map[string][]string{
	"image": {"png", "jpg", "jpeg", "gif", "webp"},
	"video": {"mp4", "webm"},
	"audio": {"mp3", "wav", "ogg", "m4a"},
	"file":  {"pdf", "doc", "docx", "xls", "xlsx", "ppt", "pptx", "txt", "zip", "csv"},
}

// 无论 kind 是什么都拒绝的扩展名（可执行 / 脚本 / 含 XSS 向量）。
var uploadDeniedExt = map[string]bool{
	"html": true, "htm": true, "svg": true, "js": true, "mjs": true,
	"exe": true, "bat": true, "cmd": true, "sh": true, "php": true,
	"msi": true, "scr": true, "vbs": true, "ps1": true,
}

// 各 kind 要求的 MIME 探测前缀；file 类只要不在拒绝清单即可。
var uploadMimePrefix = map[string][]string{
	"image": {"image/"},
	"video": {"video/"},
	"audio": {"audio/", "application/ogg"},
}

// Create POST /api/uploads（multipart: file + kind）
func (h *Uploads) Create(w http.ResponseWriter, r *http.Request) {
	up := h.cfg.Security.Upload
	if !up.Enabled {
		Error(w, http.StatusForbidden, "上传功能未启用")
		return
	}
	// 全局请求体硬上限（含 multipart 编码开销余量）
	if up.MaxFileSize > 0 {
		r.Body = http.MaxBytesReader(w, r.Body, int64(up.MaxFileSize)+64<<10)
	}
	if err := r.ParseMultipartForm(8 << 20); err != nil {
		Error(w, http.StatusBadRequest, "上传请求格式错误或超过大小上限")
		return
	}
	defer func() {
		if r.MultipartForm != nil {
			_ = r.MultipartForm.RemoveAll()
		}
	}()

	kind := r.FormValue("kind")
	exts, ok := uploadExtWhitelist[kind]
	if !ok {
		Error(w, http.StatusBadRequest, "无效的上传类别: "+kind)
		return
	}

	file, header, err := r.FormFile("file")
	if err != nil {
		Error(w, http.StatusBadRequest, "缺少上传文件")
		return
	}
	defer file.Close()

	// 原始文件名快照：取路径最后一段并去除控制字符
	originalName := sanitizeFilename(header.Filename)
	if originalName == "" {
		Error(w, http.StatusBadRequest, "文件名为空")
		return
	}
	ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(originalName), "."))
	if ext == "" || uploadDeniedExt[ext] {
		Error(w, http.StatusBadRequest, "不允许的文件类型: ."+ext)
		return
	}
	if !contains(exts, ext) {
		Error(w, http.StatusBadRequest, kind+" 类别不允许的文件类型: ."+ext)
		return
	}

	// 字段级/类别级大小上限（字节）
	maxBytes := int64(up.MaxSizeMB[kind]) << 20
	if maxBytes <= 0 {
		maxBytes = int64(up.MaxFileSize)
	}
	if header.Size > maxBytes {
		Error(w, http.StatusBadRequest, "文件超过大小上限")
		return
	}

	dir := up.Dir
	if err := os.MkdirAll(dir, 0o750); err != nil {
		Error(w, http.StatusInternalServerError, "创建上传目录失败")
		return
	}

	// 先写临时文件，探测内容并确认实际大小后原子改名
	tmp, err := os.CreateTemp(dir, "upload-*")
	if err != nil {
		Error(w, http.StatusInternalServerError, "写入临时文件失败")
		return
	}
	tmpName := tmp.Name()
	size, sniffed, err := func() (int64, string, error) {
		defer tmp.Close()
		sniff := make([]byte, 512)
		n, _ := io.ReadFull(file, sniff)
		head := sniff[:n]
		if _, err := tmp.Write(head); err != nil {
			return 0, "", err
		}
		n64, err := io.Copy(tmp, file)
		return n64 + int64(n), http.DetectContentType(head), err
	}()
	if err != nil {
		_ = os.Remove(tmpName)
		Error(w, http.StatusInternalServerError, "保存文件失败")
		return
	}
	if size > maxBytes {
		_ = os.Remove(tmpName)
		Error(w, http.StatusBadRequest, "文件超过大小上限")
		return
	}
	if !sniffAllowed(kind, sniffed) {
		_ = os.Remove(tmpName)
		Error(w, http.StatusBadRequest, "文件内容与所选类别不符")
		return
	}

	storedName, err := randomStoredName(ext)
	if err != nil {
		_ = os.Remove(tmpName)
		Error(w, http.StatusInternalServerError, "生成文件名失败")
		return
	}
	if err := os.Rename(tmpName, filepath.Join(dir, storedName)); err != nil {
		_ = os.Remove(tmpName)
		Error(w, http.StatusInternalServerError, "保存文件失败")
		return
	}

	res, err := h.handle.Exec(`
		INSERT INTO uploads (stored_name, original_name, mime, size, kind, uploaded_by)
		VALUES (?, ?, ?, ?, ?, ?)`,
		storedName, originalName, sniffed, size, kind, currentUser(r).ID)
	if err != nil {
		_ = os.Remove(filepath.Join(dir, storedName))
		Error(w, http.StatusInternalServerError, "登记上传记录失败")
		return
	}
	id, _ := res.LastInsertId()

	if h.cfg.Audit.Enabled && h.cfg.Audit.RecordDataChanges {
		u := currentUser(r)
		detail, _ := json.Marshal(map[string]any{
			"name": originalName, "size": size, "kind": kind,
		})
		WriteAudit(h.handle, u.ID, u.Username, "upload:create", "upload",
			strconvFormatInt(id), string(detail), clientIP(r), r.UserAgent())
	}

	JSON(w, http.StatusOK, map[string]any{
		"id":   id,
		"name": originalName,
		"size": size,
		"mime": sniffed,
		"url":  "/api/uploads/" + strconvFormatInt(id) + "/content",
	})
}

// BatchMeta GET /api/uploads/batch-meta?ids=1,2,3 —— 批量取文件元数据
// （登记表格/详情展示原始文件名用，登录即可）。
func (h *Uploads) BatchMeta(w http.ResponseWriter, r *http.Request) {
	idsRaw := strings.Split(r.URL.Query().Get("ids"), ",")
	if len(idsRaw) > 100 {
		Error(w, http.StatusBadRequest, "一次最多查询 100 个文件")
		return
	}
	ids := make([]int64, 0, len(idsRaw))
	seen := map[int64]bool{}
	for _, s := range idsRaw {
		id, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
		if err != nil || id <= 0 || seen[id] {
			continue
		}
		seen[id] = true
		ids = append(ids, id)
	}
	if len(ids) == 0 {
		JSON(w, http.StatusOK, []any{})
		return
	}
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	rows, err := h.handle.Query(
		`SELECT id, original_name, kind FROM uploads WHERE id IN (`+placeholders+`)`, args...)
	if err != nil {
		Error(w, http.StatusInternalServerError, "查询文件元数据失败")
		return
	}
	defer rows.Close()
	type meta struct {
		ID   int64  `json:"id"`
		Name string `json:"name"`
		Kind string `json:"kind"`
	}
	items := []meta{}
	for rows.Next() {
		var m meta
		if err := rows.Scan(&m.ID, &m.Name, &m.Kind); err != nil {
			Error(w, http.StatusInternalServerError, "读取文件元数据失败")
			return
		}
		items = append(items, m)
	}
	if err := rows.Err(); err != nil {
		Error(w, http.StatusInternalServerError, "读取文件元数据失败")
		return
	}
	JSON(w, http.StatusOK, items)
}

// Content GET /api/uploads/{id}/content —— 流式返回文件内容（登录即可访问）。
func (h *Uploads) Content(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		Error(w, http.StatusBadRequest, "无效的文件 ID")
		return
	}
	var storedName, originalName, mimeType, kind string
	err = h.handle.QueryRow(
		`SELECT stored_name, original_name, mime, kind FROM uploads WHERE id = ?`, id).
		Scan(&storedName, &originalName, &mimeType, &kind)
	if err == sql.ErrNoRows {
		Error(w, http.StatusNotFound, "文件不存在")
		return
	} else if err != nil {
		Error(w, http.StatusInternalServerError, "读取文件记录失败")
		return
	}
	// stored_name 由服务端生成，仍防御性校验防路径穿越
	if storedName == "" || filepath.Base(storedName) != storedName || strings.Contains(storedName, `\`) {
		Error(w, http.StatusNotFound, "文件不存在")
		return
	}

	f, err := os.Open(filepath.Join(h.cfg.Security.Upload.Dir, storedName))
	if err != nil {
		Error(w, http.StatusNotFound, "文件不存在")
		return
	}
	defer f.Close()

	if mimeType == "" {
		mimeType = mime.TypeByExtension(filepath.Ext(storedName))
		if mimeType == "" {
			mimeType = "application/octet-stream"
		}
	}
	disposition := "inline"
	if kind == "file" || isExecutableMime(mimeType) {
		disposition = "attachment"
	}
	name := originalName
	if name == "" {
		name = storedName
	}
	w.Header().Set("Content-Type", mimeType)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Disposition", contentDisposition(disposition, name))
	http.ServeContent(w, r, "", time.Time{}, f)
}

// ---------- 内部辅助 ----------

func sniffAllowed(kind, sniffed string) bool {
	for _, denied := range []string{"text/html", "application/xhtml+xml", "image/svg+xml"} {
		if strings.HasPrefix(sniffed, denied) {
			return false
		}
	}
	prefixes, ok := uploadMimePrefix[kind]
	if !ok { // file 类：不在拒绝清单即放行
		return true
	}
	for _, p := range prefixes {
		if strings.HasPrefix(sniffed, p) {
			return true
		}
	}
	return false
}

func isExecutableMime(mimeType string) bool {
	for _, denied := range []string{"text/html", "application/xhtml+xml", "image/svg+xml", "text/javascript", "application/javascript"} {
		if strings.HasPrefix(mimeType, denied) {
			return true
		}
	}
	return false
}

// sanitizeFilename 取路径最后一段、去除控制字符与空白裁剪。
func sanitizeFilename(name string) string {
	name = filepath.Base(strings.ReplaceAll(name, `\`, `/`))
	var b strings.Builder
	for _, r := range name {
		if r < 0x20 || r == 0x7f {
			continue
		}
		b.WriteRune(r)
	}
	return strings.TrimSpace(b.String())
}

func randomStoredName(ext string) (string, error) {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf) + "." + ext, nil
}

// contentDisposition 生成带 UTF-8 文件名的 Content-Disposition；
// 文件名含非法字符导致 RFC 编码失败时回退通用值。
func contentDisposition(disposition, filename string) string {
	if cd := mime.FormatMediaType(disposition, map[string]string{"filename": filename}); cd != "" {
		return cd
	}
	return disposition
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}
