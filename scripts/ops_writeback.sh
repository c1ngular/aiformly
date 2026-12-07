#!/bin/sh
# ops_writeback.sh —— 站点台账（site.yaml）字段回写：让台账从手抄变事实。
# 设计见 docs/multisite_ops_design.md §8.1（每个字段的写入者）。
#
# 用法:
#   ops_writeback.sh set <site.yaml> <dotted.key> <value>  # 通用字段回写（deploy_ssh.sh app 成功后调用）
#   ops_writeback.sh license <站点>                        # license:issue 后回写 license_id/license_expires
#   ops_writeback.sh cert <站点> ca|https [cert.yaml]      # 证书签发/轮换后回写 certs.ca_expires / certs.https_expires
#
# 行内替换保留缩进与行内注释；键不存在时 exit 3（脚手架模板已含全部字段）。
set -eu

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

# cfg_get <yaml> <点分键>: 结构化读取单个标量（键缺失输出空行；文件不可读/类型异常则失败）
cfg_get() {
    sitecfg_run get --file "$1" "$2"
}

# set_field <site.yaml> <dotted.key> <value>: 基于缩进路径的行内替换（保留行内注释）
set_field() {
    f="$1"; want="$2"; val="$3"
    tmp=$(mktemp)
    if ! awk -v want="$want" -v val="$val" '
        function full() { s=path[1]; for (i=2; i<=n; i++) s=s"."path[i]; return s }
        {
            if ($0 ~ /^[ \t]*#/ || $0 !~ /:/) { print; next }
            match($0, /^[ \t]*/); indent=RLENGTH
            lead=substr($0, 1, indent)
            key=$0; sub(/^[ \t]*/, "", key); sub(/:.*/, "", key)
            rest=$0; sub(/^[ \t]*[^:]+:[ \t]*/, "", rest)
            cmt=""
            idx=index(rest, "#")
            if (idx > 0) cmt=substr(rest, idx)
            while (n > 0 && ind[n] >= indent) n--
            path[++n]=key; ind[n]=indent
            if (full() == want) {
                if (cmt != "") print lead key ": " val " " cmt
                else print lead key ": " val
                done=1
            } else print
        }
        END { if (!done) exit 3 }
    ' "$f" > "$tmp"; then
        rm -f "$tmp"
        echo "错误: $f 中未找到键 ${want}（站点脚手架模板应已包含）" >&2
        exit 3
    fi
    mv "$tmp" "$f"
    echo "  回写 $f: $want = $val"
}

# openssl notAfter → YYYY-MM-DD（BSD/GNU date 兜底）
# LC_ALL=C 必加：zh_CN.UTF-8 等非英文 locale 下 %b 匹配不到 "Dec"，
# openssl 输出恒为英文月名 + GMT（见 ops 域巡检/回写的同类问题）。
cert_end_date() {
    end=$(openssl x509 -in "$1" -noout -enddate | cut -d= -f2)
    LC_ALL=C date -j -f "%b %d %H:%M:%S %Y %Z" "$end" "+%F" 2>/dev/null \
        || LC_ALL=C date -d "$end" "+%F" 2>/dev/null \
        || { echo "错误: 无法解析证书到期时间: $end" >&2; exit 1; }
}

mode="${1:-}"
case "$mode" in
    set)
        [ $# -eq 4 ] || { echo "用法: ops_writeback.sh set <site.yaml> <dotted.key> <value>"; exit 2; }
        set_field "$2" "$3" "$4"
        ;;
    license)
        [ $# -eq 2 ] || { echo "用法: ops_writeback.sh license <站点>"; exit 2; }
        site="$2"
        yaml="ops/sites/$site/site.yaml"
        lic="ops/sites/$site/license.yaml"
        [ -f "$yaml" ] || { echo "错误: 未找到 $yaml"; exit 2; }
        [ -f "$lic" ] || { echo "错误: 未找到 $lic"; exit 2; }
        id=$(cfg_get "$lic" id)
        exp=$(cfg_get "$lic" expires)
        [ -n "$id" ] || { echo "错误: $lic 缺少 id"; exit 2; }
        [ -n "$exp" ] || { echo "错误: $lic 缺少 expires"; exit 2; }
        set_field "$yaml" license_id "$id"
        set_field "$yaml" license_expires "$exp"
        ;;
    cert)
        [ $# -ge 3 ] || { echo "用法: ops_writeback.sh cert <站点> ca|https [cert.yaml]"; exit 2; }
        site="$2"; which="$3"; cfg="${4:-config/cert.yaml}"
        yaml="ops/sites/$site/site.yaml"
        [ -f "$yaml" ] || { echo "错误: 未找到 $yaml"; exit 2; }
        case "$which" in
            ca)    path=$(cfg_get "$cfg" paths.ca_cert) ;;
            https) path=$(cfg_get "$cfg" paths.server_cert) ;;
            *) echo "错误: cert 模式第二参数只能是 ca|https"; exit 2 ;;
        esac
        [ -f "$path" ] || { echo "错误: 证书不存在: ${path}（先为本站签发/恢复）"; exit 1; }
        d=$(cert_end_date "$path")
        if [ "$which" = "ca" ]; then set_field "$yaml" certs.ca_expires "$d"
        else set_field "$yaml" certs.https_expires "$d"; fi
        ;;
    *)
        echo "用法: ops_writeback.sh set|license|cert ..." >&2
        exit 2
        ;;
esac
