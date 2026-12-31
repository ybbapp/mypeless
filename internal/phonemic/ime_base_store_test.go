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
