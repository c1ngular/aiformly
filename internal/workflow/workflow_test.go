package workflow

import (
	"errors"
	"strings"
	"testing"
)

// validConfig 标准三态配置（校验应通过）。
func validConfig() *Config {
	return &Config{
		States: []State{
			{Key: "draft", Label: "草稿", Initial: true},
			{Key: "submitted", Label: "已提交"},
			{Key: "approved", Label: "已通过", Terminal: true, Locked: true},
		},
		Transitions: []Transition{
			{From: "draft", To: "submitted", Roles: []string{"normal", "admin"}},
			{From: "submitted", To: "approved", Roles: []string{"admin"}},
		},
	}
}

// testRoleExists 测试用角色表：内置两角色 + 一个自建「审核员」。
func testRoleExists(k string) bool {
	return k == "admin" || k == "normal" || k == "reviewer"
}

func TestValidateOK(t *testing.T) {
	if err := validConfig().Validate(testRoleExists); err != nil {
		t.Fatalf("合法配置不应报错: %v", err)
	}
}

// TestValidateCustomRole 自建角色可作为流转角色（原先只接受 admin/normal，
// 导致「审核员」这类角色无法表达）。
func TestValidateCustomRole(t *testing.T) {
	c := validConfig()
	c.Transitions[1].Roles = []string{"reviewer"}
	if err := c.Validate(testRoleExists); err != nil {
		t.Fatalf("自建角色应可作为流转角色: %v", err)
	}
}

// TestValidateUnknownRole 引用未定义角色必须报错（不静默丢弃）。
func TestValidateUnknownRole(t *testing.T) {
	c := validConfig()
	c.Transitions[1].Roles = []string{"ghost"}
	if err := c.Validate(testRoleExists); err == nil {
		t.Fatal("引用未定义角色应报错")
	}
}

func TestValidateErrors(t *testing.T) {
	cases := []struct {
		name string
		mut  func(c *Config)
		want string // 报错文案包含
	}{
		{"状态过多", func(c *Config) {
			c.States = make([]State, 21)
			for i := range c.States {
				c.States[i] = State{Key: strings.Repeat("a", 10) + string(rune('a'+i%26)), Label: "x", Initial: i == 0}
			}
		}, "1-20"},
		{"key 非法", func(c *Config) {
			c.States[0].Key = "Bad-Key"
		}, "不合法"},
		{"key 重复", func(c *Config) {
			c.States[1].Key = "draft"
		}, "重复"},
		{"label 缺失", func(c *Config) {
			c.States[0].Label = ""
		}, "展示名"},
		{"无初始状态", func(c *Config) {
			c.States[0].Initial = false
		}, "初始状态"},
		{"双初始状态", func(c *Config) {
			c.States[1].Initial = true
		}, "初始状态"},
		{"from 不存在", func(c *Config) {
			c.Transitions[0].From = "ghost"
		}, "起始状态不存在"},
		{"to 不存在", func(c *Config) {
			c.Transitions[1].To = "ghost"
		}, "目标状态不存在"},
		{"自流转", func(c *Config) {
			c.Transitions[0].To = "draft"
		}, "相同"},
		{"流转重复", func(c *Config) {
			c.Transitions[1] = Transition{From: "draft", To: "submitted", Roles: []string{"admin"}}
		}, "流转重复"},
		{"terminal 作 from", func(c *Config) {
			c.Transitions = append(c.Transitions, Transition{From: "approved", To: "draft", Roles: []string{"admin"}})
		}, "终态"},
		{"roles 为空", func(c *Config) {
			c.Transitions[0].Roles = nil
		}, "可执行角色"},
		{"roles 非法角色", func(c *Config) {
			c.Transitions[0].Roles = []string{"systemadmin"}
		}, "地板全量放行"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := validConfig()
			tc.mut(c)
			err := c.Validate(testRoleExists)
			if err == nil {
				t.Fatalf("应报错: %s", tc.want)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("报错应含 %q，得到: %v", tc.want, err)
			}
		})
	}
}

func TestParse(t *testing.T) {
	if Parse("") != nil || Parse("not json") != nil || Parse(`{"permissions":{}}`) != nil {
		t.Fatal("缺 workflow 键/坏 JSON 应返回 nil（未启用）")
	}
	wf := Parse(`{"workflow":{"states":[{"key":"a","label":"甲","initial":true}],"transitions":[]}}`)
	if wf == nil || wf.Initial() != "a" {
		t.Fatalf("解析失败: %#v", wf)
	}
}

func TestCanTransitionAndLabel(t *testing.T) {
	wf := validConfig()
	if !wf.CanTransition("draft", "submitted", "normal") {
		t.Fatal("normal 应可提交")
	}
	if wf.CanTransition("draft", "submitted", "ghost") {
		t.Fatal("未知角色不应可流转")
	}
	if wf.CanTransition("submitted", "draft", "admin") {
		t.Fatal("未定义的反向流转应拒绝")
	}
	if got := wf.Label("approved"); got != "已通过" {
		t.Fatalf("label 应为已通过, got %q", got)
	}
	if got := wf.Label(""); got != "" {
		t.Fatalf("空 key 应原样返回, got %q", got)
	}
	if wf.CanTransition("approved", "draft", "admin") {
		t.Fatal("terminal 无出边，任何流转都应拒绝")
	}
}

func TestMergeTypeConfigPreservesOtherKeys(t *testing.T) {
	existing := `{"keep":"x","permissions":{"normal":{"view":"own"}}}`
	merged, err := MergeTypeConfig(existing, validConfig())
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"keep":"x"`, `"permissions"`, `"workflow"`} {
		if !strings.Contains(merged, want) {
			t.Fatalf("合并结果应含 %s: %s", want, merged)
		}
	}
	// nil = 删除 workflow 键，其余保留
	merged, err = MergeTypeConfig(merged, nil)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(merged, "workflow") || !strings.Contains(merged, `"keep":"x"`) {
		t.Fatalf("删除 workflow 键失败: %s", merged)
	}
}

func TestRemovedStatesWithEntries(t *testing.T) {
	old := validConfig()
	next := validConfig()
	next.States = next.States[:2] // 删除 approved
	removed, total, err := RemovedStatesWithEntries(old, next, func(state string) (int64, error) {
		if state == "approved" {
			return 3, nil
		}
		return 0, nil
	})
	if err != nil || len(removed) != 1 || removed[0] != "approved" || total != 3 {
		t.Fatalf("应检出 approved 有 3 条: %v %d %v", removed, total, err)
	}
	// 未删状态 → 空
	removed, total, err = RemovedStatesWithEntries(old, validConfig(), func(string) (int64, error) {
		return 99, nil
	})
	if err != nil || len(removed) != 0 || total != 0 {
		t.Fatalf("未删状态不应报: %v %d %v", removed, total, err)
	}
	// 计数错误透传
	_, _, err = RemovedStatesWithEntries(old, next, func(string) (int64, error) {
		return 0, errors.New("db down")
	})
	if err == nil {
		t.Fatal("计数错误应透传")
	}
}
