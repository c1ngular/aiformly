package api

import (
	"net/http"
	"strings"
	"testing"
)

// TestRoRolesDeleteQueryError 库连接不可用时删除角色在「检查角色占用」一步
// 失败返回 500（fail-closed：不能在无法确认无占用时放行删除）。
func TestRoRolesDeleteQueryError(t *testing.T) {
	handle := newRoRolesDB(t)
	h := newRoRoles(t, handle)
	newRoMustCreate(t, h, newRoSys(), "reviewer", "审核员")
	if err := handle.Close(); err != nil {
		t.Fatalf("关闭库: %v", err)
	}

	w := getRoRolesCall(t, h, h.Delete, http.MethodDelete, "/api/roles/reviewer", "reviewer", newRoSys(), "")
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("库不可用应 500, got %d: %s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "检查角色占用失败") {
		t.Errorf("错误文案 = %s", w.Body.String())
	}
	if !h.pm.RoleExists("reviewer") {
		t.Error("失败路径角色不应被删除")
	}
}
