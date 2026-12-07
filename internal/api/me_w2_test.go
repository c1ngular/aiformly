package api

import (
	"testing"

	"github.com/c1ngular/aiformly/internal/middleware"
)

// TestW2MeSummaryArchivedAndDeniedTypes 概览聚合口径（对种子数据断言）：
// 停用与归档类型的历史填报仍计入（不因 enabled 过滤消失）；deny 类型（用户 1
// 在其中也有记录）不出现在列表中；归档类型 CanCreate=false；摘要取首个启用
// 文本字段值。
func TestW2MeSummaryArchivedAndDeniedTypes(t *testing.T) {
	handle := newMeDB(t)
	// 追加归档类型 t4（含启用文本字段）与用户 1 的一条历史记录
	seed := []string{
		`INSERT INTO registry_types (id, code, name, enabled, archived) VALUES (4, 'arch', '归档类型', 1, 1)`,
		`INSERT INTO fields (id, registry_type_id, key, name, field_type) VALUES (5, 4, 'cold', '归档备注', 'text')`,
		`INSERT INTO entries (id, registry_type_id, created_by, updated_by) VALUES (5, 4, 1, 1)`,
		`INSERT INTO entry_values (entry_id, field_id, value) VALUES (5, 5, '冷存储备注')`,
	}
	for _, s := range seed {
		if _, err := handle.Exec(s); err != nil {
			t.Fatalf("预置归档类型: %v", err)
		}
	}
	h := NewMe(handle, newMeManager(t, handle))
	u := &middleware.User{ID: 1, Role: middleware.RoleNormal}

	resp := getMeSummary(t, h, u)
	byID := map[int64]int{}
	for i, tp := range resp.Types {
		byID[tp.ID] = i
	}

	// deny 类型 t2 不出现（用户 1 在 t2 有记录 e4，也不得泄漏）
	if _, ok := byID[2]; ok {
		t.Error("view=deny 类型不应出现在概览聚合中")
	}
	// 停用类型 t3：历史可见，不可再填报
	off, ok := byID[3]
	if !ok {
		t.Fatal("停用类型的历史记录仍应在概览中可见")
	}
	if resp.Types[off].CanCreate {
		t.Error("停用类型 CanCreate 应为 false")
	}
	// 归档类型 t4：历史可见、只读
	arch, ok := byID[4]
	if !ok {
		t.Fatal("归档类型的历史记录应在概览中可见")
	}
	if resp.Types[arch].CanCreate {
		t.Error("归档类型 CanCreate 应为 false")
	}
	if resp.Types[arch].MyCount != 1 {
		t.Errorf("归档类型 my_count = %d, want 1", resp.Types[arch].MyCount)
	}
	archItem := resp.Types[arch]
	if len(archItem.Recent) != 1 || archItem.Recent[0].ID != 5 || archItem.Recent[0].Summary != "冷存储备注" {
		t.Errorf("归档类型 recent = %+v, want 记录 5 摘要「冷存储备注」", archItem.Recent)
	}
}
