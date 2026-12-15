package phonemic

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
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
			if json.Unmarshal(data.Data, &msg) == nil && msg.Type != "host-info" && msg.Type != "control-state" {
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
	for kind, actions := range map[string][]string{"dictation": {"start", "stop", "cancel", "skip-polish", "quick-commit"}, "media": {"play-pause", "vol-up", "vol-down", "mute"}} {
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
		`{"type":"text","text":"\u0000"}`, `{"type":"text","text":"\ud800"}`, `{"type":"text","text":"` + strings.Repeat("字", 513) + `"}`,
		`{"type":"activate-app","pid":-1}`, `{"type":"media","action":"power"}`, `{"type":"dictation","action":"bad"}`,
		`{"type":"mute-state","muted":null}`, `{"type":"text","text":"a","pid":1}`, `{"type":"text","text":"a","text":"b"}`, `{"type":"text","text":"a"} {}`,
	} {
		if _, ok := parseControl([]byte(data)); ok {
			t.Errorf("accepted %s", data)
		}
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
