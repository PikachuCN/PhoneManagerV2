package netdiag

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"strings"
	"sync"
	"time"
)

const (
	defaultProbeTTL      = 10 * time.Minute
	maxProbeSessions     = 64
	maxHitsPerProbe      = 20
	maxUserAgentStoreLen = 200
)

// PhoneProbeStore manages short-lived bounded in-memory sessions for mobile QR connectivity tests.
type PhoneProbeStore struct {
	mu          sync.Mutex
	ttl         time.Duration
	maxSessions int
	nowFn       func() time.Time
	sessions    map[string]*PhoneProbeSession
}

// NewPhoneProbeStore creates a PhoneProbeStore with 10-minute TTL and 64-session hard cap.
func NewPhoneProbeStore() *PhoneProbeStore {
	return &PhoneProbeStore{
		ttl:         defaultProbeTTL,
		maxSessions: maxProbeSessions,
		nowFn:       func() time.Time { return time.Now().UTC() },
		sessions:    make(map[string]*PhoneProbeSession),
	}
}

// Create starts a new phone connectivity probe session bound to targetURL.
func (s *PhoneProbeStore) Create(targetURL string) *PhoneProbeSession {
	s.mu.Lock()
	defer s.mu.Unlock()

	now := s.nowFn()
	s.pruneLocked(now)

	// Evict oldest session if still at hard capacity limit
	if len(s.sessions) >= s.maxSessions {
		var oldestID string
		var oldestTime time.Time
		for id, sess := range s.sessions {
			if oldestID == "" || sess.CreatedAt.Before(oldestTime) {
				oldestID = id
				oldestTime = sess.CreatedAt
			}
		}
		if oldestID != "" {
			delete(s.sessions, oldestID)
		}
	}

	id := randomProbeID()
	cleanTarget := strings.TrimRight(strings.TrimSpace(targetURL), "/")
	sess := &PhoneProbeSession{
		ProbeID:      id,
		TargetURL:    cleanTarget,
		CheckPageURL: fmt.Sprintf("%s/net-check?probe=%s", cleanTarget, id),
		CreatedAt:    now,
		ExpiresAt:    now.Add(s.ttl),
		Hits:         make([]PhoneProbeHit, 0),
	}
	s.sessions[id] = sess
	return cloneProbeSession(sess)
}

// Get retrieves an active (non-expired) probe session by ID.
func (s *PhoneProbeStore) Get(probeID string) (*PhoneProbeSession, bool) {
	probeID = strings.TrimSpace(probeID)
	if probeID == "" {
		return nil, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	now := s.nowFn()
	s.pruneLocked(now)

	sess, ok := s.sessions[probeID]
	if !ok {
		return nil, false
	}
	return cloneProbeSession(sess), true
}

// RecordHTTP records a successful HTTP /api/v1/system/ping hit for probeID.
func (s *PhoneProbeStore) RecordHTTP(probeID, clientIP, userAgent string, latencyMs int64) bool {
	return s.recordHit(probeID, clientIP, userAgent, true, latencyMs, false, 0)
}

// RecordWS records a successful WebSocket /api/v1/system/ws-probe hit for probeID.
func (s *PhoneProbeStore) RecordWS(probeID, clientIP, userAgent string, httpLatencyMs, wsLatencyMs int64) bool {
	return s.recordHit(probeID, clientIP, userAgent, httpLatencyMs > 0, httpLatencyMs, true, wsLatencyMs)
}

func (s *PhoneProbeStore) recordHit(probeID, clientIP, userAgent string, httpOk bool, httpLatencyMs int64, wsOk bool, wsLatencyMs int64) bool {
	probeID = strings.TrimSpace(probeID)
	if probeID == "" {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	now := s.nowFn()
	s.pruneLocked(now)

	sess, ok := s.sessions[probeID]
	if !ok {
		return false
	}

	clientIP = strings.TrimSpace(clientIP)
	if clientIP == "" {
		clientIP = "unknown"
	}
	ua := strings.TrimSpace(userAgent)
	if len(ua) > maxUserAgentStoreLen {
		ua = ua[:maxUserAgentStoreLen]
	}

	// Update existing hit for same clientIP + userAgent (or same clientIP when UA matches/empty)
	for i := range sess.Hits {
		h := &sess.Hits[i]
		if h.ClientIP == clientIP && (h.UserAgent == ua || ua == "" || h.UserAgent == "") {
			if ua != "" && h.UserAgent == "" {
				h.UserAgent = ua
			}
			if httpOk {
				h.HTTPOk = true
			}
			if httpLatencyMs > 0 {
				h.HTTPLatencyMs = httpLatencyMs
			}
			if wsOk {
				h.WSOk = true
			}
			if wsLatencyMs > 0 {
				h.WSLatencyMs = wsLatencyMs
			}
			h.LastSeenAt = now
			return true
		}
	}

	if len(sess.Hits) >= maxHitsPerProbe {
		// Replace oldest hit
		sess.Hits = sess.Hits[1:]
	}
	hit := PhoneProbeHit{
		ClientIP:   clientIP,
		UserAgent:  ua,
		HTTPOk:     httpOk,
		WSOk:       wsOk,
		LastSeenAt: now,
	}
	if httpLatencyMs > 0 {
		hit.HTTPLatencyMs = httpLatencyMs
	}
	if wsLatencyMs > 0 {
		hit.WSLatencyMs = wsLatencyMs
	}
	sess.Hits = append(sess.Hits, hit)
	return true
}

func (s *PhoneProbeStore) pruneLocked(now time.Time) {
	for id, sess := range s.sessions {
		if !now.Before(sess.ExpiresAt) {
			delete(s.sessions, id)
		}
	}
}

func cloneProbeSession(sess *PhoneProbeSession) *PhoneProbeSession {
	if sess == nil {
		return nil
	}
	cp := *sess
	cp.Hits = make([]PhoneProbeHit, len(sess.Hits))
	copy(cp.Hits, sess.Hits)
	return &cp
}

func randomProbeID() string {
	buf := make([]byte, 8)
	_, _ = rand.Read(buf)
	return hex.EncodeToString(buf)
}
