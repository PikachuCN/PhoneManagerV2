package api_test

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/phonemanager/phonemanager-server/internal/model"
)

func TestStage2BootstrapDeviceWallAndAutoOtaAPIs(t *testing.T) {
	h, st, dataDir := setupTestRouterWithDir(t)

	// 1. Public bootstrap-status NEVER exposes plaintext defaultPassword (security hardening)
	rec, env := doJSON(t, h, http.MethodGet, "/api/v1/auth/bootstrap-status", nil, nil)
	if rec.Code != 200 || env["code"].(float64) != 0 {
		t.Fatalf("bootstrap-status failed: %d %s", rec.Code, rec.Body.String())
	}
	bs := env["data"].(map[string]any)
	if bs["initialized"] != true || bs["setupRequired"] != false || bs["setupTokenRequired"] != false {
		t.Fatalf("expected initialized=true, setupRequired=false, got %+v", bs)
	}
	if _, leaked := bs["defaultPassword"]; leaked {
		t.Fatalf("bootstrap-status must NEVER expose defaultPassword, got %+v", bs)
	}

	// Login as legacy admin -> authenticated profile still reports mustChangePassword == true
	rec, env = doJSON(t, h, http.MethodPost, "/api/v1/auth/login", map[string]string{
		"username": "admin",
		"password": "admin123",
	}, nil)
	loginData := env["data"].(map[string]any)
	adminToken := loginData["token"].(string)
	adminUser := loginData["user"].(map[string]any)
	if adminUser["mustChangePassword"] != true {
		t.Fatalf("expected mustChangePassword=true on initial admin login, got %+v", adminUser)
	}
	adminHdr := map[string]string{"Authorization": "Bearer " + adminToken}

	// Change admin password -> mustChangePassword becomes false
	rec, _ = doJSON(t, h, http.MethodPost, "/api/v1/auth/change-password", map[string]string{
		"oldPassword": "admin123",
		"newPassword": "NewSecurePassword2026!",
	}, adminHdr)
	if rec.Code != 200 {
		t.Fatalf("change-password failed: %s", rec.Body.String())
	}

	rec, env = doJSON(t, h, http.MethodGet, "/api/v1/auth/bootstrap-status", nil, nil)
	bsAfter := env["data"].(map[string]any)
	if bsAfter["initialized"] != true || bsAfter["setupRequired"] != false {
		t.Fatalf("unexpected bootstrap-status after password change: %+v", bsAfter)
	}
	if _, leaked := bsAfter["defaultPassword"]; leaked {
		t.Fatalf("bootstrap-status must NEVER expose defaultPassword, got %+v", bsAfter)
	}
	rec, env = doJSON(t, h, http.MethodGet, "/api/v1/auth/me", nil, adminHdr)
	if env["data"].(map[string]any)["mustChangePassword"] != false {
		t.Fatalf("expected mustChangePassword=false after password change")
	}

	// 2. Out-of-the-box OTA automation config
	rec, env = doJSON(t, h, http.MethodGet, "/api/v1/ota/automation-config", nil, adminHdr)
	if rec.Code != 200 {
		t.Fatalf("get automation-config failed: %s", rec.Body.String())
	}
	autoCfg := env["data"].(map[string]any)
	if autoCfg["githubRepo"] != "PikachuCN/PhoneManagerV2" || autoCfg["autoSyncEnabled"] != true {
		t.Fatalf("unexpected automation-config: %+v", autoCfg)
	}

	rec, env = doJSON(t, h, http.MethodPut, "/api/v1/ota/automation-config", map[string]any{
		"githubRepo":             "PikachuCN/PhoneManagerV2",
		"githubToken":            "ghp_test_pat",
		"autoSyncEnabled":        true,
		"syncIntervalMinutes":    25,
		"autoActivateOnSync":     true,
		"autoUpgradeEnabled":     true,
		"autoUpgradeMode":        "confirm",
		"maxConsecutiveFailures": 3,
	}, adminHdr)
	if rec.Code != 200 || env["data"].(map[string]any)["hasGithubToken"] != true {
		t.Fatalf("put automation-config failed: %s", rec.Body.String())
	}

	// 3. Enroll device -> send HTTP heartbeat with public IP -> verify PublicIPPreference preserves it against CGNAT!
	rec, env = doJSON(t, h, http.MethodPost, "/api/v1/agent/enroll", map[string]any{
		"deviceUuid":       "wall-phone-1",
		"enrollmentToken":  "PM-DEFAULT-ENROLL-2026",
		"model":            "23116PN5BC",
		"agentVersionCode": 20000,
		"agentVersionName": "2.0.0",
	}, nil)
	enrollData := env["data"].(map[string]any)
	devID := uint(enrollData["deviceId"].(float64))
	devSecret := enrollData["deviceSecret"].(string)
	agentHdr := map[string]string{
		"X-Device-UUID":   "wall-phone-1",
		"X-Device-Secret": devSecret,
	}

	rec, _ = doJSON(t, h, http.MethodPost, "/api/v1/agent/heartbeat", map[string]any{
		"heartbeatSeq":  1,
		"batteryLevel":  92,
		"cellularReady": true,
		"publicIp":      "221.183.66.88",
	}, agentHdr)
	if rec.Code != 200 {
		t.Fatalf("heartbeat 1 failed: %s", rec.Body.String())
	}

	// Subsequent heartbeat reporting CGNAT 100.64.5.9 MUST NOT overwrite 221.183.66.88!
	rec, _ = doJSON(t, h, http.MethodPost, "/api/v1/agent/heartbeat", map[string]any{
		"heartbeatSeq":  2,
		"batteryLevel":  91,
		"cellularReady": true,
		"publicIp":      "100.64.5.9",
	}, agentHdr)
	if rec.Code != 200 {
		t.Fatalf("heartbeat 2 failed: %s", rec.Body.String())
	}

	var dbDev model.Device
	st.DB.First(&dbDev, devID)
	if dbDev.PublicIP != "221.183.66.88" || dbDev.PublicIPIsp != "移动 CMNET" {
		t.Fatalf("PublicIPPreference or GeoResolver failed: got ip=%q isp=%q loc=%q", dbDev.PublicIP, dbDev.PublicIPIsp, dbDev.PublicIPLocation)
	}

	// 4. Device Wall & Snapshot endpoints (?token=<jwt> image auth + ETag 304)
	fakeWebP := []byte("RIFF\x14\x00\x00\x00WEBPVP8 demoframe")
	_ = os.MkdirAll(filepath.Join(dataDir, "snapshots"), 0o755)
	_ = os.WriteFile(filepath.Join(dataDir, "snapshots", fmt.Sprintf("%d.webp", devID)), fakeWebP, 0o644)

	rec, env = doJSON(t, h, http.MethodGet, "/api/v1/devices/wall", nil, adminHdr)
	if rec.Code != 200 {
		t.Fatalf("devices/wall failed: %s", rec.Body.String())
	}
	wallData := env["data"].(map[string]any)
	wallList := wallData["list"].([]any)
	card := wallList[0].(map[string]any)
	if len(wallList) != 1 || card["marketName"] != "小米 14" || card["hasSnapshot"] != true {
		t.Fatalf("unexpected devices/wall payload: %+v", wallData)
	}

	snapReq := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/v1/devices/%d/snapshot?token=%s", devID, adminToken), nil)
	snapRec := httptest.NewRecorder()
	h.ServeHTTP(snapRec, snapReq)
	if snapRec.Code != 200 || snapRec.Header().Get("Content-Type") != "image/webp" || string(snapRec.Body.Bytes()) != string(fakeWebP) {
		t.Fatalf("snapshot ?token= fetch failed: code=%d ct=%s", snapRec.Code, snapRec.Header().Get("Content-Type"))
	}
	etag := snapRec.Header().Get("ETag")
	snap304Req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/v1/devices/%d/snapshot?token=%s", devID, adminToken), nil)
	snap304Req.Header.Set("If-None-Match", etag)
	snap304Rec := httptest.NewRecorder()
	h.ServeHTTP(snap304Rec, snap304Req)
	if snap304Rec.Code != http.StatusNotModified {
		t.Fatalf("expected 304 Not Modified with If-None-Match, got %d", snap304Rec.Code)
	}

	// Geo status endpoint
	rec, env = doJSON(t, h, http.MethodGet, "/api/v1/system/geo-status", nil, adminHdr)
	if rec.Code != 200 || env["code"].(float64) != 0 {
		t.Fatalf("geo-status failed: %d %s", rec.Code, rec.Body.String())
	}

	// Test invalid geo upload rejected cleanly
	var mpBuf bytes.Buffer
	mw := multipart.NewWriter(&mpBuf)
	_ = mw.WriteField("kind", "qqwry")
	fw, _ := mw.CreateFormFile("file", "bad.dat")
	_, _ = fw.Write([]byte(base64.StdEncoding.EncodeToString([]byte("not-a-qqwry-file"))))
	_ = mw.Close()
	upReq := httptest.NewRequest(http.MethodPost, "/api/v1/system/geo-upload", &mpBuf)
	upReq.Header.Set("Content-Type", mw.FormDataContentType())
	upReq.Header.Set("Authorization", "Bearer "+adminToken)
	upRec := httptest.NewRecorder()
	h.ServeHTTP(upRec, upReq)
	if upRec.Code != 400 {
		t.Fatalf("expected 400 on invalid qqwry upload, got %d", upRec.Code)
	}
}
