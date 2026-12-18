package mobileapp

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func TestComposerContinuousInput(t *testing.T) {
	v := render(t, nil)
	a := v.remote
	editor := a.editor
	v.click("文字")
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
	check("你好", 1)
	if v.last().Key != "k" || !slices.Equal(v.last().Modifiers, []string{"cmd"}) {
		t.Fatal(v.last())
	}
	v.click("⇧")
	v.click("←")
	check("你好", 2)
	if v.last().Key != "left" || !slices.Equal(v.last().Modifiers, []string{"shift"}) {
		t.Fatal(v.last())
	}
	editor.SetTextSelection(1, 1)
	v.SetClipboard("们")
	v.click("粘贴")
	v.Type("都")
	check("你们都好", 2)
	v.click("传图或文件")
	check("你们都好", 2)
	v.click("关闭")
	v.click("发送")
	check("", 3)
	if v.last().Text != "你们都好" {
		t.Fatal(v.last())
	}
	v.click("⌥")
	v.click("回车")
	check("", 4)
	if v.last().Key != "enter" || !slices.Equal(v.last().Modifiers, []string{"opt"}) {
		t.Fatal(v.last())
	}
	pos := v.bounds("⌫").Center()
	v.FingerDown(pos)
	v.Advance(keyRepeatDelay + time.Millisecond)
	v.FingerUp(pos)
	check("", 6)
	for _, msg := range v.messages[4:] {
		if msg.Key != "backspace" {
			t.Fatal(msg)
		}
	}
	v.Type("草稿")
	v.click("语音输入")
	check("草稿", 7)
	if v.last().Action != "start" {
		t.Fatal(v.last())
	}
	v.Advance(200 * time.Millisecond)
	v.click("取消听写")
	check("草稿", 8)
	if v.last().Action != "cancel" {
		t.Fatal(v.last())
	}
	v.tap(v.bounds("触控板").Center())
	v.Advance(350 * time.Millisecond)
	v.Type("！")
	check("草稿！", 9)
	if v.last().Type != "mouse-click" || a.tools != "" {
		t.Fatal(v.last(), a.tools)
	}
	v.click("收起键盘")
	if active, _ := v.TextInputActive(); active || v.Focused("文字") || a.keyboardOpen.Peek() || a.text.Peek() != "草稿！" {
		t.Fatal(v.Texts())
	}
	v.click("展开键盘")
	check("草稿！", 9)
	v.SetInsets(48, 0, 310, 0)
	v.Frame()
	v.SetInsets(48, 0, 32, 0)
	v.Frame()
	if a.keyboardOpen.Peek() || v.Focused("文字") {
		t.Fatal("IME dismissal left editor active")
	}
	v.click("文字")
	check("草稿！", 9)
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
	if v.Focused("文字") || v.remote.keyboardOpen.Peek() || v.remote.text.Peek() != "草稿" || !slices.Equal(v.feedback, []string{"selection"}) {
		t.Fatal(v.Texts(), v.feedback)
	}
}

func TestComposerModifiedBackspace(t *testing.T) {
	v := render(t, nil)
	v.click("展开键盘")
	v.click("⌥")
	v.click("⌫")
	if v.last().Key != "backspace" || !slices.Equal(v.last().Modifiers, []string{"opt"}) || v.remote.tools != "" || !v.Focused("文字") {
		t.Fatal(v.last(), v.remote.tools)
	}
	v.click("⌫")
	if len(v.last().Modifiers) != 0 || v.remote.tools != "" {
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
		video, handset, keys, field, send := v.bounds("桌面画面"), v.bounds(v.remote.handset.buttonLabel()), v.bounds("⌘"), v.bounds("文字"), v.bounds("发送")
		if video.H < 132 || handset.Y+handset.H > video.Y || video.Y+video.H > keys.Y || keys.Y+keys.H > field.Y || send.Y+send.H > 377 {
			t.Fatal(handset, video, keys, field, send)
		}
		if _, found := v.Find("触控板"); found {
			t.Fatal("compact pad should fold")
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
	tap("文字")
	v.Type("甲")
	editor := v.remote.editor
	for _, name := range []string{"静音", "解除静音", "看桌面", "跟随", "→", "Tab", "Esc"} {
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
	tap("全屏")
	if v.remote.keyboardOpen.Peek() {
		t.Fatal("fullscreen did not dismiss keyboard")
	}
	tap("展开键盘")
	editor = v.remote.editor
	tap("⌘")
	tap("↑")
	tap("桌面画面")
	v.Type("乙")
	v.Frame()
	if !v.Focused("文字") || editor != v.remote.editor || v.remote.text.Peek() != "甲乙" {
		t.Fatal(v.Texts(), v.remote.text.Peek())
	}
	tap("收起键盘")
	if v.remote.keyboardOpen.Peek() || v.Focused("文字") {
		t.Fatal("fullscreen keyboard stayed open")
	}
	tap("退出全屏")
	tap("关闭桌面")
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
	v.click("话筒模式")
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
	v.click("语音输入")
	if v.remote.muted || v.last().Action != "start" {
		t.Fatal(v.messages)
	}
	v.click("停止听写")
	v.message(`{"type":"caption","phase":"transcribing"}`)
	v.bounds("取消听写")
	v.message(`{"type":"caption","phase":"polishing","canSkipPolish":true}`)
	v.click("跳过润色")
	v.Type("件")
	if v.last().Action != "skip-polish" || v.remote.editor != editor || v.remote.text.Peek() != "稿件" {
		t.Fatal(v.messages, v.Texts())
	}
	v.message(`{"type":"control-state","isController":false}`)
	if active, _ := v.TextInputActive(); active || v.remote.keyboardOpen.Peek() || v.remote.text.Peek() != "稿件" {
		t.Fatal(v.Texts())
	}
}
