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
	"strings"
	"time"

	"github.com/phonemanager/phonemanager-server/internal/model"
	"gorm.io/gorm"
)

type githubReleaseResp struct {
	TagName    string `json:"tag_name"`
	Name       string `json:"name"`
	Body       string `json:"body"`
	Prerelease bool   `json:"prerelease"`
	HTMLURL    string `json:"html_url"`
	Assets     []struct {
		Name               string `json:"name"`
		BrowserDownloadURL string `json:"browser_download_url"`
		URL                string `json:"url"`
		Size               int64  `json:"size"`
	} `json:"assets"`
}

// GitHubSyncResult summarizes an automated APK sync from GitHub Releases.
type GitHubSyncResult struct {
	TagName  string            `json:"tagName"`
	Imported []*model.ApkRelease `json:"imported"`
	Skipped  []string          `json:"skipped"`
}

// SyncFromGitHub checks the latest release of owner/repo on GitHub, downloads any .apk assets,
// parses binary AndroidManifest.xml + SHA-256, and stores them in ApkRelease.
func (s *Service) SyncFromGitHub(ctx context.Context, repo, token, apiBase, channel, operator string) (*GitHubSyncResult, error) {
	repo = strings.TrimSpace(repo)
	if repo == "" {
		return nil, errors.New("未配置 GitHub 仓库地址 (owner/repo)")
	}
	if apiBase == "" {
		apiBase = "https://api.github.com"
	}
	apiBase = strings.TrimRight(apiBase, "/")

	reqURL := fmt.Sprintf("%s/repos/%s/releases/latest", apiBase, repo)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, reqURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "PhoneManager-Server/2.0")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}

	client := &http.Client{Timeout: 60 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("request github latest release: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		return nil, fmt.Errorf("github api returned %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	var ghRel githubReleaseResp
	if err := json.NewDecoder(resp.Body).Decode(&ghRel); err != nil {
		return nil, fmt.Errorf("decode github release json: %w", err)
	}

	if channel == "" {
		if ghRel.Prerelease {
			channel = "beta"
		} else {
			channel = "stable"
		}
	}

	res := &GitHubSyncResult{TagName: ghRel.TagName}
	apkCount := 0
	for _, asset := range ghRel.Assets {
		if !strings.HasSuffix(strings.ToLower(asset.Name), ".apk") {
			continue
		}
		apkCount++

		dlURL := asset.BrowserDownloadURL
		if token != "" && asset.URL != "" {
			dlURL = asset.URL
		}

		dlReq, err := http.NewRequestWithContext(ctx, http.MethodGet, dlURL, nil)
		if err != nil {
			res.Skipped = append(res.Skipped, fmt.Sprintf("%s: %v", asset.Name, err))
			continue
		}
		dlReq.Header.Set("User-Agent", "PhoneManager-Server/2.0")
		if token != "" {
			dlReq.Header.Set("Authorization", "Bearer "+token)
			dlReq.Header.Set("Accept", "application/octet-stream")
		}

		dlResp, err := client.Do(dlReq)
		if err != nil {
			res.Skipped = append(res.Skipped, fmt.Sprintf("%s: download failed: %v", asset.Name, err))
			continue
		}
		if dlResp.StatusCode != http.StatusOK {
			_ = dlResp.Body.Close()
			res.Skipped = append(res.Skipped, fmt.Sprintf("%s: HTTP %d", asset.Name, dlResp.StatusCode))
			continue
		}

		tmpPath := filepath.Join(s.apkDir, fmt.Sprintf("gh-%d-%s", time.Now().UnixNano(), sanitizeFileName(asset.Name)))
		outFile, err := os.Create(tmpPath)
		if err != nil {
			_ = dlResp.Body.Close()
			res.Skipped = append(res.Skipped, fmt.Sprintf("%s: create file: %v", asset.Name, err))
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
			PackageName:    meta.PackageName,
			VersionCode:    meta.VersionCode,
			VersionName:    meta.VersionName,
			Channel:        channel,
			Abi:            meta.Abi,
			FileName:       asset.Name,
			FilePath:       finalPath,
			FileSize:       meta.FileSize,
			Sha256:         meta.Sha256,
			MinSdk:         meta.MinSdk,
			ReleaseNotes:   ghRel.Body,
			Source:         "github",
			SourceURL:      ghRel.HTMLURL,
			IsActive:       false,
			IsAgentPackage: meta.PackageName == AgentPackageName,
			CreatedBy:      operator,
		}
		if err := s.db.Create(rel).Error; err != nil {
			_ = os.Remove(finalPath)
			res.Skipped = append(res.Skipped, fmt.Sprintf("%s: db error: %v", asset.Name, err))
			continue
		}
		res.Imported = append(res.Imported, rel)
	}

	if apkCount == 0 {
		return res, fmt.Errorf("最新 Release (%s) 中未找到 .apk 附件", ghRel.TagName)
	}
	return res, nil
}
