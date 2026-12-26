package worker

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/phonemanager/phonemanager-server/internal/model"
	"gorm.io/gorm"
)

type ipIntelJob struct {
	deviceID uint
	ip       string
}

type ipIntelCacheItem struct {
	location  string
	isp       string
	riskScore int
	riskLevel string
	at        time.Time
}

// IPIntelService asynchronously enriches device public exit IPs with Geo/ISP and basic risk scoring.
type IPIntelService struct {
	db     *gorm.DB
	client *http.Client
	ch     chan ipIntelJob
	mu     sync.Mutex
	cache  map[string]ipIntelCacheItem
}

func NewIPIntelService(db *gorm.DB) *IPIntelService {
	return &IPIntelService{
		db:     db,
		client: &http.Client{Timeout: 8 * time.Second},
		ch:     make(chan ipIntelJob, 256),
		cache:  make(map[string]ipIntelCacheItem),
	}
}

func (s *IPIntelService) Enqueue(deviceID uint, ip string) {
	ip = strings.TrimSpace(ip)
	if net.ParseIP(ip) == nil {
		return
	}
	select {
	case s.ch <- ipIntelJob{deviceID: deviceID, ip: ip}:
	default:
	}
}

func (s *IPIntelService) Run(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case job := <-s.ch:
			s.process(ctx, job)
		}
	}
}

func (s *IPIntelService) process(ctx context.Context, job ipIntelJob) {
	s.mu.Lock()
	cached, ok := s.cache[job.ip]
	s.mu.Unlock()

	if !ok || time.Since(cached.at) > 6*time.Hour {
		u := fmt.Sprintf("http://ip-api.com/json/%s?lang=zh-CN&fields=status,country,regionName,city,isp,mobile,proxy,hosting", job.ip)
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if err != nil {
			return
		}
		resp, err := s.client.Do(req)
		if err != nil {
			return
		}
		var body struct {
			Status     string `json:"status"`
			Country    string `json:"country"`
			RegionName string `json:"regionName"`
			City       string `json:"city"`
			ISP        string `json:"isp"`
			Mobile     bool   `json:"mobile"`
			Proxy      bool   `json:"proxy"`
			Hosting    bool   `json:"hosting"`
		}
		err = json.NewDecoder(resp.Body).Decode(&body)
		_ = resp.Body.Close()
		if err != nil || body.Status != "success" {
			return
		}

		score := 15
		if body.Mobile {
			score = 10
		}
		if body.Hosting {
			score += 45
		}
		if body.Proxy {
			score += 35
		}
		if score > 100 {
			score = 100
		}
		level := "low"
		if score >= 70 {
			level = "high"
		} else if score >= 40 {
			level = "medium"
		}

		cached = ipIntelCacheItem{
			location:  strings.TrimSpace(strings.Join([]string{body.Country, body.RegionName, body.City}, " ")),
			isp:       body.ISP,
			riskScore: score,
			riskLevel: level,
			at:        time.Now(),
		}
		s.mu.Lock()
		s.cache[job.ip] = cached
		s.mu.Unlock()
	}

	now := time.Now().UTC()
	_ = s.db.Model(&model.Device{}).Where("id = ?", job.deviceID).Updates(map[string]any{
		"public_ip_location":   cached.location,
		"public_ip_isp":        cached.isp,
		"public_ip_risk_score": cached.riskScore,
		"public_ip_risk_level": cached.riskLevel,
		"public_ip_checked_at": now,
	}).Error
}
