package ota

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/phonemanager/phonemanager-server/internal/auth"
	"github.com/phonemanager/phonemanager-server/internal/model"
	"gorm.io/gorm/clause"
)

const (
	BootstrapAssetPath        = "assets/pm_bootstrap.json"
	settingKeyBootstrapPreset = "ota.bootstrap.preset"
	bootstrapTmpSubdir        = "tmp-bootstrap"

	defaultLinkExpireMinutes = 30
	minLinkExpireMinutes     = 5
	maxLinkExpireMinutes     = 1440
)

var (
	ErrBootstrapLinkNotFound  = errors.New("下载链接不存在或已作废")
	ErrBootstrapLinkExpired   = errors.New("下载链接已过期")
	ErrBootstrapLinkExhausted = errors.New("下载链接已达到最大下载次数")
	ErrBootstrapForbidden     = errors.New("无权访问该分组对应的资源")
)

// APKBootstrapPayload is embedded as assets/pm_bootstrap.json inside a preconfigured Agent APK
// and cryptographically protected by v1+v2+v3 APK signatures. It NEVER contains plaintext passwords.
type APKBootstrapPayload struct {
	SchemaVersion   int      `json:"schemaVersion"`
	BootstrapID     string   `json:"bootstrapId"`
	ServerUrls      []string `json:"serverUrls"`
	PreferLan       bool     `json:"preferLan"`
	EnrollmentToken string   `json:"enrollmentToken"`
	OpsPasswordHash string   `json:"opsPasswordHash,omitempty"`
	GeneratedAt     string   `json:"generatedAt"`
}

// BootstrapPreset stores the admin's saved default parameters for generating preconfigured APKs.
type BootstrapPreset struct {
	ReleaseID          uint     `json:"releaseId"`
	ServerUrls         []string `json:"serverUrls"`
	PreferLan          bool     `json:"preferLan"`
	TokenID            uint     `json:"tokenId"`
	EnrollmentToken    string   `json:"enrollmentToken"`
	IncludeOpsPassword bool     `json:"includeOpsPassword"`
	LinkExpireMinutes  int      `json:"linkExpireMinutes"`
	LinkMaxDownloads   int      `json:"linkMaxDownloads"`
	FileNamePrefix     string   `json:"fileNamePrefix"`
}

// DefaultBootstrapPreset returns safe out-of-the-box defaults for preconfigured APK generation.
func DefaultBootstrapPreset() BootstrapPreset {
	return BootstrapPreset{
		ReleaseID:          0,
		ServerUrls:         []string{},
		PreferLan:          true,
		TokenID:            0,
		EnrollmentToken:    "",
		IncludeOpsPassword: true,
		LinkExpireMinutes:  defaultLinkExpireMinutes,
		LinkMaxDownloads:   0,
		FileNamePrefix:     "",
	}
}

// BootstrapBuildRequest specifies parameters for producing a signed preconfigured Agent APK.
type BootstrapBuildRequest struct {
	ReleaseID          uint            `json:"releaseId"`
	ServerUrls         []string        `json:"serverUrls"`
	PreferLan          bool            `json:"preferLan"`
	TokenID            uint            `json:"tokenId"`
	EnrollmentToken    string          `json:"enrollmentToken"`
	IncludeOpsPassword bool            `json:"includeOpsPassword"`
	CustomOpsPassword  string          `json:"customOpsPassword"`
	FileNamePrefix     string          `json:"fileNamePrefix"`
	Scope              *auth.DataScope `json:"-"`
}

// BootstrapBuildOutput holds the freshly signed preconfigured APK binary and its metadata.
type BootstrapBuildOutput struct {
	APKBytes          []byte              `json:"-"`
	FileName          string              `json:"fileName"`
	FileSize          int64               `json:"fileSize"`
	Sha256            string              `json:"sha256"`
	SignatureChecksum string              `json:"signatureChecksum"`
	ReleaseID         uint                `json:"releaseId"`
	VersionName       string              `json:"versionName"`
	VersionCode       int                 `json:"versionCode"`
	ServerUrls        []string            `json:"serverUrls"`
	PreferLan         bool                `json:"preferLan"`
	TokenID           uint                `json:"tokenId"`
	TokenName         string              `json:"tokenName"`
	GroupID           uint                `json:"groupId"`
	GroupName         string              `json:"groupName"`
	HasOpsPassword    bool                `json:"hasOpsPassword"`
	Payload           APKBootstrapPayload `json:"payload"`
}

// BootstrapLinkCreateRequest extends BootstrapBuildRequest with short-link TTL, quota, and base URLs.
type BootstrapLinkCreateRequest struct {
	BootstrapBuildRequest
	ExpireMinutes   int    `json:"expireMinutes"`
	MaxDownloads    int    `json:"maxDownloads"`
	CreatedBy       string `json:"-"`
	LanBaseURL      string `json:"-"`
	ExternalBaseURL string `json:"-"`
}

// BootstrapDownloadLink represents an active time-limited, token-gated preconfigured APK download link.
type BootstrapDownloadLink struct {
	Token               string    `json:"token"`
	FileName            string    `json:"fileName"`
	FileSize            int64     `json:"fileSize"`
	Sha256              string    `json:"sha256"`
	SignatureChecksum   string    `json:"signatureChecksum"`
	ReleaseID           uint      `json:"releaseId"`
	VersionName         string    `json:"versionName"`
	VersionCode         int       `json:"versionCode"`
	ServerUrls          []string  `json:"serverUrls"`
	PreferLan           bool      `json:"preferLan"`
	TokenID             uint      `json:"tokenId"`
	TokenName           string    `json:"tokenName"`
	GroupID             uint      `json:"groupId"`
	GroupName           string    `json:"groupName"`
	HasOpsPassword      bool      `json:"hasOpsPassword"`
	DownloadCount       int       `json:"downloadCount"`
	MaxDownloads        int       `json:"maxDownloads"`
	DownloadPath        string    `json:"downloadPath"`
	LanDownloadURL      string    `json:"lanDownloadUrl"`
	ExternalDownloadURL string    `json:"externalDownloadUrl"`
	ExpiresAt           time.Time `json:"expiresAt"`
	CreatedBy           string    `json:"createdBy"`
	CreatedAt           time.Time `json:"createdAt"`

	filePath string
}

func (l *BootstrapDownloadLink) clone() BootstrapDownloadLink {
	cp := *l
	if l.ServerUrls != nil {
		cp.ServerUrls = append([]string(nil), l.ServerUrls...)
	} else {
		cp.ServerUrls = []string{}
	}
	return cp
}

// ======================== URL & Password Utilities ========================

// NormalizeServerURLList trims entries, strips trailing slashes, validates http/https URLs with
// valid hosts/ports, and deduplicates case-insensitively on scheme+host (and path) while preserving order.
func NormalizeServerURLList(urls []string) []string {
	out := make([]string, 0, len(urls))
	seen := make(map[string]struct{}, len(urls))

	for _, raw := range urls {
		s := strings.TrimSpace(raw)
		if s == "" {
			continue
		}
		if strings.ContainsAny(s, " \t\r\n") {
			continue
		}
		u, err := url.Parse(s)
		if err != nil {
			continue
		}
		scheme := strings.ToLower(strings.TrimSpace(u.Scheme))
		if scheme != "http" && scheme != "https" {
			continue
		}
		if u.User != nil {
			continue
		}
		hostname := strings.TrimSpace(u.Hostname())
		if hostname == "" {
			continue
		}
		if portStr := u.Port(); portStr != "" {
			p, pErr := strconv.Atoi(portStr)
			if pErr != nil || p <= 0 || p > 65535 {
				continue
			}
		}

		cleanPath := strings.TrimRight(u.Path, "/")
		normalized := scheme + "://" + u.Host + cleanPath
		dedupKey := scheme + "://" + strings.ToLower(u.Host) + cleanPath
		if _, dup := seen[dedupKey]; dup {
			continue
		}
		seen[dedupKey] = struct{}{}
		out = append(out, normalized)
	}
	return out
}

func isHexString(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		ok := (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
		if !ok {
			return false
		}
	}
	return true
}

// IsValidOpsPasswordHash validates the strict sha256$<saltHex>$<64hexDigest> format shared with Android OpsPasswordGuard.
func IsValidOpsPasswordHash(stored string) bool {
	parts := strings.Split(strings.TrimSpace(stored), "$")
	if len(parts) != 3 {
		return false
	}
	if !strings.EqualFold(parts[0], "sha256") {
		return false
	}
	salt := parts[1]
	digest := parts[2]
	if len(salt) == 0 || len(salt) > 64 || !isHexString(salt) {
		return false
	}
	if len(digest) != 64 || !isHexString(digest) {
		return false
	}
	return true
}

// HashOpsPasswordPlaintext converts a plaintext admin password into sha256$<16hexSalt>$<64hexDigest>
// using SHA-256(salt + ":" + plain), matching OpsPasswordGuard.kt and handler_ota.go.
// Already-valid sha256$<salt>$<digest> values are returned trimmed as-is; blank inputs return "".
func HashOpsPasswordPlaintext(plain string) (string, error) {
	if strings.TrimSpace(plain) == "" {
		return "", nil
	}
	trimmed := strings.TrimSpace(plain)
	if IsValidOpsPasswordHash(trimmed) {
		return trimmed, nil
	}
	var saltBytes [8]byte
	if _, err := rand.Read(saltBytes[:]); err != nil {
		return "", fmt.Errorf("生成管理员密码随机盐失败: %w", err)
	}
	saltHex := hex.EncodeToString(saltBytes[:])
	sum := sha256.Sum256([]byte(saltHex + ":" + plain))
	return fmt.Sprintf("sha256$%s$%s", saltHex, hex.EncodeToString(sum[:])), nil
}

// ResolveEffectiveOpsPasswordHash reads agent_remote_configs in group-override -> global (group_id=0)
// precedence and returns the effective valid password hash, whether opsPasswordRequired is true, and
// whether opsPasswordRequired was explicitly set to false.
func (s *Service) ResolveEffectiveOpsPasswordHash(groupID uint) (hash string, required bool, explicitDisabled bool) {
	if s.db == nil {
		return "", false, false
	}
	keys := []string{"security.opsPasswordHash", "security.opsPasswordRequired"}
	var rows []model.AgentRemoteConfig
	if groupID > 0 {
		s.db.Where("group_id IN ? AND cfg_key IN ?", []uint{0, groupID}, keys).Order("group_id ASC").Find(&rows)
	} else {
		s.db.Where("group_id = 0 AND cfg_key IN ?", keys).Find(&rows)
	}

	merged := make(map[string]string, len(rows))
	hasReq := false
	for _, r := range rows {
		merged[r.CfgKey] = strings.TrimSpace(r.Value)
		if r.CfgKey == "security.opsPasswordRequired" {
			hasReq = true
		}
	}

	if rawHash := merged["security.opsPasswordHash"]; IsValidOpsPasswordHash(rawHash) {
		hash = rawHash
	}
	if hasReq {
		switch strings.ToLower(merged["security.opsPasswordRequired"]) {
		case "true", "1", "yes", "on":
			required = true
		case "false", "0", "no", "off":
			required = false
			explicitDisabled = true
		}
	}
	return hash, required, explicitDisabled
}

// ======================== Preset Persistence ========================

func normalizeBootstrapPreset(in BootstrapPreset) BootstrapPreset {
	in.ServerUrls = NormalizeServerURLList(in.ServerUrls)
	in.EnrollmentToken = strings.TrimSpace(in.EnrollmentToken)
	in.FileNamePrefix = sanitizeBootstrapFilePrefix(in.FileNamePrefix)
	if in.LinkExpireMinutes <= 0 {
		in.LinkExpireMinutes = defaultLinkExpireMinutes
	} else if in.LinkExpireMinutes < minLinkExpireMinutes {
		in.LinkExpireMinutes = minLinkExpireMinutes
	} else if in.LinkExpireMinutes > maxLinkExpireMinutes {
		in.LinkExpireMinutes = maxLinkExpireMinutes
	}
	if in.LinkMaxDownloads < 0 {
		in.LinkMaxDownloads = 0
	}
	return in
}

// GetBootstrapPreset loads the persisted preconfigured APK preset from SystemSetting.
func (s *Service) GetBootstrapPreset() BootstrapPreset {
	preset := DefaultBootstrapPreset()
	if s.db == nil {
		return preset
	}
	var setting model.SystemSetting
	if err := s.db.Where(model.SystemSetting{Key: settingKeyBootstrapPreset}).First(&setting).Error; err == nil && strings.TrimSpace(setting.Value) != "" {
		_ = json.Unmarshal([]byte(setting.Value), &preset)
	}
	return normalizeBootstrapPreset(preset)
}

// SaveBootstrapPreset validates and persists the preconfigured APK preset to SystemSetting.
func (s *Service) SaveBootstrapPreset(in BootstrapPreset) (BootstrapPreset, error) {
	if s.db == nil {
		return DefaultBootstrapPreset(), errors.New("数据库未就绪")
	}
	clean := normalizeBootstrapPreset(in)
	raw, err := json.Marshal(clean)
	if err != nil {
		return clean, err
	}
	setting := model.SystemSetting{
		Key:         settingKeyBootstrapPreset,
		Value:       string(raw),
		Description: "预配置专属 Agent APK 生成器默认预设",
		UpdatedAt:   time.Now().UTC(),
	}
	if err := s.db.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "key"}},
		DoUpdates: clause.AssignmentColumns([]string{"value", "description", "updated_at"}),
	}).Create(&setting).Error; err != nil {
		return clean, err
	}
	return clean, nil
}

// ======================== Preconfigured APK Builder ========================

func sanitizeBootstrapFilePrefix(prefix string) string {
	s := strings.TrimSpace(prefix)
	s = strings.TrimSuffix(s, ".apk")
	s = strings.TrimSuffix(s, ".APK")
	if s == "" {
		return ""
	}
	var b strings.Builder
	count := 0
	for _, r := range s {
		if count >= 48 {
			break
		}
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '-' || r == '_' || r == '.' {
			b.WriteRune(r)
			count++
		} else if unicode.IsSpace(r) {
			b.WriteByte('-')
			count++
		}
	}
	out := strings.Trim(b.String(), ".-_")
	out = strings.ReplaceAll(out, "..", "_")
	return out
}

func buildBootstrappedFileName(prefix, versionName string) string {
	cleanPrefix := sanitizeBootstrapFilePrefix(prefix)
	if cleanPrefix == "" {
		cleanPrefix = "PhoneManager-Agent"
	}
	ver := sanitizeBootstrapFilePrefix(versionName)
	if ver == "" {
		ver = "release"
	}
	return fmt.Sprintf("%s-v%s-preconfig.apk", cleanPrefix, ver)
}

func validateEnrollmentTokenForBootstrap(tok *model.EnrollmentToken, scope *auth.DataScope) error {
	if tok == nil {
		return errors.New("注册口令不存在")
	}
	if scope != nil && !scope.CanAccessGroup(tok.GroupID) {
		return ErrBootstrapForbidden
	}
	if !tok.Enabled {
		return errors.New("所选注册口令已停用，请选择其他有效口令")
	}
	if tok.ExpiresAt != nil && time.Now().UTC().After(*tok.ExpiresAt) {
		return errors.New("所选注册口令已过期，请续期或更换口令")
	}
	if tok.MaxUses > 0 && tok.UsedCount >= tok.MaxUses {
		return errors.New("所选注册口令使用次数已达上限")
	}
	return nil
}

func (s *Service) resolveBootstrapRelease(releaseID uint) (*model.ApkRelease, error) {
	var rel model.ApkRelease
	if releaseID > 0 {
		if err := s.db.First(&rel, releaseID).Error; err != nil {
			return nil, errors.New("指定的 APK 版本不存在")
		}
		if !rel.IsAgentPackage {
			return nil, errors.New("仅支持对 Android Agent 客户端安装包注入预配置")
		}
		return &rel, nil
	}

	if active, err := s.PickActiveRelease("stable", "universal"); err == nil && active != nil && active.IsAgentPackage {
		return active, nil
	}
	if err := s.db.Where("is_agent_package = ?", true).Order("is_active DESC, version_code DESC, id DESC").First(&rel).Error; err != nil {
		return nil, errors.New("当前尚无可用的 Android Agent 安装包，请先在 OTA 版本中心上传或同步")
	}
	return &rel, nil
}

func (s *Service) resolveBootstrapToken(tokenID uint, rawToken string, scope *auth.DataScope) (*model.EnrollmentToken, error) {
	manualTok := strings.TrimSpace(rawToken)
	if manualTok != "" {
		var tok model.EnrollmentToken
		if err := s.db.Where("token = ?", manualTok).First(&tok).Error; err != nil {
			return nil, errors.New("指定的注册口令不存在，请核对口令内容")
		}
		if err := validateEnrollmentTokenForBootstrap(&tok, scope); err != nil {
			return nil, err
		}
		return &tok, nil
	}

	if tokenID > 0 {
		var tok model.EnrollmentToken
		if err := s.db.First(&tok, tokenID).Error; err != nil {
			return nil, errors.New("指定的注册口令不存在")
		}
		if err := validateEnrollmentTokenForBootstrap(&tok, scope); err != nil {
			return nil, err
		}
		return &tok, nil
	}

	q := s.db.Model(&model.EnrollmentToken{}).Where("enabled = ?", true)
	if scope != nil && !scope.All {
		if len(scope.AllowedGroupIDs) == 0 {
			return nil, ErrBootstrapForbidden
		}
		q = q.Where("group_id IN ?", scope.AllowedGroupIDs)
	}
	var candidates []model.EnrollmentToken
	if err := q.Order("id ASC").Find(&candidates).Error; err != nil {
		return nil, err
	}
	for i := range candidates {
		if err := validateEnrollmentTokenForBootstrap(&candidates[i], scope); err == nil {
			return &candidates[i], nil
		}
	}
	return nil, errors.New("未找到可用的已启用注册口令，请先在「设备接入」中创建有效口令")
}

// BuildBootstrappedAPK reads the clean base Agent ApkRelease (WITHOUT modifying the file on disk),
// injects assets/pm_bootstrap.json with normalized server URLs, enrollment token, and salted SHA-256
// opsPasswordHash (never plaintext), and signs with the managed enterprise keystore (v1+v2+v3).
func (s *Service) BuildBootstrappedAPK(req BootstrapBuildRequest) (*BootstrapBuildOutput, error) {
	if s.db == nil {
		return nil, errors.New("数据库未就绪")
	}

	urls := NormalizeServerURLList(req.ServerUrls)
	if len(urls) == 0 {
		return nil, errors.New("请至少提供一个有效的服务端地址（需以 http:// 或 https:// 开头）")
	}

	// Default zero DataScope with no AllowedGroupIDs for direct Go callers without explicit RBAC context:
	// API handlers always pass ua.Scope explicitly. If neither All nor AllowedGroupIDs was populated by a
	// direct internal caller, check req.Scope as provided.
	rel, err := s.resolveBootstrapRelease(req.ReleaseID)
	if err != nil {
		return nil, err
	}
	if _, statErr := os.Stat(rel.FilePath); statErr != nil {
		return nil, errors.New("源 Agent APK 磁盘文件缺失，请重新上传或同步后再试")
	}

	tok, err := s.resolveBootstrapToken(req.TokenID, req.EnrollmentToken, req.Scope)
	if err != nil {
		return nil, err
	}

	groupName := ""
	if tok.GroupID > 0 {
		var grp model.DeviceGroup
		if err := s.db.First(&grp, tok.GroupID).Error; err == nil {
			groupName = grp.Name
		}
	}

	opsHash := ""
	if strings.TrimSpace(req.CustomOpsPassword) != "" {
		hashed, hErr := HashOpsPasswordPlaintext(req.CustomOpsPassword)
		if hErr != nil {
			return nil, hErr
		}
		opsHash = hashed
	} else if req.IncludeOpsPassword {
		effHash, _, explicitDisabled := s.ResolveEffectiveOpsPasswordHash(tok.GroupID)
		if !explicitDisabled && effHash != "" {
			opsHash = effHash
		}
	}

	payload := APKBootstrapPayload{
		SchemaVersion:   1,
		BootstrapID:     "bs_" + auth.RandomHex(12),
		ServerUrls:      urls,
		PreferLan:       req.PreferLan,
		EnrollmentToken: tok.Token,
		OpsPasswordHash: opsHash,
		GeneratedAt:     time.Now().UTC().Format(time.RFC3339),
	}
	payloadBytes, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("编码预配置引导数据失败: %w", err)
	}

	// Read-only load of base APK bytes; base ApkRelease on disk is NEVER touched.
	baseAPKBytes, err := os.ReadFile(rel.FilePath)
	if err != nil {
		return nil, fmt.Errorf("读取基础 APK 文件失败: %w", err)
	}

	mat, _, err := s.LoadEnterpriseSigningMaterial()
	if err != nil {
		return nil, fmt.Errorf("加载企业签名密钥失败: %w", err)
	}

	signedBytes, err := ResignAPKBytesWithEntries(baseAPKBytes, mat, map[string][]byte{
		BootstrapAssetPath: payloadBytes,
	})
	if err != nil {
		return nil, fmt.Errorf("重签名预配置 APK 失败: %w", err)
	}

	sum := sha256.Sum256(signedBytes)
	shaHex := hex.EncodeToString(sum[:])
	_, _, sigChk := certFingerprintInfo(mat.Cert)
	fileName := buildBootstrappedFileName(req.FileNamePrefix, rel.VersionName)

	return &BootstrapBuildOutput{
		APKBytes:          signedBytes,
		FileName:          fileName,
		FileSize:          int64(len(signedBytes)),
		Sha256:            shaHex,
		SignatureChecksum: sigChk,
		ReleaseID:         rel.ID,
		VersionName:       rel.VersionName,
		VersionCode:       rel.VersionCode,
		ServerUrls:        append([]string(nil), urls...),
		PreferLan:         req.PreferLan,
		TokenID:           tok.ID,
		TokenName:         tok.Name,
		GroupID:           tok.GroupID,
		GroupName:         groupName,
		HasOpsPassword:    opsHash != "",
		Payload:           payload,
	}, nil
}

// ======================== Temporary Bootstrap Download Link Manager ========================

// BootstrapLinkManager stores short-lived preconfigured APKs under {dataDir}/tmp-bootstrap/
// guarded by 192-bit CSPRNG tokens (`dl_<48hex>`), TTL expiry, and optional max download counts.
type BootstrapLinkManager struct {
	mu    sync.Mutex
	dir   string
	links map[string]*BootstrapDownloadLink
	nowFn func() time.Time
}

func NewBootstrapLinkManager(dir string) *BootstrapLinkManager {
	return &BootstrapLinkManager{
		dir:   dir,
		links: make(map[string]*BootstrapDownloadLink),
		nowFn: func() time.Time { return time.Now().UTC() },
	}
}

func (m *BootstrapLinkManager) SetDir(dir string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.dir = dir
}

func (m *BootstrapLinkManager) now() time.Time {
	if m.nowFn != nil {
		return m.nowFn()
	}
	return time.Now().UTC()
}

func generateBootstrapLinkToken() (string, error) {
	var raw [24]byte // 192-bit CSPRNG entropy -> 48 hex chars
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("生成临时下载令牌失败: %w", err)
	}
	return "dl_" + hex.EncodeToString(raw[:]), nil
}

// CleanupStaleFiles removes any orphan temporary files in tmp-bootstrap/ not referenced by active in-memory links.
func (m *BootstrapLinkManager) CleanupStaleFiles() int {
	m.mu.Lock()
	dir := m.dir
	activePaths := make(map[string]struct{}, len(m.links))
	for _, l := range m.links {
		if l.filePath != "" {
			activePaths[filepath.Clean(l.filePath)] = struct{}{}
		}
	}
	m.mu.Unlock()

	if strings.TrimSpace(dir) == "" {
		return 0
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0
	}
	removed := 0
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		full := filepath.Clean(filepath.Join(dir, entry.Name()))
		if _, keep := activePaths[full]; keep {
			continue
		}
		if os.Remove(full) == nil {
			removed++
		}
	}
	return removed
}

func (s *Service) ensureBootstrapLinkManager() *BootstrapLinkManager {
	if s.bootstrapLinks == nil {
		s.bootstrapLinks = NewBootstrapLinkManager(filepath.Join(s.dataDir, bootstrapTmpSubdir))
	}
	return s.bootstrapLinks
}

// SetBootstrapLinkClockForTest overrides the clock used by BootstrapLinkManager (intended for unit tests).
func (s *Service) SetBootstrapLinkClockForTest(fn func() time.Time) {
	m := s.ensureBootstrapLinkManager()
	m.mu.Lock()
	defer m.mu.Unlock()
	if fn == nil {
		m.nowFn = func() time.Time { return time.Now().UTC() }
	} else {
		m.nowFn = fn
	}
}

// CreateBootstrapLink builds a signed preconfigured APK, persists it temporarily under tmp-bootstrap/,
// and registers a 192-bit token-gated download link with TTL and optional max download quota.
func (s *Service) CreateBootstrapLink(req BootstrapLinkCreateRequest) (*BootstrapDownloadLink, error) {
	out, err := s.BuildBootstrappedAPK(req.BootstrapBuildRequest)
	if err != nil {
		return nil, err
	}

	expireMinutes := req.ExpireMinutes
	if expireMinutes <= 0 {
		expireMinutes = defaultLinkExpireMinutes
	} else if expireMinutes < minLinkExpireMinutes {
		expireMinutes = minLinkExpireMinutes
	} else if expireMinutes > maxLinkExpireMinutes {
		expireMinutes = maxLinkExpireMinutes
	}

	maxDownloads := req.MaxDownloads
	if maxDownloads < 0 {
		maxDownloads = 0
	}

	token, err := generateBootstrapLinkToken()
	if err != nil {
		return nil, err
	}

	m := s.ensureBootstrapLinkManager()
	m.mu.Lock()
	dir := m.dir
	now := m.now()
	m.mu.Unlock()

	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("创建临时分发目录失败: %w", err)
	}
	dstPath := filepath.Join(dir, token+".apk")
	tmpPath := dstPath + ".tmp"
	if err := os.WriteFile(tmpPath, out.APKBytes, 0o600); err != nil {
		return nil, fmt.Errorf("写入临时预配置 APK 失败: %w", err)
	}
	if err := atomicReplaceFile(tmpPath, dstPath); err != nil {
		_ = os.Remove(tmpPath)
		return nil, fmt.Errorf("保存临时预配置 APK 失败: %w", err)
	}

	downloadPath := "/api/v1/agent/bootstrap-download/" + token
	lanURL := ""
	if base := strings.TrimRight(strings.TrimSpace(req.LanBaseURL), "/"); base != "" {
		lanURL = base + downloadPath
	}
	extURL := ""
	if base := strings.TrimRight(strings.TrimSpace(req.ExternalBaseURL), "/"); base != "" {
		extURL = base + downloadPath
	}

	link := &BootstrapDownloadLink{
		Token:               token,
		FileName:            out.FileName,
		FileSize:            out.FileSize,
		Sha256:              out.Sha256,
		SignatureChecksum:   out.SignatureChecksum,
		ReleaseID:           out.ReleaseID,
		VersionName:         out.VersionName,
		VersionCode:         out.VersionCode,
		ServerUrls:          append([]string(nil), out.ServerUrls...),
		PreferLan:           out.PreferLan,
		TokenID:             out.TokenID,
		TokenName:           out.TokenName,
		GroupID:             out.GroupID,
		GroupName:           out.GroupName,
		HasOpsPassword:      out.HasOpsPassword,
		DownloadCount:       0,
		MaxDownloads:        maxDownloads,
		DownloadPath:        downloadPath,
		LanDownloadURL:      lanURL,
		ExternalDownloadURL: extURL,
		ExpiresAt:           now.Add(time.Duration(expireMinutes) * time.Minute),
		CreatedBy:           strings.TrimSpace(req.CreatedBy),
		CreatedAt:           now,
		filePath:            dstPath,
	}

	m.mu.Lock()
	m.links[token] = link
	cp := link.clone()
	m.mu.Unlock()
	return &cp, nil
}

// ListBootstrapLinks returns all active (non-expired) temporary bootstrap download links sorted newest first.
func (s *Service) ListBootstrapLinks() []BootstrapDownloadLink {
	return s.ListBootstrapLinksScoped(auth.DataScope{All: true})
}

// ListBootstrapLinksScoped returns active (non-expired) temporary bootstrap download links sorted newest first,
// filtered by the caller's RBAC DataScope.
func (s *Service) ListBootstrapLinksScoped(scope auth.DataScope) []BootstrapDownloadLink {
	m := s.ensureBootstrapLinkManager()
	now := m.now()

	var expiredFiles []string
	m.mu.Lock()
	list := make([]BootstrapDownloadLink, 0, len(m.links))
	for tok, link := range m.links {
		if !now.Before(link.ExpiresAt) {
			expiredFiles = append(expiredFiles, link.filePath)
			delete(m.links, tok)
			continue
		}
		if !scope.CanAccessGroup(link.GroupID) {
			continue
		}
		list = append(list, link.clone())
	}
	m.mu.Unlock()

	for _, f := range expiredFiles {
		if f != "" {
			_ = os.Remove(f)
		}
	}

	sort.Slice(list, func(i, j int) bool {
		if list[i].CreatedAt.Equal(list[j].CreatedAt) {
			return list[i].Token > list[j].Token
		}
		return list[i].CreatedAt.After(list[j].CreatedAt)
	})
	return list
}

// PeekBootstrapLink validates token existence, expiry, and remaining download quota WITHOUT consuming a download.
func (s *Service) PeekBootstrapLink(token string) (BootstrapDownloadLink, error) {
	token = strings.TrimSpace(token)
	if token == "" {
		return BootstrapDownloadLink{}, ErrBootstrapLinkNotFound
	}
	m := s.ensureBootstrapLinkManager()
	now := m.now()

	var staleFile string
	m.mu.Lock()
	link, ok := m.links[token]
	if !ok {
		m.mu.Unlock()
		return BootstrapDownloadLink{}, ErrBootstrapLinkNotFound
	}
	if !now.Before(link.ExpiresAt) {
		staleFile = link.filePath
		delete(m.links, token)
		m.mu.Unlock()
		if staleFile != "" {
			_ = os.Remove(staleFile)
		}
		return BootstrapDownloadLink{}, ErrBootstrapLinkExpired
	}
	if link.MaxDownloads > 0 && link.DownloadCount >= link.MaxDownloads {
		m.mu.Unlock()
		return BootstrapDownloadLink{}, ErrBootstrapLinkExhausted
	}
	cp := link.clone()
	filePath := link.filePath
	m.mu.Unlock()

	if _, err := os.Stat(filePath); err != nil {
		return BootstrapDownloadLink{}, ErrBootstrapLinkNotFound
	}
	return cp, nil
}

// ConsumeBootstrapLink atomically verifies token validity, expiry, and maxDownloads, increments DownloadCount,
// and returns the disk path and metadata snapshot for streaming.
func (s *Service) ConsumeBootstrapLink(token string) (string, BootstrapDownloadLink, error) {
	token = strings.TrimSpace(token)
	if token == "" {
		return "", BootstrapDownloadLink{}, ErrBootstrapLinkNotFound
	}
	m := s.ensureBootstrapLinkManager()
	now := m.now()

	var staleFile string
	m.mu.Lock()
	link, ok := m.links[token]
	if !ok {
		m.mu.Unlock()
		return "", BootstrapDownloadLink{}, ErrBootstrapLinkNotFound
	}
	if !now.Before(link.ExpiresAt) {
		staleFile = link.filePath
		delete(m.links, token)
		m.mu.Unlock()
		if staleFile != "" {
			_ = os.Remove(staleFile)
		}
		return "", BootstrapDownloadLink{}, ErrBootstrapLinkExpired
	}
	if link.MaxDownloads > 0 && link.DownloadCount >= link.MaxDownloads {
		m.mu.Unlock()
		return "", BootstrapDownloadLink{}, ErrBootstrapLinkExhausted
	}
	if _, err := os.Stat(link.filePath); err != nil {
		delete(m.links, token)
		m.mu.Unlock()
		return "", BootstrapDownloadLink{}, ErrBootstrapLinkNotFound
	}
	link.DownloadCount++
	filePath := link.filePath
	cp := link.clone()
	m.mu.Unlock()

	return filePath, cp, nil
}

// RevokeBootstrapLink immediately invalidates token and removes its temporary APK file from disk.
func (s *Service) RevokeBootstrapLink(token string) error {
	return s.RevokeBootstrapLinkScoped(token, auth.DataScope{All: true})
}

// RevokeBootstrapLinkScoped revokes token after verifying caller's RBAC DataScope.
func (s *Service) RevokeBootstrapLinkScoped(token string, scope auth.DataScope) error {
	token = strings.TrimSpace(token)
	if token == "" {
		return ErrBootstrapLinkNotFound
	}
	m := s.ensureBootstrapLinkManager()

	m.mu.Lock()
	link, ok := m.links[token]
	if !ok {
		m.mu.Unlock()
		return ErrBootstrapLinkNotFound
	}
	if !scope.CanAccessGroup(link.GroupID) {
		m.mu.Unlock()
		return ErrBootstrapForbidden
	}
	filePath := link.filePath
	delete(m.links, token)
	m.mu.Unlock()

	if filePath != "" {
		_ = os.Remove(filePath)
	}
	return nil
}

// CleanupExpiredBootstrapLinks removes all expired download links and their temporary APK files from disk,
// plus any stale untracked files older than 2 minutes in tmp-bootstrap/.
func (s *Service) CleanupExpiredBootstrapLinks() int {
	m := s.ensureBootstrapLinkManager()
	now := m.now()

	var toRemove []string
	m.mu.Lock()
	dir := m.dir
	activePaths := make(map[string]struct{}, len(m.links))
	for tok, link := range m.links {
		if !now.Before(link.ExpiresAt) {
			toRemove = append(toRemove, link.filePath)
			delete(m.links, tok)
			continue
		}
		if link.filePath != "" {
			activePaths[filepath.Clean(link.filePath)] = struct{}{}
		}
	}
	m.mu.Unlock()

	removed := 0
	for _, f := range toRemove {
		if f != "" {
			_ = os.Remove(f)
		}
		removed++
	}

	if strings.TrimSpace(dir) != "" {
		if entries, err := os.ReadDir(dir); err == nil {
			realNow := time.Now()
			for _, entry := range entries {
				if entry.IsDir() {
					continue
				}
				full := filepath.Clean(filepath.Join(dir, entry.Name()))
				if _, keep := activePaths[full]; keep {
					continue
				}
				if info, iErr := entry.Info(); iErr == nil && realNow.Sub(info.ModTime()) > 2*time.Minute {
					_ = os.Remove(full)
				}
			}
		}
	}
	return removed
}
