#!/bin/sh
# site_batch.sh —— SITE=all 只读批量：逐站点跑只读动词，输出每站点一行，任意站点失败 exit 1；
# 台账不可读（无站点 / 某站点 site.yaml 解析失败）exit 3（UNKNOWN）。
#
# 覆盖 docs/multisite_ops_design.md §5 的「SITE=all 批量（仅只读动词）」中需要逐站点
# 上下文的两个动词：deploy:status（单站深查）与 deploy:verify（部署后校验）。
# ops:status / license:due / ops:backup:pull 本身就是全站点视图，无需本脚本。
#
# 只读保证：只调用 deploy_ssh.sh 的 status / verify（远端只读：systemctl is-active、
# 读 VERSION、openssl 读在线证书、curl /api/health、ls 备份目录、sshd -T、firewall-cmd
# --query-rich-rule），不做任何变更；不调用 app/certs/config/backup/rollback。
#
# 用法: site_batch.sh <status|verify> [透传给 deploy_ssh.sh 的参数，如 --dry-run]
# 退出码：0 全部成功或跳过；1 有站点失败；2 用法错误；
#         3 UNKNOWN：台账目录不存在 / 没有任何 site.yaml / 某站点台账无法解析
#         （与 ops_due.sh、ops_status.sh 同口径：台账不可读绝不降级为 OK，UNKNOWN 优先）。
set -u
cd "$(dirname "$0")/.." || exit 2

usage() {
    awk 'NR>=2 && /^set -u$/{exit} NR>=2' "$0" | sed 's/^# \{0,1\}//'
}

VERB="${1:-}"
case "$VERB" in
    status|verify) ;;
    -h|--help) usage; exit 0 ;;
    *) echo "用法: site_batch.sh <status|verify> [参数...]" >&2; exit 2 ;;
esac
shift

SITES_DIR="${AIFORMLY_SITES_DIR:-ops/sites}"

# sitecfg_run <参数...>: 优先预编译二进制，其次回落 go run（只读，用于读台账 deployed.host）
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

if [ ! -d "$SITES_DIR" ]; then
    echo "UNKNOWN: 未找到站点台账目录 ${SITES_DIR}（尚无站点）"
    exit 3
fi

sites=""
for site_yaml in "$SITES_DIR"/*/site.yaml; do
    [ -f "$site_yaml" ] || continue
    sites="$sites $(basename "$(dirname "$site_yaml")")"
done
sites=${sites# }
if [ -z "$sites" ]; then
    echo "UNKNOWN: 未找到站点台账（${SITES_DIR}/*/site.yaml）"
    exit 3
fi

echo "== SITE=all 只读批量: deploy:${VERB}（$(printf '%s' "$sites" | wc -w | tr -d ' ') 个站点）=="
printf "%-16s %-6s %s\n" "SITE" "结果" "摘要"

ok=0
skip=0
fail=0
unknown=0

for site in $sites; do
    site_dir="$SITES_DIR/$site"
    # 未部署站点（台账 deployed.host 为空）跳过，不计失败——与 ops_status.sh 口径一致
    host=""
    # 台账解析失败 = UNKNOWN（不是「未部署」）：把坏台账当未部署会静默报「全部正常」。
    if SITECFG_ENV=$(sitecfg_run env --site "$site_dir/site.yaml"); then
        eval "$SITECFG_ENV"
        host=$SITE_DEPLOYED_HOST
    else
        printf "%-16s %-6s %s\n" "$site" "UNKNOWN" "台账解析失败（sitecfg env 失败，详见上方错误）"
        unknown=$((unknown + 1))
        continue
    fi
    if [ -z "$host" ]; then
        printf "%-16s %-6s %s\n" "$site" "skip" "未部署（deployed.host 为空）"
        skip=$((skip + 1))
        continue
    fi
    if [ ! -f "$site_dir/cert.yaml" ]; then
        printf "%-16s %-6s %s\n" "$site" "FAIL" "缺少 ${site_dir}/cert.yaml（部署凭据）"
        fail=$((fail + 1))
        continue
    fi

    # "$@" 逐个透传（如 --dry-run），保持参数边界
    out=$(AIFORMLY_CONFIG_DIR="$site_dir" sh scripts/deploy_ssh.sh "$VERB" "$@" 2>&1)
    rc=$?

    case "$VERB" in
        status)
            svc=$(printf '%s\n' "$out" | sed -n 's/^服务: //p' | head -1)
            ver=$(printf '%s\n' "$out" | sed -n 's/^当前版本: //p' | head -1)
            health=$(printf '%s\n' "$out" | sed -n 's/^健康检查: //p' | head -1)
            summary="服务=${svc:-?} | 版本=${ver:-?} | health=${health:-?}"
            ;;
        verify)
            # 只认远端 check() 的实际输出行（两空格缩进），避免把 --dry-run 打印的脚本源码算进去
            nfail=$(printf '%s\n' "$out" | grep -c '^  \[FAIL\]' || true)
            summary="校验失败 ${nfail} 项"
            ;;
    esac

    if [ "$rc" -eq 0 ]; then
        printf "%-16s %-6s %s\n" "$site" "ok" "$summary"
        ok=$((ok + 1))
    else
        printf "%-16s %-6s %s\n" "$site" "FAIL" "$summary"
        echo "  ↑ ${site}（${host}）deploy:${VERB} exit ${rc}，明细："
        printf '%s\n' "$out" | sed 's/^/    /'
        fail=$((fail + 1))
    fi
done

echo
echo "批量结果: 成功 ${ok}，跳过 ${skip}，失败 ${fail}，不可读 ${unknown}"
# UNKNOWN 优先于 FAIL：台账不可读意味着其余结论不可信（与 ops_due.sh / ops_status.sh 同口径）。
if [ "$unknown" -gt 0 ]; then
    echo "存在不可读台账，exit 3（UNKNOWN：台账不可读，绝不降级为 OK）"
    exit 3
fi
if [ "$fail" -gt 0 ]; then
    echo "存在失败站点，exit 1（可 cron 告警）"
    exit 1
fi
echo "全部正常"
