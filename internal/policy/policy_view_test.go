package policy

import (
	"database/sql"
	"testing"

	"github.com/c1ngular/aiformly/internal/db"
	"github.com/c1ngular/aiformly/internal/permissions"
	"github.com/c1ngular/aiformly/migrations"
)

// TestCanViewType 类型对角色是否至少 own 可见：deny / 不存在 → false。
// 覆盖作用域三档（all/own/deny）+ 类型级覆盖的收窄与放宽，以及生命周期标志
// 不影响 view（停用/归档类型的历史数据仍可读）。
func TestCanViewType(t *testing.T) {
	p, _ := newPolicyFixture(t)

	cases := []struct {
		name   string
		role   string
		typeID int64
		want   bool
	}{
		{"启用类型 normal 矩阵 all", permissions.RoleNormal, 1, true},
		{"类型级覆盖 deny 收窄 normal", permissions.RoleNormal, 2, false},
		{"停用类型历史仍可读", permissions.RoleNormal, 3, true},
		{"归档类型历史仍可读", permissions.RoleNormal, 4, true},
		{"admin 矩阵 all 不受 normal 覆盖影响", permissions.RoleAdmin, 2, true},
		{"不存在的类型 normal", permissions.RoleNormal, 9999, false},
		{"不存在的类型 admin", permissions.RoleAdmin, 9999, false},
		{"systemadmin 地板全量", permissions.RoleSystemAdmin, 2, true},
		{"systemadmin 对停用/归档类型", permissions.RoleSystemAdmin, 4, true},
		{"systemadmin 对不存在的类型仍 deny", permissions.RoleSystemAdmin, 9999, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := p.CanViewType(c.role, c.typeID)
			if err != nil {
				t.Fatalf("CanViewType(%s, %d): %v", c.role, c.typeID, err)
			}
			if got != c.want {
				t.Errorf("CanViewType(%s, %d) = %v, want %v", c.role, c.typeID, got, c.want)
			}
		})
	}
}

// TestCanViewTypeTypeLevelOverride 类型级覆盖的双向性：
// 收窄（admin 对类型 1 view=deny）与放宽（normal 对类型 2 view=own）均即时生效
// （config 每次查询现场解析，无需重载矩阵）。
func TestCanViewTypeTypeLevelOverride(t *testing.T) {
	p, handle := newPolicyFixture(t)

	// 收窄：admin 对类型 1 view=deny（矩阵本是 all），normal 不受影响
	if _, err := handle.Exec(`UPDATE registry_types SET config = '{"permissions":{"admin":{"view":"deny"}}}' WHERE id = 1`); err != nil {
		t.Fatalf("改类型 1 配置: %v", err)
	}
	if ok, err := p.CanViewType(permissions.RoleAdmin, 1); err != nil || ok {
		t.Errorf("admin 对 view=deny 的类型 1 应不可见 (ok=%v err=%v)", ok, err)
	}
	if ok, err := p.CanViewType(permissions.RoleNormal, 1); err != nil || !ok {
		t.Errorf("normal 对类型 1 仍应可见 (ok=%v err=%v)", ok, err)
	}

	// 放宽：normal 对类型 2 从 deny 放宽到 own → 至少 own 可见
	if _, err := handle.Exec(`UPDATE registry_types SET config = '{"permissions":{"normal":{"view":"own"}}}' WHERE id = 2`); err != nil {
		t.Fatalf("改类型 2 配置: %v", err)
	}
	if ok, err := p.CanViewType(permissions.RoleNormal, 2); err != nil || !ok {
		t.Errorf("normal 对放宽为 view=own 的类型 2 应可见 (ok=%v err=%v)", ok, err)
	}
}

// TestIsArchived 归档判定：归档类型 true，普通/不存在类型 false（不存在不视为归档）。
func TestIsArchived(t *testing.T) {
	p, _ := newPolicyFixture(t)

	if ok, err := p.IsArchived(4); err != nil || !ok {
		t.Errorf("类型 4 应为归档 (ok=%v err=%v)", ok, err)
	}
	if ok, err := p.IsArchived(1); err != nil || ok {
		t.Errorf("类型 1 未归档 (ok=%v err=%v)", ok, err)
	}
	if ok, err := p.IsArchived(3); err != nil || ok {
		t.Errorf("类型 3 仅停用未归档 (ok=%v err=%v)", ok, err)
	}
	// 不存在的类型：ErrNoRows → false, nil（不泄漏存在性差异）
	if ok, err := p.IsArchived(9999); err != nil || ok {
		t.Errorf("不存在的类型应返回 false,nil (ok=%v err=%v)", ok, err)
	}
}

// TestVisibleTypesOwnScope 矩阵 entries.view=own 时类型落入 OwnTypes 而非 AllTypes，
// deny 覆盖的类型不入列；UserID 原样回传。
func TestVisibleTypesOwnScope(t *testing.T) {
	_, handle := newPolicyFixture(t)
	if _, err := handle.Exec(`UPDATE role_module_permissions SET value = 'own'
		WHERE role = 'normal' AND module = 'entries' AND action = 'view'`); err != nil {
		t.Fatalf("改矩阵: %v", err)
	}
	pm, err := permissions.NewManager(handle)
	if err != nil {
		t.Fatalf("重载矩阵: %v", err)
	}

	s, err := New(handle, pm).VisibleTypes(permissions.RoleNormal, 7)
	if err != nil {
		t.Fatalf("VisibleTypes: %v", err)
	}
	if s.UserID != 7 {
		t.Errorf("UserID = %d, want 7", s.UserID)
	}
	if len(s.AllTypes) != 0 {
		t.Errorf("own 作用域下 AllTypes 应为空, got %v", s.AllTypes)
	}
	got := map[int64]bool{}
	for _, id := range s.OwnTypes {
		got[id] = true
	}
	if got[2] {
		t.Error("view=deny 覆盖的类型 2 不应入列")
	}
	for _, id := range []int64{1, 3, 4} {
		if !got[id] {
			t.Errorf("类型 %d 应落入 OwnTypes", id)
		}
	}
}

// TestVisibleTypesQueryError 读取类型失败的错误路径（以关闭句柄触发）。
func TestVisibleTypesQueryError(t *testing.T) {
	handle := newMigratedHandle(t)
	pm, err := permissions.NewManager(handle)
	if err != nil {
		t.Fatalf("加载矩阵: %v", err)
	}
	handle.Close()
	p := New(handle, pm)
	if _, err := p.VisibleTypes(permissions.RoleNormal, 1); err == nil {
		t.Error("句柄已关闭时应返回错误")
	}
}

// TestCanAccessUploadNullUploader uploaded_by 为 NULL 的附件（历史数据/上传者
// 已删除时 ON DELETE SET NULL）不满足条件 1，只能靠「存在可见引用记录」放行；
// 无引用记录的孤儿附件对任何非上传者均拒绝。
func TestCanAccessUploadNullUploader(t *testing.T) {
	p, handle := newPolicyFixture(t)
	seed := []string{
		// 105：被启用类型 1 的记录 10 引用（多文件逗号分隔值）；106：无引用（孤儿）
		`INSERT INTO uploads (id, stored_name, original_name, mime, size, kind, uploaded_by) VALUES
			(105, 'f.png', 'f.png', 'image/png', 1, 'image', NULL),
			(106, 'g.png', 'g.png', 'image/png', 1, 'image', NULL)`,
		`UPDATE entry_values SET value = '100,105' WHERE entry_id = 10 AND field_id = 1`,
		// 附件引用表与 entry_values 同步（生产由 entries 创建/更新同事务维护）
		`INSERT OR IGNORE INTO entry_upload_refs (upload_id, entry_id, field_id) VALUES (105, 10, 1)`,
	}
	for _, s := range seed {
		if _, err := handle.Exec(s); err != nil {
			t.Fatalf("预置数据: %v: %s", err, s)
		}
	}

	// 有可见引用：放行（条件 2 收口）
	if ok, err := p.CanAccessUpload(2, permissions.RoleNormal, 105); err != nil || !ok {
		t.Errorf("NULL 上传者但有可见引用的附件 105 应放行 (ok=%v err=%v)", ok, err)
	}
	// 孤儿 + NULL 上传者：无可承载权限的记录，拒绝
	if ok, err := p.CanAccessUpload(2, permissions.RoleNormal, 106); err != nil || ok {
		t.Errorf("NULL 上传者且无引用的孤儿附件 106 应拒绝 (ok=%v err=%v)", ok, err)
	}
	// view=own 作用域下：引用记录非本人创建 → 仍拒绝
	if _, err := handle.Exec(`UPDATE role_module_permissions SET value = 'own'
		WHERE role = 'normal' AND module = 'entries' AND action = 'view'`); err != nil {
		t.Fatalf("改矩阵: %v", err)
	}
	pm, err := permissions.NewManager(handle)
	if err != nil {
		t.Fatalf("重载矩阵: %v", err)
	}
	if ok, err := New(handle, pm).CanAccessUpload(2, permissions.RoleNormal, 105); err != nil || ok {
		t.Errorf("own 作用域下 bob 不应访问 alice 记录引用的附件 105 (ok=%v err=%v)", ok, err)
	}
}

// TestCanAccessUploadQueryError 查询附件引用失败的错误路径（以关闭句柄触发）。
func TestCanAccessUploadQueryError(t *testing.T) {
	handle := newMigratedHandle(t)
	pm, err := permissions.NewManager(handle)
	if err != nil {
		t.Fatalf("加载矩阵: %v", err)
	}
	handle.Close()
	p := New(handle, pm)
	if _, err := p.CanAccessUpload(1, permissions.RoleNormal, 100); err == nil {
		t.Error("句柄已关闭时应返回错误")
	}
}

// newMigratedHandle 建内存库并全量迁移（错误路径测试用，由测试自行关闭句柄）。
func newMigratedHandle(t *testing.T) *sql.DB {
	t.Helper()
	handle, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { handle.Close() })
	if err := db.Migrate(handle, migrations.FS); err != nil {
		t.Fatalf("全量迁移: %v", err)
	}
	return handle
}

// TestClosedHandleErrors 底层查询失败（以关闭句柄触发）时各判定统一报错而非 panic：
// EntryScopeForType / CanViewType / IsArchived 的错误路径。
func TestClosedHandleErrors(t *testing.T) {
	handle := newMigratedHandle(t)
	pm, err := permissions.NewManager(handle)
	if err != nil {
		t.Fatalf("加载矩阵: %v", err)
	}
	handle.Close()
	p := New(handle, pm)

	if _, err := p.EntryScopeForType(permissions.RoleNormal, 1, "view"); err == nil {
		t.Error("EntryScopeForType 句柄已关闭时应返回错误")
	}
	if _, err := p.CanViewType(permissions.RoleNormal, 1); err == nil {
		t.Error("CanViewType 句柄已关闭时应返回错误")
	}
	if _, err := p.IsArchived(1); err == nil {
		t.Error("IsArchived 句柄已关闭时应返回错误")
	}
}
