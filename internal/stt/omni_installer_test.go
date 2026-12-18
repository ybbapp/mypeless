package stt

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ybbapp/mypeless/internal/buildinfo"
)

func buildFakeRuntimeTarGz(t *testing.T, includeAllRequired bool) ([]byte, string) {
	t.Helper()
	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gw)
	addFile := func(name, content string, mode int64) {
		hdr := &tar.Header{Name: name, Mode: mode, Size: int64(len(content)), Typeflag: tar.TypeReg}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatalf("write tar header %s: %v", name, err)
		}
		if _, err := tw.Write([]byte(content)); err != nil {
			t.Fatalf("write tar body %s: %v", name, err)
		}
	}
	if includeAllRequired {
		addFile("Voxt.app/Contents/Resources/omni/bin/qwen3_asr_server", "#!/bin/sh\n", 0o755)
		addFile("Voxt.app/Contents/Resources/omni/bin/libmlx.dylib", "mlx", 0o755)
		addFile("Voxt.app/Contents/Resources/omni/bin/mlx.metallib", "metal", 0o644)
	}
	addFile("Voxt.app/Contents/Resources/omni/bin/libjaccl.dylib", "jaccl", 0o755)
	addFile("Voxt.app/Contents/Resources/omni/bin/libsoxr.0.1.2.dylib", "soxr", 0o755)
	addFile("Voxt.app/Contents/Resources/omni/bin/whisper_server", "ignored", 0o755)
	addFile("Voxt.app/Contents/Resources/LICENSES/omni/LICENSE.txt", "apache-2.0", 0o644)
	addFile("Voxt.app/Contents/MacOS/Voxt", "should-not-extract", 0o755)
	addFile("../evil", "escape", 0o644)
	if err := tw.WriteHeader(&tar.Header{
		Name:     "Voxt.app/Contents/Resources/omni/bin/libsoxr.dylib",
		Typeflag: tar.TypeSymlink,
		Linkname: "libsoxr.0.1.2.dylib",
	}); err != nil {
		t.Fatalf("write symlink header: %v", err)
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("close tar: %v", err)
	}
	if err := gw.Close(); err != nil {
		t.Fatalf("close gzip: %v", err)
	}
	data := buf.Bytes()
	sum := sha256.Sum256(data)
	return data, hex.EncodeToString(sum[:])
}

func writeCompleteFakeModel(t *testing.T, dir string, withIndex bool) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", dir, err)
	}
	for _, f := range []string{"config.json", "tokenizer_config.json", "vocab.json", "merges.txt"} {
		if err := os.WriteFile(filepath.Join(dir, f), []byte("{}"), 0o644); err != nil {
			t.Fatalf("write %s: %v", f, err)
		}
	}
	if withIndex {
		idx := `{"weight_map":{"a":"model-00001-of-00002.safetensors","b":"model-00002-of-00002.safetensors"}}`
		_ = os.WriteFile(filepath.Join(dir, "model.safetensors.index.json"), []byte(idx), 0o644)
		_ = os.WriteFile(filepath.Join(dir, "model-00001-of-00002.safetensors"), []byte("s1"), 0o644)
		_ = os.WriteFile(filepath.Join(dir, "model-00002-of-00002.safetensors"), []byte("s2"), 0o644)
	} else {
		_ = os.WriteFile(filepath.Join(dir, "model.safetensors"), []byte("weights"), 0o644)
	}
}

func TestRecommendOmniModel(t *testing.T) {
	const (
		gb8  = uint64(8) << 30
		gb16 = uint64(16) << 30
	)
	if got := RecommendOmniModel(gb16, nil); got != "Qwen3-ASR-1.7B-4bit" {
		t.Fatalf("16GB empty = %q, want Qwen3-ASR-1.7B-4bit", got)
	}
	if got := RecommendOmniModel(gb16, []string{"Qwen3-ASR-1.7B-8bit"}); got != "Qwen3-ASR-1.7B-8bit" {
		t.Fatalf("16GB reuse 8bit = %q", got)
	}
	if got := RecommendOmniModel(gb16, []string{"Qwen3-ASR-1.7B-8bit", "Qwen3-ASR-1.7B-4bit"}); got != "Qwen3-ASR-1.7B-4bit" {
		t.Fatalf("16GB prefer 4bit = %q", got)
	}
	if got := RecommendOmniModel(gb8, nil); got != "Qwen3-ASR-0.6B-4bit" {
		t.Fatalf("8GB empty = %q, want Qwen3-ASR-0.6B-4bit", got)
	}
	if got := RecommendOmniModel(gb8, []string{"Qwen3-ASR-0.6B-8bit"}); got != "Qwen3-ASR-0.6B-8bit" {
		t.Fatalf("8GB reuse 0.6B-8bit = %q", got)
	}
	if got := RecommendOmniModel(gb8, []string{"Qwen3-ASR-1.7B-4bit"}); got != "Qwen3-ASR-0.6B-4bit" {
		t.Fatalf("8GB should still recommend 0.6B-4bit over 1.7B, got %q", got)
	}
}

func TestOmniInstallerExtractRuntimeAndQuarantine(t *testing.T) {
	home := t.TempDir()
	archive, sum := buildFakeRuntimeTarGz(t, true)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(archive)
	}))
	defer srv.Close()

	var mu sync.Mutex
	var stripped []string
	inst := NewOmniInstaller(
		WithOmniInstallerHome(func() (string, error) { return home, nil }),
		WithOmniInstallerHTTPClient(srv.Client()),
		WithOmniRuntimeSource("test-v2.2.0", srv.URL+"/voxt.tar.gz", sum),
		WithOmniQuarantineRemover(func(path string) error {
			mu.Lock()
			stripped = append(stripped, filepath.Base(path))
			mu.Unlock()
			return nil
		}),
	)

	binPath, err := inst.InstallRuntime(context.Background())
	if err != nil {
		t.Fatalf("InstallRuntime: %v", err)
	}
	if !strings.HasSuffix(binPath, filepath.Join("runtimes", "test-v2.2.0", "bin", "qwen3_asr_server")) {
		t.Fatalf("unexpected binPath %q", binPath)
	}
	binDir := filepath.Dir(binPath)
	for _, want := range []string{"qwen3_asr_server", "libmlx.dylib", "mlx.metallib", "libjaccl.dylib", "libsoxr.0.1.2.dylib", "libsoxr.dylib"} {
		if _, err := os.Lstat(filepath.Join(binDir, want)); err != nil {
			t.Errorf("expected extracted %s: %v", want, err)
		}
	}
	for _, unwanted := range []string{"whisper_server", "Voxt"} {
		if _, err := os.Lstat(filepath.Join(binDir, unwanted)); err == nil {
			t.Errorf("did not expect %s to be extracted", unwanted)
		}
	}
	licensePath := filepath.Join(filepath.Dir(binDir), "LICENSES", "omni", "LICENSE.txt")
	if _, err := os.Stat(licensePath); err != nil {
		t.Errorf("expected LICENSE.txt extracted: %v", err)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(binDir), "manifest.json")); err != nil {
		t.Errorf("expected manifest.json: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(stripped) < 4 {
		t.Errorf("expected quarantine removal on extracted files, got %v", stripped)
	}
}

func TestOmniInstallerRuntimeSHAMismatchRollback(t *testing.T) {
	home := t.TempDir()
	archive, _ := buildFakeRuntimeTarGz(t, true)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(archive)
	}))
	defer srv.Close()

	inst := NewOmniInstaller(
		WithOmniInstallerHome(func() (string, error) { return home, nil }),
		WithOmniInstallerHTTPClient(srv.Client()),
		WithOmniRuntimeSource("bad-v1", srv.URL+"/voxt.tar.gz", strings.Repeat("0", 64)),
	)
	if _, err := inst.InstallRuntime(context.Background()); err == nil {
		t.Fatal("expected SHA-256 mismatch error")
	}
	rtDir := filepath.Join(buildinfo.DefaultOmniDir(home), "runtimes", "bad-v1")
	if _, err := os.Stat(rtDir); err == nil {
		t.Fatalf("expected runtime dir %s not to exist after failure", rtDir)
	}
	partPath := filepath.Join(buildinfo.DefaultOmniDir(home), "runtimes", "bad-v1.tar.gz.part")
	if _, err := os.Stat(partPath); err == nil {
		t.Fatalf("expected corrupt .part archive to be removed")
	}
}

func TestOmniInstallerModelReusePriorityAndValidation(t *testing.T) {
	origChan, origData := buildinfo.Channel, buildinfo.DataDirName
	buildinfo.Channel, buildinfo.DataDirName = "beta", "Mypeless Beta"
	defer func() { buildinfo.Channel, buildinfo.DataDirName = origChan, origData }()

	home := t.TempDir()
	appDir := filepath.Join(buildinfo.DefaultModelsDir(home), "mlx-community", "Qwen3-ASR-1.7B-4bit")
	prodDir := filepath.Join(buildinfo.FallbackStableModelsDir(home), "mlx-community", "Qwen3-ASR-1.7B-4bit")
	omlxDir := filepath.Join(home, ".omlx", "models", "mlx-community", "Qwen3-ASR-1.7B-4bit")

	writeCompleteFakeModel(t, omlxDir, true)
	inst := NewOmniInstaller(WithOmniInstallerHome(func() (string, error) { return home, nil }))

	m, ok := inst.ResolveModel("Qwen3-ASR-1.7B-4bit")
	if !ok || m.Source != OmniModelSourceOMLXShared {
		t.Fatalf("expected omlx_shared reuse, got ok=%v source=%q", ok, m.Source)
	}

	// Mark .part in prodDir: must be ignored in favor of omlx_shared.
	writeCompleteFakeModel(t, prodDir, false)
	_ = os.WriteFile(filepath.Join(prodDir, "model.safetensors.part"), []byte("x"), 0o644)
	m, ok = inst.ResolveModel("Qwen3-ASR-1.7B-4bit")
	if !ok || m.Source != OmniModelSourceOMLXShared {
		t.Fatalf("partial prodDir should be skipped, got ok=%v source=%q", ok, m.Source)
	}

	// Fix prodDir: now prod_shared beats omlx_shared.
	_ = os.Remove(filepath.Join(prodDir, "model.safetensors.part"))
	m, ok = inst.ResolveModel("Qwen3-ASR-1.7B-4bit")
	if !ok || m.Source != OmniModelSourceProdShared {
		t.Fatalf("expected prod_shared reuse, got ok=%v source=%q", ok, m.Source)
	}

	// Populate appDir: app beats prod_shared.
	writeCompleteFakeModel(t, appDir, false)
	m, ok = inst.ResolveModel("Qwen3-ASR-1.7B-4bit")
	if !ok || m.Source != OmniModelSourceApp {
		t.Fatalf("expected app reuse, got ok=%v source=%q", ok, m.Source)
	}

	// Ensure external dirs stay untouched (no extra files written).
	omlxEntries, _ := os.ReadDir(omlxDir)
	for _, e := range omlxEntries {
		if strings.HasSuffix(e.Name(), ".part") || strings.HasSuffix(e.Name(), ".staging") {
			t.Fatalf("unexpected write in external omlxDir: %s", e.Name())
		}
	}
}

func TestOmniInstallerMirrorSelectionAndResume(t *testing.T) {
	home := t.TempDir()
	weights := []byte("0123456789abcdef-fake-weights-payload")
	wSum := sha256.Sum256(weights)
	wOID := hex.EncodeToString(wSum[:])

	treeJSON := fmt.Sprintf(`[
		{"type":"file","path":"config.json","size":2},
		{"type":"file","path":"tokenizer_config.json","size":2},
		{"type":"file","path":"vocab.json","size":2},
		{"type":"file","path":"merges.txt","size":2},
		{"type":"file","path":"model.safetensors","size":%d,"lfs":{"oid":"sha256:%s","size":%d}}
	]`, len(weights), wOID, len(weights))

	var originHits, mirrorHits atomic.Int32
	var rangeHeader atomic.Value

	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		originHits.Add(1)
		if r.Method == http.MethodHead {
			time.Sleep(150 * time.Millisecond) // slower than mirror
			w.WriteHeader(http.StatusOK)
			return
		}
		http.Error(w, "slow origin", http.StatusBadGateway)
	}))
	defer origin.Close()

	mirror := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mirrorHits.Add(1)
		if r.Method == http.MethodHead {
			w.WriteHeader(http.StatusOK)
			return
		}
		if strings.Contains(r.URL.Path, "/api/models/") {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(treeJSON))
			return
		}
		if strings.HasSuffix(r.URL.Path, "/model.safetensors") {
			if rng := r.Header.Get("Range"); rng != "" {
				rangeHeader.Store(rng)
				startStr := strings.TrimSuffix(strings.TrimPrefix(rng, "bytes="), "-")
				start, _ := strconv.Atoi(startStr)
				w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, len(weights)-1, len(weights)))
				w.WriteHeader(http.StatusPartialContent)
				_, _ = w.Write(weights[start:])
				return
			}
			_, _ = w.Write(weights)
			return
		}
		_, _ = w.Write([]byte("{}"))
	}))
	defer mirror.Close()

	// Pre-seed partial weights file to exercise Range resume.
	targetStaging := filepath.Join(buildinfo.DefaultModelsDir(home), "mlx-community", "Qwen3-ASR-0.6B-4bit.staging")
	if err := os.MkdirAll(targetStaging, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(targetStaging, "model.safetensors.part"), weights[:10], 0o644); err != nil {
		t.Fatal(err)
	}

	inst := NewOmniInstaller(
		WithOmniInstallerHome(func() (string, error) { return home, nil }),
		WithOmniInstallerHTTPClient(mirror.Client()),
		WithOmniHFEndpoints(origin.URL, mirror.URL),
	)
	dir, err := inst.InstallModel(context.Background(), "Qwen3-ASR-0.6B-4bit")
	if err != nil {
		t.Fatalf("InstallModel: %v", err)
	}
	if got, _ := rangeHeader.Load().(string); got != "bytes=10-" {
		t.Fatalf("expected Range bytes=10-, got %q", got)
	}
	if !IsValidOmniModelDir(dir) {
		t.Fatalf("downloaded model dir %s invalid", dir)
	}
	gotWeights, err := os.ReadFile(filepath.Join(dir, "model.safetensors"))
	if err != nil || !bytes.Equal(gotWeights, weights) {
		t.Fatalf("resumed weights mismatch: err=%v len=%d", err, len(gotWeights))
	}
	if mirrorHits.Load() == 0 {
		t.Fatal("expected faster mirror to be selected")
	}
	// Confirm cancel on a fresh context works gracefully.
	cctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := inst.InstallModel(cctx, "Qwen3-ASR-1.7B-4bit"); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
}

func TestOmniInstallerEnvOverride(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "bin", "qwen3_asr_server")
	if err := os.MkdirAll(filepath.Dir(bin), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bin, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv(EnvOmniRuntime, dir)
	inst := NewOmniInstaller(WithOmniInstallerHome(func() (string, error) { return t.TempDir(), nil }))
	got, tag, _, err := inst.LocateRuntime()
	if err != nil || got != bin || tag != "env" {
		t.Fatalf("LocateRuntime env override = (%q, %q, %v)", got, tag, err)
	}
}

func TestOmniInstallerSnapshotJSON(t *testing.T) {
	inst := NewOmniInstaller(WithOmniInstallerHome(func() (string, error) { return t.TempDir(), nil }))
	snap := inst.Snapshot()
	if _, err := json.Marshal(snap); err != nil {
		t.Fatalf("marshal snapshot: %v", err)
	}
}
