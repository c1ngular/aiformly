package policy

import (
	"database/sql"
	"testing"

	"github.com/c1ngular/aiformly/internal/db"
	"github.com/c1ngular/aiformly/internal/permissions"
	"github.com/c1ngular/aiformly/migrations"

	_ "modernc.org/sqlite"
)

// newPolicyFixture 建库并预置：
//   - 用户 1(alice) / 2(bob) / 3(carol)
//   - 类型 1「可见」(enabled,archived=0)
//     类型 2「不可见」(enabled, normal view=deny)
//     类型 3「停用」(enabled=0, archived=0) —— 历史可读可改，禁止新增
//     类型 4「归档」(enabled=0, archived=1) —— 历史只读，可查询可导出
//   - 字段 1..4（image，各属一个类型）
//   - 记录 10(t1,alice) / 11(t1,bob) / 20(t2,alice) / 30(t3,alice) / 40(t4,alice)
//   - 附件 100(→记录10) / 101(→记录20) / 102(→记录30) / 103(无引用) / 104(→记录40)
//     全部由 alice 上传
func newPolicyFixture(t *testing.T) (*Policy, *sql.DB) {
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
			(1, 'alice', 'x', '阿花'), (2, 'bob', 'x', '阿伟'), (3, 'carol', 'x', '小卡')`,
		`INSERT INTO registry_types (id, code, name, enabled, archived, config) VALUES
			(1, 'visible',  '可见类型',   1, 0, ''),
			(2, 'hidden',   '不可见类型', 1, 0, '{"permissions":{"normal":{"view":"deny"}}}'),
			(3, 'disabled', '停用类型',   0, 0, ''),
			(4, 'archived', '归档类型',   0, 1, '')`,
		`INSERT INTO fields (id, registry_type_id, key, name, field_type, sort_order, enabled) VALUES
			(1, 1, 'pic', '图片', 'image', 0, 1),
			(2, 2, 'pic', '图片', 'image', 0, 1),
			(3, 3, 'pic', '图片', 'image', 0, 1),
			(4, 4, 'pic', '图片', 'image', 0, 1)`,
		`INSERT INTO entries (id, registry_type_id, created_by, updated_by, created_at, updated_at) VALUES
			(10, 1, 1, 1, datetime('now'), datetime('now')),
			(11, 1, 2, 2, datetime('now'), datetime('now')),
			(20, 2, 1, 1, datetime('now'), datetime('now')),
			(30, 3, 1, 1, datetime('now'), datetime('now')),
			(40, 4, 1, 1, datetime('now'), datetime('now'))`,
		`INSERT INTO entry_values (entry_id, field_id, value) VALUES
			(10, 1, '100'), (20, 2, '101'), (30, 3, '102'), (40, 4, '104')`,
		// 附件引用表与 entry_values 同步（生产由 entries 创建/更新同事务维护）
		`INSERT INTO entry_upload_refs (upload_id, entry_id, field_id) VALUES
			(100, 10, 1), (101, 20, 2), (102, 30, 3), (104, 40, 4)`,
		`INSERT INTO uploads (id, stored_name, original_name, mime, size, kind, uploaded_by) VALUES
			(100, 'a.png', 'a.png', 'image/png', 1, 'image', 1),
			(101, 'b.png', 'b.png', 'image/png', 1, 'image', 1),
			(102, 'c.png', 'c.png', 'image/png', 1, 'image', 1),
			(103, 'd.png', 'd.png', 'image/png', 1, 'image', 1),
			(104, 'e.png', 'e.png', 'image/png', 1, 'image', 1)`,
	}
	for _, s := range seed {
		if _, err := handle.Exec(s); err != nil {
			t.Fatalf("预置数据: %v: %s", err, s)
		}
	}
	pm, err := permissions.NewManager(handle)
	if err != nil {
		t.Fatalf("加载矩阵: %v", err)
	}
	return New(handle, pm), handle
}

// TestCanAccessUploadUploader 上传者本人始终可访问——填报流程是「先上传再保存记录」，
// 上传后必须能预览/回显，否则表单不可用。
func TestCanAccessUploadUploader(t *testing.T) {
	p, _ := newPolicyFixture(t)
	// 103 无任何引用记录，alice 仍可访问（自己是上传者）
	ok, err := p.CanAccessUpload(1, permissions.RoleNormal, 103)
	if err != nil {
		t.Fatalf("CanAccessUpload: %v", err)
	}
	if !ok {
		t.Error("上传者本人应可访问自己的附件（即使尚无记录引用）")
	}
}

// TestCanAccessUploadForeignDenied 他人附件：无可见引用记录时拒绝。
// 这是附件 IDOR 的核心回归——id 为自增整数，不做此校验即可枚举下载。
func TestCanAccessUploadForeignDenied(t *testing.T) {
	p, _ := newPolicyFixture(t)
	ok, err := p.CanAccessUpload(2, permissions.RoleNormal, 101)
	if err != nil {
		t.Fatalf("CanAccessUpload: %v", err)
	}
	if ok {
		t.Error("bob 不应能访问附件 101（唯一引用记录属 view=deny 的类型 2）")
	}
	// 孤儿附件：无引用记录，仅上传者可访问
	if ok, err := p.CanAccessUpload(2, permissions.RoleNormal, 103); err != nil || ok {
		t.Errorf("孤儿附件 103 对非上传者应拒绝 (ok=%v err=%v)", ok, err)
	}
}

// TestCanAccessUploadVisibleReference 存在可见引用记录时放行——
// 含停用与归档类型：历史数据仍可读，附件随之可访问。
func TestCanAccessUploadVisibleReference(t *testing.T) {
	p, _ := newPolicyFixture(t)
	cases := []struct {
		uploadID int64
		why      string
	}{
		{100, "引用记录属启用类型 1"},
		{102, "引用记录属停用类型 3（历史可读）"},
		{104, "引用记录属归档类型 4（历史只读可查）"},
	}
	for _, c := range cases {
		ok, err := p.CanAccessUpload(2, permissions.RoleNormal, c.uploadID)
		if err != nil {
			t.Fatalf("CanAccessUpload(%d): %v", c.uploadID, err)
		}
		if !ok {
			t.Errorf("附件 %d 应可访问：%s", c.uploadID, c.why)
		}
	}
}

// TestCanAccessUploadOwnScope own 作用域下仅引用记录属本人时放行。
func TestCanAccessUploadOwnScope(t *testing.T) {
	p, handle := newPolicyFixture(t)
	if _, err := handle.Exec(`UPDATE role_module_permissions SET value = 'own'
		WHERE role = 'normal' AND module = 'entries' AND action = 'view'`); err != nil {
		t.Fatalf("改矩阵: %v", err)
	}
	pm, err := permissions.NewManager(handle)
	if err != nil {
		t.Fatalf("重载矩阵: %v", err)
	}
	p = New(handle, pm)

	// 100 被记录 10（alice 创建）引用：bob(own) 不可见；alice 本人是上传者仍可访问
	if ok, err := p.CanAccessUpload(2, permissions.RoleNormal, 100); err != nil || ok {
		t.Errorf("own 作用域下 bob 不应访问 alice 记录的附件 (ok=%v err=%v)", ok, err)
	}
	if ok, err := p.CanAccessUpload(1, permissions.RoleNormal, 100); err != nil || !ok {
		t.Errorf("alice 应可访问 (ok=%v err=%v)", ok, err)
	}
}

// TestCanAccessUploadSystemAdminFloor 系统管理员地板不受矩阵与生命周期限制，
// 但无任何引用记录的孤儿附件仍仅上传者可访问（没有记录可承载权限）。
func TestCanAccessUploadSystemAdminFloor(t *testing.T) {
	p, _ := newPolicyFixture(t)
	for _, id := range []int64{100, 101, 102, 104} {
		ok, err := p.CanAccessUpload(3, permissions.RoleSystemAdmin, id)
		if err != nil {
			t.Fatalf("CanAccessUpload(%d): %v", id, err)
		}
		if !ok {
			t.Errorf("systemadmin 应可访问附件 %d（代码地板全量）", id)
		}
	}
	if ok, err := p.CanAccessUpload(3, permissions.RoleSystemAdmin, 103); err != nil || ok {
		t.Errorf("孤儿附件 103 无引用记录，carol 非上传者应拒绝 (ok=%v err=%v)", ok, err)
	}
}

// TestCanAccessUploadMissing 不存在的附件返回 false（不泄漏存在性）。
func TestCanAccessUploadMissing(t *testing.T) {
	p, _ := newPolicyFixture(t)
	ok, err := p.CanAccessUpload(1, permissions.RoleSystemAdmin, 9999)
	if err != nil {
		t.Fatalf("CanAccessUpload: %v", err)
	}
	if ok {
		t.Error("不存在的附件应返回 false")
	}
}

// TestEntryScopeLifecycle 两标志生命周期：
//
//	停用（enabled=0）：禁止新增，历史数据仍可读可改可导出；
//	归档（archived=1）：历史只读——可查询可导出，不可新增/修改/删除。
//
// systemadmin 为代码地板，不受生命周期限制。
func TestEntryScopeLifecycle(t *testing.T) {
	p, _ := newPolicyFixture(t)

	type want struct {
		view, create, update, delete, export string
	}
	cases := []struct {
		name   string
		typeID int64
		role   string
		want   want
	}{
		{"启用类型 normal", 1, permissions.RoleNormal,
			want{permissions.ValueAll, permissions.ValueAllow, permissions.ValueOwn, permissions.ValueOwn, permissions.ValueAllow}},
		{"停用类型 normal：仅禁止新增", 3, permissions.RoleNormal,
			want{permissions.ValueAll, permissions.ValueDeny, permissions.ValueOwn, permissions.ValueOwn, permissions.ValueAllow}},
		{"归档类型 normal：历史只读", 4, permissions.RoleNormal,
			want{permissions.ValueAll, permissions.ValueDeny, permissions.ValueDeny, permissions.ValueDeny, permissions.ValueAllow}},
		{"归档类型 admin：同样只读", 4, permissions.RoleAdmin,
			want{permissions.ValueAll, permissions.ValueDeny, permissions.ValueDeny, permissions.ValueDeny, permissions.ValueAllow}},
		{"归档类型 systemadmin：地板不受限", 4, permissions.RoleSystemAdmin,
			want{permissions.ValueAll, permissions.ValueAllow, permissions.ValueAll, permissions.ValueAll, permissions.ValueAllow}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			for action, w := range map[string]string{
				"view": c.want.view, "create": c.want.create, "update": c.want.update,
				"delete": c.want.delete, "export": c.want.export,
			} {
				got, err := p.EntryScopeForType(c.role, c.typeID, action)
				if err != nil {
					t.Fatalf("%s: %v", action, err)
				}
				if got != w {
					t.Errorf("%s = %q, want %q", action, got, w)
				}
			}
		})
	}

	// 不存在的类型对任何角色都 deny
	for _, role := range []string{permissions.RoleSystemAdmin, permissions.RoleAdmin, permissions.RoleNormal} {
		if scope, err := p.EntryScopeForType(role, 9999, "view"); err != nil || scope != permissions.ValueDeny {
			t.Errorf("%s 不存在的类型 view = %q (err=%v), want deny", role, scope, err)
		}
	}
}

// TestVisibleTypesIncludesDisabledAndArchived 检索/统计的可见集合含停用与归档类型
// （历史数据可查），但排除 view=deny 的类型。
func TestVisibleTypesIncludesDisabledAndArchived(t *testing.T) {
	p, _ := newPolicyFixture(t)
	s, err := p.VisibleTypes(permissions.RoleNormal, 2)
	if err != nil {
		t.Fatalf("VisibleTypes: %v", err)
	}
	got := map[int64]bool{}
	for _, id := range append(append([]int64{}, s.AllTypes...), s.OwnTypes...) {
		got[id] = true
	}
	if got[2] {
		t.Error("view=deny 的类型 2 不应出现在可见集合")
	}
	for _, id := range []int64{1, 3, 4} {
		if !got[id] {
			t.Errorf("类型 %d 应可见（停用/归档类型的历史数据可查）", id)
		}
	}
}

// TestCanGrantRole 统一的授权规则：不能授予自己没有的权限。
// 取代原先「admin 只能编辑 normal 行」的特例。
func TestCanGrantRole(t *testing.T) {
	p, handle := newPolicyFixture(t)
	pm, err := permissions.NewManager(handle)
	if err != nil {
		t.Fatalf("加载矩阵: %v", err)
	}
	_ = p

	if !pm.CanGrantRole(permissions.RoleSystemAdmin, permissions.RoleAdmin) {
		t.Error("systemadmin 地板应可授予任何角色")
	}
	// 同级授予被拒：权限集合完全相同等于允许自我复制账号（横向扩散）
	if pm.CanGrantRole(permissions.RoleNormal, permissions.RoleNormal) {
		t.Error("normal 不应能授予 normal（同级）")
	}
	if pm.CanGrantRole(permissions.RoleAdmin, permissions.RoleAdmin) {
		t.Error("admin 不应能授予 admin（同级）")
	}
	// admin 持有 normal 没有的权限（field_admin 等），故 normal 不能授予 admin
	if pm.CanGrantRole(permissions.RoleNormal, permissions.RoleAdmin) {
		t.Error("normal 不应能授予 admin（admin 持有 normal 没有的权限）")
	}
	// admin 的权限覆盖 normal 且严格更大 → 可授予
	if !pm.CanGrantRole(permissions.RoleAdmin, permissions.RoleNormal) {
		t.Error("admin 应可授予 normal（严格更小）")
	}

	// 自建「审核员」：只能流转，不能编辑
	if _, err := handle.Exec(`INSERT INTO roles (key, name, builtin, sort_order)
		VALUES ('reviewer', '审核员', 0, 3)`); err != nil {
		t.Fatalf("建角色: %v", err)
	}
	if _, err := handle.Exec(`INSERT INTO role_module_permissions (role, module, action, value) VALUES
		('reviewer', 'entries', 'view', 'all'),
		('reviewer', 'entries', 'create', 'deny'),
		('reviewer', 'entries', 'update', 'deny'),
		('reviewer', 'entries', 'delete', 'deny'),
		('reviewer', 'entries', 'export', 'allow'),
		('reviewer', 'workflow', 'transition', 'allow')`); err != nil {
		t.Fatalf("写矩阵: %v", err)
	}
	pm2, err := permissions.NewManager(handle)
	if err != nil {
		t.Fatalf("重载矩阵: %v", err)
	}
	if !pm2.RoleExists("reviewer") {
		t.Fatal("自建角色应存在于角色表")
	}
	// admin 持有 reviewer 的全部权限且严格更大 → 可授予
	if !pm2.CanGrantRole(permissions.RoleAdmin, "reviewer") {
		t.Error("admin 应可授予 reviewer（权限为其严格子集）")
	}
	// reviewer 不能授予 admin（缺 field_admin 等）
	if pm2.CanGrantRole("reviewer", permissions.RoleAdmin) {
		t.Error("reviewer 不应能授予 admin")
	}
	// reviewer 不能授予 normal：normal 有 update=own，reviewer 是 deny → 不覆盖
	if pm2.CanGrantRole("reviewer", permissions.RoleNormal) {
		t.Error("reviewer 的 update=deny 不覆盖 normal 的 update=own，不应可授予")
	}
}

// TestCovers 权限值覆盖关系。
func TestCovers(t *testing.T) {
	cases := []struct {
		actor, target string
		want          bool
	}{
		{permissions.ValueAll, permissions.ValueAll, true},
		{permissions.ValueAll, permissions.ValueOwn, true},
		{permissions.ValueOwn, permissions.ValueOwn, true},
		{permissions.ValueOwn, permissions.ValueAll, false},
		{permissions.ValueDeny, permissions.ValueOwn, false},
		{permissions.ValueDeny, permissions.ValueDeny, true},
		{permissions.ValueAllow, permissions.ValueAllow, true},
		{permissions.ValueAllow, permissions.ValueDeny, true},
	}
	for _, c := range cases {
		if got := permissions.Covers(c.actor, c.target); got != c.want {
			t.Errorf("Covers(%q,%q) = %v, want %v", c.actor, c.target, got, c.want)
		}
	}
}
