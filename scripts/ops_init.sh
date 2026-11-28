#!/bin/sh
# ops_init.sh —— 新站点台账脚手架：生成 ops/sites/<站点>/{license.yaml,site.yaml,keys/}。
# 由 task license:init SITE=<站点> 薄封装调用；模板字段见 docs/license_design.md §7。
# 仅生成待填模板，不签发（签发走 task license:issue）；已存在的站点目录拒绝覆盖。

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
# keys/ 不入库（.gitignore: ops/*/keys/）：license.json、bootstrap.password 等站点密钥
# 务必加密备份（age 等）；丢 license.json 可重签，丢站点 CA 私钥须重装全部 Windows 客户端信任
EOF

echo "已生成站点脚手架："
echo "  $ROOT/license.yaml   ← 填完 id/licensee/expires 后: task license:issue SITE=$SITE"
echo "  $ROOT/site.yaml      ← 台账，部署后回写 deployed"
echo "  $ROOT/keys/          ← 签发产物落这里（gitignored，记得加密备份）"
