package ui

import (
	"testing"

	mygoui "github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/i18n"
)

func TestPermissionGuideOpensManually(t *testing.T) {
	ctrl := newFakeController(true)
	ctrl.snap.Permissions.Accessibility = domain.PermissionDenied
	ctrl.snap.Permissions.InputMonitoring = domain.PermissionNotDetermined
	ctrl.snap.Permissions.ScreenRecording = domain.PermissionDenied
	tr := &i18n.Translator{}
	tt := mygoui.NewTester(NewMainView(ctrl, tr, newTestOptions(ctrl, PageHome, nil)), 980, 680)

	if tt.HasText("Permission setup") {
		t.Fatal(tt.Texts())
	}
	syncClick(t, tt, "Fix permissions")
	waitFor(t, tt, "manual permission guide", func() bool {
		return tt.HasText("Permission setup") &&
			tt.HasText("Step 2 of 4") &&
			tt.HasText("Accessibility") &&
			tt.HasText("Required") &&
			tt.HasText("Not granted") &&
			tt.HasText("Denied") &&
			!tt.HasText("Current Configuration") &&
			!tt.HasText("Screen Recording")
	})

	checks := ctrl.permChecks
	if err := tt.Click("Check again"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "permission recheck", func() bool {
		ctrl.mu.Lock()
		defer ctrl.mu.Unlock()
		return ctrl.permChecks > checks
	})

	if err := tt.Click("Grant permission Accessibility"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("Open System Settings Accessibility"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "accessibility request and settings", func() bool {
		ctrl.mu.Lock()
		defer ctrl.mu.Unlock()
		return len(ctrl.requestedPerms) == 1 && ctrl.requestedPerms[0] == domain.PermissionAccessibility &&
			len(ctrl.openedPermSettings) == 1 && ctrl.openedPermSettings[0] == domain.PermissionAccessibility
	})

	if err := tt.Click("Later"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "workspace after later, with sidebar reminder", func() bool {
		return tt.HasText("Current Configuration") &&
			tt.HasText("Dictation in other apps is off") &&
			tt.HasText("Fix permissions") &&

			!tt.HasText("Permission setup")
	})

	assertNoReactiveBugs(t, tt)
}

func TestPermissionGuideStaysQuietWhenRequiredReady(t *testing.T) {
	t.Run("granted required permissions do not interrupt", func(t *testing.T) {
		ctrl := newFakeController(true)
		ctrl.snap.Permissions.ScreenRecording = domain.PermissionDenied
		opts := newTestOptions(ctrl, PageHome, nil)
		opts.AppVersion = "9.9.9"
		tt := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 980, 680)

		waitFor(t, tt, "workspace without permission guide", func() bool {
			return tt.HasText("Current Configuration") &&
				tt.HasText("v9.9.9") &&
				!tt.HasText("Permission setup") &&
				!tt.HasText("Dictation in other apps is off") &&
				!tt.HasText("Fix permissions")
		})
		assertNoReactiveBugs(t, tt)
	})

	t.Run("apple speech permission is required", func(t *testing.T) {
		ctrl := newFakeController(true)
		ctrl.snap.Permissions.SpeechRecognition = domain.PermissionNotDetermined
		tt := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, newTestOptions(ctrl, PageHome, nil)), 980, 680)

		syncClick(t, tt, "Fix permissions")
		waitFor(t, tt, "speech recognition step in the manual guide", func() bool {
			return tt.HasText("Permission setup") &&
				tt.HasText("Speech Recognition") &&
				tt.HasText("Required") &&
				tt.HasText("Not granted") &&
				!tt.HasText("Current Configuration")
		})
		assertNoReactiveBugs(t, tt)
	})

	t.Run("cloud speech permission is recommended and does not interrupt", func(t *testing.T) {
		ctrl := newFakeController(true)
		ctrl.snap.Settings.STT.Provider = domain.STTOpenAI
		ctrl.snap.Permissions.SpeechRecognition = domain.PermissionDenied
		tt := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, newTestOptions(ctrl, PageHome, nil)), 980, 680)

		waitFor(t, tt, "workspace when only recommended speech permission is missing", func() bool {
			return tt.HasText("Current Configuration") &&
				!tt.HasText("Permission setup") &&
				!tt.HasText("Dictation in other apps is off") &&
				!tt.HasText("Fix permissions")
		})
		assertNoReactiveBugs(t, tt)
	})
}

func TestSidebarPermissionAlertDuringUse(t *testing.T) {
	ctrl := newFakeController(true)
	opts := newTestOptions(ctrl, PageHome, nil)
	opts.AppVersion = "9.9.9"
	tt := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 980, 680)

	waitFor(t, tt, "quiet home before a permission loss", func() bool {
		return tt.HasText("Current Configuration") &&
			tt.HasText("v9.9.9") &&
			!tt.HasText("Fix permissions")
	})

	granted := ctrl.Snapshot().Permissions
	missing := granted
	missing.Accessibility = domain.PermissionDenied
	missing.InputMonitoring = domain.PermissionNotDetermined
	ctrl.setPermissions(missing)

	waitFor(t, tt, "sidebar reminder without leaving the workspace", func() bool {
		return tt.HasText("Current Configuration") &&
			tt.HasText("Dictation in other apps is off") &&
			tt.HasText("Fix permissions") &&

			tt.HasText("v9.9.9") &&
			!tt.HasText("Permission setup")
	})

	if err := tt.Click("Fix permissions"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "sidebar opens the permission guide", func() bool {
		return tt.HasText("Permission setup") &&
			tt.HasText("Accessibility") &&
			!tt.HasText("Current Configuration")
	})

	if err := tt.Click("Open in Settings"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "guide jumps to basics and permissions", func() bool {
		return tt.HasText("Shortcuts & General") &&
			tt.HasText("Fix permissions") &&
			!tt.HasText("Permission setup")
	})
	tt.Scroll(mygoui.Point{X: 600, Y: 400}, 0, 800)
	tt.Frame()
	waitFor(t, tt, "settings permissions section", func() bool {
		return tt.HasText("System Permissions") && tt.HasText("Fix permissions")
	})

	ctrl.setPermissions(granted)
	waitFor(t, tt, "sidebar reminder disappears after permissions return", func() bool {
		return !tt.HasText("Fix permissions") &&
			!tt.HasText("Dictation in other apps is off") &&
			tt.HasText("v9.9.9") &&
			tt.HasText("System Permissions")
	})

	assertNoReactiveBugs(t, tt)
}
