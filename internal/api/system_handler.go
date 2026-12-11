package api

import (
	"database/sql"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/c1ngular/aiformly/internal/auth"
	"github.com/c1ngular/aiformly/internal/config"
	"github.com/c1ngular/aiformly/internal/db"
	"github.com/c1ngular/aiformly/internal/settings"
	"github.com/c1ngular/aiformly/internal/version"
)

// System 系统管理接口（系统管理员专用）：会话、备份、运行配置。
type System struct {
	cfg    *config.Config
	handle *sql.DB
}

func NewSystem(cfg *config.Config, handle *sql.DB) *System {
	return &System{cfg: cfg, handle: handle}
}

// ---------- 在线会话 ----------

// Sessions GET /api/sessions —— 活跃会话列表（未过期，join 用户信息）。
func (h *System) Sessions(w http.ResponseWriter, r *http.Request) {
	now := time.Now().UTC().Format(time.RFC3339)
	rows, err := h.handle.Query(`
		SELECT s.id, s.user_id, u.username, u.display_name, u.role,
		       s.ip, s.user_agent, s.created_at, s.last_seen_at, s.expires_at
		FROM sessions s
		JOIN users u ON u.id = s.user_id
		WHERE s.expires_at > ? AND s.absolute_expires_at > ?
		ORDER BY s.last_seen_at DESC`, now, now)
	if err != nil {
		Error(w, http.StatusInternalServerError, "查询会话失败")
		return
	}
	defer rows.Close()

	type sessionRow struct {
		ID          string `json:"id"`
		UserID      int64  `json:"user_id"`
		Username    string `json:"username"`
		DisplayName string `json:"display_name"`
		Role        string `json:"role"`
		IP          string `json:"ip"`
		UserAgent   string `json:"user_agent"`
		CreatedAt   string `json:"created_at"`
		LastSeenAt  string `json:"last_seen_at"`
		ExpiresAt   string `json:"expires_at"`
	}
	items := []sessionRow{}
	for rows.Next() {
		var s sessionRow
		if err := rows.Scan(&s.ID, &s.UserID, &s.Username, &s.DisplayName, &s.Role,
			&s.IP, &s.UserAgent, &s.CreatedAt, &s.LastSeenAt, &s.ExpiresAt); err != nil {
			Error(w, http.StatusInternalServerError, "读取会话失败")
			return
		}
		items = append(items, s)
	}
	if err := rows.Err(); err != nil {
		Error(w, http.StatusInternalServerError, "读取会话失败")
		return
	}
	JSON(w, http.StatusOK, map[string]any{"items": items})
}

// KillSession DELETE /api/sessions/{id} —— 强制下线单个会话。
func (h *System) KillSession(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" {
		Error(w, http.StatusBadRequest, "无效的会话 ID")
		return
	}
	// 当前用户自己的活跃会话不允许自踢（避免误把自己登出）
	current := currentUser(r)
	var userID int64
	var username string
	err := h.handle.QueryRow(`
		SELECT s.user_id, u.username FROM sessions s
		JOIN users u ON u.id = s.user_id WHERE s.id = ?`, id).Scan(&userID, &username)
	if errors.Is(err, sql.ErrNoRows) {
		Error(w, http.StatusNotFound, "会话不存在或已过期")
		return
	}
	if err != nil {
		Error(w, http.StatusInternalServerError, "查询会话失败")
		return
	}
	if current != nil && userID == current.ID {
		Error(w, http.StatusBadRequest, "不能强制下线自己的会话，请使用退出登录")
		return
	}
	if err := auth.DeleteSessionByID(h.handle, id); err != nil {
		Error(w, http.StatusInternalServerError, "删除会话失败")
		return
	}
	if h.cfg.Audit.Enabled && h.cfg.Audit.RecordDataChanges {
		WriteAudit(h.handle, current.ID, current.Username, "session:kill", "user",
			strconvFormatInt(userID), "username="+username, clientIP(r), r.UserAgent())
	}
	JSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// ---------- 数据库备份 ----------

// Backups GET /api/backups —— 备份文件列表。
func (h *System) Backups(w http.ResponseWriter, r *http.Request) {
	list, err := db.ListBackups(h.cfg.Backup)
	if err != nil {
		Error(w, http.StatusInternalServerError, "读取备份目录失败: "+err.Error())
		return
	}
	JSON(w, http.StatusOK, map[string]any{"items": list})
}

// CreateBackup POST /api/backups —— 手动触发一次备份（防并发）。
func (h *System) CreateBackup(w http.ResponseWriter, r *http.Request) {
	if !h.cfg.Backup.Enabled {
		Error(w, http.StatusBadRequest, "备份功能未启用（app.yaml backup.enabled）")
		return
	}
	// 保留天数在线生效：运行设置优先，未设置回落 yaml
	bcfg := h.cfg.Backup
	bcfg.RetentionDays = settings.BackupRetentionDays(h.handle, bcfg.RetentionDays)
	if err := db.TryRunBackup(h.handle, bcfg); err != nil {
		if errors.Is(err, db.ErrBackupInProgress) {
			Error(w, http.StatusConflict, err.Error())
			return
		}
		Error(w, http.StatusInternalServerError, "备份失败: "+err.Error())
		return
	}
	u := currentUser(r)
	if h.cfg.Audit.Enabled && h.cfg.Audit.RecordDataChanges {
		WriteAudit(h.handle, u.ID, u.Username, "backup:create", "system",
			"", "", clientIP(r), r.UserAgent())
	}
	JSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// DownloadBackup GET /api/backups/{name}/download —— 下载备份文件。
func (h *System) DownloadBackup(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if !db.ValidBackupName(name) {
		Error(w, http.StatusBadRequest, "备份文件名不合法")
		return
	}
	path := filepath.Join(h.cfg.Backup.Directory, name)
	if _, err := os.Stat(path); err != nil {
		Error(w, http.StatusNotFound, "备份文件不存在")
		return
	}
	u := currentUser(r)
	if h.cfg.Audit.Enabled && h.cfg.Audit.RecordDataChanges {
		WriteAudit(h.handle, u.ID, u.Username, "backup:download", "system",
			"", name, clientIP(r), r.UserAgent())
	}
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, name))
	http.ServeFile(w, r, path)
}

// RestoreBackup POST /api/backups/{name}/restore —— 从本地备份恢复主库。
// 恢复会先校验快照、生成安全备份，再关闭数据库连接池并原子替换主库文件
// （见 db.RestoreBackup）：此后所有请求都会因数据库不可用而失败，
// 必须立即重启服务。
func (h *System) RestoreBackup(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if !db.ValidBackupName(name) {
		Error(w, http.StatusBadRequest, "备份文件名不合法")
		return
	}
	safety, err := db.RestoreBackup(h.handle, h.cfg.Backup, h.cfg.Database.Path, name)
	if err != nil {
		Error(w, http.StatusInternalServerError, "恢复失败: "+err.Error())
		return
	}
	// 旧连接池已关闭：审计写入恢复后的新库（临时连接，用完即关），
	// 保留「谁在何时用哪个快照恢复了库」的可追溯记录。
	if h.cfg.Audit.Enabled && h.cfg.Audit.RecordDataChanges {
		if fresh, err := db.Open(h.cfg.Database); err != nil {
			log.Printf("恢复后写审计失败（打开恢复后的库）: %v", err)
		} else {
			u := currentUser(r)
			WriteAudit(fresh, u.ID, u.Username, "backup:restore", "system",
				"", name+",safety="+safety, clientIP(r), r.UserAgent())
			fresh.Close()
		}
	}
	JSON(w, http.StatusOK, map[string]any{
		"status":        "ok",
		"safety_backup": safety,
		"message":       "恢复完成（恢复前已自动做安全备份）；服务已停止数据库写入，必须立即重启服务",
	})
}

// ---------- 运行配置（只读脱敏） ----------

// Brand GET /api/brand —— 公开品牌信息（系统名称/公司名称/Logo 路由地址），
// 供登录页在未登录时展示部署品牌。严格为 AppConfig 的无敏感子集：
// 不含版本/密码策略/运行时设置，与公开的 /theme.css、/logo 同理。
func (h *System) Brand(w http.ResponseWriter, r *http.Request) {
	// logo_url：仅在配置 app.logo_file 时下发路由地址，空值 = 前端仅展示文字名称
	logoURL := ""
	if h.cfg.App.LogoFile != "" {
		logoURL = "/logo"
	}
	JSON(w, http.StatusOK, map[string]any{
		"name":     h.cfg.AppName(),
		"company":  h.cfg.AppCompany(),
		"logo_url": logoURL,
	})
}

// AppConfig GET /api/app-config —— 登录可读的应用展示配置（系统名称、
// 公司名称、Logo 地址、版本、密码最小长度）。前端 logo/浏览器标题/
// 页脚/改密表单校验从该端点取值（登录页品牌走公开的 /api/brand）；
// 不含任何敏感信息。
func (h *System) AppConfig(w http.ResponseWriter, r *http.Request) {
	// logo_url：仅在配置 app.logo_file 时下发路由地址，空值 = 前端仅展示文字名称
	logoURL := ""
	if h.cfg.App.LogoFile != "" {
		logoURL = "/logo"
	}
	JSON(w, http.StatusOK, map[string]any{
		"name":                h.cfg.AppName(),
		"company":             h.cfg.AppCompany(),
		"logo_url":            logoURL,
		"version":             version.Current(),
		"password_min_length": h.cfg.Security.Password.MinLength,
		"first_day_of_week":   settings.FirstDayOfWeek(h.handle),
	})
}

// Config GET /api/system/config —— 脱敏后的运行配置展示。
func (h *System) Config(w http.ResponseWriter, r *http.Request) {
	cfg := h.cfg
	dur := func(d time.Duration) string {
		if d <= 0 {
			return "-"
		}
		return d.String()
	}
	// 备份间隔未配置时按 app.go backupLoop 的默认 24h 展示
	backupInterval := dur(cfg.Backup.Interval)
	if cfg.Backup.Interval <= 0 {
		backupInterval = "24h（默认）"
	}
	// 已应用的最新数据库迁移版本（读取失败不阻塞配置展示）
	schemaVersion := "-"
	if v, err := db.SchemaVersion(h.handle); err == nil && v != "" {
		schemaVersion = v
	}
	JSON(w, http.StatusOK, map[string]any{
		"version": version.Current(),
		"company": cfg.AppCompany(),
		"theme":   cfg.AppTheme(),
		"session": map[string]any{
			"sliding_timeout":  dur(cfg.Security.Session.Timeout),
			"absolute_timeout": dur(cfg.Security.Session.AbsoluteTimeout),
			"secure_cookie":    cfg.Security.Session.CookieSecure,
		},
		"audit": map[string]any{
			"enabled":            cfg.Audit.Enabled,
			"record_data_change": cfg.Audit.RecordDataChanges,
			"record_login":       cfg.Audit.RecordLogin,
		},
		"backup": map[string]any{
			"enabled":        cfg.Backup.Enabled,
			"directory":      cfg.Backup.Directory,
			"retention_days": cfg.Backup.RetentionDays,
			"interval":       backupInterval,
			"encrypt":        cfg.Backup.Encrypt,
		},
		"limits": map[string]any{
			"max_request_body_size": cfg.Limits.MaxRequestBodySize,
		},
		"security": map[string]any{
			"password_hash_algorithm": cfg.Security.PasswordHash.Algorithm,
			"max_login_attempts":      cfg.Security.Login.MaxAttempts,
			"lockout_duration":        dur(cfg.Security.Login.LockDuration),
		},
		"database": map[string]any{
			"driver":         cfg.Database.Driver,
			"path":           cfg.Database.Path,
			"journal_mode":   cfg.Database.JournalMode,
			"schema_version": schemaVersion,
		},
		"tls": map[string]any{
			"enabled":     cfg.TLS.Enabled,
			"cert_set":    strings.TrimSpace(cfg.TLS.CertFile) != "",
			"key_set":     strings.TrimSpace(cfg.TLS.KeyFile) != "",
			"min_version": cfg.TLS.MinVersion,
		},
	})
}
