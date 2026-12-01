package api

// 详情页 Word 导出（Word 兼容 HTML，.doc 后缀）。
// 口径：详情页打印（所见即所得）——
//   - 字段集：print_visible=1 的启用字段，按 sort_order（与打印/PDF 一致）
//   - 呈现形态：按字段 print_style 退化（图片缩略图/文件名链接、富文本/纯文本、
//     评分文本/星级、颜色色块/纯 HEX、链接可点击/纯文本），与前端 FieldValueView
//     打印模式同规则
//   - 提交/更新信息行、「不显示空字段」、列数与「独占整行」：跟随详情页视图
//     开关与网格设置（前端以查询参数传入），所见即所得
//
// Word 不执行脚本；富文本入库时已过服务端 bluemonday 净化，可直接内嵌。

import (
	"database/sql"
	"encoding/base64"
	"html"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/c1ngular/aiformly/internal/permissions"
)

// docImageMaxBytes 缩略图形态内嵌图片的体积上限（base64 膨胀约 1.33 倍，
// 超限退化为文件名链接，避免 .doc 体积失控）。
const docImageMaxBytes = 8 << 20

// EntryDoc GET /api/entries/{id}/export/doc
// 查询参数：meta=submitted,updated（缺省两者都含）；empty=show|hide（缺省 show）。
// 权限与详情查看同口径：按 view 作用域，own 下仅限本人记录，deny 拒绝。
func (h *Export) EntryDoc(w http.ResponseWriter, r *http.Request) {
	e, ok := h.entries.entryByID(w, r)
	if !ok {
		return
	}
	switch h.entries.viewScope(r, e.RegistryTypeID) {
	case permissions.ValueDeny:
		Error(w, http.StatusForbidden, "没有查看该类型信息数据的权限")
		return
	case permissions.ValueOwn:
		if u := currentUser(r); e.CreatedBy != u.ID {
			Error(w, http.StatusForbidden, "只能查看本人创建的信息记录")
			return
		}
	}
	var typeName string
	if err := h.entries.handle.QueryRow(
		`SELECT name FROM registry_types WHERE id = ?`, e.RegistryTypeID).Scan(&typeName); err != nil {
		Error(w, http.StatusInternalServerError, "读取信息类型失败")
		return
	}

	// 详情页视图开关 → 查询参数
	q := r.URL.Query()
	showSubmit, showUpdate := true, true
	if meta := q.Get("meta"); meta != "" {
		showSubmit = strings.Contains(meta, "submitted")
		showUpdate = strings.Contains(meta, "updated")
	}
	hideEmpty := q.Get("empty") == "hide"

	// 打印口径字段集：print_visible=1（ParseConfig 已补默认值 1）
	allFields, err := h.entries.loadEnabledFields(e.RegistryTypeID)
	if err != nil {
		Error(w, http.StatusInternalServerError, "读取字段定义失败")
		return
	}
	briefs := briefFields(allFields)
	briefs = slices.DeleteFunc(briefs, func(f fieldBrief) bool {
		v, _ := f.Config["print_visible"].(float64)
		return v == 0
	})
	if len(briefs) == 0 {
		Error(w, http.StatusBadRequest, "该类型没有打印可见的启用字段，无法导出")
		return
	}

	valueMaps, err := h.valuesOf([]int64{e.ID})
	if err != nil {
		Error(w, http.StatusInternalServerError, "读取字段值失败")
		return
	}
	vals := valueMaps[e.ID]

	labeler, err := h.newLabeler(briefs)
	if err != nil {
		Error(w, http.StatusInternalServerError, "准备导出数据失败")
		return
	}
	// 树形选项集 value → 「父 / 子」完整路径（对齐详情页 optionLabelPath 口径）
	optPaths, treeSets, err := h.optionPathMaps(briefs)
	if err != nil {
		Error(w, http.StatusInternalServerError, "准备导出数据失败")
		return
	}

	// 链接目标基准 URL（同 Excel 导出口径：绝对地址，异机打开仍可解析）
	scheme := "http"
	if r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
		scheme = "https"
	}
	doc := docRenderer{
		handle:    h.entries.handle,
		labeler:   labeler,
		optPaths:  optPaths,
		treeSets:  treeSets,
		baseURL:   scheme + "://" + r.Host,
		uploadDir: h.entries.cfg.Security.Upload.Dir,
	}

	// 列数跟随详情页网格（col=1..4，缺省 1 与详情页默认一致）
	col := 1
	if v, err := strconv.Atoi(q.Get("col")); err == nil && v >= 1 && v <= 4 {
		col = v
	}

	body := doc.render(typeName, e, briefs, vals, docMeta{
		submit: showSubmit, update: showUpdate, hideEmpty: hideEmpty, col: col,
	})

	filename := exportFilename("",
		typeName+"_序号"+strconvFormatInt(e.ID)+"_"+time.Now().Format("2006-01-02_15-04-05")+".doc",
		".doc")
	w.Header().Set("Content-Type", "application/msword; charset=utf-8")
	w.Header().Set("Content-Disposition",
		`attachment; filename="export.doc"; filename*=UTF-8''`+url.PathEscape(filename))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(body))
}

// printStyle 读取打印呈现选项（print_style；缺省按类型默认口径）。
func (fd fieldBrief) printStyle() string {
	s, _ := fd.Config["print_style"].(string)
	return s
}

// optionPathMaps 加载字段涉及选项集的结构（kind）与树形集合的
// value → 「父 / 子」完整路径映射；平铺集合不需要路径（labeler 平映射即可）。
func (h *Export) optionPathMaps(briefs []fieldBrief) (map[int64]map[string]string, map[int64]bool, error) {
	setIDs := map[int64]bool{}
	for _, f := range briefs {
		if f.OptionSetID.Valid {
			setIDs[f.OptionSetID.Int64] = true
		}
	}
	paths := map[int64]map[string]string{}
	treeSets := map[int64]bool{}
	for setID := range setIDs {
		var kind string
		if err := h.entries.handle.QueryRow(
			`SELECT kind FROM option_sets WHERE id = ?`, setID).Scan(&kind); err != nil {
			return nil, nil, err
		}
		if kind != "tree" {
			continue
		}
		treeSets[setID] = true
		// 全量选项（含停用项，历史数据仍可展示），构建 id/value 索引后逐项拼路径
		type opt struct {
			id       int64
			parentID sql.NullInt64
			value    string
			label    string
		}
		rows, err := h.entries.handle.Query(
			`SELECT id, parent_id, value, label FROM options WHERE option_set_id = ?`, setID)
		if err != nil {
			return nil, nil, err
		}
		opts := []opt{}
		for rows.Next() {
			var o opt
			if err := rows.Scan(&o.id, &o.parentID, &o.value, &o.label); err == nil {
				opts = append(opts, o)
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, nil, err
		}
		byID := map[int64]opt{}
		for _, o := range opts {
			byID[o.id] = o
		}
		m := map[string]string{}
		for _, o := range opts {
			parts := []string{o.label}
			cur := o
			visited := map[int64]bool{o.id: true} // 已访问集合：parent_id 成环时停止上溯
			for cur.parentID.Valid {
				parent, ok := byID[cur.parentID.Int64]
				if !ok {
					break // 引用异常兜底：已有部分路径仍可展示
				}
				if visited[parent.id] {
					break // 环路兜底：A↔B 互指等脏数据停已知路径，不挂死导出
				}
				visited[parent.id] = true
				parts = append([]string{parent.label}, parts...)
				cur = parent
			}
			m[o.value] = strings.Join(parts, " / ")
		}
		paths[setID] = m
	}
	return paths, treeSets, nil
}

// ---------- HTML 渲染 ----------

type docMeta struct {
	submit    bool
	update    bool
	hideEmpty bool
	col       int // 网格列数（跟随详情页 1-4 列）
}

type docRenderer struct {
	handle    *sql.DB
	labeler   *labeler
	optPaths  map[int64]map[string]string // optionSetID → value → 「父 / 子」
	treeSets  map[int64]bool              // optionSetID → 树形集合
	baseURL   string
	uploadDir string
}

var docPlainRE = regexp.MustCompile(`<[^>]*>`) // 富文本去标签（与 labeler/前端 plainText 同规则）

func (d *docRenderer) render(typeName string, e *entryWithMeta, fs []fieldBrief, vals map[string]string, m docMeta) string {
	var b strings.Builder
	b.WriteString(`<!DOCTYPE html>
<html xmlns:o="urn:schemas-microsoft-com:office:office" xmlns:w="urn:schemas-microsoft-com:office:word">
<head>
<meta charset="utf-8">
<title>` + esc(typeName) + `</title>
<!--[if gte mso 9]><xml><w:WordDocument><w:View>Print</w:View></w:WordDocument></xml><![endif]-->
<style>
body { font-family: "Microsoft YaHei","PingFang SC","SimSun",serif; font-size: 12pt; }
table { border-collapse: collapse; width: 100%; margin-top: 12pt; }
td { border: 1px solid #999999; padding: 6pt 8pt; vertical-align: top; }
td.lbl { width: 140pt; background: #f2f2f2; font-weight: bold; }
td.blank { border: none; }
img { max-width: 480px; }
a { color: #0052d9; }
</style>
</head>
<body lang="zh-CN">
`)
	// 正文与打印视图严格一致：仅表格主体（页内标题栏/头部信息行在打印中均隐藏，
	// 记录标识由文件名「类型_序号N_时间.doc」承载；<title> 仅作文档属性）
	// 网格行组装（对齐详情页打印：列数 m.col、「独占整行」跨满、行尾空洞留白）。
	// 每个 column 格 = 标签 + 值两个单元格；full_width=1 的字段独占一行。
	type docCell struct {
		html    string
		lbl     bool
		blank   bool
		colspan int
	}
	// 空字段先过滤，再按网格分组（与前端 hideEmpty 过滤后布局一致）
	visible := fs
	if m.hideEmpty {
		visible = nil
		for _, fd := range fs {
			if strings.TrimSpace(vals[fd.Key]) != "" {
				visible = append(visible, fd)
			}
		}
	}
	var rows [][]docCell
	var cur []docCell
	filled := 0 // 当前行已占 column 格数
	flush := func() {
		if filled > 0 && filled < m.col { // 行尾空洞：无边框空白补位
			cur = append(cur, docCell{blank: true, colspan: (m.col - filled) * 2})
		}
		if len(cur) > 0 {
			rows = append(rows, cur)
		}
		cur, filled = nil, 0
	}
	for _, fd := range visible {
		full := false
		if v, ok := fd.Config["full_width"].(float64); ok {
			full = v == 1
		}
		if full && filled > 0 {
			flush() // 独占整行放不进剩余格：先结束当前行
		}
		span := 1
		if full {
			span = m.col
		}
		cur = append(cur, docCell{html: esc(fd.Name), lbl: true, colspan: 1},
			docCell{html: d.cellHTML(fd, strings.TrimSpace(vals[fd.Key])), colspan: span*2 - 1})
		filled += span
		if filled >= m.col {
			flush()
		}
	}
	flush()
	// 提交/更新信息行独占整行（对齐前端 span=columns，置底输出）
	if m.submit {
		rows = append(rows, []docCell{
			{html: "提交信息", lbl: true, colspan: 1},
			{html: "提交人：" + esc(e.CreatedByName) + "　提交时间：" + esc(e.CreatedAt),
				colspan: m.col*2 - 1},
		})
	}
	if m.update {
		rows = append(rows, []docCell{
			{html: "更新信息", lbl: true, colspan: 1},
			{html: "更新人：" + esc(e.UpdatedByName) + "　更新时间：" + esc(e.UpdatedAt),
				colspan: m.col*2 - 1},
		})
	}

	b.WriteString("<table>")
	for _, row := range rows {
		b.WriteString("<tr>")
		for _, c := range row {
			span := ""
			if c.colspan > 1 {
				span = ` colspan="` + strconv.Itoa(c.colspan) + `"`
			}
			switch {
			case c.blank:
				b.WriteString(`<td class="blank"` + span + "></td>")
			case c.lbl:
				b.WriteString(`<td class="lbl"` + span + ">" + c.html + "</td>")
			default:
				b.WriteString("<td" + span + ">" + c.html + "</td>")
			}
		}
		b.WriteString("</tr>")
	}
	b.WriteString("</table>\n</body>\n</html>\n")
	return b.String()
}

// cellHTML 单个字段值单元格（对齐 FieldValueView 打印模式退化规则）。
func (d *docRenderer) cellHTML(fd fieldBrief, raw string) string {
	if raw == "" {
		return "—"
	}
	setID := fd.OptionSetID.Int64
	switch {
	case fd.FieldType == "switch":
		if raw == "1" {
			return "是"
		}
		return "否"
	case fd.FieldType == "rate" && fd.printStyle() == "text":
		return esc(rateDisplay(raw, fd))
	case fd.FieldType == "rate": // stars：★ 实心 + ☆ 空位补齐
		maxN := 5
		if v, ok := fd.Config["max"].(float64); ok && v >= 1 {
			maxN = int(v)
		}
		n, _ := strconv.Atoi(raw)
		n = min(max(n, 0), maxN)
		return esc(strings.Repeat("★", n) + strings.Repeat("☆", maxN-n))
	case fd.FieldType == "color" && fd.printStyle() == "swatch" && isHexColor(raw):
		return `<span style="display:inline-block;width:28px;height:14px;border:1px solid #999999;background:` +
			raw + `"></span> ` + esc(raw)
	case fd.FieldType == "color":
		return esc(raw)
	case fd.FieldType == "url" && fd.printStyle() != "text" && isHTTPURL(raw):
		return `<a href="` + esc(raw) + `">` + esc(raw) + `</a>`
	case fd.FieldType == "url":
		return esc(raw)
	case fd.FieldType == "email":
		return `<a href="mailto:` + esc(raw) + `">` + esc(raw) + `</a>`
	case fd.OptionSetID.Valid && d.treeSets[setID]: // 树形选项完整路径
		return esc(d.mapJoinPath(raw, setID))
	case fd.Storage == "file":
		if fd.FieldType == "image" && fd.printStyle() != "link" {
			return d.imageHTML(raw)
		}
		return d.fileLinksHTML(raw)
	case fd.FieldType == "richtext" && fd.printStyle() == "plain":
		text := docPlainRE.ReplaceAllString(raw, " ")
		return esc(strings.Join(strings.Fields(text), " "))
	case fd.FieldType == "richtext":
		return raw // 入库已过 bluemonday 净化，保留排版
	case fd.FieldType == "textarea":
		return strings.ReplaceAll(esc(raw), "\n", "<br>")
	default:
		// 平铺选项 / 人员 / 日期区间 / 文本数值等，labeler 文本口径
		return esc(d.labeler.display(fd, raw))
	}
}

// rateDisplay 评分文本形态「3 / 5」。
func rateDisplay(raw string, fd fieldBrief) string {
	maxStr := "5"
	if v, ok := fd.Config["max"].(float64); ok && v >= 1 {
		maxStr = strconv.FormatFloat(v, 'f', -1, 64)
	}
	return raw + " / " + maxStr
}

// mapJoinPath 多值树形选项 → 「父 / 子」路径，顿号连接（引用失效保留原值）。
func (d *docRenderer) mapJoinPath(raw string, setID int64) string {
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if path, ok := d.optPaths[setID][p]; ok && path != "" {
			out = append(out, path)
		} else {
			out = append(out, p)
		}
	}
	return strings.Join(out, "、")
}

// fileLinksHTML 上传类/图片 link 形态：文件名 + 绝对地址链接，逐行输出。
func (d *docRenderer) fileLinksHTML(raw string) string {
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		out = append(out, `<a href="`+esc(d.baseURL+"/api/uploads/"+p+"/content")+`">`+
			esc(d.uploadName(p))+"</a>")
	}
	return strings.Join(out, "<br>")
}

// imageHTML 图片缩略图形态：读取上传文件 base64 内嵌（Word 对绝对地址图片
// 不带会话凭证，内嵌方可离线查看）；读取失败或超限退化为文件名链接。
func (d *docRenderer) imageHTML(raw string) string {
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		name := d.uploadName(p)
		if data, mime, ok := d.readUpload(p); ok {
			out = append(out, `<img src="data:`+mime+`;base64,`+
				base64.StdEncoding.EncodeToString(data)+`" alt="`+esc(name)+`">`)
		} else {
			out = append(out, `<a href="`+esc(d.baseURL+"/api/uploads/"+p+"/content")+`">`+
				esc(name)+"</a>")
		}
	}
	return strings.Join(out, "<br>")
}

// uploadName 上传 id → 原始文件名（未知 id 回退「文件#id」）。
func (d *docRenderer) uploadName(id string) string {
	if name := d.labeler.uploads[id]; name != "" {
		return name
	}
	return "文件#" + id
}

// readUpload 读取上传文件（image/* 且体积在上限内）。
// stored_name 由服务端生成，防御性校验防路径穿越（与 Content 端点同规则）。
func (d *docRenderer) readUpload(uploadID string) ([]byte, string, bool) {
	var stored, mime string
	err := d.handle.QueryRow(
		`SELECT stored_name, mime FROM uploads WHERE id = ?`, uploadID).
		Scan(&stored, &mime)
	if err != nil || stored == "" || filepath.Base(stored) != stored || strings.Contains(stored, `\`) {
		return nil, "", false
	}
	if !strings.HasPrefix(mime, "image/") {
		return nil, "", false
	}
	data, err := os.ReadFile(filepath.Join(d.uploadDir, stored))
	if err != nil || len(data) > docImageMaxBytes {
		return nil, "", false
	}
	return data, mime, true
}

// esc HTML 转义（文本与属性值通用：转义 <>&'"）。
func esc(s string) string { return html.EscapeString(s) }
