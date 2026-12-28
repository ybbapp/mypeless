package phonemic

import (
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"strings"
	"testing"
)

func TestComputeTokenAndBonjourRID(t *testing.T) {
	const rawToken = "test-device-token-12345"

	wantCTSum := sha256.Sum256([]byte("mypeless-compute-v1:" + rawToken))
	wantCT := hex.EncodeToString(wantCTSum[:])
	gotCT := computeToken(rawToken)
	if gotCT != wantCT {
		t.Fatalf("computeToken mismatch: got %q, want %q", gotCT, wantCT)
	}
	if len(gotCT) != 64 || strings.ToLower(gotCT) != gotCT {
		t.Fatalf("computeToken format invalid: %q", gotCT)
	}

	wantRIDSum := sha256.Sum256([]byte("mypeless-rid-v1:" + wantCT))
	wantRID := hex.EncodeToString(wantRIDSum[:])[:16]
	gotRID := bonjourRID(rawToken)
	if gotRID != wantRID {
		t.Fatalf("bonjourRID mismatch: got %q, want %q", gotRID, wantRID)
	}
	if len(gotRID) != 16 || strings.ToLower(gotRID) != gotRID {
		t.Fatalf("bonjourRID format invalid: %q", gotRID)
	}
	if strings.Contains(gotRID, rawToken) || strings.Contains(gotRID, roomFor(rawToken)) {
		t.Fatalf("bonjourRID leaked raw token or roomCode: %q", gotRID)
	}

	if got := bonjourRID(""); got != "" {
		t.Fatalf("expected empty rid for empty token, got %q", got)
	}
}

func TestBonjourChannelDefault(t *testing.T) {
	if got := bonjourChannel(""); got != "stable" {
		t.Fatalf("got %q, want stable", got)
	}
	if got := bonjourChannel("   "); got != "stable" {
		t.Fatalf("got %q, want stable", got)
	}
	if got := bonjourChannel("beta"); got != "beta" {
		t.Fatalf("got %q, want beta", got)
	}
}

func TestBonjourTXTEntries(t *testing.T) {
	rid := bonjourRID("device-token-abc")
	got := bonjourTXTEntriesForOS("macbook.local", "beta", rid, "darwin")
	want := []string{"v=1", "host=macbook.local", "ch=beta", "rid=" + rid, "os=darwin", "role=desktop", "announce=1"}
	if !slices.Equal(got, want) {
		t.Fatalf("bonjourTXTEntriesForOS(darwin) = %v, want %v", got, want)
	}

	gotWin := bonjourTXTEntriesForOS("DESKTOP-WIN.local", "stable", rid, "windows")
	wantWin := []string{"v=1", "host=DESKTOP-WIN.local", "ch=stable", "rid=" + rid, "os=windows", "role=desktop", "announce=1"}
	if !slices.Equal(gotWin, wantWin) {
		t.Fatalf("bonjourTXTEntriesForOS(windows) = %v, want %v", gotWin, wantWin)
	}

	// Empty optional fields are omitted for backwards compatibility, while os/role/announce remain.
	if got := bonjourTXTEntriesForOS("", "", "", "darwin"); !slices.Equal(got, []string{"v=1", "os=darwin", "role=desktop", "announce=1"}) {
		t.Fatalf("empty optionals = %v", got)
	}
	if got := bonjourTXTEntriesForOS("mac.local", "stable", "", "darwin"); !slices.Equal(got, []string{"v=1", "host=mac.local", "ch=stable", "os=darwin", "role=desktop", "announce=1"}) {
		t.Fatalf("empty rid = %v", got)
	}

	// Every returned entry must fit in a single RFC 6763 TXT string (<= 255 bytes).
	longHost := strings.Repeat("a", 252) // "host=" + 252 bytes = 257 > 255
	gotLong := bonjourTXTEntriesForOS(longHost, "stable", rid, "darwin")
	wantLong := []string{"v=1", "ch=stable", "rid=" + rid, "os=darwin", "role=desktop", "announce=1"}
	if !slices.Equal(gotLong, wantLong) {
		t.Fatalf("oversized host not skipped: got %v, want %v", gotLong, wantLong)
	}

	// Default helper uses runtime.GOOS and round-trips through encodeTXTRecord/decodeTXTRecord.
	encoded := encodeTXTRecord(bonjourTXTEntries("studio.local", "stable", rid))
	decoded := decodeTXTRecord(encoded)
	if decoded["v"] != "1" || decoded["host"] != "studio.local" || decoded["ch"] != "stable" ||
		decoded["rid"] != rid || decoded["role"] != "desktop" || decoded["announce"] != "1" || decoded["os"] == "" {
		t.Fatalf("round-trip decoded TXT unexpected: %+v", decoded)
	}

	// Version and protocol fields are appended cleanly and stay well under RFC 6763 limits.
	withVer := bonjourTXTEntriesForOSWithVersion("studio.local", "stable", rid, "darwin", "0.3.202", 2)
	wantWithVer := []string{"v=1", "host=studio.local", "ch=stable", "rid=" + rid, "os=darwin", "role=desktop", "announce=1", "ver=0.3.202", "proto=2"}
	if !slices.Equal(withVer, wantWithVer) {
		t.Fatalf("bonjourTXTEntriesForOSWithVersion = %v, want %v", withVer, wantWithVer)
	}
	encodedVer := encodeTXTRecord(withVer)
	if len(encodedVer) >= 255 {
		t.Fatalf("encoded TXT with ver/proto unexpectedly large: %d bytes", len(encodedVer))
	}
	decodedVer := decodeTXTRecord(encodedVer)
	if decodedVer["ver"] != "0.3.202" || decodedVer["proto"] != "2" {
		t.Fatalf("decoded ver/proto unexpected: %+v", decodedVer)
	}
	// Oversized version is skipped and non-positive protocol is omitted.
	skipped := bonjourTXTEntriesForOSWithVersion("mac.local", "stable", "", "darwin", strings.Repeat("9", 252), 0)
	if slices.ContainsFunc(skipped, func(e string) bool { return strings.HasPrefix(e, "ver=") || strings.HasPrefix(e, "proto=") }) {
		t.Fatalf("expected oversized ver and zero proto to be omitted, got %v", skipped)
	}
}

func TestDecodeTXTRecordBackwardsCompatibility(t *testing.T) {
	// Legacy TXT record without os/role/announce must decode cleanly and default to macOS desktop.
	legacyRaw := encodeTXTRecord([]string{"v=1", "host=oldmac.local", "ch=stable", "rid=0123456789abcdef"})
	legacy := decodeTXTRecord(legacyRaw)
	if legacy["v"] != "1" || legacy["host"] != "oldmac.local" || legacy["rid"] != "0123456789abcdef" {
		t.Fatalf("legacy TXT decode = %+v", legacy)
	}
	if got := normalizeBonjourPlatform(legacy["os"]); got != "macos" {
		t.Fatalf("legacy platform = %q, want macos", got)
	}
	if got := normalizeBonjourRole(legacy["role"]); got != "desktop" {
		t.Fatalf("legacy role = %q, want desktop", got)
	}

	// Case-insensitive keys, first-value-wins per RFC 6763, and truncated tail safety.
	mixed := encodeTXTRecord([]string{"OS=Windows", "os=darwin", "ROLE=desktop", "flagonly", "host=pc=1"})
	mixed = append(mixed, 10, 'b', 'a', 'd') // truncated length-prefixed tail
	got := decodeTXTRecord(mixed)
	if got["os"] != "Windows" || got["role"] != "desktop" || got["host"] != "pc=1" {
		t.Fatalf("mixed TXT decode = %+v", got)
	}
	if normalizeBonjourPlatform(got["os"]) != "windows" {
		t.Fatalf("expected windows platform, got %q", normalizeBonjourPlatform(got["os"]))
	}
}

func TestEncodeTXTRecord(t *testing.T) {
	exact255 := "k=" + strings.Repeat("x", 253)
	over255 := "k=" + strings.Repeat("y", 254)
	encoded := encodeTXTRecord([]string{"", "v=1", exact255, over255, "ch=stable"})

	var decoded []string
	for i := 0; i < len(encoded); {
		n := int(encoded[i])
		i++
		if i+n > len(encoded) {
			t.Fatalf("truncated TXT record at offset %d (len %d, total %d)", i-1, n, len(encoded))
		}
		decoded = append(decoded, string(encoded[i:i+n]))
		i += n
	}

	want := []string{"v=1", exact255, "ch=stable"}
	if !slices.Equal(decoded, want) {
		t.Fatalf("decoded TXT entries = %v, want %v", decoded, want)
	}
}

func TestStartComputePassesBonjourMeta(t *testing.T) {
	var gotCh, gotRID, gotVer string
	var gotProto int
	var gotOK bool
	svc := NewService(func(s *Service) {
		s.SetCompute(&testCompute{})
		s.hostInfo = func() (string, []string) { return "mac.local", []string{"127.0.0.1"} }
		s.advertiseBonjour = func(string, int) func() {
			gotCh, gotRID, gotOK = currentBonjourMeta()
			gotVer, gotProto = currentBonjourVersion()
			return func() {}
		}
	})
	svc.SetHostVersion("0.3.202", 2)
	svc.state.DeviceID = "device-token-xyz"
	room := &pairing{ctx: t.Context()}
	svc.room = room
	cleanup := svc.startCompute(room, &testCompute{})
	defer cleanup()

	if !gotOK {
		t.Fatal("expected bonjour meta to be set during advertise")
	}
	if gotCh != "stable" {
		t.Fatalf("got channel %q, want stable", gotCh)
	}
	if want := bonjourRID("device-token-xyz"); gotRID != want {
		t.Fatalf("got rid %q, want %q", gotRID, want)
	}
	if gotVer != "0.3.202" || gotProto != 2 {
		t.Fatalf("got ver=%q proto=%d, want 0.3.202 / 2", gotVer, gotProto)
	}
	if _, _, stillSet := currentBonjourMeta(); stillSet {
		t.Fatal("expected bonjour meta to be cleared after advertise returns")
	}
}
