// Package middleware 提供标准库风格的 HTTP 中间件。
package middleware

import (
	"encoding/json"
	"net/http"
)

// Middleware 标准中间件签名。
type Middleware func(http.Handler) http.Handler

// Chain 按 given 顺序包裹 h：Chain(h, a, b) 请求先经过 a 再经过 b。
func Chain(h http.Handler, mws ...Middleware) http.Handler {
	for i := len(mws) - 1; i >= 0; i-- {
		h = mws[i](h)
	}
	return h
}

// writeError 输出统一错误结构（与 api.Error 保持一致，避免反向依赖）。
func writeError(w http.ResponseWriter, status int, message string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": message})
}
