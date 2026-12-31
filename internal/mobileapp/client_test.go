package mobileapp

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/coder/websocket"
	"github.com/pion/webrtc/v4"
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
		{command{Type: "modifiers"}, `{"type":"modifiers","modifiers":[]}`},
		{command{Type: "modifiers", Modifiers: []string{}}, `{"type":"modifiers","modifiers":[]}`},
		{command{Type: "modifiers", Modifiers: []string{}, Mode: "once", Lease: true}, `{"type":"modifiers","modifiers":[]}`},
		{command{Type: "modifiers", Modifiers: []string{"cmd", "shift"}}, `{"type":"modifiers","modifiers":["cmd","shift"]}`},
		{command{Type: "modifiers", Modifiers: []string{"cmd"}, Mode: "once", Lease: true}, `{"type":"modifiers","modifiers":["cmd"],"mode":"once","lease":true}`},
		{command{Type: "modifiers", Modifiers: []string{"cmd", "shift"}, Mode: "locked", Lease: true}, `{"type":"modifiers","modifiers":["cmd","shift"],"mode":"locked","lease":true}`},
		{command{Type: "modifiers-keepalive"}, `{"type":"modifiers-keepalive"}`},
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
		{command{Type: "touchbar-action", Kind: "ai", Action: "polish_selection"}, `{"type":"touchbar-action","action":"polish_selection","kind":"ai"}`},
		{command{Type: "input-mirror-request"}, `{"type":"input-mirror-request"}`},
		{command{Type: "input-mirror-edit", Text: "", SelStart: 0, SelEnd: 0, BaseRev: 3}, `{"type":"input-mirror-edit","text":"","selStart":0,"selEnd":0,"baseRev":3}`},
		{command{Type: "input-mirror-edit", Text: "hello", SelStart: 1, SelEnd: 4, BaseRev: 5}, `{"type":"input-mirror-edit","text":"hello","selStart":1,"selEnd":4,"baseRev":5}`},
		{command{Type: "clipboard-push", Text: "abc", OriginName: "iPhone", OriginPlatform: "ios", Manual: true}, `{"type":"clipboard-push","text":"abc","originName":"iPhone","originPlatform":"ios","manual":true}`},
		{command{Type: "clipboard-pull"}, `{"type":"clipboard-pull"}`},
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
	if !rs.Enabled || !rs.Accessibility || !rs.AppSwitcher || rs.ThreeFingerDrag != nil || rs.DoubleTapDrag != nil {
		t.Fatalf("unexpected remote-state: %+v", rs)
	}

	var rsDrag event
	if err := json.Unmarshal([]byte(`{"type":"remote-state","enabled":true,"accessibility":true,"threeFingerDrag":false,"doubleTapDrag":true}`), &rsDrag); err != nil {
		t.Fatal(err)
	}
	if rsDrag.ThreeFingerDrag == nil || *rsDrag.ThreeFingerDrag || rsDrag.DoubleTapDrag == nil || !*rsDrag.DoubleTapDrag {
		t.Fatalf("unexpected remote-state drag options: %+v", rsDrag)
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

	var ms event
	if err := json.Unmarshal([]byte(`{"type":"modifiers-state","modifiers":["cmd","opt"]}`), &ms); err != nil {
		t.Fatal(err)
	}
	if ms.Type != "modifiers-state" || !slices.Equal(ms.Modifiers, []string{"cmd", "opt"}) {
		t.Fatalf("unexpected modifiers-state: %+v", ms)
	}

	var msEmpty event
	if err := json.Unmarshal([]byte(`{"type":"modifiers-state","modifiers":[]}`), &msEmpty); err != nil {
		t.Fatal(err)
	}
	if msEmpty.Type != "modifiers-state" || len(msEmpty.Modifiers) != 0 {
		t.Fatalf("unexpected empty modifiers-state: %+v", msEmpty)
	}

	var vs event
	if err := json.Unmarshal([]byte(`{"type":"volume-state","level":0.62,"muted":false}`), &vs); err != nil {
		t.Fatal(err)
	}
	if vs.Type != "volume-state" || vs.VolumeLevel == nil || *vs.VolumeLevel != 0.62 || vs.Muted {
		t.Fatalf("unexpected volume-state: %+v", vs)
	}

	var vsZero event
	if err := json.Unmarshal([]byte(`{"type":"volume-state","level":0,"muted":true}`), &vsZero); err != nil {
		t.Fatal(err)
	}
	if vsZero.Type != "volume-state" || vsZero.VolumeLevel == nil || *vsZero.VolumeLevel != 0 || !vsZero.Muted {
		t.Fatalf("unexpected zero muted volume-state: %+v", vsZero)
	}

	var vsNoLevel event
	if err := json.Unmarshal([]byte(`{"type":"volume-state","muted":true}`), &vsNoLevel); err != nil {
		t.Fatal(err)
	}
	if vsNoLevel.Type != "volume-state" || vsNoLevel.VolumeLevel != nil || !vsNoLevel.Muted {
		t.Fatalf("unexpected volume-state without level: %+v", vsNoLevel)
	}

	var tb event
	if err := json.Unmarshal([]byte(`{"type":"touchbar-state","enabled":true,"appName":"Safari","bundleId":"com.apple.Safari","profileId":"browser","profileName":"浏览器","appItems":[{"id":"new-tab","label":"新标签","kind":"key","key":"t","modifiers":["cmd"]}],"mypelessItems":[{"id":"polish","label":"AI 润色","kind":"ai","action":"polish_selection"}]}`), &tb); err != nil {
		t.Fatal(err)
	}
	if tb.Type != "touchbar-state" || tb.TouchBar == nil || !tb.TouchBar.Enabled || tb.TouchBar.AppName != "Safari" || len(tb.TouchBar.AppItems) != 1 || len(tb.TouchBar.MypelessItems) != 1 {
		t.Fatalf("unexpected touchbar-state: %+v", tb)
	}

	var mir event
	if err := json.Unmarshal([]byte(`{"type":"input-mirror-state","active":true,"editable":true,"secure":false,"text":"hello","selStart":1,"selEnd":4,"appName":"Notes","bundleId":"com.apple.Notes","truncated":false,"revision":9}`), &mir); err != nil {
		t.Fatal(err)
	}
	if mir.Type != "input-mirror-state" || mir.InputMirror == nil || !mir.InputMirror.Active || mir.InputMirror.Text != "hello" || mir.InputMirror.SelStart != 1 || mir.InputMirror.SelEnd != 4 || mir.InputMirror.Revision != 9 {
		t.Fatalf("unexpected input-mirror-state: %+v", mir)
	}

	var cs event
	if err := json.Unmarshal([]byte(`{"type":"clipboard-sync","mode":"smart","autoWrite":false,"id":"c1","sha256":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","text":"hello clip","preview":"hello clip","originDeviceId":"mac1","originName":"MacBook","originPlatform":"macos","createdAtMs":1700000000,"byteLen":10}`), &cs); err != nil {
		t.Fatal(err)
	}
	if cs.Type != "clipboard-sync" || cs.ClipboardSync == nil || cs.ClipboardSync.Mode != "smart" || cs.ClipboardSync.AutoWrite || cs.ClipboardSync.Text != "hello clip" || cs.ClipboardSync.OriginName != "MacBook" {
		t.Fatalf("unexpected clipboard-sync: %+v", cs)
	}

	var ch event
	if err := json.Unmarshal([]byte(`{"type":"clipboard-history","mode":"auto","items":[{"id":"c1","sha256":"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb","text":"item1","preview":"item1","originName":"Mac","byteLen":5}]}`), &ch); err != nil {
		t.Fatal(err)
	}
	if ch.Type != "clipboard-history" || ch.ClipboardHistory == nil || ch.ClipboardHistory.Mode != "auto" || len(ch.ClipboardHistory.Items) != 1 || ch.ClipboardHistory.Items[0].Text != "item1" || len(ch.Items) != 0 {
		t.Fatalf("unexpected clipboard-history: %+v", ch)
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
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"minMobileVersion":"0.2.2","latestMobileVersion":"0.3.216","minHostProtocol":3,"minAppVersion":"1.10.0"}`))}, nil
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
		LocalIPs:    []string{"10.0.0.5", "8.8.8.8", "198.18.0.1", "169.254.60.8", "192.168.50.10", "fe80::1", "fd00::1"},
		ComputePort: 19421,
	})
	meta := remote.hostsMeta[remote.currentRoomLink()]
	want := []string{"192.168.50.10", "10.0.0.5", "fd00::1"}
	if !slices.Equal(meta.LocalIPs, want) || meta.ComputePort != 19421 {
		t.Fatalf("unexpected cached LAN IP list: %+v", meta)
	}
}

func TestParsePairingLANHintsAndVirtualIPFiltering(t *testing.T) {
	cases := []struct {
		name     string
		raw      string
		origin   string
		wantIPs  []string
		wantPort int
	}{
		{
			name:     "id with lan list and port",
			raw:      "https://mypeless.ybbapp.com/m#id=" + code + "&lan=192.168.50.50,192.168.50.81&p=19421",
			origin:   "https://mypeless.ybbapp.com",
			wantIPs:  []string{"192.168.50.50", "192.168.50.81"},
			wantPort: 19421,
		},
		{
			name:     "bare code with lan and port",
			raw:      "https://mypeless.ybbapp.com/m#" + code + "&lan=192.168.50.50&p=20421",
			origin:   "https://mypeless.ybbapp.com",
			wantIPs:  []string{"192.168.50.50"},
			wantPort: 20421,
		},
		{
			name:     "custom scheme with id lan and port",
			raw:      "mypeless-remote://pair#id=" + strings.ToUpper(code) + "&lan=10.0.0.8&p=19421",
			origin:   "https://mypeless.ybbapp.com",
			wantIPs:  []string{"10.0.0.8"},
			wantPort: 19421,
		},
		{
			name:     "legacy id only",
			raw:      "https://mypeless.ybbapp.com/m#id=" + code,
			origin:   "https://mypeless.ybbapp.com",
			wantIPs:  nil,
			wantPort: 0,
		},
		{
			name:     "filters virtual/public/APIPA/loopback/CGNAT and caps at 4 deduped IPs, ignores invalid port",
			raw:      "https://mypeless.ybbapp.com/m#id=" + code + "&lan=198.18.0.1,198.19.255.1,169.254.1.2,8.8.8.8,127.0.0.1,100.64.0.1,fe80::1,192.168.50.50,10.0.0.1,192.168.50.50,172.16.0.2,192.168.1.3,10.0.0.9&p=99999",
			origin:   "https://mypeless.ybbapp.com",
			wantIPs:  []string{"192.168.50.50", "10.0.0.1", "172.16.0.2", "192.168.1.3"},
			wantPort: 0,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			room, err := parsePairing(tc.raw)
			if err != nil {
				t.Fatalf("parsePairing(%q) failed: %v", tc.raw, err)
			}
			if room.origin != tc.origin || room.code != code {
				t.Fatalf("got origin=%q code=%q, want origin=%q code=%q", room.origin, room.code, tc.origin, code)
			}
			if !slices.Equal(room.lanIPs, tc.wantIPs) || room.lanPort != tc.wantPort {
				t.Fatalf("got lanIPs=%v lanPort=%d, want lanIPs=%v lanPort=%d", room.lanIPs, room.lanPort, tc.wantIPs, tc.wantPort)
			}
			if wantLink := tc.origin + "/m#" + code; room.canonicalLink() != wantLink {
				t.Fatalf("canonicalLink() = %q, want %q", room.canonicalLink(), wantLink)
			}
		})
	}
	for _, bad := range []string{
		"https://mypeless.ybbapp.com/m#" + code + "extra",
		"https://mypeless.ybbapp.com/m#" + code + "extra&lan=192.168.50.50&p=19421",
		"https://mypeless.ybbapp.com/m#id=" + code + "extra&lan=192.168.50.50&p=19421",
		"https://mypeless.ybbapp.com/m#lan=192.168.50.50&p=19421",
	} {
		if _, err := parsePairing(bad); err == nil {
			t.Fatalf("expected parsePairing(%q) to fail", bad)
		}
	}
}

func TestLocalIPVirtualSubnetFilter(t *testing.T) {
	for ipStr, wantLocal := range map[string]bool{
		"192.168.50.50": true,
		"10.0.0.1":      true,
		"172.16.0.1":    true,
		"127.0.0.1":     true,
		"::1":           true,
		"fd00::1":       true,
		"198.18.0.1":    false,
		"198.19.12.34":  false,
		"169.254.60.8":  false,
		"fe80::1":       false,
		"100.64.0.251":  true,
		"100.127.255.1": true,
		"8.8.8.8":       false,
	} {
		ip := net.ParseIP(ipStr)
		if got := localIP(ip); got != wantLocal {
			t.Fatalf("localIP(%s) = %v, want %v", ipStr, got, wantLocal)
		}
	}
	for ipStr, wantLAN := range map[string]bool{
		"192.168.50.50": true,
		"10.0.0.1":      true,
		"172.31.255.1":  true,
		"127.0.0.1":     false,
		"fd00::1":       false,
		"198.18.0.1":    false,
		"198.19.0.1":    false,
		"169.254.60.8":  false,
		"fe80::1":       false,
		"100.64.0.251":  false,
		"100.127.255.1": false,
		"8.8.8.8":       false,
	} {
		ip := net.ParseIP(ipStr)
		if got := isUsableLANIP(ip); got != wantLAN {
			t.Fatalf("isUsableLANIP(%s) = %v, want %v", ipStr, got, wantLAN)
		}
	}
}

func TestMobileLANInterfaceFilter(t *testing.T) {
	cases := []struct {
		iface string
		want  bool
	}{
		{"wlan0", true},
		{"wlan1", true},
		{"eth0", true},
		{"en0", true},
		{"en1", true},
		{"ap0", true},
		{"WLAN0", true},
		{"", false},
		{"rmnet_data2", false},
		{"ccmni0", false},
		{"pdp_ip0", false},
		{"docker0", false},
		{"tun0", false},
		{"tap0", false},
		{"wg0", false},
		{"utun4", true},
		{"tailscale0", true},
		{"bridge100", false},
		{"veth1234", false},
		{"virbr0", false},
		{"awdl0", false},
		{"llw0", false},
		{"anpi0", false},
		{"vlan0", false},
		{"vlan1", false},
	}
	for _, tc := range cases {
		if got := isAllowedMobileLANInterface(tc.iface); got != tc.want {
			t.Errorf("isAllowedMobileLANInterface(%q) = %v, want %v", tc.iface, got, tc.want)
		}
	}
}

func TestDirectLANPriorityOrderInOpenPairingAndPair(t *testing.T) {
	canonical := "https://example.org/m#" + code
	rid := watchRouteID(computeToken(code))

	t.Run("QR LAN IPs take precedence over cached hostsMeta and mDNS", func(t *testing.T) {
		remote := newApp(nil, nil)
		remote.hostsMeta = map[string]recentHost{
			canonical: {ConnectedIP: "10.0.0.99", LocalIPs: []string{"10.0.0.99"}, ComputePort: 19421},
		}
		remote.lan.devices = []lanDevice{{
			ID: "d1", Host: "Mac", IP: "10.0.0.55", IPs: []string{"10.0.0.55"}, Port: 19422, RID: rid,
		}}
		remote.openPairing("https://example.org/m#id=" + code + "&lan=192.168.50.50,192.168.50.81&p=20421")
		if remote.link.Peek() != canonical {
			t.Fatalf("canonical link polluted: got %q want %q", remote.link.Peek(), canonical)
		}
		wantIPs := []string{"192.168.50.50", "192.168.50.81", "10.0.0.99", "10.0.0.55"}
		if !slices.Equal(remote.lastDirect.IPs, wantIPs) || remote.lastDirect.Port != 20421 {
			t.Fatalf("unexpected direct target: %+v, want ips=%v port=20421", remote.lastDirect, wantIPs)
		}
	})

	t.Run("legacy QR without LAN params uses matching mDNS device recorded before stopLANDiscovery", func(t *testing.T) {
		remote := newApp(nil, nil)
		remote.lan.nativeControl = func(string) error { return nil }
		remote.lan.resolveName = func() string { return "iPhone" }
		remote.startLANDiscovery()
		payload, _ := json.Marshal([]lanDevice{{
			ID: "d1", Host: "Mac", IP: "192.168.50.77", IPs: []string{"192.168.50.77"}, Port: 21500, RID: rid,
		}})
		remote.handleLANDevices(payload)

		remote.link.Set(canonical)
		remote.pair()
		if remote.lan.open {
			t.Fatal("expected LAN discovery closed on pair()")
		}
		if !slices.Equal(remote.lastDirect.IPs, []string{"192.168.50.77"}) || remote.lastDirect.Port != 21500 {
			t.Fatalf("expected mDNS LAN IP/port carried into dial: got %+v", remote.lastDirect)
		}
	})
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

	t.Run("LAN IPs are staggered and loser WS is closed when winner returns", func(t *testing.T) {
		loserClosed := make(chan struct{}, 2)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{protocol}})
			if err != nil {
				return
			}
			if r.URL.Query().Get("tag") == "loser" {
				_, _, _ = ws.Read(r.Context())
				_ = ws.CloseNow()
				select {
				case loserClosed <- struct{}{}:
				default:
				}
				return
			}
			<-r.Context().Done()
			_ = ws.CloseNow()
		}))
		defer srv.Close()

		var mu sync.Mutex
		var starts []time.Time
		startRef := time.Now()
		wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")

		ws, isDirect, err := dialSignalingSocketWithStaggers(t.Context(), room, directTarget{
			IPs:  []string{"192.168.50.10", "192.168.50.11", "192.168.50.12", "192.168.50.13", "192.168.50.14"},
			Port: 19421,
		}, 60*time.Millisecond, 500*time.Millisecond, func(ctx context.Context, target string, opts *websocket.DialOptions) (*websocket.Conn, error) {
			mu.Lock()
			starts = append(starts, time.Now())
			idx := len(starts) - 1
			mu.Unlock()
			switch idx {
			case 0:
				// Stall slightly longer than lanStagger so ip1 wins first, while still
				// completing the handshake to verify drainOthers() closes the loser WS.
				time.Sleep(110 * time.Millisecond)
				return defaultWSDial(context.Background(), wsURL+"?tag=loser", &websocket.DialOptions{Subprotocols: []string{protocol}})
			case 1:
				// Win immediately after staggered launch.
				return defaultWSDial(ctx, wsURL+"?tag=winner", &websocket.DialOptions{Subprotocols: []string{protocol}})
			default:
				t.Errorf("unexpected extra dial idx=%d target=%s", idx, target)
				return nil, errors.New("should not launch")
			}
		})
		if err != nil || !isDirect || ws == nil {
			t.Fatalf("expected direct LAN win, got ws=%v direct=%v err=%v", ws, isDirect, err)
		}
		defer ws.CloseNow()

		mu.Lock()
		gotStarts := append([]time.Time(nil), starts...)
		mu.Unlock()
		if len(gotStarts) != 2 {
			t.Fatalf("expected exactly 2 staggered LAN dials (not all 5), got %d", len(gotStarts))
		}
		gap := gotStarts[1].Sub(gotStarts[0])
		if gap < 40*time.Millisecond {
			t.Fatalf("LAN dials were not staggered (startRef=%v gap=%v)", startRef, gap)
		}
		select {
		case <-loserClosed:
		case <-time.After(time.Second):
			t.Fatal("loser WS was not closed after winner returned")
		}
	})

	t.Run("parent cancel drains and closes already-dialed WS", func(t *testing.T) {
		wsClosed := make(chan struct{}, 2)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{protocol}})
			if err != nil {
				return
			}
			_, _, _ = ws.Read(r.Context())
			_ = ws.CloseNow()
			select {
			case wsClosed <- struct{}{}:
			default:
			}
		}))
		defer srv.Close()

		parent, cancel := context.WithCancel(t.Context())
		wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
		dialed := make(chan struct{})
		release := make(chan struct{})

		errCh := make(chan error, 1)
		go func() {
			_, _, err := dialSignalingSocketWithStaggers(parent, room, directTarget{
				IPs:  []string{"192.168.50.10", "192.168.50.11"},
				Port: 19421,
			}, 200*time.Millisecond, 500*time.Millisecond, func(ctx context.Context, target string, opts *websocket.DialOptions) (*websocket.Conn, error) {
				conn, err := defaultWSDial(context.Background(), wsURL, &websocket.DialOptions{Subprotocols: []string{protocol}})
				if err != nil {
					return nil, err
				}
				close(dialed)
				// Hold return until parent is canceled so conn arrives in results right as parent.Done wins.
				<-release
				return conn, nil
			})
			errCh <- err
		}()

		<-dialed
		cancel()
		close(release)

		if err := <-errCh; !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v", err)
		}
		select {
		case <-wsClosed:
		case <-time.After(time.Second):
			t.Fatal("leaked dialed WS after parent context cancellation")
		}
	})
}

func TestBuildDirectTargetPromotesConnectedIPInAuthoritativeList(t *testing.T) {
	room := pairing{origin: "https://example.org", code: code, lanIPs: []string{"192.168.50.81", "192.168.50.50"}, lanPort: 19421}
	meta := recentHost{ConnectedIP: "192.168.50.50", LocalIPs: []string{"192.168.50.50", "192.168.50.81"}}
	got := buildDirectTarget(room, directTarget{}, meta, true, directTarget{})
	want := []string{"192.168.50.50", "192.168.50.81"}
	if !slices.Equal(got.IPs, want) {
		t.Fatalf("got %v, want %v", got.IPs, want)
	}
}

func TestBuildDirectTargetPreferredIPBeatsStaleConnectedIP(t *testing.T) {
	room := pairing{origin: "https://example.org", code: code, lanIPs: []string{"192.168.50.81", "192.168.50.50"}, lanPort: 19421}
	meta := recentHost{ConnectedIP: "192.168.50.50", LocalIPs: []string{"192.168.50.50", "192.168.50.81", "10.1.0.99"}}
	got := buildDirectTargetWithPreferred(room, directTarget{}, meta, true, directTarget{}, "10.1.0.99")
	want := []string{"10.1.0.99", "192.168.50.81", "192.168.50.50"}
	if !slices.Equal(got.IPs, want) {
		t.Fatalf("got %v, want %v", got.IPs, want)
	}
}

func TestMaxDirectLANCandidatesIsSix(t *testing.T) {
	if maxDirectLANCandidates != 6 {
		t.Fatalf("maxDirectLANCandidates = %d, want 6", maxDirectLANCandidates)
	}
	room := pairing{origin: "https://example.org", code: code}
	ips := []string{"10.0.0.1", "10.0.0.2", "10.0.0.3", "10.0.0.4", "10.0.0.5", "10.0.0.6", "10.0.0.7"}
	var mu sync.Mutex
	var attempted []string
	_, _, _ = dialSignalingSocketWithStaggers(t.Context(), room, directTarget{IPs: ips, Port: 19421}, 5*time.Millisecond, 500*time.Millisecond, func(ctx context.Context, target string, opts *websocket.DialOptions) (*websocket.Conn, error) {
		mu.Lock()
		attempted = append(attempted, target)
		mu.Unlock()
		return nil, errors.New("unreachable")
	})
	if len(attempted) != 7 { // 6 LAN + 1 cloud fallback
		t.Fatalf("expected 6 LAN dials + 1 cloud fallback (7 total), got %d: %v", len(attempted), attempted)
	}
	for _, target := range attempted {
		if strings.Contains(target, "10.0.0.7") {
			t.Fatalf("7th LAN IP must be capped out: %v", attempted)
		}
	}
}

func TestVerifyRouteClosesConnectionWithoutKeepAlive(t *testing.T) {
	states := make(chan http.ConnState, 16)
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	srv.Config.ConnState = func(_ net.Conn, st http.ConnState) {
		select {
		case states <- st:
		default:
		}
	}
	srv.Start()
	defer srv.Close()

	addr := strings.TrimPrefix(srv.URL, "http://")
	if !verifyRoute(t.Context(), addr, computeToken(code), true, nil) {
		t.Fatal("expected primary 401 route probe to succeed")
	}
	deadline := time.After(time.Second)
	for {
		select {
		case st := <-states:
			if st == http.StateClosed {
				return
			}
		case <-deadline:
			t.Fatal("expected verifyRoute TCP connection to close immediately without keep-alive")
		}
	}
}

func TestConnectionWatchdogDisconnectedGraceAndFailed(t *testing.T) {
	t.Run("transient disconnected recovered within grace does not cancel", func(t *testing.T) {
		var canceled atomic.Int32
		wd := newConnectionWatchdog(120*time.Millisecond, 25*time.Millisecond, func() {
			canceled.Add(1)
		})
		defer wd.stop()

		wd.onState(webrtc.PeerConnectionStateDisconnected)
		time.Sleep(40 * time.Millisecond)
		wd.onState(webrtc.PeerConnectionStateConnected)
		time.Sleep(140 * time.Millisecond)
		if canceled.Load() != 0 {
			t.Fatalf("expected recovery within grace period not to cancel, got %d", canceled.Load())
		}
	})

	t.Run("disconnected exceeding grace cancels once", func(t *testing.T) {
		done := make(chan struct{}, 2)
		var canceled atomic.Int32
		wd := newConnectionWatchdog(60*time.Millisecond, 25*time.Millisecond, func() {
			canceled.Add(1)
			done <- struct{}{}
		})
		defer wd.stop()

		wd.onState(webrtc.PeerConnectionStateDisconnected)
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Fatal("expected disconnected grace expiry to cancel")
		}
		wd.onState(webrtc.PeerConnectionStateFailed)
		time.Sleep(50 * time.Millisecond)
		if canceled.Load() != 1 {
			t.Fatalf("expected exactly 1 cancel, got %d", canceled.Load())
		}
	})

	t.Run("failed cancels promptly without waiting for disconnected grace", func(t *testing.T) {
		done := make(chan struct{}, 1)
		start := time.Now()
		wd := newConnectionWatchdog(5*time.Second, 25*time.Millisecond, func() {
			done <- struct{}{}
		})
		defer wd.stop()

		wd.onState(webrtc.PeerConnectionStateDisconnected)
		wd.onState(webrtc.PeerConnectionStateFailed)
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Fatal("expected failed state to cancel promptly")
		}
		if elapsed := time.Since(start); elapsed >= 500*time.Millisecond {
			t.Fatalf("failed cancel waited too long: %v", elapsed)
		}
	})
}
