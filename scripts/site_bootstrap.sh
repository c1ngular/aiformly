#!/usr/bin/env bash
# site_bootstrap.sh —— 站点服务器 bootstrap（部署链 Step 0.5 前置，只备料不改链）
#
# 用法:
#   site_bootstrap.sh preflight  <站点>   # 幂等 keygen + intake 校验 + SSH 连通性探测（只读）
#   site_bootstrap.sh init-server <站点>  # root 密码运行时输入（不落盘），建部署账号+公钥+sudo 组
#
# 设计边界（与 scripts/deploy_ssh.sh 的分工）:
#   - 本脚本只把服务器带到「SSH 可部署」状态：deploy.user 账号存在、公钥可登录、
#     账号在 sudo/wheel 组（deploy:system 首次运行用 -tt 交互 sudo 安装命令白名单）。
#   - sudoers 命令白名单 / sshd 加固（禁 root/禁密码）由 deploy:system 负责——
#     加固完成后，init-server 输入的 root 密码自动失效（自毁设计）。
#   - 凭证规则：root 密码仅运行时经 TTY 输入（非 TTY 直接拒绝），不落盘、
#     不写 intake/任何 yaml；远端脚本参数（账号名/公钥）均非密，经 argv 传递。
#   - 幂等：账号已存在则只补齐差异（公钥/组），重复执行无副作用。
#
# 数据来源: ops/sites/<站点>/intake.yaml 的 deploy 段（host/port/user/ssh_key）
#           与 server 段（admin_user）。站点尚未 license:init 时也可用（直读 intake）。
set -eu

ROOT="$(cd "$(dirname "$0")/.." && pwd)"

err() { echo "错误: $*" >&2; }
die() { err "$@"; exit 1; }

# 从 intake.yaml 取扁平键值（键在本模板内全局唯一；剥注释与引号）。
# 只服务于本脚本的少量扁平键；结构化解析仍归 ops_init.sh/sitecfg。
intake_get() {
    awk -v k="$2" '
        $0 ~ "^[[:space:]]*" k "[[:space:]]*:" {
            sub(/^[^:]*:[[:space:]]*/, "")
            sub(/[[:space:]]*#.*$/, "")
            gsub(/^[[:space:]]+|[[:space:]]+$/, "")
            gsub(/^"|"$/, "")
            print
            exit
        }' "$1"
}

expand_tilde() {
    case "$1" in
        "~"*) printf '%s\n' "$HOME${1#\~}" ;;
        *)    printf '%s\n' "$1" ;;
    esac
}

load_deploy_ctx() {
    SITE="$1"
    case "$SITE" in
        ""|*[!a-z0-9-]*) die "站点名非法: '$SITE'（须与 SITE_GUARD 规则一致：小写字母/数字/短横线）" ;;
    esac
    INTAKE="$ROOT/ops/sites/$SITE/intake.yaml"
    [ -f "$INTAKE" ] || die "intake 不存在: ${INTAKE}（先按模板创建并填写）"

    D_HOST="$(intake_get "$INTAKE" host)"
    D_PORT="$(intake_get "$INTAKE" port)"
    D_USER="$(intake_get "$INTAKE" user)"
    D_KEY_RAW="$(intake_get "$INTAKE" ssh_key)"
    S_ADMIN="$(intake_get "$INTAKE" admin_user)"

    [ -n "$D_HOST" ]  || die "intake deploy.host 未填（服务器地址）"
    [ -n "$D_USER" ]  || die "intake deploy.user 未填（部署账号）"
    [ -n "$S_ADMIN" ] || die "intake server.admin_user 未填（服务器管理员账号）"
    [ -n "$D_KEY_RAW" ] || die "intake deploy.ssh_key 未填（本机私钥路径）"
    case "$S_ADMIN" in
        root) die "部署账号不应为 root（deploy:verify 会拒绝 root 登录；见 ops_manual）" ;;
        ''|*[!a-z0-9_-]*) die "server.admin_user 非法: '$S_ADMIN'（须为小写账号名）" ;;
    esac
    D_PORT="${D_PORT:-22}"
    case "$D_PORT" in
        *[!0-9]*|'') die "deploy.port 非法: '$D_PORT'（须为数字端口）" ;;
    esac
    [ "$D_PORT" -ge 1 ] && [ "$D_PORT" -le 65535 ] \
        || die "deploy.port 越界: ${D_PORT}（须为 1-65535）"
    case "$D_HOST" in
        *[!A-Za-z0-9._-]*) die "deploy.host 非法: '$D_HOST'（须为 IP 或主机名：字母/数字/点/短横线/下划线）" ;;
    esac
    case "$D_USER" in
        *[!a-z0-9_-]*) die "deploy.user 非法: '$D_USER'（须为小写字母/数字/下划线/短横线）" ;;
    esac
    D_KEY="$(expand_tilde "$D_KEY_RAW")"
    D_PUB="$D_KEY.pub"
    case "$D_KEY" in
        *[[:space:]]*) die "deploy.ssh_key 含空白: '$D_KEY'（路径不得含空格/制表符）" ;;
    esac
}

# 幂等密钥对：私钥缺失才生成；私钥在而公钥缺 → 从私钥重导出
ensure_keypair() {
    if [ ! -f "$D_KEY" ]; then
        mkdir -p "$(dirname "$D_KEY")"
        ssh-keygen -t ed25519 -f "$D_KEY" -N "" -C "deploy-$SITE" -q
        echo "[key] 已生成密钥对: $D_KEY"
    else
        echo "[key] 私钥已存在（跳过生成）: $D_KEY"
    fi
    if [ ! -f "$D_PUB" ]; then
        ssh-keygen -y -f "$D_KEY" > "$D_PUB"
        echo "[key] 公钥缺失，已从私钥重导出: $D_PUB"
    fi
}

# ssh 选项按会话语义分组（勿共用）：
#   probe —— 非交互探测/回连验证：BatchMode 禁一切询问，密钥不可用立即失败（fail-closed）
#   boot  —— root 密码 bootstrap 会话：绝不能带 BatchMode（否则 ssh 从不提示密码，
#            expect 的 password 分支成死分支，init-server 必挂）；PubkeyAuthentication=no
#            + PreferredAuthentications 钉死密码路径——本机 agent 恰有受信 key 时也必须
#            走密码，保证 root 密码真实被使用（自毁设计前提）
ssh_opts_probe() {
    # -i + IdentitiesOnly：探测必须针对 intake 指定的部署私钥——否则只试
    # 默认身份/agent，key 未装入时误报、装入后也可能漏判（自证状态失真）
    printf '%s\n' "-i $D_KEY -p $D_PORT -o ConnectTimeout=10 -o StrictHostKeyChecking=accept-new -o IdentitiesOnly=yes -o BatchMode=yes"
}

ssh_opts_boot() {
    printf '%s\n' "-p $D_PORT -o ConnectTimeout=10 -o StrictHostKeyChecking=accept-new \
-o PubkeyAuthentication=no -o PreferredAuthentications=password,keyboard-interactive"
}

# ---------- preflight：只读，不改服务器 ----------
cmd_preflight() {
    load_deploy_ctx "$1"
    ensure_keypair

    echo "== preflight: $SITE =="
    echo "  intake      = $INTAKE"
    echo "  host:port   = $D_HOST:$D_PORT"
    echo "  deploy.user = ${D_USER}（server.admin_user=${S_ADMIN}）"
    [ "$D_USER" = "$S_ADMIN" ] || echo "  警告: deploy.user 与 server.admin_user 不一致，请确认是有意为之" >&2
    echo "  ssh_key     = $D_KEY"

    if ssh $(ssh_opts_probe) "$D_USER@$D_HOST" 'echo ok' >/dev/null 2>&1; then
        echo "  连通性      = 部署账号免密 SSH 可用（服务器已就绪，可直接 license:init → deploy:all）"
    else
        echo "  连通性      = 部署账号尚不可用（正常：还没跑 init-server）"
        echo "                需要装到服务器 $D_USER 的 authorized_keys 的公钥:"
        sed 's/^/                  /' "$D_PUB"
        echo "  下一步      = task site:init-server SITE=$SITE"
    fi
}

# ---------- init-server：root 密码一次性 bootstrap ----------
cmd_init_server() {
    load_deploy_ctx "$1"
    ensure_keypair

    # root 密码只从 TTY 读取（read -s 不回显），绝不落盘；无终端直接拒绝（fail-closed）
    if [ ! -t 0 ]; then
        die "init-server 必须在交互终端运行（root 密码经 TTY 输入，不支持环境变量/文件传入）"
    fi
    command -v expect >/dev/null 2>&1 || die "需要 expect（macOS 自带；Linux: apt/yum install expect）"

    echo "== init-server: ${SITE}（${D_HOST}:${D_PORT}）=="
    echo "将用 root 完成一次性初始化（密码仅本次运行时使用，deploy:system 加固后自动失效）："
    echo "  1. 创建部署账号 ${D_USER}（存在则跳过）"
    echo "  2. 安装公钥到其 authorized_keys（幂等）"
    echo "  3. 加入 sudo/wheel 组（deploy:system 首次交互 sudo 后自行安装命令白名单）"
    printf 'root 密码: '
    IFS= read -rs BOOT_PW
    echo
    [ -n "$BOOT_PW" ] || die "密码为空，取消"

    # 远端脚本（幂等）：账号名/公钥经 argv 传入（$1/$2），均非密
    SERVER_SH="$(mktemp)"
    trap 'rm -f "$SERVER_SH"' EXIT
    cat > "$SERVER_SH" <<'EOS'
set -eu
ADMIN="$1"
PUB="$2"
if ! id "$ADMIN" >/dev/null 2>&1; then
    useradd -m -s /bin/bash "$ADMIN"
    echo "  [ok] 已创建账号 ${ADMIN}"
else
    echo "  [skip] 账号已存在: $ADMIN"
fi
H="$(getent passwd "$ADMIN" | cut -d: -f6)"
install -d -m 700 -o "$ADMIN" -g "$ADMIN" "$H/.ssh"
touch "$H/.ssh/authorized_keys"
chown "$ADMIN:$ADMIN" "$H/.ssh/authorized_keys"
chmod 600 "$H/.ssh/authorized_keys"
if ! grep -qxF "$PUB" "$H/.ssh/authorized_keys"; then
    printf '%s\n' "$PUB" >> "$H/.ssh/authorized_keys"
    echo "  [ok] 公钥已装入 $ADMIN"
else
    echo "  [skip] 公钥已存在"
fi
GRP=""
grep -q '^%sudo'  /etc/sudoers 2>/dev/null && GRP=sudo
grep -q '^%wheel' /etc/sudoers 2>/dev/null && GRP=wheel
[ -n "$GRP" ] || { echo "未找到 sudo/wheel 组" >&2; exit 1; }
usermod -aG "$GRP" "$ADMIN"
echo "  [ok] $ADMIN 已加入 $GRP 组"
EOS

    # expect 模式：ssh 的 stdin 重定向远端脚本；密码经 env 只进 expect（不进 argv）
    # ssh 会把各 argv 用空格拼接后交远端 shell 二次分词——公钥含空格，必须
    # 整体引号传参（本地双引号包住远端单引号），否则远端 $2 只剩首个 token，
    # authorized_keys 被截断成 "ssh-ed25519"。公钥字符集（base64+受站点名
    # 校验的注释）不含单引号，远端单引号包裹安全。
    REMOTE_CMD="ssh $(ssh_opts_boot) root@$D_HOST \"sh -s '$S_ADMIN' '$(cat "$D_PUB")'\" < '$SERVER_SH'"
    BOOT_PW="$BOOT_PW" REMOTE_CMD="$REMOTE_CMD" expect <<'EEXP'
set timeout 60
log_user 1
spawn sh -c $env(REMOTE_CMD)
expect {
    -re {[Pp]ermission denied} {
        puts stderr "\n错误: root 认证失败（密码错误或该服务器禁止 root 密码登录）"
        exit 1
    }
    -re {[Pp]assword:} { send -- "$env(BOOT_PW)\r"; exp_continue }
    eof
}
catch wait result
exit [lindex $result 3]
EEXP

    # 回连验证：部署账号免密可用才算成功
    if ssh $(ssh_opts_probe) "$D_USER@$D_HOST" 'echo ok' >/dev/null 2>&1; then
        echo "== 完成：$D_USER 免密 SSH 可用 =="
        echo "下一步:"
        echo "  1. 补齐 intake 的 cert.common_name / cert.ip_san（如未填）"
        echo "  2. task license:init SITE=$SITE TEMPLATE=ops/sites/$SITE/intake.yaml"
        echo "  3. 建议在云控制台改掉/禁用 root 密码（双保险）"
    else
        die "初始化脚本已执行，但 $D_USER 免密回连失败（检查服务器 sshd 的 AllowUsers/认证配置）"
    fi
}

case "${1:-}" in
    preflight)   shift; [ $# -eq 1 ] || die "用法: site_bootstrap.sh preflight <站点>"; cmd_preflight "$1" ;;
    init-server) shift; [ $# -eq 1 ] || die "用法: site_bootstrap.sh init-server <站点>"; cmd_init_server "$1" ;;
    *) echo "用法: site_bootstrap.sh preflight|init-server <站点>" >&2; exit 2 ;;
esac
