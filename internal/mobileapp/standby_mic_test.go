package mobileapp

import (
	"errors"
	"testing"
	"time"

	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/i18n"
)

type fakeStandbyTimer struct {
	duration time.Duration
	fn       func()
	stopped  bool
}

type fakeStandbyClock struct {
	timers []*fakeStandbyTimer
}

func (c *fakeStandbyClock) after(d time.Duration, fn func()) func() {
	t := &fakeStandbyTimer{duration: d, fn: fn}
	c.timers = append(c.timers, t)
	return func() { t.stopped = true }
}

func (c *fakeStandbyClock) last() *fakeStandbyTimer {
	if len(c.timers) == 0 {
		return nil
	}
	return c.timers[len(c.timers)-1]
}

func newStandbyTestApp(t *testing.T) (*app, *fakeStandbyClock) {
	t.Helper()
	clock := &fakeStandbyClock{}
	a := newApp(silentHaptics{}, func(command) bool { return true })
	a.after = clock.after
	a.power = make(chan powerState, 1)
	a.connected = true
	a.peer = &client{}
	return a, clock
}

func drainPower(t *testing.T, a *app) powerState {
	t.Helper()
	select {
	case st := <-a.power:
		return st
	default:
		t.Fatal("expected powerState update")
		return powerState{}
	}
}

func TestStandbyMicDefaultTimeoutAndNilSafe(t *testing.T) {
	var nilApp *app
	if nilApp.isStandbyMicOff() {
		t.Fatal("nil app must report isStandbyMicOff() == false")
	}
	a := newApp(silentHaptics{}, nil)
	if got := a.standbyMicDuration(); got != 15*time.Minute {
		t.Fatalf("default standbyMicDuration = %v, want 15m", got)
	}
	a.ensureStandbyMic().timeout = 2 * time.Second
	if got := a.standbyMicDuration(); got != 2*time.Second {
		t.Fatalf("injected standbyMicDuration = %v, want 2s", got)
	}
}

func TestStandbyMicControllerNeverTimesOut(t *testing.T) {
	a, clock := newStandbyTestApp(t)
	a.updateControl(event{Type: "control-state", IsController: true}, a.now())
	if len(clock.timers) != 0 {
		t.Fatalf("controller must not start standby timer, got %d", len(clock.timers))
	}
	if a.isStandbyMicOff() {
		t.Fatal("controller must not have standbyMicOff")
	}
	st := drainPower(t, a)
	if !st.alive || !st.micKeepAlive || st.standbyOff || !st.callKit || !st.proximity {
		t.Fatalf("unexpected controller powerState: %+v", st)
	}
	// Even if a stale expiration callback fires directly while controller, nothing turns off.
	stState := a.ensureStandbyMic()
	stState.mu.Lock()
	gen := stState.gen
	stState.mu.Unlock()
	a.expireStandbyMic(gen, true)
	if a.isStandbyMicOff() {
		t.Fatal("controller must never turn off standby mic on expire")
	}
}

func TestStandbyMicNonControllerExpiresWithoutDisconnecting(t *testing.T) {
	a, clock := newStandbyTestApp(t)
	a.updateControl(event{Type: "control-state", IsController: false}, a.now())
	if len(clock.timers) != 1 {
		t.Fatalf("expected 1 standby timer, got %d", len(clock.timers))
	}
	if clock.timers[0].duration != 15*time.Minute {
		t.Fatalf("timer duration = %v, want 15m", clock.timers[0].duration)
	}
	initialPower := drainPower(t, a)
	if !initialPower.alive || !initialPower.micKeepAlive || initialPower.standbyOff || !initialPower.callKit {
		t.Fatalf("expected mic keep-alive active before timeout: %+v", initialPower)
	}

	// Duplicate control-state(isController=false) must NOT reset the active countdown.
	a.updateControl(event{Type: "control-state", IsController: false}, a.now())
	if len(clock.timers) != 1 || clock.timers[0].stopped {
		t.Fatalf("duplicate non-controller update must not restart timer: count=%d stopped=%v", len(clock.timers), clock.timers[0].stopped)
	}

	// Fire the 15m timer.
	clock.timers[0].fn()
	if !a.isStandbyMicOff() {
		t.Fatal("expected standbyMicOff == true after timeout")
	}
	if !a.connected || a.reconnecting {
		t.Fatalf("timeout must NOT disconnect WebRTC session: connected=%v reconnecting=%v", a.connected, a.reconnecting)
	}
	if a.wantMic() {
		t.Fatal("wantMic() must be false when standbyMicOff is true")
	}
	expiredPower := drainPower(t, a)
	if !expiredPower.alive || expiredPower.micKeepAlive || !expiredPower.standbyOff || expiredPower.callKit || expiredPower.proximity {
		t.Fatalf("unexpected powerState after standby timeout: %+v", expiredPower)
	}

	// Duplicate non-controller control-state after timeout must keep standbyMicOff == true.
	a.updateControl(event{Type: "control-state", IsController: false}, a.now())
	if !a.isStandbyMicOff() {
		t.Fatal("duplicate non-controller state must not clear standbyMicOff")
	}
}

func TestStandbyMicActivityResetsAndRestores(t *testing.T) {
	a, clock := newStandbyTestApp(t)
	a.updateControl(event{Type: "control-state", IsController: false}, a.now())
	drainPower(t, a)
	first := clock.timers[0]

	// Activity before expiry cancels old timer and starts a fresh 15m timer.
	a.noteVoiceActivity()
	if !first.stopped {
		t.Fatal("old timer should be stopped on voice activity")
	}
	if len(clock.timers) != 2 {
		t.Fatalf("expected 2 timers after activity reset, got %d", len(clock.timers))
	}
	// Firing the stale first timer must be a no-op.
	first.fn()
	if a.isStandbyMicOff() {
		t.Fatal("stale timer callback must not turn off mic")
	}

	// Firing the second timer expires standby mic.
	second := clock.timers[1]
	second.fn()
	if !a.isStandbyMicOff() {
		t.Fatal("expected standbyMicOff after second timer fired")
	}
	expired := drainPower(t, a)
	if expired.micKeepAlive || !expired.standbyOff {
		t.Fatalf("expected micKeepAlive=false standbyOff=true, got %+v", expired)
	}

	// Explicit voice tap restores standby mic and starts a new countdown.
	a.startVoice()
	if a.isStandbyMicOff() {
		t.Fatal("startVoice must clear standbyMicOff")
	}
	restored := drainPower(t, a)
	if !restored.alive || !restored.micKeepAlive || restored.standbyOff || !restored.callKit {
		t.Fatalf("expected restored powerState after startVoice, got %+v", restored)
	}
	if len(clock.timers) != 3 || clock.timers[2].stopped {
		t.Fatalf("expected fresh timer after startVoice, got %d timers", len(clock.timers))
	}

	// Expire again, then test requestControl restores standby mic.
	clock.timers[2].fn()
	if !a.isStandbyMicOff() {
		t.Fatal("expected standbyMicOff after third timer fired")
	}
	drainPower(t, a)
	a.requestControl(a.now())
	if a.isStandbyMicOff() {
		t.Fatal("requestControl must clear standbyMicOff")
	}
	restoredByReq := drainPower(t, a)
	if !restoredByReq.micKeepAlive || restoredByReq.standbyOff {
		t.Fatalf("expected micKeepAlive=true after requestControl, got %+v", restoredByReq)
	}

	// Expire again, then test voice-arm URL restores standby mic (while live/stop-mic does not).
	clock.last().fn()
	if !a.isStandbyMicOff() {
		t.Fatal("expected standbyMicOff before URL test")
	}
	drainPower(t, a)
	a.handleOpenURL("mypeless-remote://live/stop-mic", nil)
	if !a.isStandbyMicOff() {
		t.Fatal("live/stop-mic must not wake standby mic")
	}
	for _, url := range []string{
		"mypeless-remote://voice-arm",
		"mypeless-remote://dictate",
		"mypeless-remote://confirm-dictation",
	} {
		a.handleOpenURL(url, nil)
		if a.isStandbyMicOff() {
			t.Fatalf("%s must clear standbyMicOff", url)
		}
		drainPower(t, a)
		clock.last().fn()
		if !a.isStandbyMicOff() {
			t.Fatalf("expected re-expiration after %s", url)
		}
		drainPower(t, a)
	}
}

func TestStandbyMicSwitchBackToControllerCancelsAndRestores(t *testing.T) {
	a, clock := newStandbyTestApp(t)
	// Start as controller, demote to non-controller, let it expire, then promote back.
	a.updateControl(event{Type: "control-state", IsController: true}, a.now())
	drainPower(t, a)

	a.updateControl(event{Type: "control-state", IsController: false}, a.now())
	drainPower(t, a)
	if len(clock.timers) != 1 {
		t.Fatalf("expected fresh timer on demotion to non-controller, got %d", len(clock.timers))
	}
	clock.timers[0].fn()
	if !a.isStandbyMicOff() {
		t.Fatal("expected standbyMicOff after timeout")
	}
	drainPower(t, a)

	// Switch back to controller.
	a.updateControl(event{Type: "control-state", IsController: true}, a.now())
	if a.isStandbyMicOff() {
		t.Fatal("switching back to controller must clear standbyMicOff")
	}
	st := drainPower(t, a)
	if !st.alive || !st.micKeepAlive || st.standbyOff || !st.callKit || !st.proximity {
		t.Fatalf("unexpected controller powerState after recovery: %+v", st)
	}

	// Demoting again starts a brand-new 15m timer.
	a.updateControl(event{Type: "control-state", IsController: false}, a.now())
	if len(clock.timers) != 2 || clock.timers[1].stopped {
		t.Fatalf("expected brand-new timer on second demotion, got %d", len(clock.timers))
	}
}

func TestStandbyMicGenerationGuardOnRoleSwitch(t *testing.T) {
	a, clock := newStandbyTestApp(t)
	a.updateControl(event{Type: "control-state", IsController: false}, a.now())
	drainPower(t, a)
	stale := clock.timers[0]

	a.updateControl(event{Type: "control-state", IsController: true}, a.now())
	if !stale.stopped {
		t.Fatal("timer should be stopped when becoming controller")
	}
	drainPower(t, a)

	// Become non-controller again, then invoke the stale timer callback.
	a.updateControl(event{Type: "control-state", IsController: false}, a.now())
	drainPower(t, a)
	stale.fn()
	if a.isStandbyMicOff() {
		t.Fatal("stale timer callback from previous non-controller epoch must not turn off mic")
	}
}

func TestStandbyMicDisconnectAndReconnectClearState(t *testing.T) {
	a, clock := newStandbyTestApp(t)
	a.updateControl(event{Type: "control-state", IsController: false}, a.now())
	drainPower(t, a)
	t1 := clock.timers[0]

	// disconnect() cancels active timer and clears standbyMicOff.
	t1.fn()
	if !a.isStandbyMicOff() {
		t.Fatal("expected standbyMicOff before disconnect")
	}
	drainPower(t, a)
	a.disconnect()
	if a.isStandbyMicOff() {
		t.Fatal("disconnect must clear standbyMicOff")
	}
	if st := drainPower(t, a); st.alive || st.micKeepAlive || st.standbyOff || st.callKit {
		t.Fatalf("unexpected powerState after disconnect: %+v", st)
	}

	// failed() (entering reconnect) cancels timer and clears standbyMicOff.
	a.connected = true
	a.reconnecting = false
	a.peer = &client{}
	a.updateControl(event{Type: "control-state", IsController: false}, a.now())
	drainPower(t, a)
	t2 := clock.last()
	a.failed(errors.New("temporary drop"))
	if !t2.stopped {
		t.Fatal("failed()/resetPeer() must stop standby timer")
	}
	if a.isStandbyMicOff() {
		t.Fatal("failed()/resetPeer() must clear standbyMicOff")
	}
}

func TestStandbyMicDefersWhenRecordingActive(t *testing.T) {
	a, clock := newStandbyTestApp(t)
	a.updateControl(event{Type: "control-state", IsController: false}, a.now())
	drainPower(t, a)
	a.micLive = true

	clock.timers[0].fn()
	if a.isStandbyMicOff() {
		t.Fatal("must not shut down mic while recording is active")
	}
	if len(clock.timers) != 2 || clock.timers[1].stopped {
		t.Fatalf("expected rescheduled standby timer while recording, got %d", len(clock.timers))
	}

	a.micLive = false
	clock.timers[1].fn()
	if !a.isStandbyMicOff() {
		t.Fatal("expected standbyMicOff once recording ended and next timer fired")
	}
}

func TestStandbyMicRealTimerShortDuration(t *testing.T) {
	a := newApp(silentHaptics{}, func(command) bool { return true })
	a.ensureStandbyMic().timeout = 30 * time.Millisecond
	a.power = make(chan powerState, 1)
	a.connected = true
	a.peer = &client{}
	t.Cleanup(func() { a.cancelStandbyMic(true) })

	a.updateControl(event{Type: "control-state", IsController: false}, a.now())
	drainPower(t, a)

	select {
	case st := <-a.power:
		if !a.isStandbyMicOff() {
			t.Fatal("expected standbyMicOff == true when real timer emitted powerState")
		}
		if !st.alive || st.micKeepAlive || !st.standbyOff || st.callKit {
			t.Fatalf("unexpected powerState from real timer: %+v", st)
		}
	case <-time.After(time.Second):
		t.Fatal("real timer did not fire within timeout")
	}
}

func TestStandbyMicHintTextLifecycle(t *testing.T) {
	a, clock := newStandbyTestApp(t)
	a.updateControl(event{Type: "control-state", IsController: false}, a.now())
	drainPower(t, a)

	if got := a.standbyMicHintText(domain.LanguageChinese); got != "" {
		t.Fatalf("hint before standby timeout = %q, want empty", got)
	}

	// Expire standby mic: hint must become active for non-controller.
	clock.last().fn()
	drainPower(t, a)
	if !a.isStandbyMicOff() {
		t.Fatal("expected standbyMicOff == true")
	}
	if got, want := a.standbyMicHintText(domain.LanguageChinese), i18n.T(domain.LanguageChinese, "mobile.standby.micOff"); got != want || got == "" {
		t.Fatalf("zh standby hint = %q, want %q", got, want)
	}
	if got, want := a.standbyMicHintText(domain.LanguageEnglish), i18n.T(domain.LanguageEnglish, "mobile.standby.micOff"); got != want || got == "" {
		t.Fatalf("en standby hint = %q, want %q", got, want)
	}

	// Voice activity restores mic and clears hint.
	a.noteVoiceActivity()
	drainPower(t, a)
	if got := a.standbyMicHintText(domain.LanguageChinese); got != "" {
		t.Fatalf("hint after noteVoiceActivity = %q, want empty", got)
	}

	// Re-expire, then regain control: hint must clear.
	clock.last().fn()
	drainPower(t, a)
	if got := a.standbyMicHintText(domain.LanguageChinese); got == "" {
		t.Fatal("expected standby hint active after re-expiration")
	}
	a.updateControl(event{Type: "control-state", IsController: true}, a.now())
	drainPower(t, a)
	if got := a.standbyMicHintText(domain.LanguageChinese); got != "" {
		t.Fatalf("hint after regaining control = %q, want empty", got)
	}
}
