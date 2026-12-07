package api

import (
	"net/http"
	"testing"

	"github.com/c1ngular/aiformly/internal/auth"
	"github.com/c1ngular/aiformly/internal/config"
	"github.com/c1ngular/aiformly/internal/middleware"
)

// TestUAuthChangeMyPasswordGuards 本人改密的守卫分支：未登录 401、坏 JSON 400。
func TestUAuthChangeMyPasswordGuards(t *testing.T) {
	handle := newUAuthDB(t)
	a := newUAuth(t, handle)

	// 未登录（context 无用户）→ 401
	rec := getUAuthCall(t, a, "changepw", nil,
		`{"old_password":"OldPass123456","new_password":"NewPass123456789"}`)
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("未登录: code=%d, want 401", rec.Code)
	}
	// 坏 JSON → 400
	rec = getUAuthCall(t, a, "changepw", &middleware.User{ID: 1, Role: middleware.RoleNormal}, `{`)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("坏 JSON: code=%d, want 400", rec.Code)
	}
	// 密码未变：哈希仍为原密码
	var hash string
	if err := handle.QueryRow(`SELECT password_hash FROM users WHERE id = 1`).Scan(&hash); err != nil {
		t.Fatalf("读哈希: %v", err)
	}
	if ok, err := auth.VerifyPassword(uAuthOldPassword, hash); err != nil || !ok {
		t.Errorf("守卫分支不应改动密码: ok=%v err=%v", ok, err)
	}
}

// TestUAuthChangeMyPasswordWithoutSession 无会话上下文（仅注入用户，如内部调用
// 或测试直接构造）：改密成功，但会话清理分支整体跳过——本人所有既有会话保留。
func TestUAuthChangeMyPasswordWithoutSession(t *testing.T) {
	cfg := newUConfig()
	handle := newUAuthDB(t)
	a := newUAuth(t, handle)

	// 两个既有会话（当前请求不带会话）
	for range []int{0, 1} {
		if _, err := auth.CreateSession(handle, 1, "127.0.0.1:1000", "ua",
			cfg.Security.Session.Timeout, cfg.Security.Session.AbsoluteTimeout); err != nil {
			t.Fatalf("创建会话: %v", err)
		}
	}

	rec := getUAuthCall(t, a, "changepw",
		&middleware.User{ID: 1, Role: middleware.RoleNormal},
		`{"old_password":"OldPass123456","new_password":"NewPass123456789"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("改密应 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if n := getUCount(t, handle, `SELECT COUNT(*) FROM sessions WHERE user_id = 1`); n != 2 {
		t.Errorf("无会话上下文不应踢任何会话: 会话数 = %d, want 2", n)
	}
	var hash string
	if err := handle.QueryRow(`SELECT password_hash FROM users WHERE id = 1`).Scan(&hash); err != nil {
		t.Fatalf("读哈希: %v", err)
	}
	if ok, err := auth.VerifyPassword("NewPass123456789", hash); err != nil || !ok {
		t.Errorf("新密码应生效: ok=%v err=%v", ok, err)
	}
}

// TestUAuthChangeMyPasswordNoAudit 审计关闭时改密成功不写 me:change_password 审计。
func TestUAuthChangeMyPasswordNoAudit(t *testing.T) {
	handle := newUAuthDB(t)
	cfg := newUConfig()
	cfg.Audit = config.AuditConfig{}
	a := NewAuth(cfg, handle, newMeManager(t, handle))

	rec := getUAuthCall(t, a, "changepw",
		&middleware.User{ID: 1, Role: middleware.RoleNormal},
		`{"old_password":"OldPass123456","new_password":"NewPass123456789"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("改密应 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if n := getUCount(t, handle,
		`SELECT COUNT(*) FROM audit_logs WHERE action = 'me:change_password'`); n != 0 {
		t.Errorf("审计关闭不应写 me:change_password, got %d 行", n)
	}
}

// TestUAuthChangeMyPasswordUserMissing 用户被并发删除（context 里的 id 查不到行）：
// 诚实返回 500 而非崩溃。
func TestUAuthChangeMyPasswordUserMissing(t *testing.T) {
	handle := newUAuthDB(t)
	a := newUAuth(t, handle)

	rec := getUAuthCall(t, a, "changepw",
		&middleware.User{ID: 99, Role: middleware.RoleNormal},
		`{"old_password":"OldPass123456","new_password":"NewPass123456789"}`)
	if rec.Code != http.StatusInternalServerError {
		t.Errorf("用户不存在应 500, got %d: %s", rec.Code, rec.Body.String())
	}
}
