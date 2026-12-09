#!/usr/bin/env sh
# 生成 Docker 测试环境所需的本地 CA 与服务端 HTTPS 证书
# （SAN: localhost / 127.0.0.1 + 本机局域网 IP）。
# 局域网 IP 自动探测并合并进运行时临时配置：committed 的 cert.docker.yaml
# 保持部署中立，任何开发机直接跑本脚本即可经 https://<局域网IP> 联调。
# 产物输出到 docker/test-certs/（已 gitignore），不影响生产 certs/ 目录。
set -eu

cd "$(dirname "$0")/.."

mkdir -p bin
go build -o bin/cert-tool ./cmd/cert-tool

# 局域网 IP 探测：macOS 取 en0/en1 主地址；Linux 回落 hostname -I 首列。
# 探测失败/取到回环地址时跳过追加，仅保留 localhost SAN。
LAN_IP=$(ipconfig getifaddr en0 2>/dev/null \
  || ipconfig getifaddr en1 2>/dev/null \
  || (hostname -I 2>/dev/null | awk '{print $1}') \
  || true)
CERT_CFG="docker/cert.docker.yaml"
if [ -n "${LAN_IP:-}" ] && [ "$LAN_IP" != "127.0.0.1" ]; then
  CERT_CFG=$(mktemp)
  trap 'rm -f "$CERT_CFG"' EXIT
  awk -v ip="$LAN_IP" '
    /^  ip_san:/ { print; print "    - \"" ip "\""; next }
    { print }
  ' docker/cert.docker.yaml > "$CERT_CFG"
  echo "追加局域网 IP SAN: $LAN_IP"
fi

# recreate：已存在则归档重建，脚本可重复执行
bin/cert-tool ca recreate --config "$CERT_CFG"
bin/cert-tool https recreate --config "$CERT_CFG"
bin/cert-tool https sign --config "$CERT_CFG"
bin/cert-tool https verify --config "$CERT_CFG"

echo "测试证书就绪: docker/test-certs/"
