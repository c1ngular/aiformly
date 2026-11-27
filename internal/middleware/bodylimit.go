package middleware

import (
	"net/http"

	"gitea.f.lijiang.cn/ushow/dutymgr/internal/config"
)

// BodyLimit 全局请求体硬上限：所有接口（含未认证的登录）统一封顶，
// 防超大 body 造成内存/带宽资源耗尽。上传接口在此之下再按
// max_file_size+64KiB 收紧，故上限取值须不小于上传硬上限
// （见 app.yaml limits.max_request_body_size 注释）。
func BodyLimit(cfg *config.Config) Middleware {
	limit := int64(cfg.Limits.MaxRequestBodySize)
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if limit > 0 && r.Body != nil {
				r.Body = http.MaxBytesReader(w, r.Body, limit)
			}
			next.ServeHTTP(w, r)
		})
	}
}
