package api

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/microcosm-cc/bluemonday"

	"github.com/c1ngular/aiformly/internal/config"
	"github.com/c1ngular/aiformly/internal/fields"
	"github.com/c1ngular/aiformly/internal/permissions"
	"github.com/c1ngular/aiformly/internal/policy"
	"github.com/c1ngular/aiformly/internal/search"
	"github.com/c1ngular/aiformly/internal/workflow"
)

// Entries 信息记录接口：动态字段的增删改查 + 按字段筛选。
// 权限模型（权限矩阵，docs 与 internal/permissions）：
//   - 模块级矩阵（entries.view/create/update/delete/export）+ 类型级覆盖
//     （registry_types.config permissions 键）合并生效；
//   - view/update/delete 的 own 作用域 = 仅本人创建的记录；all = 全部。
type Entries struct {
	cfg    *config.Config
	handle *sql.DB
	pm     *permissions.Manager
}

func NewEntries(cfg *config.Config, handle *sql.DB, pm *permissions.Manager) *Entries {
	return &Entries{cfg: cfg, handle: handle, pm: pm}
}

// pol 按当前 pm 构造判定器（不缓存，避免 pm 替换/重载后持有旧引用）。
func (h *Entries) pol() *policy.Policy { return policy.New(h.handle, h.pm) }

// richtextPolicy 富文本入库净化白名单（UGC 级：段落/标题/加粗/斜体/列表/
// 链接/图片/表格等结构性标签，剥 script/style/事件属性）。
var richtextPolicy = bluemonday.UGCPolicy()

type entryRow struct {
	ID             int64           `json:"id"`
	RegistryTypeID int64           `json:"registry_type_id"`
	CreatedBy      int64           `json:"created_by"`
	State          string          `json:"state"` // 工作流状态 key；'' = 类型未启用工作流
	Values         json.RawMessage `json:"values"`
	CreatedByName  string          `json:"created_by_name"`
	UpdatedByName  string          `json:"updated_by_name"`
	CreatedAt      string          `json:"created_at"`
	UpdatedAt      string          `json:"updated_at"`
}

const entrySelect = `
	SELECT e.id, e.registry_type_id, e.created_by, e.state, e.created_at, e.updated_at,
	       cu.display_name, uu.display_name
	FROM entries e
	JOIN users cu ON cu.id = e.created_by
	JOIN users uu ON uu.id = e.updated_by`

// entryFilterQuery 构造 List/Export 共用的筛选条件（类型、时间、创建者、
// 字段值、关键字）。返回 WHERE 子句与参数。viewScope 为调用方解析好的
// 查看作用域（all/own；deny 由调用方先行 403）。
func (h *Entries) entryFilterQuery(r *http.Request, typeID int64, viewScope string) (string, []any, error) {
	where := []string{"e.registry_type_id = ?"}
	args := []any{typeID}
	if from := r.URL.Query().Get("from"); from != "" {
		where = append(where, "e.created_at >= ?")
		args = append(args, from)
	}
	if to := r.URL.Query().Get("to"); to != "" {
		where = append(where, "e.created_at <= ?")
		args = append(args, to+" 23:59:59")
	}
	// 数据可见性：own 作用域强制按本人过滤（忽略请求里的 created_by 参数）；
	// all 作用域可按任意创建者筛选。
	u := currentUser(r)
	if viewScope == permissions.ValueOwn {
		where = append(where, "e.created_by = ?")
		args = append(args, u.ID)
	} else if createdBy := r.URL.Query().Get("created_by"); createdBy != "" {
		uid, err := strconv.ParseInt(createdBy, 10, 64)
		if err != nil || uid < 1 {
			return "", nil, fmt.Errorf("无效的创建者筛选")
		}
		where = append(where, "e.created_by = ?")
		args = append(args, uid)
	}
	// 按状态筛选：state=状态 key（仅启用工作流的类型；未启用时忽略该参数，
	// 保持旧客户端兼容；启用后非法值 400 与字段筛选同口径）
	if wf := h.typeWorkflow(typeID); wf != nil {
		if state := strings.TrimSpace(r.URL.Query().Get("state")); state != "" {
			if wf.State(state) == nil {
				return "", nil, fmt.Errorf("无效的状态筛选: %s", state)
			}
			where = append(where, "e.state = ?")
			args = append(args, state)
		}
	}
	// 按字段筛选：f_{field_id}=value，多选按 token 匹配
	if _, err := h.addFieldFilters(r, typeID, &where, &args); err != nil {
		return "", nil, err
	}
	// 关键字：对本类型文本类字段做 LIKE
	if q := strings.TrimSpace(r.URL.Query().Get("q")); q != "" {
		where = append(where, `e.id IN (
			SELECT DISTINCT v.entry_id FROM entry_values v
			JOIN fields f ON f.id = v.field_id
			WHERE f.registry_type_id = ? AND f.enabled = 1
			  AND f.field_type IN ('text', 'textarea', 'url', 'email')
			  AND v.value LIKE ? ESCAPE '\')`)
		args = append(args, typeID, "%"+likeEscape(q)+"%")
	}
	return "WHERE " + strings.Join(where, " AND "), args, nil
}

// entryDefaultOrder 列表默认排序：最新创建在前（导出与列表同口径）。
const entryDefaultOrder = "ORDER BY e.created_at DESC, e.id DESC"

// fieldSortExpr 字段值在 ORDER BY 中的排序表达式（sv 为该字段值的值行，
// o 为选项行，均由调用方按需 LEFT JOIN）。number/rate 按数值序；select 按
// 选项集定义顺序（sort_order，孤立值退化为末尾）；其余类型（含日期/区间/
// 是否等零填充文本）按字典序 NOCASE。多值/上传/富文本即便管理员开启排序
// 也按原串文本序，确定性不破。
func fieldSortExpr(f Field) string {
	switch f.FieldType {
	case "number", "rate":
		return "CAST(sv.value AS REAL)"
	case "select":
		return "COALESCE(o.sort_order, 1000000)"
	default:
		return "sv.value COLLATE NOCASE"
	}
}

// entrySortClause 解析 sort/order 查询参数为 JOIN 子句与 ORDER BY 子句。
// 白名单键：系统列 id / created_at / updated_at / created_by（创建人显示名），
// 以及本类型启用字段中 config.sortable=1 的 f_{field_id}；其余一律回退默认
// 排序（与旧客户端、已删字段/关闭排序后的失效列头兼容）。返回的 args 须
// 紧跟在 entrySelect 之后传入（JOIN 占位符先于 WHERE 占位符求值）。
func (h *Entries) entrySortClause(r *http.Request, typeID int64) (string, string, []any, error) {
	sortKey := r.URL.Query().Get("sort")
	dir := "ASC"
	if strings.EqualFold(r.URL.Query().Get("order"), "desc") {
		dir = "DESC"
	}
	if sortKey == "" {
		return "", entryDefaultOrder, nil, nil
	}
	switch sortKey {
	case "id":
		return "", "ORDER BY e.id " + dir + ", e.id DESC", nil, nil
	case "created_at":
		return "", "ORDER BY e.created_at " + dir + ", e.id DESC", nil, nil
	case "updated_at":
		return "", "ORDER BY e.updated_at " + dir + ", e.id DESC", nil, nil
	case "created_by":
		return "", "ORDER BY cu.display_name COLLATE NOCASE " + dir + ", e.id DESC", nil, nil
	}
	// 字段排序：f_{field_id}，仅接受启用且 config.sortable=1 的字段
	if !strings.HasPrefix(sortKey, "f_") {
		return "", entryDefaultOrder, nil, nil
	}
	fieldID, err := strconv.ParseInt(strings.TrimPrefix(sortKey, "f_"), 10, 64)
	if err != nil {
		return "", entryDefaultOrder, nil, nil
	}
	enabled, err := h.loadEnabledFields(typeID)
	if err != nil {
		return "", "", nil, err
	}
	for _, f := range enabled {
		if f.ID != fieldID {
			continue
		}
		def, ok := fields.Get(f.FieldType)
		if !ok {
			break
		}
		cfg, err := fields.ParseConfig(def, string(f.Config))
		if err != nil {
			break
		}
		if sv, _ := cfg["sortable"].(float64); sv != 1 {
			break // 该字段关闭了列表排序，回退默认
		}
		join := "LEFT JOIN entry_values sv ON sv.entry_id = e.id AND sv.field_id = ?"
		joinArgs := []any{fieldID}
		expr := fieldSortExpr(f)
		if f.FieldType == "select" && f.OptionSetID != nil {
			join += " LEFT JOIN options o ON o.option_set_id = ? AND o.value = sv.value"
			joinArgs = append(joinArgs, *f.OptionSetID)
		} else if f.FieldType == "select" {
			expr = "sv.value COLLATE NOCASE"
		}
		// 缺值记录固定排在末尾（与方向无关）；e.id 兜底保证分页切片稳定
		return join, "ORDER BY (sv.value IS NULL), " + expr + " " + dir + ", e.id DESC", joinArgs, nil
	}
	return "", entryDefaultOrder, nil, nil
}

// List GET /api/registry-types/{id}/entries
func (h *Entries) List(w http.ResponseWriter, r *http.Request) {
	typeID, err := pathID(r)
	if err != nil {
		Error(w, http.StatusBadRequest, "无效的信息类型 ID")
		return
	}
	page := queryInt(r, "page", 1)
	pageSize := queryInt(r, "page_size", 20)
	if page < 1 {
		page = 1
	}
	if pageSize < 1 || pageSize > 100 {
		pageSize = 20
	}

	// 查看作用域：deny 直接 403（矩阵 deny 或类型级 view 覆盖 deny）
	viewScope := h.viewScope(r, typeID)
	if viewScope == permissions.ValueDeny {
		Error(w, http.StatusForbidden, "没有查看该类型信息数据的权限")
		return
	}

	whereSQL, args, err := h.entryFilterQuery(r, typeID, viewScope)
	if err != nil {
		Error(w, http.StatusBadRequest, err.Error())
		return
	}

	sortJoin, sortOrder, sortArgs, err := h.entrySortClause(r, typeID)
	if err != nil {
		Error(w, http.StatusInternalServerError, "解析排序参数失败")
		return
	}

	var total int
	if err := h.handle.QueryRow(
		`SELECT COUNT(*) FROM entries e `+whereSQL, args...).Scan(&total); err != nil {
		Error(w, http.StatusInternalServerError, "统计信息记录失败")
		return
	}

	// JOIN 占位符先于 WHERE 占位符求值，排序 JOIN 参数须在最前
	listArgs := append(slices.Clone(sortArgs), args...)
	listArgs = append(listArgs, pageSize, (page-1)*pageSize)
	rows, err := h.handle.Query(entrySelect+` `+sortJoin+` `+whereSQL+`
		`+sortOrder+` LIMIT ? OFFSET ?`, listArgs...)
	if err != nil {
		Error(w, http.StatusInternalServerError, "查询信息记录失败")
		return
	}
	defer rows.Close()

	ids := []int64{}
	items := []entryRow{}
	for rows.Next() {
		var e entryRow
		if err := rows.Scan(&e.ID, &e.RegistryTypeID, &e.CreatedBy, &e.State,
			&e.CreatedAt, &e.UpdatedAt,
			&e.CreatedByName, &e.UpdatedByName); err != nil {
			Error(w, http.StatusInternalServerError, "读取信息记录失败")
			return
		}
		ids = append(ids, e.ID)
		items = append(items, e)
	}
	if err := rows.Err(); err != nil {
		Error(w, http.StatusInternalServerError, "读取信息记录失败")
		return
	}

	valueMaps, err := h.loadValues(ids)
	if err != nil {
		Error(w, http.StatusInternalServerError, "读取字段值失败")
		return
	}
	for i := range items {
		items[i].Values = valueMaps[items[i].ID]
	}
	JSON(w, http.StatusOK, map[string]any{
		"total": total, "page": page, "page_size": pageSize, "items": items,
	})
}

// Get GET /api/entries/{id}（查看范围按矩阵/类型覆盖解析的 view 作用域）
func (h *Entries) Get(w http.ResponseWriter, r *http.Request) {
	e, ok := h.entryByID(w, r)
	if !ok {
		return
	}
	// own 作用域下只能查看本人创建的记录（与 List/导出同口径）
	switch h.viewScope(r, e.RegistryTypeID) {
	case permissions.ValueDeny:
		Error(w, http.StatusForbidden, "没有查看该类型信息数据的权限")
		return
	case permissions.ValueOwn:
		if u := currentUser(r); e.CreatedBy != u.ID {
			Error(w, http.StatusForbidden, "只能查看本人创建的信息记录")
			return
		}
	}
	valueMaps, err := h.loadValues([]int64{e.ID})
	if err != nil {
		Error(w, http.StatusInternalServerError, "读取字段值失败")
		return
	}
	e.Values = valueMaps[e.ID]
	JSON(w, http.StatusOK, e)
}

// Create POST /api/registry-types/{id}/entries，body: {"values": {field_id: value}}
func (h *Entries) Create(w http.ResponseWriter, r *http.Request) {
	typeID, err := pathID(r)
	if err != nil {
		Error(w, http.StatusBadRequest, "无效的信息类型 ID")
		return
	}
	var body struct {
		Values map[string]string `json:"values"`
	}
	if err := Decode(r, &body); err != nil {
		Error(w, http.StatusBadRequest, err.Error())
		return
	}
	// 填报权限：矩阵 entries.create 允许且类型级未覆盖 deny 方可创建
	if h.entryScope(r, typeID, "create") == permissions.ValueDeny {
		Error(w, http.StatusForbidden, "没有填报该类型信息数据的权限")
		return
	}
	// 信息类型的启用字段 + 校验
	enabled, err := h.loadEnabledFields(typeID)
	if err != nil {
		Error(w, http.StatusInternalServerError, "读取字段定义失败")
		return
	}
	clean, err := h.validateValues(enabled, body.Values, nil)
	if err != nil {
		Error(w, http.StatusBadRequest, err.Error())
		return
	}

	u := currentUser(r)
	// 工作流：启用类型的新记录落在初始状态（未启用类型 state 保持 ''）
	wf := h.typeWorkflow(typeID)
	state := wf.Initial()
	tx, err := h.handle.Begin()
	if err != nil {
		Error(w, http.StatusInternalServerError, "开启事务失败")
		return
	}
	defer tx.Rollback()
	res, err := tx.Exec(`
		INSERT INTO entries (registry_type_id, created_by, updated_by, state)
		VALUES (?, ?, ?, ?)`, typeID, u.ID, u.ID, state)
	if err != nil {
		Error(w, http.StatusInternalServerError, "创建信息记录失败")
		return
	}
	entryID, _ := res.LastInsertId()
	fieldNames := fieldNamesOf(enabled)
	// 事务已持写锁：复核本次新增引用的附件仍存在（并发孤儿清扫已提交则拒绝
	// 写入，避免留下指向已删附件的悬挂引用）
	if ok, err := uploadsStillExist(tx, newUploadRefs(enabled, clean, nil)); err != nil {
		Error(w, http.StatusInternalServerError, "校验附件失败")
		return
	} else if !ok {
		Error(w, http.StatusConflict, "部分附件已被清理或不存在，请重新上传后再保存")
		return
	}
	for fieldID, value := range clean {
		if _, err := tx.Exec(
			`INSERT INTO entry_values (entry_id, field_id, value) VALUES (?, ?, ?)`,
			entryID, fieldID, value); err != nil {
			if msg, conflict := entryValueErrMsg(err, fieldNames[fieldID]); conflict {
				Error(w, http.StatusConflict, msg)
			} else {
				Error(w, http.StatusInternalServerError, msg)
			}
			return
		}
	}
	// 附件引用表与字段值同事务维护（迁移 0029：附件访问判定与孤儿清扫走索引）
	if err := replaceUploadRefs(tx, entryID, typeID, enabled, clean); err != nil {
		Error(w, http.StatusInternalServerError, "写入附件引用失败")
		return
	}
	// 全局搜索索引：与记录写入同一事务同步（docs/search_design.md §4）
	if err := search.IndexEntry(tx, entryID); err != nil {
		Error(w, http.StatusInternalServerError, "创建信息记录失败")
		return
	}
	if err := tx.Commit(); err != nil {
		Error(w, http.StatusInternalServerError, "提交信息记录失败")
		return
	}
	if h.cfg.Audit.Enabled && h.cfg.Audit.RecordDataChanges {
		detail := fmt.Sprintf("fields=%d", len(clean))
		WriteAudit(h.handle, u.ID, u.Username, "entry:create", "entry",
			strconvFormatInt(entryID), detail, clientIP(r), r.UserAgent())
	}
	JSON(w, http.StatusOK, map[string]any{"id": entryID, "status": "ok"})
}

// Update PUT /api/entries/{id}（全量替换 values）
func (h *Entries) Update(w http.ResponseWriter, r *http.Request) {
	e, ok := h.entryWithScope(w, r, "update")
	if !ok {
		return
	}
	var body struct {
		Values map[string]string `json:"values"`
	}
	if err := Decode(r, &body); err != nil {
		Error(w, http.StatusBadRequest, err.Error())
		return
	}
	enabled, err := h.loadEnabledFields(e.RegistryTypeID)
	if err != nil {
		Error(w, http.StatusInternalServerError, "读取字段定义失败")
		return
	}
	// 读存量值：变更检测（未变更原样放行）+ 停用字段值保留依据
	old := map[int64]string{}
	oldRows, err := h.handle.Query(
		`SELECT field_id, value FROM entry_values WHERE entry_id = ?`, e.ID)
	if err != nil {
		Error(w, http.StatusInternalServerError, "读取存量字段值失败")
		return
	}
	for oldRows.Next() {
		var fid int64
		var v string
		if err := oldRows.Scan(&fid, &v); err != nil {
			oldRows.Close()
			Error(w, http.StatusInternalServerError, "读取存量字段值失败")
			return
		}
		old[fid] = v
	}
	oldRows.Close()
	if err := oldRows.Err(); err != nil {
		Error(w, http.StatusInternalServerError, "读取存量字段值失败")
		return
	}
	clean, err := h.validateValues(enabled, body.Values, old)
	if err != nil {
		Error(w, http.StatusBadRequest, err.Error())
		return
	}
	// 被移除的附件 id（旧值引用、新值不再引用），提交后清理孤儿上传
	removedUploads := map[int64]bool{}
	for _, f := range enabled {
		if def, ok := fields.Get(f.FieldType); ok && def.UploadKind() != "" {
			newIDs := uploadIDsInValue(clean[f.ID])
			for id := range uploadIDsInValue(old[f.ID]) {
				if !newIDs[id] {
					removedUploads[id] = true
				}
			}
		}
	}

	u := currentUser(r)
	tx, err := h.handle.Begin()
	if err != nil {
		Error(w, http.StatusInternalServerError, "开启事务失败")
		return
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`
		UPDATE entries SET updated_by = ?, updated_at = datetime('now') WHERE id = ?`,
		u.ID, e.ID); err != nil {
		Error(w, http.StatusInternalServerError, "更新信息记录失败")
		return
	}
	// 只清启用字段的值；停用字段的存量行原样保留（定义已不在提交范围内）
	if _, err := tx.Exec(`
		DELETE FROM entry_values WHERE entry_id = ? AND field_id IN
			(SELECT id FROM fields WHERE registry_type_id = ? AND enabled = 1)`,
		e.ID, e.RegistryTypeID); err != nil {
		Error(w, http.StatusInternalServerError, "更新字段值失败")
		return
	}
	fieldNames := fieldNamesOf(enabled)
	// 事务已持写锁：复核本次新增引用的附件仍存在（并发孤儿清扫已提交则拒绝
	// 写入，避免留下指向已删附件的悬挂引用）
	if ok, err := uploadsStillExist(tx, newUploadRefs(enabled, clean, old)); err != nil {
		Error(w, http.StatusInternalServerError, "校验附件失败")
		return
	} else if !ok {
		Error(w, http.StatusConflict, "部分附件已被清理或不存在，请重新上传后再保存")
		return
	}
	for fieldID, value := range clean {
		if _, err := tx.Exec(
			`INSERT INTO entry_values (entry_id, field_id, value) VALUES (?, ?, ?)`,
			e.ID, fieldID, value); err != nil {
			if msg, conflict := entryValueErrMsg(err, fieldNames[fieldID]); conflict {
				Error(w, http.StatusConflict, msg)
			} else {
				Error(w, http.StatusInternalServerError, msg)
			}
			return
		}
	}
	// 附件引用表与字段值同事务维护（迁移 0029：附件访问判定与孤儿清扫走索引）
	if err := replaceUploadRefs(tx, e.ID, e.RegistryTypeID, enabled, clean); err != nil {
		Error(w, http.StatusInternalServerError, "写入附件引用失败")
		return
	}
	// 全局搜索索引：与记录写入同一事务同步（docs/search_design.md §4）
	if err := search.IndexEntry(tx, e.ID); err != nil {
		Error(w, http.StatusInternalServerError, "更新信息记录失败")
		return
	}
	if err := tx.Commit(); err != nil {
		Error(w, http.StatusInternalServerError, "提交更新失败")
		return
	}
	purgeUploads(h.handle, h.cfg.Security.Upload.Dir, removedUploads)
	if h.cfg.Audit.Enabled && h.cfg.Audit.RecordDataChanges {
		detail := fmt.Sprintf("fields=%d", len(clean))
		WriteAudit(h.handle, u.ID, u.Username, "entry:update", "entry",
			strconvFormatInt(e.ID), detail, clientIP(r), r.UserAgent())
	}
	JSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// Delete DELETE /api/entries/{id}
func (h *Entries) Delete(w http.ResponseWriter, r *http.Request) {
	e, ok := h.entryWithScope(w, r, "delete")
	if !ok {
		return
	}
	u := currentUser(r)
	// 删除前收集本记录引用的附件 id，删除后清理不再被引用的孤儿上传
	uploadIDs, err := entryUploadIDs(h.handle, []int64{e.ID})
	if err != nil {
		Error(w, http.StatusInternalServerError, "读取信息附件失败")
		return
	}
	// 删除与索引行删除同事务：FTS 虚拟表不参与外键级联（docs/search_design.md §4）
	tx, err := h.handle.Begin()
	if err != nil {
		Error(w, http.StatusInternalServerError, "删除信息记录失败")
		return
	}
	// 附件引用行与记录同事务清理（迁移 0029；生产另有外键级联兜底，
	// 显式删除让行为不依赖 foreign_keys 开关）
	if _, err := tx.Exec(`DELETE FROM entry_upload_refs WHERE entry_id = ?`, e.ID); err != nil {
		tx.Rollback()
		Error(w, http.StatusInternalServerError, "删除信息记录失败")
		return
	}
	if _, err := tx.Exec(`DELETE FROM entries WHERE id = ?`, e.ID); err != nil {
		tx.Rollback()
		Error(w, http.StatusInternalServerError, "删除信息记录失败")
		return
	}
	if err := search.RemoveEntry(tx, e.ID); err != nil {
		tx.Rollback()
		Error(w, http.StatusInternalServerError, "删除信息记录失败")
		return
	}
	if err := tx.Commit(); err != nil {
		Error(w, http.StatusInternalServerError, "删除信息记录失败")
		return
	}
	purgeUploads(h.handle, h.cfg.Security.Upload.Dir, uploadIDs)
	if h.cfg.Audit.Enabled && h.cfg.Audit.RecordDataChanges {
		WriteAudit(h.handle, u.ID, u.Username, "entry:delete", "entry",
			strconvFormatInt(e.ID), "", clientIP(r), r.UserAgent())
	}
	JSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// UserOptions GET /api/users/options —— 人员字段（user 类型）的下拉数据源。
//
// 只返回 id 与 display_name，**不返回 username**：username 是登录标识，
// 在 users.view=deny 的部署里把它交给任意登录用户等于绕过该权限泄漏账号名。
// 人员姓名本身是 user 类型字段的固有需求，无法再收窄。
func (h *Entries) UserOptions(w http.ResponseWriter, r *http.Request) {
	rows, err := h.handle.Query(
		`SELECT id, display_name FROM users
		 WHERE status = 'active' ORDER BY id`)
	if err != nil {
		Error(w, http.StatusInternalServerError, "查询用户失败")
		return
	}
	defer rows.Close()
	type userOption struct {
		ID          int64  `json:"id"`
		DisplayName string `json:"display_name"`
	}
	list := []userOption{}
	for rows.Next() {
		var u userOption
		if err := rows.Scan(&u.ID, &u.DisplayName); err != nil {
			Error(w, http.StatusInternalServerError, "读取用户失败")
			return
		}
		list = append(list, u)
	}
	JSON(w, http.StatusOK, list)
}

// ---------- 内部辅助 ----------

// entryWithMeta 带信息类型的条目（内部用）。
// registry_type_id/created_by 已收编进 entryRow（含 json 标签），
// 此处不再重复声明（避免外层无标签字段遮蔽内嵌字段、JSON 漏字段）。
type entryWithMeta struct {
	entryRow
}

// typeWorkflow 读取信息类型的工作流配置（类型不存在/未配置 → nil 未启用）。
func (h *Entries) typeWorkflow(typeID int64) *workflow.Config {
	var config string
	if err := h.handle.QueryRow(
		`SELECT config FROM registry_types WHERE id = ?`, typeID).Scan(&config); err != nil {
		return nil
	}
	return workflow.Parse(config)
}

// viewScope 当前用户在该类型上的查看作用域（deny/own/all）。
// 类型不存在 → deny；停用与归档类型的历史数据可读，不因生命周期而 deny
// （统一口径，经 internal/policy）。
func (h *Entries) viewScope(r *http.Request, typeID int64) string {
	return h.entryScope(r, typeID, "view")
}

// entryScope 当前用户在该类型上的填报动作生效值（create/export 为
// allow/deny；view/update/delete 为 deny/own/all）。
// 统一走 internal/policy：类型不存在/读取失败一律 fail-closed 为 deny；
// 生命周期叠加在作用域之上（停用禁 create，归档禁 create/update/delete）。
func (h *Entries) entryScope(r *http.Request, typeID int64, action string) string {
	u := currentUser(r)
	scope, err := h.pol().EntryScopeForType(u.Role, typeID, action)
	if err != nil {
		return permissions.ValueDeny
	}
	return scope
}

// entryByID 取条目（不做归属校验，查看用）。
func (h *Entries) entryByID(w http.ResponseWriter, r *http.Request) (*entryWithMeta, bool) {
	id, err := pathID(r)
	if err != nil {
		Error(w, http.StatusBadRequest, "无效的信息记录 ID")
		return nil, false
	}
	var e entryWithMeta
	err = h.handle.QueryRow(`
		SELECT e.id, e.registry_type_id, e.created_by, e.state, e.created_at, e.updated_at,
		       cu.display_name, uu.display_name
		FROM entries e
		JOIN users cu ON cu.id = e.created_by
		JOIN users uu ON uu.id = e.updated_by
		WHERE e.id = ?`, id).
		Scan(&e.ID, &e.RegistryTypeID, &e.CreatedBy, &e.State,
			&e.CreatedAt, &e.UpdatedAt,
			&e.CreatedByName, &e.UpdatedByName)
	if err == sql.ErrNoRows {
		Error(w, http.StatusNotFound, "信息记录不存在")
		return nil, false
	} else if err != nil {
		Error(w, http.StatusInternalServerError, "读取信息记录失败")
		return nil, false
	}
	return &e, true
}

// entryWithScope 取条目并按动作作用域校验：deny 403；own 仅本人创建；
// all 放行。矩阵取值：类型级覆盖 > 模块级 entries.update/delete。
// 另：update/delete 命中 locked 状态（locked 状态锁定 values 编辑与删除；
// 流转不受限）且非 systemadmin 时 403。
func (h *Entries) entryWithScope(w http.ResponseWriter, r *http.Request, action string) (*entryWithMeta, bool) {
	e, ok := h.entryByID(w, r)
	if !ok {
		return nil, false
	}
	switch h.entryScope(r, e.RegistryTypeID, action) {
	case permissions.ValueDeny:
		Error(w, http.StatusForbidden, "没有执行此操作的权限")
		return nil, false
	case permissions.ValueOwn:
		u := currentUser(r)
		if e.CreatedBy != u.ID {
			Error(w, http.StatusForbidden, "只能操作本人创建的信息记录")
			return nil, false
		}
	}
	if action == "update" || action == "delete" {
		u := currentUser(r)
		if !u.IsSystemAdmin() {
			if st := h.typeWorkflow(e.RegistryTypeID).State(e.State); st != nil && st.Locked {
				Error(w, http.StatusForbidden,
					fmt.Sprintf("记录处于锁定状态「%s」，无法执行此操作", st.Label))
				return nil, false
			}
		}
	}
	return e, true
}

// Transition POST /api/entries/{id}/transition，body: {"to": "状态 key"}。
// 五步链：view 非 deny → 类型未归档（policy.IsArchived，流转属写操作）
// → 矩阵 workflow.transition 非 deny（systemadmin 直通）
// → (from,to) 流转存在且角色在列 → 更新 state/updated_by/updated_at。
// 归属不做要求（流转授权是类型级能力，docs/workflow_design.md §3）。
func (h *Entries) Transition(w http.ResponseWriter, r *http.Request) {
	e, ok := h.entryByID(w, r)
	if !ok {
		return
	}
	var body struct {
		To string `json:"to"`
	}
	if err := Decode(r, &body); err != nil {
		Error(w, http.StatusBadRequest, err.Error())
		return
	}
	body.To = strings.TrimSpace(body.To)

	// 1) 可见性：看不到的记录谈不上流转
	switch h.viewScope(r, e.RegistryTypeID) {
	case permissions.ValueDeny:
		Error(w, http.StatusForbidden, "没有查看该类型信息数据的权限")
		return
	case permissions.ValueOwn:
		if u := currentUser(r); e.CreatedBy != u.ID {
			Error(w, http.StatusForbidden, "只能查看本人创建的信息记录")
			return
		}
	}
	// 1b) 归档类型的历史数据只读：流转会改写记录状态，属写操作。
	// 必须用 policy.IsArchived 显式判定生命周期——不能拿 update 作用域当代理，
	// 否则 update=deny 的角色（审核员：能流转、不能编辑）会被误判成归档。
	// systemadmin 为代码地板不受生命周期限制，与 EntryScopeForType 及
	// Registry.Workflow 的 allowed 计算保持一致（否则前端会显示必然 403 的按钮）。
	archived, err := h.pol().IsArchived(e.RegistryTypeID)
	if err != nil {
		Error(w, http.StatusInternalServerError, "校验类型状态失败")
		return
	}
	if archived && !currentUser(r).IsSystemAdmin() {
		Error(w, http.StatusForbidden, "该信息类型已归档，历史数据只读，无法流转状态")
		return
	}

	wf := h.typeWorkflow(e.RegistryTypeID)
	if wf == nil {
		Error(w, http.StatusBadRequest, "该信息类型未启用工作流")
		return
	}
	u := currentUser(r)
	// 2) 模块级总闸（systemadmin 地板直通）
	if !u.IsSystemAdmin() &&
		h.pm.Access(u.Role, permissions.ModuleWorkflow, "transition") == permissions.ValueDeny {
		Error(w, http.StatusForbidden, "没有流转信息记录的权限")
		return
	}
	// 3) 类型级流转白名单（roles + from/to 合法性一并校验；
	// systemadmin 地板只受 from/to 合法性约束，不受 roles 列表限制）
	if wf.State(body.To) == nil {
		Error(w, http.StatusBadRequest, "无效的目标状态")
		return
	}
	if cur := wf.State(e.State); cur == nil {
		Error(w, http.StatusBadRequest, "记录没有有效的工作流状态，无法流转")
		return
	} else if cur.Terminal {
		Error(w, http.StatusBadRequest, fmt.Sprintf("记录处于终态「%s」，不能再流转", cur.Label))
		return
	}
	if !u.IsSystemAdmin() && !wf.CanTransition(e.State, body.To, u.Role) {
		Error(w, http.StatusForbidden,
			fmt.Sprintf("不允许从「%s」流转到「%s」", wf.Label(e.State), wf.Label(body.To)))
		return
	}
	// 4) 落库：state 连同 updated_by/updated_at 一起更新（流转是一次修改）
	res, err := h.handle.Exec(`
		UPDATE entries SET state = ?, updated_by = ?, updated_at = datetime('now')
		WHERE id = ?`, body.To, u.ID, e.ID)
	if err != nil {
		Error(w, http.StatusInternalServerError, "流转信息记录失败")
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		Error(w, http.StatusNotFound, "信息记录不存在")
		return
	}
	if h.cfg.Audit.Enabled && h.cfg.Audit.RecordDataChanges {
		WriteAudit(h.handle, u.ID, u.Username, "entry:transition", "entry",
			strconvFormatInt(e.ID), fmt.Sprintf("from=%s,to=%s", e.State, body.To),
			clientIP(r), r.UserAgent())
	}
	JSON(w, http.StatusOK, map[string]string{"status": "ok", "state": body.To})
}

// loadEnabledFields 加载信息类型启用的字段（按排序）。
func (h *Entries) loadEnabledFields(typeID int64) ([]Field, error) {
	rows, err := h.handle.Query(`
		SELECT id, registry_type_id, key, name, field_type, required, unique_flag,
		       option_set_id, config, sort_order, enabled, created_at, updated_at, tips, default_value, visibility
		FROM fields WHERE registry_type_id = ? AND enabled = 1
		ORDER BY sort_order, id`, typeID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []Field{}
	for rows.Next() {
		f, err := scanField(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, f)
	}
	return list, rows.Err()
}

// valueUnchanged 判断提交值与存量值是否语义相同（多选按 token 集合比较，忽略顺序）。
func valueUnchanged(fieldType, oldV, newV string) bool {
	if fieldType != "multiselect" {
		return oldV == newV
	}
	toks := func(s string) map[string]bool {
		m := map[string]bool{}
		for _, t := range strings.Split(s, ",") {
			if t = strings.TrimSpace(t); t != "" {
				m[t] = true
			}
		}
		return m
	}
	a, b := toks(oldV), toks(newV)
	if len(a) != len(b) {
		return false
	}
	for t := range a {
		if !b[t] {
			return false
		}
	}
	return true
}

// validateValues 校验提交的字段值：
// 未知 field_id 拒绝；required 仅对「当前可见」字段强制（显示条件未命中的
// 条件字段视为隐藏，空值跳过不写行，语义见迁移 0021）；非必填空值跳过；
// 与存量值相同的字段原样放行（grandfathered：定义层演进不追溯历史事实）；
// fieldNamesOf 字段 id → 名称映射，供唯一冲突报错定位到具体字段。
func fieldNamesOf(enabled []Field) map[int64]string {
	m := make(map[int64]string, len(enabled))
	for _, f := range enabled {
		m[f.ID] = f.Name
	}
	return m
}

// entryValueErrMsg 值写入报错翻译：唯一约束冲突返回 (带字段名提示, true)；
// 其余错误返回 (原始文案, false)。自更新无误报：entry Update 同事务先删后插。
func entryValueErrMsg(err error, fieldName string) (string, bool) {
	if isUniqueViolation(err) {
		return fmt.Sprintf("字段 %s: 该值已存在（唯一约束），请修改后重试", fieldName), true
	}
	return "写入字段值失败", false
}

// visibleNow 计算本次提交下各字段是否可见：无条件恒显示；条件字段按源字段
// 的提交值判断（源值为空 → 条件不满足 → 隐藏）。隐藏字段不强制 required。
func visibleNow(enabled []Field, values map[string]string) map[int64]bool {
	out := make(map[int64]bool, len(enabled))
	for _, f := range enabled {
		if f.Visibility == nil {
			out[f.ID] = true
			continue
		}
		out[f.ID] = f.Visibility.Matches(values[strconv.FormatInt(f.Visibility.SourceFieldID, 10)])
	}
	return out
}

// 变更的值逐字段 ValidateValueFull；richtext 净化。返回 fieldID → 入库值。
func (h *Entries) validateValues(enabled []Field, values map[string]string, old map[int64]string) (map[int64]string, error) {
	byID := make(map[int64]Field, len(enabled))
	for _, f := range enabled {
		byID[f.ID] = f
	}
	visible := visibleNow(enabled, values)
	clean := make(map[int64]string, len(values))
	for key, value := range values {
		fieldID, err := strconv.ParseInt(key, 10, 64)
		if err != nil {
			return nil, fmt.Errorf("无效的字段 ID: %s", key)
		}
		f, ok := byID[fieldID]
		if !ok {
			return nil, fmt.Errorf("字段 %s 不存在或未启用", key)
		}
		value = strings.TrimSpace(value)
		if value == "" {
			if f.Required && visible[fieldID] {
				return nil, fmt.Errorf("字段 %s 为必填项", f.Name)
			}
			continue // 非必填/隐藏字段的空值不写行
		}
		// 与存量相同的值原样放行（含引用已停用选项的历史值）；
		// 仅变更的值要求符合当前 schema
		if o, ok := old[fieldID]; ok && valueUnchanged(f.FieldType, o, value) {
			if f.FieldType == "richtext" {
				value = richtextPolicy.Sanitize(value)
			}
			clean[fieldID] = value
			continue
		}
		var optionSetID *int64
		if f.OptionSetID != nil {
			optionSetID = f.OptionSetID
		}
		if err := fields.ValidateValueFull(h.handle, fields.FieldRef{
			FieldType:   f.FieldType,
			Config:      string(f.Config),
			OptionSetID: optionSetID,
		}, value); err != nil {
			return nil, fmt.Errorf("字段 %s: %v", f.Name, err)
		}
		if f.FieldType == "richtext" {
			value = richtextPolicy.Sanitize(value)
		}
		clean[fieldID] = value
	}
	// 漏提交的必填字段（隐藏的条件字段不强制）
	for _, f := range enabled {
		if f.Required && visible[f.ID] {
			if _, ok := clean[f.ID]; !ok {
				return nil, fmt.Errorf("字段 %s 为必填项", f.Name)
			}
		}
	}
	return clean, nil
}

// addFieldFilters 解析 f_{field_id} 查询参数并追加 EXISTS 筛选。
// 仅接受本类型启用且 config.filterable=1 的字段（与前端筛选栏渲染同口径，
// 关闭筛选的字段拒绝而非忽略，防止失效深链静默扩大结果集）；
// 多选值按逗号 token 匹配。
func (h *Entries) addFieldFilters(r *http.Request, typeID int64, where *[]string, args *[]any) (bool, error) {
	enabled, err := h.loadEnabledFields(typeID)
	if err != nil {
		return false, err
	}
	byID := make(map[int64]Field, len(enabled))
	for _, f := range enabled {
		byID[f.ID] = f
	}
	found := false
	for key, value := range r.URL.Query() {
		if !strings.HasPrefix(key, "f_") || len(value) == 0 || value[0] == "" {
			continue
		}
		fieldID, err := strconv.ParseInt(strings.TrimPrefix(key, "f_"), 10, 64)
		if err != nil {
			return false, fmt.Errorf("无效的筛选字段: %s", key)
		}
		f, ok := byID[fieldID]
		if !ok {
			return false, fmt.Errorf("无效的筛选字段: %s", key)
		}
		if !fieldFilterable(&f) {
			return false, fmt.Errorf("字段「%s」未开放列表筛选", f.Name)
		}
		// 多值按 token 匹配：LIKE 通配符转义，防筛选值中的 %/_ 改变匹配语义
		*where = append(*where, `EXISTS (SELECT 1 FROM entry_values v
			WHERE v.entry_id = e.id AND v.field_id = ?
			  AND (v.value = ? OR (',' || v.value || ',') LIKE ('%,' || ? || ',%') ESCAPE '\'))`)
		*args = append(*args, fieldID, value[0], likeEscape(value[0]))
		found = true
	}
	return found, nil
}

// fieldFilterable 字段是否可进列表筛选：config.filterable=1（迁移 0027 与
// NormalizeConfig 保证启用字段的 config 含该键；缺键/类型未注册按关闭处理）。
func fieldFilterable(f *Field) bool {
	def, ok := fields.Get(f.FieldType)
	if !ok {
		return false
	}
	cfg, err := fields.ParseConfig(def, string(f.Config))
	if err != nil {
		return false
	}
	if v, _ := cfg["filterable"].(float64); v == 1 {
		return true
	}
	return false
}

// loadValues 批量取字段值，聚合为 entryID → {"字段ID": 值} 的 JSON。
func (h *Entries) loadValues(ids []int64) (map[int64]json.RawMessage, error) {
	out := make(map[int64]json.RawMessage, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	placeholders := strings.Repeat("?,", len(ids))
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	rows, err := h.handle.Query(
		`SELECT entry_id, field_id, value FROM entry_values
		 WHERE entry_id IN (`+placeholders[:len(placeholders)-1]+`)`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	raw := make(map[int64]map[string]string, len(ids))
	for _, id := range ids {
		raw[id] = map[string]string{}
	}
	for rows.Next() {
		var entryID, fieldID int64
		var value string
		if err := rows.Scan(&entryID, &fieldID, &value); err != nil {
			return nil, err
		}
		raw[entryID][strconvFormatInt(fieldID)] = value
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for id, m := range raw {
		b, err := json.Marshal(m)
		if err != nil {
			return nil, err
		}
		out[id] = b
	}
	return out, nil
}

func likeEscape(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `%`, `\%`)
	return strings.ReplaceAll(s, `_`, `\_`)
}

func queryInt(r *http.Request, key string, def int) int {
	v := r.URL.Query().Get(key)
	if v == "" {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return def
	}
	return n
}
