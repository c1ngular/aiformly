#!/bin/sh
# 交叉编译 Windows CA 客户端安装/卸载程序。
#
# 用法: build_windows_clients.sh [cert.yaml]（缺省 config/cert.yaml；
#       多站点传 ops/sites/<站点>/cert.yaml，产物落到该站点 artifacts/）
#
# 构建参数读取自 cert.yaml 的 windows_client 段:
#   installer.source / uninstaller.source   -- go:embed 所在的 cmd 源码目录
#   installer.output / uninstaller.output   -- 输出 exe 路径
#   architecture                            -- 目标架构列表 (amd64/arm64)
#
# 两个 EXE 都内嵌 paths.ca_cert 指向的 CA 证书，因此 ca recreate 重建 CA 后必须重新运行本脚本。
set -e
cd "$(dirname "$0")/.."

CFG=${1:-config/cert.yaml}
if [ ! -f "$CFG" ]; then
    echo "错误: 配置文件不存在: $CFG" >&2
    exit 1
fi

# CA 证书路径取 cert.yaml paths.ca_cert（站点上下文 = ops/sites/<站点>/certs/ca/ca.crt）
CA=$(awk '
    /^paths:/ { inp = 1; next }
    inp && /^[^ \t#]/ { inp = 0 }
    inp && $1 == "ca_cert:" {
        v=$0; sub(/^[^:]*:[ \t]*/, "", v); sub(/[ \t]*#.*/, "", v); gsub(/"/, "", v)
        print v; exit
    }' "$CFG")
CA=${CA:-certs/ca/ca.crt}
if [ ! -f "$CA" ]; then
    echo "错误: 未找到 ${CA}（cert.yaml paths.ca_cert），请先执行 cert-tool ca create" >&2
    exit 1
fi

# 从 cert.yaml 提取 windows_client.<section>.<field> 的字符串值
wc_field() {
    awk -v sec="$1" -v field="$2" '
        /^windows_client:/ { inwc=1; next }
        inwc && /^[^ \t#]/ { inwc=0 }
        inwc && $1==sec":" { insec=1; next }
        insec && /^[^ \t#]/ { insec=0 }
        insec && $1==field":" {
            v=$0; sub(/^[^:]*:[ \t]*/, "", v); sub(/[ \t]*#.*/, "", v); gsub(/"/, "", v)
            print v; exit
        }
    ' "$CFG"
}

# 从 windows_client.architecture 列表提取架构
wc_archs() {
    awk '
        /^windows_client:/ { inwc=1; next }
        inwc && /^[^ \t#]/ { inwc=0 }
        inwc && $1=="architecture:" { inarch=1; next }
        inarch && /^[^ \t#]/ { inarch=0 }
        inarch && $1=="-" {
            v=$2; gsub(/"/, "", v); gsub(/#.*/, "", v)
            if (v != "") print v
        }
    ' "$CFG"
}

INST_SRC=$(wc_field installer source)
INST_OUT=$(wc_field installer output)
UNIN_SRC=$(wc_field uninstaller source)
UNIN_OUT=$(wc_field uninstaller output)
ARCHS=$(wc_archs)

# 默认值兜底
: "${INST_SRC:=cmd/ca-windows-client-installer}"
: "${INST_OUT:=installer/windows/ca-windows-client-installer.exe}"
: "${UNIN_SRC:=cmd/ca-windows-client-uninstaller}"
: "${UNIN_OUT:=installer/windows/ca-windows-client-uninstaller.exe}"
: "${ARCHS:=amd64}"

# 将 CA 证书复制到源码目录供 go:embed 使用（构建期拷贝，不入库）
cp "$CA" "$INST_SRC/ca.crt"
cp "$CA" "$UNIN_SRC/ca.crt"

# 版本号：git describe 注入 internal/version（运行时横幅可查；CA 变更须重装，
# 版本可识别陈旧安装包）。文件名保持稳定——build_release.sh 以 mtime 比对
# installer/windows/*.exe 与 ca.crt 的新鲜度，版本化文件名会永久误触发门禁。
VERSION=$(git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS="-s -w -X github.com/c1ngular/aiformly/internal/version.Version=$VERSION"

build_one() {
    src=$1; out=$2; arch=$3
    if [ "$arch" != "amd64" ]; then
        out=$(echo "$out" | sed "s/\.exe$/-$arch.exe/")
    fi
    mkdir -p "$(dirname "$out")"
    GOOS=windows GOARCH=$arch go build -trimpath -ldflags "$LDFLAGS" -o "$out" "./$src"
    echo "  $out"
}

echo "构建 Windows CA 客户端 $VERSION (配置: $CFG):"
for arch in $ARCHS; do
    build_one "$INST_SRC" "$INST_OUT" "$arch"
    build_one "$UNIN_SRC" "$UNIN_OUT" "$arch"
done

echo "构建完成。"
