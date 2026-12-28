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

func (s *Service) serveDirectSignalWithEndpoints(room *pairing, ws *websocket.Conn, clientID string, directLocalIP, directRemoteIP netip.Addr) error {
	prioritizer := newCandidatePrioritizer(directLocalIP, directRemoteIP)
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

	candidates := make(chan localCandidate, 128)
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
				p.addCandidate(prioritizeRemoteCandidateInit(*msg.Candidate, prioritizer))
			}
		case candidate := <-candidates:
			if current, _ := s.lookupPeer(room, clientID); candidate.peer == current {
				init := prioritizeCandidateInit(candidate.init, prioritizer)
				if err := writeSignal(ctx, ws, signalMessage{Type: "candidate", Candidate: &init}); err != nil {
					return err
				}
			}
		case <-keepalive.C:
			if err := writeSignal(ctx, ws, signalMessage{Type: "keepalive"}); err != nil {
				return err
			}
		}
	}
}
