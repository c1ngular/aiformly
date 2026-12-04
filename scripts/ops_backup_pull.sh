#!/bin/sh
# ops_backup_pull.sh —— 拉回站点备份归档到 ops/backups/<站点>/（只读远端，本地落盘）。
# 用法: ops_backup_pull.sh [站点]      # 缺省拉取全部已部署站点
#
# 远端通过既有 sudoers 白名单内的 runuser 以服务用户身份打包 backup 目录
# （不扩大白名单）：sudo runuser -u <svc_user> -- /usr/bin/tar -C <backup_dir> -czf - .
# 站点上下文解析同 ops_status.sh（站点 cert.yaml/server.yaml 优先，回落 config/）。
# P1 任务见 docs/multisite_ops_design.md §7.4；由 task ops:backup:pull 薄封装调用。
set -u
cd "$(dirname "$0")/.."

SITES_DIR="ops/sites"
CERT_CONFIG="config/cert.yaml"
SERVER_CONFIG="config/server.yaml"

# yq_field <点分路径> <yaml文件>: 标量值（基于缩进的通用解析，与 ops_status.sh 同源）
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

# pull_site <site.yaml>: 拉取单站备份归档；失败 return 1
pull_site() {
    site_yaml="$1"
    site_dir=$(dirname "$site_yaml")
    site=$(basename "$site_dir")

    host=$(yq_field deployed.host "$site_yaml")
    if [ -z "$host" ]; then
        echo "  - $site: 未部署（deployed.host 为空），跳过"
        return 0
    fi

    cy="$site_dir/cert.yaml"; [ -f "$cy" ] || cy="$CERT_CONFIG"
    sy="$site_dir/server.yaml"; [ -f "$sy" ] || sy="$SERVER_CONFIG"

    p_user=$(yq_field deploy.user "$cy")
    p_port=$(yq_field deploy.port "$cy")
    p_key=$(yq_field deploy.ssh_key "$cy"); p_key=${p_key/#\~/$HOME}
    if [ -z "$p_user" ] || [ -z "$p_key" ]; then
        echo "  - $site: [fail] cert.yaml deploy 段缺少 user/ssh_key（$cy）"
        return 1
    fi
    svcuser=$(yq_field service.user "$sy")
    bakdir=$(yq_field directories.backups "$sy")
    if [ -z "$svcuser" ] || [ -z "$bakdir" ]; then
        echo "  - $site: [fail] server.yaml 缺少 service.user / directories.backups（$sy）"
        return 1
    fi

    opts="-o BatchMode=yes -o ConnectTimeout=10 -p ${p_port:-22} -i $p_key"
    out_dir="$SITES_DIR/../backups/$site"
    mkdir -p "$out_dir"
    out="$out_dir/$(date "+%Y%m%dT%H%M%S").tar.gz"
    echo "  - $site ($host) → $out"
    if ! ssh $opts "$p_user@$host" \
            "sudo runuser -u '$svcuser' -- /usr/bin/tar -C '$bakdir' -czf - ." > "$out"; then
        rm -f "$out"
        echo "    [fail] SSH 拉取失败"
        return 1
    fi
    if ! gzip -t "$out" 2>/dev/null; then
        rm -f "$out"
        echo "    [fail] 归档完整性校验失败"
        return 1
    fi
    n=$(tar -tzf "$out" | grep -c . || true)
    echo "    [ok] $(du -h "$out" | cut -f1 | tr -d '\t') / $n 个文件（远端 $bakdir）"
}

fails=0
if [ $# -ge 1 ] && [ -n "$1" ]; then
    [ -f "$SITES_DIR/$1/site.yaml" ] || { echo "错误: 未找到站点 $1（ops/sites/$1/site.yaml）"; exit 2; }
    pull_site "$SITES_DIR/$1/site.yaml" || fails=$((fails+1))
else
    if [ ! -d "$SITES_DIR" ] || [ -z "$(ls "$SITES_DIR" 2>/dev/null)" ]; then
        echo "未找到站点台账目录 $SITES_DIR（ops/sites 尚无站点）"
        exit 0
    fi
    for site_yaml in "$SITES_DIR"/*/site.yaml; do
        [ -f "$site_yaml" ] || continue
        pull_site "$site_yaml" || fails=$((fails+1))
    done
fi

if [ "$fails" -gt 0 ]; then
    echo "拉取失败 $fails 个站点"
    exit 1
fi
echo "拉取完成（归档于 ops/backups/<站点>/，请按异地备份策略存放）"
