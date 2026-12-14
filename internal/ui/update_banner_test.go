package ui

import (
	"strings"
	"testing"

	mygoui "github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/i18n"
	"github.com/ybbapp/mypeless/internal/updater"
)

func TestUpdateBanner(t *testing.T) {
	for _, test := range []struct {
		name, lang, label, button, action string
		phase                             updater.UpdatePhase
	}{
		{"idle", "zh", "", "", "", updater.PhaseIdle},
		{"checking", "zh", "", "", "", updater.PhaseChecking},
		{"silent error", "zh", "", "", "", updater.PhaseError},
		{"download", "zh", "正在后台下载新版本 v0.2.0 (45%)…", "", "", updater.PhaseDownloading},
		{"ready", "zh-CN", "新版本 v0.2.0 已下载完成", "立即重启更新", "restart", updater.PhaseReadyToRestart},
		{"dismiss", "zh", "新版本 v0.2.0 已下载完成", "稍后", "dismiss", updater.PhaseReadyToRestart},
		{"required", "zh", "网页端已更新，当前客户端 v0.1.0 版本过旧，可能无法正常连接。请升级至 v0.2.0", "重新检查", "retry", updater.PhaseUpdateRequired},
		{"english", "en", "Update v0.2.0 has been downloaded.", "Restart to update", "restart", updater.PhaseReadyToRestart},
	} {
		t.Run(test.name, func(t *testing.T) {
			snap := updater.UpdateSnapshot{Phase: test.phase, CurrentVersion: "0.1.0", TargetVersion: "v0.2.0", Percent: 45, Total: 100, Incompatible: true}
			var action string
			tester := mygoui.NewTester(func() {
				UpdateBanner(UpdateBannerState{snap, test.lang}, func() { action += "restart" }, func() { action += "retry" }, func() { action += "dismiss" })
			}, 900, 100)
			if test.label == "" {
				if len(tester.Texts()) != 0 {
					t.Fatal(tester.Texts())
				}
			} else if !tester.HasText(test.label) {
				t.Fatal(tester.Texts())
			}
			if test.button != "" {
				if err := tester.Click(test.button); err != nil {
					t.Fatal(err)
				}
			}
			if action != test.action {
				t.Fatalf("got action %q, want %q", action, test.action)
			}
		})
	}
}

func TestTrayUpdateLabel(t *testing.T) {
	snap := updater.UpdateSnapshot{Phase: updater.PhaseReadyToRestart, TargetVersion: "1.2.3"}
	if !strings.Contains(TrayUpdateLabel(snap, "en"), "Restart") || TrayUpdateLabel(snap, "zh") != "新版本 v1.2.3 已下载就绪，重启即可生效" {
		t.Fatal("missing restart prompt")
	}
}

func TestVersionDisplayInMainSidebarAndSettings(t *testing.T) {
	ctrl := newFakeController(true)
	ctrl.mu.Lock()
	ctrl.snap.Settings.Language = "zh-CN"
	ctrl.mu.Unlock()
	tr := &i18n.Translator{}
	tester := mygoui.NewTester(NewMainView(ctrl, tr, MainViewOptions{
		AppVersion: "0.2.0",
	}), 1024, 720)
	if !tester.HasText("v0.2.0") {
		t.Fatalf("expected sidebar to show v0.2.0, got texts: %v", tester.Texts())
	}
}
