package screenudp

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
)

const (
	MaxPacketSize = 1200
	headerSize    = 25
	magic         = 0x5355
	version       = 1
	FlagKeyframe  = 1 << 0
	FlagEncrypted = 1 << 1
)

var (
	ErrMalformedPacket = errors.New("screenudp: malformed packet")
	ErrFrameTooLarge   = errors.New("screenudp: frame is too large")
	ErrAuthFailed      = errors.New("screenudp: authentication failed")
)

type Config struct {
	MTU             int
	ParityRate      float64
	MinParityShards int
	Key             []byte
}

func (c Config) normalized() Config {
	if c.MTU <= 0 || c.MTU > MaxPacketSize {
		c.MTU = MaxPacketSize
	}
	if c.ParityRate <= 0 {
		c.ParityRate = .125
	}
	if c.MinParityShards < 1 {
		c.MinParityShards = 1
	}
	return c
}

type Header struct {
	FrameID      uint32
	Codec        uint8
	Flags        uint8
	FragIndex    uint16
	DataShards   uint8
	ParityShards uint8
	TimestampUS  uint64
	PayloadLen   uint16
	ShardSize    uint16
}

func (h Header) marshal(dst []byte) {
	binary.BigEndian.PutUint16(dst[0:2], magic)
	dst[2] = version
	binary.BigEndian.PutUint32(dst[3:7], h.FrameID)
	dst[7], dst[8] = h.Codec, h.Flags
	binary.BigEndian.PutUint16(dst[9:11], h.FragIndex)
	dst[11], dst[12] = h.DataShards, h.ParityShards
	binary.BigEndian.PutUint64(dst[13:21], h.TimestampUS)
	binary.BigEndian.PutUint16(dst[21:23], h.PayloadLen)
	binary.BigEndian.PutUint16(dst[23:25], h.ShardSize)
}

func parseHeader(src []byte) (Header, error) {
	if len(src) < headerSize || binary.BigEndian.Uint16(src) != magic || src[2] != version {
		return Header{}, ErrMalformedPacket
	}
	h := Header{FrameID: binary.BigEndian.Uint32(src[3:7]), Codec: src[7], Flags: src[8], FragIndex: binary.BigEndian.Uint16(src[9:11]), DataShards: src[11], ParityShards: src[12], TimestampUS: binary.BigEndian.Uint64(src[13:21]), PayloadLen: binary.BigEndian.Uint16(src[21:23]), ShardSize: binary.BigEndian.Uint16(src[23:25])}
	if h.DataShards == 0 || h.DataShards+h.ParityShards > 255 || h.ShardSize == 0 {
		return Header{}, ErrMalformedPacket
	}
	return h, nil
}

type Packet struct {
	Header Header
	Bytes  []byte
}

func newAEAD(key []byte) (cipher.AEAD, error) {
	if len(key) == 0 {
		return nil, nil
	}
	b, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("screenudp: key: %w", err)
	}
	return cipher.NewGCM(b)
}

func nonce(h Header) []byte {
	n := make([]byte, 12)
	binary.BigEndian.PutUint32(n, h.FrameID)
	binary.BigEndian.PutUint64(n[4:], h.TimestampUS)
	n[10] ^= byte(h.FragIndex >> 8)
	n[11] ^= byte(h.FragIndex)
	return n
}

func encodePacket(h Header, payload []byte, aead cipher.AEAD) ([]byte, error) {
	if aead != nil {
		h.Flags |= FlagEncrypted
	}
	buf := make([]byte, headerSize)
	h.marshal(buf)
	if aead != nil {
		buf = append(buf, aead.Seal(nil, nonce(h), payload, buf)...)
	} else {
		buf = append(buf, payload...)
	}
	if len(buf) > MaxPacketSize {
		return nil, ErrFrameTooLarge
	}
	return buf, nil
}

func decodePacket(raw []byte, aead cipher.AEAD) (Header, []byte, error) {
	h, err := parseHeader(raw)
	if err != nil {
		return Header{}, nil, err
	}
	payload := raw[headerSize:]
	if h.Flags&FlagEncrypted != 0 {
		if aead == nil {
			return Header{}, nil, ErrAuthFailed
		}
		payload, err = aead.Open(nil, nonce(h), payload, raw[:headerSize])
		if err != nil {
			return Header{}, nil, ErrAuthFailed
		}
	}
	maxPayload := int(h.ShardSize)
	if aead != nil && h.Flags&FlagEncrypted != 0 {
		maxPayload += aead.Overhead()
	}
	if len(payload) > maxPayload {
		return Header{}, nil, ErrMalformedPacket
	}
	return h, payload, nil
}

func randomFrameID() uint32 {
	var b [4]byte
	if _, err := rand.Read(b[:]); err == nil {
		return binary.BigEndian.Uint32(b[:])
	}
	return 1
}
