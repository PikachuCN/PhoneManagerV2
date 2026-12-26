package ota

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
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
	TagName    string            `json:"tag_name"`
	Name       string            `json:"name"`
	Body       string            `json:"body"`
	Draft      bool              `json:"draft"`
	Prerelease bool              `json:"prerelease"`
	HTMLURL    string            `json:"html_url"`
	Assets     []githubAssetResp `json:"assets"`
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

// SyncFromGitHubWithOptions fetches latest GitHub release(s), extracts SIGNATURE_CHECKSUM from
// android-signature-info.txt, imports & verifies APK assets, optionally auto-activates newer versions,
// triggers fleet auto-upgrade, and handles 0-release repositories gracefully without crashing.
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

		// 1. Discover SIGNATURE_CHECKSUM from android-signature-info.txt asset (or release notes fallback)
		sigChecksum := fetchReleaseSignatureChecksum(ctx, client, ghRel, token)
		if sigChecksum != "" && res.SignatureChecksum == "" {
			res.SignatureChecksum = sigChecksum
		}

		// 2. Process .apk assets
		for _, asset := range ghRel.Assets {
			if !strings.HasSuffix(strings.ToLower(asset.Name), ".apk") {
				continue
			}
			totalApksSeen++

			dlURL := asset.BrowserDownloadURL
			if token != "" && asset.URL != "" {
				dlURL = asset.URL
			}
			dlReq, reqErr := http.NewRequestWithContext(ctx, http.MethodGet, dlURL, nil)
			if reqErr != nil {
				res.Skipped = append(res.Skipped, fmt.Sprintf("%s: %v", asset.Name, reqErr))
				continue
			}
			dlReq.Header.Set("User-Agent", "PhoneManager-Server/2.1")
			if token != "" {
				dlReq.Header.Set("Authorization", "Bearer "+token)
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

			// Idempotency check by SHA256
			var existing model.ApkRelease
			if err := s.db.Where("sha256 = ?", meta.Sha256).First(&existing).Error; err == nil {
				_ = os.Remove(tmpPath)
				if sigChecksum != "" && existing.SignatureChecksum == "" {
					existing.SignatureChecksum = sigChecksum
					_ = s.db.Model(&existing).Update("signature_checksum", sigChecksum).Error
				}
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

			finalName := fmt.Sprintf("%s-v%s-%d-%s.apk", meta.PackageName, meta.VersionName, meta.VersionCode, meta.Sha256[:8])
			finalPath := filepath.Join(s.apkDir, sanitizeFileName(finalName))
			if err := os.Rename(tmpPath, finalPath); err != nil {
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
				FileSize:          meta.FileSize,
				Sha256:            meta.Sha256,
				MinSdk:            meta.MinSdk,
				SignatureChecksum: sigChecksum,
				ReleaseNotes:      ghRel.Body,
				Source:            "github",
				SourceURL:         ghRel.HTMLURL,
				IsActive:          false,
				IsAgentPackage:    meta.PackageName == AgentPackageName,
				CreatedBy:         operator,
			}
			if err := s.db.Create(rel).Error; err != nil {
				_ = os.Remove(finalPath)
				res.Skipped = append(res.Skipped, fmt.Sprintf("%s: db error: %v", asset.Name, err))
				continue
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

			res.Imported = append(res.Imported, rel)
		}
	}

	if totalApksSeen == 0 {
		msg := fmt.Sprintf("Release (%s) 中暂无 .apk 附件", res.TagName)
		res.Status = "no_release"
		res.Message = msg
		s.updateLastSyncStatus(res.TagName, "no_release", msg)
		return res, nil
	}

	summary := fmt.Sprintf("同步完成 (%s): 新增 %d 个包, 跳过 %d 个", res.TagName, len(res.Imported), len(res.Skipped))
	res.Message = summary
	s.updateLastSyncStatus(res.TagName, "ok", summary)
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
		req.Header.Set("User-Agent", "PhoneManager-Server/2.1")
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
		req.Header.Set("User-Agent", "PhoneManager-Server/2.1")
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
