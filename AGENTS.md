# PhoneManager v2 — AI 与工程开发协作指南（AGENTS.md）

本文件是 **PhoneManager v2（企业级业务手机管理平台）** 仓库的统一工程规范与架构基线，所有人类开发者与 AI 编码代理在修改代码、审查提交或规划迭代前均须遵循本指南。

---

## 1. 项目概览与架构边界

PhoneManager v2 采用**单镜像一体化交付 + 全新代际隔离**设计，与旧版 `.NET 10` 系统及 `frpc` 体系彻底解耦：

| 模块目录 | 技术栈 | 核心职责 | 归属边界 |
| :--- | :--- | :--- | :--- |
| `server/` | Go 1.24+、`Gin`、`GORM v2`、`xtaci/smux` v2、`glebarez/sqlite` | 单二进制一体化服务端（`embed.FS` 内嵌前端）、三库存储、RBAC+分组行级隔离、PM-Tunnel 反向隧道、双模 SOCKS5、远程 WebADB/无障碍 WS 网关、设备墙低带宽快照中心（`SnapshotStore`）、`OwnCore.Ping` 公网 IP 竞速与离线 GeoIP/纯真 `qqwry.dat` 解析、直连 `PikachuCN/PhoneManagerV2` 自动 OTA、**Agent 源码自动同步与双引擎编译器（本地/Builder Gradle + GitHub Actions 云端兜底）+ Keystore 托管 + Webhook + Beta 晋升正式版**、MCMS 同步与 OpenAPI | 后端源码独立维护，严禁引入 CGO 依赖 |
| `web/` | `@umijs/max` 4（Ant Design Pro V6）、React 18、TypeScript 5、`antd` 5、`@yume-chan/adb` | 企业管理后台、首次启动智能登录引导、仿真手机平铺「设备墙」（`/devices/wall`）、USB WebADB 一键配机与企业二维码生成、远程 WebADB/Scrcpy 投屏、无障碍远程桌面、代理中转中心、GitHub 自动 OTA、**源码自动构建实时日志与密钥管理面板**及 RBAC 管理 | 静态构建输出至 `web/dist` 供 Go 嵌入 |
| `android/` | Kotlin 原生 Android（`com.mcms.phonemanager.agent`）、`minSdk=26`、`targetSdk=35` | ~298 KB 极简一屏客户端、纯 Kotlin Smux v2、单线程 NIO 4G/5G 蜂窝出口、蜂窝公网 IP 竞速探测、六层保活、按需无障碍远控与单帧快照、可选 Device Owner 企业模式、升级地址保留与连败 5 次自动回退原服务器 | 零臃肿依赖、零 `.so` 原生库、开启 R8 压缩 |
| `deploy/` | YAML / Nginx / Systemd | `config.example.yaml`、HTTPS/WebSocket 反代配置、Linux systemd 服务单元 | 生产部署模板，不含任何真实密钥 |
| `docs/` | Markdown & PNG | 使用与配置说明书（`USER_MANUAL.md`）、架构协议（`PROTOCOL.md`）、部署手册（`DEPLOYMENT.md`）、MCMS 对接契约（`MCMS_V5_INTEGRATION.md`）、路线图（`PROJECT_ROADMAP.md`）与配图（`images/`） | 与代码同步演进 |
| `scripts/` | PowerShell / Bash | 本地全栈一体化构建（`build-all.*`）、Android 交互式/传参快捷打包（`build-android.*`）、**一键全平台发版（`release.*`）**、固定企业签名密钥与 QR `SIGNATURE_CHECKSUM` 生成（`generate-keystore.*`） | 跨平台 Windows/Linux 支持 |
| `.github/` & 根目录 | Docker / Compose / GitHub Actions | `Dockerfile`、`Dockerfile.builder`、`docker-compose.yml`、`ci.yml`、`release.yml`、`build-agent-source.yml`、`.gitignore`、`.gitattributes`、`README.md`、`AGENTS.md` | 容器化与全自动发版基础设施 |

---

## 2. 硬性工程规范（Hard Engineering Rules）

### 2.1 Android Agent 硬性红线（`android/`）

1. **全新代际隔离**：
   - 包名固定为 `com.mcms.phonemanager.agent`（`minSdk = 26`、`targetSdk = 35`、`compileSdk = 35`），严禁复用旧系统包名或旧 `frpc` 协议。
2. **零臃肿依赖与零原生 `.so` 禁令**：
   - **严禁**打包 `libfrpc.so` 或任何原生 `.so` 动态库（CI 与 Release 流水线强制扫描 APK 拒绝包含 `.so`）。
   - **严禁**引入 `androidx.appcompat`、`com.google.android.material`、`androidx.constraintlayout`、`androidx.work:work-runtime`（其内置 Room SQLite 常驻占用 6~10MB 内存）及 `gson`。
   - 仅允许使用最小依赖集合：`kotlinx-coroutines-android` + 单例共享 `okhttp3` + Android Framework 原生 `android.app.Activity` / 原生 XML 布局 / `org.json` / 原生 `android.app.job.JobScheduler`。
   - Release 构建必须开启 `isMinifyEnabled = true` 与 `isShrinkResources = true`，配合 `proguard-rules.pro` 压降体积至 **~1.5~2.0 MB**、后台常驻 PSS 控制在 **15~28 MB**。
3. **单线程 NIO 转发与强蜂窝出网**：
   - 所有 `PROXY_TCP`（`0x01`）与 `LOCAL_ADB`（`0x02`）连接必须运行在**单线程 `java.nio.channels.Selector`** 事件循环中，复用有界 `ByteBufferPool`（上限 1 MiB），并联动 Smux v2 `CMD_UPD` 窗口暂停/恢复 `OP_READ` 背压，严禁为每条连接占用阻塞式 `Dispatchers.IO` 线程。
   - 必须通过 `CellularNetworkBinder`（`ConnectivityManager.requestNetwork(TRANSPORT_CELLULAR)`）持久保持蜂窝网络通道；代理连接在 `cellular_strict`（默认）与 `cellular_preferred` 策略下必须绑定蜂窝网卡 `bindSocket()` 并调用 `cellularNetwork.getAllByName()` 防止办公 WiFi DNS 泄漏；`cellular_strict` 模式下无蜂窝网络必须立即回写 `0x02` 拒绝，**绝不允许回退 WiFi 泄露公司公网 IP**。
4. **低内存六层保活与按需无障碍零空转**：
   - 六层保活：`CoreManageService` 前台服务 + `AgentAccessibilityService` 系统强绑定 + 原生 `KeepAliveJobService` + `AlarmManager` Doze 唤醒 + `DirectBoot` 多事件开机自启 + 厂商省电白名单引导。
   - **`AgentAccessibilityService` 空闲态必须保持 `eventTypes = 0`**，绝不允许常驻监听全量窗口滚动事件；仅在收到服务端 `acc_session_start` 或受控 OTA 安装窗口期临时激活，退出后立即还原 `eventTypes = 0`。
5. **可选企业模式（Device Owner）双轨兼容**：
   - 同一通用 APK 同时兼容「标准托管模式」与「企业专机模式（`EnterpriseAdminReceiver`）」：既支持存量手机直接安装，也支持新购未激活手机通过开箱连点 6 下扫描管理后台生成的企业二维码（解析 `adminExtrasBundle` 中的 `serverUrl` / `enrollmentToken`）或 USB `dpm set-device-owner` 一键激活防卸载、自授运行时权限与 100% 静默 OTA 升级。
6. **日志与界面内存约束**：
   - 使用 O(1) 定长数组 `RingLogBuffer`，严禁 `CopyOnWriteArrayList` 与后台无条件 `sendBroadcast`；`MainActivity` 在 `onStop()` 时必须注销回调且任何单例严禁持有 `Activity` 引用。

### 2.2 Go 服务端硬性规范（`server/`）

1. **纯静态单二进制与多数据库兼容**：
   - 必须保持 `CGO_ENABLED=0` 可静态编译，SQLite 仅使用纯 Go 驱动 `github.com/glebarez/sqlite`（自动配置 `WAL`、`busy_timeout=5000`、`synchronous=NORMAL`、`foreign_keys=ON`）。
   - 所有表结构与查询必须经 `GORM v2` 兼容 **SQLite / PostgreSQL / MySQL** 三种方言（通过 `PM_DB_DRIVER` 与 `PM_DB_DSN` 切换），禁止编写单数据库专属 SQL 函数或方言语法；扩展 JSON 字段统一使用 `text` 列。
   - 前端静态产物通过 `server/webdist/embed.go`（`//go:embed all:dist`）内嵌，所有非 `/api/` 路由执行 SPA `index.html` 回退。
2. **安全、RBAC 与行级数据隔离**：
   - 所有管理接口返回统一信封 `{ "code": 0, "message": "ok", "data": ... }`。
   - 任何涉及设备、代理、日志、告警的查询与操作均须同时校验功能权限码（`RBAC`）与角色数据范围（`DataScope`: `all` / `custom_groups`），防止越权跨分组访问。
   - Agent 采用「首次注册口令换取一机一密 `DeviceSecret`」，数据库仅存单向哈希（`DeviceSecretHash`），绝不落盘明文密钥。
3. **PM-Tunnel 协议与构建注入约定**：
   - 反向隧道基于 `github.com/xtaci/smux` v2 over WebSocket（`/api/v1/agent/tunnel`），流类型字节与控制帧格式必须严格遵守 [`docs/PROTOCOL.md`](docs/PROTOCOL.md)。
   - 版本元信息通过 `-ldflags` 注入 `main` 包导出变量：`-X main.Version=... -X main.Commit=... -X main.BuildTime=...`。
   - 配置文件与 `PM_*` 环境变量定义以 `server/internal/config/config.go` 为唯一真相源，变更时须同步更新 `deploy/config.example.yaml` 与 `docker-compose.yml`。

### 2.3 Web 管理后台规范（`web/`）

1. **技术栈与交互一致性（对标 MCMS V5）**：
   - 基于 `@umijs/max` 4 + `antd` 5 + `@ant-design/pro-components`，语言统一简体中文（`zh-CN`），构建输出目录固定为 `web/dist`。
   - 所有 `ProTable` 列表默认按创建时间 / ID 倒序（最新数据排在最前）。
   - 编辑弹窗（`ModalForm` / `DrawerForm`）必须设置 `destroyOnClose`，且打开编辑前须调用详情接口（`getById`）拉取最新服务端记录回填。
   - 表单字段数量 `>= 6` 时使用 `grid={true}` 两列栅格布局；高危操作（永久删除设备、清理历史数据等）须提供显式二次输入确认（如 `DELETE` / `PURGE`）。
2. **权限控制与 WebUSB / WebSocket**：
   - 菜单与按钮可见性统一由 `src/access.ts` 根据 `/api/v1/auth/me` 返回的权限码判定。
   - 远程 WebADB（`/api/v1/devices/:id/webadb/ws`）与无障碍远程桌面（`/api/v1/devices/:id/accessibility/ws`）退出页面时必须可靠关闭 WebSocket 连接，以便服务端下发 `acc_session_stop` 释放手机端截屏开销。

### 2.4 MCMS V5 集成与开放平台边界

- 两个系统均使用 `X-Access-Key`（`ak_...`）+ `X-Secret-Key`（`sk_...`）开放接口规范，Secret 仅在创建或重置时一次性展示，落库仅存哈希。
- **跨仓库边界**：在本仓库开发时禁止修改外部 `MCMSV5` 目录代码；MCMS V5 侧开启 `/api/open/phone` 时的完整三步代码契约详见 [`docs/MCMS_V5_INTEGRATION.md`](docs/MCMS_V5_INTEGRATION.md)。

---

## 3. 标准构建、测试与验证命令

### Go 服务端
```powershell
cd server
go vet ./...
go test -v -race ./...
$env:CGO_ENABLED="0"; go build -trimpath -o ..\dist\phonemanager.exe .\cmd\phonemanager
```

### Web 管理后台
```powershell
cd web
npm install
npm run typecheck
npm run build
```

### Android Agent（含快捷注入服务器地址或打空地址通用包）
```powershell
# 交互式记忆打包 / 传参注入服务器地址打包 / 打空地址通用包
.\scripts\build-android.ps1
.\scripts\build-android.ps1 -ServerUrl "http://127.0.0.1:5000" -EnrollmentToken "PM-DEFAULT-ENROLL-2026"
.\scripts\build-android.ps1 -NonInteractive -ClearServerUrl

# 直接调用 Gradle 测试与构建
cd android
.\gradlew.bat testDebugUnitTest testReleaseUnitTest assembleRelease --no-daemon
```

### 全栈一体化构建（前端编译 + 内嵌 Go 单二进制）
```powershell
# Windows
.\scripts\build-all.ps1
.\scripts\build-all.ps1 -Version "v2.0.0" -IncludeAndroid

# Linux / macOS
./scripts/build-all.sh
./scripts/build-all.sh --with-android
```

### 一键发布全平台全架构 Release（交互式 / CLI / DryRun）
```powershell
# Windows
.\scripts\release.ps1                      # 交互式引导选版并推送 Annotated Tag
.\scripts\release.ps1 -Bump patch -DryRun  # 演练推算补丁版本号
.\scripts\release.ps1 -Version v2.1.0      # 直接发布指定版本

# Linux / macOS
./scripts/release.sh --bump patch --dry-run
./scripts/release.sh --version v2.1.0
```

### 生成 Android 固定企业签名密钥（含 Enterprise QR `SIGNATURE_CHECKSUM`）
```powershell
.\scripts\generate-keystore.ps1   # Linux/macOS: ./scripts/generate-keystore.sh
```

---

## 4. 强制 Git 版本提交规范

1. **全程中文提交规范（最高优先级规则）**：
   - 每次提交信息（类型前缀、范围、标题与正文）**必须 100% 使用中文**，严禁使用 `feat:`、`fix:`、`chore:`、`docs:` 等英文前缀。
   - 统一格式：`<中文类型>(<中文范围>): <中文描述>` 或 `<中文类型>: <中文描述>`。
   - 标准类型：`新增`、`修复`、`优化`、`重构`、`文档`、`测试`、`样式`、`构建`、`维护`、`回滚`。
   - 正确示例：
     - `构建(基建): 初始化仓库结构、容器编排、自动发版流水线与项目规范文档`
     - `新增(服务端): 实现多数据库存储层、RBAC权限与Smux反向隧道引擎`
     - `新增(客户端): 实现零臃肿Kotlin Agent与单线程NIO蜂窝代理出口`
     - `修复(代理): 解决严格蜂窝模式下DNS回退办公WiFi泄漏问题`
2. **任务完成自动提交、精确暂存与敏感文件防护**：
   - **每次完成实质性任务并验证通过后，必须按上述中文规范执行本地 `git commit`**（默认仅本地提交，除非用户明确要求否则不自动 `git push`）。
   - 多模块并行开发或按里程碑提交时，使用显式路径 `git add <paths>` 精确暂存目标模块，避免误提交未验证草稿并保证每次提交可独立编译通过。
   - **严禁提交**任何 `.keystore` / `.jks` / `.env` / `config.yaml` / `*.db` / `android/local.properties` / `node_modules/` / `web/dist/` / `dist/` / `data/` 文件（均已配置于 `.gitignore`）。
