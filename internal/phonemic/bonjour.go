package phonemic

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"sync"
)

const bonjourServiceType = "_mypeless._tcp"

// computeToken derives the bearer secret shared with paired mobile clients.
// It matches the iOS/Watch formula: hex(sha256("mypeless-compute-v1:" + token)).
func computeToken(token string) string {
	sum := sha256.Sum256([]byte("mypeless-compute-v1:" + token))
	return hex.EncodeToString(sum[:])
}

// bonjourRID derives the 16-char lowercase hex room/host identifier advertised
// in DNS-SD TXT records without exposing the raw pairing token or roomCode.
// It matches the iOS/Watch formula: hex(sha256("mypeless-rid-v1:" + computeToken))[:16].
func bonjourRID(token string) string {
	if token == "" {
		return ""
	}
	ct := computeToken(token)
	sum := sha256.Sum256([]byte("mypeless-rid-v1:" + ct))
	return hex.EncodeToString(sum[:])[:16]
}

func bonjourChannel(channel string) string {
	if trimmed := strings.TrimSpace(channel); trimmed != "" {
		return trimmed
	}
	return "stable"
}

type bonjourMeta struct {
	channel string
	rid     string
}

var (
	bonjourMetaMu      sync.Mutex
	activeBonjourMeta  bonjourMeta
	hasBonjourMetaOnce bool
)

func advertiseWithMeta(advertise func(string, int) func(), host string, port int, channel, rid string) func() {
	bonjourMetaMu.Lock()
	prevMeta, prevSet := activeBonjourMeta, hasBonjourMetaOnce
	activeBonjourMeta = bonjourMeta{channel: channel, rid: rid}
	hasBonjourMetaOnce = true
	defer func() {
		activeBonjourMeta, hasBonjourMetaOnce = prevMeta, prevSet
		bonjourMetaMu.Unlock()
	}()
	return advertise(host, port)
}

func currentBonjourMeta() (channel, rid string, ok bool) {
	return activeBonjourMeta.channel, activeBonjourMeta.rid, hasBonjourMetaOnce
}

// encodeTXTRecord formats RFC 6763 DNS-SD TXT entries as length-prefixed strings.
// Entries exceeding 255 bytes are skipped to keep the record well-formed.
func encodeTXTRecord(entries []string) []byte {
	var out []byte
	for _, entry := range entries {
		if len(entry) == 0 || len(entry) > 255 {
			continue
		}
		out = append(out, byte(len(entry)))
		out = append(out, entry...)
	}
	return out
}

func bonjourTXTEntries(hostName, channel, rid string) []string {
	entries := []string{"v=1"}
	appendEntry := func(key, value string) {
		if value == "" {
			return
		}
		entry := key + "=" + value
		if len(entry) > 255 {
			return
		}
		entries = append(entries, entry)
	}
	appendEntry("host", hostName)
	appendEntry("ch", channel)
	appendEntry("rid", rid)
	return entries
}
