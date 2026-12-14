package phonemic

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/pion/mdns/v2"
	"github.com/pion/webrtc/v4"
)

type signalMessage struct {
	Type       string                   `json:"type"`
	SDP        string                   `json:"sdp,omitempty"`
	Candidate  *webrtc.ICECandidateInit `json:"candidate,omitempty"`
	Action     string                   `json:"action,omitempty"`
	DeviceID   string                   `json:"deviceId,omitempty"`
	DeviceName string                   `json:"deviceName,omitempty"`
	PublicKey  string                   `json:"publicKey,omitempty"`
	Signature  string                   `json:"signature,omitempty"`
	Challenge  string                   `json:"challenge,omitempty"`
	Seq        int                      `json:"seq,omitempty"`
}

type peer struct {
	deviceID    string
	connectedIP string
	hostSent    bool
	lastHostIP  string
	hostMu      sync.Mutex
	video       screenTrack
	pc          *webrtc.PeerConnection
	pending     []webrtc.ICECandidateInit // signaling loop only
	pcm         *webrtc.DataChannel       // remaining fields guarded by Service.mu
	control     *webrtc.DataChannel
	input       *webrtc.DataChannel
	file        *webrtc.DataChannel
	fileRx      *fileReceiver
	limit       inputLimit
	controlRate inputLimit
	pcmOpen     bool
	ctx         context.Context
	cancel      context.CancelFunc
	resolveOnce sync.Once
	resolver    *mdns.Conn
	resolving   chan struct{}
}

type localCandidate struct {
	peer *peer
	init webrtc.ICECandidateInit
}

const replacedStatus websocket.StatusCode = 4001

func dialSignaling(ctx context.Context, target, id string) (*websocket.Conn, error) {
	options := websocket.DialOptions{Subprotocols: []string{signalProtocol, id}}
	conn, _, err := websocket.Dial(ctx, target, &options)
	if err == nil || ctx.Err() != nil {
		return conn, err
	}
	request, parseErr := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if parseErr != nil {
		return nil, err
	}
	request.URL.Scheme = "http" + strings.TrimPrefix(request.URL.Scheme, "ws")
	transport, ok := http.DefaultTransport.(*http.Transport)
	if !ok {
		return nil, err
	}
	proxyFn := transport.Proxy
	if proxyFn == nil {
		proxyFn = http.ProxyFromEnvironment
	}
	proxy, proxyErr := proxyFn(request)
	if proxyErr != nil || proxy == nil {
		return nil, err
	}
	direct := transport.Clone()
	direct.Proxy = nil
	options.HTTPClient = &http.Client{Transport: direct}
	conn, _, err = websocket.Dial(ctx, target, &options)
	return conn, err
}

func (s *Service) run(room *pairing, endpoint, id string) {
	defer close(room.done)
	mediaDone := make(chan struct{})
	go func() {
		defer close(mediaDone)
		ticker := time.NewTicker(100 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-room.ctx.Done():
				return
			case now := <-ticker.C:
				s.refreshMedia(room, now)
			}
		}
	}()
	replaced := false
	defer func() {
		room.cancel()
		<-mediaDone
		s.resetPeer(room, false)
		if replaced {
			s.signalingError(room)
		}
	}()

	candidates := make(chan localCandidate, 256)
	var current *peer
	delay := time.Second
	for room.ctx.Err() == nil {
		target := endpoint
		resuming := s.healthyPeer(room, current)
		if resuming {
			target += "&resume=1"
		}
		dialCtx, cancel := context.WithTimeout(room.ctx, 15*time.Second)
		ws, err := dialSignaling(dialCtx, target, id)
		cancel()
		if err == nil && ws.Subprotocol() != signalProtocol {
			_ = ws.CloseNow()
			err = errControl
		}
		if err == nil {
			log.Printf("phonemic: signaling connected (resume=%t)", resuming)
			s.signalConnected(room)
			opened := time.Now()
			current, err = s.serveSignals(room, ws, current, candidates)
			if time.Since(opened) >= s.keepaliveInterval {
				delay = time.Second
			}
		}
		if room.ctx.Err() != nil {
			return
		}
		if websocket.CloseStatus(err) == replacedStatus {
			log.Printf("phonemic: signaling replaced")
			replaced = true
			return
		}
		// Never log network errors verbatim: a dial error can contain the invite credential.
		log.Printf("phonemic: signaling unavailable (close=%d), retrying in %s", websocket.CloseStatus(err), delay)
		timer := time.NewTimer(delay)
		select {
		case <-room.ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		delay = min(2*delay, 10*time.Second)
	}
}

func (s *Service) signalConnected(room *pairing) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.room == room {
		s.state.Opening = false
		s.state.Waiting = !s.state.Connected
		s.notifyLocked()
	}
}

func (s *Service) healthyPeerLocked(room *pairing, p *peer) bool {
	return s.room == room && p != nil && room.peer == p && s.state.Connected &&
		p.pc != nil && p.pc.ConnectionState() == webrtc.PeerConnectionStateConnected &&
		p.pcm != nil && p.pcm.ReadyState() == webrtc.DataChannelStateOpen
}

func (s *Service) healthyPeer(room *pairing, p *peer) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.healthyPeerLocked(room, p)
}

func (s *Service) serveSignals(room *pairing, ws *websocket.Conn, initial *peer, candidates chan localCandidate) (current *peer, err error) {
	current = initial
	ws.SetReadLimit(64 << 10)
	// Keep the read side alive long enough to send an explicit reset on shutdown.
	readCtx, cancelRead := context.WithCancel(context.Background())
	incoming := make(chan signalMessage)
	readDone := make(chan struct{})
	var readErr error
	go func() {
		defer close(readDone)
		readErr = readSignals(readCtx, ws, incoming)
	}()
	defer func() {
		if room.ctx.Err() != nil {
			ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
			_ = wsjson.Write(ctx, ws, signalMessage{Type: "control", Action: "reset"})
			cancel()
		}
		cancelRead()
		_ = ws.CloseNow()
		<-readDone
		// Prefer the close frame if a concurrent write only saw a closed socket.
		if websocket.CloseStatus(readErr) == replacedStatus {
			err = readErr
		}
	}()

	keepalive := time.NewTicker(s.keepaliveInterval)
	defer keepalive.Stop()
	idleLimit := max(3*s.keepaliveInterval, 5*time.Second)
	idle := time.NewTimer(idleLimit)
	defer idle.Stop()
	challenge := ""
	reject := func(reason string) error {
		return writeSignal(room.ctx, ws, signalMessage{Type: "access", Action: reason})
	}
	for {
		select {
		case kicked := <-room.kicks:
			if kicked == current {
				current = nil
				if err := reject("kicked"); err != nil {
					return nil, err
				}
			}
		case <-room.ctx.Done():
			return current, room.ctx.Err()
		case <-readDone:
			return current, readErr
		case <-idle.C:
			return current, context.DeadlineExceeded
		case msg := <-incoming:
			idle.Reset(idleLimit)
			p := current
			switch {
			case msg.Type == "ready":
				challenge = ""
				if !s.healthyPeer(room, p) {
					current = s.replacePeer(room, candidates)
				}
			case msg.Type == "hello":
				challenge = rand.Text()
				reply := signalMessage{Type: "challenge", Challenge: challenge}
				if msg.Seq > 0 {
					reply.Seq = msg.Seq
				}
				if err := writeSignal(room.ctx, ws, reply); err != nil {
					return current, err
				}
			case (msg.Type == "left" && !s.healthyPeer(room, p)) ||
				(msg.Type == "control" && msg.Action == "reset"):
				s.resetPeer(room, true)
				current = nil
			case msg.Type == "offer":
				device, invalidReason := msg.verifyIdentity(challenge)
				challenge = ""
				sdp, embedded, err := filterOffer(msg.SDP)
				if invalidReason != "" {
					logDevice := "<invalid>"
					if validDeviceID.MatchString(msg.DeviceID) {
						logDevice = msg.DeviceID
					}
					log.Printf("phonemic: offer rejected (action=denied, device=%s, reason=%s)", logDevice, invalidReason)
					if err := reject("denied"); err != nil {
						return current, err
					}
					continue
				}
				if err != nil {
					log.Printf("phonemic: offer filter failed (device=%s)", device.DeviceID)
					s.peerError(room)
					continue
				}
				needsReplace := p == nil || p.needsReplacement(sdp)
				if status, reason := s.checkDeviceAccess(room, p, device, needsReplace); status != Approved {
					log.Printf("phonemic: offer rejected (action=%s, device=%s, reason=%s)", status, device.DeviceID, reason)
					if err := reject(status); err != nil {
						return current, err
					}
					continue
				}
				if needsReplace {
					next := s.replacePeer(room, candidates)
					if p != nil && next != nil {
						next.pending = p.pending
					}
					p = next
					current = p
				}
				if p == nil {
					continue
				}
				if !s.bindPeerDevice(room, p, device.DeviceID) {
					log.Printf("phonemic: offer rejected (action=denied, device=%s, reason=bind peer device failed)", device.DeviceID)
					if err := reject("denied"); err != nil {
						return current, err
					}
					continue
				}
				answer, err := s.answer(p, sdp)
				if err != nil {
					s.peerError(room)
					continue
				}
				for _, candidate := range embedded {
					p.addCandidate(candidate)
				}
				if err := writeSignal(room.ctx, ws, signalMessage{Type: "answer", SDP: answer}); err != nil {
					return current, err
				}
			case p != nil && msg.Type == "candidate" && msg.Candidate != nil:
				p.addCandidate(*msg.Candidate)
			}
		case candidate := <-candidates:
			if candidate.peer == current {
				if err := writeSignal(room.ctx, ws, signalMessage{Type: "candidate", Candidate: &candidate.init}); err != nil {
					return current, err
				}
			}
		case <-keepalive.C:
			if err := writeSignal(room.ctx, ws, signalMessage{Type: "keepalive"}); err != nil {
				return current, err
			}
		}
	}
}

func readSignals(ctx context.Context, ws *websocket.Conn, incoming chan<- signalMessage) error {
	for {
		typ, data, err := ws.Read(ctx)
		if err != nil {
			return err
		}
		var msg signalMessage
		if typ != websocket.MessageText || json.Unmarshal(data, &msg) != nil {
			continue
		}
		select {
		case incoming <- msg:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

func (s *Service) replacePeer(room *pairing, candidates chan<- localCandidate) *peer {
	s.resetPeer(room, true)
	p, err := s.newPeer(room, candidates)
	if err != nil {
		s.peerError(room)
	}
	return p
}

func writeSignal(ctx context.Context, ws *websocket.Conn, msg signalMessage) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return wsjson.Write(ctx, ws, msg)
}

func (s *Service) signalingError(room *pairing) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.room == room {
		s.state.Opening = false
		s.state.Waiting = false
		s.state.ErrorKey = "phoneMic.signalError"
		s.notifyLocked()
	}
}

func (s *Service) peerError(room *pairing) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.room == room {
		s.state.ErrorKey = "phoneMic.peerError"
		s.notifyLocked()
	}
}

func (s *Service) resetPeer(room *pairing, waiting bool) {
	s.mu.Lock()
	old := s.detachPeerLocked(room, waiting)
	s.mu.Unlock()
	s.closePeer(old)
}

func (s *Service) detachPeerLocked(room *pairing, waiting bool) *peer {
	old := room.peer
	room.peer = nil
	if s.room == room {
		s.setConnectedLocked(false)
		s.state.Waiting = waiting
		s.state.Control = false
		s.state.InputChannel = false
		s.state.Route = ""
		s.state.PeerIP = ""
		s.state.Packets = 0
		s.state.Muted = false
		s.lastPCM = time.Time{}
		s.publishedPackets = 0
		if waiting {
			s.state.ErrorKey = ""
		}
		s.notifyLocked()
	}
	return old
}

func (s *Service) closePeer(old *peer) {
	if old != nil {
		old.cancel()
		old.fileRx.close()
		s.syncRemote()
		if old.pcmOpen {
			log.Printf("phonemic: pcm16 closed with peer")
		}
		log.Printf("phonemic: closing peer")
		_ = old.pc.Close()
	}
}

func (s *Service) newPeer(room *pairing, candidates chan<- localCandidate) (*peer, error) {
	pc, err := lanPeerConnection()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(room.ctx)
	p := &peer{pc: pc, ctx: ctx, cancel: cancel, fileRx: &fileReceiver{}, resolving: make(chan struct{}, 16)}
	pc.OnICECandidate(func(candidate *webrtc.ICECandidate) {
		if candidate == nil || !selectedLAN(candidate) {
			return
		}
		select {
		case candidates <- localCandidate{peer: p, init: candidate.ToJSON()}:
		default: // keep Pion callbacks independent of WebSocket backpressure
		}
	})
	pc.OnConnectionStateChange(func(state webrtc.PeerConnectionState) {
		defer s.syncRemote()
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.room == room && room.peer == p {
			log.Printf("phonemic: peer %s", state)
			if s.updateMediaStateLocked(p) {
				s.notifyLocked()
			}
		}
	})
	pc.OnDataChannel(func(dc *webrtc.DataChannel) { s.attachChannel(room, p, dc) })
	s.mu.Lock()
	if s.room != room {
		s.mu.Unlock()
		cancel()
		_ = pc.Close()
		return nil, context.Canceled
	}
	room.peer = p
	s.mu.Unlock()
	return p, nil
}

func (p *peer) needsReplacement(offer string) bool {
	switch p.pc.ConnectionState() {
	case webrtc.PeerConnectionStateFailed, webrtc.PeerConnectionStateClosed:
		return true
	}
	remote := p.pc.RemoteDescription()
	return remote != nil && remote.SDP != offer
}

func (s *Service) answer(p *peer, sdp string) (string, error) {
	if remote := p.pc.RemoteDescription(); remote != nil && remote.SDP == sdp &&
		p.pc.SignalingState() == webrtc.SignalingStateStable {
		// The sender may retry an offer whose answer was lost with the socket.
		if local := p.pc.LocalDescription(); local != nil {
			return local.SDP, nil
		}
	}
	if err := p.pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeOffer, SDP: sdp}); err != nil {
		return "", err
	}
	if err := s.reserveScreen(p); err != nil {
		return "", err
	}
	pending := p.pending
	p.pending = nil
	for _, candidate := range pending {
		if matchesOffer(candidate, sdp) {
			p.addCandidate(candidate)
		}
	}
	answer, err := p.pc.CreateAnswer(nil)
	if err != nil {
		return "", err
	}
	if err := p.pc.SetLocalDescription(answer); err != nil {
		return "", err
	}
	return answer.SDP, nil
}

func matchesOffer(candidate webrtc.ICECandidateInit, sdp string) bool {
	if candidate.UsernameFragment == nil {
		return true
	}
	for line := range strings.SplitSeq(sdp, "\n") {
		if strings.TrimSuffix(line, "\r") == "a=ice-ufrag:"+*candidate.UsernameFragment {
			return true
		}
	}
	return false
}

func (p *peer) addCandidate(candidate webrtc.ICECandidateInit) {
	address, ok := candidateAddress(candidate.Candidate)
	if !ok {
		return
	}
	if desc := p.pc.RemoteDescription(); desc != nil && matchesOffer(candidate, desc.SDP) {
		if isMDNS(address) {
			p.resolveCandidate(candidate, address)
		} else {
			_ = p.pc.AddICECandidate(candidate)
		}
	} else if len(p.pending) < 256 {
		p.pending = append(p.pending, candidate)
	}
}

func (s *Service) refreshMedia(room *pairing, now time.Time) {
	defer s.syncRemote()
	s.mu.Lock()
	p := room.peer
	if s.room != room || p == nil {
		s.mu.Unlock()
		return
	}
	changed := s.updateMediaStateLocked(p) || s.state.Packets != s.publishedPackets
	s.publishedPackets = s.state.Packets
	if s.state.Level != 0 && now.Sub(s.lastPCM) >= 200*time.Millisecond {
		s.silenceLocked()
		changed = true
	}
	if changed {
		s.notifyLocked()
	}
	s.mu.Unlock()
	s.sendHostInfo(room, p)
}

type controlMessage struct {
	Type  string `json:"type"`
	Muted *bool  `json:"muted,omitempty"`
}

type hostInfoMessage struct {
	Type               string   `json:"type"`
	HostName           string   `json:"hostName"`
	LocalIPs           []string `json:"localIPs"`
	ConnectedIP        string   `json:"connectedIP,omitempty"`
	ScreenWidth        int      `json:"screenWidth,omitempty"`
	ScreenHeight       int      `json:"screenHeight,omitempty"`
	AppVersion         string   `json:"appVersion,omitempty"`
	ProtocolVersion    int      `json:"protocolVersion,omitempty"`
	UpdateReadyVersion string   `json:"updateReadyVersion,omitempty"`
}

func (s *Service) SetHostVersion(appVersion string, protocolVersion int) {
	s.mu.Lock()
	s.appVersion = appVersion
	s.protocolVersion = protocolVersion
	s.mu.Unlock()
}

func (s *Service) SetHostScreen(width, height int) {
	s.mu.Lock()
	if s.screenWidth == width && s.screenHeight == height {
		s.mu.Unlock()
		return
	}
	s.screenWidth, s.screenHeight = width, height
	room, current := s.room, (*peer)(nil)
	if room != nil {
		current = room.peer
	}
	s.mu.Unlock()
	if room != nil && current != nil {
		current.hostMu.Lock()
		current.hostSent = false
		current.hostMu.Unlock()
		s.sendHostInfo(room, current)
	}
}

func (s *Service) SetUpdateReadyVersion(version string) {
	s.mu.Lock()
	if s.updateReadyVersion == version {
		s.mu.Unlock()
		return
	}
	s.updateReadyVersion = version
	room, current := s.room, (*peer)(nil)
	if room != nil {
		current = room.peer
	}
	s.mu.Unlock()
	if room != nil && current != nil {
		current.hostMu.Lock()
		current.hostSent = false
		current.hostMu.Unlock()
		s.sendHostInfo(room, current)
	}
}

func (s *Service) sendHostInfo(room *pairing, current *peer) {
	current.hostMu.Lock()
	defer current.hostMu.Unlock()
	s.mu.Lock()
	control := current.control
	if s.room != room || room.peer != current || control == nil || control.ReadyState() != webrtc.DataChannelStateOpen ||
		current.hostSent && current.lastHostIP == current.connectedIP {
		s.mu.Unlock()
		return
	}
	info := hostInfoMessage{
		Type:               "host-info",
		HostName:           s.state.HostName,
		LocalIPs:           s.state.LocalIPs,
		ConnectedIP:        current.connectedIP,
		ScreenWidth:        s.screenWidth,
		ScreenHeight:       s.screenHeight,
		AppVersion:         s.appVersion,
		ProtocolVersion:    s.protocolVersion,
		UpdateReadyVersion: s.updateReadyVersion,
	}
	s.mu.Unlock()
	if data, err := json.Marshal(info); err == nil && control.SendText(string(data)) == nil {
		current.hostSent, current.lastHostIP = true, info.ConnectedIP
	}
}

func (s *Service) SetMuted(muted bool) error {
	return s.sendControl(controlMessage{Type: "mute", Muted: &muted})
}

func (s *Service) sendControl(msg controlMessage) error {
	s.mu.Lock()
	if !s.state.Control || s.room == nil || s.room.peer == nil {
		s.mu.Unlock()
		return errControl
	}
	p := s.room.peer
	dc := p.control
	s.mu.Unlock()
	data, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	return dc.SendText(string(data))
}

func (s *Service) attachChannel(room *pairing, p *peer, dc *webrtc.DataChannel) {
	switch dc.Label() {
	case "pcm16":
		dc.OnMessage(func(msg webrtc.DataChannelMessage) {
			if !msg.IsString {
				s.receivePCM(room, p, dc, msg.Data)
			}
		})
	case "control":
		dc.OnMessage(func(msg webrtc.DataChannelMessage) {
			if msg.IsString && len(msg.Data) <= 4096 {
				s.receiveControl(room, p, dc, msg.Data)
			}
		})
	case "input":
		dc.OnMessage(func(msg webrtc.DataChannelMessage) {
			if msg.IsString && len(msg.Data) <= 256 {
				s.receiveInput(room, p, dc, msg.Data)
			}
		})
	case "file":
		dc.OnMessage(func(msg webrtc.DataChannelMessage) {
			s.receiveFileMessage(room, p, dc, msg)
		})
	default:
		return
	}
	s.mu.Lock()
	if s.room != room || room.peer != p {
		s.mu.Unlock()
		return
	}
	slot := &p.pcm
	if dc.Label() == "control" {
		slot = &p.control
	} else if dc.Label() == "input" {
		slot = &p.input
	} else if dc.Label() == "file" {
		slot = &p.file
	}
	if *slot != nil {
		s.mu.Unlock()
		return
	}
	*slot = dc
	s.mu.Unlock()
	if dc.Label() == "file" {
		dc.OnClose(func() { p.fileRx.close() })
		return
	}

	update := func() bool {
		defer s.syncRemote()
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.room != room || room.peer != p {
			return false
		}
		if s.updateMediaStateLocked(p) {
			s.notifyLocked()
		}
		return true
	}
	dc.OnClose(func() { update() })
	dc.OnOpen(func() {
		if update() && dc.Label() == "control" {
			s.sendHostInfo(room, p)
			s.replayCaption(dc)
		}
	})
	update()
}

func (s *Service) updateMediaStateLocked(p *peer) bool {
	beforeInput := s.state.InputChannel
	beforeConnected, beforeControl, beforeIP, beforeKey := s.state.Connected, s.state.Control, s.state.PeerIP, s.state.ErrorKey
	state := p.pc.ConnectionState()
	pcmOpen := p.pcm != nil && p.pcm.ReadyState() == webrtc.DataChannelStateOpen
	if p.pcmOpen != pcmOpen {
		if pcmOpen {
			log.Printf("phonemic: pcm16 open")
		} else {
			log.Printf("phonemic: pcm16 closed")
		}
		p.pcmOpen = pcmOpen
	}
	// An ICE disconnect may recover while SCTP remains open.
	localIP, ip := selectedIPs(p.pc)
	p.connectedIP = localIP
	connected := ip != "" && pcmOpen && (state == webrtc.PeerConnectionStateConnected ||
		(state == webrtc.PeerConnectionStateDisconnected && s.state.Connected))
	s.setConnectedLocked(connected)
	s.state.Waiting = !connected
	s.state.Control = connected && p.control != nil && p.control.ReadyState() == webrtc.DataChannelStateOpen
	s.state.InputChannel = connected && p.input != nil && p.input.ReadyState() == webrtc.DataChannelStateOpen
	if connected {
		s.state.Route, s.state.PeerIP = "lan", ip
		if !beforeConnected || beforeIP != ip {
			s.state.ErrorKey = ""
			if device := s.access.find(p.deviceID); device != nil {
				next := *device
				next.IP, next.LastConnected = ip, time.Now().UTC()
				if s.access.save(next) != nil {
					s.state.ErrorKey = "phoneMic.deviceError"
				}
			}
		}
	} else {
		s.state.Route, s.state.PeerIP = "", ""
		if state == webrtc.PeerConnectionStateFailed || state == webrtc.PeerConnectionStateClosed ||
			(state == webrtc.PeerConnectionStateConnected && ip == "") {
			s.state.ErrorKey = "phoneMic.peerError"
		}
	}
	return beforeInput != s.state.InputChannel || beforeConnected != s.state.Connected || beforeControl != s.state.Control || beforeIP != s.state.PeerIP || beforeKey != s.state.ErrorKey
}

func (s *Service) receiveControl(room *pairing, p *peer, dc *webrtc.DataChannel, data []byte) {
	msg, ok := parseControl(data)
	if !ok {
		return
	}
	if msg.Type != "mute-state" {
		s.mu.Lock()
		allowed := msg.Type == "mouse-up" || msg.Type == "screen" && msg.Action == "stop" || p.controlRate.allow(time.Now(), 60)
		s.mu.Unlock()
		if !allowed {
			return
		}
		if msg.Type == "screen" || msg.Type == "screen-stats" {
			s.dispatchScreen(room, p, dc, msg)
			return
		}
		s.dispatchRemote(room, p, dc, msg)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.room != room || room.peer != p || p.control != dc {
		return
	}
	s.state.Muted = msg.Muted
	if s.state.Muted {
		s.silenceLocked()
	}
	s.notifyLocked()
}
