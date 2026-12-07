package api

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/c1ngular/aiformly/internal/auth"
	"github.com/c1ngular/aiformly/internal/middleware"
)

// TestW2UsersListNoGrantableRoles 受限视角空集：调用者角色没有任何可授予角色时
// List 返回 200 空数组（普通用户不可授予任何角色，含同级 normal）。
func TestW2UsersListNoGrantableRoles(t *testing.T) {
	handle := newUUsersDB(t)
	h := newUUsers(t, handle)
	carol := &middleware.User{ID: 3, Username: "carol", Role: middleware.RoleNormal}

	rec := getUUsersCall(t, h, "list", "", carol, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("List 应 200，得到 %d: %s", rec.Code, rec.Body.String())
	}
	// 无可授予角色 → 直接返回空数组（非 {"items":…} 包装）
	if strings.TrimSpace(rec.Body.String()) != "[]" {
		t.Errorf("无可授予角色的调用者应得到空数组: %s", rec.Body.String())
	}
}

// TestW2UsersResetPasswordByAdmin 运营管理员重置普通用户密码（actorManagesTarget
// 放行分支）：层级校验通过、新密码可校验、失败计数/锁定清零、全部会话被踢出、
// 审计落库。
func TestW2UsersResetPasswordByAdmin(t *testing.T) {
	handle := newUUsersDB(t)
	h := newUUsers(t, handle)
	ops := &middleware.User{ID: 2, Username: "ops", Role: middleware.RoleAdmin}

	// carol（normal）预置：一个活跃会话 + 失败计数 3 + 锁定（fixture 内置）
	if _, err := auth.CreateSession(handle, 3, "127.0.0.1:1000", "ua", time.Hour, time.Hour); err != nil {
		t.Fatalf("创建会话: %v", err)
	}
	if n := getUCount(t, handle, `SELECT COUNT(*) FROM sessions WHERE user_id = 3`); n != 1 {
		t.Fatalf("前置：carol 应有 1 个会话, got %d", n)
	}

	rec := getUUsersCall(t, h, "reset", "3", ops, `{"new_password":"BrandNewPass123"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("运营管理员重置普通用户密码应 200，得到 %d: %s", rec.Code, rec.Body.String())
	}
	row := getUUsersRowOf(t, handle, 3)
	if ok, err := auth.VerifyPassword("BrandNewPass123", row.Hash); err != nil || !ok {
		t.Errorf("新密码应可校验: ok=%v err=%v", ok, err)
	}
	// fixture 里 carol 带 attempts=3 与 locked_until：重置后必须清零
	if row.Attempts != 0 || row.Locked.String != "" {
		t.Errorf("失败计数/锁定 = %d/%q, want 0/空", row.Attempts, row.Locked.String)
	}
	if n := getUCount(t, handle, `SELECT COUNT(*) FROM sessions WHERE user_id = 3`); n != 0 {
		t.Errorf("重置密码后应踢出目标全部会话, got %d", n)
	}
	if n := getUCount(t, handle,
		`SELECT COUNT(*) FROM audit_logs WHERE action = 'user:reset_password' AND object_id = '3'`); n != 1 {
		t.Errorf("user:reset_password 审计条数 = %d, want 1", n)
	}
}

// TestW2UsersResetPasswordGuards 层级校验入口分支：非系统管理员对不存在的目标
// 404（actorManagesTarget 查询分支）、非法路径 ID 400、请求体解析失败 400。
func TestW2UsersResetPasswordGuards(t *testing.T) {
	handle := newUUsersDB(t)
	h := newUUsers(t, handle)
	ops := &middleware.User{ID: 2, Username: "ops", Role: middleware.RoleAdmin}

	// 目标不存在：非系统管理员会先经 actorManagesTarget 查库 → 404
	rec := getUUsersCall(t, h, "reset", "999", ops, `{"new_password":"BrandNewPass123"}`)
	if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), "用户不存在") {
		t.Errorf("目标不存在: code=%d body=%s, want 404 用户不存在", rec.Code, rec.Body.String())
	}
	// 非法路径 ID
	rec = getUUsersCall(t, h, "reset", "abc", ops, `{"new_password":"BrandNewPass123"}`)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "无效的用户 ID") {
		t.Errorf("非法 ID: code=%d body=%s, want 400", rec.Code, rec.Body.String())
	}
	// 请求体不是合法 JSON
	rec = getUUsersCall(t, h, "reset", "3", ops, `{not-json`)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "请求体格式错误") {
		t.Errorf("坏 JSON: code=%d body=%s, want 400", rec.Code, rec.Body.String())
	}
}
