package stt

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/ybbapp/mypeless/internal/domain"
)

const (
	omlxReleasesAPI = "https://api.github.com/repos/jundot/omlx/releases/latest"
	omlxReleasesURL = "https://github.com/jundot/omlx/releases/latest"
)

// OMLXRecommendedModel describes one of Mypeless's benchmark-verified local STT models.
type OMLXRecommendedModel struct {
	ID             string
	RepoID         string
	Name           string
	BadgeEN        string
	BadgeZH        string
	SizeLabel      string
	BenchSummaryEN string
	BenchSummaryZH string
	NoteEN         string
	NoteZH         string
	SupportsPrompt bool
	NeedsPolish    bool
}

// OMLXModelInfo represents a model currently available on the local oMLX server.
type OMLXModelInfo struct {
	ID        string `json:"id"`
	ModelType string `json:"model_type"`
}

// OMLXDownloadTask represents an active or recent HuggingFace download inside oMLX.
type OMLXDownloadTask struct {
	TaskID   string  `json:"task_id"`
	RepoID   string  `json:"repo_id"`
	Status   string  `json:"status"`
	Progress float64 `json:"progress"`
	Error    string  `json:"error"`
}

// OMLXStatus summarizes local oMLX installation, running state, models, and downloads.
type OMLXStatus struct {
	SupportedPlatform  bool
	Installed          bool
	InstallPath        string
	Running            bool
	BaseURL            string
	HasLocalAPIKey     bool
	NeedsAPIKey        bool
	STTModels          []OMLXModelInfo
	AllModels          []OMLXModelInfo
	Downloads          []OMLXDownloadTask
	Error              string
}

// OMLXProgress reports step-by-step progress during automated installation & setup.
type OMLXProgress struct {
	Stage   string
	Detail  string
	Percent float64 // -1 means indeterminate
}

// OMLXRecommendedModels returns the three local open-source STT models verified
// by our Apple Silicon benchmark against real Mypeless recordings.
func OMLXRecommendedModels() []OMLXRecommendedModel {
	return []OMLXRecommendedModel{
		{
			ID:             "Qwen3-ASR-1.7B-4bit",
			RepoID:         "mlx-community/Qwen3-ASR-1.7B-4bit",
			Name:           "Qwen3-ASR 1.7B (4bit + 词库)",
			BadgeEN:        "Best Accuracy · Recommended",
			BadgeZH:        "主力精度首选",
			SizeLabel:      "1.5 GB",
			BenchSummaryEN: "98.5% accuracy (20/28 zero-error) · P50 316 ms · 38x realtime · Auto punctuation + vocabulary prompt",
			BenchSummaryZH: "实测准确 98.5%（20/28 零错）· P50 316ms · 38x 实时 · 自动标点 + 支持个人词库热词",
			NoteEN:         "Matches 8bit accuracy while running 1.5x faster with 35% less memory.",
			NoteZH:         "精度持平 8bit 但快 1.5 倍、省 35% 显存，中英混说与技术术语最稳。",
			SupportsPrompt: true,
		},
		{
			ID:             "Qwen3-ASR-0.6B-8bit",
			RepoID:         "mlx-community/Qwen3-ASR-0.6B-8bit",
			Name:           "Qwen3-ASR 0.6B (8bit)",
			BadgeEN:        "Fast & Lightweight",
			BadgeZH:        "轻量极速均衡",
			SizeLabel:      "0.94 GB",
			BenchSummaryEN: "98.2% accuracy · P50 196 ms · 59.5x realtime · Auto punctuation · Under 1 GB",
			BenchSummaryZH: "实测准确 98.2% · P50 196ms · 59.5x 实时 · 自动标点 · 不足 1 GB",
			NoteEN:         "Nearly 3x faster than Apple Speech with high CN-EN accuracy and small memory footprint.",
			NoteZH:         "速度接近 Apple Speech 的 3 倍，内存占用小，适合追求秒出字的日常听写。",
			SupportsPrompt: true,
		},
		{
			ID:             "SenseVoiceSmall",
			RepoID:         "mlx-community/SenseVoiceSmall",
			Name:           "SenseVoiceSmall",
			BadgeEN:        "Ultra-Fast · Pair with AI Polish",
			BadgeZH:        "31ms 极速 · 建议配 AI 润色",
			SizeLabel:      "0.87 GB",
			BenchSummaryEN: "P50 31 ms · 364x realtime · 97.5% accuracy · No built-in punctuation",
			BenchSummaryZH: "实测 P50 31ms · 364x 实时 · 准确 97.5% · 不自带标点",
			NoteEN:         "Instant non-autoregressive inference. Enable AI Auto Polish to add punctuation cleanly.",
			NoteZH:         "非自回归架构几乎零等待，但默认不输出标点，建议配合开启 AI 自动润色使用。",
			SupportsPrompt: false,
			NeedsPolish:    true,
		},
	}
}

// OMLXManager detects, launches, installs, and manages models on local oMLX.
type OMLXManager struct {
	secrets       domain.SecretStore
	client        *http.Client
	homeDir       func() (string, error)
	releasesAPI   string
	macOSMajorFn  func() int
	detectInstall func(home string) string
}

// NewOMLXManager constructs a local oMLX manager.
func NewOMLXManager(secrets domain.SecretStore, opts ...Option) *OMLXManager {
	cfg := resolveOptions(opts)
	client := cfg.client
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}
	return &OMLXManager{
		secrets:       secrets,
		client:        client,
		homeDir:       os.UserHomeDir,
		releasesAPI:   omlxReleasesAPI,
		macOSMajorFn:  detectMacOSMajor,
		detectInstall: defaultDetectOMLXInstall,
	}
}

func (m *OMLXManager) home() string {
	fn := m.homeDir
	if fn == nil {
		fn = os.UserHomeDir
	}
	dir, _ := fn()
	return dir
}

func (m *OMLXManager) resolveEndpointAndKey(ctx context.Context, baseURL, credKey string) (*url.URL, string, bool, error) {
	omlxDir := ""
	if h := m.home(); h != "" {
		omlxDir = filepath.Join(h, ".omlx")
	}
	fallback := fmt.Sprintf("http://127.0.0.1:%d/v1", readOMLXPort(omlxDir))
	base, err := parseEndpoint(baseURL, fallback)
	if err != nil {
		return nil, "", false, err
	}
	localKey := ""
	if isLoopback(base) {
		localKey = readLocalOMLXAPIKey(omlxDir)
	}
	key := ""
	if m.secrets != nil && strings.TrimSpace(credKey) != "" {
		if raw, err := m.secrets.Get(ctx, credKey); err == nil {
			key = strings.TrimSpace(string(raw))
		}
	}
	if key == "" {
		key = localKey
	}
	return base, key, localKey != "", nil
}

func defaultDetectOMLXInstall(home string) string {
	candidates := []string{"/Applications/oMLX.app"}
	if home != "" {
		candidates = append(candidates,
			filepath.Join(home, "Applications", "oMLX.app"),
			filepath.Join(home, ".omlx", "bin", "omlx"),
		)
	}
	for _, p := range candidates {
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	if bin, err := exec.LookPath("omlx"); err == nil {
		return bin
	}
	return ""
}

// Detect probes whether oMLX is installed, running, authenticated, and what STT models are ready.
func (m *OMLXManager) Detect(ctx context.Context, baseURL, credKey string) OMLXStatus {
	status := OMLXStatus{
		SupportedPlatform: runtime.GOOS == "darwin" && runtime.GOARCH == "arm64",
	}
	home := m.home()
	if detect := m.detectInstall; detect != nil {
		status.InstallPath = detect(home)
		status.Installed = status.InstallPath != ""
	}
	base, key, hasLocalKey, err := m.resolveEndpointAndKey(ctx, baseURL, credKey)
	if err != nil {
		status.Error = err.Error()
		return status
	}
	status.BaseURL = strings.TrimRight(base.String(), "/")
	status.HasLocalAPIKey = hasLocalKey

	probeCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()

	modelsURL := endpointAt(base, "/v1", openAIRoute, "/models")
	req, err := http.NewRequestWithContext(probeCtx, http.MethodGet, modelsURL.String(), nil)
	if err != nil {
		status.Error = err.Error()
		return status
	}
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	resp, err := m.client.Do(req)
	if err != nil {
		return status
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		status.Running = true
		status.Installed = true
		status.NeedsAPIKey = true
		return status
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		status.Running = true
		status.Installed = true
		status.Error = fmt.Sprintf("HTTP %d", resp.StatusCode)
		return status
	}

	var decoded struct {
		Data []OMLXModelInfo `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&decoded); err != nil {
		status.Running = true
		status.Installed = true
		status.Error = err.Error()
		return status
	}
	status.Running = true
	status.Installed = true
	status.AllModels = decoded.Data
	for _, item := range decoded.Data {
		if strings.EqualFold(strings.TrimSpace(item.ModelType), "audio_stt") {
			status.STTModels = append(status.STTModels, item)
		}
	}
	status.Downloads = m.fetchDownloads(probeCtx, base, key)
	return status
}

func (m *OMLXManager) fetchDownloads(ctx context.Context, base *url.URL, key string) []OMLXDownloadTask {
	tasksURL := *base
	tasksURL.Path = "/admin/api/hf/tasks"
	tasksURL.RawPath = ""
	tasksURL.RawQuery = ""
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, tasksURL.String(), nil)
	if err != nil {
		return nil
	}
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	resp, err := m.client.Do(req)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil
	}
	var payload struct {
		Tasks []OMLXDownloadTask `json:"tasks"`
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&payload) != nil {
		return nil
	}
	return payload.Tasks
}

// StartServer launches an already-installed oMLX app or CLI and waits until the local server responds.
func (m *OMLXManager) StartServer(ctx context.Context, baseURL, credKey string) error {
	if runtime.GOOS != "darwin" {
		return fmt.Errorf("oMLX auto-start is only supported on macOS Apple Silicon")
	}
	installPath := ""
	if m.detectInstall != nil {
		installPath = m.detectInstall(m.home())
	}
	if installPath == "" {
		return fmt.Errorf("oMLX is not installed")
	}
	var cmd *exec.Cmd
	if strings.HasSuffix(installPath, ".app") {
		cmd = exec.CommandContext(ctx, "open", "-g", "-a", installPath)
	} else {
		cmd = exec.CommandContext(ctx, installPath, "start")
	}
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("start oMLX: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	return m.waitForServer(ctx, baseURL, credKey, 25*time.Second)
}

func (m *OMLXManager) waitForServer(ctx context.Context, baseURL, credKey string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if err := ctx.Err(); err != nil {
			return err
		}
		if st := m.Detect(ctx, baseURL, credKey); st.Running {
			return nil
		}
		timer := time.NewTimer(600 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
	return fmt.Errorf("timed out waiting for oMLX server to start")
}

// DownloadModel triggers a HuggingFace model download inside oMLX.
func (m *OMLXManager) DownloadModel(ctx context.Context, baseURL, credKey, repoID string) error {
	repoID = strings.TrimSpace(repoID)
	if repoID == "" {
		return fmt.Errorf("%w: empty model repository ID", domain.ErrInvalidConfig)
	}
	base, key, _, err := m.resolveEndpointAndKey(ctx, baseURL, credKey)
	if err != nil {
		return err
	}
	target := *base
	target.Path = "/admin/api/hf/download"
	target.RawPath = ""
	target.RawQuery = ""
	body, _ := json.Marshal(map[string]string{"repo_id": repoID})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target.String(), bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	resp, err := m.client.Do(req)
	if err != nil {
		return fmt.Errorf("oMLX download request failed: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("oMLX rejected download (HTTP %d): %s", resp.StatusCode, strings.TrimSpace(string(msg)))
	}
	return nil
}

type githubReleaseAsset struct {
	Name               string `json:"name"`
	Size               int64  `json:"size"`
	BrowserDownloadURL string `json:"browser_download_url"`
}

func selectOMLXDMGAsset(assets []githubReleaseAsset, macOSMajor int) (githubReleaseAsset, error) {
	var dmgs []githubReleaseAsset
	for _, a := range assets {
		if strings.HasSuffix(strings.ToLower(a.Name), ".dmg") && a.BrowserDownloadURL != "" {
			dmgs = append(dmgs, a)
		}
	}
	if len(dmgs) == 0 {
		return githubReleaseAsset{}, fmt.Errorf("no macOS .dmg asset found in latest oMLX release")
	}
	// macOS 26+ prefers macos26/27 build; macOS 15 prefers macos15 build.
	if macOSMajor >= 26 {
		for _, a := range dmgs {
			lower := strings.ToLower(a.Name)
			if strings.Contains(lower, "macos26") || strings.Contains(lower, "macos27") {
				return a, nil
			}
		}
	} else {
		for _, a := range dmgs {
			if strings.Contains(strings.ToLower(a.Name), "macos15") {
				return a, nil
			}
		}
	}
	return dmgs[0], nil
}

func detectMacOSMajor() int {
	if runtime.GOOS != "darwin" {
		return 0
	}
	out, err := exec.Command("sw_vers", "-productVersion").Output()
	if err != nil {
		return 0
	}
	majorStr, _, _ := strings.Cut(strings.TrimSpace(string(out)), ".")
	n, _ := strconv.Atoi(majorStr)
	return n
}

// InstallAndConfigure downloads the official oMLX macOS DMG from GitHub Releases,
// installs oMLX.app into /Applications (or ~/Applications), launches oMLX, waits
// for the server to come up, and optionally starts downloading defaultRepoID.
func (m *OMLXManager) InstallAndConfigure(ctx context.Context, baseURL, credKey, defaultRepoID string, onProgress func(OMLXProgress)) error {
	if runtime.GOOS != "darwin" || runtime.GOARCH != "arm64" {
		return fmt.Errorf("oMLX requires macOS on Apple Silicon")
	}
	emit := func(stage, detail string, pct float64) {
		if onProgress != nil {
			onProgress(OMLXProgress{Stage: stage, Detail: detail, Percent: pct})
		}
	}

	// Step 1: Query latest official GitHub release
	emit("release", "Fetching latest official oMLX release...", -1)
	apiURL := m.releasesAPI
	if apiURL == "" {
		apiURL = omlxReleasesAPI
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, apiURL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "Mypeless-oMLX-Installer")
	dlClient := &http.Client{Timeout: 0} // bounded by ctx
	resp, err := dlClient.Do(req)
	if err != nil {
		return fmt.Errorf("fetch oMLX release info: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("GitHub releases API returned HTTP %d", resp.StatusCode)
	}
	var release struct {
		TagName string               `json:"tag_name"`
		Assets  []githubReleaseAsset `json:"assets"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&release); err != nil {
		return fmt.Errorf("parse oMLX release info: %w", err)
	}
	major := 0
	if m.macOSMajorFn != nil {
		major = m.macOSMajorFn()
	}
	asset, err := selectOMLXDMGAsset(release.Assets, major)
	if err != nil {
		return err
	}

	// Step 2: Download official DMG with live progress
	tmpDir, err := os.MkdirTemp("", "mypeless-omlx-install-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmpDir)
	dmgPath := filepath.Join(tmpDir, filepath.Base(asset.Name))
	if err := downloadFileWithProgress(ctx, dlClient, asset.BrowserDownloadURL, dmgPath, asset.Size, func(done, total int64) {
		pct := -1.0
		detail := fmt.Sprintf("%s (%.1f MB)", asset.Name, float64(done)/(1024*1024))
		if total > 0 {
			pct = float64(done) * 100 / float64(total)
			detail = fmt.Sprintf("%s (%.0f / %.0f MB · %.0f%%)", asset.Name, float64(done)/(1024*1024), float64(total)/(1024*1024), pct)
		}
		emit("download", detail, pct)
	}); err != nil {
		return fmt.Errorf("download oMLX installer: %w", err)
	}

	// Step 3: Mount DMG, copy oMLX.app to /Applications (or ~/Applications), unmount
	emit("install", "Mounting installer and copying oMLX.app...", -1)
	mountDir := filepath.Join(tmpDir, "mnt")
	if err := os.MkdirAll(mountDir, 0o700); err != nil {
		return err
	}
	attach := exec.CommandContext(ctx, "hdiutil", "attach", dmgPath, "-nobrowse", "-readonly", "-mountpoint", mountDir)
	if out, err := attach.CombinedOutput(); err != nil {
		return fmt.Errorf("mount oMLX DMG: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	defer func() {
		_ = exec.Command("hdiutil", "detach", mountDir, "-quiet").Run()
	}()

	srcApp := filepath.Join(mountDir, "oMLX.app")
	if _, err := os.Stat(srcApp); err != nil {
		return fmt.Errorf("oMLX.app not found inside DMG")
	}
	destApp := "/Applications/oMLX.app"
	if err := copyAppBundle(ctx, srcApp, destApp); err != nil {
		homeApps := filepath.Join(m.home(), "Applications")
		_ = os.MkdirAll(homeApps, 0o755)
		destApp = filepath.Join(homeApps, "oMLX.app")
		if err2 := copyAppBundle(ctx, srcApp, destApp); err2 != nil {
			return fmt.Errorf("install oMLX.app: %w (fallback: %v)", err, err2)
		}
	}

	// Step 4: Launch oMLX and wait for local server
	emit("start", "Launching oMLX local server...", -1)
	if out, err := exec.CommandContext(ctx, "open", "-g", "-a", destApp).CombinedOutput(); err != nil {
		return fmt.Errorf("launch oMLX.app: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	if err := m.waitForServer(ctx, baseURL, credKey, 30*time.Second); err != nil {
		return err
	}

	// Step 5: Kick off recommended STT model download if requested
	if strings.TrimSpace(defaultRepoID) != "" {
		emit("model", fmt.Sprintf("Starting model download (%s)...", defaultRepoID), -1)
		_ = m.DownloadModel(ctx, baseURL, credKey, defaultRepoID)
	}
	emit("done", "oMLX is installed and running.", 100)
	return nil
}

func copyAppBundle(ctx context.Context, src, dst string) error {
	_ = os.RemoveAll(dst)
	cmd := exec.CommandContext(ctx, "ditto", src, dst)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("ditto %s -> %s: %w (%s)", src, dst, err, strings.TrimSpace(string(out)))
	}
	return nil
}

func downloadFileWithProgress(ctx context.Context, client *http.Client, rawURL, dstPath string, expectedSize int64, onChunk func(done, total int64)) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "Mypeless-oMLX-Installer")
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	total := resp.ContentLength
	if total <= 0 {
		total = expectedSize
	}
	file, err := os.Create(dstPath)
	if err != nil {
		return err
	}
	defer file.Close()

	buf := make([]byte, 64*1024)
	var written int64
	lastEmit := time.Time{}
	for {
		n, readErr := resp.Body.Read(buf)
		if n > 0 {
			if _, werr := file.Write(buf[:n]); werr != nil {
				return werr
			}
			written += int64(n)
			if onChunk != nil && (time.Since(lastEmit) >= 150*time.Millisecond || readErr == io.EOF) {
				onChunk(written, total)
				lastEmit = time.Now()
			}
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return readErr
		}
	}
	return file.Close()
}

// AISetupPrompt returns a ready-to-paste prompt so users can ask their own AI assistant
// (Codex / Claude / Antigravity / etc.) to install, configure, or troubleshoot oMLX STT.
func OMLXAISetupPrompt(lang domain.Language, modelID, repoID string) string {
	if strings.TrimSpace(modelID) == "" {
		modelID = omlxDefaultModel
	}
	if strings.TrimSpace(repoID) == "" {
		repoID = "mlx-community/" + modelID
	}
	if strings.HasPrefix(strings.ToLower(string(lang)), "zh") {
		return fmt.Sprintf(`请帮我在当前这台 Apple Silicon Mac 上安装并配置本地开源语音识别服务 oMLX，供 Mypeless 调用：

1. 检查是否已安装 oMLX（/Applications/oMLX.app 或 ~/.omlx/bin/omlx）：
   - 如果未安装，请从官方 GitHub Releases（%s）按当前 macOS 版本下载对应的 .dmg 安装包（macOS 26/27 选 *macos26*.dmg，macOS 15 选 *macos15*.dmg），挂载后安装 oMLX.app 到 /Applications/。
2. 启动 oMLX（open -a oMLX 或 omlx start），确认本地服务已在 http://127.0.0.1:8000（或 ~/.omlx/settings.json 中配置的端口）正常运行，并确认 ~/.omlx/.api_key 已生成。
3. 使用 ~/.omlx/.api_key 作为 Bearer Token，通过 POST /admin/api/hf/download 下载开源 STT 模型：%s（如果网络慢或需要其他开源模型，也可以按需选 mlx-community/Qwen3-ASR-0.6B-8bit 或 mlx-community/SenseVoiceSmall），轮询 GET /admin/api/hf/tasks 直到完成。
4. 用 GET /v1/models 确认模型 ID %q 已就绪（model_type 为 audio_stt），并做一次简短的 POST /v1/audio/transcriptions 验证可正常返回 JSON，最后卸载测试模型释放显存并告诉我结果。`, omlxReleasesURL, repoID, modelID)
	}
	return fmt.Sprintf(`Please install and configure the local open-source oMLX speech recognition server on this Apple Silicon Mac for Mypeless:

1. Check if oMLX is already installed (/Applications/oMLX.app or ~/.omlx/bin/omlx):
   - If not installed, download the matching official macOS .dmg from %s (*macos26*.dmg for macOS 26/27, *macos15*.dmg for macOS 15), mount it, and copy oMLX.app to /Applications/.
2. Launch oMLX (open -a oMLX or omlx start), verify the local server responds on http://127.0.0.1:8000 (or the port in ~/.omlx/settings.json), and confirm ~/.omlx/.api_key exists.
3. Using ~/.omlx/.api_key as Bearer token, download the open-source STT model %s via POST /admin/api/hf/download (alternatives: mlx-community/Qwen3-ASR-0.6B-8bit or mlx-community/SenseVoiceSmall) and wait until GET /admin/api/hf/tasks completes.
4. Verify model ID %q appears in GET /v1/models with model_type "audio_stt", run a quick smoke test against POST /v1/audio/transcriptions, unload the model afterward, and report back.`, omlxReleasesURL, repoID, modelID)
}
