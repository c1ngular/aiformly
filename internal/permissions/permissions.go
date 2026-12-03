// Package permissions 实现「角色 × 模块 × 动作」可配置权限矩阵：
//   - 模块级矩阵存 role_module_permissions 表（种子 = 历史行为）；
//   - systemadmin（系统管理员）全量是代码地板，不入库、不可配置；
//   - 类型级覆盖存 registry_types.config 的 permissions 键（仅填报类动作），
//     生效优先级：类型级覆盖 > 模块级矩阵 > systemadmin 地板。
//
// 取值语义：
//   - allow/deny：能力开关；
//   - own/all：作用域（仅本人记录 / 全部记录），用于 entries 的
//     view/update/delete。
package permissions

import "strings"

// 角色取值（与 middleware.Role* 一致，避免循环依赖此处独立声明）。
const (
	RoleSystemAdmin = "systemadmin"
	RoleAdmin       = "admin"
	RoleNormal      = "normal"
)

// 权限值。
const (
	ValueAllow = "allow"
	ValueDeny  = "deny"
	ValueOwn   = "own"
	ValueAll   = "all"
)

// 模块标识（前端快照与矩阵编辑页共用同一套键）。
const (
	ModuleEntries   = "entries"      // 信息填报：view/create/update/delete/export
	ModuleTypeAdmin = "type_admin"   // 信息类型管理
	ModuleFields    = "field_admin"  // 字段管理（字段 CRUD/排序，写操作）
	ModuleOptions   = "option_admin" // 选项管理（选项集/选项 CRUD/排序，写操作）
	ModuleWorkflow  = "workflow"     // 流程流转（状态流转总闸，细粒度在类型级 transitions.roles）
	ModuleUsers     = "users"        // 用户管理：view（列表查看）/ admin（增删改）
	ModuleSystem    = "system"       // 系统管理（设置/审计/会话/状态/维护）
	ModuleLicense   = "license"      // 授权管理（续期上传）
	ModuleBackups   = "backups"      // 备份与恢复
	ModulePermAdmin = "perm_admin"   // 权限矩阵编辑（admin 角色仅可编辑 user 行）
)

// action 描述一个可配置动作：允许的取值与展示文案。
type action struct {
	Name   string
	Label  string
	Values []string
}

// module 描述一个功能模块：动作目录 + 展示文案。
type module struct {
	Name    string
	Label   string
	Actions []action
}

var valuesAllowDeny = []string{ValueAllow, ValueDeny}
var valuesScope = []string{ValueDeny, ValueOwn, ValueAll}

// Catalog 权限矩阵目录（顺序即权限管理页的展示顺序）。
// 各模块动作的缺省值（Defaults）= 历史行为种子，见 seeds。
var Catalog = []module{
	{Name: ModuleEntries, Label: "信息填报", Actions: []action{
		{Name: "view", Label: "可见范围", Values: valuesScope},
		{Name: "create", Label: "填报", Values: valuesAllowDeny},
		{Name: "update", Label: "编辑", Values: valuesScope},
		{Name: "delete", Label: "删除", Values: valuesScope},
		{Name: "export", Label: "导出", Values: valuesAllowDeny},
	}},
	{Name: ModuleTypeAdmin, Label: "信息类型管理", Actions: []action{
		{Name: "admin", Label: "管理", Values: valuesAllowDeny},
	}},
	{Name: ModuleFields, Label: "字段管理", Actions: []action{
		{Name: "admin", Label: "管理", Values: valuesAllowDeny},
	}},
	{Name: ModuleOptions, Label: "选项管理", Actions: []action{
		{Name: "admin", Label: "管理", Values: valuesAllowDeny},
	}},
	{Name: ModuleWorkflow, Label: "流程流转", Actions: []action{
		{Name: "transition", Label: "流转", Values: valuesAllowDeny},
	}},
	{Name: ModuleUsers, Label: "用户管理", Actions: []action{
		{Name: "view", Label: "查看", Values: valuesAllowDeny},
		{Name: "admin", Label: "管理", Values: valuesAllowDeny},
	}},
	{Name: ModuleSystem, Label: "系统管理", Actions: []action{
		{Name: "admin", Label: "管理", Values: valuesAllowDeny},
	}},
	{Name: ModuleLicense, Label: "授权管理", Actions: []action{
		{Name: "admin", Label: "续期上传", Values: valuesAllowDeny},
	}},
	{Name: ModuleBackups, Label: "备份恢复", Actions: []action{
		{Name: "admin", Label: "管理", Values: valuesAllowDeny},
	}},
	{Name: ModulePermAdmin, Label: "权限矩阵编辑", Actions: []action{
		{Name: "admin", Label: "编辑", Values: valuesAllowDeny},
	}},
}

// seeds 模块级矩阵种子 = 2026-12 前的硬编码行为（升级零行为变化）。
// view 作用域：历史缺省为「全部可见」（entries_visibility 设置缺省 all，
// 0019 已折叠进矩阵）。systemadmin 不入库（代码地板全量）；admin 行中
// type_admin/system/backups 为 deny（原 systemAdminOnly 路由）。
var seeds = map[string]map[string]string{
	RoleAdmin: {
		ModuleEntries + ".view":        ValueAll,
		ModuleEntries + ".create":      ValueAllow,
		ModuleEntries + ".update":      ValueAll,
		ModuleEntries + ".delete":      ValueAll,
		ModuleEntries + ".export":      ValueAllow,
		ModuleTypeAdmin + ".admin":     ValueDeny,
		ModuleFields + ".admin":        ValueAllow,
		ModuleOptions + ".admin":       ValueAllow,
		ModuleWorkflow + ".transition": ValueAllow,
		ModuleUsers + ".view":          ValueAllow,
		ModuleUsers + ".admin":         ValueAllow,
		ModuleSystem + ".admin":        ValueDeny,
		ModuleLicense + ".admin":       ValueAllow,
		ModuleBackups + ".admin":       ValueDeny,
		ModulePermAdmin + ".admin":     ValueAllow,
	},
	RoleNormal: {
		ModuleEntries + ".view":        ValueAll,
		ModuleEntries + ".create":      ValueAllow,
		ModuleEntries + ".update":      ValueOwn,
		ModuleEntries + ".delete":      ValueOwn,
		ModuleEntries + ".export":      ValueAllow,
		ModuleTypeAdmin + ".admin":     ValueDeny,
		ModuleFields + ".admin":        ValueDeny,
		ModuleOptions + ".admin":       ValueDeny,
		ModuleWorkflow + ".transition": ValueAllow, // 总闸缺省放行，细粒度由类型级 transitions.roles 控制
		ModuleUsers + ".view":          ValueDeny,
		ModuleUsers + ".admin":         ValueDeny,
		ModuleSystem + ".admin":        ValueDeny,
		ModuleLicense + ".admin":       ValueDeny,
		ModuleBackups + ".admin":       ValueDeny,
		ModulePermAdmin + ".admin":     ValueDeny,
	},
}

// DefaultValue 模块级矩阵缺省值：未入库/未知格子一律回退种子，
// 种子也没有的（未来新模块未配种子）按 deny 兜底（deny-by-default）。
func DefaultValue(role, module, action string) string {
	if v, ok := seeds[role][module+"."+action]; ok {
		return v
	}
	return ValueDeny
}

// ValidRole 该角色是否拥有可配置矩阵（systemadmin 为地板，不在矩阵内）。
func ValidRole(role string) bool {
	return role == RoleAdmin || role == RoleNormal
}

// ValidValue 动作的取值是否合法。
func ValidValue(module, actionName, value string) bool {
	for _, m := range Catalog {
		if m.Name != module {
			continue
		}
		for _, a := range m.Actions {
			if a.Name != actionName {
				continue
			}
			for _, v := range a.Values {
				if v == value {
					return true
				}
			}
			return false
		}
	}
	return false
}

// ModuleAction 校验并拆分 "module.action" 复合键。
func ModuleAction(key string) (module, action string, ok bool) {
	i := strings.IndexByte(key, '.')
	if i <= 0 || i == len(key)-1 {
		return "", "", false
	}
	return key[:i], key[i+1:], true
}

// ConfigurableActions 类型级可覆盖的动作集合（仅填报类）。
// 类型级取值域比模块级宽：view/update/delete 支持 own/all（作用域覆盖）。
var ConfigurableActions = map[string][]string{
	"view":   valuesScope,
	"create": valuesAllowDeny,
	"update": valuesScope,
	"delete": valuesScope,
	"export": valuesAllowDeny,
}
