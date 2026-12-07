package app

import (
	"database/sql"
	"fmt"
	"net/http"
	"testing"

	"github.com/c1ngular/aiformly/internal/license"
	"github.com/c1ngular/aiformly/internal/middleware"
	"github.com/c1ngular/aiformly/internal/permissions"
)

// 端点 × 角色矩阵：对 routes.go 声明的每条受保护路由，逐角色断言响应状态。
//
// 三层期望语义（与授权声明一一对应）：
//   - 未登录 → 一律 401（Session 中间件收口）；
//   - module 守卫 deny 的角色 → 恰好 403（RequireModule 收口）；
//   - 守卫放行的角色 → 期望具体状态码；个别依赖请求体校验的写端点用
//     codePass 通配（断言非 401/403，即守卫已放行、由 handler 自行校验）。
//
// 表驱动 + 完整性门禁：routes.go 新增受保护路由而未登记到本表时测试失败，
// 强制作者为每个角色做出有意识的期望决定（与 routes_guard_test.go 互补：
// 那边核对「授权声明是否存在」，这里核对「各角色实际响应是否符合声明」）。

// codePass 通配哨兵：守卫已放行，handler 可能因请求体/资源校验返回任意非 401/403 码。
const codePass = -1

// matrixRole 三个受测角色（与权限矩阵种子语义对应）。
var matrixRoles = []string{middleware.RoleNormal, middleware.RoleAdmin, middleware.RoleSystemAdmin}

// matrixRoute 一条受保护路由的期望表。target/body 按角色给出
// （路径参数指向各角色独立的种子资源，避免角色间互相污染状态）。
type matrixRoute struct {
	method string
	patten string                   // 与 routes.go 声明一致的 Pattern
	desc   string                   // 用例说明（中文）
	target func(roleIdx int) string // 实际请求路径（已解析路径参数）
	body   func(roleIdx int) string // 请求体（可空）
	want   map[string]int           // 角色 → 期望状态码（或 codePass）
}

// matrixRoutes 端点 × 角色期望矩阵（顺序即 routes.go 注册顺序）。
var matrixRoutes = []matrixRoute{
	// ---------- 会话自身 ----------
	{"GET", "/api/auth/me", "本人身份", func(int) string { return "/api/auth/me" }, nil,
		map[string]int{middleware.RoleNormal: 200, middleware.RoleAdmin: 200, middleware.RoleSystemAdmin: 200}},
	{"PUT", "/api/me", "改本人资料（手机号各角色唯一，均 200）", func(int) string { return "/api/me" },
		func(i int) string {
			return fmt.Sprintf(`{"display_name":"矩阵角色%d","phone":"1380000000%d"}`, i, i)
		},
		map[string]int{middleware.RoleNormal: 200, middleware.RoleAdmin: 200, middleware.RoleSystemAdmin: 200}},
	{"PUT", "/api/me/password", "改密（旧密码必错 → 400，证明会话已通过）", func(int) string { return "/api/me/password" },
		func(int) string {
			return `{"old_password":"wrong-old-password","new_password":"Matrix-New-Passw0rd-1"}`
		},
		map[string]int{middleware.RoleNormal: 400, middleware.RoleAdmin: 400, middleware.RoleSystemAdmin: 400}},
	{"GET", "/api/me/permissions", "本人权限快照", func(int) string { return "/api/me/permissions" }, nil,
		map[string]int{middleware.RoleNormal: 200, middleware.RoleAdmin: 200, middleware.RoleSystemAdmin: 200}},
	{"GET", "/api/license", "授权状态（登录即可）", func(int) string { return "/api/license" }, nil,
		map[string]int{middleware.RoleNormal: 200, middleware.RoleAdmin: 200, middleware.RoleSystemAdmin: 200}},
	{"GET", "/api/app-config", "展示配置", func(int) string { return "/api/app-config" }, nil,
		map[string]int{middleware.RoleNormal: 200, middleware.RoleAdmin: 200, middleware.RoleSystemAdmin: 200}},
	{"GET", "/api/me/entries/summary", "本人数据聚合", func(int) string { return "/api/me/entries/summary" }, nil,
		map[string]int{middleware.RoleNormal: 200, middleware.RoleAdmin: 200, middleware.RoleSystemAdmin: 200}},
	{"GET", "/api/search", "全局搜索（缺 q → 400，证明会话已通过）", func(int) string { return "/api/search" }, nil,
		map[string]int{middleware.RoleNormal: 400, middleware.RoleAdmin: 400, middleware.RoleSystemAdmin: 400}},

	// ---------- 授权（license.admin） ----------
	{"POST", "/api/license", "续期上传（license.file 未配置 → 400）", func(int) string { return "/api/license" }, nil,
		map[string]int{middleware.RoleNormal: 403, middleware.RoleAdmin: 400, middleware.RoleSystemAdmin: 400}},

	// ---------- 用户管理（users.view / users.admin） ----------
	{"GET", "/api/users", "用户列表", func(int) string { return "/api/users" }, nil,
		map[string]int{middleware.RoleNormal: 403, middleware.RoleAdmin: 200, middleware.RoleSystemAdmin: 200}},
	{"POST", "/api/users", "建号（各角色独立用户名/手机号）", func(int) string { return "/api/users" },
		func(i int) string {
			return fmt.Sprintf(`{"username":"matrix_user_%d","password":"Matrix-Passw0rd-123","display_name":"矩阵用户%d","phone":"1390000000%d","email":"","role":"normal"}`, i, i, i)
		},
		map[string]int{middleware.RoleNormal: 403, middleware.RoleAdmin: 200, middleware.RoleSystemAdmin: 200}},
	{"PUT", "/api/users/{id}", "改用户（各角色独立的 victim；role 必填）", func(i int) string { return fmt.Sprintf("/api/users/%d", victimUserID[i]) },
		func(i int) string {
			return fmt.Sprintf(`{"display_name":"矩阵victim改%d","phone":"1370000000%d","email":"","status":"active","role":"normal"}`, i, i)
		},
		map[string]int{middleware.RoleNormal: 403, middleware.RoleAdmin: 200, middleware.RoleSystemAdmin: 200}},
	{"PUT", "/api/users/{id}/password", "重置密码", func(i int) string { return fmt.Sprintf("/api/users/%d/password", victimUserID[i]) },
		func(int) string { return `{"new_password":"Victim-New-Passw0rd-9"}` },
		map[string]int{middleware.RoleNormal: 403, middleware.RoleAdmin: 200, middleware.RoleSystemAdmin: 200}},
	{"DELETE", "/api/users/{id}", "删用户（各角色独立的 victim）", func(i int) string { return fmt.Sprintf("/api/users/%d", victimUserID[i]) }, nil,
		map[string]int{middleware.RoleNormal: 403, middleware.RoleAdmin: 200, middleware.RoleSystemAdmin: 200}},

	// ---------- 信息类型（type_admin.admin 守卫；admin 种子 deny） ----------
	{"GET", "/api/registry-types", "类型列表（登录即可，按 view 作用域过滤）", func(int) string { return "/api/registry-types" }, nil,
		map[string]int{middleware.RoleNormal: 200, middleware.RoleAdmin: 200, middleware.RoleSystemAdmin: 200}},
	{"POST", "/api/registry-types", "建类型", func(int) string { return "/api/registry-types" },
		func(i int) string { return fmt.Sprintf(`{"code":"matrix_type_%d","name":"矩阵类型%d"}`, i, i) },
		map[string]int{middleware.RoleNormal: 403, middleware.RoleAdmin: 403, middleware.RoleSystemAdmin: 200}},
	{"PUT", "/api/registry-types/{id}", "改类型（共享种子类型 T）", func(int) string { return fmt.Sprintf("/api/registry-types/%d", seedTypeID) },
		func(int) string { return `{"name":"矩阵类型改"}` },
		map[string]int{middleware.RoleNormal: 403, middleware.RoleAdmin: 403, middleware.RoleSystemAdmin: 200}},
	{"DELETE", "/api/registry-types/{id}", "删类型（各角色独立的删除靶类型）", func(i int) string { return fmt.Sprintf("/api/registry-types/%d", delTypeID[i]) }, nil,
		map[string]int{middleware.RoleNormal: 403, middleware.RoleAdmin: 403, middleware.RoleSystemAdmin: 200}},
	{"GET", "/api/registry-types/{id}/workflow", "工作流定义（种子类型未启用 → 404，证明会话已通过）",
		func(int) string { return fmt.Sprintf("/api/registry-types/%d/workflow", seedTypeID) }, nil,
		map[string]int{middleware.RoleNormal: 404, middleware.RoleAdmin: 404, middleware.RoleSystemAdmin: 404}},

	// ---------- 字段管理（field_admin.admin） ----------
	{"GET", "/api/registry-types/{id}/fields", "字段列表（登录即可，view 非 deny）",
		func(int) string { return fmt.Sprintf("/api/registry-types/%d/fields", seedTypeID) }, nil,
		map[string]int{middleware.RoleNormal: 200, middleware.RoleAdmin: 200, middleware.RoleSystemAdmin: 200}},
	{"POST", "/api/registry-types/{id}/fields", "建字段", func(int) string { return fmt.Sprintf("/api/registry-types/%d/fields", seedTypeID) },
		func(i int) string {
			return fmt.Sprintf(`{"key":"matrix_f_%d","name":"矩阵字段%d","field_type":"text"}`, i, i)
		},
		map[string]int{middleware.RoleNormal: 403, middleware.RoleAdmin: 200, middleware.RoleSystemAdmin: 200}},
	{"PUT", "/api/registry-types/{id}/fields/sort", "字段排序（空列表 → 200）",
		func(int) string { return fmt.Sprintf("/api/registry-types/%d/fields/sort", seedTypeID) },
		func(int) string { return `{"ids":[]}` },
		map[string]int{middleware.RoleNormal: 403, middleware.RoleAdmin: 200, middleware.RoleSystemAdmin: 200}},
	{"PUT", "/api/fields/{id}", "改字段（不存在的字段 → 404）", func(int) string { return "/api/fields/999999" },
		func(int) string { return `{"key":"matrix_f_upd","name":"矩阵字段改","field_type":"text"}` },
		map[string]int{middleware.RoleNormal: 403, middleware.RoleAdmin: 404, middleware.RoleSystemAdmin: 404}},
	{"DELETE", "/api/fields/{id}", "删字段（不存在 → 404）", func(int) string { return "/api/fields/999999" }, nil,
		map[string]int{middleware.RoleNormal: 403, middleware.RoleAdmin: 404, middleware.RoleSystemAdmin: 404}},

	// ---------- 选项集（option_admin.admin） ----------
	{"GET", "/api/registry-types/{id}/options", "表单渲染专用选项（登录即可）",
		func(int) string { return fmt.Sprintf("/api/registry-types/%d/options", seedTypeID) }, nil,
		map[string]int{middleware.RoleNormal: 200, middleware.RoleAdmin: 200, middleware.RoleSystemAdmin: 200}},
	{"GET", "/api/option-sets", "选项集列表", func(int) string { return "/api/option-sets" }, nil,
		map[string]int{middleware.RoleNormal: 403, middleware.RoleAdmin: 200, middleware.RoleSystemAdmin: 200}},
	{"GET", "/api/option-sets/{id}", "选项集详情", func(int) string { return fmt.Sprintf("/api/option-sets/%d", readSetID) }, nil,
		map[string]int{middleware.RoleNormal: 403, middleware.RoleAdmin: 200, middleware.RoleSystemAdmin: 200}},
	{"GET", "/api/option-sets/{id}/options", "选项集的选项", func(int) string { return fmt.Sprintf("/api/option-sets/%d/options", readSetID) }, nil,
		map[string]int{middleware.RoleNormal: 403, middleware.RoleAdmin: 200, middleware.RoleSystemAdmin: 200}},
	{"POST", "/api/option-sets", "建选项集", func(int) string { return "/api/option-sets" },
		func(i int) string { return fmt.Sprintf(`{"code":"matrix_os_%d","name":"矩阵选项集%d"}`, i, i) },
		map[string]int{middleware.RoleNormal: 403, middleware.RoleAdmin: 200, middleware.RoleSystemAdmin: 200}},
	{"PUT", "/api/option-sets/{id}", "改选项集", func(i int) string { return fmt.Sprintf("/api/option-sets/%d", updSetID[i]) },
		func(int) string { return `{"name":"矩阵选项集改"}` },
		map[string]int{middleware.RoleNormal: 403, middleware.RoleAdmin: 200, middleware.RoleSystemAdmin: 200}},
	{"DELETE", "/api/option-sets/{id}", "删选项集（无引用 → 200）", func(i int) string { return fmt.Sprintf("/api/option-sets/%d", delSetID[i]) }, nil,
		map[string]int{middleware.RoleNormal: 403, middleware.RoleAdmin: 200, middleware.RoleSystemAdmin: 200}},
	{"POST", "/api/option-sets/{id}/options", "建选项", func(i int) string { return fmt.Sprintf("/api/option-sets/%d/options", optsSetID[i]) },
		func(int) string { return `{"items":[{"label":"选项丙","value":"bing"}]}` },
		map[string]int{middleware.RoleNormal: 403, middleware.RoleAdmin: 200, middleware.RoleSystemAdmin: 200}},
	{"PUT", "/api/option-sets/{id}/options/sort", "选项排序（空列表 → 200）",
		func(i int) string { return fmt.Sprintf("/api/option-sets/%d/options/sort", optsSetID[i]) },
		func(int) string { return `{"ids":[]}` },
		map[string]int{middleware.RoleNormal: 403, middleware.RoleAdmin: 200, middleware.RoleSystemAdmin: 200}},
	{"PUT", "/api/options/{id}", "改选项", func(i int) string { return fmt.Sprintf("/api/options/%d", putOptionID[i]) },
		func(int) string { return `{"label":"选项甲改","color":"#112233","enabled":true}` },
		map[string]int{middleware.RoleNormal: 403, middleware.RoleAdmin: 200, middleware.RoleSystemAdmin: 200}},
	{"DELETE", "/api/options/{id}", "删选项", func(i int) string { return fmt.Sprintf("/api/options/%d", delOptionID[i]) }, nil,
		map[string]int{middleware.RoleNormal: 403, middleware.RoleAdmin: 200, middleware.RoleSystemAdmin: 200}},

	// ---------- 字段类型目录 ----------
	{"GET", "/api/field-types", "字段类型目录（静态元数据）", func(int) string { return "/api/field-types" }, nil,
		map[string]int{middleware.RoleNormal: 200, middleware.RoleAdmin: 200, middleware.RoleSystemAdmin: 200}},

	// ---------- 附件 ----------
	{"POST", "/api/uploads", "上传（非 multipart → 400，证明会话已通过）", func(int) string { return "/api/uploads" }, nil,
		map[string]int{middleware.RoleNormal: 400, middleware.RoleAdmin: 400, middleware.RoleSystemAdmin: 400}},
	{"GET", "/api/uploads/{id}/content", "下载（不存在/无引用 → 404）", func(int) string { return "/api/uploads/999999/content" }, nil,
		map[string]int{middleware.RoleNormal: 404, middleware.RoleAdmin: 404, middleware.RoleSystemAdmin: 404}},
	{"GET", "/api/uploads/batch-meta", "批量元数据（缺 ids → 200 空数组）", func(int) string { return "/api/uploads/batch-meta" }, nil,
		map[string]int{middleware.RoleNormal: 200, middleware.RoleAdmin: 200, middleware.RoleSystemAdmin: 200}},

	// ---------- 信息记录（session 守卫，handler 内 policy 收口） ----------
	{"GET", "/api/registry-types/{id}/entries", "记录列表（view=all）",
		func(int) string { return fmt.Sprintf("/api/registry-types/%d/entries", seedTypeID) }, nil,
		map[string]int{middleware.RoleNormal: 200, middleware.RoleAdmin: 200, middleware.RoleSystemAdmin: 200}},
	{"POST", "/api/registry-types/{id}/entries", "填报（create=allow；类型无字段，空 values 可建）",
		func(int) string { return fmt.Sprintf("/api/registry-types/%d/entries", seedTypeID) },
		func(int) string { return `{}` },
		map[string]int{middleware.RoleNormal: 200, middleware.RoleAdmin: 200, middleware.RoleSystemAdmin: 200}},
	{"GET", "/api/entries/{id}", "记录详情（不存在 → 404）", func(int) string { return "/api/entries/999999" }, nil,
		map[string]int{middleware.RoleNormal: 404, middleware.RoleAdmin: 404, middleware.RoleSystemAdmin: 404}},
	{"PUT", "/api/entries/{id}", "改记录（不存在 → 404）", func(int) string { return "/api/entries/999999" },
		func(int) string { return `{"values":{}}` },
		map[string]int{middleware.RoleNormal: 404, middleware.RoleAdmin: 404, middleware.RoleSystemAdmin: 404}},
	{"DELETE", "/api/entries/{id}", "删记录（不存在 → 404）", func(int) string { return "/api/entries/999999" }, nil,
		map[string]int{middleware.RoleNormal: 404, middleware.RoleAdmin: 404, middleware.RoleSystemAdmin: 404}},
	{"POST", "/api/entries/{id}/transition", "状态流转（不存在 → 404）", func(int) string { return "/api/entries/999999/transition" },
		func(int) string { return `{"to":"x"}` },
		map[string]int{middleware.RoleNormal: 404, middleware.RoleAdmin: 404, middleware.RoleSystemAdmin: 404}},
	{"POST", "/api/registry-types/{id}/entries/export", "Excel 导出（filtered 模式 → 200 流式响应）",
		func(int) string { return fmt.Sprintf("/api/registry-types/%d/entries/export", seedTypeID) },
		func(int) string { return `{"mode":"filtered"}` },
		map[string]int{middleware.RoleNormal: 200, middleware.RoleAdmin: 200, middleware.RoleSystemAdmin: 200}},
	{"POST", "/api/registry-types/{id}/entries/batch-delete", "批量删除（空 ids → 400，证明会话已通过）",
		func(int) string { return fmt.Sprintf("/api/registry-types/%d/entries/batch-delete", seedTypeID) },
		func(int) string { return `{"ids":[]}` },
		map[string]int{middleware.RoleNormal: 400, middleware.RoleAdmin: 400, middleware.RoleSystemAdmin: 400}},
	{"GET", "/api/entries/{id}/export/doc", "Word 导出（不存在 → 404）", func(int) string { return "/api/entries/999999/export/doc" }, nil,
		map[string]int{middleware.RoleNormal: 404, middleware.RoleAdmin: 404, middleware.RoleSystemAdmin: 404}},
	{"GET", "/api/users/options", "人员字段下拉（登录即可）", func(int) string { return "/api/users/options" }, nil,
		map[string]int{middleware.RoleNormal: 200, middleware.RoleAdmin: 200, middleware.RoleSystemAdmin: 200}},

	// ---------- 概览统计 ----------
	{"GET", "/api/stats/summary", "汇总统计", func(int) string { return "/api/stats/summary" }, nil,
		map[string]int{middleware.RoleNormal: 200, middleware.RoleAdmin: 200, middleware.RoleSystemAdmin: 200}},
	{"GET", "/api/stats/trend", "趋势统计", func(int) string { return "/api/stats/trend" }, nil,
		map[string]int{middleware.RoleNormal: 200, middleware.RoleAdmin: 200, middleware.RoleSystemAdmin: 200}},
	{"GET", "/api/stats/by-user", "按人统计（users.view）", func(int) string { return "/api/stats/by-user" }, nil,
		map[string]int{middleware.RoleNormal: 403, middleware.RoleAdmin: 200, middleware.RoleSystemAdmin: 200}},
	{"GET", "/api/stats/distribution", "值分布（缺 field_id → 400）", func(int) string { return "/api/stats/distribution" }, nil,
		map[string]int{middleware.RoleNormal: 400, middleware.RoleAdmin: 400, middleware.RoleSystemAdmin: 400}},
	{"GET", "/api/stats/recent", "最近记录", func(int) string { return "/api/stats/recent" }, nil,
		map[string]int{middleware.RoleNormal: 200, middleware.RoleAdmin: 200, middleware.RoleSystemAdmin: 200}},

	// ---------- 系统管理（system.admin；admin 种子 deny） ----------
	{"GET", "/api/audit-logs", "审计日志", func(int) string { return "/api/audit-logs" }, nil,
		map[string]int{middleware.RoleNormal: 403, middleware.RoleAdmin: 403, middleware.RoleSystemAdmin: 200}},
	{"GET", "/api/sessions", "在线会话", func(int) string { return "/api/sessions" }, nil,
		map[string]int{middleware.RoleNormal: 403, middleware.RoleAdmin: 403, middleware.RoleSystemAdmin: 200}},
	{"DELETE", "/api/sessions/{id}", "踢会话（不存在 → 404）", func(int) string { return "/api/sessions/no-such-session" }, nil,
		map[string]int{middleware.RoleNormal: 403, middleware.RoleAdmin: 403, middleware.RoleSystemAdmin: 404}},
	{"GET", "/api/backups", "备份列表", func(int) string { return "/api/backups" }, nil,
		map[string]int{middleware.RoleNormal: 403, middleware.RoleAdmin: 403, middleware.RoleSystemAdmin: 200}},
	{"POST", "/api/backups", "手动备份（临时目录 → 200）", func(int) string { return "/api/backups" }, nil,
		map[string]int{middleware.RoleNormal: 403, middleware.RoleAdmin: 403, middleware.RoleSystemAdmin: 200}},
	{"GET", "/api/backups/{name}/download", "下载备份（合法名但文件缺失 → 404）",
		func(int) string { return "/api/backups/backup-20260101T000000.db/download" }, nil,
		map[string]int{middleware.RoleNormal: 403, middleware.RoleAdmin: 403, middleware.RoleSystemAdmin: 404}},
	{"POST", "/api/backups/{name}/restore", "恢复备份（合法名但文件缺失 → 500，handler 直接包装 RestoreBackup 错误）",
		func(int) string { return "/api/backups/backup-20260101T000000.db/restore" }, nil,
		map[string]int{middleware.RoleNormal: 403, middleware.RoleAdmin: 403, middleware.RoleSystemAdmin: 500}},
	{"GET", "/api/system/config", "系统配置", func(int) string { return "/api/system/config" }, nil,
		map[string]int{middleware.RoleNormal: 403, middleware.RoleAdmin: 403, middleware.RoleSystemAdmin: 200}},
	{"GET", "/api/settings", "运行时设置", func(int) string { return "/api/settings" }, nil,
		map[string]int{middleware.RoleNormal: 403, middleware.RoleAdmin: 403, middleware.RoleSystemAdmin: 200}},
	{"PUT", "/api/settings", "改设置", func(int) string { return "/api/settings" },
		func(int) string { return `{"backup_retention_days":60}` },
		map[string]int{middleware.RoleNormal: 403, middleware.RoleAdmin: 403, middleware.RoleSystemAdmin: 200}},
	{"GET", "/api/system/stats", "系统状态", func(int) string { return "/api/system/stats" }, nil,
		map[string]int{middleware.RoleNormal: 403, middleware.RoleAdmin: 403, middleware.RoleSystemAdmin: 200}},
	{"GET", "/api/maintenance/db/check", "DB 检查", func(int) string { return "/api/maintenance/db/check" }, nil,
		map[string]int{middleware.RoleNormal: 403, middleware.RoleAdmin: 403, middleware.RoleSystemAdmin: 200}},
	{"POST", "/api/maintenance/db/wal-checkpoint", "WAL 截断", func(int) string { return "/api/maintenance/db/wal-checkpoint" }, nil,
		map[string]int{middleware.RoleNormal: 403, middleware.RoleAdmin: 403, middleware.RoleSystemAdmin: 200}},
	{"POST", "/api/maintenance/uploads/purge-orphans", "孤儿附件清扫", func(int) string { return "/api/maintenance/uploads/purge-orphans" },
		func(int) string { return `{}` },
		map[string]int{middleware.RoleNormal: 403, middleware.RoleAdmin: 403, middleware.RoleSystemAdmin: 200}},
	{"POST", "/api/maintenance/audit-logs/purge", "审计日志清理", func(int) string { return "/api/maintenance/audit-logs/purge" },
		func(int) string { return `{}` },
		map[string]int{middleware.RoleNormal: 403, middleware.RoleAdmin: 403, middleware.RoleSystemAdmin: 200}},
	{"POST", "/api/maintenance/db/vacuum", "VACUUM", func(int) string { return "/api/maintenance/db/vacuum" }, nil,
		map[string]int{middleware.RoleNormal: 403, middleware.RoleAdmin: 403, middleware.RoleSystemAdmin: 200}},
	{"POST", "/api/maintenance/search/rebuild", "搜索索引重建", func(int) string { return "/api/maintenance/search/rebuild" }, nil,
		map[string]int{middleware.RoleNormal: 403, middleware.RoleAdmin: 403, middleware.RoleSystemAdmin: 200}},

	// ---------- 权限矩阵（perm_admin.admin） ----------
	{"GET", "/api/permissions", "矩阵读取", func(int) string { return "/api/permissions" }, nil,
		map[string]int{middleware.RoleNormal: 403, middleware.RoleAdmin: 200, middleware.RoleSystemAdmin: 200}},
	{"PUT", "/api/permissions", "矩阵保存（normal 行 workflow.transition 原值回写，无副作用）",
		func(int) string { return "/api/permissions" },
		func(int) string { return `{"role":"normal","cells":{"workflow.transition":"allow"}}` },
		map[string]int{middleware.RoleNormal: 403, middleware.RoleAdmin: 200, middleware.RoleSystemAdmin: 200}},

	// ---------- 角色（perm_admin.admin；列表 handler 内收口） ----------
	{"GET", "/api/roles", "角色列表（users.admin 或 perm_admin.admin 之一）", func(int) string { return "/api/roles" }, nil,
		map[string]int{middleware.RoleNormal: 403, middleware.RoleAdmin: 200, middleware.RoleSystemAdmin: 200}},
	{"POST", "/api/roles", "建角色", func(int) string { return "/api/roles" },
		func(i int) string { return fmt.Sprintf(`{"key":"matrix_role_%d","name":"矩阵角色%d"}`, i, i) },
		map[string]int{middleware.RoleNormal: 403, middleware.RoleAdmin: 201, middleware.RoleSystemAdmin: 201}},
	{"PUT", "/api/roles/{key}", "改角色名（各角色自建的自定义角色）", func(i int) string { return fmt.Sprintf("/api/roles/matrix_role_%d", i) },
		func(int) string { return `{"name":"矩阵角色改名"}` },
		map[string]int{middleware.RoleNormal: 403, middleware.RoleAdmin: 200, middleware.RoleSystemAdmin: 200}},
	{"DELETE", "/api/roles/{key}", "删角色（无用户引用的自定义角色）", func(i int) string { return fmt.Sprintf("/api/roles/matrix_role_%d", i) }, nil,
		map[string]int{middleware.RoleNormal: 403, middleware.RoleAdmin: 200, middleware.RoleSystemAdmin: 200}},

	// ---------- 会话注销（销毁会话，必须最后执行） ----------
	{"POST", "/api/auth/logout", "注销本人会话", func(int) string { return "/api/auth/logout" }, nil,
		map[string]int{middleware.RoleNormal: 200, middleware.RoleAdmin: 200, middleware.RoleSystemAdmin: 200}},
}

// 矩阵测试的共享种子 ID（包级变量仅在本文件测试内使用，各 Test 串行赋值）。
var (
	seedTypeID   int64             // 共享种子信息类型 T
	delTypeID    = map[int]int64{} // 各角色删除靶类型
	victimUserID = map[int]int64{} // 各角色的 PUT/改密/DELETE 靶用户
	readSetID    int64             // 选项集读端点共享种子
	updSetID     = map[int]int64{} // 各角色改选项集靶
	delSetID     = map[int]int64{} // 各角色删选项集靶
	optsSetID    = map[int]int64{} // 各角色建选项/排序靶
	putOptionID  = map[int]int64{} // 各角色改选项靶
	delOptionID  = map[int]int64{} // 各角色删选项靶
)

// mustExec 执行种子 SQL，失败即失败。
func mustExec(t *testing.T, handle *sql.DB, query string, args ...any) {
	t.Helper()
	if _, err := handle.Exec(query, args...); err != nil {
		t.Fatalf("种子 SQL %q: %v", query, err)
	}
}

// mustQueryInt 查询单值种子 ID。
func mustQueryInt(t *testing.T, handle *sql.DB, query string, args ...any) int64 {
	t.Helper()
	var id int64
	if err := handle.QueryRow(query, args...).Scan(&id); err != nil {
		t.Fatalf("种子查询 %q: %v", query, err)
	}
	return id
}

// seedMatrixData 灌入矩阵测试所需的最小数据：一个共享类型 + 各角色独立的
// 删除靶/用户/选项集。所有管理读端点借此返回 200 而非 404/500。
func seedMatrixData(t *testing.T, handle *sql.DB) {
	t.Helper()

	mustExec(t, handle, `
		INSERT INTO registry_types (code, name, sort_order, enabled, archived)
		VALUES ('matrix_t1', '矩阵类型T', 1, 1, 0)`)
	seedTypeID = mustQueryInt(t, handle, `SELECT id FROM registry_types WHERE code = 'matrix_t1'`)
	// T 配一个启用字段：Excel 导出要求类型至少有一个启用字段，否则 400
	mustExec(t, handle, `
		INSERT INTO fields (registry_type_id, key, name, field_type, sort_order, enabled)
		VALUES (?, 'matrix_f_common', '公共字段', 'text', 0, 1)`, seedTypeID)

	for i, role := range matrixRoles {
		roleTag := role
		mustExec(t, handle, `
			INSERT INTO registry_types (code, name, sort_order, enabled, archived)
			VALUES (?, '矩阵删除靶', 0, 1, 0)`, "matrix_del_"+roleTag)
		delTypeID[i+1] = mustQueryInt(t, handle,
			`SELECT id FROM registry_types WHERE code = ?`, "matrix_del_"+roleTag)

		// 各角色的 victim：PUT 资料 / 改密 / DELETE 共用同一靶（按序执行互不影响）
		mustExec(t, handle, `
			INSERT INTO users (username, password_hash, display_name, email, phone, role, is_builtin, status)
			VALUES (?, 'x', '矩阵victim', '', '', 'normal', 0, 'active')`, "matrix_victim_"+roleTag)
		victimUserID[i+1] = mustQueryInt(t, handle,
			`SELECT id FROM users WHERE username = ?`, "matrix_victim_"+roleTag)

		// 各角色独立的选项集靶（改/删/选项操作互不干扰）
		for _, purpose := range []string{"upd", "del", "opts"} {
			code := "matrix_set_" + purpose + "_" + roleTag
			mustExec(t, handle, `
				INSERT INTO option_sets (code, name) VALUES (?, '矩阵选项集')`, code)
			id := mustQueryInt(t, handle, `SELECT id FROM option_sets WHERE code = ?`, code)
			switch purpose {
			case "upd":
				updSetID[i+1] = id
			case "del":
				delSetID[i+1] = id
			case "opts":
				optsSetID[i+1] = id
			}
		}
		// opts 集内两个选项：一个给 PUT、一个给 DELETE
		mustExec(t, handle, `
			INSERT INTO options (option_set_id, label, value, sort_order, enabled)
			VALUES (?, '选项甲', 'jia', 0, 1)`, optsSetID[i+1])
		putOptionID[i+1] = mustQueryInt(t, handle,
			`SELECT id FROM options WHERE option_set_id = ? AND value = 'jia'`, optsSetID[i+1])
		mustExec(t, handle, `
			INSERT INTO options (option_set_id, label, value, sort_order, enabled)
			VALUES (?, '选项乙', 'yi', 1, 1)`, optsSetID[i+1])
		delOptionID[i+1] = mustQueryInt(t, handle,
			`SELECT id FROM options WHERE option_set_id = ? AND value = 'yi'`, optsSetID[i+1])
	}

	// 选项集读端点的共享种子（详情/选项列表）
	mustExec(t, handle, `
		INSERT INTO option_sets (code, name) VALUES ('matrix_set_read', '矩阵只读集')`)
	readSetID = mustQueryInt(t, handle, `SELECT id FROM option_sets WHERE code = 'matrix_set_read'`)
}

// TestRouterRoleMatrix 端点 × 角色矩阵主测试：
// 0) 声明完整性：每条受保护路由都必须登记到 matrixRoutes；
// 1) 未登录：全部 401；
// 2) 逐角色：会话内按注册顺序执行，断言各角色期望状态码。
func TestRouterRoleMatrix(t *testing.T) {
	cfg, _, handle := newTestEnv(t)

	// 备份写入临时目录并关闭加密（app.yaml 的生产路径/密钥在测试环境不可用）
	mtxCfg := *cfg
	mtxCfg.Backup.Directory = t.TempDir()
	mtxCfg.Backup.Encrypt = false

	pm, err := permissions.NewManager(handle)
	if err != nil {
		t.Fatalf("加载权限矩阵: %v", err)
	}
	router, rr := newRouter(&mtxCfg, handle, license.NewManager(nil, "", nil), pm)

	seedMatrixData(t, handle)

	// —— 0) 完整性门禁：矩阵表必须覆盖全部受保护路由声明 ——
	declared := map[string]bool{}
	for _, s := range rr.specs {
		if s.Guard == guardPublic {
			continue
		}
		declared[s.Method+" "+s.Pattern] = true
	}
	seen := map[string]bool{}
	for _, m := range matrixRoutes {
		key := m.method + " " + m.patten
		if seen[key] {
			t.Errorf("矩阵表重复条目: %s", key)
		}
		seen[key] = true
		if !declared[key] {
			t.Errorf("矩阵表条目 %s 在路由声明中不存在（拼写错误或路由已删除）", key)
		}
	}
	for key := range declared {
		if !seen[key] {
			t.Errorf("受保护路由 %s 未登记到 matrixRoutes（新增路由必须为每个角色给出期望状态）", key)
		}
	}

	// —— 1) 未登录：全部 401 ——
	for _, m := range matrixRoutes {
		rec := doReq(t, router, &mtxCfg, m.method, m.target(1), "", "", "")
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("未登录 %s %s = %d, want 401", m.method, m.patten, rec.Code)
		}
	}

	// —— 2) 逐角色：按注册顺序执行（注销在最后，避免中途销毁会话） ——
	for i, role := range matrixRoles {
		roleIdx := i + 1
		t.Run(role, func(t *testing.T) {
			uid := seedUser(t, handle, "matrix_"+role, role)
			token, csrf := makeSession(t, handle, &mtxCfg, uid)

			for _, m := range matrixRoutes {
				target := m.target(roleIdx)
				body := ""
				if m.body != nil {
					body = m.body(roleIdx)
				}
				rec := doReq(t, router, &mtxCfg, m.method, target, token, csrf, body)
				want, ok := m.want[role]
				if !ok {
					t.Fatalf("路由 %s %s 缺少角色 %s 的期望值", m.method, m.patten, role)
				}
				if want == codePass {
					if rec.Code == http.StatusUnauthorized || rec.Code == http.StatusForbidden {
						t.Errorf("%s: %s %s = %d, want 非 401/403（守卫应放行）: %s",
							m.desc, m.method, target, rec.Code, rec.Body.String())
					}
					continue
				}
				if rec.Code != want {
					t.Errorf("%s: %s %s = %d, want %d: %s",
						m.desc, m.method, target, rec.Code, want, rec.Body.String())
				}
			}

			// 注销后会话立即失效（最后一条矩阵路由的闭环验证）
			if rec := doReq(t, router, &mtxCfg, http.MethodGet, "/api/auth/me", token, "", ""); rec.Code != http.StatusUnauthorized {
				t.Errorf("注销后 GET /api/auth/me = %d, want 401", rec.Code)
			}
		})
	}
}

// TestRouterRoleMatrixPublicEndpoints 公开路由不随角色变化：健康检查全员 200；
// 登录是唯一公开写端点，未带 CSRF 头也应到达业务层（错误凭据 401 而非 403）。
func TestRouterRoleMatrixPublicEndpoints(t *testing.T) {
	cfg, router, handle := newTestEnv(t)

	for _, role := range matrixRoles {
		uid := seedUser(t, handle, "pub_"+role, role)
		token, csrf := makeSession(t, handle, cfg, uid)
		if rec := doReq(t, router, cfg, http.MethodGet, "/api/health", token, csrf, ""); rec.Code != http.StatusOK {
			t.Errorf("%s GET /api/health = %d, want 200（公开端点对登录用户同样开放）", role, rec.Code)
		}
	}

	// 公开登录端点：无 CSRF 也直达业务层（坏凭据 401，而非 CSRF 403）
	if rec := doReq(t, router, cfg, http.MethodPost, "/api/auth/login", "", "",
		`{"username":"no-such-user","password":"whatever"}`); rec.Code != http.StatusUnauthorized {
		t.Errorf("公开登录（无 CSRF）= %d, want 401（证明登录端点豁免 CSRF）", rec.Code)
	}
}
