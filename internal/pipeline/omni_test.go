package pipeline

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/ybbapp/mypeless/internal/domain"
)

type warmingFakeSTT struct {
	fakeSTTEngine
	mu         sync.Mutex
	warmCh     chan string
	warmedNoID chan struct{}
}

func (w *warmingFakeSTT) Warm(context.Context) {
	select {
	case w.warmedNoID <- struct{}{}:
	default:
	}
}

func (w *warmingFakeSTT) WarmModel(_ context.Context, modelID string) {
	w.mu.Lock()
	ch := w.warmCh
	w.mu.Unlock()
	if ch != nil {
		select {
		case ch <- modelID:
		default:
		}
	}
}

func TestDictationMetadataSGLangOmni(t *testing.T) {
	engine := &warmingFakeSTT{fakeSTTEngine: fakeSTTEngine{id: domain.STTSGLangOmni}}
	ctrl, _ := dictationFixture(t, Deps{Audio: &fakeAudio{}}, engine, func(*domain.Settings) {})
	meta := ctrl.dictationMetadata(t.Context(), domain.Settings{
		STT: domain.STTConfig{Provider: domain.STTSGLangOmni},
	})
	if meta.STTRoute != "local" {
		t.Fatalf("STTRoute = %q, want local", meta.STTRoute)
	}
	if meta.STTModel != "Qwen3-ASR-1.7B-4bit" {
		t.Fatalf("default STTModel = %q, want Qwen3-ASR-1.7B-4bit", meta.STTModel)
	}

	metaCustom := ctrl.dictationMetadata(t.Context(), domain.Settings{
		STT: domain.STTConfig{Provider: domain.STTSGLangOmni, Model: "Qwen3-ASR-0.6B-8bit"},
	})
	if metaCustom.STTModel != "Qwen3-ASR-0.6B-8bit" {
		t.Fatalf("custom STTModel = %q, want Qwen3-ASR-0.6B-8bit", metaCustom.STTModel)
	}
}

func TestStartRecordingWarmsSGLangOmniNonBlocking(t *testing.T) {
	warmCh := make(chan string, 1)
	engine := &warmingFakeSTT{
		fakeSTTEngine: fakeSTTEngine{
			id: domain.STTSGLangOmni,
			fn: func(context.Context, domain.AudioBuffer, domain.TranscribeOptions) (domain.Transcription, error) {
				return domain.Transcription{Text: "hello"}, nil
			},
		},
		warmCh: warmCh,
	}
	ctrl, _ := dictationFixture(t, Deps{Audio: &fakeAudio{}}, engine, func(s *domain.Settings) {
		s.STT = domain.STTConfig{Provider: domain.STTSGLangOmni, Model: "Qwen3-ASR-1.7B-8bit"}
	})
	if err := ctrl.StartRecording(t.Context(), domain.HotkeyPTT); err != nil {
		t.Fatalf("StartRecording: %v", err)
	}
	select {
	case got := <-warmCh:
		if got != "Qwen3-ASR-1.7B-8bit" {
			t.Fatalf("warmed model = %q, want Qwen3-ASR-1.7B-8bit", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for async WarmModel hook")
	}
	_ = ctrl.CancelRecording(t.Context())
}

func TestStartRecordingWarmFallbackWithoutModel(t *testing.T) {
	warmedNoID := make(chan struct{}, 1)
	engine := &warmingFakeSTT{
		fakeSTTEngine: fakeSTTEngine{
			id: domain.STTSGLangOmni,
			fn: func(context.Context, domain.AudioBuffer, domain.TranscribeOptions) (domain.Transcription, error) {
				return domain.Transcription{Text: "hello"}, nil
			},
		},
		warmedNoID: warmedNoID,
	}
	ctrl, _ := dictationFixture(t, Deps{Audio: &fakeAudio{}}, engine, func(s *domain.Settings) {
		s.STT = domain.STTConfig{Provider: domain.STTSGLangOmni}
	})
	if err := ctrl.StartRecording(t.Context(), domain.HotkeyPTT); err != nil {
		t.Fatalf("StartRecording: %v", err)
	}
	select {
	case <-warmedNoID:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for async Warm hook")
	}
	_ = ctrl.CancelRecording(t.Context())
}

func TestWarmSTTEngineAppleSpeech(t *testing.T) {
	warmed := make(chan struct{}, 1)
	engine := &warmingFakeSTT{
		fakeSTTEngine: fakeSTTEngine{id: domain.STTAppleSpeech},
		warmedNoID:    warmed,
	}
	warmSTTEngine(engine, domain.STTConfig{Provider: domain.STTAppleSpeech})
	select {
	case <-warmed:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for async AppleSpeech Warm hook")
	}
}

func TestTrialTreatsSGLangOmniAsManagedLocal(t *testing.T) {
	audio := &fakeAudio{
		devices: []domain.AudioDevice{{ID: "mic-1", Name: "Built-in Mic", Default: true}},
		stopBuf: domain.AudioBuffer{
			Format:   domain.AudioFormat{SampleRate: 16000, Channels: 1},
			Samples:  make([]float32, 1600),
			Duration: 100 * time.Millisecond,
		},
	}
	engine := &warmingFakeSTT{
		fakeSTTEngine: fakeSTTEngine{
			id: domain.STTSGLangOmni,
			fn: func(context.Context, domain.AudioBuffer, domain.TranscribeOptions) (domain.Transcription, error) {
				return domain.Transcription{Text: "trial ok"}, nil
			},
		},
		warmedNoID: make(chan struct{}, 1),
	}
	ctrl, _ := dictationFixture(t, Deps{Audio: audio}, engine, func(s *domain.Settings) {
		s.CostSafety = domain.CostSafetyConfig{DailyBudgetEnabled: true, DailyBudgetUSD: 0}
	})
	cfg := domain.STTConfig{Provider: domain.STTSGLangOmni}
	id, err := ctrl.StartTrial(t.Context(), domain.TrialOptions{
		Config:          cfg,
		ConfirmedTarget: domain.TrialTarget(cfg),
		MaxDuration:     200 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("StartTrial: %v", err)
	}
	if err := ctrl.StopTrial(t.Context(), id); err != nil {
		t.Fatalf("StopTrial: %v", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		st := ctrl.TrialState(id)
		if st.Phase == domain.TrialResult {
			if st.Text != "trial ok" {
				t.Fatalf("trial text = %q, want trial ok", st.Text)
			}
			return
		}
		if st.Phase == domain.TrialError {
			t.Fatalf("trial failed: %v", st.Err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("timed out waiting for trial result")
}

func TestEffectiveStreamOptionsSGLangOmniDefaultChinese(t *testing.T) {
	cases := []struct {
		name     string
		uiLang   domain.Language
		cfg      domain.STTConfig
		wantLang string
	}{
		{
			name:     "omni empty stt lang with zh UI defaults to zh",
			uiLang:   domain.LanguageChinese,
			cfg:      domain.STTConfig{Provider: domain.STTSGLangOmni},
			wantLang: "zh",
		},
		{
			name:     "omni explicit en with zh UI respects en",
			uiLang:   domain.LanguageChinese,
			cfg:      domain.STTConfig{Provider: domain.STTSGLangOmni, Language: "en"},
			wantLang: "en",
		},
		{
			name:     "omni explicit auto with zh UI respects auto",
			uiLang:   domain.LanguageChinese,
			cfg:      domain.STTConfig{Provider: domain.STTSGLangOmni, Language: "auto"},
			wantLang: "auto",
		},
		{
			name:     "omni explicit multi-lang list with zh UI keeps empty single lang",
			uiLang:   domain.LanguageChinese,
			cfg:      domain.STTConfig{Provider: domain.STTSGLangOmni, Languages: []string{"zh", "en"}},
			wantLang: "",
		},
		{
			name:     "omni empty stt lang with en UI keeps empty",
			uiLang:   domain.LanguageEnglish,
			cfg:      domain.STTConfig{Provider: domain.STTSGLangOmni},
			wantLang: "",
		},
		{
			name:     "other provider unchanged",
			uiLang:   domain.LanguageChinese,
			cfg:      domain.STTConfig{Provider: domain.STTAppleSpeech},
			wantLang: "",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			settings := domain.Settings{Language: tc.uiLang, STT: tc.cfg}
			got := effectiveStreamOptions(settings, domain.TranscribeOptions{Config: tc.cfg})
			if got.Config.Language != tc.wantLang {
				t.Fatalf("effectiveStreamOptions().Config.Language = %q, want %q", got.Config.Language, tc.wantLang)
			}
		})
	}
}
