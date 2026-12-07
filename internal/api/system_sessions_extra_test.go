package api

import (
	"database/sql"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/c1ngular/aiformly/internal/middleware"
)

// TestSystemSessionsQueryError 库连接不可用（连接已关闭）时会话列表诚实返回 500。
func TestSystemSessionsQueryError(t *testing.T) {
	handle := newSSystemDB(t)
	h := NewSystem(newSSystemCfg(t), handle)
	if err := handle.Close(); err != nil {
		t.Fatalf("关闭库: %v", err)
	}
	rec := httptest.NewRecorder()
	h.Sessions(rec, newSSystemReq(&middleware.User{ID: 1, Role: middleware.RoleSystemAdmin},
		http.MethodGet, "/api/sessions"))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("库不可用应 500, got %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "查询会话失败") {
		t.Errorf("错误文案 = %s", rec.Body.String())
	}
}

// TestSystemKillSessionQueryError 库连接不可用时强踢会话在「查询会话」一步
// 失败返回 500，不进入删除分支。
func TestSystemKillSessionQueryError(t *testing.T) {
	handle := newSSystemDB(t)
	h := NewSystem(newSSystemCfg(t), handle)
	if err := handle.Close(); err != nil {
		t.Fatalf("关闭库: %v", err)
	}
	req := newSSystemReq(&middleware.User{ID: 1, Role: middleware.RoleSystemAdmin},
		http.MethodDelete, "/api/sessions/sess-b")
	req.SetPathValue("id", "sess-b")
	rec := httptest.NewRecorder()
	h.KillSession(rec, req)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("库不可用应 500, got %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "查询会话失败") {
		t.Errorf("错误文案 = %s", rec.Body.String())
	}
}

// TestSystemKillSessionAnonymous 无登录态上下文（current=nil）且审计关闭时，
// 强踢他人会话仍成功——自踢保护按「同用户」判定，匿名请求不命中保护分支。
func TestSystemKillSessionAnonymous(t *testing.T) {
	handle := newSSystemDB(t)
	h := NewSystem(newSSystemCfg(t), handle) // 审计缺省关闭

	req := newSSystemReq(nil, http.MethodDelete, "/api/sessions/sess-b")
	req.SetPathValue("id", "sess-b")
	rec := httptest.NewRecorder()
	h.KillSession(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("匿名强踢他人会话应 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var n int
	if err := handle.QueryRow(`SELECT COUNT(*) FROM sessions WHERE id = 'sess-b'`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("sess-b 应已删除, count=%d err=%v", n, err)
	}
	if n := getSCount(t, handle, `SELECT COUNT(*) FROM audit_logs WHERE action = 'session:kill'`); n != 0 {
		t.Errorf("审计关闭不应写 session:kill, got %d 行", n)
	}
}

// getSCount SQL 计数辅助。
func getSCount(t *testing.T, handle *sql.DB, query string) int {
	t.Helper()
	var n int
	if err := handle.QueryRow(query).Scan(&n); err != nil {
		t.Fatalf("查计数: %v: %s", err, query)
	}
	return n
}
