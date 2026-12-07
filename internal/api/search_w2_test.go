package api

import (
	"net/http"
	"testing"

	"github.com/c1ngular/aiformly/internal/search"
)

// TestW2TypeVisibleUnit typeVisible 集合判定：all 命中 / own 命中 / 两集合均无
// → false（纯函数分支全覆盖）。
func TestW2TypeVisibleUnit(t *testing.T) {
	all := []int64{1, 2}
	own := []int64{7}
	cases := []struct {
		typeID int64
		want   bool
	}{
		{1, true},  // allTypes 命中
		{7, true},  // ownTypes 命中
		{3, false}, // 两集合均无
	}
	for _, c := range cases {
		if got := typeVisible(all, own, c.typeID); got != c.want {
			t.Errorf("typeVisible(all=%v, own=%v, %d) = %v, want %v", all, own, c.typeID, got, c.want)
		}
	}
}

// TestW2SearchDenyTypeForbidden 搜索限定 deny 类型：type_id 不在可见集合 →
// 403（内容已建索引也不得命中）。
func TestW2SearchDenyTypeForbidden(t *testing.T) {
	handle, pm := newSearchDB(t)
	h := NewSearch(handle, pm)

	code, _ := doSearch(t, h, userOf(3, "normal"), "?q=机密&type_id=2")
	if code != http.StatusForbidden {
		t.Fatalf("限定 deny 类型应 403，得到 %d", code)
	}
	// 不带 type_id 时同样不泄漏（可见集合过滤），带 type_id 是明确的拒绝路径
	if code, _ := doSearch(t, h, userOf(3, "normal"), "?q=机密"); code != http.StatusOK {
		t.Fatalf("全类型搜索应 200，得到 %d", code)
	}
}

// TestW2SearchOwnScopeType own 作用域类型：限定 type_id 搜索时仅返回本人记录
// （ownTypes 命中分支）。
func TestW2SearchOwnScopeType(t *testing.T) {
	handle, pm := newSearchDB(t)
	// t1 对 normal 收紧为 own（fixture 原为 all）
	if _, err := handle.Exec(
		`UPDATE registry_types SET config = '{"permissions":{"normal":{"view":"own"}}}' WHERE id = 1`); err != nil {
		t.Fatal(err)
	}
	h := NewSearch(handle, pm)

	// 用户 2：t1 上 e3 是本人记录，e1/e2 不是
	code, resp := doSearch(t, h, userOf(2, "normal"), "?q=值班&type_id=1")
	if code != http.StatusOK {
		t.Fatalf("own 类型搜索应 200，得到 %d", code)
	}
	if resp.Total != 1 || len(resp.Items) != 1 || resp.Items[0].ID != 3 {
		t.Fatalf("own 作用域应只返回本人记录: total=%d items=%v", resp.Total, resp.Items)
	}
}

// TestW2SearchDisabledAndArchivedTypesStillSearchable 生命周期口径：停用与归档
// 类型的历史记录仍可被检索（数据面不隐藏，与统计/详情一致）。
func TestW2SearchDisabledAndArchivedTypesStillSearchable(t *testing.T) {
	handle, pm := newSearchDB(t)
	seed := []string{
		// t3 停用补文本字段与历史记录；t4 归档类型同
		`INSERT INTO registry_types (id, code, name, enabled, archived) VALUES (4, 'arch', '归档类型', 1, 1)`,
		`INSERT INTO fields (id, registry_type_id, key, name, field_type) VALUES
			(10, 3, 'hist', '历史内容', 'text'), (11, 4, 'cold', '归档内容', 'text')`,
		`INSERT INTO entries (id, registry_type_id, created_by, updated_by) VALUES
			(5, 3, 1, 1), (6, 4, 1, 1)`,
		`INSERT INTO entry_values (entry_id, field_id, value) VALUES
			(5, 10, '值班交接手册'), (6, 11, '值班归档手册')`,
	}
	for _, s := range seed {
		if _, err := handle.Exec(s); err != nil {
			t.Fatalf("预置生命周期类型: %v: %s", err, s)
		}
	}
	for _, id := range []int64{5, 6} {
		tx, err := handle.Begin()
		if err != nil {
			t.Fatal(err)
		}
		if err := search.IndexEntry(tx, id); err != nil {
			tx.Rollback()
			t.Fatal(err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
	}
	h := NewSearch(handle, pm)

	// 归档类型可检索
	if code, resp := doSearch(t, h, userOf(3, "normal"), "?q=归档手册"); code != http.StatusOK || resp.Total != 1 {
		t.Fatalf("归档类型历史应可检索: code=%d total=%d", code, resp.Total)
	}
	// 停用类型可检索
	code, resp := doSearch(t, h, userOf(3, "normal"), "?q=交接手册")
	if code != http.StatusOK || resp.Total != 1 || len(resp.Items) != 1 || resp.Items[0].TypeID != 3 {
		t.Fatalf("停用类型历史应可检索: code=%d resp=%+v", code, resp)
	}
}

// TestW2SearchStateFilterRequiresType 状态筛选必须配合 type_id（跨类型状态语义
// 不明确）→ 400；未启用 workflow 的类型忽略 state 参数。
func TestW2SearchStateFilterRequiresType(t *testing.T) {
	handle, pm := newSearchDB(t)
	h := NewSearch(handle, pm)

	if code, _ := doSearch(t, h, userOf(3, "normal"), "?q=值班&state=draft"); code != http.StatusBadRequest {
		t.Fatalf("state 无 type_id 应 400，得到 %d", code)
	}
	// t1 未启用 workflow：state 被忽略 → 200
	if code, resp := doSearch(t, h, userOf(3, "normal"), "?q=值班&type_id=1&state=draft"); code != http.StatusOK || resp.Total == 0 {
		t.Fatalf("未启用 workflow 类型应忽略 state: code=%d total=%d", code, resp.Total)
	}
}

// TestW2SearchEmptyQuery 空查询（含纯空白）→ 400。
func TestW2SearchEmptyQuery(t *testing.T) {
	handle, pm := newSearchDB(t)
	h := NewSearch(handle, pm)
	for _, q := range []string{"", "?q=", "?q=%20%20"} {
		if code, _ := doSearch(t, h, userOf(3, "normal"), q); code != http.StatusBadRequest {
			t.Errorf("q=%q 应 400, got %d", q, code)
		}
	}
}
