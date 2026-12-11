package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	mygoui "github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/i18n"
	"github.com/ybbapp/mypeless/internal/llm"
	"github.com/ybbapp/mypeless/internal/native"
	"github.com/ybbapp/mypeless/internal/pipeline"
	"github.com/ybbapp/mypeless/internal/storage"
	"github.com/ybbapp/mypeless/internal/stt"
	"github.com/ybbapp/mypeless/internal/ui"
	"github.com/ybbapp/mypeless/internal/ui/overlay"
)

const (
	editorSelection    = "private draft fragment"
	rawDictation       = "let us ship my pell ess"
	correctedDictation = "let us ship Mypeless"
	polishedDictation  = "Let's ship Mypeless."
)

type integrationAudio struct {
	domain.AudioRecorder
	levels chan float32
}

func (*integrationAudio) Start(context.Context, domain.RecordingOptions) error { return nil }
func (*integrationAudio) Stop(context.Context) (domain.AudioBuffer, error) {
	// The pipeline filters out silent recordings before calling STT.
	samples := make([]float32, 16000)
	for i := range samples {
		samples[i] = 0.25
		if i%2 != 0 {
			samples[i] = -0.25
		}
	}
	return domain.AudioBuffer{
		Format:  domain.AudioFormat{SampleRate: 16000, Channels: 1},
		Samples: samples, Duration: time.Second,
	}, nil
}
func (a *integrationAudio) LevelsChannel() <-chan float32                           { return a.levels }
func (*integrationAudio) ListDevices(context.Context) ([]domain.AudioDevice, error) { return nil, nil }

type integrationHotkeys struct {
	domain.HotkeyManager
	events   chan domain.HotkeyEvent
	startErr error
}

func (h *integrationHotkeys) Start(context.Context, domain.HotkeyConfig) error { return h.startErr }
func (h *integrationHotkeys) Stop(context.Context) error                       { close(h.events); return nil }
func (h *integrationHotkeys) Events() <-chan domain.HotkeyEvent                { return h.events }

type integrationDesktop struct {
	domain.NativeBridge
	target     domain.ActiveAppContext
	changed    atomic.Bool
	injections chan domain.InjectionRequest
	clipboard  chan string
}

func (d *integrationDesktop) ActiveApp(context.Context) (domain.ActiveAppContext, error) {
	return d.target, nil
}
func (d *integrationDesktop) SelectedText(_ context.Context, target domain.ActiveAppContext) (string, error) {
	if target != d.target {
		return "", domain.ErrTargetChanged
	}
	return editorSelection, nil
}
func (*integrationDesktop) Permissions(context.Context) (domain.PermissionStatus, error) {
	return domain.PermissionStatus{
		Microphone: domain.PermissionGranted, Accessibility: domain.PermissionGranted,
		InputMonitoring: domain.PermissionGranted, SpeechRecognition: domain.PermissionGranted,
	}, nil
}
func (d *integrationDesktop) InjectText(_ context.Context, req domain.InjectionRequest) (domain.InjectionResult, error) {
	if d.changed.Load() {
		return domain.InjectionResult{Status: domain.OutputFailed}, domain.ErrTargetChanged
	}
	d.injections <- req
	return domain.InjectionResult{Status: domain.OutputInserted}, nil
}
func (d *integrationDesktop) ClipboardWrite(_ context.Context, text string) error {
	d.clipboard <- text
	return nil
}

type integrationTransport func(*http.Request) (*http.Response, error)

func (f integrationTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	defer req.Body.Close()
	if req.Method != http.MethodPost || req.URL.Host != "providers.example" || req.Header.Get("Authorization") != "Bearer test-key" {
		return nil, fmt.Errorf("unexpected provider request: %s %s", req.Method, req.URL)
	}
	return f(req)
}

func integrationResponse(contentType string, body io.ReadCloser) *http.Response {
	return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {contentType}}, Body: body}
}

func integrationJSON(body string) *http.Response {
	return integrationResponse("application/json", io.NopCloser(strings.NewReader(body)))
}

func requireRequestBody(req *http.Request, expected ...string) error {
	var payload struct {
		Messages []struct{ Content string }
	}
	if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
		return err
	}
	var contents []string
	for _, message := range payload.Messages {
		contents = append(contents, message.Content)
	}
	body := strings.Join(contents, "\n")
	for _, want := range expected {
		if !strings.Contains(body, want) {
			return fmt.Errorf("provider prompt is missing %q", want)
		}
	}
	return nil
}

type integrationApp struct {
	ctx     context.Context
	store   *storage.SQLiteStore
	ctrl    *pipeline.Controller
	audio   *integrationAudio
	hotkeys *integrationHotkeys
	desktop *integrationDesktop
}

func newIntegrationApp(t *testing.T, transport integrationTransport) integrationApp {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	store, err := storage.NewSQLiteStore(":memory:")
	mustSucceed(t, err)
	t.Cleanup(func() { mustSucceed(t, store.Close()) })
	secrets := native.NewMemorySecretStore()
	mustSucceed(t, secrets.Set(ctx, "provider", []byte("test-key")))
	settings := domain.DefaultSettings()
	settings.OnboardingComplete = true
	settings.AutoPolish = true
	settings.UseSelectedText = true
	settings.STT = domain.STTConfig{
		Provider: domain.STTOpenAI, BaseURL: "https://providers.example/v1", CredentialKey: "provider",
	}
	settings.LLM = domain.LLMConfig{
		Provider: "openai", Model: "test-model", BaseURL: "https://providers.example/v1", CredentialKey: "provider",
	}
	mustSucceed(t, store.SaveSettings(ctx, settings))
	audio := &integrationAudio{levels: make(chan float32, 8)}
	hotkeys := &integrationHotkeys{events: make(chan domain.HotkeyEvent, 8)}
	desktop := &integrationDesktop{
		target: domain.ActiveAppContext{
			BundleID: "test.editor", AppName: "Test Editor", ProcessID: 42, TargetToken: "editor-focus",
		},
		injections: make(chan domain.InjectionRequest, 8), clipboard: make(chan string, 8),
	}
	client := &http.Client{Transport: transport}
	ctrl := pipeline.NewController(pipeline.Deps{
		Store: store, Secrets: secrets, Audio: audio, Hotkeys: hotkeys, Native: desktop,
		STT:               stt.NewRegistry(secrets, stt.WithHTTPClient(client)),
		LLM:               llm.NewOpenAIClient(secrets, llm.WithHTTPClient(client)),
		SuccessResetDelay: time.Hour,
	})
	t.Cleanup(func() {
		shutdown, finish := context.WithTimeout(context.Background(), 3*time.Second)
		defer finish()
		mustSucceed(t, ctrl.Stop(shutdown))
	})
	return integrationApp{ctx: ctx, store: store, ctrl: ctrl, audio: audio, hotkeys: hotkeys, desktop: desktop}
}

func TestDictationIntegration(t *testing.T) {
	app := newIntegrationApp(t, func(req *http.Request) (*http.Response, error) {
		switch req.URL.Path {
		case "/v1/audio/transcriptions":
			form, err := req.MultipartReader()
			if err != nil {
				return nil, err
			}
			part, err := form.NextPart()
			if err != nil {
				return nil, err
			}
			header := make([]byte, 12)
			if _, err := io.ReadFull(part, header); err != nil {
				return nil, err
			}
			if part.FormName() != "file" || string(header[:4]) != "RIFF" || string(header[8:]) != "WAVE" {
				return nil, errors.New("STT did not receive a WAV recording")
			}
			return integrationJSON(`{"text":"` + rawDictation + `","language":"en"}`), nil
		case "/v1/chat/completions":
			if err := requireRequestBody(req, correctedDictation); err != nil {
				return nil, err
			}
			return integrationJSON(`{"choices":[{"message":{"content":"` + polishedDictation + `"}}]}`), nil
		default:
			return nil, fmt.Errorf("unexpected provider route %s", req.URL.Path)
		}
	})
	_, err := app.ctrl.CreateCorrection(app.ctx, domain.CorrectionRule{
		Pattern: "my pell ess", Replacement: "Mypeless", Enabled: true,
	})
	mustSucceed(t, err)
	mustSucceed(t, app.ctrl.Start(app.ctx))

	tr := &i18n.Translator{}
	mainView := mygoui.NewTester(ui.NewMainView(app.ctrl, tr, ui.MainViewOptions{
		InitialPage: ui.PageHistory, PermissionService: ui.NewControllerPermissionService(app.ctrl),
	}), 980, 680)
	capsule := mygoui.NewTester(overlay.NewCapsuleView(app.ctrl, tr), 320, 64)
	if mainView.HasText(polishedDictation) || capsule.HasText("Cancel recording") {
		t.Fatal("expected empty history and idle capsule")
	}

	initial := app.ctrl.Snapshot()
	app.hotkeys.events <- domain.HotkeyEvent{Type: domain.HotkeyPress, Mode: domain.HotkeyPTT}
	waitForIntegration(t, "listening capsule", capsule, func() bool {
		return capsule.HasText("Cancel recording")
	})
	app.audio.levels <- 0.65
	waitForIntegration(t, "published waveform", capsule, func() bool {
		levels := app.ctrl.Snapshot().Capsule.Levels
		return reflect.DeepEqual(levels, []float32{0.65})
	})
	capsule.Advance(120 * time.Millisecond)
	app.hotkeys.events <- domain.HotkeyEvent{Type: domain.HotkeyRelease, Mode: domain.HotkeyPTT}

	waitForIntegration(t, "new history row in the main view", mainView, func() bool {
		return mainView.HasText(polishedDictation)
	})
	waitForIntegration(t, "capsule completion", capsule, func() bool {
		return capsule.HasText("Done")
	})
	got := app.ctrl.Snapshot()
	if got.Capsule.Phase != domain.CapsuleSuccess || got.LibraryRevision != initial.LibraryRevision+1 {
		t.Fatalf("unexpected completed snapshot: phase=%s library revision=%d", got.Capsule.Phase, got.LibraryRevision)
	}
	injected := receiveIntegration(t, app.desktop.injections)
	if injected.Text != polishedDictation || injected.Mode != domain.InjectAtCursor || injected.Target.TargetToken != app.desktop.target.TargetToken {
		t.Fatalf("unexpected dictation output: %+v", injected)
	}
	history, err := app.store.SearchHistory(app.ctx, domain.HistoryQuery{})
	mustSucceed(t, err)
	if history.Total != 1 || len(history.Entries) != 1 {
		t.Fatalf("expected one history row, got %+v", history)
	}
	row := history.Entries[0]
	if row.RawText != rawDictation || row.ProcessedText != polishedDictation ||
		row.OutputStatus != domain.OutputInserted || row.BundleID != app.desktop.target.BundleID ||
		strings.Contains(fmt.Sprint(row), editorSelection) {
		t.Fatalf("unexpected stored dictation: %+v", row)
	}
}

func TestAskIntegration(t *testing.T) {
	finishAnswer := make(chan struct{})
	app := newIntegrationApp(t, func(req *http.Request) (*http.Response, error) {
		if req.URL.Path != "/v1/chat/completions" {
			return nil, fmt.Errorf("unexpected Ask route %s", req.URL.Path)
		}
		if err := requireRequestBody(req, editorSelection, "Rewrite this draft"); err != nil {
			return nil, err
		}
		reader, writer := io.Pipe()
		go func() {
			defer writer.Close()
			_, _ = io.WriteString(writer, "data: {\"choices\":[{\"delta\":{\"content\":\"A clearer\"}}]}\n\n")
			select {
			case <-finishAnswer:
				_, _ = io.WriteString(writer, "data: {\"choices\":[{\"delta\":{\"content\":\" draft.\"}}]}\n\ndata: [DONE]\n\n")
			case <-req.Context().Done():
			}
		}()
		return integrationResponse("text/event-stream", reader), nil
	})
	mustSucceed(t, app.ctrl.Start(app.ctx))
	view := mygoui.NewTester(overlay.NewAskView(app.ctrl, &i18n.Translator{}), 480, 520)
	mustSucceed(t, app.ctrl.OpenAsk(app.ctx))
	session := app.ctrl.Snapshot().Ask
	wantTarget := app.desktop.target
	wantTarget.SelectedText = editorSelection
	if session == nil || session.Target != wantTarget {
		t.Fatalf("incorrect Ask target: %+v", session)
	}
	waitForIntegration(t, "Ask target in the panel", view, func() bool {
		return view.HasText("Test Editor") && view.HasText("Using selected text")
	})

	mustSucceed(t, app.ctrl.SubmitAsk(app.ctx, session.ID, "Rewrite this draft"))
	waitForIntegration(t, "first SSE delta", view, func() bool {
		return app.ctrl.Snapshot().Ask.Phase == domain.AskStreaming && view.HasText("A clearer")
	})
	close(finishAnswer)
	waitForIntegration(t, "finished answer and action buttons", view, func() bool {
		return view.HasText("A clearer draft.") && view.HasText("Replace selection")
	})

	ask := app.ctrl.Snapshot().Ask
	request := domain.AskActionRequest{
		SessionID: "stale-session", MessageID: ask.Messages[1].ID, Action: domain.AskReplace,
	}
	if _, err := app.ctrl.ExecuteAskAction(app.ctx, request); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("stale session returned %v, want ErrNotFound", err)
	}
	request.SessionID = ask.ID
	request.MessageID = ask.Messages[0].ID
	if _, err := app.ctrl.ExecuteAskAction(app.ctx, request); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("user message returned %v, want ErrNotFound", err)
	}

	mustSucceed(t, view.Click("Replace selection"))
	replaced := receiveIntegration(t, app.desktop.injections)
	if replaced.Target != wantTarget || replaced.Text != "A clearer draft." || replaced.Mode != domain.InjectReplaceSelection {
		t.Fatalf("unexpected replacement: %+v", replaced)
	}

	app.desktop.changed.Store(true)
	mustSucceed(t, view.Click("Replace selection"))
	waitForIntegration(t, "Ask copy fallback", view, func() bool {
		ask := app.ctrl.Snapshot().Ask
		return reflect.DeepEqual(ask.Actions, []domain.AskAction{domain.AskCopy}) &&
			view.HasText("The original app or selection has changed.") && !view.HasText("Replace selection")
	})
	mustSucceed(t, view.Click("Copy"))
	if copied := receiveIntegration(t, app.desktop.clipboard); copied != replaced.Text {
		t.Fatalf("copied %q, want %q", copied, replaced.Text)
	}
	history, err := app.store.SearchHistory(app.ctx, domain.HistoryQuery{})
	mustSucceed(t, err)
	if history.Total != 0 {
		t.Fatalf("Ask leaked into history: %+v", history)
	}
}

func TestControllerStopsAfterHotkeyPermissionFailure(t *testing.T) {
	app := newIntegrationApp(t, func(req *http.Request) (*http.Response, error) {
		return nil, fmt.Errorf("unexpected provider request %s", req.URL)
	})
	app.hotkeys.startErr = domain.ErrPermissionRequired
	if err := app.ctrl.Start(app.ctx); !errors.Is(err, domain.ErrPermissionRequired) {
		t.Fatalf("start returned %v, want permission error", err)
	}
	mustSucceed(t, app.ctrl.StartRecording(app.ctx, domain.HotkeyPTT))
	mustSucceed(t, app.ctrl.Stop(app.ctx))
	if phase := app.ctrl.Snapshot().Capsule.Phase; phase != domain.CapsuleCancelled {
		t.Fatalf("recording survived shutdown: %s", phase)
	}
	app.hotkeys.startErr = nil
	mustSucceed(t, app.ctrl.Start(app.ctx))
}

func mustSucceed(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func waitForIntegration(t *testing.T, description string, view *mygoui.Tester, ready func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		view.Frame()
		if ready() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("waiting for %s, view text: %q", description, view.Texts())
}

func receiveIntegration[T any](t *testing.T, events <-chan T) T {
	t.Helper()
	select {
	case value := <-events:
		return value
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for native action")
		var zero T
		return zero
	}
}
