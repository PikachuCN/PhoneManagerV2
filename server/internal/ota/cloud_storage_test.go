package ota_test

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/phonemanager/phonemanager-server/internal/config"
	"github.com/phonemanager/phonemanager-server/internal/model"
	"github.com/phonemanager/phonemanager-server/internal/ota"
	"github.com/phonemanager/phonemanager-server/internal/store"
)

// mockS3Server verifies AWS SigV4 Authorization headers AND presigned GET signatures in-process.
type mockS3Server struct {
	t         *testing.T
	accessKey string
	secretKey string
	region    string

	mu      sync.Mutex
	objects map[string][]byte
	hosts   []string
	methods []string
}

func newMockS3Server(t *testing.T, accessKey, secretKey, region string) (*mockS3Server, *httptest.Server) {
	t.Helper()
	m := &mockS3Server{
		t:         t,
		accessKey: accessKey,
		secretKey: secretKey,
		region:    region,
		objects:   make(map[string][]byte),
	}
	srv := httptest.NewServer(http.HandlerFunc(m.serveHTTP))
	return m, srv
}

func (m *mockS3Server) serveHTTP(w http.ResponseWriter, r *http.Request) {
	m.mu.Lock()
	m.hosts = append(m.hosts, r.Host)
	m.methods = append(m.methods, r.Method)
	m.mu.Unlock()

	if r.Method == http.MethodGet && r.URL.Query().Get("X-Amz-Algorithm") == "AWS4-HMAC-SHA256" {
		if !m.verifyPresigned(r) {
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte("presigned signature mismatch"))
			return
		}
		m.mu.Lock()
		data, ok := m.objects[r.URL.Path]
		m.mu.Unlock()
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(data)
		return
	}

	body, _ := io.ReadAll(r.Body)
	if !m.verifyHeaderAuth(r, body) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte("sigv4 header signature mismatch"))
		return
	}

	switch r.Method {
	case http.MethodPut:
		m.mu.Lock()
		m.objects[r.URL.Path] = body
		m.mu.Unlock()
		w.WriteHeader(http.StatusOK)
	case http.MethodHead:
		m.mu.Lock()
		_, ok := m.objects[r.URL.Path]
		m.mu.Unlock()
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.WriteHeader(http.StatusOK)
	case http.MethodDelete:
		m.mu.Lock()
		delete(m.objects, r.URL.Path)
		m.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

func (m *mockS3Server) verifyHeaderAuth(r *http.Request, body []byte) bool {
	authHdr := r.Header.Get("Authorization")
	amzDate := r.Header.Get("X-Amz-Date")
	payloadHash := r.Header.Get("X-Amz-Content-Sha256")
	if !strings.HasPrefix(authHdr, "AWS4-HMAC-SHA256 ") || len(amzDate) < 8 || payloadHash == "" {
		return false
	}
	actualBodyHash := sha256.Sum256(body)
	if payloadHash != hex.EncodeToString(actualBodyHash[:]) {
		return false
	}

	dateStamp := amzDate[:8]
	scope := dateStamp + "/" + m.region + "/s3/aws4_request"
	canonicalHeaders := "host:" + r.Host + "\nx-amz-content-sha256:" + payloadHash + "\nx-amz-date:" + amzDate + "\n"
	signedHeaders := "host;x-amz-content-sha256;x-amz-date"
	canonicalReq := strings.Join([]string{
		r.Method,
		r.URL.EscapedPath(),
		"",
		canonicalHeaders,
		signedHeaders,
		payloadHash,
	}, "\n")
	crHash := sha256.Sum256([]byte(canonicalReq))
	sts := strings.Join([]string{
		"AWS4-HMAC-SHA256",
		amzDate,
		scope,
		hex.EncodeToString(crHash[:]),
	}, "\n")
	expectedSig := testSignV4(m.secretKey, dateStamp, m.region, "s3", sts)
	expectedAuth := "AWS4-HMAC-SHA256 Credential=" + m.accessKey + "/" + scope + ", SignedHeaders=" + signedHeaders + ", Signature=" + expectedSig
	return authHdr == expectedAuth
}

func (m *mockS3Server) verifyPresigned(r *http.Request) bool {
	q := r.URL.Query()
	gotSig := q.Get("X-Amz-Signature")
	amzDate := q.Get("X-Amz-Date")
	if gotSig == "" || len(amzDate) < 8 {
		return false
	}
	dateStamp := amzDate[:8]
	scope := dateStamp + "/" + m.region + "/s3/aws4_request"

	var keys []string
	for k := range q {
		if k != "X-Amz-Signature" {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	var parts []string
	for _, k := range keys {
		parts = append(parts, testAwsEncode(k)+"="+testAwsEncode(q.Get(k)))
	}
	canonicalQuery := strings.Join(parts, "&")
	canonicalReq := strings.Join([]string{
		http.MethodGet,
		r.URL.EscapedPath(),
		canonicalQuery,
		"host:" + r.Host + "\n",
		"host",
		"UNSIGNED-PAYLOAD",
	}, "\n")
	crHash := sha256.Sum256([]byte(canonicalReq))
	sts := strings.Join([]string{
		"AWS4-HMAC-SHA256",
		amzDate,
		scope,
		hex.EncodeToString(crHash[:]),
	}, "\n")
	expectedSig := testSignV4(m.secretKey, dateStamp, m.region, "s3", sts)
	return gotSig == expectedSig
}

func testSignV4(secret, dateStamp, region, service, sts string) string {
	hm := func(k []byte, v string) []byte {
		h := hmac.New(sha256.New, k)
		h.Write([]byte(v))
		return h.Sum(nil)
	}
	kDate := hm([]byte("AWS4"+secret), dateStamp)
	kRegion := hm(kDate, region)
	kService := hm(kRegion, service)
	kSigning := hm(kService, "aws4_request")
	return hex.EncodeToString(hm(kSigning, sts))
}

func testAwsEncode(s string) string {
	return strings.ReplaceAll(url.QueryEscape(s), "+", "%20")
}

func TestCloudStorageSigV4PathStylePresignSyncAndFallback(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(config.DatabaseConfig{Driver: "sqlite", DSN: filepath.Join(dir, "s3.db")})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer st.Close()
	_ = st.Seed()

	mock, s3Srv := newMockS3Server(t, "AKIA_TEST_R2", "SECRET_KEY_R2_XYZ", "auto")
	defer s3Srv.Close()

	svc := ota.NewService(st.DB, nil, filepath.Join(dir, "apks"))
	svc.SetDataDir(dir)
	svc.SetExternalURL("https://pm.internal.local")
	_, _ = svc.EnsureEnterpriseKeystore()

	// 1. Save config with secret masking & preservation
	saved, err := svc.SaveStorageConfig(ota.OtaStorageConfig{
		Enabled:                     true,
		Provider:                    "r2",
		Endpoint:                    s3Srv.URL,
		Region:                      "auto",
		Bucket:                      "pm-apks",
		AccessKeyID:                 "AKIA_TEST_R2",
		SecretAccessKey:             "SECRET_KEY_R2_XYZ",
		KeyPrefix:                   "releases/prod",
		ForcePathStyle:              true,
		AccessMode:                  "presigned",
		PresignExpireSeconds:        1800,
		AutoUploadOnImport:          true,
		DeleteRemoteOnReleaseDelete: true,
	})
	if err != nil {
		t.Fatalf("SaveStorageConfig failed: %v", err)
	}
	if !saved.HasSecretAccessKey || saved.SecretAccessKey != "" {
		t.Fatalf("expected SecretAccessKey masked, got %+v", saved)
	}

	// Re-saving without secret preserves existing secret
	saved2, err := svc.SaveStorageConfig(ota.OtaStorageConfig{
		Enabled:                     true,
		Provider:                    "r2",
		Endpoint:                    s3Srv.URL,
		Region:                      "auto",
		Bucket:                      "pm-apks",
		AccessKeyID:                 "AKIA_TEST_R2",
		KeyPrefix:                   "releases/prod",
		ForcePathStyle:              true,
		AccessMode:                  "presigned",
		PresignExpireSeconds:        1800,
		AutoUploadOnImport:          true,
		DeleteRemoteOnReleaseDelete: true,
	})
	if err != nil || !saved2.HasSecretAccessKey {
		t.Fatalf("expected secret preserved on omit: %+v err=%v", saved2, err)
	}

	// 2. TestStorageConnection verifies PUT + HEAD + DELETE full pipeline
	testRes, err := svc.TestStorageConnection(context.Background(), nil)
	if err != nil || !testRes.OK || testRes.ProbeKey == "" || !strings.Contains(testRes.PreviewURL, "X-Amz-Signature=") {
		t.Fatalf("TestStorageConnection failed: res=%+v err=%v", testRes, err)
	}
	if cfgAfter := svc.GetStorageConfig(); cfgAfter.LastTestStatus != "ok" || cfgAfter.LastTestAt == nil {
		t.Fatalf("expected LastTestStatus=ok persisted, got %+v", cfgAfter)
	}

	// 3. Upload Agent APK -> auto-resign + auto-upload to mock R2 -> Presigned GET actually downloads identical bytes!
	rawAPK := buildRichUnsignedAPK(t, ota.AgentPackageName, "2.5.0", 20500, false)
	rel, err := svc.SaveUploadedAPKWithOptions(context.Background(), "agent-2.5.0.apk", bytes.NewReader(rawAPK), ota.UploadAPKOptions{
		Channel:  "stable",
		Operator: "admin",
		BaseURL:  "https://pm.internal.local",
	})
	if err != nil {
		t.Fatalf("upload+sync failed: %v", err)
	}
	if rel.CloudSyncStatus != "synced" || rel.CloudObjectKey == "" || !strings.Contains(rel.EffectiveDownloadURL, "X-Amz-Signature=") {
		t.Fatalf("expected synced release with presigned URL, got %+v", rel)
	}
	if rel.LocalDownloadURL != "https://pm.internal.local/api/v1/agent/apk-download/1" {
		t.Fatalf("unexpected LocalDownloadURL: %q", rel.LocalDownloadURL)
	}

	// Fetch presigned URL from mockS3Server and verify 200 OK + exact SHA-256!
	resp, err := http.Get(rel.EffectiveDownloadURL)
	if err != nil {
		t.Fatalf("GET presigned URL failed: %v", err)
	}
	dlBytes, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 from presigned GET, got %d: %s", resp.StatusCode, string(dlBytes))
	}
	dlSum := sha256.Sum256(dlBytes)
	if hex.EncodeToString(dlSum[:]) != rel.Sha256 {
		t.Fatalf("downloaded cloud APK SHA-256 mismatch")
	}

	// 4. Switch to public_cdn mode and check ResolveReleaseDownloadURLs & PendingCommandsForDevice dual URLs
	_, err = svc.SaveStorageConfig(ota.OtaStorageConfig{
		Enabled:                     true,
		Provider:                    "r2",
		Endpoint:                    s3Srv.URL,
		Region:                      "auto",
		Bucket:                      "pm-apks",
		AccessKeyID:                 "AKIA_TEST_R2",
		KeyPrefix:                   "releases/prod",
		ForcePathStyle:              true,
		AccessMode:                  "public_cdn",
		PublicBaseURL:               "https://cdn.mycorp.com",
		AutoUploadOnImport:          true,
		DeleteRemoteOnReleaseDelete: true,
	})
	if err != nil {
		t.Fatalf("switch to public_cdn failed: %v", err)
	}
	urls := svc.ResolveReleaseDownloadURLs(rel, "https://pm.internal.local")
	if !urls.IsCloudPrimary || !strings.HasPrefix(urls.PrimaryURL, "https://cdn.mycorp.com/releases/prod/") || urls.FallbackURL != urls.LocalURL {
		t.Fatalf("unexpected public_cdn resolved URLs: %+v", urls)
	}

	// Verify PendingCommandsForDevice emits downloadUrl (cloud) + fallbackDownloadUrl (local) + localDownloadUrl
	dev := model.Device{DeviceUUID: "dev-cloud-1", Name: "CloudPhone", GroupID: 1, Status: 1, AgentVersionCode: 20000}
	st.DB.Create(&dev)
	st.DB.Create(&model.OtaTask{
		DeviceID:          dev.ID,
		ReleaseID:         rel.ID,
		PackageName:       rel.PackageName,
		TargetVersionCode: rel.VersionCode,
		TargetVersionName: rel.VersionName,
		IsAgentUpgrade:    true,
		InstallMode:       "silent",
		InstallApproved:   true,
		Phase:             "PENDING",
		Status:            0,
		CommandID:         "cmd-cloud-1",
	})
	cmds := svc.PendingCommandsForDevice(dev.ID, "https://pm.internal.local")
	if len(cmds) != 1 {
		t.Fatalf("expected 1 pending command, got %d", len(cmds))
	}
	pl := cmds[0]["payload"].(map[string]any)
	if pl["downloadUrl"] != urls.PrimaryURL || pl["fallbackDownloadUrl"] != urls.LocalURL || pl["localDownloadUrl"] != urls.LocalURL {
		t.Fatalf("unexpected install_apk dual-URL payload: %+v", pl)
	}

	// 5. DeleteRelease also deletes remote cloud object when deleteRemoteOnReleaseDelete=true
	if err := svc.DeleteRelease(context.Background(), rel.ID); err != nil {
		t.Fatalf("DeleteRelease failed: %v", err)
	}
	mock.mu.Lock()
	remaining := len(mock.objects)
	mock.mu.Unlock()
	if remaining != 0 {
		t.Fatalf("expected remote S3 object deleted on DeleteRelease, remaining=%d", remaining)
	}
}

func TestCloudStorageVirtualHostedStylePresignURL(t *testing.T) {
	cfg := &ota.OtaStorageConfig{
		Provider:             "oss",
		Endpoint:             "https://oss-cn-shenzhen.aliyuncs.com",
		Region:               "oss-cn-shenzhen",
		Bucket:               "corp-ota-bucket",
		AccessKeyID:          "LTAI_TEST",
		SecretAccessKey:      "SECRET_OSS_123",
		ForcePathStyle:       false,
		AccessMode:           "presigned",
		PresignExpireSeconds: 900,
	}
	u, err := ota.PresignS3GetURL(cfg, "phonemanager/apks/agent v2.apk", 900*time.Second, time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatalf("PresignS3GetURL failed: %v", err)
	}
	parsed, err := url.Parse(u)
	if err != nil {
		t.Fatalf("parse presigned url: %v", err)
	}
	if parsed.Host != "corp-ota-bucket.oss-cn-shenzhen.aliyuncs.com" {
		t.Fatalf("expected virtual-hosted host, got %q", parsed.Host)
	}
	if parsed.EscapedPath() != "/phonemanager/apks/agent%20v2.apk" {
		t.Fatalf("unexpected escaped path: %q", parsed.EscapedPath())
	}
	if parsed.Query().Get("X-Amz-Algorithm") != "AWS4-HMAC-SHA256" || parsed.Query().Get("X-Amz-Signature") == "" {
		t.Fatalf("missing SigV4 query params: %s", u)
	}
}

func TestUploadMediaFileToCloudSigV4Lifecycle(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(config.DatabaseConfig{Driver: "sqlite", DSN: filepath.Join(dir, "media_s3.db")})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer st.Close()
	_ = st.Seed()

	mock, s3Srv := newMockS3Server(t, "AKIA_MEDIA", "SECRET_MEDIA_999", "auto")
	defer s3Srv.Close()

	svc := ota.NewService(st.DB, nil, filepath.Join(dir, "apks"))
	svc.SetDataDir(dir)
	_, err = svc.SaveStorageConfig(ota.OtaStorageConfig{
		Enabled:                     true,
		Provider:                    "r2",
		Endpoint:                    s3Srv.URL,
		Region:                      "auto",
		Bucket:                      "pm-media-bucket",
		AccessKeyID:                 "AKIA_MEDIA",
		SecretAccessKey:             "SECRET_MEDIA_999",
		KeyPrefix:                   "pm/assets",
		ForcePathStyle:              true,
		AccessMode:                  "presigned",
		PresignExpireSeconds:        900,
		AutoUploadOnImport:          true,
		DeleteRemoteOnReleaseDelete: true,
	})
	if err != nil {
		t.Fatalf("SaveStorageConfig failed: %v", err)
	}

	mp4Data := []byte{0x00, 0x00, 0x00, 0x14, 'f', 't', 'y', 'p', 'i', 's', 'o', 'm', 0, 0, 2, 0, 'm', 'p', '4', '1', 1, 2, 3, 4}
	localPath := filepath.Join(dir, "sample.mp4")
	if err := os.WriteFile(localPath, mp4Data, 0o644); err != nil {
		t.Fatalf("write local mp4: %v", err)
	}

	objKey, err := svc.UploadMediaFileToCloud(context.Background(), localPath, "recordings/42", "dev42-rec1.mp4", "", "video/mp4")
	if err != nil {
		t.Fatalf("UploadMediaFileToCloud failed: %v", err)
	}
	if objKey != "pm/assets/recordings/42/dev42-rec1.mp4" {
		t.Fatalf("unexpected media objectKey: %q", objKey)
	}

	signedURL := svc.ResolveCloudObjectURL(objKey)
	if !strings.Contains(signedURL, "X-Amz-Signature=") {
		t.Fatalf("expected presigned URL, got %q", signedURL)
	}
	resp, err := http.Get(signedURL)
	if err != nil {
		t.Fatalf("GET presigned media failed: %v", err)
	}
	gotBytes, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !bytes.Equal(gotBytes, mp4Data) {
		t.Fatalf("presigned media GET mismatch: status=%d len=%d", resp.StatusCode, len(gotBytes))
	}

	if err := svc.DeleteCloudObject(context.Background(), objKey); err != nil {
		t.Fatalf("DeleteCloudObject failed: %v", err)
	}
	mock.mu.Lock()
	left := len(mock.objects)
	mock.mu.Unlock()
	if left != 0 {
		t.Fatalf("expected 0 remaining objects after DeleteCloudObject, got %d", left)
	}
}
