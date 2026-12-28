package mobileapp

import (
	"context"
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/ybbapp/mypeless/internal/phonemic"
)

func TestParseLANDevicesContractAndLegacyDefaults(t *testing.T) {
	raw := []byte(`[
		{"id":"mac-1","name":"Studio Mac","host":"Studio Mac.local","ip":"10.0.0.12","ips":["8.8.8.8","10.0.0.12","fd00::12"],"port":19421,"os":"darwin","channel":"stable","rid":"0123456789ABCDEF","announce":true},
		{"id":"win-1","name":"Workstation","host":"DESKTOP-WIN","ip":"192.168.1.44","ips":["192.168.1.44"],"port":20500,"os":"windows","channel":"beta","rid":"fedcba9876543210","announce":true},
		{"id":"legacy-1","name":"Old Mac","host":"","ip":"192.168.1.99","ips":["192.168.1.99"],"port":19421,"rid":"1111222233334444"},
		{"id":"public-only","name":"Bad","host":"Bad","ip":"8.8.8.8","ips":["8.8.8.8"],"port":19421},
		{"id":"bad-port","name":"BadPort","host":"BadPort","ip":"10.0.0.5","ips":["10.0.0.5"],"port":0},
		{"id":"mac-1","name":"Duplicate","host":"Duplicate","ip":"10.0.0.12","ips":["10.0.0.12"],"port":19421}
	]`)
	devices, err := parseLANDevices(raw)
	if err != nil {
		t.Fatalf("parseLANDevices failed: %v", err)
	}
	if len(devices) != 3 {
		t.Fatalf("got %d devices, want 3: %+v", len(devices), devices)
	}

	byID := make(map[string]lanDevice, len(devices))
	for _, d := range devices {
		byID[d.ID] = d
	}

	mac := byID["mac-1"]
	if mac.OS != "darwin" || mac.RID != "0123456789abcdef" || !mac.Announce || mac.IP != "10.0.0.12" || !slices.Equal(mac.IPs, []string{"10.0.0.12", "fd00::12"}) {
		t.Fatalf("unexpected mac device: %+v", mac)
	}
	win := byID["win-1"]
	if win.OS != "windows" || win.Port != 20500 || win.Channel != "beta" || !win.Announce {
		t.Fatalf("unexpected windows device: %+v", win)
	}
	legacy := byID["legacy-1"]
	if legacy.OS != "darwin" || legacy.Channel != "stable" || legacy.Announce || legacy.Host != "Old Mac" {
		t.Fatalf("unexpected legacy defaults: %+v", legacy)
	}
}

func TestLANDiscoveryKnownHostVerifyRouteBeforeCacheUpdate(t *testing.T) {
	const roomCode = "3eb1bd439947eb762998e566ccc2e099"
	link := "https://example.org/m#" + roomCode
	token := computeToken(roomCode)
	rid := watchRouteID(token)

	// 1. Verification fails (401 must NEVER be accepted as proof for newly discovered IP).
	t.Run("rejects unverified new IP", func(t *testing.T) {
		remote := newApp(nil, nil)
		remote.recent = []string{link}
		remote.hostsMeta = map[string]recentHost{
			link: {HostName: "Studio Mac", OS: "macos", ConnectedIP: "192.168.1.20", LocalIPs: []string{"192.168.1.20"}, ComputePort: 19421},
		}
		var probed atomic.Int32
		var imeCount, watchCount, persistCount atomic.Int32
		done := make(chan struct{}, 1)
		remote.lan.runOnUI = func(fn func()) { fn() }
		remote.lan.nativeControl = func(string) error { return nil }
		remote.lan.resolveName = func() string { return "Test iPhone" }
		remote.lan.onIMESync = func() { imeCount.Add(1) }
		remote.lan.onWatchSync = func() { watchCount.Add(1) }
		remote.lan.persistMeta = func(map[string]recentHost) { persistCount.Add(1) }
		remote.lan.transport = transport(func(req *http.Request) (*http.Response, error) {
			if req.URL.Path == "/api/compute/route" {
				probed.Add(1)
				select {
				case done <- struct{}{}:
				default:
				}
				return &http.Response{
					StatusCode: http.StatusUnauthorized,
					Header:     make(http.Header),
					Body:       io.NopCloser(strings.NewReader("")),
				}, nil
			}
			return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader("{}"))}, nil
		})

		remote.startLANDiscovery()
		defer remote.stopLANDiscovery()
		payload, _ := json.Marshal([]lanDevice{{
			ID: "mac-1", Name: "Studio Mac", Host: "Studio Mac",
			IP: "10.0.0.42", IPs: []string{"10.0.0.42"}, Port: 19425,
			OS: "darwin", Channel: "stable", RID: rid, Announce: false,
		}})
		remote.handleLANDevices(payload)

		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for verifyRoute probe")
		}
		time.Sleep(40 * time.Millisecond)

		if got := remote.hostsMeta[link]; got.ConnectedIP != "192.168.1.20" || got.ComputePort != 19421 {
			t.Fatalf("unverified route must not mutate hostsMeta: %+v", got)
		}
		if imeCount.Load() != 0 || watchCount.Load() != 0 || persistCount.Load() != 0 {
			t.Fatalf("unverified route must not trigger sync: ime=%d watch=%d persist=%d", imeCount.Load(), watchCount.Load(), persistCount.Load())
		}
	})

	// 2. Verification succeeds via valid HMAC challenge -> updates cache and triggers syncIME + syncWatch.
	t.Run("accepts verified new IP and syncs IME and Watch", func(t *testing.T) {
		var uiMu sync.Mutex
		remote := newApp(nil, nil)
		remote.recent = []string{link}
		remote.hostsMeta = map[string]recentHost{
			link: {HostName: "Studio Mac", OS: "macos", ConnectedIP: "192.168.1.20", LocalIPs: []string{"192.168.1.20"}, ComputePort: 19421},
		}
		var imeCount, watchCount, persistCount atomic.Int32
		updated := make(chan struct{}, 1)
		remote.lan.runOnUI = func(fn func()) {
			uiMu.Lock()
			fn()
			uiMu.Unlock()
			if watchCount.Load() > 0 {
				select {
				case updated <- struct{}{}:
				default:
				}
			}
		}
		remote.lan.nativeControl = func(string) error { return nil }
		remote.lan.resolveName = func() string { return "Test iPhone" }
		remote.lan.onIMESync = func() { imeCount.Add(1) }
		remote.lan.onWatchSync = func() { watchCount.Add(1) }
		remote.lan.persistMeta = func(map[string]recentHost) { persistCount.Add(1) }
		remote.lan.transport = transport(func(req *http.Request) (*http.Response, error) {
			if req.URL.Path != "/api/compute/route" {
				t.Errorf("unexpected path %s", req.URL.Path)
			}
			if req.Header.Get("Authorization") != "" {
				t.Errorf("verifyRoute must not send Authorization header")
			}
			nonce := req.Header.Get("X-Mypeless-Nonce")
			mac := hmac.New(sha256.New, []byte(token))
			mac.Write([]byte("mypeless-route:" + nonce))
			h := make(http.Header)
			h.Set("X-Mypeless-Proof", base64.StdEncoding.EncodeToString(mac.Sum(nil)))
			return &http.Response{
				StatusCode: http.StatusNoContent,
				Header:     h,
				Body:       io.NopCloser(strings.NewReader("")),
			}, nil
		})

		uiMu.Lock()
		remote.startLANDiscovery()
		payload, _ := json.Marshal([]lanDevice{{
			ID: "mac-1", Name: "Studio Mac", Host: "Studio Mac",
			IP: "10.0.0.42", IPs: []string{"10.0.0.42"}, Port: 19425,
			OS: "darwin", Channel: "stable", RID: rid, Announce: false,
		}})
		remote.handleLANDevices(payload)
		uiMu.Unlock()
		defer func() {
			uiMu.Lock()
			remote.stopLANDiscovery()
			uiMu.Unlock()
		}()

		select {
		case <-updated:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for verified LAN route update")
		}

		uiMu.Lock()
		got := remote.hostsMeta[link]
		refreshed := remote.lan.refreshedLinks[link]
		uiMu.Unlock()
		if got.ConnectedIP != "10.0.0.42" || got.ComputePort != 19425 {
			t.Fatalf("hostsMeta not updated after verifyRoute: %+v", got)
		}
		if len(got.LocalIPs) == 0 || got.LocalIPs[0] != "10.0.0.42" {
			t.Fatalf("expected verified IP promoted to front of LocalIPs: %+v", got.LocalIPs)
		}
		if imeCount.Load() != 1 || watchCount.Load() != 1 || persistCount.Load() != 1 {
			t.Fatalf("expected syncIME, syncWatch, and persistMeta once: ime=%d watch=%d persist=%d", imeCount.Load(), watchCount.Load(), persistCount.Load())
		}
		if !refreshed {
			t.Fatal("expected refreshedLinks marked true")
		}
	})
}

func TestApplyVerifiedLANRoutePreservesFasterPrimaryAndRecordsRealMetrics(t *testing.T) {
	const roomCode = "3eb1bd439947eb762998e566ccc2e099"
	link := "https://example.org/m#" + roomCode
	remote := newApp(nil, nil)
	remote.recent = []string{link}
	remote.hostsMeta = map[string]recentHost{
		link: {HostName: "Studio", OS: "macos", ConnectedIP: "10.1.0.99", LocalIPs: []string{"10.1.0.99"}, ComputePort: 19421},
	}
	remote.found = map[string]hostRoute{
		link: {online: true, sameSubnet: true, latency: 2 * time.Millisecond, bestIP: "10.1.0.99"},
	}
	remote.lan.onIMESync = func() {}
	remote.lan.onWatchSync = func() {}
	remote.lan.persistMeta = func(map[string]recentHost) {}

	dev := lanDevice{ID: "mac-1", Host: "Studio", OS: "darwin", Port: 19421}
	// Slower cross-subnet IP arrives later: must NOT overwrite faster ConnectedIP or found[link].
	remote.applyVerifiedLANRoute(link, dev, "192.168.50.50", 25*time.Millisecond, false)
	if got := remote.hostsMeta[link].ConnectedIP; got != "10.1.0.99" {
		t.Fatalf("slower IP overwrote faster ConnectedIP: got %q", got)
	}
	if !slices.Contains(remote.hostsMeta[link].LocalIPs, "192.168.50.50") {
		t.Fatalf("secondary verified IP should still be kept in LocalIPs: %v", remote.hostsMeta[link].LocalIPs)
	}
	if got := remote.found[link]; got.bestIP != "10.1.0.99" || got.latency != 2*time.Millisecond || !got.sameSubnet {
		t.Fatalf("found[link] should keep faster route, got %+v", got)
	}

	// Faster same-subnet IP arrives: MUST promote and record real measured latency/sameSubnet.
	remote.applyVerifiedLANRoute(link, dev, "10.1.0.100", 500*time.Microsecond, true)
	if got := remote.hostsMeta[link].ConnectedIP; got != "10.1.0.100" {
		t.Fatalf("faster IP should promote ConnectedIP, got %q", got)
	}
	if got := remote.found[link]; got.bestIP != "10.1.0.100" || got.latency != 500*time.Microsecond || !got.sameSubnet {
		t.Fatalf("expected real latency/sameSubnet recorded, got %+v", got)
	}
}

func TestPrioritizeLANPairIPsPrefersSameSubnet(t *testing.T) {
	_, net10, _ := net.ParseCIDR("10.1.0.168/24")
	got := prioritizeLANPairIPs(context.Background(), []string{"192.168.50.50", "100.64.0.251", "10.1.0.99"}, 19421, []net.Addr{net10}, false)
	want := []string{"10.1.0.99", "192.168.50.50", "100.64.0.251"}
	if !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}

	// With real TCP probing, reachable loopback listener should beat unreachable IP.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	_, portStr, _ := net.SplitHostPort(ln.Addr().String())
	port, _ := strconv.Atoi(portStr)
	gotTCP := prioritizeLANPairIPs(context.Background(), []string{"192.0.2.1", "127.0.0.1"}, port, nil, true)
	if gotTCP[0] != "127.0.0.1" {
		t.Fatalf("expected reachable 127.0.0.1 first, got %v", gotTCP)
	}
}

func TestLANDiscoverySelectPairedVsUnknownHost(t *testing.T) {
	const roomCode = "3eb1bd439947eb762998e566ccc2e099"
	link := "https://example.org/m#" + roomCode
	rid := watchRouteID(computeToken(roomCode))
	_, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}

	var (
		uiMu        sync.Mutex
		nativeCalls []string
	)
	done404 := make(chan struct{}, 1)
	remote := newApp(nil, nil)
	remote.recent = []string{link}
	remote.hostsMeta = map[string]recentHost{
		link: {HostName: "Studio Mac", OS: "macos", ConnectedIP: "10.0.0.10", ComputePort: 19421},
	}
	remote.lan.runOnUI = func(fn func()) {
		uiMu.Lock()
		fn()
		hasGuide := remote.lan.guideHost != ""
		uiMu.Unlock()
		if hasGuide {
			select {
			case done404 <- struct{}{}:
			default:
			}
		}
	}
	remote.lan.resolveIdentity = func() (ed25519.PrivateKey, error) { return priv, nil }
	remote.lan.transport = transport(func(req *http.Request) (*http.Response, error) {
		if req.URL.Path == "/api/discovery/pair-request" {
			return &http.Response{
				StatusCode: http.StatusNotFound,
				Header:     make(http.Header),
				Body:       io.NopCloser(strings.NewReader("not found")),
			}, nil
		}
		return &http.Response{StatusCode: http.StatusNoContent, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(""))}, nil
	})
	remote.lan.nativeControl = func(method string) error {
		nativeCalls = append(nativeCalls, method)
		return nil
	}
	remote.lan.resolveName = func() string { return "iPhone 16 Pro" }

	uiMu.Lock()
	remote.startLANDiscovery()
	payload, _ := json.Marshal([]lanDevice{
		{ID: "known", Name: "Studio Mac", Host: "Studio Mac", IP: "10.0.0.12", IPs: []string{"10.0.0.12"}, Port: 20421, OS: "darwin", RID: rid},
		{ID: "stranger", Name: "OFFICE-PC", Host: "OFFICE-PC", IP: "10.0.0.88", IPs: []string{"10.0.0.88"}, Port: 19421, OS: "windows", RID: "deadbeefcafebabe"},
	})
	remote.handleLANDevices(payload)

	// Selecting unknown host on legacy desktop (404) falls back cleanly to QR pairing guide without connecting.
	remote.selectLANDevice(lanDevice{ID: "stranger", Name: "OFFICE-PC", Host: "OFFICE-PC", IP: "10.0.0.88", IPs: []string{"10.0.0.88"}, Port: 19421, OS: "windows"})
	uiMu.Unlock()
	select {
	case <-done404:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for 404 guideHost fallback")
	}
	uiMu.Lock()
	if remote.lan.open || remote.connecting || remote.connected || remote.room.code != "" {
		uiMu.Unlock()
		t.Fatalf("legacy unknown host must never auto-connect: open=%v connecting=%v connected=%v room=%+v", remote.lan.open, remote.connecting, remote.connected, remote.room)
	}
	if remote.lan.guideHost != "OFFICE-PC" {
		uiMu.Unlock()
		t.Fatalf("expected guideHost OFFICE-PC, got %q", remote.lan.guideHost)
	}
	if !slices.Equal(nativeCalls, []string{"startLANDiscovery", "stopLANDiscovery"}) {
		uiMu.Unlock()
		t.Fatalf("unexpected native calls: %v", nativeCalls)
	}

	// Reopen and select paired host -> injects discovered IP/port as top-priority direct target and connects.
	remote.startLANDiscovery()
	remote.handleLANDevices(payload)
	remote.selectLANDevice(lanDevice{ID: "known", Name: "Studio Mac", Host: "Studio Mac", IP: "10.0.0.12", IPs: []string{"10.0.0.12"}, Port: 20421, OS: "darwin", RID: rid})
	if remote.lan.open || !remote.connecting || remote.currentRoomLink() != link {
		uiMu.Unlock()
		t.Fatalf("paired host should connect directly: open=%v connecting=%v link=%q", remote.lan.open, remote.connecting, remote.currentRoomLink())
	}
	if !slices.Equal(remote.lastDirect.IPs, []string{"10.0.0.12", "10.0.0.10"}) || remote.lastDirect.Port != 20421 {
		uiMu.Unlock()
		t.Fatalf("paired tap should prioritize tapped LAN IP/port: got %+v", remote.lastDirect)
	}
	uiMu.Unlock()
}

func TestPairRequestApprovedFlowAndSignature(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	wantDeviceID := hex.EncodeToString(pub[:16])
	const inviteCode = "abcdef0123456789abcdef0123456789"
	const inviteURL = "https://mypeless.ybbapp.com/m#" + inviteCode
	fixedNow := time.Unix(1766400123, 0)

	var (
		mu             sync.Mutex
		reqHosts       []string
		pollCount      int
		verifiedReq    bool
		persistedCount atomic.Int32
	)
	connectedCh := make(chan struct{}, 1)

	remote := newApp(nil, nil)
	remote.now = func() time.Time { return fixedNow }
	remote.lan.platform = "android"
	remote.lan.pairPollInterval = 15 * time.Millisecond
	remote.lan.pairTimeout = 2 * time.Second
	remote.lan.nativeControl = func(string) error { return nil }
	remote.lan.resolveName = func() string { return "MEIZU 21 Pro" }
	remote.lan.resolveIdentity = func() (ed25519.PrivateKey, error) { return priv, nil }
	remote.lan.persistMeta = func(map[string]recentHost) {
		persistedCount.Add(1)
	}
	remote.lan.runOnUI = func(fn func()) {
		mu.Lock()
		defer mu.Unlock()
		fn()
		if remote.connecting && remote.currentRoomLink() == inviteURL {
			select {
			case connectedCh <- struct{}{}:
			default:
			}
		}
	}
	remote.lan.transport = transport(func(req *http.Request) (*http.Response, error) {
		// Simulate first IP unreachable, second IP succeeds.
		if req.URL.Hostname() == "192.168.50.11" {
			return nil, errors.New("dial timeout")
		}
		mu.Lock()
		reqHosts = append(reqHosts, req.URL.Host+req.URL.Path)
		mu.Unlock()

		body, _ := io.ReadAll(req.Body)
		switch req.URL.Path {
		case "/api/discovery/pair-request":
			var p lanPairRequestPayload
			if err := json.Unmarshal(body, &p); err != nil {
				t.Errorf("invalid pair-request json: %v", err)
			}
			if p.DeviceID != wantDeviceID || p.DeviceName != "MEIZU 21 Pro" || p.Platform != "android" || p.Timestamp != fixedNow.Unix() {
				t.Errorf("unexpected pair-request payload: %+v", p)
			}
			gotPub, err := base64.StdEncoding.DecodeString(p.PublicKey)
			if err != nil || !slices.Equal(gotPub, pub) {
				t.Errorf("unexpected publicKey: err=%v", err)
			}
			gotSig, err := base64.StdEncoding.DecodeString(p.Signature)
			msg := fmt.Sprintf("mypeless-pair-req\n%s\n%d", p.DeviceID, p.Timestamp)
			if err != nil || !ed25519.Verify(pub, []byte(msg), gotSig) {
				t.Errorf("pair-request signature verification failed")
			}
			mu.Lock()
			verifiedReq = true
			mu.Unlock()
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     make(http.Header),
				Body:       io.NopCloser(strings.NewReader(`{"ok":true,"status":"pending","requestId":"req-123","requestSecret":"sec-456","expiresInSec":60}`)),
			}, nil

		case "/api/discovery/pair-status":
			var p lanPairStatusPayload
			if err := json.Unmarshal(body, &p); err != nil {
				t.Errorf("invalid pair-status json: %v", err)
			}
			if p.RequestID != "req-123" || p.RequestSecret != "sec-456" {
				t.Errorf("unexpected pair-status payload: %+v", p)
			}
			mu.Lock()
			pollCount++
			n := pollCount
			mu.Unlock()
			if n == 1 {
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     make(http.Header),
					Body:       io.NopCloser(strings.NewReader(`{"ok":true,"status":"pending"}`)),
				}, nil
			}
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     make(http.Header),
				Body: io.NopCloser(strings.NewReader(`{
					"ok": true,
					"status": "approved",
					"invite": "` + inviteURL + `",
					"lanIPs": ["192.168.50.50", "192.168.50.81"],
					"port": 19421,
					"hostName": "elo",
					"os": "darwin"
				}`)),
			}, nil
		default:
			return &http.Response{StatusCode: http.StatusNotFound, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(""))}, nil
		}
	})

	mu.Lock()
	remote.startLANDiscovery()
	dev := lanDevice{
		ID: "elo-1", Name: "elo", Host: "elo",
		IP: "192.168.50.11", IPs: []string{"192.168.50.11", "192.168.50.50"},
		Port: 19421, OS: "darwin", RID: "deadbeef00112233",
	}
	remote.selectLANDevice(dev)
	mu.Unlock()

	select {
	case <-connectedCh:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for approved pair-request auto-connect")
	}

	mu.Lock()
	defer mu.Unlock()
	if !verifiedReq || pollCount < 2 || persistedCount.Load() != 1 {
		t.Fatalf("unexpected flow counters: verifiedReq=%v pollCount=%d persisted=%d", verifiedReq, pollCount, persistedCount.Load())
	}
	if remote.lan.open || remote.lan.pendingHost != "" || !remote.connecting {
		t.Fatalf("expected discovery & pending closed and connecting started: open=%v pending=%q connecting=%v", remote.lan.open, remote.lan.pendingHost, remote.connecting)
	}
	meta := remote.hostsMeta[inviteURL]
	if meta.HostName != "elo" || meta.OS != "macos" || meta.ConnectedIP != "192.168.50.50" || meta.ComputePort != 19421 || !slices.Equal(meta.LocalIPs, []string{"192.168.50.50", "192.168.50.81"}) {
		t.Fatalf("unexpected pre-populated hostsMeta: %+v", meta)
	}
	if !slices.Equal(remote.lastDirect.IPs, []string{"192.168.50.50", "192.168.50.81"}) || remote.lastDirect.Port != 19421 {
		t.Fatalf("expected direct LAN target from approval response: %+v", remote.lastDirect)
	}

	// Verify fallback when approval response omits lanIPs/port: reuses discovered device IPs/port.
	t.Run("approved response without lanIPs falls back to discovered device IPs and port", func(t *testing.T) {
		var fbMu sync.Mutex
		fbDone := make(chan struct{}, 1)
		fb := newApp(nil, nil)
		fb.lan.pairPollInterval = 10 * time.Millisecond
		fb.lan.pairTimeout = 2 * time.Second
		fb.lan.nativeControl = func(string) error { return nil }
		fb.lan.resolveName = func() string { return "iPhone" }
		fb.lan.resolveIdentity = func() (ed25519.PrivateKey, error) { return priv, nil }
		fb.lan.runOnUI = func(fn func()) {
			fbMu.Lock()
			fn()
			ok := fb.connecting
			fbMu.Unlock()
			if ok {
				select {
				case fbDone <- struct{}{}:
				default:
				}
			}
		}
		fb.lan.transport = transport(func(req *http.Request) (*http.Response, error) {
			if req.URL.Path == "/api/discovery/pair-request" {
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     make(http.Header),
					Body:       io.NopCloser(strings.NewReader(`{"ok":true,"status":"pending","requestId":"fb-1","requestSecret":"fb-sec"}`)),
				}, nil
			}
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     make(http.Header),
				Body:       io.NopCloser(strings.NewReader(`{"ok":true,"status":"approved","invite":"` + inviteURL + `"}`)),
			}, nil
		})
		fbMu.Lock()
		fb.startLANDiscovery()
		fb.requestLANPairing(lanDevice{ID: "win-1", Host: "OFFICE-PC", IP: "10.0.0.42", IPs: []string{"10.0.0.42"}, Port: 20500, OS: "windows"})
		fbMu.Unlock()
		select {
		case <-fbDone:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for fallback approval")
		}
		fbMu.Lock()
		defer fbMu.Unlock()
		if !slices.Equal(fb.lastDirect.IPs, []string{"10.0.0.42"}) || fb.lastDirect.Port != 20500 {
			t.Fatalf("expected fallback to dev IPs/port: %+v", fb.lastDirect)
		}
		if meta := fb.hostsMeta[inviteURL]; meta.HostName != "OFFICE-PC" || meta.OS != "windows" || meta.ConnectedIP != "10.0.0.42" || meta.ComputePort != 20500 {
			t.Fatalf("unexpected fallback hostsMeta: %+v", meta)
		}
	})
}

func TestPairRequestErrorAndCancellationCases(t *testing.T) {
	_, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}

	// Security checks on sendLANPairRequest / sendLANPairStatus: reject public/virtual IPs and redirects.
	for _, badIP := range []string{"8.8.8.8", "198.18.0.1", "169.254.1.2"} {
		if _, _, err := sendLANPairRequest(context.Background(), badIP, 19421, lanPairRequestPayload{}, nil); err == nil {
			t.Fatalf("expected pair-request to reject %s", badIP)
		}
		if _, _, err := sendLANPairStatus(context.Background(), badIP, 19421, lanPairStatusPayload{}, nil); err == nil {
			t.Fatalf("expected pair-status to reject %s", badIP)
		}
	}
	redirectTransport := transport(func(*http.Request) (*http.Response, error) {
		h := make(http.Header)
		h.Set("Location", "http://evil.example.com/")
		return &http.Response{StatusCode: http.StatusFound, Header: h, Body: io.NopCloser(strings.NewReader(""))}, nil
	})
	if _, _, err := sendLANPairRequest(context.Background(), "192.168.50.50", 19421, lanPairRequestPayload{}, redirectTransport); err == nil {
		t.Fatal("expected pair-request redirect to be blocked")
	}

	cases := []struct {
		name       string
		reqCode    int
		reqBody    string
		statusCode int
		statusBody string
		wantStatus string
	}{
		{
			name:       "blocked 403",
			reqCode:    http.StatusForbidden,
			reqBody:    `{"ok":false,"status":"blocked"}`,
			wantStatus: "该电脑已阻止此设备，请在电脑端设备管理中解除",
		},
		{
			name:       "unavailable 503",
			reqCode:    http.StatusServiceUnavailable,
			reqBody:    `{"ok":false,"status":"unavailable"}`,
			wantStatus: "电脑端暂未就绪，请打开电脑端 Mypeless 后重试",
		},
		{
			name:       "rejected during poll",
			reqCode:    http.StatusOK,
			reqBody:    `{"ok":true,"status":"pending","requestId":"r1","requestSecret":"s1"}`,
			statusCode: http.StatusOK,
			statusBody: `{"ok":true,"status":"rejected"}`,
			wantStatus: "电脑端已拒绝连接请求",
		},
		{
			name:       "expired 404 during poll",
			reqCode:    http.StatusOK,
			reqBody:    `{"ok":true,"status":"pending","requestId":"r1","requestSecret":"s1"}`,
			statusCode: http.StatusNotFound,
			statusBody: `{"ok":false,"status":"expired"}`,
			wantStatus: "连接请求已超时，请重试或改用扫码",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			done := make(chan struct{}, 1)
			var mu sync.Mutex
			remote := newApp(nil, nil)
			remote.lan.pairPollInterval = 10 * time.Millisecond
			remote.lan.pairTimeout = 2 * time.Second
			remote.lan.nativeControl = func(string) error { return nil }
			remote.lan.resolveName = func() string { return "iPhone" }
			remote.lan.resolveIdentity = func() (ed25519.PrivateKey, error) { return priv, nil }
			remote.lan.runOnUI = func(fn func()) {
				mu.Lock()
				fn()
				finished := remote.lan.pendingHost == "" && remote.status != ""
				mu.Unlock()
				if finished {
					select {
					case done <- struct{}{}:
					default:
					}
				}
			}
			remote.lan.transport = transport(func(req *http.Request) (*http.Response, error) {
				if req.URL.Path == "/api/discovery/pair-request" {
					return &http.Response{StatusCode: tc.reqCode, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(tc.reqBody))}, nil
				}
				return &http.Response{StatusCode: tc.statusCode, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(tc.statusBody))}, nil
			})

			mu.Lock()
			remote.startLANDiscovery()
			remote.requestLANPairing(lanDevice{ID: "d1", Host: "Studio Mac", IP: "192.168.50.50", IPs: []string{"192.168.50.50"}, Port: 19421})
			mu.Unlock()
			defer func() {
				mu.Lock()
				remote.stopLANDiscovery()
				mu.Unlock()
			}()

			select {
			case <-done:
			case <-time.After(2 * time.Second):
				t.Fatalf("timed out waiting for %s", tc.name)
			}
			mu.Lock()
			gotStatus := remote.status
			gotPending := remote.lan.pendingHost
			mu.Unlock()
			if gotPending != "" || gotStatus != tc.wantStatus {
				t.Fatalf("got pending=%q status=%q, want pending=\"\" status=%q", gotPending, gotStatus, tc.wantStatus)
			}
		})
	}

	t.Run("cancel cleanly aborts polling and ignores late approval", func(t *testing.T) {
		var mu sync.Mutex
		polled := make(chan struct{}, 1)
		remote := newApp(nil, nil)
		remote.lan.pairPollInterval = 15 * time.Millisecond
		remote.lan.pairTimeout = 2 * time.Second
		remote.lan.nativeControl = func(string) error { return nil }
		remote.lan.resolveName = func() string { return "iPhone" }
		remote.lan.resolveIdentity = func() (ed25519.PrivateKey, error) { return priv, nil }
		remote.lan.runOnUI = func(fn func()) {
			mu.Lock()
			defer mu.Unlock()
			fn()
		}
		remote.lan.transport = transport(func(req *http.Request) (*http.Response, error) {
			if req.URL.Path == "/api/discovery/pair-request" {
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     make(http.Header),
					Body:       io.NopCloser(strings.NewReader(`{"ok":true,"status":"pending","requestId":"r1","requestSecret":"s1"}`)),
				}, nil
			}
			select {
			case polled <- struct{}{}:
			default:
			}
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     make(http.Header),
				Body:       io.NopCloser(strings.NewReader(`{"ok":true,"status":"pending"}`)),
			}, nil
		})

		mu.Lock()
		remote.startLANDiscovery()
		remote.requestLANPairing(lanDevice{ID: "d1", Host: "Studio Mac", IP: "192.168.50.50", IPs: []string{"192.168.50.50"}, Port: 19421})
		mu.Unlock()
		select {
		case <-polled:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for first status poll")
		}
		mu.Lock()
		remote.stopLANDiscovery()
		mu.Unlock()
		time.Sleep(40 * time.Millisecond)
		mu.Lock()
		defer mu.Unlock()
		if remote.lan.pendingHost != "" || remote.connecting {
			t.Fatalf("expected clean cancellation: pending=%q connecting=%v", remote.lan.pendingHost, remote.connecting)
		}
	})
}

func TestLANAnnounceSecurityPeriodicRefreshAndLeave(t *testing.T) {
	if lanAnnounceInterval != 2500*time.Millisecond {
		t.Fatalf("lanAnnounceInterval = %v, want 2.5s", lanAnnounceInterval)
	}

	// 1. Public IP rejected without hitting transport.
	var hitPublic atomic.Int32
	err := sendLANAnnounce(context.Background(), "8.8.8.8", 19421, lanAnnouncePayload{
		ID: newEphemeralSessionID(), Name: "iPhone", Platform: "ios", Action: "announce",
	}, transport(func(*http.Request) (*http.Response, error) {
		hitPublic.Add(1)
		return nil, errors.New("should not be called")
	}))
	if err == nil || hitPublic.Load() != 0 {
		t.Fatalf("expected public IP rejected without request: err=%v hits=%d", err, hitPublic.Load())
	}

	// 2. Redirect blocked (http.ErrUseLastResponse), never followed.
	var redirectHits atomic.Int32
	err = sendLANAnnounce(context.Background(), "10.0.0.12", 19421, lanAnnouncePayload{
		ID: newEphemeralSessionID(), Name: "iPhone", Platform: "ios", Action: "announce",
	}, transport(func(req *http.Request) (*http.Response, error) {
		redirectHits.Add(1)
		h := make(http.Header)
		h.Set("Location", "http://evil.example.com/steal")
		return &http.Response{
			StatusCode: http.StatusFound,
			Header:     h,
			Body:       io.NopCloser(strings.NewReader("")),
		}, nil
	}))
	if err == nil || redirectHits.Load() != 1 {
		t.Fatalf("expected redirect blocked after 1 attempt: err=%v hits=%d", err, redirectHits.Load())
	}

	// 3. Full announce lifecycle: ephemeral 32-hex session ID, no credentials, only announce=true targets, periodic refresh, leave on stop.
	type recordedReq struct {
		host    string
		path    string
		payload lanAnnouncePayload
		auth    string
		devID   string
	}
	var mu sync.Mutex
	var reqs []recordedReq
	announcedTwice := make(chan struct{}, 1)
	leftCh := make(chan struct{}, 1)

	remote := newApp(nil, nil)
	remote.lan.platform = "android"
	remote.lan.announceInterval = 45 * time.Millisecond
	remote.lan.nativeControl = func(string) error { return nil }
	remote.lan.resolveName = func() string { return "Pixel 9" }
	remote.lan.transport = transport(func(req *http.Request) (*http.Response, error) {
		body, _ := io.ReadAll(req.Body)
		var p lanAnnouncePayload
		if err := json.Unmarshal(body, &p); err != nil {
			t.Errorf("invalid announce json: %v", err)
		}
		mu.Lock()
		reqs = append(reqs, recordedReq{
			host:    req.URL.Host,
			path:    req.URL.Path,
			payload: p,
			auth:    req.Header.Get("Authorization"),
			devID:   req.Header.Get("X-Mypeless-Device-ID"),
		})
		announceCount := 0
		for _, r := range reqs {
			if r.payload.Action == "announce" {
				announceCount++
			}
		}
		mu.Unlock()
		if announceCount >= 2 {
			select {
			case announcedTwice <- struct{}{}:
			default:
			}
		}
		if p.Action == "leave" {
			select {
			case leftCh <- struct{}{}:
			default:
			}
		}
		return &http.Response{
			StatusCode: http.StatusNoContent,
			Header:     make(http.Header),
			Body:       io.NopCloser(strings.NewReader("")),
		}, nil
	})

	remote.startLANDiscovery()
	firstSessionID := remote.lan.sessionID
	if len(firstSessionID) != 32 || firstSessionID != strings.ToLower(firstSessionID) {
		t.Fatalf("expected 32-char lowercase hex session ID, got %q", firstSessionID)
	}
	if _, err := hex.DecodeString(firstSessionID); err != nil {
		t.Fatalf("session ID is not valid hex: %q", firstSessionID)
	}

	rawDevices, _ := json.Marshal([]lanDevice{
		{ID: "d1", Name: "Mac", Host: "Mac", IP: "10.0.0.12", IPs: []string{"10.0.0.12"}, Port: 19421, OS: "darwin", Announce: true},
		{ID: "d2", Name: "LegacyMac", Host: "LegacyMac", IP: "10.0.0.19", IPs: []string{"10.0.0.19"}, Port: 19421, OS: "darwin", Announce: false},
	})
	remote.handleLANDevices(rawDevices)

	select {
	case <-announcedTwice:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for periodic announce refresh")
	}

	remote.stopLANDiscovery()
	select {
	case <-leftCh:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for leave request on stop")
	}

	mu.Lock()
	snapshot := slices.Clone(reqs)
	mu.Unlock()

	var sawAnnounce, sawLeave int
	for _, r := range snapshot {
		if r.host != "10.0.0.12:19421" {
			t.Fatalf("unexpected announce target %q (announce=false host must not be contacted)", r.host)
		}
		if r.path != "/api/discovery/announce" {
			t.Fatalf("unexpected announce path %q", r.path)
		}
		if r.auth != "" || r.devID != "" {
			t.Fatalf("announce must never include credentials: auth=%q devID=%q", r.auth, r.devID)
		}
		if r.payload.ID != firstSessionID || r.payload.Name != "Pixel 9" || r.payload.Platform != "android" {
			t.Fatalf("unexpected announce payload: %+v", r.payload)
		}
		switch r.payload.Action {
		case "announce":
			sawAnnounce++
		case "leave":
			sawLeave++
		default:
			t.Fatalf("unexpected action %q", r.payload.Action)
		}
	}
	if sawAnnounce < 2 || sawLeave != 1 {
		t.Fatalf("expected >=2 announce and 1 leave, got announce=%d leave=%d", sawAnnounce, sawLeave)
	}

	// Reopening generates a fresh ephemeral session ID.
	remote.startLANDiscovery()
	secondSessionID := remote.lan.sessionID
	remote.stopLANDiscovery()
	if secondSessionID == "" || secondSessionID == firstSessionID || len(secondSessionID) != 32 {
		t.Fatalf("expected distinct 32-char hex session ID on reopen: first=%q second=%q", firstSessionID, secondSessionID)
	}
}

func TestLoadStoredHostsWatchSyncSafety(t *testing.T) {
	link := "https://example.org/m#" + code
	recentJSON, _ := json.Marshal([]string{link})
	metaJSON, _ := json.Marshal(map[string]recentHost{
		link: {HostName: "Studio Mac", OS: "macos", ConnectedIP: "10.0.0.12", ComputePort: 19421},
	})

	t.Run("first launch ErrNotFound is safe to sync empty snapshot", func(t *testing.T) {
		remote := newApp(nil, nil)
		safe := remote.loadStoredHosts(func(string) ([]byte, error) {
			return nil, mygo.ErrSecretNotFound
		})
		if !safe || len(remote.recent) != 0 {
			t.Fatalf("expected safe=true and empty recent on first launch, got safe=%v recent=%v", safe, remote.recent)
		}
	})

	t.Run("transient read error on mobile-recent blocks empty watch overwrite", func(t *testing.T) {
		remote := newApp(nil, nil)
		safe := remote.loadStoredHosts(func(key string) ([]byte, error) {
			if key == "mobile-recent" {
				return nil, errors.New("keychain temporarily unavailable")
			}
			return metaJSON, nil
		})
		if safe {
			t.Fatal("transient error on mobile-recent must return watchSyncSafe=false")
		}
	})

	t.Run("corrupt JSON on mobile-recent blocks watch overwrite", func(t *testing.T) {
		remote := newApp(nil, nil)
		safe := remote.loadStoredHosts(func(key string) ([]byte, error) {
			if key == "mobile-recent" {
				return []byte("{broken"), nil
			}
			return nil, mygo.ErrSecretNotFound
		})
		if safe {
			t.Fatal("corrupt mobile-recent JSON must return watchSyncSafe=false")
		}
	})

	t.Run("transient read error on mobile-recent-meta blocks watch overwrite", func(t *testing.T) {
		remote := newApp(nil, nil)
		safe := remote.loadStoredHosts(func(key string) ([]byte, error) {
			if key == "mobile-recent" {
				return recentJSON, nil
			}
			return nil, errors.New("io error")
		})
		if safe {
			t.Fatal("transient error on mobile-recent-meta must return watchSyncSafe=false")
		}
	})

	t.Run("valid recent and meta loads and allows watch sync", func(t *testing.T) {
		remote := newApp(nil, nil)
		safe := remote.loadStoredHosts(func(key string) ([]byte, error) {
			if key == "mobile-recent" {
				return recentJSON, nil
			}
			return metaJSON, nil
		})
		if !safe || len(remote.recent) != 1 || remote.hostsMeta[link].HostName != "Studio Mac" {
			t.Fatalf("expected safe load, got safe=%v recent=%v meta=%+v", safe, remote.recent, remote.hostsMeta)
		}
	})
}

func TestLANDiscoveryEndToEndWithPhonemicService(t *testing.T) {
	svc := phonemic.NewService()
	defer svc.Close()

	srv := httptest.NewServer(svc.DiscoveryHTTPHandler())
	defer srv.Close()

	host, portStr, err := net.SplitHostPort(srv.Listener.Addr().String())
	if err != nil {
		t.Fatalf("split server addr: %v", err)
	}
	port, err := strconv.Atoi(portStr)
	if err != nil {
		t.Fatalf("parse server port: %v", err)
	}

	// 1. When desktop discovery is inactive, announce returns 200 accepted=false and records nothing.
	if err := sendLANAnnounce(context.Background(), host, port, lanAnnouncePayload{
		ID:       newEphemeralSessionID(),
		Name:     "Inactive Probe",
		Platform: "ios",
		Action:   "announce",
	}, nil); err != nil {
		t.Fatalf("inactive announce returned unexpected error: %v", err)
	}
	if devs := svc.NearbyDevices(); len(devs) != 0 {
		t.Fatalf("expected no nearby devices while desktop discovery inactive, got %+v", devs)
	}

	// 2. Enable desktop discovery and drive mobile LAN discovery over real loopback HTTP.
	svc.SetDiscoveryActive(true)
	defer svc.SetDiscoveryActive(false)

	remote := newApp(nil, nil)
	remote.lan.platform = "ios"
	remote.lan.announceInterval = 100 * time.Millisecond
	remote.lan.nativeControl = func(string) error { return nil }
	remote.lan.resolveName = func() string { return "Evan iPhone 16" }

	remote.startLANDiscovery()
	sessionID := remote.lan.sessionID

	rawDevices, err := json.Marshal([]lanDevice{{
		ID:       "desktop-loopback",
		Name:     "Studio Mac",
		Host:     "Studio Mac.local",
		IP:       host,
		IPs:      []string{host},
		Port:     port,
		OS:       "darwin",
		Channel:  "stable",
		Announce: true,
	}})
	if err != nil {
		t.Fatal(err)
	}
	remote.handleLANDevices(rawDevices)

	waitForNearby := func(wantCount int) []phonemic.NearbyDevice {
		t.Helper()
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			var mobiles []phonemic.NearbyDevice
			for _, d := range svc.NearbyDevices() {
				if d.Role == "mobile" && d.ID == sessionID {
					mobiles = append(mobiles, d)
				}
			}
			if len(mobiles) == wantCount {
				return mobiles
			}
			time.Sleep(15 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for %d matching mobile nearby devices; current=%+v", wantCount, svc.NearbyDevices())
		return nil
	}

	mobiles := waitForNearby(1)
	got := mobiles[0]
	if got.Name != "Evan iPhone 16" || got.Platform != "ios" || got.Role != "mobile" || got.Verified || !slices.Equal(got.Addresses, []string{host}) {
		t.Fatalf("unexpected desktop-side mobile nearby record: %+v", got)
	}
	if paired := svc.PhoneDevices(); len(paired) != 0 {
		t.Fatalf("LAN discovery must stay isolated from PhoneDevices: %+v", paired)
	}

	// 3. Stopping mobile discovery sends a real leave request and clears the desktop entry immediately.
	remote.stopLANDiscovery()
	waitForNearby(0)

	// 4. Verify IPv6 bracketed URL handling end-to-end when IPv6 loopback is available.
	ln6, err := net.Listen("tcp6", "[::1]:0")
	if err != nil {
		t.Skipf("IPv6 loopback unavailable: %v", err)
	}
	srv6 := &httptest.Server{
		Listener: ln6,
		Config:   &http.Server{Handler: svc.DiscoveryHTTPHandler()},
	}
	srv6.Start()
	defer srv6.Close()

	v6Port := ln6.Addr().(*net.TCPAddr).Port
	v6ID := newEphemeralSessionID()
	if err := sendLANAnnounce(context.Background(), "::1", v6Port, lanAnnouncePayload{
		ID:       v6ID,
		Name:     "Pixel IPv6",
		Platform: "android",
		Action:   "announce",
	}, nil); err != nil {
		t.Fatalf("IPv6 announce failed: %v", err)
	}
	foundV6 := false
	for _, d := range svc.NearbyDevices() {
		if d.ID == v6ID && d.Platform == "android" && d.Name == "Pixel IPv6" && slices.Equal(d.Addresses, []string{"::1"}) {
			foundV6 = true
		}
	}
	if !foundV6 {
		t.Fatalf("IPv6 announced mobile not found in NearbyDevices: %+v", svc.NearbyDevices())
	}
	if err := sendLANAnnounce(context.Background(), "::1", v6Port, lanAnnouncePayload{
		ID:       v6ID,
		Name:     "Pixel IPv6",
		Platform: "android",
		Action:   "leave",
	}, nil); err != nil {
		t.Fatalf("IPv6 leave failed: %v", err)
	}
	for _, d := range svc.NearbyDevices() {
		if d.ID == v6ID {
			t.Fatalf("IPv6 mobile remained after leave: %+v", d)
		}
	}
}
