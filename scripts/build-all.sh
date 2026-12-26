#!/usr/bin/env bash
# ==============================================================================
# PhoneManager v2 全栈本地一体化构建脚本（Linux / macOS Bash）
# 用法：
#   ./scripts/build-all.sh
#   VERSION=v2.0.0 GOOS=linux GOARCH=arm64 ./scripts/build-all.sh
#   ./scripts/build-all.sh --with-android
#   ./scripts/build-all.sh --skip-web
# ==============================================================================
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT_DIR="$(cd "${SCRIPT_DIR}/.." && pwd)"
WEB_DIR="${ROOT_DIR}/web"
SERVER_DIR="${ROOT_DIR}/server"
ANDROID_DIR="${ROOT_DIR}/android"
EMBED_DIST_DIR="${SERVER_DIR}/webdist/dist"
DIST_DIR="${ROOT_DIR}/dist"

SKIP_WEB=false
INCLUDE_ANDROID=false
AGENT_URL_ARG=()
AGENT_TOKEN_ARG=()

while [[ $# -gt 0 ]]; do
  case "$1" in
    --skip-web) SKIP_WEB=true; shift ;;
    --with-android) INCLUDE_ANDROID=true; shift ;;
    --agent-server-url) AGENT_URL_ARG=(--server-url "${2:-}"); shift 2 ;;
    --agent-server-url=*) AGENT_URL_ARG=(--server-url "${1#*=}"); shift ;;
    --agent-enrollment-token) AGENT_TOKEN_ARG=(--enrollment-token "${2:-}"); shift 2 ;;
    --agent-enrollment-token=*) AGENT_TOKEN_ARG=(--enrollment-token "${1#*=}"); shift ;;
    *)
      echo "[错误] 未知参数：$1（支持 --skip-web / --with-android / --agent-server-url / --agent-enrollment-token）" >&2
      exit 1
      ;;
  esac
done

VERSION="${VERSION:-$(git -C "${ROOT_DIR}" describe --tags --exact-match 2>/dev/null || echo "v2.0.0-dev")}"
COMMIT="$(git -C "${ROOT_DIR}" rev-parse --short HEAD 2>/dev/null || echo "local")"
BUILD_TIME="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
TARGET_OS="${GOOS:-$(go env GOOS)}"
TARGET_ARCH="${GOARCH:-$(go env GOARCH)}"

mkdir -p "${DIST_DIR}"

echo "============================================================"
echo "PhoneManager v2 全栈一体化构建"
echo "============================================================"
echo "版本     : ${VERSION} (${COMMIT})"
echo "构建时间 : ${BUILD_TIME}"
echo "目标平台 : ${TARGET_OS}/${TARGET_ARCH}"
echo ""

# ------------------------------------------------------------------------------
# 1. 构建前端并嵌入 Go embed.FS 目录
# ------------------------------------------------------------------------------
if [[ "${SKIP_WEB}" == "false" ]]; then
  echo "[1/3] 构建 Ant Design Pro V6 管理后台..."
  (
    cd "${WEB_DIR}"
    if [[ ! -d node_modules ]]; then
      if [[ -f package-lock.json ]]; then
        npm ci --no-audit --no-fund || {
          rm -rf node_modules
          npm install --no-audit --no-fund --no-package-lock
        }
      else
        npm install --no-audit --no-fund --no-package-lock
      fi
    fi
    npm run build || {
      npm install --no-audit --no-fund --no-package-lock
      npm run build
    }
  )

  echo "[2/3] 同步 web/dist 产物至 server/webdist/dist..."
  mkdir -p "${EMBED_DIST_DIR}"
  find "${EMBED_DIST_DIR}" -mindepth 1 ! -name '.gitkeep' -exec rm -rf {} +
  cp -r "${WEB_DIR}/dist/." "${EMBED_DIST_DIR}/"
else
  echo "[跳过] 已指定 --skip-web，保留当前 server/webdist/dist 内容。"
fi

# ------------------------------------------------------------------------------
# 2. CGO_ENABLED=0 编译 Go 一体化单二进制
# ------------------------------------------------------------------------------
echo "[3/3] 静态编译 Go 服务端 (CGO_ENABLED=0)..."
BIN_EXT=""
if [[ "${TARGET_OS}" == "windows" ]]; then
  BIN_EXT=".exe"
fi
OUT_BINARY="${DIST_DIR}/phonemanager${BIN_EXT}"
LDFLAGS="-s -w -X main.Version=${VERSION} -X main.Commit=${COMMIT} -X main.BuildTime=${BUILD_TIME}"

(
  cd "${SERVER_DIR}"
  CGO_ENABLED=0 GOOS="${TARGET_OS}" GOARCH="${TARGET_ARCH}" \
    go build -trimpath -ldflags="${LDFLAGS}" -o "${OUT_BINARY}" ./cmd/phonemanager
)

echo "[成功] 服务端产物：${OUT_BINARY} ($(du -h "${OUT_BINARY}" | awk '{print $1}'))"

# ------------------------------------------------------------------------------
# 3. 可选：构建 R8 压缩通用版 Android Agent APK
# ------------------------------------------------------------------------------
if [[ "${INCLUDE_ANDROID}" == "true" ]]; then
  echo ""
  echo "[附加] 构建 Android Agent Release APK (R8 压缩)..."
  chmod +x "${SCRIPT_DIR}/build-android.sh"
  "${SCRIPT_DIR}/build-android.sh" \
    --non-interactive \
    --no-save \
    --version "${VERSION}" \
    ${AGENT_URL_ARG[@]+"${AGENT_URL_ARG[@]}"} \
    ${AGENT_TOKEN_ARG[@]+"${AGENT_TOKEN_ARG[@]}"}
fi

echo ""
echo "全部构建任务完成，产物目录：${DIST_DIR}"
