package phonemic

import (
	"crypto/sha256"
	"encoding/hex"
	"runtime"
	"strconv"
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
	channel  string
	rid      string
	version  string
	protocol int
}

var (
	bonjourMetaMu      sync.Mutex
	activeBonjourMeta  bonjourMeta
	hasBonjourMetaOnce bool
)

func advertiseWithMeta(advertise func(string, int) func(), host string, port int, channel, rid string) func() {
	return advertiseWithMetaAndVersion(advertise, host, port, channel, rid, "", 0)
}

func advertiseWithMetaAndVersion(advertise func(string, int) func(), host string, port int, channel, rid, version string, protocol int) func() {
	bonjourMetaMu.Lock()
	prevMeta, prevSet := activeBonjourMeta, hasBonjourMetaOnce
	activeBonjourMeta = bonjourMeta{channel: channel, rid: rid, version: strings.TrimSpace(version), protocol: protocol}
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

func currentBonjourVersion() (version string, protocol int) {
	return activeBonjourMeta.version, activeBonjourMeta.protocol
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
	return bonjourTXTEntriesForOSWithVersion(hostName, channel, rid, runtime.GOOS, "", 0)
}

func bonjourTXTEntriesWithVersion(hostName, channel, rid, version string, protocol int) []string {
	return bonjourTXTEntriesForOSWithVersion(hostName, channel, rid, runtime.GOOS, version, protocol)
}

func bonjourTXTEntriesForOS(hostName, channel, rid, goos string) []string {
	return bonjourTXTEntriesForOSWithVersion(hostName, channel, rid, goos, "", 0)
}

func bonjourTXTEntriesForOSWithVersion(hostName, channel, rid, goos, version string, protocol int) []string {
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
	appendEntry("os", strings.ToLower(strings.TrimSpace(goos)))
	appendEntry("role", "desktop")
	appendEntry("announce", "1")
	appendEntry("ver", strings.TrimSpace(version))
	if protocol > 0 {
		appendEntry("proto", strconv.Itoa(protocol))
	}
	return entries
}

// decodeTXTRecord parses an RFC 6763 length-prefixed DNS-SD TXT record into
// lowercase key-value pairs. Truncated or malformed trailing data is ignored.
func decodeTXTRecord(raw []byte) map[string]string {
	if len(raw) == 0 {
		return nil
	}
	out := make(map[string]string)
	for i := 0; i < len(raw); {
		n := int(raw[i])
		i++
		if n == 0 {
			continue
		}
		if i+n > len(raw) {
			break
		}
		entry := string(raw[i : i+n])
		i += n
		key, val, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}
		key = strings.ToLower(strings.TrimSpace(key))
		if key == "" {
			continue
		}
		if _, exists := out[key]; !exists {
			out[key] = val
		}
	}
	return out
}

func normalizeBonjourPlatform(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "darwin", "macos", "osx":
		return "macos"
	case "windows", "win32", "win":
		return "windows"
	case "ios":
		return "ios"
	case "android":
		return "android"
	default:
		// Legacy Mypeless desktop TXT records omitted "os" and were macOS-only.
		return "macos"
	}
}

func normalizeBonjourRole(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "mobile":
		return "mobile"
	case "desktop", "":
		return "desktop"
	default:
		return "desktop"
	}
}
