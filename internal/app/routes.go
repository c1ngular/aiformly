package app

import (
	"database/sql"
	"net/http"

	"gitea.f.lijiang.cn/ushow/dutymgr/internal/api"
	"gitea.f.lijiang.cn/ushow/dutymgr/internal/config"
	"gitea.f.lijiang.cn/ushow/dutymgr/internal/middleware"
)

// newRouter 组装路由与中间件链。
func newRouter(cfg *config.Config, handle *sql.DB) http.Handler {
	authH := api.NewAuth(cfg, handle)

	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/health", func(w http.ResponseWriter, r *http.Request) {
		api.JSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	// 登录是唯一公开端点（无会话）
	mux.HandleFunc("POST /api/auth/login", authH.Login)

	// 受会话保护的端点
	authed := http.NewServeMux()
	authed.HandleFunc("GET /api/auth/me", authH.Me)
	authed.HandleFunc("POST /api/auth/logout", authH.Logout)

	// 登记类型
	regH := api.NewRegistry(cfg, handle)
	authed.Handle("GET /api/registry-types", perm(cfg, regH.List, "registry_type:read"))
	authed.Handle("POST /api/registry-types", perm(cfg, regH.Create, "registry_type:create"))
	authed.Handle("PUT /api/registry-types/{id}", perm(cfg, regH.Update, "registry_type:update"))
	authed.Handle("DELETE /api/registry-types/{id}", perm(cfg, regH.Delete, "registry_type:delete"))

	// 字段管理
	fieldsH := api.NewFields(cfg, handle)
	authed.Handle("GET /api/registry-types/{id}/fields", perm(cfg, fieldsH.ListByType, "field:read"))
	authed.Handle("POST /api/registry-types/{id}/fields", perm(cfg, fieldsH.Create, "field:create"))
	authed.Handle("PUT /api/registry-types/{id}/fields/sort", perm(cfg, fieldsH.Sort, "field:update"))
	authed.Handle("PUT /api/fields/{id}", perm(cfg, fieldsH.Update, "field:update"))
	authed.Handle("DELETE /api/fields/{id}", perm(cfg, fieldsH.Delete, "field:delete"))

	// 选项集（字段关联下拉用，完整 CRUD 后续实现）
	optsH := api.NewOptions(cfg, handle)
	authed.Handle("GET /api/option-sets", perm(cfg, optsH.List, "option:read"))

	// TODO: 后续在此注册 options / entries 等受保护端点

	mux.Handle("/api/", middleware.Chain(authed,
		middleware.Session(cfg, handle),
		middleware.CSRF(cfg),
	))

	return middleware.SecurityHeaders(cfg)(mux)
}

// perm 组合 handler 与权限校验中间件。
func perm(cfg *config.Config, h http.HandlerFunc, code string) http.Handler {
	return middleware.Chain(h, middleware.RequirePermission(cfg, code))
}
