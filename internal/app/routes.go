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
)

// newRouter 组装路由与中间件链。
func newRouter(cfg *config.Config, handle *sql.DB, licMgr *license.Manager) http.Handler {
	authH := api.NewAuth(cfg, handle)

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
	authed.Handle("POST /api/license", adminOnly(cfg, licH.Upload))
	// 应用展示配置（系统名称等，登录可读，无敏感信息）；sysH 声明见下方系统管理段
	authed.HandleFunc("GET /api/app-config", api.NewSystem(cfg, handle).AppConfig)
	authed.HandleFunc("PUT /api/me", authH.UpdateMe)
	authed.HandleFunc("PUT /api/me/password", authH.ChangeMyPassword)

	// 用户管理：运营管理员可管理普通用户账号（受限视角，handler 内校验层级）；
	// 全角色分配与系统管理员账号操作仅系统管理员（handler 内校验）
	usersH := api.NewUsers(cfg, handle)
	authed.Handle("GET /api/users", adminOnly(cfg, usersH.List))
	authed.Handle("POST /api/users", adminOnly(cfg, usersH.Create))
	authed.Handle("PUT /api/users/{id}", adminOnly(cfg, usersH.Update))
	authed.Handle("PUT /api/users/{id}/password", adminOnly(cfg, usersH.ResetPassword))
	authed.Handle("DELETE /api/users/{id}", adminOnly(cfg, usersH.Delete))

	// 信息类型（配置类功能仅系统管理员可操作）
	// List 为登录即可：动态菜单与填报页需要类型列表
	regH := api.NewRegistry(cfg, handle)
	authed.HandleFunc("GET /api/registry-types", regH.List)
	authed.Handle("POST /api/registry-types", systemAdminOnly(cfg, regH.Create))
	authed.Handle("PUT /api/registry-types/{id}", systemAdminOnly(cfg, regH.Update))
	authed.Handle("DELETE /api/registry-types/{id}", systemAdminOnly(cfg, regH.Delete))

	// 字段管理（写操作仅管理员；List 为登录即可：填报表单/列表渲染需要）
	fieldsH := api.NewFields(cfg, handle)
	authed.HandleFunc("GET /api/registry-types/{id}/fields", fieldsH.ListByType)
	authed.Handle("POST /api/registry-types/{id}/fields", adminOnly(cfg, fieldsH.Create))
	authed.Handle("PUT /api/registry-types/{id}/fields/sort", adminOnly(cfg, fieldsH.Sort))
	authed.Handle("PUT /api/fields/{id}", adminOnly(cfg, fieldsH.Update))
	authed.Handle("DELETE /api/fields/{id}", adminOnly(cfg, fieldsH.Delete))

	// 选项集/选项管理（写操作仅管理员；选项读取为登录即可：填报表单渲染需要）
	optsH := api.NewOptions(cfg, handle)
	authed.Handle("GET /api/option-sets", adminOnly(cfg, optsH.ListSets))
	authed.HandleFunc("GET /api/option-sets/{id}", optsH.GetSet)
	authed.Handle("POST /api/option-sets", adminOnly(cfg, optsH.CreateSet))
	authed.Handle("PUT /api/option-sets/{id}", adminOnly(cfg, optsH.UpdateSet))
	authed.Handle("DELETE /api/option-sets/{id}", adminOnly(cfg, optsH.DeleteSet))
	authed.HandleFunc("GET /api/option-sets/{id}/options", optsH.ListOptions)
	authed.Handle("POST /api/option-sets/{id}/options", adminOnly(cfg, optsH.CreateOptions))
	authed.Handle("PUT /api/option-sets/{id}/options/sort", adminOnly(cfg, optsH.Sort))
	authed.Handle("PUT /api/options/{id}", adminOnly(cfg, optsH.UpdateOption))
	authed.Handle("DELETE /api/options/{id}", adminOnly(cfg, optsH.DeleteOption))

	// 字段类型目录（登录即可：字段管理页与填报表单复用）
	authed.HandleFunc("GET /api/field-types", api.FieldTypesList)

	// 上传文件（登录即可：普通用户填报时也需要上传）
	uploadsH := api.NewUploads(cfg, handle)
	authed.HandleFunc("POST /api/uploads", uploadsH.Create)
	authed.HandleFunc("GET /api/uploads/{id}/content", uploadsH.Content)
	authed.HandleFunc("GET /api/uploads/batch-meta", uploadsH.BatchMeta)

	// 信息记录（登录即可：所有人可查看；编辑/删除仅限本人或管理员）
	entriesH := api.NewEntries(cfg, handle)
	authed.Handle("GET /api/registry-types/{id}/entries", http.HandlerFunc(entriesH.List))
	authed.Handle("POST /api/registry-types/{id}/entries", http.HandlerFunc(entriesH.Create))
	authed.Handle("GET /api/entries/{id}", http.HandlerFunc(entriesH.Get))
	authed.Handle("PUT /api/entries/{id}", http.HandlerFunc(entriesH.Update))
	authed.Handle("DELETE /api/entries/{id}", http.HandlerFunc(entriesH.Delete))
	// 导出 Excel / 批量删除（登录即可；批量删除服务端按记录归属校验）
	exportH := api.NewExport(entriesH)
	authed.HandleFunc("POST /api/registry-types/{id}/entries/export", exportH.Handler)
	authed.HandleFunc("POST /api/registry-types/{id}/entries/batch-delete", exportH.BatchDelete)
	// 详情页 Word 导出（打印口径所见即所得；权限与详情查看同口径）
	authed.HandleFunc("GET /api/entries/{id}/export/doc", exportH.EntryDoc)
	// 人员选择器数据源（user 类型字段用，登录即可）
	authed.HandleFunc("GET /api/users/options", entriesH.UserOptions)

	// 概览统计（用户排行仅管理员；汇总/趋势/分布/最近动态登录即可）
	statsH := api.NewStats(handle)
	authed.HandleFunc("GET /api/stats/summary", statsH.Summary)
	authed.HandleFunc("GET /api/stats/trend", statsH.Trend)
	authed.Handle("GET /api/stats/by-user", adminOnly(cfg, statsH.ByUser))
	authed.HandleFunc("GET /api/stats/distribution", statsH.Distribution)
	authed.HandleFunc("GET /api/stats/recent", statsH.Recent)

	// 系统管理（仅系统管理员）：审计日志 / 会话 / 备份 / 运行配置
	sysH := api.NewSystem(cfg, handle)
	auditH := api.NewAuditLogs(cfg, handle)
	authed.Handle("GET /api/audit-logs", systemAdminOnly(cfg, auditH.List))
	authed.Handle("GET /api/sessions", systemAdminOnly(cfg, sysH.Sessions))
	authed.Handle("DELETE /api/sessions/{id}", systemAdminOnly(cfg, sysH.KillSession))
	authed.Handle("GET /api/backups", systemAdminOnly(cfg, sysH.Backups))
	authed.Handle("POST /api/backups", systemAdminOnly(cfg, sysH.CreateBackup))
	authed.Handle("GET /api/backups/{name}/download", systemAdminOnly(cfg, sysH.DownloadBackup))
	authed.Handle("POST /api/backups/{name}/restore", systemAdminOnly(cfg, sysH.RestoreBackup))
	authed.Handle("GET /api/system/config", systemAdminOnly(cfg, sysH.Config))

	// 运行时设置（仅系统管理员）：在线可调的行为开关（信息数据可见性等）
	setH := api.NewSettings(cfg, handle)
	authed.Handle("GET /api/settings", systemAdminOnly(cfg, setH.Get))
	authed.Handle("PUT /api/settings", systemAdminOnly(cfg, setH.Update))

	// 状态查看（应用 + 系统两级快照）与维护动作（systemadmin）
	statusH := api.NewStatus(cfg, handle, metrics)
	authed.Handle("GET /api/system/stats", systemAdminOnly(cfg, statusH.Stats))
	maintenanceH := api.NewMaintenance(cfg, handle)
	authed.Handle("GET /api/maintenance/db/check", systemAdminOnly(cfg, maintenanceH.DBCheck))
	authed.Handle("POST /api/maintenance/db/wal-checkpoint", systemAdminOnly(cfg, maintenanceH.WALCheckpoint))
	authed.Handle("POST /api/maintenance/uploads/purge-orphans", systemAdminOnly(cfg, maintenanceH.PurgeOrphanUploads))
	authed.Handle("POST /api/maintenance/audit-logs/purge", systemAdminOnly(cfg, maintenanceH.PurgeAuditLogs))
	authed.Handle("POST /api/maintenance/db/vacuum", systemAdminOnly(cfg, maintenanceH.Vacuum))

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

// adminOnly 组合 handler 与运营管理员校验中间件（systemadmin / admin）。
func adminOnly(cfg *config.Config, h http.HandlerFunc) http.Handler {
	return middleware.Chain(h, middleware.RequireAdmin(cfg))
}

// systemAdminOnly 组合 handler 与系统管理员校验中间件。
func systemAdminOnly(cfg *config.Config, h http.HandlerFunc) http.Handler {
	return middleware.Chain(h, middleware.RequireSystemAdmin(cfg))
}
