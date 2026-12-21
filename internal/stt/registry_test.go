package stt

import (
	"context"
	"errors"
	"runtime"
	"slices"
	"testing"

	"github.com/ybbapp/mypeless/internal/domain"
)

func TestRegistry(t *testing.T) {
	registry := NewRegistry(nil)
	want := []domain.STTProvider{domain.STTAppleSpeech, domain.STTOpenAI, domain.STTDeepgram, domain.STTAssemblyAI, domain.STTAliyun, domain.STTVolcengine}
	if domain.OmniSupported() {
		want = append([]domain.STTProvider{domain.STTSGLangOmni}, want...)
	}
	engines := registry.Engines()
	var got []domain.STTProvider
	for _, engine := range engines {
		id := engine.ID()
		got = append(got, id)
		found, err := registry.Engine(id)
		wantAPIKey := id != domain.STTAppleSpeech && id != domain.STTSGLangOmni
		if err != nil || found != engine || engine.Name() == "" || engine.RequiresAPIKey() != wantAPIKey {
			t.Errorf("invalid registration for %s: %v, %v", id, found, err)
		}
	}
	if !slices.Equal(got, want) {
		t.Fatalf("registry engines = %v, want %v", got, want)
	}
	engines[0] = nil
	if registry.Engines()[0] == nil {
		t.Error("Engines exposes registry storage")
	}
	if engine, err := registry.Engine("unknown"); engine != nil || !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("unknown provider = %v, %v", engine, err)
	}
}

func TestAppleSpeechConfiguration(t *testing.T) {
	for _, test := range []struct {
		name                         string
		require, supports, available bool
		want                         error
	}{
		{"required and supported", true, true, true, nil},
		{"required and unsupported", true, false, true, ErrOnDeviceUnavailable},
		{"required and offline unavailable", true, false, false, ErrOnDeviceUnavailable},
		{"optional and unsupported", false, false, true, nil},
		{"offline supported but recognizer unavailable", true, true, false, errSpeechServiceUnavailable},
		{"optional but recognizer unavailable", false, false, false, errSpeechServiceUnavailable},
	} {
		t.Run(test.name, func(t *testing.T) {
			if err := checkSpeechConfiguration(test.require, test.supports, test.available); !errors.Is(err, test.want) {
				t.Errorf("checkSpeechConfiguration error = %v, want %v", err, test.want)
			}
		})
	}

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	engine := NewAppleSpeech()
	if err := engine.TestConnection(ctx, domain.STTConfig{RequireOnDevice: true}); !errors.Is(err, context.Canceled) {
		t.Errorf("TestConnection on canceled context = %v", err)
	}
	if _, err := engine.Transcribe(ctx, testAudio(), domain.TranscribeOptions{}); !errors.Is(err, context.Canceled) {
		t.Errorf("Transcribe on canceled context = %v", err)
	}
	if runtime.GOOS == "darwin" {
		if _, err := engine.Transcribe(t.Context(), domain.AudioBuffer{}, domain.TranscribeOptions{}); !errors.Is(err, domain.ErrNoSpeech) {
			t.Errorf("empty audio = %v", err)
		}
	}
}

func TestAppleSpeechLocaleMapping(t *testing.T) {
	for input, want := range map[string]string{"": "", " en ": "en-US", "en-GB": "en-GB", "zh": "zh-CN", "zh-Hant": "zh-TW", "ja": "ja-JP", "qaa-ZZ": "qaa-ZZ"} {
		if got := appleLocale(input); got != want {
			t.Errorf("Apple Speech locale for %q = %q, want %q", input, got, want)
		}
	}
}
