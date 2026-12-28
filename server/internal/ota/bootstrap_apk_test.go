package ota_test

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/phonemanager/phonemanager-server/internal/config"
	"github.com/phonemanager/phonemanager-server/internal/model"
	"github.com/phonemanager/phonemanager-server/internal/ota"
	"github.com/phonemanager/phonemanager-server/internal/store"
)

func readZipEntryAll(t *testing.T, apkBytes []byte, entryName string) ([]byte, int, uint16, int64) {
	t.Helper()
	zr, err := zip.NewReader(bytes.NewReader(apkBytes), int64(len(apkBytes)))
	if err != nil {
		t.Fatalf("open apk zip: %v", err)
	}
	var (
		found  int
		data   []byte
		method uint16
		offset int64
	)
	for _, f := range zr.File {
		if f.Name == entryName {
			found++
			rc, err := f.Open()
			if err != nil {
				t.Fatalf("open entry %s: %v", entryName, err)
			}
			b, err := io.ReadAll(rc)
			_ = rc.Close()
			if err != nil {
				t.Fatalf("read entry %s: %v", entryName, err)
			}
			off, err := f.DataOffset()
			if err != nil {
				t.Fatalf("DataOffset(%s): %v", entryName, err)
			}
			data = b
			method = f.Method
			offset = off
		}
	}
	return data, found, method, offset
}

func TestResignAPKWithEntriesInjectionOverwriteValidationAndAlignment(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(config.DatabaseConfig{Driver: "sqlite", DSN: filepath.Join(dir, "inject.db")})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer st.Close()

	svc := ota.NewService(st.DB, nil, filepath.Join(dir, "apks"))
	svc.SetDataDir(dir)

	mat, ksInfo, err := svc.LoadEnterpriseSigningMaterial()
	if err != nil {
		t.Fatalf("LoadEnterpriseSigningMaterial: %v", err)
	}

	// 1. Validate dangerous entry paths are rejected
	rawAPK := buildRichUnsignedAPK(t, ota.AgentPackageName, "2.4.0", 20400, false)
	badPaths := []string{
		"",
		"../evil.json",
		"assets/../evil.json",
		"/assets/pm_bootstrap.json",
		"assets/dir/",
		`assets\pm_bootstrap.json`,
		"assets//pm_bootstrap.json",
		"assets/./pm_bootstrap.json",
		"META-INF/MANIFEST.MF",
		"META-INF/CERT.SF",
		"META-INF/CERT.RSA",
		"META-INF/CERT.EC",
		"META-INF/SIG-TEST",
	}
	for _, bp := range badPaths {
		if _, err := ota.ResignAPKBytesWithEntries(rawAPK, mat, map[string][]byte{bp: []byte("{}")}); err == nil {
			t.Fatalf("expected invalid extra entry path %q to be rejected", bp)
		}
	}

	// 2. First injection of assets/pm_bootstrap.json
	payload1 := []byte(`{"schemaVersion":1,"bootstrapId":"bs_first","serverUrls":["http://192.168.1.10:5000"],"preferLan":true,"enrollmentToken":"PM-TOK-1","generatedAt":"2026-12-28T00:00:00Z"}`)
	signed1, err := ota.ResignAPKBytesWithEntries(rawAPK, mat, map[string][]byte{
		ota.BootstrapAssetPath: payload1,
	})
	if err != nil {
		t.Fatalf("ResignAPKBytesWithEntries (1st) failed: %v", err)
	}

	verifyStoredEntriesAligned(t, signed1)

	got1, cnt1, method1, off1 := readZipEntryAll(t, signed1, ota.BootstrapAssetPath)
	if cnt1 != 1 || method1 != zip.Store || off1%4 != 0 || !bytes.Equal(got1, payload1) {
		t.Fatalf("1st injected entry mismatch: count=%d method=%d offset=%d data=%q", cnt1, method1, off1, string(got1))
	}

	// Verify entry is protected in MANIFEST.MF and CERT.SF
	manBytes, manCnt, _, _ := readZipEntryAll(t, signed1, "META-INF/MANIFEST.MF")
	sfBytes, sfCnt, _, _ := readZipEntryAll(t, signed1, "META-INF/CERT.SF")
	if manCnt != 1 || sfCnt != 1 || !strings.Contains(string(manBytes), "Name: "+ota.BootstrapAssetPath) || !strings.Contains(string(sfBytes), "Name: "+ota.BootstrapAssetPath) {
		t.Fatalf("injected entry not covered by MANIFEST.MF / CERT.SF")
	}

	// Verify v1 + v2 + v3 signature info & zero .so
	apk1Path := filepath.Join(dir, "signed1.apk")
	if err := os.WriteFile(apk1Path, signed1, 0o644); err != nil {
		t.Fatalf("write signed1.apk: %v", err)
	}
	if err := ota.VerifyAPKNoNativeLibs(apk1Path); err != nil {
		t.Fatalf("VerifyAPKNoNativeLibs failed: %v", err)
	}
	sigInfo1, err := ota.ExtractAPKSigningInfo(apk1Path)
	if err != nil || sigInfo1.SignatureChecksum != ksInfo.SignatureChecksum || len(sigInfo1.Schemes) != 3 {
		t.Fatalf("ExtractAPKSigningInfo(1st) failed: info=%+v err=%v", sigInfo1, err)
	}
	runApksignerVerifyIfAvailable(t, svc, apk1Path, ksInfo.SignatureChecksum)

	// 3. Overwrite injection on ALREADY-injected APK must NOT create duplicate ZIP entries
	payload2 := []byte(`{"schemaVersion":1,"bootstrapId":"bs_second","serverUrls":["https://pm.corp.com"],"preferLan":false,"enrollmentToken":"PM-TOK-2","generatedAt":"2026-12-28T01:00:00Z"}`)
	apk2Path := filepath.Join(dir, "signed2.apk")
	sha2, sz2, chk2, err := ota.ResignAPKFileWithEntries(apk1Path, apk2Path, mat, map[string][]byte{
		ota.BootstrapAssetPath: payload2,
	})
	if err != nil {
		t.Fatalf("ResignAPKFileWithEntries (overwrite) failed: %v", err)
	}
	if len(sha2) != 64 || sz2 <= 0 || chk2 != ksInfo.SignatureChecksum {
		t.Fatalf("unexpected ResignAPKFileWithEntries output: sha=%s sz=%d chk=%s", sha2, sz2, chk2)
	}

	signed2, err := os.ReadFile(apk2Path)
	if err != nil {
		t.Fatalf("read signed2.apk: %v", err)
	}
	verifyStoredEntriesAligned(t, signed2)

	got2, cnt2, method2, off2 := readZipEntryAll(t, signed2, ota.BootstrapAssetPath)
	if cnt2 != 1 || method2 != zip.Store || off2%4 != 0 || !bytes.Equal(got2, payload2) {
		t.Fatalf("overwrite entry mismatch (duplicate check): count=%d method=%d offset=%d data=%q", cnt2, method2, off2, string(got2))
	}
	sigInfo2, err := ota.ExtractAPKSigningInfo(apk2Path)
	if err != nil || sigInfo2.SignatureChecksum != ksInfo.SignatureChecksum || len(sigInfo2.Schemes) != 3 {
		t.Fatalf("ExtractAPKSigningInfo(2nd) failed: info=%+v err=%v", sigInfo2, err)
	}
	runApksignerVerifyIfAvailable(t, svc, apk2Path, ksInfo.SignatureChecksum)
}

func TestBootstrapPresetNormalizationOpsPasswordAndBuildSecurity(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(config.DatabaseConfig{Driver: "sqlite", DSN: filepath.Join(dir, "bootstrap.db")})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer st.Close()
	if err := st.Seed(); err != nil {
		t.Fatalf("seed db: %v", err)
	}

	svc := ota.NewService(st.DB, nil, filepath.Join(dir, "apks"))
	svc.SetDataDir(dir)

	// 1. NormalizeServerURLList validation & case-insensitive dedup preserving order
	norm := ota.NormalizeServerURLList([]string{
		"  HTTP://192.168.10.20:5000/  ",
		"http://192.168.10.20:5000",
		"https://PM.Example.COM/",
		"https://pm.example.com",
		"ftp://files.example.com",
		"javascript:alert(1)",
		"http://bad host:5000",
		"http://user:pass@192.168.10.20:5000",
		"https://backup.example.com:8443/sub///",
		"",
	})
	wantNorm := []string{
		"http://192.168.10.20:5000",
		"https://PM.Example.COM",
		"https://backup.example.com:8443/sub",
	}
	if len(norm) != len(wantNorm) {
		t.Fatalf("NormalizeServerURLList mismatch: got=%v want=%v", norm, wantNorm)
	}
	for i := range wantNorm {
		if norm[i] != wantNorm[i] {
			t.Fatalf("NormalizeServerURLList[%d]: got=%q want=%q", i, norm[i], wantNorm[i])
		}
	}

	// 2. HashOpsPasswordPlaintext matches sha256$<16hexSalt>$<64hexDigest>
	hashA, err := ota.HashOpsPasswordPlaintext("OpsSecret#2026")
	if err != nil {
		t.Fatalf("HashOpsPasswordPlaintext failed: %v", err)
	}
	if strings.Contains(hashA, "OpsSecret#2026") || !ota.IsValidOpsPasswordHash(hashA) {
		t.Fatalf("invalid ops password hash: %q", hashA)
	}
	parts := strings.Split(hashA, "$")
	if len(parts) != 3 || parts[0] != "sha256" || len(parts[1]) != 16 || len(parts[2]) != 64 {
		t.Fatalf("unexpected hash parts: %v", parts)
	}
	expectDigest := sha256.Sum256([]byte(parts[1] + ":OpsSecret#2026"))
	if hex.EncodeToString(expectDigest[:]) != parts[2] {
		t.Fatalf("digest mismatch: got %s want %s", parts[2], hex.EncodeToString(expectDigest[:]))
	}
	// Passing an existing valid hash returns it verbatim
	sameHash, err := ota.HashOpsPasswordPlaintext(hashA)
	if err != nil || sameHash != hashA {
		t.Fatalf("expected valid hash preserved verbatim: got=%q err=%v", sameHash, err)
	}

	// 3. Preset default, save, reload, clamping
	defPreset := svc.GetBootstrapPreset()
	if !defPreset.PreferLan || !defPreset.IncludeOpsPassword || defPreset.LinkExpireMinutes != 30 {
		t.Fatalf("unexpected default preset: %+v", defPreset)
	}
	savedPreset, err := svc.SaveBootstrapPreset(ota.BootstrapPreset{
		ReleaseID:          0,
		ServerUrls:         []string{"http://192.168.1.50:5000/", "https://pm.corp.com/"},
		PreferLan:          false,
		IncludeOpsPassword: true,
		LinkExpireMinutes:  9999,
		LinkMaxDownloads:   -5,
		FileNamePrefix:     "深圳-销售部/../test",
	})
	if err != nil {
		t.Fatalf("SaveBootstrapPreset failed: %v", err)
	}
	if savedPreset.LinkExpireMinutes != 1440 || savedPreset.LinkMaxDownloads != 0 || savedPreset.PreferLan {
		t.Fatalf("unexpected saved preset clamping: %+v", savedPreset)
	}
	reloaded := svc.GetBootstrapPreset()
	if len(reloaded.ServerUrls) != 2 || reloaded.ServerUrls[0] != "http://192.168.1.50:5000" || reloaded.PreferLan {
		t.Fatalf("reloaded preset mismatch: %+v", reloaded)
	}

	// 4. Upload Agent APK & Third-Party APK
	rawAgent := buildRichUnsignedAPK(t, ota.AgentPackageName, "2.4.0", 20400, false)
	relAgent, err := svc.SaveUploadedAPKWithOptions(context.Background(), "agent-2.4.0.apk", bytes.NewReader(rawAgent), ota.UploadAPKOptions{
		Channel:  "stable",
		Operator: "admin",
	})
	if err != nil {
		t.Fatalf("upload agent: %v", err)
	}
	if _, err := svc.ActivateRelease(relAgent.ID); err != nil {
		t.Fatalf("activate agent: %v", err)
	}
	baseBytesBefore, err := os.ReadFile(relAgent.FilePath)
	if err != nil {
		t.Fatalf("read base apk before: %v", err)
	}
	baseSumBefore := sha256.Sum256(baseBytesBefore)

	rawThird := buildRichUnsignedAPK(t, "com.example.other", "1.0.0", 100, false)
	relThird, err := svc.SaveUploadedAPKWithOptions(context.Background(), "other.apk", bytes.NewReader(rawThird), ota.UploadAPKOptions{
		Channel:  "stable",
		Operator: "admin",
	})
	if err != nil {
		t.Fatalf("upload third party: %v", err)
	}

	// Reject third-party APK
	if _, err := svc.BuildBootstrappedAPK(ota.BootstrapBuildRequest{
		ReleaseID:  relThird.ID,
		ServerUrls: []string{"http://192.168.1.50:5000"},
	}); err == nil {
		t.Fatalf("expected third-party APK to be rejected for bootstrap injection")
	}

	// Reject disabled / expired / exhausted tokens
	past := time.Now().UTC().Add(-time.Hour)
	disabledTok := model.EnrollmentToken{Name: "disabled", Token: "PM-DIS-1", Enabled: true}
	expiredTok := model.EnrollmentToken{Name: "expired", Token: "PM-EXP-1", Enabled: true, ExpiresAt: &past}
	exhaustedTok := model.EnrollmentToken{Name: "exhausted", Token: "PM-EXH-1", Enabled: true, MaxUses: 1, UsedCount: 1}
	st.DB.Create(&disabledTok)
	st.DB.Model(&disabledTok).Update("enabled", false)
	st.DB.Create(&expiredTok)
	st.DB.Create(&exhaustedTok)
	for _, badTok := range []model.EnrollmentToken{disabledTok, expiredTok, exhaustedTok} {
		if _, err := svc.BuildBootstrappedAPK(ota.BootstrapBuildRequest{
			ServerUrls: []string{"http://192.168.1.50:5000"},
			TokenID:    badTok.ID,
		}); err == nil {
			t.Fatalf("expected token %s to be rejected", badTok.Name)
		}
	}

	// 5. OpsPassword resolution: global -> group override -> group explicit disable
	grp2 := model.DeviceGroup{Code: "sales", Name: "销售组"}
	st.DB.Create(&grp2)
	grpTok := model.EnrollmentToken{Name: "销售口令", Token: "PM-SALES-2026", GroupID: grp2.ID, Enabled: true}
	st.DB.Create(&grpTok)

	// Enable global ops password
	st.DB.Model(&model.AgentRemoteConfig{}).Where("group_id = 0 AND cfg_key = ?", "security.opsPasswordRequired").Update("value", "true")
	st.DB.Model(&model.AgentRemoteConfig{}).Where("group_id = 0 AND cfg_key = ?", "security.opsPasswordHash").Update("value", hashA)

	gotHash, reqd, explDis := svc.ResolveEffectiveOpsPasswordHash(0)
	if gotHash != hashA || !reqd || explDis {
		t.Fatalf("global ResolveEffectiveOpsPasswordHash mismatch: hash=%q req=%v dis=%v", gotHash, reqd, explDis)
	}

	// Build with inherited global ops password
	out1, err := svc.BuildBootstrappedAPK(ota.BootstrapBuildRequest{
		ServerUrls:         []string{"http://192.168.1.50:5000", "https://pm.corp.com"},
		PreferLan:          true,
		TokenID:            grpTok.ID,
		IncludeOpsPassword: true,
		FileNamePrefix:     "SalesOps",
	})
	if err != nil {
		t.Fatalf("BuildBootstrappedAPK (inherit global) failed: %v", err)
	}
	if !out1.HasOpsPassword || out1.Payload.OpsPasswordHash != hashA || out1.GroupName != "销售组" || !strings.HasPrefix(out1.Payload.BootstrapID, "bs_") {
		t.Fatalf("unexpected BuildBootstrappedAPK output: %+v", out1)
	}
	if bytes.Contains(out1.APKBytes, []byte("OpsSecret#2026")) {
		t.Fatalf("plaintext password MUST NEVER appear inside APK bytes")
	}

	// Verify injected JSON inside APK matches exact schema
	jsonBytes, cnt, method, off := readZipEntryAll(t, out1.APKBytes, ota.BootstrapAssetPath)
	if cnt != 1 || method != zip.Store || off%4 != 0 {
		t.Fatalf("injected pm_bootstrap.json invalid zip storage: cnt=%d method=%d off=%d", cnt, method, off)
	}
	var decoded ota.APKBootstrapPayload
	if err := json.Unmarshal(jsonBytes, &decoded); err != nil {
		t.Fatalf("unmarshal pm_bootstrap.json: %v", err)
	}
	if decoded.SchemaVersion != 1 || decoded.EnrollmentToken != "PM-SALES-2026" || decoded.OpsPasswordHash != hashA || !decoded.PreferLan || len(decoded.ServerUrls) != 2 {
		t.Fatalf("decoded pm_bootstrap.json mismatch: %+v", decoded)
	}
	if _, err := time.Parse(time.RFC3339, decoded.GeneratedAt); err != nil {
		t.Fatalf("generatedAt not valid RFC3339: %q", decoded.GeneratedAt)
	}

	// Group explicit disable suppresses inherited hash
	st.DB.Create(&model.AgentRemoteConfig{GroupID: grp2.ID, CfgKey: "security.opsPasswordRequired", Value: "false", ValueType: "bool"})
	_, reqd2, explDis2 := svc.ResolveEffectiveOpsPasswordHash(grp2.ID)
	if reqd2 || !explDis2 {
		t.Fatalf("expected group explicitDisabled=true, got req=%v dis=%v", reqd2, explDis2)
	}
	outNoPass, err := svc.BuildBootstrappedAPK(ota.BootstrapBuildRequest{
		ServerUrls:         []string{"http://192.168.1.50:5000"},
		PreferLan:          true,
		TokenID:            grpTok.ID,
		IncludeOpsPassword: true,
	})
	if err != nil {
		t.Fatalf("BuildBootstrappedAPK (group disabled) failed: %v", err)
	}
	if outNoPass.HasOpsPassword || outNoPass.Payload.OpsPasswordHash != "" {
		t.Fatalf("expected group explicit disable to omit opsPasswordHash, got %+v", outNoPass.Payload)
	}

	// Custom temporary plaintext password overrides explicit disable and is hashed on the fly (zero plaintext!)
	customPlain := "OneTimePass!789"
	outCustom, err := svc.BuildBootstrappedAPK(ota.BootstrapBuildRequest{
		ServerUrls:         []string{"http://192.168.1.50:5000"},
		PreferLan:          true,
		TokenID:            grpTok.ID,
		IncludeOpsPassword: false,
		CustomOpsPassword:  customPlain,
	})
	if err != nil {
		t.Fatalf("BuildBootstrappedAPK (custom password) failed: %v", err)
	}
	if !outCustom.HasOpsPassword || !ota.IsValidOpsPasswordHash(outCustom.Payload.OpsPasswordHash) {
		t.Fatalf("expected valid custom hashed opsPasswordHash, got %+v", outCustom.Payload)
	}
	if bytes.Contains(outCustom.APKBytes, []byte(customPlain)) {
		t.Fatalf("custom plaintext password leaked in APK bytes!")
	}
	cParts := strings.Split(outCustom.Payload.OpsPasswordHash, "$")
	cSum := sha256.Sum256([]byte(cParts[1] + ":" + customPlain))
	if hex.EncodeToString(cSum[:]) != cParts[2] {
		t.Fatalf("custom opsPasswordHash digest mismatch")
	}

	// 6. CRITICAL INVARIANT: Base ApkRelease file on disk MUST remain completely untouched!
	baseBytesAfter, err := os.ReadFile(relAgent.FilePath)
	if err != nil {
		t.Fatalf("read base apk after: %v", err)
	}
	baseSumAfter := sha256.Sum256(baseBytesAfter)
	if baseSumBefore != baseSumAfter {
		t.Fatalf("base ApkRelease file was modified! before=%x after=%x", baseSumBefore, baseSumAfter)
	}
	if _, cntBase, _, _ := readZipEntryAll(t, baseBytesAfter, ota.BootstrapAssetPath); cntBase != 0 {
		t.Fatalf("base ApkRelease file must NOT contain pm_bootstrap.json")
	}
}

func TestBootstrapLinkManagerLifecycleConcurrencyAndStartupCleanup(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(config.DatabaseConfig{Driver: "sqlite", DSN: filepath.Join(dir, "links.db")})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer st.Close()
	_ = st.Seed()

	// Seed an orphan file before SetDataDir to verify startup cleanup
	tmpBootstrapDir := filepath.Join(dir, "tmp-bootstrap")
	_ = os.MkdirAll(tmpBootstrapDir, 0o700)
	orphanFile := filepath.Join(tmpBootstrapDir, "dl_orphan_stale.apk")
	_ = os.WriteFile(orphanFile, []byte("stale"), 0o600)

	svc := ota.NewService(st.DB, nil, filepath.Join(dir, "apks"))
	svc.SetDataDir(dir)

	if _, err := os.Stat(orphanFile); !os.IsNotExist(err) {
		t.Fatalf("expected startup SetDataDir to clean orphan tmp-bootstrap file, stat err=%v", err)
	}

	rawAgent := buildRichUnsignedAPK(t, ota.AgentPackageName, "2.4.0", 20400, false)
	rel, err := svc.SaveUploadedAPKWithOptions(context.Background(), "agent.apk", bytes.NewReader(rawAgent), ota.UploadAPKOptions{
		Channel:  "stable",
		Operator: "admin",
	})
	if err != nil {
		t.Fatalf("upload agent: %v", err)
	}
	_, _ = svc.ActivateRelease(rel.ID)

	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	var clockMu sync.Mutex
	svc.SetBootstrapLinkClockForTest(func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return now
	})

	// Create link 1 with maxDownloads=2, expireMinutes=1 (clamped to 5)
	link1, err := svc.CreateBootstrapLink(ota.BootstrapLinkCreateRequest{
		BootstrapBuildRequest: ota.BootstrapBuildRequest{
			ServerUrls: []string{"http://192.168.1.10:5000", "https://pm.corp.com"},
			PreferLan:  true,
		},
		ExpireMinutes:   1, // clamped to 5
		MaxDownloads:    2,
		CreatedBy:       "admin",
		LanBaseURL:      "http://192.168.1.10:5000",
		ExternalBaseURL: "https://pm.corp.com",
	})
	if err != nil {
		t.Fatalf("CreateBootstrapLink #1 failed: %v", err)
	}
	if !strings.HasPrefix(link1.Token, "dl_") || len(link1.Token) != 51 {
		t.Fatalf("expected 192-bit token dl_<48hex>, got %q (len=%d)", link1.Token, len(link1.Token))
	}
	if !link1.ExpiresAt.Equal(now.Add(5 * time.Minute)) {
		t.Fatalf("expected clamped 5m expiry %v, got %v", now.Add(5*time.Minute), link1.ExpiresAt)
	}
	if link1.DownloadPath != "/api/v1/agent/bootstrap-download/"+link1.Token ||
		link1.LanDownloadURL != "http://192.168.1.10:5000"+link1.DownloadPath ||
		link1.ExternalDownloadURL != "https://pm.corp.com"+link1.DownloadPath {
		t.Fatalf("unexpected link URLs: %+v", link1)
	}

	// Create link 2 10 seconds later -> ListBootstrapLinks must return link2 first (newest first)
	clockMu.Lock()
	now = now.Add(10 * time.Second)
	clockMu.Unlock()

	link2, err := svc.CreateBootstrapLink(ota.BootstrapLinkCreateRequest{
		BootstrapBuildRequest: ota.BootstrapBuildRequest{
			ServerUrls: []string{"http://192.168.1.10:5000"},
			PreferLan:  true,
		},
		ExpireMinutes: 30,
		CreatedBy:     "admin",
	})
	if err != nil {
		t.Fatalf("CreateBootstrapLink #2 failed: %v", err)
	}
	listed := svc.ListBootstrapLinks()
	if len(listed) != 2 || listed[0].Token != link2.Token || listed[1].Token != link1.Token {
		t.Fatalf("expected newest-first order [link2, link1], got %+v", listed)
	}

	// Peek does NOT consume download quota
	if peeked, err := svc.PeekBootstrapLink(link1.Token); err != nil || peeked.DownloadCount != 0 {
		t.Fatalf("PeekBootstrapLink unexpected: meta=%+v err=%v", peeked, err)
	}

	// Concurrent ConsumeBootstrapLink race test: 10 goroutines against maxDownloads=2 -> strictly 2 succeed
	var okCnt, exhaustedCnt int32
	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			fp, _, err := svc.ConsumeBootstrapLink(link1.Token)
			if err == nil {
				if _, statErr := os.Stat(fp); statErr != nil {
					t.Errorf("consumed file missing: %v", statErr)
				}
				atomic.AddInt32(&okCnt, 1)
			} else if errors.Is(err, ota.ErrBootstrapLinkExhausted) {
				atomic.AddInt32(&exhaustedCnt, 1)
			} else {
				t.Errorf("unexpected error: %v", err)
			}
		}()
	}
	wg.Wait()
	if okCnt != 2 || exhaustedCnt != 8 {
		t.Fatalf("expected strictly 2 ok + 8 exhausted, got ok=%d exhausted=%d", okCnt, exhaustedCnt)
	}

	// Revoke link2 deletes file on disk immediately
	link2File := filepath.Join(tmpBootstrapDir, link2.Token+".apk")
	if _, err := os.Stat(link2File); err != nil {
		t.Fatalf("expected link2 temp apk to exist before revoke: %v", err)
	}
	if err := svc.RevokeBootstrapLink(link2.Token); err != nil {
		t.Fatalf("RevokeBootstrapLink failed: %v", err)
	}
	if _, err := os.Stat(link2File); !os.IsNotExist(err) {
		t.Fatalf("expected link2 temp apk removed on revoke, stat err=%v", err)
	}
	if _, _, err := svc.ConsumeBootstrapLink(link2.Token); !errors.Is(err, ota.ErrBootstrapLinkNotFound) {
		t.Fatalf("expected ErrBootstrapLinkNotFound after revoke, got %v", err)
	}

	// Advance clock past link1 expiry -> CleanupExpiredBootstrapLinks deletes link1 and its disk file
	link1File := filepath.Join(tmpBootstrapDir, link1.Token+".apk")
	clockMu.Lock()
	now = now.Add(10 * time.Minute)
	clockMu.Unlock()

	cleaned := svc.CleanupExpiredBootstrapLinks()
	if cleaned != 1 {
		t.Fatalf("expected 1 expired link cleaned, got %d", cleaned)
	}
	if _, err := os.Stat(link1File); !os.IsNotExist(err) {
		t.Fatalf("expected expired link1 disk file removed, stat err=%v", err)
	}
	if len(svc.ListBootstrapLinks()) != 0 {
		t.Fatalf("expected 0 remaining links after cleanup")
	}
}

func TestBootstrapInjectOnRealAndroidAgentReleaseAPK(t *testing.T) {
	realAPK := filepath.Join("..", "..", "..", "android", "app", "build", "outputs", "apk", "release", "app-release.apk")
	if _, err := os.Stat(realAPK); err != nil {
		t.Skipf("real Android release APK not found at %s, skipping real APK bootstrap test", realAPK)
	}

	dir := t.TempDir()
	st, err := store.Open(config.DatabaseConfig{Driver: "sqlite", DSN: filepath.Join(dir, "real_bs.db")})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer st.Close()
	_ = st.Seed()

	svc := ota.NewService(st.DB, nil, filepath.Join(dir, "apks"))
	svc.SetDataDir(dir)

	f, err := os.Open(realAPK)
	if err != nil {
		t.Fatalf("open real APK: %v", err)
	}
	rel, err := svc.SaveUploadedAPKWithOptions(context.Background(), "app-release.apk", f, ota.UploadAPKOptions{
		Channel:  "stable",
		Operator: "admin",
	})
	_ = f.Close()
	if err != nil {
		t.Fatalf("SaveUploadedAPKWithOptions on real APK: %v", err)
	}
	_, _ = svc.ActivateRelease(rel.ID)

	out, err := svc.BuildBootstrappedAPK(ota.BootstrapBuildRequest{
		ServerUrls:        []string{"http://192.168.10.8:5000", "https://pm.example.com"},
		PreferLan:         true,
		CustomOpsPassword: "RealApkPass!2026",
	})
	if err != nil {
		t.Fatalf("BuildBootstrappedAPK on real Android APK failed: %v", err)
	}
	if bytes.Contains(out.APKBytes, []byte("RealApkPass!2026")) {
		t.Fatalf("plaintext password leaked in real Android APK")
	}

	outPath := filepath.Join(dir, "real-bootstrapped.apk")
	if err := os.WriteFile(outPath, out.APKBytes, 0o644); err != nil {
		t.Fatalf("write real-bootstrapped.apk: %v", err)
	}
	if err := ota.VerifyAPKNoNativeLibs(outPath); err != nil {
		t.Fatalf("VerifyAPKNoNativeLibs failed: %v", err)
	}
	verifyStoredEntriesAligned(t, out.APKBytes)

	sigInfo, err := ota.ExtractAPKSigningInfo(outPath)
	if err != nil || sigInfo.SignatureChecksum != out.SignatureChecksum || len(sigInfo.Schemes) != 3 {
		t.Fatalf("ExtractAPKSigningInfo failed on real bootstrapped APK: info=%+v err=%v", sigInfo, err)
	}
	runApksignerVerifyIfAvailable(t, svc, outPath, out.SignatureChecksum)
}
