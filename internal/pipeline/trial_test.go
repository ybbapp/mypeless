package pipeline

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"testing/synctest"
	"time"

	"github.com/ybbapp/mypeless/internal/domain"
)

// Embedded nil ports panic on any unlisted side effect, including focus,
// selection, injection, clipboard, history, vocabulary and LLM calls.
type trialNative struct{ domain.NativeBridge }

func (trialNative) Permissions(context.Context) (domain.PermissionStatus, error) {
	return domain.PermissionStatus{Microphone: domain.PermissionGranted, SpeechRecognition: domain.PermissionGranted}, nil
}

type trialStore struct{ domain.Store }

func (trialStore) LoadSettings(context.Context) (domain.Settings, error) {
	return domain.DefaultSettings(), nil
}

type trialLLM struct{ domain.LLMClient }
type trialVocabulary struct{ domain.Vocabulary }

type trialAudio struct {
	*fakeAudio
	opts domain.RecordingOptions
}

func (a *trialAudio) Start(ctx context.Context, opts domain.RecordingOptions) error {
	a.opts = opts
	return a.fakeAudio.Start(ctx, opts)
}
func newTrialAudio() *trialAudio {
	return &trialAudio{fakeAudio: &fakeAudio{devices: []domain.AudioDevice{{ID: "phone", Remote: true, Default: true}, {ID: "local"}}, stopBuf: domain.AudioBuffer{Samples: []float32{.5}}}}
}

func trialController(t *testing.T, a domain.AudioRecorder, engine *fakeSTTEngine) *Controller {
	t.Helper()
	c := NewController(Deps{Store: trialStore{}, Native: trialNative{}, LLM: trialLLM{}, Vocabulary: trialVocabulary{}, Audio: a, STT: &fakeSTTRegistry{engines: map[domain.STTProvider]domain.STTEngine{domain.STTAppleSpeech: engine}}, SaveHistoryAudio: func(context.Context, domain.AudioBuffer) (string, error) { panic("saved audio") }})
	t.Cleanup(func() {
		if err := c.Stop(context.Background()); err != nil {
			t.Error(err)
		}
	})
	return c
}
func trialPhase(t *testing.T, c *Controller, id uint64, phase domain.TrialPhase) domain.TrialState {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	for state := range c.SubscribeTrial(ctx, id) {
		if state.Phase == phase {
			return state
		}
	}
	t.Fatalf("wanted %s, got %+v", phase, c.TrialState(id))
	return domain.TrialState{}
}

func TestTrialIsolation(t *testing.T) {
	a := newTrialAudio()
	engine := &fakeSTTEngine{fn: func(_ context.Context, b domain.AudioBuffer, o domain.TranscribeOptions) (domain.Transcription, error) {
		if !reflect.DeepEqual(b, a.stopBuf) || o.ContextualStrings != nil || !o.Config.RequireOnDevice || o.Config.Languages[0] != "zh" {
			t.Errorf("%+v %+v", b, o)
		}
		return domain.Transcription{Text: " raw "}, nil
	}}
	c := trialController(t, a, engine)
	before := c.Snapshot()
	ctx := t.Context()
	opts := domain.TrialOptions{MaxDuration: time.Minute, Config: domain.STTConfig{Languages: []string{"zh"}}}
	id, err := c.StartTrial(ctx, opts)
	if err != nil {
		t.Fatal(err)
	}
	opts.Config.Languages[0] = "en"
	trialPhase(t, c, id, domain.TrialListening)
	if a.opts.DeviceID != "local" || a.opts.MaxDuration != 15*time.Second {
		t.Fatal(a.opts)
	}
	if err := c.StartRecording(ctx, domain.HotkeyPTT); err != domain.ErrBusy {
		t.Fatal(err)
	}
	if _, err := c.StartTrial(ctx, opts); err != domain.ErrBusy {
		t.Fatal(err)
	}
	c.handleHotkeyEvent(ctx, domain.HotkeyEvent{Type: domain.HotkeyPress, Mode: domain.HotkeyPTT})
	for range 50 {
		a.pushLevel(.5)
	}
	wait, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	for state := range c.SubscribeTrial(wait, id) {
		if len(state.Levels) == 40 {
			state.Levels[0] = 1
			break
		}
	}
	if levels := c.TrialState(id).Levels; len(levels) != 40 || levels[0] != .5 {
		t.Fatal(levels)
	}
	for range 2 {
		if err := c.StopTrial(ctx, id); err != nil {
			t.Fatal(err)
		}
	}
	trialPhase(t, c, id, domain.TrialResult)
	if c.TrialState(id).Text != " raw " || c.TrialState(id+1).Text != "" || a.stopCount != 1 || !reflect.DeepEqual(before, c.Snapshot()) {
		t.Fatal(c.TrialState(id), a.stopCount)
	}
	if err := c.CancelTrial(ctx, id); err != nil || c.TrialState(id).Phase != domain.TrialIdle {
		t.Fatal(err)
	}
}

func TestTrialCancelSlowStart(t *testing.T) {
	a := &gatedStartAudio{fakeAudio: newTrialAudio().fakeAudio, entered: make(chan struct{}), release: make(chan struct{})}
	c := trialController(t, a, &fakeSTTEngine{})
	id, err := c.StartTrial(t.Context(), domain.TrialOptions{})
	if err != nil {
		t.Fatal(err)
	}
	<-a.entered
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	if err := c.CancelTrial(cancelled, id); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := c.StartTrial(t.Context(), domain.TrialOptions{}); err != domain.ErrBusy {
		t.Fatal(err)
	}
	close(a.release)
	c.workersWg.Wait()
	if a.stopCount != 1 || c.TrialState(id).Phase != domain.TrialIdle {
		t.Fatal(a.stopCount)
	}
}

func TestTrialTimeoutAndRetry(t *testing.T) {
	a := newTrialAudio()
	c := trialController(t, a, &fakeSTTEngine{fn: func(context.Context, domain.AudioBuffer, domain.TranscribeOptions) (domain.Transcription, error) {
		return domain.Transcription{Text: "ok"}, nil
	}})
	for i := range 2 {
		id, err := c.StartTrial(t.Context(), domain.TrialOptions{MaxDuration: 10 * time.Millisecond})
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			trialPhase(t, c, id, domain.TrialResult)
			a.stopBuf = domain.AudioBuffer{}
		} else if state := trialPhase(t, c, id, domain.TrialError); state.Err != domain.ErrNoSpeech {
			t.Fatal(state)
		}
		if a.stopCount != i+1 {
			t.Fatal(a.stopCount)
		}
	}
}

func TestTrialLateResultOnShutdown(t *testing.T) {
	entered := make(chan struct{})
	a := newTrialAudio()
	c := trialController(t, a, &fakeSTTEngine{fn: func(ctx context.Context, _ domain.AudioBuffer, _ domain.TranscribeOptions) (domain.Transcription, error) {
		close(entered)
		<-ctx.Done()
		return domain.Transcription{Text: "late"}, nil
	}})
	id, err := c.StartTrial(t.Context(), domain.TrialOptions{})
	if err != nil {
		t.Fatal(err)
	}
	_ = c.StopTrial(t.Context(), id)
	<-entered
	if err := c.Stop(t.Context()); err != nil || c.TrialState(id).Text != "" || a.stopCount != 1 {
		t.Fatal(err)
	}
}

func TestTrialBusyAndTarget(t *testing.T) {
	c := trialController(t, newTrialAudio(), &fakeSTTEngine{})
	if _, err := c.StartTrial(t.Context(), domain.TrialOptions{Config: domain.STTConfig{Provider: domain.STTOpenAI}}); err != domain.ErrEndpointApprovalRequired {
		t.Fatal(err)
	}
	c.procActive = true
	if _, err := c.StartTrial(t.Context(), domain.TrialOptions{}); err != domain.ErrBusy {
		t.Fatal(err)
	}
	c.procActive = false
	c.rec = &recordingSession{}
	_, err := c.StartTrial(t.Context(), domain.TrialOptions{})
	c.rec = nil
	if err != domain.ErrBusy {
		t.Fatal(err)
	}
}

func TestTrialFifteenSecondLimit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a := newTrialAudio()
		c := trialController(t, a, &fakeSTTEngine{fn: func(context.Context, domain.AudioBuffer, domain.TranscribeOptions) (domain.Transcription, error) {
			return domain.Transcription{Text: "ok"}, nil
		}})
		id, err := c.StartTrial(t.Context(), domain.TrialOptions{MaxDuration: time.Hour})
		if err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		time.Sleep(15*time.Second - time.Nanosecond)
		if c.TrialState(id).Phase != domain.TrialListening {
			t.Fatal(c.TrialState(id))
		}
		time.Sleep(time.Nanosecond)
		synctest.Wait()
		if c.TrialState(id).Phase != domain.TrialResult || a.stopCount != 1 {
			t.Fatal(c.TrialState(id))
		}
	})
}

func TestTrialStartupErrorReleasesSlot(t *testing.T) {
	a := newTrialAudio()
	a.startErr = domain.ErrBusy
	c := trialController(t, a, &fakeSTTEngine{})
	id, err := c.StartTrial(t.Context(), domain.TrialOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if state := trialPhase(t, c, id, domain.TrialError); state.Err != domain.ErrBusy || a.stopCount != 0 {
		t.Fatal(state)
	}
	a.startErr = nil
	next, err := c.StartTrial(t.Context(), domain.TrialOptions{})
	if err != nil {
		t.Fatal(err)
	}
	trialPhase(t, c, next, domain.TrialListening)
	if err := c.StopTrial(t.Context(), id); err != domain.ErrNotFound {
		t.Fatal(err)
	}
	if err := c.CancelTrial(t.Context(), next); err != nil || a.stopCount != 1 {
		t.Fatal(err)
	}
}

type listenerFake struct {
	*fakeHotkeys
	attempts []domain.ListenerOptions
}

func (f *listenerFake) Ensure(_ context.Context, _ domain.HotkeyConfig, opts domain.ListenerOptions) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.attempts = append(f.attempts, opts)
	if f.events == nil {
		f.events = make(chan domain.HotkeyEvent)
	}
	return nil
}
func (f *listenerFake) Health() domain.ListenerHealth {
	return domain.ListenerHealth{Active: f.Events() != nil}
}

type listenerStore struct{ trialStore }

func (listenerStore) SaveSettings(context.Context, domain.Settings) error { return nil }

func TestHotkeyIntentAcrossActivation(t *testing.T) {
	listener := &listenerFake{fakeHotkeys: &fakeHotkeys{}}
	native := &fakeNative{perms: domain.PermissionStatus{Accessibility: domain.PermissionDenied, InputMonitoring: domain.PermissionDenied}}
	c := NewController(Deps{Native: native, Hotkeys: listener, Store: listenerStore{}})
	ctx := t.Context()
	defer c.Stop(ctx)
	if err := c.Start(ctx); err != nil || c.HotkeysActive() {
		t.Fatal(err)
	}
	settings := c.Snapshot().Settings
	settings.GlobalDictation = domain.IntentEnabled
	if err := c.UpdateSettings(ctx, settings); err != nil || len(listener.attempts) != 0 {
		t.Fatal(err)
	}
	native.mu.Lock()
	native.perms.Accessibility = domain.PermissionGranted
	native.mu.Unlock()
	if err := c.Start(ctx); err != nil || !c.HotkeysActive() || !listener.attempts[0].Verify {
		t.Fatal(err, listener.attempts)
	}
	if err := c.Start(ctx); err != nil || listener.attempts[1].Verify {
		t.Fatal(err)
	}
	settings.GlobalDictation = domain.IntentLater
	if err := c.UpdateSettings(ctx, settings); err != nil || c.HotkeysActive() {
		t.Fatal(err)
	}
	if err := c.Start(ctx); err != nil || len(listener.attempts) != 2 {
		t.Fatal(err)
	}
}

type phoneTrialNative struct{ trialNative }

func (phoneTrialNative) Permissions(context.Context) (domain.PermissionStatus, error) {
	return domain.PermissionStatus{Microphone: domain.PermissionDenied, SpeechRecognition: domain.PermissionGranted}, nil
}

func TestExplicitTrialSource(t *testing.T) {
	local := domain.AudioDevice{ID: "local", Default: true}
	phone := domain.AudioDevice{ID: domain.PhoneMicDeviceID, Remote: true}
	for _, tc := range []struct {
		name, device string
		devices      []domain.AudioDevice
		want         error
	}{
		{"phone only", phone.ID, []domain.AudioDevice{phone}, nil},
		{"phone alongside default", phone.ID, []domain.AudioDevice{local, phone}, nil},
		{"disconnected", phone.ID, []domain.AudioDevice{local}, domain.ErrNotFound},
		{"incorrect source", phone.ID, []domain.AudioDevice{{ID: phone.ID}}, domain.ErrNotFound},
		{"other remote", "other", []domain.AudioDevice{{ID: "other", Remote: true}, local}, domain.ErrNotFound},
		{"missing local", "gone", []domain.AudioDevice{local}, domain.ErrNotFound},
		{"default", "", []domain.AudioDevice{local, phone}, domain.ErrPermissionRequired},
		{"no local", "", []domain.AudioDevice{phone}, domain.ErrNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := newTrialAudio()
			a.devices = tc.devices
			c := trialController(t, a, &fakeSTTEngine{fn: func(context.Context, domain.AudioBuffer, domain.TranscribeOptions) (domain.Transcription, error) {
				return domain.Transcription{Text: "practice"}, nil
			}})
			c.deps.Native = phoneTrialNative{}
			release, err := c.ReserveTrialPage()
			if err != nil {
				t.Fatal(err)
			}
			defer release()
			if c.StartRecording(t.Context(), domain.HotkeyPTT) != domain.ErrBusy {
				t.Fatal("ordinary recording started while idle")
			}
			id, err := c.StartTrial(t.Context(), domain.TrialOptions{DeviceID: tc.device})
			if err != nil {
				t.Fatal(err)
			}
			if tc.want != nil {
				if got := trialPhase(t, c, id, domain.TrialError); got.Err != tc.want || a.opts.DeviceID != "" {
					t.Fatal(got, a.opts)
				}
				return
			}
			trialPhase(t, c, id, domain.TrialListening)
			if a.opts.DeviceID != phone.ID || !a.opts.Trial {
				t.Fatal(a.opts)
			}
			if err := c.StopTrial(t.Context(), id); err != nil {
				t.Fatal(err)
			}
			if state := trialPhase(t, c, id, domain.TrialResult); state.Text != "practice" {
				t.Fatal(state)
			}
		})
	}
}
func TestTrialPreviewAndCompleteTrack(t *testing.T) {
	a := newTrialAudio()
	transcribing := make(chan struct{})
	finish := make(chan struct{})
	batch := &fakeSTTEngine{fn: func(ctx context.Context, buf domain.AudioBuffer, _ domain.TranscribeOptions) (domain.Transcription, error) {
		if !reflect.DeepEqual(buf, a.stopBuf) {
			t.Error("preview replaced complete track")
		}
		close(transcribing)
		select {
		case <-finish:
			return domain.Transcription{Text: "complete"}, nil
		case <-ctx.Done():
			return domain.Transcription{}, ctx.Err()
		}
	}}
	c := trialController(t, a, batch)
	live := &fakeStreamEngine{fakeSTTEngine: batch, start: func(_ context.Context, opts domain.TranscribeOptions, partial func(domain.PartialTranscript)) (domain.StreamingSTTSession, error) {
		if !opts.Config.RequireOnDevice {
			t.Error("remote preview")
		}
		return &fakeStreamSession{push: func(domain.AudioChunk) error { partial(domain.PartialTranscript{Text: "preview"}); return nil }, cancel: func() {}}, nil
	}}
	c.deps.STT = &fakeSTTRegistry{engines: map[domain.STTProvider]domain.STTEngine{domain.STTAppleSpeech: live}}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	id, err := c.StartTrial(ctx, domain.TrialOptions{})
	if err != nil {
		t.Fatal(err)
	}
	trialPhase(t, c, id, domain.TrialListening)
	a.samplesCh <- domain.AudioChunk{Samples: []float32{.2}}
	a.pushLevel(.4)
	for st := range c.SubscribeTrial(ctx, id) {
		if st.Text == "preview" && len(st.Levels) == 1 {
			break
		}
	}
	if err := c.StopTrial(ctx, id); err != nil {
		t.Fatal(err)
	}
	select {
	case <-transcribing:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	trialPhase(t, c, id, domain.TrialTranscribing)
	close(finish)
	if st := trialPhase(t, c, id, domain.TrialResult); st.Text != "complete" {
		t.Fatal(st)
	}
}

func TestPhoneTrialEmptyAudioAndTranscript(t *testing.T) {
	for _, want := range []error{domain.ErrNoPhoneAudio, domain.ErrNoSpeech} {
		a := newTrialAudio()
		a.devices = []domain.AudioDevice{{ID: domain.PhoneMicDeviceID, Remote: true}}
		if want == domain.ErrNoPhoneAudio {
			a.stopBuf = domain.AudioBuffer{}
		}
		c := trialController(t, a, &fakeSTTEngine{fn: func(context.Context, domain.AudioBuffer, domain.TranscribeOptions) (domain.Transcription, error) {
			if want == domain.ErrNoPhoneAudio {
				t.Error("transcribed an empty buffer")
			}
			return domain.Transcription{Text: " "}, nil
		}})
		id, err := c.StartTrial(t.Context(), domain.TrialOptions{DeviceID: domain.PhoneMicDeviceID})
		if err != nil {
			t.Fatal(err)
		}
		trialPhase(t, c, id, domain.TrialListening)
		if err := c.StopTrial(t.Context(), id); err != nil {
			t.Fatal(err)
		}
		if got := trialPhase(t, c, id, domain.TrialError).Err; got != want {
			t.Fatalf("got %v, want %v", got, want)
		}
	}
}
