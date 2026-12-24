package screenudp

import (
	"encoding/binary"
	"errors"
	"net"
	"sync"
	"time"
)

var ErrFallback = errors.New("screenudp: UDP did not become ready before fallback deadline")

const (
	controlHello byte = 1
	controlNACK  byte = 2
	controlKey   byte = 3
)

type Session struct {
	conn     *net.UDPConn
	peer     *net.UDPAddr
	peerMu   sync.RWMutex
	sender   *Sender
	receiver *Receiver
	cacheMu  sync.Mutex
	cache    map[uint32][][]byte
}

func (s *Session) HasPeer() bool {
	if s == nil {
		return false
	}
	s.peerMu.RLock()
	defer s.peerMu.RUnlock()
	return s.peer != nil
}
func (s *Session) peerAddr() *net.UDPAddr {
	s.peerMu.RLock()
	defer s.peerMu.RUnlock()
	if s.peer == nil {
		return nil
	}
	cp := *s.peer
	return &cp
}

func Listen(cfg Config) (*Session, error) {
	c, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4zero})
	if err != nil {
		return nil, err
	}
	s, err := newSession(c, cfg)
	if err != nil {
		c.Close()
		return nil, err
	}
	return s, nil
}
func Dial(addr *net.UDPAddr, cfg Config) (*Session, error) {
	c, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4zero})
	if err != nil {
		return nil, err
	}
	s, err := newSession(c, cfg)
	if err != nil {
		c.Close()
		return nil, err
	}
	s.peerMu.Lock()
	s.peer = addr
	s.peerMu.Unlock()
	if _, err = s.conn.WriteToUDP([]byte{controlHello}, addr); err != nil {
		s.Close()
		return nil, err
	}
	return s, nil
}
func newSession(c *net.UDPConn, cfg Config) (*Session, error) {
	send, err := NewSender(cfg)
	if err != nil {
		return nil, err
	}
	recv, err := NewReceiver(cfg)
	if err != nil {
		return nil, err
	}
	return &Session{conn: c, sender: send, receiver: recv, cache: make(map[uint32][][]byte)}, nil
}
func (s *Session) Addr() *net.UDPAddr {
	if s == nil || s.conn == nil {
		return nil
	}
	a := s.conn.LocalAddr().(*net.UDPAddr)
	if a.IP == nil || a.IP.IsUnspecified() {
		a = &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: a.Port}
	}
	return a
}
func (s *Session) Close() error {
	if s == nil || s.conn == nil {
		return nil
	}
	return s.conn.Close()
}
func (s *Session) Send(frame Frame) error {
	peer := s.peerAddr()
	if peer == nil {
		return errors.New("screenudp: no peer handshake")
	}
	packets, h, err := s.sender.Packetize(frame)
	if err != nil {
		return err
	}
	s.cacheMu.Lock()
	s.cache[h.FrameID] = packets
	for id := range s.cache {
		if id+8 < h.FrameID {
			delete(s.cache, id)
		}
	}
	s.cacheMu.Unlock()
	for _, p := range packets {
		if _, err = s.conn.WriteToUDP(p, peer); err != nil {
			return err
		}
	}
	return nil
}
func (s *Session) Receive(timeout time.Duration) (*Frame, error) {
	if timeout > 0 {
		_ = s.conn.SetReadDeadline(time.Now().Add(timeout))
	}
	buf := make([]byte, MaxPacketSize+64)
	for {
		n, addr, err := s.conn.ReadFromUDP(buf)
		if err != nil {
			return nil, err
		}
		if len(buf[:n]) == 1 && buf[0] == controlHello {
			s.peerMu.Lock()
			s.peer = addr
			s.peerMu.Unlock()
			_, _ = s.conn.WriteToUDP([]byte{controlHello}, addr)
			continue
		}
		if len(buf[:n]) >= 3 && buf[0] == controlNACK {
			s.retransmit(buf[:n])
			continue
		}
		if s.peerAddr() == nil {
			s.peerMu.Lock()
			s.peer = addr
			s.peerMu.Unlock()
		}
		got, nack, err := s.receiver.AddPacket(buf[:n])
		if err != nil {
			continue
		}
		if nack != nil {
			s.sendNACK(nack)
		}
		if got != nil {
			return got, nil
		}
	}
}
func (s *Session) sendNACK(n *NACK) {
	b := make([]byte, 7+2*len(n.Missing))
	b[0] = controlNACK
	binary.BigEndian.PutUint32(b[1:5], n.FrameID)
	b[5] = byte(len(n.Missing))
	if n.Keyframe {
		b[6] = 1
	}
	for i, v := range n.Missing {
		binary.BigEndian.PutUint16(b[7+i*2:], v)
	}
	if peer := s.peerAddr(); peer != nil {
		_, _ = s.conn.WriteToUDP(b, peer)
	}
}
func (s *Session) retransmit(b []byte) {
	if len(b) < 7 {
		return
	}
	id := binary.BigEndian.Uint32(b[1:5])
	count := int(b[5])
	s.cacheMu.Lock()
	packets := s.cache[id]
	s.cacheMu.Unlock()
	for i := 0; i < count && 7+i*2 <= len(b); i++ {
		idx := int(binary.BigEndian.Uint16(b[7+i*2:]))
		if idx < len(packets) {
			if peer := s.peerAddr(); peer != nil {
				_, _ = s.conn.WriteToUDP(packets[idx], peer)
			}
		}
	}
}

func WaitForUDP(s *Session, d time.Duration) error {
	if s == nil {
		return ErrFallback
	}
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if s.peer != nil {
			return nil
		}
		time.Sleep(time.Millisecond)
	}
	return ErrFallback
}

// WaitForPeer completes the lightweight hello handshake without consuming
// media frames, allowing the sender to begin transmitting immediately after
// the receiver dials.
func (s *Session) WaitForPeer(timeout time.Duration) error {
	if s == nil || s.conn == nil {
		return ErrFallback
	}
	_ = s.conn.SetReadDeadline(time.Now().Add(timeout))
	buf := make([]byte, 64)
	for {
		n, addr, err := s.conn.ReadFromUDP(buf)
		if err != nil {
			return ErrFallback
		}
		if n == 1 && buf[0] == controlHello {
			s.peerMu.Lock()
			s.peer = addr
			s.peerMu.Unlock()
			_, _ = s.conn.WriteToUDP([]byte{controlHello}, addr)
			return nil
		}
	}
}
