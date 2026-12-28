package worker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/phonemanager/phonemanager-server/internal/model"
	"gorm.io/gorm"
)

const defaultAMapRestAPIBase = "https://restapi.amap.com"

type geoJob struct {
	deviceID uint
	lat      float64
	lng      float64
}

type geoCacheEntry struct {
	lat     float64
	lng     float64
	address string
	at      time.Time
}

// amapFlexString handles AMap REST API JSON fields that may return either a string or an empty array [].
type amapFlexString string

func (s *amapFlexString) UnmarshalJSON(data []byte) error {
	trimmed := strings.TrimSpace(string(data))
	if trimmed == "" || trimmed == "null" || strings.HasPrefix(trimmed, "[") {
		*s = ""
		return nil
	}
	var str string
	if err := json.Unmarshal(data, &str); err != nil {
		*s = ""
		return nil
	}
	*s = amapFlexString(strings.TrimSpace(str))
	return nil
}

// ReverseGeocodeResult holds structured AMap reverse-geocoding output for connectivity testing.
type ReverseGeocodeResult struct {
	FormattedAddress string  `json:"formattedAddress"`
	Province         string  `json:"province"`
	City             string  `json:"city"`
	District         string  `json:"district"`
	Lng              float64 `json:"lng"`
	Lat              float64 `json:"lat"`
	LatencyMs        int64   `json:"latencyMs"`
}

// Geocoder asynchronously reverse-geocodes device coordinates via AMap REST API
// with a 500-meter Haversine displacement cache to save API quota.
type Geocoder struct {
	db         *gorm.DB
	keyMu      sync.RWMutex
	apiKey     string
	keyManaged bool
	apiBase    string
	client     *http.Client
	ch         chan geoJob
	mu         sync.Mutex
	cache      map[uint]geoCacheEntry
}

func NewGeocoder(db *gorm.DB, amapKey string) *Geocoder {
	return &Geocoder{
		db:      db,
		apiKey:  strings.TrimSpace(amapKey),
		apiBase: defaultAMapRestAPIBase,
		client:  &http.Client{Timeout: 8 * time.Second},
		ch:      make(chan geoJob, 256),
		cache:   make(map[uint]geoCacheEntry),
	}
}

// SetAPIKey thread-safely hot-updates the AMap Web Service REST key and clears the displacement cache on change.
func (g *Geocoder) SetAPIKey(key string) {
	trimmed := strings.TrimSpace(key)
	g.keyMu.Lock()
	changed := g.apiKey != trimmed || !g.keyManaged
	g.apiKey = trimmed
	g.keyManaged = true
	g.keyMu.Unlock()

	if changed {
		g.mu.Lock()
		g.cache = make(map[uint]geoCacheEntry)
		g.mu.Unlock()
	}
}

// SetAPIBase overrides the AMap REST API base URL (primarily for unit/integration tests).
func (g *Geocoder) SetAPIBase(base string) {
	trimmed := strings.TrimRight(strings.TrimSpace(base), "/")
	if trimmed == "" {
		trimmed = defaultAMapRestAPIBase
	}
	g.keyMu.Lock()
	g.apiBase = trimmed
	g.keyMu.Unlock()
}

func (g *Geocoder) getAPIBase() string {
	g.keyMu.RLock()
	base := g.apiBase
	g.keyMu.RUnlock()
	if base == "" {
		return defaultAMapRestAPIBase
	}
	return base
}

func (g *Geocoder) Enqueue(deviceID uint, lat, lng float64) {
	if lat == 0 && lng == 0 {
		return
	}
	g.mu.Lock()
	if prev, ok := g.cache[deviceID]; ok {
		if haversineMeters(prev.lat, prev.lng, lat, lng) < 500 && time.Since(prev.at) < 24*time.Hour {
			g.mu.Unlock()
			return
		}
	}
	g.mu.Unlock()

	select {
	case g.ch <- geoJob{deviceID: deviceID, lat: lat, lng: lng}:
	default:
	}
}

func (g *Geocoder) Run(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case job := <-g.ch:
			g.process(ctx, job)
		}
	}
}

func (g *Geocoder) resolveKey() string {
	g.keyMu.RLock()
	key := g.apiKey
	managed := g.keyManaged
	g.keyMu.RUnlock()
	if key != "" || managed {
		return key
	}
	if g.db == nil {
		return ""
	}
	var setting model.SystemSetting
	if err := g.db.Where(model.SystemSetting{Key: "amap.key"}).First(&setting).Error; err == nil {
		return strings.TrimSpace(setting.Value)
	}
	return ""
}

// TestReverseGeocode invokes AMap's v3/geocode/regeo endpoint synchronously to validate the REST key.
func (g *Geocoder) TestReverseGeocode(ctx context.Context, overrideKey string, lng, lat float64) (*ReverseGeocodeResult, error) {
	key := strings.TrimSpace(overrideKey)
	if key == "" {
		key = g.resolveKey()
	}
	if key == "" {
		return nil, errors.New("请先填写或保存高德 Web 服务逆地理编码 Key")
	}

	if lng == 0 && lat == 0 {
		lng = 116.397428
		lat = 39.90923
	}
	if lng < -180 || lng > 180 || lat < -90 || lat > 90 {
		return nil, errors.New("测试坐标经纬度超出有效范围")
	}

	u := fmt.Sprintf(
		"%s/v3/geocode/regeo?key=%s&location=%.6f,%.6f&radius=500&extensions=base",
		g.getAPIBase(),
		url.QueryEscape(key),
		lng,
		lat,
	)

	start := time.Now()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return &ReverseGeocodeResult{Lng: lng, Lat: lat, LatencyMs: time.Since(start).Milliseconds()}, errors.New("构造高德逆地理编码请求失败")
	}
	resp, err := g.client.Do(req)
	latencyMs := time.Since(start).Milliseconds()
	if err != nil {
		return &ReverseGeocodeResult{Lng: lng, Lat: lat, LatencyMs: latencyMs}, fmt.Errorf("请求高德逆地理编码接口失败: %s", sanitizeGeocodeError(err, key))
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return &ReverseGeocodeResult{Lng: lng, Lat: lat, LatencyMs: latencyMs}, fmt.Errorf("高德逆地理编码接口返回 HTTP %d", resp.StatusCode)
	}

	var body struct {
		Status    string `json:"status"`
		Info      string `json:"info"`
		InfoCode  string `json:"infocode"`
		Regeocode struct {
			FormattedAddress amapFlexString `json:"formatted_address"`
			AddressComponent struct {
				Province amapFlexString `json:"province"`
				City     amapFlexString `json:"city"`
				District amapFlexString `json:"district"`
			} `json:"addressComponent"`
		} `json:"regeocode"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return &ReverseGeocodeResult{Lng: lng, Lat: lat, LatencyMs: latencyMs}, fmt.Errorf("解析高德返回结果失败: %w", err)
	}

	if body.Status != "1" {
		hint := ""
		switch body.InfoCode {
		case "10001":
			hint = "（Key 无效或已停用）"
		case "10009":
			hint = "（请确认填写的是「Web 服务」类型 Key，而非「Web 端(JS API)」Key）"
		case "10003":
			hint = "（当日调用量已超限额）"
		}
		return &ReverseGeocodeResult{Lng: lng, Lat: lat, LatencyMs: latencyMs}, fmt.Errorf("高德 API 错误: %s (infocode=%s)%s", body.Info, body.InfoCode, hint)
	}

	return &ReverseGeocodeResult{
		FormattedAddress: string(body.Regeocode.FormattedAddress),
		Province:         string(body.Regeocode.AddressComponent.Province),
		City:             string(body.Regeocode.AddressComponent.City),
		District:         string(body.Regeocode.AddressComponent.District),
		Lng:              lng,
		Lat:              lat,
		LatencyMs:        latencyMs,
	}, nil
}

func (g *Geocoder) process(ctx context.Context, job geoJob) {
	key := g.resolveKey()
	if key == "" {
		return
	}

	u := fmt.Sprintf(
		"%s/v3/geocode/regeo?key=%s&location=%.6f,%.6f&radius=500&extensions=base",
		g.getAPIBase(),
		url.QueryEscape(key),
		job.lng,
		job.lat,
	)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return
	}
	resp, err := g.client.Do(req)
	if err != nil {
		return
	}
	defer resp.Body.Close()

	var body struct {
		Status    string `json:"status"`
		Regeocode struct {
			FormattedAddress amapFlexString `json:"formatted_address"`
		} `json:"regeocode"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return
	}
	addr := strings.TrimSpace(string(body.Regeocode.FormattedAddress))
	if body.Status != "1" || addr == "" {
		return
	}

	g.mu.Lock()
	g.cache[job.deviceID] = geoCacheEntry{lat: job.lat, lng: job.lng, address: addr, at: time.Now()}
	g.mu.Unlock()

	if g.db != nil {
		_ = g.db.Model(&model.Device{}).Where("id = ?", job.deviceID).Update("location_address", addr).Error
	}
}

func sanitizeGeocodeError(err error, key string) string {
	if err == nil {
		return ""
	}
	for {
		var urlErr *url.Error
		if !errors.As(err, &urlErr) || urlErr.Err == nil {
			break
		}
		err = urlErr.Err
	}
	msg := err.Error()
	if key != "" {
		msg = strings.ReplaceAll(msg, key, "[REDACTED]")
		if esc := url.QueryEscape(key); esc != "" && esc != key {
			msg = strings.ReplaceAll(msg, esc, "[REDACTED]")
		}
	}
	return msg
}

func haversineMeters(lat1, lon1, lat2, lon2 float64) float64 {
	const R = 6371000.0
	dLat := (lat2 - lat1) * math.Pi / 180
	dLon := (lon2 - lon1) * math.Pi / 180
	a := math.Sin(dLat/2)*math.Sin(dLat/2) +
		math.Cos(lat1*math.Pi/180)*math.Cos(lat2*math.Pi/180)*
			math.Sin(dLon/2)*math.Sin(dLon/2)
	return R * 2 * math.Atan2(math.Sqrt(a), math.Sqrt(1-a))
}
