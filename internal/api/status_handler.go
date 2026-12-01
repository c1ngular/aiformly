package api

import (
	"database/sql"
	"net/http"
	"os"
	"runtime"
	"time"

	"github.com/c1ngular/aiformly/internal/config"
	"github.com/c1ngular/aiformly/internal/db"
	"github.com/c1ngular/aiformly/internal/middleware"
	"github.com/c1ngular/aiformly/internal/sysstats"
	"github.com/c1ngular/aiformly/internal/version"
)

// Status 状态查看接口（systemadmin）：应用 + 系统两级只读快照。
// 设计原则见 docs/maintenance_design.md：读操作不审计；系统指标
// 尽力而为，取不到返回 null（前端显示 N/A），不伪造数值。
type Status struct {
	cfg     *config.Config
	handle  *sql.DB
	metrics *middleware.RequestMetrics
}

func NewStatus(cfg *config.Config, handle *sql.DB, metrics *middleware.RequestMetrics) *Status {
	return &Status{cfg: cfg, handle: handle, metrics: metrics}
}

// Stats GET /api/system/stats
func (h *Status) Stats(w http.ResponseWriter, r *http.Request) {
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)

	// ---- 应用：数据库 ----
	dbSize, walSize := fileSize(h.cfg.Database.Path), fileSize(h.cfg.Database.Path+"-wal")
	entriesCount := h.count(`SELECT COUNT(*) FROM entries`)
	auditCount := h.count(`SELECT COUNT(*) FROM audit_logs`)
	failedLogins24h := h.count(`
		SELECT COUNT(*) FROM audit_logs
		WHERE action = 'login_failed' AND created_at >= datetime('now', '-1 day')`)
	// 会话过期时间由 auth 包统一以 UTC RFC3339 字符串写入（形如
	// 2026-01-02T15:04:05Z），不能用 SQLite 的 datetime('now')（格式为
	// "YYYY-MM-DD HH:MM:SS"）直接比较：同日内 'T' > ' ' 会让当天早些
	// 时候已过期的会话仍被误判为活跃。strftime 产出与写入完全一致的
	// 格式，同格式字符串可安全做字典序比较（同 system_handler.Sessions
	// 的取参比较方式）。
	sessionsActive := h.count(`
		SELECT COUNT(*) FROM sessions
		WHERE expires_at > strftime('%Y-%m-%dT%H:%M:%SZ', 'now')
		  AND absolute_expires_at > strftime('%Y-%m-%dT%H:%M:%SZ', 'now')`)

	// ---- 应用：备份新鲜度（备份目录最新文件 mtime） ----
	var lastBackupAgeSec any
	if t, ok := newestBackupTime(h.cfg.Backup.Directory); ok {
		lastBackupAgeSec = int64(time.Since(t).Seconds())
	}

	// ---- 应用：流量计数 ----
	var last5xx any
	if t, path, ok := h.metrics.Last5xx(); ok {
		last5xx = map[string]any{"time": t.UTC().Format(time.RFC3339), "path": path}
	}

	// ---- 系统指标（尽力而为，null = 平台不支持） ----
	var disk, memory, load1, hostUptimeSec any
	if d, ok := sysstats.Disk(h.cfg.Database.Path); ok {
		disk = d
	}
	if m, ok := sysstats.MemoryInfo(); ok {
		memory = m
	}
	if v, ok := sysstats.Load(); ok {
		load1 = v
	}
	if v, ok := sysstats.Uptime(); ok {
		hostUptimeSec = v
	}

	schemaVersion := ""
	if v, err := db.SchemaVersion(h.handle); err == nil {
		schemaVersion = v
	}

	JSON(w, http.StatusOK, map[string]any{
		"app": map[string]any{
			"version":             version.Current(),
			"db_schema":           schemaVersion,
			"goos":                runtime.GOOS,
			"goarch":              runtime.GOARCH,
			"uptime_sec":          int64(time.Since(h.metrics.StartedAt()).Seconds()),
			"goroutines":          runtime.NumGoroutine(),
			"heap_alloc":          ms.HeapAlloc,
			"sys_alloc":           ms.Sys,
			"gc_count":            ms.NumGC,
			"requests_total":      h.metrics.Total.Load(),
			"status_4xx":          h.metrics.Status4xx.Load(),
			"status_5xx":          h.metrics.Status5xx.Load(),
			"last_5xx":            last5xx,
			"sessions_active":     sessionsActive,
			"failed_logins_24h":   failedLogins24h,
			"last_backup_age_sec": lastBackupAgeSec,
			"db_size":             dbSize,
			"wal_size":            walSize,
			"entries_count":       entriesCount,
			"audit_logs_count":    auditCount,
		},
		"system": map[string]any{
			"disk":            disk,
			"memory":          memory,
			"load1":           load1,
			"host_uptime_sec": hostUptimeSec,
		},
	})
}

// count 单值查询辅助：出错返回 -1（前端显示为 —，不阻塞整页）。
func (h *Status) count(query string) int {
	var n int
	if err := h.handle.QueryRow(query).Scan(&n); err != nil {
		return -1
	}
	return n
}

// fileSize 文件大小；不存在/出错返回 0。
func fileSize(path string) int64 {
	st, err := os.Stat(path)
	if err != nil {
		return 0
	}
	return st.Size()
}

// newestBackupTime 备份目录最新产物（backup-*）的修改时间。
func newestBackupTime(dir string) (time.Time, bool) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return time.Time{}, false
	}
	var newest time.Time
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		if info.ModTime().After(newest) {
			newest = info.ModTime()
		}
	}
	return newest, !newest.IsZero()
}
