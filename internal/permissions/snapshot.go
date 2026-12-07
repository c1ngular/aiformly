package permissions

import (
	"database/sql"
	"strconv"
)

// Snapshot 前端有效权限快照：模块级矩阵 + 该角色可见的类型级覆盖
// 已在后端合并，前端只查不做优先级运算。entries 是多动作模块用对象，
// 其余模块单动作用字符串。
// view 的输出即作用域（deny/own/all——0019 起 view 与 update/delete
// 同域，entries_visibility 设置已折叠进矩阵），前端不再自行推断。
type Snapshot struct {
	Modules map[string]any               `json:"modules"`
	Types   map[string]map[string]string `json:"types"`
}

// Snapshot 构建某角色的权限快照。role 必须是用户实际角色；
// 类型覆盖扫描全部启用中的信息类型（量级很小）。
func (m *Manager) Snapshot(handle *sql.DB, role string) (*Snapshot, error) {
	s := &Snapshot{
		Modules: map[string]any{},
		Types:   map[string]map[string]string{},
	}
	for _, mod := range Catalog {
		if len(mod.Actions) == 1 {
			// 单动作模块输出字符串；多动作模块输出对象（entries/users）
			s.Modules[mod.Name] = m.Access(role, mod.Name, mod.Actions[0].Name)
			continue
		}
		actions := map[string]string{}
		for _, a := range mod.Actions {
			actions[a.Name] = m.Access(role, mod.Name, a.Name)
		}
		s.Modules[mod.Name] = actions
	}

	// 不过滤 enabled：停用与归档类型的类型级覆盖仍需下发前端，
	// 否则前端回落模块级（偏宽），与服务端按覆盖拦截不一致。
	rows, err := handle.Query(
		`SELECT id, config FROM registry_types`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var config string
		if err := rows.Scan(&id, &config); err != nil {
			return nil, err
		}
		tp := ParseTypeConfig(config)
		if tp == nil || tp[role] == nil {
			continue
		}
		// 与模块级合并（类型覆盖优先），前端无需再查模块默认
		merged := map[string]string{}
		for action := range ConfigurableActions {
			merged[action] = m.EntryScope(role, tp, action)
		}
		s.Types[strconv.FormatInt(id, 10)] = merged
	}
	return s, rows.Err()
}
