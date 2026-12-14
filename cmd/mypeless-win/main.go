//go:build windows

package main

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"log"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/native"
	"github.com/ybbapp/mypeless/internal/phonemic"
)

const (
	appVersion = "0.2.1"
	title      = "Mypeless · Windows v" + appVersion
)

func main() {
	for _, arg := range os.Args[1:] {
		if arg == "-v" || arg == "--version" || arg == "version" {
			fmt.Printf("Mypeless Windows v%s\n", appVersion)
			return
		}
	}
	app := mygo.App
	if !app.RequestSingleInstanceLock() {
		return
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		log.Fatal(err)
	}
	dir = filepath.Join(dir, "Mypeless")
	if err := os.MkdirAll(dir, 0700); err != nil {
		log.Fatal(err)
	}
	app.WhenReady(func() { start(app, dir) })
	if err := app.Run(); err != nil {
		log.Fatal(err)
	}
}

func start(app *mygo.Application, dir string) {
	native.InstallSystemProxy()
	service := phonemic.NewService(phonemic.WithSecretStore(native.NewKeychainSecretStore(app)), phonemic.WithDeviceStore(filepath.Join(dir, "phone-devices.json")))
	service.SetHostVersion("0.2.0", 2)
	desktop := native.NewNativeBridge().(domain.RemoteDesktop)
	service.SetRemote(desktop, nil)
	service.SetRemoteState(false, true)
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		if err := service.Connect(""); err != nil {
			log.Print(err)
		}
		ticker := time.NewTicker(3 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				service.RefreshRemoteApps()
			}
		}
	}()
	window := mygo.NewWindow(mygo.WindowOptions{Title: title, Width: 480, Height: 660, MinWidth: 400, MinHeight: 450, UseContentSize: true, Content: ui.View(func() { hostView(service) })})
	menu := mygo.NewMenu([]*mygo.MenuItem{
		{Label: "打开主机 / Open", Click: func(*mygo.MenuItem, *mygo.Window) {
			if window.IsMinimized() {
				window.Restore()
			}
			window.Show()
		}},
		{Label: "关闭远控 / Disable control", Click: func(*mygo.MenuItem, *mygo.Window) { service.SetRemoteState(false, true) }},
		mygo.Separator(),
		{Label: "退出 / Quit", Click: func(*mygo.MenuItem, *mygo.Window) { app.Quit() }},
	})
	tray, err := mygo.NewTray(mygo.TrayOptions{ID: "mypeless-windows", ToolTip: title, Icon: trayIcon(), Menu: menu})
	if err != nil {
		log.Print(err)
	}
	quitting := false
	app.OnBeforeQuit(func(*mygo.QuitEvent) { quitting = true; cancel() })
	app.OnWillQuit(func(*mygo.QuitEvent) {
		service.Close()
		_ = desktop.ReleaseMouseButtons(context.Background())
		if tray != nil {
			tray.Destroy()
		}
	})
	window.OnClose(func(event *mygo.CloseEvent) {
		if quitting {
			return
		}
		event.PreventDefault()
		if tray == nil {
			app.Quit()
			return
		}
		window.Hide()
	})
	window.Show()
}

func trayIcon() []byte {
	icon := image.NewRGBA(image.Rect(0, 0, 32, 32))
	for index, height := range []int{8, 20, 30, 16, 24, 10} {
		for col := 2 + index*5; col < 5+index*5; col++ {
			for row := 16 - height/2; row < 16+height/2; row++ {
				icon.Set(col, row, color.RGBA{48, 155, 255, 255})
			}
		}
	}
	var buffer bytes.Buffer
	_ = png.Encode(&buffer, icon)
	return buffer.Bytes()
}

func status(state domain.PhoneMicState) string {
	switch {
	case state.Connected:
		return "已连接 / Connected · " + state.PeerIP
	case state.ErrorKey != "":
		return "连接失败 / Connection error"
	case state.Waiting:
		return "在线，等待配对 / Ready to pair"
	case state.Opening:
		return "正在连接 / Connecting"
	default:
		return "离线 / Offline"
	}
}

func hostView(service *phonemic.Service) {
	ctx, cancel := context.WithCancel(context.Background())
	ui.OnCleanup(cancel)
	view := ui.Current()
	events := service.Watch(ctx)
	state := ui.NewSignalFunc(service.Snapshot(), nil)
	actionError := ui.NewSignal("")
	go func() {
		for range events {
			view.Post(func() {
				if ctx.Err() == nil {
					state.Set(service.Snapshot())
				}
			})
		}
	}()
	run := func(action func() error) {
		actionError.Set("")
		go func() {
			if err := action(); err != nil {
				view.Post(func() {
					if ctx.Err() == nil {
						actionError.Set("操作失败 / Action failed")
					}
				})
			}
		}()
	}
	ui.ScrollView().Style(style.Grow(1), style.Width(style.Fill)).Children(func() {
		ui.Column().Style(style.Padding(24), style.Gap(12), style.Align(style.Center)).Children(func() {
			ui.Text(func() string { return state.Get().HostName }).Style(style.FontSize(22), style.FontWeight(style.Bold))
			ui.Text(func() string { return status(state.Get()) })
			ui.Text(func() string { return "LAN · " + strings.Join(state.Get().LocalIPs, " · ") }).Style(style.MaxLines(2))
			ui.DynamicOn(func() string { return state.Get().DeviceID }, func(code string) {
				if code == "" {
					return
				}
				drawQR(state.Peek().QR)
				ui.Text("配对码 / Pairing code")
				ui.Text(code).Style(style.FontSize(14))
			})
			ui.DynamicOn(func() bool { return state.Get().RemoteEnabled }, func(enabled bool) {
				label := "远控已关闭 · Enable control"
				if enabled {
					label = "远控已开启 · Disable control"
				}
				ui.Button(label).OnClick(func() { service.SetRemoteState(!enabled, true) })
			})
			ui.Row().Style(style.Gap(10)).Children(func() {
				ui.Button("重连 / Retry").OnClick(func() { run(func() error { service.Disconnect(); return service.Connect("") }) })
				ui.Button("换码 / New code").OnClick(func() { run(service.Rotate) })
			})
			ui.Text(func() string { return actionError.Get() })
			ui.Text("集群角色：未配置 / Cluster: unconfigured")
			ui.DynamicOn(func() phonemic.Device {
				_ = state.Get()
				for _, device := range service.PhoneDevices() {
					if device.Status == phonemic.Pending {
						return device
					}
				}
				return phonemic.Device{}
			}, func(device phonemic.Device) {
				if device.DeviceID == "" {
					return
				}
				ui.Text("等待授权 / Pending · " + device.DeviceName + " · " + device.IP)
				ui.Button("允许 / Allow").OnClick(func() { run(func() error { return service.ApproveDevice(device.DeviceID) }) })
				ui.Button("阻止 / Block").OnClick(func() { run(func() error { return service.BlockDevice(device.DeviceID) }) })
			})
			ui.Button("退出 / Quit").OnClick(func() { mygo.App.Quit() })
		})
	})
}

func drawQR(matrix [][]bool) {
	ui.Box().Label("配对二维码 / Pairing QR").Style(style.Width(224), style.Height(224), style.NoShrink(true)).Draw(func(painter *ui.Painter, rect ui.Rect) {
		painter.Fill(rect, style.Hex("#ffffff"), 0)
		if len(matrix) == 0 {
			return
		}
		cell := max(1, float32(math.Floor(float64(min(rect.W, rect.H))/float64(len(matrix)))))
		span := cell * float32(len(matrix))
		left, top := rect.X+(rect.W-span)/2, rect.Y+(rect.H-span)/2
		for row, modules := range matrix {
			for col, dark := range modules {
				if dark {
					painter.Fill(ui.Rect{X: left + float32(col)*cell, Y: top + float32(row)*cell, W: cell, H: cell}, style.Hex("#101828"), 0)
				}
			}
		}
	})
}
