package api

import (
	"database/sql"
	"errors"
	"net/http"
	"strings"
	"time"

	"gitea.f.lijiang.cn/ushow/dutymgr/internal/auth"
	"gitea.f.lijiang.cn/ushow/dutymgr/internal/config"
	"gitea.f.lijiang.cn/ushow/dutymgr/internal/middleware"
)

const timeFormat = "2006-01-02T15:04:05Z07:00"

// Auth 认证相关接口。
type Auth struct {
	cfg    *config.Config
	handle *sql.DB
}

func NewAuth(cfg *config.Config, handle *sql.DB) *Auth {
	return &Auth{cfg: cfg, handle: handle}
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
	if errors.Is(err, sql.ErrNoRows) {
		a.auditLoginFailed(0, body.Username, r)
		Error(w, http.StatusUnauthorized, "用户名或密码错误")
		return
	}
	if err != nil {
		Error(w, http.StatusInternalServerError, "查询用户失败")
		return
	}

	sec := a.cfg.Security
	if status != "active" {
		Error(w, http.StatusForbidden, "账号已停用")
		return
	}
	if lockedUntil.Valid && lockedUntil.String != "" {
		if t, e := time.Parse(timeFormat, lockedUntil.String); e == nil && time.Now().UTC().Before(t) {
			Error(w, http.StatusUnauthorized, "账号已锁定，请稍后再试")
			return
		}
	}

	ok, err := auth.VerifyPassword(body.Password, hash)
	if err != nil || !ok {
		newAttempts := attempts + 1
		var locked any
		if newAttempts >= sec.Login.MaxAttempts {
			locked = time.Now().UTC().Add(sec.Login.LockDuration).Format(timeFormat)
		}
		_, _ = a.handle.Exec(`
			UPDATE users SET failed_login_attempts = ?, locked_until = ? WHERE id = ?`,
			newAttempts, locked, id)
		a.auditLoginFailed(id, body.Username, r)
		Error(w, http.StatusUnauthorized, "用户名或密码错误")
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
	JSON(w, http.StatusOK, map[string]any{
		"id":           id,
		"username":     body.Username,
		"display_name": displayName,
		"role":         role,
		"csrf_token":   csrfToken,
	})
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
	JSON(w, http.StatusOK, map[string]any{
		"id":           u.ID,
		"username":     u.Username,
		"display_name": displayName,
		"email":        email,
		"phone":        phone,
		"role":         role,
		"status":       status,
	})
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
	if len(body.NewPassword) < 6 {
		Error(w, http.StatusBadRequest, "新密码长度至少 6 位")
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

func clientIP(r *http.Request) string {
	return r.RemoteAddr
}
