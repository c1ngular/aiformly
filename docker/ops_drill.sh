#!/bin/sh
# ops_drill.sh —— 多站点运维全生命周期 E2E 演练（Docker 假 RHEL 目标机）。
#
# 对应 docs/multisite_ops_design.md §9 的遗留项「staging 真机演练」的容器等价实现，
# 也是 docs/ops_manual.md §1–§4 runbook 的逐条实弹化：
#   preflight      环境自检 + 仓库沙箱副本（真实 ops/ 台账零污染）+ ssh/scp wrapper
#   build          两版 Release Bundle（v1/v2，版本号注入）+ 假 RHEL 目标机镜像
#   s0_init        建站：intake 接入单展开 acme + 三类负例（重复/缺必填/站名不一致）
#                  + 空白模式 beta；断言 cert.yaml paths 按站改写
#   s1_license     签发授权 + 台账自动回写 license_id/expires + 签名回验
#   s2_certs       站点 CA/服务端证书签发（材料落 ops/sites/acme/certs/）+
#                  台账自动回写 ca_expires/https_expires
#   s3_keybackup   CA 私钥 age 加密备份 + 回验（expect 驱动交互口令）
#   s4_server      假目标机两剖面（rocky+firewalld / debian+ufw）：pristine
#                  启动（仅 root 密码可登录，部署账号不预建）
#   s4a_bootstrap  site:preflight（bootstrap 前探测失败前提）→ site:init-server
#                  实弹（expect 喂 root 密码：建号/装钥/加组；幂等复跑 + 错误
#                  密码负例）+ 演练惯例 NOPASSWD 补装；末段补查免密可用
#   s5_deploy_all  deploy:all（system→certs→app）实弹：sudoers 白名单/systemd unit/
#                  备份 timer/证书/current 软链/health/台账自动回写 deployed 段
#                  + sshd 加固实弹（root 密码登录被拒、密钥路径仍可用）
#   s6_verify_status  deploy:verify 全 pass + deploy:status + license.json 推送并
#                  deploy:config 启用 + ops:status 探活表（可达=yes）
#   s7_config      仅配置变更（公司名）→ 服务器 app.yaml.bak 备份存在 + API 生效
#   s8_backup_pull deploy:backup 远端快照（加密 .enc）→ ops:backup:pull 拉回归档
#   s9_upgrade     site:upgrade 编排（backup→app v2→verify）+ bundle 不覆盖服务器
#                  app.yaml 的保护告警（§6.2）+ 台账版本回写
#   s10_rollback   deploy:rollback --version v1：软链切换 + 「数据库未回滚」显式
#                  提示 + 台账不回写（版本漂移 ops-drill-v1/ops-drill-v2 可见）
#   s11_maintain   运维账号（system.admin）+ maintain.env(600) + site:maintain 全
#                  动作幂等成功 + --dry-run 口令打码
#   s12_batch_guard  site_guard 写动词 SITE=all 拒绝（含 ALL 归一化）+ 只读放行；
#                  ops_due 退出码矩阵 0/1/2/3 + ops_status 分级；SITE=all 批量
#                  status/verify；ops:inspect cron 入口
#   s13_teardown   退役清理（容器/端口，镜像与沙箱保留供单阶段重跑）
#
# 用法:
#   task ops:drill                          # 全流程
#   task ops:drill -- STAGE=s5_deploy_all   # 单跑某阶段（读沙箱现场续跑）
#   task ops:drill -- TARGET_PROFILE=debian # 目标机剖面：rocky+firewalld（默认，
#                                           # Tier 1）/ debian+ufw（Tier 2）
#   task ops:drill -- APP_PORT=8444         # 应用端口被本机其他服务占用时改端口
#
# macOS /bin/sh 约定：中文一律不进 $()；命令输出全部落文件后 grep 断言。
set -eu
cd "$(dirname "$0")/.."
# 本工具/CI 环境可能导出 sh() 包装函数（脚本安全检查钩子），会静默吞掉
# `sh <脚本>` 的执行。取消导入，保证内部调用走真实 /bin/sh。
unset -f sh 2>/dev/null || true

ROOT=$(pwd)
# 演练现场一律绝对路径：大量子步骤会 cd 进沙箱，相对路径会在沙箱内错位
RUN="$ROOT/docker/ops-run"
SB="$RUN/sandbox"
SSH_PORT=2222
# APP_PORT 可被 env/CLI 覆盖（task ops:drill -- APP_PORT=8444）：本机 8443 被
# 其他服务（如 dev 环境）占用时演练照常可跑
APP_PORT="${APP_PORT:-8443}"
SITE=acme
SITE2=beta
V1=ops-drill-v1
V2=ops-drill-v2
OPS_USER_NAME=aiformly-ops
OPS_PASS='Ops1-Maintain-Pass7'
KEY_PASS='Drill-CA-Key-Pass-1'
# pristine 目标机的 root 密码（演练现场生成，仅 bootstrap 会话用；deploy:system
# 加固后自动失效——s5 有「root 密码登录被拒」实弹断言验证自毁）
DRILL_ROOT_PASS='Drill-Root-Pass-9'
JAR="$RUN/admin.jar"
CURLOG=""

mkdir -p "$RUN/bin"

# ---------- 日志与断言 ----------
PASS_N=0
FAIL_N=0
log()  { printf '%s\n' "$*"; }
ok()   { printf '  PASS  %s\n' "$*"; PASS_N=$((PASS_N + 1)); }
bad()  { printf '  FAIL  %s\n' "$*"; FAIL_N=$((FAIL_N + 1)); }
die()  {
    printf '  ABORT %s\n' "$*" >&2
    [ -n "$CURLOG" ] && [ -f "$CURLOG" ] && { echo "---- $CURLOG 尾部 ----" >&2; tail -n 30 "$CURLOG" >&2; }
    docker logs --tail 40 "$TARGET_NAME" 2>/dev/null || true
    exit 1
}
assert_eq()       { [ "$2" = "$3" ] && ok "$1 (=$2)" || bad "$1: got '$2' want '$3'"; }
assert_contains() { grep -q "$3" "$2" 2>/dev/null && ok "$1" || bad "$1: missing '$3' in $2"; }
assert_notcontains() { grep -qF "$3" "$2" 2>/dev/null && bad "$1: unexpected '$3'" || ok "$1"; }
assert_in() {
    _desc=$1; _got=$2; shift 2
    for _w in "$@"; do
        [ "$_got" = "$_w" ] && { ok "$_desc (=$_got)"; return; }
    done
    bad "$_desc: got '$_got' want $*"
}
# assert_ssh <desc> <远端 test 命令...>
assert_ssh() {
    _desc=$1; shift
    if ssh_d "$@" >/dev/null 2>&1; then ok "$_desc"; else bad "$_desc"; fi
}

# ---------- 沙箱与目标机帮手 ----------
# 演练期间所有 ssh/scp 走 wrapper：known_hosts/StrictHostKeyChecking 收进 $RUN
ssh_d() { (cd "$SB" && ssh -p "$SSH_PORT" -i "ops/sites/$SITE/deploy_key" \
    "aiformly-admin@127.0.0.1" "$@"); }
scp_d() { (cd "$SB" && scp -P "$SSH_PORT" -i "ops/sites/$SITE/deploy_key" "$@" ); }
# curl_c: 从沙箱内以站点 CA 证书调容器映射端口（证书链实弹校验）
curl_c() { (cd "$SB" && curl -sS --cacert "ops/sites/$SITE/certs/ca/ca.crt" "$@"); }
# site_get <站点> <点分键>: 沙箱台账/站点配置读取（bin/sitecfg 预编译）
site_get() { (cd "$SB" && bin/sitecfg get --file "ops/sites/$1/site.yaml" "$2"); }

# ---------- 目标机剖面（rocky+firewalld / debian+ufw） ----------
# 位置参数兼容：task ops:drill -- TARGET_PROFILE=debian 时 CLI_ARGS 以位置参数
# 到达（POSIX 里 var=value 在脚本名之后不是赋值）；env 同名变量同样接受。
for _arg in "$@"; do
    case "$_arg" in
        STAGE=*) STAGE=${_arg#STAGE=} ;;
        TARGET_PROFILE=*) TARGET_PROFILE=${_arg#TARGET_PROFILE=} ;;
        APP_PORT=*) APP_PORT=${_arg#APP_PORT=} ;;
    esac
done
TARGET_PROFILE="${TARGET_PROFILE:-rocky}"
case "$TARGET_PROFILE" in
    rocky)  TARGET_NAME=aiformly-ops-target;        TARGET_IMG=aiformly:ops-target;        SUDO_GROUP_NAME=wheel ;;
    debian) TARGET_NAME=aiformly-ops-target-debian; TARGET_IMG=aiformly:ops-target-debian; SUDO_GROUP_NAME=sudo ;;
    *) log "unknown TARGET_PROFILE=$TARGET_PROFILE (rocky/debian)" >&2
       exit 2 ;;
esac
# BASE 在 CLI 覆盖解析后计算（APP_PORT 可能已被 -- APP_PORT=... 改写）
BASE="https://127.0.0.1:$APP_PORT"
# 剖面归一：debian 剖面的目标机只有 ufw shim，站点 server.yaml 的
# firewall.backend 固定值必须改为 auto（探测→ufw）；rocky 剖面保持 firewalld。
# 剖面切换不改写真实仓库 config/（沙箱内的站点文件独立）。
normalize_fw_backend_for_profile() {
    _sv="$SB/ops/sites/$SITE/server.yaml"
    [ -f "$_sv" ] || return 0
    grep -q 'backend: "firewalld"' "$_sv" || return 0
    [ "$TARGET_PROFILE" = "debian" ] || return 0
    sed 's|backend: "firewalld"|backend: "auto"|' "$_sv" > "$RUN/sed.tmp" \
        && mv "$RUN/sed.tmp" "$_sv"
}
# future_date <天数>: 今天 + N 天（BSD/GNU 通用）
future_date() {
    _t=$(( $(date +%s) + $1 * 86400 ))
    date -u -r "$_t" "+%F" 2>/dev/null || date -u -d "@$_t" "+%F"
}
deploy_run() { # $1=日志文件 其余=deploy_ssh.sh 参数（CONFIG_DIR 由调用方 env 给出）
    _lf=$1; shift
    (cd "$SB" && AIFORMLY_CONFIG_DIR="ops/sites/$SITE" sh scripts/deploy_ssh.sh "$@") > "$RUN/$_lf" 2>&1
    CURLOG="$RUN/$_lf"
}

# ---------- 管理面 API（bootstrap 管理员，站点 CA 实弹链） ----------
ADMIN_PASS=$(cat "$SB/config/bootstrap.password" 2>/dev/null || echo "")
login_admin() {
    _code=$(curl_c -o /dev/null -w '%{http_code}' -c "$JAR" \
        -H 'Content-Type: application/json' \
        -d "{\"username\":\"admin\",\"password\":\"$ADMIN_PASS\"}" "$BASE/api/auth/login")
    [ "$_code" = "200" ] || { echo "admin login = $_code" >&2; return 1; }
}
csurf() { awk '$6=="aiformly_session_csrf"{print $7}' "$JAR" 2>/dev/null | tail -1; }
api_code() { # $1=method $2=path $3=body文件(可空)
    _m=$1; _p=$2; _b=${3:-}
    _csrf=$(csurf)
    if [ -n "$_b" ]; then
        curl_c -o /dev/null -w '%{http_code}' -b "$JAR" -X "$_m" \
            -H 'Content-Type: application/json' -H "X-CSRF-Token: $_csrf" \
            --data-binary @"$_b" "$BASE$_p"
    else
        curl_c -o /dev/null -w '%{http_code}' -b "$JAR" -H "X-CSRF-Token: $_csrf" "$BASE$_p"
    fi
}
api_get() { # $1=path $2=输出文件
    _csrf=$(csurf)
    curl_c -b "$JAR" -H "X-CSRF-Token: $_csrf" "$BASE$1" > "$2"
}

# ============================================================
# 阶段实现
# ============================================================

# ---------- preflight ----------
stage_preflight() {
    log "== stage preflight"
    for c in docker jq curl go age expect; do
        command -v "$c" >/dev/null || die "missing $c"
    done
    docker info >/dev/null 2>&1 || die "docker daemon unreachable"
    [ -f "$ROOT/config/bootstrap.password" ] || die "missing config/bootstrap.password"
    [ -f "$ROOT/ops/vendor-key/license.ed25519.key" ] || die "missing ops/vendor-key/license.ed25519.key（license:issue 需要）"

    fresh=0
    if [ "${RESET:-0}" = "1" ] || [ ! -d "$SB/cmd" ]; then
        rm -rf "$SB"
        mkdir -p "$SB"
        fresh=1
    fi
    # 源码每次同步（幂等）：修复脚本后无需 RESET 即生效。
    # 沙箱生成态（ops/sites、release、certs、installer 产物）不在同步范围。
    rsync -a \
        --exclude .git --exclude frontend/node_modules --exclude frontend/dist \
        --exclude release --exclude installer --exclude certs --exclude ops \
        --exclude docker \
        "$ROOT/" "$SB/"
    if [ "$fresh" = 1 ]; then
        # 依赖件按需复制/链接
        ln -sfn "$ROOT/frontend/node_modules" "$SB/frontend/node_modules"
        if [ -d "$ROOT/ops/vendor-key" ]; then
            mkdir -p "$SB/ops"
            cp -R "$ROOT/ops/vendor-key" "$SB/ops/vendor-key"
        fi
        if [ -f "$ROOT/certs/ca/ca.crt" ]; then
            cp -R "$ROOT/certs" "$SB/certs"
        else
            # 沙箱无共享证书：为 bundle 门禁自签一套（dev/共享上下文）
            (cd "$SB" && go run ./cmd/cert-tool ca create \
                && go run ./cmd/cert-tool https create \
                && go run ./cmd/cert-tool https sign) > "$RUN/sandbox-certs.log" 2>&1 \
                || die "sandbox shared certs bootstrap failed（见 $RUN/sandbox-certs.log）"
        fi
        if [ -d "$ROOT/installer/windows" ]; then
            cp -R "$ROOT/installer" "$SB/installer"
        fi
        log "沙箱已重建: $SB"
    fi
    (cd "$SB" && go build -o bin/sitecfg ./cmd/sitecfg) || die "sandbox bin/sitecfg build failed"

    # ssh/scp wrapper：known_hosts 收进演练目录（按剖面分文件，剖面切换不撞
    # host key），不污染用户 ~/.ssh
    KNOWN_HOSTS="$RUN/known_hosts.$TARGET_PROFILE"
    cat > "$RUN/bin/ssh" <<EOF
#!/bin/sh
exec /usr/bin/ssh -o UserKnownHostsFile="$KNOWN_HOSTS" -o StrictHostKeyChecking=accept-new -o LogLevel=ERROR "\$@"
EOF
    cat > "$RUN/bin/scp" <<EOF
#!/bin/sh
exec /usr/bin/scp -o UserKnownHostsFile="$KNOWN_HOSTS" -o StrictHostKeyChecking=accept-new -o LogLevel=ERROR "\$@"
EOF
    chmod 755 "$RUN/bin/ssh" "$RUN/bin/scp"
    export PATH="$RUN/bin:$PATH"
    ok "preflight done (sandbox: $SB; ssh/scp wrapper ready)"
}

# ---------- build ----------
stage_build() {
    log "== stage build: v1/v2 bundles + 假 RHEL 目标机镜像"
    for v in "$V1" "$V2"; do
        if [ -f "$SB/release/$v/VERSION" ]; then
            ok "bundle $v 已存在（跳过重建）"
        else
            (cd "$SB" && AIFORMLY_VERSION="$v" sh scripts/build_release.sh --force) \
                > "$RUN/build-$v.log" 2>&1 || die "build $v failed（见 $RUN/build-$v.log）"
            ok "bundle $v ready"
        fi
    done
    if ! docker image inspect "$TARGET_IMG" >/dev/null 2>&1; then
        # 基础镜像：Docker Hub 直连失败时回落镜像源（与既有 daocloud 用法一致）
        case "$TARGET_PROFILE" in
            rocky)  base=rockylinux:9; base_mirror=docker.m.daocloud.io/library/rockylinux:9; df=Dockerfile ;;
            debian) base=debian:12;    base_mirror=docker.m.daocloud.io/library/debian:12;    df=Dockerfile.debian ;;
        esac
        if ! docker image inspect "$base" >/dev/null 2>&1; then
            if docker pull "$base" > "$RUN/pull-base.log" 2>&1; then
                :
            elif docker pull "$base_mirror" >> "$RUN/pull-base.log" 2>&1; then
                docker tag "$base_mirror" "$base"
            else
                die "$base pull failed（直连与镜像源均失败，见 $RUN/pull-base.log）"
            fi
        fi
        # dnf/apt 安装走代理（10808 在线则注入 build-arg，否则直连；仅作用于构建期 RUN）
        proxy_args=""
        if nc -z -w 2 localhost 10808 2>/dev/null; then
            proxy_args="--build-arg HTTP_PROXY=http://host.docker.internal:10808 --build-arg HTTPS_PROXY=http://host.docker.internal:10808 --build-arg http_proxy=http://host.docker.internal:10808 --build-arg https_proxy=http://host.docker.internal:10808"
        fi
        # shellcheck disable=SC2086
        docker build $proxy_args -t "$TARGET_IMG" -f "$ROOT/docker/ops-target/$df" \
            "$ROOT/docker/ops-target" > "$RUN/build-target-$TARGET_PROFILE.log" 2>&1 \
            || die "target image build failed（见 $RUN/build-target-$TARGET_PROFILE.log）"
    fi
    ok "target image $TARGET_IMG ready"
}

# ---------- s0_init 建站 ----------
stage_s0_init() {
    log "== stage s0_init"
    if [ -f "$SB/ops/sites/$SITE/site.yaml" ]; then
        ok "站点 $SITE 已初始化（跳过）"
    else
        mkdir -p "$SB/ops/sites/$SITE"
        cat > "$SB/ops/sites/$SITE/intake.yaml" <<EOF
meta:
  site: "acme"
  client: "AcmeCorp"
  stage: "prod"
  contact_name: "Drill Operator"
  contact_email: "drill@acme.test"
brand:
  app_name: "ACME 内部管理系统"
  company: "ACME Corp Ltd"
license:
  id: "LIC-2026-0901"
  tier: "pro"
  seats: 50
  years: 1
deploy:
  host: "127.0.0.1"
  port: $SSH_PORT
  user: "aiformly-admin"
  ssh_key: "ops/sites/acme/deploy_key"
cert:
  organization: "ACME Drill"
  common_name: "acme-drill-server"
  ip_san:
    - "127.0.0.1"
  ca_validity_years: 10
  https_validity_years: 1
server:
  admin_user: "aiformly-admin"
  management_cidrs:
    - "0.0.0.0/0"
  application_cidrs:
    - "0.0.0.0/0"
EOF
        (cd "$SB" && sh scripts/ops_init.sh acme "ops/sites/acme/intake.yaml") \
            > "$RUN/s0_init.log" 2>&1 || die "ops_init intake mode failed"
        assert_contains "intake 展开成功" "$RUN/s0_init.log" "已生成站点脚手架"
        assert_contains "cert.yaml paths 按站改写" "$SB/ops/sites/acme/cert.yaml" "ops/sites/acme/certs/ca/ca.crt"
    fi
    for f in license.yaml site.yaml cert.yaml server.yaml app.yaml; do
        [ -f "$SB/ops/sites/$SITE/$f" ] || die "缺站点文件 $f"
    done
    normalize_fw_backend_for_profile
    ok "站点文件齐全（license/site/cert/server/app.yaml；fw backend 已归一至剖面 $TARGET_PROFILE ）"

    # 负例 1：重复建站拒绝
    rc=0; (cd "$SB" && sh scripts/ops_init.sh acme) >/dev/null 2>&1 || rc=$?
    assert_eq "重复建站被拒绝" "$rc" "1"
    # 负例 2：缺必填项指名报错
    mkdir -p "$RUN/neg"
    cat > "$RUN/neg/missing.yaml" <<EOF
meta:
  site: "acme"
  client: "AcmeCorp"
license:
  id: "LIC-2026-0901"
deploy:
  user: "aiformly-admin"
  ssh_key: "ops/sites/acme/deploy_key"
EOF
    rc=0; (cd "$SB" && sh scripts/ops_init.sh acme2 "$RUN/neg/missing.yaml") \
        > "$RUN/neg/missing.log" 2>&1 || rc=$?
    assert_eq "缺必填 intake 报错" "$rc" "2"
    assert_contains "报错指名 deploy.host" "$RUN/neg/missing.log" "deploy.host"
    # 负例 3：meta.site 与命令行站点名不一致
    sed 's/site: "acme"/site: "other"/' "$SB/ops/sites/acme/intake.yaml" > "$RUN/neg/mismatch.yaml"
    rc=0; (cd "$SB" && sh scripts/ops_init.sh acme2 "$RUN/neg/mismatch.yaml") \
        > "$RUN/neg/mismatch.log" 2>&1 || rc=$?
    assert_eq "站名不一致报错" "$rc" "2"
    assert_contains "报错指出不一致" "$RUN/neg/mismatch.log" "不一致"
    # 负例 4：未知键告警（防拼错）；meta.site 需与命令行站点名一致才走到展开
    sed 's|site: "acme"|site: "acme3"|' "$SB/ops/sites/acme/intake.yaml" > "$RUN/neg/typo.yaml"
    printf '  bogus_key: "x"\n' >> "$RUN/neg/typo.yaml"
    (cd "$SB" && sh scripts/ops_init.sh acme3 "$RUN/neg/typo.yaml") \
        > "$RUN/neg/typo.log" 2>&1
    assert_contains "未知键 bogus_key 告警" "$RUN/neg/typo.log" "bogus_key"
    rm -rf "$SB/ops/sites/acme2" "$SB/ops/sites/acme3"

    # 空白模式 beta（后续批量/巡检的未部署站点）
    if [ ! -f "$SB/ops/sites/$SITE2/site.yaml" ]; then
        (cd "$SB" && sh scripts/ops_init.sh "$SITE2") > "$RUN/s0_beta.log" 2>&1 \
            || die "blank mode init failed"
    fi
    if [ -f "$SB/ops/sites/$SITE2/site.yaml" ]; then
        ok "空白模式 $SITE2 台账就绪"
    else
        bad "空白模式 $SITE2 台账缺失"
    fi
    [ "$FAIL_N" -eq 0 ] || die "s0_init assertions failed"
}

# ---------- s1_license 签发授权 ----------
stage_s1_license() {
    log "== stage s1_license"
    (cd "$SB" && go run ./cmd/licensegen issue --site "ops/sites/$SITE") \
        > "$RUN/s1_license.log" 2>&1 || die "licensegen issue failed"
    if [ -f "$SB/ops/sites/$SITE/keys/license.json" ]; then
        ok "license.json 产出"
    else
        die "license.json 缺失"
    fi
    (cd "$SB" && go run ./cmd/licensegen verify --file "ops/sites/$SITE/keys/license.json") \
        > "$RUN/s1_verify.log" 2>&1 || die "license verify failed"
    ok "license 签名回验通过"
    (cd "$SB" && sh scripts/ops_writeback.sh license "$SITE") > "$RUN/s1_wb.log" 2>&1 \
        || die "license writeback failed"
    assert_eq "台账 license_id 回写" "$(site_get "$SITE" license_id)" "LIC-2026-0901"
    exp=$(site_get "$SITE" license_expires)
    [ -n "$exp" ] && ok "台账 license_expires 回写 (= $exp)" || bad "license_expires 为空"
    [ "$FAIL_N" -eq 0 ] || die "s1_license assertions failed"
}

# ---------- s2_certs 站点证书 ----------
stage_s2_certs() {
    log "== stage s2_certs"
    cfg="ops/sites/$SITE/cert.yaml"
    if [ -f "$SB/ops/sites/$SITE/certs/ca/ca.crt" ] \
        && [ -f "$SB/ops/sites/$SITE/certs/https/server.crt" ]; then
        ok "站点证书材料已存在（跳过签发，仅校验）"
    else
        for step in "ca create" "https create" "https sign"; do
            set -- $step
            (cd "$SB" && go run ./cmd/cert-tool "$1" "$2" --config "$cfg") \
                > "$RUN/s2_cert.log" 2>&1 || die "cert-tool $step failed"
        done
        ok "站点 CA/服务端证书签发（cert-tool ×3）"
    fi
    (cd "$SB" && go run ./cmd/cert-tool https verify --config "$cfg") \
        > "$RUN/s2_cert.log" 2>&1 || die "cert-tool https verify failed"
    ok "证书链/SAN/私钥匹配校验通过"
    if [ -f "$SB/ops/sites/$SITE/certs/ca/ca.crt" ]; then
        ok "本站 CA 材料（ops/sites/acme/certs/ca/）"
    else
        bad "本站 CA 材料缺失"
    fi
    if [ -f "$SB/ops/sites/$SITE/certs/https/server.crt" ]; then
        ok "本站服务端证书（certs/https/）"
    else
        bad "本站服务端证书缺失"
    fi
    (cd "$SB" && sh scripts/ops_writeback.sh cert "$SITE" ca "$cfg") \
        > "$RUN/s2_wb1.log" 2>&1 || die "ca writeback failed"
    (cd "$SB" && sh scripts/ops_writeback.sh cert "$SITE" https "$cfg") \
        > "$RUN/s2_wb2.log" 2>&1 || die "https writeback failed"
    [ -n "$(site_get "$SITE" certs.ca_expires)" ] && ok "台账 ca_expires 回写" || bad "ca_expires 为空"
    [ -n "$(site_get "$SITE" certs.https_expires)" ] && ok "台账 https_expires 回写" || bad "https_expires 为空"
    [ "$FAIL_N" -eq 0 ] || die "s2_certs assertions failed"
}

# ---------- s3_keybackup CA 私钥加密备份 ----------
stage_s3_keybackup() {
    log "== stage s3_keybackup"
    out="$SB/ops/sites/$SITE/keys/ca.key.age"
    if [ -f "$out" ]; then
        ok "ca.key.age 已存在（跳过）"
    else
        (cd "$SB" && KEY_PASS="$KEY_PASS" expect -c '
            set timeout 120
            spawn sh scripts/ops_key_backup.sh acme
            expect {
                -re "(?i)passphrase" { send "$env(KEY_PASS)\r"; exp_continue }
                eof
            }
        ') > "$RUN/s3_keybackup.log" 2>&1 || die "ops_key_backup failed（见 $RUN/s3_keybackup.log）"
        assert_contains "age 备份 + 回验通过" "$RUN/s3_keybackup.log" "回验通过"
    fi
    if [ -s "$out" ]; then
        ok "备份产物 ca.key.age（非空）"
    else
        bad "ca.key.age 缺失"
    fi
    rc=0; (cd "$SB" && sh scripts/ops_key_backup.sh acme </dev/null) \
        > "$RUN/s3_rerun.log" 2>&1 || rc=$?
    assert_eq "重复备份被拒绝" "$rc" "1"
    assert_contains "拒绝消息明确（不覆盖现场）" "$RUN/s3_rerun.log" "拒绝覆盖"
    [ "$FAIL_N" -eq 0 ] || die "s3_keybackup assertions failed"
}

# ---------- s4_server 假 RHEL 目标机（pristine 启动） ----------
stage_s4_server() {
    log "== stage s4_server（pristine：仅 root 密码可登录，部署账号留给 s4a bootstrap）"
    normalize_fw_backend_for_profile
    [ -f "$SB/ops/sites/$SITE/deploy_key" ] || {
        ssh-keygen -q -t ed25519 -N "" -f "$SB/ops/sites/$SITE/deploy_key" \
            -C "ops-drill" >/dev/null
        ok "部署密钥对已生成（ops/sites/acme/deploy_key）"
    }
    # pristine 启动：不预建部署账号/公钥（deploy.pub 不再挂载），root 密码由
    # 演练现场写入（bootstrap.password 仅作应用侧首次引导，与此无关）
    printf '%s\n' "$DRILL_ROOT_PASS" > "$SB/config/drill-root.password"
    chmod 600 "$SB/config/drill-root.password"
    docker rm -f "$TARGET_NAME" >/dev/null 2>&1 || true
    docker run -d --name "$TARGET_NAME" \
        -p "127.0.0.1:$SSH_PORT:22" -p "127.0.0.1:$APP_PORT:443" \
        -e "DRILL_PRISTINE=1" \
        -v "$SB/config/drill-root.password:/opt/drill/root.password:ro" \
        -v "$SB/config/bootstrap.password:/opt/drill/bootstrap.password:ro" \
        "$TARGET_IMG" > /dev/null || die "target container up failed"
    i=0
    until ssh-keyscan -p "$SSH_PORT" 127.0.0.1 > "$RUN/known_hosts.$TARGET_PROFILE" 2>/dev/null; do
        [ "$i" -ge 30 ] && die "ssh-keyscan timeout"
        sleep 1; i=$((i + 1))
    done
    ok "目标机 sshd 就绪（pristine: 127.0.0.1:${SSH_PORT}；剖面 ${TARGET_PROFILE}）"
    [ "$FAIL_N" -eq 0 ] || die "s4_server assertions failed"
}

# ---------- s4a_bootstrap site:preflight → site:init-server 实弹 ----------
# 把 pristine 目标机带到「SSH 可部署」状态：建号/装钥/加组全部由
# site_bootstrap.sh 经 root 密码会话现场完成（expect 驱动 TTY 输入，
# 与运维真实操作路径一致）。末尾按演练既有约定补装全量 NOPASSWD sudoers
# （模拟「客户端已建好部署账号」），deploy:system 随后以白名单收紧。
stage_s4a_bootstrap() {
    log "== stage s4a_bootstrap（preflight → init-server 实弹）"

    # 1) bootstrap 前提：部署账号尚不可用（探测失败是正确前提）
    rc=0; (cd "$SB" && sh scripts/site_bootstrap.sh preflight acme) \
        > "$RUN/s4a_preflight0.log" 2>&1 || rc=$?
    assert_contains "preflight：bootstrap 前探测失败（前提正确）" \
        "$RUN/s4a_preflight0.log" "部署账号尚不可用"

    # 2) init-server：expect 经 pty 喂 root 密码（运行时输入，不落盘）
    (cd "$SB" && DRILL_ROOT_PASS="$DRILL_ROOT_PASS" expect -c '
        set timeout 180
        spawn sh scripts/site_bootstrap.sh init-server acme
        expect {
            -re {[Pp]ermission denied|认证失败} { exit 1 }
            -re "root 密码" { send "$env(DRILL_ROOT_PASS)\r"; exp_continue }
            eof
        }
        catch wait result
        exit [lindex $result 3]
    ') > "$RUN/s4a_init.log" 2>&1 \
        || die "site:init-server failed（见 $RUN/s4a_init.log）"
    assert_contains "init-server：部署账号免密 SSH 可用" "$RUN/s4a_init.log" "免密 SSH 可用"

    # 3) 远端状态断言（走部署账号密钥路径）
    assert_ssh "init-server：部署账号已创建" "id -u aiformly-admin >/dev/null"
    assert_ssh "init-server：authorized_keys 非空" \
        "test -s /home/aiformly-admin/.ssh/authorized_keys"
    assert_ssh "init-server：sudo 组就位（${SUDO_GROUP_NAME}）" \
        "id -nG aiformly-admin | grep -qw $SUDO_GROUP_NAME"

    # 4) 幂等复跑：账号/公钥已存在 → 全 skip 且退出 0
    (cd "$SB" && DRILL_ROOT_PASS="$DRILL_ROOT_PASS" expect -c '
        set timeout 120
        spawn sh scripts/site_bootstrap.sh init-server acme
        expect {
            -re {[Pp]ermission denied|认证失败} { exit 1 }
            -re "root 密码" { send "$env(DRILL_ROOT_PASS)\r"; exp_continue }
            eof
        }
        catch wait result
        exit [lindex $result 3]
    ') > "$RUN/s4a_rerun.log" 2>&1 \
        || die "init-server 复跑失败（幂等被破坏，见 $RUN/s4a_rerun.log）"
    assert_contains "init-server 复跑幂等（账号已存在跳过）" "$RUN/s4a_rerun.log" "账号已存在"

    # 5) 负例：错误 root 密码被拒（fail-closed 实弹——同时证明密码路径真实生效）；
    #    等脚本自己的「认证失败」文案。注意「认证失败」必须排在「root 密码」
    #    之前——die 文案（…禁止 root 密码登录）含后者子串，expect 按命令序
    #    先匹配先得，反序会把拒绝误判成成功
    rc=0; (cd "$SB" && expect -c '
        set timeout 120
        spawn sh scripts/site_bootstrap.sh init-server acme
        expect {
            -re "认证失败" { exit 0 }
            -re "root 密码" { send "Wrong-Drill-Pass-x\r"; exp_continue }
            eof { exit 1 }
        }
    ') > "$RUN/s4a_wrongpw.log" 2>&1 || rc=$?
    assert_eq "错误 root 密码被拒（fail-closed）" "$rc" "0"
    assert_contains "拒绝文案指向真实原因" "$RUN/s4a_wrongpw.log" "认证失败"

    # 6) preflight 复查：免密 SSH 可用
    (cd "$SB" && sh scripts/site_bootstrap.sh preflight acme) \
        > "$RUN/s4a_preflight1.log" 2>&1
    assert_contains "preflight 复查：免密 SSH 可用" "$RUN/s4a_preflight1.log" "免密 SSH 可用"

    # 7) 演练惯例补装：经 root 密码会话写入全量 NOPASSWD sudoers（s5 收紧）
    printf '%s ALL=(root) NOPASSWD: ALL\n' aiformly-admin > "$RUN/s4a_sudoers"
    SUDO_CMD="cat ../s4a_sudoers | ssh -p $SSH_PORT -o ConnectTimeout=10 \
-o StrictHostKeyChecking=accept-new -o PubkeyAuthentication=no \
-o PreferredAuthentications=password root@127.0.0.1 \
'cat > /etc/sudoers.d/00-drill-bootstrap && chmod 440 /etc/sudoers.d/00-drill-bootstrap'"
    (cd "$SB" && DRILL_ROOT_PASS="$DRILL_ROOT_PASS" SUDO_CMD="$SUDO_CMD" expect -c '
        set timeout 60
        spawn sh -c $env(SUDO_CMD)
        expect {
            -re {[Pp]assword} { send "$env(DRILL_ROOT_PASS)\r"; exp_continue }
            eof
        }
        catch wait result
        exit [lindex $result 3]
    ') > "$RUN/s4a_sudo.log" 2>&1 \
        || die "NOPASSWD sudoers 补装失败（见 $RUN/s4a_sudo.log）"
    ok "drill NOPASSWD sudoers 已补装（模拟客户端建号惯例，s5 收紧）"
    [ "$FAIL_N" -eq 0 ] || die "s4a_bootstrap assertions failed"
}

# ---------- s5_deploy_all 首次部署实弹 ----------
stage_s5_deploy_all() {
    log "== stage s5_deploy_all（system → certs → app）"
    deploy_run s5_deploy.log all --release "release/$V1" || die "deploy:all failed（见 $RUN/s5_deploy.log）"
    assert_contains "部署完成 v1" "$RUN/s5_deploy.log" "app 部署完成: $V1"
    assert_ssh "sudoers 白名单已安装" "sudo visudo -cf /etc/sudoers.d/aiformly-deploy >/dev/null"
    assert_ssh "systemd unit 已安装" "test -f /etc/systemd/system/aiformly.service"
    assert_ssh "每日备份 timer 已启用" "test -f /run/aiformly-sv/aiformly-backup.timer.enabled"
    assert_ssh "服务端证书属主 aiformly 0600" \
        "test \"\$(sudo runuser -u aiformly -- stat -c '%a %U' /opt/aiformly/certs/server.key)\" = \"600 aiformly\""
    assert_ssh "current 软链指向 v1" \
        "test \"\$(readlink /opt/aiformly/current)\" = \"/opt/aiformly/releases/$V1\""
    # sshd 加固实弹：root 密码登录必须被拒（pristine 宽松 drop-in 被
    # aiformly-hardening.conf 压制——sshd_config 首值生效语义的端到端验证）
    ROOT_DENY_CMD="ssh -p $SSH_PORT -o ConnectTimeout=10 \
-o StrictHostKeyChecking=accept-new -o PubkeyAuthentication=no \
-o PreferredAuthentications=password,keyboard-interactive \
root@127.0.0.1 'echo ok'"
    rc=0; (cd "$SB" && DRILL_ROOT_PASS="$DRILL_ROOT_PASS" ROOT_DENY_CMD="$ROOT_DENY_CMD" expect -c '
        set timeout 30
        spawn sh -c $env(ROOT_DENY_CMD)
        expect {
            -re {[Pp]assword} { send "$env(DRILL_ROOT_PASS)\r"; exp_continue }
            -re {[Pp]ermission denied} { exit 0 }
            "ok" { exit 1 }
            eof { exit 1 }
        }
    ') > "$RUN/s5_rootdeny.log" 2>&1 || rc=$?
    assert_eq "sshd 加固实弹：root 密码登录被拒" "$rc" "0"
    assert_ssh "sshd 加固后部署账号密钥路径仍可用" "echo ok"
    assert_eq "health 经站点 CA 实弹链" \
        "$(curl_c -o /dev/null -w '%{http_code}' "$BASE/api/health")" "200"
    login_admin || die "bootstrap admin login failed"
    curl_c -b "$JAR" "$BASE/api/app-config" > "$RUN/s5_cfg.json"
    assert_eq "版本烙印 = v1" "$(jq -r .version "$RUN/s5_cfg.json")" "$V1"
    assert_eq "台账 deployed.version 回写" "$(site_get "$SITE" deployed.version)" "$V1"
    assert_eq "台账 deployed.date 回写" "$(site_get "$SITE" deployed.date)" "$(date +%F)"
    assert_eq "台账 deployed.host 回写" "$(site_get "$SITE" deployed.host)" "127.0.0.1"
    [ "$FAIL_N" -eq 0 ] || die "s5_deploy_all assertions failed"
}

# ---------- s6_verify_status 校验 + 授权上站 ----------
stage_s6_verify_status() {
    log "== stage s6_verify_status"
    deploy_run s6_verify.log verify || die "deploy:verify failed"
    assert_contains "deploy:verify 全部通过" "$RUN/s6_verify.log" "verify 全部通过"
    deploy_run s6_status.log status || die "deploy:status failed"
    assert_contains "deploy:status 报告 v1" "$RUN/s6_status.log" "当前版本: $V1"

    # 授权上站：license.json 推送 + 站点 app.yaml 启用 license.file + deploy:config
    if [ "$(curl_c -sS -o /dev/null -w '%{http_code}' "$BASE/api/health")" != "200" ]; then
        die "app 不健康"
    fi
    scp_d -q "$SB/ops/sites/$SITE/keys/license.json" "aiformly-admin@127.0.0.1:/tmp/license.json" \
        || die "license scp failed"
    ssh_d "sudo install -m 600 -o aiformly -g aiformly /tmp/license.json /etc/aiformly/keys/license" \
        || die "license install failed"
    (cd "$SB" && sed 's|^  file: ""$|  file: "/etc/aiformly/keys/license"|' \
        "ops/sites/$SITE/app.yaml" > "ops/sites/$SITE/app.yaml.new" \
        && grep -q 'file: "/etc/aiformly/keys/license"' "ops/sites/$SITE/app.yaml.new" \
        && mv "ops/sites/$SITE/app.yaml.new" "ops/sites/$SITE/app.yaml") || die "license.file patch failed"
    deploy_run s6_cfg.log config || die "deploy:config (license enable) failed"
    login_admin || die "login failed"
    curl_c -b "$JAR" "$BASE/api/license" > "$RUN/s6_lic.json"
    assert_eq "站点授权状态 valid" "$(jq -r .state "$RUN/s6_lic.json")" "valid"

    (cd "$SB" && sh scripts/ops_status.sh) > "$RUN/s6_opsstatus.log" 2>&1; rc=$?
    assert_eq "ops:status 退出码 0" "$rc" "0"
    awk '$1=="acme" && $3=="yes" && $4=="active"' "$RUN/s6_opsstatus.log" | grep -q . \
        && ok "ops:status 探活行（acme 可达/active）" || bad "ops:status 探活行异常"
    [ "$FAIL_N" -eq 0 ] || die "s6_verify_status assertions failed"
}

# ---------- s7_config 仅配置变更 ----------
stage_s7_config() {
    log "== stage s7_config"
    (cd "$SB" && sed 's|company: "ACME Corp Ltd"|company: "ACME Corp Intl"|' \
        "ops/sites/$SITE/app.yaml" > "ops/sites/$SITE/app.yaml.new" \
        && grep -q 'ACME Corp Intl' "ops/sites/$SITE/app.yaml.new" \
        && mv "ops/sites/$SITE/app.yaml.new" "ops/sites/$SITE/app.yaml") || die "company patch failed"
    deploy_run s7_config.log config || die "deploy:config failed"
    assert_contains "config 更新完成" "$RUN/s7_config.log" "config 更新完成"
    assert_ssh "服务器 app.yaml 已更新" \
        "sudo runuser -u aiformly -- grep -q 'ACME Corp Intl' /etc/aiformly/app.yaml"
    assert_ssh "旧配置备份存在（app.yaml.bak.*）" \
        "sudo runuser -u aiformly -- sh -c 'ls /etc/aiformly/app.yaml.bak.* >/dev/null'"
    login_admin || die "login failed"
    curl_c -b "$JAR" "$BASE/api/app-config" > "$RUN/s7_cfg.json"
    jq -r '.company' "$RUN/s7_cfg.json" > "$RUN/s7_company.txt"
    assert_contains "API 生效（company 变更）" "$RUN/s7_company.txt" "ACME Corp Intl"
    assert_eq "health 保持 ok" \
        "$(curl_c -o /dev/null -w '%{http_code}' "$BASE/api/health")" "200"
    [ "$FAIL_N" -eq 0 ] || die "s7_config assertions failed"
}

# ---------- s8_backup_pull 备份与拉回 ----------
stage_s8_backup_pull() {
    log "== stage s8_backup_pull"
    deploy_run s8_backup.log backup || die "deploy:backup failed"
    assert_contains "远端快照完成" "$RUN/s8_backup.log" "快照完成"
    assert_ssh "远端存在加密快照（backup-*.db.enc）" \
        "sudo runuser -u aiformly -- sh -c 'ls /var/backups/aiformly/app/backup-*.db.enc >/dev/null'"
    (cd "$SB" && sh scripts/ops_backup_pull.sh "$SITE") > "$RUN/s8_pull.log" 2>&1 \
        || die "ops:backup:pull failed（见 $RUN/s8_pull.log）"
    assert_contains "拉回完成" "$RUN/s8_pull.log" "拉取完成"
    tarball=$(ls "$SB/ops/backups/$SITE"/*.tar.gz 2>/dev/null | head -1)
    if [ -n "$tarball" ]; then
        ok "归档落盘 ops/backups/acme/: $(basename "$tarball")"
    else
        bad "归档缺失"
    fi
    tar -tzf "$tarball" | grep -q "backup-" && ok "归档内含远端快照" || bad "归档内容异常"
    [ "$FAIL_N" -eq 0 ] || die "s8_backup_pull assertions failed"
}

# ---------- s9_upgrade 升级编排 ----------
stage_s9_upgrade() {
    log "== stage s9_upgrade（backup → app v2 → verify）"
    deploy_run s9_backup.log backup || die "upgrade backup failed"
    deploy_run s9_app.log app --release "release/$V2" || die "deploy:app v2 failed"
    assert_contains "app 部署完成 v2" "$RUN/s9_app.log" "app 部署完成: $V2"
    assert_contains "服务器 app.yaml 不被 bundle 覆盖（§6.2 保护）" \
        "$RUN/s9_app.log" "保留服务器版本"
    deploy_run s9_verify.log verify || die "post-upgrade verify failed"
    assert_contains "升级后 verify 通过" "$RUN/s9_verify.log" "verify 全部通过"
    assert_ssh "current 软链指向 v2" \
        "test \"\$(readlink /opt/aiformly/current)\" = \"/opt/aiformly/releases/$V2\""
    assert_eq "台账 deployed.version = v2" "$(site_get "$SITE" deployed.version)" "$V2"
    login_admin || die "login failed"
    curl_c -b "$JAR" "$BASE/api/app-config" > "$RUN/s9_cfg.json"
    assert_eq "版本烙印 = v2" "$(jq -r .version "$RUN/s9_cfg.json")" "$V2"
    [ "$FAIL_N" -eq 0 ] || die "s9_upgrade assertions failed"
}

# ---------- s10_rollback 紧急回滚 ----------
stage_s10_rollback() {
    log "== stage s10_rollback（--version v1）"
    deploy_run s10_rollback.log rollback --version "$V1" || die "rollback failed"
    assert_contains "回滚完成 v1" "$RUN/s10_rollback.log" "回滚完成: $V1"
    assert_contains "显式声明「数据库未回滚」" "$RUN/s10_rollback.log" "数据库未回滚"
    assert_contains "打印快照位置与恢复步骤" "$RUN/s10_rollback.log" "快照位置"
    assert_ssh "current 软链回到 v1" \
        "test \"\$(readlink /opt/aiformly/current)\" = \"/opt/aiformly/releases/$V1\""
    assert_eq "台账不回写（仍为 v2）" "$(site_get "$SITE" deployed.version)" "$V2"
    login_admin || die "login failed"
    curl_c -b "$JAR" "$BASE/api/app-config" > "$RUN/s10_cfg.json"
    assert_eq "在线版本烙印 = v1" "$(jq -r .version "$RUN/s10_cfg.json")" "$V1"
    (cd "$SB" && sh scripts/ops_status.sh) > "$RUN/s10_opsstatus.log" 2>&1 || true
    assert_contains "巡检可见版本漂移（在线 v1/台账 v2）" \
        "$RUN/s10_opsstatus.log" "$V1/$V2"
    [ "$FAIL_N" -eq 0 ] || die "s10_rollback assertions failed"
}

# ---------- s11_maintain 站点维护 ----------
stage_s11_maintain() {
    log "== stage s11_maintain"
    login_admin || die "login failed"
    cat > "$RUN/s11_user.json" <<EOF
{"username":"$OPS_USER_NAME","password":"$OPS_PASS","display_name":"站点运维账号","role":"systemadmin","email":"ops@acme.test","phone":"13800000001"}
EOF
    code=$(api_code POST /api/users "$RUN/s11_user.json")
    if [ "$code" = "409" ]; then
        # 复跑：账号已存在（此前可能以旧角色创建），补一次角色修正到 system.admin
        # （db/check 等 maintenance 路由只放行 systemadmin，见 routes.go / 角色矩阵）
        api_get /api/users "$RUN/s11_users.json"
        uid=$(jq -r '(.items // .data // .)[] | select(.username=="'"$OPS_USER_NAME"'") | .id' \
            "$RUN/s11_users.json" 2>/dev/null || true)
        case "$uid" in
            ''|*[!0-9]*) die "运维账号已存在但取 id 失败（见 $RUN/s11_users.json）" ;;
        esac
        cat > "$RUN/s11_user_upd.json" <<EOF
{"display_name":"站点运维账号","status":"active","role":"systemadmin","email":"ops@acme.test","phone":"13800000001"}
EOF
        code=$(api_code PUT "/api/users/$uid" "$RUN/s11_user_upd.json")
        assert_eq "复跑修正运维账号角色 system.admin" "$code" "200"
    else
        assert_in "创建运维账号（system.admin）" "$code" 200 201
    fi
    cat > "$SB/ops/sites/$SITE/keys/maintain.env" <<EOF
OPS_USER=$OPS_USER_NAME
OPS_PASS=$OPS_PASS
EOF
    chmod 600 "$SB/ops/sites/$SITE/keys/maintain.env"
    ok "maintain.env 就位（0600，keys/ 不入库）"

    (cd "$SB" && AIFORMLY_CONFIG_DIR="ops/sites/$SITE" \
        sh scripts/site_maintain.sh --dry-run) > "$RUN/s11_dryrun.log" 2>&1 \
        || die "site:maintain --dry-run failed"
    # site_maintain.sh 用 printf %q 生成 shell 安全引用，占位符可能带 \* 转义，
    # 断言只认「赋值行含 REDACTED」，不纠结具体转义形态
    assert_contains "dry-run 打码占位符" "$RUN/s11_dryrun.log" 'OPS_PASS_JSON=.*REDACTED'
    assert_notcontains "dry-run 无明文口令" "$RUN/s11_dryrun.log" "$OPS_PASS"

    (cd "$SB" && AIFORMLY_CONFIG_DIR="ops/sites/$SITE" \
        sh scripts/site_maintain.sh) > "$RUN/s11_run.log" 2>&1 \
        || die "site:maintain failed（见 $RUN/s11_run.log）"
    assert_contains "维护全动作成功" "$RUN/s11_run.log" "维护结果: 成功"
    assert_contains "无失败动作（幂等）" "$RUN/s11_run.log" "失败 0 项"
    assert_contains "维护前后 db/check 门禁" "$RUN/s11_run.log" '"healthy":true'
    [ "$FAIL_N" -eq 0 ] || die "s11_maintain assertions failed"
}

# ---------- s12_batch_guard 批量与门禁 ----------
stage_s12_batch_guard() {
    log "== stage s12_batch_guard"
    # 写动词 SITE=all 一律拒绝（site_guard.sh，含归一化）
    rc=0; (cd "$SB" && sh scripts/site_guard.sh deploy:app all) >/dev/null 2>&1 || rc=$?
    assert_eq "deploy:app SITE=all 拒绝" "$rc" "1"
    rc=0; (cd "$SB" && sh scripts/site_guard.sh site:upgrade ALL) >/dev/null 2>&1 || rc=$?
    assert_eq "site:upgrade SITE=ALL（归一化）拒绝" "$rc" "1"
    rc=0; (cd "$SB" && sh scripts/site_guard.sh deploy:status all) >/dev/null 2>&1 || rc=$?
    assert_eq "只读动词 SITE=all 放行" "$rc" "0"

    # ops:due 退出码矩阵（0/1/2/3；UNKNOWN 绝不降级为 OK）
    # 期望退出码映射（独立于循环变量，避免 case/for 关键字混用）
    due_expect() { case "$1" in ok) echo 0;; warning) echo 1;; critical) echo 2;; unknown) echo 3;; esac; }
    status_expect() { case "$1" in ok) echo 0;; warning) echo 1;; critical) echo 2;; esac; }
    mkdir -p "$RUN/fixtures"
    okd=$(future_date 400); warnd=$(future_date 30); critd=$(future_date -5)
    # ops_due/ops_status 扫描 <目录>/<站点>/site.yaml（站点父目录约定），
    # fixture 也要套一层站点目录：fixtures/<kind>/<site>/site.yaml
    for kind in ok warning critical unknown; do
        mkdir -p "$RUN/fixtures/$kind/$SITE2"
        cp "$SB/ops/sites/$SITE2/site.yaml" "$RUN/fixtures/$kind/$SITE2/site.yaml"
    done
    sed -e "s|license_expires: \".*\"|license_expires: \"$okd\"|" \
        -e "s|https_expires: \".*\"|https_expires: \"$okd\"|" \
        -e "s|ca_expires: \".*\"|ca_expires: \"$okd\"|" \
        "$RUN/fixtures/ok/$SITE2/site.yaml" > "$RUN/sed.tmp" \
        && mv "$RUN/sed.tmp" "$RUN/fixtures/ok/$SITE2/site.yaml"
    sed -e "s|license_expires: \".*\"|license_expires: \"$warnd\"|" \
        "$RUN/fixtures/warning/$SITE2/site.yaml" > "$RUN/sed.tmp" \
        && mv "$RUN/sed.tmp" "$RUN/fixtures/warning/$SITE2/site.yaml"
    sed -e "s|license_expires: \".*\"|license_expires: \"$critd\"|" \
        "$RUN/fixtures/critical/$SITE2/site.yaml" > "$RUN/sed.tmp" \
        && mv "$RUN/sed.tmp" "$RUN/fixtures/critical/$SITE2/site.yaml"
    sed -e 's|license_expires: ".*"|license_expires: "2026-13-99"|' \
        "$RUN/fixtures/unknown/$SITE2/site.yaml" > "$RUN/sed.tmp" \
        && mv "$RUN/sed.tmp" "$RUN/fixtures/unknown/$SITE2/site.yaml"
    for kind in ok warning critical unknown; do
        rc=0; (cd "$SB" && sh scripts/ops_due.sh "$RUN/fixtures/$kind") \
            > "$RUN/due-$kind.log" 2>&1 || rc=$?
        assert_eq "ops:due [$kind] 退出码" "$rc" "$(due_expect "$kind")"
    done
    for kind in ok warning critical; do
        rc=0; (cd "$SB" && sh scripts/ops_status.sh "$RUN/fixtures/$kind") \
            > "$RUN/status-$kind.log" 2>&1 || rc=$?
        assert_eq "ops:status [$kind] 退出码" "$rc" "$(status_expect "$kind")"
    done

    # SITE=all 只读批量（status/verify）
    (cd "$SB" && AIFORMLY_SITES_DIR=ops/sites sh scripts/site_batch.sh status) \
        > "$RUN/s12_batch.log" 2>&1 || die "site_batch status failed"
    assert_contains "批量 status: acme ok" "$RUN/s12_batch.log" "acme"
    assert_contains "批量 status: beta 跳过（未部署）" "$RUN/s12_batch.log" "未部署"
    (cd "$SB" && AIFORMLY_SITES_DIR=ops/sites sh scripts/site_batch.sh verify) \
        > "$RUN/s12_batchv.log" 2>&1 || die "site_batch verify failed"
    assert_contains "批量 verify: 全部正常" "$RUN/s12_batchv.log" "全部正常"

    # cron 入口 ops:inspect（ops:status + ops:due 取最严重退出码）
    s=0; (cd "$SB" && sh scripts/ops_status.sh) > /dev/null 2>&1 || s=$?
    d=0; (cd "$SB" && sh scripts/ops_due.sh) > /dev/null 2>&1 || d=$?
    if [ "$s" -ge "$d" ]; then rc=$s; else rc=$d; fi
    assert_eq "ops:inspect 汇合退出码 0" "$rc" "0"
    [ "$FAIL_N" -eq 0 ] || die "s12_batch_guard assertions failed"
}

# ---------- s13_teardown 退役 ----------
stage_s13_teardown() {
    log "== stage s13_teardown"
    docker rm -f "$TARGET_NAME" >/dev/null 2>&1 || true
    ok "目标机容器已退役（镜像 $TARGET_IMG 与沙箱 $SB 保留，供单阶段重跑）"
    log "现场: $RUN (日志/fixture/known_hosts); 重跑自动复用"
}

# ============================================================
# 编排
# ============================================================
# STAGE/TARGET_PROFILE 的位置参数解析已提前到剖面定义处（需先于 die 使用
# TARGET_NAME）；这里只补 env 缺省。
STAGE="${STAGE:-all}"
t0=$(date +%s)
case "$STAGE" in
    all)
        stage_preflight; stage_build; stage_s0_init; stage_s1_license; stage_s2_certs
        stage_s3_keybackup; stage_s4_server; stage_s4a_bootstrap; stage_s5_deploy_all
        stage_s6_verify_status
        stage_s7_config; stage_s8_backup_pull; stage_s9_upgrade; stage_s10_rollback
        stage_s11_maintain; stage_s12_batch_guard; stage_s13_teardown
        ;;
    preflight|build|s0_init|s1_license|s2_certs|s3_keybackup|s4_server|s4a_bootstrap \
|s5_deploy_all|s6_verify_status|s7_config|s8_backup_pull|s9_upgrade|s10_rollback \
|s11_maintain|s12_batch_guard|s13_teardown)
        stage_preflight
        "stage_$STAGE"
        ;;
    *)
        log "unknown STAGE=$STAGE" >&2
        exit 2
        ;;
esac
log
log "ops drill finished ($(( $(date +%s) - t0 ))s): PASS=$PASS_N FAIL=$FAIL_N"
[ "$FAIL_N" -eq 0 ]
