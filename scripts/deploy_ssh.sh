#!/bin/sh
# deploy_ssh.sh —— AIFormly 生产部署（SSH 推送，幂等，全程无 root 登录）。
#
# 连接: cert.yaml  deploy 段（host/port/user/ssh_key，用户为 aiformly-admin）
# 供给: server.yaml（用户/目录/权限/防火墙/SSH 加固/systemd 安全项）
# 上下文: AIFORMLY_CONFIG_DIR（缺省 config/；多站点设为 ops/sites/<站点>/，
#         该目录含 cert.yaml/server.yaml/app.yaml/site.yaml —— 见 docs/multisite_ops_design.md §4）
#
# 部署目标：systemd + RHEL 系 Linux（firewalld/SELinux 语义），amd64/arm64
# —— 支持矩阵见 docs/deploy_design.md §1；其余发行版可手工部署（供给不承诺）。
#
# 子命令:
#   system    系统供给（幂等 ensure，可重复执行；含每日备份 timer）
#   all       首次部署: system → certs → app
#   certs     推送/轮换证书 → 归档旧证书 → 重启 → 校验
#   app       部署新版本: 上传 → SHA256 → DB 快照 → 原子切换 → 验证 → 失败回滚
#   config    仅推送运行配置 app.yaml（备份旧配置 → 替换 → 重启 → 校验，不动版本）
#   backup    手动触发一次远端 DB 快照（同 app 部署前的快照）
#   rollback  回滚（--version 指定目标版本，缺省自动选上一版本）
#   status    只读: 当前版本、证书有效期、服务健康、最近备份
#   verify    只读: 部署后校验（服务/health/证书/私钥/sshd/防火墙），失败 exit 1
#   logs      只读: 服务日志（journalctl，参数透传，如 -f / -n 100）
# 选项:
#   --dry-run          打印将执行的操作，不做任何变更
#   --release <目录>   app 指定 Release Bundle（缺省取最新的）
#   --version <v>      rollback 指定目标版本
#
# 多站点用法（Taskfile 已透传 SITE）: task deploy:app SITE=<站点>
# 证书材料路径取 cert.yaml paths 段——站点 cert.yaml 的 paths 指向
# ops/sites/<站点>/certs/（按站隔离），缺省 config/ 仍指向共享 certs/。
#
# 前提（一次性手动引导，之后本脚本全程无 root）:
#   1. 目标服务器上已存在 cert.yaml deploy.user 指定的账号（aiformly-admin），
#      且具备 sudo 权限（wheel 组即可）；root SSH 登录保持关闭。
#   2. ~/.ssh/ 下已配置 deploy.ssh_key 对应的公钥（authorized_keys）。
#   system 首次运行时会安装 /etc/sudoers.d/aiformly-deploy 命令白名单
#   （NOPASSWD，仅限部署所需命令），此后部署不再需要交互输入密码。
#
# 未知命令 exit 2；阶段失败 exit 非 0。
set -eu
cd "$(dirname "$0")/.."

usage() {
    # 提取文件头注释块（至 set -eu 前），去掉 "# " 前缀
    awk 'NR>=2 && /^set -eu$/{exit} NR>=2' "$0" | sed 's/^# \{0,1\}//'
}

CMD="${1:-}"
case "$CMD" in
    system|all|certs|app|config|backup|rollback|status|verify|logs) ;;
    *) usage >&2; exit 2 ;;
esac

# logs 子命令的参数整体透传给远端 journalctl，不走全局选项解析
LOG_ARGS=""
if [ "$CMD" = "logs" ] && [ $# -gt 1 ]; then
    shift
    LOG_ARGS="$*"
    set --
fi

DRY_RUN=0
RELEASE_DIR=""
ROLLBACK_VERSION=""
SHA256=""
[ $# -gt 0 ] && shift
while [ $# -gt 0 ]; do
    case "$1" in
        --dry-run) DRY_RUN=1 ;;
        --release)
            if [ $# -lt 2 ]; then
                echo "错误: --release 需要目录参数" >&2
                exit 2
            fi
            RELEASE_DIR=$2
            shift
            ;;
        --version)
            if [ $# -lt 2 ]; then
                echo "错误: --version 需要版本参数" >&2
                exit 2
            fi
            ROLLBACK_VERSION=$2
            shift
            ;;
        *) echo "未知选项: $1" >&2; exit 2 ;;
    esac
    shift
done

# 校验和工具（macOS/Linux 通吃）
if command -v sha256sum >/dev/null 2>&1; then
    SHA256=sha256sum
elif command -v shasum >/dev/null 2>&1; then
    SHA256="shasum -a 256"
else
    echo "错误: 需要 sha256sum 或 shasum" >&2
    exit 1
fi

# ==========================================
# 配置解析（零硬编码：全部来自 cert.yaml / server.yaml）
# 站点上下文：AIFORMLY_CONFIG_DIR（缺省 config/，多站点 = ops/sites/<站点>/）
# ==========================================

CONFIG_DIR="${AIFORMLY_CONFIG_DIR:-config}"
if [ ! -f "$CONFIG_DIR/cert.yaml" ]; then
    echo "错误: 配置目录缺少 cert.yaml: $CONFIG_DIR/cert.yaml（多站点用法: task deploy:<子命令> SITE=<站点>）" >&2
    exit 1
fi

# cert_path <paths 段键>: cert.yaml paths 段的相对路径（如 server_cert → certs/https/server.crt）
cert_path() {
    awk -v field="$1" '
        /^paths:/ { inp = 1; next }
        inp && /^[^ \t#]/ { inp = 0 }
        inp && $1 == field":" {
            v = $0; sub(/^[^:]*:[ \t]*/, "", v); sub(/[ \t]*#.*/, "", v); gsub(/"/, "", v)
            print v; exit
        }
    ' "$CONFIG_DIR/cert.yaml"
}

# deploy_field <字段>: cert.yaml deploy 段的标量值
deploy_field() {
    awk -v field="$1" '
        /^deploy:/ { indeploy=1; next }
        indeploy && /^[^ \t#]/ { indeploy=0 }
        indeploy && $1==field":" {
            v=$0; sub(/^[^:]*:[ \t]*/, "", v); sub(/[ \t]*#.*/, "", v); gsub(/"/, "", v)
            print v; exit
        }
    ' "$CONFIG_DIR/cert.yaml"
}

# sv_get <点分路径> [字段]: server.yaml 标量值（基于缩进的通用解析）
# 两种等价用法: sv_get service.user 或 sv_get service user
sv_get() {
    want="$1"
    if [ $# -gt 1 ]; then want="$1.$2"; fi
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
    ' "$CONFIG_DIR/server.yaml"
}

# sv_list <点分路径>: server.yaml 列表项（空格连接）
sv_list() {
    awk -v want="$1" '
        function full() { s=path[1]; for (i=2; i<=n; i++) s=s"."path[i]; return s }
        {
            if ($0 ~ /^[ \t]*#/) next
            match($0, /^[ \t]*/); indent=RLENGTH
            line=$0; sub(/^[ \t]*/, "", line)
            if (collect && indent > collect_indent && line ~ /^-/) {
                item=line; sub(/^-[ \t]*/, "", item); sub(/[ \t]*#.*/, "", item); gsub(/"/, "", item)
                if (item != "") printf "%s ", item
                next
            }
            if ($0 !~ /:/) next
            if (collect && indent <= collect_indent) collect=0
            key=$0; sub(/^[ \t]*/, "", key); sub(/:.*/, "", key)
            while (n > 0 && ind[n] >= indent) n--
            path[++n]=key; ind[n]=indent
            if (full() == want) { collect=1; collect_indent=indent }
        }
    ' "$CONFIG_DIR/server.yaml"
    echo ""
}

DEPLOY_HOST=$(deploy_field host)
DEPLOY_PORT=$(deploy_field port)
DEPLOY_USER=$(deploy_field user)
DEPLOY_KEY=$(deploy_field ssh_key)
SSH_KEY=${DEPLOY_KEY/#\~/$HOME}

if [ -z "$DEPLOY_HOST" ] || [ -z "$DEPLOY_USER" ]; then
    echo "错误: cert.yaml deploy 段缺少 host/user" >&2
    exit 1
fi

SSH_OPTS="-o BatchMode=yes -o ConnectTimeout=10 -p $DEPLOY_PORT -i $SSH_KEY"
SCP_OPTS="-o BatchMode=yes -o ConnectTimeout=10 -P $DEPLOY_PORT -i $SSH_KEY"
REMOTE="$DEPLOY_USER@$DEPLOY_HOST"

# 供给值（server.yaml）
SVC_NAME=$(sv_get service name)
SVC_USER=$(sv_get service user)
SVC_GROUP=$(sv_get service group)
SVC_RESTART=$(sv_get service restart)
SVC_RESTART_SEC=$(sv_get service restart_sec)
APP_DIR=$(sv_get directories.application)
CONF_DIR=$(sv_get directories.configuration)
DATA_DIR=$(sv_get directories.data)
LOGS_DIR=$(sv_get directories.logs)
BACKUP_DIR=$(sv_get directories.backups)
CERTS_DIR=$(sv_get directories.certificates)
KEYS_DIR=$(sv_get directories.keys)
MGT_CIDRS=$(sv_list network.management_cidrs)
APP_CIDRS=$(sv_list network.application_cidrs)
ZONE=$(sv_get network.firewall.zone)
PORT_SSH=$(sv_get network.ports ssh)
PORT_HTTP=$(sv_get network.ports http)
PORT_HTTPS=$(sv_get network.ports https)
ADMIN_USER=$(sv_get users.admin.name)
PERM_APP=$(sv_get permissions.application)
PERM_CONF=$(sv_get permissions.configuration)
PERM_DATA=$(sv_get permissions.data)
PERM_LOGS=$(sv_get permissions.logs)
PERM_BACKUPS=$(sv_get permissions.backups)
PERM_CERTS=$(sv_get permissions.certificates)
PERM_KEY=$(sv_get permissions.private_key)

# ==========================================
# 生成远端安装文件内容（本地生成，base64 传给远端，规避引号问题）
# ==========================================

# sudoers 命令白名单：仅限部署所需命令（deployment_commands 范围）
SUDOERS_CONTENT=$(cat <<'EOF'
# 由 AIFormly deploy_ssh.sh 安装（scripts/deploy_ssh.sh）。
# 限定 aiformly-admin 可免密执行部署所需命令（不含 shell/编辑器/任意删除）。
Cmnd_Alias AIFORMLY_DEPLOY_CMNDS = \
    /usr/sbin/useradd, /usr/sbin/groupadd, /usr/sbin/usermod, \
    /usr/bin/install, /usr/bin/chown, /usr/bin/chmod, /usr/bin/mkdir, \
    /usr/bin/mv, /usr/bin/firewall-cmd, /usr/bin/systemctl, \
    /usr/sbin/visudo, /usr/sbin/sshd, /usr/sbin/runuser, \
    /usr/bin/journalctl
ADMIN_PLACEHOLDER ALL=(root) NOPASSWD: AIFORMLY_DEPLOY_CMNDS
EOF
)
SUDOERS_CONTENT=$(printf '%s\n' "$SUDOERS_CONTENT" | sed "s/ADMIN_PLACEHOLDER/$ADMIN_USER/")

# systemd 单元（安全项全部来自 server.yaml service.security）
RW_PATHS=$(sv_list service.security.read_write_paths)
RW_PATHS=${RW_PATHS% }
UNIT_CONTENT=$(cat <<EOF
[Unit]
Description=AIFormly
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
User=$SVC_USER
Group=$SVC_GROUP
# 主题预设等随版本发布的静态资源按工作目录下 themes/ 解析
WorkingDirectory=$APP_DIR/current
ExecStart=$APP_DIR/current/aiformly -config $CONF_DIR/app.yaml
Restart=$SVC_RESTART
RestartSec=$SVC_RESTART_SEC
NoNewPrivileges=$(sv_get service.security no_new_privileges)
PrivateTmp=$(sv_get service.security private_tmp)
PrivateDevices=$(sv_get service.security private_devices)
ProtectSystem=$(sv_get service.security protect_system)
ProtectHome=$(sv_get service.security protect_home)
ProtectKernelTunables=$(sv_get service.security protect_kernel_tunables)
ProtectKernelModules=$(sv_get service.security protect_kernel_modules)
ProtectControlGroups=$(sv_get service.security protect_control_groups)
RestrictSUIDSGID=$(sv_get service.security restrict_suid_sgid)
LockPersonality=$(sv_get service.security lock_personality)
RestrictRealtime=$(sv_get service.security restrict_realtime)
ReadWritePaths=$RW_PATHS
# 绑定 80/443 特权端口所需（应用以非 root 运行）
AmbientCapabilities=CAP_NET_BIND_SERVICE
CapabilityBoundingSet=CAP_NET_BIND_SERVICE

[Install]
WantedBy=multi-user.target
EOF
)

# SSH 加固 drop-in（openEuler sshd 默认 Include sshd_config.d/*.conf）
SSH_ROOT=$(sv_get ssh permit_root_login)
SSH_ROOT=${SSH_ROOT/false/no}; SSH_ROOT=${SSH_ROOT/true/yes}
SSH_PWD=$(sv_get ssh.authentication password)
SSH_PWD=${SSH_PWD/false/no}; SSH_PWD=${SSH_PWD/true/yes}
ALLOW_USERS=$(sv_list ssh.allow_users)
ALLOW_USERS=${ALLOW_USERS% }
SSHD_CONTENT=$(cat <<EOF
# 由 AIFormly deploy_ssh.sh 安装（scripts/deploy_ssh.sh）
# 仅在确认密钥登录可用后安装（server.yaml: apply_hardening_after_key_test）
PermitRootLogin $SSH_ROOT
PasswordAuthentication $SSH_PWD
AllowUsers $ALLOW_USERS
EOF
)

# 禁用 core dump（server.yaml hardening.disable_core_dumps）
LIMITS_CONTENT=$(cat <<'EOF'
# 由 AIFormly deploy_ssh.sh 安装（scripts/deploy_ssh.sh）
* hard core 0
EOF
)

# 每日备份 timer（server.yaml backup 段；缺省启用、03:30、保留 30 天）
BK_ENABLED=$(sv_get backup enabled); BK_ENABLED=${BK_ENABLED:-true}
BK_SCHEDULE=$(sv_get backup schedule); BK_SCHEDULE=${BK_SCHEDULE:-"*-*-* 03:30:00"}
BK_RETENTION=$(sv_get backup retention_days); BK_RETENTION=${BK_RETENTION:-30}
BAK_SERVICE_CONTENT=$(cat <<EOF
# 由 AIFormly deploy_ssh.sh 安装（scripts/deploy_ssh.sh）
[Unit]
Description=AIFormly scheduled backup

[Service]
Type=oneshot
User=$SVC_USER
Group=$SVC_GROUP
ExecStart=$APP_DIR/current/aiformly -config $CONF_DIR/app.yaml -backup
# 保留策略：清理超期备份文件（backup 目录属 aiformly，find 以服务用户身份执行）
ExecStartPost=/usr/bin/find $BACKUP_DIR -type f -mtime +$BK_RETENTION -delete
NoNewPrivileges=true
PrivateTmp=true
EOF
)
BAK_TIMER_CONTENT=$(cat <<EOF
# 由 AIFormly deploy_ssh.sh 安装（scripts/deploy_ssh.sh）
[Unit]
Description=AIFormly daily backup timer

[Timer]
OnCalendar=$BK_SCHEDULE
Persistent=true
RandomizedDelaySec=300

[Install]
WantedBy=timers.target
EOF
)

# ==========================================
# preflight
# ==========================================

run_preflight() {
    echo "== preflight（${REMOTE}）=="
    if [ "$(sv_get deployment require_ssh_key)" = "true" ] && [ ! -f "$SSH_KEY" ]; then
        echo "错误: SSH 私钥不存在: $SSH_KEY" >&2
        exit 1
    fi
    # 只读检查（server.yaml deployment.check_* 用于后续 certs/app 批次的行为开关）
    ssh $SSH_OPTS "$REMOTE" 'sh -s' <<'CHECKS'
            id="$(grep -o '^ID=.*' /etc/os-release | cut -d= -f2 | tr -d '"')"
            echo "  os          = $id"
            arch=$(uname -m)
            echo "  arch        = $arch"
            case "$arch" in x86_64|aarch64) ;; *) echo "不支持的架构: $arch" >&2; exit 1 ;; esac
            [ -d /run/systemd/system ] && echo "  systemd     = ok" || { echo "错误: 无 systemd" >&2; exit 1; }
            command -v firewall-cmd >/dev/null && echo "  firewalld   = ok" || { echo "错误: 缺少 firewalld" >&2; exit 1; }
            command -v getenforce >/dev/null && echo "  selinux     = $(getenforce)" || echo "  selinux     = 不可用"
            if sudo -n true 2>/dev/null; then
                echo "  sudo        = 免密可用"
            else
                echo "  sudo        = 需要密码（首次 system 将提示一次）"
            fi
CHECKS
    echo "preflight 通过。"
}

# ==========================================
# system 子命令：幂等系统供给
# ==========================================

build_system_script() {
    script=$(mktemp)
    {
        # 值与文件内容经 base64/单行变量传入，远端脚本本体不做本地展开
        printf 'ADMIN_USER=%q\n' "$ADMIN_USER"
        printf 'SVC_NAME=%q\n' "$SVC_NAME"
        printf 'SVC_USER=%q\n' "$SVC_USER"
        printf 'SVC_GROUP=%q\n' "$SVC_GROUP"
        printf 'APP_DIR=%q\n' "$APP_DIR"
        printf 'CONF_DIR=%q\n' "$CONF_DIR"
        printf 'DATA_DIR=%q\n' "$DATA_DIR"
        printf 'LOGS_DIR=%q\n' "$LOGS_DIR"
        printf 'BACKUP_DIR=%q\n' "$BACKUP_DIR"
        printf 'CERTS_DIR=%q\n' "$CERTS_DIR"
        printf 'KEYS_DIR=%q\n' "$KEYS_DIR"
        printf 'PERM_APP=%q\n' "$PERM_APP"
        printf 'PERM_CONF=%q\n' "$PERM_CONF"
        printf 'PERM_DATA=%q\n' "$PERM_DATA"
        printf 'PERM_LOGS=%q\n' "$PERM_LOGS"
        printf 'PERM_BACKUPS=%q\n' "$PERM_BACKUPS"
        printf 'PERM_CERTS=%q\n' "$PERM_CERTS"
        printf 'PERM_KEY=%q\n' "$PERM_KEY"
        printf 'MGT_CIDRS=%q\n' "$MGT_CIDRS"
        printf 'APP_CIDRS=%q\n' "$APP_CIDRS"
        printf 'ZONE=%q\n' "$ZONE"
        printf 'PORT_SSH=%q\n' "$PORT_SSH"
        printf 'PORT_HTTP=%q\n' "$PORT_HTTP"
        printf 'PORT_HTTPS=%q\n' "$PORT_HTTPS"
        printf 'AIFORMLY_SHELL=%q\n' "$(sv_get users.application.shell)"
        printf 'AIFORMLY_CREATE=%q\n' "$(sv_get users.application.create)"
        printf 'SELINUX_AUTO=%q\n' "$(sv_get selinux change_mode_automatically)"
        printf 'CORE_DUMPS_DISABLE=%q\n' "$(sv_get hardening disable_core_dumps)"
        printf 'SSHD_MODIFY=%q\n' "$(sv_get hardening modify_ssh_config)"
        printf 'SUDOERS_B64=%s\n' "$(printf '%s' "$SUDOERS_CONTENT" | base64)"
        printf 'UNIT_B64=%s\n' "$(printf '%s' "$UNIT_CONTENT" | base64)"
        printf 'SSHD_B64=%s\n' "$(printf '%s' "$SSHD_CONTENT" | base64)"
        printf 'LIMITS_B64=%s\n' "$(printf '%s' "$LIMITS_CONTENT" | base64)"
        printf 'BK_ENABLED=%q\n' "$BK_ENABLED"
        printf 'BK_RETENTION=%q\n' "$BK_RETENTION"
        printf 'BAK_SERVICE_B64=%s\n' "$(printf '%s' "$BAK_SERVICE_CONTENT" | base64)"
        printf 'BAK_TIMER_B64=%s\n' "$(printf '%s' "$BAK_TIMER_CONTENT" | base64)"
        cat <<'REMOTE'
set -eu
ensure_group_user() {
    if ! getent group "$SVC_GROUP" >/dev/null; then
        sudo groupadd "$SVC_GROUP"; echo "  [set] 组 $SVC_GROUP"
    else echo "  [ok] 组 $SVC_GROUP"; fi
    if ! id -u "$SVC_USER" >/dev/null 2>&1; then
        sudo useradd -r -g "$SVC_GROUP" -s "$AIFORMLY_SHELL" -d "$DATA_DIR" "$SVC_USER"
        echo "  [set] 系统用户 $SVC_USER"
    else
        sudo usermod -s "$AIFORMLY_SHELL" -d "$DATA_DIR" "$SVC_USER"
        echo "  [ok] 系统用户 $SVC_USER"
    fi
}

ensure_dir() { # $1=目录 $2=属主 $3=组 $4=权限
    need=1
    if [ -d "$1" ] \
        && [ "$(stat -c %U "$1")" = "$2" ] && [ "$(stat -c %G "$1")" = "$3" ] \
        && [ "$(stat -c %a "$1")" = "$4" ]; then
        need=0
    fi
    if [ "$need" = 1 ]; then
        sudo mkdir -p "$1"
        sudo chown "$2:$3" "$1"
        sudo chmod "$4" "$1"
        echo "  [set] $1 ($2:$3 $4)"
    else
        echo "  [ok] $1 ($2:$3 $4)"
    fi
}

ensure_file() { # $1=b64内容 $2=目标 $3=属主 $4=组 $5=权限 $6=前置校验命令(可空，作用于临时文件 "$1")
    tmp=$(mktemp)
    printf '%s' "$1" | base64 -d > "$tmp"
    if [ -n "$6" ] && ! sudo sh -c "$6 \"\$1\"" _ "$tmp"; then
        echo "错误: $2 前置校验失败" >&2; rm -f "$tmp"; exit 1
    fi
    if [ -f "$2" ] && cmp -s "$tmp" "$2"; then
        echo "  [ok] $2"; rm -f "$tmp"
    else
        sudo install -m "$5" -o "$3" -g "$4" "$tmp" "$2"
        echo "  [set] $2"; rm -f "$tmp"; changed=1
    fi
}

changed=0
echo "== system 供给 =="
ensure_group_user

echo "-- 目录与权限 --"
ensure_dir "$APP_DIR"    root      "$SVC_GROUP" "$PERM_APP"
ensure_dir "$CONF_DIR"   root      "$SVC_GROUP" "$PERM_CONF"
ensure_dir "$KEYS_DIR"   "$SVC_USER" "$SVC_GROUP" "$PERM_KEY"
ensure_dir "$DATA_DIR"   "$SVC_USER" "$SVC_GROUP" "$PERM_DATA"
ensure_dir "$LOGS_DIR"   "$SVC_USER" "$SVC_GROUP" "$PERM_LOGS"
ensure_dir "$BACKUP_DIR" "$SVC_USER" "$SVC_GROUP" "$PERM_BACKUPS"
ensure_dir "$CERTS_DIR"  "$SVC_USER" "$SVC_GROUP" "$PERM_CERTS"

echo "-- sudoers 白名单 --"
ensure_file "$SUDOERS_B64" "/etc/sudoers.d/aiformly-deploy" root root 0440 \
    "sudo visudo -cf"
echo "  （此后部署命令免密，仅限白名单范围）"

echo "-- systemd 单元 --"
changed=0
ensure_file "$UNIT_B64" "/etc/systemd/system/$SVC_NAME.service" root root 0644 ""
if [ "$BK_ENABLED" = "true" ]; then
    echo "-- 每日备份 timer（$BK_SCHEDULE，保留 $BK_RETENTION 天）--"
    ensure_file "$BAK_SERVICE_B64" "/etc/systemd/system/$SVC_NAME-backup.service" root root 0644 ""
    ensure_file "$BAK_TIMER_B64" "/etc/systemd/system/$SVC_NAME-backup.timer" root root 0644 ""
fi
if [ "$changed" = 1 ]; then
    sudo systemctl daemon-reload; echo "  [set] daemon-reload"
fi
if [ "$BK_ENABLED" = "true" ]; then
    sudo systemctl enable --now "$SVC_NAME-backup.timer" >/dev/null 2>&1 \
        && echo "  [ok] 备份 timer 已启用（systemctl list-timers $SVC_NAME-backup 查看）" \
        || echo "  [warn] 备份 timer 启用失败（应用未部署时 ExecStart 会失败，属预期）"
fi

echo "-- SSH 加固 --"
if [ "$SSHD_MODIFY" = "true" ]; then
    ensure_file "$SSHD_B64" "/etc/ssh/sshd_config.d/aiformly-hardening.conf" root root 0600 \
        "sudo sshd -t -f"
    sudo systemctl reload sshd || sudo systemctl reload sshd.service
fi

echo "-- core dump 禁用 --"
if [ "$CORE_DUMPS_DISABLE" = "true" ]; then
    ensure_file "$LIMITS_B64" "/etc/security/limits.d/aiformly.conf" root root 0644 ""
fi

echo "-- 防火墙 --"
changed_fw=0
ensure_rule() { # $1=rich rule
    if sudo firewall-cmd --zone="$ZONE" --query-rich-rule="$1" >/dev/null 2>&1; then
        echo "  [ok] $1"
    else
        sudo firewall-cmd --permanent --zone="$ZONE" --add-rich-rule="$1" >/dev/null
        echo "  [set] $1"; changed_fw=1
    fi
}
for cidr in $MGT_CIDRS; do
    ensure_rule "family=ipv4 source address=$cidr port port=$PORT_SSH protocol=tcp accept"
done
for cidr in $APP_CIDRS; do
    ensure_rule "family=ipv4 source address=$cidr port port=$PORT_HTTP protocol=tcp accept"
    ensure_rule "family=ipv4 source address=$cidr port port=$PORT_HTTPS protocol=tcp accept"
done
if [ "$changed_fw" = 1 ]; then
    sudo firewall-cmd --reload >/dev/null; echo "  [set] firewall-cmd --reload"
fi

echo "-- SELinux --"
if command -v getenforce >/dev/null; then
    mode=$(getenforce)
    echo "  当前模式: $mode"
    if [ "$mode" != "Enforcing" ] && [ "$SELINUX_AUTO" != "true" ]; then
        echo "  警告: SELinux 非 Enforcing（server.yaml 禁止自动变更），请人工确认"
    fi
fi

echo "system 供给完成。"
REMOTE
    } > "$script"
    printf '%s' "$script"
}

# ==========================================
# certs 子命令：推送/轮换证书
# ==========================================

build_certs_script() {
    script=$(mktemp)
    {
        printf 'CERTS_DIR=%q\n' "$CERTS_DIR"
        printf 'SVC_NAME=%q\n' "$SVC_NAME"
        printf 'SVC_USER=%q\n' "$SVC_USER"
        printf 'SVC_GROUP=%q\n' "$SVC_GROUP"
        printf 'APP_DIR=%q\n' "$APP_DIR"
        printf 'UPLOAD_DIR=%q\n' "$CERT_UPLOAD_DIR"
        printf 'LOCAL_FP=%q\n' "$CERT_FP"
        printf 'VERIFY_FLAG=%q\n' "$(sv_get deployment verify_https_after_install)"
        cat <<'REMOTE'
set -eu
td=$UPLOAD_DIR
trap 'rm -rf "$td"' EXIT

echo "-- 归档旧证书 --"
if [ -f "$CERTS_DIR/server.crt" ] || [ -f "$CERTS_DIR/server.key" ]; then
    ts=$(date -u +%Y%m%dT%H%M%S)
    sudo mkdir -p "$CERTS_DIR/archive/$ts"
    for f in server.crt server.key; do
        if [ -f "$CERTS_DIR/$f" ]; then
            sudo mv "$CERTS_DIR/$f" "$CERTS_DIR/archive/$ts/$f"
        fi
    done
    echo "  [set] 旧证书已归档到 $CERTS_DIR/archive/$ts"
else
    echo "  [ok] 无旧证书"
fi

echo "-- 安装新证书 --"
sudo mv "$td/server.crt" "$td/server.key" "$CERTS_DIR/"
sudo chown "$SVC_USER:$SVC_GROUP" "$CERTS_DIR/server.crt" "$CERTS_DIR/server.key"
sudo chmod 600 "$CERTS_DIR/server.crt" "$CERTS_DIR/server.key"
echo "  [set] $CERTS_DIR/server.crt / server.key (aiformly 0600)"

echo "-- 服务生效检查 --"
if [ -x "$APP_DIR/current/aiformly" ]; then
    sudo systemctl restart "$SVC_NAME"
    sleep 2
    sudo systemctl is-active --quiet "$SVC_NAME" \
        && echo "  [ok] $SVC_NAME 已重启并运行" \
        || { echo "错误: $SVC_NAME 重启后未运行" >&2; exit 1; }
else
    echo "  [skip] 应用尚未部署（$APP_DIR/current 不存在），证书将在 app 部署后生效"
    exit 0
fi

if [ "$VERIFY_FLAG" != "true" ]; then
    echo "verify_https_after_install=false，跳过在线校验"
    exit 0
fi

echo "-- 在线校验 --"
health() {
    curl -sk https://127.0.0.1/api/health 2>/dev/null \
        || wget --no-check-certificate -qO- https://127.0.0.1/api/health 2>/dev/null
}
echo "  health: $(health)"
served_fp=$(echo | openssl s_client -connect 127.0.0.1:443 2>/dev/null \
    | openssl x509 -noout -fingerprint -sha256 2>/dev/null | cut -d= -f2)
if [ -z "$served_fp" ]; then
    echo "错误: 无法读取服务器在线证书" >&2; exit 1
fi
echo "  本地指纹: $LOCAL_FP"
echo "  在线指纹: $served_fp"
if [ "$served_fp" != "$LOCAL_FP" ]; then
    echo "错误: 在线证书与推送证书指纹不一致" >&2; exit 1
fi
echo "  [ok] 在线证书与推送证书一致"
REMOTE
    } > "$script"
    printf '%s' "$script"
}

# ==========================================
# app 子命令：部署新版本（上传 → SHA256 → DB 快照 → 原子切换 → 验证 → 失败回滚）
# ==========================================

# resolve_release [release_dir]: 解析要部署的 Release Bundle（缺省取最新的）
resolve_release() {
    if [ -n "$RELEASE_DIR" ]; then
        echo "$RELEASE_DIR"
        return
    fi
    newest=$(ls -td release/*/ 2>/dev/null | head -1 || true)
    if [ -z "$newest" ]; then
        echo "" >&2
        return
    fi
    echo "${newest%/}"
}

build_app_script() {
    script=$(mktemp)
    {
        printf 'APP_DIR=%q\n' "$APP_DIR"
        printf 'CONF_DIR=%q\n' "$CONF_DIR"
        printf 'CERTS_DIR=%q\n' "$CERTS_DIR"
        printf 'UPLOAD_DIR=%q\n' "$APP_UPLOAD_DIR"
        printf 'SVC_NAME=%q\n' "$SVC_NAME"
        printf 'SVC_USER=%q\n' "$SVC_USER"
        printf 'SVC_GROUP=%q\n' "$SVC_GROUP"
        printf 'PERM_APP=%q\n' "$PERM_APP"
        printf 'APP_SHA=%q\n' "$APP_SHA"
        printf 'APPYAML_SHA=%q\n' "$APPYAML_SHA"
        printf 'CRT_SHA=%q\n' "$CRT_SHA"
        printf 'KEY_SHA=%q\n' "$KEY_SHA"
        printf 'VERIFY_FLAG=%q\n' "$(sv_get deployment verify_https_after_install)"
        printf 'ROLLBACK_FLAG=%q\n' "$(sv_get deployment rollback_on_failure)"
        cat <<'REMOTE'
set -eu
td=$UPLOAD_DIR
trap 'rm -rf "$td"' EXIT

echo "-- SHA256 校验 --"
check_sha() { # $1=文件 $2=期望值 $3=名称
    actual=$(sha256sum "$1" | cut -d' ' -f1)
    if [ "$actual" != "$2" ]; then
        echo "错误: $3 校验和不匹配" >&2
        exit 1
    fi
    echo "  [ok] $3"
}
check_sha "$td/aiformly" "$APP_SHA" "aiformly"
check_sha "$td/app.yaml" "$APPYAML_SHA" "app.yaml"
check_sha "$td/server.crt" "$CRT_SHA" "server.crt"
check_sha "$td/server.key" "$KEY_SHA" "server.key"

version=$(tr -d ' \t\n' < "$td/VERSION")
rel_dir="$APP_DIR/releases/$version"
prev=""
if [ -e "$APP_DIR/current" ]; then
    prev=$(readlink "$APP_DIR/current" || true)
fi
echo "  部署版本: $version（上一版本: ${prev:-无}）"

rollback() {
    if [ "$ROLLBACK_FLAG" != "true" ]; then
        echo "rollback_on_failure=false，保留失败现场" >&2
        return
    fi
    echo "-- 自动回滚 --"
    if [ -n "$prev" ]; then
        ln -sfn "$prev" "$APP_DIR/.current.rollback"
        sudo mv -f "$APP_DIR/.current.rollback" "$APP_DIR/current"
        sudo systemctl restart "$SVC_NAME" && echo "  [set] 已回滚到 $prev"
    else
        echo "  首次部署失败，无回滚目标（现场保留排查）" >&2
    fi
}

echo "-- DB 升级前快照 --"
if [ -x "$APP_DIR/current/aiformly" ]; then
    if sudo runuser -u "$SVC_USER" -- "$APP_DIR/current/aiformly" -config "$CONF_DIR/app.yaml" -backup; then
        echo "  [ok] 快照完成（见 app.yaml backup.directory）"
    else
        echo "错误: 升级前快照失败，中止部署" >&2
        exit 1
    fi
else
    echo "  [skip] 首次部署，无数据库可快照"
fi

echo "-- 安装版本文件 --"
sudo mkdir -p "$rel_dir"
sudo install -m "$PERM_APP" -o root -g "$SVC_GROUP" "$td/aiformly" "$rel_dir/aiformly"
sudo install -m 0644 -o root -g "$SVC_GROUP" "$td/VERSION" "$rel_dir/VERSION"
# 主题预设随版本发布（sudoers 白名单无 cp，用 install 逐个就位；
# 文件名白名单在服务端另有校验，此处不做过滤）
if [ -d "$td/themes" ]; then
    sudo mkdir -p "$rel_dir/themes"
    for f in "$td/themes"/*.css; do
        [ -f "$f" ] || continue
        sudo install -m 0644 -o root -g "$SVC_GROUP" "$f" "$rel_dir/themes/$(basename "$f")"
    done
    echo "  [set] $rel_dir/themes（$(ls -1 "$td/themes"/*.css 2>/dev/null | wc -l | tr -d ' ') 个）"
fi
echo "  [set] $rel_dir"

echo "-- 证书就位（缺失时） --"
if [ ! -f "$CERTS_DIR/server.crt" ]; then
    sudo install -m 0600 -o "$SVC_USER" -g "$SVC_GROUP" "$td/server.crt" "$CERTS_DIR/server.crt"
    sudo install -m 0600 -o "$SVC_USER" -g "$SVC_GROUP" "$td/server.key" "$CERTS_DIR/server.key"
    echo "  [set] 首次部署，证书已从 Bundle 安装"
else
    echo "  [ok] 证书已存在（由 certs 阶段管理）"
fi

echo "-- 运行配置 app.yaml --"
if [ ! -f "$CONF_DIR/app.yaml" ]; then
    sudo install -m 0640 -o root -g "$SVC_GROUP" "$td/app.yaml" "$CONF_DIR/app.yaml"
    echo "  [set] 首次部署，已安装基线配置"
elif cmp -s "$td/app.yaml" "$CONF_DIR/app.yaml"; then
    echo "  [ok] 配置与 Bundle 一致"
else
    echo "  [warn] 服务器现有 app.yaml 与 Bundle 不同，保留服务器版本（请人工核对差异）"
fi

echo "-- 原子切换 current --"
ln -sfn "$rel_dir" "$APP_DIR/.current.new"
sudo mv -f "$APP_DIR/.current.new" "$APP_DIR/current"
echo "  [set] current -> $rel_dir"

echo "-- 重启服务 --"
sudo systemctl restart "$SVC_NAME"
sleep 2
if ! sudo systemctl is-active --quiet "$SVC_NAME"; then
    echo "错误: $SVC_NAME 启动失败" >&2
    rollback
    exit 1
fi
echo "  [ok] $SVC_NAME 运行中"

echo "-- 在线校验 --"
health() {
    curl -sk https://127.0.0.1/api/health 2>/dev/null \
        || wget --no-check-certificate -qO- https://127.0.0.1/api/health 2>/dev/null
}
if ! health | grep -q '"status":"ok"'; then
    echo "错误: health 校验失败: $(health)" >&2
    rollback
    exit 1
fi
echo "  [ok] health: $(health)"
if [ "$VERIFY_FLAG" = "true" ]; then
    served_fp=$(echo | openssl s_client -connect 127.0.0.1:443 2>/dev/null \
        | openssl x509 -noout -fingerprint -sha256 2>/dev/null | cut -d= -f2)
    if [ -n "$served_fp" ]; then
        echo "  [ok] HTTPS 证书在线可读: $served_fp"
    else
        echo "  [warn] 无法读取在线证书指纹（服务可能仍在启动）"
    fi
fi

echo "app 部署完成: $version"
REMOTE
    } > "$script"
    printf '%s' "$script"
}

run_system() {
        run_preflight
        script=$(build_system_script)
        if [ "$DRY_RUN" = 1 ]; then
            echo "-- DRY-RUN: 以下为将在 ${REMOTE} 上执行的脚本 --"
            cat "$script"
            rm -f "$script"
            exit 0
        fi
        echo "== system（${REMOTE}）=="
        # -tt: 首次运行时允许 sudo 密码提示；白名单装好后全程免密
        ssh $SSH_OPTS -tt "$REMOTE" sh -s < "$script"
        rm -f "$script"
}

run_certs() {
        run_preflight
        # 本地门禁：证书存在且通过 cert-tool 校验（推送绝不签发）
        # 证书材料路径取 cert.yaml paths 段（站点上下文 = ops/sites/<站点>/certs/）
        SRV_CRT=$(cert_path server_cert)
        SRV_KEY=$(cert_path server_key)
        if [ ! -f "$SRV_CRT" ] || [ ! -f "$SRV_KEY" ]; then
            echo "错误: 服务端证书/私钥缺失（$SRV_CRT / $SRV_KEY），请先执行: cert-tool https create && cert-tool https sign" >&2
            exit 1
        fi
        echo "本地校验服务端证书（链/SAN/有效期/私钥匹配）..."
        go run ./cmd/cert-tool https verify --config "$CONFIG_DIR/cert.yaml"
        CERT_FP=$(openssl x509 -in "$SRV_CRT" -noout -fingerprint -sha256 | cut -d= -f2)
        CERT_UPLOAD_DIR=""
        script=$(build_certs_script)
        if [ "$DRY_RUN" = 1 ]; then
            echo "-- DRY-RUN: 以下为将在 ${REMOTE} 上执行的脚本 --"
            cat "$script"
            rm -f "$script"
            exit 0
        fi
        echo "== certs（${REMOTE}）=="
        CERT_UPLOAD_DIR=$(ssh $SSH_OPTS "$REMOTE" mktemp -d)
        rm -f "$script"
        script=$(build_certs_script)
        scp $SCP_OPTS "$SRV_CRT" "$SRV_KEY" "$REMOTE:$CERT_UPLOAD_DIR/"
        ssh $SSH_OPTS "$REMOTE" sh -s < "$script"
        rm -f "$script"
}

run_app() {
        run_preflight
        bundle=$(resolve_release)
        if [ -z "$bundle" ]; then
            echo "错误: 未找到 Release Bundle，请先执行 scripts/build_release.sh（或 --release 指定）" >&2
            exit 1
        fi
        echo "Release Bundle: $bundle"
        # 架构选择：远端 uname -m → Go 架构名
        rarch=$(ssh $SSH_OPTS "$REMOTE" uname -m)
        case "$rarch" in
            x86_64) garch=amd64 ;;
            aarch64) garch=arm64 ;;
            *) echo "错误: 不支持的远端架构: $rarch" >&2; exit 1 ;;
        esac
        if [ ! -f "$bundle/aiformly-linux-$garch" ]; then
            echo "错误: Bundle 缺少 $garch 架构二进制（$bundle）" >&2
            exit 1
        fi
        APP_SHA=$("$SHA256" "$bundle/aiformly-linux-$garch" | cut -d' ' -f1)
        APPYAML_SHA=$("$SHA256" "$bundle/app.yaml" | cut -d' ' -f1)
        CRT_SHA=$("$SHA256" "$bundle/certs/server.crt" | cut -d' ' -f1)
        KEY_SHA=$("$SHA256" "$bundle/certs/server.key" | cut -d' ' -f1)
        APP_UPLOAD_DIR=""
        script=$(build_app_script)
        if [ "$DRY_RUN" = 1 ]; then
            echo "-- DRY-RUN: 以下为将在 ${REMOTE} 上执行的脚本 --"
            cat "$script"
            rm -f "$script"
            exit 0
        fi
        echo "== app（${REMOTE}，linux/$garch，版本 $(cat "$bundle/VERSION")）=="
        APP_UPLOAD_DIR=$(ssh $SSH_OPTS "$REMOTE" mktemp -d)
        rm -f "$script"
        script=$(build_app_script)
        scp $SCP_OPTS "$bundle/aiformly-linux-$garch" "$REMOTE:$APP_UPLOAD_DIR/aiformly"
        scp $SCP_OPTS "$bundle/app.yaml" "$bundle/VERSION" \
            "$bundle/certs/server.crt" "$bundle/certs/server.key" "$REMOTE:$APP_UPLOAD_DIR/"
        # 主题预设目录（Bundle themes/*.css；服务端缺目录时 fail-open）
        if [ -d "$bundle/themes" ]; then
            scp $SCP_OPTS -r "$bundle/themes" "$REMOTE:$APP_UPLOAD_DIR/"
        fi
        ssh $SSH_OPTS "$REMOTE" sh -s < "$script"
        rm -f "$script"
        # 台账回写（P2）：CONFIG_DIR 为站点目录且含 site.yaml 时更新 deployed 段
        if [ -f "$CONFIG_DIR/site.yaml" ]; then
            sh scripts/ops_writeback.sh set "$CONFIG_DIR/site.yaml" deployed.version "$(cat "$bundle/VERSION")"
            sh scripts/ops_writeback.sh set "$CONFIG_DIR/site.yaml" deployed.date "$(date '+%F')"
            sh scripts/ops_writeback.sh set "$CONFIG_DIR/site.yaml" deployed.host "$DEPLOY_HOST"
            echo "台账已回写: $CONFIG_DIR/site.yaml（deployed.version/date/host）"
        fi
}

# ==========================================
# config 子命令：仅推送运行配置 app.yaml（不动版本）
# 备份旧配置 → 替换 → 重启 → 校验 → 失败自动恢复旧配置
# ==========================================

build_config_script() {
    script=$(mktemp)
    {
        printf 'CONF_DIR=%q\n' "$CONF_DIR"
        printf 'SVC_NAME=%q\n' "$SVC_NAME"
        printf 'SVC_GROUP=%q\n' "$SVC_GROUP"
        printf 'UPLOAD_DIR=%q\n' "$CFG_UPLOAD_DIR"
        printf 'APPYAML_SHA=%q\n' "$APPYAML_SHA"
        cat <<'REMOTE'
set -eu
td=$UPLOAD_DIR
trap 'rm -rf "$td"' EXIT

echo "-- SHA256 校验 --"
actual=$(sha256sum "$td/app.yaml" | cut -d' ' -f1)
[ "$actual" = "$APPYAML_SHA" ] || { echo "错误: app.yaml 校验和不匹配" >&2; exit 1; }
echo "  [ok] app.yaml"

if [ ! -f "$CONF_DIR/app.yaml" ]; then
    echo "错误: 服务器尚无 $CONF_DIR/app.yaml（请先走 deploy:all 完成首次部署）" >&2
    exit 1
fi

echo "-- 备份现有配置 --"
bak="$CONF_DIR/app.yaml.bak.$(date -u +%Y%m%dT%H%M%S)"
sudo install -m 0640 -o root -g "$SVC_GROUP" "$CONF_DIR/app.yaml" "$bak"
echo "  [set] $bak"

echo "-- 安装新配置 --"
sudo install -m 0640 -o root -g "$SVC_GROUP" "$td/app.yaml" "$CONF_DIR/app.yaml"
echo "  [set] $CONF_DIR/app.yaml"

echo "-- 重启服务 --"
sudo systemctl restart "$SVC_NAME"
sleep 2
if ! sudo systemctl is-active --quiet "$SVC_NAME"; then
    echo "错误: $SVC_NAME 启动失败，恢复旧配置" >&2
    sudo install -m 0640 -o root -g "$SVC_GROUP" "$bak" "$CONF_DIR/app.yaml"
    sudo systemctl restart "$SVC_NAME" || true
    exit 1
fi
echo "  [ok] $SVC_NAME 运行中"

echo "-- 在线校验 --"
health=$(curl -sk https://127.0.0.1/api/health 2>/dev/null \
    || wget --no-check-certificate -qO- https://127.0.0.1/api/health 2>/dev/null || echo 失败)
echo "  health: $health"
echo "$health" | grep -q '"status":"ok"' || { echo "错误: health 校验失败" >&2; exit 1; }
echo "config 更新完成（旧配置备份: $bak）"
REMOTE
    } > "$script"
    printf '%s' "$script"
}

run_config() {
        run_preflight
        src="$CONFIG_DIR/app.yaml"
        if [ ! -f "$src" ]; then
            echo "错误: 运行配置不存在: $src（多站点先 task license:init SITE=<站点> 生成并编辑）" >&2
            exit 1
        fi
        APPYAML_SHA=$("$SHA256" "$src" | cut -d' ' -f1)
        CFG_UPLOAD_DIR=""
        script=$(build_config_script)
        if [ "$DRY_RUN" = 1 ]; then
            echo "-- DRY-RUN: 以下为将在 ${REMOTE} 上执行的脚本 --"
            cat "$script"
            rm -f "$script"
            exit 0
        fi
        echo "== config（${REMOTE}）=="
        CFG_UPLOAD_DIR=$(ssh $SSH_OPTS "$REMOTE" mktemp -d)
        rm -f "$script"
        script=$(build_config_script)
        scp $SCP_OPTS "$src" "$REMOTE:$CFG_UPLOAD_DIR/app.yaml"
        ssh $SSH_OPTS "$REMOTE" sh -s < "$script"
        rm -f "$script"
}

# ==========================================
# backup 子命令：手动触发一次远端 DB 快照（与升级前快照同一机制）
# ==========================================

run_backup() {
        run_preflight
        if [ "$DRY_RUN" = 1 ]; then
            echo "-- DRY-RUN: 将执行远端快照 --"
            echo "  sudo runuser -u $SVC_USER -- $APP_DIR/current/aiformly -config $CONF_DIR/app.yaml -backup"
            exit 0
        fi
        echo "== backup（${REMOTE}）=="
        ssh $SSH_OPTS "$REMOTE" "sudo runuser -u '$SVC_USER' -- '$APP_DIR/current/aiformly' -config '$CONF_DIR/app.yaml' -backup"
        echo "快照完成（目标目录见站点 app.yaml 的 backup.directory）"
}

# ==========================================
# status 子命令：只读状态查看
# ==========================================

build_status_script() {
    script=$(mktemp)
    {
        printf 'APP_DIR=%q\n' "$APP_DIR"
        printf 'BACKUP_DIR=%q\n' "$BACKUP_DIR"
        printf 'SVC_NAME=%q\n' "$SVC_NAME"
        printf 'SVC_USER=%q\n' "$SVC_USER"
        cat <<'REMOTE'
set -eu
echo "服务: $(systemctl is-active "$SVC_NAME" 2>/dev/null || echo inactive)/$(systemctl is-enabled "$SVC_NAME" 2>/dev/null || echo disabled)"
if [ -e "$APP_DIR/current" ]; then
    echo "当前版本: $(tr -d ' \t\n' < "$APP_DIR/current/VERSION" 2>/dev/null || echo 未知)（$APP_DIR/current -> $(readlink "$APP_DIR/current")）"
else
    echo "当前版本: 未部署"
fi
echo "已安装版本:"
ls -1 "$APP_DIR/releases" 2>/dev/null | sed 's/^/  /' || echo "  （无）"
echo "HTTPS 证书（在线读取）:"
served=$(echo | openssl s_client -connect 127.0.0.1:443 2>/dev/null | openssl x509 -noout -dates -fingerprint -sha256 2>/dev/null || true)
if [ -n "$served" ]; then
    echo "$served" | sed 's/^/  /'
else
    echo "  （无法读取）"
fi
echo "健康检查: $(curl -sk https://127.0.0.1/api/health 2>/dev/null || wget --no-check-certificate -qO- https://127.0.0.1/api/health 2>/dev/null || echo 失败)"
echo "最近备份:"
sudo runuser -u "$SVC_USER" -- sh -c "ls -lt '$BACKUP_DIR' 2>/dev/null | head -6" || echo "  （无）"
REMOTE
    } > "$script"
    printf '%s' "$script"
}

# ==========================================
# verify 子命令：只读部署后校验（fail>0 则 exit 1）
# ==========================================

build_verify_script() {
    script=$(mktemp)
    {
        printf 'APP_DIR=%q\n' "$APP_DIR"
        printf 'CONF_DIR=%q\n' "$CONF_DIR"
        printf 'CERTS_DIR=%q\n' "$CERTS_DIR"
        printf 'BACKUP_DIR=%q\n' "$BACKUP_DIR"
        printf 'DATA_DIR=%q\n' "$DATA_DIR"
        printf 'SVC_NAME=%q\n' "$SVC_NAME"
        printf 'SVC_USER=%q\n' "$SVC_USER"
        printf 'ZONE=%q\n' "$ZONE"
        printf 'MGT_CIDRS=%q\n' "$MGT_CIDRS"
        printf 'APP_CIDRS=%q\n' "$APP_CIDRS"
        printf 'PORT_SSH=%q\n' "$PORT_SSH"
        printf 'PORT_HTTP=%q\n' "$PORT_HTTP"
        printf 'PORT_HTTPS=%q\n' "$PORT_HTTPS"
        cat <<'REMOTE'
set -eu
fail=0
check() { # $1=名称 $2=期望 $3=实际
    if [ "$3" = "$2" ]; then
        echo "  [pass] $1"
    else
        echo "  [FAIL] $1（期望 $2，实际 $3）"
        fail=$((fail+1))
    fi
}

svc=$(systemctl is-active "$SVC_NAME" 2>/dev/null || echo inactive)
check "服务运行状态" active "$svc"
check "sudoers 白名单" present "$([ -f /etc/sudoers.d/aiformly-deploy ] && echo present || echo missing)"

health=$(curl -sk https://127.0.0.1/api/health 2>/dev/null || wget --no-check-certificate -qO- https://127.0.0.1/api/health 2>/dev/null || echo 失败)
if echo "$health" | grep -q '"status":"ok"'; then
    echo "  [pass] health 接口"
else
    echo "  [FAIL] health 接口（$health）"
    fail=$((fail+1))
fi

served_fp=$(echo | openssl s_client -connect 127.0.0.1:443 2>/dev/null | openssl x509 -noout -fingerprint -sha256 2>/dev/null | cut -d= -f2 || true)
if [ -n "$served_fp" ]; then
    echo "  [pass] HTTPS 在线证书可读（$served_fp）"
else
    echo "  [FAIL] HTTPS 在线证书不可读"
    fail=$((fail+1))
fi
expiry=$(echo | openssl s_client -connect 127.0.0.1:443 2>/dev/null | openssl x509 -noout -checkend 2592000 2>/dev/null || true)
case "$expiry" in
    *not\ expire*) echo "  [pass] 证书有效期 > 30 天" ;;
    *) echo "  [FAIL] 证书 30 天内到期或不可判定"; fail=$((fail+1)) ;;
esac

cert_stat=$(sudo runuser -u "$SVC_USER" -- stat -c '%a %U' "$CERTS_DIR/server.key" 2>/dev/null || echo missing)
check "私钥权限（0600 $SVC_USER）" "600 $SVC_USER" "$cert_stat"
db_stat=$(sudo runuser -u "$SVC_USER" -- sh -c "[ -f '$DATA_DIR/aiformly.db' ] && echo present || echo missing" 2>/dev/null || echo unknown)
check "数据库文件" present "$db_stat"

sshd_root=$(sudo sshd -T 2>/dev/null | awk '/^permitrootlogin/{print $2}')
check "sshd 禁止 root 登录" no "$sshd_root"
sshd_pwd=$(sudo sshd -T 2>/dev/null | awk '/^passwordauthentication/{print $2}')
check "sshd 禁止密码登录" no "$sshd_pwd"

rule_ok=1
for cidr in $MGT_CIDRS; do
    sudo firewall-cmd --zone="$ZONE" --query-rich-rule="family=ipv4 source address=$cidr port port=$PORT_SSH protocol=tcp accept" >/dev/null 2>&1 || rule_ok=0
done
for cidr in $APP_CIDRS; do
    for p in $PORT_HTTP $PORT_HTTPS; do
        sudo firewall-cmd --zone="$ZONE" --query-rich-rule="family=ipv4 source address=$cidr port port=$p protocol=tcp accept" >/dev/null 2>&1 || rule_ok=0
    done
done
check "防火墙规则齐全" 1 "$rule_ok"

echo
if [ "$fail" -gt 0 ]; then
    echo "verify 未通过（$fail 项失败）"
    exit 1
fi
echo "verify 全部通过"
REMOTE
    } > "$script"
    printf '%s' "$script"
}

# ==========================================
# rollback 子命令：显式回滚（--version 指定或自动选上一版本）
# ==========================================

build_rollback_script() {
    script=$(mktemp)
    {
        printf 'APP_DIR=%q\n' "$APP_DIR"
        printf 'CONF_DIR=%q\n' "$CONF_DIR"
        printf 'BACKUP_DIR=%q\n' "$BACKUP_DIR"
        printf 'SVC_NAME=%q\n' "$SVC_NAME"
        printf 'SVC_USER=%q\n' "$SVC_USER"
        printf 'TARGET_VERSION=%q\n' "$ROLLBACK_VERSION"
        cat <<'REMOTE'
set -eu
cur=$(readlink "$APP_DIR/current" 2>/dev/null || echo "")
if [ -z "$cur" ]; then
    echo "错误: 未部署任何版本" >&2
    exit 1
fi
if [ -n "$TARGET_VERSION" ]; then
    target="$APP_DIR/releases/$TARGET_VERSION"
else
    target=$(ls -1d "$APP_DIR/releases"/*/ 2>/dev/null | grep -v "^$cur/\$" | sort | tail -1 | sed 's:/$::')
fi
if [ -z "${target:-}" ] || [ ! -x "$target/aiformly" ]; then
    echo "错误: 回滚目标不存在或不可执行: ${target:-未找到}" >&2
    echo "可用版本:"; ls -1 "$APP_DIR/releases" 2>/dev/null | sed 's/^/  /'
    exit 1
fi
curver=$(tr -d ' \t\n' < "$APP_DIR/current/VERSION" 2>/dev/null || echo 未知)
tgtver=$(tr -d ' \t\n' < "$target/VERSION" 2>/dev/null || echo 未知)
echo "回滚: $curver -> $tgtver"

echo "-- DB 回滚前快照 --"
sudo runuser -u "$SVC_USER" -- "$APP_DIR/current/aiformly" -config "$CONF_DIR/app.yaml" -backup \
    && echo "  [ok] 快照完成" || { echo "错误: 快照失败，中止回滚" >&2; exit 1; }

ln -sfn "$target" "$APP_DIR/.rollback.new"
sudo mv -f "$APP_DIR/.rollback.new" "$APP_DIR/current"
echo "  [set] current -> $target"
sudo systemctl restart "$SVC_NAME"
sleep 2
sudo systemctl is-active --quiet "$SVC_NAME" || { echo "错误: 服务启动失败" >&2; exit 1; }
health=$(curl -sk https://127.0.0.1/api/health 2>/dev/null || wget --no-check-certificate -qO- https://127.0.0.1/api/health 2>/dev/null || echo 失败)
echo "  [ok] health: $health"
echo "回滚完成: $tgtver"
REMOTE
    } > "$script"
    printf '%s' "$script"
}

run_status() {
    script=$(build_status_script)
    if [ "$DRY_RUN" = 1 ]; then
        echo "-- DRY-RUN: 以下为将在 ${REMOTE} 上执行的脚本 --"
        cat "$script"
        rm -f "$script"
        exit 0
    fi
    echo "== status（${REMOTE}）=="
    ssh $SSH_OPTS "$REMOTE" sh -s < "$script"
    rm -f "$script"
}

run_verify() {
    script=$(build_verify_script)
    if [ "$DRY_RUN" = 1 ]; then
        echo "-- DRY-RUN: 以下为将在 ${REMOTE} 上执行的脚本 --"
        cat "$script"
        rm -f "$script"
        exit 0
    fi
    echo "== verify（${REMOTE}）=="
    ssh $SSH_OPTS "$REMOTE" sh -s < "$script"
    rm -f "$script"
}

run_rollback() {
    script=$(build_rollback_script)
    if [ "$DRY_RUN" = 1 ]; then
        echo "-- DRY-RUN: 以下为将在 ${REMOTE} 上执行的脚本 --"
        cat "$script"
        rm -f "$script"
        exit 0
    fi
    echo "== rollback（${REMOTE}）=="
    ssh $SSH_OPTS "$REMOTE" sh -s < "$script"
    rm -f "$script"
}

run_logs() {
    # 只读：远端服务日志（journalctl，参数透传）。
    # sudoers 白名单已含 journalctl；若服务器端白名单仍是旧版，
    # 重跑 system 阶段即可更新（ensure 语义，幂等）。
    echo "== logs（${REMOTE}，${SVC_NAME}）=="
    if ! ssh $SSH_OPTS "$REMOTE" "sudo /usr/bin/journalctl -u '$SVC_NAME' --no-pager ${LOG_ARGS:-}"; then
        echo "提示: journalctl 失败通常是服务器端 sudoers 白名单为旧版，重跑 task deploy:system 更新" >&2
        exit 1
    fi
}

case "$CMD" in
    system) run_system ;;
    certs) run_certs ;;
    app) run_app ;;
    config) run_config ;;
    backup) run_backup ;;
    status) run_status ;;
    verify) run_verify ;;
    rollback) run_rollback ;;
    logs) run_logs ;;
    all)
        run_system
        run_certs
        run_app
        ;;
esac
