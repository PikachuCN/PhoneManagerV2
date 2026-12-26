package remote

import (
	"crypto/sha1"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// SnapshotMeta holds lightweight in-memory metadata for a device's latest WebP screen thumbnail.
type SnapshotMeta struct {
	DeviceID  uint      `json:"deviceId"`
	Width     int       `json:"width"`
	Height    int       `json:"height"`
	Format    string    `json:"format"`
	Size      int       `json:"size"`
	ETag      string    `json:"etag"`
	UpdatedAt time.Time `json:"updatedAt"`
}

// SnapshotStore manages per-device low-bandwidth WebP thumbnails on disk (<DataDir>/snapshots/<deviceId>.webp)
// alongside an in-memory timestamp index and 5-second capture_snapshot cooldown guard.
type SnapshotStore struct {
	dir string

	mu          sync.RWMutex
	index       map[uint]SnapshotMeta
	lastCapture map[uint]time.Time
}

func NewSnapshotStore(dir string) *SnapshotStore {
	if strings.TrimSpace(dir) == "" {
		dir = "./data/snapshots"
	}
	_ = os.MkdirAll(dir, 0o755)

	s := &SnapshotStore{
		dir:         dir,
		index:       make(map[uint]SnapshotMeta),
		lastCapture: make(map[uint]time.Time),
	}
	s.loadExistingFromDisk()
	return s
}

func (s *SnapshotStore) loadExistingFromDisk() {
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(strings.ToLower(e.Name()), ".webp") {
			continue
		}
		idPart := strings.TrimSuffix(strings.ToLower(e.Name()), ".webp")
		idNum, err := strconv.ParseUint(idPart, 10, 64)
		if err != nil || idNum == 0 {
			continue
		}
		fi, err := e.Info()
		if err != nil || fi.Size() <= 0 {
			continue
		}
		mod := fi.ModTime().UTC()
		s.index[uint(idNum)] = SnapshotMeta{
			DeviceID:  uint(idNum),
			Format:    "webp",
			Size:      int(fi.Size()),
			ETag:      fmt.Sprintf(`"%d-%d"`, idNum, mod.UnixNano()),
			UpdatedAt: mod,
		}
	}
}

func (s *SnapshotStore) filePath(deviceID uint) string {
	return filepath.Join(s.dir, fmt.Sprintf("%d.webp", deviceID))
}

// SaveBytes persists raw WebP bytes for deviceID (honoring optional minInterval sampling throttle).
func (s *SnapshotStore) SaveBytes(deviceID uint, format string, width, height int, raw []byte, minInterval time.Duration) error {
	if deviceID == 0 || len(raw) == 0 {
		return errors.New("empty snapshot payload")
	}
	now := time.Now().UTC()

	if minInterval > 0 {
		s.mu.RLock()
		prev, ok := s.index[deviceID]
		s.mu.RUnlock()
		if ok && now.Sub(prev.UpdatedAt) < minInterval {
			return nil
		}
	}

	if err := os.MkdirAll(s.dir, 0o755); err != nil {
		return err
	}
	dest := s.filePath(deviceID)
	tmp := fmt.Sprintf("%s.%d.tmp", dest, now.UnixNano())
	if err := os.WriteFile(tmp, raw, 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmp, dest); err != nil {
		_ = os.Remove(dest)
		if err2 := os.Rename(tmp, dest); err2 != nil {
			_ = os.Remove(tmp)
			return err2
		}
	}

	sum := sha1.Sum(raw)
	if format == "" {
		format = "webp"
	}
	meta := SnapshotMeta{
		DeviceID:  deviceID,
		Width:     width,
		Height:    height,
		Format:    strings.ToLower(format),
		Size:      len(raw),
		ETag:      `"` + hex.EncodeToString(sum[:8]) + `"`,
		UpdatedAt: now,
	}

	s.mu.Lock()
	s.index[deviceID] = meta
	s.mu.Unlock()
	return nil
}

// SaveBase64 decodes base64 image bytes (standard or raw) and writes the snapshot.
func (s *SnapshotStore) SaveBase64(deviceID uint, format string, width, height int, b64 string, minInterval time.Duration) error {
	b64 = strings.TrimSpace(b64)
	if idx := strings.Index(b64, ","); idx > 0 && strings.HasPrefix(b64, "data:") {
		b64 = b64[idx+1:]
	}
	if b64 == "" {
		return errors.New("empty base64 snapshot")
	}

	// Fast throttle check BEFORE base64 decoding on high-FPS acc_frame streams
	if minInterval > 0 {
		s.mu.RLock()
		prev, ok := s.index[deviceID]
		s.mu.RUnlock()
		if ok && time.Since(prev.UpdatedAt) < minInterval {
			return nil
		}
	}

	raw, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		raw, err = base64.RawStdEncoding.DecodeString(b64)
		if err != nil {
			return fmt.Errorf("decode snapshot base64: %w", err)
		}
	}
	return s.SaveBytes(deviceID, format, width, height, raw, 0)
}

// HandleSnapshotResult ingests an on-demand CONTROL_RPC "snapshot_result" frame from an Android Agent.
func (s *SnapshotStore) HandleSnapshotResult(deviceID uint, raw json.RawMessage) {
	if s == nil || deviceID == 0 || len(raw) == 0 {
		return
	}
	var payload struct {
		Format string `json:"format"`
		Width  int    `json:"width"`
		Height int    `json:"height"`
		Data   string `json:"data"`
		Error  string `json:"error"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return
	}
	if payload.Error != "" || strings.TrimSpace(payload.Data) == "" {
		return
	}
	_ = s.SaveBase64(deviceID, payload.Format, payload.Width, payload.Height, payload.Data, 0)
}

// HandleAccFrameSampled opportunistically refreshes the Device Wall thumbnail at most once every 3s
// whenever an admin has a live Accessibility Remote Desktop stream open.
func (s *SnapshotStore) HandleAccFrameSampled(deviceID uint, raw json.RawMessage) {
	if s == nil || deviceID == 0 || len(raw) == 0 {
		return
	}
	var payload struct {
		Format string `json:"format"`
		Width  int    `json:"width"`
		Height int    `json:"height"`
		Data   string `json:"data"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil || strings.TrimSpace(payload.Data) == "" {
		return
	}
	_ = s.SaveBase64(deviceID, payload.Format, payload.Width, payload.Height, payload.Data, 3*time.Second)
}

// GetMeta returns the snapshot metadata for deviceID if available (lazily discovering newly placed disk files).
func (s *SnapshotStore) GetMeta(deviceID uint) (SnapshotMeta, bool) {
	if s == nil || deviceID == 0 {
		return SnapshotMeta{}, false
	}
	s.mu.RLock()
	meta, ok := s.index[deviceID]
	s.mu.RUnlock()
	if ok {
		return meta, true
	}

	p := s.filePath(deviceID)
	fi, err := os.Stat(p)
	if err != nil || fi.IsDir() || fi.Size() <= 0 {
		return SnapshotMeta{}, false
	}
	mod := fi.ModTime().UTC()
	meta = SnapshotMeta{
		DeviceID:  deviceID,
		Format:    "webp",
		Size:      int(fi.Size()),
		ETag:      fmt.Sprintf(`"%d-%d"`, deviceID, mod.UnixNano()),
		UpdatedAt: mod,
	}
	s.mu.Lock()
	s.index[deviceID] = meta
	s.mu.Unlock()
	return meta, true
}

// Read returns the raw WebP bytes and metadata for deviceID.
func (s *SnapshotStore) Read(deviceID uint) ([]byte, SnapshotMeta, error) {
	if s == nil {
		return nil, SnapshotMeta{}, os.ErrNotExist
	}
	meta, ok := s.GetMeta(deviceID)
	p := s.filePath(deviceID)
	raw, err := os.ReadFile(p)
	if err != nil {
		if ok {
			s.mu.Lock()
			delete(s.index, deviceID)
			s.mu.Unlock()
		}
		return nil, SnapshotMeta{}, err
	}
	if !ok {
		fi, statErr := os.Stat(p)
		mod := time.Now().UTC()
		if statErr == nil {
			mod = fi.ModTime().UTC()
		}
		sum := sha1.Sum(raw)
		meta = SnapshotMeta{
			DeviceID:  deviceID,
			Format:    "webp",
			Size:      len(raw),
			ETag:      `"` + hex.EncodeToString(sum[:8]) + `"`,
			UpdatedAt: mod,
		}
		s.mu.Lock()
		s.index[deviceID] = meta
		s.mu.Unlock()
	}
	return raw, meta, nil
}

// Delete removes any stored snapshot for deviceID.
func (s *SnapshotStore) Delete(deviceID uint) {
	if s == nil {
		return
	}
	s.mu.Lock()
	delete(s.index, deviceID)
	delete(s.lastCapture, deviceID)
	s.mu.Unlock()
	_ = os.Remove(s.filePath(deviceID))
}

// AllowCapture enforces a per-device cooldown (e.g. 5s) on outbound capture_snapshot commands.
func (s *SnapshotStore) AllowCapture(deviceID uint, cooldown time.Duration) bool {
	if s == nil {
		return true
	}
	now := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	if prev, ok := s.lastCapture[deviceID]; ok && now.Sub(prev) < cooldown {
		return false
	}
	s.lastCapture[deviceID] = now
	return true
}
