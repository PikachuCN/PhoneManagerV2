package worker

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/phonemanager/phonemanager-server/internal/model"
	"github.com/phonemanager/phonemanager-server/internal/tunnel"
	"gorm.io/gorm"
)

type alertHit struct {
	Level   string
	Message string
}

// AlertEvaluator periodically evaluates AlertRule records against active devices and pushes
// alerts to WeCom, DingTalk, or custom webhooks with per-(rule, device) cooldown protection.
type AlertEvaluator struct {
	db         *gorm.DB
	hub        *tunnel.Hub
	quotaGuard *TrafficQuotaGuard
	httpClient *http.Client
}

func NewAlertEvaluator(db *gorm.DB, hub *tunnel.Hub) *AlertEvaluator {
	return &AlertEvaluator{
		db:         db,
		hub:        hub,
		httpClient: &http.Client{Timeout: 10 * time.Second},
	}
}

// SetQuotaGuard attaches the shared TrafficQuotaGuard for unified daily/monthly quota alert evaluation.
func (a *AlertEvaluator) SetQuotaGuard(g *TrafficQuotaGuard) {
	a.quotaGuard = g
}

// EvaluateAll runs one evaluation cycle across all enabled rules and active devices.
func (a *AlertEvaluator) EvaluateAll(ctx context.Context) {
	var rules []model.AlertRule
	if err := a.db.Where("enabled = ?", true).Find(&rules).Error; err != nil || len(rules) == 0 {
		return
	}

	var devices []model.Device
	if err := a.db.Where("status >= 0").Find(&devices).Error; err != nil || len(devices) == 0 {
		return
	}

	for _, rule := range rules {
		for _, dev := range devices {
			if rule.GroupID > 0 && dev.GroupID != rule.GroupID {
				continue
			}
			hit := a.EvaluateSingle(rule, dev)
			if hit == nil {
				continue
			}
			if a.inCooldown(rule.ID, dev.ID, rule.CooldownMinutes) {
				continue
			}
			a.notifyAndRecord(ctx, rule, dev, hit)
		}
	}
}

// EvaluateSingle evaluates one AlertRule against one Device.
func (a *AlertEvaluator) EvaluateSingle(rule model.AlertRule, dev model.Device) *alertHit {
	devLabel := dev.Name
	if devLabel == "" {
		devLabel = dev.Model
	}
	if devLabel == "" {
		devLabel = dev.DeviceUUID
	}

	switch rule.RuleType {
	case "DeviceOffline":
		if a.hub != nil && a.hub.IsOnline(dev.DeviceUUID) {
			return nil
		}
		threshold := rule.Threshold
		if threshold <= 0 {
			threshold = 15
		}
		if dev.LastHeartbeatAt == nil {
			return nil
		}
		offlineMin := time.Since(*dev.LastHeartbeatAt).Minutes()
		if offlineMin < threshold {
			return nil
		}
		level := "warning"
		if offlineMin >= threshold*3 {
			level = "critical"
		}
		return &alertHit{
			Level:   level,
			Message: fmt.Sprintf("设备 %s 已离线 %.0f 分钟（阈值 %.0f 分钟）", devLabel, offlineMin, threshold),
		}

	case "LowBattery":
		threshold := rule.Threshold
		if threshold <= 0 {
			threshold = 20
		}
		if dev.BatteryLevel <= 0 || float64(dev.BatteryLevel) >= threshold {
			return nil
		}
		level := "warning"
		if dev.BatteryLevel <= 5 {
			level = "critical"
		}
		return &alertHit{
			Level:   level,
			Message: fmt.Sprintf("设备 %s 当前电量 %d%%（阈值 %.0f%%）", devLabel, dev.BatteryLevel, threshold),
		}

	case "SimAbnormal":
		if strings.TrimSpace(dev.SimState) == "" || strings.EqualFold(dev.SimState, "READY") {
			return nil
		}
		return &alertHit{
			Level:   "warning",
			Message: fmt.Sprintf("设备 %s SIM 卡状态异常：%s", devLabel, dev.SimState),
		}

	case "ProxyDown":
		// Device must be online, have an enabled proxy port, yet cellularReady is false
		if a.hub != nil && !a.hub.IsOnline(dev.DeviceUUID) {
			return nil
		}
		var portCfg model.DeviceProxyPort
		if err := a.db.Where("device_id = ? AND enabled = ?", dev.ID, true).First(&portCfg).Error; err != nil {
			return nil
		}
		if dev.CellularReady {
			return nil
		}
		return &alertHit{
			Level:   "critical",
			Message: fmt.Sprintf("设备 %s 已开启专属代理端口 :%d，但 4G/5G 蜂窝代理网卡未就绪", devLabel, portCfg.Port),
		}

	case "TrafficExceeded":
		guard := a.quotaGuard
		if guard == nil {
			guard = NewTrafficQuotaGuard(a.db, nil)
		}
		snap := guard.EvaluateDevice(&dev)
		if snap.DailyQuotaMB <= 0 && snap.MonthlyQuotaMB <= 0 {
			return nil
		}
		threshold := rule.Threshold
		if threshold <= 0 {
			threshold = 80
		}

		var parts []string
		isCritical := false
		if snap.DailyQuotaMB > 0 {
			dailyUsedMB := float64(snap.DailyUsedBytes) / float64(bytesPerMB)
			dailyPct := (dailyUsedMB / float64(snap.DailyQuotaMB)) * 100
			if dailyPct >= threshold {
				parts = append(parts, fmt.Sprintf("今日流量已用 %.1f MB / %d MB (%.1f%%)", dailyUsedMB, snap.DailyQuotaMB, dailyPct))
				if dailyPct >= 100 {
					isCritical = true
				}
			}
		}
		if snap.MonthlyQuotaMB > 0 {
			monthUsedMB := float64(snap.MonthlyUsedBytes) / float64(bytesPerMB)
			monthPct := (monthUsedMB / float64(snap.MonthlyQuotaMB)) * 100
			if monthPct >= threshold {
				parts = append(parts, fmt.Sprintf("本月流量已用 %.1f MB / %d MB (%.1f%%)", monthUsedMB, snap.MonthlyQuotaMB, monthPct))
				if monthPct >= 100 {
					isCritical = true
				}
			}
		}
		if len(parts) == 0 {
			return nil
		}

		level := "warning"
		if isCritical {
			level = "critical"
		}
		msg := fmt.Sprintf("设备 %s %s", devLabel, strings.Join(parts, "；"))
		if snap.QuotaExceeded && snap.AutoCircuitBreak {
			msg += "，已自动暂停 4G 代理保护"
		}
		return &alertHit{
			Level:   level,
			Message: msg,
		}
	}
	return nil
}

func (a *AlertEvaluator) inCooldown(ruleID, deviceID uint, cooldownMinutes int) bool {
	if cooldownMinutes <= 0 {
		cooldownMinutes = 30
	}
	since := time.Now().UTC().Add(-time.Duration(cooldownMinutes) * time.Minute)
	var cnt int64
	a.db.Model(&model.AlertHistory{}).
		Where("rule_id = ? AND device_id = ? AND created_at >= ?", ruleID, deviceID, since).
		Count(&cnt)
	return cnt > 0
}

func (a *AlertEvaluator) notifyAndRecord(ctx context.Context, rule model.AlertRule, dev model.Device, hit *alertHit) {
	status := "skipped"
	notifyErr := ""

	if rule.Channel != "none" && strings.TrimSpace(rule.WebhookURL) != "" {
		if err := a.SendWebhook(ctx, rule.Channel, rule.WebhookURL, rule.WebhookSecret, rule.Name, hit.Level, hit.Message); err != nil {
			status = "failed"
			notifyErr = err.Error()
		} else {
			status = "sent"
		}
	}

	devName := dev.Name
	if devName == "" {
		devName = dev.Model
	}
	_ = a.db.Create(&model.AlertHistory{
		RuleID:       rule.ID,
		RuleName:     rule.Name,
		RuleType:     rule.RuleType,
		DeviceID:     dev.ID,
		DeviceName:   devName,
		GroupID:      dev.GroupID,
		Level:        hit.Level,
		Message:      hit.Message,
		NotifyStatus: status,
		NotifyError:  notifyErr,
		CreatedAt:    time.Now().UTC(),
	}).Error
}

// SendWebhook delivers a formatted alert payload to WeCom, DingTalk (with optional HMAC-SHA256 signing), or Custom Webhook.
func (a *AlertEvaluator) SendWebhook(ctx context.Context, channel, webhookURL, secret, title, level, message string) error {
	targetURL := strings.TrimSpace(webhookURL)
	if targetURL == "" {
		return fmt.Errorf("webhook URL is empty")
	}

	var payload any
	switch strings.ToLower(strings.TrimSpace(channel)) {
	case "wecom":
		content := fmt.Sprintf("**[PhoneManager 告警 - %s]**\n> 规则：%s\n> 详情：%s\n> 时间：%s",
			strings.ToUpper(level), title, message, time.Now().Format("2006-01-02 15:04:05"))
		payload = map[string]any{
			"msgtype": "markdown",
			"markdown": map[string]any{
				"content": content,
			},
		}
	case "dingtalk":
		if strings.TrimSpace(secret) != "" {
			ts := time.Now().UnixMilli()
			strToSign := fmt.Sprintf("%d\n%s", ts, secret)
			mac := hmac.New(sha256.New, []byte(secret))
			mac.Write([]byte(strToSign))
			sign := url.QueryEscape(base64.StdEncoding.EncodeToString(mac.Sum(nil)))
			sep := "&"
			if !strings.Contains(targetURL, "?") {
				sep = "?"
			}
			targetURL = fmt.Sprintf("%s%stimestamp=%d&sign=%s", targetURL, sep, ts, sign)
		}
		payload = map[string]any{
			"msgtype": "markdown",
			"markdown": map[string]any{
				"title": fmt.Sprintf("[PhoneManager] %s", title),
				"text": fmt.Sprintf("### [PhoneManager 告警 - %s]\n- 规则：%s\n- 详情：%s\n- 时间：%s",
					strings.ToUpper(level), title, message, time.Now().Format("2006-01-02 15:04:05")),
			},
		}
	default:
		payload = map[string]any{
			"source":    "PhoneManager-v2",
			"title":     title,
			"level":     level,
			"message":   message,
			"timestamp": time.Now().UTC().Format(time.RFC3339),
		}
	}

	raw, _ := json.Marshal(payload)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, targetURL, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if strings.ToLower(strings.TrimSpace(channel)) == "webhook" && secret != "" {
		req.Header.Set("X-Webhook-Secret", secret)
	}

	resp, err := a.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("webhook HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	return nil
}
