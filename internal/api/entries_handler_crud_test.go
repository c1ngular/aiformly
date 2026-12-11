package api

import (
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/c1ngular/aiformly/internal/config"
	"github.com/c1ngular/aiformly/internal/db"
	"github.com/c1ngular/aiformly/internal/middleware"
	"github.com/c1ngular/aiformly/migrations"

	_ "modernc.org/sqlite"
)

// newEEntriesDB 建内存库并全量迁移，预置信息记录 CRUD/作用域场景：
//   - 用户：1 阿花(normal)、2 阿伟(normal)、3 小张(disabled)；
//   - 类型：1 示例类型（无覆盖）、2 受限类型（normal view=deny）、
//     3 仅本人类型（normal view/update/delete=own）、4 禁填报类型（normal create=deny）、
//     5 禁删类型（normal delete=deny）、6 不可打印类型（唯一字段 print_visible=0）；
//   - 类型 1 字段：f1 姓名(text) f2 评分(number) f3 部门(select 集合1)
//     f4 附件(document) f5 备注(text 必填) f6 简介(richtext) f7 标签(multiselect 集合1)
//     f8 大区(select 树形集合2) f9 隐藏字段(text print_visible=0) f10 停用字段(text enabled=0)；
//     类型 3 字段：f12 标题(text)；类型 6 字段：f11 不可见字段(text print_visible=0)；
//   - 选项集合1（平铺）：rd/pd/ds 启用，ds2/ds3 停用（供祖传值用例）；
//     集合2（树形）：华东(hd) → 上海(sh)；
//   - 记录：e1(用户1,t1) e2/e3(用户2,t1) e4(用户1,t2) e5(用户1,t3) e6(用户2,t3)
//     e7(用户1,t5) e8(用户1,t6)。
func newEEntriesDB(t *testing.T) *sql.DB {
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
		`INSERT INTO users (id, username, password_hash, display_name, status) VALUES
			(1, 'alice', 'x', '阿花', 'active'),
			(2, 'bob', 'x', '阿伟', 'active'),
			(3, 'carol', 'x', '小张', 'disabled')`,
		`INSERT INTO registry_types (id, code, name, enabled, config) VALUES
			(1, 'demo', '示例类型', 1, ''),
			(2, 'locked', '受限类型', 1, '{"permissions":{"normal":{"view":"deny"}}}'),
			(3, 'ownly', '仅本人类型', 1, '{"permissions":{"normal":{"view":"own","update":"own","delete":"own"}}}'),
			(4, 'nocreate', '禁填报类型', 1, '{"permissions":{"normal":{"create":"deny"}}}'),
			(5, 'nodel', '禁删类型', 1, '{"permissions":{"normal":{"delete":"deny"}}}'),
			(6, 'noprint', '不可打印类型', 1, '')`,
		`INSERT INTO option_sets (id, code, name, kind) VALUES
			(1, 'dept', '部门', 'list'), (2, 'region', '大区', 'tree')`,
		`INSERT INTO options (id, option_set_id, parent_id, label, value, sort_order, enabled) VALUES
			(1, 1, NULL, '研发部', 'rd', 0, 1),
			(2, 1, NULL, '产品部', 'pd', 1, 1),
			(3, 1, NULL, '设计部', 'ds', 2, 1),
			(4, 1, NULL, '废弃部A', 'ds2', 3, 0),
			(5, 1, NULL, '废弃部B', 'ds3', 4, 0),
			(6, 2, NULL, '华东', 'hd', 0, 1),
			(7, 2, 6, '上海', 'sh', 1, 1)`,
		`INSERT INTO fields (id, registry_type_id, key, name, field_type, required, unique_flag, option_set_id, config, sort_order, enabled) VALUES
			(1, 1, 'name', '姓名', 'text', 0, 0, NULL, '{}', 0, 1),
			(2, 1, 'score', '评分', 'number', 0, 0, NULL, '{}', 1, 1),
			(3, 1, 'dept', '部门', 'select', 0, 0, 1, '{}', 2, 1),
			(4, 1, 'doc', '附件', 'document', 0, 0, NULL, '{}', 3, 1),
			(5, 1, 'req', '备注', 'text', 1, 0, NULL, '{}', 4, 1),
			(6, 1, 'bio', '简介', 'richtext', 0, 0, NULL, '{}', 5, 1),
			(7, 1, 'tags', '标签', 'multiselect', 0, 0, 1, '{}', 6, 1),
			(8, 1, 'region', '大区', 'select', 0, 0, 2, '{}', 7, 1),
			(9, 1, 'hidden', '隐藏字段', 'text', 0, 0, NULL, '{"print_visible":0}', 8, 1),
			(10, 1, 'gone', '停用字段', 'text', 0, 0, NULL, '{}', 9, 0),
			(11, 6, 'nofield', '不可见字段', 'text', 0, 0, NULL, '{"print_visible":0}', 0, 1),
			(12, 3, 'title', '标题', 'text', 0, 0, NULL, '{}', 0, 1),
			(13, 2, 'note', '内容', 'text', 0, 0, NULL, '{}', 0, 1)`,
		`INSERT INTO uploads (id, stored_name, original_name, mime, size, kind, uploaded_by) VALUES
			(1, 'a1.pdf', '合同.pdf', 'application/pdf', 100, 'document', 1),
			(2, 'b2.png', '截图.png', 'image/png', 50, 'image', 1),
			(3, '../evil.png', '坏文件.png', 'image/png', 10, 'image', 1)`,
		`INSERT INTO entries (id, registry_type_id, created_by, updated_by, created_at, updated_at) VALUES
			(1, 1, 1, 1, '2026-11-25 10:00:00', '2026-11-25 10:00:00'),
			(2, 1, 2, 2, '2026-11-26 10:00:00', '2026-11-26 10:00:00'),
			(3, 1, 2, 2, '2026-11-27 10:00:00', '2026-11-27 10:00:00'),
			(4, 2, 1, 1, '2026-11-28 10:00:00', '2026-11-28 10:00:00'),
			(5, 3, 1, 1, '2026-11-29 10:00:00', '2026-11-29 10:00:00'),
			(6, 3, 2, 2, '2026-11-30 10:00:00', '2026-11-30 10:00:00'),
			(7, 5, 1, 1, '2026-11-20 10:00:00', '2026-11-20 10:00:00'),
			(8, 6, 1, 1, '2026-11-21 10:00:00', '2026-11-21 10:00:00')`,
		`INSERT INTO entry_values (entry_id, field_id, value) VALUES
			(1, 1, '陈晓'), (1, 2, '88.5'), (1, 3, 'rd'), (1, 8, 'sh'), (1, 10, '历史停用字段值'),
			(2, 1, '李成蹊'), (2, 2, '90'), (2, 3, 'pd'),
			(3, 1, '赵牧'), (3, 3, 'ds2'),
			(5, 12, '本人记录'),
			(6, 12, '他人记录')`,
	}
	for _, s := range seed {
		if _, err := handle.Exec(s); err != nil {
			t.Fatalf("预置数据: %v: %s", err, s)
		}
	}
	return handle
}

// newEEntries 构造 Entries handler（配置零值：审计关闭、上传目录空 →
// 审计写入与孤儿上传清理均为 no-op）。
func newEEntries(t *testing.T, handle *sql.DB) *Entries {
	t.Helper()
	return NewEntries(&config.Config{}, handle, newMeManager(t, handle))
}

// newEExport 构造导出 handler（复用 Entries fixture）。
func newEExport(t *testing.T, handle *sql.DB) *Export {
	t.Helper()
	return NewExport(newEEntries(t, handle))
}

// newEReq 构造带登录态的测试请求（u 为 nil 时匿名）。
func newEReq(u *middleware.User, method, target, body string) *http.Request {
	var rd io.Reader
	if body != "" {
		rd = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, target, rd)
	if u != nil {
		req = req.WithContext(middleware.ContextWithUser(req.Context(), u))
	}
	return req
}

// getECheck 断言响应状态码，不符时输出响应体辅助定位。
func getECheck(t *testing.T, rec *httptest.ResponseRecorder, want int, ctx string) {
	t.Helper()
	if rec.Code != want {
		t.Fatalf("%s: 应 %d，得到 %d: %s", ctx, want, rec.Code, rec.Body.String())
	}
}

// newEListResp List 响应结构。
type newEListResp struct {
	Total    int `json:"total"`
	Page     int `json:"page"`
	PageSize int `json:"page_size"`
	Items    []struct {
		ID             int64             `json:"id"`
		RegistryTypeID int64             `json:"registry_type_id"`
		CreatedBy      int64             `json:"created_by"`
		CreatedByName  string            `json:"created_by_name"`
		Values         map[string]string `json:"values"`
		CreatedAt      string            `json:"created_at"`
	} `json:"items"`
}

// newEEntryResp Get 响应结构。
type newEEntryResp struct {
	ID             int64             `json:"id"`
	RegistryTypeID int64             `json:"registry_type_id"`
	CreatedBy      int64             `json:"created_by"`
	CreatedByName  string            `json:"created_by_name"`
	UpdatedByName  string            `json:"updated_by_name"`
	Values         map[string]string `json:"values"`
	CreatedAt      string            `json:"created_at"`
	UpdatedAt      string            `json:"updated_at"`
}

// newECreateResp Create/批量删除响应结构。
type newECreateResp struct {
	ID      int64  `json:"id"`
	Status  string `json:"status"`
	Deleted int64  `json:"deleted"` // 批量删除实际删除数（重复 id 去重后计数）
}

// newEUserOption UserOptions 响应元素。
type newEUserOption struct {
	ID          int64  `json:"id"`
	Username    string `json:"username"`
	DisplayName string `json:"display_name"`
}

// getEList 调用 List 并断言 200，返回解析后的列表响应。
func getEList(t *testing.T, h *Entries, u *middleware.User, typeID, rawQuery string) newEListResp {
	t.Helper()
	req := newEReq(u, http.MethodGet, "/api/registry-types/"+typeID+"/entries"+rawQuery, "")
	req.SetPathValue("id", typeID)
	rec := httptest.NewRecorder()
	h.List(rec, req)
	getECheck(t, rec, http.StatusOK, "GET entries"+rawQuery)
	var resp newEListResp
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("解析 List 响应: %v", err)
	}
	return resp
}

// getEListIDs 提取列表响应的记录 ID 序列。
func getEListIDs(resp newEListResp) []int64 {
	ids := make([]int64, 0, len(resp.Items))
	for _, it := range resp.Items {
		ids = append(ids, it.ID)
	}
	return ids
}

// getECreate 调用 Entries.Create 并返回响应 recorder。
func getECreate(t *testing.T, h *Entries, u *middleware.User, typeID, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := newEReq(u, http.MethodPost, "/api/registry-types/"+typeID+"/entries", body)
	req.SetPathValue("id", typeID)
	rec := httptest.NewRecorder()
	h.Create(rec, req)
	return rec
}

// getEUpdate 调用 Entries.Update 并返回响应 recorder。
func getEUpdate(t *testing.T, h *Entries, u *middleware.User, entryID, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := newEReq(u, http.MethodPut, "/api/entries/"+entryID, body)
	req.SetPathValue("id", entryID)
	rec := httptest.NewRecorder()
	h.Update(rec, req)
	return rec
}

// getEDelete 调用 Entries.Delete 并返回响应 recorder。
func getEDelete(t *testing.T, h *Entries, u *middleware.User, entryID string) *httptest.ResponseRecorder {
	t.Helper()
	req := newEReq(u, http.MethodDelete, "/api/entries/"+entryID, "")
	req.SetPathValue("id", entryID)
	rec := httptest.NewRecorder()
	h.Delete(rec, req)
	return rec
}

// getEEntryValues 读单条记录的字段值映射（field_id → value）。
func getEEntryValues(t *testing.T, handle *sql.DB, entryID int64) map[string]string {
	t.Helper()
	rows, err := handle.Query(`SELECT field_id, value FROM entry_values WHERE entry_id = ?`, entryID)
	if err != nil {
		t.Fatalf("读取字段值: %v", err)
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var fid int64
		var v string
		if err := rows.Scan(&fid, &v); err != nil {
			t.Fatal(err)
		}
		out[strconvFormatInt(fid)] = v
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// TestNewEEntriesListPagination 分页参数解析：默认排序倒序、分页切片、
// 非法 page/page_size 回退缺省。
func TestNewEEntriesListPagination(t *testing.T) {
	handle := newEEntriesDB(t)
	h := newEEntries(t, handle)
	admin := &middleware.User{ID: 1, Role: middleware.RoleSystemAdmin}

	// 缺省：默认排序（创建时间倒序），page_size 回退 20
	resp := getEList(t, h, admin, "1", "")
	if resp.Total != 3 || resp.Page != 1 || resp.PageSize != 20 {
		t.Fatalf("缺省分页 = %d/%d/%d, want 3/1/20", resp.Total, resp.Page, resp.PageSize)
	}
	if got := getEListIDs(resp); !slices.Equal(got, []int64{3, 2, 1}) {
		t.Errorf("缺省顺序 = %v, want [3 2 1]", got)
	}
	it := resp.Items[0]
	if it.Values["1"] != "赵牧" || it.CreatedByName != "阿伟" || it.RegistryTypeID != 1 || it.CreatedBy != 2 {
		t.Errorf("首条记录 = %+v", it)
	}

	// 第 2 页切片
	resp = getEList(t, h, admin, "1", "?page=2&page_size=2")
	if resp.Total != 3 || resp.Page != 2 || resp.PageSize != 2 || len(resp.Items) != 1 {
		t.Fatalf("第 2 页 = total %d page %d size %d 条数 %d", resp.Total, resp.Page, resp.PageSize, len(resp.Items))
	}
	if got := getEListIDs(resp); !slices.Equal(got, []int64{1}) {
		t.Errorf("第 2 页记录 = %v, want [1]", got)
	}

	// 非法参数回退：page<1 归 1；page_size 越界/非数字归 20
	resp = getEList(t, h, admin, "1", "?page=0&page_size=500")
	if resp.Page != 1 || resp.PageSize != 20 {
		t.Errorf("page=0/page_size=500 应回退 1/20, got %d/%d", resp.Page, resp.PageSize)
	}
	resp = getEList(t, h, admin, "1", "?page=-3&page_size=abc")
	if resp.Page != 1 || resp.PageSize != 20 {
		t.Errorf("page=-3/page_size=abc 应回退 1/20, got %d/%d", resp.Page, resp.PageSize)
	}
}

// TestNewEEntriesListFilters 时间区间、创建者筛选、关键字搜索（含 LIKE
// 通配符转义）与字段筛选（含非法筛选字段拒绝）。
func TestNewEEntriesListFilters(t *testing.T) {
	handle := newEEntriesDB(t)
	h := newEEntries(t, handle)
	admin := &middleware.User{ID: 1, Role: middleware.RoleSystemAdmin}

	// 时间区间：from/to 含当天（to 补 23:59:59）
	got := getEListIDs(getEList(t, h, admin, "1", "?from=2026-11-26"))
	if !slices.Equal(got, []int64{3, 2}) {
		t.Errorf("from=2026-11-26 = %v, want [3 2]", got)
	}
	got = getEListIDs(getEList(t, h, admin, "1", "?to=2026-11-26"))
	if !slices.Equal(got, []int64{2, 1}) {
		t.Errorf("to=2026-11-26 = %v, want [2 1]（边界日含当天）", got)
	}

	// 创建者筛选（all 作用域可按任意创建者过滤）
	got = getEListIDs(getEList(t, h, admin, "1", "?created_by=2"))
	if !slices.Equal(got, []int64{3, 2}) {
		t.Errorf("created_by=2 = %v, want [3 2]", got)
	}

	// 关键字命中文本字段
	got = getEListIDs(getEList(t, h, admin, "1", "?q=陈晓"))
	if !slices.Equal(got, []int64{1}) {
		t.Errorf("q=陈晓 = %v, want [1]", got)
	}
	// LIKE 通配符被转义：'%' 不应全量命中
	got = getEListIDs(getEList(t, h, admin, "1", "?q=%25"))
	if len(got) != 0 {
		t.Errorf("q=%% 应转义为字面量（零命中）, got %v", got)
	}

	// 字段筛选：单选值
	got = getEListIDs(getEList(t, h, admin, "1", "?f_3=pd"))
	if !slices.Equal(got, []int64{2}) {
		t.Errorf("f_3=pd = %v, want [2]", got)
	}

	// 非法筛选字段 400
	req := newEReq(admin, http.MethodGet, "/api/registry-types/1/entries?f_99=x", "")
	req.SetPathValue("id", "1")
	rec := httptest.NewRecorder()
	h.List(rec, req)
	getECheck(t, rec, http.StatusBadRequest, "非法筛选字段")
	if !strings.Contains(rec.Body.String(), "无效的筛选字段: f_99") {
		t.Errorf("错误文案 = %s", rec.Body.String())
	}

	// 非法 created_by 400
	req = newEReq(admin, http.MethodGet, "/api/registry-types/1/entries?created_by=xx", "")
	req.SetPathValue("id", "1")
	rec = httptest.NewRecorder()
	h.List(rec, req)
	getECheck(t, rec, http.StatusBadRequest, "非法 created_by")
	if !strings.Contains(rec.Body.String(), "无效的创建者筛选") {
		t.Errorf("错误文案 = %s", rec.Body.String())
	}
}

// TestEEntriesListFieldFilterableSwitch 列表筛选开关：select/multiselect 默认
// 可筛选（config {} 经 ParseConfig 兜底 filterable=1）；显式 filterable=0 的
// 单选字段与未注册该配置的文本字段一律 400 拒绝（与前端筛选栏渲染同口径，
// 拒绝而非忽略，防止失效深链静默扩大结果集）。
func TestEEntriesListFieldFilterableSwitch(t *testing.T) {
	handle := newEEntriesDB(t)
	h := newEEntries(t, handle)
	admin := &middleware.User{ID: 1, Role: middleware.RoleSystemAdmin}

	// 默认 config（{}）的单选字段 f3：ParseConfig 兜底 filterable=1，筛选放行
	if got := getEListIDs(getEList(t, h, admin, "1", "?f_3=pd")); !slices.Equal(got, []int64{2}) {
		t.Errorf("默认 config 单选筛选 = %v, want [2]", got)
	}

	// f3 显式关闭 filterable：400 拒绝
	if _, err := handle.Exec(`UPDATE fields SET config = '{"filterable":0}' WHERE id = 3`); err != nil {
		t.Fatal(err)
	}
	req := newEReq(admin, http.MethodGet, "/api/registry-types/1/entries?f_3=pd", "")
	req.SetPathValue("id", "1")
	rec := httptest.NewRecorder()
	h.List(rec, req)
	getECheck(t, rec, http.StatusBadRequest, "关闭筛选字段")
	if !strings.Contains(rec.Body.String(), "未开放列表筛选") {
		t.Errorf("错误文案 = %s", rec.Body.String())
	}

	// 文本字段（schema 未注册 filterable，缺键按关闭处理）：同样 400
	req = newEReq(admin, http.MethodGet, "/api/registry-types/1/entries?f_1=x", "")
	req.SetPathValue("id", "1")
	rec = httptest.NewRecorder()
	h.List(rec, req)
	getECheck(t, rec, http.StatusBadRequest, "文本字段筛选拒绝")
	if !strings.Contains(rec.Body.String(), "未开放列表筛选") {
		t.Errorf("错误文案 = %s", rec.Body.String())
	}
}

// TestNewEEntriesListScope 查看作用域：deny 403、own 强制本人过滤
// （忽略 created_by 参数）、all/systemadmin 放行。
func TestNewEEntriesListScope(t *testing.T) {
	handle := newEEntriesDB(t)
	h := newEEntries(t, handle)
	normal1 := &middleware.User{ID: 1, Role: middleware.RoleNormal}
	normal2 := &middleware.User{ID: 2, Role: middleware.RoleNormal}
	admin := &middleware.User{ID: 1, Role: middleware.RoleSystemAdmin}

	// 类型级 view=deny：normal 403，systemadmin 地板放行
	req := newEReq(normal1, http.MethodGet, "/api/registry-types/2/entries", "")
	req.SetPathValue("id", "2")
	rec := httptest.NewRecorder()
	h.List(rec, req)
	getECheck(t, rec, http.StatusForbidden, "受限类型 normal")
	if !strings.Contains(rec.Body.String(), "没有查看该类型信息数据的权限") {
		t.Errorf("403 文案 = %s", rec.Body.String())
	}
	resp := getEList(t, h, admin, "2", "")
	if got := getEListIDs(resp); !slices.Equal(got, []int64{4}) {
		t.Errorf("受限类型 admin 可见 = %v, want [4]", got)
	}

	// 类型级 view=own：normal 只看本人记录，created_by 参数被忽略
	resp = getEList(t, h, normal1, "3", "?created_by=2")
	if got := getEListIDs(resp); !slices.Equal(got, []int64{5}) {
		t.Errorf("own 作用域用户1 = %v, want [5]（created_by 参数应被忽略）", got)
	}
	if got := getEListIDs(getEList(t, h, normal2, "3", "")); !slices.Equal(got, []int64{6}) {
		t.Errorf("own 作用域用户2 = %v, want [6]", got)
	}

	// systemadmin 地板 all：不受 own 覆盖限制，可按创建者筛选
	resp = getEList(t, h, admin, "3", "?created_by=1")
	if got := getEListIDs(resp); !slices.Equal(got, []int64{5}) {
		t.Errorf("admin created_by=1 = %v, want [5]", got)
	}
}

// TestNewEEntriesListSort 排序参数经 List 全链路生效：字段数值序
// （缺失值恒末位）与非白名单键回退默认排序。
func TestNewEEntriesListSort(t *testing.T) {
	handle := newEEntriesDB(t)
	h := newEEntries(t, handle)
	admin := &middleware.User{ID: 1, Role: middleware.RoleSystemAdmin}

	// 评分数值序：88.5 < 90，缺失值（e3）恒末位
	got := getEListIDs(getEList(t, h, admin, "1", "?sort=f_2"))
	if !slices.Equal(got, []int64{1, 2, 3}) {
		t.Errorf("sort=f_2 = %v, want [1 2 3]", got)
	}
	got = getEListIDs(getEList(t, h, admin, "1", "?sort=f_2&order=desc"))
	if !slices.Equal(got, []int64{2, 1, 3}) {
		t.Errorf("sort=f_2&order=desc = %v, want [2 1 3]", got)
	}
	// 非白名单键回退默认（创建时间倒序）
	got = getEListIDs(getEList(t, h, admin, "1", "?sort=bogus;DROP"))
	if !slices.Equal(got, []int64{3, 2, 1}) {
		t.Errorf("非法 sort 回退 = %v, want [3 2 1]", got)
	}
}

// TestNewEEntriesGetScope 详情查看作用域与错误分支。
func TestNewEEntriesGetScope(t *testing.T) {
	handle := newEEntriesDB(t)
	h := newEEntries(t, handle)
	normal1 := &middleware.User{ID: 1, Role: middleware.RoleNormal}
	normal2 := &middleware.User{ID: 2, Role: middleware.RoleNormal}

	get := func(u *middleware.User, id string) *httptest.ResponseRecorder {
		req := newEReq(u, http.MethodGet, "/api/entries/"+id, "")
		req.SetPathValue("id", id)
		rec := httptest.NewRecorder()
		h.Get(rec, req)
		return rec
	}

	// all 作用域：可见他人记录与字段值
	rec := get(normal2, "1")
	getECheck(t, rec, http.StatusOK, "查看他人记录")
	var e newEEntryResp
	if err := json.Unmarshal(rec.Body.Bytes(), &e); err != nil {
		t.Fatalf("解析 Get 响应: %v", err)
	}
	if e.ID != 1 || e.CreatedByName != "阿花" || e.Values["1"] != "陈晓" {
		t.Errorf("详情 = %+v", e)
	}

	// own 作用域：他人记录 403，本人记录 200
	rec = get(normal2, "5")
	getECheck(t, rec, http.StatusForbidden, "own 他人记录")
	if !strings.Contains(rec.Body.String(), "只能查看本人创建的信息记录") {
		t.Errorf("403 文案 = %s", rec.Body.String())
	}
	getECheck(t, get(normal1, "5"), http.StatusOK, "own 本人记录")

	// deny 作用域 403
	getECheck(t, get(normal1, "4"), http.StatusForbidden, "deny 类型")

	// 不存在 404 / 非法 ID 400
	getECheck(t, get(normal1, "999"), http.StatusNotFound, "不存在记录")
	getECheck(t, get(normal1, "abc"), http.StatusBadRequest, "非法 ID")
}

// TestNewEEntriesCreate 创建记录：成功落库、必填/字段 ID/类型/选项/上传
// 引用校验与 create deny 覆盖。
func TestNewEEntriesCreate(t *testing.T) {
	handle := newEEntriesDB(t)
	h := newEEntries(t, handle)
	u1 := &middleware.User{ID: 1, Role: middleware.RoleNormal}

	// 成功创建：返回自增 ID 并按字段 ID 落库
	rec := getECreate(t, h, u1, "1", `{"values":{"1":"王五","2":"77","5":"备注"}}`)
	getECheck(t, rec, http.StatusOK, "创建成功")
	var resp newECreateResp
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("解析 Create 响应: %v", err)
	}
	if resp.ID != 9 || resp.Status != "ok" {
		t.Fatalf("Create 响应 = %+v, want id 9/status ok", resp)
	}
	vals := getEEntryValues(t, handle, resp.ID)
	if vals["1"] != "王五" || vals["2"] != "77" || vals["5"] != "备注" {
		t.Errorf("落库值 = %v", vals)
	}

	// 校验失败矩阵
	fails := []struct{ name, body, want string }{
		{"缺必填", `{"values":{"1":"x"}}`, "备注 为必填项"},
		{"必填为空白", `{"values":{"5":"  "}}`, "备注 为必填项"},
		{"未知字段", `{"values":{"5":"x","999":"y"}}`, "字段 999 不存在或未启用"},
		{"非数字字段键", `{"values":{"5":"x","abc":"y"}}`, "无效的字段 ID: abc"},
		{"数字类型非法", `{"values":{"5":"x","2":"abc"}}`, "不是合法的数字"},
		{"选项值停用", `{"values":{"5":"x","3":"ds2"}}`, "不在选项集中"},
		{"上传引用不存在", `{"values":{"5":"x","4":"999"}}`, "上传文件"},
		{"上传类别不符", `{"values":{"5":"x","4":"2"}}`, "类型与字段不符"},
	}
	for _, c := range fails {
		rec := getECreate(t, h, u1, "1", c.body)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s: 应 400, 得到 %d: %s", c.name, rec.Code, rec.Body.String())
			continue
		}
		if !strings.Contains(rec.Body.String(), c.want) {
			t.Errorf("%s: 文案 %q 应含 %q", c.name, rec.Body.String(), c.want)
		}
	}

	// 类型级 create deny 403
	rec = getECreate(t, h, u1, "4", `{"values":{}}`)
	getECheck(t, rec, http.StatusForbidden, "create deny")
	if !strings.Contains(rec.Body.String(), "没有填报该类型信息数据的权限") {
		t.Errorf("403 文案 = %s", rec.Body.String())
	}
}

// TestNewEEntriesCreateSanitizeRichText 富文本入库净化：script 与
// javascript: 链接被剥离，结构性标签保留。
func TestNewEEntriesCreateSanitizeRichText(t *testing.T) {
	handle := newEEntriesDB(t)
	h := newEEntries(t, handle)
	u1 := &middleware.User{ID: 1, Role: middleware.RoleNormal}

	rec := getECreate(t, h, u1, "1",
		`{"values":{"5":"x","6":"<p>你好<script>alert(1)</script><a href=\"javascript:evil()\">链接</a></p>"}}`)
	getECheck(t, rec, http.StatusOK, "富文本创建")
	var resp newECreateResp
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	val := getEEntryValues(t, handle, resp.ID)["6"]
	if !strings.Contains(val, "<p>你好") {
		t.Errorf("净化后应保留结构性标签: %q", val)
	}
	if strings.Contains(val, "<script>") || strings.Contains(val, "javascript:") {
		t.Errorf("script/javascript: 应被剥离: %q", val)
	}
}

// TestNewEEntriesUpdate 编辑：own 作用域他人 403、全量替换语义、
// 停用字段值保留、祖传值放行、变更值仍受当前 schema 约束。
func TestNewEEntriesUpdate(t *testing.T) {
	handle := newEEntriesDB(t)
	h := newEEntries(t, handle)
	u1 := &middleware.User{ID: 1, Role: middleware.RoleNormal}
	u2 := &middleware.User{ID: 2, Role: middleware.RoleNormal}
	admin := &middleware.User{ID: 1, Role: middleware.RoleSystemAdmin}

	// own 作用域：他人记录 403
	rec := getEUpdate(t, h, u2, "1", `{"values":{"1":"x","5":"x"}}`)
	getECheck(t, rec, http.StatusForbidden, "own 他人记录")
	if !strings.Contains(rec.Body.String(), "只能操作本人创建的信息记录") {
		t.Errorf("403 文案 = %s", rec.Body.String())
	}

	// 本人记录全量替换：未提交的启用字段值被清除，停用字段值保留
	rec = getEUpdate(t, h, u1, "1", `{"values":{"1":"新名","3":"rd","5":"备注"}}`)
	getECheck(t, rec, http.StatusOK, "本人更新")
	vals := getEEntryValues(t, handle, 1)
	if vals["1"] != "新名" || vals["3"] != "rd" || vals["5"] != "备注" {
		t.Errorf("更新后值 = %v", vals)
	}
	if _, ok := vals["2"]; ok {
		t.Errorf("未提交的评分(88.5)应被清除, got %v", vals)
	}
	if vals["10"] != "历史停用字段值" {
		t.Errorf("停用字段值应保留, got %v", vals)
	}
	var updatedBy int64
	if err := handle.QueryRow(`SELECT updated_by FROM entries WHERE id = 1`).Scan(&updatedBy); err != nil || updatedBy != 1 {
		t.Errorf("updated_by = %d/%v, want 1", updatedBy, err)
	}

	// 变更值非法：数字类型校验
	rec = getEUpdate(t, h, u1, "1", `{"values":{"1":"新名","2":"abc","5":"备注"}}`)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "不是合法的数字") {
		t.Errorf("变更值非法应 400: %d %s", rec.Code, rec.Body.String())
	}

	// 管理员可改他人记录（updated_by 落为操作人）
	rec = getEUpdate(t, h, admin, "2", `{"values":{"1":"改名","5":"备注"}}`)
	getECheck(t, rec, http.StatusOK, "管理员改他人")
	if err := handle.QueryRow(`SELECT updated_by FROM entries WHERE id = 2`).Scan(&updatedBy); err != nil || updatedBy != 1 {
		t.Errorf("updated_by = %d/%v, want 1", updatedBy, err)
	}

	// 祖传值：e3 历史引用停用选项 ds2，原样提交放行
	rec = getEUpdate(t, h, u2, "3", `{"values":{"1":"赵牧","3":"ds2","5":"备注"}}`)
	getECheck(t, rec, http.StatusOK, "祖传值放行")
	// 变更为另一停用选项：仍受当前 schema 约束
	rec = getEUpdate(t, h, u2, "3", `{"values":{"1":"赵牧","3":"ds3","5":"备注"}}`)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "不在选项集中") {
		t.Errorf("变更为停用选项应 400: %d %s", rec.Code, rec.Body.String())
	}

	// 不存在记录 404
	rec = getEUpdate(t, h, u1, "999", `{"values":{}}`)
	getECheck(t, rec, http.StatusNotFound, "不存在记录")
}

// TestNewEEntriesDelete 删除作用域：own 他人 403、本人 200、
// systemadmin 放行、deny 覆盖 403。
func TestNewEEntriesDelete(t *testing.T) {
	handle := newEEntriesDB(t)
	h := newEEntries(t, handle)
	u1 := &middleware.User{ID: 1, Role: middleware.RoleNormal}
	u2 := &middleware.User{ID: 2, Role: middleware.RoleNormal}
	admin := &middleware.User{ID: 1, Role: middleware.RoleSystemAdmin}

	countEntry := func(id int64) int {
		var n int
		if err := handle.QueryRow(`SELECT COUNT(*) FROM entries WHERE id = ?`, id).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	// own：他人记录 403
	rec := getEDelete(t, h, u2, "1")
	getECheck(t, rec, http.StatusForbidden, "own 他人记录")
	if !strings.Contains(rec.Body.String(), "只能操作本人创建的信息记录") {
		t.Errorf("403 文案 = %s", rec.Body.String())
	}
	// own：本人记录删除成功且行消失
	getECheck(t, getEDelete(t, h, u2, "3"), http.StatusOK, "own 本人删除")
	if countEntry(3) != 0 {
		t.Error("记录 3 应被删除")
	}
	// systemadmin 可删他人
	getECheck(t, getEDelete(t, h, admin, "2"), http.StatusOK, "管理员删除")
	if countEntry(2) != 0 {
		t.Error("记录 2 应被删除")
	}
	// 类型级 delete deny：normal 403、systemadmin 地板放行
	rec = getEDelete(t, h, u1, "7")
	getECheck(t, rec, http.StatusForbidden, "delete deny")
	if !strings.Contains(rec.Body.String(), "没有执行此操作的权限") {
		t.Errorf("403 文案 = %s", rec.Body.String())
	}
	getECheck(t, getEDelete(t, h, admin, "7"), http.StatusOK, "deny 类型管理员")
	// 不存在 404
	getECheck(t, getEDelete(t, h, u1, "999"), http.StatusNotFound, "不存在记录")
}

// TestNewEEntriesUserOptions 人员选择器数据源：仅 active 用户，按 id 升序。
func TestNewEEntriesUserOptions(t *testing.T) {
	handle := newEEntriesDB(t)
	h := newEEntries(t, handle)

	req := newEReq(&middleware.User{ID: 1, Role: middleware.RoleNormal},
		http.MethodGet, "/api/users/options", "")
	rec := httptest.NewRecorder()
	h.UserOptions(rec, req)
	getECheck(t, rec, http.StatusOK, "UserOptions")
	var list []newEUserOption
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatalf("解析响应: %v", err)
	}
	if len(list) != 2 {
		t.Fatalf("选项数 = %d, want 2（停用用户剔除）", len(list))
	}
	// 不返回 username：登录标识在 users.view=deny 的部署里不应泄漏给任意登录用户
	if list[0].ID != 1 || list[0].DisplayName != "阿花" {
		t.Errorf("选项[0] = %+v", list[0])
	}
	if list[0].Username != "" {
		t.Errorf("选项不应包含 username，got %q", list[0].Username)
	}
	if list[1].ID != 2 || list[1].DisplayName != "阿伟" {
		t.Errorf("选项[1] = %+v", list[1])
	}
}

// TestNewEEntriesUserOptionsShape 响应形状：每个元素只有 id 与 display_name 两个键
// （username 键必须不存在，而非存在但为空——后者同样会把登录标识的形态泄漏出去），
// 且 status != 'active' 的用户被剔除。
func TestNewEEntriesUserOptionsShape(t *testing.T) {
	handle := newEEntriesDB(t)
	// 再补一个 locked/disabled 之外的状态用户与一个无 display_name 的活跃用户
	if _, err := handle.Exec(
		`INSERT INTO users (id, username, password_hash, display_name, status) VALUES
			(4, 'dave', 'x', '小戴', 'disabled'),
			(5, 'eve', 'x', '', 'active')`); err != nil {
		t.Fatalf("预置用户: %v", err)
	}
	h := newEEntries(t, handle)

	req := newEReq(&middleware.User{ID: 1, Role: middleware.RoleNormal},
		http.MethodGet, "/api/users/options", "")
	rec := httptest.NewRecorder()
	h.UserOptions(rec, req)
	getECheck(t, rec, http.StatusOK, "UserOptions")

	var raw []map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &raw); err != nil {
		t.Fatalf("解析响应: %v", err)
	}
	if len(raw) != 3 {
		t.Fatalf("选项数 = %d, want 3（1/2/5 活跃；3/4 停用剔除）: %s", len(raw), rec.Body.String())
	}
	for i, item := range raw {
		if _, ok := item["username"]; ok {
			t.Errorf("选项[%d] 不应含 username 键: %v", i, item)
		}
		if len(item) != 2 {
			t.Errorf("选项[%d] 应只有 id 与 display_name 两个键, got %v", i, item)
		}
		if _, ok := item["id"]; !ok {
			t.Errorf("选项[%d] 缺 id: %v", i, item)
		}
		if _, ok := item["display_name"]; !ok {
			t.Errorf("选项[%d] 缺 display_name: %v", i, item)
		}
	}
	// 按 id 升序；停用用户 3/4 不出现
	wantIDs := []float64{1, 2, 5}
	for i, want := range wantIDs {
		if got, _ := raw[i]["id"].(float64); got != want {
			t.Errorf("选项[%d].id = %v, want %v", i, raw[i]["id"], want)
		}
	}
}

// TestNewEValidateValuesRules validateValues 校验矩阵：字段 ID/必填/类型/
// 选项/上传引用、非必填空值跳过、祖传值放行与富文本净化。
func TestNewEValidateValuesRules(t *testing.T) {
	handle := newEEntriesDB(t)
	h := newEEntries(t, handle)
	enabled, err := h.loadEnabledFields(1)
	if err != nil {
		t.Fatalf("读取启用字段: %v", err)
	}

	cases := []struct {
		name      string
		values    map[string]string
		old       map[int64]string
		wantErr   string // 空 = 应成功
		skipField int64  // 成功时断言 clean 中不含该字段（非必填空值不写行）
	}{
		{"漏必填", map[string]string{"1": "x"}, nil, "为必填项", 0},
		{"必填空白", map[string]string{"5": "  "}, nil, "为必填项", 0},
		{"未知字段", map[string]string{"5": "x", "999": "y"}, nil, "字段 999 不存在或未启用", 0},
		{"非数字键", map[string]string{"5": "x", "abc": "y"}, nil, "无效的字段 ID: abc", 0},
		{"数字非法", map[string]string{"5": "x", "2": "abc"}, nil, "不是合法的数字", 0},
		{"选项停用", map[string]string{"5": "x", "3": "ds2"}, nil, "不在选项集中", 0},
		{"上传不存在", map[string]string{"5": "x", "4": "999"}, nil, "上传文件", 0},
		{"上传类别不符", map[string]string{"5": "x", "4": "2"}, nil, "类型与字段不符", 0},
		{"非必填空值跳过", map[string]string{"5": "x", "2": "  "}, nil, "", 2},
		{"祖传值放行", map[string]string{"5": "x", "3": "ds2"}, map[int64]string{3: "ds2"}, "", 0},
	}
	for _, c := range cases {
		clean, err := h.validateValues(enabled, c.values, c.old)
		if c.wantErr != "" {
			if err == nil || !strings.Contains(err.Error(), c.wantErr) {
				t.Errorf("%s: err = %v, want 含 %q", c.name, err, c.wantErr)
			}
			continue
		}
		if err != nil {
			t.Errorf("%s: 不应报错: %v", c.name, err)
			continue
		}
		if c.skipField != 0 {
			if _, ok := clean[c.skipField]; ok {
				t.Errorf("%s: 非必填空值不应入库", c.name)
			}
		}
	}

	// 祖传值保留原值入库
	clean, err := h.validateValues(enabled,
		map[string]string{"5": "x", "3": "ds2"}, map[int64]string{3: "ds2"})
	if err != nil || clean[3] != "ds2" {
		t.Errorf("祖传值 = %v/%v, want 保留 ds2", clean, err)
	}

	// 富文本净化
	clean, err = h.validateValues(enabled,
		map[string]string{"5": "x", "6": "<p>你好<script>alert(1)</script></p>"}, nil)
	if err != nil {
		t.Fatalf("富文本校验: %v", err)
	}
	if !strings.Contains(clean[6], "<p>你好") || strings.Contains(clean[6], "<script>") {
		t.Errorf("富文本净化异常: %q", clean[6])
	}
}
