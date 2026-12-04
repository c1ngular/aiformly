package api

import (
	"database/sql"
	"net/http"
	"strings"

	"github.com/c1ngular/aiformly/internal/permissions"
	"github.com/c1ngular/aiformly/internal/search"
	"github.com/c1ngular/aiformly/internal/workflow"
)

// Search 全局搜索接口：跨信息类型关键字检索（FTS5 trigram，docs/search_design.md）。
// 登录即可；类型可见性与列表页同口径（view 作用域 deny 剔除 / own 限本人），
// 权限永远后置于 MATCH（服务端过滤，永不入索引）。
type Search struct {
	handle *sql.DB
	pm     *permissions.Manager
}

func NewSearch(handle *sql.DB, pm *permissions.Manager) *Search {
	return &Search{handle: handle, pm: pm}
}

type searchItem struct {
	ID        int64  `json:"id"`
	TypeID    int64  `json:"type_id"`
	TypeName  string `json:"type_name"`
	State     string `json:"state"`
	Title     string `json:"title"`
	Snippet   string `json:"snippet"` // HTML：文本已转义，命中片段 <mark> 包裹
	UpdatedAt string `json:"updated_at"`
}

// Search GET /api/search?q=&type_id=&state=&limit=&offset=
func (h *Search) Search(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if q == "" {
		Error(w, http.StatusBadRequest, "请输入搜索关键字")
		return
	}

	// 可见类型与作用域（与列表页同口径）：deny 剔除，own 限本人创建
	allTypes, ownTypes := h.visibleTypes(r)
	typeID := int64(queryInt(r, "type_id", 0))
	if typeID > 0 && !typeVisible(allTypes, ownTypes, typeID) {
		Error(w, http.StatusForbidden, "没有查看该类型信息数据的权限")
		return
	}
	// 状态筛选：仅对启用工作流的指定类型生效（与列表页同口径，非法值 400）
	state := strings.TrimSpace(r.URL.Query().Get("state"))
	if state != "" && typeID > 0 {
		if wf := h.typeWorkflow(typeID); wf != nil {
			if wf.State(state) == nil {
				Error(w, http.StatusBadRequest, "无效的状态筛选: "+state)
				return
			}
		} else {
			state = "" // 类型未启用工作流，忽略该参数（与列表页兼容语义一致）
		}
	} else if state != "" {
		Error(w, http.StatusBadRequest, "状态筛选需配合 type_id 使用")
		return
	}

	limit := queryInt(r, "limit", 20)
	if limit < 1 || limit > 50 {
		limit = 20
	}
	offset := queryInt(r, "offset", 0)
	if offset < 0 {
		offset = 0
	}

	results, total, err := search.Query(h.handle, q, search.Scope{
		AllTypes: allTypes,
		OwnTypes: ownTypes,
		UserID:   currentUser(r).ID,
		TypeID:   typeID,
		State:    state,
		Limit:    limit,
		Offset:   offset,
	})
	if err != nil {
		Error(w, http.StatusInternalServerError, "执行搜索失败")
		return
	}

	typeNames := h.typeNames()
	items := make([]searchItem, 0, len(results))
	for _, res := range results {
		items = append(items, searchItem{
			ID:        res.EntryID,
			TypeID:    res.TypeID,
			TypeName:  typeNames[res.TypeID],
			State:     res.State,
			Title:     res.Title,
			Snippet:   search.SnippetHTML(res.Snippet),
			UpdatedAt: res.UpdatedAt,
		})
	}
	JSON(w, http.StatusOK, map[string]any{
		"total": total, "limit": limit, "offset": offset, "items": items,
	})
}

// visibleTypes 按启用类型逐个解析当前用户 view 作用域：
// all 进 AllTypes，own 进 OwnTypes，deny 不入列（天然排除）。
func (h *Search) visibleTypes(r *http.Request) (allTypes, ownTypes []int64) {
	u := currentUser(r)
	rows, err := h.handle.Query(`
		SELECT id, COALESCE(NULLIF(config, ''), '{}') FROM registry_types WHERE enabled = 1`)
	if err != nil {
		return nil, nil // fail-open 无类型可见（查询故障走全局 500 不可控，返回空更保守）
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var cfg string
		if err := rows.Scan(&id, &cfg); err != nil {
			continue
		}
		switch h.pm.EntryScope(u.Role, permissions.ParseTypeConfig(cfg), "view") {
		case permissions.ValueAll:
			allTypes = append(allTypes, id)
		case permissions.ValueOwn:
			ownTypes = append(ownTypes, id)
		}
	}
	return allTypes, ownTypes
}

// typeNames 全部类型 id → 名称（结果标注用，未收录类型显示空）。
func (h *Search) typeNames() map[int64]string {
	out := map[int64]string{}
	rows, err := h.handle.Query(`SELECT id, name FROM registry_types`)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var name string
		if err := rows.Scan(&id, &name); err == nil {
			out[id] = name
		}
	}
	return out
}

// typeWorkflow 读取指定类型的工作流配置（类型不存在/未配置 → nil 未启用）。
func (h *Search) typeWorkflow(typeID int64) *workflow.Config {
	var config string
	if err := h.handle.QueryRow(
		`SELECT config FROM registry_types WHERE id = ?`, typeID).Scan(&config); err != nil {
		return nil
	}
	return workflow.Parse(config)
}

// typeVisible type_id 是否落在可见集合内。
func typeVisible(allTypes, ownTypes []int64, typeID int64) bool {
	for _, id := range allTypes {
		if id == int64(typeID) {
			return true
		}
	}
	for _, id := range ownTypes {
		if id == int64(typeID) {
			return true
		}
	}
	return false
}
