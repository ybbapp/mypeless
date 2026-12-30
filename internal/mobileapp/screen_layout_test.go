package mobileapp

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/domain"
)

func TestResolveFullscreenLayoutAcrossFormFactors(t *testing.T) {
	t.Run("iPhone SE landscape uses dual-wing with centered stage", func(t *testing.T) {
		l := resolveFullscreenLayout(fullscreenLayoutInput{
			ViewportW: 667, ViewportH: 375, StreamW: 1280, StreamH: 800,
		})
		if l.Mode != fullscreenDockDualWing || !l.CompactChrome {
			t.Fatalf("expected dual-wing compact for iPhone SE landscape, got %+v", l)
		}
		if l.LeftWingW < 54 || l.RightWingW < 54 || l.LeftWingW != l.RightWingW {
			t.Fatalf("expected symmetric thumb wings, got L=%.1f R=%.1f", l.LeftWingW, l.RightWingW)
		}
		stageW := 667 - l.LeftWingW - l.RightWingW
		if stageW < 500 {
			t.Fatalf("expected generous center stage width >=500pt, got %.1f", stageW)
		}
	})

	t.Run("iPhone 17 and wide Android landscape use 2-column dual-wing without shrinking Mac stage", func(t *testing.T) {
		l := resolveFullscreenLayout(fullscreenLayoutInput{
			ViewportW: 874, ViewportH: 402, StreamW: 1280, StreamH: 800,
		})
		if l.Mode != fullscreenDockDualWing || l.WingCols != 2 {
			t.Fatalf("expected 2-column dual-wing for iPhone 17 landscape, got %+v", l)
		}
		if l.LeftWingW < 104 || l.RightWingW < 104 {
			t.Fatalf("expected spacious 2-col wings on 874x402, got L=%.1f R=%.1f", l.LeftWingW, l.RightWingW)
		}
		stageW := 874 - l.LeftWingW - l.RightWingW
		if stageW < 600 {
			t.Fatalf("stage should keep generous width (>=600pt), got %.1f", stageW)
		}

		mz := resolveFullscreenLayout(fullscreenLayoutInput{
			ViewportW: 915, ViewportH: 412, StreamW: 1280, StreamH: 800,
		})
		if mz.Mode != fullscreenDockDualWing || mz.WingCols != 2 || mz.LeftWingW < 110 {
			t.Fatalf("expected wide 2-col wings on 915x412 Android phone, got %+v", mz)
		}
	})

	t.Run("iPad mini landscape uses pared-down 2-col side-rail edge dock and supports mirror hand", func(t *testing.T) {
		normal := resolveFullscreenLayout(fullscreenLayoutInput{
			ViewportW: 1133, ViewportH: 744, StreamW: 1280, StreamH: 800,
		})
		if normal.Mode != fullscreenDockSideRail || normal.WingCols != 2 || normal.RightWingW < 100 || normal.LeftWingW != 0 {
			t.Fatalf("expected 2-col right side-rail on iPad landscape, got %+v", normal)
		}
		mirrored := resolveFullscreenLayout(fullscreenLayoutInput{
			ViewportW: 1133, ViewportH: 744, StreamW: 1280, StreamH: 800, MirrorHand: true,
		})
		if mirrored.Mode != fullscreenDockSideRail || mirrored.WingCols != 2 || mirrored.LeftWingW < 100 || mirrored.RightWingW != 0 {
			t.Fatalf("expected mirrored 2-col left side-rail on iPad landscape, got %+v", mirrored)
		}
	})

	t.Run("iPad portrait and iPhone portrait use maximized top-stage without fixed trackpad", func(t *testing.T) {
		for _, tc := range []struct {
			name      string
			w, h      float32
			minStageH float32
		}{
			{"iPad mini portrait", 744, 1133, 880},
			{"iPhone 17 portrait", 402, 874, 620},
			{"iPhone SE portrait", 375, 667, 420},
		} {
			l := resolveFullscreenLayout(fullscreenLayoutInput{
				ViewportW: tc.w, ViewportH: tc.h, StreamW: 1280, StreamH: 800,
			})
			if l.Mode != fullscreenDockTopStage || !l.StageFlexible || l.StageHeight < tc.minStageH {
				t.Fatalf("%s: expected maximized flexible top-stage (>=%.0f), got %+v", tc.name, tc.minStageH, l)
			}
			if l.TopBarHeight+l.StageHeight+l.BottomDeckH > tc.h+1 {
				t.Fatalf("%s: vertical sum exceeds viewport: %+v", tc.name, l)
			}
		}
	})

	t.Run("iPhone Duo / Android Fold unfolded stays top-stage with crease gap in both orientations", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			w, h float32
		}{
			{"Duo unfolded portrait", 780, 860},
			{"Duo unfolded landscape", 860, 780},
			{"Android Fold unfolded", 840, 700},
		} {
			l := resolveFullscreenLayout(fullscreenLayoutInput{
				ViewportW: tc.w, ViewportH: tc.h, StreamW: 1280, StreamH: 800,
			})
			if l.Mode != fullscreenDockTopStage || !l.FoldCrease || l.CreaseGap <= 0 {
				t.Fatalf("%s: expected top-stage with fold crease gap, got %+v", tc.name, l)
			}
			// Top stage must finish above the midpoint hinge so Mac video does not straddle crease.
			if stageBottom := l.TopBarHeight + l.StageHeight; stageBottom > tc.h*0.50 {
				t.Fatalf("%s: top stage bottom %.1f straddles midpoint %.1f", tc.name, stageBottom, tc.h*0.50)
			}
		}
	})

	t.Run("Explicit Android hinge FoldSplitY constrains top stage above hinge", func(t *testing.T) {
		l := resolveFullscreenLayout(fullscreenLayoutInput{
			ViewportW: 900, ViewportH: 720, StreamW: 1280, StreamH: 800, FoldSplitY: 360,
		})
		if l.Mode != fullscreenDockTopStage || !l.FoldCrease {
			t.Fatalf("expected fold top-stage with explicit FoldSplitY, got %+v", l)
		}
		if l.TopBarHeight+l.StageHeight > 360-l.CreaseGap/2+0.5 {
			t.Fatalf("stage crossed explicit foldSplitY=360: %+v", l)
		}
	})

	t.Run("Keyboard open switches landscape to top-stage above keyboard", func(t *testing.T) {
		l := resolveFullscreenLayout(fullscreenLayoutInput{
			ViewportW: 874, ViewportH: 402, StreamW: 1280, StreamH: 800,
			KeyboardOpen: true, BuiltinKeyboardH: 220,
		})
		if l.Mode != fullscreenDockTopStage || !l.StageFlexible || l.StageHeight < 80 {
			t.Fatalf("expected keyboard-safe top-stage, got %+v", l)
		}
	})
}

func TestFullscreenSurroundingDockUIAcrossDevices(t *testing.T) {
	v := render(t, nil)
	v.message(availableScreen)
	v.message(`{"type":"screen-state","available":true,"permission":true,"active":true,"width":1280,"height":800,"fps":24,"tier":2,"codec":"hevc","zoom":2.2,"follow":true}`)

	// 1. Auto-opens directly into pure screen mode in portrait (390x844 -> top-stage with
	// 4-key top bar, maximized canvas, NO fixed traditional trackpad, single-row OLED bar, remoteActions).
	topBar := v.bounds("全屏顶栏")
	stage := v.bounds("桌面画面")
	if stage.Y < topBar.Y+topBar.H-1 {
		t.Fatalf("portrait fullscreen stage overlapped top bar: topBar=%+v stage=%+v", topBar, stage)
	}
	if _, ok := v.Find("触控板"); ok {
		t.Fatal("portrait pure screen mode must NOT mount fixed traditional trackpad")
	}
	if stage.H < 450 {
		t.Fatalf("portrait pure screen mode should reclaim generous canvas height (>=450pt), got %.1f", stage.H)
	}
	for _, forbidden := range []string{"收起或展开浮控", "画质档位", "静音", "取消静音"} {
		if _, ok := v.Find(forbidden); ok {
			t.Fatalf("portrait top bar must not contain removed button %q", forbidden)
		}
	}
	// Phone auto-enters comfort fit zoom ("还原" + "适应"); dual zoom buttons remain independent
	// and clickable, driving local viewport zoom with 0 remote action:zoom (without Retina PixelLongEdge).
	v.messages = nil
	v.bounds("还原")
	v.click("适应")
	if v.remote.desktop.viewScale != 1.6 || !v.remote.prefs.ScreenZoomCustom || !v.remote.desktop.followCursor || len(v.messages) != 0 {
		t.Fatalf("expected local zoom cycle from Fit to 1.6x in fullscreen, got scale=%g custom=%v follow=%v msgs=%+v", v.remote.desktop.viewScale, v.remote.prefs.ScreenZoomCustom, v.remote.desktop.followCursor, v.messages)
	}

	// 2. Rotate to iPhone SE landscape (667x375 -> centered stage + pared-down left/right wings, zero overlap).
	v.Resize(667, 375)
	v.Frame()
	leftWing := v.bounds("左侧控栏")
	centerStage := v.bounds("桌面画面")
	rightWing := v.bounds("右侧控栏")
	if centerStage.X < leftWing.X+leftWing.W-1 || rightWing.X < centerStage.X+centerStage.W-1 {
		t.Fatalf("dual-wing overlapped center stage: left=%+v stage=%+v right=%+v", leftWing, centerStage, rightWing)
	}
	if rightWing.X+rightWing.W < 660 {
		t.Fatalf("dual-wing right wing stopped short of right edge: right=%+v", rightWing)
	}
	for _, forbidden := range []string{"收起或展开浮控", "画质档位", "切换左右手", "静音", "切桌面"} {
		if _, ok := v.Find(forbidden); ok {
			t.Fatalf("dual-wing must not contain removed/demoted button %q", forbidden)
		}
	}
	// Enter key works directly in dual-wing mode.
	v.click("回车")
	if msg := v.last(); msg.Type != "key" || msg.Key != "enter" {
		t.Fatalf("expected enter key from wing, got %+v", msg)
	}

	// 3. Resize to iPad mini landscape (1133x744 -> edge-docked stage + pared-down single vertical side rail).
	v.Resize(1133, 744)
	v.Frame()
	rail := v.bounds("侧边控轨")
	ipadStage := v.bounds("桌面画面")
	if rail.X < ipadStage.X+ipadStage.W-1 {
		t.Fatalf("default iPad side-rail should sit right of stage without overlap: stage=%+v rail=%+v", ipadStage, rail)
	}
	// Mirror hand preference flips side-rail to left cleanly.
	v.remote.prefs.FullscreenMirrorHand = true
	v.remote.refresh()
	v.Frame()
	rail = v.bounds("侧边控轨")
	ipadStage = v.bounds("桌面画面")
	if ipadStage.X < rail.X+rail.W-1 {
		t.Fatalf("mirrored iPad side-rail overlapped stage: rail=%+v stage=%+v", rail, ipadStage)
	}
	v.remote.prefs.FullscreenMirrorHand = false
	v.remote.refresh()
	v.Frame()

	// 4. Resize to iPhone Duo / Fold unfolded landscape (860x780 -> top-stage with crease clearance, NOT dual-wing).
	v.Resize(860, 780)
	v.Frame()
	duoTop := v.bounds("全屏顶栏")
	duoStage := v.bounds("桌面画面")
	if duoStage.Y+duoStage.H > 780*0.50+2 {
		t.Fatalf("Duo unfolded stage straddled fold midpoint: top=%+v stage=%+v", duoTop, duoStage)
	}
	if _, ok := v.Find("触控板"); ok {
		t.Fatal("Duo unfolded pure screen mode must not mount duplicate fixed trackpad")
	}

	// 5. Long-pressing ⌘ in iPad landscape side-rail opens ⌘C/⌘V/⌘Z/⌘W/⌘R shortcut subbar;
	// voice dictation stop/cancel works cleanly.
	v.Resize(1133, 744)
	v.Frame()
	for _, forbidden := range []string{"收起或展开浮控", "画质档位", "静音", "切桌面", "切换左右手", "⌥", "⌃", "⇧", "↑", "←", "↓", "→"} {
		if _, ok := v.Find(forbidden); ok {
			t.Fatalf("simplified iPad side-rail must not show %q when keyboard closed", forbidden)
		}
	}
	cmdPos := v.bounds("⌘").Center()
	v.FingerDown(cmdPos)
	v.Advance(toolbarHoldDelay + 30*time.Millisecond)
	v.FingerUp(cmdPos)
	v.Frame()
	v.bounds("全屏命令快捷栏")
	v.click("⌘C")
	if msg := v.last(); msg.Type != "key" || msg.Key != "c" || len(msg.Modifiers) != 1 || msg.Modifiers[0] != "cmd" {
		t.Fatalf("expected ⌘C shortcut from long-press cmd subbar, got %+v", msg)
	}
	v.message(`{"type":"caption","phase":"listening","partialText":"实时字幕"}`)
	v.Advance(100 * time.Millisecond)
	v.bounds("取消听写")
	v.click("停止听写")
	if msg := v.last(); msg.Action != "stop" {
		t.Fatalf("expected stop dictation from side rail, got %+v", msg)
	}
}

func TestIPadAutoOpenDesktopAndRememberedZoom(t *testing.T) {
	v := render(t, nil)
	// Resize to iPad mini landscape BEFORE screen-state arrives.
	v.Resize(1133, 744)
	v.Frame()

	// Receiving available screen-state on iPad automatically opens pure screen mode
	// at 1x with Retina 3200px (Tier 5) auto ceiling.
	v.message(availableScreen)
	if !v.remote.desktop.open {
		t.Fatalf("expected iPad to auto-open pure screen mode: open=%v", v.remote.desktop.open)
	}
	startMsg := v.last()
	if startMsg.Action != "start" || startMsg.Zoom != 1 || startMsg.MaxEdge != 3200 {
		t.Fatalf("expected iPad start with zoom=1 maxEdge=3200, got %+v", startMsg)
	}
	v.bounds("侧边控轨")

	// User toggles local zoom on (default Fit mode, fallback 2.2x on near-16:10 iPad stage),
	// cycles Fit -> 1.6x -> 2.2x -> 3x, toggles off (1x), and toggles back on -> restores remembered 3x!
	v.messages = nil
	v.click("缩放")
	if v.remote.desktop.viewScale != 2.2 || !v.remote.desktop.viewFitMode || v.remote.prefs.ScreenZoomCustom || !v.remote.desktop.followCursor || v.remote.desktop.zoom > 1.01 {
		t.Fatalf("expected zoom toggle on to enter fit mode (2.2x fallback), got scale=%v fitMode=%v custom=%v follow=%v loupe=%v", v.remote.desktop.viewScale, v.remote.desktop.viewFitMode, v.remote.prefs.ScreenZoomCustom, v.remote.desktop.followCursor, v.remote.desktop.zoom)
	}
	v.click("适应")
	if v.remote.desktop.viewScale != 1.6 || !v.remote.prefs.ScreenZoomCustom || v.remote.prefs.ScreenZoomLevel != 1.6 {
		t.Fatalf("expected ratio cycle Fit -> 1.6x, got scale=%v custom=%v level=%v", v.remote.desktop.viewScale, v.remote.prefs.ScreenZoomCustom, v.remote.prefs.ScreenZoomLevel)
	}
	v.click("1.6×")
	v.click("2.2×")
	if v.remote.desktop.viewScale != 3 || v.remote.prefs.ScreenZoomLevel != 3 {
		t.Fatalf("expected ratio cycle to 3x, got scale=%v level=%v", v.remote.desktop.viewScale, v.remote.prefs.ScreenZoomLevel)
	}
	v.click("还原")
	if v.remote.desktop.viewScale != 1 || v.remote.desktop.followCursor || !v.remote.prefs.ScreenZoomCustom || v.remote.prefs.ScreenZoomLevel != 3 {
		t.Fatalf("expected zoom toggle off to 1x while remembering custom 3x, got scale=%v follow=%v custom=%v level=%v", v.remote.desktop.viewScale, v.remote.desktop.followCursor, v.remote.prefs.ScreenZoomCustom, v.remote.prefs.ScreenZoomLevel)
	}
	// Adjusting ratio while zoom is OFF auto-enables local zoom to the next preset (4x).
	v.click("3×")
	if v.remote.desktop.viewScale != 4 || !v.remote.desktop.followCursor || v.remote.prefs.ScreenZoomLevel != 4 {
		t.Fatalf("expected ratio click while off to auto-enable local zoom at 4x, got scale=%v follow=%v level=%v", v.remote.desktop.viewScale, v.remote.desktop.followCursor, v.remote.prefs.ScreenZoomLevel)
	}
	// Toggle off then on again -> restores 4x.
	v.click("还原")
	v.click("缩放")
	if v.remote.desktop.viewScale != 4 || !v.remote.desktop.followCursor {
		t.Fatalf("expected second toggle on to restore remembered 4x, got scale=%v follow=%v", v.remote.desktop.viewScale, v.remote.desktop.followCursor)
	}
	if len(v.messages) != 0 {
		t.Fatalf("local zoom controls emitted remote commands: %+v", v.messages)
	}

	// Single click on `<` (退出全屏) goes straight to pure trackpad home (NO intermediate preview)!
	v.click("返回触控板")
	if v.remote.desktop.open || !v.remote.desktop.userExitedToHome {
		t.Fatalf("expected single click exit to close desktop directly: open=%v exited=%v", v.remote.desktop.open, v.remote.desktop.userExitedToHome)
	}
	if _, ok := v.Find("桌面画面"); ok {
		t.Fatal("half-screen desktop preview must never appear after exiting pure screen")
	}
	v.bounds("触控板")
	// Subsequent screen-state must NOT pull user back into screen mode.
	v.message(availableScreen)
	if v.remote.desktop.open {
		t.Fatal("manual exit to home must not be overridden by auto-open in same connection")
	}

	// Each desktop session opens at 1x; the zoom button remembers 4x locally.
	v.click("进入桌面模式")
	reopenMsg := v.last()
	if reopenMsg.Action != "start" || reopenMsg.Zoom != 1 || reopenMsg.MaxEdge != 3200 {
		t.Fatalf("expected reopened desktop at 1x with maxEdge=3200, got %+v", reopenMsg)
	}
	v.messages = nil
	v.bounds("4×")
	v.click("缩放")
	if v.remote.desktop.viewScale != 4 || !v.remote.desktop.followCursor || len(v.messages) != 0 {
		t.Fatalf("expected local zoom enable at remembered 4x without remote command, got scale=%v follow=%v msgs=%+v", v.remote.desktop.viewScale, v.remote.desktop.followCursor, v.messages)
	}
}

func TestProximitySuppressedWhileDesktopOpenOrLandscape(t *testing.T) {
	v := render(t, nil)
	v.remote.power = make(chan powerState, 1)
	v.remote.prefs.ProximityAudio = true
	v.remote.syncPower()
	if st := <-v.remote.power; !st.proximity {
		t.Fatal("expected proximity enabled in portrait non-desktop mode")
	}

	// 1. Receiving available screen auto-opens pure screen mode in portrait and suppresses proximity blackout.
	v.message(availableScreen)
	if !v.remote.desktop.open || !v.remote.suppressProximitySensor() {
		t.Fatal("expected proximity suppressed while desktop screen is open")
	}
	if st := <-v.remote.power; st.proximity {
		t.Fatal("powerState.proximity must be false while desktop screen is open")
	}

	// 2. Single-click exit back to pure trackpad home restores proximity in portrait.
	v.click("返回触控板")
	if v.remote.desktop.open || v.remote.suppressProximitySensor() {
		t.Fatal("expected proximity re-enabled after exiting desktop in portrait")
	}
	if st := <-v.remote.power; !st.proximity {
		t.Fatal("powerState.proximity must restore true after exiting desktop in portrait")
	}

	// 3. Rotating to landscape suppresses proximity and auto-opens pure screen mode.
	v.Resize(844, 390)
	v.Frame()
	if !v.remote.suppressProximitySensor() {
		t.Fatal("expected proximity suppressed in landscape orientation")
	}
	if st := <-v.remote.power; st.proximity {
		t.Fatal("powerState.proximity must be false in landscape orientation")
	}
	if !v.remote.desktop.open {
		t.Fatal("expected rotating to landscape to auto-open desktop screen")
	}
	v.bounds("左侧控栏")
	v.bounds("右侧控栏")
}

func TestLandscapeAutoOpensFullscreenDesktop(t *testing.T) {
	// 1. Connecting while already in landscape opens desktop automatically.
	v := render(t, nil)
	v.Resize(874, 402)
	v.Frame()
	v.message(availableScreen)
	if !v.remote.desktop.open {
		t.Fatal("expected phone already in landscape to auto-open desktop")
	}
	v.bounds("左侧控栏")
	v.bounds("右侧控栏")

	// Single-click exit closes desktop immediately without intermediate half-screen preview.
	v.click("返回触控板")
	if v.remote.desktop.open {
		t.Fatal("expected desktop closed in one step")
	}
	v.message(availableScreen)
	if v.remote.desktop.open {
		t.Fatal("manual exit in landscape must not be overridden immediately")
	}

	// Rotating back to portrait resets exitLandscape; rotating to landscape again auto-opens!
	v.Resize(402, 874)
	v.Frame()
	if v.remote.desktop.open {
		t.Fatal("portrait should stay closed until rotated")
	}
	v.Resize(874, 402)
	v.Frame()
	if !v.remote.desktop.open {
		t.Fatal("expected rotating back to landscape to auto-open fullscreen desktop again")
	}
	v.bounds("左侧控栏")
}

func TestFullscreenBottomOLEDAppSwitcherAndTouchBar(t *testing.T) {
	// 1. iPad mini landscape (1133x744, 16:10 stream) has >100pt vertical slack -> dual-row OLED deck.
	ipad := resolveFullscreenLayout(fullscreenLayoutInput{
		ViewportW: 1133, ViewportH: 744, StreamW: 1280, StreamH: 800,
	})
	if ipad.BottomStrip != fullscreenStripDual {
		t.Fatalf("expected iPad landscape to mount dual-row OLED deck, got %+v", ipad)
	}

	// 2. iPhone 17 landscape with safe insets (874x402, L=62 R=62 B=12) has ~56pt vertical slack -> single-row OLED bar.
	iphone17 := resolveFullscreenLayout(fullscreenLayoutInput{
		ViewportW: 874, ViewportH: 402, SafeLeft: 62, SafeRight: 62, SafeBottom: 12,
		StreamW: 1280, StreamH: 800,
	})
	if iphone17.BottomStrip != fullscreenStripSingle {
		t.Fatalf("expected iPhone 17 landscape to mount single-row merged OLED bar, got %+v", iphone17)
	}

	// 3. UI verification: render both iPad (dual-row) and iPhone 17 (single-row)
	// with live apps + Touch Bar items, ensuring zero overlap with stage and clickable shortcuts.
	v := render(t, nil)
	v.message(`{"type":"apps","items":[{"pid":10,"bundleId":"com.apple.Safari","name":"Safari","active":true},{"pid":11,"bundleId":"com.microsoft.VSCode","name":"Code"}]}`)
	v.Resize(1133, 820)
	v.Frame()
	v.message(availableScreen)
	v.message(`{"type":"screen-state","available":true,"permission":true,"active":true,"width":1280,"height":800,"fps":60,"tier":4,"codec":"hevc","zoom":1,"follow":false}`)
	v.Frame()

	stage := v.bounds("桌面画面")
	bottomBar := v.bounds("全屏底栏")
	if bottomBar.Y < stage.Y+stage.H-1 {
		t.Fatalf("iPad bottom OLED bar overlapped stage: stage=%+v bar=%+v", stage, bottomBar)
	}
	v.click("Code")
	if msg := v.last(); msg.Type != "activate-app" || msg.PID != 11 {
		t.Fatalf("expected activate-app PID 11 from fullscreen bottom app switcher, got %+v", msg)
	}
	v.click("查找")
	if msg := v.last(); msg.Type != "key" || msg.Key != "f" {
		t.Fatalf("expected Touch Bar shortcut (Cmd+F) from fullscreen bottom deck, got %+v", msg)
	}

	// Switch to iPhone 17 landscape with 16:9 stream (~45pt slack -> single-row OLED bar).
	v.Resize(874, 402)
	v.message(`{"type":"screen-state","available":true,"permission":true,"active":true,"width":1920,"height":1080,"fps":60,"tier":3,"codec":"hevc","zoom":2.2,"follow":true}`)
	v.Frame()
	pStage := v.bounds("桌面画面")
	pBar := v.bounds("全屏底栏")
	if pBar.Y < pStage.Y+pStage.H-1 {
		t.Fatalf("phone bottom single-row OLED bar overlapped stage: stage=%+v bar=%+v", pStage, pBar)
	}
	// Single-row OLED bar defaults directly to "bar" (Touch Bar + Control Strip),
	// with [应用] toggling to the app list and [⌄] collapsing to a slim pull-tab.
	v.click("查找")
	if msg := v.last(); msg.Type != "key" || msg.Key != "f" {
		t.Fatalf("expected Touch Bar shortcut immediately visible in default single-row bar mode, got %+v", msg)
	}
	v.click("切应用栏")
	v.Frame()
	v.click("Safari")
	if msg := v.last(); msg.Type != "activate-app" || msg.PID != 10 {
		t.Fatalf("expected activate-app PID 10 after switching single-row bar to apps, got %+v", msg)
	}
	v.click("切快捷栏")
	v.Frame()
	v.bounds("展开控制条")

	// Collapsing single-row bar shrinks it into a slim pull-tab and returns height to the stage.
	barExpanded := v.bounds("全屏底栏")
	v.click("收起快捷栏")
	v.Frame()
	barCollapsed := v.bounds("全屏底栏")
	if barCollapsed.H >= barExpanded.H-8 {
		t.Fatalf("expected single-row collapse to reclaim vertical space: expanded=%.1f collapsed=%.1f", barExpanded.H, barCollapsed.H)
	}
	v.click("展开快捷栏")
	v.Frame()
	v.bounds("查找")
}

func TestTouchBarMultiDisplayControlsAndAutoRotate(t *testing.T) {
	// 1. Receiving available screen on portrait phone auto-opens pure screen mode with
	// free auto orientation (portrait or landscape), and clicking `<` locks portrait directly.
	var orientations []string
	v := render(t, func(a *app) {
		a.setOrientationFn = func(mode string) { orientations = append(orientations, mode) }
	})
	v.message(availableScreen)
	if !v.remote.desktop.open {
		t.Fatal("expected portrait phone to auto-open pure screen mode on connect")
	}
	if len(orientations) != 1 || orientations[0] != "auto" {
		t.Fatalf("expected upright pure screen mode to allow auto orientation, got %v", orientations)
	}
	v.click("返回触控板")
	if v.remote.desktop.open || len(orientations) != 2 || orientations[1] != "portrait" {
		t.Fatalf("expected single-step exit to close desktop and restore portrait orientation, open=%v orientations=%v", v.remote.desktop.open, orientations)
	}
	// Re-opening via 看桌面 allows free orientation again.
	v.click("进入桌面模式")
	if !v.remote.desktop.open || orientations[len(orientations)-1] != "auto" {
		t.Fatalf("expected 看桌面 to open pure screen mode: open=%v orientations=%v", v.remote.desktop.open, orientations)
	}

	// 2. Multi-display Touch Bar pills appear when >=2 displays are reported
	// and send select-display / solo-display / restore-displays commands.
	v.Resize(1133, 744)
	v.Frame()
	v.message(`{"type":"screen-state","available":true,"permission":true,"active":true,"width":2560,"height":1600,"fps":60,"tier":4,"codec":"hevc","zoom":1,"follow":false,"displays":[{"id":1,"name":"内屏","main":true,"builtin":true,"enabled":true,"active":true},{"id":2,"name":"屏1","enabled":true,"active":false}]}`)
	v.Frame()
	v.click("屏1")
	if msg := v.last(); msg.Type != "screen" || msg.Action != "select-display" || msg.DisplayID != 2 {
		t.Fatalf("expected select-display 2, got %+v", msg)
	}
	// First click on 仅此屏 arms inline confirmation instead of immediately disabling other displays.
	v.click("仅此屏")
	if msg := v.last(); msg.Action == "solo-display" {
		t.Fatalf("single tap on 仅此屏 must arm confirmation instead of firing solo-display immediately, got %+v", msg)
	}
	v.bounds("确认仅此屏")
	v.click("取消仅此屏")
	if v.remote.desktop.soloConfirmArmed {
		t.Fatal("expected cancel to disarm solo-display confirmation")
	}
	// Confirming sends solo-display and displays a non-technical feedback toast.
	v.click("仅此屏")
	v.click("确认仅此屏")
	if msg := v.last(); msg.Type != "screen" || msg.Action != "solo-display" || msg.DisplayID != 1 {
		t.Fatalf("expected solo-display 1 after confirmation, got %+v", msg)
	}
	if !strings.Contains(v.remote.desktop.toast, "内屏") || !strings.Contains(v.remote.desktop.toast, "恢复多屏") {
		t.Fatalf("expected solo-display feedback toast, got %q", v.remote.desktop.toast)
	}
	// Simulate Mac response with display 2 temporarily disabled -> shows 恢复多屏.
	v.message(`{"type":"screen-state","available":true,"permission":true,"active":true,"width":2560,"height":1600,"fps":60,"tier":4,"codec":"hevc","zoom":1,"follow":false,"displays":[{"id":1,"name":"内屏","main":true,"builtin":true,"enabled":true,"active":true},{"id":2,"name":"屏1","enabled":false,"active":false}]}`)
	v.Frame()
	v.bounds("屏1·关")
	v.click("恢复多屏")
	if msg := v.last(); msg.Type != "screen" || msg.Action != "restore-displays" {
		t.Fatalf("expected restore-displays, got %+v", msg)
	}
	if !strings.Contains(v.remote.desktop.toast, "已恢复多屏") {
		t.Fatalf("expected restore-displays toast, got %q", v.remote.desktop.toast)
	}

	// 3. Proactive landscape check: if screen-state arrives BEFORE control-state
	// while already in landscape, gaining control immediately auto-opens desktop.
	v2 := render(t, func(a *app) {
		a.control = event{Type: "control-state", IsController: false}
	})
	v2.Resize(874, 402)
	v2.Frame()
	v2.message(availableScreen)
	if v2.remote.desktop.open {
		t.Fatal("should not open before control is granted")
	}
	v2.message(`{"type":"control-state","isController":true}`)
	v2.Frame()
	if !v2.remote.desktop.open {
		t.Fatal("expected gaining control while already in landscape to proactively open desktop")
	}
}

func TestFullscreenVoiceSingleHapticAndStartingDistinction(t *testing.T) {
	v := render(t, nil)
	haptics := &countingHaptics{}
	v.remote.pad.haptic = haptics
	v.Resize(1133, 744)
	v.Frame()
	v.message(availableScreen)
	v.Frame()

	// Starting state (mic opening) shows "开启中" (NOT "停止") so user isn't misled to speak early.
	v.remote.starting = true
	v.remote.refresh()
	v.Frame()
	if !v.HasText("开启中") {
		t.Fatalf("expected fullscreen voice button to show 开启中 while starting, got %v", v.Texts())
	}
	if _, ok := v.Find("停止听写"); ok {
		t.Fatal("starting state must not claim 停止听写 before mic is actually live")
	}

	// Recording state switches to bright recording "停止" / "停止听写".
	v.remote.starting = false
	v.message(`{"type":"caption","phase":"listening"}`)
	v.Frame()
	if !v.HasText("停止") {
		t.Fatalf("expected fullscreen voice button to show 停止 once listening, got %v", v.Texts())
	}
	v.click("停止听写")
	v.message(`{"type":"caption","phase":"idle"}`)
	v.Frame()

	// Clicking fullscreen voice button to start dictation fires EXACTLY 1 haptic (no button+startVoice double haptic).
	haptics.lights = 0
	v.click("轻点说话")
	if haptics.lights != 1 {
		t.Fatalf("expected exactly 1 light haptic when tapping fullscreen voice button, got %d", haptics.lights)
	}
}

func TestDynamicIslandLandscapeFullscreenLayout(t *testing.T) {
	// 1. Layout math across asymmetric left-flip, right-flip, and symmetric Dynamic Island insets.
	leftFlip := resolveFullscreenLayout(fullscreenLayoutInput{
		ViewportW: 874, ViewportH: 402,
		SafeTop: 0, SafeBottom: 21, SafeLeft: 59, SafeRight: 0,
		StreamW: 1280, StreamH: 800,
	})
	rightFlip := resolveFullscreenLayout(fullscreenLayoutInput{
		ViewportW: 874, ViewportH: 402,
		SafeTop: 0, SafeBottom: 21, SafeLeft: 0, SafeRight: 59,
		StreamW: 1280, StreamH: 800,
	})
	sym := resolveFullscreenLayout(fullscreenLayoutInput{
		ViewportW: 874, ViewportH: 402,
		SafeTop: 0, SafeBottom: 21, SafeLeft: 59, SafeRight: 59,
		StreamW: 1280, StreamH: 800,
	})
	if leftFlip.PadLeft != 59 || leftFlip.PadRight != fullscreenNonIslandEdgePad || leftFlip.PadBottom != 21 {
		t.Fatalf("left-flip outer insets wrong: %+v", leftFlip)
	}
	if rightFlip.PadLeft != fullscreenNonIslandEdgePad || rightFlip.PadRight != 59 || rightFlip.PadBottom != 21 {
		t.Fatalf("right-flip outer insets wrong: %+v", rightFlip)
	}
	if sym.PadLeft != 59 || sym.PadRight != 59 || sym.PadBottom != 21 {
		t.Fatalf("symmetric outer insets wrong: %+v", sym)
	}
	leftStageW := 874 - leftFlip.PadLeft - leftFlip.PadRight - leftFlip.LeftWingW - leftFlip.RightWingW
	rightStageW := 874 - rightFlip.PadLeft - rightFlip.PadRight - rightFlip.LeftWingW - rightFlip.RightWingW
	symStageW := 874 - sym.PadLeft - sym.PadRight - sym.LeftWingW - sym.RightWingW
	if leftStageW != rightStageW {
		t.Fatalf("asymmetric left/right flips should yield identical stage width: left=%.1f right=%.1f", leftStageW, rightStageW)
	}
	if leftStageW < symStageW+40 {
		t.Fatalf("asymmetric flip should reclaim non-island width for canvas: asym=%.1f sym=%.1f", leftStageW, symStageW)
	}
	if leftFlip.BottomStrip != fullscreenStripSingle || rightFlip.BottomStrip != fullscreenStripSingle || sym.BottomStrip != fullscreenStripSingle {
		t.Fatalf("expected single-row OLED bar across all iPhone 17 landscape modes: L=%s R=%s S=%s", leftFlip.BottomStrip, rightFlip.BottomStrip, sym.BottomStrip)
	}

	// 2. End-to-end ui.Tester verification on iPhone 17 landscape (874x402).
	v := render(t, nil)
	v.message(`{"type":"apps","items":[{"pid":10,"bundleId":"com.apple.Safari","name":"Safari","active":true},{"pid":11,"bundleId":"com.apple.Terminal","name":"Terminal"}]}`)
	v.Resize(874, 402)
	v.SetInsets(0, 0, 21, 59) // Left-flip: Dynamic Island on left (59pt), Home Indicator at bottom (21pt)
	v.Frame()
	v.message(availableScreen)
	v.message(`{"type":"screen-state","available":true,"permission":true,"active":true,"width":1280,"height":800,"fps":60,"tier":3,"codec":"hevc","zoom":2.2,"follow":true}`)
	v.Frame()

	assertLandscapeInvariants := func(name string, safeL, safeR, safeB float32, expectCompactLeft, expectCompactRight bool) {
		t.Helper()
		leftWing := v.bounds("左侧控栏")
		stage := v.bounds("桌面画面")
		rightWing := v.bounds("右侧控栏")
		bottomBar := v.bounds("全屏底栏")

		if leftWing.X < safeL-0.5 {
			t.Fatalf("%s: left wing collided with left safe area %.1f: %+v", name, safeL, leftWing)
		}
		if rightWing.X+rightWing.W > 874-safeR+0.5 {
			t.Fatalf("%s: right wing collided with right safe area %.1f: %+v", name, safeR, rightWing)
		}
		if expectCompactRight {
			rightGap := 874 - (rightWing.X + rightWing.W)
			if rightGap < 8 || rightGap > 14 {
				t.Fatalf("%s: expected compact 8-14pt right margin (no huge black bar), got %.1f (rightWing=%+v)", name, rightGap, rightWing)
			}
		}
		if expectCompactLeft {
			leftGap := leftWing.X
			if leftGap < 8 || leftGap > 14 {
				t.Fatalf("%s: expected compact 8-14pt left margin (no huge black bar), got %.1f (leftWing=%+v)", name, leftGap, leftWing)
			}
		}
		if stage.X < leftWing.X+leftWing.W-0.5 || rightWing.X < stage.X+stage.W-0.5 {
			t.Fatalf("%s: wings overlapped stage: L=%+v stage=%+v R=%+v", name, leftWing, stage, rightWing)
		}
		if bottomBar.X < leftWing.X+leftWing.W-0.5 || bottomBar.X+bottomBar.W > rightWing.X+0.5 {
			t.Fatalf("%s: bottom OLED bar overlapped side wings: L=%+v bar=%+v R=%+v", name, leftWing, bottomBar, rightWing)
		}
		if bottomBar.Y < stage.Y+stage.H-0.5 {
			t.Fatalf("%s: bottom OLED bar overlapped stage: stage=%+v bar=%+v", name, stage, bottomBar)
		}
		if bottomBar.Y+bottomBar.H > 402-safeB+0.5 {
			t.Fatalf("%s: bottom OLED bar collided with Bottom=%.1f Home Indicator: bar=%+v", name, safeB, bottomBar)
		}
		if leftWing.Y+leftWing.H > 402-safeB+0.5 || rightWing.Y+rightWing.H > 402-safeB+0.5 {
			t.Fatalf("%s: side wings collided with Bottom=%.1f Home Indicator: L=%+v R=%+v", name, safeB, leftWing, rightWing)
		}
		// Dual zoom controls (toggle + ratio) must BOTH stay present and distinct.
		// Phone landscape auto-enters comfort fit zoom ("还原" + "适应").
		zoomToggle := v.bounds("还原")
		zoomLevel := v.bounds("适应")
		if zoomToggle.X+zoomToggle.W > zoomLevel.X+0.5 {
			t.Fatalf("%s: dual zoom buttons overlapped or merged: toggle=%+v level=%+v", name, zoomToggle, zoomLevel)
		}
	}

	// Left-flip (Left=59, Right=0, Bottom=21)
	assertLandscapeInvariants("iPhone17-left-flip", 59, 0, 21, false, true)
	leftFlipStage := v.bounds("桌面画面")
	if leftFlipStage.W < 580 {
		t.Fatalf("left-flip stage width should be maximized (>=580pt), got %.1f", leftFlipStage.W)
	}

	// Verify clipboard banner and sheet overlays also obey left-flip Dynamic Island + Home Indicator.
	receiveJSON(t, v.remote, `{"type":"clipboard-sync","mode":"smart","autoWrite":false,"id":"di-left","sha256":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","text":"hello island","preview":"hello island","originName":"Mac","originPlatform":"macos","createdAtMs":1700000001,"byteLen":12}`)
	v.Frame()
	banner := v.bounds("剪贴板横幅")
	if banner.X < 59 || banner.X+banner.W > 874-10 {
		t.Fatalf("left-flip clipboard banner violated safe area: %+v", banner)
	}
	v.click("跨端剪贴板")
	sheet := v.bounds("剪贴板面板")
	if sheet.X < 59 || sheet.Y+sheet.H > 402-21 {
		t.Fatalf("left-flip clipboard sheet violated safe area: %+v", sheet)
	}
	v.click("关闭剪贴板面板")

	// Right-flip (Left=0, Right=59, Bottom=21)
	v.SetInsets(0, 59, 21, 0)
	v.Frame()
	assertLandscapeInvariants("iPhone17-right-flip", 0, 59, 21, true, false)
	rightFlipStage := v.bounds("桌面画面")
	if rightFlipStage.W != leftFlipStage.W {
		t.Fatalf("right-flip stage width %.1f should match left-flip %.1f", rightFlipStage.W, leftFlipStage.W)
	}
	banner = v.bounds("剪贴板横幅")
	if banner.X < 10 || banner.X+banner.W > 874-59 {
		t.Fatalf("right-flip clipboard banner collided with right Dynamic Island: %+v", banner)
	}
	v.click("跨端剪贴板")
	sheet = v.bounds("剪贴板面板")
	if sheet.X+sheet.W > 874-59 || sheet.Y+sheet.H > 402-21 {
		t.Fatalf("right-flip clipboard sheet violated safe area: %+v", sheet)
	}
	v.click("关闭剪贴板面板")

	// Symmetric iOS report (Left=59, Right=59, Bottom=21)
	v.SetInsets(0, 59, 21, 59)
	v.Frame()
	assertLandscapeInvariants("iPhone17-symmetric", 59, 59, 21, false, false)
	symStage := v.bounds("桌面画面")
	if centerDiff := (symStage.X + symStage.W/2) - 437; centerDiff < -1 || centerDiff > 1 {
		t.Fatalf("symmetric stage should be horizontally centered at 437, got %.1f (%+v)", symStage.X+symStage.W/2, symStage)
	}

	// 3. Zero regression on iPhone SE landscape (667x375, all insets 0) and iPad landscape (1133x744, Top=24 Bottom=20).
	v.Resize(667, 375)
	v.SetInsets(0, 0, 0, 0)
	v.Frame()
	seLeft := v.bounds("左侧控栏")
	seRight := v.bounds("右侧控栏")
	if seLeft.X > 1 || seRight.X+seRight.W < 666 {
		t.Fatalf("iPhone SE landscape should stay edge-to-edge without extra margins: L=%+v R=%+v", seLeft, seRight)
	}

	v.Resize(1133, 744)
	v.SetInsets(24, 0, 20, 0)
	v.Frame()
	ipadRail := v.bounds("侧边控轨")
	ipadStage := v.bounds("桌面画面")
	ipadBar := v.bounds("全屏底栏")
	if ipadStage.Y < 23.5 || ipadRail.Y < 23.5 || ipadBar.Y+ipadBar.H > 744-20+0.5 {
		t.Fatalf("iPad landscape safe area violated: stage=%+v rail=%+v bar=%+v", ipadStage, ipadRail, ipadBar)
	}
	if ipadRail.X < ipadStage.X+ipadStage.W-0.5 || ipadRail.X+ipadRail.W < 1132 {
		t.Fatalf("iPad landscape side rail placement regressed: stage=%+v rail=%+v", ipadStage, ipadRail)
	}
}

func TestPhonePortraitLockAndPhysicalTiltAutoOpen(t *testing.T) {
	// 1. Disconnected phone locks portrait on startup and ignores physical landscape tilt.
	var orientations []string
	v := render(t, func(a *app) {
		a.connected = false
		a.setOrientationFn = func(mode string) { orientations = append(orientations, mode) }
	})
	v.remote.handleDeviceOrientation("portrait", false)
	if len(orientations) != 1 || orientations[0] != "portrait" {
		t.Fatalf("expected phone startup to lock portrait, got %v", orientations)
	}
	v.remote.handleDeviceOrientation("landscape", false)
	if v.remote.desktop.open {
		t.Fatal("disconnected phone must not auto-open desktop on landscape tilt")
	}
	if len(orientations) != 1 || orientations[0] != "portrait" {
		t.Fatalf("disconnected phone must stay locked portrait on landscape tilt, got %v", orientations)
	}

	// 2. Settings page stays locked portrait even when connected & physically tilted landscape.
	v.remote.connected = true
	v.remote.settings = true
	v.message(availableScreen)
	v.remote.handleDeviceOrientation("portrait", false)
	v.remote.handleDeviceOrientation("landscape", false)
	if v.remote.desktop.open {
		t.Fatal("settings page must not auto-open desktop on landscape tilt")
	}
	if orientations[len(orientations)-1] != "portrait" {
		t.Fatalf("settings page must remain portrait, got %v", orientations)
	}

	// 3. Connected phone on main page: physical landscape tilt auto-opens pure screen mode & switches to landscape.
	v.remote.settings = false
	v.remote.handleDeviceOrientation("portrait", false)
	orientations = nil
	v.remote.handleDeviceOrientation("landscape", false)
	if !v.remote.desktop.open {
		t.Fatalf("expected physical landscape tilt while connected to auto-open pure screen mode: open=%v", v.remote.desktop.open)
	}
	if len(orientations) != 1 || orientations[0] != "landscape" {
		t.Fatalf("expected landscape orientation request on auto-open, got %v", orientations)
	}

	// 4. Exiting pure screen while STILL physically held sideways closes desktop in ONE step,
	// immediately restores portrait, and blocks bounce-back even after viewport resizes back to portrait or sensor repeats landscape.
	v.Resize(874, 402)
	v.Frame()
	v.click("返回触控板")
	if v.remote.desktop.open {
		t.Fatal("expected 退出全屏 to close desktop immediately in one step")
	}
	if len(orientations) != 2 || orientations[1] != "portrait" {
		t.Fatalf("expected 退出全屏 to immediately lock portrait, got %v", orientations)
	}
	if !v.remote.desktop.exitLandscape {
		t.Fatal("expected anti-bounce exitLandscape armed when closing in physical landscape")
	}
	// Simulated OS rotation finishing back to portrait (402x874) must NOT clear anti-bounce while still tilted sideways.
	v.Resize(402, 874)
	v.Frame()
	if !v.remote.desktop.exitLandscape {
		t.Fatal("forced portrait resize must not clear exitLandscape while device is physically landscape")
	}
	v.remote.handleDeviceOrientation("landscape", false)
	if v.remote.desktop.open {
		t.Fatal("anti-bounce must prevent reopening while device has not returned upright")
	}
	// Returning physically upright clears anti-bounce; next sideways tilt opens desktop again.
	v.remote.handleDeviceOrientation("portrait", false)
	if v.remote.desktop.exitLandscape {
		t.Fatal("expected physical portrait return to clear anti-bounce lock")
	}
	v.remote.handleDeviceOrientation("landscape", false)
	if !v.remote.desktop.open || orientations[len(orientations)-1] != "landscape" {
		t.Fatalf("expected sideways tilt after returning upright to reopen desktop in landscape: open=%v orientations=%v", v.remote.desktop.open, orientations)
	}

	// 5. Disconnect while desktop is open immediately restores portrait (never auto).
	v.remote.disconnect()
	if v.remote.desktop.open {
		t.Fatal("expected disconnect to close desktop")
	}
	if orientations[len(orientations)-1] != "portrait" {
		t.Fatalf("expected disconnect to restore portrait, got %v", orientations)
	}

	// 6. Manual open/close while physically upright does NOT leave anti-bounce stuck true.
	v.remote.handleDeviceOrientation("portrait", false)
	v.remote.connected = true
	v.remote.control = event{Type: "control-state", IsController: true}
	v.message(availableScreen)
	v.remote.exitScreenToHome(false)
	orientations = nil
	v.remote.openScreen()
	v.Resize(874, 402)
	v.Frame()
	v.remote.exitScreenToHome(false)
	v.Resize(402, 874)
	v.Frame()
	if len(orientations) == 0 || orientations[len(orientations)-1] != "portrait" {
		t.Fatalf("expected closing desktop to restore portrait, got %v", orientations)
	}
	if v.remote.desktop.exitLandscape {
		t.Fatal("closing desktop while physically upright must not leave exitLandscape stuck true")
	}
	v.remote.handleDeviceOrientation("landscape", false)
	if !v.remote.desktop.open {
		t.Fatal("expected physical tilt after upright manual close to auto-open desktop")
	}

	// 7. iPad (isTablet=true) keeps free auto orientation even in narrow split-view viewport width.
	var ipadOrientations []string
	ipad := render(t, func(a *app) {
		a.setOrientationFn = func(mode string) { ipadOrientations = append(ipadOrientations, mode) }
	})
	ipad.Resize(390, 844)
	ipad.Frame()
	ipad.remote.handleDeviceOrientation("portrait", true)
	if len(ipadOrientations) != 1 || ipadOrientations[0] != "auto" {
		t.Fatalf("expected iPad to always stay auto even at narrow width, got %v", ipadOrientations)
	}
	ipad.message(availableScreen)
	ipad.remote.openScreen()
	ipad.remote.closeScreen()
	for _, m := range ipadOrientations {
		if m != "auto" {
			t.Fatalf("iPad orientation must never be locked away from auto, got %v", ipadOrientations)
		}
	}
}

func TestIPadLandscapeCompactKeyboardNoClippingAndDualZoomPreserved(t *testing.T) {
	v, _ := renderWithBuiltinKeyboard(t, nil)
	v.Resize(1180, 820)
	v.SetInsets(24, 0, 20, 0)
	v.Frame()
	v.message(availableScreen)
	v.message(`{"type":"screen-state","available":true,"permission":true,"active":true,"width":2560,"height":1600,"fps":60,"tier":4,"codec":"hevc","zoom":2.2,"follow":true}`)
	v.Frame()

	// Mac focuses a secure password field -> floating focus banner appears on fullscreen stage.
	receiveJSON(t, v.remote, `{"type":"input-mirror-state","active":true,"editable":true,"secure":true,"appName":"loginwindow","revision":1}`)
	v.Frame()
	v.bounds("🔒 检测到密码框 · 轻点输入")

	// Clicking the focus floating pill opens the built-in keyboard in iPad landscape compact mode.
	v.click("🔒 检测到密码框 · 轻点输入")
	v.remote.handleBuiltinKeyboardMetrics([]byte(`{"visible":true,"height":196}`))
	v.Frame()

	// 1. Hard Red Line #1: Top bar preserves BOTH "缩放" toggle and "适应" ratio buttons.
	zoomToggle := v.bounds("缩放")
	zoomLevel := v.bounds("适应")
	if zoomToggle.X+zoomToggle.W > zoomLevel.X+0.5 {
		t.Fatalf("dual zoom buttons overlapped or merged: toggle=%+v level=%+v", zoomToggle, zoomLevel)
	}

	// 2. Single-row 54pt spacious control bar sits cleanly above the 196pt keyboard with ZERO clipping,
	//    features an enlarged Return key (64x42pt) and enlarged modifier/tool buttons (>=38x40pt),
	//    and the elastic stage reclaims >= 420pt of height (no 44pt truncation!).
	bar := v.bounds("iPad紧凑键盘控制条")
	stage := v.bounds("桌面画面")
	hideBtn := v.bounds("收起键盘")
	retBtn := v.bounds("回车")
	cmdBtn := v.bounds("⌘")
	pasteBtn := v.bounds("粘贴")
	if bar.H < 53 || bar.H > 55 {
		t.Fatalf("expected 54pt single-row iPad keyboard bar, got H=%.1f (%+v)", bar.H, bar)
	}
	if retBtn.W < 60 || retBtn.H < 40 {
		t.Fatalf("expected enlarged iPad keyboard Return button (>=60x40pt), got %+v", retBtn)
	}
	if hideBtn.W < 38 || hideBtn.H < 38 || cmdBtn.W < 38 || cmdBtn.H < 38 || pasteBtn.W < 38 || pasteBtn.H < 38 {
		t.Fatalf("expected enlarged iPad keyboard bar buttons (>=38pt), got hide=%+v cmd=%+v paste=%+v", hideBtn, cmdBtn, pasteBtn)
	}
	if retBtn.X+retBtn.W > bar.X+bar.W+0.5 {
		t.Fatalf("iPad keyboard Return button overflowed bar: ret=%+v bar=%+v", retBtn, bar)
	}
	kbdTopY := float32(820 - 20 - 196)
	if bar.Y+bar.H > kbdTopY+1 || hideBtn.Y+hideBtn.H > kbdTopY+1 || retBtn.Y+retBtn.H > kbdTopY+1 {
		t.Fatalf("bottom control bar clipped by keyboard (kbdTopY=%.1f): bar=%+v hide=%+v ret=%+v", kbdTopY, bar, hideBtn, retBtn)
	}
	if stage.H < 420 {
		t.Fatalf("expected expanded iPad landscape desktop stage >=420pt with compact keyboard, got %.1f", stage.H)
	}
	if stage.Y+stage.H > bar.Y+1 {
		t.Fatalf("stage overlapped iPad compact keyboard bar: stage=%+v bar=%+v", stage, bar)
	}

	// Verify 1024pt narrow iPad landscape also fits the entire enlarged keyboard bar without overflow.
	v.Resize(1024, 768)
	v.Frame()
	narrowBar := v.bounds("iPad紧凑键盘控制条")
	narrowRet := v.bounds("回车")
	if narrowRet.W < 60 || narrowRet.H < 40 || narrowRet.X+narrowRet.W > narrowBar.X+narrowBar.W+0.5 {
		t.Fatalf("1024pt iPad landscape keyboard Return overflowed or shrunk: ret=%+v bar=%+v", narrowRet, narrowBar)
	}
	v.Resize(1180, 820)
	v.Frame()

	// 3. Deduplicated i18n secure micro-badge: shows single compact "🔒 密码" (<=96pt),
	//    NEVER verbose/truncated text or duplicate "Built-in keyboard · secure input".
	if !v.HasText("🔒 密码") {
		t.Fatalf("expected single deduplicated secure micro-badge 🔒 密码, got %v", v.Texts())
	}
	if badge := v.bounds("键盘状态胶囊"); badge.W > 96 {
		t.Fatalf("expected compact secure micro-badge width <=96pt, got %.1f (%+v)", badge.W, badge)
	}
	if v.HasText("Built-in keyboard · secure input") || v.HasText("内置键盘 · 安全直发") || v.HasText("🔒 电脑密码框 · 安全输入") {
		t.Fatalf("duplicate or verbose secure input text must not appear alongside secure micro-badge: %v", v.Texts())
	}
	if _, found := v.Find("全屏焦点浮条"); found {
		t.Fatalf("fullscreen focus overlay must not render while keyboard is open: %v", v.Texts())
	}

	// 4. Swipe down >= 36pt from the top edge of the keyboard bar dismisses keyboard and restores SideRail
	//    with a prominent full-width Return button (>=95x48pt) and spacious core buttons (>=44pt tall).
	handle := v.bounds("键盘下拉收起条")
	v.Drag(handle.Center(), ui.Point{X: handle.Center().X, Y: handle.Center().Y + 44})
	v.Frame()
	if v.remote.keyboardOpen.Peek() || v.remote.composerModeValue() != "voice" {
		t.Fatalf("expected downward swipe >=36pt to dismiss keyboard: open=%v mode=%s", v.remote.keyboardOpen.Peek(), v.remote.composerModeValue())
	}
	rail := v.bounds("侧边控轨")
	railRet := v.bounds("回车")
	railKbd := v.bounds("展开键盘")
	railEsc := v.bounds("Esc")
	if railRet.W < 95 || railRet.H < 48 {
		t.Fatalf("expected prominent full-width iPad SideRail Return button (>=95x48pt), got %+v (rail=%+v)", railRet, rail)
	}
	if railKbd.H < 44 || railEsc.H < 44 {
		t.Fatalf("expected enlarged iPad SideRail core buttons (>=44pt tall), got kbd=%+v esc=%+v", railKbd, railEsc)
	}
}

func TestSecureSubmitAutoDismissesBuiltinKeyboardAndLockScreenHint(t *testing.T) {
	now := time.Unix(10000, 0)
	v, _ := renderWithBuiltinKeyboard(t, func(a *app) {
		a.now = func() time.Time { return now }
	})
	v.Resize(1180, 820)
	v.Frame()
	v.message(availableScreen)
	v.message(`{"type":"screen-state","available":true,"permission":true,"active":true,"width":2560,"height":1600,"fps":60,"tier":4,"codec":"hevc","zoom":1,"follow":false}`)
	v.Frame()

	// Focus secure password field and open built-in keyboard.
	receiveJSON(t, v.remote, `{"type":"input-mirror-state","active":true,"editable":true,"secure":true,"appName":"SecurityAgent","revision":1}`)
	v.Frame()
	v.click("🔒 检测到密码框 · 轻点输入")
	v.Frame()
	if !v.remote.isBuiltinKeyboardActive() {
		t.Fatal("expected built-in keyboard active")
	}

	// Press Enter to submit password, then Mac exits secure input 600ms later (< 1.5s) -> auto-dismisses keyboard!
	v.remote.handleBuiltinKeyboardEvent([]byte(`{"action":"enter"}`))
	now = now.Add(600 * time.Millisecond)
	receiveJSON(t, v.remote, `{"type":"input-mirror-state","active":false,"editable":false,"secure":false,"revision":2}`)
	v.Frame()
	if v.remote.keyboardOpen.Peek() || v.remote.isBuiltinKeyboardActive() {
		t.Fatal("expected built-in keyboard to auto-dismiss when Mac exits secure input within 1.5s of Enter")
	}
	v.bounds("侧边控轨")

	// Mac lock-screen state (screenLocked=true) with keyboard CLOSED displays a
	// compact clickable top-right pill that NEVER covers the bottom-center Mac password field.
	if err := v.remote.receiveInputMirrorJSON([]byte(`{"type":"input-mirror-state","active":false,"editable":false,"screenLocked":true,"revision":3}`)); err != nil {
		t.Fatal(err)
	}
	v.Frame()
	stageClosed := v.bounds("桌面画面")
	lockPill := v.bounds("🔒 锁屏 · 输密码")
	if lockPill.H < 27 || lockPill.H > 29 {
		t.Fatalf("expected compact 28pt lock pill, got H=%.1f (%+v)", lockPill.H, lockPill)
	}
	if lockPill.W > 150 {
		t.Fatalf("lock pill must stay compact (<=150pt, not half-screen), got W=%.1f (%+v)", lockPill.W, lockPill)
	}
	if lockPill.Y+lockPill.H > stageClosed.Y+stageClosed.H*0.25 {
		t.Fatalf("lock pill must stay in upper top area, never covering bottom-center Mac password field: pill=%+v stage=%+v", lockPill, stageClosed)
	}

	// Clicking the compact lock pill opens the keyboard:
	// 1) Fullscreen lock overlay MUST completely disappear (zero obstruction on Mac desktop).
	// 2) iPad 48pt bar shows ONLY the ultra-compact "🔒 锁屏" micro-badge (no verbose/duplicate text).
	v.click("🔒 锁屏 · 输密码")
	v.remote.handleBuiltinKeyboardMetrics([]byte(`{"visible":true,"height":196}`))
	v.Frame()
	if !v.remote.isBuiltinKeyboardActive() {
		t.Fatal("expected tapping compact lock pill to open built-in keyboard")
	}
	if _, found := v.Find("全屏锁屏浮标"); found {
		t.Fatalf("fullscreen lock overlay must NOT render while keyboard is open: texts=%v", v.Texts())
	}
	if v.HasText("🔒 锁屏 · 输密码") {
		t.Fatalf("lock stage pill text must not remain while keyboard is open: texts=%v", v.Texts())
	}
	if !v.HasText("🔒 锁屏") {
		t.Fatalf("expected compact lock micro-badge 🔒 锁屏 in iPad keyboard bar, got %v", v.Texts())
	}
	if badge := v.bounds("键盘状态胶囊"); badge.W > 96 {
		t.Fatalf("expected compact lock micro-badge width <=96pt, got %.1f (%+v)", badge.W, badge)
	}
	for _, forbidden := range []string{"Mac is locked", "Mac locked", "Try typing", "电脑处于锁屏界面"} {
		for _, txt := range v.Texts() {
			if strings.Contains(txt, forbidden) {
				t.Fatalf("unexpected verbose/English lock text %q in texts=%v", txt, v.Texts())
			}
		}
	}

	// Dismiss keyboard and verify builtinKeyboardVisible=true alone ALSO suppresses the stage overlay.
	v.remote.dismissKeyboard()
	v.Frame()
	v.bounds("🔒 锁屏 · 输密码")
	v.remote.builtinKeyboardVisible = true
	v.remote.refresh()
	v.Frame()
	if _, found := v.Find("全屏锁屏浮标"); found {
		t.Fatalf("fullscreen lock overlay must NOT render when builtinKeyboardVisible=true: texts=%v", v.Texts())
	}
	v.remote.builtinKeyboardVisible = false
	v.remote.refresh()
	v.Frame()

	// Mac remote-error codes for screen_locked / secure_input / secure_field surface clear non-technical toasts.
	for _, tc := range []struct {
		code string
		want string
	}{
		{"screen_locked", "锁屏界面"},
		{"secure_input", "安全输入保护"},
		{"secure_field", "密码框"},
	} {
		v.remote.desktop.toast = ""
		v.remote.status = ""
		v.message(`{"type":"remote-error","code":"` + tc.code + `"}`)
		v.Frame()
		if !strings.Contains(v.remote.desktop.toast, tc.want) || !strings.Contains(v.remote.status, tc.want) {
			t.Fatalf("remote-error %q did not show expected non-technical hint %q: toast=%q status=%q", tc.code, tc.want, v.remote.desktop.toast, v.remote.status)
		}
		if !v.HasText(v.remote.desktop.toast) {
			t.Fatalf("remote-error %q toast not rendered visibly: toast=%q texts=%v", tc.code, v.remote.desktop.toast, v.Texts())
		}
	}
}

func TestLockScreenBadgeLocaleAndPortraitCompactBehavior(t *testing.T) {
	// 1. SupportedLanguages declares Simplified/Traditional Chinese and English so
	//    mygo.App.Locale() follows the device language instead of defaulting to ["en"].
	langs := SupportedLanguages()
	if len(langs) < 2 || langs[0] != "zh-Hans" {
		t.Fatalf("expected SupportedLanguages to start with zh-Hans and include en, got %v", langs)
	}
	hasEn := false
	for _, l := range langs {
		if l == "en" {
			hasEn = true
		}
	}
	if !hasEn {
		t.Fatalf("SupportedLanguages missing en: %v", langs)
	}

	// 2. Chinese locales (zh-Hans, zh-CN, zh, default empty) NEVER emit English lock text.
	for _, tag := range []string{"", "zh", "zh-Hans", "zh-Hans-CN", "zh-Hant-TW", "zh_CN"} {
		t.Run("zh_locale_"+tag, func(t *testing.T) {
			v, _ := renderWithBuiltinKeyboard(t, nil)
			if tag != "" {
				v.SetLocale(tag)
			}
			v.Resize(1180, 820)
			v.Frame()
			v.message(availableScreen)
			v.message(`{"type":"screen-state","available":true,"permission":true,"active":true,"width":2560,"height":1600,"fps":60,"tier":4,"codec":"hevc","zoom":1,"follow":false}`)
			if err := v.remote.receiveInputMirrorJSON([]byte(`{"type":"input-mirror-state","active":false,"editable":false,"screenLocked":true,"revision":1}`)); err != nil {
				t.Fatal(err)
			}
			v.Frame()
			if !v.HasText("🔒 锁屏 · 输密码") {
				t.Fatalf("locale %q expected Chinese lock pill 🔒 锁屏 · 输密码, got %v", tag, v.Texts())
			}
			for _, txt := range v.Texts() {
				if strings.Contains(txt, "Locked") || strings.Contains(txt, "locked") {
					t.Fatalf("locale %q leaked English lock copy %q in %v", tag, txt, v.Texts())
				}
			}

			// Open keyboard -> stage pill disappears, bar shows compact Chinese "🔒 锁屏".
			v.click("🔒 锁屏 · 输密码")
			v.Frame()
			if v.HasText("🔒 锁屏 · 输密码") {
				t.Fatalf("locale %q stage lock pill still rendered while keyboard open: %v", tag, v.Texts())
			}
			if !v.HasText("🔒 锁屏") {
				t.Fatalf("locale %q expected compact Chinese badge 🔒 锁屏, got %v", tag, v.Texts())
			}
			for _, txt := range v.Texts() {
				if strings.Contains(txt, "Locked") || strings.Contains(txt, "locked") {
					t.Fatalf("locale %q leaked English lock copy %q when keyboard open: %v", tag, txt, v.Texts())
				}
			}
			if got := v.remote.currentLang(); got != domain.LanguageChinese {
				t.Fatalf("locale %q resolved currentLang=%q, want zh", tag, got)
			}
		})
	}

	// 3. English locales (en, en-US) render concise English badges & English remote-error toast.
	for _, tag := range []string{"en", "en-US"} {
		t.Run("en_locale_"+tag, func(t *testing.T) {
			v, _ := renderWithBuiltinKeyboard(t, nil)
			v.SetLocale(tag)
			v.Resize(1180, 820)
			v.Frame()
			v.message(availableScreen)
			v.message(`{"type":"screen-state","available":true,"permission":true,"active":true,"width":2560,"height":1600,"fps":60,"tier":4,"codec":"hevc","zoom":1,"follow":false}`)
			if err := v.remote.receiveInputMirrorJSON([]byte(`{"type":"input-mirror-state","active":false,"editable":false,"screenLocked":true,"revision":1}`)); err != nil {
				t.Fatal(err)
			}
			v.Frame()
			stage := v.bounds("桌面画面")
			pill := v.bounds("🔒 Locked · Type")
			if pill.W > 150 || pill.H < 27 || pill.H > 29 {
				t.Fatalf("locale %q expected compact English lock pill <=150x28pt, got %+v", tag, pill)
			}
			if pill.Y+pill.H > stage.Y+stage.H*0.25 {
				t.Fatalf("locale %q English lock pill must stay in top area: pill=%+v stage=%+v", tag, pill, stage)
			}

			v.click("🔒 Locked · Type")
			v.Frame()
			if _, found := v.Find("全屏锁屏浮标"); found {
				t.Fatalf("locale %q stage lock overlay must not render while keyboard open: %v", tag, v.Texts())
			}
			if !v.HasText("🔒 Locked") {
				t.Fatalf("locale %q expected compact English micro-badge 🔒 Locked, got %v", tag, v.Texts())
			}
			if badge := v.bounds("键盘状态胶囊"); badge.W > 96 {
				t.Fatalf("locale %q English lock micro-badge too wide: %.1f (%+v)", tag, badge.W, badge)
			}
			if got := v.remote.currentLang(); got != domain.LanguageEnglish {
				t.Fatalf("locale %q resolved currentLang=%q, want en", tag, got)
			}
			v.message(`{"type":"remote-error","code":"screen_locked"}`)
			v.Frame()
			if !strings.Contains(v.remote.desktop.toast, "locked") {
				t.Fatalf("locale %q expected English screen_locked toast, got %q", tag, v.remote.desktop.toast)
			}
		})
	}

	// 4. Portrait keyboard input deck renders a single compact micro-badge (no full-width verbose banner).
	t.Run("portrait_keyboard_compact_lock_badge", func(t *testing.T) {
		v, _ := renderWithBuiltinKeyboard(t, nil)
		v.Resize(390, 844)
		v.Frame()
		v.message(availableScreen)
		v.remote.setComposerMode("keyboard", true)
		if err := v.remote.receiveInputMirrorJSON([]byte(`{"type":"input-mirror-state","active":false,"editable":false,"screenLocked":true,"revision":1}`)); err != nil {
			t.Fatal(err)
		}
		v.Frame()
		if !v.HasText("🔒 锁屏") {
			t.Fatalf("expected compact portrait lock micro-badge 🔒 锁屏, got %v", v.Texts())
		}
		if badge := v.bounds("键盘状态徽章"); badge.W > 96 {
			t.Fatalf("portrait lock micro-badge must stay compact (<=96pt), got W=%.1f (%+v)", badge.W, badge)
		}
		if v.HasText("内置键盘 · 按键直发电脑") || v.HasText("🔒 锁屏 · 输密码") {
			t.Fatalf("portrait lock keyboard deck must not duplicate hints: %v", v.Texts())
		}
	})
}

func TestIPadFloatingOrHardwareKeyboardNotDismissedBySafeAreaGuard(t *testing.T) {
	v := render(t, func(a *app) {
		a.builtinKeyboardSupported = false
	})
	v.Resize(1180, 820)
	v.Frame()
	v.remote.handleDeviceOrientation("landscape", true)
	v.click("展开键盘")
	v.Frame()
	if !v.remote.keyboardOpen.Peek() || !v.Focused("文字") {
		t.Fatalf("expected system keyboard focused on iPad: open=%v focused=%v", v.remote.keyboardOpen.Peek(), v.Focused("文字"))
	}

	// Simulate small bottom safe-area fluctuation (e.g. 110pt -> 0pt from iPad floating/hardware keyboard bar).
	v.SetInsets(24, 0, 110, 0)
	v.Frame()
	v.SetInsets(24, 0, 20, 0)
	v.Frame()
	if !v.remote.keyboardOpen.Peek() || !v.Focused("文字") {
		t.Fatalf("iPad floating/hardware keyboard must not be dismissed by >90pt phone safeArea guard: open=%v focused=%v", v.remote.keyboardOpen.Peek(), v.Focused("文字"))
	}
}

func TestNativeGestureAndCompactKeyboardContracts(t *testing.T) {
	checks := map[string][]string{
		"ios/RemoteInput.swift": {
			"TwoFingerArbiterGestureRecognizer",
			`"phase": phase, "cx": cx, "cy": cy, "spread": spread`,
			"preemptForThreeFinger",
		},
		"ios/EmbeddedKeyboard.swift": {
			"isPadLandscapeContainer",
			"handleTopEdgeDismissPan",
			"swipeDismissMinDistance",
		},
		"ios/MypelessKeyboard/KeyboardLayoutSpec.swift": {
			"isPadLandscape: Bool = false",
			"bodyHeight = 196",
		},
		"android/RemoteInput.kt": {
			`.put("phase", "begin")`,
			`.put("spread", spread)`,
		},
		"android/EmbeddedKeyboardController.kt": {
			"swipeDismissMinPx",
			`JSONObject().put("action", "hide")`,
		},
	}
	for path, needles := range checks {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		src := string(raw)
		for _, needle := range needles {
			if !strings.Contains(src, needle) {
				t.Errorf("%s missing expected contract %q", path, needle)
			}
		}
	}
}

func TestPureTwoStateAutoOpenAndManualExitGuards(t *testing.T) {
	t.Run("settings page is never hijacked by auto-open on connect", func(t *testing.T) {
		v := render(t, func(a *app) {
			a.settings = true
		})
		v.message(availableScreen)
		v.Frame()
		if v.remote.desktop.open || !v.remote.settings {
			t.Fatalf("settings page must not be hijacked: open=%v settings=%v", v.remote.desktop.open, v.remote.settings)
		}
	})

	t.Run("iPhone portrait connects directly into pure screen, single-click back stays on pure trackpad home until explicit reopen or host switch", func(t *testing.T) {
		var orientations []string
		v := render(t, func(a *app) {
			a.setOrientationFn = func(mode string) { orientations = append(orientations, mode) }
		})
		v.Resize(402, 874)
		v.Frame()
		v.message(availableScreen)
		v.Frame()
		if !v.remote.desktop.open {
			t.Fatal("expected fresh connect on iPhone portrait to auto-open pure screen mode")
		}
		v.bounds("全屏顶栏")
		v.bounds("桌面画面")
		if _, ok := v.Find("触控板"); ok {
			t.Fatal("portrait pure screen mode must not show fixed trackpad")
		}

		// Click `<` -> one-step return to pure trackpad home (no 40%/60% hybrid!).
		v.click("返回触控板")
		v.Frame()
		if v.remote.desktop.open || !v.remote.desktop.userExitedToHome {
			t.Fatalf("expected one-step exit to home: open=%v exited=%v", v.remote.desktop.open, v.remote.desktop.userExitedToHome)
		}
		if orientations[len(orientations)-1] != "portrait" {
			t.Fatalf("expected iPhone locked portrait on pure trackpad home, got %v", orientations)
		}
		v.bounds("触控板")
		if _, ok := v.Find("桌面画面"); ok {
			t.Fatal("pure trackpad home must never render half-screen desktop preview")
		}

		// Repeated screen-state / control-state / foreground resume MUST NOT pull user back into screen mode.
		v.message(availableScreen)
		v.message(`{"type":"control-state","isController":true}`)
		v.remote.maybeAutoOpenScreen()
		v.Frame()
		if v.remote.desktop.open {
			t.Fatal("userExitedToHome must prevent repeatedly pulling user back to screen mode")
		}

		// Explicit 看桌面 reopens pure screen mode cleanly.
		v.click("进入桌面模式")
		v.Frame()
		if !v.remote.desktop.open || v.remote.desktop.userExitedToHome {
			t.Fatalf("expected explicit 看桌面 to reopen pure screen mode: open=%v exited=%v", v.remote.desktop.open, v.remote.desktop.userExitedToHome)
		}

		// Exit again, then host switch (cluster-switch) resets session so next host auto-opens!
		v.click("返回触控板")
		v.Frame()
		if v.remote.desktop.open || !v.remote.desktop.userExitedToHome {
			t.Fatal("expected exited to home before host switch")
		}
		v.message(`{"type":"cluster-switch","fromHostId":"a","toHostId":"b"}`)
		v.message(availableScreen)
		v.Frame()
		if !v.remote.desktop.open {
			t.Fatal("expected host switch to reset userExitedToHome and auto-open new host screen")
		}
	})

	t.Run("iPad landscape exits in one step to clean landscape pure trackpad home with natural auto orientation", func(t *testing.T) {
		var orientations []string
		v := render(t, func(a *app) {
			a.desktop.tabletKnown = true
			a.desktop.tablet = true
			a.setOrientationFn = func(mode string) { orientations = append(orientations, mode) }
		})
		v.Resize(1194, 834)
		v.Frame()
		v.message(availableScreen)
		v.Frame()
		if !v.remote.desktop.open {
			t.Fatal("expected iPad auto-open pure screen mode")
		}
		v.bounds("侧边控轨")

		// Click `<` -> direct exit to clean pure trackpad home in natural landscape grip (NO half-screen preview, NO forced portrait!).
		v.click("返回触控板")
		v.Frame()
		if v.remote.desktop.open {
			t.Fatal("expected iPad single-step exit to close desktop stream")
		}
		v.bounds("触控板")
		if _, ok := v.Find("桌面画面"); ok {
			t.Fatal("iPad pure trackpad home must never show half-screen desktop preview")
		}
		for _, mode := range orientations {
			if mode != "auto" {
				t.Fatalf("iPad orientation must stay auto, never forced: %v", orientations)
			}
		}
		// Subsequent screen-state must not hijack iPad back into screen mode.
		v.message(availableScreen)
		v.Frame()
		if v.remote.desktop.open {
			t.Fatal("iPad manual exit must stay on pure trackpad home")
		}
	})
}

func TestSimplifiedControlsTopBarSideRailDualWingAndSettings(t *testing.T) {
	t.Run("portrait pure screen has 4-key top bar, hides clipboard when keyboard open, and filters TouchBarActionScreen", func(t *testing.T) {
		v := render(t, nil)
		v.Resize(402, 874)
		v.Frame()
		v.message(availableScreen)
		v.message(`{"type":"screen-state","available":true,"permission":true,"active":true,"width":1280,"height":800,"fps":60,"zoom":2.2,"follow":true}`)
		// Push Touch Bar state containing a self-referential TouchBarActionScreen item + a normal item.
		v.remote.receiveTouchBarState(&domain.TouchBarState{
			Enabled: true,
			AppItems: []domain.TouchBarItem{
				{ID: "screen", Label: "切回桌面", Kind: domain.TouchBarKindAction, Action: domain.TouchBarActionScreen},
				{ID: "find", Label: "查找", Kind: domain.TouchBarKindKey, Key: "f", Modifiers: []domain.RemoteModifier{domain.RemoteCmd}},
			},
		})
		v.Frame()

		// Top bar has exact 4 keys: [<] [还原] [适应] [跨端剪贴板] (phone auto-enters comfort fit zoom).
		for _, want := range []string{"返回触控板", "还原", "适应", "跨端剪贴板"} {
			v.bounds(want)
		}
		for _, forbidden := range []string{"收起或展开浮控", "画质档位", "静音", "取消静音", "触控板"} {
			if _, ok := v.Find(forbidden); ok {
				t.Fatalf("portrait pure screen must not render %q", forbidden)
			}
		}
		// Self-referential TouchBarActionScreen is filtered in pure screen mode; normal item stays visible.
		v.bounds("查找")
		if _, ok := v.Find("切回桌面"); ok {
			t.Fatal("pure screen Touch Bar must filter out self-referential TouchBarActionScreen")
		}

		// Opening keyboard hides top-bar clipboard to avoid duplicate clipboard icons, while keeping dual zoom keys!
		v.click("展开键盘")
		v.Frame()
		if _, ok := v.Find("跨端剪贴板"); ok {
			t.Fatal("top bar clipboard button must hide when keyboard control bar is open")
		}
		v.bounds("返回触控板")
		v.bounds("还原")
		v.bounds("适应")
		v.click("收起键盘")

		// Exiting to pure trackpad home restores TouchBarActionScreen in the Touch Bar.
		v.click("返回触控板")
		v.Frame()
		v.bounds("切回桌面")
	})

	t.Run("Settings hosts video quality and left-handed fullscreen in both Chinese and English", func(t *testing.T) {
		for _, tc := range []struct {
			locale       string
			qualityTitle string
			qualityNext  string
			mirrorOff    string
			mirrorOn     string
		}{
			{"zh-Hans", "桌面画质 · 自动", "桌面画质 · 超清", "桌面左手模式 · 关", "桌面左手模式 · 开"},
			{"en-US", "Desktop Quality · Auto", "Desktop Quality · HD", "Left-handed Desktop Controls · Off", "Left-handed Desktop Controls · On"},
		} {
			t.Run(tc.locale, func(t *testing.T) {
				v := render(t, nil)
				v.SetLocale(tc.locale)
				v.Resize(402, 1600)
				v.Frame()
				v.click("设置")
				v.Frame()
				if !v.HasText(tc.qualityTitle) {
					t.Fatalf("locale %s missing %q in %v", tc.locale, tc.qualityTitle, v.Texts())
				}
				v.click(tc.qualityTitle)
				v.Frame()
				if !v.HasText(tc.qualityNext) || v.remote.prefs.ScreenQuality != screenQualityHD {
					t.Fatalf("locale %s expected %q after cycling quality, got pref=%q texts=%v", tc.locale, tc.qualityNext, v.remote.prefs.ScreenQuality, v.Texts())
				}
				v.bounds(tc.mirrorOff)
				v.click(tc.mirrorOff)
				v.Frame()
				if !v.remote.prefs.FullscreenMirrorHand {
					t.Fatalf("locale %s expected FullscreenMirrorHand=true", tc.locale)
				}
				v.bounds(tc.mirrorOn)
			})
		}
	})
}
