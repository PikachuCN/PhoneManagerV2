package worker_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/phonemanager/phonemanager-server/internal/config"
	"github.com/phonemanager/phonemanager-server/internal/model"
	"github.com/phonemanager/phonemanager-server/internal/store"
	"github.com/phonemanager/phonemanager-server/internal/tunnel"
	"github.com/phonemanager/phonemanager-server/internal/worker"
)

func TestHeartbeatSeqGuardIdempotency(t *testing.T) {
	g := worker.NewHeartbeatSeqGuard()

	// Legacy seq=0 always passes
	if !g.ShouldApply(1, 0) || !g.ShouldApply(1, 0) {
		t.Fatalf("expected seq=0 always allowed")
	}

	// Monotonic sequence
	if !g.ShouldApply(1, 10) {
		t.Fatalf("seq=10 should apply")
	}
	if g.ShouldApply(1, 10) {
		t.Fatalf("duplicate seq=10 must be rejected")
	}
	if g.ShouldApply(1, 9) {
		t.Fatalf("slightly older seq=9 must be rejected")
	}
	if !g.ShouldApply(1, 35) {
		t.Fatalf("seq=35 should apply")
	}

	// Young device reinstall reset (last=35 -> seq=1: seq<=50 && last-seq>=20)
	if !g.ShouldApply(1, 1) {
		t.Fatalf("reinstall reset seq=1 after last=35 should apply")
	}
	if g.ShouldApply(1, 1) {
		t.Fatalf("duplicate seq=1 after reset must be rejected")
	}

	// Large drop reinstall reset (last=2500 -> seq=100)
	if !g.ShouldApply(2, 2500) {
		t.Fatalf("seq=2500 should apply")
	}
	if !g.ShouldApply(2, 100) {
		t.Fatalf("large drop reset seq=100 after last=2500 should apply")
	}
}

func TestHeartbeatProcessorTrafficDedupAndAppDiff(t *testing.T) {
	st, err := store.Open(config.DatabaseConfig{
		Driver: "sqlite",
		DSN:    filepath.Join(t.TempDir(), "hb.db"),
	})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer st.Close()
	_ = st.Seed()

	grp := model.DeviceGroup{Code: "g1", Name: "G1"}
	st.DB.Create(&grp)
	st.DB.Create(&model.AgentRemoteConfig{GroupID: grp.ID, CfgKey: "logs.level", Value: "debug", ValueType: "string"})

	dev := model.Device{DeviceUUID: "u-hb-1", Name: "HB-Phone", GroupID: grp.ID, Status: 1}
	st.DB.Create(&dev)

	cfgCache := worker.NewRemoteConfigCache(st.DB)
	proc := worker.NewHeartbeatProcessor(st.DB, nil, cfgCache, nil, nil, "")

	sess := &tunnel.AgentSession{DeviceID: dev.ID, DeviceUUID: dev.DeviceUUID}
	hbRaw, _ := json.Marshal(worker.HeartbeatPayload{
		HeartbeatSeq:          101,
		BatteryLevel:          76,
		CellularReady:         true,
		ProxyTxDelta:          4096,
		ProxyRxDelta:          8192,
		ApkDownloadBytesDelta: 1024,
		AppListHash:           "hash-v1",
	})

	// First delivery applies traffic delta and returns group-overridden remote config
	ack1, err := proc.ProcessHeartbeat(sess, hbRaw)
	if err != nil {
		t.Fatalf("first ProcessHeartbeat failed: %v", err)
	}
	if !ack1.RequestAppList {
		t.Fatalf("expected RequestAppList=true when appListHash changed")
	}
	if ack1.RemoteConfig.Values["logs.level"] != "debug" {
		t.Fatalf("expected group override logs.level=debug, got %q", ack1.RemoteConfig.Values["logs.level"])
	}

	// Duplicate delivery of seq=101 MUST NOT double-count traffic
	_, err = proc.ProcessHeartbeat(sess, hbRaw)
	if err != nil {
		t.Fatalf("second ProcessHeartbeat failed: %v", err)
	}

	var daily model.DeviceTrafficDaily
	if err := st.DB.Where("device_id = ?", dev.ID).First(&daily).Error; err != nil {
		t.Fatalf("daily traffic row missing: %v", err)
	}
	if daily.ProxyTxBytes != 4096 || daily.ProxyRxBytes != 8192 || daily.ApkDownloadBytes != 1024 {
		t.Fatalf("traffic double-counted or wrong: %+v", daily)
	}

	// Baseline app list report should create 0 audit events (preventing storm)
	evCount, err := worker.ApplyAppListSnapshot(st.DB, &dev, "hash-v1", []worker.AppReportItem{
		{PackageName: "com.example.a", AppName: "App A", VersionName: "1.0", VersionCode: 10},
		{PackageName: "com.example.b", AppName: "App B", VersionName: "2.0", VersionCode: 20},
	})
	if err != nil || evCount != 0 {
		t.Fatalf("baseline app report expected 0 events, got %d err=%v", evCount, err)
	}

	// Reload dev so AppsReportedAt is set, then report upgrade + install + uninstall
	st.DB.First(&dev, dev.ID)
	evCount, err = worker.ApplyAppListSnapshot(st.DB, &dev, "hash-v2", []worker.AppReportItem{
		{PackageName: "com.example.a", AppName: "App A", VersionName: "1.1", VersionCode: 11}, // upgraded
		{PackageName: "com.example.c", AppName: "App C", VersionName: "1.0", VersionCode: 1},  // installed
		// com.example.b uninstalled
	})
	if err != nil || evCount != 3 {
		t.Fatalf("expected 3 app diff events (upgrade/install/uninstall), got %d err=%v", evCount, err)
	}
}

func TestAlertEvaluatorAndWebhook(t *testing.T) {
	st, err := store.Open(config.DatabaseConfig{
		Driver: "sqlite",
		DSN:    filepath.Join(t.TempDir(), "alerts.db"),
	})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer st.Close()

	var webhookHits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		webhookHits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	oldHB := time.Now().UTC().Add(-40 * time.Minute)
	dev := model.Device{
		DeviceUUID:      "dev-alert-1",
		Name:            "告警测试机",
		Status:          1,
		BatteryLevel:    12,
		SimState:        "ABSENT",
		LastHeartbeatAt: &oldHB,
	}
	st.DB.Create(&dev)

	st.DB.Create(&model.AlertRule{
		Name:            "低电量告警",
		RuleType:        "LowBattery",
		Threshold:       20,
		CooldownMinutes: 30,
		Channel:         "wecom",
		WebhookURL:      srv.URL,
		Enabled:         true,
	})

	eval := worker.NewAlertEvaluator(st.DB, tunnel.NewHub())
	eval.EvaluateAll(context.Background())
	// Second immediate run must be suppressed by cooldown
	eval.EvaluateAll(context.Background())

	if webhookHits.Load() != 1 {
		t.Fatalf("expected exactly 1 webhook call due to cooldown, got %d", webhookHits.Load())
	}
	var histCount int64
	st.DB.Model(&model.AlertHistory{}).Count(&histCount)
	if histCount != 1 {
		t.Fatalf("expected 1 alert history record, got %d", histCount)
	}
}
