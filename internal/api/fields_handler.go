package api

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/c1ngular/aiformly/internal/config"
	"github.com/c1ngular/aiformly/internal/fields"
	"github.com/c1ngular/aiformly/internal/permissions"
	"github.com/c1ngular/aiformly/internal/policy"
	"github.com/c1ngular/aiformly/internal/search"
)

// 字段标识：字母开头，仅字母/数字/_，最长 64
var fieldKeyRE = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_]{0,63}$`)

// Fields 字段管理接口。
type Fields struct {
	cfg    *config.Config
	handle *sql.DB
	pm     *permissions.Manager
}

func NewFields(cfg *config.Config, handle *sql.DB, pm *permissions.Manager) *Fields {
	return &Fields{cfg: cfg, handle: handle, pm: pm}
}

// pol 按当前 pm 构造判定器（不缓存，避免 pm 替换/重载后持有旧引用）。
func (h *Fields) pol() *policy.Policy { return policy.New(h.handle, h.pm) }

type Field struct {
	ID             int64              `json:"id"`
	RegistryTypeID int64              `json:"registry_type_id"`
	Key            string             `json:"key"`
	Name           string             `json:"name"`
	Tips           string             `json:"tips"`
	DefaultValue   string             `json:"default_value"`
	FieldType      string             `json:"field_type"`
	Required       bool               `json:"required"`
	Unique         bool               `json:"unique"`
	OptionSetID    *int64             `json:"option_set_id"`
	Config         json.RawMessage    `json:"config"`
	Visibility     *fields.Visibility `json:"visibility"` // 显示条件；nil = 恒显示
	SortOrder      int                `json:"sort_order"`
	Enabled        bool               `json:"enabled"`
	CreatedAt      string             `json:"created_at"`
	UpdatedAt      string             `json:"updated_at"`
}

// ListByType GET /api/registry-types/{id}/fields
//
// 权限：字段定义（名称/提示/config）属类型配置，view=deny 的类型不得泄漏——
// 与搜索、填报、导出统一走 internal/policy.CanViewType（停用与归档类型的
// 历史数据可读，故不因生命周期而 deny）。
func (h *Fields) ListByType(w http.ResponseWriter, r *http.Request) {
	typeID, err := pathID(r)
	if err != nil {
		Error(w, http.StatusBadRequest, "无效的信息类型 ID")
		return
	}
	if !h.typeExists(w, typeID) {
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
	rows, err := h.handle.Query(`
		SELECT id, registry_type_id, key, name, field_type, required, unique_flag,
		       option_set_id, config, sort_order, enabled, created_at, updated_at, tips, default_value, visibility
		FROM fields WHERE registry_type_id = ?
		ORDER BY sort_order, id`, typeID)
	if err != nil {
		Error(w, http.StatusInternalServerError, "查询字段失败")
		return
	}
	defer rows.Close()

	list := []Field{}
	for rows.Next() {
		f, err := scanField(rows)
		if err != nil {
			Error(w, http.StatusInternalServerError, "读取字段失败")
			return
		}
		list = append(list, f)
	}
	JSON(w, http.StatusOK, list)
}

// Create POST /api/registry-types/{id}/fields
func (h *Fields) Create(w http.ResponseWriter, r *http.Request) {
	typeID, err := pathID(r)
	if err != nil {
		Error(w, http.StatusBadRequest, "无效的信息类型 ID")
		return
	}
	if !h.typeExists(w, typeID) {
		return
	}
	var body struct {
		Key          string             `json:"key"`
		Name         string             `json:"name"`
		Tips         string             `json:"tips"`
		DefaultValue string             `json:"default_value"`
		FieldType    string             `json:"field_type"`
		Required     bool               `json:"required"`
		Unique       bool               `json:"unique"`
		OptionSetID  *int64             `json:"option_set_id"`
		Config       json.RawMessage    `json:"config"`
		Visibility   *fields.Visibility `json:"visibility"`
		Enabled      *bool              `json:"enabled"`
	}
	if err := Decode(r, &body); err != nil {
		Error(w, http.StatusBadRequest, err.Error())
		return
	}
	if strings.TrimSpace(body.Name) == "" {
		Error(w, http.StatusBadRequest, "字段名称不能为空")
		return
	}
	body.Tips = strings.TrimSpace(body.Tips)
	if utf8.RuneCountInString(body.Tips) > 200 {
		Error(w, http.StatusBadRequest, "字段说明不能超过 200 个字符")
		return
	}
	if !fieldKeyRE.MatchString(body.Key) {
		Error(w, http.StatusBadRequest, "字段标识只能以字母开头，包含字母、数字、_，最长 64 位")
		return
	}
	def, ok := fields.Get(body.FieldType)
	if !ok {
		Error(w, http.StatusBadRequest, "不支持的字段类型: "+body.FieldType)
		return
	}
	configJSON, err := def.NormalizeConfig(body.Config)
	if err != nil {
		Error(w, http.StatusBadRequest, err.Error())
		return
	}
	visibilityJSON, ok := h.normalizeVisibility(w, typeID, 0, body.Visibility)
	if !ok {
		return
	}
	if !h.checkUploadSizeCap(w, def, configJSON) {
		return
	}
	// 唯一开关白名单（服务端强制；前端仅按 supports_unique 隐藏开关）
	if body.Unique && !fields.UniqueSupportedJSON(def, configJSON) {
		Error(w, http.StatusBadRequest, "该字段类型不支持唯一约束")
		return
	}

	// 单选/多选必须挂选项集；其他类型清空选项集引用
	optionSetID := body.OptionSetID
	if def.NeedsOptionSet {
		if optionSetID == nil {
			Error(w, http.StatusBadRequest, "单选/多选字段必须关联选项集")
			return
		}
		if !h.optionSetExists(w, *optionSetID) {
			return
		}
	} else {
		optionSetID = nil
	}

	// 默认值校验：仅单值类型支持（上传/多选/区间除外）；有选项集/用户引用时查库验证
	body.DefaultValue = strings.TrimSpace(body.DefaultValue)
	if body.DefaultValue != "" {
		if !defaultAllowed(def) {
			Error(w, http.StatusBadRequest, "该字段类型不支持默认值（上传/多选/区间类型不可设默认值）")
			return
		}
		if err := fields.ValidateValueFull(h.handle, fields.FieldRef{
			FieldType: def.Code, Config: configJSON, OptionSetID: optionSetID,
		}, body.DefaultValue); err != nil {
			Error(w, http.StatusBadRequest, "默认值不合法: "+err.Error())
			return
		}
	}

	enabled := true
	if body.Enabled != nil {
		enabled = *body.Enabled
	}

	var sortOrder int
	if err := h.handle.QueryRow(
		`SELECT COALESCE(MAX(sort_order) + 1, 0) FROM fields WHERE registry_type_id = ?`,
		typeID).Scan(&sortOrder); err != nil {
		Error(w, http.StatusInternalServerError, "计算排序号失败")
		return
	}

	// 新字段无存量值，无重复风险；INSERT 与唯一索引同事务保证一致
	tx, err := h.handle.Begin()
	if err != nil {
		Error(w, http.StatusInternalServerError, "开启事务失败")
		return
	}
	defer tx.Rollback()
	res, err := tx.Exec(`
		INSERT INTO fields (registry_type_id, key, name, tips, default_value, field_type, required, unique_flag,
		                    option_set_id, config, visibility, sort_order, enabled)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		typeID, body.Key, body.Name, body.Tips, body.DefaultValue, body.FieldType, boolToInt(body.Required), boolToInt(body.Unique),
		optionSetID, configJSON, visibilityJSON, sortOrder, boolToInt(enabled))
	if isUniqueViolation(err) {
		Error(w, http.StatusConflict, "该信息类型下字段 key 已存在")
		return
	}
	if err != nil {
		Error(w, http.StatusInternalServerError, "创建字段失败")
		return
	}
	id, _ := res.LastInsertId()
	if body.Unique {
		if _, err := tx.Exec(fields.CreateUniqueIndexSQL(id, body.FieldType)); err != nil {
			Error(w, http.StatusInternalServerError, "创建唯一索引失败")
			return
		}
	}
	if err := tx.Commit(); err != nil {
		Error(w, http.StatusInternalServerError, "提交字段创建失败")
		return
	}
	row := h.handle.QueryRow(`
		SELECT id, registry_type_id, key, name, field_type, required, unique_flag,
		       option_set_id, config, sort_order, enabled, created_at, updated_at, tips, default_value, visibility
		FROM fields WHERE id = ?`, id)
	field, err := scanField(row)
	if err != nil {
		Error(w, http.StatusInternalServerError, "回读字段失败")
		return
	}

	if h.cfg.Audit.Enabled && h.cfg.Audit.RecordDataChanges {
		u := currentUser(r)
		WriteAudit(h.handle, u.ID, u.Username, "field:create", "field",
			strconv.FormatInt(id, 10), body.Key, clientIP(r), r.UserAgent())
	}
	JSON(w, http.StatusOK, field)
}

// Update PUT /api/fields/{id}
func (h *Fields) Update(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		Error(w, http.StatusBadRequest, "无效的字段 ID")
		return
	}
	var body struct {
		Key          string             `json:"key"`
		Name         string             `json:"name"`
		Tips         string             `json:"tips"`
		DefaultValue string             `json:"default_value"`
		FieldType    string             `json:"field_type"`
		Required     bool               `json:"required"`
		Unique       bool               `json:"unique"`
		OptionSetID  *int64             `json:"option_set_id"`
		Config       json.RawMessage    `json:"config"`
		Visibility   *fields.Visibility `json:"visibility"`
		SortOrder    int                `json:"sort_order"`
		Enabled      *bool              `json:"enabled"`
	}
	if err := Decode(r, &body); err != nil {
		Error(w, http.StatusBadRequest, err.Error())
		return
	}
	if strings.TrimSpace(body.Name) == "" {
		Error(w, http.StatusBadRequest, "字段名称不能为空")
		return
	}
	body.Tips = strings.TrimSpace(body.Tips)
	if utf8.RuneCountInString(body.Tips) > 200 {
		Error(w, http.StatusBadRequest, "字段说明不能超过 200 个字符")
		return
	}
	if !fieldKeyRE.MatchString(body.Key) {
		Error(w, http.StatusBadRequest, "字段标识只能以字母开头，包含字母、数字、_，最长 64 位")
		return
	}
	def, ok := fields.Get(body.FieldType)
	if !ok {
		Error(w, http.StatusBadRequest, "不支持的字段类型: "+body.FieldType)
		return
	}
	configJSON, err := def.NormalizeConfig(body.Config)
	if err != nil {
		Error(w, http.StatusBadRequest, err.Error())
		return
	}
	if !h.checkUploadSizeCap(w, def, configJSON) {
		return
	}
	// 唯一开关白名单（服务端强制；前端仅按 supports_unique 隐藏开关）
	if body.Unique && !fields.UniqueSupportedJSON(def, configJSON) {
		Error(w, http.StatusBadRequest, "该字段类型不支持唯一约束")
		return
	}

	// 先读存量：不存在即 404；改类型/换绑选项集/唯一开关需检查存量
	var oldType string
	var oldOptionSetID sql.NullInt64
	var oldUniqueFlag int
	var oldEnabled int
	var oldTypeID int64
	if err := h.handle.QueryRow(
		`SELECT field_type, option_set_id, unique_flag, enabled, registry_type_id FROM fields WHERE id = ?`, id).
		Scan(&oldType, &oldOptionSetID, &oldUniqueFlag, &oldEnabled, &oldTypeID); err == sql.ErrNoRows {
		Error(w, http.StatusNotFound, "字段不存在")
		return
	} else if err != nil {
		Error(w, http.StatusInternalServerError, "读取字段失败")
		return
	}
	visibilityJSON, ok := h.normalizeVisibility(w, oldTypeID, id, body.Visibility)
	if !ok {
		return
	}
	if oldType != body.FieldType {
		var valueCount int
		if err := h.handle.QueryRow(
			`SELECT COUNT(*) FROM entry_values WHERE field_id = ?`, id).Scan(&valueCount); err != nil {
			Error(w, http.StatusInternalServerError, "检查字段存量值失败")
			return
		}
		if valueCount > 0 {
			Error(w, http.StatusConflict, "该字段已有信息数据，不能变更类型；请先清空该字段的存量值")
			return
		}
	}

	// 单选/多选必须挂选项集；其他类型清空选项集引用
	optionSetID := body.OptionSetID
	if def.NeedsOptionSet {
		if optionSetID == nil {
			Error(w, http.StatusBadRequest, "单选/多选字段必须关联选项集")
			return
		}
		if !h.optionSetExists(w, *optionSetID) {
			return
		}
	} else {
		optionSetID = nil
	}

	// 默认值校验：仅单值类型支持（上传/多选/区间除外）；有选项集/用户引用时查库验证
	body.DefaultValue = strings.TrimSpace(body.DefaultValue)
	if body.DefaultValue != "" {
		if !defaultAllowed(def) {
			Error(w, http.StatusBadRequest, "该字段类型不支持默认值（上传/多选/区间类型不可设默认值）")
			return
		}
		if err := fields.ValidateValueFull(h.handle, fields.FieldRef{
			FieldType: def.Code, Config: configJSON, OptionSetID: optionSetID,
		}, body.DefaultValue); err != nil {
			Error(w, http.StatusBadRequest, "默认值不合法: "+err.Error())
			return
		}
	}

	// 换绑选项集需检查存量值（旧集合的值按新集合渲染会成孤儿数据）
	if oldType == body.FieldType && optionSetID != nil &&
		(!oldOptionSetID.Valid || oldOptionSetID.Int64 != *optionSetID) {
		var valueCount int
		if err := h.handle.QueryRow(
			`SELECT COUNT(*) FROM entry_values WHERE field_id = ?`, id).Scan(&valueCount); err != nil {
			Error(w, http.StatusInternalServerError, "检查字段存量值失败")
			return
		}
		if valueCount > 0 {
			Error(w, http.StatusConflict, "该字段已有信息数据，不能换绑选项集；请先清空该字段的存量值")
			return
		}
	}

	// 开启唯一前查重：存量已有重复值则拒绝并给出样例（不自动清洗客户数据）
	if body.Unique && oldUniqueFlag == 0 {
		dups, err := fields.DuplicateValues(h.handle, id, 5)
		if err != nil {
			Error(w, http.StatusInternalServerError, "检查重复值失败")
			return
		}
		if len(dups) > 0 {
			Error(w, http.StatusConflict,
				"该字段存在重复值，无法开启唯一约束；请先清理重复值，如："+strings.Join(dups, "、"))
			return
		}
	}

	// enabled 未提供（nil）= 保持存量值（部分更新语义；前端始终显式携带，行为兼容）
	enabled := oldEnabled == 1
	if body.Enabled != nil {
		enabled = *body.Enabled
	}

	// 显示条件引用保护：本字段被同类型其他字段的显示条件引用为源字段时，
	// 变更类型/停用/换绑选项集/新增自身条件都会破坏引用（禁链式），一律拒绝；
	// 不静默改写其他字段的定义。
	deps, err := visibilityDependents(h.handle, oldTypeID, id)
	if err != nil {
		Error(w, http.StatusInternalServerError, "检查显示条件引用失败")
		return
	}
	if len(deps) > 0 {
		names := make([]string, 0, len(deps))
		for _, d := range deps {
			names = append(names, d.Name)
		}
		quoted := "「" + strings.Join(names, "」「") + "」"
		switch {
		case oldType != body.FieldType:
			Error(w, http.StatusConflict, "字段 "+quoted+" 的显示条件引用了本字段，不能变更类型；请先调整其显示条件")
			return
		case oldEnabled == 1 && !enabled:
			Error(w, http.StatusConflict, "字段 "+quoted+" 的显示条件引用了本字段，不能停用；请先调整其显示条件")
			return
		case def.NeedsOptionSet && (!oldOptionSetID.Valid || oldOptionSetID.Int64 != *optionSetID):
			Error(w, http.StatusConflict, "字段 "+quoted+" 的显示条件引用了本字段，不能换绑选项集；请先调整其显示条件")
			return
		case visibilityJSON != "":
			Error(w, http.StatusConflict, "字段 "+quoted+" 的显示条件引用了本字段，不能再配置显示条件（不支持链式引用）")
			return
		}
	}

	// UPDATE 与唯一索引建/删同事务（SQLite DDL 事务性），保证开关与索引一致；
	// 类型变更时索引 collation 可能变化（如 text→email），重建
	tx, err := h.handle.Begin()
	if err != nil {
		Error(w, http.StatusInternalServerError, "开启事务失败")
		return
	}
	defer tx.Rollback()
	res, err := tx.Exec(`
		UPDATE fields SET key = ?, name = ?, tips = ?, default_value = ?, field_type = ?, required = ?, unique_flag = ?,
		                  option_set_id = ?, config = ?, visibility = ?, sort_order = ?, enabled = ?,
		                  updated_at = datetime('now')
		WHERE id = ?`,
		body.Key, body.Name, body.Tips, body.DefaultValue, body.FieldType, boolToInt(body.Required), boolToInt(body.Unique),
		optionSetID, configJSON, visibilityJSON, body.SortOrder, boolToInt(enabled), id)
	if isUniqueViolation(err) {
		Error(w, http.StatusConflict, "该信息类型下字段 key 已存在")
		return
	}
	if err != nil {
		Error(w, http.StatusInternalServerError, "更新字段失败")
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		Error(w, http.StatusNotFound, "字段不存在")
		return
	}
	if oldUniqueFlag == 1 && (!body.Unique || oldType != body.FieldType) {
		if _, err := tx.Exec(fields.DropUniqueIndexSQL(id)); err != nil {
			Error(w, http.StatusInternalServerError, "删除唯一索引失败")
			return
		}
	}
	if body.Unique && (oldUniqueFlag == 0 || oldType != body.FieldType) {
		if _, err := tx.Exec(fields.CreateUniqueIndexSQL(id, body.FieldType)); err != nil {
			Error(w, http.StatusInternalServerError, "创建唯一索引失败")
			return
		}
	}
	if err := tx.Commit(); err != nil {
		Error(w, http.StatusInternalServerError, "提交字段更新失败")
		return
	}
	// 全局搜索索引随字段定义刷新（searchable 开关/类型/选项集变更影响渲染）。
	// 定义变更已提交成功，索引刷新 fail-open（漂移由维护页全量重建兜底）
	if _, err := search.RebuildType(h.handle, oldTypeID); err != nil {
		log.Printf("刷新搜索索引失败（type=%d）: %v", oldTypeID, err)
	}

	if h.cfg.Audit.Enabled && h.cfg.Audit.RecordDataChanges {
		u := currentUser(r)
		WriteAudit(h.handle, u.ID, u.Username, "field:update", "field",
			strconv.FormatInt(id, 10), body.Key, clientIP(r), r.UserAgent())
	}
	JSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// Delete DELETE /api/fields/{id}
func (h *Fields) Delete(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		Error(w, http.StatusBadRequest, "无效的字段 ID")
		return
	}
	// 有存量填报值的字段不可删除（外键级联会静默清掉历史数据）；建议改用停用
	var valueCount int
	var typeID int64
	if err := h.handle.QueryRow(
		`SELECT (SELECT COUNT(*) FROM entry_values WHERE field_id = fields.id), registry_type_id
		 FROM fields WHERE id = ?`, id).Scan(&valueCount, &typeID); err == sql.ErrNoRows {
		Error(w, http.StatusNotFound, "字段不存在")
		return
	} else if err != nil {
		Error(w, http.StatusInternalServerError, "检查字段存量值失败")
		return
	}
	if valueCount > 0 {
		Error(w, http.StatusConflict, "该字段已有信息数据，不能删除；建议改用停用")
		return
	}
	// 显示条件级联：删除源字段前先收集引用它的条件字段，事务内清空其条件
	// （字段本身保留，仅失去显示条件）。无链式引用，一层清理即完备。
	deps, err := visibilityDependents(h.handle, typeID, id)
	if err != nil {
		Error(w, http.StatusInternalServerError, "检查显示条件引用失败")
		return
	}
	// DELETE 与唯一索引清理、条件级联同事务，不留孤儿索引/孤儿引用
	tx, err := h.handle.Begin()
	if err != nil {
		Error(w, http.StatusInternalServerError, "开启事务失败")
		return
	}
	defer tx.Rollback()
	for _, d := range deps {
		if _, err := tx.Exec(
			`UPDATE fields SET visibility = '', updated_at = datetime('now') WHERE id = ?`, d.ID); err != nil {
			Error(w, http.StatusInternalServerError, "清理显示条件引用失败")
			return
		}
	}
	// 附件引用行随字段删除同事务清理（迁移 0029；生产另有外键级联兜底，
	// 显式删除让行为不依赖 foreign_keys 开关）
	if _, err := tx.Exec(`DELETE FROM entry_upload_refs WHERE field_id = ?`, id); err != nil {
		Error(w, http.StatusInternalServerError, "删除字段失败")
		return
	}
	res, err := tx.Exec(`DELETE FROM fields WHERE id = ?`, id)
	if err != nil {
		Error(w, http.StatusInternalServerError, "删除字段失败")
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		Error(w, http.StatusNotFound, "字段不存在")
		return
	}
	if _, err := tx.Exec(fields.DropUniqueIndexSQL(id)); err != nil {
		Error(w, http.StatusInternalServerError, "删除唯一索引失败")
		return
	}
	if err := tx.Commit(); err != nil {
		Error(w, http.StatusInternalServerError, "提交字段删除失败")
		return
	}
	// 全局搜索索引随字段删除刷新（fail-open，同 Update）
	if _, err := search.RebuildType(h.handle, typeID); err != nil {
		log.Printf("刷新搜索索引失败（type=%d）: %v", typeID, err)
	}

	if h.cfg.Audit.Enabled && h.cfg.Audit.RecordDataChanges {
		u := currentUser(r)
		WriteAudit(h.handle, u.ID, u.Username, "field:delete", "field",
			strconv.FormatInt(id, 10), "", clientIP(r), r.UserAgent())
	}
	JSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// Sort PUT /api/registry-types/{id}/fields/sort，body: {"ids": [字段ID，按新顺序]}
func (h *Fields) Sort(w http.ResponseWriter, r *http.Request) {
	typeID, err := pathID(r)
	if err != nil {
		Error(w, http.StatusBadRequest, "无效的信息类型 ID")
		return
	}
	if !h.typeExists(w, typeID) {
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
	for i, fieldID := range body.IDs {
		res, err := tx.Exec(`UPDATE fields SET sort_order = ?, updated_at = datetime('now')
			WHERE id = ? AND registry_type_id = ?`, i, fieldID, typeID)
		if err != nil {
			Error(w, http.StatusInternalServerError, "更新排序失败")
			return
		}
		if n, _ := res.RowsAffected(); n == 0 {
			Error(w, http.StatusBadRequest, "字段不属于该信息类型或不存在")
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

// normalizeVisibility 校验 API 提交的显示条件并序列化为入库 JSON。
// nil = 无条件（存 ”）。引用有效性（同类型/启用/可选值类型/非自身/源无
// 条件/取值属于源选项集）在此查库校验，失败时已写响应并返回 ok=false。
func (h *Fields) normalizeVisibility(w http.ResponseWriter, typeID, selfID int64, vis *fields.Visibility) (string, bool) {
	norm, err := fields.NormalizeVisibility(vis)
	if err != nil {
		Error(w, http.StatusBadRequest, err.Error())
		return "", false
	}
	if norm == nil {
		return "", true
	}
	var srcType string
	var srcSet sql.NullInt64
	var srcEnabled int
	var srcVis string
	err = h.handle.QueryRow(
		`SELECT field_type, option_set_id, enabled, visibility FROM fields WHERE id = ? AND registry_type_id = ?`,
		norm.SourceFieldID, typeID).Scan(&srcType, &srcSet, &srcEnabled, &srcVis)
	if err == sql.ErrNoRows {
		Error(w, http.StatusBadRequest, "显示条件源字段不存在或不属于该信息类型")
		return "", false
	} else if err != nil {
		Error(w, http.StatusInternalServerError, "读取显示条件源字段失败")
		return "", false
	}
	switch {
	case norm.SourceFieldID == selfID:
		Error(w, http.StatusBadRequest, "显示条件不能引用字段自身")
		return "", false
	case srcType != "select" && srcType != "multiselect" && srcType != "switch":
		Error(w, http.StatusBadRequest, "显示条件源字段类型须为单选/多选/是否")
		return "", false
	case srcEnabled != 1:
		Error(w, http.StatusBadRequest, "显示条件源字段已停用")
		return "", false
	case srcVis != "":
		Error(w, http.StatusBadRequest, "显示条件不支持链式引用：源字段已配置显示条件")
		return "", false
	}
	if srcType == "switch" {
		for _, v := range norm.Values {
			if v != "1" && v != "0" {
				Error(w, http.StatusBadRequest, "是否类型源字段的显示条件取值只能为 1 或 0")
				return "", false
			}
		}
	} else {
		if !srcSet.Valid {
			Error(w, http.StatusBadRequest, "显示条件源字段未关联选项集")
			return "", false
		}
		for _, v := range norm.Values {
			var n int
			if err := h.handle.QueryRow(
				`SELECT COUNT(*) FROM options WHERE option_set_id = ? AND value = ? AND enabled = 1`,
				srcSet.Int64, v).Scan(&n); err != nil {
				Error(w, http.StatusInternalServerError, "校验显示条件取值失败")
				return "", false
			}
			if n == 0 {
				Error(w, http.StatusBadRequest, fmt.Sprintf("显示条件取值 %q 不是源字段的启用选项", v))
				return "", false
			}
		}
	}
	b, err := json.Marshal(norm)
	if err != nil {
		Error(w, http.StatusInternalServerError, "序列化显示条件失败")
		return "", false
	}
	return string(b), true
}

// visibilityDependents 同类型内以 sourceID 为显示条件源的其他字段。
func visibilityDependents(handle *sql.DB, typeID, sourceID int64) ([]Field, error) {
	rows, err := handle.Query(
		`SELECT id, registry_type_id, key, name, field_type, required, unique_flag,
	        option_set_id, config, sort_order, enabled, created_at, updated_at, tips, default_value, visibility
		FROM fields WHERE registry_type_id = ? AND visibility <> '' AND id <> ?`, typeID, sourceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Field
	for rows.Next() {
		f, err := scanField(rows)
		if err != nil {
			return nil, err
		}
		if f.Visibility != nil && f.Visibility.SourceFieldID == sourceID {
			out = append(out, f)
		}
	}
	return out, rows.Err()
}

// visibilityOptionDependents 显示条件引用了选项集 setID 中 value 选项的字段名
// （去重）。选项删除/停用前校验，避免留下永不满足的死条件。
func visibilityOptionDependents(handle *sql.DB, setID int64, value string) ([]string, error) {
	rows, err := handle.Query(
		`SELECT id, name, visibility FROM fields WHERE visibility <> ''`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	type cond struct {
		dep string
		src int64
	}
	var conds []cond
	srcIDs := make(map[int64]bool)
	for rows.Next() {
		var id int64
		var name, raw string
		if err := rows.Scan(&id, &name, &raw); err != nil {
			return nil, err
		}
		vis, err := fields.ParseVisibility(raw)
		if err != nil {
			return nil, err
		}
		if vis == nil {
			continue
		}
		if slices.Contains(vis.Values, value) {
			conds = append(conds, cond{dep: fmt.Sprintf("%s (字段 #%d)", name, id), src: vis.SourceFieldID})
			srcIDs[vis.SourceFieldID] = true
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(conds) == 0 {
		return nil, nil
	}
	// 过滤：源字段必须确实挂在 setID 上（条件取值语义随源字段的选项集）
	srcSet := make(map[int64]int64, len(srcIDs))
	for id := range srcIDs {
		var set sql.NullInt64
		if err := handle.QueryRow(`SELECT option_set_id FROM fields WHERE id = ?`, id).Scan(&set); err != nil {
			return nil, err
		}
		if set.Valid {
			srcSet[id] = set.Int64
		}
	}
	seen := make(map[string]bool)
	var out []string
	for _, c := range conds {
		if srcSet[c.src] != setID || seen[c.dep] {
			continue
		}
		seen[c.dep] = true
		out = append(out, c.dep)
	}
	return out, nil
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanField(rs rowScanner) (Field, error) {
	var f Field
	var required, enabled, uniqueFlag int
	var optionSetID sql.NullInt64
	var config, visibility string
	err := rs.Scan(&f.ID, &f.RegistryTypeID, &f.Key, &f.Name, &f.FieldType,
		&required, &uniqueFlag, &optionSetID, &config, &f.SortOrder, &enabled, &f.CreatedAt, &f.UpdatedAt,
		&f.Tips, &f.DefaultValue, &visibility)
	if err != nil {
		return f, err
	}
	f.Required = required == 1
	f.Unique = uniqueFlag == 1
	f.Enabled = enabled == 1
	f.Config = json.RawMessage(config)
	vis, err := fields.ParseVisibility(visibility)
	if err != nil {
		return f, fmt.Errorf("字段 %d 显示条件数据异常: %w", f.ID, err)
	}
	f.Visibility = vis
	if optionSetID.Valid {
		v := optionSetID.Int64
		f.OptionSetID = &v
	}
	return f, nil
}

func (h *Fields) typeExists(w http.ResponseWriter, id int64) bool {
	var n int
	if err := h.handle.QueryRow(
		`SELECT COUNT(*) FROM registry_types WHERE id = ?`, id).Scan(&n); err != nil || n == 0 {
		Error(w, http.StatusNotFound, "信息类型不存在")
		return false
	}
	return true
}

func (h *Fields) optionSetExists(w http.ResponseWriter, id int64) bool {
	var n int
	if err := h.handle.QueryRow(
		`SELECT COUNT(*) FROM option_sets WHERE id = ?`, id).Scan(&n); err != nil || n == 0 {
		Error(w, http.StatusBadRequest, "关联的选项集不存在")
		return false
	}
	return true
}

// defaultAllowed 默认值适用类型：单值类型；上传/多选/区间不支持。
func defaultAllowed(def *fields.FieldTypeDef) bool {
	if def.UploadKind() != "" {
		return false
	}
	switch def.Code {
	case "multiselect", "daterange", "timerange":
		return false
	}
	return true
}

// checkUploadSizeCap 上传类字段 config.max_size_mb 不得超过该类别的全局单文件上限
// （全局上限在 /api/uploads 把关；字段级上限在填报保存时对照 uploads.size 强制，
// 见 fields.ValidateValueFull）。非上传类型直接放行。
func (h *Fields) checkUploadSizeCap(w http.ResponseWriter, def *fields.FieldTypeDef, configJSON string) bool {
	if def.UploadKind() == "" {
		return true
	}
	cfg, err := fields.ParseConfig(def, configJSON)
	if err != nil {
		Error(w, http.StatusBadRequest, err.Error())
		return false
	}
	fieldMB := int(cfg["max_size_mb"].(float64))
	if globalMB := h.cfg.Security.Upload.MaxSizeMB[def.UploadKind()]; globalMB > 0 && fieldMB > globalMB {
		Error(w, http.StatusBadRequest,
			fmt.Sprintf("字段单文件上限 %dMB 超过 %s 类别全局上限 %dMB", fieldMB, def.UploadKind(), globalMB))
		return false
	}
	return true
}
