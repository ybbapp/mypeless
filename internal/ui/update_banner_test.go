package ui

import (
	"bytes"
	"image/png"
	"testing"

	mygoui "github.com/egoist/mygo/ui"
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
		{"manual error", "zh", "更新失败，请重试", "重新检查", "retry", updater.PhaseError},
		{"optional", "zh", "", "", "", updater.PhaseUpdateRequired},
		{"download", "zh", "", "", "", updater.PhaseDownloading},
		{"ready", "zh-CN", "新版本 v0.2.0 已下载完成", "立即重启更新", "restart", updater.PhaseReadyToRestart},
		{"dismiss", "zh", "新版本 v0.2.0 已下载完成", "稍后", "dismiss", updater.PhaseReadyToRestart},
		{"required", "zh", "当前客户端可能无法正常连接，请升级至 v0.2.0。", "重新检查", "retry", updater.PhaseUpdateRequired},
		{"english", "en", "Update v0.2.0 has been downloaded.", "Restart to update", "restart", updater.PhaseReadyToRestart},
	} {
		t.Run(test.name, func(t *testing.T) {
			snap := updater.UpdateSnapshot{Phase: test.phase, CurrentVersion: "0.1.0", TargetVersion: "v0.2.0", Percent: 45, Total: 100, Manual: test.name == "manual error", Incompatible: test.name == "required"}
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

type fakeUpdateActions struct {
	updater.UpdateSnapshot
	checks, restarts int
}

func (f *fakeUpdateActions) Snapshot() updater.UpdateSnapshot { return f.UpdateSnapshot }
func (f *fakeUpdateActions) CheckNow()                        { f.checks++ }
func (f *fakeUpdateActions) RestartToApply()                  { f.restarts++ }
func TestTrayUpdateLabel(t *testing.T) {
	f := &fakeUpdateActions{}
	f.TargetVersion = "v1.2.3"
	for phase, want := range map[updater.UpdatePhase]string{updater.PhaseIdle: "Check for Updates…", updater.PhaseChecking: "Checking for updates…", updater.PhaseDownloading: "Downloading v1.2.3…", updater.PhaseReadyToRestart: "Restart to Update to v1.2.3"} {
		f.Phase = phase
		if got := TrayUpdateLabel(f.Snapshot(), "en"); got != want {
			t.Fatal(got)
		}
		runUpdateAction(f)
	}
	f.Phase = updater.PhaseReadyToRestart
	if f.checks != 1 || f.restarts != 1 || TrayUpdateLabel(f.Snapshot(), "zh") != "重启以更新至 v1.2.3" {
		t.Fatal(f)
	}
}
func TestTrayUpdateIcon(t *testing.T) {
	base := defaultTrayIconPNG()
	for _, dark := range []bool{false, true} {
		data, template := trayUpdateIcon(base, true, true, dark)
		img, err := png.Decode(bytes.NewReader(data))
		if err != nil || template || img.Bounds().Dx() != 32 || img.Bounds().Dy() != 32 {
			t.Fatal(template, err)
		}
		r, g, b, a := img.At(26, 5).RGBA()
		if g <= r || g <= b || a != 65535 {
			t.Fatal("missing green badge")
		}
		r, g, b, a = img.At(8, 10).RGBA()
		if a == 0 || r != g || g != b || (r > 0) != dark {
			t.Fatal("incorrect foreground", r, g, b, a)
		}
		data, template = trayUpdateIcon(base, true, false, dark)
		if !template || !bytes.Equal(data, base) {
			t.Fatal("template not restored")
		}
	}
}
