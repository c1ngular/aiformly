package api

import (
	"net/http"

	"gitea.f.lijiang.cn/ushow/dutymgr/internal/fields"
)

// FieldTypesList GET /api/field-types —— 字段类型目录（含配置 schema）。
// 登录即可访问：字段管理页与登记表单都需要渲染类型控件。
func FieldTypesList(w http.ResponseWriter, r *http.Request) {
	JSON(w, http.StatusOK, fields.Catalog())
}
