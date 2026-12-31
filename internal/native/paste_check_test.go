package native

import (
	"errors"
	"reflect"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/ybbapp/mypeless/internal/domain"
)

type fakeVerifyingDesktop struct {
	*fakeDesktop
	target      pasteTarget
	readings    []fieldReading
	readIdx     int
	focusMoved  bool
	secureInput bool
	postKeys    []domain.KeyPress
	released    int
}

func (f *fakeVerifyingDesktop) secureInputEnabled() bool { return f.secureInput }

func (f *fakeVerifyingDesktop) capturePasteTarget(pid int) pasteTarget {
	t := f.target
	t.pid = pid
	return t
}

func (f *fakeVerifyingDesktop) readPasteField(pasteTarget) fieldReading {
	if len(f.readings) == 0 {
		return f.target.before
	}
	idx := f.readIdx
	if idx >= len(f.readings) {
		idx = len(f.readings) - 1
	} else {
		f.readIdx++
	}
	return f.readings[idx]
}

func (f *fakeVerifyingDesktop) pasteFocusMoved(pasteTarget) bool { return f.focusMoved }

func (f *fakeVerifyingDesktop) releasePasteTarget(pasteTarget) { f.released++ }

func (f *fakeVerifyingDesktop) postKeyPress(pid int, key domain.KeyPress) error {
	if pid != f.app.ProcessID {
		return domain.ErrTargetChanged
	}
	f.postKeys = append(f.postKeys, key)
	return nil
}

func newVerifyingTestBridge(target pasteTarget) (*bridge, *fakeVerifyingDesktop) {
	base := &fakeDesktop{
		app:    domain.ActiveAppContext{ProcessID: 42, BundleID: "test.editor", TargetToken: "focus-1"},
		access: domain.PermissionGranted,
		board: clipboardSnapshot{change: 4, items: [][]clipboardFlavor{
			{{kind: "public.utf8-plain-text", data: []byte("original")}},
		}},
	}
	fd := &fakeVerifyingDesktop{fakeDesktop: base, target: target}
	b := &bridge{
		platform:       func() (desktop, error) { return fd, nil },
		pasteDelay:     250 * time.Millisecond,
		verifyTimeout:  1000 * time.Millisecond,
		verifyInterval: 25 * time.Millisecond,
		postPasteDelay: 120 * time.Millisecond,
	}
	return b, fd
}

func readableValue(s string, loc, selLen int) fieldReading {
	return fieldReading{
		ValueLen:    intPtr(utf16Len(s)),
		ValueDigest: uint64Ptr(digestString(s)),
		SelLocation: intPtr(loc),
		SelLength:   intPtr(selLen),
	}
}

func TestCompareFieldReadings(t *testing.T) {
	empty := fieldReading{}
	before := readableValue("hello", 5, 0)
	same := readableValue("hello", 5, 0)
	lenChanged := readableValue("hello world", 11, 0)
	digestOnly := readableValue("hallo", 5, 0)
	caretOnly := readableValue("hello", 3, 0)
	markerBefore := fieldReading{MarkerHash: uint64Ptr(101)}
	markerAfter := fieldReading{MarkerHash: uint64Ptr(202)}
	lenOnlyBefore := fieldReading{ValueLen: intPtr(250_000)}
	lenOnlyAfter := fieldReading{ValueLen: intPtr(250_005)}

	cases := []struct {
		name         string
		before       fieldReading
		after        fieldReading
		includeCaret bool
		want         fieldChange
	}{
		{"unreadable before", empty, before, true, fieldUnreadable},
		{"unreadable after", before, empty, true, fieldUnreadable},
		{"mismatched attributes", lenOnlyBefore, markerAfter, true, fieldUnreadable},
		{"same value and caret", before, same, true, fieldSame},
		{"length changed", before, lenChanged, true, fieldChanged},
		{"digest changed same length", before, digestOnly, false, fieldChanged},
		{"caret moved with includeCaret", before, caretOnly, true, fieldChanged},
		{"caret moved without includeCaret", before, caretOnly, false, fieldSame},
		{"marker moved with includeCaret", markerBefore, markerAfter, true, fieldChanged},
		{"marker moved without includeCaret", markerBefore, markerAfter, false, fieldUnreadable},
		{"large value count only changed", lenOnlyBefore, lenOnlyAfter, false, fieldChanged},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := compareFieldReadings(tc.before, tc.after, tc.includeCaret); got != tc.want {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
}

func TestResolvePasteOutcomeAndRestoreWait(t *testing.T) {
	before := readableValue("hello", 5, 0)
	same := readableValue("hello", 5, 0)
	valChanged := readableValue("hello!", 6, 0)
	caretOnly := readableValue("hello", 2, 0)

	if got := resolvePasteOutcome(true, before, valChanged, false, "", false, false); got != pasteCheckInserted {
		t.Fatalf("sawChange outcome = %q, want inserted", got)
	}
	if got := resolvePasteOutcome(false, fieldReading{}, fieldReading{}, false, "", false, false); got != pasteCheckUnverifiable {
		t.Fatalf("unreadable outcome = %q, want unverifiable", got)
	}
	if got := resolvePasteOutcome(false, before, same, true, "", false, false); got != pasteCheckUnverifiable {
		t.Fatalf("focusMoved outcome = %q, want unverifiable", got)
	}
	if got := resolvePasteOutcome(false, before, same, false, "AXWebArea", false, false); got != pasteCheckUnverifiable {
		t.Fatalf("AXWebArea without secureInput = %q, want unverifiable", got)
	}
	if got := resolvePasteOutcome(false, before, same, false, "AXTextArea", true, false); got != pasteCheckUnverifiable {
		t.Fatalf("editableRegion without secureInput = %q, want unverifiable", got)
	}
	if got := resolvePasteOutcome(false, before, same, false, "AXWebArea", false, true); got != pasteCheckUnchanged {
		t.Fatalf("AXWebArea with secureInput = %q, want unchanged", got)
	}
	if got := resolvePasteOutcome(false, before, same, false, "AXTextField", false, false); got != pasteCheckUnchanged {
		t.Fatalf("native field unchanged = %q, want unchanged", got)
	}

	if wait := restoreWaitDuration(before, valChanged, 50*time.Millisecond, time.Second, 250*time.Millisecond); wait != 100*time.Millisecond {
		t.Fatalf("early value change wait = %v, want 100ms", wait)
	}
	if wait := restoreWaitDuration(before, valChanged, 200*time.Millisecond, time.Second, 250*time.Millisecond); wait != 0 {
		t.Fatalf("late value change wait = %v, want 0", wait)
	}
	if wait := restoreWaitDuration(before, caretOnly, 50*time.Millisecond, time.Second, 250*time.Millisecond); wait != 950*time.Millisecond {
		t.Fatalf("caret-only wait = %v, want 950ms", wait)
	}
	if wait := restoreWaitDuration(fieldReading{}, fieldReading{}, 0, time.Second, 250*time.Millisecond); wait != time.Second {
		t.Fatalf("unverifiable wait = %v, want 1s", wait)
	}
}

func TestDigestMarkerPartsAndUTF16Len(t *testing.T) {
	if _, ok := digestMarkerParts(nil); ok {
		t.Fatal("empty markers should not report a valid hash")
	}
	h1, ok1 := digestMarkerParts([][]byte{{1, 2}, {3}})
	h2, ok2 := digestMarkerParts([][]byte{{1}, {2, 3}})
	if !ok1 || !ok2 || h1 == h2 {
		t.Fatalf("marker boundary shift collided: h1=%d ok1=%t h2=%d ok2=%t", h1, ok1, h2, ok2)
	}
	if got := utf16Len("a中🙂"); got != 4 {
		t.Fatalf("utf16Len = %d, want 4", got)
	}
}

func TestPasteVerifyChangedRestoresEarlyAndPostsReturn(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		before := readableValue("hi", 2, 0)
		b, fd := newVerifyingTestBridge(pasteTarget{role: "AXTextArea", before: before})
		fd.readings = []fieldReading{before, readableValue("hi world", 8, 0)}
		original := fd.board.items
		returnKey := domain.KeyPress{KeyCode: 36}

		start := time.Now()
		res, err := b.InjectText(t.Context(), domain.InjectionRequest{
			Target:           fd.app,
			Method:           domain.OutputClipboardPaste,
			Text:             " world",
			ProtectClipboard: true,
			PostPasteKeys:    []domain.KeyPress{returnKey},
		})
		elapsed := time.Since(start)
		if err != nil || res.Status != domain.OutputInserted || res.PostPasteSkipped {
			t.Fatalf("res = %+v, err = %v", res, err)
		}
		if elapsed != 120*time.Millisecond {
			t.Fatalf("expected post-paste delay settle at 120ms, got %v", elapsed)
		}
		if !slices.Equal(fd.postKeys, []domain.KeyPress{returnKey}) {
			t.Fatalf("postKeys = %+v, want [%+v]", fd.postKeys, returnKey)
		}
		b.inject.Lock()
		restoresBefore := fd.restoreCalls
		b.inject.Unlock()
		if fd.released != 1 || restoresBefore != 0 {
			t.Fatalf("released=%d restoreCalls=%d", fd.released, restoresBefore)
		}
		// Total 150ms since paste -> early restore fires 30ms later.
		time.Sleep(30 * time.Millisecond)
		synctest.Wait()
		b.inject.Lock()
		restoresAfter := fd.restoreCalls
		itemsAfter := fd.board.items
		b.inject.Unlock()
		if restoresAfter != 1 || !reflect.DeepEqual(itemsAfter, original) {
			t.Fatalf("expected early restore at 150ms: restoreCalls=%d board=%+v", restoresAfter, itemsAfter)
		}
	})
}

func TestPasteVerifyCaretOnlyWaitsFullRestoreWindow(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		before := readableValue("hello", 5, 0)
		b, fd := newVerifyingTestBridge(pasteTarget{role: "AXTextArea", before: before})
		fd.readings = []fieldReading{readableValue("hello", 10, 0)}
		returnKey := domain.KeyPress{KeyCode: 36}

		res, err := b.InjectText(t.Context(), domain.InjectionRequest{
			Target:           fd.app,
			Method:           domain.OutputClipboardPaste,
			Text:             "world",
			ProtectClipboard: true,
			PostPasteKeys:    []domain.KeyPress{returnKey},
		})
		if err != nil || res.Status != domain.OutputInserted {
			t.Fatalf("res = %+v, err = %v", res, err)
		}
		if !slices.Equal(fd.postKeys, []domain.KeyPress{returnKey}) {
			t.Fatalf("postKeys = %+v, want return key", fd.postKeys)
		}
		time.Sleep(200 * time.Millisecond)
		synctest.Wait()
		b.inject.Lock()
		restoresEarly := fd.restoreCalls
		b.inject.Unlock()
		if restoresEarly != 0 {
			t.Fatalf("caret-only change restored too early: %d", restoresEarly)
		}
		time.Sleep(700 * time.Millisecond)
		synctest.Wait()
		b.inject.Lock()
		restoresAfter := fd.restoreCalls
		b.inject.Unlock()
		if restoresAfter != 1 {
			t.Fatalf("expected restore after verify window: %d", restoresAfter)
		}
	})
}

func TestPasteVerifyUnchangedRestoresProtectedClipboardAndSkipsAutoEnter(t *testing.T) {
	for _, secureInput := range []bool{false, true} {
		name := "plain_unchanged"
		wantErr := domain.ErrPasteUnconfirmed
		wantKey := "errors.paste_unconfirmed"
		if secureInput {
			name = "secure_input_unchanged"
			wantErr = domain.ErrSecureInput
			wantKey = "errors.secure_input"
		}
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				before := readableValue("existing", 8, 0)
				b, fd := newVerifyingTestBridge(pasteTarget{role: "AXTextField", before: before})
				fd.readings = []fieldReading{before}
				fd.secureInput = secureInput

				res, err := b.InjectText(t.Context(), domain.InjectionRequest{
					Target:           fd.app,
					Method:           domain.OutputClipboardPaste,
					Text:             "new dictation",
					ProtectClipboard: true,
					PostPasteKeys:    []domain.KeyPress{{KeyCode: 36}},
				})
				if !errors.Is(err, wantErr) || res.Status != domain.OutputFailed ||
					res.Message.Key != wantKey || !res.PostPasteSkipped || res.SecureInput != secureInput {
					t.Fatalf("res = %+v, err = %v, wantErr = %v key = %q", res, err, wantErr, wantKey)
				}
				if len(fd.postKeys) != 0 {
					t.Fatalf("auto-Enter must be skipped on unchanged paste, got %+v", fd.postKeys)
				}
				if fd.restoreCalls != 1 {
					t.Fatalf("protected clipboard must be restored on failed paste: restoreCalls=%d", fd.restoreCalls)
				}
			})
		})
	}
}

func TestPasteVerifyUnverifiableDoesNotFalseFail(t *testing.T) {
	for _, tc := range []struct {
		name       string
		target     pasteTarget
		focusMoved bool
	}{
		{"terminal unreadable AX", pasteTarget{role: "AXTextArea", before: fieldReading{}}, false},
		{"web area unchanged", pasteTarget{role: "AXWebArea", before: readableValue("x", 1, 0)}, false},
		{"editable region unchanged", pasteTarget{role: "AXGroup", editableRegion: true, before: readableValue("x", 1, 0)}, false},
		{"focus moved while verifying", pasteTarget{role: "AXTextField", before: readableValue("x", 1, 0)}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				b, fd := newVerifyingTestBridge(tc.target)
				fd.readings = []fieldReading{tc.target.before}
				fd.focusMoved = tc.focusMoved
				res, err := b.InjectText(t.Context(), domain.InjectionRequest{
					Target:           fd.app,
					Method:           domain.OutputClipboardPaste,
					Text:             "hello terminal",
					ProtectClipboard: true,
					PostPasteKeys:    []domain.KeyPress{{KeyCode: 36}},
				})
				if err != nil || res.Status != domain.OutputInserted || res.PostPasteSkipped {
					t.Fatalf("%s: res = %+v, err = %v", tc.name, res, err)
				}
				if len(fd.postKeys) != 1 {
					t.Fatalf("%s: postKeys = %+v, want 1", tc.name, fd.postKeys)
				}
			})
		})
	}
}

func TestSecureFieldNeverWritten(t *testing.T) {
	for _, method := range []domain.OutputMethod{domain.OutputClipboardPaste, domain.OutputKeyboard} {
		t.Run(string(method), func(t *testing.T) {
			b, fd := newVerifyingTestBridge(pasteTarget{
				role:        "AXTextField",
				subrole:     "AXSecureTextField",
				secureField: true,
				before:      readableValue("secret", 6, 0),
			})
			res, err := b.InjectText(t.Context(), domain.InjectionRequest{
				Target:           fd.app,
				Method:           method,
				Text:             "should not write",
				ProtectClipboard: true,
			})
			if !errors.Is(err, domain.ErrSecureField) || res.Status != domain.OutputFailed ||
				res.Message.Key != "errors.secure_field" {
				t.Fatalf("res = %+v, err = %v", res, err)
			}
			if fd.writes != 0 || fd.pastes != 0 || len(fd.prepared) != 0 || len(fd.typed) != 0 {
				t.Fatalf("secure field was touched: writes=%d pastes=%d prepared=%v typed=%v",
					fd.writes, fd.pastes, fd.prepared, fd.typed)
			}
		})
	}
}

func TestPasteAndTypeFailureWithSecureInputDiagnosesCause(t *testing.T) {
	t.Run("paste failure restores protected clipboard", func(t *testing.T) {
		b, fd := newVerifyingTestBridge(pasteTarget{role: "AXTextField", before: readableValue("", 0, 0)})
		fd.secureInput = true
		fd.pasteErr = errors.New("event blocked")
		res, err := b.InjectText(t.Context(), domain.InjectionRequest{
			Target:           fd.app,
			Method:           domain.OutputClipboardPaste,
			Text:             "hello",
			ProtectClipboard: true,
			PostPasteKeys:    []domain.KeyPress{{KeyCode: 36}},
		})
		if !errors.Is(err, domain.ErrSecureInput) || res.Status != domain.OutputFailed ||
			!res.SecureInput || !res.PostPasteSkipped || fd.restoreCalls != 1 {
			t.Fatalf("res = %+v, err = %v, restoreCalls = %d", res, err, fd.restoreCalls)
		}
	})

	t.Run("type failure preserves partial status", func(t *testing.T) {
		b, fd := newVerifyingTestBridge(pasteTarget{role: "AXTextField", before: readableValue("", 0, 0)})
		fd.secureInput = true
		fd.failTypeAt = 2
		res, err := b.InjectText(t.Context(), domain.InjectionRequest{
			Target: fd.app,
			Method: domain.OutputKeyboard,
			Text:   "1234567890123456789012345",
		})
		if !errors.Is(err, domain.ErrSecureInput) || res.Status != domain.OutputPartial || !res.SecureInput {
			t.Fatalf("res = %+v, err = %v", res, err)
		}
	})
}

func TestNonEditableFieldBlockedBeforeKeyboardOrPaste(t *testing.T) {
	cases := []struct {
		name     string
		target   pasteTarget
		editable bool
	}{
		{"finder no element", pasteTarget{bundleID: "com.apple.finder"}, false},
		{"desktop window", pasteTarget{bundleID: "com.apple.finder", hasElement: true, role: "AXWindow"}, false},
		{"button focused", pasteTarget{bundleID: "com.apple.Safari", hasElement: true, role: "AXButton"}, false},
		{"static web page", pasteTarget{bundleID: "com.apple.Safari", hasElement: true, role: "AXWebArea"}, false},
		{"editable web area", pasteTarget{bundleID: "com.apple.Safari", hasElement: true, role: "AXWebArea", editableRegion: true}, true},
		{"terminal without AX element", pasteTarget{bundleID: "com.mitchellh.ghostty"}, true},
		{"herdr terminal window", pasteTarget{bundleID: "dev.herdr.app", hasElement: true, role: "AXWindow"}, true},
		{"wechat without AX element", pasteTarget{bundleID: "com.tencent.xinWeChat"}, true},
		{"wechat window container", pasteTarget{bundleID: "com.tencent.xinWeChat", hasElement: true, role: "AXWindow"}, true},
		{"wechat button still blocked", pasteTarget{bundleID: "com.tencent.xinWeChat", hasElement: true, role: "AXButton"}, false},
		{"native text field", pasteTarget{bundleID: "com.apple.Notes", hasElement: true, role: "AXTextField"}, true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := isEditablePasteTarget(tc.target); got != tc.editable {
				t.Fatalf("isEditablePasteTarget(%+v) = %v, want %v", tc.target, got, tc.editable)
			}
			if tc.editable {
				return
			}
			for _, method := range []domain.OutputMethod{domain.OutputKeyboard, domain.OutputClipboardPaste} {
				b, fd := newVerifyingTestBridge(tc.target)
				res, err := b.InjectText(t.Context(), domain.InjectionRequest{
					Target:           fd.app,
					Method:           method,
					Text:             "do not swallow me",
					ProtectClipboard: true,
				})
				if !errors.Is(err, domain.ErrNoEditableField) || res.Status != domain.OutputFailed || res.Message.Key != "errors.no_editable_field" {
					t.Fatalf("%s (%s): res=%+v err=%v, want ErrNoEditableField", tc.name, method, res, err)
				}
				if fd.writes != 0 || fd.pastes != 0 || len(fd.typed) != 0 || len(fd.prepared) != 0 {
					t.Fatalf("%s (%s): non-editable target was touched: writes=%d pastes=%d typed=%v", tc.name, method, fd.writes, fd.pastes, fd.typed)
				}
			}
		})
	}
}
