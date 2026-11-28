#!/bin/sh
# ops_due.sh —— 各站点授权/证书到期台账（只读）。
# 扫描 ops/sites/*/site.yaml 的 license_expires / ca_expires / https_expires，
# 按日期升序输出即将到期项；exit 0 恒定（台账工具，非门禁）。
# 由 task license:due 薄封装调用；site.yaml 字段见 docs/license_design.md §7。

set -u

SITES_DIR="${1:-ops/sites}"

if [ ! -d "$SITES_DIR" ]; then
    echo "未找到站点台账目录 $SITES_DIR（ops/sites 尚无站点）"
    exit 0
fi

rows=""
for site_yaml in "$SITES_DIR"/*/site.yaml; do
    [ -f "$site_yaml" ] || continue
    site=$(basename "$(dirname "$site_yaml")")
    # 提取 site: 字段（客户名缺省用目录名）
    client=$(grep -E '^client:' "$site_yaml" | head -1 | sed -E 's/^client:[[:space:]]*//' | tr -d '"' || true)
    [ -n "$client" ] || client="$site"

    for field in license_expires ca_expires https_expires; do
        date=$(grep -E "^[[:space:]]*${field}:" "$site_yaml" | head -1 | sed -E "s/^[[:space:]]*${field}:[[:space:]]*//" | tr -d '"' || true)
        [ -n "$date" ] || continue
        days=$(( ($(date -j -f "%Y-%m-%d" "$date" "+%s" 2>/dev/null || date -d "$date" "+%s" 2>/dev/null || echo 0) - $(date "+%s")) / 86400 ))
        rows="${rows}${date}|${days}|${site}|${client}|${field}\n"
    done
done

if [ -z "$rows" ]; then
    echo "各站点台账无日期字段（检查 site.yaml 的 license_expires/ca_expires/https_expires）"
    exit 0
fi

printf "%-12s %-6s %-14s %-16s %s\n" "DATE" "DAYS" "SITE" "CLIENT" "EVENT"
printf "%s" "$rows" | sort | while IFS='|' read -r date days site client field; do
    printf "%-12s %-6s %-14s %-16s %s\n" "$date" "$days" "$site" "$client" "$field"
done

echo
echo "提示：DAYS 为负表示已过期；license 到期 ≤ 90 天建议启动续期（task license:issue SITE=<站点>）"
