package mobileapp

import (
	"encoding/binary"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func TestComposerContinuousInput(t *testing.T) {
	v := render(t, nil)
	a := v.remote
	v.click("展开键盘")
	editor := a.editor
	check := func(draft string, count int) {
		t.Helper()
		v.Frame()
		active, _ := v.TextInputActive()
		if !active || !v.Focused("文字") || !a.keyboardOpen.Peek() || a.editor != editor || a.text.Peek() != draft || len(v.messages) != count {
			t.Fatalf("active=%v focus=%v open=%v editor=%p want=%p text=%q commands=%+v", active, v.Focused("文字"), a.keyboardOpen.Peek(), a.editor, editor, a.text.Peek(), v.messages)
		}
	}
	v.Type("你好")
	check("你好", 0)
	v.click("⌘")
	v.Type("K")
	check("你好", 3)
	if v.messages[0].Type != "modifiers" || !slices.Equal(v.messages[0].Modifiers, []string{"cmd"}) || v.messages[0].Mode != "once" || !v.messages[0].Lease ||
		v.messages[1].Key != "k" || !slices.Equal(v.messages[1].Modifiers, []string{"cmd"}) ||
		v.messages[2].Type != "modifiers" || len(v.messages[2].Modifiers) != 0 {
		t.Fatal(v.messages)
	}
	v.click("⇧")
	v.click("←")
	check("你好", 6)
	if v.messages[3].Type != "modifiers" || !slices.Equal(v.messages[3].Modifiers, []string{"shift"}) ||
		v.messages[4].Key != "left" || !slices.Equal(v.messages[4].Modifiers, []string{"shift"}) ||
		v.messages[5].Type != "modifiers" || len(v.messages[5].Modifiers) != 0 {
		t.Fatal(v.messages)
	}
	editor.SetTextSelection(1, 1)
	v.SetClipboard("们")
	v.click("粘贴")
	v.Type("都")
	check("你们都好", 6)
	v.click("传图或文件")
	check("你们都好", 6)
	v.click("关闭")
	v.click("发送")
	check("", 7)
	if v.last().Text != "你们都好" {
		t.Fatal(v.last())
	}
	v.click("⌥")
	v.click("回车")
	check("", 10)
	if v.messages[7].Type != "modifiers" || !slices.Equal(v.messages[7].Modifiers, []string{"opt"}) ||
		v.messages[8].Key != "enter" || !slices.Equal(v.messages[8].Modifiers, []string{"opt"}) ||
		v.messages[9].Type != "modifiers" || len(v.messages[9].Modifiers) != 0 {
		t.Fatal(v.messages)
	}
	pos := v.bounds("⌫").Center()
	v.FingerDown(pos)
	v.Advance(keyRepeatDelay + time.Millisecond)
	v.FingerUp(pos)
	check("", 12)
	for _, msg := range v.messages[10:] {
		if msg.Key != "backspace" {
			t.Fatal(msg)
		}
	}
	v.Type("草稿")
	v.click("切换语音")
	if active, _ := v.TextInputActive(); active || v.Focused("文字") || a.keyboardOpen.Peek() || a.composerModeValue() != "voice" || a.text.Peek() != "草稿" || len(v.messages) != 12 {
		t.Fatalf("switching to voice should blur, retain draft, and not start dictation: mode=%s text=%q msgs=%+v", a.composerModeValue(), a.text.Peek(), v.messages)
	}
	v.click("轻点说话")
	if v.last().Action != "start" || len(v.messages) != 13 {
		t.Fatal(v.last())
	}
	v.Advance(200 * time.Millisecond)
	v.click("取消听写")
	if v.last().Action != "cancel" || len(v.messages) != 14 {
		t.Fatal(v.last())
	}
	v.click("展开键盘")
	editor = a.editor
	check("草稿", 14)
	v.tap(v.bounds("触控板").Center())
	v.Advance(350 * time.Millisecond)
	v.Type("！")
	check("草稿！", 15)
	if v.last().Type != "mouse-click" || a.tools != "" {
		t.Fatal(v.last(), a.tools)
	}
	v.click("收起键盘")
	if active, _ := v.TextInputActive(); active || v.Focused("文字") || a.keyboardOpen.Peek() || a.composerModeValue() != "voice" || a.text.Peek() != "草稿！" {
		t.Fatalf("dismiss should return to voice, blur, and retain draft: mode=%s open=%v text=%q", a.composerModeValue(), a.keyboardOpen.Peek(), a.text.Peek())
	}
	v.click("展开键盘")
	editor = a.editor
	check("草稿！", 15)
	v.SetInsets(48, 0, 310, 0)
	v.Frame()
	v.SetInsets(48, 0, 32, 0)
	v.Frame()
	if a.keyboardOpen.Peek() || v.Focused("文字") || a.composerModeValue() != "voice" || a.text.Peek() != "草稿！" {
		t.Fatalf("IME dismissal should return to voice, blur, and retain draft: mode=%s open=%v text=%q", a.composerModeValue(), a.keyboardOpen.Peek(), a.text.Peek())
	}
	v.click("展开键盘")
	editor = a.editor
	check("草稿！", 15)
}

func TestComposerIMETransientBlurDebounce(t *testing.T) {
	v := render(t, nil)
	a := v.remote
	if a.keyboardBlurDebounce != defaultKeyboardBlurDebounce {
		t.Fatalf("expected default blur debounce %v, got %v", defaultKeyboardBlurDebounce, a.keyboardBlurDebounce)
	}

	// 1. Third-party IME switch: focus true -> false -> 40ms later true.
	// Must NOT flicker, collapse to voice, or destroy/recreate the editor.
	v.click("展开键盘")
	editor := a.editor
	if editor == nil || !v.Focused("文字") || a.composerModeValue() != "keyboard" || !a.keyboardOpen.Peek() {
		t.Fatalf("keyboard did not open cleanly: editor=%p focus=%v mode=%s open=%v", editor, v.Focused("文字"), a.composerModeValue(), a.keyboardOpen.Peek())
	}
	v.Type("你好")
	v.Frame()

	v.SetFocused(false)
	v.Advance(40 * time.Millisecond)
	if a.composerModeValue() != "keyboard" || !a.keyboardOpen.Peek() || a.editor != editor {
		t.Fatalf("40ms transient blur collapsed or rebuilt keyboard: mode=%s open=%v editor=%p want=%p",
			a.composerModeValue(), a.keyboardOpen.Peek(), a.editor, editor)
	}

	v.SetFocused(true)
	v.Advance(200 * time.Millisecond)
	if a.composerModeValue() != "keyboard" || !a.keyboardOpen.Peek() || !v.Focused("文字") || a.editor != editor {
		t.Fatalf("focus recovery within 120ms must keep exact editor mounted: mode=%s open=%v focus=%v editor=%p want=%p",
			a.composerModeValue(), a.keyboardOpen.Peek(), v.Focused("文字"), a.editor, editor)
	}
	v.Type("世界")
	v.Frame()
	if a.text.Peek() != "你好世界" || a.editor != editor {
		t.Fatalf("expected continuous typing after IME switch without rebuild: text=%q editor=%p want=%p", a.text.Peek(), a.editor, editor)
	}

	// 2. Sustained external blur exceeding 120ms cleanly returns to voice and retains draft.
	v.SetFocused(false)
	v.Advance(80 * time.Millisecond)
	if a.composerModeValue() != "keyboard" || !a.keyboardOpen.Peek() || a.editor != editor {
		t.Fatalf("blur should not collapse before 120ms: mode=%s open=%v editor=%p want=%p",
			a.composerModeValue(), a.keyboardOpen.Peek(), a.editor, editor)
	}
	v.Advance(50 * time.Millisecond)
	if a.composerModeValue() != "voice" || a.keyboardOpen.Peek() || v.Focused("文字") || a.text.Peek() != "你好世界" {
		t.Fatalf("sustained blur >120ms must collapse cleanly to voice: mode=%s open=%v focus=%v text=%q",
			a.composerModeValue(), a.keyboardOpen.Peek(), v.Focused("文字"), a.text.Peek())
	}
	v.SetFocused(true)
	v.Frame()

	// 3. Window OnBlur transient recovery (<120ms) keeps editor alive; sustained (>120ms) collapses.
	v.click("展开键盘")
	editor = a.editor
	a.handleWindowBlur()
	v.Advance(40 * time.Millisecond)
	if a.composerModeValue() != "keyboard" || !a.keyboardOpen.Peek() || a.editor != editor {
		t.Fatalf("transient window blur collapsed prematurely: mode=%s open=%v editor=%p want=%p",
			a.composerModeValue(), a.keyboardOpen.Peek(), a.editor, editor)
	}
	a.handleWindowFocus()
	v.Advance(200 * time.Millisecond)
	if a.composerModeValue() != "keyboard" || !a.keyboardOpen.Peek() || a.editor != editor {
		t.Fatalf("window focus recovery must cancel blur dismissal: mode=%s open=%v editor=%p want=%p",
			a.composerModeValue(), a.keyboardOpen.Peek(), a.editor, editor)
	}
	a.handleWindowBlur()
	v.Advance(defaultKeyboardBlurDebounce + 10*time.Millisecond)
	if a.composerModeValue() != "voice" || a.keyboardOpen.Peek() || a.text.Peek() != "你好世界" {
		t.Fatalf("sustained window blur >120ms must dismiss keyboard: mode=%s open=%v text=%q",
			a.composerModeValue(), a.keyboardOpen.Peek(), a.text.Peek())
	}

	// 4. Explicit user actions still dismiss in 0ms with zero delay.
	v.click("展开键盘")
	v.click("切换语音")
	if a.composerModeValue() != "voice" || a.keyboardOpen.Peek() || v.Focused("文字") {
		t.Fatalf("切换语音 must collapse in 0ms: mode=%s open=%v focus=%v",
			a.composerModeValue(), a.keyboardOpen.Peek(), v.Focused("文字"))
	}

	v.click("展开键盘")
	v.click("收起键盘")
	if a.composerModeValue() != "voice" || a.keyboardOpen.Peek() || v.Focused("文字") {
		t.Fatalf("收起键盘 must collapse in 0ms: mode=%s open=%v focus=%v",
			a.composerModeValue(), a.keyboardOpen.Peek(), v.Focused("文字"))
	}

	// Explicit dismiss during an active debounce window also collapses in 0ms.
	v.click("展开键盘")
	v.SetFocused(false)
	v.Advance(30 * time.Millisecond)
	v.click("收起键盘")
	if a.composerModeValue() != "voice" || a.keyboardOpen.Peek() || v.Focused("文字") {
		t.Fatalf("explicit dismiss during debounce must collapse in 0ms: mode=%s open=%v focus=%v",
			a.composerModeValue(), a.keyboardOpen.Peek(), v.Focused("文字"))
	}
	v.SetFocused(true)
	v.Frame()

	// 5. Keyboard activity (key input & paste) refreshes lastActivity.
	v.click("展开键盘")
	v.Advance(10 * time.Second)
	beforePaste := a.lastActivity
	v.SetClipboard("！")
	v.click("粘贴")
	if !a.lastActivity.After(beforePaste) {
		t.Fatalf("paste must refresh lastActivity: before=%v after=%v", beforePaste, a.lastActivity)
	}
	v.Advance(10 * time.Second)
	beforeKey := a.lastActivity
	v.Key(0, ui.KeyLeft)
	v.Frame()
	if !a.lastActivity.After(beforeKey) {
		t.Fatalf("OnTextKey must refresh lastActivity: before=%v after=%v", beforeKey, a.lastActivity)
	}
}

func TestComposerKeyboardPressAcrossFrames(t *testing.T) {
	v := render(t, nil)
	v.click("展开键盘")
	v.Type("草稿")
	v.feedback = nil
	pos := v.bounds("收起键盘").Center()
	v.FingerDown(pos)
	v.Advance(80 * time.Millisecond)
	if !v.Focused("文字") {
		t.Fatal("lost focus before release")
	}
	v.FingerUp(pos)
	v.Frame()
	if v.Focused("文字") || v.remote.keyboardOpen.Peek() || v.remote.composerModeValue() != "voice" || v.remote.text.Peek() != "草稿" || !slices.Equal(v.feedback, []string{"selection"}) {
		t.Fatal(v.Texts(), v.feedback)
	}
}

func TestComposerModifiedBackspace(t *testing.T) {
	v := render(t, nil)
	v.click("展开键盘")
	v.click("⌥")
	v.click("⌫")
	if len(v.messages) != 3 ||
		v.messages[0].Type != "modifiers" || !slices.Equal(v.messages[0].Modifiers, []string{"opt"}) ||
		v.messages[1].Key != "backspace" || !slices.Equal(v.messages[1].Modifiers, []string{"opt"}) ||
		v.messages[2].Type != "modifiers" || len(v.messages[2].Modifiers) != 0 ||
		v.remote.tools != "" || !v.Focused("文字") {
		t.Fatal(v.messages, v.remote.tools)
	}
	v.click("⌫")
	if v.last().Key != "backspace" || len(v.last().Modifiers) != 0 || v.remote.tools != "" {
		t.Fatal(v.last(), v.remote.tools)
	}
}

func TestComposerShortPad(t *testing.T) {
	v := render(t, func(a *app) { a.pad.directions = true; a.prefs.EdgeArrowsEnabled = true })
	v.click("展开键盘")
	v.SetInsets(48, 0, 456, 0)
	v.Frame()
	edge := func() ui.Point { r := v.bounds("触控板"); return ui.Point{X: r.Center().X, Y: r.Y + 6} }
	if r := v.bounds("触控板"); r.H >= 140 {
		t.Fatal(r)
	}
	v.tap(edge())
	v.Advance(350 * time.Millisecond)
	if v.last().Type != "mouse-click" || !v.remote.pad.directions {
		t.Fatal(v.messages)
	}
	v.click("收起键盘")
	v.SetInsets(48, 0, 32, 0)
	v.Frame()
	v.tap(edge())
	if v.last().Key != "up" {
		t.Fatal(v.messages)
	}
}

func TestComposerCompactLive(t *testing.T) {
	v := handsetDesktopView(t, false)
	v.Resize(375, 667)
	v.click("展开键盘")
	v.SetInsets(20, 0, 290, 0)
	for _, draft := range []string{"草稿", "一\n二\n三\n四"} {
		v.remote.text.Set(draft)
		v.Advance(100 * time.Millisecond)
		topBar, video, keys, field, send := v.bounds("全屏顶栏"), v.bounds("桌面画面"), v.bounds("⌘"), v.bounds("文字"), v.bounds("发送")
		if video.H < 120 || topBar.Y+topBar.H > video.Y+1 || video.Y+video.H > keys.Y+1 || keys.Y+keys.H > field.Y+1 || send.Y+send.H > 377 {
			t.Fatal(topBar, video, keys, field, send)
		}
		if _, found := v.Find("触控板"); found {
			t.Fatal("pure screen mode must not mount traditional trackpad")
		}
		if _, found := v.Find("跨端剪贴板"); found {
			t.Fatal("top bar clipboard button must hide while keyboard bar is open")
		}
	}
}

func TestComposerCompositionAndRetry(t *testing.T) {
	v := render(t, nil)
	v.click("展开键盘")
	v.Compose("ni", 2)
	v.Frame()
	v.click("发送")
	if len(v.messages) != 0 || !v.remote.editor.Composing() {
		t.Fatal(v.messages)
	}
	v.Type("你")
	v.Type(strings.Repeat("字", 512))
	v.remote.pad.send = func(c command) bool { return len(v.messages) == 0 && v.recorder.send(c) }
	v.click("发送")
	if len(v.messages) != 1 || len([]rune(v.last().Text)) != 512 || v.remote.text.Peek() != "字" {
		t.Fatal(v.messages, v.remote.text.Peek())
	}
}

func TestComposerTouchAndFullscreen(t *testing.T) {
	v := render(t, func(a *app) { a.desktop.state.Available = true })
	tap := func(label string) { v.tap(v.bounds(label).Center()) }
	tap("展开键盘")
	v.Type("甲")
	editor := v.remote.editor
	for _, name := range []string{"静音", "解除静音", "→", "Tab", "Esc"} {
		if name == "→" {
			v.Scroll(v.bounds("Tab").Center(), 100, 0)
			v.Advance(300 * time.Millisecond)
		}
		tap(name)
		if name == "→" && v.last().Key != "right" {
			t.Fatal("right arrow unreachable after scrolling", v.last())
		}
		if !v.Focused("文字") || editor != v.remote.editor {
			t.Fatal(name, v.Texts())
		}
	}
	field := v.bounds("文字")
	row := v.bounds("粘贴")
	for _, p := range []ui.Point{{X: field.Center().X, Y: row.Center().Y}, {X: field.X - 12, Y: row.Center().Y}, {X: field.X, Y: field.Y - 4}, v.bounds("触控板").Center()} {
		v.tap(p)
		if !v.Focused("文字") {
			t.Fatal("lost focus at", p)
		}
	}
	// Tapping 进入桌面模式 enters pure screen mode directly and dismisses the previous keyboard cleanly.
	tap("进入桌面模式")
	if !v.remote.desktop.open || v.remote.keyboardOpen.Peek() {
		t.Fatal("进入桌面模式 did not enter pure screen mode cleanly")
	}
	tap("展开键盘")
	editor = v.remote.editor
	tap("缩放")
	tap("⌘")
	tap("↑")
	tap("桌面画面")
	v.Type("乙")
	v.Frame()
	if !v.Focused("文字") || editor != v.remote.editor || v.remote.text.Peek() != "甲乙" {
		t.Fatal(v.Texts(), v.remote.text.Peek())
	}
	tap("收起键盘")
	if v.remote.keyboardOpen.Peek() || v.Focused("文字") || v.remote.composerModeValue() != "voice" {
		t.Fatal("fullscreen keyboard stayed open")
	}
	// Single-step exit returns straight back to pure trackpad home.
	tap("返回触控板")
	if v.remote.desktop.open {
		t.Fatal("expected single-step exit to pure trackpad home")
	}
	tap("触控板")
}

func TestComposerClipboardAndSheet(t *testing.T) {
	v := render(t, func(r *app) { r.handset = &handsetMode{remote: r, open: ui.NewSignal(false)} })
	v.click("展开键盘")
	v.click("粘贴")
	if !v.HasText("剪贴板没有文字") {
		t.Fatal(v.Texts())
	}
	v.Advance(1700 * time.Millisecond)
	if v.HasText("剪贴板没有文字") {
		t.Fatal(v.Texts())
	}
	v.Type("草稿")
	v.click("抬手即说")
	if active, _ := v.TextInputActive(); active || v.remote.keyboardOpen.Peek() || !v.remote.handset.open.Peek() || v.remote.text.Peek() != "草稿" {
		t.Fatal(v.Texts())
	}
}

func TestComposerVoiceAndSessionChanges(t *testing.T) {
	v := render(t, nil)
	v.click("展开键盘")
	editor := v.remote.editor
	v.Type("稿")
	v.click("静音")
	v.click("切换语音")
	if v.remote.composerModeValue() != "voice" || !v.remote.muted || len(v.messages) != 1 {
		t.Fatalf("switchVoice should return to voice without unmuting or starting: mode=%s muted=%v msgs=%+v", v.remote.composerModeValue(), v.remote.muted, v.messages)
	}
	v.click("已静音")
	if v.remote.muted || v.last().Action != "start" {
		t.Fatal(v.messages)
	}
	v.click("停止听写")
	v.message(`{"type":"caption","phase":"transcribing"}`)
	v.bounds("取消听写")
	v.message(`{"type":"caption","phase":"polishing","canSkipPolish":true}`)
	v.click("跳过润色")
	if v.last().Action != "skip-polish" || v.remote.text.Peek() != "稿" {
		t.Fatal(v.messages, v.Texts())
	}
	v.click("展开键盘")
	editor = v.remote.editor
	v.Type("件")
	if v.remote.editor != editor || v.remote.text.Peek() != "稿件" {
		t.Fatal(v.messages, v.Texts())
	}
	v.message(`{"type":"control-state","isController":false}`)
	if active, _ := v.TextInputActive(); active || v.remote.keyboardOpen.Peek() || v.remote.text.Peek() != "稿件" {
		t.Fatal(v.Texts())
	}
}

func TestVoiceToggleEqualHeightAcrossViewports(t *testing.T) {
	viewports := []struct {
		name      string
		w, h      float32
		top, bot  float32
		wantCardH float32
	}{
		{name: "standard", w: 390, h: 844, top: 48, bot: 32, wantCardH: 94},
		{name: "compact", w: 375, h: 667, top: 20, bot: 0, wantCardH: 94},
		{name: "narrow", w: 320, h: 568, top: 20, bot: 0, wantCardH: 90},
		{name: "landscape", w: 844, h: 390, top: 0, bot: 21, wantCardH: 80},
	}
	abs := func(v float32) float32 {
		if v < 0 {
			return -v
		}
		return v
	}
	var maxDelta float32
	for _, vp := range viewports {
		t.Run(vp.name, func(t *testing.T) {
			v := render(t, nil)
			v.Resize(vp.w, vp.h)
			v.SetInsets(vp.top, 0, vp.bot, 0)
			v.Frame()

			padVoice := v.bounds("触控板")
			barVoice := v.bounds("导航")
			cardHVoice := vp.h - vp.bot - 10 - (barVoice.Y + barVoice.H + (36-barVoice.H)/2 + 8)

			// Switch to keyboard mode without opening the soft IME.
			v.remote.setComposerMode("keyboard", false)
			v.Frame()

			padKbd := v.bounds("触控板")
			barKbd := v.bounds("⌘")
			cardHKbd := vp.h - vp.bot - 10 - (barKbd.Y + barKbd.H + (36-barKbd.H)/2 + 8)

			deltas := []float32{
				abs(padKbd.Y - padVoice.Y),
				abs(padKbd.H - padVoice.H),
				abs(barKbd.Y - barVoice.Y),
				abs(barKbd.H - barVoice.H),
				abs(cardHKbd - cardHVoice),
			}
			for _, d := range deltas {
				if d > maxDelta {
					maxDelta = d
				}
				if d > 0.001 {
					t.Fatalf("%s height jump exceeded 0.00dp: padVoice=%+v padKbd=%+v barVoice=%+v barKbd=%+v cardVoice=%.2f cardKbd=%.2f",
						vp.name, padVoice, padKbd, barVoice, barKbd, cardHVoice, cardHKbd)
				}
			}
			if abs(cardHVoice-vp.wantCardH) > 2 || abs(cardHKbd-vp.wantCardH) > 2 {
				t.Fatalf("%s card height voice=%.1f kbd=%.1f want=%.1f", vp.name, cardHVoice, cardHKbd, vp.wantCardH)
			}
			t.Logf("%s: padH=%.1f->%.1f barH=%.1f->%.1f cardH=%.1f->%.1f", vp.name, padVoice.H, padKbd.H, barVoice.H, barKbd.H, cardHVoice, cardHKbd)
		})
	}
	t.Logf("max delta across 4 viewports: %.2fdp", maxDelta)
}

func TestVoiceGesturesTapHoldCancelAndSkip(t *testing.T) {
	v := render(t, nil)

	// Short tap (< 260ms) toggles start -> stop.
	pos := v.bounds("轻点说话").Center()
	v.FingerDown(pos)
	v.Advance(120 * time.Millisecond)
	v.FingerUp(pos)
	v.Frame()
	if v.last().Action != "start" || len(v.messages) != 1 {
		t.Fatalf("short tap did not start: %+v", v.messages)
	}
	v.bounds("取消听写")
	v.bounds("停止听写")
	if _, found := v.Find("回车"); found {
		t.Fatal("big Enter button must stay hidden during recording to prevent accidental press")
	}
	v.click("停止听写")
	if v.last().Action != "stop" || len(v.messages) != 2 {
		t.Fatalf("second tap did not stop: %+v", v.messages)
	}
	v.message(`{"type":"caption","phase":"idle"}`)

	// Verify green listening fill is painted after caption phase transition.
	v.message(`{"type":"caption","phase":"listening","partialText":"测试"}`)
	v.Frame()
	btn := v.bounds("停止听写")
	pxGreen := v.Image().RGBAAt(int(btn.X+16), int(btn.Y+16))
	if pxGreen.G < 140 || pxGreen.G <= pxGreen.R+40 {
		t.Fatalf("expected green listening background on voice button, got %+v", pxGreen)
	}
	v.message(`{"type":"caption","phase":"idle"}`)

	// Long press (>= 260ms) starts while held, stops on release.
	pos = v.bounds("轻点说话").Center()
	v.FingerDown(pos)
	v.Advance(voiceHoldDelay + 20*time.Millisecond)
	v.Frame()
	if v.last().Action != "start" || len(v.messages) != 3 {
		t.Fatalf("long press did not start at 260ms: %+v", v.messages)
	}
	v.FingerUp(pos)
	v.Frame()
	if v.last().Action != "stop" || len(v.messages) != 4 {
		t.Fatalf("long press release did not stop: %+v", v.messages)
	}
	v.message(`{"type":"caption","phase":"idle"}`)

	// Long press (>= 260ms) + drag up >= 56dp arms 松手取消 and cancels on release.
	pos = v.bounds("轻点说话").Center()
	v.FingerDown(pos)
	v.Advance(voiceHoldDelay + 20*time.Millisecond)
	v.Frame()
	if v.last().Action != "start" || len(v.messages) != 5 {
		t.Fatalf("cancel drag press did not start: %+v", v.messages)
	}
	up := ui.Point{X: pos.X, Y: pos.Y - voiceCancelDragMin - 8}
	v.FingerMove(up)
	v.Frame()
	v.bounds("松手取消")
	cancelBtn := v.bounds("松手取消")
	pxRed := v.Image().RGBAAt(int(cancelBtn.X+16), int(cancelBtn.Y+16))
	if pxRed.R < 180 || pxRed.R <= pxRed.G+60 {
		t.Fatalf("expected red cancel-armed background on voice button, got %+v", pxRed)
	}
	v.FingerUp(up)
	v.Frame()
	if v.last().Action != "cancel" || len(v.messages) != 6 {
		t.Fatalf("drag up release did not cancel: %+v", v.messages)
	}
	v.message(`{"type":"caption","phase":"idle"}`)

	// Switching to keyboard while recording keeps recording alive and syncs green stop button.
	v.click("轻点说话")
	if v.last().Action != "start" {
		t.Fatal(v.messages)
	}
	v.click("展开键盘")
	if !v.remote.voiceControls().recording || !v.Focused("文字") {
		t.Fatalf("switching to keyboard interrupted recording: rec=%v focus=%v", v.remote.voiceControls().recording, v.Focused("文字"))
	}
	v.bounds("停止听写")
	v.click("停止听写")
	if v.last().Action != "stop" {
		t.Fatal(v.messages)
	}

	// Return to voice mode, verify polishing + canSkipPolish shows 跳过润色.
	v.message(`{"type":"caption","phase":"polishing","canSkipPolish":true}`)
	v.click("跳过润色")
	if v.last().Action != "skip-polish" {
		t.Fatal(v.messages)
	}
	v.remote.setComposerMode("voice", false)
	v.Frame()
	v.click("跳过润色")
	if len(v.messages) < 2 || v.last().Action != "skip-polish" {
		t.Fatal(v.messages)
	}
}

func TestVoiceDraftBadgeAndModeSwitch(t *testing.T) {
	v := render(t, nil)
	v.remote.prefs.Theme = "dark"
	v.remote.refresh()
	v.Frame()

	kbdRect := v.bounds("展开键盘")
	dotX := int(kbdRect.X + kbdRect.W/2 + 9)
	dotY := int(kbdRect.Y + kbdRect.H/2 - 6)
	withoutDraft := v.Image().RGBAAt(dotX, dotY)

	v.click("展开键盘")
	if !v.Focused("文字") {
		t.Fatal("展开键盘 should auto-focus editor")
	}
	v.Type("未发草稿")
	v.Frame()

	v.click("收起键盘")
	if v.remote.composerModeValue() != "voice" || v.remote.keyboardOpen.Peek() || v.Focused("文字") || v.remote.text.Peek() != "未发草稿" || len(v.messages) != 0 {
		t.Fatalf("收起键盘 should return directly to voice, blur, keep draft, and not start dictation: mode=%s open=%v text=%q msgs=%+v",
			v.remote.composerModeValue(), v.remote.keyboardOpen.Peek(), v.remote.text.Peek(), v.messages)
	}

	withDraft := v.Image().RGBAAt(dotX, dotY)
	if withDraft == withoutDraft || withDraft.B < 200 || withDraft.R > 130 {
		t.Fatalf("expected blue draft dot at (%d,%d): without=%+v with=%+v", dotX, dotY, withoutDraft, withDraft)
	}

	// Reopen keyboard and simulate sustained external blur (system focus loss without safeArea change).
	v.click("展开键盘")
	if !v.Focused("文字") || v.remote.composerModeValue() != "keyboard" || v.remote.text.Peek() != "未发草稿" {
		t.Fatalf("展开键盘 should reopen keyboard with draft: mode=%s focus=%v text=%q",
			v.remote.composerModeValue(), v.Focused("文字"), v.remote.text.Peek())
	}
	v.SetFocused(false)
	v.Frame()
	if v.remote.composerModeValue() != "keyboard" || !v.remote.keyboardOpen.Peek() {
		t.Fatalf("transient blur within debounce window must keep keyboard mounted: mode=%s open=%v",
			v.remote.composerModeValue(), v.remote.keyboardOpen.Peek())
	}
	v.Advance(defaultKeyboardBlurDebounce + 10*time.Millisecond)
	if v.remote.composerModeValue() != "voice" || v.remote.keyboardOpen.Peek() || v.Focused("文字") || v.remote.text.Peek() != "未发草稿" {
		t.Fatalf("external blur should return directly to voice and keep draft: mode=%s open=%v focus=%v text=%q",
			v.remote.composerModeValue(), v.remote.keyboardOpen.Peek(), v.Focused("文字"), v.remote.text.Peek())
	}
	withDraftAfterBlur := v.Image().RGBAAt(dotX, dotY)
	if withDraftAfterBlur.B < 200 || withDraftAfterBlur.R > 130 {
		t.Fatalf("expected blue draft dot after external blur at (%d,%d): %+v", dotX, dotY, withDraftAfterBlur)
	}
	v.SetFocused(true)
	v.Frame()

	// Verify 1-step IME safeArea dismissal also returns directly to voice with blue dot intact.
	v.click("展开键盘")
	v.SetInsets(48, 0, 310, 0)
	v.Frame()
	v.SetInsets(48, 0, 32, 0)
	v.Frame()
	if v.remote.composerModeValue() != "voice" || v.remote.keyboardOpen.Peek() || v.Focused("文字") || v.remote.text.Peek() != "未发草稿" {
		t.Fatalf("IME safeArea dismissal should return directly to voice and keep draft: mode=%s open=%v focus=%v text=%q",
			v.remote.composerModeValue(), v.remote.keyboardOpen.Peek(), v.Focused("文字"), v.remote.text.Peek())
	}
	withDraftAfterIME := v.Image().RGBAAt(dotX, dotY)
	if withDraftAfterIME.B < 200 || withDraftAfterIME.R > 130 {
		t.Fatalf("expected blue draft dot after IME dismissal at (%d,%d): %+v", dotX, dotY, withDraftAfterIME)
	}
}

func TestVoicePCMLevelAndHandsetSync(t *testing.T) {
	if got := samplePCMLevel(nil); got != 0 {
		t.Fatalf("empty PCM should return 0, got %v", got)
	}
	silent := make([]byte, 128)
	if got := samplePCMLevel(silent); got != 0 {
		t.Fatalf("silent PCM should return 0, got %v", got)
	}
	loud := make([]byte, 128)
	for i := range 64 {
		sample := int16(12000 * math.Sin(float64(i)*0.5))
		binary.LittleEndian.PutUint16(loud[i*2:], uint16(sample))
	}
	level := samplePCMLevel(loud)
	if level <= 0.4 || level > 1 {
		t.Fatalf("expected loud PCM level in (0.4, 1], got %v", level)
	}

	v := render(t, func(a *app) {
		a.text.Set("保留草稿")
		a.peer = &client{}
		a.prefs.KeepAlive = true
		h := &handsetMode{remote: a, ready: true, open: ui.NewSignal(false)}
		h.HandsetModeEnabled = true
		h.saved = h.handsetPreferences
		h.monitor = func(int, bool) {}
		h.send = func(string) bool { return true }
		h.vibrate = func(string) {}
		h.after = func(time.Duration, func()) func() { return func() {} }
		h.refresh = a.refresh
		h.watching, h.available, h.farSeen, h.screenOff, h.automatic = true, true, true, true, true
		h.gate.micLive = true
		a.handset = h
	})
	now := v.remote.now()
	v.remote.now = func() time.Time { return now }
	v.remote.updateVoiceLevel(loud)
	first := v.remote.voiceLevel.Peek()
	if first <= 0.4 {
		t.Fatalf("expected voiceLevel updated, got %v", first)
	}
	// Within 60ms, update is throttled.
	now = now.Add(30 * time.Millisecond)
	v.remote.updateVoiceLevel(silent)
	if v.remote.voiceLevel.Peek() != first {
		t.Fatalf("expected update throttled within 60ms, got %v", v.remote.voiceLevel.Peek())
	}
	// After 60ms, update proceeds.
	now = now.Add(40 * time.Millisecond)
	v.remote.updateVoiceLevel(silent)
	if v.remote.voiceLevel.Peek() != 0 {
		t.Fatalf("expected voiceLevel updated after 60ms, got %v", v.remote.voiceLevel.Peek())
	}

	// Simulate handset automatic dictation starting.
	v.message(`{"type":"caption","phase":"listening","partialText":"贴耳听写中"}`)
	v.bounds("取消听写")
	v.bounds("停止听写")
	if v.remote.text.Peek() != "保留草稿" || v.remote.keyboardOpen.Peek() {
		t.Fatalf("handset dictation should not clear draft or open keyboard: text=%q open=%v", v.remote.text.Peek(), v.remote.keyboardOpen.Peek())
	}
}

func TestExportVoiceToggleScreenshots(t *testing.T) {
	dir := os.Getenv("VOICE_TOGGLE_SCREENSHOTS")
	if dir == "" {
		t.Skip("set VOICE_TOGGLE_SCREENSHOTS to export screenshots")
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

	// 1. Dark default idle state: big voice + big Enter + 5-key toolbar (390x844)
	link1 := "https://example.org/m#" + code
	link2 := "https://example.org/m#abcdef0123456789abcdef0123456789"
	link3 := "https://example.org/m#1234567890abcdef1234567890abcdef"
	setupHosts := func(a *app) {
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
	v := render(t, func(a *app) {
		a.prefs.Theme = "dark"
		setupHosts(a)
	})
	v.Frame()
	save(v, "01-dark-default-voice-enter.png")

	// 2. Top "已连接" status capsule dropdown open (390x844, dark)
	v2 := render(t, func(a *app) {
		a.prefs.Theme = "dark"
		setupHosts(a)
	})
	v2.click("已连接 · Mac Studio")
	v2.Advance(200 * time.Millisecond)
	save(v2, "02-host-dropdown-open.png")

	// 3. Long-press big Enter button opens floating secondary subrow (390x844, dark)
	v3 := render(t, func(a *app) {
		a.prefs.Theme = "dark"
		setupHosts(a)
	})
	enterPos := v3.bounds("回车").Center()
	v3.FingerDown(enterPos)
	v3.Advance(toolbarHoldDelay + 20*time.Millisecond)
	v3.FingerUp(enterPos)
	v3.Advance(200 * time.Millisecond)
	save(v3, "03-enter-subrow-open.png")

	// 4. Light mode narrow 320x568 viewport with draft blue dot
	v4 := render(t, func(a *app) {
		a.prefs.Theme = "light"
		a.text.Set("草稿保留")
		setupHosts(a)
	})
	v4.Resize(320, 568)
	v4.SetInsets(20, 0, 0, 0)
	v4.Advance(200 * time.Millisecond)
	save(v4, "04-light-narrow-320x568.png")
}
