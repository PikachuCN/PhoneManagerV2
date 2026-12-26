package ota_test

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/phonemanager/phonemanager-server/internal/config"
	"github.com/phonemanager/phonemanager-server/internal/model"
	"github.com/phonemanager/phonemanager-server/internal/ota"
	"github.com/phonemanager/phonemanager-server/internal/store"
)

func buildSyntheticAPKWithExtraFiles(t *testing.T, pkg, verName string, verCode, minSdk int, extras map[string][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, err := zw.Create("AndroidManifest.xml")
	if err != nil {
		t.Fatalf("create manifest entry: %v", err)
	}
	_, _ = w.Write(buildSyntheticAXML(pkg, verName, verCode, minSdk, true))
	for name, content := range extras {
		ew, eErr := zw.Create(name)
		if eErr != nil {
			t.Fatalf("create extra entry %s: %v", name, eErr)
		}
		_, _ = ew.Write(content)
	}
	_ = zw.Close()
	return buf.Bytes()
}

func TestSourceBuildCommitCheckAndVersionBump(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(config.DatabaseConfig{Driver: "sqlite", DSN: filepath.Join(dir, "sb_ver.db")})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer st.Close()
	_ = st.Seed()

	svc := ota.NewService(st.DB, nil, filepath.Join(dir, "apks"))
	svc.SetDataDir(dir)

	// 1. CheckRemoteAndroidCommit via mock GitHub Commits API
	ghSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/PikachuCN/PhoneManagerV2/commits" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if r.URL.Query().Get("sha") != "main" || r.URL.Query().Get("path") != "android" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(w).Encode([]map[string]any{
			{
				"sha": "abc1234567890def1234567890abcdef12345678",
				"commit": map[string]any{
					"message": "修复(客户端): 优化蜂窝切换稳定性\n\n详细说明第二行",
				},
			},
		})
	}))
	defer ghSrv.Close()

	sha, msg, err := ota.CheckRemoteAndroidCommit(context.Background(), "PikachuCN/PhoneManagerV2", "main", "android", "", ghSrv.URL)
	if err != nil {
		t.Fatalf("CheckRemoteAndroidCommit failed: %v", err)
	}
	if sha != "abc1234567890def1234567890abcdef12345678" || msg != "修复(客户端): 优化蜂窝切换稳定性" {
		t.Fatalf("unexpected commit check result: sha=%q msg=%q", sha, msg)
	}

	// 2. ParseGradleDefaultVersion on Kotlin Elvis fallback syntax (matches real android/app/build.gradle.kts)
	gradleElvis := filepath.Join(dir, "build1.gradle.kts")
	_ = os.WriteFile(gradleElvis, []byte(`
val propVersionCode = (project.findProperty("versionCode") as String?)?.toIntOrNull()
val propVersionName = (project.findProperty("versionName") as String?)?.trim()
defaultConfig {
    versionCode = propVersionCode ?: 20100
    versionName = if (!propVersionName.isNullOrEmpty()) propVersionName else "2.1.0"
}
`), 0o644)
	vc, vn := ota.ParseGradleDefaultVersion(gradleElvis)
	if vc != 20100 {
		t.Fatalf("expected elvis versionCode 20100, got %d", vc)
	}

	// Direct syntax
	gradleDirect := filepath.Join(dir, "build2.gradle.kts")
	_ = os.WriteFile(gradleDirect, []byte(`
defaultConfig {
    versionCode = 20200
    versionName = "2.2.0"
}
`), 0o644)
	vc2, vn2 := ota.ParseGradleDefaultVersion(gradleDirect)
	if vc2 != 20200 || vn2 != "2.2.0" {
		t.Fatalf("expected direct 20200/2.2.0, got %d/%q", vc2, vn2)
	}
	_ = vn

	// 3. Monotonic ComputeNextVersion across existing DB rows
	code1, name1 := svc.ComputeNextVersion(gradleDirect, ota.AgentPackageName, "abc1234567")
	if code1 != 20200 || name1 != "2.2.0-dev.abc1234" {
		t.Fatalf("unexpected first ComputeNextVersion: %d %q", code1, name1)
	}

	st.DB.Create(&model.ApkRelease{
		PackageName:    ota.AgentPackageName,
		VersionCode:    20205,
		VersionName:    "2.2.0-dev.oldsha1",
		Channel:        "beta",
		Abi:            "universal",
		FileName:       "old.apk",
		FilePath:       filepath.Join(dir, "old.apk"),
		Sha256:         "deadbeef",
		IsAgentPackage: true,
	})
	code2, name2 := svc.ComputeNextVersion(gradleDirect, ota.AgentPackageName, "fed9876543")
	if code2 != 20206 || name2 != "2.2.0-dev.fed9876" {
		t.Fatalf("expected bumped 20206 / 2.2.0-dev.fed9876, got %d %q", code2, name2)
	}
}

func TestSourceBuildZeroSoGuardLocalEnginePromoteAndCancel(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(config.DatabaseConfig{Driver: "sqlite", DSN: filepath.Join(dir, "sb_local.db")})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer st.Close()
	_ = st.Seed()

	svc := ota.NewService(st.DB, nil, filepath.Join(dir, "apks"))
	svc.SetDataDir(dir)

	// 1. Verify zero-.so hard rule rejects APK containing lib/arm64-v8a/libfrpc.so
	badAPKPath := filepath.Join(dir, "bad-with-so.apk")
	_ = os.WriteFile(badAPKPath, buildSyntheticAPKWithExtraFiles(t, ota.AgentPackageName, "2.1.0", 20100, 26, map[string][]byte{
		"lib/arm64-v8a/libfrpc.so": []byte("ELF-FAKE"),
	}), 0o644)
	if err := ota.VerifyAPKNoNativeLibs(badAPKPath); err == nil {
		t.Fatalf("expected VerifyAPKNoNativeLibs to reject APK with .so file")
	}

	// Seed one beta device and one stable device
	devBeta := model.Device{DeviceUUID: "dev-beta-1", Name: "Beta1", GroupID: 1, Status: 1, AgentVersionCode: 20000, AgentChannel: "beta"}
	devStable := model.Device{DeviceUUID: "dev-stable-1", Name: "Stable1", GroupID: 1, Status: 1, AgentVersionCode: 20000, AgentChannel: "stable"}
	st.DB.Create(&devBeta)
	st.DB.Create(&devStable)

	const commit1 = "1111111222222233333334444444555555566666"
	ghSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode([]map[string]any{
			{
				"sha": commit1,
				"commit": map[string]any{
					"message": "新增(客户端): 源码自动构建测试提交",
				},
			},
		})
	}))
	defer ghSrv.Close()

	_, _ = svc.SaveAutomationConfig(ota.AutomationConfig{
		GitHubRepo:             "PikachuCN/PhoneManagerV2",
		GitHubAPIBase:          ghSrv.URL,
		AutoUpgradeEnabled:     true,
		AutoUpgradeChannels:    []string{"stable", "beta"},
		AutoUpgradeMode:        "silent",
		MaxConsecutiveFailures: 3,
	})
	_, _ = svc.SaveSourceBuildConfig(ota.SourceBuildConfig{
		Enabled:             true,
		Engine:              "local",
		Repo:                "PikachuCN/PhoneManagerV2",
		Branch:              "main",
		WatchPath:           "android",
		PollIntervalMinutes: 15,
		TargetChannel:       "beta",
		AutoActivate:        true,
		AutoPushUpgrade:     true,
		EmbedServerURLMode:  "empty",
	})

	// 2. Local engine hook producing valid signed 0-.so APK
	const mockChecksum = "MockKeystoreChecksumUrlSafeBase64_012345678"
	svc.SetLocalBuildHook(func(ctx context.Context, task *model.AgentBuildTask, cfg *ota.SourceBuildConfig, logLine func(string)) (string, string, error) {
		logLine("mock gradle assembleRelease start")
		outPath := filepath.Join(dir, fmt.Sprintf("built-%d.apk", task.VersionCode))
		apk := buildSyntheticAPK(t, ota.AgentPackageName, task.VersionName, task.VersionCode, 26, true)
		if err := os.WriteFile(outPath, apk, 0o644); err != nil {
			return "", "", err
		}
		logLine("mock gradle BUILD SUCCESSFUL")
		return outPath, mockChecksum, nil
	})

	res, err := svc.TriggerSourceBuild(context.Background(), ota.SourceBuildTriggerRequest{
		TriggerType: "manual",
		TriggerBy:   "admin",
		SyncWait:    true,
	}, "http://127.0.0.1:5000")
	if err != nil || !res.Triggered || res.Task == nil || res.Task.Status != "success" {
		t.Fatalf("expected successful local source build, got res=%+v err=%v", res, err)
	}
	if res.Task.ReleaseID == 0 || !res.Task.AutoActivated || res.Task.AutoUpgradeCount != 1 {
		t.Fatalf("expected active beta release + 1 beta auto-upgrade task, got %+v", res.Task)
	}
	if !strings.Contains(res.Task.LogText, "BUILD SUCCESSFUL") {
		t.Fatalf("expected task logText to capture build output, got %q", res.Task.LogText)
	}

	// Verify ListBuildTasks omits logText while GetBuildTask returns it
	list, total := svc.ListBuildTasks(1, 10)
	if total != 1 || len(list) != 1 || list[0].LogText != "" {
		t.Fatalf("ListBuildTasks must omit logText, got total=%d logLen=%d", total, len(list[0].LogText))
	}
	detail, err := svc.GetBuildTask(res.Task.ID)
	if err != nil || !strings.Contains(detail.LogText, "BUILD SUCCESSFUL") {
		t.Fatalf("GetBuildTask must return full logText")
	}

	// 3. Second non-forced trigger must skip as up_to_date
	skipRes, err := svc.TriggerSourceBuild(context.Background(), ota.SourceBuildTriggerRequest{
		TriggerType: "scheduled",
		Force:       false,
		SyncWait:    true,
	}, "http://127.0.0.1:5000")
	if err != nil || !skipRes.Skipped || skipRes.Triggered {
		t.Fatalf("expected second trigger on same commit to skip, got %+v err=%v", skipRes, err)
	}

	// 4. Promote beta -> stable (independent file copy + activates stable + auto-upgrades stable device)
	var betaRel model.ApkRelease
	st.DB.First(&betaRel, res.Task.ReleaseID)
	if betaRel.Source != "source_build" || betaRel.SourceCommit != commit1 || betaRel.SignatureChecksum != mockChecksum {
		t.Fatalf("unexpected source_build release metadata: %+v", betaRel)
	}

	prom, err := svc.PromoteRelease(betaRel.ID, "stable", "admin", "http://127.0.0.1:5000", true)
	if err != nil {
		t.Fatalf("PromoteRelease failed: %v", err)
	}
	if prom.Release.Channel != "stable" || !prom.Release.IsActive || prom.Release.ID == betaRel.ID {
		t.Fatalf("unexpected promoted release: %+v", prom.Release)
	}
	if prom.Release.FilePath == betaRel.FilePath {
		t.Fatalf("promoted release must have independent file copy on disk")
	}
	if prom.AutoUpgradeCreated != 1 {
		t.Fatalf("expected 1 auto-upgrade task for stable device on promote, got %d", prom.AutoUpgradeCreated)
	}
	// Deleting original beta file must NOT affect promoted stable APK
	_ = os.Remove(betaRel.FilePath)
	if _, err := os.Stat(prom.Release.FilePath); err != nil {
		t.Fatalf("promoted stable APK file should survive beta file removal: %v", err)
	}

	// 5. CancelBuild on an in-flight task
	started := make(chan struct{})
	svc.SetLocalBuildHook(func(ctx context.Context, task *model.AgentBuildTask, cfg *ota.SourceBuildConfig, logLine func(string)) (string, string, error) {
		close(started)
		<-ctx.Done()
		return "", "", ctx.Err()
	})
	cancelTrig, err := svc.TriggerSourceBuild(context.Background(), ota.SourceBuildTriggerRequest{
		TriggerType: "manual",
		Force:       true,
	}, "http://127.0.0.1:5000")
	if err != nil || cancelTrig.Task == nil {
		t.Fatalf("failed to start cancellable task: %v", err)
	}
	<-started
	if err := svc.CancelBuild(cancelTrig.Task.ID); err != nil {
		t.Fatalf("CancelBuild failed: %v", err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		tk, _ := svc.GetBuildTask(cancelTrig.Task.ID)
		if tk != nil && tk.Status == "cancelled" {
			return
		}
		time.Sleep(30 * time.Millisecond)
	}
	tk, _ := svc.GetBuildTask(cancelTrig.Task.ID)
	t.Fatalf("expected task status cancelled, got %+v", tk)
}

func TestSourceBuildCloudActionsEngine(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(config.DatabaseConfig{Driver: "sqlite", DSN: filepath.Join(dir, "sb_cloud.db")})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer st.Close()
	_ = st.Seed()

	svc := ota.NewService(st.DB, nil, filepath.Join(dir, "apks"))
	svc.SetDataDir(dir)
	svc.SetCloudPollInterval(25 * time.Millisecond)

	const commitSHA = "abcdef1234567890abcdef1234567890abcdef12"
	const expectedSig = "CloudExtractedSigChecksum_UrlSafeBase64_999"

	var dispatchedInputs map[string]string
	var pollCount int32
	var ghURL string

	ghSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer ghp_cloud_test_token" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/repos/PikachuCN/PhoneManagerV2/commits":
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{"sha": commitSHA, "commit": map[string]any{"message": "feat(android): cloud test"}},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/repos/PikachuCN/PhoneManagerV2/actions/workflows/build-agent-source.yml/dispatches":
			var body struct {
				Ref    string            `json:"ref"`
				Inputs map[string]string `json:"inputs"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			dispatchedInputs = body.Inputs
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodGet && r.URL.Path == "/repos/PikachuCN/PhoneManagerV2/actions/workflows/build-agent-source.yml/runs":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"workflow_runs": []map[string]any{
					{
						"id":         987654,
						"html_url":   "https://github.com/PikachuCN/PhoneManagerV2/actions/runs/987654",
						"status":     "in_progress",
						"conclusion": "",
						"created_at": time.Now().UTC().Format(time.RFC3339),
					},
				},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/repos/PikachuCN/PhoneManagerV2/actions/runs/987654":
			c := atomic.AddInt32(&pollCount, 1)
			status, conclusion := "in_progress", ""
			if c >= 2 {
				status, conclusion = "completed", "success"
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":         987654,
				"html_url":   "https://github.com/PikachuCN/PhoneManagerV2/actions/runs/987654",
				"status":     status,
				"conclusion": conclusion,
			})
		case r.Method == http.MethodGet && r.URL.Path == "/repos/PikachuCN/PhoneManagerV2/actions/runs/987654/artifacts":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"artifacts": []map[string]any{
					{
						"name":                 "agent-source-build-" + dispatchedInputs["build_id"],
						"archive_download_url": ghURL + "/download-artifact.zip",
						"expired":              false,
					},
				},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/download-artifact.zip":
			verCode := 20000
			_, _ = fmt.Sscanf(dispatchedInputs["version_code"], "%d", &verCode)
			apkBytes := buildSyntheticAPK(t, ota.AgentPackageName, dispatchedInputs["version_name"], verCode, 26, true)

			var zbuf bytes.Buffer
			zw := zip.NewWriter(&zbuf)
			fw, _ := zw.Create("PhoneManager-Agent-release.apk")
			_, _ = fw.Write(apkBytes)
			sw, _ := zw.Create("android-signature-info.txt")
			_, _ = sw.Write([]byte("PACKAGE: com.mcms.phonemanager.agent\nSIGNATURE_CHECKSUM: " + expectedSig + "\n"))
			_ = zw.Close()

			w.Header().Set("Content-Type", "application/zip")
			_, _ = w.Write(zbuf.Bytes())
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer ghSrv.Close()
	ghURL = ghSrv.URL

	_, _ = svc.SaveAutomationConfig(ota.AutomationConfig{
		GitHubRepo:          "PikachuCN/PhoneManagerV2",
		GitHubAPIBase:       ghSrv.URL,
		GitHubToken:         "ghp_cloud_test_token",
		AutoUpgradeEnabled:  true,
		AutoUpgradeChannels: []string{"beta"},
	})
	_, _ = svc.SaveSourceBuildConfig(ota.SourceBuildConfig{
		Enabled:              true,
		Engine:               "github_actions",
		Repo:                 "PikachuCN/PhoneManagerV2",
		Branch:               "main",
		WatchPath:            "android",
		TargetChannel:        "beta",
		AutoActivate:         true,
		AutoPushUpgrade:      true,
		EmbedServerURLMode:   "custom",
		CustomServerURL:      "https://pm.example.com",
		EmbedEnrollmentToken: "PM-CUSTOM-TOK",
	})

	res, err := svc.TriggerSourceBuild(context.Background(), ota.SourceBuildTriggerRequest{
		TriggerType: "manual",
		TriggerBy:   "admin",
		Engine:      "github_actions",
		SyncWait:    true,
	}, "https://pm.example.com")
	if err != nil || !res.Triggered || res.Task == nil || res.Task.Status != "success" {
		t.Fatalf("expected cloud build success, got res=%+v err=%v", res, err)
	}
	if res.Task.CloudRunID != 987654 || res.Task.CloudRunURL == "" {
		t.Fatalf("expected CloudRunID=987654, got %+v", res.Task)
	}
	if dispatchedInputs["server_url"] != "https://pm.example.com" || dispatchedInputs["enrollment_token"] != "PM-CUSTOM-TOK" {
		t.Fatalf("unexpected cloud dispatch inputs: %+v", dispatchedInputs)
	}

	var rel model.ApkRelease
	if err := st.DB.First(&rel, res.Task.ReleaseID).Error; err != nil {
		t.Fatalf("expected imported cloud release: %v", err)
	}
	if rel.SignatureChecksum != expectedSig || !rel.IsActive || rel.Channel != "beta" || rel.Source != "source_build" {
		t.Fatalf("unexpected imported cloud release: %+v", rel)
	}
}

func TestManagedKeystoreGenerateAndUpload(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(config.DatabaseConfig{Driver: "sqlite", DSN: filepath.Join(dir, "ks.db")})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer st.Close()

	svc := ota.NewService(st.DB, nil, filepath.Join(dir, "apks"))
	svc.SetDataDir(dir)

	// Invalid keystore upload must be rejected
	if _, err := svc.UploadKeystore(strings.NewReader("definitely not a keystore"), "pass123", "myalias", "", ""); err == nil {
		t.Fatalf("expected invalid magic bytes keystore upload to fail")
	}

	// Test GenerateKeystore if JDK keytool is available on host
	env := svc.DetectBuildEnvironment()
	if env.JavaHome == "" {
		t.Skip("skipping keytool GenerateKeystore test: no JDK on host")
	}

	info, err := svc.GenerateKeystore(ota.GenerateKeystoreRequest{
		Alias:        "pm_test_key",
		CommonName:   "PM Test",
		Organization: "MCMS",
		ValidityDays: 3650,
	})
	if err != nil {
		t.Fatalf("GenerateKeystore failed: %v", err)
	}
	if !info.Configured || info.Alias != "pm_test_key" || len(info.SignatureChecksum) != 43 || info.CertSha256Hex == "" {
		t.Fatalf("unexpected KeystoreInfo: %+v", info)
	}

	// Public JSON serialization must NEVER contain password fields
	rawJSON, _ := json.Marshal(info)
	if strings.Contains(strings.ToLower(string(rawJSON)), "password") {
		t.Fatalf("KeystoreInfo JSON leaked password field: %s", string(rawJSON))
	}

	// Overwrite protection when force=false
	if _, err := svc.GenerateKeystore(ota.GenerateKeystoreRequest{Alias: "other", Force: false}); err == nil {
		t.Fatalf("expected GenerateKeystore with force=false to reject overwrite")
	}

	// Re-upload the generated keystore file into a fresh service directory
	ksFile := filepath.Join(dir, "keystore", "agent-release.keystore")
	ksBytes, err := os.ReadFile(ksFile)
	if err != nil {
		t.Fatalf("read generated keystore: %v", err)
	}
	// Read password from private on-disk metadata to test UploadKeystore verification
	metaBytes, _ := os.ReadFile(filepath.Join(dir, "keystore", "keystore.json"))
	var privMeta struct {
		StorePassword string `json:"storePassword"`
	}
	_ = json.Unmarshal(metaBytes, &privMeta)

	dir2 := t.TempDir()
	svc2 := ota.NewService(st.DB, nil, filepath.Join(dir2, "apks"))
	svc2.SetDataDir(dir2)
	upInfo, err := svc2.UploadKeystore(bytes.NewReader(ksBytes), privMeta.StorePassword, "pm_test_key", "", "")
	if err != nil {
		t.Fatalf("UploadKeystore failed: %v", err)
	}
	if upInfo.SignatureChecksum != info.SignatureChecksum {
		t.Fatalf("uploaded keystore checksum mismatch: got %q want %q", upInfo.SignatureChecksum, info.SignatureChecksum)
	}
}
