package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/xuri/excelize/v2"

	"github.com/c1ngular/aiformly/internal/middleware"
)

// getEExport 调用 Export.Handler 并返回响应 recorder（rawQuery 以 ? 开头）。
func getEExport(t *testing.T, x *Export, u *middleware.User, typeID, rawQuery, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := newEReq(u, http.MethodPost, "/api/registry-types/"+typeID+"/entries/export"+rawQuery, body)
	req.SetPathValue("id", typeID)
	rec := httptest.NewRecorder()
	x.Handler(rec, req)
	return rec
}

// getEBatchDelete 调用 Export.BatchDelete 并返回响应 recorder。
func getEBatchDelete(t *testing.T, x *Export, u *middleware.User, typeID, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := newEReq(u, http.MethodPost, "/api/registry-types/"+typeID+"/entries/batch-delete", body)
	req.SetPathValue("id", typeID)
	rec := httptest.NewRecorder()
	x.BatchDelete(rec, req)
	return rec
}

// getEXlsxRows 解析 xlsx 响应为二维文本表。
func getEXlsxRows(t *testing.T, rec *httptest.ResponseRecorder) [][]string {
	t.Helper()
	f, err := excelize.OpenReader(bytes.NewReader(rec.Body.Bytes()))
	if err != nil {
		t.Fatalf("解析 xlsx: %v", err)
	}
	defer f.Close()
	rows, err := f.GetRows(f.GetSheetName(0))
	if err != nil {
		t.Fatalf("读取工作表: %v", err)
	}
	return rows
}

// TestExcelSafe 公式注入中和：以 = + - @ 或制表/回车开头的文本前置单引号，
// 其余原样；空串不动。
func TestExcelSafe(t *testing.T) {
	for in, want := range map[string]string{
		"=1+1":           "'=1+1",
		"+cmd|'/c calc'": "'+cmd|'/c calc'",
		"-2+3":           "'-2+3",
		"@SUM(A1)":       "'@SUM(A1)",
		"\t=1":           "'\t=1",
		"\r=1":           "'\r=1",
		"普通文本":           "普通文本",
		"":               "",
		"https://x/y":    "https://x/y",
		"123":            "123",
		"值=1（等号不在首位）":    "值=1（等号不在首位）",
	} {
		if got := excelSafe(in); got != want {
			t.Errorf("excelSafe(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestNewEExportSelectedExcel 导出 Excel 基本形态：响应头、表头、
// 行数据与选项 label 映射。
func TestNewEExportSelectedExcel(t *testing.T) {
	handle := newEEntriesDB(t)
	x := newEExport(t, handle)
	admin := &middleware.User{ID: 1, Role: middleware.RoleSystemAdmin}

	rec := getEExport(t, x, admin, "1", "",
		`{"mode":"selected","ids":[1,2],"fields":[1,3],"include_id":true,"include_created":true}`)
	getECheck(t, rec, http.StatusOK, "导出成功")

	if ct := rec.Header().Get("Content-Type"); ct != "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet" {
		t.Errorf("Content-Type = %q", ct)
	}
	cd := rec.Header().Get("Content-Disposition")
	if !strings.Contains(cd, `attachment; filename="export.xlsx"`) || !strings.Contains(cd, "filename*=UTF-8''") {
		t.Errorf("Content-Disposition = %q", cd)
	}
	// RFC5987 文件名 = 类型名前缀 + .xlsx 后缀
	if idx := strings.Index(cd, "filename*=UTF-8''"); idx >= 0 {
		name, err := url.PathUnescape(cd[idx+len("filename*=UTF-8''"):])
		if err != nil {
			t.Fatalf("解码文件名: %v", err)
		}
		if !strings.HasPrefix(name, "示例类型_") || !strings.HasSuffix(name, ".xlsx") {
			t.Errorf("导出文件名 = %q", name)
		}
	}

	rows := getEXlsxRows(t, rec)
	if len(rows) != 3 {
		t.Fatalf("行数 = %d, want 3（表头 + 2 条记录）: %v", len(rows), rows)
	}
	if !slices.Equal(rows[0], []string{"序号", "姓名", "部门", "提交人", "提交时间"}) {
		t.Errorf("表头 = %v", rows[0])
	}
	// 单选值映射为选项 label，提交人为显示名
	if !slices.Equal(rows[1], []string{"1", "陈晓", "研发部", "阿花", "2026-11-25 10:00:00"}) {
		t.Errorf("行1 = %v", rows[1])
	}
	if !slices.Equal(rows[2], []string{"2", "李成蹊", "产品部", "阿伟", "2026-11-26 10:00:00"}) {
		t.Errorf("行2 = %v", rows[2])
	}
}

// TestNewEExportFilteredAndOwnScope filtered 模式按筛选取全量；
// own 查看作用域下 filtered/selected 均收敛到本人记录。
func TestNewEExportFilteredAndOwnScope(t *testing.T) {
	handle := newEEntriesDB(t)
	x := newEExport(t, handle)
	normal1 := &middleware.User{ID: 1, Role: middleware.RoleNormal}
	admin := &middleware.User{ID: 1, Role: middleware.RoleSystemAdmin}

	// filtered 缺省：全部 3 条
	rec := getEExport(t, x, admin, "1", "", `{"mode":"filtered"}`)
	getECheck(t, rec, http.StatusOK, "filtered 缺省")
	if rows := getEXlsxRows(t, rec); len(rows) != 4 {
		t.Errorf("filtered 行数 = %d, want 4", len(rows))
	}

	// filtered + 查询参数（关键字命中一条）
	rec = getEExport(t, x, admin, "1", "?q=陈晓", `{"mode":"filtered","include_id":true,"fields":[1]}`)
	getECheck(t, rec, http.StatusOK, "filtered 按关键字")
	rows := getEXlsxRows(t, rec)
	if len(rows) != 2 || !slices.Equal(rows[0], []string{"序号", "姓名"}) ||
		!slices.Equal(rows[1], []string{"1", "陈晓"}) {
		t.Errorf("filtered 行 = %v", rows)
	}

	// own 作用域（类型 3 view=own）：filtered 只出本人记录
	rec = getEExport(t, x, normal1, "3", "", `{"mode":"filtered","include_id":true}`)
	getECheck(t, rec, http.StatusOK, "own filtered")
	rows = getEXlsxRows(t, rec)
	if len(rows) != 2 || !slices.Equal(rows[1], []string{"5", "本人记录"}) {
		t.Errorf("own filtered 行 = %v, want 仅记录 5", rows)
	}

	// own 作用域 selected：勾选他人记录被剔除（收敛而非报错）
	rec = getEExport(t, x, normal1, "3", "", `{"mode":"selected","ids":[5,6],"include_id":true}`)
	getECheck(t, rec, http.StatusOK, "own selected")
	rows = getEXlsxRows(t, rec)
	if len(rows) != 2 || !slices.Equal(rows[1], []string{"5", "本人记录"}) {
		t.Errorf("own selected 行 = %v, want 仅记录 5", rows)
	}

	// 同样勾选，systemadmin 地板 all：两条都导出
	rec = getEExport(t, x, admin, "3", "", `{"mode":"selected","ids":[5,6],"include_id":true}`)
	getECheck(t, rec, http.StatusOK, "admin selected")
	if rows := getEXlsxRows(t, rec); len(rows) != 3 {
		t.Errorf("admin selected 行数 = %d, want 3", len(rows))
	}

	// view=deny 类型（类型 2）：导出与 List/Get 同口径直接 403，不泄漏记录。
	// 矩阵 entries.export 缺省 allow，修复前 filtered/selected 均能导出类型 2 的全部记录。
	rec = getEExport(t, x, normal1, "2", "", `{"mode":"filtered","include_id":true}`)
	getECheck(t, rec, http.StatusForbidden, "view deny filtered")
	if !strings.Contains(rec.Body.String(), "没有查看该类型信息数据的权限") {
		t.Errorf("view deny filtered 403 文案 = %s", rec.Body.String())
	}
	// selected 同样拦截（即便勾选的是本人创建的记录 4，与查看口径一致）
	rec = getEExport(t, x, normal1, "2", "", `{"mode":"selected","ids":[4],"include_id":true}`)
	getECheck(t, rec, http.StatusForbidden, "view deny selected")
	if !strings.Contains(rec.Body.String(), "没有查看该类型信息数据的权限") {
		t.Errorf("view deny selected 403 文案 = %s", rec.Body.String())
	}
	// systemadmin 地板放行
	getECheck(t, getEExport(t, x, admin, "2", "", `{"mode":"filtered"}`), http.StatusOK, "view deny 管理员放行")
}

// TestNewEExportErrors 导出错误分支：模式/勾选/类型/字段/筛选校验。
func TestNewEExportErrors(t *testing.T) {
	handle := newEEntriesDB(t)
	x := newEExport(t, handle)
	admin := &middleware.User{ID: 1, Role: middleware.RoleSystemAdmin}

	fails := []struct {
		name     string
		typeID   string
		rawQuery string
		body     string
		wantCode int
		want     string
	}{
		{"非法模式", "1", "", `{"mode":"bogus"}`, http.StatusBadRequest, "无效的导出模式"},
		{"selected 空勾选", "1", "", `{"mode":"selected"}`, http.StatusBadRequest, "请先勾选要导出的记录"},
		{"selected 全部无效", "1", "", `{"mode":"selected","ids":[999]}`, http.StatusBadRequest, "勾选的记录不存在或不属于该类型"},
		{"类型不存在", "999", "", `{"mode":"filtered"}`, http.StatusNotFound, "信息类型不存在"},
		{"字段全被过滤", "1", "", `{"mode":"selected","ids":[1],"fields":[999]}`, http.StatusBadRequest, "请至少选择一个要导出的字段"},
		{"filtered 零命中", "1", "?f_3=ds", `{"mode":"filtered"}`, http.StatusBadRequest, "当前筛选条件下没有可导出的记录"},
		// 筛选参数错误与 List 同口径映射 400（不再笼统映射 500）
		{"filtered 非法筛选字段", "1", "?f_99=x", `{"mode":"filtered"}`, http.StatusBadRequest, "无效的筛选字段"},
		{"filtered 非法创建者筛选", "1", "?created_by=abc", `{"mode":"filtered"}`, http.StatusBadRequest, "无效的创建者筛选"},
		{"无启用字段", "5", "", `{"mode":"selected","ids":[7]}`, http.StatusBadRequest, "该类型没有启用的字段，无法导出"},
	}
	for _, c := range fails {
		rec := getEExport(t, x, admin, c.typeID, c.rawQuery, c.body)
		if rec.Code != c.wantCode {
			t.Errorf("%s: 应 %d, 得到 %d: %s", c.name, c.wantCode, rec.Code, rec.Body.String())
			continue
		}
		if !strings.Contains(rec.Body.String(), c.want) {
			t.Errorf("%s: 文案 %q 应含 %q", c.name, rec.Body.String(), c.want)
		}
	}
}

// TestNewEExportBatchDelete 批量删除：成功计数、own 整批校验、
// 无效记录/数量上限拒绝与 delete deny 覆盖。
func TestNewEExportBatchDelete(t *testing.T) {
	handle := newEEntriesDB(t)
	x := newEExport(t, handle)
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

	// normal 删本人记录：200 + deleted 计数
	rec := getEBatchDelete(t, x, u2, "1", `{"ids":[3]}`)
	getECheck(t, rec, http.StatusOK, "批量删除本人")
	var resp newECreateResp
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("解析响应: %v", err)
	}
	if resp.Status != "ok" {
		t.Errorf("status = %q", resp.Status)
	}
	if countEntry(3) != 0 {
		t.Error("记录 3 应被删除")
	}

	// own：整批含他人记录 → 403（先校验后删除，无部分删除）
	rec = getEBatchDelete(t, x, u2, "1", `{"ids":[1,2]}`)
	getECheck(t, rec, http.StatusForbidden, "own 混入他人记录")
	if !strings.Contains(rec.Body.String(), "只能删除自己创建的记录") {
		t.Errorf("403 文案 = %s", rec.Body.String())
	}
	if countEntry(1) != 1 || countEntry(2) != 1 {
		t.Error("403 时不应删除任何记录")
	}

	// 记录不存在 / 空 ids / 超上限
	rec = getEBatchDelete(t, x, admin, "1", `{"ids":[999]}`)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "存在无效或已删除的记录") {
		t.Errorf("无效记录 = %d %s", rec.Code, rec.Body.String())
	}
	rec = getEBatchDelete(t, x, admin, "1", `{"ids":[]}`)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "请先勾选要删除的记录") {
		t.Errorf("空 ids = %d %s", rec.Code, rec.Body.String())
	}
	ids := make([]string, 501)
	for i := range ids {
		ids[i] = "1"
	}
	rec = getEBatchDelete(t, x, admin, "1", `{"ids":[`+strings.Join(ids, ",")+`]}`)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "单次最多删除 500 条") {
		t.Errorf("超上限 = %d %s", rec.Code, rec.Body.String())
	}

	// 重复 id 去重：deleted 计数等于实际删除数（修复前 [2,2,1] 虚报 deleted=3）
	rec = getEBatchDelete(t, x, admin, "1", `{"ids":[2,2,1]}`)
	getECheck(t, rec, http.StatusOK, "重复 id 去重")
	var dupResp newECreateResp
	if err := json.Unmarshal(rec.Body.Bytes(), &dupResp); err != nil {
		t.Fatalf("解析响应: %v", err)
	}
	if dupResp.Deleted != 2 {
		t.Errorf("deleted = %d, want 2", dupResp.Deleted)
	}
	if countEntry(1) != 0 || countEntry(2) != 0 {
		t.Error("记录 1/2 应各删除一次")
	}

	// 类型级 delete deny：normal 403、systemadmin 地板放行
	rec = getEBatchDelete(t, x, u1, "5", `{"ids":[7]}`)
	getECheck(t, rec, http.StatusForbidden, "delete deny")
	if !strings.Contains(rec.Body.String(), "没有删除该类型信息数据的权限") {
		t.Errorf("403 文案 = %s", rec.Body.String())
	}
	rec = getEBatchDelete(t, x, admin, "5", `{"ids":[7]}`)
	getECheck(t, rec, http.StatusOK, "deny 类型管理员")
	if countEntry(7) != 0 {
		t.Error("记录 7 应被删除")
	}
}

// TestNewEExportFilterHelpers filterIDsInType/filterIDsOwned/ownersOf
// 归属收口：保序、剔除跨类型与不属于本人的记录、创建者去重。
func TestNewEExportFilterHelpers(t *testing.T) {
	handle := newEEntriesDB(t)
	x := newEExport(t, handle)
	req := httptest.NewRequest(http.MethodPost, "/api/registry-types/1/entries", nil)

	// filterIDsInType：保持入参顺序，剔除跨类型与不存在项
	got, err := x.filterIDsInType(req, 1, []int64{2, 1, 999, 5})
	if err != nil {
		t.Fatalf("filterIDsInType: %v", err)
	}
	if !slices.Equal(got, []int64{2, 1}) {
		t.Errorf("filterIDsInType = %v, want [2 1]", got)
	}
	// 重复 id 保序去重：导出行与 deleted 计数不虚高
	got, err = x.filterIDsInType(req, 1, []int64{2, 2, 1, 1, 999})
	if err != nil {
		t.Fatalf("filterIDsInType 去重: %v", err)
	}
	if !slices.Equal(got, []int64{2, 1}) {
		t.Errorf("filterIDsInType 去重 = %v, want [2 1]", got)
	}
	got, err = x.filterIDsInType(req, 1, nil)
	if err != nil || got != nil {
		t.Errorf("空入参 = %v/%v, want nil/nil", got, err)
	}

	// filterIDsOwned：仅保留创建人为本人的记录
	got, err = x.filterIDsOwned([]int64{1, 2, 3, 4}, 1)
	if err != nil {
		t.Fatalf("filterIDsOwned: %v", err)
	}
	if !slices.Equal(got, []int64{1, 4}) {
		t.Errorf("filterIDsOwned(用户1) = %v, want [1 4]", got)
	}

	// ownersOf：去重
	owners, err := x.ownersOf([]int64{1, 2, 3})
	if err != nil {
		t.Fatalf("ownersOf: %v", err)
	}
	slices.Sort(owners)
	if !slices.Equal(owners, []int64{1, 2}) {
		t.Errorf("ownersOf = %v, want [1 2]", owners)
	}
}
