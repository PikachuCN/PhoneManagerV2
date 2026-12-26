<div align="center">

<img src="docs/images/hero-architecture.png" alt="PhoneManager v2 企业级业务手机管理与 4G/5G 代理中转平台架构图" width="100%" />

<br/>

# PhoneManager v2

**企业级业务手机集中运维 · 仿真「设备墙」巡检 · 双模 4G/5G SOCKS5 代理中转 · 全自动 OTA 管控平台**

[![Go Version](https://img.shields.io/badge/Server-Go%201.24%20(CGO__ENABLED%3D0)-00ADD8?logo=go)](server/)
[![Web Console](https://img.shields.io/badge/Console-Ant%20Design%20Pro%20V6-1677FF?logo=antdesign)](web/)
[![Android Agent](https://img.shields.io/badge/Android%20Agent-~298%20KB%20%C2%B7%200%20.so-3DDC84?logo=android)](android/)
[![Multi-DB](https://img.shields.io/badge/Database-SQLite%20%7C%20PostgreSQL%20%7C%20MySQL-336791)](deploy/config.example.yaml)
[![Auto OTA](https://img.shields.io/badge/Auto%20OTA-PikachuCN%2FPhoneManagerV2-181717?logo=github)](docs/USER_MANUAL.md)

[**快速开始**](#-3-分钟快速启动) · [**仿真设备墙**](#1-仿真手机平铺设备墙device-wall低带宽巡检大屏) · [**双模 4G SOCKS5**](#6-双模-4g5g-socks5-代理中转与-owncoreping-ip-引擎) · [**Android 双轨编译**](#-android-客户端双轨打包与防失联升级) · [**使用与配置说明书**](docs/USER_MANUAL.md) · [**部署手册**](docs/DEPLOYMENT.md)

</div>

---

## ✨ 为什么选择 PhoneManager v2？

**PhoneManager v2** 采用 **Go 单二进制一体化服务端（`embed.FS` 内嵌 Ant Design Pro V6 前端）+ 零臃肿纯原生 Kotlin Android Agent** 全新代际架构，彻底抛弃传统 `frpc/frps` 多进程拼接与重型移动端依赖，专为 **数十至数百台 7×24 小时无人值守企业业务手机集群**（直播矩阵、跨境电商防关联、私域客服、数据采集与移动真机巡检）设计：

| 核心维度 | 传统方案 (`frpc` + 重型 Android 壳) | **PhoneManager v2 全栈重构方案** | 实测收益 |
| :--- | :--- | :--- | :--- |
| **Android 安装包体积** | ~25~30 MB（内嵌多架构 `libfrpc.so`） | **~298 KB 通用单包**（**0 个原生 `.so`**，R8 深度裁剪） | **体积缩减 98%+，通吃全 CPU 架构** |
| **手机后台常驻内存** | 75~110 MB（主进程 + Go `frpc` 子进程 + Room 库） | **15~28 MB PSS**（零 `AppCompat`/`Material`/`WorkManager`） | **内存直降 65%+，老旧机型不卡不热** |
| **4G/5G 代理转发模型** | 每连接占 2 条阻塞 IO 线程，高并发易耗尽线程池假死 | **单线程 Java NIO `Selector` + 1 MiB 定长池 + `CMD_UPD` 背压** | **单线程稳扛 500+ 并发流，零 OOM** |
| **WiFi + 4G 双开路由** | 依赖系统默认路由，连办公 WiFi 时易泄露公司宽带 IP | **`TRANSPORT_CELLULAR` 网卡强绑定 + 蜂窝专属 DNS + 蜂窝公网 IP 竞速** | **办公 WiFi 免流升级，代理 100% 走 SIM 卡** |
| **公网 IP 与归属地识别** | 单源轮询易受限流，偶发被内网或 `100.64.x.x` 覆盖 | **`OwnCore.Ping` 多源并发竞速 + 防私网降级 + 离线纯真 `qqwry.dat`/GeoIP** | **微秒级省市运营商解析，零外部 API 限流** |
| **大屏监控与远控开销** | 持续推流耗电发热，或重启后 ADB 掉线失联 | **按需 ~15 KB 单帧设备墙抓拍 + 远程 Scrcpy 60fps + 空闲 0 开销无障碍兜底** | **平时 0% 截屏 CPU，免公网暴露随时远控** |
| **客户端升级与防失联** | 手工传包逐台点装，配错新地址即永久失联 | **直连 GitHub 自动拉包激活 + 静默自动升级（3 次失败熔断）+ 连败 5 次自动回退原服** | **全自动演进，永不把手机“升失联”** |
| **服务端交付与数据库** | 前后端分离部署 + 外部 `frps` + 单一数据库绑定 | **`CGO_ENABLED=0` 单二进制 (~24 MB) / ~30 MB 镜像，兼容 SQLite/PG/MySQL** | **零依赖双击即跑，10 秒容器滚动升级** |

---

## 🖥️ 核心界面巡礼与八大业务能力

### 1. 仿真手机平铺「设备墙（Device Wall）」低带宽巡检大屏

以 **9:19.5 真机圆角边框矩阵**同屏平铺展示全部受管业务手机，支持三档机身尺寸（紧凑巡检 / 标准机身 / 高清大屏）、深色机房大屏模式与自动轮询：
- **有快照自动铺满真机画面**：按下「一键抓拍全墙画面」时，服务端按需下发 `capture_snapshot` 单帧指令，手机瞬时回传 ~15 KB WebP 缩略图并持久化缓存，平时保持 **0 截屏开销**；
- **无快照优雅降级数字信息屏**：尚未抓拍或未开截屏的手机自动渲染高对比度数字基础信息屏（资产号 `SJ-xxxx`、市场机型、4G/5G 运营商信号、SIM 真实公网 IP 与省市归属地、电量温度、专属代理端口）。

![PhoneManager v2 仿真手机平铺设备墙大屏](docs/images/ui-device-wall.png)

---

### 2. 运营总览大盘与多维遥测监控

一屏掌握全网总设备、在线率、4G 蜂窝就绪率、企业专机（Device Owner）占比、近 30 天「4G 代理业务流量 vs 系统管控开销流量」拆分趋势图、Agent 版本分布、MCMS 资产台账绑定概况与实时异常告警动态。

![PhoneManager v2 运营总览大盘](docs/images/ui-dashboard.png)

---

### 3. ~298 KB 极简原生 Android Agent · 六层强保活 · 双轨企业专机

手机端坚持「复杂配置收归后台、客户端一屏极简防误触」理念：
- **四项核心健康度一键直达**：后台保活白名单（含小米/华为/荣耀/OPPO/vivo 自启动精准跳转）、无障碍管控服务（`system_server` 系统强绑定，空闲 `eventTypes=0` 零耗电）、4G/5G 蜂窝代理网卡、客户端版本检查；
- **双轨自适应运行**：同一通用 APK 同时支持 **标准托管模式**（存量机即装即用）与 **企业专机模式（Device Owner）**（支持防卸载保护、运行时权限免弹窗自授、禁恢复出厂、充电常亮与 **100% 锁屏真静默 OTA 升级**）；
- **三级地址保护与 5 次连败自动回退**：升级空地址通用包 100% 保留已绑定地址；切换新服务器若连续 5 次不可达，自动回退恢复上次已验证连通的原服务器与密钥。

![Android Agent 极简一屏与六层保活架构](docs/images/android-agent-overview.png)

---

### 4. 零门槛首次登录智能引导与 Passkey 免密安全体系

- **开箱即测，改密即隐**：首次启动时控制台打印醒目初始账密横幅，登录页顶部自动渲染蓝色初始凭据卡片（`admin` / `admin123` + **「一键填入测试」** + 最新客户端 APK 直链下载）；管理员一旦修改初始密码，`/api/v1/auth/bootstrap-status` 立即永久关闭提示，兼顾零门槛体验与生产安全。
- **WebAuthn Passkey + 细粒度 RBAC**：支持绑定指纹 / Face ID / Windows Hello 免密登录；内置 22 项三级权限码与按设备分组的 **`DataScope` 行级数据隔离**。

![首次启动智能登录引导与 Passkey 登录](docs/images/ui-login.png)

---

### 5. 高密度设备台账、安全合规审计与双通道远程控制台

- **多维检索与批量编排**：按分组、在线态、4G 就绪、企业专机、MCMS 资产状态秒级筛选；支持重复硬件设备智能合并、批量响铃找机、精确定位、刷新公网 IP、批量开启专属代理端口与在线切换升级通道（`stable` / `beta` / `manual`）。
- **免公网暴露双通道远控**：
  1. **远程 WebADB / Scrcpy 60fps 投屏**：经 Smux 反向隧道直连手机本机 `adbd`，浏览器原生享受 60fps H.264 触控投屏、交互式 Shell、文件管理器与拖拽装包；
  2. **无障碍远程桌面（免 ADB 永驻兜底）**：无需 USB/无线调试，随时查看实时画面、点击/滑动、检视 UI 控件树（Layout Inspector 红框高亮）并辅助一键唤醒无线调试设置。

![高密度设备列表与分组管理](docs/images/ui-devices.png)

---

### 6. 新机入库配机中心：WebUSB 一键配机 + 开箱连点 6 下企业二维码

- **数据线 USB WebADB 一键配机**：浏览器直连 USB 手机，一键自动完成「读取 IMEI1/2/SN → 推送安装最新 Agent → 可选激活 Device Owner → 自动授予权限与开启无障碍 → 静默注入服务器地址与口令 → 开启 `tcpip 5555` → 同步建档」。
- **新购手机零接触扫码入库**：自动读取当前生效 APK 的下载地址与 `SIGNATURE_CHECKSUM` 生成标准 Android Enterprise 二维码；新手机开机欢迎页**连续点击 6 下**扫码即可全自动连 WiFi、装包、激活企业专机并上线。

![新机配机中心：USB WebADB 与企业二维码生成](docs/images/ui-provision.png)

---

### 7. 双模 4G/5G SOCKS5 代理中转与 `OwnCore.Ping` IP 引擎

- **双模灵活接入**：同时提供 **`:1080` 统一智能路由入口**（按用户名后缀精准锁定单机或保持分组粘性会话）与 **`10000-19999` 单机专属独立端口池**，内置连接串生成器与 **「一键实测真实 4G 出口 IP / 运营商 / 延迟」**。
- **`OwnCore.Ping` IP 识别与离线库**：多源纯文本公网 IP 并发竞速（严拒 HTML 门户页与 `100.64.0.0/10` CGNAT），支持后台一键在线下载热加载 `country.mmdb`、`GeoLite2-ASN.mmdb` 与纯真 `qqwry.dat`。

![双模 4G SOCKS5 代理路由与专属端口池](docs/images/ui-proxy.png)

---

### 8. 开箱直连 `PikachuCN/PhoneManagerV2` 自动同步、源码自动编译与全网自动 OTA 升级

- **零配置 GitHub Release 同步**：服务端默认绑定 `PikachuCN/PhoneManagerV2`，定时轮询最新 Release APK、纯 Go 解析二进制 `AndroidManifest.xml`、自动提取 `android-signature-info.txt` 中的 `SIGNATURE_CHECKSUM` 并自动设为生效版本。
- **Agent 源码自动同步编译（极速迭代双引擎）**：在后台「OTA 版本中心 → **源码自动构建**」支持精准监听 `android/` 目录新提交（定时轮询 / 手动触发 / GitHub Push Webhook HMAC-SHA256 验签），自动单调递增 `versionCode`、使用后台托管固定企业 Keystore 签名编译（**有 JDK 17 + Android SDK 时本机/Builder 容器极速直编，30MB 轻量容器自动回退 GitHub Actions 云端编译**），产物默认入库并激活 `beta` 灰度通道，测试机验证稳定后点击 **「晋升正式版」** 一键推广至 `stable` 全网！
- **全自动静默升级与 3 次失败熔断**：支持按通道（`stable`/`beta`）、分组与「仅 WiFi 免流」自动为存量手机排程升级；单机连续失败 3 次自动熔断切入 `manual` 通道，杜绝异常机型反复耗流。

![GitHub 自动同步与全网手机自动 OTA 升级中心](docs/images/ui-ota.png)

---

## 🚀 3 分钟快速启动

### 方式一：Docker Compose 一键生产部署（推荐）

```bash
git clone https://github.com/PikachuCN/PhoneManagerV2.git
cd PhoneManagerV2

# 1. 默认零外部依赖 SQLite 模式（数据持久化于 ./data）
docker compose up -d

# 2. 可选：切换至 PostgreSQL 16 模式
PM_DB_DRIVER=postgres \
PM_DB_DSN="host=postgres user=phonemanager password=phonemanager dbname=phonemanager port=5432 sslmode=disable TimeZone=Asia/Shanghai" \
docker compose --profile postgres up -d

# 3. 日后无缝滚动升级最新版本
docker compose pull && docker compose up -d
```

启动后浏览器访问 **`http://localhost:5000`**，点击登录页引导卡一键填入初始账号 **`admin` / `admin123`** 登录（首次登录后请立即在右上角修改密码）。

### 方式二：源码全栈一体化编译（产出内嵌前端的 Go 单二进制）

```powershell
# Windows (PowerShell)：自动编译前端并内嵌为单一静态可执行文件 dist\phonemanager.exe
.\scripts\build-all.ps1 -Version "v2.1.0"
.\dist\phonemanager.exe
```

```bash
# Linux / macOS (Bash)
chmod +x ./scripts/build-all.sh
./scripts/build-all.sh
./dist/phonemanager
```

---

## 📱 Android 客户端双轨打包与防失联升级

### 1. 本地快捷编译（支持交互式记忆服务器地址到 `local.properties`）

```powershell
# 交互式向导：自动记住上次输入的服务器地址与口令，回车即可一键重打 ~298 KB Release APK
.\scripts\build-android.ps1

# 命令行直接注入内置服务器地址与注册口令
.\scripts\build-android.ps1 -ServerUrl "https://pm.example.com" -EnrollmentToken "PM-DEFAULT-ENROLL-2026"

# 打与 GitHub Actions 完全一致的「空服务器地址」通用升级包
.\scripts\build-android.ps1 -NonInteractive -ClearServerUrl
```

### 2. 生成企业固定签名密钥 & 一键发布全平台全架构 Release

```powershell
# 1) 首次发版前生成固定企业签名密钥（输出 SIGNATURE_CHECKSUM 与 GitHub Secrets）
.\scripts\generate-keystore.ps1   # Linux/macOS: ./scripts/generate-keystore.sh

# 2) 一键引导发版（展示最新 Tag 与未发版提交清单，推送 Annotated Tag 触发全平台矩阵构建）
.\scripts\release.ps1             # 交互式选择 patch / minor / major / beta / 自定义版本
.\scripts\release.ps1 -Bump patch # 免交互快速发布补丁版
.\scripts\release.ps1 -Bump patch -DryRun  # 演练模式（不改动 Git）
```

```bash
# Linux / macOS
./scripts/release.sh --bump patch
./scripts/release.sh --version v2.1.0 --dry-run
```

推送 `v*` Tag（或在 GitHub 手动发布 Release / 触发 Workflow）后，`.github/workflows/release.yml` 自动产出：
- **7 架构一体化单二进制服务端**（`CGO_ENABLED=0` 内嵌前端）：`linux-amd64`、`linux-arm64`、`linux-armv7`、`windows-amd64`、`windows-arm64`、`darwin-amd64`、`darwin-arm64`；
- **独立管理后台静态部署包**：`phonemanager-web-vX.Y.Z.tar.gz`（含 `dist/` + `deploy/nginx.conf`，支持前后端分离托管）；
- **3 架构 GHCR 容器镜像**：`linux/amd64`、`linux/arm64`、`linux/arm/v7`（另有可选 `Dockerfile.builder` + `docker compose --profile builder up -d --build phonemanager-builder` 内置 Android SDK 35 支持容器内直编）；
- **签名 R8 通用 Android Agent APK**（~298 KB，0 `.so`）+ `android-signature-info.txt` + `SHA256SUMS.txt`。

---

## 🌐 4G/5G SOCKS5 代理调用速查

在后台 **「代理中转站 → 代理访问账号」** 创建账号后，业务程序可通过 `:1080` 统一智能路由端口或 `10000-19999` 专属端口直接调用手机真实 4G/5G 蜂窝网络（建议使用 `socks5h://` 确保远端蜂窝 DNS 解析防泄漏）：

```bash
# 1. 全池智能轮询（在授权分组所有在线 4G 手机间负载均衡）
curl -x "socks5h://bizuser:pass123@127.0.0.1:1080" https://4.ipw.cn

# 2. 精准锁定指定手机出口（支持设备 ID、UUID 或 MCMS 资产编号 SJ-xxxx）
curl -x "socks5h://bizuser__dev-SJ-2026-0001:pass123@127.0.0.1:1080" https://4.ipw.cn

# 3. 分组粘性会话（电商/社媒指纹浏览器在 TTL 内固定同一手机出口 IP）
curl -x "socks5h://bizuser__grp-ecom-2__sid-shop08:pass123@127.0.0.1:1080" https://4.ipw.cn

# 4. 单机专属独立端口直连（如分配给 1 号机的 :10001 端口）
curl -x "socks5h://bizuser:pass123@127.0.0.1:10001" https://4.ipw.cn
```

---

## ⚙️ 核心配置参数速查（`config.yaml` & `PM_*`）

服务端支持 `-config config.yaml` 与 `PM_*` 环境变量覆盖（完整参数字典、Android 编译属性与 GitHub Secrets 说明详见 **[《软件使用与全量配置说明书》](docs/USER_MANUAL.md#8-全量配置参数参考字典)**）：

| 环境变量 | YAML 键路径 | 默认值 | 说明 |
| :--- | :--- | :--- | :--- |
| `PM_HTTP_ADDR` | `server.httpAddr` | `:5000` | Web 控制台、REST API、Agent Smux WS 隧道端口 |
| `PM_EXTERNAL_URL` | `server.externalUrl` | 自动推导 | 服务端公开访问 URL（生成 APK 下载链与企业二维码） |
| `PM_DATA_DIR` | `server.dataDir` | `./data` | 数据目录（含 `apks/`、`snapshots/`、`geo/`、`backups/`） |
| `PM_DB_DRIVER` | `database.driver` | `sqlite` | 数据库驱动：`sqlite` / `postgres` / `mysql` |
| `PM_DB_DSN` | `database.dsn` | `./data/phonemanager.db` | 数据库连接串 |
| `PM_JWT_SECRET` | `auth.jwtSecret` | 自动生成持久化 | JWT 密钥（生产建议显式指定 32+ 位随机串） |
| `PM_WEBAUTHN_RPID` / `ORIGIN` | `auth.rpId` / `rpOrigin` | `localhost` | Passkey 免密登录域名与 Origin |
| `PM_SOCKS5_ADDR` | `socks5.unifiedAddr` | `:1080` | 统一智能路由 SOCKS5 监听地址 |
| `PM_SOCKS5_PUBLIC_HOST` | `socks5.publicHost` | `127.0.0.1` | 后台复制代理连接串时展示的外部主机地址 |
| `PM_SOCKS5_POOL_MIN` / `MAX` | `socks5.portPoolMin` / `Max` | `10000` / `19999` | 单机专属独立 SOCKS5 端口池范围 |
| `PM_GITHUB_REPO` | `github.repo` | `PikachuCN/PhoneManagerV2` | 自动轮询同步最新 APK 的 GitHub 仓库 |
| `PM_GITHUB_TOKEN` | `github.token` | `""` | 可选 GitHub PAT（私有库或高频同步配置） |
| `PM_AMAP_KEY` | `amap.key` | `""` | 可选高德地图 Web 服务 Key（设备定位逆地理编码） |

---

## 📚 完整文档导航与仓库目录

| 文档路径 | 内容说明 |
| :--- | :--- |
| [**`docs/USER_MANUAL.md`**](docs/USER_MANUAL.md) | **软件使用与全量配置说明书**：首次登录、客户端编译、三类入库配机、设备墙、代理实战、自动 OTA、全量配置字典与 FAQ |
| [**`docs/DEPLOYMENT.md`**](docs/DEPLOYMENT.md) | **生产部署与运维手册**：Docker 多数据库部署、Linux Systemd 守护、Nginx HTTPS/WebSocket 反代、固定密钥发版与热备份 |
| [**`docs/PROTOCOL.md`**](docs/PROTOCOL.md) | **PM-Tunnel v2 通信协议规范**：一机一密、Smux v2 帧结构、流类型分发、控制信令、双模 SOCKS5 语法与企业扫码载荷 |
| [**`docs/MCMS_V5_INTEGRATION.md`**](docs/MCMS_V5_INTEGRATION.md) | **MCMS V5 数字资产系统集成指南**：IMEI/SN 对账规则、PhoneManager OpenAPI 及 MCMS V5 侧 `/api/open/phone` 标准三步代码 |
| [**`docs/PROJECT_ROADMAP.md`**](docs/PROJECT_ROADMAP.md) | **项目里程碑与演进路线图**：M1~M6 建设阶段、验收指标与后续集群化规划 |
| [**`AGENTS.md`**](AGENTS.md) | **工程开发与 AI 协作规范**：模块边界、各端硬性技术红线、标准构建测试命令与全程中文 Git 提交规范 |

```text
PhoneManagerV2/
├── server/                     # Go 1.24+ 一体化服务端 (CGO_ENABLED=0, GORM 三库, Smux v2, SOCKS5, OwnCore GeoIP, Auto-OTA)
├── web/                        # Ant Design Pro V6 管理后台 (仿真设备墙, USB/远程 WebADB, 无障碍桌面, 代理与 OTA 中心)
├── android/                    # ~298 KB 零臃肿原生 Kotlin Agent (单线程 NIO 蜂窝强绑定, 六层保活, 双轨企业模式, 防失联回退)
├── deploy/                     # config.example.yaml, Nginx HTTPS/WebSocket 反代模板, Linux systemd 服务单元
├── scripts/                    # 全栈构建 (build-all.*), Android 地址注入构建 (build-android.*), 一键发版 (release.*), 签名生成 (generate-keystore.*)
├── docs/                       # 使用说明书、部署手册、协议规范、MCMS V5 集成指南与高清架构/界面配图 (docs/images/)
├── Dockerfile / Dockerfile.builder # ~30MB 生产多架构镜像 & 可选内置 JDK17+Android SDK 35 源码直编镜像
└── .github/workflows/          # CI 校验 (ci.yml)、全平台全架构发版 (release.yml) 与云端源码编译 (build-agent-source.yml)
```
