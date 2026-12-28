package socks5

import (
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/phonemanager/phonemanager-server/internal/model"
	"github.com/phonemanager/phonemanager-server/internal/tunnel"
	"gorm.io/gorm"
)

// RouteDirective represents parsed routing modifiers from a SOCKS5 username.
// Supported syntax:
//   <user>
//   <user>__dev-<idOrUuidOrAssetCode>
//   <user>__grp-<groupIdOrCode>
//   <user>__grp-<groupIdOrCode>__sid-<sessionId>
//   <user>__grp-<groupIdOrCode>__sid-<sessionId>__ttl-<seconds>
type RouteDirective struct {
	BaseUser   string
	DeviceRef  string
	GroupRef   string
	SessionID  string
	TTLSeconds int
}

// ParseUsernameRoute parses unified SOCKS5 routing modifiers encoded with "__" delimiters.
func ParseUsernameRoute(raw string) RouteDirective {
	parts := strings.Split(strings.TrimSpace(raw), "__")
	dir := RouteDirective{BaseUser: parts[0]}
	for _, p := range parts[1:] {
		switch {
		case strings.HasPrefix(p, "dev-"):
			dir.DeviceRef = strings.TrimPrefix(p, "dev-")
		case strings.HasPrefix(p, "grp-"):
			dir.GroupRef = strings.TrimPrefix(p, "grp-")
		case strings.HasPrefix(p, "sid-"):
			dir.SessionID = strings.TrimPrefix(p, "sid-")
		case strings.HasPrefix(p, "ttl-"):
			if n, err := strconv.Atoi(strings.TrimPrefix(p, "ttl-")); err == nil && n > 0 {
				dir.TTLSeconds = n
			}
		}
	}
	return dir
}

type stickyEntry struct {
	deviceID  uint
	expiresAt time.Time
}

// Router resolves a SOCKS5 account + routing directive to an online target Device.
type Router struct {
	db         *gorm.DB
	hub        *tunnel.Hub
	quota      QuotaChecker
	defaultTTL atomic.Int64 // nanoseconds

	rrCounter atomic.Uint64
	mu        sync.Mutex
	sticky    map[string]stickyEntry
}

func NewRouter(db *gorm.DB, hub *tunnel.Hub, defaultStickyTTL time.Duration) *Router {
	if defaultStickyTTL <= 0 {
		defaultStickyTTL = 30 * time.Minute
	}
	r := &Router{
		db:     db,
		hub:    hub,
		sticky: make(map[string]stickyEntry),
	}
	r.defaultTTL.Store(int64(defaultStickyTTL))
	return r
}

// SetDefaultStickyTTL atomically updates the default sticky session TTL for subsequent group routes.
func (r *Router) SetDefaultStickyTTL(d time.Duration) {
	if d <= 0 {
		d = 30 * time.Minute
	}
	r.defaultTTL.Store(int64(d))
}

// DefaultStickyTTL returns the current default sticky session TTL.
func (r *Router) DefaultStickyTTL() time.Duration {
	d := time.Duration(r.defaultTTL.Load())
	if d <= 0 {
		return 30 * time.Minute
	}
	return d
}

// SetQuotaChecker attaches a TrafficQuotaGuard for skipping or rejecting quota-exceeded devices.
func (r *Router) SetQuotaChecker(q QuotaChecker) {
	r.quota = q
}

// ParseAccountGroupIDs extracts authorized group IDs from ProxyAccount.GroupIDs (JSON array or CSV).
func ParseAccountGroupIDs(raw string) []uint {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "[]" {
		return nil
	}
	var ids []uint
	if err := json.Unmarshal([]byte(raw), &ids); err == nil {
		return ids
	}
	for _, part := range strings.Split(raw, ",") {
		if n, err := strconv.ParseUint(strings.TrimSpace(part), 10, 64); err == nil && n > 0 {
			ids = append(ids, uint(n))
		}
	}
	return ids
}

// SelectDevice chooses an eligible online device according to account permissions and route directive.
func (r *Router) SelectDevice(acc *model.ProxyAccount, dir RouteDirective) (*model.Device, error) {
	allowedGroups := ParseAccountGroupIDs(acc.GroupIDs)
	strictCellular := strings.EqualFold(acc.NetworkPolicy, "cellular_strict") || acc.NetworkPolicy == ""

	// 1. Explicit device pin: __dev-<id|uuid|assetCode|mcmsAssetCode>
	if dir.DeviceRef != "" {
		dev, err := r.findDeviceByRef(dir.DeviceRef)
		if err != nil {
			return nil, fmt.Errorf("target device %q not found", dir.DeviceRef)
		}
		if dev.Status < 0 {
			return nil, errors.New("target device is disabled")
		}
		if len(allowedGroups) > 0 && !containsUint(allowedGroups, dev.GroupID) {
			return nil, errors.New("account not authorized for target device group")
		}
		if !r.hub.IsOnline(dev.DeviceUUID) {
			return nil, errors.New("target device tunnel offline")
		}
		if r.quota != nil {
			if blocked, reason := r.quota.IsBlocked(dev.ID); blocked {
				return nil, &QuotaExceededError{DeviceID: dev.ID, Reason: reason}
			}
		}
		return dev, nil
	}

	// 2. Resolve optional group filter (__grp-<id|code>)
	var targetGroupID uint
	if dir.GroupRef != "" {
		grpID, err := r.resolveGroupRef(dir.GroupRef)
		if err != nil {
			return nil, fmt.Errorf("target group %q not found", dir.GroupRef)
		}
		if len(allowedGroups) > 0 && !containsUint(allowedGroups, grpID) {
			return nil, errors.New("account not authorized for requested group")
		}
		targetGroupID = grpID
	}

	// 3. Sticky session lookup (__sid-<sessionId>)
	stickyKey := ""
	if dir.SessionID != "" {
		stickyKey = fmt.Sprintf("%d:%d:%s", acc.ID, targetGroupID, dir.SessionID)
		if cachedID, ok := r.getSticky(stickyKey); ok {
			var dev model.Device
			if err := r.db.First(&dev, cachedID).Error; err == nil && dev.Status >= 0 && r.hub.IsOnline(dev.DeviceUUID) {
				blocked := false
				if r.quota != nil {
					blocked, _ = r.quota.IsBlocked(dev.ID)
				}
				if !blocked && (!strictCellular || dev.CellularReady) {
					return &dev, nil
				}
			}
		}
	}

	// 4. Query online candidate pool
	onlineIDs := r.hub.OnlineDeviceIDs()
	if len(onlineIDs) == 0 {
		return nil, errors.New("no online proxy devices available")
	}

	q := r.db.Where("id IN ? AND status >= 0", onlineIDs)
	if targetGroupID > 0 {
		q = q.Where("group_id = ?", targetGroupID)
	} else if len(allowedGroups) > 0 {
		q = q.Where("group_id IN ?", allowedGroups)
	}

	var candidates []model.Device
	if err := q.Order("id ASC").Find(&candidates).Error; err != nil {
		return nil, err
	}
	if len(candidates) == 0 {
		return nil, errors.New("no matching online devices in authorized pool")
	}

	// Filter out devices currently circuit-broken by daily/monthly traffic quota
	if r.quota != nil {
		filtered := make([]model.Device, 0, len(candidates))
		for _, d := range candidates {
			if blocked, _ := r.quota.IsBlocked(d.ID); !blocked {
				filtered = append(filtered, d)
			}
		}
		if len(filtered) == 0 {
			return nil, &QuotaExceededError{Reason: "当前授权池内所有在线设备均已达流量限额保护"}
		}
		candidates = filtered
	}

	// Prefer cellular-ready devices; if strictCellular is enabled and any are ready, restrict to them
	var cellularCandidates []model.Device
	for _, d := range candidates {
		if d.CellularReady {
			cellularCandidates = append(cellularCandidates, d)
		}
	}
	pool := candidates
	if len(cellularCandidates) > 0 {
		pool = cellularCandidates
	} else if strictCellular {
		// Note: if devices haven't reported CellularReady=true yet (e.g. just connected before first heartbeat),
		// still allow dialing and let the Android CellularNetworkBinder enforce cellular_strict on-device!
		pool = candidates
	}

	idx := int(r.rrCounter.Add(1)-1) % len(pool)
	chosen := pool[idx]

	if stickyKey != "" {
		ttl := r.DefaultStickyTTL()
		if dir.TTLSeconds > 0 {
			ttl = time.Duration(dir.TTLSeconds) * time.Second
		}
		r.setSticky(stickyKey, chosen.ID, ttl)
	}
	return &chosen, nil
}

func (r *Router) findDeviceByRef(ref string) (*model.Device, error) {
	var dev model.Device
	if id, err := strconv.ParseUint(ref, 10, 64); err == nil && id > 0 {
		if err := r.db.First(&dev, uint(id)).Error; err == nil {
			return &dev, nil
		}
	}
	if err := r.db.Where("device_uuid = ? OR asset_code = ? OR mcms_asset_code = ?", ref, ref, ref).First(&dev).Error; err != nil {
		return nil, err
	}
	return &dev, nil
}

func (r *Router) resolveGroupRef(ref string) (uint, error) {
	var grp model.DeviceGroup
	if id, err := strconv.ParseUint(ref, 10, 64); err == nil && id > 0 {
		if err := r.db.First(&grp, uint(id)).Error; err == nil {
			return grp.ID, nil
		}
	}
	if err := r.db.Where("code = ? OR name = ?", ref, ref).First(&grp).Error; err != nil {
		return 0, err
	}
	return grp.ID, nil
}

func (r *Router) getSticky(key string) (uint, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	ent, ok := r.sticky[key]
	if !ok {
		return 0, false
	}
	if time.Now().After(ent.expiresAt) {
		delete(r.sticky, key)
		return 0, false
	}
	return ent.deviceID, true
}

func (r *Router) setSticky(key string, deviceID uint, ttl time.Duration) {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := time.Now()
	if len(r.sticky) > 10000 {
		for k, v := range r.sticky {
			if now.After(v.expiresAt) {
				delete(r.sticky, k)
			}
		}
	}
	r.sticky[key] = stickyEntry{
		deviceID:  deviceID,
		expiresAt: now.Add(ttl),
	}
}

func containsUint(list []uint, target uint) bool {
	for _, v := range list {
		if v == target {
			return true
		}
	}
	return false
}
