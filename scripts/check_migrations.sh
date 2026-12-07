#!/bin/sh
# check_migrations.sh —— 迁移破坏性 DDL 门禁（CI 与本地通用）。
#
# 为什么需要：回滚只切换 releases/current 软链，**不回滚数据库**；迁移 forward-only
# （internal/db/migrate.go 启动时按文件名顺序补齐，且已应用迁移被改动即 fail-fast）。
# 因此一条破坏性迁移会让回滚静默失效——旧二进制跑在新 schema 上，运行时才报错。
# 此前只靠 docs/multisite_ops_design.md §6.3 的「additive-only」约定，没有任何强制。
#
# 判定（任一命中即 FAIL，退出码 1）：
#   drop_column           ALTER TABLE t DROP [COLUMN] c
#   rename_column         ALTER TABLE t RENAME COLUMN a TO b
#   rename_table          ALTER TABLE t RENAME TO u，且 t 在更早的迁移里已存在
#   drop_table            DROP TABLE t（t 承载数据且本迁移内未重建同名表）
#   rebuild_drops_column  重建表（<t>_new → t）时丢掉旧表已有的列
#   notnull_no_default    列被收紧/新增为 NOT NULL 且无 DEFAULT（旧二进制 INSERT
#                         不提供该列 → 回滚后写入全部失败）
# 明确放行（合法重建）：CREATE TABLE <t>_new → INSERT…SELECT → DROP TABLE <t>
#                     → ALTER TABLE <t>_new RENAME TO <t>，且新表列是旧表列的超集、
#                     没有把列收紧成 NOT NULL 无默认。0011/0015/0026 属此类。
# 明确放行：*_new / *_old / *_backup 后缀的临时表、本迁移内自建自删的临时表。
#
# 判定依据是「跨迁移累积的表结构模型」：按文件名顺序（4 位零填充序号即版本序）
# 逐条语句推进 CREATE TABLE / ALTER TABLE ADD COLUMN / DROP TABLE / RENAME，
# 因此能区分「重建同名表」与「真删表」。模型无法解析的结构（CREATE TABLE … AS
# SELECT、CREATE VIRTUAL TABLE）标记为未知，只 WARN 不误报。
#
# 用法: scripts/check_migrations.sh [迁移目录]      # 缺省 <仓库>/migrations
# 环境变量:
#   AIFORMLY_MIGRATION_BASELINE   视为历史、不做破坏性检查的最后一个版本号（4 位零填充，
#                                 缺省 0025）；格式不符直接 exit 2，绝不静默放行。
#   AIFORMLY_MIGRATION_ALLOWLIST  显式豁免表（<文件名>|<规则>|<对象>|<理由>，换行分隔）
# 退出码: 0 通过；1 发现破坏性 DDL（或文件名不合规）；2 用法/目录/基线参数错误。
set -eu

usage() {
    awk 'NR>=2 && /^set -eu$/{exit} NR>=2' "$0" | sed 's/^# \{0,1\}//'
}

case "${1:-}" in
    -h|--help) usage; exit 0 ;;
esac

DIR="${1:-}"
if [ -z "$DIR" ]; then
    ROOT=$(CDPATH='' cd -- "$(dirname -- "$0")/.." && pwd) || exit 2
    DIR="$ROOT/migrations"
fi
if [ ! -d "$DIR" ]; then
    echo "错误: 迁移目录不存在: $DIR" >&2
    exit 2
fi

# 展示用前缀：仓库内的目录显示为相对路径，仓库外（如临时目录）原样显示。
ROOT=$(CDPATH='' cd -- "$(dirname -- "$0")/.." && pwd) || exit 2
case "$DIR" in
    "$ROOT"/*) DISP=${DIR#"$ROOT"/} ;;
    *) DISP=$DIR ;;
esac

# 文件名门禁：与 internal/db/migrate.go 的 migrationNameRE 完全一致。
# 不合规的文件既无法被 runner 正确排序，也会让本门禁漏检——必须显式失败。
bad=0
count=0
for f in "$DIR"/*.sql; do
    [ -f "$f" ] || continue
    b=$(basename "$f")
    if ! printf '%s' "$b" | grep -Eq '^[0-9]{4}_[A-Za-z0-9_]+\.sql$'; then
        echo "错误: 迁移文件名不合规（须为 4 位零填充序号_描述.sql，仅含字母/数字/下划线）: $f" >&2
        bad=1
        continue
    fi
    count=$((count + 1))
done
[ "$bad" = 0 ] || exit 1

if [ "$count" = 0 ]; then
    echo "未找到迁移文件（$DIR/*.sql），门禁无事可做"
    exit 0
fi

prog=$(mktemp)
list=$(mktemp)
trap 'rm -f "$prog" "$list"' EXIT INT TERM

# 排序：4 位零填充序号使字典序 == 应用顺序（与 migrate.go 的假设一致）。
for f in "$DIR"/*.sql; do
    [ -f "$f" ] || continue
    printf '%s\n' "$f"
done | LC_ALL=C sort > "$list"

cat > "$prog" <<'AWK'
# 迁移破坏性 DDL 分析器（POSIX awk：BSD awk / mawk / gawk 通用）。
# 输入：listfile（每行一个迁移文件路径，已按版本序排序）、disp（展示用目录前缀）。
# 输出：逐条 [FAIL]/[WARN]/[豁免] + 汇总；退出码 0/1。
# 必须以 LC_ALL=C 运行：扫描是字节级的（标识符/关键字全 ASCII），而 BSD awk 在
# UTF-8 locale 下遇到多字节序列会直接 "illegal byte sequence" 中止。

function trim(s) {
    while (s != "" && substr(s, 1, 1) == " ") s = substr(s, 2)
    while (s != "" && substr(s, length(s), 1) == " ") s = substr(s, 1, length(s) - 1)
    return s
}

# push 追加一个字符并记录它来自源文件哪一行（用于精确定位 file:line）。
# 空白折叠成单个空格，保证 token 边界稳定且偏移映射不被破坏。
function push(c, L) {
    if (c == " " || c == "\t" || c == "\r") {
        if (pend == "") return
        if (substr(pend, length(pend), 1) == " ") return
        c = " "
    }
    gpos++
    if (pend == "") stmt_start = gpos
    pend = pend toupper(c)
    pln[gpos] = L
}

function line_at(idx) {
    if (idx in pln) return pln[idx]
    return pln[stmt_start]
}

function stmt_line() { return line_at(stmt_start) }

function ident(t) {
    sub(/\(.*$/, "", t)
    gsub(/"/, "", t)
    gsub(/`/, "", t)
    gsub(/\[/, "", t)
    gsub(/\]/, "", t)
    return t
}

# tbl 表名归一化：在 ident 的基础上再去掉 SQLite 的 schema 前缀（main./temp./附加库名）。
# DROP TABLE main.users 与 DROP TABLE IF EXISTS "main"."users" 必须解析成同一个表名，
# 否则 do_drop 的 exists[] 查不到，破坏性 DDL 会静默漏检。
function tbl(t,   n) {
    t = ident(t)
    n = split(t, SP, ".")
    if (n > 1) return SP[n]
    return t
}

function is_artifact(t) { return (t ~ /(_NEW|_OLD|_BACKUP)$/) }

function strip_parens(x,   i, n, c, depth, out, q) {
    out = ""; depth = 0; q = 0; n = length(x)
    for (i = 1; i <= n; i++) {
        c = substr(x, i, 1)
        if (q) { if (c == "'") q = 0; continue }
        if (c == "'") { q = 1; continue }
        if (c == "(") { depth++; continue }
        if (c == ")") { depth--; continue }
        if (depth == 0) out = out c
    }
    return out
}

function short(s) {
    if (length(s) > 110) return substr(s, 1, 110) " …"
    return s
}

function why_of(rule) {
    if (rule == "drop_column")
        return "删列后旧二进制仍会读写该列；回滚只切 releases/current 软链、不回滚数据库，旧二进制运行时直接报错（回滚静默失效）。"
    if (rule == "rename_column")
        return "列改名后旧二进制的 SQL 仍按旧列名访问；回滚不回滚数据库，旧二进制运行时直接报错。"
    if (rule == "rename_table")
        return "把已存在的表改名后，旧二进制仍按旧表名访问；回滚不回滚数据库，旧二进制运行时直接报错。"
    if (rule == "drop_table")
        return "删除承载数据的表且本迁移内未重建同名表；回滚不回滚数据库，旧二进制访问该表即报错，数据已随迁移丢失。"
    if (rule == "rebuild_drops_column")
        return "重建表时丢掉了旧表已有的列；旧二进制仍会读写该列，回滚不回滚数据库，旧二进制运行时直接报错。"
    if (rule == "notnull_no_default")
        return "列被收紧/新增为 NOT NULL 且无 DEFAULT：旧二进制 INSERT 不提供该列，回滚后所有写入失败。"
    return ""
}

function fix_of() {
    return "迁移必须 additive-only（只加列/加表，见 docs/multisite_ops_design.md §6.3）：" \
        "用「加列 → 应用层双写/停用 → 后续版本再清理」过渡；" \
        "仅已发布的历史迁移可在本脚本的豁免表登记（需评审）。"
}

function report(dispf, basef, line, rule, obj, stmt,   key) {
    # 基线及之前的迁移不检查：项目未部署，这些是历史既成事实（0004 按设计
    # 整体移除 RBAC 四表）。逐条手写豁免理由是噪声——基线一行说清，且新增
    # 迁移永远落在基线之后、必然受检。
    # 只比 4 位版本号前缀：basef 是 "0025_x.sql"，整名与 "0025" 做字符串比较会
    # 得出 "0025_x.sql" > "0025"，基线内的迁移仍被检查（与本注释相反）。
    if (substr(basef, 1, 4) + 0 <= baseline + 0) {
        n_base++
        return
    }
    key = basef "|" rule "|" obj
    if (key in allow) {
        n_allow++
        printf "[豁免] %s:%d  %s  %s\n", dispf, line, rule, obj
        printf "       理由: %s\n", allow[key]
        return
    }
    n_fail++
    printf "[FAIL] %s:%d  %s  %s\n", dispf, line, rule, obj
    printf "       语句: %s\n", short(stmt)
    printf "       原因: %s\n", why_of(rule)
    printf "       修复: %s\n", fix_of()
}

function warn(dispf, line, msg) {
    n_warn++
    printf "[WARN] %s:%d  %s\n", dispf, line, msg
}

# ---------- 语句分类 ----------

function process(s,   W, n) {
    n = split(s, W, " ")
    if (n == 0) return
    if (W[1] == "CREATE") {
        if (n >= 3 && W[2] == "VIRTUAL" && W[3] == "TABLE") { do_virtual(s, W, n); return }
        if (n >= 3 && W[2] == "TABLE") { do_create(s, W, n, 3); return }
        if (n >= 4 && (W[2] == "TEMP" || W[2] == "TEMPORARY") && W[3] == "TABLE") {
            do_create(s, W, n, 4); return
        }
        return   # INDEX / VIEW / TRIGGER：不涉及列与表的数据丢失
    }
    if (W[1] == "ALTER" && n >= 3 && W[2] == "TABLE") { do_alter(s, W, n); return }
    if (W[1] == "DROP" && n >= 3 && W[2] == "TABLE") { do_drop(s, W, n); return }
    # PRAGMA / INSERT / UPDATE / DELETE / CREATE INDEX … 不改变表结构契约
}

function do_virtual(s, W, n,   t) {
    t = tbl(W[4])
    if (t == "") return
    if (pending[t] == 1) {
        warn(cur_disp, stmt_line(), "虚拟表 " t " 在本迁移内被重建，列保留无法静态校验，请人工确认")
        pending[t] = 0
    }
    exists[t] = 1
    created_in[t] = file_idx
    colknown[t] = 0
    ncols[t] = 0
}

function do_create(s, W, n, idx,   t, ifnot, i, body_ok) {
    ifnot = 0
    if (W[idx] == "IF" && W[idx + 1] == "NOT" && W[idx + 2] == "EXISTS") {
        ifnot = 1
        idx += 3
    }
    t = tbl(W[idx])
    if (t == "") return
    if (ifnot && exists[t]) return   # IF NOT EXISTS：结构不变

    # 重建检测：本迁移内先 DROP 了同名表，这里把表名补回来
    if (pending[t] == 1) {
        parse_body(s, t)
        check_rebuild(t, t, s)
        pending[t] = 0
        exists[t] = 1
        created_in[t] = file_idx
        return
    }
    if (W[idx + 1] == "AS") {   # CREATE TABLE … AS SELECT：列未知
        exists[t] = 1
        created_in[t] = file_idx
        colknown[t] = 0
        ncols[t] = 0
        return
    }
    parse_body(s, t)
    exists[t] = 1
    created_in[t] = file_idx
}

# parse_body 解析 CREATE TABLE 的列定义，写入 c* 系列数组。
function parse_body(s, t,   i0, n, i, depth, q, c, buf, pstart, np, j, part, T, k, name, def, d2) {
    ncols[t] = 0
    i0 = index(s, "(")
    if (i0 == 0) { colknown[t] = 0; return }
    n = length(s)
    depth = 0; q = 0; buf = ""; pstart = 0; np = 0
    for (i = i0; i <= n; i++) {
        c = substr(s, i, 1)
        if (q) { if (c == "'") q = 0; buf = buf c; continue }
        if (c == "'") { if (buf == "") pstart = i; q = 1; buf = buf c; continue }
        if (c == "(") {
            depth++
            if (depth == 1) { pstart = i + 1; continue }
            buf = buf c; continue
        }
        if (c == ")") {
            depth--
            if (depth == 0) { if (trim(buf) != "") { np++; PART[np] = trim(buf); PSTART[np] = pstart }; break }
            buf = buf c; continue
        }
        if (c == "," && depth == 1) {
            np++; PART[np] = trim(buf); PSTART[np] = pstart
            buf = ""; pstart = 0
            continue
        }
        if (buf == "" && c == " ") continue
        if (buf == "") pstart = i
        buf = buf c
    }
    for (j = 1; j <= np; j++) {
        part = PART[j]
        k = split(part, T, " ")
        if (k == 0) continue
        name = ident(T[1])
        if (name == "") continue
        if (name ~ /^(PRIMARY|UNIQUE|CHECK|FOREIGN|CONSTRAINT|EXCLUDE)$/) continue   # 表级约束
        def = ""
        for (i = 2; i <= k; i++) def = def (def == "" ? "" : " ") T[i]
        d2 = strip_parens(def)
        ncols[t]++
        cname[t, ncols[t]] = name
        cnn[t, name] = (index(d2, "NOT NULL") > 0) ? 1 : 0
        cdef[t, name] = (index(d2, "DEFAULT") > 0) ? 1 : 0
        cgpos[t, name] = stmt_start + PSTART[j] - 1
    }
    colknown[t] = 1
}

function do_alter(s, W, n,   t, c, idx, def, d2, nn, hd, k, T, i) {
    t = tbl(W[3])
    if (t == "") return

    if (W[4] == "RENAME" && W[5] == "COLUMN") {
        report(cur_disp, cur_base, stmt_line(), "rename_column", t "." ident(W[6]), s)
        return
    }
    if (W[4] == "RENAME" && W[5] == "TO") {
        do_rename_table(s, t, tbl(W[6]))
        return
    }
    # n >= 5：SQLite 允许省略 COLUMN（ALTER TABLE t DROP c），只认 n >= 6 会漏检。
    if (W[4] == "DROP" && n >= 5) {   # DROP COLUMN c / DROP c
        c = (W[5] == "COLUMN") ? ident(W[6]) : ident(W[5])
        if (c == "") return
        report(cur_disp, cur_base, stmt_line(), "drop_column", t "." c, s)
        return
    }
    if (W[4] == "ADD" && n >= 6) {
        idx = (W[5] == "COLUMN") ? 6 : 5
        c = ident(W[idx])
        if (c == "") return
        def = ""
        for (i = idx + 1; i <= n; i++) def = def (def == "" ? "" : " ") W[i]
        d2 = strip_parens(def)
        nn = (index(d2, "NOT NULL") > 0) ? 1 : 0
        hd = (index(d2, "DEFAULT") > 0) ? 1 : 0
        if (nn && !hd) {
            report(cur_disp, cur_base, stmt_line(), "notnull_no_default", t "." c, s)
        }
        if (!exists[t]) {
            exists[t] = 1
            created_in[t] = 0          # 来源未知：按「更早迁移已存在」保守处理
            colknown[t] = 0
            ncols[t] = 0
            return
        }
        if (!((t, c) in cnn)) {
            ncols[t]++
            cname[t, ncols[t]] = c
        }
        cnn[t, c] = nn
        cdef[t, c] = hd
        cgpos[t, c] = stmt_start + index(s, c) - 1
        return
    }
}

function do_rename_table(s, t, u,   i) {
    if (u == "") return
    if (created_in[t] > 0 && created_in[t] < file_idx) {
        # 归档式改名（<t> → <t>_old / <t>_backup）：按临时表放行，与 do_drop 的
        # is_artifact 口径一致（文件头「明确放行：*_new / *_old / *_backup 后缀的临时表」）。
        if (is_artifact(u)) {
            exists[t] = 0
            exists[u] = 1
            created_in[u] = file_idx
            colknown[u] = 0
            ncols[u] = 0
            return
        }
        report(cur_disp, cur_base, stmt_line(), "rename_table", t " -> " u, s)
        exists[t] = 0
        exists[u] = 1
        created_in[u] = file_idx
        colknown[u] = 0
        ncols[u] = 0
        return
    }
    if (pending[u] == 1) {   # 合法重建：<u>_new → u
        check_rebuild(u, t, s)
        pending[u] = 0
        copy_cols(t, u)
        exists[t] = 0
        exists[u] = 1
        created_in[u] = file_idx
        return
    }
    if (exists[u] == 1) {
        report(cur_disp, cur_base, stmt_line(), "rename_table", t " -> " u "（目标表已存在且本迁移内未先 DROP）", s)
        return
    }
    copy_cols(t, u)          # 本迁移内新建的临时表改名：放行
    exists[t] = 0
    exists[u] = 1
    created_in[u] = file_idx
}

function copy_cols(src, dst,   i, c) {
    ncols[dst] = ncols[src]
    colknown[dst] = colknown[src]
    for (i = 1; i <= ncols[src]; i++) {
        c = cname[src, i]
        cname[dst, i] = c
        cnn[dst, c] = cnn[src, c]
        cdef[dst, c] = cdef[src, c]
        cgpos[dst, c] = cgpos[src, c]
    }
}

function do_drop(s, W, n,   t, i, c) {
    if (W[3] == "IF" && W[4] == "EXISTS") t = tbl(W[5])
    else t = tbl(W[3])
    if (t == "") return
    if (!exists[t]) return            # 模型里不存在：无可校验的数据表
    if (is_artifact(t)) { exists[t] = 0; return }
    if (created_in[t] == file_idx) { exists[t] = 0; return }   # 本迁移内自建自删
    # 承载数据的表：先记快照，若本迁移内没把同名表补回来，文件结束时判 FAIL
    snapn[t] = ncols[t]
    snapknown[t] = colknown[t]
    for (i = 1; i <= ncols[t]; i++) {
        c = cname[t, i]
        sname[t, i] = c
        snn[t, c] = cnn[t, c]
        sdef[t, c] = cdef[t, c]
    }
    snapline[t] = stmt_line()
    snapstmt[t] = s
    snapdisp[t] = cur_disp
    snapbase[t] = cur_base
    pending[t] = 1
    exists[t] = 0
}

# check_rebuild(old, new, stmt): 比对 DROP 前的旧表快照与新表定义。
function check_rebuild(old, new, stmt,   i, c, line) {
    if (!snapknown[old] || !colknown[new]) {
        warn(snapdisp[old], snapline[old], "表 " old " 的重建无法静态校验列保留（旧表或新表结构未知），请人工确认")
        return
    }
    for (i = 1; i <= snapn[old]; i++) {
        c = sname[old, i]
        if (!((new, c) in cnn)) {
            report(snapdisp[old], snapbase[old], snapline[old], "rebuild_drops_column", old "." c, snapstmt[old])
            continue
        }
        if (cnn[new, c] == 1 && cdef[new, c] == 0 && (snn[old, c] == 0 || sdef[old, c] == 1)) {
            line = line_at(cgpos[new, c])
            report(cur_disp, cur_base, line, "notnull_no_default", old "." c, stmt)
        }
    }
    for (i = 1; i <= ncols[new]; i++) {
        c = cname[new, i]
        if ((old, c) in snn) continue
        if (cnn[new, c] == 1 && cdef[new, c] == 0) {
            line = line_at(cgpos[new, c])
            report(cur_disp, cur_base, line, "notnull_no_default", new "." c, stmt)
        }
    }
}

function settle_pending(   t) {
    for (t in pending) {
        if (pending[t] == 1) {
            report(snapdisp[t], snapbase[t], snapline[t], "drop_table", t, snapstmt[t])
            pending[t] = 0
        }
    }
}

# ---------- 词法扫描：去注释、按 ; 切语句 ----------

function scan(line, L,   n, i, c) {
    n = length(line)
    i = 1
    while (i <= n) {
        c = substr(line, i, 1)
        if (in_block) {
            if (c == "*" && substr(line, i + 1, 1) == "/") { in_block = 0; i += 2; continue }
            i++; continue
        }
        if (in_str) {
            push(c, L)
            if (c == "'") {
                if (substr(line, i + 1, 1) == "'") { push("'", L); i += 2; continue }
                in_str = 0
            }
            i++; continue
        }
        if (c == "-" && substr(line, i + 1, 1) == "-") break        # 行注释
        if (c == "/" && substr(line, i + 1, 1) == "*") { in_block = 1; i += 2; continue }
        if (c == "'") { in_str = 1; push(c, L); i++; continue }
        if (c == ";") { emit(); i++; continue }
        push(c, L)
        i++
    }
}

function emit(   s) {
    s = trim(pend)
    if (s != "") process(s)
    pend = ""
}

function read_file(f,   line, L, nb, P) {
    cur_file = f
    nb = split(f, P, "/")
    cur_base = P[nb]
    cur_disp = (disp == "" || disp == ".") ? cur_base : disp "/" cur_base
    file_idx++
    in_block = 0
    in_str = 0
    pend = ""
    L = 0
    while ((getline line < f) > 0) {
        L++
        scan(line, L)
    }
    close(f)
    emit()
    settle_pending()
}

BEGIN {
    n_fail = 0; n_warn = 0; n_allow = 0; n_base = 0
    file_idx = 0
    gpos = 0
    stmt_start = 1
    pend = ""

    # 历史豁免表：仅限已发布的历史迁移，新增条目必须评审。
    # 格式：<文件名>|<规则>|<对象>|<理由>，多行以换行分隔。
    al = ENVIRON["AIFORMLY_MIGRATION_ALLOWLIST"]
    if (al != "") {
        m = split(al, AL, "\n")
        for (i = 1; i <= m; i++) {
            if (AL[i] == "" || substr(AL[i], 1, 1) == "#") continue
            if (split(AL[i], F, "|") < 4) continue
            allow[F[1] "|" F[2] "|" toupper(F[3])] = F[4]
        }
    }

    nf = 0
    while ((getline p < listfile) > 0) {
        if (p == "") continue
        nf++
        FILES[nf] = p
    }
    close(listfile)

    printf "== 迁移破坏性 DDL 门禁（%d 个迁移）==\n", nf
    for (i = 1; i <= nf; i++) read_file(FILES[i])

    if (n_warn > 0) printf "\n警告 %d 项（结构未知，需人工确认）\n", n_warn
    if (n_base > 0) printf "基线（≤%s）内 %d 处破坏性 DDL 未检查（项目未部署，历史既成事实）\n", baseline, n_base
    if (n_allow > 0) printf "显式豁免 %d 项\n", n_allow
    if (n_fail > 0) {
        printf "\n门禁未通过：%d 处破坏性 DDL。回滚只切软链、不回滚数据库，破坏性迁移会让回滚静默失效。\n", n_fail
        exit 1
    }
    printf "门禁通过：基线（≤%s）之后的迁移均无破坏性 DDL（additive-only，回滚安全）\n", baseline
    exit 0
}
AWK

# 基线 = 最后一个「视为历史、不做破坏性检查」的迁移版本。
# 项目尚未部署，基线及之前的历史（如 0004 按设计整体移除 RBAC 四表）是既成事实，
# 不需要逐条手写豁免理由；基线**之后**的迁移（含当前最新 0026 与今后新增的）
# 必然受检。
# 注意比较只看 4 位零填充版本号前缀（awk 内 substr(basef,1,4)），不是整文件名：
# 整名 "0025_x.sql" > "0025" 会让基线内的迁移仍被检查，与上面的说明相反。
# 首次真正部署后若要放宽基线，必须评审——基线之后的历史已不可再改。
BASELINE="${AIFORMLY_MIGRATION_BASELINE:-0025}"
# 基线不可信时绝不静默放行：9999 / 25 之类会让门禁整体失效（全部迁移落入基线内）。
case "$BASELINE" in
    [0-9][0-9][0-9][0-9]) ;;
    *)
        echo "错误: AIFORMLY_MIGRATION_BASELINE 必须是 4 位零填充版本号（如 0025），当前为 '${BASELINE}'" >&2
        echo "      基线不可信时门禁拒绝放行（否则破坏性 DDL 会被整体跳过）。" >&2
        exit 2
        ;;
esac

# 显式豁免表：默认为空。基线之后的破坏性迁移不允许走这里，必须改写成 additive。
AIFORMLY_MIGRATION_ALLOWLIST="${AIFORMLY_MIGRATION_ALLOWLIST:-}"
export AIFORMLY_MIGRATION_ALLOWLIST

# LC_ALL=C：扫描是字节级的；BSD awk 在 UTF-8 locale 下遇多字节序列会直接中止。
LC_ALL=C awk -v listfile="$list" -v disp="$DISP" -v baseline="$BASELINE" -f "$prog"
