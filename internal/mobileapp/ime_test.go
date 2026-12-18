package mobileapp

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestComputeHostInfo(t *testing.T) {
	if computeToken("abc") != "e2a7143cc4217a247af8902c6ec973b57129fd9bf51d2041dc7c7ac97d9d781c" {
		t.Fatal("token differs from compute v1")
	}
	remote := newApp(nil, nil)
	remote.room = pairing{"https://example.org", code}
	remote.remember(remote.currentRoomLink())
	for _, test := range []struct {
		field string
		port  int
	}{{`,"computePort":21234`, 21234}, {"", 19421}, {`,"computePort":65536`, 19421}} {
		var message event
		if err := json.Unmarshal([]byte(`{"type":"host-info","hostName":"Mac","hostOS":"darwin","localIPs":["10.0.0.9"]`+test.field+`}`), &message); err != nil {
			t.Fatal(err)
		}
		remote.receive(message)
		config := remote.computeHost(remote.imeHost())
		if remote.hostsMeta[remote.currentRoomLink()].ComputePort != test.port || config.ComputePort != test.port || config.IP != "10.0.0.9" || config.RoomCode != code || config.ComputeToken != computeToken(code) {
			t.Fatal(config)
		}
	}
}

func TestIMESelectionAndPing(t *testing.T) {
	first := "https://example.org/m#" + code
	second := "https://example.org/m#abcdef0123456789abcdef0123456789"
	var finish func(string)
	var target imeConfig
	view := render(t, func(remote *app) {
		remote.ime.updates = make(chan imeUpdate, 1)
		remote.recent = []string{first, second}
		remote.hostsMeta = map[string]recentHost{
			first:  {HostName: "Air", OS: "macos", ConnectedIP: "10.0.0.2"},
			second: {HostName: "Pro", OS: "macos", ConnectedIP: "10.0.0.3", ComputePort: 21888},
		}
		remote.ime.probe = func(config imeConfig, done func(string)) { target, finish = config, done }
	})
	view.click("设置")
	view.bounds("✓ Air · macos · 10.0.0.2")
	view.click("Pro · macos · 10.0.0.3")
	select {
	case update := <-view.remote.ime.updates:
		if hosts := update.config.Hosts; len(hosts) != 2 || hosts[0].HostName != "Air" || hosts[1].ComputeToken != computeToken("abcdef0123456789abcdef0123456789") || hosts[0].RoomCode != "" {
			t.Fatal("missing paired keyboard hosts or redundant pairing code")
		}
		if update.selected != second || update.config.IP != "10.0.0.3" || update.config.ComputePort != 21888 {
			t.Fatal("incorrect native host update")
		}
	default:
		t.Fatal("missing native host update")
	}
	view.click("测试算力连接")
	view.bounds("测试中…")
	if finish == nil || target.IP != "10.0.0.3" {
		t.Fatal(target)
	}
	target.DeviceID = "mobile"
	finish(pingCompute(target, transport(func(req *http.Request) (*http.Response, error) {
		if req.Method != "GET" || req.URL.String() != "http://10.0.0.3:21888/api/compute/ping" || req.Header.Get("Authorization") != "Bearer "+computeToken(target.RoomCode) || req.Header.Get("X-Mypeless-Device-ID") != "mobile" {
			t.Fatal(req.URL)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"ok":true,"sttEngine":"Whisper","aiEnabled":true}`))}, nil
	})))
	view.Frame()
	view.bounds("已连通 · STT Whisper · AI 开")
	view.click("测试算力连接")
	view.remote.remember(first)
	if view.remote.imeHost() != second {
		t.Fatal("lost explicit choice")
	}
	view.remote.removeRecent(second)
	finish("过期")
	view.Frame()
	if view.HasText("过期") || view.remote.imeHost() != first {
		t.Fatal(view.Texts())
	}
}

func TestMultilineComposerDock(t *testing.T) {
	view := render(t, nil)
	view.click("展开键盘")
	view.click("文字")
	for range 9 {
		view.Type("一行")
		view.Key(0, ui.KeyEnter)
	}
	view.Type("末尾")
	view.Frame()
	field, attach, send := view.bounds("文字"), view.bounds("传图或文件"), view.bounds("发送")
	if field.Y+field.H > min(attach.Y, send.Y) || attach.X+attach.W > send.X || attach.W < 44 || send.W < 44 || field.H > 94 {
		t.Fatal(field, attach, send)
	}
	want := strings.Repeat("一行\n", 9) + "末尾"
	if len(view.messages) != 0 || view.remote.text.Peek() != want {
		t.Fatal(view.messages, view.remote.text.Peek())
	}
	view.click("发送")
	if view.last().Text != want || view.remote.text.Peek() != "" {
		t.Fatal(view.messages)
	}
	view.click("传图或文件")
	if view.remote.tools != "传图/文件" || len(view.messages) != 1 {
		t.Fatal(view.remote.tools, view.messages)
	}
}

func TestKeyboardGuideAndMicModeUI(t *testing.T) {
	openedSettings := false
	openedMicModes := false
	view := render(t, func(remote *app) {
		remote.keyboardKnown = true
		remote.keyboardEnabled = false
		remote.keyboardPlatform = "ios"
		remote.micModeSupported = true
		remote.micModePreferred = "voiceIsolation"
		remote.openSettingsAction = func(bool) { openedSettings = true }
		remote.showMicModesAction = func() { openedMicModes = true }
	})
	if !view.remote.prefs.ProximityAudio {
		t.Fatal("ProximityAudio should default to true")
	}
	view.click("设置")
	view.bounds("尚未开启")
	view.click("一键前往开启键盘 →")
	if !openedSettings {
		t.Fatal("expected openKeyboardSettings callback")
	}
	view.bounds("苹果麦克风收音模式 · 语音突显")
	view.click("调整苹果收音模式")
	if !openedMicModes {
		t.Fatal("expected showSystemMicModes callback")
	}
	view.remote.keyboardEnabled = true
	view.remote.refresh()
	view.Frame()
	view.bounds("✓ 已启用")
	view.bounds("检查键盘与完全访问设置")
}

func TestIMEAlternateRoute(t *testing.T) {
	remote := newApp(nil, nil)
	link := "https://example.org/m#" + code
	remote.hostsMeta = map[string]recentHost{link: {OS: "macos", ConnectedIP: "10.0.0.1", LocalIPs: []string{"8.8.8.8", "10.0.0.2", "10.0.0.1"}}}
	config := remote.computeHost(link)
	if strings.Join(config.IPs, ",") != "10.0.0.1,10.0.0.2" {
		t.Fatal(config.IPs)
	}
	status := pingCompute(config, transport(func(req *http.Request) (*http.Response, error) {
		response := &http.Response{StatusCode: 204, Header: make(http.Header), Body: http.NoBody}
		if req.URL.Path == "/api/compute/route" {
			if req.Header.Get("Authorization") != "" {
				t.Error("discovery leaked token")
			}
			if req.URL.Hostname() == "10.0.0.2" {
				mac := hmac.New(sha256.New, []byte(config.ComputeToken))
				mac.Write([]byte("mypeless-route:" + req.Header.Get("X-Mypeless-Nonce")))
				response.Header.Set("X-Mypeless-Proof", base64.StdEncoding.EncodeToString(mac.Sum(nil)))
			}
			return response, nil
		}
		if req.URL.Hostname() != "10.0.0.2" {
			t.Error("sent credentials to unverified address")
		}
		response.StatusCode = 200
		response.Body = io.NopCloser(strings.NewReader(`{"ok":true,"sttEngine":"Whisper"}`))
		return response, nil
	}))
	if !strings.Contains(status, "Whisper") {
		t.Fatal(status)
	}
}
