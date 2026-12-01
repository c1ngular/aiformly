package permissions

import (
	"database/sql"
	"sync"
)

// Matrix 全量矩阵：role → "module.action" → value（仅 admin/user 两行）。
type Matrix map[string]map[string]string

// Manager 模块级权限矩阵：启动 Load 一次，PUT 保存后 Reload，
// 高频读路径走内存快照（RWMutex 保护），与 license.Manager 同模式。
type Manager struct {
	handle *sql.DB
	mu     sync.RWMutex
	matrix Matrix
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

// Reload 从 role_module_permissions 表重读矩阵。
func (m *Manager) Reload() error {
	matrix := Matrix{}
	for role := range seeds {
		matrix[role] = map[string]string{}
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
		if !ValidRole(role) {
			continue // systemadmin 地板不入库；脏数据忽略
		}
		if !ValidValue(module, action, value) {
			continue // 未知格子忽略，回退缺省值
		}
		if matrix[role] == nil {
			matrix[role] = map[string]string{}
		}
		matrix[role][module+"."+action] = value
	}
	if err := rows.Err(); err != nil {
		return err
	}
	m.mu.Lock()
	m.matrix = matrix
	m.mu.Unlock()
	return nil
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
// systemadmin 全量；其余角色 = 自身在该模块全部动作上均非 deny 的模块——
// 不能授权自己没有的权限（矩阵页仅显示管辖范围内的模块，保存越界 403）。
func (m *Manager) ControlledModules(role string) []string {
	out := make([]string, 0, len(Catalog))
	for _, mod := range Catalog {
		if role == RoleSystemAdmin {
			out = append(out, mod.Name)
			continue
		}
		controlled := true
		for _, a := range mod.Actions {
			if m.Access(role, mod.Name, a.Name) == ValueDeny {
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

// Matrix 返回矩阵快照的深拷贝（含种子缺省补全，供矩阵编辑页整页渲染）。
func (m *Manager) Matrix() Matrix {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := Matrix{}
	for role, cells := range m.matrix {
		out[role] = map[string]string{}
		for k, v := range cells {
			out[role][k] = v
		}
	}
	return out
}

// SaveRole 事务式替换某角色的全部格子（调用方负责校验取值与角色层级），
// 返回重载闭包——提交成功后由调用方触发 Reload。
func (m *Manager) SaveRole(role string, cells map[string]string) (func() error, error) {
	if !ValidRole(role) {
		return nil, errInvalidRole
	}
	tx, err := m.handle.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM role_module_permissions WHERE role = ?`, role); err != nil {
		return nil, err
	}
	for key, value := range cells {
		module, action, ok := ModuleAction(key)
		if !ok || !ValidValue(module, action, value) {
			return nil, errInvalidCell(key)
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
