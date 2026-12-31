package mobileapp

import (
	"context"
	"encoding/json"
	"runtime"
	"strings"
	"sync"
	"unicode/utf8"
	"weak"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/domain"
)

const (
	keyboardSourceBuiltin = "builtin"
	keyboardSourceSystem  = "system"
)

type builtinKeyboardMetricsPayload struct {
	Visible bool    `json:"visible"`
	Height  float64 `json:"height"`
}

type builtinKeyboardEventPayload struct {
	Action string `json:"action"`
	Text   string `json:"text,omitempty"`
	Delta  int    `json:"delta,omitempty"`
	Cursor *int   `json:"cursor,omitempty"`
}

// builtinPreeditCursors keeps per-app cursor signals local to this file so
// internal/mobileapp/app.go stays untouched while remaining leak-free via weak pointers.
var builtinPreeditCursors sync.Map // map[weak.Pointer[app]]*ui.Signal[int]

func (a *app) builtinPreeditCursorSignal() *ui.Signal[int] {
	if a == nil {
		return nil
	}
	wp := weak.Make(a)
	if v, ok := builtinPreeditCursors.Load(wp); ok {
		return v.(*ui.Signal[int])
	}
	sig := ui.NewSignal(-1)
	actual, loaded := builtinPreeditCursors.LoadOrStore(wp, sig)
	if !loaded {
		runtime.AddCleanup(a, func(key weak.Pointer[app]) {
			builtinPreeditCursors.Delete(key)
		}, wp)
	}
	return actual.(*ui.Signal[int])
}

func (a *app) builtinPreeditCursorGet() int {
	if sig := a.builtinPreeditCursorSignal(); sig != nil {
		return sig.Get()
	}
	return -1
}

func (a *app) builtinPreeditCursorPeek() int {
	if a == nil {
		return -1
	}
	if v, ok := builtinPreeditCursors.Load(weak.Make(a)); ok {
		return v.(*ui.Signal[int]).Peek()
	}
	return -1
}

func (a *app) setBuiltinPreedit(text string, cursor int) {
	if a.builtinPreedit != nil {
		a.builtinPreedit.Set(text)
	}
	if text == "" {
		cursor = -1
	}
	if sig := a.builtinPreeditCursorSignal(); sig != nil {
		sig.Set(cursor)
	}
}

// formatPreeditWithCursor splits preedit at the given UTF-8 rune offset only when
// the cursor sits strictly inside the composing string (0 <= cursor < len(runes)).
// Empty strings and trailing cursors omit the caret so everyday typing stays clean.
func formatPreeditWithCursor(preedit string, cursor int) (before, after string, showCaret bool) {
	if preedit == "" {
		return "", "", false
	}
	runes := []rune(preedit)
	if cursor >= 0 && cursor < len(runes) {
		return string(runes[:cursor]), string(runes[cursor:]), true
	}
	return preedit, "", false
}

func defaultBuiltinKeyboardSupported() bool {
	return runtime.GOOS == "ios" || runtime.GOOS == "android"
}

func (a *app) preferBuiltinKeyboard() bool {
	return a.builtinKeyboardSupported && !a.prefs.PreferSystemKeyboard
}

func (a *app) defaultKeyboardSource() string {
	if a.preferBuiltinKeyboard() {
		return keyboardSourceBuiltin
	}
	return keyboardSourceSystem
}

func (a *app) activeKeyboardSource() string {
	if !a.builtinKeyboardSupported {
		return keyboardSourceSystem
	}
	if a.keyboardSource != nil && a.keyboardSource.Get() == keyboardSourceBuiltin {
		return keyboardSourceBuiltin
	}
	return keyboardSourceSystem
}

func (a *app) activeKeyboardSourcePeek() string {
	if !a.builtinKeyboardSupported {
		return keyboardSourceSystem
	}
	if a.keyboardSource != nil && a.keyboardSource.Peek() == keyboardSourceBuiltin {
		return keyboardSourceBuiltin
	}
	return keyboardSourceSystem
}

func (a *app) isBuiltinKeyboardActive() bool {
	return a.composerModePeek() == "keyboard" && a.activeKeyboardSourcePeek() == keyboardSourceBuiltin
}

func (a *app) isComposingInput() bool {
	if a.editor != nil && a.editor.Composing() {
		return true
	}
	return a.builtinPreedit != nil && a.builtinPreedit.Peek() != ""
}

func (a *app) callBuiltinKeyboard(method string, payload map[string]any) {
	if a.builtinKeyboardFn != nil {
		a.builtinKeyboardFn(method, payload)
		return
	}
	if a.window == nil {
		return
	}
	go func() {
		_ = mygo.Native("remoteinput").Call(context.Background(), method, payload, nil)
	}()
}

func (a *app) builtinMirrorContextBefore() string {
	if !a.isMirrorEditing() || a.text == nil {
		return ""
	}
	runes := []rune(a.text.Peek())
	caret := len(runes)
	if a.mirror.hasSelection {
		start, _ := clampRuneSelection(a.text.Peek(), a.mirror.state.SelStart, a.mirror.state.SelEnd)
		caret = start
	}
	if caret > len(runes) {
		caret = len(runes)
	}
	if caret <= 0 {
		return ""
	}
	start := max(0, caret-16)
	return string(runes[start:caret])
}

func (a *app) builtinKeyboardDark() bool {
	return a.dark || a.desktop.open
}

func (a *app) builtinKeyboardReturnKey() (title string, isAction bool) {
	if a.isMirrorActive() && a.mirror.state.Secure {
		return "发送", true
	}
	if a.isMirrorEditing() {
		if a.text != nil && a.text.Peek() != "" {
			return "发送", true
		}
		return "换行", false
	}
	if a.builtinLastSent != nil && a.builtinLastSent.Peek() != "" {
		return "发送", true
	}
	return "换行", false
}

func (a *app) builtinKeyboardPayload() map[string]any {
	returnTitle, returnIsAction := a.builtinKeyboardReturnKey()
	return map[string]any{
		"dark":              a.builtinKeyboardDark(),
		"heightPreset":      normalizeKeyboardHeight(a.prefs.KeyboardHeight),
		"secure":            a.isMirrorActive() && a.mirror.state.Secure,
		"mirrorMode":        a.isMirrorEditing(),
		"contextBefore":     a.builtinMirrorContextBefore(),
		"returnKeyTitle":    returnTitle,
		"returnKeyIsAction": returnIsAction,
	}
}

// estimatedBuiltinKeyboardHeight mirrors KeyboardLayoutSpec.KeyboardHeightPreset.metrics
// so Go-side layout spacers reserve the right height on the very first frame before the
// asynchronous native builtinKeyboardMetrics callback arrives.
func estimatedBuiltinKeyboardHeight(preset string, width, height int, secure bool) float32 {
	isPadLandscape := width > height && min(width, height) >= 560 && width >= 900
	isCompact := !isPadLandscape && width > height && height > 0 && height < 500
	var topInset, stripHeight, bodyHeight float32
	p := normalizeKeyboardHeight(preset)
	switch {
	case isPadLandscape:
		topInset = 2
		switch p {
		case keyboardHeightCompact:
			stripHeight, bodyHeight = 34, 180
		case keyboardHeightTall:
			stripHeight, bodyHeight = 36, 212
		case keyboardHeightExtra:
			stripHeight, bodyHeight = 36, 228
		default:
			stripHeight, bodyHeight = 36, 196
		}
	case isCompact:
		topInset = 0
		switch p {
		case keyboardHeightCompact:
			stripHeight, bodyHeight = 36, 162
		case keyboardHeightTall:
			stripHeight, bodyHeight = 38, 186
		case keyboardHeightExtra:
			stripHeight, bodyHeight = 38, 198
		default:
			stripHeight, bodyHeight = 38, 174
		}
	default:
		switch p {
		case keyboardHeightCompact:
			topInset, stripHeight, bodyHeight = 2, 44, 216
		case keyboardHeightTall:
			topInset, stripHeight, bodyHeight = 6, 46, 264
		case keyboardHeightExtra:
			topInset, stripHeight, bodyHeight = 6, 46, 288
		default:
			topInset, stripHeight, bodyHeight = 6, 46, 240
		}
	}
	if secure {
		stripHeight = 0
	}
	return topInset + stripHeight + bodyHeight
}

func (a *app) showBuiltinKeyboardNative() {
	if !a.builtinKeyboardSupported {
		return
	}
	if a.builtinKbdHeight != nil && a.builtinKbdHeight.Peek() <= 0 {
		var w, h int
		if a.window != nil {
			w, h = a.window.ContentSize()
		}
		secure := a.isMirrorActive() && a.mirror.state.Secure
		a.builtinKbdHeight.Set(estimatedBuiltinKeyboardHeight(a.prefs.KeyboardHeight, w, h, secure))
	}
	a.builtinKeyboardVisible = true
	a.callBuiltinKeyboard("showBuiltinKeyboard", a.builtinKeyboardPayload())
}

func (a *app) hideBuiltinKeyboardNative() {
	if (a.builtinPreedit != nil && a.builtinPreedit.Peek() != "") || a.builtinPreeditCursorPeek() != -1 {
		a.setBuiltinPreedit("", -1)
	}
	if a.builtinKbdHeight != nil && a.builtinKbdHeight.Peek() != 0 {
		a.builtinKbdHeight.Set(0)
	}
	if !a.builtinKeyboardVisible {
		return
	}
	a.builtinKeyboardVisible = false
	a.callBuiltinKeyboard("hideBuiltinKeyboard", nil)
}

func (a *app) syncBuiltinKeyboardState() {
	if !a.builtinKeyboardSupported || !a.builtinKeyboardVisible || !a.isBuiltinKeyboardActive() {
		return
	}
	a.callBuiltinKeyboard("updateBuiltinKeyboard", a.builtinKeyboardPayload())
}

func (a *app) openKeyboardWithSource(source string, focusInput bool) {
	if source == "" {
		source = a.defaultKeyboardSource()
	}
	if source == keyboardSourceBuiltin && !a.builtinKeyboardSupported {
		source = keyboardSourceSystem
	}
	a.closeHostMenu()
	a.setTools("")
	a.cancelPendingBlurDismiss()
	a.windowBlurred = false
	a.touchActivity()

	if source == keyboardSourceBuiltin {
		a.pendingKeyboardFocus = false
		if a.keyboardSource != nil {
			a.keyboardSource.Set(keyboardSourceBuiltin)
		}
		a.setBuiltinPreedit("", -1)
		if a.builtinLastSent != nil {
			a.builtinLastSent.Set("")
		}
		if a.composerMode != nil {
			a.composerMode.Set("keyboard")
		}
		if a.keyboardOpen != nil {
			a.keyboardOpen.Set(true)
		}
		a.showBuiltinKeyboardNative()
		if focusInput {
			a.requestInputMirrorIfSupported()
		}
		return
	}

	a.hideBuiltinKeyboardNative()
	if a.keyboardSource != nil {
		a.keyboardSource.Set(keyboardSourceSystem)
	}
	a.pendingKeyboardFocus = focusInput
	if a.composerMode != nil {
		a.composerMode.Set("keyboard")
	}
	if focusInput {
		a.requestInputMirrorIfSupported()
	}
}

func (a *app) switchKeyboardSource(target string) {
	if target == keyboardSourceBuiltin && !a.builtinKeyboardSupported {
		target = keyboardSourceSystem
	}
	a.touchActivity()
	if a.pad.haptic != nil {
		a.pad.haptic.Selection()
	}
	a.openKeyboardWithSource(target, true)
}

func (a *app) handleBuiltinKeyboardMetrics(raw []byte) {
	var payload builtinKeyboardMetricsPayload
	if json.Unmarshal(raw, &payload) != nil {
		return
	}
	if !a.isBuiltinKeyboardActive() || !payload.Visible || payload.Height <= 0 {
		if a.builtinKbdHeight != nil && a.builtinKbdHeight.Peek() != 0 {
			a.builtinKbdHeight.Set(0)
		}
		return
	}
	if a.builtinKbdHeight != nil {
		a.builtinKbdHeight.Set(float32(payload.Height))
	}
}

func (a *app) sendDirectTextChunks(text string) bool {
	cleaned := strings.ReplaceAll(text, "\x00", "")
	if cleaned == "" {
		return true
	}
	remaining := []rune(cleaned)
	for len(remaining) > 0 {
		count := min(len(remaining), 512)
		if !a.pad.send(command{Type: "text", Text: string(remaining[:count])}) {
			return false
		}
		remaining = remaining[count:]
	}
	return true
}

func (a *app) setBuiltinLastSent(text string) {
	if a.builtinLastSent == nil {
		return
	}
	trimmed := strings.ReplaceAll(text, "\r", "")
	trimmed = strings.ReplaceAll(trimmed, "\n", "↵")
	runes := []rune(trimmed)
	if len(runes) > 36 {
		trimmed = "…" + string(runes[len(runes)-35:])
	}
	a.builtinLastSent.Set(trimmed)
}

func (a *app) builtinMirrorCaret() (start, end int) {
	text := ""
	if a.text != nil {
		text = a.text.Peek()
	}
	if a.mirror.hasSelection {
		return clampRuneSelection(text, a.mirror.state.SelStart, a.mirror.state.SelEnd)
	}
	n := utf8.RuneCountInString(text)
	return n, n
}

func (a *app) builtinMirrorApply(newText string, caret int) {
	runes := []rune(newText)
	if len(runes) > domain.MaxInputMirrorRunes {
		runes = runes[:domain.MaxInputMirrorRunes]
		newText = string(runes)
	}
	caret = max(0, min(caret, len(runes)))
	a.mirror.state.SelStart = caret
	a.mirror.state.SelEnd = caret
	a.mirror.hasSelection = true
	a.mirror.applyingRemote = true
	if a.text != nil {
		a.text.Set(newText)
	}
	a.mirror.applyingRemote = false
	a.mirror.lastKnownText = newText
	a.mirror.lastKnownSelStart = caret
	a.mirror.lastKnownSelEnd = caret
	a.mirror.lastLocalEditAt = a.currentTime()
	a.mirror.dirty = true
	a.mirror.pendingRemote = nil

	a.cancelInputMirrorDebounce()
	cancel := a.scheduleTimer(inputMirrorDebounce, func() {
		a.mirror.debounceCancel = nil
		a.flushInputMirrorEdit()
	})
	if cancel != nil {
		a.mirror.debounceCancel = cancel
	} else {
		a.flushInputMirrorEdit()
	}
	a.syncBuiltinKeyboardState()
}

func (a *app) builtinMirrorInsert(insert string) {
	if insert == "" {
		return
	}
	current := ""
	if a.text != nil {
		current = a.text.Peek()
	}
	start, end := a.builtinMirrorCaret()
	runes := []rune(current)
	ins := []rune(strings.ReplaceAll(insert, "\x00", ""))
	next := make([]rune, 0, len(runes)-(end-start)+len(ins))
	next = append(next, runes[:start]...)
	next = append(next, ins...)
	next = append(next, runes[end:]...)
	a.builtinMirrorApply(string(next), start+len(ins))
}

func (a *app) builtinMirrorDelete() {
	current := ""
	if a.text != nil {
		current = a.text.Peek()
	}
	start, end := a.builtinMirrorCaret()
	runes := []rune(current)
	if start == end {
		if start == 0 {
			return
		}
		start--
	}
	next := make([]rune, 0, len(runes)-(end-start))
	next = append(next, runes[:start]...)
	next = append(next, runes[end:]...)
	a.builtinMirrorApply(string(next), start)
}

func (a *app) builtinMirrorMoveCursor(delta int) {
	if delta == 0 {
		return
	}
	current := ""
	if a.text != nil {
		current = a.text.Peek()
	}
	start, end := a.builtinMirrorCaret()
	base := end
	if delta < 0 {
		base = start
	}
	n := utf8.RuneCountInString(current)
	next := max(0, min(n, base+delta))
	a.mirror.state.SelStart = next
	a.mirror.state.SelEnd = next
	a.mirror.hasSelection = true
	a.mirror.lastKnownSelStart = next
	a.mirror.lastKnownSelEnd = next
	a.mirror.lastLocalEditAt = a.currentTime()
	a.mirror.dirty = true
	a.cancelInputMirrorDebounce()
	a.flushInputMirrorEdit()
	a.syncBuiltinKeyboardState()
}

func (a *app) handleBuiltinKeyboardEvent(raw []byte) {
	var ev builtinKeyboardEventPayload
	if json.Unmarshal(raw, &ev) != nil {
		return
	}
	a.touchActivity()
	switch ev.Action {
	case "switchSystem":
		a.switchKeyboardSource(keyboardSourceSystem)
		return
	case "hide":
		a.dismissKeyboard()
		return
	case "voiceStart":
		a.setComposerMode("voice", false)
		if a.connected && !a.reconnecting {
			state := a.voiceControls()
			if !state.recording && !state.starting && !state.busy {
				if a.muted {
					a.setMuted(false)
				}
				a.startVoice()
			}
		}
		return
	case "paste":
		text := strings.ReplaceAll(ev.Text, "\x00", "")
		if text == "" {
			return
		}
		a.clearSecureFieldSubmit()
		if (a.builtinPreedit != nil && a.builtinPreedit.Peek() != "") || a.builtinPreeditCursorPeek() != -1 {
			a.setBuiltinPreedit("", -1)
		}
		if a.isMirrorEditing() {
			a.builtinMirrorInsert(text)
			return
		}
		if a.sendDirectTextChunks(text) {
			wasEmpty := a.builtinLastSent == nil || a.builtinLastSent.Peek() == ""
			a.setBuiltinLastSent(text)
			if wasEmpty && a.builtinLastSent != nil && a.builtinLastSent.Peek() != "" {
				a.syncBuiltinKeyboardState()
			}
			if a.pad.haptic != nil {
				a.pad.haptic.Success()
			}
		}
		return
	case "preedit":
		cursor := -1
		if ev.Text != "" {
			if ev.Cursor != nil {
				cursor = *ev.Cursor
			} else {
				cursor = utf8.RuneCountInString(ev.Text)
			}
		}
		a.setBuiltinPreedit(ev.Text, cursor)
		if ev.Text == "" && a.mirror.pendingRemote != nil {
			queued := a.mirror.pendingRemote
			a.mirror.pendingRemote = nil
			a.receiveInputMirrorState(queued)
		}
		return
	case "commit":
		a.clearSecureFieldSubmit()
		if (a.builtinPreedit != nil && a.builtinPreedit.Peek() != "") || a.builtinPreeditCursorPeek() != -1 {
			a.setBuiltinPreedit("", -1)
		}
		text := strings.ReplaceAll(ev.Text, "\x00", "")
		if text == "" {
			return
		}
		mods := a.activeModifiers()
		runes := []rune(text)
		if len(mods) > 0 && len(runes) == 1 && runes[0] >= 32 && runes[0] <= 126 {
			key := strings.ToLower(string(runes[0]))
			if key == " " {
				key = "space"
			}
			if a.pad.send(command{Type: "key", Key: key, Modifiers: mods}) {
				a.consumeOnceModifiers()
				if a.pad.haptic != nil {
					a.pad.haptic.Success()
				}
			}
			return
		}
		if a.isMirrorEditing() {
			a.builtinMirrorInsert(text)
			return
		}
		if a.sendDirectTextChunks(text) {
			wasEmpty := a.builtinLastSent == nil || a.builtinLastSent.Peek() == ""
			a.setBuiltinLastSent(text)
			if wasEmpty && a.builtinLastSent != nil && a.builtinLastSent.Peek() != "" {
				a.syncBuiltinKeyboardState()
			}
		}
		return
	case "delete":
		a.clearSecureFieldSubmit()
		mods := a.activeModifiers()
		if len(mods) > 0 {
			if a.pad.send(command{Type: "key", Key: "backspace", Modifiers: mods}) {
				a.consumeOnceModifiers()
			}
			return
		}
		if a.isMirrorEditing() {
			a.builtinMirrorDelete()
			return
		}
		a.pad.send(command{Type: "key", Key: "backspace"})
		return
	case "space":
		a.clearSecureFieldSubmit()
		mods := a.activeModifiers()
		if len(mods) > 0 {
			if a.pad.send(command{Type: "key", Key: "space", Modifiers: mods}) {
				a.consumeOnceModifiers()
			}
			return
		}
		if a.isMirrorEditing() {
			a.builtinMirrorInsert(" ")
			return
		}
		a.pad.send(command{Type: "key", Key: "space"})
		return
	case "enter":
		if a.isMirrorEditing() && (a.mirror.dirty || a.mirror.debounceCancel != nil) {
			a.flushInputMirrorEdit()
		}
		if a.pad.send(command{Type: "key", Key: "enter", Modifiers: a.activeModifiers()}) {
			a.noteSecureFieldSubmit()
			a.consumeOnceModifiers()
			if a.pad.haptic != nil {
				a.pad.haptic.Success()
			}
		}
		return
	case "moveCursor":
		if ev.Delta == 0 {
			return
		}
		if a.isMirrorEditing() && len(a.activeModifiers()) == 0 {
			a.builtinMirrorMoveCursor(ev.Delta)
			return
		}
		key := "right"
		steps := ev.Delta
		if steps < 0 {
			key = "left"
			steps = -steps
		}
		steps = min(steps, 12)
		mods := a.activeModifiers()
		sent := false
		for range steps {
			if a.pad.send(command{Type: "key", Key: key, Modifiers: mods}) {
				sent = true
			}
		}
		if sent && len(mods) > 0 {
			a.consumeOnceModifiers()
		}
	}
}

func (a *app) builtinKeyboardSpacer() {
	ui.Show(func() bool {
		return a.composerModeValue() == "keyboard" &&
			a.activeKeyboardSource() == keyboardSourceBuiltin &&
			a.builtinKbdHeight != nil &&
			a.builtinKbdHeight.Get() > 0
	}, func() {
		ui.Box().Style(s.Width(s.Fill), s.NoShrink(true), s.Dynamic(func() s.Attr {
			h := a.builtinKbdHeight.Get()
			if h < 0 {
				h = 0
			}
			return s.Height(h)
		}))
	})
}
