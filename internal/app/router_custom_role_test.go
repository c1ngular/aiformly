package app

import (
	"net/http"
	"testing"

	"github.com/c1ngular/aiformly/internal/middleware"
)

// 自定义角色全流程：建角色（deny-by-default）→ 矩阵逐格授权 → 即时生效 →
// 角色增删改规则（重复 409 / 内置保护 403 / 有用户引用 409 / 无引用 200）。
// 授权规则（不能授予自己没有的权限）由 systemadmin 地板逐格放行来验证。

// TestCustomRoleLifecycle 自定义角色从创建到删除的完整生命周期。
func TestCustomRoleLifecycle(t *testing.T) {
	cfg, router, handle := newTestEnv(t)

	sa := seedUser(t, handle, "role_sa", middleware.RoleSystemAdmin)
	saToken, saCSRF := makeSession(t, handle, cfg, sa)

	// —— 创建：新角色不携带任何权限（deny-by-default） ——
	rec := doReq(t, router, cfg, http.MethodPost, "/api/roles", saToken, saCSRF,
		`{"key":"auditor","name":"审核员","sort_order":9}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST /api/roles = %d, want 201: %s", rec.Code, rec.Body.String())
	}

	// key 格式非法 → 400（大写开头/非法字符）
	if rec := doReq(t, router, cfg, http.MethodPost, "/api/roles", saToken, saCSRF,
		`{"key":"Bad-Key","name":"非法标识"}`); rec.Code != http.StatusBadRequest {
		t.Errorf("非法 key 建角色 = %d, want 400", rec.Code)
	}

	// 重复 key → 409
	if rec := doReq(t, router, cfg, http.MethodPost, "/api/roles", saToken, saCSRF,
		`{"key":"auditor","name":"重复审核员"}`); rec.Code != http.StatusConflict {
		t.Errorf("重复 key 建角色 = %d, want 409", rec.Code)
	}

	// 角色列表包含新角色（自定义角色出现在矩阵页下拉里）
	if rec := doReq(t, router, cfg, http.MethodGet, "/api/roles", saToken, "", ""); rec.Code != http.StatusOK {
		t.Fatalf("GET /api/roles = %d, want 200", rec.Code)
	}

	// —— deny-by-default：auditor 用户无任何模块权限 ——
	auditor := seedUser(t, handle, "role_auditor", "auditor")
	audToken, audCSRF := makeSession(t, handle, cfg, auditor)

	// module 守卫：users.view / type_admin.admin / perm_admin.admin 全部 deny
	if rec := doReq(t, router, cfg, http.MethodGet, "/api/users", audToken, "", ""); rec.Code != http.StatusForbidden {
		t.Errorf("未授权 auditor GET /api/users = %d, want 403", rec.Code)
	}
	if rec := doReq(t, router, cfg, http.MethodPost, "/api/registry-types", audToken, audCSRF,
		`{"code":"auditor_type","name":"类型"}`); rec.Code != http.StatusForbidden {
		t.Errorf("未授权 auditor POST /api/registry-types = %d, want 403", rec.Code)
	}
	// session 级读端点仍可达：类型列表 200（deny 类型被过滤，列表可为空）
	if rec := doReq(t, router, cfg, http.MethodGet, "/api/registry-types", audToken, "", ""); rec.Code != http.StatusOK {
		t.Errorf("未授权 auditor GET /api/registry-types = %d, want 200", rec.Code)
	}
	// 角色列表 handler 内收口（users.admin/perm_admin.admin 均无）→ 403
	if rec := doReq(t, router, cfg, http.MethodGet, "/api/roles", audToken, "", ""); rec.Code != http.StatusForbidden {
		t.Errorf("未授权 auditor GET /api/roles = %d, want 403", rec.Code)
	}

	// —— 矩阵逐格授予：users.view=allow → 用户列表立即放行 ——
	if rec := doReq(t, router, cfg, http.MethodPut, "/api/permissions", saToken, saCSRF,
		`{"role":"auditor","cells":{"users.view":"allow"}}`); rec.Code != http.StatusOK {
		t.Fatalf("授予 auditor users.view = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if rec := doReq(t, router, cfg, http.MethodGet, "/api/users", audToken, "", ""); rec.Code != http.StatusOK {
		t.Errorf("授权后 auditor GET /api/users = %d, want 200", rec.Code)
	}
	// 未授予的模块仍然 deny（deny-by-default 不因单格授权而扩散）
	if rec := doReq(t, router, cfg, http.MethodGet, "/api/permissions", audToken, "", ""); rec.Code != http.StatusForbidden {
		t.Errorf("未授予的 perm_admin 仍应 403, got %d", rec.Code)
	}
	if rec := doReq(t, router, cfg, http.MethodGet, "/api/audit-logs", audToken, "", ""); rec.Code != http.StatusForbidden {
		t.Errorf("未授予的 system.admin 仍应 403, got %d", rec.Code)
	}

	// —— 收回授权：users.view=deny → 立即 403 ——
	if rec := doReq(t, router, cfg, http.MethodPut, "/api/permissions", saToken, saCSRF,
		`{"role":"auditor","cells":{"users.view":"deny"}}`); rec.Code != http.StatusOK {
		t.Fatalf("收回 auditor users.view = %d, want 200", rec.Code)
	}
	if rec := doReq(t, router, cfg, http.MethodGet, "/api/users", audToken, "", ""); rec.Code != http.StatusForbidden {
		t.Errorf("收回后 auditor GET /api/users = %d, want 403", rec.Code)
	}

	// —— 改名：自定义角色可改名 ——
	if rec := doReq(t, router, cfg, http.MethodPut, "/api/roles/auditor", saToken, saCSRF,
		`{"name":"审核员二号"}`); rec.Code != http.StatusOK {
		t.Errorf("PUT /api/roles/auditor = %d, want 200", rec.Code)
	}
	// 不存在的角色 → 404
	if rec := doReq(t, router, cfg, http.MethodPut, "/api/roles/no-such-role", saToken, saCSRF,
		`{"name":"幽灵"}`); rec.Code != http.StatusNotFound {
		t.Errorf("PUT 不存在角色 = %d, want 404", rec.Code)
	}

	// —— 内置角色保护：不可改名、不可删除（systemadmin 也不例外） ——
	for _, key := range []string{"systemadmin", "admin", "normal"} {
		if rec := doReq(t, router, cfg, http.MethodPut, "/api/roles/"+key, saToken, saCSRF,
			`{"name":"试图改名"}`); rec.Code != http.StatusForbidden {
			t.Errorf("改名内置角色 %s = %d, want 403", key, rec.Code)
		}
		if rec := doReq(t, router, cfg, http.MethodDelete, "/api/roles/"+key, saToken, saCSRF, ""); rec.Code != http.StatusForbidden {
			t.Errorf("删除内置角色 %s = %d, want 403", key, rec.Code)
		}
	}
	// 运营管理员（perm_admin.admin=allow 可达删除端点）同样被内置保护拦截
	ad := seedUser(t, handle, "role_ad", middleware.RoleAdmin)
	adToken, adCSRF := makeSession(t, handle, cfg, ad)
	if rec := doReq(t, router, cfg, http.MethodDelete, "/api/roles/systemadmin", adToken, adCSRF, ""); rec.Code != http.StatusForbidden {
		t.Errorf("admin 删除内置角色 = %d, want 403", rec.Code)
	}
	// 普通用户 module 守卫直接 403
	nm := seedUser(t, handle, "role_nm", middleware.RoleNormal)
	nmToken, nmCSRF := makeSession(t, handle, cfg, nm)
	if rec := doReq(t, router, cfg, http.MethodDelete, "/api/roles/systemadmin", nmToken, nmCSRF, ""); rec.Code != http.StatusForbidden {
		t.Errorf("normal 删除内置角色 = %d, want 403", rec.Code)
	}

	// —— 删除：仍有用户属于该角色 → 409（防悬空账号静默降权） ——
	if rec := doReq(t, router, cfg, http.MethodDelete, "/api/roles/auditor", saToken, saCSRF, ""); rec.Code != http.StatusConflict {
		t.Errorf("删除仍有用户的角色 = %d, want 409", rec.Code)
	}

	// 用户改回 normal 后删除 → 200；角色消失且不可再用
	if _, err := handle.Exec(`UPDATE users SET role = 'normal' WHERE id = ?`, auditor); err != nil {
		t.Fatal(err)
	}
	if rec := doReq(t, router, cfg, http.MethodDelete, "/api/roles/auditor", saToken, saCSRF, ""); rec.Code != http.StatusOK {
		t.Errorf("删除无引用自定义角色 = %d, want 200", rec.Code)
	}
	if rec := doReq(t, router, cfg, http.MethodDelete, "/api/roles/auditor", saToken, saCSRF, ""); rec.Code != http.StatusNotFound {
		t.Errorf("重复删除已删角色 = %d, want 404", rec.Code)
	}
}

// TestCustomRoleGrantRequiresElevation admin（perm_admin.admin=allow）可建角色、
// 可对下级行授权；但授予自己未持有的权限被拒绝（不能授予自己没有的权限）。
func TestCustomRoleGrantRequiresElevation(t *testing.T) {
	cfg, router, handle := newTestEnv(t)

	sa := seedUser(t, handle, "grant_sa", middleware.RoleSystemAdmin)
	ad := seedUser(t, handle, "grant_ad", middleware.RoleAdmin)
	saToken, saCSRF := makeSession(t, handle, cfg, sa)
	adToken, adCSRF := makeSession(t, handle, cfg, ad)

	// admin 可建自定义角色（perm_admin.admin=allow）
	if rec := doReq(t, router, cfg, http.MethodPost, "/api/roles", adToken, adCSRF,
		`{"key":"viewer","name":"只读访客"}`); rec.Code != http.StatusCreated {
		t.Fatalf("admin POST /api/roles = %d, want 201", rec.Code)
	}

	// admin 授予自己未持有的 system.admin → 拒绝（越权防线）
	if rec := doReq(t, router, cfg, http.MethodPut, "/api/permissions", adToken, adCSRF,
		`{"role":"viewer","cells":{"system.admin":"allow"}}`); rec.Code != http.StatusForbidden {
		t.Errorf("admin 授予自己没有的 system.admin = %d, want 403", rec.Code)
	}

	// admin 授予自己持有的 users.view=allow → 放行
	if rec := doReq(t, router, cfg, http.MethodPut, "/api/permissions", adToken, adCSRF,
		`{"role":"viewer","cells":{"users.view":"allow"}}`); rec.Code != http.StatusOK {
		t.Errorf("admin 授予自己持有的 users.view = %d, want 200", rec.Code)
	}

	// systemadmin 地板：任何格子都可授予（含 admin 自己没有的 system.admin）
	if rec := doReq(t, router, cfg, http.MethodPut, "/api/permissions", saToken, saCSRF,
		`{"role":"viewer","cells":{"system.admin":"allow"}}`); rec.Code != http.StatusOK {
		t.Errorf("systemadmin 授予 system.admin = %d, want 200", rec.Code)
	}
}
