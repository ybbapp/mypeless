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
	for _, tt := range []struct {
		name  string
		text  string
		paste bool
	}{
		{"short ASCII", "short text", false},
		{"Chinese text", "你好，这是一段中文语音输入测试。", false},
		{"emoji and mixed", "hello 🙂 世界", false},
		{"long ASCII under limit", strings.Repeat("a", maxAutoKeyboardUTF16Units), false},
		{"Chinese at limit", strings.Repeat("中", maxAutoKeyboardUTF16Units), false},
		{"multiline", "first\nsecond", true},
		{"tab character", "first\tsecond", true},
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
		if err != nil || res.Status != domain.OutputInserted || f.pastes != 1 || f.restoreCalls != 0 || time.Since(start) != 0 {
			t.Fatalf("paste did not return before restore: result = %+v, error = %v, restores = %d, elapsed = %v", res, err, f.restoreCalls, time.Since(start))
		}
		time.Sleep(b.pasteDelay)
		synctest.Wait()
		if f.restoreCalls != 1 || !reflect.DeepEqual(f.board.items, original) {
			t.Fatalf("restores = %d, clipboard = %+v", f.restoreCalls, f.board)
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
		if f.restoreCalls != 0 || string(f.board.items[0][0].data) != req.Text {
			t.Fatalf("first timer touched second paste: restores = %d, clipboard = %+v", f.restoreCalls, f.board)
		}
		time.Sleep(b.pasteDelay / 2)
		synctest.Wait()
		if f.pastes != 2 || f.restoreCalls != 1 || !reflect.DeepEqual(f.board.items, original) {
			t.Fatalf("pastes = %d, restores = %d, clipboard = %+v", f.pastes, f.restoreCalls, f.board)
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
