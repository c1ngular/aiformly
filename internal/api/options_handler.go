package api

import (
	"database/sql"
	"errors"
	"log"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/c1ngular/aiformly/internal/config"
	"github.com/c1ngular/aiformly/internal/permissions"
	"github.com/c1ngular/aiformly/internal/policy"
	"github.com/c1ngular/aiformly/internal/search"
)

// Options 选项集/选项管理接口。
// 核心约束：value 全集合内唯一、禁止逗号（多选逗号分隔存储）、创建后不可变；
// 删除引用阻断：集合被字段引用、选项被信息数据引用或有子节点时返回 409。
type Options struct {
	cfg    *config.Config
	handle *sql.DB
	pm     *permissions.Manager
}

func NewOptions(cfg *config.Config, handle *sql.DB, pm *permissions.Manager) *Options {
	return &Options{cfg: cfg, handle: handle, pm: pm}
}

// pol 按当前 pm 构造判定器（不缓存，避免 pm 替换/重载后持有旧引用）。
func (h *Options) pol() *policy.Policy { return policy.New(h.handle, h.pm) }

// OptionsForType GET /api/registry-types/{id}/options
//
// 填报表单渲染 select/multiselect 所需的选项，按「类型 → 其字段引用的选项集」
// 一次性返回，形状为 {"sets": {"<选项集ID>": {kind, leaf_only, options: [...]}}}。
//
// 这是填报表单的专用入口，取代原先让普通用户直接调 GET /api/option-sets
// 与 /api/option-sets/{id}/options：后两者是管理视图（列表/详情），对非管理员
// 开放等于给了任意登录用户枚举全部选项集的手段。现在三个管理读端点统一收口到
// option_admin.admin，表单渲染只走本端点——按类型 view 作用域收口，
// 用户只能拿到自己看得见的类型所引用的选项。
//
// 必须同时下发选项集元信息（kind / leaf_only）：渲染树形集合需要 parent_id
// 层级与「是否仅叶子可选」，缺了会把 leaf_only=false 的集合误渲染成仅叶子可选。
func (h *Options) OptionsForType(w http.ResponseWriter, r *http.Request) {
	typeID, err := pathID(r)
	if err != nil {
		Error(w, http.StatusBadRequest, "无效的信息类型 ID")
		return
	}
	u := currentUser(r)
	visible, err := h.pol().CanViewType(u.Role, typeID)
	if err != nil {
		Error(w, http.StatusInternalServerError, "校验类型权限失败")
		return
	}
	if !visible {
		Error(w, http.StatusForbidden, "没有查看该类型信息数据的权限")
		return
	}

	type setMeta struct {
		Kind     string   `json:"kind"`
		LeafOnly bool     `json:"leaf_only"`
		Options  []Option `json:"options"`
	}
	out := map[string]*setMeta{}

	// 先取该类型启用字段引用的选项集元信息
	setRows, err := h.handle.Query(`
		SELECT DISTINCT s.id, s.kind, s.leaf_only
		FROM option_sets s
		JOIN fields f ON f.option_set_id = s.id
		WHERE f.registry_type_id = ? AND f.enabled = 1`, typeID)
	if err != nil {
		Error(w, http.StatusInternalServerError, "查询选项集失败")
		return
	}
	for setRows.Next() {
		var id int64
		var kind string
		var leafOnly int
		if err := setRows.Scan(&id, &kind, &leafOnly); err != nil {
			setRows.Close()
			Error(w, http.StatusInternalServerError, "读取选项集失败")
			return
		}
		out[strconv.FormatInt(id, 10)] = &setMeta{
			Kind: kind, LeafOnly: leafOnly != 0, Options: []Option{},
		}
	}
	if err := setRows.Err(); err != nil {
		setRows.Close()
		Error(w, http.StatusInternalServerError, "读取选项集失败")
		return
	}
	setRows.Close()

	rows, err := h.handle.Query(`
		SELECT DISTINCT o.id, o.option_set_id, o.parent_id, o.label, o.value, o.color,
		       o.sort_order, o.enabled
		FROM options o
		JOIN fields f ON f.option_set_id = o.option_set_id
		WHERE f.registry_type_id = ? AND f.enabled = 1
		ORDER BY o.option_set_id, o.sort_order, o.id`, typeID)
	if err != nil {
		Error(w, http.StatusInternalServerError, "查询选项失败")
		return
	}
	defer rows.Close()

	for rows.Next() {
		o, err := scanOption(rows)
		if err != nil {
			Error(w, http.StatusInternalServerError, "读取选项失败")
			return
		}
		if m := out[strconv.FormatInt(o.OptionSetID, 10)]; m != nil {
			m.Options = append(m.Options, o)
		}
	}
	if err := rows.Err(); err != nil {
		Error(w, http.StatusInternalServerError, "读取选项失败")
		return
	}
	JSON(w, http.StatusOK, map[string]any{"sets": out})
}

type OptionSet struct {
	ID          int64  `json:"id"`
	Code        string `json:"code"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Kind        string `json:"kind"`      // list / tree
	LeafOnly    bool   `json:"leaf_only"` // 树形集合：仅允许选择叶子节点（默认 true）
	OptionCount int    `json:"option_count"`
	InUse       bool   `json:"in_use"` // 是否被字段引用
	CreatedAt   string `json:"created_at"`
	UpdatedAt   string `json:"updated_at"`
}

type Option struct {
	ID          int64  `json:"id"`
	OptionSetID int64  `json:"option_set_id"`
	ParentID    *int64 `json:"parent_id"`
	Label       string `json:"label"`
	Value       string `json:"value"`
	Color       string `json:"color"`
	SortOrder   int    `json:"sort_order"`
	Enabled     bool   `json:"enabled"`
}

// maxTreeDepth 树形选项最大层级（根为 1）。
const maxTreeDepth = 3

// ListSets GET /api/option-sets
func (h *Options) ListSets(w http.ResponseWriter, r *http.Request) {
	rows, err := h.handle.Query(`
		SELECT s.id, s.code, s.name, s.description, s.kind, s.leaf_only, s.created_at, s.updated_at,
		       (SELECT COUNT(*) FROM options o WHERE o.option_set_id = s.id),
		       EXISTS(SELECT 1 FROM fields f WHERE f.option_set_id = s.id)
		FROM option_sets s ORDER BY s.id`)
	if err != nil {
		Error(w, http.StatusInternalServerError, "查询选项集失败")
		return
	}
	defer rows.Close()

	list := []OptionSet{}
	for rows.Next() {
		var s OptionSet
		var inUse int
		if err := rows.Scan(&s.ID, &s.Code, &s.Name, &s.Description, &s.Kind, &s.LeafOnly,
			&s.CreatedAt, &s.UpdatedAt, &s.OptionCount, &inUse); err != nil {
			Error(w, http.StatusInternalServerError, "读取选项集失败")
			return
		}
		s.InUse = inUse == 1
		list = append(list, s)
	}
	JSON(w, http.StatusOK, list)
}

// GetSet GET /api/option-sets/{id} — 管理视图，路由层已收口到 option_admin.admin；
// 填报表单渲染改走 OptionsForType（按类型 view 作用域收口）。
func (h *Options) GetSet(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		Error(w, http.StatusBadRequest, "非法的选项集 ID")
		return
	}
	var s OptionSet
	err = h.handle.QueryRow(
		`SELECT id, code, name, description, kind, leaf_only, created_at, updated_at FROM option_sets WHERE id = ?`,
		id,
	).Scan(&s.ID, &s.Code, &s.Name, &s.Description, &s.Kind, &s.LeafOnly, &s.CreatedAt, &s.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		Error(w, http.StatusNotFound, "选项集不存在")
		return
	}
	if err != nil {
		Error(w, http.StatusInternalServerError, "查询选项集失败")
		return
	}
	JSON(w, http.StatusOK, s)
}

// CreateSet POST /api/option-sets
func (h *Options) CreateSet(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Code        string `json:"code"`
		Name        string `json:"name"`
		Description string `json:"description"`
		Kind        string `json:"kind"`
		LeafOnly    *bool  `json:"leaf_only"`
	}
	if err := Decode(r, &body); err != nil {
		Error(w, http.StatusBadRequest, err.Error())
		return
	}
	if strings.TrimSpace(body.Code) == "" || strings.TrimSpace(body.Name) == "" {
		Error(w, http.StatusBadRequest, "选项集 code 和名称不能为空")
		return
	}
	if body.Kind == "" {
		body.Kind = "list"
	}
	if body.Kind != "list" && body.Kind != "tree" {
		Error(w, http.StatusBadRequest, "无效的选项集结构: "+body.Kind)
		return
	}
	leafOnly := 1
	if body.LeafOnly != nil && !*body.LeafOnly {
		leafOnly = 0
	}
	res, err := h.handle.Exec(`
		INSERT INTO option_sets (code, name, description, kind, leaf_only) VALUES (?, ?, ?, ?, ?)`,
		body.Code, body.Name, body.Description, body.Kind, leafOnly)
	if isUniqueViolation(err) {
		Error(w, http.StatusConflict, "选项集 code 已存在")
		return
	}
	if err != nil {
		Error(w, http.StatusInternalServerError, "创建选项集失败")
		return
	}
	id, _ := res.LastInsertId()
	h.audit(r, "option_set:create", id, body.Code)
	JSON(w, http.StatusOK, map[string]any{"id": id, "status": "ok"})
}

// UpdateSet PUT /api/option-sets/{id}（code/kind 不可变）
func (h *Options) UpdateSet(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		Error(w, http.StatusBadRequest, "无效的选项集 ID")
		return
	}
	var body struct {
		Name        string `json:"name"`
		Description string `json:"description"`
		LeafOnly    *bool  `json:"leaf_only"`
	}
	if err := Decode(r, &body); err != nil {
		Error(w, http.StatusBadRequest, err.Error())
		return
	}
	if strings.TrimSpace(body.Name) == "" {
		Error(w, http.StatusBadRequest, "选项集名称不能为空")
		return
	}
	var code string
	if err := h.handle.QueryRow(`SELECT code FROM option_sets WHERE id = ?`, id).
		Scan(&code); err == sql.ErrNoRows {
		Error(w, http.StatusNotFound, "选项集不存在")
		return
	} else if err != nil {
		Error(w, http.StatusInternalServerError, "读取选项集失败")
		return
	}
	if body.LeafOnly != nil {
		leafOnly := 1
		if !*body.LeafOnly {
			leafOnly = 0
		}
		if _, err := h.handle.Exec(`
			UPDATE option_sets SET leaf_only = ?, updated_at = datetime('now')
			WHERE id = ?`, leafOnly, id); err != nil {
			Error(w, http.StatusInternalServerError, "更新选项集失败")
			return
		}
	}
	if _, err := h.handle.Exec(`
		UPDATE option_sets SET name = ?, description = ?, updated_at = datetime('now')
		WHERE id = ?`, body.Name, body.Description, id); err != nil {
		Error(w, http.StatusInternalServerError, "更新选项集失败")
		return
	}
	h.audit(r, "option_set:update", id, code)
	JSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// DeleteSet DELETE /api/option-sets/{id}（被字段引用时阻断）
func (h *Options) DeleteSet(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		Error(w, http.StatusBadRequest, "无效的选项集 ID")
		return
	}
	var code string
	if err := h.handle.QueryRow(`SELECT code FROM option_sets WHERE id = ?`, id).
		Scan(&code); err == sql.ErrNoRows {
		Error(w, http.StatusNotFound, "选项集不存在")
		return
	} else if err != nil {
		Error(w, http.StatusInternalServerError, "读取选项集失败")
		return
	}
	var refCount int
	if err := h.handle.QueryRow(
		`SELECT COUNT(*) FROM fields WHERE option_set_id = ?`, id).Scan(&refCount); err != nil {
		Error(w, http.StatusInternalServerError, "检查字段引用失败")
		return
	}
	if refCount > 0 {
		Error(w, http.StatusConflict, "该选项集被字段引用，不能删除；请先解除引用")
		return
	}
	if _, err := h.handle.Exec(`DELETE FROM option_sets WHERE id = ?`, id); err != nil {
		Error(w, http.StatusInternalServerError, "删除选项集失败")
		return
	}
	h.audit(r, "option_set:delete", id, code)
	JSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// ListOptions GET /api/option-sets/{id}/options（含停用项）
func (h *Options) ListOptions(w http.ResponseWriter, r *http.Request) {
	setID, ok := h.setIDOr404(w, r)
	if !ok {
		return
	}
	rows, err := h.handle.Query(`
		SELECT id, option_set_id, parent_id, label, value, color, sort_order, enabled
		FROM options WHERE option_set_id = ? ORDER BY sort_order, id`, setID)
	if err != nil {
		Error(w, http.StatusInternalServerError, "查询选项失败")
		return
	}
	defer rows.Close()

	list := []Option{}
	for rows.Next() {
		o, err := scanOption(rows)
		if err != nil {
			Error(w, http.StatusInternalServerError, "读取选项失败")
			return
		}
		list = append(list, o)
	}
	JSON(w, http.StatusOK, list)
}

// CreateOptions POST /api/option-sets/{id}/options，body: {"items": [{label, value, parent_id?}]}
func (h *Options) CreateOptions(w http.ResponseWriter, r *http.Request) {
	setID, ok := h.setIDOr404(w, r)
	if !ok {
		return
	}
	var body struct {
		Items []struct {
			Label    string `json:"label"`
			Value    string `json:"value"`
			Color    string `json:"color"`
			ParentID *int64 `json:"parent_id"`
		} `json:"items"`
	}
	if err := Decode(r, &body); err != nil {
		Error(w, http.StatusBadRequest, err.Error())
		return
	}
	if len(body.Items) == 0 {
		Error(w, http.StatusBadRequest, "至少提供一个选项")
		return
	}
	var kind string
	if err := h.handle.QueryRow(`SELECT kind FROM option_sets WHERE id = ?`, setID).
		Scan(&kind); err != nil {
		Error(w, http.StatusNotFound, "选项集不存在")
		return
	}

	for i, item := range body.Items {
		if msg := validateOptionBody(item.Label, item.Value); msg != "" {
			Error(w, http.StatusBadRequest, "第 "+strconv.Itoa(i+1)+" 项: "+msg)
			return
		}
		item.Color = strings.TrimSpace(item.Color)
		if !validOptionColor(item.Color) {
			Error(w, http.StatusBadRequest, "第 "+strconv.Itoa(i+1)+" 项: 颜色须为 #RRGGBB 格式")
			return
		}
		// list 集合强制平铺；tree 集合校验父节点存在与层级上限
		if kind == "list" {
			if item.ParentID != nil {
				Error(w, http.StatusBadRequest, "list 结构的选项集不支持子选项")
				return
			}
		} else if item.ParentID != nil {
			depth, err := h.optionDepth(setID, *item.ParentID)
			if err == sql.ErrNoRows {
				Error(w, http.StatusBadRequest, "父选项不存在或不属于该选项集")
				return
			} else if err != nil {
				Error(w, http.StatusInternalServerError, "计算选项层级失败")
				return
			}
			if depth+1 > maxTreeDepth {
				Error(w, http.StatusBadRequest, "选项层级不能超过 "+strconv.Itoa(maxTreeDepth)+" 层")
				return
			}
		}
	}

	// 追加到末尾
	var baseSort int
	if err := h.handle.QueryRow(
		`SELECT COALESCE(MAX(sort_order) + 1, 0) FROM options WHERE option_set_id = ?`, setID).
		Scan(&baseSort); err != nil {
		Error(w, http.StatusInternalServerError, "计算排序号失败")
		return
	}

	tx, err := h.handle.Begin()
	if err != nil {
		Error(w, http.StatusInternalServerError, "开启事务失败")
		return
	}
	defer tx.Rollback()
	ids := make([]int64, 0, len(body.Items))
	for i, item := range body.Items {
		res, err := tx.Exec(`
			INSERT INTO options (option_set_id, parent_id, label, value, color, sort_order)
			VALUES (?, ?, ?, ?, ?, ?)`,
			setID, item.ParentID, item.Label, item.Value, item.Color, baseSort+i)
		if isUniqueViolation(err) {
			Error(w, http.StatusConflict, "选项值 "+item.Value+" 在该选项集中已存在")
			return
		}
		if err != nil {
			Error(w, http.StatusInternalServerError, "创建选项失败")
			return
		}
		id, _ := res.LastInsertId()
		ids = append(ids, id)
	}
	if err := tx.Commit(); err != nil {
		Error(w, http.StatusInternalServerError, "提交选项创建失败")
		return
	}
	if h.cfg.Audit.Enabled && h.cfg.Audit.RecordDataChanges {
		u := currentUser(r)
		detail := "items=" + strconv.Itoa(len(ids))
		WriteAudit(h.handle, u.ID, u.Username, "option:create", "option_set",
			strconvFormatInt(setID), detail, clientIP(r), r.UserAgent())
	}
	JSON(w, http.StatusOK, map[string]any{"ids": ids, "status": "ok"})
}

// UpdateOption PUT /api/options/{id}（value/parent_id 不可变）
func (h *Options) UpdateOption(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		Error(w, http.StatusBadRequest, "无效的选项 ID")
		return
	}
	var body struct {
		Label     string `json:"label"`
		Color     string `json:"color"`
		SortOrder int    `json:"sort_order"`
		Enabled   bool   `json:"enabled"`
	}
	if err := Decode(r, &body); err != nil {
		Error(w, http.StatusBadRequest, err.Error())
		return
	}
	if msg := validateOptionBody(body.Label, "x"); msg != "" {
		Error(w, http.StatusBadRequest, msg)
		return
	}
	body.Color = strings.TrimSpace(body.Color)
	if !validOptionColor(body.Color) {
		Error(w, http.StatusBadRequest, "颜色须为 #RRGGBB 格式")
		return
	}
	var setID int64
	var value string
	var oldEnabled int
	if err := h.handle.QueryRow(
		`SELECT option_set_id, value, enabled FROM options WHERE id = ?`, id).
		Scan(&setID, &value, &oldEnabled); err == sql.ErrNoRows {
		Error(w, http.StatusNotFound, "选项不存在")
		return
	} else if err != nil {
		Error(w, http.StatusInternalServerError, "读取选项失败")
		return
	}
	// 停用被显示条件引用的选项会留下永不满足的死条件，先阻断
	if oldEnabled == 1 && !body.Enabled {
		depNames, err := visibilityOptionDependents(h.handle, setID, value)
		if err != nil {
			Error(w, http.StatusInternalServerError, "检查显示条件引用失败")
			return
		}
		if len(depNames) > 0 {
			Error(w, http.StatusConflict,
				"该选项被字段显示条件引用（"+strings.Join(depNames, "、")+"），不能停用；请先调整相关字段的显示条件")
			return
		}
	}
	if _, err := h.handle.Exec(`
		UPDATE options SET label = ?, color = ?, sort_order = ?, enabled = ?,
		                   updated_at = datetime('now')
		WHERE id = ?`,
		body.Label, body.Color, body.SortOrder, boolToInt(body.Enabled), id); err != nil {
		Error(w, http.StatusInternalServerError, "更新选项失败")
		return
	}
	// 标签变更影响全局搜索索引的选项渲染（fail-open，维护页全量重建兜底）
	if err := search.RebuildTypesForOptionSet(h.handle, setID); err != nil {
		log.Printf("刷新搜索索引失败（option_set=%d）: %v", setID, err)
	}
	h.auditOption(r, "option:update", setID, id, value)
	JSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// DeleteOption DELETE /api/options/{id}（有子节点或被信息数据引用时阻断）
func (h *Options) DeleteOption(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		Error(w, http.StatusBadRequest, "无效的选项 ID")
		return
	}
	var setID int64
	var value string
	if err := h.handle.QueryRow(
		`SELECT option_set_id, value FROM options WHERE id = ?`, id).
		Scan(&setID, &value); err == sql.ErrNoRows {
		Error(w, http.StatusNotFound, "选项不存在")
		return
	} else if err != nil {
		Error(w, http.StatusInternalServerError, "读取选项失败")
		return
	}
	var childCount int
	if err := h.handle.QueryRow(
		`SELECT COUNT(*) FROM options WHERE parent_id = ?`, id).Scan(&childCount); err != nil {
		Error(w, http.StatusInternalServerError, "检查子选项失败")
		return
	}
	if childCount > 0 {
		Error(w, http.StatusConflict, "该选项包含子选项，不能删除；请先删除子选项")
		return
	}
	inUse, err := h.optionValueInUse(setID, value)
	if err != nil {
		Error(w, http.StatusInternalServerError, "检查信息数据引用失败")
		return
	}
	if inUse {
		Error(w, http.StatusConflict, "该选项已被信息数据引用，不能删除；建议改用停用")
		return
	}
	// 被显示条件引用的选项不可删除（条件取值随之失效）
	depNames, err := visibilityOptionDependents(h.handle, setID, value)
	if err != nil {
		Error(w, http.StatusInternalServerError, "检查显示条件引用失败")
		return
	}
	if len(depNames) > 0 {
		Error(w, http.StatusConflict,
			"该选项被字段显示条件引用（"+strings.Join(depNames, "、")+"），不能删除；请先调整相关字段的显示条件")
		return
	}
	if _, err := h.handle.Exec(`DELETE FROM options WHERE id = ?`, id); err != nil {
		Error(w, http.StatusInternalServerError, "删除选项失败")
		return
	}
	h.auditOption(r, "option:delete", setID, id, value)
	JSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// Sort PUT /api/option-sets/{id}/options/sort，body: {"ids": [选项ID，按新顺序]}
func (h *Options) Sort(w http.ResponseWriter, r *http.Request) {
	setID, ok := h.setIDOr404(w, r)
	if !ok {
		return
	}
	var body struct {
		IDs []int64 `json:"ids"`
	}
	if err := Decode(r, &body); err != nil {
		Error(w, http.StatusBadRequest, err.Error())
		return
	}
	tx, err := h.handle.Begin()
	if err != nil {
		Error(w, http.StatusInternalServerError, "开启事务失败")
		return
	}
	defer tx.Rollback()
	for i, optionID := range body.IDs {
		res, err := tx.Exec(`UPDATE options SET sort_order = ?
			WHERE id = ? AND option_set_id = ?`, i, optionID, setID)
		if err != nil {
			Error(w, http.StatusInternalServerError, "更新排序失败")
			return
		}
		if n, _ := res.RowsAffected(); n == 0 {
			Error(w, http.StatusBadRequest, "选项不属于该选项集或不存在")
			return
		}
	}
	if err := tx.Commit(); err != nil {
		Error(w, http.StatusInternalServerError, "提交排序失败")
		return
	}
	JSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// ---------- 内部辅助 ----------

type optionScanner interface {
	Scan(dest ...any) error
}

func scanOption(rs optionScanner) (Option, error) {
	var o Option
	var enabled int
	var parentID sql.NullInt64
	if err := rs.Scan(&o.ID, &o.OptionSetID, &parentID, &o.Label, &o.Value,
		&o.Color, &o.SortOrder, &enabled); err != nil {
		return o, err
	}
	o.Enabled = enabled == 1
	if parentID.Valid {
		v := parentID.Int64
		o.ParentID = &v
	}
	return o, nil
}

// validateOptionBody 校验 label/value：非空、≤100 字符、value 禁止逗号。
func validateOptionBody(label, value string) string {
	if strings.TrimSpace(label) == "" {
		return "选项名称不能为空"
	}
	if strings.TrimSpace(value) == "" {
		return "选项值不能为空"
	}
	if strings.Contains(value, ",") || strings.Contains(value, "，") {
		return "选项值不能包含逗号（多选值按逗号分隔存储）"
	}
	return ""
}

// validOptionColor 选项颜色：空（未设置）或 #RRGGBB。
func validOptionColor(c string) bool {
	if c == "" {
		return true
	}
	return optionColorRe.MatchString(c)
}

var optionColorRe = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)

// setIDOr404 解析路径 ID 并确认选项集存在。
func (h *Options) setIDOr404(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := pathID(r)
	if err != nil {
		Error(w, http.StatusBadRequest, "无效的选项集 ID")
		return 0, false
	}
	var n int
	if err := h.handle.QueryRow(
		`SELECT COUNT(*) FROM option_sets WHERE id = ?`, id).Scan(&n); err != nil || n == 0 {
		Error(w, http.StatusNotFound, "选项集不存在")
		return 0, false
	}
	return id, true
}

// optionDepth 计算选项在树中的层级（根为 1）；parent 必须属于该集合。
func (h *Options) optionDepth(setID, optionID int64) (int, error) {
	depth := 0
	current := optionID
	for i := 0; i < maxTreeDepth+1; i++ {
		var parent sql.NullInt64
		var sid int64
		err := h.handle.QueryRow(
			`SELECT option_set_id, parent_id FROM options WHERE id = ?`, current).
			Scan(&sid, &parent)
		if err == sql.ErrNoRows || (err == nil && sid != setID) {
			return 0, sql.ErrNoRows // 不存在或不属于该集合
		}
		if err != nil {
			return 0, err
		}
		depth++
		if !parent.Valid {
			return depth, nil
		}
		current = parent.Int64
	}
	return depth, nil
}

// optionValueInUse 检查 value 是否被该集合字段的信息数据引用。
// 多选值为逗号分隔，按 token 精确匹配；单选整体精确匹配。
func (h *Options) optionValueInUse(setID int64, value string) (bool, error) {
	rows, err := h.handle.Query(`
		SELECT ev.value FROM entry_values ev
		JOIN fields f ON f.id = ev.field_id
		WHERE f.option_set_id = ?`, setID)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			return false, err
		}
		for _, token := range strings.Split(v, ",") {
			if strings.TrimSpace(token) == value {
				return true, nil
			}
		}
	}
	return false, rows.Err()
}

// audit 统一写审计（可被配置关闭）。
func (h *Options) audit(r *http.Request, action string, objectID int64, detail string) {
	if !h.cfg.Audit.Enabled || !h.cfg.Audit.RecordDataChanges {
		return
	}
	u := currentUser(r)
	WriteAudit(h.handle, u.ID, u.Username, action, "option_set",
		strconvFormatInt(objectID), detail, clientIP(r), r.UserAgent())
}

func (h *Options) auditOption(r *http.Request, action string, setID, optionID int64, value string) {
	if !h.cfg.Audit.Enabled || !h.cfg.Audit.RecordDataChanges {
		return
	}
	u := currentUser(r)
	WriteAudit(h.handle, u.ID, u.Username, action, "option",
		strconvFormatInt(optionID), "set="+strconvFormatInt(setID)+",value="+value,
		clientIP(r), r.UserAgent())
}
