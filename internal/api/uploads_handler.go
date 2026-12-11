package api

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/c1ngular/aiformly/internal/config"
	"github.com/c1ngular/aiformly/internal/fields"
	"github.com/c1ngular/aiformly/internal/permissions"
	"github.com/c1ngular/aiformly/internal/policy"
)

// Uploads 上传文件接口：上传落盘 + 内容下载/预览。
// 安全策略：扩展名+MIME 双白名单、拒绝清单优先、随机落盘文件名、
// file 类强制下载（Content-Disposition: attachment）防存储型 XSS。
//
// 访问控制：附件是「被记录引用的共享资源」，id 为自增整数，
// 因此下载与元数据接口必须按 internal/policy 收口——上传者本人，
// 或存在对该用户可见的引用记录。不做校验时任意登录用户可枚举下载
// 他人记录乃至 view=deny 类型的附件。
type Uploads struct {
	cfg    *config.Config
	handle *sql.DB
	pm     *permissions.Manager
}

func NewUploads(cfg *config.Config, handle *sql.DB, pm *permissions.Manager) *Uploads {
	return &Uploads{cfg: cfg, handle: handle, pm: pm}
}

// pol 按当前 pm 构造判定器（不缓存，避免 pm 替换/重载后持有旧引用）。
func (h *Uploads) pol() *policy.Policy { return policy.New(h.handle, h.pm) }

// 各 kind 允许的扩展名（小写，不含点）。
var uploadExtWhitelist = map[string][]string{
	"image": {"png", "jpg", "jpeg", "gif", "webp"},
	"video": {"mp4", "webm"},
	"audio": {"mp3", "wav", "ogg", "m4a"},
	"document": {
		"pdf", "doc", "docx", "xls", "xlsx", "ppt", "pptx", "txt", "csv", "md",
	},
	"archive": {"zip", "7z", "rar", "tar", "gz", "tgz", "bz2", "xz"},
}

// 无论 kind 是什么都拒绝的扩展名（可执行 / 脚本 / 含 XSS 向量）。
var uploadDeniedExt = map[string]bool{
	"html": true, "htm": true, "svg": true, "js": true, "mjs": true,
	"exe": true, "bat": true, "cmd": true, "sh": true, "php": true,
	"msi": true, "scr": true, "vbs": true, "ps1": true,
}

// 各 kind 要求的 MIME 探测前缀；document/archive 类只要不在拒绝清单即可。
var uploadMimePrefix = map[string][]string{
	"image": {"image/"},
	"video": {"video/"},
	"audio": {"audio/", "application/ogg"},
}

// headSniffer 记录写入流的前 512 字节，供 http.DetectContentType 探测内容类型。
type headSniffer struct {
	head []byte
}

func (s *headSniffer) Write(p []byte) (int, error) {
	if remain := 512 - len(s.head); remain > 0 {
		if remain > len(p) {
			remain = len(p)
		}
		s.head = append(s.head, p[:remain]...)
	}
	return len(p), nil
}

// Create POST /api/uploads（multipart: file + kind）
//
// 流式逐 part 处理：kind 先到时立即按类别上限截断，超限文件不会整份落到磁盘
// （旧实现 ParseMultipartForm 会先把整个 body 落到临时文件，再按类别判大小——
// 攻击者用 5MB 上限的 image 类别也能把 200MB 级 body 写满磁盘）。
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
	mr, err := r.MultipartReader()
	if err != nil {
		Error(w, http.StatusBadRequest, "上传请求格式错误或超过大小上限")
		return
	}

	dir := up.Dir
	if err := os.MkdirAll(dir, 0o750); err != nil {
		Error(w, http.StatusInternalServerError, "创建上传目录失败")
		return
	}

	var (
		kind         string
		originalName string
		sniffed      string
		size         int64
		tmpName      string
		haveFile     bool
	)
	// 任何失败路径都不留临时文件（改名成功后清空 tmpName）
	defer func() {
		if tmpName != "" {
			_ = os.Remove(tmpName)
		}
	}()

	for {
		part, perr := mr.NextPart()
		if errors.Is(perr, io.EOF) {
			break
		}
		if perr != nil {
			Error(w, http.StatusBadRequest, "上传请求格式错误或超过大小上限")
			return
		}
		switch part.FormName() {
		case "kind":
			b, _ := io.ReadAll(io.LimitReader(part, 1024))
			kind = strings.TrimSpace(string(b))
		case "file":
			if haveFile {
				break // 忽略重复的 file part
			}
			haveFile = true
			// 原始文件名快照：取路径最后一段并去除控制字符
			originalName = sanitizeFilename(part.FileName())
			// 类别已知则按类别上限截断，否则先按全局上限接收，循环结束后再按类别复核
			limit := int64(up.MaxFileSize)
			if _, ok := uploadExtWhitelist[kind]; ok {
				if mb := int64(up.MaxSizeMB[kind]); mb > 0 {
					limit = mb << 20
				}
			}
			tmp, terr := os.CreateTemp(dir, "upload-*")
			if terr != nil {
				part.Close()
				Error(w, http.StatusInternalServerError, "写入临时文件失败")
				return
			}
			tmpName = tmp.Name()
			sniff := &headSniffer{}
			n, cerr := func() (int64, error) {
				defer tmp.Close()
				// 多读 1 字节用于判定超限：读到 limit+1 即停止落盘
				return io.Copy(io.MultiWriter(tmp, sniff), io.LimitReader(part, limit+1))
			}()
			sniffed = http.DetectContentType(sniff.head)
			size = n
			if cerr != nil {
				// 读 body 途中撞到全局请求体硬上限：按请求超限处理（非服务端故障）
				var maxErr *http.MaxBytesError
				if errors.As(cerr, &maxErr) {
					Error(w, http.StatusBadRequest, "上传请求格式错误或超过大小上限")
					return
				}
				Error(w, http.StatusInternalServerError, "保存文件失败")
				return
			}
			if size > limit {
				// 已超上限（多读了 1 字节）：立即拒绝，不再把剩余 body 读完。
				// 类别未知时用的是全局上限，超它必然超出任何类别上限。
				part.Close()
				Error(w, http.StatusBadRequest, "文件超过大小上限")
				return
			}
		}
		part.Close()
	}
	if kind == "" {
		kind = strings.TrimSpace(r.URL.Query().Get("kind")) // 兼容 kind 走查询串的客户端
	}

	exts, ok := uploadExtWhitelist[kind]
	if !ok {
		Error(w, http.StatusBadRequest, "无效的上传类别: "+kind)
		return
	}
	if !haveFile {
		Error(w, http.StatusBadRequest, "缺少上传文件")
		return
	}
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
	if size > maxBytes {
		Error(w, http.StatusBadRequest, "文件超过大小上限")
		return
	}
	if !sniffAllowed(kind, sniffed) {
		Error(w, http.StatusBadRequest, "文件内容与所选类别不符")
		return
	}

	storedName, err := randomStoredName(ext)
	if err != nil {
		Error(w, http.StatusInternalServerError, "生成文件名失败")
		return
	}
	if err := os.Rename(tmpName, filepath.Join(dir, storedName)); err != nil {
		Error(w, http.StatusInternalServerError, "保存文件失败")
		return
	}
	tmpName = "" // 已原子改名，defer 不再清理

	res, err := h.handle.Exec(`
		INSERT INTO uploads (stored_name, original_name, mime, size, kind, uploaded_by)
		VALUES (?, ?, ?, ?, ?, ?)`,
		storedName, originalName, sniffed, size, kind, currentUser(r).ID)
	if err != nil {
		_ = os.Remove(filepath.Join(dir, storedName))
		Error(w, http.StatusInternalServerError, "写入上传记录失败")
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
// （记录表格/详情展示原始文件名用）。
// 仅返回当前用户可访问的附件（见 Uploads 访问控制说明）；不可访问的 id
// 静默剔除，不泄漏其存在性。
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
	u := currentUser(r)
	allowed := make([]int64, 0, len(ids))
	for _, id := range ids {
		ok, err := h.pol().CanAccessUpload(u.ID, u.Role, id)
		if err != nil {
			Error(w, http.StatusInternalServerError, "校验附件权限失败")
			return
		}
		if ok {
			allowed = append(allowed, id)
		}
	}
	if len(allowed) == 0 {
		JSON(w, http.StatusOK, []any{})
		return
	}
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(allowed)), ",")
	args := make([]any, len(allowed))
	for i, id := range allowed {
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

// Content GET /api/uploads/{id}/content —— 流式返回文件内容。
// 访问控制见 Uploads 说明：上传者本人，或存在对该用户可见的引用记录。
// 无权访问一律 404（不用 403），避免成为「附件 id 是否存在」的枚举探针。
func (h *Uploads) Content(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		Error(w, http.StatusBadRequest, "无效的文件 ID")
		return
	}
	u := currentUser(r)
	allowed, err := h.pol().CanAccessUpload(u.ID, u.Role, id)
	if err != nil {
		Error(w, http.StatusInternalServerError, "校验附件权限失败")
		return
	}
	if !allowed {
		Error(w, http.StatusNotFound, "文件不存在")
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
	// 文档/压缩包类一律强制下载（防存储型 XSS，且浏览器内联预览需求低）；
	// 媒体类仅在 MIME 不含可执行向量时内联预览
	if kind == "document" || kind == "archive" || isExecutableMime(mimeType) {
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

// ---------- 附件引用表（迁移 0029）与孤儿上传清理 ----------

// 填报值里只存 upload id（逗号分隔，无外键），删除记录或更新附件不会
// 级联到 uploads；此处提供引用判定 + 清理。策略：宁留孤儿，不误删在用文件。
// 引用关系已归一化到 entry_upload_refs（记录创建/更新同事务维护，记录/字段
// 删除靠外键级联），判定与清扫都走索引，不再扫描 entry_values。

// uploadIDsInValue 解析上传类字段值（逗号分隔 upload id 串）。
func uploadIDsInValue(v string) map[int64]bool {
	ids := map[int64]bool{}
	for _, p := range strings.Split(v, ",") {
		if n, err := strconv.ParseInt(strings.TrimSpace(p), 10, 64); err == nil && n > 0 {
			ids[n] = true
		}
	}
	return ids
}

// replaceUploadRefs 在写事务内按本次提交重写该记录的附件引用：先删该记录
// 「启用字段」上的旧引用（与 entry_values 的删除范围一致），再写入新引用。
// 记录/字段删除靠外键级联；停用字段的存量值与引用保持不动。
func replaceUploadRefs(tx *sql.Tx, entryID, typeID int64, enabled []Field, clean map[int64]string) error {
	if _, err := tx.Exec(`
		DELETE FROM entry_upload_refs WHERE entry_id = ?
		  AND field_id IN (SELECT id FROM fields WHERE registry_type_id = ? AND enabled = 1)`,
		entryID, typeID); err != nil {
		return err
	}
	for _, f := range enabled {
		def, ok := fields.Get(f.FieldType)
		if !ok || def.UploadKind() == "" {
			continue
		}
		for id := range uploadIDsInValue(clean[f.ID]) {
			if _, err := tx.Exec(
				`INSERT OR IGNORE INTO entry_upload_refs (upload_id, entry_id, field_id) VALUES (?, ?, ?)`,
				id, entryID, f.ID); err != nil {
				return err
			}
		}
	}
	return nil
}

// entryUploadIDs 取若干信息记录引用的 upload id 集合（删除记录前调用，
// 用于删除后判定孤儿上传）。
func entryUploadIDs(db *sql.DB, entryIDs []int64) (map[int64]bool, error) {
	out := map[int64]bool{}
	if len(entryIDs) == 0 {
		return out, nil
	}
	ph := strings.TrimSuffix(strings.Repeat("?,", len(entryIDs)), ",")
	args := make([]any, 0, len(entryIDs))
	for _, id := range entryIDs {
		args = append(args, id)
	}
	rows, err := db.Query(
		`SELECT DISTINCT upload_id FROM entry_upload_refs WHERE entry_id IN (`+ph+`)`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out[id] = true
	}
	return out, rows.Err()
}

// purgeUploads 清理不再被任何记录引用的上传：候选集中仍被引用的 id 剔除，
// 其余删行并尽力删除磁盘文件。
//
// 并发安全：引用扫描与删行必须在同一个写事务（BEGIN IMMEDIATE）内完成。
// 否则「扫描判定无引用」与「删除行/文件」之间，另一事务可以插入新的引用，
// 使仍在用的附件被永久删除。写锁保证引用方要么先提交（扫描能看见），
// 要么在清扫提交后写入（其事务内的存在性复核会失败，见 uploadsStillExist）。
// 引用扫描或删行失败时整体跳过（宁留孤儿，不误删在用文件）。
// 磁盘文件在事务提交后删除（事务内删文件无法回滚），删除失败只记日志。
// 返回实际清理的行数与回收的磁盘字节（跳过时为 0）。
func purgeUploads(db *sql.DB, dir string, candidates map[int64]bool) (purged int, reclaimed int64) {
	if len(candidates) == 0 || dir == "" {
		return 0, 0
	}
	ctx := context.Background()
	// 专用连接上显式 BEGIN IMMEDIATE：deferred 事务要先读后写，读快照之后
	// 若有并发写入提交，写锁升级会直接失败；提前拿写锁可保证「扫描 → 删行」
	// 之间不可能插入新引用。
	conn, err := db.Conn(ctx)
	if err != nil {
		log.Printf("孤儿上传清扫跳过（获取连接失败）: %v", err)
		return 0, 0
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, `BEGIN IMMEDIATE`); err != nil {
		log.Printf("孤儿上传清扫跳过（获取写锁失败）: %v", err)
		return 0, 0
	}
	committed := false
	defer func() {
		if !committed {
			if _, err := conn.ExecContext(ctx, `ROLLBACK`); err != nil {
				log.Printf("孤儿上传清扫回滚失败: %v", err)
			}
		}
	}()

	// 仍被引用的 id 从候选集剔除（引用关系走 entry_upload_refs，不再全表扫 entry_values）
	rows, err := conn.QueryContext(ctx, `SELECT DISTINCT upload_id FROM entry_upload_refs`)
	if err != nil {
		log.Printf("孤儿上传清扫跳过（引用扫描失败）: %v", err)
		return 0, 0
	}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			log.Printf("孤儿上传清扫跳过（引用扫描读取失败）: %v", err)
			return 0, 0
		}
		delete(candidates, id)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		log.Printf("孤儿上传清扫跳过（引用扫描读取失败）: %v", err)
		return 0, 0
	}
	rows.Close()
	if len(candidates) == 0 {
		return 0, 0
	}

	ids := make([]any, 0, len(candidates))
	for id := range candidates {
		ids = append(ids, id)
	}
	ph := strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")
	metaRows, err := conn.QueryContext(ctx,
		`SELECT stored_name FROM uploads WHERE id IN (`+ph+`)`, ids...)
	if err != nil {
		log.Printf("孤儿上传清扫跳过（读取上传记录失败）: %v", err)
		return 0, 0
	}
	var stored []string
	for metaRows.Next() {
		var name string
		if err := metaRows.Scan(&name); err != nil {
			metaRows.Close()
			log.Printf("孤儿上传清扫跳过（读取上传记录失败）: %v", err)
			return 0, 0
		}
		stored = append(stored, name)
	}
	if err := metaRows.Err(); err != nil {
		metaRows.Close()
		log.Printf("孤儿上传清扫跳过（读取上传记录失败）: %v", err)
		return 0, 0
	}
	metaRows.Close()
	if len(stored) == 0 {
		return 0, 0
	}
	if _, err := conn.ExecContext(ctx, `DELETE FROM uploads WHERE id IN (`+ph+`)`, ids...); err != nil {
		log.Printf("孤儿上传清扫跳过（删除上传记录失败）: %v", err)
		return 0, 0
	}
	if _, err := conn.ExecContext(ctx, `COMMIT`); err != nil {
		log.Printf("孤儿上传清扫跳过（提交失败）: %v", err)
		return 0, 0
	}
	committed = true

	// 行已提交，磁盘文件随后删除；失败只记日志（行已删，残留文件需人工清理）
	for _, name := range stored {
		// stored_name 由服务端生成，仍防御性校验防路径穿越
		if name == "" || filepath.Base(name) != name || strings.Contains(name, `\`) {
			continue
		}
		p := filepath.Join(dir, name)
		var size int64
		if st, err := os.Stat(p); err == nil {
			size = st.Size()
		}
		if err := os.Remove(p); err != nil {
			if !errors.Is(err, os.ErrNotExist) {
				log.Printf("删除孤儿上传文件 %s 失败（上传记录已删除，文件残留需人工清理）: %v", p, err)
			}
			continue
		}
		purged++
		reclaimed += size
	}
	return purged, reclaimed
}

// newUploadRefs 返回本次提交新增引用的 upload id。old 中已引用的 id 不复核：
// 历史遗留的悬挂引用（附件早已被清）不得阻塞保存，只有本次新增的引用
// 才要求附件仍存在。
func newUploadRefs(enabled []Field, clean, old map[int64]string) []int64 {
	seen := map[int64]bool{}
	ids := []int64{}
	for _, f := range enabled {
		def, ok := fields.Get(f.FieldType)
		if !ok || def.UploadKind() == "" {
			continue
		}
		oldIDs := uploadIDsInValue(old[f.ID])
		for id := range uploadIDsInValue(clean[f.ID]) {
			if oldIDs[id] || seen[id] {
				continue
			}
			seen[id] = true
			ids = append(ids, id)
		}
	}
	return ids
}

// uploadsStillExist 在写事务内复核 upload id 仍存在。与 purgeUploads 的
// BEGIN IMMEDIATE 写锁配合：清扫先提交时，本次写入必须失败，而不是留下
// 指向已删附件（行与磁盘文件都已消失）的悬挂引用。
func uploadsStillExist(tx *sql.Tx, ids []int64) (bool, error) {
	if len(ids) == 0 {
		return true, nil
	}
	ph := strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	var n int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM uploads WHERE id IN (`+ph+`)`, args...).Scan(&n); err != nil {
		return false, err
	}
	return n == len(ids), nil
}

// ---------- 内部辅助 ----------

func sniffAllowed(kind, sniffed string) bool {
	for _, denied := range []string{"text/html", "application/xhtml+xml", "image/svg+xml"} {
		if strings.HasPrefix(sniffed, denied) {
			return false
		}
	}
	prefixes, ok := uploadMimePrefix[kind]
	if !ok { // document/archive 类：不在拒绝清单即放行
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

// sanitizeFilename 取路径最后一段、去除控制字符与空白裁剪；
// 空名与路径特殊段（"." / ".."）统一归空，由调用方以"文件名为空"拒绝。
func sanitizeFilename(name string) string {
	name = filepath.Base(strings.ReplaceAll(name, `\`, `/`))
	if name == "." || name == ".." {
		return ""
	}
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
