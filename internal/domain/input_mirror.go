package domain

import (
	"context"
	"errors"
	"unicode/utf8"
)

// MaxInputMirrorRunes bounds the mirrored text length read from or written to
// the focused desktop input field.
const MaxInputMirrorRunes = 4000

// ErrInputMirrorReadOnly indicates the focused input exposes text over
// Accessibility but does not permit direct AXValue writes.
var ErrInputMirrorReadOnly = errors.New("focused input is read-only")

// ErrScreenLocked indicates the desktop session is locked and macOS blocks
// synthetic user-space input injection.
var ErrScreenLocked = errors.New("screen is locked")

type InputMirrorSnapshot struct {
	Active       bool   `json:"active"`
	Editable     bool   `json:"editable"`
	Secure       bool   `json:"secure,omitempty"`
	ScreenLocked bool   `json:"screenLocked,omitempty"`
	Text         string `json:"text"`
	SelStart  int    `json:"selStart"` // Unicode rune offset
	SelEnd    int    `json:"selEnd"`   // Unicode rune offset (>= SelStart)
	AppName   string `json:"appName,omitempty"`
	BundleID  string `json:"bundleId,omitempty"`
	Role      string `json:"role,omitempty"`
	Truncated bool   `json:"truncated,omitempty"`
	Revision  uint64 `json:"revision"`
}

type InputMirrorEdit struct {
	Text         string `json:"text"`
	SelStart     int    `json:"selStart"`
	SelEnd       int    `json:"selEnd"`
	BaseRevision uint64 `json:"baseRev,omitempty"`
}

type RemoteInputMirrorController interface {
	ReadFocusedInput(ctx context.Context) (InputMirrorSnapshot, error)
	WriteFocusedInput(ctx context.Context, edit InputMirrorEdit) (InputMirrorSnapshot, error)
}

func utf16UnitsForRune(r rune) int {
	if r > 0xffff {
		return 2
	}
	return 1
}

// UTF16RangeToRuneRange converts a UTF-16 code-unit range (location, length)
// into Unicode rune offsets [selStart, selEnd] within text, handling surrogate
// pairs and clamping out-of-bounds values.
func UTF16RangeToRuneRange(text string, loc, length int) (selStart, selEnd int) {
	if loc < 0 {
		loc = 0
	}
	if length < 0 {
		length = 0
	}

	totalUTF16 := 0
	totalRunes := 0
	for _, r := range text {
		totalUTF16 += utf16UnitsForRune(r)
		totalRunes++
	}

	if loc >= totalUTF16 {
		return totalRunes, totalRunes
	}

	endUTF16 := totalUTF16
	if length < totalUTF16-loc {
		endUTF16 = loc + length
	}

	utf16Pos := 0
	runePos := 0
	startSet := false
	endSet := false

	for _, r := range text {
		w := utf16UnitsForRune(r)
		nextUTF16 := utf16Pos + w

		if !startSet {
			if loc <= utf16Pos {
				selStart = runePos
				startSet = true
			} else if loc < nextUTF16 {
				// loc falls inside a surrogate pair: snap start to this rune.
				selStart = runePos
				startSet = true
			}
		}

		if length == 0 && startSet {
			return selStart, selStart
		}

		if !endSet {
			if endUTF16 <= utf16Pos {
				selEnd = runePos
				endSet = true
			} else if endUTF16 <= nextUTF16 {
				// endUTF16 reaches into or ends at this rune: include this rune.
				selEnd = runePos + 1
				endSet = true
			}
		}

		utf16Pos = nextUTF16
		runePos++
	}

	if !startSet {
		selStart = totalRunes
	}
	if !endSet {
		if length == 0 {
			selEnd = selStart
		} else {
			selEnd = totalRunes
		}
	}
	if selEnd < selStart {
		selEnd = selStart
	}
	return selStart, selEnd
}

// RuneRangeToUTF16Range converts Unicode rune offsets [selStart, selEnd] within
// text into a UTF-16 code-unit range (location, length), clamping out-of-bounds
// or inverted inputs.
func RuneRangeToUTF16Range(text string, selStart, selEnd int) (loc, length int) {
	totalRunes := utf8.RuneCountInString(text)
	if selStart < 0 {
		selStart = 0
	}
	if selStart > totalRunes {
		selStart = totalRunes
	}
	if selEnd < selStart {
		selEnd = selStart
	}
	if selEnd > totalRunes {
		selEnd = totalRunes
	}

	utf16Pos := 0
	runePos := 0
	startUTF16 := 0
	endUTF16 := 0
	startSet := false
	endSet := false

	for _, r := range text {
		if runePos == selStart {
			startUTF16 = utf16Pos
			startSet = true
		}
		if runePos == selEnd {
			endUTF16 = utf16Pos
			endSet = true
			break
		}
		utf16Pos += utf16UnitsForRune(r)
		runePos++
	}

	if !startSet {
		startUTF16 = utf16Pos
	}
	if !endSet {
		endUTF16 = utf16Pos
	}
	return startUTF16, endUTF16 - startUTF16
}
