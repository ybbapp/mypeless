package ui

import (
	"image/png"
	"os"
	"testing"

	mygoui "github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/domain"
)

func TestClusterPanel(t *testing.T) {
	var applied domain.ClusterConfig
	var selected, reason string
	opts := ClusterPanelOptions{
		Config: domain.ClusterConfig{SelfID: "mac"},
		State: domain.ClusterStateSnapshot{ActiveHostID: "mac", Hosts: []domain.ClusterHost{
			{ID: "mac", Name: "Mac", OS: "darwin", Width: 1728, Height: 1117, Online: true},
			{ID: "pc", Name: "PC", OS: "windows", Width: 2560, Height: 1440, X: 1728, Online: true},
		}},
		Apply:      func(cfg domain.ClusterConfig) { applied = cfg },
		SwitchHost: func(id, why string) { selected, reason = id, why },
	}
	tester := mygoui.NewTester(func() { ClusterPanel(nil, domain.LanguageEnglish, opts) }, 760, 800)
	click := func(name string) {
		t.Helper()
		if err := tester.Click(name); err != nil {
			t.Fatal(err)
		}
		tester.Frame()
	}
	click("Join a cluster")
	click("Pairing code")
	tester.Type("paired")
	click("Apply cluster settings")
	if applied.Role != domain.ClusterSpoke || applied.PairToken != "paired" {
		t.Fatal("spoke config not applied")
	}
	click("Host a cluster")
	click("PC Above")
	click("PC Offset 0 px +")
	click("PC Azimuth 0° +")
	click("Sync clipboard text on switch")
	click("Control PC")
	if dir := os.Getenv("MYPELESS_CLUSTER_SHOTS"); dir != "" {
		file, err := os.CreateTemp(dir, "cluster-*.png")
		if err != nil {
			t.Fatal(err)
		}
		defer file.Close()
		if err := png.Encode(file, tester.Image()); err != nil {
			t.Fatal(err)
		}
		t.Log(file.Name())
	}
	click("Apply cluster settings")
	if applied.Role != domain.ClusterHub || !applied.ClipboardSync || selected != "pc" || reason != "manual" {
		t.Fatal("hub callbacks not delivered")
	}
	if host := applied.Placements[1]; host.Y != -1440 || host.X != 10 || host.AzimuthDeg != 5 || opts.State.Hosts[1].X != 1728 {
		t.Fatal(host)
	}
	click("Off")
	click("Apply cluster settings")
	if applied.Role != domain.ClusterOff {
		t.Fatal(applied.Role)
	}
}
