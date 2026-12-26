#!/usr/bin/env bash
# ==============================================================================
# PhoneManager v2 一键发版与 Tag 推送脚本（Linux / macOS Bash）
#
# 用法：
#   ./scripts/release.sh                          # 交互式引导发版
#   ./scripts/release.sh --bump patch             # 补丁号递增发版
#   ./scripts/release.sh --bump minor             # 次版本递增发版
#   ./scripts/release.sh --bump major             # 主版本递增发版
#   ./scripts/release.sh --bump beta              # Beta 预发布发版
#   ./scripts/release.sh --version v2.1.0         # 指定版本号发版
#   ./scripts/release.sh --push-only              # 仅推送当前分支
#   ./scripts/release.sh --bump patch --dry-run   # 演练模式（不实际打 Tag / 推送）
#   ./scripts/release.sh --version v2.1.0 --no-push
# ==============================================================================
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/.." && pwd)"

BUMP=""
VERSION=""
REMOTE="origin"
NOTES=""
PUSH_ONLY=false
ALLOW_DIRTY=false
DRY_RUN=false
NO_PUSH=false

while [[ $# -gt 0 ]]; do
  case "$1" in
    --bump)
      BUMP="${2:-}"; shift 2 ;;
    --bump=*)
      BUMP="${1#*=}"; shift ;;
    --version)
      VERSION="${2:-}"; shift 2 ;;
    --version=*)
      VERSION="${1#*=}"; shift ;;
    --remote)
      REMOTE="${2:-}"; shift 2 ;;
    --remote=*)
      REMOTE="${1#*=}"; shift ;;
    --notes)
      NOTES="${2:-}"; shift 2 ;;
    --notes=*)
      NOTES="${1#*=}"; shift ;;
    --push-only)
      PUSH_ONLY=true; shift ;;
    --allow-dirty)
      ALLOW_DIRTY=true; shift ;;
    --dry-run)
      DRY_RUN=true; shift ;;
    --no-push)
      NO_PUSH=true; shift ;;
    -h|--help)
      sed -n '2,15p' "$0"
      exit 0 ;;
    *)
      echo "[错误] 未知参数：$1" >&2
      exit 1 ;;
  esac
done

if [[ "${PUSH_ONLY}" == "true" && ( -n "${BUMP}" || -n "${VERSION}" ) ]]; then
  echo "[错误] --push-only 不能与 --bump 或 --version 同时使用。" >&2
  exit 1
fi
if [[ -n "${BUMP}" && -n "${VERSION}" ]]; then
  echo "[错误] --bump 与 --version 只能二选一。" >&2
  exit 1
fi
if [[ -n "${BUMP}" && ! "${BUMP}" =~ ^(patch|minor|major|beta)$ ]]; then
  echo "[错误] --bump 仅支持 patch | minor | major | beta。" >&2
  exit 1
fi
if [[ -n "${VERSION}" && ! "${VERSION}" =~ ^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$ ]]; then
  echo "[错误] --version 格式错误（需形如 v2.1.0 或 v2.1.0-beta.1）：${VERSION}" >&2
  exit 1
fi

cd "${REPO_ROOT}"

echo ""
echo "============================================================"
echo "  PhoneManager v2 一键全平台发版工具 (Release & Tag)"
echo "============================================================"

BRANCH="$(git rev-parse --abbrev-ref HEAD)"
if [[ "${BRANCH}" == "HEAD" ]]; then
  echo "[错误] 当前处于 detached HEAD，无法推送分支。" >&2
  exit 1
fi

REMOTE_URL="$(git remote get-url "${REMOTE}" 2>/dev/null || echo "https://github.com/PikachuCN/PhoneManagerV2")"
REPO_WEB_URL="${REMOTE_URL%.git}"
if [[ "${REPO_WEB_URL}" == git@github.com:* ]]; then
  REPO_WEB_URL="https://github.com/${REPO_WEB_URL#git@github.com:}"
fi

# 1. 检查工作区洁净度
DIRTY_OUT="$(git status --porcelain)"
if [[ -n "${DIRTY_OUT}" && "${ALLOW_DIRTY}" != "true" ]]; then
  echo "[错误] 工作区存在未提交改动，请先提交或暂存（或传入 --allow-dirty）：" >&2
  echo "${DIRTY_OUT}" | head -n 15 >&2
  exit 1
fi

# 2. 同步远端 Tag
echo ""
echo "-> 正在从 ${REMOTE} 同步远端 Tag ..."
if ! git fetch "${REMOTE}" --tags --quiet 2>/dev/null; then
  echo "[提示] 远端 Tag 同步失败（可能离线），将基于本地缓存推算版本。"
fi

LATEST_TAG="$(git tag --list 'v*' --sort=-v:refname | head -n 1 || true)"
LATEST_STABLE_TAG="$(git tag --list 'v*' --sort=-v:refname | grep -E '^v[0-9]+\.[0-9]+\.[0-9]+$' | head -n 1 || true)"
HEAD_SHA="$(git rev-parse --short HEAD)"
TAGS_AT_HEAD="$(git tag --points-at HEAD | tr '\n' ' ' | sed 's/ $//')"

if [[ -n "${LATEST_TAG}" ]]; then
  COMMITS_SINCE="$(git rev-list "${LATEST_TAG}..HEAD" --count)"
else
  COMMITS_SINCE="$(git rev-list HEAD --count)"
fi

echo ""
echo "------------------------ 当前仓库状态 ------------------------"
echo "  当前分支      : ${BRANCH} (${HEAD_SHA})"
echo "  远端仓库      : ${REPO_WEB_URL}"
echo "  最新 Tag      : ${LATEST_TAG:-(尚无历史版本 Tag)}"
echo "  未发版提交数  : ${COMMITS_SINCE} 条"
if [[ -n "${TAGS_AT_HEAD}" ]]; then
  echo "  HEAD 已有 Tag : ${TAGS_AT_HEAD}"
fi
if [[ -n "${DIRTY_OUT}" ]]; then
  echo "  工作区状态    : 存在未提交改动（已启用 --allow-dirty）"
else
  echo "  工作区状态    : 洁净 (clean)"
fi

echo ""
if [[ -n "${LATEST_TAG}" ]]; then
  echo "-------------------- 自 ${LATEST_TAG} 以来的提交 --------------------"
  if [[ "${COMMITS_SINCE}" -gt 0 ]]; then
    git -c core.quotepath=false log "${LATEST_TAG}..HEAD" --oneline --no-decorate -n 15 | sed 's/^/  /'
  else
    echo "  (无新增提交)"
  fi
else
  echo "-------------------- 最近中文里程碑提交 --------------------"
  git -c core.quotepath=false log --oneline --no-decorate -n 12 | sed 's/^/  /'
fi

# 3. 推算候选版本
NEXT_PATCH="v2.1.0"
NEXT_MINOR="v2.2.0"
NEXT_MAJOR="v3.0.0"
NEXT_BETA="v2.1.0-beta.1"

if [[ -n "${LATEST_TAG}" ]]; then
  if [[ -n "${LATEST_STABLE_TAG}" && "${LATEST_STABLE_TAG}" =~ ^v([0-9]+)\.([0-9]+)\.([0-9]+)$ ]]; then
    MAJ="${BASH_REMATCH[1]}"; MIN="${BASH_REMATCH[2]}"; PAT="${BASH_REMATCH[3]}"
    NEXT_PATCH="v${MAJ}.${MIN}.$((PAT + 1))"
    NEXT_MINOR="v${MAJ}.$((MIN + 1)).0"
    NEXT_MAJOR="v$((MAJ + 1)).0.0"
  elif [[ "${LATEST_TAG}" =~ ^v([0-9]+)\.([0-9]+)\.([0-9]+) ]]; then
    MAJ="${BASH_REMATCH[1]}"; MIN="${BASH_REMATCH[2]}"; PAT="${BASH_REMATCH[3]}"
    NEXT_PATCH="v${MAJ}.${MIN}.${PAT}"
    NEXT_MINOR="v${MAJ}.$((MIN + 1)).0"
    NEXT_MAJOR="v$((MAJ + 1)).0.0"
  fi

  if [[ "${LATEST_TAG}" =~ ^v([0-9]+)\.([0-9]+)\.([0-9]+)-beta\.([0-9]+)$ ]]; then
    NEXT_BETA="v${BASH_REMATCH[1]}.${BASH_REMATCH[2]}.${BASH_REMATCH[3]}-beta.$((BASH_REMATCH[4] + 1))"
  else
    NEXT_BETA="${NEXT_PATCH}-beta.1"
  fi
fi

# 4. 决定目标 Tag
NEW_TAG=""
IS_INTERACTIVE=false

if [[ "${PUSH_ONLY}" == "true" ]]; then
  NEW_TAG=""
elif [[ -n "${VERSION}" ]]; then
  NEW_TAG="${VERSION}"
elif [[ -n "${BUMP}" ]]; then
  case "${BUMP}" in
    patch) NEW_TAG="${NEXT_PATCH}" ;;
    minor) NEW_TAG="${NEXT_MINOR}" ;;
    major) NEW_TAG="${NEXT_MAJOR}" ;;
    beta)  NEW_TAG="${NEXT_BETA}" ;;
  esac
else
  IS_INTERACTIVE=true
  echo ""
  echo "请选择发版方式："
  echo "  [1] patch 正式补丁版  -> ${NEXT_PATCH}"
  echo "  [2] minor 正式次版本  -> ${NEXT_MINOR}"
  echo "  [3] major 正式主版本  -> ${NEXT_MAJOR}"
  echo "  [4] beta  灰度预发布  -> ${NEXT_BETA}"
  echo "  [5] 自定义版本号 (例如 v2.1.0 或 v2.2.0-rc.1)"
  echo "  [0] 仅推送分支，不创建 Tag（默认）"
  read -r -p "请输入选项编号 [0-5]: " CHOICE
  case "${CHOICE}" in
    1) NEW_TAG="${NEXT_PATCH}" ;;
    2) NEW_TAG="${NEXT_MINOR}" ;;
    3) NEW_TAG="${NEXT_MAJOR}" ;;
    4) NEW_TAG="${NEXT_BETA}" ;;
    5)
      while true; do
        read -r -p "请输入自定义版本号（格式 vX.Y.Z 或 vX.Y.Z-beta.1，留空取消）: " CUSTOM
        [[ -z "${CUSTOM}" ]] && break
        if [[ "${CUSTOM}" =~ ^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$ ]]; then
          NEW_TAG="${CUSTOM}"
          break
        fi
        echo "  格式无效，请以 v 开头并符合语义化版本。"
      done ;;
    *) NEW_TAG="" ;;
  esac
fi

if [[ -n "${NEW_TAG}" ]]; then
  if git rev-parse -q --verify "refs/tags/${NEW_TAG}" >/dev/null 2>&1; then
    echo "[错误] Tag '${NEW_TAG}' 已存在，请更换版本号。" >&2
    exit 1
  fi
fi

TAG_MSG="发布版本 ${NEW_TAG}"
if [[ -n "${NOTES}" ]]; then
  TAG_MSG="发布版本 ${NEW_TAG} - ${NOTES}"
fi

echo ""
echo "------------------------ 待执行操作 ------------------------"
if [[ "${NO_PUSH}" != "true" ]]; then
  echo "  1. git push -u ${REMOTE} ${BRANCH}"
else
  echo "  1. (已指定 --no-push，跳过分支推送)"
fi
if [[ -n "${NEW_TAG}" ]]; then
  echo "  2. git tag -a ${NEW_TAG} -m \"${TAG_MSG}\""
  if [[ "${NO_PUSH}" != "true" ]]; then
    echo "  3. git push ${REMOTE} ${NEW_TAG}"
  else
    echo "  3. (已指定 --no-push，跳过 Tag 推送)"
  fi
  echo ""
  echo "  推送 ${NEW_TAG} 后 GitHub Actions 将自动产出全平台资产："
  echo "    • 7 架构单文件一体化服务端 : linux(amd64/arm64/armv7) · windows(amd64/arm64) · darwin(amd64/arm64)"
  echo "    • 独立管理后台静态部署包   : phonemanager-web-${NEW_TAG}.tar.gz"
  echo "    • 3 架构 GHCR 容器镜像     : linux/amd64 · linux/arm64 · linux/arm/v7"
  echo "    • 签名 R8 Android Agent    : PhoneManager-Agent-${NEW_TAG}-release.apk + SIGNATURE_CHECKSUM + SHA256SUMS.txt"
fi

if [[ "${DRY_RUN}" == "true" ]]; then
  echo ""
  echo "[DryRun] 演练完成，未修改任何本地 Tag 或执行远端推送。"
  exit 0
fi

if [[ "${IS_INTERACTIVE}" == "true" ]]; then
  read -r -p "确认执行上述发版操作？(y/N): " CONFIRM
  if [[ ! "${CONFIRM}" =~ ^[yY]$ ]]; then
    echo "已取消发版操作。"
    exit 0
  fi
fi

if [[ "${NO_PUSH}" != "true" ]]; then
  echo ""
  echo "-> 正在推送分支 ${BRANCH} 到 ${REMOTE} ..."
  git push -u "${REMOTE}" "${BRANCH}"
fi

if [[ -n "${NEW_TAG}" ]]; then
  echo "-> 正在创建 Annotated Tag ${NEW_TAG} ..."
  git tag -a "${NEW_TAG}" -m "${TAG_MSG}"
  if [[ "${NO_PUSH}" != "true" ]]; then
    echo "-> 正在推送 Tag ${NEW_TAG} 到 ${REMOTE} ..."
    git push "${REMOTE}" "${NEW_TAG}"
  fi
fi

echo ""
echo "============================================================"
echo "[成功] PhoneManager v2 发版推送已完成！"
echo "============================================================"
if [[ "${NO_PUSH}" != "true" ]]; then
  echo "  分支推送 : ${BRANCH} -> ${REMOTE}"
fi
if [[ -n "${NEW_TAG}" ]]; then
  echo "  版本标签 : ${NEW_TAG}"
  echo "  Actions  : ${REPO_WEB_URL}/actions"
  echo "  Releases : ${REPO_WEB_URL}/releases/tag/${NEW_TAG}"
fi
echo ""
