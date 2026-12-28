package hotkey

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/ybbapp/mypeless/internal/domain"
)

func TestEnsureVerificationAndRecovery(t *testing.T) {
	var taps []*fakeTap
	m := &manager{open: func(_ context.Context, handle func(keyEvent) bool, _ func()) (eventTap, error) {
		if len(taps) > 0 && taps[len(taps)-1].stops != 1 {
			t.Fatal("overlapping sessions")
		}
		if handle(keyEvent{action: flagsChanged, key: functionKey, mods: fn}) {
			t.Fatal("probe swallowed key")
		}
		tap := &fakeTap{handle: handle}
		taps = append(taps, tap)
		return tap, nil
	}}
	ctx := t.Context()
	defer m.Stop(ctx)
	opts := domain.ListenerOptions{Accessibility: domain.PermissionGranted, InputMonitoring: domain.PermissionDenied, Verify: true}
	cfg := testConfig(fnPTT)
	if err := m.Ensure(ctx, cfg, opts); err != nil {
		t.Fatal(err)
	}
	events := m.Events()
	opts.Verify = false
	if err := m.Ensure(ctx, cfg, opts); err != nil || !m.Health().Verifying {
		t.Fatal(err, m.Health())
	}
	down := keyEvent{action: flagsChanged, key: functionKey, mods: fn}
	up := keyEvent{action: flagsChanged, key: functionKey}
	if taps[0].handle(keyEvent{action: keyDown, key: space}) || !taps[0].handle(down) {
		t.Fatal("verification mismatch")
	}
	taps[0].handle(up)
	if !m.Health().Verified || len(taps) != 1 {
		t.Fatal(m.Health())
	}
	select {
	case ev := <-events:
		t.Fatal(ev)
	case <-time.After(20 * time.Millisecond):
	}
	taps[0].handle(down)
	select {
	case ev := <-events:
		if ev.Type != domain.HotkeyPress {
			t.Fatal(ev)
		}
	case <-time.After(time.Second):
		t.Fatal("missing real press")
	}
	taps[0].err = domain.TapDisabled
	if err := m.Ensure(ctx, cfg, opts); err != nil || len(taps) != 2 {
		t.Fatal(err)
	}
	if _, ok := <-events; ok {
		t.Fatal("old channel open")
	}
}

func TestFailedEnsureDeduplicated(t *testing.T) {
	opens := 0
	m := &manager{open: func(context.Context, func(keyEvent) bool, func()) (eventTap, error) {
		opens++
		return nil, domain.TapCreateFailed
	}}
	opts := domain.ListenerOptions{Accessibility: domain.PermissionGranted}
	var wg sync.WaitGroup
	for range 16 {
		wg.Go(func() {
			if err := m.Ensure(t.Context(), testConfig(fnPTT), opts); err != domain.TapCreateFailed {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if opens != 1 || m.Health().Failure != domain.TapCreateFailed {
		t.Fatal(opens, m.Health())
	}
	opts.InputMonitoring = domain.PermissionGranted
	_ = m.Ensure(t.Context(), testConfig(fnPTT), opts)
	opts.Retry = true
	_ = m.Ensure(t.Context(), testConfig(fnPTT), opts)
	if opens != 3 {
		t.Fatal(opens)
	}
}

func TestConcurrentManagerLifecycle(t *testing.T) {
	var taps []*fakeTap
	m := &manager{open: func(context.Context, func(keyEvent) bool, func()) (eventTap, error) {
		if len(taps) > 0 && taps[len(taps)-1].stops != 1 {
			t.Error("old tap still active")
		}
		tap := &fakeTap{}
		taps = append(taps, tap)
		return tap, nil
	}}
	var wg sync.WaitGroup
	for range 32 {
		wg.Go(func() {
			ctx := t.Context()
			_ = m.Start(ctx, testConfig(fnPTT))
			_ = m.UpdateConfig(ctx, testConfig(optionToggle))
			_ = m.Stop(ctx)
		})
	}
	wg.Wait()
	for _, tap := range taps {
		if tap.stops != 1 {
			t.Fatal(tap.stops)
		}
	}
}

func TestManagerPreservesExternalRecordingAcrossUpdateEnsureAndReset(t *testing.T) {
	type tapHook struct {
		tap   *fakeTap
		reset func()
	}
	var hooks []tapHook
	m := &manager{open: func(_ context.Context, handle func(keyEvent) bool, reset func()) (eventTap, error) {
		tap := &fakeTap{handle: handle}
		hooks = append(hooks, tapHook{tap: tap, reset: reset})
		return tap, nil
	}}
	ctx := t.Context()
	defer m.Stop(ctx)

	fnDouble := domain.HotkeyBinding{Mode: domain.HotkeyPTT, Modifiers: []domain.HotkeyModifier{domain.ModifierFn}, DoubleTap: true}
	ctrlDouble := domain.HotkeyBinding{Mode: domain.HotkeyPTT, Modifiers: []domain.HotkeyModifier{domain.ModifierControl}, DoubleTap: true}
	opts := domain.ListenerOptions{Accessibility: domain.PermissionGranted}
	if err := m.Ensure(ctx, testConfig(fnDouble), opts); err != nil {
		t.Fatal(err)
	}

	ctrlLeft := modifierTapKeys(59, control, leftControl)
	globe := modifierTapKeys(functionKey, fn, 0)
	base := time.Unix(4000, 0)
	at := func(ev keyEvent, ms int) keyEvent {
		ev.at = base.Add(time.Duration(ms) * time.Millisecond)
		return ev
	}

	// 1. Hot-updating config mid-recording (even while holding the old stopTap key)
	// must keep externalRecordingActive intact so the new binding single-taps to stop.
	m.SetExternalRecordingActive(true)
	hooks[0].tap.handle(at(globe.down, 0))
	if err := m.UpdateConfig(ctx, testConfig(ctrlDouble)); err != nil {
		t.Fatal(err)
	}
	hooks[0].tap.handle(at(globe.up, 30))
	select {
	case ev := <-m.Events():
		t.Fatalf("removed binding emitted %+v", ev)
	case <-time.After(20 * time.Millisecond):
	}
	hooks[0].tap.handle(at(ctrlLeft.down, 100))
	hooks[0].tap.handle(at(ctrlLeft.up, 150))
	select {
	case ev := <-m.Events():
		if ev.Type != domain.HotkeyRelease || ev.Mode != domain.HotkeyPTT {
			t.Fatalf("after UpdateConfig: got %+v, want release/ptt", ev)
		}
	case <-time.After(time.Second):
		t.Fatal("missing HotkeyRelease after UpdateConfig")
	}

	// 2. Ensure with Retry=true on a healthy tap preserves externalRecordingActive.
	m.SetExternalRecordingActive(true)
	retryOpts := opts
	retryOpts.Retry = true
	if err := m.Ensure(ctx, testConfig(ctrlDouble), retryOpts); err != nil {
		t.Fatal(err)
	}
	hooks[0].tap.handle(at(ctrlLeft.down, 300))
	hooks[0].tap.handle(at(ctrlLeft.up, 350))
	select {
	case ev := <-m.Events():
		if ev.Type != domain.HotkeyRelease || ev.Mode != domain.HotkeyPTT {
			t.Fatalf("after Ensure(Retry): got %+v, want release/ptt", ev)
		}
	case <-time.After(time.Second):
		t.Fatal("missing HotkeyRelease after Ensure(Retry)")
	}

	// 3. session.reset() (e.g. macOS CGEventTap timeout) preserves active recording
	// without EVER emitting HotkeyCancel — both for external and keyboard-started sessions.
	m.SetExternalRecordingActive(true)
	hooks[0].reset()
	select {
	case ev := <-m.Events():
		t.Fatalf("reset() unexpectedly emitted %+v", ev)
	case <-time.After(20 * time.Millisecond):
	}
	hooks[0].tap.handle(at(ctrlLeft.down, 500))
	hooks[0].tap.handle(at(ctrlLeft.up, 550))
	select {
	case ev := <-m.Events():
		if ev.Type != domain.HotkeyRelease || ev.Mode != domain.HotkeyPTT {
			t.Fatalf("after reset(): got %+v, want release/ptt", ev)
		}
	case <-time.After(time.Second):
		t.Fatal("missing HotkeyRelease after reset()")
	}

	// 3b. Keyboard-started double-tap recording survives CGEventTap timeout reset without cancel.
	hooks[0].tap.handle(at(ctrlLeft.down, 600))
	hooks[0].tap.handle(at(ctrlLeft.up, 640))
	hooks[0].tap.handle(at(ctrlLeft.down, 700))
	hooks[0].tap.handle(at(ctrlLeft.up, 740))
	select {
	case ev := <-m.Events():
		if ev.Type != domain.HotkeyPress || ev.Mode != domain.HotkeyPTT {
			t.Fatalf("expected press/ptt, got %+v", ev)
		}
	case <-time.After(time.Second):
		t.Fatal("missing double-tap press")
	}
	hooks[0].reset()
	select {
	case ev := <-m.Events():
		t.Fatalf("CGEventTap reset killed keyboard recording with %+v", ev)
	case <-time.After(25 * time.Millisecond):
	}
	hooks[0].tap.handle(at(ctrlLeft.down, 820))
	hooks[0].tap.handle(at(ctrlLeft.up, 860))
	select {
	case ev := <-m.Events():
		if ev.Type != domain.HotkeyRelease || ev.Mode != domain.HotkeyPTT {
			t.Fatalf("after keyboard reset(): got %+v, want release/ptt", ev)
		}
	case <-time.After(time.Second):
		t.Fatal("missing HotkeyRelease after keyboard reset()")
	}

	// 4. Tap rebuild via Ensure after TapDisabled preserves externalRecordingActive.
	m.SetExternalRecordingActive(true)
	hooks[0].tap.err = domain.TapDisabled
	if err := m.Ensure(ctx, testConfig(ctrlDouble), opts); err != nil {
		t.Fatal(err)
	}
	if len(hooks) != 2 {
		t.Fatalf("expected tap rebuild, got %d taps", len(hooks))
	}
	events := m.Events()
	hooks[1].tap.handle(at(ctrlLeft.down, 1000))
	hooks[1].tap.handle(at(ctrlLeft.up, 1050))
	select {
	case ev := <-events:
		if ev.Type != domain.HotkeyRelease || ev.Mode != domain.HotkeyPTT {
			t.Fatalf("after tap rebuild: got %+v, want release/ptt", ev)
		}
	case <-time.After(time.Second):
		t.Fatal("missing HotkeyRelease after tap rebuild")
	}
}
