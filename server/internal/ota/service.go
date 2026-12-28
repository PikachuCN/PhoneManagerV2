package ota

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/phonemanager/phonemanager-server/internal/auth"
	"github.com/phonemanager/phonemanager-server/internal/model"
	"github.com/phonemanager/phonemanager-server/internal/tunnel"
	"gorm.io/gorm"
)

const AgentPackageName = "com.mcms.phonemanager.agent"

// LocalBuildRunnerHook allows unit tests to override the local Gradle build step cleanly.
type LocalBuildRunnerHook func(ctx context.Context, task *model.AgentBuildTask, cfg *SourceBuildConfig, logFn func(string)) (apkPath string, sigChecksum string, err error)

// Service orchestrates APK release storage, GitHub sync, Agent source auto-building,
// managed enterprise keystore, pure-Go APK resigning, S3/R2/OSS cloud storage acceleration,
// OTA upgrade pushing, install approval, and phase reconciliation.
type Service struct {
	db             *gorm.DB
	hub            *tunnel.Hub
	apkDir         string
	dataDir        string
	externalURLMu  sync.RWMutex
	externalURL    string
	defaultRepo    string
	defaultToken   string
	defaultAPIBase string

	keystoreMu    sync.Mutex
	buildMu       sync.Mutex
	runningTaskID uint
	activeBuilds  map[uint]*activeBuildHandle

	bootstrapLinks *BootstrapLinkManager

	// Testability hooks (zero-valued in production)
	localBuildHook    LocalBuildRunnerHook
	cloudPollInterval time.Duration
}

func NewService(db *gorm.DB, hub *tunnel.Hub, apkDir string) *Service {
	_ = os.MkdirAll(apkDir, 0o755)
	dataDir := filepath.Dir(apkDir)
	if dataDir == "" || dataDir == "." {
		dataDir = "./data"
	}
	svc := &Service{
		db:             db,
		hub:            hub,
		apkDir:         apkDir,
		dataDir:        dataDir,
		defaultRepo:    DefaultGitHubRepo,
		defaultAPIBase: DefaultGitHubAPIBase,
		activeBuilds:   make(map[uint]*activeBuildHandle),
		bootstrapLinks: NewBootstrapLinkManager(filepath.Join(dataDir, bootstrapTmpSubdir)),
	}
	svc.bootstrapLinks.CleanupStaleFiles()
	return svc
}

// SetDataDir sets the root server data directory (used for keystore/, agent-src/, and tmp-bootstrap/).
func (s *Service) SetDataDir(dir string) {
	if strings.TrimSpace(dir) != "" {
		s.dataDir = strings.TrimSpace(dir)
		if s.bootstrapLinks == nil {
			s.bootstrapLinks = NewBootstrapLinkManager(filepath.Join(s.dataDir, bootstrapTmpSubdir))
		} else {
			s.bootstrapLinks.SetDir(filepath.Join(s.dataDir, bootstrapTmpSubdir))
		}
		s.bootstrapLinks.CleanupStaleFiles()
	}
}

// SetExternalURL stores the server's external base URL for background auto-OTA download links.
func (s *Service) SetExternalURL(u string) {
	s.externalURLMu.Lock()
	s.externalURL = strings.TrimRight(strings.TrimSpace(u), "/")
	s.externalURLMu.Unlock()
}

// getExternalURL safely reads the current external base URL.
func (s *Service) getExternalURL() string {
	s.externalURLMu.RLock()
	defer s.externalURLMu.RUnlock()
	return s.externalURL
}

// SetLocalBuildHook injects a custom local build runner for automated unit tests.
func (s *Service) SetLocalBuildHook(hook LocalBuildRunnerHook) {
	s.localBuildHook = hook
}

// SetCloudPollInterval overrides the GitHub Actions poll cadence (useful for fast unit tests).
func (s *Service) SetCloudPollInterval(d time.Duration) {
	s.cloudPollInterval = d
}

// SetGitHubDefaults configures fallback GitHub repository credentials from server config.yaml / PM_GITHUB_*.
func (s *Service) SetGitHubDefaults(repo, token, apiBase string) {
	if strings.TrimSpace(repo) != "" {
		s.defaultRepo = strings.TrimSpace(repo)
	}
	if strings.TrimSpace(token) != "" {
		s.defaultToken = strings.TrimSpace(token)
	}
	if strings.TrimSpace(apiBase) != "" {
		s.defaultAPIBase = strings.TrimRight(strings.TrimSpace(apiBase), "/")
	}
}

func sanitizeFileName(name string) string {
	base := filepath.Base(strings.TrimSpace(name))
	replacer := strings.NewReplacer(" ", "_", "/", "_", "\\", "_", "..", "_")
	out := replacer.Replace(base)
	if out == "" || out == "." {
		out = fmt.Sprintf("release-%d.apk", time.Now().UnixNano())
	}
	return out
}

// UploadAPKOptions configures APK upload ingestion, optional enterprise resigning, and external CDN URL.
type UploadAPKOptions struct {
	Channel             string
	FallbackPackageName string
	FallbackVersionName string
	FallbackVersionCode int
	ReleaseNotes        string
	SignatureChecksum   string
	Operator            string
	AutoResign          *bool // nil => true for Agent package, false for third-party APK
	ExternalDownloadURL string
	BaseURL             string
}

// SaveUploadedAPK preserves the concise upload signature while delegating to SaveUploadedAPKWithOptions.
func (s *Service) SaveUploadedAPK(fileName string, r io.Reader, channel, fallbackPkg, fallbackVerName string, fallbackVerCode int, releaseNotes, sigChecksum, operator string) (*model.ApkRelease, error) {
	return s.SaveUploadedAPKWithOptions(context.Background(), fileName, r, UploadAPKOptions{
		Channel:             channel,
		FallbackPackageName: fallbackPkg,
		FallbackVersionName: fallbackVerName,
		FallbackVersionCode: fallbackVerCode,
		ReleaseNotes:        releaseNotes,
		SignatureChecksum:   sigChecksum,
		Operator:            operator,
	})
}

// SaveUploadedAPKWithOptions writes an uploaded APK stream to disk, parses binary AndroidManifest.xml + SHA-256,
// optionally re-signs with the managed enterprise keystore (default true for Agent, false for third-party),
// extracts real signing certificate checksum, and optionally syncs to OSS/R2 cloud storage.
func (s *Service) SaveUploadedAPKWithOptions(ctx context.Context, fileName string, r io.Reader, opts UploadAPKOptions) (*model.ApkRelease, error) {
	channel := strings.TrimSpace(opts.Channel)
	if channel == "" {
		channel = "stable"
	}
	if channel != "stable" && channel != "beta" {
		return nil, fmt.Errorf("不支持的发布通道: %s", channel)
	}

	extURL := strings.TrimSpace(opts.ExternalDownloadURL)
	if extURL != "" && !isValidHTTPURL(extURL) {
		return nil, errors.New("自定义外部下载链接必须以 http:// 或 https:// 开头")
	}

	tmpPath := filepath.Join(s.apkDir, fmt.Sprintf("upload-%d-%s", time.Now().UnixNano(), sanitizeFileName(fileName)))
	f, err := os.Create(tmpPath)
	if err != nil {
		return nil, err
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, h), r)
	_ = f.Close()
	if err != nil {
		_ = os.Remove(tmpPath)
		return nil, err
	}
	origSum := hex.EncodeToString(h.Sum(nil))
	sum := origSum
	size := n

	meta, parseErr := ParseAPKFile(tmpPath)
	pkg := strings.TrimSpace(opts.FallbackPackageName)
	verCode := opts.FallbackVersionCode
	verName := strings.TrimSpace(opts.FallbackVersionName)
	abi := "universal"
	minSdk := 26
	if parseErr == nil && meta != nil {
		pkg = meta.PackageName
		verCode = meta.VersionCode
		verName = meta.VersionName
		abi = meta.Abi
		minSdk = meta.MinSdk
	}

	if pkg == "" || verCode <= 0 || verName == "" {
		_ = os.Remove(tmpPath)
		if parseErr != nil {
			return nil, fmt.Errorf("APK Manifest 解析失败 (%v) 且未提供完整版本号信息", parseErr)
		}
		return nil, errors.New("缺少包名或版本号信息")
	}

	isAgent := pkg == AgentPackageName
	shouldResign := isAgent
	if opts.AutoResign != nil {
		shouldResign = *opts.AutoResign
	}

	sigChecksum := strings.TrimSpace(opts.SignatureChecksum)
	signedByServer := false
	upstreamSha := ""

	if shouldResign {
		mat, _, ksErr := s.LoadEnterpriseSigningMaterial()
		if ksErr != nil {
			_ = os.Remove(tmpPath)
			return nil, fmt.Errorf("加载企业签名密钥失败: %w", ksErr)
		}
		newSha, newSize, newChk, signErr := ResignAPKFile(tmpPath, tmpPath, mat)
		if signErr != nil {
			_ = os.Remove(tmpPath)
			return nil, fmt.Errorf("企业统一重签名 APK 失败: %w", signErr)
		}
		upstreamSha = origSum
		sum = newSha
		size = newSize
		sigChecksum = newChk
		signedByServer = true
	} else if sigChecksum == "" {
		if extracted, eErr := ExtractAPKSigningCertChecksum(tmpPath); eErr == nil && extracted != "" {
			sigChecksum = extracted
		}
	}

	finalName := fmt.Sprintf("%s-v%s-%d-%s.apk", pkg, verName, verCode, sum[:8])
	finalPath := filepath.Join(s.apkDir, sanitizeFileName(finalName))
	if err := atomicReplaceFile(tmpPath, finalPath); err != nil {
		finalPath = tmpPath
	}

	cloudStatus := "local"
	if extURL != "" {
		cloudStatus = "custom_url"
	}

	rel := &model.ApkRelease{
		PackageName:         pkg,
		VersionCode:         verCode,
		VersionName:         verName,
		Channel:             channel,
		Abi:                 abi,
		FileName:            fileName,
		FilePath:            finalPath,
		FileSize:            size,
		Sha256:              sum,
		UpstreamSha256:      upstreamSha,
		MinSdk:              minSdk,
		SignatureChecksum:   sigChecksum,
		SignedByServer:      signedByServer,
		CloudSyncStatus:     cloudStatus,
		ExternalDownloadURL: extURL,
		ReleaseNotes:        opts.ReleaseNotes,
		Source:              "upload",
		IsActive:            false,
		IsAgentPackage:      isAgent,
		CreatedBy:           opts.Operator,
	}
	if err := s.db.Create(rel).Error; err != nil {
		_ = os.Remove(finalPath)
		return nil, err
	}
	if !isAgent {
		_ = s.db.Model(rel).Update("is_agent_package", false).Error
		rel.IsAgentPackage = false
	}

	// Best-effort automatic push to OSS/R2 when configured (unless custom external URL specified)
	if extURL == "" && s.shouldAutoUploadCloud() {
		if synced, syncErr := s.SyncReleaseToCloud(ctx, rel.ID); syncErr == nil && synced != nil {
			rel = synced
		} else {
			_ = s.db.First(rel, rel.ID)
		}
	}

	s.EnrichRelease(rel, opts.BaseURL)
	return rel, nil
}

// VerifyAPKNoNativeLibs enforces PhoneManager v2's zero-.so hard rule for built Android Agent APKs.
func VerifyAPKNoNativeLibs(apkPath string) error {
	zr, err := zip.OpenReader(apkPath)
	if err != nil {
		return fmt.Errorf("打开 APK ZIP 校验失败: %w", err)
	}
	defer zr.Close()

	var soFiles []string
	for _, f := range zr.File {
		if strings.HasSuffix(strings.ToLower(f.Name), ".so") {
			soFiles = append(soFiles, f.Name)
		}
	}
	if len(soFiles) > 0 {
		return fmt.Errorf("检测到违禁原生 .so 库 (%s)，违反 Agent 零原生库红线", strings.Join(soFiles, ", "))
	}
	return nil
}

// BuiltAPKMeta describes source-build provenance attached when saving a compiled APK into ApkRelease.
type BuiltAPKMeta struct {
	Channel           string
	FileName          string
	SignatureChecksum string
	ReleaseNotes      string
	SourceCommit      string
	SourceBranch      string
	SourceURL         string
	BuildTaskID       uint
	Operator          string
}

// SaveBuiltAPK validates a freshly compiled APK (manifest + SHA256 + 0 .so), copies it into apkDir,
// auto-resigns if its signature differs from the managed enterprise keystore, creates an ApkRelease
// with Source="source_build", and optionally syncs to OSS/R2.
func (s *Service) SaveBuiltAPK(srcAPKPath string, meta BuiltAPKMeta) (*model.ApkRelease, error) {
	if err := VerifyAPKNoNativeLibs(srcAPKPath); err != nil {
		return nil, err
	}
	parsed, err := ParseAPKFile(srcAPKPath)
	if err != nil {
		return nil, fmt.Errorf("解析编译产出 APK Manifest 失败: %w", err)
	}

	channel := strings.TrimSpace(meta.Channel)
	if channel != "stable" && channel != "beta" {
		channel = "beta"
	}
	fileName := strings.TrimSpace(meta.FileName)
	if fileName == "" {
		fileName = fmt.Sprintf("PhoneManager-Agent-v%s-release.apk", parsed.VersionName)
	}

	finalName := fmt.Sprintf("%s-v%s-%d-%s.apk", parsed.PackageName, parsed.VersionName, parsed.VersionCode, parsed.Sha256[:8])
	finalPath := filepath.Join(s.apkDir, sanitizeFileName(finalName))
	if err := copyFileAtomic(srcAPKPath, finalPath); err != nil {
		return nil, fmt.Errorf("归档编译 APK 失败: %w", err)
	}

	shaHex := parsed.Sha256
	fileSize := parsed.FileSize
	upstreamSha := ""
	sigChecksum := strings.TrimSpace(meta.SignatureChecksum)
	signedByServer := false

	if sigChecksum == "" {
		if extracted, eErr := ExtractAPKSigningCertChecksum(finalPath); eErr == nil && extracted != "" {
			sigChecksum = extracted
		}
	}

	// If a managed enterprise keystore is configured and this Agent build does not match it, unify signature automatically
	isAgent := parsed.PackageName == AgentPackageName
	if isAgent {
		if ksInfo := s.GetKeystoreInfo(); ksInfo.Configured && ksInfo.SignatureChecksum != "" {
			if sigChecksum != ksInfo.SignatureChecksum {
				if mat, _, matErr := s.LoadEnterpriseSigningMaterial(); matErr == nil {
					if newSha, newSize, newChk, signErr := ResignAPKFile(finalPath, finalPath, mat); signErr == nil {
						upstreamSha = parsed.Sha256
						shaHex = newSha
						fileSize = newSize
						sigChecksum = newChk
						signedByServer = true
					}
				}
			} else {
				signedByServer = true
			}
		}
	}

	rel := &model.ApkRelease{
		PackageName:       parsed.PackageName,
		VersionCode:       parsed.VersionCode,
		VersionName:       parsed.VersionName,
		Channel:           channel,
		Abi:               parsed.Abi,
		FileName:          fileName,
		FilePath:          finalPath,
		FileSize:          fileSize,
		Sha256:            shaHex,
		UpstreamSha256:    upstreamSha,
		MinSdk:            parsed.MinSdk,
		SignatureChecksum: sigChecksum,
		SignedByServer:    signedByServer,
		CloudSyncStatus:   "local",
		ReleaseNotes:      meta.ReleaseNotes,
		Source:            "source_build",
		SourceURL:         meta.SourceURL,
		SourceCommit:      meta.SourceCommit,
		SourceBranch:      meta.SourceBranch,
		BuildTaskID:       meta.BuildTaskID,
		IsActive:          false,
		IsAgentPackage:    isAgent,
		CreatedBy:         meta.Operator,
	}
	if err := s.db.Create(rel).Error; err != nil {
		_ = os.Remove(finalPath)
		return nil, err
	}
	if !isAgent {
		_ = s.db.Model(rel).Update("is_agent_package", false).Error
		rel.IsAgentPackage = false
	}

	if s.shouldAutoUploadCloud() {
		if synced, syncErr := s.SyncReleaseToCloud(context.Background(), rel.ID); syncErr == nil && synced != nil {
			rel = synced
		} else {
			_ = s.db.First(rel, rel.ID)
		}
	}
	return rel, nil
}

// EnrichRelease populates computed response fields (SignatureMatched, EffectiveDownloadURL, LocalDownloadURL).
func (s *Service) EnrichRelease(rel *model.ApkRelease, localBaseURL string) {
	if rel == nil {
		return
	}
	ksInfo := s.GetKeystoreInfo()
	s.enrichReleaseWithKeystore(rel, ksInfo, localBaseURL)
}

// EnrichReleases populates computed response fields across a slice of releases.
func (s *Service) EnrichReleases(list []model.ApkRelease, localBaseURL string) {
	if len(list) == 0 {
		return
	}
	ksInfo := s.GetKeystoreInfo()
	for i := range list {
		s.enrichReleaseWithKeystore(&list[i], ksInfo, localBaseURL)
	}
}

func (s *Service) enrichReleaseWithKeystore(rel *model.ApkRelease, ksInfo KeystoreInfo, localBaseURL string) {
	rel.SignatureMatched = ksInfo.Configured &&
		ksInfo.SignatureChecksum != "" &&
		rel.SignatureChecksum != "" &&
		rel.SignatureChecksum == ksInfo.SignatureChecksum

	if rel.CloudSyncStatus == "" {
		if strings.TrimSpace(rel.ExternalDownloadURL) != "" {
			rel.CloudSyncStatus = "custom_url"
		} else {
			rel.CloudSyncStatus = "local"
		}
	}
	urls := s.ResolveReleaseDownloadURLs(rel, localBaseURL)
	rel.EffectiveDownloadURL = urls.PrimaryURL
	rel.LocalDownloadURL = urls.LocalURL
}

// ResignRelease re-signs an existing ApkRelease on disk using the managed enterprise keystore,
// updates its SHA-256 / FileSize / SignatureChecksum / SignedByServer, and re-syncs to cloud if applicable.
func (s *Service) ResignRelease(ctx context.Context, releaseID uint, operator, baseURL string) (*model.ApkRelease, error) {
	var rel model.ApkRelease
	if err := s.db.First(&rel, releaseID).Error; err != nil {
		return nil, errors.New("APK 版本不存在")
	}
	if _, err := os.Stat(rel.FilePath); err != nil {
		return nil, errors.New("APK 磁盘文件不存在，无法重签名")
	}

	mat, _, err := s.LoadEnterpriseSigningMaterial()
	if err != nil {
		return nil, fmt.Errorf("加载企业签名密钥失败: %w", err)
	}

	upstreamSha := rel.UpstreamSha256
	if upstreamSha == "" {
		upstreamSha = rel.Sha256
	}

	oldPath := rel.FilePath
	tmpDst := filepath.Join(s.apkDir, fmt.Sprintf("resign-%d-%d.apk.tmp", rel.ID, time.Now().UnixNano()))
	newSha, newSize, newChk, err := ResignAPKFile(oldPath, tmpDst, mat)
	if err != nil {
		_ = os.Remove(tmpDst)
		return nil, fmt.Errorf("重签名 APK 失败: %w", err)
	}

	finalName := fmt.Sprintf("%s-v%s-%d-%s.apk", rel.PackageName, rel.VersionName, rel.VersionCode, newSha[:8])
	finalPath := filepath.Join(s.apkDir, sanitizeFileName(finalName))
	if err := atomicReplaceFile(tmpDst, finalPath); err != nil {
		_ = os.Remove(tmpDst)
		return nil, fmt.Errorf("保存重签名 APK 失败: %w", err)
	}

	rel.FilePath = finalPath
	rel.FileSize = newSize
	rel.Sha256 = newSha
	rel.UpstreamSha256 = upstreamSha
	rel.SignatureChecksum = newChk
	rel.SignedByServer = true
	if err := s.db.Model(&rel).Updates(map[string]any{
		"file_path":          finalPath,
		"file_size":          newSize,
		"sha256":             newSha,
		"upstream_sha256":    upstreamSha,
		"signature_checksum": newChk,
		"signed_by_server":   true,
	}).Error; err != nil {
		return nil, err
	}

	// Remove old file if path changed and no other row points to it
	if oldPath != "" && oldPath != finalPath {
		var shared int64
		s.db.Model(&model.ApkRelease{}).Where("file_path = ? AND id <> ?", oldPath, rel.ID).Count(&shared)
		if shared == 0 {
			_ = os.Remove(oldPath)
		}
	}

	// Re-upload to OSS/R2 if previously synced or auto-upload enabled (and no manual external URL override)
	wasSynced := rel.CloudSyncStatus == "synced" || rel.CloudObjectKey != ""
	if strings.TrimSpace(rel.ExternalDownloadURL) == "" && (wasSynced || s.shouldAutoUploadCloud()) {
		if cfg := s.getStorageConfigRaw(); cfg.Enabled {
			if synced, syncErr := s.SyncReleaseToCloud(ctx, rel.ID); syncErr == nil && synced != nil {
				rel = *synced
			} else {
				_ = s.db.First(&rel, rel.ID)
			}
		}
	}

	_ = operator
	s.EnrichRelease(&rel, baseURL)
	return &rel, nil
}

// BatchResignResult summarizes a batch enterprise re-signing operation across mismatched releases.
type BatchResignResult struct {
	Total                     int      `json:"total"`
	Resigned                  int      `json:"resigned"`
	Skipped                   int      `json:"skipped"`
	Failed                    int      `json:"failed"`
	Errors                    []string `json:"errors,omitempty"`
	KeystoreSignatureChecksum string   `json:"keystoreSignatureChecksum"`
}

// BatchResignMismatchedReleases re-signs all mismatched Agent (or optionally third-party) releases.
func (s *Service) BatchResignMismatchedReleases(ctx context.Context, includeThirdParty bool, operator, baseURL string) (*BatchResignResult, error) {
	ksInfo, err := s.EnsureEnterpriseKeystore()
	if err != nil {
		return nil, fmt.Errorf("初始化企业签名密钥失败: %w", err)
	}

	q := s.db.Model(&model.ApkRelease{}).
		Where("signature_checksum IS NULL OR signature_checksum = '' OR signature_checksum <> ?", ksInfo.SignatureChecksum)
	if !includeThirdParty {
		q = q.Where("is_agent_package = ?", true)
	}

	var list []model.ApkRelease
	if err := q.Order("id DESC").Find(&list).Error; err != nil {
		return nil, err
	}

	res := &BatchResignResult{
		Total:                     len(list),
		KeystoreSignatureChecksum: ksInfo.SignatureChecksum,
	}
	for _, rel := range list {
		if _, err := os.Stat(rel.FilePath); err != nil {
			res.Skipped++
			res.Errors = append(res.Errors, fmt.Sprintf("#%d (%s v%s): 本地文件缺失", rel.ID, rel.PackageName, rel.VersionName))
			continue
		}
		if _, rErr := s.ResignRelease(ctx, rel.ID, operator, baseURL); rErr != nil {
			res.Failed++
			res.Errors = append(res.Errors, fmt.Sprintf("#%d (%s v%s): %v", rel.ID, rel.PackageName, rel.VersionName, rErr))
			continue
		}
		res.Resigned++
	}
	return res, nil
}

// UpdateReleaseMetaRequest specifies editable fields on an existing ApkRelease.
type UpdateReleaseMetaRequest struct {
	Channel             *string `json:"channel"`
	ReleaseNotes        *string `json:"releaseNotes"`
	ExternalDownloadURL *string `json:"externalDownloadUrl"`
}

// UpdateReleaseMeta updates channel, releaseNotes, and/or externalDownloadUrl on an ApkRelease.
func (s *Service) UpdateReleaseMeta(releaseID uint, req UpdateReleaseMetaRequest, baseURL string) (*model.ApkRelease, error) {
	var rel model.ApkRelease
	if err := s.db.First(&rel, releaseID).Error; err != nil {
		return nil, errors.New("APK 版本不存在")
	}

	updates := map[string]any{}
	if req.Channel != nil {
		ch := strings.TrimSpace(*req.Channel)
		if ch != "stable" && ch != "beta" {
			return nil, fmt.Errorf("不支持的发布通道: %s（仅支持 stable / beta）", ch)
		}
		if ch != rel.Channel {
			if rel.IsActive {
				// Prevent duplicate active releases in the target channel when moving an active release
				rel.IsActive = false
				updates["is_active"] = false
			}
			rel.Channel = ch
			updates["channel"] = ch
		}
	}
	if req.ReleaseNotes != nil {
		rel.ReleaseNotes = *req.ReleaseNotes
		updates["release_notes"] = *req.ReleaseNotes
	}
	if req.ExternalDownloadURL != nil {
		ext := strings.TrimSpace(*req.ExternalDownloadURL)
		if ext != "" && !isValidHTTPURL(ext) {
			return nil, errors.New("自定义外部下载链接必须以 http:// 或 https:// 开头")
		}
		rel.ExternalDownloadURL = ext
		updates["external_download_url"] = ext
		if ext != "" && rel.CloudSyncStatus != "synced" {
			rel.CloudSyncStatus = "custom_url"
			updates["cloud_sync_status"] = "custom_url"
		} else if ext == "" && rel.CloudSyncStatus == "custom_url" {
			if rel.CloudObjectKey != "" {
				rel.CloudSyncStatus = "synced"
				updates["cloud_sync_status"] = "synced"
			} else {
				rel.CloudSyncStatus = "local"
				updates["cloud_sync_status"] = "local"
			}
		}
	}

	if len(updates) > 0 {
		if err := s.db.Model(&rel).Updates(updates).Error; err != nil {
			return nil, err
		}
	}
	s.EnrichRelease(&rel, baseURL)
	return &rel, nil
}

// CleanupReleasesRequest controls bulk retention cleanup of old inactive APK releases.
type CleanupReleasesRequest struct {
	KeepCount    int    `json:"keepCount"`
	PackageScope string `json:"packageScope"` // all | agent | third_party
	DeleteCloud  bool   `json:"deleteCloud"`
}

// CleanupReleasesResult summarizes purged releases and reclaimed storage.
type CleanupReleasesResult struct {
	DeletedCount      int    `json:"deletedCount"`
	FreedBytes        int64  `json:"freedBytes"`
	DeletedIDs        []uint `json:"deletedIds"`
	CloudDeletedCount int    `json:"cloudDeletedCount"`
}

// CleanupOldReleases retains at least KeepCount newest releases per (packageName, channel) group
// and NEVER deletes any release with isActive=true.
func (s *Service) CleanupOldReleases(ctx context.Context, req CleanupReleasesRequest) (*CleanupReleasesResult, error) {
	keep := req.KeepCount
	if keep < 1 {
		keep = 5
	}
	scope := strings.ToLower(strings.TrimSpace(req.PackageScope))
	if scope == "" {
		scope = "all"
	}

	q := s.db.Model(&model.ApkRelease{})
	switch scope {
	case "agent":
		q = q.Where("is_agent_package = ?", true)
	case "third_party":
		q = q.Where("is_agent_package = ?", false)
	}

	var all []model.ApkRelease
	if err := q.Order("version_code DESC, id DESC").Find(&all).Error; err != nil {
		return nil, err
	}

	groups := make(map[string][]model.ApkRelease)
	for _, r := range all {
		key := r.PackageName + "|" + r.Channel
		groups[key] = append(groups[key], r)
	}

	res := &CleanupReleasesResult{DeletedIDs: []uint{}}
	for _, items := range groups {
		kept := 0
		for _, r := range items {
			// NEVER delete active releases
			if r.IsActive {
				kept++
				continue
			}
			if kept < keep {
				kept++
				continue
			}

			// Delete this stale non-active release
			if err := s.db.Delete(&model.ApkRelease{}, r.ID).Error; err != nil {
				continue
			}
			res.DeletedCount++
			res.DeletedIDs = append(res.DeletedIDs, r.ID)
			res.FreedBytes += r.FileSize

			if r.FilePath != "" {
				var shared int64
				s.db.Model(&model.ApkRelease{}).Where("file_path = ?", r.FilePath).Count(&shared)
				if shared == 0 {
					_ = os.Remove(r.FilePath)
				}
			}
			if req.DeleteCloud && r.CloudObjectKey != "" {
				if err := s.DeleteCloudObject(ctx, r.CloudObjectKey); err == nil {
					res.CloudDeletedCount++
				}
			}
		}
	}
	return res, nil
}

// DeleteRelease deletes an ApkRelease DB record, its unshared local file, and optionally its remote cloud object.
func (s *Service) DeleteRelease(ctx context.Context, releaseID uint) error {
	var rel model.ApkRelease
	if err := s.db.First(&rel, releaseID).Error; err != nil {
		return errors.New("版本不存在")
	}
	if err := s.db.Delete(&model.ApkRelease{}, releaseID).Error; err != nil {
		return err
	}
	if rel.FilePath != "" {
		var shared int64
		s.db.Model(&model.ApkRelease{}).Where("file_path = ?", rel.FilePath).Count(&shared)
		if shared == 0 {
			_ = os.Remove(rel.FilePath)
		}
	}
	storageCfg := s.getStorageConfigRaw()
	if storageCfg.Enabled && storageCfg.DeleteRemoteOnReleaseDelete && rel.CloudObjectKey != "" {
		_ = s.DeleteCloudObject(ctx, rel.CloudObjectKey)
	}
	return nil
}

func isValidHTTPURL(raw string) bool {
	lower := strings.ToLower(strings.TrimSpace(raw))
	return strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://")
}

// PromoteResult summarizes a Beta-to-Stable release promotion.
type PromoteResult struct {
	Release               *model.ApkRelease `json:"release"`
	SourceReleaseID       uint              `json:"sourceReleaseId"`
	TargetChannel         string            `json:"targetChannel"`
	AutoUpgradeCreated    int               `json:"autoUpgradeCreated"`
	AutoUpgradeDispatched int               `json:"autoUpgradeDispatched"`
}

// PromoteRelease promotes a verified beta (or other channel) Agent ApkRelease into targetChannel (default "stable"),
// copying its APK binary to an independent file so deleting either row remains safe, activates it, and
// optionally triggers TriggerAutoUpgradeForRelease.
func (s *Service) PromoteRelease(releaseID uint, targetChannel, operator, baseURL string, triggerAutoUpgrade bool) (*PromoteResult, error) {
	targetChannel = strings.TrimSpace(targetChannel)
	if targetChannel == "" {
		targetChannel = "stable"
	}
	if targetChannel != "stable" && targetChannel != "beta" {
		return nil, fmt.Errorf("不支持的目标通道: %s", targetChannel)
	}

	var src model.ApkRelease
	if err := s.db.First(&src, releaseID).Error; err != nil {
		return nil, errors.New("源 APK 版本不存在")
	}
	if !src.IsAgentPackage {
		return nil, errors.New("仅支持将 Android Agent 版本晋升至目标通道")
	}
	if _, err := os.Stat(src.FilePath); err != nil {
		return nil, errors.New("源 APK 磁盘文件不存在，无法晋升")
	}

	var promoted *model.ApkRelease
	if src.Channel == targetChannel {
		act, err := s.ActivateRelease(src.ID)
		if err != nil {
			return nil, err
		}
		promoted = act
	} else {
		destName := fmt.Sprintf("promoted-%s-%s-v%s-%d-%s.apk", targetChannel, src.PackageName, src.VersionName, src.VersionCode, auth.RandomHex(4))
		destPath := filepath.Join(s.apkDir, sanitizeFileName(destName))
		if err := copyFileAtomic(src.FilePath, destPath); err != nil {
			return nil, fmt.Errorf("复制 APK 文件失败: %w", err)
		}

		notes := fmt.Sprintf("[由 %s 通道 #%d 晋升至 %s]", src.Channel, src.ID, targetChannel)
		if strings.TrimSpace(src.ReleaseNotes) != "" {
			notes = notes + "\n" + src.ReleaseNotes
		}
		if strings.TrimSpace(operator) == "" {
			operator = "admin"
		}
		row := model.ApkRelease{
			PackageName:         src.PackageName,
			VersionCode:         src.VersionCode,
			VersionName:         src.VersionName,
			Channel:             targetChannel,
			Abi:                 src.Abi,
			FileName:            src.FileName,
			FilePath:            destPath,
			FileSize:            src.FileSize,
			Sha256:              src.Sha256,
			UpstreamSha256:      src.UpstreamSha256,
			MinSdk:              src.MinSdk,
			SignatureChecksum:   src.SignatureChecksum,
			SignedByServer:      src.SignedByServer,
			CloudObjectKey:      src.CloudObjectKey,
			CloudSyncStatus:     src.CloudSyncStatus,
			CloudSyncedAt:       src.CloudSyncedAt,
			ExternalDownloadURL: src.ExternalDownloadURL,
			ReleaseNotes:        notes,
			Source:              src.Source,
			SourceURL:           src.SourceURL,
			SourceCommit:        src.SourceCommit,
			SourceBranch:        src.SourceBranch,
			BuildTaskID:         src.BuildTaskID,
			IsActive:            false,
			IsAgentPackage:      true,
			CreatedBy:           operator,
		}
		if err := s.db.Create(&row).Error; err != nil {
			_ = os.Remove(destPath)
			return nil, fmt.Errorf("创建晋升版本记录失败: %w", err)
		}
		act, err := s.ActivateRelease(row.ID)
		if err != nil {
			return nil, err
		}
		promoted = act
	}

	s.EnrichRelease(promoted, baseURL)
	res := &PromoteResult{
		Release:         promoted,
		SourceReleaseID: src.ID,
		TargetChannel:   targetChannel,
	}
	if triggerAutoUpgrade {
		created, dispatched := s.TriggerAutoUpgradeForRelease(promoted, baseURL)
		res.AutoUpgradeCreated = created
		res.AutoUpgradeDispatched = dispatched
	}
	return res, nil
}

func copyFileAtomic(srcPath, destPath string) error {
	if err := os.MkdirAll(filepath.Dir(destPath), 0o755); err != nil {
		return err
	}
	in, err := os.Open(srcPath)
	if err != nil {
		return err
	}
	defer in.Close()

	tmpPath := fmt.Sprintf("%s.%d.tmp", destPath, time.Now().UnixNano())
	out, err := os.Create(tmpPath)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := out.Sync(); err != nil {
		_ = out.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return atomicReplaceFile(tmpPath, destPath)
}

// ActivateRelease marks a release active for its (packageName, channel, abi) tuple without auto-pushing downloads.
func (s *Service) ActivateRelease(releaseID uint) (*model.ApkRelease, error) {
	var rel model.ApkRelease
	if err := s.db.First(&rel, releaseID).Error; err != nil {
		return nil, err
	}
	err := s.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&model.ApkRelease{}).
			Where("package_name = ? AND channel = ? AND abi = ? AND id <> ?", rel.PackageName, rel.Channel, rel.Abi, rel.ID).
			Update("is_active", false).Error; err != nil {
			return err
		}
		rel.IsActive = true
		return tx.Model(&rel).Update("is_active", true).Error
	})
	if err != nil {
		return nil, err
	}
	return &rel, nil
}

// PickActiveRelease selects the active Agent release matching channel and ABI (with universal fallback).
func (s *Service) PickActiveRelease(channel, abi string) (*model.ApkRelease, error) {
	if channel == "" {
		channel = "stable"
	}
	var rel model.ApkRelease
	if abi != "" && abi != "universal" {
		if err := s.db.Where("is_agent_package = ? AND is_active = ? AND channel = ? AND abi = ?", true, true, channel, abi).
			Order("version_code DESC").First(&rel).Error; err == nil {
			return &rel, nil
		}
	}
	if err := s.db.Where("is_agent_package = ? AND is_active = ? AND channel = ? AND abi = ?", true, true, channel, "universal").
		Order("version_code DESC").First(&rel).Error; err == nil {
		return &rel, nil
	}
	if err := s.db.Where("is_agent_package = ? AND is_active = ? AND channel = ?", true, true, channel).
		Order("version_code DESC").First(&rel).Error; err == nil {
		return &rel, nil
	}
	return nil, gorm.ErrRecordNotFound
}

// PushUpgradeRequest defines parameters for pushing an APK release to target devices.
type PushUpgradeRequest struct {
	ReleaseID    uint   `json:"releaseId"`
	DeviceIDs    []uint `json:"deviceIds"`
	GroupID      uint   `json:"groupId"`
	InstallMode  string `json:"installMode"` // confirm | silent
	AllowMetered bool   `json:"allowMetered"`
	DryRun       bool   `json:"dryRun"`
}

// PushUpgradeResult returns dry-run preview or created/dispatched tasks.
type PushUpgradeResult struct {
	Release       model.ApkRelease `json:"release"`
	TargetCount   int              `json:"targetCount"`
	SkippedCount  int              `json:"skippedCount"`
	DispatchedNow int              `json:"dispatchedNow"`
	Tasks         []model.OtaTask  `json:"tasks,omitempty"`
	Preview       []map[string]any `json:"preview,omitempty"`
}

// PushUpgrade enqueues OTA tasks for matching devices (scoped by caller's RBAC DataScope) and
// immediately pushes install_apk commands to currently online devices via Smux Control RPC.
func (s *Service) PushUpgrade(req PushUpgradeRequest, scope auth.DataScope, operator, baseURL string) (*PushUpgradeResult, error) {
	var rel model.ApkRelease
	if err := s.db.First(&rel, req.ReleaseID).Error; err != nil {
		return nil, errors.New("APK 版本不存在")
	}
	if req.InstallMode != "silent" {
		req.InstallMode = "confirm"
	}

	q := s.db.Model(&model.Device{}).Where("status >= 0")
	q = auth.ApplyDeviceScope(q, scope, "group_id")
	if len(req.DeviceIDs) > 0 {
		q = q.Where("id IN ?", req.DeviceIDs)
	} else if req.GroupID > 0 {
		q = q.Where("group_id = ?", req.GroupID)
	}

	var devices []model.Device
	if err := q.Find(&devices).Error; err != nil {
		return nil, err
	}

	s.EnrichRelease(&rel, baseURL)
	res := &PushUpgradeResult{Release: rel}
	for _, dev := range devices {
		skipReason := ""
		if rel.IsAgentPackage && dev.AgentVersionCode >= rel.VersionCode {
			skipReason = fmt.Sprintf("已是最新版本 (%d >= %d)", dev.AgentVersionCode, rel.VersionCode)
		}
		if req.DryRun {
			res.Preview = append(res.Preview, map[string]any{
				"deviceId":           dev.ID,
				"deviceName":         dev.Name,
				"currentVersionCode": dev.AgentVersionCode,
				"currentVersionName": dev.AgentVersionName,
				"isOnline":           s.hub.IsOnline(dev.DeviceUUID),
				"willPush":           skipReason == "",
				"skipReason":         skipReason,
			})
			if skipReason == "" {
				res.TargetCount++
			} else {
				res.SkippedCount++
			}
			continue
		}

		if skipReason != "" {
			res.SkippedCount++
			continue
		}

		cmdID := "ota-" + auth.RandomHex(8)
		task := model.OtaTask{
			DeviceID:          dev.ID,
			ReleaseID:         rel.ID,
			PackageName:       rel.PackageName,
			TargetVersionCode: rel.VersionCode,
			TargetVersionName: rel.VersionName,
			IsAgentUpgrade:    rel.IsAgentPackage,
			InstallMode:       req.InstallMode,
			AllowMetered:      req.AllowMetered,
			InstallApproved:   req.InstallMode == "silent",
			Phase:             "PENDING",
			Status:            0,
			CommandID:         cmdID,
			CreatedBy:         operator,
		}
		if err := s.db.Create(&task).Error; err != nil {
			continue
		}
		res.TargetCount++

		if s.dispatchTaskIfOnline(&dev, &rel, &task, baseURL) {
			res.DispatchedNow++
		}
		task.DeviceName = dev.Name
		task.DeviceUUID = dev.DeviceUUID
		res.Tasks = append(res.Tasks, task)
	}
	return res, nil
}

// ApproveInstall marks downloaded/pending tasks as approved and immediately notifies online devices
// to install from local verified cache with zero re-download.
func (s *Service) ApproveInstall(taskIDs []uint, scope auth.DataScope, baseURL string) (int, int, error) {
	if len(taskIDs) == 0 {
		return 0, 0, errors.New("未选择任务")
	}
	var tasks []model.OtaTask
	if err := s.db.Where("id IN ?", taskIDs).Find(&tasks).Error; err != nil {
		return 0, 0, err
	}
	approvedCount := 0
	pushedNow := 0
	for i := range tasks {
		t := &tasks[i]
		dev, ok := auth.CanAccessDevice(s.db, scope, t.DeviceID)
		if !ok {
			continue
		}
		var rel model.ApkRelease
		if err := s.db.First(&rel, t.ReleaseID).Error; err != nil {
			continue
		}
		t.InstallApproved = true
		t.Status = 0
		if t.CommandID == "" {
			t.CommandID = "ota-approve-" + auth.RandomHex(8)
		}
		_ = s.db.Model(t).Updates(map[string]any{
			"install_approved": true,
			"status":           0,
			"command_id":       t.CommandID,
		}).Error
		approvedCount++
		if s.dispatchTaskIfOnline(dev, &rel, t, baseURL) {
			pushedNow++
		}
	}
	return approvedCount, pushedNow, nil
}

func (s *Service) buildInstallApkPayload(rel *model.ApkRelease, task *model.OtaTask, baseURL string) map[string]any {
	urls := s.ResolveReleaseDownloadURLs(rel, baseURL)
	return map[string]any{
		"taskId":              task.ID,
		"releaseId":           rel.ID,
		"packageName":         rel.PackageName,
		"versionCode":         rel.VersionCode,
		"versionName":         rel.VersionName,
		"sha256":              rel.Sha256,
		"fileSize":            rel.FileSize,
		"downloadUrl":         urls.PrimaryURL,
		"fallbackDownloadUrl": urls.FallbackURL,
		"localDownloadUrl":    urls.LocalURL,
		"isAgentUpgrade":      task.IsAgentUpgrade,
		"installMode":         task.InstallMode,
		"allowMetered":        task.AllowMetered,
		"approved":            task.InstallApproved,
	}
}

func (s *Service) dispatchTaskIfOnline(dev *model.Device, rel *model.ApkRelease, task *model.OtaTask, baseURL string) bool {
	if s.hub == nil || !s.hub.IsOnline(dev.DeviceUUID) {
		return false
	}
	payload := s.buildInstallApkPayload(rel, task, baseURL)
	err := s.hub.SendRPC(dev.DeviceUUID, tunnel.MsgCommand, task.CommandID, map[string]any{
		"commandId":   task.CommandID,
		"commandType": "install_apk",
		"payload":     payload,
	})
	if err != nil {
		return false
	}
	now := time.Now().UTC()
	task.DispatchedAt = &now
	task.Status = 1
	_ = s.db.Model(task).Updates(map[string]any{
		"dispatched_at": now,
		"status":        1,
	}).Error
	return true
}

// PendingCommandsForDevice returns install_apk command payloads for any undispatched OTA tasks for deviceID.
func (s *Service) PendingCommandsForDevice(deviceID uint, baseURL string) []map[string]any {
	var tasks []model.OtaTask
	s.db.Where("device_id = ? AND status = 0", deviceID).Order("id ASC").Limit(5).Find(&tasks)
	if len(tasks) == 0 {
		return nil
	}
	out := make([]map[string]any, 0, len(tasks))
	now := time.Now().UTC()
	for i := range tasks {
		t := &tasks[i]
		var rel model.ApkRelease
		if err := s.db.First(&rel, t.ReleaseID).Error; err != nil {
			continue
		}
		out = append(out, map[string]any{
			"commandId":   t.CommandID,
			"commandType": "install_apk",
			"payload":     s.buildInstallApkPayload(&rel, t, baseURL),
		})
		_ = s.db.Model(&model.OtaTask{}).Where("id = ?", t.ID).Updates(map[string]any{
			"status":        1,
			"dispatched_at": now,
		}).Error
	}
	return out
}

// ReconcilePhaseFromHeartbeat updates OtaTask state based on Agent's pendingApk heartbeat report.
func (s *Service) ReconcilePhaseFromHeartbeat(deviceID uint, taskID uint, phase string, progress int, errMsg string, reportedVersionCode int) {
	if taskID > 0 {
		var task model.OtaTask
		if err := s.db.Where("id = ? AND device_id = ?", taskID, deviceID).First(&task).Error; err == nil {
			updates := map[string]any{
				"phase":    strings.ToUpper(phase),
				"progress": progress,
			}
			if errMsg != "" {
				updates["error_message"] = errMsg
			}
			now := time.Now().UTC()
			switch strings.ToUpper(phase) {
			case "INSTALLED":
				updates["status"] = 2
				updates["progress"] = 100
				updates["completed_at"] = now
			case "FAILED":
				updates["status"] = 3
				updates["completed_at"] = now
			default:
				updates["status"] = 1
			}
			_ = s.db.Model(&task).Updates(updates).Error

			// 3-strike consecutive failure circuit breaker -> switch device to "manual" channel
			if strings.EqualFold(phase, "FAILED") && task.IsAgentUpgrade {
				cfg := s.getAutomationConfigRaw()
				if s.consecutiveFailedCount(deviceID, task.TargetVersionCode) >= cfg.MaxConsecutiveFailures {
					s.tripManualCircuitBreaker(deviceID, task.TargetVersionCode, errMsg)
				}
			}
		}
	}

	// Auto-complete any active Agent upgrade task if the phone now reports >= targetVersionCode
	if reportedVersionCode > 0 {
		now := time.Now().UTC()
		_ = s.db.Model(&model.OtaTask{}).
			Where("device_id = ? AND is_agent_upgrade = ? AND status IN (0, 1) AND target_version_code <= ?", deviceID, true, reportedVersionCode).
			Updates(map[string]any{
				"phase":        "INSTALLED",
				"status":       2,
				"progress":     100,
				"completed_at": now,
			}).Error
	}
}
