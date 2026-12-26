package worker

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/phonemanager/phonemanager-server/internal/model"
	"gorm.io/gorm"
)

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

// Geocoder asynchronously reverse-geocodes device coordinates via AMap REST API
// with a 500-meter Haversine displacement cache to save API quota.
type Geocoder struct {
	db      *gorm.DB
	apiKey  string
	client  *http.Client
	ch      chan geoJob
	mu      sync.Mutex
	cache   map[uint]geoCacheEntry
}

func NewGeocoder(db *gorm.DB, amapKey string) *Geocoder {
	return &Geocoder{
		db:     db,
		apiKey: strings.TrimSpace(amapKey),
		client: &http.Client{Timeout: 8 * time.Second},
		ch:     make(chan geoJob, 256),
		cache:  make(map[uint]geoCacheEntry),
	}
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
	if g.apiKey != "" {
		return g.apiKey
	}
	var setting model.SystemSetting
	if err := g.db.Where(model.SystemSetting{Key: "amap.key"}).First(&setting).Error; err == nil {
		return strings.TrimSpace(setting.Value)
	}
	return ""
}

func (g *Geocoder) process(ctx context.Context, job geoJob) {
	key := g.resolveKey()
	if key == "" {
		return
	}

	u := fmt.Sprintf("https://restapi.amap.com/v3/geocode/regeo?key=%s&location=%.6f,%.6f&radius=500&extensions=base", key, job.lng, job.lat)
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
			FormattedAddress string `json:"formatted_address"`
		} `json:"regeocode"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return
	}
	if body.Status != "1" || strings.TrimSpace(body.Regeocode.FormattedAddress) == "" {
		return
	}

	addr := body.Regeocode.FormattedAddress
	g.mu.Lock()
	g.cache[job.deviceID] = geoCacheEntry{lat: job.lat, lng: job.lng, address: addr, at: time.Now()}
	g.mu.Unlock()

	_ = g.db.Model(&model.Device{}).Where("id = ?", job.deviceID).Update("location_address", addr).Error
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
