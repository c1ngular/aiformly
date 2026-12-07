package api

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/c1ngular/aiformly/internal/db"
	"github.com/c1ngular/aiformly/internal/middleware"
	"github.com/c1ngular/aiformly/internal/permissions"
	"github.com/c1ngular/aiformly/migrations"

	_ "modernc.org/sqlite"
)

// newMeDB 建内存库并全量迁移，预置「我的填报」聚合场景：
// 类型 t1（启用，无覆盖）、t2（启用，normal 查看作用域 deny）、t3（停用）；
// t1 有文本字段 f1；记录 e1/e2（用户 1，t1）、e3（用户 2，t1）、e4（用户 1，t2）。
func newMeDB(t *testing.T) *sql.DB {
	t.Helper()
	handle, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("打开内存库: %v", err)
	}
	t.Cleanup(func() { handle.Close() })
	if err := db.Migrate(handle, migrations.FS); err != nil {
		t.Fatalf("全量迁移: %v", err)
	}
	seed := []string{
		`INSERT INTO users (id, username, password_hash, display_name) VALUES
			(1, 'alice', 'x', '阿花'), (2, 'bob', 'x', '阿伟')`,
		`INSERT INTO registry_types (id, code, name, enabled, config) VALUES
			(1, 'demo', '示例类型', 1, ''),
			(2, 'secret', '受限类型', 1, '{"permissions":{"normal":{"view":"deny"}}}'),
			(3, 'off', '停用类型', 0, '')`,
		`INSERT INTO fields (id, registry_type_id, key, name, field_type) VALUES
			(1, 1, 'name', '姓名', 'text')`,
		`INSERT INTO entries (id, registry_type_id, created_by, updated_by, created_at, updated_at) VALUES
			(1, 1, 1, 1, '2026-11-25 10:00:00', '2026-11-25 10:00:00'),
			(2, 1, 1, 1, '2026-11-26 10:00:00', '2026-11-26 11:00:00'),
			(3, 1, 2, 2, '2026-11-27 10:00:00', '2026-11-27 10:00:00'),
			(4, 2, 1, 1, '2026-11-28 10:00:00', '2026-11-28 10:00:00')`,
		`INSERT INTO entry_values (entry_id, field_id, value) VALUES
			(1, 1, '陈晓'), (2, 1, '李成蹊')`,
	}
	for _, s := range seed {
		if _, err := handle.Exec(s); err != nil {
			t.Fatalf("预置数据: %v: %s", err, s)
		}
	}
	return handle
}

// newMeManager 加载权限矩阵（全量迁移后种子缺省即生效）。
func newMeManager(t *testing.T, handle *sql.DB) *permissions.Manager {
	t.Helper()
	pm, err := permissions.NewManager(handle)
	if err != nil {
		t.Fatalf("加载权限矩阵: %v", err)
	}
	return pm
}

type meSummaryResp struct {
	Types []struct {
		ID        int64  `json:"id"`
		Name      string `json:"name"`
		MyCount   int64  `json:"my_count"`
		CanCreate bool   `json:"can_create"`
		Recent    []struct {
			ID      int64  `json:"id"`
			Summary string `json:"summary"`
		} `json:"recent"`
	} `json:"types"`
}

func getMeSummary(t *testing.T, h *Me, u *middleware.User) meSummaryResp {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/api/me/entries/summary", nil)
	if u != nil {
		req = req.WithContext(middleware.ContextWithUser(req.Context(), u))
	}
	rec := httptest.NewRecorder()
	h.Summary(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET summary 应 200，得到 %d: %s", rec.Code, rec.Body.String())
	}
	var resp meSummaryResp
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("解析响应: %v", err)
	}
	return resp
}

// TestMeSummaryNormal 普通用户：可见类型剔除 deny 覆盖；停用类型的历史数据
// 仍属「我的填报」故保留（但不可新增）；计数/最近条目/摘要/可填报标记均按本人口径。
func TestMeSummaryNormal(t *testing.T) {
	handle := newMeDB(t)
	h := NewMe(handle, newMeManager(t, handle))
	u := &middleware.User{ID: 1, Role: middleware.RoleNormal}

	resp := getMeSummary(t, h, u)
	if len(resp.Types) != 2 {
		t.Fatalf("普通用户可见类型数 = %d, want 2（deny 类型剔除；停用类型历史可见）", len(resp.Types))
	}
	ty := resp.Types[0]
	if ty.ID != 1 || ty.Name != "示例类型" {
		t.Errorf("类型 = %d/%s, want 1/示例类型", ty.ID, ty.Name)
	}
	if ty.MyCount != 2 {
		t.Errorf("我的记录数 = %d, want 2", ty.MyCount)
	}
	if !ty.CanCreate {
		t.Error("种子矩阵 normal create=allow，can_create 应为 true")
	}
	if len(ty.Recent) != 2 {
		t.Fatalf("最近条目数 = %d, want 2", len(ty.Recent))
	}
	// 按最近更新倒序：e2（11:00）在前
	if ty.Recent[0].ID != 2 || ty.Recent[1].ID != 1 {
		t.Errorf("最近条目顺序 = [%d,%d], want [2,1]", ty.Recent[0].ID, ty.Recent[1].ID)
	}
	if ty.Recent[0].Summary != "李成蹊" || ty.Recent[1].Summary != "陈晓" {
		t.Errorf("摘要 = %q/%q, want 李成蹊/陈晓", ty.Recent[0].Summary, ty.Recent[1].Summary)
	}
	// 停用类型：历史可见但不可新增
	off := resp.Types[1]
	if off.CanCreate {
		t.Error("停用类型 can_create 应为 false")
	}
}

// TestMeSummaryOtherUser 另一个普通用户：只数自己的记录。
func TestMeSummaryOtherUser(t *testing.T) {
	handle := newMeDB(t)
	h := NewMe(handle, newMeManager(t, handle))
	resp := getMeSummary(t, h, &middleware.User{ID: 2, Role: middleware.RoleNormal})
	if len(resp.Types) != 2 || resp.Types[0].MyCount != 1 {
		t.Fatalf("用户 2 可见类型/计数 = %d/%d, want 2/1", len(resp.Types), resp.Types[0].MyCount)
	}
	if len(resp.Types[0].Recent) != 1 || resp.Types[0].Recent[0].ID != 3 {
		t.Errorf("最近条目 = %v, want [3]", resp.Types[0].Recent)
	}
}

// TestMeSummarySystemAdmin 系统管理员地板全量：deny 覆盖与停用类型同样可见。
func TestMeSummarySystemAdmin(t *testing.T) {
	handle := newMeDB(t)
	h := NewMe(handle, newMeManager(t, handle))
	resp := getMeSummary(t, h, &middleware.User{ID: 1, Role: middleware.RoleSystemAdmin})
	if len(resp.Types) != 3 {
		t.Fatalf("系统管理员可见类型数 = %d, want 3", len(resp.Types))
	}
	if resp.Types[0].ID != 1 || resp.Types[1].ID != 2 {
		t.Errorf("类型顺序 = [%d,%d], want [1,2]", resp.Types[0].ID, resp.Types[1].ID)
	}
	if resp.Types[1].MyCount != 1 {
		t.Errorf("受限类型我的记录数 = %d, want 1", resp.Types[1].MyCount)
	}
}

// TestMeSummaryEmpty 用户无任何记录：计数 0、最近列表为空（非 null）。
func TestMeSummaryEmpty(t *testing.T) {
	handle := newMeDB(t)
	h := NewMe(handle, newMeManager(t, handle))
	resp := getMeSummary(t, h, &middleware.User{ID: 99, Role: middleware.RoleNormal})
	if len(resp.Types) != 2 || resp.Types[0].MyCount != 0 {
		t.Fatalf("无记录用户可见类型/计数 = %d/%d, want 2/0", len(resp.Types), resp.Types[0].MyCount)
	}
	if resp.Types[0].Recent == nil || len(resp.Types[0].Recent) != 0 {
		t.Errorf("无记录时 recent 应为空数组, got %v", resp.Types[0].Recent)
	}
}
