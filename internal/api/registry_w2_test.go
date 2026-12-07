package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/c1ngular/aiformly/internal/config"
	"github.com/c1ngular/aiformly/internal/middleware"
)

// TestW2RegistryAuditTrail 审计落库（audit 助手的启用分支）：创建/更新/删除类型
// 各写一行审计，object 为 registry_type。
func TestW2RegistryAuditTrail(t *testing.T) {
	handle := newRRegistryDB(t)
	cfg := &config.Config{}
	cfg.Audit = config.AuditConfig{Enabled: true, RecordDataChanges: true}
	h := NewRegistry(cfg, handle, newRRegistryManager(t, handle))
	sys := &middleware.User{ID: 1, Username: "alice", Role: middleware.RoleSystemAdmin}

	// 创建 → registry_type:create
	w := getRCall(t, h.Create, http.MethodPost, "/api/registry-types", "", sys,
		`{"code":"w2a","name":"审计类型"}`)
	if w.Code != http.StatusOK {
		t.Fatalf("Create = %d: %s", w.Code, w.Body.String())
	}
	if n := getRCount(t, handle,
		`SELECT COUNT(*) FROM audit_logs WHERE action = 'registry_type:create'`); n != 1 {
		t.Errorf("registry_type:create 审计条数 = %d, want 1", n)
	}

	// 更新 → registry_type:update
	w = getRCall(t, h.Update, http.MethodPut, "/api/registry-types/{id}", "4", sys,
		`{"name":"类型四改"}`)
	if w.Code != http.StatusOK {
		t.Fatalf("Update = %d: %s", w.Code, w.Body.String())
	}
	if n := getRCount(t, handle,
		`SELECT COUNT(*) FROM audit_logs WHERE action = 'registry_type:update' AND object_id = '4'`); n != 1 {
		t.Errorf("registry_type:update 审计条数 = %d, want 1", n)
	}

	// 删除（类型 4 无记录）→ registry_type:delete
	w = getRCall(t, h.Delete, http.MethodDelete, "/api/registry-types/{id}", "4", sys, "")
	if w.Code != http.StatusOK {
		t.Fatalf("Delete = %d: %s", w.Code, w.Body.String())
	}
	if n := getRCount(t, handle,
		`SELECT COUNT(*) FROM audit_logs WHERE action = 'registry_type:delete' AND object_id = '4'`); n != 1 {
		t.Errorf("registry_type:delete 审计条数 = %d, want 1", n)
	}
}

// TestW2RegistryCreateWorkflowMerge Create 路径 mergeWorkflowConfig：
// 合法 workflow 并入 config；非法 workflow 拒绝且不落库。
func TestW2RegistryCreateWorkflowMerge(t *testing.T) {
	handle := newRRegistryDB(t)
	h := newRRegistry(t, handle, newRRegistryManager(t, handle))
	sys := &middleware.User{ID: 1, Role: middleware.RoleSystemAdmin}

	// 合法 workflow：states + transitions 并入 config
	w := getRCall(t, h.Create, http.MethodPost, "/api/registry-types", "", sys,
		`{"code":"wfw","name":"工作流类型","workflow":{"states":[
			{"key":"draft","label":"草稿","initial":true},
			{"key":"done","label":"完成","terminal":true}],
			"transitions":[{"from":"draft","to":"done","roles":["normal"]}]}}`)
	if w.Code != http.StatusOK {
		t.Fatalf("Create workflow = %d: %s", w.Code, w.Body.String())
	}
	var created RegistryType
	if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	cfg := getRText(t, handle, `SELECT config FROM registry_types WHERE id = ?`, created.ID)
	if !strings.Contains(cfg, `"workflow"`) || !strings.Contains(cfg, `"draft"`) {
		t.Errorf("workflow 未并入 config: %s", cfg)
	}

	// workflow 非对象（字符串）→ 解析失败 400 且不落库
	w = getRCall(t, h.Create, http.MethodPost, "/api/registry-types", "", sys,
		`{"code":"wfbad","name":"坏工作流","workflow":"bogus"}`)
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "workflow 配置解析失败") {
		t.Errorf("非法 workflow: code=%d body=%s, want 400", w.Code, w.Body.String())
	}
	if n := getRCount(t, handle, `SELECT COUNT(*) FROM registry_types WHERE code = 'wfbad'`); n != 0 {
		t.Error("400 后类型不应落库")
	}

	// 流转角色未定义 → 校验失败 400
	w = getRCall(t, h.Create, http.MethodPost, "/api/registry-types", "", sys,
		`{"code":"wfghost","name":"幽灵角色","workflow":{"states":[
			{"key":"draft","label":"草稿","initial":true}],
			"transitions":[{"from":"draft","to":"draft","roles":["ghost"]}]}}`)
	if w.Code != http.StatusBadRequest {
		t.Errorf("未定义流转角色: code=%d body=%s, want 400", w.Code, w.Body.String())
	}
}

// TestW2RegistryUpdateWorkflowMerge Update 路径：提供部分 workflow 配置
// （仅状态、无流转）合法时合并落库，未提供的字段不回退缺省。
func TestW2RegistryUpdateWorkflowMerge(t *testing.T) {
	handle := newRRegistryDB(t)
	h := newRRegistry(t, handle, newRRegistryManager(t, handle))
	sys := &middleware.User{ID: 1, Role: middleware.RoleSystemAdmin}

	// 类型 1 先带一个三态 workflow
	w := getRCall(t, h.Update, http.MethodPut, "/api/registry-types/{id}", "1", sys,
		`{"name":"类型一","workflow":{"states":[
			{"key":"draft","label":"草稿","initial":true},
			{"key":"done","label":"完成","terminal":true,"locked":true}],
			"transitions":[{"from":"draft","to":"done","roles":["normal"]}]}}`)
	if w.Code != http.StatusOK {
		t.Fatalf("Update 写入 workflow = %d: %s", w.Code, w.Body.String())
	}

	// 部分配置：仅保留初始态（无流转）→ 合法（无记录停留被删状态）→ 200
	w = getRCall(t, h.Update, http.MethodPut, "/api/registry-types/{id}", "1", sys,
		`{"name":"类型一","workflow":{"states":[{"key":"draft","label":"草稿","initial":true}]}}`)
	if w.Code != http.StatusOK {
		t.Fatalf("Update 部分 workflow = %d: %s", w.Code, w.Body.String())
	}
	cfg := getRText(t, handle, `SELECT config FROM registry_types WHERE id = 1`)
	if !strings.Contains(cfg, `"draft"`) || strings.Contains(cfg, `"done"`) {
		t.Errorf("部分 workflow 应整体替换旧配置: %s", cfg)
	}
}

// TestW2RegistryDeleteGuards 删除护栏（与记录计数同事务口径）：
// 有记录的类型 409 且不删除；空类型成功；审计关闭时无审计行。
func TestW2RegistryDeleteGuards(t *testing.T) {
	handle := newRRegistryDB(t)
	h := newRRegistry(t, handle, newRRegistryManager(t, handle))
	sys := &middleware.User{ID: 1, Role: middleware.RoleSystemAdmin}

	// 类型 1 有 1 条记录 → 409「该信息类型下已有信息记录」
	w := getRCall(t, h.Delete, http.MethodDelete, "/api/registry-types/{id}", "1", sys, "")
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "已有信息记录") {
		t.Errorf("有记录类型删除: code=%d body=%s, want 409", w.Code, w.Body.String())
	}
	if n := getRCount(t, handle, `SELECT COUNT(*) FROM registry_types WHERE id = 1`); n != 1 {
		t.Error("409 后类型不应被删除")
	}
	// 类型 4 无记录 → 200
	if w := getRCall(t, h.Delete, http.MethodDelete, "/api/registry-types/{id}", "4", sys, ""); w.Code != http.StatusOK {
		t.Errorf("空类型删除: code=%d body=%s, want 200", w.Code, w.Body.String())
	}
	if n := getRCount(t, handle,
		`SELECT COUNT(*) FROM audit_logs WHERE action = 'registry_type:delete'`); n != 0 {
		t.Error("审计关闭时不应写审计")
	}
}
