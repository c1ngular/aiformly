package middleware

import (
	"context"
	"net/http"

	"database/sql"

	"github.com/c1ngular/aiformly/internal/auth"
	"github.com/c1ngular/aiformly/internal/config"
)

type ctxKey int

const (
	ctxKeyUser ctxKey = iota
	ctxKeySession
)

// Role 用户角色：systemadmin（系统管理员）/ admin（运营管理员）/ normal（普通用户）。
// systemadmin 全权（系统面 + 一切数据操作）；admin 持有特定权限（数据运营、
// 字段/选项维护、管理普通用户账号），且自身也是普通用户；normal 只能填报自己的数据。
const (
	RoleSystemAdmin = "systemadmin"
	RoleAdmin       = "admin"
	RoleNormal      = "normal"
)

// User 会话中间件注入的当前用户（含角色）。
type User struct {
	ID          int64
	Username    string
	DisplayName string
	Role        string
	IsBuiltin   bool
}

// IsSystemAdmin 是否系统管理员（全权）。
func (u *User) IsSystemAdmin() bool { return u.Role == RoleSystemAdmin }

// IsAdmin 是否运营管理员及以上（systemadmin / admin），即具备数据运营能力。
// 注意：权限判定已全面改走权限矩阵（RequireModule / permissions.Access），
// 本方法目前只有测试在用，无生产调用方——新增代码请勿依赖它做授权判定。
func (u *User) IsAdmin() bool { return u.Role == RoleSystemAdmin || u.Role == RoleAdmin }

// SessionInfo 当前服务端会话。
type SessionInfo = auth.Session

// FromContextUser 取当前用户，未登录时返回 nil。
func FromContextUser(ctx context.Context) *User {
	u, _ := ctx.Value(ctxKeyUser).(*User)
	return u
}

// ContextWithUser 注入用户到 context（Session 中间件同样使用该键；
// 导出供 handler 测试构造登录态请求）。
func ContextWithUser(ctx context.Context, u *User) context.Context {
	return context.WithValue(ctx, ctxKeyUser, u)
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
