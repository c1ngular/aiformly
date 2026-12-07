package app

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/c1ngular/aiformly/frontend"
	"github.com/c1ngular/aiformly/internal/auth"
	"github.com/c1ngular/aiformly/internal/config"
	"github.com/c1ngular/aiformly/internal/db"
	"github.com/c1ngular/aiformly/internal/license"
	"github.com/c1ngular/aiformly/internal/middleware"
	"github.com/c1ngular/aiformly/internal/permissions"
	"github.com/c1ngular/aiformly/migrations"

	_ "modernc.org/sqlite"
)

// newTestEnv 装配与生产同构的路由：真实 app.yaml 配置 + 临时库 + 全量迁移。
// 测试进程 CWD 固定为包目录，故配置路径相对回溯到仓库根。
func newTestEnv(t *testing.T) (*config.Config, http.Handler, *sql.DB) {
	t.Helper()
	// 路由装配依赖内嵌前端（index.html）：dist 未构建时（全新克隆未跑 npm build）
	// 优雅跳过而非 panic，构建后重跑即可
	if _, err := frontend.FS.Open("dist/index.html"); err != nil {
		t.Skip("内嵌前端未构建（dist 缺 index.html）：先 npm run build 再跑路由测试")
	}
	cfg, err := config.Load("../../config/app.yaml")
	if err != nil {
		t.Fatalf("加载配置: %v", err)
	}

	handle, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { handle.Close() })
	if err := db.Migrate(handle, migrations.FS); err != nil {
		t.Fatalf("迁移: %v", err)
	}

	pm, err := permissions.NewManager(handle)
	if err != nil {
		t.Fatalf("加载权限矩阵: %v", err)
	}
	router, _ := newRouter(cfg, handle, license.NewManager(nil, cfg.License.File, nil), pm)
	return cfg, router, handle
}

// seedUser 建测试账号（role: systemadmin/admin/normal），返回用户 ID。
func seedUser(t *testing.T, handle *sql.DB, username, role string) int64 {
	t.Helper()
	res, err := handle.Exec(`
		INSERT INTO users (username, password_hash, display_name, email, phone, role, is_builtin, status)
		VALUES (?, 'x', ?, '', '', ?, 0, 'active')`, username, username, role)
	if err != nil {
		t.Fatalf("建测试账号 %s: %v", username, err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// makeSession 直接为用户创建会话，返回会话令牌与配套 CSRF 值。
func makeSession(t *testing.T, handle *sql.DB, cfg *config.Config, userID int64) (token, csrf string) {
	t.Helper()
	token, err := auth.CreateSession(handle, userID, "127.0.0.1", "routes_test",
		cfg.Security.Session.Timeout, cfg.Security.Session.AbsoluteTimeout)
	if err != nil {
		t.Fatalf("创建会话: %v", err)
	}
	return token, "csrf-" + token[:8]
}

// doReq 经完整中间件链发起请求，携带会话 Cookie 与 CSRF double-submit（可选）。
func doReq(t *testing.T, router http.Handler, cfg *config.Config,
	method, target, sessionToken, csrfValue, body string) *httptest.ResponseRecorder {
	t.Helper()
	var rdr *bytes.Reader
	if body != "" {
		rdr = bytes.NewReader([]byte(body))
	} else {
		rdr = bytes.NewReader(nil)
	}
	req := httptest.NewRequest(method, target, rdr)
	if sessionToken != "" {
		req.AddCookie(&http.Cookie{Name: cfg.Security.Session.CookieName, Value: sessionToken})
		if csrfValue != "" {
			req.AddCookie(&http.Cookie{Name: cfg.Security.Session.CookieName + "_csrf", Value: csrfValue})
			req.Header.Set("X-CSRF-Token", csrfValue)
		}
	}
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	return rec
}

// TestRouterPublicAndSPA 公开端点与内嵌前端 SPA 服务。
func TestRouterPublicAndSPA(t *testing.T) {
	cfg, router, _ := newTestEnv(t)

	// 健康检查：公开无认证
	if rec := doReq(t, router, cfg, http.MethodGet, "/api/health", "", "", ""); rec.Code != http.StatusOK {
		t.Errorf("GET /api/health = %d, want 200", rec.Code)
	}

	// 主题 CSS：公开（登录页需要）
	rec := doReq(t, router, cfg, http.MethodGet, "/theme.css", "", "", "")
	if rec.Code != http.StatusOK {
		t.Errorf("GET /theme.css = %d, want 200", rec.Code)
	}

	// SPA 回退：未命中文件的路径返回 index.html（history 路由）
	rec = doReq(t, router, cfg, http.MethodGet, "/some/spa/route", "", "", "")
	if rec.Code != http.StatusOK {
		t.Errorf("SPA 回退 = %d, want 200", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "text/html") {
		t.Errorf("SPA 回退 Content-Type = %q, want text/html", ct)
	}
	if !strings.Contains(rec.Body.String(), "内部信息管理系统") {
		t.Error("SPA 回退应返回 index.html 内容")
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "no-cache" {
		t.Errorf("入口缓存策略 = %q, want no-cache", cc)
	}

	// 命中真实静态文件：assets 长缓存
	entries, err := fs.ReadDir(frontend.FS, "dist/assets")
	if err != nil || len(entries) == 0 {
		t.Fatalf("内嵌 dist/assets 不可用: %v", err)
	}
	rec = doReq(t, router, cfg, http.MethodGet, "/assets/"+entries[0].Name(), "", "", "")
	if rec.Code != http.StatusOK {
		t.Errorf("GET /assets/%s = %d, want 200", entries[0].Name(), rec.Code)
	}
	if cc := rec.Header().Get("Cache-Control"); !strings.Contains(cc, "immutable") {
		t.Errorf("assets 缓存策略 = %q, want immutable", cc)
	}
}

// TestRouterAuthRequired 未登录访问受保护端点一律 401（权限矩阵的未登录维度）。
func TestRouterAuthRequired(t *testing.T) {
	cfg, router, _ := newTestEnv(t)

	cases := []struct {
		desc   string
		method string
		target string
	}{
		{"会话接口", http.MethodGet, "/api/auth/me"},
		{"用户管理（adminOnly）", http.MethodGet, "/api/users"},
		{"类型创建（systemAdminOnly）", http.MethodPost, "/api/registry-types"},
		{"设置（systemAdminOnly）", http.MethodGet, "/api/settings"},
		{"审计日志（systemAdminOnly）", http.MethodGet, "/api/audit-logs"},
		{"系统状态（systemAdminOnly）", http.MethodGet, "/api/system/stats"},
		{"备份（systemAdminOnly）", http.MethodGet, "/api/backups"},
		{"维护动作（systemAdminOnly）", http.MethodPost, "/api/maintenance/db/vacuum"},
	}
	for _, c := range cases {
		if rec := doReq(t, router, cfg, c.method, c.target, "", "", ""); rec.Code != http.StatusUnauthorized {
			t.Errorf("%s: 未登录 %s %s = %d, want 401", c.desc, c.method, c.target, rec.Code)
		}
	}
}

// TestRouterRBAC 角色权限矩阵：normal < admin < systemadmin 逐级校验。
func TestRouterRBAC(t *testing.T) {
	cfg, router, handle := newTestEnv(t)

	sa := seedUser(t, handle, "rbac_sa", middleware.RoleSystemAdmin)
	ad := seedUser(t, handle, "rbac_admin", middleware.RoleAdmin)
	nm := seedUser(t, handle, "rbac_normal", middleware.RoleNormal)

	saToken, _ := makeSession(t, handle, cfg, sa)
	adToken, _ := makeSession(t, handle, cfg, ad)
	nmToken, _ := makeSession(t, handle, cfg, nm)

	cases := []struct {
		desc   string
		target string
		token  string
		want   int
	}{
		{"normal 读类型列表（登录即可）", "/api/registry-types", nmToken, http.StatusOK},
		{"normal 读汇总统计（登录即可）", "/api/stats/summary", nmToken, http.StatusOK},
		{"normal 访问用户管理", "/api/users", nmToken, http.StatusForbidden},
		{"normal 访问设置", "/api/settings", nmToken, http.StatusForbidden},
		{"admin 访问用户管理", "/api/users", adToken, http.StatusOK},
		{"admin 访问设置", "/api/settings", adToken, http.StatusForbidden},
		{"admin 访问审计日志", "/api/audit-logs", adToken, http.StatusForbidden},
		{"systemadmin 访问设置", "/api/settings", saToken, http.StatusOK},
		{"systemadmin 访问审计日志", "/api/audit-logs", saToken, http.StatusOK},
		{"systemadmin 访问系统状态", "/api/system/stats", saToken, http.StatusOK},
	}
	for _, c := range cases {
		rec := doReq(t, router, cfg, http.MethodGet, c.target, c.token, "", "")
		if rec.Code != c.want {
			t.Errorf("%s: GET %s = %d, want %d", c.desc, c.target, rec.Code, c.want)
		}
	}

	// 无效会话令牌视同未登录
	if rec := doReq(t, router, cfg, http.MethodGet, "/api/auth/me", "bogus-token", "", ""); rec.Code != http.StatusUnauthorized {
		t.Errorf("无效令牌 = %d, want 401", rec.Code)
	}
}

// TestPermissionMatrixAPI 权限矩阵端点：读取按 perm_admin 校验；保存的行级
// 层级（admin 仅可写 user 行）与保存→快照生效闭环。
func TestPermissionMatrixAPI(t *testing.T) {
	cfg, router, handle := newTestEnv(t)

	sa := seedUser(t, handle, "perm_sa", middleware.RoleSystemAdmin)
	ad := seedUser(t, handle, "perm_ad", middleware.RoleAdmin)
	nm := seedUser(t, handle, "perm_nm", middleware.RoleNormal)
	saToken, saCSRF := makeSession(t, handle, cfg, sa)
	adToken, adCSRF := makeSession(t, handle, cfg, ad)
	nmToken, _ := makeSession(t, handle, cfg, nm)

	// normal 无 perm_admin → 读取/保存均 403
	if rec := doReq(t, router, cfg, http.MethodGet, "/api/permissions", nmToken, "", ""); rec.Code != http.StatusForbidden {
		t.Errorf("normal GET /api/permissions = %d, want 403", rec.Code)
	}

	// admin 可读；可写 user 行；不可写自身（admin）行
	if rec := doReq(t, router, cfg, http.MethodGet, "/api/permissions", adToken, "", ""); rec.Code != http.StatusOK {
		t.Errorf("admin GET /api/permissions = %d, want 200", rec.Code)
	}
	if rec := doReq(t, router, cfg, http.MethodPut, "/api/permissions", adToken, adCSRF,
		`{"role":"admin","cells":{"users.view":"deny"}}`); rec.Code != http.StatusForbidden {
		t.Errorf("admin 写 admin 行 = %d, want 403（不可改自身角色行）", rec.Code)
	}
	if rec := doReq(t, router, cfg, http.MethodPut, "/api/permissions", adToken, adCSRF,
		`{"role":"normal","cells":{"users.view":"allow"}}`); rec.Code != http.StatusOK {
		t.Fatalf("admin 写 user 行 = %d, want 200", rec.Code)
	}

	// 保存即时生效：normal 现在可读用户管理（快照 Reload）
	if rec := doReq(t, router, cfg, http.MethodGet, "/api/users", nmToken, "", ""); rec.Code != http.StatusOK {
		t.Errorf("授权后 normal GET /api/users = %d, want 200", rec.Code)
	}
	// 快照接口反映变更
	rec := doReq(t, router, cfg, http.MethodGet, "/api/me/permissions", nmToken, "", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/me/permissions = %d, want 200", rec.Code)
	}
	var snap struct {
		Modules map[string]any `json:"modules"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &snap); err != nil {
		t.Fatalf("解析快照: %v", err)
	}
	users, ok := snap.Modules["users"].(map[string]any)
	if !ok || users["view"] != "allow" || users["admin"] != "deny" {
		t.Errorf("快照 users = %v, want view=allow/admin=deny", snap.Modules["users"])
	}

	// systemadmin 写 admin 行放行，保存后 admin 的用户管理被收走
	if rec := doReq(t, router, cfg, http.MethodPut, "/api/permissions", saToken, saCSRF,
		`{"role":"admin","cells":{"users.view":"deny"}}`); rec.Code != http.StatusOK {
		t.Fatalf("systemadmin 写 admin 行 = %d, want 200", rec.Code)
	}
	if rec := doReq(t, router, cfg, http.MethodGet, "/api/users", adToken, "", ""); rec.Code != http.StatusForbidden {
		t.Errorf("收权后 admin GET /api/users = %d, want 403", rec.Code)
	}
}

// TestRouterCSRFAndLogout 写操作 CSRF double-submit 校验与会话注销闭环。
func TestRouterCSRFAndLogout(t *testing.T) {
	cfg, router, handle := newTestEnv(t)

	id := seedUser(t, handle, "csrf_sa", middleware.RoleSystemAdmin)
	token, csrf := makeSession(t, handle, cfg, id)

	// 缺 CSRF 头 → 403（double-submit 不一致）
	req := httptest.NewRequest(http.MethodPost, "/api/auth/logout", nil)
	req.AddCookie(&http.Cookie{Name: cfg.Security.Session.CookieName, Value: token})
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Errorf("缺 CSRF 头 = %d, want 403", rec.Code)
	}

	// 头与 Cookie 一致 → 200，且会话随之失效
	if rec := doReq(t, router, cfg, http.MethodPost, "/api/auth/logout", token, csrf, ""); rec.Code != http.StatusOK {
		t.Errorf("带 CSRF 注销 = %d, want 200", rec.Code)
	}
	if rec := doReq(t, router, cfg, http.MethodGet, "/api/auth/me", token, "", ""); rec.Code != http.StatusUnauthorized {
		t.Errorf("注销后原会话 = %d, want 401", rec.Code)
	}
}

// TestLoginFlow 真实登录链路：错误密码 401 → 正确密码 200 下发双 Cookie → me 返回身份。
func TestLoginFlow(t *testing.T) {
	cfg, router, handle := newTestEnv(t)

	const password = "Login-Test-Passw0rd"
	hash, err := auth.HashPassword(password, cfg.Security.PasswordHash)
	if err != nil {
		t.Fatal(err)
	}
	res, err := handle.Exec(`
		INSERT INTO users (username, password_hash, display_name, email, phone, role, is_builtin, status)
		VALUES ('login_sa', ?, '登录测试', '', '', ?, 1, 'active')`, hash, middleware.RoleSystemAdmin)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = res.LastInsertId()

	// 错误密码 → 401
	if rec := doReq(t, router, cfg, http.MethodPost, "/api/auth/login", "", "",
		`{"username":"login_sa","password":"wrong-password"}`); rec.Code != http.StatusUnauthorized {
		t.Errorf("错误密码登录 = %d, want 401", rec.Code)
	}

	// 正确密码 → 200 + 会话/CSRF 双 Cookie
	rec := doReq(t, router, cfg, http.MethodPost, "/api/auth/login", "", "",
		`{"username":"login_sa","password":"`+password+`"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("正确密码登录 = %d, body: %s", rec.Code, rec.Body.String())
	}
	var sessionCookie, csrfCookie *http.Cookie
	for _, c := range rec.Result().Cookies() {
		switch c.Name {
		case cfg.Security.Session.CookieName:
			sessionCookie = c
		case cfg.Security.Session.CookieName + "_csrf":
			csrfCookie = c
		}
	}
	if sessionCookie == nil || sessionCookie.Value == "" {
		t.Fatal("登录未下发会话 Cookie")
	}
	if csrfCookie == nil || csrfCookie.Value == "" {
		t.Fatal("登录未下发 CSRF Cookie")
	}

	// 携会话访问 me：返回登录身份（扁平 JSON）
	rec = doReq(t, router, cfg, http.MethodGet, "/api/auth/me", sessionCookie.Value, "", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/auth/me = %d", rec.Code)
	}
	var me struct {
		Username string `json:"username"`
		Role     string `json:"role"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &me); err != nil {
		t.Fatalf("解析 me 响应: %v", err)
	}
	if me.Username != "login_sa" || me.Role != middleware.RoleSystemAdmin {
		t.Errorf("me 返回身份 = %s/%s, want login_sa/systemadmin", me.Username, me.Role)
	}

	// 登录即可读的应用展示配置
	if rec := doReq(t, router, cfg, http.MethodGet, "/api/app-config", sessionCookie.Value, "", ""); rec.Code != http.StatusOK {
		t.Errorf("GET /api/app-config = %d, want 200", rec.Code)
	}
}

// TestFaviconBranding 每部署品牌图标：未配置走 SPA 静态服务（内嵌缺省）；
// 配置 app.favicon_file 后接管；文件缺失回退内嵌缺省（fail-open）。
func TestFaviconBranding(t *testing.T) {
	cfg, router, handle := newTestEnv(t)

	// 未配置：SPA 静态服务返回内嵌缺省图标
	rec := doReq(t, router, cfg, http.MethodGet, "/favicon.svg", "", "", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("缺省 favicon = %d, want 200", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "svg") {
		t.Errorf("缺省 favicon Content-Type = %q, want svg", ct)
	}
	defaultBody := rec.Body.String()

	// 配置 favicon_file：服务端接管，返回部署自有图标
	customSVG := `<svg xmlns="http://www.w3.org/2000/svg"><text>custom-brand</text></svg>`
	custom := filepath.Join(t.TempDir(), "favicon.svg")
	if err := os.WriteFile(custom, []byte(customSVG), 0o600); err != nil {
		t.Fatal(err)
	}
	pmLocal, err := permissions.NewManager(handle)
	if err != nil {
		t.Fatal(err)
	}
	branded := *cfg
	branded.App.FaviconFile = custom
	brandedRouter, _ := newRouter(&branded, handle, license.NewManager(nil, "", nil), pmLocal)
	rec = doReq(t, brandedRouter, &branded, http.MethodGet, "/favicon.svg", "", "", "")
	if rec.Code != http.StatusOK || rec.Body.String() != customSVG {
		t.Errorf("自定义 favicon = %d %q, want 200 %q", rec.Code, rec.Body.String(), customSVG)
	}

	// 配置指向的文件缺失：回退内嵌缺省图标
	missing := *cfg
	missing.App.FaviconFile = filepath.Join(t.TempDir(), "nope.svg")
	missingRouter, _ := newRouter(&missing, handle, license.NewManager(nil, "", nil), pmLocal)
	rec = doReq(t, missingRouter, &missing, http.MethodGet, "/favicon.svg", "", "", "")
	if rec.Code != http.StatusOK || rec.Body.String() != defaultBody {
		t.Errorf("文件缺失回退 = %d, want 200 内嵌缺省内容", rec.Code)
	}
}

// TestLogoBranding 每部署品牌 Logo：未配置由 SPA 兜底（前端按 logo_url 空值
// 不会请求）；配置 app.logo_file 后接管（格式不限，按扩展名推断 Content-Type）；
// 文件缺失回退内嵌缺省图标（fail-open）。
func TestLogoBranding(t *testing.T) {
	cfg, router, handle := newTestEnv(t)

	// 未配置：路由不接管，请求落入 SPA 静态服务（未命中文件回退 index.html）
	rec := doReq(t, router, cfg, http.MethodGet, "/logo", "", "", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("未配置 /logo = %d, want 200", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "text/html") {
		t.Errorf("未配置 /logo Content-Type = %q, want SPA index.html", ct)
	}

	pmLocal, err := permissions.NewManager(handle)
	if err != nil {
		t.Fatal(err)
	}

	// 配置 logo_file（PNG 格式验证不限 SVG）：服务端接管，按扩展名下发 Content-Type
	pngBytes := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}
	custom := filepath.Join(t.TempDir(), "logo.png")
	if err := os.WriteFile(custom, pngBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	branded := *cfg
	branded.App.LogoFile = custom
	brandedRouter, _ := newRouter(&branded, handle, license.NewManager(nil, "", nil), pmLocal)
	rec = doReq(t, brandedRouter, &branded, http.MethodGet, "/logo", "", "", "")
	if rec.Code != http.StatusOK || !bytes.Equal(rec.Body.Bytes(), pngBytes) {
		t.Errorf("自定义 /logo = %d % x, want 200 % x", rec.Code, rec.Body.Bytes(), pngBytes)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "image/png") {
		t.Errorf("自定义 /logo Content-Type = %q, want image/png", ct)
	}

	// 配置指向的文件缺失：回退内嵌缺省图标（与 favicon 同 fail-open 策略）
	missing := *cfg
	missing.App.LogoFile = filepath.Join(t.TempDir(), "nope.png")
	missingRouter, _ := newRouter(&missing, handle, license.NewManager(nil, "", nil), pmLocal)
	rec = doReq(t, missingRouter, &missing, http.MethodGet, "/logo", "", "", "")
	if rec.Code != http.StatusOK {
		t.Errorf("文件缺失回退 = %d, want 200", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "svg") {
		t.Errorf("文件缺失回退 Content-Type = %q, want svg", ct)
	}
}

// TestSessionSlidingExpiry 滑动过期语义：超时会话拒绝访问。
func TestSessionSlidingExpiry(t *testing.T) {
	cfg, router, handle := newTestEnv(t)

	id := seedUser(t, handle, "expiry_sa", middleware.RoleSystemAdmin)
	// 直接插入一条已过期的会话（绕过 CreateSession 的当前时间）
	token := "expired-session-token-for-test"
	now := time.Now().UTC().Add(-2 * cfg.Security.Session.Timeout)
	_, err := handle.Exec(`
		INSERT INTO sessions (id, user_id, created_at, last_seen_at, expires_at, absolute_expires_at, ip, user_agent)
		VALUES (?, ?, ?, ?, ?, ?, '127.0.0.1', 'routes_test')`,
		token, id,
		now.Format(time.RFC3339Nano), now.Format(time.RFC3339Nano),
		now.Format(time.RFC3339Nano), now.Add(time.Hour).Format(time.RFC3339Nano))
	if err != nil {
		t.Fatalf("插入过期会话: %v", err)
	}
	if rec := doReq(t, router, cfg, http.MethodGet, "/api/auth/me", token, "", ""); rec.Code != http.StatusUnauthorized {
		t.Errorf("过期会话 = %d, want 401", rec.Code)
	}
}
