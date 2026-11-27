package api

import (
	"database/sql"
	"net/http"

	"gitea.f.lijiang.cn/ushow/dutymgr/internal/config"
	"gitea.f.lijiang.cn/ushow/dutymgr/internal/middleware"
	"gitea.f.lijiang.cn/ushow/dutymgr/internal/settings"
)

// Settings 运行时设置接口（superadmin）：在线可调的行为开关。
type Settings struct {
	cfg    *config.Config
	handle *sql.DB
}

func NewSettings(cfg *config.Config, handle *sql.DB) *Settings {
	return &Settings{cfg: cfg, handle: handle}
}

// Get GET /api/settings —— 读取全部已知设置（当前仅 entries_visibility）。
func (h *Settings) Get(w http.ResponseWriter, r *http.Request) {
	JSON(w, http.StatusOK, map[string]any{
		"entries_visibility": settings.EntriesVisibility(h.handle),
	})
}

// Update PUT /api/settings，body: {"entries_visibility": "all"|"own"}
func (h *Settings) Update(w http.ResponseWriter, r *http.Request) {
	var body struct {
		EntriesVisibility string `json:"entries_visibility"`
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
	JSON(w, http.StatusOK, map[string]any{
		"status":             "ok",
		"entries_visibility": body.EntriesVisibility,
	})
}

// canViewAllEntries 当前用户能否查看全部登记记录：管理员始终可以；
// 普通用户由运行时设置 entries_visibility 决定（缺省 all）。
// List / Get / Recent / 导出统一以此为准，保证各读取路径口径一致。
func canViewAllEntries(handle *sql.DB, u *middleware.User) bool {
	return u.IsAdmin() || settings.EntriesVisibility(handle) == settings.VisibilityAll
}
