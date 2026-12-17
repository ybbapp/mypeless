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
		streamPhoneCaptions(updates, service)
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
