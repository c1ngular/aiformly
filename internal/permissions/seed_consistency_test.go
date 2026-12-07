package permissions

import (
	"database/sql"
	"testing"

	"github.com/c1ngular/aiformly/internal/db"
	"github.com/c1ngular/aiformly/migrations"

	_ "modernc.org/sqlite"
)

// TestMatrixMatchesSeeds 跑完全部迁移后，矩阵每一格必须等于代码种子。
//
// 这是迁移种子与代码种子漂移的守护测试。历史上 0017 给 entries.view 种子了
// 非法值 'allow'（view 是作用域型动作，取值域 deny/own/all），0019 的
// INSERT OR IGNORE 因主键冲突被静默吞掉、随后又删掉了源设置——结果 Reload
// 丢弃非法残留值、回退代码种子 all，升级前设为 own 的部署静默变成全量可见。
// 该缺陷长期未被发现，正是因为缺一条「迁移结果 == 代码种子」的断言。
func TestMatrixMatchesSeeds(t *testing.T) {
	handle, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("打开内存库: %v", err)
	}
	t.Cleanup(func() { handle.Close() })
	if err := db.Migrate(handle, migrations.FS); err != nil {
		t.Fatalf("全量迁移: %v", err)
	}

	pm, err := NewManager(handle)
	if err != nil {
		t.Fatalf("加载矩阵: %v", err)
	}
	matrix := pm.Matrix()

	for _, role := range []string{RoleAdmin, RoleNormal} {
		for _, mod := range Catalog {
			for _, a := range mod.Actions {
				key := mod.Name + "." + a.Name
				want := DefaultValue(role, mod.Name, a.Name)
				got, ok := matrix[role][key]
				if !ok {
					t.Errorf("%s %s: 矩阵缺格（Matrix() 应按目录补全种子）", role, key)
					continue
				}
				if got != want {
					t.Errorf("%s %s = %q, 代码种子 = %q —— 迁移种子与代码种子漂移，"+
						"部署侧看到的可配置面与实际生效面不一致", role, key, got, want)
				}
			}
		}
	}
}

// TestNoInvalidSeedValues 迁移写入的每个格子取值必须在该动作的取值域内。
// 非法值会被 Reload 静默丢弃并回退代码种子——即「配了等于没配」，
// 因此必须在迁移层面就拦住。
func TestNoInvalidSeedValues(t *testing.T) {
	handle, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("打开内存库: %v", err)
	}
	t.Cleanup(func() { handle.Close() })
	if err := db.Migrate(handle, migrations.FS); err != nil {
		t.Fatalf("全量迁移: %v", err)
	}

	rows, err := handle.Query(`SELECT role, module, action, value FROM role_module_permissions`)
	if err != nil {
		t.Fatalf("查询矩阵: %v", err)
	}
	defer rows.Close()
	for rows.Next() {
		var role, module, action, value string
		if err := rows.Scan(&role, &module, &action, &value); err != nil {
			t.Fatalf("扫描: %v", err)
		}
		if !IsConfigurableRole(role) {
			t.Errorf("矩阵含不可配置角色 %q（systemadmin 为代码地板，不应入库）", role)
			continue
		}
		if !ValidValue(module, action, value) {
			t.Errorf("迁移种子非法: %s %s.%s = %q 不在取值域内——"+
				"Reload 会静默丢弃该格并回退代码种子", role, module, action, value)
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("遍历: %v", err)
	}
}
