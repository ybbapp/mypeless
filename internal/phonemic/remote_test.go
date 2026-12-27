package phonemic

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pion/webrtc/v4"
	"github.com/ybbapp/mypeless/internal/domain"
)

func TestScreenZoomControl(t *testing.T) {
	for _, test := range []struct {
		fields string
		zoom   float64
		follow bool
	}{
		{`"action":"start"`, 1, false},
		{`"action":"start","zoom":2.2`, 2.2, true},
		{`"action":"start","zoom":3,"follow":false`, 3, false},
		{`"action":"zoom","zoom":4`, 4, true},
		{`"action":"zoom","zoom":1`, 1, false},
	} {
		msg, ok := parseControl([]byte(`{"type":"screen",` + test.fields + `}`))
		if !ok || msg.Zoom != test.zoom || msg.Follow != test.follow {
			t.Fatalf("%s: %+v, ok=%v", test.fields, msg, ok)
		}
	}
	for _, value := range []string{"0.99", "4.01", "NaN", "Inf", "1e999", "null", `"2"`} {
		for _, action := range []string{"start", "zoom"} {
			data := fmt.Sprintf(`{"type":"screen","action":%q,"zoom":%s}`, action, value)
			if _, ok := parseControl([]byte(data)); ok {
				t.Fatal(data)
			}
		}
	}
	for _, fields := range []string{`"action":"zoom"`, `"action":"zoom","zoom":2,"follow":1`, `"action":"start","follow":null`, `"action":"stop","zoom":1`} {
		if _, ok := parseControl([]byte(`{"type":"screen",` + fields + `}`)); ok {
			t.Fatal(fields)
		}
	}
}

type fakeRemote struct {
	calls   chan string
	pending atomic.Bool
	active  atomic.Bool
	resume  chan struct{}
}

func (desk *fakeRemote) MoveMouse(_ context.Context, dx, dy float64) error {
	desk.calls <- fmt.Sprint("move ", dx, dy)
	return nil
}
func (desk *fakeRemote) ScrollWheel(_ context.Context, dx, dy float64) error {
	desk.calls <- fmt.Sprint("scroll ", dx, dy)
	return nil
}
func (desk *fakeRemote) MouseClick(_ context.Context, button domain.RemoteMouseButton, count int) error {
	desk.calls <- fmt.Sprintf("click %s %d", button, count)
	return nil
}
func (desk *fakeRemote) MouseDown(_ context.Context, button domain.RemoteMouseButton) error {
	desk.calls <- "down " + string(button)
	return nil
}
func (desk *fakeRemote) MouseUp(_ context.Context, button domain.RemoteMouseButton) error {
	desk.calls <- "up " + string(button)
	return nil
}
func (desk *fakeRemote) ReleaseMouseButtons(context.Context) error {
	desk.calls <- "release"
	return nil
}
func (desk *fakeRemote) PressKey(_ context.Context, key string, mods []domain.RemoteModifier) error {
	desk.calls <- fmt.Sprint(key, mods)
	return nil
}
func (desk *fakeRemote) TypeRemoteText(_ context.Context, text string) error {
	desk.calls <- text
	if text == "slow" {
		<-desk.resume
	}
	switch text {
	case "err-locked":
		return errors.Join(domain.ErrScreenLocked, domain.ErrSecureInput)
	case "err-secure-input":
		return domain.ErrSecureInput
	case "err-secure-field":
		return domain.ErrSecureField
	}
	return nil
}
func (desk *fakeRemote) PasteFile(_ context.Context, path, mime string) error {
	desk.calls <- fmt.Sprintf("paste-file %s %s", path, mime)
	return nil
}
func (desk *fakeRemote) SendMediaKey(_ context.Context, action domain.RemoteMediaAction) error {
	desk.calls <- string(action)
	return nil
}
func (desk *fakeRemote) ListRunningApps(context.Context) ([]domain.RemoteAppInfo, error) {
	active := desk.active.Load()
	if desk.pending.Swap(false) {
		desk.active.Store(true)
	}
	return []domain.RemoteAppInfo{{PID: 42, BundleID: "app", Name: "App", Active: active}}, nil
}
func (desk *fakeRemote) ActivateApp(_ context.Context, pid int, bundle string) error {
	desk.pending.Store(true)
	desk.calls <- fmt.Sprintf("activate %d %s", pid, bundle)
	return nil
}

func TestRemoteLoopback(t *testing.T) {
	loop := newLoopback(t)
	service := loop.svc
	desk := &fakeRemote{calls: make(chan string, 32), resume: make(chan struct{})}
	defer close(desk.resume)
	service.SetRemote(desk, func(_ context.Context, action domain.RemoteDictationAction) error {
		desk.calls <- string(action)
		return nil
	})
	service.SetRemoteState(true, true)
	type packet struct {
		Type, Code             string
		Enabled, Accessibility bool
		Items                  []domain.RemoteAppInfo
		Modifiers              []domain.RemoteModifier
	}
	packets := make(chan packet, 32)
	expect := func(kind string) packet {
		t.Helper()
		msg := receive(t, loop.ctx, packets)
		if msg.Type != kind {
			t.Fatalf("want %s got %+v", kind, msg)
		}
		return msg
	}
	connect := func() (*webrtc.DataChannel, *webrtc.DataChannel) {
		t.Helper()
		phone := newSender(t)
		input, err := phone.pc.CreateDataChannel("input", nil)
		if err != nil {
			t.Fatal(err)
		}
		phone.control.OnMessage(func(data webrtc.DataChannelMessage) {
			var msg packet
			if json.Unmarshal(data.Data, &msg) == nil &&
				msg.Type != "host-info" &&
				msg.Type != "control-state" &&
				msg.Type != "touchbar-state" &&
				msg.Type != "clipboard-history" &&
				msg.Type != "clipboard-sync" &&
				msg.Type != "input-mirror-state" {
				packets <- msg
			}
		})
		loop.send(t, signalMessage{Type: "ready"})
		loop.negotiate(t, phone)
		waitState(t, loop.ctx, service, func(state domain.PhoneMicState) bool {
			return state.Control && state.InputChannel && state.RemoteEnabled
		})
		if state := expect("remote-state"); !state.Enabled || !state.Accessibility {
			t.Fatal(state)
		}
		if mods := expect("modifiers-state"); mods.Modifiers == nil || len(mods.Modifiers) != 0 {
			t.Fatal(mods)
		}
		if apps := expect("apps"); len(apps.Items) != 1 || apps.Items[0].PID != 42 {
			t.Fatal(apps)
		}
		return phone.control, input
	}
	control, input := connect()
	send := func(channel *webrtc.DataChannel, message string) {
		t.Helper()
		if err := channel.SendText(message); err != nil {
			t.Fatal(err)
		}
	}
	called := func(want string) {
		t.Helper()
		if got := receive(t, loop.ctx, desk.calls); got != want {
			t.Fatalf("got %q want %q", got, want)
		}
	}
	service.RefreshRemoteApps()
	for _, command := range []struct {
		channel    *webrtc.DataChannel
		data, want string
	}{
		{input, `{"t":"m","dx":12.5,"dy":-4}`, "move 12.5 -4"},
		{input, `{"t":"s","dx":0,"dy":-18}`, "scroll 0 -18"},
		{control, `{"type":"mouse-click","button":"right","count":2}`, "click right 2"},
		{control, `{"type":"mouse-down","button":"left"}`, "down left"},
		{control, `{"type":"mouse-up","button":"left"}`, "up left"},
		{control, `{"type":"key","key":"z","modifiers":["cmd","shift"]}`, "z[cmd shift]"},
		{control, `{"type":"text","text":"` + strings.Repeat("字", 512) + `"}`, strings.Repeat("字", 512)},
		{control, `{"type":"activate-app","pid":42,"bundleId":"app"}`, "activate 42 app"},
	} {
		send(command.channel, command.data)
		called(command.want)
	}
	if apps := expect("apps"); !apps.Items[0].Active {
		t.Fatal(apps)
	}
	for kind, actions := range map[string][]string{
		"dictation": {"start", "stop", "cancel", "skip-polish", "quick-commit"},
		"media":     {"play-pause", "vol-up", "vol-down", "mute", "prev", "next", "brightness_up", "brightness_down"},
	} {
		for _, action := range actions {
			send(control, fmt.Sprintf(`{"type":%q,"action":%q}`, kind, action))
			called(action)
		}
	}
	service.mu.Lock()
	room := service.room
	sender := room.controller
	hostControl := sender.control
	sender.controlRate = inputLimit{start: time.Now(), count: 59}
	service.mu.Unlock()
	for _, data := range []string{
		`{"type":"mouse-down","button":"left"}`,
		`{"type":"text","text":"over limit"}`,
		`{"type":"mute-state","muted":true}`,
		`{"type":"mouse-up","button":"left"}`,
	} {
		service.receiveControl(room, sender, hostControl, []byte(data))
	}
	called("down left")
	called("up left")
	if !service.Snapshot().Muted {
		t.Fatal("mute-state was rate limited")
	}
	service.mu.Lock()
	sender.controlRate = inputLimit{}
	service.mu.Unlock()
	send(control, `{"type":"mouse-down","button":"left"}`)
	called("down left")
	send(control, `{"type":"text","text":"slow"}`)
	called("slow")
	disabled := make(chan struct{})
	go func() {
		service.SetRemoteState(false, true)
		close(disabled)
	}()
	select {
	case <-disabled:
	case <-time.After(time.Second):
		t.Fatal("disable waited for text entry")
	}
	called("release")
	if expect("remote-state").Enabled {
		t.Fatal("disabled state")
	}
	if items := expect("apps").Items; items == nil || len(items) != 0 {
		t.Fatal("expected empty apps array")
	}
	send(input, `{"t":"m","dx":2,"dy":1}`)
	if expect("remote-error").Code != "disabled" {
		t.Fatal("input not rejected during slow command")
	}
	desk.resume <- struct{}{}
	send(control, `{"type":"mute-state","muted":false}`)
	waitState(t, loop.ctx, service, func(state domain.PhoneMicState) bool { return !state.Muted })
	send(control, `{"type":"dictation","action":"start"}`)
	send(input, `{"t":"m","dx":2,"dy":1}`)
	for range 2 {
		if expect("remote-error").Code != "disabled" {
			t.Fatal("missing disabled error")
		}
	}
	service.SetRemoteState(true, false)
	expect("remote-state")
	expect("apps")
	send(control, `{"type":"text","text":"no"}`)
	if expect("remote-error").Code != "permission_required" {
		t.Fatal("missing permission error")
	}
	service.SetRemoteState(true, true)
	expect("remote-state")
	send(control, `{"type":"mouse-down","button":"right"}`)
	called("down right")
	send(control, `{"type":"text","text":"slow"}`)
	called("slow")
	loop.send(t, signalMessage{Type: "control", Action: "reset"})
	called("release")
	desk.resume <- struct{}{}
	control, _ = connect()
	send(control, `{"type":"mouse-down","button":"left"}`)
	called("down left")
	service.Close()
	called("release")
}

func TestRemoteValidation(t *testing.T) {
	for _, data := range []string{
		`{"type":"mouse-down","button":"middle"}`, `{"type":"mouse-click","button":"left","count":3}`,
		`{"type":"key","key":"F1"}`, `{"type":"key","key":"a","modifiers":["cmd","cmd"]}`, `{"type":"key","key":"a","modifiers":["option"]}`,
		`{"type":"modifiers","modifiers":null}`, `{"type":"modifiers","modifiers":["cmd","cmd"]}`, `{"type":"modifiers","modifiers":["option"]}`,
		`{"type":"modifiers","modifiers":"cmd"}`, `{"type":"modifiers","modifiers":["cmd"],"extra":1}`,
		`{"type":"modifiers","modifiers":["cmd"],"mode":"sticky"}`, `{"type":"modifiers","modifiers":["cmd"],"mode":"ONCE"}`,
		`{"type":"modifiers","modifiers":["cmd"],"mode":null}`, `{"type":"modifiers","modifiers":["cmd"],"mode":1}`,
		`{"type":"modifiers","modifiers":["cmd"],"lease":null}`, `{"type":"modifiers","modifiers":["cmd"],"lease":"true"}`,
		`{"type":"modifiers","modifiers":["cmd"],"lease":1}`,
		`{"type":"modifiers-keepalive","extra":1}`, `{"type":"modifiers-keepalive","lease":true}`,
		`{"type":"modifiers-keepalive","modifiers":["cmd"]}`,
		`{"type":"text","text":"\u0000"}`, `{"type":"text","text":"\ud800"}`, `{"type":"text","text":"` + strings.Repeat("字", 513) + `"}`,
		`{"type":"activate-app","pid":-1}`, `{"type":"media","action":"power"}`, `{"type":"dictation","action":"bad"}`,
		`{"type":"mute-state","muted":null}`, `{"type":"text","text":"a","pid":1}`, `{"type":"text","text":"a","text":"b"}`, `{"type":"text","text":"a"} {}`,
	} {
		if _, ok := parseControl([]byte(data)); ok {
			t.Errorf("accepted %s", data)
		}
	}
	for _, valid := range []struct {
		raw   string
		want  []domain.RemoteModifier
		mode  string
		lease bool
	}{
		{`{"type":"modifiers"}`, nil, modifierModeLocked, false},
		{`{"type":"modifiers","modifiers":[]}`, []domain.RemoteModifier{}, modifierModeLocked, false},
		{`{"type":"modifiers","modifiers":["cmd"]}`, []domain.RemoteModifier{domain.RemoteCmd}, modifierModeLocked, false},
		{`{"type":"modifiers","modifiers":["cmd","opt","ctrl","shift"]}`, []domain.RemoteModifier{domain.RemoteCmd, domain.RemoteOpt, domain.RemoteCtrl, domain.RemoteShift}, modifierModeLocked, false},
		{`{"type":"modifiers","modifiers":["cmd"],"mode":""}`, []domain.RemoteModifier{domain.RemoteCmd}, modifierModeLocked, false},
		{`{"type":"modifiers","modifiers":["cmd"],"mode":"once"}`, []domain.RemoteModifier{domain.RemoteCmd}, modifierModeOnce, false},
		{`{"type":"modifiers","modifiers":["cmd"],"mode":"once","lease":true}`, []domain.RemoteModifier{domain.RemoteCmd}, modifierModeOnce, true},
		{`{"type":"modifiers","modifiers":["cmd"],"mode":"locked","lease":true}`, []domain.RemoteModifier{domain.RemoteCmd}, modifierModeLocked, true},
		{`{"type":"modifiers","modifiers":["cmd"],"lease":false}`, []domain.RemoteModifier{domain.RemoteCmd}, modifierModeLocked, false},
	} {
		msg, ok := parseControl([]byte(valid.raw))
		if !ok || msg.Type != "modifiers" || !slices.Equal(msg.Modifiers, valid.want) || msg.ModifierMode != valid.mode || msg.ModifierLease != valid.lease {
			t.Errorf("parseControl(%s) = %+v, ok=%v; want mods=%v mode=%q lease=%v", valid.raw, msg, ok, valid.want, valid.mode, valid.lease)
		}
	}
	if msg, ok := parseControl([]byte(`{"type":"modifiers-keepalive"}`)); !ok || msg.Type != "modifiers-keepalive" {
		t.Errorf("parseControl(modifiers-keepalive) = %+v, ok=%v", msg, ok)
	}
	var limit inputLimit
	now := time.Now()
	for range 150 {
		if !limit.allow(now, 150) {
			t.Fatal("rejected early")
		}
	}
	if limit.allow(now, 150) || !limit.allow(now.Add(time.Second), 150) {
		t.Fatal("bad input rate limit")
	}
}

type fakeModifierRemote struct {
	fakeRemote
	mu          sync.Mutex
	held        []domain.RemoteModifier
	setErr      error
	modEvents   chan string
	switchCalls chan string
	switchAvail bool
	switchAct   bool
}

func newFakeModifierRemote() *fakeModifierRemote {
	return &fakeModifierRemote{
		fakeRemote:  fakeRemote{calls: make(chan string, 64), resume: make(chan struct{})},
		modEvents:   make(chan string, 64),
		switchCalls: make(chan string, 64),
		switchAvail: true,
	}
}

func canonicalTestMods(mods []domain.RemoteModifier) []domain.RemoteModifier {
	order := []domain.RemoteModifier{domain.RemoteCmd, domain.RemoteOpt, domain.RemoteCtrl, domain.RemoteShift}
	out := make([]domain.RemoteModifier, 0, len(mods))
	for _, m := range order {
		if slices.Contains(mods, m) {
			out = append(out, m)
		}
	}
	return out
}

func (f *fakeModifierRemote) SetRemoteModifiers(_ context.Context, mods []domain.RemoteModifier) ([]domain.RemoteModifier, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.setErr != nil {
		f.held = nil
		f.modEvents <- "set-err"
		return nil, f.setErr
	}
	f.held = canonicalTestMods(mods)
	f.modEvents <- fmt.Sprintf("set:%v", f.held)
	return slices.Clone(f.held), nil
}

func (f *fakeModifierRemote) ReleaseRemoteModifiers(context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.held = nil
	f.modEvents <- "release-mods"
	return nil
}

func (f *fakeModifierRemote) AppSwitcherAvailable(context.Context) bool { return f.switchAvail }
func (f *fakeModifierRemote) AppSwitchBegin(context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.held) > 0 {
		return domain.ErrBusy
	}
	f.switchAct = true
	f.switchCalls <- "begin"
	return nil
}
func (f *fakeModifierRemote) AppSwitchStep(context.Context, int) error { return nil }
func (f *fakeModifierRemote) AppSwitchKeepalive(context.Context) error { return nil }
func (f *fakeModifierRemote) AppSwitchCommit(context.Context) error {
	f.mu.Lock()
	f.switchAct = false
	f.mu.Unlock()
	f.switchCalls <- "commit"
	return nil
}
func (f *fakeModifierRemote) AppSwitchCancel(context.Context) error {
	f.mu.Lock()
	was := f.switchAct
	f.switchAct = false
	f.mu.Unlock()
	if was {
		f.switchCalls <- "cancel"
	}
	return nil
}

func TestRemoteModifiersSyncAndSafety(t *testing.T) {
	loop := newLoopback(t)
	service := loop.svc
	service.remote.mu.Lock()
	service.remote.modLockedIdleDur = 120 * time.Millisecond
	service.remote.mu.Unlock()

	desk := newFakeModifierRemote()
	defer close(desk.resume)
	// Simulate residual modifier on desktop before first controller connects.
	desk.held = []domain.RemoteModifier{domain.RemoteCmd}
	service.SetRemote(desk, nil)
	service.SetRemoteState(true, true)

	type modStatePacket struct {
		Raw       string
		Type      string                  `json:"type"`
		Code      string                  `json:"code"`
		Modifiers []domain.RemoteModifier `json:"modifiers"`
	}
	modStates := make(chan modStatePacket, 32)
	remoteErrs := make(chan string, 16)

	phone := newSender(t)
	input, err := phone.pc.CreateDataChannel("input", nil)
	if err != nil {
		t.Fatal(err)
	}
	phone.control.OnMessage(func(data webrtc.DataChannelMessage) {
		var p modStatePacket
		if json.Unmarshal(data.Data, &p) != nil {
			return
		}
		p.Raw = string(data.Data)
		switch p.Type {
		case "modifiers-state":
			modStates <- p
		case "remote-error":
			remoteErrs <- p.Code
		}
	})
	loop.send(t, signalMessage{Type: "ready"})
	loop.negotiate(t, phone)
	waitState(t, loop.ctx, service, func(state domain.PhoneMicState) bool {
		return state.Control && state.InputChannel && state.RemoteEnabled
	})

	// 1. Initial takeover releases residual desktop modifiers and sends modifiers: [] (not null).
	if got := receive(t, loop.ctx, desk.modEvents); got != "release-mods" {
		t.Fatalf("expected initial release-mods, got %q", got)
	}
	initState := receive(t, loop.ctx, modStates)
	if initState.Modifiers == nil || len(initState.Modifiers) != 0 || !strings.Contains(initState.Raw, `"modifiers":[]`) {
		t.Fatalf("expected non-null empty modifiers-state on takeover, got %+v", initState)
	}

	sendCtrl := func(raw string) {
		t.Helper()
		if err := phone.control.SendText(raw); err != nil {
			t.Fatal(err)
		}
	}

	// 2. Press shift+cmd -> desktop normalizes to [cmd, shift] and replies with authoritative state.
	sendCtrl(`{"type":"modifiers","modifiers":["shift","cmd"]}`)
	if got := receive(t, loop.ctx, desk.modEvents); got != "set:[cmd shift]" {
		t.Fatalf("got %q, want set:[cmd shift]", got)
	}
	if st := receive(t, loop.ctx, modStates); !slices.Equal(st.Modifiers, []domain.RemoteModifier{domain.RemoteCmd, domain.RemoteShift}) {
		t.Fatalf("got modifiers-state %+v", st)
	}

	// 3. Watchdog renewal on input/mouse/scroll activity keeps modifiers alive past one timeout window.
	for range 3 {
		time.Sleep(55 * time.Millisecond)
		if err := input.SendText(`{"t":"m","dx":1,"dy":0}`); err != nil {
			t.Fatal(err)
		}
		_ = receive(t, loop.ctx, desk.calls)
	}
	select {
	case st := <-modStates:
		t.Fatalf("watchdog fired despite activity: %+v", st)
	default:
	}

	// 4. Watchdog expiry automatically releases modifiers and pushes modifiers-state: [].
	if got := receive(t, loop.ctx, desk.modEvents); got != "release-mods" {
		t.Fatalf("expected watchdog release-mods, got %q", got)
	}
	if st := receive(t, loop.ctx, modStates); st.Modifiers == nil || len(st.Modifiers) != 0 || !strings.Contains(st.Raw, `"modifiers":[]`) {
		t.Fatalf("expected empty modifiers-state after watchdog, got %+v", st)
	}

	// 5. Explicit release via omitted modifiers field.
	sendCtrl(`{"type":"modifiers","modifiers":["cmd"]}`)
	receive(t, loop.ctx, desk.modEvents)
	receive(t, loop.ctx, modStates)
	sendCtrl(`{"type":"modifiers"}`)
	if got := receive(t, loop.ctx, desk.modEvents); got != "set:[]" {
		t.Fatalf("expected set:[], got %q", got)
	}
	if st := receive(t, loop.ctx, modStates); st.Modifiers == nil || len(st.Modifiers) != 0 {
		t.Fatalf("expected empty modifiers-state, got %+v", st)
	}

	// 6. Backend failure or permission error returns modifiers-state: [] (never lies to UI).
	desk.mu.Lock()
	desk.setErr = errors.New("event failed")
	desk.mu.Unlock()
	sendCtrl(`{"type":"modifiers","modifiers":["cmd"]}`)
	receive(t, loop.ctx, desk.modEvents)
	if st := receive(t, loop.ctx, modStates); st.Modifiers == nil || len(st.Modifiers) != 0 {
		t.Fatalf("expected empty modifiers-state on backend failure, got %+v", st)
	}
	desk.mu.Lock()
	desk.setErr = domain.ErrPermissionRequired
	desk.mu.Unlock()
	sendCtrl(`{"type":"modifiers","modifiers":["cmd"]}`)
	receive(t, loop.ctx, desk.modEvents)
	if code := receive(t, loop.ctx, remoteErrs); code != "permission_required" {
		t.Fatalf("expected permission_required, got %q", code)
	}
	if st := receive(t, loop.ctx, modStates); st.Modifiers == nil || len(st.Modifiers) != 0 {
		t.Fatalf("expected empty modifiers-state on ErrPermissionRequired, got %+v", st)
	}
	desk.mu.Lock()
	desk.setErr = nil
	desk.mu.Unlock()

	// 7. Accessibility disabled rejects modifiers and replies with [].
	service.SetRemoteState(true, false)
	sendCtrl(`{"type":"modifiers","modifiers":["cmd"]}`)
	if code := receive(t, loop.ctx, remoteErrs); code != "permission_required" {
		t.Fatalf("expected permission_required, got %q", code)
	}
	if st := receive(t, loop.ctx, modStates); st.Modifiers == nil || len(st.Modifiers) != 0 {
		t.Fatalf("expected empty modifiers-state when AX disabled, got %+v", st)
	}
	service.SetRemoteState(true, true)

	// 8. Entering app-switch begin releases held modifiers BEFORE AppSwitchBegin runs.
	sendCtrl(`{"type":"modifiers","modifiers":["cmd"]}`)
	receive(t, loop.ctx, desk.modEvents)
	receive(t, loop.ctx, modStates)
	sendCtrl(`{"type":"app-switch","id":1,"seq":1,"action":"begin"}`)
	if got := receive(t, loop.ctx, desk.modEvents); got != "release-mods" {
		t.Fatalf("expected release-mods before app-switch begin, got %q", got)
	}
	if st := receive(t, loop.ctx, modStates); st.Modifiers == nil || len(st.Modifiers) != 0 {
		t.Fatalf("expected empty modifiers-state before app-switch begin, got %+v", st)
	}
	if got := receive(t, loop.ctx, desk.switchCalls); got != "begin" {
		t.Fatalf("expected app-switch begin to succeed after modifier release, got %q", got)
	}
	sendCtrl(`{"type":"app-switch","id":1,"seq":2,"action":"commit"}`)
	receive(t, loop.ctx, desk.switchCalls)

	// 9. Service.Close immediately releases held modifiers.
	sendCtrl(`{"type":"modifiers","modifiers":["opt"]}`)
	receive(t, loop.ctx, desk.modEvents)
	receive(t, loop.ctx, modStates)
	service.Close()
	if got := receive(t, loop.ctx, desk.modEvents); got != "release-mods" {
		t.Fatalf("expected release-mods on Service.Close, got %q", got)
	}
}

func TestRemoteModifiersHandoverAndDisconnect(t *testing.T) {
	loop := newLoopback(t)
	service := loop.svc
	desk := newFakeModifierRemote()
	defer close(desk.resume)
	service.SetRemote(desk, nil)
	service.SetRemoteState(true, true)

	first := loop.joinPhone(t, "one", "a")
	first.wait(t, 1, "a", "")
	// Initial takeover released residual modifiers.
	if got := receive(t, loop.ctx, desk.modEvents); got != "release-mods" {
		t.Fatalf("got %q, want release-mods", got)
	}
	first.expect(t, "modifiers-state")

	second := loop.joinPhone(t, "two", "b")
	first.wait(t, 2, "a", "")
	second.wait(t, 2, "a", "")

	// First controller holds cmd, then yields control to second controller.
	first.send(t, `{"type":"modifiers","modifiers":["cmd"]}`)
	if got := receive(t, loop.ctx, desk.modEvents); got != "set:[cmd]" {
		t.Fatalf("got %q, want set:[cmd]", got)
	}
	first.expect(t, "modifiers-state")

	first.send(t, `{"type":"yield-control"}`)
	// Desktop releases held modifiers on old controller reset, and again idempotently on new controller takeover.
	if got := receive(t, loop.ctx, desk.modEvents); got != "release-mods" {
		t.Fatalf("handover did not release held modifiers: got %q", got)
	}
	// Outgoing controller gets modifiers-state: [] while its control channel is still open.
	first.expect(t, "modifiers-state")
	// Incoming controller gets control and initial modifiers-state: [].
	second.wait(t, 2, "b", "")
	second.expect(t, "modifiers-state")
	if got := receive(t, loop.ctx, desk.modEvents); got != "release-mods" {
		t.Fatalf("expected takeover release-mods, got %q", got)
	}

	// Second controller holds shift, then disconnects via control reset.
	second.send(t, `{"type":"modifiers","modifiers":["shift"]}`)
	if got := receive(t, loop.ctx, desk.modEvents); got != "set:[shift]" {
		t.Fatalf("got %q, want set:[shift]", got)
	}
	second.expect(t, "modifiers-state")

	loop.send(t, signalMessage{ClientID: "two", Type: "control", Action: "reset"})
	if got := receive(t, loop.ctx, desk.modEvents); got != "release-mods" {
		t.Fatalf("disconnect did not release held modifiers: got %q", got)
	}
}

func TestRemoteModifiersLeaseAndIdleTimeouts(t *testing.T) {
	if defaultModifierLeaseTimeout != 4*time.Second ||
		defaultModifierOnceIdleTimeout != 8*time.Second ||
		defaultModifierLockedIdleTimeout != 25*time.Second {
		t.Fatalf("unexpected defaults: lease=%v once=%v locked=%v",
			defaultModifierLeaseTimeout, defaultModifierOnceIdleTimeout, defaultModifierLockedIdleTimeout)
	}

	const (
		leaseDur      = 90 * time.Millisecond
		onceIdleDur   = 230 * time.Millisecond
		lockedIdleDur = 400 * time.Millisecond
	)

	loop := newLoopback(t)
	service := loop.svc
	service.remote.mu.Lock()
	service.remote.modLeaseDur = leaseDur
	service.remote.modOnceIdleDur = onceIdleDur
	service.remote.modLockedIdleDur = lockedIdleDur
	service.remote.mu.Unlock()

	desk := newFakeModifierRemote()
	defer close(desk.resume)
	service.SetRemote(desk, nil)
	service.SetRemoteState(true, true)

	type modStatePacket struct {
		Raw       string
		Type      string                  `json:"type"`
		Code      string                  `json:"code"`
		Modifiers []domain.RemoteModifier `json:"modifiers"`
	}
	modStates := make(chan modStatePacket, 32)
	remoteErrs := make(chan string, 16)

	phone := newSender(t)
	input, err := phone.pc.CreateDataChannel("input", nil)
	if err != nil {
		t.Fatal(err)
	}
	phone.control.OnMessage(func(data webrtc.DataChannelMessage) {
		var p modStatePacket
		if json.Unmarshal(data.Data, &p) != nil {
			return
		}
		p.Raw = string(data.Data)
		switch p.Type {
		case "modifiers-state":
			modStates <- p
		case "remote-error":
			remoteErrs <- p.Code
		}
	})
	loop.send(t, signalMessage{Type: "ready"})
	loop.negotiate(t, phone)
	waitState(t, loop.ctx, service, func(state domain.PhoneMicState) bool {
		return state.Control && state.InputChannel && state.RemoteEnabled
	})
	if got := receive(t, loop.ctx, desk.modEvents); got != "release-mods" {
		t.Fatalf("expected initial release-mods, got %q", got)
	}
	receive(t, loop.ctx, modStates)

	sendCtrl := func(raw string) {
		t.Helper()
		if err := phone.control.SendText(raw); err != nil {
			t.Fatal(err)
		}
	}
	sendInput := func(raw string) {
		t.Helper()
		if err := input.SendText(raw); err != nil {
			t.Fatal(err)
		}
	}
	expectEmptyRelease := func(label string, maxWait time.Duration) {
		t.Helper()
		ctx, cancel := context.WithTimeout(loop.ctx, maxWait)
		defer cancel()
		if got := receive(t, ctx, desk.modEvents); got != "release-mods" {
			t.Fatalf("%s: expected release-mods, got %q", label, got)
		}
		st := receive(t, ctx, modStates)
		if st.Modifiers == nil || len(st.Modifiers) != 0 || !strings.Contains(st.Raw, `"modifiers":[]`) {
			t.Fatalf("%s: expected empty modifiers-state, got %+v", label, st)
		}
	}
	assertNoRelease := func(label string) {
		t.Helper()
		select {
		case ev := <-desk.modEvents:
			t.Fatalf("%s: unexpected modifier desktop event: %q", label, ev)
		case st := <-modStates:
			t.Fatalf("%s: unexpected modifiers-state: %+v", label, st)
		case code := <-remoteErrs:
			t.Fatalf("%s: unexpected remote-error: %q", label, code)
		default:
		}
	}

	// 1. lease: true silent disconnect -> expires at lease timeout (before onceIdleDur).
	start := time.Now()
	sendCtrl(`{"type":"modifiers","modifiers":["cmd"],"mode":"once","lease":true}`)
	if got := receive(t, loop.ctx, desk.modEvents); got != "set:[cmd]" {
		t.Fatalf("got %q, want set:[cmd]", got)
	}
	receive(t, loop.ctx, modStates)
	expectEmptyRelease("lease timeout", onceIdleDur-20*time.Millisecond)
	if elapsed := time.Since(start); elapsed >= onceIdleDur {
		t.Fatalf("lease timeout took %v, expected < onceIdleDur (%v)", elapsed, onceIdleDur)
	}

	// 2. modifiers-keepalive when no modifiers are held is gracefully ignored without error.
	sendCtrl(`{"type":"modifiers-keepalive"}`)
	time.Sleep(40 * time.Millisecond)
	assertNoRelease("keepalive while idle")

	// 3. modifiers-keepalive renews lease past leaseDur, but does NOT stop once idle hard timeout.
	start = time.Now()
	sendCtrl(`{"type":"modifiers","modifiers":["cmd"],"mode":"once","lease":true}`)
	receive(t, loop.ctx, desk.modEvents)
	receive(t, loop.ctx, modStates)
	// Keepalive every 40ms across 130ms (> leaseDur 90ms, < onceIdleDur 230ms).
	for range 3 {
		time.Sleep(40 * time.Millisecond)
		sendCtrl(`{"type":"modifiers-keepalive"}`)
	}
	assertNoRelease("once keepalive within idle window")
	// Continue sending keepalive past onceIdleDur -> once idle MUST still expire and release!
	stopKA := make(chan struct{})
	kaDone := make(chan struct{})
	go func() {
		defer close(kaDone)
		ticker := time.NewTicker(35 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-stopKA:
				return
			case <-ticker.C:
				_ = phone.control.SendText(`{"type":"modifiers-keepalive"}`)
			}
		}
	}()
	expectEmptyRelease("once idle despite keepalive", lockedIdleDur)
	close(stopKA)
	<-kaDone
	if elapsed := time.Since(start); elapsed < onceIdleDur-20*time.Millisecond || elapsed >= lockedIdleDur {
		t.Fatalf("once idle fired at %v; want in [%v, %v)", elapsed, onceIdleDur-20*time.Millisecond, lockedIdleDur)
	}
	time.Sleep(30 * time.Millisecond)
	assertNoRelease("post-once-idle quiet")

	// 4. mode: "locked" with lease: true + keepalive survives past onceIdleDur, then expires at lockedIdleDur.
	start = time.Now()
	sendCtrl(`{"type":"modifiers","modifiers":["shift"],"mode":"locked","lease":true}`)
	receive(t, loop.ctx, desk.modEvents)
	receive(t, loop.ctx, modStates)
	stopKA = make(chan struct{})
	kaDone = make(chan struct{})
	go func() {
		defer close(kaDone)
		ticker := time.NewTicker(40 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-stopKA:
				return
			case <-ticker.C:
				_ = phone.control.SendText(`{"type":"modifiers-keepalive"}`)
			}
		}
	}()
	time.Sleep(onceIdleDur + 50*time.Millisecond)
	assertNoRelease("locked survives past onceIdleDur with keepalive")
	expectEmptyRelease("locked idle despite keepalive", 400*time.Millisecond)
	close(stopKA)
	<-kaDone
	if elapsed := time.Since(start); elapsed < lockedIdleDur-20*time.Millisecond {
		t.Fatalf("locked idle fired too early at %v; want >= %v", elapsed, lockedIdleDur-20*time.Millisecond)
	}
	time.Sleep(30 * time.Millisecond)
	assertNoRelease("post-locked-idle quiet")

	// 5. Real operations (m, s, mouse-click, mouse-down/up, key, text) renew BOTH lease AND idle timeouts.
	sendCtrl(`{"type":"modifiers","modifiers":["opt"],"mode":"once","lease":true}`)
	receive(t, loop.ctx, desk.modEvents)
	receive(t, loop.ctx, modStates)
	activities := []func(){
		func() { sendInput(`{"t":"m","dx":1,"dy":0}`) },
		func() { sendInput(`{"t":"s","dx":0,"dy":2}`) },
		func() { sendCtrl(`{"type":"mouse-click","button":"left","count":1}`) },
		func() { sendCtrl(`{"type":"mouse-down","button":"left"}`) },
		func() { sendCtrl(`{"type":"mouse-up","button":"left"}`) },
		func() { sendCtrl(`{"type":"key","key":"a"}`) },
		func() { sendCtrl(`{"type":"text","text":"x"}`) },
	}
	// Total elapsed ~7 * 45ms = 315ms (> leaseDur 90ms AND > onceIdleDur 230ms).
	for _, act := range activities {
		time.Sleep(45 * time.Millisecond)
		act()
		_ = receive(t, loop.ctx, desk.calls)
	}
	assertNoRelease("real activities renew both lease and idle")
	// Once activity stops, lease expires and releases modifiers.
	expectEmptyRelease("lease expires after activity stops", onceIdleDur)

	// 6. Legacy client omitting lease & mode uses locked idle timeout (does NOT expire at leaseDur or onceIdleDur).
	start = time.Now()
	sendCtrl(`{"type":"modifiers","modifiers":["ctrl"]}`)
	receive(t, loop.ctx, desk.modEvents)
	receive(t, loop.ctx, modStates)
	time.Sleep(onceIdleDur + 40*time.Millisecond)
	assertNoRelease("legacy client ignores lease and once thresholds")
	expectEmptyRelease("legacy client locked idle expiry", 350*time.Millisecond)
	if elapsed := time.Since(start); elapsed < lockedIdleDur-20*time.Millisecond {
		t.Fatalf("legacy client fired too early at %v; want >= %v", elapsed, lockedIdleDur-20*time.Millisecond)
	}

	// 7. Generation guard prevents stale lease/idle callbacks from releasing newly held modifiers.
	sendCtrl(`{"type":"modifiers","modifiers":["cmd"],"mode":"once","lease":true}`)
	receive(t, loop.ctx, desk.modEvents)
	receive(t, loop.ctx, modStates)
	service.remote.mu.Lock()
	staleLeaseGen := service.remote.modLeaseGen
	staleIdleGen := service.remote.modIdleGen
	service.remote.mu.Unlock()

	sendCtrl(`{"type":"modifiers","modifiers":["shift"],"mode":"locked","lease":true}`)
	if got := receive(t, loop.ctx, desk.modEvents); got != "set:[shift]" {
		t.Fatalf("got %q, want set:[shift]", got)
	}
	receive(t, loop.ctx, modStates)
	service.remote.onModifierLeaseTimeout(staleLeaseGen)
	service.remote.onModifierIdleTimeout(staleIdleGen)
	assertNoRelease("stale timer callbacks must not release newly pressed modifiers")

	// 8. switch-host releases held modifiers and stops both timers cleanly.
	sendCtrl(`{"type":"switch-host","hostId":"peer-2","reason":"manual"}`)
	expectEmptyRelease("switch-host immediate release", time.Second)
	// Ensure stopped timers do not fire later.
	time.Sleep(leaseDur + 40*time.Millisecond)
	assertNoRelease("no delayed timer fire after switch-host")
}

func TestRemoteTrackpadStateDefaultAndBroadcast(t *testing.T) {
	loop := newLoopback(t)
	service := loop.svc
	desk := &fakeRemote{calls: make(chan string, 32), resume: make(chan struct{})}
	defer close(desk.resume)
	service.SetRemote(desk, nil)
	service.SetRemoteState(true, true)

	type remoteStatePacket struct {
		Type            string `json:"type"`
		Enabled         bool   `json:"enabled"`
		Accessibility   bool   `json:"accessibility"`
		ThreeFingerDrag bool   `json:"threeFingerDrag"`
		DoubleTapDrag   bool   `json:"doubleTapDrag"`
	}

	connectClient := func(clientID, deviceID string) (*sender, chan remoteStatePacket) {
		t.Helper()
		ch := make(chan remoteStatePacket, 32)
		client := newSender(t)
		client.control.OnMessage(func(data webrtc.DataChannelMessage) {
			var pkt remoteStatePacket
			if json.Unmarshal(data.Data, &pkt) == nil && pkt.Type == "remote-state" {
				ch <- pkt
			}
		})
		loop.send(t, signalMessage{Type: "ready", ClientID: clientID})
		loop.negotiateAs(t, client, signalMessage{ClientID: clientID, DeviceID: deviceID, DeviceName: "Phone " + deviceID})
		return client, ch
	}

	_, ctrlStates := connectClient("one", "a")
	waitState(t, loop.ctx, service, func(state domain.PhoneMicState) bool {
		return state.Control && state.RemoteEnabled
	})

	// Default remote-state has both threeFingerDrag and doubleTapDrag enabled.
	initCtrl := receive(t, loop.ctx, ctrlStates)
	if !initCtrl.Enabled || !initCtrl.Accessibility || !initCtrl.ThreeFingerDrag || !initCtrl.DoubleTapDrag {
		t.Fatalf("controller initial remote-state = %+v, want both drag modes true", initCtrl)
	}

	// Second connected client (observer) also receives initial remote-state with defaults.
	_, obsStates := connectClient("two", "b")
	waitState(t, loop.ctx, service, func(state domain.PhoneMicState) bool {
		return state.ConnectedCount == 2
	})
	initObs := receive(t, loop.ctx, obsStates)
	if !initObs.ThreeFingerDrag || !initObs.DoubleTapDrag {
		t.Fatalf("observer initial remote-state = %+v, want both drag modes true", initObs)
	}

	// Setting identical default mode is a no-op (no spurious push).
	service.SetRemoteTrackpad(domain.RemoteTrackpadSettings{DragMode: domain.TrackpadDragBoth})
	select {
	case pkt := <-ctrlStates:
		t.Fatalf("unexpected remote-state push for unchanged trackpad setting: %+v", pkt)
	case <-time.After(60 * time.Millisecond):
	}

	// Updating trackpad drag mode immediately broadcasts remote-state to all connected clients.
	for _, step := range []struct {
		cfg                 domain.RemoteTrackpadSettings
		wantThree, wantDbl  bool
	}{
		{domain.RemoteTrackpadSettings{DragMode: domain.TrackpadDragThreeFinger}, true, false},
		{domain.RemoteTrackpadSettings{DragMode: domain.TrackpadDragDoubleTap}, false, true},
		{domain.RemoteTrackpadSettings{DragMode: domain.TrackpadDragOff}, false, false},
		{domain.RemoteTrackpadSettings{DragMode: "invalid-fallback"}, true, true},
	} {
		service.SetRemoteTrackpad(step.cfg)
		gotCtrl := receive(t, loop.ctx, ctrlStates)
		if gotCtrl.ThreeFingerDrag != step.wantThree || gotCtrl.DoubleTapDrag != step.wantDbl {
			t.Fatalf("controller after %+v = %+v, want three=%v double=%v", step.cfg, gotCtrl, step.wantThree, step.wantDbl)
		}
		gotObs := receive(t, loop.ctx, obsStates)
		if gotObs.ThreeFingerDrag != step.wantThree || gotObs.DoubleTapDrag != step.wantDbl {
			t.Fatalf("observer after %+v = %+v, want three=%v double=%v", step.cfg, gotObs, step.wantThree, step.wantDbl)
		}
	}
}

type fakeVolumeRemote struct {
	fakeRemote
	mu    sync.Mutex
	level float64
	muted bool
	err   error
}

func (f *fakeVolumeRemote) SendMediaKey(_ context.Context, action domain.RemoteMediaAction) error {
	f.mu.Lock()
	switch action {
	case domain.RemoteVolumeUp:
		f.level = min(1, f.level+0.1)
		f.muted = false
	case domain.RemoteVolumeDown:
		f.level = max(0, f.level-0.1)
	case domain.RemoteMute:
		f.muted = !f.muted
	}
	f.mu.Unlock()
	f.calls <- string(action)
	return nil
}

func (f *fakeVolumeRemote) SystemVolume(context.Context) (domain.RemoteVolumeStatus, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return domain.RemoteVolumeStatus{}, f.err
	}
	return domain.RemoteVolumeStatus{Level: f.level, Muted: f.muted}, nil
}

func TestRemoteVolumeStateBroadcastAndFallback(t *testing.T) {
	t.Run("RemoteVolumeReader pushes volume-state for vol-up, vol-down, mute and skips play-pause or error", func(t *testing.T) {
		loop := newLoopback(t)
		service := loop.svc
		service.remote.mu.Lock()
		service.remote.volReadDelay = 10 * time.Millisecond
		service.remote.mu.Unlock()

		desk := &fakeVolumeRemote{
			fakeRemote: fakeRemote{calls: make(chan string, 32), resume: make(chan struct{})},
			level:      0.5,
		}
		defer close(desk.resume)
		service.SetRemote(desk, nil)
		service.SetRemoteState(true, true)

		type volPacket struct {
			Raw   string
			Type  string   `json:"type"`
			Level *float64 `json:"level"`
			Muted bool     `json:"muted"`
			Code  string   `json:"code"`
		}
		volStates := make(chan volPacket, 16)
		remoteErrs := make(chan string, 16)

		phone := newSender(t)
		phone.control.OnMessage(func(data webrtc.DataChannelMessage) {
			var p volPacket
			if json.Unmarshal(data.Data, &p) != nil {
				return
			}
			p.Raw = string(data.Data)
			switch p.Type {
			case "volume-state":
				volStates <- p
			case "remote-error":
				remoteErrs <- p.Code
			}
		})
		loop.send(t, signalMessage{Type: "ready"})
		loop.negotiate(t, phone)
		waitState(t, loop.ctx, service, func(state domain.PhoneMicState) bool {
			return state.Control && state.RemoteEnabled
		})

		sendCtrl := func(raw string) {
			t.Helper()
			if err := phone.control.SendText(raw); err != nil {
				t.Fatal(err)
			}
		}

		// vol-up -> level 0.6, muted false.
		sendCtrl(`{"type":"media","action":"vol-up"}`)
		if got := receive(t, loop.ctx, desk.calls); got != "vol-up" {
			t.Fatalf("got %q want vol-up", got)
		}
		pkt := receive(t, loop.ctx, volStates)
		if pkt.Level == nil || *pkt.Level != 0.6 || pkt.Muted || !strings.Contains(pkt.Raw, `"muted":false`) {
			t.Fatalf("unexpected vol-up volume-state: %+v", pkt)
		}

		// vol-down -> level 0.5, muted false.
		sendCtrl(`{"type":"media","action":"vol-down"}`)
		if got := receive(t, loop.ctx, desk.calls); got != "vol-down" {
			t.Fatalf("got %q want vol-down", got)
		}
		pkt = receive(t, loop.ctx, volStates)
		if pkt.Level == nil || *pkt.Level != 0.5 || pkt.Muted {
			t.Fatalf("unexpected vol-down volume-state: %+v", pkt)
		}

		// mute -> level 0.5, muted true.
		sendCtrl(`{"type":"media","action":"mute"}`)
		if got := receive(t, loop.ctx, desk.calls); got != "mute" {
			t.Fatalf("got %q want mute", got)
		}
		pkt = receive(t, loop.ctx, volStates)
		if pkt.Level == nil || *pkt.Level != 0.5 || !pkt.Muted {
			t.Fatalf("unexpected mute volume-state: %+v", pkt)
		}

		// play-pause, prev, next, brightness_up, brightness_down do NOT trigger volume-state.
		for _, nonVol := range []string{"play-pause", "prev", "next", "brightness_up", "brightness_down"} {
			sendCtrl(fmt.Sprintf(`{"type":"media","action":%q}`, nonVol))
			if got := receive(t, loop.ctx, desk.calls); got != nonVol {
				t.Fatalf("got %q want %q", got, nonVol)
			}
		}
		select {
		case unexpected := <-volStates:
			t.Fatalf("non-volume media action must not emit volume-state: %+v", unexpected)
		case <-time.After(40 * time.Millisecond):
		}

		// SystemVolume returning ErrUnsupported skips silently without sending remote-error.
		desk.mu.Lock()
		desk.err = errors.ErrUnsupported
		desk.mu.Unlock()
		sendCtrl(`{"type":"media","action":"vol-up"}`)
		if got := receive(t, loop.ctx, desk.calls); got != "vol-up" {
			t.Fatalf("got %q want vol-up", got)
		}
		select {
		case unexpected := <-volStates:
			t.Fatalf("unsupported volume read must not emit volume-state: %+v", unexpected)
		case code := <-remoteErrs:
			t.Fatalf("unsupported volume read must not emit remote-error: %q", code)
		case <-time.After(40 * time.Millisecond):
		}

		service.Close()
	})

	t.Run("desktop without RemoteVolumeReader silently skips with zero errors", func(t *testing.T) {
		loop := newLoopback(t)
		service := loop.svc
		desk := &fakeRemote{calls: make(chan string, 16), resume: make(chan struct{})}
		defer close(desk.resume)
		service.SetRemote(desk, nil)
		service.SetRemoteState(true, true)

		volStates := make(chan string, 8)
		remoteErrs := make(chan string, 8)
		phone := newSender(t)
		phone.control.OnMessage(func(data webrtc.DataChannelMessage) {
			var p struct {
				Type string `json:"type"`
				Code string `json:"code"`
			}
			if json.Unmarshal(data.Data, &p) != nil {
				return
			}
			switch p.Type {
			case "volume-state":
				volStates <- string(data.Data)
			case "remote-error":
				remoteErrs <- p.Code
			}
		})
		loop.send(t, signalMessage{Type: "ready"})
		loop.negotiate(t, phone)
		waitState(t, loop.ctx, service, func(state domain.PhoneMicState) bool {
			return state.Control && state.RemoteEnabled
		})

		for _, act := range []string{"vol-up", "vol-down", "mute"} {
			if err := phone.control.SendText(fmt.Sprintf(`{"type":"media","action":%q}`, act)); err != nil {
				t.Fatal(err)
			}
			if got := receive(t, loop.ctx, desk.calls); got != act {
				t.Fatalf("got %q want %q", got, act)
			}
		}
		select {
		case msg := <-volStates:
			t.Fatalf("unexpected volume-state without RemoteVolumeReader: %s", msg)
		case code := <-remoteErrs:
			t.Fatalf("unexpected remote-error without RemoteVolumeReader: %q", code)
		case <-time.After(50 * time.Millisecond):
		}
	})
}

func TestRemoteTextErrorFeedbackCodes(t *testing.T) {
	loop := newLoopback(t)
	service := loop.svc
	desk := &fakeRemote{calls: make(chan string, 16), resume: make(chan struct{})}
	defer close(desk.resume)
	service.SetRemote(desk, nil)
	service.SetRemoteState(true, true)

	remoteErrs := make(chan string, 8)
	phone := newSender(t)
	phone.control.OnMessage(func(data webrtc.DataChannelMessage) {
		var p struct {
			Type string `json:"type"`
			Code string `json:"code"`
		}
		if json.Unmarshal(data.Data, &p) == nil && p.Type == "remote-error" {
			remoteErrs <- p.Code
		}
	})
	loop.send(t, signalMessage{Type: "ready"})
	loop.negotiate(t, phone)
	waitState(t, loop.ctx, service, func(state domain.PhoneMicState) bool {
		return state.Control && state.RemoteEnabled
	})

	cases := []struct {
		text     string
		wantCode string
	}{
		{"err-locked", "screen_locked"},
		{"err-secure-input", "secure_input"},
		{"err-secure-field", "secure_field"},
	}
	for _, tc := range cases {
		if err := phone.control.SendText(fmt.Sprintf(`{"type":"text","text":%q}`, tc.text)); err != nil {
			t.Fatal(err)
		}
		if got := receive(t, loop.ctx, desk.calls); got != tc.text {
			t.Fatalf("TypeRemoteText call = %q, want %q", got, tc.text)
		}
		if got := receive(t, loop.ctx, remoteErrs); got != tc.wantCode {
			t.Fatalf("text=%q remote-error code = %q, want %q", tc.text, got, tc.wantCode)
		}
	}
}
