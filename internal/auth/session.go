package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"database/sql"
)

const timeFormat = time.RFC3339 // UTC 存储，同格式字符串可直接比较

var (
	ErrSessionNotFound = errors.New("会话不存在")
	ErrSessionExpired  = errors.New("会话已过期")
)

type Session struct {
	ID                string
	UserID            int64
	CreatedAt         time.Time
	LastSeenAt        time.Time
	ExpiresAt         time.Time
	AbsoluteExpiresAt time.Time
	IP                string
	UserAgent         string
}

// TokenHash 计算 session token 的存储用哈希（SHA-256 hex）。
func TokenHash(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func newToken() (token, tokenHash string, err error) {
	buf := make([]byte, 32)
	if _, err = rand.Read(buf); err != nil {
		return "", "", fmt.Errorf("生成会话令牌: %w", err)
	}
	token = base64.RawURLEncoding.EncodeToString(buf)
	return token, TokenHash(token), nil
}

// CreateSession 创建服务端会话，返回随 token（写入 Cookie 的值）。
func CreateSession(handle *sql.DB, userID int64, ip, userAgent string, sliding, absolute time.Duration) (string, error) {
	token, id, err := newToken()
	if err != nil {
		return "", err
	}
	now := time.Now().UTC()
	_, err = handle.Exec(`
		INSERT INTO sessions (id, user_id, created_at, last_seen_at,
		                      expires_at, absolute_expires_at, ip, user_agent)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		id, userID,
		now.Format(timeFormat), now.Format(timeFormat),
		now.Add(sliding).Format(timeFormat), now.Add(absolute).Format(timeFormat),
		ip, userAgent,
	)
	if err != nil {
		return "", fmt.Errorf("写入会话: %w", err)
	}
	return token, nil
}

// GetSession 按 token 读取会话；过期则删除并返回 ErrSessionExpired。
func GetSession(handle *sql.DB, token string) (*Session, error) {
	row := handle.QueryRow(`
		SELECT id, user_id, created_at, last_seen_at,
		       expires_at, absolute_expires_at, ip, user_agent
		FROM sessions WHERE id = ?`, TokenHash(token))

	var s Session
	var createdAt, lastSeenAt, expiresAt, absoluteExpiresAt string
	err := row.Scan(&s.ID, &s.UserID, &createdAt, &lastSeenAt,
		&expiresAt, &absoluteExpiresAt, &s.IP, &s.UserAgent)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrSessionNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("查询会话: %w", err)
	}
	if s.CreatedAt, err = time.Parse(timeFormat, createdAt); err != nil {
		return nil, err
	}
	if s.LastSeenAt, err = time.Parse(timeFormat, lastSeenAt); err != nil {
		return nil, err
	}
	if s.ExpiresAt, err = time.Parse(timeFormat, expiresAt); err != nil {
		return nil, err
	}
	if s.AbsoluteExpiresAt, err = time.Parse(timeFormat, absoluteExpiresAt); err != nil {
		return nil, err
	}

	now := time.Now().UTC()
	if now.After(s.AbsoluteExpiresAt) || now.After(s.ExpiresAt) {
		_ = DeleteSessionByID(handle, s.ID)
		return nil, ErrSessionExpired
	}
	return &s, nil
}

// TouchSession 滑动续期：expires_at = min(now + sliding, absolute_expires_at)。
func TouchSession(handle *sql.DB, s *Session, sliding time.Duration) error {
	now := time.Now().UTC()
	expires := now.Add(sliding)
	if expires.After(s.AbsoluteExpiresAt) {
		expires = s.AbsoluteExpiresAt
	}
	_, err := handle.Exec(`UPDATE sessions SET expires_at = ?, last_seen_at = ? WHERE id = ?`,
		expires.Format(timeFormat), now.Format(timeFormat), s.ID)
	if err != nil {
		return fmt.Errorf("续期会话: %w", err)
	}
	s.ExpiresAt = expires
	s.LastSeenAt = now
	return nil
}

// DeleteSessionByID 按 id 删除会话（登出/强制下线）。
func DeleteSessionByID(handle *sql.DB, id string) error {
	_, err := handle.Exec(`DELETE FROM sessions WHERE id = ?`, id)
	return err
}

// DeleteSessionsByUser 删除某用户的全部会话（停用/重置密码后强制下线）。
func DeleteSessionsByUser(handle *sql.DB, userID int64) error {
	_, err := handle.Exec(`DELETE FROM sessions WHERE user_id = ?`, userID)
	return err
}

// CleanupSessions 清理全部过期会话。
func CleanupSessions(handle *sql.DB) error {
	now := time.Now().UTC().Format(timeFormat)
	_, err := handle.Exec(`DELETE FROM sessions
		WHERE expires_at < ? OR absolute_expires_at < ?`, now, now)
	return err
}

// NewCSRFToken 生成 CSRF token（随机 32 字节 base64url）。
func NewCSRFToken() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("生成 CSRF token: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

// CSRFTokenEqual 常数时间比较两个 CSRF token。
func CSRFTokenEqual(a, b string) bool {
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}
