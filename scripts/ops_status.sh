#!/bin/sh
# ops_status.sh —— 多站点巡检：台账 + SSH 探活合并表（拉模式，只读）。
#
# 背景：license 刻意离线（无 phone-home），站点健康靠供应商侧主动拉取。
# 扫描 ops/sites/*/site.yaml，输出每站点一行：
#   台账列（本地读取）：站点/客户/license 剩余天数/HTTPS 证书剩余天数/CA 证书剩余天数/台账版本
#   探活列（仅 deployed.host 非空时 SSH）：可达/服务状态/在线版本/最近备份
# 站点上下文（P0）：每站点优先 ops/sites/<站点>/cert.yaml（deploy 凭据）与
# server.yaml（服务路径），缺失时回落 config/。
#
# 判定与退出码（Nagios/Icinga 约定，与 ops_due.sh 逐项对齐，便于 cron 与监控系统消费）：
#   2 CRITICAL：deployed.host 非空但 SSH 不可达、远端服务非 active、
#               license/HTTPS/CA 已过期或进入临界窗口、站点配置解析失败
#   1 WARNING ：license ≤90 天 / HTTPS ≤30 天 / CA ≤90 天（启动续期或轮换）
#   3 UNKNOWN ：台账目录不存在、目录下没有任何 site.yaml、日期无法解析或格式非法
#               （绝不当作 OK）
#   0 OK      ：其余
# 阈值与 ops_due.sh 完全一致（license 预警≤90/临界≤14；HTTPS 预警≤30/临界≤7；
# CA 预警≤90/临界≤30），两个视图的严重度因此不会互相打架。
# UNKNOWN 与 CRITICAL 并存时 UNKNOWN 优先（与 ops_due.sh 同口径）：台账本身
# 不可读意味着其余结论不可信；表格仍完整打印全部行与 ↑ 提示，人看得到细节。
# deployed.host 为空 = 未部署站点，只报台账，不影响退出码。
# 由 task ops:status 薄封装调用；site.yaml 字段见 docs/license_design.md §7。

set -u

SITES_DIR="${1:-ops/sites}"

# 阈值：与 ops_due.sh 保持一致（改动请同步两处与 docs/ops_manual.md §2）。
LIC_WARN=90;   LIC_CRIT=14
HTTPS_WARN=30; HTTPS_CRIT=7
CA_WARN=90;    CA_CRIT=30

# 当前时刻只取一次：逐次重算 date +%s 会让同一份台账在跨秒时算出不同天数。
NOW=$(date "+%s")

# ---------- 配置解析（统一走 cmd/sitecfg：结构化解析 + 单引号安全输出） ----------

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

# 站点上下文解析（P0）：每站点优先 ops/sites/<站点>/{cert.yaml,server.yaml}，
# 缺失时回落 config/。deploy 凭据取站点 cert.yaml deploy 段；
# 服务路径取站点（或缺省）server.yaml。
CERT_CONFIG="config/cert.yaml"
SERVER_CONFIG="config/server.yaml"

# site_env <site.yaml> <cert.yaml> <server.yaml>: 一次调用取全部字段并 eval。
# 失败 return 2（配置不可读/解析失败，详情已打印到 stderr）。
site_env() {
    SITECFG_ENV=$(sitecfg_run env --cert "$2" --server "$3" --site "$1") || return 2
    eval "$SITECFG_ENV"
}

# site_probe <host>: SSH 探活，输出 "svc|ver|last"（字段取自已 eval 的 site_env）。
# 输出为空 = 不可达；exit 非 0 = 巡检配置错误（详情已打印到 stderr）。
site_probe() {
    host="$1"
    p_key=${DEPLOY_KEY/#\~/$HOME}
    if [ -z "$DEPLOY_USER" ] || [ -z "$p_key" ]; then
        echo "site $site: cert.yaml deploy 段缺少 user/ssh_key（${cy}）" >&2
        return 2
    fi
    if [ -z "$SVC_NAME" ] || [ -z "$SVC_USER" ] || [ -z "$APP_DIR" ] || [ -z "$BACKUP_DIR" ]; then
        echo "site $site: server.yaml 缺少 service.name/service.user/directories.application/directories.backups（${sy}）" >&2
        return 2
    fi

    opts="-o BatchMode=yes -o ConnectTimeout=5 -p ${DEPLOY_PORT:-22} -i $p_key"
    # 值一律经 printf %q 引用后再拼进远端脚本（与 site_maintain.sh 一致）：
    # sitecfg 的 checkAbsDir 只拒绝空白与 ..，不拒绝单引号等 shell 元字符，
    # 直接把 server.yaml 的值插值进单引号命令串就是命令注入面。
    _q_svc=$(printf '%q' "$SVC_NAME")
    _q_user=$(printf '%q' "$SVC_USER")
    _q_ver=$(printf '%q' "$APP_DIR/current/VERSION")
    _q_bkp=$(printf '%q' "$BACKUP_DIR")
    cat <<EOF | ssh $opts "$DEPLOY_USER@$host" 'sh -s' 2>/dev/null
svc=\$(systemctl is-active $_q_svc 2>/dev/null || echo inactive)
ver=\$(tr -d ' \t\n' < $_q_ver 2>/dev/null || echo '?')
last=\$(sudo -n runuser -u $_q_user -- ls -t $_q_bkp 2>/dev/null | head -1 || true)
printf '%s|%s|%s\n' "\$svc" "\$ver" "\$last"
EOF
}

# days_until <YYYY-MM-DD>: 剩余整数天数；格式非法或解析失败 return 1（调用方计入 UNKNOWN）。
# 先卡格式再解析：生产 RHEL 的 GNU `date -d` 接受 now/tomorrow/next monday 等相对串，
# 会把写错的日期伪装成合法日期，让 UNKNOWN 路径失效。
days_until() {
    case "$1" in
        [0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]) ;;
        *) return 1 ;;
    esac
    epoch=$(date -j -f "%Y-%m-%d" "$1" "+%s" 2>/dev/null || date -d "$1" "+%s" 2>/dev/null) || return 1
    [ -n "$epoch" ] || return 1
    echo $(( (epoch - NOW) / 86400 ))
}

# days_cell <日期> <warn阈值> <crit阈值>: 输出 "过期N天!" / "N天!"（临界窗口）/
# "N天~"（预警窗口）/ "N天"；空日期输出 "-"；日期不可解析输出 "日期?" 并 return 1。
# "!" = CRITICAL（已过期或进入临界窗口，含当天到期 days==0），"~" = WARNING。
days_cell() {
    d="$1"; warn="$2"; crit="$3"
    [ -n "$d" ] || { printf '%s' "-"; return 0; }
    if ! n=$(days_until "$d"); then
        printf '%s' "日期?"
        return 1
    fi
    if [ "$n" -lt 0 ]; then
        printf '%s' "过期$((-n))天!"
    elif [ "$n" -le "$crit" ]; then
        printf '%s' "${n}天!"
    elif [ "$n" -le "$warn" ]; then
        printf '%s' "${n}天~"
    else
        printf '%s' "${n}天"
    fi
    return 0
}

# ---------- 主流程 ----------

if [ ! -d "$SITES_DIR" ]; then
    echo "UNKNOWN: 未找到站点台账目录 ${SITES_DIR}（ops/sites 尚无站点）"
    exit 3
fi

# 只数真实的 site.yaml：目录非空但只有 .gitkeep/无关文件时必须判 UNKNOWN，
# 否则空台账会静默通过巡检并报「全部正常」。
site_count=0
for site_yaml in "$SITES_DIR"/*/site.yaml; do
    [ -f "$site_yaml" ] || continue
    site_count=$((site_count + 1))
done
if [ "$site_count" -eq 0 ]; then
    echo "UNKNOWN: ${SITES_DIR} 下没有任何站点台账（site.yaml）"
    exit 3
fi

echo "== 多站点巡检（$(date "+%F %T")）=="
echo "探活凭据: 每站点优先 ops/sites/<站点>/cert.yaml，缺省回落 config/cert.yaml（host 以台账 deployed.host 为准）"
echo "标记: ! = 已过期或进入临界窗口（license ≤${LIC_CRIT} 天 / HTTPS ≤${HTTPS_CRIT} 天 / CA ≤${CA_CRIT} 天）；~ = 预警窗口（license ≤${LIC_WARN} 天 / HTTPS ≤${HTTPS_WARN} 天 / CA ≤${CA_WARN} 天）"
echo
printf "%-14s %-10s %-4s %-8s %-16s %-10s %-10s %-10s %s\n" \
    "SITE" "CLIENT" "可达" "服务" "版本(在线/台账)" "LICENSE" "HTTPS证书" "CA证书" "最近备份"

fails=0
warns=0
unknowns=0
for site_yaml in "$SITES_DIR"/*/site.yaml; do
    [ -f "$site_yaml" ] || continue
    site=$(basename "$(dirname "$site_yaml")")
    site_dir=$(dirname "$site_yaml")
    cy="$site_dir/cert.yaml"; [ -f "$cy" ] || cy="$CERT_CONFIG"
    sy="$site_dir/server.yaml"; [ -f "$sy" ] || sy="$SERVER_CONFIG"

    if ! site_env "$site_yaml" "$cy" "$sy"; then
        printf "%-14s %-10s %-4s %-8s %-16s %-10s %-10s %-10s %s\n" \
            "$site" "-" "NO" "?" "?" "-" "-" "-" "?"
        echo "  ↑ $site: 站点配置解析失败（见上方提示）"
        fails=$((fails+1))
        continue
    fi

    client=$SITE_CLIENT; [ -n "$client" ] || client="$site"
    lic=$SITE_LICENSE_EXPIRES
    https=$SITE_CERTS_HTTPS_EXPIRES
    ca=$SITE_CERTS_CA_EXPIRES
    ver_ledger=$SITE_DEPLOYED_VERSION
    host=$SITE_DEPLOYED_HOST

    # 日期不可解析/格式非法 = UNKNOWN（绝不静默降级为 OK）
    if ! lic_cell=$(days_cell "$lic" "$LIC_WARN" "$LIC_CRIT"); then
        echo "  ↑ $site: license_expires 日期无法解析或格式非法（'${lic}'，须为 YYYY-MM-DD）——计入 UNKNOWN"
        unknowns=$((unknowns+1))
    fi
    if ! https_cell=$(days_cell "$https" "$HTTPS_WARN" "$HTTPS_CRIT"); then
        echo "  ↑ $site: certs.https_expires 日期无法解析或格式非法（'${https}'，须为 YYYY-MM-DD）——计入 UNKNOWN"
        unknowns=$((unknowns+1))
    fi
    if ! ca_cell=$(days_cell "$ca" "$CA_WARN" "$CA_CRIT"); then
        echo "  ↑ $site: certs.ca_expires 日期无法解析或格式非法（'${ca}'，须为 YYYY-MM-DD）——计入 UNKNOWN"
        unknowns=$((unknowns+1))
    fi
    # 台账层面的临界/过期（无论是否已部署）都计 FAIL
    case "$lic_cell" in *"!") echo "  ↑ $site: license 已过期或进入临界窗口（≤${LIC_CRIT} 天）"; fails=$((fails+1));; esac
    case "$https_cell" in *"!") echo "  ↑ $site: HTTPS 证书已过期或进入临界窗口（≤${HTTPS_CRIT} 天）"; fails=$((fails+1));; esac
    case "$ca_cell" in *"!") echo "  ↑ $site: CA 证书已过期或进入临界窗口（≤${CA_CRIT} 天）"; fails=$((fails+1));; esac
    case "$lic_cell" in *"~") warns=$((warns+1));; esac
    case "$https_cell" in *"~") warns=$((warns+1));; esac
    case "$ca_cell" in *"~") warns=$((warns+1));; esac
    [ -n "$ver_ledger" ] || ver_ledger="-"

    if [ -z "$host" ]; then
        # 未部署站点：只报台账
        printf "%-14s %-10s %-4s %-8s %-16s %-10s %-10s %-10s %s\n" \
            "$site" "$client" "-" "-" "-" "$lic_cell" "$https_cell" "$ca_cell" "-"
        echo "  ↑ $site: 未部署（deployed.host 为空），仅台账"
        continue
    fi

    result=$(site_probe "$host")
    probe_rc=$?
    # 只有 site_probe 显式 return 2 才是配置错误；ssh 不可达（退出码 255）走下面的
    # "探活失败"分支，否则不可达会被误报成配置错误，掩盖真实原因。
    if [ "$probe_rc" -eq 2 ]; then
        printf "%-14s %-10s %-4s %-8s %-16s %-10s %-10s %-10s %s\n" \
            "$site" "$client" "NO" "?" "?" "$lic_cell" "$https_cell" "$ca_cell" "?"
        echo "  ↑ $site: 巡检配置错误（见上方提示）"
        fails=$((fails+1))
        continue
    fi
    if [ -z "$result" ]; then
        printf "%-14s %-10s %-4s %-8s %-16s %-10s %-10s %-10s %s\n" \
            "$site" "$client" "NO" "?" "?" "$lic_cell" "$https_cell" "$ca_cell" "?"
        echo "  ↑ $site ($host): SSH 探活失败（不可达或凭据问题）"
        fails=$((fails+1))
        continue
    fi
    svc=$(printf '%s' "$result" | cut -d'|' -f1)
    ver_live=$(printf '%s' "$result" | cut -d'|' -f2)
    last_backup=$(printf '%s' "$result" | cut -d'|' -f3)
    [ -n "$last_backup" ] || last_backup="-"

    ver_cell="$ver_live"
    [ "$ver_ledger" != "-" ] && ver_cell="$ver_live/$ver_ledger"
    printf "%-14s %-10s %-4s %-8s %-16s %-10s %-10s %-10s %s\n" \
        "$site" "$client" "yes" "$svc" "$ver_cell" "$lic_cell" "$https_cell" "$ca_cell" "$last_backup"

    [ "$svc" = "active" ] || { echo "  ↑ $site ($host): 服务非 active（${svc}）"; fails=$((fails+1)); }
done

echo
[ "$warns" -gt 0 ] && echo "WARNING $warns 项（~ 标记：license ≤${LIC_WARN} 天请启动续期，HTTPS ≤${HTTPS_WARN} 天 / CA ≤${CA_WARN} 天请轮换）"
# UNKNOWN 优先于 CRITICAL：台账不可读时其余结论不可信（理由见文件头）。
if [ "$unknowns" -gt 0 ]; then
    echo "UNKNOWN $unknowns 项（日期无法解析或格式非法）、CRITICAL $fails 项、WARNING $warns 项 → exit 3"
    exit 3
fi
if [ "$fails" -gt 0 ]; then
    echo "CRITICAL $fails 项（见 ↑）→ exit 2"
    exit 2
fi
if [ "$warns" -gt 0 ]; then
    echo "→ exit 1"
    exit 1
fi
echo "全部正常 → exit 0"
exit 0
