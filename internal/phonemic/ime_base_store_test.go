package phonemic

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ybbapp/mypeless/internal/imepack"
)

func makeTestPack(magic string, size int) ([]byte, string) {
	data := make([]byte, size)
	copy(data, magic)
	for i := len(magic); i < size; i++ {
		data[i] = byte((i*17 + 13) & 0xff)
	}
	sum := sha256.Sum256(data)
	return data, hex.EncodeToString(sum[:])
}

func makeTestBundle(t *testing.T, tier string, zhSize, enSize, assocSize int) (map[string][]byte, *imepack.BaseManifest, []byte) {
	t.Helper()
	zh, zhSHA := makeTestPack("MPY1", zhSize)
	en, enSHA := makeTestPack("MPY1", enSize)
	assoc, assocSHA := makeTestPack("MPA1", assocSize)
	files := map[string][]byte{
		"base-zh.pack":  zh,
		"base-en.pack":  en,
		"assoc-zh.pack": assoc,
	}
	m := &imepack.BaseManifest{
		Schema:  1,
		Version: "v2-test12345678",
		Tier:    tier,
		Packs: []imepack.BasePackEntry{
			{ID: "base-zh", File: "base-zh.pack", Format: "mpy1", Bytes: int64(len(zh)), SHA256: zhSHA, Path: imepack.BasePackPath("base-zh.pack")},
			{ID: "base-en", File: "base-en.pack", Format: "mpy1", Bytes: int64(len(en)), SHA256: enSHA, Path: imepack.BasePackPath("base-en.pack")},
			{ID: "assoc-zh", File: "assoc-zh.pack", Format: "mpa1", Bytes: int64(len(assoc)), SHA256: assocSHA, Path: imepack.BasePackPath("assoc-zh.pack")},
		},
	}
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return files, m, raw
}

func TestIMEBasePackStoreLocalSeedAndSkipSeedDir(t *testing.T) {
	storeDir := filepath.Join(t.TempDir(), "store")
	seedDir := filepath.Join(t.TempDir(), "seed")
	fullDir := filepath.Join(t.TempDir(), "full")
	if err := os.MkdirAll(seedDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(fullDir, 0o755); err != nil {
		t.Fatal(err)
	}

	seedFiles, _, seedManifest := makeTestBundle(t, "seed", 512, 256, 256)
	for name, data := range seedFiles {
		_ = os.WriteFile(filepath.Join(seedDir, name), data, 0o644)
	}
	_ = os.WriteFile(filepath.Join(seedDir, imepack.BaseManifestFileName), seedManifest, 0o644)

	// Even a non-seed directory with a small base-zh.pack and no manifest must be ignored.
	smallDir := filepath.Join(t.TempDir(), "small")
	_ = os.MkdirAll(smallDir, 0o755)
	for name, data := range seedFiles {
		_ = os.WriteFile(filepath.Join(smallDir, name), data, 0o644)
	}

	// Valid full dir marked with tier=full manifest.
	fullFiles, fullManifest, fullRaw := makeTestBundle(t, "full", 4096, 1024, 512)
	for name, data := range fullFiles {
		_ = os.WriteFile(filepath.Join(fullDir, name), data, 0o644)
	}
	_ = os.WriteFile(filepath.Join(fullDir, imepack.BaseManifestFileName), fullRaw, 0o644)

	store := NewIMEBasePackStore(
		WithIMEBaseStoreDir(storeDir),
		WithIMEBaseLocalDirs([]string{seedDir, smallDir, fullDir}),
		WithIMEBaseRemoteURL(""),
	)
	if !store.TryLocalSeed() {
		t.Fatal("expected local seed to succeed")
	}
	gotManifest, gotRaw, ok := store.Manifest()
	if !ok || gotManifest.Version != fullManifest.Version || len(gotRaw) == 0 {
		t.Fatalf("unexpected manifest: ok=%v m=%+v", ok, gotManifest)
	}
	path, entry, ok := store.PackFile("base-zh")
	if !ok || entry.Bytes != int64(len(fullFiles["base-zh.pack"])) {
		t.Fatalf("unexpected pack file: ok=%v path=%s entry=%+v", ok, path, entry)
	}
	if err := imepack.VerifyBasePackFile(path, entry); err != nil {
		t.Fatalf("seeded pack failed verify: %v", err)
	}

	// Reload from tier 1 cache with no localDirs.
	reloaded := NewIMEBasePackStore(
		WithIMEBaseStoreDir(storeDir),
		WithIMEBaseLocalDirs([]string{}),
		WithIMEBaseRemoteURL(""),
	)
	if !reloaded.TryLocalSeed() {
		t.Fatal("expected tier 1 cache load to succeed")
	}
	if _, _, ok := reloaded.Manifest(); !ok {
		t.Fatal("expected reloaded store to be ready")
	}
}

func TestIMEBasePackStoreRemoteRangeResume(t *testing.T) {
	files, wantManifest, rawManifest := makeTestBundle(t, "full", 1024, 512, 256)
	var zhHits atomic.Int32
	var sawRangeHeader atomic.Bool

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/" + imepack.BaseManifestFileName:
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(rawManifest)
			return
		case "/base-zh.pack":
			data := files["base-zh.pack"]
			if zhHits.Add(1) == 1 {
				// First attempt: send partial 300 bytes and close abruptly.
				w.Header().Set("Content-Length", strconv.Itoa(len(data)))
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write(data[:300])
				if fl, ok := w.(http.Flusher); ok {
					fl.Flush()
				}
				hj, ok := w.(http.Hijacker)
				if ok {
					if conn, _, err := hj.Hijack(); err == nil {
						_ = conn.Close()
						return
					}
				}
				return
			}
			rng := r.Header.Get("Range")
			if rng == "bytes=300-" {
				sawRangeHeader.Store(true)
				w.Header().Set("Content-Range", fmt.Sprintf("bytes 300-%d/%d", len(data)-1, len(data)))
				w.WriteHeader(http.StatusPartialContent)
				_, _ = w.Write(data[300:])
				return
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(data)
			return
		default:
			name := strings.TrimPrefix(r.URL.Path, "/")
			data, ok := files[name]
			if !ok {
				http.NotFound(w, r)
				return
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(data)
		}
	}))
	defer srv.Close()

	storeDir := filepath.Join(t.TempDir(), "store")
	store := NewIMEBasePackStore(
		WithIMEBaseStoreDir(storeDir),
		WithIMEBaseLocalDirs([]string{filepath.Join(t.TempDir(), "nonexistent")}),
		WithIMEBaseRemoteURL(srv.URL),
		WithIMEBaseBackoff(10*time.Millisecond),
		WithIMEBaseCooldown(0),
	)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	store.Start(ctx)
	if !store.Wait(ctx) {
		t.Fatal("expected store to become ready after Range resume")
	}
	if !sawRangeHeader.Load() {
		t.Fatal("expected retry to send Range: bytes=300-")
	}
	got, _, ok := store.Manifest()
	if !ok || got.Version != wantManifest.Version {
		t.Fatalf("unexpected manifest: ok=%v got=%+v", ok, got)
	}
	for _, entry := range wantManifest.Packs {
		p, e, ok := store.PackFile(entry.ID)
		if !ok {
			t.Fatalf("missing pack %s", entry.ID)
		}
		if err := imepack.VerifyBasePackFile(p, e); err != nil {
			t.Fatalf("verify %s failed: %v", entry.ID, err)
		}
	}
	if _, err := os.Stat(filepath.Join(storeDir, "base-zh.pack.part")); !os.IsNotExist(err) {
		t.Fatalf("expected .part file cleaned up, got err=%v", err)
	}
}

func TestIMEBasePackStoreRejectsCorruptSHAWithoutReplacingExisting(t *testing.T) {
	files, _, rawManifest := makeTestBundle(t, "full", 512, 256, 256)
	storeDir := filepath.Join(t.TempDir(), "store")
	if err := os.MkdirAll(storeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	existingPath := filepath.Join(storeDir, "base-zh.pack")
	sentinel := []byte("old-valid-pack-sentinel")
	if err := os.WriteFile(existingPath, sentinel, 0o644); err != nil {
		t.Fatal(err)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/"+imepack.BaseManifestFileName {
			_, _ = w.Write(rawManifest)
			return
		}
		name := strings.TrimPrefix(r.URL.Path, "/")
		data, ok := files[name]
		if !ok {
			http.NotFound(w, r)
			return
		}
		corrupt := append([]byte(nil), data...)
		if name == "base-zh.pack" {
			corrupt[len(corrupt)-1] ^= 0xff
		}
		_, _ = w.Write(corrupt)
	}))
	defer srv.Close()

	store := NewIMEBasePackStore(
		WithIMEBaseStoreDir(storeDir),
		WithIMEBaseLocalDirs([]string{filepath.Join(t.TempDir(), "missing")}),
		WithIMEBaseRemoteURL(srv.URL),
		WithIMEBaseBackoff(5*time.Millisecond),
		WithIMEBaseCooldown(0),
	)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	store.Start(ctx)
	if store.Wait(ctx) {
		t.Fatal("expected corrupt download to fail")
	}
	if _, _, ok := store.Manifest(); ok {
		t.Fatal("store must not become ready on corrupt sha256")
	}
	got, err := os.ReadFile(existingPath)
	if err != nil || string(got) != string(sentinel) {
		t.Fatalf("existing file was modified: err=%v got=%q", err, string(got))
	}
}

func makeTestBundleWithLM(t *testing.T, version string, zhSize, enSize, assocSize, lmSize int) (map[string][]byte, *imepack.BaseManifest, []byte) {
	t.Helper()
	files, m, _ := makeTestBundle(t, "full", zhSize, enSize, assocSize)
	m.Version = version
	if lmSize > 0 {
		lm, lmSHA := makeTestPack(imepack.MLM1Magic, lmSize)
		files["lm-zh.pack"] = lm
		m.OptionalPacks = []imepack.BasePackEntry{
			{
				ID:     "lm-zh",
				File:   "lm-zh.pack",
				Format: "mlm1",
				Bytes:  int64(len(lm)),
				SHA256: lmSHA,
				Path:   imepack.BasePackPath("lm-zh.pack"),
			},
		}
	}
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return files, m, raw
}

func TestIMEBasePackStoreOptionalLMAndGracefulFallback(t *testing.T) {
	// 1. Optional lm-zh.pack succeeds alongside core 3 packs.
	files, wantManifest, rawManifest := makeTestBundleWithLM(t, "v2-withlm000001", 1024, 512, 256, 512)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/"+imepack.BaseManifestFileName {
			_, _ = w.Write(rawManifest)
			return
		}
		name := strings.TrimPrefix(r.URL.Path, "/")
		data, ok := files[name]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(data)
	}))
	defer srv.Close()

	storeDir := filepath.Join(t.TempDir(), "store-lm")
	store := NewIMEBasePackStore(
		WithIMEBaseStoreDir(storeDir),
		WithIMEBaseLocalDirs([]string{filepath.Join(t.TempDir(), "missing")}),
		WithIMEBaseRemoteURL(srv.URL),
		WithIMEBaseBackoff(5*time.Millisecond),
		WithIMEBaseCooldown(0),
	)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	store.Start(ctx)
	if !store.Wait(ctx) {
		t.Fatal("expected store with lm-zh to become ready")
	}
	lmPath, lmEntry, ok := store.PackFile("lm-zh")
	if !ok || lmEntry.SHA256 != wantManifest.OptionalPacks[0].SHA256 {
		t.Fatalf("expected PackFile(lm-zh) ready, got ok=%v entry=%+v", ok, lmEntry)
	}
	if err := imepack.VerifyBasePackFile(lmPath, lmEntry); err != nil {
		t.Fatalf("verify lm-zh failed: %v", err)
	}

	// Reload from cache also serves lm-zh.
	reloaded := NewIMEBasePackStore(
		WithIMEBaseStoreDir(storeDir),
		WithIMEBaseLocalDirs([]string{}),
		WithIMEBaseRemoteURL(""),
	)
	if !reloaded.TryLocalSeed() {
		t.Fatal("expected cache reload with lm-zh")
	}
	if _, _, ok := reloaded.PackFile("lm-zh"); !ok {
		t.Fatal("expected reloaded store to serve lm-zh")
	}

	// 2. If lm-zh.pack fails to download (404), core 3 packs STILL mark ready.
	failLMSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/"+imepack.BaseManifestFileName {
			_, _ = w.Write(rawManifest)
			return
		}
		if r.URL.Path == "/lm-zh.pack" {
			http.NotFound(w, r)
			return
		}
		name := strings.TrimPrefix(r.URL.Path, "/")
		data, ok := files[name]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(data)
	}))
	defer failLMSrv.Close()

	storeNoLM := NewIMEBasePackStore(
		WithIMEBaseStoreDir(filepath.Join(t.TempDir(), "store-no-lm")),
		WithIMEBaseLocalDirs([]string{filepath.Join(t.TempDir(), "missing")}),
		WithIMEBaseRemoteURL(failLMSrv.URL),
		WithIMEBaseBackoff(5*time.Millisecond),
		WithIMEBaseCooldown(0),
	)
	storeNoLM.Start(ctx)
	if !storeNoLM.Wait(ctx) {
		t.Fatal("core 3 packs must still mark ready when optional lm-zh.pack fails")
	}
	gotM, _, ready := storeNoLM.Manifest()
	if !ready || len(gotM.Packs) != 3 || len(gotM.OptionalPacks) != 0 {
		t.Fatalf("unexpected manifest on failed optional lm-zh: ready=%v m=%+v", ready, gotM)
	}
	if _, _, ok := storeNoLM.PackFile("lm-zh"); ok {
		t.Fatal("uninstalled lm-zh must not report ready in PackFile")
	}
}

func TestIMEBasePackStorePrimaryFallbackAndPeriodicRefresh(t *testing.T) {
	files1, m1, raw1 := makeTestBundleWithLM(t, "v2-release000001", 1024, 512, 256, 0)
	files2, m2, raw2 := makeTestBundleWithLM(t, "v2-release000002", 1024, 512, 256, 512)

	var primaryHits atomic.Int32
	var primaryUp atomic.Bool
	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		primaryHits.Add(1)
		if !primaryUp.Load() {
			http.NotFound(w, r)
			return
		}
		if r.URL.Path == "/"+imepack.BaseManifestFileName {
			_, _ = w.Write(raw2)
			return
		}
		name := strings.TrimPrefix(r.URL.Path, "/")
		data, ok := files2[name]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(data)
	}))
	defer primary.Close()

	var fallbackHits atomic.Int32
	fallback := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fallbackHits.Add(1)
		if r.URL.Path == "/"+imepack.BaseManifestFileName {
			_, _ = w.Write(raw1)
			return
		}
		name := strings.TrimPrefix(r.URL.Path, "/")
		data, ok := files1[name]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(data)
	}))
	defer fallback.Close()

	// Default URL priority check: primary is ime-packs-latest, fallback is releases/latest/download.
	defStore := NewIMEBasePackStore()
	urls := defStore.remoteURLs()
	if len(urls) != 2 || urls[0] != DefaultIMEBasePrimaryRemoteURL || urls[1] != DefaultIMEBaseRemoteURL {
		t.Fatalf("unexpected default remote URL priority: %v", urls)
	}

	now := time.Date(2027, 1, 1, 10, 0, 0, 0, time.UTC)
	storeDir := filepath.Join(t.TempDir(), "store-refresh")
	store := NewIMEBasePackStore(
		WithIMEBaseStoreDir(storeDir),
		WithIMEBaseLocalDirs([]string{filepath.Join(t.TempDir(), "missing")}),
		WithIMEBaseRemoteURL(primary.URL),
		WithIMEBaseFallbackRemoteURL(fallback.URL),
		WithIMEBaseBackoff(5*time.Millisecond),
		WithIMEBaseCooldown(0),
		WithIMEBaseRefreshInterval(24*time.Hour),
		WithIMEBaseNow(func() time.Time { return now }),
	)

	// 1. Primary returns 404 -> falls back automatically to fallback URL and persists lastCheck.
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := store.CheckForUpdatesNow(ctx); err != nil {
		t.Fatalf("CheckForUpdatesNow fallback failed: %v", err)
	}
	if primaryHits.Load() == 0 || fallbackHits.Load() == 0 {
		t.Fatalf("expected primary tried then fallback used: primary=%d fallback=%d", primaryHits.Load(), fallbackHits.Load())
	}
	got, _, ok := store.Manifest()
	if !ok || got.Version != m1.Version {
		t.Fatalf("unexpected manifest after fallback: ok=%v got=%+v", ok, got)
	}
	if store.readLastCheck().IsZero() {
		t.Fatal("expected lastCheck timestamp persisted in storeDir")
	}

	// 2. Now primary comes up with v2 + lm-zh.pack; CheckForUpdatesNow picks it up.
	primaryUp.Store(true)
	now = now.Add(25 * time.Hour)
	if err := store.CheckForUpdatesNow(ctx); err != nil {
		t.Fatalf("CheckForUpdatesNow update failed: %v", err)
	}
	got, _, ok = store.Manifest()
	if !ok || got.Version != m2.Version || len(got.OptionalPacks) != 1 {
		t.Fatalf("expected updated manifest with lm-zh: ok=%v got=%+v", ok, got)
	}
	if _, _, ok := store.PackFile("lm-zh"); !ok {
		t.Fatal("expected lm-zh available after CheckForUpdatesNow")
	}

	// 3. Startup periodic refresh triggers automatically when persisted lastCheck is > 24h stale.
	staleStore := NewIMEBasePackStore(
		WithIMEBaseStoreDir(storeDir),
		WithIMEBaseLocalDirs([]string{}),
		WithIMEBaseRemoteURL(primary.URL),
		WithIMEBaseRefreshInterval(24*time.Hour),
		WithIMEBaseNow(func() time.Time { return now.Add(25 * time.Hour) }),
	)
	hitsBefore := primaryHits.Load()
	pCtx, pCancel := context.WithCancel(ctx)
	defer pCancel()
	staleStore.Start(pCtx)

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if primaryHits.Load() > hitsBefore {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if primaryHits.Load() <= hitsBefore {
		t.Fatal("expected startup periodic 24h refresh to query cloud when lastCheck > 24h old")
	}
}

func TestIMEBasePackStoreParallelDownloadFourPacks(t *testing.T) {
	files, wantManifest, rawManifest := makeTestBundleWithLM(t, "v2-parallel0001", 4096, 2048, 1024, 4096)
	const perPackDelay = 150 * time.Millisecond

	var inFlight atomic.Int32
	var maxInFlight atomic.Int32
	var packHits atomic.Int32

	updateMax := func(cur int32) {
		for {
			prev := maxInFlight.Load()
			if cur <= prev {
				return
			}
			if maxInFlight.CompareAndSwap(prev, cur) {
				return
			}
		}
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/"+imepack.BaseManifestFileName {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(rawManifest)
			return
		}
		name := strings.TrimPrefix(r.URL.Path, "/")
		data, ok := files[name]
		if !ok {
			http.NotFound(w, r)
			return
		}
		packHits.Add(1)
		cur := inFlight.Add(1)
		updateMax(cur)
		defer inFlight.Add(-1)

		time.Sleep(perPackDelay)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(data)
	}))
	defer srv.Close()

	storeDir := filepath.Join(t.TempDir(), "store-parallel-4")
	store := NewIMEBasePackStore(
		WithIMEBaseStoreDir(storeDir),
		WithIMEBaseLocalDirs([]string{filepath.Join(t.TempDir(), "missing")}),
		WithIMEBaseRemoteURL(srv.URL),
		WithIMEBaseBackoff(5*time.Millisecond),
		WithIMEBaseCooldown(0),
	)

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	start := time.Now()
	if err := store.CheckForUpdatesNow(ctx); err != nil {
		t.Fatalf("parallel CheckForUpdatesNow failed: %v", err)
	}
	elapsed := time.Since(start)

	if packHits.Load() != 4 {
		t.Fatalf("expected 4 pack downloads, got %d", packHits.Load())
	}
	if got := maxInFlight.Load(); got < 2 {
		t.Fatalf("expected concurrent pack downloads (maxInFlight >= 2), got %d", got)
	}
	serialFloor := 4 * perPackDelay
	if elapsed >= serialFloor {
		t.Fatalf("expected parallel wall time < serial sum (%v), got %v (maxInFlight=%d)", serialFloor, elapsed, maxInFlight.Load())
	}
	t.Logf("Desktop 4-pack parallel sync: maxInFlight=%d elapsed=%v (serial sum >= %v)", maxInFlight.Load(), elapsed, serialFloor)

	gotManifest, _, ok := store.Manifest()
	if !ok || gotManifest.Version != wantManifest.Version || len(gotManifest.OptionalPacks) != 1 {
		t.Fatalf("unexpected manifest after parallel sync: ok=%v got=%+v", ok, gotManifest)
	}
	for _, id := range []string{"base-zh", "base-en", "assoc-zh", "lm-zh"} {
		p, e, ok := store.PackFile(id)
		if !ok {
			t.Fatalf("missing pack %s after parallel sync", id)
		}
		if err := imepack.VerifyBasePackFile(p, e); err != nil {
			t.Fatalf("verify %s failed: %v", id, err)
		}
	}
	if _, err := os.Stat(filepath.Join(storeDir, imepack.BaseManifestFileName)); err != nil {
		t.Fatalf("expected manifest.json committed on disk: %v", err)
	}
}

func TestIMEBasePackStoreParallelOptionalFailureIsolationAndCoreCancellation(t *testing.T) {
	files, wantManifest, rawManifest := makeTestBundleWithLM(t, "v2-parallel0002", 2048, 1024, 512, 2048)

	t.Run("optional failure does not block or cancel core 3 packs", func(t *testing.T) {
		const coreDelay = 120 * time.Millisecond
		var inFlight atomic.Int32
		var maxInFlight atomic.Int32

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/"+imepack.BaseManifestFileName {
				_, _ = w.Write(rawManifest)
				return
			}
			if r.URL.Path == "/lm-zh.pack" {
				http.Error(w, "optional unavailable", http.StatusInternalServerError)
				return
			}
			name := strings.TrimPrefix(r.URL.Path, "/")
			data, ok := files[name]
			if !ok {
				http.NotFound(w, r)
				return
			}
			cur := inFlight.Add(1)
			for {
				prev := maxInFlight.Load()
				if cur <= prev || maxInFlight.CompareAndSwap(prev, cur) {
					break
				}
			}
			defer inFlight.Add(-1)
			time.Sleep(coreDelay)
			_, _ = w.Write(data)
		}))
		defer srv.Close()

		storeDir := filepath.Join(t.TempDir(), "store-opt-fail")
		store := NewIMEBasePackStore(
			WithIMEBaseStoreDir(storeDir),
			WithIMEBaseLocalDirs([]string{filepath.Join(t.TempDir(), "missing")}),
			WithIMEBaseRemoteURL(srv.URL),
		)

		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		if err := store.CheckForUpdatesNow(ctx); err != nil {
			t.Fatalf("expected core 3 packs to commit despite optional lm-zh failure: %v", err)
		}
		if maxInFlight.Load() < 2 {
			t.Fatalf("expected core packs to download concurrently, maxInFlight=%d", maxInFlight.Load())
		}
		got, _, ready := store.Manifest()
		if !ready || got.Version != wantManifest.Version || len(got.Packs) != 3 || len(got.OptionalPacks) != 0 {
			t.Fatalf("unexpected manifest: ready=%v got=%+v", ready, got)
		}
		if _, _, ok := store.PackFile("lm-zh"); ok {
			t.Fatal("failed optional lm-zh must not be reported ready")
		}
	})

	t.Run("core failure cancels sibling downloads and never commits manifest", func(t *testing.T) {
		var siblingCancelled atomic.Int32
		siblingsStarted := make(chan struct{}, 3)
		siblingDone := make(chan struct{}, 3)

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/"+imepack.BaseManifestFileName {
				_, _ = w.Write(rawManifest)
				return
			}
			if r.URL.Path == "/base-zh.pack" {
				// Wait until at least one sibling request is actually in-flight, then fail base-zh.
				select {
				case <-siblingsStarted:
				case <-time.After(500 * time.Millisecond):
				}
				http.Error(w, "core pack failure", http.StatusInternalServerError)
				return
			}
			select {
			case siblingsStarted <- struct{}{}:
			default:
			}
			defer func() {
				select {
				case siblingDone <- struct{}{}:
				default:
				}
			}()
			select {
			case <-r.Context().Done():
				siblingCancelled.Add(1)
			case <-time.After(3 * time.Second):
			}
		}))
		defer srv.Close()

		storeDir := filepath.Join(t.TempDir(), "store-core-fail")
		store := NewIMEBasePackStore(
			WithIMEBaseStoreDir(storeDir),
			WithIMEBaseLocalDirs([]string{filepath.Join(t.TempDir(), "missing")}),
			WithIMEBaseRemoteURL(srv.URL),
		)

		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		start := time.Now()
		err := store.CheckForUpdatesNow(ctx)
		elapsed := time.Since(start)
		if err == nil {
			t.Fatal("expected CheckForUpdatesNow to fail when required base-zh fails")
		}
		if elapsed >= 1500*time.Millisecond {
			t.Fatalf("expected sibling downloads to cancel promptly, took %v", elapsed)
		}
		// Wait briefly for the server handler goroutine to observe TCP close / r.Context().Done().
		select {
		case <-siblingDone:
		case <-time.After(500 * time.Millisecond):
		}
		if siblingCancelled.Load() < 1 {
			t.Fatalf("expected at least 1 sibling download cancelled, got %d", siblingCancelled.Load())
		}
		if _, _, ready := store.Manifest(); ready {
			t.Fatal("store must not become ready on core pack failure")
		}
		if _, statErr := os.Stat(filepath.Join(storeDir, imepack.BaseManifestFileName)); !os.IsNotExist(statErr) {
			t.Fatalf("manifest.json must not be committed when a core pack fails, err=%v", statErr)
		}
	})
}
