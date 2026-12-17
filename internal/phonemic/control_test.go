package phonemic

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/pion/webrtc/v4"
	"github.com/ybbapp/mypeless/internal/domain"
)

type controlPhone struct {
	*sender
	loop   *loopback
	states chan controlState
	events chan string
	input  *webrtc.DataChannel
	file   *webrtc.DataChannel
}

func (loop *loopback) joinPhone(t *testing.T, clientID, deviceID string) *controlPhone {
	t.Helper()
	phone := &controlPhone{sender: newSender(t), loop: loop, states: make(chan controlState, 64), events: make(chan string, 64)}
	input, err := phone.pc.CreateDataChannel("input", nil)
	if err != nil {
		t.Fatal(err)
	}
	phone.input = input
	phone.file, err = phone.pc.CreateDataChannel("file", nil)
	if err != nil {
		t.Fatal(err)
	}
	opened := make(chan struct{}, 4)
	for _, channel := range []*webrtc.DataChannel{phone.pcm, phone.control, phone.input, phone.file} {
		channel.OnOpen(func() { opened <- struct{}{} })
	}
	phone.control.OnMessage(func(message webrtc.DataChannelMessage) {
		var event struct{ Type, Code, Phase, RejectedAction string }
		if json.Unmarshal(message.Data, &event) != nil {
			return
		}
		switch event.Type {
		case "control-state":
			var state controlState
			if json.Unmarshal(message.Data, &state) == nil {
				phone.states <- state
			}
		case "caption":
			name := "caption:" + event.Phase
			if event.RejectedAction != "" {
				name += ":rejected:" + event.RejectedAction
			}
			phone.events <- name
		case "remote-error":
			phone.events <- event.Code
		default:
			phone.events <- event.Type
		}
	})
	loop.send(t, signalMessage{Type: "ready", ClientID: clientID})
	loop.negotiateAs(t, phone.sender, signalMessage{ClientID: clientID, DeviceID: deviceID, DeviceName: "Phone " + deviceID})
	for range cap(opened) {
		receive(t, loop.ctx, opened)
	}
	return phone
}

func (phone *controlPhone) send(t *testing.T, data string) {
	t.Helper()
	if err := phone.control.SendText(data); err != nil {
		t.Fatal(err)
	}
}

func (phone *controlPhone) wait(t *testing.T, count int, controller, requester string) controlState {
	t.Helper()
	for {
		state := receive(t, phone.loop.ctx, phone.states)
		if state.ConnectedCount != count || state.ControllerDeviceID != controller {
			continue
		}
		if requester == "" && state.PendingRequest == nil || state.PendingRequest != nil && state.PendingRequest.DeviceID == requester {
			return state
		}
	}
}

func (phone *controlPhone) expect(t *testing.T, event string) {
	t.Helper()
	for receive(t, phone.loop.ctx, phone.events) != event {
	}
}

func TestMultiDeviceHandover(t *testing.T) {
	dropDir := t.TempDir()
	loop := newLoopbackWithKeepalive(t, 25*time.Second, WithDropDir(dropDir))
	service := loop.svc
	desk := &fakeRemote{calls: make(chan string, 32)}
	service.SetRemote(desk, nil)
	service.SetRemoteState(true, true)
	first := loop.joinPhone(t, "one", "a")
	first.wait(t, 1, "a", "")
	second := loop.joinPhone(t, "two", "b")
	owner := first.wait(t, 2, "a", "")
	guest := second.wait(t, 2, "a", "")
	if !owner.IsController || guest.IsController || guest.ControllerName != "Phone a" || len(guest.Devices) != 2 || !guest.Devices[0].IsController || guest.Devices[1].IsController {
		t.Fatalf("owner=%+v guest=%+v", owner, guest)
	}
	devices := service.PhoneDevices()
	if len(devices) != 2 || !devices[0].Connected || !devices[1].Connected {
		t.Fatal(devices)
	}
	for _, phone := range []*controlPhone{first, second} {
		phone.expect(t, "apps")
	}
	if err := service.SendCaption(CaptionUpdate{Phase: "listening"}); err != nil {
		t.Fatal(err)
	}
	service.PublishClusterState(domain.ClusterStateSnapshot{Type: "cluster-state"})
	service.PublishClusterSwitch(domain.ClusterSwitchEvent{Type: "cluster-switch"})
	for _, phone := range []*controlPhone{first, second} {
		phone.expect(t, "caption:listening")
		phone.expect(t, "cluster-state")
		phone.expect(t, "cluster-switch")
	}
	if err := second.pcm.Send(make([]byte, 640)); err != nil {
		t.Fatal(err)
	}
	if err := second.file.SendText(`{"type":"file-start","id":"blocked","name":"bad.txt","size":1}`); err != nil {
		t.Fatal(err)
	}
	if err := second.input.SendText(`{"t":"m","dx":1,"dy":1}`); err != nil {
		t.Fatal(err)
	}
	second.send(t, `{"type":"mute-state","muted":true}`)
	for _, command := range []string{`{"type":"text","text":"blocked"}`, `{"type":"screen","action":"start"}`, `{"type":"switch-host","hostId":"other"}`} {
		second.send(t, command)
		second.expect(t, "not_controller")
	}
	start := time.Now()
	second.send(t, `{"type":"request-control"}`)
	request := second.wait(t, 2, "a", "b")
	if !request.IsRequester || request.PendingRequest.TotalMs != 3000 || request.PendingRequest.RemainingMs < 2900 || first.wait(t, 2, "a", "b").IsRequester {
		t.Fatal(request)
	}
	tick := second.wait(t, 2, "a", "b")
	if tick.PendingRequest.RemainingMs >= request.PendingRequest.RemainingMs {
		t.Fatal(tick)
	}
	if state := service.Snapshot(); state.Packets != 0 || state.Muted || state.ControllerDeviceID != "a" {
		t.Fatal(state)
	}
	if files, err := os.ReadDir(dropDir); err != nil || len(files) != 0 {
		t.Fatalf("observer staged files: %v (%v)", files, err)
	}
	if !second.wait(t, 2, "b", "").IsController || time.Since(start) < 3*time.Second || first.wait(t, 2, "b", "").IsController {
		t.Fatal("incorrect automatic transfer")
	}
	second.expect(t, "caption:listening")
	if call := receive(t, loop.ctx, desk.calls); call != "release" {
		t.Fatal(call)
	}
	if !service.Snapshot().Muted {
		t.Fatal("did not restore new controller mute state")
	}
	first.send(t, `{"type":"text","text":"blocked"}`)
	first.expect(t, "not_controller")
	second.send(t, `{"type":"text","text":"accepted"}`)
	if call := receive(t, loop.ctx, desk.calls); call != "accepted" {
		t.Fatal(call)
	}
}

func TestMultiDeviceChallengeIsolation(t *testing.T) {
	loop := newLoopback(t)
	public, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"one", "two"} {
		loop.send(t, signalMessage{Type: "ready", ClientID: id})
		loop.send(t, signalMessage{Type: "hello", ClientID: id, Seq: 7})
	}
	first, second := loop.readSignalType(t, "challenge"), loop.readSignalType(t, "challenge")
	if first.ClientID != "one" || second.ClientID != "two" || first.Challenge == second.Challenge {
		t.Fatal("challenges are not routed independently")
	}
	for _, challenge := range []signalMessage{first, second} {
		offer, err := newSender(t).pc.CreateOffer(nil)
		if err != nil {
			t.Fatal(err)
		}
		id := challenge.ClientID
		payload := signalProtocol + "\n" + challenge.Challenge + "\n" + id + "\nPhone\n" + offer.SDP
		loop.send(t, signalMessage{ClientID: id, Type: "offer", SDP: offer.SDP, DeviceID: id, DeviceName: "Phone", PublicKey: base64.StdEncoding.EncodeToString(public), Signature: base64.StdEncoding.EncodeToString(ed25519.Sign(private, []byte(payload)))})
		if reply := loop.readSignalType(t, "answer"); reply.ClientID != id {
			t.Fatalf("answer routed to %s", reply.ClientID)
		}
	}
}

func TestMultiDeviceCancelReplaceYieldAndDisconnect(t *testing.T) {
	loop := newLoopback(t)
	first := loop.joinPhone(t, "one", "a")
	first.wait(t, 1, "a", "")
	second := loop.joinPhone(t, "two", "b")
	second.wait(t, 2, "a", "")
	third := loop.joinPhone(t, "three", "c")
	third.wait(t, 3, "a", "")
	second.wait(t, 3, "a", "")
	second.send(t, `{"type":"request-control"}`)
	second.wait(t, 3, "a", "b")
	second.send(t, `{"type":"cancel-control-request"}`)
	second.wait(t, 3, "a", "")
	second.send(t, `{"type":"request-control"}`)
	second.wait(t, 3, "a", "b")
	third.send(t, `{"type":"request-control"}`)
	if second.wait(t, 3, "a", "c").IsRequester {
		t.Fatal("newest request did not replace previous one")
	}
	start := time.Now()
	first.send(t, `{"type":"yield-control"}`)
	third.wait(t, 3, "c", "")
	if time.Since(start) >= 3*time.Second {
		t.Fatal("yield waited for countdown")
	}
	second.send(t, `{"type":"request-control"}`)
	third.wait(t, 3, "c", "b")
	loop.send(t, signalMessage{ClientID: "three", Type: "control", Action: "reset"})
	second.wait(t, 2, "b", "")
	if err := loop.svc.KickDevice("b"); err != nil {
		t.Fatal(err)
	}
	if msg := loop.readSignalType(t, "access"); msg.Action != "kicked" || msg.ClientID != "two" {
		t.Fatal(msg)
	}
	first.wait(t, 1, "a", "")
	if state := loop.svc.Snapshot(); !state.Connected || state.ConnectedCount != 1 || state.ControllerDeviceID != "a" {
		t.Fatal(state)
	}
}

func TestControllerReconnectWithNewClientID(t *testing.T) {
	loop := newLoopback(t)
	loop.joinPhone(t, "old", "a").wait(t, 1, "a", "")
	observer := loop.joinPhone(t, "observer", "b")
	observer.wait(t, 2, "a", "")
	if err := loop.svc.SendCaption(CaptionUpdate{Phase: "listening"}); err != nil {
		t.Fatal(err)
	}
	replacement := loop.joinPhone(t, "new", "a")
	if !replacement.wait(t, 2, "a", "").IsController {
		t.Fatal("reconnected device lost control")
	}
	replacement.expect(t, "caption:listening")
	loop.send(t, signalMessage{ClientID: "old", Type: "control", Action: "reset"})
	if err := loop.svc.RemoveDevice("b"); err != nil {
		t.Fatal(err)
	}
	if msg := loop.readSignalType(t, "access"); msg.Action != "kicked" || msg.ClientID != "observer" {
		t.Fatal(msg)
	}
	replacement.wait(t, 1, "a", "")
}

func TestIdleReplayAndBusyDictation(t *testing.T) {
	loop := newLoopback(t)
	loop.svc.SetRemote(&fakeRemote{calls: make(chan string, 32)}, func(context.Context, domain.RemoteDictationAction) error { return domain.ErrBusy })
	loop.svc.SetRemoteState(true, true)
	if err := loop.svc.SendCaption(CaptionUpdate{Phase: "idle"}); err != nil {
		t.Fatal(err)
	}
	phone := loop.joinPhone(t, "one", "a")
	phone.wait(t, 1, "a", "")
	phone.expect(t, "caption:idle")
	if err := loop.svc.SendCaption(CaptionUpdate{Phase: "listening"}); err != nil {
		t.Fatal(err)
	}
	phone.expect(t, "caption:listening")
	phone.send(t, `{"type":"dictation","action":"start"}`)
	phone.expect(t, "caption:listening:rejected:start")
}
