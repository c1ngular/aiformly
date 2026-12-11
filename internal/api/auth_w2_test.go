package api

import (
	"database/sql"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/c1ngular/aiformly/internal/auth"
	"github.com/c1ngular/aiformly/internal/middleware"
)

// w2LoginRaw 直接以原始请求体调用 Auth.Login（用于坏 JSON 场景）。
func w2LoginRaw(a *Auth, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/api/auth/login", strings.NewReader(body))
	rec := httptest.NewRecorder()
	a.Login(rec, req)
	return rec
}

// TestW2AuthLoginBadRequests 入参校验：请求体非 JSON、缺用户名/缺密码 → 400
// （不写失败审计、不触发限流计数）。
func TestW2AuthLoginBadRequests(t *testing.T) {
	handle := newUAuthDB(t)
	a := newUAuth(t, handle)

	for _, c := range []struct {
		name string
		body string
		msg  string
	}{
		{"坏JSON", `{not-json`, "请求体格式错误"},
		{"缺用户名", `{"password":"Whatever123456"}`, "用户名和密码不能为空"},
		{"缺密码", `{"username":"alice"}`, "用户名和密码不能为空"},
		{"空用户名", `{"username":"","password":"Whatever123456"}`, "用户名和密码不能为空"},
		{"超大 JSON", `{"username":"alice","password":"` + strings.Repeat("x", 2<<20) + `"}`, "请求体超过上限"},
	} {
		rec := w2LoginRaw(a, c.body)
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), c.msg) {
			t.Errorf("%s: code=%d body=%s, want 400 含 %q", c.name, rec.Code, rec.Body.String(), c.msg)
		}
	}
	if n := getUCount(t, handle, `SELECT COUNT(*) FROM audit_logs WHERE action = 'login_failed'`); n != 0 {
		t.Errorf("入参错误不应写失败审计, got %d 行", n)
	}
}

// TestW2AuthLoginDisabledUser 停用账号登录：与密码错误同构的 401 通用文案
// （不泄漏「账号存在但被停用」），正确密码也不放行，不累计失败计数、不建会话。
func TestW2AuthLoginDisabledUser(t *testing.T) {
	handle := newUAuthDB(t)
	hash, err := auth.HashPassword("Disabled123456", newUConfig().Security.PasswordHash)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := handle.Exec(
		`INSERT INTO users (username, password_hash, display_name, role, status)
		 VALUES ('carol', ?, '小张', 'normal', 'disabled')`, hash); err != nil {
		t.Fatal(err)
	}
	a := newUAuth(t, handle)

	rec := newUALLogin(t, a, "carol", "Disabled123456")
	if rec.Code != http.StatusUnauthorized || !strings.Contains(rec.Body.String(), "用户名或密码错误") {
		t.Fatalf("停用账号应 401 通用文案，得到 %d: %s", rec.Code, rec.Body.String())
	}
	if n := getUCount(t, handle,
		`SELECT failed_login_attempts FROM users WHERE username = 'carol'`); n != 0 {
		t.Errorf("停用账号不应累计失败计数, got %d", n)
	}
	if n := getUCount(t, handle, `SELECT COUNT(*) FROM sessions`); n != 0 {
		t.Errorf("停用账号不应建立会话, got %d", n)
	}
}

// TestW2AuthLoginIPRateLimit IP 限流：窗口内达到失败上限后前置拦截，
// 第 4 次请求即使密码正确也 429（防跨账号密码喷洒）。
func TestW2AuthLoginIPRateLimit(t *testing.T) {
	handle := newUAuthDB(t)
	cfg := newUConfig()
	cfg.Security.Login.RateLimit = 3
	cfg.Security.Login.RateLimitWindow = time.Minute
	a := NewAuth(cfg, handle, newMeManager(t, handle))

	// 3 次密码错误：仍为 401
	for i := 0; i < 3; i++ {
		rec := newUALLogin(t, a, "alice", "WrongPass123456")
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("第 %d 次失败应 401, got %d: %s", i+1, rec.Code, rec.Body.String())
		}
	}
	// 第 4 次：密码正确也被 IP 限流 429
	rec := newUALLogin(t, a, "alice", uAuthOldPassword)
	if rec.Code != http.StatusTooManyRequests || !strings.Contains(rec.Body.String(), "登录尝试过于频繁") {
		t.Fatalf("超限应 429，得到 %d: %s", rec.Code, rec.Body.String())
	}
	// 限流拦截发生在密码校验之前：不写失败审计
	if n := getUCount(t, handle, `SELECT COUNT(*) FROM audit_logs WHERE action = 'login_failed'`); n != 3 {
		t.Errorf("login_failed 审计条数 = %d, want 3（429 不写）", n)
	}
}

// TestW2AuthLoginAccountLockout 账号锁定：达到 max_attempts 后写 locked_until，
// 之后即便密码正确也 401（统一文案，不泄漏锁定状态）。
func TestW2AuthLoginAccountLockout(t *testing.T) {
	handle := newUAuthDB(t)
	cfg := newUConfig()
	cfg.Security.Login.MaxAttempts = 2
	a := NewAuth(cfg, handle, newMeManager(t, handle))

	for i := 0; i < 2; i++ {
		if rec := newUALLogin(t, a, "alice", "WrongPass123456"); rec.Code != http.StatusUnauthorized {
			t.Fatalf("第 %d 次失败应 401, got %d", i+1, rec.Code)
		}
	}
	var locked string
	if err := handle.QueryRow(`SELECT COALESCE(locked_until, '') FROM users WHERE id = 1`).
		Scan(&locked); err != nil || locked == "" {
		t.Fatalf("两次失败后应写 locked_until: %q/%v", locked, err)
	}
	// 锁定期间正确密码也被拒（文案与密码错误一致）
	rec := newUALLogin(t, a, "alice", uAuthOldPassword)
	if rec.Code != http.StatusUnauthorized || !strings.Contains(rec.Body.String(), "用户名或密码错误") {
		t.Fatalf("锁定期间登录应 401，得到 %d: %s", rec.Code, rec.Body.String())
	}
}

// TestW2AuthLoginLockExpiryResetsAttempts 锁定到期后清零失败计数：否则到期后
// 任意一次失败就立刻重新锁满一个周期，攻击者每个周期试一次即可永久锁死账号。
func TestW2AuthLoginLockExpiryResetsAttempts(t *testing.T) {
	handle := newUAuthDB(t)
	cfg := newUConfig()
	cfg.Security.Login.MaxAttempts = 2
	a := NewAuth(cfg, handle, newMeManager(t, handle))

	// 锁定已过期（过去时间），计数停在上限
	if _, err := handle.Exec(
		`UPDATE users SET failed_login_attempts = 2, locked_until = ? WHERE id = 1`,
		time.Now().UTC().Add(-time.Minute).Format(timeFormat)); err != nil {
		t.Fatal(err)
	}
	// 一次错误密码：计数应从 1 重新开始，且不再立即锁定
	rec := newUALLogin(t, a, "alice", "WrongPass123456")
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("到期后一次失败应 401, got %d: %s", rec.Code, rec.Body.String())
	}
	var attempts int
	var locked sql.NullString
	if err := handle.QueryRow(
		`SELECT failed_login_attempts, locked_until FROM users WHERE id = 1`).
		Scan(&attempts, &locked); err != nil {
		t.Fatal(err)
	}
	if attempts != 1 {
		t.Errorf("到期后计数应重置为 1, got %d", attempts)
	}
	if locked.Valid && locked.String != "" {
		t.Errorf("未达上限不应再次锁定, got %q", locked.String)
	}
	// 正确密码可正常登录
	if rec := newUALLogin(t, a, "alice", uAuthOldPassword); rec.Code != http.StatusOK {
		t.Fatalf("到期后正确密码应 200, got %d: %s", rec.Code, rec.Body.String())
	}
}

// TestW2AuthLoginUnknownUserThrottled 未知用户同样计入 IP 限流：否则枚举
// 不存在的用户名永不触发限流，可无限制探测。
func TestW2AuthLoginUnknownUserThrottled(t *testing.T) {
	handle := newUAuthDB(t)
	cfg := newUConfig()
	cfg.Security.Login.RateLimit = 2
	cfg.Security.Login.RateLimitWindow = time.Minute
	a := NewAuth(cfg, handle, newMeManager(t, handle))

	for i := 0; i < 2; i++ {
		rec := newUALLogin(t, a, "nobody-"+strconv.Itoa(i), "Whatever123456")
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("未知用户应 401, got %d: %s", rec.Code, rec.Body.String())
		}
	}
	// 第 3 次（哪怕换成正确账号）已被 IP 限流拦截
	rec := newUALLogin(t, a, "alice", uAuthOldPassword)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("未知用户探测应触发 IP 限流，得到 %d: %s", rec.Code, rec.Body.String())
	}
}

// TestW2AuthLoginCorruptLockedUntilFailClosed locked_until 非法值按锁定处理
// （fail-closed：该列只由登录流程以固定格式写入，出现脏数据即异常）。
func TestW2AuthLoginCorruptLockedUntilFailClosed(t *testing.T) {
	handle := newUAuthDB(t)
	if _, err := handle.Exec(`UPDATE users SET locked_until = 'not-a-timestamp' WHERE id = 1`); err != nil {
		t.Fatal(err)
	}
	a := newUAuth(t, handle)

	rec := newUALLogin(t, a, "alice", uAuthOldPassword)
	if rec.Code != http.StatusUnauthorized || !strings.Contains(rec.Body.String(), "用户名或密码错误") {
		t.Fatalf("脏锁定时间应按锁定拒绝，得到 %d: %s", rec.Code, rec.Body.String())
	}
}

// TestW2AuthPermissionsDegraded 权限快照降级：快照构建失败时 myPermissions
// 返回 nil（Login/Me 不内联 permissions，前端走兜底接口），MyPermissions 明确 500。
func TestW2AuthPermissionsDegraded(t *testing.T) {
	handle := newUAuthDB(t)
	pm := newMeManager(t, handle)
	a := NewAuth(newUConfig(), handle, pm)

	// 关闭底层库使 Snapshot 查询失败 → 走降级路径
	handle.Close()

	if s := a.myPermissions(middleware.RoleNormal); s != nil {
		t.Errorf("快照构建失败应返回 nil, got %+v", s)
	}

	// MyPermissions 兜底接口：构建失败明确 500
	alice := &middleware.User{ID: 1, Username: "alice", Role: middleware.RoleNormal}
	rec := getUAuthCall(t, a, "myperms", alice, "")
	if rec.Code != http.StatusInternalServerError || !strings.Contains(rec.Body.String(), "构建权限快照失败") {
		t.Fatalf("快照失败应 500，得到 %d: %s", rec.Code, rec.Body.String())
	}
}
