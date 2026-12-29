package ui

import (
	"testing"
	"time"

	mygoui "github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/i18n"
	"github.com/ybbapp/mypeless/internal/updater"
)

func TestDockPriorityAndPopover(t *testing.T) {
	ctrl := newFakeController(true)
	granted := ctrl.snap.Permissions
	ctrl.snap.Permissions.Microphone = domain.PermissionDenied
	ctrl.snap.Permissions.Accessibility = domain.PermissionDenied
	ctrl.snap.Sync.EndpointPending = true
	opts := newTestOptions(ctrl, PageHome, nil)
	opts.UpdateFeed = NewUpdateFeed()
	opts.UpdateFeed.Publish(updater.UpdateSnapshot{Phase: updater.PhaseReadyToRestart, TargetVersion: "2"})
	tt := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 980, 680)
	waitFor(t, tt, "blocked", func() bool {
		return tt.HasText("Permissions needed") && tt.HasText("+3") && !tt.HasText("Restart to update")
	})
	syncClick(t, tt, "+3")
	waitFor(t, tt, "all notices", func() bool {
		return tt.HasText("Review synced servers") && tt.HasText("Restart to update") && tt.HasText("Dictation in other apps is off")
	})
	syncClick(t, tt, "Later")
	waitFor(t, tt, "dismissed", func() bool { return tt.HasText("+2") && !tt.HasText("Restart to update") })
	ctrl.setPermissions(granted)
	waitFor(t, tt, "sync", func() bool { return tt.HasText("Review synced servers") && !tt.HasText("Permissions needed") })
	syncClick(t, tt, "Review")
	waitFor(t, tt, "review page", func() bool { return tt.HasText("Devices & Sync") })
	opts.UpdateFeed.Publish(updater.UpdateSnapshot{Phase: updater.PhaseUpdateRequired, Incompatible: true, TargetVersion: "3"})
	waitFor(t, tt, "incompatible", func() bool { return tt.HasText("Update to v3") && !tt.HasText("Review synced servers") })
	assertNoReactiveBugs(t, tt)
}

func TestSavePillAndToastBounds(t *testing.T) {
	ctrl := newFakeController(true)
	opts := newTestOptions(ctrl, PageHome, nil)
	var state *appState
	tt := mygoui.NewTester(func() {
		state = newAppState(ctrl, &i18n.Translator{}, opts, mygoui.Current())
		state.mount()
		renderMainShell(state)
	}, 980, 680)
	if tt.HasText("Save Settings") {
		t.Fatal(tt.Texts())
	}
	state.toast("One")
	state.toast("Two")
	state.toast("Three")
	state.toast("Three")
	tt.Frame()
	if tt.HasText("One") || len(state.toasts.Peek()) != 2 {
		t.Fatal(tt.Texts())
	}
	check := func(bottom float32) {
		t.Helper()
		r, ok := tt.Find("Notifications")
		if !ok || r.X != sidebarWidth+12 || r.Y+r.H != 680-bottom {
			t.Fatalf("toast bounds %+v, bottom %v", r, bottom)
		}
	}
	check(16)
	syncClick(t, tt, "System & Devices")
	syncClick(t, tt, "General & Permissions")
	syncClick(t, tt, "Launch at Startup")
	tt.Frame()
	check(72)
	syncClick(t, tt, "Home")
	waitFor(t, tt, "origin", func() bool { return tt.HasText("Unsaved changes in System & Devices") })
	syncClick(t, tt, "Discard")
	tt.Frame()
	check(16)
	syncClick(t, tt, "System & Devices")
	syncClick(t, tt, "General & Permissions")
	syncClick(t, tt, "Launch at Startup")
	tt.KeyPress(mygoui.Cmd, mygoui.KeyS)
	waitFor(t, tt, "saved", func() bool { return ctrl.Snapshot().Settings.OpenAtLogin && !tt.HasText("Save Settings") })
	tt.Advance(3 * time.Second)
	if tt.HasText("Notifications") {
		t.Fatal(tt.Texts())
	}
	assertNoReactiveBugs(t, tt)
}

func TestHomeAudioLinks(t *testing.T) {
	ctrl := newFakeController(true)
	opts := newTestOptions(ctrl, PageHome, nil)
	tt := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 980, 600)
	var top float32
	for _, label := range []string{"Microphone", "Speech Recognition"} {
		syncClick(t, tt, label)
		tt.Frame()
		r, ok := tt.Find("Test Microphone")
		if !ok {
			t.Fatal(tt.Texts())
		}
		if label == "Microphone" {
			top = r.Y
		} else if r.Y >= top {
			t.Fatalf("%s: mic y %v", label, r.Y)
		}
		syncClick(t, tt, "Home")
	}
	assertNoReactiveBugs(t, tt)
}
