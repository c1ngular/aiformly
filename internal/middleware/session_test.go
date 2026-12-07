package middleware

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/c1ngular/aiformly/internal/auth"
	"github.com/c1ngular/aiformly/internal/config"
	"github.com/c1ngular/aiformly/internal/db"
	"github.com/c1ngular/aiformly/internal/permissions"
	"github.com/c1ngular/aiformly/migrations"

	_ "modernc.org/sqlite"
)

// newSessionFixture 建库并预置用户：
//   - 用户 1 alice（normal，active）
//   - 用户 2 bob（admin，active）
//   - 用户 3 carol（normal，disabled）
//
// modernc 的 :memory: 每连接是独立库，固定单连接保证中间件的多次查询
// （会话 → 用户 → 续期）落在同一库上。
func newSessionFixture(t *testing.T) (*sql.DB, *config.Config) {
	t.Helper()
	handle, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { handle.Close() })
	handle.SetMaxOpenConns(1)
	if _, err := handle.Exec(`PRAGMA foreign_keys = ON`); err != nil {
		t.Fatal(err)
	}
	if err := db.Migrate(handle, migrations.FS); err != nil {
		t.Fatalf("全量迁移: %v", err)
	}
	if _, err := handle.Exec(`INSERT INTO users (id, username, password_hash, display_name, role, is_builtin, status) VALUES
		(1, 'alice', 'x', '张三', 'normal', 0, 'active'),
		(2, 'bob',   'x', '李四', 'admin',  1, 'active'),
		(3, 'carol', 'x', '小卡', 'normal', 0, 'disabled')`); err != nil {
		t.Fatalf("预置用户: %v", err)
	}

	cfg := &config.Config{}
	cfg.Security.Session.CookieName = "aiformly_session"
	cfg.Security.Session.Timeout = 30 * time.Minute
	return handle, cfg
}

// mustCreateSession 为指定用户创建会话，返回明文 token（写入 Cookie 的值）。
func mustCreateSession(t *testing.T, handle *sql.DB, userID int64) string {
	t.Helper()
	token, err := auth.CreateSession(handle, userID, "192.0.2.10", "test-agent", 30*time.Minute, 8*time.Hour)
	if err != nil {
		t.Fatalf("创建会话: %v", err)
	}
	return token
}

// sessionRequest 携带会话 Cookie 构造请求（cookie 为空则不带）。
func sessionRequest(token string) *http.Request {
	r := httptest.NewRequest("GET", "/api/me", nil)
	if token != "" {
		r.AddCookie(&http.Cookie{Name: "aiformly_session", Value: token})
	}
	return r
}

// TestSessionMiddleware 会话中间件主路径：
// 有效 Cookie → context 注入用户与会话；缺失/无效 Cookie → 401 且 handler 不执行。
func TestSessionMiddleware(t *testing.T) {
	handle, cfg := newSessionFixture(t)
	token := mustCreateSession(t, handle, 1)

	var gotUser *User
	var gotSession *SessionInfo
	called := false
	h := Session(cfg, handle)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
		gotUser = FromContextUser(r.Context())
		gotSession = FromContextSession(r.Context())
		w.WriteHeader(http.StatusOK)
	}))

	// 有效会话：用户与会话均注入 context
	rec := runHandler(h, sessionRequest(token))
	if rec.Code != http.StatusOK {
		t.Fatalf("有效会话应放行, got %d: %s", rec.Code, rec.Body.String())
	}
	if !called {
		t.Fatal("handler 应被执行")
	}
	if gotUser == nil {
		t.Fatal("context 应注入当前用户")
	}
	if gotUser.ID != 1 || gotUser.Username != "alice" || gotUser.DisplayName != "张三" ||
		gotUser.Role != RoleNormal || gotUser.IsBuiltin {
		t.Errorf("用户信息不符: %+v", gotUser)
	}
	if gotSession == nil {
		t.Fatal("context 应注入当前会话")
	}
	if gotSession.UserID != 1 {
		t.Errorf("会话归属用户不符: %d", gotSession.UserID)
	}
	// 存储的是 token 哈希：context 中的会话 id 不等于明文 token
	if gotSession.ID == token {
		t.Error("会话 id 应为 token 哈希而非明文")
	}
	// 中间件不签发 Cookie（登录态 Cookie 仅在登录接口设置）
	if sc := rec.Header().Get("Set-Cookie"); sc != "" {
		t.Errorf("Session 中间件不应签发 Cookie, got %q", sc)
	}
}

// TestSessionMissingCookie 缺失 Cookie / 空 Cookie 值 → 401「未登录」，handler 不执行。
func TestSessionMissingCookie(t *testing.T) {
	handle, cfg := newSessionFixture(t)
	called := false
	h := Session(cfg, handle)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
	}))

	// 完全没有 Cookie
	rec := runHandler(h, sessionRequest(""))
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("缺失 Cookie 应 401, got %d", rec.Code)
	}
	if called {
		t.Error("handler 不应被执行")
	}
	var body map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || body["error"] != "未登录" {
		t.Errorf("错误响应不符: %v (%v)", body, err)
	}

	// Cookie 名对但值为空：同样视为未登录
	req := httptest.NewRequest("GET", "/api/me", nil)
	req.AddCookie(&http.Cookie{Name: "aiformly_session", Value: ""})
	if rec := runHandler(h, req); rec.Code != http.StatusUnauthorized {
		t.Errorf("空 Cookie 值应 401, got %d", rec.Code)
	}

	// Cookie 名不对：等同于缺失
	req = httptest.NewRequest("GET", "/api/me", nil)
	req.AddCookie(&http.Cookie{Name: "other_session", Value: "x"})
	if rec := runHandler(h, req); rec.Code != http.StatusUnauthorized {
		t.Errorf("Cookie 名不符应 401, got %d", rec.Code)
	}
}

// TestSessionInvalidToken 未知 token → 401「会话无效或已过期」。
func TestSessionInvalidToken(t *testing.T) {
	handle, cfg := newSessionFixture(t)
	h := Session(cfg, handle)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("无效会话不应放行到 handler")
	}))
	rec := runHandler(h, sessionRequest("totally-unknown-token"))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("未知 token 应 401, got %d", rec.Code)
	}
	var body map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || body["error"] != "会话无效或已过期" {
		t.Errorf("错误响应不符: %v (%v)", body, err)
	}
}

// TestSessionExpired 过期会话 → 401，且服务端删除该过期会话（GetSession 语义）。
func TestSessionExpired(t *testing.T) {
	handle, cfg := newSessionFixture(t)
	token := mustCreateSession(t, handle, 1)
	// 人为把会话改为已过期
	if _, err := handle.Exec(`UPDATE sessions SET expires_at = '2000-01-01T00:00:00Z',
		absolute_expires_at = '2000-01-01T00:00:00Z'`); err != nil {
		t.Fatal(err)
	}

	h := Session(cfg, handle)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("过期会话不应放行到 handler")
	}))
	if rec := runHandler(h, sessionRequest(token)); rec.Code != http.StatusUnauthorized {
		t.Fatalf("过期会话应 401, got %d", rec.Code)
	}
	var n int
	if err := handle.QueryRow(`SELECT COUNT(*) FROM sessions`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Errorf("过期会话应被删除, 剩 %d 行", n)
	}
}

// TestSessionUserUnavailable 账号不可用（status != active）→ 401「账号不可用」，
// handler 不执行。
func TestSessionUserUnavailable(t *testing.T) {
	handle, cfg := newSessionFixture(t)

	// 停用账号：会话仍有效但用户状态不可用
	disabledToken := mustCreateSession(t, handle, 3)

	h := Session(cfg, handle)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("不可用账号不应放行到 handler")
	}))
	rec := runHandler(h, sessionRequest(disabledToken))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("停用账号应 401, got %d", rec.Code)
	}
	var body map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || body["error"] != "账号不可用" {
		t.Errorf("错误响应不符: %v (%v)", body, err)
	}
}

// TestSessionGhostUser 会话指向已删除的用户（孤儿会话行）→ 401「账号不可用」。
// 临时关闭外键删除用户以保留孤儿会话行（生产中等价场景：外键未启用的历史库）。
func TestSessionGhostUser(t *testing.T) {
	handle, cfg := newSessionFixture(t)
	token := mustCreateSession(t, handle, 1)
	if _, err := handle.Exec(`PRAGMA foreign_keys = OFF`); err != nil {
		t.Fatal(err)
	}
	if _, err := handle.Exec(`DELETE FROM users WHERE id = 1`); err != nil {
		t.Fatal(err)
	}
	if _, err := handle.Exec(`PRAGMA foreign_keys = ON`); err != nil {
		t.Fatal(err)
	}

	h := Session(cfg, handle)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("已删除用户的会话不应放行到 handler")
	}))
	rec := runHandler(h, sessionRequest(token))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("孤儿会话应 401, got %d", rec.Code)
	}
	var body map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || body["error"] != "账号不可用" {
		t.Errorf("错误响应不符: %v (%v)", body, err)
	}
}

// TestSessionSlidingRenewal 有效请求触发滑动续期：expires_at / last_seen_at 被刷新。
func TestSessionSlidingRenewal(t *testing.T) {
	handle, cfg := newSessionFixture(t)
	token := mustCreateSession(t, handle, 1)

	// 把滑动窗口压到剩余 1 分钟（仍有效），续期后 expires_at 必然前移约 30 分钟
	if _, err := handle.Exec(`UPDATE sessions SET expires_at = ?`,
		time.Now().UTC().Add(time.Minute).Format(time.RFC3339)); err != nil {
		t.Fatal(err)
	}
	h := Session(cfg, handle)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	if rec := runHandler(h, sessionRequest(token)); rec.Code != http.StatusOK {
		t.Fatalf("有效会话应放行, got %d", rec.Code)
	}

	var expiresAt string
	if err := handle.QueryRow(`SELECT expires_at FROM sessions`).Scan(&expiresAt); err != nil {
		t.Fatal(err)
	}
	exp, err := time.Parse(time.RFC3339, expiresAt)
	if err != nil {
		t.Fatalf("expires_at 解析失败: %v", err)
	}
	// 续期 = now + 30min（未触及绝对上限）
	if now := time.Now().UTC(); exp.Before(now.Add(25 * time.Minute)) {
		t.Errorf("续期后 expires_at 应约在 now+30min, got %s", expiresAt)
	}
}

// TestContextUserHelpers ContextWithUser / FromContextUser 往返；
// FromContextSession 取未注入的 context 返回 nil（session 键由中间件注入）。
func TestContextUserHelpers(t *testing.T) {
	ctx := context.Background()
	if u := FromContextUser(ctx); u != nil {
		t.Errorf("未注入时应返回 nil, got %+v", u)
	}
	if s := FromContextSession(ctx); s != nil {
		t.Errorf("未注入时应返回 nil, got %+v", s)
	}

	want := &User{ID: 2, Username: "bob", DisplayName: "李四", Role: RoleAdmin, IsBuiltin: true}
	ctx = ContextWithUser(ctx, want)
	got := FromContextUser(ctx)
	if got != want {
		t.Errorf("往返应取回同一实例, got %+v", got)
	}

	// 会话键与用户键相互独立：注入用户不影响会话读取
	if s := FromContextSession(ctx); s != nil {
		t.Errorf("仅注入用户时会话应为 nil, got %+v", s)
	}
}

// TestCapturedWriterFlushFlusher capturedWriter.Flush 透传底层 Flusher：
// 下游 handler 经 http.Flusher 断言刷新（保持流式响应语义）。
func TestCapturedWriterFlushFlusher(t *testing.T) {
	base := httptest.NewRecorder()
	cw := &capturedWriter{ResponseWriter: base, status: http.StatusOK}
	flusher, ok := http.ResponseWriter(cw).(http.Flusher)
	if !ok {
		t.Fatal("capturedWriter 应实现 http.Flusher")
	}
	if base.Flushed {
		t.Fatal("前置条件：未调用前不应已刷新")
	}
	flusher.Flush()
	if !base.Flushed {
		t.Error("Flush 应透传到底层 ResponseWriter")
	}
}

// deadlineWriter 支持写超时设置的底层记录器（配合 Unwrap 验证
// http.ResponseController 语义完整）。
type deadlineWriter struct {
	*httptest.ResponseRecorder
	deadlineSet bool
}

func (w *deadlineWriter) SetWriteDeadline(t time.Time) error {
	w.deadlineSet = true
	return nil
}

// plainWriter 仅实现 http.ResponseWriter（无 Flusher），验证 Flush 的静默降级。
type plainWriter struct {
	header http.Header
}

func (w *plainWriter) Header() http.Header {
	if w.header == nil {
		w.header = http.Header{}
	}
	return w.header
}

func (w *plainWriter) Write(b []byte) (int, error) { return len(b), nil }

func (w *plainWriter) WriteHeader(code int) {}

// TestCapturedWriterUnwrap Unwrap 透传：http.ResponseController 可穿透
// capturedWriter 触达底层 ResponseWriter 的扩展能力。
func TestCapturedWriterUnwrap(t *testing.T) {
	base := &deadlineWriter{ResponseRecorder: httptest.NewRecorder()}
	cw := &capturedWriter{ResponseWriter: base, status: http.StatusOK}

	if cw.Unwrap() != http.ResponseWriter(base) {
		t.Error("Unwrap 应返回底层 ResponseWriter")
	}
	rc := http.NewResponseController(cw)
	if err := rc.SetWriteDeadline(time.Now().Add(time.Second)); err != nil {
		t.Fatalf("ResponseController 穿透失败: %v", err)
	}
	if !base.deadlineSet {
		t.Error("SetWriteDeadline 应透传到底层 ResponseWriter")
	}

	// 非 Flusher 底层：Flush 静默降级，不 panic
	cw2 := &capturedWriter{ResponseWriter: &plainWriter{}, status: http.StatusOK}
	cw2.Flush()
}

// TestRequireModule 模块权限校验：鉴权开关关闭放行（开发模式）、未登录 401、
// 矩阵 deny 403、有权限放行；systemadmin 为代码地板全量。
func TestRequireModule(t *testing.T) {
	handle, cfg := newSessionFixture(t)
	cfg.Authorization.Enabled = true
	pm, err := permissions.NewManager(handle)
	if err != nil {
		t.Fatalf("加载矩阵: %v", err)
	}
	h := RequireModule(cfg, pm, "entries", "view")(
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) }))
	adminH := RequireModule(cfg, pm, "users", "admin")(
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) }))

	// 开关关闭：无登录态也放行（开发模式）
	offCfg := *cfg
	offCfg.Authorization.Enabled = false
	offH := RequireModule(&offCfg, pm, "users", "admin")(
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) }))
	if rec := runHandler(offH, httptest.NewRequest("GET", "/api/x", nil)); rec.Code != http.StatusOK {
		t.Errorf("鉴权关闭应放行, got %d", rec.Code)
	}

	// 未登录：无用户注入 → 401
	if rec := runHandler(h, httptest.NewRequest("GET", "/api/x", nil)); rec.Code != http.StatusUnauthorized {
		t.Errorf("未登录应 401, got %d", rec.Code)
	}

	// normal：entries.view=all 放行；users.admin=deny 403
	normalReq := func(h http.Handler) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", "/api/x", nil)
		return runHandler(h, r.WithContext(ContextWithUser(r.Context(), &User{ID: 1, Role: RoleNormal})))
	}
	if rec := normalReq(h); rec.Code != http.StatusOK {
		t.Errorf("normal 对 entries.view 应放行, got %d", rec.Code)
	}
	if rec := normalReq(adminH); rec.Code != http.StatusForbidden {
		t.Errorf("normal 对 users.admin 应 403, got %d", rec.Code)
	}

	// systemadmin 代码地板：矩阵外的动作也放行
	sysReq := func() *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", "/api/x", nil)
		return runHandler(adminH, r.WithContext(ContextWithUser(r.Context(), &User{ID: 2, Role: RoleSystemAdmin})))
	}
	if rec := sysReq(); rec.Code != http.StatusOK {
		t.Errorf("systemadmin 应全量放行, got %d", rec.Code)
	}
}
