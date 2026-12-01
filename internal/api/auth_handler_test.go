package api

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/c1ngular/aiformly/internal/auth"
	"github.com/c1ngular/aiformly/internal/db"
	"github.com/c1ngular/aiformly/internal/middleware"
	"github.com/c1ngular/aiformly/migrations"

	_ "modernc.org/sqlite"
)

// uAuthOldPassword 预置用户 alice 的明文旧密码（满足 12 位策略）。
const uAuthOldPassword = "OldPass123456"

// newUAuthDB 建内存库并预置：1 alice 普通用户（真实旧密码哈希）、2 ops 运营管理员。
func newUAuthDB(t *testing.T) *sql.DB {
	t.Helper()
	handle, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("打开内存库: %v", err)
	}
	t.Cleanup(func() { handle.Close() })
	if err := db.Migrate(handle, migrations.FS); err != nil {
		t.Fatalf("全量迁移: %v", err)
	}
	hash, err := auth.HashPassword(uAuthOldPassword, newUConfig().Security.PasswordHash)
	if err != nil {
		t.Fatalf("生成密码哈希: %v", err)
	}
	if _, err := handle.Exec(`
		INSERT INTO users (id, username, password_hash, display_name, email, phone, role, status) VALUES
			(1, 'alice', ?, '阿花', 'alice@x.com', '13800000001', 'normal', 'active'),
			(2, 'ops',   'x', '运营管理员', '', '', 'admin', 'active')`, hash); err != nil {
		t.Fatalf("预置数据: %v", err)
	}
	return handle
}

// newUAuth 构造带权限矩阵的认证 handler（复用 me_handler_test.go 的既有 helper）。
func newUAuth(t *testing.T, handle *sql.DB) *Auth {
	t.Helper()
	return NewAuth(newUConfig(), handle, newMeManager(t, handle))
}

// getUAuthCall 直接调用 Auth handler 方法并返回响应记录器。
// verb: updateme/changepw/logout/me/myperms；u 为登录态（可空）；body 为 JSON 请求体。
func getUAuthCall(t *testing.T, a *Auth, verb string, u *middleware.User, body string) *httptest.ResponseRecorder {
	t.Helper()
	paths := map[string]struct {
		method string
		path   string
	}{
		"updateme": {"PUT", "/api/me"},
		"changepw": {"PUT", "/api/me/password"},
		"logout":   {"POST", "/api/auth/logout"},
		"me":       {"GET", "/api/auth/me"},
		"myperms":  {"GET", "/api/me/permissions"},
	}
	p, ok := paths[verb]
	if !ok {
		t.Fatalf("未知 verb: %s", verb)
	}
	var req *http.Request
	if body != "" {
		req = httptest.NewRequest(p.method, p.path, strings.NewReader(body))
	} else {
		req = httptest.NewRequest(p.method, p.path, nil)
	}
	if u != nil {
		req = req.WithContext(middleware.ContextWithUser(req.Context(), u))
	}
	rec := httptest.NewRecorder()
	switch verb {
	case "updateme":
		a.UpdateMe(rec, req)
	case "changepw":
		a.ChangeMyPassword(rec, req)
	case "logout":
		a.Logout(rec, req)
	case "me":
		a.Me(rec, req)
	case "myperms":
		a.MyPermissions(rec, req)
	}
	return rec
}

// getUAuthCookie 按名称查找响应 Cookie，缺失时 Fatal。
func getUAuthCookie(t *testing.T, cookies []*http.Cookie, name string) *http.Cookie {
	t.Helper()
	for _, c := range cookies {
		if c.Name == name {
			return c
		}
	}
	t.Fatalf("响应缺少 Cookie %s: %+v", name, cookies)
	return nil
}

// TestUAuthUpdateMe 本人修改个人信息：姓名去空白后落库、邮箱手机号更新。
func TestUAuthUpdateMe(t *testing.T) {
	handle := newUAuthDB(t)
	a := newUAuth(t, handle)
	alice := &middleware.User{ID: 1, Username: "alice", Role: middleware.RoleNormal}

	rec := getUAuthCall(t, a, "updateme", alice,
		`{"display_name":" 花新 ","email":"hua@x.com","phone":"13900000009"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("更新应 200，得到 %d: %s", rec.Code, rec.Body.String())
	}
	var row getUUsersRow
	err := handle.QueryRow(
		`SELECT username, display_name, email, phone FROM users WHERE id = 1`).
		Scan(&row.Username, &row.DisplayName, &row.Email, &row.Phone)
	if err != nil {
		t.Fatalf("读取用户: %v", err)
	}
	if row.DisplayName != "花新" {
		t.Errorf("姓名 = %q, want 花新（去首尾空白）", row.DisplayName)
	}
	if row.Email != "hua@x.com" || row.Phone != "13900000009" {
		t.Errorf("邮箱/手机号 = %s/%s, want hua@x.com/13900000009", row.Email, row.Phone)
	}
	if n := getUCount(t, handle, `SELECT COUNT(*) FROM audit_logs WHERE action = 'me:update'`); n != 1 {
		t.Errorf("me:update 审计条数 = %d, want 1", n)
	}
}

// TestUAuthUpdateMeValidation 修改个人信息校验：未登录 401、姓名必填、手机号/邮箱格式。
func TestUAuthUpdateMeValidation(t *testing.T) {
	handle := newUAuthDB(t)
	a := newUAuth(t, handle)
	alice := &middleware.User{ID: 1, Username: "alice", Role: middleware.RoleNormal}

	rec := getUAuthCall(t, a, "updateme", nil, `{"display_name":"甲","phone":"13800000001"}`)
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("未登录: code=%d, want 401", rec.Code)
	}
	cases := []struct {
		name string
		body string
		msg  string
	}{
		{"姓名空白", `{"display_name":"   ","phone":"13800000001"}`, "请填写姓名"},
		{"坏手机号", `{"display_name":"甲","phone":"12345"}`, "手机号格式不正确"},
		{"坏邮箱", `{"display_name":"甲","phone":"13800000001","email":"a b@x.com"}`, "邮箱格式不正确"},
	}
	for _, c := range cases {
		rec := getUAuthCall(t, a, "updateme", alice, c.body)
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), c.msg) {
			t.Errorf("%s: code=%d body=%s, want 400 含 %q", c.name, rec.Code, rec.Body.String(), c.msg)
		}
	}
}

// TestUAuthChangeMyPasswordWrongOld 旧密码错误：拒绝且原密码仍有效。
func TestUAuthChangeMyPasswordWrongOld(t *testing.T) {
	handle := newUAuthDB(t)
	a := newUAuth(t, handle)
	alice := &middleware.User{ID: 1, Username: "alice", Role: middleware.RoleNormal}

	rec := getUAuthCall(t, a, "changepw", alice,
		`{"old_password":"WrongPass12345","new_password":"NewPass123456789"}`)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "旧密码错误") {
		t.Fatalf("旧密码错误: code=%d body=%s, want 400", rec.Code, rec.Body.String())
	}
	var hash string
	if err := handle.QueryRow(`SELECT password_hash FROM users WHERE id = 1`).Scan(&hash); err != nil {
		t.Fatalf("读取哈希: %v", err)
	}
	if ok, err := auth.VerifyPassword(uAuthOldPassword, hash); err != nil || !ok {
		t.Errorf("原密码哈希不应被改动: ok=%v err=%v", ok, err)
	}
}

// TestUAuthChangeMyPasswordShortNew 新密码不满足 12 位策略：先于旧密码校验被拒。
func TestUAuthChangeMyPasswordShortNew(t *testing.T) {
	handle := newUAuthDB(t)
	a := newUAuth(t, handle)
	alice := &middleware.User{ID: 1, Username: "alice", Role: middleware.RoleNormal}

	rec := getUAuthCall(t, a, "changepw", alice,
		`{"old_password":"OldPass123456","new_password":"short12pass"}`)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "密码长度至少 12 位") {
		t.Errorf("新密码过短: code=%d body=%s, want 400", rec.Code, rec.Body.String())
	}
}

// TestUAuthChangeMyPasswordSuccess 修改成功：新哈希生效、旧密码失效、审计落库。
func TestUAuthChangeMyPasswordSuccess(t *testing.T) {
	handle := newUAuthDB(t)
	a := newUAuth(t, handle)
	alice := &middleware.User{ID: 1, Username: "alice", Role: middleware.RoleNormal}

	rec := getUAuthCall(t, a, "changepw", alice,
		`{"old_password":"OldPass123456","new_password":"NewPass123456789"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("修改密码应 200，得到 %d: %s", rec.Code, rec.Body.String())
	}
	var hash string
	if err := handle.QueryRow(`SELECT password_hash FROM users WHERE id = 1`).Scan(&hash); err != nil {
		t.Fatalf("读取哈希: %v", err)
	}
	if ok, err := auth.VerifyPassword("NewPass123456789", hash); err != nil || !ok {
		t.Errorf("新密码应可校验: ok=%v err=%v", ok, err)
	}
	if ok, _ := auth.VerifyPassword(uAuthOldPassword, hash); ok {
		t.Error("旧密码应失效")
	}
	if n := getUCount(t, handle, `SELECT COUNT(*) FROM audit_logs WHERE action = 'me:change_password'`); n != 1 {
		t.Errorf("me:change_password 审计条数 = %d, want 1", n)
	}
}

// TestUAuthChangeMyPasswordKillsOtherSessions 自改密成功后失效本人其他会话、
// 保留当前发起请求的会话：旧会话 Cookie 401、当前会话 Cookie 仍 200。
func TestUAuthChangeMyPasswordKillsOtherSessions(t *testing.T) {
	cfg := newUConfig()
	handle := newUAuthDB(t)
	a := newUAuth(t, handle)

	// 两个会话：curToken 为发起改密请求的当前会话，oldToken 为其他设备会话
	curToken, err := auth.CreateSession(handle, 1, "127.0.0.1:1000", "ua-cur",
		cfg.Security.Session.Timeout, cfg.Security.Session.AbsoluteTimeout)
	if err != nil {
		t.Fatalf("创建当前会话: %v", err)
	}
	oldToken, err := auth.CreateSession(handle, 1, "127.0.0.1:2000", "ua-old",
		cfg.Security.Session.Timeout, cfg.Security.Session.AbsoluteTimeout)
	if err != nil {
		t.Fatalf("创建其他会话: %v", err)
	}

	// 经真实 Session 中间件构造登录态（用户 + 当前会话均注入 context）
	req := httptest.NewRequest(http.MethodPut, "/api/me/password",
		strings.NewReader(`{"old_password":"OldPass123456","new_password":"NewPass123456789"}`))
	req.Header.Set("Cookie", cfg.Security.Session.CookieName+"="+curToken)
	h := middleware.Session(cfg, handle)(http.HandlerFunc(a.ChangeMyPassword))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("改密应 200，得到 %d: %s", rec.Code, rec.Body.String())
	}

	// 经会话中间件验证：旧会话已删除 → 401；当前会话保留 → 200
	call := func(token string) int {
		r := httptest.NewRequest(http.MethodGet, "/api/auth/me", nil)
		r.Header.Set("Cookie", cfg.Security.Session.CookieName+"="+token)
		w := httptest.NewRecorder()
		middleware.Session(cfg, handle)(http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
			rw.WriteHeader(http.StatusOK)
		})).ServeHTTP(w, r)
		return w.Code
	}
	if code := call(oldToken); code != http.StatusUnauthorized {
		t.Errorf("改密后旧会话请求 = %d, want 401", code)
	}
	if code := call(curToken); code != http.StatusOK {
		t.Errorf("改密后当前会话请求 = %d, want 200", code)
	}
	if n := getUCount(t, handle, `SELECT COUNT(*) FROM sessions WHERE user_id = 1`); n != 1 {
		t.Errorf("改密后会话数 = %d, want 1（仅保留当前会话）", n)
	}
}

// TestUAuthMe 个人信息查询：未登录 401；登录返回全字段 + 权限快照。
func TestUAuthMe(t *testing.T) {
	handle := newUAuthDB(t)
	a := newUAuth(t, handle)
	alice := &middleware.User{ID: 1, Username: "alice", Role: middleware.RoleNormal}

	rec := getUAuthCall(t, a, "me", nil, "")
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("未登录: code=%d, want 401", rec.Code)
	}

	rec = getUAuthCall(t, a, "me", alice, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("Me 应 200，得到 %d: %s", rec.Code, rec.Body.String())
	}
	var resp struct {
		ID          int64  `json:"id"`
		Username    string `json:"username"`
		DisplayName string `json:"display_name"`
		Email       string `json:"email"`
		Phone       string `json:"phone"`
		Role        string `json:"role"`
		Status      string `json:"status"`
		Permissions *struct {
			Modules map[string]any `json:"modules"`
		} `json:"permissions"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("解析响应: %v", err)
	}
	if resp.ID != 1 || resp.Username != "alice" || resp.DisplayName != "阿花" ||
		resp.Email != "alice@x.com" || resp.Phone != "13800000001" ||
		resp.Role != middleware.RoleNormal || resp.Status != "active" {
		t.Errorf("个人信息 = %+v", resp)
	}
	if resp.Permissions == nil {
		t.Fatal("Me 响应应内联权限快照")
	}
	entries, ok := resp.Permissions.Modules["entries"].(map[string]any)
	if !ok || entries["view"] != "all" {
		t.Errorf("entries 快照 = %v, want view=all（种子缺省）", resp.Permissions.Modules["entries"])
	}
}

// TestUAuthMyPermissions 权限快照兜底接口：未登录 401；normal/users 角色差异。
func TestUAuthMyPermissions(t *testing.T) {
	handle := newUAuthDB(t)
	a := newUAuth(t, handle)

	rec := getUAuthCall(t, a, "myperms", nil, "")
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("未登录: code=%d, want 401", rec.Code)
	}

	// 普通用户：users 模块全 deny
	rec = getUAuthCall(t, a, "myperms", &middleware.User{ID: 1, Role: middleware.RoleNormal}, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("MyPermissions 应 200，得到 %d: %s", rec.Code, rec.Body.String())
	}
	var resp struct {
		Modules map[string]any `json:"modules"`
		Types   map[string]any `json:"types"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("解析响应: %v", err)
	}
	users, ok := resp.Modules["users"].(map[string]any)
	if !ok || users["view"] != "deny" || users["admin"] != "deny" {
		t.Errorf("normal users 快照 = %v, want view/admin 均 deny", resp.Modules["users"])
	}

	// 运营管理员：users 模块全 allow（种子缺省）
	rec = getUAuthCall(t, a, "myperms", &middleware.User{ID: 2, Role: middleware.RoleAdmin}, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("MyPermissions 应 200，得到 %d: %s", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("解析响应: %v", err)
	}
	users, ok = resp.Modules["users"].(map[string]any)
	if !ok || users["view"] != "allow" || users["admin"] != "allow" {
		t.Errorf("admin users 快照 = %v, want view/admin 均 allow", resp.Modules["users"])
	}
}

// TestUAuthLogoutWithSession 携带有效会话登出：会话删除、Cookie 清除、审计落库。
func TestUAuthLogoutWithSession(t *testing.T) {
	cfg := newUConfig()
	handle := newUAuthDB(t)
	a := newUAuth(t, handle)

	token, err := auth.CreateSession(handle, 1, "127.0.0.1:1000", "ua-test",
		cfg.Security.Session.Timeout, cfg.Security.Session.AbsoluteTimeout)
	if err != nil {
		t.Fatalf("创建会话: %v", err)
	}
	// 经真实 Session 中间件构造登录态（用户 + 会话均注入 context）
	req := httptest.NewRequest(http.MethodPost, "/api/auth/logout", nil)
	req.Header.Set("Cookie", cfg.Security.Session.CookieName+"="+token)
	h := middleware.Session(cfg, handle)(http.HandlerFunc(a.Logout))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("登出应 200，得到 %d: %s", rec.Code, rec.Body.String())
	}
	if n := getUCount(t, handle, `SELECT COUNT(*) FROM sessions WHERE user_id = 1`); n != 0 {
		t.Errorf("登出后服务端会话数 = %d, want 0", n)
	}
	cookies := rec.Result().Cookies()
	sessCookie := getUAuthCookie(t, cookies, cfg.Security.Session.CookieName)
	if sessCookie.Value != "" || sessCookie.MaxAge != -1 {
		t.Errorf("会话 Cookie = %+v, want 清除（MaxAge=-1）", sessCookie)
	}
	csrfCookie := getUAuthCookie(t, cookies, cfg.Security.Session.CookieName+"_csrf")
	if csrfCookie.Value != "" || csrfCookie.MaxAge != -1 {
		t.Errorf("CSRF Cookie = %+v, want 清除（MaxAge=-1）", csrfCookie)
	}
	if n := getUCount(t, handle, `SELECT COUNT(*) FROM audit_logs WHERE action = 'logout'`); n != 1 {
		t.Errorf("logout 审计条数 = %d, want 1", n)
	}
}

// TestUAuthLogoutWithoutSession 无会话上下文直接登出：仍 200 并清除 Cookie、不写登出审计。
func TestUAuthLogoutWithoutSession(t *testing.T) {
	handle := newUAuthDB(t)
	a := newUAuth(t, handle)

	rec := getUAuthCall(t, a, "logout", nil, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("登出应 200，得到 %d: %s", rec.Code, rec.Body.String())
	}
	cookies := rec.Result().Cookies()
	if len(cookies) != 2 {
		t.Fatalf("清除 Cookie 数 = %d, want 2", len(cookies))
	}
	for _, c := range cookies {
		if c.MaxAge != -1 || c.Value != "" {
			t.Errorf("Cookie %s = %+v, want 清除", c.Name, c)
		}
	}
	if n := getUCount(t, handle, `SELECT COUNT(*) FROM audit_logs WHERE action = 'logout'`); n != 0 {
		t.Errorf("无登录态不应写登出审计: %d", n)
	}
}

// TestUParseSameSite Cookie SameSite 字符串解析。
func TestUParseSameSite(t *testing.T) {
	cases := []struct {
		in   string
		want http.SameSite
	}{
		{"Strict", http.SameSiteStrictMode},
		{"Lax", http.SameSiteLaxMode},
		{"None", http.SameSiteNoneMode},
		{"", http.SameSiteDefaultMode},
		{"Bogus", http.SameSiteDefaultMode},
	}
	for _, c := range cases {
		if got := parseSameSite(c.in); got != c.want {
			t.Errorf("parseSameSite(%q) = %v, want %v", c.in, got, c.want)
		}
	}
}

// TestUClientIP 客户端 IP 提取：去端口；无端口时原样返回。
func TestUClientIP(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/", nil) // RemoteAddr 缺省 192.0.2.1:1234
	if got := clientIP(req); got != "192.0.2.1" {
		t.Errorf("clientIP = %q, want 192.0.2.1", got)
	}
	req = httptest.NewRequest(http.MethodGet, "/", nil)
	req.RemoteAddr = "10.0.0.1" // 无端口
	if got := clientIP(req); got != "10.0.0.1" {
		t.Errorf("clientIP 无端口 = %q, want 10.0.0.1", got)
	}
}

// TestUAuthSetAuthCookies 登录 Cookie 写入：会话 Cookie HttpOnly、CSRF Cookie 可读、
// MaxAge 取绝对过期秒数、SameSite 按配置。
func TestUAuthSetAuthCookies(t *testing.T) {
	handle := newUAuthDB(t)
	a := newUAuth(t, handle)
	cfg := newUConfig()

	rec := httptest.NewRecorder()
	a.setAuthCookies(rec, "sess-tok", "csrf-tok")
	cookies := rec.Result().Cookies()

	sess := getUAuthCookie(t, cookies, cfg.Security.Session.CookieName)
	if sess.Value != "sess-tok" || sess.Path != "/" {
		t.Errorf("会话 Cookie = %+v", sess)
	}
	if sess.MaxAge != int(cfg.Security.Session.AbsoluteTimeout.Seconds()) {
		t.Errorf("会话 Cookie MaxAge = %d, want %d", sess.MaxAge, int(cfg.Security.Session.AbsoluteTimeout.Seconds()))
	}
	if !sess.HttpOnly || sess.Secure {
		t.Errorf("会话 Cookie HttpOnly/Secure = %v/%v, want true/false", sess.HttpOnly, sess.Secure)
	}
	if sess.SameSite != http.SameSiteLaxMode {
		t.Errorf("会话 Cookie SameSite = %v, want Lax", sess.SameSite)
	}

	csrf := getUAuthCookie(t, cookies, cfg.Security.Session.CookieName+"_csrf")
	if csrf.Value != "csrf-tok" || csrf.HttpOnly {
		t.Errorf("CSRF Cookie = %+v, want 前端可读（HttpOnly=false）", csrf)
	}
}
