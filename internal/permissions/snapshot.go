package permissions

import (
	"database/sql"
	"strconv"

	"github.com/c1ngular/aiformly/internal/settings"
)

// Snapshot 前端有效权限快照：模块级矩阵 + 该角色可见的类型级覆盖
// 已在后端合并，前端只查不做优先级运算。entries 是多动作模块用对象，
// 其余模块单动作用字符串。
type Snapshot struct {
	Modules map[string]any               `json:"modules"`
	Types   map[string]map[string]string `json:"types"`
}

// Snapshot 构建某角色的权限快照。role 必须是用户实际角色；
// 类型覆盖扫描全部启用中的信息类型（量级很小）。
// view 的模块级取值输出为**解析后的作用域**（deny/own/all，含 entries_visibility
// 设置回落），而非矩阵里的开关值——前端按作用域做 UI 判断，不再自行推断。
func (m *Manager) Snapshot(handle *sql.DB, role string) (*Snapshot, error) {
	s := &Snapshot{
		Modules: map[string]any{},
		Types:   map[string]map[string]string{},
	}
	setting := settings.EntriesVisibility(handle)
	for _, mod := range Catalog {
		if len(mod.Actions) == 1 {
			// 单动作模块输出字符串；多动作模块输出对象（entries/users）
			s.Modules[mod.Name] = m.Access(role, mod.Name, mod.Actions[0].Name)
			continue
		}
		actions := map[string]string{}
		for _, a := range mod.Actions {
			if mod.Name == ModuleEntries && a.Name == "view" {
				// view 特殊（仅信息填报）：矩阵是开关（allow/deny），
				// 快照给作用域（deny/own/all，含 entries_visibility 设置回落）
				actions[a.Name] = m.EntryScope(role, nil, "view", setting)
				continue
			}
			actions[a.Name] = m.Access(role, mod.Name, a.Name)
		}
		s.Modules[mod.Name] = actions
	}

	rows, err := handle.Query(
		`SELECT id, config FROM registry_types WHERE enabled = 1`)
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
			merged[action] = m.EntryScope(role, tp, action, setting)
		}
		s.Types[strconv.FormatInt(id, 10)] = merged
	}
	return s, rows.Err()
}
