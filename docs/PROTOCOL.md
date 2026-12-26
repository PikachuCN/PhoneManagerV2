# PhoneManager v2 通信协议与安全架构规范（PM-Tunnel v2）

本文档定义了 **PhoneManager v2** 服务端（Go）与原生 Android Agent（Kotlin）以及 Web 管理后台之间的完整通信协议，包含设备首次接入认证（一机一密）、自研多路复用反向隧道（Smux v2）、双模 4G/5G SOCKS5 代理路由、远程 WebADB 桥接、按需无障碍远程桌面协议及 Android Enterprise 零接触开箱配机规范。

---

## 1. 总体通信拓扑

```text
管理员浏览器 ──(HTTPS/WSS)──► Go 一体化服务端 (:5000) ◄══(WSS /api/v1/agent/tunnel + Smux v2)══► Android Agent
业务代理端   ──(SOCKS5)─────► Go SOCKS5 引擎 (:1080 / :10000-19999)                                 ├── Stream 0x01 PROXY_TCP ──► 4G/5G Cellular SocketChannel
外部系统/MCMS ──(OpenAPI)───► Go /api/open/v1/*                                                     ├── Stream 0x02 LOCAL_ADB ──► 127.0.0.1:5555 (adbd)
                                                                                                     └── Stream 0x03 CONTROL   ──► 心跳 / 指令 / 日志 / 无障碍远控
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
      "groupId": 1,
      "serverTime": 1735195746000,
      "tunnelPath": "/api/v1/agent/tunnel",
      "heartbeatIntervalMs": 30000
    }
  }
  ```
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

### 4.1 `0x01` — `PROXY_TCP`（4G/5G SOCKS5 代理转发流，Server -> Agent）

1. **建流请求头（Server -> Agent）**：
   ```text
   +------+-----------+---------+------------------+---------------+
   | 0x01 | netPolicy | hostLen | host (UTF-8)     | port (BE u16) |
   +------+-----------+---------+------------------+---------------+
     1B       1B          1B        hostLen bytes         2B
   ```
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
   - `0x05`（`ReplyErrInvalid`）：请求头格式非法或目标地址无效。

### 4.2 `0x02` — `LOCAL_ADB`（本机 ADB 桥接流，Server -> Agent）

1. **建流请求头（Server -> Agent）**：
   ```text
   +------+---------------+
   | 0x02 | port (BE u16) |
   +------+---------------+
     1B          2B
   ```
   - `port` 通常为 `5555`（`adb tcpip 5555`）或 Android 11+ 动态无线调试端口。
2. **建连应答（Agent -> Server，1 字节）**：
   - `0x00`：Agent 连接 `127.0.0.1:<port>` 成功，随后原始全双工透传 ADB 协议帧至 `/api/v1/devices/:id/webadb/ws`；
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
| `heartbeat` | Agent -> Server | 周期遥测（携带递增 `heartbeatSeq` 幂等序号、电量、温度、信号、SIM 卡状态、蜂窝就绪状态、流量增量、应用指纹哈希 `appListHash`、安全合规项、ADB 端口、企业模式状态、待装 APK 进度） |
| `heartbeat_ack` | Server -> Agent | 心跳确认（`serverTime`、`heartbeatIntervalMs`、`requestAppList`、`remoteConfig`、`pendingCommands`、`enterprisePolicy`） |
| `command` | Server -> Agent | 即时远程指令下发（`{commandId, commandType, payload}`：响铃、定位、刷新 IP、拉取应用、OTA 升级、壁纸、企业策略、远程锁屏、开启无线调试页等） |
| `command_ack` | Agent -> Server | 指令执行回执（`{commandId, success, message, data}`） |
| `logs` | Agent -> Server | 客户端 `RingLogBuffer` 批量去重日志上报（`{sentAtMs, entries:[{level,tag,message,logTimeMs}]}`，含 ERROR 滑窗保底） |
| `acc_session_start` | Server -> Agent | 首个管理员打开无障碍远控面板时下发（`{fps, quality, maxWidth}`），唤醒按需截屏流与操控通道 |
| `acc_session_stop` | Server -> Agent | 所有管理员离开远控面板时下发（`{}`），停止截屏并恢复 `eventTypes = 0` 静默态 |
| `acc_cmd` | Server -> Agent | 无障碍操控动作（`{action, x, y, x2, y2, durationMs, text, globalAction, nodeId, fps, quality, maxWidth}`） |
| `acc_frame` | Agent -> Server | Android 11+ `takeScreenshot` 缩放编码后的 WebP 屏幕帧（`{format:"webp", width, height, data:"<b64>", ts}`） |
| `acc_tree` | Agent -> Server | 精简 UI 节点树快照 JSON（`{width, height, nodes:[...]}`） |
| `acc_state` | Agent -> Server | 无障碍服务状态反馈（`{enabled, streaming, adbdPort, message}`） |
| `snapshot_result` | Agent -> Server | 响应 `capture_snapshot` 指令回传的单帧轻量设备墙缩略图（`{format:"webp", width, height, data:"<b64>", ts, error?}`，无需维持连续远控流） |

---

## 5. 双模 4G/5G SOCKS5 代理路由规范（RFC 1928 / 1929）

### 5.1 模式一：统一智能路由端口（默认 `:1080`）

支持标准用户名/密码鉴权（RFC 1929）及按账号配置的来源 IP 白名单。通过在 `Username` 尾部附加路由指令动态选择出口手机：

| 用户名格式 | 路由语义 | 适用场景 |
| :--- | :--- | :--- |
| `<user>` | 在该账号授权分组内、在线且 4G 就绪的手机池中轮询挑选 | 常规分布式采集与动态出口池 |
| `<user>__dev-<target>` | 精准锁定指定设备（`<target>` 支持设备 ID、UUID 或 MCMS 资产编号 `SJ-xxxx`） | 绑定固定账号/直播间专用手机 |
| `<user>__grp-<group>` | 在指定设备分组（分组 ID 或分组编码）内动态挑选 | 按业务线/地区机房池分流 |
| `<user>__grp-<group>__sid-<sessionId>` | 在指定分组内基于 `sessionId` 一致性哈希保持粘性会话（TTL 内固定同一台手机） | 电商/社媒指纹浏览器固定会话 |

示例：
```bash
curl -x "socks5h://bizuser__dev-SJ-2026-0001:secret123@proxy.example.com:1080" https://4.ipw.cn
```
> 提示：务必使用 `socks5h://`（远端域名解析），确保域名由 Go 服务端传给手机端并通过 4G/5G 蜂窝专属 DNS 解析，防止本地 DNS 泄漏。

### 5.2 模式二：单机专属独立端口池（默认 `10000-19999`）

管理员可在后台为任意手机分配专属端口（例如 `:10008`），支持独立配置账密或放行可信内网 IP 白名单免密访问。Go 服务端在进程内动态管理监听器并实时统计上下行代理流量。

---

## 6. 浏览器远程管控 WebSocket 协议

| 通道 | WebSocket 端点 | 认证与权限 | 传输内容 |
| :--- | :--- | :--- | :--- |
| **远程 WebADB / Scrcpy** | `wss://<host>/api/v1/devices/:id/webadb/ws?token=<jwt>&port=5555` | JWT + `device:webadb:remote` + 分组数据范围 | 原始二进制 ADB 帧，直通手机 `LOCAL_ADB` 流，浏览器 `@yume-chan/adb` 直接完成密钥握手、60fps Scrcpy 投屏与 Shell |
| **无障碍远程桌面** | `wss://<host>/api/v1/devices/:id/accessibility/ws?token=<jwt>` | JWT + `device:accessibility:control` + 分组数据范围 | JSON 控制消息与 WebP 画面帧；首名管理员进入时自动触发 `acc_session_start`，全部退出时立即发送 `acc_session_stop` 恢复 0 开销静默 |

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
