package ota

import (
	"archive/zip"
	"bytes"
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

	"github.com/phonemanager/phonemanager-server/internal/auth"
	"github.com/phonemanager/phonemanager-server/internal/model"
)

const cloudBuildWorkflowFile = "build-agent-source.yml"

// runCloudBuild dispatches .github/workflows/build-agent-source.yml on GitHub Actions, polls until
// completion, downloads the agent-source-build-<buildId> artifact ZIP, and extracts the signed APK
// plus SIGNATURE_CHECKSUM for seamless ingestion into ApkRelease.
func (s *Service) runCloudBuild(
	ctx context.Context,
	task *model.AgentBuildTask,
	cfg *SourceBuildConfig,
	autoCfg *AutomationConfig,
	handle *activeBuildHandle,
	setStage func(status, msg string),
	logLine func(format string, args ...any),
) (string, string, error) {
	token := strings.TrimSpace(autoCfg.GitHubToken)
	if token == "" {
		return "", "", errors.New("未配置 GitHub PAT，无法触发 GitHub Actions 云端编译")
	}
	apiBase := strings.TrimRight(strings.TrimSpace(autoCfg.GitHubAPIBase), "/")
	if apiBase == "" {
		apiBase = DefaultGitHubAPIBase
	}

	nextCode, nextName := s.ComputeNextVersion("", AgentPackageName, shortSHA(task.CommitSHA))
	task.VersionCode = nextCode
	task.VersionName = nextName
	_ = s.db.Model(&model.AgentBuildTask{}).Where("id = ?", task.ID).Updates(map[string]any{
		"version_code": nextCode,
		"version_name": nextName,
	}).Error

	buildID := fmt.Sprintf("pm-build-%d-%s", task.ID, auth.RandomHex(4))
	branchOrRef := task.CommitSHA
	if branchOrRef == "" {
		branchOrRef = task.Branch
	}

	setStage("syncing", fmt.Sprintf("正在触发 GitHub Actions 云端编译 (%s, buildId=%s)...", cloudBuildWorkflowFile, buildID))
	logLine("派发工作流 %s | ref=%s | branch_or_ref=%s | version=%s (%d) | build_id=%s",
		cloudBuildWorkflowFile, task.Branch, shortSHA(branchOrRef), nextName, nextCode, buildID)

	client := &http.Client{Timeout: 60 * time.Second}
	dispatchTime := time.Now().UTC().Add(-15 * time.Second)

	dispatchURL := fmt.Sprintf("%s/repos/%s/actions/workflows/%s/dispatches", apiBase, task.Repo, cloudBuildWorkflowFile)
	dispatchBody, _ := json.Marshal(map[string]any{
		"ref": task.Branch,
		"inputs": map[string]string{
			"branch_or_ref":    branchOrRef,
			"version_name":     nextName,
			"version_code":     fmt.Sprintf("%d", nextCode),
			"build_id":         buildID,
			"server_url":       task.EmbedServerURL,
			"enrollment_token": cfg.EmbedEnrollmentToken,
		},
	})

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, dispatchURL, bytes.NewReader(dispatchBody))
	if err != nil {
		return "", "", err
	}
	setGitHubAuthHeaders(req, token)
	req.Header.Set("Content-Type", "application/json")

	resp, err := client.Do(req)
	if err != nil {
		return "", "", fmt.Errorf("触发 GitHub Actions 失败: %w", err)
	}
	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent && resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		return "", "", fmt.Errorf("GitHub workflow_dispatch 返回 HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(respBody)))
	}

	logLine("GitHub Actions 已接受构建派发，等待 Runner 调度执行...")
	setStage("building", "云端 GitHub Actions 正在排队并编译 Android APK...")

	pollInterval := s.cloudPollInterval
	if pollInterval <= 0 {
		pollInterval = 8 * time.Second
	}

	var runID int64
	var runURL string
	expectedArtifact := "agent-source-build-" + buildID

	pollTicker := time.NewTicker(pollInterval)
	defer pollTicker.Stop()

	// Immediate first check after a short grace period (fast in tests when pollInterval is small)
	firstWait := pollInterval / 2
	if firstWait > 3*time.Second {
		firstWait = 3 * time.Second
	}
	select {
	case <-ctx.Done():
		return "", "", ctx.Err()
	case <-time.After(firstWait):
	}

	for {
		if err := ctx.Err(); err != nil {
			return "", "", err
		}

		if runID == 0 {
			foundID, foundURL, foundStatus, foundConclusion, findErr := findDispatchedRun(ctx, client, apiBase, task.Repo, token, dispatchTime)
			if findErr != nil {
				logLine("WARN: 查询工作流 Run 列表重试中: %v", findErr)
			} else if foundID > 0 {
				runID = foundID
				runURL = foundURL
				task.CloudRunID = runID
				task.CloudRunURL = runURL
				_ = s.db.Model(&model.AgentBuildTask{}).Where("id = ?", task.ID).Updates(map[string]any{
					"cloud_run_id":  runID,
					"cloud_run_url": runURL,
				}).Error
				logLine("已定位 GitHub Actions Run #%d (%s) status=%s", runID, runURL, foundStatus)
				if foundStatus == "completed" {
					if foundConclusion != "success" {
						return "", "", fmt.Errorf("GitHub Actions Run #%d 结束，状态: %s", runID, foundConclusion)
					}
					break
				}
			}
		} else {
			status, conclusion, htmlURL, pollErr := pollWorkflowRun(ctx, client, apiBase, task.Repo, runID, token)
			if pollErr != nil {
				logLine("WARN: 轮询 Run #%d 状态重试中: %v", runID, pollErr)
			} else {
				if htmlURL != "" && runURL == "" {
					runURL = htmlURL
					_ = s.db.Model(&model.AgentBuildTask{}).Where("id = ?", task.ID).Update("cloud_run_url", runURL).Error
				}
				logLine("云端构建状态: Run #%d status=%s conclusion=%s", runID, status, conclusion)
				if status == "completed" {
					if conclusion != "success" {
						return "", "", fmt.Errorf("GitHub Actions Run #%d 构建未成功 (conclusion=%s)", runID, conclusion)
					}
					break
				}
			}
		}

		select {
		case <-ctx.Done():
			return "", "", ctx.Err()
		case <-pollTicker.C:
		}
	}

	setStage("importing", fmt.Sprintf("云端构建完成，正在下载 Artifact %s...", expectedArtifact))
	archiveURL, err := findCloudBuildArtifactURL(ctx, client, apiBase, task.Repo, runID, expectedArtifact, token)
	if err != nil {
		return "", "", err
	}
	logLine("正在下载云端构建产物 Artifact ZIP...")

	apkPath, sigChecksum, err := downloadAndExtractArtifactAPK(ctx, client, archiveURL, token, filepath.Join(s.dataDir, "agent-src", "cloud-artifacts"))
	if err != nil {
		return "", "", err
	}
	if sigChecksum != "" {
		logLine("已从云端 Artifact 提取 SIGNATURE_CHECKSUM: %s", sigChecksum)
	}
	return apkPath, sigChecksum, nil
}

func setGitHubAuthHeaders(req *http.Request, token string) {
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "PhoneManager-Server/2.2")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
}

func findDispatchedRun(ctx context.Context, client *http.Client, apiBase, repo, token string, since time.Time) (id int64, htmlURL, status, conclusion string, err error) {
	u := fmt.Sprintf("%s/repos/%s/actions/workflows/%s/runs?event=workflow_dispatch&per_page=10", apiBase, repo, cloudBuildWorkflowFile)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return 0, "", "", "", err
	}
	setGitHubAuthHeaders(req, token)

	resp, err := client.Do(req)
	if err != nil {
		return 0, "", "", "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 0, "", "", "", fmt.Errorf("HTTP %d", resp.StatusCode)
	}

	var body struct {
		WorkflowRuns []struct {
			ID         int64  `json:"id"`
			HTMLURL    string `json:"html_url"`
			Status     string `json:"status"`
			Conclusion string `json:"conclusion"`
			CreatedAt  string `json:"created_at"`
		} `json:"workflow_runs"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return 0, "", "", "", err
	}
	for _, r := range body.WorkflowRuns {
		if r.CreatedAt != "" {
			if t, parseErr := time.Parse(time.RFC3339, r.CreatedAt); parseErr == nil && t.Before(since) {
				continue
			}
		}
		return r.ID, r.HTMLURL, r.Status, r.Conclusion, nil
	}
	return 0, "", "", "", nil
}

func pollWorkflowRun(ctx context.Context, client *http.Client, apiBase, repo string, runID int64, token string) (status, conclusion, htmlURL string, err error) {
	u := fmt.Sprintf("%s/repos/%s/actions/runs/%d", apiBase, repo, runID)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return "", "", "", err
	}
	setGitHubAuthHeaders(req, token)

	resp, err := client.Do(req)
	if err != nil {
		return "", "", "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", "", "", fmt.Errorf("HTTP %d", resp.StatusCode)
	}

	var body struct {
		Status     string `json:"status"`
		Conclusion string `json:"conclusion"`
		HTMLURL    string `json:"html_url"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return "", "", "", err
	}
	return body.Status, body.Conclusion, body.HTMLURL, nil
}

func findCloudBuildArtifactURL(ctx context.Context, client *http.Client, apiBase, repo string, runID int64, expectedName, token string) (string, error) {
	urls := []string{
		fmt.Sprintf("%s/repos/%s/actions/runs/%d/artifacts", apiBase, repo, runID),
		fmt.Sprintf("%s/repos/%s/actions/artifacts?name=%s", apiBase, repo, expectedName),
	}
	for _, u := range urls {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if err != nil {
			continue
		}
		setGitHubAuthHeaders(req, token)
		resp, err := client.Do(req)
		if err != nil {
			continue
		}
		var body struct {
			Artifacts []struct {
				Name               string `json:"name"`
				ArchiveDownloadURL string `json:"archive_download_url"`
				Expired            bool   `json:"expired"`
			} `json:"artifacts"`
		}
		decErr := json.NewDecoder(resp.Body).Decode(&body)
		status := resp.StatusCode
		_ = resp.Body.Close()
		if status != http.StatusOK || decErr != nil {
			continue
		}
		for _, a := range body.Artifacts {
			if a.Expired || a.ArchiveDownloadURL == "" {
				continue
			}
			if a.Name == expectedName {
				return a.ArchiveDownloadURL, nil
			}
		}
		for _, a := range body.Artifacts {
			if !a.Expired && a.ArchiveDownloadURL != "" && strings.HasPrefix(a.Name, "agent-source-build-") {
				return a.ArchiveDownloadURL, nil
			}
		}
	}
	return "", fmt.Errorf("未在 GitHub Actions Run #%d 中找到构建产物 %s", runID, expectedName)
}

func downloadAndExtractArtifactAPK(ctx context.Context, client *http.Client, archiveURL, token, workDir string) (apkPath string, sigChecksum string, err error) {
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		return "", "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, archiveURL, nil)
	if err != nil {
		return "", "", err
	}
	setGitHubAuthHeaders(req, token)

	resp, err := client.Do(req)
	if err != nil {
		return "", "", fmt.Errorf("下载 Artifact ZIP 失败: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", "", fmt.Errorf("下载 Artifact ZIP 返回 HTTP %d", resp.StatusCode)
	}

	zipBytes, err := io.ReadAll(io.LimitReader(resp.Body, 100<<20))
	if err != nil {
		return "", "", fmt.Errorf("读取 Artifact ZIP 失败: %w", err)
	}
	zr, err := zip.NewReader(bytes.NewReader(zipBytes), int64(len(zipBytes)))
	if err != nil {
		return "", "", fmt.Errorf("解压 Artifact ZIP 失败: %w", err)
	}

	for _, f := range zr.File {
		lower := strings.ToLower(filepath.Base(f.Name))
		if strings.HasSuffix(lower, ".apk") && apkPath == "" {
			rc, oErr := f.Open()
			if oErr != nil {
				return "", "", oErr
			}
			outPath := filepath.Join(workDir, fmt.Sprintf("cloud-%d-%s", time.Now().UnixNano(), sanitizeFileName(f.Name)))
			outFile, cErr := os.Create(outPath)
			if cErr != nil {
				_ = rc.Close()
				return "", "", cErr
			}
			_, cpErr := io.Copy(outFile, rc)
			_ = outFile.Close()
			_ = rc.Close()
			if cpErr != nil {
				_ = os.Remove(outPath)
				return "", "", cpErr
			}
			apkPath = outPath
		} else if (lower == "android-signature-info.txt" || (strings.Contains(lower, "signature") && strings.HasSuffix(lower, ".txt"))) && sigChecksum == "" {
			rc, oErr := f.Open()
			if oErr == nil {
				raw, _ := io.ReadAll(io.LimitReader(rc, 64*1024))
				_ = rc.Close()
				sigChecksum = ExtractSignatureChecksum(string(raw))
			}
		}
	}

	if apkPath == "" {
		return "", "", errors.New("云端 Artifact ZIP 中未包含 .apk 文件")
	}
	return apkPath, sigChecksum, nil
}
