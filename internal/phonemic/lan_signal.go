package phonemic

import (
	"context"
	"crypto/rand"
	"log"
	"net/http"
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
	log.Printf("phonemic: direct LAN signaling connected (client=%s)", clientID)
	_ = s.serveDirectSignal(room, ws, clientID)
}

func (s *Service) serveDirectSignal(room *pairing, ws *websocket.Conn, clientID string) error {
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
	for {
		select {
		case kicked := <-room.kicks:
			if kicked.clientID != clientID {
				// Re-queue kicks intended for another peer so other loops observe them.
				select {
				case room.kicks <- kicked:
				default:
				}
				continue
			}
			if current, _ := s.lookupPeer(room, clientID); current == nil {
				challenge = ""
				_ = writeSignal(ctx, ws, signalMessage{Type: "access", Action: "kicked"})
				return nil
			}
		case <-room.ctx.Done():
			return room.ctx.Err()
		case <-readDone:
			return readErr
		case <-idle.C:
			return context.DeadlineExceeded
		case msg := <-incoming:
			idle.Reset(idleLimit)
			p, healthy := s.lookupPeer(room, clientID)
			reject := func(reason string) error {
				if !healthy {
					s.resetPeer(room, p)
				}
				return writeSignal(ctx, ws, signalMessage{Type: "access", Action: reason})
			}
			switch {
			case msg.Type == "keepalive":
				// Heartbeat from mobile client; idle timer already reset above.
			case msg.Type == "ready":
				challenge = ""
				if !healthy {
					s.replacePeer(room, clientID, p, candidates)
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
				}
			case msg.Type == "offer":
				device, invalidReason := msg.verifyIdentity(challenge)
				challenge = ""
				sdp, embedded, err := filterOffer(msg.SDP)
				if invalidReason != "" {
					if err := reject("denied"); err != nil {
						return err
					}
					continue
				}
				if err != nil {
					s.peerError(room)
					continue
				}
				needsReplace := p == nil || p.needsReplacement(sdp)
				if status, _ := s.checkDeviceAccess(room, p, device); status != Approved {
					if err := reject(status); err != nil {
						return err
					}
					continue
				}
				if needsReplace {
					next := s.replacePeer(room, clientID, p, candidates)
					if p != nil && next != nil {
						next.pending = p.pending
					}
					p = next
				}
				if p == nil {
					continue
				}
				if !s.bindPeerDevice(room, p, device.DeviceID) {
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
				for _, candidate := range embedded {
					p.addCandidate(candidate)
				}
				if err := writeSignal(ctx, ws, signalMessage{Type: "answer", SDP: answer}); err != nil {
					return err
				}
			case p != nil && msg.Type == "candidate" && msg.Candidate != nil:
				p.addCandidate(*msg.Candidate)
			}
		case candidate := <-candidates:
			if current, _ := s.lookupPeer(room, clientID); candidate.peer == current {
				if err := writeSignal(ctx, ws, signalMessage{Type: "candidate", Candidate: &candidate.init}); err != nil {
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
