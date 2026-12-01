package api

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/c1ngular/aiformly/internal/config"
	"github.com/c1ngular/aiformly/internal/db"
	"github.com/c1ngular/aiformly/migrations"

	_ "modernc.org/sqlite"
)

// newUAuditLogDB 建内存库并预置 5 条审计日志：
// 1 login(alice)、2 user:create(ops, user)、3 login_failed(a%b, NULL user)、
// 4 login(ops)、5 me:update(aXb, NULL user, user)。时间逐日递增便于区间筛选。
func newUAuditLogDB(t *testing.T) *sql.DB {
	t.Helper()
	handle, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("打开内存库: %v", err)
	}
	t.Cleanup(func() { handle.Close() })
	if err := db.Migrate(handle, migrations.FS); err != nil {
		t.Fatalf("全量迁移: %v", err)
	}
	// 审计行 user_id 外键引用 users，先预置被引用账号
	if _, err := handle.Exec(`
		INSERT INTO users (id, username, password_hash, display_name, role) VALUES
			(1, 'alice', 'x', '阿花', 'normal'),
			(2, 'ops', 'x', '运营管理员', 'admin')`); err != nil {
		t.Fatalf("预置用户: %v", err)
	}
	seed := `INSERT INTO audit_logs (user_id, username, action, object_type, object_id, detail, ip, user_agent, created_at) VALUES
		(1,    'alice', 'login',        '',     '',   '',            '1.1.1.1', 'ua', '2026-11-01 10:00:00'),
		(2,    'ops',   'user:create',  'user', '9',  'role=normal', '2.2.2.2', 'ua', '2026-11-02 11:00:00'),
		(NULL, 'a%b',   'login_failed', '',     '',   '',            '3.3.3.3', 'ua', '2026-11-03 12:00:00'),
		(2,    'ops',   'login',        '',     '',   '',            '2.2.2.2', 'ua', '2026-11-04 13:00:00'),
		(NULL, 'aXb',   'me:update',    'user', '3',  '',            '4.4.4.4', 'ua', '2026-11-05 14:00:00')`
	if _, err := handle.Exec(seed); err != nil {
		t.Fatalf("预置数据: %v", err)
	}
	return handle
}

// getUAuditLogs 调用审计日志 List 接口并解析响应（query 为 URL 查询串，可空）。
func getUAuditLogs(t *testing.T, h *AuditLogs, query string) getUAuditListResp {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/api/audit-logs?"+query, nil)
	rec := httptest.NewRecorder()
	h.List(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("List 应 200，得到 %d: %s", rec.Code, rec.Body.String())
	}
	var resp getUAuditListResp
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("解析响应: %v", err)
	}
	return resp
}

// getUAuditListResp 审计日志列表响应结构。
type getUAuditListResp struct {
	Total    int `json:"total"`
	Page     int `json:"page"`
	PageSize int `json:"page_size"`
	Items    []struct {
		ID         int64  `json:"id"`
		UserID     int64  `json:"user_id"`
		Username   string `json:"username"`
		Action     string `json:"action"`
		ObjectType string `json:"object_type"`
		ObjectID   string `json:"object_id"`
		Detail     string `json:"detail"`
		IP         string `json:"ip"`
		CreatedAt  string `json:"created_at"`
	} `json:"items"`
}

// TestUAuditLogsListAll 全量列表：按 id 倒序、NULL user_id 输出为 0、分页字段回显。
func TestUAuditLogsListAll(t *testing.T) {
	handle := newUAuditLogDB(t)
	h := NewAuditLogs(&config.Config{}, handle)

	resp := getUAuditLogs(t, h, "")
	if resp.Total != 5 || resp.Page != 1 || resp.PageSize != 20 {
		t.Fatalf("total/page/page_size = %d/%d/%d, want 5/1/20", resp.Total, resp.Page, resp.PageSize)
	}
	if len(resp.Items) != 5 {
		t.Fatalf("条数 = %d, want 5", len(resp.Items))
	}
	for i, want := range []int64{5, 4, 3, 2, 1} {
		if resp.Items[i].ID != want {
			t.Fatalf("顺序 = %v, want [5,4,3,2,1]（id 倒序）", resp.Items)
		}
	}
	// 第 3 条为匿名登录失败：user_id NULL → 0
	row := resp.Items[2]
	if row.UserID != 0 || row.Username != "a%b" || row.Action != "login_failed" {
		t.Errorf("匿名行 = %+v, want user_id=0/a%%b/login_failed", row)
	}
	// 第 4 条（id=2）为 user:create：含操作者、对象与明细
	row = resp.Items[3]
	if row.UserID != 2 || row.ObjectType != "user" || row.ObjectID != "9" || row.Detail != "role=normal" {
		t.Errorf("user:create 行 = %+v", row)
	}
}

// TestUAuditLogsFilterUsernameEscape username 模糊筛选：LIKE 通配符被转义为字面量。
func TestUAuditLogsFilterUsernameEscape(t *testing.T) {
	handle := newUAuditLogDB(t)
	h := NewAuditLogs(&config.Config{}, handle)

	// "a%b" 若 % 未转义会通配匹配 aXb；正确行为仅命中 1 条
	resp := getUAuditLogs(t, h, "username=a%25b")
	if resp.Total != 1 || len(resp.Items) != 1 || resp.Items[0].Username != "a%b" {
		t.Errorf("筛选 a%%b: total=%d items=%v, want 1 条 a%%b", resp.Total, resp.Items)
	}
	// "_" 同样按字面量匹配：库中无含下划线用户名 → 0 条
	resp = getUAuditLogs(t, h, "username=a_b")
	if resp.Total != 0 {
		t.Errorf("筛选 a_b: total=%d, want 0（_ 为字面量）", resp.Total)
	}
	// 普通模糊匹配
	resp = getUAuditLogs(t, h, "username=ops")
	if resp.Total != 2 {
		t.Errorf("筛选 ops: total=%d, want 2", resp.Total)
	}
}

// TestUAuditLogsFilterAction action 模糊筛选：login 前缀同时命中 login 与 login_failed。
func TestUAuditLogsFilterAction(t *testing.T) {
	handle := newUAuditLogDB(t)
	h := NewAuditLogs(&config.Config{}, handle)

	resp := getUAuditLogs(t, h, "action=login")
	if resp.Total != 3 {
		t.Errorf("筛选 login: total=%d, want 3（login×2 + login_failed×1）", resp.Total)
	}
	resp = getUAuditLogs(t, h, "action=user%3Acreate")
	if resp.Total != 1 || resp.Items[0].Action != "user:create" {
		t.Errorf("筛选 user:create: total=%d, want 1", resp.Total)
	}
}

// TestUAuditLogsFilterObjectType object_type 精确筛选。
func TestUAuditLogsFilterObjectType(t *testing.T) {
	handle := newUAuditLogDB(t)
	h := NewAuditLogs(&config.Config{}, handle)

	resp := getUAuditLogs(t, h, "object_type=user")
	if resp.Total != 2 {
		t.Errorf("筛选 object_type=user: total=%d, want 2", resp.Total)
	}
	for _, it := range resp.Items {
		if it.ObjectType != "user" {
			t.Errorf("混入非 user 行: %+v", it)
		}
	}
}

// TestUAuditLogsFilterTimeRange start/end 闭区间筛选。
func TestUAuditLogsFilterTimeRange(t *testing.T) {
	handle := newUAuditLogDB(t)
	h := NewAuditLogs(&config.Config{}, handle)

	resp := getUAuditLogs(t, h, "start=2026-11-02+11%3A00%3A00&end=2026-11-04+13%3A00%3A00")
	if resp.Total != 3 {
		t.Fatalf("区间筛选: total=%d, want 3（11-02/03/04 各一条）", resp.Total)
	}
	for _, it := range resp.Items {
		if it.ID != 2 && it.ID != 3 && it.ID != 4 {
			t.Errorf("区间外行混入: %+v", it)
		}
	}
	// 仅 start：闭区间包含边界行
	resp = getUAuditLogs(t, h, "start=2026-11-04+13%3A00%3A00")
	if resp.Total != 2 {
		t.Errorf("仅 start: total=%d, want 2", resp.Total)
	}
}

// TestUAuditLogsPagination 分页：第二页返回剩余条目、total 不变。
func TestUAuditLogsPagination(t *testing.T) {
	handle := newUAuditLogDB(t)
	h := NewAuditLogs(&config.Config{}, handle)

	resp := getUAuditLogs(t, h, "page=2&page_size=2")
	if resp.Total != 5 || resp.Page != 2 || resp.PageSize != 2 {
		t.Fatalf("分页字段 = %d/%d/%d, want 5/2/2", resp.Total, resp.Page, resp.PageSize)
	}
	if len(resp.Items) != 2 || resp.Items[0].ID != 3 || resp.Items[1].ID != 2 {
		t.Errorf("第二页 = %+v, want id [3,2]", resp.Items)
	}
}

// TestUAuditLogsInvalidParams 非法分页参数回退缺省：page<1→1、page_size 越界→20。
func TestUAuditLogsInvalidParams(t *testing.T) {
	handle := newUAuditLogDB(t)
	h := NewAuditLogs(&config.Config{}, handle)

	resp := getUAuditLogs(t, h, "page=-1&page_size=500")
	if resp.Page != 1 || resp.PageSize != 20 {
		t.Errorf("非法参数回退 = %d/%d, want 1/20", resp.Page, resp.PageSize)
	}
	resp = getUAuditLogs(t, h, "page=abc&page_size=xyz")
	if resp.Page != 1 || resp.PageSize != 20 {
		t.Errorf("非数字参数回退 = %d/%d, want 1/20", resp.Page, resp.PageSize)
	}
}
