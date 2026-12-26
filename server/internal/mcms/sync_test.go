package mcms_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/phonemanager/phonemanager-server/internal/config"
	"github.com/phonemanager/phonemanager-server/internal/mcms"
	"github.com/phonemanager/phonemanager-server/internal/model"
	"github.com/phonemanager/phonemanager-server/internal/store"
)

func TestMcmsV5MockReconciliationAndPushBack(t *testing.T) {
	st, err := store.Open(config.DatabaseConfig{
		Driver: "sqlite",
		DSN:    filepath.Join(t.TempDir(), "mcms.db"),
	})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer st.Close()

	var putCount atomic.Int32
	mockMcms := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Access-Key") != "ak_test123" || r.Header.Get("X-Secret-Key") != "sk_secret456" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.Method == http.MethodGet && r.URL.Path == "/api/open/phone" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"total": 2,
				"data": []mcms.PhoneDTO{
					{
						ID:                    101,
						Code:                  "SJ-2026-0001",
						Brand:                 "", // missing -> triggers hardware pushback
						Model:                 "",
						IMEI:                  "861234567890001",
						DeviceStatus:          "in_use",
						CustodianEmployeeName: "张三",
						Location:              "3号直播间",
					},
					{
						ID:                    102,
						Code:                  "SJ-2026-0002",
						Brand:                 "Xiaomi",
						Model:                 "23116PN5BC",
						SerialNumber:          "SN-XM-9988",
						DeviceStatus:          "in_stock",
						CustodianEmployeeName: "资产库房",
						Location:              "A区机架",
					},
				},
			})
			return
		}
		if r.Method == http.MethodPut && r.URL.Path == "/api/open/phone/101" {
			putCount.Add(1)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"code":0}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer mockMcms.Close()

	// Seed 3 local devices: 1 matches IMEI, 1 matches SN, 1 unmatched
	d1 := model.Device{DeviceUUID: "u1", Name: "Phone1", Brand: "Samsung", Model: "SM-S928B", TotalStorageGB: 256, IMEI: "861234567890001", Status: 1}
	d2 := model.Device{DeviceUUID: "u2", Name: "Phone2", SerialNumber: "sn-xm-9988", Status: 1}
	d3 := model.Device{DeviceUUID: "u3", Name: "Phone3", SerialNumber: "UNMATCHED", Status: 1}
	st.DB.Create(&d1)
	st.DB.Create(&d2)
	st.DB.Create(&d3)

	svc := mcms.NewSyncService(st.DB)
	if err := svc.SaveConfig(mcms.Config{
		Enabled:           true,
		BaseURL:           mockMcms.URL,
		AccessKey:         "ak_test123",
		SecretKey:         "sk_secret456",
		PushBackHardware:  true,
		AutoBindAssetCode: true,
	}); err != nil {
		t.Fatalf("SaveConfig failed: %v", err)
	}

	logEntry, err := svc.SyncNow(context.Background(), "manual")
	if err != nil {
		t.Fatalf("SyncNow failed: %v", err)
	}
	if logEntry.TotalRemote != 2 || logEntry.MatchedCount != 2 || logEntry.UnmatchedCount != 1 || logEntry.PushedBackCount != 1 {
		t.Fatalf("unexpected sync log counts: %+v", logEntry)
	}
	if putCount.Load() != 1 {
		t.Fatalf("expected 1 hardware pushback PUT call, got %d", putCount.Load())
	}

	st.DB.First(&d1, d1.ID)
	if d1.McmsPhoneID != 101 || d1.McmsAssetCode != "SJ-2026-0001" || d1.McmsCustodianName != "张三" || d1.AssetCode != "SJ-2026-0001" {
		t.Fatalf("device 1 MCMS fields not updated properly: %+v", d1)
	}
	st.DB.First(&d2, d2.ID)
	if d2.McmsPhoneID != 102 || d2.McmsAssetStatus != "in_stock" {
		t.Fatalf("device 2 MCMS fields not updated properly: %+v", d2)
	}
}
