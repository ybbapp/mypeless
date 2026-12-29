package hotkey

import (
	"testing"

	"github.com/ybbapp/mypeless/internal/domain"
)

func TestEventTapBindingsLoadWithoutRegistering(t *testing.T) {
	api, err := loadTap()
	if err != nil {
		t.Fatal(err)
	}
	if api.defaultMode == 0 || tapHandler() == 0 {
		t.Fatal("missing run loop mode or callback")
	}
}

func TestEventTapSwallowsOnlyArmedPlainSpace(t *testing.T) {
	var flags uint64
	var code uint16 = space
	var repeat bool
	state := newMatcher(nil)
	var seen []domain.HotkeyEvent
	tap := &macTap{
		api: &tapAPI{
			flags: func(uintptr) uint64 { return flags },
			field: func(_ uintptr, field uint32) int64 {
				switch field {
				case cgKeyCode:
					return int64(code)
				case cgAutoRepeat:
					if repeat {
						return 1
					}
				}
				return 0
			},
		},
		handle: func(input keyEvent) bool {
			event, swallowed := state.match(input)
			if event.Type != "" {
				seen = append(seen, event)
			}
			return swallowed
		},
	}
	id := tapIDs.Add(1)
	taps.Store(id, tap)
	defer taps.Delete(id)
	const event = 1
	step := func(kind uint32, wanted uintptr) {
		t.Helper()
		if got := onCGEvent(0, kind, event, id); got != wanted {
			t.Fatalf("event type %d flags %#x repeat %t returned %d, want %d", kind, flags, repeat, got, wanted)
		}
	}
	step(cgKeyDown, event)
	step(cgKeyUp, event)
	state.polishSkipEnabled = true
	flags = cgMaskCommand
	step(cgKeyDown, event)
	step(cgKeyUp, event)
	flags = 0
	step(cgKeyDown, 0)
	repeat = true
	step(cgKeyDown, 0)
	flags = cgMaskShift
	step(cgKeyUp, 0)
	flags, repeat = 0, false
	step(cgKeyDown, event)
	step(cgKeyUp, event)
	if len(seen) != 1 || seen[0].Type != domain.HotkeySkipPolish || seen[0].At.IsZero() {
		t.Fatalf("events = %+v, want one timestamped skip", seen)
	}
	state.active = &binding{mode: domain.HotkeyPTT}
	state.polishSkipEnabled = true
	code = escape
	step(cgKeyDown, event)
	step(cgKeyUp, event)
	if len(seen) != 1 {
		t.Fatalf("Escape must pass through without emitting cancel: %+v", seen)
	}
}

func TestEventTapPassesSelfInjectedMarker(t *testing.T) {
	var userData int64
	sourcePID := ownPID + 100
	var code uint16 = escape
	state := newMatcher(nil)
	state.active = &binding{mode: domain.HotkeyPTT}
	state.polishSkipEnabled = true
	var seen []domain.HotkeyEvent
	tap := &macTap{
		api: &tapAPI{
			flags: func(uintptr) uint64 { return 0 },
			field: func(_ uintptr, field uint32) int64 {
				switch field {
				case cgKeyCode:
					return int64(code)
				case cgSourcePID:
					return sourcePID
				case cgSourceUserData:
					return userData
				}
				return 0
			},
		},
		handle: func(input keyEvent) bool {
			event, swallowed := state.match(input)
			if event.Type != "" {
				seen = append(seen, event)
			}
			return swallowed
		},
	}
	id := tapIDs.Add(1)
	taps.Store(id, tap)
	defer taps.Delete(id)

	const event = 42
	// Marked with Mypeless magic: must pass through even from another PID and armed cancel/skip.
	userData = domain.InjectedEventMarker
	for _, key := range []uint16{escape, space} {
		code = key
		if got := onCGEvent(0, cgKeyDown, event, id); got != event {
			t.Fatalf("self-injected key %d down returned %d, want pass-through %d", key, got, event)
		}
		if got := onCGEvent(0, cgKeyUp, event, id); got != event {
			t.Fatalf("self-injected key %d up returned %d, want pass-through %d", key, got, event)
		}
	}
	if len(seen) != 0 {
		t.Fatalf("self-injected events triggered hotkeys: %+v", seen)
	}

	// Unmarked (or foreign magic) from another PID: Space still matched and swallowed while armed.
	userData = 0x564F5854 // Voxt's marker, not ours
	code = space
	if got := onCGEvent(0, cgKeyDown, event, id); got != 0 {
		t.Fatalf("foreign marker space down returned %d, want swallowed 0", got)
	}
	if got := onCGEvent(0, cgKeyUp, event, id); got != 0 {
		t.Fatalf("foreign marker space up returned %d, want swallowed 0", got)
	}
	if len(seen) != 1 || seen[0].Type != domain.HotkeySkipPolish {
		t.Fatalf("foreign event = %+v, want skip_polish", seen)
	}
}

func TestEventTapConsumesVisualSelectCancellation(t *testing.T) {
	active, cancellations, recordingKeys := true, 0, 0
	SetVisualSelectEscInterceptor(func() bool {
		if !active {
			return false
		}
		active = false
		cancellations++
		return true
	})
	t.Cleanup(func() { SetVisualSelectEscInterceptor(nil) })
	tap := &macTap{
		api: &tapAPI{
			field: func(_ uintptr, field uint32) int64 {
				if field == cgKeyCode {
					return escape
				}
				return 0
			},
			flags: func(uintptr) uint64 { return 0 },
		},
		handle: func(keyEvent) bool { recordingKeys++; return false },
	}
	id := tapIDs.Add(1)
	taps.Store(id, tap)
	t.Cleanup(func() { taps.Delete(id) })
	const event uintptr = 12345
	for _, kind := range []uint32{cgRightMouseDown, cgRightMouseDrag, cgRightMouseUp} {
		if onCGEvent(0, kind, event, id) != 0 {
			t.Fatalf("cancelling right mouse event %d reached the target app", kind)
		}
	}
	for _, kind := range []uint32{cgRightMouseDown, cgRightMouseUp} {
		if onCGEvent(0, kind, event, id) != event {
			t.Fatalf("ordinary right mouse event %d was consumed", kind)
		}
	}
	active = true
	for _, kind := range []uint32{cgKeyDown, cgKeyDown, cgKeyUp} {
		if onCGEvent(0, kind, event, id) != 0 {
			t.Fatalf("cancelling Escape event %d reached the hotkey matcher", kind)
		}
	}
	if cancellations != 2 || recordingKeys != 0 {
		t.Fatalf("selection cancels=%d, recording keys=%d", cancellations, recordingKeys)
	}
}
