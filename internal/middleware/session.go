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

// User 会话中间件注入的当前用户（含角色与权限码）。
type User struct {
	ID          int64
	Username    string
	DisplayName string
	Roles       []string
	Permissions []string
}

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

// Session 校验会话 Cookie，加载用户（含角色/权限）注入 context，并滑动续期。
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
				SELECT id, username, display_name, status
				FROM users WHERE id = ?`,
				sess.UserID).Scan(&u.ID, &u.Username, &u.DisplayName, &status)
			if err != nil || status != "active" {
				writeError(w, http.StatusUnauthorized, "账号不可用")
				return
			}

			u.Roles, err = loadRoles(handle, u.ID)
			if err != nil {
				writeError(w, http.StatusInternalServerError, "加载角色失败")
				return
			}
			u.Permissions, err = loadPermissions(handle, u.ID)
			if err != nil {
				writeError(w, http.StatusInternalServerError, "加载权限失败")
				return
			}

			_ = auth.TouchSession(handle, sess, cfg.Security.Session.Timeout)

			ctx := context.WithValue(r.Context(), ctxKeyUser, &u)
			ctx = context.WithValue(ctx, ctxKeySession, sess)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

func loadRoles(handle *sql.DB, userID int64) ([]string, error) {
	rows, err := handle.Query(`
		SELECT r.code FROM roles r
		JOIN user_roles ur ON ur.role_id = r.id
		WHERE ur.user_id = ?`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return collectStrings(rows)
}

func loadPermissions(handle *sql.DB, userID int64) ([]string, error) {
	rows, err := handle.Query(`
		SELECT DISTINCT p.code FROM permissions p
		JOIN role_permissions rp ON rp.permission_id = p.id
		JOIN user_roles ur ON ur.role_id = rp.role_id
		WHERE ur.user_id = ?`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return collectStrings(rows)
}

func collectStrings(rows *sql.Rows) ([]string, error) {
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}
