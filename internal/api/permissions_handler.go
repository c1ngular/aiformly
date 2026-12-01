package api

import (
	"database/sql"
	"fmt"
	"net/http"

	"github.com/c1ngular/aiformly/internal/config"
	"github.com/c1ngular/aiformly/internal/permissions"
)

// Permissions 权限矩阵接口：模块级矩阵的读取与保存。
// 读取：perm_admin 允许者（admin 及以上）；保存：admin 角色仅可写 user 行，
// systemadmin 可写 admin/user 两行（systemadmin 自身为代码地板不可写）。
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

// Get GET /api/permissions —— 全量矩阵（含种子缺省补全）+ 目录。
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
	JSON(w, http.StatusOK, map[string]any{
		"catalog": catalog,
		"matrix":  h.pm.Matrix(),
	})
}

// Update PUT /api/permissions，body: {"role": "admin"|"user", "cells": {"entries.view": "allow", ...}}
// 整角色整页替换；调用者为 admin 时仅允许 role=user（不可改自身角色行）。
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
	if body.Role != permissions.RoleAdmin && body.Role != permissions.RoleNormal {
		Error(w, http.StatusBadRequest, "role 只能是 admin 或 user")
		return
	}
	// 层级保护：运营管理员不可改自身角色行（systemadmin 行不在矩阵内）
	if !u.IsSystemAdmin() && body.Role != permissions.RoleNormal {
		Error(w, http.StatusForbidden, "运营管理员只能修改普通用户（user）的权限行")
		return
	}
	if body.Cells == nil {
		Error(w, http.StatusBadRequest, "cells 不能为空")
		return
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
