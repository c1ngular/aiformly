package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/c1ngular/aiformly/internal/config"
	"github.com/c1ngular/aiformly/internal/middleware"
)

// TestW2ExportDenyTypeExport 导出与查看双闸门：类型级 export=deny 覆盖矩阵
// allow，即便查看（view=all）放行也 403。
func TestW2ExportDenyTypeExport(t *testing.T) {
	handle := newEEntriesDB(t)
	if _, err := handle.Exec(
		`UPDATE registry_types SET config =
		 '{"permissions":{"normal":{"view":"all","export":"deny"}}}' WHERE id = 1`); err != nil {
		t.Fatal(err)
	}
	x := newEExport(t, handle)
	normal := &middleware.User{ID: 1, Role: middleware.RoleNormal}

	rec := getEExport(t, x, normal, "1", "", `{"mode":"filtered"}`)
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "没有导出该类型信息数据的权限") {
		t.Fatalf("export=deny 应 403，得到 %d: %s", rec.Code, rec.Body.String())
	}
}

// TestW2ExportSelectedOverLimit 勾选导出上限：超过 exportMaxRows → 400。
func TestW2ExportSelectedOverLimit(t *testing.T) {
	x := newEExport(t, newEEntriesDB(t))
	admin := &middleware.User{ID: 1, Role: middleware.RoleSystemAdmin}

	ids := make([]string, exportMaxRows+1)
	for i := range ids {
		ids[i] = "1"
	}
	body := fmt.Sprintf(`{"mode":"selected","ids":[%s]}`, strings.Join(ids, ","))
	rec := getEExport(t, x, admin, "1", "", body)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "勾选数量超过上限") {
		t.Fatalf("超上限应 400，得到 %d: %s", rec.Code, rec.Body.String())
	}
}

// TestW2ExportIncludeUpdated 导出开关：include_updated 追加更新人/更新时间列；
// include_id 前置序号列。
func TestW2ExportIncludeUpdated(t *testing.T) {
	x := newEExport(t, newEEntriesDB(t))
	admin := &middleware.User{ID: 1, Role: middleware.RoleSystemAdmin}

	rec := getEExport(t, x, admin, "1", "",
		`{"mode":"filtered","include_id":true,"include_created":true,"include_updated":true}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("导出 = %d: %s", rec.Code, rec.Body.String())
	}
	rows := getEXlsxRows(t, rec)
	headers := rows[0]
	for _, want := range []string{"序号", "提交人", "提交时间", "更新人", "更新时间"} {
		if !slicesW2Contains(headers, want) {
			t.Errorf("表头缺少 %q: %v", want, headers)
		}
	}
}

// TestW2ExportWorkflowStateColumn 工作流类型导出：自动附加「状态」列，单条记录
// 展示停留状态显示名（label 非 key）；非 workflow 类型无状态列。
func TestW2ExportWorkflowStateColumn(t *testing.T) {
	_, eh, _, admin, _, _ := newWFixture(t)
	x := newEExport(t, eh.handle)

	// workflow 类型 7：记录 9=draft（草稿）、10=approved（已通过）
	rec := getEExport(t, x, admin, "7", "", `{"mode":"filtered"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("workflow 类型导出 = %d: %s", rec.Code, rec.Body.String())
	}
	rows := getEXlsxRows(t, rec)
	headers := rows[0]
	if !slicesW2Contains(headers, "状态") {
		t.Fatalf("workflow 类型应有状态列: %v", headers)
	}
	found := 0
	for _, row := range rows[1:] {
		for _, cell := range row {
			if cell == "草稿" || cell == "已通过" {
				found++
			}
		}
	}
	if found != 2 {
		t.Errorf("两条记录应各出现状态显示名一次, got %d: %v", found, rows)
	}

	// 非 workflow 类型不应出现状态列
	rec = getEExport(t, x, admin, "1", "", `{"mode":"filtered"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("普通类型导出 = %d: %s", rec.Code, rec.Body.String())
	}
	if slicesW2Contains(getEXlsxRows(t, rec)[0], "状态") {
		t.Error("非 workflow 类型不应有状态列")
	}
}

// slicesW2Contains 断言辅助：切片是否含字符串。
func slicesW2Contains(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}

// TestW2BatchDeletePurgesOrphanUploadAndAudit 批量删除：响应 deleted 计数如实、
// 独占引用的附件（行 + 磁盘文件）被清理、每条记录一行 entry:delete 审计。
func TestW2BatchDeletePurgesOrphanUploadAndAudit(t *testing.T) {
	handle := newEEntriesDB(t)
	dir := t.TempDir()
	cfg := &config.Config{}
	cfg.Audit = config.AuditConfig{Enabled: true, RecordDataChanges: true}
	cfg.Security.Upload.Dir = dir
	if err := os.WriteFile(filepath.Join(dir, "a1.pdf"), []byte("data"), 0o600); err != nil {
		t.Fatal(err)
	}
	e := NewEntries(cfg, handle, newMeManager(t, handle))
	x := NewExport(e)
	u1 := &middleware.User{ID: 1, Role: middleware.RoleNormal}

	// 创建引用附件 1 的记录
	rec := getECreate(t, e, u1, "1", `{"values":{"4":"1","5":"附件"}}`)
	getECheck(t, rec, http.StatusOK, "创建引用附件的记录")
	var resp newECreateResp
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}

	rec = getEBatchDelete(t, x, u1, "1", fmt.Sprintf(`{"ids":[%d]}`, resp.ID))
	if rec.Code != http.StatusOK {
		t.Fatalf("BatchDelete = %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"deleted":1`) {
		t.Errorf("deleted 计数应如实: %s", rec.Body.String())
	}
	if n := getUCount(t, handle, `SELECT COUNT(*) FROM uploads WHERE id = 1`); n != 0 {
		t.Error("孤儿附件行应清理")
	}
	if _, err := os.Stat(filepath.Join(dir, "a1.pdf")); !os.IsNotExist(err) {
		t.Errorf("孤儿附件磁盘文件应清理, err=%v", err)
	}
	if n := getUCount(t, handle,
		`SELECT COUNT(*) FROM audit_logs WHERE action = 'entry:delete' AND object_id = ?`,
		strconvFormatInt(resp.ID)); n != 1 {
		t.Errorf("entry:delete 审计条数 = %d, want 1", n)
	}
}

// TestW2BatchDeleteMixedOwnership 混合归属：own 作用域下勾选含他人记录 → 整单
// 403（不部分删除）。
func TestW2BatchDeleteMixedOwnership(t *testing.T) {
	x := newEExport(t, newEEntriesDB(t))
	// e3 创建人是 user 2；normal（view=own）勾选自己的 1 和他人的 3
	normal := &middleware.User{ID: 1, Role: middleware.RoleNormal}
	rec := getEBatchDelete(t, x, normal, "1", `{"ids":[1,3]}`)
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "只能删除自己创建的记录") {
		t.Fatalf("混合归属应整单 403，得到 %d: %s", rec.Code, rec.Body.String())
	}
	if n := getUCount(t, x.entries.handle,
		`SELECT COUNT(*) FROM entries WHERE id IN (1, 3)`); n != 2 {
		t.Errorf("403 后两条记录都应保留, got %d", n)
	}
}
