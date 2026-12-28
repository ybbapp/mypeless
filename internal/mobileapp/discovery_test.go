package mobileapp

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func TestScanAndOpenPairing(t *testing.T) {
	for _, raw := range []string{code, "https://example.org/m#" + code, "mypeless-remote://pair#" + code} {
		remote := newApp(nil, nil)
		remote.openPairing(raw)
		if !remote.connecting || remote.room.code != code || remote.link.Peek() != remote.currentRoomLink() {
			t.Fatal("did not start pairing", raw)
		}
		generation := remote.generation
		remote.openPairing(raw)
		if remote.generation != generation {
			t.Fatal("duplicate callback restarted pairing")
		}
	}
	remote := newApp(nil, nil)
	for _, raw := range []string{"invalid", "https://example.org/m#123", "https://example.org/other#" + code} {
		remote.openPairing(raw)
		if remote.status == "" || remote.connecting || remote.generation != 0 || remote.link.Peek() != "" {
			t.Fatal("invalid scan", raw)
		}
	}
}

func TestDiscoverSavedHosts(t *testing.T) {
	remote := newApp(nil, nil)
	remote.hostsMeta = make(map[string]recentHost)
	configs := make(map[string]imeConfig)
	for i, ip := range []string{"10.0.1.1", "10.0.2.2", "10.0.1.3"} {
		link := "https://example.org/m#" + strings.Repeat(string(rune('a'+i)), 32)
		remote.recent = append(remote.recent, link)
		remote.hostsMeta[link] = recentHost{ConnectedIP: ip}
		configs[link] = remote.computeHost(link)
	}
	offline, other, local := remote.recent[0], remote.recent[1], remote.recent[2]
	remote.hostsMeta[local] = recentHost{OS: "windows", ConnectedIP: "10.0.1.3", LocalIPs: []string{"10.0.2.3"}}
	configs[local] = remote.computeHost(local)
	remote.ime.updates = make(chan imeUpdate, 1)
	remote.ime.selected = local
	remote.syncIME()
	if config := (<-remote.ime.updates).config; config.IP != "10.0.1.3" || len(config.Hosts) != 3 {
		t.Fatal("missing Windows or legacy host")
	}
	var started atomic.Int32
	ready := make(chan struct{})
	fake := transport(func(req *http.Request) (*http.Response, error) {
		ip := req.URL.Hostname()
		token := configs[other].ComputeToken
		if strings.HasSuffix(ip, ".3") {
			token = configs[local].ComputeToken
		}
		resp := &http.Response{Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"ok":true}`))}
		if req.URL.Path == "/api/compute/route" {
			if req.Header.Get("Authorization") != "" || req.Header.Get("X-Mypeless-Device-ID") != "" {
				t.Error("identity before proof")
			}
			if started.Add(1) == 4 {
				close(ready)
			}
			select {
			case <-ready:
			case <-req.Context().Done():
				return nil, req.Context().Err()
			}
			mac := hmac.New(sha256.New, []byte(token))
			mac.Write([]byte("mypeless-route:" + req.Header.Get("X-Mypeless-Nonce")))
			resp.Header.Set("X-Mypeless-Proof", base64.StdEncoding.EncodeToString(mac.Sum(nil)))
			resp.StatusCode = 204
			return resp, nil
		}
		if ip == "10.0.1.1" || req.URL.Path != "/api/compute/ping" || req.Header.Get("Authorization") != "Bearer "+token || req.Header.Get("X-Mypeless-Device-ID") != "mobile" {
			t.Error("unexpected ping", ip)
		}
		resp.StatusCode = 200
		return resp, nil
	})
	_, network, _ := net.ParseCIDR("10.0.1.20/24")
	remote.found = discoverHosts(context.Background(), configs, "mobile", []net.Addr{network}, fake)
	if !remote.found[local].sameSubnet || !remote.found[other].online || remote.hostStatus(offline) != "离线" || !slices.Equal(remote.sortedHosts(), []string{local, other, offline}) {
		t.Fatal(remote.found)
	}
	if remote.found[local].bestIP != "10.0.1.3" {
		t.Fatalf("expected bestIP 10.0.1.3 for local host, got %q", remote.found[local].bestIP)
	}
	remote.found[offline] = hostRoute{online: true, sameSubnet: true, latency: 5 * time.Millisecond}
	remote.found[local] = hostRoute{online: true, sameSubnet: true, latency: 10 * time.Millisecond}
	if remote.sortedHosts()[0] != offline || remote.hostStatus(offline) != "在线 · 5 ms" {
		t.Fatal(remote.sortedHosts())
	}
}

func TestDiscoverHostsSelectsFastestBestIPOverStaleConnectedIP(t *testing.T) {
	link := "https://example.org/m#" + strings.Repeat("f", 32)
	remote := newApp(nil, nil)
	remote.recent = []string{link}
	remote.hostsMeta = map[string]recentHost{
		link: {
			HostName:    "Studio",
			ConnectedIP: "192.168.50.50", // stale slow cross-subnet IP
			LocalIPs:    []string{"192.168.50.50", "10.1.0.99", "100.64.0.251"},
			ComputePort: 19421,
		},
	}
	cfg := remote.computeHost(link)
	fake := transport(func(req *http.Request) (*http.Response, error) {
		ip := req.URL.Hostname()
		if req.URL.Path == "/api/compute/route" {
			mac := hmac.New(sha256.New, []byte(cfg.ComputeToken))
			mac.Write([]byte("mypeless-route:" + req.Header.Get("X-Mypeless-Nonce")))
			h := make(http.Header)
			h.Set("X-Mypeless-Proof", base64.StdEncoding.EncodeToString(mac.Sum(nil)))
			return &http.Response{StatusCode: http.StatusNoContent, Header: h, Body: io.NopCloser(strings.NewReader(""))}, nil
		}
		switch ip {
		case "192.168.50.50":
			time.Sleep(35 * time.Millisecond)
		case "100.64.0.251":
			time.Sleep(55 * time.Millisecond)
		case "10.1.0.99":
			time.Sleep(2 * time.Millisecond)
		}
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"ok":true}`))}, nil
	})
	_, sameNet, _ := net.ParseCIDR("10.1.0.168/24")
	found := discoverHosts(context.Background(), map[string]imeConfig{link: cfg}, "mobile", []net.Addr{sameNet}, fake)
	got := found[link]
	if !got.online || !got.sameSubnet || got.bestIP != "10.1.0.99" || got.latency <= 0 {
		t.Fatalf("unexpected best route: %+v", got)
	}
	remote.found = found
	room, err := parsePairing(link)
	if err != nil {
		t.Fatal(err)
	}
	room.lanIPs = []string{"192.168.50.50", "10.1.0.99"}
	room.lanPort = 19421
	target := remote.resolveDirectTarget(room)
	if len(target.IPs) == 0 || target.IPs[0] != "10.1.0.99" {
		t.Fatalf("resolveDirectTarget must promote bestIP 10.1.0.99 over stale ConnectedIP, got %v", target.IPs)
	}
	if !remote.applyDiscoveredBestIPs(found) {
		t.Fatal("expected applyDiscoveredBestIPs to report change")
	}
	if remote.hostsMeta[link].ConnectedIP != "10.1.0.99" {
		t.Fatalf("expected ConnectedIP updated to 10.1.0.99, got %q", remote.hostsMeta[link].ConnectedIP)
	}
	// Repeating with same bestIP should be a no-op.
	if remote.applyDiscoveredBestIPs(found) {
		t.Fatal("expected second applyDiscoveredBestIPs with identical bestIP to return false")
	}
}

func TestSwitchPairedRoom(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	target := "https://example.org/m#" + strings.Repeat("a", 32)
	view := render(t, func(remote *app) {
		remote.room = pairing{origin: "https://example.org", code: code}
		current := remote.currentRoomLink()
		remote.cancel = cancel
		remote.info.HostName = "Studio"
		remote.recent = []string{current, target}
		remote.hostsMeta = map[string]recentHost{current: {HostName: "Studio"}, target: {HostName: "Laptop", ConnectedIP: "10.0.0.2"}}
	})
	if _, found := view.Find("切换设备"); found {
		t.Fatal("redundant 切换设备 button should be removed")
	}
	// Click top status capsule to open device dropdown.
	view.click("已连接 · Studio")
	view.bounds("探测中…")
	view.bounds("配对新电脑")
	view.remote.found = map[string]hostRoute{target: {online: true, latency: 7 * time.Millisecond}}
	view.remote.routes.Set(1)
	view.Frame()
	view.bounds("在线 · 7 ms")
	// Tapping outside (below dropdown inside trackpad area) closes the dropdown cleanly without triggering trackpad click.
	msgCount := len(view.messages)
	pad := view.bounds("触控板")
	popup := view.bounds("设备切换弹窗")
	outside := ui.Point{X: pad.Center().X, Y: min(pad.Y+pad.H-12, popup.Y+popup.H+24)}
	view.tap(outside)
	if view.remote.hostMenuOpen || len(view.messages) != msgCount {
		t.Fatalf("tapping outside should dismiss dropdown without sending trackpad command: open=%v msgs=%+v", view.remote.hostMenuOpen, view.messages)
	}
	// Reopen and switch host immediately.
	view.click("已连接 · Studio")
	view.click("Laptop")
	if ctx.Err() == nil || view.remote.connected || !view.remote.connecting || view.remote.currentRoomLink() != target || view.remote.hostMenuOpen {
		t.Fatal("room did not switch")
	}
	view.bounds("取消连接")
}

func TestWatchHostsKeyTracksMetadataAndRefresh(t *testing.T) {
	link := "https://example.org/m#" + strings.Repeat("b", 32)
	remote := newApp(nil, nil)
	remote.recent = []string{link}
	remote.hostsMeta = map[string]recentHost{
		link: {HostName: "Elo", ConnectedIP: "192.168.50.50", LocalIPs: []string{"192.168.50.81"}, ComputePort: 19421},
	}

	baseKey := remote.watchHostsKey()
	if baseKey == "" {
		t.Fatal("expected non-empty watchHostsKey")
	}

	// Hidden states suppress watching.
	remote.settings = true
	if got := remote.watchHostsKey(); got != "" {
		t.Fatalf("expected empty key in settings, got %q", got)
	}
	remote.settings = false
	remote.backgrounded = true
	if got := remote.watchHostsKey(); got != "" {
		t.Fatalf("expected empty key when backgrounded, got %q", got)
	}
	remote.backgrounded = false
	remote.connected = true
	remote.hostMenuOpen = false
	if got := remote.watchHostsKey(); got != "" {
		t.Fatalf("expected empty key when connected with menu closed, got %q", got)
	}
	remote.hostMenuOpen = true
	if got := remote.watchHostsKey(); got != baseKey {
		t.Fatalf("expected baseKey when host menu open, got %q != %q", got, baseKey)
	}
	remote.connected = false
	remote.hostMenuOpen = false

	// Changing primary IP changes key.
	remote.hostsMeta[link] = recentHost{HostName: "Elo", ConnectedIP: "192.168.50.99", LocalIPs: []string{"192.168.50.81"}, ComputePort: 19421}
	ipKey := remote.watchHostsKey()
	if ipKey == baseKey {
		t.Fatalf("expected key to change when ConnectedIP changes: %q", ipKey)
	}

	// Changing secondary LocalIPs changes key.
	remote.hostsMeta[link] = recentHost{HostName: "Elo", ConnectedIP: "192.168.50.99", LocalIPs: []string{"192.168.50.82"}, ComputePort: 19421}
	ipsKey := remote.watchHostsKey()
	if ipsKey == ipKey {
		t.Fatalf("expected key to change when LocalIPs changes: %q", ipsKey)
	}

	// Changing ComputePort changes key.
	remote.hostsMeta[link] = recentHost{HostName: "Elo", ConnectedIP: "192.168.50.99", LocalIPs: []string{"192.168.50.82"}, ComputePort: 19422}
	portKey := remote.watchHostsKey()
	if portKey == ipsKey {
		t.Fatalf("expected key to change when ComputePort changes: %q", portKey)
	}

	// Foreground refresh nonce changes key even with identical metadata.
	remote.triggerHostProbe()
	refreshKey := remote.watchHostsKey()
	if refreshKey == portKey {
		t.Fatalf("expected key to change after triggerHostProbe(): %q", refreshKey)
	}
}

func TestForegroundHostsClearAndReconnect(t *testing.T) {
	offline := "https://example.org/m#" + strings.Repeat("c", 32)
	online := "https://example.org/m#" + strings.Repeat("d", 32)

	t.Run("clears stale offline cache and resets long backoff when reconnecting", func(t *testing.T) {
		remote := newApp(nil, nil)
		remote.recent = []string{offline, online}
		remote.hostsMeta = map[string]recentHost{
			offline: {HostName: "Elo", ConnectedIP: "192.168.50.50"},
			online:  {HostName: "Mini", ConnectedIP: "192.168.50.51"},
		}
		remote.found = map[string]hostRoute{
			offline: {online: false},
			online:  {online: true, latency: 4 * time.Millisecond},
		}
		remote.room = pairing{origin: "https://example.org", code: code}
		remote.reconnecting = true
		remote.failStreak = 6
		remote.backoff = 60 * time.Second
		remote.lastRetryDelay = 55 * time.Second
		remote.retry = time.AfterFunc(time.Minute, func() {})
		defer func() {
			if remote.retry != nil {
				remote.retry.Stop()
			}
		}()

		beforeRefresh := remote.routesRefresh.Peek()
		beforeRoutes := remote.routes.Peek()
		dials := 0
		remote.handleForegroundHostsAndReconnect(func() { dials++ })

		if _, exists := remote.found[offline]; exists {
			t.Fatal("expected stale offline route to be cleared")
		}
		if got := remote.hostStatus(offline); got != "探测中…" {
			t.Fatalf("hostStatus(offline) = %q, want 探测中…", got)
		}
		if !remote.found[online].online {
			t.Fatal("expected online route to be preserved")
		}
		if remote.routesRefresh.Peek() != beforeRefresh+1 {
			t.Fatalf("routesRefresh = %d, want %d", remote.routesRefresh.Peek(), beforeRefresh+1)
		}
		if remote.routes.Peek() != beforeRoutes+1 {
			t.Fatalf("routes = %d, want %d", remote.routes.Peek(), beforeRoutes+1)
		}
		if dials != 1 || remote.failStreak != 0 || remote.backoff != 0 || remote.retry != nil {
			t.Fatalf("expected backoff reset and immediate dial: dials=%d streak=%d backoff=%s retry=%v", dials, remote.failStreak, remote.backoff, remote.retry)
		}
	})

	t.Run("resets backoff when disconnected with pending retry", func(t *testing.T) {
		remote := newApp(nil, nil)
		remote.room = pairing{origin: "https://example.org", code: code}
		remote.failStreak = 5
		remote.backoff = 32 * time.Second
		remote.retry = time.AfterFunc(time.Minute, func() {})
		defer func() {
			if remote.retry != nil {
				remote.retry.Stop()
			}
		}()

		dials := 0
		remote.handleForegroundHostsAndReconnect(func() { dials++ })
		if dials != 1 || remote.failStreak != 0 || remote.backoff != 0 || remote.retry != nil {
			t.Fatalf("expected immediate reconnect from disconnected backoff: dials=%d streak=%d backoff=%s retry=%v", dials, remote.failStreak, remote.backoff, remote.retry)
		}
	})

	t.Run("does not interrupt healthy connected session", func(t *testing.T) {
		remote := newApp(nil, nil)
		remote.recent = []string{offline}
		remote.hostsMeta = map[string]recentHost{offline: {ConnectedIP: "192.168.50.50"}}
		remote.found = map[string]hostRoute{offline: {online: false}}
		remote.room = pairing{origin: "https://example.org", code: code}
		remote.connected = true
		remote.reconnecting = false

		dials := 0
		remote.handleForegroundHostsAndReconnect(func() { dials++ })
		if dials != 0 {
			t.Fatalf("must not redial healthy connected session, got dials=%d", dials)
		}
		if _, exists := remote.found[offline]; exists {
			t.Fatal("expected stale offline route to still be cleared on foreground")
		}
	})

	t.Run("does not dial when disconnected without backoff", func(t *testing.T) {
		remote := newApp(nil, nil)
		remote.room = pairing{origin: "https://example.org", code: code}
		dials := 0
		remote.handleForegroundHostsAndReconnect(func() { dials++ })
		if dials != 0 {
			t.Fatalf("expected no dial when not in backoff, got %d", dials)
		}
	})
}

func TestPingOneDisablesKeepAliveByDefault(t *testing.T) {
	var newConns atomic.Int32
	var sawClose atomic.Int32
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Close || strings.EqualFold(r.Header.Get("Connection"), "close") {
			sawClose.Add(1)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"ok":true,"sttEngine":"apple","aiEnabled":false}`)
	}))
	srv.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		if state == http.StateNew {
			newConns.Add(1)
		}
	}
	srv.Start()
	defer srv.Close()

	host, portStr, err := net.SplitHostPort(srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(portStr)
	if err != nil {
		t.Fatal(err)
	}
	cfg := imeConfig{IP: host, ComputePort: port, ComputeToken: "tok", DeviceID: "dev"}

	for range 2 {
		if _, ok := pingOne(context.Background(), cfg, nil); !ok {
			t.Fatal("expected pingOne to succeed")
		}
	}
	if sawClose.Load() != 2 {
		t.Fatalf("expected Connection: close on both probes, got %d", sawClose.Load())
	}
	if newConns.Load() != 2 {
		t.Fatalf("expected no keep-alive reuse (2 new TCP conns), got %d", newConns.Load())
	}

	// Custom transport must still be honored when provided.
	customCalled := false
	fake := transport(func(req *http.Request) (*http.Response, error) {
		customCalled = true
		return &http.Response{
			StatusCode: 200,
			Header:     make(http.Header),
			Body:       io.NopCloser(strings.NewReader(`{"ok":true,"sttEngine":"fake","aiEnabled":true}`)),
		}, nil
	})
	status, ok := pingOne(context.Background(), cfg, fake)
	if !customCalled || !ok || !strings.Contains(status, "fake") {
		t.Fatalf("custom transport not honored: called=%v ok=%v status=%q", customCalled, ok, status)
	}
}

func TestPingOneDetailAndDiscoverCapsBackwardsCompat(t *testing.T) {
	newLink := "https://example.org/m#" + strings.Repeat("1", 32)
	oldLink := "https://example.org/m#" + strings.Repeat("2", 32)
	remote := newApp(nil, nil)
	remote.hostsMeta = map[string]recentHost{
		newLink: {HostName: "Studio", ConnectedIP: "10.0.1.10", ComputePort: 19421},
		oldLink: {HostName: "LegacyMac", ConnectedIP: "10.0.1.11", ComputePort: 19421},
	}
	configs := map[string]imeConfig{
		newLink: remote.computeHost(newLink),
		oldLink: remote.computeHost(oldLink),
	}
	fake := transport(func(req *http.Request) (*http.Response, error) {
		ip := req.URL.Hostname()
		token := configs[newLink].ComputeToken
		body := `{"ok":true,"version":"0.3.202","protocolVersion":2,"updateReadyVersion":"0.3.203","minMobileVersion":"0.3.104","remoteEnabled":true,"screenAvailable":true,"caps":["screen","remote_input","voice_compute","ai_polish","diag_speedtest"]}`
		if ip == "10.0.1.11" {
			token = configs[oldLink].ComputeToken
			// Legacy Mac without caps, protocolVersion, or remoteEnabled.
			body = `{"ok":true,"sttEngine":"apple","aiEnabled":false}`
		}
		resp := &http.Response{Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}
		if req.URL.Path == "/api/compute/route" {
			mac := hmac.New(sha256.New, []byte(token))
			mac.Write([]byte("mypeless-route:" + req.Header.Get("X-Mypeless-Nonce")))
			resp.Header.Set("X-Mypeless-Proof", base64.StdEncoding.EncodeToString(mac.Sum(nil)))
			resp.StatusCode = 204
			return resp, nil
		}
		resp.StatusCode = 200
		return resp, nil
	})
	_, network, _ := net.ParseCIDR("10.0.1.20/24")
	found := discoverHosts(context.Background(), configs, "mobile", []net.Addr{network}, fake)
	remote.found = found
	remote.applyDiscoveredHostInfo(found)

	gotNew := found[newLink].info
	if gotNew.Version != "0.3.202" || gotNew.ProtocolVersion != 2 || gotNew.UpdateReadyVersion != "0.3.203" || gotNew.MinMobileVersion != "0.3.104" {
		t.Fatalf("unexpected new host pingInfo: %+v", gotNew)
	}
	if gotNew.RemoteEnabled == nil || !*gotNew.RemoteEnabled || gotNew.ScreenAvailable == nil || !*gotNew.ScreenAvailable {
		t.Fatalf("expected remoteEnabled & screenAvailable true: %+v", gotNew)
	}
	if !slices.Equal(gotNew.Caps, []string{"screen", "remote_input", "voice_compute", "ai_polish", "diag_speedtest"}) {
		t.Fatalf("unexpected caps: %v", gotNew.Caps)
	}
	if !strings.HasSuffix(remote.hostStatus(newLink), " · v0.3.202") {
		t.Fatalf("expected online status with version, got %q", remote.hostStatus(newLink))
	}
	// Cached metadata should persist version/protocol/caps for offline display/compat.
	cached := remote.hostsMeta[newLink]
	if cached.AppVersion != "0.3.202" || cached.ProtocolVersion != 2 || cached.UpdateReadyVersion != "0.3.203" || len(cached.Caps) != 5 {
		t.Fatalf("cached recentHost missing fields: %+v", cached)
	}

	// Legacy Mac without version/protocol/caps must not trigger incompatibility or trailing separator.
	if gotOld := remote.hostCompat(oldLink); gotOld != hostCompatOK {
		t.Fatalf("legacy host compat = %v, want hostCompatOK", gotOld)
	}
	if statusOld := remote.hostStatus(oldLink); strings.HasSuffix(statusOld, "·") || strings.Contains(statusOld, "· v") {
		t.Fatalf("legacy host status should omit version without trailing dot: %q", statusOld)
	}

	// Offline host must omit version and trailing separator.
	remote.found[newLink] = hostRoute{online: false}
	if gotOffline := remote.hostStatus(newLink); gotOffline != "离线" {
		t.Fatalf("offline host status = %q, want 离线", gotOffline)
	}
}

func TestEvaluateHostCompatAndSemver(t *testing.T) {
	// Semver ordering via updater.CompareSemver must handle multi-digit patch numbers.
	if order, ok := compareVersions("0.3.202", "0.3.104"); !ok || order <= 0 {
		t.Fatalf("expected 0.3.202 > 0.3.104, got (%d, %v)", order, ok)
	}
	if order, ok := compareVersions("0.3.104", "0.3.2"); !ok || order <= 0 {
		t.Fatalf("expected 0.3.104 > 0.3.2, got (%d, %v)", order, ok)
	}
	if !older("0.3.2", "0.3.104") || !older("0.3.104", "0.3.202") || older("0.3.202", "0.3.2") {
		t.Fatal("older() semver ordering regression")
	}

	f := false
	tr := true
	cases := []struct {
		name      string
		info      pingInfo
		mobileVer string
		want      hostCompatStatus
	}{
		{"legacy empty", pingInfo{OK: true}, "0.3.202", hostCompatOK},
		{"compatible current", pingInfo{OK: true, Version: "0.3.202", ProtocolVersion: 2, RemoteEnabled: &tr}, "0.3.202", hostCompatOK},
		{"remote disabled takes priority", pingInfo{OK: true, RemoteEnabled: &f, MinMobileVersion: "9.0.0", ProtocolVersion: 1, UpdateReadyVersion: "0.3.203"}, "0.3.202", hostCompatRemoteDisabled},
		{"mobile outdated", pingInfo{OK: true, RemoteEnabled: &tr, MinMobileVersion: "0.3.202", ProtocolVersion: 1, UpdateReadyVersion: "0.3.203"}, "0.3.104", hostCompatUpdateMobile},
		{"host protocol outdated", pingInfo{OK: true, RemoteEnabled: &tr, ProtocolVersion: 1, Version: "0.3.202", UpdateReadyVersion: "0.3.203"}, "0.3.202", hostCompatUpdateHost},
		{"host version below baseline", pingInfo{OK: true, RemoteEnabled: &tr, Version: "0.1.9"}, "0.3.202", hostCompatUpdateHost},
		{"host update ready", pingInfo{OK: true, RemoteEnabled: &tr, ProtocolVersion: 2, Version: "0.3.202", UpdateReadyVersion: "0.3.203"}, "0.3.202", hostCompatUpdateReady},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := evaluateHostCompat(tc.info, 2, "0.2.0", tc.mobileVer); got != tc.want {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
}

func TestHostInfoSyncsVersionMetaAndClearsStaleUpdateReady(t *testing.T) {
	link := "https://example.org/m#" + code
	remote := newApp(nil, nil)
	remote.room = pairing{origin: "https://example.org", code: code}
	stale := "0.3.201"
	remote.hostsMeta = map[string]recentHost{
		link: {HostName: "Studio", AppVersion: "0.3.200", ProtocolVersion: 1, UpdateReadyVersion: stale},
	}
	remote.receive(event{
		Type:            "host-info",
		HostName:        "Studio",
		HostOS:          "darwin",
		ConnectedIP:     "10.0.0.9",
		AppVersion:      "0.3.202",
		ProtocolVersion: "2",
	})
	meta := remote.hostsMeta[link]
	if meta.AppVersion != "0.3.202" || meta.ProtocolVersion != 2 || meta.UpdateReadyVersion != "" {
		t.Fatalf("expected host-info to sync version/protocol and clear stale updateReady: %+v", meta)
	}
}
