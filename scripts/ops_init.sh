#!/bin/sh
# ops_init.sh —— 新站点脚手架生成：ops/sites/<站点>/{license,site,cert,server,app}.yaml + keys/ + artifacts/。
# 由 task license:init 薄封装调用；已存在的站点目录拒绝覆盖。
#
# 两种模式：
#   1. 接入单模式（推荐）：ops_init.sh <站点> <intake.yaml>
#      以 config/site.intake.yaml 为模板填写后传入，校验必填项/未知键后展开为全套站点文件。
#      intake 仅创建时一次性消费，之后各站点文件即为唯一事实源（intake 留作建档审计记录）。
#   2. 空白模式：ops_init.sh <站点>（原行为，生成待填模板，字段见 docs/license_design.md §7）
#
# 设计见 docs/multisite_ops_design.md §4；使用手册 docs/ops_manual.md §1。

set -eu

SITE="${1:-}"
TEMPLATE="${2:-}"
if [ -z "$SITE" ]; then
    echo "用法: ops_init.sh <站点名> [intake.yaml]"
    echo "  站点名：小写字母/数字/短横线，如 acme 或 acme-hq"
    echo "  intake.yaml：站点接入单（模板见 config/site.intake.yaml）；缺省生成待填空白模板"
    exit 2
fi
case "$SITE" in
    *[!a-z0-9-]*|'') echo "站点名只能含小写字母、数字、短横线: $SITE" ; exit 2 ;;
esac

ROOT="ops/sites/$SITE"
if [ -e "$ROOT" ]; then
    # 接入单模式允许「先放置 intake.yaml 再 init」的手册流程（docs/ops_manual.md §1 Step 1）：
    # 目录已存在但尚无站点文件（license/site.yaml）时放行；空白模式与
    # 已有站点文件的一律拒绝覆盖，防止踩掉已建站点。
    if [ -z "$TEMPLATE" ] || [ -f "$ROOT/license.yaml" ] || [ -f "$ROOT/site.yaml" ]; then
        echo "站点目录已存在，拒绝覆盖: $ROOT"
        exit 1
    fi
fi

# ---------- 通用解析与改写工具（与 ops_status/ops_writeback 同源的最小 awk 子集） ----------

# scalar2 <yaml> <节> <键>: 两级标量（去引号/行内注释）
scalar2() {
    awk -v sec="$2" -v field="$3" '
        $1 == sec":" { ins = 1; next }
        ins && /^[^ \t#]/ { ins = 0 }
        ins && $1 == field":" {
            v = $0; sub(/^[^:]*:[ \t]*/, "", v); sub(/[ \t]*#.*/, "", v); gsub(/"/, "", v)
            print v; exit
        }' "$1"
}

# list2 <yaml> <节> <键>: 两级列表项（每行一个；兼容行内 ["a","b"] 与块列表两种写法）
list2() {
    awk -v sec="$2" -v field="$3" '
        $1 == sec":" { ins = 1; next }
        ins && /^[^ \t#]/ { ins = 0 }
        ins && $1 == field":" {
            inlist = 1
            v = $0; sub(/^[^:]*:[ \t]*/, "", v); sub(/[ \t]*#.*/, "", v)
            if (v != "") {                       # 行内列表
                gsub(/\[/, "", v); gsub(/\]/, "", v); gsub(/"/, "", v)
                m = split(v, parts, ",")
                for (i = 1; i <= m; i++) { p = parts[i]; gsub(/^[ \t]+|[ \t]+$/, "", p); if (p != "") print p }
                exit
            }
            next
        }
        inlist && /^[^ \t#-]/ { inlist = 0 }
        inlist && $1 == "-" {
            v = $2; gsub(/"/, "", v); gsub(/#.*/, "", v)
            if (v != "") print v
        }' "$1"
}

# patch_scalar <yaml> <节> <键> <值>: 行内替换（保留缩进；数字/布尔不加引号，避免 YAML 类型漂移）
# 注意：空行不重置 section 状态，仅在遇到新的顶层键时复位
patch_scalar() {
    f="$1" sec="$2" key="$3" val="$4"
    tmp=$(mktemp)
    awk -v sec="$sec" -v key="$key" -v val="$val" '
        $0 ~ /^[ \t]*#/ { print; next }
        {
            match($0, /^[ \t]*/); ind = substr($0, 1, RLENGTH)
            t = $0; sub(/^[ \t]+/, "", t)
            if (t == sec":") { ins = 1; print; next }
            if (ins && ind == "" && t != "") { ins = 0 }
            if (ins && ind != "") {
                k = t; sub(/:.*/, "", k)
                if (k == key) {
                    if (val ~ /^[0-9]+$/ || val == "true" || val == "false") print ind key ": " val
                    else print ind key ": \"" val "\""
                    next
                }
            }
            print
        }' "$f" > "$tmp" && mv "$tmp" "$f"
}

# patch_list <yaml> <节> <键> <项...>: 整块重建列表（数字项不加引号）
patch_list() {
    f="$1" sec="$2" key="$3"; shift 3
    items="$*"
    tmp=$(mktemp)
    awk -v sec="$sec" -v key="$key" -v items="$items" '
        BEGIN { n = split(items, arr, " ") }
        $0 ~ /^[ \t]*#/ { print; next }
        {
            match($0, /^[ \t]*/); ind = substr($0, 1, RLENGTH)
            t = $0; sub(/^[ \t]+/, "", t)
            if (t == sec":") { ins = 1; print; next }
            if (ins && ind == "" && t != "") { ins = 0 }
            if (ins && t == key":") {
                print ind key ":"
                for (i = 1; i <= n; i++) {
                    if (arr[i] ~ /^[0-9.\/]+$/) print ind "  - " arr[i]
                    else print ind "  - \"" arr[i] "\""
                }
                skip = 1; next
            }
            if (ins && skip && t ~ /^-/) next
            if (ins && skip) skip = 0
            print
        }' "$f" > "$tmp" && mv "$tmp" "$f"
}

# cert_paths_rewrite <src> <dst> <站点>: 复制 cert.yaml 并把 paths.*/windows 输出改写到站点目录内
cert_paths_rewrite() {
    awk -v site="$3" '
        function trim(s) { gsub(/^[ \t]+/, "", s); return s }
        /^paths:/        { inp = 1; print; next }
        inp && /^[^ \t#]/ { inp = 0 }
        /^windows_client:/ { inw = 1; print; next }
        inw && /^[^ \t#]/ { inw = 0 }
        inw && $1 == "installer:"   { insec = "installer";   print; next }
        inw && $1 == "uninstaller:" { insec = "uninstaller"; print; next }
        insec && /^[^ \t#]/ { insec = "" }
        {
            if (inp) {
                key = trim($0); sub(/:.*/, "", key)
                if (key == "ca_cert")     { print "  ca_cert: \"ops/sites/" site "/certs/ca/ca.crt\""; next }
                if (key == "ca_key")      { print "  ca_key: \"ops/sites/" site "/certs/ca/ca.key\""; next }
                if (key == "server_cert") { print "  server_cert: \"ops/sites/" site "/certs/https/server.crt\""; next }
                if (key == "server_key")  { print "  server_key: \"ops/sites/" site "/certs/https/server.key\""; next }
                if (key == "server_csr")  { print "  server_csr: \"ops/sites/" site "/certs/https/server.csr\""; next }
            }
            if (inw && insec != "" && trim($0) ~ /^output:/) {
                out = insec == "installer" ? "ca-windows-client-installer.exe" : "ca-windows-client-uninstaller.exe"
                print "    output: \"ops/sites/" site "/artifacts/" out "\""
                next
            }
            print
        }
    ' "$1" > "$2"
}

# ---------- 目录骨架（校验通过后才创建，避免校验失败留下残骸目录） ----------
skeleton() {
    mkdir -p "$ROOT/keys" "$ROOT/artifacts"
    cat > "$ROOT/keys/.gitkeep" <<'EOF'
# keys/ 不入库（.gitignore: ops/*/keys/）：license.json、CA 私钥加密备份等站点密钥
# 务必加密备份（age 等）；丢 license.json 可重签，丢站点 CA 私钥须重装全部 Windows 客户端信任
EOF
    cat > "$ROOT/artifacts/.gitkeep" <<'EOF'
# artifacts/ 不入库（.gitignore: ops/*/artifacts/）：本站 Windows CA 客户端等分发产物归档
EOF
}

YEAR=$(date "+%Y")

# ---------- license.yaml / site.yaml ----------
if [ -n "$TEMPLATE" ]; then
    # ===== 接入单模式：校验 → 展开 =====
    [ -f "$TEMPLATE" ] || { echo "错误: intake 文件不存在: $TEMPLATE" >&2; exit 2; }

    # 未知键告警（防拼错被静默忽略）
    KNOWN_KEYS="site client stage contact_name contact_email app_name company logo_file theme favicon_file id tier seats years expires host port user ssh_key organization common_name ip_san ca_validity_years https_validity_years admin_user management_cidrs application_cidrs"
    awk '
        /^[ \t]*#/ || /^[ \t]*$/ || /^[ \t]*-/ { next }
        /^[^ \t]/ { sec = $1; sub(/:.*/, "", sec); next }
        /^[ \t]+[A-Za-z_]/ {
            k = $1; sub(/:.*/, "", k)
            if (k != "") print sec "." k
        }' "$TEMPLATE" | sort -u | while IFS= read -r dotted; do
        base=${dotted#*.}
        case " $KNOWN_KEYS " in
            *" $base "*) ;;
            *) echo "警告: intake 中存在未知键 ${dotted}（可能拼错，将被忽略）" >&2 ;;
        esac
    done

    v_site=$(scalar2 "$TEMPLATE" meta site)
    v_client=$(scalar2 "$TEMPLATE" meta client)
    v_stage=$(scalar2 "$TEMPLATE" meta stage)
    v_cname=$(scalar2 "$TEMPLATE" meta contact_name)
    v_cemail=$(scalar2 "$TEMPLATE" meta contact_email)
    v_appname=$(scalar2 "$TEMPLATE" brand app_name)
    v_company=$(scalar2 "$TEMPLATE" brand company)
    v_logo=$(scalar2 "$TEMPLATE" brand logo_file)
    v_theme=$(scalar2 "$TEMPLATE" brand theme)
    v_favicon=$(scalar2 "$TEMPLATE" brand favicon_file)
    v_id=$(scalar2 "$TEMPLATE" license id)
    v_tier=$(scalar2 "$TEMPLATE" license tier)
    v_seats=$(scalar2 "$TEMPLATE" license seats)
    v_years=$(scalar2 "$TEMPLATE" license years)
    v_exp=$(scalar2 "$TEMPLATE" license expires)
    v_host=$(scalar2 "$TEMPLATE" deploy host)
    v_port=$(scalar2 "$TEMPLATE" deploy port)
    v_user=$(scalar2 "$TEMPLATE" deploy user)
    v_key=$(scalar2 "$TEMPLATE" deploy ssh_key)
    v_org=$(scalar2 "$TEMPLATE" cert organization)
    v_cn=$(scalar2 "$TEMPLATE" cert common_name)
    v_cayears=$(scalar2 "$TEMPLATE" cert ca_validity_years)
    v_httpsyears=$(scalar2 "$TEMPLATE" cert https_validity_years)
    v_adminuser=$(scalar2 "$TEMPLATE" server admin_user)

    # 必填项校验（错误指名字段）
    MISSING=0
    req() { [ -n "$2" ] || { echo "错误: intake 缺少必填项 $1" >&2; MISSING=1; } }
    req "meta.site" "$v_site"
    req "meta.client" "$v_client"
    req "license.id" "$v_id"
    req "deploy.host" "$v_host"
    req "deploy.user" "$v_user"
    req "deploy.ssh_key" "$v_key"
    if [ "$v_site" != "$SITE" ]; then
        echo "错误: intake meta.site($v_site) 与命令行站点名($SITE) 不一致" >&2
        exit 2
    fi
    case "$v_stage" in ""|prod|staging) ;; *) echo "警告: meta.stage=$v_stage 不是 prod|staging，按 prod 处理" >&2; v_stage=prod ;; esac
    echo "$v_id" | grep -qE '^LIC-[0-9]{4}-' \
        || echo "警告: license.id=$v_id 不符合习惯格式 LIC-<年份>-<序号>（不阻断）" >&2
    # 主题预设本地可校验（themes/ 随 repo）；填错在 init 时提示而非等运行时回退
    case "$v_theme" in
        "") ;;
        *) [ -f "themes/$v_theme.css" ] \
            || echo "警告: brand.theme=$v_theme 在 themes/ 无对应文件（运行时将回退内置默认主题）" >&2 ;;
    esac
    [ "$MISSING" = 1 ] && { echo "错误: 请补全 intake 后重试" >&2; exit 2; }

    # expires：显式值优先，否则按 years（缺省 1）
    if [ -n "$v_exp" ]; then
        EXPIRES="$v_exp"
    else
        n=${v_years:-1}
        EXPIRES=$(date -v+${n}y "+%Y-%m-%d" 2>/dev/null || date -d "+$n year" "+%Y-%m-%d" 2>/dev/null) || {
            echo "错误: 无法按 years=$n 计算 expires（可在 intake 直接填 license.expires）" >&2
            exit 2
        }
    fi

    skeleton

    cat > "$ROOT/license.yaml" <<EOF
# 签发 claims 源（licensegen 输入；签名后的产物在 keys/license.json）
# 由接入单展开生成（${TEMPLATE}）；续期改 expires 后重跑 task license:issue
id: "$v_id"
licensee: "$v_client"
tier: "${v_tier:-pro}"
seats: ${v_seats:-50}               # 0 = 不限
expires: "$EXPIRES"
EOF

    cat > "$ROOT/site.yaml" <<EOF
# 站点台账（task license:due / ops:status 汇总；license/certs/deployed 域由 ops_writeback.sh 自动回写）
# 由接入单展开生成（${TEMPLATE}）
client: "$v_client"
app_name: "$v_appname"
stage: ${v_stage:-prod}
tier: ${v_tier:-pro}
seats: ${v_seats:-50}
license_id: "$v_id"
license_expires: "$EXPIRES"

deployed:
  version: ""
  date: ""
  host: ""

certs:
  ca_expires: ""
  https_expires: ""

contact:
  name: "$v_cname"
  email: "$v_cemail"
EOF
else
    # ===== 空白模式（原行为：生成待填模板） =====
    skeleton
    cat > "$ROOT/license.yaml" <<EOF
# 签发 claims 源（licensegen 输入；签名后的产物在 keys/license.json）
# ID 全局唯一且续期不变；编号习惯 LIC-<年份>-<序号>，先 task license:due 查看已占用编号
id: "LIC-${YEAR}-TODO"
licensee: "TODO 客户组织名"
tier: "pro"
seats: 50               # 0 = 不限
expires: "$(date -v+1y "+%Y-%m-%d" 2>/dev/null || date -d "+1 year" "+%Y-%m-%d" 2>/dev/null || echo "TODO 到期日(≤12个月)")"
EOF

    cat > "$ROOT/site.yaml" <<EOF
# 站点台账（task license:due 汇总；license/certs/deployed 域由 ops_writeback.sh 自动回写）
client: "TODO 客户组织名"
app_name: "TODO 该站点 app.yaml 的 app.name"
stage: prod
tier: pro
seats: 50
license_id: "LIC-${YEAR}-TODO"
license_expires: "$(date -v+1y "+%Y-%m-%d" 2>/dev/null || date -d "+1 year" "+%Y-%m-%d" 2>/dev/null || echo TODO)"

deployed:
  version: ""
  date: ""
  host: ""

certs:
  ca_expires: ""
  https_expires: ""

contact:
  name: ""
  email: ""
EOF
fi

# ---------- 站点身份配置副本（AIFORMLY_CONFIG_DIR 消费对象） ----------
if [ -f config/cert.yaml ]; then
    cert_paths_rewrite config/cert.yaml "$ROOT/cert.yaml" "$SITE"
    if [ -n "$TEMPLATE" ]; then
        patch_scalar "$ROOT/cert.yaml" deploy host "$v_host"
        [ -n "$v_port" ] && patch_scalar "$ROOT/cert.yaml" deploy port "$v_port"
        patch_scalar "$ROOT/cert.yaml" deploy user "$v_user"
        patch_scalar "$ROOT/cert.yaml" deploy ssh_key "$v_key"
        [ -n "$v_org" ] && patch_scalar "$ROOT/cert.yaml" certificate organization "$v_org"
        [ -n "$v_cn" ] && patch_scalar "$ROOT/cert.yaml" certificate common_name "$v_cn"
        v_ipsan=$(list2 "$TEMPLATE" cert ip_san | tr '\n' ' ')
        v_ipsan=${v_ipsan% }
        if [ -n "$v_ipsan" ]; then
            patch_list "$ROOT/cert.yaml" certificate ip_san $v_ipsan
        else
            echo "警告: cert.ip_san 为空（服务端证书将无 IP SAN，浏览器可能告警）" >&2
        fi
        [ -n "$v_cayears" ] && patch_scalar "$ROOT/cert.yaml" ca validity_years "$v_cayears"
        [ -n "$v_httpsyears" ] && patch_scalar "$ROOT/cert.yaml" https validity_years "$v_httpsyears"
    fi
    echo "  $ROOT/cert.yaml    ← 站点部署连接与证书配置（paths 已指向本站 certs/）"
else
    echo "  跳过 cert.yaml（config/cert.yaml 不存在，站点上下文将回落 config/）"
fi

if [ -f config/server.yaml ]; then
    cp config/server.yaml "$ROOT/server.yaml"
    if [ -n "$TEMPLATE" ]; then
        if [ -n "$v_adminuser" ]; then
            patch_scalar "$ROOT/server.yaml" admin name "$v_adminuser"
            case "
$(list2 "$ROOT/server.yaml" ssh allow_users)
" in
                *"$v_adminuser"*) ;;
                *) echo "警告: ssh.allow_users 未包含 ${v_adminuser}，请同步 $ROOT/server.yaml 的 allow_users 段" >&2 ;;
            esac
        fi
        v_mcidrs=$(list2 "$TEMPLATE" server management_cidrs | tr '\n' ' '); v_mcidrs=${v_mcidrs% }
        v_acidrs=$(list2 "$TEMPLATE" server application_cidrs | tr '\n' ' '); v_acidrs=${v_acidrs% }
        [ -n "$v_mcidrs" ] && patch_list "$ROOT/server.yaml" network management_cidrs $v_mcidrs
        [ -n "$v_acidrs" ] && patch_list "$ROOT/server.yaml" network application_cidrs $v_acidrs
    fi
    echo "  $ROOT/server.yaml  ← 站点系统供给副本（继承 config/，差异项已按 intake 覆盖）"
else
    echo "  跳过 server.yaml（config/server.yaml 不存在）"
fi

if [ -f config/app.yaml ]; then
    cp config/app.yaml "$ROOT/app.yaml"
    if [ -n "$TEMPLATE" ]; then
        [ -n "$v_appname" ] && patch_scalar "$ROOT/app.yaml" app name "$v_appname"
        [ -n "$v_company" ] && patch_scalar "$ROOT/app.yaml" app company "$v_company"
        [ -n "$v_theme" ] && patch_scalar "$ROOT/app.yaml" app theme "$v_theme"
        if [ -n "$v_logo" ]; then
            tmp=$(mktemp)
            awk -v val="$v_logo" '
                /^[ \t]*#[ \t]*logo_file:/ { match($0, /^[ \t]*/); print substr($0, 1, RLENGTH) "logo_file: \"" val "\""; next }
                { print }' "$ROOT/app.yaml" > "$tmp" && mv "$tmp" "$ROOT/app.yaml"
        fi
        if [ -n "$v_favicon" ]; then
            tmp=$(mktemp)
            awk -v val="$v_favicon" '
                /^[ \t]*#[ \t]*favicon_file:/ { match($0, /^[ \t]*/); print substr($0, 1, RLENGTH) "favicon_file: \"" val "\""; next }
                { print }' "$ROOT/app.yaml" > "$tmp" && mv "$tmp" "$ROOT/app.yaml"
        fi
    fi
    echo "  $ROOT/app.yaml     ← 站点运行配置副本（brand 段已按 intake 覆盖）"
else
    echo "  跳过 app.yaml（config/app.yaml 不存在）"
fi

# ---------- 汇总 ----------
echo "已生成站点脚手架："
echo "  $ROOT/license.yaml   ← 签发源；下一步: task license:issue SITE=$SITE"
echo "  $ROOT/site.yaml      ← 台账（license/certs/deployed 域自动回写）"
echo "  $ROOT/keys/          ← 签发产物与私钥备份（gitignored）"
echo "  $ROOT/cert.yaml      ← 站点部署连接与证书配置"
echo "  $ROOT/server.yaml    ← 站点系统供给副本"
echo "  $ROOT/app.yaml       ← 站点运行配置副本"
echo "  $ROOT/artifacts/     ← 本站分发产物归档（gitignored）"
if [ -n "$TEMPLATE" ]; then
    echo
    echo "接入单已消费（一次性）：${TEMPLATE}（留作建档审计；后续变更直接改上述站点文件）"
    echo "下一步（详见 docs/ops_manual.md §1）："
    echo "  1. 确认 ops 机私钥存在:     ls ${v_key/#\~/$HOME}"
    echo "  2. 服务器准备部署账号:      ${v_user}（sudo/wheel + authorized_keys，root SSH 关闭）"
    echo "  3. 签发授权:                task license:issue SITE=$SITE"
    echo "  4. CA 与服务端证书:         task cert:ca:create SITE=$SITE && task cert:https:create SITE=$SITE && task cert:https:sign SITE=$SITE"
    echo "  5. 上线前演练:              task docker:fresh（全新引导 parity）"
    echo "  6. 预演后首次部署:          task deploy:all SITE=$SITE -- --dry-run && task deploy:all SITE=$SITE"
    echo "  7. 部署后校验:              task deploy:verify SITE=$SITE"
    echo "  8. CA 私钥加密备份:         task site:key:backup SITE=$SITE"
fi
