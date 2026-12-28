package api_test

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/phonemanager/phonemanager-server/internal/model"
	"github.com/phonemanager/phonemanager-server/internal/tunnel"
)

func TestOsAndImeTelemetryEnrollHeartbeatUsbSyncMergeAndFiltering(t *testing.T) {
	env := setupBatchTestEnv(t)

	// 1. Enroll Device A with HyperOS + IME telemetry
	rec, res := doJSON(t, env.handler, http.MethodPost, "/api/v1/agent/enroll", map[string]any{
		"deviceUuid":       "rom-enroll-001",
		"enrollmentToken":  "PM-DEFAULT-ENROLL-2026",
		"name":             "Xiaomi 14 Pro",
		"manufacturer":     "Xiaomi",
		"brand":            "Xiaomi",
		"model":            "23116PN5BC",
		"androidVersion":   "14",
		"sdkInt":           34,
		"osName":           "MIUI",
		"osVersion":        "14",
		"osBuild":          "V14.0.28.0.TNCCNXM",
		"imeEnabled":       true,
		"imeActive":        false,
		"imeAutoSwitch":    true,
		"agentVersionCode": 25000,
		"agentVersionName": "2.5.0",
	}, nil)
	if rec.Code != 200 || res["code"].(float64) != 0 {
		t.Fatalf("enroll failed: %d %s", rec.Code, rec.Body.String())
	}
	enrollData := res["data"].(map[string]any)
	devAID := uint(enrollData["deviceId"].(float64))
	devASecret := enrollData["deviceSecret"].(string)

	var devA model.Device
	env.st.DB.First(&devA, devAID)
	if devA.OsName != "MIUI" || devA.OsVersion != "14" || devA.OsBuild != "V14.0.28.0.TNCCNXM" ||
		!devA.ImeEnabled || devA.ImeActive || !devA.ImeAutoSwitch {
		t.Fatalf("unexpected enrolled OS/IME fields: %+v", devA)
	}

	// 2. Heartbeat updates OS after simulated system OTA (MIUI 14 / Android 14 -> HyperOS 2.0 / Android 15) + IME toggle
	agentHdr := map[string]string{
		"X-Device-UUID":   "rom-enroll-001",
		"X-Device-Secret": devASecret,
	}
	rec, res = doJSON(t, env.handler, http.MethodPost, "/api/v1/agent/heartbeat", map[string]any{
		"heartbeatSeq":   1,
		"batteryLevel":   82,
		"androidVersion": "15",
		"sdkInt":         35,
		"osName":         "HyperOS",
		"osVersion":      "2.0",
		"osBuild":        "OS2.0.5.0.VNCCNXM",
		"imeEnabled":     true,
		"imeActive":      true,
		"imeAutoSwitch":  true,
	}, agentHdr)
	if rec.Code != 200 || res["code"].(float64) != 0 {
		t.Fatalf("heartbeat failed: %d %s", rec.Code, rec.Body.String())
	}
	env.st.DB.First(&devA, devAID)
	if devA.OsName != "HyperOS" || devA.OsVersion != "2.0" || devA.OsBuild != "OS2.0.5.0.VNCCNXM" ||
		devA.AndroidVersion != "15" || devA.SdkInt != 35 ||
		!devA.ImeEnabled || !devA.ImeActive || !devA.ImeAutoSwitch {
		t.Fatalf("heartbeat did not update OS/IME after OTA: %+v", devA)
	}

	// 3. USB WebADB sync persists osName, osVersion, osBuild (and IME flags)
	rec, res = doJSON(t, env.handler, http.MethodPost, "/api/v1/devices/sync-from-usb", map[string]any{
		"deviceUuid":     "rom-usb-002",
		"name":           "OPPO Find X7",
		"brand":          "OPPO",
		"model":          "PHZ110",
		"androidVersion": "15",
		"sdkInt":         35,
		"osName":         "ColorOS",
		"osVersion":      "15.0",
		"osBuild":        "PHZ110_15.0.0.401",
		"imeEnabled":     false,
		"imeAutoSwitch":  true,
		"serialNumber":   "SN-USB-COLOROS",
	}, env.adminHdr)
	if rec.Code != 200 || res["code"].(float64) != 0 {
		t.Fatalf("sync-from-usb failed: %d %s", rec.Code, rec.Body.String())
	}
	devBData := res["data"].(map[string]any)
	devBID := uint(devBData["id"].(float64))
	if devBData["osName"] != "ColorOS" || devBData["osVersion"] != "15.0" || devBData["osBuild"] != "PHZ110_15.0.0.401" ||
		devBData["imeAutoSwitch"] != true {
		t.Fatalf("unexpected sync-from-usb response: %+v", devBData)
	}

	// 4. Legacy device with empty OsName + explicit Android device + OneUI device
	devLegacy := model.Device{
		DeviceUUID:     "rom-legacy-003",
		Name:           "Legacy Pixel",
		GroupID:        1,
		Status:         1,
		AndroidVersion: "13",
		SdkInt:         33,
		OsName:         "", // legacy agent never reported osName
	}
	devStockAndroid := model.Device{
		DeviceUUID:     "rom-android-004",
		Name:           "Pixel 9",
		GroupID:        1,
		Status:         1,
		AndroidVersion: "15",
		SdkInt:         35,
		OsName:         "Android",
		OsVersion:      "15",
	}
	devOneUI := model.Device{
		DeviceUUID:     "rom-oneui-005",
		Name:           "Galaxy S24",
		GroupID:        1,
		Status:         1,
		AndroidVersion: "14",
		SdkInt:         34,
		OsName:         "OneUI",
		OsVersion:      "6.1",
		OsBuild:        "S928BXXU3AXH7",
	}
	env.st.DB.Create(&devLegacy)
	env.st.DB.Create(&devStockAndroid)
	env.st.DB.Create(&devOneUI)

	// 5. Merge preserves OS info from loser when survivor is missing them
	survivor := model.Device{
		DeviceUUID: "rom-merge-survivor",
		Name:       "Merge Survivor",
		GroupID:    1,
		Status:     1,
	}
	loser := model.Device{
		DeviceUUID: "rom-merge-loser",
		Name:       "Merge Loser",
		GroupID:    1,
		Status:     1,
		OsName:     "HarmonyOS",
		OsVersion:  "4.2",
		OsBuild:    "4.2.0.130(C00E120R4P2)",
	}
	env.st.DB.Create(&survivor)
	env.st.DB.Create(&loser)

	rec, res = doJSON(t, env.handler, http.MethodPost, fmt.Sprintf("/api/v1/devices/%d/merge-from/%d", survivor.ID, loser.ID), nil, env.adminHdr)
	if rec.Code != 200 || res["code"].(float64) != 0 {
		t.Fatalf("merge-from failed: %d %s", rec.Code, rec.Body.String())
	}
	mergedData := res["data"].(map[string]any)
	if mergedData["osName"] != "HarmonyOS" || mergedData["osVersion"] != "4.2" || mergedData["osBuild"] != "4.2.0.130(C00E120R4P2)" {
		t.Fatalf("merge did not preserve loser OS fields: %+v", mergedData)
	}

	// 6. osFamily filtering (case-insensitive, OneUI/One UI alias, Android legacy fallback) + remoteChannel=ime + keyword OS search
	assertQueryIDs := func(name, query string, wantIDs []uint) {
		t.Helper()
		rec, res := doJSON(t, env.handler, http.MethodGet, "/api/v1/devices?"+query, nil, env.adminHdr)
		if rec.Code != 200 || res["code"].(float64) != 0 {
			t.Fatalf("[%s] query=%q failed: %d %s", name, query, rec.Code, rec.Body.String())
		}
		gotIDs, total := extractDeviceIDsFromList(t, res)
		if total != len(wantIDs) || len(gotIDs) != len(wantIDs) {
			t.Fatalf("[%s] query=%q want=%v got=%v (total=%d)", name, query, wantIDs, gotIDs, total)
		}
		for i := range wantIDs {
			if gotIDs[i] != wantIDs[i] {
				t.Fatalf("[%s] query=%q mismatch want=%v got=%v", name, query, wantIDs, gotIDs)
			}
		}
	}

	assertQueryIDs("osFamily=HyperOS", "osFamily=HyperOS", []uint{devAID})
	assertQueryIDs("osFamily=hyperos lowercase", "osFamily=hyperos", []uint{devAID})
	assertQueryIDs("osFamily=ColorOS", "osFamily=ColorOS", []uint{devBID})
	assertQueryIDs("osFamily=One UI spaced", "osFamily="+url.QueryEscape("One UI"), []uint{devOneUI.ID})
	assertQueryIDs("osFamily=HarmonyOS merged", "osFamily=HarmonyOS", []uint{survivor.ID})
	assertQueryIDs("osFamily=Android includes legacy empty os_name", "osFamily=Android", []uint{devStockAndroid.ID, devLegacy.ID})
	assertQueryIDs("osFamily=android lowercase includes legacy", "osFamily=android", []uint{devStockAndroid.ID, devLegacy.ID})
	assertQueryIDs("remoteChannel=ime", "remoteChannel=ime", []uint{devBID, devAID})
	assertQueryIDs("keyword matches os_name", "keyword=HyperOS", []uint{devAID})
	assertQueryIDs("keyword matches os_version", "keyword=15.0", []uint{devBID})

	// /ids inherits osFamily filter
	rec, res = doJSON(t, env.handler, http.MethodGet, "/api/v1/devices/ids?osFamily=HyperOS", nil, env.adminHdr)
	if rec.Code != 200 || len(res["data"].(map[string]any)["ids"].([]any)) != 1 {
		t.Fatalf("expected /ids?osFamily=HyperOS to return 1 device, got %s", rec.Body.String())
	}

	// /export includes OS column and respects osFamily filter
	expReq := httptest.NewRequest(http.MethodGet, "/api/v1/devices/export?osFamily=HyperOS", nil)
	expReq.Header.Set("Authorization", env.adminHdr["Authorization"])
	expRec := httptest.NewRecorder()
	env.handler.ServeHTTP(expRec, expReq)
	if expRec.Code != 200 {
		t.Fatalf("export osFamily failed: %d", expRec.Code)
	}
	rows, err := csv.NewReader(bytes.NewReader(expRec.Body.Bytes()[3:])).ReadAll()
	if err != nil || len(rows) != 2 {
		t.Fatalf("expected 2 CSV rows for HyperOS export, got err=%v len=%d", err, len(rows))
	}
	if rows[0][12] != "操作系统" || rows[1][12] != "HyperOS 2.0" {
		t.Fatalf("expected OS column '操作系统'='HyperOS 2.0', got header=%q val=%q", rows[0][12], rows[1][12])
	}

	// 7. GET /api/v1/devices/wall returns OS & IME telemetry fields
	rec, res = doJSON(t, env.handler, http.MethodGet, "/api/v1/devices/wall?osFamily=HyperOS", nil, env.adminHdr)
	if rec.Code != 200 || res["code"].(float64) != 0 {
		t.Fatalf("devices wall failed: %d %s", rec.Code, rec.Body.String())
	}
	wallList := res["data"].(map[string]any)["list"].([]any)
	if len(wallList) != 1 {
		t.Fatalf("expected 1 wall card for HyperOS, got %d", len(wallList))
	}
	card := wallList[0].(map[string]any)
	if card["osName"] != "HyperOS" || card["osVersion"] != "2.0" || card["osBuild"] != "OS2.0.5.0.VNCCNXM" ||
		card["androidVersion"] != "15" || int(card["sdkInt"].(float64)) != 35 ||
		card["imeEnabled"] != true || card["imeActive"] != true || card["imeAutoSwitch"] != true {
		t.Fatalf("wall card missing OS/IME fields: %+v", card)
	}
}

func TestClipboardPushSingleAndBatchRBACDataScopeAndZeroPersistence(t *testing.T) {
	env := setupBatchTestEnv(t)

	grpA := model.DeviceGroup{Code: "clip-a", Name: "剪贴板组A"}
	grpB := model.DeviceGroup{Code: "clip-b", Name: "剪贴板组B"}
	env.st.DB.Create(&grpA)
	env.st.DB.Create(&grpB)

	devOnlineA := model.Device{
		DeviceUUID: "clip-online-a",
		Name:       "在线A机",
		GroupID:    grpA.ID,
		Status:     1,
	}
	devOfflineA := model.Device{
		DeviceUUID: "clip-offline-a",
		Name:       "离线A机",
		GroupID:    grpA.ID,
		Status:     1,
	}
	devOnlineB := model.Device{
		DeviceUUID: "clip-online-b",
		Name:       "在线B机",
		GroupID:    grpB.ID,
		Status:     1,
	}
	env.st.DB.Create(&devOnlineA)
	env.st.DB.Create(&devOfflineA)
	env.st.DB.Create(&devOnlineB)

	cmdChA, closeA := connectMockAgentTunnel(t, env.hub, devOnlineA.ID, devOnlineA.DeviceUUID)
	defer closeA()
	cmdChB, closeB := connectMockAgentTunnel(t, env.hub, devOnlineB.ID, devOnlineB.DeviceUUID)
	defer closeB()

	// Create 3 scoped users:
	// 1) viewerOnly: only device:list (no command / accessibility permission) -> 403
	// 2) accCtrlA: device:accessibility:control scoped to grpA -> allowed on grpA, forbidden on grpB
	// 3) cmdUserA: device:command scoped to grpA -> allowed on grpA, forbidden on grpB
	viewerHdr := createScopedUser(t, env, "clip_viewer", []string{"device:list"}, []uint{grpA.ID})
	accCtrlAHdr := createScopedUser(t, env, "clip_acc_a", []string{"device:accessibility:control"}, []uint{grpA.ID})
	cmdUserAHdr := createScopedUser(t, env, "clip_cmd_a", []string{"device:command"}, []uint{grpA.ID})

	// Clear any prior audit logs so our assertions inspect clean rows
	env.st.DB.Where("1 = 1").Delete(&model.SysAuditLog{})
	env.st.DB.Where("1 = 1").Delete(&model.DeviceCommand{})

	// 1. RBAC rejection for user without device:command or device:accessibility:control
	rec, _ := doJSON(t, env.handler, http.MethodPost, fmt.Sprintf("/api/v1/devices/%d/clipboard", devOnlineA.ID), map[string]any{
		"text": "forbidden-secret",
	}, viewerHdr)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for viewer on single clipboard push, got %d", rec.Code)
	}
	rec, _ = doJSON(t, env.handler, http.MethodPost, "/api/v1/devices/batch/clipboard", map[string]any{
		"deviceIds": []uint{devOnlineA.ID},
		"text":      "forbidden-secret",
	}, viewerHdr)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for viewer on batch clipboard push, got %d", rec.Code)
	}

	// 2. DataScope rejection: grpA user cannot push to grpB device
	rec, _ = doJSON(t, env.handler, http.MethodPost, fmt.Sprintf("/api/v1/devices/%d/clipboard", devOnlineB.ID), map[string]any{
		"text": "cross-group-secret",
	}, accCtrlAHdr)
	if rec.Code != http.StatusNotFound && rec.Code != http.StatusForbidden {
		t.Fatalf("expected 404/403 for cross-group single clipboard push, got %d: %s", rec.Code, rec.Body.String())
	}

	// 3. Validation checks: empty text, oversized (>64KiB) text, offline device
	rec, _ = doJSON(t, env.handler, http.MethodPost, fmt.Sprintf("/api/v1/devices/%d/clipboard", devOnlineA.ID), map[string]any{
		"text": "   ",
	}, cmdUserAHdr)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for empty clipboard text, got %d", rec.Code)
	}
	rec, _ = doJSON(t, env.handler, http.MethodPost, fmt.Sprintf("/api/v1/devices/%d/clipboard", devOnlineA.ID), map[string]any{
		"text": strings.Repeat("a", 65537),
	}, cmdUserAHdr)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for >64KiB clipboard text, got %d", rec.Code)
	}
	rec, res := doJSON(t, env.handler, http.MethodPost, fmt.Sprintf("/api/v1/devices/%d/clipboard", devOfflineA.ID), map[string]any{
		"text": "offline-secret-no-persist",
	}, cmdUserAHdr)
	if rec.Code != http.StatusConflict && rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 409/400 for offline device clipboard push, got %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(res["message"].(string), "离线") {
		t.Fatalf("expected offline explanation message, got %q", res["message"])
	}

	// 4. Single online clipboard push via device:accessibility:control succeeds in memory!
	secretSingle := "TOP_SECRET_CLIPBOARD_TOKEN_单机_994411"
	rec, res = doJSON(t, env.handler, http.MethodPost, fmt.Sprintf("/api/v1/devices/%d/clipboard", devOnlineA.ID), map[string]any{
		"text":      secretSingle,
		"sensitive": true,
		"autoPaste": true,
	}, accCtrlAHdr)
	if rec.Code != http.StatusOK || res["code"].(float64) != 0 {
		t.Fatalf("single clipboard push failed: %d %s", rec.Code, rec.Body.String())
	}
	singleData := res["data"].(map[string]any)
	if singleData["dispatched"] != true || uint(singleData["deviceId"].(float64)) != devOnlineA.ID {
		t.Fatalf("unexpected single clipboard response: %+v", singleData)
	}

	// Verify Agent A received MsgClipboardPush over live Smux Control RPC
	select {
	case msg := <-cmdChA:
		if msg.Type != tunnel.MsgClipboardPush {
			t.Fatalf("expected %q RPC, got %q", tunnel.MsgClipboardPush, msg.Type)
		}
		var payload map[string]any
		if err := json.Unmarshal(msg.Payload, &payload); err != nil {
			t.Fatalf("unmarshal clipboard_push payload: %v", err)
		}
		if payload["text"] != secretSingle || payload["sensitive"] != true || payload["autoPaste"] != true {
			t.Fatalf("unexpected clipboard_push payload: %+v", payload)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for clipboard_push on devOnlineA")
	}

	// Verify audit metadata for single push
	var singleAudit model.SysAuditLog
	if err := env.st.DB.Where("action = ?", "device_clipboard_push").First(&singleAudit).Error; err != nil {
		t.Fatalf("expected device_clipboard_push audit log: %v", err)
	}
	wantSingleDetail := fmt.Sprintf("device=%s length=%d sensitive=true autoPaste=true", devOnlineA.Name, utf8.RuneCountInString(secretSingle))
	if singleAudit.Detail != wantSingleDetail {
		t.Fatalf("single audit detail mismatch: got %q want %q", singleAudit.Detail, wantSingleDetail)
	}

	// 5. Batch clipboard push validation + DataScope + online/offline accounting
	rec, _ = doJSON(t, env.handler, http.MethodPost, "/api/v1/devices/batch/clipboard", map[string]any{
		"deviceIds": []uint{},
		"text":      "valid-text",
	}, cmdUserAHdr)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for empty deviceIds, got %d", rec.Code)
	}

	env.st.DB.Where("1 = 1").Delete(&model.SysAuditLog{})

	secretBatch := "ULTRA_CONFIDENTIAL_BATCH_话术_772200"
	rec, res = doJSON(t, env.handler, http.MethodPost, "/api/v1/devices/batch/clipboard", map[string]any{
		"deviceIds": []uint{devOnlineA.ID, devOfflineA.ID, devOnlineB.ID, devOnlineA.ID}, // dup ID deduped
		"text":      secretBatch,
		"sensitive": true,
		"autoPaste": false,
	}, cmdUserAHdr)
	if rec.Code != http.StatusOK || res["code"].(float64) != 0 {
		t.Fatalf("batch clipboard push failed: %d %s", rec.Code, rec.Body.String())
	}
	batchData := res["data"].(map[string]any)
	if int(batchData["requested"].(float64)) != 3 ||
		int(batchData["dispatched"].(float64)) != 1 ||
		int(batchData["skippedOffline"].(float64)) != 1 ||
		int(batchData["skippedForbidden"].(float64)) != 1 {
		t.Fatalf("unexpected batch clipboard result: %+v", batchData)
	}

	// Agent A receives batch clipboard_push; unauthorized Agent B MUST NOT receive anything
	select {
	case msg := <-cmdChA:
		if msg.Type != tunnel.MsgClipboardPush {
			t.Fatalf("expected %q RPC, got %q", tunnel.MsgClipboardPush, msg.Type)
		}
		var payload map[string]any
		_ = json.Unmarshal(msg.Payload, &payload)
		if payload["text"] != secretBatch || payload["sensitive"] != true || payload["autoPaste"] != false {
			t.Fatalf("unexpected batch clipboard_push payload: %+v", payload)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for batch clipboard_push on devOnlineA")
	}
	select {
	case msg := <-cmdChB:
		t.Fatalf("unauthorized cross-group devOnlineB unexpectedly received RPC: %+v", msg)
	case <-time.After(150 * time.Millisecond):
	}

	// 6. CRITICAL PRIVACY INVARIANT: ZERO clipboard plaintext in device_commands AND sys_audit_logs!
	var cmdCount int64
	env.st.DB.Model(&model.DeviceCommand{}).Count(&cmdCount)
	if cmdCount != 0 {
		t.Fatalf("clipboard push must NEVER write to device_commands, found %d rows", cmdCount)
	}

	var audits []model.SysAuditLog
	env.st.DB.Find(&audits)
	if len(audits) != 1 {
		t.Fatalf("expected exactly 1 SysAuditLog row for batch clipboard push, got %d: %+v", len(audits), audits)
	}
	if audits[0].Action != "device_batch_clipboard_push" {
		t.Fatalf("unexpected batch audit action: %q", audits[0].Action)
	}
	wantLenToken := fmt.Sprintf("length=%d", utf8.RuneCountInString(secretBatch))
	if !strings.Contains(audits[0].Detail, wantLenToken) ||
		!strings.Contains(audits[0].Detail, "dispatched=1") ||
		!strings.Contains(audits[0].Detail, "skippedOffline=1") ||
		!strings.Contains(audits[0].Detail, "skippedForbidden=1") {
		t.Fatalf("batch audit detail missing expected metadata: %q", audits[0].Detail)
	}
	for _, secret := range []string{secretSingle, secretBatch, "offline-secret-no-persist", "forbidden-secret", "cross-group-secret"} {
		for _, a := range audits {
			if strings.Contains(a.Detail, secret) || strings.Contains(a.Path, secret) || strings.Contains(a.Action, secret) {
				t.Fatalf("PRIVACY VIOLATION: secret clipboard plaintext %q leaked into sys_audit_logs: %+v", secret, a)
			}
		}
		var leakCmds int64
		env.st.DB.Model(&model.DeviceCommand{}).Where("payload LIKE ?", "%"+secret+"%").Count(&leakCmds)
		if leakCmds != 0 {
			t.Fatalf("PRIVACY VIOLATION: secret clipboard plaintext %q leaked into device_commands", secret)
		}
	}
}
