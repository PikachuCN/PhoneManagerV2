#!/usr/bin/env bash
# ==============================================================================
# PhoneManager v2 Android Agent 本地快捷打包脚本（Linux / macOS Bash）
# 支持交互式记忆服务器地址至 android/local.properties、命令行注入或打空地址通用包
#
# 用法：
#   ./scripts/build-android.sh
#   ./scripts/build-android.sh --server-url "https://pm.example.com" --enrollment-token "PM-DEFAULT-ENROLL-2026"
#   ./scripts/build-android.sh --non-interactive --clear-server-url
# ==============================================================================
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT_DIR="$(cd "${SCRIPT_DIR}/.." && pwd)"
ANDROID_DIR="${ROOT_DIR}/android"
LOCAL_PROPS="${ANDROID_DIR}/local.properties"
DIST_DIR="${ROOT_DIR}/dist"

SERVER_URL=""
HAS_SERVER_URL=false
ENROLL_TOKEN=""
HAS_ENROLL_TOKEN=false
VERSION_TAG=""
SAVE_PROPS=true
SAVE_DEFAULT=false
CLEAR_URL=false
NON_INTERACTIVE=false

while [[ $# -gt 0 ]]; do
  case "$1" in
    --server-url)
      SERVER_URL="${2:-}"; HAS_SERVER_URL=true; shift 2 ;;
    --server-url=*)
      SERVER_URL="${1#*=}"; HAS_SERVER_URL=true; shift ;;
    --enrollment-token)
      ENROLL_TOKEN="${2:-}"; HAS_ENROLL_TOKEN=true; shift 2 ;;
    --enrollment-token=*)
      ENROLL_TOKEN="${1#*=}"; HAS_ENROLL_TOKEN=true; shift ;;
    --version)
      VERSION_TAG="${2:-}"; shift 2 ;;
    --version=*)
      VERSION_TAG="${1#*=}"; shift ;;
    --clear-server-url)
      CLEAR_URL=true; shift ;;
    --no-save)
      SAVE_PROPS=false; shift ;;
    --save-default)
      SAVE_DEFAULT=true; SAVE_PROPS=true; shift ;;
    --non-interactive)
      NON_INTERACTIVE=true; shift ;;
    *)
      echo "[错误] 未知参数：$1" >&2
      exit 1 ;;
  esac
done

read_local_prop() {
  local key="$1"
  if [[ ! -f "${LOCAL_PROPS}" ]]; then
    echo ""
    return
  fi
  awk -F'=' -v k="${key}" '$1 == k { sub(/^[^=]*=/, ""); gsub(/\\:/, ":"); gsub(/\\\\/, "\\"); print; exit }' "${LOCAL_PROPS}" | tr -d '\r'
}

set_local_prop() {
  local key="$1"
  local val="$2"
  local escaped="${val//\\/\\\\}"
  mkdir -p "$(dirname "${LOCAL_PROPS}")"
  touch "${LOCAL_PROPS}"
  if grep -q "^${key}=" "${LOCAL_PROPS}" 2>/dev/null; then
    awk -v k="${key}" -v v="${escaped}" 'BEGIN{FS=OFS="="} $1==k {$0=k"="v} {print}' "${LOCAL_PROPS}" > "${LOCAL_PROPS}.tmp"
    mv "${LOCAL_PROPS}.tmp" "${LOCAL_PROPS}"
  else
    echo "${key}=${escaped}" >> "${LOCAL_PROPS}"
  fi
}

# 检测 JAVA_HOME
if [[ -z "${JAVA_HOME:-}" ]]; then
  for cand in \
    "/Applications/Android Studio.app/Contents/jbr/Contents/Home" \
    "/opt/android-studio/jbr" \
    "/usr/lib/jvm/java-17-openjdk-amd64" \
    "/usr/lib/jvm/temurin-17-jdk-amd64"; do
    if [[ -x "${cand}/bin/java" ]]; then
      export JAVA_HOME="${cand}"
      break
    fi
  done
fi

# 检测 Android SDK
SDK_DIR="$(read_local_prop "sdk.dir")"
if [[ -z "${SDK_DIR}" ]]; then
  for cand in "${ANDROID_HOME:-}" "${ANDROID_SDK_ROOT:-}" "${HOME}/Android/Sdk" "${HOME}/Library/Android/sdk"; do
    if [[ -n "${cand}" && -d "${cand}" ]]; then
      SDK_DIR="${cand}"
      set_local_prop "sdk.dir" "${SDK_DIR}"
      break
    fi
  done
fi

if [[ -z "${VERSION_TAG}" ]]; then
  VERSION_TAG="$(git -C "${ROOT_DIR}" describe --tags --exact-match 2>/dev/null || echo "v2.0.0")"
fi
VER_NAME="${VERSION_TAG#v}"
BASE_VER="${VER_NAME%%-*}"
IFS='.' read -r MAJOR MINOR PATCH <<< "${BASE_VER}"
MAJOR="${MAJOR:-2}"; MINOR="${MINOR:-0}"; PATCH="${PATCH:-0}"
VER_CODE=$(( MAJOR * 10000 + MINOR * 100 + PATCH ))

PREV_URL="$(read_local_prop "agent.serverUrl")"
PREV_TOK="$(read_local_prop "agent.enrollmentToken")"

RESOLVED_URL=""
RESOLVED_TOK=""

if [[ "${CLEAR_URL}" == "true" ]]; then
  RESOLVED_URL=""
  RESOLVED_TOK=""
  if [[ "${SAVE_DEFAULT}" != "true" ]]; then
    SAVE_PROPS=false
  fi
elif [[ "${HAS_SERVER_URL}" == "true" || "${NON_INTERACTIVE}" == "true" || ! -t 0 ]]; then
  if [[ "${HAS_SERVER_URL}" == "true" ]]; then
    [[ "${SERVER_URL}" == "-" ]] && RESOLVED_URL="" || RESOLVED_URL="${SERVER_URL%/}"
  elif [[ -n "${AGENT_SERVER_URL:-}" ]]; then
    RESOLVED_URL="${AGENT_SERVER_URL%/}"
  else
    RESOLVED_URL="${PREV_URL}"
  fi

  if [[ "${HAS_ENROLL_TOKEN}" == "true" ]]; then
    [[ "${ENROLL_TOKEN}" == "-" ]] && RESOLVED_TOK="" || RESOLVED_TOK="${ENROLL_TOKEN}"
  elif [[ -n "${AGENT_ENROLLMENT_TOKEN:-}" ]]; then
    RESOLVED_TOK="${AGENT_ENROLLMENT_TOKEN}"
  elif [[ -n "${RESOLVED_URL}" ]]; then
    RESOLVED_TOK="${PREV_TOK}"
  fi
else
  echo "============================================================"
  echo "PhoneManager Android Agent 本地快捷打包向导"
  echo "============================================================"
  if [[ -z "${PREV_URL}" ]]; then
    read -r -p "1. 内置服务器地址 (当前为空，直接回车打通用空地址包): " IN_URL
  else
    read -r -p "1. 内置服务器地址 (回车沿用: ${PREV_URL} | 输入 - 打空地址通用包): " IN_URL
  fi
  if [[ -z "${IN_URL}" ]]; then
    RESOLVED_URL="${PREV_URL}"
  elif [[ "${IN_URL}" == "-" ]]; then
    RESOLVED_URL=""
  else
    RESOLVED_URL="${IN_URL%/}"
  fi

  if [[ -n "${RESOLVED_URL}" ]]; then
    DEF_TOK="${PREV_TOK:-PM-DEFAULT-ENROLL-2026}"
    read -r -p "2. 内置首次注册口令 (回车使用: ${DEF_TOK} | 输入 - 留空): " IN_TOK
    if [[ -z "${IN_TOK}" ]]; then
      RESOLVED_TOK="${DEF_TOK}"
    elif [[ "${IN_TOK}" == "-" ]]; then
      RESOLVED_TOK=""
    else
      RESOLVED_TOK="${IN_TOK}"
    fi
  fi
fi

BACKUP_PROPS=""
cleanup_props() {
  if [[ -n "${BACKUP_PROPS}" && -f "${BACKUP_PROPS}" ]]; then
    mv "${BACKUP_PROPS}" "${LOCAL_PROPS}"
  fi
}
trap cleanup_props EXIT

if [[ "${SAVE_PROPS}" == "true" ]]; then
  set_local_prop "agent.serverUrl" "${RESOLVED_URL}"
  set_local_prop "agent.enrollmentToken" "${RESOLVED_TOK}"
elif [[ "${CLEAR_URL}" == "true" && -f "${LOCAL_PROPS}" ]]; then
  BACKUP_PROPS="$(mktemp)"
  cp "${LOCAL_PROPS}" "${BACKUP_PROPS}"
  set_local_prop "agent.serverUrl" ""
  set_local_prop "agent.enrollmentToken" ""
fi

URL_DISPLAY="${RESOLVED_URL:-<空 - GitHub 通用包（手机升级保留原地址）>}"

echo "============================================================"
echo "开始编译 PhoneManager Android Agent (R8 Release)"
echo "============================================================"
echo "版本           : ${VER_NAME} (versionCode=${VER_CODE})"
echo "内置服务器地址 : ${URL_DISPLAY}"
echo ""

(
  cd "${ANDROID_DIR}"
  chmod +x gradlew
  AGENT_SERVER_URL="${RESOLVED_URL}" \
  AGENT_ENROLLMENT_TOKEN="${RESOLVED_TOK}" \
  ./gradlew assembleRelease \
    -PversionName="${VER_NAME}" \
    -PversionCode="${VER_CODE}" \
    -PagentServerUrl="${RESOLVED_URL}" \
    -PagentEnrollmentToken="${RESOLVED_TOK}" \
    --no-daemon
)

mkdir -p "${DIST_DIR}"
RAW_APK="$(find "${ANDROID_DIR}/app/build/outputs/apk/release" -name '*.apk' | head -n 1)"
if [[ -z "${RAW_APK}" ]]; then
  echo "[错误] 未找到编译产出的 Release APK" >&2
  exit 1
fi

APK_OUT="${DIST_DIR}/PhoneManager-Agent-${VERSION_TAG}-release.apk"
cp "${RAW_APK}" "${APK_OUT}"

if unzip -l "${APK_OUT}" | grep -q '\.so$'; then
  echo "[错误] Release APK 中检测到禁止携带的 .so 原生库！" >&2
  exit 1
fi

APK_SIZE="$(du -h "${APK_OUT}" | awk '{print $1}')"
if command -v sha256sum >/dev/null 2>&1; then
  APK_SHA256="$(sha256sum "${APK_OUT}" | awk '{print $1}')"
else
  APK_SHA256="$(shasum -a 256 "${APK_OUT}" | awk '{print $1}')"
fi

SIG_CHECKSUM=""
if [[ -n "${SDK_DIR}" && -d "${SDK_DIR}/build-tools" ]]; then
  APKSIGNER="$(find "${SDK_DIR}/build-tools" -name apksigner 2>/dev/null | sort -V | tail -n 1 || true)"
  if [[ -n "${APKSIGNER}" ]]; then
    CERT_HEX="$("${APKSIGNER}" verify --print-certs "${APK_OUT}" 2>/dev/null | grep -m1 'certificate SHA-256 digest:' | awk '{print $NF}' || true)"
    if [[ -n "${CERT_HEX}" ]] && command -v python3 >/dev/null 2>&1; then
      SIG_CHECKSUM="$(python3 -c 'import sys,base64; print(base64.urlsafe_b64encode(bytes.fromhex(sys.argv[1])).decode().rstrip("="))' "${CERT_HEX}")"
    fi
  fi
fi

echo ""
echo "============================================================"
echo "[成功] Android Agent Release APK 构建完成"
echo "============================================================"
echo "输出文件           : ${APK_OUT}"
echo "安装包体积         : ${APK_SIZE} (0 个 .so 原生库)"
echo "APK SHA-256        : ${APK_SHA256}"
echo "内置服务器地址     : ${URL_DISPLAY}"
if [[ -n "${SIG_CHECKSUM}" ]]; then
  echo "SIGNATURE_CHECKSUM : ${SIG_CHECKSUM}"
fi
echo ""
