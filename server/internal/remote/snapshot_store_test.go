package remote_test

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/phonemanager/phonemanager-server/internal/remote"
)

func TestSnapshotStoreSaveThrottleAndCooldown(t *testing.T) {
	dir := t.TempDir()
	ss := remote.NewSnapshotStore(dir)

	webp1 := []byte("RIFF\x10\x00\x00\x00WEBPVP8 fake1")
	rawMsg1, _ := json.Marshal(map[string]any{
		"format": "webp",
		"width":  360,
		"height": 780,
		"data":   base64.StdEncoding.EncodeToString(webp1),
	})
	ss.HandleSnapshotResult(7, rawMsg1)

	gotBytes, meta1, err := ss.Read(7)
	if err != nil || string(gotBytes) != string(webp1) || meta1.Width != 360 || meta1.ETag == "" {
		t.Fatalf("Read snapshot 7 failed: len=%d meta=%+v err=%v", len(gotBytes), meta1, err)
	}

	// Sampled acc_frame within 3s must be throttled (keeps webp1)
	webp2 := []byte("RIFF\x10\x00\x00\x00WEBPVP8 fake2")
	rawMsg2, _ := json.Marshal(map[string]any{
		"format": "webp",
		"width":  360,
		"height": 780,
		"data":   base64.StdEncoding.EncodeToString(webp2),
	})
	ss.HandleAccFrameSampled(7, rawMsg2)
	gotAfterSample, _, _ := ss.Read(7)
	if string(gotAfterSample) != string(webp1) {
		t.Fatalf("expected sampled acc_frame within 3s to be throttled")
	}

	// Cooldown guard
	if !ss.AllowCapture(7, 5*time.Second) {
		t.Fatalf("first AllowCapture should pass")
	}
	if ss.AllowCapture(7, 5*time.Second) {
		t.Fatalf("second AllowCapture within 5s must be throttled")
	}

	// Hot disk discovery for external demo/seed file
	_ = os.WriteFile(filepath.Join(dir, "99.webp"), webp2, 0o644)
	if meta99, ok := ss.GetMeta(99); !ok || meta99.Size != len(webp2) {
		t.Fatalf("expected hot disk discovery for 99.webp, got ok=%v meta=%+v", ok, meta99)
	}
}
