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

# pull_site <site.yaml>: 拉取单站备份归档；失败 return 1
pull_site() {
    site_yaml="$1"
    site_dir=$(dirname "$site_yaml")
    site=$(basename "$site_dir")

    cy="$site_dir/cert.yaml"; [ -f "$cy" ] || cy="$CERT_CONFIG"
    sy="$site_dir/server.yaml"; [ -f "$sy" ] || sy="$SERVER_CONFIG"

    # 一次调用取全部字段（台账 + 部署凭据 + 服务路径），eval 后按变量消费
    if ! SITECFG_ENV=$(sitecfg_run env --cert "$cy" --server "$sy" --site "$site_yaml"); then
        echo "  - $site: [fail] 站点配置解析失败（$site_yaml / $cy / ${sy}）"
        return 1
    fi
    eval "$SITECFG_ENV"

    host=$SITE_DEPLOYED_HOST
    if [ -z "$host" ]; then
        echo "  - $site: 未部署（deployed.host 为空），跳过"
        return 0
    fi

    p_key=${DEPLOY_KEY/#\~/$HOME}
    if [ -z "$DEPLOY_USER" ] || [ -z "$p_key" ]; then
        echo "  - $site: [fail] cert.yaml deploy 段缺少 user/ssh_key（${cy}）"
        return 1
    fi
    if [ -z "$SVC_USER" ] || [ -z "$BACKUP_DIR" ]; then
        echo "  - $site: [fail] server.yaml 缺少 service.user / directories.backups（${sy}）"
        return 1
    fi

    opts="-o BatchMode=yes -o ConnectTimeout=10 -p ${DEPLOY_PORT:-22} -i $p_key"
    out_dir="$SITES_DIR/../backups/$site"
    mkdir -p "$out_dir"
    out="$out_dir/$(date "+%Y%m%dT%H%M%S").tar.gz"
    echo "  - $site ($host) → $out"
    # 先在远端落盘成 tar.gz 再 cat 出来（两阶段）：实测 `sudo runuser → tar -czf -`
    # 直接流式输出时，sudo/runuser/ssh 链路会在 gzip 流尾部附加 NUL 填充，
    # 导致本地 gzip -t 误判「归档完整性校验失败」；落盘后单写者流式回传无此问题。
    if ! printf '%s\n' \
            "set -eu" \
            't=$(mktemp /tmp/aiformly-pull.XXXXXX)' \
            "trap 'rm -f \"\$t\"' EXIT" \
            "tar -C '$BACKUP_DIR' -czf \"\$t\" . && cat \"\$t\"" \
            | ssh $opts "$DEPLOY_USER@$host" \
                "sudo runuser -u '$SVC_USER' -- sh -s" > "$out"; then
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
    echo "    [ok] $(du -h "$out" | cut -f1 | tr -d '\t') / $n 个文件（远端 ${BACKUP_DIR}）"
}

fails=0
if [ $# -ge 1 ] && [ -n "$1" ]; then
    [ -f "$SITES_DIR/$1/site.yaml" ] || { echo "错误: 未找到站点 $1（ops/sites/$1/site.yaml）"; exit 2; }
    pull_site "$SITES_DIR/$1/site.yaml" || fails=$((fails+1))
else
    if [ ! -d "$SITES_DIR" ] || [ -z "$(ls "$SITES_DIR" 2>/dev/null)" ]; then
        echo "未找到站点台账目录 ${SITES_DIR}（ops/sites 尚无站点）"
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
