# PhoneManager v2 部署与运维手册

本文档覆盖 **PhoneManager v2** 的生产环境部署、数据库切换、Nginx HTTPS/WebSocket 反向代理、Android 固定企业签名密钥初始化、GitHub Actions 自动化发版与日常备份运维。

---

## 1. 环境与端口规划

| 端口 | 协议 | 用途 | 暴露建议 |
| :--- | :--- | :--- | :--- |
| `5000` | HTTP / WebSocket | 管理后台 SPA、REST API、Agent Smux v2 隧道（`/api/v1/agent/tunnel`）、远程 WebADB/无障碍 WS | 建议置于 Nginx 443 HTTPS 后方，不直接对公网暴露 5000 |
| `1080` | TCP (SOCKS5) | 双模统一智能路由 SOCKS5 代理入口 | 仅对业务服务器/受信任出口 IP 白名单开放 |
| `10000-10100`（可扩至 `19999`） | TCP (SOCKS5) | 单机专属独立 SOCKS5 端口池 | 仅对业务服务器/内网开放；大端口池规模建议 Docker 使用 `network_mode: host` |

> **HTTPS 必要性说明**：管理后台的 **USB WebADB 一键配机工作台（WebUSB API）** 与 **Passkey 免密登录（WebAuthn API）** 均属于浏览器强安全上下文特性，除 `localhost` 外，生产域名必须通过 HTTPS 访问。

---

## 2. 方式一：Docker Compose 一键部署（推荐）

### 2.1 默认零依赖 SQLite 模式（开箱即用）

1. 准备运行目录与 `.env` 环境变量文件（可基于以下模板创建）：
   ```bash
   mkdir -p /opt/phonemanager/data && cd /opt/phonemanager
   cat > .env << 'EOF'
   PM_IMAGE=ghcr.io/pikachucn/phonemanagerv2:latest
   PM_EXTERNAL_URL=https://pm.example.com
   PM_JWT_SECRET=请替换为至少32位随机安全字符串
   PM_WEBAUTHN_RPID=pm.example.com
   PM_WEBAUTHN_ORIGIN=https://pm.example.com
   PM_SOCKS5_PUBLIC_HOST=proxy.example.com
   PM_GITHUB_REPO=PikachuCN/PhoneManagerV2
   PM_AMAP_KEY=
   EOF
   ```
2. 复制仓库根目录的 `docker-compose.yml` 后启动服务：
   ```bash
   docker compose up -d
   docker compose logs -f phonemanager
   ```
3. 验证健康状态：
   ```bash
   curl -s http://127.0.0.1:5000/api/v1/system/version
   ```
4. 浏览器打开 `https://pm.example.com`，使用默认初始账号 **`admin` / `admin123`** 登录，并**第一时间修改密码**。

### 2.2 切换至 PostgreSQL 16 或 MySQL 8.4

无需重新编译镜像，仅调整环境变量并启用对应 Compose Profile 即可自动建表迁移：

- **PostgreSQL 16**：
  ```bash
  # 在 .env 中追加：
  PM_DB_DRIVER=postgres
  PM_DB_DSN=host=postgres user=phonemanager password=强密码 dbname=phonemanager port=5432 sslmode=disable TimeZone=Asia/Shanghai
  POSTGRES_PASSWORD=强密码

  docker compose --profile postgres up -d
  ```
- **MySQL 8.4**：
  ```bash
  # 在 .env 中追加：
  PM_DB_DRIVER=mysql
  PM_DB_DSN=phonemanager:强密码@tcp(mysql:3306)/phonemanager?charset=utf8mb4&parseTime=True&loc=Local
  MYSQL_PASSWORD=强密码
  MYSQL_ROOT_PASSWORD=Root强密码

  docker compose --profile mysql up -d
  ```
- 如连接已有外部云数据库（RDS / 自建 PG/MySQL），无需启用 `--profile`，直接填写外部 `PM_DB_DRIVER` 与 `PM_DB_DSN` 即可。

### 2.3 十秒无缝滚动升级

配合 GitHub Actions 推送 Tag 自动发布 GHCR 镜像后，宿主机执行：
```bash
docker compose pull && docker compose up -d
```

### 2.4 可选：内置 Android SDK 35 的源码直编版容器（`Dockerfile.builder`）

若希望服务端直接部署在 Docker 中、且无需依赖 GitHub Actions 云编译即可**在容器内秒级自动同步并编译 Android Agent 源码**，可使用仓库内置的 `Dockerfile.builder`（内置 `eclipse-temurin:17-jdk-jammy` + `git` + Android SDK 35 + 持久化 Gradle 缓存卷 `pm_gradle_cache`）：

```bash
# 注意：phonemanager-builder 与默认轻量 phonemanager 共享 5000/1080 端口，二选一运行即可
docker compose stop phonemanager 2>/dev/null || true
docker compose --profile builder up -d --build phonemanager-builder
```

> 默认轻量生产镜像（`Dockerfile`，~30 MB）保持极简不变；在轻量容器中仍可通过后台「OTA 版本中心 → 源码自动构建」启用 **GitHub Actions 云端编译兜底模式**（自动触发 `.github/workflows/build-agent-source.yml` 并下载产物入库）。

---

## 3. 方式二：Linux / Windows / macOS 7 架构单文件静态二进制 + Systemd 部署

PhoneManager 服务端为 `CGO_ENABLED=0` 纯静态编译单二进制（已通过 `embed.FS` 内嵌 Ant Design Pro V6 前端），每次 GitHub Release 自动产出 **7 个架构服务端包** 及 **1 个独立管理后台静态包**：

| 目标平台 | 产物文件名 | 说明 |
| :--- | :--- | :--- |
| Linux x86_64 | `phonemanager-vX.Y.Z-linux-amd64.tar.gz` | 常规 x64 云服务器 / 物理机 |
| Linux ARM64 | `phonemanager-vX.Y.Z-linux-arm64.tar.gz` | 鲲鹏 / AWS Graviton / 树莓派 4/5 64 位 |
| Linux ARMv7 | `phonemanager-vX.Y.Z-linux-armv7.tar.gz` | 32 位 ARMv7 软路由 / 工控机 / 树莓派 3 |
| Windows x86_64 | `phonemanager-vX.Y.Z-windows-amd64.zip` | Windows 10/11 / Server x64 |
| Windows ARM64 | `phonemanager-vX.Y.Z-windows-arm64.zip` | Windows ARM64 设备 |
| macOS Intel | `phonemanager-vX.Y.Z-darwin-amd64.tar.gz` | Intel Mac |
| macOS Apple Silicon | `phonemanager-vX.Y.Z-darwin-arm64.tar.gz` | M1/M2/M3/M4 Mac |
| 独立前端静态包 | `phonemanager-web-vX.Y.Z.tar.gz` | 可选：前后端分离托管至独立 Nginx / CDN |

Linux Systemd 安装步骤：
1. 从 GitHub Release 下载对应架构压缩包（如 `phonemanager-v2.1.0-linux-amd64.tar.gz`）；
2. 创建专用非特权用户与目录：
   ```bash
   sudo useradd --system --no-create-home --shell /usr/sbin/nologin phonemanager
   sudo mkdir -p /opt/phonemanager/data
   sudo tar -xzf phonemanager-v2.0.0-linux-amd64.tar.gz -C /opt/phonemanager/
   sudo cp deploy/config.example.yaml /opt/phonemanager/config.yaml
   sudo chown -R phonemanager:phonemanager /opt/phonemanager
   ```
3. 按需修改 `/opt/phonemanager/config.yaml`（设置 `externalUrl`、`jwtSecret`、`socks5.publicHost` 等）；
4. 安装并启动 systemd 服务：
   ```bash
   sudo cp deploy/phonemanager.service /etc/systemd/system/phonemanager.service
   sudo systemctl daemon-reload
   sudo systemctl enable --now phonemanager
   sudo systemctl status phonemanager
   ```

---

## 4. Nginx HTTPS 与 WebSocket 反向代理配置

将 `deploy/nginx.conf` 复制至 `/etc/nginx/conf.d/phonemanager.conf`，替换 `server_name` 与证书路径后重载：

```bash
sudo nginx -t && sudo systemctl reload nginx
```

关键配置检查项：
- `/api/v1/agent/tunnel`、`/api/v1/devices/*/webadb/ws`、`/api/v1/devices/*/accessibility/ws` **必须**开启 `proxy_http_version 1.1`、`Upgrade`/`Connection` 头与 `proxy_buffering off`，并将 `proxy_read_timeout` 设为 `3600s`；
- `client_max_body_size` 建议设置为 `256m` 以满足 APK 安装包与备份包上传。

---

## 5. Android 固定企业签名密钥与 GitHub Actions 自动发版

为保证所有托管手机可无缝覆盖升级，并支持新购手机 **Android Enterprise 开箱扫码零接触激活 Device Owner**，必须使用**固定企业签名密钥**编译 Release APK。

### 5.1 生成固定密钥并提取 `SIGNATURE_CHECKSUM`

- **Windows (PowerShell)**：
  ```powershell
  .\scripts\generate-keystore.ps1
  ```
- **Linux / macOS (Bash)**：
  ```bash
  chmod +x ./scripts/generate-keystore.sh
  ./scripts/generate-keystore.sh
  ```

脚本将生成 `android/phonemanager-v2.keystore`（**已被 `.gitignore` 忽略，请务必加密离线备份，切勿提交到 Git！**）并打印：
1. `SIGNATURE_CHECKSUM`（URL-safe Base64 SHA-256）：填入后台「新机入库 → 企业模式配机二维码」；
2. GitHub Repository Secrets（`Settings → Secrets and variables → Actions`）：
   - `ANDROID_KEYSTORE_BASE64`
   - `ANDROID_KEYSTORE_PASSWORD`
   - `ANDROID_KEY_ALIAS`
   - `ANDROID_KEY_PASSWORD`

### 5.2 使用一键发版脚本触发全平台全架构自动发版

推荐使用内置跨平台脚本 `scripts/release.ps1`（Windows）或 `scripts/release.sh`（Linux/macOS），自动同步远端 Tag、检查工作区洁净度、预览未发版中文提交清单、创建 Annotated Tag 并推送：

```powershell
# Windows：交互式引导选择 patch / minor / major / beta / 自定义版本
.\scripts\release.ps1
# 免交互演练与直接发版
.\scripts\release.ps1 -Bump patch -DryRun
.\scripts\release.ps1 -Bump patch
```

```bash
# Linux / macOS
./scripts/release.sh --bump patch --dry-run
./scripts/release.sh --bump patch
```

`.github/workflows/release.yml`（同时支持 `push tags (v*)`、`release (published)` 与手动 `workflow_dispatch` 三重触发，内置并发锁与防重复触发守卫）将全自动完成：
1. 编译 1 次前端打包独立静态包 `phonemanager-web-vX.Y.Z.tar.gz`，并将前端内嵌交叉编译产出 **7 架构服务端包**（Linux `amd64`/`arm64`/`armv7`、Windows `amd64`/`arm64`、macOS `amd64`/`arm64`）与 `SHA256SUMS.txt`；
2. 构建并推送 **3 架构 Docker 镜像**（`linux/amd64`、`linux/arm64`、`linux/arm/v7`）至 `ghcr.io/<owner>/<repo>`；
3. 使用 Secrets 解码签名密钥编译 R8 压缩版通用 APK（`PhoneManager-Agent-vX.Y.Z-release.apk`），校验 0 `.so` 并输出 `apksigner` 验签摘要与 `SIGNATURE_CHECKSUM`；
4. 自动创建/更新 GitHub Release 并挂载全部产物；随后已部署服务端自动检测到新 Release 并按策略下发升级。

### 5.3 管理后台「Agent 源码自动同步编译」云端兜底配置

若服务端运行在无本地 Android SDK 的轻量容器且希望启用 **「OTA 版本中心 → 源码自动构建 → GitHub Actions 云端编译模式」**，请确保：
1. 仓库已包含 `.github/workflows/build-agent-source.yml` 并配置了上述 4 个 Android 签名 Secrets；
2. 在后台「OTA 自动同步策略」中填写具备 `Actions: Read and write` 与 `Contents: Read`（经典 PAT 为 `repo` + `workflow`）权限的 GitHub Token，后台即可按需触发云端编译并自动拉回签名 APK 入库推送。

---

## 6. 日常备份与数据保留维护

- **在线热备份**：管理后台 **系统管理 → 备份与数据清理（`/system/backup`）** 支持一键生成在线一致性备份（SQLite 使用 `VACUUM INTO` 无锁热备，PG/MySQL 支持逻辑快照导出），备份文件存于 `data/backups/`。
- **自动留存清理**：后台定时清理超过 `retention` 配置天数的历史遥测快照、设备日志、审计日志与代理日志，防止长期运行磁盘膨胀。
- **高并发系统调优（Linux）**：若同时管理数百台手机并承载高并发 SOCKS5 流量，建议确认宿主机 `ulimit -n >= 65535` 并开启 TCP BBR（`net.core.default_qdisc=fq`、`net.ipv4.tcp_congestion_control=bbr`）。
