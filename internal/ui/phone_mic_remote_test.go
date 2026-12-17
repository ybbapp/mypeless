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
		opts := newTestOptions(ctrl, PageHome, nil)
		opts.PhoneMic = phone

		tr := &i18n.Translator{}
		tt := mygoui.NewTester(NewMainView(ctrl, tr, opts), 1040, 820)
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

		// Navigating to Settings should show clean state (no false unsaved changes badge).
		if err := tt.Click("声音与识别"); err != nil {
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
		opts := newTestOptions(ctrl, PageHome, nil)
		opts.PhoneMic = phone

		tr := &i18n.Translator{}
		tt := mygoui.NewTester(NewMainView(ctrl, tr, opts), 1040, 820)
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

		// Make an unsaved edit in AI Polish settings.
		if err := tt.Click("AI 润色与模型"); err != nil {
			t.Fatal(err)
		}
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

		// Switch to Home and toggle phone remote OFF.
		if err := tt.Click("首页"); err != nil {
			t.Fatal(err)
		}
		waitFor(t, tt, "remote switch visible on home", func() bool {
			return tt.HasText("允许局域网手机遥控")
		})
		if err := tt.Click("允许局域网手机遥控"); err != nil {
			t.Fatal(err)
		}
		waitFor(t, tt, "remote disabled immediately without saving unsaved AutoPolish draft", func() bool {
			snap := ctrl.Snapshot()
			return snap.Settings.DisablePhoneRemote && snap.Settings.AutoPolish
		})

		// Returning to Settings still preserves dirty state and unsaved AutoPolish draft.
		if err := tt.Click("AI 润色与模型"); err != nil {
			t.Fatal(err)
		}
		waitFor(t, tt, "unsaved changes preserved in settings", func() bool {
			return tt.HasText("你有未保存的更改")
		})

		// Saving Settings now persists AutoPolish=false while keeping DisablePhoneRemote=true.
		if err := tt.Click("Save Settings"); err != nil {
			t.Fatal(err)
		}
		waitFor(t, tt, "saving settings preserves DisablePhoneRemote=true and saves AutoPolish=false", func() bool {
			snap := ctrl.Snapshot()
			return snap.Settings.DisablePhoneRemote && !snap.Settings.AutoPolish && !tt.HasText("你有未保存的更改")
		})

		assertNoReactiveBugs(t, tt)
	})
}
