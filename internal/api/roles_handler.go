package api

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/c1ngular/aiformly/internal/config"
	"github.com/c1ngular/aiformly/internal/permissions"
	"github.com/c1ngular/aiformly/internal/workflow"
)

// typeConfigReferencesRole 类型配置是否引用了指定角色
// （permissions 键的 role 层，或 workflow.transitions[].roles）。
func typeConfigReferencesRole(configJSON, role string) bool {
	if configJSON == "" {
		return false
	}
	var cfg struct {
		Permissions map[string]json.RawMessage `json:"permissions"`
		Workflow    *workflow.Config           `json:"workflow"`
	}
	if err := json.Unmarshal([]byte(configJSON), &cfg); err != nil {
		return false
	}
	if _, ok := cfg.Permissions[role]; ok {
		return true
	}
	if cfg.Workflow != nil {
		for _, t := range cfg.Workflow.Transitions {
			for _, r := range t.Roles {
				if r == role {
					return true
				}
			}
		}
	}
	return false
}

// Roles 角色管理接口：自定义角色的增删改查。
//
// 角色可扩展是为了表达固定三角色模型无法表达的身份——最典型的是「审核员」：
// 能流转工作流状态、不能编辑记录。角色定义本身（key/名称）由本接口管理，
// 角色持有哪些权限由权限矩阵接口（PUT /api/permissions）管理。
//
// 授权规则统一为「不能授予自己没有的权限，且不能授予与自己同级的权限」
// （permissions.CanGrantRole / Covers）：新建角色不携带任何权限（deny-by-default），
// 后续只能通过矩阵逐格授予，且每次授予都要求授予者自身已持有该权限；
// 把用户设为某角色还要求两者权限集合不完全相同（防同级自我复制）。
type Roles struct {
	cfg    *config.Config
	handle *sql.DB
	pm     *permissions.Manager
}

func NewRoles(cfg *config.Config, handle *sql.DB, pm *permissions.Manager) *Roles {
	return &Roles{cfg: cfg, handle: handle, pm: pm}
}

// List GET /api/roles —— 角色列表（用户表单的角色下拉与矩阵页共用）。
// 需 users.admin 或 perm_admin.admin 之一（建号要选角色、改矩阵要选行）。
// 读侧收口 = 写权限镜像：非 systemadmin 只下发可见角色（自己 + CanGrantRole
// 通过者），每项附 grantable 标记（自己/同级 false）供下拉过滤；列出全部
// 角色等于暴露权限模型结构，比自身更宽或同级的角色不再随响应泄露。
func (h *Roles) List(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	if !u.IsSystemAdmin() &&
		h.pm.Access(u.Role, permissions.ModuleUsers, "admin") == permissions.ValueDeny &&
		h.pm.Access(u.Role, permissions.ModulePermAdmin, "admin") == permissions.ValueDeny {
		Error(w, http.StatusForbidden, "没有查看角色列表的权限")
		return
	}
	JSON(w, http.StatusOK, h.pm.VisibleRoles(u.Role))
}

// Create POST /api/roles —— 新建自定义角色。
// 新角色不携带任何权限：矩阵未配置的格子回退代码缺省（deny-by-default），
// 之后由矩阵接口逐格授予。
func (h *Roles) Create(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Key       string `json:"key"`
		Name      string `json:"name"`
		SortOrder *int   `json:"sort_order"`
	}
	if err := Decode(r, &body); err != nil {
		Error(w, http.StatusBadRequest, err.Error())
		return
	}
	body.Key = strings.TrimSpace(body.Key)
	body.Name = strings.TrimSpace(body.Name)
	if !permissions.ValidRoleKey(body.Key) {
		Error(w, http.StatusBadRequest,
			"角色标识只能是小写字母开头的字母/数字/下划线组合，长度 1-32")
		return
	}
	if body.Name == "" {
		Error(w, http.StatusBadRequest, "角色名称不能为空")
		return
	}
	if h.pm.RoleExists(body.Key) {
		Error(w, http.StatusConflict, "角色标识已存在")
		return
	}
	sortOrder := 0
	if body.SortOrder != nil {
		sortOrder = *body.SortOrder
	} else {
		_ = h.handle.QueryRow(`SELECT COALESCE(MAX(sort_order) + 1, 0) FROM roles`).Scan(&sortOrder)
	}
	if _, err := h.handle.Exec(
		`INSERT INTO roles (key, name, builtin, sort_order) VALUES (?, ?, 0, ?)`,
		body.Key, body.Name, sortOrder); err != nil {
		if isUniqueViolation(err) {
			Error(w, http.StatusConflict, "角色标识已存在")
			return
		}
		Error(w, http.StatusInternalServerError, "创建角色失败")
		return
	}
	if err := h.pm.Reload(); err != nil {
		Error(w, http.StatusInternalServerError, "重载角色失败")
		return
	}
	u := currentUser(r)
	if h.cfg.Audit.Enabled {
		WriteAudit(h.handle, u.ID, u.Username, "role:create", "roles",
			body.Key, body.Name, clientIP(r), r.UserAgent())
	}
	JSON(w, http.StatusCreated, map[string]any{"key": body.Key, "name": body.Name})
}

// Update PUT /api/roles/{key} —— 改角色显示名与排序。
// 内置角色不可修改：代码与前端对 systemadmin/admin/normal 有固定语义
// （地板、默认种子、角色标签），改名的收益不足以抵消破坏这些假设的风险。
func (h *Roles) Update(w http.ResponseWriter, r *http.Request) {
	key := r.PathValue("key")
	if key == "" {
		Error(w, http.StatusBadRequest, "缺少角色标识")
		return
	}
	if !h.pm.RoleExists(key) {
		Error(w, http.StatusNotFound, "角色不存在")
		return
	}
	u := currentUser(r)
	// 管理门禁与读侧可见性同源：只能管理自己可授予的角色（CanGrantRole，
	// systemadmin 地板直通）。缺这条时 admin 可以改名比自己更宽的自建角色，
	// 而该角色在 List/矩阵读侧并不可见——写侧必须与收口后的读侧对齐。
	if !h.pm.CanGrantRole(u.Role, key) {
		Error(w, http.StatusForbidden, "无权管理该角色")
		return
	}
	if permissions.IsBuiltinRole(key) {
		Error(w, http.StatusForbidden, "内置角色不可修改")
		return
	}
	var body struct {
		Name      string `json:"name"`
		SortOrder *int   `json:"sort_order"`
	}
	if err := Decode(r, &body); err != nil {
		Error(w, http.StatusBadRequest, err.Error())
		return
	}
	body.Name = strings.TrimSpace(body.Name)
	if body.Name == "" {
		Error(w, http.StatusBadRequest, "角色名称不能为空")
		return
	}
	if body.SortOrder != nil {
		if _, err := h.handle.Exec(
			`UPDATE roles SET name = ?, sort_order = ? WHERE key = ?`,
			body.Name, *body.SortOrder, key); err != nil {
			Error(w, http.StatusInternalServerError, "更新角色失败")
			return
		}
	} else {
		if _, err := h.handle.Exec(
			`UPDATE roles SET name = ? WHERE key = ?`, body.Name, key); err != nil {
			Error(w, http.StatusInternalServerError, "更新角色失败")
			return
		}
	}
	if err := h.pm.Reload(); err != nil {
		Error(w, http.StatusInternalServerError, "重载角色失败")
		return
	}
	if h.cfg.Audit.Enabled {
		WriteAudit(h.handle, u.ID, u.Username, "role:update", "roles",
			key, body.Name, clientIP(r), r.UserAgent())
	}
	JSON(w, http.StatusOK, map[string]any{"key": key, "name": body.Name})
}

// Delete DELETE /api/roles/{key} —— 删除自定义角色。
// 内置角色不可删；仍有用户属于该角色时 409（避免留下角色悬空的账号，
// 那种账号会因矩阵查不到行而回退 deny-by-default，等于静默降权）。
func (h *Roles) Delete(w http.ResponseWriter, r *http.Request) {
	key := r.PathValue("key")
	if key == "" {
		Error(w, http.StatusBadRequest, "缺少角色标识")
		return
	}
	if !h.pm.RoleExists(key) {
		Error(w, http.StatusNotFound, "角色不存在")
		return
	}
	u := currentUser(r)
	// 管理门禁与读侧可见性同源：只能删除自己可授予的角色（CanGrantRole，
	// systemadmin 地板直通）。删除越宽/同级角色会连带剥夺他人权限或
	// 静默降权其用户，与「不能授予自己没有的权限」同一防线。
	if !h.pm.CanGrantRole(u.Role, key) {
		Error(w, http.StatusForbidden, "无权管理该角色")
		return
	}
	if permissions.IsBuiltinRole(key) {
		Error(w, http.StatusForbidden, "内置角色不可删除")
		return
	}
	var inUse int
	if err := h.handle.QueryRow(
		`SELECT COUNT(*) FROM users WHERE role = ?`, key).Scan(&inUse); err != nil {
		Error(w, http.StatusInternalServerError, "检查角色占用失败")
		return
	}
	if inUse > 0 {
		Error(w, http.StatusConflict,
			"仍有用户属于该角色，请先将这些用户改到其他角色")
		return
	}
	// 类型级配置引用检查：registry_types.config 的 permissions 键与
	// workflow.transitions[].roles 都可能引用该角色。删掉角色会让这些类型
	// 在下次保存时因「引用未定义角色」而 400，属静默埋雷，故在此拦下。
	refRows, err := h.handle.Query(
		`SELECT id, name, COALESCE(NULLIF(config, ''), '{}') FROM registry_types`)
	if err != nil {
		Error(w, http.StatusInternalServerError, "检查类型配置引用失败")
		return
	}
	var refs []string
	for refRows.Next() {
		var id int64
		var name, cfg string
		if err := refRows.Scan(&id, &name, &cfg); err != nil {
			refRows.Close()
			Error(w, http.StatusInternalServerError, "检查类型配置引用失败")
			return
		}
		if typeConfigReferencesRole(cfg, key) {
			refs = append(refs, fmt.Sprintf("%s(#%d)", name, id))
		}
	}
	if err := refRows.Err(); err != nil {
		refRows.Close()
		Error(w, http.StatusInternalServerError, "检查类型配置引用失败")
		return
	}
	refRows.Close()
	if len(refs) > 0 {
		Error(w, http.StatusConflict,
			"以下信息类型的权限覆盖或流程流转仍引用该角色，请先解除引用："+strings.Join(refs, "、"))
		return
	}
	tx, err := h.handle.Begin()
	if err != nil {
		Error(w, http.StatusInternalServerError, "删除角色失败")
		return
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM role_module_permissions WHERE role = ?`, key); err != nil {
		Error(w, http.StatusInternalServerError, "删除角色权限失败")
		return
	}
	if _, err := tx.Exec(`DELETE FROM roles WHERE key = ?`, key); err != nil {
		Error(w, http.StatusInternalServerError, "删除角色失败")
		return
	}
	if err := tx.Commit(); err != nil {
		Error(w, http.StatusInternalServerError, "删除角色失败")
		return
	}
	if err := h.pm.Reload(); err != nil {
		Error(w, http.StatusInternalServerError, "重载角色失败")
		return
	}
	if h.cfg.Audit.Enabled {
		WriteAudit(h.handle, u.ID, u.Username, "role:delete", "roles",
			key, "", clientIP(r), r.UserAgent())
	}
	JSON(w, http.StatusOK, map[string]any{"status": "ok"})
}
