#!/bin/sh
# build_release.sh —— 构建版本化 Release Bundle（部署流水线的唯一产物源）。
#
# 产物 release/<version>/:
#   aiformly-linux-amd64 / aiformly-linux-arm64   服务端二进制（内嵌前端，CGO=0 静态）
#   certs/server.crt / certs/server.key         服务端 TLS 证书
#   themes/*.css                                界面主题预设（docs/theme_design.md）
#   app.yaml                                    运行期配置基线
#   VERSION / SHA256SUMS
#
# 消费方:
#   - deploy_ssh.sh（生产部署，SSH 推送）
#   - docker build --build-arg RELEASE=release/<version>/（本机测试）
#
# 原则:
#   - 构建绝不签发/改动任何证书与私钥；证书新鲜度由 cert-tool https verify 门禁兜底
#   - Windows CA 客户端安装包若落后于 ca.crt 则拒绝构建（提示重跑 build_windows_clients.sh）
#
# 用法: scripts/build_release.sh [--force]
set -eu
cd "$(dirname "$0")/.."

FORCE=0
if [ "${1:-}" = "--force" ]; then
    FORCE=1
fi

# ---------- 版本 ----------
# AIFORMLY_VERSION 环境变量可覆盖（docker/lifecycle.sh 升级/回滚演练需要
# 两个不同版本号的 Bundle）；缺省仍取 git describe。
VERSION="${AIFORMLY_VERSION:-$(git describe --tags --always --dirty 2>/dev/null || echo "dev-$(date +%Y%m%d%H%M%S)")}"

# ---------- 校验和工具（macOS/Linux 通吃） ----------
if command -v sha256sum >/dev/null 2>&1; then
    SHA256=sha256sum
elif command -v shasum >/dev/null 2>&1; then
    SHA256="shasum -a 256"
else
    echo "错误: 需要 sha256sum 或 shasum" >&2
    exit 1
fi

# ---------- 证书门禁（只读，不签发） ----------
CA=certs/ca/ca.crt
if [ ! -f "$CA" ]; then
    echo "错误: 未找到 ${CA}，请先执行: cert-tool ca create" >&2
    exit 1
fi
if [ ! -f certs/https/server.crt ] || [ ! -f certs/https/server.key ]; then
    echo "错误: 服务端证书/私钥缺失，请先执行: cert-tool https create && cert-tool https sign" >&2
    exit 1
fi

echo "校验服务端证书（链/SAN/有效期/私钥匹配）..."
go run ./cmd/cert-tool https verify

# ---------- Windows CA 客户端安装包（独立分发，不入 Bundle） ----------
installers=$(ls installer/windows/*.exe 2>/dev/null || true)
if [ -z "$installers" ]; then
    echo "构建 Windows CA 客户端安装包..."
    sh scripts/build_windows_clients.sh
else
    for exe in $installers; do
        if [ "$FORCE" -eq 0 ] && [ "$CA" -nt "$exe" ]; then
            echo "错误: ca.crt 比安装包 $exe 新，安装包内嵌的 CA 可能过期。" >&2
            echo "       请先执行: scripts/build_windows_clients.sh（或 --force 跳过检查）" >&2
            exit 1
        fi
    done
fi

# ---------- 前端 ----------
echo "构建前端 (vite)..."
(cd frontend && npm run build)

if [ ! -f frontend/dist/index.html ]; then
    echo "错误: frontend/dist/index.html 缺失，前端构建失败" >&2
    exit 1
fi

# ---------- 服务端多架构矩阵 ----------
OUT="release/$VERSION"
rm -rf "$OUT"
mkdir -p "$OUT/certs" "$OUT/themes"

echo "构建服务端二进制 ($VERSION):"
# 版本注入：二进制内可查（-version / 启动日志 / API 页脚展示）
LDFLAGS="-s -w -X github.com/c1ngular/aiformly/internal/version.Version=$VERSION"
for arch in amd64 arm64; do
    GOOS=linux GOARCH=$arch CGO_ENABLED=0 \
        go build -trimpath -ldflags "$LDFLAGS" \
        -o "$OUT/aiformly-linux-$arch" ./cmd/aiformly
    chmod 755 "$OUT/aiformly-linux-$arch"
    echo "  $OUT/aiformly-linux-$arch"
done

# ---------- 组装 Bundle ----------
cp certs/https/server.crt "$OUT/certs/"
cp certs/https/server.key "$OUT/certs/"
chmod 600 "$OUT/certs/server.crt" "$OUT/certs/server.key"
cp config/app.yaml "$OUT/app.yaml"
# 主题预设随包分发（服务端 fail-open：themes/ 缺失时回退内置默认）
if ls themes/*.css >/dev/null 2>&1; then
    cp themes/*.css "$OUT/themes/"
    echo "主题预设: $(ls -1 themes/*.css | wc -l | tr -d ' ') 个"
fi
printf '%s\n' "$VERSION" > "$OUT/VERSION"

echo "生成校验和..."
# 注意: 此子 shell 已 cd 进 $OUT，命令替换里不可再 cd "$OUT"（相对路径会失败，
# 导致 themes/*.css 静默缺失校验和——2026-11-27 修复）
(
    cd "$OUT" &&
    $SHA256 aiformly-linux-amd64 aiformly-linux-arm64 \
        certs/server.crt certs/server.key app.yaml VERSION \
        $(ls themes/*.css 2>/dev/null || true) > SHA256SUMS
)

echo
echo "Release Bundle: $OUT"
ls -lR "$OUT"
