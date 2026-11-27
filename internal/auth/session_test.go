package auth

import (
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	_ "modernc.org/sqlite"
)

// newSessionDB 内存库 + sessions 表（结构同 migrations/0001_init.sql）。
// :memory: 每连接独立库，限制单连接避免建表不可见。
func newSessionDB(t *testing.T) *sql.DB {
	t.Helper()
	handle, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("打开内存库: %v", err)
	}
	handle.SetMaxOpenConns(1)
	t.Cleanup(func() { handle.Close() })
	if _, err := handle.Exec(`CREATE TABLE sessions (
		id                  TEXT PRIMARY KEY,
		user_id             INTEGER NOT NULL,
		created_at          TEXT NOT NULL DEFAULT (datetime('now')),
		last_seen_at        TEXT NOT NULL DEFAULT (datetime('now')),
		expires_at          TEXT NOT NULL,
		absolute_expires_at TEXT NOT NULL,
		ip                  TEXT NOT NULL DEFAULT '',
		user_agent          TEXT NOT NULL DEFAULT ''
	)`); err != nil {
		t.Fatalf("建表: %v", err)
	}
	return handle
}

// TestCreateGetSession 创建后按 token 可取回，取回的是哈希 id。
func TestCreateGetSession(t *testing.T) {
	handle := newSessionDB(t)
	token, err := CreateSession(handle, 42, "1.2.3.4", "ua", 30*time.Minute, time.Hour)
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	if strings.Contains(token, "/") || strings.Contains(token, "=") {
		t.Errorf("token 应为 base64url: %q", token)
	}
	s, err := GetSession(handle, token)
	if err != nil {
		t.Fatalf("GetSession: %v", err)
	}
	if s.UserID != 42 || s.IP != "1.2.3.4" || s.UserAgent != "ua" {
		t.Errorf("会话字段不符: %+v", s)
	}
	if s.ID != TokenHash(token) {
		t.Error("库中 id 应为 token 的哈希，而非明文")
	}
	if _, err := GetSession(handle, "not-a-real-token"); !errors.Is(err, ErrSessionNotFound) {
		t.Errorf("无效 token 应 ErrSessionNotFound, got %v", err)
	}
}

// TestGetSessionExpired 过期会话返回 ErrSessionExpired 且被立即删除。
// GetSession 按明文 token 的哈希查库，插入行 id 须为 TokenHash(token)。
func TestGetSessionExpired(t *testing.T) {
	handle := newSessionDB(t)
	past := time.Now().UTC().Add(-time.Hour).Format(timeFormat)
	future := time.Now().UTC().Add(time.Hour).Format(timeFormat)
	tokenHash := TokenHash("tok-exp")
	nowStr := time.Now().UTC().Format(timeFormat)
	if _, err := handle.Exec(`INSERT INTO sessions (id, user_id, created_at, last_seen_at,
		expires_at, absolute_expires_at) VALUES (?, 1, ?, ?, ?, ?)`,
		tokenHash, nowStr, nowStr, past, future); err != nil {
		t.Fatalf("插入过期会话: %v", err)
	}
	if _, err := GetSession(handle, "tok-exp"); !errors.Is(err, ErrSessionExpired) {
		t.Fatalf("过期会话应 ErrSessionExpired, got %v", err)
	}
	var n int
	if err := handle.QueryRow(`SELECT COUNT(*) FROM sessions`).Scan(&n); err != nil || n != 0 {
		t.Errorf("过期会话应被删除, n=%d err=%v", n, err)
	}
}

// TestTouchSession 滑动续期不超过绝对过期上限。
func TestTouchSession(t *testing.T) {
	handle := newSessionDB(t)
	token, _ := CreateSession(handle, 1, "", "", 30*time.Minute, time.Hour)
	s, err := GetSession(handle, token)
	if err != nil {
		t.Fatalf("GetSession: %v", err)
	}
	// 请求续期 5h，但绝对上限 1h → 截断到绝对过期
	if err := TouchSession(handle, s, 5*time.Hour); err != nil {
		t.Fatalf("TouchSession: %v", err)
	}
	if !s.ExpiresAt.Equal(s.AbsoluteExpiresAt) {
		t.Errorf("续期应被绝对上限截断: expires=%v absolute=%v", s.ExpiresAt, s.AbsoluteExpiresAt)
	}
	// 常规续期：绝对上限内按 sliding 推进
	token2, _ := CreateSession(handle, 2, "", "", 30*time.Minute, 10*time.Hour)
	s2, _ := GetSession(handle, token2)
	before := s2.ExpiresAt
	if err := TouchSession(handle, s2, 30*time.Minute); err != nil {
		t.Fatalf("TouchSession: %v", err)
	}
	if !s2.ExpiresAt.After(before) {
		t.Error("常规续期应推进过期时间")
	}
}

// TestDeleteAndCleanup 按 id/用户删除与过期清理。
func TestDeleteAndCleanup(t *testing.T) {
	handle := newSessionDB(t)
	now := time.Now().UTC()
	future := now.Add(time.Hour).Format(timeFormat)
	past := now.Add(-time.Hour).Format(timeFormat)
	_, _ = handle.Exec(`INSERT INTO sessions (id, user_id, expires_at, absolute_expires_at)
		VALUES ('a', 1, ?, ?), ('b', 1, ?, ?), ('c', 2, ?, ?)`,
		future, future, past, future, future, past)

	// 按 id 删除
	if err := DeleteSessionByID(handle, "a"); err != nil {
		t.Fatalf("DeleteSessionByID: %v", err)
	}
	// 清理全部过期（b 的滑动过期、c 的绝对过期）
	if err := CleanupSessions(handle); err != nil {
		t.Fatalf("CleanupSessions: %v", err)
	}
	var n int
	if err := handle.QueryRow(`SELECT COUNT(*) FROM sessions`).Scan(&n); err != nil || n != 0 {
		t.Errorf("清理后应无剩余会话, n=%d err=%v", n, err)
	}

	// 按用户删除（强制下线）
	_, _ = handle.Exec(`INSERT INTO sessions (id, user_id, expires_at, absolute_expires_at)
		VALUES ('x', 7, ?, ?), ('y', 7, ?, ?), ('z', 8, ?, ?)`,
		future, future, future, future, future, future)
	if err := DeleteSessionsByUser(handle, 7); err != nil {
		t.Fatalf("DeleteSessionsByUser: %v", err)
	}
	if err := handle.QueryRow(`SELECT COUNT(*) FROM sessions WHERE user_id = 7`).Scan(&n); err != nil || n != 0 {
		t.Errorf("用户 7 的会话应全部删除, n=%d", n)
	}
	if err := handle.QueryRow(`SELECT COUNT(*) FROM sessions WHERE user_id = 8`).Scan(&n); err != nil || n != 1 {
		t.Errorf("用户 8 的会话不应被波及, n=%d", n)
	}
}
