package hotkey

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/ybbapp/mypeless/internal/domain"
)

func testConfig(bindings ...domain.HotkeyBinding) domain.HotkeyConfig {
	return domain.HotkeyConfig{Bindings: bindings}
}

var (
	fnPTT        = domain.HotkeyBinding{Mode: domain.HotkeyPTT, Modifiers: []domain.HotkeyModifier{domain.ModifierFn}}
	optionToggle = domain.HotkeyBinding{
		Key: "Space", Modifiers: []domain.HotkeyModifier{domain.ModifierOption}, Mode: domain.HotkeyTranslate, Toggle: true,
	}
	translate = domain.HotkeyBinding{
		Key: "KeyA", Modifiers: []domain.HotkeyModifier{domain.ModifierCommand, domain.ModifierShift}, Mode: domain.HotkeyTranslate,
	}
)

func TestMatcherModesAndReleaseOrder(t *testing.T) {
	bindings, err := compile(testConfig(fnPTT, optionToggle, translate))
	if err != nil {
		t.Fatal(err)
	}
	m := newMatcher(bindings)
	tests := []struct {
		name    string
		input   keyEvent
		event   domain.HotkeyEventType
		mode    domain.HotkeyMode
		swallow bool
	}{
		{"Fn down", keyEvent{action: flagsChanged, key: functionKey, mods: fn}, domain.HotkeyPress, domain.HotkeyPTT, true},
		{"Fn repeated", keyEvent{action: flagsChanged, key: functionKey, mods: fn}, "", "", true},
		{"Fn up", keyEvent{action: flagsChanged, key: functionKey}, domain.HotkeyRelease, domain.HotkeyPTT, true},
		{"idle Escape", keyEvent{action: keyDown, key: escape}, "", "", false},
		{"plain Space down", keyEvent{action: keyDown, key: 49}, "", "", false},
		{"plain Space up", keyEvent{action: keyUp, key: 49}, "", "", false},
		{"Option+Space", keyEvent{action: keyDown, key: 49, mods: option}, domain.HotkeyPress, domain.HotkeyTranslate, true},
		{"auto-repeat", keyEvent{action: keyDown, key: 49, mods: option, repeat: true}, "", "", true},
		{"toggle holds on keyup", keyEvent{action: keyUp, key: 49, mods: option}, "", "", true},
		{"toggle off", keyEvent{action: keyDown, key: 49, mods: option}, domain.HotkeyRelease, domain.HotkeyTranslate, true},
		{"toggle key up", keyEvent{action: keyUp, key: 49, mods: option}, "", "", true},
		{"extra modifier prevents match", keyEvent{action: keyDown, key: 0, mods: command | shift | option}, "", "", false},
		{"extra modifier key up", keyEvent{action: keyUp, key: 0, mods: command | shift | option}, "", "", false},
		{"Cmd+Shift+A", keyEvent{action: keyDown, key: 0, mods: command | shift}, domain.HotkeyPress, domain.HotkeyTranslate, true},
		{"second mode while active", keyEvent{action: keyDown, key: 49, mods: command | shift | option}, "", "", false},
		{"modifier released first", keyEvent{action: flagsChanged, mods: command}, domain.HotkeyRelease, domain.HotkeyTranslate, false},
		{"swallowed key released", keyEvent{action: keyUp, key: 0, mods: command}, "", "", true},
		{"Fn another session", keyEvent{action: flagsChanged, key: functionKey, mods: fn}, domain.HotkeyPress, domain.HotkeyPTT, true},
		{"Escape passes through while recording", keyEvent{action: keyDown, key: escape, mods: fn}, "", "", false},
		{"Escape auto-repeat passes through", keyEvent{action: keyDown, key: escape, mods: fn, repeat: true}, "", "", false},
		{"Escape up passes through", keyEvent{action: keyUp, key: escape, mods: fn}, "", "", false},
		{"Fn up releases normally after Escape", keyEvent{action: flagsChanged, key: functionKey}, domain.HotkeyRelease, domain.HotkeyPTT, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.input.at = time.Now()
			got, swallow := m.match(tt.input)
			if got.Type != tt.event || got.Mode != tt.mode || swallow != tt.swallow ||
				(tt.event != "" && !got.At.Equal(tt.input.at)) {
				t.Fatalf("event = %+v, swallow = %v", got, swallow)
			}
		})
	}
}

type timedKeyStep struct {
	ms      int
	input   keyEvent
	want    domain.HotkeyEventType
	mode    domain.HotkeyMode
	swallow bool
}

func assertKeySteps(t *testing.T, config domain.HotkeyConfig, steps []timedKeyStep) {
	t.Helper()
	bindings, err := compile(config)
	if err != nil {
		t.Fatal(err)
	}
	m := newMatcher(bindings)
	runKeySteps(t, &m, steps)
}

func runKeySteps(t *testing.T, m *matcher, steps []timedKeyStep) {
	t.Helper()
	for _, step := range steps {
		step.input.at = time.Unix(0, 0).Add(time.Duration(step.ms) * time.Millisecond)
		got, swallow := m.match(step.input)
		if got.Type != step.want || got.Mode != step.mode || (step.want != "" && got.At != step.input.at) || swallow != step.swallow {
			t.Fatalf("%dms %+v: got %+v, swallow %v; want %q %q, swallow %v", step.ms, step.input, got, swallow, step.want, step.mode, step.swallow)
		}
	}
}

type tapKeys struct {
	down, up keyEvent
}

func modifierTapKeys(key uint16, mod modifiers, side sides) tapKeys {
	return tapKeys{
		down: keyEvent{action: flagsChanged, key: key, mods: mod, sides: side},
		up:   keyEvent{action: flagsChanged, key: key},
	}
}

func TestDoubleTapMacOSPresets(t *testing.T) {
	ctrlLeft := modifierTapKeys(59, control, leftControl)
	ctrlRight := modifierTapKeys(62, control, rightControl)
	cmdLeft := modifierTapKeys(55, command, leftCommand)
	cmdRight := modifierTapKeys(54, command, rightCommand)
	globe := modifierTapKeys(functionKey, fn, 0)
	for _, test := range []struct {
		name, key          string
		mod                domain.HotkeyModifier
		first, second, end tapKeys
		wrong              tapKeys
		swallow            bool
	}{
		{name: "Control left", mod: domain.ModifierControl, first: ctrlLeft, second: ctrlLeft, end: ctrlRight},
		{name: "Control right", mod: domain.ModifierControl, first: ctrlRight, second: ctrlRight, end: ctrlLeft},
		{name: "Control mixed", mod: domain.ModifierControl, first: ctrlLeft, second: ctrlRight, end: ctrlLeft},
		{name: "Fn", mod: domain.ModifierFn, first: globe, second: globe, end: globe, swallow: true},
		{name: "Right Command", key: "MetaRight", first: cmdRight, second: cmdRight, end: cmdRight, wrong: cmdLeft},
		{name: "Left Command", key: "MetaLeft", first: cmdLeft, second: cmdLeft, end: cmdLeft, wrong: cmdRight},
		{name: "Either Command left", mod: domain.ModifierCommand, first: cmdLeft, second: cmdLeft, end: cmdRight},
		{name: "Either Command right", mod: domain.ModifierCommand, first: cmdRight, second: cmdRight, end: cmdLeft},
		{name: "Either Command mixed", mod: domain.ModifierCommand, first: cmdRight, second: cmdLeft, end: cmdRight},
	} {
		t.Run(test.name, func(t *testing.T) {
			config := domain.HotkeyBinding{Key: test.key, Mode: domain.HotkeyPTT, DoubleTap: true, DoubleTapHold: true, Toggle: true}
			if test.mod != "" {
				config.Modifiers = []domain.HotkeyModifier{test.mod}
			}
			var steps []timedKeyStep
			if test.wrong.down.action == flagsChanged {
				steps = append(steps, []timedKeyStep{
					{0, test.wrong.down, "", "", false}, {25, test.wrong.up, "", "", false},
					{50, test.wrong.down, "", "", false}, {75, test.wrong.up, "", "", false},
				}...)
			}
			steps = append(steps, []timedKeyStep{
				{100, test.first.down, "", "", false}, {450, test.first.up, "", "", false},
				{850, test.second.down, domain.HotkeyPress, domain.HotkeyPTT, test.swallow},
				{900, test.second.up, "", "", test.swallow},
			}...)
			if test.wrong.down.action == flagsChanged {
				steps = append(steps, []timedKeyStep{
					{950, test.wrong.down, "", "", false}, {975, test.wrong.up, "", "", false},
				}...)
			}
			steps = append(steps, []timedKeyStep{
				{1000, test.end.down, "", "", test.swallow},
				{1050, test.end.up, domain.HotkeyRelease, domain.HotkeyPTT, test.swallow},
				{1200, test.end.down, "", "", false}, {1250, test.end.up, "", "", false},
				{1651, test.end.down, "", "", false}, {1700, test.end.up, "", "", false},
			}...)
			assertKeySteps(t, testConfig(config), steps)
		})
	}
}

func TestDoubleTapIgnoresModifierShortcuts(t *testing.T) {
	for _, test := range []struct {
		name        string
		mod         domain.HotkeyModifier
		trigger     tapKeys
		start, stop string
	}{
		{"Control", domain.ModifierControl, modifierTapKeys(59, control, leftControl), "KeyC", "KeyA"},
		{"Command", domain.ModifierCommand, modifierTapKeys(55, command, leftCommand), "KeyV", "KeyC"},
	} {
		t.Run(test.name, func(t *testing.T) {
			keys := test.trigger
			shortcut := func(action keyAction, name string) keyEvent {
				return keyEvent{action: action, key: keyCodes[name], mods: keys.down.mods, sides: keys.down.sides}
			}
			assertKeySteps(t, testConfig(domain.HotkeyBinding{Mode: domain.HotkeyPTT, Modifiers: []domain.HotkeyModifier{test.mod}, DoubleTap: true}), []timedKeyStep{
				{0, keys.down, "", "", false}, {10, shortcut(keyDown, test.start), "", "", false},
				{20, shortcut(keyUp, test.start), "", "", false}, {30, keys.up, "", "", false},
				{80, keys.down, "", "", false}, {90, shortcut(keyDown, test.start), "", "", false},
				{100, shortcut(keyUp, test.start), "", "", false}, {110, keys.up, "", "", false},
				{150, keys.down, "", "", false}, {200, keys.up, "", "", false},
				{250, keys.down, domain.HotkeyPress, domain.HotkeyPTT, false},
				{300, keys.up, "", "", false},
				{350, keys.down, "", "", false}, {360, shortcut(keyDown, test.stop), "", "", false},
				{370, shortcut(keyUp, test.stop), "", "", false}, {380, keys.up, "", "", false},
				{450, keys.down, "", "", false}, {460, shortcut(keyDown, "Tab"), "", "", false},
				{470, keys.up, "", "", false}, {480, keyEvent{action: keyUp, key: keyCodes["Tab"]}, "", "", false},
				{500, keys.down, "", "", false}, {550, keys.up, domain.HotkeyRelease, domain.HotkeyPTT, false},
			})
		})
	}
}

func TestDoubleTapFirstTapInvalidation(t *testing.T) {
	globe := modifierTapKeys(functionKey, fn, 0)
	cmd := modifierTapKeys(55, command, leftCommand)
	for _, test := range []struct {
		name  string
		steps []timedKeyStep
	}{
		{"long first press", []timedKeyStep{{0, globe.down, "", "", false}, {351, globe.up, "", "", false}}},
		{"expired gap", []timedKeyStep{{0, globe.down, "", "", false}, {99, globe.up, "", "", false}}},
		{"regular key between taps", []timedKeyStep{
			{200, globe.down, "", "", false}, {250, globe.up, "", "", false},
			{300, keyEvent{action: keyDown, key: keyCodes["KeyC"]}, "", "", false},
			{350, keyEvent{action: keyUp, key: keyCodes["KeyC"]}, "", "", false},
		}},
		{"modifier between taps", []timedKeyStep{
			{200, globe.down, "", "", false}, {250, globe.up, "", "", false},
			{300, cmd.down, "", "", false}, {350, cmd.up, "", "", false},
		}},
		{"modifier during first press", []timedKeyStep{
			{200, globe.down, "", "", false},
			{250, keyEvent{action: flagsChanged, key: 55, mods: fn | command, sides: leftCommand}, "", "", false},
			{300, keyEvent{action: flagsChanged, key: 55, mods: fn}, "", "", false},
			{350, globe.up, "", "", false},
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			assertKeySteps(t, domain.DefaultSettings().Hotkeys, append(test.steps, []timedKeyStep{
				{500, globe.down, "", "", false}, {550, globe.up, "", "", false},
				{600, globe.down, domain.HotkeyPress, domain.HotkeyPTT, true},
			}...))
		})
	}
}

func TestDoubleTapOrdinaryKeys(t *testing.T) {
	for _, test := range []struct {
		name  string
		mod   modifiers
		sides sides
	}{
		{name: "KeyF"},
		{name: "Space", mod: option, sides: leftOption},
	} {
		t.Run(test.name, func(t *testing.T) {
			config := domain.HotkeyBinding{Key: test.name, Mode: domain.HotkeyPTT, DoubleTap: true}
			if test.mod != 0 {
				config.Modifiers = []domain.HotkeyModifier{domain.ModifierOption}
			}
			down := keyEvent{action: keyDown, key: keyCodes[test.name], mods: test.mod, sides: test.sides}
			up, repeat := down, down
			up.action, repeat.repeat = keyUp, true
			optionKey := modifierTapKeys(58, option, leftOption)
			var steps []timedKeyStep
			if test.mod != 0 {
				steps = append(steps, timedKeyStep{0, optionKey.down, "", "", false})
			}
			steps = append(steps, []timedKeyStep{
				{10, down, "", "", false}, {50, up, "", "", false},
				{100, down, domain.HotkeyPress, domain.HotkeyPTT, true},
				{400, repeat, "", "", true}, {500, up, "", "", true},
			}...)
			if test.mod != 0 {
				steps = append(steps, timedKeyStep{510, optionKey.up, "", "", false}, timedKeyStep{550, optionKey.down, "", "", false})
			}
			other := down
			other.key = keyCodes["KeyA"]
			steps = append(steps, []timedKeyStep{
				{600, down, "", "", true}, {625, other, "", "", false}, {650, up, "", "", true},
				{700, down, "", "", true}, {750, up, domain.HotkeyRelease, domain.HotkeyPTT, true},
				{900, down, "", "", false}, {950, up, "", "", false},
			}...)
			assertKeySteps(t, testConfig(config), steps)
		})
	}
}

func TestDoubleTapEscapePassesThroughWithoutCancelling(t *testing.T) {
	for _, phase := range []string{"starting", "listening", "stopping"} {
		t.Run(phase, func(t *testing.T) {
			bindings, err := compile(domain.DefaultSettings().Hotkeys)
			if err != nil {
				t.Fatal(err)
			}
			m := newMatcher(bindings)
			globe := modifierTapKeys(functionKey, fn, 0)
			runKeySteps(t, &m, []timedKeyStep{
				{0, globe.down, "", "", false}, {50, globe.up, "", "", false},
				{100, globe.down, domain.HotkeyPress, domain.HotkeyPTT, true},
			})
			if phase != "starting" {
				runKeySteps(t, &m, []timedKeyStep{{150, globe.up, "", "", true}})
			}
			if phase == "stopping" {
				runKeySteps(t, &m, []timedKeyStep{{200, globe.down, "", "", true}})
			}
			runKeySteps(t, &m, []timedKeyStep{
				{250, keyEvent{action: keyDown, key: escape, mods: m.mods}, "", "", false},
				{260, keyEvent{action: keyUp, key: escape, mods: m.mods}, "", "", false},
			})
			if m.active == nil {
				t.Fatal("Escape unexpectedly cancelled active DoubleTap recording")
			}
			if phase != "listening" {
				runKeySteps(t, &m, []timedKeyStep{{300, globe.up, "", "", true}})
			}
			// Single tap Fn finishes recording normally.
			runKeySteps(t, &m, []timedKeyStep{
				{350, globe.down, "", "", true}, {400, globe.up, domain.HotkeyRelease, domain.HotkeyPTT, true},
			})
		})
	}
}

func TestDoubleTapHoldModifierAndOrdinaryKeys(t *testing.T) {
	for _, test := range []struct {
		name          string
		down, up      keyEvent
		swallowSecond bool
	}{
		{"Fn", keyEvent{action: flagsChanged, key: functionKey, mods: fn}, keyEvent{action: flagsChanged, key: functionKey}, true},
		{"AltRight", keyEvent{action: flagsChanged, key: 61, mods: option, sides: rightOption}, keyEvent{action: flagsChanged, key: 61}, false},
		{"MetaRight", keyEvent{action: flagsChanged, key: 54, mods: command, sides: rightCommand}, keyEvent{action: flagsChanged, key: 54}, false},
		{"KeyA", keyEvent{action: keyDown, key: keyCodes["KeyA"]}, keyEvent{action: keyUp, key: keyCodes["KeyA"]}, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			repeat := test.down
			repeat.repeat = test.down.action == keyDown
			assertKeySteps(t, testConfig(domain.HotkeyBinding{Key: test.name, Mode: domain.HotkeyPTT, DoubleTapHold: true, Toggle: true}), []timedKeyStep{
				{0, test.down, "", "", false},
				{350, test.up, "", "", false},
				{750, test.down, domain.HotkeyPress, domain.HotkeyPTT, test.swallowSecond},
				{1600, repeat, "", "", test.swallowSecond},
				{3000, test.up, domain.HotkeyRelease, domain.HotkeyPTT, test.swallowSecond},
				{3100, test.down, "", "", false},
				{3200, test.up, "", "", false},
			})
		})
	}
}

func TestDoubleTapHoldCancelsInvalidFirstTap(t *testing.T) {
	down := keyEvent{action: flagsChanged, key: functionKey, mods: fn}
	up := keyEvent{action: flagsChanged, key: functionKey}
	for _, test := range []struct {
		name   string
		inputs []timedKeyStep
	}{
		{"single tap", []timedKeyStep{{0, down, "", "", false}, {100, up, "", "", false}}},
		{"long first hold", []timedKeyStep{{0, down, "", "", false}, {351, up, "", "", false}, {500, down, "", "", false}, {600, up, "", "", false}}},
		{"expired gap", []timedKeyStep{{0, down, "", "", false}, {100, up, "", "", false}, {501, down, "", "", false}, {600, up, "", "", false}}},
		{"other key during first press", []timedKeyStep{
			{0, down, "", "", false},
			{20, keyEvent{action: keyDown, key: keyCodes["KeyC"], mods: fn}, "", "", false},
			{40, keyEvent{action: keyUp, key: keyCodes["KeyC"], mods: fn}, "", "", false},
			{100, up, "", "", false}, {250, down, "", "", false}, {300, up, "", "", false},
		}},
		{"Cmd+C between taps", []timedKeyStep{
			{0, down, "", "", false}, {100, up, "", "", false},
			{120, keyEvent{action: flagsChanged, key: 55, mods: command, sides: leftCommand}, "", "", false},
			{140, keyEvent{action: keyDown, key: keyCodes["KeyC"], mods: command, sides: leftCommand}, "", "", false},
			{160, keyEvent{action: keyUp, key: keyCodes["KeyC"], mods: command, sides: leftCommand}, "", "", false},
			{180, keyEvent{action: flagsChanged, key: 55}, "", "", false},
			{250, down, "", "", false}, {300, up, "", "", false},
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			config := fnPTT
			config.DoubleTapHold = true
			assertKeySteps(t, testConfig(config), test.inputs)
		})
	}
}

func TestDoubleTapHoldCoexistsWithHoldAndToggle(t *testing.T) {
	doubleTap := fnPTT
	doubleTap.DoubleTapHold = true
	down := keyEvent{action: flagsChanged, key: functionKey, mods: fn}
	up := keyEvent{action: flagsChanged, key: functionKey}
	holdDown := keyEvent{action: keyDown, key: keyCodes["KeyA"], mods: command | shift}
	holdUp := keyEvent{action: keyUp, key: keyCodes["KeyA"], mods: command | shift}
	toggleDown := keyEvent{action: keyDown, key: space, mods: option}
	toggleUp := keyEvent{action: keyUp, key: space, mods: option}
	assertKeySteps(t, testConfig(doubleTap, translate, optionToggle), []timedKeyStep{
		{0, down, "", "", false}, {50, up, "", "", false},
		{100, holdDown, domain.HotkeyPress, domain.HotkeyTranslate, true},
		{150, holdUp, domain.HotkeyRelease, domain.HotkeyTranslate, true},
		{200, down, "", "", false}, {250, up, "", "", false},
		{300, toggleDown, domain.HotkeyPress, domain.HotkeyTranslate, true},
		{350, toggleUp, "", "", true},
		{400, toggleDown, domain.HotkeyRelease, domain.HotkeyTranslate, true},
		{450, toggleUp, "", "", true},
		{500, down, "", "", false}, {550, up, "", "", false},
		{600, down, domain.HotkeyPress, domain.HotkeyPTT, true},
		{650, up, domain.HotkeyRelease, domain.HotkeyPTT, true},
	})
}

func TestLeftAndRightModifierTransitions(t *testing.T) {
	bindings, err := compile(testConfig(
		domain.HotkeyBinding{Key: "AltLeft", Mode: domain.HotkeyPTT},
		domain.HotkeyBinding{Key: "AltRight", Mode: domain.HotkeyTranslate},
	))
	if err != nil {
		t.Fatal(err)
	}
	m := newMatcher(bindings)
	step := func(side sides, want domain.HotkeyEventType, mode domain.HotkeyMode) {
		t.Helper()
		var mods modifiers
		if side != 0 {
			mods = option
		}
		event, _ := m.match(keyEvent{action: flagsChanged, mods: mods, sides: side})
		if event.Type != want || event.Mode != mode {
			t.Fatalf("side %x: event = %+v", side, event)
		}
	}
	step(leftOption, domain.HotkeyPress, domain.HotkeyPTT)
	step(leftOption|rightOption, "", "")
	step(rightOption, domain.HotkeyRelease, domain.HotkeyPTT)
	step(0, "", "")
	step(rightOption, domain.HotkeyPress, domain.HotkeyTranslate)
	step(0, domain.HotkeyRelease, domain.HotkeyTranslate)
}

func TestCompileRejectsConflictingShortcuts(t *testing.T) {
	for _, config := range []domain.HotkeyConfig{
		testConfig(fnPTT, domain.HotkeyBinding{Key: "Fn", Mode: domain.HotkeyTranslate}),
		testConfig(fnPTT, domain.HotkeyBinding{Key: "Space", Modifiers: fnPTT.Modifiers, Mode: domain.HotkeyTranslate}),
		testConfig(translate, domain.HotkeyBinding{Key: "KeyA", Mode: domain.HotkeyPTT, Modifiers: []domain.HotkeyModifier{
			domain.ModifierShift, domain.ModifierCommand,
		}}),
		testConfig(domain.HotkeyBinding{Key: "Escape", Mode: domain.HotkeyPTT}),
		testConfig(domain.HotkeyBinding{Mode: domain.HotkeyPTT}),
		testConfig(domain.HotkeyBinding{Key: "Space", Mode: "unknown"}),
	} {
		if _, err := compile(config); !errors.Is(err, domain.ErrInvalidConfig) {
			t.Errorf("compile(%+v) = %v", config, err)
		}
	}
}

func TestCompileNormalizesFriendlyKeyNames(t *testing.T) {
	bindings, err := compile(testConfig(
		domain.HotkeyBinding{Key: "a", Modifiers: []domain.HotkeyModifier{domain.ModifierOption}, Mode: domain.HotkeyPTT},
		domain.HotkeyBinding{Key: "space", Modifiers: []domain.HotkeyModifier{domain.ModifierCommand}, Mode: domain.HotkeyTranslate},
		domain.HotkeyBinding{Key: "1", Modifiers: []domain.HotkeyModifier{domain.ModifierControl}, Mode: domain.HotkeyTranslate},
	))
	if err != nil {
		t.Fatalf("compile friendly names failed: %v", err)
	}
	if len(bindings) != 3 {
		t.Fatalf("len(bindings) = %d, want 3", len(bindings))
	}
	if bindings[0].key != keyCodes["KeyA"] || bindings[1].key != keyCodes["Space"] || bindings[2].key != keyCodes["Digit1"] {
		t.Fatalf("unexpected key codes: %+v", bindings)
	}
}

type fakeTap struct {
	handle func(keyEvent) bool
	err    error
	stops  int
}

func (t *fakeTap) check() error { return t.err }
func (t *fakeTap) stop()        { t.stops++ }

func TestManagerArmsAndDisarmsPolishSkip(t *testing.T) {
	tap := &fakeTap{}
	manager := &manager{open: func(_ context.Context, handle func(keyEvent) bool, _ func()) (eventTap, error) {
		tap.handle = handle
		return tap, nil
	}}
	if err := manager.Start(t.Context(), testConfig(fnPTT)); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = manager.Stop(context.Background()) })
	now := time.Now()
	down := keyEvent{action: keyDown, key: space, at: now}
	up := keyEvent{action: keyUp, key: space}
	manager.SetPolishSkipEnabled(true)
	manager.SetPolishSkipEnabled(false)
	if tap.handle(down) || tap.handle(up) {
		t.Fatal("disabled skip intercepted Space")
	}
	manager.SetPolishSkipEnabled(true)
	if !tap.handle(down) {
		t.Fatal("armed skip did not intercept Space")
	}
	manager.SetPolishSkipEnabled(false)
	if !tap.handle(up) || tap.handle(down) {
		t.Fatal("disarming should swallow the in-flight keyUp, but not the next press")
	}
	select {
	case event := <-manager.Events():
		if event != (domain.HotkeyEvent{Type: domain.HotkeySkipPolish, At: now}) {
			t.Fatalf("unexpected event: %+v", event)
		}
	case <-time.After(time.Second):
		t.Fatal("missing skip event")
	}
}

func TestManagerExternalRecordingDoesNotInterceptSpace(t *testing.T) {
	tap := &fakeTap{}
	m := &manager{open: func(_ context.Context, handle func(keyEvent) bool, _ func()) (eventTap, error) {
		tap.handle = handle
		return tap, nil
	}}
	if err := m.Start(t.Context(), testConfig(fnPTT)); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.Stop(context.Background()) })

	now := time.Now()
	m.SetExternalRecordingActive(true)
	if tap.handle(keyEvent{action: keyDown, key: space, at: now}) || tap.handle(keyEvent{action: keyUp, key: space, at: now.Add(40 * time.Millisecond)}) {
		t.Fatal("external recording intercepted plain Space")
	}
	if tap.handle(keyEvent{action: keyDown, key: space, at: now.Add(120 * time.Millisecond)}) {
		t.Fatal("double-tap Space is no longer a commit shortcut")
	}
	select {
	case ev := <-m.Events():
		t.Fatalf("unexpected event from plain Space: %+v", ev)
	default:
	}
}

func TestManagerRollsBackInvalidOrUnavailableUpdate(t *testing.T) {
	tap := &fakeTap{}
	m := &manager{open: func(_ context.Context, handle func(keyEvent) bool, _ func()) (eventTap, error) {
		tap.handle = handle
		return tap, nil
	}}
	ctx := t.Context()
	if err := m.Start(ctx, testConfig(fnPTT)); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.Stop(context.Background()) })
	events := m.Events()
	expect := func(kind domain.HotkeyEventType, mode domain.HotkeyMode) {
		t.Helper()
		select {
		case event := <-events:
			if event.Type != kind || event.Mode != mode {
				t.Fatalf("event = %+v, want %s/%s", event, kind, mode)
			}
		case <-time.After(time.Second):
			t.Fatal("missing hotkey event")
		}
	}
	failure := errors.New("tap refused configuration")
	tap.err = failure
	if err := m.UpdateConfig(ctx, testConfig(translate)); !errors.Is(err, failure) {
		t.Fatalf("failed UpdateConfig = %v", err)
	}
	if err := m.UpdateConfig(ctx, testConfig(fnPTT, fnPTT)); !errors.Is(err, domain.ErrInvalidConfig) {
		t.Fatalf("invalid UpdateConfig = %v", err)
	}
	tap.handle(keyEvent{action: flagsChanged, key: functionKey, mods: fn})
	expect(domain.HotkeyPress, domain.HotkeyPTT)
	tap.handle(keyEvent{action: flagsChanged, key: functionKey})
	expect(domain.HotkeyRelease, domain.HotkeyPTT)

	tap.err = nil
	if err := m.UpdateConfig(ctx, testConfig(optionToggle)); err != nil {
		t.Fatal(err)
	}
	if tap.handle(keyEvent{action: flagsChanged, key: functionKey, mods: fn}) {
		t.Fatal("removed Fn binding still active")
	}
	tap.handle(keyEvent{action: keyDown, key: 49, mods: option})
	expect(domain.HotkeyPress, domain.HotkeyTranslate)
	if err := m.UpdateConfig(ctx, testConfig(translate)); err != nil {
		t.Fatal(err)
	}
	// Updating bindings mid-recording must not emit HotkeyCancel.
	select {
	case ev := <-events:
		t.Fatalf("UpdateConfig unexpectedly emitted %+v", ev)
	case <-time.After(25 * time.Millisecond):
	}
	if err := m.Stop(ctx); err != nil {
		t.Fatal(err)
	}
	if _, open := <-events; open || tap.stops != 1 {
		t.Fatalf("Stop: channel open = %v, tap stops = %d", open, tap.stops)
	}
}

func TestManagerResetActiveReArmsDoubleTap(t *testing.T) {
	tap := &fakeTap{}
	m := &manager{open: func(_ context.Context, handle func(keyEvent) bool, _ func()) (eventTap, error) {
		tap.handle = handle
		return tap, nil
	}}
	ctx := t.Context()
	ctrlDouble := domain.HotkeyBinding{
		Mode:      domain.HotkeyPTT,
		Modifiers: []domain.HotkeyModifier{domain.ModifierControl},
		DoubleTap: true,
	}
	if err := m.Start(ctx, testConfig(ctrlDouble)); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.Stop(context.Background()) })
	events := m.Events()

	base := time.Unix(2000, 0)
	down := func(ms int64) keyEvent {
		return keyEvent{action: flagsChanged, key: 59, mods: control, sides: leftControl, at: base.Add(time.Duration(ms) * time.Millisecond)}
	}
	up := func(ms int64) keyEvent {
		return keyEvent{action: flagsChanged, key: 59, at: base.Add(time.Duration(ms) * time.Millisecond)}
	}

	// Double-tap Control starts recording.
	tap.handle(down(0))
	tap.handle(up(80))
	tap.handle(down(200))
	tap.handle(up(260))
	select {
	case ev := <-events:
		if ev.Type != domain.HotkeyPress || ev.Mode != domain.HotkeyPTT {
			t.Fatalf("first double-tap event = %+v, want press/ptt", ev)
		}
	case <-time.After(time.Second):
		t.Fatal("missing first double-tap press")
	}

	// Simulate silence auto-stop calling ResetActive(): must NOT emit Cancel.
	m.ResetActive()
	select {
	case ev := <-events:
		t.Fatalf("ResetActive unexpectedly emitted %+v", ev)
	case <-time.After(50 * time.Millisecond):
	}

	// Next double-tap immediately starts a brand-new recording.
	tap.handle(down(1000))
	tap.handle(up(1070))
	tap.handle(down(1180))
	tap.handle(up(1240))
	select {
	case ev := <-events:
		if ev.Type != domain.HotkeyPress || ev.Mode != domain.HotkeyPTT {
			t.Fatalf("second double-tap event = %+v, want press/ptt", ev)
		}
	case <-time.After(time.Second):
		t.Fatal("missing second double-tap press after ResetActive")
	}
}

func TestManagerEscapePassesThroughDuringRecordingAndPolish(t *testing.T) {
	tap := &fakeTap{}
	m := &manager{open: func(_ context.Context, handle func(keyEvent) bool, _ func()) (eventTap, error) {
		tap.handle = handle
		return tap, nil
	}}
	if err := m.Start(t.Context(), testConfig(fnPTT)); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.Stop(context.Background()) })

	now := time.Now()
	// External recording active: Esc must pass through untouched and not emit cancel.
	m.SetExternalRecordingActive(true)
	if tap.handle(keyEvent{action: keyDown, key: escape, at: now}) {
		t.Fatal("Escape must not be swallowed when external recording is active")
	}
	if tap.handle(keyEvent{action: keyUp, key: escape, at: now.Add(20 * time.Millisecond)}) {
		t.Fatal("Escape keyUp must not be swallowed")
	}
	select {
	case ev := <-m.Events():
		t.Fatalf("unexpected event for Escape during external recording: %+v", ev)
	case <-time.After(25 * time.Millisecond):
	}

	// AI polishing active: Esc must pass through untouched while plain Space still skips polish.
	m.SetPolishSkipEnabled(true)
	if tap.handle(keyEvent{action: keyDown, key: escape, at: now.Add(time.Second)}) {
		t.Fatal("Escape must not be swallowed during AI polish")
	}
	select {
	case ev := <-m.Events():
		t.Fatalf("unexpected event for Escape during polish: %+v", ev)
	case <-time.After(25 * time.Millisecond):
	}
	if !tap.handle(keyEvent{action: keyDown, key: space, at: now.Add(2 * time.Second)}) {
		t.Fatal("plain Space should still skip AI polish")
	}
	select {
	case ev := <-m.Events():
		if ev.Type != domain.HotkeySkipPolish {
			t.Fatalf("expected HotkeySkipPolish, got %+v", ev)
		}
	case <-time.After(time.Second):
		t.Fatal("missing HotkeySkipPolish event")
	}
}

func TestPhoneRecordingSingleTapStopsDoubleTapAndDoubleTapHold(t *testing.T) {
	ctrlLeft := modifierTapKeys(59, control, leftControl)
	ctrlRight := modifierTapKeys(62, control, rightControl)
	optLeft := modifierTapKeys(58, option, leftOption)
	optRight := modifierTapKeys(61, option, rightOption)
	cmdLeft := modifierTapKeys(55, command, leftCommand)
	globe := modifierTapKeys(functionKey, fn, 0)

	tests := []struct {
		name      string
		binding   domain.HotkeyBinding
		stopTap   tapKeys
		nextTap   tapKeys
		swallow   bool
		interrupt func(ms int) []timedKeyStep
	}{
		{
			name:    "control_double",
			binding: domain.HotkeyBinding{Mode: domain.HotkeyPTT, Modifiers: []domain.HotkeyModifier{domain.ModifierControl}, DoubleTap: true},
			stopTap: ctrlLeft,
			nextTap: ctrlRight,
			interrupt: func(ms int) []timedKeyStep {
				return []timedKeyStep{
					{ms, ctrlLeft.down, "", "", false},
					{ms + 10, keyEvent{action: keyDown, key: keyCodes["KeyC"], mods: control, sides: leftControl}, "", "", false},
					{ms + 20, keyEvent{action: keyUp, key: keyCodes["KeyC"], mods: control, sides: leftControl}, "", "", false},
					{ms + 30, ctrlLeft.up, "", "", false},
				}
			},
		},
		{
			name:    "fn_double",
			binding: domain.HotkeyBinding{Mode: domain.HotkeyPTT, Modifiers: []domain.HotkeyModifier{domain.ModifierFn}, DoubleTap: true},
			stopTap: globe,
			nextTap: globe,
			swallow: true,
			interrupt: func(ms int) []timedKeyStep {
				return []timedKeyStep{
					{ms, globe.down, "", "", true},
					{ms + 10, keyEvent{action: keyDown, key: keyCodes["Delete"], mods: fn}, "", "", false},
					{ms + 20, keyEvent{action: keyUp, key: keyCodes["Delete"], mods: fn}, "", "", false},
					{ms + 30, globe.up, "", "", true},
				}
			},
		},
		{
			name:    "option_double",
			binding: domain.HotkeyBinding{Mode: domain.HotkeyPTT, Modifiers: []domain.HotkeyModifier{domain.ModifierOption}, DoubleTap: true},
			stopTap: optLeft,
			nextTap: optRight,
			interrupt: func(ms int) []timedKeyStep {
				return []timedKeyStep{
					{ms, optLeft.down, "", "", false},
					{ms + 10, keyEvent{action: keyDown, key: keyCodes["Tab"], mods: option, sides: leftOption}, "", "", false},
					{ms + 20, optLeft.up, "", "", false},
					{ms + 30, keyEvent{action: keyUp, key: keyCodes["Tab"]}, "", "", false},
				}
			},
		},
		{
			name:    "command_double",
			binding: domain.HotkeyBinding{Mode: domain.HotkeyPTT, Modifiers: []domain.HotkeyModifier{domain.ModifierCommand}, DoubleTap: true},
			stopTap: cmdLeft,
			nextTap: cmdLeft,
			interrupt: func(ms int) []timedKeyStep {
				return []timedKeyStep{
					{ms, cmdLeft.down, "", "", false},
					{ms + 10, keyEvent{action: keyDown, key: keyCodes["KeyC"], mods: command, sides: leftCommand}, "", "", false},
					{ms + 20, keyEvent{action: keyUp, key: keyCodes["KeyC"], mods: command, sides: leftCommand}, "", "", false},
					{ms + 30, cmdLeft.up, "", "", false},
				}
			},
		},
		{
			name:    "fn_double_tap_hold",
			binding: domain.HotkeyBinding{Mode: domain.HotkeyPTT, Modifiers: []domain.HotkeyModifier{domain.ModifierFn}, DoubleTapHold: true},
			stopTap: globe,
			nextTap: globe,
			swallow: true,
			interrupt: func(ms int) []timedKeyStep {
				return []timedKeyStep{
					{ms, globe.down, "", "", true},
					{ms + 10, keyEvent{action: keyDown, key: keyCodes["KeyC"], mods: fn}, "", "", false},
					{ms + 20, keyEvent{action: keyUp, key: keyCodes["KeyC"], mods: fn}, "", "", false},
					{ms + 30, globe.up, "", "", true},
				}
			},
		},
		{
			name:    "alt_right_double_tap_hold",
			binding: domain.HotkeyBinding{Key: "AltRight", Mode: domain.HotkeyPTT, DoubleTapHold: true},
			stopTap: optRight,
			nextTap: optRight,
			interrupt: func(ms int) []timedKeyStep {
				return []timedKeyStep{
					// Wrong side (AltLeft) must not stop recording either.
					{ms, optLeft.down, "", "", false},
					{ms + 20, optLeft.up, "", "", false},
					// Interrupted right option shortcut must not stop recording.
					{ms + 40, optRight.down, "", "", false},
					{ms + 50, keyEvent{action: keyDown, key: keyCodes["Tab"], mods: option, sides: rightOption}, "", "", false},
					{ms + 60, keyEvent{action: keyUp, key: keyCodes["Tab"], mods: option, sides: rightOption}, "", "", false},
					{ms + 70, optRight.up, "", "", false},
				}
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tap := &fakeTap{}
			m := &manager{open: func(_ context.Context, handle func(keyEvent) bool, _ func()) (eventTap, error) {
				tap.handle = handle
				return tap, nil
			}}
			if err := m.Start(t.Context(), testConfig(tt.binding)); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = m.Stop(context.Background()) })
			events := m.Events()
			base := time.Unix(3000, 0)
			send := func(ms int, ev keyEvent, wantSwallow bool) {
				t.Helper()
				ev.at = base.Add(time.Duration(ms) * time.Millisecond)
				if got := tap.handle(ev); got != wantSwallow {
					t.Fatalf("%dms %+v: swallow = %v, want %v", ms, ev, got, wantSwallow)
				}
			}
			expectNoEvent := func() {
				t.Helper()
				select {
				case ev := <-events:
					t.Fatalf("unexpected event: %+v", ev)
				case <-time.After(30 * time.Millisecond):
				}
			}
			expectEvent := func(wantType domain.HotkeyEventType, wantMode domain.HotkeyMode) {
				t.Helper()
				select {
				case ev := <-events:
					if ev.Type != wantType || ev.Mode != wantMode {
						t.Fatalf("event = %+v, want %s/%s", ev, wantType, wantMode)
					}
				case <-time.After(time.Second):
					t.Fatalf("missing expected event %s/%s", wantType, wantMode)
				}
			}

			// Phone starts recording: externalRecordingActive=true, active=nil.
			m.SetExternalRecordingActive(true)

			// Shortcut combo (e.g. Ctrl+C / Option+Tab) must NOT stop recording.
			for _, step := range tt.interrupt(0) {
				send(step.ms, step.input, step.swallow)
			}
			expectNoEvent()

			// Clean single tap must emit HotkeyRelease immediately on key up.
			send(200, tt.stopTap.down, tt.swallow)
			expectNoEvent()
			send(260, tt.stopTap.up, tt.swallow)
			expectEvent(domain.HotkeyRelease, domain.HotkeyPTT)

			// A reflexive immediate second tap (user double-tapping out of habit) must NOT start a new recording.
			send(350, tt.stopTap.down, false)
			send(400, tt.stopTap.up, false)
			expectNoEvent()

			// Controller finishes StopRecording and disarms + resets active state.
			m.SetExternalRecordingActive(false)
			m.ResetActive()

			// Next normal double-tap cleanly starts a brand-new recording.
			send(1000, tt.nextTap.down, false)
			send(1060, tt.nextTap.up, false)
			send(1160, tt.nextTap.down, tt.swallow)
			expectEvent(domain.HotkeyPress, domain.HotkeyPTT)
			send(1220, tt.nextTap.up, tt.swallow)
			if tt.binding.DoubleTapHold {
				expectEvent(domain.HotkeyRelease, domain.HotkeyPTT)
			} else {
				send(1300, tt.nextTap.down, tt.swallow)
				send(1360, tt.nextTap.up, tt.swallow)
				expectEvent(domain.HotkeyRelease, domain.HotkeyPTT)
			}
		})
	}
}

func TestPhoneRecordingNonDoubleTapHotkeysStopWithoutLatching(t *testing.T) {
	globe := modifierTapKeys(functionKey, fn, 0)
	optRight := modifierTapKeys(61, option, rightOption)
	optLeft := modifierTapKeys(58, option, leftOption)

	tests := []struct {
		name    string
		binding domain.HotkeyBinding
		press   func(ms int) []timedKeyStep
		newRec  func(ms int) []timedKeyStep
	}{
		{
			name:    "Fn hold",
			binding: fnPTT,
			press: func(ms int) []timedKeyStep {
				return []timedKeyStep{
					{ms, globe.down, domain.HotkeyPress, domain.HotkeyPTT, true},
					{ms + 40, globe.down, "", "", true},
					{ms + 80, globe.up, "", "", true},
				}
			},
			newRec: func(ms int) []timedKeyStep {
				return []timedKeyStep{
					{ms, globe.down, domain.HotkeyPress, domain.HotkeyPTT, true},
					{ms + 80, globe.up, domain.HotkeyRelease, domain.HotkeyPTT, true},
				}
			},
		},
		{
			name:    "Right Option hold",
			binding: domain.HotkeyBinding{Key: "AltRight", Mode: domain.HotkeyPTT},
			press: func(ms int) []timedKeyStep {
				return []timedKeyStep{
					// Left Option must not stop a Right Option binding.
					{ms, optLeft.down, "", "", false},
					{ms + 20, optLeft.up, "", "", false},
					{ms + 40, optRight.down, domain.HotkeyPress, domain.HotkeyPTT, false},
					{ms + 80, optRight.up, "", "", false},
				}
			},
			newRec: func(ms int) []timedKeyStep {
				return []timedKeyStep{
					{ms, optRight.down, domain.HotkeyPress, domain.HotkeyPTT, false},
					{ms + 80, optRight.up, domain.HotkeyRelease, domain.HotkeyPTT, false},
				}
			},
		},
		{
			name:    "Option+Space toggle",
			binding: optionToggle,
			press: func(ms int) []timedKeyStep {
				return []timedKeyStep{
					{ms, optLeft.down, "", "", false},
					{ms + 20, keyEvent{action: keyDown, key: space, mods: option, sides: leftOption}, domain.HotkeyPress, domain.HotkeyTranslate, true},
					{ms + 40, keyEvent{action: keyDown, key: space, mods: option, sides: leftOption, repeat: true}, "", "", true},
					{ms + 60, keyEvent{action: keyUp, key: space, mods: option, sides: leftOption}, "", "", true},
					{ms + 80, optLeft.up, "", "", false},
				}
			},
			newRec: func(ms int) []timedKeyStep {
				return []timedKeyStep{
					{ms, optLeft.down, "", "", false},
					{ms + 20, keyEvent{action: keyDown, key: space, mods: option, sides: leftOption}, domain.HotkeyPress, domain.HotkeyTranslate, true},
					{ms + 40, keyEvent{action: keyUp, key: space, mods: option, sides: leftOption}, "", "", true},
					{ms + 60, keyEvent{action: keyDown, key: space, mods: option, sides: leftOption}, domain.HotkeyRelease, domain.HotkeyTranslate, true},
					{ms + 80, keyEvent{action: keyUp, key: space, mods: option, sides: leftOption}, "", "", true},
					{ms + 100, optLeft.up, "", "", false},
				}
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			bindings, err := compile(testConfig(tt.binding))
			if err != nil {
				t.Fatal(err)
			}
			m := newMatcher(bindings)
			m.externalRecordingActive = true

			runKeySteps(t, &m, tt.press(0))
			if m.active != nil || m.externalRecordingActive || m.stopTap || m.stopBinding != nil {
				t.Fatalf("unexpected residual state after stopping phone recording: active=%v external=%v stopTap=%v", m.active, m.externalRecordingActive, m.stopTap)
			}

			runKeySteps(t, &m, tt.newRec(500))
			if m.active != nil {
				t.Fatalf("active still latched after follow-up recording: %+v", m.active)
			}
		})
	}
}

func TestPhoneRecordingEscapePassesThroughAndKeepsExternalRecordingActive(t *testing.T) {
	ctrlDouble := domain.HotkeyBinding{
		Mode:      domain.HotkeyPTT,
		Modifiers: []domain.HotkeyModifier{domain.ModifierControl},
		DoubleTap: true,
	}
	bindings, err := compile(testConfig(ctrlDouble))
	if err != nil {
		t.Fatal(err)
	}
	m := newMatcher(bindings)
	m.externalRecordingActive = true
	ctrlLeft := modifierTapKeys(59, control, leftControl)

	runKeySteps(t, &m, []timedKeyStep{
		{0, ctrlLeft.down, "", "", false},
		{40, keyEvent{action: keyDown, key: escape, mods: control, sides: leftControl}, "", "", false},
		{60, keyEvent{action: keyUp, key: escape, mods: control, sides: leftControl}, "", "", false},
		{80, ctrlLeft.up, "", "", false},
		// Subsequent clean single tap still stops the phone recording cleanly.
		{150, ctrlLeft.down, "", "", false},
		{200, ctrlLeft.up, domain.HotkeyRelease, domain.HotkeyPTT, false},
	})
	if m.active != nil || m.stopTap || m.stopBinding != nil || m.externalRecordingActive {
		t.Fatal("unexpected residual external recording state")
	}
}
