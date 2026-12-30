package mobileapp

import (
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/buildinfo"
)

func assertRectInSafeArea(t *testing.T, name string, r ui.Rect, winW, winH float32, in ui.Insets) {
	t.Helper()
	if r.W <= 0 || r.H <= 0 {
		t.Fatalf("%s has empty rect: %+v", name, r)
	}
	if r.X < in.Left-0.5 {
		t.Fatalf("%s violated left safe area (%.1f): %+v", name, in.Left, r)
	}
	if r.Y < in.Top-0.5 {
		t.Fatalf("%s violated top safe area (%.1f): %+v", name, in.Top, r)
	}
	if r.X+r.W > winW-in.Right+0.5 {
		t.Fatalf("%s violated right safe area (winW=%.1f right=%.1f): %+v", name, winW, in.Right, r)
	}
	if r.Y+r.H > winH-in.Bottom+0.5 {
		t.Fatalf("%s violated bottom safe area (winH=%.1f bottom=%.1f): %+v", name, winH, in.Bottom, r)
	}
}

func newPopoverTestHarness(t *testing.T, w, h float32, in ui.Insets, isTablet bool) *harness {
	t.Helper()
	link1 := "https://example.org/m#" + code
	link2 := "https://example.org/m#abcdef0123456789abcdef0123456789"
	link3 := "https://example.org/m#1234567890abcdef1234567890abcdef"
	v := render(t, func(a *app) {
		a.prefs.Theme = "dark"
		a.room = pairing{origin: "https://example.org", code: code}
		a.info.HostName = "Mac Studio"
		a.info.AppVersion = "0.3.209"
		a.remoteEnabled = true
		a.remoteAccessibility = true
		a.recent = []string{link1, link2, link3}
		a.hostsMeta = map[string]recentHost{
			link1: {HostName: "Mac Studio", OS: "macos", ConnectedIP: "192.168.1.20"},
			link2: {HostName: "MacBook Pro", OS: "macos", ConnectedIP: "192.168.1.32"},
			link3: {HostName: "Mac mini", OS: "macos", ConnectedIP: "192.168.1.45"},
		}
		a.found = map[string]hostRoute{
			link1: {online: true, sameSubnet: true, latency: 4 * time.Millisecond},
			link2: {online: true, sameSubnet: true, latency: 11 * time.Millisecond},
			link3: {online: false},
		}
		a.pad.apps = []application{
			{PID: 10, BundleID: "com.apple.Safari", Name: "Safari", Active: true},
			{PID: 11, BundleID: "com.microsoft.VSCode", Name: "VS Code"},
			{PID: 12, BundleID: "com.mitchellh.ghostty", Name: "Ghostty"},
		}
		if isTablet {
			a.desktop.tabletKnown = true
			a.desktop.tablet = true
		}
	})
	v.Resize(w, h)
	v.SetInsets(in.Top, in.Right, in.Bottom, in.Left)
	v.Advance(voiceGuideFirstDuration + 100*time.Millisecond)
	v.Frame()
	return v
}

func TestPopoversSafeAreaAndWidthPortraitAndIPadLandscape(t *testing.T) {
	origMode, origChannel, origMobCh := buildinfo.BuildMode, buildinfo.Channel, mobileChannel
	t.Cleanup(func() {
		buildinfo.BuildMode, buildinfo.Channel, mobileChannel = origMode, origChannel, origMobCh
	})
	buildinfo.BuildMode = "debug"
	buildinfo.Channel = "stable"
	mobileChannel = "stable"

	cases := []struct {
		name     string
		w, h     float32
		insets   ui.Insets
		isTablet bool
	}{
		{
			name:     "iPhone portrait 390x844",
			w:        390,
			h:        844,
			insets:   ui.Insets{Top: 48, Right: 0, Bottom: 32, Left: 0},
			isTablet: false,
		},
		{
			name:     "iPad landscape 1133x744",
			w:        1133,
			h:        744,
			insets:   ui.Insets{Top: 24, Right: 0, Bottom: 20, Left: 0},
			isTablet: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			v := newPopoverTestHarness(t, tc.w, tc.h, tc.insets, tc.isTablet)

			// 1. Go-layer Attach ActionSheet ("传图/文件"):
			//    - Centered bottom sheet with MaxWidth(420), inside safe area
			//    - Does NOT hide or jump App/TouchBar (no Opacity(0) flicker)
			safariBefore := v.bounds("Safari")
			v.click("传图或文件")
			v.Advance(200 * time.Millisecond)
			v.Frame()

			sheet := v.bounds("传图与文件面板")
			assertRectInSafeArea(t, "attachSheet", sheet, tc.w, tc.h, tc.insets)
			if sheet.W > 420.5 {
				t.Fatalf("attachSheet width exceeded 420pt cap: %+v", sheet)
			}
			if tc.isTablet && sheet.W >= tc.w*0.5 {
				t.Fatalf("iPad attachSheet must not stretch full width: %+v", sheet)
			}
			sheetCenterX := sheet.X + sheet.W/2
			if math.Abs(float64(sheetCenterX-tc.w/2)) > 4 {
				t.Fatalf("attachSheet should be horizontally centered: center=%.1f winMid=%.1f rect=%+v", sheetCenterX, tc.w/2, sheet)
			}
			if sheet.Y+sheet.H < tc.h-tc.insets.Bottom-24 {
				t.Fatalf("attachSheet should anchor near bottom safe area: %+v", sheet)
			}
			v.bounds("照片")
			v.bounds("文件")

			// Verify App/TouchBar remained in place and visible (not Opacity(0)).
			safariDuring := v.bounds("Safari")
			if safariDuring != safariBefore {
				t.Fatalf("opening attach sheet shifted App/TouchBar: before=%+v during=%+v", safariBefore, safariDuring)
			}
			// Sample active Safari tab vs surrounding deck background above the sheet;
			// when Opacity(0) was active, the tab pill vanished into the dark canvas.
			if safariDuring.Y+safariDuring.H < sheet.Y {
				img := v.Image()
				tabPx := img.RGBAAt(int(safariDuring.X+safariDuring.W/2), int(safariDuring.Y+safariDuring.H/2))
				canvasPx := img.RGBAAt(int(tc.w/2), int(tc.insets.Top+80))
				if tabPx == canvasPx {
					t.Fatalf("App/TouchBar appears hidden (Opacity 0) while attach sheet is open: tabPx=%+v canvasPx=%+v", tabPx, canvasPx)
				}
			}

			// Backdrop click dismisses attach sheet cleanly.
			v.click("关闭传图选择")
			v.Frame()
			if v.remote.tools != "" {
				t.Fatalf("expected backdrop click to dismiss attach sheet, tools=%q", v.remote.tools)
			}
			if _, ok := v.Find("传图与文件面板"); ok {
				t.Fatal("attach sheet should not remain rendered after backdrop tap")
			}

			// 2. hostDropdown ("设备切换弹窗"):
			//    - Dynamic safeArea.Top offset below header, left-aligned, MaxWidth(360)
			headerBottom := v.bounds("设置").Y + v.bounds("设置").H
			v.click("已连接 · Mac Studio")
			v.Advance(200 * time.Millisecond)
			v.Frame()
			dropdown := v.bounds("设备切换弹窗")
			assertRectInSafeArea(t, "hostDropdown", dropdown, tc.w, tc.h, tc.insets)
			if dropdown.Y < headerBottom-0.5 {
				t.Fatalf("hostDropdown overlapped header: headerBottom=%.1f dropdown=%+v", headerBottom, dropdown)
			}
			if dropdown.W > 360.5 {
				t.Fatalf("hostDropdown exceeded 360pt max width: %+v", dropdown)
			}
			if tc.isTablet && dropdown.W >= tc.w*0.4 {
				t.Fatalf("iPad hostDropdown must not stretch across screen: %+v", dropdown)
			}
			if dropdown.X > tc.insets.Left+16 {
				t.Fatalf("hostDropdown must stay left-aligned under top-left capsule: %+v", dropdown)
			}
			v.click("收起设备列表")
			v.Frame()

			// 3. Fullscreen Desktop: screenQualityMenuOverlay & screenMetricsHUDOverlay
			v.message(availableScreen)
			v.message(`{"type":"screen-state","available":true,"permission":true,"active":true,"width":1920,"height":1200,"fps":60,"tier":3,"codec":"hevc","zoom":2.2,"follow":true,"transport":"webrtc"}`)
			v.Frame()

			v.click("画质")
			v.Frame()
			qMenu := v.bounds("画质设置")
			assertRectInSafeArea(t, "screenQualityMenu", qMenu, tc.w, tc.h, tc.insets)
			if qMenu.W > 280 || qMenu.W < 240 {
				t.Fatalf("unexpected quality menu width: %+v", qMenu)
			}
			if !tc.isTablet {
				// Portrait: top-right aligned beneath the top bar (not centered).
				topBar := v.bounds("全屏顶栏")
				if qMenu.Y < topBar.Y+topBar.H-0.5 {
					t.Fatalf("portrait quality menu overlapped top bar: topBar=%+v menu=%+v", topBar, qMenu)
				}
				if qMenu.X+qMenu.W < tc.w-tc.insets.Right-20 {
					t.Fatalf("portrait quality menu should align to top-right near trigger: %+v", qMenu)
				}
			} else {
				// iPad landscape: anchored beside right side rail (not floating in screen center).
				rail := v.bounds("侧边控轨")
				if qMenu.X+qMenu.W > rail.X+0.5 {
					t.Fatalf("iPad quality menu overlapped right side rail: rail=%+v menu=%+v", rail, qMenu)
				}
				if qMenu.X+qMenu.W < rail.X-24 {
					t.Fatalf("iPad quality menu drifted away from right side rail: rail=%+v menu=%+v", rail, qMenu)
				}
				if qMenu.X+qMenu.W/2 <= tc.w/2+100 {
					t.Fatalf("iPad quality menu should not float in screen center: %+v", qMenu)
				}
			}
			v.click("关闭画质菜单")
			v.Frame()

			// 4. screenMetricsHUDOverlay ("画面技术指标")
			v.click("指标")
			v.Frame()
			hud := v.bounds("画面技术指标")
			assertRectInSafeArea(t, "screenMetricsHUD", hud, tc.w, tc.h, tc.insets)
			if hud.W > 224 || hud.W < 180 {
				t.Fatalf("unexpected metrics HUD width: %+v", hud)
			}
			v.click("关闭技术指标")
			v.Frame()
			v.click("返回触控板")
			v.Frame()

			// 5. drawAppSwitcherHUD: bounded card width & strictly inside safe area
			v.remote.pad.switching = true
			v.remote.pad.SystemSwitcherActive = false
			v.remote.pad.index = 1
			v.Frame()
			padRect := v.bounds("触控板")
			card := appSwitcherHUDCardRect(padRect, ui.Size{Width: tc.w, Height: tc.h}, tc.insets, 90)
			assertRectInSafeArea(t, "drawAppSwitcherHUD(pad)", card, tc.w, tc.h, tc.insets)
			if card.W > appSwitcherHUDMaxW+0.5 {
				t.Fatalf("drawAppSwitcherHUD exceeded max width %.0f: %+v", appSwitcherHUDMaxW, card)
			}
			if tc.isTablet && card.W >= tc.w*0.5 {
				t.Fatalf("iPad drawAppSwitcherHUD must not stretch full width: %+v", card)
			}
			v.remote.pad.switching = false
			v.Frame()
		})
	}
}

func TestAppSwitcherHUDAndMetricsSafeAreaEdgeCases(t *testing.T) {
	// Full-bleed rect overlapping notch + Home Indicator on iPhone portrait.
	cardPortrait := appSwitcherHUDCardRect(
		ui.Rect{X: 0, Y: 0, W: 390, H: 180},
		ui.Size{Width: 390, Height: 844},
		ui.Insets{Top: 59, Bottom: 34},
		90,
	)
	assertRectInSafeArea(t, "fullBleedPortraitHUD", cardPortrait, 390, 844, ui.Insets{Top: 59, Bottom: 34})
	if cardPortrait.W > 420.5 {
		t.Fatalf("portrait HUD width too wide: %+v", cardPortrait)
	}

	// Landscape iPhone with asymmetric right Dynamic Island + bottom Home Indicator.
	cardLandscape := appSwitcherHUDCardRect(
		ui.Rect{X: 0, Y: 0, W: 874, H: 402},
		ui.Size{Width: 874, Height: 402},
		ui.Insets{Top: 0, Right: 59, Bottom: 21, Left: 0},
		90,
	)
	assertRectInSafeArea(t, "landscapeAsymmetricHUD", cardLandscape, 874, 402, ui.Insets{Right: 59, Bottom: 21})
	if cardLandscape.W > 420.5 {
		t.Fatalf("landscape HUD width too wide: %+v", cardLandscape)
	}

	// iPad landscape full-bleed rect must cap width at 420pt and stay inside safe area.
	cardIPad := appSwitcherHUDCardRect(
		ui.Rect{X: 0, Y: 0, W: 1133, H: 744},
		ui.Size{Width: 1133, Height: 744},
		ui.Insets{Top: 24, Bottom: 20},
		90,
	)
	assertRectInSafeArea(t, "iPadLandscapeHUD", cardIPad, 1133, 744, ui.Insets{Top: 24, Bottom: 20})
	if cardIPad.W > 420.5 {
		t.Fatalf("iPad HUD width too wide: %+v", cardIPad)
	}

	// Standalone screenMetricsHUDInsets must include full safeArea margins.
	top, right, bottom, left := screenMetricsHUDInsets(
		ui.Size{Width: 402, Height: 874},
		ui.Insets{Top: 59, Right: 12, Bottom: 34, Left: 8},
		false,
	)
	if top < 67 || right < 20 || bottom < 42 || left < 16 {
		t.Fatalf("standalone metrics HUD insets ignored safe area: top=%.1f right=%.1f bottom=%.1f left=%.1f", top, right, bottom, left)
	}
}

func TestExportU117PopoverScreenshots(t *testing.T) {
	dir := os.Getenv("U117_POPOVER_SHOTS")
	if dir == "" {
		t.Skip("set U117_POPOVER_SHOTS to export popover verification screenshots")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	origMode, origChannel, origMobCh := buildinfo.BuildMode, buildinfo.Channel, mobileChannel
	t.Cleanup(func() {
		buildinfo.BuildMode, buildinfo.Channel, mobileChannel = origMode, origChannel, origMobCh
	})
	buildinfo.BuildMode = "debug"
	buildinfo.Channel = "stable"
	mobileChannel = "stable"

	save := func(v *harness, name string) {
		t.Helper()
		f, err := os.Create(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := png.Encode(f, v.Image()); err != nil {
			t.Fatal(err)
		}
	}

	// 1. Portrait 390x844: Go-layer Attach ActionSheet with App/TouchBar visible underneath.
	v1 := newPopoverTestHarness(t, 390, 844, ui.Insets{Top: 48, Bottom: 32}, false)
	v1.click("传图或文件")
	v1.Advance(200 * time.Millisecond)
	v1.Frame()
	save(v1, "01-portrait-attach-sheet.png")

	// 2. Portrait 390x844: Fullscreen Desktop with top-right Quality Menu + App/TouchBar deck.
	v2 := newPopoverTestHarness(t, 390, 844, ui.Insets{Top: 48, Bottom: 32}, false)
	v2.message(availableScreen)
	v2.message(`{"type":"screen-state","available":true,"permission":true,"active":true,"width":1920,"height":1200,"fps":60,"tier":3,"codec":"hevc","zoom":2.2,"follow":true,"transport":"webrtc"}`)
	// Seed a synthetic Mac desktop bitmap so the screen stage is visibly rendered in the screenshot.
	mockDesktop := image.NewRGBA(image.Rect(0, 0, 320, 200))
	for y := 0; y < 200; y++ {
		for x := 0; x < 320; x++ {
			mockDesktop.SetRGBA(x, y, color.RGBA{
				R: uint8(24 + x*35/320),
				G: uint8(34 + y*50/200),
				B: uint8(64 + (x+y)*60/520),
				A: 255,
			})
		}
	}
	v2.remote.desktop.bitmap = ui.NewBitmap(mockDesktop)
	v2.Frame()
	v2.click("画质")
	v2.Frame()
	save(v2, "02-portrait-quality-menu.png")

	// 3. iPad landscape 1133x744: Left-aligned MaxWidth(360) hostDropdown.
	v3 := newPopoverTestHarness(t, 1133, 744, ui.Insets{Top: 24, Bottom: 20}, true)
	v3.click("已连接 · Mac Studio")
	v3.Advance(200 * time.Millisecond)
	v3.Frame()
	save(v3, "03-ipad-host-dropdown.png")
}
