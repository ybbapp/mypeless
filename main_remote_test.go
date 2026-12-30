package main

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/phonemic"
)

type phoneController struct {
	domain.Controller
	command string
	err     error
}

func (ctrl *phoneController) StartRecording(_ context.Context, mode domain.HotkeyMode) error {
	ctrl.command = string(mode)
	return ctrl.err
}
func (ctrl *phoneController) StopRecording(context.Context) error { ctrl.command = "stop"; return nil }
func (ctrl *phoneController) CancelRecording(context.Context) error {
	ctrl.command = "cancel"
	return nil
}
func (ctrl *phoneController) SkipPolish(context.Context) error { ctrl.command = "skip"; return nil }

func TestPhoneDictation(t *testing.T) {
	ctrl := new(phoneController)
	run := phoneDictation(ctrl)
	for action, want := range map[domain.RemoteDictationAction]string{"start": "ptt", "stop": "stop", "cancel": "cancel", "skip-polish": "skip", "quick-commit": "stop"} {
		if err := run(t.Context(), action); err != nil || ctrl.command != want {
			t.Fatal(action, ctrl.command, err)
		}
	}
	ctrl.err = domain.ErrBusy
	if run(t.Context(), domain.RemoteStart) != domain.ErrBusy {
		t.Fatal("remote start lost busy rejection")
	}
	if run(t.Context(), "unknown") != domain.ErrInvalidConfig {
		t.Fatal("unexpected action")
	}
}

func TestStreamPhoneCaptionsForwardsPreparedChunkPulse(t *testing.T) {
	service := phonemic.NewService()
	defer service.Close()
	var sent []phonemic.CaptionUpdate
	trials := &trialRouter{send: func(u phonemic.CaptionUpdate) error {
		sent = append(sent, u)
		return nil
	}}
	updates := make(chan domain.AppSnapshot, 3)
	updates <- domain.AppSnapshot{Capsule: domain.CapsuleState{Phase: domain.CapsuleListening}}
	updates <- domain.AppSnapshot{Capsule: domain.CapsuleState{Phase: domain.CapsuleListening, PreparedChunks: 1, PreparedChunkPulse: 1}}
	updates <- domain.AppSnapshot{Capsule: domain.CapsuleState{Phase: domain.CapsuleListening, PreparedChunks: 1, PreparedChunkPulse: 2}}
	close(updates)
	streamPhoneCaptions(updates, service, trials)
	if len(sent) != 3 {
		t.Fatalf("expected 3 caption sends without dropping pulse increments, got %d: %+v", len(sent), sent)
	}
	if sent[1].PreparedChunks != 1 || sent[1].PreparedChunkPulse != 1 || sent[2].PreparedChunks != 1 || sent[2].PreparedChunkPulse != 2 {
		t.Fatalf("unexpected forwarded prepared chunk fields: %+v", sent)
	}
}

func TestPhoneRemoteSettings(t *testing.T) {
	service := phonemic.NewService()
	defer service.Close()
	for _, encoded := range []string{`{}`, `{"disablePhoneRemote":true}`, `{"disablePhoneRemote":false}`} {
		var snapshot domain.AppSnapshot
		if err := json.Unmarshal([]byte(encoded), &snapshot.Settings); err != nil {
			t.Fatal(err)
		}
		updates := make(chan domain.AppSnapshot, 1)
		updates <- snapshot
		close(updates)
		streamPhoneCaptions(updates, service, &trialRouter{send: service.SendCaption})
		if service.Snapshot().RemoteEnabled == (encoded == `{"disablePhoneRemote":true}`) {
			t.Fatal(encoded)
		}
	}
}

func TestIsVersionFlag(t *testing.T) {
	for _, args := range [][]string{{"-v"}, {"--version"}, {"version"}, {"--foo", "--version"}} {
		if !isVersionFlag(args) {
			t.Fatalf("expected isVersionFlag(%v) == true", args)
		}
	}
	for _, args := range [][]string{nil, {}, {"--help"}, {"run"}} {
		if isVersionFlag(args) {
			t.Fatalf("expected isVersionFlag(%v) == false", args)
		}
	}
}

func TestShouldShowMainWindowOnLaunch(t *testing.T) {
	if !shouldShowMainWindowOnLaunch(domain.Settings{OnboardingComplete: false, StartMinimized: true}) {
		t.Fatal("expected incomplete onboarding to launch main window in foreground even when StartMinimized is true")
	}
	if !shouldShowMainWindowOnLaunch(domain.Settings{OnboardingComplete: true, StartMinimized: false}) {
		t.Fatal("expected completed onboarding with StartMinimized=false to show main window")
	}
	if shouldShowMainWindowOnLaunch(domain.Settings{OnboardingComplete: true, StartMinimized: true}) {
		t.Fatal("expected completed onboarding with StartMinimized=true to stay minimized")
	}
}

func TestCLIInvocationPreservesDesktopLaunch(t *testing.T) {
	for _, args := range [][]string{nil, {}, {"-psn_0_1234"}, {"-NSDocumentRevisionsDebugMode", "YES"}, {"-AppleLanguages", "(zh-Hans)"}} {
		if isCLIInvocation(args) {
			t.Errorf("normal macOS launch routed to CLI: %q", args)
		}
	}
	for _, args := range [][]string{{"--json", "doctor"}, {"schema"}, {"unknown"}, {"-h"}, {"config", "get", "theme"}} {
		if !isCLIInvocation(args) {
			t.Errorf("command would launch UI: %q", args)
		}
	}
}

func TestTrialReservesRecorderAgainstRemoteStart(t *testing.T) {
	app := newIntegrationApp(t, func(*http.Request) (*http.Response, error) { return integrationJSON(`{"text":"trial only"}`), nil })
	mustSucceed(t, app.ctrl.Start(app.ctx))
	mustSucceed(t, enableShortcut(app.ctx, app.ctrl))
	healthy, err := probeShortcut(app.ctx, app.ctrl)
	mustSucceed(t, err)
	if !healthy || app.ctrl.Snapshot().Settings.GlobalDictation != domain.IntentEnabled {
		t.Fatal("shortcut unavailable")
	}
	stop := make(chan struct{})
	var previewed bool
	result, err := (trialRunner{app.ctrl}).RunTrial(app.ctx, app.ctrl.Snapshot().Settings.STT, "local", stop, func([]float32, string) {
		if previewed {
			return
		}
		previewed = true
		if phoneDictation(app.ctrl)(app.ctx, domain.RemoteStart) != domain.ErrBusy {
			t.Error("phone interrupted trial")
		}
		close(stop)
	})
	mustSucceed(t, err)
	if !previewed || result != "trial only" || len(app.desktop.injections) != 0 || app.ctrl.Snapshot().Capsule.Phase != domain.CapsuleIdle {
		t.Fatal(result)
	}
}
func TestMountedTrialOwnsCommandsAndCaptions(t *testing.T) {
	ctrl := new(phoneController)
	var updates []phonemic.CaptionUpdate
	var actions []domain.RemoteDictationAction
	released := false
	r := trialRouter{ordinary: phoneDictation(ctrl), reserve: func() (func(), error) { return func() { released = true }, nil }, send: func(update phonemic.CaptionUpdate) error { updates = append(updates, update); return nil }}
	latest := phonemic.CaptionUpdate{Phase: "idle", PartialText: "ordinary"}
	r.capsule(latest)
	send, release, err := r.mount(func(a domain.RemoteDictationAction) { actions = append(actions, a) })
	mustSucceed(t, err)
	for _, action := range []domain.RemoteDictationAction{domain.RemoteStart, domain.RemoteStop, domain.RemoteQuickCommit, domain.RemoteCancel} {
		mustSucceed(t, r.dispatch(t.Context(), action))
		if actions[len(actions)-1] != action {
			t.Fatal(actions)
		}
	}
	if r.dispatch(t.Context(), domain.RemoteSkipPolish) != domain.ErrBusy || ctrl.command != "" {
		t.Fatal(ctrl.command)
	}
	send("listening")
	latest.PartialText = "restored"
	r.capsule(latest)
	send("transcribing")
	send("idle")
	release()
	send("listening")
	r.capsule(latest)
	if !released || len(updates) != 6 || updates[5] != latest {
		t.Fatal(updates)
	}
	for i, phase := range []string{"idle", "listening", "transcribing", "idle"} {
		if updates[i+1] != (phonemic.CaptionUpdate{Phase: phase}) {
			t.Fatal(updates)
		}
	}
	mustSucceed(t, r.dispatch(t.Context(), domain.RemoteStart))
	if ctrl.command != "ptt" {
		t.Fatal(ctrl.command)
	}
}

func TestShortcutHealthPreservesLater(t *testing.T) {
	app := newIntegrationApp(t, func(*http.Request) (*http.Response, error) { t.Fatal("unexpected network"); return nil, nil })
	mustSucceed(t, app.ctrl.Start(app.ctx))
	mustSucceed(t, app.ctrl.EditSettings(app.ctx, func(cfg *domain.Settings) error { cfg.GlobalDictation = domain.IntentLater; return nil }))
	for range 2 {
		if ok, err := probeShortcut(app.ctx, app.ctrl); ok || err == nil || app.ctrl.Snapshot().Settings.GlobalDictation != domain.IntentLater {
			t.Fatal(ok, err)
		}
	}
	if err := retryShortcut(app.ctx, app.ctrl); err != domain.ErrPermissionRequired {
		t.Fatal(err)
	}
	mustSucceed(t, enableShortcut(app.ctx, app.ctrl))
	if app.ctrl.Snapshot().Settings.GlobalDictation != domain.IntentEnabled {
		t.Fatal("explicit enable lost")
	}
}
