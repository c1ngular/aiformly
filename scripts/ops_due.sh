#!/bin/sh
# ops_due.sh —— 各站点授权/证书到期台账（只读，扫描 ops/sites/*/site.yaml）。
#
# 退出码采用 Nagios/Icinga 约定，使 cron 与任何监控系统都能直接消费，
# 且能区分「该提醒了」与「该动手了」——二元退出码做不到这一点
# （3 天后过期的 license 在二元方案里只能得到 exit 0）：
#
#   0 OK        无项目进入预警窗口
#   1 WARNING   有项目进入预警窗口
#   2 CRITICAL  有项目已过期或进入临界窗口
#   3 UNKNOWN   台账不可读 / 校验失败 / 无站点 / 日期无法解析
#
# 铁律：UNKNOWN 绝不降级为 OK。监控工具报「一切正常」而实际台账全坏，
# 比报错更危险——所以解析失败、校验失败、无站点、日期无法解析一律计入 UNKNOWN。
#
# UNKNOWN 与 CRITICAL 并存时 UNKNOWN 优先（exit 3）：台账本身不可读意味着
# 其余每一行都不可信——某个站点解析失败时，「另有站点 5 天后过期」这种结论
# 无法排除是同一批坏数据的产物。表格仍会完整打印全部可读行与 ↑ 提示，
# 人看得到细节；退出码只负责告诉监控「这份报告整体不可信」。
#
# 阈值（策略常量，理由见各行注释）：
#   license      预警 ≤90 天   临界 ≤14 天   （14 = 应用 GracePeriod，见 internal/license/manager.go）
#   HTTPS 证书   预警 ≤30 天   临界 ≤7 天    （过期立即断 TLS，无宽限）
#   CA 证书      预警 ≤90 天   临界 ≤30 天   （轮换需重建并重新分发 Windows 客户端，见 docs/multisite_ops_design.md §7）
#
# 行内分隔符用制表符（不是 |）：sitecfg 的 emitLine 拒绝一切控制字符
# （含 \t 与 \n），因此台账值里不可能出现制表符；而 client 这类自由文本
# 完全可能含 |，用 | 切分会让字段错位、把 CRITICAL 误判成 OK。
#
# 由 task license:due 薄封装调用；site.yaml 字段见 docs/license_design.md §7。

set -u

SITES_DIR="${1:-ops/sites}"

LIC_WARN=90;  LIC_CRIT=14
HTTPS_WARN=30; HTTPS_CRIT=7
CA_WARN=90;    CA_CRIT=30

# sitecfg_run <参数...>: 优先预编译二进制（运维机无需 Go 工具链），其次回落 go run。
sitecfg_run() {
    _root=$(CDPATH='' cd -- "$(dirname -- "$0")/.." && pwd) || return 1
    if [ -n "${AIFORMLY_SITECFG:-}" ]; then
        "$AIFORMLY_SITECFG" "$@"
    elif [ -x "$_root/bin/sitecfg" ]; then
        "$_root/bin/sitecfg" "$@"
    else
        (cd "$_root" && go run ./cmd/sitecfg "$@")
    fi
}

# valid_date 只接受 YYYY-MM-DD。生产 RHEL 的 GNU `date -d` 会接受 now / tomorrow /
# next monday 之类的相对串，把写错的日期伪装成合法日期，UNKNOWN 路径因此失效；
# sitecfg check 也卡同一格式（见 cmd/sitecfg/main.go 的 dateRE），这里再卡一次
# 是为了不依赖 sitecfg 二进制的版本。
valid_date() {
    case "$1" in
        [0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]) return 0 ;;
    esac
    return 1
}

# parse_epoch 日期 → epoch 秒；无法解析时输出空串（由调用方计入 UNKNOWN）。
# 不再用 `|| echo 0` 兜底：epoch 0 会算出 -20000 天，把「无法解析」
# 伪装成「已过期 20000 天」。
parse_epoch() {
    _e=$(date -j -f "%Y-%m-%d" "$1" "+%s" 2>/dev/null) || _e=""
    if [ -z "$_e" ]; then
        _e=$(date -d "$1" "+%s" 2>/dev/null) || _e=""
    fi
    printf '%s' "$_e"
}

unknowns=0

if [ ! -d "$SITES_DIR" ]; then
    echo "UNKNOWN: 未找到站点台账目录 ${SITES_DIR}"
    exit 3
fi

TAB=$(printf '\t')
# 当前时刻只取一次：逐行重算 date +%s 会让同一份台账在跨秒时算出不同天数。
now=$(date "+%s")

site_count=0
rows=""
for site_yaml in "$SITES_DIR"/*/site.yaml; do
    [ -f "$site_yaml" ] || continue
    site_count=$((site_count + 1))
    site=$(basename "$(dirname "$site_yaml")")
    # 先过 sitecfg check（类型 + 日期格式）：只跑 env 的话，写错的日期会被
    # GNU date -d 解析成某个「合法」日期，UNKNOWN 路径形同虚设。
    if ! sitecfg_run check --site "$site_yaml" >/dev/null; then
        echo "  ↑ ${site}: 台账校验失败（${site_yaml}）——计入 UNKNOWN" >&2
        unknowns=$((unknowns + 1))
        continue
    fi
    # 一次调用取全部台账字段（结构化解析，不再用 grep 逐字段捞）
    if ! SITECFG_ENV=$(sitecfg_run env --site "$site_yaml"); then
        echo "  ↑ ${site}: 台账解析失败（${site_yaml}）——计入 UNKNOWN" >&2
        unknowns=$((unknowns + 1))
        continue
    fi
    eval "$SITECFG_ENV"
    client=$SITE_CLIENT
    [ -n "$client" ] || client="$site"
    # 分隔符护栏：sitecfg 已拒绝控制字符，这里再挡一次（站点目录名不受 sitecfg 约束），
    # 避免任何字段错位把 CRITICAL 误判成 OK。
    case "${site}${client}" in
        *"$TAB"*)
            echo "  ↑ ${site}: 站点名/客户名含制表符，无法安全入表——计入 UNKNOWN" >&2
            unknowns=$((unknowns + 1))
            continue ;;
    esac

    for field in license_expires ca_expires https_expires; do
        case "$field" in
            license_expires) date=$SITE_LICENSE_EXPIRES; warn=$LIC_WARN;   crit=$LIC_CRIT ;;
            ca_expires)      date=$SITE_CERTS_CA_EXPIRES; warn=$CA_WARN;  crit=$CA_CRIT ;;
            https_expires)   date=$SITE_CERTS_HTTPS_EXPIRES; warn=$HTTPS_WARN; crit=$HTTPS_CRIT ;;
        esac
        [ -n "$date" ] || continue

        if ! valid_date "$date"; then
            echo "  ↑ ${site}: ${field} 日期格式非法（'${date}'，须为 YYYY-MM-DD）——计入 UNKNOWN" >&2
            unknowns=$((unknowns + 1))
            continue
        fi
        epoch=$(parse_epoch "$date")
        if [ -z "$epoch" ]; then
            echo "  ↑ ${site}: ${field} 日期无法解析（'${date}'）——计入 UNKNOWN" >&2
            unknowns=$((unknowns + 1))
            continue
        fi
        days=$(( (epoch - now) / 86400 ))

        if [ "$days" -lt 0 ]; then
            sev=CRITICAL
        elif [ "$days" -le "$crit" ]; then
            sev=CRITICAL
        elif [ "$days" -le "$warn" ]; then
            sev=WARNING
        else
            sev=OK
        fi
        # 必须用真实换行：双引号里的 \n 是字面量反斜杠 n，会让 sort 与 read 只处理一行
        rows="${rows}${date}${TAB}${days}${TAB}${site}${TAB}${client}${TAB}${field}${TAB}${sev}
"
    done
done

if [ "$site_count" -eq 0 ]; then
    echo "UNKNOWN: ${SITES_DIR} 下没有任何站点台账（site.yaml）"
    exit 3
fi

if [ -z "$rows" ]; then
    if [ "$unknowns" -gt 0 ]; then
        echo "UNKNOWN: ${unknowns} 项台账不可读/校验失败，其余站点无可用到期日期字段"
        exit 3
    fi
    echo "UNKNOWN: ${site_count} 个站点台账均无到期日期字段（license_expires/ca_expires/https_expires）"
    exit 3
fi

printf "%-12s %-7s %-14s %-16s %-16s %s\n" "DATE" "DAYS" "SITE" "CLIENT" "EVENT" "SEVERITY"
# LC_ALL=C：排序只用于稳定输出顺序，显式固定 locale，不让本地化影响比对。
printf "%s" "$rows" | LC_ALL=C sort | while IFS="$TAB" read -r date days site client field sev; do
    printf "%-12s %-7s %-14s %-16s %-16s %s\n" "$date" "$days" "$site" "$client" "$field" "$sev"
done

# 计数用 awk 单趟完成：管道进 while 会跑在子 shell，shell 变量赋值无法带回。
# 分隔符与渲染一致（制表符），且取 $NF（SEVERITY 恒为末列），即便字段错位也不会漏计。
counts=$(printf '%s' "$rows" | awk -F'\t' '
    $NF == "CRITICAL" { c++ }
    $NF == "WARNING"  { w++ }
    END { printf "%d %d", c + 0, w + 0 }')
crits=${counts%% *}
warns=${counts##* }

echo
echo "阈值：license 预警≤${LIC_WARN}d/临界≤${LIC_CRIT}d；HTTPS 预警≤${HTTPS_WARN}d/临界≤${HTTPS_CRIT}d；CA 预警≤${CA_WARN}d/临界≤${CA_CRIT}d"
echo "续期：task license:issue SITE=<站点>；证书轮换：task cert:rotate SITE=<站点> && task deploy:certs SITE=<站点>"

# UNKNOWN 优先于 CRITICAL：台账不可读时其余结论不可信（理由见文件头）。
if [ "$unknowns" -gt 0 ]; then
    echo "UNKNOWN ${unknowns} 项（台账不可读/校验失败/日期无法解析）、CRITICAL ${crits} 项、WARNING ${warns} 项 → exit 3"
    exit 3
fi
if [ "$crits" -gt 0 ]; then
    echo "CRITICAL ${crits} 项、WARNING ${warns} 项 → exit 2"
    exit 2
fi
if [ "$warns" -gt 0 ]; then
    echo "WARNING ${warns} 项 → exit 1"
    exit 1
fi
echo "全部正常 → exit 0"
exit 0
