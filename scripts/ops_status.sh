#!/bin/sh
# ops_status.sh —— 多站点巡检：台账 + SSH 探活合并表（拉模式，只读）。
#
# 背景：license 刻意离线（无 phone-home），站点健康靠供应商侧主动拉取。
# 扫描 ops/sites/*/site.yaml，输出每站点一行：
#   台账列（本地读取）：站点/客户/license 剩余天数/HTTPS 证书剩余天数/台账版本
#   探活列（仅 deployed.host 非空时 SSH）：可达/服务状态/在线版本/最近备份
# 站点上下文（P0）：每站点优先 ops/sites/<站点>/cert.yaml（deploy 凭据）与
# server.yaml（服务路径），缺失时回落 config/。
#
# 判定：
#   FAIL（累计 → exit 1）：deployed.host 非空但 SSH 不可达、远端服务非 active、
#                         license/HTTPS 证书已过期
#   WARN（仅提示）：license 剩余 ≤90 天（启动续期）、证书剩余 ≤30 天
#   deployed.host 为空 = 未部署站点，只报台账，不影响退出码。
# 由 task ops:status 薄封装调用；site.yaml 字段见 docs/license_design.md §7。

set -u

SITES_DIR="${1:-ops/sites}"

# ---------- 配置解析（与 deploy_ssh.sh 同源的最小子集） ----------

# yq_field <点分路径> <yaml文件>: 标量值（基于缩进的通用解析）
yq_field() {
    want="$1"
    awk -v want="$want" '
        function full() { s=path[1]; for (i=2; i<=n; i++) s=s"."path[i]; return s }
        {
            if ($0 ~ /^[ \t]*#/ || $0 !~ /:/) next
            match($0, /^[ \t]*/); indent=RLENGTH
            key=$0; sub(/^[ \t]*/, "", key); sub(/:.*/, "", key)
            while (n > 0 && ind[n] >= indent) n--
            rest=$0; sub(/^[ \t]*[^:]+:[ \t]*/, "", rest); sub(/[ \t]*#.*/, "", rest); gsub(/"/, "", rest)
            path[++n]=key; ind[n]=indent
            if (full() == want && rest != "") { print rest; exit }
        }
    ' "$2"
}

# 站点上下文解析（P0）：每站点优先 ops/sites/<站点>/{cert.yaml,server.yaml}，
# 缺失时回落 config/。deploy 凭据取站点 cert.yaml deploy 段；
# 服务路径取站点（或缺省）server.yaml。
CERT_CONFIG="config/cert.yaml"
SERVER_CONFIG="config/server.yaml"

# site_probe <site_yaml> <host>: SSH 探活，输出 "svc|ver|last"。
# 输出为空 = 不可达；exit 非 0 = 巡检配置错误（详情已打印到 stderr）。
site_probe() {
    site_yaml="$1"
    host="$2"
    site_dir=$(dirname "$site_yaml")

    cy="$site_dir/cert.yaml"; [ -f "$cy" ] || cy="$CERT_CONFIG"
    sy="$site_dir/server.yaml"; [ -f "$sy" ] || sy="$SERVER_CONFIG"

    p_user=$(yq_field deploy.user "$cy")
    p_port=$(yq_field deploy.port "$cy")
    p_key=$(yq_field deploy.ssh_key "$cy"); p_key=${p_key/#\~/$HOME}
    if [ -z "$p_user" ] || [ -z "$p_key" ]; then
        echo "site $site: cert.yaml deploy 段缺少 user/ssh_key（$cy）" >&2
        return 2
    fi

    svc=$(yq_field service.name "$sy")
    svcuser=$(yq_field service.user "$sy")
    appdir=$(yq_field directories.application "$sy")
    bakdir=$(yq_field directories.backups "$sy")

    opts="-o BatchMode=yes -o ConnectTimeout=5 -p ${p_port:-22} -i $p_key"
    printf '%s\n' "$(cat <<EOF
svc=\$(systemctl is-active '$svc' 2>/dev/null || echo inactive)
ver=\$(tr -d ' \t\n' < '$appdir/current/VERSION' 2>/dev/null || echo '?')
last=\$(sudo -n runuser -u '$svcuser' -- ls -t '$bakdir' 2>/dev/null | head -1 || true)
printf '%s|%s|%s\n' "\$svc" "\$ver" "\$last"
EOF
)" | ssh $opts "$p_user@$host" 'sh -s' 2>/dev/null
}

# days_until <YYYY-MM-DD>: 剩余整数天数；解析失败输出空
days_until() {
    epoch=$(date -j -f "%Y-%m-%d" "$1" "+%s" 2>/dev/null || date -d "$1" "+%s" 2>/dev/null) || return 1
    [ -n "$epoch" ] || return 1
    echo $(( (epoch - $(date "+%s")) / 86400 ))
}

# days_cell <日期> [warn阈值]: 输出 "剩余N天/d+M/过期N天/d-M"；空日期输出 "-",
# 输出末尾以 "!" 标记过期
days_cell() {
    d="$1"; warn="${2:-30}"
    [ -n "$d" ] || { printf '%s' "-"; return; }
    n=$(days_until "$d") || { printf '%s' "日期?"; return; }
    if [ "$n" -lt 0 ]; then
        printf '%s' "过期$((-n))天!"
    else
        printf '%s' "${n}天"
        [ "$n" -le "$warn" ] && printf '%s' "~"
    fi
}

# ---------- 主流程 ----------

if [ ! -d "$SITES_DIR" ] || [ -z "$(ls "$SITES_DIR" 2>/dev/null)" ]; then
    echo "未找到站点台账目录 $SITES_DIR（ops/sites 尚无站点）"
    exit 0
fi

echo "== 多站点巡检（$(date "+%F %T")）=="
echo "探活凭据: 每站点优先 ops/sites/<站点>/cert.yaml，缺省回落 config/cert.yaml（host 以台账 deployed.host 为准）"
echo
printf "%-14s %-10s %-4s %-8s %-16s %-10s %-10s %s\n" \
    "SITE" "CLIENT" "可达" "服务" "版本(在线/台账)" "LICENSE" "HTTPS证书" "最近备份"

fails=0
warns=0
for site_yaml in "$SITES_DIR"/*/site.yaml; do
    [ -f "$site_yaml" ] || continue
    site=$(basename "$(dirname "$site_yaml")")
    client=$(yq_field client "$site_yaml"); [ -n "$client" ] || client="$site"
    lic=$(yq_field license_expires "$site_yaml")
    https=$(yq_field certs.https_expires "$site_yaml")
    ver_ledger=$(yq_field deployed.version "$site_yaml")
    host=$(yq_field deployed.host "$site_yaml")

    lic_cell=$(days_cell "$lic" 90); case "$lic_cell" in *"~") warns=$((warns+1));; esac
    https_cell=$(days_cell "$https" 30); case "$https_cell" in *"~") warns=$((warns+1));; esac
    # 台账层面的过期（无论是否已部署）都计 FAIL
    case "$lic_cell" in *"!") echo "  ↑ $site: license 已过期"; fails=$((fails+1));; esac
    case "$https_cell" in *"!") echo "  ↑ $site: HTTPS 证书已过期"; fails=$((fails+1)); esac
    [ -n "$ver_ledger" ] || ver_ledger="-"

    if [ -z "$host" ]; then
        # 未部署站点：只报台账
        printf "%-14s %-10s %-4s %-8s %-16s %-10s %-10s %s\n" \
            "$site" "$client" "-" "-" "-" "$lic_cell" "$https_cell" "-"
        echo "  ↑ $site: 未部署（deployed.host 为空），仅台账"
        continue
    fi

    result=$(site_probe "$site_yaml" "$host")
    if [ $? -ne 0 ]; then
        printf "%-14s %-10s %-4s %-8s %-16s %-10s %-10s %s\n" \
            "$site" "$client" "NO" "?" "?" "$lic_cell" "$https_cell" "?"
        echo "  ↑ $site: 巡检配置错误（见上方提示）"
        fails=$((fails+1))
        continue
    fi
    if [ -z "$result" ]; then
        printf "%-14s %-10s %-4s %-8s %-16s %-10s %-10s %s\n" \
            "$site" "$client" "NO" "?" "?" "$lic_cell" "$https_cell" "?"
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
    printf "%-14s %-10s %-4s %-8s %-16s %-10s %-10s %s\n" \
        "$site" "$client" "yes" "$svc" "$ver_cell" "$lic_cell" "$https_cell" "$last_backup"

    [ "$svc" = "active" ] || { echo "  ↑ $site ($host): 服务非 active（$svc）"; fails=$((fails+1)); }
done

echo
[ "$warns" -gt 0 ] && echo "警告 $warns 项（~ 标记：license ≤90 天请启动续期，证书 ≤30 天请轮换）"
if [ "$fails" -gt 0 ]; then
    echo "异常 $fails 项（见 ↑），exit 1"
    exit 1
fi
echo "全部正常"
