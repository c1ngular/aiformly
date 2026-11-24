#!/bin/sh
# 交叉编译 Windows CA 客户端安装/卸载程序。
# 两个 EXE 都内嵌 certs/ca/ca.crt，因此 ca recreate 重建 CA 后必须重新运行本脚本。
set -e
cd "$(dirname "$0")/.."

CA=certs/ca/ca.crt
if [ ! -f "$CA" ]; then
    echo "错误: 未找到 $CA，请先执行 cert-tool ca create" >&2
    exit 1
fi

# 将 CA 证书复制到各 cmd 目录供 go:embed 使用（构建期拷贝，不入库）
cp "$CA" cmd/ca-windows-client-installer/ca.crt
cp "$CA" cmd/ca-windows-client-uninstaller/ca.crt

mkdir -p bin/windows
GOOS=windows GOARCH=amd64 go build -trimpath -ldflags "-s -w" \
    -o bin/windows/ca-windows-client-installer.exe ./cmd/ca-windows-client-installer
GOOS=windows GOARCH=amd64 go build -trimpath -ldflags "-s -w" \
    -o bin/windows/ca-windows-client-uninstaller.exe ./cmd/ca-windows-client-uninstaller

echo "构建完成:"
ls -l bin/windows/*.exe
