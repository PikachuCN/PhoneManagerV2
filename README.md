# PhoneManager v2 — 企业级业务手机管理平台

**PhoneManager v2** 是一套采用 **Go（单二进制一体化服务端）+ Ant Design Pro V6（管理后台）+ 零臃肿原生 Kotlin Android Agent** 全栈重构的企业级业务手机集中运维、4G/5G 代理中转与远程管控平台。

---

## 核心特性

- **极简轻量 Android Agent + 六层强保活 + 可选企业模式（Device Owner）**
  - 彻底移除 `libfrpc.so` 原生子进程与 `appcompat`/`material`/`constraintlayout`/`WorkManager` 等重型依赖，采用原生 `Activity` 一屏极简面板与单线程 Java NIO `Selector` + 定长 `ByteBufferPool`，后台常驻内存目标 **15~28 MB**，通用单包 **~1.5~2.0 MB**。
  - 构建「前台服务 + 空闲 0 开销无障碍强绑定 + 原生 `JobScheduler` + `AlarmManager` Doze 穿透 + `DirectBoot` 开机直启 + 厂商白名单引导」六层保活体系。
  - 原生支持**「标准托管模式」**与**「企业专机模式（Device Owner）」**双轨运行：存量机即装即用；新购手机支持**开机欢迎页连点 6 下扫码零接触入库**或 **USB WebADB 勾选启用企业模式**，开启防卸载、权限免弹窗自授与 100% 静默 OTA 升级。
- **自研 PM-Tunnel 反向多路复用隧道 & 双模 4G/5G SOCKS5 中转引擎**
  - 基于 `Smux v2` 封装于标准 WebSocket 二进制流（`/api/v1/agent/tunnel`），复用 443 HTTPS 穿透企业反向代理，具备单流滑动窗口背压防 OOM。
  - 同时支持 **统一智能路由端口（`:1080`）**（`<user>__dev-xxx` 指定单机 / `<user>__grp-xxx__sid-xxx` 分组粘性会话）与 **单机专属独立端口池（`10000-19999`）**。
  - 手机端通过 `ConnectivityManager.requestNetwork(TRANSPORT_CELLULAR)` 强制绑定 4G/5G 蜂窝网卡出网并使用蜂窝专属 DNS，即使手机连着办公 WiFi 进行免流运维，代理流量仍 100% 走 SIM 卡移动网络。
- **三通道远程管控**
  - **本地 USB WebADB 一键配机工作台**：浏览器直连数据线采集硬件、装包、激活企业模式/无障碍、注入地址与注册口令并开启 `tcpip 5555`。
  - **远程 WebADB / Scrcpy 投屏终端**：经反向隧道免公网暴露，浏览器直连 `@yume-chan/adb` 实现 60fps 投屏、Shell 与文件管理。
  - **全功能按需无障碍远程桌面**：空闲时 `eventTypes = 0` 零 CPU/内存开销；远控时按需开启 Android 11+ 免弹窗画面流、手势触控、UI 控件树检视与无线调试恢复引导。
- **企业级 RBAC 权限体系 & 多数据库兼容**
  - 支持自定义角色、菜单/按钮/API 三级权限码、按设备分组的行级数据权限隔离、Passkey（WebAuthn）免密登录与全量操作审计。
  - 基于 `GORM v2` + `CGO_ENABLED=0` 纯 Go SQLite 驱动，无缝兼容 **SQLite / PostgreSQL / MySQL**；Go `embed.FS` 内嵌前端静态产物，构建 ~30MB 单镜像交付。
- **MCMS V5 数字资产双向集成 & GitHub Release 一键 OTA**
  - 内置遵循 `X-Access-Key` / `X-Secret-Key` 规范的 MCMS V5 资产对账同步引擎与对外 OpenAPI（`/api/open/v1/*`）。
  - 支持上传 APK 自动解析二进制 `AndroidManifest.xml` 与一键从 GitHub Releases 同步新版客户端进行灰度/全量升级。

---

## 仓库目录结构

```text
PhoneManager/
├── server/                     # Go 1.24+ 一体化服务端（CGO_ENABLED=0，embed.FS 内嵌前端）
│   ├── cmd/phonemanager/       # 程序入口与优雅停机
│   ├── internal/               # config, model, store, auth, tunnel, socks5, remote, ota, mcms, worker, api
│   └── webdist/                # 前端静态产物嵌入层
├── web/                        # Ant Design Pro V6 管理后台（@umijs/max 4 + React 18 + antd 5）
├── android/                    # 零臃肿原生 Kotlin Android Agent（com.mcms.phonemanager.agent）
├── deploy/                     # 生产配置示例、Nginx HTTPS/WS 反代配置、Systemd 服务单元
├── scripts/                    # 全量一体化构建脚本、Android 固定企业签名密钥与 QR 校验和生成脚本
├── docs/                       # 部署手册、通信协议规范、MCMS V5 集成指南
├── .github/workflows/          # CI 自动化校验（ci.yml）与 Tag 多架构发版流水线（release.yml）
├── Dockerfile                  # 三阶段静态构建极简生产镜像（~30MB）
└── docker-compose.yml          # SQLite 默认开箱部署 + PostgreSQL / MySQL Compose Profiles
```

---

## 快速开始

### 1. Docker Compose 一键启动（SQLite 零依赖模式）

```bash
docker compose up -d
```

服务启动后访问 `http://localhost:5000`，默认超级管理员初始账号：**`admin` / `admin123`**（首次登录后请立即修改密码）。

> 切换 PostgreSQL 或 MySQL、配置生产 HTTPS 反代与无缝滚动升级，请参阅 [部署与运维手册](docs/DEPLOYMENT.md)。

### 2. 本地源码一体化构建

- **Windows (PowerShell)**：
  ```powershell
  .\scripts\build-all.ps1
  # 产物输出至 dist\phonemanager.exe（已内嵌 Ant Design Pro V6 前端）
  ```
- **Linux / macOS (Bash)**：
  ```bash
  chmod +x ./scripts/build-all.sh
  ./scripts/build-all.sh
  # 产物输出至 dist/phonemanager
  ```

### 3. 生成 Android 固定企业签名密钥（首次发版必做）

```powershell
# Windows
.\scripts\generate-keystore.ps1

# Linux / macOS
./scripts/generate-keystore.sh
```

脚本会生成受 `.gitignore` 保护的签名密钥并直接输出 GitHub Actions Secrets 所需的 Base64 编码及 Android Enterprise 开箱扫码配机所需的 `SIGNATURE_CHECKSUM`。

---

## 文档索引

- [AI 与工程开发协作指南（AGENTS.md：架构边界、硬性红线、构建与提交规范）](AGENTS.md)
- [项目规划与里程碑路线图（M1~M6 实施计划与演进规划）](docs/PROJECT_ROADMAP.md)
- [部署与运维手册（Docker / Systemd / Nginx / 多数据库 / 发版）](docs/DEPLOYMENT.md)
- [通信协议与安全架构规范（PM-Tunnel Smux v2 / 双模 SOCKS5 / 远控 / 企业扫码）](docs/PROTOCOL.md)
- [MCMS V5 数字资产系统集成指南（含 MCMS 侧 `/api/open/phone` 标准三步契约）](docs/MCMS_V5_INTEGRATION.md)

---

## 开发与提交规范

本项目严格执行 **全程中文 Git 提交规范**，格式为 `<中文类型>(<中文范围>): <中文描述>`（例如：`新增(隧道): 实现 Smux v2 反向多路复用中枢`、`构建(容器): 添加多阶段静态构建 Dockerfile`），严禁使用英文类型前缀。
