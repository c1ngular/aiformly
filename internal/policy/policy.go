// Package policy 统一授权判定收口。
//
// 背景：权限判定原先散落在各 handler 内各自实现（列表页、搜索、我的填报、
// 概览统计、附件下载各写一份「类型可见性」逻辑），口径逐渐漂移并最终产生
// 缺口——附件下载完全没有作用域校验，概览统计三个接口零校验。
//
// 本包提供唯一实现，handler 只调用这里：
//   - 作用域解析统一经 EntryScopeForType / VisibleTypes；
//   - 类型生命周期统一在此收口：停用（enabled=0）只禁 create，历史仍可读可改可导出；
//     归档（archived=1）历史只读（create/update/delete 与工作流流转一律拒绝）；
//   - 附件访问统一为「上传者本人 OR 存在可见的引用记录」。
package policy

import (
	"database/sql"
	"fmt"
	"strings"

	"github.com/c1ngular/aiformly/internal/fields"
	"github.com/c1ngular/aiformly/internal/permissions"
)

// Policy 授权判定器：矩阵（内存快照）+ 类型覆盖（数据库）。
type Policy struct {
	handle *sql.DB
	pm     *permissions.Manager
}

// New 创建判定器。handle 用于读取类型配置与附件引用关系。
func New(handle *sql.DB, pm *permissions.Manager) *Policy {
	return &Policy{handle: handle, pm: pm}
}

// Scope 可见类型集合：AllTypes 全量可见，OwnTypes 仅本人可见，deny 不入列。
type Scope struct {
	AllTypes []int64
	OwnTypes []int64
	UserID   int64
}

// VisibleTypes 按当前角色解析所有类型的 view 作用域。
//
// 不按 enabled 过滤：停用与归档类型的历史数据仍可检索与导出（见
// EntryScopeForType 的生命周期说明）。菜单是否展示由类型列表接口另行决定，
// 两者是不同问题——「能不能在菜单里看到」不等于「能不能查到历史记录」。
func (p *Policy) VisibleTypes(role string, userID int64) (Scope, error) {
	s := Scope{UserID: userID}
	rows, err := p.handle.Query(
		`SELECT id, COALESCE(NULLIF(config, ''), '{}') FROM registry_types`)
	if err != nil {
		return s, fmt.Errorf("读取信息类型: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var cfg string
		if err := rows.Scan(&id, &cfg); err != nil {
			return s, fmt.Errorf("读取信息类型: %w", err)
		}
		switch p.pm.EntryScope(role, permissions.ParseTypeConfig(cfg), "view") {
		case permissions.ValueAll:
			s.AllTypes = append(s.AllTypes, id)
		case permissions.ValueOwn:
			s.OwnTypes = append(s.OwnTypes, id)
		}
	}
	if err := rows.Err(); err != nil {
		return s, fmt.Errorf("读取信息类型: %w", err)
	}
	return s, nil
}

// EntryScopeForType 指定类型上某动作的生效作用域（类型级覆盖 > 模块矩阵 > 地板）。
//
// 生命周期收口（systemadmin 为代码地板，不受限制）：
//
//	停用（enabled=0）：不再接受新填报；历史数据仍可读、可改、可导出。
//	归档（archived=1）：历史数据只读——可查询、可导出，不可新增/修改/删除。
//
// 两个标志分开是因为原先单一 enabled 同时表示「不再接受新填报」与「隐藏全部
// 历史数据」，而「停用但仍要查/导出历史」是常见运维需求。类型列表接口负责
// 菜单可见性（停用/归档类型不进菜单），本函数负责数据面。
//
// 类型不存在返回 deny。调用方据此决定 403（deny）或是否追加 created_by（own）。
func (p *Policy) EntryScopeForType(role string, typeID int64, action string) (string, error) {
	var cfg string
	var enabled, archived int
	err := p.handle.QueryRow(
		`SELECT COALESCE(NULLIF(config, ''), '{}'), enabled, archived FROM registry_types WHERE id = ?`,
		typeID).Scan(&cfg, &enabled, &archived)
	if err == sql.ErrNoRows {
		return permissions.ValueDeny, nil
	}
	if err != nil {
		return permissions.ValueDeny, fmt.Errorf("读取信息类型: %w", err)
	}
	if role != permissions.RoleSystemAdmin {
		if enabled != 1 && action == "create" {
			return permissions.ValueDeny, nil
		}
		if archived != 0 {
			switch action {
			case "create", "update", "delete":
				return permissions.ValueDeny, nil
			}
		}
	}
	return p.pm.EntryScope(role, permissions.ParseTypeConfig(cfg), action), nil
}

// CanViewType 该类型对角色是否至少 own 可见（deny / 不存在 → false）。
// 停用与归档类型的历史数据可读，故不因生命周期而 deny。
func (p *Policy) CanViewType(role string, typeID int64) (bool, error) {
	scope, err := p.EntryScopeForType(role, typeID, "view")
	if err != nil {
		return false, err
	}
	return scope != permissions.ValueDeny, nil
}

// IsArchived 类型是否已归档（历史数据只读）。
//
// 供「不在 entries 动作域内」的写操作判断生命周期——最典型的是工作流流转：
// 流转会改写记录状态，属写操作，归档类型必须拒绝。但**不能**用
// `EntryScopeForType(role, id, "update") == deny` 当代理：那会把
// 「归档」与「该角色本来就没有编辑权」混为一谈，导致 update=deny 的
// 自定义角色（如审核员：能流转、不能编辑）被误判成归档而无法流转——
// 正是自定义角色要表达的核心场景。
func (p *Policy) IsArchived(typeID int64) (bool, error) {
	var archived int
	err := p.handle.QueryRow(
		`SELECT archived FROM registry_types WHERE id = ?`, typeID).Scan(&archived)
	if err == sql.ErrNoRows {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("读取信息类型: %w", err)
	}
	return archived != 0, nil
}

// CanAccessUpload 附件访问判定。
//
// 放行条件（满足其一）：
//  1. 当前用户是该附件的上传者——填报流程是「先上传再保存记录」，
//     上传后必须能预览/回显，否则表单不可用；
//  2. 存在引用该附件的记录，且其中至少一条对当前用户可见。
//
// 附件 id 为自增整数，无此校验时任意登录用户可枚举下载他人记录、
// 乃至 view=deny 类型的附件（uploaded_by 为 NULL 时仅靠条件 2 收口）。
func (p *Policy) CanAccessUpload(userID int64, role string, uploadID int64) (bool, error) {
	var uploadedBy sql.NullInt64
	err := p.handle.QueryRow(`SELECT uploaded_by FROM uploads WHERE id = ?`, uploadID).Scan(&uploadedBy)
	if err == sql.ErrNoRows {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("读取附件记录: %w", err)
	}
	if uploadedBy.Valid && uploadedBy.Int64 == userID {
		return true, nil
	}

	inClause, typeArgs := UploadFieldTypes()
	if inClause == "" {
		return false, nil
	}
	// 填报值里只存 upload id（多文件为逗号分隔），用 instr 做整值匹配，
	// 避免 "12" 误命中 "123"。
	args := append(append([]any{}, typeArgs...), uploadID)
	rows, err := p.handle.Query(`
		SELECT DISTINCT e.registry_type_id, e.created_by
		FROM entry_values ev
		JOIN entries e ON e.id = ev.entry_id
		JOIN fields f ON f.id = ev.field_id
		WHERE f.field_type IN (`+inClause+`)
		  AND instr(',' || ev.value || ',', ',' || ? || ',') > 0`, args...)
	if err != nil {
		return false, fmt.Errorf("查询附件引用: %w", err)
	}
	// 必须先收齐引用关系并关闭行集，再逐个解析作用域：迭代 rows 期间
	// 嵌套查询会占用连接池的另一条连接——modernc 的 ":memory:" 每连接是
	// 独立库（表现为 no such table），生产文件库则白占连接并可能死锁。
	type ref struct{ typeID, createdBy int64 }
	var refs []ref
	for rows.Next() {
		var r ref
		if err := rows.Scan(&r.typeID, &r.createdBy); err != nil {
			rows.Close()
			return false, fmt.Errorf("查询附件引用: %w", err)
		}
		refs = append(refs, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return false, fmt.Errorf("查询附件引用: %w", err)
	}
	rows.Close()

	for _, r := range refs {
		scope, err := p.EntryScopeForType(role, r.typeID, "view")
		if err != nil {
			return false, err
		}
		switch scope {
		case permissions.ValueAll:
			return true, nil
		case permissions.ValueOwn:
			if r.createdBy == userID {
				return true, nil
			}
		}
	}
	return false, nil
}

// UploadFieldTypes 上传类字段类型码的 SQL IN 片段与参数。
// 与字段注册表同源（UploadKind 非空即上传类），避免把 user 等
// 同样以逗号分隔数字的字段值误认成 upload id。
// 返回空片段表示注册表里没有上传类字段（调用方须按不可达处理）。
func UploadFieldTypes() (string, []any) {
	var codes []string
	for _, def := range fields.Catalog() {
		if def.UploadKind() != "" {
			codes = append(codes, def.Code)
		}
	}
	if len(codes) == 0 {
		return "", nil
	}
	args := make([]any, len(codes))
	for i, c := range codes {
		args[i] = c
	}
	return strings.TrimSuffix(strings.Repeat("?,", len(codes)), ","), args
}
