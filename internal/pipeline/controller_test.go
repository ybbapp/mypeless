package pipeline

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/llm"
	"github.com/ybbapp/mypeless/internal/storage"
)

type fakeAudio struct {
	mu        sync.Mutex
	recording bool
	levelsCh  chan float32
	samplesCh chan domain.AudioChunk
	stopBuf   domain.AudioBuffer
	stopErr   error
	startErr  error
	stopCount int
	devices   []domain.AudioDevice
}

func (f *fakeAudio) Start(_ context.Context, _ domain.RecordingOptions) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.startErr != nil {
		return f.startErr
	}
	f.recording = true
	f.levelsCh = make(chan float32, 64)
	f.samplesCh = make(chan domain.AudioChunk, 4)
	return nil
}

func (f *fakeAudio) Stop(_ context.Context) (domain.AudioBuffer, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stopCount++
	f.recording = false
	if f.levelsCh != nil {
		close(f.levelsCh)
		f.levelsCh = nil
	}
	if f.samplesCh != nil {
		close(f.samplesCh)
		f.samplesCh = nil
	}
	return f.stopBuf, f.stopErr
}

func (f *fakeAudio) Samples() <-chan domain.AudioChunk {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.samplesCh
}

func (f *fakeAudio) LevelsChannel() <-chan float32 {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.levelsCh
}

func (f *fakeAudio) IsRecording() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.recording
}

func (f *fakeAudio) ListDevices(_ context.Context) ([]domain.AudioDevice, error) {
	return f.devices, nil
}

func (f *fakeAudio) pushLevel(v float32) {
	f.mu.Lock()
	ch := f.levelsCh
	f.mu.Unlock()
	if ch != nil {
		ch <- v
	}
}

type fakeHotkeys struct {
	mu       sync.Mutex
	events   chan domain.HotkeyEvent
	configs  []domain.HotkeyConfig
	updateEr error
}

func newFakeHotkeys() *fakeHotkeys {
	return &fakeHotkeys{events: make(chan domain.HotkeyEvent, 16)}
}

func (f *fakeHotkeys) Start(_ context.Context, cfg domain.HotkeyConfig) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.configs = append(f.configs, cfg)
	return nil
}

func (f *fakeHotkeys) Stop(_ context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.events != nil {
		close(f.events)
		f.events = nil
	}
	return nil
}

func (f *fakeHotkeys) UpdateConfig(_ context.Context, cfg domain.HotkeyConfig) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.updateEr != nil {
		return f.updateEr
	}
	f.configs = append(f.configs, cfg)
	return nil
}

func (f *fakeHotkeys) Events() <-chan domain.HotkeyEvent {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.events
}

type fakeNative struct {
	mu         sync.Mutex
	activeApp  domain.ActiveAppContext
	selected   string
	injections []domain.InjectionRequest
	injectErr  error
	clipboard  string
	perms      domain.PermissionStatus
}

func (f *fakeNative) ActiveApp(_ context.Context) (domain.ActiveAppContext, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.activeApp, nil
}

func (f *fakeNative) SelectedText(_ context.Context, _ domain.ActiveAppContext) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.selected, nil
}

func (f *fakeNative) InjectText(_ context.Context, req domain.InjectionRequest) (domain.InjectionResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.injections = append(f.injections, req)
	if f.injectErr != nil {
		return domain.InjectionResult{Status: domain.OutputFailed}, f.injectErr
	}
	return domain.InjectionResult{
		Status:  domain.OutputInserted,
		Message: domain.Message{Key: "history.outputStatus.inserted"},
	}, nil
}

func (f *fakeNative) Permissions(_ context.Context) (domain.PermissionStatus, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.perms, nil
}

func (f *fakeNative) RequestPermission(_ context.Context, p domain.Permission) (domain.PermissionState, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	setPermissionField(&f.perms, p, domain.PermissionGranted)
	return domain.PermissionGranted, nil
}

func (f *fakeNative) OpenPermissionSettings(_ context.Context, _ domain.Permission) error {
	return nil
}

func (f *fakeNative) ClipboardRead(_ context.Context) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.clipboard, nil
}

func (f *fakeNative) ClipboardWrite(_ context.Context, text string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.clipboard = text
	return nil
}

type fakeSTTEngine struct {
	id   domain.STTProvider
	fn   func(ctx context.Context, audio domain.AudioBuffer, opts domain.TranscribeOptions) (domain.Transcription, error)
	test error
}

func (e *fakeSTTEngine) ID() domain.STTProvider      { return e.id }
func (e *fakeSTTEngine) Name() string                { return string(e.id) }
func (e *fakeSTTEngine) RequiresAPIKey() bool        { return false }
func (e *fakeSTTEngine) SupportedLanguages() []string { return nil }
func (e *fakeSTTEngine) Transcribe(ctx context.Context, audio domain.AudioBuffer, opts domain.TranscribeOptions) (domain.Transcription, error) {
	return e.fn(ctx, audio, opts)
}
func (e *fakeSTTEngine) TestConnection(_ context.Context, _ domain.STTConfig) error { return e.test }

type fakeSTTRegistry struct {
	engines map[domain.STTProvider]domain.STTEngine
}

func (r *fakeSTTRegistry) Engine(p domain.STTProvider) (domain.STTEngine, error) {
	e, ok := r.engines[p]
	if !ok {
		return nil, domain.ErrNotFound
	}
	return e, nil
}

func (r *fakeSTTRegistry) Engines() []domain.STTEngine {
	out := make([]domain.STTEngine, 0, len(r.engines))
	for _, e := range r.engines {
		out = append(out, e)
	}
	return out
}

type fakeSecrets struct {
	mu   sync.Mutex
	data map[string][]byte
}

func (s *fakeSecrets) Get(_ context.Context, key string) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.data[key]
	if !ok {
		return nil, domain.ErrNotFound
	}
	return append([]byte(nil), v...), nil
}

func (s *fakeSecrets) Set(_ context.Context, key string, val []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.data == nil {
		s.data = make(map[string][]byte)
	}
	s.data[key] = append([]byte(nil), val...)
	return nil
}

func (s *fakeSecrets) Delete(_ context.Context, key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.data, key)
	return nil
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func newTestLLMClient(secrets domain.SecretStore, h http.HandlerFunc) *llm.OpenAIClient {
	hc := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			rec := httptest.NewRecorder()
			h(rec, r)
			return rec.Result(), nil
		}),
	}
	return llm.NewOpenAIClient(secrets, llm.WithHTTPClient(hc))
}

func waitForSnapshot(t *testing.T, ch <-chan domain.AppSnapshot, pred func(domain.AppSnapshot) bool) domain.AppSnapshot {
	t.Helper()
	timeout := time.After(3 * time.Second)
	for {
		select {
		case snap, ok := <-ch:
			if !ok {
				t.Fatal("subscription channel closed unexpectedly")
			}
			if pred(snap) {
				return snap
			}
		case <-timeout:
			t.Fatal("timed out waiting for expected snapshot")
			return domain.AppSnapshot{}
		}
	}
}

func TestEndToEndPTTPipelineAndAutoReset(t *testing.T) {
	ctx := context.Background()
	store, err := storage.NewSQLiteStore(":memory:")
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	defer store.Close()

	// Seed dictionary, correction rule, and app style rule.
	if _, err := store.CreateDictionaryEntry(ctx, domain.DictionaryEntry{Word: "MyGo"}); err != nil {
		t.Fatalf("CreateDictionaryEntry: %v", err)
	}
	if _, err := store.CreateCorrection(ctx, domain.CorrectionRule{Pattern: "my go", Replacement: "MyGo", Enabled: true}); err != nil {
		t.Fatalf("CreateCorrection: %v", err)
	}
	if _, err := store.SaveAppStyleRule(ctx, domain.AppStyleRule{
		BundleID:     "com.apple.mail",
		AppName:      "Mail",
		SceneID:      string(domain.SceneEmail),
		Instructions: "Keep greeting concise.",
		Enabled:      true,
	}); err != nil {
		t.Fatalf("SaveAppStyleRule: %v", err)
	}

	secrets := &fakeSecrets{}
	audio := &fakeAudio{stopBuf: domain.AudioBuffer{Duration: 1200 * time.Millisecond}}
	hotkeys := newFakeHotkeys()
	native := &fakeNative{
		activeApp: domain.ActiveAppContext{BundleID: "com.apple.mail", AppName: "Mail", WindowTitle: "Compose"},
		selected:  "CONFIDENTIAL_SELECTION_MUST_NOT_BE_SAVED",
	}
	stt := &fakeSTTRegistry{engines: map[domain.STTProvider]domain.STTEngine{
		domain.STTAppleSpeech: &fakeSTTEngine{
			id: domain.STTAppleSpeech,
			fn: func(_ context.Context, _ domain.AudioBuffer, opts domain.TranscribeOptions) (domain.Transcription, error) {
				if len(opts.Vocabulary) != 1 || opts.Vocabulary[0].Word != "MyGo" {
					return domain.Transcription{}, fmt.Errorf("expected vocabulary passed to STT")
				}
				return domain.Transcription{Text: "um hello my go team", Language: "en"}, nil
			},
		},
	}}

	var seenSystemPrompt string
	llmClient := newTestLLMClient(secrets, func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Messages []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		seenSystemPrompt = body.Messages[0].Content
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"Hello MyGo team,"}}]}`))
	})

	ctrl := NewController(Deps{
		Store:             store,
		Secrets:           secrets,
		Audio:             audio,
		Hotkeys:           hotkeys,
		Native:            native,
		STT:               stt,
		LLM:               llmClient,
		SuccessResetDelay: 40 * time.Millisecond,
	})

	if err := ctrl.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer ctrl.Stop(ctx)

	settings := ctrl.Snapshot().Settings
	settings.AutoPolish = true
	settings.UseSelectedText = true
	settings.LLM = domain.LLMConfig{Provider: "ollama", BaseURL: "http://localhost:11434/v1", Model: "llama3"}
	if err := ctrl.UpdateSettings(ctx, settings); err != nil {
		t.Fatalf("UpdateSettings: %v", err)
	}

	subCtx, subCancel := context.WithCancel(ctx)
	defer subCancel()
	sub := ctrl.Subscribe(subCtx)
	<-sub // initial snapshot

	// Trigger PTT press via HotkeyManager.
	hotkeys.events <- domain.HotkeyEvent{Type: domain.HotkeyPress, Mode: domain.HotkeyPTT, At: time.Now()}
	waitForSnapshot(t, sub, func(s domain.AppSnapshot) bool {
		return s.Capsule.Phase == domain.CapsuleListening
	})

	// Push more levels than maxWaveformLevels to verify bounded sliding window.
	for i := 0; i < maxWaveformLevels+10; i++ {
		audio.pushLevel(0.5)
	}
	lvlSnap := waitForSnapshot(t, sub, func(s domain.AppSnapshot) bool {
		return s.Capsule.Phase == domain.CapsuleListening && len(s.Capsule.Levels) > 0
	})
	if len(lvlSnap.Capsule.Levels) > maxWaveformLevels {
		t.Fatalf("levels exceeded bound: %d > %d", len(lvlSnap.Capsule.Levels), maxWaveformLevels)
	}

	// Concurrent StartRecording must fail with ErrBusy.
	if err := ctrl.StartRecording(ctx, domain.HotkeyPTT); !errors.Is(err, domain.ErrBusy) {
		t.Fatalf("expected ErrBusy on concurrent StartRecording, got %v", err)
	}

	// Release triggers StopRecording -> Transcribe -> Polish -> Inject -> Success -> Idle.
	hotkeys.events <- domain.HotkeyEvent{Type: domain.HotkeyRelease, Mode: domain.HotkeyPTT, At: time.Now()}

	successSnap := waitForSnapshot(t, sub, func(s domain.AppSnapshot) bool {
		return s.Capsule.Phase == domain.CapsuleSuccess
	})
	if successSnap.LibraryRevision == 0 {
		t.Fatal("expected LibraryRevision incremented after history save")
	}

	waitForSnapshot(t, sub, func(s domain.AppSnapshot) bool {
		return s.Capsule.Phase == domain.CapsuleIdle
	})

	// Verify email scene + instructions resolved and injected text matches.
	if !strings.Contains(seenSystemPrompt, "Keep greeting concise.") {
		t.Fatalf("expected app style instructions in LLM prompt: %s", seenSystemPrompt)
	}
	if len(native.injections) != 1 || native.injections[0].Text != "Hello MyGo team," {
		t.Fatalf("unexpected injections: %+v", native.injections)
	}

	// Verify history saved without selected text.
	page, err := ctrl.SearchHistory(ctx, domain.HistoryQuery{})
	if err != nil || page.Total != 1 {
		t.Fatalf("SearchHistory: got=%+v err=%v", page, err)
	}
	entry := page.Entries[0]
	if entry.RawText != "um hello my go team" || entry.ProcessedText != "Hello MyGo team," || entry.SceneID != string(domain.SceneEmail) {
		t.Fatalf("unexpected history entry: %+v", entry)
	}
	if strings.Contains(entry.RawText+entry.ProcessedText, "CONFIDENTIAL_SELECTION_MUST_NOT_BE_SAVED") {
		t.Fatal("selected text leaked into history")
	}
}

func TestTranslateModeAndCancellationDuringProcessing(t *testing.T) {
	ctx := context.Background()
	store, err := storage.NewSQLiteStore(":memory:")
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	defer store.Close()

	audio := &fakeAudio{stopBuf: domain.AudioBuffer{Duration: time.Second}}
	native := &fakeNative{activeApp: domain.ActiveAppContext{AppName: "Notes"}}
	sttStarted := make(chan struct{})
	sttBlock := make(chan struct{})
	var blockSTT bool

	stt := &fakeSTTRegistry{engines: map[domain.STTProvider]domain.STTEngine{
		domain.STTAppleSpeech: &fakeSTTEngine{
			id: domain.STTAppleSpeech,
			fn: func(ctx context.Context, _ domain.AudioBuffer, _ domain.TranscribeOptions) (domain.Transcription, error) {
				if blockSTT {
					close(sttStarted)
					select {
					case <-ctx.Done():
						return domain.Transcription{}, ctx.Err()
					case <-sttBlock:
					}
				}
				return domain.Transcription{Text: "Good morning", Language: "en"}, nil
			},
		},
	}}

	llmClient := newTestLLMClient(&fakeSecrets{}, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"早上好"}}]}`))
	})

	ctrl := NewController(Deps{
		Store:             store,
		Audio:             audio,
		Native:            native,
		STT:               stt,
		LLM:               llmClient,
		SuccessResetDelay: 20 * time.Millisecond,
	})

	settings := ctrl.Snapshot().Settings
	settings.TranslationLanguage = "zh"
	settings.LLM = domain.LLMConfig{Provider: "ollama", BaseURL: "http://localhost:11434/v1", Model: "llama3"}
	if err := ctrl.UpdateSettings(ctx, settings); err != nil {
		t.Fatalf("UpdateSettings: %v", err)
	}

	subCtx, subCancel := context.WithCancel(ctx)
	defer subCancel()
	sub := ctrl.Subscribe(subCtx)
	<-sub

	// 1. HotkeyTranslate full path.
	if err := ctrl.StartRecording(ctx, domain.HotkeyTranslate); err != nil {
		t.Fatalf("StartRecording translate: %v", err)
	}
	if err := ctrl.StopRecording(ctx); err != nil {
		t.Fatalf("StopRecording translate: %v", err)
	}
	waitForSnapshot(t, sub, func(s domain.AppSnapshot) bool {
		return s.Capsule.Phase == domain.CapsuleIdle
	})
	if len(native.injections) != 1 || native.injections[0].Text != "早上好" {
		t.Fatalf("expected translated injection, got %+v", native.injections)
	}

	// 2. Cancel during listening discards buffer.
	if err := ctrl.StartRecording(ctx, domain.HotkeyPTT); err != nil {
		t.Fatalf("StartRecording cancel-listening: %v", err)
	}
	if err := ctrl.CancelRecording(ctx); err != nil {
		t.Fatalf("CancelRecording listening: %v", err)
	}
	if ctrl.Snapshot().Capsule.Phase != domain.CapsuleCancelled {
		t.Fatalf("expected CapsuleCancelled, got %s", ctrl.Snapshot().Capsule.Phase)
	}

	// 3. Cancel during STT processing cancels cleanly and does not inject.
	blockSTT = true
	if err := ctrl.StartRecording(ctx, domain.HotkeyPTT); err != nil {
		t.Fatalf("StartRecording cancel-stt: %v", err)
	}
	if err := ctrl.StopRecording(ctx); err != nil {
		t.Fatalf("StopRecording cancel-stt: %v", err)
	}
	<-sttStarted
	if err := ctrl.CancelRecording(ctx); err != nil {
		t.Fatalf("CancelRecording stt: %v", err)
	}
	if ctrl.Snapshot().Capsule.Phase != domain.CapsuleCancelled {
		t.Fatalf("expected CapsuleCancelled after cancelling STT, got %s", ctrl.Snapshot().Capsule.Phase)
	}
	close(sttBlock)
	time.Sleep(20 * time.Millisecond)
	if len(native.injections) != 1 {
		t.Fatalf("cancelled run must not inject, got %d injections", len(native.injections))
	}
}

func TestAskStreamingActionsAndTargetChanged(t *testing.T) {
	ctx := context.Background()
	store, err := storage.NewSQLiteStore(":memory:")
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	defer store.Close()

	native := &fakeNative{
		activeApp: domain.ActiveAppContext{BundleID: "com.apple.TextEdit", AppName: "TextEdit", ProcessID: 42},
		selected:  "original selection",
	}

	llmClient := newTestLLMClient(&fakeSecrets{}, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"Streamed \"}}]}\n\n")
		_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"answer.\"}}]}\n\n")
		_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
	})

	ctrl := NewController(Deps{
		Store:  store,
		Native: native,
		LLM:    llmClient,
	})
	settings := ctrl.Snapshot().Settings
	settings.UseSelectedText = true
	settings.LLM = domain.LLMConfig{Provider: "ollama", BaseURL: "http://localhost:11434/v1", Model: "llama3"}
	if err := ctrl.UpdateSettings(ctx, settings); err != nil {
		t.Fatalf("UpdateSettings: %v", err)
	}

	subCtx, subCancel := context.WithCancel(ctx)
	defer subCancel()
	sub := ctrl.Subscribe(subCtx)
	<-sub

	if err := ctrl.OpenAsk(ctx); err != nil {
		t.Fatalf("OpenAsk: %v", err)
	}
	askSnap := ctrl.Snapshot().Ask
	if askSnap == nil || askSnap.Target.SelectedText != "original selection" || askSnap.Phase != domain.AskReady {
		t.Fatalf("unexpected Ask session on open: %+v", askSnap)
	}

	if err := ctrl.SubmitAsk(ctx, askSnap.ID, "Rewrite this"); err != nil {
		t.Fatalf("SubmitAsk: %v", err)
	}

	doneSnap := waitForSnapshot(t, sub, func(s domain.AppSnapshot) bool {
		return s.Ask != nil && s.Ask.Phase == domain.AskComplete
	})
	if len(doneSnap.Ask.Messages) != 2 || doneSnap.Ask.Messages[1].Text != "Streamed answer." {
		t.Fatalf("unexpected Ask messages: %+v", doneSnap.Ask.Messages)
	}
	assistantID := doneSnap.Ask.Messages[1].ID

	// AskReplace passes target and succeeds.
	res, err := ctrl.ExecuteAskAction(ctx, domain.AskActionRequest{
		SessionID: askSnap.ID,
		MessageID: assistantID,
		Action:    domain.AskReplace,
	})
	if err != nil || res.Status != domain.OutputInserted {
		t.Fatalf("ExecuteAskAction AskReplace: res=%+v err=%v", res, err)
	}
	if native.injections[0].Mode != domain.InjectReplaceSelection || native.injections[0].Target.ProcessID != 42 {
		t.Fatalf("expected captured target used for injection: %+v", native.injections[0])
	}

	// Simulate target changed -> ErrTargetChanged passed through & UI offered AskCopy.
	native.mu.Lock()
	native.injectErr = domain.ErrTargetChanged
	native.mu.Unlock()

	_, err = ctrl.ExecuteAskAction(ctx, domain.AskActionRequest{
		SessionID: askSnap.ID,
		MessageID: assistantID,
		Action:    domain.AskInsert,
	})
	if !errors.Is(err, domain.ErrTargetChanged) {
		t.Fatalf("expected ErrTargetChanged, got %v", err)
	}
	afterTargetErr := ctrl.Snapshot().Ask
	if afterTargetErr.Status.Key != "ask.targetChanged" || len(afterTargetErr.Actions) != 1 || afterTargetErr.Actions[0] != domain.AskCopy {
		t.Fatalf("expected AskCopy fallback offered, got %+v", afterTargetErr)
	}

	// AskCopy writes clipboard.
	copyRes, err := ctrl.ExecuteAskAction(ctx, domain.AskActionRequest{
		SessionID: askSnap.ID,
		MessageID: assistantID,
		Action:    domain.AskCopy,
	})
	if err != nil || copyRes.Status != domain.OutputCopied || native.clipboard != "Streamed answer." {
		t.Fatalf("AskCopy failed: res=%+v err=%v clip=%q", copyRes, err, native.clipboard)
	}

	// CloseAsk clears session and leaves history untouched.
	if err := ctrl.CloseAsk(ctx, askSnap.ID); err != nil {
		t.Fatalf("CloseAsk: %v", err)
	}
	if ctrl.Snapshot().Ask != nil {
		t.Fatal("expected Snapshot.Ask == nil after CloseAsk")
	}
	page, _ := ctrl.SearchHistory(ctx, domain.HistoryQuery{})
	if page.Total != 0 {
		t.Fatalf("Ask must not write history, got %d entries", page.Total)
	}
}

func TestSlowSubscriberDoesNotBlockAndReceivesLatest(t *testing.T) {
	ctx := context.Background()
	store, err := storage.NewSQLiteStore(":memory:")
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	defer store.Close()

	ctrl := NewController(Deps{Store: store})

	slowCtx, slowCancel := context.WithCancel(ctx)
	defer slowCancel()
	slowCh := ctrl.Subscribe(slowCtx)
	<-slowCh // drain initial only; then stop reading while publisher fires 20 updates.

	for i := 0; i < 20; i++ {
		if _, err := ctrl.CreateDictionaryEntry(ctx, domain.DictionaryEntry{
			Word: fmt.Sprintf("word-%d", i),
		}); err != nil {
			t.Fatalf("CreateDictionaryEntry %d: %v", i, err)
		}
	}

	latest := ctrl.Snapshot()
	select {
	case got := <-slowCh:
		if got.Revision != latest.Revision || got.LibraryRevision != latest.LibraryRevision {
			t.Fatalf("slow subscriber got stale revision=%d lib=%d, want %d/%d", got.Revision, got.LibraryRevision, latest.Revision, latest.LibraryRevision)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out reading coalesced snapshot")
	}

	// Cancel subscription closes channel.
	slowCancel()
	select {
	case _, ok := <-slowCh:
		if ok {
			t.Fatal("expected subscription channel closed on context cancel")
		}
	case <-time.After(time.Second):
		t.Fatal("subscription channel did not close on context cancel")
	}
}

func TestSettingsRollbackCredentialsPermissionsAndLibraryRevision(t *testing.T) {
	ctx := context.Background()
	store, err := storage.NewSQLiteStore(":memory:")
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	defer store.Close()

	hotkeys := newFakeHotkeys()
	hotkeys.updateEr = errors.New("hotkey conflict")
	secrets := &fakeSecrets{}
	native := &fakeNative{perms: domain.PermissionStatus{Microphone: domain.PermissionNotDetermined}}
	var loginChanges []bool

	ctrl := NewController(Deps{
		Store:   store,
		Secrets: secrets,
		Hotkeys: hotkeys,
		Native:  native,
		OnOpenAtLoginChanged: func(enabled bool) error {
			loginChanges = append(loginChanges, enabled)
			return nil
		},
	})

	// Hotkey update failure rolls back persisted settings.
	bad := ctrl.Snapshot().Settings
	bad.Hotkeys.Bindings = []domain.HotkeyBinding{{Mode: domain.HotkeyPTT, Key: "KeyA"}}
	if err := ctrl.UpdateSettings(ctx, bad); err == nil {
		t.Fatal("expected UpdateSettings to fail on hotkey conflict")
	}
	if len(ctrl.Snapshot().Settings.Hotkeys.Bindings) != 1 || ctrl.Snapshot().Settings.Hotkeys.Bindings[0].Key != "" {
		t.Fatal("expected settings rolled back after hotkey error")
	}

	// Clear hotkey error and test OnOpenAtLoginChanged + SetLanguage/SetTheme.
	hotkeys.mu.Lock()
	hotkeys.updateEr = nil
	hotkeys.mu.Unlock()
	good := ctrl.Snapshot().Settings
	good.OpenAtLogin = true
	if err := ctrl.UpdateSettings(ctx, good); err != nil {
		t.Fatalf("UpdateSettings: %v", err)
	}
	if len(loginChanges) != 1 || !loginChanges[0] {
		t.Fatalf("expected OnOpenAtLoginChanged(true), got %v", loginChanges)
	}
	if err := ctrl.SetLanguage(ctx, domain.LanguageChinese); err != nil {
		t.Fatalf("SetLanguage: %v", err)
	}
	if err := ctrl.SetTheme(ctx, domain.ThemeDark); err != nil {
		t.Fatalf("SetTheme: %v", err)
	}
	if ctrl.Snapshot().Settings.Language != domain.LanguageChinese || ctrl.Snapshot().Settings.Theme != domain.ThemeDark {
		t.Fatalf("unexpected settings after SetLanguage/SetTheme: %+v", ctrl.Snapshot().Settings)
	}

	// Credentials.
	has, err := ctrl.HasCredential(ctx, "k1")
	if err != nil || has {
		t.Fatalf("expected HasCredential=false, got %v err=%v", has, err)
	}
	if err := ctrl.SetCredential(ctx, "k1", []byte("secret")); err != nil {
		t.Fatalf("SetCredential: %v", err)
	}
	has, _ = ctrl.HasCredential(ctx, "k1")
	if !has {
		t.Fatal("expected HasCredential=true after SetCredential")
	}
	if err := ctrl.DeleteCredential(ctx, "k1"); err != nil {
		t.Fatalf("DeleteCredential: %v", err)
	}
	has, _ = ctrl.HasCredential(ctx, "k1")
	if has {
		t.Fatal("expected HasCredential=false after DeleteCredential")
	}

	// Permissions.
	state, err := ctrl.RequestPermission(ctx, domain.PermissionMicrophone)
	if err != nil || state != domain.PermissionGranted || ctrl.Snapshot().Permissions.Microphone != domain.PermissionGranted {
		t.Fatalf("RequestPermission: state=%s err=%v snap=%+v", state, err, ctrl.Snapshot().Permissions)
	}

	// ImportDictionary preview=true does NOT bump LibraryRevision; preview=false DOES.
	revBefore := ctrl.Snapshot().LibraryRevision
	if _, err := ctrl.ImportDictionary(ctx, domain.DictionaryTXT, strings.NewReader("Alpha\nBeta\n"), true); err != nil {
		t.Fatalf("ImportDictionary preview: %v", err)
	}
	if ctrl.Snapshot().LibraryRevision != revBefore {
		t.Fatal("preview import must not bump LibraryRevision")
	}
	if _, err := ctrl.ImportDictionary(ctx, domain.DictionaryTXT, strings.NewReader("Alpha\nBeta\n"), false); err != nil {
		t.Fatalf("ImportDictionary commit: %v", err)
	}
	if ctrl.Snapshot().LibraryRevision != revBefore+1 {
		t.Fatalf("commit import must bump LibraryRevision, got %d want %d", ctrl.Snapshot().LibraryRevision, revBefore+1)
	}
}

func TestCapsuleErrorAndCancelAutoDismissToIdle(t *testing.T) {
	ctx := context.Background()
	store, err := storage.NewSQLiteStore(":memory:")
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	defer store.Close()
	audio := &fakeAudio{startErr: errors.New("no microphone")}

	ctrl := NewController(Deps{
		Store:            store,
		Audio:            audio,
		ErrorResetDelay:  40 * time.Millisecond,
		CancelResetDelay: 40 * time.Millisecond,
	})
	defer ctrl.Stop(ctx)

	subCtx, subCancel := context.WithCancel(ctx)
	defer subCancel()
	sub := ctrl.Subscribe(subCtx)
	<-sub

	// Audio start error transitions to CapsuleError, then auto-dismisses to CapsuleIdle.
	if err := ctrl.StartRecording(ctx, domain.HotkeyPTT); err == nil {
		t.Fatal("expected StartRecording error")
	}
	waitForSnapshot(t, sub, func(s domain.AppSnapshot) bool {
		return s.Capsule.Phase == domain.CapsuleError
	})
	waitForSnapshot(t, sub, func(s domain.AppSnapshot) bool {
		return s.Capsule.Phase == domain.CapsuleIdle
	})

	// CancelRecording transitions to CapsuleCancelled, then auto-dismisses to CapsuleIdle.
	audio.startErr = nil
	if err := ctrl.StartRecording(ctx, domain.HotkeyPTT); err != nil {
		t.Fatalf("StartRecording: %v", err)
	}
	waitForSnapshot(t, sub, func(s domain.AppSnapshot) bool {
		return s.Capsule.Phase == domain.CapsuleListening
	})
	if err := ctrl.CancelRecording(ctx); err != nil {
		t.Fatalf("CancelRecording: %v", err)
	}
	waitForSnapshot(t, sub, func(s domain.AppSnapshot) bool {
		return s.Capsule.Phase == domain.CapsuleCancelled
	})
	waitForSnapshot(t, sub, func(s domain.AppSnapshot) bool {
		return s.Capsule.Phase == domain.CapsuleIdle
	})
}
