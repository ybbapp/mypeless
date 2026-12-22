package mobileapp

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"io"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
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
	remote.found[offline] = hostRoute{online: true, sameSubnet: true, latency: 5 * time.Millisecond}
	remote.found[local] = hostRoute{online: true, sameSubnet: true, latency: 10 * time.Millisecond}
	if remote.sortedHosts()[0] != offline || remote.hostStatus(offline) != "在线 · 5 ms" {
		t.Fatal(remote.sortedHosts())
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
	// Tapping outside (trackpad area) closes the dropdown cleanly without triggering trackpad click.
	msgCount := len(view.messages)
	view.tap(view.bounds("触控板").Center())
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
