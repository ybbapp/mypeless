package sync

import (
	"context"
	"encoding/json"
	"net"
	"strconv"
	"time"

	"github.com/ybbapp/mypeless/internal/domain"
)

var discoveryGroup = &net.UDPAddr{IP: net.IPv4(239, 255, 77, 89), Port: 47789}

const probeMessage = "mypeless-config-v1"

func (s *LANShare) advertise() {
	data, _ := json.Marshal(s.peer)
	var buf [64]byte
	s.udp.SetReadDeadline(s.ExpiresAt)
	for {
		n, from, err := s.udp.ReadFromUDP(buf[:])
		if err != nil {
			return
		}
		if string(buf[:n]) != probeMessage {
			continue
		}
		s.mu.Lock()
		done := s.token != "" || s.attempts >= 5
		s.mu.Unlock()
		if done {
			return
		}
		s.udp.WriteToUDP(data, from)
	}
}

func discoverLAN(ctx context.Context) []domain.PeerConfigSummary {
	socket, err := net.ListenUDP("udp4", nil)
	if err != nil {
		return nil
	}
	defer socket.Close()
	stop := context.AfterFunc(ctx, func() { socket.Close() })
	defer stop()
	socket.SetDeadline(time.Now().Add(150 * time.Millisecond))
	socket.WriteToUDP([]byte(probeMessage), discoveryGroup)
	socket.WriteToUDP([]byte(probeMessage), &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: discoveryGroup.Port})
	var peers []domain.PeerConfigSummary
	seen := map[string]bool{}
	var data [summaryLimit + 1]byte
	for len(peers) < 64 {
		n, from, err := socket.ReadFromUDP(data[:])
		if err != nil {
			break
		}
		var peer domain.PeerConfigSummary
		if n > summaryLimit || json.Unmarshal(data[:n], &peer) != nil || !validID(peer.DeviceID) || seen[peer.DeviceID] || peer.Transport != domain.PeerLAN {
			continue
		}
		port, err := strconv.ParseUint(peer.Address, 10, 16)
		if err != nil || port == 0 {
			continue
		}
		// Only connect back to the responder. Never accept a host or URL from metadata.
		peer.Address = net.JoinHostPort(from.IP.String(), peer.Address)
		seen[peer.DeviceID] = true
		peers = append(peers, peer)
	}
	return peers
}
