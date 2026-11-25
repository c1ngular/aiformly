package app

import (
	"database/sql"
	"io/fs"
	"net/http"
	"strings"

	"gitea.f.lijiang.cn/ushow/dutymgr/frontend"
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

	// 选项集/选项管理
	optsH := api.NewOptions(cfg, handle)
	authed.Handle("GET /api/option-sets", perm(cfg, optsH.ListSets, "option:read"))
	authed.Handle("POST /api/option-sets", perm(cfg, optsH.CreateSet, "option:create"))
	authed.Handle("PUT /api/option-sets/{id}", perm(cfg, optsH.UpdateSet, "option:update"))
	authed.Handle("DELETE /api/option-sets/{id}", perm(cfg, optsH.DeleteSet, "option:delete"))
	authed.Handle("GET /api/option-sets/{id}/options", perm(cfg, optsH.ListOptions, "option:read"))
	authed.Handle("POST /api/option-sets/{id}/options", perm(cfg, optsH.CreateOptions, "option:create"))
	authed.Handle("PUT /api/option-sets/{id}/options/sort", perm(cfg, optsH.Sort, "option:update"))
	authed.Handle("PUT /api/options/{id}", perm(cfg, optsH.UpdateOption, "option:update"))
	authed.Handle("DELETE /api/options/{id}", perm(cfg, optsH.DeleteOption, "option:delete"))

	// 字段类型目录（登录即可：字段管理页与登记表单复用）
	authed.HandleFunc("GET /api/field-types", api.FieldTypesList)

	// 上传文件（内容预览/下载登录即可；上传需 upload:create 权限）
	uploadsH := api.NewUploads(cfg, handle)
	authed.Handle("POST /api/uploads", perm(cfg, uploadsH.Create, "upload:create"))
	authed.HandleFunc("GET /api/uploads/{id}/content", uploadsH.Content)

	// TODO: 后续在此注册 options / entries 等受保护端点

	mux.Handle("/api/", middleware.Chain(authed,
		middleware.Session(cfg, handle),
		middleware.CSRF(cfg),
	))

	// 内嵌前端（SPA，history 路由模式）
	distFS, err := fs.Sub(frontend.FS, "dist")
	if err != nil {
		panic("内嵌前端资源缺失: " + err.Error())
	}
	mux.Handle("/", newSPAHandler(distFS))

	return middleware.SecurityHeaders(cfg)(mux)
}

// newSPAHandler 服务内嵌前端：命中文件直接返回；未命中回退 index.html（history 路由）。
// 哈希命名的 assets 长缓存，入口与其余路径禁止缓存。
func newSPAHandler(distFS fs.FS) http.Handler {
	fileServer := http.FileServerFS(distFS)
	indexHTML, err := fs.ReadFile(distFS, "index.html")
	if err != nil {
		panic("内嵌前端缺少 index.html: " + err.Error())
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/assets/") {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		} else {
			w.Header().Set("Cache-Control", "no-cache")
		}
		if r.URL.Path != "/" {
			if f, err := distFS.Open(strings.TrimPrefix(r.URL.Path, "/")); err == nil {
				f.Close()
				fileServer.ServeHTTP(w, r)
				return
			}
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(indexHTML)
	})
}

// perm 组合 handler 与权限校验中间件。
func perm(cfg *config.Config, h http.HandlerFunc, code string) http.Handler {
	return middleware.Chain(h, middleware.RequirePermission(cfg, code))
}
