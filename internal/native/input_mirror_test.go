//go:build darwin

package native

import (
	"context"
	"errors"
	"math"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/ybbapp/mypeless/internal/domain"
)

func TestInputMirrorBindings(t *testing.T) {
	api, err := loadInputMirrorAPI()
	if err != nil {
		t.Fatalf("loadInputMirrorAPI() error: %v", err)
	}
	if api.axCreateSystemWide == nil || api.axIsSettable == nil || api.axGetPid == nil {
		t.Fatal("expected AXUIElementCreateSystemWide, AXUIElementIsAttributeSettable, and AXUIElementGetPid bindings")
	}
}

func TestUTF16AndRuneRangeConversions(t *testing.T) {
	tests := []struct {
		name     string
		text     string
		loc      int
		length   int
		wantS    int
		wantE    int
		rtLoc    int
		rtLength int
	}{
		{
			name:     "empty",
			text:     "",
			loc:      0,
			length:   0,
			wantS:    0,
			wantE:    0,
			rtLoc:    0,
			rtLength: 0,
		},
		{
			name:     "ascii selection",
			text:     "hello world",
			loc:      6,
			length:   5,
			wantS:    6,
			wantE:    11,
			rtLoc:    6,
			rtLength: 5,
		},
		{
			name:     "chinese bmp",
			text:     "你好世界!",
			loc:      1,
			length:   2,
			wantS:    1,
			wantE:    3,
			rtLoc:    1,
			rtLength: 2,
		},
		{
			name:     "emoji surrogate pair single selection",
			text:     "a😀b",
			loc:      1,
			length:   2,
			wantS:    1,
			wantE:    2,
			rtLoc:    1,
			rtLength: 2,
		},
		{
			name:     "caret after emoji surrogate pair",
			text:     "a😀b",
			loc:      3,
			length:   0,
			wantS:    2,
			wantE:    2,
			rtLoc:    3,
			rtLength: 0,
		},
		{
			name: "mixed ascii chinese emoji and flag",
			text: "Hi😀中🇨🇳!",
			// Runes: H(0:1), i(1:2), 😀(2:4), 中(4:5), 🇨(5:7), 🇳(7:9), !(9:10)
			loc:      2,
			length:   7,
			wantS:    2,
			wantE:    6,
			rtLoc:    2,
			rtLength: 7,
		},
		{
			name:     "caret at end with trailing emoji",
			text:     "ok🚀",
			loc:      4,
			length:   0,
			wantS:    3,
			wantE:    3,
			rtLoc:    4,
			rtLength: 0,
		},
		{
			name:     "clamp negative loc and length",
			text:     "a😀b",
			loc:      -5,
			length:   -3,
			wantS:    0,
			wantE:    0,
			rtLoc:    0,
			rtLength: 0,
		},
		{
			name:     "clamp overflowing length",
			text:     "a😀b",
			loc:      1,
			length:   math.MaxInt,
			wantS:    1,
			wantE:    3,
			rtLoc:    1,
			rtLength: 3,
		},
		{
			name:     "clamp loc past end",
			text:     "a😀b",
			loc:      99,
			length:   5,
			wantS:    3,
			wantE:    3,
			rtLoc:    4,
			rtLength: 0,
		},
		{
			name:     "mid-surrogate caret snaps cleanly",
			text:     "a😀b",
			loc:      2,
			length:   0,
			wantS:    1,
			wantE:    1,
			rtLoc:    1,
			rtLength: 0,
		},
		{
			name:     "mid-surrogate high half selection expands to full rune",
			text:     "a😀b",
			loc:      1,
			length:   1,
			wantS:    1,
			wantE:    2,
			rtLoc:    1,
			rtLength: 2,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			gotS, gotE := domain.UTF16RangeToRuneRange(tc.text, tc.loc, tc.length)
			if gotS != tc.wantS || gotE != tc.wantE {
				t.Fatalf("UTF16RangeToRuneRange(%q, %d, %d) = (%d, %d), want (%d, %d)",
					tc.text, tc.loc, tc.length, gotS, gotE, tc.wantS, tc.wantE)
			}
			rtLoc, rtLen := domain.RuneRangeToUTF16Range(tc.text, gotS, gotE)
			if rtLoc != tc.rtLoc || rtLen != tc.rtLength {
				t.Fatalf("RuneRangeToUTF16Range(%q, %d, %d) = (%d, %d), want (%d, %d)",
					tc.text, gotS, gotE, rtLoc, rtLen, tc.rtLoc, tc.rtLength)
			}
		})
	}

	// Out-of-bounds and inverted rune ranges passed directly to RuneRangeToUTF16Range.
	if loc, length := domain.RuneRangeToUTF16Range("a😀中", -4, 99); loc != 0 || length != 4 {
		t.Fatalf("clamped RuneRangeToUTF16Range = (%d, %d), want (0, 4)", loc, length)
	}
	if loc, length := domain.RuneRangeToUTF16Range("a😀中", 3, 1); loc != 4 || length != 0 {
		t.Fatalf("inverted RuneRangeToUTF16Range = (%d, %d), want (4, 0)", loc, length)
	}
}

type fakeInputMirrorAX struct {
	trusted        bool
	locked         bool
	frontPID       int32
	frontAppName   string
	frontBundleID  string
	elemPID        int32
	pidAppName     string
	pidBundleID    string
	hasFocused     bool
	role           string
	subrole        string
	value          string
	valueSettable  bool
	editableRegion bool
	selRange       axRange
	hasSelection   bool
	setValueStatus  int32
	setRangeStatus  int32
	placeholder     string
	domBacked       bool
	ignoreValueSet  bool

	valueReads  int
	rangeReads  int
	valueWrites int
	rangeWrites int

	nextHandle uintptr
	liveRefs   map[uintptr]int
}

func newFakeInputMirrorAX() *fakeInputMirrorAX {
	return &fakeInputMirrorAX{
		trusted:       true,
		frontPID:      100,
		frontAppName:  "Notes",
		frontBundleID: "com.apple.Notes",
		hasFocused:    true,
		role:          "AXTextArea",
		valueSettable: true,
		nextHandle:    0x100,
		liveRefs:      make(map[uintptr]int),
	}
}

func (f *fakeInputMirrorAX) allocRef() uintptr {
	f.nextHandle++
	f.liveRefs[f.nextHandle]++
	return f.nextHandle
}

func (f *fakeInputMirrorAX) axTrusted() bool { return f.trusted }

func (f *fakeInputMirrorAX) screenLocked() bool { return f.locked }

func (f *fakeInputMirrorAX) createSystemWide() uintptr { return f.allocRef() }

func (f *fakeInputMirrorAX) frontmostApp() (int32, string, string) {
	return f.frontPID, f.frontAppName, f.frontBundleID
}

func (f *fakeInputMirrorAX) appInfoForPID(pid int32) (string, string) {
	if pid == f.elemPID && (f.pidAppName != "" || f.pidBundleID != "") {
		return f.pidAppName, f.pidBundleID
	}
	return f.frontAppName, f.frontBundleID
}

func (f *fakeInputMirrorAX) createApp(int32) uintptr { return f.allocRef() }

func (f *fakeInputMirrorAX) setTimeout(uintptr, float32) {}

func (f *fakeInputMirrorAX) copyFocusedElement(uintptr) (uintptr, int32) {
	if !f.hasFocused {
		return 0, axNoValue
	}
	return f.allocRef(), 0
}

func (f *fakeInputMirrorAX) elementPID(uintptr) (int32, bool) {
	if f.elemPID > 0 {
		return f.elemPID, true
	}
	return f.frontPID, f.frontPID > 0
}

func (f *fakeInputMirrorAX) stringAttr(_ uintptr, attr string) (string, bool) {
	switch attr {
	case axRole:
		return f.role, f.role != ""
	case axSubrole:
		return f.subrole, f.subrole != ""
	case axValue:
		f.valueReads++
		return f.value, true
	case axPlaceholderValueAttr:
		return f.placeholder, f.placeholder != ""
	default:
		return "", false
	}
}

func (f *fakeInputMirrorAX) hasAttr(_ uintptr, attr string) bool {
	if f.domBacked && (attr == axDOMClassListAttr || attr == axDOMIdentifierAttr) {
		return true
	}
	return false
}

func (f *fakeInputMirrorAX) isAttrSettable(_ uintptr, attr string) bool {
	if attr == axValue {
		return f.valueSettable
	}
	return false
}

func (f *fakeInputMirrorAX) inEditableRegion(uintptr) bool { return f.editableRegion }

func (f *fakeInputMirrorAX) selectionRange(uintptr) (axRange, bool) {
	f.rangeReads++
	return f.selRange, f.hasSelection
}

func (f *fakeInputMirrorAX) setStringAttr(_ uintptr, attr, value string) int32 {
	if attr == axValue {
		f.valueWrites++
		if f.setValueStatus != 0 {
			return f.setValueStatus
		}
		if !f.ignoreValueSet {
			f.value = value
		}
		return 0
	}
	return axUnsupportedAttr
}

func (f *fakeInputMirrorAX) setSelectionRange(_ uintptr, r axRange) int32 {
	f.rangeWrites++
	if f.setRangeStatus != 0 {
		return f.setRangeStatus
	}
	f.selRange = r
	f.hasSelection = true
	return 0
}

func (f *fakeInputMirrorAX) release(ref uintptr) {
	if ref == 0 {
		return
	}
	f.liveRefs[ref]--
	if f.liveRefs[ref] == 0 {
		delete(f.liveRefs, ref)
	}
}

func (f *fakeInputMirrorAX) assertNoLeaks(t *testing.T) {
	t.Helper()
	if len(f.liveRefs) != 0 {
		t.Fatalf("leaked CF/AX refs: %v", f.liveRefs)
	}
}

func TestReadAndWriteSecureFieldNeverReadsPlaintext(t *testing.T) {
	for _, tc := range []struct {
		name    string
		role    string
		subrole string
	}{
		{name: "subrole secure", role: "AXTextField", subrole: "AXSecureTextField"},
		{name: "role secure", role: "AXSecureTextField", subrole: ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ax := newFakeInputMirrorAX()
			ax.role = tc.role
			ax.subrole = tc.subrole
			ax.value = "top-secret-password"
			ax.selRange = axRange{location: 3, length: 4}
			ax.hasSelection = true

			snap, err := readFocusedInputWithAX(context.Background(), ax)
			if err != nil {
				t.Fatalf("readFocusedInputWithAX error: %v", err)
			}
			if !snap.Active || !snap.Editable || !snap.Secure {
				t.Fatalf("unexpected secure snapshot flags: %+v", snap)
			}
			if snap.Text != "" || snap.SelStart != 0 || snap.SelEnd != 0 {
				t.Fatalf("secure snapshot leaked text or selection: %+v", snap)
			}
			if ax.valueReads != 0 {
				t.Fatalf("AXValue was read %d times on password field, want 0", ax.valueReads)
			}
			if ax.rangeReads != 0 {
				t.Fatalf("AXSelectedTextRange was read %d times on password field, want 0", ax.rangeReads)
			}

			_, err = writeFocusedInputWithAX(context.Background(), ax, domain.InputMirrorEdit{
				Text:     "override",
				SelStart: 8,
				SelEnd:   8,
			})
			if !errors.Is(err, domain.ErrSecureField) || !errors.Is(err, domain.ErrInvalidConfig) {
				t.Fatalf("write secure field err = %v, want ErrSecureField + ErrInvalidConfig", err)
			}
			if ax.valueWrites != 0 || ax.value != "top-secret-password" {
				t.Fatalf("secure field was mutated: writes=%d value=%q", ax.valueWrites, ax.value)
			}
			ax.assertNoLeaks(t)
		})
	}
}

func TestReadFocusedInputTruncatesAt4000RunesUTF8Safely(t *testing.T) {
	ax := newFakeInputMirrorAX()
	// Mix of 3-byte CJK and 4-byte emoji (total 4050 runes).
	unit := "中😀"
	ax.value = strings.Repeat(unit, 2025) // 4050 runes, 6075 UTF-16 units
	ax.selRange = axRange{location: 6050, length: 10}
	ax.hasSelection = true

	snap, err := readFocusedInputWithAX(context.Background(), ax)
	if err != nil {
		t.Fatalf("readFocusedInputWithAX error: %v", err)
	}
	if !snap.Active || !snap.Editable || !snap.Truncated {
		t.Fatalf("expected Active=true Editable=true Truncated=true, got %+v", snap)
	}
	if !utf8.ValidString(snap.Text) {
		t.Fatal("truncated text is not valid UTF-8")
	}
	if got := utf8.RuneCountInString(snap.Text); got != domain.MaxInputMirrorRunes {
		t.Fatalf("truncated rune count = %d, want %d", got, domain.MaxInputMirrorRunes)
	}
	if snap.SelStart != domain.MaxInputMirrorRunes || snap.SelEnd != domain.MaxInputMirrorRunes {
		t.Fatalf("selection = (%d, %d), want clamped (%d, %d)",
			snap.SelStart, snap.SelEnd, domain.MaxInputMirrorRunes, domain.MaxInputMirrorRunes)
	}

	// Exact 4000 runes must not set Truncated.
	ax.value = strings.Repeat("你", domain.MaxInputMirrorRunes)
	ax.selRange = axRange{location: 10, length: 5}
	snap, err = readFocusedInputWithAX(context.Background(), ax)
	if err != nil {
		t.Fatalf("readFocusedInputWithAX exact 4000 error: %v", err)
	}
	if snap.Truncated {
		t.Fatal("exact 4000 runes should not be marked truncated")
	}
	if snap.SelStart != 10 || snap.SelEnd != 15 {
		t.Fatalf("selection = (%d, %d), want (10, 15)", snap.SelStart, snap.SelEnd)
	}
	ax.assertNoLeaks(t)
}

func TestReadOnlyVsEditableAndNonInputClassification(t *testing.T) {
	tests := []struct {
		name           string
		role           string
		subrole        string
		bundleID       string
		settable       bool
		editableRegion bool
		wantActive     bool
		wantEditable   bool
		wantWriteErr   error
	}{
		{
			name:         "editable text field",
			role:         "AXTextField",
			settable:     true,
			wantActive:   true,
			wantEditable: true,
		},
		{
			name:         "editable combo box",
			role:         "AXComboBox",
			settable:     true,
			wantActive:   true,
			wantEditable: true,
		},
		{
			name:         "editable search field subrole",
			role:         "AXTextField",
			subrole:      "AXSearchField",
			bundleID:     "com.apple.Terminal",
			settable:     true,
			wantActive:   true,
			wantEditable: true,
		},
		{
			name:         "read-only electron text area (slack excluded as rich text)",
			role:         "AXTextArea",
			bundleID:     "com.tinyspeck.slackmacgap",
			settable:     false,
			wantActive:   false,
			wantEditable: false,
			wantWriteErr: domain.ErrInvalidConfig,
		},
		{
			name:         "feishu lark rich text excluded even when settable",
			role:         "AXTextArea",
			bundleID:     "com.electron.lark",
			settable:     true,
			wantActive:   false,
			wantEditable: false,
			wantWriteErr: domain.ErrInvalidConfig,
		},
		{
			name:         "settable web area excluded from AXValue mirror",
			role:         "AXWebArea",
			settable:     true,
			wantActive:   false,
			wantEditable: false,
			wantWriteErr: domain.ErrInvalidConfig,
		},
		{
			name:         "non-settable web area is inactive",
			role:         "AXWebArea",
			settable:     false,
			wantActive:   false,
			wantEditable: false,
			wantWriteErr: domain.ErrInvalidConfig,
		},
		{
			name:         "static text excluded even when settable",
			role:         "AXStaticText",
			settable:     true,
			wantActive:   false,
			wantEditable: false,
			wantWriteErr: domain.ErrInvalidConfig,
		},
		{
			name:         "button excluded",
			role:         "AXButton",
			settable:     true,
			wantActive:   false,
			wantEditable: false,
			wantWriteErr: domain.ErrInvalidConfig,
		},
		{
			name:         "terminal scrollback text area excluded",
			role:         "AXTextArea",
			bundleID:     "com.apple.Terminal",
			settable:     false,
			wantActive:   false,
			wantEditable: false,
			wantWriteErr: domain.ErrInvalidConfig,
		},
		{
			name:         "scroll area excluded",
			role:         "AXScrollArea",
			settable:     false,
			wantActive:   false,
			wantEditable: false,
			wantWriteErr: domain.ErrInvalidConfig,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ax := newFakeInputMirrorAX()
			ax.role = tc.role
			ax.subrole = tc.subrole
			if tc.bundleID != "" {
				ax.frontBundleID = tc.bundleID
			}
			ax.valueSettable = tc.settable
			ax.editableRegion = tc.editableRegion
			ax.value = "sample"

			snap, err := readFocusedInputWithAX(context.Background(), ax)
			if err != nil {
				t.Fatalf("readFocusedInputWithAX error: %v", err)
			}
			if snap.Active != tc.wantActive || snap.Editable != tc.wantEditable {
				t.Fatalf("got Active=%v Editable=%v, want Active=%v Editable=%v",
					snap.Active, snap.Editable, tc.wantActive, tc.wantEditable)
			}

			_, writeErr := writeFocusedInputWithAX(context.Background(), ax, domain.InputMirrorEdit{
				Text:     "updated",
				SelStart: 7,
				SelEnd:   7,
			})
			if tc.wantWriteErr == nil {
				if writeErr != nil {
					t.Fatalf("writeFocusedInputWithAX unexpected error: %v", writeErr)
				}
			} else if !errors.Is(writeErr, tc.wantWriteErr) {
				t.Fatalf("writeFocusedInputWithAX err = %v, want %v", writeErr, tc.wantWriteErr)
			}
			ax.assertNoLeaks(t)
		})
	}
}

func TestWriteFocusedInputEmojiSelectionAndPermissions(t *testing.T) {
	ax := newFakeInputMirrorAX()
	ax.value = "old"
	ax.selRange = axRange{location: 0, length: 0}
	ax.hasSelection = true

	// Write text with emoji and Chinese, placing selection over "😀中".
	edit := domain.InputMirrorEdit{
		Text:     "a😀中b",
		SelStart: 1,
		SelEnd:   3,
	}
	snap, err := writeFocusedInputWithAX(context.Background(), ax, edit)
	if err != nil {
		t.Fatalf("writeFocusedInputWithAX error: %v", err)
	}
	// UTF-16 range for "😀中" in "a😀中b" is location=1, length=3 (2+1).
	if ax.selRange != (axRange{location: 1, length: 3}) {
		t.Fatalf("AXSelectedTextRange set to %+v, want {location:1 length:3}", ax.selRange)
	}
	if snap.Text != "a😀中b" || snap.SelStart != 1 || snap.SelEnd != 3 || !snap.Active || !snap.Editable {
		t.Fatalf("read-back snapshot = %+v, want text=%q sel=(1,3)", snap, edit.Text)
	}

	// Oversized text rejected.
	_, err = writeFocusedInputWithAX(context.Background(), ax, domain.InputMirrorEdit{
		Text: strings.Repeat("x", domain.MaxInputMirrorRunes+1),
	})
	if !errors.Is(err, domain.ErrInvalidConfig) {
		t.Fatalf("oversized write err = %v, want ErrInvalidConfig", err)
	}

	// Untrusted accessibility permission rejected.
	ax.trusted = false
	if _, err := readFocusedInputWithAX(context.Background(), ax); !errors.Is(err, domain.ErrPermissionRequired) {
		t.Fatalf("untrusted read err = %v, want ErrPermissionRequired", err)
	}
	if _, err := writeFocusedInputWithAX(context.Background(), ax, edit); !errors.Is(err, domain.ErrPermissionRequired) {
		t.Fatalf("untrusted write err = %v, want ErrPermissionRequired", err)
	}
	ax.assertNoLeaks(t)
}

func TestInputMirrorExcludesDOMPlaceholderAndUnreflectedWrite(t *testing.T) {
	ctx := context.Background()

	// 1. DOM-backed AXTextArea (Chromium/WebKit contenteditable) must not mirror.
	domAX := newFakeInputMirrorAX()
	domAX.frontBundleID = "com.google.Chrome"
	domAX.role = "AXTextArea"
	domAX.valueSettable = true
	domAX.domBacked = true
	domAX.value = "发送给 张三"
	snap, err := readFocusedInputWithAX(ctx, domAX)
	if err != nil {
		t.Fatalf("readFocusedInputWithAX error: %v", err)
	}
	if snap.Active || snap.Editable {
		t.Fatalf("DOM-backed text area must be inactive, got %+v", snap)
	}

	// 2. Native field where AXValue equals AXPlaceholderValue must report empty text (never leak placeholder).
	phAX := newFakeInputMirrorAX()
	phAX.role = "AXTextField"
	phAX.value = "输入搜索词"
	phAX.placeholder = "输入搜索词"
	snap, err = readFocusedInputWithAX(ctx, phAX)
	if err != nil {
		t.Fatalf("readFocusedInputWithAX error: %v", err)
	}
	if !snap.Active || !snap.Editable || snap.Text != "" {
		t.Fatalf("placeholder must be stripped to empty text, got %+v", snap)
	}

	// 3. Missing AXSelectedTextRange must default caret to end of text, not 0.
	selAX := newFakeInputMirrorAX()
	selAX.value = "你好"
	selAX.hasSelection = false
	snap, err = readFocusedInputWithAX(ctx, selAX)
	if err != nil {
		t.Fatalf("readFocusedInputWithAX error: %v", err)
	}
	if snap.SelStart != 2 || snap.SelEnd != 2 {
		t.Fatalf("expected caret at end (2,2) when selection unavailable, got (%d,%d)", snap.SelStart, snap.SelEnd)
	}

	// 4. WriteFocusedInput must detect silent no-op AXValue writes and return ErrInputMirrorReadOnly.
	noopAX := newFakeInputMirrorAX()
	noopAX.value = ""
	noopAX.ignoreValueSet = true
	post, err := writeFocusedInputWithAX(ctx, noopAX, domain.InputMirrorEdit{Text: "hello", SelStart: 5, SelEnd: 5})
	if !errors.Is(err, domain.ErrInputMirrorReadOnly) || post.Active {
		t.Fatalf("expected ErrInputMirrorReadOnly and inactive snapshot on unreflected write, got err=%v snap=%+v", err, post)
	}
}

func TestInputMirrorScreenLocked(t *testing.T) {
	ctx := context.Background()
	ax := newFakeInputMirrorAX()
	ax.hasFocused = false
	ax.locked = true

	snap, err := readFocusedInputWithAX(ctx, ax)
	if err != nil {
		t.Fatalf("readFocusedInputWithAX locked error: %v", err)
	}
	if !snap.ScreenLocked || snap.Active {
		t.Fatalf("expected ScreenLocked=true Active=false, got %+v", snap)
	}

	ax.hasFocused = true
	snap, err = readFocusedInputWithAX(ctx, ax)
	if err != nil {
		t.Fatalf("readFocusedInputWithAX locked focused error: %v", err)
	}
	if !snap.ScreenLocked {
		t.Fatalf("expected ScreenLocked=true on focused element, got %+v", snap)
	}

	if _, err := writeFocusedInputWithAX(ctx, ax, domain.InputMirrorEdit{Text: "x", SelStart: 1, SelEnd: 1}); !errors.Is(err, domain.ErrScreenLocked) {
		t.Fatalf("writeFocusedInputWithAX locked err = %v, want ErrScreenLocked", err)
	}
	ax.assertNoLeaks(t)
}
