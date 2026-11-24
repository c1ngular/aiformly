package api

import (
	"database/sql"
	"net/http"
	"strconv"
	"strings"

	"gitea.f.lijiang.cn/ushow/dutymgr/internal/config"
)

// Fields 字段管理接口。
type Fields struct {
	cfg    *config.Config
	handle *sql.DB
}

func NewFields(cfg *config.Config, handle *sql.DB) *Fields {
	return &Fields{cfg: cfg, handle: handle}
}

type Field struct {
	ID             int64  `json:"id"`
	RegistryTypeID int64  `json:"registry_type_id"`
	Key            string `json:"key"`
	Name           string `json:"name"`
	FieldType      string `json:"field_type"`
	Required       bool   `json:"required"`
	OptionSetID    *int64 `json:"option_set_id"`
	SortOrder      int    `json:"sort_order"`
	Enabled        bool   `json:"enabled"`
	CreatedAt      string `json:"created_at"`
	UpdatedAt      string `json:"updated_at"`
}

var validFieldTypes = map[string]bool{
	"text": true, "textarea": true, "number": true,
	"date": true, "select": true, "multiselect": true,
}

// ListByType GET /api/registry-types/{id}/fields
func (h *Fields) ListByType(w http.ResponseWriter, r *http.Request) {
	typeID, err := pathID(r)
	if err != nil {
		Error(w, http.StatusBadRequest, "无效的登记类型 ID")
		return
	}
	if !h.typeExists(w, typeID) {
		return
	}
	rows, err := h.handle.Query(`
		SELECT id, registry_type_id, key, name, field_type, required,
		       option_set_id, sort_order, enabled, created_at, updated_at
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
		Error(w, http.StatusBadRequest, "无效的登记类型 ID")
		return
	}
	if !h.typeExists(w, typeID) {
		return
	}
	var body struct {
		Key         string `json:"key"`
		Name        string `json:"name"`
		FieldType   string `json:"field_type"`
		Required    bool   `json:"required"`
		OptionSetID *int64 `json:"option_set_id"`
		Enabled     *bool  `json:"enabled"`
	}
	if err := Decode(r, &body); err != nil {
		Error(w, http.StatusBadRequest, err.Error())
		return
	}
	if msg := validateFieldBody(body.Key, body.Name, body.FieldType, body.OptionSetID); msg != "" {
		Error(w, http.StatusBadRequest, msg)
		return
	}
	if !validFieldTypes[body.FieldType] {
		Error(w, http.StatusBadRequest, "不支持的字段类型: "+body.FieldType)
		return
	}

	// 单选/多选必须挂选项集；其他类型清空选项集引用
	optionSetID := body.OptionSetID
	if body.FieldType == "select" || body.FieldType == "multiselect" {
		if !h.optionSetExists(w, *optionSetID) {
			return
		}
	} else {
		optionSetID = nil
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

	res, err := h.handle.Exec(`
		INSERT INTO fields (registry_type_id, key, name, field_type, required,
		                    option_set_id, sort_order, enabled)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		typeID, body.Key, body.Name, body.FieldType, boolToInt(body.Required),
		optionSetID, sortOrder, boolToInt(enabled))
	if isUniqueViolation(err) {
		Error(w, http.StatusConflict, "该登记类型下字段 key 已存在")
		return
	}
	if err != nil {
		Error(w, http.StatusInternalServerError, "创建字段失败")
		return
	}
	id, _ := res.LastInsertId()
	row := h.handle.QueryRow(`
		SELECT id, registry_type_id, key, name, field_type, required,
		       option_set_id, sort_order, enabled, created_at, updated_at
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
		Key         string `json:"key"`
		Name        string `json:"name"`
		FieldType   string `json:"field_type"`
		Required    bool   `json:"required"`
		OptionSetID *int64 `json:"option_set_id"`
		SortOrder   int    `json:"sort_order"`
		Enabled     bool   `json:"enabled"`
	}
	if err := Decode(r, &body); err != nil {
		Error(w, http.StatusBadRequest, err.Error())
		return
	}
	if msg := validateFieldBody(body.Key, body.Name, body.FieldType, body.OptionSetID); msg != "" {
		Error(w, http.StatusBadRequest, msg)
		return
	}
	if body.FieldType == "select" || body.FieldType == "multiselect" {
		if body.OptionSetID == nil {
			Error(w, http.StatusBadRequest, "单选/多选字段必须关联选项集")
			return
		}
		if !h.optionSetExists(w, *body.OptionSetID) {
			return
		}
	} else {
		body.OptionSetID = nil
	}

	res, err := h.handle.Exec(`
		UPDATE fields SET key = ?, name = ?, field_type = ?, required = ?,
		                  option_set_id = ?, sort_order = ?, enabled = ?,
		                  updated_at = datetime('now')
		WHERE id = ?`,
		body.Key, body.Name, body.FieldType, boolToInt(body.Required),
		body.OptionSetID, body.SortOrder, boolToInt(body.Enabled), id)
	if isUniqueViolation(err) {
		Error(w, http.StatusConflict, "该登记类型下字段 key 已存在")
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
	res, err := h.handle.Exec(`DELETE FROM fields WHERE id = ?`, id)
	if err != nil {
		Error(w, http.StatusInternalServerError, "删除字段失败")
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		Error(w, http.StatusNotFound, "字段不存在")
		return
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
		Error(w, http.StatusBadRequest, "无效的登记类型 ID")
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
			Error(w, http.StatusBadRequest, "字段不属于该登记类型或不存在")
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

type rowScanner interface {
	Scan(dest ...any) error
}

func scanField(rs rowScanner) (Field, error) {
	var f Field
	var required, enabled int
	var optionSetID sql.NullInt64
	err := rs.Scan(&f.ID, &f.RegistryTypeID, &f.Key, &f.Name, &f.FieldType,
		&required, &optionSetID, &f.SortOrder, &enabled, &f.CreatedAt, &f.UpdatedAt)
	if err != nil {
		return f, err
	}
	f.Required = required == 1
	f.Enabled = enabled == 1
	if optionSetID.Valid {
		v := optionSetID.Int64
		f.OptionSetID = &v
	}
	return f, nil
}

func validateFieldBody(key, name, fieldType string, optionSetID *int64) string {
	if strings.TrimSpace(key) == "" || strings.TrimSpace(name) == "" {
		return "字段 key 和名称不能为空"
	}
	if !validFieldTypes[fieldType] {
		return "不支持的字段类型: " + fieldType
	}
	if (fieldType == "select" || fieldType == "multiselect") && optionSetID == nil {
		return "单选/多选字段必须关联选项集"
	}
	return ""
}

func (h *Fields) typeExists(w http.ResponseWriter, id int64) bool {
	var n int
	if err := h.handle.QueryRow(
		`SELECT COUNT(*) FROM registry_types WHERE id = ?`, id).Scan(&n); err != nil || n == 0 {
		Error(w, http.StatusNotFound, "登记类型不存在")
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
