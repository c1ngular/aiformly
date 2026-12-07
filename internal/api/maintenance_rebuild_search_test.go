package api

import (
	"net/http"
	"strings"
	"testing"

	"github.com/c1ngular/aiformly/internal/config"
)

// TestMaintenanceRebuildSearch 全量重建搜索索引（POST /api/maintenance/search/rebuild）：
// 返回重建记录数与库内记录数一致、FTS 行与记录一一对应；空库返回 indexed=0。
func TestMaintenanceRebuildSearch(t *testing.T) {
	handle := newSMaintDB(t)
	cfg := newSMaintCfg(t)
	h := NewMaintenance(cfg, handle)

	// 预置库含 1 条记录（e1）：重建后 indexed=1
	rec := newSMaintPost(t, h.RebuildSearch, "")
	var resp struct {
		Indexed int `json:"indexed"`
	}
	getSMaintJSON(t, rec, http.StatusOK, &resp)
	if resp.Indexed != 1 {
		t.Errorf("indexed = %d, want 1", resp.Indexed)
	}
	var fts, entries int
	if err := handle.QueryRow(`SELECT COUNT(*) FROM entries_fts`).Scan(&fts); err != nil {
		t.Fatalf("查 FTS 行数: %v", err)
	}
	if err := handle.QueryRow(`SELECT COUNT(*) FROM entries`).Scan(&entries); err != nil {
		t.Fatalf("查记录数: %v", err)
	}
	if fts != entries || fts != 1 {
		t.Errorf("FTS 行数 = %d, 记录数 = %d, want 均为 1（一条记录一行）", fts, entries)
	}

	// 清空记录后重建：indexed=0
	if _, err := handle.Exec(`DELETE FROM entries`); err != nil {
		t.Fatalf("清空记录: %v", err)
	}
	rec = newSMaintPost(t, h.RebuildSearch, "")
	getSMaintJSON(t, rec, http.StatusOK, &resp)
	if resp.Indexed != 0 {
		t.Errorf("空库 indexed = %d, want 0", resp.Indexed)
	}
}

// TestMaintenanceRebuildSearchFailure 索引表缺失（entries_fts 被删）时诚实返回
// 500 而非崩溃或假成功。
func TestMaintenanceRebuildSearchFailure(t *testing.T) {
	handle := newSMaintDB(t)
	h := NewMaintenance(newSMaintCfg(t), handle)
	if _, err := handle.Exec(`DROP TABLE entries_fts`); err != nil {
		t.Fatalf("删索引表: %v", err)
	}
	rec := newSMaintPost(t, h.RebuildSearch, "")
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("索引表缺失应 500, got %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "重建搜索索引失败") {
		t.Errorf("错误文案 = %s", rec.Body.String())
	}
}

// TestMaintenanceRebuildSearchAudit 审计开关：RecordDataChanges 开启时重建动作
// 写 system:search_rebuild 审计行；Enabled 但未开 RecordDataChanges 时不写。
func TestMaintenanceRebuildSearchAudit(t *testing.T) {
	handle := newSMaintDB(t)
	cfg := newSMaintCfg(t)
	cfg.Audit = config.AuditConfig{Enabled: true, RecordDataChanges: true}
	h := NewMaintenance(cfg, handle)

	rec := newSMaintPost(t, h.RebuildSearch, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("应 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if n := newSMaintAuditCount(t, handle, "system:search_rebuild"); n != 1 {
		t.Errorf("system:search_rebuild 审计条数 = %d, want 1", n)
	}

	// 仅 Enabled、RecordDataChanges 关闭：不写审计
	cfg.Audit = config.AuditConfig{Enabled: true}
	rec = newSMaintPost(t, h.RebuildSearch, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("应 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if n := newSMaintAuditCount(t, handle, "system:search_rebuild"); n != 1 {
		t.Errorf("RecordDataChanges 关闭后审计条数应仍为 1, got %d", n)
	}
}
