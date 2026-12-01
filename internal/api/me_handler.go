package api

import (
	"database/sql"
	"net/http"
	"strings"

	"github.com/c1ngular/aiformly/internal/permissions"
)

// Me 个人维度接口：跨信息类型的「我的填报」聚合视图。
// 登录即可访问（本人数据天然可查）；类型可见性与列表页同口径——
// 查看作用域 deny 的类型剔除（列表页本身 403，保证「查看全部」跳转可达）。
type Me struct {
	handle *sql.DB
	pm     *permissions.Manager
}

func NewMe(handle *sql.DB, pm *permissions.Manager) *Me {
	return &Me{handle: handle, pm: pm}
}

type myEntryItem struct {
	ID        int64  `json:"id"`
	Summary   string `json:"summary"`
	CreatedAt string `json:"created_at"`
	UpdatedAt string `json:"updated_at"`
}

type myTypeSummary struct {
	ID          int64         `json:"id"`
	Name        string        `json:"name"`
	Description string        `json:"description"`
	MyCount     int64         `json:"my_count"`
	CanCreate   bool          `json:"can_create"`
	Recent      []myEntryItem `json:"recent"`
}

// Summary GET /api/me/entries/summary —— 按信息类型聚合当前用户的填报：
// 类型名 + 我的记录数 + 最近 5 条（按最近更新排序，首个文本字段值作
// 摘要，与概览页「最近填报」同口径），以及该类型是否可填报（快捷按钮）。
func (h *Me) Summary(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	trows, err := h.handle.Query(`
		SELECT id, name, COALESCE(NULLIF(description, ''), ''),
		       COALESCE(NULLIF(config, ''), '{}')
		FROM registry_types WHERE enabled = 1
		ORDER BY sort_order, id`)
	if err != nil {
		Error(w, http.StatusInternalServerError, "查询信息类型失败")
		return
	}
	defer trows.Close()

	// 先收齐类型再逐个处理：迭代行集期间嵌套查询会占用池中另一连接，
	// 内存库场景下是独立的空库（无表）
	type typeCfg struct {
		t         myTypeSummary
		typePerms permissions.TypePerms
	}
	all := []typeCfg{}
	for trows.Next() {
		var t myTypeSummary
		var cfg string
		if err := trows.Scan(&t.ID, &t.Name, &t.Description, &cfg); err != nil {
			Error(w, http.StatusInternalServerError, "读取信息类型失败")
			return
		}
		all = append(all, typeCfg{t: t, typePerms: permissions.ParseTypeConfig(cfg)})
	}
	if err := trows.Err(); err != nil {
		Error(w, http.StatusInternalServerError, "读取信息类型失败")
		return
	}

	types := []myTypeSummary{}
	for _, it := range all {
		if h.pm.EntryScope(u.Role, it.typePerms, "view") == permissions.ValueDeny {
			continue
		}
		t := it.t
		t.CanCreate = h.pm.EntryScope(u.Role, it.typePerms, "create") != permissions.ValueDeny
		if err := h.fillMine(&t, u.ID); err != nil {
			Error(w, http.StatusInternalServerError, "查询我的填报失败")
			return
		}
		types = append(types, t)
	}
	JSON(w, http.StatusOK, map[string]any{"types": types})
}

// fillMine 填充单个类型的我的记录数与最近 5 条（无记录时 Recent 为空切片）。
func (h *Me) fillMine(t *myTypeSummary, userID int64) error {
	if err := h.handle.QueryRow(
		`SELECT COUNT(*) FROM entries WHERE registry_type_id = ? AND created_by = ?`,
		t.ID, userID).Scan(&t.MyCount); err != nil {
		return err
	}
	t.Recent = []myEntryItem{}
	if t.MyCount == 0 {
		return nil
	}
	rows, err := h.handle.Query(`
		SELECT e.id, e.created_at, e.updated_at
		FROM entries e
		WHERE e.registry_type_id = ? AND e.created_by = ?
		ORDER BY e.updated_at DESC, e.id DESC LIMIT 5`, t.ID, userID)
	if err != nil {
		return err
	}
	defer rows.Close()
	ids := []int64{}
	for rows.Next() {
		var it myEntryItem
		if err := rows.Scan(&it.ID, &it.CreatedAt, &it.UpdatedAt); err != nil {
			return err
		}
		t.Recent = append(t.Recent, it)
		ids = append(ids, it.ID)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	return h.fillSummaries(t.ID, ids, t.Recent)
}

// fillSummaries 摘要 = 类型内首个启用文本类字段的值（截断 40 字），
// 与 stats.Recent 摘要口径一致；无文本字段或值为空时回退「记录 #ID」。
func (h *Me) fillSummaries(typeID int64, ids []int64, items []myEntryItem) error {
	if len(ids) == 0 {
		return nil
	}
	var fieldID int64
	err := h.handle.QueryRow(`
		SELECT id FROM fields
		WHERE registry_type_id = ? AND enabled = 1
		  AND field_type IN ('text', 'textarea', 'url', 'email')
		ORDER BY sort_order, id LIMIT 1`, typeID).Scan(&fieldID)
	hasField := err == nil
	if err != nil && err != sql.ErrNoRows {
		return err
	}

	summaries := map[int64]string{}
	if hasField {
		ph := strings.Repeat("?,", len(ids))
		args := make([]any, 0, len(ids)+1)
		args = append(args, fieldID)
		for _, id := range ids {
			args = append(args, id)
		}
		rows, err := h.handle.Query(
			`SELECT entry_id, value FROM entry_values
			 WHERE field_id = ? AND entry_id IN (`+ph[:len(ph)-1]+`)`, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var entryID int64
			var value string
			if err := rows.Scan(&entryID, &value); err != nil {
				return err
			}
			summaries[entryID] = value
		}
		if err := rows.Err(); err != nil {
			return err
		}
	}
	for i := range items {
		items[i].Summary = truncateRunes(summaries[items[i].ID], 40)
		if items[i].Summary == "" {
			items[i].Summary = "记录 #" + strconvFormatInt(items[i].ID)
		}
	}
	return nil
}
