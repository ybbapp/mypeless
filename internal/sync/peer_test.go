package sync

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ybbapp/mypeless/internal/domain"
)

func discoverTestPeer(t *testing.T, src, dst *Engine, source domain.PeerSource) domain.PeerConfigSummary {
	t.Helper()
	peers, err := dst.DiscoverPeerConfigs(t.Context())
	must(t, err)
	for _, p := range peers {
		if p.DeviceID == infoOf(t, src).Device && p.Transport == source {
			return p
		}
	}
	t.Fatalf("missing peer: %+v", peers)
	return domain.PeerConfigSummary{}
}

func TestPeerCloud(t *testing.T) {
	ctx := t.Context()
	root := filepath.Join(t.TempDir(), "cloud")
	a, b := mac(t, root), mac(t, root)
	cfg := config(t, b)
	cfg.Sync.Enabled = false
	must(t, b.store.SaveSettings(ctx, cfg))
	peers, err := b.DiscoverPeerConfigs(ctx)
	must(t, err)
	if len(peers) != 0 {
		t.Fatal(peers)
	}
	if _, err = os.Stat(root); !os.IsNotExist(err) {
		t.Fatal("discovery created a directory")
	}
	cfg = config(t, a)
	cfg.Theme = domain.ThemeDark
	cfg.STT = domain.STTConfig{Provider: domain.STTOpenAI, Model: "whisper", BaseURL: "https://private-marker.example", CredentialKey: "stt." + string(domain.STTOpenAI)}
	cfg.LLM = domain.LLMConfig{Provider: "openai", Model: "gpt", Fallbacks: []domain.LLMConfig{{Provider: "codex"}}}
	must(t, a.secrets.Set(ctx, "stt.openai", []byte("private-marker")))
	must(t, a.store.SaveSettings(ctx, cfg))
	cycle(t, a)
	peers, err = a.DiscoverPeerConfigs(ctx)
	must(t, err)
	if len(peers) != 0 {
		t.Fatal("self discovery")
	}
	p := discoverTestPeer(t, a, b, domain.PeerICloud)
	if p.STTModel != "whisper" || p.FallbackCount != 1 || !slices.Contains(p.ProviderNames, "codex") {
		t.Fatal(p)
	}
	data, err := os.ReadFile(filepath.Join(root, summaryPrefix+p.DeviceID+".json"))
	must(t, err)
	if strings.Contains(string(data), "private-marker") || strings.Contains(string(data), "stt.openai") {
		t.Fatal("sensitive summary")
	}
	b.env = fakeProbe{}
	result, err := b.ReusePeerConfig(ctx, domain.NewPeerReuseRequest(p))
	must(t, err)
	if !result.Snapshot.Enabled || !result.Snapshot.EndpointPending || result.Settings.Theme != cfg.Theme || len(result.Gaps) == 0 {
		t.Fatalf("%+v", result.Snapshot)
	}
	cfg.Theme = domain.ThemeLight
	must(t, a.store.SaveSettings(ctx, cfg))
	cycle(t, a, b)
	if config(t, b).Theme != cfg.Theme {
		t.Fatal("missed update")
	}
	must(t, b.DismissPeerPrompt(p.DeviceID))
	reopened := NewEngine(b.store, b.cloud, b.secrets)
	peers, err = reopened.DiscoverPeerConfigs(ctx)
	must(t, err)
	if len(peers) != 0 {
		t.Fatal(peers)
	}
	c := mac(t, root)
	c.env = fakeProbe{}
	req := domain.NewPeerReuseRequest(p)
	req.KeepSynced = false
	once, err := c.ReusePeerConfig(ctx, req)
	must(t, err)
	if once.Snapshot.Enabled || config(t, c).Sync.Enabled || once.Settings.Theme != cfg.Theme {
		t.Fatal("copy once")
	}
}

func TestPeerLAN(t *testing.T) {
	ctx := t.Context()
	a, b := mac(t, t.TempDir()), mac(t, t.TempDir())
	first, _ := attachProfile(t, a)
	second, _ := attachProfile(t, b)
	must(t, os.WriteFile(filepath.Join(first.Dir(), "vocabulary.md"), []byte("## 固定词表\n- NewWord\n"), 0600))
	cfg := config(t, a)
	cfg.Theme = domain.ThemeDark
	must(t, a.store.SaveSettings(ctx, cfg))
	_, err := a.store.SaveScene(ctx, domain.Scene{Name: "shared", Prompt: "test"})
	must(t, err)
	record(t, a, "private history")
	must(t, a.ChangeCredential(ctx, "stt.openai", func() error { return a.secrets.Set(ctx, "stt.openai", []byte("private-marker")) }))
	must(t, a.SetSyncPassphrase(ctx, "shared"))
	share, err := a.StartLANShare(ctx)
	must(t, err)
	defer share.Close()
	if !codePattern.MatchString(share.Code) {
		t.Fatal("PIN format")
	}
	peer := discoverTestPeer(t, a, b, domain.PeerLAN)
	if !peer.HasEncryptedSecrets || peer.VocabCount < 1 {
		t.Fatal(peer)
	}
	req := domain.NewPeerReuseRequest(peer)
	req.PairingCode = wrongCode(share.Code)
	if _, err = b.ReusePeerConfig(ctx, req); !errors.Is(err, ErrPairing) {
		t.Fatal(err)
	}
	if infoOf(t, b).Vault != "" {
		t.Fatal("joined before authorization")
	}
	req.PairingCode = share.Code
	req.SyncPassphrase = "shared"
	result, err := b.ReusePeerConfig(ctx, req)
	must(t, err)
	if result.Settings.Theme != cfg.Theme || len(history(t, b)) != 0 || !strings.Contains(profileText(t, second, "vocabulary.md"), "NewWord") {
		t.Fatal("incomplete transfer or history shared")
	}
	scenes, err := b.store.ListScenes(ctx)
	must(t, err)
	if !slices.ContainsFunc(scenes, func(s domain.Scene) bool { return s.Name == "shared" }) {
		t.Fatal("scene missing")
	}
	key, err := b.secrets.Get(ctx, "stt.openai")
	must(t, err)
	if string(key) != "private-marker" {
		t.Fatal("missing secret")
	}
	if _, err = pairLAN(ctx, peer, share.Code); !errors.Is(err, ErrPairing) {
		t.Fatal("replayed PIN", err)
	}
	cfg.Theme = domain.ThemeLight
	must(t, a.store.SaveSettings(ctx, cfg))
	cycle(t, a, b)
	if config(t, b).Theme != cfg.Theme {
		t.Fatal("missed incremental LAN update")
	}
}

func wrongCode(code string) string {
	if code == "000000" {
		return "000001"
	}
	return "000000"
}

func TestPeerLANLimit(t *testing.T) {
	share := &LANShare{ExpiresAt: time.Now().Add(time.Minute)}
	attempt := func() int {
		req := httptest.NewRequest(http.MethodPost, "https://localhost/pair", nil)
		req.Header.Set("X-Proof", "invalid")
		response := httptest.NewRecorder()
		share.ServeHTTP(response, req)
		return response.Code
	}
	for range 5 {
		if code := attempt(); code != http.StatusForbidden {
			t.Fatal(code)
		}
	}
	if code := attempt(); code != http.StatusTooManyRequests {
		t.Fatal(code)
	}
	share.ExpiresAt = time.Now().Add(-time.Minute)
	if code := attempt(); code != http.StatusForbidden {
		t.Fatal(code)
	}
}

type fakeProbe struct{ ready, windows bool }

func (p fakeProbe) Platform() (string, string) {
	if p.windows {
		return "windows", "amd64"
	}
	return "darwin", "arm64"
}
func (p fakeProbe) MemoryGB() int            { return 8 }
func (p fakeProbe) HasOmniRuntime() bool     { return p.ready }
func (p fakeProbe) HasOmniModel(string) bool { return p.ready }
func (p fakeProbe) CodexReady() bool         { return p.ready }
func (p fakeProbe) HasAPIKey(string) bool    { return p.ready }

func TestPeerGaps(t *testing.T) {
	cfg := domain.DefaultSettings()
	cfg.STT = domain.STTConfig{Provider: domain.STTSGLangOmni, Model: "Qwen3-ASR-1.7B-4bit"}
	cfg.LLM = domain.LLMConfig{Provider: "openai", Fallbacks: []domain.LLMConfig{{Provider: "codex"}}}
	gaps := DetectLocalDepGaps(cfg, fakeProbe{})
	if len(gaps) != 4 || gaps[0].Kind != domain.GapOmniRuntime || gaps[1].Kind != domain.GapOmniModel || gaps[1].SuggestedModel != "Qwen3-ASR-0.6B-4bit" || gaps[2].Kind != domain.GapMissingAPIKey || gaps[3].Kind != domain.GapCodexCLI {
		t.Fatal(gaps)
	}
	if gaps = DetectLocalDepGaps(cfg, fakeProbe{ready: true}); len(gaps) != 0 {
		t.Fatal(gaps)
	}
	if gaps = DetectLocalDepGaps(cfg, fakeProbe{windows: true, ready: true}); len(gaps) != 1 || gaps[0].Kind != domain.GapOmniPlatform {
		t.Fatal(gaps)
	}
	cfg.STT = domain.STTConfig{Provider: domain.STTDeepgram}
	cfg.LLM = domain.LLMConfig{Provider: "codex"}
	if gaps = DetectLocalDepGaps(cfg, fakeProbe{}); len(gaps) != 2 || gaps[0].CredentialKey != "stt.deepgram" || gaps[1].Kind != domain.GapCodexCLI {
		t.Fatal(gaps)
	}
}

func TestHostProbeCodexReadyCustomProvider(t *testing.T) {
	home := t.TempDir()
	binDir := filepath.Join(home, ".local", "bin")
	must(t, os.MkdirAll(binDir, 0755))
	invokedMarker := filepath.Join(home, "codex-invoked")
	// Simulate a custom-provider Codex CLI binary whose `login status` would fail (exit 1).
	script := "#!/bin/sh\ntouch " + invokedMarker + "\nexit 1\n"
	must(t, os.WriteFile(filepath.Join(binDir, "codex"), []byte(script), 0755))

	t.Setenv("HOME", home)
	t.Setenv("PATH", binDir)

	probe := hostProbe{ctx: t.Context()}
	if !probe.CodexReady() {
		t.Fatal("hostProbe.CodexReady() = false, want true when codex binary is installed without OAuth login")
	}
	if _, err := os.Stat(invokedMarker); !os.IsNotExist(err) {
		t.Fatal("hostProbe.CodexReady() unexpectedly executed codex subprocess")
	}

	cfg := domain.DefaultSettings()
	cfg.STT = domain.STTConfig{Provider: domain.STTAppleSpeech}
	cfg.LLM = domain.LLMConfig{Provider: string(domain.LLMCodex)}
	if gaps := DetectLocalDepGaps(cfg, probe); len(gaps) != 0 {
		t.Fatalf("DetectLocalDepGaps reported unexpected gaps for installed codex: %+v", gaps)
	}
}

func TestPeerLANWithoutCloud(t *testing.T) {
	ctx := t.Context()
	a, b := mac(t, t.TempDir()), mac(t, t.TempDir())
	cfg := config(t, a)
	cfg.Sync.Enabled = false
	cfg.Theme = domain.ThemeLight
	must(t, a.store.SaveSettings(ctx, cfg))
	first, _ := attachProfile(t, a)
	second, _ := attachProfile(t, b)
	must(t, os.WriteFile(filepath.Join(first.Dir(), "vocabulary.md"), []byte("## 固定词表\n- OfflineTerm\n"), 0600))
	cycle(t, b)
	local := infoOf(t, b).Vault
	share, err := a.StartLANShare(ctx)
	must(t, err)
	defer share.Close()
	req := domain.NewPeerReuseRequest(discoverTestPeer(t, a, b, domain.PeerLAN))
	req.PairingCode = share.Code
	result, err := b.ReusePeerConfig(ctx, req)
	must(t, err)
	if result.Settings.Theme != cfg.Theme || infoOf(t, b).Vault != local || !strings.Contains(profileText(t, second, "vocabulary.md"), "OfflineTerm") {
		t.Fatal("offline reuse")
	}
	cfg.Theme = domain.ThemeDark
	must(t, a.store.SaveSettings(ctx, cfg))
	reopened := NewEngine(b.store, b.cloud, b.secrets, WithProfile(second))
	cycle(t, a, reopened)
	if config(t, b).Theme != cfg.Theme || config(t, a).Sync.Enabled {
		t.Fatal("resume failed")
	}
	if files, err := os.ReadDir(a.cloud.RootPath()); err != nil || len(files) != 0 {
		t.Fatal("wrote to disabled cloud", err)
	}
}
