package api_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/phonemanager/phonemanager-server/internal/model"
)

func createWebAdbTestUser(t *testing.T, h http.Handler, adminHdr map[string]string, username string, perms []string, groupIDs []uint) map[string]string {
	t.Helper()

	rec, env := doJSON(t, h, http.MethodPost, "/api/v1/roles", map[string]any{
		"code":            "role_" + username,
		"name":            "Role " + username,
		"dataScope":       "custom_groups",
		"permissionCodes": perms,
		"groupIds":        groupIDs,
	}, adminHdr)
	if rec.Code != http.StatusOK || env["code"].(float64) != 0 {
		t.Fatalf("create role for %s failed: %d %s", username, rec.Code, rec.Body.String())
	}
	roleID := uint(env["data"].(map[string]any)["id"].(float64))

	rec, env = doJSON(t, h, http.MethodPost, "/api/v1/users", map[string]any{
		"username": username,
		"password": "Password2026!",
		"roleIds":  []uint{roleID},
	}, adminHdr)
	if rec.Code != http.StatusOK || env["code"].(float64) != 0 {
		t.Fatalf("create user %s failed: %d %s", username, rec.Code, rec.Body.String())
	}

	rec, env = doJSON(t, h, http.MethodPost, "/api/v1/auth/login", map[string]string{
		"username": username,
		"password": "Password2026!",
	}, nil)
	if rec.Code != http.StatusOK || env["code"].(float64) != 0 {
		t.Fatalf("login user %s failed: %d %s", username, rec.Code, rec.Body.String())
	}
	token := env["data"].(map[string]any)["token"].(string)
	return map[string]string{"Authorization": "Bearer " + token}
}

func TestWebAdbAuditAndSyncFromUSB(t *testing.T) {
	h, st := setupTestRouter(t)

	// Login as admin to bootstrap roles & users
	rec, env := doJSON(t, h, http.MethodPost, "/api/v1/auth/login", map[string]string{
		"username": "admin",
		"password": "admin123",
	}, nil)
	if rec.Code != http.StatusOK || env["code"].(float64) != 0 {
		t.Fatalf("admin login failed: %d %s", rec.Code, rec.Body.String())
	}
	adminHdr := map[string]string{"Authorization": "Bearer " + env["data"].(map[string]any)["token"].(string)}

	// Prepare two isolated device groups and one device in each
	grpA := model.DeviceGroup{Code: "webadb_grp_a", Name: "WebADB分组A"}
	grpB := model.DeviceGroup{Code: "webadb_grp_b", Name: "WebADB分组B"}
	if err := st.DB.Create(&grpA).Error; err != nil {
		t.Fatalf("create grpA: %v", err)
	}
	if err := st.DB.Create(&grpB).Error; err != nil {
		t.Fatalf("create grpB: %v", err)
	}

	devA := model.Device{
		DeviceUUID: "webadb-dev-a-uuid",
		Name:       "测试设备A",
		GroupID:    grpA.ID,
		Status:     1,
	}
	devB := model.Device{
		DeviceUUID: "webadb-dev-b-uuid",
		Name:       "测试设备B",
		GroupID:    grpB.ID,
		Status:     1,
	}
	if err := st.DB.Create(&devA).Error; err != nil {
		t.Fatalf("create devA: %v", err)
	}
	if err := st.DB.Create(&devB).Error; err != nil {
		t.Fatalf("create devB: %v", err)
	}

	// webadbUserA has ONLY device:webadb:remote scoped to grpA (no device:usb:provision)
	webadbUserAHdr := createWebAdbTestUser(t, h, adminHdr, "webadb_user_a", []string{"device:webadb:remote"}, []uint{grpA.ID})
	// viewerUserA lacks device:webadb:remote (only device:list) scoped to grpA
	viewerUserAHdr := createWebAdbTestUser(t, h, adminHdr, "webadb_viewer_a", []string{"device:list"}, []uint{grpA.ID})

	// 1. Authorized user reports app_uninstall -> 200 OK, strictly 1 SysAuditLog row with Action="webadb:app_uninstall", Method="ADB"
	t.Run("AuthorizedAppUninstallSingleAuditLog", func(t *testing.T) {
		st.DB.Where("1 = 1").Delete(&model.SysAuditLog{})

		auditPath := fmt.Sprintf("/api/v1/devices/%d/webadb/audit", devA.ID)
		rec, res := doJSON(t, h, http.MethodPost, auditPath, map[string]any{
			"action": "app_uninstall",
			"target": "com.example.unwanted",
			"result": "success",
			"detail": "pm uninstall com.example.unwanted -> Success",
		}, webadbUserAHdr)
		if rec.Code != http.StatusOK || res["code"].(float64) != 0 {
			t.Fatalf("expected 200 OK for webadb audit, got %d: %s", rec.Code, rec.Body.String())
		}
		data, ok := res["data"].(map[string]any)
		if !ok || data["recorded"] != true {
			t.Fatalf("expected data.recorded=true, got %+v", res["data"])
		}

		var logs []model.SysAuditLog
		if err := st.DB.Find(&logs).Error; err != nil {
			t.Fatalf("query audit logs: %v", err)
		}
		if len(logs) != 1 {
			t.Fatalf("expected exactly 1 SysAuditLog row (AuditMiddleware must not duplicate), got %d: %+v", len(logs), logs)
		}
		got := logs[0]
		if got.Username != "webadb_user_a" {
			t.Fatalf("expected username=webadb_user_a, got %q", got.Username)
		}
		if got.Action != "webadb:app_uninstall" {
			t.Fatalf("expected action=webadb:app_uninstall, got %q", got.Action)
		}
		if got.Resource != "device" || got.ResourceID != fmt.Sprintf("%d", devA.ID) {
			t.Fatalf("unexpected resource=%q resourceId=%q", got.Resource, got.ResourceID)
		}
		if got.Method != "ADB" {
			t.Fatalf("expected method=ADB, got %q", got.Method)
		}
		if got.Path != auditPath || got.StatusCode != http.StatusOK {
			t.Fatalf("unexpected path=%q statusCode=%d", got.Path, got.StatusCode)
		}
		for _, want := range []string{devA.Name, devA.DeviceUUID, "result=success", "target=com.example.unwanted", "detail=pm uninstall com.example.unwanted -> Success"} {
			if !strings.Contains(got.Detail, want) {
				t.Fatalf("expected audit detail %q to contain %q", got.Detail, want)
			}
		}
	})

	// 1b. Verify action sanitization, default result, and target/detail length truncation
	t.Run("SanitizationAndTruncation", func(t *testing.T) {
		st.DB.Where("1 = 1").Delete(&model.SysAuditLog{})

		longTarget := strings.Repeat("包", 300)
		longDetail := strings.Repeat("详", 1200)
		dirtyAction := "  shell:cmd_run-1.0!@#$%^&*()/" + strings.Repeat("x", 80)

		auditPath := fmt.Sprintf("/api/v1/devices/%d/webadb/audit", devA.ID)
		rec, res := doJSON(t, h, http.MethodPost, auditPath, map[string]any{
			"action": dirtyAction,
			"target": longTarget,
			"detail": longDetail,
		}, webadbUserAHdr)
		if rec.Code != http.StatusOK || res["code"].(float64) != 0 {
			t.Fatalf("expected 200 OK, got %d: %s", rec.Code, rec.Body.String())
		}

		var logs []model.SysAuditLog
		st.DB.Find(&logs)
		if len(logs) != 1 {
			t.Fatalf("expected 1 audit log, got %d", len(logs))
		}
		got := logs[0]
		if !strings.HasPrefix(got.Action, "webadb:shell:cmd_run-1.0") {
			t.Fatalf("unexpected sanitized action: %q", got.Action)
		}
		if len(strings.TrimPrefix(got.Action, "webadb:")) != 64 {
			t.Fatalf("expected sanitized action max length 64, got %d (%q)", len(strings.TrimPrefix(got.Action, "webadb:")), got.Action)
		}
		if !strings.Contains(got.Detail, "result=success") {
			t.Fatalf("expected default result=success in detail %q", got.Detail)
		}
		if !utf8.ValidString(got.Detail) {
			t.Fatalf("truncated detail is not valid UTF-8")
		}
		if strings.Contains(got.Detail, strings.Repeat("包", 257)) {
			t.Fatalf("target was not truncated to <= 256 runes")
		}
		if strings.Contains(got.Detail, strings.Repeat("详", 1025)) {
			t.Fatalf("detail was not truncated to <= 1024 runes")
		}
	})

	// 2. Empty or completely invalid action returns 400 Bad Request
	t.Run("EmptyActionReturns400", func(t *testing.T) {
		auditPath := fmt.Sprintf("/api/v1/devices/%d/webadb/audit", devA.ID)
		for _, badAction := range []string{"", "   ", "!!!@@@###"} {
			rec, res := doJSON(t, h, http.MethodPost, auditPath, map[string]any{
				"action": badAction,
				"target": "com.example.foo",
			}, webadbUserAHdr)
			if rec.Code != http.StatusBadRequest || res["code"].(float64) != 400 {
				t.Fatalf("expected 400 for action=%q, got status=%d body=%s", badAction, rec.Code, rec.Body.String())
			}
		}
	})

	// 3. Cross-group unauthorized access returns 403 Forbidden
	t.Run("CrossGroupReturns403", func(t *testing.T) {
		auditPath := fmt.Sprintf("/api/v1/devices/%d/webadb/audit", devB.ID)
		rec, res := doJSON(t, h, http.MethodPost, auditPath, map[string]any{
			"action": "app_uninstall",
			"target": "com.example.other",
		}, webadbUserAHdr)
		if rec.Code != http.StatusForbidden || res["code"].(float64) != 403 {
			t.Fatalf("expected 403 for cross-group device audit, got status=%d body=%s", rec.Code, rec.Body.String())
		}
	})

	// 4. User without device:webadb:remote permission returns 403 Forbidden
	t.Run("MissingPermissionReturns403", func(t *testing.T) {
		auditPath := fmt.Sprintf("/api/v1/devices/%d/webadb/audit", devA.ID)
		rec, res := doJSON(t, h, http.MethodPost, auditPath, map[string]any{
			"action": "app_uninstall",
			"target": "com.example.demo",
		}, viewerUserAHdr)
		if rec.Code != http.StatusForbidden || res["code"].(float64) != 403 {
			t.Fatalf("expected 403 for user missing device:webadb:remote, got status=%d body=%s", rec.Code, rec.Body.String())
		}
	})

	// 5. User with ONLY device:webadb:remote can invoke POST /api/v1/devices/sync-from-usb (not 403)
	t.Run("RemoteWebAdbUserCanSyncFromUSB", func(t *testing.T) {
		rec, res := doJSON(t, h, http.MethodPost, "/api/v1/devices/sync-from-usb", map[string]any{
			"deviceUuid":     devA.DeviceUUID,
			"groupId":        grpA.ID,
			"manufacturer":   "Xiaomi",
			"brand":          "Xiaomi",
			"model":          "23116PN5BC",
			"serialNumber":   "SN-REMOTE-WEBADB-001",
			"androidVersion": "14",
			"sdkInt":         34,
		}, webadbUserAHdr)
		if rec.Code != http.StatusOK || res["code"].(float64) != 0 {
			t.Fatalf("expected 200 OK for webadb:remote user calling sync-from-usb, got status=%d body=%s", rec.Code, rec.Body.String())
		}

		var updated model.Device
		if err := st.DB.First(&updated, devA.ID).Error; err != nil {
			t.Fatalf("reload devA: %v", err)
		}
		if updated.SerialNumber != "SN-REMOTE-WEBADB-001" || updated.Model != "23116PN5BC" {
			t.Fatalf("expected hardware fields updated via sync-from-usb, got sn=%q model=%q", updated.SerialNumber, updated.Model)
		}

		// User lacking both device:usb:provision and device:webadb:remote is still rejected with 403
		rec, _ = doJSON(t, h, http.MethodPost, "/api/v1/devices/sync-from-usb", map[string]any{
			"deviceUuid": devA.DeviceUUID,
			"groupId":    grpA.ID,
		}, viewerUserAHdr)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("expected 403 for viewer calling sync-from-usb, got %d: %s", rec.Code, rec.Body.String())
		}

		// Cross-group DataScope is still enforced on sync-from-usb
		rec, _ = doJSON(t, h, http.MethodPost, "/api/v1/devices/sync-from-usb", map[string]any{
			"deviceUuid": devB.DeviceUUID,
		}, webadbUserAHdr)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("expected 403 for cross-group sync-from-usb, got %d: %s", rec.Code, rec.Body.String())
		}
	})

	// 6. DataScope regression: sync-from-usb must reject cross-group implicit merge before merging
	t.Run("SyncFromUSBRejectsCrossGroupMerge", func(t *testing.T) {
		mergeA := model.Device{
			DeviceUUID: "merge-scope-uuid-a",
			Name:       "合并隔离A",
			GroupID:    grpA.ID,
			IMEI:       "860088880000101",
			Status:     1,
		}
		mergeB := model.Device{
			DeviceUUID: "merge-scope-uuid-b",
			Name:       "合并隔离B",
			GroupID:    grpB.ID,
			IMEI:       "860088880000202",
			Status:     1,
		}
		if err := st.DB.Create(&mergeA).Error; err != nil {
			t.Fatalf("create mergeA: %v", err)
		}
		if err := st.DB.Create(&mergeB).Error; err != nil {
			t.Fatalf("create mergeB: %v", err)
		}

		// UUID in grpA + IMEI in grpB -> must return 403 and leave both devices untouched
		rec, _ := doJSON(t, h, http.MethodPost, "/api/v1/devices/sync-from-usb", map[string]any{
			"deviceUuid": mergeA.DeviceUUID,
			"imei":       mergeB.IMEI,
		}, webadbUserAHdr)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("expected 403 for cross-group merge (uuid in A, imei in B), got %d: %s", rec.Code, rec.Body.String())
		}

		// Reverse: UUID in grpB + IMEI in grpA -> must also return 403
		rec, _ = doJSON(t, h, http.MethodPost, "/api/v1/devices/sync-from-usb", map[string]any{
			"deviceUuid": mergeB.DeviceUUID,
			"imei":       mergeA.IMEI,
		}, webadbUserAHdr)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("expected 403 for cross-group merge (uuid in B, imei in A), got %d: %s", rec.Code, rec.Body.String())
		}

		var cnt int64
		st.DB.Model(&model.Device{}).Where("id IN ?", []uint{mergeA.ID, mergeB.ID}).Count(&cnt)
		if cnt != 2 {
			t.Fatalf("expected both devices to remain unmerged (count=2), got %d", cnt)
		}
	})

	// 7. DataScope regression: custom_groups user creating new device with groupId=0 cannot fall back into unauthorized default group
	t.Run("SyncFromUSBRejectsUnauthorizedDefaultGroupFallback", func(t *testing.T) {
		const blockedUUID = "new-device-default-group-blocked"
		rec, _ := doJSON(t, h, http.MethodPost, "/api/v1/devices/sync-from-usb", map[string]any{
			"deviceUuid": blockedUUID,
			"model":      "Pixel 9",
		}, webadbUserAHdr)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("expected 403 when custom_groups user omits groupId for new device, got %d: %s", rec.Code, rec.Body.String())
		}

		var cnt int64
		st.DB.Model(&model.Device{}).Where("device_uuid = ?", blockedUUID).Count(&cnt)
		if cnt != 0 {
			t.Fatalf("expected 0 devices created in unauthorized default group, got %d", cnt)
		}

		// Explicitly targeting authorized grpA succeeds
		const allowedUUID = "new-device-grp-a-allowed"
		rec, res := doJSON(t, h, http.MethodPost, "/api/v1/devices/sync-from-usb", map[string]any{
			"deviceUuid": allowedUUID,
			"groupId":    grpA.ID,
			"model":      "Pixel 9",
		}, webadbUserAHdr)
		if rec.Code != http.StatusOK || res["code"].(float64) != 0 {
			t.Fatalf("expected 200 OK when creating device in authorized grpA, got %d: %s", rec.Code, rec.Body.String())
		}
	})
}
