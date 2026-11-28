package middleware

import (
	"encoding/json"
	"net/http"

	"github.com/c1ngular/aiformly/internal/license"
)

// ReadOnly 授权只读守卫：license expired 状态下拦截写方法（POST/PUT/PATCH/DELETE），
// 豁免续期与登出通道（license.WriteExemptPaths）。API 层是唯一可信执行点，
// 前端灰按钮仅为展示层。响应体 error 前缀 license_expired_readonly 供前端识别渲染。
func ReadOnly(mgr *license.Manager) Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if isWriteMethod(r.Method) &&
				mgr.State() == license.StateExpired &&
				!license.WriteExemptPaths[r.URL.Path] {
				w.Header().Set("Content-Type", "application/json; charset=utf-8")
				w.WriteHeader(http.StatusForbidden)
				_ = json.NewEncoder(w).Encode(map[string]string{
					"error":   "license_expired_readonly",
					"message": "系统授权已过期，当前为只读模式：可查看与导出数据，暂不能填报。请联系系统管理员续期授权",
				})
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// isWriteMethod 判定是否为写方法。
func isWriteMethod(method string) bool {
	switch method {
	case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		return true
	}
	return false
}
