package worker_test

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/phonemanager/phonemanager-server/internal/config"
	"github.com/phonemanager/phonemanager-server/internal/model"
	"github.com/phonemanager/phonemanager-server/internal/store"
	"github.com/phonemanager/phonemanager-server/internal/tunnel"
	"github.com/phonemanager/phonemanager-server/internal/worker"
)

const testMB int64 = 1024 * 1024

func TestTrafficQuotaGuardDailyMonthlyMetricsAndBypass(t *testing.T) {
	st, err := store.Open(config.DatabaseConfig{
		Driver: "sqlite",
		DSN:    filepath.Join(t.TempDir(), "quota.db"),
	})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer st.Close()
	if err := st.Seed(); err != nil {
		t.Fatalf("seed: %v", err)
	}

	grp := model.DeviceGroup{Code: "sales", Name: "销售组"}
	st.DB.Create(&grp)

	// Group remote config: daily=10MB, monthly=50MB, autoCircuitBreak=true, metric=cellular_and_proxy
	st.DB.Create(&model.AgentRemoteConfig{GroupID: grp.ID, CfgKey: "traffic.dailyQuotaMb", Value: "10", ValueType: "int"})
	st.DB.Create(&model.AgentRemoteConfig{GroupID: grp.ID, CfgKey: "traffic.monthlyQuotaMb", Value: "50", ValueType: "int"})
	st.DB.Create(&model.AgentRemoteConfig{GroupID: grp.ID, CfgKey: "traffic.autoCircuitBreak", Value: "true", ValueType: "bool"})
	st.DB.Create(&model.AgentRemoteConfig{GroupID: grp.ID, CfgKey: "traffic.quotaMetric", Value: "cellular_and_proxy", ValueType: "string"})

	dev := model.Device{
		DeviceUUID: "quota-dev-1",
		Name:       "配额测试机",
		GroupID:    grp.ID,
		Status:     1,
	}
	st.DB.Create(&dev)

	cfgCache := worker.NewRemoteConfigCache(st.DB)
	guard := worker.NewTrafficQuotaGuard(st.DB, cfgCache)

	baseDay := time.Date(2026, 12, 15, 14, 0, 0, 0, time.Local)
	currentNow := baseDay
	guard.SetNowFunc(func() time.Time { return currentNow })

	// Earlier day in the same month: 45 MB proxy traffic
	st.DB.Create(&model.DeviceTrafficDaily{
		DeviceID:           dev.ID,
		Date:               "2026-12-10",
		ProxyTxBytes:       20 * testMB,
		ProxyRxBytes:       25 * testMB,
		AgentTxBytes:       5 * testMB,
		AgentRxBytes:       5 * testMB,
		AgentCellularBytes: 45 * testMB,
	})
	// Today: 4 MB proxy traffic (total month = 49 MB < 50 MB, today = 4 MB < 10 MB)
	st.DB.Create(&model.DeviceTrafficDaily{
		DeviceID:           dev.ID,
		Date:               "2026-12-15",
		ProxyTxBytes:       2 * testMB,
		ProxyRxBytes:       2 * testMB,
		AgentTxBytes:       1 * testMB,
		AgentRxBytes:       1 * testMB,
		AgentCellularBytes: 3 * testMB,
	})

	snap := guard.EvaluateDevice(&dev)
	if snap.DailyQuotaMB != 10 || snap.MonthlyQuotaMB != 50 {
		t.Fatalf("expected group quotas 10/50 MB, got %d/%d", snap.DailyQuotaMB, snap.MonthlyQuotaMB)
	}
	if snap.TodayCellularBytes != 4*testMB {
		t.Fatalf("expected todayCellularBytes = max(3MB, 4MB) = 4MB, got %d", snap.TodayCellularBytes)
	}
	if snap.QuotaExceeded {
		t.Fatalf("expected not exceeded at 4/10 daily and 49/50 monthly, got %+v", snap)
	}
	if blocked, _ := guard.IsBlocked(dev.ID); blocked {
		t.Fatalf("expected IsBlocked=false before exceeding quota")
	}

	// Real-time proxy traffic increment of 2 MB pushes month to 51 MB >= 50 MB -> immediately blocked!
	guard.RecordProxyTraffic(dev.ID, 1*testMB, 1*testMB)
	if blocked, reason := guard.IsBlocked(dev.ID); !blocked || !strings.Contains(reason, "本月流量已达上限") {
		t.Fatalf("expected monthly block after RecordProxyTraffic, got blocked=%v reason=%q", blocked, reason)
	}

	// Persist same 2 MB to DB and test single-device daily override (5 MB)
	st.DB.Model(&model.DeviceTrafficDaily{}).Where("device_id = ? AND date = ?", dev.ID, "2026-12-15").Updates(map[string]any{
		"proxy_tx_bytes": 3 * testMB,
		"proxy_rx_bytes": 3 * testMB,
	})
	st.DB.Model(&model.Device{}).Where("id = ?", dev.ID).Updates(map[string]any{
		"daily_quota_mb":   5,
		"monthly_quota_mb": 100,
	})
	guard.InvalidateDevice(dev.ID)
	st.DB.First(&dev, dev.ID)

	snap = guard.EvaluateDevice(&dev)
	if snap.DailyQuotaMB != 5 || snap.MonthlyQuotaMB != 100 {
		t.Fatalf("expected single-device overrides 5/100 MB, got %d/%d", snap.DailyQuotaMB, snap.MonthlyQuotaMB)
	}
	if !snap.QuotaExceeded || !strings.Contains(snap.QuotaReason, "今日流量已达上限") {
		t.Fatalf("expected daily quota exceeded (6/5 MB), got %+v", snap)
	}

	// Bypass for today ("2026-12-15") exempts circuit break
	st.DB.Model(&model.Device{}).Where("id = ?", dev.ID).Update("quota_bypass_period", "2026-12-15")
	guard.InvalidateDevice(dev.ID)
	if blocked, _ := guard.IsBlocked(dev.ID); blocked {
		t.Fatalf("expected today bypass to exempt blocking")
	}

	// Switch quotaMetric to agent_total (today agent = 2 MB < 5 MB) without bypass -> unblocked
	st.DB.Model(&model.Device{}).Where("id = ?", dev.ID).Update("quota_bypass_period", "")
	st.DB.Model(&model.AgentRemoteConfig{}).Where("group_id = ? AND cfg_key = ?", grp.ID, "traffic.quotaMetric").Update("value", "agent_total")
	cfgCache.Invalidate()
	guard.InvalidateAll()
	if blocked, _ := guard.IsBlocked(dev.ID); blocked {
		t.Fatalf("expected agent_total (2MB < 5MB) not blocked")
	}

	// Bump agent traffic to 6 MB -> blocked under agent_total
	st.DB.Model(&model.DeviceTrafficDaily{}).Where("device_id = ? AND date = ?", dev.ID, "2026-12-15").Updates(map[string]any{
		"agent_tx_bytes": 3 * testMB,
		"agent_rx_bytes": 3 * testMB,
	})
	guard.InvalidateDevice(dev.ID)
	if blocked, _ := guard.IsBlocked(dev.ID); !blocked {
		t.Fatalf("expected agent_total (6MB >= 5MB) to be blocked")
	}

	// Month bypass ("2026-12") exempts current month, then advancing clock to next month resumes blocking
	st.DB.Model(&model.Device{}).Where("id = ?", dev.ID).Update("quota_bypass_period", "2026-12")
	guard.InvalidateDevice(dev.ID)
	if blocked, _ := guard.IsBlocked(dev.ID); blocked {
		t.Fatalf("expected month bypass 2026-12 to exempt blocking")
	}

	// Disable autoCircuitBreak: QuotaExceeded stays true, but IsBlocked returns false
	st.DB.Model(&model.Device{}).Where("id = ?", dev.ID).Update("quota_bypass_period", "")
	st.DB.Model(&model.AgentRemoteConfig{}).Where("group_id = ? AND cfg_key = ?", grp.ID, "traffic.autoCircuitBreak").Update("value", "false")
	cfgCache.Invalidate()
	guard.InvalidateAll()
	st.DB.First(&dev, dev.ID)
	snapNoCB := guard.EvaluateDevice(&dev)
	if !snapNoCB.QuotaExceeded || snapNoCB.AutoCircuitBreak {
		t.Fatalf("expected QuotaExceeded=true and AutoCircuitBreak=false, got %+v", snapNoCB)
	}
	if blocked, _ := guard.IsBlocked(dev.ID); blocked {
		t.Fatalf("expected IsBlocked=false when autoCircuitBreak=false")
	}

	// Re-enable autoCircuitBreak and advance clock across midnight -> new day resets daily usage
	st.DB.Model(&model.AgentRemoteConfig{}).Where("group_id = ? AND cfg_key = ?", grp.ID, "traffic.autoCircuitBreak").Update("value", "true")
	cfgCache.Invalidate()
	currentNow = time.Date(2026, 12, 16, 0, 5, 0, 0, time.Local)
	if blocked, _ := guard.IsBlocked(dev.ID); blocked {
		t.Fatalf("expected daily quota to reset cleanly after midnight")
	}
}

func TestHeartbeatProfileTrafficDeltasAndRealtimeQuotaRefresh(t *testing.T) {
	st, err := store.Open(config.DatabaseConfig{
		Driver: "sqlite",
		DSN:    filepath.Join(t.TempDir(), "hb_profile.db"),
	})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer st.Close()
	_ = st.Seed()

	grp := model.DeviceGroup{Code: "ops", Name: "运营一组"}
	st.DB.Create(&grp)

	dev := model.Device{
		DeviceUUID:        "u-prof-1",
		Name:              "华东1号机",
		MarketName:        "小米 14",
		McmsAssetCode:     "MCMS-999",
		McmsCustodianName: "李四",
		WechatAccount:     "wx_east_01",
		PhoneNumber:       "13900139000",
		Remark:            "主力号",
		CustomFields:      `[{"label":"抖音号","value":"dy_east_01"},{"label":"工位","value":"A-12"}]`,
		GroupID:           grp.ID,
		DailyQuotaMB:      5,
		MonthlyQuotaMB:    100,
		PublicIPLocation:  "广东深圳",
		PublicIPIsp:       "中国移动",
		Status:            1,
	}
	st.DB.Create(&dev)
	st.DB.Create(&model.DeviceProxyPort{
		DeviceID: dev.ID,
		Port:     10088,
		Enabled:  true,
	})

	cfgCache := worker.NewRemoteConfigCache(st.DB)
	quotaGuard := worker.NewTrafficQuotaGuard(st.DB, cfgCache)
	proc := worker.NewHeartbeatProcessor(st.DB, nil, cfgCache, nil, nil, "")
	proc.SetQuotaGuard(quotaGuard)

	// Warm cache before heartbeat (unblocked)
	if blocked, _ := quotaGuard.IsBlocked(dev.ID); blocked {
		t.Fatalf("expected unblocked initially")
	}

	sess := &tunnel.AgentSession{DeviceID: dev.ID, DeviceUUID: dev.DeviceUUID}
	hbRaw, _ := json.Marshal(worker.HeartbeatPayload{
		HeartbeatSeq:            1,
		BatteryLevel:            85,
		CellularReady:           true,
		AgentTxDelta:            3 * testMB,
		AgentRxDelta:            4 * testMB,
		AgentCellularBytesDelta: 6 * testMB,
		ProxyTxDelta:            2 * testMB,
		ProxyRxDelta:            3 * testMB,
	})

	ack, err := proc.ProcessHeartbeat(sess, hbRaw)
	if err != nil {
		t.Fatalf("ProcessHeartbeat failed: %v", err)
	}

	// Verify DeviceTrafficDaily persisted new agent columns
	var daily model.DeviceTrafficDaily
	if err := st.DB.Where("device_id = ?", dev.ID).First(&daily).Error; err != nil {
		t.Fatalf("daily row missing: %v", err)
	}
	if daily.AgentTxBytes != 3*testMB || daily.AgentRxBytes != 4*testMB || daily.AgentCellularBytes != 6*testMB {
		t.Fatalf("unexpected persisted agent traffic: %+v", daily)
	}

	// Verify heartbeat_ack includes complete DeviceProfile (with MCMS fallback) & TrafficQuota
	if ack.DeviceProfile == nil {
		t.Fatalf("expected deviceProfile in heartbeat_ack")
	}
	p := ack.DeviceProfile
	if p.DeviceID != dev.ID || p.DeviceName != "华东1号机" || p.MarketName != "小米 14" ||
		p.AssetCode != "MCMS-999" || p.GroupName != "运营一组" || p.OwnerName != "李四" ||
		p.WechatAccount != "wx_east_01" || p.PhoneNumber != "13900139000" || p.Remark != "主力号" ||
		p.ProxyPort != 10088 || !p.ProxyPortEnabled || p.PublicIPLocation != "广东深圳" || p.PublicIPIsp != "中国移动" ||
		len(p.CustomFields) != 2 || p.CustomFields[0].Label != "抖音号" || p.CustomFields[0].Value != "dy_east_01" {
		t.Fatalf("unexpected deviceProfile: %+v", p)
	}

	if ack.TrafficQuota == nil {
		t.Fatalf("expected trafficQuota in heartbeat_ack")
	}
	q := ack.TrafficQuota
	if q.TodayAgentBytes != 7*testMB || q.TodayProxyBytes != 5*testMB || q.TodayCellularBytes != 6*testMB ||
		q.DailyQuotaMB != 5 || q.MonthlyQuotaMB != 100 || !q.AutoCircuitBreak || !q.QuotaExceeded {
		t.Fatalf("unexpected trafficQuota: %+v", q)
	}

	// Verify QuotaGuard was refreshed immediately inside applyTrafficDelta
	if blocked, reason := quotaGuard.IsBlocked(dev.ID); !blocked || !strings.Contains(reason, "今日流量已达上限") {
		t.Fatalf("expected QuotaGuard immediately blocked after heartbeat, got blocked=%v reason=%q", blocked, reason)
	}
}

func TestAlertEvaluatorTrafficExceededDailyAndMonthly(t *testing.T) {
	st, err := store.Open(config.DatabaseConfig{
		Driver: "sqlite",
		DSN:    filepath.Join(t.TempDir(), "alerts_quota.db"),
	})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer st.Close()
	_ = st.Seed()

	dev := model.Device{
		DeviceUUID:     "dev-quota-alert",
		Name:           "流量告警机",
		Status:         1,
		DailyQuotaMB:   10,
		MonthlyQuotaMB: 100,
	}
	st.DB.Create(&dev)

	today := time.Now().Format("2006-01-02")
	st.DB.Create(&model.DeviceTrafficDaily{
		DeviceID:           dev.ID,
		Date:               today,
		ProxyTxBytes:       5 * testMB,
		ProxyRxBytes:       6 * testMB, // 11 MB > 10 MB daily quota
		AgentCellularBytes: 11 * testMB,
	})

	cfgCache := worker.NewRemoteConfigCache(st.DB)
	quotaGuard := worker.NewTrafficQuotaGuard(st.DB, cfgCache)
	eval := worker.NewAlertEvaluator(st.DB, tunnel.NewHub())
	eval.SetQuotaGuard(quotaGuard)

	rule := model.AlertRule{
		Name:      "流量超限告警",
		RuleType:  "TrafficExceeded",
		Threshold: 80,
		Enabled:   true,
	}

	hit := eval.EvaluateSingle(rule, dev)
	if hit == nil {
		t.Fatalf("expected TrafficExceeded alert hit for daily breach")
	}
	if hit.Level != "critical" {
		t.Fatalf("expected critical level at 110%%, got %q", hit.Level)
	}
	if !strings.Contains(hit.Message, "今日流量已用") || !strings.Contains(hit.Message, "已自动暂停 4G 代理保护") {
		t.Fatalf("expected daily usage and circuit-break notice in alert message, got %q", hit.Message)
	}

	// If autoCircuitBreak is disabled, alert still triggers but must not claim 4G proxy is paused
	st.DB.Model(&model.AgentRemoteConfig{}).Where("group_id = 0 AND cfg_key = ?", "traffic.autoCircuitBreak").Update("value", "false")
	cfgCache.Invalidate()
	quotaGuard.InvalidateAll()
	hitNoCB := eval.EvaluateSingle(rule, dev)
	if hitNoCB == nil || strings.Contains(hitNoCB.Message, "已自动暂停 4G 代理保护") {
		t.Fatalf("expected alert without circuit-break text when autoCircuitBreak=false, got %+v", hitNoCB)
	}
}
