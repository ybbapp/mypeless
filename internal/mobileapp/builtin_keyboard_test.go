package mobileapp

import (
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/ybbapp/mypeless/internal/domain"
)

type recordedNativeCall struct {
	method  string
	payload map[string]any
}

func renderWithBuiltinKeyboard(t *testing.T, setup func(*app)) (*harness, *[]recordedNativeCall) {
	t.Helper()
	var calls []recordedNativeCall
	v := render(t, func(a *app) {
		a.builtinKeyboardSupported = true
		a.builtinKeyboardFn = func(method string, payload map[string]any) {
			calls = append(calls, recordedNativeCall{method: method, payload: payload})
		}
		if setup != nil {
			setup(a)
		}
	})
	return v, &calls
}

func TestBuiltinKeyboardPrioritizedAndDirectTyping(t *testing.T) {
	v, calls := renderWithBuiltinKeyboard(t, nil)
	a := v.remote

	if a.prefs.PreferSystemKeyboard {
		t.Fatal("expected PreferSystemKeyboard to default to false")
	}

	v.click("展开键盘")
	v.Frame()

	if a.composerModeValue() != "keyboard" || !a.keyboardOpen.Peek() {
		t.Fatalf("expected keyboard open in builtin mode: mode=%s open=%v", a.composerModeValue(), a.keyboardOpen.Peek())
	}
	if a.activeKeyboardSourcePeek() != keyboardSourceBuiltin {
		t.Fatalf("expected builtin keyboard source by default, got %q", a.activeKeyboardSourcePeek())
	}
	if active, _ := v.TextInputActive(); active {
		t.Fatal("builtin keyboard must not focus OS TextArea")
	}
	if len(*calls) == 0 || (*calls)[len(*calls)-1].method != "showBuiltinKeyboard" {
		t.Fatalf("expected showBuiltinKeyboard native call, got %+v", *calls)
	}

	// Native metrics report height; safeArea shrink must NOT collapse built-in keyboard.
	a.handleBuiltinKeyboardMetrics([]byte(`{"visible":true,"height":292}`))
	v.Frame()
	if a.builtinKbdHeight.Peek() != 292 {
		t.Fatalf("expected builtinKbdHeight=292, got %v", a.builtinKbdHeight.Peek())
	}
	v.SetInsets(48, 0, 300, 0)
	v.Frame()
	v.SetInsets(48, 0, 32, 0)
	v.Frame()
	if !a.isBuiltinKeyboardActive() || !a.keyboardOpen.Peek() {
		t.Fatal("safeArea collapse must not dismiss built-in keyboard")
	}

	// Direct live typing (no mirror active): commit, space, delete, moveCursor, enter.
	a.handleBuiltinKeyboardEvent([]byte(`{"action":"preedit","text":"ni hao"}`))
	if a.builtinPreedit.Peek() != "ni hao" {
		t.Fatalf("expected preedit 'ni hao', got %q", a.builtinPreedit.Peek())
	}
	a.handleBuiltinKeyboardEvent([]byte(`{"action":"commit","text":"你好"}`))
	if a.builtinPreedit.Peek() != "" {
		t.Fatalf("expected preedit cleared on commit, got %q", a.builtinPreedit.Peek())
	}
	if a.builtinLastSent.Peek() != "你好" {
		t.Fatalf("expected builtinLastSent='你好', got %q", a.builtinLastSent.Peek())
	}
	if got := v.last(); got.Type != "text" || got.Text != "你好" {
		t.Fatalf("expected direct text command '你好', got %+v", got)
	}

	a.handleBuiltinKeyboardEvent([]byte(`{"action":"space"}`))
	if got := v.last(); got.Type != "key" || got.Key != "space" {
		t.Fatalf("expected direct space key, got %+v", got)
	}

	a.handleBuiltinKeyboardEvent([]byte(`{"action":"delete"}`))
	if got := v.last(); got.Type != "key" || got.Key != "backspace" {
		t.Fatalf("expected direct backspace key, got %+v", got)
	}

	beforeCursor := len(v.messages)
	a.handleBuiltinKeyboardEvent([]byte(`{"action":"moveCursor","delta":-2}`))
	if len(v.messages) != beforeCursor+2 || v.messages[beforeCursor].Key != "left" || v.messages[beforeCursor+1].Key != "left" {
		t.Fatalf("expected 2 left keys for moveCursor(-2), got %+v", v.messages[beforeCursor:])
	}

	// Armed modifier + single ASCII key sends real shortcut and consumes once-modifier.
	v.click("⌘")
	beforeShortcut := len(v.messages)
	a.handleBuiltinKeyboardEvent([]byte(`{"action":"commit","text":"K"}`))
	if len(v.messages) < beforeShortcut+2 {
		t.Fatalf("expected shortcut key + modifier release, got %+v", v.messages[beforeShortcut:])
	}
	keyCmd := v.messages[beforeShortcut]
	if keyCmd.Type != "key" || keyCmd.Key != "k" || !slices.Equal(keyCmd.Modifiers, []string{"cmd"}) {
		t.Fatalf("expected cmd+k shortcut, got %+v", keyCmd)
	}
	if len(a.activeModifiers()) != 0 {
		t.Fatalf("expected once modifier consumed, got %+v", a.activeModifiers())
	}

	// Dismiss hides native builtin keyboard and resets height.
	v.click("收起键盘")
	v.Frame()
	if a.composerModeValue() != "voice" || a.keyboardOpen.Peek() || a.builtinKbdHeight.Peek() != 0 {
		t.Fatalf("expected clean dismiss: mode=%s open=%v h=%v", a.composerModeValue(), a.keyboardOpen.Peek(), a.builtinKbdHeight.Peek())
	}
	if (*calls)[len(*calls)-1].method != "hideBuiltinKeyboard" {
		t.Fatalf("expected hideBuiltinKeyboard call, got %+v", *calls)
	}
}

func TestBuiltinKeyboardSmartMirrorEditing(t *testing.T) {
	v, _ := renderWithBuiltinKeyboard(t, nil)
	a := v.remote

	v.click("展开键盘")
	v.Frame()

	// Activate Input Mirror from Mac.
	a.receiveInputMirrorState(&domain.InputMirrorSnapshot{
		Active:   true,
		Editable: true,
		AppName:  "Notes",
		BundleID: "com.apple.Notes",
		Text:     "Hello",
		SelStart: 5,
		SelEnd:   5,
		Revision: 1,
	})
	v.Frame()

	if !a.isMirrorEditing() {
		t.Fatal("expected mirror editing active")
	}

	// Typing into builtin keyboard edits mirrored text instead of sending raw text chunks.
	a.handleBuiltinKeyboardEvent([]byte(`{"action":"commit","text":"世界"}`))
	if a.text.Peek() != "Hello世界" {
		t.Fatalf("expected mirrored text 'Hello世界', got %q", a.text.Peek())
	}
	v.Advance(inputMirrorDebounce + 20*time.Millisecond)
	var mirrorEdits []command
	for _, m := range v.messages {
		if m.Type == "input-mirror-edit" {
			mirrorEdits = append(mirrorEdits, m)
		}
	}
	if len(mirrorEdits) == 0 || mirrorEdits[len(mirrorEdits)-1].Text != "Hello世界" {
		t.Fatalf("expected input-mirror-edit with 'Hello世界', got %+v", mirrorEdits)
	}

	// Delete removes last rune from mirror text.
	a.handleBuiltinKeyboardEvent([]byte(`{"action":"delete"}`))
	if a.text.Peek() != "Hello世" {
		t.Fatalf("expected mirrored text 'Hello世' after delete, got %q", a.text.Peek())
	}

	// Enter flushes mirror edit and sends enter key.
	beforeEnter := len(v.messages)
	a.handleBuiltinKeyboardEvent([]byte(`{"action":"enter"}`))
	gotEnter := false
	gotFlush := false
	for _, m := range v.messages[beforeEnter:] {
		if m.Type == "input-mirror-edit" && m.Text == "Hello世" {
			gotFlush = true
		}
		if m.Type == "key" && m.Key == "enter" {
			gotEnter = true
		}
	}
	if !gotFlush || !gotEnter {
		t.Fatalf("expected mirror flush + enter key, got %+v", v.messages[beforeEnter:])
	}

	// Armed modifier still sends real shortcut even during mirror editing.
	v.click("⌘")
	beforeCmd := len(v.messages)
	a.handleBuiltinKeyboardEvent([]byte(`{"action":"commit","text":"a"}`))
	if a.text.Peek() != "Hello世" {
		t.Fatalf("shortcut must not mutate mirror text, got %q", a.text.Peek())
	}
	if v.messages[beforeCmd].Type != "key" || v.messages[beforeCmd].Key != "a" || !slices.Equal(v.messages[beforeCmd].Modifiers, []string{"cmd"}) {
		t.Fatalf("expected cmd+a shortcut, got %+v", v.messages[beforeCmd])
	}
}

func TestBuiltinKeyboardSwitchToSystemAndPreferenceToggle(t *testing.T) {
	v, calls := renderWithBuiltinKeyboard(t, nil)
	a := v.remote

	v.click("展开键盘")
	v.Frame()
	if a.activeKeyboardSourcePeek() != keyboardSourceBuiltin {
		t.Fatalf("expected builtin source, got %q", a.activeKeyboardSourcePeek())
	}

	// One-tap switch to OS system keyboard from toolbar.
	v.click("切系统键盘")
	v.Frame()
	if a.activeKeyboardSourcePeek() != keyboardSourceSystem || !v.Focused("文字") || !a.keyboardOpen.Peek() {
		t.Fatalf("expected switched to system keyboard with focused editor: source=%s focus=%v open=%v",
			a.activeKeyboardSourcePeek(), v.Focused("文字"), a.keyboardOpen.Peek())
	}
	if (*calls)[len(*calls)-1].method != "hideBuiltinKeyboard" {
		t.Fatalf("expected hideBuiltinKeyboard when switching to system keyboard, got %+v", *calls)
	}

	// One-tap switch right back to built-in keyboard without collapsing to voice.
	v.click("切内置键盘")
	v.Frame()
	if a.activeKeyboardSourcePeek() != keyboardSourceBuiltin || a.composerModeValue() != "keyboard" || !a.keyboardOpen.Peek() {
		t.Fatalf("expected switched back to builtin keyboard: source=%s mode=%s open=%v",
			a.activeKeyboardSourcePeek(), a.composerModeValue(), a.keyboardOpen.Peek())
	}
	if (*calls)[len(*calls)-1].method != "showBuiltinKeyboard" {
		t.Fatalf("expected showBuiltinKeyboard when switching back, got %+v", *calls)
	}

	// Preference toggle in Settings makes system keyboard the default.
	v.click("设置")
	v.Frame()
	v.click("默认使用系统键盘 · 关")
	v.Frame()
	if !a.prefs.PreferSystemKeyboard {
		t.Fatal("expected PreferSystemKeyboard=true after clicking settings toggle")
	}
	raw, err := json.Marshal(a.prefs)
	if err != nil {
		t.Fatal(err)
	}
	if decoded := decodePreferences(raw); !decoded.PreferSystemKeyboard {
		t.Fatalf("expected PreferSystemKeyboard to round-trip through JSON: %+v", decoded)
	}

	v.click("返回")
	v.Frame()
	v.click("展开键盘")
	v.Frame()
	if a.activeKeyboardSourcePeek() != keyboardSourceSystem || !v.Focused("文字") {
		t.Fatalf("expected system keyboard when PreferSystemKeyboard=true: source=%s focus=%v",
			a.activeKeyboardSourcePeek(), v.Focused("文字"))
	}
}

func TestBuiltinKeyboardFullWidthLayoutOnCompactViewport(t *testing.T) {
	v, _ := renderWithBuiltinKeyboard(t, nil)
	a := v.remote

	// Switch to built-in keyboard and reserve 292pt native keyboard height.
	v.click("展开键盘")
	a.handleBuiltinKeyboardMetrics([]byte(`{"visible":true,"height":292}`))
	v.Frame()

	hideRect := v.bounds("收起键盘")
	retRect := v.bounds("回车")
	span := (retRect.X + retRect.W) - hideRect.X
	// Default harness width is 375pt (iPhone SE); action row must span full card width (~325-351pt), never shrink.
	if span < 310 {
		t.Fatalf("builtin keyboard action row shrank horizontally: hide=%+v ret=%+v span=%.1f", hideRect, retRect, span)
	}
}

func TestBuiltinKeyboardPayloadThemeAndReturnKey(t *testing.T) {
	v, calls := renderWithBuiltinKeyboard(t, nil)
	a := v.remote

	// Initial open in light mode, non-fullscreen, empty direct mode -> light theme, 换行 (non-action).
	v.click("展开键盘")
	v.Frame()
	last := (*calls)[len(*calls)-1]
	if last.method != "showBuiltinKeyboard" {
		t.Fatalf("expected showBuiltinKeyboard, got %+v", last)
	}
	if last.payload["dark"] != false {
		t.Fatalf("expected dark=false in light non-fullscreen mode, got %v", last.payload["dark"])
	}
	if last.payload["returnKeyTitle"] != "换行" || last.payload["returnKeyIsAction"] != false {
		t.Fatalf("expected idle return key ('换行', false), got title=%v isAction=%v",
			last.payload["returnKeyTitle"], last.payload["returnKeyIsAction"])
	}

	// Direct commit transitions empty -> non-empty and promotes return key to blue 发送.
	beforeCommitCalls := len(*calls)
	a.handleBuiltinKeyboardEvent([]byte(`{"action":"commit","text":"你好"}`))
	if len(*calls) <= beforeCommitCalls {
		t.Fatalf("expected updateBuiltinKeyboard after first direct commit, got %+v", *calls)
	}
	last = (*calls)[len(*calls)-1]
	if last.method != "updateBuiltinKeyboard" || last.payload["returnKeyTitle"] != "发送" || last.payload["returnKeyIsAction"] != true {
		t.Fatalf("expected blue 发送 after direct commit, got %+v", last)
	}

	// Mirror editing: empty -> 换行 (false), non-empty -> 发送 (true), secure -> 发送 (true).
	a.receiveInputMirrorState(&domain.InputMirrorSnapshot{
		Active:   true,
		Editable: true,
		AppName:  "Notes",
		BundleID: "com.apple.Notes",
		Text:     "",
		Revision: 1,
	})
	last = (*calls)[len(*calls)-1]
	if last.payload["returnKeyTitle"] != "换行" || last.payload["returnKeyIsAction"] != false {
		t.Fatalf("expected empty mirror return key ('换行', false), got %+v", last.payload)
	}

	a.handleBuiltinKeyboardEvent([]byte(`{"action":"commit","text":"hi"}`))
	last = (*calls)[len(*calls)-1]
	if last.payload["returnKeyTitle"] != "发送" || last.payload["returnKeyIsAction"] != true {
		t.Fatalf("expected non-empty mirror return key ('发送', true), got %+v", last.payload)
	}

	a.handleBuiltinKeyboardEvent([]byte(`{"action":"delete"}`))
	a.handleBuiltinKeyboardEvent([]byte(`{"action":"delete"}`))
	last = (*calls)[len(*calls)-1]
	if last.payload["returnKeyTitle"] != "换行" || last.payload["returnKeyIsAction"] != false {
		t.Fatalf("expected cleared mirror return key ('换行', false), got %+v", last.payload)
	}

	a.receiveInputMirrorState(&domain.InputMirrorSnapshot{
		Active:   true,
		Editable: true,
		Secure:   true,
		AppName:  "Safari",
		BundleID: "com.apple.Safari",
		Revision: 2,
	})
	last = (*calls)[len(*calls)-1]
	if last.payload["returnKeyTitle"] != "发送" || last.payload["returnKeyIsAction"] != true {
		t.Fatalf("expected secure mirror return key ('发送', true), got %+v", last.payload)
	}

	// Fullscreen desktop forces dark theme even when app theme is light.
	a.dark = false
	a.desktop.open = true
	a.syncBuiltinKeyboardState()
	last = (*calls)[len(*calls)-1]
	if last.payload["dark"] != true {
		t.Fatalf("expected dark=true in fullscreen desktop mode even when a.dark=false, got %v", last.payload["dark"])
	}
}

func TestBuiltinKeyboardEstimatedHeightAndNativeOverride(t *testing.T) {
	cases := []struct {
		name   string
		preset string
		w, h   int
		secure bool
		want   float32
	}{
		{"portrait default", "", 390, 844, false, 292},
		{"portrait compact", "compact", 390, 844, false, 262},
		{"portrait standard", "standard", 390, 844, false, 292},
		{"portrait tall", "tall", 390, 844, false, 316},
		{"portrait extra", "extra", 390, 844, false, 340},
		{"portrait standard secure", "standard", 390, 844, true, 246},
		{"phone landscape standard", "standard", 844, 390, false, 212},
		{"phone landscape compact", "compact", 844, 390, false, 198},
		{"phone landscape tall", "tall", 844, 390, false, 224},
		{"phone landscape extra", "extra", 844, 390, false, 236},
		{"ipad landscape standard", "standard", 1024, 768, false, 234},
		{"ipad landscape extra", "extra", 1024, 768, false, 266},
		{"unknown preset falls back to standard", "bogus", 0, 0, false, 292},
	}
	for _, tc := range cases {
		if got := estimatedBuiltinKeyboardHeight(tc.preset, tc.w, tc.h, tc.secure); got != tc.want {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}

	v, _ := renderWithBuiltinKeyboard(t, func(a *app) {
		a.prefs.KeyboardHeight = "tall"
	})
	a := v.remote

	if a.builtinKbdHeight.Peek() != 0 {
		t.Fatalf("expected initial builtinKbdHeight=0, got %v", a.builtinKbdHeight.Peek())
	}

	// Opening sets the preset-matched estimated height synchronously before any native callback.
	v.click("展开键盘")
	if got := a.builtinKbdHeight.Peek(); got != 316 {
		t.Fatalf("expected immediate estimated height 316 for tall preset, got %v", got)
	}

	// Native metrics callback overrides the estimate precisely.
	a.handleBuiltinKeyboardMetrics([]byte(`{"visible":true,"height":298.5}`))
	if got := a.builtinKbdHeight.Peek(); got != 298.5 {
		t.Fatalf("expected native override height 298.5, got %v", got)
	}

	// Dismiss clears height back to 0; reopening re-applies estimate synchronously.
	v.click("收起键盘")
	if got := a.builtinKbdHeight.Peek(); got != 0 {
		t.Fatalf("expected cleared height 0 on dismiss, got %v", got)
	}
	a.prefs.KeyboardHeight = "compact"
	v.click("展开键盘")
	if got := a.builtinKbdHeight.Peek(); got != 262 {
		t.Fatalf("expected immediate estimated height 262 for compact preset, got %v", got)
	}
}

func TestBuiltinKeyboardFormatPreeditWithCursor(t *testing.T) {
	cases := []struct {
		name      string
		preedit   string
		cursor    int
		wantBef   string
		wantAft   string
		wantCaret bool
	}{
		{"empty string", "", -1, "", "", false},
		{"empty with zero cursor", "", 0, "", "", false},
		{"negative cursor hides caret", "sjsjssj", -1, "sjsjssj", "", false},
		{"cursor at end hides caret", "sjsjssj", 7, "sjsjssj", "", false},
		{"cursor past end hides caret", "sjsjssj", 99, "sjsjssj", "", false},
		{"cursor at start", "sjsjssj", 0, "", "sjsjssj", true},
		{"cursor in middle", "sjsjssj", 3, "sjs", "jssj", true},
		{"chinese prefix rune split at space", "你好 ni hao", 2, "你好", " ni hao", true},
		{"chinese prefix rune split inside pinyin", "你好 ni hao", 4, "你好 n", "i hao", true},
		{"chinese prefix cursor at end", "你好 ni hao", 9, "你好 ni hao", "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			bef, aft, caret := formatPreeditWithCursor(tc.preedit, tc.cursor)
			if bef != tc.wantBef || aft != tc.wantAft || caret != tc.wantCaret {
				t.Fatalf("formatPreeditWithCursor(%q, %d) = (%q, %q, %v), want (%q, %q, %v)",
					tc.preedit, tc.cursor, bef, aft, caret, tc.wantBef, tc.wantAft, tc.wantCaret)
			}
		})
	}
}

func TestBuiltinKeyboardPreeditCursorEventsAndReset(t *testing.T) {
	v, _ := renderWithBuiltinKeyboard(t, nil)
	a := v.remote

	v.click("展开键盘")
	v.Frame()

	if got := a.builtinPreeditCursorPeek(); got != -1 {
		t.Fatalf("expected initial cursor=-1, got %d", got)
	}

	// Backward-compatible preedit without cursor field defaults to rune count at end.
	a.handleBuiltinKeyboardEvent([]byte(`{"action":"preedit","text":"你好 ni"}`))
	if got := a.builtinPreeditCursorPeek(); got != 5 {
		t.Fatalf("expected default rune-count cursor=5, got %d", got)
	}

	// Explicit cursor update with identical preedit string updates cursor signal.
	a.handleBuiltinKeyboardEvent([]byte(`{"action":"preedit","text":"你好 ni","cursor":3}`))
	if a.builtinPreedit.Peek() != "你好 ni" || a.builtinPreeditCursorPeek() != 3 {
		t.Fatalf("expected preedit '你好 ni' cursor=3, got %q cursor=%d",
			a.builtinPreedit.Peek(), a.builtinPreeditCursorPeek())
	}

	// Empty preedit resets cursor to -1 even if payload carries a stale cursor value.
	a.handleBuiltinKeyboardEvent([]byte(`{"action":"preedit","text":"","cursor":2}`))
	if a.builtinPreedit.Peek() != "" || a.builtinPreeditCursorPeek() != -1 {
		t.Fatalf("expected cleared preedit and cursor=-1, got %q cursor=%d",
			a.builtinPreedit.Peek(), a.builtinPreeditCursorPeek())
	}

	// Commit clears both preedit and cursor.
	a.handleBuiltinKeyboardEvent([]byte(`{"action":"preedit","text":"sjsjssj","cursor":2}`))
	a.handleBuiltinKeyboardEvent([]byte(`{"action":"commit","text":"视觉设计"}`))
	if a.builtinPreedit.Peek() != "" || a.builtinPreeditCursorPeek() != -1 {
		t.Fatalf("expected commit to clear preedit & cursor, got %q cursor=%d",
			a.builtinPreedit.Peek(), a.builtinPreeditCursorPeek())
	}

	// Dismissing builtin keyboard resets both preedit and cursor.
	a.handleBuiltinKeyboardEvent([]byte(`{"action":"preedit","text":"abc","cursor":1}`))
	v.click("收起键盘")
	v.Frame()
	if a.builtinPreedit.Peek() != "" || a.builtinPreeditCursorPeek() != -1 {
		t.Fatalf("expected dismiss to clear preedit & cursor, got %q cursor=%d",
			a.builtinPreedit.Peek(), a.builtinPreeditCursorPeek())
	}
}
