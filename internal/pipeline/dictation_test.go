package pipeline

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ybbapp/mypeless/internal/audio"
	"github.com/ybbapp/mypeless/internal/canvas"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/pricing"
	"github.com/ybbapp/mypeless/internal/profile"
	"github.com/ybbapp/mypeless/internal/storage"
	"github.com/ybbapp/mypeless/internal/stt"
)

func TestProfileDictationReload(t *testing.T) {
	dir := t.TempDir()
	words, err := stt.OpenVocabulary(filepath.Join(dir, "words.json"))
	if err != nil {
		t.Fatal(err)
	}
	store := profile.NewStore(dir)
	if err := store.EnsureInitialized("old", words, nil); err != nil {
		t.Fatal(err)
	}
	requests := make(chan domain.PolishRequest, 1)
	client := &fakePolishClient{polish: func(_ context.Context, req domain.PolishRequest) (string, error) {
		requests <- req
		return "你好", nil
	}}
	options := make(chan domain.TranscribeOptions, 1)
	engine := &fakeSTTEngine{id: domain.STTAppleSpeech, fn: func(_ context.Context, _ domain.AudioBuffer, opts domain.TranscribeOptions) (domain.Transcription, error) {
		options <- opts
		return domain.Transcription{Text: "你好"}, nil
	}}
	native := &fakeNative{activeApp: domain.ActiveAppContext{AppName: "WeChat"}}
	ctrl, sub := dictationFixture(t, Deps{Audio: &fakeAudio{}, Native: native, LLM: client, Vocabulary: words, Profile: store}, engine, func(settings *domain.Settings) {
		settings.AutoPolish = true
		settings.DisablePolishFastPath = true
		settings.LLM = domain.LLMConfig{Provider: "omlx", Model: "text"}
	})
	for _, word := range []string{"FirstTerm", "SecondTerm"} {
		for name, text := range map[string]string{"polish.md": "global " + word, "vocabulary.md": "## 固定词表\n- " + word, "scenes/wechat.md": "---\napps: [WeChat]\n---\nstyle " + word} {
			if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0600); err != nil {
				t.Fatal(err)
			}
		}
		if err := ctrl.StartRecording(t.Context(), domain.HotkeyPTT); err != nil {
			t.Fatal(err)
		}
		if err := ctrl.StopRecording(t.Context()); err != nil {
			t.Fatal(err)
		}
		awaitPhase(t, sub, domain.CapsuleSuccess)
		req := awaitValue(t, requests)
		opts := awaitValue(t, options)
		if !strings.Contains(req.Instructions, "global "+word) || !strings.Contains(req.Instructions, "style "+word) || !slices.Contains(opts.ContextualStrings, word) {
			t.Fatal(req.Instructions, opts.ContextualStrings)
		}
	}
}

func TestPersonalVocabularyDictation(t *testing.T) {
	const raw, corrected = "打开剪切吧", "打开剪贴板"
	for _, mode := range []string{"fast", "offline", "polish"} {
		vocab, err := stt.OpenVocabulary(filepath.Join(t.TempDir(), "vocab.json"))
		if err != nil {
			t.Fatal(err)
		}
		for range 3 {
			if err := vocab.Learn(raw, corrected); err != nil {
				t.Fatal(err)
			}
		}
		vocab.RefreshGlossary()
		requests := make(chan domain.PolishRequest, 1)
		client := &fakePolishClient{polish: func(_ context.Context, req domain.PolishRequest) (string, error) {
			requests <- req
			return corrected, nil
		}}
		engine := &fakeSTTEngine{id: domain.STTAppleSpeech, fn: func(context.Context, domain.AudioBuffer, domain.TranscribeOptions) (domain.Transcription, error) {
			return domain.Transcription{Text: raw}, nil
		}}
		native := &fakeNative{}
		ctrl, sub := dictationFixture(t, Deps{Audio: &fakeAudio{}, Native: native, LLM: client, Vocabulary: vocab}, engine, func(settings *domain.Settings) {
			settings.AutoPolish = mode != "offline"
			settings.PolishInstructions = "保留格式"
			settings.DisablePolishFastPath = mode == "polish"
			settings.LLM = domain.LLMConfig{Provider: "test", BaseURL: "http://localhost/v1", Model: "test-model"}
		})
		if err := ctrl.StartRecording(t.Context(), domain.HotkeyPTT); err != nil {
			t.Fatal(err)
		}
		if err := ctrl.StopRecording(t.Context()); err != nil {
			t.Fatal(err)
		}
		awaitPhase(t, sub, domain.CapsuleSuccess)
		if len(native.injections) != 1 || native.injections[0].Text != corrected {
			t.Fatal(native.injections)
		}
		if mode != "polish" {
			if len(requests) != 0 {
				t.Fatal("unexpected polish")
			}
			assertDictationHistory(t, ctrl, raw, corrected, "")
		} else {
			req := awaitValue(t, requests)
			if req.Text != raw || !strings.Contains(req.Instructions, "保留格式") || !strings.Contains(req.Instructions, "剪切吧→剪贴板") {
				t.Fatal(req)
			}
		}
	}
}

type fakeStreamEngine struct {
	*fakeSTTEngine
	start func(context.Context, domain.TranscribeOptions, func(domain.PartialTranscript)) (domain.StreamingSTTSession, error)
}

func (f *fakeStreamEngine) StartStream(ctx context.Context, opts domain.TranscribeOptions, partial func(domain.PartialTranscript)) (domain.StreamingSTTSession, error) {
	return f.start(ctx, opts, partial)
}

type fakeStreamSession struct {
	push   func(domain.AudioChunk) error
	finish func(context.Context) (domain.Transcription, error)
	cancel func()
}

func (f *fakeStreamSession) PushAudio(chunk domain.AudioChunk) error { return f.push(chunk) }
func (f *fakeStreamSession) Finish(ctx context.Context) (domain.Transcription, error) {
	return f.finish(ctx)
}
func (f *fakeStreamSession) Cancel() error { f.cancel(); return nil }

type fakePolishClient struct {
	domain.LLMClient
	polish   func(context.Context, domain.PolishRequest) (string, error)
	complete func(context.Context, domain.CompletionRequest) (string, error)
}

type meteredTranslation struct{ fakePolishClient }

func (*meteredTranslation) Translate(ctx context.Context, _ domain.LLMConfig, _ domain.TranslateRequest) (string, error) {
	domain.EmitLLMUsage(ctx, domain.LLMCallUsage{InputTokens: 100, CacheReadTokens: 40, InputIncludesCache: true, OutputTokens: 10, DurationMS: 500})
	return "hello", nil
}

func TestTranslationPricing(t *testing.T) {
	const source = "https://prices.invalid/catalog"
	client := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.URL.String() != source {
			return nil, errors.New("wrong price source")
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"test":{"cost":{"input":10,"cache_read":1,"output":20}}}`))}, nil
	})}
	engine := &fakeSTTEngine{id: domain.STTAppleSpeech, fn: func(context.Context, domain.AudioBuffer, domain.TranscribeOptions) (domain.Transcription, error) {
		return domain.Transcription{Text: "你好"}, nil
	}}
	deps := Deps{Audio: &fakeAudio{}, Native: &fakeNative{}, LLM: &meteredTranslation{}, Pricing: pricing.NewCatalog(filepath.Join(t.TempDir(), "prices.json"), client)}
	ctrl, sub := dictationFixture(t, deps, engine, func(settings *domain.Settings) {
		settings.AgentCLI.PricingSourceURL = source
		settings.LLM = domain.LLMConfig{Provider: "cloud", BaseURL: "https://cloud.invalid/v1", Model: "test"}
	})
	if err := ctrl.StartRecording(t.Context(), domain.HotkeyTranslate); err != nil {
		t.Fatal(err)
	}
	if err := ctrl.StopRecording(t.Context()); err != nil {
		t.Fatal(err)
	}
	awaitPhase(t, sub, domain.CapsuleSuccess)
	summary, err := ctrl.deps.Store.(*storage.SQLiteStore).UsageSummary(t.Context(), time.Now(), 1)
	if err != nil || len(summary.Recent) != 1 {
		t.Fatal(summary, err)
	}
	event := summary.Recent[0]
	if event.Feature != domain.UsageFeatureTranslate || event.HistoryID == 0 || event.MatchedPriceID != "test" || event.InputTokens != 100 || math.Abs(event.CostUSD-0.00084) > 1e-10 || math.Abs(event.CacheSavingsUSD-0.00036) > 1e-10 {
		t.Fatal(event)
	}
}

func TestPolishUsageHistory(t *testing.T) {
	for _, provider := range []string{"omlx", "ollama", "openai"} {
		t.Run(provider, func(t *testing.T) {
			engine := &fakeSTTEngine{id: domain.STTAppleSpeech, fn: func(context.Context, domain.AudioBuffer, domain.TranscribeOptions) (domain.Transcription, error) {
				return domain.Transcription{Text: "some words to polish"}, nil
			}}
			client := &fakePolishClient{polish: func(ctx context.Context, req domain.PolishRequest) (string, error) {
				domain.EmitLLMUsage(ctx, domain.LLMCallUsage{InputTokens: 100, CacheReadTokens: 40, InputIncludesCache: true, OutputTokens: 24, DurationMS: 500})
				return req.Text, nil
			}}
			ctrl, sub := dictationFixture(t, Deps{Audio: &fakeAudio{stopBuf: domain.AudioBuffer{Duration: time.Second}}, Native: &fakeNative{}, LLM: client}, engine, func(settings *domain.Settings) {
				settings.AutoPolish = true
				settings.DisablePolishFastPath = true
				settings.LLM = domain.LLMConfig{Provider: provider, BaseURL: "https://cloud.invalid/v1", Model: "gpt-4o-mini-2024-07-18"}
			})
			if err := ctrl.StartRecording(t.Context(), domain.HotkeyPTT); err != nil {
				t.Fatal(err)
			}
			if err := ctrl.StopRecording(t.Context()); err != nil {
				t.Fatal(err)
			}
			awaitPhase(t, sub, domain.CapsuleSuccess)
			page, err := ctrl.SearchHistory(t.Context(), domain.HistoryQuery{})
			if err != nil || len(page.Entries) != 1 || page.Entries[0].LLMTokensPerSec != 48 {
				t.Fatal(page, err)
			}
			entry := page.Entries[0]
			local := provider != "openai"
			want := 0.0000264
			if local {
				want = 0
			}
			if entry.LLMFeature != domain.UsageFeaturePolish || entry.LLMLocalFree != local || entry.LLMUnpriced || entry.LLMCacheReadTokens != 40 || entry.LLMInputTokens != 100 || math.Abs(entry.LLMCostUSD-want) > 1e-12 {
				t.Fatal(entry)
			}
			summary, err := ctrl.deps.Store.(*storage.SQLiteStore).UsageSummary(t.Context(), time.Now(), 1)
			if err != nil || summary.TodayCloudCostUSD != entry.LLMCostUSD || len(summary.ByFeature) != 1 || summary.ByFeature[0].CostUSD != entry.LLMCostUSD {
				t.Fatal(summary, err)
			}
		})
	}
}

func (client *fakePolishClient) Complete(ctx context.Context, _ domain.LLMConfig, req domain.CompletionRequest) (string, error) {
	if client.complete == nil {
		return "not JSON", nil
	}
	return client.complete(ctx, req)
}

type observedVocabulary struct {
	*stt.Vocabulary
	learned chan error
}

func (vocab *observedVocabulary) LearnExtracted(terms []string, corrections map[string]string) error {
	err := vocab.Vocabulary.LearnExtracted(terms, corrections)
	vocab.learned <- err
	return err
}

func TestBackgroundVocabularyAfterInjection(t *testing.T) {
	words, err := stt.OpenVocabulary(filepath.Join(t.TempDir(), "vocab.json"))
	if err != nil {
		t.Fatal(err)
	}
	vocab := &observedVocabulary{Vocabulary: words, learned: make(chan error, 1)}
	started := make(chan domain.CompletionRequest, 4)
	release := make(chan struct{})
	client := &fakePolishClient{
		polish: func(context.Context, domain.PolishRequest) (string, error) { return "Alice will check WebRTC", nil },
		complete: func(ctx context.Context, req domain.CompletionRequest) (string, error) {
			started <- req
			select {
			case <-ctx.Done():
				return "", ctx.Err()
			case <-release:
				return `{"terms":["Alice","check","UnknownProduct","WebRTC"],"corrections":[{"from":"webrt","to":"WebRTC"},{"from":"will","to":"Alice"}]}`, nil
			}
		},
	}
	engine := &fakeSTTEngine{id: domain.STTAppleSpeech, fn: func(context.Context, domain.AudioBuffer, domain.TranscribeOptions) (domain.Transcription, error) {
		return domain.Transcription{Text: "Alice will check webrt"}, nil
	}}
	native := &fakeNative{activeApp: domain.ActiveAppContext{AppName: "Cursor"}}
	ctrl, sub := dictationFixture(t, Deps{Audio: &fakeAudio{}, Native: native, Vocabulary: vocab, LLM: client}, engine, func(settings *domain.Settings) {
		settings.AutoPolish = true
		settings.LLM = domain.LLMConfig{Provider: "test", BaseURL: "http://localhost/v1", Model: "test-model"}
	})
	runOnce := func() {
		t.Helper()
		if err := ctrl.StartRecording(t.Context(), domain.HotkeyPTT); err != nil {
			t.Fatal(err)
		}
		if err := ctrl.StopRecording(t.Context()); err != nil {
			t.Fatal(err)
		}
		awaitPhase(t, sub, domain.CapsuleSuccess)
	}
	// First 5 dictations must queue without firing an LLM vocabulary call.
	for range 5 {
		runOnce()
	}
	select {
	case req := <-started:
		t.Fatalf("unexpected vocabulary LLM call before batch size 6: %+v", req)
	case <-time.After(40 * time.Millisecond):
	}
	// 6th dictation triggers a single merged batch call.
	runOnce()
	req := awaitValue(t, started)
	if len(native.injections) != 6 || len(req.Messages) != 1 || !strings.Contains(req.Messages[0].Text, "Cursor") || !strings.Contains(req.Messages[0].Text, "webrt") || !strings.Contains(req.Messages[0].Text, "WebRTC") {
		t.Fatal(req, native.injections)
	}
	if _, found := words.ExportSnapshot().Terms["alice"]; found {
		t.Fatal("learned before response")
	}
	close(release)
	if err := awaitValue(t, vocab.learned); err != nil {
		t.Fatal(err)
	}
	snap := words.ExportSnapshot()
	if len(snap.Terms) != 2 || snap.Terms["alice"].Text != "Alice" || snap.Corrections["webrt"].Count != 6 {
		t.Fatal(snap)
	}
}

func TestChatStyleAndFollowUp(t *testing.T) {
	requests := make(chan domain.PolishRequest, 1)
	client := &fakePolishClient{polish: func(_ context.Context, req domain.PolishRequest) (string, error) {
		requests <- req
		return "明天见呀", nil
	}}
	texts := make(chan string, 1)
	engine := &fakeSTTEngine{id: domain.STTAppleSpeech, fn: func(context.Context, domain.AudioBuffer, domain.TranscribeOptions) (domain.Transcription, error) {
		return domain.Transcription{Text: <-texts}, nil
	}}
	app := domain.ActiveAppContext{AppName: "Slack", BundleID: "com.tinyspeck.slackmacgap", WindowTitle: "Team"}
	native := &fakeNative{activeApp: app}
	ctrl, sub := dictationFixture(t, Deps{Audio: &fakeAudio{}, Native: native, LLM: client}, engine, func(settings *domain.Settings) {
		settings.AutoPolish = true
		settings.UseSelectedText = true
		settings.LLM = domain.LLMConfig{Provider: "test", BaseURL: "http://localhost/v1", Model: "test-model"}
	})
	for _, entry := range []domain.HistoryEntry{{AppName: "Slack", ProcessedText: "好嘞～"}, {AppName: "Discord", ProcessedText: "哈哈"}, {AppName: "Slack", ProcessedText: "好嘞～"}, {AppName: "Slack", ProcessedText: "func main() {}"}, {AppName: "Slack", ProcessedText: strings.Repeat("长", 101)}, {AppName: "Xcode", ProcessedText: "unrelated"}} {
		if _, err := ctrl.deps.Store.CreateHistory(t.Context(), entry); err != nil {
			t.Fatal(err)
		}
	}
	run := func(text string) domain.PolishRequest {
		texts <- text
		if err := ctrl.StartRecording(t.Context(), domain.HotkeyPTT); err != nil {
			t.Fatal(err)
		}
		if err := ctrl.StopRecording(t.Context()); err != nil {
			t.Fatal(err)
		}
		req := awaitValue(t, requests)
		awaitPhase(t, sub, domain.CapsuleSuccess)
		return req
	}
	first := run("明天见呀")
	if _, err := ctrl.deps.Store.CreateHistory(t.Context(), domain.HistoryEntry{AppName: "Chrome", ProcessedText: "unrelated browser content"}); err != nil {
		t.Fatal(err)
	}
	for _, sample := range ctrl.styleExamples(t.Context(), domain.ActiveAppContext{AppName: "Chrome", WindowTitle: "Slack"}) {
		if strings.Contains(sample, "unrelated") {
			t.Fatal(sample)
		}
	}
	if first.Scene.Kind != domain.SceneSocialReply || !reflect.DeepEqual(first.PersonalStyleExamples, []string{"好嘞～", "哈哈"}) {
		t.Fatal(first)
	}
	if next := run("不对，改成后天"); next.RecentContext != "明天见呀" {
		t.Fatal(next)
	}
	other := app
	other.WindowTitle = "Elsewhere"
	if ctrl.recentContext(other, "改成周六") != "" || ctrl.recentContext(app, "谢谢") != "" {
		t.Fatal("context leak")
	}
	ctrl.mu.Lock()
	ctrl.lastDictation.at = ctrl.lastDictation.at.Add(-61 * time.Second)
	ctrl.mu.Unlock()
	if ctrl.recentContext(app, "改成周六") != "" {
		t.Fatal("stale context")
	}
	native.selected = "明天见呀"
	if selected := run("改成周六"); selected.App.SelectedText != "明天见呀" || selected.RecentContext != "" || native.injections[2].Mode != domain.InjectReplaceSelection {
		t.Fatal(selected)
	}
}

func (f *fakePolishClient) Polish(ctx context.Context, _ domain.LLMConfig, req domain.PolishRequest) (string, error) {
	return f.polish(ctx, req)
}

func (f *fakePolishClient) ListModels(context.Context, domain.LLMConfig) ([]string, error) {
	return nil, nil
}

type skipHotkeys struct {
	*fakeHotkeys
	gates chan bool
}

func (f *skipHotkeys) SetPolishSkipEnabled(enabled bool) { f.gates <- enabled }

type gatedInjector struct {
	*fakeNative
	requests chan domain.InjectionRequest
	release  chan struct{}
}

func (f *gatedInjector) InjectText(ctx context.Context, req domain.InjectionRequest) (domain.InjectionResult, error) {
	f.requests <- req
	select {
	case <-ctx.Done():
		return domain.InjectionResult{}, ctx.Err()
	case <-f.release:
		return f.fakeNative.InjectText(ctx, req)
	}
}

func dictationFixture(t *testing.T, deps Deps, engine domain.STTEngine, configure func(*domain.Settings)) (*Controller, <-chan domain.AppSnapshot) {
	t.Helper()
	store, err := storage.NewSQLiteStore(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	deps.Store = store
	if deps.Usage == nil {
		deps.Usage = store
	}
	deps.STT = &fakeSTTRegistry{engines: map[domain.STTProvider]domain.STTEngine{engine.ID(): engine}}
	ctrl := NewController(deps)
	if err := ctrl.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if err := ctrl.Stop(ctx); err != nil {
			t.Error(err)
		}
	})
	settings := ctrl.Snapshot().Settings
	settings.STT.Provider = engine.ID()
	settings.AutoInject = true
	settings.AutoPolish = false
	configure(&settings)
	// Legacy fixtures represent a local compatible server. Give the fake an explicit endpoint.
	if settings.LLM.Provider == "omlx" && settings.LLM.BaseURL == "" {
		settings.LLM.BaseURL = "http://127.0.0.1:8000/v1"
	}
	if err := ctrl.UpdateSettings(context.Background(), settings); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	return ctrl, ctrl.Subscribe(ctx)
}

func awaitValue[Value any](t *testing.T, ch <-chan Value) Value {
	t.Helper()
	select {
	case value := <-ch:
		return value
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for signal")
		var zero Value
		return zero
	}
}

func awaitPhase(t *testing.T, sub <-chan domain.AppSnapshot, phase domain.CapsulePhase) domain.CapsuleState {
	t.Helper()
	return waitForSnapshot(t, sub, func(s domain.AppSnapshot) bool { return s.Capsule.Phase == phase }).Capsule
}

func assertRoute(t *testing.T, capsule domain.CapsuleState, language, source, route string) {
	t.Helper()
	if capsule.Language != language || capsule.AudioSource != source || capsule.STTRoute != route {
		t.Errorf("%s metadata = [%s %s %s], want [%s %s %s]", capsule.Phase, capsule.Language, capsule.AudioSource, capsule.STTRoute, language, source, route)
	}
}

func assertDictationHistory(t *testing.T, ctrl *Controller, raw, output, provider string) {
	t.Helper()
	page, err := ctrl.SearchHistory(context.Background(), domain.HistoryQuery{})
	if err != nil || len(page.Entries) != 1 {
		t.Fatalf("history = %+v, err = %v", page, err)
	}
	entry := page.Entries[0]
	if entry.RawText != raw || entry.ProcessedText != output || entry.LLMProvider != provider || entry.OutputStatus != domain.OutputInserted {
		t.Fatalf("unexpected history entry: %+v", entry)
	}
}

func TestFailedDictationAutoCopiesToClipboard(t *testing.T) {
	const rawText, polishedText = "嗯，保留这段话", "保留这段话。"
	for _, tc := range []struct {
		name       string
		outputErr  error
		autoPolish bool
		raw        string
		wantText   string
	}{
		{name: "target changed", outputErr: domain.ErrTargetChanged, autoPolish: true, raw: rawText, wantText: polishedText},
		{name: "accessibility required", outputErr: domain.ErrPermissionRequired, autoPolish: true, raw: rawText, wantText: polishedText},
		{name: "output error with fast path", outputErr: errors.New("keyboard unavailable"), autoPolish: true, raw: "今天天气不错。", wantText: "今天天气不错。"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			native := &fakeNative{
				activeApp: domain.ActiveAppContext{BundleID: "test.editor", TargetToken: "original window"},
				injectErr: tc.outputErr,
			}
			engine := &fakeSTTEngine{id: domain.STTAppleSpeech, fn: func(context.Context, domain.AudioBuffer, domain.TranscribeOptions) (domain.Transcription, error) {
				return domain.Transcription{Text: tc.raw}, nil
			}}
			client := &fakePolishClient{polish: func(context.Context, domain.PolishRequest) (string, error) {
				return polishedText, nil
			}}
			ctrl, sub := dictationFixture(t, Deps{
				Audio: &fakeAudio{}, Native: native, LLM: client,
				ErrorResetDelay: 30 * time.Millisecond, SuccessResetDelay: 30 * time.Millisecond,
			}, engine, func(settings *domain.Settings) {
				settings.AutoPolish = tc.autoPolish
				if tc.name != "output error with fast path" {
					settings.PolishMinChars = -1
				}
				settings.LLM = domain.LLMConfig{Provider: "test", BaseURL: "http://localhost/v1", Model: "test-model"}
			})
			before := ctrl.Snapshot().LibraryRevision
			native.mu.Lock()
			native.clipboard = "user-original-clipboard"
			native.mu.Unlock()
			if err := ctrl.StartRecording(ctx, domain.HotkeyPTT); err != nil {
				t.Fatal(err)
			}
			if err := ctrl.StopRecording(ctx); err != nil {
				t.Fatal(err)
			}
			snap := waitForSnapshot(t, sub, func(s domain.AppSnapshot) bool {
				return s.Recovery.Visible && s.Capsule.Phase == domain.CapsuleIdle
			})
			if snap.Recovery.Text != tc.wantText {
				t.Fatalf("recovery = %+v, want text %q", snap.Recovery, tc.wantText)
			}
			// Strict 1A invariant: never silently overwrite the user's clipboard.
			if clip, err := native.ClipboardRead(ctx); err != nil || clip != "user-original-clipboard" {
				t.Fatalf("clipboard was polluted: got %q (err=%v), want untouched %q", clip, err, "user-original-clipboard")
			}
			if snap.LibraryRevision != before+1 {
				t.Fatalf("library revision = %d, want %d", snap.LibraryRevision, before+1)
			}
			page, err := ctrl.SearchHistory(ctx, domain.HistoryQuery{})
			if err != nil || len(page.Entries) != 1 {
				t.Fatalf("history = %+v, err = %v", page, err)
			}
			entry := page.Entries[0]
			if entry.ProcessedText != tc.wantText || entry.OutputStatus != domain.OutputFailed {
				t.Fatalf("failed history entry = %+v", entry)
			}
			if err := ctrl.DismissRecovery(ctx); err != nil {
				t.Fatal(err)
			}
			waitForSnapshot(t, sub, func(s domain.AppSnapshot) bool { return !s.Recovery.Visible })
		})
	}
}

func TestRecoverFailedDictationOutput(t *testing.T) {
	const rawText, polishedText = "嗯，保留这段话", "保留这段话。"
	const resetDelay = 30 * time.Millisecond
	for _, action := range []string{"copy", "close", "record again"} {
		t.Run(action, func(t *testing.T) {
			ctx := context.Background()
			outputErr, outputKey := domain.ErrTargetChanged, "errors.target_changed"
			native := &fakeNative{
				activeApp: domain.ActiveAppContext{BundleID: "test.editor", AppName: "Editor", TargetToken: "original window"},
				injectErr: outputErr,
				clipboard: "keep-me",
			}
			engine := &fakeSTTEngine{id: domain.STTAppleSpeech, fn: func(context.Context, domain.AudioBuffer, domain.TranscribeOptions) (domain.Transcription, error) {
				return domain.Transcription{Text: rawText}, nil
			}}
			client := &fakePolishClient{polish: func(context.Context, domain.PolishRequest) (string, error) {
				return polishedText, nil
			}}
			ctrl, sub := dictationFixture(t, Deps{
				Audio: &fakeAudio{}, Native: native, LLM: client,
				ErrorResetDelay: resetDelay, SuccessResetDelay: 150 * time.Millisecond,
			}, engine, func(settings *domain.Settings) {
				settings.AutoPolish = true
				settings.PolishMinChars = -1
				settings.LLM = domain.LLMConfig{Provider: "test", BaseURL: "http://localhost/v1", Model: "test-model"}
				settings.OutputMethod = domain.OutputClipboardPaste
				settings.ProtectClipboard = true
			})
			before := ctrl.Snapshot().LibraryRevision
			if err := ctrl.StartRecording(ctx, domain.HotkeyPTT); err != nil {
				t.Fatal(err)
			}
			if err := ctrl.StopRecording(ctx); err != nil {
				t.Fatal(err)
			}
			snapshot := waitForSnapshot(t, sub, func(s domain.AppSnapshot) bool {
				return s.Recovery.Visible && s.Capsule.Phase == domain.CapsuleIdle
			})
			if snapshot.Recovery.Text != polishedText || snapshot.Recovery.Reason != domain.RecoveryReasonFocusChanged {
				t.Fatalf("recovery = %+v", snapshot.Recovery)
			}
			if snapshot.LibraryRevision != before+1 {
				t.Fatalf("library revision = %d, want %d", snapshot.LibraryRevision, before+1)
			}
			page, err := ctrl.SearchHistory(ctx, domain.HistoryQuery{})
			if err != nil || len(page.Entries) != 1 {
				t.Fatalf("history = %+v, err = %v", page, err)
			}
			entry := page.Entries[0]
			if entry.RawText != rawText || entry.ProcessedText != polishedText || entry.OutputStatus != domain.OutputFailed || entry.OutputMessage.Key != outputKey {
				t.Fatalf("failed output history = %+v", entry)
			}
			// Never auto-dismisses without user action.
			if action == "copy" {
				select {
				case update := <-sub:
					t.Fatalf("recovery dismissed without user action: %+v", update.Recovery)
				case <-time.After(4 * resetDelay):
				}
			}

			switch action {
			case "copy":
				if err := ctrl.CopyRecoveryResult(ctx); err != nil {
					t.Fatal(err)
				}
				if text, err := native.ClipboardRead(ctx); err != nil || text != polishedText {
					t.Fatalf("clipboard = %q, err = %v", text, err)
				}
				if err := ctrl.DismissRecovery(ctx); err != nil {
					t.Fatal(err)
				}
				waitForSnapshot(t, sub, func(s domain.AppSnapshot) bool { return !s.Recovery.Visible })
			case "close":
				if err := ctrl.DismissRecovery(ctx); err != nil {
					t.Fatal(err)
				}
				waitForSnapshot(t, sub, func(s domain.AppSnapshot) bool { return !s.Recovery.Visible })
				if text, err := native.ClipboardRead(ctx); err != nil || text != "keep-me" {
					t.Fatalf("dismiss modified clipboard: %q (err=%v)", text, err)
				}
			case "record again":
				// Starting a brand-new recording MUST NOT clear an unhandled recovery dock.
				if err := ctrl.StartRecording(ctx, domain.HotkeyPTT); err != nil {
					t.Fatal(err)
				}
				listening := waitForSnapshot(t, sub, func(s domain.AppSnapshot) bool {
					return s.Capsule.Phase == domain.CapsuleListening
				})
				if !listening.Recovery.Visible || listening.Recovery.Text != polishedText {
					t.Fatalf("StartRecording cleared pending recovery: %+v", listening.Recovery)
				}
				if err := ctrl.CancelRecording(ctx); err != nil {
					t.Fatal(err)
				}
				cancelled := waitForSnapshot(t, sub, func(s domain.AppSnapshot) bool {
					return s.Capsule.Phase == domain.CapsuleCancelled
				})
				if !cancelled.Recovery.Visible || cancelled.Recovery.Text != polishedText {
					t.Fatalf("CancelRecording cleared pending recovery: %+v", cancelled.Recovery)
				}
			}
		})
	}
}

func TestCancelDuringInjectionKeepsHistoryWithoutReopeningCapsule(t *testing.T) {
	ctx := context.Background()
	native := &gatedInjector{
		fakeNative: &fakeNative{},
		requests:   make(chan domain.InjectionRequest, 1),
		release:    make(chan struct{}),
	}
	engine := &fakeSTTEngine{id: domain.STTAppleSpeech, fn: func(context.Context, domain.AudioBuffer, domain.TranscribeOptions) (domain.Transcription, error) {
		return domain.Transcription{Text: "keep this text"}, nil
	}}
	ctrl, sub := dictationFixture(t, Deps{Audio: &fakeAudio{}, Native: native}, engine, func(*domain.Settings) {})
	before := ctrl.Snapshot().LibraryRevision
	if err := ctrl.StartRecording(ctx, domain.HotkeyPTT); err != nil {
		t.Fatal(err)
	}
	if err := ctrl.StopRecording(ctx); err != nil {
		t.Fatal(err)
	}
	awaitValue(t, native.requests)
	if err := ctrl.CancelRecording(ctx); err != nil {
		t.Fatal(err)
	}
	snapshot := waitForSnapshot(t, sub, func(s domain.AppSnapshot) bool { return s.LibraryRevision > before })
	if snapshot.Capsule.NeedsManualCopy || snapshot.Capsule.ResultText != "" || snapshot.Capsule.Phase == domain.CapsuleError {
		t.Fatalf("cancellation reopened the result: %+v", snapshot.Capsule)
	}
	page, err := ctrl.SearchHistory(ctx, domain.HistoryQuery{})
	if err != nil || len(page.Entries) != 1 || page.Entries[0].ProcessedText != "keep this text" || page.Entries[0].OutputStatus != domain.OutputFailed {
		t.Fatalf("history after canceled injection = %+v, err = %v", page, err)
	}
	if clip, err := native.ClipboardRead(ctx); err != nil || clip != "" {
		t.Fatalf("canceled injection touched clipboard: %q, err = %v", clip, err)
	}
}

func TestStreamingDictationPublishesPartialsAndUsesFinal(t *testing.T) {
	ctx := context.Background()
	audio := &fakeAudio{
		devices: []domain.AudioDevice{{ID: "builtin", Default: true}, {ID: "phone", Remote: true}},
		stopBuf: domain.AudioBuffer{Samples: []float32{0.1, 0.2}, Duration: time.Second},
	}
	finishStarted := make(chan struct{})
	finishRelease := make(chan struct{})
	started := make(chan domain.STTConfig, 1)
	engine := &fakeStreamEngine{
		fakeSTTEngine: &fakeSTTEngine{id: domain.STTDeepgram, fn: func(context.Context, domain.AudioBuffer, domain.TranscribeOptions) (domain.Transcription, error) {
			t.Error("batch transcription called despite successful stream")
			return domain.Transcription{}, domain.ErrNoSpeech
		}},
		start: func(_ context.Context, opts domain.TranscribeOptions, partial func(domain.PartialTranscript)) (domain.StreamingSTTSession, error) {
			started <- opts.Config
			return &fakeStreamSession{
				push: func(chunk domain.AudioChunk) error {
					if chunk.Samples[0] == 0.1 {
						partial(domain.PartialTranscript{Text: "你好", Language: "zh"})
					} else {
						partial(domain.PartialTranscript{Text: "你好世界"})
						partial(domain.PartialTranscript{Text: " "})
					}
					return nil
				},
				finish: func(ctx context.Context) (domain.Transcription, error) {
					if audio.IsRecording() {
						t.Error("Finish called before audio stopped")
					}
					close(finishStarted)
					select {
					case <-ctx.Done():
						return domain.Transcription{}, ctx.Err()
					case <-finishRelease:
						return domain.Transcription{Text: "你好，世界。", Language: "zh-CN"}, nil
					}
				},
				cancel: func() {},
			}, nil
		},
	}
	native := &gatedInjector{fakeNative: &fakeNative{}, requests: make(chan domain.InjectionRequest, 1), release: make(chan struct{})}
	ctrl, sub := dictationFixture(t, Deps{Audio: audio, Native: native}, engine, func(settings *domain.Settings) {
		settings.AudioDeviceID = "phone"
		settings.STT.Language = ""
		settings.LiveStreaming = true
	})
	if err := ctrl.StartRecording(ctx, domain.HotkeyPTT); err != nil {
		t.Fatal(err)
	}
	assertRoute(t, awaitPhase(t, sub, domain.CapsuleListening), "auto", "lan", "cloud")
	if config := awaitValue(t, started); config.Provider != domain.STTDeepgram || config.Language != "" {
		t.Fatalf("stream config = %+v", config)
	}
	audio.pushLevel(0.4)
	for index, text := range []string{"你好", "你好世界"} {
		audio.samplesCh <- domain.AudioChunk{Samples: audio.stopBuf.Samples[index : index+1]}
		capsule := waitForSnapshot(t, sub, func(s domain.AppSnapshot) bool {
			return s.Capsule.PartialText == text && len(s.Capsule.Levels) > 0
		}).Capsule
		assertRoute(t, capsule, "zh", "lan", "cloud")
		if capsule.Duration <= 0 || !reflect.DeepEqual(capsule.Levels, []float32{0.4}) {
			t.Fatalf("lost waveform or duration: %+v", capsule)
		}
	}
	if err := ctrl.StopRecording(ctx); err != nil {
		t.Fatal(err)
	}
	awaitValue(t, finishStarted)
	transcribing := awaitPhase(t, sub, domain.CapsuleTranscribing)
	assertRoute(t, transcribing, "zh", "lan", "cloud")
	if transcribing.Duration != time.Second || transcribing.PartialText != "你好世界" {
		t.Fatalf("transcribing capsule = %+v", transcribing)
	}
	close(finishRelease)
	if request := awaitValue(t, native.requests); request.Text != "你好，世界。" {
		t.Fatalf("injected %q", request.Text)
	}
	assertRoute(t, awaitPhase(t, sub, domain.CapsuleInjecting), "zh-CN", "lan", "cloud")
	close(native.release)
	assertRoute(t, awaitPhase(t, sub, domain.CapsuleSuccess), "zh-CN", "lan", "cloud")
	assertDictationHistory(t, ctrl, "你好，世界。", "你好，世界。", "")
	if clip, err := native.ClipboardRead(ctx); err != nil || clip != "" {
		t.Fatalf("successful injection touched clipboard: %q, err = %v", clip, err)
	}
}

func TestStreamingDictationRejectsPartialAfterBatchFailure(t *testing.T) {
	audio := &fakeAudio{stopBuf: domain.AudioBuffer{Samples: []float32{.2, .3}, Duration: time.Second}}
	ready := make(chan struct{})
	engine := &fakeStreamEngine{
		fakeSTTEngine: &fakeSTTEngine{id: domain.STTAppleSpeech, fn: func(context.Context, domain.AudioBuffer, domain.TranscribeOptions) (domain.Transcription, error) {
			return domain.Transcription{}, domain.ErrNoSpeech
		}},
		start: func(_ context.Context, _ domain.TranscribeOptions, partial func(domain.PartialTranscript)) (domain.StreamingSTTSession, error) {
			partial(domain.PartialTranscript{Text: "kept preview", Language: "en"})
			close(ready)
			return &fakeStreamSession{cancel: func() {}}, nil
		},
	}
	ctrl, sub := dictationFixture(t, Deps{Audio: audio, Native: &fakeNative{}, SaveHistoryAudio: func(context.Context, domain.AudioBuffer) (string, error) { return "/tmp/failed.caf", nil }}, engine, func(settings *domain.Settings) { settings.LiveStreaming = true })
	if err := ctrl.StartRecording(t.Context(), domain.HotkeyPTT); err != nil {
		t.Fatal(err)
	}
	awaitValue(t, ready)
	if err := ctrl.StopRecording(t.Context()); err != nil {
		t.Fatal(err)
	}
	awaitPhase(t, sub, domain.CapsuleError)
	page, err := ctrl.SearchHistory(t.Context(), domain.HistoryQuery{})
	if err != nil || len(page.Entries) != 1 || page.Entries[0].AudioPath == "" || page.Entries[0].RawText != "" || page.Entries[0].OutputStatus != domain.OutputFailed {
		t.Fatal(page, err)
	}
}

func TestStreamingDictationPreservesPartialOnBackendFinalizeError(t *testing.T) {
	audio := &fakeAudio{stopBuf: domain.AudioBuffer{Samples: []float32{.2, .3}, Duration: 6 * time.Second}}
	native := &fakeNative{}
	ready := make(chan struct{})
	engine := &fakeStreamEngine{
		fakeSTTEngine: &fakeSTTEngine{id: domain.STTSGLangOmni, fn: func(context.Context, domain.AudioBuffer, domain.TranscribeOptions) (domain.Transcription, error) {
			return domain.Transcription{}, stt.ErrOmniClosed
		}},
		start: func(_ context.Context, _ domain.TranscribeOptions, partial func(domain.PartialTranscript)) (domain.StreamingSTTSession, error) {
			partial(domain.PartialTranscript{Text: "这里的话看着非常的难受，应该是查询。", Language: "zh"})
			close(ready)
			return &fakeStreamSession{
				push: func(domain.AudioChunk) error { return nil },
				finish: func(context.Context) (domain.Transcription, error) {
					return domain.Transcription{}, stt.ErrOmniClosed
				},
				cancel: func() {},
			}, nil
		},
	}
	ctrl, sub := dictationFixture(t, Deps{
		Audio:            audio,
		Native:           native,
		SaveHistoryAudio: func(context.Context, domain.AudioBuffer) (string, error) { return "/tmp/partial-saved.caf", nil },
	}, engine, func(settings *domain.Settings) {
		settings.STT = domain.STTConfig{Provider: domain.STTSGLangOmni, Language: "zh"}
		settings.LiveStreaming = true
	})
	if err := ctrl.StartRecording(t.Context(), domain.HotkeyPTT); err != nil {
		t.Fatal(err)
	}
	awaitValue(t, ready)
	if err := ctrl.StopRecording(t.Context()); err != nil {
		t.Fatal(err)
	}
	awaitPhase(t, sub, domain.CapsuleSuccess)

	const wantText = "这里的话看着非常的难受，应该是查询。"
	if len(native.injections) != 1 || native.injections[0].Text != wantText {
		t.Fatalf("injections = %+v, want single injection %q", native.injections, wantText)
	}
	assertDictationHistory(t, ctrl, wantText, wantText, "")
}

func TestStreamingDictationFallsBackToFullBuffer(t *testing.T) {
	streamErr := errors.New("stream unavailable")
	for _, failure := range []string{"start", "push", "finish", "shrink", "dropped samples", "different source", "stalled push"} {
		t.Run(failure, func(t *testing.T) {
			ctx := context.Background()
			audio := &fakeAudio{stopBuf: domain.AudioBuffer{Samples: []float32{0.2, 0.3}, Duration: time.Second}}
			calls := make(chan domain.AudioBuffer, 2)
			cancelled := make(chan struct{}, 2)
			pushing := make(chan struct{})
			engine := &fakeStreamEngine{
				fakeSTTEngine: &fakeSTTEngine{id: domain.STTOpenAI, fn: func(_ context.Context, buf domain.AudioBuffer, _ domain.TranscribeOptions) (domain.Transcription, error) {
					calls <- buf
					return domain.Transcription{Text: "full recording"}, nil
				}},
				start: func(streamCtx context.Context, _ domain.TranscribeOptions, partial func(domain.PartialTranscript)) (domain.StreamingSTTSession, error) {
					if failure == "shrink" {
						partial(domain.PartialTranscript{Text: strings.Repeat("字", 357)})
					}
					if failure == "start" {
						return nil, streamErr
					}
					return &fakeStreamSession{
						push: func(domain.AudioChunk) error {
							if failure == "stalled push" {
								close(pushing)
								<-streamCtx.Done()
								return streamCtx.Err()
							}
							if failure == "push" {
								return streamErr
							}
							return nil
						},
						finish: func(context.Context) (domain.Transcription, error) {
							if failure == "shrink" {
								return domain.Transcription{Text: strings.Repeat("字", 218)}, nil
							}
							if failure != "finish" {
								t.Error("Finish called on an incomplete stream")
							}
							return domain.Transcription{}, streamErr
						},
						cancel: func() { cancelled <- struct{}{} },
					}, nil
				},
			}
			ctrl, sub := dictationFixture(t, Deps{Audio: audio, Native: &fakeNative{}}, engine, func(settings *domain.Settings) {
				settings.STT.BaseURL = "http://[::1]:8080/v1"
				settings.STT.Language = "en-US"
				settings.LiveStreaming = true
			})
			if err := ctrl.StartRecording(ctx, domain.HotkeyPTT); err != nil {
				t.Fatal(err)
			}
			if failure == "different source" {
				audio.samplesCh <- domain.AudioChunk{Samples: []float32{.5, .6}}
			} else if failure != "dropped samples" {
				audio.samplesCh <- domain.AudioChunk{Samples: audio.stopBuf.Samples}
			}
			if failure == "stalled push" {
				awaitValue(t, pushing)
				stopped := make(chan error, 1)
				go func() { stopped <- ctrl.StopRecording(ctx) }()
				if err := awaitValue(t, stopped); err != nil || audio.IsRecording() {
					t.Fatalf("StopRecording did not stop audio: %v", err)
				}
			} else if err := ctrl.StopRecording(ctx); err != nil {
				t.Fatal(err)
			}
			assertRoute(t, awaitPhase(t, sub, domain.CapsuleSuccess), "en-US", "local", "local")
			if buf := awaitValue(t, calls); !reflect.DeepEqual(buf, audio.stopBuf) {
				t.Fatalf("fallback buffer = %+v, want %+v", buf, audio.stopBuf)
			}
			if failure != "start" {
				awaitValue(t, cancelled)
			}
			assertDictationHistory(t, ctrl, "full recording", "full recording", "")
		})
	}
}

func TestCancelStreamingDictationDoesNotFallBack(t *testing.T) {
	for _, duringFinish := range []bool{false, true} {
		name := "listening"
		if duringFinish {
			name = "finish"
		}
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			pushed, finishing, cancelled := make(chan struct{}), make(chan struct{}), make(chan struct{})
			audio := &fakeAudio{stopBuf: domain.AudioBuffer{Samples: []float32{0.1}}}
			engine := &fakeStreamEngine{
				fakeSTTEngine: &fakeSTTEngine{id: domain.STTAppleSpeech, fn: func(context.Context, domain.AudioBuffer, domain.TranscribeOptions) (domain.Transcription, error) {
					t.Error("batch transcription called after cancellation")
					return domain.Transcription{}, domain.ErrNoSpeech
				}},
				start: func(context.Context, domain.TranscribeOptions, func(domain.PartialTranscript)) (domain.StreamingSTTSession, error) {
					return &fakeStreamSession{
						push: func(domain.AudioChunk) error { close(pushed); return nil },
						finish: func(ctx context.Context) (domain.Transcription, error) {
							close(finishing)
							<-ctx.Done()
							return domain.Transcription{}, ctx.Err()
						},
						cancel: func() { close(cancelled) },
					}, nil
				},
			}
			ctrl, sub := dictationFixture(t, Deps{Audio: audio}, engine, func(settings *domain.Settings) { settings.LiveStreaming = true })
			if err := ctrl.StartRecording(ctx, domain.HotkeyPTT); err != nil {
				t.Fatal(err)
			}
			audio.samplesCh <- domain.AudioChunk{Samples: audio.stopBuf.Samples}
			awaitValue(t, pushed)
			if duringFinish {
				if err := ctrl.StopRecording(ctx); err != nil {
					t.Fatal(err)
				}
				awaitValue(t, finishing)
			}
			if err := ctrl.CancelRecording(ctx); err != nil {
				t.Fatal(err)
			}
			awaitValue(t, cancelled)
			awaitPhase(t, sub, domain.CapsuleCancelled)
			if audio.IsRecording() {
				t.Fatal("microphone still active after cancellation")
			}
		})
	}
}

func TestPolishSkipAndCancellation(t *testing.T) {
	const raw = "um the original words"
	for _, action := range []string{"skip command", "skip hotkey", "cancel hotkey"} {
		t.Run(action, func(t *testing.T) {
			ctx := context.Background()
			audio := &fakeAudio{devices: []domain.AudioDevice{{ID: "builtin", Default: true}}}
			native := &gatedInjector{
				fakeNative: &fakeNative{activeApp: domain.ActiveAppContext{BundleID: "test.editor"}},
				requests:   make(chan domain.InjectionRequest, 1),
				release:    make(chan struct{}),
			}
			hotkeys := &skipHotkeys{fakeHotkeys: newFakeHotkeys(), gates: make(chan bool, 4)}
			engine := &fakeSTTEngine{id: domain.STTAppleSpeech, fn: func(context.Context, domain.AudioBuffer, domain.TranscribeOptions) (domain.Transcription, error) {
				return domain.Transcription{Text: raw, Language: "en-US"}, nil
			}}
			invoked := make(chan domain.PolishRequest, 1)
			requestCancelled, allowReturn := make(chan struct{}), make(chan struct{})
			client := &fakePolishClient{polish: func(ctx context.Context, req domain.PolishRequest) (string, error) {
				invoked <- req
				<-ctx.Done()
				close(requestCancelled)
				<-allowReturn
				return "late AI response", nil
			}}
			ctrl, sub := dictationFixture(t, Deps{Audio: audio, Native: native, Hotkeys: hotkeys, LLM: client}, engine, func(settings *domain.Settings) {
				settings.STT.Language = "auto"
				settings.AutoPolish = true
				settings.LLM = domain.LLMConfig{Provider: "test", BaseURL: "http://localhost/v1", Model: "test-model"}
			})
			defer close(allowReturn)
			if err := ctrl.StartRecording(ctx, domain.HotkeyPTT); err != nil {
				t.Fatal(err)
			}
			assertRoute(t, awaitPhase(t, sub, domain.CapsuleListening), "auto", "local", "local")
			if err := ctrl.StopRecording(ctx); err != nil {
				t.Fatal(err)
			}
			capsule := awaitPhase(t, sub, domain.CapsulePolishing)
			assertRoute(t, capsule, "en-US", "local", "local")
			if capsule.PartialText != raw || !capsule.CanSkipPolish || !awaitValue(t, hotkeys.gates) {
				t.Fatalf("polish not skippable: %+v", capsule)
			}
			if req := awaitValue(t, invoked); req.Text != raw || req.App.BundleID != "test.editor" {
				t.Fatalf("polish request = %+v", req)
			}
			switch action {
			case "skip command":
				if err := ctrl.SkipPolish(ctx); err != nil {
					t.Fatal(err)
				}
			case "skip hotkey":
				hotkeys.events <- domain.HotkeyEvent{Type: domain.HotkeySkipPolish}
			case "cancel hotkey":
				// Global cancel hotkeys are disabled; manual CancelRecording (Capsule ×) still cancels.
				hotkeys.events <- domain.HotkeyEvent{Type: domain.HotkeyCancel}
				time.Sleep(25 * time.Millisecond)
				if ctrl.Snapshot().Capsule.Phase != domain.CapsulePolishing {
					t.Fatalf("HotkeyCancel unexpectedly cancelled polishing: %+v", ctrl.Snapshot().Capsule)
				}
				if err := ctrl.CancelRecording(ctx); err != nil {
					t.Fatal(err)
				}
			}
			awaitValue(t, requestCancelled)
			if awaitValue(t, hotkeys.gates) {
				t.Fatal("Space hotkey still enabled")
			}
			if action == "cancel hotkey" {
				awaitPhase(t, sub, domain.CapsuleCancelled)
				if len(native.requests) != 0 {
					t.Fatal("injection started despite user cancellation")
				}
				if page, err := ctrl.SearchHistory(ctx, domain.HistoryQuery{}); err != nil || page.Total != 0 {
					t.Fatalf("history after cancellation = %+v, err = %v", page, err)
				}
				return
			}
			request := awaitValue(t, native.requests)
			if request.Text != raw || request.Target.BundleID != "test.editor" {
				t.Fatalf("injection = %+v", request)
			}
			capsule = awaitPhase(t, sub, domain.CapsuleInjecting)
			assertRoute(t, capsule, "en-US", "local", "local")
			if capsule.CanSkipPolish {
				t.Fatal("skip still visible during injection")
			}
			close(native.release)
			if capsule := awaitPhase(t, sub, domain.CapsuleSuccess); capsule.Message.Key != "capsule.polishSkipped" {
				t.Fatalf("success message = %q", capsule.Message.Key)
			}
			assertDictationHistory(t, ctrl, raw, raw, "")
		})
	}
}

func TestPolishDisabledOrUnconfiguredInjectsRaw(t *testing.T) {
	for _, condition := range []string{"disabled", "missing model", "missing base URL"} {
		t.Run(condition, func(t *testing.T) {
			ctx := context.Background()
			hotkeys := &skipHotkeys{fakeHotkeys: newFakeHotkeys(), gates: make(chan bool, 4)}
			engine := &fakeSTTEngine{id: domain.STTOpenAI, fn: func(context.Context, domain.AudioBuffer, domain.TranscribeOptions) (domain.Transcription, error) {
				return domain.Transcription{Text: "raw text"}, nil
			}}
			client := &fakePolishClient{polish: func(context.Context, domain.PolishRequest) (string, error) {
				t.Error("unexpected polish request")
				return "AI output", nil
			}}
			audio := &fakeAudio{devices: []domain.AudioDevice{{ID: "phone", Default: true, Remote: true}}}
			ctrl, sub := dictationFixture(t, Deps{Audio: audio, Native: &fakeNative{}, Hotkeys: hotkeys, LLM: client}, engine, func(settings *domain.Settings) {
				settings.AudioDeviceID = ""
				settings.STT.BaseURL = "https://speech.example/v1"
				settings.STT.Language = "zh-CN"
				settings.AutoPolish = condition != "disabled"
				settings.LLM = domain.LLMConfig{Provider: "test", BaseURL: "http://localhost/v1", Model: "test-model"}
				if condition == "missing model" {
					settings.LLM.Model = ""
				} else if condition == "missing base URL" {
					settings.LLM.BaseURL = ""
				}
			})
			if err := ctrl.StartRecording(ctx, domain.HotkeyPTT); err != nil {
				t.Fatal(err)
			}
			if err := ctrl.StopRecording(ctx); err != nil {
				t.Fatal(err)
			}
			assertRoute(t, awaitPhase(t, sub, domain.CapsuleSuccess), "zh-CN", "lan", "cloud")
			if len(hotkeys.gates) != 0 {
				t.Fatal("Space hotkey toggled despite skipping the AI stage")
			}
			assertDictationHistory(t, ctrl, "raw text", "raw text", "")
		})
	}
}

func TestDictationHistoryAudioArchiving(t *testing.T) {
	sampleBuf := domain.AudioBuffer{
		Format:   domain.AudioFormat{SampleRate: 16000, Channels: 1},
		Samples:  []float32{0.1, -0.1, 0.2, -0.2},
		Duration: time.Second,
	}

	t.Run("enabled by default saves audio path", func(t *testing.T) {
		ctx := context.Background()
		called := 0
		engine := &fakeSTTEngine{id: domain.STTAppleSpeech, fn: func(context.Context, domain.AudioBuffer, domain.TranscribeOptions) (domain.Transcription, error) {
			return domain.Transcription{Text: "hello archive"}, nil
		}}
		ctrl, sub := dictationFixture(t, Deps{
			Audio:  &fakeAudio{stopBuf: sampleBuf},
			Native: &fakeNative{},
			SaveHistoryAudio: func(_ context.Context, buf domain.AudioBuffer) (string, error) {
				called++
				if len(buf.Samples) == 0 {
					t.Error("expected audio samples")
				}
				return "/tmp/history/1.m4a", nil
			},
		}, engine, func(*domain.Settings) {})

		if err := ctrl.StartRecording(ctx, domain.HotkeyPTT); err != nil {
			t.Fatal(err)
		}
		if err := ctrl.StopRecording(ctx); err != nil {
			t.Fatal(err)
		}
		awaitPhase(t, sub, domain.CapsuleSuccess)

		if called != 1 {
			t.Fatalf("SaveHistoryAudio called %d times, want 1", called)
		}
		page, err := ctrl.SearchHistory(ctx, domain.HistoryQuery{})
		if err != nil || len(page.Entries) != 1 {
			t.Fatalf("SearchHistory = %+v, err=%v", page, err)
		}
		if page.Entries[0].AudioPath != "/tmp/history/1.m4a" {
			t.Fatalf("AudioPath = %q, want %q", page.Entries[0].AudioPath, "/tmp/history/1.m4a")
		}
	})

	t.Run("disabled skips audio archiving", func(t *testing.T) {
		ctx := context.Background()
		called := 0
		engine := &fakeSTTEngine{id: domain.STTAppleSpeech, fn: func(context.Context, domain.AudioBuffer, domain.TranscribeOptions) (domain.Transcription, error) {
			return domain.Transcription{Text: "no archive"}, nil
		}}
		ctrl, sub := dictationFixture(t, Deps{
			Audio:  &fakeAudio{stopBuf: sampleBuf},
			Native: &fakeNative{},
			SaveHistoryAudio: func(context.Context, domain.AudioBuffer) (string, error) {
				called++
				return "/tmp/history/should-not-save.m4a", nil
			},
		}, engine, func(settings *domain.Settings) {
			settings.History.DisableAudio = true
		})

		if err := ctrl.StartRecording(ctx, domain.HotkeyPTT); err != nil {
			t.Fatal(err)
		}
		if err := ctrl.StopRecording(ctx); err != nil {
			t.Fatal(err)
		}
		awaitPhase(t, sub, domain.CapsuleSuccess)

		if called != 0 {
			t.Fatalf("SaveHistoryAudio called %d times, want 0", called)
		}
		page, err := ctrl.SearchHistory(ctx, domain.HistoryQuery{})
		if err != nil || len(page.Entries) != 1 {
			t.Fatalf("SearchHistory = %+v, err=%v", page, err)
		}
		if page.Entries[0].AudioPath != "" {
			t.Fatalf("AudioPath = %q, want empty", page.Entries[0].AudioPath)
		}
	})

	t.Run("audio archive failure still saves text history", func(t *testing.T) {
		ctx := context.Background()
		called := 0
		engine := &fakeSTTEngine{id: domain.STTAppleSpeech, fn: func(context.Context, domain.AudioBuffer, domain.TranscribeOptions) (domain.Transcription, error) {
			return domain.Transcription{Text: "still saved"}, nil
		}}
		ctrl, sub := dictationFixture(t, Deps{
			Audio:  &fakeAudio{stopBuf: sampleBuf},
			Native: &fakeNative{},
			SaveHistoryAudio: func(context.Context, domain.AudioBuffer) (string, error) {
				called++
				return "", errors.New("disk full")
			},
		}, engine, func(*domain.Settings) {})

		if err := ctrl.StartRecording(ctx, domain.HotkeyPTT); err != nil {
			t.Fatal(err)
		}
		if err := ctrl.StopRecording(ctx); err != nil {
			t.Fatal(err)
		}
		awaitPhase(t, sub, domain.CapsuleSuccess)

		if called != 1 {
			t.Fatalf("SaveHistoryAudio called %d times, want 1", called)
		}
		page, err := ctrl.SearchHistory(ctx, domain.HistoryQuery{})
		if err != nil || len(page.Entries) != 1 {
			t.Fatalf("SearchHistory = %+v, err=%v", page, err)
		}
		if page.Entries[0].RawText != "still saved" || page.Entries[0].AudioPath != "" {
			t.Fatalf("unexpected entry = %+v", page.Entries[0])
		}
	})
}

type gatedStartAudio struct {
	*fakeAudio
	entered, release chan struct{}
}

func (a *gatedStartAudio) Start(ctx context.Context, opts domain.RecordingOptions) error {
	close(a.entered)
	<-a.release
	return a.fakeAudio.Start(ctx, opts)
}

func TestStartupStopAndEscape(t *testing.T) {
	for _, action := range []string{"stop", "escape"} {
		t.Run(action, func(t *testing.T) {
			audio := &gatedStartAudio{&fakeAudio{}, make(chan struct{}), make(chan struct{})}
			engine := &fakeSTTEngine{id: domain.STTOpenAI, fn: func(context.Context, domain.AudioBuffer, domain.TranscribeOptions) (domain.Transcription, error) {
				if action == "escape" {
					t.Error("cancelled recording reached STT")
				}
				return domain.Transcription{Text: "done"}, nil
			}}
			ctrl, sub := dictationFixture(t, Deps{Audio: audio, Native: &fakeNative{}}, engine, func(*domain.Settings) {})
			done := make(chan error, 1)
			go func() { done <- ctrl.StartRecording(t.Context(), domain.HotkeyPTT) }()
			awaitValue(t, audio.entered)
			if err := ctrl.StopRecording(t.Context()); err != nil {
				t.Error(err)
			}
			if action == "escape" {
				// HotkeyCancel must be ignored; only manual CancelRecording cancels.
				ctrl.handleHotkeyEvent(t.Context(), domain.HotkeyEvent{Type: domain.HotkeyCancel})
				if err := ctrl.CancelRecording(t.Context()); err != nil {
					t.Error(err)
				}
			}
			close(audio.release)
			if err := awaitValue(t, done); err != nil {
				t.Fatal(err)
			}
			if action == "escape" {
				awaitPhase(t, sub, domain.CapsuleCancelled)
			} else {
				awaitPhase(t, sub, domain.CapsuleSuccess)
			}
			if audio.IsRecording() || audio.stopCount != 1 {
				t.Fatal("capture did not stop exactly once")
			}
		})
	}
}

func TestClosedCapturePreservesRawTextOnPolishFailure(t *testing.T) {
	const raw = "Please keep every word of this message even if polishing fails midway through the request."
	audio := &fakeAudio{stopBuf: domain.AudioBuffer{Samples: []float32{.2}}, stopErr: errors.New("device disconnected")}
	native := &fakeNative{}
	engine := &fakeSTTEngine{id: domain.STTOpenAI, fn: func(ctx context.Context, _ domain.AudioBuffer, _ domain.TranscribeOptions) (domain.Transcription, error) {
		if _, ok := ctx.Deadline(); !ok {
			t.Error("STT has no deadline")
		}
		return domain.Transcription{Text: raw}, nil
	}}
	attempted := make(chan struct{}, 1)
	client := &fakePolishClient{polish: func(context.Context, domain.PolishRequest) (string, error) {
		attempted <- struct{}{}
		return "partial", errors.New("offline")
	}}
	ctrl, sub := dictationFixture(t, Deps{Audio: audio, Native: native, LLM: client}, engine, func(s *domain.Settings) {
		s.AutoPolish = true
		s.LLM = domain.LLMConfig{Provider: "test", BaseURL: "http://localhost/v1", Model: "test-model"}
	})
	if err := ctrl.StartRecording(t.Context(), domain.HotkeyPTT); err != nil {
		t.Fatal(err)
	}
	audio.mu.Lock()
	audio.recording = false
	close(audio.levelsCh)
	audio.levelsCh = nil
	audio.mu.Unlock()
	awaitValue(t, attempted)
	awaitPhase(t, sub, domain.CapsuleSuccess)
	assertDictationHistory(t, ctrl, raw, raw, "")
	native.mu.Lock()
	defer native.mu.Unlock()
	if len(native.injections) != 1 || native.injections[0].Text != raw {
		t.Fatalf("injections: %v", native.injections)
	}
}

func TestClosedLevelPreviewKeepsLiveCapture(t *testing.T) {
	audio := new(fakeAudio)
	ctrl, sub := dictationFixture(t, Deps{Audio: audio}, &fakeSTTEngine{id: domain.STTOpenAI}, func(*domain.Settings) {})
	if err := ctrl.StartRecording(t.Context(), domain.HotkeyPTT); err != nil {
		t.Fatal(err)
	}
	audio.mu.Lock()
	close(audio.levelsCh)
	audio.levelsCh = nil
	audio.mu.Unlock()
	for awaitValue(t, sub).Capsule.Duration < 3*levelPublishInterval {
		if !audio.IsRecording() {
			t.Fatal("preview closure stopped capture")
		}
	}
	if err := ctrl.CancelRecording(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func TestCrossDeviceRecording(t *testing.T) {
	for _, start := range []string{"desktop", "phone"} {
		for _, finish := range []string{"desktop", "phone", "esc"} {
			t.Run(start+"-"+finish, func(t *testing.T) {
				audio := new(fakeAudio)
				engine := &fakeSTTEngine{id: domain.STTOpenAI, fn: func(context.Context, domain.AudioBuffer, domain.TranscribeOptions) (domain.Transcription, error) {
					if finish == "esc" {
						t.Error("cancelled recording reached STT")
					}
					return domain.Transcription{Text: "done"}, nil
				}}
				ctrl, sub := dictationFixture(t, Deps{Audio: audio, Native: &fakeNative{}}, engine, func(*domain.Settings) {})
				ctx := t.Context()
				press := domain.HotkeyEvent{Type: domain.HotkeyPress, Mode: domain.HotkeyPTT}
				if start == "desktop" {
					ctrl.handleHotkeyEvent(ctx, press)
				} else if err := ctrl.StartRecording(ctx, domain.HotkeyPTT); err != nil {
					t.Fatal(err)
				}
				awaitPhase(t, sub, domain.CapsuleListening)
				if !errors.Is(ctrl.StartRecording(ctx, domain.HotkeyPTT), domain.ErrBusy) {
					t.Fatal("accepted duplicate start")
				}
				switch finish {
				case "esc":
					// Global HotkeyCancel must be ignored; manual CancelRecording (Capsule ×) cancels.
					ctrl.handleHotkeyEvent(ctx, domain.HotkeyEvent{Type: domain.HotkeyCancel})
					if !audio.IsRecording() {
						t.Fatal("HotkeyCancel unexpectedly stopped recording")
					}
					if err := ctrl.CancelRecording(ctx); err != nil {
						t.Fatal(err)
					}
				case "desktop":
					ctrl.handleHotkeyEvent(ctx, press)
				case "phone":
					if err := ctrl.StopRecording(ctx); err != nil {
						t.Fatal(err)
					}
				}
				_ = ctrl.StopRecording(ctx)
				if finish == "esc" {
					awaitPhase(t, sub, domain.CapsuleCancelled)
				} else {
					awaitPhase(t, sub, domain.CapsuleSuccess)
				}
				if audio.IsRecording() || audio.stopCount != 1 {
					t.Fatal("capture did not stop exactly once")
				}
			})
		}
	}
}

func TestStreamingPushFailureLogsError(t *testing.T) {
	var buf bytes.Buffer
	origOut := log.Writer()
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(origOut) })

	pushErr := errors.New("buffer overflow")
	cancelled := make(chan struct{}, 1)
	format := domain.AudioFormat{SampleRate: 16000, Channels: 1}
	samples := make([]float32, 1600) // 0.1s
	audio := &fakeAudio{stopBuf: domain.AudioBuffer{Format: format, Samples: samples, Duration: 100 * time.Millisecond}}
	engine := &fakeStreamEngine{
		fakeSTTEngine: &fakeSTTEngine{id: domain.STTSGLangOmni, fn: func(context.Context, domain.AudioBuffer, domain.TranscribeOptions) (domain.Transcription, error) {
			return domain.Transcription{Text: "fallback full text"}, nil
		}},
		start: func(context.Context, domain.TranscribeOptions, func(domain.PartialTranscript)) (domain.StreamingSTTSession, error) {
			var count int
			return &fakeStreamSession{
				push: func(domain.AudioChunk) error {
					count++
					if count == 2 {
						return pushErr
					}
					return nil
				},
				cancel: func() {
					select {
					case cancelled <- struct{}{}:
					default:
					}
				},
			}, nil
		},
	}
	ctrl, sub := dictationFixture(t, Deps{Audio: audio, Native: &fakeNative{}}, engine, func(settings *domain.Settings) { settings.LiveStreaming = true })
	if err := ctrl.StartRecording(t.Context(), domain.HotkeyPTT); err != nil {
		t.Fatal(err)
	}
	audio.samplesCh <- domain.AudioChunk{Format: format, Samples: samples}
	audio.samplesCh <- domain.AudioChunk{Format: format, Samples: samples}
	awaitValue(t, cancelled)
	if err := ctrl.StopRecording(t.Context()); err != nil {
		t.Fatal(err)
	}
	awaitPhase(t, sub, domain.CapsuleSuccess)
	logged := buf.String()
	if !strings.Contains(logged, "stt stream push failed") || !strings.Contains(logged, "pushed_samples=1600") || !strings.Contains(logged, pushErr.Error()) {
		t.Fatalf("expected structured push failure log, got: %q", logged)
	}
}

func TestTenMinuteHistoryRetranscription(t *testing.T) {
	archive := audio.NewArchiveStore(t.TempDir())
	buf := domain.AudioBuffer{Format: domain.AudioFormat{SampleRate: 16000, Channels: 1}, Samples: make([]float32, 16000*600), Duration: 10 * time.Minute}
	for i := range buf.Samples {
		buf.Samples[i] = float32(i%997) / 1200
	}
	calls := 0
	engine := &fakeSTTEngine{id: domain.STTAppleSpeech, fn: func(_ context.Context, got domain.AudioBuffer, opts domain.TranscribeOptions) (domain.Transcription, error) {
		calls++
		if got.Format != buf.Format || got.Duration != buf.Duration || !slices.Equal(got.Samples, buf.Samples) || opts.Config.Provider != domain.STTAppleSpeech {
			t.Errorf("incomplete recording: %v %d", got.Format, len(got.Samples))
		}
		if calls == 1 {
			return domain.Transcription{Text: "original"}, nil
		}
		return domain.Transcription{Text: "replay"}, nil
	}}
	ctrl, sub := dictationFixture(t, Deps{Audio: &fakeAudio{stopBuf: buf}, Native: &fakeNative{}, SaveHistoryAudio: archive.Save, LoadHistoryAudio: archive.Load}, engine, func(*domain.Settings) {})
	if err := ctrl.StartRecording(t.Context(), domain.HotkeyPTT); err != nil {
		t.Fatal(err)
	}
	if err := ctrl.StopRecording(t.Context()); err != nil {
		t.Fatal(err)
	}
	awaitPhase(t, sub, domain.CapsuleSuccess)
	page, err := ctrl.SearchHistory(t.Context(), domain.HistoryQuery{})
	if err != nil || len(page.Entries) != 1 {
		t.Fatal(page, err)
	}
	result, err := ctrl.RetranscribeHistory(t.Context(), page.Entries[0].ID)
	if err != nil || result.Text != "replay" || calls != 2 {
		t.Fatal(result, err, calls)
	}
	assertDictationHistory(t, ctrl, "original", "original", "")
}

type fakeIncrementalStreamSession struct {
	fakeStreamSession
	finishInc func(context.Context) (domain.Transcription, bool, error)
}

func (f *fakeIncrementalStreamSession) FinishIncremental(ctx context.Context) (domain.Transcription, bool, error) {
	return f.finishInc(ctx)
}

type capturingStreamingLLM struct {
	domain.LLMClient
	polishStream func(context.Context, domain.LLMConfig, domain.PolishRequest, func(string)) (string, error)
}

func (*capturingStreamingLLM) ListModels(context.Context, domain.LLMConfig) ([]string, error) {
	return nil, nil
}

func (c *capturingStreamingLLM) Polish(ctx context.Context, cfg domain.LLMConfig, req domain.PolishRequest) (string, error) {
	return c.polishStream(ctx, cfg, req, func(string) {})
}

func (c *capturingStreamingLLM) PolishStream(ctx context.Context, cfg domain.LLMConfig, req domain.PolishRequest, onDelta func(string)) (string, error) {
	return c.polishStream(ctx, cfg, req, onDelta)
}

func (c *capturingStreamingLLM) TranslateStream(context.Context, domain.LLMConfig, domain.TranslateRequest, func(string)) (string, error) {
	return "", nil
}

func TestReplayTokenFilter(t *testing.T) {
	t.Run("normal_text_zero_delay_passthrough", func(t *testing.T) {
		var chunks []string
		f := &replayTokenFilter{forward: func(d string) { chunks = append(chunks, d) }}
		f.Push("今天")
		if len(chunks) != 1 || chunks[0] != "今天" {
			t.Fatalf("expected immediate passthrough for non-[ first chunk, got %v", chunks)
		}
		f.Push("天气不错。")
		f.Finish("今天天气不错。")
		if strings.Join(chunks, "") != "今天天气不错。" {
			t.Fatalf("unexpected output: %v", chunks)
		}
	})

	t.Run("bracket_normal_text_flushes_when_diverged", func(t *testing.T) {
		var chunks []string
		f := &replayTokenFilter{forward: func(d string) { chunks = append(chunks, d) }}
		f.Push("[")
		if len(chunks) != 0 {
			t.Fatalf("expected '[' to buffer briefly while probing, got %v", chunks)
		}
		f.Push("1] 第一点")
		if strings.Join(chunks, "") != "[1] 第一点" {
			t.Fatalf("expected immediate flush once diverged, got %v", chunks)
		}
		f.Push("，第二点")
		f.Finish("[1] 第一点，第二点")
		if strings.Join(chunks, "") != "[1] 第一点，第二点" {
			t.Fatalf("unexpected output: %v", chunks)
		}
	})

	t.Run("replay_token_suppressed_across_chunks", func(t *testing.T) {
		var chunks []string
		f := &replayTokenFilter{forward: func(d string) { chunks = append(chunks, d) }}
		f.Push("\n")
		f.Push("[[")
		f.Push("RETRANSCRIBE_")
		f.Push("FULL_AUDIO]]")
		f.Push("\n")
		f.Finish("\n" + domain.FullASRReplayToken + "\n")
		if len(chunks) != 0 {
			t.Fatalf("replay token leaked to onDelta: %v", chunks)
		}
	})

	t.Run("partial_brackets_flush_on_finish", func(t *testing.T) {
		var chunks []string
		f := &replayTokenFilter{forward: func(d string) { chunks = append(chunks, d) }}
		f.Push("[[")
		f.Finish("[[")
		if strings.Join(chunks, "") != "[[" {
			t.Fatalf("expected partial non-token to flush on finish, got %v", chunks)
		}
	})
}

func TestIncrementalFinishHighQualityStreamZeroReplay(t *testing.T) {
	format := domain.AudioFormat{SampleRate: 16000, Channels: 1}
	samples := make([]float32, 1600)
	for i := range samples {
		samples[i] = 0.05
	}
	stopBuf := domain.AudioBuffer{Format: format, Samples: samples, Duration: 100 * time.Millisecond}
	audioRec := &fakeAudio{stopBuf: stopBuf}

	var batchCalls, finishCalls, finishIncCalls atomic.Int32
	engine := &fakeStreamEngine{
		fakeSTTEngine: &fakeSTTEngine{
			id: domain.STTSGLangOmni,
			fn: func(context.Context, domain.AudioBuffer, domain.TranscribeOptions) (domain.Transcription, error) {
				batchCalls.Add(1)
				return domain.Transcription{Text: "unexpected batch"}, nil
			},
		},
		start: func(context.Context, domain.TranscribeOptions, func(domain.PartialTranscript)) (domain.StreamingSTTSession, error) {
			return &fakeIncrementalStreamSession{
				fakeStreamSession: fakeStreamSession{
					push:   func(domain.AudioChunk) error { return nil },
					cancel: func() {},
					finish: func(context.Context) (domain.Transcription, error) {
						finishCalls.Add(1)
						return domain.Transcription{Text: "conservative finish"}, nil
					},
				},
				finishInc: func(context.Context) (domain.Transcription, bool, error) {
					finishIncCalls.Add(1)
					return domain.Transcription{Text: "今天下午三点我们一起讨论一下新架构方案", Language: "zh"}, true, nil
				},
			}, nil
		},
	}

	releaseSecond := make(chan struct{})
	var reqMu sync.Mutex
	var gotReqs []domain.PolishRequest
	llmStub := &capturingStreamingLLM{
		polishStream: func(_ context.Context, _ domain.LLMConfig, req domain.PolishRequest, onDelta func(string)) (string, error) {
			reqMu.Lock()
			gotReqs = append(gotReqs, req)
			reqMu.Unlock()
			onDelta("今天下午三点，")
			<-releaseSecond
			onDelta("我们一起讨论新架构方案。")
			return "今天下午三点，我们一起讨论新架构方案。", nil
		},
	}

	native := &fakeNative{}
	ctrl, sub := dictationFixture(t, Deps{Audio: audioRec, Native: native, LLM: llmStub}, engine, func(s *domain.Settings) {
		s.STT = domain.STTConfig{Provider: domain.STTSGLangOmni, Model: "Qwen3-ASR"}
		s.AutoPolish = true
		s.LiveStreaming = true
		s.DisablePolishFastPath = true
		s.LLM = domain.LLMConfig{Provider: "openai", BaseURL: "http://localhost/v1", Model: "gpt-4o-mini"}
	})

	ctx := t.Context()
	if err := ctrl.StartRecording(ctx, domain.HotkeyPTT); err != nil {
		t.Fatal(err)
	}
	waitForSnapshot(t, sub, func(s domain.AppSnapshot) bool {
		return s.Capsule.Phase == domain.CapsuleListening && s.Capsule.Stage == domain.StageNone
	})
	audioRec.samplesCh <- domain.AudioChunk{Format: format, Samples: samples}
	if err := ctrl.StopRecording(ctx); err != nil {
		t.Fatal(err)
	}

	// Verify first delta streams into capsule with ZERO blocking while second delta is still gated.
	firstDelta := waitForSnapshot(t, sub, func(s domain.AppSnapshot) bool {
		return s.Capsule.Phase == domain.CapsulePolishing && s.Capsule.PolishedText == "今天下午三点，"
	}).Capsule
	if firstDelta.Stage != domain.StageAIStreaming {
		t.Fatalf("expected StageAIStreaming on first delta, got %+v", firstDelta)
	}

	close(releaseSecond)
	awaitPhase(t, sub, domain.CapsuleSuccess)

	if batchCalls.Load() != 0 || finishCalls.Load() != 0 || finishIncCalls.Load() != 1 {
		t.Fatalf("unexpected STT calls: batch=%d finish=%d finishInc=%d", batchCalls.Load(), finishCalls.Load(), finishIncCalls.Load())
	}
	reqMu.Lock()
	defer reqMu.Unlock()
	if len(gotReqs) != 1 || !gotReqs[0].CanRequestFullASR {
		t.Fatalf("expected 1 polish request with CanRequestFullASR=true, got %+v", gotReqs)
	}
	native.mu.Lock()
	defer native.mu.Unlock()
	if len(native.injections) != 1 || native.injections[0].Text != "今天下午三点，我们一起讨论新架构方案。" {
		t.Fatalf("unexpected injection: %+v", native.injections)
	}
}

func TestPolishModelRequestsFullAudioReplay(t *testing.T) {
	runCase := func(t *testing.T, name string, pass2ReturnsToken bool, replayErr error) {
		t.Helper()
		t.Run(name, func(t *testing.T) {
			format := domain.AudioFormat{SampleRate: 16000, Channels: 1}
			samples := make([]float32, 3200)
			for i := range samples {
				samples[i] = 0.08
			}
			stopBuf := domain.AudioBuffer{Format: format, Samples: samples, Duration: 200 * time.Millisecond}
			audioRec := &fakeAudio{stopBuf: stopBuf}

			var batchCalls atomic.Int32
			batchStarted := make(chan struct{}, 2)
			batchRelease := make(chan struct{})
			engine := &fakeStreamEngine{
				fakeSTTEngine: &fakeSTTEngine{
					id: domain.STTSGLangOmni,
					fn: func(_ context.Context, gotBuf domain.AudioBuffer, _ domain.TranscribeOptions) (domain.Transcription, error) {
						batchCalls.Add(1)
						if len(gotBuf.Samples) != len(stopBuf.Samples) {
							t.Errorf("replay received %d samples, want %d", len(gotBuf.Samples), len(stopBuf.Samples))
						}
						batchStarted <- struct{}{}
						<-batchRelease
						if replayErr != nil {
							return domain.Transcription{}, replayErr
						}
						return domain.Transcription{Text: "帮我检查一下 WebRTC 的增量流式重放机制", Language: "zh"}, nil
					},
				},
				start: func(context.Context, domain.TranscribeOptions, func(domain.PartialTranscript)) (domain.StreamingSTTSession, error) {
					return &fakeIncrementalStreamSession{
						fakeStreamSession: fakeStreamSession{
							push:   func(domain.AudioChunk) error { return nil },
							cancel: func() {},
							finish: func(context.Context) (domain.Transcription, error) {
								t.Error("unexpected conservative Finish call")
								return domain.Transcription{}, nil
							},
						},
						finishInc: func(context.Context) (domain.Transcription, bool, error) {
							return domain.Transcription{Text: "帮我建查以夏喂伯阿踢西的增两流式", Language: "zh"}, true, nil
						},
					}, nil
				},
			}

			var reqMu sync.Mutex
			var gotReqs []domain.PolishRequest
			llmStub := &capturingStreamingLLM{
				polishStream: func(_ context.Context, _ domain.LLMConfig, req domain.PolishRequest, onDelta func(string)) (string, error) {
					reqMu.Lock()
					pass := len(gotReqs) + 1
					gotReqs = append(gotReqs, req)
					reqMu.Unlock()
					if pass == 1 {
						// Stream replay token in chunks to test prefix probe suppression.
						onDelta("[[")
						onDelta("RETRANSCRIBE_")
						onDelta("FULL_AUDIO]]")
						return domain.FullASRReplayToken, nil
					}
					if pass2ReturnsToken {
						onDelta(domain.FullASRReplayToken)
						return domain.FullASRReplayToken, nil
					}
					if replayErr != nil {
						onDelta("帮我检查一下增量流式方案。")
						return "帮我检查一下增量流式方案。", nil
					}
					onDelta("帮我检查一下 WebRTC 的增量流式重放机制。")
					return "帮我检查一下 WebRTC 的增量流式重放机制。", nil
				},
			}

			native := &fakeNative{}
			ctrl, sub := dictationFixture(t, Deps{Audio: audioRec, Native: native, LLM: llmStub}, engine, func(s *domain.Settings) {
				s.STT = domain.STTConfig{Provider: domain.STTSGLangOmni, Model: "Qwen3-ASR"}
				s.AutoPolish = true
				s.LiveStreaming = true
				s.DisablePolishFastPath = true
				s.LLM = domain.LLMConfig{Provider: "openai", BaseURL: "http://localhost/v1", Model: "gpt-4o-mini"}
			})

			// Watch every snapshot to guarantee FullASRReplayToken never leaks to UI.
			var leakMu sync.Mutex
			var leaked string
			watchDone := make(chan struct{})
			filteredSub := make(chan domain.AppSnapshot, 128)
			go func() {
				defer close(watchDone)
				for snap := range sub {
					for _, field := range []string{snap.Capsule.PartialText, snap.Capsule.PolishedText, snap.Capsule.ResultText} {
						if strings.Contains(field, domain.FullASRReplayToken) {
							leakMu.Lock()
							leaked = field
							leakMu.Unlock()
						}
					}
					select {
					case filteredSub <- snap:
					default:
					}
				}
			}()

			ctx := t.Context()
			if err := ctrl.StartRecording(ctx, domain.HotkeyPTT); err != nil {
				t.Fatal(err)
			}
			waitForSnapshot(t, filteredSub, func(s domain.AppSnapshot) bool {
				return s.Capsule.Phase == domain.CapsuleListening && s.Capsule.Stage == domain.StageNone
			})
			audioRec.samplesCh <- domain.AudioChunk{Format: format, Samples: samples}
			if err := ctrl.StopRecording(ctx); err != nil {
				t.Fatal(err)
			}

			// Wait for full-audio replay Transcribe(buf) and verify StageSTTFallback + cleared PartialText.
			awaitValue(t, batchStarted)
			fb := waitForSnapshot(t, filteredSub, func(s domain.AppSnapshot) bool {
				return s.Capsule.Phase == domain.CapsuleTranscribing && s.Capsule.Stage == domain.StageSTTFallback
			}).Capsule
			if fb.StageDetail != "Omni" || fb.PartialText != "" || fb.PolishedText != "" {
				t.Fatalf("unexpected StageSTTFallback capsule state: %+v", fb)
			}
			close(batchRelease)

			awaitPhase(t, filteredSub, domain.CapsuleSuccess)

			if batchCalls.Load() != 1 {
				t.Fatalf("expected exactly 1 full-audio Transcribe call, got %d", batchCalls.Load())
			}

			reqMu.Lock()
			reqs := append([]domain.PolishRequest(nil), gotReqs...)
			reqMu.Unlock()
			if len(reqs) != 2 {
				t.Fatalf("expected 2 polish passes, got %d", len(reqs))
			}
			if !reqs[0].CanRequestFullASR || reqs[1].CanRequestFullASR {
				t.Fatalf("expected pass1 CanRequestFullASR=true, pass2=false; got %v, %v", reqs[0].CanRequestFullASR, reqs[1].CanRequestFullASR)
			}
			if reqs[0].PromptCacheKey != reqs[1].PromptCacheKey {
				t.Fatalf("PromptCacheKey rotated between pass1 and pass2: %s vs %s", reqs[0].PromptCacheKey, reqs[1].PromptCacheKey)
			}

			native.mu.Lock()
			injs := append([]domain.InjectionRequest(nil), native.injections...)
			native.mu.Unlock()
			if len(injs) != 1 {
				t.Fatalf("expected 1 injection, got %+v", injs)
			}
			if strings.Contains(injs[0].Text, domain.FullASRReplayToken) {
				t.Fatalf("replay token leaked to injected text: %q", injs[0].Text)
			}

			switch {
			case pass2ReturnsToken:
				if injs[0].Text != "帮我检查一下 WebRTC 的增量流式重放机制" {
					t.Fatalf("double-token retry should safely fall back to re-transcribed rawText, got %q", injs[0].Text)
				}
				assertDictationHistory(t, ctrl, "帮我检查一下 WebRTC 的增量流式重放机制", "帮我检查一下 WebRTC 的增量流式重放机制", "")
			case replayErr != nil:
				if injs[0].Text != "帮我检查一下增量流式方案。" {
					t.Fatalf("failed replay should degrade to original rawText polish, got %q", injs[0].Text)
				}
				assertDictationHistory(t, ctrl, "帮我建查以夏喂伯阿踢西的增两流式", "帮我检查一下增量流式方案。", "openai")
			default:
				if injs[0].Text != "帮我检查一下 WebRTC 的增量流式重放机制。" {
					t.Fatalf("unexpected final polished text: %q", injs[0].Text)
				}
				assertDictationHistory(t, ctrl, "帮我检查一下 WebRTC 的增量流式重放机制", "帮我检查一下 WebRTC 的增量流式重放机制。", "openai")
			}

			leakMu.Lock()
			gotLeak := leaked
			leakMu.Unlock()
			if gotLeak != "" {
				t.Fatalf("replay token leaked to capsule snapshot: %q", gotLeak)
			}
		})
	}

	runCase(t, "happy_path_replay_and_repolish", false, nil)
	runCase(t, "double_token_hard_cap", true, nil)
	runCase(t, "replay_transcribe_failure_degrades_safely", false, errors.New("omlx busy"))
}

func TestAutoPolishDisabledUsesConservativeFinish(t *testing.T) {
	format := domain.AudioFormat{SampleRate: 16000, Channels: 1}
	samples := make([]float32, 1600)
	stopBuf := domain.AudioBuffer{Format: format, Samples: samples, Duration: 100 * time.Millisecond}
	audioRec := &fakeAudio{stopBuf: stopBuf}

	var finishCalls, finishIncCalls atomic.Int32
	engine := &fakeStreamEngine{
		fakeSTTEngine: &fakeSTTEngine{
			id: domain.STTSGLangOmni,
			fn: func(context.Context, domain.AudioBuffer, domain.TranscribeOptions) (domain.Transcription, error) {
				t.Error("unexpected batch Transcribe")
				return domain.Transcription{}, nil
			},
		},
		start: func(context.Context, domain.TranscribeOptions, func(domain.PartialTranscript)) (domain.StreamingSTTSession, error) {
			return &fakeIncrementalStreamSession{
				fakeStreamSession: fakeStreamSession{
					push:   func(domain.AudioChunk) error { return nil },
					cancel: func() {},
					finish: func(context.Context) (domain.Transcription, error) {
						finishCalls.Add(1)
						return domain.Transcription{Text: "关闭自动润色时的保守完整结果", Language: "zh"}, nil
					},
				},
				finishInc: func(context.Context) (domain.Transcription, bool, error) {
					finishIncCalls.Add(1)
					return domain.Transcription{Text: "should not call incremental"}, true, nil
				},
			}, nil
		},
	}

	native := &fakeNative{}
	ctrl, sub := dictationFixture(t, Deps{Audio: audioRec, Native: native}, engine, func(s *domain.Settings) {
		s.STT = domain.STTConfig{Provider: domain.STTSGLangOmni, Model: "Qwen3-ASR"}
		s.AutoPolish = false
		s.LiveStreaming = true
	})

	ctx := t.Context()
	if err := ctrl.StartRecording(ctx, domain.HotkeyPTT); err != nil {
		t.Fatal(err)
	}
	waitForSnapshot(t, sub, func(s domain.AppSnapshot) bool {
		return s.Capsule.Phase == domain.CapsuleListening && s.Capsule.Stage == domain.StageNone
	})
	audioRec.samplesCh <- domain.AudioChunk{Format: format, Samples: samples}
	if err := ctrl.StopRecording(ctx); err != nil {
		t.Fatal(err)
	}
	awaitPhase(t, sub, domain.CapsuleSuccess)

	if finishCalls.Load() != 1 || finishIncCalls.Load() != 0 {
		t.Fatalf("AutoPolish=false must use Finish(replay=true): finish=%d finishInc=%d", finishCalls.Load(), finishIncCalls.Load())
	}
	native.mu.Lock()
	defer native.mu.Unlock()
	if len(native.injections) != 1 || native.injections[0].Text != "关闭自动润色时的保守完整结果" {
		t.Fatalf("unexpected injection: %+v", native.injections)
	}
}

func TestLiveCanvasDirectPolishSupportsFullASRReplay(t *testing.T) {
	format := domain.AudioFormat{SampleRate: 16000, Channels: 1}
	samples := make([]float32, 1600)
	stopBuf := domain.AudioBuffer{Format: format, Samples: samples, Duration: 100 * time.Millisecond}
	audioRec := &fakeAudio{stopBuf: stopBuf}

	var batchCalls atomic.Int32
	var emitPartialMu sync.Mutex
	var emitPartial func(domain.PartialTranscript)
	engine := &fakeStreamEngine{
		fakeSTTEngine: &fakeSTTEngine{
			id: domain.STTSGLangOmni,
			fn: func(context.Context, domain.AudioBuffer, domain.TranscribeOptions) (domain.Transcription, error) {
				batchCalls.Add(1)
				return domain.Transcription{Text: "请把画布直接润色路径也接入整段重识别机制", Language: "zh"}, nil
			},
		},
		start: func(_ context.Context, _ domain.TranscribeOptions, cb func(domain.PartialTranscript)) (domain.StreamingSTTSession, error) {
			emitPartialMu.Lock()
			emitPartial = cb
			emitPartialMu.Unlock()
			return &fakeIncrementalStreamSession{
				fakeStreamSession: fakeStreamSession{
					push:   func(domain.AudioChunk) error { return nil },
					cancel: func() {},
					finish: func(context.Context) (domain.Transcription, error) {
						t.Error("unexpected conservative Finish")
						return domain.Transcription{}, nil
					},
				},
				finishInc: func(context.Context) (domain.Transcription, bool, error) {
					return domain.Transcription{Text: "请把化布直节润色路经也接入", Language: "zh"}, true, nil
				},
			}, nil
		},
	}

	var reqMu sync.Mutex
	var gotReqs []domain.PolishRequest
	llmStub := &capturingStreamingLLM{
		polishStream: func(_ context.Context, _ domain.LLMConfig, req domain.PolishRequest, onDelta func(string)) (string, error) {
			reqMu.Lock()
			pass := len(gotReqs) + 1
			gotReqs = append(gotReqs, req)
			reqMu.Unlock()
			if pass == 1 {
				onDelta(domain.FullASRReplayToken)
				return domain.FullASRReplayToken, nil
			}
			out := "请把画布直接润色路径也接入整段重识别机制。"
			onDelta(out)
			return out, nil
		},
	}

	canvasSession := &fakeCanvasDriverSession{
		name: "openai",
		runTurn: func(ctx context.Context, _ canvas.DeltaTurn, _ canvas.ToolCallHandler) (canvas.TurnMeta, error) {
			return canvas.TurnMeta{Driver: "openai"}, nil
		},
	}
	factory := func(context.Context, canvas.SessionInit) (canvas.DriverSession, error) {
		return canvasSession, nil
	}

	native := &fakeNative{}
	ctrl, sub := dictationFixture(t, Deps{
		Audio:               audioRec,
		Native:              native,
		LLM:                 llmStub,
		CanvasDriverFactory: factory,
	}, engine, func(s *domain.Settings) {
		s.STT = domain.STTConfig{Provider: domain.STTSGLangOmni, Model: "Qwen3-ASR"}
		s.AutoPolish = true
		s.LiveStreaming = true
		s.DisablePolishFastPath = true
		s.LLM = domain.LLMConfig{Provider: "openai", BaseURL: "http://localhost/v1", Model: "gpt-4o-mini"}
	})

	ctx := t.Context()
	if err := ctrl.StartRecording(ctx, domain.HotkeyPTT); err != nil {
		t.Fatal(err)
	}
	waitForSnapshot(t, sub, func(s domain.AppSnapshot) bool {
		return s.Capsule.Phase == domain.CapsuleListening && s.Capsule.Stage == domain.StageNone
	})
	emitPartialMu.Lock()
	cb := emitPartial
	emitPartialMu.Unlock()
	if cb != nil {
		cb(domain.PartialTranscript{Text: "请把化布直节润色"})
	}
	audioRec.samplesCh <- domain.AudioChunk{Format: format, Samples: samples}
	if err := ctrl.StopRecording(ctx); err != nil {
		t.Fatal(err)
	}
	awaitPhase(t, sub, domain.CapsuleSuccess)

	if batchCalls.Load() != 1 {
		t.Fatalf("expected 1 replay Transcribe call on direct_polish path, got %d", batchCalls.Load())
	}
	reqMu.Lock()
	defer reqMu.Unlock()
	if len(gotReqs) != 2 || !gotReqs[0].CanRequestFullASR || gotReqs[1].CanRequestFullASR {
		t.Fatalf("unexpected direct_polish requests: %+v", gotReqs)
	}
	native.mu.Lock()
	defer native.mu.Unlock()
	if len(native.injections) != 1 || native.injections[0].Text != "请把画布直接润色路径也接入整段重识别机制。" {
		t.Fatalf("unexpected injection: %+v", native.injections)
	}
}

func TestLiveCanvasActiveAgentFullASRReplayUnified(t *testing.T) {
	t.Run("active_canvas_agent_requests_one_full_asr_replay_and_finalizes_on_same_session", func(t *testing.T) {
		format := domain.AudioFormat{SampleRate: 16000, Channels: 1}
		samples := make([]float32, 1600)
		stopBuf := domain.AudioBuffer{Format: format, Samples: samples, Duration: 100 * time.Millisecond}
		audioRec := &fakeAudio{stopBuf: stopBuf}

		var batchCalls atomic.Int32
		var emitPartialMu sync.Mutex
		var emitPartial func(domain.PartialTranscript)
		engine := &fakeStreamEngine{
			fakeSTTEngine: &fakeSTTEngine{
				id: domain.STTSGLangOmni,
				fn: func(context.Context, domain.AudioBuffer, domain.TranscribeOptions) (domain.Transcription, error) {
					batchCalls.Add(1)
					return domain.Transcription{Text: "请把活跃会话的收尾与全音频重放统一交给同一个画布智能体", Language: "zh"}, nil
				},
			},
			start: func(_ context.Context, _ domain.TranscribeOptions, cb func(domain.PartialTranscript)) (domain.StreamingSTTSession, error) {
				emitPartialMu.Lock()
				emitPartial = cb
				emitPartialMu.Unlock()
				return &fakeIncrementalStreamSession{
					fakeStreamSession: fakeStreamSession{
						push:   func(domain.AudioChunk) error { return nil },
						cancel: func() {},
						finish: func(context.Context) (domain.Transcription, error) {
							t.Error("unexpected conservative Finish")
							return domain.Transcription{}, nil
						},
					},
					finishInc: func(context.Context) (domain.Transcription, bool, error) {
						return domain.Transcription{Text: "请把活越会花的收尾与全阴频重放统衣交给", Language: "zh"}, true, nil
					},
				}, nil
			},
		}

		var polishCalls atomic.Int32
		llmStub := &capturingStreamingLLM{
			polishStream: func(_ context.Context, _ domain.LLMConfig, req domain.PolishRequest, _ func(string)) (string, error) {
				polishCalls.Add(1)
				return "SHOULD_NOT_CALL_STANDALONE_POLISH:" + req.Text, nil
			},
		}

		var factoryCalls atomic.Int32
		var finalTurnMu sync.Mutex
		var finalAllows []bool
		var finalTexts []string
		factory := func(context.Context, canvas.SessionInit) (canvas.DriverSession, error) {
			factoryCalls.Add(1)
			return &fakeCanvasDriverSession{
				name: "codex",
				runTurn: func(ctx context.Context, turn canvas.DeltaTurn, tool canvas.ToolCallHandler) (canvas.TurnMeta, error) {
					if !turn.Final {
						return canvas.TurnMeta{Driver: "codex"}, nil
					}
					var segText strings.Builder
					for _, seg := range turn.Segments {
						segText.WriteString(seg.RawText)
					}
					finalTurnMu.Lock()
					finalAllows = append(finalAllows, turn.AllowFullASRReplay)
					finalTexts = append(finalTexts, segText.String())
					finalTurnMu.Unlock()

					if turn.AllowFullASRReplay {
						resp, ok := tool(ctx, "subtitle_patch", json.RawMessage(`{"ops":[],"request_full_asr":true}`))
						if !ok {
							t.Errorf("request_full_asr tool call failed: %s", string(resp))
						}
						return canvas.TurnMeta{Driver: "codex", RequestFullASR: true}, nil
					}
					finalOut := "请把活跃会话的收尾与全音频重放统一交给同一个画布智能体。"
					args, _ := json.Marshal(map[string]any{"ops": []canvas.PatchOp{{
						SegID:       turn.Segments[0].ID,
						Op:          "replace",
						DisplayText: &finalOut,
						Kind:        "polish",
					}}})
					tool(ctx, "subtitle_patch", args)
					return canvas.TurnMeta{Driver: "codex"}, nil
				},
			}, nil
		}

		native := &fakeNative{}
		ctrl, sub := dictationFixture(t, Deps{
			Audio:               audioRec,
			Native:              native,
			LLM:                 llmStub,
			CanvasDriverFactory: factory,
		}, engine, func(s *domain.Settings) {
			s.STT = domain.STTConfig{Provider: domain.STTSGLangOmni, Model: "Qwen3-ASR"}
			s.AutoPolish = true
			s.LiveStreaming = true
			s.DisablePolishFastPath = true
			s.LLM = domain.LLMConfig{Provider: "openai", BaseURL: "http://localhost/v1", Model: "gpt-4o-mini"}
		})

		ctx := t.Context()
		if err := ctrl.StartRecording(ctx, domain.HotkeyPTT); err != nil {
			t.Fatal(err)
		}
		waitForSnapshot(t, sub, func(s domain.AppSnapshot) bool {
			return s.Capsule.Phase == domain.CapsuleListening && s.Capsule.Stage == domain.StageNone
		})
		emitPartialMu.Lock()
		cb := emitPartial
		emitPartialMu.Unlock()
		if cb != nil {
			cb(domain.PartialTranscript{Text: "请把活越会花的收尾"})
		}
		audioRec.samplesCh <- domain.AudioChunk{Format: format, Samples: samples}
		if err := ctrl.StopRecording(ctx); err != nil {
			t.Fatal(err)
		}
		awaitPhase(t, sub, domain.CapsuleSuccess)

		if factoryCalls.Load() != 1 {
			t.Fatalf("expected SAME hot Canvas agent session (1 factory call), got %d", factoryCalls.Load())
		}
		if batchCalls.Load() != 1 {
			t.Fatalf("expected exactly 1 full-audio Transcribe replay, got %d", batchCalls.Load())
		}
		if polishCalls.Load() != 0 {
			t.Fatalf("expected 0 standalone LLM.Polish calls, got %d", polishCalls.Load())
		}
		finalTurnMu.Lock()
		defer finalTurnMu.Unlock()
		if len(finalAllows) != 2 || !finalAllows[0] || finalAllows[1] {
			t.Fatalf("expected AllowFullASRReplay [true, false], got %v", finalAllows)
		}
		if !strings.Contains(finalTexts[1], "活跃会话") {
			t.Fatalf("expected pass 2 to receive clean full-audio transcript, got %q", finalTexts[1])
		}
		native.mu.Lock()
		defer native.mu.Unlock()
		if len(native.injections) != 1 || native.injections[0].Text != "请把活跃会话的收尾与全音频重放统一交给同一个画布智能体。" {
			t.Fatalf("unexpected injection: %+v", native.injections)
		}
	})

	t.Run("active_canvas_agent_accepts_good_incremental_asr_with_zero_replays", func(t *testing.T) {
		format := domain.AudioFormat{SampleRate: 16000, Channels: 1}
		samples := make([]float32, 1600)
		stopBuf := domain.AudioBuffer{Format: format, Samples: samples, Duration: 100 * time.Millisecond}
		audioRec := &fakeAudio{stopBuf: stopBuf}

		var batchCalls atomic.Int32
		engine := &fakeStreamEngine{
			fakeSTTEngine: &fakeSTTEngine{
				id: domain.STTSGLangOmni,
				fn: func(context.Context, domain.AudioBuffer, domain.TranscribeOptions) (domain.Transcription, error) {
					batchCalls.Add(1)
					return domain.Transcription{Text: "SHOULD_NOT_RETRANSCRIBE", Language: "zh"}, nil
				},
			},
			start: func(context.Context, domain.TranscribeOptions, func(domain.PartialTranscript)) (domain.StreamingSTTSession, error) {
				return &fakeIncrementalStreamSession{
					fakeStreamSession: fakeStreamSession{
						push:   func(domain.AudioChunk) error { return nil },
						cancel: func() {},
					},
					finishInc: func(context.Context) (domain.Transcription, bool, error) {
						return domain.Transcription{Text: "流式识别已经很准确了直接原位微调收尾上屏", Language: "zh"}, true, nil
					},
				}, nil
			},
		}

		var polishCalls atomic.Int32
		llmStub := &capturingStreamingLLM{
			polishStream: func(_ context.Context, _ domain.LLMConfig, req domain.PolishRequest, _ func(string)) (string, error) {
				polishCalls.Add(1)
				return req.Text, nil
			},
		}

		var factoryCalls atomic.Int32
		factory := func(context.Context, canvas.SessionInit) (canvas.DriverSession, error) {
			factoryCalls.Add(1)
			return &fakeCanvasDriverSession{
				name: "codex",
				runTurn: func(ctx context.Context, turn canvas.DeltaTurn, tool canvas.ToolCallHandler) (canvas.TurnMeta, error) {
					if !turn.Final {
						return canvas.TurnMeta{Driver: "codex"}, nil
					}
					if !turn.AllowFullASRReplay {
						t.Errorf("expected AllowFullASRReplay=true on incremental final turn")
					}
					polished := "流式识别已经很准确了，直接原位微调收尾上屏。"
					args, _ := json.Marshal(map[string]any{"ops": []canvas.PatchOp{{
						SegID:       turn.Segments[0].ID,
						Op:          "replace",
						DisplayText: &polished,
						Kind:        "polish",
					}}})
					tool(ctx, "subtitle_patch", args)
					return canvas.TurnMeta{Driver: "codex"}, nil
				},
			}, nil
		}

		native := &fakeNative{}
		ctrl, sub := dictationFixture(t, Deps{
			Audio:               audioRec,
			Native:              native,
			LLM:                 llmStub,
			CanvasDriverFactory: factory,
		}, engine, func(s *domain.Settings) {
			s.STT = domain.STTConfig{Provider: domain.STTSGLangOmni, Model: "Qwen3-ASR"}
			s.AutoPolish = true
			s.LiveStreaming = true
			s.DisablePolishFastPath = true
			s.LLM = domain.LLMConfig{Provider: "openai", BaseURL: "http://localhost/v1", Model: "gpt-4o-mini"}
		})

		ctx := t.Context()
		if err := ctrl.StartRecording(ctx, domain.HotkeyPTT); err != nil {
			t.Fatal(err)
		}
		waitForSnapshot(t, sub, func(s domain.AppSnapshot) bool {
			return s.Capsule.Phase == domain.CapsuleListening && s.Capsule.Stage == domain.StageNone
		})
		audioRec.samplesCh <- domain.AudioChunk{Format: format, Samples: samples}
		if err := ctrl.StopRecording(ctx); err != nil {
			t.Fatal(err)
		}
		awaitPhase(t, sub, domain.CapsuleSuccess)

		if factoryCalls.Load() != 1 || batchCalls.Load() != 0 || polishCalls.Load() != 0 {
			t.Fatalf("expected 1 session, 0 replays, 0 standalone polish; got factory=%d batch=%d polish=%d",
				factoryCalls.Load(), batchCalls.Load(), polishCalls.Load())
		}
		native.mu.Lock()
		defer native.mu.Unlock()
		if len(native.injections) != 1 || native.injections[0].Text != "流式识别已经很准确了，直接原位微调收尾上屏。" {
			t.Fatalf("unexpected injection: %+v", native.injections)
		}
	})

	t.Run("zero_latency_commit_with_incremental_finish_commits_in_0ms_zero_replay", func(t *testing.T) {
		format := domain.AudioFormat{SampleRate: 16000, Channels: 1}
		samples := make([]float32, 1600)
		stopBuf := domain.AudioBuffer{Format: format, Samples: samples, Duration: 100 * time.Millisecond}
		audioRec := &fakeAudio{stopBuf: stopBuf}

		var batchCalls atomic.Int32
		var emitPartialMu sync.Mutex
		var emitPartial func(domain.PartialTranscript)
		const rawSentence = "帮我检查一下 s d k 的初始化状态是否正常。"
		engine := &fakeStreamEngine{
			fakeSTTEngine: &fakeSTTEngine{
				id: domain.STTSGLangOmni,
				fn: func(context.Context, domain.AudioBuffer, domain.TranscribeOptions) (domain.Transcription, error) {
					batchCalls.Add(1)
					return domain.Transcription{Text: rawSentence, Language: "zh"}, nil
				},
			},
			start: func(_ context.Context, _ domain.TranscribeOptions, cb func(domain.PartialTranscript)) (domain.StreamingSTTSession, error) {
				emitPartialMu.Lock()
				emitPartial = cb
				emitPartialMu.Unlock()
				return &fakeIncrementalStreamSession{
					fakeStreamSession: fakeStreamSession{
						push:   func(domain.AudioChunk) error { return nil },
						cancel: func() {},
					},
					finishInc: func(context.Context) (domain.Transcription, bool, error) {
						return domain.Transcription{Text: rawSentence, Language: "zh"}, true, nil
					},
				}, nil
			},
		}

		liveDone := make(chan struct{}, 2)
		var finalTurns atomic.Int32
		var polishCalls atomic.Int32
		llmStub := &capturingStreamingLLM{
			polishStream: func(_ context.Context, _ domain.LLMConfig, req domain.PolishRequest, _ func(string)) (string, error) {
				polishCalls.Add(1)
				return req.Text, nil
			},
		}
		factory := func(context.Context, canvas.SessionInit) (canvas.DriverSession, error) {
			return &fakeCanvasDriverSession{
				name: "codex",
				runTurn: func(ctx context.Context, turn canvas.DeltaTurn, tool canvas.ToolCallHandler) (canvas.TurnMeta, error) {
					if turn.Final {
						finalTurns.Add(1)
					}
					clean := "帮我检查一下 SDK 的初始化状态是否正常。"
					args, _ := json.Marshal(map[string]any{"ops": []canvas.PatchOp{{
						SegID:       turn.Segments[0].ID,
						Op:          "replace",
						DisplayText: &clean,
						Kind:        "term_fix",
					}}})
					if _, ok := tool(ctx, "subtitle_patch", args); ok && !turn.Final {
						select {
						case liveDone <- struct{}{}:
						default:
						}
					}
					return canvas.TurnMeta{Driver: "codex"}, nil
				},
			}, nil
		}

		native := &fakeNative{activeApp: domain.ActiveAppContext{AppName: "Herdr"}}
		ctrl, sub := dictationFixture(t, Deps{
			Audio:               audioRec,
			Native:              native,
			LLM:                 llmStub,
			CanvasDriverFactory: factory,
			CanvasTickInterval:  10 * time.Millisecond,
			CanvasFeedConfig: canvas.FeedConfig{
				PunctTimeout:      20 * time.Millisecond,
				PauseTimeout:      30 * time.Millisecond,
				ShortPauseTimeout: 40 * time.Millisecond,
			},
		}, engine, func(s *domain.Settings) {
			s.STT = domain.STTConfig{Provider: domain.STTSGLangOmni, Model: "Qwen3-ASR"}
			s.AutoPolish = true
			s.LiveStreaming = true
			s.DisablePolishFastPath = false
			s.LLM = domain.LLMConfig{Provider: "openai", BaseURL: "http://localhost/v1", Model: "gpt-4o-mini"}
		})

		ctx := t.Context()
		if err := ctrl.StartRecording(ctx, domain.HotkeyPTT); err != nil {
			t.Fatal(err)
		}
		waitForSnapshot(t, sub, func(s domain.AppSnapshot) bool {
			return s.Capsule.Phase == domain.CapsuleListening && s.Capsule.Stage == domain.StageNone
		})
		emitPartialMu.Lock()
		cb := emitPartial
		emitPartialMu.Unlock()
		cb(domain.PartialTranscript{Text: rawSentence})
		awaitValue(t, liveDone)

		audioRec.samplesCh <- domain.AudioChunk{Format: format, Samples: samples}
		if err := ctrl.StopRecording(ctx); err != nil {
			t.Fatal(err)
		}
		awaitPhase(t, sub, domain.CapsuleSuccess)

		if finalTurns.Load() != 0 || batchCalls.Load() != 0 || polishCalls.Load() != 0 {
			t.Fatalf("expected 0ms commit with 0 final turns, 0 replays, 0 polish; got final=%d batch=%d polish=%d",
				finalTurns.Load(), batchCalls.Load(), polishCalls.Load())
		}
		native.mu.Lock()
		defer native.mu.Unlock()
		if len(native.injections) != 1 || native.injections[0].Text != "帮我检查一下 SDK 的初始化状态是否正常。" {
			t.Fatalf("unexpected injection: %+v", native.injections)
		}
	})
}
