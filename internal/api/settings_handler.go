package api

import (
	"database/sql"
	"net/http"
	"strconv"

	"github.com/c1ngular/aiformly/internal/config"
	"github.com/c1ngular/aiformly/internal/settings"
)

// Settings 运行时设置接口（systemadmin）：在线可调的行为开关。
// entries_visibility 已于 0019 废弃（折叠进权限矩阵 entries.view 格子）。
type Settings struct {
	cfg    *config.Config
	handle *sql.DB
}

func NewSettings(cfg *config.Config, handle *sql.DB) *Settings {
	return &Settings{cfg: cfg, handle: handle}
}

// Get GET /api/settings —— 读取全部已知设置。
func (h *Settings) Get(w http.ResponseWriter, r *http.Request) {
	JSON(w, http.StatusOK, map[string]any{
		"first_day_of_week": settings.FirstDayOfWeek(h.handle),
	})
}

// Update PUT /api/settings，body: {"first_day_of_week": 0|1}
func (h *Settings) Update(w http.ResponseWriter, r *http.Request) {
	var body struct {
		FirstDayOfWeek *int `json:"first_day_of_week"`
	}
	if err := Decode(r, &body); err != nil {
		Error(w, http.StatusBadRequest, err.Error())
		return
	}
	if body.FirstDayOfWeek != nil {
		if *body.FirstDayOfWeek != 0 && *body.FirstDayOfWeek != 1 {
			Error(w, http.StatusBadRequest, "first_day_of_week 只能是 0（周日）或 1（周一）")
			return
		}
		if err := settings.Set(h.handle, settings.KeyFirstDayOfWeek,
			strconv.Itoa(*body.FirstDayOfWeek)); err != nil {
			Error(w, http.StatusInternalServerError, "写入设置失败")
			return
		}
	}
	JSON(w, http.StatusOK, map[string]any{
		"status":            "ok",
		"first_day_of_week": settings.FirstDayOfWeek(h.handle),
	})
}
