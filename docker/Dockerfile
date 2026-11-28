# ==========================================
# Aiformly 服务端测试镜像（多阶段构建）
# SQLite 驱动为纯 Go 实现（modernc.org/sqlite），
# 关闭 CGO 即可产出静态二进制。
# ==========================================

# 构建阶段
FROM golang:1.27.4-alpine AS build
WORKDIR /src

COPY go.mod go.sum ./
RUN go mod download

COPY cmd ./cmd
COPY internal ./internal
COPY migrations ./migrations
COPY frontend/embed.go ./frontend/
COPY frontend/dist/ ./frontend/dist/

# 版本注入：容器内无 .git，无法 VCS 烙印，由构建方传入
# （docker compose 传 AIFORMLY_VERSION，缺省 dev）
ARG APP_VERSION=dev
RUN CGO_ENABLED=0 go build -trimpath \
    -ldflags "-s -w -X github.com/c1ngular/aiformly/internal/version.Version=${APP_VERSION}" \
    -o /out/aiformly ./cmd/aiformly

# 运行阶段
FROM alpine:3.21

RUN apk add --no-cache ca-certificates \
    && adduser -D -H -u 10001 aiformly \
    && mkdir -p /var/lib/aiformly /var/backups/aiformly/app /opt/aiformly/certs /etc/aiformly/keys \
    && chown -R aiformly:aiformly /var/lib/aiformly /var/backups/aiformly /opt/aiformly/certs /etc/aiformly/keys

COPY --from=build /out/aiformly /usr/local/bin/aiformly
# 界面主题预设：app.theme 按进程工作目录下 themes/ 解析（docs/theme_design.md）
WORKDIR /opt/aiformly
COPY themes/ /opt/aiformly/themes/

USER aiformly

EXPOSE 80 443

HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 \
    CMD wget -q --no-check-certificate -O /dev/null https://127.0.0.1/api/health || exit 1

ENTRYPOINT ["/usr/local/bin/aiformly", "-config", "/etc/aiformly/app.yaml"]
