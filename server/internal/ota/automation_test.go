package ota_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/phonemanager/phonemanager-server/internal/config"
	"github.com/phonemanager/phonemanager-server/internal/model"
	"github.com/phonemanager/phonemanager-server/internal/ota"
	"github.com/phonemanager/phonemanager-server/internal/store"
)

func TestAutoOtaDefaultsSignatureChecksumAndCircuitBreaker(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(config.DatabaseConfig{Driver: "sqlite", DSN: filepath.Join(dir, "auto_ota.db")})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer st.Close()
	_ = st.Seed()

	svc := ota.NewService(st.DB, nil, filepath.Join(dir, "apks"))

	// 1. Out-of-the-box defaults bound to PikachuCN/PhoneManagerV2
	defCfg := svc.GetAutomationConfig()
	if defCfg.GitHubRepo != "PikachuCN/PhoneManagerV2" || !defCfg.AutoSyncEnabled || !defCfg.AutoActivateOnSync || !defCfg.AutoUpgradeEnabled {
		t.Fatalf("unexpected default AutomationConfig: %+v", defCfg)
	}

	// Token masking & preservation
	savedCfg, err := svc.SaveAutomationConfig(ota.AutomationConfig{
		GitHubRepo:             "PikachuCN/PhoneManagerV2",
		GitHubToken:            "ghp_secret_token_123",
		AutoSyncEnabled:        true,
		SyncIntervalMinutes:    15,
		SyncIncludePrerelease:  true,
		AutoActivateOnSync:     true,
		AutoUpgradeEnabled:     true,
		AutoUpgradeChannels:    []string{"stable", "beta"},
		AutoUpgradeMode:        "silent",
		MaxConsecutiveFailures: 3,
	})
	if err != nil {
		t.Fatalf("SaveAutomationConfig failed: %v", err)
	}
	if !savedCfg.HasGitHubToken || savedCfg.GitHubToken != "" {
		t.Fatalf("expected masked token with hasGithubToken=true, got %+v", savedCfg)
	}
	// Empty token on subsequent save preserves token
	savedCfg2, _ := svc.SaveAutomationConfig(ota.AutomationConfig{
		GitHubRepo:          "PikachuCN/PhoneManagerV2",
		AutoSyncEnabled:     true,
		AutoActivateOnSync:  true,
		AutoUpgradeEnabled:  true,
		SyncIntervalMinutes: 20,
	})
	if !savedCfg2.HasGitHubToken {
		t.Fatalf("expected empty token save to preserve existing token")
	}

	// 2. Graceful handling of 0 releases / 404 on GitHub
	emptyGH := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("[]"))
	}))
	defer emptyGH.Close()

	noRelRes, err := svc.SyncFromGitHubWithOptions(context.Background(), ota.GitHubSyncOptions{
		Repo:              "PikachuCN/PhoneManagerV2",
		APIBase:           emptyGH.URL,
		IncludePrerelease: true,
	})
	if err != nil || noRelRes.Status != "no_release" {
		t.Fatalf("expected graceful no_release, got res=%+v err=%v", noRelRes, err)
	}

	// 3. Seed lagging device (v20000, stable) and manual-channel device (v20000, manual)
	devStable := model.Device{DeviceUUID: "dev-auto-1", Name: "Auto1", GroupID: 1, Status: 1, AgentVersionCode: 20000, AgentVersionName: "2.0.0", AgentChannel: "stable"}
	devManual := model.Device{DeviceUUID: "dev-manual-1", Name: "Manual1", GroupID: 1, Status: 1, AgentVersionCode: 20000, AgentVersionName: "2.0.0", AgentChannel: "manual"}
	st.DB.Create(&devStable)
	st.DB.Create(&devManual)

	// Mock GitHub release with APK + android-signature-info.txt
	apkBytes := buildSyntheticAPK(t, "com.mcms.phonemanager.agent", "2.2.0", 20200, 26, true)
	const expectedSig = "pA8_xYz123-UrlSafeBase64ChecksumValue456"

	var ghURL string
	ghSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/PikachuCN/PhoneManagerV2/releases":
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{
					"tag_name":   "v2.2.0",
					"body":       "Auto OTA release",
					"prerelease": false,
					"draft":      false,
					"html_url":   "https://github.com/PikachuCN/PhoneManagerV2/releases/tag/v2.2.0",
					"assets": []map[string]any{
						{
							"name":                 "android-signature-info.txt",
							"browser_download_url": ghURL + "/dl/sig.txt",
							"url":                  ghURL + "/dl/sig.txt",
						},
						{
							"name":                 "PhoneManager-Agent-v2.2.0-release.apk",
							"browser_download_url": ghURL + "/dl/app.apk",
							"url":                  ghURL + "/dl/app.apk",
						},
					},
				},
			})
		case "/dl/sig.txt":
			_, _ = w.Write([]byte("PACKAGE: com.mcms.phonemanager.agent\nSIGNATURE_CHECKSUM: " + expectedSig + "\n"))
		case "/dl/app.apk":
			_, _ = w.Write(apkBytes)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer ghSrv.Close()
	ghURL = ghSrv.URL

	syncRes, err := svc.SyncFromGitHubWithOptions(context.Background(), ota.GitHubSyncOptions{
		Repo:              "PikachuCN/PhoneManagerV2",
		APIBase:           ghSrv.URL,
		IncludePrerelease: true,
		AutoActivate:      true,
		AutoUpgrade:       true,
	})
	if err != nil {
		t.Fatalf("SyncFromGitHubWithOptions failed: %v", err)
	}
	if ota.ExtractSignatureChecksum("SIGNATURE_CHECKSUM: "+expectedSig) != expectedSig {
		t.Fatalf("ExtractSignatureChecksum helper failed")
	}
	ksInfo := svc.GetKeystoreInfo()
	if !ksInfo.Configured || len(ksInfo.SignatureChecksum) != 43 {
		t.Fatalf("expected enterprise keystore auto-initialized during GitHub sync, got %+v", ksInfo)
	}
	if len(syncRes.Imported) != 1 || !syncRes.Imported[0].SignedByServer || syncRes.Imported[0].SignatureChecksum != ksInfo.SignatureChecksum || !syncRes.Imported[0].IsActive {
		t.Fatalf("expected imported active APK auto-resigned with enterprise keystore checksum %s, got %+v", ksInfo.SignatureChecksum, syncRes.Imported)
	}
	if syncRes.Imported[0].UpstreamSha256 == "" || syncRes.Imported[0].UpstreamSha256 == syncRes.Imported[0].Sha256 {
		t.Fatalf("expected upstreamSha256 recorded and distinct from resigned sha256: %+v", syncRes.Imported[0])
	}
	if syncRes.AutoUpgradeTasks != 1 {
		t.Fatalf("expected 1 auto-upgrade task (stable only, skipping manual), got %d", syncRes.AutoUpgradeTasks)
	}

	// Idempotent EnsureAutoUpgradeForDevice must not duplicate existing active task
	if svc.EnsureAutoUpgradeForDevice(&devStable, "") {
		t.Fatalf("EnsureAutoUpgradeForDevice must be idempotent when task already exists")
	}

	// 4. 3-strike consecutive failure circuit breaker -> switches devStable.AgentChannel to "manual"
	var task1 model.OtaTask
	st.DB.Where("device_id = ?", devStable.ID).Order("id DESC").First(&task1)
	svc.ReconcilePhaseFromHeartbeat(devStable.ID, task1.ID, "FAILED", 0, "download error 1", 20000)

	// Failure 2
	if !svc.EnsureAutoUpgradeForDevice(&devStable, "") {
		t.Fatalf("expected retry #2 enqueued before hitting 3 failures")
	}
	var task2 model.OtaTask
	st.DB.Where("device_id = ?", devStable.ID).Order("id DESC").First(&task2)
	svc.ReconcilePhaseFromHeartbeat(devStable.ID, task2.ID, "FAILED", 0, "download error 2", 20000)

	// Failure 3 -> must trip circuit breaker to "manual"!
	if !svc.EnsureAutoUpgradeForDevice(&devStable, "") {
		t.Fatalf("expected retry #3 enqueued before hitting 3 failures")
	}
	var task3 model.OtaTask
	st.DB.Where("device_id = ?", devStable.ID).Order("id DESC").First(&task3)
	svc.ReconcilePhaseFromHeartbeat(devStable.ID, task3.ID, "FAILED", 0, "install error 3", 20000)

	st.DB.First(&devStable, devStable.ID)
	if devStable.AgentChannel != "manual" {
		t.Fatalf("expected 3 consecutive failures to trip agentChannel='manual', got %q", devStable.AgentChannel)
	}
	if svc.EnsureAutoUpgradeForDevice(&devStable, "") {
		t.Fatalf("circuit-broken manual device must not receive further auto-upgrade tasks")
	}
}
