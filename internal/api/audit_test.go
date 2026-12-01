package api

import (
	"database/sql"
	"testing"

	"github.com/c1ngular/aiformly/internal/db"
	"github.com/c1ngular/aiformly/migrations"

	_ "modernc.org/sqlite"
)

// newUAuditDB 建内存库（全量迁移，含 audit_logs 表），并预置审计行外键引用的用户。
func newUAuditDB(t *testing.T) *sql.DB {
	t.Helper()
	handle, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("打开内存库: %v", err)
	}
	t.Cleanup(func() { handle.Close() })
	if err := db.Migrate(handle, migrations.FS); err != nil {
		t.Fatalf("全量迁移: %v", err)
	}
	if _, err := handle.Exec(
		`INSERT INTO users (id, username, password_hash, display_name, role) VALUES
			(7, 'ops', 'x', '运营管理员', 'admin')`); err != nil {
		t.Fatalf("预置用户: %v", err)
	}
	return handle
}

// TestUWriteAuditPersistFields WriteAudit 落库：全部字段按入参写入。
func TestUWriteAuditPersistFields(t *testing.T) {
	handle := newUAuditDB(t)

	WriteAudit(handle, 7, "ops", "user:create", "user", "9", "role=normal", "1.2.3.4", "ua/1.0")

	var (
		userID     int64
		username   string
		action     string
		objectType string
		objectID   string
		detail     string
		ip         string
		userAgent  string
		createdAt  string
	)
	err := handle.QueryRow(`
		SELECT user_id, username, action, object_type, object_id, detail, ip, user_agent, created_at
		FROM audit_logs`).Scan(
		&userID, &username, &action, &objectType, &objectID, &detail, &ip, &userAgent, &createdAt)
	if err != nil {
		t.Fatalf("读取审计行: %v", err)
	}
	if userID != 7 || username != "ops" || action != "user:create" ||
		objectType != "user" || objectID != "9" || detail != "role=normal" ||
		ip != "1.2.3.4" || userAgent != "ua/1.0" {
		t.Errorf("审计行 = (%d,%s,%s,%s,%s,%s,%s,%s)",
			userID, username, action, objectType, objectID, detail, ip, userAgent)
	}
	if createdAt == "" {
		t.Error("created_at 应有缺省值")
	}
}

// TestUWriteAuditAnonymousUser 匿名操作（userID<=0）：user_id 落 NULL 而非 0。
func TestUWriteAuditAnonymousUser(t *testing.T) {
	handle := newUAuditDB(t)

	WriteAudit(handle, 0, "guest", "login_failed", "", "", "", "2.2.2.2", "ua")

	var userID sql.NullInt64
	var username, action string
	err := handle.QueryRow(
		`SELECT user_id, username, action FROM audit_logs`).
		Scan(&userID, &username, &action)
	if err != nil {
		t.Fatalf("读取审计行: %v", err)
	}
	if userID.Valid {
		t.Errorf("user_id = %d, want NULL（匿名不关联用户）", userID.Int64)
	}
	if username != "guest" || action != "login_failed" {
		t.Errorf("username/action = %s/%s, want guest/login_failed", username, action)
	}
	// 负数 ID 同样按匿名处理
	WriteAudit(handle, -1, "anon", "login_failed", "", "", "", "", "")
	if n := getUCount(t, handle, `SELECT COUNT(*) FROM audit_logs WHERE user_id IS NULL`); n != 2 {
		t.Errorf("NULL user_id 行数 = %d, want 2", n)
	}
}
