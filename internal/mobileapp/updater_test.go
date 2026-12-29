package mobileapp

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/updater"
)

type fakeUpdateBridge struct {
	mu          sync.Mutex
	cacheDir    string
	installs    []string
	cleaned     []string
	permOpens   []string
	needsPerm   bool
	installErr  error
	onInstallFn func()
}

func (b *fakeUpdateBridge) CacheInfo(context.Context, string) (mobileUpdateCacheInfo, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return mobileUpdateCacheInfo{CacheDir: b.cacheDir, CanInstallPackages: !b.needsPerm}, nil
}

func (b *fakeUpdateBridge) InstallAPK(_ context.Context, path string) (mobileUpdateInstallResult, error) {
	b.mu.Lock()
	b.installs = append(b.installs, path)
	err := b.installErr
	needsPerm := b.needsPerm
	fn := b.onInstallFn
	b.mu.Unlock()
	if fn != nil {
		fn()
	}
	if err != nil {
		return mobileUpdateInstallResult{}, err
	}
	if needsPerm {
		return mobileUpdateInstallResult{Started: false, NeedsPermission: true}, nil
	}
	return mobileUpdateInstallResult{Started: true}, nil
}

func (b *fakeUpdateBridge) OpenPermissionSettings(_ context.Context, path string) error {
	b.mu.Lock()
	b.permOpens = append(b.permOpens, path)
	b.mu.Unlock()
	return nil
}

func (b *fakeUpdateBridge) CleanupAPKs(_ context.Context, keepPath string) error {
	b.mu.Lock()
	b.cleaned = append(b.cleaned, keepPath)
	b.mu.Unlock()
	return nil
}

func newSignedUpdateServer(t *testing.T, apkBytes []byte, version string, versionCode int, notes string, tamperManifestSHA bool, serveCorruptAPK bool) (*httptest.Server, string) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pubB64 := base64.StdEncoding.EncodeToString(pub)
	sum := sha256.Sum256(apkBytes)
	shaHex := hex.EncodeToString(sum[:])
	sig := updater.SignDigest(priv, sum[:])
	if tamperManifestSHA {
		sum[0] ^= 0xff
		shaHex = hex.EncodeToString(sum[:])
	}

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/update-android-arm64.json":
			_ = json.NewEncoder(w).Encode(updater.Manifest{
				Version:     version,
				VersionCode: versionCode,
				URL:         srv.URL + "/app.apk",
				SHA256:      shaHex,
				Size:        int64(len(apkBytes)),
				Signature:   sig,
				Notes:       notes,
			})
		case "/app.apk":
			data := apkBytes
			if serveCorruptAPK {
				data = append([]byte(nil), apkBytes...)
				data[0] ^= 0xff
			}
			w.Header().Set("Content-Type", "application/vnd.android.package-archive")
			_, _ = w.Write(data)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, pubB64
}

func waitForPhase(t *testing.T, u *mobileUpdater, want mobileUpdatePhase) mobileUpdateSnapshot {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		snap := u.snapshot()
		if snap.Phase == want {
			return snap
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for phase %d, got %+v", want, u.snapshot())
	return mobileUpdateSnapshot{}
}

func TestIsNewerAndroidRelease(t *testing.T) {
	cases := []struct {
		curVer  string
		curCode int
		art     *updater.AndroidArtifact
		want    bool
	}{
		{"0.3.102", 3102, &updater.AndroidArtifact{Version: "0.3.103", VersionCode: 3103}, true},
		{"0.3.102", 3102, &updater.AndroidArtifact{Version: "0.3.102", VersionCode: 3103}, true},
		{"0.3.102", 3102, &updater.AndroidArtifact{Version: "0.3.102", VersionCode: 3102}, false},
		{"0.3.103", 3103, &updater.AndroidArtifact{Version: "0.3.102", VersionCode: 3102}, false},
		{"0.3.102", 3102, &updater.AndroidArtifact{Version: "0.3.102-beta.1", VersionCode: 3103}, false},
		{"0.3.102-beta.1", 3102, &updater.AndroidArtifact{Version: "0.3.102", VersionCode: 3102}, true},
	}
	for _, tc := range cases {
		if got := isNewerAndroidRelease(tc.curVer, tc.curCode, tc.art); got != tc.want {
			t.Errorf("isNewer(%q, %d, %+v) = %v, want %v", tc.curVer, tc.curCode, tc.art, got, tc.want)
		}
	}
}

func TestCurrentMobileChannel(t *testing.T) {
	prevCh, prevURL := mobileChannel, defaultBaseURL
	t.Cleanup(func() { mobileChannel = prevCh; defaultBaseURL = prevURL })

	mobileChannel = "stable"
	defaultBaseURL = "https://mypeless.ybbapp.com"
	if got := currentMobileChannel(); got != "stable" {
		t.Fatalf("got %q, want stable", got)
	}
	defaultBaseURL = "https://mypeless-beta.ybbapp.com"
	if got := currentMobileChannel(); got != "beta" {
		t.Fatalf("got %q, want beta", got)
	}
	mobileChannel = "beta"
	defaultBaseURL = "https://mypeless.ybbapp.com"
	if got := currentMobileChannel(); got != "beta" {
		t.Fatalf("got %q, want beta", got)
	}
}

func TestMobileUpdaterCooldownAndBusyDeferral(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		http.Error(w, "nope", http.StatusNotFound)
	}))
	defer srv.Close()

	now := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	var busy atomic.Bool
	busy.Store(true)

	stateBytes, _ := json.Marshal(mobileUpdatePersistedState{LastCheckedAt: now.Add(-1 * time.Hour)})
	u := newMobileUpdater(mobileUpdaterConfig{
		Enabled:      true,
		ManifestURL:  srv.URL + "/update-android-arm64.json",
		Client:       srv.Client(),
		InitialDelay: 10 * time.Millisecond,
		Cooldown:     6 * time.Hour,
		BusyRetry:    20 * time.Millisecond,
		IsBusy:       busy.Load,
		Now:          func() time.Time { return now },
		LoadState:    func() ([]byte, error) { return stateBytes, nil },
	})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	u.start(ctx)
	time.Sleep(60 * time.Millisecond)
	if hits.Load() != 0 {
		t.Fatalf("expected 0 hits while busy, got %d", hits.Load())
	}

	// Even when no longer busy, 6h cooldown must prevent automatic check.
	busy.Store(false)
	time.Sleep(60 * time.Millisecond)
	if hits.Load() != 0 {
		t.Fatalf("expected 0 hits inside cooldown, got %d", hits.Load())
	}

	// Manual check ignores cooldown.
	u.checkNow()
	deadline := time.Now().Add(2 * time.Second)
	for hits.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if hits.Load() != 1 {
		t.Fatalf("expected manual check to hit server once, got %d", hits.Load())
	}
}

func TestMobileUpdaterDownloadVerifyAndPermissionFlow(t *testing.T) {
	apk := make([]byte, 128*1024)
	for i := range apk {
		apk[i] = byte(i%251 + 1)
	}
	srv, pubB64 := newSignedUpdateServer(t, apk, "0.3.103", 3103, "## 0.3.103\n- 更快重连\n- 修复已知问题", false, false)
	bridge := &fakeUpdateBridge{cacheDir: t.TempDir(), needsPerm: true}

	var mu sync.Mutex
	var sawProgress bool
	var savedState []byte

	u := newMobileUpdater(mobileUpdaterConfig{
		Enabled:        true,
		CurrentVersion: "0.3.102",
		PublicKey:      pubB64,
		ManifestURL:    srv.URL + "/update-android-arm64.json",
		Client:         srv.Client(),
		Bridge:         bridge,
		SaveState:      func(b []byte) error { mu.Lock(); savedState = b; mu.Unlock(); return nil },
		OnChange: func(s mobileUpdateSnapshot) {
			if s.Phase == mobileUpdateDownloading && s.Percent > 0 {
				mu.Lock()
				sawProgress = true
				mu.Unlock()
			}
		},
	})

	snap := u.check(t.Context(), false)
	if snap.Phase != mobileUpdateAvailable || snap.TargetVersion != "0.3.103" || snap.ReleaseNotes != "0.3.103；更快重连" {
		t.Fatalf("unexpected check snap: %+v", snap)
	}
	if !snap.bannerVisible() {
		t.Fatal("expected banner visible for new release")
	}

	u.startDownloadAndInstall()
	snap = waitForPhase(t, u, mobileUpdateNeedsPermission)
	if snap.APKPath == "" {
		t.Fatal("expected APKPath set")
	}
	if _, err := os.Stat(snap.APKPath); err != nil {
		t.Fatalf("expected verified APK on disk: %v", err)
	}
	mu.Lock()
	prog := sawProgress
	mu.Unlock()
	if !prog {
		t.Fatal("expected download progress updates")
	}

	// Simulate user tapping grant permission, then returning with permission granted.
	u.openInstallPermissionSettings()
	time.Sleep(30 * time.Millisecond)
	bridge.mu.Lock()
	bridge.needsPerm = false
	permOpens := len(bridge.permOpens)
	cleaned := len(bridge.cleaned)
	bridge.mu.Unlock()
	if permOpens != 1 || cleaned != 1 {
		t.Fatalf("expected permOpens=1 cleaned=1, got %d %d", permOpens, cleaned)
	}

	u.onPermissionResult(true, snap.APKPath)
	waitForPhase(t, u, mobileUpdateInstalling)
	bridge.mu.Lock()
	installCount := len(bridge.installs)
	bridge.mu.Unlock()
	if installCount != 2 {
		t.Fatalf("expected 2 install attempts (initial + after permission), got %d", installCount)
	}

	// Dismiss state persists.
	u.dismissCurrent()
	time.Sleep(20 * time.Millisecond)
	mu.Lock()
	raw := append([]byte(nil), savedState...)
	mu.Unlock()
	var persisted mobileUpdatePersistedState
	if err := json.Unmarshal(raw, &persisted); err != nil || persisted.DismissedVersion != "0.3.103" {
		t.Fatalf("expected persisted dismissedVersion=0.3.103, got %+v err=%v", persisted, err)
	}
}

func TestMobileUpdaterCorruptAPKDeletedAndNeverInstalled(t *testing.T) {
	apk := []byte("real-apk-content-for-sha-failure-test")
	srv, pubB64 := newSignedUpdateServer(t, apk, "0.3.103", 3103, "Notes", false, true)
	cacheDir := t.TempDir()
	bridge := &fakeUpdateBridge{cacheDir: cacheDir}

	u := newMobileUpdater(mobileUpdaterConfig{
		Enabled:        true,
		CurrentVersion: "0.3.102",
		PublicKey:      pubB64,
		ManifestURL:    srv.URL + "/update-android-arm64.json",
		Client:         srv.Client(),
		Bridge:         bridge,
	})

	snap := u.check(t.Context(), true)
	if snap.Phase != mobileUpdateAvailable {
		t.Fatalf("expected available, got %+v", snap)
	}
	u.startDownloadAndInstall()
	snap = waitForPhase(t, u, mobileUpdateError)
	if snap.ErrKey != "mobile.update.error.verify" {
		t.Fatalf("expected verify error key, got %+v", snap)
	}
	bridge.mu.Lock()
	installCount := len(bridge.installs)
	bridge.mu.Unlock()
	if installCount != 0 {
		t.Fatalf("corrupt APK must never invoke installer, got %d calls", installCount)
	}
	entries, err := os.ReadDir(cacheDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if filepath.Ext(e.Name()) == ".apk" || filepath.Ext(e.Name()) == ".part" {
			t.Fatalf("expected corrupt file removed, found %s", e.Name())
		}
	}
}

func TestMobileUpdaterRejectsTamperedManifest(t *testing.T) {
	apk := []byte("apk-with-tampered-manifest")
	srv, pubB64 := newSignedUpdateServer(t, apk, "0.3.103", 3103, "Notes", true, false)
	u := newMobileUpdater(mobileUpdaterConfig{
		Enabled:        true,
		CurrentVersion: "0.3.102",
		PublicKey:      pubB64,
		ManifestURL:    srv.URL + "/update-android-arm64.json",
		Client:         srv.Client(),
		Bridge:         &fakeUpdateBridge{cacheDir: t.TempDir()},
	})
	snap := u.check(t.Context(), true)
	if snap.Phase != mobileUpdateError || snap.ErrKey != "mobile.update.error.verify" {
		t.Fatalf("expected signature verification error, got %+v", snap)
	}
}

func TestAndroidUpdateBannerAndSettingsUI(t *testing.T) {
	apk := []byte("ui-test-apk-bytes")
	srv, pubB64 := newSignedUpdateServer(t, apk, "0.3.103", 3103, "修复连接稳定性", false, false)
	bridge := &fakeUpdateBridge{cacheDir: t.TempDir()}

	view := render(t, func(a *app) {
		a.recent = []string{"mypeless-remote://pair#0123456789abcdef0123456789abcdef"}
		a.updater = newMobileUpdater(mobileUpdaterConfig{
			Enabled:        true,
			CurrentVersion: "0.3.102",
			PublicKey:      pubB64,
			ManifestURL:    srv.URL + "/update-android-arm64.json",
			Client:         srv.Client(),
			Bridge:         bridge,
		})
	})

	// Disabled (iOS) renders nothing.
	iosView := render(t, func(a *app) {
		a.updater = newMobileUpdater(mobileUpdaterConfig{Enabled: false})
	})
	if iosView.HasText("发现新版本") || iosView.HasText("应用更新") {
		t.Fatalf("iOS view must not show Android APK updater copy: %v", iosView.Texts())
	}

	// Trigger check on Android view -> banner appears with update button and dismiss button.
	snap := view.remote.updater.check(t.Context(), false)
	if snap.Phase != mobileUpdateAvailable {
		t.Fatalf("expected available, got %+v", snap)
	}
	view.remote.bumpUpdate()
	view.Frame()
	view.bounds("发现新版本 v0.3.103")
	view.bounds("修复连接稳定性")
	view.bounds("立即更新")
	view.click("稍后")
	view.remote.bumpUpdate()
	view.Frame()
	if view.HasText("发现新版本 v0.3.103") {
		t.Fatalf("expected banner dismissed after clicking 稍后, texts=%v", view.Texts())
	}

	// Settings still shows the update entry so user can update later.
	view.remote.connected = false
	view.remote.refresh()
	view.Frame()
	view.click("设置")
	view.Frame()
	view.bounds("应用更新")
	view.bounds("发现新版本 v0.3.103")
	view.Scroll(ui.Point{X: 195, Y: 500}, 0, 300)
	view.Frame()
	view.click("立即更新")
	waitForPhase(t, view.remote.updater, mobileUpdateInstalling)
	view.remote.bumpUpdate()
	view.Frame()
	view.bounds("已打开系统安装器")
}
