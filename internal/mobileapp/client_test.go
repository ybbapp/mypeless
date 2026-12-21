package mobileapp

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/coder/websocket"
)

const code = "0123456789abcdef0123456789abcdef"

func TestPairing(t *testing.T) {
	for raw, origin := range map[string]string{
		code:                                   "https://mypeless.ybbapp.com",
		"mypeless.ybbapp.com/m#" + code:        "https://mypeless.ybbapp.com",
		"mypeless-beta.ybbapp.com/m#" + code:   "https://mypeless-beta.ybbapp.com",
		"https://mypeless-beta.ybbapp.com/m#" + code: "https://mypeless-beta.ybbapp.com",
		"mypeless-remote://pair#" + code:       "https://mypeless.ybbapp.com",
		"mypeless-remote-beta://pair#" + code:  "https://mypeless.ybbapp.com",
		"http://192.168.1.1:8080/m#" + code:    "http://192.168.1.1:8080",
	} {
		room, err := parsePairing(raw)
		if err != nil || room.origin != origin || room.code != code || room.endpoint() != "ws"+origin[4:]+"/api/room/3eb1bd439947eb762998e566ccc2e099/ws?role=sender" {
			t.Fatal(raw, room, err, room.endpoint())
		}
	}
	for _, bad := range []string{"1234", "file:///m#" + code, "https://user@server/m#" + code, strings.Repeat("z", 32)} {
		if _, err := parsePairing(bad); err == nil {
			t.Fatal(bad)
		}
	}
}

func TestPairingBetaDefaultBaseURL(t *testing.T) {
	prev := defaultBaseURL
	t.Cleanup(func() { defaultBaseURL = prev })
	defaultBaseURL = "https://mypeless-beta.ybbapp.com"

	for raw, origin := range map[string]string{
		code:                                   "https://mypeless-beta.ybbapp.com",
		"mypeless-remote://pair#" + code:       "https://mypeless-beta.ybbapp.com",
		"mypeless-remote-beta://pair#" + code:  "https://mypeless-beta.ybbapp.com",
		"https://mypeless.ybbapp.com/m#" + code: "https://mypeless.ybbapp.com",
		"https://custom.example.com/m#" + code:  "https://custom.example.com",
	} {
		room, err := parsePairing(raw)
		if err != nil || room.origin != origin || room.code != code {
			t.Fatalf("raw=%q got=(%v, %v) wantOrigin=%q", raw, room, err, origin)
		}
	}
}

func TestParseRemoteActionURL(t *testing.T) {
	for raw, want := range map[string]string{
		"mypeless-remote://dictate":                "dictate",
		"mypeless-remote://confirm-dictation":      "confirm-dictation",
		"mypeless-remote-beta://dictate":           "dictate",
		"mypeless-remote-beta://confirm-dictation": "confirm-dictation",
		"mypeless-remote://pair#" + code:           "",
		"mypeless-remote-beta://pair#" + code:      "",
		"https://mypeless-beta.ybbapp.com/m#" + code: "",
	} {
		if got := parseRemoteActionURL(raw); got != want {
			t.Fatalf("parseRemoteActionURL(%q) = %q, want %q", raw, got, want)
		}
	}
}

func TestSignedOffer(t *testing.T) {
	public, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	offer := signedOffer(key, "challenge", "sdp\r\n", "Mypeless test")
	signature, err := base64.StdEncoding.DecodeString(offer.Signature)
	payload := "mypeless-lan-v1\nchallenge\n" + offer.DeviceID + "\n" + offer.DeviceName + "\nsdp\r\n"
	if err != nil || offer.PublicKey != base64.StdEncoding.EncodeToString(public) || !ed25519.Verify(public, []byte(payload), signature) || ed25519.Verify(public, []byte(payload+"!"), signature) {
		t.Fatal("invalid signature")
	}
}

func TestSanitizeDeviceName(t *testing.T) {
	if got := sanitizeDeviceName("  Foo\r\n\x00  Bar\t Baz "); got != "Foo Bar Baz" {
		t.Fatalf("cleaned name %q", got)
	}
	got := sanitizeDeviceName(strings.Repeat("界", 100))
	if len(got) > 256 || !utf8.ValidString(got) {
		t.Fatalf("invalid truncated name: bytes=%d", len(got))
	}
}

func TestDeviceNameDisambiguation(t *testing.T) {
	got := formatDeviceNames([]string{"iPhone 17", "iPhone 17"}, []string{"001122a3f2", "998877b3f2"})
	if got[0] != "iPhone 17 · a3f2" || got[1] != "iPhone 17 · b3f2" {
		t.Fatal(got)
	}
	got = formatDeviceNames([]string{"Phone", "Phone"}, []string{"aa11a3f2", "bb22a3f2"})
	if got[0] != "Phone · 11a3f2" || got[1] != "Phone · 22a3f2" {
		t.Fatal(got)
	}
}

func TestAndroidBrandModel(t *testing.T) {
	for _, sample := range []struct{ brand, model, want string }{
		{"Google", "google Pixel 9", "google Pixel 9"},
		{"Samsung", "SM-S938B", "Samsung SM-S938B"},
		{"", "Pixel", "Pixel"},
		{"", "", "Android"},
	} {
		if got := androidBrandModel(sample.brand, sample.model); got != sample.want {
			t.Fatalf("%q + %q = %q", sample.brand, sample.model, got)
		}
	}
}

func TestWireCommands(t *testing.T) {
	for _, sample := range []struct {
		msg  command
		want string
	}{
		{command{Type: "m", DX: 3}, `{"t":"m","dx":3,"dy":0}`},
		{command{Type: "s", DY: -4}, `{"t":"s","dx":0,"dy":-4}`},
		{command{Type: "mouse-click", Button: "right", Count: 1}, `{"type":"mouse-click","button":"right","count":1}`},
		{command{Type: "mouse-down", Button: "left"}, `{"type":"mouse-down","button":"left"}`},
		{command{Type: "mouse-up", Button: "left"}, `{"type":"mouse-up","button":"left"}`},
		{command{Type: "key", Key: "z", Modifiers: []string{"cmd"}}, `{"type":"key","key":"z","modifiers":["cmd"]}`},
		{command{Type: "text", Text: "你好"}, `{"type":"text","text":"你好"}`},
		{command{Type: "media", Action: "mute"}, `{"type":"media","action":"mute"}`},
		{command{Type: "dictation", Action: "quick-commit"}, `{"type":"dictation","action":"quick-commit"}`},
		{command{Type: "activate-app", PID: 7, BundleID: "org.app"}, `{"type":"activate-app","pid":7,"bundleId":"org.app"}`},
		{command{Type: "switch-host", HostID: "B", Reason: "sensor"}, `{"type":"switch-host","hostId":"B","reason":"sensor"}`},
		{command{Type: "app-switch", ID: 1, Seq: 1, Action: "begin"}, `{"type":"app-switch","action":"begin","id":1,"seq":1}`},
		{command{Type: "app-switch", ID: 1, Seq: 2, Action: "step", Delta: -2}, `{"type":"app-switch","action":"step","id":1,"seq":2,"delta":-2}`},
		{command{Type: "app-switch", ID: 1, Seq: 3, Action: "keepalive"}, `{"type":"app-switch","action":"keepalive","id":1,"seq":3}`},
		{command{Type: "app-switch", ID: 1, Seq: 4, Action: "commit"}, `{"type":"app-switch","action":"commit","id":1,"seq":4}`},
		{command{Type: "app-switch", ID: 1, Seq: 4, Action: "cancel"}, `{"type":"app-switch","action":"cancel","id":1,"seq":4}`},
	} {
		channel, data := sample.msg.encode()
		if string(data) != sample.want || (channel == "input") != (len(sample.msg.Type) == 1) {
			t.Fatal(channel, string(data))
		}
	}
}

func TestHostEvents(t *testing.T) {
	record := new(recorder)
	remote := newApp(record, record.send)
	for _, raw := range []string{`{"type":"host-info","hostName":"Mac","connectedIP":"192.168.1.1","localIPs":["192.168.1.1"],"screenWidth":1280,"screenHeight":720}`, `{"type":"cluster-state","enabled":true,"activeHostId":"A","hosts":[{"id":"A"},{"id":"B","name":"PC","os":"windows","online":true,"width":2560,"height":1440,"azimuthDeg":45}]}`, `{"type":"cluster-switch","fromHostId":"A","toHostId":"B","edge":"right","reason":"sensor"}`} {
		var message event
		if err := json.Unmarshal([]byte(raw), &message); err != nil {
			t.Fatal(err)
		}
		remote.receive(message)
	}
	if remote.info.HostName != "Mac" || len(remote.info.LocalIPs) != 1 || remote.cluster.ActiveHostID != "B" || *remote.cluster.Hosts[1].AzimuthDeg != 45 || remote.pad.screen.x != 2560 || remote.edge != "right" {
		t.Fatal(remote)
	}
}

func TestAppSwitchAndFileResultEventDecoding(t *testing.T) {
	var rs event
	if err := json.Unmarshal([]byte(`{"type":"remote-state","enabled":true,"accessibility":true,"appSwitcher":true}`), &rs); err != nil {
		t.Fatal(err)
	}
	if !rs.Enabled || !rs.Accessibility || !rs.AppSwitcher {
		t.Fatalf("unexpected remote-state: %+v", rs)
	}

	var sw event
	if err := json.Unmarshal([]byte(`{"type":"app-switch-state","id":42,"state":"ended","reason":"timeout"}`), &sw); err != nil {
		t.Fatal(err)
	}
	if sw.Type != "app-switch-state" || sw.SwitchID != 42 || sw.SwitchState != "ended" || sw.Reason != "timeout" || sw.ID != "" {
		t.Fatalf("unexpected app-switch-state: %+v", sw)
	}

	// File result with string id must continue decoding cleanly.
	var fr event
	if err := json.Unmarshal([]byte(`{"type":"file-result","id":"transfer-abc","ok":true}`), &fr); err != nil {
		t.Fatal(err)
	}
	if fr.Type != "file-result" || fr.ID != "transfer-abc" || !fr.OK {
		t.Fatalf("unexpected file-result: %+v", fr)
	}
}

type transport func(*http.Request) (*http.Response, error)

func (roundTrip transport) RoundTrip(request *http.Request) (*http.Response, error) {
	return roundTrip(request)
}

func TestHealthCheck(t *testing.T) {
	client := &http.Client{Transport: transport(func(request *http.Request) (*http.Response, error) {
		if request.URL.String() != "https://example.org/api/health" {
			t.Fatal(request.URL)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"minMobileVersion":"0.2.2","latestMobileVersion":"0.3.008","minHostProtocol":3,"minAppVersion":"1.10.0"}`))}, nil
	})}
	versions := checkVersions(t.Context(), client, "https://example.org")
	if len(versions.banners(event{ProtocolVersion: "2"})) != 2 || len(versions.banners(event{AppVersion: "v1.9.9"})) != 2 || len(versions.banners(event{ProtocolVersion: "3", AppVersion: "1.10.0"})) != 1 {
		t.Fatal(versions)
	}
}

func TestOptionalVersions(t *testing.T) {
	if older("1.10.0", "1.9.0") || older("", "1") || older("garbage", "1") || !older("v1.2.0-beta", "1.2") {
		t.Fatal("version ordering")
	}
	if len((requirements{}).banners(event{})) != 0 {
		t.Fatal("legacy endpoint")
	}
}

func TestRememberHostMetaStoresIPList(t *testing.T) {
	remote := newApp(nil, nil)
	remote.room = pairing{origin: "https://mypeless.ybbapp.com", code: code}
	remote.receive(event{
		Type:        "host-info",
		HostName:    "elo.local",
		HostOS:      "darwin",
		ConnectedIP: "192.168.50.10",
		LocalIPs:    []string{"10.0.0.5", "8.8.8.8", "192.168.50.10", "fe80::1"},
		ComputePort: 19421,
	})
	meta := remote.hostsMeta[remote.currentRoomLink()]
	want := []string{"192.168.50.10", "10.0.0.5", "fe80::1"}
	if !slices.Equal(meta.LocalIPs, want) || meta.ComputePort != 19421 {
		t.Fatalf("unexpected cached LAN IP list: %+v", meta)
	}
}

func TestDialDirectLANFirstAndFallbackToCloud(t *testing.T) {
	room := pairing{origin: "https://example.org", code: code}
	okWS := func(t *testing.T) *httptest.Server {
		t.Helper()
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{protocol}})
			if err != nil {
				return
			}
			<-r.Context().Done()
			_ = ws.CloseNow()
		}))
	}

	t.Run("direct LAN succeeds without dialing cloud", func(t *testing.T) {
		srv := okWS(t)
		defer srv.Close()
		var cloudCalls atomic.Int32
		ws, isDirect, err := dialSignalingSocket(t.Context(), room, directTarget{
			IPs:  []string{"192.168.50.10", "10.0.0.2"},
			Port: 19421,
		}, 150*time.Millisecond, func(ctx context.Context, target string, opts *websocket.DialOptions) (*websocket.Conn, error) {
			if strings.Contains(target, "/api/room/") {
				cloudCalls.Add(1)
				return nil, errors.New("cloud should not be dialed when LAN wins quickly")
			}
			if strings.HasPrefix(target, "ws://192.168.50.10:19421/api/lan/ws") {
				if opts.HTTPHeader.Get("Authorization") != "Bearer "+computeToken(code) {
					t.Errorf("missing bearer header: %v", opts.HTTPHeader)
				}
				return defaultWSDial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http"), &websocket.DialOptions{Subprotocols: []string{protocol}})
			}
			return nil, errors.New("connection refused")
		})
		if err != nil || !isDirect || ws == nil {
			t.Fatalf("expected direct LAN win, got ws=%v direct=%v err=%v", ws, isDirect, err)
		}
		_ = ws.CloseNow()
		if cloudCalls.Load() != 0 {
			t.Fatalf("cloud dialed %d times despite fast LAN success", cloudCalls.Load())
		}
	})

	t.Run("all cached LAN IPs fail fast -> immediate cloud fallback", func(t *testing.T) {
		srv := okWS(t)
		defer srv.Close()
		start := time.Now()
		ws, isDirect, err := dialSignalingSocket(t.Context(), room, directTarget{
			IPs:  []string{"192.168.50.99", "10.0.0.99"},
			Port: 19421,
		}, 500*time.Millisecond, func(ctx context.Context, target string, opts *websocket.DialOptions) (*websocket.Conn, error) {
			if strings.Contains(target, "/api/lan/ws") {
				return nil, errors.New("connection refused")
			}
			return defaultWSDial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http"), &websocket.DialOptions{Subprotocols: []string{protocol}})
		})
		if err != nil || isDirect || ws == nil {
			t.Fatalf("expected cloud fallback, got ws=%v direct=%v err=%v", ws, isDirect, err)
		}
		_ = ws.CloseNow()
		if time.Since(start) >= 350*time.Millisecond {
			t.Fatalf("cloud fallback waited for stagger timer instead of firing immediately: %v", time.Since(start))
		}
	})

	t.Run("blackholed LAN IP triggers cloud after stagger", func(t *testing.T) {
		srv := okWS(t)
		defer srv.Close()
		ws, isDirect, err := dialSignalingSocket(t.Context(), room, directTarget{
			IPs:  []string{"192.168.50.88"},
			Port: 19421,
		}, 40*time.Millisecond, func(ctx context.Context, target string, opts *websocket.DialOptions) (*websocket.Conn, error) {
			if strings.Contains(target, "/api/lan/ws") {
				<-ctx.Done()
				return nil, ctx.Err()
			}
			return defaultWSDial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http"), &websocket.DialOptions{Subprotocols: []string{protocol}})
		})
		if err != nil || isDirect || ws == nil {
			t.Fatalf("expected staggered cloud fallback, got ws=%v direct=%v err=%v", ws, isDirect, err)
		}
		_ = ws.CloseNow()
	})
}
