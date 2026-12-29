package api_test

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/phonemanager/phonemanager-server/internal/api"
	"github.com/phonemanager/phonemanager-server/internal/auth"
	"github.com/phonemanager/phonemanager-server/internal/config"
	"github.com/phonemanager/phonemanager-server/internal/mcms"
	"github.com/phonemanager/phonemanager-server/internal/model"
	"github.com/phonemanager/phonemanager-server/internal/ota"
	"github.com/phonemanager/phonemanager-server/internal/remote"
	"github.com/phonemanager/phonemanager-server/internal/socks5"
	"github.com/phonemanager/phonemanager-server/internal/store"
	"github.com/phonemanager/phonemanager-server/internal/tunnel"
	"github.com/phonemanager/phonemanager-server/internal/worker"
	"github.com/xtaci/smux"
)

type pushTestEnv struct {
	handler  http.Handler
	httpSrv  *httptest.Server
	st       *store.Store
	hub      *tunnel.Hub
	adminHdr map[string]string
}

func setupPushTestEnv(t *testing.T) *pushTestEnv {
	t.Helper()
	dir := t.TempDir()
	cfg := config.Default()
	cfg.Server.DataDir = dir
	cfg.Server.GinMode = "test"
	cfg.Database.Driver = "sqlite"
	cfg.Database.DSN = filepath.Join(dir, "remote_config_push.db")
	cfg.Auth.JWTSecret = "test-jwt-secret-0123456789abcdef0123456789abcdef"
	cfg.Socks5.Enabled = false

	st, err := store.Open(cfg.Database)
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	if err := st.Seed(); err != nil {
		t.Fatalf("seed db: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	hub := tunnel.NewHub()
	t.Cleanup(func() { hub.CloseAll() })

	socksSrv := socks5.NewServer(st.DB, hub, cfg.Socks5)
	portMgr := socks5.NewPortManager(st.DB, hub, socksSrv, cfg.Socks5)
	otaSvc := ota.NewService(st.DB, hub, filepath.Join(dir, "apks"))
	cfgCache := worker.NewRemoteConfigCache(st.DB)
	quotaGuard := worker.NewTrafficQuotaGuard(st.DB, cfgCache)
	hbProc := worker.NewHeartbeatProcessor(st.DB, otaSvc, cfgCache, nil, nil, "")
	hbProc.SetQuotaGuard(quotaGuard)

	// Wire production heartbeat callback so real Smux heartbeats negotiate supportsSyncBundle.
	hub.OnHeartbeat = func(sess *tunnel.AgentSession, payload json.RawMessage) (any, error) {
		return hbProc.ProcessHeartbeat(sess, payload)
	}

	srv := api.NewServer(api.Dependencies{
		Cfg:        cfg,
		BuildInfo:  config.BuildInfo{Version: "2.5.0-test", Commit: "push123", BuildTime: "2026-12-29"},
		Store:      st,
		JWT:        auth.NewJWTManager(cfg.Auth.JWTSecret, 24),
		Hub:        hub,
		SocksSrv:   socksSrv,
		PortMgr:    portMgr,
		WebAdbGW:   remote.NewWebAdbGateway(st.DB, hub),
		AccHub:     remote.NewAccessibilityHub(st.DB, hub),
		OtaSvc:     otaSvc,
		McmsSvc:    mcms.NewSyncService(st.DB),
		CfgCache:   cfgCache,
		QuotaGuard: quotaGuard,
		HbProc:     hbProc,
		AlertEval:  worker.NewAlertEvaluator(st.DB, hub),
	})
	router := srv.Router()
	httpSrv := httptest.NewServer(router)
	t.Cleanup(httpSrv.Close)

	token := loginAdminToken(t, router)
	return &pushTestEnv{
		handler:  router,
		httpSrv:  httpSrv,
		st:       st,
		hub:      hub,
		adminHdr: map[string]string{"Authorization": "Bearer " + token},
	}
}

type mockLiveAgent struct {
	deviceID   uint
	deviceUUID string
	msgCh      chan *tunnel.ControlMessage
	ctrlStream *smux.Stream
	cleanup    func()
}

func (e *pushTestEnv) enrollAndConnectAgent(t *testing.T, uuid, name string, groupID uint, supportsSyncBundle bool) *mockLiveAgent {
	t.Helper()

	rec, env := doJSON(t, e.handler, http.MethodPost, "/api/v1/agent/enroll", map[string]any{
		"enrollmentToken":  "PM-DEFAULT-ENROLL-2026",
		"deviceUuid":       uuid,
		"name":             name,
		"agentVersionCode": 20500,
		"agentVersionName": "2.5.0",
	}, nil)
	if rec.Code != 200 || env["code"].(float64) != 0 {
		t.Fatalf("enroll %s failed: %s", uuid, rec.Body.String())
	}
	data := env["data"].(map[string]any)
	devID := uint(data["deviceId"].(float64))
	secret := data["deviceSecret"].(string)

	if groupID > 0 {
		if err := e.st.DB.Model(&model.Device{}).Where("id = ?", devID).Update("group_id", groupID).Error; err != nil {
			t.Fatalf("assign group for %s: %v", uuid, err)
		}
	}

	wsURL := "ws" + strings.TrimPrefix(e.httpSrv.URL, "http") + "/api/v1/agent/tunnel"
	hdr := http.Header{}
	hdr.Set("X-Device-UUID", uuid)
	hdr.Set("X-Device-Secret", secret)

	wsConn, _, err := websocket.DefaultDialer.Dial(wsURL, hdr)
	if err != nil {
		t.Fatalf("dial /api/v1/agent/tunnel for %s: %v", uuid, err)
	}
	clientSess, err := smux.Client(tunnel.NewWSNetConn(wsConn), tunnel.SmuxConfig())
	if err != nil {
		_ = wsConn.Close()
		t.Fatalf("smux client for %s: %v", uuid, err)
	}
	ctrlStream, err := clientSess.OpenStream()
	if err != nil {
		_ = clientSess.Close()
		_ = wsConn.Close()
		t.Fatalf("open control stream for %s: %v", uuid, err)
	}
	if _, err := ctrlStream.Write([]byte{tunnel.StreamControlRPC}); err != nil {
		t.Fatalf("write control stream header for %s: %v", uuid, err)
	}

	msgCh := make(chan *tunnel.ControlMessage, 16)
	go func() {
		defer close(msgCh)
		for {
			msg, rErr := tunnel.ReadControlFrame(ctrlStream)
			if rErr != nil {
				return
			}
			msgCh <- msg
		}
	}()

	// Send initial heartbeat to deterministically confirm server control stream readiness
	// and negotiate supportsSyncBundle capability.
	hbRaw, _ := json.Marshal(worker.HeartbeatPayload{
		HeartbeatSeq:       1,
		BatteryLevel:       92,
		CellularReady:      true,
		SupportsSyncBundle: supportsSyncBundle,
	})
	if err := tunnel.WriteControlFrame(ctrlStream, &tunnel.ControlMessage{
		Type:    tunnel.MsgHeartbeat,
		ID:      "hb-init-" + uuid,
		Ts:      time.Now().UnixMilli(),
		Payload: hbRaw,
	}); err != nil {
		t.Fatalf("send init heartbeat for %s: %v", uuid, err)
	}

	select {
	case ack, ok := <-msgCh:
		if !ok {
			t.Fatalf("control stream closed before heartbeat_ack for %s", uuid)
		}
		if ack.Type != tunnel.MsgHeartbeatAck {
			t.Fatalf("expected heartbeat_ack for %s, got %q", uuid, ack.Type)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for init heartbeat_ack for %s", uuid)
	}

	cleanup := func() {
		_ = clientSess.Close()
		_ = wsConn.Close()
	}
	t.Cleanup(cleanup)

	return &mockLiveAgent{
		deviceID:   devID,
		deviceUUID: uuid,
		msgCh:      msgCh,
		ctrlStream: ctrlStream,
		cleanup:    cleanup,
	}
}

func waitControlMessage(t *testing.T, ch <-chan *tunnel.ControlMessage, timeout time.Duration) *tunnel.ControlMessage {
	t.Helper()
	select {
	case msg, ok := <-ch:
		if !ok {
			t.Fatalf("control stream closed unexpectedly while waiting for message")
		}
		return msg
	case <-time.After(timeout):
		t.Fatalf("timed out after %v waiting for control RPC message", timeout)
		return nil
	}
}

func assertNoControlMessage(t *testing.T, ch <-chan *tunnel.ControlMessage, wait time.Duration) {
	t.Helper()
	select {
	case msg, ok := <-ch:
		if ok {
			t.Fatalf("expected NO control message within %v, but received type=%q payload=%s", wait, msg.Type, string(msg.Payload))
		}
	case <-time.After(wait):
	}
}

func TestRemoteConfigCatalogValidationAndBatchTransaction(t *testing.T) {
	env := setupPushTestEnv(t)

	// 1. Catalog & default seed include notification.subTextTemplate, ui.lockedScreenConfig, {phoneNumber}, {remark}
	rec, body := doJSON(t, env.handler, http.MethodGet, "/api/v1/remote-configs/catalog", nil, env.adminHdr)
	if rec.Code != 200 || body["code"].(float64) != 0 {
		t.Fatalf("catalog failed: %s", rec.Body.String())
	}
	catalogJSON, _ := json.Marshal(body["data"])
	catalogStr := string(catalogJSON)
	for _, needle := range []string{
		"notification.subTextTemplate",
		"ui.lockedScreenConfig",
		"{phoneNumber}",
		"{remark}",
		`"wiredSince":"2.5.0"`,
	} {
		if !strings.Contains(catalogStr, needle) {
			t.Fatalf("expected catalog to contain %q, got %s", needle, catalogStr)
		}
	}

	// Verify seeded global rows exist in DB
	for _, k := range []string{"notification.subTextTemplate", "ui.lockedScreenConfig"} {
		var row model.AgentRemoteConfig
		if err := env.st.DB.Where("group_id = 0 AND cfg_key = ?", k).First(&row).Error; err != nil {
			t.Fatalf("expected seeded global config %q: %v", k, err)
		}
	}

	// 2. Invalid ui.lockedScreenConfig JSON must return 400 on batch, upsert, and update (and roll back atomically!)
	for _, badVal := range []string{"not-json", "[1,2,3]", "null", "12345", `{"preset":"x"} trailing`} {
		rec, _ = doJSON(t, env.handler, http.MethodPost, "/api/v1/remote-configs/batch", map[string]any{
			"groupId": 0,
			"items": []map[string]any{
				{"cfgKey": "notification.subTextTemplate", "value": "SHOULD_NOT_PERSIST"},
				{"cfgKey": "ui.lockedScreenConfig", "value": badVal},
			},
		}, env.adminHdr)
		if rec.Code != 400 {
			t.Fatalf("expected 400 for invalid ui.lockedScreenConfig %q in batch, got %d: %s", badVal, rec.Code, rec.Body.String())
		}
	}
	// Verify atomic rejection: notification.subTextTemplate was NOT modified
	var subRow model.AgentRemoteConfig
	env.st.DB.Where("group_id = 0 AND cfg_key = ?", "notification.subTextTemplate").First(&subRow)
	if subRow.Value != "" {
		t.Fatalf("expected failed batch validation not to mutate DB, got %q", subRow.Value)
	}

	// Single-item upsert rejects invalid JSON with 400
	rec, _ = doJSON(t, env.handler, http.MethodPost, "/api/v1/remote-configs", map[string]any{
		"groupId": 0,
		"cfgKey":  "ui.lockedScreenConfig",
		"value":   `["invalid-array"]`,
	}, env.adminHdr)
	if rec.Code != 400 {
		t.Fatalf("expected 400 for invalid ui.lockedScreenConfig on upsert, got %d", rec.Code)
	}

	// Single-item update rejects invalid JSON with 400
	var lockedRow model.AgentRemoteConfig
	env.st.DB.Where("group_id = 0 AND cfg_key = ?", "ui.lockedScreenConfig").First(&lockedRow)
	rec, _ = doJSON(t, env.handler, http.MethodPut, fmt.Sprintf("/api/v1/remote-configs/%d", lockedRow.ID), map[string]any{
		"value": "null",
	}, env.adminHdr)
	if rec.Code != 400 {
		t.Fatalf("expected 400 for null ui.lockedScreenConfig on update, got %d", rec.Code)
	}

	// 3. Valid batch upsert + opsPassword hashing + deleteKeys atomic transaction
	validLockedJSON := `{"preset":"minimal_stealth","header":{"titleTemplate":"企业终端","subtitleTemplate":"{groupName}","showAssetCode":false,"showOnlineStatus":true,"showModeBadge":false,"showServerInfo":false},"notice":{"enabled":true,"title":"使用说明","bodyTemplate":"归属：{ownerName}","tone":"info"},"profile":{"enabled":false},"sections":{"showOtaBanner":true},"footer":{"showVersion":false,"showUnlockButton":false}}`

	grp := model.DeviceGroup{Code: "batch-grp", Name: "批量测试组"}
	env.st.DB.Create(&grp)
	env.st.DB.Create(&model.AgentRemoteConfig{GroupID: grp.ID, CfgKey: "logs.level", Value: "debug", ValueType: "string"})

	rec, body = doJSON(t, env.handler, http.MethodPost, "/api/v1/remote-configs/batch", map[string]any{
		"groupId": grp.ID,
		"items": []map[string]any{
			{"cfgKey": "notification.subTextTemplate", "value": "{groupName} · 企业专机"},
			{"cfgKey": "ui.lockedScreenConfig", "value": validLockedJSON},
			{"cfgKey": "security.opsPassword", "value": "BatchPwd#2026"},
		},
		"deleteKeys": []string{"logs.level"},
	}, env.adminHdr)
	if rec.Code != 200 || body["code"].(float64) != 0 {
		t.Fatalf("valid batch failed: %s", rec.Body.String())
	}
	resData := body["data"].(map[string]any)
	items := resData["items"].([]any)
	if len(items) != 3 || int(resData["deletedCount"].(float64)) != 1 {
		t.Fatalf("unexpected batch result: %+v", resData)
	}
	// Verify deleted key is gone
	var cnt int64
	env.st.DB.Model(&model.AgentRemoteConfig{}).Where("group_id = ? AND cfg_key = ?", grp.ID, "logs.level").Count(&cnt)
	if cnt != 0 {
		t.Fatalf("expected logs.level deleted, count=%d", cnt)
	}
	// Verify opsPassword hashed and normalized to security.opsPasswordHash
	var pwdRow model.AgentRemoteConfig
	if err := env.st.DB.Where("group_id = ? AND cfg_key = ?", grp.ID, "security.opsPasswordHash").First(&pwdRow).Error; err != nil {
		t.Fatalf("expected hashed security.opsPasswordHash row: %v", err)
	}
	parts := strings.Split(pwdRow.Value, "$")
	if len(parts) != 3 || parts[0] != "sha256" || len(parts[1]) != 16 || len(parts[2]) != 64 {
		t.Fatalf("unexpected opsPassword hash format: %q", pwdRow.Value)
	}
	expected := sha256.Sum256([]byte(parts[1] + ":BatchPwd#2026"))
	if hex.EncodeToString(expected[:]) != parts[2] {
		t.Fatalf("batch opsPassword SHA-256 mismatch")
	}
	// Verify ui.lockedScreenConfig defaulted valueType to "json"
	var savedLocked model.AgentRemoteConfig
	env.st.DB.Where("group_id = ? AND cfg_key = ?", grp.ID, "ui.lockedScreenConfig").First(&savedLocked)
	if savedLocked.ValueType != "json" || savedLocked.Value != validLockedJSON {
		t.Fatalf("unexpected saved lockedScreenConfig: %+v", savedLocked)
	}
}

func TestRealTimeTunnelHotPushSyncBundleLegacyFallbackAndGroupScoping(t *testing.T) {
	env := setupPushTestEnv(t)

	grpA := model.DeviceGroup{Code: "push-a", Name: "华东运营组"}
	grpB := model.DeviceGroup{Code: "push-b", Name: "华南客服组"}
	env.st.DB.Create(&grpA)
	env.st.DB.Create(&grpB)

	// Connect 3 real Smux v2 agents over WebSocket:
	// - agentNewA: group A, supportsSyncBundle=true
	// - agentLegacyA: group A, supportsSyncBundle=false (older APK)
	// - agentNewB: group B, supportsSyncBundle=true
	agentNewA := env.enrollAndConnectAgent(t, "push-new-a", "华东新机", grpA.ID, true)
	agentLegacyA := env.enrollAndConnectAgent(t, "push-legacy-a", "华东旧机", grpA.ID, false)
	agentNewB := env.enrollAndConnectAgent(t, "push-new-b", "华南新机", grpB.ID, true)

	// 1. Group-scoped batch update (groupId = grpA.ID):
	//    - ONLY grpA online agents (agentNewA + agentLegacyA) receive push (pushedOnline=2, totalOnline=2)
	//    - agentNewA receives "sync_bundle" in <500ms with updated notification & lockedScreenConfig
	//    - agentLegacyA receives ephemeral "command" (commandType="heartbeat", commandId="") with 0 DB rows in device_commands
	//    - agentNewB (in grpB) receives NOTHING!
	lockedCfg := `{"preset":"minimal_stealth","notice":{"enabled":true,"title":"华东公告","bodyTemplate":"归属：{ownerName} / {phoneNumber}","tone":"warn"},"footer":{"showVersion":false,"showUnlockButton":false}}`

	start := time.Now()
	rec, body := doJSON(t, env.handler, http.MethodPost, "/api/v1/remote-configs/batch", map[string]any{
		"groupId": grpA.ID,
		"items": []map[string]any{
			{"cfgKey": "notification.titleTemplate", "value": "{groupName} · {ownerName}"},
			{"cfgKey": "notification.bodyTemplate", "value": "{phoneNumber} · {remark} · {status}"},
			{"cfgKey": "notification.subTextTemplate", "value": "华东专机"},
			{"cfgKey": "ui.lockedScreenConfig", "value": lockedCfg},
		},
	}, env.adminHdr)
	if rec.Code != 200 || body["code"].(float64) != 0 {
		t.Fatalf("group batch save failed: %s", rec.Body.String())
	}
	resData := body["data"].(map[string]any)
	if int(resData["pushedOnline"].(float64)) != 2 || int(resData["totalOnline"].(float64)) != 2 {
		t.Fatalf("expected pushedOnline=2 totalOnline=2 for grpA, got %+v", resData)
	}

	// Verify agentNewA received sync_bundle in <500ms
	msgNewA := waitControlMessage(t, agentNewA.msgCh, 500*time.Millisecond)
	if time.Since(start) > 500*time.Millisecond {
		t.Fatalf("sync_bundle took too long: %v", time.Since(start))
	}
	if msgNewA.Type != tunnel.MsgSyncBundle {
		t.Fatalf("expected MsgSyncBundle for capable agent, got %q", msgNewA.Type)
	}
	var bundleA worker.SyncBundlePayload
	if err := json.Unmarshal(msgNewA.Payload, &bundleA); err != nil {
		t.Fatalf("unmarshal sync_bundle: %v", err)
	}
	if bundleA.Reason != "remote_config_batch" || bundleA.GroupName != "华东运营组" || bundleA.RemoteConfig == nil {
		t.Fatalf("unexpected sync_bundle payload: %+v", bundleA)
	}
	if bundleA.RemoteConfig.Values["notification.titleTemplate"] != "{groupName} · {ownerName}" ||
		bundleA.RemoteConfig.Values["notification.subTextTemplate"] != "华东专机" ||
		bundleA.RemoteConfig.Values["ui.lockedScreenConfig"] != lockedCfg {
		t.Fatalf("unexpected remoteConfig values in sync_bundle: %+v", bundleA.RemoteConfig.Values)
	}

	// Verify agentLegacyA received ephemeral heartbeat trigger with commandId="" and 0 device_commands rows
	msgLegacyA := waitControlMessage(t, agentLegacyA.msgCh, 500*time.Millisecond)
	if msgLegacyA.Type != tunnel.MsgCommand {
		t.Fatalf("expected MsgCommand fallback for legacy agent, got %q", msgLegacyA.Type)
	}
	var legacyCmd map[string]any
	if err := json.Unmarshal(msgLegacyA.Payload, &legacyCmd); err != nil {
		t.Fatalf("unmarshal legacy command: %v", err)
	}
	if legacyCmd["commandType"] != "heartbeat" || legacyCmd["commandId"] != "" {
		t.Fatalf("expected ephemeral heartbeat commandId=\"\", got %+v", legacyCmd)
	}
	var cmdCount int64
	env.st.DB.Model(&model.DeviceCommand{}).Count(&cmdCount)
	if cmdCount != 0 {
		t.Fatalf("expected 0 device_commands DB rows created on hot-push, got %d", cmdCount)
	}

	// Verify agentNewB in grpB did NOT receive any push!
	assertNoControlMessage(t, agentNewB.msgCh, 200*time.Millisecond)

	// 2. Global batch update (groupId = 0) pushes to ALL 3 online agents (pushedOnline=3, totalOnline=3)
	rec, body = doJSON(t, env.handler, http.MethodPost, "/api/v1/remote-configs/batch", map[string]any{
		"groupId": 0,
		"items": []map[string]any{
			{"cfgKey": "notification.subTextTemplate", "value": "全局企业头标"},
		},
	}, env.adminHdr)
	if rec.Code != 200 || body["code"].(float64) != 0 {
		t.Fatalf("global batch save failed: %s", rec.Body.String())
	}
	resGlobal := body["data"].(map[string]any)
	if int(resGlobal["pushedOnline"].(float64)) != 3 || int(resGlobal["totalOnline"].(float64)) != 3 {
		t.Fatalf("expected pushedOnline=3 totalOnline=3 for global batch, got %+v", resGlobal)
	}
	mA := waitControlMessage(t, agentNewA.msgCh, 500*time.Millisecond)
	mL := waitControlMessage(t, agentLegacyA.msgCh, 500*time.Millisecond)
	mB := waitControlMessage(t, agentNewB.msgCh, 500*time.Millisecond)
	if mA.Type != tunnel.MsgSyncBundle || mL.Type != tunnel.MsgCommand || mB.Type != tunnel.MsgSyncBundle {
		t.Fatalf("unexpected global push types: A=%s L=%s B=%s", mA.Type, mL.Type, mB.Type)
	}
	var bundleB worker.SyncBundlePayload
	_ = json.Unmarshal(mB.Payload, &bundleB)
	if bundleB.RemoteConfig.Values["notification.subTextTemplate"] != "全局企业头标" {
		t.Fatalf("expected grpB to receive global subTextTemplate, got %q", bundleB.RemoteConfig.Values["notification.subTextTemplate"])
	}
	// grpA still keeps its group override "华东专机"
	var bundleAAfterGlobal worker.SyncBundlePayload
	_ = json.Unmarshal(mA.Payload, &bundleAAfterGlobal)
	if bundleAAfterGlobal.RemoteConfig.Values["notification.subTextTemplate"] != "华东专机" {
		t.Fatalf("expected grpA override preserved, got %q", bundleAAfterGlobal.RemoteConfig.Values["notification.subTextTemplate"])
	}

	// 3. PUT /api/v1/devices/:id immediately pushes sync_bundle to capable online agent with updated profile!
	rec, body = doJSON(t, env.handler, http.MethodPut, fmt.Sprintf("/api/v1/devices/%d", agentNewA.deviceID), map[string]any{
		"name":          "华东主播1号",
		"assetCode":     "SJ-2026-999",
		"ownerName":     "李明",
		"wechatAccount": "wx_liming_01",
		"phoneNumber":   "13900139000",
		"remark":        "晚班主号",
	}, env.adminHdr)
	if rec.Code != 200 || body["code"].(float64) != 0 {
		t.Fatalf("update device failed: %s", rec.Body.String())
	}
	devPush := waitControlMessage(t, agentNewA.msgCh, 500*time.Millisecond)
	if devPush.Type != tunnel.MsgSyncBundle {
		t.Fatalf("expected sync_bundle on PUT /devices/:id, got %q", devPush.Type)
	}
	var devBundle worker.SyncBundlePayload
	_ = json.Unmarshal(devPush.Payload, &devBundle)
	if devBundle.Reason != "device_updated" ||
		devBundle.DeviceName != "华东主播1号" ||
		devBundle.AssetCode != "SJ-2026-999" ||
		devBundle.DeviceProfile == nil ||
		devBundle.DeviceProfile.OwnerName != "李明" ||
		devBundle.DeviceProfile.WechatAccount != "wx_liming_01" ||
		devBundle.DeviceProfile.PhoneNumber != "13900139000" ||
		devBundle.DeviceProfile.Remark != "晚班主号" {
		t.Fatalf("unexpected device_updated sync_bundle: %+v", devBundle)
	}

	// 4. Batch assign_group pushes sync_bundle with new groupName & new group remoteConfig, creating 0 device_commands rows
	rec, body = doJSON(t, env.handler, http.MethodPost, "/api/v1/devices/batch-command", map[string]any{
		"deviceIds":   []uint{agentNewB.deviceID},
		"commandType": "assign_group",
		"groupId":     grpA.ID,
	}, env.adminHdr)
	if rec.Code != 200 || body["code"].(float64) != 0 {
		t.Fatalf("assign_group failed: %s", rec.Body.String())
	}
	assignPush := waitControlMessage(t, agentNewB.msgCh, 500*time.Millisecond)
	if assignPush.Type != tunnel.MsgSyncBundle {
		t.Fatalf("expected sync_bundle on assign_group, got %q", assignPush.Type)
	}
	var assignBundle worker.SyncBundlePayload
	_ = json.Unmarshal(assignPush.Payload, &assignBundle)
	if assignBundle.GroupName != "华东运营组" || assignBundle.RemoteConfig.Values["notification.subTextTemplate"] != "华东专机" {
		t.Fatalf("expected assign_group sync_bundle to carry new group & config, got %+v", assignBundle)
	}

	// 5. Single-item DELETE /api/v1/remote-configs/:id reads groupId before deleting and pushes fallback global config
	var subOverride model.AgentRemoteConfig
	env.st.DB.Where("group_id = ? AND cfg_key = ?", grpA.ID, "notification.subTextTemplate").First(&subOverride)
	rec, body = doJSON(t, env.handler, http.MethodDelete, fmt.Sprintf("/api/v1/remote-configs/%d", subOverride.ID), nil, env.adminHdr)
	if rec.Code != 200 || body["code"].(float64) != 0 {
		t.Fatalf("delete remote config failed: %s", rec.Body.String())
	}
	// Both agentNewA and agentNewB (now in grpA) should receive fallback "全局企业头标"
	delPushA := waitControlMessage(t, agentNewA.msgCh, 500*time.Millisecond)
	delPushB := waitControlMessage(t, agentNewB.msgCh, 500*time.Millisecond)
	delPushL := waitControlMessage(t, agentLegacyA.msgCh, 500*time.Millisecond)
	if delPushA.Type != tunnel.MsgSyncBundle || delPushB.Type != tunnel.MsgSyncBundle || delPushL.Type != tunnel.MsgCommand {
		t.Fatalf("unexpected delete push types: A=%s B=%s L=%s", delPushA.Type, delPushB.Type, delPushL.Type)
	}
	var delBundleA worker.SyncBundlePayload
	_ = json.Unmarshal(delPushA.Payload, &delBundleA)
	if delBundleA.RemoteConfig.Values["notification.subTextTemplate"] != "全局企业头标" {
		t.Fatalf("expected deleted group override to fall back to global config, got %q", delBundleA.RemoteConfig.Values["notification.subTextTemplate"])
	}

	// 6. Batch-update devices pushes sync_bundle to capable agents & ephemeral command to legacy agents with 0 device_commands rows
	rec, body = doJSON(t, env.handler, http.MethodPost, "/api/v1/devices/batch-update", map[string]any{
		"deviceIds": []uint{agentNewA.deviceID, agentLegacyA.deviceID},
		"ownerName": "批量更新归属人",
	}, env.adminHdr)
	if rec.Code != 200 || body["code"].(float64) != 0 {
		t.Fatalf("batch-update failed: %s", rec.Body.String())
	}
	if int(body["data"].(map[string]any)["syncedOnline"].(float64)) != 2 {
		t.Fatalf("expected syncedOnline=2, got %+v", body["data"])
	}
	buNew := waitControlMessage(t, agentNewA.msgCh, 500*time.Millisecond)
	buLegacy := waitControlMessage(t, agentLegacyA.msgCh, 500*time.Millisecond)
	if buNew.Type != tunnel.MsgSyncBundle || buLegacy.Type != tunnel.MsgCommand {
		t.Fatalf("unexpected batch-update push types: new=%s legacy=%s", buNew.Type, buLegacy.Type)
	}
	var buBundle worker.SyncBundlePayload
	_ = json.Unmarshal(buNew.Payload, &buBundle)
	if buBundle.DeviceProfile == nil || buBundle.DeviceProfile.OwnerName != "批量更新归属人" {
		t.Fatalf("expected updated ownerName in batch-update sync_bundle, got %+v", buBundle.DeviceProfile)
	}

	// Final check: ZERO rows in device_commands throughout the entire test!
	env.st.DB.Model(&model.DeviceCommand{}).Count(&cmdCount)
	if cmdCount != 0 {
		t.Fatalf("expected 0 device_commands rows overall, got %d", cmdCount)
	}
}
