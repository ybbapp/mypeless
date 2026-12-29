package native

import (
	"context"
	"encoding/binary"
	"hash/fnv"
	"strings"
	"time"

	"github.com/ybbapp/mypeless/internal/domain"
)

const (
	defaultPasteVerifyInterval = 25 * time.Millisecond
	defaultPasteVerifyTimeout  = 1000 * time.Millisecond
	defaultPostPasteDelay      = 120 * time.Millisecond
	minPasteRestoreDelay       = 150 * time.Millisecond
	maxPasteValueSampleChars   = 200_000
	cgEventSourceUserData      = 42
)

// fieldReading captures a lightweight snapshot of a focused AX element's state.
// Nil pointer fields indicate attributes that Accessibility did not expose.
type fieldReading struct {
	ValueLen    *int
	ValueDigest *uint64
	SelLocation *int
	SelLength   *int
	MarkerHash  *uint64
}

func (r fieldReading) readable() bool {
	return r.ValueLen != nil || r.ValueDigest != nil ||
		(r.SelLocation != nil && r.SelLength != nil) ||
		r.MarkerHash != nil
}

type fieldChange int

const (
	fieldUnreadable fieldChange = iota
	fieldSame
	fieldChanged
)

type pasteCheckOutcome string

const (
	pasteCheckInserted     pasteCheckOutcome = "inserted"
	pasteCheckUnchanged    pasteCheckOutcome = "unchanged"
	pasteCheckUnverifiable pasteCheckOutcome = "unverifiable"
)

type pasteTarget struct {
	pid            int
	bundleID       string
	element        uintptr
	hasElement     bool
	role           string
	subrole        string
	secureField    bool
	editableRegion bool
	editableKnown  bool
	editableInput  bool
	before         fieldReading
}

func isTerminalAllowlistBundle(bundleID string) bool {
	switch strings.ToLower(strings.TrimSpace(bundleID)) {
	case "com.apple.terminal",
		"com.googlecode.iterm2",
		"com.mitchellh.ghostty",
		"org.alacritty",
		"io.alacritty",
		"net.kovidgoyal.kitty",
		"com.github.wez.wezterm",
		"dev.warp.warp-stable",
		"dev.warp.warp-preview",
		"dev.warp.warp",
		"co.zeit.hyper",
		"dev.herdr.app",
		"com.herdr.app":
		return true
	default:
		return false
	}
}

// isOpaqueInputAllowlistBundle matches apps whose native toolkit does not
// expose AXFocusedUIElement for their real text input (e.g. WeChat 4.x / Qt
// xwechat_mac on macOS).
func isOpaqueInputAllowlistBundle(bundleID string) bool {
	switch strings.ToLower(strings.TrimSpace(bundleID)) {
	case "com.tencent.xinwechat":
		return true
	default:
		return false
	}
}

func isBlindPasteAllowlistBundle(bundleID string) bool {
	return isTerminalAllowlistBundle(bundleID) || isOpaqueInputAllowlistBundle(bundleID)
}

func isNonEditableControlRole(role string) bool {
	switch role {
	case "AXButton", "AXMenu", "AXMenuItem", "AXMenuBar", "AXMenuBarItem",
		"AXToolbar", "AXPopUpButton", "AXCheckBox", "AXRadioButton",
		"AXDisclosureTriangle", "AXTabGroup", "AXSplitter", "AXSplitGroup":
		return true
	default:
		return false
	}
}

func isNonEditableContainerOrStaticRole(role string) bool {
	switch role {
	case "AXApplication", "AXWindow", "AXGroup", "AXScrollArea",
		"AXOutline", "AXTable", "AXList", "AXImage", "AXStaticText",
		"AXSheet", "AXDialog", "AXRow", "AXCell", "AXColumn",
		"AXBrowser", "AXLink", "AXHeading":
		return true
	default:
		return false
	}
}

// isEditablePasteTarget reports whether the captured AX focus target can accept
// typed or pasted text. Non-editable windows (Finder, desktop, dialogs, static
// pages, buttons, missing AX focus outside terminal emulators) return false so
// OutputKeyboard and unverifiable pastes never report a false success.
func isEditablePasteTarget(t pasteTarget) bool {
	if t.editableKnown {
		return t.editableInput
	}
	if t.secureField || t.subrole == "AXSecureTextField" {
		return false
	}
	hasSelectedRange := t.before.SelLocation != nil && t.before.SelLength != nil
	hasMarkerRange := t.before.MarkerHash != nil

	// No focused AX element exposed.
	if !t.hasElement && t.element == 0 && t.role == "" {
		return isBlindPasteAllowlistBundle(t.bundleID)
	}

	switch t.role {
	case "AXTextField", "AXTextArea", "AXComboBox", "AXSearchField":
		return true
	case "AXWebArea":
		return t.editableRegion || hasSelectedRange || hasMarkerRange
	}

	if t.editableRegion || hasSelectedRange {
		return true
	}

	if isNonEditableControlRole(t.role) {
		return false
	}
	if isNonEditableContainerOrStaticRole(t.role) {
		return isBlindPasteAllowlistBundle(t.bundleID)
	}

	// Unknown or custom element role: require an editable indicator or blind-paste allowlist.
	return hasMarkerRange || isBlindPasteAllowlistBundle(t.bundleID)
}

type pasteVerifier interface {
	secureInputEnabled() bool
	capturePasteTarget(pid int) pasteTarget
	readPasteField(target pasteTarget) fieldReading
	pasteFocusMoved(target pasteTarget) bool
	releasePasteTarget(target pasteTarget)
	postKeyPress(pid int, key domain.KeyPress) error
}

func compareFieldReadings(before, after fieldReading, includeCaret bool) fieldChange {
	if !before.readable() || !after.readable() {
		return fieldUnreadable
	}
	compared := false
	if before.ValueLen != nil && after.ValueLen != nil {
		compared = true
		if *before.ValueLen != *after.ValueLen {
			return fieldChanged
		}
	}
	if before.ValueDigest != nil && after.ValueDigest != nil {
		compared = true
		if *before.ValueDigest != *after.ValueDigest {
			return fieldChanged
		}
	}
	if includeCaret && before.SelLocation != nil && before.SelLength != nil &&
		after.SelLocation != nil && after.SelLength != nil {
		compared = true
		if *before.SelLocation != *after.SelLocation || *before.SelLength != *after.SelLength {
			return fieldChanged
		}
	}
	if includeCaret && before.MarkerHash != nil && after.MarkerHash != nil {
		compared = true
		if *before.MarkerHash != *after.MarkerHash {
			return fieldChanged
		}
	}
	if !compared {
		return fieldUnreadable
	}
	return fieldSame
}

func resolvePasteOutcome(
	sawChange bool,
	before, last fieldReading,
	focusMoved bool,
	role string,
	editableRegion bool,
	secureInput bool,
) pasteCheckOutcome {
	if sawChange {
		return pasteCheckInserted
	}
	if focusMoved || compareFieldReadings(before, last, true) == fieldUnreadable {
		return pasteCheckUnverifiable
	}
	// Chromium/WebKit contenteditable regions often accept ⌘V while AX still
	// reports unchanged container attributes. Only trust that when Secure Input
	// is off; when Secure Input is active, keep the unchanged diagnosis.
	if !secureInput && (role == "AXWebArea" || editableRegion) {
		return pasteCheckUnverifiable
	}
	return pasteCheckUnchanged
}

// restoreWaitDuration computes how long after verification ends to keep the
// pasted text on the clipboard before restoring the user's previous clipboard.
// Only a confirmed value change (length or digest) allows early restoration
// at minPasteRestoreDelay (150 ms). Caret-only changes and unverifiable targets
// wait at least max(restoreDelay, verifyTimeout - elapsed) so slow editors
// that read the clipboard late still receive the text.
func restoreWaitDuration(before, after fieldReading, elapsed, verifyTimeout, restoreDelay time.Duration) time.Duration {
	if compareFieldReadings(before, after, false) == fieldChanged {
		if minPasteRestoreDelay > elapsed {
			return minPasteRestoreDelay - elapsed
		}
		return 0
	}
	remainingVerify := verifyTimeout - elapsed
	if remainingVerify > restoreDelay {
		return remainingVerify
	}
	return restoreDelay
}

func digestString(s string) uint64 {
	h := fnv.New64a()
	_, _ = h.Write([]byte(s))
	return h.Sum64()
}

func digestMarkerParts(parts [][]byte) (uint64, bool) {
	h := fnv.New64a()
	var lenBuf [8]byte
	gotAny := false
	for _, p := range parts {
		binary.LittleEndian.PutUint64(lenBuf[:], uint64(len(p)))
		_, _ = h.Write(lenBuf[:])
		if len(p) > 0 {
			_, _ = h.Write(p)
			gotAny = true
		}
	}
	if !gotAny {
		return 0, false
	}
	return h.Sum64(), true
}

func utf16Len(s string) int {
	n := 0
	for _, r := range s {
		if r > 0xffff {
			n += 2
		} else {
			n++
		}
	}
	return n
}

func intPtr(v int) *int          { return &v }
func uint64Ptr(v uint64) *uint64 { return &v }

func (b *bridge) verifyPaste(
	ctx context.Context,
	v pasteVerifier,
	target pasteTarget,
	postedAt time.Time,
	verifyTimeout time.Duration,
	secureInput bool,
) (pasteCheckOutcome, fieldReading, bool, time.Duration) {
	if !target.before.readable() || verifyTimeout <= 0 {
		elapsed := max(time.Duration(0), b.now().Sub(postedAt))
		return pasteCheckUnverifiable, fieldReading{}, secureInput, elapsed
	}

	interval := b.verifyInterval
	if interval <= 0 {
		interval = defaultPasteVerifyInterval
	}
	deadline := postedAt.Add(verifyTimeout)

	var last fieldReading
	sawChange := false
	for {
		remaining := deadline.Sub(b.now())
		if remaining <= 0 {
			break
		}
		wait := min(interval, remaining)
		if !b.sleepCtx(ctx, wait) {
			elapsed := max(time.Duration(0), b.now().Sub(postedAt))
			return pasteCheckUnverifiable, last, secureInput, elapsed
		}
		reading := v.readPasteField(target)
		last = reading
		if compareFieldReadings(target.before, reading, true) == fieldChanged {
			sawChange = true
			break
		}
	}

	focusMoved := false
	if !sawChange {
		focusMoved = v.pasteFocusMoved(target)
		if !secureInput {
			secureInput = v.secureInputEnabled()
		}
	}
	outcome := resolvePasteOutcome(
		sawChange,
		target.before,
		last,
		focusMoved,
		target.role,
		target.editableRegion,
		secureInput,
	)
	elapsed := max(time.Duration(0), b.now().Sub(postedAt))
	return outcome, last, secureInput, elapsed
}

func (b *bridge) now() time.Time {
	if b.clockNow != nil {
		return b.clockNow()
	}
	return time.Now()
}

func (b *bridge) sleepCtx(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		return ctx.Err() == nil
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return true
	case <-ctx.Done():
		return false
	}
}
