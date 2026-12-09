package app

import (
	"database/sql"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/c1ngular/aiformly/frontend"
	"github.com/c1ngular/aiformly/internal/config"
	"github.com/c1ngular/aiformly/internal/db"
	"github.com/c1ngular/aiformly/internal/license"
	"github.com/c1ngular/aiformly/internal/permissions"
	"github.com/c1ngular/aiformly/migrations"

	_ "modernc.org/sqlite"
)

// 路由授权声明完整性门禁。
//
// 动机：授权原先靠「注册时选了 HandleFunc 还是 Handle(moduleOnly(...))」隐式表达，
// 两者外观几乎一样，漏配一条就是一条无守卫端点——历史上附件下载 3 个端点、
// 概览统计 4 个端点就是这样裸奔的，靠人工 review 没发现。
//
// 本测试把「新增路由必须显式声明授权并经复核」变成 CI 门禁：
// 每条 session 级路由都必须出现在 reviewedSessionRoutes 中并给出理由，
// 新增未列入清单的 session 路由会让测试失败，强制作者做出有意识的授权决定。

// reviewedSessionRoutes 已复核的「仅会话」路由及其授权收口方式。
// 新增条目时必须写清 handler 内部如何收口——写不出来就说明该加守卫。
var reviewedSessionRoutes = map[string]string{
	// —— 会话自身：只涉及本人身份，无越权面 ——
	"GET /api/auth/me":        "返回当前用户与权限快照，仅本人身份信息",
	"POST /api/auth/logout":   "只注销本人会话",
	"PUT /api/me":             "只改本人资料",
	"PUT /api/me/password":    "只改本人密码，成功后踢本人其他会话",
	"GET /api/me/permissions": "返回本人有效权限快照",
	"GET /api/license":        "授权状态只读，无敏感信息",
	"GET /api/app-config":     "展示配置（系统名称/版本/主题），无敏感信息",
	"GET /api/field-types":    "字段类型目录，静态元数据",
	"GET /api/users/options":  "人员字段下拉数据源，仅 id+display_name（不含登录标识）",
	"GET /api/roles":          "handler 校验 users.admin 或 perm_admin.admin 之一；仅角色 key/名称",
	// —— 读：handler 内经 internal/policy 逐类型收口 ——
	"GET /api/me/entries/summary":           "本人数据聚合；类型可见性经 policy 逐类型解析",
	"GET /api/search":                       "跨类型检索；可见类型集合由 policy 解析，权限后置于 MATCH",
	"GET /api/registry-types":               "类型列表；handler 按 view 作用域过滤（deny/停用剔除）",
	"GET /api/registry-types/{id}/workflow": "状态定义与可执行流转；handler 校验 view 非 deny",
	"GET /api/registry-types/{id}/fields":   "字段定义；handler 校验该类型 view 非 deny",
	// —— 填报表单渲染专用：按类型 view 作用域收口。选项集的三个管理读端点
	// （列表/详情/选项）已统一收口到 option_admin.admin，不再对非管理员开放 ——
	"GET /api/registry-types/{id}/options": "handler 校验该类型 view 非 deny，只返回该类型字段引用的选项",
	// —— 附件：handler 内经 policy.CanAccessUpload 收口 ——
	"POST /api/uploads":             "上传本身不绑定记录，落盘后由填报提交建立引用",
	"GET /api/uploads/{id}/content": "上传者本人 OR 存在可见引用记录；无权 404",
	"GET /api/uploads/batch-meta":   "同 content；不可访问的 id 静默剔除",
	// —— 信息记录：handler 内经 policy 解析作用域（类型覆盖 > 矩阵；停用/不存在 deny）——
	"GET /api/registry-types/{id}/entries":               "view 作用域：deny 403 / own 强制 created_by",
	"POST /api/registry-types/{id}/entries":              "create 作用域：deny 403",
	"GET /api/entries/{id}":                              "view 作用域：deny 403 / own 仅本人",
	"PUT /api/entries/{id}":                              "update 作用域 + locked 状态拦截",
	"DELETE /api/entries/{id}":                           "delete 作用域 + locked 状态拦截",
	"POST /api/entries/{id}/transition":                  "四步链：view → 矩阵总闸 → 类型级 roles → to 合法",
	"POST /api/registry-types/{id}/entries/export":       "view + export 双重校验；只读态豁免端点",
	"POST /api/registry-types/{id}/entries/batch-delete": "delete 作用域 + 逐条归属 + locked 状态",
	"GET /api/entries/{id}/export/doc":                   "view 作用域（与详情查看同口径）",
	// —— 概览统计：内容类按作用域收口，计数类全局但 type_id 限可见类型 ——
	"GET /api/stats/summary":      "纯计数，团队全局口径；type_id 限可见类型（防逐类型探测）",
	"GET /api/stats/trend":        "纯计数，团队全局口径；type_id 限可见类型",
	"GET /api/stats/distribution": "暴露选项值分布：按字段所属类型 view 作用域收口，own 追加 created_by",
	"GET /api/stats/recent":       "暴露记录内容摘要：逐类型解析 view 作用域，deny/停用剔除",
}

// reviewedPublicRoutes 已复核的公开（无认证）路由。
var reviewedPublicRoutes = map[string]string{
	"GET /api/health":      "深度健康检查，仅返回 200/503，无敏感信息",
	"POST /api/auth/login": "登录是唯一公开写端点",
	"GET /theme.css":       "主题 CSS，登录页同样需要，无敏感信息",
	"GET /api/brand":       "登录页品牌信息（系统名称/公司名称/Logo 路由地址），无敏感信息",
	"GET /favicon.svg":     "品牌图标（仅配置 favicon_file 时注册）",
	"GET /logo":            "品牌 Logo（仅配置 logo_file 时注册）",
}

func newGuardSpecs(t *testing.T) []routeSpec {
	t.Helper()
	if _, err := frontend.FS.Open("dist/index.html"); err != nil {
		t.Skip("内嵌前端未构建（dist 缺 index.html）：先 npm run build 再跑路由测试")
	}
	cfg, err := config.Load("../../config/app.yaml")
	if err != nil {
		t.Fatalf("加载配置: %v", err)
	}
	handle, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "guard.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { handle.Close() })
	if err := db.Migrate(handle, migrations.FS); err != nil {
		t.Fatalf("迁移: %v", err)
	}
	pm, err := permissions.NewManager(handle)
	if err != nil {
		t.Fatalf("加载权限矩阵: %v", err)
	}
	_, rr := newRouter(cfg, handle, license.NewManager(nil, cfg.License.File, nil), pm)
	specs := append([]routeSpec{}, rr.specs...)

	// 品牌路由按配置条件注册：再用带 favicon/logo 的配置装配一次，合并声明，
	// 否则这两条永远不在表里、反向核对会误报清单腐化。
	branded := *cfg
	branded.App.FaviconFile = "config/favicon.svg"
	branded.App.LogoFile = "config/logo.svg"
	_, rr2 := newRouter(&branded, handle, license.NewManager(nil, "", nil), pm)
	for _, s := range rr2.specs {
		if s.Pattern == "/favicon.svg" || s.Pattern == "/logo" {
			specs = append(specs, s)
		}
	}
	return specs
}

// TestRouteGuardsReviewed 每条路由的授权声明必须已经过复核。
func TestRouteGuardsReviewed(t *testing.T) {
	specs := newGuardSpecs(t)

	var unregisteredSession, unregisteredPublic []string
	seen := map[string]bool{}
	for _, s := range specs {
		key := s.Method + " " + s.Pattern
		if seen[key] {
			continue // 品牌路由在两次装配中各出现一次，合并后去重
		}
		seen[key] = true

		switch s.Guard {
		case guardSession:
			if s.Note == "" {
				t.Errorf("%s: session 路由必须给出 Note 说明 handler 内如何收口授权", key)
			}
			if _, ok := reviewedSessionRoutes[key]; !ok {
				unregisteredSession = append(unregisteredSession, key)
			}
		case guardPublic:
			if _, ok := reviewedPublicRoutes[key]; !ok {
				unregisteredPublic = append(unregisteredPublic, key)
			}
		case guardModule:
			if s.Module == "" || s.Action == "" {
				t.Errorf("%s: module 守卫必须同时给出 Module 与 Action", key)
			}
			if !permissions.ValidValue(s.Module, s.Action, permissions.ValueAllow) &&
				!permissions.ValidValue(s.Module, s.Action, permissions.ValueAll) {
				t.Errorf("%s: module:action=%s:%s 不在权限目录中（拼写错误？）", key, s.Module, s.Action)
			}
		default:
			t.Errorf("%s: 未知 guard %q", key, s.Guard)
		}
	}

	if len(unregisteredSession) > 0 {
		sort.Strings(unregisteredSession)
		t.Errorf("以下 session 路由未经复核（新增路由必须先确认授权收口方式，\n"+
			"再登记到 reviewedSessionRoutes）：\n  %s",
			strings.Join(unregisteredSession, "\n  "))
	}
	if len(unregisteredPublic) > 0 {
		sort.Strings(unregisteredPublic)
		t.Errorf("以下公开路由未经复核（登记到 reviewedPublicRoutes）：\n  %s",
			strings.Join(unregisteredPublic, "\n  "))
	}
}

// TestReviewedRoutesStillExist 反向核对：复核清单里不能有已删除的路由
// （否则清单会腐化，下次真新增路由时门禁失效）。
func TestReviewedRoutesStillExist(t *testing.T) {
	specs := newGuardSpecs(t)
	registered := map[string]bool{}
	for _, s := range specs {
		registered[s.Method+" "+s.Pattern] = true
	}

	var stale []string
	for key := range reviewedSessionRoutes {
		if !registered[key] {
			stale = append(stale, "session: "+key)
		}
	}
	for key := range reviewedPublicRoutes {
		if !registered[key] {
			stale = append(stale, "public: "+key)
		}
	}
	if len(stale) > 0 {
		sort.Strings(stale)
		t.Errorf("复核清单含已不存在的路由，请同步删除：\n  %s", strings.Join(stale, "\n  "))
	}
}
