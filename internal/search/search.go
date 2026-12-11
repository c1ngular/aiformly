// Package search 跨信息类型的全局搜索：FTS5（trigram 分词）全文索引的
// 写入同步、渲染与查询。设计见 docs/search_design.md。
//
// 索引模型：entries_fts 一条记录一行（content 聚合 + title 首个文本字段值），
// 在记录写入的同一事务内同步重建；字段/选项定义变更触发按类型重建；
// 维护页提供全量重建动作。查询侧权限永远后置于 MATCH（权限不入索引）。
package search

import (
	"database/sql"
	"fmt"
	"html"
	"log"
	"regexp"
	"strconv"
	"strings"

	"github.com/c1ngular/aiformly/internal/fields"
)

// DBTX *sql.DB 与 *sql.Tx 的公共读写面：IndexEntry 在两种载体上工作
// （记录写入事务内同步 / 全量重建批次事务）。
type DBTX interface {
	Exec(query string, args ...any) (sql.Result, error)
	Query(query string, args ...any) (*sql.Rows, error)
	QueryRow(query string, args ...any) *sql.Row
}

// snippet 私有区标记：SQLite snippet() 以此包裹命中片段；对外输出前经
// SnippetHTML 做 HTML 转义后替换为 <mark>（先转义再替换，值中的 <> 不逃逸）。
const (
	snippetOpen  = "\uE000"
	snippetClose = "\uE001"
)

// SnippetHTML 把 snippet() 原始输出转为可安全 v-html 渲染的 HTML：
// 文本先整段 HTML 转义，再替换私有区标记为 <mark>。
func SnippetHTML(raw string) string {
	s := html.EscapeString(raw)
	s = strings.ReplaceAll(s, snippetOpen, "<mark>")
	return strings.ReplaceAll(s, snippetClose, "</mark>")
}

// titleMaxRunes 标题截断：与列表摘要/概览「最近填报」同口径（40 字）。
const titleMaxRunes = 40

// ---------- 索引写入 ----------

// IndexEntry 重建单条记录的 FTS 行（须与记录写入同一事务调用，保证原子性）。
// 记录已不存在时删除对应索引行（删除路径也走这里，兼容级联遗留）。
// 渲染文本为空（无可检索字段值）时不留行——无内容可命中。
func IndexEntry(db DBTX, entryID int64) error {
	var typeID int64
	err := db.QueryRow(`SELECT registry_type_id FROM entries WHERE id = ?`, entryID).Scan(&typeID)
	if err == sql.ErrNoRows {
		return RemoveEntry(db, entryID)
	}
	if err != nil {
		return fmt.Errorf("读取记录: %w", err)
	}
	fds, err := searchableFields(db, typeID)
	if err != nil {
		return err
	}
	// 字段 id → 值（含停用字段的历史值；仅启用且可检索字段参与渲染）
	values, err := loadValues(db, entryID)
	if err != nil {
		return err
	}
	// 引用解析所需的选项集/上传文件（人员全量小表一次载入）
	content, title, err := renderEntry(db, fds, values)
	if err != nil {
		return err
	}
	// rowid 已对齐 entry_id（迁移 0028）：按 rowid 定位/删除走主键索引，
	// 取代 entry_id（UNINDEXED）导致的每次写入全表扫描
	if _, err := db.Exec(`DELETE FROM entries_fts WHERE rowid = ?`, entryID); err != nil {
		return fmt.Errorf("清理旧索引行: %w", err)
	}
	// 空内容也保留行（无 token 不会被命中）：维持「一条记录一行」不变量，
	// 启动回填的行数一致性检查才可靠
	if _, err := db.Exec(
		`INSERT INTO entries_fts (rowid, content, title, entry_id) VALUES (?, ?, ?, ?)`,
		entryID, content, title, entryID); err != nil {
		return fmt.Errorf("写入索引行: %w", err)
	}
	return nil
}

// RemoveEntry 删除记录的 FTS 行（FTS 虚拟表不参与外键级联，删除路径显式调用）。
func RemoveEntry(db DBTX, entryID int64) error {
	if _, err := db.Exec(`DELETE FROM entries_fts WHERE rowid = ?`, entryID); err != nil {
		return fmt.Errorf("删除索引行: %w", err)
	}
	return nil
}

// RemoveEntries 批量删除索引行（批删路径同事务调用；空集合无操作）。
func RemoveEntries(db DBTX, entryIDs []int64) error {
	if len(entryIDs) == 0 {
		return nil
	}
	args := make([]any, len(entryIDs))
	ph := strings.Repeat("?,", len(entryIDs))
	for i, id := range entryIDs {
		args[i] = id
	}
	if _, err := db.Exec(
		`DELETE FROM entries_fts WHERE rowid IN (`+ph[:len(ph)-1]+`)`, args...); err != nil {
		return fmt.Errorf("删除索引行: %w", err)
	}
	return nil
}

// RebuildAll 全量重建索引（维护页动作 / 启动回填）。分批事务提交，
// 返回重建的记录数。
func RebuildAll(handle *sql.DB) (int, error) {
	rows, err := handle.Query(`SELECT id FROM entries ORDER BY id`)
	if err != nil {
		return 0, err
	}
	ids := []int64{}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return 0, err
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	n, err := rebuildBatch(handle, ids)
	if err != nil {
		return 0, err
	}
	return n, nil
}

// RebuildType 重建指定类型的全部记录（字段定义/选项标签变更后的按类型刷新）。
func RebuildType(handle *sql.DB, typeID int64) (int, error) {
	rows, err := handle.Query(`SELECT id FROM entries WHERE registry_type_id = ? ORDER BY id`, typeID)
	if err != nil {
		return 0, err
	}
	ids := []int64{}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return 0, err
		}
		ids = append(ids, id)
	}
	rows.Close()
	return rebuildBatch(handle, ids)
}

// RebuildTypesForOptionSet 重建引用了某选项集的全部类型（选项标签变更后刷新）。
func RebuildTypesForOptionSet(handle *sql.DB, optionSetID int64) error {
	rows, err := handle.Query(
		`SELECT DISTINCT registry_type_id FROM fields WHERE option_set_id = ?`, optionSetID)
	if err != nil {
		return err
	}
	typeIDs := []int64{}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		typeIDs = append(typeIDs, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, typeID := range typeIDs {
		if _, err := RebuildType(handle, typeID); err != nil {
			return err
		}
	}
	return nil
}

// BackfillIfNeeded 启动时幂等回填：索引行数与记录数一致即跳过；
// 迁移后首次启动 / 意外漂移时全量重建。fail-open：由调用方记日志不阻断启动。
func BackfillIfNeeded(handle *sql.DB) (int, error) {
	var entryCount, ftsCount int
	if err := handle.QueryRow(`SELECT COUNT(*) FROM entries`).Scan(&entryCount); err != nil {
		return 0, err
	}
	if err := handle.QueryRow(`SELECT COUNT(*) FROM entries_fts`).Scan(&ftsCount); err != nil {
		return 0, err
	}
	if entryCount == ftsCount {
		return 0, nil
	}
	log.Printf("搜索索引行数(%d)与记录数(%d)不一致，执行全量回填", ftsCount, entryCount)
	return RebuildAll(handle)
}

// rebuildBatch 分批事务重建指定记录集合（每批 200 条，避免长事务锁库）。
func rebuildBatch(handle *sql.DB, ids []int64) (int, error) {
	const batchSize = 200
	total := 0
	for start := 0; start < len(ids) || (len(ids) == 0 && start == 0); start += batchSize {
		end := start + batchSize
		if end > len(ids) {
			end = len(ids)
		}
		tx, err := handle.Begin()
		if err != nil {
			return total, err
		}
		for _, id := range ids[start:end] {
			if err := IndexEntry(tx, id); err != nil {
				tx.Rollback()
				return total, err
			}
			total++
		}
		if err := tx.Commit(); err != nil {
			return total, err
		}
		if len(ids) == 0 {
			break // 空集合也要清理一遍（删除全部索引行的场景）
		}
	}
	return total, nil
}

// ---------- 可检索字段与渲染 ----------

// fieldDef 参与检索的字段定义（fields 表的最小投影）。
type fieldDef struct {
	ID          int64
	Name        string
	FieldType   string
	OptionSetID int64 // 0 = 无
}

// searchableFields 加载类型内启用且 config.searchable != 0 的字段。
func searchableFields(db DBTX, typeID int64) ([]fieldDef, error) {
	rows, err := db.Query(`
		SELECT id, name, field_type, COALESCE(option_set_id, 0), COALESCE(config, '')
		FROM fields WHERE registry_type_id = ? AND enabled = 1
		ORDER BY sort_order, id`, typeID)
	if err != nil {
		return nil, fmt.Errorf("读取字段定义: %w", err)
	}
	defer rows.Close()
	out := []fieldDef{}
	for rows.Next() {
		var f fieldDef
		var cfg string
		if err := rows.Scan(&f.ID, &f.Name, &f.FieldType, &f.OptionSetID, &cfg); err != nil {
			return nil, err
		}
		if def, ok := fields.Get(f.FieldType); ok {
			if c, err := fields.ParseConfig(def, cfg); err == nil {
				if sv, _ := c["searchable"].(float64); sv == 0 {
					continue
				}
			}
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

// loadValues 单条记录的字段值（fieldID → value）。
func loadValues(db DBTX, entryID int64) (map[int64]string, error) {
	rows, err := db.Query(
		`SELECT field_id, value FROM entry_values WHERE entry_id = ?`, entryID)
	if err != nil {
		return nil, fmt.Errorf("读取字段值: %w", err)
	}
	defer rows.Close()
	out := map[int64]string{}
	for rows.Next() {
		var fid int64
		var v string
		if err := rows.Scan(&fid, &v); err != nil {
			return nil, err
		}
		out[fid] = v
	}
	return out, rows.Err()
}

// renderEntry 渲染记录的可检索文本。与导出/列表摘要同口径：
//   - select/multiselect：选项标签（引用失效保留原值，同导出 labeler）
//   - user：用户显示名（display_name 优先，回退 username）
//   - 上传类：文件原始名（引用失效保留原值）
//   - richtext：去 HTML 标签纯文本
//   - switch：是/否；区间：a ~ b；其余原值
//
// title 取首个文本类字段渲染值（截 40 字），bm25 加权用。
func renderEntry(db DBTX, fds []fieldDef, values map[int64]string) (content, title string, err error) {
	// 按需收集引用 id（选项 value→label 映射按集合缓存）
	optionSets := map[int64]map[string]string{}
	users := map[string]string{}
	uploads := map[string]string{}

	needUploads := false
	for _, f := range fds {
		v := values[f.ID]
		if v == "" {
			continue
		}
		if f.OptionSetID != 0 && optionSets[f.OptionSetID] == nil {
			m, err := optionLabels(db, f.OptionSetID)
			if err != nil {
				return "", "", err
			}
			optionSets[f.OptionSetID] = m
		}
		switch f.FieldType {
		case "user":
			needUsers(db, v, users)
		case "image", "video", "audio", "document", "archive":
			needUploads = true
		}
	}
	if needUploads {
		if err := loadUploadNames(db, values, fds, uploads); err != nil {
			return "", "", err
		}
	}

	parts := []string{}
	for _, f := range fds {
		v := values[f.ID]
		if v == "" {
			continue
		}
		rendered := renderValue(f, v, optionSets[f.OptionSetID], users, uploads)
		if rendered == "" {
			continue
		}
		parts = append(parts, rendered)
		if title == "" && isTitleFieldType(f.FieldType) {
			title = truncateRunes(rendered, titleMaxRunes)
		}
	}
	return strings.Join(parts, "\n"), title, nil
}

// isTitleFieldType 标题来源：单值短文本类字段（与列表摘要口径一致）。
func isTitleFieldType(ft string) bool {
	switch ft {
	case "text", "textarea", "url", "email":
		return true
	}
	return false
}

// renderValue 单字段值 → 可检索文本（多值以「、」连接，同导出口径）。
func renderValue(f fieldDef, raw string, optionLabels map[string]string,
	users, uploads map[string]string) string {
	switch f.FieldType {
	case "user":
		return mapJoin(raw, users)
	case "image", "video", "audio", "document", "archive":
		return mapJoin(raw, uploads)
	case "select", "multiselect":
		return mapJoin(raw, optionLabels)
	case "switch":
		if raw == "1" {
			return "是"
		}
		return "否"
	case "daterange", "timerange":
		if parts := strings.Split(raw, ","); len(parts) == 2 {
			return parts[0] + " ~ " + parts[1]
		}
		return raw
	case "richtext":
		// 标签替换为空串（而非空格）：中文语境下 <b>完成</b> 这类行内标签
		// 不应打断词序，跨标签子串仍可命中；块级标签相邻产生的跨段连接
		// 只可能造成无害的多余可命中子串
		return strings.TrimSpace(stripHTML(raw))
	default:
		return raw
	}
}

// mapJoin 逗号分隔多值经映射渲染；映射缺失的段保留原值（引用已失效时）。
func mapJoin(raw string, mapping map[string]string) string {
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
			out = append(out, p)
		}
	}
	return strings.Join(out, "、")
}

// optionLabels 选项集 value → label（含停用项，历史数据仍可检索）。
func optionLabels(db DBTX, optionSetID int64) (map[string]string, error) {
	rows, err := db.Query(
		`SELECT value, label FROM options WHERE option_set_id = ?`, optionSetID)
	if err != nil {
		return nil, fmt.Errorf("读取选项: %w", err)
	}
	defer rows.Close()
	m := map[string]string{}
	for rows.Next() {
		var v, l string
		if err := rows.Scan(&v, &l); err == nil {
			m[v] = l
		}
	}
	return m, rows.Err()
}

// needUsers 收集值引用的用户 id 并查显示名（人员全量小表，按需增量查询）。
func needUsers(db DBTX, raw string, into map[string]string) {
	missing := []any{}
	for _, p := range strings.Split(raw, ",") {
		p = strings.TrimSpace(p)
		if p == "" || into[p] != "" {
			continue
		}
		if _, err := strconv.ParseInt(p, 10, 64); err != nil {
			continue // 非法 id 段渲染时保留原值
		}
		missing = append(missing, p)
	}
	if len(missing) == 0 {
		return
	}
	ph := strings.Repeat("?,", len(missing))
	rows, err := db.Query(
		`SELECT id, COALESCE(NULLIF(display_name, ''), username) FROM users
		 WHERE id IN (`+ph[:len(ph)-1]+`)`, missing...)
	if err != nil {
		return // fail-open：查不到的 id 渲染时保留原值
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var name string
		if err := rows.Scan(&id, &name); err == nil {
			into[strconvFormatInt(id)] = name
		}
	}
}

// loadUploadNames 查记录引用的上传文件 id → 原始文件名。
func loadUploadNames(db DBTX, values map[int64]string, fds []fieldDef, into map[string]string) error {
	ids := []any{}
	seen := map[string]bool{}
	for _, f := range fds {
		if !isUploadType(f.FieldType) {
			continue
		}
		for _, p := range strings.Split(values[f.ID], ",") {
			p = strings.TrimSpace(p)
			if p == "" || seen[p] {
				continue
			}
			if _, err := strconv.ParseInt(p, 10, 64); err != nil {
				continue
			}
			seen[p] = true
			ids = append(ids, p)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	ph := strings.Repeat("?,", len(ids))
	rows, err := db.Query(
		`SELECT id, original_name FROM uploads WHERE id IN (`+ph[:len(ph)-1]+`)`, ids...)
	if err != nil {
		return fmt.Errorf("读取上传文件: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var name string
		if err := rows.Scan(&id, &name); err == nil {
			into[strconvFormatInt(id)] = name
		}
	}
	return rows.Err()
}

func isUploadType(ft string) bool {
	switch ft {
	case "image", "video", "audio", "document", "archive":
		return true
	}
	return false
}

var htmlTagRE = regexp.MustCompile(`<[^>]*>`)

// stripHTML 富文本 → 纯文本（标签替换为空串，实体反转义；语义见 renderValue）。
func stripHTML(s string) string {
	return html.UnescapeString(htmlTagRE.ReplaceAllString(s, ""))
}

func truncateRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

func strconvFormatInt(v int64) string { return strconv.FormatInt(v, 10) }

// ---------- 查询 ----------

// Scope 查询的权限与过滤参数。权限由调用方（API handler）解析：
// AllTypes 为 view=all 的可见类型，OwnTypes 为 view=own 的可见类型
// （限创建人）；deny 类型不入列即天然排除。
type Scope struct {
	AllTypes []int64
	OwnTypes []int64
	UserID   int64
	TypeID   int64 // 0 = 不限类型
	State    string
	Limit    int
	Offset   int
}

// Result 单条搜索结果。Snippet 为 snippet() 原始输出（私有区标记，
// 对外输出前经 SnippetHTML 转义）。
type Result struct {
	EntryID   int64
	TypeID    int64
	State     string
	Title     string
	Snippet   string
	UpdatedAt string
}

// minTrigramTerm trigram 分词的最短查询词长（低于此走 LIKE 兜底）。
const minTrigramTerm = 3

// Query 全局搜索。q 为用户原文：拆词后逐个加引号防 FTS5 语法注入；
// 含 <3 字符词（中文短词高频）时整体回退 LIKE 子串匹配。
// 排序：bm25（title 权重 4x）+ 最近更新兜底；返回结果与总数。
func Query(handle *sql.DB, q string, s Scope) ([]Result, int, error) {
	// SQL 文本中 MATCH 占位符在权限过滤之前，参数序须一致：
	// matchArgs 先于 scopeArgs 拼接
	matchArgs := []any{}
	match := matchExpr(q, &matchArgs)

	// 权限过滤（永远后置，永不入索引）：all 类型放行 ∪ own 类型限本人
	visible := ""
	scopeArgs := []any{}
	if len(s.AllTypes) > 0 {
		visible = "e.registry_type_id IN (" + placeholders(len(s.AllTypes)) + ")"
		for _, id := range s.AllTypes {
			scopeArgs = append(scopeArgs, id)
		}
	}
	if len(s.OwnTypes) > 0 {
		own := "(e.registry_type_id IN (" + placeholders(len(s.OwnTypes)) + ") AND e.created_by = ?)"
		for _, id := range s.OwnTypes {
			scopeArgs = append(scopeArgs, id)
		}
		scopeArgs = append(scopeArgs, s.UserID)
		if visible == "" {
			visible = own
		} else {
			visible = "(" + visible + " OR " + own + ")"
		}
	}
	if visible == "" {
		return []Result{}, 0, nil // 无可见类型：直接空结果
	}
	if s.TypeID > 0 {
		visible += " AND e.registry_type_id = ?"
		scopeArgs = append(scopeArgs, s.TypeID)
	}
	if s.State != "" {
		visible += " AND e.state = ?"
		scopeArgs = append(scopeArgs, s.State)
	}

	args := append(append([]any{}, matchArgs...), scopeArgs...)

	// 总数（rowid 对齐 entry_id，连接走 FTS 主键索引）
	var total int
	if err := handle.QueryRow(`
		SELECT COUNT(*) FROM entries_fts
		JOIN entries e ON e.id = entries_fts.rowid
		WHERE `+match+` AND `+visible, args...).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("统计搜索结果: %w", err)
	}

	// 结果页
	limit := s.Limit
	if limit < 1 || limit > 50 {
		limit = 20
	}
	if s.Offset < 0 {
		s.Offset = 0
	}
	pageArgs := append(append([]any{}, args...), limit, s.Offset)
	rows, err := handle.Query(`
		SELECT entries_fts.rowid, e.registry_type_id, e.state,
		       entries_fts.title, snippet(entries_fts, 0, '`+snippetOpen+`', '`+snippetClose+`', '…', 12),
		       e.updated_at
		FROM entries_fts
		JOIN entries e ON e.id = entries_fts.rowid
		WHERE `+match+` AND `+visible+`
		ORDER BY bm25(entries_fts, 1.0, 4.0), e.updated_at DESC, entries_fts.rowid DESC
		LIMIT ? OFFSET ?`, pageArgs...)
	if err != nil {
		return nil, 0, fmt.Errorf("执行搜索: %w", err)
	}
	defer rows.Close()

	out := []Result{}
	for rows.Next() {
		var r Result
		if err := rows.Scan(&r.EntryID, &r.TypeID, &r.State, &r.Title,
			&r.Snippet, &r.UpdatedAt); err != nil {
			return nil, 0, err
		}
		out = append(out, r)
	}
	return out, total, rows.Err()
}

// matchExpr 构造 MATCH 子句（或 LIKE 兜底）；词组参数追加到 args。
func matchExpr(q string, args *[]any) string {
	tokens := strings.Fields(q)
	hasShort := false
	quoted := make([]string, 0, len(tokens))
	for _, t := range tokens {
		quoted = append(quoted, "\""+strings.ReplaceAll(t, "\"", "\"\"")+"\"")
		if len([]rune(t)) < minTrigramTerm {
			hasShort = true
		}
	}
	if !hasShort && len(quoted) > 0 {
		*args = append(*args, strings.Join(quoted, " "))
		return "entries_fts MATCH ?"
	}
	// LIKE 兜底：整词原文子串匹配（trigram 表的列可直接 LIKE，全表扫描
	// 在内部系统量级可承受）；LIKE 通配符转义保持字面语义
	p := "%" + likeEscape(strings.TrimSpace(q)) + "%"
	*args = append(*args, p, p)
	return "(content LIKE ? ESCAPE '\\' OR title LIKE ? ESCAPE '\\')"
}

func placeholders(n int) string {
	return strings.TrimSuffix(strings.Repeat("?,", n), ",")
}

func likeEscape(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `%`, `\%`)
	return strings.ReplaceAll(s, `_`, `\_`)
}
