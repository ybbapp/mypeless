package pipeline

import (
	"context"
	"testing"
	"time"

	"github.com/ybbapp/mypeless/internal/canvas"
	"github.com/ybbapp/mypeless/internal/codexrpc"
	"github.com/ybbapp/mypeless/internal/domain"
)

func TestCodexLLMConfiguredEndpointAndErrorMapping(t *testing.T) {
	codexCfg, ok := domain.LLMPreset(string(domain.LLMCodex))
	if !ok || !codexCfg.IsCodex() {
		t.Fatalf("LLMPreset(codex) = %+v, ok=%v", codexCfg, ok)
	}
	if ep := modelEndpoint(codexCfg); ep != [2]string{"codex:local", ""} {
		t.Fatalf("modelEndpoint(codex) = %v, want [codex:local ]", ep)
	}

	avail := false
	ctrl := NewController(Deps{
		CodexAvailable: func() bool { return avail },
	})
	if ctrl.llmConfigured(codexCfg) {
		t.Fatalf("expected llmConfigured false when CodexAvailable returns false")
	}
	avail = true
	if !ctrl.llmConfigured(codexCfg) {
		t.Fatalf("expected llmConfigured true when CodexAvailable returns true")
	}

	if got := mapLLMErrorKey(codexrpc.ErrCodexUnavailable); got != "capsule.errors.llm_codex_unavailable" {
		t.Fatalf("mapLLMErrorKey(unavailable) = %q", got)
	}
	if got := mapLLMErrorKey(codexrpc.ErrCodexIsolationFailed); got != "capsule.errors.llm_codex_isolation" {
		t.Fatalf("mapLLMErrorKey(isolation) = %q", got)
	}
	if got := mapPolishErrorKey(codexrpc.ErrCodexUnavailable); got != "history.polishReason.codexUnavailable" {
		t.Fatalf("mapPolishErrorKey(unavailable) = %q", got)
	}
	if got := mapPolishErrorKey(codexrpc.ErrCodexIsolationFailed); got != "history.polishReason.codexIsolation" {
		t.Fatalf("mapPolishErrorKey(isolation) = %q", got)
	}
}

func TestCodexResolveLLMAllowsEmptyModelAcrossDictation(t *testing.T) {
	var seenModel string
	client := &fakePolishClient{
		polish: func(_ context.Context, req domain.PolishRequest) (string, error) {
			return "CODEX:" + req.Text, nil
		},
	}
	wrapped := &codexModelCaptureLLM{
		fakePolishClient: client,
		onPolish: func(cfg domain.LLMConfig) {
			seenModel = cfg.Model
		},
	}
	engine := &fakeSTTEngine{
		id: domain.STTAppleSpeech,
		fn: func(context.Context, domain.AudioBuffer, domain.TranscribeOptions) (domain.Transcription, error) {
			return domain.Transcription{Text: "hello world this is a long enough sentence for polish"}, nil
		},
	}
	native := &fakeNative{}
	ctrl, sub := dictationFixture(t, Deps{
		Audio:          &fakeAudio{stopBuf: domain.AudioBuffer{Duration: time.Second}},
		Native:         native,
		LLM:            wrapped,
		CodexAvailable: func() bool { return true },
	}, engine, func(s *domain.Settings) {
		s.AutoPolish = true
		s.DisablePolishFastPath = true
		s.LLM = domain.LLMConfig{Provider: string(domain.LLMCodex)} // empty Model & BaseURL
	})

	if err := ctrl.StartRecording(t.Context(), domain.HotkeyPTT); err != nil {
		t.Fatal(err)
	}
	if err := ctrl.StopRecording(t.Context()); err != nil {
		t.Fatal(err)
	}
	awaitPhase(t, sub, domain.CapsuleSuccess)
	if seenModel != "codex" {
		t.Fatalf("expected codex placeholder model passed to LLM, got %q", seenModel)
	}
	if len(native.injections) != 1 || native.injections[0].Text != "CODEX:hello world this is a long enough sentence for polish" {
		t.Fatalf("unexpected injection: %+v", native.injections)
	}
}

type codexModelCaptureLLM struct {
	*fakePolishClient
	onPolish func(domain.LLMConfig)
}

func (c *codexModelCaptureLLM) Polish(ctx context.Context, cfg domain.LLMConfig, req domain.PolishRequest) (string, error) {
	if c.onPolish != nil {
		c.onPolish(cfg)
	}
	return c.fakePolishClient.Polish(ctx, cfg, req)
}

func (c *codexModelCaptureLLM) ListModels(context.Context, domain.LLMConfig) ([]string, error) {
	return nil, nil
}

func TestCanvasDriverProviderStrictlyFollowsLLMProvider(t *testing.T) {
	var seen []domain.LLMConfig
	ctrl := NewController(Deps{
		CanvasDriverProvider: func(llmCfg domain.LLMConfig) canvas.DriverFactory {
			seen = append(seen, llmCfg)
			return func(context.Context, canvas.SessionInit) (canvas.DriverSession, error) {
				return &fakeCanvasDriverSession{name: "stub"}, nil
			}
		},
	})

	// Deprecated LiveCanvasDriver is ignored; LLM.Provider alone selects the factory.
	sCodex := domain.Settings{
		LiveCanvasDriver: domain.CanvasDriverAPI,
		LLM:              domain.LLMConfig{Provider: string(domain.LLMCodex)},
	}
	if ctrl.canvasDriverFactoryFor(sCodex) == nil {
		t.Fatal("expected factory for codex")
	}
	sAPI := domain.Settings{
		LiveCanvasDriver: domain.CanvasDriverCodex,
		LLM:              domain.LLMConfig{Provider: "openai", BaseURL: "https://api.openai.com/v1", Model: "gpt-4o-mini"},
	}
	if ctrl.canvasDriverFactoryFor(sAPI) == nil {
		t.Fatal("expected factory for openai")
	}
	if len(seen) != 2 || !seen[0].IsCodex() || seen[1].IsCodex() {
		t.Fatalf("unexpected provider calls: %+v", seen)
	}
}
