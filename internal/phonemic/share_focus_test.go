package phonemic

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/pion/webrtc/v4"
	"github.com/ybbapp/mypeless/internal/domain"
)

const testShareBatch = "163abe3e-118f-4000-9000-123456789abc"

type focusRecorder struct {
	*fakeRemote
	inputs chan string
}

func (f *focusRecorder) CaptureShareFocus(context.Context) (domain.ShareFocus, error) { return f, nil }

func (f *focusRecorder) Close() {}

func (f *focusRecorder) Send(_ context.Context, text, path, mime string, authorized func() bool) error {
	if !authorized() {
		return errors.New("lost permission")
	}
	f.inputs <- text + path
	return nil
}

func TestShareFocusOrderedText(t *testing.T) {
	loop := newLoopbackWithKeepalive(t, 25*time.Second)
	f := &focusRecorder{&fakeRemote{calls: make(chan string, 16), resume: make(chan struct{})}, make(chan string, 4)}
	loop.svc.SetRemote(f, nil)
	loop.svc.SetRemoteState(true, true)
	phone := newSender(t)
	results := make(chan shareReceipt, 4)
	phone.control.OnMessage(func(msg webrtc.DataChannelMessage) {
		var r shareReceipt
		if json.Unmarshal(msg.Data, &r) == nil && r.Type == "share-result" {
			results <- r
		}
	})
	loop.send(t, signalMessage{Type: "ready"})
	loop.negotiate(t, phone)
	waitState(t, loop.ctx, loop.svc, func(s domain.PhoneMicState) bool { return s.Connected && s.Control })
	send := func(id string, i int) {
		frame := fmt.Sprintf(`{"type":"share-text","batchId":%q,"id":%q,"index":%d,"count":2,"text":"x\n"}`, testShareBatch, id, i)
		if err := phone.control.SendText(frame); err != nil {
			t.Fatal(err)
		}
	}
	send("bad", 1)
	if receive(t, loop.ctx, results).OK {
		t.Fatal("out of order accepted")
	}
	send("good", 0)
	send("good", 1)
	r := receive(t, loop.ctx, results)
	if !r.OK || receive(t, loop.ctx, f.inputs) != "x\nx\n" {
		t.Fatal(r)
	}
	send("good", 1)
	if receive(t, loop.ctx, results) != r || len(f.inputs) != 0 {
		t.Fatal("duplicate injection")
	}
}
