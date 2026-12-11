package api

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/c1ngular/aiformly/internal/config"
	"github.com/c1ngular/aiformly/internal/middleware"
)

// newW2PurgeEntries 构造审计开启 + 上传目录落盘的 Entries handler：
// 复用 newEEntriesDB 的 uploads 元数据（1=a1.pdf document、2=b2.png image），
// 并在临时目录写入对应磁盘文件，供孤儿上传清理断言。
func newW2PurgeEntries(t *testing.T) (*sql.DB, *Entries, string) {
	t.Helper()
	handle := newEEntriesDB(t)
	dir := t.TempDir()
	cfg := &config.Config{}
	cfg.Audit = config.AuditConfig{Enabled: true, RecordDataChanges: true}
	cfg.Security.Upload.Dir = dir
	for _, name := range []string{"a1.pdf", "b2.png"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("data-"+name), 0o600); err != nil {
			t.Fatalf("写上传文件 %s: %v", name, err)
		}
	}
	return handle, NewEntries(cfg, handle, newMeManager(t, handle)), dir
}

// w2UploadExists 断言辅助：查询 uploads 行是否存在。
func w2UploadExists(t *testing.T, handle *sql.DB, id int64) bool {
	t.Helper()
	var n int
	if err := handle.QueryRow(`SELECT COUNT(*) FROM uploads WHERE id = ?`, id).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n == 1
}

// TestW2EntriesDeletePurgesOrphanUpload 删除记录：其独占引用的附件行与磁盘文件
// 一并被清理，审计写 entry:delete；不再被引用才清（共享引用见下一条用例）。
func TestW2EntriesDeletePurgesOrphanUpload(t *testing.T) {
	handle, h, dir := newW2PurgeEntries(t)
	u1 := &middleware.User{ID: 1, Role: middleware.RoleNormal}

	// 创建记录引用附件 1（document 类字段 f4）
	rec := getECreate(t, h, u1, "1", `{"values":{"4":"1","5":"备注"}}`)
	getECheck(t, rec, http.StatusOK, "创建引用附件的记录")
	var resp newECreateResp
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if !w2UploadExists(t, handle, 1) {
		t.Fatal("前置：附件 1 应存在")
	}

	// 删除 → 附件行与磁盘文件一并清理
	getECheck(t, getEDelete(t, h, u1, strconvFormatInt(resp.ID)), http.StatusOK, "删除记录")
	if w2UploadExists(t, handle, 1) {
		t.Error("附件 1 已无引用，uploads 行应被清理")
	}
	if _, err := os.Stat(filepath.Join(dir, "a1.pdf")); !os.IsNotExist(err) {
		t.Errorf("附件 1 磁盘文件应被清理, err=%v", err)
	}
	if n := getUCount(t, handle,
		`SELECT COUNT(*) FROM audit_logs WHERE action = 'entry:delete' AND object_id = ?`, strconvFormatInt(resp.ID)); n != 1 {
		t.Errorf("entry:delete 审计条数 = %d, want 1", n)
	}
	// 未被引用的 b2.png 与记录 3（历史引用停用字段的值）不受影响
	if !w2UploadExists(t, handle, 2) {
		t.Error("附件 2 未被任何记录引用本次删除前也未被引用，不应误删")
	}
}

// TestW2EntriesDeleteKeepsSharedUpload 共享附件：两条记录引用同一附件时，
// 删除其一不清理（宁留孤儿不误删），删除最后一处引用后才清理。
func TestW2EntriesDeleteKeepsSharedUpload(t *testing.T) {
	handle, h, dir := newW2PurgeEntries(t)
	u1 := &middleware.User{ID: 1, Role: middleware.RoleNormal}

	// 两条记录都引用附件 1
	var ids []int64
	for i := 0; i < 2; i++ {
		rec := getECreate(t, h, u1, "1", `{"values":{"4":"1","5":"备注"}}`)
		getECheck(t, rec, http.StatusOK, "创建共享附件记录")
		var resp newECreateResp
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, resp.ID)
	}

	// 删除第一条：附件仍被第二条引用 → 保留
	getECheck(t, getEDelete(t, h, u1, strconvFormatInt(ids[0])), http.StatusOK, "删除第一条")
	if !w2UploadExists(t, handle, 1) {
		t.Fatal("附件 1 仍被第二条记录引用，不应清理")
	}
	if _, err := os.Stat(filepath.Join(dir, "a1.pdf")); err != nil {
		t.Errorf("附件 1 磁盘文件应保留: %v", err)
	}
	// 删除第二条：最后一处引用消失 → 清理
	getECheck(t, getEDelete(t, h, u1, strconvFormatInt(ids[1])), http.StatusOK, "删除第二条")
	if w2UploadExists(t, handle, 1) {
		t.Error("最后一处引用删除后附件行应清理")
	}
	if _, err := os.Stat(filepath.Join(dir, "a1.pdf")); !os.IsNotExist(err) {
		t.Errorf("附件 1 磁盘文件应清理, err=%v", err)
	}
}

// TestW2EntriesUpdateRemovesUploadPurge 编辑记录移除附件：值层面解除引用后，
// 孤儿上传的行与磁盘文件被清理，审计写 entry:update。
func TestW2EntriesUpdateRemovesUploadPurge(t *testing.T) {
	handle, h, dir := newW2PurgeEntries(t)
	u1 := &middleware.User{ID: 1, Role: middleware.RoleNormal}

	rec := getECreate(t, h, u1, "1", `{"values":{"4":"1","5":"备注"}}`)
	getECheck(t, rec, http.StatusOK, "创建引用附件的记录")
	var resp newECreateResp
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}

	// 全量替换语义：新 values 不再提交 f4 → 附件引用解除
	getECheck(t, getEUpdate(t, h, u1, strconvFormatInt(resp.ID), `{"values":{"5":"备注"}}`),
		http.StatusOK, "移除附件更新")
	if w2UploadExists(t, handle, 1) {
		t.Error("被移除的附件行应清理")
	}
	if _, err := os.Stat(filepath.Join(dir, "a1.pdf")); !os.IsNotExist(err) {
		t.Errorf("被移除的附件磁盘文件应清理, err=%v", err)
	}
	if n := getUCount(t, handle,
		`SELECT COUNT(*) FROM audit_logs WHERE action = 'entry:update' AND object_id = ?`, strconvFormatInt(resp.ID)); n != 1 {
		t.Errorf("entry:update 审计条数 = %d, want 1", n)
	}
}

// TestW2EntryUploadRefsMaintained 附件引用表（迁移 0029）随记录写入同事务维护：
// 创建写入引用行、删除记录清理本记录的行、更新移除引用即删除——附件访问判定与
// 孤儿清扫都依赖它（不再扫描 entry_values）。
func TestW2EntryUploadRefsMaintained(t *testing.T) {
	handle, h, _ := newW2PurgeEntries(t)
	u1 := &middleware.User{ID: 1, Role: middleware.RoleNormal}
	refsOf := func(uploadID int64) int {
		t.Helper()
		return getUCount(t, handle,
			`SELECT COUNT(*) FROM entry_upload_refs WHERE upload_id = ?`, uploadID)
	}
	create := func() int64 {
		t.Helper()
		rec := getECreate(t, h, u1, "1", `{"values":{"4":"1","5":"备注"}}`)
		getECheck(t, rec, http.StatusOK, "创建引用附件的记录")
		var resp newECreateResp
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatal(err)
		}
		return resp.ID
	}

	// 两条记录共享附件 1 → 两条引用行
	idA := create()
	if n := refsOf(1); n != 1 {
		t.Fatalf("创建后引用行数 = %d, want 1", n)
	}
	idB := create()
	if n := refsOf(1); n != 2 {
		t.Fatalf("两条记录共享附件应 2 条引用行, got %d", n)
	}

	// 删除其一：只清本记录的引用行，附件仍在
	getECheck(t, getEDelete(t, h, u1, strconvFormatInt(idA)), http.StatusOK, "删除记录 A")
	if n := refsOf(1); n != 1 {
		t.Errorf("删除 A 后引用行数 = %d, want 1", n)
	}
	if !w2UploadExists(t, handle, 1) {
		t.Error("仍被 B 引用，附件不应被清理")
	}

	// 更新 B 移除引用：引用行删除，附件随之清理
	getECheck(t, getEUpdate(t, h, u1, strconvFormatInt(idB), `{"values":{"5":"备注"}}`),
		http.StatusOK, "移除附件更新")
	if n := refsOf(1); n != 0 {
		t.Errorf("移除引用后引用行数 = %d, want 0", n)
	}
}

// TestW2EntriesUpdateBadJSON 编辑请求体非 JSON → 400。
func TestW2EntriesUpdateBadJSON(t *testing.T) {
	_, h, _ := newW2PurgeEntries(t)
	u1 := &middleware.User{ID: 1, Role: middleware.RoleNormal}
	rec := getEUpdate(t, h, u1, "1", `{not-json`)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "请求体格式错误") {
		t.Errorf("坏 JSON 应 400, got %d: %s", rec.Code, rec.Body.String())
	}
}

// TestW2EntriesListSortSystemColumns 系统列排序：created_at/updated_at 白名单键
// 生效，非数字 f_ 前缀回退默认排序。
func TestW2EntriesListSortSystemColumns(t *testing.T) {
	h := newEEntries(t, newEEntriesDB(t))
	admin := &middleware.User{ID: 1, Role: middleware.RoleSystemAdmin}

	// created_at 升序 = 插入顺序
	if got := getEListIDs(getEList(t, h, admin, "1", "?sort=created_at&order=asc")); !slices.Equal(got, []int64{1, 2, 3}) {
		t.Errorf("sort=created_at 升序 = %v, want [1 2 3]", got)
	}
	// updated_at 倒序
	if got := getEListIDs(getEList(t, h, admin, "1", "?sort=updated_at&order=desc")); !slices.Equal(got, []int64{3, 2, 1}) {
		t.Errorf("sort=updated_at 倒序 = %v, want [3 2 1]", got)
	}
	// f_ 前缀但非数字：回退默认（创建时间倒序）
	if got := getEListIDs(getEList(t, h, admin, "1", "?sort=f_abc")); !slices.Equal(got, []int64{3, 2, 1}) {
		t.Errorf("sort=f_abc 回退默认 = %v, want [3 2 1]", got)
	}
}

// TestW2EntriesListFieldSortFallbacks 字段排序回退分支：关闭 sortable 的字段
// 回退默认排序；无选项集的单选字段按值字典序。
func TestW2EntriesListFieldSortFallbacks(t *testing.T) {
	handle := newEEntriesDB(t)
	h := newEEntries(t, handle)
	admin := &middleware.User{ID: 1, Role: middleware.RoleSystemAdmin}

	// 文本字段 f1 关闭 sortable：sort 参数被忽略 → 默认倒序
	if _, err := handle.Exec(`UPDATE fields SET config = '{"sortable":0}' WHERE id = 1`); err != nil {
		t.Fatal(err)
	}
	if got := getEListIDs(getEList(t, h, admin, "1", "?sort=f_1")); !slices.Equal(got, []int64{3, 2, 1}) {
		t.Errorf("sortable=0 字段排序应回退默认 = %v, want [3 2 1]", got)
	}

	// 单选字段 f8 解绑选项集：按值字典序（无选项序），缺值记录恒末位
	if _, err := handle.Exec(`UPDATE fields SET option_set_id = NULL WHERE id = 8`); err != nil {
		t.Fatal(err)
	}
	got := getEListIDs(getEList(t, h, admin, "1", "?sort=f_8&order=asc"))
	if !slices.Equal(got, []int64{1, 3, 2}) {
		t.Errorf("无选项集单选排序 = %v, want [1 3 2]（e1 有值 sh 在首，缺值 3/2 末位）", got)
	}
}

// TestW2EntriesListPaginationEdge 分页越界：offset 超过总数时 items 为空数组
// 但 total/分页元数据仍如实返回。
func TestW2EntriesListPaginationEdge(t *testing.T) {
	h := newEEntries(t, newEEntriesDB(t))
	admin := &middleware.User{ID: 1, Role: middleware.RoleSystemAdmin}

	resp := getEList(t, h, admin, "1", "?page=99&page_size=20")
	if resp.Total != 3 || resp.Page != 99 || len(resp.Items) != 0 {
		t.Fatalf("越界页 = total %d page %d 条数 %d, want 3/99/0", resp.Total, resp.Page, len(resp.Items))
	}
}

// TestW2EntriesListBadTypeID 非法类型 ID → 400。
func TestW2EntriesListBadTypeID(t *testing.T) {
	h := newEEntries(t, newEEntriesDB(t))
	admin := &middleware.User{ID: 1, Role: middleware.RoleSystemAdmin}
	req := newEReq(admin, http.MethodGet, "/api/registry-types/abc/entries", "")
	req.SetPathValue("id", "abc")
	rec := httptest.NewRecorder()
	h.List(rec, req)
	getECheck(t, rec, http.StatusBadRequest, "非法类型 ID")
	if !strings.Contains(rec.Body.String(), "无效的信息类型 ID") {
		t.Errorf("400 文案 = %s", rec.Body.String())
	}
}
