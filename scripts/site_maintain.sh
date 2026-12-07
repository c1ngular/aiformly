#!/bin/sh
# site_maintain.sh —— 站点维护入口（docs/multisite_ops_design.md §5 的 site:maintain）。
#
# 触发应用层维护 API（internal/api/maintenance_handler.go，权限矩阵 system.admin）：
#   GET  /api/maintenance/db/check              完整性诊断（只读）
#   POST /api/maintenance/db/wal-checkpoint     截断 WAL
#   POST /api/maintenance/uploads/purge-orphans 清扫孤儿上传（年龄护栏）
#   POST /api/maintenance/audit-logs/purge      按龄清理审计日志
#   POST /api/maintenance/search/rebuild        全量重建 FTS 索引
#   POST /api/maintenance/db/vacuum             VACUUM（执行末段需独占）
#
# 运维凭据方式（设计文档遗留的「待定」项，本脚本的决策）：
#   采用「既有 deploy SSH 账号 + 服务器本机 HTTP + 站点专用运维账号的短生命周期会话」。
#   - 所有 HTTP 调用都在服务器上对 https://127.0.0.1 发起（经既有 SSH 通道），
#     不开放任何新端口、不改防火墙、不把管理 API 暴露给 ops 机。
#   - 应用层仍需会话 + system.admin，因此每个站点建一个专用运维账号，
#     凭据放 ops/sites/<站点>/keys/maintain.env（0600，keys/ 不入库）：
#       OPS_USER=aiformly-ops
#       OPS_PASS=<口令>
#     账号由站点 systemadmin 在「系统管理 → 用户」创建并授予 system.admin（一次性）。
#   - 每次运行登录 → 执行 → 登出，会话不落盘、不复用。口令的暴露面（准确说明）：
#     · ops 机：不进 argv（ps 看不到），只写进 mktemp 临时脚本（0600）并经 SSH stdin 送出；
#     · 服务器：远端脚本把登录请求体经 curl 的 stdin（--data @-）送出，**不**放进 curl 的
#       argv，因此服务器上 `ps -ef` 看不到明文口令；口令只存在于远端 shell 变量/内存、
#       TLS 内的请求体，以及本机临时脚本文件（EXIT/INT/TERM trap 删除）；
#     · --dry-run 输出里口令被打码（替换为 ***REDACTED***）。
#   放弃的方案：
#   - 从 ops 机直连站点 HTTPS：需要把管理 API 暴露到网络面，违反「生产不新增运维面」。
#   - 复用站点管理员账号：厂商持有客户管理员口令，权限边界与审计归属都不干净。
#   - 二进制内置 -maintain 子命令（零凭据、与 -backup 同构，最干净）：需要改
#     cmd/aiformly + internal，属本次范围外；本脚本把传输层集中在 build_maintain_script，
#     届时替换该函数即可，Taskfile 契约不变。
#
# 安全性：幂等可重跑（全部动作无累积状态；清扫类有年龄护栏，VACUUM 忙时 409 跳过）；
#         服务非 active 或 /api/health 非 ok 一律拒绝执行；维护前必须 db/check 健康，
#         否则不做任何破坏性动作；每步打印 HTTP 码与响应体。
#
# 用法: scripts/site_maintain.sh [选项]
#   --dry-run                  只打印将在服务器上执行的脚本（口令打码），不联系远端
#   --only <动作[,动作]>       只执行指定动作（wal-checkpoint/purge-orphans/audit-purge/
#                              search-rebuild/vacuum；--only check = 只跑前后两次 db/check 体检）
#   --skip <动作[,动作]>       排除指定动作
#   --older-than-hours <N>     孤儿上传年龄护栏（1-8760，缺省 24）
#   --older-than-days <N>      审计日志保留天数（30-36500，缺省 365）
# 环境变量:
#   AIFORMLY_CONFIG_DIR  站点配置目录（缺省 config/；多站点 = ops/sites/<站点>/）
#   AIFORMLY_CLI_ARGS    CLI 参数透传（Taskfile 用它代替 {{.CLI_ARGS}} 插值）
#   AIFORMLY_SITECFG     预编译的 sitecfg 二进制路径
# 退出码：0 全部成功（409 忙跳过不算失败）；1 有动作失败/门禁拒绝；2 用法或配置错误。
set -eu
cd "$(dirname "$0")/.."

usage() {
    awk 'NR>=2 && /^set -eu$/{exit} NR>=2' "$0" | sed 's/^# \{0,1\}//'
}

ALL_ACTIONS="check wal-checkpoint purge-orphans audit-purge search-rebuild vacuum"
MUTATING="wal-checkpoint purge-orphans audit-purge search-rebuild vacuum"

# CLI 参数：Taskfile 用环境变量透传（避免 {{.CLI_ARGS}} 未加引号被 shell 二次解释）
if [ -n "${AIFORMLY_CLI_ARGS:-}" ]; then
    set -f
    # shellcheck disable=SC2086
    set -- $AIFORMLY_CLI_ARGS
    set +f
fi

DRY_RUN=0
ONLY=""
SKIP=""
HOURS=24
DAYS=365

die() { echo "错误: $*" >&2; exit 2; }

valid_actions() { # $1=逗号分隔列表
    # 注意：不能用 IFS=, 再遍历 $ALL_ACTIONS（空格分隔会被当成一个词）
    # shellcheck disable=SC2046  # 动作名不含空白，按词切分是预期行为
    for a in $(printf '%s' "$1" | tr ',' ' '); do
        _found=0
        for b in $ALL_ACTIONS; do
            if [ "$a" = "$b" ]; then _found=1; fi
        done
        if [ "$_found" != 1 ]; then
            die "未知动作: ${a}（可选: ${ALL_ACTIONS}）"
        fi
    done
}

while [ $# -gt 0 ]; do
    case "$1" in
        --dry-run) DRY_RUN=1 ;;
        --only)
            [ $# -ge 2 ] || die "--only 需要参数"
            ONLY=$2; valid_actions "$ONLY"; shift ;;
        --skip)
            [ $# -ge 2 ] || die "--skip 需要参数"
            SKIP=$2; valid_actions "$SKIP"; shift ;;
        --older-than-hours)
            [ $# -ge 2 ] || die "--older-than-hours 需要参数"
            HOURS=$2; shift ;;
        --older-than-days)
            [ $# -ge 2 ] || die "--older-than-days 需要参数"
            DAYS=$2; shift ;;
        -h|--help) usage; exit 0 ;;
        *) die "未知选项: $1" ;;
    esac
    shift
done

case "$HOURS" in
    ''|*[!0-9]*) die "--older-than-hours 必须是非负整数: $HOURS" ;;
esac
case "$DAYS" in
    ''|*[!0-9]*) die "--older-than-days 必须是非负整数: $DAYS" ;;
esac
[ "$HOURS" -ge 1 ] && [ "$HOURS" -le 8760 ] || die "--older-than-hours 超出服务端钳制范围 [1,8760]: $HOURS"
[ "$DAYS" -ge 30 ] && [ "$DAYS" -le 36500 ] || die "--older-than-days 超出服务端钳制范围 [30,36500]: $DAYS"

# 选定动作：从 MUTATING 里挑，--only 先做白名单过滤，--skip 再做减法
# （不是交集：--only 是「只保留这些」，--skip 是「再去掉这些」）
selected=""
for a in $MUTATING; do
    _keep=1
    if [ -n "$ONLY" ]; then
        _keep=0
        _old_ifs=$IFS; IFS=,
        for b in $ONLY; do
            if [ "$a" = "$b" ]; then _keep=1; fi
        done
        IFS=$_old_ifs
    fi
    if [ -n "$SKIP" ] && [ "$_keep" = 1 ]; then
        _old_ifs=$IFS; IFS=,
        for b in $SKIP; do
            if [ "$a" = "$b" ]; then _keep=0; fi
        done
        IFS=$_old_ifs
    fi
    if [ "$_keep" = 1 ]; then selected="$selected $a"; fi
done
selected=${selected# }
if [ -z "$selected" ]; then
    # --only check：只跑维护前后的 db/check 门禁体检（只读），不执行任何变更动作
    _only_check=0
    if [ -n "$ONLY" ]; then
        _old_ifs=$IFS; IFS=,
        for b in $ONLY; do
            if [ "$b" = "check" ]; then _only_check=1; fi
        done
        IFS=$_old_ifs
    fi
    [ "$_only_check" = 1 ] || die "没有选中任何可执行的维护动作（check 是固定门禁，始终执行；只想体检请用 --only check）"
fi

# ---------- 站点上下文 ----------

CONFIG_DIR="${AIFORMLY_CONFIG_DIR:-config}"
[ -f "$CONFIG_DIR/cert.yaml" ] || die "配置目录缺少 cert.yaml: $CONFIG_DIR/cert.yaml（多站点: task site:maintain SITE=<站点>）"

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

sitecfg_run check --dir "$CONFIG_DIR" || exit 2
SITECFG_ENV=$(sitecfg_run env --dir "$CONFIG_DIR") || exit 2
eval "$SITECFG_ENV"

SSH_KEY=${DEPLOY_KEY/#\~/$HOME}
[ -n "$DEPLOY_HOST" ] && [ -n "$DEPLOY_USER" ] || die "cert.yaml deploy 段缺少 host/user"
[ -n "$SVC_NAME" ] || die "server.yaml 缺少 service.name"
SSH_OPTS="-o BatchMode=yes -o ConnectTimeout=10 -p $DEPLOY_PORT -i $SSH_KEY"
REMOTE="$DEPLOY_USER@$DEPLOY_HOST"

# ---------- 运维凭据（不入库、只经 SSH stdin 传递） ----------

CRED="$CONFIG_DIR/keys/maintain.env"
if [ ! -f "$CRED" ]; then
    echo "错误: 缺少运维凭据文件 $CRED" >&2
    echo "      由站点 systemadmin 在「系统管理 → 用户」创建专用运维账号（授予 system.admin），" >&2
    echo "      再把 OPS_USER/OPS_PASS 写入该文件并 chmod 600（keys/ 不入库）。" >&2
    exit 2
fi
perm=$(stat -c %a "$CRED" 2>/dev/null || stat -f %Lp "$CRED" 2>/dev/null || echo "")
case "$perm" in
    600|400) ;;
    '') echo "警告: 无法判定 $CRED 权限，请确认仅本人可读" >&2 ;;
    *) echo "错误: $CRED 权限为 ${perm}，必须 600（运维口令不得被他人读取）" >&2; exit 2 ;;
esac

OPS_USER=""
OPS_PASS=""
line=""
while IFS= read -r line || [ -n "${line:-}" ]; do
    case "$line" in
        ''|'#'*) continue ;;
        OPS_USER=*) OPS_USER=${line#OPS_USER=} ;;
        OPS_PASS=*) OPS_PASS=${line#OPS_PASS=} ;;
        *) echo "错误: $CRED 含未知键（仅允许 OPS_USER/OPS_PASS）: $line" >&2; exit 2 ;;
    esac
done < "$CRED"
# 去掉可选的首尾引号
case "$OPS_USER" in \"*\") OPS_USER=${OPS_USER#\"}; OPS_USER=${OPS_USER%\"} ;; esac
case "$OPS_USER" in \'*\') OPS_USER=${OPS_USER#\'}; OPS_USER=${OPS_USER%\'} ;; esac
case "$OPS_PASS" in \"*\") OPS_PASS=${OPS_PASS#\"}; OPS_PASS=${OPS_PASS%\"} ;; esac
case "$OPS_PASS" in \'*\') OPS_PASS=${OPS_PASS#\'}; OPS_PASS=${OPS_PASS%\'} ;; esac
[ -n "$OPS_USER" ] || die "$CRED 缺少 OPS_USER"
[ -n "$OPS_PASS" ] || die "$CRED 缺少 OPS_PASS"
case "$OPS_USER$OPS_PASS" in
    *[[:cntrl:]]*) die "$CRED 的 OPS_USER/OPS_PASS 含控制字符（会破坏 JSON 请求体）" ;;
esac

# JSON 字符串转义（只处理 \ 与 "；控制字符已在上游拒绝）
json_escape() {
    printf '%s' "$1" | sed -e 's/\\/\\\\/g' -e 's/"/\\"/g'
}
OPS_USER_JSON=$(json_escape "$OPS_USER")
OPS_PASS_JSON=$(json_escape "$OPS_PASS")

# ---------- 远端脚本 ----------

# build_maintain_script <redact> <输出文件>: redact=1 时口令替换为占位符（--dry-run 打印用）。
# 输出文件由调用方先 mktemp（0600）再传入：函数内部中途失败或被信号打断时不会留下
# 没人负责删除的临时文件——调用方的 EXIT/INT/TERM trap 统一清理。
build_maintain_script() {
    _redact=${1:-0}
    _out=$2
    if [ "$_redact" = 1 ]; then
        _pass='***REDACTED***'
    else
        _pass=$OPS_PASS_JSON
    fi
    {
        printf 'SVC_NAME=%q\n' "$SVC_NAME"
        printf 'OPS_USER=%q\n' "$OPS_USER"
        printf 'OPS_USER_JSON=%q\n' "$OPS_USER_JSON"
        printf 'OPS_PASS_JSON=%q\n' "$_pass"
        printf 'CRED_HINT=%q\n' "$CRED"
        printf 'SELECTED=%q\n' "$selected"
        printf 'HOURS=%q\n' "$HOURS"
        printf 'DAYS=%q\n' "$DAYS"
        cat <<'REMOTE'
set -eu
base="https://127.0.0.1"
td=$(mktemp -d)
jar="$td/jar"
trap 'rm -rf "$td"' EXIT
trap 'exit 130' INT TERM

ok=0
warn=0
fail=0

command -v curl >/dev/null 2>&1 || { echo "错误: 服务器缺少 curl（维护动作需要 POST）" >&2; exit 1; }

echo "== 健康门禁（不健康则拒绝执行任何维护动作）=="
svc=$(systemctl is-active "$SVC_NAME" 2>/dev/null || echo inactive)
echo "  服务: $svc"
[ "$svc" = "active" ] || { echo "错误: $SVC_NAME 非 active，拒绝执行维护" >&2; exit 1; }
health=$(curl -sk "$base/api/health" 2>/dev/null || true)
case "$health" in
    *'"status":"ok"'*) echo "  [ok] health: $health" ;;
    *) echo "错误: health 异常（${health:-无响应}），拒绝执行维护" >&2; exit 1 ;;
esac

echo "== 登录运维账号 ${OPS_USER}（短生命周期会话，跑完即登出）=="
# 请求体经 stdin 交给 curl（--data @-）：口令不进 curl 的 argv，服务器上 ps -ef 看不到。
# printf 是 shell 内建，不产生独立进程，也就不会把口令写进任何 argv。
login_body=$(printf '{"username":"%s","password":"%s"}' "$OPS_USER_JSON" "$OPS_PASS_JSON")
code=$(printf '%s' "$login_body" | curl -sk -c "$jar" -o "$td/body" -w '%{http_code}' \
    -H 'Content-Type: application/json' --data @- "$base/api/auth/login" 2>/dev/null || echo 000)
unset login_body
if [ "$code" != "200" ]; then
    echo "错误: 运维账号登录失败（HTTP ${code}）: $(cat "$td/body" 2>/dev/null || echo 无响应)" >&2
    echo "      请确认账号存在、状态 active、未被锁定，且口令与 $CRED_HINT 一致。" >&2
    exit 1
fi
csrf=$(sed -n 's/.*"csrf_token":"\([^"]*\)".*/\1/p' "$td/body")
[ -n "$csrf" ] || { echo "错误: 登录响应缺少 csrf_token" >&2; exit 1; }
echo "  [ok] 已登录"

# call <GET|POST> <path> <body> → HTTP 码写入 stdout，响应体写入 $td/body
call() {
    if [ "$1" = "GET" ]; then
        curl -sk -b "$jar" -c "$jar" -o "$td/body" -w '%{http_code}' "$base$2" 2>/dev/null || echo 000
    else
        curl -sk -b "$jar" -c "$jar" -H "X-CSRF-Token: $csrf" -H 'Content-Type: application/json' \
            -X POST --data "$3" -o "$td/body" -w '%{http_code}' "$base$2" 2>/dev/null || echo 000
    fi
}

dbcheck() { # $1=阶段名
    echo "-- db/check（$1，只读）--"
    code=$(call GET /api/maintenance/db/check "")
    body=$(cat "$td/body" 2>/dev/null || true)
    echo "  HTTP $code"
    echo "  $body"
    [ "$code" = "200" ] || { echo "错误: db/check 失败（HTTP ${code}）" >&2; exit 1; }
    case "$body" in
        *'"healthy":true'*) echo "  [ok] 库完整、外键无违规" ;;
        *) echo "错误: 库体检未通过（integrity/外键异常），拒绝执行破坏性维护" >&2; exit 1 ;;
    esac
}

run_post() { # $1=名称 $2=路径 $3=请求体
    echo "-- $1 --"
    code=$(call POST "$2" "$3")
    body=$(cat "$td/body" 2>/dev/null || true)
    echo "  HTTP $code"
    echo "  $body"
    case "$code" in
        200) echo "  [ok] $1 完成"; ok=$((ok + 1)) ;;
        409) echo "  [skip] $1：数据库忙（有并发写入），可低峰重跑（幂等）"; warn=$((warn + 1)) ;;
        403)
            case "$body" in
                *license_expired_readonly*)
                    echo "  [fail] $1：授权已过期，站点处于只读模式，维护写操作被拒（先续期授权）" >&2 ;;
                *) echo "  [fail] $1：权限不足或 CSRF 校验失败（确认账号具备 system.admin）" >&2 ;;
            esac
            fail=$((fail + 1)) ;;
        401) echo "  [fail] $1：会话失效" >&2; fail=$((fail + 1)) ;;
        *) echo "  [fail] $1：HTTP $code" >&2; fail=$((fail + 1)) ;;
    esac
}

dbcheck "维护前"

echo "== 维护动作（${SELECTED:-无：仅执行 db/check 门禁体检}）=="
# shellcheck disable=SC2086  # 动作名不含空白，按词切分是预期行为
for action in $SELECTED; do
    case "$action" in
        wal-checkpoint) run_post "wal-checkpoint" /api/maintenance/db/wal-checkpoint '{}' ;;
        purge-orphans)  run_post "purge-orphans（older_than_hours=${HOURS}）" \
                            /api/maintenance/uploads/purge-orphans "{\"older_than_hours\":$HOURS}" ;;
        audit-purge)    run_post "audit-purge（older_than_days=${DAYS}）" \
                            /api/maintenance/audit-logs/purge "{\"older_than_days\":$DAYS}" ;;
        search-rebuild) run_post "search-rebuild" /api/maintenance/search/rebuild '{}' ;;
        vacuum)         run_post "vacuum" /api/maintenance/db/vacuum '{}' ;;
        *) echo "错误: 未知动作 $action" >&2; fail=$((fail + 1)) ;;
    esac
done

dbcheck "维护后"

echo "-- 登出 --"
curl -sk -b "$jar" -c "$jar" -H "X-CSRF-Token: $csrf" -H 'Content-Type: application/json' \
    -X POST --data '{}' -o /dev/null "$base/api/auth/logout" >/dev/null 2>&1 || true
echo "  [ok] 会话已销毁"

echo
echo "维护结果: 成功 $ok 项，跳过 $warn 项，失败 $fail 项"
if [ "$fail" -gt 0 ]; then
    echo "维护未完全成功（可重跑，全部动作幂等）"
    exit 1
fi
echo "维护完成（$SVC_NAME 仍在运行；动作明细见上方各步响应）"
REMOTE
    } > "$_out"
}

echo "== site:maintain（${REMOTE}，${SVC_NAME}）=="
echo "动作: ${selected:-无（仅 db/check 门禁体检）}（维护前后各做一次 db/check 体检）"
echo "参数: purge-orphans older_than_hours=${HOURS}；audit-purge older_than_days=$DAYS"
echo "凭据: ${CRED}（OPS_USER=${OPS_USER}，口令不打印）"

LOCAL_SCRIPT=""
cleanup() {
    rc=$?
    if [ -n "$LOCAL_SCRIPT" ]; then rm -f "$LOCAL_SCRIPT"; fi
    exit "$rc"
}
trap cleanup EXIT
# INT/TERM 也要清理：临时脚本里可能有明文口令，不能只靠 EXIT trap
# （被信号打断时 EXIT trap 不保证执行）。
trap 'exit 130' INT
trap 'exit 143' TERM

if [ "$DRY_RUN" = 1 ]; then
    LOCAL_SCRIPT=$(mktemp)
    build_maintain_script 1 "$LOCAL_SCRIPT"
    echo "-- DRY-RUN: 以下为将在 ${REMOTE} 上执行的脚本（口令已打码）--"
    cat "$LOCAL_SCRIPT"
    exit 0
fi

LOCAL_SCRIPT=$(mktemp)
build_maintain_script 0 "$LOCAL_SCRIPT"
ssh $SSH_OPTS "$REMOTE" sh -s < "$LOCAL_SCRIPT"
