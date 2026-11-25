package api

import (
	"database/sql"
	"net/http"

	"gitea.f.lijiang.cn/ushow/dutymgr/internal/config"
)

// AuditLogs 审计日志查询接口（只读，管理员专用）。
type AuditLogs struct {
	cfg    *config.Config
	handle *sql.DB
}

func NewAuditLogs(cfg *config.Config, handle *sql.DB) *AuditLogs {
	return &AuditLogs{cfg: cfg, handle: handle}
}

// List GET /api/audit-logs?page&page_size&start&end&username&action&object_type
// 时间为 UTC 字符串（start 闭区间、end 闭区间，精确到秒）。
func (h *AuditLogs) List(w http.ResponseWriter, r *http.Request) {
	page := queryInt(r, "page", 1)
	pageSize := queryInt(r, "page_size", 20)
	if page < 1 {
		page = 1
	}
	if pageSize < 1 || pageSize > 100 {
		pageSize = 20
	}

	where := []string{"1=1"}
	args := []any{}
	if v := r.URL.Query().Get("start"); v != "" {
		where = append(where, "created_at >= ?")
		args = append(args, v)
	}
	if v := r.URL.Query().Get("end"); v != "" {
		where = append(where, "created_at <= ?")
		args = append(args, v)
	}
	if v := r.URL.Query().Get("username"); v != "" {
		where = append(where, "username LIKE ? ESCAPE '\\'")
		args = append(args, "%"+likeEscape(v)+"%")
	}
	if v := r.URL.Query().Get("action"); v != "" {
		where = append(where, "action LIKE ? ESCAPE '\\'")
		args = append(args, "%"+likeEscape(v)+"%")
	}
	if v := r.URL.Query().Get("object_type"); v != "" {
		where = append(where, "object_type = ?")
		args = append(args, v)
	}
	whereSQL := "WHERE " + joinWhere(where)

	var total int
	if err := h.handle.QueryRow(
		`SELECT COUNT(*) FROM audit_logs `+whereSQL, args...).Scan(&total); err != nil {
		Error(w, http.StatusInternalServerError, "统计审计日志失败")
		return
	}

	listArgs := append([]any{}, args...)
	listArgs = append(listArgs, pageSize, (page-1)*pageSize)
	rows, err := h.handle.Query(`
		SELECT id, COALESCE(user_id, 0), username, action, object_type, object_id,
		       detail, ip, user_agent, created_at
		FROM audit_logs `+whereSQL+`
		ORDER BY id DESC LIMIT ? OFFSET ?`, listArgs...)
	if err != nil {
		Error(w, http.StatusInternalServerError, "查询审计日志失败")
		return
	}
	defer rows.Close()

	type auditRow struct {
		ID         int64  `json:"id"`
		UserID     int64  `json:"user_id"`
		Username   string `json:"username"`
		Action     string `json:"action"`
		ObjectType string `json:"object_type"`
		ObjectID   string `json:"object_id"`
		Detail     string `json:"detail"`
		IP         string `json:"ip"`
		UserAgent  string `json:"user_agent"`
		CreatedAt  string `json:"created_at"`
	}
	items := []auditRow{}
	for rows.Next() {
		var a auditRow
		if err := rows.Scan(&a.ID, &a.UserID, &a.Username, &a.Action, &a.ObjectType,
			&a.ObjectID, &a.Detail, &a.IP, &a.UserAgent, &a.CreatedAt); err != nil {
			Error(w, http.StatusInternalServerError, "读取审计日志失败")
			return
		}
		items = append(items, a)
	}
	if err := rows.Err(); err != nil {
		Error(w, http.StatusInternalServerError, "读取审计日志失败")
		return
	}
	JSON(w, http.StatusOK, map[string]any{
		"total": total, "page": page, "page_size": pageSize, "items": items,
	})
}

// joinWhere AND 连接 WHERE 条件（本文件内多表查询共用）。
func joinWhere(parts []string) string {
	out := ""
	for i, p := range parts {
		if i > 0 {
			out += " AND "
		}
		out += p
	}
	return out
}
