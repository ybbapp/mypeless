package phonemic

import (
	"context"
	"crypto/rand"
	"log"
	"net"
	"net/http"
	"net/netip"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

func (s *Service) handleDirectLANSignal(room *pairing, w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		Subprotocols: []string{signalProtocol},
	})
	if err != nil {
		return
	}
	clientID := "lan-" + rand.Text()
	if len(clientID) > 20 {
		clientID = clientID[:20]
	}
	var localAddr net.Addr
	if v, ok := r.Context().Value(http.LocalAddrContextKey).(net.Addr); ok {
		localAddr = v
	}
	directLocalIP := parseNetAddrIP(localAddr)
	directRemoteIP := parseHostPortIP(r.RemoteAddr)
	log.Printf("phonemic: direct LAN signaling connected (client=%s, local=%s, remote=%s)", clientID, directLocalIP, r.RemoteAddr)
	_ = s.serveDirectSignalWithEndpoints(room, ws, clientID, directLocalIP, directRemoteIP)
}

func (s *Service) serveDirectSignal(room *pairing, ws *websocket.Conn, clientID string) error {
	return s.serveDirectSignalWithEndpoints(room, ws, clientID, netip.Addr{}, netip.Addr{})
}

var nonSameSubnetCandidateDelay = 300 * time.Millisecond

func (s *Service) serveDirectSignalWithEndpoints(room *pairing, ws *websocket.Conn, clientID string, directLocalIP, directRemoteIP netip.Addr) error {
	return s.serveDirectSignalWithCandidates(room, ws, clientID, newCandidatePrioritizer(directLocalIP, directRemoteIP), make(chan localCandidate, 128))
}

func (s *Service) serveDirectSignalWithCandidates(room *pairing, ws *websocket.Conn, clientID string, prioritizer *candidatePrioritizer, candidates chan localCandidate) error {
	ws.SetReadLimit(64 << 10)
	ctx, cancel := context.WithCancel(room.ctx)
	defer cancel()

	incoming := make(chan signalMessage)
	readDone := make(chan struct{})
	var readErr error
	go func() {
		defer close(readDone)
		readErr = readSignals(ctx, ws, incoming)
	}()
	defer func() {
		if room.ctx.Err() != nil {
			wctx, wcancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
			_ = wsjson.Write(wctx, ws, signalMessage{Type: "control", Action: "reset"})
			wcancel()
		}
		cancel()
		_ = ws.CloseNow()
		<-readDone
		s.resetUnconnectedPeer(room, clientID)
	}()

	if err := writeSignal(ctx, ws, signalMessage{Type: "ready"}); err != nil {
		return err
	}

	var (
		deferredCandidates []localCandidate
		deferTimer         *time.Timer
		deferTimerCh       <-chan time.Time
	)
	stopDeferTimer := func() {
		if deferTimer != nil {
			if !deferTimer.Stop() {
				select {
				case <-deferTimer.C:
				default:
				}
			}
			deferTimer = nil
		}
		deferTimerCh = nil
	}
	clearDeferred := func() {
		stopDeferTimer()
		deferredCandidates = nil
	}
	defer stopDeferTimer()
	scheduleDeferTimer := func() {
		if deferTimer != nil || len(deferredCandidates) == 0 {
			return
		}
		delay := nonSameSubnetCandidateDelay
		if delay <= 0 {
			delay = 300 * time.Millisecond
		}
		deferTimer = time.NewTimer(delay)
		deferTimerCh = deferTimer.C
	}
	flushPromotedDeferred := func() error {
		if len(deferredCandidates) == 0 {
			return nil
		}
		current, _ := s.lookupPeer(room, clientID)
		remaining := deferredCandidates[:0]
		for _, item := range deferredCandidates {
			if item.peer != current {
				continue
			}
			if prioritizer.shouldDeferLocalCandidate(item.init.Candidate) {
				remaining = append(remaining, item)
				continue
			}
			init := prioritizeCandidateInit(item.init, prioritizer)
			if err := writeSignal(ctx, ws, signalMessage{Type: "candidate", Candidate: &init}); err != nil {
				return err
			}
		}
		deferredCandidates = remaining
		if len(deferredCandidates) == 0 {
			stopDeferTimer()
		}
		return nil
	}
	flushAllDeferred := func() error {
		current, _ := s.lookupPeer(room, clientID)
		items := deferredCandidates
		deferredCandidates = nil
		stopDeferTimer()
		for _, item := range items {
			if item.peer != current {
				continue
			}
			init := prioritizeCandidateInit(item.init, prioritizer)
			if err := writeSignal(ctx, ws, signalMessage{Type: "candidate", Candidate: &init}); err != nil {
				return err
			}
		}
		return nil
	}

	keepalive := time.NewTicker(s.keepaliveInterval)
	defer keepalive.Stop()
	idleLimit := max(3*s.keepaliveInterval, 15*time.Second)
	idle := time.NewTimer(idleLimit)
	defer idle.Stop()

	challenge := ""
	var kickCh <-chan struct{}
	var closedCh <-chan struct{}
	watchPeer := func(p *peer) {
		if p == nil {
			kickCh = nil
			closedCh = nil
			return
		}
		kickCh = p.kicked
		closedCh = p.signalClosed
	}
	for {
		select {
		case <-kickCh:
			challenge = ""
			_ = writeSignal(ctx, ws, signalMessage{Type: "access", Action: "kicked"})
			return nil
		case <-closedCh:
			if isClosedChan(kickCh) {
				challenge = ""
				_ = writeSignal(ctx, ws, signalMessage{Type: "access", Action: "kicked"})
				return nil
			}
			log.Printf("phonemic: direct LAN peer closed, notifying client (client=%s)", clientID)
			challenge = ""
			_ = writeSignal(ctx, ws, signalMessage{Type: "left"})
			return nil
		case <-room.ctx.Done():
			return room.ctx.Err()
		case <-readDone:
			return readErr
		case <-idle.C:
			return context.DeadlineExceeded
		case msg := <-incoming:
			idle.Reset(idleLimit)
			p, healthy := s.lookupPeer(room, clientID)
			watchPeer(p)
			reject := func(reason string) error {
				if !healthy {
					s.resetPeer(room, p)
					watchPeer(nil)
				}
				return writeSignal(ctx, ws, signalMessage{Type: "access", Action: reason})
			}
			switch {
			case msg.Type == "keepalive":
				// Heartbeat from mobile client; idle timer already reset above.
			case msg.Type == "ready":
				challenge = ""
				if !healthy {
					clearDeferred()
					next := s.replacePeerWithRoute(room, clientID, routeLAN, p, candidates)
					watchPeer(next)
				}
			case msg.Type == "hello":
				challenge = rand.Text()
				reply := signalMessage{Type: "challenge", Challenge: challenge}
				if msg.Seq > 0 {
					reply.Seq = msg.Seq
				}
				if err := writeSignal(ctx, ws, reply); err != nil {
					return err
				}
			case msg.Type == "left" || (msg.Type == "control" && msg.Action == "reset"):
				challenge = ""
				if !healthy || msg.Type == "control" {
					clearDeferred()
					s.resetPeer(room, p)
					watchPeer(nil)
				}
			case msg.Type == "offer":
				device, invalidReason := msg.verifyIdentity(challenge)
				challenge = ""
				sdp, embedded, offerStats, err := filterOfferStats(msg.SDP)
				if invalidReason != "" {
					logDevice := "<invalid>"
					if validDeviceID.MatchString(msg.DeviceID) {
						logDevice = msg.DeviceID
					}
					log.Printf("phonemic: offer rejected (route=lan, client=%s, action=denied, device=%s, reason=%s)", clientID, logDevice, invalidReason)
					if err := reject("denied"); err != nil {
						return err
					}
					continue
				}
				if err != nil {
					log.Printf("phonemic: offer filter failed (route=lan, client=%s, device=%s)", clientID, device.DeviceID)
					s.peerError(room)
					continue
				}
				needsReplace := p == nil || p.needsReplacement(sdp)
				if status, reason := s.checkDeviceAccess(room, p, device); status != Approved {
					log.Printf("phonemic: offer rejected (route=lan, client=%s, action=%s, device=%s, reason=%s)", clientID, status, device.DeviceID, reason)
					if err := reject(status); err != nil {
						return err
					}
					continue
				}
				if needsReplace {
					clearDeferred()
					next := s.replacePeerWithRoute(room, clientID, routeLAN, p, candidates)
					if p != nil && next != nil {
						next.pending = p.pending
					}
					p = next
					watchPeer(p)
					prioritizer.resetRemoteHostIPs()
				}
				if p == nil {
					continue
				}
				if !s.bindPeerDevice(room, p, device.DeviceID) {
					log.Printf("phonemic: offer rejected (route=lan, client=%s, action=denied, device=%s, reason=bind peer device failed)", clientID, device.DeviceID)
					if err := reject("denied"); err != nil {
						return err
					}
					continue
				}
				answer, err := s.answer(p, sdp)
				if err != nil {
					log.Printf("phonemic: offer answer failed (route=lan, client=%s, device=%s)", clientID, device.DeviceID)
					s.peerError(room)
					continue
				}
				if offerStats.filtered > 0 {
					p.remoteFiltered.Add(int32(offerStats.filtered))
				}
				prioritizer.observeRemoteCandidates(embedded)
				for _, candidate := range embedded {
					p.addCandidate(prioritizeRemoteCandidateInit(candidate, prioritizer))
				}
				answer = prioritizeSDPCandidates(answer, prioritizer)
				if err := writeSignal(ctx, ws, signalMessage{Type: "answer", SDP: answer}); err != nil {
					return err
				}
			case p != nil && msg.Type == "candidate" && msg.Candidate != nil:
				prioritizer.observeRemoteCandidateInit(*msg.Candidate)
				if err := flushPromotedDeferred(); err != nil {
					return err
				}
				p.addCandidate(prioritizeRemoteCandidateInit(*msg.Candidate, prioritizer))
			}
		case candidate := <-candidates:
			if current, _ := s.lookupPeer(room, clientID); candidate.peer == current {
				if prioritizer.shouldDeferLocalCandidate(candidate.init.Candidate) {
					deferredCandidates = append(deferredCandidates, candidate)
					scheduleDeferTimer()
					continue
				}
				init := prioritizeCandidateInit(candidate.init, prioritizer)
				if err := writeSignal(ctx, ws, signalMessage{Type: "candidate", Candidate: &init}); err != nil {
					return err
				}
			}
		case <-deferTimerCh:
			if err := flushAllDeferred(); err != nil {
				return err
			}
		case <-keepalive.C:
			if err := writeSignal(ctx, ws, signalMessage{Type: "keepalive"}); err != nil {
				return err
			}
		}
	}
}
