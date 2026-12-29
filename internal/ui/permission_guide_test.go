package ui

import (
	"context"
	"errors"
	"sync"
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
			!tt.HasText("Voice & Polish") &&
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
		return tt.HasText("Voice & Polish") &&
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
			return tt.HasText("Voice & Polish") &&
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
				!tt.HasText("Voice & Polish")
		})
		assertNoReactiveBugs(t, tt)
	})

	t.Run("cloud speech permission is recommended and does not interrupt", func(t *testing.T) {
		ctrl := newFakeController(true)
		ctrl.snap.Settings.STT.Provider = domain.STTOpenAI
		ctrl.snap.Permissions.SpeechRecognition = domain.PermissionDenied
		tt := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, newTestOptions(ctrl, PageHome, nil)), 980, 680)

		waitFor(t, tt, "workspace when only recommended speech permission is missing", func() bool {
			return tt.HasText("Voice & Polish") &&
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
		return tt.HasText("Voice & Polish") &&
			tt.HasText("v9.9.9") &&
			!tt.HasText("Fix permissions")
	})

	granted := ctrl.Snapshot().Permissions
	missing := granted
	missing.Accessibility = domain.PermissionDenied
	missing.InputMonitoring = domain.PermissionNotDetermined
	ctrl.setPermissions(missing)

	waitFor(t, tt, "sidebar reminder without leaving the workspace", func() bool {
		return tt.HasText("Voice & Polish") &&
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
			!tt.HasText("Voice & Polish")
	})

	if err := tt.Click("Open in Settings"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "guide jumps to basics and permissions", func() bool {
		return tt.HasText("General & Permissions") &&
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

func TestDragGuideCallbackAndFallback(t *testing.T) {
	t.Run("permission guide modal invokes guide and onGranted refreshes immediately", func(t *testing.T) {
		ctrl := newFakeController(true)
		ctrl.snap.Permissions.Accessibility = domain.PermissionDenied
		ctrl.snap.Permissions.InputMonitoring = domain.PermissionDenied
		var (
			mu         sync.Mutex
			calledWith []domain.Permission
			release    = make(chan struct{})
		)
		opts := newTestOptions(ctrl, PageHome, nil)
		opts.GuidePermission = func(_ context.Context, p domain.Permission, onGranted func()) (bool, error) {
			mu.Lock()
			calledWith = append(calledWith, p)
			mu.Unlock()
			if p == domain.PermissionAccessibility {
				next := ctrl.Snapshot().Permissions
				next.Accessibility = domain.PermissionGranted
				ctrl.mu.Lock()
				ctrl.snap.Permissions = next
				ctrl.mu.Unlock()
				onGranted()
				<-release
				return true, nil
			}
			return false, nil
		}
		defer close(release)

		tt := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 980, 680)
		syncClick(t, tt, "Fix permissions")
		waitFor(t, tt, "guide modal on accessibility", func() bool {
			return tt.HasText("Permission setup") && tt.HasText("Accessibility")
		})

		checksBefore := ctrl.permChecks
		if err := tt.Click("Open System Settings Accessibility"); err != nil {
			t.Fatal(err)
		}
		waitFor(t, tt, "guide callback invoked and status refreshed before guide returns", func() bool {
			mu.Lock()
			gotGuide := len(calledWith) == 1 && calledWith[0] == domain.PermissionAccessibility
			mu.Unlock()
			ctrl.mu.Lock()
			refreshed := ctrl.permChecks > checksBefore
			opened := len(ctrl.openedPermSettings)
			ctrl.mu.Unlock()
			return gotGuide && refreshed && opened == 0 && tt.HasText("Granted")
		})

		if err := tt.Click("Next"); err != nil {
			t.Fatal(err)
		}
		waitFor(t, tt, "guide modal on input monitoring", func() bool {
			return tt.HasText("Input Monitoring")
		})
		if err := tt.Click("Open System Settings Input Monitoring"); err != nil {
			t.Fatal(err)
		}
		waitFor(t, tt, "input monitoring guide callback invoked", func() bool {
			mu.Lock()
			defer mu.Unlock()
			return len(calledWith) == 2 && calledWith[1] == domain.PermissionInputMonitoring
		})
		assertNoReactiveBugs(t, tt)
	})

	t.Run("onboarding invokes guide for accessibility", func(t *testing.T) {
		ctrl := newFakeController(false)
		ctrl.snap.Permissions.Microphone = domain.PermissionGranted
		ctrl.snap.Permissions.SpeechRecognition = domain.PermissionGranted
		ctrl.snap.Permissions.Accessibility = domain.PermissionDenied
		var (
			mu         sync.Mutex
			calledWith []domain.Permission
		)
		opts := newTestOptions(ctrl, PageHome, nil)
		opts.GuidePermission = func(_ context.Context, p domain.Permission, _ func()) (bool, error) {
			mu.Lock()
			calledWith = append(calledWith, p)
			mu.Unlock()
			return false, nil
		}

		tt := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 980, 680)
		waitFor(t, tt, "onboarding accessibility open settings button", func() bool {
			return tt.HasText("Open System Settings")
		})
		if err := tt.Click("Open System Settings Accessibility"); err != nil {
			t.Fatal(err)
		}
		waitFor(t, tt, "onboarding called guide", func() bool {
			mu.Lock()
			defer mu.Unlock()
			return len(calledWith) == 1 && calledWith[0] == domain.PermissionAccessibility
		})
		assertNoReactiveBugs(t, tt)
	})

	t.Run("settings page falls back to OpenSettings on ErrUnsupported", func(t *testing.T) {
		ctrl := newFakeController(true)
		ctrl.snap.Permissions.Accessibility = domain.PermissionDenied
		ctrl.snap.Permissions.InputMonitoring = domain.PermissionDenied
		var (
			mu         sync.Mutex
			guideCalls []domain.Permission
		)
		opts := newTestOptions(ctrl, PageSystem, nil)
		opts.GuidePermission = func(_ context.Context, p domain.Permission, _ func()) (bool, error) {
			mu.Lock()
			guideCalls = append(guideCalls, p)
			mu.Unlock()
			return false, errors.ErrUnsupported
		}

		tt := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 980, 680)
		waitFor(t, tt, "settings basics page", func() bool {
			return tt.HasText("Shortcuts & Output") && tt.HasText("General & Permissions")
		})
		if err := tt.Click("General & Permissions"); err != nil {
			t.Fatal(err)
		}
		tt.Scroll(mygoui.Point{X: 600, Y: 400}, 0, 800)
		tt.Frame()
		waitFor(t, tt, "settings permissions section", func() bool {
			return tt.HasText("System Permissions")
		})

		if err := tt.Click("Open System Settings Accessibility"); err != nil {
			t.Fatal(err)
		}
		if err := tt.Click("Open System Settings Input Monitoring"); err != nil {
			t.Fatal(err)
		}
		waitFor(t, tt, "ErrUnsupported falls back to OpenSettings", func() bool {
			mu.Lock()
			gLen := len(guideCalls)
			mu.Unlock()
			ctrl.mu.Lock()
			oLen := len(ctrl.openedPermSettings)
			ctrl.mu.Unlock()
			return gLen == 2 && oLen == 2
		})
		assertNoReactiveBugs(t, tt)
	})
}
