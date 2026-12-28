package phonemic

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestDiscoveryAnnounceEndpoint(t *testing.T) {
	now := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	svc := NewService(func(s *Service) {
		s.browseBonjour = func(ctx context.Context, _ func(bonjourBrowseEvent)) { <-ctx.Done() }
		s.now = func() time.Time { return now }
		s.hostInfo = func() (string, []string) { return "MacBook-Pro.local", []string{"192.168.1.10"} }
	})
	defer svc.Close()

	done := make(chan struct{})
	close(done)
	room := &pairing{ctx: t.Context(), cancel: func() {}, done: done, computePort: 19421}
	svc.room = room
	svc.state.DeviceID = testCode
	svc.state.HostName = "MacBook-Pro.local"
	svc.state.Invite = "https://example.com/m#" + testCode
	svc.SetHostVersion("0.3.202", 2)
	handler := svc.computeHandler(room, &testCompute{})

	post := func(remoteAddr string, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/discovery/announce", strings.NewReader(body))
		req.RemoteAddr = remoteAddr
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}

	// Non-POST method rejected.
	getReq := httptest.NewRequest(http.MethodGet, "/api/discovery/announce", nil)
	getReq.RemoteAddr = "192.168.1.50:54321"
	getRec := httptest.NewRecorder()
	handler.ServeHTTP(getRec, getReq)
	if getRec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET status = %d, want 405", getRec.Code)
	}

	// Non-LAN source IPs rejected with 403.
	for _, remote := range []string{"192.0.2.1:1234", "8.8.8.8:443", "[2001:db8::1]:1234", "bad-addr"} {
		rec := post(remote, `{"id":"0123456789abcdef","name":"Phone","platform":"ios"}`)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("non-LAN %s status = %d, want 403", remote, rec.Code)
		}
	}

	// Discovery inactive -> 200 {"ok":true,"accepted":false} with zero host metadata leaked.
	inactiveRec := post("192.168.1.50:54321", `{"id":"0123456789abcdef","name":"Evan iPhone","platform":"ios"}`)
	if inactiveRec.Code != http.StatusOK {
		t.Fatalf("inactive status = %d, want 200", inactiveRec.Code)
	}
	var inactiveResp map[string]any
	if err := json.Unmarshal(inactiveRec.Body.Bytes(), &inactiveResp); err != nil {
		t.Fatal(err)
	}
	if inactiveResp["ok"] != true || inactiveResp["accepted"] != false {
		t.Fatalf("inactive resp = %+v", inactiveResp)
	}
	if _, leaked := inactiveResp["hostName"]; leaked {
		t.Fatalf("inactive response leaked hostName: %+v", inactiveResp)
	}
	if len(svc.NearbyDevices()) != 0 {
		t.Fatalf("expected no nearby devices while inactive, got %+v", svc.NearbyDevices())
	}

	// Enable discovery and verify valid iOS + Android announces.
	svc.SetDiscoveryActive(true)
	if !svc.DiscoveryActive() {
		t.Fatal("expected DiscoveryActive() == true")
	}

	iosRec := post("192.168.1.50:54321", `{"id":"0123456789abcdef","name":"Evan's\niPhone\u0000\t16","platform":"ios"}`)
	if iosRec.Code != http.StatusOK {
		t.Fatalf("ios announce status = %d body=%s", iosRec.Code, iosRec.Body.String())
	}
	rawResp := iosRec.Body.String()
	if strings.Contains(rawResp, testCode) || strings.Contains(rawResp, roomFor(testCode)) || strings.Contains(rawResp, computeToken(testCode)) {
		t.Fatalf("announce response leaked sensitive secret: %s", rawResp)
	}
	var iosResp map[string]any
	if err := json.Unmarshal(iosRec.Body.Bytes(), &iosResp); err != nil {
		t.Fatal(err)
	}
	if iosResp["ok"] != true || iosResp["accepted"] != true || iosResp["hostName"] != "MacBook-Pro.local" ||
		iosResp["os"] != runtime.GOOS || iosResp["rid"] != bonjourRID(testCode) {
		t.Fatalf("ios resp = %+v", iosResp)
	}
	if iosResp["ver"] != "0.3.202" || iosResp["version"] != "0.3.202" || iosResp["proto"] != 2.0 || iosResp["protocolVersion"] != 2.0 {
		t.Fatalf("ios announce missing ver/proto: %+v", iosResp)
	}
	for _, sensitive := range []string{"sttEngine", "aiEnabled", "caps", "injectEnabled"} {
		if _, leaked := iosResp[sensitive]; leaked {
			t.Fatalf("unauthenticated announce leaked %q: %+v", sensitive, iosResp)
		}
	}

	// Long name gets truncated to <= 48 runes; IPv6 ULA & link-local accepted.
	longName := strings.Repeat("汉", 60)
	androidBody := fmt.Sprintf(`{"id":"fedcba9876543210fedcba9876543210","name":%q,"platform":"android","action":"announce"}`, longName)
	andRec := post("[fd00::42]:55555", androidBody)
	if andRec.Code != http.StatusOK {
		t.Fatalf("android announce status = %d body=%s", andRec.Code, andRec.Body.String())
	}

	nearby := svc.NearbyDevices()
	if len(nearby) != 2 {
		t.Fatalf("expected 2 nearby mobiles, got %+v", nearby)
	}
	if nearby[0].ID != "0123456789abcdef" || nearby[0].Name != "Evan'siPhone16" || nearby[0].Platform != "ios" ||
		nearby[0].Role != "mobile" || nearby[0].Verified || !slices.Equal(nearby[0].Addresses, []string{"192.168.1.50"}) {
		t.Fatalf("unexpected iOS nearby device: %+v", nearby[0])
	}
	if nearby[1].ID != "fedcba9876543210fedcba9876543210" || len([]rune(nearby[1].Name)) != 48 ||
		nearby[1].Platform != "android" || !slices.Equal(nearby[1].Addresses, []string{"fd00::42"}) {
		t.Fatalf("unexpected Android nearby device: %+v", nearby[1])
	}

	// Strictly isolated from s.access (PhoneDevices) and business auth remains intact.
	if devs := svc.PhoneDevices(); len(devs) != 0 {
		t.Fatalf("nearby announce leaked into PhoneDevices: %+v", devs)
	}
	pingReq := httptest.NewRequest(http.MethodGet, "/api/compute/ping", nil)
	pingReq.RemoteAddr = "192.168.1.50:54321"
	pingRec := httptest.NewRecorder()
	handler.ServeHTTP(pingRec, pingReq)
	if pingRec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated /api/compute/ping status = %d, want 401", pingRec.Code)
	}

	// Duplicate ID refreshes existing record without creating a second row.
	now = now.Add(5 * time.Second)
	refreshRec := post("192.168.1.51:54321", `{"id":"0123456789abcdef","name":"Evan iPhone Pro","platform":"ios"}`)
	if refreshRec.Code != http.StatusOK {
		t.Fatalf("refresh status = %d", refreshRec.Code)
	}
	nearby = svc.NearbyDevices()
	if len(nearby) != 2 || nearby[0].Name != "Evan iPhone Pro" || !slices.Equal(nearby[0].Addresses, []string{"192.168.1.51"}) {
		t.Fatalf("refresh failed: %+v", nearby)
	}

	// Advance clock by 6s (11s after Android's announce, 6s after iOS refresh): Android expires, iOS stays.
	now = now.Add(6 * time.Second)
	nearby = svc.NearbyDevices()
	if len(nearby) != 1 || nearby[0].ID != "0123456789abcdef" {
		t.Fatalf("TTL expiration failed: %+v", nearby)
	}

	// Explicit leave immediately removes iOS device.
	leaveRec := post("192.168.1.51:54321", `{"id":"0123456789abcdef","name":"Evan iPhone Pro","platform":"ios","action":"leave"}`)
	if leaveRec.Code != http.StatusOK {
		t.Fatalf("leave status = %d", leaveRec.Code)
	}
	if len(svc.NearbyDevices()) != 0 {
		t.Fatalf("expected empty list after leave, got %+v", svc.NearbyDevices())
	}

	// Invalid payloads rejected.
	badPayloads := []string{
		`{bad json`,
		`{"id":"short","name":"X","platform":"ios"}`,
		`{"id":"0123456789ABCDEF","name":"Upper","platform":"ios"}`,
		`{"id":"0123456789abcdeg","name":"NonHex","platform":"ios"}`,
		`{"id":"0123456789abcdef","name":"BadOS","platform":"windows"}`,
		`{"id":"0123456789abcdef","name":"BadAction","platform":"ios","action":"pair"}`,
	}
	for _, payload := range badPayloads {
		rec := post("10.0.0.5:1234", payload)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("payload %s status = %d, want 400", payload, rec.Code)
		}
	}

	// Oversized payload (> 1024 bytes) rejected with 413.
	oversized := bytes.Repeat([]byte("a"), nearbyAnnounceMaxBytes+10)
	overReq := httptest.NewRequest(http.MethodPost, "/api/discovery/announce", bytes.NewReader(oversized))
	overReq.RemoteAddr = "10.0.0.6:1234"
	overRec := httptest.NewRecorder()
	handler.ServeHTTP(overRec, overReq)
	if overRec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized status = %d, want 413", overRec.Code)
	}
}

func TestDiscoveryAnnounceCapacityAndRateLimit(t *testing.T) {
	now := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	svc := NewService(func(s *Service) {
		s.browseBonjour = func(ctx context.Context, _ func(bonjourBrowseEvent)) { <-ctx.Done() }
		s.now = func() time.Time { return now }
	})
	defer svc.Close()
	done := make(chan struct{})
	close(done)
	room := &pairing{ctx: t.Context(), cancel: func() {}, done: done, computePort: 19421}
	svc.room = room
	svc.SetDiscoveryActive(true)
	handler := svc.computeHandler(room, &testCompute{})

	// Cap at 32 unique mobile devices (spread across distinct LAN IPs to test capacity independently of IP rate limit).
	for i := range nearbyMobileMaxEntries {
		id := fmt.Sprintf("%016x", i+1)
		req := httptest.NewRequest(http.MethodPost, "/api/discovery/announce",
			strings.NewReader(fmt.Sprintf(`{"id":%q,"name":"Phone %d","platform":"ios"}`, id, i+1)))
		req.RemoteAddr = fmt.Sprintf("192.168.10.%d:50000", i+1)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("device %d status = %d", i+1, rec.Code)
		}
	}
	if got := len(svc.NearbyDevices()); got != nearbyMobileMaxEntries {
		t.Fatalf("got %d nearby mobiles, want %d", got, nearbyMobileMaxEntries)
	}
	// 33rd unique mobile rejected with 429.
	extraReq := httptest.NewRequest(http.MethodPost, "/api/discovery/announce",
		strings.NewReader(`{"id":"0000000000000099","name":"Extra","platform":"android"}`))
	extraReq.RemoteAddr = "192.168.10.200:50000"
	extraRec := httptest.NewRecorder()
	handler.ServeHTTP(extraRec, extraReq)
	if extraRec.Code != http.StatusTooManyRequests {
		t.Fatalf("33rd device status = %d, want 429", extraRec.Code)
	}

	// Per-IP rate limiting returns 429 after nearbyRateLimitPerIP requests in the window.
	svc.SetDiscoveryActive(false)
	svc.SetDiscoveryActive(true)
	for i := range nearbyRateLimitPerIP {
		req := httptest.NewRequest(http.MethodPost, "/api/discovery/announce",
			strings.NewReader(`{"id":"0123456789abcdef","name":"Burst","platform":"ios"}`))
		req.RemoteAddr = "172.16.0.9:12345"
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("request %d unexpectedly rejected: %d", i+1, rec.Code)
		}
	}
	rateReq := httptest.NewRequest(http.MethodPost, "/api/discovery/announce",
		strings.NewReader(`{"id":"0123456789abcdef","name":"Burst","platform":"ios"}`))
	rateReq.RemoteAddr = "172.16.0.9:12345"
	rateRec := httptest.NewRecorder()
	handler.ServeHTTP(rateRec, rateReq)
	if rateRec.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429 on rate limit exceeded, got %d", rateRec.Code)
	}
}

func TestNearbyDevicesBonjourMergeSelfExcludeAndSort(t *testing.T) {
	emitCh := make(chan func(bonjourBrowseEvent), 1)
	browsingStopped := make(chan struct{})
	svc := NewService(func(s *Service) {
		s.hostInfo = func() (string, []string) { return "My-Mac.local", []string{"192.168.1.10"} }
		s.browseBonjour = func(ctx context.Context, onEvent func(bonjourBrowseEvent)) {
			emitCh <- onEvent
			<-ctx.Done()
			close(browsingStopped)
		}
	})
	defer svc.Close()

	svc.state.DeviceID = testCode
	svc.state.HostName = "My-Mac.local"
	done := make(chan struct{})
	close(done)
	svc.room = &pairing{ctx: t.Context(), cancel: func() {}, done: done, computePort: 19421}
	selfRID := bonjourRID(testCode)

	watch := svc.Watch(t.Context())
	svc.SetDiscoveryActive(true)

	// Wait briefly for browse goroutine to register emit.
	var emit func(bonjourBrowseEvent)
	select {
	case emit = <-emitCh:
	case <-time.After(time.Second):
		t.Fatal("browseBonjour did not start")
	}

	// 1. Self excluded by RID.
	emit(bonjourBrowseEvent{
		Added:        true,
		InstanceName: "My-Mac",
		Domain:       "local.",
		IfaceIndex:   4,
		Port:         19421,
		TXT:          map[string]string{"v": "1", "os": "darwin", "role": "desktop", "rid": selfRID},
		Addresses:    []string{"192.168.1.10"},
	})
	// 2. Self excluded by host+port even without RID (legacy self).
	emit(bonjourBrowseEvent{
		Added:        true,
		InstanceName: "My-Mac",
		Domain:       "local.",
		IfaceIndex:   5,
		Port:         19421,
		TXT:          map[string]string{"v": "1"},
		Addresses:    []string{"192.168.1.10"},
	})
	// 3. Windows desktop discovered on two interfaces -> merged into one entry with IPv4 first.
	emit(bonjourBrowseEvent{
		Added:        true,
		InstanceName: "Workstation-Win",
		Domain:       "local.",
		IfaceIndex:   4,
		Port:         19421,
		TXT:          map[string]string{"v": "1", "os": "windows", "role": "desktop", "rid": "aaaa1111bbbb2222", "ch": "stable"},
		Addresses:    []string{"fe80::20", "192.168.1.30"},
	})
	emit(bonjourBrowseEvent{
		Added:        true,
		InstanceName: "Workstation-Win",
		Domain:       "local.",
		IfaceIndex:   6,
		Port:         19421,
		TXT:          map[string]string{"v": "1", "os": "windows", "role": "desktop", "rid": "aaaa1111bbbb2222", "ch": "stable"},
		Addresses:    []string{"192.168.1.30", "10.0.0.30", "fd00::30"},
	})
	// 4. Legacy Mac desktop (no os/role in TXT) -> defaults to macos desktop, sorted before Workstation-Win.
	emit(bonjourBrowseEvent{
		Added:        true,
		InstanceName: "Alpha-Mac",
		Domain:       "local.",
		IfaceIndex:   4,
		Port:         19425,
		TXT:          map[string]string{"v": "1", "host": "Alpha-Mac.local"},
		Addresses:    []string{"192.168.1.24"},
	})

	// Watch channel should have been notified.
	select {
	case <-watch:
	case <-time.After(time.Second):
		t.Fatal("expected Watch notification for nearby devices")
	}

	got := svc.NearbyDevices()
	if len(got) != 2 {
		t.Fatalf("expected 2 merged peers (self excluded), got %+v", got)
	}
	if got[0].Name != "Alpha-Mac" || got[0].Platform != "macos" || got[0].Role != "desktop" || got[0].Port != 19425 || got[0].Verified {
		t.Fatalf("unexpected first peer: %+v", got[0])
	}
	if got[1].Name != "Workstation-Win" || got[1].Platform != "windows" || got[1].RID != "aaaa1111bbbb2222" {
		t.Fatalf("unexpected second peer: %+v", got[1])
	}
	// IPv6 link-local (fe80::/10) is excluded by lanIP to avoid unusable scoped candidates.
	wantAddrs := []string{"10.0.0.30", "192.168.1.30", "fd00::30"}
	if !slices.Equal(got[1].Addresses, wantAddrs) {
		t.Fatalf("merged addresses = %v, want %v", got[1].Addresses, wantAddrs)
	}

	// Removing one interface keeps the remaining interface's addresses.
	emit(bonjourBrowseEvent{
		Added:        false,
		InstanceName: "Workstation-Win",
		Domain:       "local.",
		IfaceIndex:   6,
	})
	got = svc.NearbyDevices()
	if len(got) != 2 || !slices.Equal(got[1].Addresses, []string{"192.168.1.30"}) {
		t.Fatalf("after single-interface remove: %+v", got)
	}

	// Removing last interface removes the device completely.
	emit(bonjourBrowseEvent{
		Added:        false,
		InstanceName: "Workstation-Win",
		Domain:       "local.",
		IfaceIndex:   4,
	})
	got = svc.NearbyDevices()
	if len(got) != 1 || got[0].Name != "Alpha-Mac" {
		t.Fatalf("after full remove: %+v", got)
	}

	// Stopping discovery cancels browse context and clears all nearby entries immediately.
	svc.SetDiscoveryActive(false)
	select {
	case <-browsingStopped:
	case <-time.After(time.Second):
		t.Fatal("browse context was not canceled on SetDiscoveryActive(false)")
	}
	if len(svc.NearbyDevices()) != 0 {
		t.Fatalf("expected empty nearby list after stop, got %+v", svc.NearbyDevices())
	}
}

func makeSignedPairRequestBody(t *testing.T, deviceID, deviceName, platform string, pub ed25519.PublicKey, priv ed25519.PrivateKey, ts int64) string {
	t.Helper()
	payload := "mypeless-pair-req\n" + deviceID + "\n" + strconv.FormatInt(ts, 10)
	sig := ed25519.Sign(priv, []byte(payload))
	raw, err := json.Marshal(discoveryPairRequestBody{
		DeviceID:   deviceID,
		DeviceName: deviceName,
		PublicKey:  base64.StdEncoding.EncodeToString(pub),
		Platform:   platform,
		Timestamp:  ts,
		Signature:  base64.StdEncoding.EncodeToString(sig),
	})
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestDiscoveryPairRequestApprovalOneTimePickupAndSecurity(t *testing.T) {
	now := time.Date(2026, 12, 22, 18, 0, 0, 0, time.UTC)
	svc := NewService(func(s *Service) {
		s.now = func() time.Time { return now }
		s.hostInfo = func() (string, []string) { return "elo", []string{"192.168.50.50", "192.168.50.81"} }
	})
	defer svc.Close()

	// Even when DiscoveryActive() == false, pair-request must work when room is active!
	if svc.DiscoveryActive() {
		t.Fatal("expected discovery inactive by default")
	}

	handler := svc.DiscoveryHTTPHandler()
	post := func(path, remoteAddr, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		req.RemoteAddr = remoteAddr
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	deviceID := hex.EncodeToString(pub[:16])
	validBody := makeSignedPairRequestBody(t, deviceID, "MEIZU 21 Pro", "android", pub, priv, now.Unix())

	// 1. Unavailable when pairing room is not open -> 503.
	unavail := post("/api/discovery/pair-request", "192.168.50.99:50000", validBody)
	if unavail.Code != http.StatusServiceUnavailable {
		t.Fatalf("unavailable status = %d body=%s, want 503", unavail.Code, unavail.Body.String())
	}

	// Open pairing room.
	done := make(chan struct{})
	close(done)
	room := &pairing{ctx: t.Context(), cancel: func() {}, done: done, computePort: 19421}
	svc.mu.Lock()
	svc.room = room
	svc.state.DeviceID = testCode
	svc.state.HostName = "elo"
	svc.state.LocalIPs = []string{"192.168.50.50", "192.168.50.81"}
	svc.state.Invite = "https://mypeless.ybbapp.com/m#" + testCode
	svc.mu.Unlock()

	// 2. Non-LAN IP rejected with 403; Clash Fake-IP 198.18.0.1 rejected with 403.
	for _, badRemote := range []string{"8.8.8.8:443", "198.18.0.1:443", "bad-addr"} {
		rec := post("/api/discovery/pair-request", badRemote, validBody)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("non-LAN %s status = %d, want 403", badRemote, rec.Code)
		}
	}

	// 3. Invalid signature / tampered payload / expired timestamp rejected.
	_, otherPriv, _ := ed25519.GenerateKey(rand.Reader)
	badSigBody := makeSignedPairRequestBody(t, deviceID, "MEIZU 21 Pro", "android", pub, otherPriv, now.Unix())
	if rec := post("/api/discovery/pair-request", "192.168.50.99:50000", badSigBody); rec.Code != http.StatusForbidden {
		t.Fatalf("bad signature status = %d, want 403", rec.Code)
	}
	staleBody := makeSignedPairRequestBody(t, deviceID, "MEIZU 21 Pro", "android", pub, priv, now.Add(-121*time.Second).Unix())
	if rec := post("/api/discovery/pair-request", "192.168.50.99:50000", staleBody); rec.Code != http.StatusBadRequest {
		t.Fatalf("stale timestamp status = %d, want 400", rec.Code)
	}
	if rec := post("/api/discovery/pair-request", "192.168.50.99:50000", strings.Repeat("x", pairRequestMaxBytes+1)); rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized body status = %d, want 413", rec.Code)
	}

	// 4. Valid pair-request creates pending request and notifies Watch.
	watch := svc.Watch(t.Context())
	reqRec := post("/api/discovery/pair-request", "192.168.50.99:50000", validBody)
	if reqRec.Code != http.StatusOK {
		t.Fatalf("valid pair-request status = %d body=%s", reqRec.Code, reqRec.Body.String())
	}
	var reqResp struct {
		OK            bool   `json:"ok"`
		Status        string `json:"status"`
		RequestID     string `json:"requestId"`
		RequestSecret string `json:"requestSecret"`
		ExpiresInSec  int    `json:"expiresInSec"`
	}
	if err := json.Unmarshal(reqRec.Body.Bytes(), &reqResp); err != nil {
		t.Fatal(err)
	}
	if !reqResp.OK || reqResp.Status != "pending" || len(reqResp.RequestID) != 32 || len(reqResp.RequestSecret) != 32 || reqResp.ExpiresInSec != 60 {
		t.Fatalf("unexpected pair-request resp: %+v", reqResp)
	}
	select {
	case <-watch:
	case <-time.After(time.Second):
		t.Fatal("expected Watch notification for inbound pair-request")
	}

	pending := svc.PendingPairRequests()
	if len(pending) != 1 || pending[0].RequestID != reqResp.RequestID || pending[0].DeviceID != deviceID ||
		pending[0].DeviceName != "MEIZU 21 Pro" || pending[0].Platform != "android" || pending[0].IP != "192.168.50.99" {
		t.Fatalf("unexpected PendingPairRequests: %+v", pending)
	}

	// 5. Polling with wrong secret -> 403 denied; polling with right secret -> 200 pending.
	wrongSecret := post("/api/discovery/pair-status", "192.168.50.99:50000",
		fmt.Sprintf(`{"requestId":%q,"requestSecret":"00000000000000000000000000000000"}`, reqResp.RequestID))
	if wrongSecret.Code != http.StatusForbidden {
		t.Fatalf("wrong secret status = %d, want 403", wrongSecret.Code)
	}
	statusBody := fmt.Sprintf(`{"requestId":%q,"requestSecret":%q}`, reqResp.RequestID, reqResp.RequestSecret)
	pendingPoll := post("/api/discovery/pair-status", "192.168.50.99:50000", statusBody)
	if pendingPoll.Code != http.StatusOK || !strings.Contains(pendingPoll.Body.String(), `"pending"`) {
		t.Fatalf("pending poll = %d %s", pendingPoll.Code, pendingPoll.Body.String())
	}

	// 6. Approve on desktop -> device atomically saved as Approved in s.access + one-time pickup returns invite.
	if err := svc.ApprovePairRequest(reqResp.RequestID); err != nil {
		t.Fatalf("ApprovePairRequest failed: %v", err)
	}
	if len(svc.PendingPairRequests()) != 0 {
		t.Fatalf("expected no pending requests after approve, got %+v", svc.PendingPairRequests())
	}
	devs := svc.PhoneDevices()
	if len(devs) != 1 || devs[0].DeviceID != deviceID || devs[0].Status != Approved || devs[0].PublicKey != base64.StdEncoding.EncodeToString(pub) {
		t.Fatalf("device was not atomically approved in access store: %+v", devs)
	}

	pickup := post("/api/discovery/pair-status", "192.168.50.99:50000", statusBody)
	if pickup.Code != http.StatusOK {
		t.Fatalf("approved pickup status = %d body=%s", pickup.Code, pickup.Body.String())
	}
	var pickupResp struct {
		OK       bool     `json:"ok"`
		Status   string   `json:"status"`
		Invite   string   `json:"invite"`
		LANIPs   []string `json:"lanIPs"`
		Port     int      `json:"port"`
		HostName string   `json:"hostName"`
		OS       string   `json:"os"`
	}
	if err := json.Unmarshal(pickup.Body.Bytes(), &pickupResp); err != nil {
		t.Fatal(err)
	}
	if !pickupResp.OK || pickupResp.Status != "approved" ||
		pickupResp.Invite != "https://mypeless.ybbapp.com/m#"+testCode ||
		!slices.Equal(pickupResp.LANIPs, []string{"192.168.50.50", "192.168.50.81"}) ||
		pickupResp.Port != 19421 || pickupResp.HostName != "elo" || pickupResp.OS != runtime.GOOS {
		t.Fatalf("unexpected approved pickup response: %+v", pickupResp)
	}

	// Second pickup must fail with 404 expired (one-time claim!).
	replay := post("/api/discovery/pair-status", "192.168.50.99:50000", statusBody)
	if replay.Code != http.StatusNotFound || !strings.Contains(replay.Body.String(), `"expired"`) {
		t.Fatalf("replay status = %d %s, want 404 expired", replay.Code, replay.Body.String())
	}

	// 7. Blocked device gets 403 {"ok":false,"status":"blocked"}.
	if err := svc.RemoveDevice(deviceID); err != nil {
		t.Fatal(err)
	}
	blockedRec := post("/api/discovery/pair-request", "192.168.50.99:50000", validBody)
	if blockedRec.Code != http.StatusForbidden || !strings.Contains(blockedRec.Body.String(), `"blocked"`) {
		t.Fatalf("blocked device status = %d %s, want 403 blocked", blockedRec.Code, blockedRec.Body.String())
	}
}

func TestDiscoveryPairRequestRejectExpiryAndQueueLimit(t *testing.T) {
	now := time.Date(2026, 12, 22, 18, 10, 0, 0, time.UTC)
	svc := NewService(func(s *Service) {
		s.now = func() time.Time { return now }
	})
	defer svc.Close()

	done := make(chan struct{})
	close(done)
	room := &pairing{ctx: t.Context(), cancel: func() {}, done: done, computePort: 19421}
	svc.mu.Lock()
	svc.room = room
	svc.state.DeviceID = testCode
	svc.state.Invite = "https://mypeless.ybbapp.com/m#" + testCode
	svc.mu.Unlock()

	handler := svc.DiscoveryHTTPHandler()
	post := func(path, remoteAddr, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		req.RemoteAddr = remoteAddr
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}

	// Reject flow.
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	devID := hex.EncodeToString(pub[:16])
	rec := post("/api/discovery/pair-request", "192.168.50.70:40000",
		makeSignedPairRequestBody(t, devID, "iPhone 16", "ios", pub, priv, now.Unix()))
	var resp struct {
		RequestID     string `json:"requestId"`
		RequestSecret string `json:"requestSecret"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if err := svc.RejectPairRequest(resp.RequestID); err != nil {
		t.Fatalf("RejectPairRequest failed: %v", err)
	}
	statusBody := fmt.Sprintf(`{"requestId":%q,"requestSecret":%q}`, resp.RequestID, resp.RequestSecret)
	poll := post("/api/discovery/pair-status", "192.168.50.70:40000", statusBody)
	if poll.Code != http.StatusOK || !strings.Contains(poll.Body.String(), `"rejected"`) {
		t.Fatalf("rejected poll = %d %s", poll.Code, poll.Body.String())
	}
	// After observing rejected, record is deleted.
	if poll2 := post("/api/discovery/pair-status", "192.168.50.70:40000", statusBody); poll2.Code != http.StatusNotFound {
		t.Fatalf("second poll after rejected = %d, want 404", poll2.Code)
	}

	// Expiry flow (60s TTL).
	recExp := post("/api/discovery/pair-request", "192.168.50.71:40000",
		makeSignedPairRequestBody(t, devID, "iPhone 16", "ios", pub, priv, now.Unix()))
	if err := json.Unmarshal(recExp.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	now = now.Add(61 * time.Second)
	if len(svc.PendingPairRequests()) != 0 {
		t.Fatal("expected pair request to expire after 60s")
	}
	if err := svc.ApprovePairRequest(resp.RequestID); err == nil {
		t.Fatal("expected approving expired request to fail")
	}
	expPoll := post("/api/discovery/pair-status", "192.168.50.71:40000",
		fmt.Sprintf(`{"requestId":%q,"requestSecret":%q}`, resp.RequestID, resp.RequestSecret))
	if expPoll.Code != http.StatusNotFound {
		t.Fatalf("expired poll = %d, want 404", expPoll.Code)
	}

	// Queue limit: max 16 pending entries; 17th returns 429.
	for i := range pairRequestMaxEntries {
		p, k, _ := ed25519.GenerateKey(rand.Reader)
		id := hex.EncodeToString(p[:16])
		r := post("/api/discovery/pair-request", fmt.Sprintf("10.0.1.%d:50000", i+1),
			makeSignedPairRequestBody(t, id, fmt.Sprintf("Phone %d", i+1), "android", p, k, now.Unix()))
		if r.Code != http.StatusOK {
			t.Fatalf("queue item %d status = %d", i+1, r.Code)
		}
	}
	pExtra, kExtra, _ := ed25519.GenerateKey(rand.Reader)
	extra := post("/api/discovery/pair-request", "10.0.1.99:50000",
		makeSignedPairRequestBody(t, hex.EncodeToString(pExtra[:16]), "Extra", "android", pExtra, kExtra, now.Unix()))
	if extra.Code != http.StatusTooManyRequests {
		t.Fatalf("17th pending request status = %d, want 429", extra.Code)
	}
}
