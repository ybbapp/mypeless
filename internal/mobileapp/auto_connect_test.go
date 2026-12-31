package mobileapp

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"time"
)

func TestMergeLocalIPsPreservesTailscaleAcrossWiFiSwitch(t *testing.T) {
	// Start with Wi-Fi A + Tailscale IP.
	existing := []string{"192.168.1.10", "100.64.0.42", "10.0.0.5"}
	// Switch to Wi-Fi B: incoming only reports the new Wi-Fi subnet.
	merged := mergeLocalIPs("192.168.50.20", []string{"192.168.50.20", "192.168.50.21"}, existing)

	if merged[0] != "192.168.50.20" {
		t.Fatalf("expected primary Wi-Fi B IP first, got %v", merged)
	}
	if !slices.Contains(merged, "100.64.0.42") {
		t.Fatalf("Tailscale IP dropped after Wi-Fi switch: %v", merged)
	}
	if !slices.Contains(merged, "192.168.50.21") || !slices.Contains(merged, "192.168.1.10") {
		t.Fatalf("expected both incoming and existing LAN IPs preserved: %v", merged)
	}

	// Even with many LAN IPs exceeding cap, Tailscale IPs must still survive.
	manyLAN := []string{
		"192.168.2.1", "192.168.2.2", "192.168.2.3", "192.168.2.4",
		"192.168.2.5", "192.168.2.6", "192.168.2.7", "192.168.2.8",
		"192.168.2.9", "192.168.2.10", "192.168.2.11", "192.168.2.12",
		"192.168.2.13",
	}
	capped := mergeLocalIPs("192.168.2.1", manyLAN, []string{"100.100.20.30", "100.100.20.31"})
	if len(capped) != maxMergedLocalIPs {
		t.Fatalf("expected cap %d, got %d (%v)", maxMergedLocalIPs, len(capped), capped)
	}
	if !slices.Contains(capped, "100.100.20.30") || !slices.Contains(capped, "100.100.20.31") {
		t.Fatalf("Tailscale IPs evicted by LAN overflow: %v", capped)
	}
}

func TestPickBestHostAutoAndManualPersistence(t *testing.T) {
	a := "https://example.org/m#" + stringsRepeat("1", 32)
	b := "https://example.org/m#" + stringsRepeat("2", 32)
	c := "https://example.org/m#" + stringsRepeat("3", 32)
	candidates := []string{a, b, c}

	// Auto mode prefers sameSubnet LAN (lowest latency) > Tailscale/other online > recent.
	found := map[string]hostRoute{
		a: {online: false},
		b: {online: true, sameSubnet: false, latency: 25 * time.Millisecond},
		c: {online: true, sameSubnet: true, latency: 12 * time.Millisecond},
	}
	if got := pickBestHost(candidates, found, hostSelectModeAuto, ""); got != c {
		t.Fatalf("auto mode got %s, want same-subnet LAN %s", got, c)
	}

	// Manual mode sticks to b while b is online even if c is faster LAN.
	if got := pickBestHost(candidates, found, hostSelectModeManual, b); got != b {
		t.Fatalf("manual mode should stick to online %s, got %s", b, got)
	}

	// Manual mode falls back to online c when remembered host a is explicitly offline.
	if got := pickBestHost(candidates, found, hostSelectModeManual, a); got != c {
		t.Fatalf("manual mode should fall back from offline %s to online %s, got %s", a, c, got)
	}

	// Persistence round-trip via loadHostSelection / saveHostSelection.
	var stored []byte
	remote := newApp(nil, nil)
	remote.recent = []string{a, b}
	remote.hostsMeta = map[string]recentHost{
		a: {HostName: "A", ConnectedIP: "192.168.1.10"},
		b: {HostName: "B", ConnectedIP: "100.64.0.9"},
	}
	remote.found = found
	remote.ime.updates = make(chan imeUpdate, 1)
	remote.saveHostSelectionFn = func(pref hostSelectionPref) {
		stored, _ = json.Marshal(pref)
	}
	remote.selectHostFromMenu(b)
	if remote.hostSelectionMode() != hostSelectModeManual || remote.hostSelect.ManualHost != b {
		t.Fatalf("expected manual host %s, got %+v", b, remote.hostSelect)
	}

	reloaded := newApp(nil, nil)
	reloaded.recent = []string{a, b}
	reloaded.loadHostSelection(func(key string) ([]byte, error) {
		if key != hostSelectionSecretKey {
			return nil, errors.New("unexpected key")
		}
		return stored, nil
	})
	if reloaded.hostSelectionMode() != hostSelectModeManual || reloaded.hostSelect.ManualHost != b {
		t.Fatalf("persistence reload mismatch: %+v", reloaded.hostSelect)
	}

	remote.restoreAutoHostSelection()
	if remote.hostSelectionMode() != hostSelectModeAuto || remote.hostSelect.ManualHost != "" {
		t.Fatalf("expected auto mode after restore, got %+v", remote.hostSelect)
	}
}

func TestIMEConfigMetadataAndFollowHostVsPinned(t *testing.T) {
	first := "https://example.org/m#" + code
	second := "https://example.org/m#abcdef0123456789abcdef0123456789"
	remote := newApp(nil, nil)
	remote.now = func() time.Time { return time.UnixMilli(1700000000000) }
	remote.recent = []string{first, second}
	remote.hostsMeta = map[string]recentHost{
		first:  {HostName: "Elo", ConnectedIP: "192.168.1.20", LocalIPs: []string{"100.64.0.11"}, LastConnectedAt: 1699999990000},
		second: {HostName: "Elm", ConnectedIP: "192.168.1.30", LocalIPs: []string{"100.64.0.22"}, ComputePort: 21421},
	}
	remote.ime.updates = make(chan imeUpdate, 1)

	// Default is followHost following the active connected room.
	remote.room = pairing{origin: "https://example.org", code: "abcdef0123456789abcdef0123456789"}
	remote.connected = true
	remote.syncIME()
	update := <-remote.ime.updates
	cfg := update.config
	if cfg.SelectionMode != imeSelectionFollowHost {
		t.Fatalf("expected followHost, got %q", cfg.SelectionMode)
	}
	if cfg.ActiveHostID != hostTokenID(computeToken("abcdef0123456789abcdef0123456789")) {
		t.Fatalf("unexpected activeHostID %q", cfg.ActiveHostID)
	}
	if cfg.Revision != 1 || cfg.UpdatedAt != 1700000000000 {
		t.Fatalf("unexpected revision/updatedAt: rev=%d updated=%d", cfg.Revision, cfg.UpdatedAt)
	}
	if cfg.LastVerifiedIP != "192.168.1.30" || len(cfg.Routes) != 2 {
		t.Fatalf("unexpected routes metadata: verified=%q routes=%+v", cfg.LastVerifiedIP, cfg.Routes)
	}
	if cfg.Routes[0].Kind != "lan" || !cfg.Routes[0].LastVerified || cfg.Routes[1].Kind != "tailscale" {
		t.Fatalf("unexpected route classification: %+v", cfg.Routes)
	}

	// Verify JSON serialization retains all new fields cleanly.
	raw, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	var decoded imeConfig
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.ActiveHostID != cfg.ActiveHostID || decoded.SelectionMode != cfg.SelectionMode || decoded.Revision != cfg.Revision || len(decoded.Routes) != 2 {
		t.Fatalf("roundtrip mismatch: %+v", decoded)
	}

	// Pinning explicitly switches selectionMode to pinned and overrides active room.
	remote.ime.selected = first
	remote.syncIME()
	pinned := (<-remote.ime.updates).config
	if pinned.SelectionMode != imeSelectionPinned || pinned.ActiveHostID != hostTokenID(computeToken(code)) {
		t.Fatalf("expected pinned mode to follow explicit selection, got %+v", pinned)
	}

	// Switching host explicitly in the App resets keyboard back to followHost.
	remote.selectHostFromMenu(second)
	afterSwitch := (<-remote.ime.updates).config
	if afterSwitch.SelectionMode != imeSelectionFollowHost || remote.ime.selected != "" {
		t.Fatalf("expected explicit App host switch to restore followHost, got mode=%q selected=%q", afterSwitch.SelectionMode, remote.ime.selected)
	}
}

func TestComputeProxyClientRoundTripAndTimeoutFallback(t *testing.T) {
	remote := newApp(nil, nil)
	remote.connected = true
	remote.control = event{Type: "control-state", IsController: true}

	sent := make(chan string, 8)
	p := &client{
		sendRawControl: func(msg string) error {
			sent <- msg
			return nil
		},
	}
	remote.peer = p

	var gotEvents []string
	var gotResult map[string]any
	done := make(chan struct{})
	go func() {
		defer close(done)
		remote.runComputeProxyRequest(context.Background(), computeProxyNativeRequest{
			ID: "req-1", Op: "polish", Text: "raw text", Scene: "chat", PolishStyle: "concise",
		}, func(payload map[string]any) {
			if payload["type"] == "event" {
				gotEvents = append(gotEvents, payload["delta"].(string))
			} else {
				gotResult = payload
			}
		})
	}()

	// Inspect outbound frame and simulate Mac proxy event + result.
	frame := <-sent
	var outbound map[string]any
	if err := json.Unmarshal([]byte(frame), &outbound); err != nil {
		t.Fatal(err)
	}
	if outbound["type"] != "compute-proxy" || outbound["op"] != "polish" || outbound["id"] != "req-1" || outbound["polishStyle"] != "concise" {
		t.Fatalf("unexpected outbound proxy frame: %+v", outbound)
	}
	p.proxy.handleEvent(computeProxyEvent{Type: "compute-proxy-event", ID: "req-1", Delta: "Clean "})
	p.proxy.handleResult(computeProxyResult{Type: "compute-proxy-result", ID: "req-1", OK: true, Text: "Clean text.", Polished: true})

	<-done
	if gotResult == nil || gotResult["ok"] != true || gotResult["text"] != "Clean text." {
		t.Fatalf("unexpected proxy result: %+v", gotResult)
	}
	if len(gotEvents) != 1 || gotEvents[0] != "Clean " {
		t.Fatalf("unexpected proxy events: %v", gotEvents)
	}

	// Offline host immediately yields host_offline for silent Phase 1 fallback.
	remote.connected = false
	var offlineRes map[string]any
	remote.runComputeProxyRequest(context.Background(), computeProxyNativeRequest{
		ID: "req-offline", Op: "polish", Text: "hi",
	}, func(payload map[string]any) {
		offlineRes = payload
	})
	if offlineRes["ok"] != false || offlineRes["error"] != "host_offline" {
		t.Fatalf("expected host_offline, got %+v", offlineRes)
	}

	// Timeout cancels upstream and emits timeout error.
	remote.connected = true
	shortCtx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer cancel()
	var timeoutRes map[string]any
	remote.runComputeProxyRequest(shortCtx, computeProxyNativeRequest{
		ID: "req-to", Op: "polish", Text: "slow",
	}, func(payload map[string]any) {
		if payload["type"] == "result" {
			timeoutRes = payload
		}
	})
	if timeoutRes["ok"] != false || timeoutRes["error"] != "timeout" {
		t.Fatalf("expected timeout, got %+v", timeoutRes)
	}

	// Default polish omits polishStyle for compatibility with older Mac hosts.
	if err := sendComputeProxyFrames(p.sendRawControl, computeProxyNativeRequest{
		ID: "req-default", Op: "polish", Text: "raw",
	}, nil); err != nil {
		t.Fatal(err)
	}
	// Drain any earlier cancel frame from the timeout test.
	var defaultFrame string
	for {
		f := <-sent
		var m map[string]any
		if json.Unmarshal([]byte(f), &m) == nil && m["id"] == "req-default" {
			defaultFrame = f
			break
		}
	}
	var defaultOut map[string]any
	if err := json.Unmarshal([]byte(defaultFrame), &defaultOut); err != nil {
		t.Fatal(err)
	}
	if _, exists := defaultOut["polishStyle"]; exists {
		t.Fatalf("expected empty polishStyle to be omitted, got %+v", defaultOut)
	}
}

func stringsRepeat(s string, n int) string {
	out := make([]byte, 0, len(s)*n)
	for range n {
		out = append(out, s...)
	}
	return string(out)
}
