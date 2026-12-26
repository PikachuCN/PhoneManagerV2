# ==============================================================================
# PhoneManager v2 - 三阶段静态一体化构建 Dockerfile (~30MB 生产镜像)
#   Stage 1: Node 22 构建 Ant Design Pro V6 前端静态资源
#   Stage 2: Go 1.24 (CGO_ENABLED=0) 内嵌前端并静态编译单一可执行文件
#   Stage 3: Alpine 3.21 非 root 极简运行时（支持 HEALTHCHECK 与多架构）
# ==============================================================================

# ------------------------------------------------------------------------------
# Stage 1: 构建前端 SPA (Ant Design Pro V6)
# ------------------------------------------------------------------------------
FROM --platform=$BUILDPLATFORM node:22-alpine AS web-builder

RUN apk add --no-cache libc6-compat

WORKDIR /src/web

COPY web/package.json web/package-lock.json* ./
RUN if [ -f package-lock.json ]; then \
        npm ci --no-audit --no-fund || (rm -rf node_modules && npm install --no-audit --no-fund --no-package-lock); \
    else \
        npm install --no-audit --no-fund --no-package-lock; \
    fi

COPY web/ ./
RUN npm run build || (npm install --no-audit --no-fund --no-package-lock && npm run build)

# ------------------------------------------------------------------------------
# Stage 2: 静态编译 Go 一体化服务端（embed.FS 内嵌 web/dist）
# ------------------------------------------------------------------------------
FROM --platform=$BUILDPLATFORM golang:1.24-alpine AS server-builder

ARG TARGETOS=linux
ARG TARGETARCH=amd64
ARG TARGETVARIANT=""
ARG VERSION=dev
ARG COMMIT=unknown
ARG BUILD_TIME=unknown

WORKDIR /src/server

COPY server/go.mod server/go.sum* ./
RUN go mod download

COPY server/ ./

# 将 Stage 1 编译产物嵌入 server/webdist/dist
RUN rm -rf ./webdist/dist/*
COPY --from=web-builder /src/web/dist/ ./webdist/dist/

RUN GOARM_VAL="" \
    && if [ "${TARGETARCH}" = "arm" ]; then \
         GOARM_VAL="${TARGETVARIANT#v}"; \
         GOARM_VAL="${GOARM_VAL:-7}"; \
       fi \
    && CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} GOARM=${GOARM_VAL} \
    go build -trimpath \
    -ldflags="-s -w -X main.Version=${VERSION} -X main.Commit=${COMMIT} -X main.BuildTime=${BUILD_TIME}" \
    -o /out/phonemanager \
    ./cmd/phonemanager

# ------------------------------------------------------------------------------
# Stage 3: 极简安全生产镜像 (Alpine 3.21 + 非 root 用户)
# ------------------------------------------------------------------------------
FROM alpine:3.21

LABEL org.opencontainers.image.title="PhoneManager v2" \
      org.opencontainers.image.description="Enterprise Business Phone Management Platform (Go + Ant Design Pro V6)" \
      org.opencontainers.image.source="https://github.com/PikachuCN/PhoneManagerV2"

RUN apk add --no-cache ca-certificates tzdata \
    && addgroup -S -g 10001 phonemanager \
    && adduser -S -u 10001 -G phonemanager -H -s /sbin/nologin phonemanager \
    && mkdir -p /app/data /app/data/apks /app/data/wallpapers /app/data/backups /app/data/snapshots /app/data/geo \
    && chown -R phonemanager:phonemanager /app

WORKDIR /app

COPY --from=server-builder --chown=phonemanager:phonemanager /out/phonemanager /app/phonemanager

USER phonemanager

ENV TZ=Asia/Shanghai \
    PM_HTTP_ADDR=:5000 \
    PM_SOCKS5_ADDR=:1080 \
    PM_DATA_DIR=/app/data \
    PM_GIN_MODE=release

# 5000: HTTP/WebSocket/Agent隧道 | 1080: 统一SOCKS5入口 | 10000-10100: 可选单机专属端口池
EXPOSE 5000 1080 10000-10100

VOLUME ["/app/data"]

HEALTHCHECK --interval=30s --timeout=5s --start-period=15s --retries=3 \
    CMD wget -qO- http://127.0.0.1:5000/api/v1/system/version >/dev/null 2>&1 || exit 1

ENTRYPOINT ["/app/phonemanager"]
