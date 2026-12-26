# PhoneManager v2 项目规划与里程碑路线图（Project Roadmap）

本文档记录 **PhoneManager v2** 企业级业务手机管理平台的分阶段建设规划、里程碑交付验收标准、Git 里程碑提交节奏及后续版本演进方向。

---

## 1. 里程碑总览

```mermaid
flowchart LR
    M1["M1 仓库基建与工程规范<br/>Git/Docker/CI/CD/文档"] --> M2["M2 Go 一体化服务端<br/>三库/RBAC/Smux/SOCKS5/API"]
    M2 --> M3["M3 极简低内存 Android Agent<br/>NIO蜂窝出口/六层保活/企业模式"]
    M2 --> M4["M4 Ant Design Pro V6 后台<br/>USB配机/双通道远控/代理/OTA"]
    M3 --> M5["M5 全栈融合单二进制验收<br/>集成编译/端到端冒烟/v2.0.0"]
    M4 --> M5
    M5 --> M6["M6 后期生态演进<br/>MCMS联调/集群调度/高级运维"]
```

---

## 2. 分阶段里程碑详细规划

### M1：仓库基建、容器化交付与工程规范（✅ 已完成）

**核心目标**：夯实全新代际独立仓库的工程底座、容器交付链路、CI/CD 自动化发版体系与多端协作规范。

- **交付清单**：
  - 仓库初始化（默认 `main` 分支）、精细化 `.gitignore`（防护数据库、密钥、构建产物与内嵌目录）
  - 三阶段多架构静态构建 `Dockerfile`（~30MB Alpine 非 root 镜像）与 `docker-compose.yml`（默认 SQLite + `postgres`/`mysql` Profiles）
  - GitHub Actions 自动化校验流水线 `.github/workflows/ci.yml` 与 `v*` Tag 全平台自动发版流水线 `.github/workflows/release.yml`（多平台服务端包 + GHCR 多架构镜像 + 固定签名 R8 APK + `SIGNATURE_CHECKSUM`）
  - 生产部署模板：`deploy/config.example.yaml`、`deploy/nginx.conf`、`deploy/phonemanager.service`
  - 跨平台构建与固定密钥脚本：`scripts/build-all.ps1`/`.sh`、`scripts/generate-keystore.ps1`/`.sh`
  - 完整文档体系：`README.md`、`AGENTS.md`、`docs/DEPLOYMENT.md`、`docs/PROTOCOL.md`、`docs/MCMS_V5_INTEGRATION.md`、`docs/PROJECT_ROADMAP.md`
- **验收标准**：所有脚本语法与 YAML 校验通过、`generate-keystore` 实测输出合法 43 位 URL-safe Base64 `SIGNATURE_CHECKSUM`，完成 M1 中文里程碑提交。

---

### M2：Go 一体化服务端与双模 4G SOCKS5 反向隧道引擎（✅ 已完成）

**核心目标**：交付可 `CGO_ENABLED=0` 纯静态编译、三数据库无缝切换的企业级 Go 后端核心。

- **交付清单**：
  - 配置加载器（`config.yaml` + `PM_*` 环境变量覆盖）与 `embed.FS` 前端托管层
  - GORM v2 多方言存储层（SQLite WAL / PostgreSQL / MySQL）与幂等初始化种子数据
  - 企业级认证与权限：JWT + Passkey（WebAuthn）+ 三级 RBAC 权限码 + 按设备分组的 `DataScope` 行级隔离 + 审计日志
  - 自研 `PM-Tunnel`（`Smux v2` over WebSocket `/api/v1/agent/tunnel`），一机一密握手与 `0x01 PROXY_TCP` / `0x02 LOCAL_ADB` / `0x03 CONTROL_RPC` 多路流分发
  - 双模高性能 SOCKS5 服务端（统一智能路由 `:1080` + 动态专属端口池 `10000-19999` + 实测出口 IP/延迟探针）
  - 远程 WebADB WebSocket 网关、按需无障碍远控网关、纯 Go APK Manifest 解析与 GitHub Release OTA 同步引擎
  - MCMS V5 资产对账同步引擎、对外 OpenAPI（`/api/open/v1/*`）与告警/高德逆编码/IP 风险画像/备份清理后台任务
- **验收标准**：`go vet ./...` 与 `go test -v -race ./...` 全部通过（含三库迁移、RBAC 分组隔离、Smux+SOCKS5 端到端转发、MCMS Mock 对账单测），`CGO_ENABLED=0 go build` 零错误。

---

### M3：极简低内存原生 Android Agent 与可选企业专机模式（✅ 已完成）

**核心目标**：打造 0 原生 `.so`、极简原生 UI、常驻 PSS 15~28 MB、通用包 ~1.5~2.0 MB 的高稳定业务手机客户端。

- **交付清单**：
  - 零臃肿工程骨架（`com.mcms.phonemanager.agent`，无 `appcompat`/`material`/`constraintlayout`/`WorkManager`/`libfrpc.so`，开启 R8 压缩）
  - 纯 Kotlin `SmuxSession`（v2 线缆级兼容）+ 单线程 NIO `Selector`（`NioProxyEngine` + 有界 `ByteBufferPool` + `CMD_UPD` 背压）+ `CellularNetworkBinder`（强制 `TRANSPORT_CELLULAR` 绑定与蜂窝专属 DNS）
  - 六层低内存强保活（前台服务 + 空闲 `eventTypes=0` 无障碍强绑定 + 原生 `JobScheduler` + `AlarmManager` + `DirectBoot` + 厂商白名单引导）
  - 全功能按需 `AgentAccessibilityService`（Android 11+ 免弹窗 WebP 画面流、手势触控、UI 控件树、受控安装辅助、无线调试恢复引导）
  - 可选企业专机模式（`EnterpriseAdminReceiver` + `EnterprisePolicyManager`，支持开箱扫码零接触激活与 USB `dpm set-device-owner`，提供防卸载、权限自授、企业合规策略与 100% 静默 OTA）
  - 极简一屏原生 `MainActivity`、`RingLogBuffer`、安全合规与增量应用清单采集、三级降级 OTA 状态机、`ProvisioningProvider`
- **验收标准**：Gradle 单元测试（`SmuxSession`、`RingLogBuffer` 等）与 Debug/Release 构建通过，校验 APK 零 `.so` 残留且体积符合瘦身目标。

---

### M4：Ant Design Pro V6 企业管理后台与三通道远程管控（✅ 已完成）

**核心目标**：对标 MCMS V5 视觉与交互规范，交付全业务闭环的企业管理控制台。

- **交付清单**：
  - 认证与全局外壳：账密 + Passkey 免密登录、统一权限指令 `src/access.ts`、前后端同源版本徽章
  - 运营大盘、设备中心（多维检索/批量指令/重复设备智能合并/详情多 Tab + MCMS 台账卡 + 企业策略面板）、设备高德地图与分组管理
  - **新机入库与企业模式配机中心**：浏览器 WebUSB 一键配机工作台（可选勾选启用 Device Owner）+ 新购手机开箱零接触企业模式二维码生成器 + 注册口令管理
  - **双通道远程控制台**：远程 WebADB/Scrcpy 60fps 投屏/Shell/文件管理 + 无障碍远程桌面（实时画布触控 + 控件树检视器 + 快捷物理按键）
  - 4G SOCKS5 代理中转中心（连接串生成器、专属端口动态管理、一键实测真实 4G 出口 IP 与延迟、代理账号配额管理）
  - OTA 版本中心（本地上传 + 一键从 GitHub Releases 同步、灰度/全量下发与批准安装）、远程配置与壁纸下发
  - MCMS V5 对接配置页、PhoneManager OpenAPI 密钥管理、RBAC 用户/角色/分组数据权限、告警中心、备份清理与审计日志
- **验收标准**：`npm run typecheck` 与 `npm run build` 零告警/零报错产出 `web/dist`，所有路由、字段名与权限码与 Go 服务端 100% 对齐。

---

### M5：全栈一体化融合验收与 `v2.0.0` 首版发布（✅ 已完成核心验收）

**核心目标**：验证前后端单二进制融合构建、跨模块协议一致性与全链路端到端场景。

- **已验收成果指标**：
  - **Go 服务端**：`go vet ./...` 0 问题，`go test -count=1 ./...` 10/10 测试套件（7 个测试包）全绿；
  - **Web 管理后台**：`npm run typecheck` 与 `npm run build` 0 报错，完整产出 `web/dist` 与 `scrcpy-server-v3.3.3`；
  - **Android Agent**：`testDebugUnitTest` & `testReleaseUnitTest` 12/12 单元/NIO 回环测试全绿，`lintVitalRelease` 通过；R8 压缩通用 Release APK 体积 **290.12 KB**（`297,087 B`），**0 个 `.so` 原生库**；
  - **全栈单二进制融合构建**：`.\scripts\build-all.ps1 -Version "v2.0.0"` 编译通过，`CGO_ENABLED=0` 内嵌前端静态二进制 `dist/phonemanager.exe` 体积 **23.84 MiB**（`24,999,424 B`）；
  - **单二进制实机进程端到端冒烟验证全绿**：内嵌 SPA 路由与 `/scrcpy` 资源、`/api/v1/system/version`、默认登录与 22 项 RBAC 权限、自定义角色 `custom_groups` 行级分组隔离、`enterprise-qr` 企业扫码载荷生成、Agent `enroll` → Smux v2 WS 隧道 → 双模 SOCKS5（统一智能路由 + 单机专属端口）实时转发、对外 OpenAPI `/api/open/v1/{devices,proxies}` 鉴权。
- **上线前操作项**：
  1. 在物理业务手机完成真机复测（WiFi+4G 双开强制蜂窝出网、内存 PSS 实测、远程 WebADB 与无障碍双通道免线操控、标准/企业模式 OTA 升级）；
  2. 运行 `scripts/generate-keystore.*` 生成正式固定企业签名密钥并配置 GitHub Secrets，推送 `v2.0.0` Tag 触发首次全自动发版。

---

### M5.5（第二阶段增强 v2.1）：仿真设备墙、GitHub 全自动 OTA、OwnCore IP 引擎与图文文档（✅ 已完成）

**核心目标**：面向真实 GitHub 仓库（`PikachuCN/PhoneManagerV2`）开箱运维、机房可视化大屏巡检、精准 4G 公网 IP 识别与防失联升级体验进行全方位产品化打磨。

- **交付清单**：
  - **零门槛首次登录与安全改密引导**：启动控制台初始凭据横幅、`GET /api/v1/auth/bootstrap-status` 智能引导卡片（改密后永久隐藏）、登录后顶部改密提醒；
  - **仿真手机平铺「设备墙」（`/devices/wall`）与菜单焦点修复**：根治父子 `/devices` 路由 key 冲突与点击焦点残留；构建 9:19.5 仿真手机矩阵大屏（有截图实时渲染 WebP 画面、无截图优雅降级数字基础信息屏、按需 ~12 KB 单帧抓拍空闲 0 开销、三档机身尺寸与深色机房模式）；
  - **`OwnCore.Ping` 公网 IP 竞速与离线归属地引擎**：多源纯文本公网 IP 并发竞速（严拒 HTML 劫持与 `100.64.0.0/10` CGNAT）、Android 端强绑定蜂窝 `SocketFactory` 探测真实 SIM IP、服务端防私网覆盖 `PublicIPPreference`、离线 `country.mmdb` / `GeoLite2-ASN.mmdb` / 纯真 `qqwry.dat` 在线镜像热更新；
  - **开箱直连 `PikachuCN/PhoneManagerV2` 全自动 OTA**：定时轮询下载 Release APK、自动提取 `SIGNATURE_CHECKSUM`、自动激活并按通道/仅 WiFi 自动升级已配手机，内置连续失败 3 次自动切换 `manual` 通道熔断保护；
  - **Android 双轨打包与防失联回退**：`scripts/build-android.ps1`/`.sh` 交互记忆 `local.properties` 或打空地址通用包；升级保留本地地址，新地址连续 5 次不可达自动回退原已验证服务器；
  - **产品级图文 `README.md` 与 `docs/USER_MANUAL.md`**：架构视觉图、7 张真实运行高清截图、分步操作教程与全量配置参数字典。

---

### M5.8（第三阶段增强 v2.2）：一键全架构发版矩阵与后台 Agent 源码自动同步编译闭环（✅ 已完成）

**核心目标**：实现跨平台一键发版全架构产出，并在管理后台内置「Android Agent 源码自动同步 + 双引擎编译 + Keystore 托管 + Beta 灰度一键晋升」极速迭代闭环。

- **交付清单**：
  - **一键发版脚本（`scripts/release.ps1` / `.sh`）**：支持 `patch` / `minor` / `major` / `beta` / 自定义版本号、未发版中文提交预览、工作区洁净检查、`-DryRun` 演练与 Annotated Tag 推送；
  - **全平台全架构 Release 流水线（`.github/workflows/release.yml`）**：支持 `push tags` / `release published` / `workflow_dispatch` 三重触发（防循环守卫），一次产出 **7 架构一体化服务端**（Linux amd64/arm64/armv7、Windows amd64/arm64、macOS amd64/arm64）、**独立管理后台静态包**（`phonemanager-web-vX.Y.Z.tar.gz`）、**3 架构 GHCR 镜像**（`amd64`/`arm64`/`arm/v7`）及签名 R8 Agent APK；
  - **可选源码直编镜像（`Dockerfile.builder` & `docker-compose --profile builder`）与云端编译工作流（`.github/workflows/build-agent-source.yml`）**：默认 30 MB 极简镜像不变，同时支持容器内直编或轻量容器无缝回退 GitHub Actions 云编译；
  - **服务端源码自动构建引擎与密钥托管**：精准监测 `android/` 目录增量提交（定时轮询 / 手动 / HMAC-SHA256 Webhook）、单调递增 `versionCode`、Keystore 上传与一键生成、实时流式构建日志与任务取消、`beta` → `stable` 一键晋升正式版；
  - **前端「源码自动构建（极速迭代）」Tab**：环境/签名自检条、双列策略配置与 Webhook 复制、密钥管理弹窗、自动轮询构建流水表、深色终端实时日志抽屉及「晋升正式版」快捷操作。

---

### M6：后期演进与生态扩展规划（v2.3+）

| 演进方向 | 规划内容 |
| :--- | :--- |
| **MCMS V5 正式双向联调** | 按 [`docs/MCMS_V5_INTEGRATION.md`](MCMS_V5_INTEGRATION.md) 在 MCMS V5 仓库落地 `/api/open/phone` 三步接口，开启定时自动资产对账、硬件参数回补与资产异常状态联动告警 |
| **批量自动化编排与任务中心** | 引入面向设备分组的定时任务编排（定时重启维护窗口、定时刷新出口 IP、批量合规基线巡检与自动修复） |
| **高可用与多地域代理网关** | 支持多节点无状态边缘 SOCKS5 / Tunnel 网关水平扩展与共享 PostgreSQL/Redis 会话状态，支撑千台以上手机规模 |
| **企业专机策略模板库** | 按业务场景（直播机、社媒运营机、测试专用机）沉淀可复用 Device Owner 合规模板（应用白名单、Kiosk 锁屏、网络与密码基线） |
| **可观测性与指标暴露** | 暴露 `/metrics` Prometheus 指标端点（在线设备数、隧道流并发、各手机 4G 代理吞吐/建连耗时/失败率、内存与协程监控），对接 Grafana 看板 |

---

## 3. Git 里程碑提交节奏

严格遵循全局中文 Git 提交规范，每个里程碑在对应模块通过校验后形成一条清晰、可回溯的原子提交：

1. **M1**：`构建(基建): 初始化仓库结构、容器编排、自动发版流水线与项目规范文档`
2. **M2**：`新增(服务端): 实现Go一体化服务端、多库存储、RBAC权限与双模SOCKS5隧道引擎`
3. **M3**：`新增(客户端): 实现零臃肿原生Android Agent、NIO蜂窝出口与可选企业模式`
4. **M4**：`新增(前端): 实现Ant Design Pro V6管理后台与三通道远程管控工作台`
5. **M5**：`测试(验收): 完成全栈融合单二进制构建与端到端联调验收`（如有跨模块联调修补则独立记录 `修复(...): ...` 提交）
