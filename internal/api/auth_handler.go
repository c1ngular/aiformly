package api

import (
	"database/sql"
	"errors"
	"log"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/c1ngular/aiformly/internal/auth"
	"github.com/c1ngular/aiformly/internal/config"
	"github.com/c1ngular/aiformly/internal/middleware"
	"github.com/c1ngular/aiformly/internal/permissions"
)

const timeFormat = "2006-01-02T15:04:05Z07:00"

// authFailedMsg 所有认证失败模式统一文案：未知用户 / 密码错误 / 账号停用 /
// 账号锁定都返回同一句 401，不泄漏「账号是否存在、是否被停用或锁定」
// （OWASP：认证失败必须给出通用错误信息，否则就是账号枚举探针）。
const authFailedMsg = "用户名或密码错误"

// Auth 认证相关接口。
type Auth struct {
	cfg    *config.Config
	handle *sql.DB
	// pm 权限矩阵：登录/me 响应内联有效权限快照（前端一次取齐，无二次请求）
	pm *permissions.Manager
	// loginLimiter 登录失败限流（按 IP，security.login.rate_limit 配置；
	// 未配置或 <=0 时为关闭状态）。与账号锁定互补，见 auth.LoginRateLimiter。
	loginLimiter *auth.LoginRateLimiter
	// dummyHash 未知用户时用于等价成本校验的哈希（懒生成一次），抹平
	// 「未知用户秒回、已知用户慢回」的时序差。
	dummyOnce sync.Once
	dummyHash string
}

func NewAuth(cfg *config.Config, handle *sql.DB, pm *permissions.Manager) *Auth {
	return &Auth{
		cfg:          cfg,
		handle:       handle,
		pm:           pm,
		loginLimiter: auth.NewLoginRateLimiter(cfg.Security.Login.RateLimit, cfg.Security.Login.RateLimitWindow),
	}
}

// dummyVerify 对未知用户做一次与真实校验等价成本的密码哈希计算（结果丢弃），
// 避免响应时序成为用户名枚举探针。
func (a *Auth) dummyVerify(password string) {
	p := a.cfg.Security.PasswordHash
	// 参数为零值时 argon2 会 panic（配置缺失属异常部署）：跳过等价校验，
	// 退化为旧时序，而不是在登录路径上抛 panic。
	if p.Iterations == 0 || p.MemoryKiB == 0 || p.Parallelism == 0 || p.KeyLength == 0 || p.SaltLength == 0 {
		return
	}
	a.dummyOnce.Do(func() {
		if h, err := auth.HashPassword("timing-equalizer", p); err == nil {
			a.dummyHash = h
		}
	})
	if a.dummyHash != "" {
		_, _ = auth.VerifyPassword(password, a.dummyHash)
	}
}

// myPermissions 当前用户的权限快照（ best-effort：快照构建失败降级为
// 无 permissions 字段，前端路由守卫会再经 GET /api/me/permissions 兜底拉取）。
func (a *Auth) myPermissions(role string) *permissions.Snapshot {
	s, err := a.pm.Snapshot(a.handle, role)
	if err != nil {
		log.Printf("构建权限快照失败: %v", err)
		return nil
	}
	return s
}

// Login POST /api/auth/login
func (a *Auth) Login(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := Decode(r, &body); err != nil {
		Error(w, http.StatusBadRequest, err.Error())
		return
	}
	if body.Username == "" || body.Password == "" {
		Error(w, http.StatusBadRequest, "用户名和密码不能为空")
		return
	}

	var (
		id          int64
		displayName string
		hash        string
		status      string
		role        string
		attempts    int
		lockedUntil sql.NullString
	)
	err := a.handle.QueryRow(`
		SELECT id, display_name, password_hash, status, role, failed_login_attempts, locked_until
		FROM users WHERE username = ?`, body.Username).
		Scan(&id, &displayName, &hash, &status, &role, &attempts, &lockedUntil)

	sec := a.cfg.Security
	ip := clientIP(r)
	// IP 限流前置检查：已达失败上限时不再校验密码（减少无效开销与探测面）。
	// 按 IP 判定，不泄漏任何账号状态。
	if a.loginLimiter.Blocked(ip) {
		Error(w, http.StatusTooManyRequests, "登录尝试过于频繁，请稍后再试")
		return
	}
	if errors.Is(err, sql.ErrNoRows) {
		// 未知用户：与密码错误完全同构——计入 IP 限流 + 等价成本校验 + 同一句 401
		a.loginLimiter.Record(ip)
		a.dummyVerify(body.Password)
		a.auditLoginFailed(0, body.Username, r)
		Error(w, http.StatusUnauthorized, authFailedMsg)
		return
	}
	if err != nil {
		Error(w, http.StatusInternalServerError, "查询用户失败")
		return
	}

	// 锁定状态：锁定期内一律拒绝（统一文案）；锁定已到期则清零计数，给回完整的
	// N 次机会——否则到期后任意一次失败就立刻重新锁满一个周期，攻击者每个周期
	// 只需试一次就能把账号永久锁死（账号锁定 DoS）。
	if lockedUntil.Valid && lockedUntil.String != "" {
		t, perr := time.Parse(timeFormat, lockedUntil.String)
		if perr != nil {
			// 锁定时间解析失败按锁定处理（fail-closed）：该列仅由登录流程以固定
			// 格式写入，出现非法值即数据异常；管理员重置密码可解除锁定
			log.Printf("账号锁定时间解析失败，按锁定处理: username=%s value=%q err=%v",
				body.Username, lockedUntil.String, perr)
		}
		if perr != nil || time.Now().UTC().Before(t) {
			a.loginLimiter.Record(ip)
			a.auditLoginFailed(id, body.Username, r)
			Error(w, http.StatusUnauthorized, authFailedMsg)
			return
		}
		attempts = 0
		_, _ = a.handle.Exec(
			`UPDATE users SET failed_login_attempts = 0, locked_until = NULL WHERE id = ?`, id)
	}
	// 停用账号同样走统一文案（不泄漏「账号存在但被停用」），且不累计账号失败计数
	if status != "active" {
		a.loginLimiter.Record(ip)
		a.auditLoginFailed(id, body.Username, r)
		Error(w, http.StatusUnauthorized, authFailedMsg)
		return
	}

	ok, err := auth.VerifyPassword(body.Password, hash)
	if err != nil || !ok {
		a.loginLimiter.Record(ip)
		newAttempts := attempts + 1
		if newAttempts > sec.Login.MaxAttempts {
			newAttempts = sec.Login.MaxAttempts // 计数封顶，避免无意义增长
		}
		var locked any
		if newAttempts >= sec.Login.MaxAttempts {
			locked = time.Now().UTC().Add(sec.Login.LockDuration).Format(timeFormat)
		}
		_, _ = a.handle.Exec(`
			UPDATE users SET failed_login_attempts = ?, locked_until = ? WHERE id = ?`,
			newAttempts, locked, id)
		a.auditLoginFailed(id, body.Username, r)
		Error(w, http.StatusUnauthorized, authFailedMsg)
		return
	}

	now := time.Now().UTC().Format(timeFormat)
	if _, err := a.handle.Exec(`
		UPDATE users SET failed_login_attempts = 0, locked_until = NULL, last_login_at = ?
		WHERE id = ?`, now, id); err != nil {
		Error(w, http.StatusInternalServerError, "更新登录状态失败")
		return
	}

	token, err := auth.CreateSession(a.handle, id, clientIP(r), r.UserAgent(),
		sec.Session.Timeout, sec.Session.AbsoluteTimeout)
	if err != nil {
		Error(w, http.StatusInternalServerError, "创建会话失败")
		return
	}

	csrfToken, err := auth.NewCSRFToken()
	if err != nil {
		Error(w, http.StatusInternalServerError, "生成 CSRF token 失败")
		return
	}

	a.setAuthCookies(w, token, csrfToken)
	if a.cfg.Audit.Enabled && a.cfg.Audit.RecordLogin {
		WriteAudit(a.handle, id, body.Username, "login", "", "", "", clientIP(r), r.UserAgent())
	}
	resp := map[string]any{
		"id":           id,
		"username":     body.Username,
		"display_name": displayName,
		"role":         role,
		"csrf_token":   csrfToken,
	}
	if s := a.myPermissions(role); s != nil {
		resp["permissions"] = s
	}
	JSON(w, http.StatusOK, resp)
}

// Logout POST /api/auth/logout
func (a *Auth) Logout(w http.ResponseWriter, r *http.Request) {
	u := middleware.FromContextUser(r.Context())
	sess := middleware.FromContextSession(r.Context())
	if sess != nil {
		if err := auth.DeleteSessionByID(a.handle, sess.ID); err != nil {
			Error(w, http.StatusInternalServerError, "删除会话失败")
			return
		}
	}
	a.clearAuthCookies(w)
	if a.cfg.Audit.Enabled && a.cfg.Audit.RecordLogout && u != nil {
		WriteAudit(a.handle, u.ID, u.Username, "logout", "", "", "", clientIP(r), r.UserAgent())
	}
	JSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// Me GET /api/auth/me —— 当前用户完整个人信息（含角色）。
func (a *Auth) Me(w http.ResponseWriter, r *http.Request) {
	u := middleware.FromContextUser(r.Context())
	if u == nil {
		Error(w, http.StatusUnauthorized, "未登录")
		return
	}
	var (
		displayName, email, phone, role, status string
	)
	err := a.handle.QueryRow(`
		SELECT display_name, email, phone, role, status
		FROM users WHERE id = ?`, u.ID).
		Scan(&displayName, &email, &phone, &role, &status)
	if err != nil {
		Error(w, http.StatusInternalServerError, "查询用户信息失败")
		return
	}
	resp := map[string]any{
		"id":           u.ID,
		"username":     u.Username,
		"display_name": displayName,
		"email":        email,
		"phone":        phone,
		"role":         role,
		"status":       status,
	}
	if s := a.myPermissions(role); s != nil {
		resp["permissions"] = s
	}
	JSON(w, http.StatusOK, resp)
}

// MyPermissions GET /api/me/permissions —— 当前用户有效权限快照
// （登录响应缺失时的兜底拉取路径；权限变更后刷新页面也走这里）。
func (a *Auth) MyPermissions(w http.ResponseWriter, r *http.Request) {
	u := middleware.FromContextUser(r.Context())
	if u == nil {
		Error(w, http.StatusUnauthorized, "未登录")
		return
	}
	s, err := a.pm.Snapshot(a.handle, u.Role)
	if err != nil {
		Error(w, http.StatusInternalServerError, "构建权限快照失败")
		return
	}
	JSON(w, http.StatusOK, s)
}

// UpdateMe PUT /api/me —— 本人修改个人信息（姓名/邮箱/手机号，不含角色与状态）。
func (a *Auth) UpdateMe(w http.ResponseWriter, r *http.Request) {
	u := middleware.FromContextUser(r.Context())
	if u == nil {
		Error(w, http.StatusUnauthorized, "未登录")
		return
	}
	var body struct {
		DisplayName string `json:"display_name"`
		Email       string `json:"email"`
		Phone       string `json:"phone"`
	}
	if err := Decode(r, &body); err != nil {
		Error(w, http.StatusBadRequest, err.Error())
		return
	}
	// 姓名必填、手机号格式校验（与用户管理表单规则一致；邮箱选填）
	if strings.TrimSpace(body.DisplayName) == "" {
		Error(w, http.StatusBadRequest, "请填写姓名")
		return
	}
	if !phoneRE.MatchString(body.Phone) {
		Error(w, http.StatusBadRequest, "手机号格式不正确（1 开头的 11 位数字）")
		return
	}
	if !validEmail(body.Email) {
		Error(w, http.StatusBadRequest, "邮箱格式不正确")
		return
	}
	if _, err := a.handle.Exec(`
		UPDATE users SET display_name = ?, email = ?, phone = ?,
		                 updated_at = datetime('now')
		WHERE id = ?`,
		strings.TrimSpace(body.DisplayName), body.Email, body.Phone, u.ID); err != nil {
		Error(w, http.StatusInternalServerError, "更新个人信息失败")
		return
	}
	if a.cfg.Audit.Enabled && a.cfg.Audit.RecordDataChanges {
		WriteAudit(a.handle, u.ID, u.Username, "me:update", "user",
			strconvFormatInt(u.ID), "", clientIP(r), r.UserAgent())
	}
	JSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// ChangeMyPassword PUT /api/me/password —— 本人修改密码（需校验旧密码）。
func (a *Auth) ChangeMyPassword(w http.ResponseWriter, r *http.Request) {
	u := middleware.FromContextUser(r.Context())
	if u == nil {
		Error(w, http.StatusUnauthorized, "未登录")
		return
	}
	var body struct {
		OldPassword string `json:"old_password"`
		NewPassword string `json:"new_password"`
	}
	if err := Decode(r, &body); err != nil {
		Error(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := checkPasswordMinLen(body.NewPassword, a.cfg.Security.Password.MinLength); err != nil {
		Error(w, http.StatusBadRequest, err.Error())
		return
	}
	var hash string
	if err := a.handle.QueryRow(
		`SELECT password_hash FROM users WHERE id = ?`, u.ID).Scan(&hash); err != nil {
		Error(w, http.StatusInternalServerError, "查询用户失败")
		return
	}
	ok, err := auth.VerifyPassword(body.OldPassword, hash)
	if err != nil || !ok {
		Error(w, http.StatusBadRequest, "旧密码错误")
		return
	}
	newHash, err := auth.HashPassword(body.NewPassword, a.cfg.Security.PasswordHash)
	if err != nil {
		Error(w, http.StatusInternalServerError, "密码加密失败")
		return
	}
	if _, err := a.handle.Exec(`
		UPDATE users SET password_hash = ?, updated_at = datetime('now')
		WHERE id = ?`, newHash, u.ID); err != nil {
		Error(w, http.StatusInternalServerError, "修改密码失败")
		return
	}
	// 自改密成功后踢出本人其他会话：旧凭据即时失效；当前发起请求的会话豁免
	//（与管理员重置密码踢出目标用户全部会话不同，避免用户改密后自己被登出）
	if sess := middleware.FromContextSession(r.Context()); sess != nil {
		_, _ = a.handle.Exec(`DELETE FROM sessions WHERE user_id = ? AND id <> ?`, u.ID, sess.ID)
	}
	if a.cfg.Audit.Enabled && a.cfg.Audit.RecordDataChanges {
		WriteAudit(a.handle, u.ID, u.Username, "me:change_password", "user",
			strconvFormatInt(u.ID), "", clientIP(r), r.UserAgent())
	}
	JSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (a *Auth) auditLoginFailed(userID int64, username string, r *http.Request) {
	if a.cfg.Audit.Enabled && a.cfg.Audit.RecordFailedLogin {
		WriteAudit(a.handle, userID, username, "login_failed", "", "", "",
			clientIP(r), r.UserAgent())
	}
}

func (a *Auth) setAuthCookies(w http.ResponseWriter, sessionToken, csrfToken string) {
	sc := a.cfg.Security.Session
	http.SetCookie(w, &http.Cookie{
		Name:     sc.CookieName,
		Value:    sessionToken,
		Path:     "/",
		MaxAge:   int(sc.AbsoluteTimeout.Seconds()),
		Secure:   sc.CookieSecure,
		HttpOnly: sc.CookieHTTPOnly,
		SameSite: parseSameSite(sc.CookieSameSite),
	})
	// CSRF Cookie 需要前端 JS 可读，故 HttpOnly=false（double-submit）
	http.SetCookie(w, &http.Cookie{
		Name:     sc.CookieName + "_csrf",
		Value:    csrfToken,
		Path:     "/",
		MaxAge:   int(sc.AbsoluteTimeout.Seconds()),
		Secure:   sc.CookieSecure,
		HttpOnly: false,
		SameSite: parseSameSite(sc.CookieSameSite),
	})
}

func (a *Auth) clearAuthCookies(w http.ResponseWriter) {
	sc := a.cfg.Security.Session
	http.SetCookie(w, &http.Cookie{
		Name:     sc.CookieName,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		Secure:   sc.CookieSecure,
		HttpOnly: sc.CookieHTTPOnly,
		SameSite: parseSameSite(sc.CookieSameSite),
	})
	http.SetCookie(w, &http.Cookie{
		Name:     sc.CookieName + "_csrf",
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		Secure:   sc.CookieSecure,
		HttpOnly: false,
		SameSite: parseSameSite(sc.CookieSameSite),
	})
}

func parseSameSite(s string) http.SameSite {
	switch s {
	case "Strict":
		return http.SameSiteStrictMode
	case "Lax":
		return http.SameSiteLaxMode
	case "None":
		return http.SameSiteNoneMode
	default:
		return http.SameSiteDefaultMode
	}
}

// clientIP 取客户端 IP（去端口：RemoteAddr 对 TCP 恒为 host:port，
// 审计与限流均按纯 IP 记录）。
func clientIP(r *http.Request) string {
	if host, _, err := net.SplitHostPort(r.RemoteAddr); err == nil && host != "" {
		return host
	}
	return r.RemoteAddr
}
