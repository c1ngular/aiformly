package api

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/c1ngular/aiformly/internal/config"
	"github.com/c1ngular/aiformly/internal/db"
	"github.com/c1ngular/aiformly/internal/settings"
)

// settings 保留天数 / 间隔小时数的合法范围。
const (
	backupRetentionMin = 1
	backupRetentionMax = 3650
	backupIntervalMin  = 1    // 小时
	backupIntervalMax  = 8760 // 一年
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

// backupDefaults 返回备份项的回落默认值，供前端提示「默认」。
func (h *Settings) backupDefaults() (retention, intervalHours int) {
	retention = h.cfg.Backup.RetentionDays
	if retention <= 0 {
		retention = db.BackupDefaultRetentionDays
	}
	interval := h.cfg.Backup.Interval
	if interval <= 0 {
		interval = 24 * time.Hour
	}
	return retention, int(interval / time.Hour)
}

// Get GET /api/settings —— 读取全部已知设置（值为生效值；
// backup_* 另带 defaults 供前端展示默认提示）。
func (h *Settings) Get(w http.ResponseWriter, r *http.Request) {
	retention, intervalHours := h.backupDefaults()
	JSON(w, http.StatusOK, map[string]any{
		"first_day_of_week":     settings.FirstDayOfWeek(h.handle),
		"backup_retention_days": settings.BackupRetentionDays(h.handle, retention),
		"backup_interval_hours": int(settings.BackupInterval(h.handle, time.Duration(intervalHours)*time.Hour) / time.Hour),
		"defaults": map[string]any{
			"backup_retention_days": retention,
			"backup_interval_hours": intervalHours,
		},
	})
}

// Update PUT /api/settings。body 键均可选，仅处理出现的键：
//   - first_day_of_week: 0|1
//   - backup_retention_days: 正整数天数，null 恢复默认
//   - backup_interval_hours: 正整数小时，null 恢复默认
func (h *Settings) Update(w http.ResponseWriter, r *http.Request) {
	var body map[string]json.RawMessage
	if err := Decode(r, &body); err != nil {
		Error(w, http.StatusBadRequest, err.Error())
		return
	}

	changed := make(map[string]string)
	for key, raw := range body {
		// null = 删除该键，恢复回落默认
		if string(raw) == "null" {
			if key != settings.KeyBackupRetentionDays && key != settings.KeyBackupIntervalHours {
				Error(w, http.StatusBadRequest, "该设置项不支持恢复默认: "+key)
				return
			}
			if err := settings.Delete(h.handle, key); err != nil {
				Error(w, http.StatusInternalServerError, "写入设置失败")
				return
			}
			changed[key] = "默认"
			continue
		}
		switch key {
		case settings.KeyFirstDayOfWeek:
			var v int
			if err := json.Unmarshal(raw, &v); err != nil || (v != 0 && v != 1) {
				Error(w, http.StatusBadRequest, "first_day_of_week 只能是 0（周日）或 1（周一）")
				return
			}
			if err := settings.Set(h.handle, key, strconv.Itoa(v)); err != nil {
				Error(w, http.StatusInternalServerError, "写入设置失败")
				return
			}
			changed[key] = strconv.Itoa(v)
		case settings.KeyBackupRetentionDays:
			var v int
			if err := json.Unmarshal(raw, &v); err != nil || v < backupRetentionMin || v > backupRetentionMax {
				Error(w, http.StatusBadRequest, fmt.Sprintf(
					"backup_retention_days 必须是 %d~%d 的整数", backupRetentionMin, backupRetentionMax))
				return
			}
			if err := settings.Set(h.handle, key, strconv.Itoa(v)); err != nil {
				Error(w, http.StatusInternalServerError, "写入设置失败")
				return
			}
			changed[key] = strconv.Itoa(v)
		case settings.KeyBackupIntervalHours:
			var v int
			if err := json.Unmarshal(raw, &v); err != nil || v < backupIntervalMin || v > backupIntervalMax {
				Error(w, http.StatusBadRequest, fmt.Sprintf(
					"backup_interval_hours 必须是 %d~%d 的整数", backupIntervalMin, backupIntervalMax))
				return
			}
			if err := settings.Set(h.handle, key, strconv.Itoa(v)); err != nil {
				Error(w, http.StatusInternalServerError, "写入设置失败")
				return
			}
			changed[key] = strconv.Itoa(v)
		default:
			Error(w, http.StatusBadRequest, "未知的设置项: "+key)
			return
		}
	}

	if len(changed) > 0 && h.cfg.Audit.Enabled && h.cfg.Audit.RecordDataChanges {
		detail := ""
		for k, v := range changed {
			if detail != "" {
				detail += "; "
			}
			detail += k + "=" + v
		}
		u := currentUser(r)
		WriteAudit(h.handle, u.ID, u.Username, "settings:update", "settings",
			"", detail, clientIP(r), r.UserAgent())
	}

	h.Get(w, r)
}
