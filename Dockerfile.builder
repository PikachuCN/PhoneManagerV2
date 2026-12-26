# ==============================================================================
# PhoneManager v2 - 可选内置 Android 编译环境生产镜像 (Dockerfile.builder)
#   适用于希望直接在容器内实现「Android Agent 源码自动同步 + 本地极速 Gradle 编译」
#   的企业运维场景（默认生产环境仍可使用 ~30MB 极简 Dockerfile + GitHub Actions 云编译兜底）。
#
#   Stage 1: Node 22 构建 Ant Design Pro V6 前端静态资源
#   Stage 2: Go 1.24 (CGO_ENABLED=0) 内嵌前端静态编译单二进制
#   Stage 3: eclipse-temurin:17-jdk-jammy + git + Android SDK 35 (platforms;android-35 & build-tools;35.0.0)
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
# Stage 3: 运行时 + JDK 17 + Git + Android SDK 35 (非 root 用户 10001)
# ------------------------------------------------------------------------------
FROM eclipse-temurin:17-jdk-jammy

LABEL org.opencontainers.image.title="PhoneManager v2 (Android Source Builder)" \
      org.opencontainers.image.description="PhoneManager v2 with embedded JDK 17 + Android SDK 35 for in-container Agent source auto-build" \
      org.opencontainers.image.source="https://github.com/PikachuCN/PhoneManagerV2"

ARG ANDROID_CMDLINE_TOOLS_URL="https://dl.google.com/android/repository/commandlinetools-linux-11076708_latest.zip"

ENV DEBIAN_FRONTEND=noninteractive \
    TZ=Asia/Shanghai \
    ANDROID_HOME=/opt/android-sdk \
    ANDROID_SDK_ROOT=/opt/android-sdk \
    GRADLE_USER_HOME=/home/phonemanager/.gradle \
    PM_HTTP_ADDR=:5000 \
    PM_SOCKS5_ADDR=:1080 \
    PM_DATA_DIR=/app/data \
    PM_GIN_MODE=release

ENV PATH="${ANDROID_HOME}/cmdline-tools/latest/bin:${ANDROID_HOME}/platform-tools:${ANDROID_HOME}/build-tools/35.0.0:${PATH}"

RUN apt-get update \
    && apt-get install -y --no-install-recommends ca-certificates curl git unzip tzdata \
    && rm -rf /var/lib/apt/lists/* \
    && ln -snf "/usr/share/zoneinfo/${TZ}" /etc/localtime && echo "${TZ}" > /etc/timezone \
    && mkdir -p "${ANDROID_HOME}/cmdline-tools" \
    && curl -fsSL "${ANDROID_CMDLINE_TOOLS_URL}" -o /tmp/cmdline-tools.zip \
    && unzip -q /tmp/cmdline-tools.zip -d "${ANDROID_HOME}/cmdline-tools" \
    && mv "${ANDROID_HOME}/cmdline-tools/cmdline-tools" "${ANDROID_HOME}/cmdline-tools/latest" \
    && rm -f /tmp/cmdline-tools.zip \
    && yes | "${ANDROID_HOME}/cmdline-tools/latest/bin/sdkmanager" --licenses >/dev/null \
    && "${ANDROID_HOME}/cmdline-tools/latest/bin/sdkmanager" \
        "platform-tools" \
        "platforms;android-35" \
        "build-tools;35.0.0" \
    && groupadd -g 10001 phonemanager \
    && useradd -m -u 10001 -g 10001 -s /bin/bash phonemanager \
    && mkdir -p /app/data /app/data/apks /app/data/wallpapers /app/data/backups /app/data/snapshots /app/data/geo /app/data/keystore /app/data/agent-src /home/phonemanager/.gradle \
    && chown -R phonemanager:phonemanager /app /home/phonemanager "${ANDROID_HOME}"

WORKDIR /app

COPY --from=server-builder --chown=phonemanager:phonemanager /out/phonemanager /app/phonemanager

USER phonemanager

EXPOSE 5000 1080 10000-10100

VOLUME ["/app/data", "/home/phonemanager/.gradle"]

HEALTHCHECK --interval=30s --timeout=5s --start-period=15s --retries=3 \
    CMD curl -fsS http://127.0.0.1:5000/api/v1/system/version >/dev/null 2>&1 || exit 1

ENTRYPOINT ["/app/phonemanager"]
