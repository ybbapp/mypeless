package ui

import (
	"context"
	"sync"
	"testing"

	mygoui "github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/i18n"
	"github.com/ybbapp/mypeless/internal/unattended"
)

type fakeUnattendedService struct {
	mu           sync.Mutex
	state        unattended.State
	curExe       string
	installErr   error
	uninstallErr error
	installedBin []string
	uninstalls   int
}

func (f *fakeUnattendedService) Status(context.Context) unattended.State {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.state
}

func (f *fakeUnattendedService) CurrentExecutable() (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.curExe, nil
}

func (f *fakeUnattendedService) Install(_ context.Context, bin string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.installedBin = append(f.installedBin, bin)
	if f.installErr != nil {
		return f.installErr
	}
	f.state = unattended.State{
		Supported:       true,
		Installed:       true,
		Running:         true,
		DaemonInstalled: true,
		AgentInstalled:  true,
		BinaryPath:      bin,
		CurrentBinary:   f.curExe,
		Detail:          "running",
	}
	return nil
}

func (f *fakeUnattendedService) Uninstall(context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.uninstalls++
	if f.uninstallErr != nil {
		return f.uninstallErr
	}
	f.state = unattended.State{
		Supported:     true,
		CurrentBinary: f.curExe,
		Detail:        "not_installed",
	}
	return nil
}

func withFakeUnattended(t *testing.T, svc UnattendedService) {
	t.Helper()
	unattendedSvcMu.Lock()
	prev := unattendedSvcFactory
	unattendedSvcFactory = func() UnattendedService { return svc }
	unattendedSvcMu.Unlock()
	t.Cleanup(func() {
		unattendedSvcMu.Lock()
		unattendedSvcFactory = prev
		unattendedSvcMu.Unlock()
	})
}

func TestUnattendedCardEnableCancelAndDisable(t *testing.T) {
	fake := &fakeUnattendedService{
		curExe: "/Applications/Mypeless.app/Contents/MacOS/Mypeless",
		state: unattended.State{
			Supported:     true,
			CurrentBinary: "/Applications/Mypeless.app/Contents/MacOS/Mypeless",
			Detail:        "not_installed",
		},
		installErr: unattended.ErrCanceled,
	}
	withFakeUnattended(t, fake)

	ctrl := newFakeController(true)
	view := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, newTestOptions(ctrl, PageSystem, nil)), 980, 1400)
	syncClick(t, view, "Devices & Sync")
	syncClick(t, view, "Advanced System Services")
	visible := func(text string) {
		waitFor(t, view, text, func() bool { return view.HasText(text) })
	}

	visible("Unattended & Lock Screen Control")
	visible("Off")
	visible("Before FileVault unlocks the disk at boot, no remote software can connect.")
	visible("Make sure Screen Recording and Accessibility are granted")

	// First attempt: user cancels administrator authorization.
	if err := view.Click("Enable Unattended Service (Admin Password)"); err != nil {
		t.Fatal(err)
	}
	visible("Administrator authorization was canceled. No changes were made.")
	visible("Off")

	// Second attempt: succeeds and transitions to Running.
	fake.mu.Lock()
	fake.installErr = nil
	fake.mu.Unlock()
	if err := view.Click("Enable Unattended Service (Admin Password)"); err != nil {
		t.Fatal(err)
	}
	visible("Running · Login Screen Ready")
	visible("Unattended service enabled and running.")
	visible("Service path: /Applications/Mypeless.app/Contents/MacOS/Mypeless")

	fake.mu.Lock()
	gotInstalls := len(fake.installedBin)
	gotBin := fake.installedBin[gotInstalls-1]
	fake.mu.Unlock()
	if gotInstalls != 2 || gotBin != fake.curExe {
		t.Fatalf("installedBin = %#v", fake.installedBin)
	}

	// Uninstall transitions cleanly back to Off.
	if err := view.Click("Disable & Uninstall"); err != nil {
		t.Fatal(err)
	}
	visible("Off")
	visible("Unattended service disabled and removed.")
	fake.mu.Lock()
	gotUninstalls := fake.uninstalls
	fake.mu.Unlock()
	if gotUninstalls != 1 {
		t.Fatalf("uninstalls = %d, want 1", gotUninstalls)
	}
	assertNoReactiveBugs(t, view)
}

func TestUnattendedCardNeedsRepairAndChinese(t *testing.T) {
	fake := &fakeUnattendedService{
		curExe: "/Applications/Mypeless.app/Contents/MacOS/Mypeless",
		state: unattended.State{
			Supported:       true,
			Installed:       true,
			Running:         true,
			NeedsRepair:     true,
			DaemonInstalled: true,
			AgentInstalled:  true,
			BinaryPath:      "/tmp/Old.app/Contents/MacOS/Mypeless",
			CurrentBinary:   "/Applications/Mypeless.app/Contents/MacOS/Mypeless",
			Detail:          "binary_path_stale",
		},
	}
	withFakeUnattended(t, fake)

	ctrl := newFakeController(true)
	ctrl.mu.Lock()
	ctrl.snap.Settings.Language = domain.LanguageChinese
	ctrl.mu.Unlock()

	view := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, newTestOptions(ctrl, PageSystem, nil)), 980, 1400)
	syncClick(t, view, "多设备与同步")
	visible := func(text string) {
		waitFor(t, view, text, func() bool { return view.HasText(text) })
	}

	visible("无人值守与开机锁屏控制")
	visible("需更新路径")
	visible("FileVault 全盘加密开机解密前")

	if err := view.Click("更新服务路径"); err != nil {
		t.Fatal(err)
	}
	visible("运行中 · 支持登录界面控制")
	visible("无人值守服务路径已更新。")
	assertNoReactiveBugs(t, view)
}

func TestUnattendedCardUnsupported(t *testing.T) {
	fake := &fakeUnattendedService{
		state: unattended.State{
			Supported: false,
			Detail:    "unsupported_os",
		},
	}
	withFakeUnattended(t, fake)

	ctrl := newFakeController(true)
	view := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, newTestOptions(ctrl, PageSystem, nil)), 980, 1400)
	syncClick(t, view, "Devices & Sync")
	waitFor(t, view, "macOS Only", func() bool { return view.HasText("macOS Only") })
	if view.HasText("Enable Unattended Service (Admin Password)") {
		t.Fatal("enable button must be hidden on unsupported platforms")
	}
	assertNoReactiveBugs(t, view)
}
