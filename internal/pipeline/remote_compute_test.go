package pipeline

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/profile"
	"github.com/ybbapp/mypeless/internal/stt"
)

func TestRemoteComputeDuringDesktopRecording(t *testing.T) {
	dir := t.TempDir()
	words, err := stt.OpenVocabulary(filepath.Join(dir, "vocab.json"))
	if err != nil {
		t.Fatal(err)
	}
	files := profile.NewStore(dir)
	if err := files.EnsureInitialized("global style", words, nil); err != nil {
		t.Fatal(err)
	}
	const raw, corrected = "打开剪切吧", "打开剪贴板"
	engine := &fakeSTTEngine{id: domain.STTAppleSpeech, fn: func(_ context.Context, audio domain.AudioBuffer, opts domain.TranscribeOptions) (domain.Transcription, error) {
		if audio.Duration != time.Second || !slices.Contains(opts.ContextualStrings, "Mypeless") {
			t.Fatal(audio.Duration, opts.ContextualStrings)
		}
		return domain.Transcription{Text: raw, Language: "zh"}, nil
	}}
	polishes := 0
	client := &fakePolishClient{polish: func(_ context.Context, req domain.PolishRequest) (string, error) {
		polishes++
		if req.Text != raw || req.App.AppName != "WeChat" || req.Scene.Kind != domain.SceneSocialReply || !strings.Contains(req.Instructions, "global style") || !strings.Contains(req.Instructions, "phone style") {
			t.Fatal(req)
		}
		return corrected, nil
	}}
	native := &fakeNative{activeApp: domain.ActiveAppContext{AppName: "Desktop"}, clipboard: "original"}
	ctrl, _ := dictationFixture(t, Deps{Audio: &fakeAudio{}, Native: native, Profile: files, Vocabulary: words, LLM: client}, engine, func(settings *domain.Settings) {
		settings.AutoPolish = true
		settings.DisablePolishFastPath = true
		settings.LLM = domain.LLMConfig{Provider: "omlx", Model: "model"}
	})
	if provider, enabled, configured := ctrl.ComputeInfo(); provider != engine.ID() || !enabled || !configured {
		t.Fatal(provider, enabled)
	}
	if err := ctrl.StartRecording(t.Context(), domain.HotkeyPTT); err != nil {
		t.Fatal(err)
	}
	before := ctrl.Snapshot()
	for path, text := range map[string]string{"vocabulary.md": "## 固定词表\n- Mypeless", "scenes/wechat.md": "---\napps: [WeChat]\n---\nphone style"} {
		if err := os.WriteFile(filepath.Join(dir, path), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for range 3 {
		result, err := ctrl.RemoteCompute(t.Context(), domain.ComputeRequest{AppName: "WeChat", Scene: "chat", Audio: &domain.AudioBuffer{Duration: time.Second}})
		if err != nil || result.RawText != raw || result.PolishedText != corrected || result.FinalText != corrected || result.AIModel != "model" || result.STTModel != "Apple Speech" {
			t.Fatal(result, err)
		}
	}
	direct, err := ctrl.RemoteCompute(t.Context(), domain.ComputeRequest{Text: raw, Scene: "code", SkipPolish: true})
	if err != nil || direct.Scene != string(domain.SceneCodeComment) || direct.FinalText != corrected || direct.PolishedText != "" || polishes != 3 {
		t.Fatal(direct, err, polishes)
	}
	page, err := ctrl.SearchHistory(t.Context(), domain.HistoryQuery{Limit: 10})
	if err != nil || len(page.Entries) != 4 {
		t.Fatal(page, err)
	}
	for _, entry := range page.Entries {
		if entry.BundleID != "mobile-ime" || entry.RawText != raw || entry.ProcessedText != corrected || entry.OutputStatus != domain.OutputSkipped {
			t.Fatal(entry)
		}
		if entry.Duration != 0 && (entry.AppName != "WeChat" || entry.Provider != engine.ID() || entry.Language != "zh") {
			t.Fatal(entry)
		}
	}
	after := ctrl.Snapshot()
	if after.LibraryRevision < before.LibraryRevision+4 || after.Capsule.Phase != before.Capsule.Phase || after.Capsule.PartialText != before.Capsule.PartialText {
		t.Fatal(after.Capsule)
	}
	if err := ctrl.CancelRecording(t.Context()); err != nil {
		t.Fatal(err)
	}
	native.mu.Lock()
	defer native.mu.Unlock()
	if len(native.injections) != 0 || native.clipboard != "original" {
		t.Fatal("unexpected desktop output")
	}
}

func TestKeyboardExplicitPolishStreamsWithAutoPolishDisabled(t *testing.T) {
	stub := &streamingAIStub{stream: func(_ context.Context, _ domain.LLMConfig, text, target string, delta func(string)) (string, error) {
		delta("你")
		delta("好。")
		return "你好。", nil
	}}
	ctrl, _ := dictationFixture(t, Deps{Audio: &fakeAudio{}, Native: &fakeNative{}, LLM: stub}, &fakeSTTEngine{id: domain.STTAppleSpeech}, func(settings *domain.Settings) {
		settings.AutoPolish = false
		settings.LLM = domain.LLMConfig{Provider: "omlx", Model: "model"}
	})
	var chunks []string
	result, err := ctrl.RemoteCompute(t.Context(), domain.ComputeRequest{Text: "你好", ExplicitPolish: true, OnDelta: func(d string) { chunks = append(chunks, d) }})
	if err != nil || result.FinalText != "你好。" || !slices.Equal(chunks, []string{"你", "好。"}) {
		t.Fatal(result, chunks, err)
	}
}
