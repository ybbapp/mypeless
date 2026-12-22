package phonemic

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pion/webrtc/v4"
	"github.com/ybbapp/mypeless/internal/domain"
)

type fakeSwitcherRemote struct {
	fakeRemote
	mu           sync.Mutex
	available    bool
	active       bool
	autoCancelFn func(reason string)
	switchCalls  chan string
	cancelCount  atomic.Int32
}

func newFakeSwitcherRemote() *fakeSwitcherRemote {
	return &fakeSwitcherRemote{
		fakeRemote:  fakeRemote{calls: make(chan string, 64), resume: make(chan struct{})},
		available:   true,
		switchCalls: make(chan string, 64),
	}
}

func (f *fakeSwitcherRemote) AppSwitcherAvailable(context.Context) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.available
}

func (f *fakeSwitcherRemote) SetAppSwitchAutoCancel(_ context.Context, fn func(reason string)) {
	f.mu.Lock()
	f.autoCancelFn = fn
	f.mu.Unlock()
}

func (f *fakeSwitcherRemote) AppSwitchBegin(context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.available {
		return domain.ErrPermissionRequired
	}
	if f.active {
		return domain.ErrBusy
	}
	f.active = true
	f.switchCalls <- "begin"
	return nil
}

func (f *fakeSwitcherRemote) AppSwitchStep(_ context.Context, delta int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.active {
		return domain.ErrNotFound
	}
	f.switchCalls <- fmt.Sprintf("step:%d", delta)
	return nil
}

func (f *fakeSwitcherRemote) AppSwitchKeepalive(context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.active {
		return domain.ErrNotFound
	}
	f.switchCalls <- "keepalive"
	return nil
}

func (f *fakeSwitcherRemote) AppSwitchCommit(context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.active {
		return domain.ErrNotFound
	}
	f.active = false
	f.switchCalls <- "commit"
	return nil
}

func (f *fakeSwitcherRemote) AppSwitchCancel(context.Context) error {
	f.mu.Lock()
	was := f.active
	f.active = false
	f.mu.Unlock()
	if was {
		f.cancelCount.Add(1)
		f.switchCalls <- "cancel"
	}
	return nil
}

func (f *fakeSwitcherRemote) triggerWatchdogTimeout(reason string) {
	f.mu.Lock()
	f.active = false
	fn := f.autoCancelFn
	f.mu.Unlock()
	if fn != nil {
		fn(reason)
	}
}

func TestParseControlAppSwitchValidation(t *testing.T) {
	valid := []string{
		`{"type":"app-switch","id":1,"seq":1,"action":"begin"}`,
		`{"type":"app-switch","id":1,"seq":0,"action":"begin","delta":0}`,
		`{"type":"app-switch","id":2,"seq":2,"action":"step","delta":3}`,
		`{"type":"app-switch","id":2,"seq":3,"action":"step","delta":-16}`,
		`{"type":"app-switch","id":2,"seq":4,"action":"keepalive"}`,
		`{"type":"app-switch","id":2,"seq":5,"action":"commit"}`,
		`{"type":"app-switch","id":2,"seq":5,"action":"cancel"}`,
	}
	for _, raw := range valid {
		if _, ok := parseControl([]byte(raw)); !ok {
			t.Errorf("rejected valid message: %s", raw)
		}
	}
	invalid := []string{
		`{"type":"app-switch","id":0,"seq":1,"action":"begin"}`,
		`{"type":"app-switch","id":-1,"seq":1,"action":"begin"}`,
		`{"type":"app-switch","id":"1","seq":1,"action":"begin"}`,
		`{"type":"app-switch","id":1,"action":"begin"}`,
		`{"type":"app-switch","id":1,"seq":-1,"action":"begin"}`,
		`{"type":"app-switch","id":1,"seq":2,"action":"step"}`,
		`{"type":"app-switch","id":1,"seq":2,"action":"step","delta":0}`,
		`{"type":"app-switch","id":1,"seq":2,"action":"step","delta":17}`,
		`{"type":"app-switch","id":1,"seq":2,"action":"step","delta":-17}`,
		`{"type":"app-switch","id":1,"seq":2,"action":"step","delta":1.5}`,
		`{"type":"app-switch","id":1,"seq":1,"action":"begin","delta":1}`,
		`{"type":"app-switch","id":1,"seq":1,"action":"commit","delta":1}`,
		`{"type":"app-switch","id":1,"seq":1,"action":"unknown"}`,
		`{"type":"app-switch","id":1,"seq":1,"action":"begin","extra":true}`,
	}
	for _, raw := range invalid {
		if _, ok := parseControl([]byte(raw)); ok {
			t.Errorf("accepted invalid message: %s", raw)
		}
	}
}

func TestAppSwitchProtocolLoopbackAndSafety(t *testing.T) {
	loop := newLoopback(t)
	service := loop.svc
	desk := newFakeSwitcherRemote()
	defer close(desk.resume)
	service.SetRemote(desk, nil)
	service.SetRemoteState(true, true)

	type stateMsg struct {
		Type          string `json:"type"`
		ID            uint32 `json:"id"`
		State         string `json:"state"`
		Reason        string `json:"reason"`
		Enabled       bool   `json:"enabled"`
		Accessibility bool   `json:"accessibility"`
		AppSwitcher   bool   `json:"appSwitcher"`
		Code          string `json:"code"`
	}
	remoteStates := make(chan stateMsg, 32)
	switchStates := make(chan stateMsg, 32)

	phone := newSender(t)
	input, err := phone.pc.CreateDataChannel("input", nil)
	if err != nil {
		t.Fatal(err)
	}
	phone.control.OnMessage(func(data webrtc.DataChannelMessage) {
		var msg stateMsg
		if json.Unmarshal(data.Data, &msg) != nil {
			return
		}
		switch msg.Type {
		case "remote-state":
			remoteStates <- msg
		case "app-switch-state":
			switchStates <- msg
		}
	})
	loop.send(t, signalMessage{Type: "ready"})
	loop.negotiate(t, phone)
	waitState(t, loop.ctx, service, func(state domain.PhoneMicState) bool {
		return state.Control && state.InputChannel && state.RemoteEnabled
	})

	rs := receive(t, loop.ctx, remoteStates)
	if !rs.Enabled || !rs.Accessibility || !rs.AppSwitcher {
		t.Fatalf("expected appSwitcher=true in remote-state, got %+v", rs)
	}

	sendCtrl := func(raw string) {
		t.Helper()
		if err := phone.control.SendText(raw); err != nil {
			t.Fatal(err)
		}
	}
	expectSwitchCall := func(want string) {
		t.Helper()
		if got := receive(t, loop.ctx, desk.switchCalls); got != want {
			t.Fatalf("switch call = %q, want %q", got, want)
		}
	}
	expectSwitchState := func(id uint32, state, reason string) {
		t.Helper()
		got := receive(t, loop.ctx, switchStates)
		if got.ID != id || got.State != state || (reason != "" && got.Reason != reason) {
			t.Fatalf("switch state = %+v, want id=%d state=%q reason=%q", got, id, state, reason)
		}
	}

	// 1. Happy path: begin -> step(+2) -> step(-1) -> keepalive -> commit.
	sendCtrl(`{"type":"app-switch","id":1,"seq":1,"action":"begin"}`)
	expectSwitchCall("begin")
	expectSwitchState(1, "started", "")

	// Conflicting input/key/text/mouse during hold must be shielded!
	if err := input.SendText(`{"t":"m","dx":10,"dy":10}`); err != nil {
		t.Fatal(err)
	}
	sendCtrl(`{"type":"key","key":"a"}`)
	sendCtrl(`{"type":"text","text":"blocked"}`)
	sendCtrl(`{"type":"mouse-click","button":"left","count":1}`)
	if _, err := service.checkRemoteInject(); err != domain.ErrBusy {
		t.Fatalf("expected checkRemoteInject ErrBusy during app switch, got %v", err)
	}

	// Duplicate begin while active must be rejected without hurting gesture 1.
	sendCtrl(`{"type":"app-switch","id":2,"seq":1,"action":"begin"}`)
	expectSwitchState(2, "error", "busy")

	sendCtrl(`{"type":"app-switch","id":1,"seq":2,"action":"step","delta":2}`)
	expectSwitchCall("step:2")
	sendCtrl(`{"type":"app-switch","id":1,"seq":3,"action":"step","delta":-1}`)
	expectSwitchCall("step:-1")
	sendCtrl(`{"type":"app-switch","id":1,"seq":4,"action":"keepalive"}`)
	expectSwitchCall("keepalive")
	sendCtrl(`{"type":"app-switch","id":1,"seq":5,"action":"commit"}`)
	expectSwitchCall("commit")
	expectSwitchState(1, "ended", "committed")

	// Verify none of the shielded remote inputs ran (only the ReleaseMouseButtons before begin).
	var nonRelease []string
	for {
		select {
		case c := <-desk.calls:
			if c != "release" {
				nonRelease = append(nonRelease, c)
			}
		default:
			goto checkedShield
		}
	}
checkedShield:
	if len(nonRelease) != 0 {
		t.Fatalf("conflicting remote inputs leaked during hold: %v", nonRelease)
	}

	// 2. Stale ID replay rejected.
	sendCtrl(`{"type":"app-switch","id":1,"seq":1,"action":"begin"}`)
	expectSwitchState(1, "error", "stale")

	// 3. Sequence gap cancels immediately.
	sendCtrl(`{"type":"app-switch","id":2,"seq":1,"action":"begin"}`)
	expectSwitchCall("begin")
	expectSwitchState(2, "started", "")
	sendCtrl(`{"type":"app-switch","id":2,"seq":4,"action":"step","delta":1}`)
	expectSwitchCall("cancel")
	expectSwitchState(2, "ended", "sequence_gap")

	// Duplicate cancel on already-ended gesture is idempotent (no second backend cancel).
	beforeCancels := desk.cancelCount.Load()
	sendCtrl(`{"type":"app-switch","id":2,"seq":5,"action":"cancel"}`)
	expectSwitchState(2, "ended", "already_ended")
	if desk.cancelCount.Load() != beforeCancels {
		t.Fatal("duplicate cancel invoked backend cancel again")
	}

	// 4. Rate limit exemption: commit/cancel succeed even when controlRate is exhausted.
	sendCtrl(`{"type":"app-switch","id":3,"seq":1,"action":"begin"}`)
	expectSwitchCall("begin")
	expectSwitchState(3, "started", "")

	service.mu.Lock()
	room := service.room
	sender := room.controller
	hostDC := sender.control
	sender.controlRate = inputLimit{start: time.Now(), count: 60}
	service.mu.Unlock()

	// Normal step is rate-limited, cancel is exempt!
	service.receiveControl(room, sender, hostDC, []byte(`{"type":"app-switch","id":3,"seq":2,"action":"step","delta":1}`))
	service.receiveControl(room, sender, hostDC, []byte(`{"type":"app-switch","id":3,"seq":2,"action":"cancel"}`))
	expectSwitchCall("cancel")
	expectSwitchState(3, "ended", "cancelled")

	service.mu.Lock()
	sender.controlRate = inputLimit{}
	service.mu.Unlock()

	// 5. Backend watchdog timeout notifies client cleanly.
	sendCtrl(`{"type":"app-switch","id":4,"seq":1,"action":"begin"}`)
	expectSwitchCall("begin")
	expectSwitchState(4, "started", "")
	desk.triggerWatchdogTimeout("timeout")
	expectSwitchState(4, "ended", "timeout")

	// 6. Accessibility revocation cancels held switcher and advertises appSwitcher=false.
	sendCtrl(`{"type":"app-switch","id":5,"seq":1,"action":"begin"}`)
	expectSwitchCall("begin")
	expectSwitchState(5, "started", "")
	service.SetRemoteState(true, false)
	expectSwitchCall("cancel")
	expectSwitchState(5, "ended", "permission_required")
	rs = receive(t, loop.ctx, remoteStates)
	if rs.AppSwitcher {
		t.Fatalf("expected appSwitcher=false after accessibility revoked, got %+v", rs)
	}

	// Re-enable and test disable remote.
	service.SetRemoteState(true, true)
	rs = receive(t, loop.ctx, remoteStates)
	if !rs.AppSwitcher {
		t.Fatalf("expected appSwitcher=true after re-enabling, got %+v", rs)
	}
	sendCtrl(`{"type":"app-switch","id":6,"seq":1,"action":"begin"}`)
	expectSwitchCall("begin")
	expectSwitchState(6, "started", "")
	service.SetRemoteState(false, true)
	expectSwitchCall("cancel")
	expectSwitchState(6, "ended", "disabled")
	rs = receive(t, loop.ctx, remoteStates)
	if rs.AppSwitcher || rs.Enabled {
		t.Fatalf("expected disabled remote-state, got %+v", rs)
	}

	// Re-enable and test Service.Close cancels immediately.
	service.SetRemoteState(true, true)
	receive(t, loop.ctx, remoteStates)
	sendCtrl(`{"type":"app-switch","id":7,"seq":1,"action":"begin"}`)
	expectSwitchCall("begin")
	expectSwitchState(7, "started", "")
	service.Close()
	expectSwitchCall("cancel")
}

func TestAppSwitchHandoverDisconnectAndStaleEpoch(t *testing.T) {
	loop := newLoopback(t)
	service := loop.svc
	desk := newFakeSwitcherRemote()
	defer close(desk.resume)
	service.SetRemote(desk, nil)
	service.SetRemoteState(true, true)

	first := loop.joinPhone(t, "one", "a")
	first.wait(t, 1, "a", "")
	second := loop.joinPhone(t, "two", "b")
	first.wait(t, 2, "a", "")
	second.wait(t, 2, "a", "")

	// First controller begins app-switch.
	first.send(t, `{"type":"app-switch","id":1,"seq":1,"action":"begin"}`)
	if got := receive(t, loop.ctx, desk.switchCalls); got != "begin" {
		t.Fatalf("got %q, want begin", got)
	}

	// Capture first controller's epoch before handover so we can verify stale epoch rejection.
	service.mu.Lock()
	room := service.room
	oldPeer := room.controller
	oldEpoch := oldPeer.controlEpoch
	service.mu.Unlock()

	// Handover via yield-control must immediately cancel held Cmd!
	first.send(t, `{"type":"yield-control"}`)
	if got := receive(t, loop.ctx, desk.switchCalls); got != "cancel" {
		t.Fatalf("handover did not cancel held app switch: got %q", got)
	}
	second.wait(t, 2, "b", "")

	// Stale epoch command directly injected to coordinator must be rejected.
	service.mu.Lock()
	newPeer := room.controller
	newDC := newPeer.control
	newEpoch := newPeer.controlEpoch
	service.mu.Unlock()
	if newEpoch <= oldEpoch {
		t.Fatalf("expected controlEpoch to advance: old=%d new=%d", oldEpoch, newEpoch)
	}
	service.dispatchRemote(room, newPeer, newDC, remoteCommand{
		Type:         "app-switch",
		Action:       "begin",
		SwitchID:     1,
		SwitchSeq:    1,
		ControlEpoch: oldEpoch,
	})
	if service.remote.appSwitch.isActive() {
		t.Fatal("stale control epoch was accepted")
	}

	// Second controller starts a gesture, then receives a control reset -> immediate cancel.
	second.send(t, `{"type":"app-switch","id":1,"seq":1,"action":"begin"}`)
	if got := receive(t, loop.ctx, desk.switchCalls); got != "begin" {
		t.Fatalf("got %q, want begin", got)
	}
	loop.send(t, signalMessage{ClientID: "two", Type: "control", Action: "reset"})
	if got := receive(t, loop.ctx, desk.switchCalls); got != "cancel" {
		t.Fatalf("reset did not cancel held app switch: got %q", got)
	}

	// Non-switcher backend advertises appSwitcher=false.
	plain := &fakeRemote{calls: make(chan string, 16)}
	service.SetRemote(plain, nil)
	if service.remote.appSwitch.available(true, true) {
		t.Fatal("non-switcher desktop reported appSwitcher=true")
	}
}

func TestAppSwitchPeerDisconnectedCancelsImmediately(t *testing.T) {
	desk := newFakeSwitcherRemote()
	svc := NewService()
	svc.SetRemote(desk, nil)
	svc.SetRemoteState(true, true)

	p := &peer{clientID: "p1", deviceID: "d1", connected: true, controlOpen: true, controlEpoch: 1}
	svc.remote.controlEpoch.Store(1)
	svc.remote.appSwitch.handle(context.Background(), p, nil, 1, true, true, remoteCommand{
		Type:         "app-switch",
		Action:       "begin",
		SwitchID:     1,
		SwitchSeq:    1,
		ControlEpoch: 1,
	}, nil)
	if !svc.remote.appSwitch.isActive() {
		t.Fatal("expected active session")
	}
	if got := <-desk.switchCalls; got != "begin" {
		t.Fatalf("got %q, want begin", got)
	}

	// Simulate updateMediaStateLocked path when ICE transitions to Disconnected while holding s.mu.
	svc.mu.Lock()
	svc.remote.appSwitch.cancelForPeer(p, "disconnected", true)
	svc.mu.Unlock()

	if svc.remote.appSwitch.isActive() {
		t.Fatal("expected inactive after Disconnected cancel")
	}
	if got := <-desk.switchCalls; got != "cancel" {
		t.Fatalf("got %q, want cancel", got)
	}
	// Verify calling again is idempotent.
	svc.remote.appSwitch.cancelForPeer(p, "disconnected", false)
	if !slices.Equal([]int32{desk.cancelCount.Load()}, []int32{1}) {
		t.Fatalf("expected exactly 1 backend cancel, got %d", desk.cancelCount.Load())
	}
}

func TestAppSwitchRapidInterleavedKeepaliveAndSteps(t *testing.T) {
	desk := newFakeSwitcherRemote()
	svc := NewService()
	svc.SetRemote(desk, nil)
	svc.SetRemoteState(true, true)

	p := &peer{clientID: "p1", deviceID: "d1", connected: true, controlOpen: true, controlEpoch: 1}
	svc.remote.controlEpoch.Store(1)

	seq := uint32(1)
	send := func(action string, delta int) bool {
		committed := svc.remote.appSwitch.handle(context.Background(), p, nil, 1, true, true, remoteCommand{
			Type:         "app-switch",
			Action:       action,
			SwitchID:     1,
			SwitchSeq:    seq,
			SwitchDelta:  delta,
			ControlEpoch: 1,
		}, nil)
		seq++
		return committed
	}

	send("begin", 0)
	var want []string
	want = append(want, "begin")
	deltas := []int{1, 1, -1, 2, -2, 1}
	for _, d := range deltas {
		send("keepalive", 0)
		want = append(want, "keepalive")
		send("step", d)
		want = append(want, fmt.Sprintf("step:%d", d))
	}
	if !send("commit", 0) {
		t.Fatal("expected commit to succeed after interleaved keepalives and steps")
	}
	want = append(want, "commit")

	var got []string
	for range want {
		got = append(got, <-desk.switchCalls)
	}
	if !slices.Equal(got, want) {
		t.Fatalf("calls = %v, want %v", got, want)
	}
}

func TestAppSwitchCancelFollowedByConsecutiveBegins(t *testing.T) {
	loop := newLoopback(t)
	service := loop.svc
	desk := newFakeSwitcherRemote()
	defer close(desk.resume)
	service.SetRemote(desk, nil)
	service.SetRemoteState(true, true)

	type stateMsg struct {
		Type   string `json:"type"`
		ID     uint32 `json:"id"`
		State  string `json:"state"`
		Reason string `json:"reason"`
	}
	remoteStates := make(chan stateMsg, 32)
	switchStates := make(chan stateMsg, 64)

	phone := newSender(t)
	if _, err := phone.pc.CreateDataChannel("input", nil); err != nil {
		t.Fatal(err)
	}
	phone.control.OnMessage(func(data webrtc.DataChannelMessage) {
		var msg stateMsg
		if json.Unmarshal(data.Data, &msg) != nil {
			return
		}
		switch msg.Type {
		case "remote-state":
			remoteStates <- msg
		case "app-switch-state":
			switchStates <- msg
		}
	})
	loop.send(t, signalMessage{Type: "ready"})
	loop.negotiate(t, phone)
	waitState(t, loop.ctx, service, func(state domain.PhoneMicState) bool {
		return state.Control && state.InputChannel && state.RemoteEnabled
	})
	receive(t, loop.ctx, remoteStates)

	sendCtrl := func(raw string) {
		t.Helper()
		if err := phone.control.SendText(raw); err != nil {
			t.Fatal(err)
		}
	}
	expectCall := func(want string) {
		t.Helper()
		if got := receive(t, loop.ctx, desk.switchCalls); got != want {
			t.Fatalf("switch call = %q, want %q", got, want)
		}
	}
	expectState := func(id uint32, state, reason string) {
		t.Helper()
		got := receive(t, loop.ctx, switchStates)
		if got.ID != id || got.State != state || got.Reason != reason {
			t.Fatalf("switch state = %+v, want id=%d state=%q reason=%q", got, id, state, reason)
		}
	}

	// Gesture 2: begin then cancel (reproducing elm sticky-cmd trigger).
	sendCtrl(`{"type":"app-switch","id":2,"seq":1,"action":"begin"}`)
	expectCall("begin")
	expectState(2, "started", "")
	sendCtrl(`{"type":"app-switch","id":2,"seq":2,"action":"cancel"}`)
	expectCall("cancel")
	expectState(2, "ended", "cancelled")

	// Consecutive gestures 3..9 immediately after Cancel must all succeed cleanly.
	for id := uint32(3); id <= 9; id++ {
		sendCtrl(fmt.Sprintf(`{"type":"app-switch","id":%d,"seq":1,"action":"begin"}`, id))
		expectCall("begin")
		expectState(id, "started", "")
		if id%2 == 1 {
			sendCtrl(fmt.Sprintf(`{"type":"app-switch","id":%d,"seq":2,"action":"cancel"}`, id))
			expectCall("cancel")
			expectState(id, "ended", "cancelled")
		} else {
			sendCtrl(fmt.Sprintf(`{"type":"app-switch","id":%d,"seq":2,"action":"step","delta":1}`, id))
			expectCall("step:1")
			sendCtrl(fmt.Sprintf(`{"type":"app-switch","id":%d,"seq":3,"action":"commit"}`, id))
			expectCall("commit")
			expectState(id, "ended", "committed")
		}
	}
}
