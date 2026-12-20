package mobileapp

import (
	"slices"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func TestEdgeAnimation(t *testing.T) {
	view := render(t, nil)
	view.remote.receive(event{Type: "cluster-switch", Edge: "left"})
	view.Advance(130 * time.Millisecond)
	if !slices.Equal(view.feedback, []string{"light", "medium"}) || view.remote.edge != "left" {
		t.Fatal(view.feedback, view.remote.edge)
	}
	view.Advance(220 * time.Millisecond)
	if view.remote.edge != "" {
		t.Fatal("transition did not finish")
	}
}

type harness struct {
	*ui.Tester
	*recorder
	remote *app
	test   *testing.T
}

func render(test *testing.T, setup func(*app)) *harness {
	record := new(recorder)
	remote := newApp(record, record.send)
	remote.connected = true
	if setup != nil {
		setup(remote)
	}
	tester := ui.NewTester(remote.view, 390, 844)
	tester.SetInsets(48, 0, 32, 0)
	return &harness{tester, record, remote, test}
}

func (view *harness) click(title string) {
	view.test.Helper()
	if err := view.Click(title); err != nil {
		view.test.Fatal(err, view.Texts())
	}
	view.Frame()
}

func (view *harness) bounds(title string) ui.Rect {
	view.test.Helper()
	bounds, found := view.Find(title)
	if !found || bounds.Empty() {
		view.test.Fatal(title, bounds, view.Texts())
	}
	return bounds
}

func (view *harness) tap(pos ui.Point) { view.FingerDown(pos); view.FingerUp(pos); view.Frame() }

func TestPairingPage(t *testing.T) {
	link1 := "https://example.org/m#" + code
	link2 := "https://example.org/m#abcdef0123456789abcdef0123456789"
	view := render(t, func(remote *app) {
		remote.connected = false
		remote.recent = []string{link1, link2}
		remote.hostsMeta = map[string]recentHost{
			link1: {HostName: "elo.local", OS: "macos", ConnectedIP: "192.168.1.20"},
			link2: {HostName: "DESKTOP-WIN", OS: "windows", ConnectedIP: "192.168.1.35"},
		}
	})
	view.bounds("可用设备")
	if _, found := view.Find("房间码"); found {
		t.Fatal("manual entry should start collapsed")
	}
	view.bounds("elo.local")
	view.bounds("DESKTOP-WIN")
	if !view.HasText("macOS · 192.168.1.20") || !view.HasText("Windows · 192.168.1.35") {
		t.Fatal(view.Texts())
	}
	view.click("扫码配对")
	if !view.HasText("相机不可用") {
		t.Fatal(view.Texts())
	}
	view.click("手动输入配对链接")
	view.click("房间码")
	view.Type("abc")
	view.click("连接")
	if !view.HasText("32 位") || view.remote.link.Peek() != "abc" {
		t.Fatal(view.Texts())
	}
	// Host metadata is recorded automatically from host-info and survives removal cleanly.
	view.remote.room = pairing{origin: "https://example.org", code: code}
	view.remote.receive(event{Type: "host-info", HostName: "Studio Mac.local", HostOS: "darwin", ConnectedIP: "10.0.0.8"})
	if got := view.remote.hostsMeta[link1]; got.HostName != "Studio Mac.local" || got.OS != "macos" || got.ConnectedIP != "10.0.0.8" {
		t.Fatalf("unexpected remembered host meta: %+v", got)
	}
	view.remote.removeRecent(link2)
	if len(view.remote.recent) != 1 || view.remote.recent[0] != link1 {
		t.Fatalf("expected link2 removed, got %v", view.remote.recent)
	}
}

func TestTouchMovement(t *testing.T) {
	view := render(t, nil)
	center := view.bounds("触控板").Center()
	end := center
	end.X += 80
	view.FingerDown(center)
	view.Advance(30 * time.Millisecond)
	view.FingerMove(end)
	view.FingerUp(end)
	if view.last().Type != "m" || view.last().DX <= 0 {
		t.Fatal(view.messages)
	}
	count := len(view.messages)
	view.Advance(50 * time.Millisecond)
	if len(view.messages) <= count {
		t.Fatal("not gliding")
	}
	view.tap(center)
	count = len(view.messages)
	view.Advance(time.Second)
	if len(view.messages) != count {
		t.Fatal("failed to brake", view.messages)
	}
}

func TestTouchTapAndArrow(t *testing.T) {
	view := render(t, nil)
	view.click("设置")
	view.click("触控板边缘方向键 · 关")
	view.click("返回")
	area := view.bounds("触控板")
	center := area.Center()
	view.tap(center)
	view.Advance(320 * time.Millisecond)
	if view.last().Count != 1 {
		t.Fatal(view.messages)
	}
	center.X = area.X + area.W - padEdgeWidth - 16
	view.tap(center)
	if view.last().Key != "right" || !slices.Contains(view.feedback, "selection") {
		t.Fatal(view.messages, view.feedback)
	}
	view.click("方向键 · 开")
	view.tap(center)
	view.Advance(320 * time.Millisecond)
	if view.last().Type != "mouse-click" || !view.remote.prefs.EdgeArrowsEnabled {
		t.Fatal("quick pause must leave the saved setting enabled", view.messages)
	}
	view.click("方向键 · 暂停")
	view.tap(center)
	if view.last().Key != "right" {
		t.Fatal(view.messages)
	}
}

func TestTouchDrag(t *testing.T) {
	view := render(t, nil)
	pos := view.bounds("触控板").Center()
	view.tap(pos)
	view.FingerDown(pos)
	view.Advance(190 * time.Millisecond)
	if view.last().Type != "mouse-down" {
		t.Fatal(view.messages)
	}
	pos.Y += 50
	view.FingerMove(pos)
	view.FingerUp(pos)
	if view.last().Type != "mouse-up" || len(view.messages) != 3 {
		t.Fatal(view.messages)
	}
}

func TestTouchSwitchApps(t *testing.T) {
	view := render(t, func(remote *app) { remote.pad.apps = []application{{PID: 1, Name: "Finder"}, {PID: 2, Name: "Notes"}} })
	pos := view.bounds("触控板").Center()
	view.FingerDown(pos)
	view.Advance(500 * time.Millisecond)
	pos.X += 48
	view.FingerMove(pos)
	view.Frame()
	view.FingerUp(pos)
	if view.last().PID != 2 || view.last().Type != "activate-app" {
		t.Fatal(view.messages)
	}
}

func TestToolbars(t *testing.T) {
	view := render(t, nil)
	hold := func(label string) {
		pos := view.bounds(label).Center()
		view.FingerDown(pos)
		view.Advance(toolbarHoldDelay + 20*time.Millisecond)
		view.FingerUp(pos)
		view.Frame()
	}

	// Verify exact 5-key toolbar order: [ ⌨ ] [ ⇅ 导航 ] [ ⌫· ] [ Esc· ] [ ⌘Z· ]
	labels := []string{"展开键盘", "导航", "⌫", "Esc", "⌘Z"}
	rects := make([]ui.Rect, len(labels))
	for i, lbl := range labels {
		rects[i] = view.bounds(lbl)
		if rects[i].H != 34 {
			t.Fatalf("key %s height=%.1f want 34", lbl, rects[i].H)
		}
		if i > 0 {
			if rects[i].X <= rects[i-1].X+rects[i-1].W {
				t.Fatalf("key order invalid: %s (%+v) before %s (%+v)", labels[i-1], rects[i-1], lbl, rects[i])
			}
			if rects[i].Center().Y != rects[0].Center().Y {
				t.Fatalf("key %s misaligned vertically: %+v vs %+v", lbl, rects[i], rects[0])
			}
		}
	}
	// Enter moved down to the bottom bar beside the voice key.
	if enter := view.bounds("回车"); enter.Y <= rects[0].Y+rects[0].H {
		t.Fatalf("enter should sit in bottom deck below 5-key toolbar: enter=%+v toolbar=%+v", enter, rects[0])
	}

	// Tap 导航 opens and closes navigation subrow without shifting bottom deck.
	voiceBefore := view.bounds("轻点说话")
	view.click("导航")
	view.Advance(160 * time.Millisecond)
	if view.remote.tools != "导航" {
		t.Fatalf("expected 导航 subrow open, got %q", view.remote.tools)
	}
	if voiceAfter := view.bounds("轻点说话"); voiceAfter != voiceBefore {
		t.Fatalf("subrow shifted voice deck: before=%+v after=%+v", voiceBefore, voiceAfter)
	}
	for _, key := range []string{"←", "↑", "↓", "→", "Tab"} {
		view.bounds(key)
	}
	view.click("→")
	if view.last().Key != "right" {
		t.Fatalf("expected right key, got %+v", view.last())
	}
	view.click("导航")
	if view.remote.tools != "" || view.HasText("→") {
		t.Fatalf("导航 should toggle closed, tools=%q", view.remote.tools)
	}

	// Hold Esc opens 退出 subrow WITHOUT firing escape on release.
	countBefore := len(view.messages)
	hold("Esc")
	view.Advance(160 * time.Millisecond)
	if view.remote.tools != "退出" || len(view.messages) != countBefore {
		t.Fatalf("holding Esc must open 退出 without sending key: tools=%q msgs=%+v", view.remote.tools, view.messages)
	}
	view.click("⌃C")
	if view.last().Key != "c" || !slices.Equal(view.last().Modifiers, []string{"ctrl"}) {
		t.Fatalf("expected ctrl+c, got %+v", view.last())
	}
	view.click("桌面…")
	view.Advance(160 * time.Millisecond)
	view.click("⌃↑")
	if view.last().Key != "up" || !slices.Equal(view.last().Modifiers, []string{"ctrl"}) {
		t.Fatal(view.messages)
	}
	// Hold Esc while child 桌面 subrow is open closes it cleanly without sending escape.
	countBefore = len(view.messages)
	hold("Esc")
	if view.remote.tools != "" || len(view.messages) != countBefore {
		t.Fatalf("holding Esc again should close 桌面 without sending key: tools=%q msgs=%+v", view.remote.tools, view.messages)
	}
	hold("Esc")
	view.click("音量…")
	view.Advance(160 * time.Millisecond)
	view.click("🔊")
	if view.last().Action != "vol-up" || view.HasText("⌃↑") {
		t.Fatal(view.messages, view.Texts())
	}
	view.click("关闭")
	if view.HasText("🔊") || view.remote.tools != "" {
		t.Fatal("not collapsed")
	}

	// Hold ⌘Z opens 撤销 subrow WITHOUT firing cmd+z on release.
	countBefore = len(view.messages)
	hold("⌘Z")
	view.Advance(160 * time.Millisecond)
	if view.remote.tools != "撤销" || len(view.messages) != countBefore {
		t.Fatalf("holding ⌘Z must open 撤销 without sending key: tools=%q msgs=%+v", view.remote.tools, view.messages)
	}
	for _, key := range []string{"⇧⌘Z", "⌘C", "⌘V", "⌘A"} {
		view.bounds(key)
	}
	view.click("⇧⌘Z")
	if view.last().Key != "z" || !slices.Equal(view.last().Modifiers, []string{"shift", "cmd"}) {
		t.Fatalf("expected shift+cmd+z, got %+v", view.last())
	}
	view.click("关闭")

	// Quick tap ⌘Z sends cmd+z.
	view.click("⌘Z")
	if view.last().Key != "z" || !slices.Equal(view.last().Modifiers, []string{"cmd"}) {
		t.Fatalf("expected cmd+z on tap, got %+v", view.last())
	}

	// Hold 回车 opens 回车 subrow WITHOUT firing enter on release.
	countBefore = len(view.messages)
	hold("回车")
	view.Advance(160 * time.Millisecond)
	if view.remote.tools != "回车" || len(view.messages) != countBefore {
		t.Fatalf("holding 回车 must open 回车 subrow without sending enter: tools=%q msgs=%+v", view.remote.tools, view.messages)
	}
	for _, key := range []string{"⇧↵", "⌘↵", "Tab"} {
		view.bounds(key)
	}
	view.click("⌘↵")
	if view.last().Key != "enter" || !slices.Equal(view.last().Modifiers, []string{"cmd"}) {
		t.Fatalf("expected cmd+enter, got %+v", view.last())
	}
	view.click("关闭")

	// Quick tap 回车 sends enter.
	view.click("回车")
	if view.last().Key != "enter" || len(view.last().Modifiers) != 0 {
		t.Fatalf("expected enter on tap, got %+v", view.last())
	}

	view.click("展开键盘")
	view.click("文字")
	view.Type("hello")
	view.click("发送")
	if view.last().Text != "hello" {
		t.Fatal(view.messages)
	}
}

func TestVoiceAndEnter(t *testing.T) {
	view := render(t, nil)
	enter, voice, kbd, bk := view.bounds("回车"), view.bounds("轻点说话"), view.bounds("展开键盘"), view.bounds("⌫")
	// Bottom voice card: ~73% wide big voice key + ~27% wide big Enter key, both full 74dp height.
	innerW := voice.W + 8 + enter.W
	voiceRatio := voice.W / (voice.W + enter.W)
	enterRatio := enter.W / (voice.W + enter.W)
	if voice.H != 74 || enter.H != 74 || voice.Y != enter.Y || innerW < 340 {
		t.Fatalf("unexpected voice/enter geometry: voice=%+v enter=%+v innerW=%.1f", voice, enter, innerW)
	}
	if voiceRatio < 0.72 || voiceRatio > 0.74 || enterRatio < 0.26 || enterRatio > 0.28 {
		t.Fatalf("voice/enter width ratios out of spec: voice=%.3f enter=%.3f", voiceRatio, enterRatio)
	}
	if enter.X <= voice.X+voice.W || kbd.Center().Y != bk.Center().Y || kbd.Y+kbd.H > voice.Y {
		t.Fatalf("enter should sit right of voice below 5-key toolbar: enter=%+v voice=%+v kbd=%+v bk=%+v", enter, voice, kbd, bk)
	}
	view.click("轻点说话")
	if view.last().Action != "start" {
		t.Fatal(view.messages)
	}
	view.Advance(220 * time.Millisecond)
	cancel := view.bounds("取消听写")
	stop := view.bounds("停止听写")
	if cancel.X+cancel.W >= stop.X || cancel.W < 43.5 || cancel.H < 43.5 || cancel.W > 44.5 || cancel.H > 44.5 {
		t.Fatalf("recording state should show left cancel button next to green voice button: cancel=%+v stop=%+v", cancel, stop)
	}
	if _, found := view.Find("回车"); found {
		t.Fatal("big Enter button must be hidden during recording to prevent accidental press")
	}
	if view.HasText("⚡立即上屏") || view.HasText("立即上屏") {
		t.Fatal("recording should not offer quick commit")
	}
	view.click("停止听写")
	if view.last().Action != "stop" {
		t.Fatal(view.messages)
	}
	view.message(`{"type":"caption","phase":"idle"}`)
	view.click("回车")
	if view.last().Key != "enter" || !slices.Equal(view.feedback, []string{"light", "success", "light"}) {
		t.Fatal(view.recorder)
	}
}

func TestClusterControls(t *testing.T) {
	padHWithoutCluster := render(t, nil).bounds("触控板").H
	view := render(t, func(remote *app) {
		remote.receive(event{Type: "cluster-state", Enabled: true, ActiveHostID: "a", Hosts: []host{{ID: "a", Name: "Mac", Online: true}, {ID: "b", Name: "PC", Online: true}}})
	})
	if padH := view.bounds("触控板").H; padH != padHWithoutCluster {
		t.Fatalf("cluster hostBar must be removed to reclaim trackpad height: got=%.1f want=%.1f", padH, padHWithoutCluster)
	}
	view.click("已连接")
	view.click("PC")
	if view.last().HostID != "b" || view.last().Reason != "manual" || view.remote.hostMenuOpen {
		t.Fatal(view.messages, view.remote.hostMenuOpen)
	}
	view.click("已连接")
	view.click("体感指向 · 关")
	view.remote.motion.yaw = 45
	view.click("一键校准")
	if !view.remote.motion.enabled || view.remote.motion.yaw != 0 {
		t.Fatal(view.remote.motion)
	}
	view.click("体感指向 · 开")
	if view.remote.motion.enabled {
		t.Fatal("not locked")
	}
}

func TestThemeAndSettings(t *testing.T) {
	view := render(t, nil)
	before := view.Image().At(15, 200)
	view.click("深色")
	if !view.remote.dark || view.Image().At(15, 200) == before {
		t.Fatal("no theme change")
	}
	view.click("浅色")
	view.click("设置")
	view.click("断开连接")
	view.bounds("扫码配对")
}

func TestUpdateBanners(t *testing.T) {
	view := render(t, func(remote *app) {
		remote.versions = requirements{LatestMobileVersion: "2.0.0", MinHostProtocol: "3"}
		remote.info = event{ProtocolVersion: "2"}
	})
	if !view.HasText("手机端有新版本") || !view.HasText("电脑端 Mypeless 版本过旧，请更新电脑端 App") {
		t.Fatal(view.Texts())
	}
	view.remote.versions.MinMobileVersion = "1.0.0"
	view.remote.info.UpdateReadyVersion = "3.0.0"
	view.remote.refresh()
	view.Frame()
	if !view.HasText("手机端版本过旧") || !view.HasText("电脑端新版本已下载完成，请重启更新") || view.HasText("电脑端 Mypeless 版本过旧") {
		t.Fatal(view.Texts())
	}
}

func TestMicRefreshKeepsHeldKeys(t *testing.T) {
	view := render(t, nil)
	for _, label := range []string{"Esc", "静音"} {
		pos := view.bounds(label).Center()
		view.FingerDown(pos)
		view.remote.micLive = !view.remote.micLive
		view.remote.refresh()
		view.Frame()
		view.FingerUp(pos)
		view.Frame()
		if label == "Esc" && view.last().Key != "escape" {
			t.Fatal("mic refresh interrupted Escape")
		}
		if label == "静音" && !view.remote.muted {
			t.Fatal("mic refresh interrupted mute")
		}
	}
}

func TestCaptionBlinkKeepsSkipPolishPressed(t *testing.T) {
	view := render(t, nil)
	view.message(`{"type":"caption","phase":"polishing","partialText":"你好","canSkipPolish":true}`)
	pos := view.bounds("跳过润色").Center()
	view.FingerDown(pos)
	view.Advance(captionCursorBlink + time.Millisecond)
	view.FingerUp(pos)
	view.Frame()
	if view.last().Action != "skip-polish" {
		t.Fatal("caption animation interrupted skip polish")
	}
}
