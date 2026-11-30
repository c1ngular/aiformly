package api

import (
	"database/sql"
	"net/http"
	"strconv"

	"github.com/c1ngular/aiformly/internal/config"
	"github.com/c1ngular/aiformly/internal/middleware"
	"github.com/c1ngular/aiformly/internal/settings"
)

// Settings 运行时设置接口（systemadmin）：在线可调的行为开关。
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
		"entries_visibility": settings.EntriesVisibility(h.handle),
		"first_day_of_week":  settings.FirstDayOfWeek(h.handle),
	})
}

// Update PUT /api/settings，body: {"entries_visibility": "all"|"own", "first_day_of_week": 0|1}
func (h *Settings) Update(w http.ResponseWriter, r *http.Request) {
	var body struct {
		EntriesVisibility string `json:"entries_visibility"`
		FirstDayOfWeek    *int   `json:"first_day_of_week"`
	}
	if err := Decode(r, &body); err != nil {
		Error(w, http.StatusBadRequest, err.Error())
		return
	}
	if body.EntriesVisibility != settings.VisibilityAll &&
		body.EntriesVisibility != settings.VisibilityOwn {
		Error(w, http.StatusBadRequest, "entries_visibility 只能是 all 或 own")
		return
	}
	old := settings.EntriesVisibility(h.handle)
	if err := settings.Set(h.handle, settings.KeyEntriesVisibility, body.EntriesVisibility); err != nil {
		Error(w, http.StatusInternalServerError, "写入设置失败")
		return
	}
	if h.cfg.Audit.Enabled && h.cfg.Audit.RecordDataChanges {
		u := currentUser(r)
		WriteAudit(h.handle, u.ID, u.Username, "settings:update", "settings",
			settings.KeyEntriesVisibility, old+"->"+body.EntriesVisibility,
			clientIP(r), r.UserAgent())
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
		"status":             "ok",
		"entries_visibility": body.EntriesVisibility,
		"first_day_of_week":  settings.FirstDayOfWeek(h.handle),
	})
}

// canViewAllEntries 当前用户能否查看全部信息记录：管理员始终可以；
// 普通用户由运行时设置 entries_visibility 决定（缺省 all）。
// List / Get / Recent / 导出统一以此为准，保证各读取路径口径一致。
func canViewAllEntries(handle *sql.DB, u *middleware.User) bool {
	return u.IsAdmin() || settings.EntriesVisibility(handle) == settings.VisibilityAll
}
