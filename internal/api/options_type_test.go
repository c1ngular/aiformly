package api

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/c1ngular/aiformly/internal/middleware"
)

// newOTOptionsDB 在 newROptionsDB 之上追加 OptionsForType 场景：
//   - 类型 1 追加停用字段 3（select → 集合 2 org）：停用字段引用的集合不得下发；
//   - 类型 2 denytype（normal view=deny）+ 字段 20（select → 集合 3 free）：
//     既验证 view=deny 的 403，也验证集合按类型隔离（类型 1 拿不到集合 3）。
func newOTOptionsDB(t *testing.T) *sql.DB {
	t.Helper()
	handle := newROptionsDB(t)
	seed := []string{
		`INSERT INTO registry_types (id, code, name, enabled, config) VALUES
			(2, 'denytype', '受限类型', 1, '{"permissions":{"normal":{"view":"deny"}}}')`,
		`INSERT INTO fields (id, registry_type_id, key, name, field_type, option_set_id, enabled) VALUES
			(3, 1, 'org', '组织', 'select', 2, 0),
			(20, 2, 'free', '未用集合', 'select', 3, 1)`,
	}
	for _, s := range seed {
		if _, err := handle.Exec(s); err != nil {
			t.Fatalf("预置 OptionsForType 数据: %v: %s", err, s)
		}
	}
	return handle
}

// newOTOptionsForType 以指定用户调 OptionsForType 并返回 recorder。
func newOTOptionsForType(t *testing.T, h *Options, u *middleware.User, id string) *httptest.ResponseRecorder {
	t.Helper()
	return getRCall(t, h.OptionsForType, http.MethodGet, "/api/registry-types/{id}/options", id, u, "")
}

// newOTOptionsForTypeResp OptionsForType 响应结构。
type newOTOptionsForTypeResp struct {
	Sets map[string]struct {
		Kind     string   `json:"kind"`
		LeafOnly bool     `json:"leaf_only"`
		Options  []Option `json:"options"`
	} `json:"sets"`
}

// TestOTOptionsForTypeShape 响应形状 {"sets":{"<选项集ID>":{kind,leaf_only,options}}}：
// 只含该类型启用字段引用的集合；停用字段引用的集合与别的类型引用的集合都不下发。
func TestOTOptionsForTypeShape(t *testing.T) {
	handle := newOTOptionsDB(t)
	h := newROptions(t, handle)
	u := &middleware.User{ID: 1, Role: middleware.RoleNormal}

	w := newOTOptionsForType(t, h, u, "1")
	if w.Code != http.StatusOK {
		t.Fatalf("OptionsForType = %d: %s", w.Code, w.Body.String())
	}
	// 顶层只有 sets 一个键
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(w.Body.Bytes(), &raw); err != nil {
		t.Fatalf("解析响应: %v", err)
	}
	if len(raw) != 1 || raw["sets"] == nil {
		t.Fatalf("顶层应只有 sets 键, got %v", raw)
	}
	var resp newOTOptionsForTypeResp
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("解析响应: %v", err)
	}
	if len(resp.Sets) != 1 {
		t.Fatalf("集合数 = %d, want 1（仅集合 1；集合 2 被停用字段引用、集合 3 属类型 2）: %v",
			len(resp.Sets), resp.Sets)
	}
	set, ok := resp.Sets["1"]
	if !ok {
		t.Fatalf("应以选项集 ID 字符串为键, got %v", resp.Sets)
	}
	if set.Kind != "list" || !set.LeafOnly {
		t.Errorf("集合元信息 = kind=%s leaf_only=%v, want list/true（渲染树形与叶子约束必需）",
			set.Kind, set.LeafOnly)
	}
	// 选项含停用项（历史值仍需回显），按 sort_order 排序
	if len(set.Options) != 3 {
		t.Fatalf("选项数 = %d, want 3（含停用项）", len(set.Options))
	}
	if ids := getROptionIDs(set.Options); ids[0] != 11 || ids[1] != 12 || ids[2] != 13 {
		t.Errorf("选项顺序 = %v, want [11 12 13]", ids)
	}
	if set.Options[0].Color != "#FF0000" || set.Options[2].Enabled {
		t.Errorf("选项透传不符: %+v / %+v", set.Options[0], set.Options[2])
	}
}

// TestOTOptionsForTypeDisabledFieldExcluded 停用字段引用的选项集不下发；
// 该字段一旦启用即出现。
func TestOTOptionsForTypeDisabledFieldExcluded(t *testing.T) {
	handle := newOTOptionsDB(t)
	h := newROptions(t, handle)
	u := &middleware.User{ID: 1, Role: middleware.RoleNormal}

	w := newOTOptionsForType(t, h, u, "1")
	var resp newOTOptionsForTypeResp
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("解析响应: %v", err)
	}
	if _, ok := resp.Sets["2"]; ok {
		t.Error("停用字段引用的集合 2 不应下发")
	}

	if _, err := handle.Exec(`UPDATE fields SET enabled = 1 WHERE id = 3`); err != nil {
		t.Fatalf("启用字段: %v", err)
	}
	w = newOTOptionsForType(t, h, u, "1")
	resp = newOTOptionsForTypeResp{}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("解析响应: %v", err)
	}
	set, ok := resp.Sets["2"]
	if !ok {
		t.Fatalf("字段启用后集合 2 应下发, got %v", resp.Sets)
	}
	if set.Kind != "tree" || !set.LeafOnly {
		t.Errorf("集合 2 元信息 = kind=%s leaf_only=%v, want tree/true", set.Kind, set.LeafOnly)
	}
	if len(set.Options) != 3 || set.Options[2].ParentID == nil || *set.Options[2].ParentID != 22 {
		t.Errorf("树形集合应透传 parent_id: %+v", set.Options)
	}
}

// TestOTOptionsForTypeEmptySets 类型无任何启用字段引用选项集 → 空对象（非 null）。
func TestOTOptionsForTypeEmptySets(t *testing.T) {
	handle := newOTOptionsDB(t)
	if _, err := handle.Exec(
		`INSERT INTO registry_types (id, code, name) VALUES (3, 'plain', '无选项类型')`); err != nil {
		t.Fatalf("预置类型: %v", err)
	}
	h := newROptions(t, handle)
	w := newOTOptionsForType(t, h, &middleware.User{ID: 1, Role: middleware.RoleNormal}, "3")
	if w.Code != http.StatusOK {
		t.Fatalf("OptionsForType = %d: %s", w.Code, w.Body.String())
	}
	if body := w.Body.String(); !strings.Contains(body, `"sets":{}`) {
		t.Errorf("应返回空 sets 对象, got %s", body)
	}
}

// TestOTOptionsForTypeViewDeny view=deny 的类型 403；管理视角（admin 无覆盖）200；
// 归档类型的历史数据仍可读。
func TestOTOptionsForTypeViewDeny(t *testing.T) {
	handle := newOTOptionsDB(t)
	h := newROptions(t, handle)

	w := newOTOptionsForType(t, h, &middleware.User{ID: 1, Role: middleware.RoleNormal}, "2")
	if w.Code != http.StatusForbidden ||
		!strings.Contains(w.Body.String(), "没有查看该类型信息数据的权限") {
		t.Errorf("view=deny 类型 = %d %s, want 403", w.Code, w.Body.String())
	}
	// 停用/归档类型的历史数据仍可读，选项集随之可取
	if _, err := handle.Exec(`UPDATE registry_types SET enabled = 0, archived = 1 WHERE id = 1`); err != nil {
		t.Fatalf("归档类型: %v", err)
	}
	if w := newOTOptionsForType(t, h, &middleware.User{ID: 1, Role: middleware.RoleNormal}, "1"); w.Code != http.StatusOK {
		t.Errorf("归档类型 = %d %s, want 200（历史数据可读）", w.Code, w.Body.String())
	}
	// admin 无类型级覆盖 → 200
	if w := newOTOptionsForType(t, h, &middleware.User{ID: 1, Role: middleware.RoleAdmin}, "2"); w.Code != http.StatusOK {
		t.Errorf("admin 访问 = %d %s, want 200", w.Code, w.Body.String())
	}
}

// TestOTOptionsForTypeBadID 非法 ID 400；不存在的 ID 与 view=deny 同为 403
// （不构成「类型是否存在」的探针）。
func TestOTOptionsForTypeBadID(t *testing.T) {
	handle := newOTOptionsDB(t)
	h := newROptions(t, handle)
	u := &middleware.User{ID: 1, Role: middleware.RoleNormal}

	if w := newOTOptionsForType(t, h, u, "abc"); w.Code != http.StatusBadRequest {
		t.Errorf("非法 ID = %d %s, want 400", w.Code, w.Body.String())
	}
	if w := newOTOptionsForType(t, h, u, "999"); w.Code != http.StatusForbidden {
		t.Errorf("不存在类型 = %d %s, want 403（与 deny 同码，防存在性探测）", w.Code, w.Body.String())
	}
}
