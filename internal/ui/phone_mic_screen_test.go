package ui

import (
	"testing"

	mygoui "github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/i18n"
)

type fakeScreenSharingPhoneMicService struct {
	*fakePhoneMicService
	stopScreenCalls int
}

func newFakeScreenSharingPhoneMicService(initial domain.PhoneMicState) *fakeScreenSharingPhoneMicService {
	return &fakeScreenSharingPhoneMicService{fakePhoneMicService: newFakePhoneMicService(initial)}
}

func (f *fakeScreenSharingPhoneMicService) StopScreenShare() {
	f.mu.Lock()
	f.stopScreenCalls++
	f.state.ScreenSharing = false
	f.state.ScreenCodec = ""
	f.state.ScreenFPS = 0
	f.state.ScreenWidth = 0
	f.state.ScreenHeight = 0
	f.notifyLocked()
	f.mu.Unlock()
}

func TestPhoneMicScreenSharingBannerAndStop(t *testing.T) {
	t.Run("shows sharing banner with codec and fps when active and stops on click", func(t *testing.T) {
		ctrl := newFakeController(true)
		ctrl.snap.Settings.Language = domain.LanguageChinese
		ctrl.snap.Permissions.Accessibility = domain.PermissionGranted

		phone := newFakeScreenSharingPhoneMicService(domain.PhoneMicState{
			HostName:      "elm.local",
			LocalIPs:      []string{"192.168.1.10"},
			Connected:     true,
			Route:         "lan",
			PeerIP:        "192.168.1.88",
			Rate:          16000,
			Packets:       420,
			Level:         0.25,
			Control:       true,
			ScreenSharing: true,
			ScreenCodec:   "hevc",
			ScreenFPS:     24,
			ScreenWidth:   1280,
			ScreenHeight:  800,
		})
		opts := newTestOptions(ctrl, PagePhonePairing, nil)
		opts.PhoneMic = phone

		tr := &i18n.Translator{}
		tt := mygoui.NewTester(NewMainView(ctrl, tr, opts), 1040, 820)

		waitFor(t, tt, "screen sharing banner visible with codec, resolution, and fps", func() bool {
			return tt.HasText("正在共享桌面") &&
				tt.HasText("HEVC · 1280×800 · 24fps") &&
				tt.HasText("停止共享")
		})

		if err := tt.Click("停止共享"); err != nil {
			t.Fatal(err)
		}

		waitFor(t, tt, "StopScreenShare invoked and sharing banner hidden", func() bool {
			phone.mu.Lock()
			calls := phone.stopScreenCalls
			phone.mu.Unlock()
			return calls == 1 &&
				!tt.HasText("正在共享桌面") &&
				!tt.HasText("HEVC · 1280×800 · 24fps") &&
				!tt.HasText("停止共享") &&
				tt.HasText("已连接")
		})

		assertNoReactiveBugs(t, tt)
	})

	t.Run("hides sharing banner when ScreenSharing is false and renders English parameters cleanly", func(t *testing.T) {
		ctrl := newFakeController(true)
		ctrl.snap.Settings.Language = domain.LanguageEnglish
		ctrl.snap.Permissions.Accessibility = domain.PermissionGranted

		phone := newFakeScreenSharingPhoneMicService(domain.PhoneMicState{
			HostName:      "studio.local",
			LocalIPs:      []string{"192.168.1.15"},
			Connected:     true,
			Route:         "lan",
			PeerIP:        "192.168.1.77",
			Rate:          16000,
			Packets:       128,
			Level:         0.15,
			Control:       true,
			ScreenSharing: false,
		})
		opts := newTestOptions(ctrl, PagePhonePairing, nil)
		opts.PhoneMic = phone

		tr := &i18n.Translator{}
		tt := mygoui.NewTester(NewMainView(ctrl, tr, opts), 1040, 820)

		waitFor(t, tt, "connected card visible without sharing banner", func() bool {
			return tt.HasText("Connected") &&
				tt.HasText("Peer IP 192.168.1.77") &&
				!tt.HasText("Sharing Mac Screen") &&
				!tt.HasText("Stop Sharing")
		})

		// Toggle ScreenSharing on dynamically -> English banner with H.264 parameters appears.
		phone.setState(func(st *domain.PhoneMicState) {
			st.ScreenSharing = true
			st.ScreenCodec = "h264"
			st.ScreenWidth = 1440
			st.ScreenHeight = 900
			st.ScreenFPS = 30
		})

		waitFor(t, tt, "English screen sharing banner appears on state update", func() bool {
			return tt.HasText("Sharing Mac Screen") &&
				tt.HasText("Live on phone · H.264 · 1440×900 · 30fps") &&
				tt.HasText("Stop Sharing")
		})

		assertNoReactiveBugs(t, tt)
	})
}

func TestSettingsScreenRecordingPermissionEntry(t *testing.T) {
	t.Run("settings permissions list includes optional screen recording and opens system settings", func(t *testing.T) {
		ctrl := newFakeController(true)
		ctrl.snap.Settings.Language = domain.LanguageChinese
		ctrl.snap.Permissions.ScreenRecording = domain.PermissionNotDetermined

		opts := newTestOptions(ctrl, PageSettings, nil)
		tr := &i18n.Translator{}
		tt := mygoui.NewTester(NewMainView(ctrl, tr, opts), 1040, 900)

		syncClick(t, tt, "系统与设备")
		if err := tt.Click("常规与权限"); err != nil {
			t.Fatal(err)
		}

		waitFor(t, tt, "screen recording permission entry visible in settings", func() bool {
			return tt.HasText("系统权限") &&
				tt.HasText("录屏与系统录音") &&
				tt.HasText("仅用于手机远程观看 Mac 桌面，按需授权，不影响语音输入。") &&
				tt.HasText("可选")
		})

		tt.Scroll(mygoui.Point{X: 600, Y: 400}, 0, 600)
		tt.Frame()

		if err := tt.Click("打开系统设置 录屏与系统录音"); err != nil {
			t.Fatal(err)
		}
		waitFor(t, tt, "OpenPermissionSettings called for PermissionScreenRecording", func() bool {
			ctrl.mu.Lock()
			defer ctrl.mu.Unlock()
			return len(ctrl.openedPermSettings) == 1 &&
				ctrl.openedPermSettings[0] == domain.PermissionScreenRecording
		})

		if err := tt.Click("授予权限 录屏与系统录音"); err != nil {
			t.Fatal(err)
		}
		waitFor(t, tt, "RequestPermission called for PermissionScreenRecording", func() bool {
			ctrl.mu.Lock()
			defer ctrl.mu.Unlock()
			return len(ctrl.requestedPerms) == 1 &&
				ctrl.requestedPerms[0] == domain.PermissionScreenRecording &&
				ctrl.snap.Permissions.ScreenRecording == domain.PermissionGranted
		})

		assertNoReactiveBugs(t, tt)
	})

	t.Run("onboarding permissions step does not push screen recording permission", func(t *testing.T) {
		ctrl := newFakeController(false)
		ctrl.snap.Settings.Language = domain.LanguageEnglish
		ctrl.snap.Permissions.ScreenRecording = domain.PermissionNotDetermined

		opts := newTestOptions(ctrl, PageHome, nil)
		tr := &i18n.Translator{}
		tt := mygoui.NewTester(NewMainView(ctrl, tr, opts), 1040, 820)

		advanceOnboardingSplash(t, tt)
		waitFor(t, tt, "onboarding permissions step ready", func() bool {
			return tt.HasText("Basic Permissions") && tt.HasText("Microphone")
		})

		if tt.HasText("Screen Recording") {
			t.Fatalf("did not expect Screen Recording permission in onboarding flow: %q", tt.Texts())
		}

		assertNoReactiveBugs(t, tt)
	})
}
