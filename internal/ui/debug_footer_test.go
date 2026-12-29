package ui

import (
	"testing"

	mygoui "github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/buildinfo"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/i18n"
)

func setTestBuildInfo(t *testing.T, mode, buildTime, version string) {
	t.Helper()
	origMode, origTime, origVer := buildinfo.BuildMode, buildinfo.BuildTime, buildinfo.Version
	buildinfo.BuildMode = mode
	buildinfo.BuildTime = buildTime
	buildinfo.Version = version
	t.Cleanup(func() {
		buildinfo.BuildMode = origMode
		buildinfo.BuildTime = origTime
		buildinfo.Version = origVer
	})
}

func TestDesktopDebugFooterText(t *testing.T) {
	setTestBuildInfo(t, "debug", "261227-1743", "0.3.104")

	snap := domain.AppSnapshot{
		Capsule: domain.CapsuleState{
			Telemetry: &domain.CaptionTelemetry{
				STTModel:     "Qwen3-ASR-1.7B-4bit",
				STTMemMB:     1454,
				STTLatencyMS: 142,
			},
		},
	}
	if got := desktopDebugFooterText(snap, "0.3.104"); got != "Qwen3-ASR 1.7B · 1.4G · 142ms · 0.3.104 · 261227-1743" {
		t.Fatalf("desktop debug footer = %q", got)
	}
	if got := desktopDebugFooterText(domain.AppSnapshot{}, "0.3.104"); got != "0.3.104 · 261227-1743" {
		t.Fatalf("degraded footer = %q", got)
	}
	hashSnap := domain.AppSnapshot{
		Capsule: domain.CapsuleState{
			MicDeviceName: "iPhone SE (3rd generation)",
			Telemetry: &domain.CaptionTelemetry{
				STTModel:     "voxt-qwen3_asr-00fe8e3ae95c",
				STTMemMB:     56,
				STTLatencyMS: 1880,
				MicDevice:    "iPhone SE (3rd generation)",
			},
		},
	}
	if got := desktopDebugFooterText(hashSnap, "0.3.104"); got != "Qwen3-ASR · 56M · 1880ms · iPhone SE · 0.3.104 · 261227-1743" {
		t.Fatalf("hash+mic footer = %q", got)
	}
}

func TestMainWindowDebugFooterVisibility(t *testing.T) {
	t.Run("debug renders single-line footer", func(t *testing.T) {
		setTestBuildInfo(t, "debug", "261227-1743", "0.3.104")
		ctrl := newFakeController(true)
		ctrl.snap.Settings.Language = domain.LanguageChinese
		ctrl.snap.Capsule.Telemetry = &domain.CaptionTelemetry{
			STTModel:     "Qwen3-ASR-1.7B-4bit",
			STTMemMB:     1454,
			STTLatencyMS: 142,
		}
		opts := newTestOptions(ctrl, PagePhonePairing, nil)
		opts.AppVersion = "0.3.104"
		tt := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 1040, 820)
		waitFor(t, tt, "debug footer visible", func() bool {
			r, ok := tt.Find("debug-footer")
			return ok && r.H == debugFooterHeight &&
				tt.HasText("Qwen3-ASR 1.7B · 1.4G · 142ms · 0.3.104 · 261227-1743")
		})
		assertNoReactiveBugs(t, tt)
	})

	t.Run("release omits debug footer and screen codec suffix", func(t *testing.T) {
		setTestBuildInfo(t, "release", "261227-1743", "0.3.104")
		ctrl := newFakeController(true)
		ctrl.snap.Settings.Language = domain.LanguageChinese
		ctrl.snap.Permissions.Accessibility = domain.PermissionGranted
		ctrl.snap.Capsule.Telemetry = &domain.CaptionTelemetry{
			STTModel:     "Qwen3-ASR-1.7B-4bit",
			STTMemMB:     1454,
			STTLatencyMS: 142,
		}
		phone := newFakeScreenSharingPhoneMicService(domain.PhoneMicState{
			HostName:      "elm.local",
			LocalIPs:      []string{"192.168.1.10"},
			Connected:     true,
			Route:         "lan",
			PeerIP:        "192.168.1.88",
			Rate:          16000,
			Control:       true,
			ScreenSharing: true,
			ScreenCodec:   "hevc",
			ScreenFPS:     24,
			ScreenWidth:   1280,
			ScreenHeight:  800,
		})
		opts := newTestOptions(ctrl, PagePhonePairing, nil)
		opts.AppVersion = "0.3.104"
		opts.PhoneMic = phone
		tt := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 1040, 820)
		waitFor(t, tt, "screen sharing fallback rendered without codec details", func() bool {
			return tt.HasText("正在共享桌面") &&
				tt.HasText("正在向已连接的手机实时传输 Mac 桌面画面。")
		})
		if _, ok := tt.Find("debug-footer"); ok {
			t.Fatalf("release mode must not render debug-footer")
		}
		if tt.HasText("261227-1743") || tt.HasText("HEVC · 1280×800 · 24fps") {
			t.Fatalf("release mode leaked debug info: %v", tt.Texts())
		}
		// Toggling DevMode on at runtime immediately reveals debug-footer & codec details.
		next := ctrl.Snapshot().Settings
		next.DevMode = true
		if err := ctrl.UpdateSettings(t.Context(), next); err != nil {
			t.Fatalf("UpdateSettings(DevMode=true): %v", err)
		}
		waitFor(t, tt, "debug footer and screen codec shown after enabling DevMode in release", func() bool {
			r, ok := tt.Find("debug-footer")
			return ok && r.H == debugFooterHeight &&
				tt.HasText("Qwen3-ASR 1.7B · 1.4G · 142ms · 0.3.104 · 261227-1743") &&
				tt.HasText("HEVC · 1280×800 · 24fps")
		})
		// Toggling DevMode off hides them immediately again.
		next.DevMode = false
		if err := ctrl.UpdateSettings(t.Context(), next); err != nil {
			t.Fatalf("UpdateSettings(DevMode=false): %v", err)
		}
		waitFor(t, tt, "debug footer and screen codec hidden after disabling DevMode in release", func() bool {
			_, ok := tt.Find("debug-footer")
			return !ok && !tt.HasText("261227-1743") && !tt.HasText("HEVC · 1280×800 · 24fps")
		})
		assertNoReactiveBugs(t, tt)
	})
}

func TestFormatPhoneScreenInfoRelease(t *testing.T) {
	st := domain.PhoneMicState{ScreenCodec: "hevc", ScreenWidth: 1280, ScreenHeight: 800, ScreenFPS: 24}
	setTestBuildInfo(t, "debug", "", "")
	if got := formatPhoneScreenInfo(st, false); got != "HEVC · 1280×800 · 24fps" {
		t.Fatalf("debug formatPhoneScreenInfo = %q", got)
	}
	setTestBuildInfo(t, "release", "", "")
	if got := formatPhoneScreenInfo(st, false); got != "" {
		t.Fatalf("release formatPhoneScreenInfo = %q, want empty", got)
	}
	if got := formatPhoneScreenInfo(st, true); got != "HEVC · 1280×800 · 24fps" {
		t.Fatalf("release+devMode formatPhoneScreenInfo = %q, want details", got)
	}
}
