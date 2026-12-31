package mobileapp

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"image/png"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestComputeHostInfo(t *testing.T) {
	if computeToken("abc") != "e2a7143cc4217a247af8902c6ec973b57129fd9bf51d2041dc7c7ac97d9d781c" {
		t.Fatal("token differs from compute v1")
	}
	remote := newApp(nil, nil)
	remote.room = pairing{origin: "https://example.org", code: code}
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
	view.Scroll(ui.Point{X: 195, Y: 500}, 0, 500)
	view.Frame()
	view.bounds("✓ Air · macOS · 10.0.0.2")
	view.click("Pro · macOS · 10.0.0.3")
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
	view.Scroll(ui.Point{X: 195, Y: 500}, 0, 160)
	view.Frame()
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

func TestMobileSettingsAndroidCopyLayoutAndSemantics(t *testing.T) {
	link1 := "https://example.org/m#" + code
	link2 := "https://example.org/m#abcdef0123456789abcdef0123456789"
	link3 := "https://example.org/m#1234567890abcdef1234567890abcdef"
	var lastPicker *bool
	view := render(t, func(remote *app) {
		remote.connected = false
		remote.prefs.Theme = "dark"
		remote.keyboardKnown = true
		remote.keyboardEnabled = false
		remote.keyboardPlatform = "android"
		remote.recent = []string{link1, link2, link3}
		remote.hostsMeta = map[string]recentHost{
			link1: {HostName: "elm", OS: "darwin", ConnectedIP: "10.0.0.99"},
			link2: {HostName: "WORKSTATION", OS: "windows", ConnectedIP: "192.168.50.50"},
			link3: {HostName: "linux-box", OS: "linux"},
		}
		remote.ime.status = "连接失败，请检查局域网和算力服务"
		remote.openSettingsAction = func(picker bool) { p := picker; lastPicker = &p }
		remote.lan.nativeControl = func(string) error { return nil }
		remote.lan.resolveName = func() string { return "Pixel 9" }
	})
	defer view.remote.stopLANDiscovery()

	// Verify Slate window background matches #090C11 in dark mode (eliminating warm charcoal status bar strip).
	if px := view.Image().RGBAAt(10, 10); px.R != 0x09 || px.G != 0x0c || px.B != 0x11 {
		t.Fatalf("expected Slate dark #090C11 status bar canvas, got #%02x%02x%02x", px.R, px.G, px.B)
	}

	view.click("设置")

	// 1. Android disabled CTA must never mention iOS 完全访问.
	view.bounds("前往开启输入法 →")
	if view.HasText("完全访问") || view.HasText("Personal pinyin") || view.HasText("Remove personal") {
		t.Fatalf("unexpected iOS or English copy in Android settings: %v", view.Texts())
	}
	view.click("前往开启输入法 →")
	if lastPicker == nil || *lastPicker {
		t.Fatalf("expected openKeyboardSettings(false), got %v", lastPicker)
	}

	// 2. Android enabled buttons: 系统输入法设置 + 切换输入法.
	view.remote.keyboardEnabled = true
	view.remote.refresh()
	view.Frame()
	sysBtn := view.bounds("系统输入法设置")
	switchBtn := view.bounds("切换输入法")
	if sysBtn.X+sysBtn.W >= switchBtn.X || view.HasText("完全访问") {
		t.Fatalf("unexpected Android enabled button layout/copy: sys=%+v switch=%+v texts=%v", sysBtn, switchBtn, view.Texts())
	}
	view.click("切换输入法")
	if lastPicker == nil || !*lastPicker {
		t.Fatalf("expected openKeyboardSettings(true) on 切换输入法")
	}

	// 3. Pinyin dictionary Chinese copy & anti-overlap bounds regression check.
	dictTitle := view.bounds("拼音词库")
	syncBtn := view.bounds("立即同步")
	hostTitle := view.bounds("输入法算力主机")
	if syncBtn.H < 36 || syncBtn.Y < dictTitle.Y+dictTitle.H || syncBtn.Y+syncBtn.H > hostTitle.Y {
		t.Fatalf("pinyin dictionary button overlapped adjacent section: dict=%+v sync=%+v host=%+v", dictTitle, syncBtn, hostTitle)
	}

	// 4. Platform formatting (macOS / Windows / Linux) & empty IP copy without dangling separator.
	view.bounds("✓ elm · macOS · 10.0.0.99")
	view.bounds("WORKSTATION · Windows · 192.168.50.50")
	view.bounds("linux-box · Linux · 暂无局域网地址")
	if view.HasText("macos") || view.HasText("darwin") {
		t.Fatalf("lowercase platform label leaked: %v", view.Texts())
	}

	// 5. Connection failure uses red danger semantic color + actionable hint.
	thDark := remotePalette(true)
	errFg, _, _, errHint := imeStatusSemantic("连接失败，请检查局域网和算力服务", thDark)
	if errFg != thDark.DangerText || !strings.Contains(errHint, "查找局域网电脑") {
		t.Fatalf("expected danger color and LAN discovery hint, got fg=%+v hint=%q", errFg, errHint)
	}
	okFg, _, _, okHint := imeStatusSemantic("已连通 · STT Whisper · AI 开", thDark)
	if okFg != thDark.SuccessText || okHint != "" {
		t.Fatalf("expected success color without error hint, got fg=%+v hint=%q", okFg, okHint)
	}
	pendFg, _, _, pendHint := imeStatusSemantic("测试中…", thDark)
	if pendFg != thDark.TextMuted || pendHint != "" {
		t.Fatalf("expected muted pending status, got fg=%+v hint=%q", pendFg, pendHint)
	}

	// 6. Unconnected settings shows discreet version footer.
	if !view.HasText("Mypeless Mobile v" + currentMobileVersion()) {
		t.Fatalf("expected discreet version footer in unconnected settings: %v", view.Texts())
	}

	// 7. Clicking 查找局域网电脑 closes settings and starts LAN discovery.
	view.Scroll(ui.Point{X: 195, Y: 500}, 0, 200)
	view.Frame()
	view.click("查找局域网电脑")
	if view.remote.settings || !view.remote.lan.open {
		t.Fatalf("expected settings closed and LAN discovery opened: settings=%v lanOpen=%v", view.remote.settings, view.remote.lan.open)
	}
	view.bounds("附近设备")
}

func TestPersonalDictionarySettingsCard(t *testing.T) {
	link1 := "https://example.org/m#" + code
	packPeer := &packLink{link: link1, code: "8429-1735"}
	jobs := make(chan packJob, 4)
	view := render(t, func(remote *app) {
		remote.connected = true
		remote.settings = true
		remote.packJobs = jobs
		remote.peer = &client{pack: packPeer}
		remote.packStatus = "synced"
	})

	view.Scroll(ui.Point{X: 195, Y: 500}, 0, 240)
	view.Frame()

	// Verification code and manual code-comparison copy must be completely absent.
	if view.HasText("词库校验码") || view.HasText("8429-1735") || view.HasText("核对并同步电脑词库") {
		t.Fatalf("obsolete verification code UI still visible: %v", view.Texts())
	}
	view.bounds("拼音词库")
	view.bounds("已同步电脑个人词库")

	syncBtn := view.bounds("立即同步")
	clearBtn := view.bounds("清除个人词库")
	if syncBtn.X+syncBtn.W >= clearBtn.X {
		t.Fatalf("expected 立即同步 and 清除个人词库 side-by-side: sync=%+v clear=%+v", syncBtn, clearBtn)
	}

	view.click("立即同步")
	select {
	case job := <-jobs:
		if job.op != "select" || job.peer != packPeer {
			t.Fatalf("unexpected sync job: %+v", job)
		}
	default:
		t.Fatal("clicking 立即同步 did not enqueue select job")
	}

	view.remote.dictStatus.Syncing = false
	view.remote.refresh()
	view.Frame()
	view.click("清除个人词库")
	select {
	case job := <-jobs:
		if job.op != "remove" {
			t.Fatalf("unexpected clear job: %+v", job)
		}
	default:
		t.Fatal("clicking 清除个人词库 did not enqueue remove job")
	}

	for status, want := range map[string]string{
		"syncing": "同步中…",
		"failed":  "同步失败，请稍后重试",
		"denied":  "请升级电脑端后重试",
	} {
		view.remote.packStatus = status
		view.remote.refresh()
		view.Frame()
		view.bounds(want)
		if view.HasText("等待电脑确认") || view.HasText("未授权") || view.HasText("核对校验码") {
			t.Fatalf("obsolete approval copy leaked for status %q: %v", status, view.Texts())
		}
	}

	// Without control, 立即同步 stays available (for base pack sync), while 清除个人词库 hides when personal count & pack status are empty.
	view.remote.control = event{Type: "control-state", IsController: false}
	view.remote.packStatus = ""
	view.remote.dictStatus.PersonalCount = 0
	view.remote.refresh()
	view.Frame()
	view.bounds("立即同步")
	if view.HasText("清除个人词库") {
		t.Fatalf("清除个人词库 should be hidden when personalCount == 0 && packStatus == \"\": %v", view.Texts())
	}
}

func TestKeyboardHeightPreferenceAndPicker(t *testing.T) {
	// Default value is "standard" and unknown/empty values fall back to "standard".
	if got := decodePreferences(nil).KeyboardHeight; got != "standard" {
		t.Fatalf("expected default keyboardHeight %q, got %q", "standard", got)
	}
	for _, raw := range []string{"", " ", "unknown", "huge", "xl"} {
		if got := normalizeKeyboardHeight(raw); got != "standard" {
			t.Fatalf("normalizeKeyboardHeight(%q) = %q, want standard", raw, got)
		}
		data := []byte(`{"keyboardHeight":"` + raw + `"}`)
		if got := decodePreferences(data).KeyboardHeight; got != "standard" {
			t.Fatalf("decodePreferences(%s).KeyboardHeight = %q, want standard", data, got)
		}
	}
	for _, valid := range []string{"compact", "standard", "tall", "extra"} {
		data := []byte(`{"keyboardHeight":"` + valid + `"}`)
		if got := decodePreferences(data).KeyboardHeight; got != valid {
			t.Fatalf("decodePreferences(%s).KeyboardHeight = %q, want %q", data, got, valid)
		}
	}

	var synced []string
	view := render(t, func(remote *app) {
		remote.connected = false
		remote.settings = true
		remote.keyboardKnown = true
		remote.keyboardEnabled = true
		remote.keyboardPlatform = "ios"
		remote.ime.savePrefs = func(payload map[string]any) {
			if height, ok := payload["keyboardHeight"].(string); ok {
				synced = append(synced, height)
			}
		}
	})

	// loadPreferences normalizes invalid values and triggers saveIMEPrefs sync.
	view.remote.loadPreferences([]byte(`{"keyboardHeight":"invalid"}`))
	if view.remote.prefs.KeyboardHeight != "standard" {
		t.Fatalf("expected loadPreferences fallback to standard, got %q", view.remote.prefs.KeyboardHeight)
	}
	if len(synced) != 1 || synced[0] != "standard" {
		t.Fatalf("expected saveIMEPrefs sync with standard on loadPreferences, got %v", synced)
	}

	view.Frame()
	titleRect := view.bounds("键盘高度")
	view.bounds("标准 · 默认")
	dictTitle := view.bounds("拼音词库")
	if titleRect.Y+titleRect.H >= dictTitle.Y {
		t.Fatalf("keyboard height picker overlapped next card: title=%+v dict=%+v", titleRect, dictTitle)
	}

	// Clicking each of the 4 height tiers updates prefs, status copy, and triggers saveIMEPrefs.
	synced = nil
	steps := []struct {
		buttonLabel string
		wantPref    string
		wantStatus  string
	}{
		{"紧凑", "compact", "紧凑"},
		{"加高", "tall", "加高"},
		{"特高", "extra", "特高"},
		{"标准", "standard", "标准 · 默认"},
	}
	for _, step := range steps {
		view.click(step.buttonLabel)
		if view.remote.prefs.KeyboardHeight != step.wantPref {
			t.Fatalf("after clicking %q: prefs.KeyboardHeight = %q, want %q", step.buttonLabel, view.remote.prefs.KeyboardHeight, step.wantPref)
		}
		if !view.HasText(step.wantStatus) {
			t.Fatalf("after clicking %q: expected status %q in texts %v", step.buttonLabel, step.wantStatus, view.Texts())
		}
	}
	wantSynced := []string{"compact", "tall", "extra", "standard"}
	if len(synced) != len(wantSynced) {
		t.Fatalf("synced payloads = %v, want %v", synced, wantSynced)
	}
	for i := range wantSynced {
		if synced[i] != wantSynced[i] {
			t.Fatalf("synced[%d] = %q, want %q (all=%v)", i, synced[i], wantSynced[i], synced)
		}
	}

	// Verify 4 segment buttons stay laid out side-by-side without collapsing or overlapping Card 2.
	compactRect := view.bounds("紧凑")
	standardRect := view.bounds("标准")
	tallRect := view.bounds("加高")
	extraRect := view.bounds("特高")
	if compactRect.H < 24 || compactRect.X+compactRect.W >= standardRect.X || standardRect.X+standardRect.W >= tallRect.X || tallRect.X+tallRect.W >= extraRect.X {
		t.Fatalf("unexpected 4-segment layout: compact=%+v standard=%+v tall=%+v extra=%+v", compactRect, standardRect, tallRect, extraRect)
	}
	if extraRect.Y+extraRect.H >= dictTitle.Y {
		t.Fatalf("segment picker overlapped Card 2: extra=%+v dict=%+v", extraRect, dictTitle)
	}

	// Manually corrupting prefs.KeyboardHeight and calling syncIMEPrefs falls back to "standard".
	synced = nil
	view.remote.prefs.KeyboardHeight = "bogus"
	view.remote.syncIMEPrefs()
	if view.remote.prefs.KeyboardHeight != "standard" || len(synced) != 1 || synced[0] != "standard" {
		t.Fatalf("expected syncIMEPrefs fallback to standard, pref=%q synced=%v", view.remote.prefs.KeyboardHeight, synced)
	}
}

func TestExportMobileSettingsScreenshots(t *testing.T) {
	dir := os.Getenv("MYPELESS_SETTINGS_SHOTS")
	if dir == "" {
		t.Skip("set MYPELESS_SETTINGS_SHOTS to export settings UX screenshots")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	link1 := "https://example.org/m#" + code
	link2 := "https://example.org/m#abcdef0123456789abcdef0123456789"
	link3 := "https://example.org/m#1234567890abcdef1234567890abcdef"

	renderShot := func(name string, w, h float32, setup func(*app)) {
		t.Helper()
		v := render(t, func(r *app) {
			r.settings = true
			r.keyboardKnown = true
			r.keyboardEnabled = true
			r.recent = []string{link1, link2}
			r.hostsMeta = map[string]recentHost{
				link1: {HostName: "elm", OS: "macos", ConnectedIP: "10.0.0.99"},
				link2: {HostName: "elo", OS: "macos", ConnectedIP: "192.168.50.50"},
			}
			r.lan.nativeControl = func(string) error { return nil }
			if setup != nil {
				setup(r)
			}
		})
		if w != 390 || h != 844 {
			v.Resize(w, h)
			v.SetInsets(24, 0, 12, 0)
		}
		v.Frame()
		f, err := os.Create(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := png.Encode(f, v.Image()); err != nil {
			t.Fatal(err)
		}
	}

	// 01: Exact repro of user's real Android screenshot (unconnected + dark + Android + enabled + 2 hosts + failure)
	renderShot("01-android-dark-390x844.png", 390, 844, func(r *app) {
		r.connected = false
		r.prefs.Theme = "dark"
		r.keyboardPlatform = "android"
		r.ime.status = "连接失败，请检查局域网和算力服务"
	})

	// 02: Android light 390x844 (with Windows host + empty IP host + success status)
	renderShot("02-android-light-390x844.png", 390, 844, func(r *app) {
		r.connected = false
		r.prefs.Theme = "light"
		r.keyboardPlatform = "android"
		r.recent = []string{link1, link2, link3}
		r.hostsMeta[link2] = recentHost{HostName: "Studio-Win", OS: "windows", ConnectedIP: "192.168.50.50"}
		r.hostsMeta[link3] = recentHost{HostName: "Linux-Dev", OS: "linux"}
		r.ime.status = "已连通 · STT Whisper · AI 开"
	})

	// 03: iOS dark 390x844 (connected state with iOS copy + mic mode + synced dictionary)
	renderShot("03-ios-dark-390x844.png", 390, 844, func(r *app) {
		r.connected = true
		r.prefs.Theme = "dark"
		r.keyboardPlatform = "ios"
		r.info = event{HostName: "elm", ConnectedIP: "10.0.0.99", AppVersion: "0.3.005"}
		r.micModeSupported = true
		r.micModePreferred = "voiceIsolation"
		r.peer = &client{pack: &packLink{link: link1, code: "8429-1735"}}
		r.packStatus = "synced"
		r.ime.status = "已连通 · STT Whisper · AI 开"
	})

	// 04: iOS light 390x844 (unconnected iOS copy + disabled keyboard guide)
	renderShot("04-ios-light-390x844.png", 390, 844, func(r *app) {
		r.connected = false
		r.prefs.Theme = "light"
		r.keyboardPlatform = "ios"
		r.keyboardEnabled = false
		r.ime.status = "连接失败，请检查局域网和算力服务"
	})

	// 05: Android dark narrow 320x568 overflow check
	renderShot("05-android-dark-320x568.png", 320, 568, func(r *app) {
		r.connected = false
		r.prefs.Theme = "dark"
		r.keyboardPlatform = "android"
		r.ime.status = "连接失败，请检查局域网和算力服务"
	})

	// 06: Android dark connected 390x844 full settings
	renderShot("06-android-dark-connected-390x844.png", 390, 844, func(r *app) {
		r.connected = true
		r.prefs.Theme = "dark"
		r.keyboardPlatform = "android"
		r.info = event{HostName: "Mac Studio", ConnectedIP: "10.0.0.99", AppVersion: "0.3.005"}
		r.prefs.KeepAlive = true
		r.prefs.ProximityAudio = true
		r.prefs.NaturalScroll = true
		r.prefs.HapticsEnabled = true
		r.peer = &client{pack: &packLink{link: link1, code: "5190-4283"}}
		r.packStatus = "syncing"
		r.control.Devices = []connectedDevice{
			{DeviceID: "dev-1", DeviceName: "Pixel 9 Pro"},
			{DeviceID: "dev-2", DeviceName: "iPad mini"},
		}
	})
}
