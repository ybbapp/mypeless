package hotkey

import (
	"fmt"
	"strings"
	"time"

	"github.com/ybbapp/mypeless/internal/domain"
)

type modifiers uint8

const (
	command modifiers = 1 << iota
	control
	option
	shift
	fn
)

var modifierBits = map[domain.HotkeyModifier]modifiers{
	domain.ModifierCommand: command, domain.ModifierControl: control,
	domain.ModifierOption: option, domain.ModifierShift: shift, domain.ModifierFn: fn,
}

// Side bits match the device-specific portion of the macOS event flags.
type sides uint16

const (
	leftControl  sides = 0x0001
	leftShift    sides = 0x0002
	rightShift   sides = 0x0004
	leftCommand  sides = 0x0008
	rightCommand sides = 0x0010
	leftOption   sides = 0x0020
	rightOption  sides = 0x0040
	rightControl sides = 0x2000
)

const (
	modifierOnly = ^uint16(0)
	escape       = 53
	space        = 49
	functionKey  = 63
	firstTapMax  = 350 * time.Millisecond
	doubleTapGap = 400 * time.Millisecond
)

type chord struct {
	key  uint16
	mods modifiers
	side sides
}

type binding struct {
	chord
	mode          domain.HotkeyMode
	toggle        bool
	doubleTap     bool
	doubleTapHold bool
}

type modifierKey struct {
	mod  modifiers
	side sides
}

var modifierKeys = map[string]modifierKey{
	"Fn":           {fn, 0},
	"MetaLeft":     {command, leftCommand},
	"MetaRight":    {command, rightCommand},
	"ControlLeft":  {control, leftControl},
	"ControlRight": {control, rightControl},
	"AltLeft":      {option, leftOption},
	"AltRight":     {option, rightOption},
	"ShiftLeft":    {shift, leftShift},
	"ShiftRight":   {shift, rightShift},
}

var modifierKeyCodes = map[uint16]modifierKey{
	54: {command, rightCommand}, 55: {command, leftCommand},
	56: {shift, leftShift}, 60: {shift, rightShift},
	58: {option, leftOption}, 61: {option, rightOption},
	59: {control, leftControl}, 62: {control, rightControl},
	functionKey: {fn, 0},
}

// macOS virtual key codes for the physical keys found on ANSI, ISO and JIS
// keyboards. The names follow the physical-key names used by HotkeyBinding.
var keyCodes = map[string]uint16{
	"KeyA": 0, "KeyS": 1, "KeyD": 2, "KeyF": 3, "KeyH": 4, "KeyG": 5,
	"KeyZ": 6, "KeyX": 7, "KeyC": 8, "KeyV": 9, "IntlBackslash": 10, "KeyB": 11,
	"KeyQ": 12, "KeyW": 13, "KeyE": 14, "KeyR": 15, "KeyY": 16, "KeyT": 17,
	"Digit1": 18, "Digit2": 19, "Digit3": 20, "Digit4": 21, "Digit6": 22,
	"Digit5": 23, "Equal": 24, "Digit9": 25, "Digit7": 26, "Minus": 27,
	"Digit8": 28, "Digit0": 29, "BracketRight": 30, "KeyO": 31, "KeyU": 32,
	"BracketLeft": 33, "KeyI": 34, "KeyP": 35, "Enter": 36, "KeyL": 37,
	"KeyJ": 38, "Quote": 39, "KeyK": 40, "Semicolon": 41, "Backslash": 42,
	"Comma": 43, "Slash": 44, "KeyN": 45, "KeyM": 46, "Period": 47,
	"Tab": 48, "Space": space, "Backquote": 50, "Backspace": 51,
	"F17": 64, "NumpadDecimal": 65, "NumpadMultiply": 67, "NumpadAdd": 69,
	"NumLock": 71, "NumpadDivide": 75, "NumpadEnter": 76, "NumpadSubtract": 78,
	"F18": 79, "F19": 80, "NumpadEqual": 81, "Numpad0": 82, "Numpad1": 83,
	"Numpad2": 84, "Numpad3": 85, "Numpad4": 86, "Numpad5": 87, "Numpad6": 88,
	"Numpad7": 89, "F20": 90, "Numpad8": 91, "Numpad9": 92, "IntlYen": 93,
	"IntlRo": 94, "NumpadComma": 95, "F5": 96, "F6": 97, "F7": 98, "F3": 99,
	"F8": 100, "F9": 101, "Lang2": 102, "F11": 103, "Lang1": 104, "F13": 105,
	"F16": 106, "F14": 107, "F10": 109, "F12": 111, "F15": 113,
	"Help": 114, "Home": 115, "PageUp": 116, "Delete": 117, "F4": 118,
	"End": 119, "F2": 120, "PageDown": 121, "F1": 122, "ArrowLeft": 123,
	"ArrowRight": 124, "ArrowDown": 125, "ArrowUp": 126,
}

var (
	keyNamesLower = func() map[string]string {
		m := make(map[string]string, len(keyCodes)+len(modifierKeys)+8)
		for k := range keyCodes {
			m[strings.ToLower(k)] = k
		}
		for k := range modifierKeys {
			m[strings.ToLower(k)] = k
		}
		m["spacebar"] = "Space"
		m["return"] = "Enter"
		m["del"] = "Delete"
		m["up"] = "ArrowUp"
		m["down"] = "ArrowDown"
		m["left"] = "ArrowLeft"
		m["right"] = "ArrowRight"
		return m
	}()
)

func normalizeKeyName(raw string) string {
	key := strings.TrimSpace(raw)
	if key == "" {
		return ""
	}
	if _, ok := keyCodes[key]; ok {
		return key
	}
	if _, ok := modifierKeys[key]; ok {
		return key
	}
	if len(key) == 1 {
		ch := key[0]
		switch {
		case ch >= 'a' && ch <= 'z':
			return "Key" + string(ch-'a'+'A')
		case ch >= 'A' && ch <= 'Z':
			return "Key" + string(ch)
		case ch >= '0' && ch <= '9':
			return "Digit" + string(ch)
		}
	}
	if canonical, ok := keyNamesLower[strings.ToLower(key)]; ok {
		return canonical
	}
	return key
}

func Validate(config domain.HotkeyConfig) error {
	_, err := compile(config)
	return err
}

func compile(config domain.HotkeyConfig) ([]binding, error) {
	bindings := make([]binding, 0, len(config.Bindings))
	for i, config := range config.Bindings {
		switch config.Mode {
		case domain.HotkeyPTT, domain.HotkeyTranslate:
		default:
			return nil, fmt.Errorf("%w: binding %d has an unknown mode", domain.ErrInvalidConfig, i+1)
		}
		ch := chord{key: modifierOnly}
		for _, modifier := range config.Modifiers {
			bit := modifierBits[modifier]
			if bit == 0 || ch.mods&bit != 0 {
				return nil, fmt.Errorf("%w: binding %d has an unknown or repeated modifier", domain.ErrInvalidConfig, i+1)
			}
			ch.mods |= bit
		}
		normKey := normalizeKeyName(config.Key)
		switch {
		case normKey == "":
			if ch.mods == 0 {
				return nil, fmt.Errorf("%w: binding %d is empty", domain.ErrInvalidConfig, i+1)
			}
		case modifierKeys[normKey].mod != 0:
			key := modifierKeys[normKey]
			ch.mods |= key.mod
			ch.side = key.side
		default:
			key, ok := keyCodes[normKey]
			if !ok {
				return nil, fmt.Errorf("%w: binding %d has an unsupported key %q", domain.ErrInvalidConfig, i+1, config.Key)
			}
			ch.key = key
		}
		for j, other := range bindings {
			if conflicts(ch, other.chord) {
				return nil, fmt.Errorf("%w: bindings %d and %d conflict", domain.ErrInvalidConfig, j+1, i+1)
			}
		}
		bindings = append(bindings, binding{
			chord: ch, mode: config.Mode, toggle: config.Toggle && !config.DoubleTapHold && !config.DoubleTap,
			doubleTap: config.DoubleTap, doubleTapHold: config.DoubleTapHold && !config.DoubleTap,
		})
	}
	return bindings, nil
}

func conflicts(a, b chord) bool {
	if a == b {
		return true
	}
	if a.key != modifierOnly && b.key != modifierOnly {
		return false
	}
	if a.key == modifierOnly && b.key == modifierOnly && a.mods == b.mods && a.side != 0 && b.side != 0 {
		// Two different sides of the same modifier have distinct down events.
		for _, pair := range [...]sides{leftControl | rightControl, leftShift | rightShift,
			leftCommand | rightCommand, leftOption | rightOption} {
			if a.side|b.side == pair {
				return false
			}
		}
	}
	// A modifier-only prefix would fire before the longer binding was
	// pressed. Reject ambiguous chords at configuration time.
	return (a.key == modifierOnly && a.mods&b.mods == a.mods) ||
		(b.key == modifierOnly && b.mods&a.mods == b.mods)
}

type keyAction uint8

const (
	keyDown keyAction = iota
	keyUp
	flagsChanged
)

type keyEvent struct {
	action keyAction
	key    uint16
	mods   modifiers
	sides  sides
	repeat bool
	at     time.Time
}

type matcher struct {
	bindings               []binding
	active                 *binding
	mods                   modifiers
	sides                  sides
	swallowed              map[uint16]bool
	swallowFn              bool
	polishSkipEnabled      bool
	recordingCancelEnabled bool
	tap                    *firstTap
	doubleTapStarting      bool
	doubleTapKey           uint16
	stopTap                bool
	stopBinding            *binding
}

type firstTap struct {
	binding    binding
	down       keyEvent
	releasedAt time.Time
	released   bool
}

func newMatcher(bindings []binding) matcher {
	return matcher{bindings: bindings, swallowed: make(map[uint16]bool)}
}

func (m *matcher) cancel(at time.Time) domain.HotkeyEvent {
	m.tap = nil
	m.stopTap = false
	m.stopBinding = nil
	m.doubleTapStarting = false
	if m.active == nil {
		return domain.HotkeyEvent{}
	}
	return m.finish(domain.HotkeyCancel, at)
}

func (m *matcher) finish(kind domain.HotkeyEventType, at time.Time) domain.HotkeyEvent {
	event := domain.HotkeyEvent{Type: kind, Mode: m.active.mode, At: at}
	m.active = nil
	m.stopTap = false
	m.stopBinding = nil
	m.recordingCancelEnabled = false
	return event
}

func (m *matcher) match(input keyEvent) (event domain.HotkeyEvent, swallow bool) {
	previousMods, previousSides := m.mods, m.sides
	m.mods, m.sides = input.mods, input.sides
	secondTap := m.advanceTap(input, previousMods, previousSides)

	switch input.action {
	case keyUp:
		swallow = m.swallowed[input.key]
		delete(m.swallowed, input.key)
	case keyDown:
		if input.repeat || m.swallowed[input.key] {
			return event, m.swallowed[input.key]
		}
		if input.key == escape && (m.active != nil || m.recordingCancelEnabled || m.polishSkipEnabled) {
			m.swallowed[input.key] = true
			m.polishSkipEnabled = false
			m.recordingCancelEnabled = false
			ev := m.cancel(input.at)
			if ev.Type == "" {
				ev = domain.HotkeyEvent{Type: domain.HotkeyCancel, At: input.at}
			}
			return ev, true
		}
		if input.key == space && input.mods == 0 && m.polishSkipEnabled {
			m.polishSkipEnabled = false
			m.stopTap = false
			m.stopBinding = nil
			m.swallowed[space] = true
			return domain.HotkeyEvent{Type: domain.HotkeySkipPolish, At: input.at}, true
		}
	case flagsChanged:
		if m.swallowFn && input.key == functionKey {
			swallow = true
			m.swallowFn = m.mods&fn != 0
		}
	}

	if m.active != nil && m.active.doubleTap {
		return m.matchActiveDoubleTap(input, previousMods, previousSides, swallow)
	}

	if m.active != nil && !m.active.toggle &&
		((input.action == keyUp && input.key == m.active.key) ||
			((!m.active.doubleTapHold || m.active.key == modifierOnly) &&
				(m.mods&m.active.mods != m.active.mods || m.sides&m.active.side != m.active.side))) {
		return m.finish(domain.HotkeyRelease, input.at), swallow
	}

	if m.active == nil && m.recordingCancelEnabled {
		return m.matchExternalRecordingStop(input, previousMods, previousSides, swallow)
	}

	for _, b := range m.bindings {
		if m.mods != b.mods || m.sides&b.side != b.side {
			continue
		}
		if b.doubleTap {
			if !b.doubleTapDown(input, previousMods) {
				continue
			}
		} else if b.key == modifierOnly {
			newlyPressed := m.mods&^previousMods != 0 || b.side&^previousSides != 0
			wasMatched := previousMods == b.mods && previousSides&b.side == b.side
			if input.action != flagsChanged || !newlyPressed || wasMatched {
				continue
			}
		} else if input.action != keyDown || input.key != b.key {
			continue
		}
		if m.active != nil && (!b.toggle || *m.active != b) {
			continue
		}
		if (b.doubleTap || b.doubleTapHold) && (secondTap == nil || secondTap.binding != b) {
			m.tap = &firstTap{binding: b, down: input}
			continue
		}
		m.tap = nil
		swallow = m.swallowDown(b, input) || swallow
		if m.active != nil {
			return m.finish(domain.HotkeyRelease, input.at), swallow
		}
		m.active = &b
		if b.doubleTap {
			m.doubleTapStarting = true
			m.doubleTapKey = input.key
		}
		return domain.HotkeyEvent{Type: domain.HotkeyPress, Mode: b.mode, At: input.at}, swallow
	}
	return event, swallow
}

func (m *matcher) swallowDown(b binding, input keyEvent) bool {
	if input.action == keyDown {
		m.swallowed[input.key] = true
		return true
	}
	if b.mods == fn && input.key == functionKey {
		// Suppress the Globe key's system action for the standalone Fn shortcut.
		m.swallowFn = true
		return true
	}
	return false
}

func (m *matcher) matchActiveDoubleTap(input keyEvent, previousMods modifiers, previousSides sides, swallow bool) (domain.HotkeyEvent, bool) {
	b := *m.active
	if m.doubleTapStarting {
		if input.key == m.doubleTapKey && b.doubleTapUp(input, previousMods, previousSides) {
			m.doubleTapStarting = false
		}
		return domain.HotkeyEvent{}, swallow
	}
	if m.stopTap {
		if input.key == m.doubleTapKey && b.cleanTapUp(input, previousMods, previousSides) {
			m.tap, m.stopTap = nil, false
			return m.finish(domain.HotkeyRelease, input.at), swallow
		}
		if tapInterrupted(input, m.doubleTapKey, previousMods, previousSides) {
			m.stopTap = false
		}
		return domain.HotkeyEvent{}, swallow
	}
	if b.doubleTapDown(input, previousMods) {
		m.stopTap = true
		m.doubleTapKey = input.key
		swallow = m.swallowDown(b, input) || swallow
	}
	return domain.HotkeyEvent{}, swallow
}

func (m *matcher) matchExternalRecordingStop(input keyEvent, previousMods modifiers, previousSides sides, swallow bool) (domain.HotkeyEvent, bool) {
	if m.stopTap && m.stopBinding != nil {
		b := *m.stopBinding
		if input.key == m.doubleTapKey && b.cleanTapUp(input, previousMods, previousSides) {
			m.tap = nil
			m.stopTap = false
			m.stopBinding = nil
			m.recordingCancelEnabled = false
			return domain.HotkeyEvent{Type: domain.HotkeyRelease, Mode: b.mode, At: input.at}, swallow
		}
		if tapInterrupted(input, m.doubleTapKey, previousMods, previousSides) {
			m.stopTap = false
			m.stopBinding = nil
		}
		return domain.HotkeyEvent{}, swallow
	}

	for _, b := range m.bindings {
		if m.mods != b.mods || m.sides&b.side != b.side {
			continue
		}
		if b.doubleTap || b.doubleTapHold {
			if !b.doubleTapDown(input, previousMods) {
				continue
			}
			chosen := b
			m.tap = nil
			m.stopTap = true
			m.stopBinding = &chosen
			m.doubleTapKey = input.key
			swallow = m.swallowDown(b, input) || swallow
			return domain.HotkeyEvent{}, swallow
		}
		if b.key == modifierOnly {
			newlyPressed := m.mods&^previousMods != 0 || b.side&^previousSides != 0
			wasMatched := previousMods == b.mods && previousSides&b.side == b.side
			if input.action != flagsChanged || !newlyPressed || wasMatched {
				continue
			}
		} else if input.action != keyDown || input.key != b.key {
			continue
		}
		m.tap = nil
		m.stopTap = false
		m.stopBinding = nil
		m.recordingCancelEnabled = false
		swallow = m.swallowDown(b, input) || swallow
		return domain.HotkeyEvent{Type: domain.HotkeyPress, Mode: b.mode, At: input.at}, swallow
	}
	return domain.HotkeyEvent{}, swallow
}

func (key modifierKey) pressed(mods modifiers, flags sides) bool {
	if key.side != 0 && flags != 0 {
		return flags&key.side != 0
	}
	return mods&key.mod != 0
}

func (b binding) doubleTapDown(input keyEvent, previousMods modifiers) bool {
	if input.mods != b.mods || input.sides&b.side != b.side {
		return false
	}
	if b.key != modifierOnly {
		return input.action == keyDown && input.key == b.key
	}
	key := modifierKeyCodes[input.key]
	return input.action == flagsChanged && key.mod&b.mods != 0 &&
		(b.side == 0 || b.side == key.side) && key.pressed(input.mods, input.sides) &&
		previousMods&key.mod == 0
}

func (b binding) doubleTapUp(input keyEvent, previousMods modifiers, previousSides sides) bool {
	if b.key != modifierOnly {
		return input.action == keyUp
	}
	key := modifierKeyCodes[input.key]
	return input.action == flagsChanged && key.pressed(previousMods, previousSides) &&
		!key.pressed(input.mods, input.sides)
}

func (b binding) cleanTapUp(input keyEvent, previousMods modifiers, previousSides sides) bool {
	return b.doubleTapUp(input, previousMods, previousSides) &&
		(b.key == modifierOnly || (input.mods == previousMods && input.sides == previousSides))
}

func tapInterrupted(input keyEvent, key uint16, previousMods modifiers, previousSides sides) bool {
	return input.mods != previousMods || input.sides != previousSides ||
		(input.key != key && (input.action == keyDown || input.action == flagsChanged))
}

func (m *matcher) advanceTap(input keyEvent, previousMods modifiers, previousSides sides) *firstTap {
	tap := m.tap
	if tap == nil || input.repeat {
		return nil
	}
	if tap.binding.doubleTap {
		return m.advanceDoubleTap(tap, input, previousMods, previousSides)
	}
	sameKey := input.key == tap.down.key
	flagsChangedNow := input.mods != previousMods || input.sides != previousSides
	if tap.released {
		if input.at.Sub(tap.releasedAt) > doubleTapGap {
			m.tap = nil
		} else if input.action == keyDown || (input.action == flagsChanged && (flagsChangedNow || !sameKey)) {
			m.tap = nil
			if sameKey && input.action == tap.down.action {
				return tap
			}
		}
		return nil
	}
	if input.at.Sub(tap.down.at) > firstTapMax {
		m.tap = nil
		return nil
	}
	if tap.binding.key == modifierOnly {
		if sameKey && input.action == flagsChanged &&
			(input.mods&tap.binding.mods != tap.binding.mods || input.sides&tap.binding.side != tap.binding.side) {
			tap.released, tap.releasedAt = true, input.at
			return nil
		}
	} else if sameKey && input.action == keyUp && !flagsChangedNow {
		tap.released, tap.releasedAt = true, input.at
		return nil
	}
	if flagsChangedNow || (input.action == flagsChanged && !sameKey) || (input.action == keyDown && !sameKey) {
		m.tap = nil
	}
	return nil
}

func (m *matcher) advanceDoubleTap(tap *firstTap, input keyEvent, previousMods modifiers, previousSides sides) *firstTap {
	sameKey := input.key == tap.down.key
	if tap.released {
		if input.at.Sub(tap.releasedAt) > doubleTapGap {
			m.tap = nil
			return nil
		}
		sameTrigger := sameKey || (tap.binding.key == modifierOnly && tap.binding.side == 0 &&
			modifierKeyCodes[input.key].mod == modifierKeyCodes[tap.down.key].mod)
		if sameTrigger && tap.binding.doubleTapDown(input, previousMods) {
			m.tap = nil
			return tap
		}
	} else if input.at.Sub(tap.down.at) > firstTapMax {
		m.tap = nil
		return nil
	} else if sameKey && tap.binding.cleanTapUp(input, previousMods, previousSides) {
		tap.released, tap.releasedAt = true, input.at
		return nil
	}
	if tapInterrupted(input, tap.down.key, previousMods, previousSides) {
		m.tap = nil
	}
	return nil
}
