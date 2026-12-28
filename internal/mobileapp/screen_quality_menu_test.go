package mobileapp

import (
	"encoding/json"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/ybbapp/mypeless/internal/buildinfo"
)

func TestScreenQualityAndMetricsControlsAcrossFourFormFactors(t *testing.T) {
	origMode, origChannel, origMobCh := buildinfo.BuildMode, buildinfo.Channel, mobileChannel
	t.Cleanup(func() {
		buildinfo.BuildMode, buildinfo.Channel, mobileChannel = origMode, origChannel, origMobCh
	})
	t.Setenv("MYPELESS_DEBUG_METRICS", "")
	t.Setenv("MYPELESS_SCREEN_DEBUG", "")

	type formFactor struct {
		name                         string
		w, h                         float32
		safeTop, safeR, safeB, safeL float32
		isTablet                     bool
	}
	forms := []formFactor{
		{"iPhone 17 portrait", 402, 874, 59, 0, 34, 0, false},
		{"iPhone SE portrait", 375, 667, 20, 0, 0, 0, false},
		{"iPhone 17 landscape 2-col", 874, 402, 0, 0, 21, 59, false},
		{"iPhone SE landscape 1-col", 667, 375, 0, 0, 0, 0, false},
		{"iPad portrait", 744, 1133, 24, 0, 20, 0, true},
		{"iPad landscape side-rail", 1133, 744, 0, 0, 20, 0, true},
	}

	for _, mode := range []struct {
		name        string
		buildMode   string
		channel     string
		wantMetrics bool
	}{
		{"Debug+Stable", "debug", "stable", true},
		{"Release+Beta", "release", "beta", true},
		{"Release+Stable", "release", "stable", false},
	} {
		t.Run(mode.name, func(t *testing.T) {
			buildinfo.BuildMode = mode.buildMode
			buildinfo.Channel = mode.channel
			mobileChannel = mode.channel

			for _, ff := range forms {
				t.Run(ff.name, func(t *testing.T) {
					v := render(t, func(a *app) {
						if ff.isTablet {
							a.desktop.tabletKnown = true
							a.desktop.tablet = true
						}
					})
					v.Resize(ff.w, ff.h)
					v.SetInsets(ff.safeTop, ff.safeR, ff.safeB, ff.safeL)
					v.Frame()
					v.message(availableScreen)
					v.message(`{"type":"screen-state","available":true,"permission":true,"active":true,"width":1920,"height":1200,"fps":60,"tier":3,"codec":"hevc","zoom":2.2,"follow":true}`)
					v.Frame()

					// Hard red line: BOTH independent zoom controls + quality button always present and within bounds.
					back := v.bounds("返回触控板")
					zoom := v.bounds("缩放")
					ratio := v.bounds("2.2×")
					qual := v.bounds("画质")

					for label, r := range map[string]struct{ x, y, w, h float32 }{
						"返回触控板": {back.X, back.Y, back.W, back.H},
						"缩放":    {zoom.X, zoom.Y, zoom.W, zoom.H},
						"2.2×":  {ratio.X, ratio.Y, ratio.W, ratio.H},
						"画质":    {qual.X, qual.Y, qual.W, qual.H},
					} {
						if r.w < 24 || r.h < 24 {
							t.Fatalf("%s button %q truncated: %+v", ff.name, label, r)
						}
						if r.x < -0.5 || r.y < -0.5 || r.x+r.w > ff.w+0.5 || r.y+r.h > ff.h+0.5 {
							t.Fatalf("%s button %q overflowed viewport (%.0fx%.0f): %+v", ff.name, label, ff.w, ff.h, r)
						}
					}
					// Zoom and ratio must never overlap or merge.
					if zoom.X+zoom.W > ratio.X+0.5 && zoom.Y+zoom.H > ratio.Y+0.5 && ratio.X+ratio.W > zoom.X+0.5 && ratio.Y+ratio.H > zoom.Y+0.5 {
						t.Fatalf("%s zoom & ratio overlapped: zoom=%+v ratio=%+v", ff.name, zoom, ratio)
					}

					// Metrics button strictly gated.
					mRect, hasMetrics := v.Find("指标")
					if hasMetrics != mode.wantMetrics {
						t.Fatalf("%s (%s): metrics button present=%v, want %v", ff.name, mode.name, hasMetrics, mode.wantMetrics)
					}
					if hasMetrics {
						if mRect.W < 24 || mRect.H < 24 || mRect.X+mRect.W > ff.w+0.5 || mRect.Y+mRect.H > ff.h+0.5 {
							t.Fatalf("%s metrics button invalid bounds: %+v", ff.name, mRect)
						}
					}
				})
			}
		})
	}
}

func TestScreenQualityMenuInteractionAndTransportSwitch(t *testing.T) {
	origMode, origChannel, origMobCh := buildinfo.BuildMode, buildinfo.Channel, mobileChannel
	t.Cleanup(func() {
		buildinfo.BuildMode, buildinfo.Channel, mobileChannel = origMode, origChannel, origMobCh
	})
	buildinfo.BuildMode = "debug"
	buildinfo.Channel = "stable"
	mobileChannel = "stable"

	v := render(t, nil)
	v.Resize(402, 874)
	v.Frame()
	v.message(availableScreen)
	v.message(`{"type":"screen-state","available":true,"permission":true,"active":true,"width":1920,"height":1200,"fps":60,"tier":3,"codec":"hevc","zoom":2.2,"follow":true,"transport":"webrtc"}`)
	v.Frame()

	// Open Quality & Transport menu via 画质 button.
	v.click("画质")
	v.Frame()
	v.bounds("画质与传输")
	if !v.HasText("当前：标准模式 · 1920×1200 · 60fps") {
		t.Fatalf("expected readable current status in menu, got %v", v.Texts())
	}

	// Select each of the 4 quality presets without stopping the desktop stream.
	for _, tc := range []struct {
		label      string
		wantPreset string
		wantEdge   int
		wantManual bool
	}{
		{"流畅", screenQualitySmooth, 1600, true},
		{"超清", screenQualityHD, 2560, true},
		{"原画", screenQualityUltra, 3200, true},
		{"自动", screenQualityAuto, 1920, false},
	} {
		v.messages = nil
		v.click(tc.label)
		v.Frame()
		if v.remote.prefs.ScreenQuality != tc.wantPreset {
			t.Fatalf("after clicking %s: pref=%q want %q", tc.label, v.remote.prefs.ScreenQuality, tc.wantPreset)
		}
		if !v.remote.desktop.open {
			t.Fatalf("quality change %s must not close desktop", tc.label)
		}
		msg := v.last()
		if msg.Type != "screen" || msg.Action != "zoom" || msg.MaxEdge != tc.wantEdge {
			t.Fatalf("expected live screen zoom update with MaxEdge=%d, got %+v", tc.wantEdge, msg)
		}
		if msg.ManualQuality == nil || *msg.ManualQuality != tc.wantManual {
			t.Fatalf("quality %s: ManualQuality=%v want %v", tc.label, msg.ManualQuality, tc.wantManual)
		}
	}

	// Switch transport to Direct Fast (UDP) and back to Standard (WebRTC).
	v.messages = nil
	v.click("极速直连 (UDP)")
	v.Frame()
	if v.remote.prefs.ScreenTransport != screenTransportUDPFEC {
		t.Fatalf("expected ScreenTransport=udp_fec, got %q", v.remote.prefs.ScreenTransport)
	}
	if msg := v.last(); msg.Type != "screen" || msg.Action != "start" || msg.Transport != screenTransportUDPFEC {
		t.Fatalf("expected screen start with transport=udp_fec, got %+v", msg)
	}

	v.messages = nil
	v.click("标准模式 (WebRTC)")
	v.Frame()
	if v.remote.prefs.ScreenTransport != screenTransportWebRTC {
		t.Fatalf("expected ScreenTransport=webrtc, got %q", v.remote.prefs.ScreenTransport)
	}

	// Debug mode includes the Live Video Metrics toggle inside the menu.
	v.click("实时技术指标")
	v.Frame()
	if !v.remote.metricsHUDOpen() {
		t.Fatal("expected 实时技术指标 row to open metrics HUD")
	}
	v.bounds("画面技术指标")

	// Clicking backdrop closes menu cleanly while keeping HUD open.
	v.click("关闭画质菜单")
	v.Frame()
	if v.remote.qualityMenuOpen() {
		t.Fatal("expected quality menu closed after clicking backdrop")
	}
	if _, ok := v.Find("画质与传输"); ok {
		t.Fatal("quality menu should not remain rendered after closing")
	}
	v.bounds("画面技术指标")
}

func TestScreenMetricsHUDRenderingColorCodingAndIndependentRefresh(t *testing.T) {
	origMode, origChannel, origMobCh := buildinfo.BuildMode, buildinfo.Channel, mobileChannel
	t.Cleanup(func() {
		buildinfo.BuildMode, buildinfo.Channel, mobileChannel = origMode, origChannel, origMobCh
	})
	buildinfo.BuildMode = "debug"
	buildinfo.Channel = "stable"
	mobileChannel = "stable"

	// Verify RTT & render latency color thresholds.
	if metricsRTTColor(8) != s.Hex("#34D399") || metricsRTTColor(35) != s.Hex("#FBBF24") || metricsRTTColor(88) != s.Hex("#F87171") {
		t.Fatalf("unexpected RTT color thresholds")
	}
	if metricsRenderColor(4.5) != s.Hex("#34D399") || metricsRenderColor(18.0) != s.Hex("#FBBF24") || metricsRenderColor(31.0) != s.Hex("#F87171") {
		t.Fatalf("unexpected render latency color thresholds")
	}

	v := render(t, nil)
	v.Resize(402, 874)
	v.Frame()
	v.message(availableScreen)
	v.message(`{"type":"screen-state","available":true,"permission":true,"active":true,"width":2560,"height":1600,"fps":60,"tier":4,"codec":"hevc","zoom":1,"follow":false,"transport":"udp_fec"}`)
	v.Frame()

	// Wire a real screenFeed with telemetry (no metricsOverride) and observer callback.
	f := newScreenFeed()
	f.caps.HEVCMain10 = true
	f.udpActive.Store(true)
	f.telemetry.markStart(time.Now().Add(-85 * time.Millisecond))
	f.telemetry.recordFirstFrame(time.Now())
	f.telemetry.recordDecodeDuration(1500 * time.Microsecond)
	f.telemetry.recordPresentDuration(800 * time.Microsecond)
	f.dropped.Add(2)
	f.telemetry.publish(screenLiveMetrics{
		RTTMs:          4,
		RenderFPS:      60,
		TargetFPS:      60,
		RxBitrateMbps:  14.2,
		Width:          2560,
		Height:         1600,
		Tier:           4,
		Codec:          "hevc",
		Transport:      screenTransportUDPFEC,
		UDPActive:      true,
		ZeroCopyActive: true,
		Dropped:        2,
	})
	v.remote.desktop.feed = f

	var posted int
	v.remote.attachScreenMetricsObserver(f, func(fn func()) {
		posted++
		fn()
	})

	// When both HUD and quality menu are closed, onMetrics must do zero work.
	f.telemetry.publish(screenLiveMetrics{
		RTTMs:          4,
		RenderFPS:      60,
		TargetFPS:      60,
		RxBitrateMbps:  14.2,
		Width:          2560,
		Height:         1600,
		Tier:           4,
		Codec:          "hevc",
		Transport:      screenTransportUDPFEC,
		UDPActive:      true,
		ZeroCopyActive: true,
	})
	if posted != 0 {
		t.Fatalf("expected zero observer posts when HUD and menu are closed, got %d", posted)
	}

	// Verify readScreenMetricsForHUD exposes all real currentScreenLiveMetrics() fields.
	got := v.remote.readScreenMetricsForHUD()
	if got.RTTMs != 4 || got.RTTPeakMs < 4 || got.RenderMs <= 2.0 || got.RenderFPS != 60 || got.TargetFPS != 60 ||
		got.RxBitrateMbps != 14.2 || got.TotalDropped != 2 || !got.UDPActive || !got.ZeroCopyActive ||
		got.FirstFrameMs <= 0 || got.Width != 2560 || got.Height != 1600 || got.Tier != 4 ||
		got.Codec != "hevc" || got.Transport != screenTransportUDPFEC {
		t.Fatalf("readScreenMetricsForHUD did not forward full live metrics: %+v", got)
	}

	// Toggle HUD open via 指标 button.
	v.click("指标")
	v.Frame()
	hudRect := v.bounds("画面技术指标")
	if hudRect.W < 200 || hudRect.W > 224 {
		t.Fatalf("expected compact ~216pt metrics HUD width, got %+v", hudRect)
	}
	for _, want := range []string{
		"4 ms",
		"2.3 ms · 60/60 fps",
		"2560×1600 · T4 · HEVC 10bit",
		"14.2 Mbps · 丢帧 0 (累计 2)",
		"极速直连 UDP · Metal 零拷贝",
	} {
		if !v.HasText(want) {
			t.Fatalf("metrics HUD missing %q in %v", want, v.Texts())
		}
	}

	// No redundant independent ctx.After ticker: advancing time without onMetrics leaves metricsTick unchanged.
	stUI := screenQualityUIFor(v.remote)
	tickBefore := stUI.metricsTick.Peek()
	v.Advance(2100 * time.Millisecond)
	if stUI.metricsTick.Peek() != tickBefore {
		t.Fatalf("unexpected redundant HUD ticker bump: before=%d after=%d", tickBefore, stUI.metricsTick.Peek())
	}

	// screenFeed onMetrics updates HUD signal WITHOUT calling a.refresh().
	revBefore := v.remote.revision.Peek()
	f.telemetry.publish(screenLiveMetrics{
		RTTMs:          28,
		RenderFPS:      55,
		TargetFPS:      60,
		RxBitrateMbps:  11.8,
		Width:          2560,
		Height:         1600,
		Tier:           4,
		Codec:          "hevc",
		Transport:      screenTransportUDPFEC,
		UDPActive:      true,
		ZeroCopyActive: true,
		StaticScreen:   true,
	})
	v.Frame()
	if posted != 1 {
		t.Fatalf("expected observer post when HUD is open, got %d", posted)
	}
	if v.remote.revision.Peek() != revBefore {
		t.Fatalf("metrics HUD refresh must not bump a.revision: before=%d after=%d", revBefore, v.remote.revision.Peek())
	}
	if !v.HasText("28 ms") {
		t.Fatalf("expected onMetrics callback to update RTT to 28 ms, got %v", v.Texts())
	}
	if !v.HasText("2.3 ms · 静止保活") {
		t.Fatalf("expected StaticScreen from live metrics in HUD, got %v", v.Texts())
	}
	if !v.HasText("11.8 Mbps · 丢帧 0 (累计 2)") {
		t.Fatalf("expected updated live bitrate in HUD, got %v", v.Texts())
	}
	if gotAfter := v.remote.readScreenMetricsForHUD(); gotAfter.RTTPeakMs < 28 || !gotAfter.StaticScreen {
		t.Fatalf("expected RTTPeakMs>=28 and StaticScreen=true, got %+v", gotAfter)
	}

	// Clicking [×] closes the metrics HUD cleanly.
	v.click("关闭技术指标")
	v.Frame()
	if v.remote.metricsHUDOpen() {
		t.Fatal("expected metrics HUD closed after clicking [×]")
	}
	if _, ok := v.Find("画面技术指标"); ok {
		t.Fatal("metrics HUD should not be rendered after closing")
	}

	// When quality menu is open (even with HUD closed), onMetrics triggers a lightweight update without a.refresh().
	v.click("画质")
	v.Frame()
	revBefore = v.remote.revision.Peek()
	f.telemetry.publish(screenLiveMetrics{RTTMs: 12, Width: 2560, Height: 1600, TargetFPS: 60})
	v.Frame()
	if posted != 2 {
		t.Fatalf("expected observer post when quality menu is open, got %d", posted)
	}
	if v.remote.revision.Peek() != revBefore {
		t.Fatalf("quality menu metrics update must not bump a.revision: before=%d after=%d", revBefore, v.remote.revision.Peek())
	}
	v.click("关闭画质菜单")
	v.Frame()
}

func TestReleaseStableDiagnosticsGatingAndFiveTapVersionUnlock(t *testing.T) {
	origMode, origChannel, origMobCh := buildinfo.BuildMode, buildinfo.Channel, mobileChannel
	t.Cleanup(func() {
		buildinfo.BuildMode, buildinfo.Channel, mobileChannel = origMode, origChannel, origMobCh
	})
	t.Setenv("MYPELESS_DEBUG_METRICS", "")
	t.Setenv("MYPELESS_SCREEN_DEBUG", "")
	buildinfo.BuildMode = "release"
	buildinfo.Channel = "stable"
	mobileChannel = "stable"

	v := render(t, nil)
	v.Resize(402, 1600)
	v.Frame()
	v.message(availableScreen)
	v.message(`{"type":"screen-state","available":true,"permission":true,"active":true,"width":1920,"height":1200,"fps":60,"tier":3,"codec":"hevc","zoom":2.2,"follow":true}`)
	v.Frame()

	// 1. Release Stable default: 指标 hidden, menu has no 实时技术指标 row, Settings hides diagnostics card.
	if v.remote.screenDiagnosticsAllowed() {
		t.Fatal("Release Stable must disable screenDiagnosticsAllowed by default")
	}
	if _, ok := v.Find("指标"); ok {
		t.Fatal("Release Stable must hide 指标 button")
	}
	v.click("画质")
	v.Frame()
	if _, ok := v.Find("实时技术指标"); ok {
		t.Fatal("Release Stable quality menu must hide 实时技术指标 row")
	}
	v.click("关闭画质菜单")
	v.click("返回触控板")
	v.click("设置")
	v.Frame()
	if v.HasText("字幕性能观测") || v.HasText("画面技术指标") {
		t.Fatalf("Release Stable settings must hide diagnostics switches: %v", v.Texts())
	}

	// 2. Tap version label 4 times -> still locked; 5th tap unlocks DebugModeUnlocked!
	versionLabel := "Mypeless Mobile v" + currentMobileVersion()
	for range 4 {
		v.click(versionLabel)
		v.Frame()
		if v.remote.prefs.DebugModeUnlocked {
			t.Fatal("must not unlock before 5 taps")
		}
	}
	v.click(versionLabel)
	v.Frame()
	if !v.remote.prefs.DebugModeUnlocked || !v.remote.screenDiagnosticsAllowed() {
		t.Fatalf("5 taps on version must unlock DebugModeUnlocked: pref=%v allowed=%v", v.remote.prefs.DebugModeUnlocked, v.remote.screenDiagnosticsAllowed())
	}
	if v.remote.status != "已开启开发者调试选项" {
		t.Fatalf("expected unlock feedback toast/status, got %q", v.remote.status)
	}
	if !v.HasText("字幕性能观测") || !v.HasText("画面技术指标") {
		t.Fatalf("unlocked Release settings must show diagnostics toggles: %v", v.Texts())
	}

	// Verify DebugModeUnlocked persists through JSON serialization.
	raw, err := json.Marshal(v.remote.prefs)
	if err != nil {
		t.Fatal(err)
	}
	if decoded := decodePreferences(raw); !decoded.DebugModeUnlocked {
		t.Fatalf("DebugModeUnlocked failed JSON round-trip: %s", string(raw))
	}

	// Return to Desktop Mode: 指标 button & menu row are now visible!
	v.click("返回")
	v.click("进入桌面模式")
	v.Frame()
	v.bounds("指标")
	v.click("指标")
	v.Frame()
	v.bounds("画面技术指标")

	// 3. Env var override also unlocks diagnostics independently.
	v.remote.prefs.DebugModeUnlocked = false
	v.remote.setMetricsHUDOpen(false)
	if v.remote.screenDiagnosticsAllowed() {
		t.Fatal("expected locked after clearing DebugModeUnlocked")
	}
	t.Setenv("MYPELESS_DEBUG_METRICS", "1")
	if !v.remote.screenDiagnosticsAllowed() {
		t.Fatal("expected MYPELESS_DEBUG_METRICS=1 to allow diagnostics")
	}
}

func TestDesktopNaming2BSymmetryChineseAndEnglish(t *testing.T) {
	for _, tc := range []struct {
		locale      string
		openLabel   string
		shortText   string
		backLabel   string
		sectionText string
		qualText    string
		transText   string
		mirrorText  string
		vpadText    string
	}{
		{
			locale:      "zh-Hans",
			openLabel:   "进入桌面模式",
			shortText:   "桌面",
			backLabel:   "返回触控板",
			sectionText: "桌面与画质",
			qualText:    "桌面画质 · 自动",
			transText:   "桌面传输 · 标准模式",
			mirrorText:  "桌面左手模式 · 关",
			vpadText:    "桌面虚拟触控板 · 开",
		},
		{
			locale:      "en-US",
			openLabel:   "Open Desktop Mode",
			shortText:   "Desktop",
			backLabel:   "Back to Trackpad",
			sectionText: "Desktop & Quality",
			qualText:    "Desktop Quality · Auto",
			transText:   "Desktop Transport · Standard",
			mirrorText:  "Left-handed Desktop Controls · Off",
			vpadText:    "On-Screen Virtual Trackpad · 开",
		},
	} {
		t.Run(tc.locale, func(t *testing.T) {
			v := render(t, nil)
			v.SetLocale(tc.locale)
			v.Resize(402, 1600)
			v.Frame()
			v.message(availableScreen)
			v.Frame()

			// Desktop Mode back button uses symmetric "返回触控板" / "Back to Trackpad".
			v.bounds(tc.backLabel)
			v.click(tc.backLabel)
			v.Frame()

			// Trackpad home top bar uses symmetric "桌面" / "Desktop" with accessible label.
			v.bounds(tc.openLabel)
			if !v.HasText(tc.shortText) {
				t.Fatalf("locale %s missing top bar text %q in %v", tc.locale, tc.shortText, v.Texts())
			}

			// Settings shows all 2B localized names.
			v.click("设置")
			v.Frame()
			for _, want := range []string{tc.sectionText, tc.qualText, tc.transText, tc.mirrorText, tc.vpadText} {
				if !v.HasText(want) {
					t.Fatalf("locale %s settings missing %q in %v", tc.locale, want, v.Texts())
				}
			}
		})
	}
}
