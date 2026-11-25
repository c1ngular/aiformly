package api

import (
	"database/sql"
	"net/http"
	"regexp"
	"strings"
	"unicode/utf8"

	"gitea.f.lijiang.cn/ushow/dutymgr/internal/auth"
	"gitea.f.lijiang.cn/ushow/dutymgr/internal/config"
	"gitea.f.lijiang.cn/ushow/dutymgr/internal/middleware"
)

// 手机号：1 开头的 11 位数字
var phoneRE = regexp.MustCompile(`^1\d{10}$`)

// Users 用户管理接口（仅管理员）。
// 用户无法自助注册，全部由管理员创建；角色分 admin / normal 两级，
// 管理员可随时升降级。内置管理员「系统」不可删除/停用/降级。
type Users struct {
	cfg    *config.Config
	handle *sql.DB
}

func NewUsers(cfg *config.Config, handle *sql.DB) *Users {
	return &Users{cfg: cfg, handle: handle}
}

type userRow struct {
	ID          int64  `json:"id"`
	Username    string `json:"username"`
	DisplayName string `json:"display_name"`
	Email       string `json:"email"`
	Phone       string `json:"phone"`
	Role        string `json:"role"`
	Status      string `json:"status"`
	IsBuiltin   bool   `json:"is_builtin"`
	LastLoginAt string `json:"last_login_at"`
	CreatedAt   string `json:"created_at"`
}

const userSelect = `
	SELECT id, username, display_name, email, phone, role, status, is_builtin,
	       COALESCE(last_login_at, ''), created_at
	FROM users`

// List GET /api/users
func (h *Users) List(w http.ResponseWriter, r *http.Request) {
	rows, err := h.handle.Query(userSelect + ` ORDER BY is_builtin DESC, id`)
	if err != nil {
		Error(w, http.StatusInternalServerError, "查询用户失败")
		return
	}
	defer rows.Close()

	items := []userRow{}
	for rows.Next() {
		var u userRow
		if err := rows.Scan(&u.ID, &u.Username, &u.DisplayName, &u.Email, &u.Phone,
			&u.Role, &u.Status, &u.IsBuiltin, &u.LastLoginAt, &u.CreatedAt); err != nil {
			Error(w, http.StatusInternalServerError, "读取用户失败")
			return
		}
		items = append(items, u)
	}
	if err := rows.Err(); err != nil {
		Error(w, http.StatusInternalServerError, "读取用户失败")
		return
	}
	JSON(w, http.StatusOK, map[string]any{"items": items})
}

// Create POST /api/users —— 管理员创建用户（可指定密码，缺省生成随机密码）。
func (h *Users) Create(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Username    string `json:"username"`
		Password    string `json:"password"`
		DisplayName string `json:"display_name"`
		Email       string `json:"email"`
		Phone       string `json:"phone"`
		Role        string `json:"role"`
	}
	if err := Decode(r, &body); err != nil {
		Error(w, http.StatusBadRequest, err.Error())
		return
	}
	body.Username = strings.TrimSpace(body.Username)
	if body.Username == "" || !validUsername(body.Username) {
		Error(w, http.StatusBadRequest, "用户名只能包含中文、字母、数字、_、-、.，长度 1-64")
		return
	}
	body.DisplayName = strings.TrimSpace(body.DisplayName)
	if body.DisplayName == "" {
		Error(w, http.StatusBadRequest, "请填写姓名")
		return
	}
	if !phoneRE.MatchString(body.Phone) {
		Error(w, http.StatusBadRequest, "手机号格式不正确（1 开头的 11 位数字）")
		return
	}
	if body.Role == "" {
		body.Role = middleware.RoleNormal
	}
	if body.Role != middleware.RoleAdmin && body.Role != middleware.RoleNormal {
		Error(w, http.StatusBadRequest, "角色只能是 admin 或 normal")
		return
	}
	// 内置管理员用户名保留，防止绕过保护逻辑
	if body.Username == middleware.RoleBuiltin {
		Error(w, http.StatusBadRequest, "该用户名保留，不能使用")
		return
	}

	if len(body.Password) < 6 {
		Error(w, http.StatusBadRequest, "密码长度至少 6 位")
		return
	}
	hash, err := auth.HashPassword(body.Password, h.cfg.Security.PasswordHash)
	if err != nil {
		Error(w, http.StatusInternalServerError, "密码加密失败")
		return
	}

	res, err := h.handle.Exec(`
		INSERT INTO users (username, password_hash, display_name, email, phone, role)
		VALUES (?, ?, ?, ?, ?, ?)`,
		body.Username, hash, strings.TrimSpace(body.DisplayName), body.Email, body.Phone, body.Role)
	if isUniqueViolation(err) {
		Error(w, http.StatusConflict, "用户名已存在")
		return
	}
	if err != nil {
		Error(w, http.StatusInternalServerError, "创建用户失败")
		return
	}
	id, _ := res.LastInsertId()

	if h.cfg.Audit.Enabled && h.cfg.Audit.RecordDataChanges {
		actor := currentUser(r)
		WriteAudit(h.handle, actor.ID, actor.Username, "user:create", "user",
			strconvFormatInt(id), "role="+body.Role, clientIP(r), r.UserAgent())
	}
	JSON(w, http.StatusOK, map[string]any{"id": id, "status": "ok"})
}

// Update PUT /api/users/{id} —— 编辑用户资料/角色/状态（管理员）。
func (h *Users) Update(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		Error(w, http.StatusBadRequest, "无效的用户 ID")
		return
	}
	var body struct {
		DisplayName string `json:"display_name"`
		Email       string `json:"email"`
		Phone       string `json:"phone"`
		Status      string `json:"status"`
		Role        string `json:"role"`
	}
	if err := Decode(r, &body); err != nil {
		Error(w, http.StatusBadRequest, err.Error())
		return
	}
	if body.Status != "active" && body.Status != "disabled" {
		Error(w, http.StatusBadRequest, "状态只能是 active 或 disabled")
		return
	}
	if body.Role != middleware.RoleAdmin && body.Role != middleware.RoleNormal {
		Error(w, http.StatusBadRequest, "角色只能是 admin 或 normal")
		return
	}
	body.DisplayName = strings.TrimSpace(body.DisplayName)
	if body.DisplayName == "" {
		Error(w, http.StatusBadRequest, "请填写姓名")
		return
	}
	if !phoneRE.MatchString(body.Phone) {
		Error(w, http.StatusBadRequest, "手机号格式不正确（1 开头的 11 位数字）")
		return
	}

	// 内置管理员不可停用/降级
	var isBuiltin bool
	var oldStatus, oldRole string
	if err := h.handle.QueryRow(
		`SELECT is_builtin, status, role FROM users WHERE id = ?`, id).
		Scan(&isBuiltin, &oldStatus, &oldRole); err != nil {
		if err == sql.ErrNoRows {
			Error(w, http.StatusNotFound, "用户不存在")
			return
		}
		Error(w, http.StatusInternalServerError, "查询用户失败")
		return
	}
	if isBuiltin && (body.Status != "active" || body.Role != middleware.RoleAdmin) {
		Error(w, http.StatusForbidden, "内置管理员不可停用或降级")
		return
	}

	if _, err := h.handle.Exec(`
		UPDATE users SET display_name = ?, email = ?, phone = ?, status = ?, role = ?,
		                 updated_at = datetime('now')
		WHERE id = ?`,
		strings.TrimSpace(body.DisplayName), body.Email, body.Phone, body.Status, body.Role, id); err != nil {
		Error(w, http.StatusInternalServerError, "更新用户失败")
		return
	}
	// 停用用户时立即踢出全部会话
	if oldStatus == "active" && body.Status == "disabled" {
		_ = auth.DeleteSessionsByUser(h.handle, id)
	}

	if h.cfg.Audit.Enabled && h.cfg.Audit.RecordDataChanges {
		actor := currentUser(r)
		WriteAudit(h.handle, actor.ID, actor.Username, "user:update", "user", strconvFormatInt(id),
			"role:"+oldRole+"->"+body.Role+","+oldStatus+"->"+body.Status, clientIP(r), r.UserAgent())
	}
	JSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// ResetPassword PUT /api/users/{id}/password —— 管理员重置用户密码。
func (h *Users) ResetPassword(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		Error(w, http.StatusBadRequest, "无效的用户 ID")
		return
	}
	var body struct {
		NewPassword string `json:"new_password"`
	}
	if err := Decode(r, &body); err != nil {
		Error(w, http.StatusBadRequest, err.Error())
		return
	}
	if len(body.NewPassword) < 6 {
		Error(w, http.StatusBadRequest, "密码长度至少 6 位")
		return
	}
	hash, err := auth.HashPassword(body.NewPassword, h.cfg.Security.PasswordHash)
	if err != nil {
		Error(w, http.StatusInternalServerError, "密码加密失败")
		return
	}
	res, err := h.handle.Exec(`
		UPDATE users SET password_hash = ?, failed_login_attempts = 0, locked_until = NULL,
		                 updated_at = datetime('now')
		WHERE id = ?`, hash, id)
	if err != nil {
		Error(w, http.StatusInternalServerError, "重置密码失败")
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		Error(w, http.StatusNotFound, "用户不存在")
		return
	}
	// 重置密码后踢出该用户全部会话
	_ = auth.DeleteSessionsByUser(h.handle, id)

	if h.cfg.Audit.Enabled && h.cfg.Audit.RecordDataChanges {
		actor := currentUser(r)
		WriteAudit(h.handle, actor.ID, actor.Username, "user:reset_password", "user",
			strconvFormatInt(id), "", clientIP(r), r.UserAgent())
	}
	JSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// Delete DELETE /api/users/{id}
func (h *Users) Delete(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		Error(w, http.StatusBadRequest, "无效的用户 ID")
		return
	}
	u := currentUser(r)
	if id == u.ID {
		Error(w, http.StatusBadRequest, "不能删除自己")
		return
	}
	var isBuiltin bool
	var username string
	if err := h.handle.QueryRow(
		`SELECT is_builtin, username FROM users WHERE id = ?`, id).
		Scan(&isBuiltin, &username); err != nil {
		if err == sql.ErrNoRows {
			Error(w, http.StatusNotFound, "用户不存在")
			return
		}
		Error(w, http.StatusInternalServerError, "查询用户失败")
		return
	}
	if isBuiltin {
		Error(w, http.StatusForbidden, "内置管理员不可删除")
		return
	}
	// 登记记录的外键引用创建人，直接删除会破坏数据归属
	var entryCount int
	if err := h.handle.QueryRow(
		`SELECT COUNT(*) FROM entries WHERE created_by = ?`, id).Scan(&entryCount); err != nil {
		Error(w, http.StatusInternalServerError, "统计登记记录失败")
		return
	}
	if entryCount > 0 {
		Error(w, http.StatusConflict, "该用户名下有登记记录，不能删除")
		return
	}
	if _, err := h.handle.Exec(`DELETE FROM users WHERE id = ?`, id); err != nil {
		Error(w, http.StatusInternalServerError, "删除用户失败")
		return
	}
	_ = auth.DeleteSessionsByUser(h.handle, id)

	if h.cfg.Audit.Enabled && h.cfg.Audit.RecordDataChanges {
		WriteAudit(h.handle, u.ID, u.Username, "user:delete", "user",
			strconvFormatInt(id), "username="+username, clientIP(r), r.UserAgent())
	}
	JSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// validUsername 用户名规则：中文/字母/数字/_-./，1-64 字符（中文按字符计数）。
func validUsername(s string) bool {
	if utf8.RuneCountInString(s) > 64 {
		return false
	}
	for _, c := range s {
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
		case c == '_' || c == '-' || c == '.':
		case c >= 0x4E00 && c <= 0x9FFF: // 基本区汉字
		default:
			return false
		}
	}
	return true
}
