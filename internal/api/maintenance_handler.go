package api

import (
	"database/sql"
	"fmt"
	"net/http"
	"strings"

	"github.com/c1ngular/aiformly/internal/config"
	"github.com/c1ngular/aiformly/internal/search"
)

// Maintenance 系统维护动作（矩阵 system.admin，种子仅 systemadmin）：应用数据层的检查与修复。
// 统一规则（docs/maintenance_design.md §5）：参数服务端钳制 → 执行 →
// 随结果写审计；诊断类 GET 不审计。主机层维护（加密/日志上限/服务
// 重启）刻意不在此层——管必须各归其位。
type Maintenance struct {
	cfg    *config.Config
	handle *sql.DB
}

func NewMaintenance(cfg *config.Config, handle *sql.DB) *Maintenance {
	return &Maintenance{cfg: cfg, handle: handle}
}

// DBCheck GET /api/maintenance/db/check —— 完整性诊断（只读）：
// integrity_check + foreign_key_check + 库/WAL 大小 + 可回收页。
func (h *Maintenance) DBCheck(w http.ResponseWriter, r *http.Request) {
	var integrity []string
	rows, err := h.handle.Query(`PRAGMA integrity_check`)
	if err != nil {
		Error(w, http.StatusInternalServerError, "integrity_check 失败: "+err.Error())
		return
	}
	for rows.Next() {
		var s string
		if rows.Scan(&s) == nil {
			integrity = append(integrity, s)
		}
	}
	rows.Close()

	fkCount, fkIssues := 0, []string{}
	rows, err = h.handle.Query(`PRAGMA foreign_key_check`)
	if err == nil {
		for rows.Next() {
			var table, parent string
			var rowid, fkid int64
			if rows.Scan(&table, &rowid, &parent, &fkid) == nil {
				fkCount++
				if len(fkIssues) < 10 {
					fkIssues = append(fkIssues, fmt.Sprintf("%s#%d -> %s#%d (fk=%d)",
						table, rowid, parent, fkid, fkid))
				}
			}
		}
		rows.Close()
	}

	var pageCount, freelist, pageSize int64
	_ = h.handle.QueryRow(`PRAGMA page_count`).Scan(&pageCount)
	_ = h.handle.QueryRow(`PRAGMA freelist_count`).Scan(&freelist)
	_ = h.handle.QueryRow(`PRAGMA page_size`).Scan(&pageSize)

	healthy := len(integrity) == 1 && integrity[0] == "ok" && fkCount == 0
	JSON(w, http.StatusOK, map[string]any{
		"healthy":           healthy,
		"integrity":         integrity,
		"fk_violations":     fkCount,
		"fk_issues_sample":  fkIssues,
		"db_size":           fileSize(h.cfg.Database.Path),
		"wal_size":          fileSize(h.cfg.Database.Path + "-wal"),
		"reclaimable_bytes": freelist * pageSize,
	})
}

// WALCheckpoint POST /api/maintenance/db/wal-checkpoint —— 截断 WAL：
// 防止 -wal 文件持续膨胀；返回前后大小。
func (h *Maintenance) WALCheckpoint(w http.ResponseWriter, r *http.Request) {
	before := fileSize(h.cfg.Database.Path + "-wal")
	var busy, logFrames, checkpointed int64
	row := h.handle.QueryRow(`PRAGMA wal_checkpoint(TRUNCATE)`)
	if err := row.Scan(&busy, &logFrames, &checkpointed); err != nil {
		Error(w, http.StatusInternalServerError, "checkpoint 失败: "+err.Error())
		return
	}
	after := fileSize(h.cfg.Database.Path + "-wal")
	u := currentUser(r)
	if h.cfg.Audit.Enabled && h.cfg.Audit.RecordDataChanges {
		WriteAudit(h.handle, u.ID, u.Username, "system:wal_checkpoint", "system",
			"", fmt.Sprintf("busy=%d frames=%d checkpointed=%d before=%d after=%d",
				busy, logFrames, checkpointed, before, after), clientIP(r), r.UserAgent())
	}
	JSON(w, http.StatusOK, map[string]any{
		"busy": busy, "wal_size_before": before, "wal_size_after": after,
	})
}

// PurgeOrphanUploads POST /api/maintenance/uploads/purge-orphans —— 清扫
// 从未被记录引用的草稿上传（行 + 磁盘文件）。
// 年龄护栏：只候选 created_at 早于 N 小时（服务端钳制 [1,8760]，缺省 24）
// 的记录，避免删掉用户正打开的表单里未保存的附件。
func (h *Maintenance) PurgeOrphanUploads(w http.ResponseWriter, r *http.Request) {
	var body struct {
		OlderThanHours int `json:"older_than_hours"`
	}
	if err := Decode(r, &body); err != nil {
		Error(w, http.StatusBadRequest, err.Error())
		return
	}
	hours := clampInt(body.OlderThanHours, 1, 24*365, 24)

	rows, err := h.handle.Query(`
		SELECT id, stored_name, COALESCE(size, 0) FROM uploads
		WHERE created_at < datetime('now', ?)`,
		fmt.Sprintf("-%d hours", hours))
	if err != nil {
		Error(w, http.StatusInternalServerError, "读取上传记录失败")
		return
	}
	candidates := map[int64]bool{}
	for rows.Next() {
		// SELECT 了三列（id/stored_name/size），Scan 必须逐列传指针一一
		// 对应。此前只传两个参数且 name 漏取址，Scan 恒失败被静默忽略，
		// 候选集恒空、清理从未生效。stored_name 列为 NOT NULL，直接扫
		// string 安全（size 另有 COALESCE 兜底）。
		var id int64
		var name string
		var size int64
		if err := rows.Scan(&id, &name, &size); err != nil {
			// Scan 失败（列数/类型不符或 NULL 落入非空目标）：跳过该行，
			// 避免半读数据进入候选集。
			continue
		}
		candidates[id] = true
	}
	rows.Close()

	purged, reclaimed := purgeUploads(h.handle, h.cfg.Security.Upload.Dir, candidates)

	u := currentUser(r)
	if h.cfg.Audit.Enabled && h.cfg.Audit.RecordDataChanges {
		WriteAudit(h.handle, u.ID, u.Username, "upload:purge_orphans", "upload",
			"", fmt.Sprintf("hours=%d purged=%d reclaimed_bytes=%d", hours, purged, reclaimed),
			clientIP(r), r.UserAgent())
	}
	JSON(w, http.StatusOK, map[string]any{"purged": purged, "reclaimed_bytes": reclaimed})
}

// PurgeAuditLogs POST /api/maintenance/audit-logs/purge —— 按龄清理审计
// 日志（唯一无限增长的表）。钳制 [30, 36500] 天，缺省 365。
// 清理行先删，本次清理的审计行后写（晚于删除窗口，天然存活）。
func (h *Maintenance) PurgeAuditLogs(w http.ResponseWriter, r *http.Request) {
	var body struct {
		OlderThanDays int `json:"older_than_days"`
	}
	if err := Decode(r, &body); err != nil {
		Error(w, http.StatusBadRequest, err.Error())
		return
	}
	days := clampInt(body.OlderThanDays, 30, 36500, 365)

	res, err := h.handle.Exec(`
		DELETE FROM audit_logs WHERE created_at < datetime('now', ?)`,
		fmt.Sprintf("-%d days", days))
	if err != nil {
		Error(w, http.StatusInternalServerError, "清理审计日志失败: "+err.Error())
		return
	}
	purged, _ := res.RowsAffected()

	u := currentUser(r)
	if h.cfg.Audit.Enabled && h.cfg.Audit.RecordDataChanges {
		WriteAudit(h.handle, u.ID, u.Username, "system:audit_purge", "system",
			"", fmt.Sprintf("days=%d purged=%d", days, purged), clientIP(r), r.UserAgent())
	}
	JSON(w, http.StatusOK, map[string]any{"purged": purged})
}

// Vacuum POST /api/maintenance/db/vacuum —— 回收删除后的库文件空间。
// 执行末段需独占：并发写入时可能 busy，诚实返回 409 提示低峰重试。
func (h *Maintenance) Vacuum(w http.ResponseWriter, r *http.Request) {
	before := fileSize(h.cfg.Database.Path)
	if _, err := h.handle.Exec(`VACUUM`); err != nil {
		if isBusyError(err) {
			Error(w, http.StatusConflict, "数据库忙（有并发写入），请低峰重试")
			return
		}
		Error(w, http.StatusInternalServerError, "VACUUM 失败: "+err.Error())
		return
	}
	after := fileSize(h.cfg.Database.Path)
	u := currentUser(r)
	if h.cfg.Audit.Enabled && h.cfg.Audit.RecordDataChanges {
		WriteAudit(h.handle, u.ID, u.Username, "system:vacuum", "system",
			"", fmt.Sprintf("before=%d after=%d", before, after), clientIP(r), r.UserAgent())
	}
	JSON(w, http.StatusOK, map[string]any{"size_before": before, "size_after": after})
}

// RebuildSearch POST /api/maintenance/search/rebuild —— 全量重建全局搜索
// FTS 索引（docs/search_design.md §4）：定义变更的按类型刷新之外的整体兜底，
// 修复意外漂移（同步写入中断、历史遗留等）。返回重建的记录数。
func (h *Maintenance) RebuildSearch(w http.ResponseWriter, r *http.Request) {
	n, err := search.RebuildAll(h.handle)
	if err != nil {
		Error(w, http.StatusInternalServerError, "重建搜索索引失败: "+err.Error())
		return
	}
	u := currentUser(r)
	if h.cfg.Audit.Enabled && h.cfg.Audit.RecordDataChanges {
		WriteAudit(h.handle, u.ID, u.Username, "system:search_rebuild", "system",
			"", fmt.Sprintf("indexed=%d", n), clientIP(r), r.UserAgent())
	}
	JSON(w, http.StatusOK, map[string]any{"indexed": n})
}

// clampInt 参数钳制：v 越界或为 0（未提供）回退 def。
func clampInt(v, min, max, def int) int {
	if v == 0 {
		return def
	}
	if v < min {
		return min
	}
	if v > max {
		return max
	}
	return v
}

// isBusyError SQLITE_BUSY / SQLITE_LOCKED 判定（modernc 驱动错误文本）。
func isBusyError(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "database is locked") ||
		strings.Contains(msg, "database table is locked")
}
