package api

import (
	"database/sql"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/c1ngular/aiformly/internal/db"
	"github.com/c1ngular/aiformly/internal/middleware"
	"github.com/c1ngular/aiformly/internal/permissions"
	"github.com/c1ngular/aiformly/migrations"

	_ "modernc.org/sqlite"
)

// TestStatsSingleConnectionSafety 用 :memory: 库 + SetMaxOpenConns(1) 直跑
// Recent/Distribution，守护「单连接安全」不变量：行集必须先迭代完（自动关闭
// 归还连接）才能发起下一查询。若未来改动引入「行集未关闭就嵌套查询」，
// modernc sqlite 下该测试会因等第二连接而挂死（5s 超时报错），而不是像
// 文件库那样静默走第二条连接侥幸通过。
func TestStatsSingleConnectionSafety(t *testing.T) {
	handle, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer handle.Close()
	// 单连接模拟 MaxOpenConns(1)：嵌套查询若真依赖第二连接会在此挂死/死锁
	handle.SetMaxOpenConns(1)
	if err := db.Migrate(handle, migrations.FS); err != nil {
		t.Fatal(err)
	}
	seed := []string{
		`INSERT INTO users (id, username, password_hash, display_name, role) VALUES (1,'u','x','甲','normal')`,
		`INSERT INTO registry_types (id, code, name, enabled) VALUES (1,'demo','示例',1)`,
		`INSERT INTO fields (id, registry_type_id, key, name, field_type, enabled, sort_order) VALUES
			(1,1,'name','姓名','text',1,0)`,
		`INSERT INTO option_sets (id, code, name, kind) VALUES (10,'os10','集合10','list')`,
		`INSERT INTO fields (id, registry_type_id, key, name, field_type, enabled, sort_order, option_set_id) VALUES
			(2,1,'opt','选项','select',1,1,10)`,
		`INSERT INTO options (id, option_set_id, label, value) VALUES (1,10,'甲','A'),(2,10,'乙','B')`,
		`INSERT INTO entries (id, registry_type_id, created_by, updated_by, created_at, updated_at) VALUES
			(1,1,1,1,'2026-11-25 10:00:00','2026-11-25 10:00:00'),
			(2,1,1,1,'2026-11-26 10:00:00','2026-11-26 10:00:00'),
			(3,1,1,1,'2026-11-27 10:00:00','2026-11-27 10:00:00')`,
		`INSERT INTO entry_values (entry_id, field_id, value) VALUES
			(1,1,'陈一'),(2,1,'李二'),(3,1,'张三'),(1,2,'A'),(2,2,'A,B'),(3,2,'B')`,
	}
	for _, s := range seed {
		if _, err := handle.Exec(s); err != nil {
			t.Fatalf("种子: %v: %s", err, s)
		}
	}
	pm, err := permissions.NewManager(handle)
	if err != nil {
		t.Fatal(err)
	}
	h := NewStats(handle, pm)
	u := &middleware.User{ID: 1, Username: "u", Role: middleware.RoleNormal}
	done := make(chan struct{})
	go func() {
		defer close(done)
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/api/stats/recent?limit=3", nil)
		req = req.WithContext(middleware.ContextWithUser(req.Context(), u))
		h.Recent(rec, req)
		if rec.Code != http.StatusOK {
			t.Errorf("Recent = %d: %s", rec.Code, rec.Body.String())
		}
		rec = httptest.NewRecorder()
		req = httptest.NewRequest(http.MethodGet, "/api/stats/distribution?field_id=2", nil)
		req = req.WithContext(middleware.ContextWithUser(req.Context(), u))
		h.Distribution(rec, req)
		if rec.Code != http.StatusOK {
			t.Errorf("Distribution = %d: %s", rec.Code, rec.Body.String())
		}
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("挂死：嵌套查询在 MaxOpenConns(1) 下等待第二连接")
	}
}
