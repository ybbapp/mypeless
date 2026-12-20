package ui

import (
	"context"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	mygoui "github.com/egoist/mygo/ui"
	"github.com/skip2/go-qrcode"
	"github.com/ybbapp/mypeless/internal/agentcli"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/i18n"
	"github.com/ybbapp/mypeless/internal/phonemic"
)

func advanceOnboardingSplash(t *testing.T, tt *mygoui.Tester) {
	t.Helper()
	tt.Advance(onboardingSplashDuration + 48*time.Millisecond)
}

func TestSplashPoseTimeline(t *testing.T) {
	opacity, scale, _ := splashPose(0)
	if opacity != 0 || scale >= 1 {
		t.Fatalf("splash should start faded and slightly small: opacity=%v scale=%v", opacity, scale)
	}
	opacity, scale, glow := splashPose(onboardingSplashIn + onboardingSplashHold/2)
	if opacity != 1 || scale != 1 || glow <= 1 {
		t.Fatalf("splash hold = opacity %v scale %v glow %v", opacity, scale, glow)
	}
	opacity, _, _ = splashPose(onboardingSplashDuration)
	if opacity != 0 {
		t.Fatalf("splash end opacity = %v, want 0", opacity)
	}
}

func TestOnboardingSplashSkipAndNoLanguagePicker(t *testing.T) {
	ctrl := newFakeController(false)
	tt := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, newTestOptions(ctrl, PageHome, nil)), 980, 680)

	waitFor(t, tt, "splash visible", func() bool {
		return tt.HasText("Mypeless") && tt.HasText("Click anywhere to continue") && !tt.HasText("Basic Permissions")
	})
	tt.Advance(400 * time.Millisecond)
	if tt.HasText("Basic Permissions") || tt.HasText("Choose your language") || tt.HasText("Welcome") {
		t.Fatalf("splash should still cover setup: %q", tt.Texts())
	}
	if err := tt.Click("Skip intro"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "permissions after skip", func() bool {
		return tt.HasText("Basic Permissions") &&
			!tt.HasText("Vocabulary") &&
			!tt.HasText("Click anywhere to continue") &&
			!tt.HasText("Choose your language") &&
			!tt.HasText("Welcome")
	})
	assertNoReactiveBugs(t, tt)
}

func TestOnboardingUILanguageMapping(t *testing.T) {
	cases := []struct {
		tag  string
		want domain.Language
	}{
		{tag: "zh", want: domain.LanguageChinese},
		{tag: "zh-Hans", want: domain.LanguageChinese},
		{tag: "zh-Hant", want: domain.LanguageChinese},
		{tag: "zh_CN", want: domain.LanguageChinese},
		{tag: "en", want: domain.LanguageEnglish},
		{tag: "en-US", want: domain.LanguageEnglish},
		{tag: "ja-JP", want: domain.LanguageEnglish},
		{tag: "fr-FR", want: domain.LanguageEnglish},
	}
	for _, tc := range cases {
		if got := domain.MatchUILanguage(tc.tag); got != tc.want {
			t.Errorf("MatchUILanguage(%q) = %q, want %q", tc.tag, got, tc.want)
		}
	}
	saved := domain.DefaultSettings()
	saved.Language = domain.LanguageEnglish
	if got := domain.ApplyInstallLanguage(saved, true, []string{"zh-CN"}); got.Language != domain.LanguageEnglish {
		t.Fatalf("saved language = %q", got.Language)
	}
	if got := i18n.DetectUILanguage(); got != domain.LanguageEnglish {
		t.Fatalf("headless detection = %q, want en", got)
	}
}

type trialFake struct{ *fakeController }

func (c trialFake) RunTrial(ctx context.Context, cfg domain.STTConfig, id string, stop <-chan struct{}, preview func([]float32, string)) (string, error) {
	preview([]float32{.4, .8}, "Tomorrow")
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case <-stop:
		return "Tomorrow at three", nil
	}
}

func TestOnboardingFlowAndSkip(t *testing.T) {
	ctrl := newFakeController(false)
	ctrl.snap.Permissions.Microphone = domain.PermissionNotDetermined
	ctrl.snap.Permissions.Accessibility = domain.PermissionDenied
	var clip []string
	tt := mygoui.NewTester(NewMainView(trialFake{ctrl}, &i18n.Translator{}, newTestOptions(ctrl, PageHome, &clip)), 980, 680)
	advanceOnboardingSplash(t, tt)
	if !tt.HasText("Accessibility") || tt.HasText("Input Monitoring") || !tt.HasText("Local Network") {
		t.Fatal(tt.Texts())
	}
	syncClick(t, tt, "Allow Microphone")
	waitFor(t, tt, "mic ready", func() bool { return tt.HasText("Try Dictation") })
	syncClick(t, tt, "Try Dictation")
	syncClick(t, tt, "Click or hold to speak")
	waitFor(t, tt, "preview", func() bool { return tt.HasExactText("Tomorrow") })
	syncClick(t, tt, "Stop and Transcribe")
	waitFor(t, tt, "result", func() bool { return tt.HasText("Tomorrow at three") })
	if len(clip) > 0 {
		t.Fatal(clip)
	}
	syncClick(t, tt, "Copy")
	if len(clip) != 1 || clip[0] != "Tomorrow at three" {
		t.Fatal(clip)
	}
	syncClick(t, tt, "Next")
	waitFor(t, tt, "copy fallback", func() bool { return tt.HasText("Copy Setup Instructions") && !tt.HasText("Start Guided Setup") })
	syncClick(t, tt, "Copy Setup Instructions")
	waitFor(t, tt, "home", func() bool {
		return tt.HasText("Current Configuration") && len(clip) == 2 && strings.Contains(clip[1], "--dry-run")
	})
	if tt.HasText("Permission setup") || !ctrl.Snapshot().Settings.OnboardingComplete {
		t.Fatal(tt.Texts())
	}
	assertNoReactiveBugs(t, tt)
}

func TestOnboardingLater(t *testing.T) {
	ctrl := newFakeController(false)
	ctrl.snap.Permissions.Microphone = domain.PermissionDenied
	tt := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, newTestOptions(ctrl, PageHome, nil)), 980, 680)
	advanceOnboardingSplash(t, tt)
	if tt.HasExactText("Allow") || !tt.HasText("Open System Settings") {
		t.Fatal(tt.Texts())
	}
	syncClick(t, tt, "Set Up Later")
	waitFor(t, tt, "home with reminder", func() bool {
		return tt.HasText("Current Configuration") && tt.HasText("Fix permissions") && !tt.HasText("Permission setup")
	})
	assertNoReactiveBugs(t, tt)
}

type testSetupPrompt struct{}

func (testSetupPrompt) SetupPrompt(context.Context, domain.Language) (string, error) {
	return "session-bound prompt", nil
}
func TestOnboardingAgent(t *testing.T) {
	ctrl := newFakeController(false)
	opts := newTestOptions(ctrl, PageHome, nil)
	service := &fakeAgentCLIService{launchRes: agentcli.LaunchResult{Launched: true}, detection: agentcli.Detection{Available: []agentcli.DetectedAgent{{Provider: "pi", Name: "Pi"}, {Provider: "codex", Name: "Codex"}}}}
	opts.AgentCLI = service
	opts.Setup = testSetupPrompt{}
	tt := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 980, 680)
	advanceOnboardingSplash(t, tt)
	syncClick(t, tt, "Try Dictation")
	syncClick(t, tt, "Skip Trial")
	waitFor(t, tt, "assistant", func() bool { return tt.HasText("Codex") })
	syncClick(t, tt, "Codex")
	ctrl.mu.Lock()
	ctrl.updateSettingsErr = context.Canceled
	ctrl.mu.Unlock()
	syncClick(t, tt, "Start Guided Setup")
	waitFor(t, tt, "save failed", func() bool { return tt.HasText("Could not save settings") })
	service.mu.Lock()
	calls := len(service.launchCalls)
	service.mu.Unlock()
	if calls != 0 || ctrl.Snapshot().Settings.OnboardingComplete {
		t.Fatal("handoff before save")
	}
	if r, ok := tt.Find("Notifications"); !ok || r.X != 20 || r.Y+r.H != 608 {
		t.Fatal(r)
	}
	ctrl.mu.Lock()
	ctrl.updateSettingsErr = nil
	ctrl.snap.Settings.LLM.Model = "external"
	ctrl.mu.Unlock()
	syncClick(t, tt, "Start Guided Setup")
	waitFor(t, tt, "launch", func() bool {
		service.mu.Lock()
		defer service.mu.Unlock()
		return len(service.launchCalls) == 1 && service.launchCalls[0].req.Source == agentcli.SourceSetup && service.launchCalls[0].req.Prompt == "session-bound prompt" && service.launchCalls[0].cfg.Provider == "codex" && ctrl.Snapshot().Settings.OnboardingComplete && ctrl.Snapshot().Settings.LLM.Model == "external"
	})
	assertNoReactiveBugs(t, tt)
}

func TestHoldTrialAndPermissionProbe(t *testing.T) {
	ctrl := newFakeController(false)
	ctrl.snap.Settings.GlobalDictation = domain.IntentEnabled
	ctrl.snap.Permissions.InputMonitoring = domain.PermissionDenied
	opts := newTestOptions(ctrl, PageHome, nil)
	opts.Trial = trialFake{ctrl}
	probed := make(chan struct{}, 1)
	opts.ProbeGlobalShortcut = func(context.Context) (bool, error) {
		select {
		case probed <- struct{}{}:
		default:
		}
		return true, nil
	}
	tt := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 900, 600)
	advanceOnboardingSplash(t, tt)

	waitFor(t, tt, "working shortcut", func() bool { return len(probed) > 0 && tt.HasText("Accessibility") && !tt.HasText("Input Monitoring") })
	syncClick(t, tt, "Try Dictation")
	tt.Frame()
	button, ok := tt.Find("Click or hold to speak")
	if !ok {
		t.Fatal(tt.Texts())
	}
	tt.PressButton(button.Center(), 0, 1)
	tt.Advance(400 * time.Millisecond)
	tt.ReleaseButton(button.Center(), 0)
	waitFor(t, tt, "release transcribes", func() bool { return tt.HasText("Tomorrow at three") })
	assertNoReactiveBugs(t, tt)
}

func TestChineseTrialNextAndDefaults(t *testing.T) {
	ctrl := newFakeController(false)
	ctrl.snap.Settings.Language = domain.LanguageChinese
	tt := mygoui.NewTester(NewMainView(trialFake{ctrl}, &i18n.Translator{}, newTestOptions(ctrl, PageHome, nil)), 980, 680)
	advanceOnboardingSplash(t, tt)
	// Compare the fill with the known primary action using the same theme.
	buttonFill := func(label string) color.RGBA {
		tt.MoveTo(mygoui.Point{X: 10, Y: 10})
		tt.Advance(300 * time.Millisecond)
		bounds, ok := tt.Find(label)
		if !ok {
			t.Fatal(label, tt.Texts())
		}
		return tt.Image().RGBAAt(int(bounds.X)+6, int(bounds.Y+bounds.H/2))
	}
	primary := buttonFill("开始试说")
	syncClick(t, tt, "开始试说")
	syncClick(t, tt, "点击或按住说话")
	waitFor(t, tt, "preview", func() bool { return tt.HasExactText("Tomorrow") })
	syncClick(t, tt, "停止并识别")
	waitFor(t, tt, "next", func() bool { return tt.HasText("下一步") })
	syncClick(t, tt, "下一步")
	waitFor(t, tt, "no assistant", func() bool { return tt.HasText("复制配置指令") })
	if got := buttonFill("先用默认设置，直接开始"); got != primary {
		t.Fatalf("defaults fill %v, want primary %v without a local assistant", got, primary)
	}
	syncClick(t, tt, "先用默认设置，直接开始")
	waitFor(t, tt, "home", func() bool { return tt.HasText("当前配置") })
}

func TestTrialNoMicrophoneActions(t *testing.T) {
	ctrl := newFakeController(false)
	ctrl.devices = nil
	tt := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, newTestOptions(ctrl, PageHome, nil)), 860, 580)
	advanceOnboardingSplash(t, tt)
	syncClick(t, tt, "Try Dictation")
	waitFor(t, tt, "audio devices", func() bool { return tt.HasText("Sound Settings") })
	sound, ok := tt.Find("Sound Settings")
	refresh, found := tt.Find("Refresh")
	if !ok || !found || sound.Y != refresh.Y || sound.X+sound.W > refresh.X {
		t.Fatal(sound, refresh)
	}
}
func trialInvite(t *testing.T) domain.PhoneMicState {
	t.Helper()
	invite := "https://stream.example.org/m#0123456789abcdef0123456789abcdef"
	code, err := qrcode.New(invite, qrcode.Medium)
	if err != nil {
		t.Fatal(err)
	}
	return domain.PhoneMicState{HostName: "elo.local", LocalIPs: []string{"192.168.1.10"}, Waiting: true, Invite: invite, QR: code.Bitmap()}
}

func connectTrialPhone(st *domain.PhoneMicState) {
	st.Connected = true
	st.Waiting = false
	st.Control = true
	st.ControllerName = "iPhone 16"
	st.ControllerDeviceID = "test-phone"
	st.Route = "lan"
}

func TestOnboardingV2Screenshots(t *testing.T) {
	dir := os.Getenv("MYPELESS_SCREENSHOT_DIR")
	if dir == "" {
		dir = t.TempDir()
	}
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		file                  string
		local, light, compact bool
	}{
		{"step1-nomic-dark", false, false, false}, {"step1-hasmic-light", true, true, false}, {"step2-pathA-qr-dark", false, false, false}, {"step2-pathA-connected-dark", false, false, false}, {"step2-pathB-collapsed-dark", true, false, false}, {"step2-pathB-expanded-dark", true, false, false}, {"step2-pathA-qr-light-compact", false, true, true},
	} {
		t.Run(tc.file, func(t *testing.T) {
			ctrl := newFakeController(false)
			ctrl.snap.Settings.Language = domain.LanguageChinese
			ctrl.snap.Settings.Theme = domain.ThemeDark
			if tc.light {
				ctrl.snap.Settings.Theme = domain.ThemeLight
			}
			if !tc.local {
				ctrl.devices = nil
				ctrl.snap.Permissions.Microphone = domain.PermissionDenied
			}
			ctrl.snap.Permissions.Accessibility = domain.PermissionDenied
			opts := newTestOptions(ctrl, PageHome, nil)
			opts.Trial = trialFake{ctrl}
			phone := newFakeRotatingPhoneMicService(trialInvite(t))
			opts.PhoneMic = phone
			opts.WarmLocalNetwork = func(context.Context) error { return nil }
			w, h := 980, 680
			if tc.compact {
				w, h = 820, 560
			}
			tt := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), float32(w), float32(h))
			advanceOnboardingSplash(t, tt)
			waitFor(t, tt, "access", func() bool { return tt.HasText("开始试说") && !tt.HasText("检测中…") })
			if strings.HasPrefix(tc.file, "step2") {
				syncClick(t, tt, "开始试说")
				if tc.local {
					waitFor(t, tt, "promo", func() bool { return tt.HasText("也可以把手机") })
					if strings.Contains(tc.file, "expanded") {
						syncClick(t, tt, "扫码试试")
					}
				}
				if !tc.local || strings.Contains(tc.file, "expanded") {
					waitFor(t, tt, "invite", func() bool { return tt.HasText("复制链接") })
				}
				if strings.Contains(tc.file, "connected") {
					phone.setState(connectTrialPhone)
					waitFor(t, tt, "connected", func() bool { return tt.HasText("iPhone 16") })
				}
			}
			tt.MoveTo(mygoui.Point{X: 5, Y: 5})
			tt.Advance(time.Second)
			f, err := os.Create(filepath.Join(dir, tc.file+".png"))
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			if err := png.Encode(f, tt.Image()); err != nil {
				t.Fatal(err)
			}
			assertNoReactiveBugs(t, tt)
		})
	}
}

type sourceTrial struct {
	trialFake
	inputs chan string
}

func (f sourceTrial) RunTrial(ctx context.Context, cfg domain.STTConfig, id string, stop <-chan struct{}, preview func([]float32, string)) (string, error) {
	f.inputs <- id
	return f.trialFake.RunTrial(ctx, cfg, id, stop, preview)
}

func TestPhoneTrialBothPaths(t *testing.T) {
	for _, local := range []bool{false, true} {
		name := "no mic"
		if local {
			name = "with mic"
		}
		t.Run(name, func(t *testing.T) {
			ctrl := newFakeController(false)
			if !local {
				ctrl.devices = []domain.AudioDevice{{ID: "continuity", Continuity: true}, {ID: "virtual", Virtual: true}}
				ctrl.snap.Permissions.Microphone = domain.PermissionDenied
			}
			phone := newFakePhoneMicService(domain.PhoneMicState{LocalIPs: []string{"192.168.1.10"}})
			var clip, phases []string
			var remote func(domain.RemoteDictationAction)
			released := false
			opts := newTestOptions(ctrl, PageHome, &clip)
			opts.PhoneMic = phone
			inputs := make(chan string, 4)
			opts.Trial = sourceTrial{trialFake{ctrl}, inputs}
			opts.MountTrial = func(fn func(domain.RemoteDictationAction)) (func(string), func(), error) {
				remote = fn
				return func(phase string) { phases = append(phases, phase) }, func() { released = true }, nil
			}
			tt := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 980, 680)
			advanceOnboardingSplash(t, tt)
			waitFor(t, tt, "permissions", func() bool { return tt.HasText("Try Dictation") && !tt.HasText("Checking…") })
			syncClick(t, tt, "Try Dictation")
			if local {
				syncClick(t, tt, "Try with QR")
			}
			waitFor(t, tt, "automatic room", func() bool { return tt.HasText("Copy Link") })
			if local {
				syncClick(t, tt, "Hide")
				if tt.HasText("Copy Link") {
					t.Fatal(tt.Texts())
				}
				syncClick(t, tt, "Try with QR")
			} else {
				syncClick(t, tt, "Plugged in a mic? Check again")
				waitFor(t, tt, "sound settings", func() bool { return tt.HasText("Sound Settings") })
				syncClick(t, tt, "LAN phone microphone QR code")
				waitFor(t, tt, "zoom", func() bool { return tt.HasText("Close enlarged QR code") })
				syncClick(t, tt, "Close enlarged QR code")
			}
			phone.setState(func(st *domain.PhoneMicState) { connectTrialPhone(st); st.Muted = true })
			waitFor(t, tt, "muted", func() bool {
				return tt.HasText("Phone mic is muted") && tt.HasText("iPhone 16") && !tt.HasText("Copy Link")
			})
			syncClick(t, tt, "Unmute")
			waitFor(t, tt, "unmuted", func() bool { return !tt.HasText("Phone mic is muted") })
			if local {
				syncClick(t, tt, "Click or hold to speak")
			} else {
				remote(domain.RemoteStart)
			}
			waitFor(t, tt, "preview", func() bool { return tt.HasExactText("Tomorrow") })
			remote(domain.RemoteStart)
			remote(domain.RemoteQuickCommit)
			waitFor(t, tt, "success", func() bool { return tt.HasText("Tomorrow at three") && tt.HasText("Next") })
			if !slices.Equal(phases, []string{"listening", "transcribing", "idle"}) || len(inputs) != 1 || <-inputs != domain.PhoneMicDeviceID || len(clip) > 0 {
				t.Fatal(phases, clip)
			}
			if !local {
				phone.setState(func(st *domain.PhoneMicState) { st.Connected = false; st.ControllerDeviceID = "" })
				waitFor(t, tt, "retained result", func() bool { return tt.HasText("Reconnect") && tt.HasText("Tomorrow at three") && tt.HasText("Next") })
				phone.setState(connectTrialPhone)
				waitFor(t, tt, "reconnected", func() bool { return tt.HasText("iPhone 16") })
			}
			syncClick(t, tt, "Next")
			remote(domain.RemoteStart)
			tt.Frame()
			if !released || !phone.Snapshot().Connected || len(inputs) != 0 || len(ctrl.startedModes) > 0 || len(ctrl.requestedPerms) > 0 || ctrl.Snapshot().Settings.AudioDeviceID == domain.PhoneMicDeviceID {
				t.Fatal("trial escaped page")
			}
			assertNoReactiveBugs(t, tt)
		})
	}
}

func TestOnboardingPermissionStates(t *testing.T) {
	for _, blocked := range []bool{true, false} {
		ctrl := newFakeController(false)
		ctrl.devices = nil
		ctrl.snap.Permissions.Microphone = domain.PermissionDenied
		ctrl.snap.Permissions.SpeechRecognition = domain.PermissionDenied
		ctrl.snap.Permissions.InputMonitoring = domain.PermissionDenied
		ctrl.snap.Settings.GlobalDictation = domain.IntentEnabled
		phone := newFakePhoneMicService(trialInvite(t))
		opts := newTestOptions(ctrl, PageHome, nil)
		opts.PhoneMic = phone
		opts.ProbeGlobalShortcut = func(context.Context) (bool, error) {
			return ctrl.Snapshot().Permissions.InputMonitoring == domain.PermissionGranted, nil
		}
		opts.WarmLocalNetwork = func(context.Context) error {
			if blocked {
				return syscall.EPERM
			}
			return nil
		}
		tt := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 980, 680)
		advanceOnboardingSplash(t, tt)
		waitFor(t, tt, "AX followup", func() bool { return tt.HasText("Input Monitoring Needed") && tt.HasText("Skip for Now") })
		syncClick(t, tt, "Enable")
		want := "Tap Allow in the system prompt"
		if blocked {
			want = "Blocked by macOS"
		}
		waitFor(t, tt, "network", func() bool { return tt.HasText(want) && !tt.HasText("✓ Connected") })
		phone.setState(connectTrialPhone)
		st := ctrl.Snapshot().Permissions
		st.SpeechRecognition = domain.PermissionGranted
		st.InputMonitoring = domain.PermissionGranted
		ctrl.setPermissions(st)
		waitFor(t, tt, "ready", func() bool {
			return tt.HasText("✓ Connected") && tt.HasText("Try Dictation") && !tt.HasText("Input Monitoring Needed")
		})
		assertNoReactiveBugs(t, tt)
	}
}

func TestTrialPairingRecovery(t *testing.T) {
	ctrl := newFakeController(false)
	ctrl.devices = nil
	opts := newTestOptions(ctrl, PageHome, nil)
	opts.Trial = trialFake{ctrl}
	phone := &accessPhone{fakePhoneMicService: newFakePhoneMicService(domain.PhoneMicState{Opening: true}), device: phonemic.Device{DeviceID: "old", DeviceName: "Old Phone", Status: phonemic.Pending}}
	opts.PhoneMic = phone
	tt := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 980, 680)
	advanceOnboardingSplash(t, tt)
	syncClick(t, tt, "Try Dictation")
	waitFor(t, tt, "no network", func() bool { return tt.HasText("Not connected to Wi-Fi or LAN") && !tt.HasText("Copy Link") })
	phone.setState(func(st *domain.PhoneMicState) { st.LocalIPs = []string{"192.168.1.10"} })
	waitFor(t, tt, "opening", func() bool { return tt.HasText("Preparing connection") })
	tt.Advance(6 * time.Second)
	waitFor(t, tt, "timeout", func() bool { return tt.HasText("reach the pairing service") })
	phone.setState(func(st *domain.PhoneMicState) { st.ErrorKey = "phoneMic.secretError" })
	waitFor(t, tt, "keychain", func() bool { return tt.HasText("Keychain") })
	phone.setState(func(st *domain.PhoneMicState) { *st = trialInvite(t) })
	waitFor(t, tt, "approval", func() bool { return tt.HasText("Approve") })
	syncClick(t, tt, "Approve")
	waitFor(t, tt, "approved", func() bool { return !tt.HasText("Approve") })
	phone.setState(connectTrialPhone)
	waitFor(t, tt, "connected", func() bool { return tt.HasText("iPhone 16") })
	syncClick(t, tt, "Click or hold to speak")
	waitFor(t, tt, "listening", func() bool { return tt.HasExactText("Tomorrow") })
	phone.setState(func(st *domain.PhoneMicState) { st.Connected = false; st.ControllerDeviceID = "" })
	waitFor(t, tt, "interrupted", func() bool { return tt.HasText("Scan again") && !tt.HasText("Tomorrow") })
	ctrl.mu.Lock()
	ctrl.devices = []domain.AudioDevice{{ID: "usb", Name: "USB Mic"}}
	ctrl.mu.Unlock()
	syncClick(t, tt, "Plugged in a mic? Check again")
	waitFor(t, tt, "hot plug", func() bool { return tt.HasText("Try with QR") && tt.HasText("USB Mic") })
	phone.setState(connectTrialPhone)
	waitFor(t, tt, "connected", func() bool { return tt.HasText("iPhone 16") })
	syncClick(t, tt, "Click or hold to speak")
	syncClick(t, tt, "Skip Trial")
	if !phone.Snapshot().Connected {
		t.Fatal("skip disconnected phone")
	}
	assertNoReactiveBugs(t, tt)
}
func TestOnboardingLaterRequiresExplicitShortcutClick(t *testing.T) {
	ctrl := newFakeController(false)
	ctrl.snap.Settings.GlobalDictation = domain.IntentLater
	ctrl.snap.Permissions.InputMonitoring = domain.PermissionDenied
	opts := newTestOptions(ctrl, PageHome, nil)
	opts.ProbeGlobalShortcut = func(context.Context) (bool, error) { return false, nil }
	opts.EnableGlobalShortcut = func(ctx context.Context) error {
		cfg := ctrl.Snapshot().Settings
		cfg.GlobalDictation = domain.IntentEnabled
		return ctrl.UpdateSettings(ctx, cfg)
	}
	tt := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 980, 680)
	advanceOnboardingSplash(t, tt)
	tt.Advance(3 * time.Second)
	if ctrl.Snapshot().Settings.GlobalDictation != domain.IntentLater || tt.HasText("Input Monitoring Needed") {
		t.Fatal(tt.Texts())
	}
	syncClick(t, tt, "Enable Shortcuts")
	waitFor(t, tt, "explicit enable", func() bool {
		return ctrl.Snapshot().Settings.GlobalDictation == domain.IntentEnabled && tt.HasText("Input Monitoring Needed")
	})
	st := ctrl.Snapshot().Permissions
	st.Accessibility = domain.PermissionDenied
	ctrl.setPermissions(st)
	waitFor(t, tt, "revoked", func() bool { return !tt.HasText("Input Monitoring Needed") })
	assertNoReactiveBugs(t, tt)
}

func TestOnboardingGrantShortcutIntent(t *testing.T) {
	for _, tc := range []struct {
		button string
		intent domain.FeatureIntent
		state  domain.PermissionState
	}{
		{"Allow Accessibility", domain.IntentUnselected, domain.PermissionNotDetermined},
		{"Open System Settings Accessibility", domain.IntentUnselected, domain.PermissionDenied},
		{"Open System Settings Accessibility", domain.IntentLater, domain.PermissionDenied},
	} {
		ctrl := newFakeController(false)
		ctrl.snap.Settings.GlobalDictation = tc.intent
		ctrl.snap.Permissions.Accessibility = tc.state
		opts := newTestOptions(ctrl, PageHome, nil)
		var enables atomic.Int32
		opts.EnableGlobalShortcut = func(ctx context.Context) error {
			enables.Add(1)
			cfg := ctrl.Snapshot().Settings
			cfg.GlobalDictation = domain.IntentEnabled
			return ctrl.UpdateSettings(ctx, cfg)
		}
		tt := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 980, 680)
		advanceOnboardingSplash(t, tt)
		syncClick(t, tt, tc.button)
		if tc.state == domain.PermissionDenied {
			st := ctrl.Snapshot().Permissions
			st.Accessibility = domain.PermissionGranted
			ctrl.setPermissions(st)
		}
		if tc.intent == domain.IntentLater {
			waitFor(t, tt, "explicit shortcut action", func() bool { return tt.HasText("Enable Shortcuts") })
			tt.Advance(3 * time.Second)
			if enables.Load() != 0 || ctrl.Snapshot().Settings.GlobalDictation != domain.IntentLater {
				t.Fatal("enabled Later")
			}
		} else {
			waitFor(t, tt, "shortcut enabled", func() bool {
				return ctrl.Snapshot().Settings.GlobalDictation == domain.IntentEnabled && !tt.HasText("Enable Shortcuts")
			})
			tt.Advance(3 * time.Second)
			if enables.Load() != 1 {
				t.Fatal(enables.Load())
			}
		}
		assertNoReactiveBugs(t, tt)
	}
}

func TestOnboardingShortcutBusyRecovery(t *testing.T) {
	for _, foreground := range []bool{true, false} {
		ctrl := newFakeController(false)
		ctrl.snap.Settings.GlobalDictation = domain.IntentEnabled
		ctrl.snap.Permissions.Accessibility = domain.PermissionDenied
		opts := newTestOptions(ctrl, PageHome, nil)
		var retries atomic.Int32
		var active atomic.Bool
		opts.ProbeGlobalShortcut = func(context.Context) (bool, error) {
			if active.Load() {
				return true, nil
			}
			return false, domain.ErrBusy
		}
		opts.RetryGlobalShortcut = func(context.Context) error { retries.Add(1); return nil }
		tt := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 980, 680)
		advanceOnboardingSplash(t, tt)
		syncClick(t, tt, "Open System Settings Accessibility")
		tt.SetWindowActive(false)
		st := ctrl.Snapshot().Permissions
		st.Accessibility = domain.PermissionGranted
		ctrl.setPermissions(st)
		tt.Advance(1500 * time.Millisecond)
		waitFor(t, tt, "registration retry", func() bool { return retries.Load() == 1 && tt.HasText("Shortcut check incomplete") })
		active.Store(true)
		if foreground {
			tt.SetWindowActive(true)
		} else {
			tt.Advance(1500 * time.Millisecond)
		}
		waitFor(t, tt, "listener active", func() bool { return !tt.HasText("Shortcut check incomplete") })
		if retries.Load() != 1 {
			t.Fatal(retries.Load())
		}
		assertNoReactiveBugs(t, tt)
	}
}

func TestTrialBusyRecovery(t *testing.T) {
	ctrl := newFakeController(false)
	opts := newTestOptions(ctrl, PageHome, nil)
	opts.Trial = trialFake{ctrl}
	attempts := 0
	reserved := false
	opts.MountTrial = func(func(domain.RemoteDictationAction)) (func(string), func(), error) {
		if reserved {
			t.Fatal("previous reservation still held")
		}
		reserved = true
		release := func() { reserved = false }
		attempts++
		if attempts < 3 {
			return nil, release, domain.ErrBusy
		}
		return func(string) {}, release, nil
	}
	tt := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 980, 680)
	advanceOnboardingSplash(t, tt)
	syncClick(t, tt, "Try Dictation")
	syncClick(t, tt, "Try Again")
	if attempts != 2 || !reserved {
		t.Fatal(attempts, reserved)
	}
	tt.Advance(time.Second)
	waitFor(t, tt, "trial after dictation", func() bool { return tt.HasText("Click or hold to speak") })
	syncClick(t, tt, "Back")
	if reserved || attempts != 3 {
		t.Fatal(attempts, reserved)
	}
	assertNoReactiveBugs(t, tt)
}

func TestTrialHotPlugDeniedMic(t *testing.T) {
	ctrl := newFakeController(false)
	ctrl.devices = nil
	ctrl.snap.Permissions.Microphone = domain.PermissionDenied
	opts := newTestOptions(ctrl, PageHome, nil)
	opts.Trial = trialFake{ctrl}
	opts.PhoneMic = newFakePhoneMicService(trialInvite(t))
	tt := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 980, 680)
	advanceOnboardingSplash(t, tt)
	waitFor(t, tt, "no local mic", func() bool { return tt.HasText("Try Dictation") })
	syncClick(t, tt, "Try Dictation")
	ctrl.mu.Lock()
	ctrl.devices = []domain.AudioDevice{{ID: "usb", Default: true}}
	ctrl.mu.Unlock()
	syncClick(t, tt, "Plugged in a mic? Check again")
	waitFor(t, tt, "denied mic", func() bool { return tt.HasText("Open System Settings") })
	syncClick(t, tt, "Open System Settings")
	waitFor(t, tt, "microphone settings", func() bool {
		ctrl.mu.Lock()
		defer ctrl.mu.Unlock()
		return slices.Contains(ctrl.openedPermSettings, domain.PermissionMicrophone)
	})
	assertNoReactiveBugs(t, tt)
}

type trialFailure struct{ err error }

func (f trialFailure) RunTrial(context.Context, domain.STTConfig, string, <-chan struct{}, func([]float32, string)) (string, error) {
	return "", f.err
}

func TestTrialConnectedPhoneBypassesDeniedMic(t *testing.T) {
	for _, tc := range []struct {
		err  error
		text string
	}{{domain.ErrNoPhoneAudio, "No audio received"}, {domain.ErrNoSpeech, "Try speaking closer"}} {
		ctrl := newFakeController(false)
		ctrl.snap.Permissions.Microphone = domain.PermissionDenied
		opts := newTestOptions(ctrl, PageHome, nil)
		phone := newFakePhoneMicService(trialInvite(t))
		opts.PhoneMic = phone
		opts.Trial = trialFailure{tc.err}
		tt := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 980, 680)
		advanceOnboardingSplash(t, tt)
		waitFor(t, tt, "local mic denied", func() bool { return tt.HasText("Skip for Now") && tt.HasText("Open System Settings") })
		phone.setState(connectTrialPhone)
		waitFor(t, tt, "phone ready", func() bool { return tt.HasText("Try Dictation") })
		syncClick(t, tt, "Try Dictation")
		syncClick(t, tt, "Click or hold to speak")
		waitFor(t, tt, tc.text, func() bool { return tt.HasText(tc.text) })
		assertNoReactiveBugs(t, tt)
	}
}

func TestOnboardingLocalNetworkProbe(t *testing.T) {
	t.Run("already granted on mount", func(t *testing.T) {
		ctrl := newFakeController(false)
		ctrl.snap.Settings.Language = domain.LanguageChinese
		opts := newTestOptions(ctrl, PageHome, nil)
		opts.WarmLocalNetwork = func(context.Context) error { return nil }
		opts.ProbeLocalNetwork = func(context.Context) (domain.PermissionState, error) {
			return domain.PermissionGranted, nil
		}
		tt := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 980, 680)
		advanceOnboardingSplash(t, tt)
		waitFor(t, tt, "already granted", func() bool {
			return tt.HasText("✓ 已授权") && !tt.HasText("请在系统弹窗中点「允许」") && !tt.HasText("开启连接")
		})
		assertNoReactiveBugs(t, tt)
	})

	t.Run("denied then enabled from system settings", func(t *testing.T) {
		ctrl := newFakeController(false)
		ctrl.snap.Settings.Language = domain.LanguageChinese
		var state atomic.Int32 // 0 = denied, 1 = granted
		opts := newTestOptions(ctrl, PageHome, nil)
		opts.ProbeLocalNetwork = func(context.Context) (domain.PermissionState, error) {
			if state.Load() == 1 {
				return domain.PermissionGranted, nil
			}
			return domain.PermissionDenied, nil
		}
		tt := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 980, 680)
		advanceOnboardingSplash(t, tt)
		waitFor(t, tt, "denied", func() bool {
			return tt.HasText("未开启") && tt.HasText("打开系统设置") && !tt.HasText("请在系统弹窗中点「允许」")
		})
		tt.SetWindowActive(false)
		state.Store(1)
		tt.SetWindowActive(true)
		waitFor(t, tt, "granted after returning", func() bool {
			return tt.HasText("✓ 已授权") && !tt.HasText("未开启")
		})
		assertNoReactiveBugs(t, tt)
	})

	t.Run("requested then granted on poll", func(t *testing.T) {
		ctrl := newFakeController(false)
		var state atomic.Int32 // 0 = not determined, 1 = granted
		var probes atomic.Int32
		opts := newTestOptions(ctrl, PageHome, nil)
		opts.WarmLocalNetwork = func(context.Context) error { return nil }
		opts.ProbeLocalNetwork = func(context.Context) (domain.PermissionState, error) {
			probes.Add(1)
			if state.Load() == 1 {
				return domain.PermissionGranted, nil
			}
			return domain.PermissionNotDetermined, nil
		}
		tt := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 980, 680)
		advanceOnboardingSplash(t, tt)
		// Wait for the initial mount probe to complete and post its state reset
		// so the "Enable" button is no longer disabled in the "checking" state.
		waitFor(t, tt, "initial probe completed", func() bool { return probes.Load() >= 1 })
		tt.Advance(20 * time.Millisecond)
		waitFor(t, tt, "enable visible", func() bool { return tt.HasText("Enable") })
		syncClick(t, tt, "Enable")
		waitFor(t, tt, "requested", func() bool { return tt.HasText("Tap Allow in the system prompt") })
		// Stay in requested through one poll tick, then grant on the next tick.
		tt.Advance(1500 * time.Millisecond)
		state.Store(1)
		tt.Advance(1500 * time.Millisecond)
		waitFor(t, tt, "granted on poll", func() bool {
			return tt.HasText("✓ Granted") && !tt.HasText("Tap Allow in the system prompt")
		})
		assertNoReactiveBugs(t, tt)
	})

	t.Run("offline then granted on retry", func(t *testing.T) {
		ctrl := newFakeController(false)
		var online atomic.Bool
		opts := newTestOptions(ctrl, PageHome, nil)
		opts.ProbeLocalNetwork = func(context.Context) (domain.PermissionState, error) {
			if online.Load() {
				return domain.PermissionGranted, nil
			}
			return domain.PermissionUnknown, syscall.ENETDOWN
		}
		tt := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 980, 680)
		advanceOnboardingSplash(t, tt)
		waitFor(t, tt, "offline", func() bool { return tt.HasText("Not connected to Wi-Fi or LAN") })
		online.Store(true)
		tt.Advance(1500 * time.Millisecond)
		waitFor(t, tt, "granted after online", func() bool {
			return tt.HasText("✓ Granted") && !tt.HasText("Not connected to Wi-Fi or LAN")
		})
		assertNoReactiveBugs(t, tt)
	})
}
