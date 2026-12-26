package netiputil

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/oschwald/maxminddb-golang"
)

const (
	defaultCountryFile = "country.mmdb"
	defaultASNFile     = "GeoLite2-ASN.mmdb"
	defaultQQWryFile   = "qqwry.dat"
)

var defaultCountryMirrors = []string{
	"https://github.com/MetaCubeX/meta-rules-dat/releases/latest/download/country.mmdb",
	"https://cdn.jsdelivr.net/gh/MetaCubeX/meta-rules-dat@release/country.mmdb",
	"https://github.com/P3TERX/GeoLite.mmdb/raw/download/GeoLite2-Country.mmdb",
	"https://cdn.jsdelivr.net/gh/P3TERX/GeoLite.mmdb@download/GeoLite2-Country.mmdb",
}

var defaultASNMirrors = []string{
	"https://github.com/P3TERX/GeoLite.mmdb/raw/download/GeoLite2-ASN.mmdb",
	"https://cdn.jsdelivr.net/gh/P3TERX/GeoLite.mmdb@download/GeoLite2-ASN.mmdb",
	"https://github.com/MetaCubeX/meta-rules-dat/releases/latest/download/GeoLite2-ASN.mmdb",
	"https://cdn.jsdelivr.net/gh/MetaCubeX/meta-rules-dat@release/GeoLite2-ASN.mmdb",
}

var defaultQQWryMirrors = []string{
	"https://github.com/metowolf/qqwry.dat/releases/latest/download/qqwry.dat",
	"https://ghfast.top/https://github.com/metowolf/qqwry.dat/releases/latest/download/qqwry.dat",
	"https://gh-proxy.com/https://github.com/metowolf/qqwry.dat/releases/latest/download/qqwry.dat",
}

// GeoInfo holds resolved country, province/city, ASN, organization, carrier, and risk assessment.
type GeoInfo struct {
	IP              string `json:"ip,omitempty"`
	CountryCode     string `json:"countryCode,omitempty"`
	CountryName     string `json:"countryName,omitempty"`
	City            string `json:"city,omitempty"`
	ASN             uint   `json:"asn,omitempty"`
	Org             string `json:"org,omitempty"`
	CarrierTag      string `json:"carrierTag,omitempty"`
	LocationDisplay string `json:"locationDisplay,omitempty"`
	ISPDisplay      string `json:"ispDisplay,omitempty"`
	RiskScore       int    `json:"riskScore"`
	RiskLevel       string `json:"riskLevel,omitempty"`
	IsPrivate       bool   `json:"isPrivate,omitempty"`
}

// GeoDBStatus describes the load status of local offline GeoIP2, ASN MMDB, and QQWry databases.
type GeoDBStatus struct {
	GeoDir           string `json:"geoDir"`
	CountryLoaded    bool   `json:"countryLoaded"`
	CountryPath      string `json:"countryPath,omitempty"`
	CountrySize      int64  `json:"countrySize"`
	CountryUpdatedAt string `json:"countryUpdatedAt,omitempty"`
	ASNLoaded        bool   `json:"asnLoaded"`
	ASNPath          string `json:"asnPath,omitempty"`
	ASNSize          int64  `json:"asnSize"`
	ASNUpdatedAt     string `json:"asnUpdatedAt,omitempty"`
	QQWryLoaded      bool   `json:"qqwryLoaded"`
	QQWryPath        string `json:"qqwryPath,omitempty"`
	QQWrySize        int64  `json:"qqwrySize"`
	QQWryUpdatedAt   string `json:"qqwryUpdatedAt,omitempty"`
	QQWryVersion     string `json:"qqwryVersion,omitempty"`
	QQWryRecordCount int    `json:"qqwryRecordCount,omitempty"`
	UsingFallback    bool   `json:"usingFallback"`
	Message          string `json:"message,omitempty"`
}

// GeoResolver performs offline GeoIP2 Country, ASN MMDB, and domestic QQWry lookups
// with multi-mirror hot-reload download and built-in heuristic fallback.
type GeoResolver struct {
	mu sync.RWMutex

	geoDir string

	countryReader       *maxminddb.Reader
	countryDBType       string
	resolvedCountryPath string
	countrySize         int64
	countryUpdatedAt    string

	asnReader       *maxminddb.Reader
	asnDBType       string
	resolvedASNPath string
	asnSize         int64
	asnUpdatedAt    string

	qqwryDB           *QQWryDB
	resolvedQQWryPath string
	qqwrySize         int64
	qqwryUpdatedAt    string

	lastMessage string

	HTTPClient     *http.Client
	CountryMirrors []string
	ASNMirrors     []string
	QQWryMirrors   []string
}

// NewGeoResolver creates a GeoResolver rooted at geoDir (missing files start cleanly in fallback mode).
func NewGeoResolver(geoDir string) *GeoResolver {
	geoDir = strings.TrimSpace(geoDir)
	if geoDir == "" {
		geoDir = "./data/geo"
	}
	_ = os.MkdirAll(geoDir, 0o755)
	r := &GeoResolver{
		geoDir:         geoDir,
		HTTPClient:     &http.Client{Timeout: 120 * time.Second},
		CountryMirrors: append([]string(nil), defaultCountryMirrors...),
		ASNMirrors:     append([]string(nil), defaultASNMirrors...),
		QQWryMirrors:   append([]string(nil), defaultQQWryMirrors...),
	}
	_ = r.Reload()
	return r
}

func (r *GeoResolver) Reload() error {
	countryCandidate := r.findCountryFile()
	asnCandidate := r.findASNFile()
	qqwryCandidate := r.findQQWryFile()

	var (
		newCountry     *maxminddb.Reader
		newCountryPath string
		newCountrySize int64
		newCountryMod  string
		countryErr     error
	)
	if countryCandidate != "" {
		reader, size, mod, err := openMMDBWithStat(countryCandidate)
		if err != nil {
			countryErr = fmt.Errorf("country mmdb (%s): %w", filepath.Base(countryCandidate), err)
		} else {
			newCountry = reader
			newCountryPath = countryCandidate
			newCountrySize = size
			newCountryMod = mod
		}
	}

	var (
		newASN     *maxminddb.Reader
		newASNPath string
		newASNSize int64
		newASNMod  string
		asnErr     error
	)
	if asnCandidate != "" {
		reader, size, mod, err := openMMDBWithStat(asnCandidate)
		if err != nil {
			asnErr = fmt.Errorf("asn mmdb (%s): %w", filepath.Base(asnCandidate), err)
		} else {
			newASN = reader
			newASNPath = asnCandidate
			newASNSize = size
			newASNMod = mod
		}
	}

	var (
		newQQWry     *QQWryDB
		newQQWryPath string
		newQQWrySize int64
		newQQWryMod  string
		qqwryErr     error
	)
	if qqwryCandidate != "" {
		db, size, mod, err := OpenQQWry(qqwryCandidate)
		if err != nil {
			qqwryErr = fmt.Errorf("qqwry dat (%s): %w", filepath.Base(qqwryCandidate), err)
		} else {
			newQQWry = db
			newQQWryPath = qqwryCandidate
			newQQWrySize = size
			newQQWryMod = mod
		}
	}

	r.mu.Lock()
	oldCountry := r.countryReader
	oldASN := r.asnReader

	r.countryReader = newCountry
	r.resolvedCountryPath = newCountryPath
	r.countrySize = newCountrySize
	r.countryUpdatedAt = newCountryMod
	if newCountry != nil {
		r.countryDBType = newCountry.Metadata.DatabaseType
	} else {
		r.countryDBType = ""
	}

	r.asnReader = newASN
	r.resolvedASNPath = newASNPath
	r.asnSize = newASNSize
	r.asnUpdatedAt = newASNMod
	if newASN != nil {
		r.asnDBType = newASN.Metadata.DatabaseType
	} else {
		r.asnDBType = ""
	}

	r.qqwryDB = newQQWry
	r.resolvedQQWryPath = newQQWryPath
	r.qqwrySize = newQQWrySize
	r.qqwryUpdatedAt = newQQWryMod

	r.lastMessage = buildStatusMessage(newCountry != nil, newASN != nil, newQQWry != nil, countryErr, asnErr, qqwryErr)
	r.mu.Unlock()

	if oldCountry != nil {
		_ = oldCountry.Close()
	}
	if oldASN != nil {
		_ = oldASN.Close()
	}

	var errs []string
	if countryErr != nil {
		errs = append(errs, countryErr.Error())
	}
	if asnErr != nil {
		errs = append(errs, asnErr.Error())
	}
	if qqwryErr != nil {
		errs = append(errs, qqwryErr.Error())
	}
	if len(errs) > 0 {
		return fmt.Errorf("%s", strings.Join(errs, "; "))
	}
	return nil
}

func (r *GeoResolver) Close() error {
	r.mu.Lock()
	c := r.countryReader
	a := r.asnReader
	r.countryReader = nil
	r.asnReader = nil
	r.qqwryDB = nil
	r.mu.Unlock()
	if c != nil {
		_ = c.Close()
	}
	if a != nil {
		_ = a.Close()
	}
	return nil
}

func (r *GeoResolver) Status() GeoDBStatus {
	r.mu.RLock()
	defer r.mu.RUnlock()

	countryLoaded := r.countryReader != nil
	asnLoaded := r.asnReader != nil
	qqwryLoaded := r.qqwryDB != nil
	var qqwryVersion string
	var qqwryRecordCount int
	if r.qqwryDB != nil {
		qqwryVersion = r.qqwryDB.Version()
		qqwryRecordCount = r.qqwryDB.RecordCount()
	}
	msg := r.lastMessage
	if msg == "" {
		msg = buildStatusMessage(countryLoaded, asnLoaded, qqwryLoaded, nil, nil, nil)
	}

	return GeoDBStatus{
		GeoDir:           r.geoDir,
		CountryLoaded:    countryLoaded,
		CountryPath:      r.resolvedCountryPath,
		CountrySize:      r.countrySize,
		CountryUpdatedAt: r.countryUpdatedAt,
		ASNLoaded:        asnLoaded,
		ASNPath:          r.resolvedASNPath,
		ASNSize:          r.asnSize,
		ASNUpdatedAt:     r.asnUpdatedAt,
		QQWryLoaded:      qqwryLoaded,
		QQWryPath:        r.resolvedQQWryPath,
		QQWrySize:        r.qqwrySize,
		QQWryUpdatedAt:   r.qqwryUpdatedAt,
		QQWryVersion:     qqwryVersion,
		QQWryRecordCount: qqwryRecordCount,
		UsingFallback:    !countryLoaded && !qqwryLoaded,
		Message:          msg,
	}
}

// LookupIP resolves country, province/city, ASN, organization, carrier tag, and risk score offline.
func (r *GeoResolver) LookupIP(ip string) GeoInfo {
	cleaned := cleanIPString(ip)
	if cleaned == "" {
		return GeoInfo{}
	}
	addr, err := netip.ParseAddr(cleaned)
	if err != nil {
		return GeoInfo{IP: cleaned}
	}
	addr = addr.Unmap()
	canonicalIP := addr.String()

	if isPrivateOrReservedAddr(addr) {
		return GeoInfo{
			IP:              canonicalIP,
			CountryName:     "内网/保留",
			LocationDisplay: "内网/保留",
			IsPrivate:       true,
		}
	}

	netIP := net.IP(addr.AsSlice())
	info := GeoInfo{IP: canonicalIP}

	r.mu.RLock()
	if r.countryReader != nil {
		code, name, city := lookupCountryMMDB(r.countryReader, r.countryDBType, netIP)
		info.CountryCode = code
		info.CountryName = name
		info.City = city
	}
	if r.asnReader != nil {
		asn, org := lookupASNMMDB(r.asnReader, r.asnDBType, netIP)
		info.ASN = asn
		info.Org = org
	}
	qqwry := r.qqwryDB
	r.mu.RUnlock()

	var qqwryOrgHint string
	if qqwry != nil && addr.Is4() {
		if countryRaw, areaRaw, ok := qqwry.LookupIPv4(addr.As4()); ok {
			qCode, qName, qCity, qOrg, isChinaRegion := parseQQWryLocation(countryRaw, areaRaw)
			normMMDBCode := normalizeCountryCode(info.CountryCode)
			mmdbIsChina := normMMDBCode == "CN" || normMMDBCode == "HK" || normMMDBCode == "MO" || normMMDBCode == "TW"

			if (mmdbIsChina && (isChinaRegion || qCode == "")) || (normMMDBCode == "" && isChinaRegion) {
				if isChinaRegion {
					if qCode != "" && (normMMDBCode == "" || mmdbIsChina) {
						info.CountryCode = qCode
					}
					if qName != "" {
						info.CountryName = qName
					}
					if qCity != "" {
						info.City = qCity
					}
				}
				if info.Org == "" && qOrg != "" {
					info.Org = qOrg
				}
				if qOrg != "" {
					qqwryOrgHint = qOrg
				}
			} else if normMMDBCode == "" && (qCode != "" || qName != "") {
				if qCode != "" {
					info.CountryCode = qCode
				}
				if qName != "" {
					info.CountryName = qName
				}
				if info.City == "" && qCity != "" {
					info.City = qCity
				}
				if info.Org == "" && qOrg != "" {
					info.Org = qOrg
				}
				if qOrg != "" {
					qqwryOrgHint = qOrg
				}
			}
		}
	}

	if info.CountryCode == "" || info.ASN == 0 || info.Org == "" {
		if fb, ok := lookupFallbackPrefix(addr); ok {
			if info.CountryCode == "" {
				info.CountryCode = fb.countryCode
			}
			if info.City == "" {
				info.City = fb.city
			}
			if info.ASN == 0 {
				info.ASN = fb.asn
			}
			if info.Org == "" {
				info.Org = fb.org
			}
		}
	}

	if info.CountryCode != "" {
		info.CountryCode = normalizeCountryCode(info.CountryCode)
		zhName := CountryNameZH(info.CountryCode)
		if zhName != "" && zhName != info.CountryCode {
			info.CountryName = zhName
		} else if info.CountryName == "" {
			info.CountryName = zhName
		}
	}

	info.CarrierTag = IdentifyCarrier(info.IP, info.ASN, info.Org)
	if info.CarrierTag == "" && qqwryOrgHint != "" {
		info.CarrierTag = IdentifyCarrier(info.IP, 0, qqwryOrgHint)
	}

	// Build concise human-readable LocationDisplay and ISPDisplay
	switch {
	case info.CountryName != "" && info.City != "" && info.City != info.CountryName:
		if strings.HasPrefix(info.City, info.CountryName) {
			info.LocationDisplay = info.City
		} else {
			info.LocationDisplay = info.CountryName + " " + info.City
		}
	case info.City != "":
		info.LocationDisplay = info.City
	default:
		info.LocationDisplay = info.CountryName
	}

	if info.CarrierTag != "" {
		info.ISPDisplay = info.CarrierTag
	} else if qqwryOrgHint != "" {
		info.ISPDisplay = qqwryOrgHint
	} else {
		info.ISPDisplay = info.Org
	}

	// Offline IP risk heuristic (cellular carrier = low risk 10; datacenter/cloud = medium/high 55)
	if IsDatacenterOrg(info.Org, info.CarrierTag) {
		info.RiskScore = 55
		info.RiskLevel = "medium"
	} else {
		info.RiskScore = 10
		info.RiskLevel = "low"
	}

	return info
}

// DownloadDatabase downloads "all", "country", "asn", or "qqwry" atomically with multi-mirror fallback.
func (r *GeoResolver) DownloadDatabase(ctx context.Context, target string) (GeoDBStatus, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	target = strings.ToLower(strings.TrimSpace(target))
	if target == "" {
		target = "all"
	}
	if target != "all" && target != "country" && target != "asn" && target != "qqwry" {
		return r.Status(), fmt.Errorf("invalid target %q: must be all, country, asn, or qqwry", target)
	}
	if err := os.MkdirAll(r.geoDir, 0o755); err != nil {
		return r.Status(), err
	}

	var errParts []string
	if target == "all" || target == "country" {
		if err := r.downloadWithMirrors(ctx, "country", r.CountryMirrors, filepath.Join(r.geoDir, defaultCountryFile)); err != nil {
			errParts = append(errParts, "country.mmdb: "+err.Error())
		}
	}
	if target == "all" || target == "asn" {
		if err := r.downloadWithMirrors(ctx, "asn", r.ASNMirrors, filepath.Join(r.geoDir, defaultASNFile)); err != nil {
			errParts = append(errParts, "GeoLite2-ASN.mmdb: "+err.Error())
		}
	}
	if target == "all" || target == "qqwry" {
		if err := r.downloadWithMirrors(ctx, "qqwry", r.QQWryMirrors, filepath.Join(r.geoDir, defaultQQWryFile)); err != nil {
			errParts = append(errParts, "qqwry.dat: "+err.Error())
		}
	}

	_ = r.Reload()
	if len(errParts) > 0 {
		return r.Status(), fmt.Errorf("%s", strings.Join(errParts, "; "))
	}
	return r.Status(), nil
}

// ImportDatabaseReader validates an uploaded .mmdb or qqwry.dat stream, swaps atomically, and hot-reloads.
func (r *GeoResolver) ImportDatabaseReader(kind string, src io.Reader) (GeoDBStatus, error) {
	kind = strings.ToLower(strings.TrimSpace(kind))
	var fileName string
	switch kind {
	case "country":
		fileName = defaultCountryFile
	case "asn":
		fileName = defaultASNFile
	case "qqwry":
		fileName = defaultQQWryFile
	default:
		return r.Status(), fmt.Errorf("invalid kind %q: must be country, asn, or qqwry", kind)
	}
	if src == nil {
		return r.Status(), errors.New("reader is required")
	}
	if err := os.MkdirAll(r.geoDir, 0o755); err != nil {
		return r.Status(), err
	}

	destPath := filepath.Join(r.geoDir, fileName)
	tmpFile, err := os.CreateTemp(r.geoDir, fileName+".*.tmp")
	if err != nil {
		return r.Status(), err
	}
	tmpPath := tmpFile.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	n, copyErr := io.Copy(tmpFile, io.LimitReader(src, maxGeoDBSizeBytes+1))
	_ = tmpFile.Sync()
	_ = tmpFile.Close()
	if copyErr != nil {
		return r.Status(), copyErr
	}
	if n == 0 || n > maxGeoDBSizeBytes {
		return r.Status(), errors.New("invalid database file size")
	}
	if err := validateDatabaseFile(kind, tmpPath); err != nil {
		return r.Status(), fmt.Errorf("validate %s failed: %w", kind, err)
	}
	if err := r.atomicReplaceDBFile(kind, tmpPath, destPath); err != nil {
		return r.Status(), err
	}
	cleanup = false
	err = r.Reload()
	return r.Status(), err
}

func (r *GeoResolver) downloadWithMirrors(ctx context.Context, kind string, mirrors []string, destPath string) error {
	if len(mirrors) == 0 {
		return fmt.Errorf("no mirrors configured for %s", kind)
	}
	client := r.HTTPClient
	if client == nil {
		client = http.DefaultClient
	}
	var errs []string
	for _, rawURL := range mirrors {
		if err := ctx.Err(); err != nil {
			return err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
		if err != nil {
			errs = append(errs, err.Error())
			continue
		}
		req.Header.Set("User-Agent", "PhoneManager-Server/2.1")
		resp, err := client.Do(req)
		if err != nil {
			errs = append(errs, fmt.Sprintf("%s: %v", rawURL, err))
			continue
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			_ = resp.Body.Close()
			errs = append(errs, fmt.Sprintf("%s: HTTP %d", rawURL, resp.StatusCode))
			continue
		}

		tmpFile, err := os.CreateTemp(filepath.Dir(destPath), filepath.Base(destPath)+".*.tmp")
		if err != nil {
			_ = resp.Body.Close()
			return err
		}
		tmpPath := tmpFile.Name()
		n, copyErr := io.Copy(tmpFile, io.LimitReader(resp.Body, maxGeoDBSizeBytes+1))
		_ = tmpFile.Sync()
		_ = tmpFile.Close()
		_ = resp.Body.Close()
		if copyErr != nil || n == 0 || n > maxGeoDBSizeBytes {
			_ = os.Remove(tmpPath)
			errs = append(errs, fmt.Sprintf("%s: read failed", rawURL))
			continue
		}
		if vErr := validateDatabaseFile(kind, tmpPath); vErr != nil {
			_ = os.Remove(tmpPath)
			errs = append(errs, fmt.Sprintf("%s: invalid db: %v", rawURL, vErr))
			continue
		}
		if rErr := r.atomicReplaceDBFile(kind, tmpPath, destPath); rErr != nil {
			_ = os.Remove(tmpPath)
			return rErr
		}
		return nil
	}
	return fmt.Errorf("all mirrors failed: %s", strings.Join(errs, " | "))
}

func (r *GeoResolver) atomicReplaceDBFile(kind, tmpPath, destPath string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if kind == "country" && r.countryReader != nil {
		_ = r.countryReader.Close()
		r.countryReader = nil
	} else if kind == "asn" && r.asnReader != nil {
		_ = r.asnReader.Close()
		r.asnReader = nil
	}
	if err := os.Rename(tmpPath, destPath); err != nil {
		_ = os.Remove(destPath)
		if err2 := os.Rename(tmpPath, destPath); err2 != nil {
			return fmt.Errorf("replace %s: %w", destPath, err2)
		}
	}
	return nil
}

func validateDatabaseFile(kind, path string) error {
	if kind == "qqwry" {
		return ValidateQQWryFile(path)
	}
	reader, _, _, err := openMMDBWithStat(path)
	if err != nil {
		return err
	}
	return reader.Close()
}

func openMMDBWithStat(path string) (*maxminddb.Reader, int64, string, error) {
	fi, err := os.Stat(path)
	if err != nil {
		return nil, 0, "", err
	}
	if fi.IsDir() || fi.Size() == 0 {
		return nil, 0, "", errors.New("invalid mmdb file")
	}
	reader, err := maxminddb.Open(path)
	if err != nil {
		return nil, 0, "", err
	}
	var probe any
	if err := reader.Lookup(net.ParseIP("8.8.8.8"), &probe); err != nil {
		_ = reader.Close()
		return nil, 0, "", fmt.Errorf("mmdb sanity check failed: %w", err)
	}
	return reader, fi.Size(), fi.ModTime().UTC().Format(time.RFC3339), nil
}

func (r *GeoResolver) findCountryFile() string {
	for _, name := range []string{defaultCountryFile, "Country.mmdb", "GeoLite2-Country.mmdb", "GeoLite2-City.mmdb"} {
		p := filepath.Join(r.geoDir, name)
		if fi, err := os.Stat(p); err == nil && !fi.IsDir() && fi.Size() > 0 {
			return p
		}
	}
	return ""
}

func (r *GeoResolver) findASNFile() string {
	for _, name := range []string{defaultASNFile, "asn.mmdb", "ASN.mmdb"} {
		p := filepath.Join(r.geoDir, name)
		if fi, err := os.Stat(p); err == nil && !fi.IsDir() && fi.Size() > 0 {
			return p
		}
	}
	return ""
}

func (r *GeoResolver) findQQWryFile() string {
	for _, name := range []string{defaultQQWryFile, "qqwry_lastest.dat", "QQWry.dat"} {
		p := filepath.Join(r.geoDir, name)
		if fi, err := os.Stat(p); err == nil && !fi.IsDir() && fi.Size() > 0 {
			return p
		}
	}
	return ""
}

func buildStatusMessage(countryLoaded, asnLoaded, qqwryLoaded bool, countryErr, asnErr, qqwryErr error) string {
	switch {
	case countryLoaded && asnLoaded && qqwryLoaded:
		return "离线 Country、ASN 与纯真国内 IP 数据库均已加载"
	case countryLoaded && asnLoaded:
		return "离线 Country 与 ASN 数据库均已加载（可按需下载纯真国内库）"
	case qqwryLoaded:
		return "纯真国内 IP 数据库已加载；全球路由启用内置骨干网兜底"
	default:
		if countryErr != nil || asnErr != nil || qqwryErr != nil {
			return fmt.Sprintf("部分离线库加载异常（已启用内置兜底）: %v %v %v", countryErr, asnErr, qqwryErr)
		}
		return "当前使用内置骨干网与运营商启发式兜底；可在服务端状态页一键下载离线 GeoIP / 纯真数据库"
	}
}

type maxmindCountryRecord struct {
	Country struct {
		ISOCode string            `maxminddb:"iso_code"`
		Names   map[string]string `maxminddb:"names"`
	} `maxminddb:"country"`
	RegisteredCountry struct {
		ISOCode string            `maxminddb:"iso_code"`
		Names   map[string]string `maxminddb:"names"`
	} `maxminddb:"registered_country"`
	City struct {
		Names map[string]string `maxminddb:"names"`
	} `maxminddb:"city"`
}

func lookupCountryMMDB(reader *maxminddb.Reader, dbType string, ip net.IP) (code, name, city string) {
	switch dbType {
	case "sing-geoip":
		var raw string
		if err := reader.Lookup(ip, &raw); err == nil {
			code = normalizeCountryCode(raw)
		}
		return code, CountryNameZH(code), ""
	case "Meta-geoip0":
		var raw any
		if err := reader.Lookup(ip, &raw); err == nil {
			code = extractMetaCountryCode(raw)
		}
		return code, CountryNameZH(code), ""
	default:
		var rec maxmindCountryRecord
		if err := reader.Lookup(ip, &rec); err == nil {
			code = normalizeCountryCode(rec.Country.ISOCode)
			names := rec.Country.Names
			if code == "" {
				code = normalizeCountryCode(rec.RegisteredCountry.ISOCode)
				names = rec.RegisteredCountry.Names
			}
			if names != nil {
				if zh := names["zh-CN"]; zh != "" {
					name = zh
				} else if en := names["en"]; en != "" {
					name = en
				}
			}
			if rec.City.Names != nil {
				if zh := rec.City.Names["zh-CN"]; zh != "" {
					city = zh
				} else if en := rec.City.Names["en"]; en != "" {
					city = en
				}
			}
		}
		if code == "" {
			var raw any
			if err := reader.Lookup(ip, &raw); err == nil {
				code = extractMetaCountryCode(raw)
			}
		}
		if code != "" && name == "" {
			name = CountryNameZH(code)
		}
		return code, name, city
	}
}

func extractMetaCountryCode(raw any) string {
	switch v := raw.(type) {
	case string:
		norm := normalizeCountryCode(v)
		if len(norm) == 2 {
			return norm
		}
	case []any:
		for _, item := range v {
			if s, ok := item.(string); ok {
				norm := normalizeCountryCode(s)
				if _, known := countryNameZHMap[norm]; known {
					return norm
				}
			}
		}
	case map[string]any:
		if c, ok := v["country"].(map[string]any); ok {
			if iso, ok := c["iso_code"].(string); ok {
				return normalizeCountryCode(iso)
			}
		}
		if iso, ok := v["iso_code"].(string); ok {
			return normalizeCountryCode(iso)
		}
	}
	return ""
}

type geoLite2ASNRecord struct {
	Number uint   `maxminddb:"autonomous_system_number"`
	Org    string `maxminddb:"autonomous_system_organization"`
}

type ipinfoASNRecord struct {
	ASN  string `maxminddb:"asn"`
	Name string `maxminddb:"name"`
}

func lookupASNMMDB(reader *maxminddb.Reader, dbType string, ip net.IP) (uint, string) {
	if strings.Contains(strings.ToLower(dbType), "ipinfo") {
		var rec ipinfoASNRecord
		if err := reader.Lookup(ip, &rec); err == nil && (rec.ASN != "" || rec.Name != "") {
			return parseASNNumber(rec.ASN), strings.TrimSpace(rec.Name)
		}
	}
	var rec geoLite2ASNRecord
	if err := reader.Lookup(ip, &rec); err == nil && (rec.Number > 0 || rec.Org != "") {
		return rec.Number, strings.TrimSpace(rec.Org)
	}
	var alt ipinfoASNRecord
	if err := reader.Lookup(ip, &alt); err == nil && (alt.ASN != "" || alt.Name != "") {
		return parseASNNumber(alt.ASN), strings.TrimSpace(alt.Name)
	}
	return 0, ""
}

func parseASNNumber(s string) uint {
	s = strings.TrimPrefix(strings.ToUpper(strings.TrimSpace(s)), "AS")
	n, err := strconv.ParseUint(s, 10, 32)
	if err != nil {
		return 0
	}
	return uint(n)
}

func normalizeCountryCode(code string) string {
	code = strings.ToUpper(strings.TrimSpace(code))
	if code == "UK" {
		return "GB"
	}
	return code
}

type fallbackPrefixEntry struct {
	prefix      netip.Prefix
	countryCode string
	city        string
	asn         uint
	org         string
}

var fallbackPrefixes = []fallbackPrefixEntry{
	{netip.MustParsePrefix("59.43.0.0/16"), "CN", "", 4809, "China Telecom Next Carrying Network (CN2)"},
	{netip.MustParsePrefix("202.97.0.0/16"), "CN", "", 4134, "CHINANET-BACKBONE"},
	{netip.MustParsePrefix("202.96.0.0/16"), "CN", "", 4134, "CHINANET"},
	{netip.MustParsePrefix("218.105.0.0/16"), "CN", "", 9929, "China Unicom Industrial Internet Backbone"},
	{netip.MustParsePrefix("210.51.0.0/16"), "CN", "", 9929, "China Unicom Industrial Internet Backbone"},
	{netip.MustParsePrefix("219.158.0.0/16"), "CN", "", 4837, "CHINA169-BACKBONE"},
	{netip.MustParsePrefix("223.120.0.0/16"), "HK", "香港", 58453, "China Mobile International Limited"},
	{netip.MustParsePrefix("221.183.0.0/16"), "CN", "", 9808, "China Mobile Communications Corporation"},
	{netip.MustParsePrefix("221.176.0.0/16"), "CN", "", 9808, "China Mobile Communications Corporation"},
	{netip.MustParsePrefix("114.114.114.0/24"), "CN", "南京", 4134, "Nanjing Xinfeng Information Technologies"},
	{netip.MustParsePrefix("223.5.5.0/24"), "CN", "杭州", 37963, "Alibaba Cloud DNS"},
	{netip.MustParsePrefix("223.6.6.0/24"), "CN", "杭州", 37963, "Alibaba Cloud DNS"},
	{netip.MustParsePrefix("119.29.29.0/24"), "CN", "深圳", 45090, "Tencent Cloud"},
	{netip.MustParsePrefix("1.1.1.0/24"), "US", "", 13335, "Cloudflare, Inc."},
	{netip.MustParsePrefix("104.16.0.0/12"), "US", "", 13335, "Cloudflare, Inc."},
	{netip.MustParsePrefix("8.8.8.0/24"), "US", "", 15169, "Google LLC"},
	{netip.MustParsePrefix("8.8.4.0/24"), "US", "", 15169, "Google LLC"},
	{netip.MustParsePrefix("34.64.0.0/10"), "US", "", 396982, "Google Cloud"},
	{netip.MustParsePrefix("52.0.0.0/11"), "US", "", 16509, "Amazon.com, Inc."},
	{netip.MustParsePrefix("129.250.0.0/16"), "JP", "东京", 2914, "NTT America, Inc."},
	{netip.MustParsePrefix("168.95.0.0/16"), "TW", "台北", 3462, "Chunghwa Telecom Co., Ltd."},
	{netip.MustParsePrefix("165.21.0.0/16"), "SG", "新加坡", 7473, "Singapore Telecommunications"},
}

func lookupFallbackPrefix(addr netip.Addr) (fallbackPrefixEntry, bool) {
	for _, entry := range fallbackPrefixes {
		if entry.prefix.Contains(addr) {
			return entry, true
		}
	}
	return fallbackPrefixEntry{}, false
}
