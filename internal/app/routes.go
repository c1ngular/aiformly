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

// 路由授权声明。
//
// 背景：授权原先靠「注册时选了 HandleFunc 还是 Handle(moduleOnly(...))」隐式表达，
// 两者外观几乎一样，漏配一条就是一条无守卫端点（历史上附件下载三个端点、
// 概览统计四个端点就是这样裸奔的）。现在每条路由必须显式声明授权要求，
// 并由 routes_guard_test.go 逐条核对——新增路由未声明或未复核即测试失败。

// guardKind 路由授权要求分类。
type guardKind string

const (
	// guardPublic 无认证公开端点（health/login/theme/favicon/logo）。
	guardPublic guardKind = "public"
	// guardSession 仅会话校验，授权由 handler 内部收口。
	// note 必填，且必须在 routes_guard_test.go 的 reviewedSessionRoutes 中列明。
	guardSession guardKind = "session"
	// guardModule 权限矩阵 module:action 守卫。
	guardModule guardKind = "module"
)

// routeSpec 一条路由的授权声明。
type routeSpec struct {
	Method  string
	Pattern string
	Guard   guardKind
	Module  string
	Action  string
	Note    string
}

// routeRegistry 收集路由声明并注册到对应 mux。
type routeRegistry struct {
	public *http.ServeMux
	authed *http.ServeMux
	cfg    *config.Config
	pm     *permissions.Manager
	specs  []routeSpec
}

func (rr *routeRegistry) record(s routeSpec, h http.HandlerFunc) {
	rr.specs = append(rr.specs, s)
	switch s.Guard {
	case guardPublic:
		rr.public.HandleFunc(s.Method+" "+s.Pattern, h)
	case guardSession:
		rr.authed.HandleFunc(s.Method+" "+s.Pattern, h)
	case guardModule:
		rr.authed.Handle(s.Method+" "+s.Pattern,
			middleware.Chain(h, middleware.RequireModule(rr.cfg, rr.pm, s.Module, s.Action)))
	}
}

// Public 公开端点（无认证）。
func (rr *routeRegistry) Public(method, pattern string, h http.HandlerFunc) {
	rr.record(routeSpec{Method: method, Pattern: pattern, Guard: guardPublic}, h)
}

// Session 仅会话校验。note 必须说明 handler 内部如何收口授权
// （例如「按 internal/policy 解析 view 作用域，deny 403」）。
func (rr *routeRegistry) Session(method, pattern, note string, h http.HandlerFunc) {
	rr.record(routeSpec{Method: method, Pattern: pattern, Guard: guardSession, Note: note}, h)
}

// Module 权限矩阵守卫：module:action 为 deny 时 403。
func (rr *routeRegistry) Module(method, pattern, module, action string, h http.HandlerFunc) {
	rr.record(routeSpec{
		Method: method, Pattern: pattern, Guard: guardModule,
		Module: module, Action: action,
	}, h)
}

// newRouter 组装路由与中间件链。pm 为权限矩阵（模块级 role × module × action，
// internal/permissions），启动前已完成迁移与加载。
// 返回 handler 与路由声明表（后者供 routes_guard_test.go 核对授权声明完整性）。
func newRouter(cfg *config.Config, handle *sql.DB, licMgr *license.Manager, pm *permissions.Manager) (http.Handler, *routeRegistry) {
	// 流量计数器（状态页展示；进程生命周期内有效）
	metrics := middleware.NewRequestMetrics(time.Now())

	rr := &routeRegistry{
		public: http.NewServeMux(),
		authed: http.NewServeMux(),
		cfg:    cfg,
		pm:     pm,
	}

	// ---------- 公开端点（无认证） ----------
	// 深度健康检查：真实探测 DB，状态码 200/503 即语义
	rr.Public("GET", "/api/health", api.NewHealth(cfg, handle).Health)
	// 登录是唯一公开写端点（无会话）
	rr.Public("POST", "/api/auth/login", api.NewAuth(cfg, handle, pm).Login)
	// 界面主题预设：登录页同样需要主题；CSS 无敏感信息
	rr.Public("GET", "/theme.css", api.NewTheme(cfg).Serve)
	// 登录页品牌信息：未登录即可读（系统名称/公司名称/Logo 路由地址），无敏感信息；
	// 与 theme.css/logo 同理——登录页展示部署品牌所需（版本/密码策略等仍在登录后的 /api/app-config）
	sysH := api.NewSystem(cfg, handle)
	rr.Public("GET", "/api/brand", sysH.Brand)
	// 每部署品牌图标/Logo：仅在配置时接管；未配置时由 SPA 静态服务返回内嵌缺省
	if cfg.App.FaviconFile != "" {
		rr.Public("GET", "/favicon.svg", api.NewFavicon(cfg).Serve)
	}
	if cfg.App.LogoFile != "" {
		rr.Public("GET", "/logo", api.NewLogo(cfg).Serve)
	}

	// ---------- 会话自身 ----------
	authH := api.NewAuth(cfg, handle, pm)
	rr.Session("GET", "/api/auth/me", "返回当前用户与权限快照；仅本人身份信息", authH.Me)
	rr.Session("POST", "/api/auth/logout", "只注销本人会话", authH.Logout)
	rr.Session("PUT", "/api/me", "只改本人资料", authH.UpdateMe)
	rr.Session("PUT", "/api/me/password", "只改本人密码（成功后踢本人其他会话）", authH.ChangeMyPassword)
	rr.Session("GET", "/api/me/permissions", "返回本人有效权限快照", authH.MyPermissions)

	// ---------- 授权 ----------
	// 状态：全体用户的横幅/灰按钮需要 state。续期上传：管理员即可——上传是唯一
	// 应用内授权操作，坏文件 400 拒收且旧授权不受影响，无伪造签名能力即无风险，
	// 系统管理员缺席时运营管理员可续期；且为只读模式豁免端点（续期通道永不被锁）。
	licH := api.NewLicense(licMgr)
	rr.Session("GET", "/api/license", "授权状态只读，无敏感信息", licH.Get)
	rr.Module("POST", "/api/license", "license", "admin", licH.Upload)

	// ---------- 应用展示配置 ----------
	rr.Session("GET", "/api/app-config", "系统名称/版本/主题等展示配置，无敏感信息", sysH.AppConfig)

	// ---------- 我的填报 / 全局搜索（handler 内按 policy 逐类型收口） ----------
	rr.Session("GET", "/api/me/entries/summary",
		"本人数据聚合；类型可见性经 internal/policy 逐类型解析（deny 剔除，停用/归档类型的历史仍可见）",
		api.NewMe(handle, pm).Summary)
	rr.Session("GET", "/api/search",
		"跨类型检索；权限后置于 MATCH，由 internal/policy 解析可见类型集合（deny 剔除/own 限本人）",
		api.NewSearch(handle, pm).Search)

	// ---------- 用户管理 ----------
	// 受限视角与角色分配层级仍在 handler 内校验——那是身份规则，不是能力格子。
	usersH := api.NewUsers(cfg, handle, pm)
	rr.Module("GET", "/api/users", "users", "view", usersH.List)
	rr.Module("POST", "/api/users", "users", "admin", usersH.Create)
	rr.Module("PUT", "/api/users/{id}", "users", "admin", usersH.Update)
	rr.Module("PUT", "/api/users/{id}/password", "users", "admin", usersH.ResetPassword)
	rr.Module("DELETE", "/api/users/{id}", "users", "admin", usersH.Delete)

	// ---------- 信息类型 ----------
	regH := api.NewRegistry(cfg, handle, pm)
	rr.Session("GET", "/api/registry-types",
		"动态菜单与填报页需要类型列表；handler 按 view 作用域过滤（deny 剔除；非类型管理视角另剔除停用/归档）", regH.List)
	rr.Module("POST", "/api/registry-types", "type_admin", "admin", regH.Create)
	rr.Module("PUT", "/api/registry-types/{id}", "type_admin", "admin", regH.Update)
	rr.Module("DELETE", "/api/registry-types/{id}", "type_admin", "admin", regH.Delete)
	rr.Session("GET", "/api/registry-types/{id}/workflow",
		"状态定义与当前用户可执行流转；handler 校验 view 非 deny，allowed 服务端算好", regH.Workflow)

	// ---------- 字段管理 ----------
	fieldsH := api.NewFields(cfg, handle, pm)
	rr.Session("GET", "/api/registry-types/{id}/fields",
		"填报表单/列表渲染需要字段定义；handler 校验该类型 view 非 deny（deny 类型不泄漏字段配置）",
		fieldsH.ListByType)
	rr.Module("POST", "/api/registry-types/{id}/fields", "field_admin", "admin", fieldsH.Create)
	rr.Module("PUT", "/api/registry-types/{id}/fields/sort", "field_admin", "admin", fieldsH.Sort)
	rr.Module("PUT", "/api/fields/{id}", "field_admin", "admin", fieldsH.Update)
	rr.Module("DELETE", "/api/fields/{id}", "field_admin", "admin", fieldsH.Delete)

	// ---------- 选项集 ----------
	// 三个管理读端点（列表/详情/选项）统一收口到 option_admin.admin：它们是管理
	// 视图，对非管理员开放等于给了任意登录用户枚举全部选项集的手段。
	// 填报表单渲染改走专用端点 GET /api/registry-types/{id}/options——
	// 按类型 view 作用域收口，用户只能拿到自己看得见的类型所引用的选项。
	optsH := api.NewOptions(cfg, handle, pm)
	rr.Session("GET", "/api/registry-types/{id}/options",
		"填报表单渲染专用：handler 校验该类型 view 非 deny，只返回该类型字段引用的选项集",
		optsH.OptionsForType)
	rr.Module("GET", "/api/option-sets", "option_admin", "admin", optsH.ListSets)
	rr.Module("GET", "/api/option-sets/{id}", "option_admin", "admin", optsH.GetSet)
	rr.Module("GET", "/api/option-sets/{id}/options", "option_admin", "admin", optsH.ListOptions)
	rr.Module("POST", "/api/option-sets", "option_admin", "admin", optsH.CreateSet)
	rr.Module("PUT", "/api/option-sets/{id}", "option_admin", "admin", optsH.UpdateSet)
	rr.Module("DELETE", "/api/option-sets/{id}", "option_admin", "admin", optsH.DeleteSet)
	rr.Module("POST", "/api/option-sets/{id}/options", "option_admin", "admin", optsH.CreateOptions)
	rr.Module("PUT", "/api/option-sets/{id}/options/sort", "option_admin", "admin", optsH.Sort)
	rr.Module("PUT", "/api/options/{id}", "option_admin", "admin", optsH.UpdateOption)
	rr.Module("DELETE", "/api/options/{id}", "option_admin", "admin", optsH.DeleteOption)

	// 字段类型目录：字段管理页与填报表单复用，无敏感信息
	rr.Session("GET", "/api/field-types", "字段类型目录（静态元数据）", api.FieldTypesList)

	// ---------- 附件 ----------
	// 上传：填报时需要（先上传再保存记录）。
	// 下载/元数据：handler 内经 internal/policy 收口——上传者本人，
	// 或存在对该用户可见的引用记录；无权一律 404（不成为 id 枚举探针）。
	uploadsH := api.NewUploads(cfg, handle, pm)
	rr.Session("POST", "/api/uploads", "上传文件本身不绑定记录；落盘后由填报提交建立引用", uploadsH.Create)
	rr.Session("GET", "/api/uploads/{id}/content",
		"internal/policy.CanAccessUpload：上传者本人 OR 存在可见引用记录；无权 404", uploadsH.Content)
	rr.Session("GET", "/api/uploads/batch-meta",
		"同 content；不可访问的 id 静默剔除，不泄漏存在性", uploadsH.BatchMeta)

	// ---------- 信息记录 ----------
	// 全部经 entries 的 viewScope/entryScope（内部走 internal/policy）：
	// 类型级覆盖 > 模块矩阵；类型不存在一律 deny，生命周期叠加在作用域之上
	// （停用禁 create，归档禁 create/update/delete 与工作流流转）。
	entriesH := api.NewEntries(cfg, handle, pm)
	rr.Session("GET", "/api/registry-types/{id}/entries",
		"handler 按 policy 解析 view 作用域：deny 403 / own 强制 created_by / all 放行", entriesH.List)
	rr.Session("POST", "/api/registry-types/{id}/entries",
		"handler 按 policy 解析 create 作用域：deny 403", entriesH.Create)
	rr.Session("GET", "/api/entries/{id}",
		"handler 按 policy 解析 view 作用域：deny 403 / own 仅本人", entriesH.Get)
	rr.Session("PUT", "/api/entries/{id}",
		"handler 按 policy 解析 update 作用域 + locked 状态拦截", entriesH.Update)
	rr.Session("DELETE", "/api/entries/{id}",
		"handler 按 policy 解析 delete 作用域 + locked 状态拦截", entriesH.Delete)
	rr.Session("POST", "/api/entries/{id}/transition",
		"五步链：view 非 deny → 类型未归档 → workflow.transition 矩阵 → 类型级 transitions.roles → to 合法", entriesH.Transition)

	// 导出 Excel / 批量删除 / Word 导出：handler 内与查看同口径（view+export 双重校验）
	exportH := api.NewExport(entriesH)
	rr.Session("POST", "/api/registry-types/{id}/entries/export",
		"handler 双重校验 view 与 export 作用域（防 view=deny+export=allow 泄漏）；只读态豁免端点", exportH.Handler)
	rr.Session("POST", "/api/registry-types/{id}/entries/batch-delete",
		"handler 校验 delete 作用域与逐条归属 + locked 状态", exportH.BatchDelete)
	rr.Session("GET", "/api/entries/{id}/export/doc",
		"handler 校验 view 作用域（与详情查看同口径）", exportH.EntryDoc)

	// 人员选择器数据源（user 类型字段用）：仅 id/display_name（不返回 username）
	rr.Session("GET", "/api/users/options", "人员字段下拉数据源，仅返回活跃用户的公开标识", entriesH.UserOptions)

	// ---------- 概览统计 ----------
	// 五个端点统一按 entries.view 作用域收口（Stats.scopeClause）：global 的含义是
	// 「你能看到的全部」而非系统全量；type_id 只能指向可见类型（否则 403，
	// 防逐类型探测 deny 类型记录数）。
	statsH := api.NewStats(handle, pm)
	rr.Session("GET", "/api/stats/summary",
		"按 view 作用域计数；type_id 限定为可见类型（不可见 → 403）", statsH.Summary)
	rr.Session("GET", "/api/stats/trend",
		"按 view 作用域计数；type_id 限定为可见类型（不可见 → 403）", statsH.Trend)
	rr.Module("GET", "/api/stats/by-user", "users", "view", statsH.ByUser)
	rr.Session("GET", "/api/stats/distribution",
		"暴露选项值分布（可反推敏感取值）：handler 按 policy 校验字段所属类型 view 作用域，own 追加 created_by",
		statsH.Distribution)
	rr.Session("GET", "/api/stats/recent",
		"暴露记录内容摘要：handler 按 policy 逐类型解析 view 作用域，deny 剔除、own 限本人",
		statsH.Recent)

	// ---------- 系统管理 ----------
	auditH := api.NewAuditLogs(cfg, handle)
	rr.Module("GET", "/api/audit-logs", "system", "admin", auditH.List)
	rr.Module("GET", "/api/sessions", "system", "admin", sysH.Sessions)
	rr.Module("DELETE", "/api/sessions/{id}", "system", "admin", sysH.KillSession)
	rr.Module("GET", "/api/backups", "backups", "admin", sysH.Backups)
	rr.Module("POST", "/api/backups", "backups", "admin", sysH.CreateBackup)
	rr.Module("GET", "/api/backups/{name}/download", "backups", "admin", sysH.DownloadBackup)
	rr.Module("POST", "/api/backups/{name}/restore", "backups", "admin", sysH.RestoreBackup)
	rr.Module("GET", "/api/system/config", "system", "admin", sysH.Config)

	// 运行时设置（在线可调的行为开关）
	setH := api.NewSettings(cfg, handle)
	rr.Module("GET", "/api/settings", "system", "admin", setH.Get)
	rr.Module("PUT", "/api/settings", "system", "admin", setH.Update)

	// 状态查看（应用 + 系统两级快照）与维护动作
	statusH := api.NewStatus(cfg, handle, metrics)
	rr.Module("GET", "/api/system/stats", "system", "admin", statusH.Stats)
	maintenanceH := api.NewMaintenance(cfg, handle)
	rr.Module("GET", "/api/maintenance/db/check", "system", "admin", maintenanceH.DBCheck)
	rr.Module("POST", "/api/maintenance/db/wal-checkpoint", "system", "admin", maintenanceH.WALCheckpoint)
	rr.Module("POST", "/api/maintenance/uploads/purge-orphans", "system", "admin", maintenanceH.PurgeOrphanUploads)
	rr.Module("POST", "/api/maintenance/audit-logs/purge", "system", "admin", maintenanceH.PurgeAuditLogs)
	rr.Module("POST", "/api/maintenance/db/vacuum", "system", "admin", maintenanceH.Vacuum)
	rr.Module("POST", "/api/maintenance/search/rebuild", "system", "admin", maintenanceH.RebuildSearch)

	// ---------- 权限矩阵 ----------
	// 授权规则统一为「不能授予自己没有的权限」（逐格 Covers 校验 + ControlledModules
	// 管辖范围，取代角色固定时期的「admin 只能写 normal 行」特例）；不可改自己所属角色行。
	permH := api.NewPermissions(cfg, handle, pm)
	rr.Module("GET", "/api/permissions", "perm_admin", "admin", permH.Get)
	rr.Module("PUT", "/api/permissions", "perm_admin", "admin", permH.Update)

	// ---------- 角色 ----------
	// 列表：users.admin 或 perm_admin.admin 之一（handler 内校验，建号要选角色、
	// 改矩阵要选行）；增删改：perm_admin.admin。新角色 deny-by-default。
	rolesH := api.NewRoles(cfg, handle, pm)
	rr.Session("GET", "/api/roles",
		"handler 校验 users.admin 或 perm_admin.admin 之一；仅暴露角色 key/名称",
		rolesH.List)
	rr.Module("POST", "/api/roles", "perm_admin", "admin", rolesH.Create)
	rr.Module("PUT", "/api/roles/{key}", "perm_admin", "admin", rolesH.Update)
	rr.Module("DELETE", "/api/roles/{key}", "perm_admin", "admin", rolesH.Delete)

	rr.public.Handle("/api/", middleware.Chain(rr.authed,
		middleware.Session(cfg, handle),
		middleware.CSRF(cfg),
		// 只读守卫置于链尾：expired 时拦截写方法（豁免续期/登出/导出），
		// 语义为最高优先级行为降级
		middleware.ReadOnly(licMgr),
	))

	// 内嵌前端（SPA，history 路由模式）
	distFS, err := fs.Sub(frontend.FS, "dist")
	if err != nil {
		panic("内嵌前端资源缺失: " + err.Error())
	}
	rr.public.Handle("/", newSPAHandler(distFS))

	handler := middleware.BodyLimit(cfg)(middleware.SecurityHeaders(cfg)(middleware.Counters(metrics)(rr.public)))
	return handler, rr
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
