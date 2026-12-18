package stt

import (
	"archive/tar"
	"compress/gzip"
	"context"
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
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ybbapp/mypeless/internal/buildinfo"
)

const (
	// EnvOmniRuntime allows overriding the local sglang-omni runtime directory
	// (containing bin/qwen3_asr_server) or binary path for development.
	EnvOmniRuntime = "MYPELESS_OMNI_RUNTIME"

	// DefaultOmniRuntimeTag pins the verified macOS arm64 prebuilt release.
	DefaultOmniRuntimeTag     = "voxt-v2.2.0"
	DefaultOmniRuntimeArchive = "voxt-2.2.0-darwin-arm64.tar.gz"
	DefaultOmniRuntimeSHA256  = "011f0239f2b1c9eec65fbb194718ec57da0ce0e2c24162a69e6a8a4a63323f22"
	DefaultOmniRuntimeURL     = "https://github.com/sgl-project/sglang-omni/releases/download/" + DefaultOmniRuntimeTag + "/" + DefaultOmniRuntimeArchive

	omniServerBinaryName = "qwen3_asr_server"
	omniHFOrigin         = "https://huggingface.co"
	omniHFMirror         = "https://hf-mirror.com"
	omniProbeTimeout     = 3 * time.Second
)

// OmniModelSource identifies where a local model directory was discovered.
type OmniModelSource string

const (
	OmniModelSourceNone       OmniModelSource = ""
	OmniModelSourceApp        OmniModelSource = "app"
	OmniModelSourceProdShared OmniModelSource = "prod_shared"
	OmniModelSourceOMLXShared OmniModelSource = "omlx_shared"
)

// OmniInstallStage reports the active installer phase.
type OmniInstallStage string

const (
	OmniStageIdle               OmniInstallStage = "idle"
	OmniStageProbingSource      OmniInstallStage = "probing_source"
	OmniStageDownloadingRuntime OmniInstallStage = "downloading_runtime"
	OmniStageExtractingRuntime  OmniInstallStage = "extracting_runtime"
	OmniStageDownloadingModel   OmniInstallStage = "downloading_model"
	OmniStageVerifying          OmniInstallStage = "verifying"
	OmniStageReady              OmniInstallStage = "ready"
	OmniStageFailed             OmniInstallStage = "failed"
	OmniStageCanceled           OmniInstallStage = "canceled"
)

// OmniConfig stores non-synced local sglang-omni settings in config.json.
type OmniConfig struct {
	IdleTimeoutSeconds int    `json:"idleTimeoutSeconds,omitempty"` // 0 = default (600s); -1 = never unload
	HFMirrorMode       string `json:"hfMirrorMode,omitempty"`       // "", "auto", "huggingface", "mirror"
	SelectedModel      string `json:"selectedModel,omitempty"`
}

// EffectiveIdleTimeout returns the resolved idle unload duration.
// A negative value disables automatic unloading.
func (c OmniConfig) EffectiveIdleTimeout() time.Duration {
	if c.IdleTimeoutSeconds < 0 {
		return -1
	}
	if c.IdleTimeoutSeconds == 0 {
		return DefaultOmniIdleTimeout
	}
	return time.Duration(c.IdleTimeoutSeconds) * time.Second
}

// OmniManifest records the installed runtime metadata alongside bin/.
type OmniManifest struct {
	Tag                string           `json:"tag"`
	ArchiveSHA256      string           `json:"archive_sha256"`
	Arch               string           `json:"arch"`
	Files              map[string]int64 `json:"files"`
	InstalledAt        time.Time        `json:"installed_at"`
	SupportsCacheLimit bool             `json:"supports_cache_limit"`
}

// OmniInstalledModel describes a discovered or downloadable curated model.
type OmniInstalledModel struct {
	Spec        OmniModelSpec   `json:"spec"`
	Installed   bool            `json:"installed"`
	Source      OmniModelSource `json:"source,omitempty"`
	Path        string          `json:"path,omitempty"`
	Recommended bool            `json:"recommended"`
}

// OmniInstallProgress reports live byte progress during downloads.
type OmniInstallProgress struct {
	Stage           OmniInstallStage `json:"stage"`
	Target          string           `json:"target,omitempty"`
	File            string           `json:"file,omitempty"`
	FileIndex       int              `json:"fileIndex,omitempty"`
	FileCount       int              `json:"fileCount,omitempty"`
	DownloadedBytes int64            `json:"downloadedBytes,omitempty"`
	TotalBytes      int64            `json:"totalBytes,omitempty"`
	SpeedBPS        float64          `json:"speedBps,omitempty"`
	Source          string           `json:"source,omitempty"`
}

// OmniInstallerSnapshot is an immutable snapshot suitable for UI binding.
type OmniInstallerSnapshot struct {
	RuntimeInstalled bool                 `json:"runtimeInstalled"`
	RuntimeTag       string               `json:"runtimeTag,omitempty"`
	RuntimePath      string               `json:"runtimePath,omitempty"`
	Models           []OmniInstalledModel `json:"models"`
	RecommendedModel string               `json:"recommendedModel"`
	Busy             bool                 `json:"busy"`
	Progress         OmniInstallProgress  `json:"progress"`
	LastError        string               `json:"lastError,omitempty"`
	Config           OmniConfig           `json:"config"`
}

var (
	omniRequiredRuntimeBins = []string{
		"qwen3_asr_server",
		"libmlx.dylib",
		"mlx.metallib",
	}
	omniAllowedRuntimeBins = map[string]bool{
		"qwen3_asr_server":  true,
		"libmlx.dylib":      true,
		"mlx.metallib":      true,
		"libjaccl.dylib":    true,
		"libsoxr.0.1.2.dylib": true,
		"libsoxr.0.dylib":   true,
		"libsoxr.dylib":     true,
	}
	omniRequiredModelFiles = []string{
		"config.json",
		"tokenizer_config.json",
		"vocab.json",
		"merges.txt",
	}
)

// OmniInstallerOption configures an OmniInstaller for production or tests.
type OmniInstallerOption func(*OmniInstaller)

// WithOmniInstallerHome overrides the home directory used by the installer.
func WithOmniInstallerHome(fn func() (string, error)) OmniInstallerOption {
	return func(i *OmniInstaller) { i.homeDir = fn }
}

// WithOmniInstallerHTTPClient supplies a custom HTTP client for downloads and HF API calls.
func WithOmniInstallerHTTPClient(client *http.Client) OmniInstallerOption {
	return func(i *OmniInstaller) { i.httpClient = client }
}

// WithOmniRuntimeSource overrides the runtime release URL, tag, and expected SHA-256.
func WithOmniRuntimeSource(tag, archiveURL, sha256Hex string) OmniInstallerOption {
	return func(i *OmniInstaller) {
		if strings.TrimSpace(tag) != "" {
			i.runtimeTag = strings.TrimSpace(tag)
		}
		if strings.TrimSpace(archiveURL) != "" {
			i.runtimeURL = strings.TrimSpace(archiveURL)
		}
		if strings.TrimSpace(sha256Hex) != "" {
			i.runtimeSHA256 = strings.ToLower(strings.TrimSpace(sha256Hex))
		}
	}
}

// WithOmniHFEndpoints overrides Hugging Face origin and mirror URLs (useful in tests).
func WithOmniHFEndpoints(origin, mirror string) OmniInstallerOption {
	return func(i *OmniInstaller) {
		i.hfOrigin = strings.TrimRight(strings.TrimSpace(origin), "/")
		i.hfMirror = strings.TrimRight(strings.TrimSpace(mirror), "/")
	}
}

// WithOmniTotalRAM overrides host RAM detection (useful in tests).
func WithOmniTotalRAM(bytes uint64) OmniInstallerOption {
	return func(i *OmniInstaller) { i.totalRAMBytes = bytes }
}

// WithOmniQuarantineRemover overrides com.apple.quarantine removal (useful in tests).
func WithOmniQuarantineRemover(fn func(path string) error) OmniInstallerOption {
	return func(i *OmniInstaller) { i.removeQuarantineFn = fn }
}

// OmniInstaller manages sglang-omni runtime installation, strictly read-only
// local model discovery/reuse, and resumable Hugging Face model downloads.
type OmniInstaller struct {
	homeDir            func() (string, error)
	httpClient         *http.Client
	runtimeTag         string
	runtimeURL         string
	runtimeSHA256      string
	hfOrigin           string
	hfMirror           string
	totalRAMBytes      uint64
	removeQuarantineFn func(path string) error

	mu          sync.Mutex
	busy        bool
	cancelFn    context.CancelFunc
	progress    OmniInstallProgress
	lastError   string
	subscribers map[chan OmniInstallerSnapshot]struct{}
	opMu        sync.Mutex
}

// NewOmniInstaller creates an installer using default pinned release and HF endpoints.
func NewOmniInstaller(opts ...OmniInstallerOption) *OmniInstaller {
	inst := &OmniInstaller{
		homeDir:            os.UserHomeDir,
		httpClient:         &http.Client{},
		runtimeTag:         DefaultOmniRuntimeTag,
		runtimeURL:         DefaultOmniRuntimeURL,
		runtimeSHA256:      DefaultOmniRuntimeSHA256,
		hfOrigin:           omniHFOrigin,
		hfMirror:           omniHFMirror,
		totalRAMBytes:      detectTotalRAMBytes(),
		removeQuarantineFn: removeQuarantine,
		progress:           OmniInstallProgress{Stage: OmniStageIdle},
	}
	for _, opt := range opts {
		if opt != nil {
			opt(inst)
		}
	}
	if inst.httpClient == nil {
		inst.httpClient = &http.Client{}
	}
	return inst
}

func (i *OmniInstaller) home() string {
	fn := i.homeDir
	if fn == nil {
		fn = os.UserHomeDir
	}
	home, err := fn()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(home)
}

func (i *OmniInstaller) omniDir() string {
	return buildinfo.DefaultOmniDir(i.home())
}

func (i *OmniInstaller) configPath() string {
	return filepath.Join(i.omniDir(), "config.json")
}

func checkOmniManagedDir(home string) error {
	home = strings.TrimSpace(home)
	if home == "" || !filepath.IsAbs(home) {
		return errors.New("sglang-omni: missing home directory")
	}
	resolvedHome := resolveCleanPath(home)
	if testing.Testing() {
		if initialProcessHome != "" && !isTestTempPath(initialProcessHome) && resolvedHome == initialProcessHome {
			return errors.New("sglang-omni: refusing real user home directory during tests")
		}
		if !isTestTempPath(resolvedHome) {
			return errors.New("sglang-omni: test managed directory must live under a temporary directory")
		}
	}
	dir := buildinfo.DefaultOmniDir(home)
	if err := checkSubdirWithinHome(home, resolvedHome, dir); err != nil {
		return err
	}
	modelsDir := buildinfo.DefaultModelsDir(home)
	return checkSubdirWithinHome(home, resolvedHome, modelsDir)
}

func checkSubdirWithinHome(home, resolvedHome, dir string) error {
	rel, err := filepath.Rel(filepath.Clean(home), filepath.Clean(dir))
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return errors.New("sglang-omni: private directory escapes home directory")
	}
	cur := filepath.Clean(home)
	for _, part := range strings.Split(rel, string(filepath.Separator)) {
		if part == "" || part == "." {
			continue
		}
		cur = filepath.Join(cur, part)
		if info, lerr := os.Lstat(cur); lerr == nil && info.Mode()&os.ModeSymlink != 0 {
			return errors.New("sglang-omni: private directory must not be a symlink")
		}
	}
	if resolvedDir := resolveCleanPath(dir); !isPathWithin(resolvedHome, resolvedDir) {
		return errors.New("sglang-omni: private directory escapes home directory")
	}
	return nil
}

// Config reads local sglang-omni settings from config.json.
func (i *OmniInstaller) Config() OmniConfig {
	home := i.home()
	if err := checkOmniManagedDir(home); err != nil {
		return OmniConfig{}
	}
	raw, err := os.ReadFile(filepath.Join(buildinfo.DefaultOmniDir(home), "config.json"))
	if err != nil {
		return OmniConfig{}
	}
	var cfg OmniConfig
	if json.Unmarshal(raw, &cfg) != nil {
		return OmniConfig{}
	}
	return cfg
}

// SetConfig persists local sglang-omni settings atomically to config.json.
func (i *OmniInstaller) SetConfig(cfg OmniConfig) error {
	home := i.home()
	if err := checkOmniManagedDir(home); err != nil {
		return err
	}
	switch strings.ToLower(strings.TrimSpace(cfg.HFMirrorMode)) {
	case "", "auto", "huggingface", "mirror":
		cfg.HFMirrorMode = strings.ToLower(strings.TrimSpace(cfg.HFMirrorMode))
	default:
		return fmt.Errorf("sglang-omni: invalid hfMirrorMode %q", cfg.HFMirrorMode)
	}
	if err := writePrivateJSON(filepath.Join(buildinfo.DefaultOmniDir(home), "config.json"), cfg); err != nil {
		return err
	}
	i.notify()
	return nil
}

// LocateRuntime resolves the qwen3_asr_server binary path.
// $MYPELESS_OMNI_RUNTIME overrides the app-managed runtime.
func (i *OmniInstaller) LocateRuntime() (binaryPath, tag string, supportsCacheLimit bool, err error) {
	if env := strings.TrimSpace(os.Getenv(EnvOmniRuntime)); env != "" {
		bin := env
		if fi, statErr := os.Stat(env); statErr == nil && fi.IsDir() {
			bin = filepath.Join(env, "bin", omniServerBinaryName)
			if fi2, err2 := os.Stat(bin); err2 != nil || !fi2.Mode().IsRegular() {
				alt := filepath.Join(env, omniServerBinaryName)
				if fi3, err3 := os.Stat(alt); err3 == nil && fi3.Mode().IsRegular() {
					bin = alt
				}
			}
		}
		if fi, statErr := os.Stat(bin); statErr != nil || !fi.Mode().IsRegular() {
			return "", "", false, fmt.Errorf("sglang-omni: %s=%s does not contain %s", EnvOmniRuntime, env, omniServerBinaryName)
		}
		return filepath.Clean(bin), "env", true, nil
	}
	home := i.home()
	if err := checkOmniManagedDir(home); err != nil {
		return "", "", false, err
	}
	rtDir := filepath.Join(buildinfo.DefaultOmniDir(home), "runtimes", i.runtimeTag)
	binPath := filepath.Join(rtDir, "bin", omniServerBinaryName)
	if !isCompleteRuntimeDir(filepath.Join(rtDir, "bin")) {
		return "", "", false, fmt.Errorf("sglang-omni: runtime %s is not installed", i.runtimeTag)
	}
	cacheLimit := true
	if raw, rerr := os.ReadFile(filepath.Join(rtDir, "manifest.json")); rerr == nil {
		var m OmniManifest
		if json.Unmarshal(raw, &m) == nil {
			cacheLimit = m.SupportsCacheLimit
		}
	}
	return binPath, i.runtimeTag, cacheLimit, nil
}

// RuntimeInstalled reports whether a usable runtime binary is available.
func (i *OmniInstaller) RuntimeInstalled() bool {
	_, _, _, err := i.LocateRuntime()
	return err == nil
}

func isCompleteRuntimeDir(binDir string) bool {
	for _, name := range omniRequiredRuntimeBins {
		info, err := os.Stat(filepath.Join(binDir, name))
		if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
			return false
		}
	}
	return true
}

// modelSearchRoots returns read-only candidate roots in strict priority order:
// app-owned -> stable fallback (when Beta) -> ~/.omlx/models.
func (i *OmniInstaller) modelSearchRoots(home string) []struct {
	root   string
	source OmniModelSource
} {
	var roots []struct {
		root   string
		source OmniModelSource
	}
	if appRoot := buildinfo.DefaultModelsDir(home); appRoot != "" {
		roots = append(roots, struct {
			root   string
			source OmniModelSource
		}{root: filepath.Join(appRoot, "mlx-community"), source: OmniModelSourceApp})
	}
	if stableRoot := buildinfo.FallbackStableModelsDir(home); stableRoot != "" {
		roots = append(roots, struct {
			root   string
			source OmniModelSource
		}{root: filepath.Join(stableRoot, "mlx-community"), source: OmniModelSourceProdShared})
	}
	if home != "" {
		roots = append(roots, struct {
			root   string
			source OmniModelSource
		}{root: filepath.Join(home, ".omlx", "models", "mlx-community"), source: OmniModelSourceOMLXShared})
	}
	return roots
}

// IsValidOmniModelDir validates that dir contains a complete, non-partial
// Qwen3-ASR MLX checkpoint without modifying anything in dir.
func IsValidOmniModelDir(dir string) bool {
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		return false
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasSuffix(name, ".part") || strings.HasSuffix(name, ".incomplete") {
			return false
		}
	}
	for _, req := range omniRequiredModelFiles {
		fi, err := os.Stat(filepath.Join(dir, req))
		if err != nil || !fi.Mode().IsRegular() || fi.Size() == 0 {
			return false
		}
	}
	indexPath := filepath.Join(dir, "model.safetensors.index.json")
	if indexInfo, err := os.Stat(indexPath); err == nil && indexInfo.Mode().IsRegular() && indexInfo.Size() > 0 {
		raw, err := os.ReadFile(indexPath)
		if err != nil {
			return false
		}
		var idx struct {
			WeightMap map[string]string `json:"weight_map"`
		}
		if json.Unmarshal(raw, &idx) != nil || len(idx.WeightMap) == 0 {
			return false
		}
		checked := make(map[string]bool, len(idx.WeightMap))
		for _, shard := range idx.WeightMap {
			if checked[shard] {
				continue
			}
			checked[shard] = true
			if !isSafeRelativeFile(shard) {
				return false
			}
			fi, err := os.Stat(filepath.Join(dir, filepath.FromSlash(shard)))
			if err != nil || !fi.Mode().IsRegular() || fi.Size() == 0 {
				return false
			}
		}
		return true
	}
	weightsInfo, err := os.Stat(filepath.Join(dir, "model.safetensors"))
	return err == nil && weightsInfo.Mode().IsRegular() && weightsInfo.Size() > 0
}

func isSafeRelativeFile(p string) bool {
	if p == "" || strings.HasPrefix(p, "/") || strings.ContainsRune(p, '\\') {
		return false
	}
	clean := path.Clean(p)
	return clean != "." && clean != ".." && !strings.HasPrefix(clean, "../")
}

// ResolveModel locates a curated model strictly read-only across
// app-owned -> prod_shared (Beta only) -> omlx_shared.
func (i *OmniInstaller) ResolveModel(modelID string) (OmniInstalledModel, bool) {
	spec, ok := LookupOmniModel(modelID)
	if !ok {
		return OmniInstalledModel{}, false
	}
	home := i.home()
	if testing.Testing() {
		resolvedHome := resolveCleanPath(home)
		if initialProcessHome != "" && !isTestTempPath(initialProcessHome) && resolvedHome == initialProcessHome {
			return OmniInstalledModel{Spec: spec}, false
		}
		if !isTestTempPath(resolvedHome) {
			return OmniInstalledModel{Spec: spec}, false
		}
	}
	for _, cand := range i.modelSearchRoots(home) {
		dir := filepath.Join(cand.root, spec.RepoName)
		if IsValidOmniModelDir(dir) {
			return OmniInstalledModel{
				Spec:      spec,
				Installed: true,
				Source:    cand.source,
				Path:      dir,
			}, true
		}
	}
	return OmniInstalledModel{Spec: spec}, false
}

// ScanModels scans all curated models read-only and marks the recommended model.
func (i *OmniInstaller) ScanModels() []OmniInstalledModel {
	models := OmniModels()
	out := make([]OmniInstalledModel, len(models))
	var installedIDs []string
	for idx, spec := range models {
		item, ok := i.ResolveModel(spec.ID)
		if !ok {
			item = OmniInstalledModel{Spec: spec}
		} else {
			installedIDs = append(installedIDs, spec.ID)
		}
		out[idx] = item
	}
	rec := RecommendOmniModel(i.totalRAMBytes, installedIDs)
	for idx := range out {
		out[idx].Recommended = out[idx].Spec.ID == rec
	}
	return out
}

// RecommendedModel returns the recommended model ID for the current host and local cache.
func (i *OmniInstaller) RecommendedModel() string {
	for _, m := range i.ScanModels() {
		if m.Recommended {
			return m.Spec.ID
		}
	}
	return omniDefaultModelID
}

// Snapshot returns an immutable view of runtime/model status and active progress.
func (i *OmniInstaller) Snapshot() OmniInstallerSnapshot {
	binPath, tag, _, err := i.LocateRuntime()
	models := i.ScanModels()
	rec := omniDefaultModelID
	for _, m := range models {
		if m.Recommended {
			rec = m.Spec.ID
			break
		}
	}
	i.mu.Lock()
	snap := OmniInstallerSnapshot{
		RuntimeInstalled: err == nil,
		RuntimeTag:       tag,
		RuntimePath:      binPath,
		Models:           models,
		RecommendedModel: rec,
		Busy:             i.busy,
		Progress:         i.progress,
		LastError:        i.lastError,
		Config:           i.Config(),
	}
	i.mu.Unlock()
	return snap
}

// Subscribe emits snapshots whenever installer state or progress changes.
func (i *OmniInstaller) Subscribe(ctx context.Context) <-chan OmniInstallerSnapshot {
	ch := make(chan OmniInstallerSnapshot, 1)
	i.mu.Lock()
	if i.subscribers == nil {
		i.subscribers = make(map[chan OmniInstallerSnapshot]struct{})
	}
	i.subscribers[ch] = struct{}{}
	i.mu.Unlock()
	go func() {
		<-ctx.Done()
		i.mu.Lock()
		if _, ok := i.subscribers[ch]; ok {
			delete(i.subscribers, ch)
			close(ch)
		}
		i.mu.Unlock()
	}()
	return ch
}

func (i *OmniInstaller) setProgress(p OmniInstallProgress) {
	i.mu.Lock()
	i.progress = p
	i.mu.Unlock()
	i.notify()
}

func (i *OmniInstaller) notify() {
	snap := i.Snapshot()
	i.mu.Lock()
	subs := make([]chan OmniInstallerSnapshot, 0, len(i.subscribers))
	for ch := range i.subscribers {
		subs = append(subs, ch)
	}
	i.mu.Unlock()
	for _, ch := range subs {
		i.deliver(ch, snap)
	}
}

func (i *OmniInstaller) deliver(ch chan OmniInstallerSnapshot, snap OmniInstallerSnapshot) {
	i.mu.Lock()
	defer i.mu.Unlock()
	if _, ok := i.subscribers[ch]; !ok {
		return
	}
	select {
	case ch <- snap:
	default:
		select {
		case <-ch:
		default:
		}
		select {
		case ch <- snap:
		default:
		}
	}
}

// Cancel aborts any active runtime or model download operation.
func (i *OmniInstaller) Cancel() {
	i.mu.Lock()
	cancel := i.cancelFn
	i.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (i *OmniInstaller) beginOp(parent context.Context) (context.Context, func(err error)) {
	ctx, cancel := context.WithCancel(parent)
	i.mu.Lock()
	i.busy = true
	i.lastError = ""
	i.cancelFn = cancel
	i.mu.Unlock()
	i.notify()
	return ctx, func(err error) {
		cancel()
		i.mu.Lock()
		i.busy = false
		i.cancelFn = nil
		if err != nil {
			if errors.Is(err, context.Canceled) {
				i.progress.Stage = OmniStageCanceled
			} else {
				i.progress.Stage = OmniStageFailed
				i.lastError = err.Error()
			}
		} else {
			i.progress.Stage = OmniStageReady
			i.lastError = ""
		}
		i.mu.Unlock()
		i.notify()
	}
}

// EnsureAll installs the runtime (if missing) and ensures modelID is available
// locally (reusing existing local weights before downloading).
func (i *OmniInstaller) EnsureAll(ctx context.Context, modelID string) (binaryPath, modelDir string, err error) {
	i.opMu.Lock()
	defer i.opMu.Unlock()
	opCtx, finish := i.beginOp(ctx)
	defer func() { finish(err) }()
	if strings.TrimSpace(modelID) == "" {
		modelID = i.RecommendedModel()
	}
	binaryPath, err = i.installRuntimeLocked(opCtx)
	if err != nil {
		return "", "", err
	}
	modelDir, err = i.installModelLocked(opCtx, modelID)
	if err != nil {
		return "", "", err
	}
	return binaryPath, modelDir, nil
}

// InstallRuntime downloads, verifies SHA-256, selectively extracts, clears
// com.apple.quarantine (never re-signing), and atomically installs the runtime.
func (i *OmniInstaller) InstallRuntime(ctx context.Context) (binaryPath string, err error) {
	i.opMu.Lock()
	defer i.opMu.Unlock()
	opCtx, finish := i.beginOp(ctx)
	defer func() { finish(err) }()
	return i.installRuntimeLocked(opCtx)
}

func (i *OmniInstaller) installRuntimeLocked(ctx context.Context) (string, error) {
	if binPath, _, _, err := i.LocateRuntime(); err == nil {
		return binPath, nil
	}
	home := i.home()
	if err := checkOmniManagedDir(home); err != nil {
		return "", err
	}
	runtimesRoot := filepath.Join(buildinfo.DefaultOmniDir(home), "runtimes")
	if err := os.MkdirAll(runtimesRoot, 0o700); err != nil {
		return "", err
	}
	archivePart := filepath.Join(runtimesRoot, i.runtimeTag+".tar.gz.part")
	if err := i.downloadFileResumable(ctx, i.runtimeURL, archivePart, 0, i.runtimeSHA256, OmniInstallProgress{
		Stage:  OmniStageDownloadingRuntime,
		Target: i.runtimeTag,
		File:   path.Base(i.runtimeURL),
		Source: i.runtimeURL,
	}); err != nil {
		return "", err
	}
	i.setProgress(OmniInstallProgress{
		Stage:  OmniStageExtractingRuntime,
		Target: i.runtimeTag,
		File:   path.Base(i.runtimeURL),
	})
	stagingDir, err := os.MkdirTemp(runtimesRoot, ".staging-*")
	if err != nil {
		return "", err
	}
	cleanupStaging := true
	defer func() {
		if cleanupStaging {
			_ = os.RemoveAll(stagingDir)
		}
	}()
	files, err := extractOmniRuntimeTarGz(archivePart, stagingDir, i.removeQuarantineFn)
	if err != nil {
		return "", err
	}
	finalDir := filepath.Join(runtimesRoot, i.runtimeTag)
	if err := os.RemoveAll(finalDir); err != nil {
		return "", err
	}
	if err := os.Rename(stagingDir, finalDir); err != nil {
		return "", err
	}
	cleanupStaging = false
	manifest := OmniManifest{
		Tag:                i.runtimeTag,
		ArchiveSHA256:      i.runtimeSHA256,
		Arch:               runtime.GOOS + "-" + runtime.GOARCH,
		Files:              files,
		InstalledAt:        time.Now().UTC(),
		SupportsCacheLimit: true,
	}
	if err := writePrivateJSON(filepath.Join(finalDir, "manifest.json"), manifest); err != nil {
		return "", err
	}
	_ = os.Remove(archivePart)
	return filepath.Join(finalDir, "bin", omniServerBinaryName), nil
}

func extractOmniRuntimeTarGz(archivePath, destDir string, stripQuarantine func(string) error) (map[string]int64, error) {
	f, err := os.Open(archivePath)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return nil, fmt.Errorf("sglang-omni: invalid runtime gzip archive: %w", err)
	}
	defer gz.Close()

	tr := tar.NewReader(gz)
	binDir := filepath.Join(destDir, "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		return nil, err
	}
	extracted := make(map[string]int64)
	type pendingLink struct {
		dest   string
		target string
		key    string
	}
	var links []pendingLink

	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("sglang-omni: reading runtime archive: %w", err)
		}
		relDest, isBin, ok := matchOmniArchiveMember(hdr.Name)
		if !ok {
			continue
		}
		targetPath := filepath.Join(destDir, filepath.FromSlash(relDest))
		if !isPathWithin(resolveCleanPath(destDir), resolveCleanPath(targetPath)) {
			return nil, fmt.Errorf("sglang-omni: archive entry escapes destination: %q", hdr.Name)
		}
		switch hdr.Typeflag {
		case tar.TypeReg, tar.TypeRegA:
			if err := os.MkdirAll(filepath.Dir(targetPath), 0o755); err != nil {
				return nil, err
			}
			mode := os.FileMode(0o644)
			if isBin && path.Base(relDest) == omniServerBinaryName {
				mode = 0o755
			} else if isBin && strings.HasSuffix(relDest, ".dylib") {
				mode = 0o755
			}
			out, err := os.OpenFile(targetPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, mode)
			if err != nil {
				return nil, err
			}
			n, copyErr := io.Copy(out, tr)
			closeErr := out.Close()
			if copyErr != nil {
				return nil, copyErr
			}
			if closeErr != nil {
				return nil, closeErr
			}
			if stripQuarantine != nil {
				if qerr := stripQuarantine(targetPath); qerr != nil {
					return nil, fmt.Errorf("sglang-omni: clearing quarantine on %s: %w", relDest, qerr)
				}
			}
			extracted[relDest] = n
		case tar.TypeSymlink:
			if !isBin {
				continue
			}
			linkName := hdr.Linkname
			if strings.Contains(linkName, "/") || strings.Contains(linkName, "\\") || !omniAllowedRuntimeBins[linkName] {
				continue
			}
			links = append(links, pendingLink{dest: targetPath, target: linkName, key: relDest})
		}
	}
	for _, l := range links {
		_ = os.Remove(l.dest)
		if err := os.Symlink(l.target, l.dest); err != nil {
			return nil, err
		}
		if fi, err := os.Stat(l.dest); err == nil {
			extracted[l.key] = fi.Size()
		}
	}
	if !isCompleteRuntimeDir(binDir) {
		return nil, errors.New("sglang-omni: extracted runtime is missing required files (qwen3_asr_server, libmlx.dylib, mlx.metallib)")
	}
	return extracted, nil
}

func matchOmniArchiveMember(name string) (relDest string, isBin bool, ok bool) {
	cleaned := path.Clean(strings.TrimPrefix(strings.ReplaceAll(name, "\\", "/"), "./"))
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") || strings.HasPrefix(cleaned, "/") {
		return "", false, false
	}
	if idx := strings.Index(cleaned, "omni/bin/"); idx >= 0 {
		sub := cleaned[idx+len("omni/bin/"):]
		if sub != "" && !strings.Contains(sub, "/") && omniAllowedRuntimeBins[sub] {
			return "bin/" + sub, true, true
		}
		return "", false, false
	}
	if strings.HasPrefix(cleaned, "bin/") {
		sub := strings.TrimPrefix(cleaned, "bin/")
		if sub != "" && !strings.Contains(sub, "/") && omniAllowedRuntimeBins[sub] {
			return "bin/" + sub, true, true
		}
		return "", false, false
	}
	if idx := strings.Index(cleaned, "LICENSES/omni/"); idx >= 0 {
		sub := cleaned[idx+len("LICENSES/omni/"):]
		if isSafeRelativeFile(sub) {
			return "LICENSES/omni/" + sub, false, true
		}
	}
	return "", false, false
}

// InstallModel returns an existing complete local model path (strictly read-only
// reuse) or downloads the model from Hugging Face / hf-mirror with resume support.
func (i *OmniInstaller) InstallModel(ctx context.Context, modelID string) (dir string, err error) {
	i.opMu.Lock()
	defer i.opMu.Unlock()
	opCtx, finish := i.beginOp(ctx)
	defer func() { finish(err) }()
	return i.installModelLocked(opCtx, modelID)
}

func (i *OmniInstaller) installModelLocked(ctx context.Context, modelID string) (string, error) {
	spec, ok := LookupOmniModel(modelID)
	if !ok {
		return "", fmt.Errorf("sglang-omni: unknown model %q", modelID)
	}
	if existing, found := i.ResolveModel(spec.ID); found {
		return existing.Path, nil
	}
	home := i.home()
	if err := checkOmniManagedDir(home); err != nil {
		return "", err
	}
	cfg := i.Config()
	i.setProgress(OmniInstallProgress{
		Stage:  OmniStageProbingSource,
		Target: spec.ID,
	})
	sources := i.selectHFSources(ctx, spec, cfg.HFMirrorMode)
	if len(sources) == 0 {
		return "", errors.New("sglang-omni: no Hugging Face endpoint configured")
	}

	var (
		files      []omniHFFile
		activeBase string
		lastErr    error
	)
	for _, base := range sources {
		list, err := i.listHFModelTree(ctx, base, spec.Repo, spec.Revision)
		if err == nil && len(list) > 0 {
			files = list
			activeBase = base
			break
		}
		lastErr = err
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
	}
	if len(files) == 0 {
		if lastErr == nil {
			lastErr = errors.New("empty file list")
		}
		return "", fmt.Errorf("sglang-omni: failed to list %s files: %w", spec.Repo, lastErr)
	}

	modelsParent := filepath.Join(buildinfo.DefaultModelsDir(home), "mlx-community")
	if err := os.MkdirAll(modelsParent, 0o755); err != nil {
		return "", err
	}
	targetDir := filepath.Join(modelsParent, spec.RepoName)
	stagingDir := targetDir + ".staging"
	if err := os.MkdirAll(stagingDir, 0o755); err != nil {
		return "", err
	}

	var totalBytes int64
	for _, f := range files {
		totalBytes += f.Size
	}
	var completedBytes int64
	startedAt := time.Now()

	for idx, file := range files {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		destFinal := filepath.Join(stagingDir, filepath.FromSlash(file.Path))
		if !isPathWithin(resolveCleanPath(stagingDir), resolveCleanPath(destFinal)) {
			return "", fmt.Errorf("sglang-omni: unsafe model file path %q", file.Path)
		}
		if fi, err := os.Stat(destFinal); err == nil && fi.Mode().IsRegular() && (file.Size == 0 || fi.Size() == file.Size) {
			if file.SHA256 == "" || verifyFileSHA256(destFinal, file.SHA256) == nil {
				completedBytes += fi.Size()
				continue
			}
			_ = os.Remove(destFinal)
		}
		if err := os.MkdirAll(filepath.Dir(destFinal), 0o755); err != nil {
			return "", err
		}
		partPath := destFinal + ".part"
		var fileErr error
		order := reorderBaseFirst(sources, activeBase)
		for _, base := range order {
			fileURL := fmt.Sprintf("%s/%s/resolve/%s/%s", base, spec.Repo, url.PathEscape(spec.Revision), escapeRelPath(file.Path))
			fileErr = i.downloadFileResumableWithBase(ctx, fileURL, partPath, file.Size, file.SHA256, completedBytes, totalBytes, startedAt, OmniInstallProgress{
				Stage:     OmniStageDownloadingModel,
				Target:    spec.ID,
				File:      file.Path,
				FileIndex: idx + 1,
				FileCount: len(files),
				Source:    base,
			})
			if fileErr == nil {
				activeBase = base
				break
			}
			if ctx.Err() != nil {
				return "", ctx.Err()
			}
		}
		if fileErr != nil {
			return "", fileErr
		}
		if err := os.Rename(partPath, destFinal); err != nil {
			return "", err
		}
		if fi, err := os.Stat(destFinal); err == nil {
			completedBytes += fi.Size()
		}
	}

	i.setProgress(OmniInstallProgress{
		Stage:           OmniStageVerifying,
		Target:          spec.ID,
		DownloadedBytes: totalBytes,
		TotalBytes:      totalBytes,
		FileIndex:       len(files),
		FileCount:       len(files),
		Source:          activeBase,
	})
	if !IsValidOmniModelDir(stagingDir) {
		_ = os.RemoveAll(stagingDir)
		return "", fmt.Errorf("sglang-omni: downloaded model %s is incomplete", spec.ID)
	}
	if err := os.RemoveAll(targetDir); err != nil {
		return "", err
	}
	if err := os.Rename(stagingDir, targetDir); err != nil {
		return "", err
	}
	return targetDir, nil
}

type omniHFFile struct {
	Path   string
	Size   int64
	SHA256 string
}

func (i *OmniInstaller) listHFModelTree(ctx context.Context, base, repo, revision string) ([]omniHFFile, error) {
	endpoint := fmt.Sprintf("%s/api/models/%s/tree/%s", base, repo, url.PathEscape(revision))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	resp, err := i.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d from %s", resp.StatusCode, base)
	}
	var raw []struct {
		Type string `json:"type"`
		Path string `json:"path"`
		Size int64  `json:"size"`
		LFS  *struct {
			OID  string `json:"oid"`
			Size int64  `json:"size"`
		} `json:"lfs"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&raw); err != nil {
		return nil, err
	}
	var files []omniHFFile
	for _, entry := range raw {
		if entry.Type != "file" || !isSafeRelativeFile(entry.Path) {
			continue
		}
		f := omniHFFile{Path: entry.Path, Size: entry.Size}
		if entry.LFS != nil {
			if entry.LFS.Size > 0 {
				f.Size = entry.LFS.Size
			}
			oid := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(entry.LFS.OID)), "sha256:")
			if len(oid) == 64 {
				f.SHA256 = oid
			}
		}
		files = append(files, f)
	}
	slices.SortFunc(files, func(a, b omniHFFile) int {
		return strings.Compare(a.Path, b.Path)
	})
	return files, nil
}

func (i *OmniInstaller) selectHFSources(ctx context.Context, spec OmniModelSpec, mode string) []string {
	var candidates []string
	if i.hfOrigin != "" {
		candidates = append(candidates, i.hfOrigin)
	}
	if i.hfMirror != "" && i.hfMirror != i.hfOrigin {
		candidates = append(candidates, i.hfMirror)
	}
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "huggingface":
		return reorderBaseFirst(candidates, i.hfOrigin)
	case "mirror":
		return reorderBaseFirst(candidates, i.hfMirror)
	}
	if len(candidates) <= 1 {
		return candidates
	}
	type probeResult struct {
		base string
		rtt  time.Duration
		ok   bool
	}
	results := make(chan probeResult, len(candidates))
	probeClient := *i.httpClient
	probeClient.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	pctx, cancel := context.WithTimeout(ctx, omniProbeTimeout)
	defer cancel()

	for _, base := range candidates {
		go func(b string) {
			probeURL := fmt.Sprintf("%s/%s/resolve/%s/config.json", b, spec.Repo, url.PathEscape(spec.Revision))
			req, err := http.NewRequestWithContext(pctx, http.MethodHead, probeURL, nil)
			if err != nil {
				results <- probeResult{base: b}
				return
			}
			start := time.Now()
			resp, err := probeClient.Do(req)
			if err != nil {
				results <- probeResult{base: b}
				return
			}
			_ = resp.Body.Close()
			ok := resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusFound || resp.StatusCode == http.StatusTemporaryRedirect || resp.StatusCode == http.StatusPermanentRedirect || resp.StatusCode == http.StatusMovedPermanently
			results <- probeResult{base: b, rtt: time.Since(start), ok: ok}
		}(base)
	}

	var best string
	var bestRTT time.Duration
	for range candidates {
		res := <-results
		if res.ok && (best == "" || res.rtt < bestRTT) {
			best = res.base
			bestRTT = res.rtt
		}
	}
	if best == "" {
		return candidates
	}
	return reorderBaseFirst(candidates, best)
}

func reorderBaseFirst(list []string, first string) []string {
	if first == "" || len(list) <= 1 {
		return slices.Clone(list)
	}
	out := make([]string, 0, len(list))
	found := false
	for _, item := range list {
		if item == first {
			out = append([]string{item}, out...)
			found = true
		} else {
			out = append(out, item)
		}
	}
	if !found {
		return slices.Clone(list)
	}
	return out
}

func escapeRelPath(p string) string {
	parts := strings.Split(p, "/")
	for idx, seg := range parts {
		parts[idx] = url.PathEscape(seg)
	}
	return strings.Join(parts, "/")
}

func (i *OmniInstaller) downloadFileResumable(ctx context.Context, rawURL, partPath string, expectedSize int64, expectedSHA256 string, baseProgress OmniInstallProgress) error {
	return i.downloadFileResumableWithBase(ctx, rawURL, partPath, expectedSize, expectedSHA256, 0, expectedSize, time.Now(), baseProgress)
}

func (i *OmniInstaller) downloadFileResumableWithBase(ctx context.Context, rawURL, partPath string, expectedSize int64, expectedSHA256 string, completedBase, grandTotal int64, startedAt time.Time, baseProgress OmniInstallProgress) error {
	if err := os.MkdirAll(filepath.Dir(partPath), 0o755); err != nil {
		return err
	}
	var offset int64
	if fi, err := os.Stat(partPath); err == nil && fi.Mode().IsRegular() {
		offset = fi.Size()
		if expectedSize > 0 && offset == expectedSize {
			if expectedSHA256 == "" || verifyFileSHA256(partPath, expectedSHA256) == nil {
				return nil
			}
			_ = os.Remove(partPath)
			offset = 0
		} else if expectedSize > 0 && offset > expectedSize {
			_ = os.Remove(partPath)
			offset = 0
		}
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return err
	}
	if offset > 0 {
		req.Header.Set("Range", "bytes="+strconv.FormatInt(offset, 10)+"-")
	}
	resp, err := i.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	flags := os.O_CREATE | os.O_WRONLY
	switch resp.StatusCode {
	case http.StatusPartialContent:
		flags |= os.O_APPEND
	case http.StatusOK:
		flags |= os.O_TRUNC
		offset = 0
	case http.StatusRequestedRangeNotSatisfiable:
		if expectedSize > 0 && offset >= expectedSize {
			if expectedSHA256 == "" || verifyFileSHA256(partPath, expectedSHA256) == nil {
				return nil
			}
		}
		_ = os.Remove(partPath)
		return fmt.Errorf("sglang-omni: range rejected for %s (HTTP 416)", baseProgress.File)
	default:
		return fmt.Errorf("sglang-omni: download %s returned HTTP %d", baseProgress.File, resp.StatusCode)
	}

	if grandTotal <= 0 {
		if expectedSize > 0 {
			grandTotal = completedBase + expectedSize
		} else if resp.ContentLength > 0 {
			grandTotal = completedBase + offset + resp.ContentLength
		}
	}

	out, err := os.OpenFile(partPath, flags, 0o644)
	if err != nil {
		return err
	}
	written := offset
	buf := make([]byte, 64<<10)
	lastReport := time.Time{}
	var copyErr error
	for {
		if err := ctx.Err(); err != nil {
			copyErr = err
			break
		}
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			if _, werr := out.Write(buf[:n]); werr != nil {
				copyErr = werr
				break
			}
			written += int64(n)
			if time.Since(lastReport) >= 120*time.Millisecond {
				lastReport = time.Now()
				elapsed := time.Since(startedAt).Seconds()
				speed := 0.0
				if elapsed > 0 {
					speed = float64(completedBase+written) / elapsed
				}
				p := baseProgress
				p.DownloadedBytes = completedBase + written
				p.TotalBytes = grandTotal
				p.SpeedBPS = speed
				i.setProgress(p)
			}
		}
		if rerr != nil {
			if !errors.Is(rerr, io.EOF) {
				copyErr = rerr
			}
			break
		}
	}
	closeErr := out.Close()
	if copyErr != nil {
		return copyErr
	}
	if closeErr != nil {
		return closeErr
	}
	if expectedSize > 0 && written != expectedSize {
		return fmt.Errorf("sglang-omni: incomplete download for %s (%d/%d bytes)", baseProgress.File, written, expectedSize)
	}
	if expectedSHA256 != "" {
		if err := verifyFileSHA256(partPath, expectedSHA256); err != nil {
			_ = os.Remove(partPath)
			return fmt.Errorf("sglang-omni: checksum mismatch for %s: %w", baseProgress.File, err)
		}
	}
	p := baseProgress
	p.DownloadedBytes = completedBase + written
	p.TotalBytes = grandTotal
	i.setProgress(p)
	return nil
}

func verifyFileSHA256(path, expectedHex string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return err
	}
	got := hex.EncodeToString(h.Sum(nil))
	if !strings.EqualFold(got, strings.TrimSpace(expectedHex)) {
		return fmt.Errorf("got %s, want %s", got, expectedHex)
	}
	return nil
}
