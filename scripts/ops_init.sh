#!/bin/sh
# ops_init.sh —— 新站点台账脚手架：生成 ops/sites/<站点>/{license.yaml,site.yaml,keys/,cert.yaml,server.yaml,app.yaml,artifacts/}。
# 由 task license:init SITE=<站点> 薄封装调用；模板字段见 docs/license_design.md §7。
# 仅生成待填模板，不签发（签发走 task license:issue）；已存在的站点目录拒绝覆盖。
# P0 起同时生成站点身份配置副本（AIFORMLY_CONFIG_DIR 的消费对象，见 docs/multisite_ops_design.md §4）：
#   cert.yaml  —— 复制 config/cert.yaml 并把 paths.*/windows_client 输出改写到站点目录内（证书材料按站隔离）
#   server.yaml / app.yaml —— 复制 config/ 模板，按站点修改供给值与运行配置

set -eu

SITE="${1:-}"
if [ -z "$SITE" ]; then
    echo "用法: ops_init.sh <站点名>（小写字母/数字/短横线，如 acme 或 acme-hq）"
    exit 2
fi
case "$SITE" in
    *[!a-z0-9-]*|'') echo "站点名只能含小写字母、数字、短横线: $SITE" ; exit 2 ;;
esac

ROOT="ops/sites/$SITE"
if [ -e "$ROOT" ]; then
    echo "站点目录已存在，拒绝覆盖: $ROOT"
    exit 1
fi

mkdir -p "$ROOT/keys"

YEAR=$(date "+%Y")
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
# 站点台账（task license:due 汇总；deploy 脚本部署成功后回写 deployed 段）
client: "TODO 客户组织名"
app_name: "TODO 该站点 app.yaml 的 app.name"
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

cat > "$ROOT/keys/.gitkeep" <<'EOF'
# keys/ 不入库（.gitignore: ops/*/keys/）：license.json、CA 私钥加密备份等站点密钥
# 务必加密备份（age 等）；丢 license.json 可重签，丢站点 CA 私钥须重装全部 Windows 客户端信任
EOF

# ---------- 站点身份配置副本（P0：AIFORMLY_CONFIG_DIR 消费对象） ----------
mkdir -p "$ROOT/artifacts"
cat > "$ROOT/artifacts/.gitkeep" <<'EOF'
# artifacts/ 不入库（.gitignore: ops/*/artifacts/）：本站 Windows CA 客户端等分发产物归档
EOF

if [ -f config/cert.yaml ]; then
    awk -v site="$SITE" '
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
    ' config/cert.yaml > "$ROOT/cert.yaml"
    echo "  $ROOT/cert.yaml    ← 编辑 deploy 段（host/port/user/ssh_key）与 certificate 段（本站 IP/SAN）"
else
    echo "  跳过 cert.yaml（config/cert.yaml 不存在，P0 站点上下文将回落 config/）"
fi

for cfg in server.yaml app.yaml; do
    if [ -f "config/$cfg" ]; then
        cp "config/$cfg" "$ROOT/$cfg"
        echo "  $ROOT/$cfg  ← 从 config/ 复制的站点副本，按本站修改（供 AIFORMLY_CONFIG_DIR 消费）"
    else
        echo "  跳过 $cfg（config/$cfg 不存在）"
    fi
done

echo "已生成站点脚手架："
echo "  $ROOT/license.yaml   ← 填完 id/licensee/expires 后: task license:issue SITE=$SITE"
echo "  $ROOT/site.yaml      ← 台账，部署后回写 deployed"
echo "  $ROOT/keys/          ← 签发产物落这里（gitignored，记得加密备份）"
echo "  $ROOT/cert.yaml      ← 站点部署连接与证书配置（AIFORMLY_CONFIG_DIR 上下文）"
echo "  $ROOT/server.yaml    ← 站点系统供给副本（按本站修改）"
echo "  $ROOT/app.yaml       ← 站点运行配置副本（按本站修改）"
echo "  $ROOT/artifacts/     ← 本站分发产物归档（gitignored）"
