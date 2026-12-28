package mobileapp

import (
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

type handsetFixture struct {
	handsetController
	clock, deadline    time.Time
	fire               func()
	commands, feedback []string
	monitored          int
}

func newHandsetFixture() *handsetFixture {
	f := &handsetFixture{}
	f.clock = time.Date(2026, 12, 21, 9, 0, 0, 0, time.UTC)
	f.now = func() time.Time { return f.clock }
	f.after = func(d time.Duration, run func()) func() {
		f.deadline, f.fire = f.clock.Add(d), run
		return func() { f.fire = nil }
	}
	f.send = func(action string) bool { f.commands = append(f.commands, action); return true }
	f.vibrate = func(action string) { f.feedback = append(f.feedback, action) }
	f.refresh = func() {}
	f.monitor = func(epoch int, _ bool) { f.monitored = epoch }
	f.update(handsetGate{connected: true, control: true, ready: true, micLive: true})
	return f
}

func (f *handsetFixture) advance(ms int) {
	end := f.clock.Add(time.Duration(ms) * time.Millisecond)
	for f.fire != nil && !end.Before(f.deadline) {
		run := f.fire
		f.clock, f.fire = f.deadline, nil
		run()
	}
	f.clock = end
}

func (f *handsetFixture) proximity(near bool) {
	f.sample("proximity", handsetEvent{Epoch: f.monitored, Near: &near})
}

func (f *handsetFixture) pose(value string) {
	f.sample("posture", handsetEvent{Epoch: f.monitored, Posture: value})
}

func (f *handsetFixture) posePitch(value string, pitchDeg float64, faceDown, sideways bool) {
	f.sample("posture", handsetEvent{
		Epoch:    f.monitored,
		Posture:  value,
		PitchDeg: &pitchDeg,
		FaceDown: &faceDown,
		Sideways: sideways,
	})
}

func (f *handsetFixture) level(v float32) {
	f.audioLevel(v, f.clock)
}

func (f *handsetFixture) arm() {
	f.HandsetModeEnabled = true
	f.update(f.gate)
	f.sample("proximityAvailable", handsetEvent{Epoch: f.monitored, Available: true, ScreenOff: true})
	f.pose("upright")
	f.proximity(false)
}

func (f *handsetFixture) armRaiseOnly() {
	f.HandsetModeEnabled = true
	f.update(f.gate)
	prox, raise := false, true
	f.sample("proximityAvailable", handsetEvent{
		Epoch:              f.monitored,
		Available:          true,
		ProximityAvailable: &prox,
		RaiseAvailable:     &raise,
	})
}

func (f *handsetFixture) check(t *testing.T, want ...string) {
	t.Helper()
	if !slices.Equal(f.commands, want) || !slices.Equal(f.feedback, want) {
		t.Fatalf("commands %v feedback %v want %v", f.commands, f.feedback, want)
	}
}

func TestHandsetDebounce(t *testing.T) {
	f := newHandsetFixture()
	if f.watching || f.HandsetModeEnabled {
		t.Fatal("unexpected opt-in")
	}
	f.HandsetModeEnabled = true
	f.update(f.gate)
	f.sample("proximityAvailable", handsetEvent{Epoch: f.monitored, Available: true})
	f.pose("upright")
	f.proximity(true)
	f.advance(500)
	f.check(t)
	f.proximity(false)
	f.proximity(true)
	f.advance(249)
	late := f.fire
	f.proximity(false)
	f.proximity(true)
	late()
	f.advance(249)
	f.check(t)
	f.proximity(true)
	f.advance(1)
	f.check(t, "start")
	f.proximity(false)
	f.advance(299)
	f.proximity(true)
	f.advance(300)
	f.check(t, "start")
	f.pose("faceDown")
	f.proximity(false)
	f.advance(299)
	f.check(t, "start")
	f.advance(1)
	f.check(t, "start", "stop")
	if f.FirstSuccess {
		t.Fatal("local stop is not confirmation")
	}
	f.caption("success")
	if !f.celebrating || !f.FirstSuccess {
		t.Fatal(f.hint())
	}
	f.advance(2499)
	if f.hint() == "" {
		t.Fatal("hint cleared early")
	}
	f.advance(1)
	if f.hint() != "" {
		t.Fatal(f.hint())
	}
}

func TestHandsetShortCutoff(t *testing.T) {
	for hold, action := range map[int]string{149: "cancel", 150: "stop"} {
		f := newHandsetFixture()
		f.arm()
		f.proximity(true)
		f.advance(250 + hold)
		f.proximity(false)
		f.advance(300)
		f.check(t, "start", action)
	}
}

func TestHandsetPosture(t *testing.T) {
	for _, pose := range []string{"faceDown", "upsideDown"} {
		f := newHandsetFixture()
		f.arm()
		f.proximity(true)
		f.advance(240)
		f.pose(pose)
		f.advance(400)
		f.pose("upright")
		f.advance(300)
		f.check(t)
		f.proximity(false)
		f.proximity(true)
		f.advance(250)
		f.check(t, "start")
	}
}

func TestHandsetSafetyReset(t *testing.T) {
	for name, block := range map[string]func(*handsetGate){
		"mute":         func(g *handsetGate) { g.muted = true },
		"control":      func(g *handsetGate) { g.control = false },
		"disconnect":   func(g *handsetGate) { g.connected = false },
		"interruption": func(g *handsetGate) { g.ready = false },
	} {
		t.Run(name, func(t *testing.T) {
			for _, ms := range []int{249, 250} {
				f := newHandsetFixture()
				f.arm()
				old := f.monitored
				f.proximity(true)
				f.advance(ms)
				before, blocked := f.gate, f.gate
				block(&blocked)
				f.update(blocked)
				if f.monitored != 0 || f.fire != nil || f.automatic {
					t.Fatal("still armed")
				}
				f.update(before)
				f.sample("proximityAvailable", handsetEvent{Epoch: f.monitored, Available: true})
				f.pose("upright")
				far := false
				f.sample("proximity", handsetEvent{Epoch: old, Near: &far})
				f.proximity(true)
				f.advance(1000)
				if ms == 249 {
					f.check(t)
				} else {
					f.check(t, "start", "cancel")
				}
			}
		})
	}
}

func TestHandsetManualPriority(t *testing.T) {
	f := newHandsetFixture()
	f.arm()
	f.proximity(true)
	manual := f.gate
	manual.manual = true
	f.update(manual)
	f.advance(500)
	f.proximity(false)
	f.advance(500)
	f.check(t)
	manual.manual = false
	f.update(manual)
	f.arm()
	f.proximity(true)
	f.advance(250)
	f.ended()
	f.proximity(true)
	f.advance(500)
	f.proximity(false)
	f.advance(500)
	f.check(t, "start")
}

func TestHandsetPracticeAndMissingSensor(t *testing.T) {
	f := newHandsetFixture()
	f.update(handsetGate{practice: true})
	f.sample("proximityAvailable", handsetEvent{Epoch: f.monitored})
	if f.hint() != "当前设备无法感应姿态或贴耳，请用按钮听写" {
		t.Fatal(f.hint())
	}
	f.sample("proximityAvailable", handsetEvent{Epoch: f.monitored, Available: true})
	f.pose("upright")
	f.proximity(false)
	f.proximity(true)
	f.advance(500)
	f.proximity(false)
	f.advance(300)
	if len(f.commands) != 0 || !slices.Equal(f.feedback, []string{"start", "stop"}) || f.awaitingResult {
		t.Fatal(f.commands, f.feedback)
	}
}

func TestHandsetGuide(t *testing.T) {
	var actions []string
	click := func(label string) func() { return func() { actions = append(actions, label) } }
	view := ui.NewTester(func() { handsetGuide("", click("开启抬手即说"), click("暂不开启"), click("试一下")) }, 390, 440)
	view.Frame()
	for _, label := range []string{"抬起开口 · 开始", "放下或停顿 · 上屏"} {
		if !slices.Contains(view.Texts(), label) {
			t.Fatal(view.Texts())
		}
	}
	want := []string{"试一下", "开启抬手即说", "暂不开启"}
	for _, label := range want {
		if err := view.Click(label); err != nil {
			t.Fatal(err, view.Texts())
		}
		view.Frame()
	}
	if !slices.Equal(actions, want) {
		t.Fatal(actions)
	}
}

func TestHandsetMicAndBusy(t *testing.T) {
	f := newHandsetFixture()
	f.arm()
	g := f.gate
	g.busy = true
	f.update(g)
	if f.watching {
		t.Fatal("armed during desktop dictation")
	}
	g.busy, g.micLive = false, false
	f.update(g)
	f.arm()
	f.proximity(true)
	f.advance(500)
	f.proximity(false)
	g.micLive = true
	f.update(g)
	f.advance(500)
	f.check(t)
	f.proximity(true)
	f.advance(250)
	g.busy, g.micLive = true, false
	f.update(g)
	f.proximity(false)
	f.advance(300)
	f.check(t, "start", "cancel")
}

func TestHandsetFailedCommand(t *testing.T) {
	f := newHandsetFixture()
	f.arm()
	f.send = func(string) bool { return false }
	f.proximity(true)
	f.advance(500)
	f.proximity(false)
	f.advance(500)
	if f.automatic || !slices.Equal(f.feedback, []string{"cancel"}) {
		t.Fatal(f.feedback)
	}
}

func TestHandsetSheet(t *testing.T) {
	r := newApp(silentHaptics{}, nil)
	r.connected = true
	h := &handsetMode{remote: r, open: ui.NewSignal(false)}
	h.monitor = func(int, bool) {}
	h.refresh = r.refresh
	r.handset = h
	r.desktop.state.Available = true
	view := ui.NewTester(r.view, 390, 844)
	if _, ok := view.Find("进入桌面模式"); !ok {
		t.Fatal(view.Texts())
	}
	for _, label := range []string{"抬手即说", "试一下", "结束演练", "暂不开启"} {
		if err := view.Click(label); err != nil {
			t.Fatal(err, view.Texts())
		}
		for range 35 {
			view.Advance(16 * time.Millisecond)
		}
	}
	if h.open.Peek() || h.practice || h.HandsetModeEnabled {
		t.Fatal("decline should dismiss the sheet")
	}
}

func TestHandsetCaptionWithLiveDesktop(t *testing.T) {
	r := newApp(silentHaptics{}, nil)
	r.connected = true
	r.desktop.open = true
	r.peer = &client{}
	r.prefs.KeepAlive = true
	h := &handsetMode{remote: r, ready: true, open: ui.NewSignal(false)}
	r.handset = h
	h.monitor = func(int, bool) {}
	h.vibrate = func(string) {}
	h.after = func(time.Duration, func()) func() { return func() {} }
	h.refresh = r.refresh
	h.HandsetModeEnabled = true
	h.saved = h.handsetPreferences
	r.refresh()
	r.pendingStart, h.automatic = true, true
	r.receive(event{Type: "caption", Phase: "listening", RejectedAction: "start"})
	if h.automatic || !h.gate.manual || !r.voiceControls().recording {
		t.Fatal("handset took over desktop recording")
	}
	r.receive(event{Type: "caption", Phase: "idle"})
	h.awaitingResult = true
	h.saved.FirstSuccess = true // simulate already persisted preferences without Keychain access
	r.receive(event{Type: "caption", Phase: "success"})
	if !h.FirstSuccess || !h.celebrating || r.captionAnim.hideAt.IsZero() {
		t.Fatal("missing handset or live desktop feedback")
	}
	h.close()
	r.refresh()
	if h.watching {
		t.Fatal("monitor survived quit")
	}
}

func handsetDesktopView(t *testing.T, muted bool) *harness {
	return render(t, func(r *app) {
		r.desktop.state.Available = true
		r.desktop.open = true
		r.muted = muted
		h := &handsetMode{remote: r, open: ui.NewSignal(false)}
		h.HandsetModeEnabled = true
		h.gate.muted = muted
		h.gate.micLive = !muted
		h.watching, h.available, h.proximityAvailable, h.raiseAvailable = true, true, true, true
		h.farSeen, h.loweredSeen, h.screenOff = true, true, true
		r.handset = h
	})
}

func TestHandsetToolbarAboveDesktop(t *testing.T) {
	for _, muted := range []bool{false, true} {
		view := handsetDesktopView(t, muted)
		h := view.remote.handset
		// Pure screen mode shows full desktop stage without home toolbar or handset hint banner.
		view.bounds("桌面画面")
		if _, ok := view.Find("进入桌面模式"); ok {
			t.Fatal("pure screen mode should not render home 看桌面 button")
		}
		if view.HasText(h.hint()) || view.HasText("通话保活") {
			t.Fatal("pure screen mode should not render handset home banner", view.Texts())
		}
		// Exiting pure screen restores pure trackpad home with aligned handset + 看桌面 toolbar & hint.
		view.remote.desktop.open = false
		view.remote.revision.Set(view.remote.revision.Peek() + 1)
		view.Frame()
		button, watch, pad := view.bounds(h.buttonLabel()), view.bounds("进入桌面模式"), view.bounds("触控板")
		if button.Y != watch.Y || button.Y+button.H > pad.Y || view.HasText("通话保活") {
			t.Fatal(button, watch, pad, view.Texts())
		}
		if !view.HasText(h.hint()) {
			t.Fatal("expected handset hint after returning to pure trackpad home", view.Texts())
		}
	}
}

func TestRaiseToSpeakSilentTimeout(t *testing.T) {
	f := newHandsetFixture()
	f.armRaiseOnly()

	// Starting already raised without a prior lowered posture must not arm.
	f.pose("raised")
	f.advance(500)
	if f.arming || f.automatic {
		t.Fatal("should require lowered posture first")
	}

	// Lower -> raise stable 220ms -> enter silent 1.8s arming window.
	f.pose("flat")
	f.pose("raised")
	f.advance(219)
	if f.arming {
		t.Fatal("armed too early")
	}
	f.advance(1)
	if !f.arming || f.automatic {
		t.Fatal("expected arming after 220ms raised")
	}
	if short, state := f.topStatus(); short != "等开口" || state != "arming" {
		t.Fatalf("unexpected arming status: %q %q", short, state)
	}
	f.check(t)

	// Short noise spike (<160ms) must not trigger recording.
	f.level(0.18)
	f.advance(100)
	f.level(0.18)
	f.advance(20)
	f.level(0.01)
	if f.automatic {
		t.Fatal("short noise spike should not trigger start")
	}

	// Remain silent until 2.2s arming window expires: silent exit, zero vibration.
	f.advance(2079)
	if !f.arming || f.automatic {
		t.Fatal("arming window should remain active before 2.2s")
	}
	f.advance(1)
	if f.arming || f.automatic {
		t.Fatal("arming window should expire silently after 2.2s")
	}
	f.check(t)

	// Continuing to hold raised must not re-arm in a loop.
	f.advance(1000)
	f.level(0.25)
	f.advance(300)
	f.level(0.25)
	if f.arming || f.automatic {
		t.Fatal("should not re-arm without lowering first")
	}
	f.check(t)
}

func TestRaiseToSpeakVoiceStartAndLowerStop(t *testing.T) {
	f := newHandsetFixture()
	f.armRaiseOnly()

	f.pose("flat")
	f.pose("raised")
	f.advance(220)
	if !f.arming {
		t.Fatal("expected arming")
	}

	// Sustained voice above VAD threshold for 160ms locks recording.
	f.level(0.12)
	f.advance(80)
	f.level(0.16)
	if f.automatic {
		t.Fatal("started before 160ms sustained speech")
	}
	f.advance(80)
	f.level(0.14)
	if !f.automatic || !f.raiseTriggered || f.arming {
		t.Fatal("expected raise-triggered recording to start")
	}
	f.check(t, "start")

	// Speak for 500ms, then lower phone to flat for 300ms -> stop.
	f.advance(500)
	f.level(0.15)
	f.pose("flat")
	f.advance(299)
	f.check(t, "start")
	f.advance(1)
	f.check(t, "start", "stop")
	if f.automatic || f.raiseTriggered {
		t.Fatal("recording should have ended")
	}

	// Short raise recording (<450ms total) cancels instead of stopping.
	f.pose("raised")
	f.advance(220)
	f.level(0.15)
	f.advance(160)
	f.level(0.15)
	f.check(t, "start", "stop", "start")
	f.advance(100)
	f.pose("flat")
	f.advance(300)
	f.check(t, "start", "stop", "start", "cancel")
}

func TestRaiseToSpeakSilenceAutoStop(t *testing.T) {
	f := newHandsetFixture()
	f.armRaiseOnly()

	f.pose("flat")
	f.pose("raised")
	f.advance(220)
	f.level(0.18)
	f.advance(160)
	f.level(0.18)
	f.check(t, "start")

	// Speaking continues; brief 900ms pause followed by more speech keeps recording.
	f.advance(400)
	f.level(0.01)
	f.advance(900)
	f.level(0.01)
	f.check(t, "start")
	f.level(0.14)
	f.advance(200)
	f.level(0.12)

	// Sustained 1.4s natural silence ends dictation automatically.
	f.level(0.01)
	f.advance(1399)
	f.check(t, "start")
	f.advance(1)
	f.check(t, "start", "stop")
	if f.automatic || f.arming {
		t.Fatal("should exit cleanly after silence stop")
	}
}

func TestRaiseToSpeakNaturalLowerWithoutFlat(t *testing.T) {
	f := newHandsetFixture()
	f.armRaiseOnly()

	// Resting low at 20° primes loweredSeen, then raising to 70° arms & starts on speech.
	f.posePitch("flat", 20, false, false)
	f.posePitch("raised", 70, false, false)
	f.advance(220)
	if !f.arming {
		t.Fatal("expected arming at 70°")
	}
	f.level(0.15)
	f.advance(160)
	f.level(0.15)
	f.check(t, "start")

	// Speak for 500ms, then gently lower to 48° (natural viewing angle, still "raised", NOT flat!).
	f.advance(500)
	f.level(0.14)
	f.posePitch("raised", 48, false, false)
	f.advance(299)
	f.check(t, "start")
	f.advance(1)
	f.check(t, "start", "stop")
	if f.automatic || f.raiseTriggered {
		t.Fatal("natural lowering from 70° to 48° should stop within 300ms")
	}

	// Anti-retrigger: continuing to hold at 48° must NOT immediately re-arm in a loop.
	f.advance(600)
	f.level(0.20)
	f.advance(300)
	f.level(0.20)
	if f.arming || f.automatic {
		t.Fatal("must not re-trigger while still holding at 48° after stop")
	}
	f.check(t, "start", "stop")

	// Lowering further to 35° (<= 42°) re-primes for the next intentional raise.
	f.posePitch("flat", 35, false, false)
	f.posePitch("raised", 68, false, false)
	f.advance(220)
	if !f.arming {
		t.Fatal("expected clean re-arm after lowering to 35° and raising again")
	}
}

func TestRaiseToSpeakJitterWithinEightDegreesDoesNotCutoff(t *testing.T) {
	f := newHandsetFixture()
	f.armRaiseOnly()

	f.posePitch("flat", 18, false, false)
	f.posePitch("raised", 70, false, false)
	f.advance(220)
	f.level(0.16)
	f.advance(160)
	f.level(0.16)
	f.check(t, "start")

	// Natural ±8° hand movement (up to 78°, down to 62°) while speaking must never cut off.
	for _, pitch := range []float64{74, 78, 72, 65, 62, 68, 75, 63, 70} {
		f.posePitch("raised", pitch, false, false)
		f.level(0.12)
		f.advance(200)
	}
	if !f.automatic || !f.raiseTriggered {
		t.Fatal("±8° speaking jitter must not cut off recording")
	}
	f.check(t, "start")
}

func TestRaiseToSpeakObliqueLiftAndLowerStop(t *testing.T) {
	f := newHandsetFixture()
	f.armRaiseOnly()

	// Phone rests on desk at 15°, then user lifts obliquely to 42° (+27° >= 16°, >= 36°) like WeChat voice.
	f.posePitch("flat", 15, false, false)
	f.advance(100)
	f.posePitch("flat", 26, false, false)
	f.advance(80)
	f.posePitch("flat", 35, false, false)
	f.advance(80)
	f.posePitch("upright", 42, false, false)
	f.advance(219)
	if f.arming {
		t.Fatal("armed before 220ms hold")
	}
	f.advance(1)
	if !f.arming {
		t.Fatal("oblique 15° -> 42° lift should arm")
	}

	// Speaking starts recording; small jitter around 42° keeps recording alive.
	f.level(0.15)
	f.advance(160)
	f.level(0.15)
	f.check(t, "start")
	f.advance(300)
	f.posePitch("upright", 38, false, false)
	f.level(0.12)
	f.advance(300)
	if !f.automatic {
		t.Fatal("slight jitter during oblique 42° hold should not cut off")
	}

	// Lowering back to 22° (42 - 22 = 20° >= 18°) stops cleanly in 300ms.
	f.posePitch("flat", 22, false, false)
	f.advance(299)
	f.check(t, "start")
	f.advance(1)
	f.check(t, "start", "stop")

	// Staying at 22° must not re-trigger; lifting again to 42° starts a fresh round.
	f.advance(500)
	if f.arming || f.automatic {
		t.Fatal("must not re-trigger at 22°")
	}
	f.posePitch("upright", 42, false, false)
	f.advance(220)
	if !f.arming {
		t.Fatal("second oblique lift 22° -> 42° should arm")
	}
}

func TestRaiseToSpeakLowerStopNotInterruptedByFrictionNoise(t *testing.T) {
	f := newHandsetFixture()
	f.armRaiseOnly()

	f.posePitch("flat", 15, false, false)
	f.posePitch("raised", 68, false, false)
	f.advance(220)
	f.level(0.16)
	f.advance(160)
	f.level(0.16)
	f.check(t, "start")
	f.advance(500)

	// Begin natural lowering (68° -> 46°) accompanied by loud sleeve/hand rustle.
	f.posePitch("raised", 46, false, false)
	for range 5 {
		f.advance(50)
		f.level(0.28) // loud rustling noise while lowering
	}
	f.check(t, "start")
	f.advance(49)
	f.level(0.25)
	f.check(t, "start")
	f.advance(1)
	f.check(t, "start", "stop")
}

func TestRaiseToSpeakSidewaysAndUprightExitStop(t *testing.T) {
	f := newHandsetFixture()
	f.armRaiseOnly()

	// Sideways rotation exits recording cleanly within 450ms even with noise.
	f.posePitch("flat", 20, false, false)
	f.posePitch("raised", 52, false, false)
	f.advance(220)
	f.level(0.15)
	f.advance(160)
	f.level(0.15)
	f.check(t, "start")
	f.advance(500)

	f.posePitch("upright", 41, false, true)
	f.advance(200)
	f.level(0.12)
	f.advance(249)
	f.check(t, "start")
	f.advance(1)
	f.check(t, "start", "stop")

	// Legacy posture-only exit from "raised" to "upright" also finishes in 450ms instead of hanging.
	f2 := newHandsetFixture()
	f2.armRaiseOnly()
	f2.pose("flat")
	f2.pose("raised")
	f2.advance(220)
	f2.level(0.15)
	f2.advance(160)
	f2.level(0.15)
	f2.check(t, "start")
	f2.advance(500)
	f2.pose("upright")
	f2.advance(449)
	f2.check(t, "start")
	f2.advance(1)
	f2.check(t, "start", "stop")
}

func TestRaiseToSpeakBlockedPostures(t *testing.T) {
	for _, blocked := range []string{"faceDown", "upsideDown"} {
		t.Run(blocked, func(t *testing.T) {
			f := newHandsetFixture()
			f.armRaiseOnly()
			f.pose(blocked)
			f.advance(500)
			f.level(0.30)
			f.advance(200)
			f.level(0.30)
			if f.arming || f.automatic {
				t.Fatalf("posture %q must never trigger", blocked)
			}
			f.check(t)
		})
	}
}

func TestRaiseToSpeakManualTakeoverAndForegroundReady(t *testing.T) {
	// Foreground connection must NOT block on keepAliveReady / KeepAlive pref.
	r := newApp(silentHaptics{}, nil)
	r.connected = true
	r.peer = &client{}
	r.prefs.KeepAlive = false
	r.micLive = true
	r.micAuthorized = true
	r.micCancel = func() {}
	r.window = nil // simulate headless without native window
	h := &handsetMode{remote: r, ready: false, open: ui.NewSignal(false)}
	h.monitor = func(int, bool) {}
	h.vibrate = func(string) {}
	h.after = func(time.Duration, func()) func() { return func() {} }
	h.refresh = r.refresh
	h.HandsetModeEnabled = true
	h.saved = h.handsetPreferences
	r.handset = h
	h.sync()
	if !h.watching || !h.gate.ready {
		t.Fatalf("foreground raise-to-speak should not block on keepAliveReady: watching=%v ready=%v", h.watching, h.gate.ready)
	}
	prox, raise := false, true
	h.sample("proximityAvailable", handsetEvent{Epoch: h.epoch, Available: true, ProximityAvailable: &prox, RaiseAvailable: &raise})
	h.gate.micLive = true
	if short, state := h.topStatus(); short != "待命" || state != "ready" {
		t.Fatalf("expected accelerometer-only foreground status 待命, got %q (%q)", short, state)
	}

	// Entering arming, then tapping manual voice button cancels arming cleanly.
	f := newHandsetFixture()
	f.armRaiseOnly()
	f.pose("flat")
	f.pose("raised")
	f.advance(220)
	if !f.arming {
		t.Fatal("expected arming")
	}
	manual := f.gate
	manual.manual = true
	f.update(manual)
	if f.arming || f.watching || f.automatic {
		t.Fatal("manual voice button must cancel raise arming cleanly")
	}
	f.check(t)

	// Backgrounding without keepAlive must stop sensors to protect battery.
	r.backgrounded = true
	h.sync()
	if h.watching || h.gate.ready {
		t.Fatal("background without keepAlive must stop sensor watching")
	}
}

func TestHandsetSheetMountsWhenAssignedAfterViewInit(t *testing.T) {
	// Regression test for iOS startup race: even if remote.view() mounts before
	// remote.handset is initialized, mounting the sheet reactively ensures the
	// first tap on the handset button opens the guide sheet and enables mode.
	r := newApp(silentHaptics{}, nil)
	r.connected = true
	r.peer = &client{}
	view := ui.NewTester(r.view, 390, 844)
	view.Frame()

	h := &handsetMode{remote: r, open: ui.NewSignal(false)}
	h.monitor = func(int, bool) {}
	h.vibrate = func(string) {}
	h.after = func(time.Duration, func()) func() { return func() {} }
	h.refresh = r.refresh
	h.now = func() time.Time { return r.now() }
	r.handset = h
	r.refresh()
	view.Frame()

	if err := view.Click("抬手即说"); err != nil {
		t.Fatalf("handset button should be clickable: %v (texts=%v)", err, view.Texts())
	}
	for range 35 {
		view.Advance(16 * time.Millisecond)
	}
	if !h.open.Peek() || !slices.Contains(view.Texts(), "开启抬手即说") {
		t.Fatalf("expected guide sheet opened on tap, open=%v texts=%v", h.open.Peek(), view.Texts())
	}
	if err := view.Click("开启抬手即说"); err != nil {
		t.Fatalf("expected enable button clickable in sheet: %v", err)
	}
	for range 35 {
		view.Advance(16 * time.Millisecond)
	}
	if !h.HandsetModeEnabled || !h.GuideAccepted || h.open.Peek() {
		t.Fatalf("expected handset enabled after guide accept: enabled=%v accepted=%v open=%v",
			h.HandsetModeEnabled, h.GuideAccepted, h.open.Peek())
	}
}

func TestHandsetButtonUnreadyFeedbackAndFullPCMLevel(t *testing.T) {
	// Unready states (reconnecting, no control, muted) must still show actionable hints.
	f := newHandsetFixture()
	f.HandsetModeEnabled = true
	f.update(handsetGate{connected: false, control: true, ready: true})
	if got := f.hint(); got != "抬手即说 · 等待连接电脑" {
		t.Fatalf("disconnected hint = %q", got)
	}
	f.update(handsetGate{connected: true, control: false, ready: true})
	if got := f.hint(); got != "抬手即说 · 当前未持有控制权" {
		t.Fatalf("no-control hint = %q", got)
	}
	f.update(handsetGate{connected: true, control: true, muted: true, ready: true})
	if got := f.hint(); got != "抬手即说 · 已静音" {
		t.Fatalf("muted hint = %q", got)
	}

	// Speech occurring after the first 64 samples (e.g. inside a 100ms iOS 16kHz buffer)
	// must be detected by samplePCMLevel instead of truncated at sample 64.
	buf := make([]byte, 1600*2)
	for i := 400; i < 1200; i++ {
		s := int16(9000)
		if i%2 == 1 {
			s = -9000
		}
		buf[i*2] = byte(s)
		buf[i*2+1] = byte(s >> 8)
	}
	if lvl := samplePCMLevel(buf); lvl < raiseVoiceThreshold {
		t.Fatalf("expected full-buffer speech energy >= %v, got %v", raiseVoiceThreshold, lvl)
	}
}

func TestExportRaiseToSpeakGuideScreenshots(t *testing.T) {
	dir := os.Getenv("RAISE_TO_SPEAK_SCREENSHOTS")
	if dir == "" {
		t.Skip("set RAISE_TO_SPEAK_SCREENSHOTS to export screenshots")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	saveTester := func(tester *ui.Tester, name string) {
		t.Helper()
		f, err := os.Create(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := png.Encode(f, tester.Image()); err != nil {
			t.Fatal(err)
		}
	}

	for _, tc := range []struct {
		name string
		dark bool
	}{
		{"guide-dark.png", true},
		{"guide-light.png", false},
	} {
		tester := ui.NewTester(func() {
			ui.Current().SetTheme(slateUITheme(tc.dark))
			handsetGuide("", func() {}, func() {}, func() {})
		}, 390, 440)
		tester.Frame()
		saveTester(tester, tc.name)
	}

	for _, tc := range []struct {
		name string
		dark bool
	}{
		{"topbar-dark.png", true},
		{"topbar-light.png", false},
	} {
		view := render(t, func(r *app) {
			if tc.dark {
				r.prefs.Theme = "dark"
			} else {
				r.prefs.Theme = "light"
			}
			r.info.HostName = "MacBook Pro"
			r.desktop.state.Available = true
			h := &handsetMode{remote: r, open: ui.NewSignal(false)}
			h.HandsetModeEnabled = true
			h.watching, h.available, h.raiseAvailable, h.loweredSeen = true, true, true, true
			h.gate.micLive = true
			r.handset = h
		})
		view.Frame()
		saveTester(view.Tester, tc.name)
	}
}
