#!/usr/bin/env sh
# 生成 Docker 测试环境所需的本地 CA 与服务端 HTTPS 证书（SAN: localhost / 127.0.0.1）。
# 产物输出到 docker/test-certs/（已 gitignore），不影响生产 certs/ 目录。
set -eu

cd "$(dirname "$0")/.."

mkdir -p bin
go build -o bin/cert-tool ./cmd/cert-tool

# recreate：已存在则归档重建，脚本可重复执行
bin/cert-tool ca recreate --config docker/cert.docker.yaml
bin/cert-tool https recreate --config docker/cert.docker.yaml
bin/cert-tool https sign --config docker/cert.docker.yaml
bin/cert-tool https verify --config docker/cert.docker.yaml

echo "测试证书就绪: docker/test-certs/"
