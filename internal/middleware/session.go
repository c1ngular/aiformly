package middleware

import (
	"context"
	"net/http"

	"database/sql"

	"gitea.f.lijiang.cn/ushow/dutymgr/internal/auth"
	"gitea.f.lijiang.cn/ushow/dutymgr/internal/config"
)

type ctxKey int

const (
	ctxKeyUser ctxKey = iota
	ctxKeySession
)

// Role 用户角色：superadmin（超级管理员）/ admin（管理员）/ normal（普通用户）。
// superadmin 独占类型/用户/系统管理；admin 负责数据运营与字段/选项维护；
// normal 只能登记自己的数据。
const (
	RoleSuperAdmin = "superadmin"
	RoleAdmin      = "admin"
	RoleNormal     = "normal"
	// RoleBuiltin 内置管理员登录名（不可删除/停用/降级），不是角色值
	RoleBuiltin = "admin"
)

// User 会话中间件注入的当前用户（含角色）。
type User struct {
	ID          int64
	Username    string
	DisplayName string
	Role        string
	IsBuiltin   bool
}

// IsSuperAdmin 是否超级管理员。
func (u *User) IsSuperAdmin() bool { return u.Role == RoleSuperAdmin }

// IsAdmin 是否管理员及以上（superadmin / admin），即具备数据运营能力。
func (u *User) IsAdmin() bool { return u.Role == RoleSuperAdmin || u.Role == RoleAdmin }

// SessionInfo 当前服务端会话。
type SessionInfo = auth.Session

// FromContextUser 取当前用户，未登录时返回 nil。
func FromContextUser(ctx context.Context) *User {
	u, _ := ctx.Value(ctxKeyUser).(*User)
	return u
}

// FromContextSession 取当前会话，未登录时返回 nil。
func FromContextSession(ctx context.Context) *SessionInfo {
	s, _ := ctx.Value(ctxKeySession).(*SessionInfo)
	return s
}

// Session 校验会话 Cookie，加载用户（含角色）注入 context，并滑动续期。
func Session(cfg *config.Config, handle *sql.DB) Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			cookie, err := r.Cookie(cfg.Security.Session.CookieName)
			if err != nil || cookie.Value == "" {
				writeError(w, http.StatusUnauthorized, "未登录")
				return
			}

			sess, err := auth.GetSession(handle, cookie.Value)
			if err != nil {
				writeError(w, http.StatusUnauthorized, "会话无效或已过期")
				return
			}

			var u User
			var status string
			err = handle.QueryRow(`
				SELECT id, username, display_name, role, is_builtin, status
				FROM users WHERE id = ?`,
				sess.UserID).Scan(&u.ID, &u.Username, &u.DisplayName, &u.Role, &u.IsBuiltin, &status)
			if err != nil || status != "active" {
				writeError(w, http.StatusUnauthorized, "账号不可用")
				return
			}

			_ = auth.TouchSession(handle, sess, cfg.Security.Session.Timeout)

			ctx := context.WithValue(r.Context(), ctxKeyUser, &u)
			ctx = context.WithValue(ctx, ctxKeySession, sess)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}
