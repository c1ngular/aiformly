package api

import (
	"database/sql"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/c1ngular/aiformly/internal/middleware"
)

// getEDoc 调用 EntryDoc 并返回响应 recorder（rawQuery 以 ? 开头）。
func getEDoc(t *testing.T, x *Export, u *middleware.User, entryID, rawQuery string) *httptest.ResponseRecorder {
	t.Helper()
	req := newEReq(u, http.MethodGet, "/api/entries/"+entryID+"/export/doc"+rawQuery, "")
	req.SetPathValue("id", entryID)
	rec := httptest.NewRecorder()
	x.EntryDoc(rec, req)
	return rec
}

// getEDocBody 调用 EntryDoc 并断言 200，返回响应正文。
func getEDocBody(t *testing.T, x *Export, u *middleware.User, entryID, rawQuery string) string {
	t.Helper()
	rec := getEDoc(t, x, u, entryID, rawQuery)
	getECheck(t, rec, http.StatusOK, "EntryDoc"+rawQuery)
	return rec.Body.String()
}

// TestNewEEntryDocRender Word 导出基本渲染：响应头、字段名与值、
// 选项 label、树形路径、提交/更新信息行与打印可见性过滤。
func TestNewEEntryDocRender(t *testing.T) {
	handle := newEEntriesDB(t)
	x := newEExport(t, handle)
	admin := &middleware.User{ID: 1, Role: middleware.RoleSystemAdmin}

	rec := getEDoc(t, x, admin, "1", "")
	getECheck(t, rec, http.StatusOK, "EntryDoc")
	if ct := rec.Header().Get("Content-Type"); ct != "application/msword; charset=utf-8" {
		t.Errorf("Content-Type = %q", ct)
	}
	cd := rec.Header().Get("Content-Disposition")
	if !strings.Contains(cd, "attachment") || !strings.Contains(cd, "filename*=UTF-8''") {
		t.Errorf("Content-Disposition = %q", cd)
	}
	if idx := strings.Index(cd, "filename*=UTF-8''"); idx >= 0 {
		name, err := url.PathUnescape(cd[idx+len("filename*=UTF-8''"):])
		if err != nil {
			t.Fatalf("解码文件名: %v", err)
		}
		if !strings.HasPrefix(name, "示例类型_序号1_") || !strings.HasSuffix(name, ".doc") {
			t.Errorf("导出文件名 = %q", name)
		}
	}

	body := rec.Body.String()
	// 标题 = 类型名；正文含字段名与值
	if !strings.Contains(body, "<title>示例类型</title>") {
		t.Errorf("缺少标题, body=%s", body)
	}
	for _, frag := range []string{"姓名", "陈晓", "评分", "88.5", "备注"} {
		if !strings.Contains(body, frag) {
			t.Errorf("正文应含 %q", frag)
		}
	}
	// 平铺选项经 labeler 显示为 label；树形选项显示完整路径
	if !strings.Contains(body, "研发部") {
		t.Error("单选应显示选项 label 研发部")
	}
	if !strings.Contains(body, "华东 / 上海") {
		t.Error("树形选项应显示「父 / 子」完整路径")
	}
	// 提交/更新信息行缺省都含
	for _, frag := range []string{"提交信息", "提交人：阿花", "更新信息"} {
		if !strings.Contains(body, frag) {
			t.Errorf("正文应含 %q", frag)
		}
	}
	// 空字段缺省显示占位符
	if !strings.Contains(body, "简介") || !strings.Contains(body, "—") {
		t.Error("空字段缺省应显示占位符")
	}
	// print_visible=0 与停用字段不进入打印字段集
	if strings.Contains(body, "隐藏字段") || strings.Contains(body, "停用字段") {
		t.Error("不可打印/停用字段不应渲染")
	}
}

// TestNewEEntryDocMetaAndEmptyOptions meta/empty/col 查询参数效果。
func TestNewEEntryDocMetaAndEmptyOptions(t *testing.T) {
	handle := newEEntriesDB(t)
	x := newEExport(t, handle)
	admin := &middleware.User{ID: 1, Role: middleware.RoleSystemAdmin}

	// meta=submitted：只含提交行
	body := getEDocBody(t, x, admin, "1", "?meta=submitted")
	if !strings.Contains(body, "提交信息") {
		t.Error("meta=submitted 应含提交信息")
	}
	if strings.Contains(body, "更新信息") {
		t.Error("meta=submitted 不应含更新信息")
	}
	// meta=updated：只含更新行
	body = getEDocBody(t, x, admin, "1", "?meta=updated")
	if strings.Contains(body, "提交信息") {
		t.Error("meta=updated 不应含提交信息")
	}
	if !strings.Contains(body, "更新信息") {
		t.Error("meta=updated 应含更新信息")
	}
	// empty=hide：空字段整行剔除（e1 的简介为空）
	body = getEDocBody(t, x, admin, "1", "?empty=hide")
	if strings.Contains(body, "简介") {
		t.Error("empty=hide 应剔除空字段")
	}
	if !strings.Contains(body, "陈晓") {
		t.Error("empty=hide 不应影响有值字段")
	}
	// col=2：富文本字段默认独占整行（wideByDefault），值格 colspan=3
	body = getEDocBody(t, x, admin, "1", "?col=2")
	if !strings.Contains(body, `colspan="3"`) {
		t.Errorf("col=2 下独占整行字段应 colspan=3, body=%s", body)
	}
	// 全部字段 print_visible=0：400
	rec := getEDoc(t, x, admin, "8", "")
	getECheck(t, rec, http.StatusBadRequest, "无打印可见字段")
	if !strings.Contains(rec.Body.String(), "该类型没有打印可见的启用字段") {
		t.Errorf("400 文案 = %s", rec.Body.String())
	}
}

// TestNewEEntryDocScope Word 导出与详情查看同作用域：own/deny 收口。
func TestNewEEntryDocScope(t *testing.T) {
	handle := newEEntriesDB(t)
	x := newEExport(t, handle)
	normal1 := &middleware.User{ID: 1, Role: middleware.RoleNormal}
	normal2 := &middleware.User{ID: 2, Role: middleware.RoleNormal}
	admin := &middleware.User{ID: 1, Role: middleware.RoleSystemAdmin}

	// own 作用域：他人记录 403、本人 200
	rec := getEDoc(t, x, normal2, "5", "")
	getECheck(t, rec, http.StatusForbidden, "own 他人记录")
	if !strings.Contains(rec.Body.String(), "只能查看本人创建的信息记录") {
		t.Errorf("403 文案 = %s", rec.Body.String())
	}
	getECheck(t, getEDoc(t, x, normal1, "5", ""), http.StatusOK, "own 本人记录")
	// deny 作用域 403（admin 地板放行）
	rec = getEDoc(t, x, normal1, "4", "")
	getECheck(t, rec, http.StatusForbidden, "deny 类型")
	if !strings.Contains(rec.Body.String(), "没有查看该类型信息数据的权限") {
		t.Errorf("403 文案 = %s", rec.Body.String())
	}
	getECheck(t, getEDoc(t, x, admin, "4", ""), http.StatusOK, "deny 类型管理员")
	// 不存在 404
	getECheck(t, getEDoc(t, x, admin, "999", ""), http.StatusNotFound, "不存在记录")
}

// TestNewEEntryDocImageEmbed 图片内嵌与退化：正常读取内嵌 base64，
// 路径穿越/非图片 mime 退化为文件名链接；未知上传回退「文件#id」。
func TestNewEEntryDocImageEmbed(t *testing.T) {
	handle := newEEntriesDB(t)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "b2.png"), []byte("fake-png"), 0o644); err != nil {
		t.Fatalf("写上传文件: %v", err)
	}
	d := &docRenderer{
		handle: handle,
		labeler: &labeler{uploads: map[string]string{
			"1": "合同.pdf", "2": "截图.png", "3": "坏文件.png",
		}},
		baseURL:   "http://example.com",
		uploadDir: dir,
	}

	// 正常图片：data URI 内嵌 base64
	html := d.imageHTML("2")
	if !strings.Contains(html, `<img src="data:image/png;base64,`) {
		t.Errorf("应内嵌 base64 图片: %s", html)
	}
	if !strings.Contains(html, `alt="截图.png"`) {
		t.Errorf("alt 应为原始文件名: %s", html)
	}

	// stored_name 路径穿越：退化为链接
	html = d.imageHTML("3")
	if strings.Contains(html, "<img") {
		t.Errorf("路径穿越不应内嵌: %s", html)
	}
	if !strings.Contains(html, `<a href="http://example.com/api/uploads/3/content"`) ||
		!strings.Contains(html, "坏文件.png") {
		t.Errorf("应退化为文件名链接: %s", html)
	}

	// 非图片 mime：退化为链接
	html = d.imageHTML("1")
	if strings.Contains(html, "<img") || !strings.Contains(html, "合同.pdf") {
		t.Errorf("非图片 mime 应退化为链接: %s", html)
	}

	// 未知上传 id 回退「文件#id」
	if got := d.uploadName("9"); got != "文件#9" {
		t.Errorf("uploadName(9) = %q, want 文件#9", got)
	}
}

// TestNewEOptionPathMaps 选项集路径映射：平铺集合不建路径、
// 树形集合构建「父 / 子」路径；mapJoinPath 多值顿号连接与失效引用回退。
func TestNewEOptionPathMaps(t *testing.T) {
	handle := newEEntriesDB(t)
	x := newEExport(t, handle)
	briefs := []fieldBrief{
		{FieldType: "select", NeedsOptionSet: true, OptionSetID: sql.NullInt64{Int64: 1, Valid: true}},
		{FieldType: "select", NeedsOptionSet: true, OptionSetID: sql.NullInt64{Int64: 2, Valid: true}},
	}
	paths, treeSets, err := x.optionPathMaps(briefs)
	if err != nil {
		t.Fatalf("optionPathMaps: %v", err)
	}
	if treeSets[1] || !treeSets[2] {
		t.Errorf("treeSets = %v, want 集合 2 为树形", treeSets)
	}
	if _, ok := paths[1]; ok {
		t.Error("平铺集合不应建路径")
	}
	if paths[2]["hd"] != "华东" || paths[2]["sh"] != "华东 / 上海" {
		t.Errorf("树形路径 = %v", paths[2])
	}

	d := &docRenderer{optPaths: paths, treeSets: treeSets}
	if got := d.mapJoinPath("sh, zz ,hd", 2); got != "华东 / 上海、zz、华东" {
		t.Errorf("mapJoinPath = %q, want 华东 / 上海、zz、华东", got)
	}
}

// TestNewEOptionPathMapsCycle 树形选项 parent_id 成环（A↔B 互指）时的防御：
// 已访问集合拦截环路、停在当前已知路径，不再挂死 EntryDoc 导出。
func TestNewEOptionPathMapsCycle(t *testing.T) {
	handle := newEEntriesDB(t)
	// 构造 parent_id 成环的树形集合（脏数据兜底：甲↔乙互指，丙链入环）
	if _, err := handle.Exec(
		`INSERT INTO option_sets (id, code, name, kind) VALUES (3, 'loop', '环集', 'tree')`); err != nil {
		t.Fatalf("建环选项集: %v", err)
	}
	if _, err := handle.Exec(
		`INSERT INTO options (id, option_set_id, parent_id, label, value, sort_order, enabled) VALUES
			(8, 3, 9, '环甲', 'la', 0, 1),
			(9, 3, 8, '环乙', 'lb', 1, 1),
			(10, 3, 8, '环丙', 'lc', 2, 1)`); err != nil {
		t.Fatalf("建环选项: %v", err)
	}
	x := newEExport(t, handle)
	paths, treeSets, err := x.optionPathMaps([]fieldBrief{{
		FieldType: "select", NeedsOptionSet: true,
		OptionSetID: sql.NullInt64{Int64: 3, Valid: true},
	}})
	if err != nil {
		t.Fatalf("optionPathMaps: %v", err)
	}
	if !treeSets[3] {
		t.Fatal("集合 3 应识别为树形")
	}
	// 环上节点停在当前已知路径：甲→乙→(甲已访问)截断
	if paths[3]["la"] != "环乙 / 环甲" || paths[3]["lb"] != "环甲 / 环乙" {
		t.Errorf("环上路径 = 甲:%q 乙:%q", paths[3]["la"], paths[3]["lb"])
	}
	// 链入环的节点：丙→甲→乙→(甲已访问)截断
	if paths[3]["lc"] != "环乙 / 环甲 / 环丙" {
		t.Errorf("环丙路径 = %q", paths[3]["lc"])
	}
}

// TestNewEEntryDocCellHTML 字段值单元格退化规则矩阵（无需数据库的分支）。
func TestNewEEntryDocCellHTML(t *testing.T) {
	d := &docRenderer{
		labeler: &labeler{
			options: map[string]map[string]string{"1": {"rd": "研发部", "pd": "产品部"}},
			users:   map[string]string{"1": "阿花", "2": "阿伟"},
		},
		optPaths: map[int64]map[string]string{2: {"sh": "华东 / 上海"}},
		treeSets: map[int64]bool{2: true},
	}
	cases := []struct {
		name string
		fd   fieldBrief
		raw  string
		want string
	}{
		{"空值占位", fieldBrief{}, "", "—"},
		{"开关开", fieldBrief{FieldType: "switch"}, "1", "是"},
		{"开关关", fieldBrief{FieldType: "switch"}, "0", "否"},
		{"评分星级", fieldBrief{FieldType: "rate", Config: map[string]any{"max": float64(5)}}, "3", "★★★☆☆"},
		{"评分零值", fieldBrief{FieldType: "rate", Config: map[string]any{"max": float64(5)}}, "0", "☆☆☆☆☆"},
		{"评分越界钳制", fieldBrief{FieldType: "rate", Config: map[string]any{"max": float64(5)}}, "99", "★★★★★"},
		{"评分文本形态", fieldBrief{FieldType: "rate", Config: map[string]any{"print_style": "text", "max": float64(5)}}, "3", "3 / 5"},
		{"颜色色块", fieldBrief{FieldType: "color", Config: map[string]any{"print_style": "swatch"}}, "#ff0000",
			`<span style="display:inline-block;width:28px;height:14px;border:1px solid #999999;background:#ff0000"></span> #ff0000`},
		{"颜色纯文本", fieldBrief{FieldType: "color"}, "#ff0000", "#ff0000"},
		{"链接可点击", fieldBrief{FieldType: "url"}, "https://example.com",
			`<a href="https://example.com">https://example.com</a>`},
		{"链接注入退化纯文本", fieldBrief{FieldType: "url"}, "javascript:alert(1)", "javascript:alert(1)"},
		{"邮箱 mailto", fieldBrief{FieldType: "email"}, "a@b.com", `<a href="mailto:a@b.com">a@b.com</a>`},
		{"多行文本换行", fieldBrief{FieldType: "textarea"}, "line1\nline2", "line1<br>line2"},
		{"富文本保留排版", fieldBrief{FieldType: "richtext"}, "<p>Hi</p>", "<p>Hi</p>"},
		{"富文本纯文本形态", fieldBrief{FieldType: "richtext", Config: map[string]any{"print_style": "plain"}}, "<p>Hi</p>", "Hi"},
		{"多选 label 映射", fieldBrief{FieldType: "multiselect", NeedsOptionSet: true,
			OptionSetID: sql.NullInt64{Int64: 1, Valid: true}}, "rd,pd", "研发部、产品部"},
		{"多选失效引用保留原值", fieldBrief{FieldType: "multiselect", NeedsOptionSet: true,
			OptionSetID: sql.NullInt64{Int64: 1, Valid: true}}, "zz", "zz"},
		{"人员显示名", fieldBrief{FieldType: "user"}, "1,2", "阿花、阿伟"},
		{"日期区间", fieldBrief{FieldType: "daterange"}, "2026-01-01,2026-01-31", "2026-01-01 ~ 2026-01-31"},
		{"树形选项路径", fieldBrief{FieldType: "select", NeedsOptionSet: true,
			OptionSetID: sql.NullInt64{Int64: 2, Valid: true}}, "sh", "华东 / 上海"},
		{"树形失效引用回退", fieldBrief{FieldType: "select", NeedsOptionSet: true,
			OptionSetID: sql.NullInt64{Int64: 2, Valid: true}}, "zz", "zz"},
	}
	for _, c := range cases {
		if got := d.cellHTML(c.fd, c.raw); got != c.want {
			t.Errorf("%s: cellHTML = %q, want %q", c.name, got, c.want)
		}
	}
	// 非法链接不得生成 <a>（防 javascript: 注入）
	if got := d.cellHTML(fieldBrief{FieldType: "url"}, "javascript:alert(1)"); strings.Contains(got, "<a") {
		t.Errorf("javascript: 链接不应生成 <a>: %q", got)
	}
}

// TestNewEEntryDocPureFuncs printStyle/rateDisplay/esc 纯函数。
func TestNewEEntryDocPureFuncs(t *testing.T) {
	if got := (fieldBrief{}).printStyle(); got != "" {
		t.Errorf("缺省 printStyle = %q, want 空串", got)
	}
	if got := (fieldBrief{Config: map[string]any{"print_style": "swatch"}}).printStyle(); got != "swatch" {
		t.Errorf("printStyle = %q, want swatch", got)
	}

	if got := rateDisplay("3", fieldBrief{Config: map[string]any{"max": float64(5)}}); got != "3 / 5" {
		t.Errorf("rateDisplay = %q, want 3 / 5", got)
	}
	if got := rateDisplay("4.5", fieldBrief{Config: map[string]any{"max": float64(10)}}); got != "4.5 / 10" {
		t.Errorf("rateDisplay = %q, want 4.5 / 10", got)
	}
	if got := rateDisplay("2", fieldBrief{}); got != "2 / 5" {
		t.Errorf("缺省 max = %q, want 2 / 5", got)
	}

	if got := esc(`<a href="x">&'`); got != `&lt;a href=&#34;x&#34;&gt;&amp;&#39;` {
		t.Errorf("esc = %q", got)
	}
}
