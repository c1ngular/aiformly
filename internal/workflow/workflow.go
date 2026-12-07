// Package workflow 实现按信息类型配置的流转状态（docs/workflow_design.md）：
//   - 配置存 registry_types.config 的 "workflow" 键（与 permissions 键同模式）；
//   - 无 workflow 键 = 未启用，行为与升级前完全一致；
//   - states 定义状态集（key 稳定入库、label 展示、initial/terminal/locked 标记），
//     transitions 定义 (from, to, roles) 流转白名单。
//
// 权限判定三层：systemadmin 代码地板 > 模块矩阵 workflow.transition >
// 类型级 transitions[].roles；归属不做要求（流转授权是类型级能力）。
package workflow

import (
	"encoding/json"
	"fmt"
	"regexp"
)

// State 单个流转状态定义。
type State struct {
	Key      string `json:"key"`
	Label    string `json:"label"`
	Initial  bool   `json:"initial,omitempty"`
	Terminal bool   `json:"terminal,omitempty"`
	Locked   bool   `json:"locked,omitempty"`
}

// Transition 单条流转定义：from 状态可流转到 to 状态，roles 内角色可执行。
// roles 取值为 roles 表中的角色 key（内置 admin/normal 或部署自建角色，
// 如「审核员」）；systemadmin 为地板隐含放行，不入列。
type Transition struct {
	From  string   `json:"from"`
	To    string   `json:"to"`
	Roles []string `json:"roles"`
}

// Config workflow 配置（registry_types.config 的 "workflow" 键）。
type Config struct {
	States      []State      `json:"states"`
	Transitions []Transition `json:"transitions"`
}

var keyRE = regexp.MustCompile(`^[a-z][a-z0-9_]{0,31}$`)

// Parse 从 registry_types.config JSON 解析 workflow 键。
// 解析失败/缺键 → nil（未启用；配置错误不阻断数据读取路径，
// 严格校验只发生在类型编辑入口）。
func Parse(configJSON string) *Config {
	if configJSON == "" {
		return nil
	}
	var cfg struct {
		Workflow *Config `json:"workflow"`
	}
	if err := json.Unmarshal([]byte(configJSON), &cfg); err != nil || cfg.Workflow == nil {
		return nil
	}
	return cfg.Workflow
}

// Validate 严格校验提交的 workflow 配置（类型编辑入口用；未知结构即报错，
// 避免静默丢弃用户输入）。规则见 docs/workflow_design.md §1.2-1.3。
// roleExists 由调用方注入（通常是 permissions.Manager.RoleExists）——
// 本包不查库，故无法自行判断角色是否已定义。
func (c *Config) Validate(roleExists func(string) bool) error {
	if c == nil {
		return nil
	}
	if len(c.States) < 1 || len(c.States) > 20 {
		return fmt.Errorf("状态数量须在 1-20 之间，收到: %d", len(c.States))
	}
	keys := map[string]bool{}
	initials := 0
	for _, s := range c.States {
		if !keyRE.MatchString(s.Key) {
			return fmt.Errorf("状态标识 %q 不合法：小写字母开头，仅含小写字母/数字/_", s.Key)
		}
		if keys[s.Key] {
			return fmt.Errorf("状态标识重复: %s", s.Key)
		}
		keys[s.Key] = true
		if s.Label == "" {
			return fmt.Errorf("状态 %s 缺少展示名", s.Key)
		}
		if len([]rune(s.Label)) > 50 {
			return fmt.Errorf("状态 %s 的展示名过长（≤50 字）", s.Key)
		}
		if s.Initial {
			initials++
		}
	}
	if initials != 1 {
		return fmt.Errorf("须恰好指定一个初始状态，收到: %d", initials)
	}
	type pair struct{ from, to string }
	seen := map[pair]bool{}
	for _, t := range c.Transitions {
		if !keys[t.From] {
			return fmt.Errorf("流转的起始状态不存在: %s", t.From)
		}
		if !keys[t.To] {
			return fmt.Errorf("流转的目标状态不存在: %s", t.To)
		}
		if t.From == t.To {
			return fmt.Errorf("流转的起始与目标状态相同: %s", t.From)
		}
		if seen[pair{t.From, t.To}] {
			return fmt.Errorf("流转重复: %s → %s", t.From, t.To)
		}
		seen[pair{t.From, t.To}] = true
		for _, s := range c.States {
			if s.Key == t.From && s.Terminal {
				return fmt.Errorf("终态 %s 不允许作为流转的起始状态", t.From)
			}
		}
		if len(t.Roles) == 0 {
			return fmt.Errorf("流转 %s → %s 未指定可执行角色", t.From, t.To)
		}
		roleSeen := map[string]bool{}
		for _, r := range t.Roles {
			if r == "systemadmin" {
				return fmt.Errorf("流转 %s → %s: systemadmin 为地板全量放行，无需列入 roles", t.From, t.To)
			}
			if !roleExists(r) {
				return fmt.Errorf("流转 %s → %s 引用了未定义的角色: %s", t.From, t.To, r)
			}
			if roleSeen[r] {
				return fmt.Errorf("流转 %s → %s 的角色重复: %s", t.From, t.To, r)
			}
			roleSeen[r] = true
		}
	}
	return nil
}

// Initial 初始状态 key（Validate 已保证恰好一个；未启用返回空串）。
func (c *Config) Initial() string {
	if c == nil {
		return ""
	}
	for _, s := range c.States {
		if s.Initial {
			return s.Key
		}
	}
	return ""
}

// State 取状态定义（key 不存在 → nil）。
func (c *Config) State(key string) *State {
	if c == nil {
		return nil
	}
	for i := range c.States {
		if c.States[i].Key == key {
			return &c.States[i]
		}
	}
	return nil
}

// Label 状态 key → 展示名（未启用/未知的 key 原样返回，如历史遗留值）。
func (c *Config) Label(key string) string {
	if s := c.State(key); s != nil {
		return s.Label
	}
	return key
}

// findTransition 查找 from → to 的流转定义。
func (c *Config) findTransition(from, to string) *Transition {
	if c == nil {
		return nil
	}
	for i := range c.Transitions {
		if c.Transitions[i].From == from && c.Transitions[i].To == to {
			return &c.Transitions[i]
		}
	}
	return nil
}

// CanTransition 流转判定：transition 存在且 actorRole ∈ roles。
// systemadmin 由调用方（权限层）先行放行，不在此处理。
func (c *Config) CanTransition(from, to, actorRole string) bool {
	t := c.findTransition(from, to)
	if t == nil {
		return false
	}
	for _, r := range t.Roles {
		if r == actorRole {
			return true
		}
	}
	return false
}

// RemovedStatesWithEntries 编辑护栏：返回新配置中被删除、且该类型下仍有
// 记录停留的状态 key 及其记录数（调用方据此 409）。states 现状取自存量
// config（old 中有、next 中没有的 key）。
func RemovedStatesWithEntries(old, next *Config, countByState func(state string) (int64, error)) ([]string, int64, error) {
	if old == nil {
		return nil, 0, nil
	}
	var removed []string
	var total int64
	for _, s := range old.States {
		if next != nil && next.State(s.Key) != nil {
			continue
		}
		n, err := countByState(s.Key)
		if err != nil {
			return nil, 0, err
		}
		if n > 0 {
			removed = append(removed, s.Key)
			total += n
		}
	}
	return removed, total, nil
}

// MergeTypeConfig 把 workflow 合并进 registry_types.config JSON
// （保留 permissions 等其余配置键；nil = 删除 workflow 键）。
func MergeTypeConfig(existingConfig string, wf *Config) (string, error) {
	cfg := map[string]any{}
	if existingConfig != "" {
		if err := json.Unmarshal([]byte(existingConfig), &cfg); err != nil {
			return "", fmt.Errorf("存量类型配置解析失败: %w", err)
		}
	}
	if wf == nil {
		delete(cfg, "workflow")
	} else {
		cfg["workflow"] = wf
	}
	b, err := json.Marshal(cfg)
	if err != nil {
		return "", err
	}
	return string(b), nil
}
