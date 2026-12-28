package ota

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/phonemanager/phonemanager-server/internal/model"
	"gorm.io/gorm/clause"
)

const (
	settingKeySourceBuild = "ota.source_build.config"
	maxBuildLogBytes      = 512 * 1024 // 512 KiB per task log cap
)

// SourceBuildConfig persists Agent source auto-sync and dual-engine compilation settings in system_settings.
type SourceBuildConfig struct {
	Enabled              bool       `json:"enabled"`
	Engine               string     `json:"engine"` // auto | local | github_actions
	Repo                 string     `json:"repo"`
	Branch               string     `json:"branch"`
	WatchPath            string     `json:"watchPath"`
	PollIntervalMinutes  int        `json:"pollIntervalMinutes"`
	TargetChannel        string     `json:"targetChannel"` // beta | stable
	AutoActivate         bool       `json:"autoActivate"`
	AutoPushUpgrade      bool       `json:"autoPushUpgrade"`
	EmbedServerURLMode   string     `json:"embedServerUrlMode"` // empty | external_url | custom
	CustomServerURL      string     `json:"customServerUrl"`
	EmbedEnrollmentToken string     `json:"embedEnrollmentToken"`
	WebhookSecret        string     `json:"webhookSecret,omitempty"`
	HasWebhookSecret     bool       `json:"hasWebhookSecret"`
	ClearWebhookSecret   bool       `json:"clearWebhookSecret,omitempty"`
	LastCheckedAt        *time.Time `json:"lastCheckedAt,omitempty"`
	LastBuiltCommit      string     `json:"lastBuiltCommit"`
	LastBuildStatus      string     `json:"lastBuildStatus"`
	LastBuildMessage     string     `json:"lastBuildMessage"`
}

// BuildEnvStatus reports detected local Android SDK / JDK / Git / Keystore and cloud Actions readiness.
type BuildEnvStatus struct {
	LocalReady                bool     `json:"localReady"`
	CloudReady                bool     `json:"cloudReady"`
	RecommendedEngine         string   `json:"recommendedEngine"` // local | github_actions | none
	JavaPath                  string   `json:"javaPath"`
	JavaHome                  string   `json:"javaHome"`
	JavaVersion               string   `json:"javaVersion"`
	AndroidSdkDir             string   `json:"androidSdkDir"`
	GitPath                   string   `json:"gitPath"`
	ApksignerPath             string   `json:"apksignerPath"`
	HasGitHubToken            bool     `json:"hasGitHubToken"`
	KeystoreConfigured        bool     `json:"keystoreConfigured"`
	KeystoreAlias             string   `json:"keystoreAlias"`
	KeystoreSignatureChecksum string   `json:"keystoreSignatureChecksum"`
	Notes                     []string `json:"notes"`
}

// SourceBuildTriggerRequest controls manual, scheduled, or webhook build triggers.
type SourceBuildTriggerRequest struct {
	TriggerType   string `json:"triggerType"` // manual | scheduled | webhook
	TriggerBy     string `json:"triggerBy"`
	Force         bool   `json:"force"`
	Branch        string `json:"branch"`
	TargetChannel string `json:"targetChannel"` // beta | stable
	Engine        string `json:"engine"`        // auto | local | github_actions
	CommitSHA     string `json:"commitSha"`
	CommitMessage string `json:"commitMessage"`
	SyncWait      bool   `json:"-"` // internal helper for synchronous tests
}

// SourceBuildTriggerResult is returned immediately when a source build check or task starts.
type SourceBuildTriggerResult struct {
	Triggered bool                  `json:"triggered"`
	Skipped   bool                  `json:"skipped"`
	Reason    string                `json:"reason,omitempty"`
	CommitSHA string                `json:"commitSha,omitempty"`
	Task      *model.AgentBuildTask `json:"task,omitempty"`
}

type activeBuildHandle struct {
	mu     sync.Mutex
	cancel context.CancelFunc
	buf    bytes.Buffer
}

func (h *activeBuildHandle) appendLine(line string) {
	if h == nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.buf.Len() >= maxBuildLogBytes {
		return
	}
	h.buf.WriteString(line)
	if !strings.HasSuffix(line, "\n") {
		h.buf.WriteByte('\n')
	}
}

func (h *activeBuildHandle) snapshot() string {
	if h == nil {
		return ""
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.buf.String()
}

// DefaultSourceBuildConfig returns safe Stage 3 defaults (disabled until admin enables or manually triggers).
func DefaultSourceBuildConfig(defaultRepo string) SourceBuildConfig {
	repo := strings.TrimSpace(defaultRepo)
	if repo == "" {
		repo = DefaultGitHubRepo
	}
	return SourceBuildConfig{
		Enabled:             false,
		Engine:              "auto",
		Repo:                repo,
		Branch:              "main",
		WatchPath:           "android",
		PollIntervalMinutes: 15,
		TargetChannel:       "beta",
		AutoActivate:        true,
		AutoPushUpgrade:     true,
		EmbedServerURLMode:  "empty",
	}
}

func (s *Service) getSourceBuildConfigRaw() SourceBuildConfig {
	cfg := DefaultSourceBuildConfig(s.defaultRepo)
	var setting model.SystemSetting
	if err := s.db.Where(model.SystemSetting{Key: settingKeySourceBuild}).First(&setting).Error; err == nil && setting.Value != "" {
		_ = json.Unmarshal([]byte(setting.Value), &cfg)
	}
	if strings.TrimSpace(cfg.Repo) == "" {
		cfg.Repo = DefaultGitHubRepo
	}
	if strings.TrimSpace(cfg.Branch) == "" {
		cfg.Branch = "main"
	}
	if strings.TrimSpace(cfg.WatchPath) == "" {
		cfg.WatchPath = "android"
	}
	if cfg.Engine != "auto" && cfg.Engine != "local" && cfg.Engine != "github_actions" {
		cfg.Engine = "auto"
	}
	if cfg.TargetChannel != "beta" && cfg.TargetChannel != "stable" {
		cfg.TargetChannel = "beta"
	}
	if cfg.EmbedServerURLMode != "empty" && cfg.EmbedServerURLMode != "external_url" && cfg.EmbedServerURLMode != "custom" {
		cfg.EmbedServerURLMode = "empty"
	}
	if cfg.PollIntervalMinutes < 5 {
		cfg.PollIntervalMinutes = 5
	}
	if cfg.PollIntervalMinutes > 1440 {
		cfg.PollIntervalMinutes = 1440
	}
	cfg.HasWebhookSecret = strings.TrimSpace(cfg.WebhookSecret) != ""
	cfg.ClearWebhookSecret = false
	return cfg
}

// GetSourceBuildConfig returns SourceBuildConfig with WebhookSecret masked.
func (s *Service) GetSourceBuildConfig() SourceBuildConfig {
	cfg := s.getSourceBuildConfigRaw()
	cfg.HasWebhookSecret = strings.TrimSpace(cfg.WebhookSecret) != ""
	cfg.WebhookSecret = ""
	return cfg
}

// GetSourceBuildWebhookSecret returns the raw configured webhook secret for HMAC-SHA256 verification.
func (s *Service) GetSourceBuildWebhookSecret() string {
	return strings.TrimSpace(s.getSourceBuildConfigRaw().WebhookSecret)
}

// SaveSourceBuildConfig persists SourceBuildConfig (preserving existing webhookSecret when omitted).
func (s *Service) SaveSourceBuildConfig(incoming SourceBuildConfig) (SourceBuildConfig, error) {
	existing := s.getSourceBuildConfigRaw()

	if incoming.ClearWebhookSecret {
		incoming.WebhookSecret = ""
	} else if strings.TrimSpace(incoming.WebhookSecret) == "" || incoming.WebhookSecret == "********" {
		incoming.WebhookSecret = existing.WebhookSecret
	} else {
		incoming.WebhookSecret = strings.TrimSpace(incoming.WebhookSecret)
	}
	incoming.ClearWebhookSecret = false

	if strings.TrimSpace(incoming.Repo) == "" {
		incoming.Repo = DefaultGitHubRepo
	} else {
		incoming.Repo = strings.TrimSpace(incoming.Repo)
	}
	if strings.TrimSpace(incoming.Branch) == "" {
		incoming.Branch = "main"
	} else {
		incoming.Branch = strings.TrimSpace(incoming.Branch)
	}
	incoming.WatchPath = strings.Trim(strings.TrimSpace(incoming.WatchPath), "/")
	if incoming.WatchPath == "" {
		incoming.WatchPath = "android"
	}
	if incoming.Engine != "auto" && incoming.Engine != "local" && incoming.Engine != "github_actions" {
		incoming.Engine = "auto"
	}
	if incoming.TargetChannel != "beta" && incoming.TargetChannel != "stable" {
		incoming.TargetChannel = "beta"
	}
	if incoming.EmbedServerURLMode != "empty" && incoming.EmbedServerURLMode != "external_url" && incoming.EmbedServerURLMode != "custom" {
		incoming.EmbedServerURLMode = "empty"
	}
	if incoming.PollIntervalMinutes < 5 {
		incoming.PollIntervalMinutes = 5
	}
	if incoming.PollIntervalMinutes > 1440 {
		incoming.PollIntervalMinutes = 1440
	}
	incoming.CustomServerURL = strings.TrimSpace(incoming.CustomServerURL)
	incoming.EmbedEnrollmentToken = strings.TrimSpace(incoming.EmbedEnrollmentToken)

	// Preserve runtime status fields
	incoming.LastCheckedAt = existing.LastCheckedAt
	incoming.LastBuiltCommit = existing.LastBuiltCommit
	incoming.LastBuildStatus = existing.LastBuildStatus
	incoming.LastBuildMessage = existing.LastBuildMessage

	if err := s.persistSourceBuildConfig(incoming); err != nil {
		return s.GetSourceBuildConfig(), err
	}
	return s.GetSourceBuildConfig(), nil
}

func (s *Service) persistSourceBuildConfig(cfg SourceBuildConfig) error {
	cfg.HasWebhookSecret = strings.TrimSpace(cfg.WebhookSecret) != ""
	cfg.ClearWebhookSecret = false
	raw, err := json.Marshal(cfg)
	if err != nil {
		return err
	}
	setting := model.SystemSetting{
		Key:         settingKeySourceBuild,
		Value:       string(raw),
		Description: "Android Agent 源码自动同步与双引擎编译配置",
		UpdatedAt:   time.Now().UTC(),
	}
	return s.db.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "key"}},
		DoUpdates: clause.AssignmentColumns([]string{"value", "description", "updated_at"}),
	}).Create(&setting).Error
}

func (s *Service) updateSourceBuildStatus(commitSHA, status, message string, updateBuiltCommit bool) {
	cfg := s.getSourceBuildConfigRaw()
	now := time.Now().UTC()
	cfg.LastCheckedAt = &now
	if updateBuiltCommit && commitSHA != "" {
		cfg.LastBuiltCommit = commitSHA
	}
	if status != "" {
		cfg.LastBuildStatus = status
	}
	if message != "" {
		cfg.LastBuildMessage = message
	}
	_ = s.persistSourceBuildConfig(cfg)
}

// ======================== Environment Detection ========================

func (s *Service) DetectBuildEnvironment() BuildEnvStatus {
	javaHome, javaBin, javaVer := detectJavaHomeAndBin()
	sdkDir := detectAndroidSDKDir()
	gitPath := detectGitPath()
	apksignerPath := detectApksignerPath(sdkDir)

	autoCfg := s.getAutomationConfigRaw()
	hasToken := strings.TrimSpace(autoCfg.GitHubToken) != ""
	ksInfo := s.GetKeystoreInfo()

	localReady := javaHome != "" && sdkDir != ""
	cloudReady := hasToken

	recEngine := "none"
	switch {
	case localReady:
		recEngine = "local"
	case cloudReady:
		recEngine = "github_actions"
	}

	var notes []string
	if localReady {
		if gitPath != "" {
			notes = append(notes, "本地直编环境已就绪（JDK + Android SDK + Git），支持秒级增量拉取与 Gradle 缓存复用")
		} else {
			notes = append(notes, "本地直编环境已就绪（JDK + Android SDK），未检测到 git 将自动使用 GitHub Tarball 拉取源码")
		}
	} else {
		if javaHome == "" {
			notes = append(notes, "未检测到本机 JDK 17+（可安装 JDK / Android Studio，或使用 Dockerfile.builder 镜像）")
		}
		if sdkDir == "" {
			notes = append(notes, "未检测到本机 Android SDK（可设置 ANDROID_HOME 或部署 Dockerfile.builder 镜像）")
		}
	}
	if cloudReady {
		notes = append(notes, "GitHub Actions 云端编译兜底已就绪（已配置 GitHub PAT，可触发 build-agent-source.yml）")
	} else {
		notes = append(notes, "如需在轻量容器中使用 GitHub Actions 云端编译兜底，请在「GitHub 自动同步」中配置带 repo/actions:write 权限的 PAT")
	}
	if ksInfo.Configured {
		notes = append(notes, fmt.Sprintf("企业固定签名密钥已托管 (alias=%s)，可保障覆盖升级与企业二维码扫码签名一致", ksInfo.Alias))
	} else {
		notes = append(notes, "尚未托管企业签名密钥（本地直编将暂用 debug 签名；生产环境强烈建议点击「签名密钥管理」一键生成或上传固定 Keystore）")
	}

	return BuildEnvStatus{
		LocalReady:                localReady,
		CloudReady:                cloudReady,
		RecommendedEngine:         recEngine,
		JavaPath:                  javaBin,
		JavaHome:                  javaHome,
		JavaVersion:               javaVer,
		AndroidSdkDir:             sdkDir,
		GitPath:                   gitPath,
		ApksignerPath:             apksignerPath,
		HasGitHubToken:            hasToken,
		KeystoreConfigured:        ksInfo.Configured,
		KeystoreAlias:             ksInfo.Alias,
		KeystoreSignatureChecksum: ksInfo.SignatureChecksum,
		Notes:                     notes,
	}
}

func javaExeName() string {
	if runtime.GOOS == "windows" {
		return "java.exe"
	}
	return "java"
}

func detectJavaHomeAndBin() (string, string, string) {
	exe := javaExeName()
	checkHome := func(dir string) (string, string, bool) {
		dir = strings.TrimSpace(dir)
		if dir == "" {
			return "", "", false
		}
		bin := filepath.Join(dir, "bin", exe)
		if fi, err := os.Stat(bin); err == nil && !fi.IsDir() {
			return dir, bin, true
		}
		return "", "", false
	}

	seenBins := make(map[string]bool)
	var fallbackHome, fallbackBin, fallbackVer string
	var fallbackMajor int

	consider := func(home, bin string) (ideal bool, ver string) {
		normKey := bin
		if resolved, err := filepath.EvalSymlinks(bin); err == nil && resolved != "" {
			normKey = resolved
		}
		if runtime.GOOS == "windows" {
			normKey = strings.ToLower(filepath.Clean(normKey))
		} else {
			normKey = filepath.Clean(normKey)
		}
		if seenBins[normKey] {
			return false, ""
		}
		seenBins[normKey] = true

		ver = probeJavaVersion(bin)
		major := ParseJavaMajorVersion(ver)
		// JDK 17..23 is the sweet spot for Android Gradle 8.x / AGP 8.7+ and avoids JEP-472 JNI restrictions.
		if major >= 17 && major <= 23 {
			return true, ver
		}
		if fallbackHome == "" || (fallbackMajor < 17 && major >= 17) {
			fallbackHome, fallbackBin, fallbackVer, fallbackMajor = home, bin, ver, major
		}
		return false, ver
	}

	if h, b, ok := checkHome(os.Getenv("JAVA_HOME")); ok {
		if ideal, ver := consider(h, b); ideal {
			return h, b, ver
		}
	}

	var candidates []string
	for _, envKey := range []string{"JAVA_HOME_21_X64", "JAVA_HOME_21_ARM64", "JAVA_HOME_17_X64", "JAVA_HOME_17_ARM64"} {
		if v := strings.TrimSpace(os.Getenv(envKey)); v != "" {
			candidates = append(candidates, v)
		}
	}
	if runtime.GOOS == "windows" {
		candidates = append(candidates,
			`C:\Program Files\Android\Android Studio\jbr`,
			`C:\Program Files\Android\Android Studio\jre`,
		)
		for _, base := range []string{`C:\Program Files\Java`, `C:\Program Files\Eclipse Adoptium`, `C:\Program Files\Microsoft`} {
			if entries, err := os.ReadDir(base); err == nil {
				// Sort descending so newer JDK versions (e.g. jdk-21, jdk-17) win first
				names := make([]string, 0, len(entries))
				for _, e := range entries {
					if e.IsDir() {
						names = append(names, e.Name())
					}
				}
				sort.Sort(sort.Reverse(sort.StringSlice(names)))
				for _, n := range names {
					candidates = append(candidates, filepath.Join(base, n))
				}
			}
		}
	} else {
		candidates = append(candidates,
			"/opt/java/openjdk",
			"/usr/lib/jvm/temurin-21-jdk-amd64",
			"/usr/lib/jvm/temurin-21-jdk-arm64",
			"/usr/lib/jvm/java-21-openjdk-amd64",
			"/usr/lib/jvm/java-21-openjdk-arm64",
			"/usr/lib/jvm/temurin-17-jdk-amd64",
			"/usr/lib/jvm/temurin-17-jdk-arm64",
			"/usr/lib/jvm/java-17-openjdk-amd64",
			"/usr/lib/jvm/java-17-openjdk-arm64",
			"/usr/lib/jvm/default-java",
		)
		if entries, err := os.ReadDir("/usr/lib/jvm"); err == nil {
			for _, e := range entries {
				if e.IsDir() {
					candidates = append(candidates, filepath.Join("/usr/lib/jvm", e.Name()))
				}
			}
		}
	}

	for _, c := range candidates {
		if h, b, ok := checkHome(c); ok {
			if ideal, ver := consider(h, b); ideal {
				return h, b, ver
			}
		}
	}

	if bin, err := exec.LookPath(exe); err == nil {
		resolved, rErr := filepath.EvalSymlinks(bin)
		if rErr == nil {
			bin = resolved
		}
		home := filepath.Dir(filepath.Dir(bin))
		if ideal, ver := consider(home, bin); ideal {
			return home, bin, ver
		}
	}
	return fallbackHome, fallbackBin, fallbackVer
}

var reJavaMajorVersion = regexp.MustCompile(`(?i)(?:version\s+"|(?:openjdk|java)\s+)(\d+)(?:\.(\d+))?`)

// ParseJavaMajorVersion extracts the Java major version number (e.g. 8, 17, 21, 25) from `java -version` output.
func ParseJavaMajorVersion(versionOutput string) int {
	m := reJavaMajorVersion.FindStringSubmatch(versionOutput)
	if len(m) < 2 {
		return 0
	}
	first, err := strconv.Atoi(m[1])
	if err != nil {
		return 0
	}
	if first == 1 && len(m) >= 3 && m[2] != "" {
		if second, err2 := strconv.Atoi(m[2]); err2 == nil {
			return second
		}
	}
	return first
}

func probeJavaVersion(javaBin string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, javaBin, "-version").CombinedOutput()
	if err != nil && len(out) == 0 {
		return ""
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	for _, rawLine := range lines {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		lower := strings.ToLower(line)
		if strings.HasPrefix(lower, "note: picked up ") || strings.HasPrefix(lower, "picked up ") {
			continue
		}
		if ParseJavaMajorVersion(line) > 0 {
			return line
		}
	}
	if len(lines) > 0 {
		return strings.TrimSpace(lines[0])
	}
	return ""
}

// ApksignerCommandEnv builds a clean process environment for invoking Android SDK apksigner.
// It pins JAVA_HOME, ANDROID_JAVA_HOME, and PATH when javaHome is provided, and appends
// `--enable-native-access=ALL-UNNAMED` to JDK_JAVA_OPTIONS on JDK 22+ so Conscrypt JNI inside
// Android Build-Tools 37+ apksigner.jar neither emits JEP-472 restricted-method warnings nor gets
// blocked on future JDK releases.
func ApksignerCommandEnv(javaHome, javaVersion string) []string {
	javaHome = strings.TrimSpace(javaHome)
	ver := strings.TrimSpace(javaVersion)
	if ver == "" {
		if javaHome != "" {
			cand := filepath.Join(javaHome, "bin", javaExeName())
			if fi, err := os.Stat(cand); err == nil && !fi.IsDir() {
				ver = probeJavaVersion(cand)
			}
		} else if bin, err := exec.LookPath(javaExeName()); err == nil {
			ver = probeJavaVersion(bin)
		}
	}

	jdkOpts := strings.TrimSpace(os.Getenv("JDK_JAVA_OPTIONS"))
	if ParseJavaMajorVersion(ver) >= 22 && !strings.Contains(jdkOpts, "--enable-native-access") {
		if jdkOpts == "" {
			jdkOpts = "--enable-native-access=ALL-UNNAMED"
		} else {
			jdkOpts += " --enable-native-access=ALL-UNNAMED"
		}
	}

	dropKeys := []string{"JDK_JAVA_OPTIONS"}
	if javaHome != "" {
		dropKeys = append(dropKeys, "JAVA_HOME", "ANDROID_JAVA_HOME", "PATH")
	}
	env := filterEnv(os.Environ(), dropKeys...)
	if javaHome != "" {
		env = append(env,
			"JAVA_HOME="+javaHome,
			"ANDROID_JAVA_HOME="+javaHome,
			"PATH="+filepath.Join(javaHome, "bin")+string(os.PathListSeparator)+os.Getenv("PATH"),
		)
	}
	if jdkOpts != "" {
		env = append(env, "JDK_JAVA_OPTIONS="+jdkOpts)
	}
	return env
}

func detectAndroidSDKDir() string {
	var candidates []string
	for _, envName := range []string{"ANDROID_HOME", "ANDROID_SDK_ROOT"} {
		if v := strings.TrimSpace(os.Getenv(envName)); v != "" {
			candidates = append(candidates, v)
		}
	}
	if runtime.GOOS == "windows" {
		if localApp := os.Getenv("LOCALAPPDATA"); localApp != "" {
			candidates = append(candidates, filepath.Join(localApp, "Android", "Sdk"))
		}
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			candidates = append(candidates, filepath.Join(home, "AppData", "Local", "Android", "Sdk"))
		}
		candidates = append(candidates, `C:\Android\Sdk`)
	} else {
		candidates = append(candidates, "/opt/android-sdk")
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			candidates = append(candidates,
				filepath.Join(home, "Android", "Sdk"),
				filepath.Join(home, "Library", "Android", "sdk"),
			)
		}
	}

	for _, dir := range candidates {
		if dir == "" {
			continue
		}
		if fi, err := os.Stat(filepath.Join(dir, "platforms")); err == nil && fi.IsDir() {
			return dir
		}
		if fi, err := os.Stat(filepath.Join(dir, "build-tools")); err == nil && fi.IsDir() {
			return dir
		}
	}
	return ""
}

func detectGitPath() string {
	if p, err := exec.LookPath("git"); err == nil {
		return p
	}
	if runtime.GOOS == "windows" {
		for _, c := range []string{`C:\Program Files\Git\cmd\git.exe`, `C:\Program Files\Git\bin\git.exe`} {
			if fi, err := os.Stat(c); err == nil && !fi.IsDir() {
				return c
			}
		}
	}
	return ""
}

func detectApksignerPath(sdkDir string) string {
	exe := "apksigner"
	if runtime.GOOS == "windows" {
		exe = "apksigner.bat"
	}
	if sdkDir != "" {
		btDir := filepath.Join(sdkDir, "build-tools")
		if entries, err := os.ReadDir(btDir); err == nil {
			names := make([]string, 0, len(entries))
			for _, e := range entries {
				if e.IsDir() {
					names = append(names, e.Name())
				}
			}
			sort.Sort(sort.Reverse(sort.StringSlice(names)))
			for _, n := range names {
				cand := filepath.Join(btDir, n, exe)
				if fi, err := os.Stat(cand); err == nil && !fi.IsDir() {
					return cand
				}
			}
		}
	}
	if p, err := exec.LookPath(exe); err == nil {
		return p
	}
	return ""
}

// ======================== Commit Checking & Version Bumping ========================

// CheckRemoteAndroidCommit queries GitHub Commits API for the newest commit touching watchPath on branch.
func CheckRemoteAndroidCommit(ctx context.Context, repo, branch, watchPath, token, apiBase string) (sha string, shortMsg string, err error) {
	repo = strings.TrimSpace(repo)
	if repo == "" {
		repo = DefaultGitHubRepo
	}
	branch = strings.TrimSpace(branch)
	if branch == "" {
		branch = "main"
	}
	watchPath = strings.Trim(strings.TrimSpace(watchPath), "/")
	if watchPath == "" {
		watchPath = "android"
	}
	apiBase = strings.TrimRight(strings.TrimSpace(apiBase), "/")
	if apiBase == "" {
		apiBase = DefaultGitHubAPIBase
	}

	reqURL := fmt.Sprintf("%s/repos/%s/commits?sha=%s&path=%s&per_page=1", apiBase, repo, branch, watchPath)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, reqURL, nil)
	if err != nil {
		return "", "", err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "PhoneManager-Server/2.2")
	if strings.TrimSpace(token) != "" {
		req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(token))
	}

	client := &http.Client{Timeout: 20 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return "", "", fmt.Errorf("查询 GitHub Commits 失败: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return "", "", fmt.Errorf("GitHub Commits API 返回 HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	var items []struct {
		SHA    string `json:"sha"`
		Commit struct {
			Message string `json:"message"`
		} `json:"commit"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&items); err != nil {
		return "", "", fmt.Errorf("解析 GitHub Commits 响应失败: %w", err)
	}
	if len(items) == 0 || strings.TrimSpace(items[0].SHA) == "" {
		return "", "", fmt.Errorf("分支 %s 的目录 %s 下未找到任何提交记录", branch, watchPath)
	}

	msg := strings.TrimSpace(items[0].Commit.Message)
	if idx := strings.IndexByte(msg, '\n'); idx >= 0 {
		msg = strings.TrimSpace(msg[:idx])
	}
	if len(msg) > 200 {
		msg = msg[:200]
	}
	return strings.TrimSpace(items[0].SHA), msg, nil
}

var (
	reDirectVerCode   = regexp.MustCompile(`(?m)^\s*versionCode\s*=\s*(\d+)`)
	reDirectVerName   = regexp.MustCompile(`(?m)^\s*versionName\s*=\s*"([^"]+)"`)
	reFallbackVerCode = regexp.MustCompile(`(?s)propVersionCode.*?:\s*(\d+)`)
	reFallbackVerName = regexp.MustCompile(`(?s)propVersionName.*?:\s*"([^"]+)"`)
)

// ParseGradleDefaultVersion reads the fallback versionCode and versionName from android/app/build.gradle.kts.
func ParseGradleDefaultVersion(gradleFilePath string) (versionCode int, versionName string) {
	if strings.TrimSpace(gradleFilePath) == "" {
		return 0, ""
	}
	rawBytes, err := os.ReadFile(gradleFilePath)
	if err != nil {
		return 0, ""
	}
	text := string(rawBytes)
	if m := reDirectVerCode.FindStringSubmatch(text); len(m) >= 2 {
		versionCode, _ = strconv.Atoi(m[1])
	} else if m := reFallbackVerCode.FindStringSubmatch(text); len(m) >= 2 {
		versionCode, _ = strconv.Atoi(m[1])
	}
	if m := reDirectVerName.FindStringSubmatch(text); len(m) >= 2 {
		versionName = strings.TrimSpace(m[1])
	} else if m := reFallbackVerName.FindStringSubmatch(text); len(m) >= 2 {
		versionName = strings.TrimSpace(m[1])
	}
	return versionCode, versionName
}

// ComputeNextVersion guarantees strictly monotonically increasing versionCode across source builds
// so Android never rejects an OTA upgrade due to unchanged versionCode in build.gradle.kts.
func (s *Service) ComputeNextVersion(gradleFilePath, pkgName, shortSha string) (nextCode int, nextName string) {
	if strings.TrimSpace(pkgName) == "" {
		pkgName = AgentPackageName
	}

	srcCode, srcName := ParseGradleDefaultVersion(gradleFilePath)
	if srcCode <= 0 {
		srcCode = 20000
	}

	var maxRow model.ApkRelease
	var dbMaxCode int
	var dbLatestName string
	if err := s.db.Where("package_name = ?", pkgName).Order("version_code DESC").First(&maxRow).Error; err == nil {
		dbMaxCode = maxRow.VersionCode
		dbLatestName = maxRow.VersionName
	}

	var maxDev model.Device
	var devMaxCode int
	if pkgName == AgentPackageName {
		if err := s.db.Where("status >= 0 AND agent_version_code > 0").Order("agent_version_code DESC").First(&maxDev).Error; err == nil {
			devMaxCode = maxDev.AgentVersionCode
		}
	}

	nextCode = srcCode
	if dbMaxCode >= nextCode {
		nextCode = dbMaxCode + 1
	}
	if devMaxCode >= nextCode {
		nextCode = devMaxCode + 1
	}

	baseName := strings.TrimSpace(srcName)
	if baseName == "" {
		baseName = strings.TrimSpace(dbLatestName)
	}
	if idx := strings.Index(baseName, "-dev."); idx > 0 {
		baseName = baseName[:idx]
	}
	if baseName == "" {
		baseName = "2.1.0"
	}

	shortSha = strings.TrimSpace(shortSha)
	if len(shortSha) > 7 {
		shortSha = shortSha[:7]
	}
	if shortSha != "" {
		nextName = fmt.Sprintf("%s-dev.%s", baseName, shortSha)
	} else {
		nextName = fmt.Sprintf("%s-dev.%d", baseName, nextCode)
	}
	return nextCode, nextName
}

// ======================== Build Task Management & Trigger ========================

func (s *Service) ListBuildTasks(page, pageSize int) ([]model.AgentBuildTask, int64) {
	if page <= 0 {
		page = 1
	}
	if pageSize <= 0 {
		pageSize = 20
	}
	var total int64
	s.db.Model(&model.AgentBuildTask{}).Count(&total)

	var list []model.AgentBuildTask
	s.db.Model(&model.AgentBuildTask{}).
		Omit("log_text").
		Order("id DESC").
		Limit(pageSize).
		Offset((page - 1) * pageSize).
		Find(&list)
	return list, total
}

func (s *Service) GetBuildTask(id uint) (*model.AgentBuildTask, error) {
	var task model.AgentBuildTask
	if err := s.db.First(&task, id).Error; err != nil {
		return nil, err
	}
	s.buildMu.Lock()
	handle := s.activeBuilds[id]
	s.buildMu.Unlock()
	if handle != nil {
		if live := handle.snapshot(); len(live) > len(task.LogText) {
			task.LogText = live
		}
	}
	return &task, nil
}

// CancelBuild cancels an in-flight local or cloud build task.
func (s *Service) CancelBuild(taskID uint) error {
	s.buildMu.Lock()
	handle := s.activeBuilds[taskID]
	s.buildMu.Unlock()

	if handle != nil {
		handle.appendLine("\n[PhoneManager] 收到管理员中止指令，正在终止编译任务...")
		handle.cancel()
		return nil
	}

	var task model.AgentBuildTask
	if err := s.db.First(&task, taskID).Error; err != nil {
		return errors.New("构建任务不存在")
	}
	if task.Status == "success" || task.Status == "failed" || task.Status == "cancelled" {
		return errors.New("任务已结束，无需中止")
	}
	now := time.Now().UTC()
	_ = s.db.Model(&task).Updates(map[string]any{
		"status":        "cancelled",
		"stage_message": "任务已中止",
		"finished_at":   now,
	}).Error
	return nil
}

// PollSourceBuild runs one scheduled check of the remote android/ path and starts a build if changed.
func (s *Service) PollSourceBuild(ctx context.Context, baseURL string) (*SourceBuildTriggerResult, error) {
	cfg := s.getSourceBuildConfigRaw()
	if !cfg.Enabled {
		return &SourceBuildTriggerResult{Skipped: true, Reason: "disabled"}, nil
	}
	return s.TriggerSourceBuild(ctx, SourceBuildTriggerRequest{
		TriggerType: "scheduled",
		TriggerBy:   "scheduler",
		Force:       false,
	}, baseURL)
}

// TriggerSourceBuild checks for new android/ commits (unless Force=true with known commit) and launches
// a single-flight background compilation via the selected local or github_actions engine.
func (s *Service) TriggerSourceBuild(ctx context.Context, req SourceBuildTriggerRequest, baseURL string) (*SourceBuildTriggerResult, error) {
	cfg := s.getSourceBuildConfigRaw()
	autoCfg := s.getAutomationConfigRaw()

	if strings.TrimSpace(req.Branch) != "" {
		cfg.Branch = strings.TrimSpace(req.Branch)
	}
	if req.TargetChannel == "beta" || req.TargetChannel == "stable" {
		cfg.TargetChannel = req.TargetChannel
	}
	if req.Engine == "auto" || req.Engine == "local" || req.Engine == "github_actions" {
		cfg.Engine = req.Engine
	}
	if strings.TrimSpace(req.TriggerType) == "" {
		req.TriggerType = "manual"
	}
	if strings.TrimSpace(req.TriggerBy) == "" {
		req.TriggerBy = "admin"
	}
	if baseURL == "" {
		baseURL = s.getExternalURL()
	}

	// Single-flight guard
	s.buildMu.Lock()
	if s.runningTaskID != 0 {
		runningID := s.runningTaskID
		s.buildMu.Unlock()
		if req.TriggerType == "scheduled" {
			return &SourceBuildTriggerResult{Skipped: true, Reason: fmt.Sprintf("build #%d already running", runningID)}, nil
		}
		return nil, fmt.Errorf("已有源码编译任务 #%d 正在执行，请等待完成或先中止", runningID)
	}
	s.buildMu.Unlock()

	// Resolve engine before launching
	env := s.DetectBuildEnvironment()
	chosenEngine := cfg.Engine
	if chosenEngine == "auto" {
		if s.localBuildHook != nil || env.LocalReady {
			chosenEngine = "local"
		} else if env.CloudReady {
			chosenEngine = "github_actions"
		} else {
			return nil, errors.New("当前环境既未检测到本地 JDK/Android SDK，也未配置 GitHub PAT，无法执行源码编译")
		}
	} else if chosenEngine == "local" && s.localBuildHook == nil && !env.LocalReady {
		return nil, errors.New("本地直编环境未就绪：缺少 JDK 17+ 或 Android SDK（可在「环境自检」查看详情，或切换为「GitHub Actions 云端编译」）")
	} else if chosenEngine == "github_actions" && !env.CloudReady {
		return nil, errors.New("云端编译模式需先在「GitHub 自动同步」中配置带 actions:write 权限的 GitHub PAT")
	}

	// Query remote android/ latest commit if caller did not supply one
	commitSHA := strings.TrimSpace(req.CommitSHA)
	commitMsg := strings.TrimSpace(req.CommitMessage)
	if commitSHA == "" {
		sha, msg, err := CheckRemoteAndroidCommit(ctx, cfg.Repo, cfg.Branch, cfg.WatchPath, autoCfg.GitHubToken, autoCfg.GitHubAPIBase)
		if err != nil {
			s.updateSourceBuildStatus("", "check_failed", err.Error(), false)
			return nil, err
		}
		commitSHA = sha
		commitMsg = msg
	}

	// Incremental check: skip if android/ commit has not changed and not forced
	if !req.Force && cfg.LastBuiltCommit != "" && strings.EqualFold(cfg.LastBuiltCommit, commitSHA) {
		msg := fmt.Sprintf("目录 %s/ 暂无新提交（最新 %s 已编译）", cfg.WatchPath, shortSHA(commitSHA))
		s.updateSourceBuildStatus(commitSHA, "up_to_date", msg, false)
		return &SourceBuildTriggerResult{
			Triggered: false,
			Skipped:   true,
			Reason:    msg,
			CommitSHA: commitSHA,
		}, nil
	}

	// Determine embedServerUrl
	embedURL := ""
	switch cfg.EmbedServerURLMode {
	case "external_url":
		embedURL = strings.TrimRight(baseURL, "/")
	case "custom":
		embedURL = strings.TrimRight(cfg.CustomServerURL, "/")
	default:
		embedURL = ""
	}

	// Re-acquire single-flight lock atomically and create AgentBuildTask
	s.buildMu.Lock()
	if s.runningTaskID != 0 {
		runningID := s.runningTaskID
		s.buildMu.Unlock()
		return nil, fmt.Errorf("已有源码编译任务 #%d 正在执行", runningID)
	}

	now := time.Now().UTC()
	task := model.AgentBuildTask{
		TriggerType:    req.TriggerType,
		TriggerBy:      req.TriggerBy,
		Engine:         chosenEngine,
		Repo:           cfg.Repo,
		Branch:         cfg.Branch,
		CommitSHA:      commitSHA,
		CommitMessage:  commitMsg,
		TargetChannel:  cfg.TargetChannel,
		EmbedServerURL: embedURL,
		Status:         "pending",
		StageMessage:   "任务已入队，准备启动编译",
		StartedAt:      &now,
	}
	if err := s.db.Create(&task).Error; err != nil {
		s.buildMu.Unlock()
		return nil, fmt.Errorf("创建构建任务记录失败: %w", err)
	}

	runCtx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
	handle := &activeBuildHandle{cancel: cancel}
	s.runningTaskID = task.ID
	s.activeBuilds[task.ID] = handle
	s.buildMu.Unlock()

	execFn := func() {
		defer func() {
			cancel()
			s.buildMu.Lock()
			if s.runningTaskID == task.ID {
				s.runningTaskID = 0
			}
			delete(s.activeBuilds, task.ID)
			s.buildMu.Unlock()
		}()
		s.executeSourceBuildTask(runCtx, &task, &cfg, &autoCfg, env, handle, baseURL)
	}

	if req.SyncWait {
		execFn()
		_ = s.db.First(&task, task.ID)
	} else {
		go execFn()
	}

	return &SourceBuildTriggerResult{
		Triggered: true,
		Skipped:   false,
		CommitSHA: commitSHA,
		Task:      &task,
	}, nil
}

func (s *Service) executeSourceBuildTask(
	ctx context.Context,
	task *model.AgentBuildTask,
	cfg *SourceBuildConfig,
	autoCfg *AutomationConfig,
	env BuildEnvStatus,
	handle *activeBuildHandle,
	baseURL string,
) {
	start := time.Now()
	logLine := func(format string, args ...any) {
		ts := time.Now().Format("15:04:05")
		handle.appendLine(fmt.Sprintf("[%s] %s", ts, fmt.Sprintf(format, args...)))
	}

	setStage := func(status, stageMsg string) {
		task.Status = status
		task.StageMessage = stageMsg
		_ = s.db.Model(&model.AgentBuildTask{}).Where("id = ?", task.ID).Updates(map[string]any{
			"status":        status,
			"stage_message": stageMsg,
			"log_text":      handle.snapshot(),
		}).Error
	}

	// Background log flusher every 1.5s while task is running
	flushDone := make(chan struct{})
	go func() {
		ticker := time.NewTicker(1500 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-flushDone:
				return
			case <-ticker.C:
				_ = s.db.Model(&model.AgentBuildTask{}).Where("id = ?", task.ID).
					Update("log_text", handle.snapshot()).Error
			}
		}
	}()
	defer close(flushDone)

	failTask := func(err error) {
		now := time.Now().UTC()
		status := "failed"
		stage := "构建失败"
		if errors.Is(err, context.Canceled) || ctx.Err() == context.Canceled {
			status = "cancelled"
			stage = "构建已中止"
		}
		errMsg := err.Error()
		if len(errMsg) > 490 {
			errMsg = errMsg[:490]
		}
		logLine("ERROR: %s", errMsg)
		_ = s.db.Model(&model.AgentBuildTask{}).Where("id = ?", task.ID).Updates(map[string]any{
			"status":        status,
			"stage_message": stage,
			"error_message": errMsg,
			"duration_ms":   time.Since(start).Milliseconds(),
			"finished_at":   now,
			"log_text":      handle.snapshot(),
		}).Error
		s.updateSourceBuildStatus(task.CommitSHA, status, errMsg, false)
	}

	logLine("启动 Android Agent 源码自动构建任务 #%d | engine=%s | repo=%s@%s | commit=%s",
		task.ID, task.Engine, task.Repo, task.Branch, shortSHA(task.CommitSHA))
	if task.CommitMessage != "" {
		logLine("提交说明: %s", task.CommitMessage)
	}

	var (
		builtAPKPath string
		sigChecksum  string
		buildErr     error
	)

	if task.Engine == "github_actions" {
		builtAPKPath, sigChecksum, buildErr = s.runCloudBuild(ctx, task, cfg, autoCfg, handle, setStage, logLine)
		if builtAPKPath != "" {
			defer os.Remove(builtAPKPath)
		}
	} else {
		builtAPKPath, sigChecksum, buildErr = s.runLocalBuild(ctx, task, cfg, autoCfg, env, handle, setStage, logLine)
	}
	if buildErr != nil {
		failTask(buildErr)
		return
	}

	setStage("importing", "正在校验零 .so 红线、解析 Manifest 并入库 ApkRelease...")
	logLine("产出 APK: %s", builtAPKPath)

	sourceURL := fmt.Sprintf("https://github.com/%s/commit/%s", task.Repo, task.CommitSHA)
	notes := fmt.Sprintf("源码自动构建 (%s@%s)\nCommit: %s\nEngine: %s",
		task.Branch, shortSHA(task.CommitSHA), task.CommitMessage, task.Engine)
	rel, err := s.SaveBuiltAPK(builtAPKPath, BuiltAPKMeta{
		Channel:           task.TargetChannel,
		FileName:          fmt.Sprintf("PhoneManager-Agent-v%s-release.apk", task.VersionName),
		SignatureChecksum: sigChecksum,
		ReleaseNotes:      notes,
		SourceCommit:      task.CommitSHA,
		SourceBranch:      task.Branch,
		SourceURL:         sourceURL,
		BuildTaskID:       task.ID,
		Operator:          "source-build",
	})
	if err != nil {
		failTask(err)
		return
	}
	logLine("已入库 ApkRelease #%d: %s v%s (code=%d, size=%d B, sha256=%s)",
		rel.ID, rel.PackageName, rel.VersionName, rel.VersionCode, rel.FileSize, rel.Sha256[:12])

	autoActivated := false
	autoUpgradeCount := 0
	if cfg.AutoActivate {
		if act, actErr := s.ActivateRelease(rel.ID); actErr == nil {
			rel = act
			autoActivated = true
			logLine("已自动激活为 %s 通道生效版本", rel.Channel)
			if cfg.AutoPushUpgrade {
				created, dispatched := s.TriggerAutoUpgradeForRelease(rel, baseURL)
				autoUpgradeCount = created
				logLine("已触发自动升级派发: 新建任务 %d 台 (立即在线推送 %d 台)", created, dispatched)
			}
		} else {
			logLine("WARN: 自动激活失败: %v", actErr)
		}
	}

	now := time.Now().UTC()
	durationMs := time.Since(start).Milliseconds()
	finalMsg := fmt.Sprintf("编译成功并入库 v%s (%d)，通道 %s", rel.VersionName, rel.VersionCode, rel.Channel)
	if autoUpgradeCount > 0 {
		finalMsg += fmt.Sprintf("，已自动推送 %d 台", autoUpgradeCount)
	}
	logLine("DONE: %s (耗时 %.1fs)", finalMsg, float64(durationMs)/1000.0)

	_ = s.db.Model(&model.AgentBuildTask{}).Where("id = ?", task.ID).Updates(map[string]any{
		"status":             "success",
		"stage_message":      finalMsg,
		"release_id":         rel.ID,
		"version_code":       rel.VersionCode,
		"version_name":       rel.VersionName,
		"auto_activated":     autoActivated,
		"auto_upgrade_count": autoUpgradeCount,
		"duration_ms":        durationMs,
		"finished_at":        now,
		"log_text":           handle.snapshot(),
	}).Error

	s.updateSourceBuildStatus(task.CommitSHA, "success", finalMsg, true)
}

// ======================== Local / Builder Gradle Engine ========================

func (s *Service) runLocalBuild(
	ctx context.Context,
	task *model.AgentBuildTask,
	cfg *SourceBuildConfig,
	autoCfg *AutomationConfig,
	env BuildEnvStatus,
	handle *activeBuildHandle,
	setStage func(status, msg string),
	logLine func(format string, args ...any),
) (string, string, error) {
	if s.localBuildHook != nil {
		setStage("building", "正在执行本地源码编译...")
		nextCode, nextName := s.ComputeNextVersion("", AgentPackageName, shortSHA(task.CommitSHA))
		task.VersionCode = nextCode
		task.VersionName = nextName
		_ = s.db.Model(&model.AgentBuildTask{}).Where("id = ?", task.ID).Updates(map[string]any{
			"version_code": nextCode,
			"version_name": nextName,
		}).Error
		return s.localBuildHook(ctx, task, cfg, func(line string) { logLine("%s", line) })
	}

	setStage("syncing", fmt.Sprintf("正在同步 %s (%s) 源码...", task.Repo, task.Branch))
	srcDir := filepath.Join(s.dataDir, "agent-src")
	if err := s.syncSourceWorkspace(ctx, srcDir, task.Repo, task.Branch, task.CommitSHA, autoCfg.GitHubToken, autoCfg.GitHubAPIBase, env.GitPath, logLine); err != nil {
		return "", "", err
	}

	androidDir := filepath.Join(srcDir, cfg.WatchPath)
	gradleFile := filepath.Join(androidDir, "app", "build.gradle.kts")
	if _, err := os.Stat(gradleFile); err != nil {
		return "", "", fmt.Errorf("源码目录中未找到 %s: %w", gradleFile, err)
	}

	// Compute monotonically increasing versionCode + dev versionName
	nextCode, nextName := s.ComputeNextVersion(gradleFile, AgentPackageName, shortSHA(task.CommitSHA))
	task.VersionCode = nextCode
	task.VersionName = nextName
	_ = s.db.Model(&model.AgentBuildTask{}).Where("id = ?", task.ID).Updates(map[string]any{
		"version_code": nextCode,
		"version_name": nextName,
	}).Error
	logLine("自动分配版本号: versionName=%s, versionCode=%d", nextName, nextCode)

	// Write android/local.properties with properly escaped sdk.dir
	escapedSDK := escapeJavaPropPath(env.AndroidSdkDir)
	localPropContent := fmt.Sprintf("# Auto-generated by PhoneManager Source Builder\nsdk.dir=%s\n", escapedSDK)
	if err := os.WriteFile(filepath.Join(androidDir, "local.properties"), []byte(localPropContent), 0o644); err != nil {
		return "", "", fmt.Errorf("写入 android/local.properties 失败: %w", err)
	}

	setStage("building", fmt.Sprintf("正在运行 Gradle assembleRelease (v%s / %d)...", nextName, nextCode))

	gradleArgs := []string{
		"assembleRelease",
		"--no-daemon",
		fmt.Sprintf("-PversionCode=%d", nextCode),
		fmt.Sprintf("-PversionName=%s", nextName),
		fmt.Sprintf("-PagentServerUrl=%s", task.EmbedServerURL),
		fmt.Sprintf("-PagentEnrollmentToken=%s", cfg.EmbedEnrollmentToken),
	}

	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		gradlew := filepath.Join(androidDir, "gradlew.bat")
		if _, err := os.Stat(gradlew); err != nil {
			return "", "", fmt.Errorf("未找到 %s", gradlew)
		}
		cmd = exec.CommandContext(ctx, gradlew, gradleArgs...)
	} else {
		gradlew := filepath.Join(androidDir, "gradlew")
		if _, err := os.Stat(gradlew); err != nil {
			return "", "", fmt.Errorf("未找到 %s", gradlew)
		}
		_ = os.Chmod(gradlew, 0o755)
		cmd = exec.CommandContext(ctx, gradlew, gradleArgs...)
	}
	cmd.Dir = androidDir

	// Assemble clean environment with JDK, Android SDK, and managed keystore
	cmdEnv := filterEnv(os.Environ(),
		"JAVA_HOME", "ANDROID_HOME", "ANDROID_SDK_ROOT", "PATH",
		"KEYSTORE_FILE", "KEYSTORE_PASSWORD", "KEY_ALIAS", "KEY_PASSWORD",
		"ANDROID_KEYSTORE_FILE", "ANDROID_KEYSTORE_PASSWORD", "ANDROID_KEY_ALIAS", "ANDROID_KEY_PASSWORD",
		"AGENT_SERVER_URL", "AGENT_ENROLLMENT_TOKEN",
	)
	cmdEnv = append(cmdEnv,
		"JAVA_HOME="+env.JavaHome,
		"ANDROID_HOME="+env.AndroidSdkDir,
		"ANDROID_SDK_ROOT="+env.AndroidSdkDir,
		"PATH="+filepath.Join(env.JavaHome, "bin")+string(os.PathListSeparator)+os.Getenv("PATH"),
	)

	var sigChecksum string
	if ksRec, ksPath, ok := s.loadKeystoreRecord(); ok {
		logLine("使用托管企业签名密钥签名 (alias=%s)", ksRec.Alias)
		sigChecksum = ksRec.SignatureChecksum
		cmdEnv = append(cmdEnv,
			"ANDROID_KEYSTORE_FILE="+ksPath,
			"ANDROID_KEYSTORE_PASSWORD="+ksRec.StorePassword,
			"ANDROID_KEY_ALIAS="+ksRec.Alias,
			"ANDROID_KEY_PASSWORD="+ksRec.KeyPassword,
			"KEYSTORE_FILE="+ksPath,
			"KEYSTORE_PASSWORD="+ksRec.StorePassword,
			"KEY_ALIAS="+ksRec.Alias,
			"KEY_PASSWORD="+ksRec.KeyPassword,
		)
	} else {
		logLine("提示: 未托管企业 Keystore，本次将使用 Gradle 默认签名（建议在密钥管理中生成固定密钥）")
	}
	cmd.Env = cmdEnv

	logLine("执行 Gradle: assembleRelease --no-daemon -PversionCode=%d -PversionName=%s", nextCode, nextName)
	if err := runCmdStreaming(cmd, handle); err != nil {
		return "", "", fmt.Errorf("Gradle 编译失败: %w", err)
	}

	apkOutDir := filepath.Join(androidDir, "app", "build", "outputs", "apk", "release")
	apkPath := filepath.Join(apkOutDir, "app-release.apk")
	if _, err := os.Stat(apkPath); err != nil {
		matches, _ := filepath.Glob(filepath.Join(apkOutDir, "*.apk"))
		if len(matches) == 0 {
			return "", "", fmt.Errorf("编译完成但未在 %s 找到 .apk 产物", apkOutDir)
		}
		apkPath = matches[0]
	}

	if sigChecksum == "" && env.ApksignerPath != "" {
		if extracted := extractApkChecksumWithApksigner(ctx, env.ApksignerPath, env.JavaHome, env.JavaVersion, apkPath); extracted != "" {
			sigChecksum = extracted
			logLine("已通过 apksigner 提取 SIGNATURE_CHECKSUM: %s", sigChecksum)
		}
	}
	return apkPath, sigChecksum, nil
}

func (s *Service) syncSourceWorkspace(
	ctx context.Context,
	srcDir, repo, branch, commitSHA, token, apiBase, gitPath string,
	logLine func(format string, args ...any),
) error {
	if gitPath != "" {
		repoURL := fmt.Sprintf("https://github.com/%s.git", repo)
		gitArgsPrefix := []string{}
		if strings.TrimSpace(token) != "" {
			basic := base64.StdEncoding.EncodeToString([]byte("x-access-token:" + strings.TrimSpace(token)))
			gitArgsPrefix = append(gitArgsPrefix, "-c", "http.extraHeader=AUTHORIZATION: basic "+basic)
		}

		if _, err := os.Stat(filepath.Join(srcDir, ".git")); err == nil {
			logLine("复用本地源码工作区 %s，增量拉取分支 %s...", srcDir, branch)
			runGit := func(args ...string) error {
				fullArgs := append(append([]string(nil), gitArgsPrefix...), args...)
				cmd := exec.CommandContext(ctx, gitPath, fullArgs...)
				cmd.Dir = srcDir
				out, err := cmd.CombinedOutput()
				if err != nil {
					return fmt.Errorf("git %s 失败: %v (%s)", strings.Join(args, " "), err, redactSecret(strings.TrimSpace(string(out)), token))
				}
				return nil
			}
			_ = runGit("remote", "set-url", "origin", repoURL)
			if err := runGit("fetch", "--depth", "1", "origin", branch); err == nil {
				if err2 := runGit("reset", "--hard", "FETCH_HEAD"); err2 == nil {
					_ = runGit("clean", "-fd", "-e", "android/local.properties", "-e", "android/.gradle")
					logLine("Git 增量同步完成 (branch=%s)", branch)
					return nil
				}
			}
			logLine("增量 fetch 异常，重建浅克隆工作区...")
			_ = os.RemoveAll(srcDir)
		}

		if err := os.MkdirAll(filepath.Dir(srcDir), 0o755); err != nil {
			return err
		}
		logLine("执行浅克隆 git clone --depth 1 --branch %s %s", branch, repoURL)
		cloneArgs := append(append([]string(nil), gitArgsPrefix...),
			"clone", "--depth", "1", "--branch", branch, "--single-branch", repoURL, srcDir)
		cmd := exec.CommandContext(ctx, gitPath, cloneArgs...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			return fmt.Errorf("git clone 失败: %v (%s)", err, redactSecret(strings.TrimSpace(string(out)), token))
		}
		logLine("Git 浅克隆完成")
		return nil
	}

	// Pure-Go Tarball fallback when git is unavailable
	ref := commitSHA
	if ref == "" {
		ref = branch
	}
	tarURL := fmt.Sprintf("%s/repos/%s/tarball/%s", strings.TrimRight(apiBase, "/"), repo, ref)
	logLine("未检测到 git，改用 GitHub Tarball API 下载源码 (%s)...", shortSHA(ref))

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, tarURL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "PhoneManager-Server/2.2")
	if strings.TrimSpace(token) != "" {
		req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(token))
	}

	client := &http.Client{Timeout: 120 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("下载源码 Tarball 失败: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("GitHub Tarball API 返回 HTTP %d", resp.StatusCode)
	}

	_ = os.RemoveAll(srcDir)
	if err := os.MkdirAll(srcDir, 0o755); err != nil {
		return err
	}
	if err := extractTarGzStripTopDir(resp.Body, srcDir); err != nil {
		return fmt.Errorf("解压源码 Tarball 失败: %w", err)
	}
	logLine("Tarball 源码解压完成")
	return nil
}

func extractTarGzStripTopDir(r io.Reader, destDir string) error {
	gr, err := gzip.NewReader(r)
	if err != nil {
		return err
	}
	defer gr.Close()

	tr := tar.NewReader(gr)
	cleanDest := filepath.Clean(destDir)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		parts := strings.SplitN(strings.TrimPrefix(hdr.Name, "./"), "/", 2)
		if len(parts) < 2 || parts[1] == "" {
			continue
		}
		relPath := filepath.FromSlash(parts[1])
		target := filepath.Join(cleanDest, relPath)
		if !strings.HasPrefix(filepath.Clean(target), cleanDest+string(os.PathSeparator)) {
			continue
		}

		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
		case tar.TypeReg:
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			f, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, os.FileMode(hdr.Mode)&0o777)
			if err != nil {
				return err
			}
			_, copyErr := io.Copy(f, tr)
			_ = f.Close()
			if copyErr != nil {
				return copyErr
			}
		}
	}
}

func runCmdStreaming(cmd *exec.Cmd, handle *activeBuildHandle) error {
	pr, pw := io.Pipe()
	cmd.Stdout = pw
	cmd.Stderr = pw

	if err := cmd.Start(); err != nil {
		_ = pr.Close()
		_ = pw.Close()
		return err
	}

	readDone := make(chan struct{})
	go func() {
		defer close(readDone)
		sc := bufio.NewScanner(pr)
		sc.Buffer(make([]byte, 64*1024), 512*1024)
		for sc.Scan() {
			handle.appendLine(sc.Text())
		}
	}()

	waitErr := cmd.Wait()
	_ = pw.Close()
	<-readDone
	_ = pr.Close()
	return waitErr
}

var reApksignerSha256 = regexp.MustCompile(`(?i)certificate\s+SHA-256\s+digest:\s*([0-9a-fA-F]{64})`)

func extractApkChecksumWithApksigner(ctx context.Context, apksignerPath, javaHome, javaVersion, apkPath string) string {
	tctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(tctx, apksignerPath, "verify", "--print-certs", apkPath)
	cmd.Env = ApksignerCommandEnv(javaHome, javaVersion)
	out, err := cmd.CombinedOutput()
	if err != nil && len(out) == 0 {
		return ""
	}
	m := reApksignerSha256.FindStringSubmatch(string(out))
	if len(m) < 2 {
		return ""
	}
	digest, err := hex.DecodeString(m[1])
	if err != nil || len(digest) != 32 {
		return ""
	}
	return base64.RawURLEncoding.EncodeToString(digest)
}

func escapeJavaPropPath(p string) string {
	// Standard Java .properties escaping for Windows/Unix paths
	s := strings.ReplaceAll(p, `\`, `\\`)
	s = strings.ReplaceAll(s, `:`, `\:`)
	return s
}

func filterEnv(environ []string, dropKeys ...string) []string {
	drop := make(map[string]bool, len(dropKeys))
	for _, k := range dropKeys {
		drop[strings.ToUpper(k)] = true
	}
	out := make([]string, 0, len(environ))
	for _, entry := range environ {
		k := entry
		if idx := strings.IndexByte(entry, '='); idx >= 0 {
			k = entry[:idx]
		}
		if !drop[strings.ToUpper(k)] {
			out = append(out, entry)
		}
	}
	return out
}

func redactSecret(text, secret string) string {
	if strings.TrimSpace(secret) == "" {
		return text
	}
	return strings.ReplaceAll(text, secret, "***")
}

func shortSHA(sha string) string {
	sha = strings.TrimSpace(sha)
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}
