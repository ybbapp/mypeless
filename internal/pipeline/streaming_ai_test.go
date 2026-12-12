package pipeline

import (
	"context"
	"testing"

	"github.com/ybbapp/mypeless/internal/domain"
)

const streamingRaw = "um the original words"

type streamingAIStub struct {
	domain.LLMClient
	list   func(context.Context, domain.LLMConfig) ([]string, error)
	stream func(context.Context, domain.LLMConfig, string, string, func(string)) (string, error)
}

func (stub *streamingAIStub) ListModels(ctx context.Context, config domain.LLMConfig) ([]string, error) {
	if stub.list == nil {
		return nil, nil
	}
	return stub.list(ctx, config)
}

func (stub *streamingAIStub) PolishStream(ctx context.Context, config domain.LLMConfig, req domain.PolishRequest, delta func(string)) (string, error) {
	return stub.stream(ctx, config, req.Text, "", delta)
}

func (stub *streamingAIStub) TranslateStream(ctx context.Context, config domain.LLMConfig, req domain.TranslateRequest, delta func(string)) (string, error) {
	return stub.stream(ctx, config, req.Text, req.TargetLanguage, delta)
}

func newStreamingAIFixture(t *testing.T, stub *streamingAIStub, config domain.LLMConfig) (*Controller, <-chan domain.AppSnapshot, *gatedInjector) {
	t.Helper()
	native := &gatedInjector{fakeNative: &fakeNative{}, requests: make(chan domain.InjectionRequest, 1), release: make(chan struct{})}
	engine := &fakeSTTEngine{id: domain.STTAppleSpeech, fn: func(context.Context, domain.AudioBuffer, domain.TranscribeOptions) (domain.Transcription, error) {
		return domain.Transcription{Text: streamingRaw, Language: "en"}, nil
	}}
	ctrl, sub := dictationFixture(t, Deps{Audio: &fakeAudio{}, Native: native, LLM: stub}, engine, func(settings *domain.Settings) {
		settings.AutoPolish = true
		settings.DisablePolishFastPath = true
		settings.TranslationLanguage = "zh"
		settings.LLM = config
	})
	return ctrl, sub, native
}

func TestDictationStreamingAI(t *testing.T) {
	for _, action := range []string{"polish", "translate", "skip", "cancel"} {
		t.Run(action, func(t *testing.T) {
			next, finish, interrupted := make(chan struct{}), make(chan struct{}), make(chan struct{})
			stub := &streamingAIStub{stream: func(ctx context.Context, config domain.LLMConfig, text, target string, delta func(string)) (string, error) {
				if config.Model != "manual" || text != streamingRaw || (action == "translate" && target != "zh") || (action != "translate" && target != "") {
					t.Errorf("unexpected AI request: model=%s text=%q target=%q", config.Model, text, target)
				}
				delta("First")
				select {
				case <-next:
				case <-ctx.Done():
					delta("stale")
					close(interrupted)
					return "stale", ctx.Err()
				}
				delta(" second")
				select {
				case <-finish:
					delta(" final")
					return "First second final", nil
				case <-ctx.Done():
					return "", ctx.Err()
				}
			}}
			ctrl, sub, native := newStreamingAIFixture(t, stub, domain.LLMConfig{BaseURL: "http://localhost/v1", Model: "manual", CachedModel: "fallback"})
			mode := domain.HotkeyPTT
			if action == "translate" {
				mode = domain.HotkeyTranslate
			}
			ctx := t.Context()
			if err := ctrl.StartRecording(ctx, mode); err != nil {
				t.Fatal(err)
			}
			listening := awaitPhase(t, sub, domain.CapsuleListening)
			if listening.AIModel != "manual" || listening.AIProvider != "localhost" || listening.STTModel != "Apple Speech" || listening.PolishedText != "" {
				t.Fatalf("listening metadata: %+v", listening)
			}
			if err := ctrl.StopRecording(ctx); err != nil {
				t.Fatal(err)
			}
			awaitAI := func(text string) domain.CapsuleState {
				return waitForSnapshot(t, sub, func(s domain.AppSnapshot) bool {
					return s.Capsule.Phase == domain.CapsulePolishing && s.Capsule.PolishedText == text
				}).Capsule
			}
			first := awaitAI("First")
			if first.PartialText != streamingRaw || first.CanSkipPolish != (mode == domain.HotkeyPTT) {
				t.Fatalf("first delta: %+v", first)
			}
			if action == "skip" || action == "cancel" {
				if action == "cancel" {
					if err := ctrl.CancelRecording(ctx); err != nil {
						t.Fatal(err)
					}
					awaitValue(t, interrupted)
					if capsule := awaitPhase(t, sub, domain.CapsuleCancelled); capsule.PolishedText != "" || len(native.requests) != 0 {
						t.Fatalf("cancel did not discard AI output: %+v", capsule)
					}
					return
				}
				if err := ctrl.SkipPolish(ctx); err != nil {
					t.Fatal(err)
				}
				awaitValue(t, interrupted)
				if req := awaitValue(t, native.requests); req.Text != streamingRaw {
					t.Fatalf("skip injected %q", req.Text)
				}
				if capsule := awaitPhase(t, sub, domain.CapsuleInjecting); capsule.PolishedText != "" || capsule.PartialText != streamingRaw {
					t.Fatalf("skip preview: %+v", capsule)
				}
			} else {
				close(next)
				if second := awaitAI("First second"); second.PartialText != streamingRaw {
					t.Fatalf("second delta replaced raw text: %+v", second)
				}
				close(finish)
				if req := awaitValue(t, native.requests); req.Text != "First second final" {
					t.Fatalf("injected text: %q", req.Text)
				}
				if capsule := awaitPhase(t, sub, domain.CapsuleInjecting); capsule.PolishedText != "First second final" || capsule.PartialText != streamingRaw {
					t.Fatalf("final preview: %+v", capsule)
				}
			}
			close(native.release)
			awaitPhase(t, sub, domain.CapsuleSuccess)
		})
	}
}

func TestDictationModelRefresh(t *testing.T) {
	for _, manual := range []string{"", "manual"} {
		t.Run("selected="+manual, func(t *testing.T) {
			const base = "http://localhost/v1"
			called, release := make(chan struct{}, 1), make(chan struct{})
			used := make(chan string, 1)
			stub := &streamingAIStub{
				list: func(ctx context.Context, config domain.LLMConfig) ([]string, error) {
					if config.BaseURL != base {
						return []string{"new-base-model", "second"}, nil
					}
					called <- struct{}{}
					select {
					case <-release:
						return []string{"first", "second"}, nil
					case <-ctx.Done():
						return nil, ctx.Err()
					}
				},
				stream: func(_ context.Context, config domain.LLMConfig, _, _ string, _ func(string)) (string, error) {
					used <- config.Model
					return "polished", nil
				},
			}
			ctrl, sub, native := newStreamingAIFixture(t, stub, domain.LLMConfig{BaseURL: base, Model: manual})
			ctx := t.Context()
			if err := ctrl.StartRecording(ctx, domain.HotkeyPTT); err != nil {
				t.Fatal(err)
			}
			awaitValue(t, called)
			stale := ctrl.Snapshot().Settings
			stale.TranslationLanguage = "fr"
			close(release)
			updated := waitForSnapshot(t, sub, func(s domain.AppSnapshot) bool { return s.Settings.LLM.CachedModel == "first" })
			want := manual
			if want == "" {
				want = "first"
			}
			if updated.Capsule.Phase != domain.CapsuleListening || updated.Capsule.AIModel != want || updated.Settings.LLM.Model != manual {
				t.Fatalf("refresh modified model selection: %+v / %+v", updated.Capsule, updated.Settings.LLM)
			}
			if err := ctrl.UpdateSettings(ctx, stale); err != nil {
				t.Fatal(err)
			}
			if saved, err := ctrl.deps.Store.LoadSettings(ctx); err != nil || saved.LLM.CachedModel != "first" || saved.TranslationLanguage != "fr" {
				t.Fatalf("refresh not persisted or edit lost: %+v, %v", saved, err)
			}
			if pending := ctrl.refreshModels(stale.LLM); pending != nil {
				t.Fatal("refreshed again within cooldown")
			}
			if err := ctrl.StopRecording(ctx); err != nil {
				t.Fatal(err)
			}
			if model := awaitValue(t, used); model != want {
				t.Fatalf("model = %q, want %q", model, want)
			}
			close(native.release)
			awaitPhase(t, sub, domain.CapsuleSuccess)

			next := ctrl.Snapshot().Settings
			next.LLM.BaseURL = "http://localhost:9000/v1"
			if _, err := ctrl.ListLLMModels(ctx, next.LLM); err != nil {
				t.Fatal(err)
			}
			if ctrl.Snapshot().Settings.LLM.CachedModel != "first" {
				t.Fatal("listing an unsaved endpoint replaced the cache")
			}
			if err := ctrl.UpdateSettings(ctx, next); err != nil {
				t.Fatal(err)
			}
			if ctrl.Snapshot().Settings.LLM.CachedModel != "" {
				t.Fatal("old cache survived a BaseURL change")
			}
			if _, err := ctrl.ListLLMModels(ctx, next.LLM); err != nil {
				t.Fatal(err)
			}
			if saved, err := ctrl.deps.Store.LoadSettings(ctx); err != nil || saved.LLM.CachedModel != "new-base-model" || saved.LLM.Model != manual {
				t.Fatalf("manual listing did not cache its first model: %+v, %v", saved.LLM, err)
			}
		})
	}
}

func TestDictationWaitsForFirstModelOnlyWhenNeeded(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	used := make(chan string, 1)
	stub := &streamingAIStub{
		list: func(ctx context.Context, _ domain.LLMConfig) ([]string, error) {
			close(started)
			select {
			case <-release:
				return []string{"first", "second"}, nil
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		},
		stream: func(_ context.Context, config domain.LLMConfig, _, _ string, _ func(string)) (string, error) {
			used <- config.Model
			return "translated", nil
		},
	}
	ctrl, sub, native := newStreamingAIFixture(t, stub, domain.LLMConfig{BaseURL: "http://localhost/v1"})
	ctx := t.Context()
	if err := ctrl.StartRecording(ctx, domain.HotkeyTranslate); err != nil {
		t.Fatal(err)
	}
	awaitValue(t, started)
	if capsule := awaitPhase(t, sub, domain.CapsuleListening); capsule.AIModel != "" {
		t.Fatalf("unexpected model before refresh: %+v", capsule)
	}
	if err := ctrl.StopRecording(ctx); err != nil {
		t.Fatal(err)
	}
	waitForSnapshot(t, sub, func(s domain.AppSnapshot) bool {
		return s.Capsule.Phase == domain.CapsuleTranscribing && s.Capsule.PartialText == streamingRaw
	})
	close(release)
	if model := awaitValue(t, used); model != "first" {
		t.Fatalf("used model %q", model)
	}
	close(native.release)
	if capsule := awaitPhase(t, sub, domain.CapsuleSuccess); capsule.AIModel != "first" {
		t.Fatalf("unexpected model after refresh: %+v", capsule)
	}
}
