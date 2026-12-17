package mobileapp

import (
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
	if f.fire != nil && !end.Before(f.deadline) {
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

func (f *handsetFixture) arm() {
	f.HandsetModeEnabled = true
	f.update(f.gate)
	f.sample("proximityAvailable", handsetEvent{Epoch: f.monitored, Available: true, ScreenOff: true})
	f.pose("upright")
	f.proximity(false)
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
	if f.hint() != "这台手机无法感应贴耳，请用按钮听写" {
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
	view := ui.NewTester(func() { handsetGuide("", click("开启话筒模式"), click("暂不开启"), click("试一下")) }, 390, 410)
	view.Frame()
	for _, label := range []string{"贴近 · 开始", "拿开 · 上屏"} {
		if !slices.Contains(view.Texts(), label) {
			t.Fatal(view.Texts())
		}
	}
	want := []string{"试一下", "开启话筒模式", "暂不开启"}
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
	if _, ok := view.Find("看桌面"); !ok {
		t.Fatal(view.Texts())
	}
	for _, label := range []string{"话筒模式", "试一下", "结束演练", "暂不开启"} {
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
		h.watching, h.available, h.farSeen, h.screenOff = true, true, true, true
		r.handset = h
	})
}

func TestHandsetToolbarAboveDesktop(t *testing.T) {
	for _, muted := range []bool{false, true} {
		view := handsetDesktopView(t, muted)
		h := view.remote.handset
		button, watch, video := view.bounds(h.buttonLabel()), view.bounds("看桌面"), view.bounds("桌面画面")
		if button.Y != watch.Y || button.Y+button.H > video.Y || view.HasText("通话保活") {
			t.Fatal(button, watch, video, view.Texts())
		}
		countHint := func() int {
			count := 0
			for _, text := range view.Texts() {
				if text == h.hint() {
					count++
				}
			}
			return count
		}
		// When muted the toolbar itself also says “话筒模式 · 已静音”.
		live := countHint()
		view.remote.desktop.open = false
		view.remote.revision.Set(view.remote.revision.Peek() + 1)
		view.Frame()
		if countHint() != live+1 {
			t.Fatal("expected exactly one additional hint after closing video", live, view.Texts())
		}
	}
}
