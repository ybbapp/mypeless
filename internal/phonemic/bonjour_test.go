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
	got := bonjourTXTEntries("macbook.local", "beta", rid)
	want := []string{"v=1", "host=macbook.local", "ch=beta", "rid=" + rid}
	if !slices.Equal(got, want) {
		t.Fatalf("bonjourTXTEntries = %v, want %v", got, want)
	}

	// Empty optional fields are omitted for backwards compatibility.
	if got := bonjourTXTEntries("", "", ""); !slices.Equal(got, []string{"v=1"}) {
		t.Fatalf("empty optionals = %v, want [v=1]", got)
	}
	if got := bonjourTXTEntries("mac.local", "stable", ""); !slices.Equal(got, []string{"v=1", "host=mac.local", "ch=stable"}) {
		t.Fatalf("empty rid = %v", got)
	}

	// Every returned entry must fit in a single RFC 6763 TXT string (<= 255 bytes).
	longHost := strings.Repeat("a", 252) // "host=" + 252 bytes = 257 > 255
	gotLong := bonjourTXTEntries(longHost, "stable", rid)
	wantLong := []string{"v=1", "ch=stable", "rid=" + rid}
	if !slices.Equal(gotLong, wantLong) {
		t.Fatalf("oversized host not skipped: got %v, want %v", gotLong, wantLong)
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
	var gotCh, gotRID string
	var gotOK bool
	svc := NewService(func(s *Service) {
		s.SetCompute(&testCompute{})
		s.hostInfo = func() (string, []string) { return "mac.local", []string{"127.0.0.1"} }
		s.advertiseBonjour = func(string, int) func() {
			gotCh, gotRID, gotOK = currentBonjourMeta()
			return func() {}
		}
	})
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
	if _, _, stillSet := currentBonjourMeta(); stillSet {
		t.Fatal("expected bonjour meta to be cleared after advertise returns")
	}
}
