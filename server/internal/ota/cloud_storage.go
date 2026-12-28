package ota

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/phonemanager/phonemanager-server/internal/auth"
	"github.com/phonemanager/phonemanager-server/internal/model"
	"gorm.io/gorm/clause"
)

const (
	settingKeyOtaStorage = "ota.storage.config"
	emptyPayloadSHA256   = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"
)

// OtaStorageConfig persists S3-compatible object storage acceleration settings (Cloudflare R2,
// Aliyun OSS, Tencent COS, MinIO / AWS S3) in system_settings under key "ota.storage.config".
type OtaStorageConfig struct {
	Enabled                     bool       `json:"enabled"`
	Provider                    string     `json:"provider"` // r2 | oss | cos | s3
	Endpoint                    string     `json:"endpoint"`
	Region                      string     `json:"region"`
	Bucket                      string     `json:"bucket"`
	AccessKeyID                 string     `json:"accessKeyId"`
	SecretAccessKey             string     `json:"secretAccessKey,omitempty"`
	HasSecretAccessKey          bool       `json:"hasSecretAccessKey"`
	ClearSecretKey              bool       `json:"clearSecretKey,omitempty"`
	KeyPrefix                   string     `json:"keyPrefix"`
	ForcePathStyle              bool       `json:"forcePathStyle"`
	AccessMode                  string     `json:"accessMode"` // public_cdn | presigned
	PublicBaseURL               string     `json:"publicBaseUrl"`
	PresignExpireSeconds        int        `json:"presignExpireSeconds"`
	AutoUploadOnImport          bool       `json:"autoUploadOnImport"`
	DeleteRemoteOnReleaseDelete bool       `json:"deleteRemoteOnReleaseDelete"`
	LastTestAt                  *time.Time `json:"lastTestAt,omitempty"`
	LastTestStatus              string     `json:"lastTestStatus"` // "" | ok | error
	LastTestMessage             string     `json:"lastTestMessage"`
}

// StorageTestResult summarizes a live PUT + HEAD + DELETE connectivity probe against S3/R2/OSS.
type StorageTestResult struct {
	OK         bool      `json:"ok"`
	Success    bool      `json:"success"`
	LatencyMs  int64     `json:"latencyMs"`
	ProbeKey   string    `json:"probeKey"`
	PreviewURL string    `json:"previewUrl,omitempty"`
	Message    string    `json:"message"`
	TestedAt   time.Time `json:"testedAt"`
}

// ResolvedDownloadURLs carries cloud-primary and local-fallback URLs for an ApkRelease.
type ResolvedDownloadURLs struct {
	PrimaryURL     string `json:"primaryUrl"`
	FallbackURL    string `json:"fallbackUrl"`
	LocalURL       string `json:"localUrl"`
	CloudURL       string `json:"cloudUrl"`
	IsCloudPrimary bool   `json:"isCloudPrimary"`
}

// DefaultOtaStorageConfig returns safe disabled defaults ready for R2/OSS/COS/S3 setup.
func DefaultOtaStorageConfig() OtaStorageConfig {
	return OtaStorageConfig{
		Enabled:                     false,
		Provider:                    "r2",
		Region:                      "auto",
		KeyPrefix:                   "phonemanager/apks",
		ForcePathStyle:              true,
		AccessMode:                  "public_cdn",
		PresignExpireSeconds:        3600,
		AutoUploadOnImport:          true,
		DeleteRemoteOnReleaseDelete: false,
	}
}

func normalizeOtaStorageConfig(cfg *OtaStorageConfig) {
	p := strings.ToLower(strings.TrimSpace(cfg.Provider))
	switch p {
	case "r2", "oss", "cos", "s3":
		cfg.Provider = p
	default:
		cfg.Provider = "r2"
	}
	cfg.Endpoint = strings.TrimRight(strings.TrimSpace(cfg.Endpoint), "/")
	cfg.Region = strings.TrimSpace(cfg.Region)
	if cfg.Region == "" {
		if cfg.Provider == "r2" {
			cfg.Region = "auto"
		} else {
			cfg.Region = "us-east-1"
		}
	}
	cfg.Bucket = strings.TrimSpace(cfg.Bucket)
	cfg.AccessKeyID = strings.TrimSpace(cfg.AccessKeyID)
	cfg.KeyPrefix = strings.Trim(strings.TrimSpace(cfg.KeyPrefix), "/")
	if cfg.KeyPrefix == "" {
		cfg.KeyPrefix = "phonemanager/apks"
	}
	if cfg.AccessMode != "public_cdn" && cfg.AccessMode != "presigned" {
		cfg.AccessMode = "public_cdn"
	}
	cfg.PublicBaseURL = strings.TrimRight(strings.TrimSpace(cfg.PublicBaseURL), "/")
	if cfg.PresignExpireSeconds < 60 {
		cfg.PresignExpireSeconds = 3600
	}
	if cfg.PresignExpireSeconds > 604800 {
		cfg.PresignExpireSeconds = 604800 // AWS SigV4 max 7 days
	}
	cfg.HasSecretAccessKey = strings.TrimSpace(cfg.SecretAccessKey) != ""
	cfg.ClearSecretKey = false
}

func (s *Service) getStorageConfigRaw() OtaStorageConfig {
	cfg := DefaultOtaStorageConfig()
	if s.db != nil {
		var setting model.SystemSetting
		if err := s.db.Where(model.SystemSetting{Key: settingKeyOtaStorage}).First(&setting).Error; err == nil && setting.Value != "" {
			_ = json.Unmarshal([]byte(setting.Value), &cfg)
		}
	}
	normalizeOtaStorageConfig(&cfg)
	return cfg
}

// GetStorageConfig returns OtaStorageConfig with SecretAccessKey masked for API responses.
func (s *Service) GetStorageConfig() OtaStorageConfig {
	cfg := s.getStorageConfigRaw()
	cfg.HasSecretAccessKey = strings.TrimSpace(cfg.SecretAccessKey) != ""
	cfg.SecretAccessKey = ""
	return cfg
}

// SaveStorageConfig validates and persists OtaStorageConfig, preserving SecretAccessKey when omitted.
func (s *Service) SaveStorageConfig(incoming OtaStorageConfig) (OtaStorageConfig, error) {
	existing := s.getStorageConfigRaw()

	if incoming.ClearSecretKey {
		incoming.SecretAccessKey = ""
	} else if strings.TrimSpace(incoming.SecretAccessKey) == "" || incoming.SecretAccessKey == "********" {
		incoming.SecretAccessKey = existing.SecretAccessKey
	} else {
		incoming.SecretAccessKey = strings.TrimSpace(incoming.SecretAccessKey)
	}
	incoming.ClearSecretKey = false
	normalizeOtaStorageConfig(&incoming)

	if incoming.Enabled {
		if err := validateStorageConfigReady(&incoming); err != nil {
			return s.GetStorageConfig(), err
		}
	}

	// Preserve last test telemetry
	incoming.LastTestAt = existing.LastTestAt
	incoming.LastTestStatus = existing.LastTestStatus
	incoming.LastTestMessage = existing.LastTestMessage

	if err := s.persistStorageConfig(incoming); err != nil {
		return s.GetStorageConfig(), err
	}
	return s.GetStorageConfig(), nil
}

func (s *Service) persistStorageConfig(cfg OtaStorageConfig) error {
	cfg.HasSecretAccessKey = strings.TrimSpace(cfg.SecretAccessKey) != ""
	cfg.ClearSecretKey = false
	raw, err := json.Marshal(cfg)
	if err != nil {
		return err
	}
	setting := model.SystemSetting{
		Key:         settingKeyOtaStorage,
		Value:       string(raw),
		Description: "OTA 云存储加速分发配置（S3 / Cloudflare R2 / 阿里云 OSS / 腾讯云 COS）",
		UpdatedAt:   time.Now().UTC(),
	}
	return s.db.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "key"}},
		DoUpdates: clause.AssignmentColumns([]string{"value", "description", "updated_at"}),
	}).Create(&setting).Error
}

func (s *Service) updateStorageTestStatus(status, msg string) {
	cfg := s.getStorageConfigRaw()
	now := time.Now().UTC()
	cfg.LastTestAt = &now
	cfg.LastTestStatus = status
	cfg.LastTestMessage = msg
	_ = s.persistStorageConfig(cfg)
}

func validateStorageConfigReady(cfg *OtaStorageConfig) error {
	if strings.TrimSpace(cfg.Endpoint) == "" {
		return errors.New("请填写对象存储 Endpoint 地址")
	}
	if strings.TrimSpace(cfg.Bucket) == "" {
		return errors.New("请填写存储桶名称 (Bucket)")
	}
	if strings.TrimSpace(cfg.AccessKeyID) == "" || strings.TrimSpace(cfg.SecretAccessKey) == "" {
		return errors.New("请填写 AccessKeyId 与 SecretAccessKey")
	}
	if cfg.AccessMode == "public_cdn" && strings.TrimSpace(cfg.PublicBaseURL) == "" {
		return errors.New("公网 CDN 模式需填写公网访问基础域名 (publicBaseUrl)")
	}
	return nil
}

// TestStorageConnection performs a real end-to-end PUT + HEAD + DELETE probe against the S3-compatible endpoint.
// When overrideCfg is nil or omits SecretAccessKey, persisted settings are used seamlessly.
func (s *Service) TestStorageConnection(ctx context.Context, overrideCfg *OtaStorageConfig) (*StorageTestResult, error) {
	saved := s.getStorageConfigRaw()
	cfg := saved
	if overrideCfg != nil {
		cfg = *overrideCfg
		if !cfg.ClearSecretKey && (strings.TrimSpace(cfg.SecretAccessKey) == "" || cfg.SecretAccessKey == "********") {
			cfg.SecretAccessKey = saved.SecretAccessKey
		}
		if strings.TrimSpace(cfg.Endpoint) == "" && strings.TrimSpace(cfg.Bucket) == "" && strings.TrimSpace(cfg.AccessKeyID) == "" {
			cfg = saved
		}
	}
	normalizeOtaStorageConfig(&cfg)

	if err := validateStorageConfigReady(&cfg); err != nil {
		return nil, err
	}

	probeKey := buildObjectKey(cfg.KeyPrefix, fmt.Sprintf(".pm-probe-%s.txt", auth.RandomHex(6)))
	probeBody := []byte("PhoneManager v2 S3 SigV4 connectivity probe " + time.Now().UTC().Format(time.RFC3339))
	probeSum := sha256.Sum256(probeBody)
	probeSHA := hex.EncodeToString(probeSum[:])

	start := time.Now()
	client := &http.Client{Timeout: 30 * time.Second}

	// 1. PUT probe object
	if err := s3PutObject(ctx, client, &cfg, probeKey, bytes.NewReader(probeBody), int64(len(probeBody)), probeSHA, "text/plain; charset=utf-8"); err != nil {
		msg := "PUT 探针对象失败: " + err.Error()
		s.updateStorageTestStatus("error", msg)
		return &StorageTestResult{OK: false, LatencyMs: time.Since(start).Milliseconds(), ProbeKey: probeKey, Message: msg, TestedAt: time.Now().UTC()}, err
	}

	// 2. HEAD probe object
	if err := s3HeadObject(ctx, client, &cfg, probeKey); err != nil {
		_ = s3DeleteObject(ctx, client, &cfg, probeKey)
		msg := "HEAD 校验探针对象失败: " + err.Error()
		s.updateStorageTestStatus("error", msg)
		return &StorageTestResult{OK: false, LatencyMs: time.Since(start).Milliseconds(), ProbeKey: probeKey, Message: msg, TestedAt: time.Now().UTC()}, err
	}

	// Build preview download URL before deleting probe
	previewURL := buildCloudDownloadURL(&cfg, probeKey, time.Now().UTC())

	// 3. DELETE probe object
	if err := s3DeleteObject(ctx, client, &cfg, probeKey); err != nil {
		msg := "PUT/HEAD 成功，但清理探针对象 DELETE 失败: " + err.Error()
		s.updateStorageTestStatus("error", msg)
		return &StorageTestResult{OK: false, LatencyMs: time.Since(start).Milliseconds(), ProbeKey: probeKey, PreviewURL: previewURL, Message: msg, TestedAt: time.Now().UTC()}, err
	}

	latency := time.Since(start).Milliseconds()
	now := time.Now().UTC()
	msg := fmt.Sprintf("连通性验证通过（PUT + HEAD + DELETE 全链路成功，耗时 %d ms）", latency)
	s.updateStorageTestStatus("ok", msg)
	return &StorageTestResult{
		OK:         true,
		Success:    true,
		LatencyMs:  latency,
		ProbeKey:   probeKey,
		PreviewURL: previewURL,
		Message:    msg,
		TestedAt:   now,
	}, nil
}

// SyncReleaseToCloud streams a local ApkRelease binary to the configured S3/R2/OSS bucket
// and updates CloudObjectKey / CloudSyncStatus / CloudSyncedAt.
func (s *Service) SyncReleaseToCloud(ctx context.Context, releaseID uint) (*model.ApkRelease, error) {
	cfg := s.getStorageConfigRaw()
	if !cfg.Enabled {
		return nil, errors.New("云存储加速尚未启用，请先配置并启用 OSS / R2")
	}
	if err := validateStorageConfigReady(&cfg); err != nil {
		return nil, err
	}

	var rel model.ApkRelease
	if err := s.db.First(&rel, releaseID).Error; err != nil {
		return nil, errors.New("APK 版本不存在")
	}
	fi, err := os.Stat(rel.FilePath)
	if err != nil || fi.IsDir() {
		return nil, errors.New("本地 APK 磁盘文件不存在，无法同步至云存储")
	}

	// Mark uploading
	_ = s.db.Model(&rel).Updates(map[string]any{
		"cloud_sync_status": "uploading",
		"cloud_sync_error":  "",
	}).Error

	shaHex := strings.ToLower(strings.TrimSpace(rel.Sha256))
	if len(shaHex) != 64 {
		computed, cErr := computeFileSHA256(rel.FilePath)
		if cErr != nil {
			s.markCloudSyncFailed(&rel, "计算本地 APK SHA-256 失败: "+cErr.Error())
			return nil, cErr
		}
		shaHex = computed
	}

	baseName := sanitizeFileName(rel.FileName)
	if !strings.HasSuffix(strings.ToLower(baseName), ".apk") {
		baseName = fmt.Sprintf("%s-v%s-%d.apk", rel.PackageName, rel.VersionName, rel.VersionCode)
	}
	objName := fmt.Sprintf("%s/%d-%s-%s", rel.PackageName, rel.VersionCode, shaHex[:8], baseName)
	objKey := buildObjectKey(cfg.KeyPrefix, objName)

	f, err := os.Open(rel.FilePath)
	if err != nil {
		s.markCloudSyncFailed(&rel, "打开本地 APK 文件失败: "+err.Error())
		return nil, err
	}
	defer f.Close()

	client := &http.Client{Timeout: 5 * time.Minute}
	if err := s3PutObject(ctx, client, &cfg, objKey, f, fi.Size(), shaHex, "application/vnd.android.package-archive"); err != nil {
		s.markCloudSyncFailed(&rel, err.Error())
		return nil, fmt.Errorf("上传至云存储失败: %w", err)
	}

	now := time.Now().UTC()
	rel.CloudObjectKey = objKey
	rel.CloudSyncStatus = "synced"
	rel.CloudSyncError = ""
	rel.CloudSyncedAt = &now
	rel.Sha256 = shaHex
	rel.FileSize = fi.Size()

	_ = s.db.Model(&rel).Updates(map[string]any{
		"cloud_object_key":  objKey,
		"cloud_sync_status": "synced",
		"cloud_sync_error":  "",
		"cloud_synced_at":   now,
		"sha256":            shaHex,
		"file_size":         fi.Size(),
	}).Error

	return &rel, nil
}

func (s *Service) markCloudSyncFailed(rel *model.ApkRelease, errMsg string) {
	if len(errMsg) > 480 {
		errMsg = errMsg[:480]
	}
	rel.CloudSyncStatus = "failed"
	rel.CloudSyncError = errMsg
	_ = s.db.Model(rel).Updates(map[string]any{
		"cloud_sync_status": "failed",
		"cloud_sync_error":  errMsg,
	}).Error
}

// DeleteCloudObject removes an object key from the configured S3/R2/OSS bucket.
func (s *Service) DeleteCloudObject(ctx context.Context, objectKey string) error {
	objectKey = strings.TrimLeft(strings.TrimSpace(objectKey), "/")
	if objectKey == "" {
		return nil
	}
	cfg := s.getStorageConfigRaw()
	if !cfg.Enabled {
		return nil
	}
	if err := validateStorageConfigReady(&cfg); err != nil {
		return err
	}
	client := &http.Client{Timeout: 30 * time.Second}
	return s3DeleteObject(ctx, client, &cfg, objectKey)
}

// ResolveReleaseDownloadURLs returns cloud/external primary URL + local fallback URL for a release.
func (s *Service) ResolveReleaseDownloadURLs(rel *model.ApkRelease, localBaseURL string) ResolvedDownloadURLs {
	if rel == nil {
		return ResolvedDownloadURLs{}
	}
	base := strings.TrimRight(strings.TrimSpace(localBaseURL), "/")
	if base == "" {
		base = s.getExternalURL()
	}
	localURL := fmt.Sprintf("/api/v1/agent/apk-download/%d", rel.ID)
	if base != "" {
		localURL = base + localURL
	}

	cloudURL := ""
	if ext := strings.TrimSpace(rel.ExternalDownloadURL); ext != "" {
		cloudURL = ext
	} else if rel.CloudSyncStatus == "synced" && strings.TrimSpace(rel.CloudObjectKey) != "" {
		cfg := s.getStorageConfigRaw()
		if cfg.Enabled {
			cloudURL = buildCloudDownloadURL(&cfg, rel.CloudObjectKey, time.Now().UTC())
		}
	}

	if cloudURL != "" {
		return ResolvedDownloadURLs{
			PrimaryURL:     cloudURL,
			FallbackURL:    localURL,
			LocalURL:       localURL,
			CloudURL:       cloudURL,
			IsCloudPrimary: true,
		}
	}
	return ResolvedDownloadURLs{
		PrimaryURL:     localURL,
		FallbackURL:    "",
		LocalURL:       localURL,
		CloudURL:       "",
		IsCloudPrimary: false,
	}
}

// shouldAutoUploadCloud reports whether newly imported/resigned releases should be pushed to cloud storage.
func (s *Service) shouldAutoUploadCloud() bool {
	cfg := s.getStorageConfigRaw()
	return cfg.Enabled && cfg.AutoUploadOnImport && validateStorageConfigReady(&cfg) == nil
}

// IsCloudStorageEnabled reports whether S3/R2/OSS cloud storage is enabled and validly configured.
func (s *Service) IsCloudStorageEnabled() bool {
	cfg := s.getStorageConfigRaw()
	return cfg.Enabled && validateStorageConfigReady(&cfg) == nil
}

// ShouldAutoUploadMedia reports whether uploaded media (e.g. screen recordings) should be auto-synced to cloud storage.
func (s *Service) ShouldAutoUploadMedia() bool {
	return s.shouldAutoUploadCloud()
}

// ShouldDeleteRemoteCloudObject reports whether deleting a local archive should also delete its remote cloud object.
func (s *Service) ShouldDeleteRemoteCloudObject() bool {
	cfg := s.getStorageConfigRaw()
	return cfg.Enabled && cfg.DeleteRemoteOnReleaseDelete && validateStorageConfigReady(&cfg) == nil
}

// UploadMediaFileToCloud uploads an arbitrary local media file (such as an MP4 screen recording)
// using the configured pure-Go AWS SigV4 S3/R2/OSS client to <keyPrefix>/<subFolder>/<fileName>.
func (s *Service) UploadMediaFileToCloud(ctx context.Context, localPath, subFolder, fileName, shaHex, contentType string) (string, error) {
	cfg := s.getStorageConfigRaw()
	if !cfg.Enabled {
		return "", errors.New("云存储加速尚未启用，请先配置并启用 OSS / R2")
	}
	if err := validateStorageConfigReady(&cfg); err != nil {
		return "", err
	}
	fi, err := os.Stat(localPath)
	if err != nil || fi.IsDir() {
		return "", errors.New("本地媒体文件不存在，无法同步至云存储")
	}

	shaHex = strings.ToLower(strings.TrimSpace(shaHex))
	if len(shaHex) != 64 {
		computed, cErr := computeFileSHA256(localPath)
		if cErr != nil {
			return "", fmt.Errorf("计算媒体文件 SHA-256 失败: %w", cErr)
		}
		shaHex = computed
	}

	cleanSub := strings.Trim(path.Clean("/"+strings.ReplaceAll(strings.TrimSpace(subFolder), "\\", "/")), "/")
	if cleanSub == "." {
		cleanSub = ""
	}
	cleanName := sanitizeFileName(fileName)
	if cleanName == "" {
		cleanName = "media.bin"
	}
	relKey := cleanName
	if cleanSub != "" {
		relKey = cleanSub + "/" + cleanName
	}
	objKey := buildObjectKey(cfg.KeyPrefix, relKey)

	f, err := os.Open(localPath)
	if err != nil {
		return "", fmt.Errorf("打开本地媒体文件失败: %w", err)
	}
	defer f.Close()

	if strings.TrimSpace(contentType) == "" {
		contentType = "application/octet-stream"
	}
	client := &http.Client{Timeout: 5 * time.Minute}
	if err := s3PutObject(ctx, client, &cfg, objKey, f, fi.Size(), shaHex, contentType); err != nil {
		return "", fmt.Errorf("上传媒体文件至云存储失败: %w", err)
	}
	return objKey, nil
}

// ResolveCloudObjectURL resolves a public CDN or SigV4 presigned GET URL for an arbitrary cloud object key.
func (s *Service) ResolveCloudObjectURL(objectKey string) string {
	objectKey = strings.TrimLeft(strings.TrimSpace(objectKey), "/")
	if objectKey == "" {
		return ""
	}
	cfg := s.getStorageConfigRaw()
	if !cfg.Enabled || validateStorageConfigReady(&cfg) != nil {
		return ""
	}
	return buildCloudDownloadURL(&cfg, objectKey, time.Now().UTC())
}

// ======================== Pure-Go AWS SigV4 Implementation ========================

func buildObjectKey(prefix, relKey string) string {
	p := strings.Trim(strings.TrimSpace(prefix), "/")
	k := strings.TrimLeft(strings.TrimSpace(relKey), "/")
	if p == "" {
		return k
	}
	return p + "/" + k
}

func buildCloudDownloadURL(cfg *OtaStorageConfig, objectKey string, now time.Time) string {
	objectKey = strings.TrimLeft(strings.TrimSpace(objectKey), "/")
	if objectKey == "" {
		return ""
	}
	if cfg.AccessMode == "public_cdn" && strings.TrimSpace(cfg.PublicBaseURL) != "" {
		return strings.TrimRight(cfg.PublicBaseURL, "/") + "/" + s3EncodePath(objectKey)
	}
	u, err := PresignS3GetURL(cfg, objectKey, time.Duration(cfg.PresignExpireSeconds)*time.Second, now)
	if err != nil {
		return ""
	}
	return u
}

func resolveS3Target(cfg *OtaStorageConfig, objectKey string) (scheme, host, canonicalURI string, err error) {
	ep := strings.TrimSpace(cfg.Endpoint)
	if ep == "" {
		return "", "", "", errors.New("empty S3 endpoint")
	}
	if !strings.Contains(ep, "://") {
		ep = "https://" + ep
	}
	u, err := url.Parse(ep)
	if err != nil || u.Host == "" {
		return "", "", "", fmt.Errorf("无效的 Endpoint URL: %q", cfg.Endpoint)
	}

	bucket := strings.Trim(strings.TrimSpace(cfg.Bucket), "/")
	key := strings.TrimLeft(strings.TrimSpace(objectKey), "/")
	basePath := strings.TrimRight(u.Path, "/")

	if cfg.ForcePathStyle {
		host = u.Host
		canonicalURI = basePath + "/" + s3EncodeSegment(bucket) + "/" + s3EncodePath(key)
	} else {
		// Virtual-Hosted-Style: <bucket>.<endpointHost>/<key>
		if strings.HasPrefix(strings.ToLower(u.Host), strings.ToLower(bucket)+".") {
			host = u.Host
		} else {
			host = bucket + "." + u.Host
		}
		canonicalURI = basePath + "/" + s3EncodePath(key)
	}
	if !strings.HasPrefix(canonicalURI, "/") {
		canonicalURI = "/" + canonicalURI
	}
	return u.Scheme, host, canonicalURI, nil
}

// PresignS3GetURL creates a SigV4 query-string presigned GET URL for private S3/R2/OSS/COS buckets.
func PresignS3GetURL(cfg *OtaStorageConfig, objectKey string, expires time.Duration, now time.Time) (string, error) {
	scheme, host, canonicalURI, err := resolveS3Target(cfg, objectKey)
	if err != nil {
		return "", err
	}
	expSec := int(expires.Seconds())
	if expSec < 60 {
		expSec = 3600
	}
	if expSec > 604800 {
		expSec = 604800
	}

	now = now.UTC()
	amzDate := now.Format("20060102T150405Z")
	dateStamp := now.Format("20060102")
	region := cfg.Region
	if region == "" {
		region = "us-east-1"
	}
	scope := fmt.Sprintf("%s/%s/s3/aws4_request", dateStamp, region)

	params := []struct{ k, v string }{
		{"X-Amz-Algorithm", "AWS4-HMAC-SHA256"},
		{"X-Amz-Credential", cfg.AccessKeyID + "/" + scope},
		{"X-Amz-Date", amzDate},
		{"X-Amz-Expires", strconv.Itoa(expSec)},
		{"X-Amz-SignedHeaders", "host"},
	}
	sort.Slice(params, func(i, j int) bool { return params[i].k < params[j].k })

	var qParts []string
	for _, p := range params {
		qParts = append(qParts, awsURIEncode(p.k)+"="+awsURIEncode(p.v))
	}
	canonicalQuery := strings.Join(qParts, "&")
	canonicalHeaders := "host:" + host + "\n"
	signedHeaders := "host"

	canonicalReq := strings.Join([]string{
		http.MethodGet,
		canonicalURI,
		canonicalQuery,
		canonicalHeaders,
		signedHeaders,
		"UNSIGNED-PAYLOAD",
	}, "\n")

	crSum := sha256.Sum256([]byte(canonicalReq))
	stringToSign := strings.Join([]string{
		"AWS4-HMAC-SHA256",
		amzDate,
		scope,
		hex.EncodeToString(crSum[:]),
	}, "\n")

	sig := signAWSV4(cfg.SecretAccessKey, dateStamp, region, "s3", stringToSign)
	return fmt.Sprintf("%s://%s%s?%s&X-Amz-Signature=%s", scheme, host, canonicalURI, canonicalQuery, sig), nil
}

func s3PutObject(ctx context.Context, client *http.Client, cfg *OtaStorageConfig, objectKey string, body io.Reader, contentLen int64, payloadSHA256, contentType string) error {
	req, err := newSignedS3Request(ctx, cfg, http.MethodPut, objectKey, body, contentLen, payloadSHA256, contentType, time.Now().UTC())
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		errBody, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		return fmt.Errorf("S3 PUT 返回 HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(errBody)))
	}
	return nil
}

func s3HeadObject(ctx context.Context, client *http.Client, cfg *OtaStorageConfig, objectKey string) error {
	req, err := newSignedS3Request(ctx, cfg, http.MethodHead, objectKey, nil, 0, emptyPayloadSHA256, "", time.Now().UTC())
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("S3 HEAD 返回 HTTP %d", resp.StatusCode)
	}
	return nil
}

func s3DeleteObject(ctx context.Context, client *http.Client, cfg *OtaStorageConfig, objectKey string) error {
	req, err := newSignedS3Request(ctx, cfg, http.MethodDelete, objectKey, nil, 0, emptyPayloadSHA256, "", time.Now().UTC())
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound || (resp.StatusCode >= 200 && resp.StatusCode < 300) {
		return nil
	}
	errBody, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
	return fmt.Errorf("S3 DELETE 返回 HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(errBody)))
}

func newSignedS3Request(
	ctx context.Context,
	cfg *OtaStorageConfig,
	method string,
	objectKey string,
	body io.Reader,
	contentLen int64,
	payloadSHA256 string,
	contentType string,
	now time.Time,
) (*http.Request, error) {
	scheme, host, canonicalURI, err := resolveS3Target(cfg, objectKey)
	if err != nil {
		return nil, err
	}
	targetURL := fmt.Sprintf("%s://%s%s", scheme, host, canonicalURI)
	req, err := http.NewRequestWithContext(ctx, method, targetURL, body)
	if err != nil {
		return nil, err
	}
	req.Host = host
	if contentLen > 0 {
		req.ContentLength = contentLen
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if payloadSHA256 == "" {
		payloadSHA256 = emptyPayloadSHA256
	}

	now = now.UTC()
	amzDate := now.Format("20060102T150405Z")
	dateStamp := now.Format("20060102")
	region := cfg.Region
	if region == "" {
		region = "us-east-1"
	}
	scope := fmt.Sprintf("%s/%s/s3/aws4_request", dateStamp, region)

	req.Header.Set("X-Amz-Date", amzDate)
	req.Header.Set("X-Amz-Content-Sha256", payloadSHA256)

	canonicalHeaders := fmt.Sprintf("host:%s\nx-amz-content-sha256:%s\nx-amz-date:%s\n", host, payloadSHA256, amzDate)
	signedHeaders := "host;x-amz-content-sha256;x-amz-date"

	canonicalReq := strings.Join([]string{
		method,
		canonicalURI,
		"",
		canonicalHeaders,
		signedHeaders,
		payloadSHA256,
	}, "\n")

	crSum := sha256.Sum256([]byte(canonicalReq))
	stringToSign := strings.Join([]string{
		"AWS4-HMAC-SHA256",
		amzDate,
		scope,
		hex.EncodeToString(crSum[:]),
	}, "\n")

	sig := signAWSV4(cfg.SecretAccessKey, dateStamp, region, "s3", stringToSign)
	authHeader := fmt.Sprintf("AWS4-HMAC-SHA256 Credential=%s/%s, SignedHeaders=%s, Signature=%s",
		cfg.AccessKeyID, scope, signedHeaders, sig)
	req.Header.Set("Authorization", authHeader)
	return req, nil
}

func signAWSV4(secretKey, dateStamp, region, service, stringToSign string) string {
	kDate := hmacSHA256([]byte("AWS4"+secretKey), dateStamp)
	kRegion := hmacSHA256(kDate, region)
	kService := hmacSHA256(kRegion, service)
	kSigning := hmacSHA256(kService, "aws4_request")
	return hex.EncodeToString(hmacSHA256(kSigning, stringToSign))
}

func hmacSHA256(key []byte, data string) []byte {
	h := hmac.New(sha256.New, key)
	h.Write([]byte(data))
	return h.Sum(nil)
}

func s3EncodePath(key string) string {
	clean := path.Clean("/" + strings.TrimLeft(key, "/"))
	clean = strings.TrimPrefix(clean, "/")
	if clean == "" || clean == "." {
		return ""
	}
	parts := strings.Split(clean, "/")
	for i, seg := range parts {
		parts[i] = s3EncodeSegment(seg)
	}
	return strings.Join(parts, "/")
}

func s3EncodeSegment(s string) string {
	return awsURIEncode(s)
}

// awsURIEncode percent-encodes according to RFC 3986 unreserved characters required by AWS SigV4.
func awsURIEncode(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') ||
			c == '-' || c == '_' || c == '.' || c == '~' {
			b.WriteByte(c)
		} else {
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}

func computeFileSHA256(filePath string) (string, error) {
	f, err := os.Open(filePath)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
