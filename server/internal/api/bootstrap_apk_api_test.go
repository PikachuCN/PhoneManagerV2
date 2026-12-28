package api_test

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/phonemanager/phonemanager-server/internal/model"
	"github.com/phonemanager/phonemanager-server/internal/ota"
)

func uploadTestAgentAPK(t *testing.T, h http.Handler, adminToken, fileName, verName string, verCode int) map[string]any {
	t.Helper()
	var mp bytes.Buffer
	mw := multipart.NewWriter(&mp)
	_ = mw.WriteField("channel", "stable")
	fw, err := mw.CreateFormFile("file", fileName)
	if err != nil {
		t.Fatalf("CreateFormFile: %v", err)
	}
	_, _ = fw.Write(makeMiniAgentAPK(t, ota.AgentPackageName, verName, verCode))
	_ = mw.Close()

	req := httptest.NewRequest(http.MethodPost, "/api/v1/ota/releases", &mp)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("Authorization", "Bearer "+adminToken)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("upload %s failed: %d %s", fileName, rec.Code, rec.Body.String())
	}
	var env map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &env)
	return env["data"].(map[string]any)
}

func TestBootstrapAPKAPIsEndToEndWeChatGuideAndRBAC(t *testing.T) {
	h, st, dir := setupTestRouterWithDir(t)
	adminToken := loginAdminToken(t, h)
	adminHdr := map[string]string{"Authorization": "Bearer " + adminToken}

	// 1. Upload & activate Agent APK
	relData := uploadTestAgentAPK(t, h, adminToken, "agent-2.4.0.apk", "2.4.0", 20400)
	relID := uint(relData["id"].(float64))
	rec, _ := doJSON(t, h, http.MethodPost, fmt.Sprintf("/api/v1/ota/releases/%d/activate", relID), nil, adminHdr)
	if rec.Code != 200 {
		t.Fatalf("activate agent failed: %d %s", rec.Code, rec.Body.String())
	}

	var baseRel model.ApkRelease
	if err := st.DB.First(&baseRel, relID).Error; err != nil {
		t.Fatalf("load base release: %v", err)
	}
	baseBytesBefore, err := os.ReadFile(baseRel.FilePath)
	if err != nil {
		t.Fatalf("read base apk: %v", err)
	}
	baseSumBefore := sha256.Sum256(baseBytesBefore)

	// 2. Configure global admin password via remote-configs API
	rec, _ = doJSON(t, h, http.MethodPost, "/api/v1/remote-configs", map[string]any{
		"groupId": 0,
		"cfgKey":  "security.opsPasswordRequired",
		"value":   "true",
	}, adminHdr)
	if rec.Code != 200 {
		t.Fatalf("enable opsPasswordRequired failed: %d %s", rec.Code, rec.Body.String())
	}
	rec, env := doJSON(t, h, http.MethodPost, "/api/v1/remote-configs", map[string]any{
		"groupId": 0,
		"cfgKey":  "security.opsPassword",
		"value":   "GlobalAdmin#2026",
	}, adminHdr)
	if rec.Code != 200 {
		t.Fatalf("set opsPassword failed: %d %s", rec.Code, rec.Body.String())
	}
	globalOpsHash := env["data"].(map[string]any)["value"].(string)

	// 3. GET /api/v1/ota/bootstrap/preset
	rec, env = doJSON(t, h, http.MethodGet, "/api/v1/ota/bootstrap/preset", nil, adminHdr)
	if rec.Code != 200 || env["code"].(float64) != 0 {
		t.Fatalf("GET /ota/bootstrap/preset failed: %d %s", rec.Code, rec.Body.String())
	}
	presetResp := env["data"].(map[string]any)
	for _, field := range []string{
		"preset",
		"detectedLanUrls",
		"detectedExternalUrl",
		"recommendedServerUrls",
		"hasGlobalOpsPassword",
		"globalOpsPasswordRequired",
	} {
		if _, ok := presetResp[field]; !ok {
			t.Fatalf("GET /ota/bootstrap/preset missing field %q: %+v", field, presetResp)
		}
	}
	if presetResp["hasGlobalOpsPassword"] != true || presetResp["globalOpsPasswordRequired"] != true {
		t.Fatalf("expected global ops password active, got %+v", presetResp)
	}

	// 4. PUT /api/v1/ota/bootstrap/preset
	rec, env = doJSON(t, h, http.MethodPut, "/api/v1/ota/bootstrap/preset", map[string]any{
		"releaseId":          0,
		"serverUrls":         []string{"http://192.168.88.10:5000/", "https://pm.corp.example.com/"},
		"preferLan":          true,
		"tokenId":            1,
		"includeOpsPassword": true,
		"linkExpireMinutes":  45,
		"linkMaxDownloads":   5,
		"fileNamePrefix":     "CorpPhone",
	}, adminHdr)
	if rec.Code != 200 {
		t.Fatalf("PUT /ota/bootstrap/preset failed: %d %s", rec.Code, rec.Body.String())
	}
	savedPreset := env["data"].(map[string]any)
	if savedPreset["linkExpireMinutes"].(float64) != 45 || savedPreset["fileNamePrefix"] != "CorpPhone" {
		t.Fatalf("unexpected saved preset: %+v", savedPreset)
	}

	// Reload preset and verify persistence
	rec, env = doJSON(t, h, http.MethodGet, "/api/v1/ota/bootstrap/preset", nil, adminHdr)
	if rec.Code != 200 {
		t.Fatalf("reload preset failed: %d", rec.Code)
	}
	reloadedPreset := env["data"].(map[string]any)["preset"].(map[string]any)
	if reloadedPreset["fileNamePrefix"] != "CorpPhone" || reloadedPreset["linkExpireMinutes"].(float64) != 45 {
		t.Fatalf("reloaded preset mismatch: %+v", reloadedPreset)
	}

	// 5. POST /api/v1/ota/bootstrap/download (direct binary download + headers + signature + no plaintext)
	dlBody, _ := json.Marshal(map[string]any{
		"releaseId":          0,
		"serverUrls":         []string{"http://192.168.88.10:5000", "https://pm.corp.example.com"},
		"preferLan":          true,
		"includeOpsPassword": true,
		"fileNamePrefix":     "CorpPhone",
	})
	dlReq := httptest.NewRequest(http.MethodPost, "/api/v1/ota/bootstrap/download", bytes.NewReader(dlBody))
	dlReq.Header.Set("Content-Type", "application/json")
	dlReq.Header.Set("Authorization", "Bearer "+adminToken)
	dlRec := httptest.NewRecorder()
	h.ServeHTTP(dlRec, dlReq)

	if dlRec.Code != http.StatusOK {
		t.Fatalf("POST /ota/bootstrap/download failed: %d %s", dlRec.Code, dlRec.Body.String())
	}
	if dlRec.Header().Get("Content-Type") != "application/vnd.android.package-archive" {
		t.Fatalf("unexpected Content-Type: %q", dlRec.Header().Get("Content-Type"))
	}
	if !strings.Contains(dlRec.Header().Get("Content-Disposition"), "CorpPhone-v2.4.0-preconfig.apk") {
		t.Fatalf("unexpected Content-Disposition: %q", dlRec.Header().Get("Content-Disposition"))
	}
	if dlRec.Header().Get("Cache-Control") != "no-store" ||
		len(dlRec.Header().Get("X-Apk-Sha256")) != 64 ||
		len(dlRec.Header().Get("X-Apk-Signature-Checksum")) != 43 ||
		dlRec.Header().Get("X-Apk-Version-Name") != "2.4.0" ||
		dlRec.Header().Get("X-Apk-Version-Code") != "20400" {
		t.Fatalf("missing or invalid download headers: %+v", dlRec.Header())
	}

	apkBytes := dlRec.Body.Bytes()
	if bytes.Contains(apkBytes, []byte("GlobalAdmin#2026")) {
		t.Fatalf("plaintext admin password leaked in downloaded APK")
	}
	sigInfo, err := ota.ExtractAPKSigningInfoBytes(apkBytes)
	if err != nil || len(sigInfo.Schemes) != 3 || sigInfo.SignatureChecksum != dlRec.Header().Get("X-Apk-Signature-Checksum") {
		t.Fatalf("downloaded APK signature verification failed: info=%+v err=%v", sigInfo, err)
	}
	zr, err := zip.NewReader(bytes.NewReader(apkBytes), int64(len(apkBytes)))
	if err != nil {
		t.Fatalf("open downloaded APK zip: %v", err)
	}
	var payloadRaw []byte
	for _, f := range zr.File {
		if f.Name == ota.BootstrapAssetPath {
			rc, _ := f.Open()
			payloadRaw, _ = io.ReadAll(rc)
			_ = rc.Close()
		}
	}
	var payload ota.APKBootstrapPayload
	if err := json.Unmarshal(payloadRaw, &payload); err != nil {
		t.Fatalf("parse assets/pm_bootstrap.json from downloaded APK: %v", err)
	}
	if payload.SchemaVersion != 1 || payload.OpsPasswordHash != globalOpsHash || payload.EnrollmentToken != "PM-DEFAULT-ENROLL-2026" || !payload.PreferLan || len(payload.ServerUrls) != 2 {
		t.Fatalf("unexpected injected payload: %+v", payload)
	}

	// Verify base APK on disk untouched
	baseBytesAfter, _ := os.ReadFile(baseRel.FilePath)
	if sha256.Sum256(baseBytesAfter) != baseSumBefore {
		t.Fatalf("base ApkRelease file was modified during download!")
	}

	// 6. POST /api/v1/ota/bootstrap/links
	rec, env = doJSON(t, h, http.MethodPost, "/api/v1/ota/bootstrap/links", map[string]any{
		"releaseId":         0,
		"serverUrls":        []string{"http://192.168.88.10:5000", "https://pm.corp.example.com"},
		"preferLan":         true,
		"customOpsPassword": "TempQrPass!99",
		"expireMinutes":     20,
		"maxDownloads":      2,
	}, adminHdr)
	if rec.Code != 200 || env["code"].(float64) != 0 {
		t.Fatalf("POST /ota/bootstrap/links failed: %d %s", rec.Code, rec.Body.String())
	}
	linkData := env["data"].(map[string]any)
	for _, field := range []string{
		"token", "fileName", "fileSize", "sha256", "signatureChecksum",
		"releaseId", "versionName", "versionCode", "serverUrls", "preferLan",
		"tokenId", "tokenName", "groupName", "hasOpsPassword",
		"downloadCount", "maxDownloads", "downloadPath",
		"lanDownloadUrl", "externalDownloadUrl", "expiresAt", "createdBy", "createdAt",
	} {
		if _, ok := linkData[field]; !ok {
			t.Fatalf("BootstrapDownloadLink missing field %q: %+v", field, linkData)
		}
	}
	dlToken := linkData["token"].(string)
	dlPath := linkData["downloadPath"].(string)
	if dlPath != "/api/v1/agent/bootstrap-download/"+dlToken {
		t.Fatalf("unexpected downloadPath: %q", dlPath)
	}
	if linkData["lanDownloadUrl"] != "http://192.168.88.10:5000"+dlPath ||
		linkData["externalDownloadUrl"] != "https://pm.corp.example.com"+dlPath {
		t.Fatalf("unexpected LAN/External download URLs: lan=%v ext=%v", linkData["lanDownloadUrl"], linkData["externalDownloadUrl"])
	}
	if strings.Contains(rec.Body.String(), "TempQrPass!99") {
		t.Fatalf("custom plaintext password leaked in create link response")
	}

	// 7. GET /api/v1/ota/bootstrap/links
	rec, env = doJSON(t, h, http.MethodGet, "/api/v1/ota/bootstrap/links", nil, adminHdr)
	if rec.Code != 200 || len(env["data"].([]any)) != 1 {
		t.Fatalf("GET /ota/bootstrap/links unexpected: %d %s", rec.Code, rec.Body.String())
	}

	// 8. Public GET /api/v1/agent/bootstrap-download/:token — WeChat UA guide page (must NOT consume quota!)
	wxReq := httptest.NewRequest(http.MethodGet, dlPath, nil)
	wxReq.Header.Set("User-Agent", "Mozilla/5.0 (Linux; Android 14) MicroMessenger/8.0.49")
	wxRec := httptest.NewRecorder()
	h.ServeHTTP(wxRec, wxReq)
	if wxRec.Code != http.StatusOK || !strings.Contains(wxRec.Header().Get("Content-Type"), "text/html") || wxRec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("WeChat guide page failed: code=%d ct=%q cc=%q", wxRec.Code, wxRec.Header().Get("Content-Type"), wxRec.Header().Get("Cache-Control"))
	}
	if !strings.Contains(wxRec.Body.String(), "在默认浏览器中打开") || !strings.Contains(wxRec.Body.String(), "?raw=1") {
		t.Fatalf("WeChat guide HTML missing expected guidance or ?raw=1 button")
	}

	// Verify downloadCount is still 0 after WeChat guide visit
	rec, env = doJSON(t, h, http.MethodGet, "/api/v1/ota/bootstrap/links", nil, adminHdr)
	if env["data"].([]any)[0].(map[string]any)["downloadCount"].(float64) != 0 {
		t.Fatalf("WeChat guide page must NOT increment downloadCount")
	}

	// 9. WeChat UA with ?raw=1 downloads APK (download #1 of 2)
	wxRawReq := httptest.NewRequest(http.MethodGet, dlPath+"?raw=1", nil)
	wxRawReq.Header.Set("User-Agent", "Mozilla/5.0 (Linux; Android 14) MicroMessenger/8.0.49")
	wxRawRec := httptest.NewRecorder()
	h.ServeHTTP(wxRawRec, wxRawReq)
	if wxRawRec.Code != http.StatusOK || wxRawRec.Header().Get("Content-Type") != "application/vnd.android.package-archive" || wxRawRec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("WeChat ?raw=1 download failed: code=%d ct=%q", wxRawRec.Code, wxRawRec.Header().Get("Content-Type"))
	}
	if bytes.Contains(wxRawRec.Body.Bytes(), []byte("TempQrPass!99")) {
		t.Fatalf("custom plaintext password leaked in QR downloaded APK")
	}

	// 10. Normal browser downloads APK (download #2 of 2)
	browserReq := httptest.NewRequest(http.MethodGet, dlPath, nil)
	browserReq.Header.Set("User-Agent", "Mozilla/5.0 (Linux; Android 14) Chrome/126.0.0.0 Mobile Safari/537.36")
	browserRec := httptest.NewRecorder()
	h.ServeHTTP(browserRec, browserReq)
	if browserRec.Code != http.StatusOK || browserRec.Header().Get("Content-Type") != "application/vnd.android.package-archive" {
		t.Fatalf("browser download #2 failed: code=%d", browserRec.Code)
	}

	// 11. Download #3 exceeds maxDownloads=2 -> HTTP 410 Gone
	exceedReq := httptest.NewRequest(http.MethodGet, dlPath, nil)
	exceedRec := httptest.NewRecorder()
	h.ServeHTTP(exceedRec, exceedReq)
	if exceedRec.Code != http.StatusGone {
		t.Fatalf("expected HTTP 410 when maxDownloads exhausted, got %d %s", exceedRec.Code, exceedRec.Body.String())
	}

	// 12. DELETE /api/v1/ota/bootstrap/links/:token revokes & removes temp file
	tmpFile := filepath.Join(dir, "tmp-bootstrap", dlToken+".apk")
	if _, err := os.Stat(tmpFile); err != nil {
		t.Fatalf("expected temp APK file %s to exist before revoke", tmpFile)
	}
	rec, _ = doJSON(t, h, http.MethodDelete, "/api/v1/ota/bootstrap/links/"+dlToken, nil, adminHdr)
	if rec.Code != http.StatusOK {
		t.Fatalf("DELETE link failed: %d %s", rec.Code, rec.Body.String())
	}
	if _, err := os.Stat(tmpFile); !os.IsNotExist(err) {
		t.Fatalf("expected temp APK file deleted on revoke, err=%v", err)
	}
	afterRevokeRec := httptest.NewRecorder()
	h.ServeHTTP(afterRevokeRec, httptest.NewRequest(http.MethodGet, dlPath, nil))
	if afterRevokeRec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 after revoke, got %d", afterRevokeRec.Code)
	}

	// 13. RBAC permission & DataScope enforcement
	grp2 := model.DeviceGroup{Code: "restricted", Name: "受限组"}
	st.DB.Create(&grp2)
	rec, env = doJSON(t, h, http.MethodPost, "/api/v1/roles", map[string]any{
		"code":            "ota_viewer_only",
		"name":            "仅查看OTA",
		"dataScope":       "custom_groups",
		"permissionCodes": []string{"ota:view"},
		"groupIds":        []uint{grp2.ID},
	}, adminHdr)
	if rec.Code != 200 {
		t.Fatalf("create viewer role failed: %s", rec.Body.String())
	}
	viewerRoleID := uint(env["data"].(map[string]any)["id"].(float64))
	rec, _ = doJSON(t, h, http.MethodPost, "/api/v1/users", map[string]any{
		"username": "ota_viewer",
		"password": "password123",
		"roleIds":  []uint{viewerRoleID},
	}, adminHdr)
	if rec.Code != 200 {
		t.Fatalf("create viewer user failed: %s", rec.Body.String())
	}
	_, env = doJSON(t, h, http.MethodPost, "/api/v1/auth/login", map[string]string{
		"username": "ota_viewer",
		"password": "password123",
	}, nil)
	viewerHdr := map[string]string{"Authorization": "Bearer " + env["data"].(map[string]any)["token"].(string)}

	// ota:view CAN read preset & links
	rec, _ = doJSON(t, h, http.MethodGet, "/api/v1/ota/bootstrap/preset", nil, viewerHdr)
	if rec.Code != 200 {
		t.Fatalf("expected ota:view allowed on GET /preset, got %d", rec.Code)
	}
	rec, _ = doJSON(t, h, http.MethodGet, "/api/v1/ota/bootstrap/links", nil, viewerHdr)
	if rec.Code != 200 {
		t.Fatalf("expected ota:view allowed on GET /links, got %d", rec.Code)
	}
	// ota:view CANNOT save preset / download / create links
	rec, _ = doJSON(t, h, http.MethodPut, "/api/v1/ota/bootstrap/preset", map[string]any{"preferLan": true}, viewerHdr)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 on PUT /preset for ota:view, got %d", rec.Code)
	}
	rec, _ = doJSON(t, h, http.MethodPost, "/api/v1/ota/bootstrap/links", map[string]any{"serverUrls": []string{"http://192.168.1.1:5000"}}, viewerHdr)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 on POST /links for ota:view, got %d", rec.Code)
	}

	// Regression: cross-role RBAC for BootstrapApkPanel & DataScope check on manual enrollmentToken in PUT /preset
	grp2Tok := model.EnrollmentToken{Name: "受限组口令", Token: "PM-RESTRICTED-2026", GroupID: grp2.ID, Enabled: true}
	st.DB.Create(&grp2Tok)

	// (a) ota:push + ota:view user (WITHOUT device:usb:provision / device:edit) can list scoped enrollment tokens & create bootstrap link
	rec, env = doJSON(t, h, http.MethodPost, "/api/v1/roles", map[string]any{
		"code":            "ota_pusher_only",
		"name":            "仅OTA推送",
		"dataScope":       "custom_groups",
		"permissionCodes": []string{"ota:view", "ota:push"},
		"groupIds":        []uint{grp2.ID},
	}, adminHdr)
	if rec.Code != 200 {
		t.Fatalf("create ota_pusher_only role failed: %s", rec.Body.String())
	}
	otaRoleID := uint(env["data"].(map[string]any)["id"].(float64))
	rec, _ = doJSON(t, h, http.MethodPost, "/api/v1/users", map[string]any{
		"username": "ota_pusher",
		"password": "password123",
		"roleIds":  []uint{otaRoleID},
	}, adminHdr)
	if rec.Code != 200 {
		t.Fatalf("create ota_pusher user failed: %s", rec.Body.String())
	}
	_, env = doJSON(t, h, http.MethodPost, "/api/v1/auth/login", map[string]string{
		"username": "ota_pusher",
		"password": "password123",
	}, nil)
	otaPusherHdr := map[string]string{"Authorization": "Bearer " + env["data"].(map[string]any)["token"].(string)}

	rec, env = doJSON(t, h, http.MethodGet, "/api/v1/enrollment-tokens", nil, otaPusherHdr)
	if rec.Code != 200 {
		t.Fatalf("expected ota:view+ota:push allowed on GET /enrollment-tokens, got %d %s", rec.Code, rec.Body.String())
	}
	scopedToks := env["data"].([]any)
	if len(scopedToks) != 1 || scopedToks[0].(map[string]any)["token"] != "PM-RESTRICTED-2026" {
		t.Fatalf("expected GET /enrollment-tokens filtered to grp2 only, got %+v", scopedToks)
	}
	rec, _ = doJSON(t, h, http.MethodPost, "/api/v1/ota/bootstrap/links", map[string]any{
		"serverUrls": []string{"http://192.168.88.10:5000"},
		"tokenId":    grp2Tok.ID,
	}, otaPusherHdr)
	if rec.Code != 200 {
		t.Fatalf("expected ota_pusher allowed to create bootstrap link for grp2 token, got %d %s", rec.Code, rec.Body.String())
	}

	// (b) device:usb:provision-only user (WITHOUT ota:view / ota:push) can read releases & keystore,
	//     and PUT /preset MUST enforce DataScope for BOTH tokenId and raw enrollmentToken!
	rec, env = doJSON(t, h, http.MethodPost, "/api/v1/roles", map[string]any{
		"code":            "provisioner_only",
		"name":            "仅配机员",
		"dataScope":       "custom_groups",
		"permissionCodes": []string{"device:usb:provision"},
		"groupIds":        []uint{grp2.ID},
	}, adminHdr)
	if rec.Code != 200 {
		t.Fatalf("create provisioner_only role failed: %s", rec.Body.String())
	}
	provRoleID := uint(env["data"].(map[string]any)["id"].(float64))
	rec, _ = doJSON(t, h, http.MethodPost, "/api/v1/users", map[string]any{
		"username": "prov_user",
		"password": "password123",
		"roleIds":  []uint{provRoleID},
	}, adminHdr)
	if rec.Code != 200 {
		t.Fatalf("create prov_user failed: %s", rec.Body.String())
	}
	_, env = doJSON(t, h, http.MethodPost, "/api/v1/auth/login", map[string]string{
		"username": "prov_user",
		"password": "password123",
	}, nil)
	provHdr := map[string]string{"Authorization": "Bearer " + env["data"].(map[string]any)["token"].(string)}

	rec, _ = doJSON(t, h, http.MethodGet, "/api/v1/ota/releases", nil, provHdr)
	if rec.Code != 200 {
		t.Fatalf("expected device:usb:provision allowed on GET /ota/releases, got %d %s", rec.Code, rec.Body.String())
	}
	rec, _ = doJSON(t, h, http.MethodGet, "/api/v1/ota/keystore", nil, provHdr)
	if rec.Code != 200 {
		t.Fatalf("expected device:usb:provision allowed on GET /ota/keystore, got %d %s", rec.Code, rec.Body.String())
	}
	// Cross-group raw enrollmentToken with tokenId=0 MUST return 403 Forbidden
	rec, _ = doJSON(t, h, http.MethodPut, "/api/v1/ota/bootstrap/preset", map[string]any{
		"tokenId":         0,
		"enrollmentToken": "PM-DEFAULT-ENROLL-2026",
		"serverUrls":      []string{"http://192.168.88.10:5000"},
	}, provHdr)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 on PUT /preset with cross-group enrollmentToken, got %d %s", rec.Code, rec.Body.String())
	}
	// Cross-group tokenId MUST return 403 Forbidden
	rec, _ = doJSON(t, h, http.MethodPut, "/api/v1/ota/bootstrap/preset", map[string]any{
		"tokenId":    1,
		"serverUrls": []string{"http://192.168.88.10:5000"},
	}, provHdr)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 on PUT /preset with cross-group tokenId, got %d %s", rec.Code, rec.Body.String())
	}
	// In-scope raw enrollmentToken MUST succeed
	rec, _ = doJSON(t, h, http.MethodPut, "/api/v1/ota/bootstrap/preset", map[string]any{
		"tokenId":         0,
		"enrollmentToken": "PM-RESTRICTED-2026",
		"serverUrls":      []string{"http://192.168.88.10:5000"},
	}, provHdr)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on PUT /preset with in-scope enrollmentToken, got %d %s", rec.Code, rec.Body.String())
	}
	// Cross-group download MUST return 403 Forbidden
	rec, _ = doJSON(t, h, http.MethodPost, "/api/v1/ota/bootstrap/download", map[string]any{
		"enrollmentToken": "PM-DEFAULT-ENROLL-2026",
		"serverUrls":      []string{"http://192.168.88.10:5000"},
	}, provHdr)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 on POST /download with cross-group enrollmentToken, got %d %s", rec.Code, rec.Body.String())
	}
}

func TestRemoteConfigCatalogServerUrlsAndEnterpriseQRServerUrls(t *testing.T) {
	h, _ := setupTestRouter(t)
	adminToken := loginAdminToken(t, h)
	adminHdr := map[string]string{"Authorization": "Bearer " + adminToken}

	// 1. Remote config catalog includes server.urls, server.preferLan, and updated admin password descriptions
	rec, env := doJSON(t, h, http.MethodGet, "/api/v1/remote-configs/catalog", nil, adminHdr)
	if rec.Code != 200 {
		t.Fatalf("GET /remote-configs/catalog failed: %d %s", rec.Code, rec.Body.String())
	}
	items := map[string]map[string]any{}
	for _, raw := range env["data"].([]any) {
		m := raw.(map[string]any)
		items[m["key"].(string)] = m
	}
	if _, ok := items["server.urls"]; !ok {
		t.Fatalf("catalog missing server.urls")
	}
	if pref, ok := items["server.preferLan"]; !ok || pref["defaultValue"] != "true" || pref["valueType"] != "bool" {
		t.Fatalf("catalog server.preferLan mismatch: %+v", pref)
	}
	for _, k := range []string{"security.opsPasswordRequired", "security.opsPasswordHash"} {
		desc, _ := items[k]["description"].(string)
		if !strings.Contains(desc, "客户端管理员密码（详情页与运维诊断解锁）") {
			t.Fatalf("expected %s description to contain admin password copy, got %q", k, desc)
		}
	}

	// 2. Enterprise QR accepts optional serverUrls and passes comma-joined serverUrls in adminExtrasBundle
	rec, env = doJSON(t, h, http.MethodPost, "/api/v1/enrollment-tokens/enterprise-qr", map[string]any{
		"serverUrl":         "http://192.168.10.20:5000",
		"serverUrls":        []string{"http://192.168.10.20:5000/", "https://pm.corp.example.com/"},
		"enrollmentToken":   "PM-DEFAULT-ENROLL-2026",
		"downloadUrl":       "https://pm.corp.example.com/api/v1/agent/apk-download/1",
		"signatureChecksum": "abc123checksum",
	}, adminHdr)
	if rec.Code != 200 {
		t.Fatalf("enterprise-qr with serverUrls failed: %d %s", rec.Code, rec.Body.String())
	}
	data := env["data"].(map[string]any)
	payload := data["payload"].(map[string]any)
	extras := payload["android.app.extra.PROVISIONING_ADMIN_EXTRAS_BUNDLE"].(map[string]any)
	if extras["serverUrl"] != "http://192.168.10.20:5000" {
		t.Fatalf("unexpected extras.serverUrl: %+v", extras)
	}
	if extras["serverUrls"] != "http://192.168.10.20:5000,https://pm.corp.example.com" {
		t.Fatalf("unexpected extras.serverUrls: %+v", extras)
	}

	// 3. Enterprise QR with backup-only serverUrls prepends primary serverUrl cleanly
	rec, env = doJSON(t, h, http.MethodPost, "/api/v1/enrollment-tokens/enterprise-qr", map[string]any{
		"serverUrl":       "http://192.168.10.20:5000",
		"serverUrls":      []string{"https://pm.corp.example.com"},
		"enrollmentToken": "PM-DEFAULT-ENROLL-2026",
	}, adminHdr)
	if rec.Code != 200 {
		t.Fatalf("enterprise-qr backup serverUrls failed: %d %s", rec.Code, rec.Body.String())
	}
	extras2 := env["data"].(map[string]any)["payload"].(map[string]any)["android.app.extra.PROVISIONING_ADMIN_EXTRAS_BUNDLE"].(map[string]any)
	if extras2["serverUrls"] != "http://192.168.10.20:5000,https://pm.corp.example.com" {
		t.Fatalf("expected primary serverUrl prepended to backup serverUrls, got %+v", extras2)
	}
}
