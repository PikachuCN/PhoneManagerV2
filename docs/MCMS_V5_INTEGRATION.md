# PhoneManager v2 与 MCMS V5 数字资产系统集成指南

本文档说明 **PhoneManager v2** 与 **MCMS V5**（`J:\Vibe Coding\MCMSV5`）之间双向集成的完整契约、配置开关、资产对账算法，以及**在启用同步开关前需在 MCMS V5 侧按标准三步补齐的 `/api/open/phone` 开放接口实现代码**。

> **架构边界说明**：PhoneManager v2 端已完整实现 MCMS V5 同步引擎与对外开放平台（`/api/open/v1/*`），默认通过配置开关关闭，随时可在管理后台启用；为保持仓库解耦，当前版本未跨仓库修改 `MCMSV5` 源码，运维/开发只需按本文档第 3 节的三步规范合入 MCMS V5 即可一键打通。

---

## 1. 集成拓扑与认证规范

两个系统均遵循统一的 **AccessKey + SecretKey** 开放接口安全模型：

| 方向 | 调用方 | 被调方接口前缀 | 认证请求头 | 核心用途 |
| :--- | :--- | :--- | :--- | :--- |
| **资产台账拉取与回补** | PhoneManager v2 (`internal/mcms`) | MCMS V5 `/api/open/phone/*` | `X-Access-Key` + `X-Secret-Key` | 按 `IMEI` / `IMEI2` / `SN` 自动关联 `SJ-xxxx` 手机资产编号，同步领用人、存放位置、台账状态，并按开关回补硬件参数 |
| **实时状态与代理查询** | MCMS V5 / 企业业务系统 | PhoneManager v2 `/api/open/v1/*` | `X-Access-Key` + `X-Secret-Key` | 查询设备实时在线态、电量、定位、SIM 卡信息及可用 4G/5G SOCKS5 代理池 |

---

## 2. 资产匹配与双向同步规则

PhoneManager 同步引擎（定时任务或后台「立即同步」）从 MCMS V5 分页拉取有效手机台账（`Status >= 0`），按以下优先级与本地 `devices` 表执行幂等对账：

1. **主卡槽 IMEI 精确匹配**：忽略空白与大小写，匹配 `Device.Imei == Phone.Imei`（兼容双卡互换：`Device.Imei == Phone.Imei2`）；
2. **副卡槽 IMEI2 精确匹配**：匹配 `Device.Imei2 == Phone.Imei2` 或 `Device.Imei2 == Phone.Imei`；
3. **序列号 SN 精确匹配**：匹配 `Device.SerialNumber == Phone.SerialNumber`；
4. **已绑定 ID 保底**：若设备已记录 `McmsPhoneId`，直接按 ID 刷新最新台账字段。

**字段映射关系（对照 `MCMSV5.Data.Entities.Phone`）**：

| MCMS V5 `Phone` 字段 | 类型 | 含义 | PhoneManager `Device` 映射字段 | 同步方向 |
| :--- | :--- | :--- | :--- | :--- |
| `Id` | `int` | 资产主键 ID | `McmsPhoneId` | MCMS → PM |
| `Code` | `string` | 唯一手机资产编号（如 `SJ-2026-0001`） | `McmsAssetCode` | MCMS → PM |
| `Name` | `string?` | 资产备注名（如 `直播间1号机`） | 展示 / 可选同步备注名 | MCMS → PM |
| `CustodianEmployeeName` | `string?` | 当前领用/保管人姓名 | `McmsCustodianName` | MCMS → PM |
| `DeviceStatus` | `string` | `in_stock` / `in_use` / `repairing` / `lost` / `retired` | `McmsAssetStatus` | MCMS → PM |
| `Location` | `string?` | 存放位置 | `McmsLocation` | MCMS → PM |
| `Brand` / `Model` / `Storage` | `string?` | 品牌 / 型号 / 存储容量 | 仅当 MCMS 侧为空且开启回补开关时回写 | PM → MCMS（可选） |
| `Imei` / `Imei2` / `SerialNumber` | `string?` | 硬件标识 | 用于关联匹配及空字段回补 | 双向匹配 |

---

## 3. 在 MCMS V5 侧开启 `/api/open/phone` 开放接口（标准三步）

严格遵循 `MCMSV5/.agents/skills/mcmsv5-openapi-guide/SKILL.md` 规范，仅需以下三步即可向 PhoneManager 暴露手机资产开放接口（复用现有 `IPhoneService` 与 `PhoneDto`，无需新增 Service 层，无需手动维护 OpenAPI 文档）：

### 第一步：注册开放接口权限码

编辑 `MCMSV5/backend/MCMSV5.Core/OpenApi/OpenApiPermissionDefs.cs`，在 `All` 数组中追加手机管理权限定义：

```csharp
// ===== 手机资产管理 =====
("openapi:phone:list",   "手机列表", "手机管理", "分页查询手机资产台账（支持关键字/状态/IMEI过滤）"),
("openapi:phone:detail", "手机详情", "手机管理", "查询单台手机资产详情及在机 SIM 卡摘要"),
("openapi:phone:update", "更新手机", "手机管理", "允许外部管理系统回补手机硬件参数（品牌/型号/IMEI/SN/存储）"),
```

### 第二步：新增 `OpenApiPhoneController`

新建文件 `MCMSV5/backend/MCMSV5.Api/Controllers/OpenApi/OpenApiPhoneController.cs`：

> **Checklist 提醒**：
> - 必须标注 `[ApiExplorerSettings(GroupName = "open-api")]` 以自动纳入 `/openapi/open-api.json` 与 `/open-api-docs`；
> - **严禁**添加 `[Authorize]`（`/api/open/*` 由 `OpenApiAuthMiddleware` 统一执行 AccessKey 认证与日志审计）；
> - 每个 Action 必须声明 `[OpenApiPermission("openapi:phone:...")]`。

```csharp
using MCMSV5.Api.Attributes;
using MCMSV5.Api.Models.Responses;
using MCMSV5.Core.Services;
using MCMSV5.Data.Entities;
using Microsoft.AspNetCore.Mvc;

namespace MCMSV5.Api.Controllers.OpenApi;

/// <summary>开放接口 - 手机资产管理（供 PhoneManager 等运维平台对接）</summary>
[ApiController]
[Route("api/open/phone")]
[ApiExplorerSettings(GroupName = "open-api")]
public class OpenApiPhoneController : ControllerBase
{
    private readonly IPhoneService _phoneService;

    public OpenApiPhoneController(IPhoneService phoneService)
    {
        _phoneService = phoneService;
    }

    /// <summary>分页查询手机资产列表</summary>
    /// <param name="page">页码（默认 1）</param>
    /// <param name="pageSize">每页条数（默认 100，最大 200）</param>
    /// <param name="keyword">关键字（支持资产编号 Code / 备注名 / IMEI / IMEI2 / SN）</param>
    /// <param name="deviceStatus">设备状态（in_stock/in_use/repairing/lost/retired）</param>
    /// <param name="custodianEmployeeId">当前使用人员工 ID（0 表示不限）</param>
    [HttpGet]
    [OpenApiPermission("openapi:phone:list")]
    public IActionResult GetList(
        [FromQuery] int page = 1,
        [FromQuery] int pageSize = 100,
        [FromQuery] string? keyword = null,
        [FromQuery] string? deviceStatus = null,
        [FromQuery] int custodianEmployeeId = 0)
    {
        pageSize = Math.Clamp(pageSize, 1, 200);
        // status = 1 仅返回正常未删除台账
        var (list, total) = _phoneService.GetList(keyword, deviceStatus, custodianEmployeeId, 1, page, pageSize);
        var data = list.Select(MapToDto).ToList();
        return Ok(new PagedResponse<PhoneDto>
        {
            Data = data,
            Total = total,
            Page = page,
            PageSize = pageSize,
        });
    }

    /// <summary>按 ID 查询手机资产详情</summary>
    /// <param name="id">手机资产 ID</param>
    [HttpGet("{id:int}")]
    [OpenApiPermission("openapi:phone:detail")]
    public IActionResult GetById(int id)
    {
        var entity = _phoneService.GetById(id);
        if (entity == null || entity.Status < 0)
            return NotFound(ApiResponse.Fail("手机资产不存在", 404));

        return Ok(ApiResponse<PhoneDto>.Ok(MapToDto(entity)));
    }

    /// <summary>回补手机硬件参数（仅更新请求中非空字段）</summary>
    /// <param name="id">手机资产 ID</param>
    [HttpPut("{id:int}")]
    [OpenApiPermission("openapi:phone:update")]
    public IActionResult UpdateHardware(int id, [FromBody] OpenApiUpdatePhoneHardwareRequest request)
    {
        var existing = _phoneService.GetById(id);
        if (existing == null || existing.Status < 0)
            return NotFound(ApiResponse.Fail("手机资产不存在", 404));

        var updated = _phoneService.Update(
            id: id,
            code: null,
            name: null,
            brand: request.Brand ?? existing.Brand,
            model: request.Model ?? existing.Model,
            color: request.Color ?? existing.Color,
            storage: request.Storage ?? existing.Storage,
            imei: request.Imei ?? existing.Imei,
            imei2: request.Imei2 ?? existing.Imei2,
            serialNumber: request.SerialNumber ?? existing.SerialNumber,
            simSlotCount: request.SimSlotCount ?? existing.SimSlotCount,
            purchaseDate: null,
            price: null,
            location: request.Location ?? existing.Location,
            extAttributes: null,
            remark: request.Remark ?? existing.Remark);

        if (updated == null)
            return NotFound(ApiResponse.Fail("更新手机资产失败", 404));

        return Ok(ApiResponse<PhoneDto>.Ok(MapToDto(updated), "更新成功"));
    }

    private static PhoneDto MapToDto(Phone entity) => new()
    {
        Id = entity.Id,
        Code = entity.Code,
        Name = entity.Name,
        Brand = entity.Brand,
        Model = entity.Model,
        Color = entity.Color,
        Storage = entity.Storage,
        Imei = entity.Imei,
        Imei2 = entity.Imei2,
        SerialNumber = entity.SerialNumber,
        SimSlotCount = entity.SimSlotCount,
        PurchaseDate = entity.PurchaseDate > DateTime.MinValue ? entity.PurchaseDate : null,
        Price = entity.Price,
        DeviceStatus = entity.DeviceStatus,
        CustodianEmployeeId = entity.CustodianEmployeeId,
        CustodianEmployeeName = entity.CustodianEmployeeName,
        Location = entity.Location,
        Status = entity.Status,
        CreateTime = entity.CreateTime > DateTime.MinValue ? entity.CreateTime : null,
        UpdateTime = entity.UpdateTime > DateTime.MinValue ? entity.UpdateTime : null,
        Remark = entity.Remark,
        IssueReason = entity.IssueReason,
        IssueOccurredAt = entity.IssueOccurredAt > DateTime.MinValue ? entity.IssueOccurredAt : null,
    };
}

/// <summary>开放接口回补手机硬件信息请求</summary>
public class OpenApiUpdatePhoneHardwareRequest
{
    public string? Brand { get; set; }
    public string? Model { get; set; }
    public string? Color { get; set; }
    public string? Storage { get; set; }
    public string? Imei { get; set; }
    public string? Imei2 { get; set; }
    public string? SerialNumber { get; set; }
    public int? SimSlotCount { get; set; }
    public string? Location { get; set; }
    public string? Remark { get; set; }
}
```

### 第三步：在 MCMS V5 后台签发密钥并在 PhoneManager 启用开关

1. 重新编译并重启 MCMS V5 后端，访问 `{MCMS_URL}/open-api-docs` 确认 `/api/open/phone` 端点已自动生成；
2. 登录 MCMS V5 管理后台进入 **系统管理 → 开放接口密钥（`/system/access-key`）**，新建密钥（如命名为 `PhoneManager-v2 资产同步`），勾选权限：
   - `openapi:phone:list`（必选）
   - `openapi:phone:detail`（推荐）
   - `openapi:phone:update`（仅在需要硬件参数回补时勾选）
3. 复制一次性展示的 `AccessKeyId`（`ak_...`）与 `SecretKey`（`sk_...`）；
4. 登录 **PhoneManager v2** 管理后台，进入 **资产与开放平台 → MCMS V5 资产对接（`/integration/mcms`）**：
   - 填写 **MCMS 服务地址**（如 `https://mcms.example.com`）、`AccessKey` 与 `SecretKey`；
   - 点击 **测试连通性**，确认返回 HTTP 200 与 MCMS 手机资产总数；
   - 开启 **启用自动同步**（可选同步间隔，如 15 分钟）并点击 **立即执行对账同步**。

---

## 4. PhoneManager v2 对外开放接口（`/api/open/v1/*`）

供 MCMS V5 或内部采集/业务平台反向调用，采用相同的 `X-Access-Key` + `X-Secret-Key` 请求头认证（在 PhoneManager 后台 `/integration/openapi` 创建密钥并勾选细粒度权限）：

| 方法与路径 | 所需 OpenAPI 权限 | 说明 |
| :--- | :--- | :--- |
| `GET /api/open/v1/devices` | `openapi:device:list` | 分页查询受管手机实时状态（在线态、4G 就绪、电量、定位、MCMS 资产号、企业模式） |
| `GET /api/open/v1/devices/:id` | `openapi:device:detail` | 查询单台设备实时详情、SIM 卡及最近心跳指标 |
| `GET /api/open/v1/proxies` | `openapi:proxy:list` | 获取当前在线且 4G 就绪的可用 SOCKS5 代理节点与端口清单 |

调用示例：
```bash
curl -H "X-Access-Key: ak_pm_xxxxxxxxxxxxxxxx" \
     -H "X-Secret-Key: sk_pm_xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx" \
     "https://pm.example.com/api/open/v1/devices?online=true&page=1&pageSize=50"
```

---

## 5. 故障排查清单

| 现象 | 常见原因与排查方式 |
| :--- | :--- |
| 测试连通性返回 `401 Unauthorized` | 检查 MCMS 侧 AccessKey 状态是否为启用（`Status=1`）、是否过期、`X-Secret-Key` 是否复制完整 |
| 测试连通性返回 `403 Forbidden` | 检查 MCMS 侧该密钥是否已勾选 `openapi:phone:list` 权限；查看 MCMS 后台「开放接口调用日志」确认拒绝原因 |
| 同步成功但部分设备未关联 `SJ-xxxx` | 检查 MCMS 手机台账中是否录入了 `IMEI`、`IMEI2` 或 `SerialNumber`；未录入时可先用 PhoneManager USB 配机自动采集并在台账补全 |
| 回补硬件参数失败 | 确认 MCMS 密钥已授予 `openapi:phone:update` 权限，且目标记录在 MCMS 中未被逻辑删除 |
