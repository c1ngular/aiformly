package app

import (
	"crypto/ed25519"
	"crypto/rand"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/c1ngular/aiformly/internal/license"
	"github.com/c1ngular/aiformly/internal/middleware"
	"github.com/c1ngular/aiformly/internal/permissions"
)

// 授权只读守卫（链尾 ReadOnly）端到端验证：license expired 状态下，
// 全部写路由返回 403 且错误体可识别（license_expired_readonly）；
// 豁免端点（续期上传/登出/Excel 导出）与全部读端点不受影响。
// 中间件级语义（宽限/禁用态）由 internal/middleware 的单测覆盖，
// 这里验证「真实路由装配下守卫确实在链上」——防装配回归。

// writeExpiredLicense 用独立密钥对签发一份深度过期的授权文件，返回管理器。
// 过期判定：now > expires + GracePeriod（14 天）→ StateExpired。
func writeExpiredLicense(t *testing.T, dir string) *license.Manager {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	claims := license.Claims{
		ID:       "LIC-RO-TEST",
		Licensee: "只读测试",
		Tier:     "pro",
		Expires:  time.Now().Add(-license.GracePeriod - 24*time.Hour),
	}
	data, err := license.SignFile(priv, claims)
	if err != nil {
		t.Fatalf("签发过期授权: %v", err)
	}
	path := filepath.Join(dir, "license.json")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	// 用同一密钥对的公钥构造管理器（与 middleware 单测同法；
	// 内嵌公钥仅用于生产验签，测试需要自带密钥对）
	mgr := license.NewManager(priv.Public().(ed25519.PublicKey), path, nil)
	if err := mgr.Reload(); err != nil {
		t.Fatalf("加载过期授权: %v", err)
	}
	if mgr.State() != license.StateExpired {
		t.Fatalf("预置授权状态 = %s, want expired", mgr.State())
	}
	return mgr
}

// TestLicenseReadOnlyEnforcement 过期授权下的读写分流。
func TestLicenseReadOnlyEnforcement(t *testing.T) {
	cfg, _, handle := newTestEnv(t)

	roCfg := *cfg
	roCfg.License.File = filepath.Join(t.TempDir(), "license.json")
	mgr := writeExpiredLicense(t, filepath.Dir(roCfg.License.File))

	pm, err := permissions.NewManager(handle)
	if err != nil {
		t.Fatalf("加载权限矩阵: %v", err)
	}
	router, rr := newRouter(&roCfg, handle, mgr, pm)

	sa := seedUser(t, handle, "ro_sa", middleware.RoleSystemAdmin)
	token, csrf := makeSession(t, handle, &roCfg, sa)

	// 路径参数占位实参（守卫拦截早于业务校验，无需真实资源）
	resolve := func(pattern string) string {
		for k, v := range map[string]string{
			"{id}":   "999999",
			"{key}":  "ro-no-such-role",
			"{name}": "backup-20260101T000000.db",
		} {
			pattern = strings.ReplaceAll(pattern, k, v)
		}
		return pattern
	}

	// —— 写路由：非豁免一律 403 + license_expired_readonly ——
	var checked int
	for _, s := range rr.specs {
		if s.Guard == guardPublic ||
			(s.Method != http.MethodPost && s.Method != http.MethodPut && s.Method != http.MethodDelete) {
			continue
		}
		target := resolve(s.Pattern)
		if license.WriteExempt(target) {
			continue // 豁免端点单独验证
		}
		checked++
		rec := doReq(t, router, &roCfg, s.Method, target, token, csrf, "")
		if rec.Code != http.StatusForbidden {
			t.Errorf("只读态 %s %s = %d, want 403", s.Method, s.Pattern, rec.Code)
			continue
		}
		if !strings.Contains(rec.Body.String(), "license_expired_readonly") {
			t.Errorf("只读态 %s %s 错误体缺少 license_expired_readonly 标识: %s",
				s.Method, s.Pattern, rec.Body.String())
		}
	}
	if checked == 0 {
		t.Fatal("未从路由声明中解析到任何非豁免写路由")
	}

	// —— 豁免端点：续期通道 / 导出 / 登出 ——
	// POST /api/license：sa 地板放行 + 只读豁免 → 进入 handler；
	// license.file 已配置但缺 multipart → 400（到达业务层即证明未被打只读拦截）
	if rec := doReq(t, router, &roCfg, http.MethodPost, "/api/license", token, csrf, ""); rec.Code != http.StatusBadRequest {
		t.Errorf("只读态续期上传（缺文件）= %d, want 400（豁免通道应可达）: %s", rec.Code, rec.Body.String())
	}
	// Excel 导出：豁免端点在只读态仍可达。需真实类型（handler 先校验类型存在）
	// 且至少一个启用字段，filtered 模式完整走通 → 200 流式响应
	mustExec(t, handle, `
		INSERT INTO registry_types (code, name, sort_order, enabled, archived)
		VALUES ('ro_type', '只读测试类型', 1, 1, 0)`)
	roTypeID := mustQueryInt(t, handle, `SELECT id FROM registry_types WHERE code = 'ro_type'`)
	mustExec(t, handle, `
		INSERT INTO fields (registry_type_id, key, name, field_type, sort_order, enabled)
		VALUES (?, 'ro_f1', '只读字段', 'text', 0, 1)`, roTypeID)
	// 至少一条记录：无记录时导出 400「没有可导出的记录」
	mustExec(t, handle, `
		INSERT INTO entries (registry_type_id, created_by, updated_by) VALUES (?, ?, ?)`,
		roTypeID, sa, sa)
	if rec := doReq(t, router, &roCfg, http.MethodPost,
		fmt.Sprintf("/api/registry-types/%d/entries/export", roTypeID), token, csrf,
		`{"mode":"filtered"}`); rec.Code != http.StatusOK {
		t.Errorf("只读态 Excel 导出 = %d, want 200（豁免端点应完整走通）: %s", rec.Code, rec.Body.String())
	}
	// 登出：会话卫生操作，豁免且参数完备 → 200（放最后，避免销毁会话影响后续断言）
	if rec := doReq(t, router, &roCfg, http.MethodPost, "/api/auth/logout", token, csrf, ""); rec.Code != http.StatusOK {
		t.Errorf("只读态登出 = %d, want 200", rec.Code)
	}
	if rec := doReq(t, router, &roCfg, http.MethodGet, "/api/auth/me", token, "", ""); rec.Code != http.StatusUnauthorized {
		t.Errorf("注销后会话 = %d, want 401", rec.Code)
	}
}

// TestLicenseReadOnlyReadsStillWork 过期授权下读端点不受影响（抽查覆盖
// 公开/会话/模块三级守卫的 GET 路由）。
func TestLicenseReadOnlyReadsStillWork(t *testing.T) {
	cfg, _, handle := newTestEnv(t)

	roCfg := *cfg
	roCfg.License.File = filepath.Join(t.TempDir(), "license.json")
	mgr := writeExpiredLicense(t, filepath.Dir(roCfg.License.File))

	pm, err := permissions.NewManager(handle)
	if err != nil {
		t.Fatalf("加载权限矩阵: %v", err)
	}
	router, _ := newRouter(&roCfg, handle, mgr, pm)

	sa := seedUser(t, handle, "ro_read_sa", middleware.RoleSystemAdmin)
	token, _ := makeSession(t, handle, &roCfg, sa)

	for _, route := range []struct{ desc, target string }{
		{"健康检查", "/api/health"},
		{"本人身份", "/api/auth/me"},
		{"授权状态", "/api/license"},
		{"类型列表", "/api/registry-types"},
		{"用户列表", "/api/users"},
		{"审计日志", "/api/audit-logs"},
		{"运行时设置", "/api/settings"},
		{"汇总统计", "/api/stats/summary"},
	} {
		if rec := doReq(t, router, &roCfg, http.MethodGet, route.target, token, "", ""); rec.Code != http.StatusOK {
			t.Errorf("只读态 %s GET %s = %d, want 200", route.desc, route.target, rec.Code)
		}
	}
}

// TestLicenseGraceAllowsWrites 宽限态（grace）写路由不拦截：授权过期但在
// 14 天宽限期内，业务照常（与中间件单测互为印证的端到端版本）。
func TestLicenseGraceAllowsWrites(t *testing.T) {
	cfg, _, handle := newTestEnv(t)

	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	claims := license.Claims{ID: "LIC-GRACE", Licensee: "宽限测试", Tier: "pro",
		Expires: time.Now().Add(-time.Hour)} // 过期 1 小时，仍在宽限期内
	data, err := license.SignFile(priv, claims)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "license.json")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	mgr := license.NewManager(priv.Public().(ed25519.PublicKey), path, nil)
	if err := mgr.Reload(); err != nil {
		t.Fatal(err)
	}
	if mgr.State() != license.StateGrace {
		t.Fatalf("预置授权状态 = %s, want grace", mgr.State())
	}

	pm, err := permissions.NewManager(handle)
	if err != nil {
		t.Fatal(err)
	}
	router, _ := newRouter(cfg, handle, mgr, pm)

	sa := seedUser(t, handle, "grace_sa", middleware.RoleSystemAdmin)
	token, csrf := makeSession(t, handle, cfg, sa)

	// 宽限态写操作放行：建类型成功（200）
	if rec := doReq(t, router, cfg, http.MethodPost, "/api/registry-types", token, csrf,
		`{"code":"grace_type","name":"宽限类型"}`); rec.Code != http.StatusOK {
		t.Errorf("宽限态建类型 = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	// 只读 403 的错误体不应出现
	if rec := doReq(t, router, cfg, http.MethodDelete, "/api/fields/999999", token, csrf, ""); rec.Code == http.StatusForbidden {
		t.Errorf("宽限态写操作不应被只读守卫拦截: %s", rec.Body.String())
	}
}
