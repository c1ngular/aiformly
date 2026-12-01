package api

import (
	"database/sql"
	"net/http"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/c1ngular/aiformly/internal/auth"
	"github.com/c1ngular/aiformly/internal/config"
	"github.com/c1ngular/aiformly/internal/middleware"
)

// 手机号：1 开头的 11 位数字
var phoneRE = regexp.MustCompile(`^1\d{10}$`)

// 邮箱：宽松格式防呆（一个 @、@ 前后无空白、域部分至少含一个点），非 RFC 级校验。
var emailRE = regexp.MustCompile(`^[^@\s]+@[^@\s]+\.[^@\s]+$`)

// validEmail 邮箱合法性：选填字段，空值合法；非空须通过宽松格式校验。
func validEmail(email string) bool {
	return email == "" || emailRE.MatchString(email)
}

// Users 用户管理接口（运营管理员及以上）。
// 用户无法自助注册，全部由管理员创建。层级委派规则：
//   - 系统管理员（systemadmin）：全权，管理全部账号，可分配任意角色
//   - 运营管理员（admin）：持有特定权限（数据运营等），仅能创建/管理普通用户
//     账号、只能分配普通用户角色；其自身也是普通用户（可填报、维护本人数据）
//   - 运营管理员触达不了系统管理员/其他运营管理员账号（403，非仅前端隐藏）
//   - 最后一个系统管理员不可降级/停用/删除
type Users struct {
	cfg    *config.Config
	handle *sql.DB
}

func NewUsers(cfg *config.Config, handle *sql.DB) *Users {
	return &Users{cfg: cfg, handle: handle}
}

// uniqueConflictMessage 定位 UNIQUE 冲突来源列并给出对应文案
// （username / email / phone 唯一索引均可能触发；email 按 NOCASE 匹配）。
// excludeID 为编辑用户自身 id（新建传 0）。查询失败兜底通用文案。
func (h *Users) uniqueConflictMessage(username, email, phone string, excludeID int64) string {
	var n int
	if err := h.handle.QueryRow(
		`SELECT COUNT(*) FROM users WHERE username = ? AND id <> ?`, username, excludeID).
		Scan(&n); err == nil && n > 0 {
		return "用户名已存在"
	}
	if email != "" {
		if err := h.handle.QueryRow(
			`SELECT COUNT(*) FROM users WHERE email <> '' AND email = ? COLLATE NOCASE AND id <> ?`,
			email, excludeID).Scan(&n); err == nil && n > 0 {
			return "该邮箱已被其他用户使用"
		}
	}
	if phone != "" {
		if err := h.handle.QueryRow(
			`SELECT COUNT(*) FROM users WHERE phone <> '' AND phone = ? AND id <> ?`,
			phone, excludeID).Scan(&n); err == nil && n > 0 {
			return "该手机号已被其他用户使用"
		}
	}
	return "用户信息与现有数据冲突"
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

// List GET /api/users —— 运营管理员受限视角：仅返回普通用户账号；
// 系统管理员返回全部账号。
func (h *Users) List(w http.ResponseWriter, r *http.Request) {
	actor := currentUser(r)
	where := ` ORDER BY is_builtin DESC, id`
	args := []any{}
	if !actor.IsSystemAdmin() {
		where = ` WHERE role = ? ORDER BY id`
		args = append(args, middleware.RoleNormal)
	}
	rows, err := h.handle.Query(userSelect+where, args...)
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

// validRole 角色取值合法性与层级校验。
// 运营管理员（非系统管理员）只能分配普通用户角色；系统管理员可分配任意角色。
func validRole(role string, actor *middleware.User) bool {
	switch role {
	case middleware.RoleSystemAdmin, middleware.RoleAdmin:
		return actor.IsSystemAdmin()
	default: // 仅允许 normal
		return role == middleware.RoleNormal
	}
}

// Create POST /api/users —— 运营管理员创建用户（仅普通用户角色；密码必填，长度不小于
// security.password.min_length；前端建号表单同样强制必填）。
func (h *Users) Create(w http.ResponseWriter, r *http.Request) {
	actor := currentUser(r)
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
		Error(w, http.StatusBadRequest, "用户名只能包含字母、数字、_、-、.，长度 1-64（不含中文）")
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
	if !validEmail(body.Email) {
		Error(w, http.StatusBadRequest, "邮箱格式不正确")
		return
	}
	if body.Role == "" {
		body.Role = middleware.RoleNormal
	}
	if !validRole(body.Role, actor) {
		if body.Role == middleware.RoleAdmin || body.Role == middleware.RoleSystemAdmin {
			Error(w, http.StatusBadRequest, "仅系统管理员可分配运营管理员角色")
		} else {
			Error(w, http.StatusBadRequest, "角色只能是 systemadmin / admin / normal")
		}
		return
	}
	// 内置管理员用户名保留（来自 bootstrap.admin.username 配置），防止绕过保护逻辑
	if body.Username == h.cfg.Bootstrap.Admin.Username {
		Error(w, http.StatusBadRequest, "该用户名保留，不能使用")
		return
	}

	if err := checkPasswordMinLen(body.Password, h.cfg.Security.Password.MinLength); err != nil {
		Error(w, http.StatusBadRequest, err.Error())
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
		Error(w, http.StatusConflict, h.uniqueConflictMessage(body.Username, body.Email, body.Phone, 0))
		return
	}
	if err != nil {
		Error(w, http.StatusInternalServerError, "创建用户失败")
		return
	}
	id, _ := res.LastInsertId()

	if h.cfg.Audit.Enabled && h.cfg.Audit.RecordDataChanges {
		WriteAudit(h.handle, actor.ID, actor.Username, "user:create", "user",
			strconvFormatInt(id), "role="+body.Role, clientIP(r), r.UserAgent())
	}
	JSON(w, http.StatusOK, map[string]any{"id": id, "status": "ok"})
}

// Update PUT /api/users/{id} —— 编辑用户资料/角色/状态（运营管理员及以上，层级受限）。
func (h *Users) Update(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		Error(w, http.StatusBadRequest, "无效的用户 ID")
		return
	}
	actor := currentUser(r)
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
	body.DisplayName = strings.TrimSpace(body.DisplayName)
	if body.DisplayName == "" {
		Error(w, http.StatusBadRequest, "请填写姓名")
		return
	}
	if !phoneRE.MatchString(body.Phone) {
		Error(w, http.StatusBadRequest, "手机号格式不正确（1 开头的 11 位数字）")
		return
	}
	if !validEmail(body.Email) {
		Error(w, http.StatusBadRequest, "邮箱格式不正确")
		return
	}

	var isBuiltin bool
	var oldStatus, oldRole, oldDisplayName, oldEmail, oldPhone string
	if err := h.handle.QueryRow(
		`SELECT is_builtin, status, role, display_name, email, phone FROM users WHERE id = ?`, id).
		Scan(&isBuiltin, &oldStatus, &oldRole, &oldDisplayName, &oldEmail, &oldPhone); err != nil {
		if err == sql.ErrNoRows {
			Error(w, http.StatusNotFound, "用户不存在")
			return
		}
		Error(w, http.StatusInternalServerError, "查询用户失败")
		return
	}
	// 运营管理员只能管理普通用户账号（先于角色合法性校验，保证层级越权返回 403）
	if !actor.IsSystemAdmin() && oldRole != middleware.RoleNormal {
		Error(w, http.StatusForbidden, "运营管理员只能管理普通用户账号")
		return
	}
	if !validRole(body.Role, actor) {
		if body.Role == middleware.RoleAdmin || body.Role == middleware.RoleSystemAdmin {
			Error(w, http.StatusBadRequest, "仅系统管理员可分配运营管理员角色")
		} else {
			Error(w, http.StatusBadRequest, "角色只能是 systemadmin / admin / normal")
		}
		return
	}
	// 内置管理员不可停用/降级
	if isBuiltin && (body.Status != "active" || body.Role != middleware.RoleSystemAdmin) {
		Error(w, http.StatusForbidden, "内置管理员不可停用或降级")
		return
	}
	// 最后一个系统管理员不可降级/停用（统计排除目标本人：目标已停用时不再
	// 计入，降级/停用已停用超管不会被误拦；活跃超管仅剩目标本人时仍拒绝）
	if oldRole == middleware.RoleSystemAdmin &&
		(body.Role != middleware.RoleSystemAdmin || body.Status != "active") {
		var n int
		if err := h.handle.QueryRow(
			`SELECT COUNT(*) FROM users WHERE role = ? AND status = 'active' AND id <> ?`,
			middleware.RoleSystemAdmin, id).Scan(&n); err != nil {
			Error(w, http.StatusInternalServerError, "统计系统管理员失败")
			return
		}
		if n == 0 {
			Error(w, http.StatusConflict, "至少需要保留一个系统管理员")
			return
		}
	}

	if _, err := h.handle.Exec(`
		UPDATE users SET display_name = ?, email = ?, phone = ?, status = ?, role = ?,
		                 updated_at = datetime('now')
		WHERE id = ?`,
		strings.TrimSpace(body.DisplayName), body.Email, body.Phone, body.Status, body.Role, id); err != nil {
		if isUniqueViolation(err) {
			Error(w, http.StatusConflict, h.uniqueConflictMessage("", body.Email, body.Phone, id))
			return
		}
		Error(w, http.StatusInternalServerError, "更新用户失败")
		return
	}
	// 停用用户时立即踢出全部会话
	if oldStatus == "active" && body.Status == "disabled" {
		_ = auth.DeleteSessionsByUser(h.handle, id)
	}

	if h.cfg.Audit.Enabled && h.cfg.Audit.RecordDataChanges {
		// 审计明细：角色/状态变更 + 个人资料变更（资料仅列出实际变化的字段）
		parts := []string{"role:" + oldRole + "->" + body.Role, "status:" + oldStatus + "->" + body.Status}
		if newDisplayName := strings.TrimSpace(body.DisplayName); newDisplayName != oldDisplayName {
			parts = append(parts, "display_name:"+oldDisplayName+"->"+newDisplayName)
		}
		if body.Email != oldEmail {
			parts = append(parts, "email:"+oldEmail+"->"+body.Email)
		}
		if body.Phone != oldPhone {
			parts = append(parts, "phone:"+oldPhone+"->"+body.Phone)
		}
		WriteAudit(h.handle, actor.ID, actor.Username, "user:update", "user", strconvFormatInt(id),
			strings.Join(parts, ","), clientIP(r), r.UserAgent())
	}
	JSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// ResetPassword PUT /api/users/{id}/password —— 运营管理员重置用户密码（层级受限）。
func (h *Users) ResetPassword(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		Error(w, http.StatusBadRequest, "无效的用户 ID")
		return
	}
	if !h.actorManagesTarget(w, r, id) {
		return
	}
	var body struct {
		NewPassword string `json:"new_password"`
	}
	if err := Decode(r, &body); err != nil {
		Error(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := checkPasswordMinLen(body.NewPassword, h.cfg.Security.Password.MinLength); err != nil {
		Error(w, http.StatusBadRequest, err.Error())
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
	if !h.actorManagesTarget(w, r, id) {
		return
	}
	var isBuiltin bool
	var username, role string
	if err := h.handle.QueryRow(
		`SELECT is_builtin, username, role FROM users WHERE id = ?`, id).
		Scan(&isBuiltin, &username, &role); err != nil {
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
	// 最后一个系统管理员不可删除（统计排除目标本人：已停用超管删除不误拦，
	// 活跃超管仅剩目标本人时仍拒绝）
	if role == middleware.RoleSystemAdmin {
		var n int
		if err := h.handle.QueryRow(
			`SELECT COUNT(*) FROM users WHERE role = ? AND status = 'active' AND id <> ?`,
			middleware.RoleSystemAdmin, id).Scan(&n); err != nil {
			Error(w, http.StatusInternalServerError, "统计系统管理员失败")
			return
		}
		if n == 0 {
			Error(w, http.StatusConflict, "至少需要保留一个系统管理员")
			return
		}
	}
	// 信息记录的外键引用创建人，直接删除会破坏数据归属
	var entryCount int
	if err := h.handle.QueryRow(
		`SELECT COUNT(*) FROM entries WHERE created_by = ?`, id).Scan(&entryCount); err != nil {
		Error(w, http.StatusInternalServerError, "统计信息记录失败")
		return
	}
	if entryCount > 0 {
		Error(w, http.StatusConflict, "该用户名下有信息记录，不能删除")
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

// actorManagesTarget 层级校验：运营管理员只能操作普通用户账号（含重置密码）。
// 返回 false 时已写入响应。
func (h *Users) actorManagesTarget(w http.ResponseWriter, r *http.Request, targetID int64) bool {
	actor := currentUser(r)
	if actor.IsSystemAdmin() {
		return true
	}
	var role string
	if err := h.handle.QueryRow(
		`SELECT role FROM users WHERE id = ?`, targetID).Scan(&role); err != nil {
		if err == sql.ErrNoRows {
			Error(w, http.StatusNotFound, "用户不存在")
			return false
		}
		Error(w, http.StatusInternalServerError, "查询用户失败")
		return false
	}
	if role != middleware.RoleNormal {
		Error(w, http.StatusForbidden, "运营管理员只能管理普通用户账号")
		return false
	}
	return true
}

// validUsername 用户名规则：字母/数字/_-./，1-64 字符（不含汉字）。
func validUsername(s string) bool {
	if s == "" || utf8.RuneCountInString(s) > 64 {
		return false
	}
	for _, c := range s {
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
		case c == '_' || c == '-' || c == '.':
		default:
			return false
		}
	}
	return true
}
