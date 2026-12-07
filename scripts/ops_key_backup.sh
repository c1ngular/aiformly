#!/bin/sh
# ops_key_backup.sh —— 站点 CA 私钥 age 加密备份 + 回验（复用 license:key:backup 模式）。
# 用法: ops_key_backup.sh <站点>
#
# CA 私钥路径取站点 cert.yaml paths.ca_key（缺省回落 config/cert.yaml）；
# 备份产物 ops/sites/<站点>/keys/ca.key.age（已存在则拒绝覆盖）；
# 回验 = age -d 与原私钥逐字节 cmp 一致。
# 设计依据 docs/multisite_ops_design.md §7.2：CA 私钥丢失 = 全站 Windows 客户端重装，
# 建站清单强制备份。由 task site:key:backup 薄封装调用。
set -eu

site="${1:-}"
[ -n "$site" ] || { echo "用法: ops_key_backup.sh <站点>"; exit 2; }
[ -f "ops/sites/$site/site.yaml" ] || { echo "错误: 未找到站点 ${site}（先 task license:init SITE=${site}）"; exit 2; }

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

cy="ops/sites/$site/cert.yaml"; [ -f "$cy" ] || cy="config/cert.yaml"
ca_key=$(sitecfg_run get --file "$cy" paths.ca_key)
[ -n "$ca_key" ] || { echo "错误: $cy paths 段缺少 ca_key"; exit 2; }
[ -f "$ca_key" ] || { echo "错误: CA 私钥不存在: ${ca_key}（先为本站创建/恢复 CA）"; exit 1; }

out="ops/sites/$site/keys/ca.key.age"
if [ -f "$out" ]; then
    echo "错误: 备份已存在，拒绝覆盖: ${out}（如需重建请先人工移走旧备份）"
    exit 1
fi
command -v age >/dev/null 2>&1 || { echo "错误: 需要 age（brew install age）"; exit 1; }

echo "备份 $ca_key → ${out}（将提示输入两次口令）"
age -p -o "$out" "$ca_key"
chmod 600 "$out"

tmp=$(mktemp)
trap 'rm -f "$tmp"' EXIT
age -d "$out" > "$tmp"
if cmp -s "$tmp" "$ca_key"; then
    echo "备份已生成并回验通过: ${out}（请异地存放，口令另行 escrow）"
else
    echo "错误: 回验失败（备份与原私钥不一致），请删除 $out 后重试"
    exit 1
fi
