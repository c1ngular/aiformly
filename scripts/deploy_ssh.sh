#!/bin/sh
# deploy_ssh.sh —— AIFormly 生产部署（SSH 推送，幂等，全程无 root 登录）。
#
# 连接: cert.yaml  deploy 段（host/port/user/ssh_key，用户为 aiformly-admin）
# 供给: server.yaml（用户/目录/权限/防火墙/SSH 加固/systemd 安全项）
# 上下文: AIFORMLY_CONFIG_DIR（缺省 config/；多站点设为 ops/sites/<站点>/，
#         该目录含 cert.yaml/server.yaml/app.yaml/site.yaml —— 见 docs/multisite_ops_design.md §4）
#
# 部署目标：systemd + Linux（amd64/arm64）。防火墙按能力探测适配：
#   firewalld（RHEL 系，Tier 1，已实弹演练）→ nftables / ufw（Tier 2），
#   server.yaml network.firewall.backend 可显式固定（缺省 auto 探测，
#   解析顺序 firewalld > nftables > ufw）；无任何后端或非 systemd 在
#   preflight/system 阶段 fail-fast。分层承诺见 docs/deploy_design.md §1。
# 供给脚本不安装任何软件包（红线）：缺依赖时提示装什么，绝不代装。
#
# 子命令:
#   system    系统供给（幂等 ensure，可重复执行；含每日备份 timer）
#   all       首次部署: system → certs → app
#   certs     推送/轮换证书 → 归档旧证书 → 重启 → 校验
#   app       部署新版本: 上传 → SHA256 → DB 快照 → 原子切换 → 验证 → 失败回滚
#   config    仅推送运行配置 app.yaml（备份旧配置 → 替换 → 重启 → 校验，不动版本）
#   backup    手动触发一次远端 DB 快照（同 app 部署前的快照）
#   rollback  回滚（--version 指定目标版本，缺省自动选上一版本）；
#             只切换 releases/current 软链，**不回滚数据库**（迁移 forward-only），
#             输出会显式说明库未回滚、快照位置与恢复方式
#   status    只读: 当前版本、证书有效期、服务健康、最近备份
#   verify    只读: 部署后校验（服务/health/证书/私钥/sshd/防火墙），失败 exit 1
#   logs      只读: 服务日志（journalctl，参数透传，如 -f / -n 100）
# 选项:
#   --dry-run          打印将执行的操作，不做任何变更
#   --release <目录>   app 指定 Release Bundle（缺省取最新的）
#   --version <v>      rollback 指定目标版本
#
# 环境变量:
#   AIFORMLY_CONFIG_DIR  站点配置目录（缺省 config/）
#   AIFORMLY_CLI_ARGS    CLI 参数透传（Taskfile 用它代替 {{.CLI_ARGS}} 插值，
#                        避免参数里的空格/元字符被 shell 二次解释；本脚本用
#                        set -f + 空白分词还原成位置参数）
#   AIFORMLY_SITECFG     预编译的 sitecfg 二进制路径（缺省 bin/sitecfg，再回落
#                        go run ./cmd/sitecfg；YAML 解析与校验统一由它负责）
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

# CLI 参数来源：Taskfile 用环境变量 AIFORMLY_CLI_ARGS 透传（避免 {{.CLI_ARGS}}
# 未加引号插值进命令串被 shell 二次解释）；直接调用脚本时用位置参数。
# set -f 关闭通配展开，只做空白分词：; | & $ ` 等元字符原样保留。
if [ -n "${AIFORMLY_CLI_ARGS:-}" ]; then
    set -f
    # shellcheck disable=SC2086
    set -- $AIFORMLY_CLI_ARGS
    set +f
elif [ $# -gt 0 ]; then
    shift
fi

DRY_RUN=0
RELEASE_DIR=""
ROLLBACK_VERSION=""
SHA256=""
# logs 子命令的参数整体透传给远端 journalctl，不走全局选项解析
if [ "$CMD" != "logs" ]; then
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
fi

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
# YAML 解析统一交给 cmd/sitecfg（结构化解析 + 校验 + 单引号安全输出），
# 彻底取代旧的 awk sv_get/sv_list —— 后者在缩进变化时静默返回空值。
# ==========================================

CONFIG_DIR="${AIFORMLY_CONFIG_DIR:-config}"
if [ ! -f "$CONFIG_DIR/cert.yaml" ]; then
    echo "错误: 配置目录缺少 cert.yaml: $CONFIG_DIR/cert.yaml（多站点用法: task deploy:<子命令> SITE=<站点>）" >&2
    exit 1
fi

# sitecfg_run <参数...>: 优先预编译二进制（运维机无需 Go 工具链与模块缓存，
# 也省掉每次 go run 的编译延迟），其次回落 go run（开发机/首次使用）。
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

# 先校验再取值：任一必填键缺失/非绝对路径/安全项缺失都在发出任何远端命令前失败。
sitecfg_run check --dir "$CONFIG_DIR" || exit 1
SITECFG_ENV=$(sitecfg_run env --dir "$CONFIG_DIR") || exit 1
eval "$SITECFG_ENV"

SSH_KEY=${DEPLOY_KEY/#\~/$HOME}

if [ -z "$DEPLOY_HOST" ] || [ -z "$DEPLOY_USER" ]; then
    echo "错误: cert.yaml deploy 段缺少 host/user" >&2
    exit 1
fi

SSH_OPTS="-o BatchMode=yes -o ConnectTimeout=10 -p $DEPLOY_PORT -i $SSH_KEY"
SCP_OPTS="-o BatchMode=yes -o ConnectTimeout=10 -P $DEPLOY_PORT -i $SSH_KEY"
REMOTE="$DEPLOY_USER@$DEPLOY_HOST"

# ==========================================
# 供给变量断言（第二层）：sitecfg check 之外，脚本自身再确认关键变量可用。
# 目录变量为空时远端 `ln -sfn ... "$APP_DIR/.current.new"` 会写到文件系统根，
# `sudo mkdir -p ""` 之类也会失败；这里在任何远端命令之前拦下。
# ==========================================

assert_abs_dir() { # $1=变量名 $2=值
    if [ -z "$2" ]; then
        echo "错误: $1 为空（server.yaml 缺少对应键或解析失败），拒绝执行远端命令" >&2
        exit 1
    fi
    case "$2" in
        /*) ;;
        *) echo "错误: $1 必须是绝对路径，当前为: $2" >&2; exit 1 ;;
    esac
    if [ "$2" = "/" ]; then
        echo "错误: $1 不能是根目录 /" >&2
        exit 1
    fi
}

assert_nonempty() { # $1=变量名 $2=值
    if [ -z "$2" ]; then
        echo "错误: $1 为空（server.yaml/cert.yaml 缺少对应键或解析失败），拒绝执行远端命令" >&2
        exit 1
    fi
}

assert_abs_dir APP_DIR "$APP_DIR"
assert_abs_dir CONF_DIR "$CONF_DIR"
assert_abs_dir DATA_DIR "$DATA_DIR"
assert_abs_dir LOGS_DIR "$LOGS_DIR"
assert_abs_dir BACKUP_DIR "$BACKUP_DIR"
assert_abs_dir CERTS_DIR "$CERTS_DIR"
assert_abs_dir KEYS_DIR "$KEYS_DIR"
assert_nonempty SVC_NAME "$SVC_NAME"
assert_nonempty SVC_USER "$SVC_USER"
assert_nonempty SVC_GROUP "$SVC_GROUP"
assert_nonempty ADMIN_USER "$ADMIN_USER"
assert_nonempty PORT_SSH "$PORT_SSH"
assert_nonempty PORT_HTTP "$PORT_HTTP"
assert_nonempty PORT_HTTPS "$PORT_HTTPS"
assert_nonempty ZONE "$ZONE"
assert_nonempty MGT_CIDRS "$MGT_CIDRS"
assert_nonempty APP_CIDRS "$APP_CIDRS"

# ==========================================
# 远端临时目录与本地兜底清理
# 远端脚本自带 `trap 'rm -rf "$td"' EXIT`，但本地 scp 失败时 set -e 会让本地脚本
# 立刻退出，远端 trap 永不触发 —— /tmp 下会残留含私钥的目录。这里本地兜底：
# 记录待清理目录，EXIT 时 SSH 进去删除；远端脚本跑完后清空记录。
# ==========================================

PENDING_REMOTE_TMP=""
LOCAL_SCRIPT=""
REMOTE_TMP=""

# remote_mktemp: 在远端建临时目录，结果写入 REMOTE_TMP 并记录到 PENDING_REMOTE_TMP。
# 必须直接调用（不能放进命令替换）：子 shell 里的记录传不回父 shell，兜底清理会失效。
remote_mktemp() {
    REMOTE_TMP=$(ssh $SSH_OPTS "$REMOTE" mktemp -d)
    case "$REMOTE_TMP" in
        /tmp/*|/var/tmp/*) ;;
        *) echo "错误: 远端 mktemp -d 返回异常路径: $REMOTE_TMP" >&2; exit 1 ;;
    esac
    PENDING_REMOTE_TMP=$REMOTE_TMP
}

local_cleanup() {
    rc=$?
    if [ -n "$LOCAL_SCRIPT" ]; then
        rm -f "$LOCAL_SCRIPT" || true
    fi
    if [ -n "$PENDING_REMOTE_TMP" ]; then
        echo "清理远端临时目录: $PENDING_REMOTE_TMP" >&2
        ssh $SSH_OPTS "$REMOTE" "rm -rf '$PENDING_REMOTE_TMP'" >/dev/null 2>&1 || true
    fi
    exit "$rc"
}
trap local_cleanup EXIT

# ==========================================
# 防火墙后端解析（能力探测，不发发行版）
# auto：远端探测 firewalld > nftables > ufw；显式固定：校验该命令存在。
# enabled=false 时解析为 none，system/verify 跳过防火墙管理。
# 结果写全局 RESOLVED_FW，供 sudoers 白名单（最小化，只放行所选后端命令）
# 与远端适配器使用。必须在 build_system_script / build_verify_script 之前调用。
# ==========================================

resolve_fw_backend() {
    RESOLVED_FW=""
    if [ "$FW_ENABLED" != "true" ]; then
        RESOLVED_FW=none
        return 0
    fi
    detected=$(ssh $SSH_OPTS "$REMOTE" '
        # 绝对路径探测：Debian 普通用户 PATH 不含 /usr/sbin，command -v 会漏报
        if [ -x /usr/bin/firewall-cmd ]; then echo firewalld
        elif [ -x /usr/sbin/nft ]; then echo nftables
        elif [ -x /usr/sbin/ufw ]; then echo ufw
        else echo none; fi' 2>/dev/null || echo none)
    case "$FW_BACKEND" in
        auto|"") RESOLVED_FW=$detected ;;
        *) RESOLVED_FW=$FW_BACKEND ;;
    esac
    case "$RESOLVED_FW" in
        firewalld|nftables|ufw)
            if [ "$RESOLVED_FW" != "$detected" ]; then
                echo "错误: server.yaml 指定 network.firewall.backend=$FW_BACKEND, 但目标机探测到 $detected （对应命令缺失）" >&2
                return 1
            fi ;;
        none)
            echo "错误: 目标机没有可用防火墙后端（firewalld/nftables/ufw 均未安装）。" >&2
            echo "      供给脚本不代装软件包（红线）：请安装其一，或在 server.yaml 设 network.firewall.enabled=false。" >&2
            return 1 ;;
        *) echo "错误: network.firewall.backend 取值非法: $FW_BACKEND （auto|firewalld|nftables|ufw）" >&2; return 1 ;;
    esac
    return 0
}

# ==========================================
# 生成远端安装文件内容（本地生成，base64 传给远端，规避引号问题）
# ==========================================

# sudoers 命令白名单（build_system_script 里 printf 装配）：仅限部署所需命令
# （deployment_commands 范围）。注意不要用 heredoc 写多行 alias——macOS /bin/sh
# （bash 3.2）在 $() 内会把 `\<换行>` 当续行吞掉（折叠成单行），printf 装配规避。

# systemd 单元（安全项全部来自 server.yaml service.security）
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
NoNewPrivileges=$SEC_NO_NEW_PRIVILEGES
PrivateTmp=$SEC_PRIVATE_TMP
PrivateDevices=$SEC_PRIVATE_DEVICES
ProtectSystem=$SEC_PROTECT_SYSTEM
ProtectHome=$SEC_PROTECT_HOME
ProtectKernelTunables=$SEC_PROTECT_KERNEL_TUNABLES
ProtectKernelModules=$SEC_PROTECT_KERNEL_MODULES
ProtectControlGroups=$SEC_PROTECT_CONTROL_GROUPS
RestrictSUIDSGID=$SEC_RESTRICT_SUID_SGID
LockPersonality=$SEC_LOCK_PERSONALITY
RestrictRealtime=$SEC_RESTRICT_REALTIME
ReadWritePaths=$RW_PATHS
# 绑定 80/443 特权端口所需（应用以非 root 运行）
AmbientCapabilities=CAP_NET_BIND_SERVICE
CapabilityBoundingSet=CAP_NET_BIND_SERVICE

[Install]
WantedBy=multi-user.target
EOF
)

# SSH 加固 drop-in（openEuler sshd 默认 Include sshd_config.d/*.conf）
# SSH_ROOT/SSH_PWD 已由 sitecfg 规范化为 sshd 接受的 yes/no。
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

# 每日备份 timer（server.yaml backup 段；缺省值由 sitecfg 补齐：启用、03:30、保留 30 天）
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

PREFLIGHT_DONE=0
run_preflight() {
    # all 子命令会依次走 system/certs/app 三个阶段，只读探活一次即可。
    [ "$PREFLIGHT_DONE" = 1 ] && return 0
    echo "== preflight（${REMOTE}）=="
    if [ "$REQUIRE_SSH_KEY" = "true" ] && [ ! -f "$SSH_KEY" ]; then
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
            fw=""
            if [ -x /usr/bin/firewall-cmd ]; then fw=firewalld
            elif [ -x /usr/sbin/nft ]; then fw=nftables
            elif [ -x /usr/sbin/ufw ]; then fw=ufw
            fi
            echo "  firewall    = ${fw:-none}（auto 解析顺序 firewalld > nftables > ufw；绝对路径探测）"
            command -v getenforce >/dev/null && echo "  selinux     = $(getenforce)" || echo "  selinux     = 不可用"
            if sudo -n true 2>/dev/null; then
                echo "  sudo        = 免密可用"
            else
                echo "  sudo        = 需要密码（首次 system 将提示一次）"
            fi
CHECKS
    echo "preflight 通过。"
    PREFLIGHT_DONE=1
}

# ==========================================
# system 子命令：幂等系统供给
# ==========================================

build_system_script() {
    script=$(mktemp)
    # sudoers 白名单 printf 装配（勿用 heredoc：bash 3.2 在 $() 内吞 `\<换行>`，
    # 见模板注释）。防火墙命令按解析后端收口：只放行所选后端的那一个命令；
    # enabled=false（none）时不含防火墙命令。
    case "$RESOLVED_FW" in
        firewalld) fw_cmd="/usr/bin/firewall-cmd" ;;
        nftables)  fw_cmd="/usr/sbin/nft" ;;
        ufw)       fw_cmd="/usr/sbin/ufw" ;;
        *)         fw_cmd="" ;;
    esac
    sudoers_content=$(printf '%s\n' \
        "# 由 AIFormly deploy_ssh.sh 安装（scripts/deploy_ssh.sh）。" \
        "# 限定 $ADMIN_USER 可免密执行部署所需命令。" \
        "# 防火墙命令仅放行所选后端 （network.firewall.backend=$RESOLVED_FW ）。" \
        "# visudo/sshd 只放行只读校验模式（-cf / -t -f），runuser 固定以服务用户身份运行：" \
        "# 去掉「sudo visudo（交互编辑）/ sudo sshd（起守护进程）/ runuser -u root（root shell）」" \
        "# 这三条等价于直接提权的入口。" \
        "# 残留风险：install/chown/chmod/mv/systemctl 的参数不受限，部署账号仍等价于 root，" \
        "# 只能当作受信任的运维账号而非最小权限账号；彻底收口需改为固定路径的 root 助手脚本。" \
        "Cmnd_Alias AIFORMLY_DEPLOY_CMNDS = /usr/sbin/useradd, /usr/sbin/groupadd, /usr/sbin/usermod, /usr/bin/install, /usr/bin/chown, /usr/bin/chmod, /usr/bin/mkdir, /usr/bin/mv, /usr/bin/ln, /usr/bin/systemctl, /usr/sbin/visudo -cf *, /usr/sbin/sshd -t -f *, /usr/sbin/runuser -u $SVC_USER -- *, /usr/bin/journalctl${fw_cmd:+, $fw_cmd}" \
        "$ADMIN_USER ALL=(root) NOPASSWD: AIFORMLY_DEPLOY_CMNDS")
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
        printf 'FW_BACKEND=%q\n' "$RESOLVED_FW"
        printf 'FW_DEFAULT_DENY=%q\n' "$FW_DEFAULT_DENY"
        printf 'PORT_SSH=%q\n' "$PORT_SSH"
        printf 'PORT_HTTP=%q\n' "$PORT_HTTP"
        printf 'PORT_HTTPS=%q\n' "$PORT_HTTPS"
        printf 'AIFORMLY_SHELL=%q\n' "$AIFORMLY_SHELL"
        printf 'AIFORMLY_CREATE=%q\n' "$AIFORMLY_CREATE"
        printf 'SELINUX_AUTO=%q\n' "$SELINUX_AUTO"
        printf 'CORE_DUMPS_DISABLE=%q\n' "$CORE_DUMPS_DISABLE"
        printf 'SSHD_MODIFY=%q\n' "$SSHD_MODIFY"
        printf 'SUDOERS_B64=%s\n' "$(printf '%s' "$sudoers_content" | base64)"
        printf 'UNIT_B64=%s\n' "$(printf '%s' "$UNIT_CONTENT" | base64)"
        printf 'SSHD_B64=%s\n' "$(printf '%s' "$SSHD_CONTENT" | base64)"
        printf 'LIMITS_B64=%s\n' "$(printf '%s' "$LIMITS_CONTENT" | base64)"
        printf 'BK_ENABLED=%q\n' "$BK_ENABLED"
        printf 'BK_SCHEDULE=%q\n' "$BK_SCHEDULE"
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
    # 目录权限强制带属主 x 位：server.yaml 的 permissions.private_key (0600)
    # 是文件权限，若原样套在 KEYS_DIR 目录上会导致无人可进入（服务读不到
    # bootstrap.password / backup.key）。0600→0700，其余权限不变。
    dperm=$(printf '%04o' $(( 0$4 | 0100 ))) || { echo "错误: 非法目录权限 $4" >&2; exit 1; }
    need=1
    if [ -d "$1" ] \
        && [ "$(stat -c %U "$1")" = "$2" ] && [ "$(stat -c %G "$1")" = "$3" ] \
        && [ "$(stat -c %a "$1")" = "$dperm" ]; then
        need=0
    fi
    if [ "$need" = 1 ]; then
        sudo mkdir -p "$1"
        sudo chown "$2:$3" "$1"
        sudo chmod "$dperm" "$1"
        echo "  [set] $1 ($2:$3 $dperm)"
    else
        echo "  [ok] $1 ($2:$3 $dperm)"
    fi
}

ensure_file() { # $1=b64内容 $2=目标 $3=属主 $4=组 $5=权限 $6=前置校验命令(可空，临时文件路径作为最后一个参数)
    tmp=$(mktemp)
    printf '%s' "$1" | base64 -d > "$tmp"
    # 前置校验直接以白名单命令执行（$6 形如 "sudo visudo -cf"）：
    # 不能包一层 sudo sh -c——sh 不在白名单里（白名单装好后的重跑会直接失败），
    # 且 sudo sh 本身就等于把任意 root shell 交给部署账号。
    if [ -n "$6" ] && ! $6 "$tmp"; then
        echo "错误: $2 前置校验失败" >&2; rm -f "$tmp"; exit 1
    fi
    # 变更检测用 sha256sum（coreutils 随处可见）；cmp 在最小化安装的 RHEL 上
    # 属 diffutils 包，可能缺失（演练在 rockylinux:9 minimal 上踩中）。
    if [ -f "$2" ] \
        && [ "$(sha256sum "$tmp" | cut -d' ' -f1)" = "$(sha256sum "$2" | cut -d' ' -f1)" ]; then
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
    echo "-- 每日备份 timer（${BK_SCHEDULE}，保留 $BK_RETENTION 天）--"
    ensure_file "$BAK_SERVICE_B64" "/etc/systemd/system/$SVC_NAME-backup.service" root root 0644 ""
    ensure_file "$BAK_TIMER_B64" "/etc/systemd/system/$SVC_NAME-backup.timer" root root 0644 ""
fi
if [ "$changed" = 1 ]; then
    sudo systemctl daemon-reload; echo "  [set] daemon-reload"
fi
# 开机自启：只 enable 不 --now（应用可能尚未部署）。漏了这一步，服务器重启后
# 服务不会自动拉起，表现为「部署成功但重启后站点不可用」。
if sudo systemctl enable "$SVC_NAME" >/dev/null 2>&1; then
    echo "  [ok] $SVC_NAME 已设为开机自启"
else
    echo "  [warn] $SVC_NAME 开机自启设置失败（首次部署前属预期，app 阶段后可重跑 system）"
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

echo "-- 防火墙（backend=$FW_BACKEND）--"
# 三类适配器实现同一组 ensure 语义（幂等 ensure：存在即 [ok]，缺失才 [set]）：
#   firewalld —— rich rule（zone 来自 server.yaml）
#   nftables —— 独立 aiformly_guard 表（policy accept，只追加 ACCEPT，
#              不接管宿主默认策略；持久化 /etc/nftables.d + include）
#   ufw —— default deny incoming + 显式 allow（先加规则后 enable，避免自锁 SSH）
changed_fw=0
case "$FW_BACKEND" in
    firewalld)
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
        ;;
    nftables)
        # add/delete/add 三段式幂等重建整表：表已存在时 add 为 no-op，delete 必然成功
        fw_conf=$(mktemp)
        {
            echo "# 由 AIFormly deploy_ssh.sh 管理：仅追加 ACCEPT 规则，不接管宿主默认策略"
            echo "table inet aiformly_guard"
            echo "delete table inet aiformly_guard"
            echo "table inet aiformly_guard {"
            echo "    chain input {"
            echo "        type filter hook input priority -10; policy accept;"
            for cidr in $MGT_CIDRS; do
                echo "        ip saddr $cidr tcp dport $PORT_SSH accept"
            done
            for cidr in $APP_CIDRS; do
                echo "        ip saddr $cidr tcp dport $PORT_HTTP accept"
                echo "        ip saddr $cidr tcp dport $PORT_HTTPS accept"
            done
            echo "    }"
            echo "}"
        } > "$fw_conf"
        sudo nft -f "$fw_conf"
        echo "  [set] nft 表 aiformly_guard 已应用（input hook priority -10）"
        # 持久化：RHEL 9 的 /etc/sysconfig/nftables.conf 默认已 include
        # /etc/nftables.d/*.conf；Debian 的 /etc/nftables.conf 需追加 include 行。
        # 追加走白名单内 runuser（与脚本既有 runuser 用法同一原语）。
        sudo install -m 0640 -o root -g root "$fw_conf" /etc/nftables.d/aiformly.conf
        rm -f "$fw_conf"
        persist_conf=""
        [ -f /etc/sysconfig/nftables.conf ] && persist_conf=/etc/sysconfig/nftables.conf
        [ -z "$persist_conf" ] && [ -f /etc/nftables.conf ] && persist_conf=/etc/nftables.conf
        # 幂等判断与写回都不用 sudo：配置文件 0644 部署账号可读，写回走白名单内的 install。
        # （sudo grep 不在白名单里，重跑会恒判「未写入」；sudo runuser -u root -- sh 则等价于
        #   交出 root shell，两者都必须去掉。）
        if [ -n "$persist_conf" ] && [ -r "$persist_conf" ]; then
            if ! grep -qF "nftables.d/aiformly.conf" "$persist_conf"; then
                new_conf=$(mktemp)
                cat "$persist_conf" > "$new_conf"
                printf 'include "/etc/nftables.d/aiformly.conf"\n' >> "$new_conf"
                sudo install -m 0600 -o root -g root "$new_conf" "$persist_conf"
                rm -f "$new_conf"
                echo "  [set] 持久化 include 写入 $persist_conf"
            else
                echo "  [ok] 持久化 include 已存在（$persist_conf）"
            fi
        elif [ -n "$persist_conf" ]; then
            echo "  [warn] $persist_conf 部署账号不可读，持久化 include 请人工确认"
        fi
        if ! sudo systemctl enable nftables >/dev/null 2>&1; then
            echo "  [warn] nftables.service 启用失败（重启后规则不自动恢复，请人工确认）"
        fi
        ;;
    ufw)
        ensure_ufw() { # $1=cidr $2=port
            if sudo ufw status | grep -F "$2/tcp" | grep -qF "$1"; then
                echo "  [ok] allow $1 -> $2/tcp"
            else
                sudo ufw allow from "$1" to any port "$2" proto tcp >/dev/null
                echo "  [set] allow $1 -> $2/tcp"; changed_fw=1
            fi
        }
        if [ "$FW_DEFAULT_DENY" = "true" ]; then
            sudo ufw default deny incoming >/dev/null
        fi
        # 先加规则后 enable：default deny 生效前 SSH allow 必须已就位
        for cidr in $MGT_CIDRS; do
            ensure_ufw "$cidr" "$PORT_SSH"
        done
        for cidr in $APP_CIDRS; do
            ensure_ufw "$cidr" "$PORT_HTTP"
            ensure_ufw "$cidr" "$PORT_HTTPS"
        done
        if ! sudo ufw status | grep -q "Status: active"; then
            sudo ufw --force enable >/dev/null
            echo "  [set] ufw enable（default deny incoming，SSH allow 已就位）"
            changed_fw=1
        fi
        if [ "$changed_fw" = 0 ]; then
            echo "  [ok] ufw 规则齐全"
        fi
        ;;
    *)
        echo "  [skip] network.firewall.enabled=false，跳过防火墙管理"
        ;;
esac

# 管理网段是否真正收口：ufw 走 default deny incoming，规则即白名单；
# firewalld/nftables 只追加 ACCEPT、不接管宿主默认策略——若 zone/宿主默认仍放行
# ssh/http/https，management_cidrs 只是「多一条允许」而非隔离。必须显式告知，
# 不能让运维误以为已经按网段收口（真正收紧需人工确认 SSH 来源后再改默认策略）。
case "$FW_BACKEND" in
    firewalld|nftables)
        echo "  [warn] $FW_BACKEND 仅追加 ACCEPT 规则，未接管宿主默认策略："
        echo "         若 zone/宿主默认仍放行 $PORT_SSH/$PORT_HTTP/$PORT_HTTPS，"
        echo "         management_cidrs / app_cidrs 只是多一条允许，并未收口。"
        echo "         需要按网段隔离时请人工收紧默认策略（先确认当前 SSH 来源在 management_cidrs 内，避免自锁）。"
        ;;
esac

echo "-- SELinux --"
if command -v getenforce >/dev/null; then
    mode=$(getenforce)
    echo "  当前模式: $mode"
    if [ "$mode" != "Enforcing" ] && [ "$SELINUX_AUTO" != "true" ]; then
        echo "  警告: SELinux 非 Enforcing（server.yaml 禁止自动变更），请人工确认"
    fi
fi

echo "system 供给完成。"
# 显式 exit 收口：远端 sh 在任何交互式输入路径（如 pty stdin 仍开）下都不会逗留会话。
exit 0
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
        printf 'CONF_DIR=%q\n' "$CONF_DIR"
        printf 'SVC_NAME=%q\n' "$SVC_NAME"
        printf 'SVC_USER=%q\n' "$SVC_USER"
        printf 'SVC_GROUP=%q\n' "$SVC_GROUP"
        printf 'APP_DIR=%q\n' "$APP_DIR"
        printf 'UPLOAD_DIR=%q\n' "$CERT_UPLOAD_DIR"
        printf 'LOCAL_FP=%q\n' "$CERT_FP"
        printf 'VERIFY_FLAG=%q\n' "$VERIFY_FLAG"
        cat <<'REMOTE'
set -eu
td=$UPLOAD_DIR
archive_dir=""

# 失败回滚：归档之后任何一步失败（安装/重启/health/指纹）都必须把旧证书放回去，
# 否则 $CERTS_DIR 下没有证书，服务下次重启直接起不来，且现场只剩归档副本。
restore_certs() {
    [ -n "$archive_dir" ] || return 0
    echo "-- 回滚证书（从 $archive_dir 恢复）--" >&2
    for f in server.crt server.key; do
        if [ -f "$archive_dir/$f" ]; then
            sudo mv "$archive_dir/$f" "$CERTS_DIR/$f" || true
        fi
    done
    sudo chown "$SVC_USER:$SVC_GROUP" "$CERTS_DIR/server.crt" "$CERTS_DIR/server.key" 2>/dev/null || true
    sudo chmod 600 "$CERTS_DIR/server.crt" "$CERTS_DIR/server.key" 2>/dev/null || true
    if [ -x "$APP_DIR/current/aiformly" ]; then
        sudo systemctl restart "$SVC_NAME" || true
    fi
}

cleanup() {
    rc=$?
    rm -rf "$td" || true
    if [ "$rc" -ne 0 ]; then
        restore_certs
    fi
    exit "$rc"
}
trap cleanup EXIT

echo "-- 归档旧证书 --"
# CERTS_DIR 为 aiformly:aiformly 0750：部署账号无法直接 stat，检查须经 runuser
if sudo runuser -u "$SVC_USER" -- test -f "$CERTS_DIR/server.crt" \
    || sudo runuser -u "$SVC_USER" -- test -f "$CERTS_DIR/server.key"; then
    ts=$(date -u +%Y%m%dT%H%M%S)
    archive_dir="$CERTS_DIR/archive/$ts"
    sudo mkdir -p "$archive_dir"
    for f in server.crt server.key; do
        if sudo runuser -u "$SVC_USER" -- test -f "$CERTS_DIR/$f"; then
            sudo mv "$CERTS_DIR/$f" "$archive_dir/$f"
        fi
    done
    echo "  [set] 旧证书已归档到 $archive_dir"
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
    # 读取服务器侧 app.yaml 的顶层块键值（服务用户视角）
    yaml_get() { # $1=顶层块 $2=键
        sudo runuser -u "$SVC_USER" -- awk -v block="$1" -v key="$2" '
            /^[^[:space:]#]/ { cur = $0; sub(/:.*/, "", cur); next }
            {
                line = $0
                sub(/#.*/, "", line)
                if (cur != block) next
                n = index(line, ":")
                if (n == 0) next
                k = substr(line, 1, n - 1); v = substr(line, n + 1)
                gsub(/^[[:space:]]+|[[:space:]]+$/, "", k)
                gsub(/^[[:space:]]+|[[:space:]]+$/, "", v)
                gsub(/"/, "", v)
                if (k == key) { print v; exit }
            }' "$CONF_DIR/app.yaml" 2>/dev/null || true
    }
    # 端口/协议取服务器侧配置：硬编码 443 会让非默认端口的站点证书推送恒失败
    APP_PORT=$(yaml_get server port)
    TLS_ENABLED=$(yaml_get tls enabled)
    [ -n "$APP_PORT" ] || APP_PORT=443
    case "$TLS_ENABLED" in
        true|True|TRUE|yes|1) SCHEME=https ;;
        *) SCHEME=http ;;
    esac
    HEALTH_URL="$SCHEME://127.0.0.1:$APP_PORT/api/health"
    health() {
        curl -sk "$HEALTH_URL" 2>/dev/null \
            || wget --no-check-certificate -qO- "$HEALTH_URL" 2>/dev/null
    }
    i=0
    while [ "$i" -lt 15 ]; do
        if sudo systemctl is-active --quiet "$SVC_NAME"; then break; fi
        i=$((i + 1)); sleep 1
    done
    sudo systemctl is-active --quiet "$SVC_NAME" \
        && echo "  [ok] $SVC_NAME 已重启并运行" \
        || { echo "错误: $SVC_NAME 重启后未运行" >&2; exit 1; }
    # 服务健康才算成功：仅 is-active 不足以证明新证书可用（带重试）
    i=0
    while [ "$i" -lt 15 ]; do
        if health | grep -q '"status":"ok"'; then break; fi
        i=$((i + 1)); sleep 2
    done
    h=$(health)
    case "$h" in
        *'"status":"ok"'*) echo "  [ok] health: $h" ;;
        *) echo "错误: health 校验失败（$HEALTH_URL）: ${h:-无响应}" >&2; exit 1 ;;
    esac
else
    echo "  [skip] 应用尚未部署（$APP_DIR/current 不存在），证书将在 app 部署后生效"
    exit 0
fi

if [ "$VERIFY_FLAG" != "true" ]; then
    echo "verify_https_after_install=false，跳过在线校验"
    exit 0
fi

echo "-- 在线校验 --"
served_fp=$(echo | openssl s_client -connect "127.0.0.1:$APP_PORT" 2>/dev/null \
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
        printf 'VERIFY_FLAG=%q\n' "$VERIFY_FLAG"
        printf 'ROLLBACK_FLAG=%q\n' "$ROLLBACK_FLAG"
        printf 'UPLOAD_CERTS=%q\n' "${UPLOAD_CERTS:-1}"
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
if [ "$UPLOAD_CERTS" = "1" ]; then
    check_sha "$td/server.crt" "$CRT_SHA" "server.crt"
    check_sha "$td/server.key" "$KEY_SHA" "server.key"
fi

# 读取服务器侧 app.yaml 的顶层块键值（服务用户视角，CONF_DIR 部署账号进不去）
yaml_get() { # $1=顶层块 $2=键
    sudo runuser -u "$SVC_USER" -- awk -v block="$1" -v key="$2" '
        /^[^[:space:]#]/ { cur = $0; sub(/:.*/, "", cur); next }
        {
            line = $0
            sub(/#.*/, "", line)
            if (cur != block) next
            n = index(line, ":")
            if (n == 0) next
            k = substr(line, 1, n - 1); v = substr(line, n + 1)
            gsub(/^[[:space:]]+|[[:space:]]+$/, "", k)
            gsub(/^[[:space:]]+|[[:space:]]+$/, "", v)
            gsub(/"/, "", v)
            if (k == key) { print v; exit }
        }' "$CONF_DIR/app.yaml" 2>/dev/null || true
}

health() {
    curl -sk "$HEALTH_URL" 2>/dev/null \
        || wget --no-check-certificate -qO- "$HEALTH_URL" 2>/dev/null
}
# 启动 + 迁移可能超过 2 秒：单次探测会把正常部署误判为失败并触发自动回滚
wait_active() { # $1=最大次数（每次 1s）；进入 failed 状态立即返回失败
    i=0
    while [ "$i" -lt "$1" ]; do
        if sudo systemctl is-active --quiet "$SVC_NAME"; then return 0; fi
        if sudo systemctl is-failed --quiet "$SVC_NAME"; then return 1; fi
        i=$((i + 1)); sleep 1
    done
    return 1
}
wait_healthy() { # $1=最大次数（每次 2s）
    i=0
    while [ "$i" -lt "$1" ]; do
        if health | grep -q '"status":"ok"'; then return 0; fi
        i=$((i + 1)); sleep 2
    done
    return 1
}

version=$(tr -d ' \t\n' < "$td/VERSION")
rel_dir="$APP_DIR/releases/$version"
prev=""
if [ -e "$APP_DIR/current" ]; then
    prev=$(readlink "$APP_DIR/current" || true)
fi
echo "  部署版本: ${version}（上一版本: ${prev:-无}）"

rollback() {
    if [ "$ROLLBACK_FLAG" != "true" ]; then
        echo "rollback_on_failure=false，保留失败现场" >&2
        return
    fi
    echo "-- 自动回滚 --"
    if [ -z "$prev" ]; then
        echo "  首次部署失败，无回滚目标（现场保留排查）" >&2
        return
    fi
    sudo ln -sfn "$prev" "$APP_DIR/.current.rollback"
    # -T 必须：current 是指向目录的软链，无 -T 时 GNU mv 会把新链移入目标目录
    sudo mv -fT "$APP_DIR/.current.rollback" "$APP_DIR/current"
    echo "  [set] current -> $prev"
    # 数据库不回滚（迁移 forward-only）：新版本已写入的 schema 仍在库中，
    # 旧二进制能启动不代表数据层兼容——必须让运维看见，而不是静默"回滚成功"
    echo "  !! 数据库仍是新版本 schema（迁移 forward-only），旧二进制可能在运行时才报错" >&2
    echo "  !! 需要回退数据库时：用升级前快照走 系统管理 → 数据库备份 → 恢复（恢复会关闭数据库连接，须立即重启）" >&2
    if ! sudo systemctl restart "$SVC_NAME"; then
        echo "  [fail] 回滚后重启失败，请人工介入（现场已保留）" >&2
        return
    fi
    if wait_active 15 && wait_healthy 15; then
        echo "  [ok] 已回滚到 $prev 且 health 通过"
    else
        echo "  [fail] 回滚到 $prev 后服务未恢复健康，请人工介入（数据库可能与旧二进制不兼容）" >&2
    fi
}

echo "-- DB 升级前快照 --"
if [ -x "$APP_DIR/current/aiformly" ]; then
    # -snapshot 忽略 backup.enabled：日常备份关闭的站点同样必须留下回退点
    if sudo runuser -u "$SVC_USER" -- "$APP_DIR/current/aiformly" -config "$CONF_DIR/app.yaml" -snapshot; then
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
# CERTS_DIR 是 aiformly:aiformly 0750 —— 部署账号无法直接 stat 里面的文件，
# 普通 [ -f ] 恒为假，会误把 Bundle 证书覆盖到站点证书上（演练在假 RHEL 目标机
# 实测踩中）。用白名单内的 runuser 以服务用户视角检查。
# UPLOAD_CERTS=0 时本地根本没有上传证书（已有证书的站点不再每次部署都传私钥），
# 此时只能是「已存在」，缺失即报错而不是去 install 不存在的文件。
if sudo runuser -u "$SVC_USER" -- test -f "$CERTS_DIR/server.crt"; then
    echo "  [ok] 证书已存在（由 certs 阶段管理）"
elif [ "$UPLOAD_CERTS" = "1" ]; then
    sudo install -m 0600 -o "$SVC_USER" -g "$SVC_GROUP" "$td/server.crt" "$CERTS_DIR/server.crt"
    sudo install -m 0600 -o "$SVC_USER" -g "$SVC_GROUP" "$td/server.key" "$CERTS_DIR/server.key"
    echo "  [set] 首次部署，证书已从 Bundle 安装"
else
    echo "错误: 服务器缺少 $CERTS_DIR/server.crt，且本次未上传证书（请先执行 deploy:certs）" >&2
    exit 1
fi

echo "-- 运行配置 app.yaml --"
# CONF_DIR 为 root:aiformly 0750：存在性/一致性检查须经 runuser（服务用户视角），
# 否则会误判「首次部署」并在每次 app 部署时覆盖服务器侧配置。
if ! sudo runuser -u "$SVC_USER" -- test -f "$CONF_DIR/app.yaml"; then
    sudo install -m 0640 -o root -g "$SVC_GROUP" "$td/app.yaml" "$CONF_DIR/app.yaml"
    echo "  [set] 首次部署，已安装基线配置"
elif [ "$(sha256sum "$td/app.yaml" | cut -d' ' -f1)" = "$(sudo runuser -u "$SVC_USER" -- sha256sum "$CONF_DIR/app.yaml" | cut -d' ' -f1)" ]; then
    echo "  [ok] 配置与 Bundle 一致"
else
    echo "  [warn] 服务器现有 app.yaml 与 Bundle 不同，保留服务器版本（请人工核对差异）"
fi

echo "-- 原子切换 current --"
# APP_DIR 归 root:aiformly，部署账号无写权限 → 软链须 sudo 创建（ln 已入白名单）
sudo ln -sfn "$rel_dir" "$APP_DIR/.current.new"
# -T 必须：current 是指向目录的软链，无 -T 时 GNU mv 会把新链移入目标目录
# （裸 mv -f 在第二次及以后的部署会静默失效 —— current 永远停在首次版本）
sudo mv -fT "$APP_DIR/.current.new" "$APP_DIR/current"
echo "  [set] current -> $rel_dir"

echo "-- 重启服务 --"
# 健康检查地址必须按服务器侧配置推导：硬编码 443 会让非默认端口的站点每次
# 部署都误判 health 失败并触发自动回滚。此处推导（而非脚本开头）是首次部署时
# $CONF_DIR/app.yaml 尚未安装，开头读不到端口会退化成 http/443。
APP_PORT=$(yaml_get server port)
TLS_ENABLED=$(yaml_get tls enabled)
[ -n "$APP_PORT" ] || APP_PORT=443
case "$TLS_ENABLED" in
    true|True|TRUE|yes|1) SCHEME=https ;;
    *) SCHEME=http ;;
esac
HEALTH_URL="$SCHEME://127.0.0.1:$APP_PORT/api/health"
sudo systemctl restart "$SVC_NAME"
if ! wait_active 15; then
    echo "错误: $SVC_NAME 启动失败" >&2
    rollback
    exit 1
fi
echo "  [ok] $SVC_NAME 运行中"

echo "-- 在线校验（$HEALTH_URL）--"
if ! wait_healthy 15; then
    echo "错误: health 校验失败: $(health)" >&2
    rollback
    exit 1
fi
echo "  [ok] health: $(health)"
if [ "$VERIFY_FLAG" = "true" ]; then
    served_fp=$(echo | openssl s_client -connect "127.0.0.1:$APP_PORT" 2>/dev/null \
        | openssl x509 -noout -fingerprint -sha256 2>/dev/null | cut -d= -f2)
    if [ -n "$served_fp" ]; then
        echo "  [ok] HTTPS 证书在线可读: $served_fp"
    else
        echo "  [warn] 无法读取在线证书指纹（服务可能仍在启动，或未启用 TLS）"
    fi
fi

echo "app 部署完成: $version"
REMOTE
    } > "$script"
    printf '%s' "$script"
}

run_system() {
        run_preflight
        resolve_fw_backend || exit 1
        script=$(build_system_script)
        LOCAL_SCRIPT=$script
        if [ "$DRY_RUN" = 1 ]; then
            echo "-- DRY-RUN: 以下为将在 ${REMOTE} 上执行的脚本 --"
            cat "$script"
            rm -f "$script"
            LOCAL_SCRIPT=""
            return 0
        fi
        echo "== system（${REMOTE}）=="
        # -tt: 首次运行时允许 sudo 密码提示；白名单装好后全程免密。
        # 但脚本不能经 stdin 管给远端 `sh -s`：pty 的 canonical 缓冲约 4KB 且无背压，
        # 大脚本会被静默截断（残句执行 + 转入交互 REPL 挂死会话）。
        # 故先落盘到远端临时目录，再按路径执行（文件读取不受 tty 缓冲影响）。
        remote_mktemp
        scp $SCP_OPTS "$script" "$REMOTE:$REMOTE_TMP/system.sh"
        ssh $SSH_OPTS -tt "$REMOTE" "sh '$REMOTE_TMP/system.sh'"
        rm -f "$script"
        LOCAL_SCRIPT=""
        ssh $SSH_OPTS "$REMOTE" "rm -rf '$REMOTE_TMP'" >/dev/null 2>&1 || true
        PENDING_REMOTE_TMP=""
}

run_certs() {
        run_preflight
        # 本地门禁：证书存在且通过 cert-tool 校验（推送绝不签发）
        # 证书材料路径取 cert.yaml paths 段（站点上下文 = ops/sites/<站点>/certs/）
        SRV_CRT=$CERT_SERVER_CERT
        SRV_KEY=$CERT_SERVER_KEY
        if [ ! -f "$SRV_CRT" ] || [ ! -f "$SRV_KEY" ]; then
            echo "错误: 服务端证书/私钥缺失（$SRV_CRT / ${SRV_KEY}），请先执行: cert-tool https create && cert-tool https sign" >&2
            exit 1
        fi
        echo "本地校验服务端证书（链/SAN/有效期/私钥匹配）..."
        go run ./cmd/cert-tool https verify --config "$CONFIG_DIR/cert.yaml"
        CERT_FP=$(openssl x509 -in "$SRV_CRT" -noout -fingerprint -sha256 | cut -d= -f2)
        CERT_UPLOAD_DIR=""
        script=$(build_certs_script)
        LOCAL_SCRIPT=$script
        if [ "$DRY_RUN" = 1 ]; then
            echo "-- DRY-RUN: 以下为将在 ${REMOTE} 上执行的脚本 --"
            cat "$script"
            rm -f "$script"
            LOCAL_SCRIPT=""
            return 0
        fi
        echo "== certs（${REMOTE}）=="
        remote_mktemp
        CERT_UPLOAD_DIR=$REMOTE_TMP
        rm -f "$script"
        script=$(build_certs_script)
        LOCAL_SCRIPT=$script
        scp $SCP_OPTS "$SRV_CRT" "$SRV_KEY" "$REMOTE:$CERT_UPLOAD_DIR/"
        ssh $SSH_OPTS "$REMOTE" sh -s < "$script"
        PENDING_REMOTE_TMP=""
        rm -f "$script"
        LOCAL_SCRIPT=""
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
        rarch=$(ssh $SSH_OPTS "$REMOTE" uname -m 2>/dev/null || true)
        if [ -z "$rarch" ] && [ "$DRY_RUN" = 1 ]; then
            echo "  [dry-run] 远端架构不可探测，按 linux/amd64 预览" >&2
            rarch=x86_64
        fi
        case "$rarch" in
            x86_64) garch=amd64 ;;
            aarch64) garch=arm64 ;;
            *) echo "错误: 不支持的远端架构: ${rarch:-（无法探测）}" >&2; exit 1 ;;
        esac
        if [ ! -f "$bundle/aiformly-linux-$garch" ]; then
            echo "错误: Bundle 缺少 $garch 架构二进制（${bundle}）" >&2
            exit 1
        fi
        APP_SHA=$("$SHA256" "$bundle/aiformly-linux-$garch" | cut -d' ' -f1)
        APPYAML_SHA=$("$SHA256" "$bundle/app.yaml" | cut -d' ' -f1)
        # 证书私钥只在服务器缺失时才上传：已有证书的站点由 deploy:certs 管理，
        # 每次 app 部署都把私钥推到远端临时目录属于不必要的暴露面。
        # 探测失败（首次部署/sudo 未就绪）按「需要上传」处理，绝不漏装。
        UPLOAD_CERTS=1
        if [ "$DRY_RUN" != 1 ] && ssh $SSH_OPTS "$REMOTE" \
            "sudo runuser -u '$SVC_USER' -- test -f '$CERTS_DIR/server.crt'" >/dev/null 2>&1; then
            UPLOAD_CERTS=0
            echo "  服务器已有证书，本次不上传证书私钥（证书变更走 deploy:certs）"
        fi
        CRT_SHA=""
        KEY_SHA=""
        if [ "$UPLOAD_CERTS" = "1" ]; then
            if [ ! -f "$bundle/certs/server.crt" ] || [ ! -f "$bundle/certs/server.key" ]; then
                echo "错误: 服务器缺少证书且 Bundle 无 certs/server.crt|server.key（请先执行 deploy:certs）" >&2
                exit 1
            fi
            CRT_SHA=$("$SHA256" "$bundle/certs/server.crt" | cut -d' ' -f1)
            KEY_SHA=$("$SHA256" "$bundle/certs/server.key" | cut -d' ' -f1)
        fi
        APP_UPLOAD_DIR=""
        script=$(build_app_script)
        LOCAL_SCRIPT=$script
        if [ "$DRY_RUN" = 1 ]; then
            echo "-- DRY-RUN: 以下为将在 ${REMOTE} 上执行的脚本 --"
            cat "$script"
            rm -f "$script"
            LOCAL_SCRIPT=""
            return 0
        fi
        echo "== app（${REMOTE}，linux/${garch}，版本 $(cat "$bundle/VERSION")）=="
        remote_mktemp
        APP_UPLOAD_DIR=$REMOTE_TMP
        rm -f "$script"
        script=$(build_app_script)
        LOCAL_SCRIPT=$script
        scp $SCP_OPTS "$bundle/aiformly-linux-$garch" "$REMOTE:$APP_UPLOAD_DIR/aiformly"
        if [ "$UPLOAD_CERTS" = "1" ]; then
            scp $SCP_OPTS "$bundle/app.yaml" "$bundle/VERSION" \
                "$bundle/certs/server.crt" "$bundle/certs/server.key" "$REMOTE:$APP_UPLOAD_DIR/"
        else
            scp $SCP_OPTS "$bundle/app.yaml" "$bundle/VERSION" "$REMOTE:$APP_UPLOAD_DIR/"
        fi
        # 主题预设目录（Bundle themes/*.css；服务端缺目录时 fail-open）
        if [ -d "$bundle/themes" ]; then
            scp $SCP_OPTS -r "$bundle/themes" "$REMOTE:$APP_UPLOAD_DIR/"
        fi
        ssh $SSH_OPTS "$REMOTE" sh -s < "$script"
        PENDING_REMOTE_TMP=""
        rm -f "$script"
        LOCAL_SCRIPT=""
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
        printf 'SVC_USER=%q\n' "$SVC_USER"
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

if ! sudo runuser -u "$SVC_USER" -- test -f "$CONF_DIR/app.yaml"; then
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

# 读取服务器侧 app.yaml 的顶层块键值（服务用户视角，CONF_DIR 部署账号进不去）
yaml_get() { # $1=顶层块 $2=键
    sudo runuser -u "$SVC_USER" -- awk -v block="$1" -v key="$2" '
        /^[^[:space:]#]/ { cur = $0; sub(/:.*/, "", cur); next }
        {
            line = $0
            sub(/#.*/, "", line)
            if (cur != block) next
            n = index(line, ":")
            if (n == 0) next
            k = substr(line, 1, n - 1); v = substr(line, n + 1)
            gsub(/^[[:space:]]+|[[:space:]]+$/, "", k)
            gsub(/^[[:space:]]+|[[:space:]]+$/, "", v)
            gsub(/"/, "", v)
            if (k == key) { print v; exit }
        }' "$CONF_DIR/app.yaml" 2>/dev/null || true
}

# 健康检查地址按刚装上的新配置推导：端口/协议可能正是本次变更的内容，
# 硬编码 443 会让「改了端口」的正常变更被误判为失败。
APP_PORT=$(yaml_get server port)
TLS_ENABLED=$(yaml_get tls enabled)
[ -n "$APP_PORT" ] || APP_PORT=443
case "$TLS_ENABLED" in
    true|True|TRUE|yes|1) SCHEME=https ;;
    *) SCHEME=http ;;
esac
HEALTH_URL="$SCHEME://127.0.0.1:$APP_PORT/api/health"
health() {
    curl -sk "$HEALTH_URL" 2>/dev/null \
        || wget --no-check-certificate -qO- "$HEALTH_URL" 2>/dev/null
}
wait_active() { # $1=最大次数（每次 1s）；进入 failed 状态立即返回失败
    i=0
    while [ "$i" -lt "$1" ]; do
        if sudo systemctl is-active --quiet "$SVC_NAME"; then return 0; fi
        if sudo systemctl is-failed --quiet "$SVC_NAME"; then return 1; fi
        i=$((i + 1)); sleep 1
    done
    return 1
}
wait_healthy() { # $1=最大次数（每次 2s）
    i=0
    while [ "$i" -lt "$1" ]; do
        if health | grep -q '"status":"ok"'; then return 0; fi
        i=$((i + 1)); sleep 2
    done
    return 1
}

restore_old() { # 启动或健康校验失败都回退旧配置（健康失败同样回退，否则坏配置会留在服务器上）
    echo "-- 恢复旧配置 --" >&2
    sudo install -m 0640 -o root -g "$SVC_GROUP" "$bak" "$CONF_DIR/app.yaml"
    sudo systemctl restart "$SVC_NAME" || true
    echo "  已恢复 $bak（请人工确认服务状态）" >&2
}

echo "-- 重启服务 --"
sudo systemctl restart "$SVC_NAME"
if ! wait_active 15; then
    echo "错误: $SVC_NAME 启动失败，恢复旧配置" >&2
    restore_old
    exit 1
fi
echo "  [ok] $SVC_NAME 运行中"

echo "-- 在线校验（$HEALTH_URL）--"
if ! wait_healthy 15; then
    echo "错误: health 校验失败: $(health)" >&2
    restore_old
    exit 1
fi
echo "  [ok] health: $(health)"
echo "config 更新完成（旧配置备份: ${bak}）"
REMOTE
    } > "$script"
    printf '%s' "$script"
}

run_config() {
        run_preflight
        src="$CONFIG_DIR/app.yaml"
        if [ ! -f "$src" ]; then
            echo "错误: 运行配置不存在: ${src}（多站点先 task license:init SITE=<站点> 生成并编辑）" >&2
            exit 1
        fi
        APPYAML_SHA=$("$SHA256" "$src" | cut -d' ' -f1)
        CFG_UPLOAD_DIR=""
        script=$(build_config_script)
        LOCAL_SCRIPT=$script
        if [ "$DRY_RUN" = 1 ]; then
            echo "-- DRY-RUN: 以下为将在 ${REMOTE} 上执行的脚本 --"
            cat "$script"
            rm -f "$script"
            LOCAL_SCRIPT=""
            return 0
        fi
        echo "== config（${REMOTE}）=="
        remote_mktemp
        CFG_UPLOAD_DIR=$REMOTE_TMP
        rm -f "$script"
        script=$(build_config_script)
        LOCAL_SCRIPT=$script
        scp $SCP_OPTS "$src" "$REMOTE:$CFG_UPLOAD_DIR/app.yaml"
        ssh $SSH_OPTS "$REMOTE" sh -s < "$script"
        PENDING_REMOTE_TMP=""
        rm -f "$script"
        LOCAL_SCRIPT=""
}

# ==========================================
# backup 子命令：手动触发一次远端 DB 快照（与升级前快照同一机制）
# ==========================================

run_backup() {
        run_preflight
        # 显式快照用 -snapshot（忽略 backup.enabled）：运维手动触发却静默无产物
        # 比直接报错更难排查
        if [ "$DRY_RUN" = 1 ]; then
            echo "-- DRY-RUN: 将执行远端快照 --"
            echo "  sudo runuser -u $SVC_USER -- $APP_DIR/current/aiformly -config $CONF_DIR/app.yaml -snapshot"
            return 0
        fi
        echo "== backup（${REMOTE}）=="
        ssh $SSH_OPTS "$REMOTE" "sudo runuser -u '$SVC_USER' -- '$APP_DIR/current/aiformly' -config '$CONF_DIR/app.yaml' -snapshot"
        echo "快照完成（目标目录见站点 app.yaml 的 backup.directory）"
}

# ==========================================
# status 子命令：只读状态查看
# ==========================================

build_status_script() {
    script=$(mktemp)
    {
        printf 'APP_DIR=%q\n' "$APP_DIR"
        printf 'CONF_DIR=%q\n' "$CONF_DIR"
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
# 读取服务器侧 app.yaml 的顶层块键值（服务用户视角）
yaml_get() { # $1=顶层块 $2=键
    sudo runuser -u "$SVC_USER" -- awk -v block="$1" -v key="$2" '
        /^[^[:space:]#]/ { cur = $0; sub(/:.*/, "", cur); next }
        {
            line = $0
            sub(/#.*/, "", line)
            if (cur != block) next
            n = index(line, ":")
            if (n == 0) next
            k = substr(line, 1, n - 1); v = substr(line, n + 1)
            gsub(/^[[:space:]]+|[[:space:]]+$/, "", k)
            gsub(/^[[:space:]]+|[[:space:]]+$/, "", v)
            gsub(/"/, "", v)
            if (k == key) { print v; exit }
        }' "$CONF_DIR/app.yaml" 2>/dev/null || true
}
APP_PORT=$(yaml_get server port)
TLS_ENABLED=$(yaml_get tls enabled)
[ -n "$APP_PORT" ] || APP_PORT=443
case "$TLS_ENABLED" in
    true|True|TRUE|yes|1) SCHEME=https ;;
    *) SCHEME=http ;;
esac
echo "HTTPS 证书（在线读取，端口 $APP_PORT）:"
served=$(echo | openssl s_client -connect "127.0.0.1:$APP_PORT" 2>/dev/null | openssl x509 -noout -dates -fingerprint -sha256 2>/dev/null || true)
if [ -n "$served" ]; then
    echo "$served" | sed 's/^/  /'
else
    echo "  （无法读取）"
fi
echo "健康检查（$SCHEME://127.0.0.1:$APP_PORT/api/health）: $(curl -sk "$SCHEME://127.0.0.1:$APP_PORT/api/health" 2>/dev/null || wget --no-check-certificate -qO- "$SCHEME://127.0.0.1:$APP_PORT/api/health" 2>/dev/null || echo 失败)"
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
        printf 'FW_BACKEND=%q\n' "$RESOLVED_FW"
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
# /etc/sudoers.d 是 root 专属目录（0750），部署账号无法直接 stat 里面文件；
# 用白名单内的 visudo 读+校验一举两得（present = 存在且语法合法）。
check "sudoers 白名单" present "$(sudo visudo -cf /etc/sudoers.d/aiformly-deploy >/dev/null 2>&1 && echo present || echo missing)"

# 读取服务器侧 app.yaml 的顶层块键值（服务用户视角）
yaml_get() { # $1=顶层块 $2=键
    sudo runuser -u "$SVC_USER" -- awk -v block="$1" -v key="$2" '
        /^[^[:space:]#]/ { cur = $0; sub(/:.*/, "", cur); next }
        {
            line = $0
            sub(/#.*/, "", line)
            if (cur != block) next
            n = index(line, ":")
            if (n == 0) next
            k = substr(line, 1, n - 1); v = substr(line, n + 1)
            gsub(/^[[:space:]]+|[[:space:]]+$/, "", k)
            gsub(/^[[:space:]]+|[[:space:]]+$/, "", v)
            gsub(/"/, "", v)
            if (k == key) { print v; exit }
        }' "$CONF_DIR/app.yaml" 2>/dev/null || true
}
# 端口/协议取服务器侧配置：硬编码 443 会让非默认端口的站点 verify 恒 FAIL
APP_PORT=$(yaml_get server port)
TLS_ENABLED=$(yaml_get tls enabled)
[ -n "$APP_PORT" ] || APP_PORT=443
case "$TLS_ENABLED" in
    true|True|TRUE|yes|1) SCHEME=https ;;
    *) SCHEME=http ;;
esac
HEALTH_URL="$SCHEME://127.0.0.1:$APP_PORT/api/health"

health=$(curl -sk "$HEALTH_URL" 2>/dev/null || wget --no-check-certificate -qO- "$HEALTH_URL" 2>/dev/null || echo 失败)
if echo "$health" | grep -q '"status":"ok"'; then
    echo "  [pass] health 接口"
else
    echo "  [FAIL] health 接口（$HEALTH_URL: ${health}）"
    fail=$((fail+1))
fi

served_fp=$(echo | openssl s_client -connect "127.0.0.1:$APP_PORT" 2>/dev/null | openssl x509 -noout -fingerprint -sha256 2>/dev/null | cut -d= -f2 || true)
if [ -n "$served_fp" ]; then
    echo "  [pass] HTTPS 在线证书可读（${served_fp}）"
else
    echo "  [FAIL] HTTPS 在线证书不可读（端口 $APP_PORT）"
    fail=$((fail+1))
fi
expiry=$(echo | openssl s_client -connect "127.0.0.1:$APP_PORT" 2>/dev/null | openssl x509 -noout -checkend 2592000 2>/dev/null || true)
case "$expiry" in
    *not\ expire*) echo "  [pass] 证书有效期 > 30 天" ;;
    *) echo "  [FAIL] 证书 30 天内到期或不可判定"; fail=$((fail+1)) ;;
esac

cert_stat=$(sudo runuser -u "$SVC_USER" -- stat -c '%a %U' "$CERTS_DIR/server.key" 2>/dev/null || echo missing)
check "私钥权限（0600 ${SVC_USER}）" "600 $SVC_USER" "$cert_stat"
db_stat=$(sudo runuser -u "$SVC_USER" -- sh -c "[ -f '$DATA_DIR/aiformly.db' ] && echo present || echo missing" 2>/dev/null || echo unknown)
check "数据库文件" present "$db_stat"

sshd_root=$(sudo sshd -T 2>/dev/null | awk '/^permitrootlogin/{print $2}')
check "sshd 禁止 root 登录" no "$sshd_root"
sshd_pwd=$(sudo sshd -T 2>/dev/null | awk '/^passwordauthentication/{print $2}')
check "sshd 禁止密码登录" no "$sshd_pwd"

# 防火墙规则齐全性按后端检查（与 system 阶段同一套语义）
fw_ok=1
case "$FW_BACKEND" in
    firewalld)
        for cidr in $MGT_CIDRS; do
            sudo firewall-cmd --zone="$ZONE" --query-rich-rule="family=ipv4 source address=$cidr port port=$PORT_SSH protocol=tcp accept" >/dev/null 2>&1 || fw_ok=0
        done
        for cidr in $APP_CIDRS; do
            for p in $PORT_HTTP $PORT_HTTPS; do
                sudo firewall-cmd --zone="$ZONE" --query-rich-rule="family=ipv4 source address=$cidr port port=$p protocol=tcp accept" >/dev/null 2>&1 || fw_ok=0
            done
        done
        ;;
    nftables)
        for cidr in $MGT_CIDRS; do
            sudo nft list table inet aiformly_guard 2>/dev/null | grep -qF "ip saddr $cidr tcp dport $PORT_SSH accept" || fw_ok=0
        done
        for cidr in $APP_CIDRS; do
            for p in $PORT_HTTP $PORT_HTTPS; do
                sudo nft list table inet aiformly_guard 2>/dev/null | grep -qF "ip saddr $cidr tcp dport $p accept" || fw_ok=0
            done
        done
        ;;
    ufw)
        for cidr in $MGT_CIDRS; do
            sudo ufw status | grep -F "$PORT_SSH/tcp" | grep -qF "$cidr" || fw_ok=0
        done
        for cidr in $APP_CIDRS; do
            for p in $PORT_HTTP $PORT_HTTPS; do
                sudo ufw status | grep -F "$p/tcp" | grep -qF "$cidr" || fw_ok=0
            done
        done
        ;;
    *)
        echo "  [skip] 防火墙未托管（backend=$FW_BACKEND），跳过规则检查"
        ;;
esac
check "防火墙规则齐全" 1 "$fw_ok"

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
        printf 'DATA_DIR=%q\n' "$DATA_DIR"
        printf 'BACKUP_DIR=%q\n' "$BACKUP_DIR"
        printf 'SNAP_DIR=%q\n' "$SNAP_DIR"
        printf 'BK_ENCRYPT=%q\n' "$BK_ENCRYPT"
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
    # 自动回滚目标 = current 的上一个版本，必须按版本号排序（sort -V）：
    # 字典序会把 v1.10.0 排在 v1.9.0 之前，"排除 current 后取最后一个"就会选到
    # 更旧的版本——回滚到一个既不是当前也不是上一版的二进制上。
    target=""
    prev=""
    for d in $(ls -1d "$APP_DIR/releases"/*/ 2>/dev/null | sed 's:/$::' | sort -V); do
        if [ "$d" = "$cur" ]; then
            target=$prev
            break
        fi
        prev=$d
    done
    if [ -z "$target" ]; then
        echo "错误: 未找到 $cur 的上一个版本（current 已是最旧版本），请用 --version 显式指定" >&2
        echo "可用版本:"; ls -1 "$APP_DIR/releases" 2>/dev/null | sed 's/^/  /'
        exit 1
    fi
fi
if [ -z "${target:-}" ] || [ ! -x "$target/aiformly" ]; then
    echo "错误: 回滚目标不存在或不可执行: ${target:-未找到}" >&2
    echo "可用版本:"; ls -1 "$APP_DIR/releases" 2>/dev/null | sed 's/^/  /'
    exit 1
fi
curver=$(tr -d ' \t\n' < "$APP_DIR/current/VERSION" 2>/dev/null || echo 未知)
tgtver=$(tr -d ' \t\n' < "$target/VERSION" 2>/dev/null || echo 未知)
echo "回滚: $curver -> $tgtver"
echo "注意: 本次只切换 releases/current 软链，数据库不回滚（迁移 forward-only）。"

echo "-- 回滚前快照（当前库副本，不是数据库回滚） --"
# -snapshot 忽略 backup.enabled：回滚操作本身也必须留兜底点
sudo runuser -u "$SVC_USER" -- "$APP_DIR/current/aiformly" -config "$CONF_DIR/app.yaml" -snapshot \
    && echo "  [ok] 快照完成（当前新 schema 库的副本，用于回滚操作本身出错时兜底）" \
    || { echo "错误: 快照失败，中止回滚" >&2; exit 1; }

# 读取服务器侧 app.yaml 的顶层块键值（服务用户视角，CONF_DIR 部署账号进不去）
yaml_get() { # $1=顶层块 $2=键
    sudo runuser -u "$SVC_USER" -- awk -v block="$1" -v key="$2" '
        /^[^[:space:]#]/ { cur = $0; sub(/:.*/, "", cur); next }
        {
            line = $0
            sub(/#.*/, "", line)
            if (cur != block) next
            n = index(line, ":")
            if (n == 0) next
            k = substr(line, 1, n - 1); v = substr(line, n + 1)
            gsub(/^[[:space:]]+|[[:space:]]+$/, "", k)
            gsub(/^[[:space:]]+|[[:space:]]+$/, "", v)
            gsub(/"/, "", v)
            if (k == key) { print v; exit }
        }' "$CONF_DIR/app.yaml" 2>/dev/null || true
}
APP_PORT=$(yaml_get server port)
TLS_ENABLED=$(yaml_get tls enabled)
[ -n "$APP_PORT" ] || APP_PORT=443
case "$TLS_ENABLED" in
    true|True|TRUE|yes|1) SCHEME=https ;;
    *) SCHEME=http ;;
esac
HEALTH_URL="$SCHEME://127.0.0.1:$APP_PORT/api/health"
health() {
    curl -sk "$HEALTH_URL" 2>/dev/null \
        || wget --no-check-certificate -qO- "$HEALTH_URL" 2>/dev/null
}
wait_active() { # $1=最大次数（每次 1s）；进入 failed 状态立即返回失败
    i=0
    while [ "$i" -lt "$1" ]; do
        if sudo systemctl is-active --quiet "$SVC_NAME"; then return 0; fi
        if sudo systemctl is-failed --quiet "$SVC_NAME"; then return 1; fi
        i=$((i + 1)); sleep 1
    done
    return 1
}
wait_healthy() { # $1=最大次数（每次 2s）
    i=0
    while [ "$i" -lt "$1" ]; do
        if health | grep -q '"status":"ok"'; then return 0; fi
        i=$((i + 1)); sleep 2
    done
    return 1
}

sudo ln -sfn "$target" "$APP_DIR/.rollback.new"
sudo mv -fT "$APP_DIR/.rollback.new" "$APP_DIR/current"
echo "  [set] current -> $target"
sudo systemctl restart "$SVC_NAME"
# 健康失败不立刻退出：下面「数据库未回滚」的说明才是回滚后最该读的内容，
# 读完后以非零码收尾（rb_failed），让 CI/运维能感知回滚并未真正成功。
rb_failed=0
if ! wait_active 15; then
    echo "错误: 回滚后服务启动失败（数据库仍是新版本 schema，可能与旧二进制不兼容）" >&2
    rb_failed=1
elif ! wait_healthy 15; then
    echo "错误: 回滚后 health 未通过（$HEALTH_URL）: $(health)" >&2
    rb_failed=1
else
    echo "  [ok] health: $(health)"
fi
echo "回滚完成: $tgtver"

# ---------- 数据库未回滚：必须让运维看见 ----------
# 库结构仍是新版本的；旧二进制能启动（migrate.go 只补齐自己内嵌的迁移，不回退），
# 但只要新迁移破坏了旧二进制依赖的列/表，就会在运行时才报错——回滚静默失效。

db_list=""
if command -v sqlite3 >/dev/null 2>&1; then
    db_list=$(sudo runuser -u "$SVC_USER" -- sqlite3 "$DATA_DIR/aiformly.db" \
        "SELECT version FROM schema_migrations ORDER BY version" 2>/dev/null || true)
fi
# 目标二进制内嵌的迁移清单（go:embed 的文件名以字符串形式存在于二进制中）
tgt_list=$(grep -a -o -E '[0-9]{4}_[A-Za-z0-9_]+\.sql' "$target/aiformly" 2>/dev/null \
    | sort -u | sed 's/\.sql$//' || true)

echo
echo "================ 数据库未回滚（务必阅读）================"
echo "1) 数据库没有回滚：本次只把 releases/current 从 $curver 切到 ${tgtver}。"
echo "2) 迁移是 forward-only 的：旧二进制启动时不会撤销已应用的迁移，库结构仍是新版本的。"
if [ -n "$db_list" ] && [ -n "$tgt_list" ]; then
    newer=$(printf '%s\n' "$db_list" | while IFS= read -r v; do
        [ -n "$v" ] || continue
        printf '%s\n' "$tgt_list" | grep -qxF "$v" || printf '%s\n' "$v"
    done)
    if [ -n "$newer" ]; then
        echo "3) 库比目标版本新 —— 以下迁移已应用但目标二进制内嵌集合里没有："
        printf '%s\n' "$newer" | sed 's/^/     /'
        echo "   若它们是 additive-only（只加列/加表），旧二进制可安全运行；"
        echo "   若其中有任何删列/改名列/删表/收紧 NOT NULL，旧二进制会在运行时报错，"
        echo "   必须先恢复升级前 DB 快照再起服（见 5）。"
    else
        echo "3) 库中已应用的迁移全部包含在目标二进制内，没有更新于目标版本的 schema。"
    fi
else
    echo "3) 无法自动判定库与目标版本的迁移差异（服务器缺少 sqlite3 或无法从二进制提取清单）。"
    echo "   请人工核对 $curver -> $tgtver 之间的迁移是否 additive-only；"
    echo "   有任何删列/改名列/删表/收紧 NOT NULL 就必须恢复升级前快照（见 5）。"
fi
echo "4) 快照位置: ${SNAP_DIR}（站点 app.yaml 的 backup.directory）"
echo "   现有快照（新→旧）:"
sudo runuser -u "$SVC_USER" -- sh -c "ls -lt '$SNAP_DIR' 2>/dev/null | head -6 | sed 's/^/     /'" \
    || echo "     （无）"
echo "   注意：本次回滚前刚生成的快照是「新 schema 库」的副本，不能用来回滚数据库；"
echo "   要用的是 deploy:app 升级前生成的那一份。"
echo "5) 需要恢复数据库时的步骤（唯一安全路径，勿手工 cp 覆盖库文件）："
echo "   a. 登录站点管理后台 → 系统管理 → 数据库备份 → 选中升级前快照 → 恢复"
echo "      （等价 API: POST /api/backups/<快照名>/restore；应用内 RestoreBackup 会先严格校验快照"
echo "        （完整性/外键/迁移版本/关键表非空）、自动生成恢复前安全备份、关闭数据库连接后"
echo "        原子替换主库并清理 -wal/-shm——恢复完成后所有请求都会失败，属预期行为）"
echo "   b. 恢复后立即重启服务: sudo systemctl restart $SVC_NAME"
echo "   c. 回到 ops 机执行: task deploy:verify SITE=<站点>"
if [ "$BK_ENCRYPT" = "true" ]; then
    echo "   手工覆盖 $DATA_DIR/aiformly.db 不可行：本站点快照已加密（backup-*.db.enc），"
    echo "   解密需要 app.yaml backup.encryption_key_file 指向的密钥，且必须清理 -wal/-shm。"
else
    echo "   手工覆盖 $DATA_DIR/aiformly.db 不被支持：必须原子替换并清理 -wal/-shm，否则会丢已提交事务。"
fi
echo "6) 恢复会丢失该快照之后的所有写入——必须由运维显式决定，本脚本不会自动恢复数据库。"
echo "=========================================================="
# 回滚后服务未恢复健康：说明已全部打印，仍以非零码收尾
if [ "$rb_failed" = 1 ]; then
    echo "回滚未成功：服务未恢复健康，请按上面的说明人工处理" >&2
    exit 1
fi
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
        return 0
    fi
    echo "== status（${REMOTE}）=="
    ssh $SSH_OPTS "$REMOTE" sh -s < "$script"
    rm -f "$script"
}

run_verify() {
    resolve_fw_backend || exit 1
    script=$(build_verify_script)
    if [ "$DRY_RUN" = 1 ]; then
        echo "-- DRY-RUN: 以下为将在 ${REMOTE} 上执行的脚本 --"
        cat "$script"
        rm -f "$script"
        return 0
    fi
    echo "== verify（${REMOTE}）=="
    ssh $SSH_OPTS "$REMOTE" sh -s < "$script"
    rm -f "$script"
}

run_rollback() {
        # 先把「数据库不会回滚」摆在最前面：这是回滚最容易误解的一点。
        echo "== rollback（${REMOTE}）=="
        echo "回滚只切换 releases/current 软链并重启服务；数据库不会回滚（迁移 forward-only）。"
        echo "若目标版本与当前版本之间存在破坏性迁移，旧二进制会在运行时才报错——"
        echo "回滚完成后会打印库/目标版本的迁移差异、快照位置与恢复方式。"
        # 本仓库迁移集的破坏性门禁（只读，失败不影响回滚）：给运维一个「当前代码线是否安全」的信号
        if [ -f scripts/check_migrations.sh ]; then
            if gate=$(sh scripts/check_migrations.sh 2>&1); then
                echo "本仓库迁移集门禁: 通过（additive-only）"
            else
                echo "本仓库迁移集门禁: 存在破坏性 DDL（仅提示，不阻断回滚）"
                printf '%s\n' "$gate" | grep '^\[FAIL\]' | sed 's/^/  /' || true
            fi
        fi
        # 快照目录以站点 app.yaml 的 backup.directory 为准（server.yaml 的
        # directories.backups 是供给目录，不一定是应用实际写快照的位置）。
        SNAP_DIR=""
        BK_ENCRYPT=""
        if [ -f "$CONFIG_DIR/app.yaml" ]; then
            SNAP_DIR=$(sitecfg_run get --file "$CONFIG_DIR/app.yaml" backup.directory 2>/dev/null || true)
            BK_ENCRYPT=$(sitecfg_run get --file "$CONFIG_DIR/app.yaml" backup.encrypt 2>/dev/null || true)
        fi
        [ -n "$SNAP_DIR" ] || SNAP_DIR=$BACKUP_DIR
        script=$(build_rollback_script)
        if [ "$DRY_RUN" = 1 ]; then
            echo "-- DRY-RUN: 以下为将在 ${REMOTE} 上执行的脚本 --"
            cat "$script"
            rm -f "$script"
            return 0
        fi
        ssh $SSH_OPTS "$REMOTE" sh -s < "$script"
        rm -f "$script"
}

# sh_quote <值>: 生成远端 shell 的单引号安全引用（值内单引号按 '\'' 拆开）。
sh_quote() {
    printf "'%s'" "$(printf '%s' "$1" | sed "s/'/'\\\\''/g")"
}

run_logs() {
    # 只读：远端服务日志（journalctl，参数逐个引用后透传）。
    # sudoers 白名单已含 journalctl；若服务器端白名单仍是旧版，
    # 重跑 system 阶段即可更新（ensure 语义，幂等）。
    echo "== logs（${REMOTE}，${SVC_NAME}）=="
    remote_cmd="sudo /usr/bin/journalctl -u $(sh_quote "$SVC_NAME") --no-pager"
    if [ $# -gt 0 ]; then
        for arg in "$@"; do
            remote_cmd="$remote_cmd $(sh_quote "$arg")"
        done
    fi
    if ! ssh $SSH_OPTS "$REMOTE" "$remote_cmd"; then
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
    logs) run_logs "$@" ;;
    all)
        run_system
        run_certs
        run_app
        ;;
esac
