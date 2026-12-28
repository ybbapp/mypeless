package phonemic

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/pion/mdns/v2"
	"github.com/pion/webrtc/v4"
)

type signalMessage struct {
	ClientID   string                   `json:"clientId,omitempty"`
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
	ime              imeSession
	clientID         string
	route            string
	deviceName       string
	connected, muted bool
	controlOpen      bool
	peerIP           string
	deviceID         string
	connectedIP      string
	hostSent         bool
	lastHostIP       string
	hostMu           sync.Mutex
	video            screenTrack
	pc               *webrtc.PeerConnection
	pending          []webrtc.ICECandidateInit // signaling loop only
	pcm              *webrtc.DataChannel       // remaining fields guarded by Service.mu
	control          *webrtc.DataChannel
	input            *webrtc.DataChannel
	file             *webrtc.DataChannel
	fileRx           *fileReceiver
	limit            inputLimit
	controlRate      inputLimit
	controlEpoch     uint64
	pcmOpen          bool
	ctx              context.Context
	cancel           context.CancelFunc
	kickOnce         sync.Once
	kicked           chan struct{}
	signalCloseOnce  sync.Once
	signalClosed     chan struct{}
	resolveOnce      sync.Once
	resolver         *mdns.Conn
	resolving        chan struct{}
	localUDP         atomic.Int32
	localTCP         atomic.Int32
	remoteUDP        atomic.Int32
	remoteTCP        atomic.Int32
	remoteFiltered   atomic.Int32
}

func (p *peer) candidateSummary() string {
	return fmt.Sprintf("local_cand=udp:%d/tcp:%d, remote_cand=udp:%d/tcp:%d/filtered:%d",
		p.localUDP.Load(), p.localTCP.Load(),
		p.remoteUDP.Load(), p.remoteTCP.Load(), p.remoteFiltered.Load())
}

const (
	routeLAN   = "lan"
	routeCloud = "cloud"
)

func (p *peer) routeLabel() string {
	if p == nil {
		return ""
	}
	if p.route != "" {
		return p.route
	}
	if strings.HasPrefix(p.clientID, "lan-") {
		return routeLAN
	}
	return routeCloud
}

func (p *peer) logFields() string {
	if p == nil {
		return ""
	}
	return fmt.Sprintf("client=%s, device=%s, name=%q, route=%s", p.clientID, p.deviceID, p.deviceName, p.routeLabel())
}

func (p *peer) markKicked() {
	if p == nil || p.kicked == nil {
		return
	}
	p.kickOnce.Do(func() { close(p.kicked) })
}

func (p *peer) notifySignalClose() {
	if p == nil || p.signalClosed == nil {
		return
	}
	p.signalCloseOnce.Do(func() { close(p.signalClosed) })
}

func isClosedChan(ch <-chan struct{}) bool {
	if ch == nil {
		return false
	}
	select {
	case <-ch:
		return true
	default:
		return false
	}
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
	s.mu.Lock()
	backend := s.compute
	s.mu.Unlock()
	stop := s.startCompute(room, backend)
	defer stop()
	mediaDone := make(chan struct{})
	go func() {
		defer close(mediaDone)
		ticker := time.NewTicker(100 * time.Millisecond)
		defer ticker.Stop()
		network := time.NewTicker(5 * time.Second)
		defer network.Stop()
		for {
			select {
			case <-room.ctx.Done():
				return
			case <-network.C:
				s.refreshInterfaces(room)
				s.pruneExpiredPairRequests()
			case now := <-ticker.C:
				s.refreshMedia(room, now)
			}
		}
	}()
	replaced := false
	defer func() {
		room.cancel()
		<-mediaDone
		s.mu.Lock()
		peers := room.peers
		room.peers = nil
		room.cancelRequest()
		if s.room == room {
			s.reconcileLocked(room)
			s.state.Waiting = false
		}
		s.mu.Unlock()
		for _, current := range peers {
			s.closePeer(current)
		}
		if replaced {
			s.signalingError(room)
		}
	}()

	candidates := make(chan localCandidate, 256)
	delay := time.Second
	for room.ctx.Err() == nil {
		target := endpoint
		s.mu.Lock()
		resuming := s.healthyPeerLocked(room, room.controller)
		s.mu.Unlock()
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
			err = s.serveSignals(room, ws, candidates)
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
		s.mu.Lock()
		if s.room == room && !s.state.Connected {
			s.state.Opening = true
			s.state.Waiting = false
			s.notifyLocked()
		}
		s.mu.Unlock()
		// Never log network errors verbatim: a dial error can contain the invite credential.
		log.Printf("phonemic: signaling unavailable (close=%d), retrying in %s", websocket.CloseStatus(err), delay)
		timer := time.NewTimer(delay)
		select {
		case <-room.ctx.Done():
			timer.Stop()
			return
		case <-room.retry:
			timer.Stop()
			delay = time.Second
			continue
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
	return s.room == room && p != nil && room.peers[p.clientID] == p && p.connected &&
		p.pc != nil && p.pc.ConnectionState() == webrtc.PeerConnectionStateConnected &&
		channelOpen(p.pcm) && (p.control == nil || p.control.ReadyState() <= webrtc.DataChannelStateOpen)
}

func (s *Service) lookupPeer(room *pairing, clientID string) (*peer, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	current := room.peers[clientID]
	return current, s.healthyPeerLocked(room, current)
}

func (s *Service) serveSignals(room *pairing, ws *websocket.Conn, candidates chan localCandidate) (err error) {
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
	challenges := make(map[string]string)
	for {
		select {
		case kicked := <-room.kicks:
			if current, _ := s.lookupPeer(room, kicked.clientID); current == nil {
				delete(challenges, kicked.clientID)
				if err := writeSignal(room.ctx, ws, signalMessage{ClientID: kicked.clientID, Type: "access", Action: "kicked"}); err != nil {
					return err
				}
			}
		case <-room.ctx.Done():
			return room.ctx.Err()
		case <-readDone:
			return readErr
		case <-idle.C:
			return context.DeadlineExceeded
		case msg := <-incoming:
			idle.Reset(idleLimit)
			id := msg.ClientID
			p, healthy := s.lookupPeer(room, id)
			reject := func(reason string) error {
				if !healthy {
					s.resetPeer(room, p)
				}
				return writeSignal(room.ctx, ws, signalMessage{ClientID: id, Type: "access", Action: reason})
			}
			switch {
			case msg.Type == "ready":
				delete(challenges, id)
				if !healthy {
					s.replacePeer(room, id, p, candidates)
				}
			case msg.Type == "hello":
				challenges[id] = rand.Text()
				reply := signalMessage{ClientID: id, Type: "challenge", Challenge: challenges[id]}
				if msg.Seq > 0 {
					reply.Seq = msg.Seq
				}
				if err := writeSignal(room.ctx, ws, reply); err != nil {
					return err
				}
			case msg.Type == "left" ||
				(msg.Type == "control" && msg.Action == "reset"):
				delete(challenges, id)
				if !healthy || msg.Type == "control" {
					s.resetPeer(room, p)
				}
			case msg.Type == "offer":
				device, invalidReason := msg.verifyIdentity(challenges[id])
				delete(challenges, id)
				sdp, embedded, offerStats, err := filterOfferStats(msg.SDP)
				if invalidReason != "" {
					logDevice := "<invalid>"
					if validDeviceID.MatchString(msg.DeviceID) {
						logDevice = msg.DeviceID
					}
					log.Printf("phonemic: offer rejected (route=cloud, client=%s, action=denied, device=%s, reason=%s)", id, logDevice, invalidReason)
					if err := reject("denied"); err != nil {
						return err
					}
					continue
				}
				if err != nil {
					log.Printf("phonemic: offer filter failed (route=cloud, client=%s, device=%s)", id, device.DeviceID)
					s.peerError(room)
					continue
				}
				needsReplace := p == nil || p.needsReplacement(sdp)
				if status, reason := s.checkDeviceAccess(room, p, device); status != Approved {
					log.Printf("phonemic: offer rejected (route=cloud, client=%s, action=%s, device=%s, reason=%s)", id, status, device.DeviceID, reason)
					if err := reject(status); err != nil {
						return err
					}
					continue
				}
				if needsReplace {
					next := s.replacePeer(room, id, p, candidates)
					if p != nil && next != nil {
						next.pending = p.pending
					}
					p = next
				}
				if p == nil {
					continue
				}
				if !s.bindPeerDevice(room, p, device.DeviceID) {
					log.Printf("phonemic: offer rejected (route=cloud, client=%s, action=denied, device=%s, reason=bind peer device failed)", id, device.DeviceID)
					if err := reject("denied"); err != nil {
						return err
					}
					continue
				}
				answer, err := s.answer(p, sdp)
				if err != nil {
					s.peerError(room)
					continue
				}
				if offerStats.filtered > 0 {
					p.remoteFiltered.Add(int32(offerStats.filtered))
				}
				for _, candidate := range embedded {
					p.addCandidate(candidate)
				}
				if err := writeSignal(room.ctx, ws, signalMessage{ClientID: id, Type: "answer", SDP: answer}); err != nil {
					return err
				}
			case p != nil && msg.Type == "candidate" && msg.Candidate != nil:
				p.addCandidate(*msg.Candidate)
			}
		case candidate := <-candidates:
			id := candidate.peer.clientID
			if current, _ := s.lookupPeer(room, id); candidate.peer == current {
				if err := writeSignal(room.ctx, ws, signalMessage{ClientID: id, Type: "candidate", Candidate: &candidate.init}); err != nil {
					return err
				}
			}
		case <-keepalive.C:
			if err := writeSignal(room.ctx, ws, signalMessage{Type: "keepalive"}); err != nil {
				return err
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

func (s *Service) replacePeer(room *pairing, id string, old *peer, candidates chan<- localCandidate) *peer {
	return s.replacePeerWithRoute(room, id, routeCloud, old, candidates)
}

func (s *Service) replacePeerWithRoute(room *pairing, id, route string, old *peer, candidates chan<- localCandidate) *peer {
	s.resetPeer(room, old)
	p, err := s.newPeerWithRoute(room, id, route, candidates)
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

func (s *Service) resetPeer(room *pairing, old *peer) {
	s.mu.Lock()
	if old == nil || room.peers[old.clientID] != old {
		s.mu.Unlock()
		return
	}
	s.detachPeerLocked(room, old)
	s.mu.Unlock()
	s.closePeer(old)
}

func (s *Service) resetUnconnectedPeer(room *pairing, clientID string) {
	s.mu.Lock()
	old := room.peers[clientID]
	if old == nil || old.connected {
		s.mu.Unlock()
		return
	}
	s.detachPeerLocked(room, old)
	s.mu.Unlock()
	s.closePeer(old)
}

func (s *Service) detachPeerLocked(room *pairing, old *peer) {
	delete(room.peers, old.clientID)
	if s.room == room {
		room.controlDirty = true
		s.reconcileLocked(room)
	}
}

func (s *Service) closePeer(old *peer) {
	if old == nil {
		return
	}
	s.mu.Lock()
	fields := old.logFields()
	pcmOpen := old.pcmOpen
	s.mu.Unlock()
	old.cancel()
	old.fileRx.close()
	s.computeProxy.cancelForPeer(old)
	s.syncRemote()
	extra := ""
	if summary := candidatePairSummary(old.pc); summary != "" {
		extra = ", " + summary
	}
	if pcmOpen {
		log.Printf("phonemic: pcm16 closed with peer (%s%s)", fields, extra)
	}
	log.Printf("phonemic: closing peer (%s%s)", fields, extra)
	_ = old.pc.Close()
}

func (s *Service) newPeer(room *pairing, id string, candidates chan<- localCandidate) (*peer, error) {
	return s.newPeerWithRoute(room, id, routeCloud, candidates)
}

func (s *Service) newPeerWithRoute(room *pairing, id, route string, candidates chan<- localCandidate) (*peer, error) {
	pc, err := lanPeerConnectionWithTCPMux(s.ensureTCPMux())
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(room.ctx)
	p := &peer{
		clientID:     id,
		route:        route,
		pc:           pc,
		ctx:          ctx,
		cancel:       cancel,
		fileRx:       &fileReceiver{},
		kicked:       make(chan struct{}),
		signalClosed: make(chan struct{}),
		resolving:    make(chan struct{}, 16),
	}
	pc.OnICECandidate(func(candidate *webrtc.ICECandidate) {
		if candidate == nil || !selectedLAN(candidate) {
			return
		}
		if candidate.Protocol == webrtc.ICEProtocolTCP {
			p.localTCP.Add(1)
		} else {
			p.localUDP.Add(1)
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
		if s.room == room && room.peers[id] == p {
			extra := ""
			if state == webrtc.PeerConnectionStateConnected || state == webrtc.PeerConnectionStateFailed || state == webrtc.PeerConnectionStateClosed {
				if summary := candidatePairSummary(p.pc); summary != "" {
					extra = ", " + summary
				}
			}
			if state == webrtc.PeerConnectionStateFailed {
				extra += ", " + p.candidateSummary()
			}
			log.Printf("phonemic: peer %s (%s%s)", state, p.logFields(), extra)
			s.updateMediaStateLocked(room, p)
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
	room.peers[id] = p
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
	address, isTCP, ok := candidateInfo(candidate.Candidate)
	if !ok {
		p.remoteFiltered.Add(1)
		return
	}
	if isTCP {
		p.remoteTCP.Add(1)
	} else {
		p.remoteUDP.Add(1)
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
	if s.room != room || len(room.peers) == 0 {
		s.mu.Unlock()
		return
	}
	var peers []*peer
	for _, current := range room.peers {
		state := current.pc.ConnectionState()
		if state == webrtc.PeerConnectionStateFailed || state == webrtc.PeerConnectionStateClosed ||
			current.pcm != nil && current.pcm.ReadyState() == webrtc.DataChannelStateClosed {
			s.detachPeerLocked(room, current)
			current.notifySignalClose()
			go s.closePeer(current)
			continue
		}
		s.updateMediaStateLocked(room, current)
		peers = append(peers, current)
	}
	changed := s.state.Packets != s.publishedPackets
	s.publishedPackets = s.state.Packets
	if s.state.Level != 0 && now.Sub(s.lastPCM) >= 200*time.Millisecond {
		s.silenceLocked()
		changed = true
	}
	if changed {
		s.notifyLocked()
	}
	s.mu.Unlock()
	for _, current := range peers {
		s.sendHostInfo(room, current)
	}
}

type controlMessage struct {
	Type  string `json:"type"`
	Muted *bool  `json:"muted,omitempty"`
}

type hostInfoMessage struct {
	Type               string   `json:"type"`
	HostName           string   `json:"hostName"`
	ComputePort        int      `json:"computePort,omitempty"`
	HostOS             string   `json:"hostOS,omitempty"`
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
	s.mu.Unlock()
	s.refreshHostInfo()
}

func (s *Service) SetUpdateReadyVersion(version string) {
	s.mu.Lock()
	if s.updateReadyVersion == version {
		s.mu.Unlock()
		return
	}
	s.updateReadyVersion = version
	s.mu.Unlock()
	s.refreshHostInfo()
}

func (s *Service) SetMinMobileVersion(version string) {
	s.mu.Lock()
	s.minMobileVersion = strings.TrimSpace(version)
	s.mu.Unlock()
}

// Refresh addresses even while the same WebRTC candidate remains selected.
func (s *Service) refreshInterfaces(room *pairing) {
	name, ips := s.hostInfo()
	s.mu.Lock()
	if room != s.room || (name == s.state.HostName && slices.Equal(ips, s.state.LocalIPs)) {
		s.mu.Unlock()
		return
	}
	oldName := s.state.HostName
	oldIPs := slices.Clone(s.state.LocalIPs)
	s.state.HostName, s.state.LocalIPs = name, ips
	s.refreshQRLocked()
	s.notifyLocked()
	s.mu.Unlock()
	removed, added := diffStrings(oldIPs, ips)
	log.Printf("phonemic: host interfaces changed (host=%q, oldHost=%q, old=%v, new=%v, added=%v, removed=%v)", name, oldName, oldIPs, ips, added, removed)
	s.refreshHostInfo()
}

func diffStrings(oldList, newList []string) (removed, added []string) {
	for _, v := range oldList {
		if !slices.Contains(newList, v) {
			removed = append(removed, v)
		}
	}
	for _, v := range newList {
		if !slices.Contains(oldList, v) {
			added = append(added, v)
		}
	}
	return removed, added
}

func (s *Service) refreshHostInfo() {
	s.mu.Lock()
	room := s.room
	var peers []*peer
	if room != nil {
		for _, current := range room.peers {
			peers = append(peers, current)
		}
	}
	s.mu.Unlock()
	for _, current := range peers {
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
	if s.room != room || room.peers[current.clientID] != current || control == nil || control.ReadyState() != webrtc.DataChannelStateOpen ||
		current.hostSent && current.lastHostIP == current.connectedIP {
		s.mu.Unlock()
		return
	}
	info := s.hostInfoLocked(room, current.connectedIP)
	s.mu.Unlock()
	if data, err := json.Marshal(info); err == nil && control.SendText(string(data)) == nil {
		current.hostSent, current.lastHostIP = true, info.ConnectedIP
	}
}

func (s *Service) hostInfoLocked(room *pairing, connectedIP string) hostInfoMessage {
	return hostInfoMessage{
		Type:               "host-info",
		HostName:           s.state.HostName,
		ComputePort:        room.computePort,
		HostOS:             runtime.GOOS,
		LocalIPs:           s.state.LocalIPs,
		ConnectedIP:        connectedIP,
		ScreenWidth:        s.screenWidth,
		ScreenHeight:       s.screenHeight,
		AppVersion:         s.appVersion,
		ProtocolVersion:    s.protocolVersion,
		UpdateReadyVersion: s.updateReadyVersion,
	}
}

func (s *Service) SetMuted(muted bool) error {
	return s.sendControl(controlMessage{Type: "mute", Muted: &muted})
}

func (s *Service) sendControl(msg controlMessage) error {
	s.mu.Lock()
	if !s.state.Control || s.room == nil || s.room.controller == nil {
		s.mu.Unlock()
		return errControl
	}
	p := s.room.controller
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
			if msg.IsString && len(msg.Data) <= maxExtendedControlBytes {
				if len(msg.Data) <= 4096 && s.receiveIME(room, p, dc, msg.Data) {
					return
				}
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
	case "diag":
		s.attachDiagChannel(room, p, dc)
		return
	default:
		return
	}
	s.mu.Lock()
	if s.room != room || room.peers[p.clientID] != p {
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
		if s.room != room || room.peers[p.clientID] != p {
			return false
		}
		s.updateMediaStateLocked(room, p)
		return true
	}
	dc.OnClose(func() { update() })
	dc.OnOpen(func() {
		if update() && dc.Label() == "control" {
			s.sendHostInfo(room, p)
			s.replayCaption(dc, "")
			s.replayObserver(dc)
		}
	})
	update()
}

func (s *Service) updateMediaStateLocked(room *pairing, p *peer) {
	state := p.pc.ConnectionState()
	pcmOpen := channelOpen(p.pcm)
	if p.pcmOpen != pcmOpen {
		if pcmOpen {
			extra := ""
			if summary := candidatePairSummary(p.pc); summary != "" {
				extra = ", " + summary
			}
			log.Printf("phonemic: pcm16 open (%s%s)", p.logFields(), extra)
		} else {
			log.Printf("phonemic: pcm16 closed (%s)", p.logFields())
		}
		p.pcmOpen = pcmOpen
	}
	// An ICE disconnect may recover while SCTP remains open.
	localIP, ip := selectedIPs(p.pc)
	p.connectedIP = localIP
	connected := ip != "" && pcmOpen && (state == webrtc.PeerConnectionStateConnected ||
		(state == webrtc.PeerConnectionStateDisconnected && p.connected))
	controlOpen := channelOpen(p.control)
	if !connected || !controlOpen || state != webrtc.PeerConnectionStateConnected {
		p.ime.clear()
		if room.controller == p {
			s.remote.appSwitch.cancelForPeer(p, "disconnected", true)
		}
	}
	if p.connected != connected || p.controlOpen != controlOpen {
		room.controlDirty = true
	}
	p.controlOpen = controlOpen
	if connected && (!p.connected || p.peerIP != ip) {
		if p.deviceID != "" {
			for id, old := range room.peers {
				if old != p && old.deviceID == p.deviceID {
					delete(room.peers, id)
					room.controlDirty = true
					if room.controller == old {
						s.setControllerLocked(room, p)
					}
					if room.pendingControl != nil && room.pendingControl.requester == old {
						room.pendingControl.requester = p
					}
					old.notifySignalClose()
					log.Printf("phonemic: closing stale peer for same device (stale=%s, active=%s)", old.logFields(), p.logFields())
					go s.closePeer(old)
				}
			}
		}
		s.state.ErrorKey = ""
		if device := s.access.find(p.deviceID); device != nil {
			next := *device
			next.IP, next.LastConnected = ip, time.Now().UTC()
			if s.access.save(next) != nil {
				s.state.ErrorKey = "phoneMic.deviceError"
			}
		}
	}
	p.connected, p.peerIP = connected, ip
	if !connected && room.controller == p && (state == webrtc.PeerConnectionStateFailed || state == webrtc.PeerConnectionStateClosed || state == webrtc.PeerConnectionStateConnected && ip == "") {
		s.state.ErrorKey = "phoneMic.peerError"
	}
	s.reconcileLocked(room)
}

func (s *Service) receiveControl(room *pairing, p *peer, dc *webrtc.DataChannel, data []byte) {
	msg, ok := parseControl(data)
	if !ok {
		return
	}
	s.mu.Lock()
	if s.room != room || room.peers[p.clientID] != p || p.control != dc {
		s.mu.Unlock()
		return
	}
	switch msg.Type {
	case "request-control", "cancel-control-request", "yield-control":
		s.negotiateControlLocked(room, p, msg.Type)
		s.mu.Unlock()
		s.syncRemote()
		return
	case "mute-state":
		p.muted = msg.Muted
		if room.controller != p {
			s.mu.Unlock()
			return
		}
	default:
		if room.controller != p {
			s.mu.Unlock()
			_ = dc.SendText(`{"type":"remote-error","code":"not_controller"}`)
			if msg.Type == "dictation" {
				s.replayCaption(dc, msg.Action)
			}
			return
		}
		exempt := msg.Type == "mouse-up" ||
			msg.Type == "compute-proxy" ||
			(msg.Type == "screen" && msg.Action == "stop") ||
			(msg.Type == "app-switch" && (msg.Action == "commit" || msg.Action == "cancel"))
		allowed := exempt || p.controlRate.allow(time.Now(), 60)
		msg.ControlEpoch = p.controlEpoch
		s.mu.Unlock()
		if !allowed {
			if msg.Type == "dictation" {
				s.replayCaption(dc, msg.Action)
			}
			return
		}
		if msg.Type == "compute-proxy" {
			s.handleComputeProxy(room, p, dc, msg.ComputeProxy)
			return
		}
		if msg.Type == "screen" || msg.Type == "screen-stats" || msg.Type == "screen-select" {
			s.dispatchScreen(room, p, dc, msg)
			return
		}
		s.dispatchRemote(room, p, dc, msg)
		return
	}
	defer s.mu.Unlock()
	s.state.Muted = msg.Muted
	if s.state.Muted {
		s.silenceLocked()
	}
	s.notifyLocked()
}
