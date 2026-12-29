package ui

import (
	"context"
	"testing"

	mygoui "github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/i18n"
	"github.com/ybbapp/mypeless/internal/phonemic"
)

func TestPhoneMicRemoteToggleAndAccessibilityPrompt(t *testing.T) {
	t.Run("invite state defaults enabled, toggles immediately, and shows accessibility prompt until granted or disabled", func(t *testing.T) {
		ctrl := newFakeController(true)
		ctrl.snap.Settings.Language = domain.LanguageChinese
		ctrl.snap.Permissions.Accessibility = domain.PermissionNotDetermined
		// No local mic so the invite state renders expanded immediately.
		ctrl.devices = nil

		phone := newFakeRotatingPhoneMicService(domain.PhoneMicState{
			HostName: "elm.local",
			LocalIPs: []string{"192.168.1.10"},
			Waiting:  true,
			Invite:   "http://192.168.1.10:54810/mic?t=remote-invite",
			QR:       sampleTestQRMatrix(),
		})
		opts := newTestOptions(ctrl, PagePhonePairing, nil)
		opts.PhoneMic = phone

		tr := &i18n.Translator{}
		tt := mygoui.NewTester(NewMainView(ctrl, tr, opts), 1040, 1180)
		if tt.HasText("Permission setup") {
			t.Fatal(tt.Texts())
		}

		// Default: DisablePhoneRemote is false -> switch ON, accessibility prompt visible.
		waitFor(t, tt, "remote toggle and accessibility prompt visible in invite state", func() bool {
			return tt.HasText("等待扫码") &&
				tt.HasText("允许局域网手机遥控") &&
				tt.HasText("需要辅助功能权限才能遥控 Mac") &&
				tt.HasText("打开权限设置")
		})
		if ctrl.Snapshot().Settings.DisablePhoneRemote {
			t.Fatalf("expected DisablePhoneRemote to default to false")
		}
		assertNoPhoneMicIDOrCodeText(t, tt, "http://192.168.1.10:54810/mic?t=remote-invite")

		// Clicking "打开权限设置" calls OpenPermissionSettings(PermissionAccessibility).
		if err := tt.Click("打开权限设置"); err != nil {
			t.Fatal(err)
		}
		waitFor(t, tt, "OpenPermissionSettings called for accessibility", func() bool {
			ctrl.mu.Lock()
			defer ctrl.mu.Unlock()
			return len(ctrl.openedPermSettings) == 1 &&
				ctrl.openedPermSettings[0] == domain.PermissionAccessibility
		})

		// Toggle remote OFF -> immediately calls UpdateSettings with DisablePhoneRemote = true and hides accessibility prompt.
		if err := tt.Click("允许局域网手机遥控"); err != nil {
			t.Fatal(err)
		}
		waitFor(t, tt, "DisablePhoneRemote saved as true and prompt hidden", func() bool {
			ctrl.mu.Lock()
			calls := len(ctrl.updateSettingsCall)
			ctrl.mu.Unlock()
			return calls == 1 &&
				ctrl.Snapshot().Settings.DisablePhoneRemote &&
				!tt.HasText("需要辅助功能权限才能遥控 Mac") &&
				!tt.HasText("打开权限设置")
		})

		// Toggle remote back ON -> immediately calls UpdateSettings with DisablePhoneRemote = false and shows prompt again.
		if err := tt.Click("允许局域网手机遥控"); err != nil {
			t.Fatal(err)
		}
		waitFor(t, tt, "DisablePhoneRemote restored to false and prompt shown again", func() bool {
			ctrl.mu.Lock()
			calls := len(ctrl.updateSettingsCall)
			ctrl.mu.Unlock()
			return calls == 2 &&
				!ctrl.Snapshot().Settings.DisablePhoneRemote &&
				tt.HasText("需要辅助功能权限才能遥控 Mac") &&
				tt.HasText("打开权限设置")
		})

		// Grant accessibility permission -> prompt hides automatically while remote stays enabled.
		if _, err := ctrl.RequestPermission(context.Background(), domain.PermissionAccessibility); err != nil {
			t.Fatal(err)
		}
		waitFor(t, tt, "accessibility prompt hides once permission granted", func() bool {
			return !ctrl.Snapshot().Settings.DisablePhoneRemote &&
				!tt.HasText("需要辅助功能权限才能遥控 Mac") &&
				!tt.HasText("打开权限设置")
		})

		// Navigating to Voice & Models should show clean state (no false unsaved changes badge).
		if err := tt.Click("语音与模型"); err != nil {
			t.Fatal(err)
		}
		waitFor(t, tt, "settings page is clean after immediate remote toggles", func() bool {
			return tt.HasText("语音转文字") && !tt.HasText("你有未保存的更改")
		})

		assertNoReactiveBugs(t, tt)
	})

	t.Run("connected state shows remote badge, toggles cleanly, and syncs external snapshots without loops", func(t *testing.T) {
		ctrl := newFakeController(true)
		ctrl.snap.Settings.Language = domain.LanguageEnglish
		ctrl.snap.Permissions.Accessibility = domain.PermissionDenied

		phone := newFakePhoneMicService(domain.PhoneMicState{
			HostName:  "elm.local",
			LocalIPs:  []string{"192.168.1.10"},
			Connected: true,
			Route:     "lan",
			PeerIP:    "192.168.1.88",
			Rate:      16000,
			Packets:   420,
			Level:     0.25,
			Control:   true,
		})
		opts := newTestOptions(ctrl, PagePhonePairing, nil)
		opts.PhoneMic = phone

		tr := &i18n.Translator{}
		tt := mygoui.NewTester(NewMainView(ctrl, tr, opts), 1040, 1180)
		if tt.HasText("Permission setup") {
			t.Fatal(tt.Texts())
		}

		waitFor(t, tt, "connected phone mic shows Remote On badge and accessibility banner", func() bool {
			return tt.HasText("Connected") &&
				tt.HasText("Remote On") &&
				tt.HasText("Allow LAN Phone Remote") &&
				tt.HasText("Accessibility permission required for Mac remote") &&
				tt.HasText("Open Permission Settings")
		})

		// Clicking Open Permission Settings invokes OpenPermissionSettings(PermissionAccessibility).
		if err := tt.Click("Open Permission Settings"); err != nil {
			t.Fatal(err)
		}
		waitFor(t, tt, "accessibility settings opened", func() bool {
			ctrl.mu.Lock()
			defer ctrl.mu.Unlock()
			return len(ctrl.openedPermSettings) == 1 &&
				ctrl.openedPermSettings[0] == domain.PermissionAccessibility
		})

		// Toggle remote OFF while connected -> badge switches to Remote Paused and prompt hides.
		if err := tt.Click("Allow LAN Phone Remote"); err != nil {
			t.Fatal(err)
		}
		waitFor(t, tt, "remote paused badge shown and prompt hidden", func() bool {
			return ctrl.Snapshot().Settings.DisablePhoneRemote &&
				tt.HasText("Remote Paused") &&
				!tt.HasText("Remote On") &&
				!tt.HasText("Accessibility permission required for Mac remote")
		})

		// External snapshot update enables remote again -> UI syncs without triggering another UpdateSettings call.
		ext := ctrl.Snapshot().Settings
		ext.DisablePhoneRemote = false
		if err := ctrl.UpdateSettings(context.Background(), ext); err != nil {
			t.Fatal(err)
		}
		waitFor(t, tt, "external snapshot re-enables remote UI", func() bool {
			return tt.HasText("Remote On") &&
				!tt.HasText("Remote Paused") &&
				tt.HasText("Accessibility permission required for Mac remote")
		})
		// Pump a few frames and ensure UpdateSettings count stayed at 2 (1 user toggle + 1 external call).
		for i := 0; i < 5; i++ {
			tt.Frame()
		}
		ctrl.mu.Lock()
		callCount := len(ctrl.updateSettingsCall)
		ctrl.mu.Unlock()
		if callCount != 2 {
			t.Fatalf("expected 2 UpdateSettings calls (no reactive loop on external snapshot), got %d", callCount)
		}

		assertNoReactiveBugs(t, tt)
	})

	t.Run("preserves unsaved settings draft when toggling remote control", func(t *testing.T) {
		ctrl := newFakeController(true)
		ctrl.snap.Settings.Language = domain.LanguageChinese
		ctrl.snap.Settings.AutoPolish = true
		ctrl.snap.Permissions.Accessibility = domain.PermissionGranted
		ctrl.devices = nil

		phone := newFakePhoneMicService(domain.PhoneMicState{
			HostName:  "elm.local",
			LocalIPs:  []string{"192.168.1.10"},
			Connected: true,
			Route:     "lan",
			PeerIP:    "192.168.1.88",
			Control:   true,
		})
		opts := newTestOptions(ctrl, PageSettings, nil)
		opts.PhoneMic = phone

		tr := &i18n.Translator{}
		tt := mygoui.NewTester(NewMainView(ctrl, tr, opts), 1040, 1500)

		// Make an unsaved edit in AI Polish settings on Setup Tab 0.
		waitFor(t, tt, "AI polish switch visible", func() bool {
			return tt.HasText("开启 AI 润色")
		})
		if err := tt.Click("开启 AI 润色"); err != nil {
			t.Fatal(err)
		}
		waitFor(t, tt, "settings marked dirty", func() bool {
			return tt.HasText("你有未保存的更改")
		})

		phone.setState(func(st *domain.PhoneMicState) { st.ControllerDeviceID = "phone" })
		waitFor(t, tt, "controller selected without saving AI edits", func() bool {
			settings := ctrl.Snapshot().Settings
			return settings.AudioDeviceID == phonemic.DeviceID && settings.AutoPolish && tt.HasText("你有未保存的更改")
		})

		// Switch to System -> Devices & Sync and toggle phone remote OFF.
		if err := tt.Click("系统与设备"); err != nil {
			t.Fatal(err)
		}
		syncClick(t, tt, "多设备与同步")
		waitFor(t, tt, "remote switch visible on devices tab", func() bool {
			return tt.HasText("允许局域网手机遥控")
		})
		if err := tt.Click("允许局域网手机遥控"); err != nil {
			t.Fatal(err)
		}
		waitFor(t, tt, "remote disabled immediately without saving unsaved AutoPolish draft", func() bool {
			snap := ctrl.Snapshot()
			return snap.Settings.DisablePhoneRemote && snap.Settings.AutoPolish
		})

		// Returning to Voice & Models still preserves dirty state and unsaved AutoPolish draft.
		if err := tt.Click("语音与模型"); err != nil {
			t.Fatal(err)
		}
		waitFor(t, tt, "unsaved changes preserved in settings", func() bool {
			return tt.HasText("你有未保存的更改")
		})

		// Saving Settings now persists AutoPolish=false while keeping DisablePhoneRemote=true.
		if err := tt.Click("保存设置"); err != nil {
			t.Fatal(err)
		}
		waitFor(t, tt, "saving settings preserves DisablePhoneRemote=true and saves AutoPolish=false", func() bool {
			snap := ctrl.Snapshot()
			return snap.Settings.DisablePhoneRemote && !snap.Settings.AutoPolish && !tt.HasText("你有未保存的更改")
		})

		assertNoReactiveBugs(t, tt)
	})
}

func TestPhoneMicTrackpadDragToggles(t *testing.T) {
	t.Run("defaults both enabled, toggles persist immediately, and syncs external snapshots cleanly", func(t *testing.T) {
		ctrl := newFakeController(true)
		ctrl.snap.Settings.Language = domain.LanguageChinese
		ctrl.snap.Permissions.Accessibility = domain.PermissionGranted
		ctrl.devices = nil

		phone := newFakePhoneMicService(domain.PhoneMicState{
			HostName:  "elm.local",
			LocalIPs:  []string{"192.168.1.10"},
			Connected: true,
			Route:     "lan",
			PeerIP:    "192.168.1.88",
			Control:   true,
		})
		opts := newTestOptions(ctrl, PagePhonePairing, nil)
		opts.PhoneMic = phone

		tr := &i18n.Translator{}
		tt := mygoui.NewTester(NewMainView(ctrl, tr, opts), 1040, 1280)

		waitFor(t, tt, "trackpad drag section and switches visible", func() bool {
			return tt.HasText("触控板拖拽") &&
				tt.HasText("三指拖拽") &&
				tt.HasText("双击按住拖拽")
		})
		if got := ctrl.Snapshot().Settings.PhoneTrackpad.Normalized().DragMode; got != domain.TrackpadDragBoth {
			t.Fatalf("expected default DragMode=both, got %q", got)
		}

		// Turn OFF Three-finger drag -> saves double_tap.
		if err := tt.Click("三指拖拽"); err != nil {
			t.Fatal(err)
		}
		waitFor(t, tt, "DragMode saved as double_tap", func() bool {
			return ctrl.Snapshot().Settings.PhoneTrackpad.DragMode == domain.TrackpadDragDoubleTap
		})

		// Turn OFF Double-tap drag -> saves off.
		if err := tt.Click("双击按住拖拽"); err != nil {
			t.Fatal(err)
		}
		waitFor(t, tt, "DragMode saved as off", func() bool {
			return ctrl.Snapshot().Settings.PhoneTrackpad.DragMode == domain.TrackpadDragOff
		})

		// Turn ON Three-finger drag -> saves three_finger.
		if err := tt.Click("三指拖拽"); err != nil {
			t.Fatal(err)
		}
		waitFor(t, tt, "DragMode saved as three_finger", func() bool {
			return ctrl.Snapshot().Settings.PhoneTrackpad.DragMode == domain.TrackpadDragThreeFinger
		})

		// Turn ON Double-tap drag -> saves both.
		if err := tt.Click("双击按住拖拽"); err != nil {
			t.Fatal(err)
		}
		waitFor(t, tt, "DragMode saved as both", func() bool {
			return ctrl.Snapshot().Settings.PhoneTrackpad.DragMode == domain.TrackpadDragBoth
		})

		// External snapshot update (e.g. from iCloud sync) updates without triggering reactive UpdateSettings loops.
		ctrl.mu.Lock()
		beforeCalls := len(ctrl.updateSettingsCall)
		ctrl.mu.Unlock()
		ext := ctrl.Snapshot().Settings
		ext.PhoneTrackpad = domain.RemoteTrackpadSettings{DragMode: domain.TrackpadDragThreeFinger}
		if err := ctrl.UpdateSettings(context.Background(), ext); err != nil {
			t.Fatal(err)
		}
		for range 5 {
			tt.Frame()
		}
		ctrl.mu.Lock()
		afterCalls := len(ctrl.updateSettingsCall)
		ctrl.mu.Unlock()
		if afterCalls != beforeCalls+1 {
			t.Fatalf("expected %d UpdateSettings calls after external snapshot, got %d", beforeCalls+1, afterCalls)
		}

		// Disabling remote control hides the trackpad drag section; re-enabling shows it again.
		if err := tt.Click("允许局域网手机遥控"); err != nil {
			t.Fatal(err)
		}
		waitFor(t, tt, "trackpad drag section hidden when remote disabled", func() bool {
			return ctrl.Snapshot().Settings.DisablePhoneRemote && !tt.HasText("触控板拖拽")
		})
		if err := tt.Click("允许局域网手机遥控"); err != nil {
			t.Fatal(err)
		}
		waitFor(t, tt, "trackpad drag section visible again when remote re-enabled", func() bool {
			return !ctrl.Snapshot().Settings.DisablePhoneRemote && tt.HasText("触控板拖拽")
		})

		assertNoReactiveBugs(t, tt)
	})

	t.Run("preserves unsaved settings draft when toggling trackpad drag options", func(t *testing.T) {
		ctrl := newFakeController(true)
		ctrl.snap.Settings.Language = domain.LanguageChinese
		ctrl.snap.Settings.AutoPolish = true
		ctrl.snap.Permissions.Accessibility = domain.PermissionGranted
		ctrl.devices = nil

		phone := newFakePhoneMicService(domain.PhoneMicState{
			HostName:  "elm.local",
			LocalIPs:  []string{"192.168.1.10"},
			Connected: true,
			Route:     "lan",
			PeerIP:    "192.168.1.88",
			Control:   true,
		})
		opts := newTestOptions(ctrl, PageSettings, nil)
		opts.PhoneMic = phone

		tr := &i18n.Translator{}
		tt := mygoui.NewTester(NewMainView(ctrl, tr, opts), 1040, 1500)

		waitFor(t, tt, "AI polish switch visible", func() bool {
			return tt.HasText("开启 AI 润色")
		})
		if err := tt.Click("开启 AI 润色"); err != nil {
			t.Fatal(err)
		}
		waitFor(t, tt, "settings marked dirty", func() bool {
			return tt.HasText("你有未保存的更改")
		})

		// Switch to System -> Devices & Sync and turn OFF Three-finger drag.
		if err := tt.Click("系统与设备"); err != nil {
			t.Fatal(err)
		}
		syncClick(t, tt, "多设备与同步")
		waitFor(t, tt, "three-finger drag switch visible on devices tab", func() bool {
			return tt.HasText("三指拖拽")
		})
		if err := tt.Click("三指拖拽"); err != nil {
			t.Fatal(err)
		}
		waitFor(t, tt, "trackpad drag saved immediately without overwriting unsaved AutoPolish draft", func() bool {
			snap := ctrl.Snapshot()
			return snap.Settings.PhoneTrackpad.DragMode == domain.TrackpadDragDoubleTap && snap.Settings.AutoPolish
		})

		// Returning to Voice & Models still preserves unsaved changes banner.
		if err := tt.Click("语音与模型"); err != nil {
			t.Fatal(err)
		}
		waitFor(t, tt, "unsaved changes preserved in settings", func() bool {
			return tt.HasText("你有未保存的更改")
		})

		// Saving Setup persists AutoPolish=false while preserving PhoneTrackpad=double_tap.
		if err := tt.Click("保存设置"); err != nil {
			t.Fatal(err)
		}
		waitFor(t, tt, "saving settings preserves PhoneTrackpad=double_tap and saves AutoPolish=false", func() bool {
			snap := ctrl.Snapshot()
			return snap.Settings.PhoneTrackpad.DragMode == domain.TrackpadDragDoubleTap &&
				!snap.Settings.AutoPolish &&
				!tt.HasText("你有未保存的更改")
		})

		assertNoReactiveBugs(t, tt)
	})
}

func TestPhoneMicTouchBarAndClipboardSyncControls(t *testing.T) {
	t.Run("defaults enabled/smart, persists immediately, and syncs external snapshots without loops", func(t *testing.T) {
		ctrl := newFakeController(true)
		ctrl.snap.Settings.Language = domain.LanguageChinese
		ctrl.snap.Permissions.Accessibility = domain.PermissionGranted
		ctrl.devices = nil

		phone := newFakePhoneMicService(domain.PhoneMicState{
			HostName:  "elm.local",
			LocalIPs:  []string{"192.168.1.10"},
			Connected: true,
			Route:     "lan",
			PeerIP:    "192.168.1.88",
			Control:   true,
		})
		opts := newTestOptions(ctrl, PagePhonePairing, nil)
		opts.PhoneMic = phone

		tr := &i18n.Translator{}
		tt := mygoui.NewTester(NewMainView(ctrl, tr, opts), 1040, 1600)

		waitFor(t, tt, "Touch Bar and Clipboard Sync controls visible", func() bool {
			return tt.HasText("动态 Touch Bar") &&
				tt.HasText("跨端剪贴板同步") &&
				tt.HasText("智能防冲突") &&
				tt.HasText("全自动") &&
				tt.HasText("仅手动") &&
				tt.HasText("关闭")
		})
		if ctrl.Snapshot().Settings.TouchBar.Disabled {
			t.Fatalf("expected TouchBar to default to enabled")
		}
		if got := ctrl.Snapshot().Settings.ClipboardSync.Normalized().Mode; got != domain.ClipboardSyncSmart {
			t.Fatalf("expected default ClipboardSync mode=smart, got %q", got)
		}

		// Toggle Touch Bar OFF and back ON.
		if err := tt.Click("动态 Touch Bar"); err != nil {
			t.Fatal(err)
		}
		waitFor(t, tt, "TouchBar disabled immediately", func() bool {
			return ctrl.Snapshot().Settings.TouchBar.Disabled
		})
		if err := tt.Click("动态 Touch Bar"); err != nil {
			t.Fatal(err)
		}
		waitFor(t, tt, "TouchBar re-enabled immediately", func() bool {
			return !ctrl.Snapshot().Settings.TouchBar.Disabled
		})

		// Switch Clipboard Sync modes through segmented control.
		for _, step := range []struct {
			label string
			want  domain.ClipboardSyncMode
		}{
			{"全自动", domain.ClipboardSyncAuto},
			{"仅手动", domain.ClipboardSyncManual},
			{"关闭", domain.ClipboardSyncOff},
			{"智能防冲突", domain.ClipboardSyncSmart},
		} {
			if err := tt.Click(step.label); err != nil {
				t.Fatalf("click %q: %v", step.label, err)
			}
			waitFor(t, tt, "clipboard mode persisted as "+string(step.want), func() bool {
				return ctrl.Snapshot().Settings.ClipboardSync.Mode == step.want
			})
		}

		// External snapshot update (e.g. from iCloud sync) must NOT trigger reactive UpdateSettings loops.
		ctrl.mu.Lock()
		beforeCalls := len(ctrl.updateSettingsCall)
		ctrl.mu.Unlock()
		ext := ctrl.Snapshot().Settings
		ext.TouchBar.Disabled = true
		ext.ClipboardSync = domain.ClipboardSyncSettings{Mode: domain.ClipboardSyncManual}
		if err := ctrl.UpdateSettings(context.Background(), ext); err != nil {
			t.Fatal(err)
		}
		for range 5 {
			tt.Frame()
		}
		ctrl.mu.Lock()
		afterCalls := len(ctrl.updateSettingsCall)
		ctrl.mu.Unlock()
		if afterCalls != beforeCalls+1 {
			t.Fatalf("expected %d UpdateSettings calls after external snapshot, got %d", beforeCalls+1, afterCalls)
		}

		// Disabling remote hides both controls; re-enabling shows them again.
		if err := tt.Click("允许局域网手机遥控"); err != nil {
			t.Fatal(err)
		}
		waitFor(t, tt, "Touch Bar and Clipboard Sync hidden when remote disabled", func() bool {
			return ctrl.Snapshot().Settings.DisablePhoneRemote &&
				!tt.HasText("动态 Touch Bar") &&
				!tt.HasText("跨端剪贴板同步")
		})
		if err := tt.Click("允许局域网手机遥控"); err != nil {
			t.Fatal(err)
		}
		waitFor(t, tt, "Touch Bar and Clipboard Sync restored when remote re-enabled", func() bool {
			return !ctrl.Snapshot().Settings.DisablePhoneRemote &&
				tt.HasText("动态 Touch Bar") &&
				tt.HasText("跨端剪贴板同步")
		})

		assertNoReactiveBugs(t, tt)
	})

	t.Run("preserves unsaved settings draft when toggling Touch Bar and Clipboard Sync mode", func(t *testing.T) {
		ctrl := newFakeController(true)
		ctrl.snap.Settings.Language = domain.LanguageChinese
		ctrl.snap.Settings.AutoPolish = true
		ctrl.snap.Permissions.Accessibility = domain.PermissionGranted
		ctrl.devices = nil

		phone := newFakePhoneMicService(domain.PhoneMicState{
			HostName:  "elm.local",
			LocalIPs:  []string{"192.168.1.10"},
			Connected: true,
			Route:     "lan",
			PeerIP:    "192.168.1.88",
			Control:   true,
		})
		opts := newTestOptions(ctrl, PageSettings, nil)
		opts.PhoneMic = phone

		tr := &i18n.Translator{}
		tt := mygoui.NewTester(NewMainView(ctrl, tr, opts), 1040, 1600)

		waitFor(t, tt, "AI polish switch visible", func() bool {
			return tt.HasText("开启 AI 润色")
		})
		if err := tt.Click("开启 AI 润色"); err != nil {
			t.Fatal(err)
		}
		waitFor(t, tt, "settings marked dirty", func() bool {
			return tt.HasText("你有未保存的更改")
		})

		// Switch to System -> Devices & Sync and toggle Touch Bar OFF + Clipboard Sync to Auto.
		if err := tt.Click("系统与设备"); err != nil {
			t.Fatal(err)
		}
		syncClick(t, tt, "多设备与同步")
		waitFor(t, tt, "Touch Bar and Clipboard Sync visible on devices tab", func() bool {
			return tt.HasText("动态 Touch Bar") && tt.HasText("全自动")
		})
		if err := tt.Click("动态 Touch Bar"); err != nil {
			t.Fatal(err)
		}
		waitFor(t, tt, "TouchBar disabled immediately without saving AutoPolish draft", func() bool {
			snap := ctrl.Snapshot()
			return snap.Settings.TouchBar.Disabled && snap.Settings.AutoPolish
		})
		if err := tt.Click("全自动"); err != nil {
			t.Fatal(err)
		}
		waitFor(t, tt, "ClipboardSync saved as auto without saving AutoPolish draft", func() bool {
			snap := ctrl.Snapshot()
			return snap.Settings.ClipboardSync.Mode == domain.ClipboardSyncAuto &&
				snap.Settings.TouchBar.Disabled &&
				snap.Settings.AutoPolish
		})

		// Returning to Voice & Models still preserves unsaved changes banner.
		if err := tt.Click("语音与模型"); err != nil {
			t.Fatal(err)
		}
		waitFor(t, tt, "unsaved changes preserved in settings", func() bool {
			return tt.HasText("你有未保存的更改")
		})

		// Saving Setup persists AutoPolish=false while preserving TouchBar=disabled and ClipboardSync=auto.
		if err := tt.Click("保存设置"); err != nil {
			t.Fatal(err)
		}
		waitFor(t, tt, "saving settings preserves TouchBar and ClipboardSync and saves AutoPolish=false", func() bool {
			snap := ctrl.Snapshot()
			return snap.Settings.TouchBar.Disabled &&
				snap.Settings.ClipboardSync.Mode == domain.ClipboardSyncAuto &&
				!snap.Settings.AutoPolish &&
				!tt.HasText("你有未保存的更改")
		})

		assertNoReactiveBugs(t, tt)
	})
}
