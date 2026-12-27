# PhoneManager v2 软件使用与全量配置说明书（User & Configuration Manual）

本文档面向企业运维工程师、业务技术团队与系统管理员，完整介绍 **PhoneManager v2** 的安装启动、首次登录安全引导、Android 客户端双轨打包、新机入库配机、仿真「设备墙」巡检、4G/5G 代理中转站（同端口 SOCKS5 + HTTP/HTTPS 双协议）实战调用、GitHub 全自动 OTA 升级以及全量配置参数字典。

![PhoneManager v2 总体架构图](images/hero-architecture.png)

---

## 目录

1. [快速部署与首次登录引导](#1-快速部署与首次登录引导)
2. [Android 客户端双轨编译与升级防失联机制](#2-android-客户端双轨编译与升级防失联机制)
3. [业务手机入库配机三大方式](#3-业务手机入库配机三大方式)
4. [仿真「设备墙」大屏巡检与双通道远程管控](#4-仿真设备墙大屏巡检与双通道远程管控)
5. [4G/5G 代理中转站使用实战与 OwnCore.Ping IP 策略](#5-4g5g-代理中转站使用实战与-owncoreping-ip-策略)
6. [GitHub 自动同步最新 APK 与手机全自动 OTA 升级](#6-github-自动同步最新-apk-与手机全自动-ota-升级)
7. [RBAC 权限隔离、告警备份与 MCMS V5 协同](#7-rbac-权限隔离告警备份与-mcms-v5-协同)
8. [全量配置参数参考字典](#8-全量配置参数参考字典)
9. [常见问题与排障指南（FAQ）](#9-常见问题与排障指南faq)

---

## 1. 快速部署与首次登录引导

### 1.1 启动服务端

PhoneManager v2 采用 **Go 单二进制内嵌 Ant Design Pro V6 前端** 架构，无需额外部署 Nginx 静态目录或 Node.js 运行时即可独立启动：

- **方式 A：直接运行单二进制（Windows / Linux）**
  ```powershell
  # Windows：先执行本地全栈编译（或从 GitHub Releases 下载预编译包）
  .\scripts\build-all.ps1 -Version "v2.1.0"
  .\dist\phonemanager.exe
  ```
  ```bash
  # Linux：赋予执行权限后直接启动（默认监听 :5000 与 SOCKS5 :1080，自动创建 ./data/phonemanager.db）
  chmod +x ./phonemanager
  ./phonemanager -config ./deploy/config.example.yaml
  ```

- **方式 B：Docker Compose 一键部署（支持 SQLite / PostgreSQL / MySQL）**
  ```bash
  # 1) 默认零外部依赖 SQLite 模式
  docker compose up -d

  # 2) PostgreSQL 16 模式
  PM_DB_DRIVER=postgres \
  PM_DB_DSN="host=postgres user=phonemanager password=phonemanager dbname=phonemanager port=5432 sslmode=disable TimeZone=Asia/Shanghai" \
  docker compose --profile postgres up -d

  # 3) MySQL 8.4 模式
  PM_DB_DRIVER=mysql \
  PM_DB_DSN="phonemanager:phonemanager@tcp(mysql:3306)/phonemanager?charset=utf8mb4&parseTime=True&loc=Local" \
  docker compose --profile mysql up -d
  ```

### 1.2 首次登录智能引导与安全改密

1. **控制台横幅与登录页提示卡**：首次启动且尚未修改默认密码时，服务端启动日志会醒目打印初始管理员账号与密码；浏览器打开 `http://127.0.0.1:5000/login`，登录框上方会自动显示蓝色引导卡片：
   - 默认管理员账号：`admin`
   - 默认初始密码：`admin123`
   - 点击卡片上的 **「一键填入测试」** 即可快速填入并登录；若服务端已缓存客户端安装包，登录页底部同时提供 **「下载最新 Android 客户端 APK」**（`/api/v1/agent/download-latest`）快捷入口。
2. **修改初始密码（改密后自动隐藏提示）**：
   - 登录后顶部会出现安全提醒横幅，点击右上角用户头像 → **「修改密码」** 完成改密。
   - **安全机制**：一旦 `admin` 密码不再是 `admin123`，公开接口 `GET /api/v1/auth/bootstrap-status` 立即永久返回 `defaultAdminActive: false` 且不再返回任何默认密码字段，登录页引导卡片随之彻底消失。
3. **绑定 Passkey（WebAuthn 免密登录）**：
   - 在 HTTPS 生产域名（或本地 `localhost`）下，点击右上角头像 → **「我的 Passkey 管理」** → **「注册新通行密钥」**，即可使用 Windows Hello、Touch ID、Face ID 或硬件安全密钥一键免密登录。

---

## 2. Android 客户端双轨编译与升级防失联机制

![Android 极简客户端与双轨企业模式总览](images/android-agent-overview.png)

PhoneManager v2 客户端（包名 `com.mcms.phonemanager.agent`）采用零臃肿纯原生架构，**Release APK 体积仅 ~290 KB，0 个原生 `.so` 动态库**，后台常驻内存 PSS 仅 15~28 MB。

### 2.1 本地快捷编译（灵活注入服务器地址与口令）

在本地测试或为企业内网环境定制首装包时，推荐使用 `scripts/build-android.ps1`（Windows）或 `scripts/build-android.sh`（Linux/macOS）：

```powershell
# 1) 交互式向导模式：自动读取上次保存在 android/local.properties 的地址，回车直接复用！
.\scripts\build-android.ps1

# 2) 命令行直接指定内置服务器地址与首次注册口令（自动记忆到 android/local.properties）
.\scripts\build-android.ps1 `
  -ServerUrl "https://pm.your-company.com" `
  -EnrollmentToken "PM-DEFAULT-ENROLL-2026" `
  -Version "v2.1.0"

# 3) CI / 自动化测试非交互打「空服务器地址」通用升级包（不覆盖本地 local.properties 记忆）
.\scripts\build-android.ps1 -NonInteractive -ClearServerUrl
```

```bash
# Linux / macOS
./scripts/build-android.sh --server-url "https://pm.your-company.com" --enrollment-token "PM-DEFAULT-ENROLL-2026"
./scripts/build-android.sh --non-interactive --clear-server-url
```

脚本会自动查找本机 JDK 17+（包括 Android Studio 内置 `jbr`）与 Android SDK，执行 R8 压缩编译、校验 0 `.so` 库，并将产物输出至 `dist/PhoneManager-Agent-<版本>-release.apk`，同时打印 SHA-256 与供企业扫码配机使用的 `SIGNATURE_CHECKSUM`。

### 2.2 一键全平台发版与 GitHub Actions 通用包

使用仓库内置一键发版脚本向 `https://github.com/PikachuCN/PhoneManagerV2` 推送 `v*` 标签即可全自动产出 **7 架构一体化服务端、独立管理后台静态包、3 架构 GHCR 镜像及空地址通用签名 APK**：

```powershell
# Windows 交互式引导发版（支持 -Bump patch/minor/major/beta、-Version v2.1.0、-DryRun）
.\scripts\release.ps1
.\scripts\release.ps1 -Bump patch -DryRun
```

```bash
# Linux / macOS
./scripts/release.sh --bump patch
```

`.github/workflows/release.yml` 默认以 **空服务器地址**（`AGENT_SERVER_URL=""`）构建通用签名 APK，并随 Release 附上 `android-signature-info.txt` 与 `SHA256SUMS.txt`。

### 2.3 服务器地址优先级与「5 次连败自动回退原地址」防失联状态机

为彻底杜绝「手机从 GitHub 升级空地址通用包后丢失服务器地址」或「误下发错误新服务器地址导致全网手机永久失联」，Agent 内置三级地址保护状态机：

1. **运行期取值优先级**：
   `手机本地已绑定地址 (savedServerUrl)` **>** `上次成功建连备份地址 (last_connected_server_url)` **>** `APK 编译期内置地址 (BuildConfig.DEFAULT_SERVER_URL)`。
   - **效果**：已绑定手机覆盖安装 GitHub 上的空地址通用升级包时，**100% 保留原有服务器地址与一机一密 `DeviceSecret`**，升级完秒级自动重连上线！
2. **建连成功自动备份**：
   每次 Smux v2 反向隧道成功握手连通（`STATE_CONNECTED`）后，客户端自动将当前已验证可用的 `serverUrl` 与 `deviceSecret` 刷入影子备份槽。
3. **新地址连续 5 次不可达自动回退兜底**：
   当通过运维面板切换至新服务器地址后，若新地址因域名配错、防火墙未放行或服务未就绪导致注册/隧道连接**连续失败达到 5 次**，客户端会自动触发防失联保护——**立即回退恢复上次已验证连通的原服务器地址与原 `DeviceSecret`**，并在诊断日志中记录回退事件，确保手机永不“升失联”。
4. **手机端运维诊断入口**：
   手机绑定成功后主界面自动隐藏并锁定输入框防止员工误触；运维人员可**长按「客户端版本」行**打开诊断弹窗，查看实时环形日志、当前地址与备用原地址，执行「切换服务器（保留原地址兜底）」或「一键回退原服务器」。

---

## 3. 业务手机入库配机三大方式

### 方式一：USB WebADB 数据线一键配机（推荐存量机与新机批量入库）

1. 在手机上开启「开发者选项」与「USB 调试」，用数据线连接安装有 Chrome / Edge 浏览器的管理员电脑（需通过 HTTPS 或 `http://localhost:5000` 访问后台）。
2. 进入后台 **设备中心 → 新机配机中心（`/devices/provision`）** → **「数据线 USB WebADB 一键配机」** 标签页。
3. 选择目标设备分组、注册口令；若为**全新未登录账号或刚恢复出厂设置的手机**，可勾选 **`☑ 启用企业模式 (Device Owner)`**。
4. 点击 **「连接 USB 手机并开始一键配机」**，浏览器将全自动顺序执行：
   - 采集手机品牌、型号、主副卡 IMEI1/IMEI2、MEID、SN 序列号；
   - 自动拉取后台最新生效 Agent APK 推送安装（`pm install -r -g`）；
   - （若勾选企业模式）执行 `dpm set-device-owner` 激活系统最高企业专机特权；
   - 自动授予电话状态、精确定位、通知权限，并自动写设置开启 `AgentAccessibilityService` 无障碍服务；
   - 通过广播静默注入当前后台 `serverUrl` 与 `enrollmentToken` 拉起守护服务；
   - 执行 `adb tcpip 5555` 开启本地无线 ADB 端口并同步档案至后台数据库。

### 方式二：新购手机开箱「连点 6 下」企业二维码零接触入库（免电脑免插线）

适用于新采购未拆封手机或恢复出厂设置后的专机：
1. 进入后台 **设备中心 → 新机配机中心（`/devices/provision`）** → **「开箱零接触企业模式二维码」** 标签页。
2. 选择入库目标分组、填写现场配机 WiFi 名称（SSID）与密码（APK 下载地址与 `SIGNATURE_CHECKSUM` 会自动从当前生效的 GitHub / 本地 Release 版本带出，也可手动覆盖）。
3. 点击生成二维码；将新手机开机停留在**初始欢迎页（语言选择页）**，用手指在空白处**连续点击 6 下**。
4. 系统自动打开扫码相机，扫描屏幕上的企业配机二维码——手机将自动连接 WiFi、下载校验 Agent APK、激活 **Device Owner 企业专机模式**、自动自授权限并注册上线，全程零人工干预！

### 方式三：普通手动安装接入（异地员工领用机）

1. 将本地定制好内置地址的 APK（或通用 APK + 服务器地址与注册口令）发给手机端安装打开；
2. 依次点击主界面上的 **4 项核心健康度卡片**（未就绪项点击即可直跳对应系统授权页与国产 ROM 自启动白名单页）：
   - `后台保活白名单`（一键申请豁免省电限制 + 跳转小米/华为/荣耀/OPPO/vivo 自启动页）
   - `无障碍管控服务`（开启后获得 `system_server` 强绑定保活，平时 `eventTypes=0` 零耗电）
   - `4G/5G 代理网卡`（确认插入有效 SIM 卡并保持移动数据开启）
   - `客户端版本`（确认在线状态指示灯变为绿色「运行正常」）

---

## 4. 仿真「设备墙」大屏巡检与双通道远程管控

### 4.1 仿真手机平铺「设备墙」（`/devices/wall`）

进入 **设备中心 → 设备墙**，系统以 9:19.5 现代圆角手机机身边框矩阵平铺展示所有授权设备：
- **双态自适应屏幕渲染**：
  - **有画面快照时**：手机框内直接铺满渲染最新 WebP 屏幕缩略图，底部磨砂浮层显示设备编号、名称、抓拍时间与真实公网 IP（含省市归属地）；
  - **尚无快照时（优雅降级）**：自动展示高对比度**数字基础信息屏**，一目了然呈现设备名、MCMS 资产号（`SJ-xxxx`）、市场机型名、在线状态、4G/5G 运营商与信号强度、SIM 公网出口 IP 与归属地、电池电量/温度及 4G 代理专属端口。
- **低带宽按需抓拍（空闲 0 开销）**：
  - 点击顶部工具栏 **「一键抓拍全墙画面」**（或悬停单台手机点击「抓拍画面」），服务端向在线且已开启无障碍（Android 11+）的手机下发 `capture_snapshot` 单帧指令；手机端瞬时截取单张 `maxWidth=360` 轻量 WebP（仅 **~10~18 KB**）回传并落盘保存，**无需维持持续视频推流**。
  - 支持 **紧凑巡检 / 标准机身 / 高清大屏** 三档尺寸切换、**深色机房大屏模式** 及 **15s / 30s / 60s 自动巡检刷新**。

### 4.2 双通道远程控制台（`/devices/:id/remote`）

在设备墙或设备列表中点击任意在线设备的 **「远程控制」**，可按场景自由切换两条免公网暴露的远控通道：
1. **远程 WebADB / Scrcpy 投屏（高帧率主力通道）**：
   - 浏览器通过加密 WebSocket 经 Smux 隧道 `0x02 LOCAL_ADB` 流直连手机 `127.0.0.1:5555`，提供 **60fps H.264 实时画面触控**、交互式 Shell 终端、文件上传下载管理器、高清截屏与拖拽安装 APK。
2. **无障碍远程桌面（免 ADB 永驻兜底通道）**：
   - 即使手机重启后 `adbd 5555` 尚未开启，只要无障碍服务在运行即可随时连接！支持实时 WebP 屏幕画面点击/长按/拖拽滑动、**右侧 UI 控件树检视器（Layout Inspector 节点红框高亮与精准点击）**、焦点文本输入、返回/桌面/最近任务/锁屏全局按键，以及「一键打开手机开发者无线调试页」辅助恢复远程 WebADB。
   - 关闭页面时自动断开连接，服务端立即下发 `acc_session_stop` 让手机回到 `eventTypes=0` 零开销静默态。

---

## 5. 4G/5G 代理中转站使用实战与 OwnCore.Ping IP 策略

PhoneManager v2 彻底废弃高内存的 `frpc/frps`，由 Go 服务端直接提供高性能 **同端口双协议（SOCKS5 + HTTP/HTTPS）代理网关**，并在手机端**强制绑定 `TRANSPORT_CELLULAR` 蜂窝网卡出网**（即使手机同时连接公司办公 WiFi 免流升级，代理流量与 DNS 解析仍 100% 走 4G/5G SIM 卡移动数据，绝不泄露办公宽带或服务器公网 IP）。

### 5.1 开箱即用主流程：一机一固定专属端口（`:10001`、`:10002`…）

日常把手机 4G/5G 流量提供给浏览器、指纹浏览器、业务客户端或脚本使用时，**无需手工建号、无需拼复杂路由后缀**，直接按以下三步即拿即用：

1. **手机接入自动生成固定专属端口**：
   - 手机首次注册或上线连接时（含服务端启动自检存量手机），系统自动按 **`10000 + 设备ID`** 规律分配固定专属端口（例如 1 号手机 → `:10001`、2 号手机 → `:10002`… 若端口占用则自动顺延），手机断线重连或重启后**端口号永久保持不变**。
   - 进入 **代理中转站 → 路由与专属端口（`/proxy/endpoints`）**，主表默认列出全部在役手机及其 4G 就绪状态、SIM 运营商、专属端口与一键复制菜单（在 **设备列表** 与 **设备详情页** 的网络卡片旁也可直接一键复制专属代理地址并快速测速）。
   - > **部署提示**：建议将 `config.yaml` 中的 `socks5.publicHost`（或环境变量 `PM_SOCKS5_PUBLIC_HOST`）设为服务端局域网 IP 或公网域名，后台复制出的连接串即可直接粘贴使用；Docker 部署默认映射 `10000-10100:10000-10100`（开箱支持前 100 台手机，超百台时按需扩展 `docker-compose.yml` 端口段即可）。

2. **同机或局域网零配置免密直连（SOCKS5 与 HTTP/HTTPS 双协议自适应）**：
   - **同端口双协议（Mixed-Port）**：每一个专属端口（如 `:10001`）同时支持 **SOCKS5** 与 **HTTP/HTTPS** 代理协议，外部软件无论仅支持 HTTP 代理还是支持 SOCKS5 代理，填写同一个端口即可自动识别，且目标域名全程直传手机 4G 蜂窝 DNS 解析。
   - **默认智能鉴权（`lan_no_auth`：内网免密 + 公网统一账密）**：
     - **本机或同局域网外部软件**（`127.0.0.1`、`192.168.x.x`、`10.x.x.x`、`172.16-31.x.x` 及自定义白名单 IP）：直接填写 **`服务器IP:专属端口`**（如 `192.168.1.100:10001`），**账号密码留空即可免密即连**（同时兼容携带账密连接）；
     - **跨公网访问**：来自公网非白名单的连接自动强制校验**全局统一账密**（默认账号 `pmproxy` + 首次自动生成的 8 位密码），防止公网端口被扫描盗刷手机流量。
   - **一键调整全局接入策略**：点击页面顶部 **「⚙️ 全局接入策略」**，可查看/自定义统一账号密码、配置全局附加 IP 白名单、切换默认模式（`内网免密 + 公网统一账密` / `全局统一账密` / `完全免密` / `一机一随机密码`），并可勾选 **「保存并同步应用到现有全部手机端口」** 即时生效。

   命令行连接验证示例：
   ```bash
   # 1) 本机或局域网内免密直连（同一个 :10001 端口，SOCKS5 与 HTTP 代理均可直接连通）
   curl -x "socks5h://192.168.1.100:10001" https://4.ipw.cn
   curl -x "http://192.168.1.100:10001" https://4.ipw.cn

   # 2) 公网访问（自动受全局统一账密保护）
   curl -x "socks5h://pmproxy:您的统一密码@pm.example.com:10001" https://4.ipw.cn
   curl -x "http://pmproxy:您的统一密码@pm.example.com:10001" https://4.ipw.cn
   ```

### 5.2 四步全链路真端口诊断、自定义目标网址实测与一键批量测速

- **单机四步深度诊断（`⚡ 实测 / 诊断`）**：
  点击任意手机行的 **「⚡ 实测 / 诊断」**，服务端会真实拨测本地 `127.0.0.1:<专属端口>` 执行协议握手与鉴权（而非绕过端口仅测内部通道）。弹窗内支持切换测试 **`SOCKS5 协议` / `HTTP/HTTPS 代理协议`**，并可点选快捷网址或输入任意自定义业务目标 URL（如 `https://www.baidu.com`、`https://www.qq.com`、`https://www.google.com` 或业务接口地址），直观呈现四步分段耗时与诊断结论：
  1. **① 本地端口与鉴权握手**：校验专属端口正在监听且当前生效凭据握手正常（若端口被手动关闭会直接高亮提示）；
  2. **② Smux 反向隧道建流**：校验手机长连接在线且隧道流打开顺畅；
  3. **③ 手机 4G/5G 蜂窝网卡出网**：返回真实移动运营商公网出口 IP、省市归属地与延迟；若异常则精准翻译手机端错误码（`0x02` 手机未开移动数据/SIM 卡欠费、`0x03` 蜂窝 DNS 解析失败、`0x04` 目标站点连接超时）；
  4. **④ 出口 IP 防泄漏比对 & 目标网址状态码**：自动比对服务端自身公网 IP，醒目标记 **「已确认走手机 4G 独立出口（未泄漏服务端 IP）」**，并展示目标测试网址的真实 HTTP 状态码（如 `200`）与响应耗时。
- **一键批量测速（`⚡ 一键批量实测`）**：
  点击表格上方 **「⚡ 一键批量实测」**，系统自动并发拨测权限范围内所有在线手机（支持附带指定目标网址批量验活），完成后自动更新主表每台手机的最新 4G 出口 IP、运营商归属地与延迟徽标。

### 5.3 多格式批量导出与代理连接排障日志抽屉

- **多格式批量导出（`📋 批量导出代理`）**：
  点击工具栏 **「📋 批量导出代理」**，可按需选择导出范围（仅在线且 4G 就绪 / 全部已启用端口）、协议（`SOCKS5` / `HTTP`）与凭据格式（内网免密直连格式 / 携带账密格式），实时预览并一键复制或下载以下模板：
  - **纯地址列表**：`IP:Port`（适合局域网批量导入代理池）
  - **指纹浏览器格式**：`IP:Port:User:Pass`（无缝支持 AdsPower、比特浏览器、Hubstudio 等批量粘贴导入）
  - **标准 URI 连接串**：`socks5h://...` 与 `http://...`
  - **CSV 台账表格**：含设备名、资产编号、运营商、端口、连接串与最近实测出口 IP
  - **Clash / Mihomo YAML**：直接生成标准 `proxies:` 节点配置片段
- **代理连接排障日志抽屉（`📜 代理请求日志`）**：
  点击工具栏 **「📜 代理请求日志」** 可随时查看外部业务软件接入专属端口或 `:1080` 的实时请求明细，包含请求时间、目标手机、端口号、接入协议（`socks5` / `http` / `https_connect`）、客户端来源 IP、访问目标域名与端口、上下行流量、耗时及状态（如 `ok` 成功、`auth_failed` 公网未带账密或密码错误、`dial_failed` 手机蜂窝网络未就绪），支持按设备、协议、状态与关键词筛选及一键清空。

### 5.4 高级折叠模式：统一单端口智能路由（默认 `:1080`）

在「路由与专属端口」页面底部，默认折叠收纳了 **「高级模式：统一单端口智能路由（:1080）」** 面板——仅在**云服务器安全组不便开放 `10000+` 端口段**，或**分布式爬虫希望只连单个 `:1080` 端口、通过用户名后缀动态轮询/粘性锁定手机**时使用（常规外部软件直接使用上方一机一专属端口更直观）：

1. 先进入 **代理中转站 → 代理访问账号（`/proxy/accounts`）**，创建调用账号（设置用户名、密码、客户端 IP 白名单、授权设备分组、最大并发与流量限额）；
2. 展开底部 `:1080` 智能路由生成器即可选择已有真实账号生成连接串。`:1080` 端口同样支持 **SOCKS5 与 HTTP/HTTPS 双协议**，通过在用户名后拼接双下划线路由指令动态选路：

| 路由模式 | 用户名语法 | 示例连接串（同样支持替换为 `http://`） | 说明 |
| :--- | :--- | :--- | :--- |
| **全池智能轮询** | `<user>` | `socks5h://crawler:pass123@pm.host:1080` | 在该账号授权分组内所有在线且 4G 就绪的手机间均衡轮询 |
| **精准锁定单机** | `<user>__dev-<ID/UUID/资产号>` | `socks5h://crawler__dev-SJ-2026-0001:pass123@pm.host:1080` | 强制走指定手机（支持填设备数字 ID、UUID 或 MCMS `SJ-xxxx` 资产编号） |
| **指定业务分组** | `<user>__grp-<分组编码或ID>` | `socks5h://crawler__grp-live:pass123@pm.host:1080` | 仅在指定设备分组内挑选在线 4G 手机 |
| **分组粘性会话** | `<user>__grp-<分组>__sid-<会话ID>` | `socks5h://crawler__grp-ecom__sid-shop08:pass123@pm.host:1080` | 在 TTL（默认 1800s，可追加 `__ttl-3600`）内固定锁定同一台手机出口，适合多店铺防关联 |

命令行验证示例：
```bash
# 通过 :1080 单端口智能路由验证指定手机的真实 4G/5G 移动公网出口 IP（SOCKS5 或 HTTP 均可）
curl -x "socks5h://crawler__dev-SJ-2026-0001:pass123@127.0.0.1:1080" https://4.ipw.cn
curl -x "http://crawler__dev-SJ-2026-0001:pass123@127.0.0.1:1080" https://4.ipw.cn
```

### 5.5 `OwnCore.Ping` 公网 IP 竞速与离线纯真 `qqwry.dat` / GeoIP 数据库管理

系统深度集成 `OwnCore.Ping` 的公网 IP 识别体系：
- **多源纯文本并发竞速**：并发请求 `4.ipw.cn`、`myip.ipip.net/ip`、`api.ipify.org`、`ipv4.icanhazip.com`、`ifconfig.me/ip` 等源，首个合法公网 IPv4 返回即取消慢速请求，严格剔除校园/酒店认证 HTML 劫持页与 `100.64.0.0/10` 运营商级 CGNAT 内网地址。
- **防私网覆盖保护（`PublicIPPreference`）**：一旦手机已记录有效公网 IP，后续网络抖动期间若出现私网或 CGNAT 地址，绝不覆盖已有公网 IP，仅在真实公网 IP 发生轮换时更新。
- **离线归属地库一键下载与热更新**：进入 **系统管理 → 服务端运行态（`/system/server`）**，在 **「离线 IP 归属地与运营商数据库」** 卡片中可查看 `country.mmdb`、`GeoLite2-ASN.mmdb` 与纯真 `qqwry.dat` 的加载状态，点击 **「一键在线下载更新」**（内置多镜像自动回退）或手动上传本地库文件，毫秒级热加载生效，完全摆脱第三方免费 IP API 限流。

---

## 6. GitHub 自动同步最新 APK 与手机全自动 OTA 升级

1. **开箱绑定 `PikachuCN/PhoneManagerV2`**：
   服务端默认已关联官方仓库 `PikachuCN/PhoneManagerV2`，默认开启 **每 30 分钟自动轮询 GitHub Releases**（启动 10 秒后自动首检；若仓库尚未发布首个 Release 会优雅记为 `no_release` 待命，绝不报错崩溃）。
2. **自动提取签名与自动激活**：
   一旦检测到新 Release，后台全自动下载 APK、用纯 Go 解析二进制 `AndroidManifest.xml`（提取包名、`versionCode`、`versionName` 与 SHA-256）、自动从附件 `android-signature-info.txt` 中提取企业扫码所需的 `SIGNATURE_CHECKSUM`，并按开关自动设为对应通道（正式版 → `stable`，Prerelease → `beta`）的当前生效版本。
3. **全网已配手机全自动升级与 3 次失败熔断保护**：
   - 进入 **客户端与升级 → OTA 版本中心（`/ota/releases`）**，点击 **「自动同步与自动升级策略」** 即可按需调整：
     - 是否开启全网自动升级、目标升级通道（`stable` / `beta`）、限定分组范围；
     - 安装模式：**静默升级**（Device Owner 企业专机 100% 后台锁屏无感静默完成；普通机由无障碍受控辅助或系统确认）或 **两段确认模式**；
     - 网络保护：默认仅在连接 **WiFi 免流网络** 时自动下载安装包（可按需开启移动网络下载）。
   - **3 次连续失败自动熔断**：若某台手机因系统空间不足或特殊 ROM 限制对同一目标版本连续上报 `FAILED` 达 3 次（可配），服务端自动将该手机的升级通道切为 `manual`（暂停自动升级并记录审计日志），彻底防止死循环耗流；排查解决后在设备编辑弹窗中将通道改回 `stable` 即可恢复自动升级。

### 6.1 管理后台「Agent 源码自动同步、双引擎编译与 Beta 晋升全网」（极速迭代）

针对高频迭代 Android 客户端功能的场景，无需每次手工打 Tag 发布正式 Release，即可在管理后台实现「**提交 `android/` 代码 → 后台自动拉取编译 → 灰度测试机秒级升级 → 一键晋升正式版推广全网**」：

1. **环境与固定签名密钥准备**：
   - 进入 **客户端与升级 → OTA 版本中心 → 「源码自动构建（极速迭代）」** Tab；
   - 顶部环境自检条会自动展示本机 / 容器是否具备 `JDK 17`、`Android SDK 35`、`Git` 与 `企业签名 Keystore`，并给出推荐引擎（本机或 `Dockerfile.builder` 容器自动推荐 **本地直编**；30 MB 轻量容器自动推荐 **GitHub Actions 云端编译兜底**）；
   - 点击 **「签名密钥管理」**，上传已有企业 `.keystore`/`.jks` 或点击 **「一键生成固定企业密钥」**（持久化于 `<DataDir>/keystore/` 并自动计算 `SIGNATURE_CHECKSUM`），确保源码编译包与线上手机签名 100% 一致可无缝覆盖安装。
2. **开启精准增量监测（仅监听 `android/` 目录）**：
   - 点击 **「配置自动构建策略」**，设置仓库（默认 `PikachuCN/PhoneManagerV2`）、分支（默认 `main`）、监听目录（默认 `android`）、轮询周期（默认 15 分钟）或将页面展示的 **GitHub Push Webhook URL**（`/api/v1/webhooks/agent-source-build`）与密钥配置到仓库 Webhook（强制 HMAC-SHA256 验签）；
   - 修改 `web/`、`server/` 或文档提交**绝不会误触发** Android 编译，仅当 `android/` 目录有新 Commit 时自动启动构建。
3. **自动单调版本号、实时日志与 Beta 晋升正式版**：
   - 构建系统自动计算 `versionCode = max(源码 versionCode, 数据库同包名最高 versionCode + 1)` 与 `versionName = <baseVer>-dev.<shortSha>`，绝不发生版本号倒退；
   - 点击任务行的 **「查看日志」** 可在深色终端抽屉实时观看 Gradle / 云端编译输出，或点击 **「中止」** 取消进行中的任务；
   - 编译完成后自动入库并默认激活 **`beta` 灰度通道** 自动升级测试机；确认稳定后，在 **「APK 版本库」** Tab 点击对应 Beta 版本的 **「晋升正式版」**，即可一键同步为 `stable` 通道当前生效版并触发全网自动升级。

---

## 7. RBAC 权限隔离、告警备份与 MCMS V5 协同

- **细粒度 RBAC 与分组行级隔离（`/system/users`、`/system/roles`）**：
  支持创建任意自定义角色（如「直播一组运维员」「代理只读调用员」），勾选 22 项菜单/按钮/API 三级权限码，并将数据范围设为 **「指定设备分组（`custom_groups`）」**——该角色登录后在设备墙、设备列表、代理端口、告警与日志中仅能看到被授权分组内的手机，跨分组访问在 API 层直接拦截。
- **多通道告警推送（`/system/alerts`）**：
  支持配置设备离线超时、低电量、SIM 卡异常、代理掉线、日/月流量超额规则，实时推送至 **企业微信机器人、钉钉机器人（支持加签）或自定义 Webhook**。
- **在线一致性热备份与数据清理（`/system/backup`）**：
  SQLite 模式采用 `VACUUM INTO` 无锁在线热备份，PostgreSQL/MySQL 模式生成跨库压缩快照包；支持按保留策略自动清理历史快照日志，或输入 `PURGE` 执行高危全局历史清理。
- **MCMS V5 数字资产协同（`/integration/mcms` & `/integration/openapi`）**：
  按 `IMEI / IMEI2 / SN` 自动对账绑定 MCMS V5 台账中的 `SJ-xxxx` 手机资产编号、保管人与状态（MCMS V5 侧开启 `/api/open/phone` 的三步代码契约详见 [`docs/MCMS_V5_INTEGRATION.md`](MCMS_V5_INTEGRATION.md)）。

---

## 8. 全量配置参数参考字典

### 8.1 服务端 `config.yaml` 与 `PM_*` 环境变量完整对照表

> **优先级**：环境变量 `PM_*` **>** `-config` / `PM_CONFIG` 指定的 `config.yaml` **>** 服务端内置默认值。

| YAML 配置路径 | 对应环境变量 | 默认值 | 说明 |
| :--- | :--- | :--- | :--- |
| *(命令行 `-config`)* | `PM_CONFIG` | `./config.yaml` (存在时) | 配置文件路径 |
| `server.httpAddr` | `PM_HTTP_ADDR` | `:5000` | Web 后台、REST API、Agent Smux WS 隧道监听地址 |
| `server.externalUrl` | `PM_EXTERNAL_URL` | `""` (自动按请求推导) | 服务端对外公开访问基地址（如 `https://pm.example.com`，用于拼装 OTA 下载链与企业配机二维码） |
| `server.tunnelTlsAddr` | `PM_TUNNEL_TLS_ADDR` | `""` | 可选原生 TCP+TLS 反向隧道监听端口（留空仅启用 WS 隧道） |
| `server.tunnelTlsCert` | `PM_TUNNEL_TLS_CERT` | `""` | 原生 TLS 隧道证书路径 |
| `server.tunnelTlsKey` | `PM_TUNNEL_TLS_KEY` | `""` | 原生 TLS 隧道私钥路径 |
| `server.ginMode` | `PM_GIN_MODE` | `release` | Gin 运行模式：`release` / `debug` / `test` |
| `server.dataDir` | `PM_DATA_DIR` | `./data` | 持久化数据根目录（自动创建 `apks/`、`wallpapers/`、`backups/`、`snapshots/`、`geo/` 子目录） |
| `database.driver` | `PM_DB_DRIVER` | `sqlite` | 数据库驱动：`sqlite`（纯 Go 无 CGO） / `postgres` / `mysql` |
| `database.dsn` | `PM_DB_DSN` | `./data/phonemanager.db` | 数据库连接串（PG/MySQL 连接串示例见 `deploy/config.example.yaml`） |
| `database.maxOpenConns` | `PM_DB_MAX_OPEN_CONNS` | `25` | 数据库连接池最大打开连接数 |
| `database.maxIdleConns` | `PM_DB_MAX_IDLE_CONNS` | `5` | 数据库连接池最大空闲连接数 |
| `auth.jwtSecret` | `PM_JWT_SECRET` | 自动生成存 `data/.jwt_secret` | JWT 签名密钥（生产环境建议显式配置 32 位以上高熵随机字符串） |
| `auth.tokenExpireHours` | `PM_JWT_EXPIRE_HOURS` | `72` | 管理后台 JWT 登录态有效期（小时） |
| `auth.rpId` | `PM_WEBAUTHN_RPID` | `localhost` | Passkey (WebAuthn) 依赖方域名 ID（如 `pm.example.com`） |
| `auth.rpOrigin` | `PM_WEBAUTHN_ORIGIN` | `http://localhost:5000` | Passkey 允许的前端 Origin（如 `https://pm.example.com`） |
| `auth.rpDisplayName` | `PM_WEBAUTHN_DISPLAY_NAME` | `PhoneManager v2` | Passkey 浏览器弹窗显示的系统名称 |
| `socks5.enabled` | `PM_SOCKS5_ENABLED` | `true` | 是否启动内置双模 4G/5G 代理网关（同端口兼容 SOCKS5 + HTTP/HTTPS） |
| `socks5.unifiedAddr` | `PM_SOCKS5_ADDR` | `:1080` | 统一单端口智能路由监听地址（SOCKS5 + HTTP/HTTPS 双协议） |
| `socks5.publicHost` | `PM_SOCKS5_PUBLIC_HOST` | `127.0.0.1` | 后台生成代理连接串与批量导出时展示的代理服务器主机名/局域网或公网 IP |
| `socks5.portPoolMin` | `PM_SOCKS5_POOL_MIN` | `10000` | 一机一固定专属代理端口池起始端口（默认按 `10000 + DeviceID` 自动分配） |
| `socks5.portPoolMax` | `PM_SOCKS5_POOL_MAX` | `19999` | 一机一固定专属代理端口池结束端口（Docker 默认映射 `10000-10100`） |
| `socks5.stickyTtlSeconds` | `PM_SOCKS5_STICKY_TTL` | `1800` | 分组粘性会话（`__sid-xxx`）默认绑定保持秒数 |
| `github.repo` | `PM_GITHUB_REPO` | `PikachuCN/PhoneManagerV2` | GitHub Release 自动同步目标仓库（`owner/repo`） |
| `github.token` | `PM_GITHUB_TOKEN` | `""` | 可选 GitHub PAT（访问私有仓库或提升 API 速率配额时配置） |
| `github.apiBase` | `PM_GITHUB_API_BASE` | `https://api.github.com` | GitHub API 基地址（支持企业自建 GHE / 反代镜像） |
| `amap.key` | `PM_AMAP_KEY` | `""` | 可选高德地图 Web 服务 API Key（用于 GPS 坐标逆地理编码与地图展示） |
| `retention.statusHistoryDays` | — | `30` | 设备电量/信号/遥测历史快照保留天数 |
| `retention.deviceLogDays` | — | `14` | 客户端上报诊断日志保留天数 |
| `retention.auditLogDays` | — | `90` | 后台管理员操作审计日志保留天数 |
| `retention.openApiLogDays` | — | `30` | 对外 OpenAPI 调用审计日志保留天数 |
| `retention.proxyLogDays` | — | `14` | 代理请求访问计量与排障日志保留天数 |

### 8.2 Android 客户端编译参数与 `android/local.properties` 对照表

> **解析优先级**（从高到低）：Gradle `-P` 命令行属性 **>** 系统环境变量 **>** `android/local.properties` **>** 默认空值。

| 用途 | Gradle `-P` 参数 | 环境变量 | `android/local.properties` 键名 | GitHub Actions 默认值 |
| :--- | :--- | :--- | :--- | :--- |
| 内置默认服务器地址 | `-PagentServerUrl` / `-PserverUrl` | `AGENT_SERVER_URL` | `agent.serverUrl` | `""`（空，通用包） |
| 内置默认首次注册口令 | `-PagentEnrollmentToken` / `-PenrollmentToken` | `AGENT_ENROLLMENT_TOKEN` | `agent.enrollmentToken` | `""`（空） |
| 客户端版本号名称 | `-PversionName` | `APP_VERSION_NAME` | — | 从 Git Tag 自动推导（如 `2.1.0`） |
| 客户端整数版本码 | `-PversionCode` | `APP_VERSION_CODE` | — | `major*10000 + minor*100 + patch` |
| Release 签名密钥路径 | — | `ANDROID_KEYSTORE_FILE` | — | 由 `ANDROID_KEYSTORE_BASE64` 解码 |
| 密钥库密码 / 别名 / 密钥密码 | — | `ANDROID_KEYSTORE_PASSWORD` / `ANDROID_KEY_ALIAS` / `ANDROID_KEY_PASSWORD` | — | 读取 GitHub Secrets |

### 8.3 GitHub Actions 自动发版 Secrets 与 Variables 配置清单

在 GitHub 仓库 `Settings → Secrets and variables → Actions` 中配置（首次可通过运行 `.\scripts\generate-keystore.ps1` 一键生成全部四项签名值）：

| 类型 | 名称 | 是否必填 | 说明 |
| :--- | :--- | :--- | :--- |
| **Secret** | `ANDROID_KEYSTORE_BASE64` | 强烈推荐 | 固定企业签名密钥库文件的单行 Base64 字符串（保证全网手机可覆盖升级且企业二维码 `SIGNATURE_CHECKSUM` 恒定不变） |
| **Secret** | `ANDROID_KEYSTORE_PASSWORD` | 强烈推荐 | Keystore 密码 |
| **Secret** | `ANDROID_KEY_ALIAS` | 强烈推荐 | 签名别名（默认 `phonemanager_v2`） |
| **Secret** | `ANDROID_KEY_PASSWORD` | 强烈推荐 | 签名私钥密码 |
| **Variable** | `AGENT_SERVER_URL` | 可选（默认留空） | 默认留空以产出通用空地址 APK；仅在私有 Fork 希望云端固定内置地址时填写 |
| **Variable** | `AGENT_ENROLLMENT_TOKEN` | 可选（默认留空） | 默认留空 |

---

## 9. 常见问题与排障指南（FAQ）

1. **Q：手机同时连着公司办公 WiFi 和插着 4G SIM 卡，专属代理端口（SOCKS5 / HTTP）走的是哪个网络？会泄露公司 WiFi 公网 IP 吗？**
   **A：** 100% 走 4G/5G SIM 卡移动数据网络！客户端默认采用 `cellular_strict` 策略，通过 `ConnectivityManager.requestNetwork(TRANSPORT_CELLULAR)` 持久激活蜂窝数据通道，所有代理 `SocketChannel` 均执行 `cellularNetwork.bindSocket()`，且无论外部软件使用 SOCKS5 还是 HTTP/HTTPS 代理，目标域名均原样传给手机通过蜂窝网络专属 DNS 解析；连手机上报自身公网 IP 时也是强制绑定蜂窝网卡并发竞速探测。若手机欠费或拔卡无蜂窝网络，严格模式会直接回写 `0x02` 拒绝代理，**绝不会回退办公 WiFi**（后台点击「⚡ 实测 / 诊断」也会自动比对服务端公网 IP 验证零泄漏）。

2. **Q：外部业务软件只支持填 HTTP/HTTPS 代理（不支持 SOCKS5），或者同局域网内不想配置账号密码怎么办？**
   **A：** 直接填手机对应的专属端口（如 `服务器局域网IP:10001`）即可！每个专属端口均内置 **同端口双协议自动嗅探（Mixed-Port）**，同一个端口既可当 SOCKS5 代理用，也可直接当 HTTP/HTTPS 代理用。同时系统默认启用 `lan_no_auth` 智能策略：**本机（`127.0.0.1`）与局域网私网（`192.168.x.x` / `10.x.x.x` / `172.16-31.x.x`）及白名单 IP 免填账号密码即可直连**；而来自公网的连接会自动强制要求输入全局统一账密（可在「⚙️ 全局接入策略」查看或修改），兼顾内网零配置便利性与公网防盗刷安全。

3. **Q：手机后台显示在线，但外部软件连专属端口不通或提示鉴权/连接失败，如何快速定位原因？**
   **A：** 按以下两步 10 秒即可定位：
   - 第一步：在 **「代理中转站 → 路由与专属端口」** 点击该手机的 **「⚡ 实测 / 诊断」**（可输入您实际要访问的目标网址），观察四步链路哪一步报错——若第 3 步提示 `0x02` 说明手机未开启移动数据或 SIM 卡欠费停机；若提示 `0x03` 说明手机蜂窝 DNS 解析异常；若第 1 步提示端口已停用，打开监听开关即可。
   - 第二步：若后台四步实测全部绿色通过，但外部软件仍连不上，打开顶部 **「📜 代理请求日志」** 抽屉：若能看到 `auth_failed` 记录，说明客户端来源属于公网非白名单 IP，需在软件中填入全局统一账号密码（或将该 IP 加入白名单）；若日志抽屉中**完全没有任何新连接记录**，请检查服务器防火墙/安全组是否放行了 `10000+` 端口段、Docker 容器是否映射了对应端口范围（默认 `10000-10100`），以及外部软件填写的服务器 IP 是否可达。

4. **Q：为什么浏览器打开「USB WebADB 一键配机」提示不支持 WebUSB，或无法注册 Passkey？**
   **A：** 浏览器的 `navigator.usb`（WebUSB）与 `navigator.credentials`（WebAuthn Passkey）均要求 **安全上下文（Secure Context）**。在本地电脑直接访问 `http://localhost:5000` 或 `http://127.0.0.1:5000` 可直接使用；若通过局域网 IP 或公网域名访问，请配合 `deploy/nginx.conf` 配置 HTTPS TLS 证书后使用 Chrome / Edge 访问。

5. **Q：设备墙点击「一键抓拍全墙画面」后，部分在线手机为什么仍显示数字信息屏？**
   **A：** 按需免弹窗静默截屏基于 Android 11+（API 30+）的 `AccessibilityService.takeScreenshot` 能力。若某台手机系统低于 Android 11，或尚未在手机上开启「PhoneManager 无障碍管控服务」，设备墙会自动优雅降级展示实时数字基础信息屏（不影响其 4G 代理转发与心跳监控）。

6. **Q：某台手机在 OTA 版本中心看到升级通道变成了 `manual`（手动），不再自动升级是怎么回事？**
   **A：** 这是系统的 **3 次连续失败自动熔断保护**。当该手机因存储空间耗尽、非固定签名冲突或未开启安装权限导致对同一新版 APK 连续 3 次安装失败时，系统会自动将其切为 `manual` 避免无限重试消耗流量。排查原因后，在「设备列表 → 编辑」中将其升级通道改回 `stable` 即可恢复全自动升级。
