package phonemic

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/pion/webrtc/v4"
	qrcode "github.com/skip2/go-qrcode"

	"github.com/ybbapp/mypeless/internal/buildinfo"
	"github.com/ybbapp/mypeless/internal/domain"
)

const testCode = "0123456789abcdef0123456789abcdef"

func TestSignalingProxyFallback(t *testing.T) {
	if os.Getenv("MYPELESS_PROXY_TEST_CHILD") == "" {
		t.Setenv("MYPELESS_PROXY_TEST_CHILD", "1")
		t.Setenv("HTTP_PROXY", "http://127.0.0.1:1")
		t.Setenv("HTTPS_PROXY", os.Getenv("HTTP_PROXY"))
		t.Setenv("NO_PROXY", "")
		t.Setenv("no_proxy", "")
		output, err := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestSignalingProxyFallback$").CombinedOutput()
		if err != nil {
			t.Fatalf("isolated proxy environment: %v\n%s", err, output)
		}
		return
	}
	server := httptest.NewTLSServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		conn, err := websocket.Accept(writer, request, &websocket.AcceptOptions{Subprotocols: []string{signalProtocol}})
		if err == nil {
			defer conn.CloseNow()
			_, _, _ = conn.Read(request.Context())
		}
	}))
	defer server.Close()
	transport := server.Client().Transport.(*http.Transport).Clone()
	transport.Proxy = http.ProxyFromEnvironment
	attempts := make(chan string, 4)
	transport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		attempts <- address
		if address != "example.com:443" {
			return nil, errors.New("proxy unavailable")
		}
		return new(net.Dialer).DialContext(ctx, network, server.Listener.Addr().String())
	}
	original := http.DefaultTransport
	http.DefaultTransport = transport
	defer func() { http.DefaultTransport = original }()
	svc := NewService(WithBaseURL("https://example.com"), WithMachineID(testMachineID))
	defer svc.Close()
	if err := svc.Connect(""); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	for _, want := range []string{"127.0.0.1:1", "example.com:443"} {
		if got := receive(t, ctx, attempts); got != want {
			t.Fatalf("dialed %q, want %q", got, want)
		}
	}
	waitState(t, ctx, svc, func(state domain.PhoneMicState) bool { return state.Waiting })
}

func TestPairingCredentials(t *testing.T) {
	invite, signal, err := pairingURLs(buildinfo.StreamURL, testCode)
	if err != nil {
		t.Fatal(err)
	}
	link, fragment := parseInvite(t, invite)
	ws, err := url.Parse(signal)
	if err != nil || link.Scheme != "https" || link.Host != "mypeless.ybbapp.com" || link.Path != "/m" ||
		link.RawQuery != "" || link.Fragment != testCode || fragment != testCode || ws.Scheme != "wss" || ws.Host != link.Host ||
		ws.Path != "/api/room/"+roomFor(testCode)+"/ws" || ws.RawQuery != "role=receiver" || strings.Contains(signal, testCode) {
		t.Fatal("pairing code escaped the fragment or signaling protocol changed")
	}
	for _, code := range []string{"", "a1b2c3d4", strings.ToUpper(testCode), strings.Repeat("x", 32)} {
		if _, _, err := pairingURLs(buildinfo.StreamURL, code); err == nil {
			t.Fatal("accepted invalid pairing code")
		}
	}
}

func TestPairingBaseURLOverrides(t *testing.T) {
	t.Setenv("MYPELESS_STREAM_URL", "http://localhost:1234/test")
	svc := NewService()
	t.Cleanup(svc.Close)
	if svc.base != "http://localhost:1234/test" {
		t.Fatal("environment override was ignored")
	}
	override := NewService(WithBaseURL("http://localhost:2345/prefix/"))
	t.Cleanup(override.Close)
	invite, signal, err := pairingURLs(override.base, testCode)
	if err != nil {
		t.Fatal(err)
	}
	link, fragment := parseInvite(t, invite)
	ws, err := url.Parse(signal)
	if err != nil || link.Host != "localhost:2345" || link.Path != "/prefix/m" ||
		ws.Scheme != "ws" || ws.Path != "/prefix/api/room/"+roomFor(fragment)+"/ws" {
		t.Fatal("explicit base URL did not override the environment")
	}
}

func parseInvite(t *testing.T, invite string) (*url.URL, string) {
	t.Helper()
	link, err := url.Parse(invite)
	if err != nil {
		t.Fatal("invalid invite")
	}
	return link, strings.TrimPrefix(link.Fragment, "id=")
}

func receive[T any](t *testing.T, ctx context.Context, ch <-chan T) T {
	t.Helper()
	select {
	case v, ok := <-ch:
		if !ok {
			t.Fatal("channel closed early")
		}
		return v
	case <-ctx.Done():
		t.Fatal(ctx.Err())
		var zero T
		return zero
	}
}

func waitState(t *testing.T, ctx context.Context, s *Service, check func(domain.PhoneMicState) bool) domain.PhoneMicState {
	t.Helper()
	events := s.Watch(ctx)
	for {
		state := s.Snapshot()
		if check(state) {
			return state
		}
		select {
		case <-events:
		case <-ctx.Done():
			t.Fatalf("timed out waiting on phone state (waiting=%v connected=%v route=%q packets=%d error=%q)",
				state.Waiting, state.Connected, state.Route, state.Packets, state.ErrorKey)
		}
	}
}

type testSignalSocket struct {
	conn   *websocket.Conn
	resume bool
}

type loopback struct {
	ctx     context.Context
	svc     *Service
	ws      *websocket.Conn
	sockets <-chan testSignalSocket
}

func newLoopback(t *testing.T) *loopback {
	t.Helper()
	return newLoopbackWithKeepalive(t, 25*time.Second)
}

func newLoopbackWithKeepalive(t *testing.T, interval time.Duration, opts ...Option) *loopback {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	t.Cleanup(cancel)
	sockets := make(chan testSignalSocket, 4)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		protocol, code, _ := strings.Cut(r.Header.Get("Sec-WebSocket-Protocol"), ",")
		code = strings.TrimSpace(code)
		if protocol != signalProtocol || len(code) != 32 || strings.Contains(r.URL.String(), code) || r.URL.Path != "/api/room/"+roomFor(code)+"/ws" ||
			r.URL.Query().Get("role") != "receiver" || r.Header.Get("Origin") != "" {
			http.Error(w, "invalid native receiver request", http.StatusBadRequest)
			return
		}
		ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{signalProtocol}})
		if err == nil {
			select {
			case sockets <- testSignalSocket{conn: ws, resume: r.URL.Query().Get("resume") == "1"}:
			case <-ctx.Done():
				_ = ws.CloseNow()
			}
		}
	}))
	t.Cleanup(server.Close)
	svc := NewService(append([]Option{WithBaseURL(server.URL), WithMachineID(testMachineID)}, opts...)...)
	svc.keepaliveInterval = interval
	svc.hostInfo = func() (string, []string) { return "elm.local", []string{"10.1.2.3", "192.168.1.10"} }
	t.Cleanup(svc.Close)
	if err := svc.Connect(""); err != nil {
		t.Fatal(err)
	}
	ws := receive(t, ctx, sockets).conn
	t.Cleanup(func() { _ = ws.CloseNow() })
	waitState(t, ctx, svc, func(s domain.PhoneMicState) bool { return s.Waiting })
	return &loopback{ctx: ctx, svc: svc, ws: ws, sockets: sockets}
}

type sender struct {
	pc         *webrtc.PeerConnection
	pcm        *webrtc.DataChannel
	control    *webrtc.DataChannel
	candidates chan webrtc.ICECandidateInit
}

func newSender(t *testing.T) *sender {
	t.Helper()
	pc, err := lanPeerConnection()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pc.Close() })
	ordered, retransmits := false, uint16(0)
	pcm, err := pc.CreateDataChannel("pcm16", &webrtc.DataChannelInit{Ordered: &ordered, MaxRetransmits: &retransmits})
	if err != nil {
		t.Fatal(err)
	}
	control, err := pc.CreateDataChannel("control", nil)
	if err != nil {
		t.Fatal(err)
	}
	out := &sender{pc: pc, pcm: pcm, control: control, candidates: make(chan webrtc.ICECandidateInit, 64)}
	pc.OnICECandidate(func(c *webrtc.ICECandidate) {
		if c != nil {
			out.candidates <- c.ToJSON()
		}
	})
	return out
}

func (l *loopback) send(t *testing.T, msg signalMessage) {
	t.Helper()
	if err := wsjson.Write(l.ctx, l.ws, msg); err != nil {
		t.Fatal(err)
	}
}

func (l *loopback) negotiate(t *testing.T, phone *sender) {
	l.negotiateAs(t, phone, signalMessage{})
}

func (l *loopback) negotiateAs(t *testing.T, phone *sender, identity signalMessage) {
	t.Helper()
	offer, err := phone.pc.CreateOffer(nil)
	if err != nil {
		t.Fatal(err)
	}
	gathered := webrtc.GatheringCompletePromise(phone.pc)
	if err := phone.pc.SetLocalDescription(offer); err != nil {
		t.Fatal(err)
	}
	select {
	case <-gathered:
	case <-l.ctx.Done():
		t.Fatal("sender ICE gathering timed out")
	}
	// Both peers run on this host. Restrict both directions to the same
	// loopback address so ICE cannot nominate a VPN or inactive interface.
	const loopbackAddress = "127.0.0.1"
	sent := false
	for len(phone.candidates) > 0 {
		candidate := <-phone.candidates
		if address, ok := candidateAddress(candidate.Candidate); !ok || address != loopbackAddress {
			continue
		}
		sent = true
		for line := range strings.SplitSeq(offer.SDP, "\n") {
			if frag, ok := strings.CutPrefix(strings.TrimSuffix(line, "\r"), "a=ice-ufrag:"); ok {
				candidate.UsernameFragment = &frag
				break
			}
		}
		// Trickle before the offer to cover buffering.
		l.send(t, signalMessage{ClientID: identity.ClientID, Type: "candidate", Candidate: &candidate})
	}
	if !sent {
		t.Fatal("missing loopback candidate")
	}
	identity.Type, identity.SDP = "offer", offer.SDP
	l.send(t, identity)
	answered := false
	for {
		var msg signalMessage
		if err := wsjson.Read(l.ctx, l.ws, &msg); err != nil {
			t.Fatal(err)
		}
		if msg.ClientID != identity.ClientID {
			continue
		}
		if msg.Type == "answer" {
			answered = true
			if err := phone.pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeAnswer, SDP: msg.SDP}); err != nil {
				t.Fatal(err)
			}
		}
		if answered && msg.Type == "candidate" {
			address, _ := candidateAddress(msg.Candidate.Candidate)
			if address != loopbackAddress {
				continue
			}
			if err := phone.pc.AddICECandidate(*msg.Candidate); err != nil {
				t.Fatal(err)
			}
			return
		}
	}
}

func TestSendCaption(t *testing.T) {
	loop := newLoopback(t)
	tail := strings.Repeat("字", captionRunes-1) + "📝"
	initial := CaptionUpdate{Type: "ignored", Phase: "listening", Mode: "ptt", PartialText: "discarded" + tail, AIModel: "chat", AIProvider: "local", STTModel: "Apple Speech", AutoPolish: true}
	if err := loop.svc.SendCaption(initial); err != nil {
		t.Fatalf("send without an open control channel: %v", err)
	}
	phone := newSender(t)
	messages := make(chan string, 4)
	phone.control.OnMessage(func(msg webrtc.DataChannelMessage) {
		if msg.IsString && strings.HasPrefix(string(msg.Data), `{"type":"caption"`) {
			messages <- string(msg.Data)
		}
	})
	loop.send(t, signalMessage{Type: "ready"})
	loop.negotiate(t, phone)
	want := `{"type":"caption","phase":"listening","mode":"ptt","partialText":"` + tail + `","aiModel":"chat","aiProvider":"local","sttModel":"Apple Speech","autoPolish":true,"canSkipPolish":false}`
	if msg := receive(t, loop.ctx, messages); msg != want {
		t.Fatalf("incorrect caption replay (length %d)", len(msg))
	}
	if err := loop.svc.SendCaption(CaptionUpdate{Phase: "polishing", PartialText: "raw", PolishedText: "discarded" + tail}); err != nil {
		t.Fatal(err)
	}
	initialReplay := want
	want = `{"type":"caption","phase":"polishing","partialText":"raw","polishedText":"` + tail + `","canSkipPolish":false}`
	msg := receive(t, loop.ctx, messages)
	for msg == initialReplay {
		msg = receive(t, loop.ctx, messages)
	}
	if msg != want {
		t.Fatalf("incorrect streamed caption (length %d)", len(msg))
	}
	if err := loop.svc.SendCaption(CaptionUpdate{Phase: "idle"}); err != nil {
		t.Fatal(err)
	}
	if msg := receive(t, loop.ctx, messages); msg != `{"type":"caption","phase":"idle","canSkipPolish":false}` {
		t.Fatalf("incorrect idle caption: %s", msg)
	}
}

func TestCaptionUpdatePreparedChunksBackwardCompat(t *testing.T) {
	// Zero values are omitted so legacy clients see unchanged payloads.
	base, err := json.Marshal(CaptionUpdate{Type: "caption", Phase: "listening"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(base), "preparedChunks") || strings.Contains(string(base), "preparedChunkPulse") {
		t.Fatalf("zero prepared fields must be omitted, got %s", base)
	}

	// Non-zero values round-trip cleanly.
	withDots := CaptionUpdate{
		Type:               "caption",
		Phase:              "listening",
		PreparedChunks:     3,
		PreparedChunkPulse: 5,
	}
	data, err := json.Marshal(withDots)
	if err != nil {
		t.Fatal(err)
	}
	var decoded CaptionUpdate
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.PreparedChunks != 3 || decoded.PreparedChunkPulse != 5 {
		t.Fatalf("round-trip mismatch: %+v", decoded)
	}

	// Decoding legacy JSON lacking the new fields succeeds with zero defaults.
	var legacy CaptionUpdate
	if err := json.Unmarshal([]byte(`{"type":"caption","phase":"listening","partialText":"你好","canSkipPolish":false}`), &legacy); err != nil {
		t.Fatal(err)
	}
	if legacy.Phase != "listening" || legacy.PartialText != "你好" || legacy.PreparedChunks != 0 || legacy.PreparedChunkPulse != 0 {
		t.Fatalf("unexpected legacy decode: %+v", legacy)
	}
}

func TestPhoneMicPairingPCMAndControl(t *testing.T) {
	l := newLoopback(t)
	phone := newSender(t)
	control := phone.control
	hostMessages := make(chan hostInfoMessage, 1)
	control.OnMessage(func(msg webrtc.DataChannelMessage) {
		switch string(msg.Data) {
		case `{"type":"mute","muted":true}`:
			_ = control.SendText(`{"type":"mute-state","muted":true}`)
		case `{"type":"mute","muted":false}`:
			_ = control.SendText(`{"type":"mute-state","muted":false}`)
		default:
			var info hostInfoMessage
			if msg.IsString && json.Unmarshal(msg.Data, &info) == nil && info.Type == "host-info" {
				hostMessages <- info
			}
		}
	})
	wantIPs := []string{"10.1.2.3", "192.168.1.10"}
	waiting := l.svc.Snapshot()
	if waiting.HostName != "elm.local" || !slices.Equal(waiting.LocalIPs, wantIPs) {
		t.Fatalf("waiting host info: %q %v", waiting.HostName, waiting.LocalIPs)
	}
	waiting.LocalIPs[0] = "8.8.8.8"
	devices := l.svc.WatchDevices(l.ctx)
	l.send(t, signalMessage{Type: "ready"})
	l.negotiate(t, phone)
	state := waitState(t, l.ctx, l.svc, func(s domain.PhoneMicState) bool { return s.Connected && s.Control })
	if state.HostName != "elm.local" || !slices.Equal(state.LocalIPs, wantIPs) {
		t.Fatalf("connected host info: %q %v", state.HostName, state.LocalIPs)
	}
	l.svc.mu.Lock()
	current := l.svc.room.controller
	l.svc.mu.Unlock()
	localIP, _ := selectedIPs(current.pc)
	if info := receive(t, l.ctx, hostMessages); info.HostName != state.HostName || !slices.Equal(info.LocalIPs, state.LocalIPs) || info.ConnectedIP != localIP || localIP == "" {
		t.Fatalf("control host info: %+v", info)
	}
	current.hostMu.Lock()
	current.lastHostIP = "192.0.2.1"
	current.hostMu.Unlock()
	if update := receive(t, l.ctx, hostMessages); update.ConnectedIP != localIP || !slices.Equal(update.LocalIPs, wantIPs) {
		t.Fatalf("route refresh: %+v", update)
	}
	if state.Route != "lan" || !lanAddress(state.PeerIP) {
		t.Fatal("connected without a verified LAN route")
	}
	receive(t, l.ctx, devices)

	local := &fakeLocal{devices: []domain.AudioDevice{{ID: "eqMac", Virtual: true, Default: true}}}
	router := NewRouterRecorder(local, l.svc)
	levels, err := NewRouterLevelMonitor(&fakeLocalMonitor{deviceLister: local}, l.svc).Start(l.ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := router.Start(l.ctx, domain.RecordingOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := router.Start(l.ctx, domain.RecordingOptions{}); !errors.Is(err, domain.ErrBusy) {
		t.Fatalf("second Start error = %v", err)
	}
	if err := phone.pcm.Send([]byte{1, 2, 3}); err != nil {
		t.Fatal(err)
	}
	frame := make([]byte, 640)
	expected := make([]float32, 320)
	for i := range expected {
		sample := int16(-32768 + 193*i)
		binary.LittleEndian.PutUint16(frame[2*i:], uint16(sample))
		expected[i] = float32(sample) / 32768
	}
	if err := phone.pcm.Send(frame); err != nil {
		t.Fatal(err)
	}
	chunk := receive(t, l.ctx, router.Samples())
	if chunk.Format != pcmFormat || chunk.Offset != 0 || !slices.Equal(chunk.Samples, expected) {
		t.Fatal("incorrect PCM preview")
	}
	if rms := receive(t, l.ctx, router.LevelsChannel()); rms < 0.5 || rms > 0.6 {
		t.Fatalf("incorrect recording RMS %g", rms)
	}
	if rms := receive(t, l.ctx, levels); rms < 0.5 || rms > 0.6 {
		t.Fatalf("incorrect monitor RMS %g", rms)
	}
	// Short even-length frames follow the same path as the standard 640 bytes.
	if err := phone.pcm.Send(frame[:4]); err != nil {
		t.Fatal(err)
	}
	chunk = receive(t, l.ctx, router.Samples())
	if chunk.Offset != 20*time.Millisecond || !slices.Equal(chunk.Samples, expected[:2]) {
		t.Fatal("incorrect short frame")
	}
	buf, err := router.Stop(l.ctx)
	if err != nil || buf.Format != pcmFormat || buf.Duration != 322*samplePeriod ||
		!slices.Equal(buf.Samples, append(expected, expected[:2]...)) {
		t.Fatalf("incorrect recording: %+v %d samples %v", buf.Format, len(buf.Samples), err)
	}

	if err := l.svc.SetMuted(true); err != nil {
		t.Fatal(err)
	}
	waitState(t, l.ctx, l.svc, func(s domain.PhoneMicState) bool { return s.Muted && s.Level == 0 })
	if err := l.svc.SetMuted(false); err != nil {
		t.Fatal(err)
	}
	waitState(t, l.ctx, l.svc, func(s domain.PhoneMicState) bool { return !s.Muted })

	if err := router.Start(l.ctx, domain.RecordingOptions{DeviceID: DeviceID, MaxDuration: 100 * time.Millisecond}); err != nil {
		t.Fatal(err)
	}
	chunks := router.Samples()
	if err := phone.pcm.Send(frame); err != nil {
		t.Fatal(err)
	}
	receive(t, l.ctx, chunks)
	select {
	case _, open := <-chunks:
		if open || router.IsRecording() {
			t.Fatal("duration limit did not end recording")
		}
	case <-l.ctx.Done():
		t.Fatal("recording exceeded duration limit")
	}
	if buf, err := router.Stop(l.ctx); err != nil || len(buf.Samples) != 320 {
		t.Fatalf("timed recording = %d samples, %v", len(buf.Samples), err)
	}

	l.send(t, signalMessage{Type: "control", Action: "reset"})
	waitState(t, l.ctx, l.svc, func(s domain.PhoneMicState) bool { return s.Waiting && !s.Connected })
	receive(t, l.ctx, devices)
	for range levels {
	}
	// The same WebSocket accepts a new peer after the sender returns.
	phone = newSender(t)
	l.send(t, signalMessage{Type: "ready"})
	l.negotiate(t, phone)
	waitState(t, l.ctx, l.svc, func(s domain.PhoneMicState) bool { return s.Connected })
	l.send(t, signalMessage{Type: "control", Action: "reset"})
	waitState(t, l.ctx, l.svc, func(s domain.PhoneMicState) bool { return s.Waiting && !s.Connected })
}

func (l *loopback) readSignalType(t *testing.T, typ string) signalMessage {
	t.Helper()
	for {
		var msg signalMessage
		if err := wsjson.Read(l.ctx, l.ws, &msg); err != nil {
			t.Fatal(err)
		}
		if msg.Type == typ {
			return msg
		}
	}
}

func TestSignalingReconnectKeepsRecording(t *testing.T) {
	l := newLoopbackWithKeepalive(t, 100*time.Millisecond)
	phone := newSender(t)
	l.send(t, signalMessage{Type: "ready"})
	l.negotiate(t, phone)
	waitState(t, l.ctx, l.svc, func(s domain.PhoneMicState) bool { return s.Connected })
	devices := l.svc.WatchDevices(l.ctx)

	// Send live PCM throughout the signaling outage and reconnection.
	const level = float32(.25)
	frame := make([]byte, 640)
	for i := 0; i < len(frame); i += 2 {
		binary.LittleEndian.PutUint16(frame[i:], uint16(32768*level))
	}
	if err := l.svc.Start(l.ctx, domain.RecordingOptions{DeviceID: DeviceID}); err != nil {
		t.Fatal(err)
	}
	pcmCtx, stopPCM := context.WithCancel(l.ctx)
	pcmDone := make(chan error, 1)
	t.Cleanup(stopPCM)
	go func() {
		ticker := time.NewTicker(20 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-pcmCtx.Done():
				pcmDone <- nil
				return
			case <-ticker.C:
				if err := phone.pcm.Send(frame); err != nil {
					pcmDone <- err
					return
				}
			}
		}
	}()
	before := waitState(t, l.ctx, l.svc, func(s domain.PhoneMicState) bool { return s.Packets >= 3 })
	l.readSignalType(t, "keepalive")
	l.send(t, signalMessage{Type: "keepalive"})
	l.send(t, signalMessage{Type: "left"})
	l.send(t, signalMessage{Type: "ready"})
	waitState(t, l.ctx, l.svc, func(s domain.PhoneMicState) bool { return s.Packets >= before.Packets+5 })
	if err := l.ws.CloseNow(); err != nil {
		t.Fatal(err)
	}

	during := waitState(t, l.ctx, l.svc, func(s domain.PhoneMicState) bool { return s.Packets >= before.Packets+10 })
	if !during.Connected || !l.svc.IsRecording() || during.ErrorKey != "" {
		t.Fatal("signaling loss interrupted the recording")
	}
	select {
	case <-l.sockets:
		t.Fatal("signaling retried before the initial backoff elapsed")
	default:
	}
	resumed := receive(t, l.ctx, l.sockets)
	l.ws = resumed.conn
	t.Cleanup(func() { _ = resumed.conn.CloseNow() })
	if !resumed.resume {
		t.Fatal("reconnect omitted resume=1")
	}
	l.readSignalType(t, "keepalive")
	l.send(t, signalMessage{Type: "keepalive"})
	after := waitState(t, l.ctx, l.svc, func(s domain.PhoneMicState) bool { return s.Packets >= during.Packets+8 })
	if !after.Connected || !l.svc.IsRecording() {
		t.Fatal("reconnecting interrupted the recording")
	}
	select {
	case <-devices:
		t.Fatal("signaling or a transient left/ready changed device availability")
	default:
	}

	stopPCM()
	if err := receive(t, l.ctx, pcmDone); err != nil {
		t.Fatal(err)
	}
	l.send(t, signalMessage{Type: "control", Action: "reset"})
	waitState(t, l.ctx, l.svc, func(s domain.PhoneMicState) bool { return s.Waiting && !s.Connected })
	receive(t, l.ctx, devices)
	buf, err := l.svc.Stop(l.ctx)
	if err != nil || buf.Format != pcmFormat || len(buf.Samples) < int(after.Packets)*320 {
		t.Fatalf("incomplete recording: %d samples, %v", len(buf.Samples), err)
	}
	for _, sample := range buf.Samples {
		if sample != level {
			t.Fatalf("unexpected PCM sample %v", sample)
		}
	}

	// Replacing and explicitly disconnecting a room both notify the old phone.
	if err := l.svc.Connect(testCode); err != nil {
		t.Fatal(err)
	}
	if got := l.readSignalType(t, "control"); got.Action != "reset" {
		t.Fatalf("room replacement sent %q", got.Action)
	}
	replacement := receive(t, l.ctx, l.sockets)
	l.ws = replacement.conn
	t.Cleanup(func() { _ = replacement.conn.CloseNow() })
	if replacement.resume {
		t.Fatal("new room was opened in resume mode")
	}
	waitState(t, l.ctx, l.svc, func(s domain.PhoneMicState) bool { return s.Waiting })
	l.svc.Disconnect()
	if got := l.readSignalType(t, "control"); got.Action != "reset" {
		t.Fatalf("disconnect sent %q", got.Action)
	}
}

func TestSignalingReplacedEndsRoom(t *testing.T) {
	l := newLoopback(t)
	l.svc.mu.Lock()
	room := l.svc.room
	l.svc.mu.Unlock()
	if err := l.ws.Close(replacedStatus, "replaced"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-room.done:
	case <-l.ctx.Done():
		t.Fatal("replaced signaling room did not shut down")
	}
	state := l.svc.Snapshot()
	if state.ErrorKey != "phoneMic.signalError" || state.Connected || state.Waiting || state.Opening {
		t.Fatalf("unexpected state after signaling replacement: error=%q", state.ErrorKey)
	}
}

type fakeLocalMonitor struct {
	deviceLister
	LevelMonitor
}

type fakeLocal struct {
	domain.AudioRecorder
	devices []domain.AudioDevice
	started bool
	buf     domain.AudioBuffer
}

func (f *fakeLocal) ListDevices(context.Context) ([]domain.AudioDevice, error) { return f.devices, nil }
func (f *fakeLocal) Samples() <-chan domain.AudioChunk                         { return nil }
func (f *fakeLocal) LevelsChannel() <-chan float32                             { return nil }
func (f *fakeLocal) Start(context.Context, domain.RecordingOptions) error {
	f.started = true
	return nil
}
func (f *fakeLocal) Stop(context.Context) (domain.AudioBuffer, error) {
	f.started = false
	return f.buf, nil
}
func (f *fakeLocal) IsRecording() bool { return f.started }

func TestRouterRecorder(t *testing.T) {
	for _, tc := range []struct {
		name                                  string
		devices                               []domain.AudioDevice
		id                                    string
		connected, phone, local, phoneDefault bool
	}{
		{"ExplicitPhone", []domain.AudioDevice{{ID: "builtin", Default: true}}, DeviceID, true, true, false, false},
		{"VirtualOnly", []domain.AudioDevice{{ID: "eqMac", Default: true, Virtual: true}}, "", true, true, false, true},
		{"NoLocalDevices", nil, "", true, true, false, true},
		{"DualLocalAndPhone", []domain.AudioDevice{{ID: "iphone", Default: true}}, "", true, true, true, false},
		{"ExplicitVirtual", []domain.AudioDevice{{ID: "eqMac", Virtual: true}}, "eqMac", true, false, true, true},
		{"NoPhone", nil, "", false, false, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc := NewService()
			t.Cleanup(svc.Close)
			svc.setConnectedLocked(tc.connected)
			local := &fakeLocal{devices: tc.devices}
			router := NewRouterRecorder(local, svc)
			got, err := router.ListDevices(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if tc.connected {
				dev := got[len(got)-1]
				if dev.ID != DeviceID || !dev.Remote || dev.Default != tc.phoneDefault || dev.Virtual {
					t.Fatalf("phone device: %+v", dev)
				}
				if tc.phoneDefault {
					for _, local := range got[:len(got)-1] {
						if local.Default {
							t.Fatalf("multiple defaults: %+v", got)
						}
					}
				}
			} else if !slices.Equal(tc.devices, got) {
				t.Fatalf("unexpected devices: %+v", got)
			}
			if err := router.Start(t.Context(), domain.RecordingOptions{DeviceID: tc.id}); err != nil {
				t.Fatal(err)
			}
			if svc.IsRecording() != tc.phone || local.started != tc.local || !router.IsRecording() {
				t.Fatalf("incorrect route: phone=%v (want %v) local=%v (want %v)", svc.IsRecording(), tc.phone, local.started, tc.local)
			}
			if _, err := router.Stop(t.Context()); err != nil || router.IsRecording() {
				t.Fatalf("Stop error = %v", err)
			}
		})
	}
}

func synthTone(amp, noise float64, frames int) []float32 {
	out := make([]float32, frames)
	for i := range out {
		t := float64(i) / 16000.0
		sig := 0.0
		if i >= frames/5 && i <= frames*4/5 {
			sig = amp * math.Sin(2*math.Pi*240*t)
		}
		out[i] = float32(sig + noise*math.Sin(2*math.Pi*1900*t))
	}
	return out
}

func TestRouterRecorderDualCapturePicksCleanerSource(t *testing.T) {
	t.Run("PhoneWinsWhenCleaner", func(t *testing.T) {
		svc := NewService()
		t.Cleanup(svc.Close)
		svc.setConnectedLocked(true)
		local := &fakeLocal{
			devices: []domain.AudioDevice{{ID: "iphone-continuity", Name: "iPhone Mic", Default: true}},
			buf:     domain.AudioBuffer{Format: pcmFormat, Samples: synthTone(0.025, 0.015, 16000)},
		}
		router := NewRouterRecorder(local, svc)
		if err := router.Start(t.Context(), domain.RecordingOptions{}); err != nil {
			t.Fatal(err)
		}
		cleanPhone := synthTone(0.24, 0.002, 16000)
		svc.mu.Lock()
		svc.recording.data = append(svc.recording.data, cleanPhone...)
		svc.mu.Unlock()

		got, err := router.Stop(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(got.Samples, cleanPhone) {
			t.Fatalf("expected cleaner LAN phone track to win over noisy iPhone Continuity track")
		}
	})

	t.Run("LocalWinsWhenPhoneSilent", func(t *testing.T) {
		svc := NewService()
		t.Cleanup(svc.Close)
		svc.setConnectedLocked(true)
		cleanLocal := synthTone(0.22, 0.002, 16000)
		local := &fakeLocal{
			devices: []domain.AudioDevice{{ID: "iphone-continuity", Name: "iPhone Mic", Default: true}},
			buf:     domain.AudioBuffer{Format: pcmFormat, Samples: cleanLocal},
		}
		router := NewRouterRecorder(local, svc)
		if err := router.Start(t.Context(), domain.RecordingOptions{}); err != nil {
			t.Fatal(err)
		}
		svc.mu.Lock()
		svc.recording.data = make([]float32, 16000)
		svc.mu.Unlock()

		got, err := router.Stop(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(got.Samples, cleanLocal) {
			t.Fatalf("expected cleaner local/iPhone track to win when LAN phone track is silent")
		}
	})
}

func TestLiveSignalingHandshake(t *testing.T) {
	if os.Getenv("MYPELESS_LIVE_STREAM_TEST") != "1" {
		t.Skip("set MYPELESS_LIVE_STREAM_TEST=1 to check the deployed signaling service")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	defer cancel()
	svc := NewService(WithBaseURL(buildinfo.StreamURL))
	defer svc.Close()
	if err := svc.Connect(""); err != nil {
		t.Fatal(err)
	}
	state := waitState(t, ctx, svc, func(s domain.PhoneMicState) bool { return s.Waiting || s.ErrorKey != "" })
	if !state.Waiting {
		t.Fatal("deployed service did not accept the receiver WebSocket")
	}
	link, fragment := parseInvite(t, state.Invite)
	peerURL := url.URL{Scheme: "wss", Host: link.Host, Path: "/api/room/" + roomFor(fragment) + "/ws",
		RawQuery: "role=sender"}
	ws, _, err := websocket.Dial(ctx, peerURL.String(), &websocket.DialOptions{Subprotocols: []string{signalProtocol, fragment}})
	if err != nil {
		t.Fatal("deployed service did not accept the sender WebSocket")
	}
	defer ws.CloseNow()
	readType := func(want string) {
		t.Helper()
		for {
			var msg signalMessage
			if err := wsjson.Read(ctx, ws, &msg); err != nil {
				t.Fatalf("sender did not receive %q (%v)", want, err)
			}
			if msg.Type == want {
				return
			}
		}
	}
	readType("ready")
	svc.Disconnect()
	readType("left")
}

func TestIdleControllerKeepsLocalBackup(t *testing.T) {
	svc := NewService()
	t.Cleanup(svc.Close)
	svc.setConnectedLocked(true)
	svc.state.ControllerDeviceID, svc.state.ControllerName = "a", "Pixel"
	local := &fakeLocal{devices: []domain.AudioDevice{{ID: "local", Default: true}}}
	router := NewRouterRecorder(local, svc)
	devs, err := router.ListDevices(t.Context())
	if err != nil || len(devs) != 2 || !devs[0].Default || devs[1].Default || devs[1].Name != "Phone WebRTC Mic · Pixel" {
		t.Fatalf("devices %v: %v", devs, err)
	}
	if err := router.Start(t.Context(), domain.RecordingOptions{}); err != nil {
		t.Fatal(err)
	}
	if !local.started || !svc.IsRecording() {
		t.Fatal("expected both microphones")
	}
	local.buf.Samples = []float32{.3}
	if got, err := router.Stop(t.Context()); err != nil || !slices.Equal(got.Samples, local.buf.Samples) {
		t.Fatalf("fallback: %v %v", got, err)
	}
}

func TestControllerChangeSealsRecording(t *testing.T) {
	svc := NewService()
	first, second := &peer{deviceID: "first"}, &peer{deviceID: "second"}
	room := &pairing{controller: first}
	svc.room = room
	svc.setConnectedLocked(true)
	defer func() { svc.room = nil; svc.Close() }()
	if err := svc.Start(t.Context(), domain.RecordingOptions{}); err != nil {
		t.Fatal(err)
	}
	svc.receivePCM(room, first, nil, []byte{0, 64})
	svc.mu.Lock()
	svc.setControllerLocked(room, second)
	svc.mu.Unlock()
	svc.receivePCM(room, second, nil, []byte{0, 32})
	if svc.IsRecording() {
		t.Fatal("old recording still active")
	}
	got, err := svc.Stop(t.Context())
	if err != nil || !slices.Equal(got.Samples, []float32{.5}) {
		t.Fatalf("mixed audio %v, %v", got, err)
	}
}

func TestSameDeviceReplacementKeepsAudio(t *testing.T) {
	svc := NewService()
	first, replacement := &peer{deviceID: "phone"}, &peer{deviceID: "phone"}
	room := &pairing{controller: first}
	svc.room = room
	svc.setConnectedLocked(true)
	defer func() { svc.room = nil; svc.Close() }()
	if err := svc.Start(t.Context(), domain.RecordingOptions{}); err != nil {
		t.Fatal(err)
	}
	svc.receivePCM(room, first, nil, []byte{0, 64})
	svc.mu.Lock()
	svc.lastPCM = time.Now().Add(-2 * time.Second)
	svc.mu.Unlock()
	if _, ready := svc.micState(); ready || !svc.IsRecording() {
		t.Fatal("stale PCM must only affect readiness")
	}
	svc.mu.Lock()
	svc.setControllerLocked(room, replacement)
	svc.mu.Unlock()
	svc.receivePCM(room, first, nil, []byte{0, 16})
	svc.receivePCM(room, replacement, nil, []byte{0, 32})
	got, err := svc.Stop(t.Context())
	if err != nil || !slices.Equal(got.Samples, []float32{.5, .25}) {
		t.Fatalf("audio %v, %v", got, err)
	}
}

func TestBetaPairing(t *testing.T) {
	t.Setenv("MYPELESS_STREAM_URL", "")
	original := buildinfo.StreamURL
	defer func() { buildinfo.StreamURL = original }()
	buildinfo.StreamURL = "https://mypeless-beta.ybbapp.com"
	service := NewService()
	defer service.Close()
	invite, signal, err := pairingURLs(service.base, testCode)
	if err != nil || invite != "https://mypeless-beta.ybbapp.com/m#"+testCode || !strings.HasPrefix(signal, "wss://mypeless-beta.ybbapp.com/") {
		t.Fatal(invite, signal, err)
	}
}
func TestPhoneTrialDropsPartialTrackOnControllerChange(t *testing.T) {
	svc := NewService()
	first := &peer{deviceID: "one"}
	room := &pairing{controller: first}
	svc.room = room
	svc.setConnectedLocked(true)
	defer func() { svc.room = nil; svc.Close() }()
	svc.state.ControllerDeviceID = "one"
	if err := svc.Start(t.Context(), domain.RecordingOptions{DeviceID: DeviceID, Trial: true, PhoneControllerID: "stale"}); err != domain.ErrNotFound {
		t.Fatal(err)
	}
	if err := svc.Start(t.Context(), domain.RecordingOptions{DeviceID: domain.PhoneMicDeviceID, Trial: true, PhoneControllerID: "one"}); err != nil {
		t.Fatal(err)
	}
	svc.receivePCM(room, first, nil, []byte{0, 64})
	svc.setControllerLocked(room, &peer{deviceID: "two"})
	if got, err := svc.Stop(t.Context()); err != domain.ErrNotFound || len(got.Samples) != 0 {
		t.Fatal(got, err)
	}
}

func TestQRInviteURLAndAutoRefresh(t *testing.T) {
	baseInvite := "https://mypeless.ybbapp.com/m#" + testCode

	// No port or no usable LAN IPs -> returns original invite unchanged.
	if got := qrInviteURL(baseInvite, []string{"192.168.50.50"}, 0); got != baseInvite {
		t.Fatalf("port 0 = %q, want %q", got, baseInvite)
	}
	if got := qrInviteURL(baseInvite, nil, 19421); got != baseInvite {
		t.Fatalf("empty IPs = %q, want %q", got, baseInvite)
	}
	if got := qrInviteURL(baseInvite, []string{"198.18.0.1", "100.64.0.251", "127.0.0.1", "fd00::1"}, 19421); got != baseInvite {
		t.Fatalf("filtered-out IPs = %q, want %q", got, baseInvite)
	}

	// Single LAN IPv4 -> embeds #id=...&lan=<ip>&p=<port>.
	wantOne := "https://mypeless.ybbapp.com/m#id=" + testCode + "&lan=192.168.50.50&p=19421"
	if got := qrInviteURL(baseInvite, []string{"192.168.50.50"}, 19421); got != wantOne {
		t.Fatalf("one IP = %q, want %q", got, wantOne)
	}

	// Multiple LAN IPv4s -> caps at 2 and deduplicates, skipping fake/CGNAT.
	wantTwo := "https://mypeless.ybbapp.com/m#id=" + testCode + "&lan=192.168.50.50,192.168.50.81&p=19421"
	if got := qrInviteURL(baseInvite, []string{"198.18.0.1", "192.168.50.50", "192.168.50.50", "192.168.50.81", "10.0.0.9"}, 19421); got != wantTwo {
		t.Fatalf("multi IP = %q, want %q", got, wantTwo)
	}

	// Verify startCompute + refreshInterfaces automatically refresh QR while preserving canonical Invite.
	svc := NewService(func(s *Service) {
		s.hostInfo = func() (string, []string) { return "elo", []string{"192.168.50.50", "192.168.50.81", "10.0.0.5"} }
		s.advertiseBonjour = nil
	})
	defer svc.Close()

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan struct{})
	close(done)
	room := &pairing{ctx: ctx, cancel: cancel, done: done, qrPayload: baseInvite}
	initialQR, err := qrcode.New(baseInvite, qrcode.Medium)
	if err != nil {
		t.Fatal(err)
	}
	svc.mu.Lock()
	svc.room = room
	svc.state.DeviceID = testCode
	svc.state.Invite = baseInvite
	svc.state.QR = initialQR.Bitmap()
	svc.mu.Unlock()

	watch := svc.Watch(t.Context())
	stopCompute := svc.startCompute(room, nil)
	defer stopCompute()

	// Wait for Watch notification from startCompute updating QR with bound port.
	select {
	case <-watch:
	case <-time.After(time.Second):
		t.Fatal("expected Watch notification after startCompute refreshed QR")
	}

	snap := svc.Snapshot()
	if snap.Invite != baseInvite {
		t.Fatalf("canonical Invite mutated: got %q, want %q", snap.Invite, baseInvite)
	}
	svc.mu.Lock()
	boundPort := room.computePort
	gotPayload := room.qrPayload
	svc.mu.Unlock()
	if boundPort <= 0 {
		t.Fatalf("expected bound computePort > 0, got %d", boundPort)
	}
	wantPayload := qrInviteURL(baseInvite, []string{"192.168.50.50", "192.168.50.81"}, boundPort)
	if gotPayload != wantPayload {
		t.Fatalf("qrPayload after startCompute = %q, want %q", gotPayload, wantPayload)
	}
	wantQR, err := qrcode.New(wantPayload, qrcode.Medium)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.EqualFunc(snap.QR, wantQR.Bitmap(), slices.Equal[[]bool]) {
		t.Fatal("QR bitmap did not match updated LAN-embedded payload")
	}

	// Changing host LAN IPs refreshes QR automatically and notifies Watch.
	svc.hostInfo = func() (string, []string) { return "elo", []string{"10.20.30.40"} }
	svc.refreshInterfaces(room)
	select {
	case <-watch:
	case <-time.After(time.Second):
		t.Fatal("expected Watch notification after refreshInterfaces changed QR")
	}
	snap2 := svc.Snapshot()
	if snap2.Invite != baseInvite {
		t.Fatalf("canonical Invite mutated on IP change: %q", snap2.Invite)
	}
	wantPayload2 := qrInviteURL(baseInvite, []string{"10.20.30.40"}, boundPort)
	wantQR2, err := qrcode.New(wantPayload2, qrcode.Medium)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.EqualFunc(snap2.QR, wantQR2.Bitmap(), slices.Equal[[]bool]) {
		t.Fatal("QR bitmap did not update after LocalIPs changed")
	}
	svc.mu.Lock()
	svc.room = nil
	svc.mu.Unlock()
}
