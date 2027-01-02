package main

import (
	"context"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/mobiledeploy"
)

type fakeWinMobileDeploy struct {
	mobiledeploy.Service
	snap   mobiledeploy.Snapshot
	events chan struct{}
}

func (f *fakeWinMobileDeploy) Snapshot() mobiledeploy.Snapshot     { return f.snap }
func (f *fakeWinMobileDeploy) Watch(context.Context) <-chan struct{} { return f.events }

func TestWinMobileDeployAppleDevicesGuide(t *testing.T) {
	origOpen := openWinExternalURL
	defer func() { openWinExternalURL = origOpen }()

	var opened []string
	openWinExternalURL = func(rawURL string) error {
		opened = append(opened, rawURL)
		return nil
	}

	svc := &fakeWinMobileDeploy{
		events: make(chan struct{}, 1),
		snap: mobiledeploy.Snapshot{
			Headless: mobiledeploy.HeadlessState{
				USBMux: mobiledeploy.USBMuxStatus{
					Checked:   true,
					Available: false,
					Endpoint:  "127.0.0.1:27015",
				},
			},
		},
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	tt := ui.NewTester(func() { mobileDeployPanel(ctx, svc) }, 480, 720)
	tt.Frame()
	if !tt.HasText("需先安装《Apple 设备》") {
		t.Fatal("expected Apple Devices installation guidance when usbmux is unavailable")
	}
	if err := tt.Click("安装《Apple 设备》/ Open Microsoft Store"); err != nil {
		t.Fatalf("click install Apple Devices button: %v", err)
	}
	tt.Advance(20 * time.Millisecond)
	tt.Frame()
	if len(opened) != 1 || opened[0] != appleDevicesStoreURL {
		t.Fatalf("expected Microsoft Store URL %q to be opened, got %v", appleDevicesStoreURL, opened)
	}
}
