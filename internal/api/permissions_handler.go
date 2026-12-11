package api

import (
	"database/sql"
	"fmt"
	"net/http"

	"github.com/c1ngular/aiformly/internal/config"
	"github.com/c1ngular/aiformly/internal/permissions"
)

// Permissions 权限矩阵接口：模块级矩阵的读取与保存。
// 读取：perm_admin.admin 允许者。保存：写入角色必须是 roles 表中已定义且非
// systemadmin（代码地板不可写）的角色，且不得是调用者自己所属角色行；
// 授权规则见 Update（逐格 Covers + ControlledModules 管辖范围）。
type Permissions struct {
	cfg    *config.Config
	handle *sql.DB
	pm     *permissions.Manager
}

func NewPermissions(cfg *config.Config, handle *sql.DB, pm *permissions.Manager) *Permissions {
	return &Permissions{cfg: cfg, handle: handle, pm: pm}
}

// permCatalog 权限管理页渲染用的目录（模块/动作/取值域/文案）。
type permCatalogItem struct {
	Module string       `json:"module"`
	Label  string       `json:"label"`
	Items  []permAction `json:"items"`
}

type permAction struct {
	Action string   `json:"action"`
	Label  string   `json:"label"`
	Values []string `json:"values"`
}

// Get GET /api/permissions —— 矩阵 + 目录 + 角色表。
// controlled = 当前调用者可管辖的模块（矩阵页据此过滤可编辑的格子）。
// 读侧收口（与写权限镜像）：非 systemadmin 时 roles = 可见角色（自己 +
// CanGrantRole 通过者，附 grantable 标记）；matrix 行键 = 可见角色、行内
// 格子 = 管辖模块（未管辖模块的矩阵值不随响应泄露）；目录 = 管辖模块。
// 不可见角色的存在性与未管辖模块的取值不再泄露（systemadmin 全量）。
func (h *Permissions) Get(w http.ResponseWriter, r *http.Request) {
	catalog := []permCatalogItem{}
	for _, m := range permissions.Catalog {
		item := permCatalogItem{Module: m.Name, Label: m.Label, Items: []permAction{}}
		for _, a := range m.Actions {
			item.Items = append(item.Items, permAction{
				Action: a.Name, Label: a.Label, Values: a.Values,
			})
		}
		catalog = append(catalog, item)
	}
	u := currentUser(r)
	matrix := h.pm.Matrix()
	visibleRoles := h.pm.VisibleRoles(u.Role)
	controlled := h.pm.ControlledModules(u.Role)
	if !u.IsSystemAdmin() {
		// Matrix() 每次返回深拷贝，可安全原地剔除不可见行与未管辖格子
		visible := make(map[string]bool, len(visibleRoles))
		for _, vr := range visibleRoles {
			visible[vr.Key] = true
		}
		allowed := make(map[string]bool, len(controlled))
		for _, mod := range controlled {
			allowed[mod] = true
		}
		for role, cells := range matrix {
			if !visible[role] {
				delete(matrix, role)
				continue
			}
			for key := range cells {
				if mod, _, ok := permissions.ModuleAction(key); ok && !allowed[mod] {
					delete(cells, key)
				}
			}
		}
		filtered := make([]permCatalogItem, 0, len(catalog))
		for _, item := range catalog {
			if allowed[item.Module] {
				filtered = append(filtered, item)
			}
		}
		catalog = filtered
	}
	JSON(w, http.StatusOK, map[string]any{
		"catalog":    catalog,
		"matrix":     matrix,
		"roles":      visibleRoles,
		"controlled": controlled,
	})
}

// Update PUT /api/permissions，body: {"role": "<角色 key>", "cells": {"entries.view": "all", ...}}
// 只替换本次提交的模块（见 Manager.SaveRole）。
//
// 授权规则：不能授予自己没有的权限。逐格校验提交值是否被调用者自身的生效值
// 覆盖（作用域型：own 需自身 ∈ {own, all}，all 需自身 = all）。这条规则取代了
// 角色固定时期的「admin 只能编辑 normal 行」特例——角色可扩展后不再需要按角色名
// 硬编码层级。
// 另加两条护栏：目标角色必须是调用者可授予的（CanGrantRole，与读侧 VisibleRoles
// 同口径，否则可以改写读侧看不到的角色行）；不得修改自己所属角色行。
func (h *Permissions) Update(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Role  string            `json:"role"`
		Cells map[string]string `json:"cells"`
	}
	if err := Decode(r, &body); err != nil {
		Error(w, http.StatusBadRequest, err.Error())
		return
	}
	u := currentUser(r)
	if body.Role == "" {
		Error(w, http.StatusBadRequest, "role 不能为空")
		return
	}
	if !h.pm.RoleExists(body.Role) {
		Error(w, http.StatusBadRequest, "角色不存在: "+body.Role)
		return
	}
	if !permissions.IsConfigurableRole(body.Role) {
		Error(w, http.StatusForbidden, "系统管理员为代码地板，不可配置")
		return
	}
	// 不可改自己的角色行：授权规则虽已挡住「授予自己没有的」，但仍可把自己
	// 收窄到锁定自己，属于无收益的误操作面。
	if body.Role == u.Role {
		Error(w, http.StatusForbidden, "不能修改自己所属角色的权限行")
		return
	}
	// 读侧只暴露「自己 + 可授予的下级」（VisibleRoles），写侧必须同口径：
	// 缺这条时，持有 perm_admin 的角色可以改写读侧根本看不到的角色行
	// （逐格 Covers 只看提交值，覆盖不了「目标行本身是否可授予」）。
	if !u.IsSystemAdmin() && !h.pm.CanGrantRole(u.Role, body.Role) {
		Error(w, http.StatusForbidden,
			"无权配置角色 "+body.Role+" 的权限行：不能授予自己没有或与自己同级的权限")
		return
	}
	if body.Cells == nil {
		Error(w, http.StatusBadRequest, "cells 不能为空")
		return
	}
	// 逐格授权校验：提交值必须被调用者自身权限覆盖。
	if !u.IsSystemAdmin() {
		// 管辖范围：只能配置自己全部动作均非 deny 的模块。缺这条时，
		// 逐格 Covers 会放行「收窄」提交（deny 恒被覆盖），于是持有 perm_admin
		// 的角色可以剥夺任意角色（含内置 admin）在任意模块的权限——完整性/DoS。
		controlled := map[string]bool{}
		for _, mod := range h.pm.ControlledModules(u.Role) {
			controlled[mod] = true
		}
		for key, value := range body.Cells {
			module, action, ok := permissions.ModuleAction(key)
			if !ok {
				Error(w, http.StatusBadRequest, "非法的权限项: "+key)
				return
			}
			if !controlled[module] {
				Error(w, http.StatusForbidden,
					"无权配置模块 "+module+"：不能配置自己没有的模块")
				return
			}
			if !permissions.Covers(h.pm.Access(u.Role, module, action), value) {
				Error(w, http.StatusForbidden,
					"无权授予 "+key+"="+value+"：不能授予自己没有的权限")
				return
			}
		}
	}

	reload, err := h.pm.SaveRole(body.Role, body.Cells)
	if err != nil {
		Error(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := reload(); err != nil {
		Error(w, http.StatusInternalServerError, "重载权限矩阵失败")
		return
	}
	if h.cfg.Audit.Enabled && h.cfg.Audit.RecordDataChanges {
		detail := fmt.Sprintf("cells=%d", len(body.Cells))
		WriteAudit(h.handle, u.ID, u.Username, "permissions:update", "permissions",
			body.Role, detail, clientIP(r), r.UserAgent())
	}
	JSON(w, http.StatusOK, map[string]any{
		"status": "ok",
		"matrix": h.pm.Matrix(),
	})
}
