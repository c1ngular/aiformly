package app

import (
	"database/sql"
	"io/fs"
	"net/http"
	"strings"
	"time"

	"github.com/c1ngular/aiformly/frontend"
	"github.com/c1ngular/aiformly/internal/api"
	"github.com/c1ngular/aiformly/internal/config"
	"github.com/c1ngular/aiformly/internal/license"
	"github.com/c1ngular/aiformly/internal/middleware"
	"github.com/c1ngular/aiformly/internal/permissions"
)

// newRouter 组装路由与中间件链。pm 为权限矩阵（模块级 role × module × action，
// internal/permissions），启动前已完成迁移与加载。
func newRouter(cfg *config.Config, handle *sql.DB, licMgr *license.Manager, pm *permissions.Manager) http.Handler {
	authH := api.NewAuth(cfg, handle, pm)

	// 流量计数器（状态页展示；进程生命周期内有效）
	metrics := middleware.NewRequestMetrics(time.Now())

	mux := http.NewServeMux()
	// 深度健康检查（公开无认证）：真实探测 DB，状态码 200/503 即语义
	healthH := api.NewHealth(cfg, handle)
	mux.HandleFunc("GET /api/health", healthH.Health)
	// 登录是唯一公开端点（无会话）
	mux.HandleFunc("POST /api/auth/login", authH.Login)
	// 界面主题预设（公开无认证）：登录页同样需要主题；CSS 无敏感信息
	mux.HandleFunc("GET /theme.css", api.NewTheme(cfg).Serve)
	// 每部署品牌图标（公开无认证）：仅在配置 app.favicon_file 时接管；
	// 未配置时由下方 SPA 静态服务直接返回内嵌缺省图标
	if cfg.App.FaviconFile != "" {
		mux.HandleFunc("GET /favicon.svg", api.NewFavicon(cfg).Serve)
	}
	// 每部署品牌 Logo（公开无认证）：仅在配置 app.logo_file 时接管；
	// 未配置时前端按 app-config 的 logo_url 空值仅展示文字名称
	if cfg.App.LogoFile != "" {
		mux.HandleFunc("GET /logo", api.NewLogo(cfg).Serve)
	}

	// 受会话保护的端点
	authed := http.NewServeMux()
	authed.HandleFunc("GET /api/auth/me", authH.Me)
	authed.HandleFunc("POST /api/auth/logout", authH.Logout)
	// 授权状态（登录即可：全体用户的横幅/灰按钮需要 state）与续期上传（管理员即可：
	// 上传是唯一应用内授权操作，坏文件 400 拒收且旧授权不受影响，无伪造签名能力即无
	// 风险，系统管理员缺席时运营管理员可续期；且为只读模式豁免端点——续期通道永不被锁，
	// 见 docs/license_design.md §4）
	licH := api.NewLicense(licMgr)
	authed.HandleFunc("GET /api/license", licH.Get)
	authed.Handle("POST /api/license", moduleOnly(cfg, pm, "license", "admin", licH.Upload))
	// 应用展示配置（系统名称等，登录可读，无敏感信息）；sysH 声明见下方系统管理段
	authed.HandleFunc("GET /api/app-config", api.NewSystem(cfg, handle).AppConfig)
	authed.HandleFunc("PUT /api/me", authH.UpdateMe)
	authed.HandleFunc("PUT /api/me/password", authH.ChangeMyPassword)
	// 有效权限快照（前端路由守卫/菜单/按钮的唯一数据源）
	authed.HandleFunc("GET /api/me/permissions", authH.MyPermissions)
	// 我的填报聚合（登录即可：本人数据按类型汇总，类型可见性与列表页同口径）
	authed.HandleFunc("GET /api/me/entries/summary", api.NewMe(handle, pm).Summary)
	// 全局搜索（登录即可：跨类型关键字检索，类型可见性与列表页同口径，
	// 权限后置于 MATCH 由服务端过滤，docs/search_design.md §6）
	authed.HandleFunc("GET /api/search", api.NewSearch(handle, pm).Search)

	// 用户管理：按矩阵 users.view / users.admin 校验（受限视角与角色分配
	// 层级仍在 handler 内校验——那是身份规则，不是能力格子）
	usersH := api.NewUsers(cfg, handle)
	authed.Handle("GET /api/users", moduleOnly(cfg, pm, "users", "view", usersH.List))
	authed.Handle("POST /api/users", moduleOnly(cfg, pm, "users", "admin", usersH.Create))
	authed.Handle("PUT /api/users/{id}", moduleOnly(cfg, pm, "users", "admin", usersH.Update))
	authed.Handle("PUT /api/users/{id}/password", moduleOnly(cfg, pm, "users", "admin", usersH.ResetPassword))
	authed.Handle("DELETE /api/users/{id}", moduleOnly(cfg, pm, "users", "admin", usersH.Delete))

	// 信息类型（按矩阵 type_admin.admin 校验）
	// List 为登录即可：动态菜单与填报页需要类型列表
	regH := api.NewRegistry(cfg, handle, pm)
	authed.HandleFunc("GET /api/registry-types", regH.List)
	authed.Handle("POST /api/registry-types", moduleOnly(cfg, pm, "type_admin", "admin", regH.Create))
	authed.Handle("PUT /api/registry-types/{id}", moduleOnly(cfg, pm, "type_admin", "admin", regH.Update))
	authed.Handle("DELETE /api/registry-types/{id}", moduleOnly(cfg, pm, "type_admin", "admin", regH.Delete))
	// 工作流状态定义 + 当前用户可执行的流转（登录 + view 非 deny；allowed 已算好）
	authed.HandleFunc("GET /api/registry-types/{id}/workflow", regH.Workflow)

	// 字段管理（按矩阵 field_admin.admin 校验；List 为登录即可：填报表单/列表渲染需要）
	fieldsH := api.NewFields(cfg, handle)
	authed.HandleFunc("GET /api/registry-types/{id}/fields", fieldsH.ListByType)
	authed.Handle("POST /api/registry-types/{id}/fields", moduleOnly(cfg, pm, "field_admin", "admin", fieldsH.Create))
	authed.Handle("PUT /api/registry-types/{id}/fields/sort", moduleOnly(cfg, pm, "field_admin", "admin", fieldsH.Sort))
	authed.Handle("PUT /api/fields/{id}", moduleOnly(cfg, pm, "field_admin", "admin", fieldsH.Update))
	authed.Handle("DELETE /api/fields/{id}", moduleOnly(cfg, pm, "field_admin", "admin", fieldsH.Delete))

	// 选项集/选项管理（按矩阵 option_admin.admin 校验；选项读取为登录即可：填报表单渲染需要）
	optsH := api.NewOptions(cfg, handle)
	authed.Handle("GET /api/option-sets", moduleOnly(cfg, pm, "option_admin", "admin", optsH.ListSets))
	authed.HandleFunc("GET /api/option-sets/{id}", optsH.GetSet)
	authed.Handle("POST /api/option-sets", moduleOnly(cfg, pm, "option_admin", "admin", optsH.CreateSet))
	authed.Handle("PUT /api/option-sets/{id}", moduleOnly(cfg, pm, "option_admin", "admin", optsH.UpdateSet))
	authed.Handle("DELETE /api/option-sets/{id}", moduleOnly(cfg, pm, "option_admin", "admin", optsH.DeleteSet))
	authed.HandleFunc("GET /api/option-sets/{id}/options", optsH.ListOptions)
	authed.Handle("POST /api/option-sets/{id}/options", moduleOnly(cfg, pm, "option_admin", "admin", optsH.CreateOptions))
	authed.Handle("PUT /api/option-sets/{id}/options/sort", moduleOnly(cfg, pm, "option_admin", "admin", optsH.Sort))
	authed.Handle("PUT /api/options/{id}", moduleOnly(cfg, pm, "option_admin", "admin", optsH.UpdateOption))
	authed.Handle("DELETE /api/options/{id}", moduleOnly(cfg, pm, "option_admin", "admin", optsH.DeleteOption))

	// 字段类型目录（登录即可：字段管理页与填报表单复用）
	authed.HandleFunc("GET /api/field-types", api.FieldTypesList)

	// 上传文件（登录即可：普通用户填报时也需要上传）
	uploadsH := api.NewUploads(cfg, handle)
	authed.HandleFunc("POST /api/uploads", uploadsH.Create)
	authed.HandleFunc("GET /api/uploads/{id}/content", uploadsH.Content)
	authed.HandleFunc("GET /api/uploads/batch-meta", uploadsH.BatchMeta)

	// 信息记录（登录即可；矩阵 entries.* + 类型级覆盖在 handler 内按作用域校验）
	entriesH := api.NewEntries(cfg, handle, pm)
	authed.Handle("GET /api/registry-types/{id}/entries", http.HandlerFunc(entriesH.List))
	authed.Handle("POST /api/registry-types/{id}/entries", http.HandlerFunc(entriesH.Create))
	authed.Handle("GET /api/entries/{id}", http.HandlerFunc(entriesH.Get))
	authed.Handle("PUT /api/entries/{id}", http.HandlerFunc(entriesH.Update))
	authed.Handle("DELETE /api/entries/{id}", http.HandlerFunc(entriesH.Delete))
	// 工作流流转（四步链校验在 handler 内，docs/workflow_design.md §3）
	authed.HandleFunc("POST /api/entries/{id}/transition", http.HandlerFunc(entriesH.Transition))
	// 导出 Excel / 批量删除（导出/删除权限由矩阵 entries.export/delete 决定，
	// 批量删除服务端按作用域校验记录归属）
	exportH := api.NewExport(entriesH)
	authed.HandleFunc("POST /api/registry-types/{id}/entries/export", exportH.Handler)
	authed.HandleFunc("POST /api/registry-types/{id}/entries/batch-delete", exportH.BatchDelete)
	// 详情页 Word 导出（打印口径所见即所得；权限与详情查看同口径）
	authed.HandleFunc("GET /api/entries/{id}/export/doc", exportH.EntryDoc)
	// 人员选择器数据源（user 类型字段用，登录即可）
	authed.HandleFunc("GET /api/users/options", entriesH.UserOptions)

	// 概览统计（用户排行按矩阵 users.view；汇总/趋势/分布登录即可）
	statsH := api.NewStats(handle, pm)
	authed.HandleFunc("GET /api/stats/summary", statsH.Summary)
	authed.HandleFunc("GET /api/stats/trend", statsH.Trend)
	authed.Handle("GET /api/stats/by-user", moduleOnly(cfg, pm, "users", "view", statsH.ByUser))
	authed.HandleFunc("GET /api/stats/distribution", statsH.Distribution)
	authed.HandleFunc("GET /api/stats/recent", statsH.Recent)

	// 系统管理（按矩阵 system.admin）：审计日志 / 会话 / 备份 / 运行配置
	sysH := api.NewSystem(cfg, handle)
	auditH := api.NewAuditLogs(cfg, handle)
	authed.Handle("GET /api/audit-logs", moduleOnly(cfg, pm, "system", "admin", auditH.List))
	authed.Handle("GET /api/sessions", moduleOnly(cfg, pm, "system", "admin", sysH.Sessions))
	authed.Handle("DELETE /api/sessions/{id}", moduleOnly(cfg, pm, "system", "admin", sysH.KillSession))
	authed.Handle("GET /api/backups", moduleOnly(cfg, pm, "backups", "admin", sysH.Backups))
	authed.Handle("POST /api/backups", moduleOnly(cfg, pm, "backups", "admin", sysH.CreateBackup))
	authed.Handle("GET /api/backups/{name}/download", moduleOnly(cfg, pm, "backups", "admin", sysH.DownloadBackup))
	authed.Handle("POST /api/backups/{name}/restore", moduleOnly(cfg, pm, "backups", "admin", sysH.RestoreBackup))
	authed.Handle("GET /api/system/config", moduleOnly(cfg, pm, "system", "admin", sysH.Config))

	// 运行时设置（按矩阵 system.admin）：在线可调的行为开关（信息数据可见性等）
	setH := api.NewSettings(cfg, handle)
	authed.Handle("GET /api/settings", moduleOnly(cfg, pm, "system", "admin", setH.Get))
	authed.Handle("PUT /api/settings", moduleOnly(cfg, pm, "system", "admin", setH.Update))

	// 状态查看（应用 + 系统两级快照）与维护动作（按矩阵 system.admin）
	statusH := api.NewStatus(cfg, handle, metrics)
	authed.Handle("GET /api/system/stats", moduleOnly(cfg, pm, "system", "admin", statusH.Stats))
	maintenanceH := api.NewMaintenance(cfg, handle)
	authed.Handle("GET /api/maintenance/db/check", moduleOnly(cfg, pm, "system", "admin", maintenanceH.DBCheck))
	authed.Handle("POST /api/maintenance/db/wal-checkpoint", moduleOnly(cfg, pm, "system", "admin", maintenanceH.WALCheckpoint))
	authed.Handle("POST /api/maintenance/uploads/purge-orphans", moduleOnly(cfg, pm, "system", "admin", maintenanceH.PurgeOrphanUploads))
	authed.Handle("POST /api/maintenance/audit-logs/purge", moduleOnly(cfg, pm, "system", "admin", maintenanceH.PurgeAuditLogs))
	authed.Handle("POST /api/maintenance/db/vacuum", moduleOnly(cfg, pm, "system", "admin", maintenanceH.Vacuum))
	authed.Handle("POST /api/maintenance/search/rebuild", moduleOnly(cfg, pm, "system", "admin", maintenanceH.RebuildSearch))

	// 权限矩阵（读取按 perm_admin.admin；保存的行级层级在 handler 内校验：
	// admin 仅可写 user 行，systemadmin 可写 admin/user 行）
	permH := api.NewPermissions(cfg, handle, pm)
	authed.Handle("GET /api/permissions", moduleOnly(cfg, pm, "perm_admin", "admin", permH.Get))
	authed.Handle("PUT /api/permissions", moduleOnly(cfg, pm, "perm_admin", "admin", permH.Update))

	mux.Handle("/api/", middleware.Chain(authed,
		middleware.Session(cfg, handle),
		middleware.CSRF(cfg),
		// 只读守卫置于链尾：expired 时拦截写方法（豁免续期/登出），语义为最高优先级行为降级
		middleware.ReadOnly(licMgr),
	))

	// 内嵌前端（SPA，history 路由模式）
	distFS, err := fs.Sub(frontend.FS, "dist")
	if err != nil {
		panic("内嵌前端资源缺失: " + err.Error())
	}
	mux.Handle("/", newSPAHandler(distFS))

	return middleware.BodyLimit(cfg)(middleware.SecurityHeaders(cfg)(middleware.Counters(metrics)(mux)))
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

// moduleOnly 组合 handler 与权限矩阵模块动作校验。
func moduleOnly(cfg *config.Config, pm *permissions.Manager, module, action string, h http.HandlerFunc) http.Handler {
	return middleware.Chain(h, middleware.RequireModule(cfg, pm, module, action))
}
