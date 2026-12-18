package mobileapp

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestWatchRouteIDDeterministic(t *testing.T) {
	const roomCode = "3eb1bd439947eb762998e566ccc2e099"
	token := computeToken(roomCode)
	if len(token) != 64 || token != strings.ToLower(token) {
		t.Fatalf("unexpected computeToken: %q", token)
	}
	sum := sha256.Sum256([]byte("mypeless-rid-v1:" + token))
	want := hex.EncodeToString(sum[:])[:16]
	if got := watchRouteID(token); got != want {
		t.Fatalf("watchRouteID(%q) = %q, want %q", token, got, want)
	}
}

func TestWatchSyncPayloadStripsSecretsAndKeepsContract(t *testing.T) {
	const (
		codeA = "3eb1bd439947eb762998e566ccc2e099"
		codeB = "abcdef0123456789abcdef0123456789"
		codeC = "00112233445566778899aabbccddeeff"
	)
	linkA := "https://relay.example.org/m#" + codeA
	linkB := "https://relay.example.org/m#" + codeB
	linkC := "https://relay.example.org/m#" + codeC
	linkDupA := "https://other.example.org/m#" + codeA
	linkBad := "https://relay.example.org/m#not-a-valid-code"

	remote := newApp(nil, nil)
	remote.now = func() time.Time { return time.Unix(1797625000, 0) }
	remote.recent = []string{linkA, linkBad, linkB, linkC, linkDupA}
	remote.hostsMeta = map[string]recentHost{
		linkA: {
			HostName:    "MacBook Pro",
			OS:          "darwin",
			ConnectedIP: "192.168.50.50",
			LocalIPs:    []string{"192.168.50.50", "8.8.8.8", "10.0.0.5", "192.168.50.50"},
			ComputePort: 19421,
		},
		// No HostName and no OS, should fall back to first IP for name.
		linkB: {
			ConnectedIP: "192.168.1.20",
			LocalIPs:    []string{"192.168.1.20", "192.168.1.21"},
			ComputePort: 21888,
		},
		// Valid roomCode with no IPs yet: must remain with empty endpoints for Bonjour matching.
		linkC: {},
	}

	payload := remote.watchSyncPayload()
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}
	text := string(raw)

	// Security invariant: never leak raw room codes or pairing links.
	for _, forbidden := range []string{codeA, codeB, codeC, linkA, linkB, linkC, linkDupA, "relay.example.org", "roomCode", `"link"`} {
		if strings.Contains(text, forbidden) {
			t.Fatalf("payload leaked forbidden substring %q: %s", forbidden, text)
		}
	}

	// Verify exact JSON schema shape (including empty endpoints array, not null).
	var parsed map[string]any
	if err := json.Unmarshal(raw, &parsed); err != nil {
		t.Fatalf("unmarshal generic payload: %v", err)
	}
	if int(parsed["version"].(float64)) != 1 || int64(parsed["updatedAt"].(float64)) != 1797625000 {
		t.Fatalf("unexpected header fields: %v", parsed)
	}
	devicesRaw, ok := parsed["devices"].([]any)
	if !ok || len(devicesRaw) != 3 {
		t.Fatalf("expected 3 devices, got %#v", parsed["devices"])
	}
	devC := devicesRaw[2].(map[string]any)
	endpointsC, ok := devC["endpoints"].([]any)
	if !ok || len(endpointsC) != 0 {
		t.Fatalf("expected empty endpoints array for IP-less host, got %#v", devC["endpoints"])
	}
	if _, exists := devC["channel"]; !exists {
		t.Fatalf("expected channel key in payload device: %#v", devC)
	}

	// Verify ordering, dedup, fallback names, ports, and derived IDs.
	if len(payload.Devices) != 3 {
		t.Fatalf("got %d devices, want 3", len(payload.Devices))
	}

	d0 := payload.Devices[0]
	if d0.ID != watchRouteID(computeToken(codeA)) || d0.ComputeToken != computeToken(codeA) {
		t.Fatalf("unexpected d0 identifiers: %+v", d0)
	}
	if d0.Name != "MacBook Pro" || d0.OS != "macos" || d0.Channel != "" || d0.LastUsedAt != 1797625000 {
		t.Fatalf("unexpected d0 metadata: %+v", d0)
	}
	if len(d0.Endpoints) != 2 ||
		d0.Endpoints[0] != (WatchSyncEndpoint{Host: "192.168.50.50", Port: 19421}) ||
		d0.Endpoints[1] != (WatchSyncEndpoint{Host: "10.0.0.5", Port: 19421}) {
		t.Fatalf("unexpected d0 endpoints: %+v", d0.Endpoints)
	}

	d1 := payload.Devices[1]
	if d1.Name != "192.168.1.20" || d1.LastUsedAt != 1797624999 {
		t.Fatalf("unexpected d1 metadata: %+v", d1)
	}
	if len(d1.Endpoints) != 2 ||
		d1.Endpoints[0] != (WatchSyncEndpoint{Host: "192.168.1.20", Port: 21888}) ||
		d1.Endpoints[1] != (WatchSyncEndpoint{Host: "192.168.1.21", Port: 21888}) {
		t.Fatalf("unexpected d1 endpoints: %+v", d1.Endpoints)
	}

	d2 := payload.Devices[2]
	if d2.Name != "Mac" || d2.LastUsedAt != 1797624998 || len(d2.Endpoints) != 0 {
		t.Fatalf("unexpected d2 metadata: %+v", d2)
	}
	if d2.ID != watchRouteID(computeToken(codeC)) || d2.ComputeToken != computeToken(codeC) {
		t.Fatalf("unexpected d2 identifiers: %+v", d2)
	}
	if !(d0.LastUsedAt > d1.LastUsedAt && d1.LastUsedAt > d2.LastUsedAt) {
		t.Fatalf("lastUsedAt not strictly decreasing: %d, %d, %d", d0.LastUsedAt, d1.LastUsedAt, d2.LastUsedAt)
	}

	// Removing a host removes it from the watch snapshot.
	remote.removeRecent(linkB)
	after := remote.watchSyncPayload()
	if len(after.Devices) != 2 {
		t.Fatalf("expected 2 devices after removeRecent, got %d", len(after.Devices))
	}
	for _, d := range after.Devices {
		if d.ID == d1.ID {
			t.Fatalf("removed host %s still present in snapshot", d1.ID)
		}
	}

	// Removing all hosts yields empty array (not null) in JSON.
	remote.removeRecent(linkA)
	remote.removeRecent(linkC)
	remote.removeRecent(linkDupA)
	emptyRaw, err := json.Marshal(remote.watchSyncPayload())
	if err != nil {
		t.Fatalf("marshal empty payload: %v", err)
	}
	if !strings.Contains(string(emptyRaw), `"devices":[]`) {
		t.Fatalf("expected empty devices array, got %s", emptyRaw)
	}

	// Headless syncWatch must be a silent no-op without panicking or mutating status.
	remote.syncWatch()
	if remote.status != "" {
		t.Fatalf("syncWatch should stay silent, got status %q", remote.status)
	}
}
