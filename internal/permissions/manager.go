package permissions

import (
	"database/sql"
	"sync"
)

// Matrix 全量矩阵：role → "module.action" → value（systemadmin 不入列）。
type Matrix map[string]map[string]string

// Manager 模块级权限矩阵 + 角色表：启动 Load 一次，PUT 保存后 Reload，
// 高频读路径走内存快照（RWMutex 保护），与 license.Manager 同模式。
type Manager struct {
	handle *sql.DB
	mu     sync.RWMutex
	matrix Matrix
	roles  []Role
}

// NewManager 创建并加载矩阵。加载失败返回错误（启动 fail-fast：
// 迁移已保证表存在，加载失败属于数据异常，不能静默降级成全放行）。
func NewManager(handle *sql.DB) (*Manager, error) {
	m := &Manager{handle: handle}
	if err := m.Reload(); err != nil {
		return nil, err
	}
	return m, nil
}

// Reload 从 roles / role_module_permissions 重读角色与矩阵。
func (m *Manager) Reload() error {
	roleRows, err := m.handle.Query(
		`SELECT key, name, builtin, sort_order FROM roles ORDER BY sort_order, key`)
	if err != nil {
		return err
	}
	var roles []Role
	for roleRows.Next() {
		var r Role
		var builtin int
		if err := roleRows.Scan(&r.Key, &r.Name, &builtin, &r.SortOrder); err != nil {
			roleRows.Close()
			return err
		}
		r.Builtin = builtin != 0
		roles = append(roles, r)
	}
	if err := roleRows.Err(); err != nil {
		roleRows.Close()
		return err
	}
	roleRows.Close()

	known := make(map[string]bool, len(roles))
	matrix := Matrix{}
	for _, r := range roles {
		known[r.Key] = true
		if IsConfigurableRole(r.Key) {
			matrix[r.Key] = map[string]string{}
		}
	}

	rows, err := m.handle.Query(
		`SELECT role, module, action, value FROM role_module_permissions`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var role, module, action, value string
		if err := rows.Scan(&role, &module, &action, &value); err != nil {
			return err
		}
		// systemadmin 为代码地板不入库；角色已删除的孤儿行忽略。
		if !IsConfigurableRole(role) || !known[role] {
			continue
		}
		if !ValidValue(module, action, value) {
			continue // 未知格子忽略，回退缺省值
		}
		matrix[role][module+"."+action] = value
	}
	if err := rows.Err(); err != nil {
		return err
	}
	m.mu.Lock()
	m.matrix = matrix
	m.roles = roles
	m.mu.Unlock()
	return nil
}

// Roles 全部角色（含 systemadmin），按 sort_order 排序。
func (m *Manager) Roles() []Role {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]Role, len(m.roles))
	copy(out, m.roles)
	return out
}

// RoleExists 角色是否已定义。
func (m *Manager) RoleExists(key string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, r := range m.roles {
		if r.Key == key {
			return true
		}
	}
	return false
}

// CanGrantRole actor 是否可以授予 targetRole 的全部权限。
//
// 这是权限模型里唯一的授权规则，取代了原先「admin 只能编辑 normal 行」的特例：
// **不能授予自己没有的权限，且不能授予与自己同级的权限。**
//
//   - 逐格要求 actor 的生效值覆盖 target 的生效值（作用域型：own 需 actor ∈
//     {own, all}，all 需 actor = all）；target 为 deny 的格子无需授予。
//   - 若两者权限集合完全相同则拒绝：同级授予等于允许自我复制账号（横向扩散），
//     与「不能修改自己所属角色行」同源。按权限集合而非角色名判定，
//     故自建的等价角色也无法绕过。
//
// systemadmin 为地板全量，恒可授予。
func (m *Manager) CanGrantRole(actorRole, targetRole string) bool {
	if actorRole == RoleSystemAdmin {
		return true
	}
	identical := true
	for _, mod := range Catalog {
		for _, a := range mod.Actions {
			tv := m.Access(targetRole, mod.Name, a.Name)
			av := m.Access(actorRole, mod.Name, a.Name)
			if tv != av {
				identical = false
			}
			if tv == ValueDeny {
				continue
			}
			if !Covers(av, tv) {
				return false
			}
		}
	}
	return !identical
}

// VisibleRole 可见角色：内嵌 Role（JSON 序列化字段平铺，兼容原响应形状）+
// grantable 标记。
type VisibleRole struct {
	Role
	// Grantable 该角色是否可被 actor 授予/管理：非 systemadmin 时等于
	// CanGrantRole(actor, key)（自己与同级恒 false）；systemadmin 地板恒 true。
	Grantable bool `json:"grantable"`
}

// VisibleRoles actor 视角下的角色列表（读侧收口 = 写权限镜像）：
// 可见 = 自己 ∪ CanGrantRole 通过的角色；grantable = CanGrantRole(actor, key)
// （排除自己与同级——同级授予等于允许自我复制账号）。systemadmin 为地板：
// 可见全部且全部可授予（含自己，把账号提升为 systemadmin 属地板特权）。
// 比自身更宽或同级的角色不随响应泄露；顺序沿用 Roles() 的 sort_order 排序。
// 角色下拉与矩阵页据此渲染，与写侧（users / roles / permissions 接口的
// CanGrantRole 门禁）同源，不引入第二套层级规则。
func (m *Manager) VisibleRoles(actor string) []VisibleRole {
	roles := m.Roles()
	out := make([]VisibleRole, 0, len(roles))
	for _, r := range roles {
		if actor == RoleSystemAdmin {
			out = append(out, VisibleRole{Role: r, Grantable: true})
			continue
		}
		grantable := m.CanGrantRole(actor, r.Key)
		if r.Key != actor && !grantable {
			continue // 不可见：既非自己，也非自己可授予的下级
		}
		out = append(out, VisibleRole{Role: r, Grantable: grantable})
	}
	return out
}

// Access 生效值：systemadmin（与授权校验关闭态）为代码地板全量；
// 其余角色按矩阵取值，未配置的格子回退种子缺省值（deny-by-default）。
// 地板取值：作用域型动作（含 own/all 取值域）返回 all，开关型返回 allow。
func (m *Manager) Access(role, module, action string) string {
	if role == RoleSystemAdmin {
		return floorValue(module, action)
	}
	m.mu.RLock()
	v, ok := m.matrix[role][module+"."+action]
	m.mu.RUnlock()
	if ok {
		return v
	}
	return DefaultValue(role, module, action)
}

// ControlledModules 当前角色可管辖的模块（矩阵页可见/可配置下级角色行的模块）：
// systemadmin 全量；其余角色须在该模块的每个动作上都「不低于」自身权限——
//   - 开关型动作（allow/deny）：自身非 deny 即可管辖；
//   - 作用域型动作（deny/own/all）：自身必须已是 all 才能管辖。
//
// 第二条是提权防线：若只判「非 deny」，持有 perm_admin 的普通用户
// （自身 entries.view=own）即可把下级行从 own 放宽到 all，
// 变相扩大自己的可见范围。
func (m *Manager) ControlledModules(role string) []string {
	out := make([]string, 0, len(Catalog))
	for _, mod := range Catalog {
		if role == RoleSystemAdmin {
			out = append(out, mod.Name)
			continue
		}
		controlled := true
		for _, a := range mod.Actions {
			v := m.Access(role, mod.Name, a.Name)
			if v == ValueDeny {
				controlled = false
				break
			}
			if IsScopeAction(mod.Name, a.Name) && v != ValueAll {
				controlled = false
				break
			}
		}
		if controlled {
			out = append(out, mod.Name)
		}
	}
	return out
}

// Matrix 返回矩阵快照的深拷贝，供矩阵编辑页整页渲染。
// 先按 Catalog 补全种子缺省值，再叠加数据库实际值——保证目录里每个
// module.action 都有格子（否则未入库的模块在矩阵页空白、无法配置，
// 与代码实际生效面不一致）。行集合来自 roles 表（不含 systemadmin 地板）。
func (m *Manager) Matrix() Matrix {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := Matrix{}
	for _, r := range m.roles {
		if !IsConfigurableRole(r.Key) {
			continue
		}
		cells := map[string]string{}
		for _, mod := range Catalog {
			for _, a := range mod.Actions {
				cells[mod.Name+"."+a.Name] = DefaultValue(r.Key, mod.Name, a.Name)
			}
		}
		out[r.Key] = cells
	}
	for role, cells := range m.matrix {
		if out[role] == nil {
			continue // 角色已删除的孤儿行不暴露
		}
		for k, v := range cells {
			out[role][k] = v
		}
	}
	return out
}

// SaveRole 事务式替换某角色「本次提交的格子」
// （调用方负责校验管辖范围与授权规则），返回重载闭包——提交成功后由调用方触发 Reload。
//
// 只替换提交的 module.action，未提交的格子保留存量行。原因：管辖范围过滤
// （ControlledModules）会让提交方只发送自己管辖的模块；若整行或整模块 DELETE，
// 上级先前授予、但本次未提交的那些格子会被静默清空并回退代码种子
// （例：systemadmin 给 normal 授予 system.admin=allow 后，
// 任一 admin 保存 normal 行即把它收回 deny）。
// 逐格而非逐模块还避免了自定义角色（无种子）被整模块清空成 deny。
func (m *Manager) SaveRole(role string, cells map[string]string) (func() error, error) {
	if !IsConfigurableRole(role) || !m.RoleExists(role) {
		return nil, errInvalidRole
	}
	// 事务外先全量校验，避免事务内中途失败产生半成品
	modules := make(map[string]bool, len(cells))
	for key, value := range cells {
		module, action, ok := ModuleAction(key)
		if !ok || !ValidValue(module, action, value) {
			return nil, errInvalidCell(key)
		}
		modules[module] = true
	}

	tx, err := m.handle.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	// 逐格替换（module + action），未提交的格子保留存量行。
	// 不能按 module 整块 DELETE：提交 {"entries.view":"own"} 会连带删掉同模块的
	// create/update/delete/export 行——内置角色回退代码种子恰好等于原值故看不出，
	// 但自定义角色没有种子，会静默全部变成 deny。
	for key, value := range cells {
		module, action, _ := ModuleAction(key)
		if _, err := tx.Exec(
			`DELETE FROM role_module_permissions WHERE role = ? AND module = ? AND action = ?`,
			role, module, action); err != nil {
			return nil, err
		}
		if _, err := tx.Exec(`
			INSERT INTO role_module_permissions (role, module, action, value)
			VALUES (?, ?, ?, ?)`, role, module, action, value); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return m.Reload, nil
}

// floorValue systemadmin 地板取值：含 own/all 取值域的动作给 all，其余给 allow。
func floorValue(module, action string) string {
	for _, m := range Catalog {
		if m.Name != module {
			continue
		}
		for _, a := range m.Actions {
			if a.Name != action {
				continue
			}
			for _, v := range a.Values {
				if v == ValueAll {
					return ValueAll
				}
			}
			return ValueAllow
		}
	}
	return ValueAllow
}
