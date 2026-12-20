package imepack

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	Chunk = 8192
	Idle  = 10 * time.Second
)

type Message struct {
	Type   string `json:"type"`
	ID     uint32 `json:"id"`
	Source string `json:"source,omitempty"`
	Base   int    `json:"base,omitempty"`
	Format int    `json:"format,omitempty"`
	Rev    string `json:"rev,omitempty"`
	SHA    string `json:"sha,omitempty"`
	Bytes  int    `json:"bytes,omitempty"`
	Code   string `json:"code,omitempty"`
}

func (m Message) JSON() string { b, _ := json.Marshal(m); return string(b) }
func Text(data []byte) (Message, bool) {
	var m Message
	if len(data) > 4096 || !utf8.Valid(data) || json.Unmarshal(data, &m) != nil {
		return Message{}, false
	}
	return m, strings.HasPrefix(m.Type, "ime-")
}

func Hex(s string, n int) bool {
	if len(s) != 2*n || strings.ToLower(s) != s {
		return false
	}
	_, e := hex.DecodeString(s)
	return e == nil
}

func Code(desktop, mobile string) string {
	var raw []byte
	for _, sdp := range []string{desktop, mobile} {
		var fp string
		for line := range strings.Lines(sdp) {
			value, ok := strings.CutPrefix(strings.ToLower(strings.TrimSpace(line)), "a=fingerprint:sha-256 ")
			if !ok {
				continue
			}
			value = strings.ReplaceAll(value, ":", "")
			if !Hex(value, 32) || fp != "" && fp != value {
				return ""
			}
			fp = value
		}
		if fp == "" {
			return ""
		}
		b, _ := hex.DecodeString(fp)
		raw = append(raw, b...)
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:4])
}

func Frame(id uint32, offset int, data []byte) []byte {
	buf := make([]byte, 12, len(data)+12)
	copy(buf, "IMEB")
	le.PutUint32(buf[4:], id)
	le.PutUint32(buf[8:], uint32(offset))
	return append(buf, data...)
}

func AppendFrame(dst, frame []byte, id uint32, size int) ([]byte, bool) {
	if len(frame) <= 12 || len(frame) > 12+Chunk || string(frame[:4]) != "IMEB" || le.Uint32(frame[4:]) != id || le.Uint32(frame[8:]) != uint32(len(dst)) || len(dst)+len(frame)-12 > size || size > MaxPersonal {
		return nil, false
	}
	return append(dst, frame[12:]...), true
}
