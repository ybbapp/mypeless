package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"

	mygoui "github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/buildinfo"
	"github.com/ybbapp/mypeless/internal/cli"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/i18n"
	"github.com/ybbapp/mypeless/internal/llm"
	"github.com/ybbapp/mypeless/internal/native"
	"github.com/ybbapp/mypeless/internal/pipeline"
	"github.com/ybbapp/mypeless/internal/storage"
	"github.com/ybbapp/mypeless/internal/stt"
	cloudsync "github.com/ybbapp/mypeless/internal/sync"
	"github.com/ybbapp/mypeless/internal/ui"
	"github.com/ybbapp/mypeless/internal/ui/overlay"
)

const (
	editorSelection   = "private draft fragment"
	rawDictation      = "let us ship my pell ess"
	polishedDictation = "Let's ship Mypeless."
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
func (a *integrationAudio) LevelsChannel() <-chan float32 { return a.levels }
func (*integrationAudio) ListDevices(context.Context) ([]domain.AudioDevice, error) {
	return []domain.AudioDevice{{ID: "local", Default: true}}, nil
}

type integrationHotkeys struct {
	domain.HotkeyManager
	events   chan domain.HotkeyEvent
	startErr error
}

func (h *integrationHotkeys) Start(context.Context, domain.HotkeyConfig) error { return h.startErr }
func (h *integrationHotkeys) Stop(context.Context) error                       { close(h.events); return nil }
func (h *integrationHotkeys) Events() <-chan domain.HotkeyEvent                { return h.events }
func (*integrationHotkeys) SetPolishSkipEnabled(bool)                          {}

type integrationDesktop struct {
	domain.NativeBridge
	target     domain.ActiveAppContext
	injections chan domain.InjectionRequest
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
	d.injections <- req
	return domain.InjectionResult{Status: domain.OutputInserted}, nil
}

type integrationTransport func(*http.Request) (*http.Response, error)

func (f integrationTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Body != nil {
		defer req.Body.Close()
	}
	validMethod := req.Method == http.MethodPost || (req.Method == http.MethodGet && req.URL.Path == "/v1/models")
	if !validMethod || req.URL.Host != "providers.example" || req.Header.Get("Authorization") != "Bearer test-key" {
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
	secrets domain.SecretStore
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
		injections: make(chan domain.InjectionRequest, 8),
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
	return integrationApp{secrets: secrets, ctx: ctx, store: store, ctrl: ctrl, audio: audio, hotkeys: hotkeys, desktop: desktop}
}

func TestICloudSyncIntegration(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	root := t.TempDir()
	type mac struct {
		*pipeline.Controller
		store   *storage.SQLiteStore
		secrets domain.SecretStore
	}
	start := func() mac {
		store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "local.db"))
		mustSucceed(t, err)
		t.Cleanup(func() { mustSucceed(t, store.Close()) })
		secrets := native.NewMemorySecretStore()
		engine := cloudsync.NewEngine(store, cloudsync.NewFS(root), secrets)
		ctrl := pipeline.NewController(pipeline.Deps{Store: store, Secrets: secrets}, pipeline.WithSyncEngine(engine))
		t.Cleanup(func() { mustSucceed(t, ctrl.Stop(context.Background())) })
		updates := ctrl.Subscribe(ctx)
		mustSucceed(t, ctrl.Start(ctx))
		for {
			select {
			case snap, ok := <-updates:
				if !ok {
					t.Fatal("subscription ended before initial sync")
				}
				if snap.Sync.State == domain.SyncIdle {
					return mac{ctrl, store, secrets}
				}
			case <-ctx.Done():
				t.Fatalf("initial sync timed out: %s", ctrl.Snapshot().Sync.State)
			}
		}
	}
	record := func(device mac, text string) {
		_, err := device.store.CreateHistory(ctx, domain.HistoryEntry{RawText: text, AudioPath: "local.m4a"})
		mustSucceed(t, err)
	}
	history := func(device mac) []domain.HistoryEntry {
		page, err := device.SearchHistory(ctx, domain.HistoryQuery{})
		mustSucceed(t, err)
		return page.Entries
	}
	sender := start()
	mustSucceed(t, sender.SetTheme(ctx, domain.ThemeDark))
	record(sender, "first")
	pass := domain.RecoveryCode()
	mustSucceed(t, sender.SetSyncPassphrase(ctx, pass))
	mustSucceed(t, sender.SetCredential(ctx, "stt.openai", []byte("integration-key")))
	mustSucceed(t, sender.TriggerSyncNow(ctx))

	receiver := start()
	snap := receiver.Snapshot()
	if snap.Settings.Theme != domain.ThemeDark || snap.Sync.CredentialState != domain.CredentialSyncNeedsUnlock {
		t.Fatal("missing synced settings or locked credentials")
	}
	if entries := history(receiver); len(entries) != 1 || entries[0].RawText != "first" || entries[0].AudioPath != "" {
		t.Fatalf("unexpected synced history: %+v", entries)
	}
	if _, err := receiver.secrets.Get(ctx, "stt.openai"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatal("expected key to be absent before unlock")
	}
	mustSucceed(t, receiver.UnlockSyncSecrets(ctx, pass))
	key, err := receiver.secrets.Get(ctx, "stt.openai")
	mustSucceed(t, err)
	if string(key) != "integration-key" {
		t.Fatal("decrypted credential mismatch")
	}
	mustSucceed(t, receiver.SetSyncEnabled(ctx, false))
	mustSucceed(t, receiver.TriggerSyncNow(ctx))
	mustSucceed(t, sender.ClearHistory(ctx))
	mustSucceed(t, sender.TriggerSyncNow(ctx))
	record(receiver, "offline")
	if len(history(receiver)) != 2 {
		t.Fatal("expected two records in the old offline epoch")
	}
	mustSucceed(t, receiver.SetSyncEnabled(ctx, true))
	mustSucceed(t, receiver.TriggerSyncNow(ctx))
	if len(history(receiver)) != 0 {
		t.Fatal("old epoch survived clear")
	}
	record(receiver, "new")
	mustSucceed(t, receiver.TriggerSyncNow(ctx))
	mustSucceed(t, sender.TriggerSyncNow(ctx))
	if entries := history(sender); len(entries) != 1 || entries[0].RawText != "new" || entries[0].AudioPath != "" {
		t.Fatalf("unexpected history after clear: %+v", entries)
	}
}

func TestDictationIntegration(t *testing.T) {
	app := newIntegrationApp(t, func(req *http.Request) (*http.Response, error) {
		switch req.URL.Path {
		case "/v1/models":
			return integrationJSON(`{"data":[{"id":"default-model"}]}`), nil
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
			if err := requireRequestBody(req, rawDictation); err != nil {
				return nil, err
			}
			return integrationJSON(`{"choices":[{"message":{"content":"` + polishedDictation + `"}}]}`), nil
		default:
			return nil, fmt.Errorf("unexpected provider route %s", req.URL.Path)
		}
	})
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

func TestSetupOnlineNativeReview(t *testing.T) {
	for _, fail := range []bool{false, true} {
		t.Run(fmt.Sprintf("failure=%t", fail), func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			app := newIntegrationApp(t, func(req *http.Request) (*http.Response, error) {
				if fail {
					return nil, errors.New("offline")
				}
				return integrationJSON("{}"), nil
			})
			path := filepath.Join(t.TempDir(), "settings.db")
			server, err := cli.Listen(path)
			mustSucceed(t, err)
			t.Cleanup(server.Close)
			d := &desktopSetup{ctrl: app.ctrl, store: app.store, secrets: app.secrets, manager: stt.NewOMLXManager(app.secrets), executable: "/Applications/Mypeless.app/Contents/MacOS/Mypeless"}
			wantLogPath := filepath.Join(buildinfo.DefaultOMLXDir(home), "logs", "mypeless-managed.log")
			if got := d.manager.ManagedLogPath(); got != wantLogPath {
				t.Fatalf("ManagedLogPath() = %q, want %q", got, wantLogPath)
			}
			t.Cleanup(d.manager.Close)
			d.SetupCoordinator, err = cli.NewSetupCoordinator(path, d.snapshot)
			mustSucceed(t, err)
			server.Serve(app.ctx, cli.Desktop{Controller: app.ctrl, Store: app.store, Setup: d.SetupCoordinator, VerifiedOMLX: d.manager.VerifiedOMLX})
			prompt, err := d.SetupPrompt(app.ctx, domain.LanguageEnglish)
			mustSucceed(t, err)
			sid := regexp.MustCompile("[a-f0-9]{32}[.][a-f0-9]{32}").FindString(prompt)
			if sid == "" {
				t.Fatal("missing setup session")
			}
			call := func(action string, args ...string) string {
				t.Helper()
				var buf bytes.Buffer
				if cli.Run(app.ctx, cli.Options{}, append([]string{"setup", action, sid, "--json"}, args...), &buf, &buf) != 0 {
					t.Fatal(buf.String())
				}
				return buf.String()
			}
			before := app.ctrl.Snapshot().Settings
			var result struct{ Data domain.SetupPlan }
			mustSucceed(t, json.Unmarshal([]byte(call("plan", "--dry-run", "llm.provider=none", "stt.languages=en")), &result))
			id := result.Data.PlanID
			if !strings.Contains(call("submit", id), "waiting_user") || !reflect.DeepEqual(app.ctrl.Snapshot().Settings, before) {
				t.Fatal("submit bypassed review")
			}
			view := mygoui.NewTester(ui.NewMainView(app.ctrl, &i18n.Translator{}, ui.MainViewOptions{Setup: d, PermissionService: ui.NewControllerPermissionService(app.ctrl)}), 980, 680)
			waitForIntegration(t, "native review", view, func() bool { return view.HasText("Confirm and test") })
			mustSucceed(t, view.Click("Confirm and test"))
			waitForIntegration(t, "native result", view, func() bool {
				if fail {
					return view.HasText((&i18n.Translator{}).T(domain.LanguageEnglish, "setup.failed"))
				}
				return view.HasText("Settings saved and tested")
			})
			status := call("status")
			saved, err := app.store.LoadSettings(app.ctx)
			mustSucceed(t, err)
			if !reflect.DeepEqual(saved, app.ctrl.Snapshot().Settings) {
				t.Fatal("controller and database disagree")
			}
			if fail {
				if !strings.Contains(status, "rolled_back") || !reflect.DeepEqual(saved, before) {
					t.Fatal(status)
				}
			} else if !strings.Contains(status, "completed") || saved.AutoPolish || !reflect.DeepEqual(saved.STT.Languages, []string{"en"}) {
				t.Fatal(status)
			}
		})
	}
}

// Check the packaging order without a Developer ID or contacting Apple.
func TestMacArchivesIncludeNotarizedApp(t *testing.T) {
	script, err := os.ReadFile("scripts/package-macos.sh")
	if err != nil {
		t.Fatal(err)
	}
	remaining := string(script)
	for _, command := range []string{
		`notarytool submit "$notary_target"`,
		`stapler staple "$app"`,
		`stapler validate "$app"`,
	} {
		var found bool
		_, remaining, found = strings.Cut(remaining, command)
		if !found {
			t.Fatalf("missing or out-of-order packaging step %s", command)
		}
	}
	for _, archive := range []string{`-czf "$update_archive" Mypeless.app`, `ditto -c -k --sequesterRsrc --keepParent "$app"`} {
		if !strings.Contains(remaining, archive) {
			t.Errorf("archive must follow ticket validation: %s", archive)
		}
	}
}
