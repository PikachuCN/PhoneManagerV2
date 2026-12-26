#!/usr/bin/env bash
# ==============================================================================
# 生成 PhoneManager Android Agent 固定企业签名密钥（Keystore）
# 同时输出：
#   1. Android Enterprise 开箱扫码配机所需的 SIGNATURE_CHECKSUM (URL-safe Base64 SHA-256)
#   2. GitHub Actions Secrets 所需的 ANDROID_KEYSTORE_BASE64 与密码配置
# 用法：
#   ./scripts/generate-keystore.sh [输出路径] [别名]
# ==============================================================================
set -euo pipefail

OUTPUT_PATH="${1:-./android/phonemanager-v2.keystore}"
ALIAS="${2:-phonemanager_v2}"
STORE_PASSWORD="${STORE_PASSWORD:-}"
KEY_PASSWORD="${KEY_PASSWORD:-}"
DNAME="${DNAME:-CN=PhoneManager Enterprise, OU=IT Operations, O=MCMS, L=Shenzhen, ST=Guangdong, C=CN}"
VALIDITY_DAYS="${VALIDITY_DAYS:-36500}"
FORCE="${FORCE:-false}"

if ! command -v keytool >/dev/null 2>&1; then
  echo "[错误] 未找到 keytool，请安装 JDK 17+ 并配置 PATH / JAVA_HOME。" >&2
  exit 1
fi

if ! command -v openssl >/dev/null 2>&1; then
  echo "[错误] 未找到 openssl，请安装 openssl 后重试。" >&2
  exit 1
fi

if [[ -f "${OUTPUT_PATH}" ]]; then
  if [[ "${FORCE}" != "true" ]]; then
    echo "[错误] 密钥文件已存在：${OUTPUT_PATH}。如需覆盖请设置 FORCE=true（警告：更换签名会导致已安装设备无法覆盖升级！）。" >&2
    exit 1
  fi
  rm -f "${OUTPUT_PATH}"
fi

mkdir -p "$(dirname "${OUTPUT_PATH}")"

if [[ -z "${STORE_PASSWORD}" ]]; then
  STORE_PASSWORD="$(openssl rand -base64 24 | tr -dc 'A-Za-z0-9' | head -c 24)"
fi
if [[ -z "${KEY_PASSWORD}" ]]; then
  KEY_PASSWORD="${STORE_PASSWORD}"
fi

echo "============================================================"
echo "PhoneManager Android Agent 固定企业签名密钥生成工具"
echo "============================================================"
echo "输出路径 : ${OUTPUT_PATH}"
echo "密钥别名 : ${ALIAS}"
echo "有效期   : ${VALIDITY_DAYS} 天"

keytool -genkeypair \
  -v \
  -storetype PKCS12 \
  -keystore "${OUTPUT_PATH}" \
  -alias "${ALIAS}" \
  -keyalg RSA \
  -keysize 2048 \
  -validity "${VALIDITY_DAYS}" \
  -storepass "${STORE_PASSWORD}" \
  -keypass "${KEY_PASSWORD}" \
  -dname "${DNAME}" >/dev/null

TMP_CER="$(mktemp)"
trap 'rm -f "${TMP_CER}"' EXIT

keytool -exportcert \
  -keystore "${OUTPUT_PATH}" \
  -alias "${ALIAS}" \
  -storepass "${STORE_PASSWORD}" \
  -file "${TMP_CER}" >/dev/null

# SHA-256 HEX 指纹与 Android Enterprise QR Provisioning 所需的 URL-safe Base64（无 '=' 填充）
SHA256_HEX="$(openssl dgst -sha256 "${TMP_CER}" | awk '{print toupper($NF)}' | sed 's/../&:/g;s/:$//')"
SIGNATURE_CHECKSUM="$(openssl dgst -sha256 -binary "${TMP_CER}" | openssl base64 -A | tr '+/' '-_' | tr -d '=')"

# Base64 编码 Keystore（兼容 Linux GNU base64 与 macOS base64）
if base64 --help 2>&1 | grep -q '\-w'; then
  KEYSTORE_BASE64="$(base64 -w 0 "${OUTPUT_PATH}")"
else
  KEYSTORE_BASE64="$(base64 "${OUTPUT_PATH}" | tr -d '\n')"
fi

ABS_PATH="$(cd "$(dirname "${OUTPUT_PATH}")" && pwd)/$(basename "${OUTPUT_PATH}")"

echo ""
echo "[成功] 签名密钥已生成，请妥善加密离线备份，严禁提交到 Git 仓库！"
echo ""
echo "------------------------------------------------------------"
echo "1. Android Enterprise 开箱扫码配机签名校验和 (SIGNATURE_CHECKSUM)"
echo "------------------------------------------------------------"
echo "SHA-256 (HEX)      : ${SHA256_HEX}"
echo "SIGNATURE_CHECKSUM : ${SIGNATURE_CHECKSUM}"
echo "说明：将 SIGNATURE_CHECKSUM 填入管理后台「新机配机中心 → 企业模式配机二维码」的签名校验和字段。"
echo ""
echo "------------------------------------------------------------"
echo "2. GitHub Actions Secrets 配置项（用于 release.yml 自动签名发版）"
echo "------------------------------------------------------------"
echo "ANDROID_KEY_ALIAS=${ALIAS}"
echo "ANDROID_KEYSTORE_PASSWORD=${STORE_PASSWORD}"
echo "ANDROID_KEY_PASSWORD=${KEY_PASSWORD}"
echo "ANDROID_KEYSTORE_BASE64=${KEYSTORE_BASE64}"
echo ""
echo "------------------------------------------------------------"
echo "3. 本地构建环境变量参考（Bash，与 android/app/build.gradle.kts 对齐）"
echo "------------------------------------------------------------"
echo "export ANDROID_KEYSTORE_FILE=\"${ABS_PATH}\""
echo "export ANDROID_KEYSTORE_PASSWORD=\"${STORE_PASSWORD}\""
echo "export ANDROID_KEY_ALIAS=\"${ALIAS}\""
echo "export ANDROID_KEY_PASSWORD=\"${KEY_PASSWORD}\""
echo ""
