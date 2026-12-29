package store

import (
	"crypto/rand"
	"errors"
	"fmt"
	"math/big"
	"regexp"
	"strings"

	"github.com/phonemanager/phonemanager-server/internal/model"
	"github.com/phonemanager/phonemanager-server/internal/netiputil"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// SetupSeedOptions configures initial superadmin and enrollment token creation during setup.
type SetupSeedOptions struct {
	AdoptExistingUsers bool
	AdminUsername      string
	AdminPassword      string
	AdminDisplayName   string
	AdminEmail         string
	AdminPhone         string
	EnrollmentToken    string
}

var adminUsernameRe = regexp.MustCompile(`^[a-zA-Z0-9_-]{3,32}$`)

// ValidateAdminUsername checks whether a username satisfies 3-32 ASCII letters, digits, '_' or '-'.
func ValidateAdminUsername(username string) bool {
	return adminUsernameRe.MatchString(strings.TrimSpace(username))
}

// GenerateRandomEnrollmentToken creates a strong, human-readable enrollment token like PM-XXXX-XXXX-XXXX.
func GenerateRandomEnrollmentToken() string {
	const alphabet = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"
	maxIdx := big.NewInt(int64(len(alphabet)))
	seg := func(n int) string {
		b := make([]byte, n)
		for i := 0; i < n; i++ {
			v, err := rand.Int(rand.Reader, maxIdx)
			if err != nil {
				b[i] = alphabet[i%len(alphabet)]
				continue
			}
			b[i] = alphabet[v.Int64()]
		}
		return string(b)
	}
	return fmt.Sprintf("PM-%s-%s-%s", seg(4), seg(4), seg(4))
}

// DefaultPermissions returns the full menu/button/API RBAC permission catalog.
func DefaultPermissions() []model.SysPermission {
	return []model.SysPermission{
		// Dashboard
		{Code: "dashboard:view", Name: "查看运营总览", Module: "dashboard", Type: "menu", SortOrder: 10, Description: "访问运营大盘与统计总览"},

		// Devices
		{Code: "device:list", Name: "查看设备列表", Module: "device", Type: "menu", SortOrder: 100, Description: "查看授权分组内的设备列表、详情、定位、应用与日志"},
		{Code: "device:edit", Name: "编辑与分组管理", Module: "device", Type: "button", ParentCode: "device:list", SortOrder: 110, Description: "修改设备备注、分组、标签、合并重复设备、管理分组与注册口令"},
		{Code: "device:delete", Name: "停用与删除设备", Module: "device", Type: "button", ParentCode: "device:list", SortOrder: 120, Description: "停用、恢复或永久删除设备及单机数据清理"},
		{Code: "device:command", Name: "下发设备控制命令", Module: "device", Type: "button", ParentCode: "device:list", SortOrder: 130, Description: "响铃找机、精确定位、刷新公网IP、拉取应用、推送壁纸"},
		{Code: "device:webadb:remote", Name: "远程 WebADB / Scrcpy", Module: "device", Type: "button", ParentCode: "device:list", SortOrder: 140, Description: "通过反向隧道连接设备远程 WebADB / Scrcpy 投屏与 Shell"},
		{Code: "device:accessibility:control", Name: "无障碍远程桌面控制", Module: "device", Type: "button", ParentCode: "device:list", SortOrder: 150, Description: "通过无障碍通道看屏、点击滑动、检视 UI 节点树与恢复无线调试"},
		{Code: "device:enterprise:policy", Name: "企业专机策略管理", Module: "device", Type: "button", ParentCode: "device:list", SortOrder: 160, Description: "配置 Device Owner 防卸载、禁重置、远控锁屏等企业合规策略"},
		{Code: "device:usb:provision", Name: "新机配机与入库", Module: "device", Type: "menu", ParentCode: "device:list", SortOrder: 170, Description: "使用 USB WebADB 配机工作台及企业模式开箱二维码生成器"},

		// Proxy
		{Code: "proxy:view", Name: "查看 4G 代理状态", Module: "proxy", Type: "menu", SortOrder: 200, Description: "查看统一 SOCKS5 入口与单机专属端口池状态"},
		{Code: "proxy:manage", Name: "管理代理端口与账号", Module: "proxy", Type: "button", ParentCode: "proxy:view", SortOrder: 210, Description: "分配/启停专属端口、实测出口 IP、增删改代理账号"},

		// OTA & Remote Config & Wallpaper
		{Code: "ota:view", Name: "查看版本与升级任务", Module: "ota", Type: "menu", SortOrder: 300, Description: "查看 APK 版本库、版本分布看板与升级任务状态"},
		{Code: "ota:push", Name: "上传同步与推送升级", Module: "ota", Type: "button", ParentCode: "ota:view", SortOrder: 310, Description: "上传 APK、同步 GitHub Release、设为生效、灰度推送与批准安装"},
		{Code: "config:manage", Name: "远程配置与壁纸管理", Module: "config", Type: "menu", SortOrder: 320, Description: "管理全局及分组级远程热配置、上传与下发远程壁纸"},

		// Integration
		{Code: "mcms:manage", Name: "MCMS V5 资产对接", Module: "integration", Type: "menu", SortOrder: 400, Description: "配置 MCMS V5 密钥、测试连通性、触发资产对账与查看同步流水"},
		{Code: "openapi:manage", Name: "对外 OpenAPI 密钥管理", Module: "integration", Type: "menu", SortOrder: 410, Description: "签发/吊销对外 AccessKey 与查看 OpenAPI 调用日志"},

		// System & Security
		{Code: "system:settings", Name: "系统参数设置", Module: "system", Type: "menu", SortOrder: 495, Description: "管理站点品牌与接入地址、高德地图密钥、认证安全与历史数据自动保留策略"},
		{Code: "user:manage", Name: "用户账号管理", Module: "system", Type: "menu", SortOrder: 500, Description: "创建/禁用/重置后台用户账号及分配角色"},
		{Code: "role:manage", Name: "角色与数据权限管理", Module: "system", Type: "menu", SortOrder: 510, Description: "定义自定义角色、分配功能权限树与设备分组行级数据范围"},
		{Code: "alert:manage", Name: "告警规则与通知管理", Module: "system", Type: "menu", SortOrder: 520, Description: "配置离线/低电/SIM/代理/流量告警规则与企微/钉钉 Webhook"},
		{Code: "backup:manage", Name: "备份恢复与数据清理", Module: "system", Type: "menu", SortOrder: 530, Description: "机型映射维护、在线备份下载与全局历史数据清理"},
		{Code: "audit:view", Name: "查看操作审计日志", Module: "system", Type: "menu", SortOrder: 540, Description: "查询全平台管理员敏感操作审计流水"},
		{Code: "server:view", Name: "查看服务端运行状态", Module: "system", Type: "menu", SortOrder: 550, Description: "查看服务端版本、Go 运行时内存/协程及隧道吞吐指标"},
	}
}

// DefaultMarketNames mirrors the built-in model -> market name / CPU table from Android System.
func DefaultMarketNames() []model.DeviceMarketName {
	return []model.DeviceMarketName{
		{ModelKey: "RMX3710", MarketName: "Realme GT 2 Pro", CpuMarketName: "骁龙 8 Gen 1", Brand: "Realme"},
		{ModelKey: "RMX3700", MarketName: "Realme GT 2", CpuMarketName: "骁龙 888", Brand: "Realme"},
		{ModelKey: "RMX3851", MarketName: "Realme GT Neo 5", CpuMarketName: "骁龙 8+ Gen 1", Brand: "Realme"},
		{ModelKey: "RMX3571", MarketName: "Realme GT Neo 3", CpuMarketName: "天玑 8100", Brand: "Realme"},
		{ModelKey: "RMX3031", MarketName: "Realme GT Neo 2", CpuMarketName: "骁龙 870", Brand: "Realme"},

		{ModelKey: "SM-G998B", MarketName: "Samsung Galaxy S21 Ultra", CpuMarketName: "Exynos 2100", Brand: "Samsung"},
		{ModelKey: "SM-G998U", MarketName: "Samsung Galaxy S21 Ultra", CpuMarketName: "骁龙 888", Brand: "Samsung"},
		{ModelKey: "SM-S908B", MarketName: "Samsung Galaxy S22 Ultra", CpuMarketName: "Exynos 2200", Brand: "Samsung"},
		{ModelKey: "SM-S908U", MarketName: "Samsung Galaxy S22 Ultra", CpuMarketName: "骁龙 8 Gen 1", Brand: "Samsung"},
		{ModelKey: "SM-S918B", MarketName: "Samsung Galaxy S23 Ultra", CpuMarketName: "骁龙 8 Gen 2", Brand: "Samsung"},
		{ModelKey: "SM-S928B", MarketName: "Samsung Galaxy S24 Ultra", CpuMarketName: "骁龙 8 Gen 3", Brand: "Samsung"},
		{ModelKey: "SM-A125F", MarketName: "Samsung Galaxy A12", CpuMarketName: "Helio P35", Brand: "Samsung"},
		{ModelKey: "SM-A515F", MarketName: "Samsung Galaxy A51", CpuMarketName: "Exynos 9611", Brand: "Samsung"},

		{ModelKey: "Pixel 6", MarketName: "Google Pixel 6", CpuMarketName: "Google Tensor", Brand: "Google"},
		{ModelKey: "Pixel 6 Pro", MarketName: "Google Pixel 6 Pro", CpuMarketName: "Google Tensor", Brand: "Google"},
		{ModelKey: "Pixel 7", MarketName: "Google Pixel 7", CpuMarketName: "Google Tensor G2", Brand: "Google"},
		{ModelKey: "Pixel 7 Pro", MarketName: "Google Pixel 7 Pro", CpuMarketName: "Google Tensor G2", Brand: "Google"},
		{ModelKey: "Pixel 8", MarketName: "Google Pixel 8", CpuMarketName: "Google Tensor G3", Brand: "Google"},
		{ModelKey: "Pixel 8 Pro", MarketName: "Google Pixel 8 Pro", CpuMarketName: "Google Tensor G3", Brand: "Google"},
		{ModelKey: "Pixel 9 Pro", MarketName: "Google Pixel 9 Pro", CpuMarketName: "Google Tensor G4", Brand: "Google"},

		{ModelKey: "V2199A", MarketName: "vivo X80 Pro", CpuMarketName: "骁龙 8 Gen 1", Brand: "vivo"},
		{ModelKey: "V2218A", MarketName: "vivo X90 Pro", CpuMarketName: "天玑 9200", Brand: "vivo"},
		{ModelKey: "V2309A", MarketName: "vivo X100 Pro", CpuMarketName: "天玑 9300", Brand: "vivo"},

		{ModelKey: "PGT110", MarketName: "OPPO Find X6", CpuMarketName: "天玑 9200", Brand: "OPPO"},
		{ModelKey: "PHB110", MarketName: "OPPO Find X6 Pro", CpuMarketName: "骁龙 8 Gen 2", Brand: "OPPO"},
		{ModelKey: "PJA110", MarketName: "OPPO Find X7", CpuMarketName: "天玑 9300", Brand: "OPPO"},

		{ModelKey: "M2102K1AC", MarketName: "小米 11", CpuMarketName: "骁龙 888", Brand: "Xiaomi"},
		{ModelKey: "2201123G", MarketName: "小米 12", CpuMarketName: "骁龙 8 Gen 1", Brand: "Xiaomi"},
		{ModelKey: "2211133C", MarketName: "小米 13", CpuMarketName: "骁龙 8 Gen 2", Brand: "Xiaomi"},
		{ModelKey: "2302CPND9C", MarketName: "小米 13 Pro", CpuMarketName: "骁龙 8 Gen 2", Brand: "Xiaomi"},
		{ModelKey: "23116PN5BC", MarketName: "小米 14", CpuMarketName: "骁龙 8 Gen 3", Brand: "Xiaomi"},
		{ModelKey: "24031PN0DC", MarketName: "小米 14 Ultra", CpuMarketName: "骁龙 8 Gen 3", Brand: "Xiaomi"},
		{ModelKey: "2201122G", MarketName: "小米 12X", CpuMarketName: "骁龙 870", Brand: "Xiaomi"},
		{ModelKey: "M2012K11AG", MarketName: "Redmi K40", CpuMarketName: "骁龙 870", Brand: "Redmi"},
		{ModelKey: "M2102J2SC", MarketName: "Redmi K40 Pro", CpuMarketName: "骁龙 888", Brand: "Redmi"},
	}
}

// DefaultRemoteConfigs returns the initial global (GroupID=0) hot-pushed Agent remote configs.
func DefaultRemoteConfigs() []model.AgentRemoteConfig {
	return []model.AgentRemoteConfig{
		{GroupID: 0, CfgKey: "heartbeat.minIntervalMs", Value: "0", ValueType: "int", Description: "全局心跳间隔下限（毫秒，0 表示由 PowerPolicy 动态决定）"},
		{GroupID: 0, CfgKey: "proxy.networkPolicy", Value: "cellular_strict", ValueType: "string", Description: "默认 4G 代理出网策略：cellular_strict / cellular_preferred / system_default"},
		{GroupID: 0, CfgKey: "logs.level", Value: "info", ValueType: "string", Description: "客户端本地日志显示级别（debug/info/warn/error）"},
		{GroupID: 0, CfgKey: "logs.uploadEnabled", Value: "true", ValueType: "bool", Description: "是否允许日志上报服务端（false 时仅 ERROR 穿透上报）"},
		{GroupID: 0, CfgKey: "logs.uploadLevel.prod", Value: "info", ValueType: "string", Description: "生产模式日志上报最低级别"},
		{GroupID: 0, CfgKey: "feature.preciseLocation", Value: "true", ValueType: "bool", Description: "是否允许服务端下发精确 GPS 定位命令"},
		{GroupID: 0, CfgKey: "location.everyNHeartbeats", Value: "3", ValueType: "int", Description: "每 N 次心跳执行一次粗略定位与基站扫描（1~100）"},
		{GroupID: 0, CfgKey: "net.publicIpApiUrls", Value: netiputil.DefaultAgentPublicIPConfigValue, ValueType: "string", Description: "公网出口 IP 并发竞速纯文本探测 URL 列表（逗号分隔）"},
		{GroupID: 0, CfgKey: "net.publicIpRefreshMinMinutes", Value: "60", ValueType: "int", Description: "自动刷新公网出口 IP 的最小间隔（分钟）"},
		{GroupID: 0, CfgKey: "keepalive.silentAudio", Value: "false", ValueType: "bool", Description: "静音保活兜底开关（旧版兼容键，仅对激进杀后台 ROM 开启）"},
		{GroupID: 0, CfgKey: "keepalive.mode", Value: "smart", ValueType: "string", Description: "息屏保活策略模式：smart（智能息屏防杀）/ aggressive（全天候强力）/ standard（标准省电）"},
		{GroupID: 0, CfgKey: "keepalive.tunnelCellularFailover", Value: "true", ValueType: "bool", Description: "办公 Wi-Fi 息屏休眠断流时是否允许管控隧道自动切换 4G/5G 蜂窝网卡保在线"},
		{GroupID: 0, CfgKey: "server.urls", Value: "", ValueType: "string", Description: "多服务器地址列表（换行或逗号分隔，支持热下发迁移或追加内外网地址）"},
		{GroupID: 0, CfgKey: "server.preferLan", Value: "true", ValueType: "bool", Description: "多服务器模式下是否优先连接内网地址，并在回到公司 Wi-Fi 空闲时自动平滑回切内网"},
		{GroupID: 0, CfgKey: "security.opsPasswordRequired", Value: "false", ValueType: "bool", Description: "是否启用客户端管理员密码（详情页与运维诊断解锁）"},
		{GroupID: 0, CfgKey: "security.opsPasswordHash", Value: "", ValueType: "string", Description: "客户端管理员密码（详情页与运维诊断解锁）加盐 SHA-256 哈希（sha256$<salt>$<hex>，提交明文时服务端自动加盐哈希）"},
		{GroupID: 0, CfgKey: "traffic.dailyQuotaMb", Value: "0", ValueType: "int", Description: "全局/分组默认单机日流量上限（MB，0 表示不限；单机单独设置大于 0 时优先单机）"},
		{GroupID: 0, CfgKey: "traffic.monthlyQuotaMb", Value: "0", ValueType: "int", Description: "全局/分组默认单机月流量上限（MB，0 表示不限；单机单独设置大于 0 时优先单机）"},
		{GroupID: 0, CfgKey: "traffic.autoCircuitBreak", Value: "true", ValueType: "bool", Description: "达到日/月流量上限后是否自动熔断 4G 代理转发与蜂窝 OTA（保留低频管控心跳在线）"},
		{GroupID: 0, CfgKey: "traffic.quotaMetric", Value: "cellular_and_proxy", ValueType: "string", Description: "流量限额计量口径：cellular_and_proxy（蜂窝与代理最大值）/ agent_total（Agent 进程总流量）"},
		{GroupID: 0, CfgKey: "ui.showPublicIp", Value: "true", ValueType: "bool", Description: "客户端首页是否展示 4G 公网出口 IP 及归属地"},
		{GroupID: 0, CfgKey: "ui.showProxyPort", Value: "true", ValueType: "bool", Description: "客户端首页是否展示专属代理端口"},
		{GroupID: 0, CfgKey: "ui.showHardwareIds", Value: "true", ValueType: "bool", Description: "客户端首页是否展示 IMEI / SN / UUID 硬件标识"},
		{GroupID: 0, CfgKey: "ui.lockedScreenConfig", Value: "", ValueType: "json", Description: "Android 客户端未解锁界面展示策略 JSON（支持预设模式、自定义标题与多行动态公告、业务档案分字段开关、可选开放板块与底部解锁按钮显隐；留空沿用默认标准业务档案模式）"},
		{GroupID: 0, CfgKey: "accessibility.maxFps", Value: "5", ValueType: "int", Description: "无障碍远控截屏默认最高帧率（1~15）"},
		{GroupID: 0, CfgKey: "accessibility.webpQuality", Value: "65", ValueType: "int", Description: "无障碍远控 WebP 截屏压缩质量（20~95）"},
		{GroupID: 0, CfgKey: "projection.autoConfirm", Value: "true", ValueType: "bool", Description: "发起原生投屏或后台录屏 15 秒受控窗口期内，是否允许无障碍自动确认系统投屏弹窗"},
		{GroupID: 0, CfgKey: "notification.titleTemplate", Value: "PhoneManager · {mode}", ValueType: "string", Description: "Agent 下拉通知栏第一行标题模板（支持 {deviceName}/{assetCode}/{groupName}/{ownerName}/{wechatAccount}/{phoneNumber}/{remark}/{todayTraffic}/{mode}/{status}/{network}/{publicIp}/{version}）"},
		{GroupID: 0, CfgKey: "notification.bodyTemplate", Value: "{status} · {network}", ValueType: "string", Description: "Agent 下拉通知栏第二行状态文案模板（支持 {ownerName}/{wechatAccount}/{phoneNumber}/{remark}/{todayTraffic} 等变量，空字段自动折叠分隔符）"},
		{GroupID: 0, CfgKey: "notification.subTextTemplate", Value: "", ValueType: "string", Description: "Android 通知卡片顶部可选副标题头标模板（支持动态变量，留空不显示）"},
		{GroupID: 0, CfgKey: "notification.channelName", Value: "PhoneManager 企业托管服务", ValueType: "string", Description: "Android 系统通知渠道显示名称（支持热更新）"},
	}
}

// SeedBase idempotently initializes built-in RBAC permissions, system roles, default device group,
// built-in device market names, and global remote configs.
// It NEVER creates default weak admin credentials or hardcoded enrollment tokens.
func (s *Store) SeedBase() error {
	db := s.DB

	// 1. Permissions catalog (upsert by Code)
	perms := DefaultPermissions()
	for _, p := range perms {
		if err := db.Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "code"}},
			DoUpdates: clause.AssignmentColumns([]string{"name", "module", "type", "parent_code", "sort_order", "description"}),
		}).Create(&p).Error; err != nil {
			return fmt.Errorf("seed permission %s: %w", p.Code, err)
		}
	}

	// 2. Superadmin role
	var superRole model.SysRole
	if err := db.Where("code = ?", "superadmin").First(&superRole).Error; err != nil {
		superRole = model.SysRole{
			Code:        "superadmin",
			Name:        "超级管理员",
			Description: "系统内置最高权限角色，拥有全部分组与全功能权限",
			DataScope:   "all",
			IsSystem:    true,
			Status:      1,
		}
		if err := db.Create(&superRole).Error; err != nil {
			return fmt.Errorf("seed superadmin role: %w", err)
		}
	}
	for _, p := range perms {
		rp := model.SysRolePermission{RoleID: superRole.ID, PermissionCode: p.Code}
		_ = db.Clauses(clause.OnConflict{DoNothing: true}).Create(&rp).Error
	}

	// 3. Built-in operator template role (custom_groups)
	var opRole model.SysRole
	if err := db.Where("code = ?", "operator").First(&opRole).Error; err != nil {
		opRole = model.SysRole{
			Code:        "operator",
			Name:        "分组运维员",
			Description: "默认按指定设备分组隔离的运维人员角色模板",
			DataScope:   "custom_groups",
			IsSystem:    false,
			Status:      1,
		}
		if err := db.Create(&opRole).Error; err == nil {
			for _, code := range []string{"dashboard:view", "device:list", "device:edit", "device:command", "proxy:view", "ota:view"} {
				_ = db.Clauses(clause.OnConflict{DoNothing: true}).Create(&model.SysRolePermission{
					RoleID:         opRole.ID,
					PermissionCode: code,
				}).Error
			}
		}
	}

	// 4. Default device group
	var defGroup model.DeviceGroup
	if err := db.Where("code = ?", "default").First(&defGroup).Error; err != nil {
		defGroup = model.DeviceGroup{
			Code:        "default",
			Name:        "默认分组",
			Description: "新接入设备的默认归属分组",
			Color:       "#1677ff",
			SortOrder:   1,
		}
		if err := db.Create(&defGroup).Error; err != nil {
			return fmt.Errorf("seed default device group: %w", err)
		}
	}

	// 5. Built-in device market names
	for _, mn := range DefaultMarketNames() {
		_ = db.Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "model_key"}},
			DoNothing: true,
		}).Create(&mn).Error
	}

	// 6. Default global remote configs + idempotent upgrade of legacy Stage-1 publicIpApiUrls
	for _, rc := range DefaultRemoteConfigs() {
		_ = db.Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "group_id"}, {Name: "cfg_key"}},
			DoNothing: true,
		}).Create(&rc).Error
	}
	_ = db.Model(&model.AgentRemoteConfig{}).
		Where("group_id = 0 AND cfg_key = ? AND value = ?", "net.publicIpApiUrls", netiputil.LegacyAgentPublicIPConfigValue).
		Updates(map[string]any{
			"value":       netiputil.DefaultAgentPublicIPConfigValue,
			"description": "公网出口 IP 并发竞速纯文本探测 URL 列表（逗号分隔）",
		}).Error

	return nil
}

// SeedInitialSetup performs first-run base seeding plus either adopting existing DB users
// or creating a new custom superadmin account and initial enrollment token.
func (s *Store) SeedInitialSetup(opts SetupSeedOptions) (*model.SysUser, error) {
	if err := s.SeedBase(); err != nil {
		return nil, err
	}

	db := s.DB
	var superRole model.SysRole
	if err := db.Where("code = ?", "superadmin").First(&superRole).Error; err != nil {
		return nil, fmt.Errorf("load superadmin role: %w", err)
	}
	var defGroup model.DeviceGroup
	if err := db.Where("code = ?", "default").First(&defGroup).Error; err != nil {
		return nil, fmt.Errorf("load default device group: %w", err)
	}

	var createdUser *model.SysUser
	if opts.AdoptExistingUsers {
		var activeSuperCount int64
		if err := db.Model(&model.SysUser{}).Where("is_super_admin = ? AND status = 1", true).Count(&activeSuperCount).Error; err != nil {
			return nil, fmt.Errorf("check existing superadmin: %w", err)
		}
		if activeSuperCount == 0 {
			return nil, errors.New("目标数据库中不存在启用状态的超级管理员账号，无法接管已有用户，请选择创建新管理员")
		}
	} else {
		username := strings.TrimSpace(opts.AdminUsername)
		if !ValidateAdminUsername(username) {
			return nil, errors.New("管理员用户名需为 3~32 位字母、数字、下划线或短横线")
		}
		if len(opts.AdminPassword) < 8 {
			return nil, errors.New("管理员密码长度至少 8 位")
		}
		var exists int64
		if err := db.Model(&model.SysUser{}).Where("username = ?", username).Count(&exists).Error; err != nil {
			return nil, fmt.Errorf("check existing username: %w", err)
		}
		if exists > 0 {
			return nil, fmt.Errorf("管理员用户名 %q 已存在，请更换用户名或启用接管已有用户模式", username)
		}

		hash, err := bcrypt.GenerateFromPassword([]byte(opts.AdminPassword), bcrypt.DefaultCost)
		if err != nil {
			return nil, fmt.Errorf("hash admin password: %w", err)
		}
		displayName := strings.TrimSpace(opts.AdminDisplayName)
		if displayName == "" {
			displayName = username
		}
		user := model.SysUser{
			Username:     username,
			PasswordHash: string(hash),
			DisplayName:  displayName,
			Email:        strings.TrimSpace(opts.AdminEmail),
			Phone:        strings.TrimSpace(opts.AdminPhone),
			Status:       1,
			IsSuperAdmin: true,
			Remark:       "初始化向导创建的超级管理员",
		}
		if err := db.Transaction(func(tx *gorm.DB) error {
			if err := tx.Create(&user).Error; err != nil {
				return fmt.Errorf("create superadmin user: %w", err)
			}
			if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&model.SysUserRole{
				UserID: user.ID,
				RoleID: superRole.ID,
			}).Error; err != nil {
				return fmt.Errorf("bind superadmin role: %w", err)
			}
			return nil
		}); err != nil {
			return nil, err
		}
		createdUser = &user
	}

	// Ensure at least one enrollment token exists in DB
	var tokenCount int64
	db.Model(&model.EnrollmentToken{}).Count(&tokenCount)
	if tokenCount == 0 {
		tokVal := strings.TrimSpace(opts.EnrollmentToken)
		if tokVal == "" {
			tokVal = GenerateRandomEnrollmentToken()
		}
		creator := "system"
		if createdUser != nil {
			creator = createdUser.Username
		}
		tok := model.EnrollmentToken{
			Name:      "初始设备接入注册口令",
			Token:     tokVal,
			GroupID:   defGroup.ID,
			MaxUses:   0,
			Enabled:   true,
			Remark:    "首次部署初始化自动生成，可按业务分组细化或停用",
			CreatedBy: creator,
		}
		if err := db.Create(&tok).Error; err != nil {
			return nil, fmt.Errorf("create initial enrollment token: %w", err)
		}
	}

	return createdUser, nil
}

// Seed ensures all built-in base data plus test-friendly default admin (admin/admin123)
// and default enrollment token exist idempotently. Retained for unit/integration tests;
// production startups should use SeedBase() or SeedInitialSetup().
func (s *Store) Seed() error {
	if err := s.SeedBase(); err != nil {
		return err
	}

	db := s.DB
	var superRole model.SysRole
	if err := db.Where("code = ?", "superadmin").First(&superRole).Error; err != nil {
		return fmt.Errorf("load superadmin role: %w", err)
	}
	var defGroup model.DeviceGroup
	if err := db.Where("code = ?", "default").First(&defGroup).Error; err != nil {
		return fmt.Errorf("load default device group: %w", err)
	}

	// Default test admin user (admin / admin123)
	var adminCount int64
	db.Model(&model.SysUser{}).Where("username = ?", "admin").Count(&adminCount)
	if adminCount == 0 {
		hash, err := bcrypt.GenerateFromPassword([]byte("admin123"), bcrypt.DefaultCost)
		if err != nil {
			return fmt.Errorf("hash default admin password: %w", err)
		}
		admin := model.SysUser{
			Username:     "admin",
			PasswordHash: string(hash),
			DisplayName:  "系统管理员",
			Status:       1,
			IsSuperAdmin: true,
			Remark:       "默认超级管理员，请首次登录后尽快修改密码",
		}
		if err := db.Create(&admin).Error; err != nil {
			return fmt.Errorf("seed admin user: %w", err)
		}
		_ = db.Clauses(clause.OnConflict{DoNothing: true}).Create(&model.SysUserRole{
			UserID: admin.ID,
			RoleID: superRole.ID,
		}).Error
	}

	// Default test enrollment token
	var tokenCount int64
	db.Model(&model.EnrollmentToken{}).Count(&tokenCount)
	if tokenCount == 0 {
		tok := model.EnrollmentToken{
			Name:      "默认接入注册口令",
			Token:     "PM-DEFAULT-ENROLL-2026",
			GroupID:   defGroup.ID,
			MaxUses:   0,
			Enabled:   true,
			Remark:    "系统初始化默认注册口令，生产环境建议新建按分组限次口令并停用此项",
			CreatedBy: "system",
		}
		if err := db.Create(&tok).Error; err != nil {
			return fmt.Errorf("seed enrollment token: %w", err)
		}
	}

	return nil
}
