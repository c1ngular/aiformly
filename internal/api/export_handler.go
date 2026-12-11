package api

import (
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/xuri/excelize/v2"

	"github.com/c1ngular/aiformly/internal/fields"
	"github.com/c1ngular/aiformly/internal/permissions"
	"github.com/c1ngular/aiformly/internal/search"
)

// 导出记录数上限：防止无限制的全量导出拖垮内存。
const exportMaxRows = 10000

// excelSafe 中和 Excel 公式注入：以 = + - @ 或制表/回车开头的文本在 Excel/WPS
// 里会被当成公式求值——导出文件常被转发、打开，等于把填报内容变成可执行内容
// （如 =HYPERLINK 钓鱼、=1+1 之外的 DDE/命令执行）。前置单引号使其按纯文本处理。
// 数值走数值分支，不受影响。
func excelSafe(s string) string {
	if s == "" {
		return s
	}
	switch s[0] {
	case '=', '+', '-', '@', '\t', '\r':
		return "'" + s
	}
	return s
}

// Export 信息记录 Excel 导出 + 批量删除。
// 导出：POST /api/registry-types/{id}/entries/export（登录即可，与查看同权限）
//
//	body: {"mode":"selected"|"filtered","ids":[...],"fields":[...],
//	       "include_id":true,"include_created":true,"include_updated":true,
//	       "filename":"xx"}
//
// 批量删除：POST /api/registry-types/{id}/entries/batch-delete（登录，
//
//	管理员可删任意；普通用户仅限本人创建的记录，含他人记录整批拒绝）
type Export struct {
	entries *Entries
}

func NewExport(entries *Entries) *Export {
	return &Export{entries: entries}
}

type exportRequest struct {
	Mode           string  `json:"mode"`            // selected / filtered
	IDs            []int64 `json:"ids"`             // selected 模式的记录 ID
	Fields         []int64 `json:"fields"`          // 要导出的字段 ID（空 = 全部字段）
	IncludeID      bool    `json:"include_id"`      // 首列「序号」（记录 ID，可回溯详情）
	IncludeCreated bool    `json:"include_created"` // 提交人/提交时间
	IncludeUpdated bool    `json:"include_updated"` // 更新人/更新时间
	Filename       string  `json:"filename"`
}

// Export POST /api/registry-types/{id}/entries/export
func (h *Export) Handler(w http.ResponseWriter, r *http.Request) {
	typeID, err := pathID(r)
	if err != nil {
		Error(w, http.StatusBadRequest, "无效的信息类型 ID")
		return
	}
	var typeName string
	if err := h.entries.handle.QueryRow(
		`SELECT name FROM registry_types WHERE id = ?`, typeID).Scan(&typeName); err == sql.ErrNoRows {
		Error(w, http.StatusNotFound, "信息类型不存在")
		return
	} else if err != nil {
		Error(w, http.StatusInternalServerError, "读取信息类型失败")
		return
	}

	var body exportRequest
	if err := Decode(r, &body); err != nil {
		Error(w, http.StatusBadRequest, err.Error())
		return
	}
	body.Mode = strings.TrimSpace(body.Mode)
	if body.Mode != "selected" && body.Mode != "filtered" {
		Error(w, http.StatusBadRequest, "无效的导出模式")
		return
	}

	// 查看作用域与 List/Get/EntryDoc 同口径：deny 直接 403，own 仅导出本人
	// 创建的记录。只校验导出动作会让「类型级 view=deny + 矩阵 export=allow」
	// 的类型泄漏不可见类型的全部记录，与「导出与查看同权限」矛盾。
	viewScope := h.entries.viewScope(r, typeID)
	if viewScope == permissions.ValueDeny {
		Error(w, http.StatusForbidden, "没有查看该类型信息数据的权限")
		return
	}
	// 导出权限：矩阵 entries.export 允许且类型级未覆盖 deny
	if h.entries.entryScope(r, typeID, "export") == permissions.ValueDeny {
		Error(w, http.StatusForbidden, "没有导出该类型信息数据的权限")
		return
	}
	// 目标记录 ID 集合（own 查看作用域下仅能导出本人创建的记录，与查看同口径）
	scopedOwn := viewScope == permissions.ValueOwn
	var ids []int64
	switch body.Mode {
	case "selected":
		if len(body.IDs) == 0 {
			Error(w, http.StatusBadRequest, "请先勾选要导出的记录")
			return
		}
		if len(body.IDs) > exportMaxRows {
			Error(w, http.StatusBadRequest, "勾选数量超过上限")
			return
		}
		ids, err = h.filterIDsInType(r, typeID, body.IDs)
		if err != nil {
			Error(w, http.StatusInternalServerError, "读取导出记录失败")
			return
		}
		if scopedOwn {
			ids, err = h.filterIDsOwned(ids, currentUser(r).ID)
			if err != nil {
				Error(w, http.StatusInternalServerError, "读取导出记录失败")
				return
			}
		}
		if len(ids) == 0 {
			Error(w, http.StatusBadRequest, "勾选的记录不存在或不属于该类型")
			return
		}
	case "filtered":
		ids, err = h.idsByFilter(r, typeID, scopedOwn, currentUser(r).ID)
		if err != nil {
			// 筛选参数无效（无效 created_by / f_* 字段等）与 List 同口径映射
			// 400 并透出原因；其余（数据库故障等）仍按 500。
			var fpe filterParamError
			if errors.As(err, &fpe) {
				Error(w, http.StatusBadRequest, fpe.Error())
				return
			}
			Error(w, http.StatusInternalServerError, "查询导出记录失败")
			return
		}
		if len(ids) == 0 {
			Error(w, http.StatusBadRequest, "当前筛选条件下没有可导出的记录")
			return
		}
	}

	// 导出字段列（按 sort_order）
	allFields, err := h.entries.loadEnabledFields(typeID)
	if err != nil {
		Error(w, http.StatusInternalServerError, "读取字段定义失败")
		return
	}
	if len(allFields) == 0 {
		Error(w, http.StatusBadRequest, "该类型没有启用的字段，无法导出")
		return
	}
	exportFields := briefFields(allFields)
	if len(body.Fields) > 0 {
		wanted := map[int64]bool{}
		for _, id := range body.Fields {
			wanted[id] = true
		}
		exportFields = slices.DeleteFunc(exportFields,
			func(f fieldBrief) bool { return !wanted[f.ID] })
		if len(exportFields) == 0 {
			Error(w, http.StatusBadRequest, "请至少选择一个要导出的字段")
			return
		}
	}

	// 拉取记录与字段值
	values, err := h.valuesOf(ids)
	if err != nil {
		Error(w, http.StatusInternalServerError, "读取字段值失败")
		return
	}
	creatorNames, createdAts, updaterNames, updatedAts, err := h.entryMeta(ids)
	if err != nil {
		Error(w, http.StatusInternalServerError, "读取记录信息失败")
		return
	}

	// 按记录 id 升序输出，保证多次导出结果稳定
	slices.Sort(ids)

	// 选项/人员/上传类字段的 id → 显示文本映射
	labeler, err := h.newLabeler(exportFields)
	if err != nil {
		Error(w, http.StatusInternalServerError, "准备导出数据失败")
		return
	}
	// 工作流状态列：类型启用 workflow 时自动附加「状态」（label 展示名）
	wf := h.entries.typeWorkflow(typeID)
	states := map[int64]string{}
	if wf != nil {
		if err := h.statesOf(ids, states); err != nil {
			Error(w, http.StatusInternalServerError, "读取记录状态失败")
			return
		}
	}

	// ---------- 生成 xlsx ----------
	f := excelize.NewFile()
	sheet := f.GetSheetName(0)

	headers := make([]string, 0, len(exportFields)+6)
	if body.IncludeID {
		headers = append(headers, "序号")
	}
	for _, f := range exportFields {
		headers = append(headers, f.Name)
	}
	if wf != nil {
		headers = append(headers, "状态")
	}
	if body.IncludeCreated {
		headers = append(headers, "提交人", "提交时间")
	}
	if body.IncludeUpdated {
		headers = append(headers, "更新人", "更新时间")
	}
	// 表头（字段名由管理员录入）同样过公式注入防护
	for i := range headers {
		headers[i] = excelSafe(headers[i])
	}
	if err := f.SetSheetRow(sheet, "A1", &headers); err != nil {
		Error(w, http.StatusInternalServerError, "生成表格失败")
		return
	}
	bold, _ := f.NewStyle(&excelize.Style{Font: &excelize.Font{Bold: true}})
	if endCol, err := excelize.CoordinatesToCellName(len(headers), 1); err == nil {
		_ = f.SetCellStyle(sheet, "A1", endCol, bold)
	}

	var plainText = regexp.MustCompile(`<[^>]*>`)
	// 导出呈现基准 URL：绝对地址（Excel 超链接在异机打开时仍可解析）
	scheme := "http"
	if r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
		scheme = "https"
	}
	baseURL := scheme + "://" + r.Host
	// 链接字体样式（蓝色下划线，缓存一次）
	linkStyle, _ := f.NewStyle(&excelize.Style{
		Font: &excelize.Font{Color: "#0052d9", Underline: "single"},
	})
	// 色块填充样式按颜色缓存（excelize 样式为全簿共享资源）
	fillStyles := map[string]int{}
	// 序号列占首列时，字段与系统列整体右移 1 列
	sysCol := 0
	if body.IncludeID {
		sysCol = 1
	}
	for row, id := range ids {
		vals := values[id]
		if body.IncludeID {
			cell, _ := excelize.CoordinatesToCellName(1, row+2)
			_ = f.SetCellValue(sheet, cell, id)
		}
		for col, fd := range exportFields {
			cell, _ := excelize.CoordinatesToCellName(col+1+sysCol, row+2)
			display := labeler.display(fd, vals[fd.Key])
			switch {
			case fd.FieldType == "number" && display != "":
				if n, err := strconv.ParseFloat(display, 64); err == nil {
					_ = f.SetCellValue(sheet, cell, n)
				} else {
					_ = f.SetCellValue(sheet, cell, excelSafe(display))
				}
			case fd.FieldType == "richtext":
				text := plainText.ReplaceAllString(display, " ")
				_ = f.SetCellValue(sheet, cell, excelSafe(strings.Join(strings.Fields(text), " ")))
			default:
				_ = f.SetCellValue(sheet, cell, excelSafe(display))
			}
			// 导出呈现选项（export_style）：超链接 / 色块填充
			switch {
			case fd.FieldType == "url" && fd.exportStyle() == "hyperlink" && isHTTPURL(display):
				_ = f.SetCellHyperLink(sheet, cell, display, "External")
				_ = f.SetCellStyle(sheet, cell, cell, linkStyle)
			case fd.Storage == "file" && fd.exportStyle() == "link":
				// 单值单元格才可点击（多值一个链接指向不明，保持纯文件名）
				if raw := vals[fd.Key]; raw != "" && !strings.Contains(raw, ",") {
					uploadID := strings.TrimSpace(raw)
					_ = f.SetCellHyperLink(sheet, cell,
						baseURL+"/api/uploads/"+uploadID+"/content", "External")
					_ = f.SetCellStyle(sheet, cell, cell, linkStyle)
				}
			case fd.FieldType == "color" && fd.exportStyle() == "fill" && isHexColor(display):
				styleID, ok := fillStyles[display]
				if !ok {
					styleID, _ = f.NewStyle(&excelize.Style{
						Fill: excelize.Fill{Type: "pattern", Pattern: 1, Color: []string{strings.TrimPrefix(display, "#")}},
					})
					fillStyles[display] = styleID
				}
				_ = f.SetCellStyle(sheet, cell, cell, styleID)
			}
		}
		col := sysCol + len(exportFields)
		if wf != nil {
			c1, _ := excelize.CoordinatesToCellName(col+1, row+2)
			_ = f.SetCellValue(sheet, c1, excelSafe(wf.Label(states[id])))
			col++
		}
		if body.IncludeCreated {
			c1, _ := excelize.CoordinatesToCellName(col+1, row+2)
			c2, _ := excelize.CoordinatesToCellName(col+2, row+2)
			_ = f.SetCellValue(sheet, c1, excelSafe(creatorNames[id]))
			_ = f.SetCellValue(sheet, c2, excelSafe(createdAts[id]))
			col += 2
		}
		if body.IncludeUpdated {
			c1, _ := excelize.CoordinatesToCellName(col+1, row+2)
			c2, _ := excelize.CoordinatesToCellName(col+2, row+2)
			_ = f.SetCellValue(sheet, c1, excelSafe(updaterNames[id]))
			_ = f.SetCellValue(sheet, c2, excelSafe(updatedAts[id]))
		}
	}
	// 列宽：字段名按 8 + 表头 rune 宽度估算，避免内容挤压
	for col := range headers {
		width := 8.0 + float64(len([]rune(headers[col])))
		colName, _ := excelize.CoordinatesToCellName(col+1, 1)
		_ = f.SetColWidth(sheet, colName, colName, width)
	}
	_ = f.SetPanes(sheet, &excelize.Panes{Freeze: true, Split: false,
		XSplit: 0, YSplit: 1, TopLeftCell: "A2", ActivePane: "bottomLeft"})

	buf, err := f.WriteToBuffer()
	if err != nil {
		Error(w, http.StatusInternalServerError, "生成表格失败")
		return
	}

	filename := exportFilename(body.Filename,
		typeName+"_"+time.Now().Format("2006-01-02_15-04-05")+".xlsx", ".xlsx")
	w.Header().Set("Content-Type",
		"application/vnd.openxmlformats-officedocument.spreadsheetml.sheet")
	w.Header().Set("Content-Disposition",
		fmt.Sprintf(`attachment; filename="export.xlsx"; filename*=UTF-8''%s`,
			url.PathEscape(filename)))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(buf.Bytes())
}

// BatchDelete POST /api/registry-types/{id}/entries/batch-delete
// body: {"ids":[...]}。管理员可删任意；普通用户仅限本人记录（整批校验）。
func (h *Export) BatchDelete(w http.ResponseWriter, r *http.Request) {
	typeID, err := pathID(r)
	if err != nil {
		Error(w, http.StatusBadRequest, "无效的信息类型 ID")
		return
	}
	var body struct {
		IDs []int64 `json:"ids"`
	}
	if err := Decode(r, &body); err != nil {
		Error(w, http.StatusBadRequest, err.Error())
		return
	}
	if len(body.IDs) == 0 {
		Error(w, http.StatusBadRequest, "请先勾选要删除的记录")
		return
	}
	if len(body.IDs) > 500 {
		Error(w, http.StatusBadRequest, "单次最多删除 500 条")
		return
	}

	u := currentUser(r)
	// 重复 id 保序去重：filterIDsInType 会对入参去重，这里先收敛请求里的
	// 重复 id，避免误报「存在无效记录」，并保证 deleted 计数等于实际删除数
	body.IDs = dedupeInt64(body.IDs)
	// 校验：记录存在、属于该类型
	valid, err := h.filterIDsInType(r, typeID, body.IDs)
	if err != nil {
		Error(w, http.StatusInternalServerError, "读取记录失败")
		return
	}
	if len(valid) != len(body.IDs) {
		Error(w, http.StatusBadRequest, "存在无效或已删除的记录，请刷新后重试")
		return
	}
	// 删除作用域：deny 403；own 要求全部为本人创建；all 放行
	switch h.entries.entryScope(r, typeID, "delete") {
	case permissions.ValueDeny:
		Error(w, http.StatusForbidden, "没有删除该类型信息数据的权限")
		return
	case permissions.ValueOwn:
		// 校验：记录存在、属于该类型；own 作用域必须全部为本人创建
		owners, err := h.ownersOf(valid)
		if err != nil {
			Error(w, http.StatusInternalServerError, "读取记录失败")
			return
		}
		for _, owner := range owners {
			if owner != u.ID {
				Error(w, http.StatusForbidden, "只能删除自己创建的记录")
				return
			}
		}
	}

	// locked 状态的记录不可删除（systemadmin 地板不受限，与单条删除同口径）
	if !u.IsSystemAdmin() {
		if wf := h.entries.typeWorkflow(typeID); wf != nil {
			states := map[int64]string{}
			if err := h.statesOf(valid, states); err != nil {
				Error(w, http.StatusInternalServerError, "读取记录状态失败")
				return
			}
			for _, id := range valid {
				if st := wf.State(states[id]); st != nil && st.Locked {
					Error(w, http.StatusForbidden,
						fmt.Sprintf("存在锁定状态的记录「%s」，无法删除", st.Label))
					return
				}
			}
		}
	}

	// 删除前收集各记录引用的附件 id，删除后清理不再被引用的孤儿上传
	uploadIDs, err := entryUploadIDs(h.entries.handle, valid)
	if err != nil {
		Error(w, http.StatusInternalServerError, "读取信息附件失败")
		return
	}

	tx, err := h.entries.handle.Begin()
	if err != nil {
		Error(w, http.StatusInternalServerError, "删除失败")
		return
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()
	// 附件引用行与记录同事务清理（迁移 0029；生产另有外键级联兜底，
	// 显式删除让行为不依赖 foreign_keys 开关）
	ph := strings.TrimSuffix(strings.Repeat("?,", len(valid)), ",")
	args := make([]any, len(valid))
	for i, id := range valid {
		args[i] = id
	}
	if _, err := tx.Exec(
		`DELETE FROM entry_upload_refs WHERE entry_id IN (`+ph+`)`, args...); err != nil {
		Error(w, http.StatusInternalServerError, "删除失败")
		return
	}
	for _, id := range valid {
		if _, err := tx.Exec(`DELETE FROM entries WHERE id = ?`, id); err != nil {
			Error(w, http.StatusInternalServerError, "删除失败")
			return
		}
	}
	// 索引行删除与删除同事务（FTS 虚拟表不参与外键级联，docs/search_design.md §4）
	if err := search.RemoveEntries(tx, valid); err != nil {
		Error(w, http.StatusInternalServerError, "删除失败")
		return
	}
	if err := tx.Commit(); err != nil {
		Error(w, http.StatusInternalServerError, "删除失败")
		return
	}
	committed = true
	purgeUploads(h.entries.handle, h.entries.cfg.Security.Upload.Dir, uploadIDs)

	if h.entries.cfg.Audit.Enabled && h.entries.cfg.Audit.RecordDataChanges {
		for _, id := range valid {
			WriteAudit(h.entries.handle, u.ID, u.Username, "entry:delete", "entry",
				strconvFormatInt(id), "", clientIP(r), r.UserAgent())
		}
	}
	JSON(w, http.StatusOK, map[string]any{"status": "ok", "deleted": len(valid)})
}

// ---------- 内部辅助 ----------

// idsByFilter 按查询串筛选条件取全量记录 ID（无分页），带上限保护。
// scopedOwn 为 true 时仅取创建人为 ownerID 的记录（普通用户导出范围）。
func (h *Export) idsByFilter(r *http.Request, typeID int64, scopedOwn bool, ownerID int64) ([]int64, error) {
	scope := permissions.ValueAll
	if scopedOwn {
		scope = permissions.ValueOwn
	}
	whereSQL, args, err := h.entries.entryFilterQuery(r, typeID, scope)
	if err != nil {
		// 筛选参数无效属用户可修正错误，标记后由调用方与 List 同口径映射 400
		return nil, filterParamError{err}
	}
	// 与列表同口径的排序（sort/order 白名单），使导出行序与列表视图一致
	sortJoin, sortOrder, sortArgs, err := h.entries.entrySortClause(r, typeID)
	if err != nil {
		return nil, err
	}
	ownerCond := ""
	if scopedOwn {
		ownerCond = " AND e.created_by = ?"
		args = append(args, ownerID)
	}
	// 与 entrySelect 同形补 users JOIN（cu）：sort=created_by 按 cu.display_name 排序
	fullArgs := append(slices.Clone(sortArgs), args...)
	rows, err := h.entries.handle.Query(`
		SELECT e.id FROM entries e
		JOIN users cu ON cu.id = e.created_by `+sortJoin+` `+whereSQL+ownerCond+` `+sortOrder+`
		LIMIT `+strconv.Itoa(exportMaxRows+1), fullArgs...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	ids := []int64{}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(ids) > exportMaxRows {
		return nil, fmt.Errorf("记录数超过导出上限 %d 条，请缩小筛选范围", exportMaxRows)
	}
	return ids, nil
}

// filterParamError 筛选参数无效（用户可修正）错误标记：导出链路据此与
// List 同口径映射 400，其余错误仍按 500。
type filterParamError struct{ err error }

func (e filterParamError) Error() string { return e.err.Error() }
func (e filterParamError) Unwrap() error { return e.err }

// dedupeInt64 保序去重（重复 id 只保留首次出现）。
func dedupeInt64(ids []int64) []int64 {
	seen := make(map[int64]bool, len(ids))
	out := make([]int64, 0, len(ids))
	for _, id := range ids {
		if !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	return out
}

// filterIDsInType 过滤出属于指定类型的现存记录 ID（保持入参顺序，重复 id 去重）。
func (h *Export) filterIDsInType(r *http.Request, typeID int64, ids []int64) ([]int64, error) {
	ids = dedupeInt64(ids) // 去重：重复 id 只导出/删除一次，deleted 计数不虚高
	if len(ids) == 0 {
		return nil, nil
	}
	ph := strings.Repeat("?,", len(ids))
	args := make([]any, 0, len(ids)+1)
	args = append(args, typeID)
	for _, id := range ids {
		args = append(args, id)
	}
	rows, err := h.entries.handle.Query(`
		SELECT id FROM entries
		WHERE registry_type_id = ? AND id IN (`+ph[:len(ph)-1]+`)`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	exist := map[int64]bool{}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		exist[id] = true
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := make([]int64, 0, len(ids))
	for _, id := range ids {
		if exist[id] {
			out = append(out, id)
		}
	}
	return out, nil
}

// filterIDsOwned 过滤出创建人为 ownerID 的记录 ID（保持入参顺序）。
func (h *Export) filterIDsOwned(ids []int64, ownerID int64) ([]int64, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	ph := strings.Repeat("?,", len(ids))
	args := make([]any, 0, len(ids)+1)
	args = append(args, ownerID)
	for _, id := range ids {
		args = append(args, id)
	}
	rows, err := h.entries.handle.Query(`
		SELECT id FROM entries
		WHERE created_by = ? AND id IN (`+ph[:len(ph)-1]+`)`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	own := map[int64]bool{}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		own[id] = true
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := make([]int64, 0, len(ids))
	for _, id := range ids {
		if own[id] {
			out = append(out, id)
		}
	}
	return out, nil
}

// statesOf 批量取记录状态 key → entryID 映射（导出「状态」列用）。
func (h *Export) statesOf(ids []int64, out map[int64]string) error {
	if len(ids) == 0 {
		return nil
	}
	ph := strings.Repeat("?,", len(ids))
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	rows, err := h.entries.handle.Query(
		`SELECT id, state FROM entries WHERE id IN (`+ph[:len(ph)-1]+`)`, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var state string
		if err := rows.Scan(&id, &state); err != nil {
			return err
		}
		out[id] = state
	}
	return rows.Err()
}

// ownersOf 批量取记录创建者（去重）。
func (h *Export) ownersOf(ids []int64) ([]int64, error) {
	ph := strings.Repeat("?,", len(ids))
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	rows, err := h.entries.handle.Query(
		`SELECT DISTINCT created_by FROM entries WHERE id IN (`+ph[:len(ph)-1]+`)`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []int64{}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// valuesOf 批量取字段值，返回 entryID → {字段key: 值}。
func (h *Export) valuesOf(ids []int64) (map[int64]map[string]string, error) {
	out := map[int64]map[string]string{}
	if len(ids) == 0 {
		return out, nil
	}
	ph := strings.Repeat("?,", len(ids))
	args := make([]any, 0, len(ids)+1)
	for _, id := range ids {
		args = append(args, id)
	}
	rows, err := h.entries.handle.Query(`
		SELECT v.entry_id, f.key, v.value
		FROM entry_values v JOIN fields f ON f.id = v.field_id
		WHERE v.entry_id IN (`+ph[:len(ph)-1]+`)`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var entryID int64
		var key, value string
		if err := rows.Scan(&entryID, &key, &value); err != nil {
			return nil, err
		}
		if out[entryID] == nil {
			out[entryID] = map[string]string{}
		}
		out[entryID][key] = value
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// entryMeta 批量取提交/更新人与对应时间（updated_by 始终有值，与详情口径一致）。
func (h *Export) entryMeta(ids []int64) (map[int64]string, map[int64]string, map[int64]string, map[int64]string, error) {
	names, times := map[int64]string{}, map[int64]string{}
	unames, utimes := map[int64]string{}, map[int64]string{}
	if len(ids) == 0 {
		return names, times, unames, utimes, nil
	}
	ph := strings.Repeat("?,", len(ids))
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	rows, err := h.entries.handle.Query(`
		SELECT e.id, cu.display_name, e.created_at, uu.display_name, e.updated_at
		FROM entries e
		JOIN users cu ON cu.id = e.created_by
		JOIN users uu ON uu.id = e.updated_by
		WHERE e.id IN (`+ph[:len(ph)-1]+`)`, args...)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var cName, cAt, uName, uAt string
		if err := rows.Scan(&id, &cName, &cAt, &uName, &uAt); err != nil {
			return nil, nil, nil, nil, err
		}
		names[id] = cName
		times[id] = cAt
		unames[id] = uName
		utimes[id] = uAt
	}
	return names, times, unames, utimes, rows.Err()
}

// newLabeler 预加载选项/人员/上传文件的 id → 显示文本映射。
func (h *Export) newLabeler(exportFields []fieldBrief) (*labeler, error) {
	l := &labeler{
		options: map[string]map[string]string{},
		users:   map[string]string{},
		uploads: map[string]string{},
	}
	needOptionSets := map[int64]bool{}
	for _, f := range exportFields {
		if f.OptionSetID.Valid {
			needOptionSets[f.OptionSetID.Int64] = true
		}
	}
	// 选项 label（含停用项，历史数据仍可展示）
	for setID := range needOptionSets {
		rows, err := h.entries.handle.Query(
			`SELECT value, label FROM options WHERE option_set_id = ?`, setID)
		if err != nil {
			return nil, err
		}
		m := map[string]string{}
		for rows.Next() {
			var val, lab string
			if err := rows.Scan(&val, &lab); err == nil {
				m[val] = lab
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
		l.options[strconvFormatInt(setID)] = m
	}
	// 人员 display_name（全量用户量级很小）
	urows, err := h.entries.handle.Query(
		`SELECT id, COALESCE(NULLIF(display_name, ''), username) FROM users`)
	if err != nil {
		return nil, err
	}
	for urows.Next() {
		var id int64
		var name string
		if err := urows.Scan(&id, &name); err == nil {
			l.users[strconvFormatInt(id)] = name
		}
	}
	urows.Close()
	if err := urows.Err(); err != nil {
		return nil, err
	}
	// 上传文件 original_name（仅被引用的 id）
	u2rows, err := h.entries.handle.Query(`SELECT id, original_name FROM uploads`)
	if err != nil {
		return nil, err
	}
	for u2rows.Next() {
		var id int64
		var name string
		if err := u2rows.Scan(&id, &name); err == nil {
			l.uploads[strconvFormatInt(id)] = name
		}
	}
	u2rows.Close()
	return l, u2rows.Err()
}

// labeler 字段值 → Excel 单元格文本。
type labeler struct {
	options map[string]map[string]string // optionSetID → value → label
	users   map[string]string            // userID → display_name
	uploads map[string]string            // uploadID → original_name
}

func (l *labeler) display(fd fieldBrief, raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	// 多值：value 为逗号分隔 id/选项值
	switch {
	case fd.FieldType == "user":
		return l.mapJoin(raw, l.users)
	case fd.Storage == "file":
		return l.mapJoin(raw, l.uploads)
	case fd.NeedsOptionSet && fd.OptionSetID.Valid:
		return l.mapJoin(raw, l.options[strconvFormatInt(fd.OptionSetID.Int64)])
	case fd.FieldType == "switch":
		if raw == "1" {
			return "是"
		}
		return "否"
	case fd.FieldType == "daterange" || fd.FieldType == "timerange":
		if parts := strings.Split(raw, ","); len(parts) == 2 {
			return parts[0] + " ~ " + parts[1]
		}
		return raw
	default:
		return raw
	}
}

func (l *labeler) mapJoin(raw string, mapping map[string]string) string {
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if label, ok := mapping[p]; ok && label != "" {
			out = append(out, label)
		} else {
			out = append(out, p) // 引用已失效时保留原值
		}
	}
	return strings.Join(out, "、")
}

// isHTTPURL 仅放行 http/https 绝对地址（超链接目标防 javascript: 等注入）。
func isHTTPURL(s string) bool {
	return httpURLRE.MatchString(s)
}

// isHexColor 严格 #RRGGBB（色块填充样式用）。
func isHexColor(s string) bool {
	return hexColorRE.MatchString(s)
}

var (
	httpURLRE  = regexp.MustCompile(`^https?://\S+$`)
	hexColorRE = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)
)

// exportFilename 清洗导出文件名：去路径分隔符/非法字符，限长，统一导出后缀。
// ext 为带点后缀（".xlsx" / ".doc"）。
func exportFilename(name, fallback, ext string) string {
	name = strings.TrimSpace(name)
	name = regexp.MustCompile(`[\\/:*?"<>|\x00-\x1f]`).ReplaceAllString(name, "")
	name = strings.TrimSpace(name)
	if name == "" {
		name = fallback
	}
	r := []rune(name)
	if len(r) > 100 {
		r = r[:100]
	}
	name = strings.TrimSuffix(string(r), ext) // 统一在末尾补后缀，避免「xx.doc.doc」
	return name + ext
}

// briefFields 将 Field 列表转为导出用的轻量定义（补充类型注册表信息与规范化 config）。
func briefFields(all []Field) []fieldBrief {
	out := make([]fieldBrief, 0, len(all))
	for _, f := range all {
		b := fieldBrief{
			ID:        f.ID,
			Key:       f.Key,
			Name:      f.Name,
			FieldType: f.FieldType,
		}
		if f.OptionSetID != nil {
			b.NeedsOptionSet = true
			b.OptionSetID = sql.NullInt64{Int64: *f.OptionSetID, Valid: true}
		}
		if def, ok := fields.Get(f.FieldType); ok {
			b.Storage = def.Storage
			if def.NeedsOptionSet {
				b.NeedsOptionSet = true
			}
			// config 按类型 schema 规范化（补默认值），呈现选项（export_style）由此读取
			if cfg, err := fields.ParseConfig(def, string(f.Config)); err == nil {
				b.Config = cfg
			}
		}
		out = append(out, b)
	}
	return out
}

// fieldBrief 导出列的字段定义（含类型注册表补充的 Storage/NeedsOptionSet 与规范化 config）。
type fieldBrief struct {
	ID             int64
	Key            string
	Name           string
	FieldType      string
	Storage        string
	NeedsOptionSet bool
	OptionSetID    sql.NullInt64
	Config         map[string]any
}

// exportStyle 读取导出呈现选项（export_style；缺省按默认口径）。
func (fd fieldBrief) exportStyle() string {
	s, _ := fd.Config["export_style"].(string)
	return s
}
