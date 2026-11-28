#!/usr/bin/env sh
# docker/verify.sh —— Docker 测试环境部署后验证（只读）。
# 与 deploy_ssh.sh verify 同源的检查项，目标 https://localhost：
#   1. HTTP 80 → 308 重定向（http_redirect 配置生效）
#   2. /api/health 返回 {"status":"ok"}（经测试 CA 校验证书链）
#   3. GET / 返回前端 HTML（go:embed 静态服务）
#   4. POST /api/auth/login 错误密码 → 401（迁移+auth 链路活着；
#      连续验证可能触发限流 429，限流生效同样证明链路正常）
# 任一失败 exit 1。
set -eu
cd "$(dirname "$0")/.."

CA=docker/test-certs/ca/ca.crt
BASE=https://localhost
if [ ! -f "$CA" ]; then
    echo "错误: 未找到 ${CA}，请先执行 task docker:certs" >&2
    exit 1
fi

# 服务就绪等待（容器冷启动/引导需数秒，最多 30s，超时照常进入检查并如实报 FAIL）
i=0
until curl -sk "$BASE/api/health" 2>/dev/null | grep -q '"status":"ok"' || [ "$i" -ge 30 ]; do
    sleep 1
    i=$((i + 1))
done

PASS=0
FAIL=0

check() {
    desc=$1
    fn=$2
    if "$fn" >/dev/null 2>&1; then
        echo "  PASS  $desc"
        PASS=$((PASS + 1))
    else
        echo "  FAIL  $desc"
        FAIL=$((FAIL + 1))
    fi
}

redirect_check() {
    code=$(curl -sS -o /dev/null -w '%{http_code}' "http://localhost/api/health")
    [ "$code" = "308" ]
}

health_check() {
    curl -sS --cacert "$CA" "$BASE/api/health" | grep -q '"status":"ok"'
}

frontend_check() {
    curl -sS --cacert "$CA" "$BASE/" | grep -q '内部信息管理系统'
}

login_check() {
    code=$(curl -sS --cacert "$CA" -o /dev/null -w '%{http_code}' \
        -X POST "$BASE/api/auth/login" \
        -H 'Content-Type: application/json' \
        -d '{"username":"verify_probe","password":"WrongPass123456"}')
    [ "$code" = "401" ] || [ "$code" = "429" ]
}

echo "Docker 测试环境验证（${BASE}）:"
check "HTTP 80 → 308 重定向到 HTTPS" redirect_check
check 'GET /api/health = {"status":"ok"}（测试 CA 链校验通过）' health_check
check "GET / 返回前端 HTML（go:embed 静态服务）" frontend_check
check "POST /api/auth/login 错误密码 → 401/429（auth+DB 链路）" login_check

echo "结果: PASS=$PASS FAIL=$FAIL"
[ "$FAIL" -eq 0 ]
