package api

import (
	"database/sql"
	"net/http"

	"gitea.f.lijiang.cn/ushow/dutymgr/internal/config"
)

// Options 选项集接口（字段管理页关联选项集下拉所需；完整 CRUD 后续实现）。
type Options struct {
	cfg    *config.Config
	handle *sql.DB
}

func NewOptions(cfg *config.Config, handle *sql.DB) *Options {
	return &Options{cfg: cfg, handle: handle}
}

type OptionSet struct {
	ID   int64  `json:"id"`
	Code string `json:"code"`
	Name string `json:"name"`
}

// List GET /api/option-sets
func (h *Options) List(w http.ResponseWriter, r *http.Request) {
	rows, err := h.handle.Query(`SELECT id, code, name FROM option_sets ORDER BY id`)
	if err != nil {
		Error(w, http.StatusInternalServerError, "查询选项集失败")
		return
	}
	defer rows.Close()

	list := []OptionSet{}
	for rows.Next() {
		var s OptionSet
		if err := rows.Scan(&s.ID, &s.Code, &s.Name); err != nil {
			Error(w, http.StatusInternalServerError, "读取选项集失败")
			return
		}
		list = append(list, s)
	}
	JSON(w, http.StatusOK, list)
}
