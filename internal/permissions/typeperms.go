package permissions

import (
	"encoding/json"
	"fmt"
)

// TypePerms 类型级权限覆盖：role → action → value，来自
// registry_types.config 的 "permissions" 键。解析失败/缺键一律视为无覆盖
// （回退模块级矩阵），解析错误不阻断数据读取路径。
type TypePerms map[string]map[string]string

// ParseTypeConfig 从 registry_types.config JSON 解析 permissions 键。
//
// 角色键不做白名单过滤：自定义角色与内置角色一视同仁，解析失败/缺键一律视为
// 无覆盖。角色是否已定义由 Manager 侧校验——这里无法查库，而未知角色键在
// EntryScope 里永远不会被查到（只按当前用户角色取值），保留它无风险，
// 过滤掉反而会在角色被临时删除时静默丢失配置。
func ParseTypeConfig(configJSON string) TypePerms {
	if configJSON == "" {
		return nil
	}
	var cfg struct {
		Permissions TypePerms `json:"permissions"`
	}
	if err := json.Unmarshal([]byte(configJSON), &cfg); err != nil || cfg.Permissions == nil {
		return nil
	}
	// 清洗：仅保留合法 action/value 组合
	out := TypePerms{}
	for role, actions := range cfg.Permissions {
		if role == "" {
			continue
		}
		for action, value := range actions {
			values, ok := ConfigurableActions[action]
			if !ok {
				continue
			}
			for _, v := range values {
				if v == value {
					if out[role] == nil {
						out[role] = map[string]string{}
					}
					out[role][action] = value
				}
			}
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// ValidateTypePerms 校验类型编辑提交的 permissions 对象（严格模式：
// 未知角色/动作/取值即报错，避免静默丢弃用户输入）。
// roleExists 由调用方注入（通常是 Manager.RoleExists），本包不查库。
//
// covers 由调用方注入，判定「调用者自身的生效值是否覆盖提交值」。
// **类型级覆盖优先于模块矩阵**（见 EntryScope），因此不校验授权就等于允许
// 任何持有 type_admin.admin 的角色把自己的作用域从 own 放宽到 all——
// type_admin 是配置能力，不应隐含数据面提权。
func ValidateTypePerms(perms map[string]map[string]string, roleExists func(string) bool, covers func(action, value string) bool) error {
	for role, actions := range perms {
		if !roleExists(role) {
			return fmt.Errorf("类型权限引用了未定义的角色: %s", role)
		}
		for action, value := range actions {
			values, ok := ConfigurableActions[action]
			if !ok {
				return fmt.Errorf("类型权限不支持动作: %s", action)
			}
			valid := false
			for _, v := range values {
				if v == value {
					valid = true
					break
				}
			}
			if !valid {
				return fmt.Errorf("动作 %s 的取值只能是 %v，收到: %s", action, values, value)
			}
			if covers != nil && !covers(action, value) {
				return fmt.Errorf("无权授予 %s=%s：不能授予自己没有的权限", action, value)
			}
		}
	}
	return nil
}

// MergeTypeConfig 把 permissions 合并进 registry_types.config JSON
// （保留其余配置键），返回新的 config 序列化文本。
func MergeTypeConfig(existingConfig string, perms map[string]map[string]string) (string, error) {
	cfg := map[string]any{}
	if existingConfig != "" {
		if err := json.Unmarshal([]byte(existingConfig), &cfg); err != nil {
			return "", fmt.Errorf("存量类型配置解析失败: %w", err)
		}
	}
	if perms == nil || len(perms) == 0 {
		delete(cfg, "permissions")
	} else {
		cfg["permissions"] = perms
	}
	b, err := json.Marshal(cfg)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// EntryScope 信息记录动作的生效作用域：类型覆盖 > 模块矩阵 > 缺省。
// view/update/delete 矩阵取值即作用域（deny/own/all；0019 起 view 与
// update/delete 同域，entries_visibility 设置已废弃折叠进矩阵）；
// create/export 为开关语义，返回 allow/deny。
// systemadmin 地板全量（作用域型给 all，开关型给 allow）。
func (m *Manager) EntryScope(role string, tp TypePerms, action string) string {
	if role == RoleSystemAdmin {
		return floorValue(ModuleEntries, action)
	}
	// 类型级覆盖优先（含比模块级更宽或更窄的取值）
	if tv, ok := tp[role][action]; ok {
		return tv
	}
	return m.Access(role, ModuleEntries, action)
}
