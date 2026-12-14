package mobileapp

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

const code = "0123456789abcdef0123456789abcdef"

func TestPairing(t *testing.T) {
	for raw, origin := range map[string]string{code: "https://mypeless.ybbapp.com", "mypeless.ybbapp.com/m#" + code: "https://mypeless.ybbapp.com", "http://192.168.1.1:8080/m#" + code: "http://192.168.1.1:8080"} {
		room, err := parsePairing(raw)
		if err != nil || room.origin != origin || room.code != code || room.endpoint() != "ws"+origin[4:]+"/api/room/3eb1bd439947eb762998e566ccc2e099/ws?role=sender" {
			t.Fatal(room, err, room.endpoint())
		}
	}
	for _, bad := range []string{"1234", "file:///m#" + code, "https://user@server/m#" + code, strings.Repeat("z", 32)} {
		if _, err := parsePairing(bad); err == nil {
			t.Fatal(bad)
		}
	}
}

func TestSignedOffer(t *testing.T) {
	public, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	offer := signedOffer(key, "challenge", "sdp\r\n")
	signature, err := base64.StdEncoding.DecodeString(offer.Signature)
	payload := "mypeless-lan-v1\nchallenge\n" + offer.DeviceID + "\n" + offer.DeviceName + "\nsdp\r\n"
	if err != nil || offer.PublicKey != base64.StdEncoding.EncodeToString(public) || !ed25519.Verify(public, []byte(payload), signature) || ed25519.Verify(public, []byte(payload+"!"), signature) {
		t.Fatal("invalid signature")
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

type transport func(*http.Request) (*http.Response, error)

func (roundTrip transport) RoundTrip(request *http.Request) (*http.Response, error) {
	return roundTrip(request)
}

func TestHealthCheck(t *testing.T) {
	client := &http.Client{Transport: transport(func(request *http.Request) (*http.Response, error) {
		if request.URL.String() != "https://example.org/api/health" {
			t.Fatal(request.URL)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"minMobileVersion":"0.1.10","latestMobileVersion":"0.2.0","minHostProtocol":3,"minAppVersion":"1.10.0"}`))}, nil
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
