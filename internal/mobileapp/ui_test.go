package mobileapp

import (
	"crypto/ed25519"
	"encoding/binary"
	"image"
	"image/png"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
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
	view.Advance(370 * time.Millisecond)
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
	view.Advance(370 * time.Millisecond)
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
	if st, ok := view.remote.padAppSwitcherHUDState(); !ok || st.systemMode || len(st.apps) != 2 {
		t.Fatalf("expected local 3-slot fallback HUD state, got ok=%v st=%+v", ok, st)
	}
	pos.X += 48
	view.FingerMove(pos)
	view.Frame()
	view.FingerUp(pos)
	if view.last().PID != 2 || view.last().Type != "activate-app" {
		t.Fatal(view.messages)
	}
}

func TestTouchSystemAppSwitcherHUDAndUpwardCancel(t *testing.T) {
	// 1. System mode with populated pad.apps shows 3-slot MRU app titles starting
	//    at the 2nd MRU app (matching macOS Cmd+Tab), tracks step direction/offset,
	//    smoothly gradients to rose-red on upward slide, and immediately cancels at
	//    >= 56px without committing on release.
	view := render(t, func(remote *app) {
		remote.prefs.Theme = "dark"
		remote.pad.apps = []application{
			{PID: 1, Name: "Finder", Active: true},
			{PID: 2, Name: "Safari"},
			{PID: 3, Name: "Terminal"},
		}
		remote.pad.ensureSwitcher().keepaliveInterval = 5 * time.Second
		remote.pad.ensureSwitcher().coalesceWindow = 0
	})
	view.Advance(voiceGuideFirstDuration + 50*time.Millisecond)
	view.remote.receive(event{Type: "remote-state", Enabled: true, Accessibility: true, AppSwitcher: true})
	view.Frame()

	padRect := view.bounds("触控板")
	start := padRect.Center()
	// Sample pixel on the trackpad perimeter border (drawn by drawSystemAppSwitcherTitleHUD).
	borderSample := func() (r, g, b uint8) {
		px := view.Image().RGBAAt(int(padRect.X+padRect.W/2), int(padRect.Y+1))
		return px.R, px.G, px.B
	}

	view.FingerDown(start)
	view.Advance(appSwitchHoldDelay + 20*time.Millisecond)
	if !view.remote.SystemSwitcherActive() {
		t.Fatal("expected SystemSwitcherActive after 360ms hold")
	}
	st, ok := view.remote.padAppSwitcherHUDState()
	if !ok || !st.systemMode || len(st.apps) != 3 || st.index != 1 || st.steps != 0 || st.direction != 0 || st.cancelActive {
		t.Fatalf("system HUD must expose MRU apps starting at index 1 (Safari): ok=%v st=%+v", ok, st)
	}
	if last := view.last(); last.Type != "app-switch" || last.Action != "begin" || last.ID != 1 || last.Seq != 1 {
		t.Fatalf("expected app-switch begin, got %+v", last)
	}
	blueR, _, blueB := borderSample()
	if blueB <= blueR {
		t.Fatalf("expected brand-blue HUD perimeter border in active state, got R=%d B=%d", blueR, blueB)
	}

	// Step right (+1 -> Terminal idx=2), then left (-2 -> Finder idx=0).
	pos := ui.Point{X: start.X + float32(appSwitchStepPx), Y: start.Y}
	view.FingerMove(pos)
	view.Frame()
	if view.remote.SwitchDirection() != 1 || view.remote.SwitchSteps() != 1 {
		t.Fatalf("expected right step (+1), got dir=%d steps=%d", view.remote.SwitchDirection(), view.remote.SwitchSteps())
	}
	st, ok = view.remote.padAppSwitcherHUDState()
	if !ok || !st.systemMode || st.direction != 1 || st.steps != 1 || len(st.apps) != 3 || st.index != 2 {
		t.Fatalf("unexpected HUD state after right step: ok=%v st=%+v", ok, st)
	}

	pos.X -= float32(appSwitchStepPx * 2)
	view.FingerMove(pos)
	view.Frame()
	if view.remote.SwitchDirection() != -1 || view.remote.SwitchSteps() != -1 {
		t.Fatalf("expected left step (-1), got dir=%d steps=%d", view.remote.SwitchDirection(), view.remote.SwitchSteps())
	}
	st, ok = view.remote.padAppSwitcherHUDState()
	if !ok || !st.systemMode || st.index != 0 {
		t.Fatalf("expected wrapped index=0 (Finder) after -2 step, got ok=%v st=%+v", ok, st)
	}

	// Slide halfway up (~28px): smooth rose-red gradient before cancel threshold.
	pos.Y = start.Y - float32(appSwitchCancelUpPx/2)
	view.FingerMove(pos)
	view.Frame()
	if view.remote.SwitchCancelActive() || view.remote.SwitchCancelProgress() < 0.45 || view.remote.SwitchCancelProgress() > 0.55 {
		t.Fatalf("expected halfway cancel progress, active=%v progress=%v", view.remote.SwitchCancelActive(), view.remote.SwitchCancelProgress())
	}
	midR, _, _ := borderSample()
	if midR <= blueR {
		t.Fatalf("expected smooth upward gradient toward rose-red: midR=%d blueR=%d", midR, blueR)
	}

	// Slide past >= 56px: immediate wire cancel + full rose-red HUD kept visible until release.
	pos.Y = start.Y - float32(appSwitchCancelUpPx+4)
	view.FingerMove(pos)
	view.Frame()
	if !view.remote.SwitchCancelActive() || view.remote.SystemSwitcherActive() || view.remote.SwitchCancelProgress() != 1 {
		t.Fatalf("expected cancel active after 56px up slide: cancel=%v sys=%v progress=%v",
			view.remote.SwitchCancelActive(), view.remote.SystemSwitcherActive(), view.remote.SwitchCancelProgress())
	}
	st, ok = view.remote.padAppSwitcherHUDState()
	if !ok || !st.systemMode || !st.cancelActive || st.cancelProgress != 1 || len(st.apps) != 3 {
		t.Fatalf("expected system rose-red cancel HUD while finger remains down: ok=%v st=%+v", ok, st)
	}
	cancelR, _, cancelB := borderSample()
	if cancelR <= cancelB || cancelR <= midR {
		t.Fatalf("expected full rose-red border in cancel state, got R=%d B=%d (midR=%d)", cancelR, cancelB, midR)
	}
	if last := view.last(); last.Type != "app-switch" || last.Action != "cancel" {
		t.Fatalf("expected immediate wire cancel, got %+v", last)
	}
	msgsAtCancel := len(view.snapshot())

	view.FingerUp(pos)
	view.Frame()
	if _, ok := view.remote.padAppSwitcherHUDState(); ok || view.remote.SwitchCancelActive() {
		t.Fatal("expected HUD cleared on FingerUp after upward cancel")
	}
	if len(view.snapshot()) != msgsAtCancel {
		t.Fatalf("expected no commit or activate-app after upward cancel, got %+v", view.snapshot())
	}

	// 2. System mode with EMPTY pad.apps falls back to 5-dot rail and commits cleanly.
	view.remote.pad.apps = nil
	before := len(view.snapshot())
	view.FingerDown(start)
	view.Advance(appSwitchHoldDelay + 20*time.Millisecond)
	if !view.remote.SystemSwitcherActive() {
		t.Fatal("system switcher must activate even when pad.apps is empty")
	}
	if st, ok := view.remote.padAppSwitcherHUDState(); !ok || !st.systemMode || len(st.apps) != 0 {
		t.Fatalf("expected 5-dot fallback HUD when pad.apps is empty: ok=%v st=%+v", ok, st)
	}
	stepPos := ui.Point{X: start.X + float32(appSwitchStepPx), Y: start.Y}
	view.FingerMove(stepPos)
	view.Frame()
	view.FingerUp(stepPos)
	view.Frame()
	got := view.snapshot()[before:]
	if len(got) != 3 ||
		got[0].Action != "begin" ||
		got[1].Action != "step" || got[1].Delta != 1 ||
		got[2].Action != "commit" {
		t.Fatalf("expected begin -> step(+1) -> commit, got %+v", got)
	}

	// 3. Remote app-switch-state ended mid-hold clears SystemSwitcherActive and HUD.
	view.FingerDown(start)
	view.Advance(appSwitchHoldDelay + 20*time.Millisecond)
	if !view.remote.SystemSwitcherActive() {
		t.Fatal("expected active system switcher before remote ended")
	}
	activeID := view.last().ID
	view.remote.receive(event{Type: "app-switch-state", SwitchID: activeID, SwitchState: "ended", Reason: "timeout"})
	view.Frame()
	if view.remote.SystemSwitcherActive() {
		t.Fatal("expected SystemSwitcherActive false after remote ended")
	}
	if _, ok := view.remote.padAppSwitcherHUDState(); ok {
		t.Fatal("expected HUD dismissed after remote ended")
	}
	view.FingerUp(start)
	view.Frame()

	// 4. Remote app-switch-state error(busy) shows status hint, resets pad, and does not block next hold.
	view.remote.status = ""
	view.FingerDown(start)
	view.Advance(appSwitchHoldDelay + 20*time.Millisecond)
	busyID := view.last().ID
	view.remote.receive(event{Type: "app-switch-state", SwitchID: busyID, SwitchState: "error", Reason: "busy"})
	view.Frame()
	if view.remote.SystemSwitcherActive() || view.remote.status == "" {
		t.Fatalf("expected error(busy) to clear active switcher and set status hint: active=%v status=%q", view.remote.SystemSwitcherActive(), view.remote.status)
	}
	view.FingerUp(start)
	view.Frame()
	view.FingerDown(start)
	view.Advance(appSwitchHoldDelay + 20*time.Millisecond)
	if !view.remote.SystemSwitcherActive() {
		t.Fatal("expected next long-press to work cleanly after error(busy)")
	}
	view.FingerUp(start)
	view.Frame()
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

	// Verify exact 5-key toolbar order: [ ⌨ ] [ ✛ 导航 ] [ ⌫· ] [ Esc· ] [ ⌘ ]
	labels := []string{"展开键盘", "导航", "⌫", "Esc", "⌘"}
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

	// Tap 导航 opens 2-row inverted-T physical dpad without shifting bottom deck or showing a close button.
	voiceBefore := view.bounds("轻点说话")
	view.click("导航")
	view.Advance(160 * time.Millisecond)
	if view.remote.tools != "导航" {
		t.Fatalf("expected 导航 subrow open, got %q", view.remote.tools)
	}
	if voiceAfter := view.bounds("轻点说话"); voiceAfter != voiceBefore {
		t.Fatalf("subrow shifted voice deck: before=%+v after=%+v", voiceBefore, voiceAfter)
	}
	if _, found := view.Find("关闭"); found {
		t.Fatal("inverted-T 导航 pad must not render a redundant close button")
	}
	tabRect := view.bounds("Tab")
	upRect := view.bounds("↑")
	leftRect := view.bounds("←")
	downRect := view.bounds("↓")
	rightRect := view.bounds("→")
	if upRect.Y+upRect.H > downRect.Y {
		t.Fatalf("expected ↑ strictly above ↓: up=%+v down=%+v", upRect, downRect)
	}
	if dx := upRect.Center().X - downRect.Center().X; dx < -1 || dx > 1 {
		t.Fatalf("expected ↑ horizontally centered over ↓: up=%+v down=%+v", upRect, downRect)
	}
	if !(leftRect.X+leftRect.W < downRect.X && downRect.X+downRect.W < rightRect.X) {
		t.Fatalf("expected bottom row order ← ↓ →: left=%+v down=%+v right=%+v", leftRect, downRect, rightRect)
	}
	if leftRect.Center().Y != downRect.Center().Y || downRect.Center().Y != rightRect.Center().Y {
		t.Fatalf("expected bottom row aligned horizontally: left=%+v down=%+v right=%+v", leftRect, downRect, rightRect)
	}
	if tabRect.X >= upRect.X || tabRect.Y+tabRect.H > downRect.Y {
		t.Fatalf("expected compact Tab on top-left beside ↑: tab=%+v up=%+v down=%+v", tabRect, upRect, downRect)
	}
	view.click("→")
	if view.last().Key != "right" {
		t.Fatalf("expected right key, got %+v", view.last())
	}
	view.click("Tab")
	if view.last().Key != "tab" {
		t.Fatalf("expected tab key, got %+v", view.last())
	}
	// Long-press arrow key continuously repeats like a physical keyboard and stops on release.
	view.messages = nil
	upCenter := upRect.Center()
	view.FingerDown(upCenter)
	view.Advance(keyRepeatDelay + 3*keyRepeatStage1)
	view.FingerUp(upCenter)
	upCount := 0
	for _, m := range view.messages {
		if m.Type == "key" && m.Key == "up" {
			upCount++
		}
	}
	if upCount < 3 {
		t.Fatalf("expected holding ↑ to repeat >=3 times, got %d (%+v)", upCount, view.messages)
	}
	countAfterRelease := len(view.messages)
	view.Advance(300 * time.Millisecond)
	if len(view.messages) != countAfterRelease {
		t.Fatalf("arrow repeat leaked after release: %+v", view.messages[countAfterRelease:])
	}
	// Re-tap 导航 toolbar icon closes immediately.
	view.click("导航")
	if view.remote.tools != "" || view.HasText("→") {
		t.Fatalf("导航 should toggle closed, tools=%q", view.remote.tools)
	}
	// Tap blank trackpad area also closes 导航 pad.
	view.click("导航")
	view.Advance(160 * time.Millisecond)
	if view.remote.tools != "导航" {
		t.Fatalf("expected 导航 reopened, got %q", view.remote.tools)
	}
	padTop := view.bounds("触控板")
	tapPos := ui.Point{X: padTop.Center().X, Y: padTop.Y + 24}
	view.FingerDown(tapPos)
	view.FingerUp(tapPos)
	view.Advance(370 * time.Millisecond)
	if view.remote.tools != "" {
		t.Fatalf("tapping trackpad blank area should close 导航, got tools=%q", view.remote.tools)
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

	// Single tap ⌘ cleanly arms desktop Command WITHOUT opening 命令 subrow, showing top capsule immediately.
	view.messages = nil
	view.click("⌘")
	view.Advance(160 * time.Millisecond)
	if view.remote.modifierState("cmd") != "once" || view.remote.tools != "" {
		t.Fatalf("tapping ⌘ must arm cmd=once without opening 命令 subrow: state=%q tools=%q", view.remote.modifierState("cmd"), view.remote.tools)
	}
	if last := view.last(); last.Type != "modifiers" || !slices.Equal(last.Modifiers, []string{"cmd"}) || last.Mode != "once" {
		t.Fatalf("expected modifiers [cmd] once, got %+v", view.messages)
	}
	view.bounds("⌘ 已按下 · 点此松开")
	view.click("⌘ 已按下 · 点此松开")
	if view.remote.modifierState("cmd") != "" {
		t.Fatalf("clicking capsule should release cmd, got %q", view.remote.modifierState("cmd"))
	}

	// Double-tap ⌘ within 400ms locks ⌘· without opening 命令 subrow.
	view.messages = nil
	view.click("⌘")
	view.Advance(120 * time.Millisecond)
	view.click("⌘")
	view.Advance(160 * time.Millisecond)
	if view.remote.modifierState("cmd") != "locked" || view.remote.tools != "" || !view.HasText("⌘·") {
		t.Fatalf("double-tap ⌘ must lock ⌘· without opening 命令: state=%q tools=%q texts=%v", view.remote.modifierState("cmd"), view.remote.tools, view.Texts())
	}
	view.bounds("⌘ 已按下 · 点此松开")

	// Authoritative desktop modifiers-state [] clears ⌘· highlight cleanly.
	view.message(`{"type":"modifiers-state","modifiers":[]}`)
	if view.remote.modifierState("cmd") != "" || view.HasText("⌘·") {
		t.Fatalf("modifiers-state [] must unhighlight ⌘: state=%q", view.remote.modifierState("cmd"))
	}

	// Long-press ⌘ (~320ms) opens compact 6-shortcut 命令 subrow without misfiring tapModifier("cmd") or showing close button.
	view.messages = nil
	hold("⌘")
	view.Advance(160 * time.Millisecond)
	if view.remote.tools != "命令" || view.remote.modifierState("cmd") != "" || len(view.messages) != 0 {
		t.Fatalf("holding ⌘ must open 命令 without arming cmd: tools=%q state=%q msgs=%+v", view.remote.tools, view.remote.modifierState("cmd"), view.messages)
	}
	if _, found := view.Find("关闭"); found {
		t.Fatal("命令 subrow must not render a redundant close button")
	}
	for _, key := range []string{"⌘C", "⌘V", "⌘R", "⌘W", "⌘T", "⌘Z"} {
		view.bounds(key)
	}
	// Tapping bottom ⌘ while 命令 subrow is open collapses it without arming cmd.
	view.click("⌘")
	if view.remote.tools != "" || view.remote.modifierState("cmd") != "" || len(view.messages) != 0 {
		t.Fatalf("tapping ⌘ while 命令 open must collapse cleanly without arming cmd: tools=%q state=%q msgs=%+v", view.remote.tools, view.remote.modifierState("cmd"), view.messages)
	}
	// Clicking any shortcut in 命令 subrow sends that shortcut and collapses the subrow.
	for _, tc := range []struct {
		label string
		key   string
	}{
		{"⌘C", "c"},
		{"⌘V", "v"},
		{"⌘R", "r"},
		{"⌘W", "w"},
		{"⌘T", "t"},
		{"⌘Z", "z"},
	} {
		hold("⌘")
		view.Advance(160 * time.Millisecond)
		view.messages = nil
		view.click(tc.label)
		if view.last().Type != "key" || view.last().Key != tc.key || !slices.Equal(view.last().Modifiers, []string{"cmd"}) {
			t.Fatalf("clicking %s must send cmd+%s, got %+v", tc.label, tc.key, view.messages)
		}
		if view.remote.tools != "" {
			t.Fatalf("clicking %s must collapse 命令 subrow, got tools=%q", tc.label, view.remote.tools)
		}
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
	attach, enter, voice, kbd, bk := view.bounds("传图或文件"), view.bounds("回车"), view.bounds("轻点说话"), view.bounds("展开键盘"), view.bounds("⌫")
	// Symmetrical 3-slot voice deck: [ 50pt attach ] [ Grow(1) Voice CTA ] [ 76pt Enter ], 78dp tall.
	innerW := attach.W + 8 + voice.W + 8 + enter.W
	if attach.W != 50 || enter.W != 76 || voice.H != 78 || enter.H != 78 || attach.H != 78 || voice.Y != enter.Y || attach.Y != voice.Y || innerW < 360 {
		t.Fatalf("unexpected voice deck geometry: attach=%+v voice=%+v enter=%+v innerW=%.1f", attach, voice, enter, innerW)
	}
	if attach.X+attach.W >= voice.X || enter.X <= voice.X+voice.W || kbd.Center().Y != bk.Center().Y || kbd.Y+kbd.H > voice.Y {
		t.Fatalf("voice deck slot order invalid: attach=%+v voice=%+v enter=%+v kbd=%+v bk=%+v", attach, voice, enter, kbd, bk)
	}
	// Verify primary voice CTA is brand blue while left attach and right Enter stay neutral.
	voicePx := view.Image().RGBAAt(int(voice.X+16), int(voice.Y+16))
	enterPx := view.Image().RGBAAt(int(enter.X+16), int(enter.Y+16))
	if voicePx.B < 200 || int(voicePx.B) <= int(voicePx.R)+80 {
		t.Fatalf("expected solid brand-blue voice CTA, got %+v", voicePx)
	}
	if int(enterPx.B) > int(enterPx.R)+30 {
		t.Fatalf("expected neutral Enter key quieter than brand-blue voice CTA, got %+v", enterPx)
	}
	view.click("轻点说话")
	if view.last().Action != "start" {
		t.Fatal(view.messages)
	}
	view.Advance(220 * time.Millisecond)
	cancel := view.bounds("取消听写")
	stop := view.bounds("停止听写")
	if cancel.X+cancel.W >= stop.X || cancel.W < 43.5 || cancel.H < 43.5 || cancel.W > 44.5 || cancel.H > 44.5 {
		t.Fatalf("recording state should show left cancel button next to teal voice button: cancel=%+v stop=%+v", cancel, stop)
	}
	if _, found := view.Find("回车"); found {
		t.Fatal("big Enter button must be hidden during recording to prevent accidental press")
	}
	if _, found := view.Find("传图或文件"); found {
		t.Fatal("left attach button must be hidden during recording so voice CTA expands cleanly")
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
	// Theme switcher lives in Settings now, keeping the single-row top bar uncluttered.
	if _, found := view.Find("深色"); found {
		t.Fatal("theme button should be moved into settings")
	}
	view.click("设置")
	before := view.Image().At(15, 200)
	view.click("深色")
	if !view.remote.dark || view.Image().At(15, 200) == before {
		t.Fatal("no theme change")
	}
	if px := view.Image().RGBAAt(10, 10); px.R != 0x09 || px.G != 0x0c || px.B != 0x11 {
		t.Fatalf("expected Slate dark status bar canvas #090C11, got #%02x%02x%02x", px.R, px.G, px.B)
	}
	view.click("浅色")
	if view.remote.dark {
		t.Fatal("failed to switch back to light theme")
	}
	if px := view.Image().RGBAAt(10, 10); px.R != 0xf2 || px.G != 0xf5 || px.B != 0xf9 {
		t.Fatalf("expected Slate light status bar canvas #F2F5F9, got #%02x%02x%02x", px.R, px.G, px.B)
	}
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

func TestCaptionBarZeroHeightJitterDuringStreamScrollAndBlink(t *testing.T) {
	for _, vp := range []struct {
		name string
		w, h float32
	}{
		{"iphone-standard", 390, 844},
		{"iphone-narrow", 320, 568},
	} {
		t.Run(vp.name, func(t *testing.T) {
			view := render(t, nil)
			view.Resize(vp.w, vp.h)
			view.SetInsets(48, 0, 32, 0)
			view.Advance(voiceGuideFirstDuration + 50*time.Millisecond)

			view.message(`{"type":"caption","phase":"listening","partialText":"你好","sttModel":"Apple Speech"}`)
			view.Frame()
			viewport0 := view.bounds("实时字幕区域")
			if viewport0.H != captionViewportH {
				t.Fatalf("expected locked 3-line viewport height %.1f, got %.1f", captionViewportH, viewport0.H)
			}

			// Stream progressively across 1 -> 2 -> 3 -> 4 -> 5 lines, mid-stream revision,
			// cursor blinks, and polishing phase with 跳过润色 button appearing/disappearing.
			// Phone portrait adapts smoothly within 3..5 lines and never jitters during cursor blinks.
			maxViewportH := float32(5)*captionLineH + float32(4)*captionLineGap
			updates := []string{
				`{"type":"caption","phase":"listening","partialText":"第一句测试实时字幕换行效果"}`,
				`{"type":"caption","phase":"listening","partialText":"第一句测试实时字幕换行效果，确保在 iPhone 屏幕上连续出字不会触发重排"}`,
				`{"type":"caption","phase":"listening","partialText":"第一句测试实时字幕换行效果，确保在 iPhone 屏幕上连续出字不会触发重排，并且超过三行之后平滑向上滚动展示第四行和第五行内容 MypelessKeyboard 保持稳定"}`,
				`{"type":"caption","phase":"listening","partialText":"第一句，测试实时字幕换行效果，确保在 iPhone 屏幕上连续出字不会触发重排，并且超过三行之后平滑向上滚动展示第四行和第五行内容 MypelessKeyboard 保持稳定继续说话"}`,
				`{"type":"caption","phase":"polishing","partialText":"第一句，测试实时字幕换行效果","canSkipPolish":true,"aiProvider":"codex","aiModel":"gpt-6"}`,
				`{"type":"caption","phase":"success","polishedText":"第一句，测试实时字幕换行效果，最终完成上屏。"}`,
			}
			for stepIdx, raw := range updates {
				view.message(raw)
				// Allow pop queue to settle before checking cursor-blink stability within this step.
				view.Advance(120 * time.Millisecond)
				barRef := view.bounds("实时字幕栏")
				vpRef := view.bounds("实时字幕区域")
				padRef := view.bounds("触控板")
				if vpRef.H < captionViewportH || vpRef.H > maxViewportH {
					t.Fatalf("step %d viewport height %.1f outside 3..5 line budget [%.1f, %.1f]",
						stepIdx, vpRef.H, captionViewportH, maxViewportH)
				}
				for frame := range 10 {
					view.Advance(80 * time.Millisecond)
					bar := view.bounds("实时字幕栏")
					viewport := view.bounds("实时字幕区域")
					pad := view.bounds("触控板")
					if viewport.H < captionViewportH || viewport.H > maxViewportH {
						t.Fatalf("step %d frame %d viewport height %.1f outside budget [%.1f, %.1f]",
							stepIdx, frame, viewport.H, captionViewportH, maxViewportH)
					}
					if stepIdx >= 4 && (bar.H != barRef.H || viewport.H != vpRef.H || pad.Y != padRef.Y || pad.H != padRef.H) {
						t.Fatalf("step %d frame %d jittered layout during blink/phase: bar=%.1f->%.1f viewport=%.1f->%.1f pad=(y=%.1f h=%.1f)->(y=%.1f h=%.1f)",
							stepIdx, frame, barRef.H, bar.H, vpRef.H, viewport.H, padRef.Y, padRef.H, pad.Y, pad.H)
					}
				}
			}
		})
	}
}

func saveMobileShotPNG(t *testing.T, tester *ui.Tester, name string) string {
	t.Helper()
	const dir = "/tmp/mypeless-u101-shots"
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", dir, err)
	}
	path := filepath.Join(dir, name)
	f, err := os.Create(path)
	if err != nil {
		t.Fatalf("create %s: %v", path, err)
	}
	if err := png.Encode(f, tester.Image()); err != nil {
		_ = f.Close()
		t.Fatalf("encode %s: %v", path, err)
	}
	if err := f.Close(); err != nil {
		t.Fatalf("close %s: %v", path, err)
	}
	return path
}

func cloneRGBA(src *image.RGBA) *image.RGBA {
	dst := image.NewRGBA(src.Bounds())
	copy(dst.Pix, src.Pix)
	return dst
}

func countRGBADiffs(a, b *image.RGBA) int {
	ba := a.Bounds()
	diffs := 0
	for y := ba.Min.Y; y < ba.Max.Y; y++ {
		for x := ba.Min.X; x < ba.Max.X; x++ {
			if a.RGBAAt(x, y) != b.RGBAAt(x, y) {
				diffs++
			}
		}
	}
	return diffs
}

func TestCaptionPreparedChunksDotsAndScreenshots(t *testing.T) {
	view := render(t, nil)
	view.Resize(390, 844)
	view.SetInsets(48, 0, 32, 0)
	view.Advance(voiceGuideFirstDuration + 50*time.Millisecond)

	// Zero chunks: standalone dots absent.
	view.message(`{"type":"caption","phase":"listening","sttModel":"Qwen3-ASR 1.7B"}`)
	view.Frame()
	barBefore := view.bounds("实时字幕栏")
	if b, found := view.Find("已后台预识 2 段"); found && !b.Empty() {
		t.Fatalf("expected no prepared dots when preparedChunks=0, got %+v", b)
	}

	// Receiving preparedChunks/preparedChunkPulse keeps standalone green dots and ·N numbers removed
	// while preserving protocol decoding and zero caption bar height jitter.
	view.message(`{"type":"caption","phase":"listening","sttModel":"Qwen3-ASR 1.7B","preparedChunks":2,"preparedChunkPulse":2}`)
	view.Advance(80 * time.Millisecond)
	if b, found := view.Find("已后台预识 2 段"); found && !b.Empty() {
		t.Fatalf("standalone prepared dots must be removed from mobile caption bar, got %+v", b)
	}
	barAfter := view.bounds("实时字幕栏")
	if barAfter.H != barBefore.H {
		t.Fatalf("prepared chunks payload changed captionBar height: %.1f -> %.1f", barBefore.H, barAfter.H)
	}
	if view.remote.captionAnim.preparedChunks != 2 {
		t.Fatalf("expected protocol preparedChunks=2 preserved in captionAnim, got %d", view.remote.captionAnim.preparedChunks)
	}

	// Overflow >5 chunks must not render standalone ·7 tag in caption bar.
	view.message(`{"type":"caption","phase":"listening","sttModel":"Qwen3-ASR 1.7B","preparedChunks":7,"preparedChunkPulse":7}`)
	view.Advance(100 * time.Millisecond)
	if b, found := view.Find("已后台预识 7 段"); found && !b.Empty() {
		t.Fatalf("standalone overflow dots must be removed from mobile caption bar, got %+v", b)
	}
	if view.HasText("·7") {
		t.Fatalf("mobile caption bar must not render ·7 overflow text, texts=%v", view.Texts())
	}

	// Overlay card (keyboard open) also keeps standalone dots removed.
	overlayView := render(t, nil)
	overlayView.Resize(390, 844)
	overlayView.SetInsets(48, 0, 32, 0)
	overlayView.remote.keyboardOpen.Set(true)
	overlayView.Advance(voiceGuideFirstDuration + 50*time.Millisecond)
	overlayView.message(`{"type":"caption","phase":"listening","sttModel":"Qwen3-ASR 1.7B","preparedChunks":4,"preparedChunkPulse":4}`)
	overlayView.Advance(90 * time.Millisecond)
	if b, found := overlayView.Find("已后台预识 4 段"); found && !b.Empty() {
		t.Fatalf("standalone prepared dots must be removed from mobile overlay card, got %+v", b)
	}
}

func TestMobileWaveformAGCEqualizesAndroidAndIPhoneAndPreservesHandset(t *testing.T) {
	makeConstRMSPCM := func(rms float64, samples int) []byte {
		amp := rms * math.Sqrt2
		buf := make([]byte, samples*2)
		for i := range samples {
			v := amp * math.Sin(float64(i)*2*math.Pi/32.0)
			if v > 1 {
				v = 1
			} else if v < -1 {
				v = -1
			}
			binary.LittleEndian.PutUint16(buf[i*2:], uint16(int16(v*32767)))
		}
		return buf
	}

	androidPCM := makeConstRMSPCM(0.030, 320)
	iphonePCM := makeConstRMSPCM(0.150, 320)
	silencePCM := makeConstRMSPCM(0.002, 320)

	// Verify handset.audioLevel receives untouched linear min(1, rms*4.5) while voiceLevel equalizes.
	checkLinear := func(pcm []byte, wantLinear float32) float32 {
		remote := newApp(nil, nil)
		h := &handsetMode{remote: remote}
		remote.handset = h
		now := time.Unix(9000, 0)
		remote.now = func() time.Time { return now }
		gotLinear := samplePCMLevel(pcm)
		if math.Abs(float64(gotLinear-wantLinear)) > 0.015 {
			t.Fatalf("samplePCMLevel linear = %.4f, want ~%.4f", gotLinear, wantLinear)
		}
		var out float32
		for range 20 {
			remote.updateVoiceLevel(pcm)
			out = remote.voiceLevel.Peek()
			now = now.Add(70 * time.Millisecond)
		}
		// Silence after AGC adaptation must stay strictly 0 (never amplified).
		remote.updateVoiceLevel(silencePCM)
		if gotSilence := remote.voiceLevel.Peek(); gotSilence != 0 {
			t.Fatalf("silence 0.002 RMS after AGC boost = %.4f, want 0", gotSilence)
		}
		return out
	}

	androidWave := checkLinear(androidPCM, 0.030*4.5)
	iphoneWave := checkLinear(iphonePCM, 0.150*4.5)
	if androidWave < 0.40 || iphoneWave < 0.40 {
		t.Fatalf("expected lively mobile waveform levels, got android=%.3f iphone=%.3f", androidWave, iphoneWave)
	}
	if ratio := iphoneWave / androidWave; ratio > 1.30 || ratio < 0.80 {
		t.Fatalf("mobile waveform AGC ratio iPhone(0.15)/Android(0.03) = %.3f (iphone=%.3f android=%.3f), want <= 1.30", ratio, iphoneWave, androidWave)
	}

	// Verify handset.audioLevel receives untouched linear min(1, rms*4.5) rather than AGC level:
	// at rms=0.012, linear=0.054 < raiseVoiceThreshold (0.07), while AGC voiceLevel is well above 0.07.
	subThresholdPCM := makeConstRMSPCM(0.012, 320)
	aboveThresholdPCM := makeConstRMSPCM(0.020, 320)
	remote := newApp(nil, nil)
	h := &handsetMode{remote: remote}
	h.watching = true
	h.arming = true
	h.automatic = false
	h.gate.micLive = true
	remote.handset = h
	now := time.Unix(9100, 0)
	remote.now = func() time.Time { return now }
	remote.updateVoiceLevel(subThresholdPCM)
	if !h.voiceAboveSince.IsZero() {
		t.Fatalf("linear sub-threshold PCM (rms=0.012, linear=0.054 < 0.07) must not trigger handset voiceAboveSince")
	}
	if agcLvl := remote.voiceLevel.Peek(); agcLvl <= raiseVoiceThreshold {
		t.Fatalf("expected perceptual AGC voiceLevel > raiseVoiceThreshold (%.2f) at rms=0.012, got %.3f", raiseVoiceThreshold, agcLvl)
	}
	now = now.Add(70 * time.Millisecond)
	remote.updateVoiceLevel(aboveThresholdPCM)
	if h.voiceAboveSince.IsZero() {
		t.Fatalf("linear above-threshold PCM (rms=0.020, linear=0.090 >= 0.07) must set handset voiceAboveSince")
	}
}

func TestVoiceGuideLifecycle(t *testing.T) {
	// 1. Auto-dismiss after 3.5s on first entry without blocking interaction.
	v := render(t, nil)
	if !v.HasText("按住松手即发 · 轻点持续说话") {
		t.Fatalf("expected first-launch voice guide bubble, got %v", v.Texts())
	}
	v.Advance(voiceGuideFirstDuration + 50*time.Millisecond)
	if v.HasText("按住松手即发 · 轻点持续说话") {
		t.Fatal("first-launch voice guide should auto-dismiss after 3.5s")
	}
	if !voiceGuideFor(v.remote).prefs.FirstHintSeen {
		t.Fatal("first-launch guide should be marked seen after timeout")
	}

	// 2. Immediate dismiss on trackpad touch.
	v2 := render(t, nil)
	if !v2.HasText("按住松手即发 · 轻点持续说话") {
		t.Fatal("expected initial guide bubble")
	}
	v2.tap(v2.bounds("触控板").Center())
	if v2.HasText("按住松手即发 · 轻点持续说话") {
		t.Fatal("touching trackpad should immediately dismiss guide bubble")
	}

	// 3. One-time tap nudge after 3 consecutive hold-to-talk sends.
	v3 := render(t, nil)
	for i := range 3 {
		pos := v3.bounds("轻点说话").Center()
		v3.FingerDown(pos)
		v3.Advance(voiceHoldDelay + 20*time.Millisecond)
		v3.FingerUp(pos)
		v3.Frame()
		v3.message(`{"type":"caption","phase":"idle"}`)
		if i < 2 && v3.HasText("轻点一下即可免持持续说话") {
			t.Fatalf("tap nudge triggered too early at hold #%d", i+1)
		}
	}
	if !v3.HasText("轻点一下即可免持持续说话") {
		t.Fatalf("expected one-time tap nudge after 3 consecutive holds, got %v", v3.Texts())
	}
	v3.Advance(voiceGuideNudgeDuration + 50*time.Millisecond)
	if v3.HasText("轻点一下即可免持持续说话") {
		t.Fatal("tap nudge should auto-dismiss after 2.5s")
	}
}

func TestVoiceDualModesHoldCancelAndLocked(t *testing.T) {
	v := render(t, func(a *app) { a.prefs.Theme = "dark" })
	v.Advance(voiceGuideFirstDuration + 50*time.Millisecond)

	// 1. Hold-to-talk (>= 260ms): emerald green, hides left × cancel button so thumb stays stable.
	pos := v.bounds("轻点说话").Center()
	v.FingerDown(pos)
	v.Advance(voiceHoldDelay + 30*time.Millisecond)
	v.Frame()
	if _, found := v.Find("取消听写"); found {
		t.Fatal("hold-to-talk must NOT pop left cancel button under the holding thumb")
	}
	holdRect := v.bounds("停止听写")
	holdPx := v.Image().RGBAAt(int(holdRect.X+16), int(holdRect.Y+16))
	if holdPx.G < 150 || holdPx.G <= holdPx.R+80 {
		t.Fatalf("expected emerald hold-to-talk color, got %+v", holdPx)
	}

	// 2. Dragging up >= 56dp turns rose-red cancel-armed and cancels on release.
	up := ui.Point{X: pos.X, Y: pos.Y - voiceCancelDragMin - 10}
	v.FingerMove(up)
	v.Frame()
	cancelRect := v.bounds("松手取消")
	cancelPx := v.Image().RGBAAt(int(cancelRect.X+16), int(cancelRect.Y+16))
	if cancelPx.R < 190 || cancelPx.R <= cancelPx.G+100 {
		t.Fatalf("expected rose-red cancel-armed color, got %+v", cancelPx)
	}
	v.FingerUp(up)
	v.Frame()
	if v.last().Action != "cancel" {
		t.Fatalf("expected cancel on drag-up release, got %+v", v.messages)
	}
	v.message(`{"type":"caption","phase":"idle"}`)

	// 3. Short tap (< 260ms): teal locked continuous dictation + left × cancel button slides in.
	pos = v.bounds("轻点说话").Center()
	v.FingerDown(pos)
	v.Advance(100 * time.Millisecond)
	v.FingerUp(pos)
	v.Advance(200 * time.Millisecond)
	v.bounds("取消听写")
	lockedRect := v.bounds("停止听写")
	lockedPx := v.Image().RGBAAt(int(lockedRect.X+16), int(lockedRect.Y+16))
	// Teal #0F9D8E has distinctly lower G and closer G/B than emerald #10B981.
	if lockedPx == holdPx || lockedPx.G < 140 || lockedPx.B < 120 {
		t.Fatalf("expected distinct teal locked color different from emerald hold=%+v, got locked=%+v", holdPx, lockedPx)
	}
	v.click("停止听写")
	if v.last().Action != "stop" {
		t.Fatalf("expected stop on locked tap, got %+v", v.messages)
	}
}

func TestFloatingSubrowClearsTrackpad(t *testing.T) {
	v := render(t, func(a *app) {
		a.pad.apps = []application{
			{PID: 1, Name: "Safari", Active: true},
			{PID: 2, Name: "VS Code"},
		}
	})
	pad := v.bounds("触控板")
	enterPos := v.bounds("回车").Center()
	v.FingerDown(enterPos)
	v.Advance(toolbarHoldDelay + 20*time.Millisecond)
	v.FingerUp(enterPos)
	v.Advance(180 * time.Millisecond)
	subKey := v.bounds("⌘↵")
	subrowTop := subKey.Y - voiceSubrowPadding
	if subrowTop < pad.Y+pad.H {
		t.Fatalf("floating subrow collided with trackpad: subrowTop=%.1f < padBottom=%.1f", subrowTop, pad.Y+pad.H)
	}
}

func TestVoiceKeyboardEqualHeightNoJump(t *testing.T) {
	v := render(t, func(a *app) { a.prefs.Theme = "dark" })
	v.Frame()
	padVoice := v.bounds("触控板")
	barVoice := v.bounds("导航")
	v.remote.setComposerMode("keyboard", false)
	v.Frame()
	padKbd := v.bounds("触控板")
	barKbd := v.bounds("⌘")
	if padVoice.H != padKbd.H || padVoice.Y != padKbd.Y || barVoice.Y != barKbd.Y {
		t.Fatalf("mode switch jumped layout: padVoice=%+v padKbd=%+v barVoice=%+v barKbd=%+v", padVoice, padKbd, barVoice, barKbd)
	}
}

func TestExportNativeUXScreenshots(t *testing.T) {
	dir := os.Getenv("NATIVE_UX_SCREENSHOTS")
	if dir == "" {
		t.Skip("set NATIVE_UX_SCREENSHOTS to export native UX screenshots")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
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
	link1 := "https://example.org/m#" + code
	link2 := "https://example.org/m#abcdef0123456789abcdef0123456789"
	link3 := "https://example.org/m#1234567890abcdef1234567890abcdef"
	setup := func(theme string) func(*app) {
		return func(a *app) {
			a.prefs.Theme = theme
			a.room = pairing{origin: "https://example.org", code: code}
			a.info.HostName = "Mac Studio"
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
				{PID: 1, Name: "Safari", Active: true},
				{PID: 2, Name: "VS Code"},
				{PID: 3, Name: "Ghostty"},
			}
		}
	}

	// 1. Dark settled main view (after first-launch bubble fades)
	v1 := render(t, setup("dark"))
	v1.Advance(voiceGuideFirstDuration + 100*time.Millisecond)
	save(v1, "01-dark-default-clean.png")

	// 2. Light settled main view
	v2 := render(t, setup("light"))
	v2.Advance(voiceGuideFirstDuration + 100*time.Millisecond)
	save(v2, "02-light-default-clean.png")

	// 3. Dark first-launch non-blocking micro-bubble
	v3 := render(t, setup("dark"))
	v3.Advance(220 * time.Millisecond)
	save(v3, "03-dark-first-guide-bubble.png")

	// 4. Dark hold-to-talk (PTT) active state
	v4 := render(t, setup("dark"))
	v4.Advance(voiceGuideFirstDuration + 100*time.Millisecond)
	v4.remote.voiceLevel.Set(0.72)
	pos := v4.bounds("轻点说话").Center()
	v4.FingerDown(pos)
	v4.Advance(voiceHoldDelay + 40*time.Millisecond)
	v4.Frame()
	save(v4, "04-dark-voice-hold-ptt.png")

	// 5. Dark drag-up cancel-armed state
	up := ui.Point{X: pos.X, Y: pos.Y - voiceCancelDragMin - 8}
	v4.FingerMove(up)
	v4.Frame()
	save(v4, "05-dark-voice-cancel-armed.png")
	v4.FingerUp(up)
	v4.Frame()

	// 6. Dark tap-locked continuous dictation state
	v6 := render(t, setup("dark"))
	v6.Advance(voiceGuideFirstDuration + 100*time.Millisecond)
	v6.remote.voiceLevel.Set(0.64)
	v6.click("轻点说话")
	v6.Advance(240 * time.Millisecond)
	save(v6, "06-dark-voice-tap-locked.png")

	// 7. Dark Enter floating subrow open (verify zero collision with trackpad hint)
	v7 := render(t, setup("dark"))
	v7.Advance(voiceGuideFirstDuration + 100*time.Millisecond)
	enterPos := v7.bounds("回车").Center()
	v7.FingerDown(enterPos)
	v7.Advance(toolbarHoldDelay + 20*time.Millisecond)
	v7.FingerUp(enterPos)
	v7.Advance(200 * time.Millisecond)
	save(v7, "07-dark-enter-subrow-clear.png")

	// 8. Dark keyboard mode equal-height card
	v8 := render(t, setup("dark"))
	v8.Advance(voiceGuideFirstDuration + 100*time.Millisecond)
	v8.remote.setComposerMode("keyboard", false)
	v8.Frame()
	save(v8, "08-dark-keyboard-mode.png")

	// 9. Dark trackpad long-press frosted Cmd+Tab app-switcher HUD
	v9 := render(t, setup("dark"))
	v9.Advance(voiceGuideFirstDuration + 100*time.Millisecond)
	padCenter := v9.bounds("触控板").Center()
	v9.FingerDown(padCenter)
	v9.Advance(500 * time.Millisecond)
	v9.FingerMove(ui.Point{X: padCenter.X + 48, Y: padCenter.Y})
	v9.Frame()
	save(v9, "09-dark-trackpad-switcher-hud.png")
	v9.FingerUp(padCenter)

	// 10. Light narrow 320x568 viewport with draft blue dot
	v10 := render(t, func(a *app) {
		setup("light")(a)
		a.text.Set("草稿保留")
	})
	v10.Resize(320, 568)
	v10.SetInsets(20, 0, 0, 0)
	v10.Advance(voiceGuideFirstDuration + 100*time.Millisecond)
	save(v10, "10-light-narrow-320x568.png")
}

func TestLANDiscoveryUIAndScreenshots(t *testing.T) {
	linkMac := "https://example.org/m#" + code
	ridMac := watchRouteID(computeToken(code))

	sampleDevicesJSON := []byte(`[
		{"id":"mac-paired","name":"Studio Mac","host":"Studio Mac","ip":"10.0.0.12","ips":["10.0.0.12"],"port":19421,"os":"darwin","channel":"stable","rid":"` + ridMac + `","announce":true},
		{"id":"win-nearby","name":"DESKTOP-WIN","host":"DESKTOP-WIN","ip":"10.0.0.35","ips":["10.0.0.35"],"port":19421,"os":"windows","channel":"stable","rid":"aaaaaaaaaaaaaaaa","announce":true},
		{"id":"mac-nearby","name":"MacBook Air (客厅)","host":"MacBook Air (客厅)","ip":"10.0.0.48","ips":["10.0.0.48"],"port":20421,"os":"darwin","channel":"beta","rid":"bbbbbbbbbbbbbbbb","announce":false}
	]`)

	_, testPriv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}

	newView := func(theme string, width, height float32, setup func(*app)) *harness {
		v := render(t, func(remote *app) {
			remote.connected = false
			remote.prefs.Theme = theme
			remote.recent = []string{linkMac}
			remote.hostsMeta = map[string]recentHost{
				linkMac: {HostName: "Studio Mac", OS: "macos", ConnectedIP: "10.0.0.12", LocalIPs: []string{"10.0.0.12"}, ComputePort: 19421},
			}
			remote.lan.nativeControl = func(string) error { return nil }
			remote.lan.resolveName = func() string { return "iPhone 16 Pro" }
			remote.lan.resolveIdentity = func() (ed25519.PrivateKey, error) { return testPriv, nil }
			remote.lan.transport = transport(func(req *http.Request) (*http.Response, error) {
				<-req.Context().Done()
				return nil, req.Context().Err()
			})
			if setup != nil {
				setup(remote)
			}
		})
		if width != 390 || height != 844 {
			v.Resize(width, height)
			v.SetInsets(20, 0, 0, 0)
		}
		v.Frame()
		return v
	}

	// 1. Pairing page discovery flow: empty state -> refresh -> list -> unpaired tap-to-request -> cancel -> paired connect.
	v := newView("dark", 390, 844, nil)
	defer v.remote.stopLANDiscovery()
	v.click("查找设备")
	v.bounds("附近设备")
	v.bounds("刷新查找")
	v.bounds("停止查找")
	if !v.HasText("暂未发现附近电脑") {
		t.Fatalf("expected empty discovery copy, got %v", v.Texts())
	}

	v.remote.handleLANDevices(sampleDevicesJSON)
	v.Frame()
	v.bounds("连接 Studio Mac")
	v.bounds("请求连接 DESKTOP-WIN")
	v.bounds("请求连接 MacBook Air (客厅)")
	if !v.HasText("Mac") || !v.HasText("Windows") || !v.HasText("连接") || !v.HasText("请求连接") || !v.HasText("10.0.0.48:20421") {
		t.Fatalf("expected platform/status badges and custom port in discovery list: %v", v.Texts())
	}

	// Clicking unpaired Windows desktop enters waiting-for-approval card without auto-connecting.
	v.click("请求连接 DESKTOP-WIN")
	if !v.remote.lan.open || v.remote.lan.pendingHost != "DESKTOP-WIN" || v.remote.connecting || v.remote.connected {
		t.Fatalf("unpaired click must enter pending approval state: open=%v pending=%q connecting=%v", v.remote.lan.open, v.remote.lan.pendingHost, v.remote.connecting)
	}
	if !v.HasText("等待「DESKTOP-WIN」允许连接…") || !v.HasText("请在电脑端 Mypeless 点击「允许连接」（60 秒内有效）") {
		t.Fatalf("expected waiting approval card copy, got %v", v.Texts())
	}
	v.bounds("取消")
	v.bounds("改用扫码")

	// Cancel returns cleanly to device list.
	v.click("取消")
	if v.remote.lan.pendingHost != "" || !v.remote.lan.open {
		t.Fatalf("cancel should exit waiting state and keep discovery list open: pending=%q open=%v", v.remote.lan.pendingHost, v.remote.lan.open)
	}

	// Tap paired Mac -> connects directly with LAN hint.
	v.click("连接 Studio Mac")
	if v.remote.lan.open || !v.remote.connecting || v.remote.currentRoomLink() != linkMac {
		t.Fatalf("paired click should start connecting directly: open=%v connecting=%v link=%q", v.remote.lan.open, v.remote.connecting, v.remote.currentRoomLink())
	}

	// 2. Host dropdown entry: connected -> open capsule menu -> "查找设备" -> disconnects & opens discovery panel.
	vc := render(t, func(remote *app) {
		remote.connected = true
		remote.room = pairing{origin: "https://example.org", code: code}
		remote.info.HostName = "Studio Mac"
		remote.recent = []string{linkMac}
		remote.hostsMeta = map[string]recentHost{
			linkMac: {HostName: "Studio Mac", OS: "macos", ConnectedIP: "10.0.0.12", ComputePort: 19421},
		}
		remote.lan.nativeControl = func(string) error { return nil }
		remote.lan.resolveName = func() string { return "iPhone 16 Pro" }
	})
	defer vc.remote.stopLANDiscovery()
	vc.click("已连接 · Studio Mac")
	vc.bounds("查找设备")
	vc.bounds("配对新电脑")
	vc.click("查找设备")
	if vc.remote.connected || !vc.remote.lan.open {
		t.Fatalf("host menu 查找设备 should disconnect and open discovery: connected=%v open=%v", vc.remote.connected, vc.remote.lan.open)
	}
	vc.bounds("附近设备")

	// 3. Optional visual inspection screenshots when MYPELESS_DISCOVERY_SHOTS is set.
	dir := os.Getenv("MYPELESS_DISCOVERY_SHOTS")
	if dir == "" {
		return
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	saveShot := func(h *harness, name string) {
		h.Frame()
		f, err := os.Create(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := png.Encode(f, h.Image()); err != nil {
			t.Fatal(err)
		}
	}

	// Dark & Light 390x844 and 320x568 with discovered Mac + Windows devices.
	for _, tc := range []struct {
		name  string
		theme string
		w, h  float32
	}{
		{"01-dark-390x844-devices.png", "dark", 390, 844},
		{"02-light-390x844-devices.png", "light", 390, 844},
		{"03-dark-320x568-devices.png", "dark", 320, 568},
		{"04-light-320x568-devices.png", "light", 320, 568},
	} {
		shot := newView(tc.theme, tc.w, tc.h, nil)
		shot.click("查找设备")
		shot.remote.handleLANDevices(sampleDevicesJSON)
		shot.remote.lan.refreshedLinks[linkMac] = true
		shot.remote.refresh()
		saveShot(shot, tc.name)
		shot.remote.stopLANDiscovery()
	}

	// Empty scanning state (dark 390x844) and unpaired host guide state (light 390x844).
	emptyShot := newView("dark", 390, 844, func(r *app) { r.recent = nil; r.hostsMeta = nil })
	emptyShot.click("查找设备")
	saveShot(emptyShot, "05-dark-390x844-empty.png")
	emptyShot.remote.stopLANDiscovery()

	guideShot := newView("light", 390, 844, nil)
	guideShot.click("查找设备")
	guideShot.remote.handleLANDevices(sampleDevicesJSON)
	guideShot.Frame()
	guideShot.click("请求连接 DESKTOP-WIN")
	saveShot(guideShot, "06-light-390x844-guide.png")
	guideShot.remote.stopLANDiscovery()
}

func TestKeyboardSettingsDeepLink(t *testing.T) {
	for raw, want := range map[string]string{
		"mypeless-remote://keyboard-settings":            "keyboard-settings",
		"mypeless-remote-beta://keyboard-settings":       "keyboard-settings",
		"mypeless-remote://settings":                     "keyboard-settings",
		"mypeless-remote-beta://settings":                "keyboard-settings",
		"mypeless-remote://keyboard-settings/":           "keyboard-settings",
		"mypeless-remote://keyboard-settings?source=ime": "keyboard-settings",
		"mypeless-remote://dictate":                      "dictate",
		"mypeless-remote://confirm-dictation":            "confirm-dictation",
		"mypeless-remote://pair#" + code:                 "",
	} {
		if got := parseRemoteActionURL(raw); got != want {
			t.Fatalf("parseRemoteActionURL(%q) = %q, want %q", raw, got, want)
		}
	}

	// Connected state with overlays active: deep link closes overlays and opens Settings directly.
	var nativeCalls []string
	view := render(t, func(remote *app) {
		remote.hostMenuOpen = true
		remote.blackout = true
		remote.lan.open = true
		remote.lan.guideHost = "Studio Mac"
		remote.lan.pendingHost = "DESKTOP-WIN"
		remote.lan.nativeControl = func(string) error { return nil }
		remote.keyboardOpen.Set(true)
	})
	view.remote.handleOpenURL("mypeless-remote://keyboard-settings", func(method string) {
		nativeCalls = append(nativeCalls, method)
	})
	view.Frame()
	if !view.remote.settings {
		t.Fatal("expected settings page opened via mypeless-remote://keyboard-settings")
	}
	if view.remote.hostMenuOpen || view.remote.blackout || view.remote.lan.open || view.remote.lan.guideHost != "" || view.remote.lan.pendingHost != "" || view.remote.keyboardOpen.Peek() {
		t.Fatalf("expected overlays dismissed: hostMenu=%v blackout=%v lanOpen=%v guideHost=%q pendingHost=%q kbd=%v",
			view.remote.hostMenuOpen, view.remote.blackout, view.remote.lan.open, view.remote.lan.guideHost, view.remote.lan.pendingHost, view.remote.keyboardOpen.Peek())
	}
	if view.remote.status != "" {
		t.Fatalf("keyboard-settings must not fall through to openPairing error, got status=%q", view.remote.status)
	}
	if len(nativeCalls) != 0 {
		t.Fatalf("unexpected native calls for keyboard-settings: %v", nativeCalls)
	}
	if !view.HasText("设置") {
		t.Fatalf("expected Settings heading visible, got %v", view.Texts())
	}
	view.bounds("返回")

	// Disconnected state with beta settings alias also opens Settings cleanly.
	disconnected := render(t, func(remote *app) {
		remote.connected = false
		remote.recent = nil
	})
	disconnected.remote.handleOpenURL("mypeless-remote-beta://settings", func(method string) {
		nativeCalls = append(nativeCalls, method)
	})
	disconnected.Frame()
	if !disconnected.remote.settings || disconnected.remote.status != "" {
		t.Fatalf("expected disconnected settings open without error: settings=%v status=%q", disconnected.remote.settings, disconnected.remote.status)
	}
	disconnected.bounds("返回")

	// Dictation action URLs still route to native callbacks without opening Settings.
	disconnected.remote.settings = false
	disconnected.remote.handleOpenURL("mypeless-remote://dictate", func(method string) {
		nativeCalls = append(nativeCalls, method)
	})
	disconnected.remote.handleOpenURL("mypeless-remote-beta://confirm-dictation", func(method string) {
		nativeCalls = append(nativeCalls, method)
	})
	if disconnected.remote.settings || !slices.Equal(nativeCalls, []string{"observe", "confirmDictation"}) {
		t.Fatalf("unexpected dictation routing: settings=%v calls=%v", disconnected.remote.settings, nativeCalls)
	}
}

func TestTrackpadModifierCapsuleVisibilityAndRelease(t *testing.T) {
	v := render(t, nil)
	padBefore := v.bounds("触控板")

	// Arm Command in keyboard mode, then collapse keyboard back to voice/trackpad view.
	v.click("展开键盘")
	v.click("⌘")
	if v.remote.modifierState("cmd") != "once" {
		t.Fatalf("expected cmd=once, got %q", v.remote.modifierState("cmd"))
	}
	v.click("收起键盘")
	if v.remote.composerModeValue() != "voice" {
		t.Fatalf("expected voice/trackpad mode after collapsing keyboard, got %q", v.remote.composerModeValue())
	}

	// Trackpad must display clickable modifier status capsule without shifting pad layout.
	capsule := v.bounds("⌘ 已按下 · 点此松开")
	padAfter := v.bounds("触控板")
	if padAfter.H != padBefore.H || padAfter.Y != padBefore.Y {
		t.Fatalf("modifier capsule must not shift trackpad geometry: before=%+v after=%+v", padBefore, padAfter)
	}
	if capsule.Y < padAfter.Y || capsule.Y+capsule.H > padAfter.Y+padAfter.H {
		t.Fatalf("modifier capsule must sit cleanly inside trackpad bounds: capsule=%+v pad=%+v", capsule, padAfter)
	}

	// Clicking the capsule immediately releases all modifiers and syncs [] to desktop.
	v.messages = nil
	v.click("⌘ 已按下 · 点此松开")
	if len(v.remote.activeModifiers()) != 0 {
		t.Fatalf("expected modifiers cleared after tapping capsule, got %v", v.remote.activeModifiers())
	}
	if last := v.last(); last.Type != "modifiers" || len(last.Modifiers) != 0 {
		t.Fatalf("expected modifiers release [] after tapping capsule, got %+v", v.messages)
	}
	if _, found := v.Find("⌘ 已按下 · 点此松开"); found {
		t.Fatal("modifier capsule must disappear once modifiers are released")
	}

	// Multi-modifier combo: cmd=once + shift=locked -> trackpad tap consumes cmd, keeps shift capsule visible.
	v.click("展开键盘")
	v.click("⌘")
	v.click("⇧")
	v.Advance(100 * time.Millisecond)
	v.click("⇧")
	v.click("收起键盘")
	v.bounds("⌘⇧ 已按下 · 点此松开")

	v.messages = nil
	v.tap(v.bounds("触控板").Center())
	v.Advance(370 * time.Millisecond)
	if !slices.Equal(v.remote.activeModifiers(), []string{"shift"}) {
		t.Fatalf("expected cmd consumed and shift still locked, got %v", v.remote.activeModifiers())
	}
	if last := v.last(); last.Type != "modifiers" || !slices.Equal(last.Modifiers, []string{"shift"}) {
		t.Fatalf("expected modifiers sync [shift] after consuming once cmd, got %+v", v.messages)
	}
	v.bounds("⇧ 已按下 · 点此松开")

	// Authoritative desktop modifiers-state [] immediately hides the trackpad capsule.
	v.message(`{"type":"modifiers-state","modifiers":[]}`)
	if _, found := v.Find("⇧ 已按下 · 点此松开"); found {
		t.Fatal("modifier capsule must disappear immediately when desktop reports modifiers-state []")
	}
}

func TestThreeFingerDragHUDAndHint(t *testing.T) {
	v := render(t, nil)
	v.Advance(voiceGuideFirstDuration + 50*time.Millisecond)
	if hint := voiceGuideCopy(nil, "padHint"); !strings.Contains(hint, "三指") {
		t.Fatalf("expected padHint to mention three-finger drag, got %q", hint)
	}
	beforeImg := v.Image()

	v.remote.threeFingers(v.remote.now(), "begin", point{})
	v.Advance(16 * time.Millisecond)
	if !v.remote.pad.threeFingerDragging || v.last().Type != "mouse-down" {
		t.Fatalf("expected three-finger drag active: active=%v last=%+v", v.remote.pad.threeFingerDragging, v.last())
	}
	dragImg := v.Image()
	padRect := v.bounds("触控板")
	pillX := int(padRect.X + (padRect.W-padEdgeWidth)/2)
	pillY := int(padRect.Y + 20)
	if beforeImg.RGBAAt(pillX, pillY) == dragImg.RGBAAt(pillX, pillY) {
		t.Fatalf("expected three-finger drag HUD capsule rendered at (%d,%d)", pillX, pillY)
	}

	v.remote.threeFingers(v.remote.now().Add(20*time.Millisecond), "end", point{})
	v.Advance(16 * time.Millisecond)
	if v.remote.pad.threeFingerDragging || v.last().Type != "mouse-up" {
		t.Fatalf("expected three-finger drag ended: active=%v last=%+v", v.remote.pad.threeFingerDragging, v.last())
	}
}

func TestVolumeHUDOverlayTrackpadAndFullscreen(t *testing.T) {
	v := render(t, func(a *app) {
		a.prefs.Theme = "dark"
		a.remoteEnabled = true
		a.remoteAccessibility = true
	})
	v.Advance(voiceGuideFirstDuration + 50*time.Millisecond)

	// 1. Hardware volume up pops 0ms fallback HUD immediately with consecutive streak accumulation.
	if !v.remote.handleVolumeKey("volume-up") {
		t.Fatal("expected handleVolumeKey(volume-up) handled")
	}
	v.Frame()
	hudBounds := v.bounds("电脑音量")
	if hudBounds.Y < 96 || !v.HasText("电脑音量 +") || v.HasText("+2") {
		t.Fatalf("expected 0ms fallback HUD '电脑音量 +' below top bar: bounds=%+v texts=%v", hudBounds, v.Texts())
	}
	v.Advance(150 * time.Millisecond)
	if !v.remote.handleVolumeKey("volume-up") {
		t.Fatal("expected 2nd volume-up handled")
	}
	v.Frame()
	if !v.HasText("电脑音量 +") || !v.HasText("+2") {
		t.Fatalf("expected streak '+2' on consecutive vol-up, got %v", v.Texts())
	}

	// 2. Receiving desktop volume-state refreshes HUD to real percentage progress bar.
	v.message(`{"type":"volume-state","level":0.62,"muted":false}`)
	if !v.HasText("62%") || v.HasText("电脑音量 +") {
		t.Fatalf("expected percentage HUD '62%%', got %v", v.Texts())
	}
	barRect := v.bounds("电脑音量进度条")
	// Left portion of the bar (at ~25% of width) should be filled with accent blue, while right portion (~90%) is track.
	filledPx := v.Image().RGBAAt(int(barRect.X+barRect.W*0.25), int(barRect.Y+barRect.H/2))
	emptyPx := v.Image().RGBAAt(int(barRect.X+barRect.W*0.90), int(barRect.Y+barRect.H/2))
	if filledPx.B <= filledPx.R+40 || filledPx == emptyPx {
		t.Fatalf("expected filled accent progress bar at 62%%: filled=%+v empty=%+v", filledPx, emptyPx)
	}

	// Muted volume-state updates label to 静音 without dropping the bar container.
	v.message(`{"type":"volume-state","level":0.62,"muted":true}`)
	if !v.HasText("静音") {
		t.Fatalf("expected muted label '静音', got %v", v.Texts())
	}

	// 3. Pointer-pass-through: tapping through the HUD still reaches the trackpad underneath.
	padRect := v.bounds("触控板")
	if hudBounds.Y < padRect.Y+padRect.H {
		// Tap at center of trackpad (and also verify HUD center does not eat pointer events if overlapping pad).
		tapPt := padRect.Center()
		if hudBounds.Y+hudBounds.H > padRect.Y+4 {
			tapPt = ui.Point{X: hudBounds.Center().X, Y: max(padRect.Y+6, hudBounds.Y+hudBounds.H/2)}
		}
		msgsBefore := len(v.messages)
		v.tap(tapPt)
		v.Advance(370 * time.Millisecond)
		if len(v.messages) <= msgsBefore || v.last().Type != "mouse-click" {
			t.Fatalf("expected pointer pass-through tap to reach trackpad: hud=%+v pad=%+v msgs=%+v", hudBounds, padRect, v.messages[msgsBefore:])
		}
	}

	// 4. Renewal + 1.2s auto-hide: pressing at 800ms extends lifetime so it stays visible past initial 1.2s, then hides 1.2s after last press.
	v.message(`{"type":"volume-state","level":0.40,"muted":false}`)
	v.Advance(800 * time.Millisecond)
	if !v.HasText("40%") {
		t.Fatalf("HUD should remain visible at 800ms, got %v", v.Texts())
	}
	if !v.remote.handleVolumeKey("volume-down") {
		t.Fatal("expected volume-down renewal")
	}
	v.Frame()
	v.Advance(800 * time.Millisecond)
	if !v.HasText("40%") {
		t.Fatalf("renewed HUD should remain visible 800ms after 2nd press, got %v", v.Texts())
	}
	v.Advance(450 * time.Millisecond)
	if _, found := v.Find("电脑音量"); found || v.HasText("40%") {
		t.Fatalf("HUD should auto-hide after 1.2s inactivity, got %v", v.Texts())
	}

	// 5. Pure screen mode also renders the floating volume HUD clearly and auto-hides after 1.2s.
	v.remote.desktop.open = true
	v.remote.refresh()
	v.Frame()
	if !v.remote.handleVolumeKey("volume-up") {
		t.Fatal("expected volume-up in fullscreen desktop mode")
	}
	v.Frame()
	fullHUD := v.bounds("电脑音量")
	if fullHUD.Y < 48 || fullHUD.Y > 80 || !v.HasText("40%") {
		t.Fatalf("expected top-centered HUD below safe area in fullscreen desktop view: bounds=%+v texts=%v", fullHUD, v.Texts())
	}
	v.message(`{"type":"volume-state","level":0.85,"muted":false}`)
	if !v.HasText("85%") {
		t.Fatalf("expected fullscreen HUD updated to 85%%, got %v", v.Texts())
	}

	// 6. Disconnect immediately clears HUD and cached level.
	v.remote.disconnect()
	v.Frame()
	if _, found := v.Find("电脑音量"); found || v.HasText("85%") || v.remote.volumeHUD.hasLevel {
		t.Fatalf("disconnect must immediately clear HUD: hasLevel=%v texts=%v", v.remote.volumeHUD.hasLevel, v.Texts())
	}
}

func TestAutoBlackoutProtectedWhileKeyboardOpen(t *testing.T) {
	// 1. OLEDAutoBlackout enabled + keyboard open (keyboardOpen=true, composerMode="keyboard"):
	//    even after 35s with no OnChange (e.g. third-party IME preedit), must NOT blackout.
	v := render(t, func(a *app) {
		a.prefs.OLEDAutoBlackout = true
	})
	v.click("展开键盘")
	if !v.remote.keyboardOpen.Peek() || v.remote.composerModeValue() != "keyboard" {
		t.Fatalf("expected keyboard open: open=%v mode=%s", v.remote.keyboardOpen.Peek(), v.remote.composerModeValue())
	}
	v.Advance(35 * time.Second)
	if v.remote.blackout {
		t.Fatal("autoBlackout must not trigger while keyboard is open")
	}
	if !v.remote.keyboardOpen.Peek() || v.remote.composerModeValue() != "keyboard" {
		t.Fatalf("keyboard should remain open after 35s: open=%v mode=%s", v.remote.keyboardOpen.Peek(), v.remote.composerModeValue())
	}

	// Closing keyboard refreshes lastActivity so screen does not blackout immediately on dismiss,
	// then cleanly blacks out after a full 30s of idle time.
	v.click("收起键盘")
	v.Advance(20 * time.Second)
	if v.remote.blackout {
		t.Fatal("autoBlackout triggered too early after dismissing keyboard (lastActivity not refreshed)")
	}
	v.Advance(15 * time.Second)
	if !v.remote.blackout {
		t.Fatal("expected autoBlackout after 35s idle in voice mode")
	}

	// 2. OLEDAutoBlackout enabled + composerMode=="keyboard" even when focus/keyboardOpen is false:
	//    still protected for 35s.
	v2 := render(t, func(a *app) {
		a.prefs.OLEDAutoBlackout = true
	})
	v2.remote.setComposerMode("keyboard", false)
	v2.Frame()
	if v2.remote.composerModeValue() != "keyboard" || v2.remote.keyboardOpen.Peek() {
		t.Fatalf("expected composerMode=keyboard with keyboardOpen=false: mode=%s open=%v",
			v2.remote.composerModeValue(), v2.remote.keyboardOpen.Peek())
	}
	v2.Advance(35 * time.Second)
	if v2.remote.blackout {
		t.Fatal("autoBlackout must not trigger while composerMode is keyboard")
	}

	// 3. Normal idle in voice mode still triggers autoBlackout after 30s.
	v3 := render(t, func(a *app) {
		a.prefs.OLEDAutoBlackout = true
	})
	v3.Advance(31 * time.Second)
	if !v3.remote.blackout {
		t.Fatal("expected autoBlackout to trigger in idle voice mode after 31s")
	}
}

func TestDynamicIslandPortraitAndDeviceRegressions(t *testing.T) {
	// 1. iPhone 17 portrait (402x874, SafeArea Top:59, Bottom:34, Left:0, Right:0).
	v := render(t, func(a *app) {
		a.info.HostName = "Studio Mac"
		a.remoteEnabled = true
		a.remoteAccessibility = true
		a.recent = []string{"https://example.org/m#" + code}
		a.hostsMeta = map[string]recentHost{
			"https://example.org/m#" + code: {HostName: "Studio Mac", OS: "macos", ConnectedIP: "192.168.1.10"},
		}
	})
	v.Resize(402, 874)
	v.SetInsets(59, 0, 34, 0)
	v.Frame()
	v.message(availableScreen)
	v.Frame()
	// Fresh connect auto-opens pure screen mode; exit once to verify pure trackpad home safe areas.
	v.click("返回触控板")
	v.Frame()

	// Top header controls must clear 59pt Dynamic Island with comfortable breathing room.
	for _, label := range []string{"已连接 · Studio Mac", "进入桌面模式", "跨端剪贴板", "静音", "设置"} {
		r := v.bounds(label)
		if r.Y < 59 {
			t.Fatalf("iPhone 17 portrait top control %q collided with 59pt Dynamic Island: %+v", label, r)
		}
		if r.Y > 82 {
			t.Fatalf("iPhone 17 portrait top control %q pushed too far down: %+v", label, r)
		}
	}
	headerBottom := v.bounds("设置").Y + v.bounds("设置").H

	// Bottom composer controls must clear 34pt Home Indicator.
	for _, label := range []string{"轻点说话", "回车"} {
		r := v.bounds(label)
		if r.Y+r.H > 874-34+0.5 {
			t.Fatalf("iPhone 17 portrait bottom control %q collided with 34pt Home Indicator: %+v", label, r)
		}
	}

	// Host switcher dropdown sits below header (and Dynamic Island) and above Home Indicator.
	v.click("已连接 · Studio Mac")
	dropdown := v.bounds("设备切换弹窗")
	if dropdown.Y < headerBottom-0.5 || dropdown.Y+dropdown.H > 874-34+0.5 {
		t.Fatalf("iPhone 17 portrait host dropdown violated safe area: headerBottom=%.1f dropdown=%+v", headerBottom, dropdown)
	}
	v.click("收起设备列表")

	// Clipboard banner must sit below 59pt Dynamic Island AND below header (not hardcoded Top:54).
	receiveJSON(t, v.remote, `{"type":"clipboard-sync","mode":"smart","autoWrite":false,"id":"di-port","sha256":"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb","text":"portrait clip","preview":"portrait clip","originName":"Studio Mac","originPlatform":"macos","createdAtMs":1700000002,"byteLen":13}`)
	v.Frame()
	banner := v.bounds("剪贴板横幅")
	if banner.Y < 59 || banner.Y < headerBottom-0.5 {
		t.Fatalf("iPhone 17 portrait clipboard banner collided with Dynamic Island or header: headerBottom=%.1f banner=%+v", headerBottom, banner)
	}
	v.click("关闭剪贴板横幅")

	// Clipboard sheet must clear both 59pt top and 34pt Home Indicator.
	v.click("跨端剪贴板")
	sheet := v.bounds("剪贴板面板")
	if sheet.Y < 59 || sheet.Y+sheet.H > 874-34+0.5 {
		t.Fatalf("iPhone 17 portrait clipboard sheet violated safe area: %+v", sheet)
	}
	v.click("关闭剪贴板面板")

	// Volume HUD must clear 59pt Dynamic Island.
	if !v.remote.handleVolumeKey("volume-up") {
		t.Fatal("expected volume-up handled")
	}
	v.Frame()
	hud := v.bounds("电脑音量")
	if hud.Y < 59 {
		t.Fatalf("iPhone 17 portrait volume HUD collided with Dynamic Island: %+v", hud)
	}

	// Tapping 看桌面 enters portrait pure screen mode directly, clearing Dynamic Island + Home Indicator.
	v.click("进入桌面模式")
	v.message(`{"type":"screen-state","available":true,"permission":true,"active":true,"width":1280,"height":800,"fps":60,"tier":3,"codec":"hevc","zoom":2.2,"follow":true}`)
	v.Frame()
	fsTop := v.bounds("全屏顶栏")
	fsStage := v.bounds("桌面画面")
	fsDeck := v.bounds("全屏下控区")
	fsZoom := v.bounds("还原")
	fsRatio := v.bounds("适应")
	if fsTop.Y < 59 || fsZoom.Y < 59 || fsRatio.Y < 59 || fsStage.Y < fsTop.Y+fsTop.H-0.5 || fsDeck.Y+fsDeck.H > 874-34+0.5 {
		t.Fatalf("iPhone 17 portrait pure screen violated safe area: top=%+v stage=%+v deck=%+v", fsTop, fsStage, fsDeck)
	}
	v.click("返回触控板")

	// Settings page & IME section clear Dynamic Island.
	v.click("设置")
	backBtn := v.bounds("返回")
	if backBtn.Y < 59 {
		t.Fatalf("iPhone 17 settings back button collided with Dynamic Island: %+v", backBtn)
	}
	if !v.HasText("系统语音输入法") || !v.HasText("输入法算力主机") {
		t.Fatalf("expected IME settings visible on iPhone 17, got %v", v.Texts())
	}
	v.click("返回")

	// 2. iPhone SE portrait (375x667, SafeArea Top:20, Bottom:0): no wasted Dynamic Island whitespace.
	v.Resize(375, 667)
	v.SetInsets(20, 0, 0, 0)
	v.Frame()
	seSettings := v.bounds("设置")
	if seSettings.Y < 20 || seSettings.Y > 36 {
		t.Fatalf("iPhone SE header should sit compactly below 20pt status bar (not 59pt), got %+v", seSettings)
	}
	seVoice := v.bounds("轻点说话")
	if seVoice.Y+seVoice.H > 667.5 || seVoice.Y+seVoice.H < 640 {
		t.Fatalf("iPhone SE bottom voice button should use full height without excess bottom inset, got %+v", seVoice)
	}

	// 3. iPad portrait (744x1133, SafeArea Top:24, Bottom:20): clean header, centered bounded sheet.
	v.Resize(744, 1133)
	v.SetInsets(24, 0, 20, 0)
	v.Frame()
	ipadSettings := v.bounds("设置")
	if ipadSettings.Y < 24 || ipadSettings.Y > 44 {
		t.Fatalf("iPad portrait header placement regressed: %+v", ipadSettings)
	}
	v.click("跨端剪贴板")
	ipadSheet := v.bounds("剪贴板面板")
	if ipadSheet.Y < 24 || ipadSheet.Y+ipadSheet.H > 1133-20+0.5 || ipadSheet.W > 561 {
		t.Fatalf("iPad portrait clipboard sheet layout wrong: %+v", ipadSheet)
	}
	v.click("关闭剪贴板面板")
}

func TestPortraitDesktopRightEdgeScrollUI(t *testing.T) {
	v := render(t, nil)
	v.Resize(402, 874)
	v.SetInsets(59, 0, 34, 0)
	v.Frame()
	v.message(availableScreen)
	v.message(`{"type":"screen-state","available":true,"permission":true,"active":true,"width":1920,"height":1200,"fps":60,"tier":3,"codec":"hevc","zoom":1,"follow":false}`)
	v.Frame()

	stage := v.bounds("桌面画面")

	// 1. Vertical drag along right edge of portrait desktop emits scroll ("s") without moving cursor ("m").
	v.messages = nil
	rightX := stage.X + stage.W - 14
	startY := stage.Y + stage.H*0.35
	v.FingerDown(ui.Point{X: rightX, Y: startY})
	v.FingerMove(ui.Point{X: rightX, Y: startY + 24})
	v.Advance(16 * time.Millisecond)
	v.FingerMove(ui.Point{X: rightX, Y: startY + 56})
	v.Advance(16 * time.Millisecond)
	if !v.remote.pad.edgeScrolling() {
		t.Fatal("expected portrait desktop right-edge drag to engage edgeScrolling")
	}
	v.FingerUp(ui.Point{X: rightX, Y: startY + 56})
	v.Frame()

	var scrollCount, moveCount int
	for _, msg := range v.messages {
		switch msg.Type {
		case "s":
			scrollCount++
		case "m":
			moveCount++
		}
	}
	if scrollCount == 0 || moveCount != 0 {
		t.Fatalf("portrait right-edge scroll expected only 's' commands, got scroll=%d move=%d msgs=%+v", scrollCount, moveCount, v.messages)
	}

	// 2. Center single-finger drag still moves cursor normally ("m").
	v.messages = nil
	cx, cy := stage.X+stage.W*0.5, stage.Y+stage.H*0.5
	v.FingerDown(ui.Point{X: cx, Y: cy})
	v.FingerMove(ui.Point{X: cx + 24, Y: cy})
	v.Advance(16 * time.Millisecond)
	v.FingerUp(ui.Point{X: cx + 24, Y: cy})
	v.Frame()
	if v.last().Type != "m" || v.last().DX <= 0 {
		t.Fatalf("center single-finger drag must still move cursor, got %+v", v.messages)
	}

	// 3. Left-handed mode mirrors edge scroll to the left edge of the portrait desktop stage.
	v.remote.prefs.FullscreenMirrorHand = true
	v.remote.refresh()
	v.Frame()
	v.messages = nil
	leftX := stage.X + 14
	v.FingerDown(ui.Point{X: leftX, Y: startY})
	v.FingerMove(ui.Point{X: leftX, Y: startY + 32})
	v.Advance(16 * time.Millisecond)
	v.FingerUp(ui.Point{X: leftX, Y: startY + 32})
	v.Frame()
	if v.last().Type != "s" {
		t.Fatalf("left-handed mirror expected scroll from left edge, got %+v", v.messages)
	}
}

func TestIPadLandscapeDesktopRightEdgeScrollUI(t *testing.T) {
	countEvents := func(msgs []command) (scrollCount, moveCount int) {
		for _, msg := range msgs {
			switch msg.Type {
			case "s":
				scrollCount++
			case "m":
				moveCount++
			}
		}
		return scrollCount, moveCount
	}

	// 1. iPad landscape (1133x744, side-rail layout): vertical drag along the right edge
	// of "桌面画面" (immediately left of "侧边控轨") engages edgeScrolling, emits only "s",
	// and never activates the virtual trackpad.
	v := render(t, func(remote *app) {
		remote.desktop.tabletKnown = true
		remote.desktop.tablet = true
	})
	v.Resize(1133, 744)
	v.SetInsets(24, 0, 20, 0)
	v.Frame()
	v.message(availableScreen)
	v.message(`{"type":"screen-state","available":true,"permission":true,"active":true,"width":1920,"height":1200,"fps":60,"tier":3,"codec":"hevc","zoom":1,"follow":false}`)
	v.Frame()

	stage := v.bounds("桌面画面")
	rail := v.bounds("侧边控轨")
	if rail.W <= 0 || rail.X < stage.X+stage.W-0.5 {
		t.Fatalf("expected iPad landscape side rail on the right of stage, stage=%+v rail=%+v", stage, rail)
	}

	v.messages = nil
	rightX := stage.X + stage.W - 14
	startY := stage.Y + stage.H*0.35
	v.FingerDown(ui.Point{X: rightX, Y: startY})
	v.FingerMove(ui.Point{X: rightX, Y: startY + 24})
	v.Advance(16 * time.Millisecond)
	v.FingerMove(ui.Point{X: rightX, Y: startY + 56})
	v.Advance(16 * time.Millisecond)
	if !v.remote.pad.edgeScrolling() {
		t.Fatal("expected iPad landscape right-edge drag to engage edgeScrolling")
	}
	if v.remote.desktop.vpad.phase != vpadIdle || v.remote.desktop.vpad.alpha != 0 {
		t.Fatalf("iPad landscape right-edge scroll must not activate vpad: phase=%v alpha=%v",
			v.remote.desktop.vpad.phase, v.remote.desktop.vpad.alpha)
	}
	v.FingerUp(ui.Point{X: rightX, Y: startY + 56})
	v.Frame()

	scrollCount, moveCount := countEvents(v.messages)
	if scrollCount == 0 || moveCount != 0 {
		t.Fatalf("iPad landscape right-edge scroll expected only 's' commands, got scroll=%d move=%d msgs=%+v", scrollCount, moveCount, v.messages)
	}

	// 2. iPad landscape zoomed state (viewScale = 2.2): right-edge vertical drag still
	// reliably emits remote "s" commands instead of deadlocking scroll.
	v.remote.desktop.viewScale = 2.2
	v.remote.refresh()
	v.Frame()
	v.messages = nil
	v.FingerDown(ui.Point{X: rightX, Y: startY})
	v.FingerMove(ui.Point{X: rightX, Y: startY + 24})
	v.Advance(16 * time.Millisecond)
	v.FingerMove(ui.Point{X: rightX, Y: startY + 56})
	v.Advance(16 * time.Millisecond)
	if !v.remote.pad.edgeScrolling() {
		t.Fatal("expected zoomed iPad landscape right-edge drag to engage edgeScrolling")
	}
	v.FingerUp(ui.Point{X: rightX, Y: startY + 56})
	v.Frame()

	scrollCount, moveCount = countEvents(v.messages)
	if scrollCount == 0 || moveCount != 0 {
		t.Fatalf("zoomed iPad landscape right-edge scroll expected only 's' commands, got scroll=%d move=%d msgs=%+v", scrollCount, moveCount, v.messages)
	}

	// 3. iPad landscape with left-handed mirror enabled: side rail moves to the left and
	// the left edge of "桌面画面" triggers edge scrolling.
	v.remote.desktop.viewScale = 1
	v.remote.prefs.FullscreenMirrorHand = true
	v.remote.refresh()
	v.Frame()

	stage = v.bounds("桌面画面")
	rail = v.bounds("侧边控轨")
	if rail.W <= 0 || rail.X+rail.W > stage.X+0.5 {
		t.Fatalf("expected mirrored iPad landscape side rail on the left of stage, stage=%+v rail=%+v", stage, rail)
	}

	v.messages = nil
	leftX := stage.X + 14
	v.FingerDown(ui.Point{X: leftX, Y: startY})
	v.FingerMove(ui.Point{X: leftX, Y: startY + 24})
	v.Advance(16 * time.Millisecond)
	v.FingerMove(ui.Point{X: leftX, Y: startY + 56})
	v.Advance(16 * time.Millisecond)
	if !v.remote.pad.edgeScrolling() {
		t.Fatal("expected mirrored iPad landscape left-edge drag to engage edgeScrolling")
	}
	v.FingerUp(ui.Point{X: leftX, Y: startY + 56})
	v.Frame()

	scrollCount, moveCount = countEvents(v.messages)
	if scrollCount == 0 || moveCount != 0 {
		t.Fatalf("mirrored iPad landscape left-edge scroll expected only 's' commands, got scroll=%d move=%d msgs=%+v", scrollCount, moveCount, v.messages)
	}

	// 4. iPhone landscape (874x402, non-tablet): edge scroll stays disabled (no regression).
	phone := render(t, func(remote *app) {
		remote.desktop.tabletKnown = true
		remote.desktop.tablet = false
	})
	phone.Resize(874, 402)
	phone.SetInsets(0, 59, 21, 59)
	phone.Frame()
	phone.message(availableScreen)
	phone.message(`{"type":"screen-state","available":true,"permission":true,"active":true,"width":1920,"height":1200,"fps":60,"tier":3,"codec":"hevc","zoom":1,"follow":false}`)
	phone.Frame()

	phoneStage := phone.bounds("桌面画面")
	phone.messages = nil
	pRightX := phoneStage.X + phoneStage.W - 14
	pStartY := phoneStage.Y + phoneStage.H*0.35
	phone.FingerDown(ui.Point{X: pRightX, Y: pStartY})
	phone.FingerMove(ui.Point{X: pRightX, Y: pStartY + 24})
	phone.Advance(16 * time.Millisecond)
	phone.FingerMove(ui.Point{X: pRightX, Y: pStartY + 56})
	phone.Advance(16 * time.Millisecond)
	if phone.remote.pad.edgeScrolling() {
		t.Fatal("expected iPhone landscape desktop mode to keep edge scrolling disabled")
	}
	phone.FingerUp(ui.Point{X: pRightX, Y: pStartY + 56})
	phone.Frame()

	scrollCount, moveCount = countEvents(phone.messages)
	if scrollCount != 0 || moveCount == 0 {
		t.Fatalf("iPhone landscape right-edge drag expected cursor moves only (no edge scroll), got scroll=%d move=%d msgs=%+v", scrollCount, moveCount, phone.messages)
	}
}

func TestPortraitDesktopEdgeScrollParityAndVpadIsolationUI(t *testing.T) {
	sumScroll := func(msgs []command) (total float64, moveCount int) {
		for _, m := range msgs {
			switch m.Type {
			case "s":
				total += m.DY
			case "m":
				moveCount++
			}
		}
		return total, moveCount
	}

	runEdgeFlick := func(v *harness, start ui.Point) (dragTotal, finalTotal float64, moves int) {
		v.messages = nil
		v.FingerDown(start)
		// Include realistic one-handed thumb-arc initial roll (-2.4, +1.4) + sweep.
		offsets := []ui.Point{
			{X: -2.4, Y: 1.4},
			{X: -5.2, Y: 4.6},
			{X: -7.5, Y: 18},
			{X: -9.5, Y: 32},
			{X: -11.0, Y: 46},
			{X: -12.5, Y: 60},
			{X: -13.5, Y: 74},
			{X: -14.5, Y: 88},
			{X: -15.0, Y: 100},
		}
		lastPt := start
		for _, off := range offsets {
			v.Advance(16 * time.Millisecond)
			lastPt = ui.Point{X: start.X + off.X, Y: start.Y + off.Y}
			v.FingerMove(lastPt)
		}
		dragTotal, moves = sumScroll(v.messages)
		v.FingerUp(lastPt)
		// Advance OnFrame loop so scroll inertia runs to completion.
		for range 30 {
			v.Advance(16 * time.Millisecond)
		}
		finalTotal, movesAfter := sumScroll(v.messages)
		return dragTotal, finalTotal, moves + movesAfter
	}

	// 1. Measure traditional trackpad baseline in portrait viewport.
	tpView := render(t, nil)
	tpView.Resize(402, 874)
	tpView.SetInsets(59, 0, 34, 0)
	tpView.Frame()
	tpArea := tpView.bounds("触控板")
	tpStart := ui.Point{X: tpArea.X + tpArea.W - 14, Y: tpArea.Y + tpArea.H*0.25}
	tpDrag, tpFinal, tpMoves := runEdgeFlick(tpView, tpStart)
	if tpMoves != 0 || tpDrag != 100 || tpFinal <= tpDrag {
		t.Fatalf("trackpad baseline unexpected: drag=%v final=%v moves=%d", tpDrag, tpFinal, tpMoves)
	}

	// 2. Measure portrait desktop mode in the same viewport, starting 38pt inside
	// right edge (verifying comfortable 44pt hit zone + vpad isolation).
	dpView := render(t, nil)
	dpView.Resize(402, 874)
	dpView.SetInsets(59, 0, 34, 0)
	dpView.Frame()
	dpView.message(availableScreen)
	dpView.message(`{"type":"screen-state","available":true,"permission":true,"active":true,"width":1920,"height":1200,"fps":60,"tier":3,"codec":"hevc","zoom":1,"follow":false}`)
	dpView.Frame()

	stage := dpView.bounds("桌面画面")
	dpStart := ui.Point{X: stage.X + stage.W - 38, Y: stage.Y + stage.H*0.25}
	dpDrag, dpFinal, dpMoves := runEdgeFlick(dpView, dpStart)
	if dpMoves != 0 {
		t.Fatalf("portrait desktop right-edge thumb arc emitted %d mouse moves (want 0)", dpMoves)
	}
	if dpDrag != tpDrag || dpFinal != tpFinal {
		t.Fatalf("portrait desktop scroll parity mismatch vs trackpad: desktop=(drag=%v, final=%v) trackpad=(drag=%v, final=%v)", dpDrag, dpFinal, tpDrag, tpFinal)
	}
	if dpView.remote.desktop.vpad.phase != vpadIdle || dpView.remote.desktop.vpad.alpha != 0 || dpView.remote.desktop.vpad.introMoves != 0 {
		t.Fatalf("right-edge scroll must not activate virtual trackpad: phase=%v alpha=%v introMoves=%d",
			dpView.remote.desktop.vpad.phase, dpView.remote.desktop.vpad.alpha, dpView.remote.desktop.vpad.introMoves)
	}

	// 3. Center swipe activates virtual trackpad intro & moves cursor; then an
	// immediate right-edge press while vpad is lingering dismisses vpad cleanly.
	dpView.messages = nil
	cx, cy := stage.X+stage.W*0.5, stage.Y+stage.H*0.5
	dpView.FingerDown(ui.Point{X: cx, Y: cy})
	dpView.Advance(16 * time.Millisecond)
	dpView.FingerMove(ui.Point{X: cx + 28, Y: cy})
	dpView.Advance(40 * time.Millisecond)
	dpView.FingerUp(ui.Point{X: cx + 28, Y: cy})
	dpView.Frame()
	if dpView.last().Type != "m" || dpView.remote.desktop.vpad.phase != vpadLinger {
		t.Fatalf("expected center move + lingering vpad before edge press, last=%+v phase=%v", dpView.last(), dpView.remote.desktop.vpad.phase)
	}
	dpView.FingerDown(dpStart)
	if dpView.remote.desktop.vpad.phase != vpadIdle || dpView.remote.desktop.vpad.alpha != 0 {
		t.Fatalf("right-edge press must immediately dismiss lingering vpad, got phase=%v alpha=%v",
			dpView.remote.desktop.vpad.phase, dpView.remote.desktop.vpad.alpha)
	}
	dpView.FingerUp(dpStart)
	dpView.Frame()
}

func TestHostListMinimalVersionAndCompatBadges(t *testing.T) {
	linkOK := "https://example.org/m#" + strings.Repeat("a", 32)
	linkOff := "https://example.org/m#" + strings.Repeat("b", 32)
	linkOld := "https://example.org/m#" + strings.Repeat("c", 32)
	linkReady := "https://example.org/m#" + strings.Repeat("d", 32)
	linkMob := "https://example.org/m#" + strings.Repeat("e", 32)
	tr, fa := true, false

	// 1. Compatible host card stays clean: shows "在线 · 2 ms · v0.3.202" with zero extra badges.
	cleanView := render(t, func(remote *app) {
		remote.connected = false
		remote.recent = []string{linkOK}
		remote.hostsMeta = map[string]recentHost{
			linkOK: {HostName: "CleanMac", OS: "macos", ConnectedIP: "10.0.1.2"},
		}
		remote.found = map[string]hostRoute{
			linkOK: {
				online:  true,
				latency: 2 * time.Millisecond,
				hasInfo: true,
				info:    pingInfo{OK: true, Version: "0.3.202", ProtocolVersion: 2, RemoteEnabled: &tr},
			},
		}
	})
	if !cleanView.HasText("在线 · 2 ms · v0.3.202") {
		t.Fatalf("expected clean version status line, got %v", cleanView.Texts())
	}
	for _, badge := range []string{"远控未开", "需更新手机", "需更新电脑", "待重启更新"} {
		if cleanView.HasText(badge) {
			t.Fatalf("compatible host card must not show badge %q: %v", badge, cleanView.Texts())
		}
	}

	// 2. Non-OK hosts show the exact restrained micro-badge on home cards.
	badgeView := render(t, func(remote *app) {
		remote.connected = false
		remote.recent = []string{linkOff, linkOld, linkReady, linkMob}
		remote.hostsMeta = map[string]recentHost{
			linkOff:   {HostName: "NoRemoteMac", OS: "macos", ConnectedIP: "10.0.1.3"},
			linkOld:   {HostName: "OldProtoMac", OS: "macos", ConnectedIP: "10.0.1.4"},
			linkReady: {HostName: "ReadyMac", OS: "macos", ConnectedIP: "10.0.1.5"},
			linkMob:   {HostName: "NewHostMac", OS: "macos", ConnectedIP: "10.0.1.6"},
		}
		remote.found = map[string]hostRoute{
			linkOff:   {online: true, latency: 3 * time.Millisecond, hasInfo: true, info: pingInfo{OK: true, Version: "0.3.202", ProtocolVersion: 2, RemoteEnabled: &fa}},
			linkOld:   {online: true, latency: 4 * time.Millisecond, hasInfo: true, info: pingInfo{OK: true, Version: "0.3.100", ProtocolVersion: 1, RemoteEnabled: &tr}},
			linkReady: {online: true, latency: 5 * time.Millisecond, hasInfo: true, info: pingInfo{OK: true, Version: "0.3.202", ProtocolVersion: 2, RemoteEnabled: &tr, UpdateReadyVersion: "0.3.203"}},
			linkMob:   {online: true, latency: 6 * time.Millisecond, hasInfo: true, info: pingInfo{OK: true, Version: "9.0.0", ProtocolVersion: 2, RemoteEnabled: &tr, MinMobileVersion: "9.0.0"}},
		}
	})
	for _, want := range []string{"在线 · 3 ms · v0.3.202", "远控未开", "需更新电脑", "待重启更新", "需更新手机"} {
		if !badgeView.HasText(want) {
			t.Fatalf("expected home device list to contain %q, got %v", want, badgeView.Texts())
		}
	}

	// 3. Connected host switcher dropdown shows version status + compat badge.
	menuView := render(t, func(remote *app) {
		remote.connected = true
		remote.room = pairing{origin: "https://example.org", code: strings.Repeat("d", 32)}
		remote.info = event{Type: "host-info", HostName: "ReadyMac", AppVersion: "0.3.202", ProtocolVersion: "2", UpdateReadyVersion: "0.3.203"}
		remote.recent = []string{linkReady}
		remote.hostsMeta = map[string]recentHost{
			linkReady: {HostName: "ReadyMac", OS: "macos", ConnectedIP: "10.0.1.5", AppVersion: "0.3.202", ProtocolVersion: 2, UpdateReadyVersion: "0.3.203"},
		}
		remote.found = map[string]hostRoute{
			linkReady: {online: true, latency: 2 * time.Millisecond, hasInfo: true, info: pingInfo{OK: true, Version: "0.3.202", ProtocolVersion: 2, RemoteEnabled: &tr, UpdateReadyVersion: "0.3.203"}},
		}
	})
	menuView.click("已连接 · ReadyMac")
	menuView.Advance(200 * time.Millisecond)
	menuView.Frame()
	if !menuView.HasText("在线 · 2 ms · v0.3.202") || !menuView.HasText("待重启更新") {
		t.Fatalf("expected host dropdown to show version and update-ready badge, got %v", menuView.Texts())
	}
}
