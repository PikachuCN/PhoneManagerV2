package ota

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/phonemanager/phonemanager-server/internal/model"
	"gorm.io/gorm"
)

var sigChecksumRegex = regexp.MustCompile(`(?i)SIGNATURE_CHECKSUM\s*[=:]\s*([A-Za-z0-9_\-]+)`)

type githubAssetResp struct {
	Name               string `json:"name"`
	BrowserDownloadURL string `json:"browser_download_url"`
	URL                string `json:"url"`
	Size               int64  `json:"size"`
}

type githubReleaseResp struct {
	TagName     string            `json:"tag_name"`
	Name        string            `json:"name"`
	Body        string            `json:"body"`
	Draft       bool              `json:"draft"`
	Prerelease  bool              `json:"prerelease"`
	PublishedAt string            `json:"published_at"`
	HTMLURL     string            `json:"html_url"`
	Assets      []githubAssetResp `json:"assets"`
}

// GitHubSyncOptions configures manual or automated GitHub Release synchronization.
type GitHubSyncOptions struct {
	Repo              string
	Token             string
	APIBase           string
	Channel           string
	IncludePrerelease bool
	AutoActivate      bool
	AutoUpgrade       bool
	BaseURL           string
	Operator          string
}

// GitHubSyncResult summarizes an automated or manual APK sync from GitHub Releases.
type GitHubSyncResult struct {
	Status            string              `json:"status"` // ok | no_release
	Message           string              `json:"message,omitempty"`
	TagName           string              `json:"tagName"`
	SignatureChecksum string              `json:"signatureChecksum,omitempty"`
	Imported          []*model.ApkRelease `json:"imported"`
	Activated         []uint              `json:"activated,omitempty"`
	AutoUpgradeTasks  int                 `json:"autoUpgradeTasks,omitempty"`
	Skipped           []string            `json:"skipped"`
}

// GitHubReleaseAssetItem describes one APK asset inside a GitHub Release candidate.
type GitHubReleaseAssetItem struct {
	Name               string `json:"name"`
	Size               int64  `json:"size"`
	BrowserDownloadURL string `json:"browserDownloadUrl"`
	Imported           bool   `json:"imported"`
	ImportedReleaseID  uint   `json:"importedReleaseId,omitempty"`
}

// GitHubReleaseCandidate represents a browsable GitHub Release for on-demand historical selection & import.
type GitHubReleaseCandidate struct {
	TagName            string                   `json:"tagName"`
	Name               string                   `json:"name"`
	Body               string                   `json:"body"`
	Prerelease         bool                     `json:"prerelease"`
	PublishedAt        string                   `json:"publishedAt"`
	HTMLURL            string                   `json:"htmlUrl"`
	Assets             []GitHubReleaseAssetItem `json:"assets"`
	ApkCount           int                      `json:"apkCount"`
	AnyImported        bool                     `json:"anyImported"`
	Imported           bool                     `json:"imported"`
	ImportedCount      int                      `json:"importedCount"`
	ImportedReleaseIDs []uint                   `json:"importedReleaseIds,omitempty"`
	SuggestedChannel   string                   `json:"suggestedChannel"`
}

// GitHubImportTagOptions configures pulling a specific historical/latest GitHub Release by tag.
type GitHubImportTagOptions struct {
	Repo         string
	Token        string
	APIBase      string
	TagName      string
	AssetName    string // optional: import only a specific .apk asset by name
	Channel      string // "" => infer from prerelease (beta/stable)
	AutoActivate bool
	AutoUpgrade  bool
	BaseURL      string
	Operator     string
}

// ExtractSignatureChecksum extracts Android Enterprise QR SIGNATURE_CHECKSUM from android-signature-info.txt text.
func ExtractSignatureChecksum(text string) string {
	m := sigChecksumRegex.FindStringSubmatch(text)
	if len(m) >= 2 {
		return strings.TrimSpace(m[1])
	}
	return ""
}

// SyncFromGitHub preserves the concise manual sync signature while honoring configured automation defaults.
func (s *Service) SyncFromGitHub(ctx context.Context, repo, token, apiBase, channel, operator string) (*GitHubSyncResult, error) {
	autoCfg := s.getAutomationConfigRaw()
	if strings.TrimSpace(repo) == "" {
		repo = autoCfg.GitHubRepo
	}
	if strings.TrimSpace(token) == "" {
		token = autoCfg.GitHubToken
	}
	if strings.TrimSpace(apiBase) == "" {
		apiBase = autoCfg.GitHubAPIBase
	}
	return s.SyncFromGitHubWithOptions(ctx, GitHubSyncOptions{
		Repo:              repo,
		Token:             token,
		APIBase:           apiBase,
		Channel:           channel,
		IncludePrerelease: channel == "" && autoCfg.SyncIncludePrerelease,
		AutoActivate:      autoCfg.AutoActivateOnSync,
		AutoUpgrade:       autoCfg.AutoUpgradeEnabled,
		Operator:          operator,
	})
}

// SyncFromGitHubAuto executes a scheduled/boot sync using persisted AutomationConfig.
func (s *Service) SyncFromGitHubAuto(ctx context.Context, operator, baseURL string) (*GitHubSyncResult, error) {
	autoCfg := s.getAutomationConfigRaw()
	return s.SyncFromGitHubWithOptions(ctx, GitHubSyncOptions{
		Repo:              autoCfg.GitHubRepo,
		Token:             autoCfg.GitHubToken,
		APIBase:           autoCfg.GitHubAPIBase,
		IncludePrerelease: autoCfg.SyncIncludePrerelease,
		AutoActivate:      autoCfg.AutoActivateOnSync,
		AutoUpgrade:       autoCfg.AutoUpgradeEnabled,
		BaseURL:           baseURL,
		Operator:          operator,
	})
}

// ListGitHubReleases lists recent published GitHub Releases (up to 30) and annotates which APK assets
// are already imported into the local release library.
func (s *Service) ListGitHubReleases(ctx context.Context, repo, token, apiBase string, perPage int) ([]GitHubReleaseCandidate, error) {
	autoCfg := s.getAutomationConfigRaw()
	repo = strings.TrimSpace(repo)
	if repo == "" {
		repo = autoCfg.GitHubRepo
	}
	if repo == "" {
		repo = DefaultGitHubRepo
	}
	token = strings.TrimSpace(token)
	if token == "" {
		token = autoCfg.GitHubToken
	}
	apiBase = strings.TrimRight(strings.TrimSpace(apiBase), "/")
	if apiBase == "" {
		apiBase = autoCfg.GitHubAPIBase
	}
	if apiBase == "" {
		apiBase = DefaultGitHubAPIBase
	}
	if perPage <= 0 {
		perPage = 20
	}
	if perPage > 30 {
		perPage = 30
	}

	reqURL := fmt.Sprintf("%s/repos/%s/releases?per_page=%d", apiBase, repo, perPage)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, reqURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "PhoneManager-Server/2.2")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}

	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("查询 GitHub Releases 列表失败: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound {
		return []GitHubReleaseCandidate{}, nil
	}
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return nil, fmt.Errorf("GitHub API 返回 HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	var rawReleases []githubReleaseResp
	if err := json.NewDecoder(resp.Body).Decode(&rawReleases); err != nil {
		return nil, fmt.Errorf("解析 GitHub Releases 响应失败: %w", err)
	}

	// Index existing GitHub releases in DB by (source_url + file_name) for fast imported annotation
	var existing []model.ApkRelease
	s.db.Where("source = ?", "github").Order("id DESC").Find(&existing)
	importedByURLFile := make(map[string]uint, len(existing))
	importedByTagFile := make(map[string]uint, len(existing))
	for _, r := range existing {
		k1 := strings.ToLower(strings.TrimRight(r.SourceURL, "/")) + "|" + strings.ToLower(r.FileName)
		if _, exists := importedByURLFile[k1]; !exists {
			importedByURLFile[k1] = r.ID
		}
		if idx := strings.LastIndex(r.SourceURL, "/tag/"); idx >= 0 {
			tag := strings.TrimRight(r.SourceURL[idx+5:], "/")
			k2 := strings.ToLower(tag) + "|" + strings.ToLower(r.FileName)
			if _, exists := importedByTagFile[k2]; !exists {
				importedByTagFile[k2] = r.ID
			}
		}
	}

	out := make([]GitHubReleaseCandidate, 0, len(rawReleases))
	for _, r := range rawReleases {
		if r.Draft {
			continue
		}
		suggestedCh := "stable"
		if r.Prerelease {
			suggestedCh = "beta"
		}
		cand := GitHubReleaseCandidate{
			TagName:          r.TagName,
			Name:             defaultIfEmpty(r.Name, r.TagName),
			Body:             r.Body,
			Prerelease:       r.Prerelease,
			PublishedAt:      r.PublishedAt,
			HTMLURL:          r.HTMLURL,
			Assets:           []GitHubReleaseAssetItem{},
			SuggestedChannel: suggestedCh,
		}
		for _, a := range r.Assets {
			if !strings.HasSuffix(strings.ToLower(a.Name), ".apk") {
				continue
			}
			item := GitHubReleaseAssetItem{
				Name:               a.Name,
				Size:               a.Size,
				BrowserDownloadURL: a.BrowserDownloadURL,
			}
			k1 := strings.ToLower(strings.TrimRight(r.HTMLURL, "/")) + "|" + strings.ToLower(a.Name)
			k2 := strings.ToLower(r.TagName) + "|" + strings.ToLower(a.Name)
			if rid, ok := importedByURLFile[k1]; ok {
				item.Imported = true
				item.ImportedReleaseID = rid
				cand.AnyImported = true
				cand.Imported = true
				cand.ImportedCount++
				cand.ImportedReleaseIDs = append(cand.ImportedReleaseIDs, rid)
			} else if rid, ok := importedByTagFile[k2]; ok {
				item.Imported = true
				item.ImportedReleaseID = rid
				cand.AnyImported = true
				cand.Imported = true
				cand.ImportedCount++
				cand.ImportedReleaseIDs = append(cand.ImportedReleaseIDs, rid)
			}
			cand.Assets = append(cand.Assets, item)
		}
		cand.ApkCount = len(cand.Assets)
		out = append(out, cand)
	}
	return out, nil
}

// ImportGitHubReleaseByTag fetches a specific GitHub Release by tagName, downloads its APK asset(s),
// re-signs Agent APKs with the managed enterprise keystore, and optionally syncs to cloud & activates.
func (s *Service) ImportGitHubReleaseByTag(ctx context.Context, opts GitHubImportTagOptions) (*GitHubSyncResult, error) {
	tagName := strings.TrimSpace(opts.TagName)
	if tagName == "" {
		return nil, errors.New("请指定要拉取的 GitHub Release Tag")
	}
	autoCfg := s.getAutomationConfigRaw()
	repo := strings.TrimSpace(opts.Repo)
	if repo == "" {
		repo = autoCfg.GitHubRepo
	}
	if repo == "" {
		repo = DefaultGitHubRepo
	}
	token := strings.TrimSpace(opts.Token)
	if token == "" {
		token = autoCfg.GitHubToken
	}
	apiBase := strings.TrimRight(strings.TrimSpace(opts.APIBase), "/")
	if apiBase == "" {
		apiBase = autoCfg.GitHubAPIBase
	}
	if apiBase == "" {
		apiBase = DefaultGitHubAPIBase
	}
	operator := defaultIfEmpty(opts.Operator, "admin")

	client := &http.Client{Timeout: 60 * time.Second}
	tagURL := fmt.Sprintf("%s/repos/%s/releases/tags/%s", apiBase, repo, url.PathEscape(tagName))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, tagURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "PhoneManager-Server/2.2")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}

	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("查询 GitHub Release (%s) 失败: %w", tagName, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound {
		return nil, fmt.Errorf("未在仓库 %s 中找到 Tag 为 %s 的 Release", repo, tagName)
	}
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return nil, fmt.Errorf("GitHub API 返回 HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	var ghRel githubReleaseResp
	if err := json.NewDecoder(resp.Body).Decode(&ghRel); err != nil {
		return nil, fmt.Errorf("解析 GitHub Release JSON 失败: %w", err)
	}
	if targetAsset := strings.TrimSpace(opts.AssetName); targetAsset != "" {
		filtered := make([]githubAssetResp, 0, 1)
		for _, a := range ghRel.Assets {
			if strings.EqualFold(a.Name, targetAsset) || strings.HasSuffix(strings.ToLower(a.Name), ".txt") {
				filtered = append(filtered, a)
			}
		}
		ghRel.Assets = filtered
	}

	return s.importGitHubReleases(ctx, client, []githubReleaseResp{ghRel}, GitHubSyncOptions{
		Repo:         repo,
		Token:        token,
		APIBase:      apiBase,
		Channel:      strings.TrimSpace(opts.Channel),
		AutoActivate: opts.AutoActivate,
		AutoUpgrade:  opts.AutoUpgrade,
		BaseURL:      opts.BaseURL,
		Operator:     operator,
	}, false)
}

// SyncFromGitHubWithOptions fetches latest GitHub release(s), deduplicates via sha256 OR upstream_sha256,
// automatically re-signs Agent APKs with the managed enterprise keystore, optionally pushes to OSS/R2,
// auto-activates newer versions, and triggers fleet auto-upgrade.
func (s *Service) SyncFromGitHubWithOptions(ctx context.Context, opts GitHubSyncOptions) (*GitHubSyncResult, error) {
	repo := strings.TrimSpace(opts.Repo)
	if repo == "" {
		repo = DefaultGitHubRepo
	}
	apiBase := strings.TrimRight(strings.TrimSpace(opts.APIBase), "/")
	if apiBase == "" {
		apiBase = DefaultGitHubAPIBase
	}
	token := strings.TrimSpace(opts.Token)
	operator := strings.TrimSpace(opts.Operator)
	if operator == "" {
		operator = "auto-ota"
	}
	opts.Repo = repo
	opts.APIBase = apiBase
	opts.Token = token
	opts.Operator = operator

	client := &http.Client{Timeout: 60 * time.Second}
	releases, noRelease, err := fetchCandidateReleases(ctx, client, apiBase, repo, token, opts.IncludePrerelease)
	if err != nil {
		s.updateLastSyncStatus("", "error", err.Error())
		return nil, err
	}
	if noRelease || len(releases) == 0 {
		msg := fmt.Sprintf("GitHub 仓库 %s 暂无已发布的 Release", repo)
		s.updateLastSyncStatus("", "no_release", msg)
		return &GitHubSyncResult{
			Status:   "no_release",
			Message:  msg,
			Imported: []*model.ApkRelease{},
		}, nil
	}

	return s.importGitHubReleases(ctx, client, releases, opts, true)
}

func (s *Service) importGitHubReleases(
	ctx context.Context,
	client *http.Client,
	releases []githubReleaseResp,
	opts GitHubSyncOptions,
	updateSyncStatus bool,
) (*GitHubSyncResult, error) {
	res := &GitHubSyncResult{
		Status:   "ok",
		TagName:  releases[0].TagName,
		Imported: []*model.ApkRelease{},
	}

	totalApksSeen := 0
	for _, ghRel := range releases {
		relChannel := strings.TrimSpace(opts.Channel)
		if relChannel == "" {
			if ghRel.Prerelease {
				relChannel = "beta"
			} else {
				relChannel = "stable"
			}
		}

		// Fallback upstream SIGNATURE_CHECKSUM (used for non-Agent APKs or if checksum info is needed)
		upstreamSigChecksum := fetchReleaseSignatureChecksum(ctx, client, ghRel, opts.Token)

		for _, asset := range ghRel.Assets {
			if !strings.HasSuffix(strings.ToLower(asset.Name), ".apk") {
				continue
			}
			totalApksSeen++

			dlURL := asset.BrowserDownloadURL
			if opts.Token != "" && asset.URL != "" {
				dlURL = asset.URL
			}
			dlReq, reqErr := http.NewRequestWithContext(ctx, http.MethodGet, dlURL, nil)
			if reqErr != nil {
				res.Skipped = append(res.Skipped, fmt.Sprintf("%s: %v", asset.Name, reqErr))
				continue
			}
			dlReq.Header.Set("User-Agent", "PhoneManager-Server/2.2")
			if opts.Token != "" {
				dlReq.Header.Set("Authorization", "Bearer "+opts.Token)
				dlReq.Header.Set("Accept", "application/octet-stream")
			}

			dlResp, dlErr := client.Do(dlReq)
			if dlErr != nil {
				res.Skipped = append(res.Skipped, fmt.Sprintf("%s: download failed: %v", asset.Name, dlErr))
				continue
			}
			if dlResp.StatusCode != http.StatusOK {
				_ = dlResp.Body.Close()
				res.Skipped = append(res.Skipped, fmt.Sprintf("%s: HTTP %d", asset.Name, dlResp.StatusCode))
				continue
			}

			tmpPath := filepath.Join(s.apkDir, fmt.Sprintf("gh-%d-%s", time.Now().UnixNano(), sanitizeFileName(asset.Name)))
			outFile, createErr := os.Create(tmpPath)
			if createErr != nil {
				_ = dlResp.Body.Close()
				res.Skipped = append(res.Skipped, fmt.Sprintf("%s: create file: %v", asset.Name, createErr))
				continue
			}
			_, copyErr := io.Copy(outFile, dlResp.Body)
			_ = outFile.Close()
			_ = dlResp.Body.Close()
			if copyErr != nil {
				_ = os.Remove(tmpPath)
				res.Skipped = append(res.Skipped, fmt.Sprintf("%s: copy error: %v", asset.Name, copyErr))
				continue
			}

			meta, parseErr := ParseAPKFile(tmpPath)
			if parseErr != nil {
				_ = os.Remove(tmpPath)
				res.Skipped = append(res.Skipped, fmt.Sprintf("%s: parse apk failed: %v", asset.Name, parseErr))
				continue
			}
			upstreamSha := meta.Sha256

			// Idempotency check across BOTH sha256 and upstream_sha256 (immune to post-download re-signing)
			var existing model.ApkRelease
			if err := s.db.Where("sha256 = ? OR upstream_sha256 = ?", upstreamSha, upstreamSha).First(&existing).Error; err == nil {
				_ = os.Remove(tmpPath)
				if opts.AutoActivate && existing.IsAgentPackage && s.shouldAutoActivate(&existing) {
					if act, actErr := s.ActivateRelease(existing.ID); actErr == nil {
						res.Activated = append(res.Activated, act.ID)
						if opts.AutoUpgrade {
							createdTasks, _ := s.TriggerAutoUpgradeForRelease(act, opts.BaseURL)
							res.AutoUpgradeTasks += createdTasks
						}
					}
				}
				res.Skipped = append(res.Skipped, fmt.Sprintf("%s: already exists (id=%d, v%s)", asset.Name, existing.ID, existing.VersionName))
				continue
			} else if !errors.Is(err, gorm.ErrRecordNotFound) {
				_ = os.Remove(tmpPath)
				continue
			}

			isAgent := meta.PackageName == AgentPackageName
			finalSha := meta.Sha256
			finalSize := meta.FileSize
			finalSigChecksum := upstreamSigChecksum
			signedByServer := false

			// Automatically unify signature for Agent APKs using the managed enterprise keystore
			if isAgent {
				mat, _, ksErr := s.LoadEnterpriseSigningMaterial()
				if ksErr != nil {
					_ = os.Remove(tmpPath)
					res.Skipped = append(res.Skipped, fmt.Sprintf("%s: enterprise keystore error: %v", asset.Name, ksErr))
					continue
				}
				newSha, newSize, newChk, signErr := ResignAPKFile(tmpPath, tmpPath, mat)
				if signErr != nil {
					_ = os.Remove(tmpPath)
					res.Skipped = append(res.Skipped, fmt.Sprintf("%s: enterprise resign failed: %v", asset.Name, signErr))
					continue
				}
				finalSha = newSha
				finalSize = newSize
				finalSigChecksum = newChk
				signedByServer = true
			} else if finalSigChecksum == "" {
				if extracted, eErr := ExtractAPKSigningCertChecksum(tmpPath); eErr == nil && extracted != "" {
					finalSigChecksum = extracted
				}
			}

			if finalSigChecksum != "" && res.SignatureChecksum == "" {
				res.SignatureChecksum = finalSigChecksum
			}

			finalName := fmt.Sprintf("%s-v%s-%d-%s.apk", meta.PackageName, meta.VersionName, meta.VersionCode, finalSha[:8])
			finalPath := filepath.Join(s.apkDir, sanitizeFileName(finalName))
			if err := atomicReplaceFile(tmpPath, finalPath); err != nil {
				finalPath = tmpPath
			}

			rel := &model.ApkRelease{
				PackageName:       meta.PackageName,
				VersionCode:       meta.VersionCode,
				VersionName:       meta.VersionName,
				Channel:           relChannel,
				Abi:               meta.Abi,
				FileName:          asset.Name,
				FilePath:          finalPath,
				FileSize:          finalSize,
				Sha256:            finalSha,
				UpstreamSha256:    upstreamSha,
				MinSdk:            meta.MinSdk,
				SignatureChecksum: finalSigChecksum,
				SignedByServer:    signedByServer,
				CloudSyncStatus:   "local",
				ReleaseNotes:      ghRel.Body,
				Source:            "github",
				SourceURL:         ghRel.HTMLURL,
				IsActive:          false,
				IsAgentPackage:    isAgent,
				CreatedBy:         opts.Operator,
			}
			if err := s.db.Create(rel).Error; err != nil {
				_ = os.Remove(finalPath)
				res.Skipped = append(res.Skipped, fmt.Sprintf("%s: db error: %v", asset.Name, err))
				continue
			}
			if !isAgent {
				_ = s.db.Model(rel).Update("is_agent_package", false).Error
				rel.IsAgentPackage = false
			}

			// Upload re-signed APK to OSS/R2 BEFORE activating & pushing OTA so phones immediately hit CDN/cloud URL
			if s.shouldAutoUploadCloud() {
				if synced, syncErr := s.SyncReleaseToCloud(ctx, rel.ID); syncErr == nil && synced != nil {
					rel = synced
				} else {
					_ = s.db.First(rel, rel.ID)
				}
			}

			if opts.AutoActivate && rel.IsAgentPackage && s.shouldAutoActivate(rel) {
				if act, actErr := s.ActivateRelease(rel.ID); actErr == nil {
					rel.IsActive = true
					res.Activated = append(res.Activated, act.ID)
					if opts.AutoUpgrade {
						createdTasks, _ := s.TriggerAutoUpgradeForRelease(act, opts.BaseURL)
						res.AutoUpgradeTasks += createdTasks
					}
				}
			}

			s.EnrichRelease(rel, opts.BaseURL)
			res.Imported = append(res.Imported, rel)
		}
	}

	if totalApksSeen == 0 {
		msg := fmt.Sprintf("Release (%s) 中暂无 .apk 附件", res.TagName)
		res.Status = "no_release"
		res.Message = msg
		if updateSyncStatus {
			s.updateLastSyncStatus(res.TagName, "no_release", msg)
		}
		return res, nil
	}

	summary := fmt.Sprintf("同步完成 (%s): 新增 %d 个包（已自动企业重签名）, 跳过 %d 个", res.TagName, len(res.Imported), len(res.Skipped))
	res.Message = summary
	if updateSyncStatus {
		s.updateLastSyncStatus(res.TagName, "ok", summary)
	}
	return res, nil
}

func (s *Service) shouldAutoActivate(candidate *model.ApkRelease) bool {
	if candidate == nil {
		return false
	}
	var curActive model.ApkRelease
	err := s.db.Where("package_name = ? AND channel = ? AND abi = ? AND is_active = ?",
		candidate.PackageName, candidate.Channel, candidate.Abi, true).
		Order("version_code DESC").First(&curActive).Error
	if err != nil {
		return true
	}
	return candidate.VersionCode > curActive.VersionCode
}

func fetchCandidateReleases(ctx context.Context, client *http.Client, apiBase, repo, token string, includePrerelease bool) ([]githubReleaseResp, bool, error) {
	doGet := func(url string) (*http.Response, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Accept", "application/vnd.github+json")
		req.Header.Set("User-Agent", "PhoneManager-Server/2.2")
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		return client.Do(req)
	}

	if includePrerelease {
		listURL := fmt.Sprintf("%s/repos/%s/releases?per_page=5", apiBase, repo)
		resp, err := doGet(listURL)
		if err != nil {
			return nil, false, fmt.Errorf("request github releases: %w", err)
		}
		if resp.StatusCode == http.StatusOK {
			var all []githubReleaseResp
			decErr := json.NewDecoder(resp.Body).Decode(&all)
			_ = resp.Body.Close()
			if decErr != nil {
				return nil, false, fmt.Errorf("decode github releases json: %w", decErr)
			}
			// Pick newest non-draft stable + newest non-draft prerelease
			var picked []githubReleaseResp
			hasStable, hasBeta := false, false
			for _, r := range all {
				if r.Draft {
					continue
				}
				if !r.Prerelease && !hasStable {
					picked = append(picked, r)
					hasStable = true
				} else if r.Prerelease && !hasBeta {
					picked = append(picked, r)
					hasBeta = true
				}
				if hasStable && hasBeta {
					break
				}
			}
			if len(picked) == 0 {
				return nil, true, nil
			}
			return picked, false, nil
		}
		_ = resp.Body.Close()
		// If /releases?per_page=5 returned 404 (e.g. a mock server only mocking /releases/latest, or empty repo), try /releases/latest below
		if resp.StatusCode != http.StatusNotFound {
			return nil, false, fmt.Errorf("github api returned HTTP %d", resp.StatusCode)
		}
	}

	latestURL := fmt.Sprintf("%s/repos/%s/releases/latest", apiBase, repo)
	resp, err := doGet(latestURL)
	if err != nil {
		return nil, false, fmt.Errorf("request github latest release: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound {
		return nil, true, nil
	}
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		return nil, false, fmt.Errorf("github api returned %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	var single githubReleaseResp
	if err := json.NewDecoder(resp.Body).Decode(&single); err != nil {
		return nil, false, fmt.Errorf("decode github release json: %w", err)
	}
	if single.Draft || single.TagName == "" {
		return nil, true, nil
	}
	return []githubReleaseResp{single}, false, nil
}

func fetchReleaseSignatureChecksum(ctx context.Context, client *http.Client, rel githubReleaseResp, token string) string {
	for _, asset := range rel.Assets {
		lower := strings.ToLower(asset.Name)
		if lower != "android-signature-info.txt" && !(strings.Contains(lower, "signature") && strings.HasSuffix(lower, ".txt")) {
			continue
		}
		dlURL := asset.BrowserDownloadURL
		if token != "" && asset.URL != "" {
			dlURL = asset.URL
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, dlURL, nil)
		if err != nil {
			continue
		}
		req.Header.Set("User-Agent", "PhoneManager-Server/2.2")
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
			req.Header.Set("Accept", "application/octet-stream")
		}
		resp, err := client.Do(req)
		if err != nil {
			continue
		}
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
		_ = resp.Body.Close()
		if resp.StatusCode == http.StatusOK {
			if sum := ExtractSignatureChecksum(string(raw)); sum != "" {
				return sum
			}
		}
	}
	return ExtractSignatureChecksum(rel.Body)
}
