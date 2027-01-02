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
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/buildinfo"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/mobiledeploy"
	"github.com/ybbapp/mypeless/internal/native"
	"github.com/ybbapp/mypeless/internal/phonemic"
	appUI "github.com/ybbapp/mypeless/internal/ui"
	"github.com/ybbapp/mypeless/internal/updater"
)

const (
	appVersion      = "0.3.229"
	hostProtocolVer = 2
)

func currentVersion() string {
	return buildinfo.ResolveVersion(mygo.App.Version(), appVersion)
}

func main() {
	ver := currentVersion()
	for _, arg := range os.Args[1:] {
		if arg == "-v" || arg == "--version" || arg == "version" {
			fmt.Printf("Mypeless Windows v%s\n", ver)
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
	if logFile, err := os.OpenFile(filepath.Join(dir, "mypeless.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600); err == nil {
		log.SetOutput(logFile)
		log.SetFlags(log.Ldate | log.Ltime | log.Lmicroseconds)
		defer logFile.Close()
	}
	log.Printf("Mypeless Windows v%s starting (pid=%d)", ver, os.Getpid())
	app.WhenReady(func() { start(app, dir, ver) })
	if err := app.Run(); err != nil {
		log.Fatal(err)
	}
}

func start(app *mygo.Application, dir, ver string) {
	native.InstallSystemProxy()
	windowTitle := "Mypeless · Windows v" + ver
	secrets := native.NewKeychainSecretStore(app)
	service := phonemic.NewService(
		phonemic.WithSecretStore(secrets),
		phonemic.WithDeviceStore(filepath.Join(dir, "phone-devices.json")),
	)
	service.SetHostVersion(ver, hostProtocolVer)
	bridge := native.NewNativeBridge()
	desktop := bridge.(domain.RemoteDesktop)
	ctx, cancel := context.WithCancel(context.Background())
	host, err := openCompute(ctx, dir, secrets, bridge, service)
	if err != nil {
		cancel()
		service.Close()
		log.Fatalf("initialize compute: %v", err)
	}
	ctrl := host.ctrl
	service.SetCompute(ctrl)
	service.SetRemote(desktop, phoneDictation(ctrl))
	service.SetRemoteState(false, true)
	go streamPhoneCaptions(ctrl.Subscribe(ctx), service)

	updateFeed := appUI.NewUpdateFeed()
	streamBaseURL := os.Getenv("MYPELESS_STREAM_URL")
	if streamBaseURL == "" {
		streamBaseURL = "https://mypeless.ybbapp.com"
	}

	var updateItem *mygo.MenuItem
	var updateMgr *updater.Manager
	updateMgr = updater.NewManager(updater.Options{
		CurrentVersion:  ver,
		CurrentProtocol: hostProtocolVer,
		BaseURL:         streamBaseURL,
		OnChange: func(snap updater.UpdateSnapshot) {
			updateFeed.Publish(snap)
			if updateItem != nil {
				updateItem.SetLabel(appUI.TrayUpdateLabel(snap, "zh"))
			}
			if snap.Phase == updater.PhaseReadyToRestart && snap.TargetVersion != "" {
				service.SetUpdateReadyVersion(snap.TargetVersion)
			}
		},
		OnReady: func(snap updater.UpdateSnapshot) {
			log.Printf("updater: version %s downloaded and ready to restart", snap.TargetVersion)
		},
	})

	mobileDeploy, deployErr := mobiledeploy.New(mobiledeploy.Options{Secrets: secrets})
	if deployErr != nil {
		log.Printf("mobile updates unavailable: %v", deployErr)
	} else if mobileDeploy != nil {
		mobileDeploy.Start(ctx)
	}

	window := mygo.NewWindow(mygo.WindowOptions{
		Title:          windowTitle,
		Width:          480,
		Height:         680,
		MinWidth:       400,
		MinHeight:      460,
		UseContentSize: true,
		Content:        ui.View(func() { hostView(service, host, mobileDeploy, updateMgr, updateFeed, ver) }),
	})

	updateItem = &mygo.MenuItem{
		ID:    "update",
		Label: appUI.TrayUpdateLabel(updateFeed.Snapshot(), "zh"),
		Click: func(*mygo.MenuItem, *mygo.Window) {
			if updateMgr.Snapshot().Phase == updater.PhaseReadyToRestart {
				updateMgr.RestartToApply()
				return
			}
			updateMgr.CheckNow()
		},
	}

	updateMgr.Start(ctx)
	go refreshHostScreen(ctx, bridge, service)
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

	menu := mygo.NewMenu([]*mygo.MenuItem{
		{Label: "打开主机 / Open", Click: func(*mygo.MenuItem, *mygo.Window) {
			if window.IsMinimized() {
				window.Restore()
			}
			window.Show()
		}},
		{Label: "关闭远控 / Disable control", Click: func(*mygo.MenuItem, *mygo.Window) { service.SetRemoteState(false, true) }},
		updateItem,
		mygo.Separator(),
		{Label: "退出 / Quit", Click: func(*mygo.MenuItem, *mygo.Window) { app.Quit() }},
	})
	tray, err := mygo.NewTray(mygo.TrayOptions{ID: "mypeless-windows", ToolTip: windowTitle, Icon: trayIcon(), Menu: menu})
	if err != nil {
		log.Print(err)
	}
	quitting := false
	app.OnBeforeQuit(func(*mygo.QuitEvent) { quitting = true; cancel() })
	app.OnWillQuit(func(*mygo.QuitEvent) {
		if mobileDeploy != nil {
			mobileDeploy.Close()
		}
		service.Close()
		host.close()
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
	app.OnSecondInstance(func([]string, string) {
		if window.IsMinimized() {
			window.Restore()
		}
		window.Show()
	})
	window.Show()
}

func refreshHostScreen(ctx context.Context, bridge domain.NativeBridge, service *phonemic.Service) {
	geom, ok := bridge.(interface {
		DisplayRects(context.Context) ([]native.ScreenRect, error)
	})
	if !ok {
		return
	}
	update := func() {
		rects, err := geom.DisplayRects(ctx)
		if err != nil || len(rects) == 0 {
			return
		}
		var targetW, targetH float64
		if len(rects) > 1 {
			if cur, ok := bridge.(interface {
				CursorPos(context.Context) (float64, float64, error)
			}); ok {
				if cx, cy, curErr := cur.CursorPos(ctx); curErr == nil {
					for _, r := range rects {
						if cx >= r.X && cx < r.X+r.Width && cy >= r.Y && cy < r.Y+r.Height {
							targetW, targetH = r.Width, r.Height
							break
						}
					}
				}
			}
		}
		if targetW == 0 || targetH == 0 {
			for _, r := range rects {
				if r.Primary {
					targetW, targetH = r.Width, r.Height
					break
				}
				if r.Width > targetW {
					targetW = r.Width
				}
				if r.Height > targetH {
					targetH = r.Height
				}
			}
		}
		if targetW > 0 && targetH > 0 {
			service.SetHostScreen(int(targetW), int(targetH))
		}
	}
	update()
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			update()
		}
	}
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

func hostView(service *phonemic.Service, host *computeHost, mobileDeploy mobiledeploy.Service, updateMgr *updater.Manager, updateFeed *appUI.UpdateFeed, ver string) {
	ctx, cancel := context.WithCancel(context.Background())
	ui.OnCleanup(func() {
		cancel()
		service.SetDiscoveryActive(false)
	})
	view := ui.Current()
	events := service.Watch(ctx)
	state := ui.NewSignalFunc(service.Snapshot(), nil)
	discoveryActive := ui.NewSignal(service.DiscoveryActive())
	nearbyDevices := ui.NewSignalFunc(service.NearbyDevices(), nil)
	updateSnap := ui.NewSignalFunc(updateFeed.Snapshot(), nil)
	dismissedVersion := ui.NewSignal("")
	actionError := ui.NewSignal("")
	go func() {
		for range events {
			view.Post(func() {
				if ctx.Err() == nil {
					state.Set(service.Snapshot())
					discoveryActive.Set(service.DiscoveryActive())
					nearbyDevices.Set(service.NearbyDevices())
				}
			})
		}
	}()
	updateEvents := updateFeed.Subscribe(ctx)
	go func() {
		for snap := range updateEvents {
			s := snap
			view.Post(func() {
				if ctx.Err() == nil {
					updateSnap.Set(s)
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
	ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
		ui.DynamicOn(func() string {
			s := updateSnap.Get()
			return fmt.Sprintf("%d|%s|%d|%t|%s", s.Phase, s.TargetVersion, s.Percent, s.Incompatible, dismissedVersion.Get())
		}, func(string) {
			s := updateSnap.Peek()
			if s.Phase == updater.PhaseReadyToRestart && s.TargetVersion != "" && dismissedVersion.Peek() == s.TargetVersion {
				return
			}
			appUI.UpdateBanner(
				appUI.UpdateBannerState{UpdateSnapshot: s, Lang: "zh"},
				func() { updateMgr.RestartToApply() },
				func() {
					dismissedVersion.Set("")
					updateMgr.CheckNow()
				},
				func() { dismissedVersion.Set(s.TargetVersion) },
			)
		})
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
				discoveryPanel(service, discoveryActive, nearbyDevices)
				if mobileDeploy != nil {
					mobileDeployPanel(ctx, mobileDeploy)
				}
				ui.Text(func() string { return actionError.Get() })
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
				computePanel(ctx, host)
				ui.Row().Style(style.Gap(10), style.Align(style.Center)).Children(func() {
					ui.Text("v" + ver).Style(style.FontSize(12))
					ui.DynamicOn(func() updater.UpdatePhase { return updateSnap.Get().Phase }, func(phase updater.UpdatePhase) {
						if phase == updater.PhaseReadyToRestart {
							ui.PrimaryButton("立即重启更新").OnClick(func() { updateMgr.RestartToApply() })
							return
						}
						label := "检查更新 / Check updates"
						if phase == updater.PhaseChecking {
							label = "正在检查…"
						} else if phase == updater.PhaseDownloading {
							label = "正在下载…"
						}
						ui.Button(label).OnClick(func() {
							dismissedVersion.Set("")
							updateMgr.CheckNow()
						})
					})
					ui.Button("退出 / Quit").OnClick(func() { mygo.App.Quit() })
				})
			})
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

type winDiscoveryService interface {
	DiscoveryActive() bool
	SetDiscoveryActive(bool)
	NearbyDevices() []phonemic.NearbyDevice
}

func formatWinNearbyPlatform(platform string) string {
	switch strings.ToLower(strings.TrimSpace(platform)) {
	case "windows":
		return "Windows"
	case "ios":
		return "iOS"
	case "android":
		return "Android"
	default:
		return "macOS"
	}
}

func formatWinNearbyAddress(dev phonemic.NearbyDevice) string {
	if len(dev.Addresses) == 0 {
		return "正在解析 / Resolving…"
	}
	if dev.Role != "mobile" && dev.Port > 0 {
		addr := net.JoinHostPort(dev.Addresses[0], strconv.Itoa(dev.Port))
		if len(dev.Addresses) > 1 {
			return fmt.Sprintf("%s (+%d)", addr, len(dev.Addresses)-1)
		}
		return addr
	}
	return dev.Addresses[0]
}

func discoveryPanel(
	service winDiscoveryService,
	active *ui.Signal[bool],
	nearby *ui.Signal[[]phonemic.NearbyDevice],
) {
	toggle := func(next bool) {
		service.SetDiscoveryActive(next)
		active.Set(service.DiscoveryActive())
		nearby.Set(service.NearbyDevices())
	}

	ui.Column().Style(
		style.Width(style.Fill),
		style.Padding(12),
		style.Gap(8),
		style.Radius(10),
		style.BorderWidth(1),
		style.BorderColor(style.Palette.Border),
		style.Background(style.Palette.Surface),
	).Children(func() {
		ui.Row().Style(
			style.Direction(style.Horizontal),
			style.Align(style.Center),
			style.Justify(style.SpaceBetween),
			style.Gap(8),
			style.Wrap(true),
		).Children(func() {
			ui.Text(func() string {
				if active.Get() {
					return "附近设备 · 扫描中 / Nearby · Scanning"
				}
				return "查找附近设备 / Find nearby devices"
			}).Style(style.FontSize(13), style.FontWeight(style.Semibold))

			ui.Show(active.Get, func() {
				ui.Button("停止查找 / Stop").
					Label("停止查找 / Stop").
					OnClick(func() { toggle(false) })
			}, func() {
				ui.Button("查找设备 / Find devices").
					Label("查找设备 / Find devices").
					OnClick(func() { toggle(true) })
			})
		})

		ui.Show(active.Get, func() {
			ui.Show(func() bool { return len(nearby.Get()) == 0 }, func() {
				ui.Text("暂未发现附近设备，请在其他电脑或手机打开 Mypeless / No nearby devices found yet").
					Style(style.FontSize(11.5), style.TextColor(style.Palette.TextMuted))
			}, func() {
				ui.Column().Style(style.Gap(6)).Children(func() {
					ui.For(nearby.Get, func(d phonemic.NearbyDevice) string {
						return d.ID + "|" + d.Name + "|" + d.Platform + "|" + d.Role + "|" + strconv.Itoa(d.Port) + "|" + strings.Join(d.Addresses, ",")
					}, func(dev phonemic.NearbyDevice) {
						line := fmt.Sprintf("%s · %s · 未配对 / Not paired", dev.Name, formatWinNearbyPlatform(dev.Platform))
						sub := formatWinNearbyAddress(dev)
						if dev.Role == "mobile" {
							sub += " · 扫码或输入上方配对码 / Scan QR or enter code above"
						}
						ui.Column().Style(
							style.Padding(8, 10),
							style.Radius(8),
							style.BorderWidth(1),
							style.BorderColor(style.Palette.Border),
							style.Gap(2),
						).Children(func() {
							ui.Text(line).Style(style.FontSize(12.5), style.FontWeight(style.Medium))
							ui.Text(sub).Style(style.FontSize(11.5), style.TextColor(style.Palette.TextMuted))
						})
					})
				})
			})
		})
	})
}
