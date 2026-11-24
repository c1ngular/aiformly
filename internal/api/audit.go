package api

import (
	"database/sql"
	"log"
)

// WriteAudit 写入一条审计记录，失败只记运行日志、不影响业务请求。
func WriteAudit(handle *sql.DB, userID int64, username, action, objectType, objectID, detail, ip, userAgent string) {
	var uid any
	if userID > 0 {
		uid = userID
	}
	_, err := handle.Exec(`
		INSERT INTO audit_logs (user_id, username, action, object_type, object_id, detail, ip, user_agent)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		uid, username, action, objectType, objectID, detail, ip, userAgent)
	if err != nil {
		log.Printf("写入审计日志失败: %v", err)
	}
}
