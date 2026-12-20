package phonemic

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"runtime"
	"slices"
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
	var emit func(bonjourBrowseEvent)
	browsingStopped := make(chan struct{})
	svc := NewService(func(s *Service) {
		s.hostInfo = func() (string, []string) { return "My-Mac.local", []string{"192.168.1.10"} }
		s.browseBonjour = func(ctx context.Context, onEvent func(bonjourBrowseEvent)) {
			emit = onEvent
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
	deadline := time.Now().Add(time.Second)
	for emit == nil && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if emit == nil {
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
	wantAddrs := []string{"10.0.0.30", "192.168.1.30", "fd00::30", "fe80::20"}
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
	if len(got) != 2 || !slices.Equal(got[1].Addresses, []string{"192.168.1.30", "fe80::20"}) {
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
