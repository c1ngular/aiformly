#!/bin/sh
# lifecycle.sh —— 站点全生命周期 E2E 演练（Docker 测试环境）。
#
# 用一个持久容器 + 数据卷按顺序走完站点生命周期九阶段，逐阶段断言：
#   preflight  环境自检（docker/jq/go/证书/授权私钥/引导密码）
#   build      构建两个版本化 Release Bundle 与镜像（v1/v2，版本号可注入）
#   s0_fresh   全新安装：清卷 → 引导管理员 → 初始登录 → 版本/授权状态断言
#   s1_provision  运营开通：角色/用户/矩阵授权/类型/工作流/字段/选项/附件/填报/流转
#   s2_backup  手动备份：创建 → 列表 → 下载留存
#   s3_upgrade 升级演练：换 v2 镜像保数据卷 → 版本烙印/数据存活断言
#   s4_license 授权生命周期：valid → grace（可写）→ expired（只读 403，
#              豁免端点放行）→ 续期恢复 valid
#   s5_restore 恢复演练：恢复升级前备份 + 重启 → 新数据消失/旧数据存活/重新登录
#   s6_certrotate 证书轮换：重建测试 CA/服务端证书 + 重启 → 新链校验
#   s7_rollback 回滚演练：v1 二进制跑新 schema（forward-only 门禁实弹验证）
#   s8_reset   退役重置：清卷清现场
#
# 用法:
#   task docker:lifecycle                      # 全流程
#   task docker:lifecycle -- STAGE=s4_license  # 单跑某阶段（读 run 目录现场续跑）
#
# 注意: s0_fresh 会 docker compose down -v 清空 Docker 测试环境数据卷；
# 授权三态由 licensegen 构造 expires 直接命中（宽限期 14 天，无需等待）。
#
# macOS 自带 /bin/sh 为 bash 3.2，多字节解析在 $() 内会错位：
# 约定 —— 中文与 JSON 请求体一律不进 $()；请求体写文件经 curl -d @file 发送。
set -eu
cd "$(dirname "$0")/.."

RUN=docker/lifecycle-run
CA=docker/test-certs/ca/ca.crt
BASE=https://localhost
CONTAINER=aiformly-test
V1=aiformly:lifecycle-v1
V2=aiformly:lifecycle-v2
OPS_PASS='Ops1-Lifecycle-Pass9'
ADMIN_PASS='Adm1n-Lifecycle-Pass8'

mkdir -p "$RUN"

# ---------- 日志与断言 ----------
PASS_N=0
FAIL_N=0
log()  { printf '%s\n' "$*"; }
ok()   { printf '  PASS  %s\n' "$*"; PASS_N=$((PASS_N + 1)); }
bad()  { printf '  FAIL  %s\n' "$*"; FAIL_N=$((FAIL_N + 1)); }
# die: 阶段失败即退出（附容器日志尾部便于定位）
die()  { printf '  ABORT %s\n' "$*" >&2; docker logs --tail 40 "$CONTAINER" 2>/dev/null || true; exit 1; }
assert_eq()       { [ "$2" = "$3" ] && ok "$1 (=$2)" || bad "$1: got '$2' want '$3'"; }
assert_contains() { printf '%s' "$2" | grep -q "$3" && ok "$1" || bad "$1: missing '$3'"; }
# assert_in <desc> <got> <want1> [want2...]：任一命中即过（单阶段重跑时资源已存在 → 409）
assert_in() {
    _desc=$1; _got=$2; shift 2
    for _w in "$@"; do
        [ "$_got" = "$_w" ] && { ok "$_desc (=$_got)"; return; }
    done
    bad "$_desc: got '$_got' want $*"
}

# ---------- 时间帮手（macOS/GNU 通用，绝不动系统时钟） ----------
# rfc3339_offset <seconds>：当前 UTC 时间加偏移秒数，输出 RFC3339
rfc3339_offset() {
    _t=$(( $(date +%s) + $1 ))
    if date -u -r "$_t" +%Y-%m-%dT%H:%M:%SZ >/dev/null 2>&1; then
        date -u -r "$_t" +%Y-%m-%dT%H:%M:%SZ       # BSD/macOS：-r 接 epoch
    else
        date -u -d "@$_t" +%Y-%m-%dT%H:%M:%SZ      # GNU：-d @epoch
    fi
}

# ---------- HTTP 帮手（curl + cookie jar + CSRF double-submit） ----------
csurf() { awk '$6=="aiformly_session_csrf"{print $7}' "$1" 2>/dev/null | tail -1; }
# login <jar> <user> <pass>：成功回 0 并写 jar
login() {
    code=$(curl -sS --cacert "$CA" -o /dev/null -w '%{http_code}' -c "$1" \
        -H 'Content-Type: application/json' \
        -d "{\"username\":\"$2\",\"password\":\"$3\"}" "$BASE/api/auth/login")
    [ "$code" = "200" ] || { echo "login $2 = $code" >&2; return 1; }
}
# api <jar> <method> <path> [body|@file]：带 CSRF 的 API 调用，输出响应体
api() {
    _jar=$1; _m=$2; _p=$3; _b=${4:-}
    _csrf=$(csurf "$_jar")
    if [ -n "$_b" ]; then
        curl -sS --cacert "$CA" -b "$_jar" -X "$_m" \
            -H 'Content-Type: application/json' -H "X-CSRF-Token: $_csrf" \
            --data-binary "$_b" "$BASE$_p"
    else
        curl -sS --cacert "$CA" -b "$_jar" -X "$_m" \
            -H "X-CSRF-Token: $_csrf" "$BASE$_p"
    fi
}
# api_code <jar> <method> <path> [body|@file]：只取状态码
api_code() {
    _jar=$1; _m=$2; _p=$3; _b=${4:-}
    _csrf=$(csurf "$_jar")
    if [ -n "$_b" ]; then
        curl -sS --cacert "$CA" -b "$_jar" -o /dev/null -w '%{http_code}' -X "$_m" \
            -H 'Content-Type: application/json' -H "X-CSRF-Token: $_csrf" \
            --data-binary "$_b" "$BASE$_p"
    else
        curl -sS --cacert "$CA" -b "$_jar" -o /dev/null -w '%{http_code}' -X "$_m" \
            -H "X-CSRF-Token: $_csrf" "$BASE$_p"
    fi
}
# api_upload <jar> <method> <path> <file> [kind]：multipart 调用（字段名 file；
# kind 仅 /api/uploads 需要：image/video/audio/document/archive 五类白名单）
api_upload() {
    _jar=$1; _m=$2; _p=$3; _f=$4; _k=${5:-}; _csrf=$(csurf "$_jar")
    if [ -n "$_k" ]; then
        curl -sS --cacert "$CA" -b "$_jar" -X "$_m" -H "X-CSRF-Token: $_csrf" \
            -F "kind=$_k" -F "file=@$_f" "$BASE$_p"
    else
        curl -sS --cacert "$CA" -b "$_jar" -X "$_m" -H "X-CSRF-Token: $_csrf" \
            -F "file=@$_f" "$BASE$_p"
    fi
}

# ---------- compose / 容器帮手 ----------
compose() { AIFORMLY_IMAGE="$1" docker compose -f docker/docker-compose.yml -f "$RUN/compose.override.yml" "${@:2}"; }
wait_health() {
    i=0
    until curl -sS --cacert "$CA" -f "$BASE/api/health" >/dev/null 2>&1; do
        [ "$i" -ge 60 ] && return 1
        sleep 1; i=$((i + 1))
    done
}
# put_keys <host-file> <name-in-volume>：把文件以 aiformly 属主放进 keys 卷
put_keys() {
    docker run --rm -v docker_aiformly-keys:/keys -v "$(pwd)/$1":/src:ro alpine:3.21 \
        sh -c "chown 10001:10001 /keys && cp /src /keys/$2 && chown 10001:10001 /keys/$2 && chmod 600 /keys/$2"
}
state_get() { jq -r "$1" "$RUN/state.json" 2>/dev/null; }
state_set() { jq --arg k "$1" --arg v "$2" '.[$k] = $v' "$RUN/state.json" > "$RUN/state.json.tmp" && mv "$RUN/state.json.tmp" "$RUN/state.json"; }

# ---------- 授权签发（构造 expires 直接命中三态） ----------
# write_license_yaml <expires-rfc3339>：生成站点 license.yaml
write_license_yaml() {
    cat > "$RUN/site/license.yaml" <<EOF
id: lifecycle-drill-001
licensee: Lifecycle E2E drill site
tier: standard
seats: 0
expires: "$1"
EOF
}
# issue_license <jar> <expires-rfc3339>：签发并经续期通道上传，输出上传响应体
issue_license() {
    _jar=$1; write_license_yaml "$2"
    go run ./cmd/licensegen issue --site "$RUN/site" >/dev/null
    api_upload "$_jar" POST /api/license "$RUN/site/keys/license.json"
}

# ============================================================
# 阶段实现
# ============================================================

# ---------- preflight 环境自检 ----------
stage_preflight() {
    log "== stage preflight"
    for c in docker jq curl go; do
        command -v "$c" >/dev/null || die "missing $c"
    done
    [ -f "$CA" ] || die "missing $CA (run: task docker:certs)"
    [ -f ops/vendor-key/license.ed25519.key ] || die "missing ops/vendor-key/license.ed25519.key (license drill needs it)"
    [ -f config/bootstrap.password ] || die "missing config/bootstrap.password (bootstrap password file)"
    [ -f certs/ca/ca.crt ] && [ -f certs/https/server.crt ] || die "missing certs/ (release bundle gate)"
    docker info >/dev/null 2>&1 || die "docker daemon unreachable"
    echo '{}' > "$RUN/state.json"
    cp config/bootstrap.password "$RUN/admin_pass"
    ok "preflight done"
}

# ---------- build 双版本 Bundle 与镜像 ----------
stage_build() {
    log "== stage build: v1/v2 release bundles + images"
    for v in v1 v2; do
        ver="aiformly-lifecycle-$v"
        AIFORMLY_VERSION="$ver" sh scripts/build_release.sh --force > "$RUN/build-$v.log" 2>&1 \
            || die "build $ver failed (see $RUN/build-$v.log)"
        docker build -q -f docker/Dockerfile.release --build-arg RELEASE="release/$ver" \
            -t "aiformly:lifecycle-$v" . > /dev/null || die "image aiformly:lifecycle-$v build failed"
        ok "bundle+image $ver ready"
    done
    state_set v1_version "aiformly-lifecycle-v1"
    state_set v2_version "aiformly-lifecycle-v2"
}

# ---------- 生成运行配置（启用 license.file）与 compose 覆盖 ----------
prepare_runtime() {
    # license.file 启用授权校验（仓库默认空 = disabled；文件缺失按 expired 只读，
    # 故 s0 引导前必须先 put_keys license.json）
    sed 's|^  file: ""$|  file: "/etc/aiformly/keys/license"|' config/app.yaml > "$RUN/app.yaml"
    grep -q 'file: "/etc/aiformly/keys/license"' "$RUN/app.yaml" || die "app.yaml override generation failed"
    cat > "$RUN/compose.override.yml" <<EOF
# lifecycle.sh generated runtime override: mount app.yaml with license enabled
services:
  aiformly:
    volumes:
      - $(pwd)/$RUN/app.yaml:/etc/aiformly/app.yaml:ro
EOF
}

# ---------- s0_fresh 全新安装 ----------
stage_s0_fresh() {
    log "== stage s0_fresh"
    prepare_runtime
    compose "$V1" down -v --remove-orphans > /dev/null 2>&1 || true
    put_keys config/bootstrap.password bootstrap.password
    # 引导前先放一张有效授权（license.file 配置后文件缺失 = expired 只读）
    mkdir -p "$RUN/site"
    write_license_yaml "$(rfc3339_offset 86400)"
    go run ./cmd/licensegen issue --site "$RUN/site" > /dev/null || die "initial license issue failed"
    put_keys "$RUN/site/keys/license.json" license
    compose "$V1" up -d > /dev/null || die "container up failed"
    wait_health || die "health not ready"

    login "$RUN/admin.jar" admin "$(cat "$RUN/admin_pass")" || die "bootstrap admin login failed"
    cfg=$(api "$RUN/admin.jar" GET /api/app-config)
    assert_eq "version stamp = v1" "$(echo "$cfg" | jq -r .version)" "aiformly-lifecycle-v1"
    assert_eq "health" "$(curl -sS --cacert "$CA" "$BASE/api/health" | jq -r .status)" "ok"
    lic=$(api "$RUN/admin.jar" GET /api/license)
    assert_eq "initial license state valid" "$(echo "$lic" | jq -r .state)" "valid"
    assert_eq "http 80 -> 308" \
        "$(curl -sS -o /dev/null -w '%{http_code}' http://localhost/api/health)" "308"
    [ "$FAIL_N" -eq 0 ] || die "s0_fresh assertions failed"
}

# ---------- s1_provision 运营开通 ----------
stage_s1_provision() {
    log "== stage s1_provision"
    login "$RUN/admin.jar" admin "$(cat "$RUN/admin_pass")" || die "admin login failed"

    # 自定义角色 + 用户 + 矩阵授权（deny-by-default → 逐格授予）
    cat > "$RUN/body.json" <<'EOF'
{"key":"auditor","name":"审核员","sort_order":9}
EOF
    assert_in "create role auditor" \
        "$(api_code "$RUN/admin.jar" POST /api/roles @"$RUN/body.json")" 201 409
    cat > "$RUN/body.json" <<EOF
{"username":"ops_admin","password":"$ADMIN_PASS","display_name":"运维管理员","role":"admin","phone":"13800000001","email":"ops_admin@lifecycle.test"}
EOF
    assert_in "create user ops_admin" \
        "$(api_code "$RUN/admin.jar" POST /api/users @"$RUN/body.json")" 200 409
    cat > "$RUN/body.json" <<EOF
{"username":"ops1","password":"$OPS_PASS","display_name":"审核员甲","role":"auditor","phone":"13800000002","email":"ops1@lifecycle.test"}
EOF
    assert_in "create user ops1 (auditor)" \
        "$(api_code "$RUN/admin.jar" POST /api/users @"$RUN/body.json")" 200 409
    cat > "$RUN/body.json" <<'EOF'
{"role":"auditor","cells":{"users.view":"allow","entries.view":"all","entries.create":"allow","workflow.transition":"allow"}}
EOF
    assert_in "grant auditor cells" \
        "$(api_code "$RUN/admin.jar" PUT /api/permissions @"$RUN/body.json")" "200"

    # 选项集 + 选项
    cat > "$RUN/body.json" <<'EOF'
{"code":"lifecycle_cat","name":"巡检类别"}
EOF
    opts=$(api "$RUN/admin.jar" POST /api/option-sets @"$RUN/body.json")
    set_id=$(echo "$opts" | jq -r '.id // empty')
    [ -n "$set_id" ] || set_id=$(api "$RUN/admin.jar" GET /api/option-sets | jq -r '.[]? | select(.code=="lifecycle_cat") | .id' | tail -1)
    [ -n "$set_id" ] || die "option set id not found: $opts"
    state_set set_id "$set_id"
    cat > "$RUN/body.json" <<'EOF'
{"items":[{"label":"例行巡检","value":"routine","color":"#40a9ff"},{"label":"专项检查","value":"special","color":"#faad14"}]}
EOF
    assert_in "create options" \
        "$(api_code "$RUN/admin.jar" POST "/api/option-sets/$set_id/options" @"$RUN/body.json")" 200 409

    # 信息类型（含工作流：draft → reviewed，仅 auditor 可流转）+ 字段
    cat > "$RUN/body.json" <<'EOF'
{"code":"lifecycle_type","name":"生命周期巡检","enabled":true,"workflow":{"states":[{"key":"draft","label":"草稿","initial":true},{"key":"reviewed","label":"已复核","locked":true}],"transitions":[{"from":"draft","to":"reviewed","roles":["auditor"]}]}}
EOF
    reg=$(api "$RUN/admin.jar" POST /api/registry-types @"$RUN/body.json")
    type_id=$(echo "$reg" | jq -r '.id // empty')
    [ -n "$type_id" ] || type_id=$(api "$RUN/admin.jar" GET /api/registry-types | jq -r '.[]? | select(.code=="lifecycle_type") | .id' | tail -1)
    [ -n "$type_id" ] || die "type id not found: $reg"
    state_set type_id "$type_id"
    assert_eq "workflow endpoint reachable" \
        "$(api_code "$RUN/admin.jar" GET "/api/registry-types/$type_id/workflow")" "200"
    cat > "$RUN/body.json" <<'EOF'
{"key":"title","name":"标题","field_type":"text","required":true,"config":{"max_length":100}}
EOF
    _=$(api "$RUN/admin.jar" POST "/api/registry-types/$type_id/fields" @"$RUN/body.json")
    cat > "$RUN/body.json" <<EOF
{"key":"cat","name":"类别","field_type":"select","option_set_id":$set_id,"config":{}}
EOF
    _=$(api "$RUN/admin.jar" POST "/api/registry-types/$type_id/fields" @"$RUN/body.json")
    cat > "$RUN/body.json" <<'EOF'
{"key":"annex","name":"附件","field_type":"document","config":{}}
EOF
    _=$(api "$RUN/admin.jar" POST "/api/registry-types/$type_id/fields" @"$RUN/body.json")
    # 字段 ID 解析（entry values 以字段 ID 为键）
    fields_json=$(api "$RUN/admin.jar" GET "/api/registry-types/$type_id/fields")
    fid_title=$(echo "$fields_json" | jq -r '.[]? | select(.key=="title") | .id' | tail -1)
    fid_cat=$(echo "$fields_json" | jq -r '.[]? | select(.key=="cat") | .id' | tail -1)
    fid_annex=$(echo "$fields_json" | jq -r '.[]? | select(.key=="annex") | .id' | tail -1)
    assert_eq "field title(text,required) exists" "$([ -n "$fid_title" ] && echo y)" "y"
    assert_eq "field cat(select) exists" "$([ -n "$fid_cat" ] && echo y)" "y"
    assert_eq "field annex(document) exists" "$([ -n "$fid_annex" ] && echo y)" "y"
    state_set fid_title "$fid_title"
    state_set fid_cat "$fid_cat"
    state_set fid_annex "$fid_annex"

    # 附件上传（先传后引用）
    printf 'lifecycle drill attachment %s\n' "$(date +%s)" > "$RUN/sample.txt"
    up=$(api_upload "$RUN/admin.jar" POST /api/uploads "$RUN/sample.txt" document)
    up_id=$(echo "$up" | jq -r '.id // empty')
    [ -n "$up_id" ] || die "upload failed: $up"
    state_set upload_id "$up_id"

    # ops1（auditor）登录并填报
    login "$RUN/ops1.jar" ops1 "$OPS_PASS" || die "ops1 login failed"
    cat > "$RUN/body.json" <<EOF
{"values":{"$fid_title":"baseline before upgrade","$fid_cat":"routine","$fid_annex":"$up_id"}}
EOF
    e=$(api "$RUN/ops1.jar" POST "/api/registry-types/$type_id/entries" @"$RUN/body.json")
    entry_id=$(echo "$e" | jq -r '.id // empty')
    [ -n "$entry_id" ] || die "ops1 create entry failed: $e"
    state_set entry_id "$entry_id"
    ok "ops1 created entry id=$entry_id (baseline)"

    # 工作流流转：roles 白名单内 200 / 外 403；locked 记录编辑拦截
    login "$RUN/ops_admin.jar" ops_admin "$ADMIN_PASS" || die "ops_admin login failed"
    assert_eq "auditor transition draft->reviewed" \
        "$(api_code "$RUN/ops1.jar" POST "/api/entries/$entry_id/transition" '{"to":"reviewed"}')" "200"
    assert_eq "non-whitelist(admin) transition 403" \
        "$(api_code "$RUN/ops_admin.jar" POST "/api/entries/$entry_id/transition" '{"to":"reviewed"}')" "403"
    cat > "$RUN/body.json" <<EOF
{"values":{"$fid_title":"locked edit must fail","$fid_cat":"routine","$fid_annex":"$up_id"}}
EOF
    assert_eq "locked entry edit rejected 403" \
        "$(api_code "$RUN/ops1.jar" PUT "/api/entries/$entry_id" @"$RUN/body.json")" "403"
    assert_eq "upload download (referenced, visible)" \
        "$(api_code "$RUN/ops1.jar" GET "/api/uploads/$up_id/content")" "200"
    [ "$FAIL_N" -eq 0 ] || die "s1_provision assertions failed"
}

# ---------- s2_backup 手动备份 ----------
stage_s2_backup() {
    log "== stage s2_backup"
    login "$RUN/admin.jar" admin "$(cat "$RUN/admin_pass")" || die "admin login failed"
    assert_eq "trigger backup" "$(api_code "$RUN/admin.jar" POST /api/backups)" "200"
    bk=$(api "$RUN/admin.jar" GET /api/backups)
    name=$(echo "$bk" | jq -r '[.items[]? | select(.name | startswith("backup-"))] | sort_by(.name) | last | .name // empty')
    [ -n "$name" ] || die "no backup found: $bk"
    assert_eq "backup listed" "$(echo "$name" | grep -c '^backup-')" "1"
    curl -sS --cacert "$CA" -b "$RUN/admin.jar" -o "$RUN/downloaded-$name" \
        "$BASE/api/backups/$name/download"
    [ -s "$RUN/downloaded-$name" ] || die "backup download empty"
    ok "backup downloaded ($name, $(wc -c < "$RUN/downloaded-$name" | tr -d ' ') bytes)"
    state_set backup_name "$name"
}

# ---------- s3_upgrade 升级演练 ----------
stage_s3_upgrade() {
    log "== stage s3_upgrade: swap to v2 keeping volumes"
    type_id=$(state_get '.type_id'); entry_id=$(state_get '.entry_id')
    v1_schema=$(api "$RUN/admin.jar" GET /api/system/stats | jq -r '.app.db_schema // empty')
    compose "$V2" up -d --force-recreate > /dev/null || die "v2 recreate failed"
    wait_health || die "v2 health not ready"
    login "$RUN/admin.jar" admin "$(cat "$RUN/admin_pass")" || die "v2 admin login failed"
    cfg=$(api "$RUN/admin.jar" GET /api/app-config)
    assert_eq "version stamp = v2" "$(echo "$cfg" | jq -r .version)" "aiformly-lifecycle-v2"
    v2_schema=$(api "$RUN/admin.jar" GET /api/system/stats | jq -r '.app.db_schema // empty')
    assert_eq "db schema version kept" "$v2_schema" "$v1_schema"
    assert_eq "data survived upgrade (baseline entry)" \
        "$(api_code "$RUN/admin.jar" GET "/api/entries/$entry_id")" "200"
    assert_eq "upload reference still downloadable" \
        "$(api_code "$RUN/admin.jar" GET "/api/uploads/$(state_get '.upload_id')/content")" "200"
    [ "$FAIL_N" -eq 0 ] || die "s3_upgrade assertions failed"
}

# ---------- s4_license 授权生命周期 ----------
stage_s4_license() {
    log "== stage s4_license: valid -> grace -> expired readonly -> renew"
    type_id=$(state_get '.type_id'); entry_id=$(state_get '.entry_id')
    fid_title=$(state_get '.fid_title'); fid_cat=$(state_get '.fid_cat'); fid_annex=$(state_get '.fid_annex')
    up_id=$(state_get '.upload_id')
    login "$RUN/admin.jar" admin "$(cat "$RUN/admin_pass")" || die "admin login failed"

    # grace：expires = 1 小时前（14 天宽限内，可写 + 提醒）
    lic=$(issue_license "$RUN/admin.jar" "$(rfc3339_offset -3600)")
    assert_eq "grace state" "$(echo "$lic" | jq -r .state)" "grace"
    cat > "$RUN/body.json" <<EOF
{"values":{"$fid_title":"writable in grace","$fid_cat":"special","$fid_annex":"$up_id"}}
EOF
    assert_eq "grace still writable (create 200)" \
        "$(api_code "$RUN/admin.jar" POST "/api/registry-types/$type_id/entries" @"$RUN/body.json")" "200"

    # expired：expires = 15 天前（超宽限期 → 只读 403）
    lic=$(issue_license "$RUN/admin.jar" "$(rfc3339_offset $((15 * 86400 * -1)))")
    assert_eq "expired state" "$(echo "$lic" | jq -r .state)" "expired"
    assert_eq "expired create entry 403" \
        "$(api_code "$RUN/admin.jar" POST "/api/registry-types/$type_id/entries" "{\"values\":{\"$fid_title\":\"x\"}}")" "403"
    assert_eq "expired create type 403" \
        "$(api_code "$RUN/admin.jar" POST /api/registry-types '{"code":"nope_type","name":"x"}')" "403"
    assert_eq "expired read list 200" "$(api_code "$RUN/admin.jar" GET "/api/registry-types/$type_id/entries")" "200"
    assert_eq "expired read entry 200" "$(api_code "$RUN/admin.jar" GET "/api/entries/$entry_id")" "200"
    assert_eq "expired export exempt 200" \
        "$(api_code "$RUN/admin.jar" POST "/api/registry-types/$type_id/entries/export" '{"mode":"filtered"}')" "200"
    body=$(api "$RUN/admin.jar" POST "/api/registry-types/$type_id/entries" "{\"values\":{\"$fid_title\":\"x\"}}")
    assert_contains "403 body has license_expired_readonly" "$body" "license_expired_readonly"

    # 续期：expires = 一年后 → valid，写恢复
    lic=$(issue_license "$RUN/admin.jar" "$(rfc3339_offset $((365 * 86400)))")
    assert_eq "renewed state valid" "$(echo "$lic" | jq -r .state)" "valid"
    cat > "$RUN/body.json" <<EOF
{"values":{"$fid_title":"writable after renewal","$fid_cat":"routine","$fid_annex":"$up_id"}}
EOF
    assert_eq "renewed writable again (create 200)" \
        "$(api_code "$RUN/admin.jar" POST "/api/registry-types/$type_id/entries" @"$RUN/body.json")" "200"
    [ "$FAIL_N" -eq 0 ] || die "s4_license assertions failed"
}

# ---------- s5_restore 恢复演练 ----------
stage_s5_restore() {
    log "== stage s5_restore: restore pre-upgrade backup + restart"
    type_id=$(state_get '.type_id'); entry_id=$(state_get '.entry_id')
    backup=$(state_get '.backup_name')
    fid_title=$(state_get '.fid_title'); fid_cat=$(state_get '.fid_cat'); fid_annex=$(state_get '.fid_annex')
    up_id=$(state_get '.upload_id')
    login "$RUN/admin.jar" admin "$(cat "$RUN/admin_pass")" || die "admin login failed"

    # 升级后新增标记记录（不在 s2 备份内，恢复后应消失）
    cat > "$RUN/body.json" <<EOF
{"values":{"$fid_title":"RESTORE-MARKER-after-upgrade","$fid_cat":"special","$fid_annex":"$up_id"}}
EOF
    e=$(api "$RUN/admin.jar" POST "/api/registry-types/$type_id/entries" @"$RUN/body.json")
    marker_id=$(echo "$e" | jq -r '.id // empty')
    [ -n "$marker_id" ] || die "marker entry create failed: $e"

    assert_eq "restore api 200" "$(api_code "$RUN/admin.jar" POST "/api/backups/$backup/restore")" "200"
    docker restart "$CONTAINER" > /dev/null || die "container restart failed"
    wait_health || die "post-restore health not ready"

    # 恢复回滚了 sessions 表：旧 token 失效，必须重新登录
    assert_eq "old session rolled back 401" "$(api_code "$RUN/admin.jar" GET /api/auth/me)" "401"
    login "$RUN/admin.jar" admin "$(cat "$RUN/admin_pass")" || die "re-login after restore failed"
    assert_eq "marker entry rolled back 404" "$(api_code "$RUN/admin.jar" GET "/api/entries/$marker_id")" "404"
    assert_eq "baseline entry survived 200" "$(api_code "$RUN/admin.jar" GET "/api/entries/$entry_id")" "200"
    lic=$(api "$RUN/admin.jar" GET /api/license)
    assert_eq "license untouched by restore (valid)" "$(echo "$lic" | jq -r .state)" "valid"
    [ "$FAIL_N" -eq 0 ] || die "s5_restore assertions failed"
}

# ---------- s6_certrotate 证书轮换 ----------
stage_s6_certrotate() {
    log "== stage s6_certrotate: recreate test CA/server cert + restart"
    sh docker/setup-certs.sh > "$RUN/certrotate.log" 2>&1 || die "cert rotate failed (see $RUN/certrotate.log)"
    docker restart "$CONTAINER" > /dev/null || die "container restart failed"
    wait_health || die "post-rotate health not ready"
    assert_eq "new CA chain works (health 200)" \
        "$(curl -sS --cacert "$CA" -o /dev/null -w '%{http_code}' "$BASE/api/health")" "200"
    login "$RUN/admin.jar" admin "$(cat "$RUN/admin_pass")" || die "login after rotate failed"
    assert_eq "login chain after rotate" "$(api_code "$RUN/admin.jar" GET /api/auth/me)" "200"
    [ "$FAIL_N" -eq 0 ] || die "s6_certrotate assertions failed"
}

# ---------- s7_rollback 回滚演练 ----------
stage_s7_rollback() {
    log "== stage s7_rollback: v1 binary on newer schema (forward-only gate)"
    entry_id=$(state_get '.entry_id')
    compose "$V1" up -d --force-recreate > /dev/null || die "v1 recreate failed"
    wait_health || die "post-rollback health not ready"
    login "$RUN/admin.jar" admin "$(cat "$RUN/admin_pass")" || die "login after rollback failed"
    cfg=$(api "$RUN/admin.jar" GET /api/app-config)
    assert_eq "version stamp back to v1" "$(echo "$cfg" | jq -r .version)" "aiformly-lifecycle-v1"
    assert_eq "old binary reads newer schema data" \
        "$(api_code "$RUN/admin.jar" GET "/api/entries/$entry_id")" "200"
    assert_eq "old binary login chain" "$(api_code "$RUN/admin.jar" GET /api/auth/me)" "200"
    [ "$FAIL_N" -eq 0 ] || die "s7_rollback assertions failed"
    # 复位到 v2（保持演练后环境为最新版）
    compose "$V2" up -d --force-recreate > /dev/null || true
    wait_health || true
}

# ---------- s8_reset 退役重置 ----------
stage_s8_reset() {
    log "== stage s8_reset: tear down volumes"
    compose "$V2" down -v --remove-orphans > /dev/null 2>&1 || true
    ok "volumes wiped (docker_aiformly-*)"
    log "artifacts kept in $RUN/ (state.json/jars/downloaded backup/logs); rerun resets automatically"
}

# ============================================================
# 编排
# ============================================================
# task docker:lifecycle -- STAGE=x 时，CLI_ARGS 以位置参数到达（同 ops_drill.sh）；
# 兼容 env STAGE=x 与位置参数两种来源。
for _arg in "$@"; do
    case "$_arg" in
        STAGE=*) STAGE=${_arg#STAGE=} ;;
    esac
done
STAGE="${STAGE:-all}"
case "$STAGE" in
    all)
        t0=$(date +%s)
        stage_preflight; stage_build; stage_s0_fresh; stage_s1_provision; stage_s2_backup
        stage_s3_upgrade; stage_s4_license; stage_s5_restore; stage_s6_certrotate
        stage_s7_rollback; stage_s8_reset
        log
        log "lifecycle drill finished ($(( $(date +%s) - t0 ))s): PASS=$PASS_N FAIL=$FAIL_N"
        [ "$FAIL_N" -eq 0 ]
        ;;
    preflight|build|s0_fresh|s1_provision|s2_backup|s3_upgrade|s4_license|s5_restore|s6_certrotate|s7_rollback|s8_reset)
        "stage_$STAGE"
        log "stage $STAGE done: PASS=$PASS_N FAIL=$FAIL_N"
        [ "$FAIL_N" -eq 0 ]
        ;;
    *)
        log "unknown STAGE=$STAGE (all/preflight/build/s0_fresh/s1_provision/s2_backup/s3_upgrade/s4_license/s5_restore/s6_certrotate/s7_rollback/s8_reset)" >&2
        exit 2
        ;;
esac
