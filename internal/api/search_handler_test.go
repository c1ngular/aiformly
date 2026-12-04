package api

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/c1ngular/aiformly/internal/db"
	"github.com/c1ngular/aiformly/internal/middleware"
	"github.com/c1ngular/aiformly/internal/permissions"
	"github.com/c1ngular/aiformly/internal/search"
	"github.com/c1ngular/aiformly/migrations"

	_ "modernc.org/sqlite"
)

// newSearchDB 建内存库并全量迁移，预置全局搜索场景：
// 类型 t1（启用）、t2（启用，normal view deny）、t3（停用）；t1 文本字段 f1；
// 记录 e1/e2（用户 1，t1，值含中文关键字）、e3（用户 2，t1）、e4（用户 1，t2）。
// 全部经 search.IndexEntry 建索引（与写入路径同序）。
func newSearchDB(t *testing.T) (*sql.DB, *permissions.Manager) {
	t.Helper()
	handle, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("打开内存库: %v", err)
	}
	t.Cleanup(func() { handle.Close() })
	handle.SetMaxOpenConns(1)
	if err := db.Migrate(handle, migrations.FS); err != nil {
		t.Fatalf("全量迁移: %v", err)
	}
	seed := []string{
		`INSERT INTO users (id, username, password_hash, display_name) VALUES
			(1, 'alice', 'x', '阿花'), (2, 'bob', 'x', '阿伟')`,
		`INSERT INTO registry_types (id, code, name, enabled, config) VALUES
			(1, 'demo', '示例类型', 1, ''),
			(2, 'secret', '受限类型', 1, '{"permissions":{"normal":{"view":"deny"}}}'),
			(3, 'off', '停用类型', 0, '')`,
		`INSERT INTO fields (id, registry_type_id, key, name, field_type) VALUES
			(1, 1, 'name', '姓名', 'text'),
			(2, 2, 'secret_name', '机密', 'text')`,
		`INSERT INTO entries (id, registry_type_id, created_by, updated_by) VALUES
			(1, 1, 1, 1), (2, 1, 1, 1), (3, 1, 2, 2), (4, 2, 1, 1)`,
		`INSERT INTO entry_values (entry_id, field_id, value) VALUES
			(1, 1, '舆情值班登记手册'), (2, 1, '李成蹊'), (3, 1, '值班周报'), (4, 2, '机密值班内容')`,
	}
	for _, s := range seed {
		if _, err := handle.Exec(s); err != nil {
			t.Fatalf("预置数据: %v: %s", err, s)
		}
	}
	for id := int64(1); id <= 4; id++ {
		tx, err := handle.Begin()
		if err != nil {
			t.Fatal(err)
		}
		if err := search.IndexEntry(tx, id); err != nil {
			tx.Rollback()
			t.Fatal(err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
	}
	pm, err := permissions.NewManager(handle)
	if err != nil {
		t.Fatalf("加载权限矩阵: %v", err)
	}
	return handle, pm
}

type searchResp struct {
	Total int `json:"total"`
	Items []struct {
		ID       int64  `json:"id"`
		TypeID   int64  `json:"type_id"`
		TypeName string `json:"type_name"`
		Title    string `json:"title"`
		Snippet  string `json:"snippet"`
	} `json:"items"`
}

func doSearch(t *testing.T, h *Search, u *middleware.User, rawQuery string) (int, searchResp) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/api/search"+rawQuery, nil)
	if u != nil {
		req = req.WithContext(middleware.ContextWithUser(req.Context(), u))
	}
	rec := httptest.NewRecorder()
	h.Search(rec, req)
	var resp searchResp
	if rec.Code == http.StatusOK {
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("解析响应: %v", err)
		}
	}
	return rec.Code, resp
}

func userOf(id int64, role string) *middleware.User {
	return &middleware.User{ID: id, Username: "u", Role: role}
}

// TestSearchNormalUserScoping 普通用户：命中可见类型（t1 all）；
// deny 类型（t2）与停用类型（t3）不泄漏；own 作用域类型限本人。
func TestSearchNormalUserScoping(t *testing.T) {
	handle, pm := newSearchDB(t)
	h := NewSearch(handle, pm)

	// 普通用户（t1 all）：两字短词 LIKE 兜底命中 2 条（e1/e3）
	code, resp := doSearch(t, h, userOf(3, "normal"), "?q=值班")
	if code != http.StatusOK {
		t.Fatalf("应 200，得到 %d", code)
	}
	if resp.Total != 2 {
		t.Fatalf("普通用户应命中 2 条（t2 机密内容不泄漏）: %d", resp.Total)
	}

	// systemadmin 对 t2 无类型级覆盖（deny 仅 normal）：矩阵地板全量 → 命中 e4
	code, resp = doSearch(t, h, userOf(1, "systemadmin"), "?q=机密")
	if code != http.StatusOK || resp.Total != 1 {
		t.Fatalf("systemadmin 应命中机密内容: code=%d total=%d", code, resp.Total)
	}

	// 普通用户搜机密内容：t2 deny → 零结果
	_, resp = doSearch(t, h, userOf(3, "normal"), "?q=机密")
	if resp.Total != 0 {
		t.Fatalf("deny 类型内容不应泄漏: %d", resp.Total)
	}
}

// TestSearchOwnScope 类型级 own 覆盖：仅本人创建的记录可命中。
func TestSearchOwnScope(t *testing.T) {
	handle, pm := newSearchDB(t)
	// t1 normal view=own
	if _, err := handle.Exec(
		`UPDATE registry_types SET config = '{"permissions":{"normal":{"view":"own"}}}' WHERE id = 1`); err != nil {
		t.Fatal(err)
	}
	h := NewSearch(handle, pm)

	code, resp := doSearch(t, h, userOf(1, "normal"), "?q=值班")
	if code != http.StatusOK {
		t.Fatalf("应 200，得到 %d", code)
	}
	if resp.Total != 1 {
		t.Fatalf("own 作用域应仅命中本人记录（e1；e3 为他人）: %d", resp.Total)
	}
	for _, it := range resp.Items {
		if it.ID == 3 {
			t.Fatalf("own 作用域命中他人记录: %+v", resp.Items)
		}
	}
	if len(resp.Items) != 1 || resp.Items[0].ID != 1 {
		t.Fatalf("own 命中记录不符: %+v", resp.Items)
	}
}

// TestSearchEmptyQuery 空白查询 400。
func TestSearchEmptyQuery(t *testing.T) {
	handle, pm := newSearchDB(t)
	h := NewSearch(handle, pm)
	if code, _ := doSearch(t, h, userOf(1, "normal"), "?q="); code != http.StatusBadRequest {
		t.Fatalf("空白查询应 400，得到 %d", code)
	}
}

// TestSearchTypeIDAndSnippet type_id 过滤 + 片段高亮标记 + 类型名标注。
func TestSearchTypeIDAndSnippet(t *testing.T) {
	handle, pm := newSearchDB(t)
	h := NewSearch(handle, pm)

	code, resp := doSearch(t, h, userOf(1, "normal"), "?q=舆情值班&type_id=1")
	if code != http.StatusOK || resp.Total != 1 {
		t.Fatalf("type_id 过滤不符: code=%d total=%d", code, resp.Total)
	}
	it := resp.Items[0]
	if it.ID != 1 || it.TypeID != 1 || it.TypeName != "示例类型" {
		t.Fatalf("结果元数据不符: %+v", it)
	}
	// snippet 已转义为 HTML：<mark> 包裹，无私有区标记
	if !strings.Contains(it.Snippet, "<mark>舆情值班") {
		t.Fatalf("snippet 缺少高亮标记: %q", it.Snippet)
	}
	if strings.ContainsRune(it.Snippet, '\uE000') {
		t.Fatalf("snippet 残留私有区标记: %q", it.Snippet)
	}
}

// TestSearchInvalidState type_id 启用工作流时非法状态 400；未启用时忽略。
func TestSearchInvalidState(t *testing.T) {
	handle, pm := newSearchDB(t)
	h := NewSearch(handle, pm)

	// t1 未启用工作流：state 参数忽略
	if code, _ := doSearch(t, h, userOf(1, "normal"), "?q=值班&type_id=1&state=xxx"); code != http.StatusOK {
		t.Fatalf("未启用工作流应忽略 state: %d", code)
	}
	// 启用工作流后非法值 400
	if _, err := handle.Exec(`UPDATE entries SET state = 'draft' WHERE id = 1`); err != nil {
		t.Fatal(err)
	}
	if _, err := handle.Exec(`INSERT INTO registry_types (id, code, name, enabled, config) VALUES
		(9, 'wf', '工作流类型', 1, '{"workflow":{"states":[{"key":"draft","label":"草稿","initial":true}]}}')`); err != nil {
		t.Fatal(err)
	}
	if code, _ := doSearch(t, h, userOf(1, "systemadmin"), "?q=值班&type_id=9&state=xxx"); code != http.StatusBadRequest {
		t.Fatalf("非法状态应 400，得到 %d", code)
	}
}
