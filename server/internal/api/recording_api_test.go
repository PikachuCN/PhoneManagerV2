package api_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"github.com/phonemanager/phonemanager-server/internal/api"
	"github.com/phonemanager/phonemanager-server/internal/auth"
	"github.com/phonemanager/phonemanager-server/internal/config"
	"github.com/phonemanager/phonemanager-server/internal/mcms"
	"github.com/phonemanager/phonemanager-server/internal/model"
	"github.com/phonemanager/phonemanager-server/internal/ota"
	"github.com/phonemanager/phonemanager-server/internal/remote"
	"github.com/phonemanager/phonemanager-server/internal/socks5"
	"github.com/phonemanager/phonemanager-server/internal/store"
	"github.com/phonemanager/phonemanager-server/internal/tunnel"
	"github.com/phonemanager/phonemanager-server/internal/worker"
	"github.com/xtaci/smux"
)

func buildSyntheticMP4(extra []byte) []byte {
	// Valid ISO BMFF ftyp box (20 bytes) + mdat payload
	header := []byte{
		0x00, 0x00, 0x00, 0x14, // box size = 20
		'f', 't', 'y', 'p', // box type = ftyp
		'i', 's', 'o', 'm', // major brand
		0x00, 0x00, 0x02, 0x00, // minor version
		'm', 'p', '4', '1', // compatible brand
	}
	out := make([]byte, 0, len(header)+len(extra))
	out = append(out, header...)
	out = append(out, extra...)
	return out
}

func doMultipartUpload(
	t *testing.T,
	h http.Handler,
	urlPath string,
	fields map[string]string,
	fileName string,
	fileBytes []byte,
	headers map[string]string,
) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	for k, v := range fields {
		if err := mw.WriteField(k, v); err != nil {
			t.Fatalf("write multipart field %s: %v", k, err)
		}
	}
	fw, err := mw.CreateFormFile("file", fileName)
	if err != nil {
		t.Fatalf("create form file: %v", err)
	}
	if _, err := fw.Write(fileBytes); err != nil {
		t.Fatalf("write file bytes: %v", err)
	}
	if err := mw.Close(); err != nil {
		t.Fatalf("close multipart writer: %v", err)
	}

	req := httptest.NewRequest(http.MethodPost, urlPath, &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	var parsed map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &parsed)
	return rec, parsed
}

func TestRecordingEndToEndLifecycleRangeRBACAndCloudSync(t *testing.T) {
	gin.SetMode(gin.TestMode)
	dir := t.TempDir()
	cfg := config.Default()
	if cfg.Retention.RecordingDays != 7 {
		t.Fatalf("expected default Retention.RecordingDays=7, got %d", cfg.Retention.RecordingDays)
	}
	cfg.Server.DataDir = dir
	cfg.Server.GinMode = "test"
	cfg.Database.Driver = "sqlite"
	cfg.Database.DSN = filepath.Join(dir, "rec_test.db")
	cfg.Auth.JWTSecret = "test-jwt-secret-recording-0123456789abcdef0123456789"
	cfg.Socks5.Enabled = false

	st, err := store.Open(cfg.Database)
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer st.Close()
	if err := st.Seed(); err != nil {
		t.Fatalf("seed db: %v", err)
	}

	// Verify seeded projection.autoConfirm remote config
	var projCfg model.AgentRemoteConfig
	if err := st.DB.Where("group_id = 0 AND cfg_key = ?", "projection.autoConfirm").First(&projCfg).Error; err != nil || projCfg.Value != "true" {
		t.Fatalf("expected seeded projection.autoConfirm=true, got err=%v row=%+v", err, projCfg)
	}

	hub := tunnel.NewHub()
	defer hub.CloseAll()
	socksSrv := socks5.NewServer(st.DB, hub, cfg.Socks5)
	portMgr := socks5.NewPortManager(st.DB, hub, socksSrv, cfg.Socks5)
	otaSvc := ota.NewService(st.DB, hub, filepath.Join(dir, "apks"))
	otaSvc.SetDataDir(dir)
	cfgCache := worker.NewRemoteConfigCache(st.DB)
	hbProc := worker.NewHeartbeatProcessor(st.DB, otaSvc, cfgCache, nil, nil, "")
	accHub := remote.NewAccessibilityHub(st.DB, hub)
	hub.OnAccMessage = func(sess *tunnel.AgentSession, msg *tunnel.ControlMessage) {
		accHub.HandleAgentMessage(sess, msg)
	}

	srv := api.NewServer(api.Dependencies{
		Cfg:       cfg,
		BuildInfo: config.BuildInfo{Version: "2.4.0-test"},
		Store:     st,
		JWT:       auth.NewJWTManager(cfg.Auth.JWTSecret, 24),
		Hub:       hub,
		SocksSrv:  socksSrv,
		PortMgr:   portMgr,
		WebAdbGW:  remote.NewWebAdbGateway(st.DB, hub),
		AccHub:    accHub,
		OtaSvc:    otaSvc,
		McmsSvc:   mcms.NewSyncService(st.DB),
		CfgCache:  cfgCache,
		HbProc:    hbProc,
		AlertEval: worker.NewAlertEvaluator(st.DB, hub),
	})
	h := srv.Router()

	httpSrv := httptest.NewServer(h)
	defer httpSrv.Close()
	wsBase := "ws" + strings.TrimPrefix(httpSrv.URL, "http")

	// 1. Login as superadmin
	rec, env := doJSON(t, h, http.MethodPost, "/api/v1/auth/login", map[string]string{
		"username": "admin",
		"password": "admin123",
	}, nil)
	if rec.Code != 200 {
		t.Fatalf("admin login failed: %s", rec.Body.String())
	}
	adminToken := env["data"].(map[string]any)["token"].(string)
	adminHdr := map[string]string{"Authorization": "Bearer " + adminToken}

	// 2. Enroll Device A in default group
	rec, env = doJSON(t, h, http.MethodPost, "/api/v1/agent/enroll", map[string]any{
		"deviceUuid":       "rec-dev-uuid-1",
		"enrollmentToken":  "PM-DEFAULT-ENROLL-2026",
		"model":            "Pixel 8",
		"agentVersionCode": 24000,
		"agentVersionName": "2.4.0",
	}, nil)
	if rec.Code != 200 {
		t.Fatalf("enroll failed: %s", rec.Body.String())
	}
	enrollData := env["data"].(map[string]any)
	devID := uint(enrollData["deviceId"].(float64))
	devSecret := enrollData["deviceSecret"].(string)
	agentHdr := map[string]string{
		"X-Device-UUID":   "rec-dev-uuid-1",
		"X-Device-Secret": devSecret,
	}

	// 3. Connect mock Agent Smux v2 tunnel to receive commands and send record_status
	dialHdr := http.Header{}
	dialHdr.Set("X-Device-UUID", "rec-dev-uuid-1")
	dialHdr.Set("X-Device-Secret", devSecret)
	agentWS, _, err := websocket.DefaultDialer.Dial(wsBase+"/api/v1/agent/tunnel", dialHdr)
	if err != nil {
		t.Fatalf("agent dial tunnel: %v", err)
	}
	defer agentWS.Close()
	smuxClient, err := smux.Client(tunnel.NewWSNetConn(agentWS), tunnel.SmuxConfig())
	if err != nil {
		t.Fatalf("smux client: %v", err)
	}
	defer smuxClient.Close()
	ctrlStream, err := smuxClient.OpenStream()
	if err != nil {
		t.Fatalf("open control stream: %v", err)
	}
	_, _ = ctrlStream.Write([]byte{tunnel.StreamControlRPC})

	agentMsgs := make(chan *tunnel.ControlMessage, 16)
	go func() {
		for {
			m, err := tunnel.ReadControlFrame(ctrlStream)
			if err != nil {
				return
			}
			agentMsgs <- m
		}
	}()
	time.Sleep(120 * time.Millisecond)

	// 4. Reject invalid durationSec (<5 or >300)
	rec, _ = doJSON(t, h, http.MethodPost, fmt.Sprintf("/api/v1/devices/%d/recordings/start", devID), map[string]any{
		"durationSec": 301,
	}, adminHdr)
	if rec.Code != 400 {
		t.Fatalf("expected 400 for durationSec=301, got %d: %s", rec.Code, rec.Body.String())
	}

	// 5. Start valid recording -> verify start_screen_record command dispatched with exact contract payload
	rec, env = doJSON(t, h, http.MethodPost, fmt.Sprintf("/api/v1/devices/%d/recordings/start", devID), map[string]any{
		"durationSec":   45,
		"maxWidth":      720,
		"maxFps":        24,
		"bitrateKbps":   2000,
		"triggerSource": "detail",
	}, adminHdr)
	if rec.Code != 200 || env["code"].(float64) != 0 {
		t.Fatalf("start recording failed: %d %s", rec.Code, rec.Body.String())
	}
	recData := env["data"].(map[string]any)
	recID := uint(recData["id"].(float64))
	recUID := recData["recordingUid"].(string)
	if recData["status"] != "pending" || !strings.HasPrefix(recUID, "rec-") {
		t.Fatalf("unexpected created recording: %+v", recData)
	}

	// Verify mock Agent received start_screen_record command
	select {
	case m := <-agentMsgs:
		if m.Type != tunnel.MsgCommand {
			t.Fatalf("expected command message, got %s", m.Type)
		}
		var cmd struct {
			CommandType string         `json:"commandType"`
			Payload     map[string]any `json:"payload"`
		}
		_ = json.Unmarshal(m.Payload, &cmd)
		if cmd.CommandType != "start_screen_record" {
			t.Fatalf("expected start_screen_record, got %q", cmd.CommandType)
		}
		if cmd.Payload["recordingUid"] != recUID ||
			int(cmd.Payload["durationSec"].(float64)) != 45 ||
			int(cmd.Payload["maxWidth"].(float64)) != 720 ||
			int(cmd.Payload["maxFps"].(float64)) != 24 ||
			int(cmd.Payload["bitrate"].(float64)) != 2000000 ||
			cmd.Payload["autoConfirm"] != true {
			t.Fatalf("unexpected start_screen_record payload: %+v", cmd.Payload)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for start_screen_record command")
	}

	// 6. Concurrent start while active -> MUST return 409 Conflict
	rec, _ = doJSON(t, h, http.MethodPost, fmt.Sprintf("/api/v1/devices/%d/recordings/start", devID), map[string]any{
		"durationSec": 30,
	}, adminHdr)
	if rec.Code != http.StatusConflict {
		t.Fatalf("expected 409 Conflict for concurrent recording, got %d: %s", rec.Code, rec.Body.String())
	}

	// 7. Agent reports status="recording" over Control RPC 0x03 -> DB updates
	statusRaw, _ := json.Marshal(map[string]any{
		"recordingUid": recUID,
		"status":       "recording",
		"durationSec":  10,
		"width":        720,
		"height":       1600,
		"bitrateKbps":  2000,
	})
	_ = tunnel.WriteControlFrame(ctrlStream, &tunnel.ControlMessage{
		Type:    tunnel.MsgRecordStatus,
		Ts:      time.Now().UnixMilli(),
		Payload: statusRaw,
	})
	time.Sleep(100 * time.Millisecond)

	var dbRec model.DeviceRecording
	st.DB.First(&dbRec, recID)
	if dbRec.Status != "recording" || dbRec.Height != 1600 {
		t.Fatalf("expected DB status=recording height=1600 after RPC, got %+v", dbRec)
	}

	// 8. Admin stops recording -> mock Agent receives stop_screen_record
	rec, _ = doJSON(t, h, http.MethodPost, fmt.Sprintf("/api/v1/devices/%d/recordings/stop", devID), map[string]any{
		"recordingUid": recUID,
	}, adminHdr)
	if rec.Code != 200 {
		t.Fatalf("stop recording failed: %d %s", rec.Code, rec.Body.String())
	}
	select {
	case m := <-agentMsgs:
		var cmd struct {
			CommandType string         `json:"commandType"`
			Payload     map[string]any `json:"payload"`
		}
		_ = json.Unmarshal(m.Payload, &cmd)
		if cmd.CommandType != "stop_screen_record" || cmd.Payload["recordingUid"] != recUID {
			t.Fatalf("unexpected stop command: %+v", cmd)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for stop_screen_record command")
	}

	// 9. Agent reports status="uploading" via HTTP fallback endpoint
	rec, _ = doJSON(t, h, http.MethodPost, "/api/v1/agent/recordings/status", map[string]any{
		"recordingUid": recUID,
		"status":       "uploading",
		"durationSec":  15,
	}, agentHdr)
	if rec.Code != 200 {
		t.Fatalf("agent status http failed: %d %s", rec.Code, rec.Body.String())
	}

	// 10. Upload validation: non-MP4 rejected; bad SHA-256 rejected; valid MP4 accepted!
	rec, _ = doMultipartUpload(t, h, "/api/v1/agent/recordings/upload", map[string]string{
		"recordingUid": recUID,
	}, "fake.mp4", []byte("not-a-real-mp4-video-header-bytes"), agentHdr)
	if rec.Code != 400 {
		t.Fatalf("expected 400 for non-MP4 file, got %d: %s", rec.Code, rec.Body.String())
	}

	mp4Bytes := buildSyntheticMP4(bytes.Repeat([]byte("mdat0123456789abcdef"), 16))
	sum := sha256.Sum256(mp4Bytes)
	mp4Sha := hex.EncodeToString(sum[:])

	rec, _ = doMultipartUpload(t, h, "/api/v1/agent/recordings/upload", map[string]string{
		"recordingUid": recUID,
		"sha256":       strings.Repeat("0", 64),
	}, "video.mp4", mp4Bytes, agentHdr)
	if rec.Code != 400 {
		t.Fatalf("expected 400 for SHA-256 mismatch, got %d: %s", rec.Code, rec.Body.String())
	}

	rec, env = doMultipartUpload(t, h, "/api/v1/agent/recordings/upload", map[string]string{
		"recordingUid": recUID,
		"durationSec":  "15",
		"width":        "720",
		"height":       "1600",
		"bitrateKbps":  "1950",
		"sha256":       mp4Sha,
	}, "video.mp4", mp4Bytes, agentHdr)
	if rec.Code != 200 || env["code"].(float64) != 0 {
		t.Fatalf("valid MP4 upload failed: %d %s", rec.Code, rec.Body.String())
	}
	uploaded := env["data"].(map[string]any)
	if uploaded["status"] != "ready" || int64(uploaded["fileSize"].(float64)) != int64(len(mp4Bytes)) || uploaded["sha256"] != mp4Sha {
		t.Fatalf("unexpected uploaded recording metadata: %+v", uploaded)
	}
	// Ensure FilePath is never leaked in JSON
	if _, leaked := uploaded["filePath"]; leaked {
		t.Fatalf("FilePath must not be serialized in JSON")
	}

	// 11. List recordings returns id DESC + activeRecording == nil
	rec, env = doJSON(t, h, http.MethodGet, fmt.Sprintf("/api/v1/devices/%d/recordings", devID), nil, adminHdr)
	if rec.Code != 200 {
		t.Fatalf("list recordings failed: %d %s", rec.Code, rec.Body.String())
	}
	listData := env["data"].(map[string]any)
	if int(listData["total"].(float64)) != 1 || listData["activeRecording"] != nil {
		t.Fatalf("unexpected list response: %+v", listData)
	}

	// 12. Stream with ?token=<jwt> and HTTP Range: bytes=0-15 -> 206 Partial Content
	streamURL := fmt.Sprintf("/api/v1/devices/%d/recordings/%d/stream?token=%s", devID, recID, adminToken)
	rangeReq := httptest.NewRequest(http.MethodGet, streamURL, nil)
	rangeReq.Header.Set("Range", "bytes=0-15")
	rangeRec := httptest.NewRecorder()
	h.ServeHTTP(rangeRec, rangeReq)
	if rangeRec.Code != http.StatusPartialContent {
		t.Fatalf("expected 206 Partial Content for Range request, got %d: %s", rangeRec.Code, rangeRec.Body.String())
	}
	if !bytes.Equal(rangeRec.Body.Bytes(), mp4Bytes[:16]) {
		t.Fatalf("Range bytes mismatch: got %x want %x", rangeRec.Body.Bytes(), mp4Bytes[:16])
	}
	if !strings.HasPrefix(rangeRec.Header().Get("Content-Range"), fmt.Sprintf("bytes 0-15/%d", len(mp4Bytes))) {
		t.Fatalf("unexpected Content-Range: %q", rangeRec.Header().Get("Content-Range"))
	}

	// Download attachment mode (?download=1)
	dlReq := httptest.NewRequest(http.MethodGet, streamURL+"&download=1", nil)
	dlRec := httptest.NewRecorder()
	h.ServeHTTP(dlRec, dlReq)
	if dlRec.Code != http.StatusOK || !strings.Contains(dlRec.Header().Get("Content-Disposition"), "attachment;") {
		t.Fatalf("expected 200 attachment download, got code=%d disp=%q", dlRec.Code, dlRec.Header().Get("Content-Disposition"))
	}
	if !bytes.Equal(dlRec.Body.Bytes(), mp4Bytes) {
		t.Fatalf("downloaded MP4 bytes mismatch")
	}

	// 13. RBAC + Group DataScope isolation: vip_user (Group B only) MUST NOT access Device A recordings!
	grpB := model.DeviceGroup{Code: "grp-b", Name: "分组B"}
	st.DB.Create(&grpB)
	rec, env = doJSON(t, h, http.MethodPost, "/api/v1/roles", map[string]any{
		"code":            "grp_b_ops",
		"name":            "B组运维",
		"dataScope":       "custom_groups",
		"permissionCodes": []string{"device:list", "device:command", "device:accessibility:control", "device:delete", "ota:push"},
		"groupIds":        []uint{grpB.ID},
	}, adminHdr)
	roleID := uint(env["data"].(map[string]any)["id"].(float64))
	doJSON(t, h, http.MethodPost, "/api/v1/users", map[string]any{
		"username": "grpb_user",
		"password": "password123",
		"roleIds":  []uint{roleID},
	}, adminHdr)
	_, loginEnv := doJSON(t, h, http.MethodPost, "/api/v1/auth/login", map[string]string{
		"username": "grpb_user",
		"password": "password123",
	}, nil)
	grpBToken := loginEnv["data"].(map[string]any)["token"].(string)
	grpBHdr := map[string]string{"Authorization": "Bearer " + grpBToken}

	for _, tc := range []struct {
		method string
		path   string
	}{
		{http.MethodGet, fmt.Sprintf("/api/v1/devices/%d/recordings", devID)},
		{http.MethodPost, fmt.Sprintf("/api/v1/devices/%d/recordings/start", devID)},
		{http.MethodPost, fmt.Sprintf("/api/v1/devices/%d/recordings/stop", devID)},
		{http.MethodGet, fmt.Sprintf("/api/v1/devices/%d/recordings/%d/stream", devID, recID)},
		{http.MethodPost, fmt.Sprintf("/api/v1/devices/%d/recordings/%d/sync-cloud", devID, recID)},
		{http.MethodDelete, fmt.Sprintf("/api/v1/devices/%d/recordings/%d", devID, recID)},
	} {
		rCross, _ := doJSON(t, h, tc.method, tc.path, map[string]any{}, grpBHdr)
		if rCross.Code != http.StatusNotFound && rCross.Code != http.StatusForbidden {
			t.Fatalf("cross-group %s %s expected 403/404, got %d: %s", tc.method, tc.path, rCross.Code, rCross.Body.String())
		}
	}

	// 14. Path traversal guard on stream
	st.DB.First(&dbRec, recID)
	origPath := dbRec.FilePath
	st.DB.Model(&model.DeviceRecording{}).Where("id = ?", recID).Update("file_path", filepath.Join(dir, "api_test_escape.mp4"))
	travReq := httptest.NewRequest(http.MethodGet, streamURL, nil)
	travRec := httptest.NewRecorder()
	h.ServeHTTP(travRec, travReq)
	if travRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden for path outside recordings dir, got %d", travRec.Code)
	}
	st.DB.Model(&model.DeviceRecording{}).Where("id = ?", recID).Update("file_path", origPath)

	// 15. Cloud storage sync (<keyPrefix>/recordings/<deviceId>/<fileName>) + 302 redirect + ?source=local + remote DELETE
	var s3Mu sync.Mutex
	s3Objects := make(map[string][]byte)
	mockS3 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodPut:
			b, _ := io.ReadAll(r.Body)
			s3Mu.Lock()
			s3Objects[r.URL.Path] = b
			s3Mu.Unlock()
			w.WriteHeader(http.StatusOK)
		case http.MethodDelete:
			s3Mu.Lock()
			delete(s3Objects, r.URL.Path)
			s3Mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusOK)
		}
	}))
	defer mockS3.Close()

	_, err = otaSvc.SaveStorageConfig(ota.OtaStorageConfig{
		Enabled:                     true,
		Provider:                    "r2",
		Endpoint:                    mockS3.URL,
		Region:                      "auto",
		Bucket:                      "pm-bucket",
		AccessKeyID:                 "AK_REC",
		SecretAccessKey:             "SK_REC",
		KeyPrefix:                   "pm-media",
		ForcePathStyle:              true,
		AccessMode:                  "presigned",
		PresignExpireSeconds:        900,
		AutoUploadOnImport:          false,
		DeleteRemoteOnReleaseDelete: true,
	})
	if err != nil {
		t.Fatalf("save storage config: %v", err)
	}

	rec, env = doJSON(t, h, http.MethodPost, fmt.Sprintf("/api/v1/devices/%d/recordings/%d/sync-cloud", devID, recID), nil, adminHdr)
	if rec.Code != 200 || env["code"].(float64) != 0 {
		t.Fatalf("sync-cloud failed: %d %s", rec.Code, rec.Body.String())
	}
	syncedObjKey := env["data"].(map[string]any)["cloudObjectKey"].(string)
	wantPrefix := fmt.Sprintf("pm-media/recordings/%d/", devID)
	if !strings.HasPrefix(syncedObjKey, wantPrefix) {
		t.Fatalf("expected cloudObjectKey prefix %q, got %q", wantPrefix, syncedObjKey)
	}
	s3Mu.Lock()
	_, inS3 := s3Objects["/pm-bucket/"+syncedObjKey]
	s3Mu.Unlock()
	if !inS3 {
		t.Fatalf("expected uploaded object at /pm-bucket/%s in mock S3", syncedObjKey)
	}

	// Default stream redirects 302 to presigned cloud URL
	redirReq := httptest.NewRequest(http.MethodGet, streamURL, nil)
	redirRec := httptest.NewRecorder()
	h.ServeHTTP(redirRec, redirReq)
	if redirRec.Code != http.StatusFound || !strings.Contains(redirRec.Header().Get("Location"), "X-Amz-Signature=") {
		t.Fatalf("expected 302 redirect to presigned cloud URL, got %d loc=%q", redirRec.Code, redirRec.Header().Get("Location"))
	}

	// ?source=local bypasses cloud redirect and serves local Range bytes
	localReq := httptest.NewRequest(http.MethodGet, streamURL+"&source=local", nil)
	localReq.Header.Set("Range", "bytes=0-7")
	localRec := httptest.NewRecorder()
	h.ServeHTTP(localRec, localReq)
	if localRec.Code != http.StatusPartialContent || !bytes.Equal(localRec.Body.Bytes(), mp4Bytes[:8]) {
		t.Fatalf("expected local 206 Range with ?source=local, got %d", localRec.Code)
	}

	// 16. DELETE recording -> deletes DB row, local file, AND remote S3 object
	rec, _ = doJSON(t, h, http.MethodDelete, fmt.Sprintf("/api/v1/devices/%d/recordings/%d", devID, recID), nil, adminHdr)
	if rec.Code != 200 {
		t.Fatalf("delete recording failed: %d %s", rec.Code, rec.Body.String())
	}
	if _, statErr := os.Stat(origPath); !os.IsNotExist(statErr) {
		t.Fatalf("expected local mp4 file deleted on DELETE, stat err=%v", statErr)
	}
	s3Mu.Lock()
	_, stillInS3 := s3Objects["/pm-bucket/"+syncedObjKey]
	s3Mu.Unlock()
	if stillInS3 {
		t.Fatalf("expected remote S3 object deleted on DELETE")
	}

	// 17. Stale zombie pending recording is auto-reaped AND projection.autoConfirm=false cannot be bypassed by autoConfirm=true
	rec, _ = doJSON(t, h, http.MethodPost, "/api/v1/remote-configs", map[string]any{
		"groupId":   0,
		"cfgKey":    "projection.autoConfirm",
		"value":     "false",
		"valueType": "bool",
	}, adminHdr)
	if rec.Code != 200 {
		t.Fatalf("disable projection.autoConfirm failed: %d %s", rec.Code, rec.Body.String())
	}

	staleTime := time.Now().UTC().Add(-5 * time.Minute)
	zombie := model.DeviceRecording{
		RecordingUID:      "rec-zombie-01",
		DeviceID:          devID,
		GroupID:           1,
		Status:            "pending",
		TargetDurationSec: 30,
		StartedAt:         staleTime,
		CreatedAt:         staleTime,
	}
	st.DB.Create(&zombie)
	rec, _ = doJSON(t, h, http.MethodPost, fmt.Sprintf("/api/v1/devices/%d/recordings/start", devID), map[string]any{
		"durationSec": 20,
		"autoConfirm": true,
	}, adminHdr)
	if rec.Code != 200 {
		t.Fatalf("expected stale zombie reaped and new recording started, got %d: %s", rec.Code, rec.Body.String())
	}
	var reaped model.DeviceRecording
	st.DB.First(&reaped, zombie.ID)
	if reaped.Status != "failed" {
		t.Fatalf("expected zombie status=failed, got %q", reaped.Status)
	}
	// Note: POST /api/v1/remote-configs above legitimately triggers a live config hot-push
	// (MsgSyncBundle or ephemeral commandType="heartbeat") on the connected mock Agent tunnel.
	// Drain any background sync notifications while waiting for the policy-gated start_screen_record command.
	deadline := time.After(3 * time.Second)
	for {
		select {
		case m := <-agentMsgs:
			if m.Type == tunnel.MsgSyncBundle {
				continue
			}
			if m.Type != tunnel.MsgCommand {
				continue
			}
			var cmd struct {
				CommandType string         `json:"commandType"`
				Payload     map[string]any `json:"payload"`
			}
			_ = json.Unmarshal(m.Payload, &cmd)
			if cmd.CommandType == "heartbeat" {
				continue
			}
			if cmd.CommandType != "start_screen_record" || cmd.Payload["autoConfirm"] != false {
				t.Fatalf("expected start_screen_record with autoConfirm=false when policy disabled, got %+v", cmd)
			}
			return
		case <-deadline:
			t.Fatalf("timed out waiting for policy-gated start_screen_record command")
		}
	}
}

func TestRecordingRetentionCleanupAndDeviceMerge(t *testing.T) {
	gin.SetMode(gin.TestMode)
	h, st, dir := setupTestRouterWithDir(t)

	recDir := filepath.Join(dir, "recordings")
	if err := os.MkdirAll(recDir, 0o755); err != nil {
		t.Fatalf("mkdir recordings: %v", err)
	}

	dev1 := model.Device{DeviceUUID: "merge-dev-1", Name: "Survivor", GroupID: 1, Status: 1}
	dev2 := model.Device{DeviceUUID: "merge-dev-2", Name: "Loser", GroupID: 1, Status: 1}
	st.DB.Create(&dev1)
	st.DB.Create(&dev2)

	oldFile := filepath.Join(recDir, "old.mp4")
	freshFile := filepath.Join(recDir, "fresh.mp4")
	loserFile := filepath.Join(recDir, "loser.mp4")
	for _, p := range []string{oldFile, freshFile, loserFile} {
		if err := os.WriteFile(p, buildSyntheticMP4([]byte("sample")), 0o644); err != nil {
			t.Fatalf("write mp4 %s: %v", p, err)
		}
	}

	now := time.Now().UTC()
	oldRec := model.DeviceRecording{
		RecordingUID: "rec-old-10d",
		DeviceID:     dev1.ID,
		GroupID:      1,
		Status:       "ready",
		FileName:     "old.mp4",
		FilePath:     oldFile,
		FileSize:     26,
		StartedAt:    now.AddDate(0, 0, -10),
		CreatedAt:    now.AddDate(0, 0, -10),
	}
	freshRec := model.DeviceRecording{
		RecordingUID: "rec-fresh-2d",
		DeviceID:     dev1.ID,
		GroupID:      1,
		Status:       "ready",
		FileName:     "fresh.mp4",
		FilePath:     freshFile,
		FileSize:     26,
		StartedAt:    now.AddDate(0, 0, -2),
		CreatedAt:    now.AddDate(0, 0, -2),
	}
	loserRec := model.DeviceRecording{
		RecordingUID: "rec-loser-1d",
		DeviceID:     dev2.ID,
		GroupID:      1,
		Status:       "ready",
		FileName:     "loser.mp4",
		FilePath:     loserFile,
		FileSize:     26,
		StartedAt:    now.AddDate(0, 0, -1),
		CreatedAt:    now.AddDate(0, 0, -1),
	}
	st.DB.Create(&oldRec)
	st.DB.Create(&freshRec)
	st.DB.Create(&loserRec)

	// 1. Run 7-day retention cleanup -> removes oldRec (10d) from DB AND disk, keeps freshRec (2d) & loserRec (1d)
	worker.RunRetentionCleanup(st.DB, config.RetentionConfig{RecordingDays: 7})

	if _, err := os.Stat(oldFile); !os.IsNotExist(err) {
		t.Fatalf("expected expired recording file %s deleted, stat err=%v", oldFile, err)
	}
	var oldCount int64
	st.DB.Model(&model.DeviceRecording{}).Where("id = ?", oldRec.ID).Count(&oldCount)
	if oldCount != 0 {
		t.Fatalf("expected expired recording DB row deleted, count=%d", oldCount)
	}
	if _, err := os.Stat(freshFile); err != nil {
		t.Fatalf("expected fresh recording file preserved: %v", err)
	}

	// 2. Device merge migrates loser's recordings to survivor
	_, loginEnv := doJSON(t, h, http.MethodPost, "/api/v1/auth/login", map[string]string{
		"username": "admin",
		"password": "admin123",
	}, nil)
	adminHdr := map[string]string{"Authorization": "Bearer " + loginEnv["data"].(map[string]any)["token"].(string)}
	rec, _ := doJSON(t, h, http.MethodPost, fmt.Sprintf("/api/v1/devices/%d/merge-from/%d", dev1.ID, dev2.ID), nil, adminHdr)
	if rec.Code != 200 {
		t.Fatalf("merge devices failed: %d %s", rec.Code, rec.Body.String())
	}
	var migrated model.DeviceRecording
	st.DB.First(&migrated, loserRec.ID)
	if migrated.DeviceID != dev1.ID {
		t.Fatalf("expected merged recording deviceId=%d, got %d", dev1.ID, migrated.DeviceID)
	}

	// 3. PurgeDeviceData deletes remaining recordings for dev1 + disk files and reports stats.Recordings == 2
	stats, err := worker.PurgeDeviceData(st.DB, dev1.ID, 0)
	if err != nil {
		t.Fatalf("PurgeDeviceData failed: %v", err)
	}
	if stats.Recordings != 2 {
		t.Fatalf("expected stats.Recordings=2, got %d", stats.Recordings)
	}
	for _, p := range []string{freshFile, loserFile} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Fatalf("expected %s deleted by PurgeDeviceData, stat err=%v", p, err)
		}
	}
}
