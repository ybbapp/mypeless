package screenudp

import (
	"crypto/cipher"
	"errors"
	"time"
)

type Frame struct {
	ID        uint32
	Codec     uint8
	Keyframe  bool
	Timestamp time.Time
	Payload   []byte
}

type NACK struct {
	FrameID  uint32
	Missing  []uint16
	Keyframe bool
}

type Sender struct {
	cfg  Config
	aead cipher.AEAD
}

func NewSender(cfg Config) (*Sender, error) {
	cfg = cfg.normalized()
	a, err := newAEAD(cfg.Key)
	if err != nil {
		return nil, err
	}
	return &Sender{cfg: cfg, aead: a}, nil
}

func (s *Sender) Packetize(frame Frame) ([][]byte, Header, error) {
	if len(frame.Payload) == 0 {
		return nil, Header{}, errors.New("screenudp: empty frame")
	}
	if len(frame.Payload) > 65535 {
		return nil, Header{}, ErrFrameTooLarge
	}
	mtu := s.cfg.MTU
	overhead := headerSize
	if s.aead != nil {
		overhead += 16
	}
	shardSize := mtu - overhead
	if shardSize < 64 {
		return nil, Header{}, ErrFrameTooLarge
	}
	data := (len(frame.Payload) + shardSize - 1) / shardSize
	parity := int(float64(data)*s.cfg.ParityRate + 0.999999)
	if parity < s.cfg.MinParityShards {
		parity = s.cfg.MinParityShards
	}
	if data+parity > 255 {
		return nil, Header{}, ErrFrameTooLarge
	}
	shards := make([][]byte, data+parity)
	for i := 0; i < data; i++ {
		shards[i] = make([]byte, shardSize)
		start := i * shardSize
		end := start + shardSize
		if end > len(frame.Payload) {
			end = len(frame.Payload)
		}
		copy(shards[i], frame.Payload[start:end])
	}
	for i := data; i < len(shards); i++ {
		shards[i] = make([]byte, shardSize)
	}
	encodeParity(shards, data, parity)
	id := frame.ID
	if id == 0 {
		id = randomFrameID()
	}
	ts := frame.Timestamp
	if ts.IsZero() {
		ts = time.Now()
	}
	h := Header{FrameID: id, Codec: frame.Codec, ShardSize: uint16(shardSize), DataShards: uint8(data), ParityShards: uint8(parity), TimestampUS: uint64(ts.UnixMicro()), PayloadLen: uint16(len(frame.Payload))}
	if frame.Keyframe {
		h.Flags |= FlagKeyframe
	}
	packets := make([][]byte, len(shards))
	for i, shard := range shards {
		h.FragIndex = uint16(i)
		var err error
		packets[i], err = encodePacket(h, shard, s.aead)
		if err != nil {
			return nil, Header{}, err
		}
		if len(packets[i]) > s.cfg.MTU {
			return nil, Header{}, ErrFrameTooLarge
		}
	}
	return packets, h, nil
}

type Receiver struct {
	cfg    Config
	aead   cipher.AEAD
	frames map[uint32]*assembly
}
type assembly struct {
	h        Header
	shards   [][]byte
	present  []bool
	received int
	first    time.Time
}

func NewReceiver(cfg Config) (*Receiver, error) {
	cfg = cfg.normalized()
	a, err := newAEAD(cfg.Key)
	if err != nil {
		return nil, err
	}
	return &Receiver{cfg: cfg, aead: a, frames: make(map[uint32]*assembly)}, nil
}

func (r *Receiver) AddPacket(raw []byte) (*Frame, *NACK, error) {
	h, payload, err := decodePacket(raw, r.aead)
	if err != nil {
		return nil, nil, err
	}
	total := int(h.DataShards) + int(h.ParityShards)
	if int(h.FragIndex) >= total || len(payload) != int(h.ShardSize) {
		return nil, nil, ErrMalformedPacket
	}
	a := r.frames[h.FrameID]
	if a == nil {
		a = &assembly{h: h, shards: make([][]byte, total), present: make([]bool, total), first: time.Now()}
		r.frames[h.FrameID] = a
	}
	if a.h.DataShards != h.DataShards || a.h.ParityShards != h.ParityShards {
		return nil, nil, ErrMalformedPacket
	}
	if !a.present[h.FragIndex] {
		a.shards[h.FragIndex] = append([]byte(nil), payload...)
		a.present[h.FragIndex] = true
		a.received++
	}
	if a.received < int(h.DataShards) {
		return nil, nil, nil
	}
	if err := reconstruct(a.shards, a.present, int(h.DataShards), int(h.ParityShards)); err != nil {
		return nil, r.makeNACK(a), nil
	}
	out := make([]byte, 0, int(h.PayloadLen))
	for i := 0; i < int(h.DataShards); i++ {
		out = append(out, a.shards[i]...)
	}
	out = out[:h.PayloadLen]
	delete(r.frames, h.FrameID)
	return &Frame{ID: h.FrameID, Codec: h.Codec, Keyframe: h.Flags&FlagKeyframe != 0, Timestamp: time.UnixMicro(int64(h.TimestampUS)), Payload: out}, nil, nil
}

func (r *Receiver) makeNACK(a *assembly) *NACK {
	n := &NACK{FrameID: a.h.FrameID, Keyframe: a.h.Flags&FlagKeyframe != 0}
	for i, ok := range a.present {
		if !ok {
			n.Missing = append(n.Missing, uint16(i))
		}
	}
	if len(n.Missing) > int(a.h.ParityShards) {
		n.Keyframe = true
	}
	return n
}

func (r *Receiver) Expire(before time.Time) []*NACK {
	var out []*NACK
	for id, a := range r.frames {
		if a.first.Before(before) {
			out = append(out, r.makeNACK(a))
			delete(r.frames, id)
		}
	}
	return out
}
