package api

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/c1ngular/aiformly/internal/fields"
	"github.com/c1ngular/aiformly/internal/middleware"
)

// newEExtraDB 在标准记录夹具上追加类型 7「附加类型」：
// f20 编号（text，unique_flag=1 并按 text 语义建部分唯一索引）、
// f21 负责人（user 类型）。
func newEExtraDB(t *testing.T) *sql.DB {
	t.Helper()
	handle := newEEntriesDB(t)
	seed := []string{
		`INSERT INTO registry_types (id, code, name, enabled) VALUES (7, 'extra', '附加类型', 1)`,
		`INSERT INTO fields (id, registry_type_id, key, name, field_type, required, unique_flag, config, sort_order, enabled) VALUES
			(20, 7, 'code', '编号', 'text', 0, 1, '{}', 0, 1),
			(21, 7, 'owner', '负责人', 'user', 0, 0, '{}', 1, 1),
			(22, 7, 'owners', '协作人', 'user', 0, 0, '{"multiple":1}', 2, 1)`,
	}
	for _, s := range seed {
		if _, err := handle.Exec(s); err != nil {
			t.Fatalf("预置类型 7: %v: %s", err, s)
		}
	}
	// unique_flag 只存意图，防重由部分唯一索引保证（fields_handler 同款 DDL）
	if _, err := handle.Exec(fields.CreateUniqueIndexSQL(20, "text")); err != nil {
		t.Fatalf("建唯一索引: %v", err)
	}
	return handle
}

// newEExtraCreate 解析 Create 响应（成功时含自增 id）。
func newEExtraCreate(t *testing.T, rec *httptest.ResponseRecorder) newECreateResp {
	t.Helper()
	var resp newECreateResp
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("解析 Create 响应: %v: %s", err, rec.Body.String())
	}
	return resp
}

// TestNewEEntriesUniqueConflict 唯一约束冲突翻译：Create 与 Update 撞唯一值
// 都返回 409 且文案定位到字段名（entryValueErrMsg 的 conflict 分支）。
func TestNewEEntriesUniqueConflict(t *testing.T) {
	handle := newEExtraDB(t)
	h := newEEntries(t, handle)
	u1 := &middleware.User{ID: 1, Role: middleware.RoleNormal}

	// 首条创建成功
	rec := getECreate(t, h, u1, "7", `{"values":{"20":"A"}}`)
	getECheck(t, rec, http.StatusOK, "首条创建")
	first := newEExtraCreate(t, rec)
	if first.ID == 0 {
		t.Fatalf("首条应拿到自增 id: %s", rec.Body.String())
	}

	// Create 撞唯一值 → 409
	rec = getECreate(t, h, u1, "7", `{"values":{"20":"A"}}`)
	if rec.Code != http.StatusConflict {
		t.Fatalf("唯一冲突应 409, got %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "编号") || !strings.Contains(rec.Body.String(), "该值已存在") {
		t.Errorf("409 文案应定位字段并说明冲突: %s", rec.Body.String())
	}

	// 另建一条 B 后把 B 改成 A → Update 同样 409（唯一索引跨记录生效）
	rec = getECreate(t, h, u1, "7", `{"values":{"20":"B"}}`)
	getECheck(t, rec, http.StatusOK, "第二条创建")
	second := newEExtraCreate(t, rec)

	rec = getEUpdate(t, h, u1, strconvFormatInt(second.ID), `{"values":{"20":"A"}}`)
	if rec.Code != http.StatusConflict {
		t.Fatalf("Update 撞唯一值应 409, got %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "该值已存在") {
		t.Errorf("Update 409 文案 = %s", rec.Body.String())
	}

	// 自身原值更新放行（同事务先删后插，不与自身冲突）
	rec = getEUpdate(t, h, u1, strconvFormatInt(first.ID), `{"values":{"20":"A"}}`)
	getECheck(t, rec, http.StatusOK, "自身原值更新")

	// 冲突记录不得落库：B 的编号值应保持为 B
	vals := getEEntryValues(t, handle, second.ID)
	if vals["20"] != "B" {
		t.Errorf("冲突后 B 的编号 = %q, want 保留 B", vals["20"])
	}
}

// TestNewEEntriesUserFieldRef 人员字段引用校验：存在的用户 id 放行、
// 不存在的 id 400（ValidateValueFull usersExist 分支）。
func TestNewEEntriesUserFieldRef(t *testing.T) {
	handle := newEExtraDB(t)
	h := newEEntries(t, handle)
	u1 := &middleware.User{ID: 1, Role: middleware.RoleNormal}

	// 合法：单选一个人员；多选字段（config.multiple=1）逗号分隔多人
	rec := getECreate(t, h, u1, "7", `{"values":{"20":"U1","21":"2","22":"2,1"}}`)
	getECheck(t, rec, http.StatusOK, "人员字段合法引用")
	id := newEExtraCreate(t, rec).ID
	vals := getEEntryValues(t, handle, id)
	if vals["21"] != "2" || vals["22"] != "2,1" {
		t.Errorf("人员字段落库 = %q/%q, want 2/2,1", vals["21"], vals["22"])
	}

	// 非法：不存在的用户 id（单选与多选路径都拦）
	rec = getECreate(t, h, u1, "7", `{"values":{"20":"U2","21":"999"}}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("不存在用户应 400, got %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "不存在的用户") {
		t.Errorf("错误文案 = %s", rec.Body.String())
	}
	rec = getECreate(t, h, u1, "7", `{"values":{"20":"U2","22":"1,888"}}`)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "不存在的用户") {
		t.Errorf("多选含不存在用户应 400: %d %s", rec.Code, rec.Body.String())
	}

	// 单选字段提交多人：格式层拒绝（multiple=0）
	rec = getECreate(t, h, u1, "7", `{"values":{"20":"U2","21":"1,2"}}`)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "只允许选择一个人员") {
		t.Errorf("单选多人应 400: %d %s", rec.Code, rec.Body.String())
	}

	// Update 路径同样校验
	rec = getEUpdate(t, h, u1, strconvFormatInt(id), `{"values":{"20":"U1","21":"888"}}`)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "不存在的用户") {
		t.Errorf("Update 非法用户应 400: %d %s", rec.Code, rec.Body.String())
	}
}
