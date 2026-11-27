package api

import "testing"

// TestLikeEscape LIKE 通配符转义：%、_、\。
func TestLikeEscape(t *testing.T) {
	if got := likeEscape("plain"); got != "plain" {
		t.Errorf("普通字符不应转义: %q", got)
	}
	if got := likeEscape("100%"); got != `100\%` {
		t.Errorf("%% 应转义: %q", got)
	}
	if got := likeEscape("a_b"); got != `a\_b` {
		t.Errorf("_ 应转义: %q", got)
	}
	if got := likeEscape(`a\b`); got != `a\\b` {
		t.Errorf("反斜杠应转义: %q", got)
	}
	if got := likeEscape(`%\_`); got != `\%\\\_` {
		t.Errorf("组合转义异常（反斜杠须最先转义）: %q", got)
	}
}

// TestValueUnchanged 值变更检测：文本精确比较；多选按 token 集合（忽略顺序与空段）。
func TestValueUnchanged(t *testing.T) {
	if !valueUnchanged("text", "abc", "abc") {
		t.Error("相同文本应视为未变更")
	}
	if valueUnchanged("text", "abc", "abd") {
		t.Error("不同文本应视为变更")
	}
	// 多选：顺序无关
	if !valueUnchanged("multiselect", "a,b,c", "c,a,b") {
		t.Error("多选 token 集合相同应视为未变更")
	}
	// 多选：空白差异忽略
	if !valueUnchanged("multiselect", "a, b ,c", "a,b,c") {
		t.Error("多选空白差异应忽略")
	}
	// 多选：集合不同
	if valueUnchanged("multiselect", "a,b", "a,c") {
		t.Error("多选集合不同应视为变更")
	}
	if valueUnchanged("multiselect", "a,b", "a,b,c") {
		t.Error("多选元素增减应视为变更")
	}
	// 非 multiselect 不走集合比较
	if valueUnchanged("select", "a,b", "b,a") {
		t.Error("单选应精确比较，不拆 token")
	}
}
