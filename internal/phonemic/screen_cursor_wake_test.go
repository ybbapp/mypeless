package phonemic

import (
	"context"
	"encoding/json"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pion/webrtc/v4"
	"github.com/ybbapp/mypeless/internal/domain"
)

type cursorWakeFakeScreen struct {
	*fakeScreen
	mu             sync.Mutex
	cursorSep      bool
	cursorSepCalls []bool
	cursorCb       func(domain.ScreenCursorState)
	notifyFn       func(domain.ScreenStreamStatus)
	wakeCount      atomic.Int32
	focusPIDs      []int
	focusSwitched  bool
}

func (f *cursorWakeFakeScreen) Start(ctx context.Context, codec domain.ScreenCodec, sample func(domain.ScreenSample), notify func(domain.ScreenStreamStatus)) error {
	f.mu.Lock()
	sep := f.cursorSep
	wrapped := func(st domain.ScreenStreamStatus) {
		st.CursorSep = sep
		notify(st)
	}
	f.notifyFn = notify
	f.mu.Unlock()
	return f.fakeScreen.Start(ctx, codec, sample, wrapped)
}

func (f *cursorWakeFakeScreen) SetCursorSeparation(enabled bool) {
	f.mu.Lock()
	f.cursorSep = enabled
	f.cursorSepCalls = append(f.cursorSepCalls, enabled)
	f.status.CursorSep = enabled
	f.mu.Unlock()
}

func (f *cursorWakeFakeScreen) SetCursorCallback(fn func(domain.ScreenCursorState)) {
	f.mu.Lock()
	f.cursorCb = fn
	f.mu.Unlock()
}

func (f *cursorWakeFakeScreen) WakeDisplay() error {
	f.wakeCount.Add(1)
	return nil
}

func (f *cursorWakeFakeScreen) FocusAppDisplay(pid int) (bool, uint32, error) {
	f.mu.Lock()
	f.focusPIDs = append(f.focusPIDs, pid)
	switched := f.focusSwitched
	f.mu.Unlock()
	return switched, 2, nil
}

func (f *cursorWakeFakeScreen) emitCursor(state domain.ScreenCursorState) {
	f.mu.Lock()
	cb := f.cursorCb
	f.mu.Unlock()
	if cb != nil {
		cb(state)
	}
}

func TestCursorSeparationCompatAndProtocol(t *testing.T) {
	for _, tc := range []struct {
		name      string
		startJSON string
		wantSep   bool
	}{
		{name: "legacy_client_fallback", startJSON: `{"type":"screen","action":"start"}`, wantSep: false},
		{name: "separated_cursor_enabled", startJSON: `{"type":"screen","action":"start","cursorSep":true}`, wantSep: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			loop := newLoopback(t)
			base := &fakeScreen{keys: make(chan bool, 4)}
			base.permission.Store(true)
			fake := &cursorWakeFakeScreen{fakeScreen: base}
			loop.svc.SetScreenStreamer(fake)
			loop.svc.SetRemoteState(true, true)

			phone := newSender(t)
			if _, err := phone.pc.AddTransceiverFromKind(webrtc.RTPCodecTypeVideo, webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionRecvonly}); err != nil {
				t.Fatal(err)
			}

			type stateMsg struct {
				Type      string `json:"type"`
				Active    bool   `json:"active"`
				CursorSep bool   `json:"cursorSep"`
			}
			states := make(chan stateMsg, 16)
			cursors := make(chan screenCursorMessage, 8)
			phone.control.OnMessage(func(data webrtc.DataChannelMessage) {
				var peek struct {
					Type string `json:"type"`
				}
				if json.Unmarshal(data.Data, &peek) != nil {
					return
				}
				switch peek.Type {
				case "screen-state":
					var m stateMsg
					if json.Unmarshal(data.Data, &m) == nil {
						states <- m
					}
				case "screen-cursor":
					var m screenCursorMessage
					if json.Unmarshal(data.Data, &m) == nil {
						cursors <- m
					}
				}
			})

			loop.send(t, signalMessage{Type: "ready"})
			loop.negotiate(t, phone)
			// Initial inactive state.
			receive(t, loop.ctx, states)

			if err := phone.control.SendText(tc.startJSON); err != nil {
				t.Fatal(err)
			}
			st := receive(t, loop.ctx, states)
			if !st.Active || st.CursorSep != tc.wantSep {
				t.Fatalf("got screen-state %+v, want active=true cursorSep=%v", st, tc.wantSep)
			}
			if fake.wakeCount.Load() == 0 {
				t.Fatal("expected WakeDisplay to be triggered on screen start")
			}

			// Simulate a mid-stream tier change notification keeping cursorSep consistent.
			fake.mu.Lock()
			notifyFn := fake.notifyFn
			fake.mu.Unlock()
			if notifyFn != nil {
				notifyFn(domain.ScreenStreamStatus{
					Active:    true,
					Codec:     domain.ScreenCodecHEVC,
					Width:     1280,
					Height:    720,
					FPS:       30,
					Tier:      1,
					CursorSep: tc.wantSep,
				})
				mid := receive(t, loop.ctx, states)
				if !mid.Active || mid.CursorSep != tc.wantSep {
					t.Fatalf("after tier change got screen-state %+v, want active=true cursorSep=%v", mid, tc.wantSep)
				}
			}

			fake.emitCursor(domain.ScreenCursorState{
				DisplayID: 1,
				X:         0.25,
				Y:         0.75,
				Visible:   true,
				Shape:     "weird-custom",
				Lens:      &domain.ScreenCursorLens{SrcX: 0.1, SrcY: 0.2, SrcW: 0.4, SrcH: 0.4, DstX: 0.2, DstY: 0.2, DstW: 0.6, DstH: 0.6},
			})
			cur := receive(t, loop.ctx, cursors)
			if cur.Type != "screen-cursor" || cur.DisplayID != 1 || cur.X != 0.25 || cur.Y != 0.75 || !cur.Visible || cur.Shape != domain.ScreenCursorArrow || cur.Lens == nil || cur.Lens.DstW != 0.6 {
				t.Fatalf("unexpected screen-cursor: %+v", cur)
			}

			// Stop must reset cursor separation to false for future legacy clients.
			if err := phone.control.SendText(`{"type":"screen","action":"stop"}`); err != nil {
				t.Fatal(err)
			}
			receive(t, loop.ctx, states)
			fake.mu.Lock()
			sepAfterStop := fake.cursorSep
			cbAfterStop := fake.cursorCb != nil
			fake.mu.Unlock()
			if sepAfterStop || cbAfterStop {
				t.Fatalf("expected cursor separation cleared on stop, sep=%v cb=%v", sepAfterStop, cbAfterStop)
			}
		})
	}
}

func TestActivateAppFollowsDisplayAndWakes(t *testing.T) {
	loop := newLoopback(t)
	base := &fakeScreen{keys: make(chan bool, 4)}
	base.permission.Store(true)
	fake := &cursorWakeFakeScreen{fakeScreen: base, focusSwitched: true}
	desk := &fakeRemote{calls: make(chan string, 16), resume: make(chan struct{})}
	loop.svc.SetRemote(desk, nil)
	loop.svc.SetScreenStreamer(fake)
	loop.svc.SetRemoteState(true, true)

	phone := newSender(t)
	if _, err := phone.pc.AddTransceiverFromKind(webrtc.RTPCodecTypeVideo, webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionRecvonly}); err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{}, 1)
	phone.control.OnMessage(func(data webrtc.DataChannelMessage) {
		var msg struct {
			Type   string `json:"type"`
			Active bool   `json:"active"`
		}
		if json.Unmarshal(data.Data, &msg) == nil && msg.Type == "screen-state" && msg.Active {
			select {
			case started <- struct{}{}:
			default:
			}
		}
	})
	loop.send(t, signalMessage{Type: "ready"})
	loop.negotiate(t, phone)
	waitState(t, loop.ctx, loop.svc, func(st domain.PhoneMicState) bool { return st.Control })
	if err := phone.control.SendText(`{"type":"screen","action":"start"}`); err != nil {
		t.Fatal(err)
	}
	receive(t, loop.ctx, started)
	wakesBefore := fake.wakeCount.Load()

	if err := phone.control.SendText(`{"type":"activate-app","pid":42,"bundleId":"com.example.editor"}`); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		fake.mu.Lock()
		n := len(fake.focusPIDs)
		var pid int
		if n > 0 {
			pid = fake.focusPIDs[0]
		}
		fake.mu.Unlock()
		if n > 0 && pid == 42 && fake.wakeCount.Load() > wakesBefore {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("expected activate-app to trigger FocusAppDisplay(42) and WakeDisplay")
}

func TestScreenCursorParseValidation(t *testing.T) {
	msg, ok := parseControl([]byte(`{"type":"screen","action":"start","cursorSep":true}`))
	if !ok || !msg.HasCursorSep || !msg.CursorSep {
		t.Fatalf("expected cursorSep=true parsed, got ok=%v msg=%+v", ok, msg)
	}
	msg, ok = parseControl([]byte(`{"type":"screen","action":"start"}`))
	if !ok || msg.HasCursorSep || msg.CursorSep {
		t.Fatalf("expected legacy start without cursorSep to default false, got ok=%v msg=%+v", ok, msg)
	}
	if _, ok := parseControl([]byte(`{"type":"screen","action":"start","cursorSep":"yes"}`)); ok {
		t.Fatal("expected non-bool cursorSep to be rejected")
	}
	_ = context.Background()
}

type orderedWakeScreen struct {
	*fakeScreen
	mu     sync.Mutex
	events []string
}

func (f *orderedWakeScreen) WakeDisplay() error {
	time.Sleep(15 * time.Millisecond)
	f.mu.Lock()
	f.events = append(f.events, "wake")
	f.mu.Unlock()
	return nil
}

func (f *orderedWakeScreen) Start(ctx context.Context, codec domain.ScreenCodec, sample func(domain.ScreenSample), notify func(domain.ScreenStreamStatus)) error {
	f.mu.Lock()
	f.events = append(f.events, "start")
	f.mu.Unlock()
	return f.fakeScreen.Start(ctx, codec, sample, notify)
}

func TestScreenStartWakesSynchronouslyBeforeStart(t *testing.T) {
	loop := newLoopback(t)
	base := &fakeScreen{keys: make(chan bool, 4)}
	base.permission.Store(true)
	fake := &orderedWakeScreen{fakeScreen: base}
	loop.svc.SetScreenStreamer(fake)
	loop.svc.SetRemoteState(true, true)

	phone := newSender(t)
	if _, err := phone.pc.AddTransceiverFromKind(webrtc.RTPCodecTypeVideo, webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionRecvonly}); err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{}, 1)
	phone.control.OnMessage(func(data webrtc.DataChannelMessage) {
		var msg struct {
			Type   string `json:"type"`
			Active bool   `json:"active"`
		}
		if json.Unmarshal(data.Data, &msg) == nil && msg.Type == "screen-state" && msg.Active {
			select {
			case started <- struct{}{}:
			default:
			}
		}
	})
	loop.send(t, signalMessage{Type: "ready"})
	loop.negotiate(t, phone)
	waitState(t, loop.ctx, loop.svc, func(st domain.PhoneMicState) bool { return st.Control })
	if err := phone.control.SendText(`{"type":"screen","action":"start"}`); err != nil {
		t.Fatal(err)
	}
	receive(t, loop.ctx, started)
	fake.mu.Lock()
	got := append([]string(nil), fake.events...)
	fake.mu.Unlock()
	if len(got) < 2 || got[0] != "wake" || got[1] != "start" {
		t.Fatalf("expected WakeDisplay synchronously before Start, got order %v", got)
	}
}
