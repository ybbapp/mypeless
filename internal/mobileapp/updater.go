package mobileapp

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/ybbapp/mypeless/internal/updater"
)

// mobileChannel can be overridden at link time by build-android.sh for beta APKs.
var mobileChannel = "stable"

const (
	mobileVersionCode        = 3102
	mobileUpdateStateKey     = "mobile-update-state"
	defaultUpdateInitDelay   = 5 * time.Second
	defaultUpdateCooldown    = 6 * time.Hour
	defaultUpdateBusyRetry   = 30 * time.Second
	defaultUpdateDLTimeout   = 10 * time.Minute
	maxUpdateNotesRunes      = 160
	updateProgressMinPercent = 1
)

func currentMobileChannel() string {
	ch := strings.ToLower(strings.TrimSpace(mobileChannel))
	if ch == "beta" {
		return "beta"
	}
	if strings.Contains(strings.ToLower(defaultBaseURL), "beta") {
		return "beta"
	}
	return "stable"
}

type mobileUpdatePhase int

const (
	mobileUpdateIdle mobileUpdatePhase = iota
	mobileUpdateChecking
	mobileUpdateAvailable
	mobileUpdateDownloading
	mobileUpdateReady
	mobileUpdateNeedsPermission
	mobileUpdateInstalling
	mobileUpdateError
)

type mobileUpdateSnapshot struct {
	Phase            mobileUpdatePhase
	CurrentVersion   string
	TargetVersion    string
	VersionCode      int
	ReleaseNotes     string
	SHA256           string
	Downloaded       int64
	Total            int64
	Percent          int
	APKPath          string
	Manual           bool
	UpToDate         bool
	ErrKey           string
	Err              error
	LastCheckedAt    time.Time
	DismissedVersion string
}

func (s mobileUpdateSnapshot) bannerVisible() bool {
	switch s.Phase {
	case mobileUpdateAvailable:
		return s.TargetVersion != "" && s.TargetVersion != s.DismissedVersion
	case mobileUpdateDownloading, mobileUpdateReady, mobileUpdateNeedsPermission:
		return s.TargetVersion != ""
	case mobileUpdateError:
		return s.Manual || s.TargetVersion != ""
	default:
		return false
	}
}

type mobileUpdateCacheInfo struct {
	CacheDir           string `json:"cacheDir"`
	CanInstallPackages bool   `json:"canInstallPackages"`
}

type mobileUpdateInstallResult struct {
	Started         bool `json:"started"`
	NeedsPermission bool `json:"needsPermission"`
}

type mobileUpdateBridge interface {
	CacheInfo(ctx context.Context, keepPath string) (mobileUpdateCacheInfo, error)
	InstallAPK(ctx context.Context, apkPath string) (mobileUpdateInstallResult, error)
	OpenPermissionSettings(ctx context.Context, apkPath string) error
	CleanupAPKs(ctx context.Context, keepPath string) error
}

type mobileUpdatePersistedState struct {
	LastCheckedAt    time.Time `json:"lastCheckedAt,omitempty"`
	DismissedVersion string    `json:"dismissedVersion,omitempty"`
}

type mobileUpdaterConfig struct {
	Enabled            bool
	CurrentVersion     string
	CurrentVersionCode int
	Channel            string
	Repo               string
	PublicKey          string
	Target             string
	ManifestURL        string
	Client             *http.Client
	Bridge             mobileUpdateBridge
	CacheDir           string
	InitialDelay       time.Duration
	Cooldown           time.Duration
	BusyRetry          time.Duration
	IsBusy             func() bool
	Now                func() time.Time
	LoadState          func() ([]byte, error)
	SaveState          func([]byte) error
	OnChange           func(mobileUpdateSnapshot)
}

type mobileUpdater struct {
	cfg mobileUpdaterConfig

	mu             sync.Mutex
	snap           mobileUpdateSnapshot
	artifact       *updater.AndroidArtifact
	downloadCancel context.CancelFunc
	startOnce      sync.Once
	loopCtx        context.Context
	loopCancel     context.CancelFunc
	checking       bool
}

func newMobileUpdater(cfg mobileUpdaterConfig) *mobileUpdater {
	if cfg.CurrentVersion == "" {
		cfg.CurrentVersion = currentMobileVersion()
	}
	if cfg.CurrentVersionCode == 0 {
		cfg.CurrentVersionCode = mobileVersionCode
	}
	if cfg.Channel == "" {
		cfg.Channel = currentMobileChannel()
	}
	if cfg.Repo == "" {
		cfg.Repo = updater.DefaultGitHubRepo
	}
	if cfg.PublicKey == "" {
		cfg.PublicKey = updater.DefaultPublicKey
	}
	if cfg.Target == "" {
		cfg.Target = updater.AndroidTargetArm64
	}
	if cfg.InitialDelay == 0 {
		cfg.InitialDelay = defaultUpdateInitDelay
	}
	if cfg.Cooldown == 0 {
		cfg.Cooldown = defaultUpdateCooldown
	}
	if cfg.BusyRetry == 0 {
		cfg.BusyRetry = defaultUpdateBusyRetry
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Bridge == nil {
		cfg.Bridge = newPlatformUpdateBridge()
	}
	u := &mobileUpdater{
		cfg: cfg,
		snap: mobileUpdateSnapshot{
			Phase:          mobileUpdateIdle,
			CurrentVersion: cfg.CurrentVersion,
		},
	}
	if cfg.LoadState != nil {
		if raw, err := cfg.LoadState(); err == nil && len(raw) > 0 {
			var state mobileUpdatePersistedState
			if json.Unmarshal(raw, &state) == nil {
				u.snap.LastCheckedAt = state.LastCheckedAt
				u.snap.DismissedVersion = state.DismissedVersion
			}
		}
	}
	return u
}

func (u *mobileUpdater) enabled() bool {
	return u != nil && u.cfg.Enabled
}

func (u *mobileUpdater) snapshot() mobileUpdateSnapshot {
	if u == nil {
		return mobileUpdateSnapshot{}
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.snap
}

func (u *mobileUpdater) publish(snap mobileUpdateSnapshot) {
	u.mu.Lock()
	u.snap = snap
	u.mu.Unlock()
	if u.cfg.OnChange != nil {
		u.cfg.OnChange(snap)
	}
}

func (u *mobileUpdater) persistStateLocked() {
	if u.cfg.SaveState == nil {
		return
	}
	payload, err := json.Marshal(mobileUpdatePersistedState{
		LastCheckedAt:    u.snap.LastCheckedAt,
		DismissedVersion: u.snap.DismissedVersion,
	})
	if err == nil {
		go u.cfg.SaveState(payload)
	}
}

func (u *mobileUpdater) start(ctx context.Context) {
	if !u.enabled() {
		return
	}
	u.startOnce.Do(func() {
		if ctx == nil {
			ctx = context.Background()
		}
		u.mu.Lock()
		u.loopCtx, u.loopCancel = context.WithCancel(ctx)
		loopCtx := u.loopCtx
		u.mu.Unlock()
		go u.runAutoLoop(loopCtx)
	})
}

func (u *mobileUpdater) stop() {
	if u == nil {
		return
	}
	u.mu.Lock()
	cancelLoop := u.loopCancel
	cancelDL := u.downloadCancel
	u.mu.Unlock()
	if cancelDL != nil {
		cancelDL()
	}
	if cancelLoop != nil {
		cancelLoop()
	}
}

func (u *mobileUpdater) runAutoLoop(ctx context.Context) {
	delay := max(time.Duration(0), u.cfg.InitialDelay)
	timer := time.NewTimer(delay)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		if ctx.Err() != nil {
			return
		}
		if u.cfg.IsBusy != nil && u.cfg.IsBusy() {
			timer.Reset(max(time.Second, u.cfg.BusyRetry))
			continue
		}
		if !u.cooldownElapsed() {
			wait := u.remainingCooldown()
			if wait <= 0 {
				wait = u.cfg.Cooldown
			}
			timer.Reset(wait)
			continue
		}
		u.check(ctx, false)
		timer.Reset(max(time.Minute, u.cfg.Cooldown))
	}
}

func (u *mobileUpdater) cooldownElapsed() bool {
	if u.cfg.Cooldown <= 0 {
		return true
	}
	u.mu.Lock()
	last := u.snap.LastCheckedAt
	u.mu.Unlock()
	if last.IsZero() {
		return true
	}
	return u.cfg.Now().Sub(last) >= u.cfg.Cooldown
}

func (u *mobileUpdater) remainingCooldown() time.Duration {
	u.mu.Lock()
	last := u.snap.LastCheckedAt
	u.mu.Unlock()
	if last.IsZero() {
		return 0
	}
	return max(0, u.cfg.Cooldown-u.cfg.Now().Sub(last))
}

func (u *mobileUpdater) checkNow() {
	if !u.enabled() {
		return
	}
	u.mu.Lock()
	ctx := u.loopCtx
	u.mu.Unlock()
	if ctx == nil {
		ctx = context.Background()
	}
	go u.check(ctx, true)
}

func (u *mobileUpdater) check(ctx context.Context, manual bool) mobileUpdateSnapshot {
	if !u.enabled() {
		return u.snapshot()
	}
	u.mu.Lock()
	if u.checking || u.snap.Phase == mobileUpdateDownloading {
		snap := u.snap
		u.mu.Unlock()
		return snap
	}
	u.checking = true
	prev := u.snap
	u.snap = mobileUpdateSnapshot{
		Phase:            mobileUpdateChecking,
		CurrentVersion:   u.cfg.CurrentVersion,
		TargetVersion:    prev.TargetVersion,
		VersionCode:      prev.VersionCode,
		ReleaseNotes:     prev.ReleaseNotes,
		SHA256:           prev.SHA256,
		APKPath:          prev.APKPath,
		Manual:           manual,
		LastCheckedAt:    prev.LastCheckedAt,
		DismissedVersion: prev.DismissedVersion,
	}
	checkingSnap := u.snap
	u.mu.Unlock()
	if u.cfg.OnChange != nil {
		u.cfg.OnChange(checkingSnap)
	}

	defer func() {
		u.mu.Lock()
		u.checking = false
		u.mu.Unlock()
	}()

	manifestURL := strings.TrimSpace(u.cfg.ManifestURL)
	var err error
	if manifestURL == "" {
		manifestURL, err = updater.AndroidManifestURL(ctx, u.cfg.Client, u.cfg.Repo, u.cfg.Channel, updater.AndroidManifestName)
	}
	var artifact *updater.AndroidArtifact
	if err == nil {
		artifact, err = updater.FetchAndroidArtifact(ctx, u.cfg.Client, manifestURL, u.cfg.PublicKey, u.cfg.Target)
	}

	now := u.cfg.Now()
	if err != nil {
		next := mobileUpdateSnapshot{
			Phase:            mobileUpdateError,
			CurrentVersion:   u.cfg.CurrentVersion,
			Manual:           manual,
			ErrKey:           classifyUpdateError(err),
			Err:              err,
			LastCheckedAt:    prev.LastCheckedAt,
			DismissedVersion: prev.DismissedVersion,
		}
		if manual {
			next.LastCheckedAt = now
			u.mu.Lock()
			u.snap = next
			u.persistStateLocked()
			u.mu.Unlock()
		} else {
			// For silent background check errors, keep previous state discreet unless we had nothing.
			next.Phase = prev.Phase
			if prev.Phase == mobileUpdateChecking || prev.Phase == mobileUpdateError {
				next.Phase = mobileUpdateIdle
			}
			next.TargetVersion = prev.TargetVersion
			next.VersionCode = prev.VersionCode
			next.ReleaseNotes = prev.ReleaseNotes
			next.SHA256 = prev.SHA256
			next.APKPath = prev.APKPath
			next.Err = err
			next.ErrKey = classifyUpdateError(err)
			u.mu.Lock()
			u.snap = next
			u.mu.Unlock()
		}
		if u.cfg.OnChange != nil {
			u.cfg.OnChange(next)
		}
		return next
	}

	isNewer := isNewerAndroidRelease(u.cfg.CurrentVersion, u.cfg.CurrentVersionCode, artifact)
	u.mu.Lock()
	u.snap.LastCheckedAt = now
	if !isNewer {
		u.artifact = nil
		next := mobileUpdateSnapshot{
			Phase:            mobileUpdateIdle,
			CurrentVersion:   u.cfg.CurrentVersion,
			Manual:           manual,
			UpToDate:         manual,
			LastCheckedAt:    now,
			DismissedVersion: prev.DismissedVersion,
		}
		u.snap = next
		u.persistStateLocked()
		u.mu.Unlock()
		if u.cfg.OnChange != nil {
			u.cfg.OnChange(next)
		}
		return next
	}

	// Keep already-verified APK path if the same release was already downloaded.
	apkPath := ""
	phase := mobileUpdateAvailable
	if prev.APKPath != "" && prev.SHA256 == artifact.SHA256 {
		if info, statErr := os.Stat(prev.APKPath); statErr == nil && info.Size() == artifact.Size {
			apkPath = prev.APKPath
			phase = mobileUpdateReady
		}
	}
	u.artifact = artifact
	dismissed := prev.DismissedVersion
	if manual && dismissed == artifact.Version {
		dismissed = ""
	}
	next := mobileUpdateSnapshot{
		Phase:            phase,
		CurrentVersion:   u.cfg.CurrentVersion,
		TargetVersion:    artifact.Version,
		VersionCode:      artifact.VersionCode,
		ReleaseNotes:     summarizeNotes(artifact.Notes),
		SHA256:           artifact.SHA256,
		APKPath:          apkPath,
		Manual:           manual,
		LastCheckedAt:    now,
		DismissedVersion: dismissed,
	}
	u.snap = next
	u.persistStateLocked()
	u.mu.Unlock()
	if u.cfg.OnChange != nil {
		u.cfg.OnChange(next)
	}
	return next
}

func isNewerAndroidRelease(currentVersion string, currentCode int, a *updater.AndroidArtifact) bool {
	if a == nil {
		return false
	}
	cmp := updater.CompareSemver(a.Version, currentVersion)
	if cmp != 0 {
		return cmp > 0
	}
	return currentCode > 0 && a.VersionCode > currentCode
}

func summarizeNotes(raw string) string {
	lines := strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")
	parts := make([]string, 0, 2)
	for _, line := range lines {
		clean := strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(line), "#*-• "))
		if clean == "" {
			continue
		}
		parts = append(parts, clean)
		if len(parts) >= 2 {
			break
		}
	}
	out := strings.Join(parts, "；")
	runes := []rune(out)
	if len(runes) > maxUpdateNotesRunes {
		return string(runes[:maxUpdateNotesRunes-1]) + "…"
	}
	return out
}

func (u *mobileUpdater) startDownloadAndInstall() {
	if !u.enabled() {
		return
	}
	snap := u.snapshot()
	if snap.Phase == mobileUpdateReady || snap.Phase == mobileUpdateNeedsPermission {
		if snap.APKPath != "" {
			go u.installFile(snap.APKPath)
			return
		}
	}
	if snap.Phase == mobileUpdateDownloading {
		return
	}
	u.mu.Lock()
	artifact := u.artifact
	if artifact == nil {
		u.mu.Unlock()
		u.checkNow()
		return
	}
	baseCtx := u.loopCtx
	if baseCtx == nil {
		baseCtx = context.Background()
	}
	dlCtx, cancel := context.WithTimeout(baseCtx, defaultUpdateDLTimeout)
	u.downloadCancel = cancel
	u.mu.Unlock()
	go u.downloadAndInstall(dlCtx, artifact)
}

func (u *mobileUpdater) cancelDownload() {
	if !u.enabled() {
		return
	}
	u.mu.Lock()
	cancel := u.downloadCancel
	u.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (u *mobileUpdater) dismissCurrent() {
	if !u.enabled() {
		return
	}
	u.mu.Lock()
	target := u.snap.TargetVersion
	if target != "" {
		u.snap.DismissedVersion = target
		if u.snap.Phase == mobileUpdateError {
			u.snap.Phase = mobileUpdateIdle
			u.snap.Err = nil
			u.snap.ErrKey = ""
		}
		u.persistStateLocked()
	} else if u.snap.Phase == mobileUpdateError {
		u.snap.Phase = mobileUpdateIdle
		u.snap.Err = nil
		u.snap.ErrKey = ""
	}
	snap := u.snap
	u.mu.Unlock()
	if u.cfg.OnChange != nil {
		u.cfg.OnChange(snap)
	}
}

func (u *mobileUpdater) downloadAndInstall(ctx context.Context, artifact *updater.AndroidArtifact) {
	defer func() {
		u.mu.Lock()
		if u.downloadCancel != nil {
			u.downloadCancel()
			u.downloadCancel = nil
		}
		u.mu.Unlock()
	}()

	pub, err := updater.ParsePublicKey(u.cfg.PublicKey)
	if err != nil {
		u.failDownload(artifact, err)
		return
	}
	if err := updater.ValidateAndroidArtifact(pub, artifact); err != nil {
		u.failDownload(artifact, err)
		return
	}

	cacheDir := strings.TrimSpace(u.cfg.CacheDir)
	if cacheDir == "" && u.cfg.Bridge != nil {
		if info, infoErr := u.cfg.Bridge.CacheInfo(ctx, ""); infoErr == nil && info.CacheDir != "" {
			cacheDir = info.CacheDir
		} else if infoErr != nil {
			u.failDownload(artifact, infoErr)
			return
		}
	}
	if cacheDir == "" {
		u.failDownload(artifact, errors.New("update cache directory unavailable"))
		return
	}
	if err := os.MkdirAll(cacheDir, 0o755); err != nil {
		u.failDownload(artifact, err)
		return
	}

	fileName := fmt.Sprintf("mypeless-remote-%s.apk", sanitizeFileToken(artifact.Version))
	finalPath := filepath.Join(cacheDir, fileName)
	partPath := finalPath + ".part"
	_ = os.Remove(partPath)

	u.publish(mobileUpdateSnapshot{
		Phase:            mobileUpdateDownloading,
		CurrentVersion:   u.cfg.CurrentVersion,
		TargetVersion:    artifact.Version,
		VersionCode:      artifact.VersionCode,
		ReleaseNotes:     summarizeNotes(artifact.Notes),
		SHA256:           artifact.SHA256,
		Total:            artifact.Size,
		Manual:           true,
		LastCheckedAt:    u.snapshot().LastCheckedAt,
		DismissedVersion: u.snapshot().DismissedVersion,
	})

	client := safeHTTPClient(u.cfg.Client)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, artifact.URL, nil)
	if err != nil {
		u.failDownload(artifact, err)
		return
	}
	resp, err := client.Do(req)
	if err != nil {
		if errors.Is(ctx.Err(), context.Canceled) {
			u.restoreAvailable(artifact)
			return
		}
		u.failDownload(artifact, err)
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		u.failDownload(artifact, fmt.Errorf("download HTTP %d", resp.StatusCode))
		return
	}

	out, err := os.OpenFile(partPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		u.failDownload(artifact, err)
		return
	}
	h := sha256.New()
	total := artifact.Size
	if total <= 0 && resp.ContentLength > 0 {
		total = resp.ContentLength
	}
	buf := make([]byte, 32<<10)
	var downloaded int64
	lastPct := -1
	writeErr := func() error {
		for {
			n, readErr := resp.Body.Read(buf)
			if n > 0 {
				if downloaded+int64(n) > updater.MaxAndroidAPKSize {
					return updater.ErrSizeMismatch
				}
				if _, err := out.Write(buf[:n]); err != nil {
					return err
				}
				_, _ = h.Write(buf[:n])
				downloaded += int64(n)
				pct := 0
				if total > 0 {
					pct = min(100, int(100*float64(downloaded)/float64(total)))
				}
				if pct != lastPct && (pct-lastPct >= updateProgressMinPercent || pct == 100) {
					lastPct = pct
					snap := u.snapshot()
					snap.Phase = mobileUpdateDownloading
					snap.Downloaded = downloaded
					snap.Total = total
					snap.Percent = pct
					u.publish(snap)
				}
			}
			if readErr == io.EOF {
				return nil
			}
			if readErr != nil {
				return readErr
			}
		}
	}()
	closeErr := out.Close()
	if writeErr != nil {
		_ = os.Remove(partPath)
		if errors.Is(ctx.Err(), context.Canceled) {
			u.restoreAvailable(artifact)
			return
		}
		u.failDownload(artifact, writeErr)
		return
	}
	if closeErr != nil {
		_ = os.Remove(partPath)
		u.failDownload(artifact, closeErr)
		return
	}

	digest := h.Sum(nil)
	if err := updater.VerifyAndroidPayload(pub, digest, downloaded, artifact); err != nil {
		_ = os.Remove(partPath)
		u.failDownload(artifact, err)
		return
	}
	if err := os.Rename(partPath, finalPath); err != nil {
		_ = os.Remove(partPath)
		u.failDownload(artifact, err)
		return
	}
	if u.cfg.Bridge != nil {
		_ = u.cfg.Bridge.CleanupAPKs(ctx, finalPath)
	}

	prev := u.snapshot()
	u.publish(mobileUpdateSnapshot{
		Phase:            mobileUpdateReady,
		CurrentVersion:   u.cfg.CurrentVersion,
		TargetVersion:    artifact.Version,
		VersionCode:      artifact.VersionCode,
		ReleaseNotes:     summarizeNotes(artifact.Notes),
		SHA256:           hex.EncodeToString(digest),
		Downloaded:       downloaded,
		Total:            artifact.Size,
		Percent:          100,
		APKPath:          finalPath,
		Manual:           true,
		LastCheckedAt:    prev.LastCheckedAt,
		DismissedVersion: prev.DismissedVersion,
	})
	u.installFile(finalPath)
}

func (u *mobileUpdater) installFile(apkPath string) {
	if u.cfg.Bridge == nil {
		return
	}
	res, err := u.cfg.Bridge.InstallAPK(context.Background(), apkPath)
	prev := u.snapshot()
	if err != nil {
		prev.Phase = mobileUpdateError
		prev.Manual = true
		prev.Err = err
		prev.ErrKey = "mobile.update.error.install"
		u.publish(prev)
		return
	}
	if res.NeedsPermission {
		prev.Phase = mobileUpdateNeedsPermission
		prev.Manual = true
		prev.Err = nil
		prev.ErrKey = ""
		u.publish(prev)
		return
	}
	if res.Started {
		prev.Phase = mobileUpdateInstalling
		prev.Manual = true
		prev.Err = nil
		prev.ErrKey = ""
		u.publish(prev)
	}
}

func (u *mobileUpdater) openInstallPermissionSettings() {
	if !u.enabled() || u.cfg.Bridge == nil {
		return
	}
	apkPath := u.snapshot().APKPath
	go func() {
		if err := u.cfg.Bridge.OpenPermissionSettings(context.Background(), apkPath); err != nil {
			prev := u.snapshot()
			prev.Phase = mobileUpdateError
			prev.Manual = true
			prev.Err = err
			prev.ErrKey = "mobile.update.error.permission"
			u.publish(prev)
		}
	}()
}

func (u *mobileUpdater) onPermissionResult(allowed bool, pendingPath string) {
	if !u.enabled() {
		return
	}
	snap := u.snapshot()
	if !allowed {
		return
	}
	targetPath := snap.APKPath
	if targetPath == "" {
		targetPath = pendingPath
	}
	if targetPath == "" {
		return
	}
	if snap.Phase == mobileUpdateNeedsPermission || snap.Phase == mobileUpdateReady {
		go u.installFile(targetPath)
	}
}

func (u *mobileUpdater) restoreAvailable(artifact *updater.AndroidArtifact) {
	prev := u.snapshot()
	u.publish(mobileUpdateSnapshot{
		Phase:            mobileUpdateAvailable,
		CurrentVersion:   u.cfg.CurrentVersion,
		TargetVersion:    artifact.Version,
		VersionCode:      artifact.VersionCode,
		ReleaseNotes:     summarizeNotes(artifact.Notes),
		SHA256:           artifact.SHA256,
		Manual:           false,
		LastCheckedAt:    prev.LastCheckedAt,
		DismissedVersion: prev.DismissedVersion,
	})
}

func (u *mobileUpdater) failDownload(artifact *updater.AndroidArtifact, err error) {
	prev := u.snapshot()
	version := prev.TargetVersion
	code := prev.VersionCode
	notes := prev.ReleaseNotes
	sha := prev.SHA256
	if artifact != nil {
		version = artifact.Version
		code = artifact.VersionCode
		notes = summarizeNotes(artifact.Notes)
		sha = artifact.SHA256
	}
	u.publish(mobileUpdateSnapshot{
		Phase:            mobileUpdateError,
		CurrentVersion:   u.cfg.CurrentVersion,
		TargetVersion:    version,
		VersionCode:      code,
		ReleaseNotes:     notes,
		SHA256:           sha,
		Manual:           true,
		ErrKey:           classifyUpdateError(err),
		Err:              err,
		LastCheckedAt:    prev.LastCheckedAt,
		DismissedVersion: prev.DismissedVersion,
	})
}

func classifyUpdateError(err error) string {
	switch {
	case errors.Is(err, updater.ErrDigestMismatch),
		errors.Is(err, updater.ErrSizeMismatch),
		errors.Is(err, updater.ErrInvalidSignature):
		return "mobile.update.error.verify"
	case errors.Is(err, updater.ErrInsecureURL):
		return "mobile.update.error.insecure"
	case errors.Is(err, updater.ErrInvalidManifest):
		return "mobile.update.error.manifest"
	default:
		return "mobile.update.error.network"
	}
}

func sanitizeFileToken(raw string) string {
	raw = strings.TrimLeft(strings.TrimSpace(raw), "vV")
	var b strings.Builder
	for _, r := range raw {
		if (r >= '0' && r <= '9') || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || r == '.' || r == '-' || r == '_' {
			b.WriteRune(r)
		}
	}
	if b.Len() == 0 {
		return "latest"
	}
	return b.String()
}

func safeHTTPClient(base *http.Client) *http.Client {
	var c http.Client
	if base != nil {
		c = *base
	}
	c.Timeout = 0
	prev := c.CheckRedirect
	c.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if !updater.IsAllowedUpdateURL(req.URL.String()) {
			return updater.ErrInsecureURL
		}
		if prev != nil {
			return prev(req, via)
		}
		if len(via) >= 10 {
			return errors.New("stopped after 10 redirects")
		}
		return nil
	}
	return &c
}
