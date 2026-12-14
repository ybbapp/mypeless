package pipeline

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/storage"
)

type resetTrackingHotkeys struct {
	*fakeHotkeys
	resets atomic.Int32
}

func (r *resetTrackingHotkeys) ResetActive() {
	r.resets.Add(1)
}

func newSilenceTestController(t *testing.T, settings domain.Settings, silenceDelay time.Duration) (*Controller, *fakeAudio, *fakeNative, *resetTrackingHotkeys) {
	t.Helper()
	store, err := storage.NewSQLiteStore(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err := store.SaveSettings(context.Background(), settings); err != nil {
		t.Fatal(err)
	}

	audio := &fakeAudio{
		stopBuf: domain.AudioBuffer{
			Format:   domain.AudioFormat{SampleRate: 16000, Channels: 1},
			Samples:  []float32{0.1, 0.2, 0.1},
			Duration: 1200 * time.Millisecond,
		},
	}
	nat := &fakeNative{
		activeApp: domain.ActiveAppContext{AppName: "Notes", BundleID: "com.apple.Notes"},
	}
	hk := &resetTrackingHotkeys{fakeHotkeys: newFakeHotkeys()}
	sttReg := &fakeSTTRegistry{
		engines: map[domain.STTProvider]domain.STTEngine{
			domain.STTAppleSpeech: &fakeSTTEngine{
				id: domain.STTAppleSpeech,
				fn: func(_ context.Context, _ domain.AudioBuffer, _ domain.TranscribeOptions) (domain.Transcription, error) {
					return domain.Transcription{Text: "hello world"}, nil
				},
			},
		},
	}
	ctrl := NewController(Deps{
		Store:                store,
		Audio:                audio,
		Hotkeys:              hk,
		Native:               nat,
		STT:                  sttReg,
		SilenceAutoStopDelay: silenceDelay,
		SilenceKeyGuardDelay: 10 * time.Millisecond,
		SuccessResetDelay:    5 * time.Second,
	})
	t.Cleanup(func() { _ = ctrl.Stop(context.Background()) })
	return ctrl, audio, nat, hk
}

func TestDoubleTapAutoStopsAfterSilenceAndResetsHotkey(t *testing.T) {
	settings := domain.DefaultSettings()
	settings.AutoPolish = false
	settings.AutoStopOnSilence = true
	settings.Hotkeys.Bindings = []domain.HotkeyBinding{{
		Mode:      domain.HotkeyPTT,
		Modifiers: []domain.HotkeyModifier{domain.ModifierControl},
		DoubleTap: true,
	}}
	ctrl, audio, nat, hk := newSilenceTestController(t, settings, 120*time.Millisecond)

	if err := ctrl.StartRecording(context.Background(), domain.HotkeyPTT); err != nil {
		t.Fatal(err)
	}
	time.Sleep(20 * time.Millisecond)

	// Arm speech with two above-threshold RMS frames, then go silent.
	audio.pushLevel(0.18)
	audio.pushLevel(0.22)
	audio.pushLevel(0.005)

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if ctrl.Snapshot().Capsule.Phase == domain.CapsuleSuccess {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if phase := ctrl.Snapshot().Capsule.Phase; phase != domain.CapsuleSuccess {
		t.Fatalf("capsule phase = %q, want %q", phase, domain.CapsuleSuccess)
	}
	nat.mu.Lock()
	injectedCount := len(nat.injections)
	injectedText := ""
	if injectedCount > 0 {
		injectedText = nat.injections[0].Text
	}
	nat.mu.Unlock()
	if injectedCount != 1 || injectedText != "hello world" {
		t.Fatalf("injected = (%d, %q), want (1, %q)", injectedCount, injectedText, "hello world")
	}
	if hk.resets.Load() == 0 {
		t.Fatalf("expected hotkey ResetActive() to be called on silence auto-stop")
	}
}

func TestDoubleTapDoesNotAutoStopBeforeSpeech(t *testing.T) {
	settings := domain.DefaultSettings()
	settings.AutoPolish = false
	settings.AutoStopOnSilence = true
	settings.Hotkeys.Bindings = []domain.HotkeyBinding{{
		Mode:      domain.HotkeyPTT,
		Modifiers: []domain.HotkeyModifier{domain.ModifierControl},
		DoubleTap: true,
	}}
	ctrl, audio, _, _ := newSilenceTestController(t, settings, 100*time.Millisecond)

	if err := ctrl.StartRecording(context.Background(), domain.HotkeyPTT); err != nil {
		t.Fatal(err)
	}
	for range 5 {
		audio.pushLevel(0.005)
		time.Sleep(40 * time.Millisecond)
	}
	if phase := ctrl.Snapshot().Capsule.Phase; phase != domain.CapsuleListening {
		t.Fatalf("capsule phase = %q after silence before speech, want still listening", phase)
	}
	_ = ctrl.CancelRecording(context.Background())
}

func TestDoubleTapDefaultAutoStopOnSilenceOffWaitsForManualStop(t *testing.T) {
	settings := domain.DefaultSettings()
	settings.AutoPolish = false
	if settings.AutoStopOnSilence {
		t.Fatal("AutoStopOnSilence should be false by default")
	}
	settings.Hotkeys.Bindings = []domain.HotkeyBinding{{
		Mode:      domain.HotkeyPTT,
		Modifiers: []domain.HotkeyModifier{domain.ModifierControl},
		DoubleTap: true,
	}}
	ctrl, audio, _, _ := newSilenceTestController(t, settings, 100*time.Millisecond)

	if err := ctrl.StartRecording(context.Background(), domain.HotkeyPTT); err != nil {
		t.Fatal(err)
	}
	time.Sleep(20 * time.Millisecond)
	audio.pushLevel(0.25)
	audio.pushLevel(0.25)
	time.Sleep(220 * time.Millisecond)
	if phase := ctrl.Snapshot().Capsule.Phase; phase != domain.CapsuleListening {
		t.Fatalf("capsule phase = %q with default AutoStopOnSilence=false, want still listening", phase)
	}
	_ = ctrl.CancelRecording(context.Background())
}

func TestHoldModeNeverAutoStopsOnSilence(t *testing.T) {
	settings := domain.DefaultSettings()
	settings.AutoPolish = false
	settings.AutoStopOnSilence = true
	settings.Hotkeys.Bindings = []domain.HotkeyBinding{{
		Mode:      domain.HotkeyPTT,
		Modifiers: []domain.HotkeyModifier{domain.ModifierFn},
		DoubleTap: false,
		Toggle:    false,
	}}
	ctrl, audio, _, _ := newSilenceTestController(t, settings, 100*time.Millisecond)

	if err := ctrl.StartRecording(context.Background(), domain.HotkeyPTT); err != nil {
		t.Fatal(err)
	}
	time.Sleep(20 * time.Millisecond)
	audio.pushLevel(0.25)
	audio.pushLevel(0.25)
	time.Sleep(220 * time.Millisecond)
	if phase := ctrl.Snapshot().Capsule.Phase; phase != domain.CapsuleListening {
		t.Fatalf("capsule phase = %q in hold mode, want still listening", phase)
	}
	_ = ctrl.CancelRecording(context.Background())
}
