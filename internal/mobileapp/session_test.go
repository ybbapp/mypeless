package mobileapp

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/egoist/mygo"
)

func TestMicBlockedText(t *testing.T) {
	remote := &app{connected: true}
	if remote.micBlockedText() != "" {
		t.Fatal(remote.micBlockedText())
	}
	remote.window = new(mygo.Window)
	remote.micReason = "interrupted"
	if remote.micBlockedText() != "还不能说话 · 麦克风已关闭" {
		t.Fatal(remote.micBlockedText())
	}
	remote.micLive = true
	if remote.micBlockedText() != "" {
		t.Fatal(remote.micBlockedText())
	}
	remote.muted = true
	if remote.micBlockedText() != "已静音，还不能说话" {
		t.Fatal(remote.micBlockedText())
	}
}

func TestReconnectRetainsSession(t *testing.T) {
	view := render(t, nil)
	remote := view.remote
	view.click("轻点说话")
	remote.hide()
	if !remote.pendingStart || !remote.connected {
		t.Fatal("background stopped voice")
	}
	for _, seconds := range []int{1, 2, 4, 8, 16, 32, 60, 60} {
		remote.failed(errors.New("offline"))
		remote.refresh()
		view.Frame()
		wantBase := time.Duration(seconds) * time.Second
		minDelay := time.Duration(math.Round(float64(wantBase) * (1 - retryJitterFraction)))
		maxDelay := time.Duration(math.Round(float64(wantBase) * (1 + retryJitterFraction)))
		if remote.backoff != wantBase || remote.lastRetryDelay < minDelay || remote.lastRetryDelay > maxDelay || !remote.connected || remote.pendingStart || !view.HasText("正在自动重连") {
			t.Fatalf("base=%v delay=%v want=[%v,%v] texts=%v", remote.backoff, remote.lastRetryDelay, minDelay, maxDelay, view.Texts())
		}
	}
	view.click("断开连接")
	if remote.reconnecting || remote.connected || remote.backoff != 0 || remote.failStreak != 0 || remote.lastRetryDelay != 0 {
		t.Fatal("retry not cleared")
	}
	for _, err := range []error{errPending, errDenied} {
		remote.connecting = true
		remote.failed(err)
		if remote.reconnecting || remote.connecting || remote.status != err.Error() {
			t.Fatal(remote.status)
		}
	}
}

func TestRetryBackoffJitterAndReset(t *testing.T) {
	base := 10 * time.Second
	if got := applyRetryJitter(base, 0.0); got != 8*time.Second {
		t.Fatalf("low jitter got %v, want 8s", got)
	}
	if got := applyRetryJitter(base, 0.5); got != 10*time.Second {
		t.Fatalf("mid jitter got %v, want 10s", got)
	}
	if got := applyRetryJitter(base, 1.0); got != 12*time.Second {
		t.Fatalf("high jitter got %v, want 12s", got)
	}

	remote := newApp(silentHaptics{}, func(command) bool { return true })
	remote.retryRand = func() float64 { return 0.0 }
	for i := 1; i <= 5; i++ {
		remote.failed(errors.New("timeout"))
		if remote.failStreak != i {
			t.Fatalf("failStreak=%d want %d", remote.failStreak, i)
		}
	}
	if remote.backoff != 16*time.Second || remote.lastRetryDelay != 12800*time.Millisecond {
		t.Fatalf("expected streak=5 base=16s delay=12.8s, got base=%v delay=%v", remote.backoff, remote.lastRetryDelay)
	}
	remote.retryRand = func() float64 { return 1.0 }
	remote.failed(errors.New("timeout"))
	if remote.backoff != 32*time.Second || remote.lastRetryDelay != 38400*time.Millisecond {
		t.Fatalf("expected streak=6 base=32s delay=38.4s, got base=%v delay=%v", remote.backoff, remote.lastRetryDelay)
	}
	remote.failed(errors.New("timeout"))
	if remote.backoff != 60*time.Second || remote.lastRetryDelay != 72*time.Second {
		t.Fatalf("expected streak=7 base=60s delay=72s, got base=%v delay=%v", remote.backoff, remote.lastRetryDelay)
	}
	remote.resetBackoff()
	if remote.backoff != 0 || remote.failStreak != 0 || remote.lastRetryDelay != 0 {
		t.Fatalf("resetBackoff did not clear state: %v %d %v", remote.backoff, remote.failStreak, remote.lastRetryDelay)
	}
}

func (view *harness) message(raw string) {
	view.test.Helper()
	var message event
	if err := json.Unmarshal([]byte(raw), &message); err != nil {
		view.test.Fatal(err)
	}
	view.remote.receive(message)
	if message.Type != "caption" {
		view.remote.refresh()
	}
	view.Frame()
}

func TestRequestControlCountdown(t *testing.T) {
	view := render(t, nil)
	view.message(`{"type":"control-state","controllerName":"iPhone","connectedCount":2,"devices":[{"deviceId":"abc","deviceName":"iPhone"}]}`)
	if !view.HasText("当前由 iPhone 控制") || view.HasText("语音输入") {
		t.Fatal(view.Texts())
	}
	view.click("请求控制")
	if view.last().Type != "request-control" {
		t.Fatal(view.messages)
	}
	view.message(`{"type":"control-state","isRequester":true,"pendingRequest":{"remainingMs":3000,"totalMs":3000}}`)
	for _, seconds := range []int{3, 2, 1} {
		if !view.HasText(fmt.Sprintf("%d 秒后接管控制", seconds)) {
			t.Fatal(view.Texts())
		}
		view.Advance(time.Second)
	}
	if view.remote.hasControl() {
		t.Fatal("must wait for host confirmation")
	}
	view.click("等待电脑确认…（点击取消）")
	if view.last().Type != "cancel-control-request" {
		t.Fatal(view.messages)
	}
	view.message(`{"type":"control-state","isController":true,"pendingRequest":{"deviceName":"Pixel","remainingMs":2250}}`)
	if !view.HasText("Pixel 正在请求控制") || !slices.Contains(view.feedback, "success") {
		t.Fatal(view.Texts(), view.feedback)
	}
	view.click("立即让出")
	if view.last().Type != "yield-control" {
		t.Fatal(view.messages)
	}
	view.message(`{"type":"remote-error","code":"not_controller"}`)
	view.bounds("请求控制")
}

func TestCaptionsAndMute(t *testing.T) {
	view := render(t, nil)
	view.message(`{"type":"caption","phase":"listening","partialText":"听到了","sttModel":"Swift"}`)
	// Word-by-word pop queue reveals characters smoothly across frames.
	view.Advance(160 * time.Millisecond)
	if !view.HasText("听到了") {
		t.Fatal(view.Texts())
	}
	view.message(`{"type":"caption","phase":"polishing","polishedText":"你好","canSkipPolish":true,"aiModel":"Test"}`)
	view.Advance(120 * time.Millisecond)
	if !view.HasText("你好") {
		t.Fatal(view.Texts())
	}
	view.click("跳过润色")
	if view.last().Action != "skip-polish" {
		t.Fatal(view.messages)
	}
	view.message(`{"type":"caption","phase":"idle"}`)
	if view.HasText("跳过润色") {
		t.Fatal(view.Texts())
	}
	view.message(`{"type":"mute","muted":true}`)
	if !view.remote.muted || !*view.last().Muted {
		t.Fatal(view.messages)
	}
	view.click("解除静音")
	_, data := view.last().encode()
	if string(data) != `{"muted":false,"type":"mute-state"}` {
		t.Fatal(string(data))
	}
}

func TestBlackoutAndPreferences(t *testing.T) {
	view := render(t, nil)
	view.click("轻点说话")
	view.click("省电黑屏")
	bounds := view.bounds("轻触唤醒")
	if bounds.W < 390 || bounds.H < 844 || !view.remote.pendingStart || !view.remote.connected {
		t.Fatal(bounds)
	}
	view.click("轻触唤醒")
	view.click("设置")
	view.click("屏幕常亮 · 开")
	view.click("30 秒无操作自动黑屏 · 关")
	view.click("触感反馈 · 开")
	view.click("返回")
	view.Advance(31 * time.Second)
	view.bounds("轻触唤醒")
	prefs := view.remote.prefs
	data, _ := json.Marshal(prefs)
	if prefs.KeepScreenOn || !prefs.KeepAlive || prefs.HapticsEnabled || decodePreferences(data) != prefs {
		t.Fatal(string(data))
	}
	if decodePreferences([]byte(`{"theme":"unknown"}`)) != decodePreferences(nil) {
		t.Fatal("invalid defaults")
	}
	view.remote.prefs.KeepAlive = false
	view.remote.hide()
	if view.remote.pendingStart || !view.remote.connected {
		t.Fatal("background opt-out")
	}
}

func TestNativeTwoFingersWithoutCancel(t *testing.T) {
	view := render(t, nil)
	remote := view.remote
	center := view.bounds("触控板").Center()
	view.FingerDown(center)
	remote.twoFingers(remote.now(), point{2, 8}, false)
	view.FingerUp(center)
	view.tap(center)
	if remote.pad.down || view.last().Type != "s" {
		t.Fatal(view.messages)
	}
	remote.twoFingers(remote.now(), point{}, true)
	view.Advance(350 * time.Millisecond)
	if len(view.messages) != 2 || view.last().Button != "right" {
		t.Fatal(view.messages)
	}
	view.tap(center)
	view.Advance(350 * time.Millisecond)
	if view.last().Button != "left" {
		t.Fatal(view.messages)
	}
}

func TestPowerFollowsSessionNotBlackout(t *testing.T) {
	view := render(t, nil)
	remote := view.remote
	remote.power = make(chan powerState, 1)
	remote.syncPower()
	remote.hide()
	remote.black()
	if state := <-remote.power; !state.alive || !state.callKit || !state.screen {
		t.Fatal(state)
	}
	remote.prefs.KeepScreenOn = false
	remote.prefs.CallKitKeepAlive = false
	remote.info.HostName = "elo.local"
	remote.syncPower()
	if state := <-remote.power; !state.alive || state.callKit || state.screen || state.host != "elo.local" {
		t.Fatal(state)
	}
	// Background connection options live in settings.
	view.Frame()
	view.click("轻触唤醒")
	view.click("设置")
	view.click("通过通话保持连接 · 关")
	if !remote.prefs.CallKitKeepAlive {
		t.Fatal("expected settings toggle to enable CallKitKeepAlive")
	}
	if state := <-remote.power; !state.alive || !state.callKit {
		t.Fatal(state)
	}
	remote.disconnect()
	if state := <-remote.power; state.alive || state.callKit || state.screen {
		t.Fatal(state)
	}
}

func TestHostInfoDoesNotSyncPowerOutsideIOS(t *testing.T) {
	prefs := preferences{KeepAlive: true, CallKitKeepAlive: true}
	if !shouldSyncPowerOnHostInfo("ios", prefs) {
		t.Fatal("expected ios with KeepAlive && CallKitKeepAlive to sync power on host-info")
	}
	if shouldSyncPowerOnHostInfo("ios", preferences{KeepAlive: true, CallKitKeepAlive: false}) {
		t.Fatal("expected ios with CallKitKeepAlive=false not to sync power on host-info")
	}
	if shouldSyncPowerOnHostInfo("ios", preferences{KeepAlive: false, CallKitKeepAlive: true}) {
		t.Fatal("expected ios with KeepAlive=false not to sync power on host-info")
	}
	for _, goos := range []string{"android", "darwin", "linux", "windows"} {
		if shouldSyncPowerOnHostInfo(goos, prefs) {
			t.Fatalf("expected %s not to sync power on host-info", goos)
		}
	}

	view := render(t, nil)
	remote := view.remote
	remote.prefs.KeepAlive = true
	remote.prefs.CallKitKeepAlive = true
	remote.power = make(chan powerState, 1)
	for i := 0; i < 5; i++ {
		remote.receive(event{
			Type:         "host-info",
			HostName:     "Studio Mac.local",
			HostOS:       "darwin",
			ConnectedIP:  "192.168.50.50",
			ScreenWidth:  float64(1920 + i*10),
			ScreenHeight: 1080,
		})
	}
	select {
	case state := <-remote.power:
		t.Fatalf("unexpected power sync on host-info outside ios: %+v", state)
	default:
	}
}

func TestFileResultMatchesTransfer(t *testing.T) {
	view := render(t, nil)
	view.click("展开键盘")
	view.click("传图或文件")
	view.bounds("相册")
	view.bounds("文件")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	view.remote.transferID, view.remote.stopTransfer = "new", cancel
	view.message(`{"type":"file-result","id":"old","ok":true}`)
	if ctx.Err() != nil {
		t.Fatal("stale result canceled transfer")
	}
	view.message(`{"type":"file-result","id":"new","ok":true}`)
	if ctx.Err() == nil || !view.HasText("已发送到电脑") {
		t.Fatal(view.Texts())
	}

	// Native drag-and-drop hover shows prominent drop banner and guards disconnected/standby states cleanly.
	view.remote.dropHover = true
	view.remote.refresh()
	view.Frame()
	if !view.HasText("松手发送到电脑输入框") {
		t.Fatalf("expected drop overlay text, got %v", view.Texts())
	}
	view.remote.dropHover = false

	// Dropping a file while not holding control rejects cleanly and removes temp staged file.
	tmpDir := t.TempDir()
	staged := tmpDir + "/screenshot.png"
	if err := os.WriteFile(staged, []byte("pngdata"), 0o600); err != nil {
		t.Fatal(err)
	}
	view.remote.control = event{Type: "control-state", IsController: false}
	view.remote.handleDroppedFile(droppedEntry{Path: staged, Name: "screenshot.png"})
	if _, err := os.Stat(staged); !os.IsNotExist(err) {
		t.Fatalf("expected staged temp file removed on standby rejection, err=%v", err)
	}
	if view.remote.status != "当前未持有控制权，请先点击请求控制" {
		t.Fatalf("unexpected standby status: %q", view.remote.status)
	}
}

type fileSink struct {
	frames []string
	chunks []int
	bytes.Buffer
}

func (sink *fileSink) BufferedAmount() uint64 { return 0 }
func (sink *fileSink) Send(data []byte) error {
	sink.chunks = append(sink.chunks, len(data))
	_, err := sink.Write(data)
	return err
}
func (sink *fileSink) SendText(data string) error {
	sink.frames = append(sink.frames, data)
	return nil
}

func TestFileProtocol(t *testing.T) {
	sink := new(fileSink)
	data := bytes.Repeat([]byte{42}, 131075)
	if err := sendFile(t.Context(), sink, "test", "图.png", data); err != nil {
		t.Fatal(err)
	}
	var start struct {
		Type, ID, Name, MIME, SHA256 string
		Size                         int
	}
	if len(sink.frames) != 2 || json.Unmarshal([]byte(sink.frames[0]), &start) != nil || start.Type != "file-start" || start.ID != "test" || start.Name != "图.png" || start.MIME != "image/png" || start.Size != len(data) || start.SHA256 != fmt.Sprintf("%x", sha256.Sum256(data)) || sink.frames[1] != `{"id":"test","type":"file-end"}` {
		t.Fatal(sink.frames)
	}
	if !slices.Equal(sink.chunks, []int{65536, 65536, 3}) || !bytes.Equal(sink.Bytes(), data) {
		t.Fatal(sink.chunks)
	}
	if sendFile(t.Context(), sink, "test", "empty", nil) != errFileSize {
		t.Fatal("empty file accepted")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if sendFile(ctx, sink, "test", "image", data) != context.Canceled {
		t.Fatal("canceled transfer sent")
	}
}

func TestBackspaceHoldRepeat(t *testing.T) {
	var sent []command
	remote := newApp(silentHaptics{}, func(msg command) bool { sent = append(sent, msg); return true })
	now := time.Unix(2000, 0)
	remote.now = func() time.Time { return now }
	remote.connected = true

	// Press fires immediately once, then waits 380ms before repeating.
	remote.pressBackspace(now)
	if len(sent) != 1 || sent[0].Type != "key" || sent[0].Key != "backspace" {
		t.Fatalf("expected immediate backspace on press, got %+v", sent)
	}
	for _, dt := range []time.Duration{100 * time.Millisecond, 200 * time.Millisecond, 370 * time.Millisecond} {
		if fired, _ := remote.backspace.step(now.Add(dt)); fired {
			t.Fatalf("repeated too early at %s", dt)
		}
	}

	// Stage 1 (85ms), Stage 2 (50ms after 900ms), Stage 3 (32ms after 2000ms).
	cur := now.Add(380 * time.Millisecond)
	if fired, count := remote.backspace.step(cur); !fired || count != 2 {
		t.Fatalf("expected first repeat at 380ms, got fired=%v count=%d", fired, count)
	}
	remote.sendRepeatKey(remote.backspace.key, remote.backspace.mods, 2)
	if fired, _ := remote.backspace.step(cur.Add(60 * time.Millisecond)); fired {
		t.Fatal("stage 1 interval should be 85ms")
	}
	cur = cur.Add(85 * time.Millisecond)
	if fired, count := remote.backspace.step(cur); !fired || count != 3 {
		t.Fatalf("expected stage 1 repeat at +85ms, got fired=%v count=%d", fired, count)
	}
	remote.sendRepeatKey(remote.backspace.key, remote.backspace.mods, 3)

	// Advance into stage 2 (>900ms after repeat start) and stage 3 (>2000ms).
	stage2 := now.Add(380*time.Millisecond + 950*time.Millisecond)
	if fired, _ := remote.backspace.step(stage2); !fired {
		t.Fatal("expected repeat in stage 2")
	}
	if fired, _ := remote.backspace.step(stage2.Add(40 * time.Millisecond)); fired {
		t.Fatal("stage 2 interval should be 50ms")
	}
	if fired, _ := remote.backspace.step(stage2.Add(50 * time.Millisecond)); !fired {
		t.Fatal("expected stage 2 repeat at +50ms")
	}

	stage3 := now.Add(380*time.Millisecond + 2100*time.Millisecond)
	if fired, _ := remote.backspace.step(stage3); !fired {
		t.Fatal("expected repeat in stage 3")
	}
	if fired, _ := remote.backspace.step(stage3.Add(32 * time.Millisecond)); !fired {
		t.Fatal("expected stage 3 repeat at +32ms")
	}

	// Delete word (opt+backspace) and forward delete also support hold-to-repeat.
	remote.pressRepeatKey(stage3, "del-word", "backspace", "opt")
	if last := sent[len(sent)-1]; last.Key != "backspace" || !slices.Equal(last.Modifiers, []string{"opt"}) {
		t.Fatalf("expected opt+backspace, got %+v", last)
	}

	// Losing control stops repeating immediately.
	remote.updateControl(event{Type: "control-state", IsController: false}, stage3)
	if remote.backspace.active {
		t.Fatal("losing control must stop backspace repeat")
	}
	if fired, _ := remote.backspace.step(stage3.Add(time.Second)); fired {
		t.Fatal("released repeater must not fire")
	}

	// Quick-tapping ⌫ sends backspace without opening delete subrow; holding >=320ms opens it WITHOUT firing backspace.
	view := render(t, nil)
	view.click("⌫")
	if view.remote.tools != "" || view.last().Key != "backspace" {
		t.Fatalf("quick tap ⌫ should send backspace without opening subrow: tools=%q msg=%+v", view.remote.tools, view.last())
	}
	countBefore := len(view.messages)
	bkPos := view.bounds("⌫").Center()
	view.FingerDown(bkPos)
	view.Advance(toolbarHoldDelay + 20*time.Millisecond)
	view.FingerUp(bkPos)
	view.Frame()
	if view.remote.tools != "删除" || len(view.messages) != countBefore || !view.HasText("⌥⌫") || !view.HasText("⌘⌫") || !view.HasText("⌦") || !view.HasText("清空") {
		t.Fatalf("expected hold ⌫ to open delete subrow without firing backspace: tools=%q msgs=%d->%d texts=%v", view.remote.tools, countBefore, len(view.messages), view.Texts())
	}
	view.click("清空")
	if n := len(view.messages); n < 2 || view.messages[n-2].Key != "a" || view.messages[n-1].Key != "backspace" {
		t.Fatalf("expected cmd+a then backspace for 清空, got %+v", view.messages)
	}
	// Primary row stays visible and close button dismisses sub-row cleanly.
	view.bounds("导航")
	view.bounds("⌫")
	view.click("关闭")
	if view.remote.tools != "" || view.HasText("⌥⌫") {
		t.Fatalf("expected delete bar closed, tools=%q texts=%v", view.remote.tools, view.Texts())
	}
}

func TestMobileWebParityAppsModifiersAndAutoCollapse(t *testing.T) {
	view := render(t, func(remote *app) {
		remote.pad.apps = []application{
			{PID: 101, BundleID: "com.apple.Safari", Name: "Safari", Active: true},
			{PID: 202, BundleID: "com.microsoft.VSCode", Name: "VS Code"},
		}
	})

	// Quick apps bar activates target app with one tap.
	view.click("VS Code")
	if view.last().Type != "activate-app" || view.last().PID != 202 {
		t.Fatalf("expected activate-app PID=202, got %+v", view.last())
	}

	// Virtual keyboard supports single-tap once modifier (auto-consumed) and double-tap locked modifier.
	view.click("展开键盘")
	view.click("⌘")
	if view.remote.modifierState("cmd") != "once" {
		t.Fatalf("expected cmd=once after single tap, got %q", view.remote.modifierState("cmd"))
	}
	if last := view.last(); last.Type != "modifiers" || !slices.Equal(last.Modifiers, []string{"cmd"}) {
		t.Fatalf("expected immediate modifiers sync [cmd], got %+v", last)
	}
	view.click("文字")
	view.Type("K")
	view.Frame()
	if n := len(view.messages); n < 2 ||
		view.messages[n-2].Type != "key" || view.messages[n-2].Key != "k" || !slices.Equal(view.messages[n-2].Modifiers, []string{"cmd"}) ||
		view.messages[n-1].Type != "modifiers" || len(view.messages[n-1].Modifiers) != 0 {
		t.Fatalf("expected cmd+k followed by modifiers release [], got %+v", view.messages)
	}
	if len(view.remote.activeModifiers()) != 0 {
		t.Fatalf("expected once modifier auto-consumed after combo, got %v", view.remote.activeModifiers())
	}

	// Double-tap locks modifier across multiple nav keys (e.g. ⇧← twice), then third tap unlocks.
	view.click("⇧")
	view.Advance(120 * time.Millisecond)
	view.click("⇧")
	if view.remote.modifierState("shift") != "locked" {
		t.Fatalf("expected shift=locked after double tap, got %q", view.remote.modifierState("shift"))
	}
	if last := view.last(); last.Type != "modifiers" || !slices.Equal(last.Modifiers, []string{"shift"}) {
		t.Fatalf("expected modifiers sync [shift], got %+v", last)
	}
	view.click("←")
	if last := view.last(); last.Type != "key" || last.Key != "left" || !slices.Equal(last.Modifiers, []string{"shift"}) {
		t.Fatalf("expected shift+left without releasing locked shift, got %+v", last)
	}
	if view.remote.modifierState("shift") != "locked" {
		t.Fatalf("locked modifier must persist after sending key")
	}
	view.click("⇧")
	if view.remote.modifierState("shift") != "" {
		t.Fatalf("expected shift unlocked on next tap, got %q", view.remote.modifierState("shift"))
	}
	if last := view.last(); last.Type != "modifiers" || len(last.Modifiers) != 0 {
		t.Fatalf("expected modifiers release [] on unlock, got %+v", last)
	}

	// Caption listening phase offers stop, not quick-commit. Idle still clears recording.
	view.message(`{"type":"caption","phase":"listening","partialText":"测试字幕","sttModel":"Swift"}`)
	if view.HasText("立即上屏") || view.HasText("⚡立即上屏") {
		t.Fatal("listening caption should not offer quick commit")
	}
	view.click("停止听写")
	if view.last().Type != "dictation" || view.last().Action != "stop" {
		t.Fatalf("expected dictation stop, got %+v", view.last())
	}
	view.message(`{"type":"caption","phase":"idle"}`)
	if view.remote.voiceControls().recording || view.remote.pendingStop {
		t.Fatal("expected recording cleared when caption transitions from active to idle")
	}

	view.click("切换语音")
	// Long-pressing ⌫ opens delete sub-bar without accidentally firing backspace on release.
	bkPos := view.bounds("⌫").Center()
	msgsBefore := len(view.messages)
	view.FingerDown(bkPos)
	view.Advance(toolbarHoldDelay + 20*time.Millisecond)
	view.Frame()
	if view.remote.tools != "删除" {
		t.Fatalf("expected hold ⌫ to open 删除, tools=%q", view.remote.tools)
	}
	view.FingerUp(bkPos)
	view.Frame()
	if len(view.messages) != msgsBefore {
		t.Fatalf("long press ⌫ release must not fire backspace: before=%d after=%d msgs=%+v", msgsBefore, len(view.messages), view.messages)
	}
	// Repeat still works on ⌥⌫ inside the delete sub-row.
	wordPos := view.bounds("⌥⌫").Center()
	view.FingerDown(wordPos)
	view.Advance(keyRepeatDelay + time.Millisecond)
	view.FingerUp(wordPos)
	view.Frame()
	if view.remote.backspace.active {
		t.Fatal("expected repeater released on FingerUp")
	}

	// Touching the trackpad auto-collapses any open secondary tool tray.
	view.click("导航")
	if view.remote.tools != "导航" {
		t.Fatalf("expected 导航 tray open, got %q", view.remote.tools)
	}
	center := view.bounds("触控板").Center()
	view.FingerDown(center)
	view.Frame()
	view.FingerUp(center)
	if view.remote.tools != "" {
		t.Fatalf("expected trackpad touch to auto-collapse open tray, got %q", view.remote.tools)
	}
}

func TestMicFramesFollowSessionNotReadiness(t *testing.T) {
	remote := &app{window: new(mygo.Window), connected: true, peer: new(client), micAuthorized: true, micCancel: func() {}, micReason: "interrupted"}
	if !remote.acceptPCM() {
		t.Fatal("resumed audio blocked by stale ready=false")
	}
	for name, change := range map[string]func(*app){
		"permission pending": func(a *app) { a.micAuthorized = false },
		"muted":              func(a *app) { a.muted = true },
		"lost control":       func(a *app) { a.control.Type = "control-state" },
		"reconnecting":       func(a *app) { a.reconnecting = true },
		"disarmed":           func(a *app) { a.micCancel = nil },
		"hidden":             func(a *app) { a.backgrounded = true },
	} {
		t.Run(name, func(t *testing.T) {
			a := *remote
			a.micLive = true
			change(&a)
			if a.acceptPCM() {
				t.Fatal("forwarded audio outside session")
			}
		})
	}
}

func TestMicCommandsStayOrderedAcrossRearm(t *testing.T) {
	remote := new(app)
	release := make(chan struct{})
	var got []string
	remote.queueMic(func() { <-release; got = append(got, "start") })
	remote.queueMic(func() { got = append(got, "stop") })
	remote.queueMic(func() { got = append(got, "restart") })
	close(release)
	select {
	case <-remote.micDone:
	case <-time.After(time.Second):
		t.Fatal("mic queue stuck")
	}
	if !slices.Equal(got, []string{"start", "stop", "restart"}) {
		t.Fatal(got)
	}
}

func TestVoiceWaitsForMicAndHonorsCancel(t *testing.T) {
	view := render(t, nil)
	a := view.remote
	a.window = new(mygo.Window)
	a.peer = new(client)
	a.micOpening = true
	a.micCancel = func() {}
	a.startVoice()
	if !a.starting || a.pendingStart || len(view.messages) != 0 {
		t.Fatal("started before permission")
	}
	a.stopVoice("cancel")
	a.micAuthorized, a.micLive = true, true
	a.resumeVoice()
	if len(view.messages) != 0 {
		t.Fatal("cancelled start resumed")
	}
	a.micLive = false
	a.startVoice()
	a.micLive = true
	a.resumeVoice()
	a.resumeVoice()
	if len(view.messages) != 1 || view.last().Action != "start" {
		t.Fatal(view.messages)
	}
}

func TestDesktopVoiceActions(t *testing.T) {
	for label, action := range map[string]string{"停止听写": "stop", "取消听写": "cancel"} {
		t.Run(action, func(t *testing.T) {
			v := render(t, nil)
			for range 2 {
				v.message(`{"type":"caption","phase":"listening"}`)
			}
			v.click(label)
			v.remote.stopVoice(action)
			if len(v.messages) != 1 || v.last().Type != "dictation" || v.last().Action != action {
				t.Fatal(v.messages)
			}
		})
	}
}

func TestPhoneStartDesktopFinish(t *testing.T) {
	for _, phase := range []string{"transcribing", "polishing", "injecting", "idle", "error", "done"} {
		t.Run(phase, func(t *testing.T) {
			v := render(t, nil)
			v.click("轻点说话")
			if isCaptionStreaming(phase) {
				v.message(`{"type":"caption","phase":"listening"}`)
			}
			v.remote.receive(event{Type: "caption", Phase: phase})
			v.Frame()
			if _, ok := v.Find("停止听写"); ok {
				t.Fatal("still recording", phase)
			}
			v.remote.startVoice()
			if isCaptionStreaming(phase) && len(v.messages) != 1 {
				t.Fatal(v.messages)
			}
			if !isCaptionStreaming(phase) && len(v.messages) != 2 {
				t.Fatal(v.messages)
			}
		})
	}
}

func TestDesktopVoiceDuringMicStartup(t *testing.T) {
	v := render(t, nil)
	a := v.remote
	a.starting = true
	v.message(`{"type":"caption","phase":"listening"}`)
	a.micLive = true
	a.resumeVoice()
	if a.starting || len(v.messages) != 0 {
		t.Fatal("late mic start", v.messages)
	}
	a.prefs.KeepAlive = false
	a.hide()
	a.updateControl(event{Type: "control-state"}, a.now())
	a.resetPeer()
	if len(v.messages) != 0 || a.caption.Phase != "" {
		t.Fatal(v.messages)
	}
}

func TestVoiceSendFailureAndRejection(t *testing.T) {
	v := render(t, nil)
	v.remote.pad.send = func(command) bool { return false }
	v.click("轻点说话")
	v.bounds("轻点说话")
	v.message(`{"type":"caption","phase":"listening"}`)
	v.click("停止听写")
	v.bounds("停止听写")
	v.remote.pad.send = v.recorder.send
	v.click("停止听写")
	v.message(`{"type":"caption","phase":"listening"}`)
	v.remote.stopVoice("stop")
	if len(v.messages) != 1 {
		t.Fatal(v.messages)
	}
	v.message(`{"type":"caption","phase":"listening","rejectedAction":"stop"}`)
	v.click("取消听写")
	if len(v.messages) != 2 || v.last().Action != "cancel" {
		t.Fatal(v.messages)
	}
}

func TestVoiceControlLossAndReconnect(t *testing.T) {
	v := render(t, nil)
	v.click("轻点说话")
	v.message(`{"type":"control-state","isController":false}`)
	v.message(`{"type":"caption","phase":"listening"}`)
	if v.remote.voiceControls() != (voiceView{}) || len(v.messages) != 1 {
		t.Fatal(v.messages)
	}
	v.message(`{"type":"control-state","isController":true}`)
	v.message(`{"type":"caption","phase":"listening"}`)
	v.bounds("停止听写")
	v.remote.resetPeer()
	if v.remote.voiceControls() != (voiceView{}) {
		t.Fatal("stale recording after reset")
	}
	for _, msg := range v.messages {
		if msg.Action == "cancel" {
			t.Fatal(v.messages)
		}
	}
}

func TestAppSwitchSessionLifecycleAndReset(t *testing.T) {
	record := new(recorder)
	remote := newApp(record, record.send)
	now := time.Unix(50_000, 0)
	remote.now = func() time.Time { return now }
	remote.connected = true
	remote.pad.size = point{390, 500}
	remote.pad.ensureSwitcher().keepaliveInterval = 20 * time.Millisecond

	// remote-state enables appSwitcher.
	remote.receive(event{Type: "remote-state", Enabled: true, Accessibility: true, AppSwitcher: true})
	if !remote.AppSwitcherSupported() || !remote.pad.SystemSwitcherSupported {
		t.Fatal("expected appSwitcher enabled from remote-state")
	}

	// Start system switch, then trigger two-finger gesture -> immediate cancel.
	remote.pad.press(point{150, 250}, now)
	remote.pad.hold(now.Add(360 * time.Millisecond))
	if !remote.SystemSwitcherActive() {
		t.Fatal("expected system switcher active")
	}
	remote.twoFingers(now.Add(400*time.Millisecond), point{0, 10}, false)
	if remote.SystemSwitcherActive() {
		t.Fatal("twoFingers did not cancel system switcher")
	}
	msgs := record.snapshot()
	if !slices.ContainsFunc(msgs, func(c command) bool { return c.Type == "app-switch" && c.Action == "cancel" }) {
		t.Fatalf("expected app-switch cancel on twoFingers, got %+v", msgs)
	}

	// Start again, then hide() (background) -> immediate cancel.
	remote.pad.press(point{150, 250}, now.Add(time.Second))
	remote.pad.hold(now.Add(1360 * time.Millisecond))
	remote.hide()
	if remote.SystemSwitcherActive() || record.last().Type != "app-switch" || record.last().Action != "cancel" {
		t.Fatalf("hide did not cancel system switcher: active=%v last=%+v", remote.SystemSwitcherActive(), record.last())
	}

	// Start again, then lose control -> immediate cancel.
	remote.backgrounded = false
	remote.pad.press(point{150, 250}, now.Add(2*time.Second))
	remote.pad.hold(now.Add(2360 * time.Millisecond))
	remote.updateControl(event{Type: "control-state", IsController: false}, now.Add(2400*time.Millisecond))
	if remote.SystemSwitcherActive() || record.last().Type != "app-switch" || record.last().Action != "cancel" {
		t.Fatalf("control loss did not cancel system switcher: active=%v last=%+v", remote.SystemSwitcherActive(), record.last())
	}

	// Re-acquire control, start again, then resetPeer() -> immediate cancel and appSwitcher cleared!
	remote.updateControl(event{Type: "control-state", IsController: true}, now.Add(3*time.Second))
	remote.pad.press(point{150, 250}, now.Add(3*time.Second))
	remote.pad.hold(now.Add(3360 * time.Millisecond))
	remote.resetPeer()
	if remote.AppSwitcherSupported() || remote.pad.SystemSwitcherSupported || remote.SystemSwitcherActive() {
		t.Fatalf("resetPeer did not clear appSwitcher state: supported=%v active=%v", remote.AppSwitcherSupported(), remote.SystemSwitcherActive())
	}
	if record.last().Type != "app-switch" || record.last().Action != "cancel" {
		t.Fatalf("expected cancel sent during resetPeer, got %+v", record.last())
	}
}

func TestModifierSyncGuardReconcileAndTrackpadLinkage(t *testing.T) {
	// 1. Disconnected / standby / transport send failure must NEVER fake-highlight.
	view := render(t, nil)
	remote := view.remote

	remote.connected = false
	remote.tapModifier("cmd")
	if remote.modifierState("cmd") != "" || len(view.messages) != 0 {
		t.Fatalf("disconnected tap must not highlight or send: state=%q msgs=%+v", remote.modifierState("cmd"), view.messages)
	}

	remote.connected = true
	remote.control = event{Type: "control-state", IsController: false}
	remote.tapModifier("cmd")
	if remote.modifierState("cmd") != "" || len(view.messages) != 0 || remote.status == "" {
		t.Fatalf("standby tap must not highlight and should show control hint: state=%q status=%q msgs=%+v", remote.modifierState("cmd"), remote.status, view.messages)
	}

	remote.control = event{Type: "control-state", IsController: true}
	remote.status = ""
	remote.pad.send = func(command) bool { return false }
	remote.tapModifier("cmd")
	if remote.modifierState("cmd") != "" {
		t.Fatalf("send failure must roll back modifier highlight, got %q", remote.modifierState("cmd"))
	}
	remote.pad.send = view.recorder.send

	// 2. Authoritative reconciliation via modifiers-state event: preserve once, fill missing as locked, clear on [].
	remote.tapModifier("cmd")
	if last := view.last(); last.Type != "modifiers" || !slices.Equal(last.Modifiers, []string{"cmd"}) {
		t.Fatalf("expected immediate modifiers [cmd], got %+v", last)
	}
	view.message(`{"type":"modifiers-state","modifiers":["cmd","opt"]}`)
	if remote.modifierState("cmd") != "once" || remote.modifierState("opt") != "locked" {
		t.Fatalf("expected cmd=once opt=locked, got cmd=%q opt=%q", remote.modifierState("cmd"), remote.modifierState("opt"))
	}
	view.message(`{"type":"modifiers-state","modifiers":[]}`)
	if len(remote.activeModifiers()) != 0 {
		t.Fatalf("expected all modifiers cleared after modifiers-state [], got %v", remote.activeModifiers())
	}

	// 3. Trackpad click (left/right) and drag mouse-up consume once modifier & sync release [].
	view.messages = nil
	remote.tapModifier("cmd")
	center := view.bounds("触控板").Center()
	view.tap(center)
	view.Advance(370 * time.Millisecond)
	if n := len(view.messages); n < 3 ||
		view.messages[0].Type != "modifiers" || !slices.Equal(view.messages[0].Modifiers, []string{"cmd"}) ||
		view.messages[1].Type != "mouse-click" || view.messages[1].Button != "left" ||
		view.messages[2].Type != "modifiers" || len(view.messages[2].Modifiers) != 0 {
		t.Fatalf("expected modifiers[cmd] -> mouse-click -> modifiers[], got %+v", view.messages)
	}
	if remote.modifierState("cmd") != "" {
		t.Fatalf("expected once modifier consumed after left click, got %q", remote.modifierState("cmd"))
	}

	// Right click consumes once modifier.
	view.messages = nil
	remote.tapModifier("cmd")
	remote.twoFingers(remote.now(), point{}, true)
	if n := len(view.messages); n < 3 ||
		view.messages[1].Type != "mouse-click" || view.messages[1].Button != "right" ||
		view.messages[2].Type != "modifiers" || len(view.messages[2].Modifiers) != 0 {
		t.Fatalf("expected right click to consume once modifier, got %+v", view.messages)
	}

	// Drag keeps once modifier held through mouse-down & move, then releases on mouse-up.
	view.Advance(220 * time.Millisecond)
	view.messages = nil
	remote.tapModifier("opt")
	pos := view.bounds("触控板").Center()
	view.tap(pos)
	view.FingerDown(pos)
	view.Advance(190 * time.Millisecond)
	if !remote.pad.dragging {
		t.Fatal("expected drag to be active")
	}
	if remote.modifierState("opt") != "once" {
		t.Fatalf("opt must stay held while dragging, got %q", remote.modifierState("opt"))
	}
	pos.Y += 40
	view.FingerMove(pos)
	view.FingerUp(pos)
	if remote.modifierState("opt") != "" {
		t.Fatalf("expected opt consumed after mouse-up, got %q", remote.modifierState("opt"))
	}
	if last := view.last(); last.Type != "modifiers" || len(last.Modifiers) != 0 {
		t.Fatalf("expected modifiers release [] after mouse-up, got %+v", view.messages)
	}

	// 4. Locked modifier persists across multiple clicks until unlocked.
	view.messages = nil
	remote.tapModifier("cmd")
	view.Advance(100 * time.Millisecond)
	remote.tapModifier("cmd")
	if remote.modifierState("cmd") != "locked" {
		t.Fatalf("expected cmd locked, got %q", remote.modifierState("cmd"))
	}
	view.messages = nil
	view.tap(center)
	view.Advance(370 * time.Millisecond)
	view.tap(center)
	view.Advance(370 * time.Millisecond)
	if remote.modifierState("cmd") != "locked" {
		t.Fatalf("locked cmd must survive multiple clicks, got %q", remote.modifierState("cmd"))
	}
	for _, m := range view.messages {
		if m.Type == "modifiers" {
			t.Fatalf("locked cmd must not release during clicks, got %+v", view.messages)
		}
	}
	remote.tapModifier("cmd")
	if remote.modifierState("cmd") != "" || view.last().Type != "modifiers" || len(view.last().Modifiers) != 0 {
		t.Fatalf("expected unlock to clear and send [], state=%q last=%+v", remote.modifierState("cmd"), view.last())
	}

	// 5. Background hide releases held modifiers; control loss clears locally without sending.
	view.messages = nil
	remote.tapModifier("cmd")
	remote.hide()
	if len(remote.activeModifiers()) != 0 || view.last().Type != "modifiers" || len(view.last().Modifiers) != 0 {
		t.Fatalf("hide must release modifiers on host, active=%v msgs=%+v", remote.activeModifiers(), view.messages)
	}
	remote.backgrounded = false
	remote.tapModifier("shift")
	view.messages = nil
	remote.updateControl(event{Type: "control-state", IsController: false}, remote.now())
	if len(remote.activeModifiers()) != 0 || len(view.messages) != 0 {
		t.Fatalf("control loss must clear local modifiers without sending, active=%v msgs=%+v", remote.activeModifiers(), view.messages)
	}

	// 6. Voice 5th key Command cleanly toggles desktop cmd without opening 命令 subrow;
	// if 命令 subrow is already open (via long-press), tapVoiceCommandKey closes it without arming cmd.
	remote.connected = true
	remote.backgrounded = false
	remote.control = event{Type: "control-state", IsController: true}
	view.messages = nil
	remote.tapVoiceCommandKey()
	if remote.modifierState("cmd") != "once" || remote.tools != "" {
		t.Fatalf("expected cmd=once without opening 命令 subrow, got cmd=%q tools=%q", remote.modifierState("cmd"), remote.tools)
	}
	view.tap(center)
	view.Advance(370 * time.Millisecond)
	if remote.modifierState("cmd") != "" || remote.tools != "" {
		t.Fatalf("trackpad click consuming once cmd must clear cmd: cmd=%q tools=%q", remote.modifierState("cmd"), remote.tools)
	}
	remote.tapVoiceCommandKey()
	view.Advance(100 * time.Millisecond)
	remote.tapVoiceCommandKey()
	if remote.modifierState("cmd") != "locked" || remote.tools != "" {
		t.Fatalf("expected cmd=locked without opening 命令 subrow, got cmd=%q tools=%q", remote.modifierState("cmd"), remote.tools)
	}
	remote.releaseModifiersOnBackground()
	if remote.modifierState("cmd") != "" || remote.tools != "" {
		t.Fatalf("background release must clear locked cmd: cmd=%q tools=%q", remote.modifierState("cmd"), remote.tools)
	}
	remote.backgrounded = false
	remote.setTools("命令")
	// Unchanged empty modifiers-state [] must not dismiss a long-pressed 命令 subrow when cmd is already off.
	view.message(`{"type":"modifiers-state","modifiers":[]}`)
	if remote.tools != "命令" {
		t.Fatalf("noop modifiers-state [] must not dismiss long-pressed 命令 subrow: tools=%q", remote.tools)
	}
	// Tapping ⌘ while 命令 subrow is open closes it cleanly without arming cmd.
	view.messages = nil
	remote.tapVoiceCommandKey()
	if remote.tools != "" || remote.modifierState("cmd") != "" || len(view.messages) != 0 {
		t.Fatalf("tapVoiceCommandKey while 命令 open must close without arming cmd: tools=%q cmd=%q msgs=%+v", remote.tools, remote.modifierState("cmd"), view.messages)
	}
}

func TestModifierLeaseKeepaliveBackgroundAndIdleFallback(t *testing.T) {
	record := new(recorder)
	remote := newApp(record, record.send)
	now := time.Unix(60_000, 0)
	remote.now = func() time.Time { return now }
	remote.connected = true
	remote.modLease.keepaliveInterval = 15 * time.Millisecond
	remote.modLease.onceIdleTimeout = 70 * time.Millisecond
	remote.modLease.lockedIdleTimeout = 130 * time.Millisecond
	t.Cleanup(remote.stopModifierLease)

	countType := func(kind string) int {
		n := 0
		for _, msg := range record.snapshot() {
			if msg.Type == kind {
				n++
			}
		}
		return n
	}
	waitUntil := func(timeout time.Duration, pred func() bool) bool {
		deadline := time.Now().Add(timeout)
		for time.Now().Before(deadline) {
			if pred() {
				return true
			}
			time.Sleep(5 * time.Millisecond)
		}
		return pred()
	}

	// 1. Tap once sends mode="once", lease=true and emits periodic modifiers-keepalive.
	remote.tapModifier("cmd")
	msgs := record.snapshot()
	if len(msgs) == 0 || msgs[0].Type != "modifiers" || !slices.Equal(msgs[0].Modifiers, []string{"cmd"}) || msgs[0].Mode != "once" || !msgs[0].Lease {
		t.Fatalf("expected initial modifiers once+lease, got %+v", msgs)
	}
	if !waitUntil(120*time.Millisecond, func() bool { return countType("modifiers-keepalive") >= 2 }) {
		t.Fatalf("expected periodic modifiers-keepalive ticks, got %+v", record.snapshot())
	}

	// 2. Background release immediately sends modifiers:[], clears state, and stops keepalive.
	remote.releaseModifiersOnBackground()
	if !remote.backgrounded || len(remote.activeModifiers()) != 0 {
		t.Fatalf("expected backgrounded and cleared modifiers, bg=%v active=%v", remote.backgrounded, remote.activeModifiers())
	}
	last := record.last()
	if last.Type != "modifiers" || len(last.Modifiers) != 0 || last.Mode != "" || last.Lease {
		t.Fatalf("expected immediate empty modifiers release on background, got %+v", last)
	}
	countAfterBg := len(record.snapshot())
	time.Sleep(50 * time.Millisecond)
	if got := len(record.snapshot()); got != countAfterBg {
		t.Fatalf("keepalive must stop after background release: before=%d after=%d msgs=%+v", countAfterBg, got, record.snapshot())
	}
	// Idempotent second background call sends nothing extra.
	remote.releaseModifiersOnBackground()
	if got := len(record.snapshot()); got != countAfterBg {
		t.Fatalf("duplicate background release must be a no-op: before=%d after=%d", countAfterBg, got)
	}

	// 3. Local once idle fallback expires even while keepalives keep firing.
	remote.backgrounded = false
	record.mu.Lock()
	record.messages = nil
	record.mu.Unlock()
	remote.tapModifier("opt")
	if !waitUntil(300*time.Millisecond, func() bool {
		return len(remote.activeModifiers()) == 0 && record.last().Type == "modifiers" && len(record.last().Modifiers) == 0
	}) {
		t.Fatalf("expected once idle fallback to clear modifiers and send release, active=%v msgs=%+v", remote.activeModifiers(), record.snapshot())
	}
	if countType("modifiers-keepalive") == 0 {
		t.Fatalf("expected keepalive ticks before idle expiry, got %+v", record.snapshot())
	}
	countAfterExpire := len(record.snapshot())
	time.Sleep(50 * time.Millisecond)
	if got := len(record.snapshot()); got != countAfterExpire {
		t.Fatalf("keepalive must stop after idle expiry: before=%d after=%d", countAfterExpire, got)
	}

	// 4. Locked modifier attaches mode="locked", lease=true; input activity refreshes idle timer; stopping activity lets it expire.
	record.mu.Lock()
	record.messages = nil
	record.mu.Unlock()
	remote.tapModifier("shift")
	now = now.Add(100 * time.Millisecond)
	remote.tapModifier("shift")
	if remote.modifiersMode() != "locked" {
		t.Fatalf("expected locked mode, got %q", remote.modifiersMode())
	}
	var lockedCmd command
	for _, msg := range record.snapshot() {
		if msg.Type == "modifiers" && msg.Mode == "locked" {
			lockedCmd = msg
		}
	}
	if !slices.Equal(lockedCmd.Modifiers, []string{"shift"}) || !lockedCmd.Lease {
		t.Fatalf("expected modifiers locked+lease command, got %+v", record.snapshot())
	}
	// Feed mouse/key activity every 35ms for >175ms (> 130ms lockedIdleTimeout) so idle keeps resetting.
	for i := range 5 {
		time.Sleep(35 * time.Millisecond)
		if i%2 == 0 {
			remote.pad.send(command{Type: "m", DX: 2, DY: 0})
		} else {
			remote.pad.send(command{Type: "key", Key: "left", Modifiers: []string{"shift"}})
		}
		if remote.modifierState("shift") != "locked" {
			t.Fatalf("locked modifier expired prematurely during active input at step %d", i)
		}
	}
	// Stop activity and verify locked idle fallback expires cleanly.
	if !waitUntil(400*time.Millisecond, func() bool {
		return len(remote.activeModifiers()) == 0 && record.last().Type == "modifiers" && len(record.last().Modifiers) == 0
	}) {
		t.Fatalf("expected locked idle fallback to expire after inactivity, active=%v msgs=%+v", remote.activeModifiers(), record.snapshot())
	}

	// 5. Desktop modifiers-state:[], control loss, and resetPeer each stop timers cleanly.
	for _, tc := range []struct {
		name string
		stop func()
	}{
		{"modifiers-state empty", func() { remote.applyRemoteModifiersState(nil) }},
		{"control loss", func() { remote.updateControl(event{Type: "control-state", IsController: false}, now) }},
		{"resetPeer", func() { remote.resetPeer() }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			remote.connected = true
			remote.backgrounded = false
			remote.control = event{Type: "control-state", IsController: true}
			record.mu.Lock()
			record.messages = nil
			record.mu.Unlock()
			remote.tapModifier("cmd")
			if !waitUntil(100*time.Millisecond, func() bool { return countType("modifiers-keepalive") >= 1 }) {
				t.Fatalf("expected keepalive before %s", tc.name)
			}
			tc.stop()
			if len(remote.activeModifiers()) != 0 {
				t.Fatalf("expected modifiers cleared on %s", tc.name)
			}
			nAfter := len(record.snapshot())
			time.Sleep(50 * time.Millisecond)
			if got := len(record.snapshot()); got != nAfter {
				t.Fatalf("timers leaked after %s: before=%d after=%d", tc.name, nAfter, got)
			}
		})
	}
}

func TestRemoteStateDragOptionsAndThreeFingerSession(t *testing.T) {
	record := new(recorder)
	remote := newApp(record, record.send)
	now := time.Unix(90_000, 0)
	remote.now = func() time.Time { return now }
	remote.connected = true
	remote.pad.size = point{390, 500}

	// Legacy remote-state omitting drag flags keeps both enabled by default.
	remote.receive(event{Type: "remote-state", Enabled: true, Accessibility: true})
	if !remote.pad.threeFingerDragEnabled() || !remote.pad.doubleTapDragEnabled() {
		t.Fatal("legacy remote-state must default both drag options to true")
	}

	// Three-finger drag consumes once modifier on end and ignores stray twoFingers during drag/cooldown.
	remote.tapModifier("cmd")
	record.mu.Lock()
	record.messages = nil
	record.mu.Unlock()

	remote.threeFingers(now, "begin", point{})
	remote.twoFingers(now.Add(10*time.Millisecond), point{}, true) // stray right click must be ignored
	remote.threeFingers(now.Add(20*time.Millisecond), "move", point{16, 4})
	remote.threeFingers(now.Add(40*time.Millisecond), "end", point{})

	msgs := record.snapshot()
	if len(msgs) < 4 || msgs[0].Type != "mouse-down" || msgs[1].Type != "m" || msgs[2].Type != "mouse-up" || msgs[3].Type != "modifiers" || len(msgs[3].Modifiers) != 0 {
		t.Fatalf("unexpected three-finger + once modifier wire sequence: %+v", msgs)
	}
	if remote.modifierState("cmd") != "" {
		t.Fatalf("expected once modifier consumed after three-finger drag end, got %q", remote.modifierState("cmd"))
	}

	// Mid-drag disable via remote-state immediately emits mouse-up.
	f := false
	tr := true
	now = now.Add(time.Second)
	remote.threeFingers(now, "begin", point{})
	remote.receive(event{Type: "remote-state", Enabled: true, Accessibility: true, ThreeFingerDrag: &f, DoubleTapDrag: &tr})
	if remote.pad.threeFingerDragging || remote.pad.threeFingerDragEnabled() || record.last().Type != "mouse-up" {
		t.Fatalf("expected immediate mouse-up when remote-state disables threeFingerDrag: dragging=%v enabled=%v last=%+v",
			remote.pad.threeFingerDragging, remote.pad.threeFingerDragEnabled(), record.last())
	}

	// Re-enable, begin drag, then verify hide / control loss / cluster-switch / resetPeer each release left button cleanly.
	remote.receive(event{Type: "remote-state", Enabled: true, Accessibility: true, ThreeFingerDrag: &tr, DoubleTapDrag: &tr})
	for _, tc := range []struct {
		name  string
		breakFn func()
	}{
		{"hide", func() { remote.hide(); remote.backgrounded = false }},
		{"lose control", func() {
			remote.updateControl(event{Type: "control-state", IsController: false}, now)
			remote.updateControl(event{Type: "control-state", IsController: true}, now)
		}},
		{"cluster-switch", func() {
			remote.receive(event{Type: "cluster-switch", FromHostID: "a", ToHostID: "b", Edge: "right"})
		}},
		{"resetPeer", func() {
			remote.resetPeer()
			remote.connected = true
			remote.receive(event{Type: "remote-state", Enabled: true, Accessibility: true})
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			now = now.Add(time.Second)
			remote.threeFingers(now, "begin", point{})
			if !remote.pad.threeFingerDragging {
				t.Fatal("expected threeFingerDragging active")
			}
			tc.breakFn()
			if remote.pad.threeFingerDragging || remote.pad.dragging {
				t.Fatalf("%s left dragging stuck", tc.name)
			}
			if !slices.ContainsFunc(record.snapshot(), func(c command) bool { return c.Type == "mouse-up" && c.Button == "left" }) {
				t.Fatalf("%s did not send mouse-up", tc.name)
			}
		})
	}
}

func TestVolumeKeyControlRoutingAndLifecycle(t *testing.T) {
	record := new(recorder)
	remote := newApp(record, record.send)
	now := time.Unix(95_000, 0)
	remote.now = func() time.Time { return now }

	var volumeStates []bool
	remote.setVolumeControlFn = func(enabled bool) {
		volumeStates = append(volumeStates, enabled)
	}

	// Disconnected -> blocked and stays disabled.
	if remote.handleVolumeKey("volume-up") {
		t.Fatal("volume key must not fire while disconnected")
	}

	// Connected + controller, but remoteEnabled still false -> blocked.
	remote.connected = true
	remote.syncVolumeControl()
	if remote.handleVolumeKey("volume-up") {
		t.Fatal("volume key must not fire when remoteEnabled is false")
	}
	if len(volumeStates) != 1 || volumeStates[0] {
		t.Fatalf("expected initial syncVolumeControl(false), got %v", volumeStates)
	}

	// remote-state enabled=true -> activates volume interception and routes volume-up/down to desktop wire vol-up/vol-down.
	remote.receive(event{Type: "remote-state", Enabled: true, Accessibility: true})
	if len(volumeStates) != 2 || !volumeStates[1] {
		t.Fatalf("expected syncVolumeControl(true) once connected+controller+remoteEnabled+foreground, got %v", volumeStates)
	}
	if !remote.handleVolumeKey("volume-up") || !remote.handleVolumeKey("volume-down") {
		t.Fatal("expected volume-up and volume-down handled when active")
	}
	msgs := record.snapshot()
	if len(msgs) != 2 || msgs[0].Type != "media" || msgs[0].Action != "vol-up" || msgs[1].Type != "media" || msgs[1].Action != "vol-down" {
		t.Fatalf("expected media vol-up/vol-down commands, got %+v", msgs)
	}
	if remote.lastActivity != now || len(record.feedback) != 2 || record.feedback[0] != "light" || record.feedback[1] != "light" {
		t.Fatalf("expected lastActivity refreshed and light haptics, activity=%v haptics=%v", remote.lastActivity, record.feedback)
	}

	// Unknown action is ignored safely.
	if remote.handleVolumeKey("unknown") {
		t.Fatal("unknown volume action must be rejected")
	}

	// Backgrounding immediately disables volume control and blocks keys.
	remote.hide()
	if volumeStates[len(volumeStates)-1] {
		t.Fatalf("background hide must call setVolumeControl(false), got %v", volumeStates)
	}
	if remote.handleVolumeKey("volume-up") {
		t.Fatal("volume key must be ignored while backgrounded")
	}

	// Returning to foreground re-enables volume control.
	remote.backgrounded = false
	remote.syncVolumeControl()
	if !volumeStates[len(volumeStates)-1] {
		t.Fatalf("foreground resume must re-enable volume control, got %v", volumeStates)
	}

	// Losing control immediately disables volume control and blocks keys.
	remote.updateControl(event{Type: "control-state", IsController: false}, now)
	if volumeStates[len(volumeStates)-1] {
		t.Fatalf("losing control must call setVolumeControl(false), got %v", volumeStates)
	}
	if remote.handleVolumeKey("volume-down") {
		t.Fatal("volume key must be ignored when not controller")
	}

	// Regaining control re-enables volume control; remote-state disabled turns it off.
	remote.updateControl(event{Type: "control-state", IsController: true}, now)
	if !volumeStates[len(volumeStates)-1] {
		t.Fatalf("regaining control must call setVolumeControl(true), got %v", volumeStates)
	}
	remote.receive(event{Type: "remote-state", Enabled: false, Accessibility: true})
	if volumeStates[len(volumeStates)-1] {
		t.Fatalf("remote-state enabled=false must call setVolumeControl(false), got %v", volumeStates)
	}

	// Disconnect disables volume control cleanly.
	remote.receive(event{Type: "remote-state", Enabled: true, Accessibility: true})
	if !volumeStates[len(volumeStates)-1] {
		t.Fatalf("expected re-enabled before disconnect, got %v", volumeStates)
	}
	remote.disconnect()
	if volumeStates[len(volumeStates)-1] {
		t.Fatalf("disconnect must call setVolumeControl(false), got %v", volumeStates)
	}
}

func TestVolumeHUDStateAndSessionReset(t *testing.T) {
	record := new(recorder)
	remote := newApp(record, record.send)
	now := time.Unix(98_000, 0)
	remote.now = func() time.Time { return now }
	remote.connected = true
	remote.receive(event{Type: "remote-state", Enabled: true, Accessibility: true})

	// 1. Hardware volume up shows HUD at 0ms in fallback mode and accumulates streak on consecutive presses.
	if !remote.handleVolumeKey("volume-up") {
		t.Fatal("expected volume-up handled")
	}
	if !remote.volumeHUD.visible || remote.volumeHUD.hasLevel || remote.volumeHUD.action != "vol-up" || remote.volumeHUD.streak != 1 || remote.volumeHUD.streakBadge() != "" {
		t.Fatalf("unexpected HUD after 1st vol-up: %+v", remote.volumeHUD)
	}
	now = now.Add(300 * time.Millisecond)
	if !remote.handleVolumeKey("volume-up") {
		t.Fatal("expected 2nd volume-up handled")
	}
	if remote.volumeHUD.streak != 2 || remote.volumeHUD.streakBadge() != "+2" {
		t.Fatalf("expected streak +2, got %+v", remote.volumeHUD)
	}

	// Switching direction resets streak to 1 and updates action immediately.
	now = now.Add(200 * time.Millisecond)
	if !remote.handleVolumeKey("volume-down") || !remote.handleVolumeKey("volume-down") {
		t.Fatal("expected volume-down handled")
	}
	if remote.volumeHUD.action != "vol-down" || remote.volumeHUD.streak != 2 || remote.volumeHUD.streakBadge() != "-2" {
		t.Fatalf("expected streak -2 after 2x vol-down, got %+v", remote.volumeHUD)
	}

	// Quick toolbar mute triggers fallback mute HUD.
	now = now.Add(100 * time.Millisecond)
	if !remote.triggerVolumeMedia("mute") {
		t.Fatal("expected quick toolbar mute handled")
	}
	if remote.volumeHUD.action != "mute" || remote.volumeHUD.fallbackText() != "电脑已静音" || remote.volumeHUD.iconKind() != "vol-mute" {
		t.Fatalf("unexpected mute HUD state: %+v", remote.volumeHUD)
	}

	// 2. Receiving desktop volume-state switches to real percentage mode with clamping.
	lvl := 0.624
	remote.receive(event{Type: "volume-state", VolumeLevel: &lvl, Muted: false})
	if !remote.volumeHUD.visible || !remote.volumeHUD.hasLevel || remote.volumeHUD.percent() != 62 || remote.volumeHUD.percentText() != "62%" || remote.volumeHUD.iconKind() != "vol-up" {
		t.Fatalf("unexpected volume-state HUD: %+v", remote.volumeHUD)
	}
	// NaN level is ignored safely without corrupting cached state.
	nan := math.NaN()
	remote.receive(event{Type: "volume-state", VolumeLevel: &nan, Muted: true})
	if remote.volumeHUD.percent() != 62 || remote.volumeHUD.muted {
		t.Fatalf("NaN volume-state corrupted HUD: %+v", remote.volumeHUD)
	}

	// 3. Auto-hide at 1.2s; stepping before deadline keeps it visible, stepping at >=1.2s hides it.
	if _, more := remote.volumeHUD.step(now.Add(1100 * time.Millisecond)); !more || !remote.volumeHUD.visible {
		t.Fatalf("HUD hid too early at 1100ms: %+v", remote.volumeHUD)
	}
	if changed, more := remote.volumeHUD.step(now.Add(volumeHUDDuration)); !changed || more || remote.volumeHUD.visible {
		t.Fatalf("HUD must hide at 1.2s: changed=%v more=%v state=%+v", changed, more, remote.volumeHUD)
	}
	// Cached desktop volume level persists across hides within same session until disconnect/reset.
	if !remote.volumeHUD.hasLevel {
		t.Fatal("expected hasLevel preserved within active session after auto-hide")
	}

	// 4. Control loss, background hide, cluster-switch, remote-state disabled, and disconnect all clear HUD + cached level.
	for _, tc := range []struct {
		name  string
		reset func()
	}{
		{"control loss", func() {
			remote.updateControl(event{Type: "control-state", IsController: false}, now)
			remote.updateControl(event{Type: "control-state", IsController: true}, now)
		}},
		{"hide", func() {
			remote.hide()
			remote.backgrounded = false
		}},
		{"cluster-switch", func() {
			remote.receive(event{Type: "cluster-switch", FromHostID: "a", ToHostID: "b", Edge: "right"})
		}},
		{"remote-state disabled", func() {
			remote.receive(event{Type: "remote-state", Enabled: false, Accessibility: true})
			remote.receive(event{Type: "remote-state", Enabled: true, Accessibility: true})
		}},
		{"disconnect", func() {
			remote.disconnect()
			remote.connected = true
			remote.receive(event{Type: "remote-state", Enabled: true, Accessibility: true})
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v := 0.75
			remote.receive(event{Type: "volume-state", VolumeLevel: &v, Muted: false})
			if !remote.volumeHUD.visible || !remote.volumeHUD.hasLevel {
				t.Fatalf("expected active volume HUD before %s", tc.name)
			}
			tc.reset()
			if remote.volumeHUD.visible || remote.volumeHUD.hasLevel || remote.volumeHUD.streak != 0 {
				t.Fatalf("%s did not clear volume HUD: %+v", tc.name, remote.volumeHUD)
			}
		})
	}
}
