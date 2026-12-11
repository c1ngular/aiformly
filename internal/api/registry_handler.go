package api

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"

	"github.com/c1ngular/aiformly/internal/config"
	"github.com/c1ngular/aiformly/internal/fields"
	"github.com/c1ngular/aiformly/internal/permissions"
	"github.com/c1ngular/aiformly/internal/policy"
	"github.com/c1ngular/aiformly/internal/workflow"
)

// Registry 信息类型接口。
type Registry struct {
	cfg    *config.Config
	handle *sql.DB
	pm     *permissions.Manager
}

func NewRegistry(cfg *config.Config, handle *sql.DB, pm *permissions.Manager) *Registry {
	return &Registry{cfg: cfg, handle: handle, pm: pm}
}

type RegistryType struct {
	ID          int64           `json:"id"`
	Code        string          `json:"code"`
	Name        string          `json:"name"`
	Description string          `json:"description"`
	SortOrder   int             `json:"sort_order"`
	Enabled     bool            `json:"enabled"`
	Archived    bool            `json:"archived"` // 归档：历史数据只读（可查询可导出）
	Config      json.RawMessage `json:"config"`   // 含 permissions（类型级权限覆盖）等扩展键
	CreatedAt   string          `json:"created_at"`
	UpdatedAt   string          `json:"updated_at"`
	FieldsCount int             `json:"fields_count"`
}

// typeConfigOrDefault 读类型 config（缺失/空 → "{}"）。
func (h *Registry) typeConfigOrDefault(typeID int64) string {
	var config string
	if err := h.handle.QueryRow(
		`SELECT config FROM registry_types WHERE id = ?`, typeID).Scan(&config); err != nil || config == "" {
		return "{}"
	}
	return config
}

// coversFor 类型级权限覆盖的授权校验闭包：提交值必须被调用者自身的**生效值**
// 覆盖（类型覆盖 > 模块矩阵，见 permissions.EntryScope）。只按模块矩阵判会让
// 「模块级 all、类型级 own」的调用者把自己从 own 放宽回 all——配置能力隐含
// 数据面提权。tp 为该类型的存量覆盖（新建类型传 nil）。
// systemadmin 为地板全量，恒通过。
func (h *Registry) coversFor(r *http.Request, tp permissions.TypePerms) func(action, value string) bool {
	u := currentUser(r)
	if u.IsSystemAdmin() {
		return nil // nil = 不校验（地板全量）
	}
	return func(action, value string) bool {
		return permissions.Covers(h.pm.EntryScope(u.Role, tp, action), value)
	}
}

// noSelfEscalation 提交后的类型覆盖不得让调用者自身变宽。逐格 covers 只校验
// 「写了什么」，而 permissions 是整体替换（MergeTypeConfig 整键覆盖）：省略
// 自己的角色、或清空整键，都会让自己的类型级收窄消失、回落到更宽的模块矩阵。
func (h *Registry) noSelfEscalation(r *http.Request, before, after permissions.TypePerms) error {
	u := currentUser(r)
	if u.IsSystemAdmin() {
		return nil
	}
	actions := make([]string, 0, len(permissions.ConfigurableActions))
	for action := range permissions.ConfigurableActions {
		actions = append(actions, action)
	}
	sort.Strings(actions) // 报错文案稳定，便于定位与测试
	for _, action := range actions {
		oldV := h.pm.EntryScope(u.Role, before, action)
		newV := h.pm.EntryScope(u.Role, after, action)
		if !permissions.Covers(oldV, newV) {
			return fmt.Errorf("无权提交该权限配置：会使你自己的 %s 从 %s 变为 %s", action, oldV, newV)
		}
	}
	return nil
}

// typeWorkflow 读类型工作流配置（类型不存在/未配置 → nil 未启用）。
func (h *Registry) typeWorkflow(typeID int64) *workflow.Config {
	var config string
	if err := h.handle.QueryRow(
		`SELECT config FROM registry_types WHERE id = ?`, typeID).Scan(&config); err != nil {
		return nil
	}
	return workflow.Parse(config)
}

// List GET /api/registry-types
// 类型管理视角（systemadmin 或矩阵 type_admin 非 deny）：返回全部类型
// （含停用）。其余调用者：仅返回启用且可见范围非 deny 的类型——菜单/
// 列表页数据与 entries.view 作用域同口径，deny 类型不出现在菜单。
func (h *Registry) List(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	canManageTypes := u.IsSystemAdmin() ||
		h.pm.Access(u.Role, permissions.ModuleTypeAdmin, "admin") != permissions.ValueDeny
	rows, err := h.handle.Query(`
		SELECT rt.id, rt.code, rt.name, rt.description, rt.sort_order, rt.enabled, rt.archived,
		       COALESCE(NULLIF(rt.config, ''), '{}'), rt.created_at, rt.updated_at, COUNT(f.id)
		FROM registry_types rt
		LEFT JOIN fields f ON f.registry_type_id = rt.id
		GROUP BY rt.id
		ORDER BY rt.sort_order, rt.id`)
	if err != nil {
		Error(w, http.StatusInternalServerError, "查询信息类型失败")
		return
	}
	defer rows.Close()

	list := []RegistryType{}
	for rows.Next() {
		var t RegistryType
		var enabled, archived int
		var config string
		if err := rows.Scan(&t.ID, &t.Code, &t.Name, &t.Description,
			&t.SortOrder, &enabled, &archived, &config,
			&t.CreatedAt, &t.UpdatedAt, &t.FieldsCount); err != nil {
			Error(w, http.StatusInternalServerError, "读取信息类型失败")
			return
		}
		t.Enabled = enabled == 1
		t.Archived = archived == 1
		t.Config = json.RawMessage(config)
		if !canManageTypes {
			// 非类型管理视角：停用与归档类型不进菜单（历史数据仍可经
			// 搜索/统计/直接链接访问，见 internal/policy 生命周期说明）；
			// 可见范围 deny 的类型剔除（菜单/数据页数据源同口径，后端唯一真相）
			if !t.Enabled ||
				h.pm.EntryScope(u.Role, permissions.ParseTypeConfig(config), "view") == permissions.ValueDeny {
				continue
			}
		}
		list = append(list, t)
	}
	if err := rows.Err(); err != nil {
		Error(w, http.StatusInternalServerError, "读取信息类型失败")
		return
	}
	JSON(w, http.StatusOK, list)
}

// Create POST /api/registry-types
func (h *Registry) Create(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Code        string                       `json:"code"`
		Name        string                       `json:"name"`
		Description string                       `json:"description"`
		SortOrder   *int                         `json:"sort_order"`
		Enabled     *bool                        `json:"enabled"`
		Archived    *bool                        `json:"archived"`
		Permissions map[string]map[string]string `json:"permissions"`
		Workflow    json.RawMessage              `json:"workflow"`
	}
	if err := Decode(r, &body); err != nil {
		Error(w, http.StatusBadRequest, err.Error())
		return
	}
	body.Code = strings.TrimSpace(body.Code)
	body.Name = strings.TrimSpace(body.Name)
	if body.Code == "" || body.Name == "" {
		Error(w, http.StatusBadRequest, "编码和名称不能为空")
		return
	}
	enabled := true
	if body.Enabled != nil {
		enabled = *body.Enabled
	}
	archived := false
	if body.Archived != nil {
		archived = *body.Archived
	}
	// 归档是停用的强化态（历史只读），两者同时为真语义矛盾。
	if enabled && archived {
		Error(w, http.StatusBadRequest, "启用与归档不能同时开启：归档前请先停用")
		return
	}
	if err := permissions.ValidateTypePerms(body.Permissions, h.pm.RoleExists, h.coversFor(r, nil)); err != nil {
		Error(w, http.StatusBadRequest, err.Error())
		return
	}
	config, err := permissions.MergeTypeConfig("{}", body.Permissions)
	if err != nil {
		Error(w, http.StatusInternalServerError, "序列化类型配置失败")
		return
	}
	config, err = h.mergeWorkflowConfig(config, body.Workflow)
	if err != nil {
		Error(w, http.StatusBadRequest, err.Error())
		return
	}

	sortOrder := 0
	if body.SortOrder == nil {
		_ = h.handle.QueryRow(`
			SELECT COALESCE(MAX(sort_order) + 1, 0) FROM registry_types`).Scan(&sortOrder)
	} else {
		sortOrder = *body.SortOrder
	}

	res, err := h.handle.Exec(`
		INSERT INTO registry_types (code, name, description, sort_order, enabled, archived, config)
		VALUES (?, ?, ?, ?, ?, ?, ?)`,
		body.Code, body.Name, body.Description, sortOrder,
		boolToInt(enabled), boolToInt(archived), config)
	if isUniqueViolation(err) {
		Error(w, http.StatusConflict, "信息类型编码已存在")
		return
	}
	if err != nil {
		Error(w, http.StatusInternalServerError, "创建信息类型失败")
		return
	}
	id, _ := res.LastInsertId()

	created, updated := "", ""
	_ = h.handle.QueryRow(
		`SELECT created_at, updated_at FROM registry_types WHERE id = ?`, id).
		Scan(&created, &updated)

	h.audit(r, "registry_type:create", strconv.FormatInt(id, 10), body.Code)
	JSON(w, http.StatusOK, RegistryType{
		ID: id, Code: body.Code, Name: body.Name, Description: body.Description,
		SortOrder: sortOrder, Enabled: enabled, Archived: archived,
		Config:    json.RawMessage(config),
		CreatedAt: created, UpdatedAt: updated,
	})
}

// Update PUT /api/registry-types/{id}（code 不可改）
func (h *Registry) Update(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		Error(w, http.StatusBadRequest, "无效的信息类型 ID")
		return
	}
	var body struct {
		Name             string                        `json:"name"`
		Description      string                        `json:"description"`
		SortOrder        int                           `json:"sort_order"`
		Enabled          *bool                         `json:"enabled"`
		Archived         *bool                         `json:"archived"`
		Permissions      *map[string]map[string]string `json:"permissions"`
		ClearPermissions bool                          `json:"clear_permissions"`
		Workflow         json.RawMessage               `json:"workflow"`
	}
	if err := Decode(r, &body); err != nil {
		Error(w, http.StatusBadRequest, err.Error())
		return
	}
	if strings.TrimSpace(body.Name) == "" {
		Error(w, http.StatusBadRequest, "名称不能为空")
		return
	}

	// 先读存量：不存在即 404；permissions/enabled/archived/workflow 未提供（nil）= 保持存量
	var oldEnabled, oldArchived int
	var config string
	if err := h.handle.QueryRow(
		`SELECT enabled, archived, COALESCE(NULLIF(config, ''), '{}') FROM registry_types WHERE id = ?`, id).
		Scan(&oldEnabled, &oldArchived, &config); err == sql.ErrNoRows {
		Error(w, http.StatusNotFound, "信息类型不存在")
		return
	} else if err != nil {
		Error(w, http.StatusInternalServerError, "查询信息类型失败")
		return
	}
	// 类型级权限覆盖是整体替换语义（MergeTypeConfig 整键覆盖）：
	//  - 空对象 / 省略 = 清空，必须显式 clear_permissions 确认（过期表单、前端
	//    bug 不应能一键抹掉授权配置）；
	//  - 无论提交什么，提交后调用者自身的生效值都不得变宽（省略自己的角色或
	//    清空整键都会让自己的类型级收窄消失，回落到更宽的模块矩阵）。
	before := permissions.ParseTypeConfig(config)
	permsChanged := false
	switch {
	case body.ClearPermissions:
		if body.Permissions != nil && len(*body.Permissions) > 0 {
			Error(w, http.StatusBadRequest, "clear_permissions 与非空 permissions 不能同时提交")
			return
		}
		merged, err := permissions.MergeTypeConfig(config, nil)
		if err != nil {
			Error(w, http.StatusInternalServerError, "序列化类型配置失败")
			return
		}
		config = merged
		permsChanged = true
	case body.Permissions != nil:
		if len(*body.Permissions) == 0 {
			Error(w, http.StatusBadRequest,
				"permissions 为空对象会清空该类型的全部权限覆盖；确认清空请显式传 clear_permissions: true")
			return
		}
		if err := permissions.ValidateTypePerms(*body.Permissions, h.pm.RoleExists, h.coversFor(r, before)); err != nil {
			Error(w, http.StatusBadRequest, err.Error())
			return
		}
		merged, err := permissions.MergeTypeConfig(config, *body.Permissions)
		if err != nil {
			Error(w, http.StatusInternalServerError, "序列化类型配置失败")
			return
		}
		config = merged
		permsChanged = true
	}
	if permsChanged {
		if err := h.noSelfEscalation(r, before, permissions.ParseTypeConfig(config)); err != nil {
			Error(w, http.StatusForbidden, err.Error())
			return
		}
	}
	// workflow 编辑护栏：删除仍有记录停留的状态 → 409（先迁移记录再删）
	if body.Workflow != nil {
		next, err := h.parseWorkflowBody(body.Workflow)
		if err != nil {
			Error(w, http.StatusBadRequest, err.Error())
			return
		}
		if next != nil {
			if err := next.Validate(h.pm.RoleExists); err != nil {
				Error(w, http.StatusBadRequest, err.Error())
				return
			}
		}
		removed, total, err := workflow.RemovedStatesWithEntries(
			workflow.Parse(config), next,
			func(state string) (int64, error) {
				var n int64
				err := h.handle.QueryRow(
					`SELECT COUNT(*) FROM entries WHERE registry_type_id = ? AND state = ?`,
					id, state).Scan(&n)
				return n, err
			})
		if err != nil {
			Error(w, http.StatusInternalServerError, "检查状态记录数失败")
			return
		}
		if len(removed) > 0 {
			Error(w, http.StatusConflict,
				fmt.Sprintf("仍有 %d 条记录处于被删除的状态（%v），请先迁移这些记录", total, removed))
			return
		}
		merged, err := workflow.MergeTypeConfig(config, next)
		if err != nil {
			Error(w, http.StatusInternalServerError, "序列化类型配置失败")
			return
		}
		config = merged
	}

	// enabled / archived 未提供（nil）= 保持存量值（部分更新语义）
	enabled := oldEnabled == 1
	if body.Enabled != nil {
		enabled = *body.Enabled
	}
	archived := oldArchived == 1
	if body.Archived != nil {
		archived = *body.Archived
	}
	// 归档是停用的强化态（历史只读），两者同时为真语义矛盾。
	if enabled && archived {
		Error(w, http.StatusBadRequest, "启用与归档不能同时开启：归档前请先停用")
		return
	}

	res, err := h.handle.Exec(`
		UPDATE registry_types SET name = ?, description = ?, sort_order = ?, enabled = ?,
		                          archived = ?, config = ?, updated_at = datetime('now')
		WHERE id = ?`,
		strings.TrimSpace(body.Name), body.Description, body.SortOrder,
		boolToInt(enabled), boolToInt(archived), config, id)
	if err != nil {
		Error(w, http.StatusInternalServerError, "更新信息类型失败")
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		Error(w, http.StatusNotFound, "信息类型不存在")
		return
	}

	h.audit(r, "registry_type:update", strconv.FormatInt(id, 10), body.Name)
	JSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// Delete DELETE /api/registry-types/{id}
func (h *Registry) Delete(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		Error(w, http.StatusBadRequest, "无效的信息类型 ID")
		return
	}
	var n int
	if err := h.handle.QueryRow(
		`SELECT COUNT(*) FROM entries WHERE registry_type_id = ?`, id).Scan(&n); err != nil {
		Error(w, http.StatusInternalServerError, "检查信息记录失败")
		return
	}
	if n > 0 {
		Error(w, http.StatusConflict, "该信息类型下已有信息记录，无法删除")
		return
	}

	// 字段级唯一索引不会随 CASCADE 删除，先清理避免残留孤儿索引；
	// DROP 与 DELETE 同事务保证一致（SQLite DDL 事务性）
	rows, err := h.handle.Query(
		`SELECT id FROM fields WHERE registry_type_id = ? AND unique_flag = 1`, id)
	if err != nil {
		Error(w, http.StatusInternalServerError, "查询字段唯一索引失败")
		return
	}
	var fieldIDs []int64
	for rows.Next() {
		var fid int64
		if err := rows.Scan(&fid); err != nil {
			rows.Close()
			Error(w, http.StatusInternalServerError, "查询字段唯一索引失败")
			return
		}
		fieldIDs = append(fieldIDs, fid)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		Error(w, http.StatusInternalServerError, "查询字段唯一索引失败")
		return
	}

	tx, err := h.handle.Begin()
	if err != nil {
		Error(w, http.StatusInternalServerError, "开启事务失败")
		return
	}
	defer tx.Rollback()
	for _, fid := range fieldIDs {
		if _, err := tx.Exec(fields.DropUniqueIndexSQL(fid)); err != nil {
			Error(w, http.StatusInternalServerError, "删除字段唯一索引失败")
			return
		}
	}
	res, err := tx.Exec(`DELETE FROM registry_types WHERE id = ?`, id)
	if err != nil {
		Error(w, http.StatusInternalServerError, "删除信息类型失败")
		return
	}
	if cnt, _ := res.RowsAffected(); cnt == 0 {
		Error(w, http.StatusNotFound, "信息类型不存在")
		return
	}
	if err := tx.Commit(); err != nil {
		Error(w, http.StatusInternalServerError, "提交删除失败")
		return
	}

	h.audit(r, "registry_type:delete", strconv.FormatInt(id, 10), "")
	JSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (h *Registry) audit(r *http.Request, action, objectID, detail string) {
	if h.cfg.Audit.Enabled && h.cfg.Audit.RecordDataChanges {
		u := currentUser(r)
		WriteAudit(h.handle, u.ID, u.Username, action, "registry_type", objectID, detail,
			clientIP(r), r.UserAgent())
	}
}

// parseWorkflowBody 解析类型提交的 workflow 键（RawMessage 语义）：
// 未提供（nil）= 保持存量；null = 删除 workflow（停用）；对象 = 严格校验后采用。
// 角色存在性由 h.pm 查表（流转角色可为部署自建角色）。
func (h *Registry) parseWorkflowBody(raw json.RawMessage) (*workflow.Config, error) {
	if raw == nil {
		return nil, nil // 未提供：由调用方保持存量（Update 不合并）
	}
	if string(raw) == "null" {
		return nil, nil // 显式 null：停用（MergeTypeConfig nil 删键）
	}
	var wf workflow.Config
	if err := json.Unmarshal(raw, &wf); err != nil {
		return nil, fmt.Errorf("workflow 配置解析失败: %v", err)
	}
	if err := wf.Validate(h.pm.RoleExists); err != nil {
		return nil, err
	}
	return &wf, nil
}

// mergeWorkflowConfig Create 路径用：workflow 键并入 config（不存在/ null 均
// 落为无 workflow 键）。校验失败返回 400 级错误文案。
func (h *Registry) mergeWorkflowConfig(config string, raw json.RawMessage) (string, error) {
	wf, err := h.parseWorkflowBody(raw)
	if err != nil {
		return "", err
	}
	if raw == nil {
		return config, nil
	}
	return workflow.MergeTypeConfig(config, wf)
}

// Workflow GET /api/registry-types/{id}/workflow
// 登录 + view 非 deny。states 与 transitions 一并返回，transitions 的
// allowed 已按当前用户角色算好（前端只查不算，与权限快照原则一致）。
func (h *Registry) Workflow(w http.ResponseWriter, r *http.Request) {
	typeID, err := pathID(r)
	if err != nil {
		Error(w, http.StatusBadRequest, "无效的信息类型 ID")
		return
	}
	wf := h.typeWorkflow(typeID)
	if wf == nil {
		Error(w, http.StatusNotFound, "该信息类型未启用工作流")
		return
	}
	// 查看作用域同口径：deny 类型的工作流信息不下发
	if h.pm.EntryScope(currentUser(r).Role, permissions.ParseTypeConfig(h.typeConfigOrDefault(typeID)),
		"view") == permissions.ValueDeny {
		Error(w, http.StatusForbidden, "没有查看该类型信息数据的权限")
		return
	}
	u := currentUser(r)
	gate := u.IsSystemAdmin() ||
		h.pm.Access(u.Role, permissions.ModuleWorkflow, "transition") != permissions.ValueDeny
	// 归档类型的历史数据只读：流转属写操作，allowed 必须为 false，
	// 否则前端会显示一个必然 403 的按钮（与 Transition 的服务端判定不一致）。
	archived, err := policy.New(h.handle, h.pm).IsArchived(typeID)
	if err != nil {
		Error(w, http.StatusInternalServerError, "校验类型状态失败")
		return
	}
	if archived && !u.IsSystemAdmin() {
		gate = false
	}
	transitions := []map[string]any{}
	for _, t := range wf.Transitions {
		allowed := gate && (u.IsSystemAdmin() || containsRole(t.Roles, u.Role))
		transitions = append(transitions, map[string]any{
			"from": t.From, "to": t.To, "allowed": allowed,
		})
	}
	JSON(w, http.StatusOK, map[string]any{
		"enabled": true, "states": wf.States, "transitions": transitions,
	})
}

func containsRole(roles []string, role string) bool {
	for _, r := range roles {
		if r == role {
			return true
		}
	}
	return false
}
