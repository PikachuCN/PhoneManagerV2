package api_test

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/phonemanager/phonemanager-server/internal/app"
	"github.com/phonemanager/phonemanager-server/internal/config"
	"github.com/phonemanager/phonemanager-server/internal/model"
	"github.com/phonemanager/phonemanager-server/internal/ota"
)

func TestStage4UnifiedSigningCloudStorageVersionMgmtAndNotificationAPIs(t *testing.T) {
	h, st, _ := setupTestRouterWithDir(t)

	// Login as admin
	_, env := doJSON(t, h, http.MethodPost, "/api/v1/auth/login", map[string]string{
		"username": "admin",
		"password": "admin123",
	}, nil)
	adminToken := env["data"].(map[string]any)["token"].(string)
	adminHdr := map[string]string{"Authorization": "Bearer " + adminToken}

	// 1. Pure-Go Keystore Generate + Password-Verified Export Backup ZIP + Audit Log
	rec, env := doJSON(t, h, http.MethodPost, "/api/v1/ota/keystore/generate", map[string]any{
		"alias":        "corp_sign_v2",
		"commonName":   "Corp Enterprise",
		"organization": "MCMS",
	}, adminHdr)
	if rec.Code != 200 {
		t.Fatalf("pure-go generate keystore failed: %d %s", rec.Code, rec.Body.String())
	}
	ksData := env["data"].(map[string]any)
	ksChecksum := ksData["signatureChecksum"].(string)
	if ksData["configured"] != true || len(ksChecksum) != 43 {
		t.Fatalf("unexpected keystore info: %+v", ksData)
	}

	// Export with wrong password MUST be rejected (400)
	rec, _ = doJSON(t, h, http.MethodPost, "/api/v1/ota/keystore/export", map[string]any{
		"confirmPassword": "wrong_password",
	}, adminHdr)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on wrong confirmPassword, got %d %s", rec.Code, rec.Body.String())
	}

	// Export with correct password returns valid ZIP containing keystore + certificate.pem + recovery info
	expBody, _ := json.Marshal(map[string]any{"confirmPassword": "admin123"})
	expReq := httptest.NewRequest(http.MethodPost, "/api/v1/ota/keystore/export", bytes.NewReader(expBody))
	expReq.Header.Set("Content-Type", "application/json")
	expReq.Header.Set("Authorization", "Bearer "+adminToken)
	expRec := httptest.NewRecorder()
	h.ServeHTTP(expRec, expReq)
	if expRec.Code != 200 || !strings.Contains(expRec.Header().Get("Content-Type"), "application/zip") {
		t.Fatalf("export keystore failed: status=%d ct=%s body=%s", expRec.Code, expRec.Header().Get("Content-Type"), expRec.Body.String())
	}
	zr, err := zip.NewReader(bytes.NewReader(expRec.Body.Bytes()), int64(expRec.Body.Len()))
	if err != nil {
		t.Fatalf("parse exported backup zip: %v", err)
	}
	zipNames := map[string]bool{}
	for _, f := range zr.File {
		zipNames[f.Name] = true
	}
	for _, want := range []string{"agent-release.keystore", "certificate.pem", "keystore-recovery-info.txt"} {
		if !zipNames[want] {
			t.Fatalf("exported keystore backup zip missing %s", want)
		}
	}

	// Verify backupExportedAt stamped & high-risk audit log persisted
	rec, env = doJSON(t, h, http.MethodGet, "/api/v1/ota/keystore", nil, adminHdr)
	if rec.Code != 200 || env["data"].(map[string]any)["backupExportedAt"] == nil {
		t.Fatalf("expected backupExportedAt stamped after export: %s", rec.Body.String())
	}
	var auditCnt int64
	st.DB.Model(&model.SysAuditLog{}).Where("action = ?", "ota_keystore_export").Count(&auditCnt)
	if auditCnt != 1 {
		t.Fatalf("expected 1 high-risk ota_keystore_export audit log, got %d", auditCnt)
	}

	// 2. S3 Cloud Storage Config + Test + Sync-Cloud
	var s3Mu sync.Mutex
	s3Objs := map[string][]byte{}
	s3Srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodPut:
			b, _ := io.ReadAll(r.Body)
			s3Mu.Lock()
			s3Objs[r.URL.Path] = b
			s3Mu.Unlock()
			w.WriteHeader(http.StatusOK)
		case http.MethodHead:
			s3Mu.Lock()
			_, ok := s3Objs[r.URL.Path]
			s3Mu.Unlock()
			if ok {
				w.WriteHeader(http.StatusOK)
			} else {
				w.WriteHeader(http.StatusNotFound)
			}
		case http.MethodDelete:
			s3Mu.Lock()
			delete(s3Objs, r.URL.Path)
			s3Mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	defer s3Srv.Close()

	rec, env = doJSON(t, h, http.MethodPut, "/api/v1/ota/storage-config", map[string]any{
		"enabled":            true,
		"provider":           "r2",
		"endpoint":           s3Srv.URL,
		"region":             "auto",
		"bucket":             "ota-apks",
		"accessKeyId":        "AK_DEMO",
		"secretAccessKey":    "SK_DEMO",
		"keyPrefix":          "pm/apks",
		"forcePathStyle":     true,
		"accessMode":         "public_cdn",
		"publicBaseUrl":      "https://cdn.corp.example.com",
		"autoUploadOnImport": false,
	}, adminHdr)
	if rec.Code != 200 || env["data"].(map[string]any)["hasSecretAccessKey"] != true {
		t.Fatalf("save storage-config failed: %d %s", rec.Code, rec.Body.String())
	}
	if sec, _ := env["data"].(map[string]any)["secretAccessKey"].(string); sec != "" {
		t.Fatalf("secretAccessKey must be masked in response")
	}

	rec, env = doJSON(t, h, http.MethodPost, "/api/v1/ota/storage-config/test", nil, adminHdr)
	if rec.Code != 200 || env["data"].(map[string]any)["ok"] != true {
		t.Fatalf("test storage-config failed: %d %s", rec.Code, rec.Body.String())
	}

	// 3. Upload Agent APK (autoResign=false first to test manual resign & batch-resign) + Third-Party APK
	uploadAPK := func(fileName string, apkBytes []byte, fields map[string]string) map[string]any {
		var mp bytes.Buffer
		mw := multipart.NewWriter(&mp)
		for k, v := range fields {
			_ = mw.WriteField(k, v)
		}
		fw, _ := mw.CreateFormFile("file", fileName)
		_, _ = fw.Write(apkBytes)
		_ = mw.Close()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/ota/releases", &mp)
		req.Header.Set("Content-Type", mw.FormDataContentType())
		req.Header.Set("Authorization", "Bearer "+adminToken)
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		if rr.Code != 200 {
			t.Fatalf("upload %s failed: %d %s", fileName, rr.Code, rr.Body.String())
		}
		var m map[string]any
		_ = json.Unmarshal(rr.Body.Bytes(), &m)
		return m["data"].(map[string]any)
	}

	rel1 := uploadAPK("agent-old.apk", makeMiniAgentAPK(t, "com.mcms.phonemanager.agent", "2.1.0", 20100), map[string]string{
		"channel":    "stable",
		"autoResign": "false",
	})
	rel1ID := uint(rel1["id"].(float64))
	if rel1["signatureMatched"] != false {
		t.Fatalf("expected signatureMatched=false when autoResign=false")
	}

	rel2 := uploadAPK("agent-new.apk", makeMiniAgentAPK(t, "com.mcms.phonemanager.agent", "2.2.0", 20200), map[string]string{
		"channel": "stable",
	})
	rel2ID := uint(rel2["id"].(float64))
	if rel2["signedByServer"] != true || rel2["signatureMatched"] != true || rel2["signatureChecksum"] != ksChecksum {
		t.Fatalf("expected auto-resigned Agent APK matching keystore: %+v", rel2)
	}

	rel3 := uploadAPK("biz.apk", makeMiniAgentAPK(t, "com.corp.crm", "1.5.0", 150), map[string]string{
		"channel":             "stable",
		"externalDownloadUrl": "https://cdn.corp.example.com/crm-1.5.0.apk",
	})
	if rel3["isAgentPackage"] != false || rel3["signedByServer"] != false || rel3["effectiveDownloadUrl"] != "https://cdn.corp.example.com/crm-1.5.0.apk" {
		t.Fatalf("unexpected third-party release: %+v", rel3)
	}

	// Filter releases by packageScope & keyword
	rec, env = doJSON(t, h, http.MethodGet, "/api/v1/ota/releases?packageScope=third_party&keyword=crm", nil, adminHdr)
	if rec.Code != 200 || len(env["data"].([]any)) != 1 {
		t.Fatalf("expected 1 filtered third-party release, got %d %s", rec.Code, rec.Body.String())
	}

	// Single resign & batch-resign
	rec, env = doJSON(t, h, http.MethodPost, fmt.Sprintf("/api/v1/ota/releases/%d/resign", rel1ID), nil, adminHdr)
	if rec.Code != 200 || env["data"].(map[string]any)["signatureMatched"] != true {
		t.Fatalf("resign release #%d failed: %d %s", rel1ID, rec.Code, rec.Body.String())
	}
	rec, env = doJSON(t, h, http.MethodPost, "/api/v1/ota/releases/batch-resign", map[string]any{"includeThirdParty": false}, adminHdr)
	if rec.Code != 200 || env["data"].(map[string]any)["total"].(float64) != 0 {
		t.Fatalf("expected 0 remaining mismatched agent packages: %d %s", rec.Code, rec.Body.String())
	}

	// Update release metadata
	rec, env = doJSON(t, h, http.MethodPut, fmt.Sprintf("/api/v1/ota/releases/%d", rel2ID), map[string]any{
		"releaseNotes": "Enterprise unified release",
	}, adminHdr)
	if rec.Code != 200 || env["data"].(map[string]any)["releaseNotes"] != "Enterprise unified release" {
		t.Fatalf("update release meta failed: %d %s", rec.Code, rec.Body.String())
	}

	// Sync rel2 to cloud storage + activate
	rec, env = doJSON(t, h, http.MethodPost, fmt.Sprintf("/api/v1/ota/releases/%d/sync-cloud", rel2ID), nil, adminHdr)
	if rec.Code != 200 || env["data"].(map[string]any)["cloudSyncStatus"] != "synced" {
		t.Fatalf("sync-cloud failed: %d %s", rec.Code, rec.Body.String())
	}
	cloudURL := env["data"].(map[string]any)["effectiveDownloadUrl"].(string)
	if !strings.HasPrefix(cloudURL, "https://cdn.corp.example.com/pm/apks/") {
		t.Fatalf("unexpected synced CDN URL: %q", cloudURL)
	}
	rec, _ = doJSON(t, h, http.MethodPost, fmt.Sprintf("/api/v1/ota/releases/%d/activate", rel2ID), nil, adminHdr)
	if rec.Code != 200 {
		t.Fatalf("activate rel2 failed: %d %s", rec.Code, rec.Body.String())
	}

	// Verify /api/v1/ota/dashboard enriches activeReleases with signatureMatched & effectiveDownloadUrl
	rec, env = doJSON(t, h, http.MethodGet, "/api/v1/ota/dashboard", nil, adminHdr)
	if rec.Code != 200 {
		t.Fatalf("GET /ota/dashboard failed: %d %s", rec.Code, rec.Body.String())
	}
	dashActives := env["data"].(map[string]any)["activeReleases"].([]any)
	if len(dashActives) != 1 {
		t.Fatalf("expected 1 active release in dashboard, got %d", len(dashActives))
	}
	da0 := dashActives[0].(map[string]any)
	if da0["signatureMatched"] != true || da0["effectiveDownloadUrl"] != cloudURL || da0["localDownloadUrl"] == "" {
		t.Fatalf("expected dashboard activeReleases enriched (signatureMatched=true, cloudURL), got %+v", da0)
	}

	// 4. Agent latest-apk (dual URLs) & download-latest (302 cloud vs ?source=local stream)
	rec, env = doJSON(t, h, http.MethodGet, "/api/v1/agent/latest-apk?currentVersionCode=20000", nil, nil)
	if rec.Code != 200 {
		t.Fatalf("latest-apk failed: %d %s", rec.Code, rec.Body.String())
	}
	lat := env["data"].(map[string]any)
	if lat["downloadUrl"] != cloudURL || lat["fallbackDownloadUrl"] != lat["localDownloadUrl"] || lat["localDownloadUrl"] == "" {
		t.Fatalf("unexpected latest-apk dual URLs: %+v", lat)
	}

	// Default download-latest redirects 302 to cloud URL
	dlCloudReq := httptest.NewRequest(http.MethodGet, "/api/v1/agent/download-latest", nil)
	dlCloudRec := httptest.NewRecorder()
	h.ServeHTTP(dlCloudRec, dlCloudReq)
	if dlCloudRec.Code != http.StatusFound || dlCloudRec.Header().Get("Location") != cloudURL {
		t.Fatalf("expected 302 to cloud URL %q, got %d loc=%q", cloudURL, dlCloudRec.Code, dlCloudRec.Header().Get("Location"))
	}

	// ?source=local streams local resigned APK directly
	dlLocalReq := httptest.NewRequest(http.MethodGet, "/api/v1/agent/download-latest?source=local", nil)
	dlLocalRec := httptest.NewRecorder()
	h.ServeHTTP(dlLocalRec, dlLocalReq)
	if dlLocalRec.Code != http.StatusOK || dlLocalRec.Header().Get("Content-Type") != "application/vnd.android.package-archive" {
		t.Fatalf("expected 200 APK stream for ?source=local, got %d ct=%q", dlLocalRec.Code, dlLocalRec.Header().Get("Content-Type"))
	}

	// 5. Enterprise QR downloadSource (auto -> cloud, local -> local) & signatureMatched
	rec, env = doJSON(t, h, http.MethodPost, "/api/v1/enrollment-tokens/enterprise-qr", map[string]any{
		"serverUrl":      "https://pm.corp.local",
		"downloadSource": "auto",
	}, adminHdr)
	if rec.Code != 200 {
		t.Fatalf("enterprise-qr auto failed: %d %s", rec.Code, rec.Body.String())
	}
	qrAuto := env["data"].(map[string]any)
	if qrAuto["downloadSourceUsed"] != "cloud" || qrAuto["downloadUrl"] != cloudURL || qrAuto["signatureMatched"] != true {
		t.Fatalf("unexpected enterprise-qr auto result: %+v", qrAuto)
	}

	rec, env = doJSON(t, h, http.MethodPost, "/api/v1/enrollment-tokens/enterprise-qr", map[string]any{
		"serverUrl":      "https://pm.corp.local",
		"downloadSource": "local",
	}, adminHdr)
	if rec.Code != 200 {
		t.Fatalf("enterprise-qr local failed: %d %s", rec.Code, rec.Body.String())
	}
	qrLocal := env["data"].(map[string]any)
	if qrLocal["downloadSourceUsed"] != "local" || qrLocal["downloadUrl"] != qrLocal["localDownloadUrl"] || qrLocal["cloudDownloadUrl"] != cloudURL {
		t.Fatalf("unexpected enterprise-qr local result: %+v", qrLocal)
	}

	// 6. Cleanup old inactive releases keeps active rel2 intact
	rec, env = doJSON(t, h, http.MethodPost, "/api/v1/ota/releases/cleanup", map[string]any{
		"keepCount":    1,
		"packageScope": "agent",
		"deleteCloud":  false,
	}, adminHdr)
	if rec.Code != 200 || env["data"].(map[string]any)["deletedCount"].(float64) != 1 {
		t.Fatalf("cleanup releases unexpected: %d %s", rec.Code, rec.Body.String())
	}

	// 7. GitHub release picker & import by tag APIs
	var ghURL string
	ghAPK := makeMiniAgentAPK(t, "com.mcms.phonemanager.agent", "2.6.0", 20600)
	ghSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/PikachuCN/PhoneManagerV2/releases":
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{
					"tag_name":     "v2.6.0",
					"name":         "v2.6.0",
					"body":         "picker release",
					"prerelease":   false,
					"published_at": "2026-12-27T12:00:00Z",
					"html_url":     "https://github.com/PikachuCN/PhoneManagerV2/releases/tag/v2.6.0",
					"assets": []map[string]any{
						{"name": "PhoneManager-Agent-v2.6.0.apk", "size": len(ghAPK), "browser_download_url": ghURL + "/apk"},
					},
				},
			})
		case "/repos/PikachuCN/PhoneManagerV2/releases/tags/v2.6.0":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tag_name": "v2.6.0",
				"name":     "v2.6.0",
				"body":     "picker release",
				"html_url": "https://github.com/PikachuCN/PhoneManagerV2/releases/tag/v2.6.0",
				"assets": []map[string]any{
					{"name": "PhoneManager-Agent-v2.6.0.apk", "size": len(ghAPK), "browser_download_url": ghURL + "/apk"},
				},
			})
		case "/apk":
			_, _ = w.Write(ghAPK)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer ghSrv.Close()
	ghURL = ghSrv.URL

	_, _ = doJSON(t, h, http.MethodPut, "/api/v1/ota/automation-config", ota.AutomationConfig{
		GitHubRepo:          "PikachuCN/PhoneManagerV2",
		GitHubAPIBase:       ghSrv.URL,
		AutoSyncEnabled:     true,
		SyncIntervalMinutes: 30,
	}, adminHdr)

	rec, env = doJSON(t, h, http.MethodGet, "/api/v1/ota/github/releases?perPage=10", nil, adminHdr)
	if rec.Code != 200 || len(env["data"].([]any)) != 1 {
		t.Fatalf("GET /ota/github/releases failed: %d %s", rec.Code, rec.Body.String())
	}
	rec, env = doJSON(t, h, http.MethodPost, "/api/v1/ota/github/import", map[string]any{
		"tagName":      "v2.6.0",
		"channel":      "beta",
		"autoActivate": false,
	}, adminHdr)
	if rec.Code != 200 || len(env["data"].(map[string]any)["imported"].([]any)) != 1 {
		t.Fatalf("POST /ota/github/import failed: %d %s", rec.Code, rec.Body.String())
	}

	// 8. Remote Config Catalog contains the 3 notification.* keys
	rec, env = doJSON(t, h, http.MethodGet, "/api/v1/remote-configs/catalog", nil, adminHdr)
	if rec.Code != 200 {
		t.Fatalf("GET /remote-configs/catalog failed: %d", rec.Code)
	}
	catMap := map[string]string{}
	for _, item := range env["data"].([]any) {
		m := item.(map[string]any)
		catMap[m["key"].(string)] = m["defaultValue"].(string)
	}
	if catMap["notification.titleTemplate"] != "PhoneManager · {mode}" ||
		catMap["notification.bodyTemplate"] != "{status} · {network}" ||
		catMap["notification.channelName"] != "PhoneManager 企业托管服务" {
		t.Fatalf("missing or wrong notification.* catalog defaults: %+v", catMap)
	}

	// 9. Agent Enroll returns name/deviceName, assetCode, groupName
	rec, env = doJSON(t, h, http.MethodPost, "/api/v1/agent/enroll", map[string]any{
		"deviceUuid":      "enroll-meta-uuid-1",
		"enrollmentToken": "PM-DEFAULT-ENROLL-2026",
		"name":            "深圳客服机-01",
		"model":           "Pixel 9a",
	}, nil)
	if rec.Code != 200 {
		t.Fatalf("agent enroll failed: %d %s", rec.Code, rec.Body.String())
	}
	ed := env["data"].(map[string]any)
	if ed["name"] != "深圳客服机-01" || ed["deviceName"] != "深圳客服机-01" || ed["groupName"] != "默认分组" {
		t.Fatalf("unexpected enroll metadata: %+v", ed)
	}
}

func TestAppBootAutoInitializesEnterpriseKeystore(t *testing.T) {
	dir := t.TempDir()
	cfg := config.Default()
	cfg.Server.DataDir = dir
	cfg.Server.GinMode = "test"
	cfg.Database.Driver = "sqlite"
	cfg.Database.DSN = filepath.Join(dir, "boot.db")
	cfg.Socks5.Enabled = false

	rt, err := app.Boot(app.BootOptions{
		Cfg:                 cfg,
		SkipNetworkSummary:  true,
		SkipBackgroundSched: true,
	})
	if err != nil {
		t.Fatalf("app.Boot failed: %v", err)
	}
	defer rt.Shutdown()

	ksInfo := rt.OtaSvc.GetKeystoreInfo()
	if !ksInfo.Configured || !ksInfo.AutoGenerated || len(ksInfo.SignatureChecksum) != 43 {
		t.Fatalf("expected app.Boot to auto-initialize enterprise keystore, got %+v", ksInfo)
	}
}

func TestListOtaReleasesRBACForRemoteWebAdb(t *testing.T) {
	h, _, _ := setupTestRouterWithDir(t)

	// Login as admin
	rec, env := doJSON(t, h, http.MethodPost, "/api/v1/auth/login", map[string]string{
		"username": "admin",
		"password": "admin123",
	}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("admin login failed: %d %s", rec.Code, rec.Body.String())
	}
	adminToken := env["data"].(map[string]any)["token"].(string)
	adminHdr := map[string]string{"Authorization": "Bearer " + adminToken}

	// Upload one Agent APK so GET /api/v1/ota/releases?packageScope=agent returns concrete data
	var mp bytes.Buffer
	mw := multipart.NewWriter(&mp)
	_ = mw.WriteField("channel", "stable")
	fw, _ := mw.CreateFormFile("file", "agent-rescue.apk")
	_, _ = fw.Write(makeMiniAgentAPK(t, "com.mcms.phonemanager.agent", "3.0.7", 30007))
	_ = mw.Close()
	upReq := httptest.NewRequest(http.MethodPost, "/api/v1/ota/releases", &mp)
	upReq.Header.Set("Content-Type", mw.FormDataContentType())
	upReq.Header.Set("Authorization", "Bearer "+adminToken)
	upRec := httptest.NewRecorder()
	h.ServeHTTP(upRec, upReq)
	if upRec.Code != http.StatusOK {
		t.Fatalf("upload agent apk failed: %d %s", upRec.Code, upRec.Body.String())
	}

	// Create a role with ONLY device:webadb:remote permission
	rec, env = doJSON(t, h, http.MethodPost, "/api/v1/roles", map[string]any{
		"code":            "remote_webadb_only",
		"name":            "仅远程WebADB角色",
		"dataScope":       "all",
		"permissionCodes": []string{"device:webadb:remote"},
	}, adminHdr)
	if rec.Code != http.StatusOK {
		t.Fatalf("create remote_webadb_only role failed: %d %s", rec.Code, rec.Body.String())
	}
	webAdbRoleID := uint(env["data"].(map[string]any)["id"].(float64))

	rec, _ = doJSON(t, h, http.MethodPost, "/api/v1/users", map[string]any{
		"username": "webadb_rescue_user",
		"password": "password123",
		"roleIds":  []uint{webAdbRoleID},
	}, adminHdr)
	if rec.Code != http.StatusOK {
		t.Fatalf("create webadb_rescue_user failed: %d %s", rec.Code, rec.Body.String())
	}

	rec, env = doJSON(t, h, http.MethodPost, "/api/v1/auth/login", map[string]string{
		"username": "webadb_rescue_user",
		"password": "password123",
	}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("webadb_rescue_user login failed: %d %s", rec.Code, rec.Body.String())
	}
	webAdbToken := env["data"].(map[string]any)["token"].(string)
	webAdbHdr := map[string]string{"Authorization": "Bearer " + webAdbToken}

	// Role with ONLY device:webadb:remote MUST be allowed to list OTA releases (200)
	rec, env = doJSON(t, h, http.MethodGet, "/api/v1/ota/releases?packageScope=agent", nil, webAdbHdr)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for device:webadb:remote on GET /api/v1/ota/releases, got %d %s", rec.Code, rec.Body.String())
	}
	releases, ok := env["data"].([]any)
	if !ok || len(releases) != 1 {
		t.Fatalf("expected 1 agent release returned, got %d %s", rec.Code, rec.Body.String())
	}

	// Still must NOT be allowed to push OTA without ota:push (403)
	rec, _ = doJSON(t, h, http.MethodPost, "/api/v1/ota/push", map[string]any{"releaseId": 1}, webAdbHdr)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for device:webadb:remote on POST /api/v1/ota/push, got %d %s", rec.Code, rec.Body.String())
	}

	// Create a role without any of ota:view / ota:push / device:usb:provision / device:webadb:remote
	rec, env = doJSON(t, h, http.MethodPost, "/api/v1/roles", map[string]any{
		"code":            "plain_device_viewer",
		"name":            "仅设备列表只读",
		"dataScope":       "all",
		"permissionCodes": []string{"device:list"},
	}, adminHdr)
	if rec.Code != http.StatusOK {
		t.Fatalf("create plain_device_viewer role failed: %d %s", rec.Code, rec.Body.String())
	}
	viewerRoleID := uint(env["data"].(map[string]any)["id"].(float64))

	rec, _ = doJSON(t, h, http.MethodPost, "/api/v1/users", map[string]any{
		"username": "plain_viewer_user",
		"password": "password123",
		"roleIds":  []uint{viewerRoleID},
	}, adminHdr)
	if rec.Code != http.StatusOK {
		t.Fatalf("create plain_viewer_user failed: %d %s", rec.Code, rec.Body.String())
	}

	rec, env = doJSON(t, h, http.MethodPost, "/api/v1/auth/login", map[string]string{
		"username": "plain_viewer_user",
		"password": "password123",
	}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("plain_viewer_user login failed: %d %s", rec.Code, rec.Body.String())
	}
	viewerToken := env["data"].(map[string]any)["token"].(string)
	viewerHdr := map[string]string{"Authorization": "Bearer " + viewerToken}

	// Role without relevant permissions MUST still be blocked with 403
	rec, _ = doJSON(t, h, http.MethodGet, "/api/v1/ota/releases", nil, viewerHdr)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for plain_device_viewer on GET /api/v1/ota/releases, got %d %s", rec.Code, rec.Body.String())
	}
}
