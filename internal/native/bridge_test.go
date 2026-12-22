package native

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"
	"unicode/utf16"

	"github.com/ybbapp/mypeless/internal/domain"
)

type fakeDesktop struct {
	desktop
	app             domain.ActiveAppContext
	access          domain.PermissionState
	activeCaptures  []bool
	prepared        []domain.InjectionMode
	typed        [][]uint16
	failTypeAt   int
	pastes       int
	pasteErr     error
	beforeWrite  func()
	afterWrite   func()
	clip            string
	board           clipboardSnapshot
	restoreCalls    int
	writes          int
	transientWrites []bool
}

func (f *fakeDesktop) activeApp(capture bool) (domain.ActiveAppContext, error) {
	f.activeCaptures = append(f.activeCaptures, capture)
	return f.app, nil
}
func (f *fakeDesktop) permission(domain.Permission) domain.PermissionState { return f.access }

func (f *fakeDesktop) prepare(req domain.InjectionRequest) error {
	if err := validateTarget(req.Target, f.app); err != nil {
		return err
	}
	f.prepared = append(f.prepared, req.Mode)
	return nil
}

func (f *fakeDesktop) typeText(pid int, units []uint16) error {
	if pid != f.app.ProcessID {
		return domain.ErrTargetChanged
	}
	if f.failTypeAt == len(f.typed)+1 {
		return errors.New("cannot create keyboard event")
	}
	f.typed = append(f.typed, slices.Clone(units))
	return nil
}

func (f *fakeDesktop) paste(pid int) error {
	if pid != f.app.ProcessID {
		return domain.ErrTargetChanged
	}
	f.pastes++
	return f.pasteErr
}

func (f *fakeDesktop) clipboardWrite(text string, expected *int, transient bool) (*int, error) {
	if f.beforeWrite != nil {
		f.beforeWrite()
	}
	if expected != nil && f.board.change != *expected {
		return nil, errClipboardChanged
	}
	f.writes++
	f.transientWrites = append(f.transientWrites, transient)
	f.board.change++
	f.clip = text
	f.board.items = [][]clipboardFlavor{{{kind: "public.utf8-plain-text", data: []byte(text)}}}
	if f.afterWrite != nil {
		f.afterWrite()
	}
	change := f.board.change
	return &change, nil
}

func (f *fakeDesktop) clipboardSnapshot() (clipboardSnapshot, error) { return f.board, nil }
func (f *fakeDesktop) clipboardChange() int                          { return f.board.change }

func (f *fakeDesktop) clipboardRestore(snapshot clipboardSnapshot, expected int) error {
	if f.board.change == expected {
		f.restoreCalls++
		f.board.items = snapshot.items
		f.board.change++
	}
	return nil
}

func testBridge() (*bridge, *fakeDesktop) {
	f := &fakeDesktop{
		app:    domain.ActiveAppContext{ProcessID: 42, BundleID: "test.editor", TargetToken: "focus-1"},
		access: domain.PermissionGranted,
		board: clipboardSnapshot{change: 4, items: [][]clipboardFlavor{
			{{kind: "public.utf8-plain-text", data: []byte("original")}, {kind: "public.rtf", data: []byte("rich text")}},
			{{kind: "public.png", data: []byte{0x89, 0x50, 0x4e, 0x47}}},
		}},
	}
	return &bridge{platform: func() (desktop, error) { return f, nil }}, f
}

func TestAutoOutputPrefersKeyboardAndUsesTransientPasteFallback(t *testing.T) {
	if maxAutoKeyboardUTF16Units != 1200 {
		t.Fatalf("maxAutoKeyboardUTF16Units = %d, want 1200", maxAutoKeyboardUTF16Units)
	}
	for _, tt := range []struct {
		name  string
		text  string
		paste bool
	}{
		{"short ASCII", "short text", false},
		{"Chinese text", "你好，这是一段中文语音输入测试。", false},
		{"emoji and mixed", "hello 🙂 世界", false},
		{"1000-char single-line ASCII", strings.Repeat("a", 1000), false},
		{"long ASCII under limit", strings.Repeat("a", maxAutoKeyboardUTF16Units), false},
		{"Chinese at limit", strings.Repeat("中", maxAutoKeyboardUTF16Units), false},
		{"multiline", "first\nsecond", true},
		{"tab character", "first\tsecond", true},
		{"ASCII over 1200 limit", strings.Repeat("a", 1201), true},
		{"Chinese over limit", strings.Repeat("中", maxAutoKeyboardUTF16Units+1), true},
		{"surrogate pairs over limit", strings.Repeat("🙂", maxAutoKeyboardUTF16Units/2+1), true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			b, f := testBridge()
			res, err := b.InjectText(t.Context(), domain.InjectionRequest{
				Target: f.app, Text: tt.text, Method: domain.OutputAuto,
				Mode: domain.InjectReplaceSelection, ProtectClipboard: true,
			})
			wantWrites := 0
			if tt.paste {
				wantWrites = 1
			}
			if err != nil || res.Status != domain.OutputInserted || (f.pastes == 1) != tt.paste ||
				f.writes != wantWrites || !slices.Equal(f.prepared, []domain.InjectionMode{domain.InjectReplaceSelection}) {
				t.Errorf("%q: result = %+v, err = %v, paste calls = %d, writes = %d, modes = %v",
					tt.text, res, err, f.pastes, f.writes, f.prepared)
			}
			if tt.paste {
				if !slices.Equal(f.transientWrites, []bool{true}) {
					t.Errorf("paste transient flags = %v, want [true]", f.transientWrites)
				}
			} else {
				var decoded strings.Builder
				for _, chunk := range f.typed {
					decoded.WriteString(string(utf16.Decode(chunk)))
				}
				if decoded.String() != tt.text {
					t.Errorf("typed = %q, want %q", decoded.String(), tt.text)
				}
			}
		})
	}
}

func TestInjectionRejectsChangedPIDBundleOrFocus(t *testing.T) {
	for _, target := range []domain.ActiveAppContext{
		{ProcessID: 41, BundleID: "test.editor"},
		{ProcessID: 42, BundleID: "other.editor"},
		{ProcessID: 42, TargetToken: "focus-2"},
	} {
		for _, method := range []domain.OutputMethod{domain.OutputKeyboard, domain.OutputClipboardPaste, domain.OutputClipboardOnly} {
			b, f := testBridge()
			res, err := b.InjectText(t.Context(), domain.InjectionRequest{Target: target, Method: method, Text: "text"})
			if !errors.Is(err, domain.ErrTargetChanged) || res.Status != domain.OutputFailed ||
				f.writes != 0 || len(f.prepared) != 0 || len(f.typed) != 0 {
				t.Errorf("%+v via %s: result = %+v, err = %v, clipboard writes = %d, modes = %v", target, method, res, err, f.writes, f.prepared)
			}
		}
	}
}

func TestExplicitKeyboardKeepsSurrogatePairsAndReportsPartial(t *testing.T) {
	text := strings.Repeat("a", 19) + "🙂" + strings.Repeat("中", 19)
	for _, failAt := range []int{0, 2} {
		b, f := testBridge()
		f.failTypeAt = failAt
		res, err := b.InjectText(t.Context(), domain.InjectionRequest{
			Target: f.app, Method: domain.OutputKeyboard, Mode: domain.InjectAtCursor, Text: text,
		})
		if failAt != 0 {
			if err == nil || res.Status != domain.OutputPartial || len(f.typed) != 1 || len(f.typed[0]) != 19 {
				t.Fatalf("partial output = %+v, err = %v, chunks = %v", res, err, f.typed)
			}
			continue
		}
		var decoded strings.Builder
		for _, chunk := range f.typed {
			decoded.WriteString(string(utf16.Decode(chunk)))
		}
		if err != nil || res.Status != domain.OutputInserted || decoded.String() != text || f.writes != 0 {
			t.Fatalf("keyboard output = %q, result = %+v, err = %v", decoded.String(), res, err)
		}
	}
}

func TestProtectedPasteRestoresAllFlavors(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b, f := testBridge()
		b.pasteDelay = 250 * time.Millisecond
		original := f.board.items
		start := time.Now()
		res, err := b.InjectText(t.Context(), domain.InjectionRequest{
			Target: f.app, Method: domain.OutputClipboardPaste, Text: "中文", ProtectClipboard: true,
		})
		b.inject.Lock()
		restoresBefore := f.restoreCalls
		b.inject.Unlock()
		if err != nil || res.Status != domain.OutputInserted || f.pastes != 1 || restoresBefore != 0 || time.Since(start) != 0 {
			t.Fatalf("paste did not return before restore: result = %+v, error = %v, restores = %d, elapsed = %v", res, err, restoresBefore, time.Since(start))
		}
		time.Sleep(b.pasteDelay)
		synctest.Wait()
		b.inject.Lock()
		restoresAfter := f.restoreCalls
		itemsAfter := f.board.items
		b.inject.Unlock()
		if restoresAfter != 1 || !reflect.DeepEqual(itemsAfter, original) {
			t.Fatalf("restores = %d, clipboard = %+v", restoresAfter, f.board)
		}
	})
}

func TestProtectedPasteLeavesLaterClipboardWriteAlone(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b, f := testBridge()
		b.pasteDelay = 250 * time.Millisecond
		res, err := b.InjectText(t.Context(), domain.InjectionRequest{
			Target: f.app, Method: domain.OutputClipboardPaste, Text: "中文", ProtectClipboard: true,
		})
		if err := b.ClipboardWrite(t.Context(), "中文"); err != nil {
			t.Fatal(err)
		}
		time.Sleep(b.pasteDelay)
		synctest.Wait()
		if err != nil || res.Status != domain.OutputInserted || f.restoreCalls != 0 || f.writes != 2 ||
			!slices.Equal(f.transientWrites, []bool{true, false}) {
			t.Fatalf("result = %+v, error = %v, restore calls = %d, writes = %d, transient = %v", res, err, f.restoreCalls, f.writes, f.transientWrites)
		}
	})
}

func TestRapidProtectedPastesRestoreOriginalAfterLastPaste(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b, f := testBridge()
		b.pasteDelay = 250 * time.Millisecond
		original := f.board.items
		req := domain.InjectionRequest{Target: f.app, Method: domain.OutputClipboardPaste, Text: "first", ProtectClipboard: true}
		if _, err := b.InjectText(t.Context(), req); err != nil {
			t.Fatal(err)
		}
		time.Sleep(b.pasteDelay / 2)
		req.Text = "second"
		if _, err := b.InjectText(t.Context(), req); err != nil {
			t.Fatal(err)
		}
		time.Sleep(b.pasteDelay / 2)
		synctest.Wait()
		b.inject.Lock()
		restoresMid := f.restoreCalls
		midData := string(f.board.items[0][0].data)
		b.inject.Unlock()
		if restoresMid != 0 || midData != req.Text {
			t.Fatalf("first timer touched second paste: restores = %d, clipboard = %+v", restoresMid, f.board)
		}
		time.Sleep(b.pasteDelay / 2)
		synctest.Wait()
		b.inject.Lock()
		restoresFinal := f.restoreCalls
		finalItems := f.board.items
		b.inject.Unlock()
		if f.pastes != 2 || restoresFinal != 1 || !reflect.DeepEqual(finalItems, original) {
			t.Fatalf("pastes = %d, restores = %d, clipboard = %+v", f.pastes, restoresFinal, f.board)
		}
	})
}

func TestClipboardChangeWhilePreparingPasteIsNotOverwritten(t *testing.T) {
	b, f := testBridge()
	f.beforeWrite = func() { f.board.change++ }
	res, err := b.InjectText(t.Context(), domain.InjectionRequest{
		Target: f.app, Method: domain.OutputClipboardPaste, Text: "中文", ProtectClipboard: true,
	})
	if !errors.Is(err, errClipboardChanged) || res.Status != domain.OutputFailed ||
		f.writes != 0 || f.pastes != 0 || f.restoreCalls != 0 {
		t.Fatalf("result = %+v, error = %v, writes = %d, pastes = %d, restores = %d", res, err, f.writes, f.pastes, f.restoreCalls)
	}
}

func TestProtectedPasteRestoresOnCancellationOrFailure(t *testing.T) {
	for _, cancelled := range []bool{false, true} {
		b, f := testBridge()
		original := f.board.items
		ctx, cancel := context.WithCancel(t.Context())
		wantErr := errors.New("injection failed")
		if cancelled {
			wantErr, f.afterWrite = context.Canceled, cancel
		} else {
			f.pasteErr = wantErr
		}
		res, err := b.InjectText(ctx, domain.InjectionRequest{
			Target: f.app, Method: domain.OutputClipboardPaste, Text: "中文", ProtectClipboard: true,
		})
		cancel()
		if !errors.Is(err, wantErr) || res.Status != domain.OutputFailed ||
			f.restoreCalls != 1 || !reflect.DeepEqual(f.board.items, original) {
			t.Fatalf("cancel = %v, result = %+v, err = %v, restores = %d", cancelled, res, err, f.restoreCalls)
		}
	}
}

func TestClipboardOnlyDoesNotRequireAccessibility(t *testing.T) {
	b, f := testBridge()
	f.access = domain.PermissionDenied
	res, err := b.InjectText(t.Context(), domain.InjectionRequest{
		Method: domain.OutputClipboardOnly, Text: "keep on clipboard", ProtectClipboard: true,
	})
	if err != nil || res.Status != domain.OutputCopied || f.clip != "keep on clipboard" || f.restoreCalls != 0 || f.pastes != 0 ||
		!slices.Equal(f.transientWrites, []bool{false}) {
		t.Fatalf("result = %+v, err = %v, clipboard = %q, transient = %v", res, err, f.clip, f.transientWrites)
	}
}

func TestPeekActiveAppUsesReadOnlyCaptureFlag(t *testing.T) {
	b, f := testBridge()
	got, err := b.PeekActiveApp(t.Context())
	if err != nil || got != f.app {
		t.Fatalf("PeekActiveApp() = (%+v, %v), want (%+v, nil)", got, err, f.app)
	}
	if _, err := b.ActiveApp(t.Context()); err != nil {
		t.Fatalf("ActiveApp() unexpected error: %v", err)
	}
	if !slices.Equal(f.activeCaptures, []bool{false, true}) {
		t.Fatalf("activeApp capture flags = %v, want [false true]", f.activeCaptures)
	}

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := b.PeekActiveApp(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled PeekActiveApp() err = %v, want context.Canceled", err)
	}
}

type fakeSoftNewlineDesktop struct {
	*fakeDesktop
	softNewlines   int
	events         []string
	omitLiveTitle  bool
	onType         func(chunk string)
	onSoftNewline  func(count int)
	softNewlineErr error
}

func (f *fakeSoftNewlineDesktop) activeApp(capture bool) (domain.ActiveAppContext, error) {
	app, err := f.fakeDesktop.activeApp(capture)
	if !capture && f.omitLiveTitle {
		app.WindowTitle = ""
	}
	return app, err
}

func (f *fakeSoftNewlineDesktop) typeText(pid int, units []uint16) error {
	if err := f.fakeDesktop.typeText(pid, units); err != nil {
		return err
	}
	chunk := string(utf16.Decode(units))
	f.events = append(f.events, "text:"+chunk)
	if f.onType != nil {
		f.onType(chunk)
	}
	return nil
}

func (f *fakeSoftNewlineDesktop) typeSoftNewline(pid int) error {
	if pid != f.app.ProcessID {
		return domain.ErrTargetChanged
	}
	if f.softNewlineErr != nil {
		return f.softNewlineErr
	}
	f.softNewlines++
	f.events = append(f.events, "soft_newline")
	if f.onSoftNewline != nil {
		f.onSoftNewline(f.softNewlines)
	}
	return nil
}

func testSoftNewlineBridge(app domain.ActiveAppContext) (*bridge, *fakeSoftNewlineDesktop) {
	_, base := testBridge()
	base.app = app
	fd := &fakeSoftNewlineDesktop{fakeDesktop: base}
	return &bridge{platform: func() (desktop, error) { return fd, nil }}, fd
}

func TestOpenCodeMultilineUsesSoftNewlineTyping(t *testing.T) {
	targets := []struct {
		name          string
		target        domain.ActiveAppContext
		omitLiveTitle bool
	}{
		{
			name:   "standalone app name",
			target: domain.ActiveAppContext{ProcessID: 42, AppName: "OpenCode", BundleID: "com.example.editor", TargetToken: "focus-1"},
		},
		{
			name:   "bundle ID",
			target: domain.ActiveAppContext{ProcessID: 42, AppName: "Editor", BundleID: "ai.opencode.desktop", TargetToken: "focus-1"},
		},
		{
			name:          "Herdr tab with opencode window title and empty live title",
			target:        domain.ActiveAppContext{ProcessID: 42, AppName: "Herdr", BundleID: "dev.herdr.app", WindowTitle: "opencode — ~/atcode/plan", TargetToken: "focus-1"},
			omitLiveTitle: true,
		},
	}

	cases := []struct {
		name             string
		text             string
		wantSoftNewlines int
		wantEvents       []string
	}{
		{
			name:             "double newline paragraph break",
			text:             "line 1\n\nline 2",
			wantSoftNewlines: 2,
			wantEvents:       []string{"text:line 1", "soft_newline", "soft_newline", "text:line 2"},
		},
		{
			name:             "CRLF normalized to single soft newline",
			text:             "a\r\nb",
			wantSoftNewlines: 1,
			wantEvents:       []string{"text:a", "soft_newline", "text:b"},
		},
	}

	for _, targetCase := range targets {
		for _, tc := range cases {
			t.Run(targetCase.name+"/"+tc.name, func(t *testing.T) {
				b, fd := testSoftNewlineBridge(targetCase.target)
				fd.omitLiveTitle = targetCase.omitLiveTitle
				res, err := b.InjectText(t.Context(), domain.InjectionRequest{
					Target:           targetCase.target,
					Text:             tc.text,
					Method:           domain.OutputAuto,
					Mode:             domain.InjectAtCursor,
					ProtectClipboard: true,
				})
				if err != nil || res.Status != domain.OutputInserted {
					t.Fatalf("result = %+v, err = %v", res, err)
				}
				if fd.pastes != 0 || fd.writes != 0 {
					t.Fatalf("expected keyboard soft-newline typing without clipboard paste: pastes=%d writes=%d", fd.pastes, fd.writes)
				}
				if fd.softNewlines != tc.wantSoftNewlines {
					t.Fatalf("softNewlines = %d, want %d", fd.softNewlines, tc.wantSoftNewlines)
				}
				if !slices.Equal(fd.events, tc.wantEvents) {
					t.Fatalf("events = %v, want %v", fd.events, tc.wantEvents)
				}
			})
		}
	}

	t.Run("CRLF text at exact 1200 normalized UTF-16 limit uses soft newlines", func(t *testing.T) {
		app := domain.ActiveAppContext{ProcessID: 42, AppName: "OpenCode", BundleID: "ai.opencode.desktop", TargetToken: "focus-1"}
		b, fd := testSoftNewlineBridge(app)
		text := strings.Repeat("a", 600) + "\r\n" + strings.Repeat("b", 599)
		res, err := b.InjectText(t.Context(), domain.InjectionRequest{
			Target: app, Text: text, Method: domain.OutputAuto, ProtectClipboard: true,
		})
		if err != nil || res.Status != domain.OutputInserted || fd.pastes != 0 || fd.softNewlines != 1 {
			t.Fatalf("result = %+v, err = %v, pastes = %d, softNewlines = %d", res, err, fd.pastes, fd.softNewlines)
		}
	})
}

func TestOpenCodeSafetyInvariantNonOpenCodeTerminalsUsePaste(t *testing.T) {
	nonOpenCodeTargets := []domain.ActiveAppContext{
		{ProcessID: 42, AppName: "Herdr", BundleID: "dev.herdr.app", WindowTitle: "zsh", TargetToken: "focus-1"},
		{ProcessID: 42, AppName: "Terminal", BundleID: "com.apple.Terminal", WindowTitle: "bash — ~/work", TargetToken: "focus-1"},
		{ProcessID: 42, AppName: "iTerm2", BundleID: "com.googlecode.iterm2", WindowTitle: "zsh", TargetToken: "focus-1"},
		{ProcessID: 42, AppName: "Ghostty", BundleID: "com.mitchellh.ghostty", WindowTitle: "fish", TargetToken: "focus-1"},
	}
	for _, app := range nonOpenCodeTargets {
		t.Run(app.AppName, func(t *testing.T) {
			b, fd := testSoftNewlineBridge(app)
			res, err := b.InjectText(t.Context(), domain.InjectionRequest{
				Target: app, Text: "line 1\nline 2", Method: domain.OutputAuto, ProtectClipboard: true,
			})
			if err != nil || res.Status != domain.OutputInserted {
				t.Fatalf("result = %+v, err = %v", res, err)
			}
			if fd.pastes != 1 || fd.writes != 1 || fd.softNewlines != 0 || len(fd.typed) != 0 {
				t.Fatalf("non-OpenCode terminal %+v must use clipboard paste: pastes=%d writes=%d softNewlines=%d typed=%d",
					app, fd.pastes, fd.writes, fd.softNewlines, len(fd.typed))
			}
		})
	}
}

func TestOpenCodeMultilineFallsBackToPasteOnUnsupportedCharsOrLimit(t *testing.T) {
	app := domain.ActiveAppContext{ProcessID: 42, AppName: "OpenCode", BundleID: "ai.opencode.desktop", TargetToken: "focus-1"}
	cases := []struct {
		name   string
		method domain.OutputMethod
		text   string
	}{
		{"tab character", domain.OutputAuto, "line 1\n\tline 2"},
		{"standalone CR", domain.OutputAuto, "line 1\rline 2"},
		{"unicode line separator", domain.OutputAuto, "line 1\u2028line 2"},
		{"over 1200 UTF-16 units", domain.OutputAuto, strings.Repeat("a", 600) + "\n" + strings.Repeat("b", 600)},
		{"explicit paste method", domain.OutputClipboardPaste, "line 1\n\nline 2"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			b, fd := testSoftNewlineBridge(app)
			res, err := b.InjectText(t.Context(), domain.InjectionRequest{
				Target: app, Text: tc.text, Method: tc.method, ProtectClipboard: true,
			})
			if err != nil || res.Status != domain.OutputInserted {
				t.Fatalf("result = %+v, err = %v", res, err)
			}
			if fd.pastes != 1 || fd.softNewlines != 0 || len(fd.typed) != 0 {
				t.Fatalf("expected clipboard paste fallback: pastes=%d softNewlines=%d typed=%d", fd.pastes, fd.softNewlines, len(fd.typed))
			}
		})
	}

	t.Run("desktop without softNewlineTyper falls back to paste", func(t *testing.T) {
		b, f := testBridge()
		f.app = app
		res, err := b.InjectText(t.Context(), domain.InjectionRequest{
			Target: app, Text: "line 1\n\nline 2", Method: domain.OutputAuto, ProtectClipboard: true,
		})
		if err != nil || res.Status != domain.OutputInserted || f.pastes != 1 || len(f.typed) != 0 {
			t.Fatalf("result = %+v, err = %v, pastes = %d, typed = %d", res, err, f.pastes, len(f.typed))
		}
	})
}

func TestOpenCodeMultilineTargetChangedMidTypingReturnsPartial(t *testing.T) {
	app := domain.ActiveAppContext{ProcessID: 42, AppName: "Herdr", BundleID: "dev.herdr.app", WindowTitle: "opencode — ~/atcode/plan", TargetToken: "focus-1"}

	t.Run("target changes before soft newline", func(t *testing.T) {
		b, fd := testSoftNewlineBridge(app)
		fd.onType = func(string) {
			fd.app.TargetToken = "focus-2"
		}
		res, err := b.InjectText(t.Context(), domain.InjectionRequest{
			Target: app, Text: "line 1\n\nline 2", Method: domain.OutputAuto,
		})
		if !errors.Is(err, domain.ErrTargetChanged) || res.Status != domain.OutputPartial || res.Message.Key != "errors.target_changed" {
			t.Fatalf("result = %+v, err = %v, want OutputPartial + ErrTargetChanged", res, err)
		}
		if fd.softNewlines != 0 || fd.pastes != 0 || !slices.Equal(fd.events, []string{"text:line 1"}) {
			t.Fatalf("unexpected events after target change: softNewlines=%d pastes=%d events=%v", fd.softNewlines, fd.pastes, fd.events)
		}
	})

	t.Run("target changes after first soft newline", func(t *testing.T) {
		b, fd := testSoftNewlineBridge(app)
		fd.onSoftNewline = func(int) {
			fd.app.ProcessID = 99
		}
		res, err := b.InjectText(t.Context(), domain.InjectionRequest{
			Target: app, Text: "line 1\n\nline 2", Method: domain.OutputAuto,
		})
		if !errors.Is(err, domain.ErrTargetChanged) || res.Status != domain.OutputPartial || res.Message.Key != "errors.target_changed" {
			t.Fatalf("result = %+v, err = %v, want OutputPartial + ErrTargetChanged", res, err)
		}
		if fd.softNewlines != 1 || fd.pastes != 0 || !slices.Equal(fd.events, []string{"text:line 1", "soft_newline"}) {
			t.Fatalf("unexpected events after target change: softNewlines=%d pastes=%d events=%v", fd.softNewlines, fd.pastes, fd.events)
		}
	})
}
