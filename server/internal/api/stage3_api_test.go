package api_test

import (
	"archive/zip"
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/phonemanager/phonemanager-server/internal/model"
)

func signGitHubPayload(secret string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

func makeMiniAgentAPK(t *testing.T, pkg, verName string, verCode int) []byte {
	t.Helper()
	stringsPool := []string{"manifest", "package", pkg, "versionCode", "versionName", verName, "uses-sdk", "minSdkVersion"}
	var strData bytes.Buffer
	offsets := make([]uint32, len(stringsPool))
	for i, s := range stringsPool {
		offsets[i] = uint32(strData.Len())
		strData.WriteByte(byte(len(s)))
		strData.WriteByte(byte(len(s)))
		strData.WriteString(s)
		strData.WriteByte(0)
	}
	for strData.Len()%4 != 0 {
		strData.WriteByte(0)
	}
	stringsStart := uint32(28 + len(offsets)*4)
	var spBuf bytes.Buffer
	_ = binary.Write(&spBuf, binary.LittleEndian, uint16(0x0001))
	_ = binary.Write(&spBuf, binary.LittleEndian, uint16(28))
	_ = binary.Write(&spBuf, binary.LittleEndian, stringsStart+uint32(strData.Len()))
	_ = binary.Write(&spBuf, binary.LittleEndian, uint32(len(stringsPool)))
	_ = binary.Write(&spBuf, binary.LittleEndian, uint32(0))
	_ = binary.Write(&spBuf, binary.LittleEndian, uint32(1<<8))
	_ = binary.Write(&spBuf, binary.LittleEndian, stringsStart)
	_ = binary.Write(&spBuf, binary.LittleEndian, uint32(0))
	for _, off := range offsets {
		_ = binary.Write(&spBuf, binary.LittleEndian, off)
	}
	spBuf.Write(strData.Bytes())

	writeAttr := func(b *bytes.Buffer, nameIdx, rawValIdx int32, dataType byte, data int32) {
		_ = binary.Write(b, binary.LittleEndian, int32(-1))
		_ = binary.Write(b, binary.LittleEndian, nameIdx)
		_ = binary.Write(b, binary.LittleEndian, rawValIdx)
		_ = binary.Write(b, binary.LittleEndian, uint16(8))
		b.WriteByte(0)
		b.WriteByte(dataType)
		_ = binary.Write(b, binary.LittleEndian, data)
	}
	var man bytes.Buffer
	_ = binary.Write(&man, binary.LittleEndian, uint16(0x0102))
	_ = binary.Write(&man, binary.LittleEndian, uint16(16))
	_ = binary.Write(&man, binary.LittleEndian, uint32(16+20+3*20))
	_ = binary.Write(&man, binary.LittleEndian, uint32(1))
	_ = binary.Write(&man, binary.LittleEndian, int32(-1))
	_ = binary.Write(&man, binary.LittleEndian, int32(-1))
	_ = binary.Write(&man, binary.LittleEndian, int32(0))
	_ = binary.Write(&man, binary.LittleEndian, uint16(20))
	_ = binary.Write(&man, binary.LittleEndian, uint16(20))
	_ = binary.Write(&man, binary.LittleEndian, uint16(3))
	_ = binary.Write(&man, binary.LittleEndian, uint16(0))
	_ = binary.Write(&man, binary.LittleEndian, uint16(0))
	_ = binary.Write(&man, binary.LittleEndian, uint16(0))
	writeAttr(&man, 1, 2, 0x03, 2)
	writeAttr(&man, 3, -1, 0x10, int32(verCode))
	writeAttr(&man, 4, 5, 0x03, 5)

	var axml bytes.Buffer
	_ = binary.Write(&axml, binary.LittleEndian, uint16(0x0003))
	_ = binary.Write(&axml, binary.LittleEndian, uint16(8))
	_ = binary.Write(&axml, binary.LittleEndian, uint32(8+spBuf.Len()+man.Len()))
	axml.Write(spBuf.Bytes())
	axml.Write(man.Bytes())

	var zbuf bytes.Buffer
	zw := zip.NewWriter(&zbuf)
	w, _ := zw.Create("AndroidManifest.xml")
	_, _ = w.Write(axml.Bytes())
	_ = zw.Close()
	return zbuf.Bytes()
}

func TestStage3SourceBuildKeystorePromoteAndWebhookAPIs(t *testing.T) {
	h, st, _ := setupTestRouterWithDir(t)

	// Login as admin
	_, env := doJSON(t, h, http.MethodPost, "/api/v1/auth/login", map[string]string{
		"username": "admin",
		"password": "admin123",
	}, nil)
	adminToken := env["data"].(map[string]any)["token"].(string)
	adminHdr := map[string]string{"Authorization": "Bearer " + adminToken}

	// 1. Source Build Config masking, preservation, clear, and webhook secret lifecycle
	rec, env := doJSON(t, h, http.MethodGet, "/api/v1/ota/source-build/config", nil, adminHdr)
	if rec.Code != 200 {
		t.Fatalf("get source-build config failed: %d %s", rec.Code, rec.Body.String())
	}
	cfg := env["data"].(map[string]any)
	if cfg["repo"] != "PikachuCN/PhoneManagerV2" || cfg["branch"] != "main" || cfg["watchPath"] != "android" || cfg["targetChannel"] != "beta" {
		t.Fatalf("unexpected default source-build config: %+v", cfg)
	}

	// Webhook MUST return 403 before secret is configured
	rec, _ = doJSON(t, h, http.MethodPost, "/api/v1/webhooks/agent-source-build", map[string]any{"ref": "refs/heads/main"}, nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 when webhookSecret not configured, got %d", rec.Code)
	}

	const webhookSecret = "pm-stage3-hmac-secret-2026"
	rec, env = doJSON(t, h, http.MethodPut, "/api/v1/ota/source-build/config", map[string]any{
		"enabled":             true,
		"engine":              "auto",
		"repo":                "PikachuCN/PhoneManagerV2",
		"branch":              "main",
		"watchPath":           "android",
		"pollIntervalMinutes": 10,
		"targetChannel":       "beta",
		"autoActivate":        true,
		"autoPushUpgrade":     true,
		"embedServerUrlMode":  "empty",
		"webhookSecret":       webhookSecret,
	}, adminHdr)
	if rec.Code != 200 {
		t.Fatalf("put source-build config failed: %d %s", rec.Code, rec.Body.String())
	}
	savedCfg := env["data"].(map[string]any)
	if savedCfg["hasWebhookSecret"] != true || (savedCfg["webhookSecret"] != nil && savedCfg["webhookSecret"] != "") {
		t.Fatalf("webhookSecret must be masked in response: %+v", savedCfg)
	}

	// 2. Environment detection & Keystore status endpoints
	rec, env = doJSON(t, h, http.MethodGet, "/api/v1/ota/source-build/env", nil, adminHdr)
	if rec.Code != 200 || env["data"].(map[string]any)["recommendedEngine"] == nil {
		t.Fatalf("get source-build env failed: %d %s", rec.Code, rec.Body.String())
	}
	envData := env["data"].(map[string]any)

	rec, env = doJSON(t, h, http.MethodGet, "/api/v1/ota/keystore", nil, adminHdr)
	if rec.Code != 200 || env["data"].(map[string]any)["configured"] != false {
		t.Fatalf("expected unconfigured keystore initially: %d %s", rec.Code, rec.Body.String())
	}

	// If host has JDK, test POST /api/v1/ota/keystore/generate and Enterprise QR checksum fallback!
	if envData["javaHome"] != nil && envData["javaHome"] != "" {
		rec, env = doJSON(t, h, http.MethodPost, "/api/v1/ota/keystore/generate", map[string]any{
			"alias":        "api_test_key",
			"commonName":   "PhoneManager API Test",
			"organization": "MCMS",
		}, adminHdr)
		if rec.Code != 200 {
			t.Fatalf("generate keystore API failed: %d %s", rec.Code, rec.Body.String())
		}
		ksChecksum := env["data"].(map[string]any)["signatureChecksum"].(string)
		if len(ksChecksum) != 43 {
			t.Fatalf("expected 43-char URL-safe base64 checksum, got %q", ksChecksum)
		}

		// Enterprise QR should auto-populate signatureChecksum from managed keystore
		rec, env = doJSON(t, h, http.MethodPost, "/api/v1/enrollment-tokens/enterprise-qr", map[string]any{
			"serverUrl": "https://pm.example.com",
		}, adminHdr)
		if rec.Code != 200 || env["data"].(map[string]any)["signatureChecksum"] != ksChecksum {
			t.Fatalf("expected enterprise-qr to fallback to managed keystore checksum %q, got %s", ksChecksum, rec.Body.String())
		}
	}

	// 3. Build tasks list (omits logText) vs detail (includes logText)
	tk := model.AgentBuildTask{
		TriggerType:   "manual",
		TriggerBy:     "admin",
		Engine:        "local",
		Repo:          "PikachuCN/PhoneManagerV2",
		Branch:        "main",
		CommitSHA:     "deadbeef1234",
		TargetChannel: "beta",
		Status:        "success",
		LogText:       "line 1\nBUILD SUCCESSFUL\n",
	}
	st.DB.Create(&tk)

	rec, env = doJSON(t, h, http.MethodGet, "/api/v1/ota/source-build/tasks?page=1&pageSize=10", nil, adminHdr)
	if rec.Code != 200 {
		t.Fatalf("list tasks failed: %d %s", rec.Code, rec.Body.String())
	}
	listItems := env["data"].(map[string]any)["list"].([]any)
	if len(listItems) != 1 {
		t.Fatalf("expected 1 build task, got %d", len(listItems))
	}
	firstTask := listItems[0].(map[string]any)
	if firstTask["logText"] != nil && firstTask["logText"] != "" {
		t.Fatalf("list endpoint must omit logText, got %v", firstTask["logText"])
	}

	rec, env = doJSON(t, h, http.MethodGet, fmt.Sprintf("/api/v1/ota/source-build/tasks/%d", tk.ID), nil, adminHdr)
	if rec.Code != 200 || env["data"].(map[string]any)["logText"] != "line 1\nBUILD SUCCESSFUL\n" {
		t.Fatalf("detail endpoint must return full logText: %d %s", rec.Code, rec.Body.String())
	}

	// 4. Upload beta APK -> Promote beta to stable API
	var mpBuf bytes.Buffer
	mw := multipart.NewWriter(&mpBuf)
	_ = mw.WriteField("channel", "beta")
	_ = mw.WriteField("releaseNotes", "beta test build")
	fw, _ := mw.CreateFormFile("file", "agent-beta.apk")
	_, _ = fw.Write(makeMiniAgentAPK(t, "com.mcms.phonemanager.agent", "2.2.0-dev.abc1234", 20210))
	_ = mw.Close()

	upReq := httptest.NewRequest(http.MethodPost, "/api/v1/ota/releases", &mpBuf)
	upReq.Header.Set("Content-Type", mw.FormDataContentType())
	upReq.Header.Set("Authorization", "Bearer "+adminToken)
	upRec := httptest.NewRecorder()
	h.ServeHTTP(upRec, upReq)
	if upRec.Code != 200 {
		t.Fatalf("upload beta APK failed: %d %s", upRec.Code, upRec.Body.String())
	}
	var upEnv map[string]any
	_ = json.Unmarshal(upRec.Body.Bytes(), &upEnv)
	betaID := uint(upEnv["data"].(map[string]any)["id"].(float64))

	// Seed a lagging stable device to verify autoUpgradeCreated
	st.DB.Create(&model.Device{
		DeviceUUID:       "stable-promote-phone",
		Name:             "StablePhone",
		GroupID:          1,
		Status:           1,
		AgentVersionCode: 20000,
		AgentChannel:     "stable",
	})

	rec, env = doJSON(t, h, http.MethodPost, fmt.Sprintf("/api/v1/ota/releases/%d/promote", betaID), map[string]any{
		"targetChannel":      "stable",
		"triggerAutoUpgrade": true,
	}, adminHdr)
	if rec.Code != 200 {
		t.Fatalf("promote API failed: %d %s", rec.Code, rec.Body.String())
	}
	promData := env["data"].(map[string]any)
	promRel := promData["release"].(map[string]any)
	if promRel["channel"] != "stable" || promRel["isActive"] != true || promData["autoUpgradeCreated"].(float64) != 1 {
		t.Fatalf("unexpected promote response: %+v", promData)
	}

	// 5. Webhook HMAC-SHA256 verification + ping + branch filter + watchPath filter
	sendWebhook := func(event string, bodyObj any, sig string) (*httptest.ResponseRecorder, map[string]any) {
		raw, _ := json.Marshal(bodyObj)
		req := httptest.NewRequest(http.MethodPost, "/api/v1/webhooks/agent-source-build", bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		if event != "" {
			req.Header.Set("X-GitHub-Event", event)
		}
		if sig == "VALID" {
			sig = signGitHubPayload(webhookSecret, raw)
		}
		if sig != "" {
			req.Header.Set("X-Hub-Signature-256", sig)
		}
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		var m map[string]any
		_ = json.Unmarshal(rr.Body.Bytes(), &m)
		return rr, m
	}

	// Bad HMAC -> 401
	rec, _ = sendWebhook("push", map[string]any{"ref": "refs/heads/main"}, "sha256=0000000000000000000000000000000000000000000000000000000000000000")
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on bad webhook signature, got %d", rec.Code)
	}

	// Ping event -> 200 pong
	rec, env = sendWebhook("ping", map[string]any{"zen": "Keep it logically awesome."}, "VALID")
	if rec.Code != 200 || env["data"].(map[string]any)["message"] != "pong" {
		t.Fatalf("expected 200 pong on ping event, got %d %s", rec.Code, rec.Body.String())
	}

	// Other branch -> branch_ignored
	rec, env = sendWebhook("push", map[string]any{
		"ref":     "refs/heads/feature-test",
		"commits": []map[string]any{{"modified": []string{"android/app/build.gradle.kts"}}},
	}, "VALID")
	if rec.Code != 200 || env["data"].(map[string]any)["reason"] != "branch_ignored" {
		t.Fatalf("expected branch_ignored, got %d %s", rec.Code, rec.Body.String())
	}

	// Non-android path -> watch_path_unchanged
	rec, env = sendWebhook("push", map[string]any{
		"ref":     "refs/heads/main",
		"commits": []map[string]any{{"modified": []string{"web/src/App.tsx", "README.md"}}},
	}, "VALID")
	if rec.Code != 200 || env["data"].(map[string]any)["reason"] != "watch_path_unchanged" {
		t.Fatalf("expected watch_path_unchanged, got %d %s", rec.Code, rec.Body.String())
	}
}
