package api

import (
	"database/sql"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/c1ngular/aiformly/internal/auth"
	"github.com/c1ngular/aiformly/internal/config"
	"github.com/c1ngular/aiformly/internal/middleware"
)

// newUALLogin 直接调用 Auth.Login 并返回响应记录器。
func newUALLogin(t *testing.T, a *Auth, username, password string) *httptest.ResponseRecorder {
	t.Helper()
	body := `{"username":"` + username + `","password":"` + password + `"}`
	req := httptest.NewRequest(http.MethodPost, "/api/auth/login", strings.NewReader(body))
	rec := httptest.NewRecorder()
	a.Login(rec, req)
	return rec
}

// TestUAuthLoginFailedAudit 登录失败审计（auditLoginFailed 全链路）：
// 未知用户名与已知用户密码错误各写一行 login_failed；成功登录不再写失败行。
func TestUAuthLoginFailedAudit(t *testing.T) {
	handle := newUAuthDB(t)
	a := newUAuth(t, handle) // newUConfig 审计全开（含 RecordFailedLogin）

	// 未知用户：401 且写审计行（user_id 为 NULL，username 落原文）
	rec := newUALLogin(t, a, "ghost", "Whatever123456")
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("未知用户应 401, got %d: %s", rec.Code, rec.Body.String())
	}
	var username string
	var uid sql.NullInt64
	if err := handle.QueryRow(
		`SELECT username, user_id FROM audit_logs WHERE action = 'login_failed' AND username = 'ghost'`).
		Scan(&username, &uid); err != nil {
		t.Fatalf("未知用户失败登录应写审计: %v", err)
	}
	if uid.Valid {
		t.Errorf("未知用户审计 user_id 应为 NULL, got %d", uid.Int64)
	}

	// 已知用户密码错误：401 且审计行关联用户 id、失败计数 +1
	rec = newUALLogin(t, a, "alice", "WrongPass123456")
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("密码错误应 401, got %d: %s", rec.Code, rec.Body.String())
	}
	if n := getUCount(t, handle, `SELECT COUNT(*) FROM audit_logs WHERE action = 'login_failed'`); n != 2 {
		t.Errorf("login_failed 审计条数 = %d, want 2", n)
	}
	var attempts int
	var failedUID int64
	if err := handle.QueryRow(
		`SELECT user_id FROM audit_logs WHERE action = 'login_failed' AND username = 'alice'`).
		Scan(&failedUID); err != nil {
		t.Fatalf("读失败审计: %v", err)
	}
	if failedUID != 1 {
		t.Errorf("失败审计 user_id = %d, want 1", failedUID)
	}
	if err := handle.QueryRow(
		`SELECT failed_login_attempts FROM users WHERE id = 1`).Scan(&attempts); err != nil || attempts != 1 {
		t.Errorf("失败计数 = %d/%v, want 1", attempts, err)
	}

	// 成功登录：不再写失败行，且写 login 成功审计
	rec = newUALLogin(t, a, "alice", uAuthOldPassword)
	if rec.Code != http.StatusOK {
		t.Fatalf("正确密码应 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if n := getUCount(t, handle, `SELECT COUNT(*) FROM audit_logs WHERE action = 'login_failed'`); n != 2 {
		t.Errorf("成功登录后 login_failed 审计条数应仍为 2, got %d", n)
	}
	if n := getUCount(t, handle, `SELECT COUNT(*) FROM audit_logs WHERE action = 'login'`); n != 1 {
		t.Errorf("login 审计条数 = %d, want 1", n)
	}
	// 成功后失败计数清零
	if err := handle.QueryRow(
		`SELECT failed_login_attempts FROM users WHERE id = 1`).Scan(&attempts); err != nil || attempts != 0 {
		t.Errorf("成功登录后失败计数 = %d/%v, want 0", attempts, err)
	}
}

// TestUAuthLoginFailedAuditDisabled 审计总开关关闭：失败登录不写任何审计行。
func TestUAuthLoginFailedAuditDisabled(t *testing.T) {
	handle := newUAuthDB(t)
	cfg := newUConfig()
	cfg.Audit = config.AuditConfig{}
	a := NewAuth(cfg, handle, newMeManager(t, handle))

	rec := newUALLogin(t, a, "alice", "WrongPass123456")
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("密码错误应 401, got %d: %s", rec.Code, rec.Body.String())
	}
	if n := getUCount(t, handle, `SELECT COUNT(*) FROM audit_logs WHERE action = 'login_failed'`); n != 0 {
		t.Errorf("审计关闭不应写 login_failed, got %d 行", n)
	}
}

// TestUAuthLoginFailedAuditRecordOff 总开关开启但 RecordFailedLogin 关闭：
// 失败登录同样不写审计行（该开关即 auditLoginFailed 的闸门）。
func TestUAuthLoginFailedAuditRecordOff(t *testing.T) {
	handle := newUAuthDB(t)
	cfg := newUConfig()
	cfg.Audit = config.AuditConfig{Enabled: true, RecordFailedLogin: false}
	a := NewAuth(cfg, handle, newMeManager(t, handle))

	// 未知用户与密码错误两条路径都不写
	if rec := newUALLogin(t, a, "ghost", "x"); rec.Code != http.StatusUnauthorized {
		t.Fatalf("未知用户应 401, got %d", rec.Code)
	}
	if rec := newUALLogin(t, a, "alice", "WrongPass123456"); rec.Code != http.StatusUnauthorized {
		t.Fatalf("密码错误应 401, got %d", rec.Code)
	}
	if n := getUCount(t, handle, `SELECT COUNT(*) FROM audit_logs WHERE action = 'login_failed'`); n != 0 {
		t.Errorf("RecordFailedLogin 关闭不应写 login_failed, got %d 行", n)
	}
}

// TestUAuthLoginSuccessCreatesSession 登录成功建立服务端会话（CreateSession 落库），
// 会话 Cookie 与 CSRF Cookie 均下发。
func TestUAuthLoginSuccessCreatesSession(t *testing.T) {
	handle := newUAuthDB(t)
	a := newUAuth(t, handle)
	cfg := newUConfig()

	rec := newUALLogin(t, a, "alice", uAuthOldPassword)
	if rec.Code != http.StatusOK {
		t.Fatalf("登录应 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if n := getUCount(t, handle, `SELECT COUNT(*) FROM sessions WHERE user_id = 1`); n != 1 {
		t.Fatalf("登录后服务端会话数 = %d, want 1", n)
	}
	cookies := rec.Result().Cookies()
	sess := getUAuthCookie(t, cookies, cfg.Security.Session.CookieName)
	if sess.Value == "" {
		t.Error("应下发会话 Cookie")
	}
	getUAuthCookie(t, cookies, cfg.Security.Session.CookieName+"_csrf")

	// 会话 Cookie 必须真实可用：经 Session 中间件校验为有效登录态
	req := httptest.NewRequest(http.MethodGet, "/api/auth/me", nil)
	req.Header.Set("Cookie", cfg.Security.Session.CookieName+"="+sess.Value)
	mw := middleware.Session(cfg, handle)(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if u := middleware.FromContextUser(r.Context()); u == nil || u.ID != 1 {
			t.Errorf("会话中间件应还原用户 1, got %+v", u)
		}
		rw.WriteHeader(http.StatusOK)
	}))
	w := httptest.NewRecorder()
	mw.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Errorf("登录会话经中间件应有效, got %d: %s", w.Code, w.Body.String())
	}
}

// TestUAuthLoginVerificationFailure 哈希校验出错（存量哈希损坏）同样走失败路径：
// 401、失败计数累加、写失败审计。
func TestUAuthLoginVerificationFailure(t *testing.T) {
	handle := newUAuthDB(t)
	a := newUAuth(t, handle)

	// ops 的 password_hash 为非法值 'x'：VerifyPassword 返回 err
	rec := newUALLogin(t, a, "ops", "Whatever123456")
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("哈希损坏应 401, got %d: %s", rec.Code, rec.Body.String())
	}
	if n := getUCount(t, handle,
		`SELECT COUNT(*) FROM audit_logs WHERE action = 'login_failed' AND username = 'ops'`); n != 1 {
		t.Errorf("ops 失败审计条数 = %d, want 1", n)
	}
	if ok, err := auth.VerifyPassword("Whatever123456", "x"); err == nil && ok {
		t.Error("前置校验：损坏哈希不应校验通过")
	}
}
