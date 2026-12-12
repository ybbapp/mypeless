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
		{"Escape", keyEvent{action: keyDown, key: escape, mods: fn}, domain.HotkeyCancel, domain.HotkeyPTT, true},
		{"Escape auto-repeat", keyEvent{action: keyDown, key: escape, mods: fn, repeat: true}, "", "", true},
		{"Escape up", keyEvent{action: keyUp, key: escape, mods: fn}, "", "", true},
		{"Fn up after cancel", keyEvent{action: flagsChanged, key: functionKey}, "", "", true},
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
	for _, step := range steps {
		step.input.at = time.Unix(0, 0).Add(time.Duration(step.ms) * time.Millisecond)
		got, swallow := m.match(step.input)
		if got.Type != step.want || got.Mode != step.mode || (step.want != "" && got.At != step.input.at) || swallow != step.swallow {
			t.Fatalf("%dms %+v: got %+v, swallow %v; want %q %q, swallow %v", step.ms, step.input, got, swallow, step.want, step.mode, step.swallow)
		}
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
	expect(domain.HotkeyCancel, domain.HotkeyTranslate)
	if err := m.Stop(ctx); err != nil {
		t.Fatal(err)
	}
	if _, open := <-events; open || tap.stops != 1 {
		t.Fatalf("Stop: channel open = %v, tap stops = %d", open, tap.stops)
	}
}
