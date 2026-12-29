# PhoneManager v2 通信协议与安全架构规范（PM-Tunnel v2）

本文档定义了 **PhoneManager v2** 服务端（Go）与原生 Android Agent（Kotlin）以及 Web 管理后台之间的完整通信协议，包含设备首次接入认证（一机一密）、自研多路复用反向隧道（Smux v2）、双模 4G/5G 代理网关（同端口 SOCKS5 + HTTP/HTTPS 双协议）、远程 WebADB 桥接、按需无障碍远程桌面协议及 Android Enterprise 零接触开箱配机规范。

---

## 1. 总体通信拓扑

```text
管理员浏览器 ──(HTTPS/WSS)────► Go 一体化服务端 (:5000) ◄══(WSS /api/v1/agent/tunnel + Smux v2)══► Android Agent
业务代理端   ──(SOCKS5/HTTP)──► Go 代理网关 (:10000-19999 专属端口池 / :1080 统一路由)             ├── Stream 0x01 PROXY_TCP        ──► 4G/5G Cellular SocketChannel
外部系统/MCMS ──(OpenAPI)─────► Go /api/open/v1/*                                                  ├── Stream 0x02 LOCAL_ADB        ──► 127.0.0.1:5555 (adbd)
                                                                                                   ├── Stream 0x03 CONTROL_RPC      ──► 心跳 / 指令 / 日志 / 无障碍远控 / 投屏录屏信令
                                                                                                   └── Stream 0x04 MEDIA_PROJECTION ──► 原生 H.264 30fps 高清视频流 (免 ADB)
```

---

## 2. 设备首次接入与「一机一密」认证

### 2.1 设备注册（Enrollment）

首次部署的 Android Agent 通过以下任一途径获取 `serverUrl` 与 `enrollmentToken`：
- 手机端界面手动输入；
- 后台 USB WebADB 配机工作台通过 `ProvisioningProvider` / 广播静默写入；
- Android Enterprise 开箱扫码配机经 `EXTRA_PROVISIONING_ADMIN_EXTRAS_BUNDLE` 自动下发。

Agent 调用注册接口换取持久化一机一密凭据：

- **端点**：`POST /api/v1/agent/enroll`
- **请求体（JSON）**：
  ```json
  {
    "enrollmentToken": "pm-enroll-xxxx",
    "deviceUuid": "550e8400-e29b-41d4-a716-446655440000",
    "name": "Xiaomi 14",
    "manufacturer": "Xiaomi",
    "brand": "Xiaomi",
    "model": "23127PN0CC",
    "cpuModel": "SM8650",
    "cpuAbi": "arm64-v8a",
    "androidVersion": "14",
    "sdkInt": 34,
    "osName": "HyperOS",
    "osVersion": "2.0",
    "osBuild": "OS2.0.5.0.VNCCNXM",
    "imeEnabled": true,
    "imeActive": false,
    "imeAutoSwitch": true,
    "totalRamMb": 12288,
    "totalStorageGb": 256,
    "screenResolution": "1200x2670",
    "imei": "860000000000001",
    "imei2": "860000000000002",
    "meid": "",
    "serialNumber": "SN12345678",
    "macAddress": "",
    "agentVersionCode": 20000,
    "agentVersionName": "2.0.0",
    "isEnterpriseMode": false
  }
  ```
- **响应体（统一信封）**：
  ```json
  {
    "code": 0,
    "message": "ok",
    "data": {
      "deviceId": 1,
      "deviceUuid": "550e8400-e29b-41d4-a716-446655440000",
      "deviceSecret": "pms_xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx",
      "name": "Xiaomi 14",
      "deviceName": "Xiaomi 14",
      "assetCode": "SJ-2026-0001",
      "groupId": 1,
      "groupName": "默认分组",
      "deviceProfile": {
        "deviceId": 1,
        "deviceName": "Xiaomi 14",
        "marketName": "小米 14",
        "assetCode": "SJ-2026-0001",
        "groupName": "默认分组",
        "ownerName": "张三",
        "wechatAccount": "wx_sales_001",
        "phoneNumber": "13800138000",
        "remark": "华东主号",
        "proxyPort": 10001,
        "proxyPortEnabled": true,
        "publicIpLocation": "广东深圳",
        "publicIpIsp": "中国移动",
        "customFields": [
          { "label": "抖音号", "value": "dy_001" }
        ]
      },
      "trafficQuota": {
        "todayAgentBytes": 1048576,
        "todayProxyBytes": 524288,
        "todayCellularBytes": 1048576,
        "monthAgentBytes": 10485760,
        "monthProxyBytes": 5242880,
        "monthCellularBytes": 10485760,
        "dailyQuotaMb": 500,
        "monthlyQuotaMb": 10240,
        "autoCircuitBreak": true,
        "quotaMetric": "cellular_and_proxy",
        "quotaBypassPeriod": "",
        "quotaExceeded": false,
        "quotaReason": ""
      },
      "remoteConfig": {
        "hash": "a1b2c3d4e5f60708",
        "values": {
          "keepalive.mode": "smart",
          "keepalive.tunnelCellularFailover": "true",
          "security.opsPasswordRequired": "false",
          "security.opsPasswordHash": "",
          "traffic.dailyQuotaMb": "0",
          "traffic.monthlyQuotaMb": "0",
          "traffic.autoCircuitBreak": "true",
          "traffic.quotaMetric": "cellular_and_proxy",
          "ui.showPublicIp": "true",
          "ui.showProxyPort": "true",
          "ui.showHardwareIds": "true"
        }
      },
      "serverTime": 1735195746000,
      "tunnelPath": "/api/v1/agent/tunnel",
      "heartbeatIntervalMs": 30000
    }
  }
  ```
- **向后兼容与回退规则**：顶层保留 `deviceName` / `assetCode` / `groupName` 字段以兼容旧版客户端；`deviceProfile.assetCode` 为空时自动回退 `mcmsAssetCode`，`deviceProfile.ownerName` 为空时自动回退 `mcmsCustodianName`。
- **运维密码哈希安全约束**：服务端 `security.opsPasswordHash` 仅存储带随机盐的 `SHA-256` 摘要，格式为 `sha256$<16位hex随机盐>$<64位hex摘要>`（计算公式 `SHA-256(salt + ":" + plain)`），明文绝不落库或下发。
- **安全约束**：服务端数据库仅保存 `DeviceSecret` 的单向安全哈希（`DeviceSecretHash`），原始密钥仅在首次注册或管理员显式「重置设备密钥」时下发一次；后续所有 HTTP/WS 隧道请求均凭 `X-Device-UUID` 与 `X-Device-Secret` 校验身份。

---

## 3. PM-Tunnel 反向多路复用隧道（Smux v2 over WebSocket）

### 3.1 传输层握手

- **WebSocket 入口**：`wss://<host>/api/v1/agent/tunnel`（兼容 `ws://` 内网场景，推荐 HTTPS/WSS 复用 443 端口穿透企业 Nginx）。
- **认证方式**（Header 优先，兼容 Query 参数）：
  - Header：`X-Device-UUID: <uuid>`、`X-Device-Secret: <secret>`
  - Query：`?uuid=<uuid>&secret=<secret>`
- **数据封装**：所有 Smux 帧均封装在 WebSocket **Binary Frame（opcode=0x2）** 中连续传输，服务端通过 `net.Conn` 适配器无缝对接 `github.com/xtaci/smux` v2，Android 端由纯 Kotlin `SmuxSession` 直接读写字节流。
- **重连防误踢**：每次建立隧道会话生成唯一 `sessionId`；当设备网络闪断发起重连时，服务端先注册新会话再按旧 `sessionId` 原子关闭半开旧连接，避免旧连接 `Close` 回调误删新上线设备。

### 3.2 Smux v2 帧头与滑动窗口规范

严格兼容 `github.com/xtaci/smux` **Version 2** 二进制格式，采用 **8 字节小端序（Little-Endian）帧头**：

| 偏移 | 长度 | 字段 | 类型 | 说明 |
| :--- | :--- | :--- | :--- | :--- |
| `0` | 1B | `VER` | `uint8` | 固定为 `2`（Smux v2） |
| `1` | 1B | `CMD` | `uint8` | `0=SYN`（建流）、`1=FIN`（关流）、`2=PSH`（数据）、`3=NOP`（保活）、`4=UPD`（窗口更新） |
| `2` | 2B | `LEN` | `uint16 LE` | 紧随其后的载荷字节数（最大 `16384`） |
| `4` | 4B | `SID` | `uint32 LE` | 流 ID：Agent 客户端建流使用奇数（`3, 5, 7...`），Go 服务端建流使用偶数（`2, 4, 6...`） |

**核心参数基线**：

| 参数 | 建议值 | 说明 |
| :--- | :--- | :--- |
| `Version` | `2` | 开启单流滑动窗口背压（`CMD_UPD`） |
| `KeepAliveInterval` | `25s` | 发送 `CMD_NOP` 心跳间隔 |
| `KeepAliveTimeout` | `75s` | 超时未收到任何帧则判定链路断开并触发指数退避重连 |
| `MaxFrameSize` | `16384` (16 KiB) | 单帧最大负载，对齐手机端 `ByteBufferPool` 块大小 |
| `MaxReceiveBuffer` | `1048576` (1 MiB) | 整条隧道总接收缓冲上限，严控移动端内存 |
| `MaxStreamBuffer` | `262144` (256 KiB) | 单流初始发送/接收窗口 |

**`CMD_UPD`（cmd=4）载荷格式（8 字节 Little-Endian）**：

| 偏移 | 长度 | 字段 | 说明 |
| :--- | :--- | :--- | :--- |
| `0` | 4B | `consumed` (`uint32 LE`) | 本端已累计消费的字节数 |
| `4` | 4B | `window` (`uint32 LE`) | 本端当前剩余可接收窗口大小（当消费量 >= `131072` 时主动回送） |

> **背压联动（防 OOM 关键机制）**：当 Agent 侧单线程 NIO `Selector` 检测到某条 Smux 流的对端剩余窗口为 0 时，立即撤销对应 `SocketChannel` 的 `SelectionKey.OP_READ` 关注，直到收到服务端回传的 `CMD_UPD` 恢复窗口后再重新注册 `OP_READ`。

---

## 4. 隧道内多路流类型分发（Stream Type）

每条新建 Smux 流的**第 1 个字节**标识流业务类型：

### 4.1 `0x01` — `PROXY_TCP`（4G/5G 代理转发流，Server -> Agent）

1. **建流请求头（Server -> Agent）**：
   ```text
   +------+-----------+---------+------------------+---------------+
   | 0x01 | netPolicy | hostLen | host (UTF-8)     | port (BE u16) |
   +------+-----------+---------+------------------+---------------+
     1B       1B          1B        hostLen bytes         2B
   ```
   - `host`：客户端请求的目标 IP 或**原始域名字符串**（无论上游是 SOCKS5 还是 HTTP/HTTPS 代理，Go 服务端均不在本地解析域名，原样透传至手机端在蜂窝网卡上完成 DNS 解析）。
   - `netPolicy` 出网策略字节：
     - `0x00`：`cellular_strict`（**默认强制蜂窝** —— 仅使用 `TRANSPORT_CELLULAR` 网卡解析 DNS 并 `bindSocket`，若无 4G/5G 信号立即返回 `0x02` 拒绝，绝不回退办公 WiFi）
     - `0x01`：`cellular_preferred`（优先蜂窝网卡，蜂窝不可用时回退系统默认网络）
     - `0x02`：`system_default`（跟随手机当前默认路由）
2. **建连应答（Agent -> Server，1 字节）**：
   - `0x00`（`ReplyOK`）：目标 TCP 建连成功，随后进入原始全双工字节转发；
   - `0x01`（`ReplyErrGeneral`）：通用失败或本地并发受限；
   - `0x02`（`ReplyErrNoCell`）：严格蜂窝模式下 4G/5G 网络未就绪；
   - `0x03`（`ReplyErrDNS`）：DNS 解析失败（蜂窝专属 DNS 超时或无记录）；
   - `0x04`（`ReplyErrConnect`）：目标 TCP 连接失败或超时；
   - `0x05`（`ReplyErrInvalid`）：请求头格式非法或目标地址无效；
   - `0x06`（`ReplyErrQuotaExceeded`）：设备今日或本月流量已达上限，已触发流量熔断保护自动暂停 4G 代理转发（`0x02 LOCAL_ADB` 与 `0x03 CONTROL_RPC` 心跳控制通道不受阻断，管理员可在后台提额或临时解除限流）。

### 4.2 `0x02` — `LOCAL_ADB`（本机 ADB 桥接流，Server -> Agent）

1. **建流请求头（Server -> Agent）**：
   ```text
   +------+---------------+
   | 0x02 | port (BE u16) |
   +------+---------------+
     1B          2B
   ```
   - `port` 通常为 `5555`（`adb tcpip 5555`）或 Android 11+ 动态无线调试配对/连接端口。
2. **建连应答（Agent -> Server，1 字节）**：
   - `0x00`：Agent 连接本机 `127.0.0.1:<port>`（若被拒则仅对本机局域网 IPv4 回退一次，绝不路由外部主机）成功，随后透传 ADB 协议帧至 `/api/v1/devices/:id/webadb/ws` 或服务端内置无线调试 SPAKE2+ 配对/补权引擎；
   - 非 `0x00`：连接本机 `adbd` 失败（如尚未开启 `tcpip 5555` 或无线调试端口已变更）。

### 4.3 `0x03` — `CONTROL_RPC`（常驻控制信令流，Agent -> Server）

Agent 建立 Smux 会话后立即主动打开 `sid = 3` 奇数流，首字节写入 `0x03`，此后双向全部采用 **长度前缀 JSON 帧**：

```text
+-----------------------+------------------------------+
| frameLen (uint32 BE)  | UTF-8 JSON Payload           |
+-----------------------+------------------------------+
          4B                    frameLen bytes
```

**通用 JSON 帧封装结构**：
```json
{
  "type": "heartbeat",
  "id": "req-1735195746001",
  "ts": 1735195746001,
  "payload": { ... }
}
```

**核心消息类型清单**：

| `type` | 方向 | 说明 |
| :--- | :--- | :--- |
| `heartbeat` | Agent -> Server | 周期遥测（携带递增 `heartbeatSeq` 幂等序号、电量、温度、信号、SIM 卡状态、蜂窝就绪状态、流量增量 `mobileTxDelta`/`mobileRxDelta`/`wifiTxDelta`/`wifiRxDelta`/`proxyTxDelta`/`proxyRxDelta`/`agentTxDelta`/`agentRxDelta`/`agentCellularBytesDelta`/`apkDownloadBytesDelta`/`logUploadBytesDelta`、应用指纹哈希 `appListHash`、远程配置哈希 `remoteConfigHash`、能力协商位 `supportsSyncBundle`（`bool`，为 `true` 时声明支持 `sync_bundle` 零往返热推送）、安全合规项、系统定制版本 `osName`/`osVersion`/`osBuild`/`androidVersion`/`sdkInt`（支持系统 OTA 后自动刷新）、远控输入法就绪态 `imeEnabled`/`imeActive`/`imeAutoSwitch`、ADB 监听状态与动态端口 `adbdListening`/`adbdPort`/`adbdTlsPort`/`adbdMode`（`"tcpip"|"tls"|"none"`）、企业模式状态、待装 APK 进度） |
| `heartbeat_ack` | Server -> Agent | 心跳确认（`serverTime`、`heartbeatIntervalMs`、`requestAppList`、顶层向后兼容 `deviceName`/`assetCode`/`groupName`、完整业务档案 `deviceProfile`、日/月流量配额与熔断快照 `trafficQuota`、差分远程配置 `remoteConfig`、`pendingCommands`、`enterprisePolicy`） |
| `sync_bundle` | Server -> Agent | 能力协商零往返实时热推送（后台批量/单条更新远程配置、修改设备档案/分组或批量编辑设备后，仅对心跳上报 `supportsSyncBundle=true` 的受影响在线设备直推；载荷 `{reason, serverTime, deviceName, assetCode, groupName, deviceProfile, trafficQuota, remoteConfig:{hash, values}}`，其中 `deviceName`/`assetCode`/`groupName` 永不省略空字符串且 `remoteConfig.values` 始终输出完整对象）。对尚未升级的旧版客户端（`supportsSyncBundle=false`），服务端自动降级发送不落库临时 `command`（`{commandId:"", commandType:"heartbeat", payload:{reason}}`）触发 ~150ms 内即时心跳拉取，不写入 `device_commands` |
| `command` | Server -> Agent | 即时远程指令下发（`{commandId, commandType, payload}`：响铃、定位、刷新 IP、拉取应用、OTA 升级、壁纸、企业策略、远程锁屏、开启无线调试页等） |
| `command_ack` | Agent -> Server | 指令执行回执（`{commandId, success, message, data}`） |
| `logs` | Agent -> Server | 客户端 `RingLogBuffer` 批量去重日志上报（`{sentAtMs, entries:[{level,tag,message,logTimeMs}]}`，含 ERROR 滑窗保底） |
| `acc_session_start` | Server -> Agent | 首个管理员打开无障碍远控面板时下发（`{fps, quality, maxWidth}`），唤醒按需截屏流与操控通道 |
| `acc_session_stop` | Server -> Agent | 所有管理员离开远控面板时下发（`{}`），停止截屏并恢复 `eventTypes = 0` 静默态 |
| `acc_cmd` | Server -> Agent | 无障碍/输入法/剪贴板远控动作（`{action, x, y, x2, y2, durationMs, text, mode, autoSend, replaceExisting, imeAction, count, sensitive, autoPaste, globalAction, nodeId, fps, quality, maxWidth}`；含 `input_text`/`ime_input` 拟人或极速上屏、`clear_text`、`backspace`、`editor_action`、`clipboard_get`、`clipboard_set`、`open_ime_settings`、`show_ime_picker`） |
| `acc_frame` | Agent -> Server | Android 11+ `takeScreenshot` 缩放编码后的 WebP 屏幕帧（`{format:"webp", width, height, data:"<b64>", ts}`） |
| `acc_tree` | Agent -> Server | 精简 UI 节点树快照 JSON（`{width, height, nodes:[...]}`） |
| `acc_state` | Agent -> Server | 无障碍与输入法状态反馈（`{enabled, streaming, adbdPort, mode?, imeEnabled, imeActive, imeAutoSwitch, imeComponent?, message}`） |
| `acc_clipboard` | Agent -> Server | 手机剪贴板读取结果、写入确认或远控活跃期实时复制同步（`{direction:"from_phone"|"to_phone"|"changed", ok, text, source:"ime"|"ime_transient"|"direct"|"focus_fallback"|"none"|"clipboard"|"ime_instant"|"acc_paste"|"acc_set_text", autoPasted?, needsIme?, message?, ts}`）；服务端经 `AccessibilityHub` 实时中继至当前设备所有 WebP / H.264 浏览器观察者，**绝不落库** |
| `acc_input_result` | Agent -> Server | 文本输入/清空/退格/发送动作执行回执与实际生效通道回报（`{ok, channel:"ime_humanized"|"ime_instant"|"acc_paste"|"acc_set_text"|"ime_clear"|"acc_clear"|"ime_backspace"|"acc_backspace"|"ime_action"|"acc_ime_enter"|"none", autoSent, message?, ts}`），实时转发至所有活跃观察者 |
| `clipboard_push` | Server -> Agent | 纯内存单机/批量剪贴板实时直推信令（`{text, sensitive, autoPaste}`），由服务端直接经活跃 Smux `0x03` 隧道推送，**不写入 `device_commands` 与 `sys_audit_logs` 明文** |
| `snapshot_result` | Agent -> Server | 响应 `capture_snapshot` 指令回传的单帧轻量设备墙缩略图（`{format:"webp", width, height, data:"<b64>", ts, error?}`，无需维持连续远控流） |
| `proj_session_start` | Server -> Agent | 首个管理员切换至「高清投屏 (H.264)」时下发（`{maxWidth, maxFps, bitrate, autoConfirm}`），唤醒按需 `ScreenProjectionService` |
| `proj_session_stop` | Server -> Agent | 全部 H.264 观察者切回 WebP 或断开时下发（`{}`），停止 H.264 推流；若无进行中的后台录屏则立即销毁投屏服务 |
| `proj_request_idr` | Server -> Agent | 后加入的 H.264 观察者接入或弱网丢帧恢复时下发（`{}`），请求硬件编码器立即生成一帧 IDR 关键帧 |
| `proj_state` | Agent -> Server | 投屏/授权状态回报（`{active, streaming, recording, recordingUid, width, height, screenWidth, screenHeight, fps, bitrate, fallback, reason, message}`）；授权被拒/超时上报 `fallback:"webp"` 引导前端自动降级 |
| `record_status` | Agent -> Server | 手机端原生后台录屏状态同步（`{recordingUid, status:"recording"|"uploading"|"ready"|"failed", durationSec, targetDurationSec, fileSize, width, height, bitrateKbps, error}`） |
| `adb_wireless_discovered` | Agent -> Server | 手机端 `NsdManager` 在 90 秒配对窗口或按需探测中发现本机 `_adb-tls-pairing._tcp.` / `_adb-tls-connect._tcp.` 端口后实时上报（`{sessionId, serviceType:"pairing"|"connect", serviceName, host, port, pairingPort, connectPort}`），经本机网卡 IP 校验防同 Wi-Fi 多机串扰 |

**远程命令（`commandType`）扩展 — 后台原生录屏与无线调试配对发现**：

| `commandType` | `payload` 字段 | 说明 |
| :--- | :--- | :--- |
| `start_screen_record` | `{recordingUid, durationSec, maxWidth, maxFps, bitrate, autoConfirm}` | 启动手机端原生硬件 H.264 + `MediaMuxer` 后台 MP4 录屏（`durationSec` 范围 `5..300` 秒，`bitrate` 单位 bps）；录制完成后自动走系统默认网络（WiFi 优先）上传并清理临时文件 |
| `stop_screen_record` | `{recordingUid}` | 提前终止正在进行的后台录屏，立即安全封装 MP4 并回传服务端 |
| `start_wireless_adb_pair_watch` | `{sessionId, serviceName, durationSec, openSettings}` | 启动限时原生 `NsdManager` 发现（默认 90s），同步监听 `_adb-tls-pairing._tcp.` 与 `_adb-tls-connect._tcp.`；`openSettings=true` 时顺带唤起手机无线调试/开发者选项页；发现本机端口后立即回报 `adb_wireless_discovered` |
| `stop_wireless_adb_pair_watch` | `{sessionId}` | 提前终止 `NsdManager` 无线调试端口监听，恢复空闲态零开销 |

#### 4.3.1 远程配置批量原子热下发与通知栏 / 未解锁界面策略键（v2.5.0+）

- **批量原子保存与即时隧道热推送接口**：`POST /api/v1/remote-configs/batch`（权限 `config:manage`）
  - **请求体**：`{"groupId": 0, "items": [{"cfgKey": "...", "value": "...", "valueType": "string", "description": "..."}], "deleteKeys": ["..."]}`
  - **响应体**：`{"items": [...], "deletedCount": 0, "pushedOnline": 12, "totalOnline": 12}`
  - **行为**：所有增删改在单事务内原子落库（校验 `ui.lockedScreenConfig` 合法 JSON 对象，并自动对 `security.opsPassword*` 加盐 SHA-256 哈希），统一失效 `RemoteConfigCache` 与 `TrafficQuotaGuard` 缓存，并按作用域并发扇出推送受影响在线设备（`groupId = 0` 推送全量在线设备，`groupId > 0` 仅推送该分组在线设备）。单条 CRUD 接口（`POST /PUT /DELETE /api/v1/remote-configs`）与单机/批量设备编辑（`PUT /api/v1/devices/:id`、`POST /api/v1/devices/batch-update`、`assign_group`）亦同步触发热推送。
- **新增远程配置键（均支持全局 `groupId=0` 与分组覆盖 `groupId>0`）**：
  - `notification.subTextTemplate`（`string`，默认 `""`）：Android 前台服务通知卡片顶部可选副标题头标模板（渲染至 `Notification.Builder.setSubText`），留空不显示；与 `notification.titleTemplate`、`notification.bodyTemplate` 共同支持全量 13 项动态变量：`{deviceName}`、`{assetCode}`、`{groupName}`、`{mode}`、`{status}`、`{network}`、`{publicIp}`、`{version}`、`{ownerName}`、`{wechatAccount}`、`{phoneNumber}`、`{remark}`、`{todayTraffic}`。
  - `ui.lockedScreenConfig`（`json`，默认 `""`）：Android 客户端未解锁极简界面展示策略 JSON（留空沿用内置 `standard_profile` 标准业务档案模式），结构如下：
    ```json
    {
      "preset": "standard_profile",
      "header": {
        "titleTemplate": "",
        "subtitleTemplate": "",
        "showAssetCode": true,
        "showOnlineStatus": true,
        "showModeBadge": false,
        "showServerInfo": false
      },
      "notice": {
        "enabled": false,
        "title": "",
        "bodyTemplate": "",
        "tone": "info"
      },
      "profile": {
        "enabled": true,
        "showOwner": true,
        "showWechat": true,
        "showGroup": true,
        "showProxyPort": true,
        "showPhoneNumber": false,
        "showRemark": true,
        "showCustomFields": true
      },
      "sections": {
        "showOtaBanner": true,
        "showTrafficCard": false,
        "showTelemetryCard": false,
        "showHealthCard": false
      },
      "footer": {
        "showVersion": true,
        "showUnlockButton": true
      }
    }
    ```
    - `preset` 预设标识：`standard_profile`（标准业务档案）、`minimal_stealth`（极简隐身公告）、`staff_self_check`（员工协作自检）、`readonly_dashboard`（全只读看板）。
    - `notice.tone` 色调标识：`info` | `warn` | `danger` | `neutral`；`notice.bodyTemplate` 支持多行换行与 13 项动态变量渲染。
    - 当 `footer.showUnlockButton` 为 `false` 时，客户端始终保留隐蔽解锁手势（连续点击顶部图标 5 次或长按顶部图标/标题）并严格经管理员密码校验，未解锁态下长按版本号亦不可绕过管理员锁屏。

### 4.4 `0x04` — `MEDIA_PROJECTION`（免 ADB 原生高清 H.264 视频流，Agent -> Server）

当设备收到 `proj_session_start` 并完成 `MediaProjection` 授权后，Agent 主动打开一条 Smux 奇数流，首字节写入 `0x04`，随后连续发送长度前缀帧包：

```text
+------+------------+--------------------+------------------------+--------------------+
| 0x04 | flags (1B) | ptsUs (int64 BE)   | payloadLen (uint32 BE) | payload (N bytes)  |
+------+------------+--------------------+------------------------+--------------------+
  流首B  ◄──────────── 循环每帧 13 字节帧头 + payload（单帧上限 4 MiB）──────────────►
```

- **`flags` 枚举定义**：
  - `0x00`（`ProjFlagDelta`）：H.264 Annex-B 增量 P 帧；客户端发送前检查 Smux 发送窗口，弱网拥塞时主动丢弃 P 帧并在恢复后请求 IDR 关键帧，杜绝延迟堆积与 OOM；
  - `0x01`（`ProjFlagConfig`）：H.264 Annex-B 编解码器配置帧（`SPS + PPS`，对应 `MediaCodec.BUFFER_FLAG_CODEC_CONFIG`）；服务端自动缓存最新配置帧供后加入观察者秒开；
  - `0x02`（`ProjFlagIDR`）：H.264 Annex-B IDR 关键帧（对应 `MediaCodec.BUFFER_FLAG_KEY_FRAME`）；
  - `0x03`（`ProjFlagMeta`）：UTF-8 JSON 元数据帧（`{"width":720,"height":1600,"screenWidth":1080,"screenHeight":2400,"fps":30,"bitrate":2000000}`），服务端自动缓存并在新观察者加入时最先补发，用于前端坐标精确映射与 UI 控件树叠层对齐。
- **单帧大小上限**：`4 MiB`（`4194304` 字节），超过上限服务端立即关闭异常视频流以防内存滥用。
- **流隔离特性**：隧道闪断仅停止实时 `0x04` 推流，不影响同一硬件编码器正在进行的本地后台 `.mp4` 录制。

---

## 5. 双模 4G/5G 代理网关规范（同端口 SOCKS5 + HTTP/HTTPS 双协议）

Go 服务端内置双模 4G/5G 代理网关，同时提供最直观常用的 **「一机一固定专属端口池（`10000-19999`）」** 与面向单端口防火墙/动态爬虫场景的 **「统一单端口智能路由（`:1080`）」**。两种模式均原生支持 **同端口自适应双协议（Mixed-Port：SOCKS5 + HTTP/HTTPS）**。

### 5.1 主模式：一机一固定专属端口池（默认 `10000-19999`）与 `lan_no_auth` 智能鉴权

1. **规律化自动端口分配与持久化生命周期**：
   - **触发时机**：服务端启动存量自检（`SyncAllFromDB`）、新机首次注册（`POST /api/v1/agent/enroll`）、手机 Smux 隧道重连上线（`hub.OnConnect`）以及停用设备重新启用时，当全局策略 `autoAssignOnConnect = true`（默认开启）时自动确保每台在役手机拥有固定专属端口。
   - **规律编号规则**：首次分配优先取 `PortPoolMin + DeviceID`（默认 `10000 + DeviceID`，例如设备 `#1` → `:10001`、设备 `#2` → `:10002`）；若超出 `[PortPoolMin, PortPoolMax]` 或端口已被其他设备/宿主机进程占用，则自动顺延选取池内最小空闲可用端口。
   - **重连永久保持不变**：端口绑定持久化于 `device_proxy_ports` 表，手机网络闪断重连、重启或恢复出厂重新配机合并后，专属端口号与管理员启停状态均保持不变；隧道转发层通过 `DialDeviceIDProxy` 优先按 `deviceId` 动态寻址当前活跃 Smux 会话（回退 `deviceUuid`），彻底消除设备合并更新 UUID 后的缓存失联问题。

2. **全局默认接入策略（`proxy.dedicated_policy`，默认 `lan_no_auth`）**：
   专属端口默认 `authMode = "inherit"`（实时跟随全局策略，修改全局策略无需重启端口监听器即时生效；单端口也可单独覆盖）：

   | 鉴权策略码 | 策略名称 | 鉴权判定行为 |
   | :--- | :--- | :--- |
   | `lan_no_auth` *(默认)* | **内网/白名单免密 + 公网统一账密** | 来源 IP 属于本机回环（`127.0.0.0/8`、`::1`）、RFC 1918 私网局域网（`10.0.0.0/8`、`172.16.0.0/12`、`192.168.0.0/16`）、IPv6 私网/链路本地（`fc00::/7`、`fe80::/10`）或命中合并 IP/CIDR 白名单时，**直接允许 `IP:端口` 免密直连**（同时兼容携带正确账密连接）；公网非白名单来源**强制校验全局统一账密**（默认账号 `pmproxy` + 自动生成的 8 位高可读密码），严防公网扫描盗刷 |
   | `unified_auth` | **全局统一账密** | 无论内网或公网来源（在通过可选 IP 白名单前提下），均强制校验全局统一账号与密码 |
   | `no_auth` | **完全免密直连** | 不校验账号密码（强烈建议配合防火墙或 IP/CIDR 白名单限制可信来源） |
   | `random_per_port` / `custom_auth` | **一机一独立密码** | 每个专属端口分配独立随机凭据或管理员自定义独立账密 |

   > **双栈与 CGNAT 安全边界**：内网判定基于 `netip.ParseAddr` + `.Unmap()` 自动解包 IPv4-mapped IPv6 地址（如 `::ffff:192.168.1.50`），并**显式排除运营商级 NAT 地址段 `100.64.0.0/10`（RFC 6598 CGNAT）**，防止共享公网出口环境下将外部 CGNAT 来源误判为可信局域网。

### 5.2 同端口自适应双协议规范（Mixed-Port：SOCKS5 + HTTP/HTTPS）

所有专属端口（`:10000-19999`）与统一路由端口（`:1080`）均在 TCP `Accept` 后通过 `peekConn`（`bufio.Reader.Peek(1)` 零拷贝首字节嗅探）自动识别客户端代理协议：

```text
客户端 TCP 连接 ──► Peek(1) 首字节嗅探
                    ├── 首字节 == 0x05 ──────────────────────► SOCKS5 协议栈 (RFC 1928 / RFC 1929)
                    └── 首字节为 ASCII 方法字母 (C/G/P/H...) ──► HTTP/HTTPS 代理协议栈 (RFC 7231 / Basic Auth)
                                                                 ├── CONNECT host:port ──► HTTPS / TCP 全双工隧道
                                                                 └── GET/POST http://... ─► 标准 HTTP 代理转发
```

| 特性维度 | SOCKS5 协议分支（首字节 `0x05`） | HTTP / HTTPS 代理分支（首字节 ASCII 方法） |
| :--- | :--- | :--- |
| **标准依据** | RFC 1928（SOCKS Protocol V5）、RFC 1929（Username/Password Auth） | RFC 7231 / RFC 9110（HTTP `CONNECT` 隧道与正向 HTTP 代理） |
| **鉴权交互** | 免密条件命中时协商 `0x00`（No Auth），若客户端主动提供 `0x02` 亦兼容校验；需鉴权时协商 `0x02` 校验账密，未授权返回 `0xFF`（`No Acceptable Methods`）或 `0x01 0x01` | 解析 `Proxy-Authorization: Basic <base64>`；需鉴权但缺失或账密错误时返回标准 `HTTP/1.1 407 Proxy Authentication Required` 及 `Proxy-Authenticate: Basic realm="PhoneManager 4G Proxy"` |
| **建连与转发** | 支持 `CMD=0x01 CONNECT`（`ATYP` 支持 `0x03` 域名、`0x01` IPv4、`0x04` IPv6），远端建流成功后回写 `0x05 0x00 ...` 进入全双工转发 | `CONNECT host:port` 远端建流成功后回写 `HTTP/1.1 200 Connection Established\r\n\r\n` 进入全双工透传；普通 `GET/POST http://host/path` 自动剥离 `Proxy-Authorization`、`Proxy-Connection` 等 Hop-by-Hop 头（防凭据泄露给目标站）并改写请求行转发 |
| **零 DNS 泄漏** | `socks5h://` 携带原始域名经 Smux `0x01 PROXY_TCP` 直传手机端由 4G/5G 蜂窝专属 DNS 解析 | `CONNECT` 与 `http://` 请求中的目标域名**绝不在 Go 服务端本地解析**，100% 原样经 Smux `0x01 PROXY_TCP` 直传手机端由 4G/5G 蜂窝专属 DNS 解析 |
| **访问审计日志** | 记录 `ProxyAccessLog`（`protocol = "socks5"`） | 记录 `ProxyAccessLog`（`CONNECT` 记为 `"https_connect"`，普通请求记为 `"http"`） |

专属端口调用示例：
```bash
# 本机或同局域网免密直连（同一个 :10001 端口同时支持 SOCKS5 与 HTTP/HTTPS 代理）
curl -x "socks5h://192.168.1.100:10001" https://4.ipw.cn
curl -x "http://192.168.1.100:10001" https://4.ipw.cn

# 公网访问（lan_no_auth 默认自动强制校验全局统一账密）
curl -x "socks5h://pmproxy:<统一密码>@proxy.example.com:10001" https://4.ipw.cn
curl -x "http://pmproxy:<统一密码>@proxy.example.com:10001" https://4.ipw.cn
```

### 5.3 四步全链路真端口闭环诊断契约

管理端点 `POST /api/v1/proxy/test/:deviceId`（及并发批量测速 `POST /api/v1/proxy/test-batch`）采用**真实回环端口拨测**替代仅测内部隧道，顺序执行四步诊断并产出 `steps` 明细：

1. **`local_port`（本地专属端口监听与鉴权握手）**：通过 `127.0.0.1:<port>` 携带该端口当前生效凭据执行真实 `SOCKS5` 或 `HTTP CONNECT` 握手，验证端口监听器、协议嗅探与鉴权链路完好；
2. **`tunnel`（PM-Tunnel 反向隧道会话与建流）**：验证目标设备 Smux v2 会话在线并打开 `0x01 PROXY_TCP` 流；
3. **`cellular_exit`（手机 4G/5G 蜂窝出网与公网 IP 竞速）**：经手机 `TRANSPORT_CELLULAR` 网卡并发探测出口公网 IP、运营商与归属地；若失败则将底层应答码精准翻译为结构化诊断原因（`0x02` 手机移动数据未就绪/无蜂窝网络、`0x03` 4G 蜂窝 DNS 解析失败、`0x04` 目标 TCP 连接超时、`0x06` 设备流量已达日/月限额触发 4G 代理熔断保护 `quota_exceeded`）；
4. **`target_url`（服务端 IP 防泄漏比对与自定义目标 URL 校验）**：对比服务端自身公网 IP 缓存计算 `ipIsolated`（确认未泄漏服务器/办公网 IP），并在传入 `targetUrl`（内置私网/回环 SSRF 拦截）时经代理实测目标站点 HTTP 状态码、响应字节与端到端延迟。

### 5.4 高级模式：统一单端口智能路由（默认 `:1080`）

适用于云防火墙仅开放单个代理端口，或分布式爬虫需按用户名后缀动态切换出口手机的高级场景。同样支持 **同端口 SOCKS5 + HTTP/HTTPS 双协议**，强制校验「代理访问账号」账密与账号级 IP 白名单，通过在 `Username` 尾部附加双下划线路由指令动态选择出口手机：

| 用户名格式 | 路由语义 | 适用场景 |
| :--- | :--- | :--- |
| `<user>` | 在该账号授权分组内、在线且 4G 就绪的手机池中轮询挑选 | 常规分布式采集与动态出口池 |
| `<user>__dev-<target>` | 精准锁定指定设备（`<target>` 支持设备 ID、UUID 或 MCMS 资产编号 `SJ-xxxx`） | 绑定固定账号/直播间专用手机 |
| `<user>__grp-<group>` | 在指定设备分组（分组 ID 或分组编码）内动态挑选 | 按业务线/地区机房池分流 |
| `<user>__grp-<group>__sid-<sessionId>` | 在指定分组内基于 `sessionId` 一致性哈希保持粘性会话（TTL 内固定同一台手机，可追加 `__ttl-3600`） | 电商/社媒指纹浏览器固定会话 |

示例（SOCKS5 与 HTTP 代理均可携带相同路由用户名连接 `:1080`）：
```bash
curl -x "socks5h://bizuser__dev-SJ-2026-0001:secret123@proxy.example.com:1080" https://4.ipw.cn
curl -x "http://bizuser__dev-SJ-2026-0001:secret123@proxy.example.com:1080" https://4.ipw.cn
```
> 提示：使用 SOCKS5 协议时请优先选用 `socks5h://`（远端域名解析），与 HTTP 代理一样确保目标域名原样传至手机端通过 4G/5G 蜂窝专属 DNS 解析，防止客户端本地 DNS 泄漏。

---

## 6. 浏览器远程管控 WebSocket 协议

| 通道 | WebSocket 端点 | 认证与权限 | 传输内容 |
| :--- | :--- | :--- | :--- |
| **远程 WebADB / Scrcpy** | `wss://<host>/api/v1/devices/:id/webadb/ws?token=<jwt>&port=5555` | JWT + `device:webadb:remote` + 分组数据范围 | 自适应 `明文 5555 + STLS (TLS 1.3)` 透明脱壳网关：首包 `CNXN` 发往手机 `adbd`，若回包为 `A_STLS (0x534c5453)` 则由服务端自动凭 `<dataDir>/adb/adbkey` 持久化证书完成 TLS 1.3 双向认证并将解密后的明文 ADB 帧桥接至浏览器 `@yume-chan/adb`；若直连 `5555` 失败且存在活跃缓存 `adbdTlsPort` 则自动回退连接 TLS 动态端口 |
| **无障碍 / 高清投屏远程桌面** | `wss://<host>/api/v1/devices/:id/accessibility/ws?token=<jwt>&mode=webp|h264&maxWidth=720&maxFps=30&bitrate=2000000&autoConfirm=true` | JWT + `device:accessibility:control` + 分组数据范围 | 双引擎复用同一 WebSocket：文本 JSON 承载触控/输入法/剪贴板/控件树/`acc_frame`/`acc_state`（首帧含 `imeEnabled`/`imeActive`/`imeAutoSwitch`）/`acc_clipboard`/`acc_input_result`/`proj_state`/`record_status` 及动态模式切换（`proj_session_start/stop`、`acc_session_start/stop`）；二进制帧以首字节区分 H.264 视频包与原始 WebP 帧。WebP 与 H.264 订阅计数完全独立，互不干扰 |

### 6.1 浏览器 WebSocket H.264 二进制封包格式（魔数 `0x48`）

服务端在收到 Agent `0x04 MEDIA_PROJECTION` 帧后，向所有订阅 `h264` 模式的浏览器观察者广播 WebSocket `BinaryMessage`：

```text
+-------------+------------+--------------------+--------------------+
| 0x48 ('H')  | flags (1B) | ptsUs (int64 BE)   | payload (N bytes)  |
+-------------+------------+--------------------+--------------------+
      1B           1B              8B                  N bytes
```

- 首字节为 `0x48`（ASCII `'H'`）时按 H.264 MediaProjection 协议解析（`flags` 含义与 Smux `0x04` 一致：`0x03` 元数据 JSON、`0x01` SPS/PPS、`0x02` IDR、`0x00` Delta）；否则按既有原始 WebP 图片帧解析。
- 新加入的 `h264` 观察者在收到实时帧之前，服务端保证严格按序补发缓存的最新 `0x03` 元数据帧与 `0x01` SPS/PPS 帧，并向手机下发 `proj_request_idr` 触发秒出首帧。
- 若手机端因权限拒绝或超时上报 `proj_state`（含 `fallback: "webp"`），服务端原样透传给观察者且**不强制断开 WebSocket**，浏览器可立即平滑切回 WebP 截屏引擎。

### 6.2 手机端原生后台录屏与归档 REST 接口

**Agent 侧接口**（均校验 `X-Device-UUID` + `X-Device-Secret`）：

| 方法与路径 | 说明 |
| :--- | :--- |
| `POST /api/v1/agent/recordings/upload` | `multipart/form-data`（上限 `60 MiB`），字段：`file`（MP4 二进制）、`recordingUid`、`durationSec`、`width`、`height`、`bitrateKbps`、`sha256`（可选）。服务端校验 ISO BMFF `ftyp` 文件头与可选 SHA-256 后原子落盘至 `{DataDir}/recordings/`，更新任务为 `ready` 并广播 `record_status`；若启用云存储自动上传则后台异步同步至 `<keyPrefix>/recordings/<deviceId>/<fileName>` |
| `POST /api/v1/agent/recordings/status` | JSON 回报录屏进度或失败原因（`{recordingUid, status, durationSec, targetDurationSec, fileSize, width, height, bitrateKbps, error}`），与隧道 `0x03 record_status` 复用同一状态机 |

**管理后台接口**（JWT + RBAC 权限码 + `DataScope` 分组行级隔离）：

| 方法与路径 | 所需权限 | 说明 |
| :--- | :--- | :--- |
| `GET /api/v1/devices/:id/recordings` | `device:list` | 按 `id DESC` 倒序分页查询设备录屏档案（自动收割超时僵尸任务），返回 `{list, total, page, pageSize, activeRecording}` |
| `POST /api/v1/devices/:id/recordings/start` | `device:accessibility:control` 或 `device:command` | 下发 `start_screen_record`（参数 `durationSec`: `5..300` 默认 `60`、`maxWidth`: `360..1080` 默认 `720`、`maxFps`: `15..30` 默认 `24`、`bitrateKbps`: `500..6000` 默认 `2000`、`autoConfirm`: 默认读取热配置 `projection.autoConfirm`、`triggerSource`）；防单机并发双录（冲突返回 `409`） |
| `POST /api/v1/devices/:id/recordings/stop` | `device:accessibility:control` 或 `device:command` | 下发 `stop_screen_record`（可选 `recordingUid`）提前封装并回传 |
| `GET /api/v1/devices/:id/recordings/:recId/stream` | `device:list` | 支持 Header JWT 或 `?token=<jwt>`；已同步 OSS/R2 且未传 `?source=local` 时 `302` 跳转云链接；本地文件经路径穿越防护与 `http.ServeContent` 原生支持 HTTP `Range`（`206 Partial Content`）拖动播放，`?download=1` 返回附件下载 |
| `POST /api/v1/devices/:id/recordings/:recId/sync-cloud` | `device:command` 或 `ota:push` | 手动同步录屏 MP4 至已配置的 OSS/R2/COS/S3 存储桶 |
| `DELETE /api/v1/devices/:id/recordings/:recId` | `device:delete` 或 `device:command` | 删除数据库记录、本地磁盘 `.mp4` 文件及（若开启远端删除）云存储对象 |

**自动清理与热配置基线**：
- 服务端默认保留最近 `7` 天录屏归档（`retention.recordingDays` / `PM_RETENTION_RECORDING_DAYS`），定时清理与单机/全局手动清理均严格执行**先删磁盘 `.mp4` 文件再删数据库记录**，避免磁盘孤儿文件堆积。
- 全局远程热配置新增 `projection.autoConfirm`（`bool`，默认 `"true"`），控制发起投屏或后台录屏 15 秒受控窗口期内是否允许无障碍自动放行系统授权弹窗。

### 6.3 零明文落库快速剪贴板推送 REST 接口

为支持在不打开远程桌面画面的情况下向单台或多台在线手机快捷下发话术/链接，同时严格恪守**零剪贴板明文落库隐私红线**，服务端提供纯内存实时直传端点（均校验 JWT + RBAC `device:command` 或 `device:accessibility:control` + `DataScope` 分组行级隔离）：

| 方法与路径 | 请求体（JSON） | 响应与约束 |
| :--- | :--- | :--- |
| `POST /api/v1/devices/:id/clipboard` | `{"text": "...", "sensitive": false, "autoPaste": false}` | `text` 必填且上限 `64 KiB`（`65536` 字节）；仅支持在线设备，离线返回 `409 Conflict`（不落库暂存）。在线时直接调用 `hub.SendRPC(..., "clipboard_push", ...)` 内存直传并返回 `{"dispatched": true, "deviceId": <id>}` |
| `POST /api/v1/devices/batch/clipboard` | `{"deviceIds": [1, 2], "text": "...", "sensitive": false, "autoPaste": false}` | 逐设备校验分组 `DataScope` 后向有权限的在线设备并发内存直传 `clipboard_push`，返回 `{"requested": n, "dispatched": d, "skippedOffline": o, "skippedForbidden": f}` |

> **零明文落库审计边界**：上述两接口与 WebSocket `acc_cmd` / `acc_clipboard` 全程绕过 `device_commands` 表，仅在 `sys_audit_logs` 中写入脱敏元数据（设备名/计数、`length=<字符数>`、`sensitive`、`autoPaste`），**绝不在任何数据库表中持久化剪贴板正文**。

### 6.4 跨公网 Android 11+ 无线调试配对与自动补权接口

针对 Android 11+ / Xiaomi HyperOS 3.0 无线调试强制要求 SPAKE2+ 配对与 `STLS`（TLS 1.3 双向证书认证）的机制，服务端在 `{DataDir}/adb/` 自动生成并持久化 `RSA-2048` 密钥与 30 年期自签 X.509 客户端证书，通过纯 Go 实现的 BoringSSL `spake25519` + `HKDF-SHA256` + `AES-128-GCM` `PeerInfo` 经 Smux `0x02 LOCAL_ADB` 跨公网完成无线调试配对与后续自动配置（所有接口均强制校验 JWT + `device:webadb:remote` + `DataScope` 分组行级隔离）：

| 方法与路径 | 请求体 / 语义 | 响应结构 |
| :--- | :--- | :--- |
| `POST /api/v1/devices/:id/webadb/pair-session` | `{autoGrantPermissions?, autoSwitchTcpip5555?, openSettings?}`；创建 90 秒二维码配对会话并下发 `start_wireless_adb_pair_watch` | `WirelessAdbPairSession`（含 `sessionId`、`serviceName`、`password`、`qrContent` = `WIFI:T:ADB;S:...;P:...;;`、`status`、`message`、`pairingPort`、`connectPort`、`finalAdbPort`、`securitySettingsBlocked`、`permissionSteps`、`expiresAt`、`updatedAt`） |
| `GET /api/v1/devices/:id/webadb/pair-session/:sessionId` | 轮询配对、自动补权及切 `tcpip:5555` 实时进度（状态机：`waiting_scan` → `pairing` → `granting_permissions` → `switching_tcpip` → `ready` / `failed` / `expired`） | `WirelessAdbPairSession` |
| `DELETE /api/v1/devices/:id/webadb/pair-session/:sessionId` | 取消活跃配对会话并向 Agent 下发 `stop_wireless_adb_pair_watch` | `{"cancelled": true}` |
| `POST /api/v1/devices/:id/webadb/pair-code` | `{pairingPort, pairingCode, connectPort?, autoGrantPermissions?, autoSwitchTcpip5555?}`；使用手机显示的配对端口与 6 位配对码即时配对 | `WirelessAdbPairSession` |
| `POST /api/v1/devices/:id/webadb/auto-setup` | `{port?, grantPermissions?, switchTcpip5555?}`；对已配对（TLS）或 `5555` 设备随时一键重跑运行时/安全设置权限授予、Doze 白名单、`AppOps`、输入法与无障碍服务激活及 `tcpip:5555` 切换 | `{ok, finalAdbPort, adbdMode, securitySettingsBlocked, message, permissionSteps}` |

> **HyperOS 安全设置拦截精准识别**：自动补权阶段逐项检查命令输出是否包含 `SecurityException` / `USB debugging (Security settings)` / `Operation not allowed`，命中时置 `securitySettingsBlocked = true` 并将对应步骤标为 `warning: true, ok: false`（不中断其余步骤与 `tcpip:5555` 切换），方便用户在手机开启「开发者选项 → USB 调试（安全设置）」后点击一键重跑 `/webadb/auto-setup`。

---

## 7. Android Enterprise 零接触开箱扫码配机载荷

后台端点 `POST /api/v1/enrollment-tokens/enterprise-qr` 生成符合 Android Enterprise Managed Provisioning 标准的 JSON 二维码内容：

```json
{
  "android.app.extra.PROVISIONING_DEVICE_ADMIN_COMPONENT_NAME": "com.mcms.phonemanager.agent/.enterprise.EnterpriseAdminReceiver",
  "android.app.extra.PROVISIONING_DEVICE_ADMIN_PACKAGE_DOWNLOAD_LOCATION": "https://pm.example.com/api/v1/agent/apk-download/1",
  "android.app.extra.PROVISIONING_DEVICE_ADMIN_SIGNATURE_CHECKSUM": "<URL-safe Base64 SHA-256 of release cert>",
  "android.app.extra.PROVISIONING_WIFI_SSID": "Corp-Provisioning-WiFi",
  "android.app.extra.PROVISIONING_WIFI_PASSWORD": "********",
  "android.app.extra.PROVISIONING_WIFI_SECURITY_TYPE": "WPA",
  "android.app.extra.PROVISIONING_SKIP_ENCRYPTION": false,
  "android.app.extra.PROVISIONING_LEAVE_ALL_SYSTEM_APPS_ENABLED": true,
  "android.app.extra.PROVISIONING_ADMIN_EXTRAS_BUNDLE": {
    "serverUrl": "https://pm.example.com",
    "enrollmentToken": "pm-enroll-xxxx"
  }
}
```

使用流程：未激活新机（或恢复出厂设置后的手机）在开机欢迎页空白处**连续点击 6 下**，系统自动拉起扫码器，扫描管理后台生成的二维码后将全自动连入 WiFi、下载并校验固定签名 APK、激活 Device Owner 特权、写入服务器地址与注册口令并自动上线。
