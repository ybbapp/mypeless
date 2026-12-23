package phonemic

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pion/webrtc/v4"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/native"
	"github.com/ybbapp/mypeless/internal/touchbar"
)

type fakeMirrorTouchBarRemote struct {
	fakeRemote
	mu   sync.Mutex
	apps []domain.RemoteAppInfo
	snap domain.InputMirrorSnapshot

	writeCalls chan domain.InputMirrorEdit
	writeErr   error
	readErr    error
}

func (f *fakeMirrorTouchBarRemote) ListRunningApps(context.Context) ([]domain.RemoteAppInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]domain.RemoteAppInfo, len(f.apps))
	copy(out, f.apps)
	return out, nil
}

func (f *fakeMirrorTouchBarRemote) setApps(apps []domain.RemoteAppInfo) {
	f.mu.Lock()
	f.apps = apps
	f.mu.Unlock()
}

func (f *fakeMirrorTouchBarRemote) ReadFocusedInput(context.Context) (domain.InputMirrorSnapshot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.readErr != nil {
		return domain.InputMirrorSnapshot{}, f.readErr
	}
	return f.snap, nil
}

func (f *fakeMirrorTouchBarRemote) WriteFocusedInput(_ context.Context, edit domain.InputMirrorEdit) (domain.InputMirrorSnapshot, error) {
	f.mu.Lock()
	err := f.writeErr
	if err == nil {
		f.snap.Active = true
		f.snap.Editable = true
		f.snap.Text = edit.Text
		f.snap.SelStart = edit.SelStart
		f.snap.SelEnd = edit.SelEnd
	}
	snap := f.snap
	f.mu.Unlock()
	if f.writeCalls != nil {
		select {
		case f.writeCalls <- edit:
		default:
		}
	}
	if err != nil {
		return domain.InputMirrorSnapshot{}, err
	}
	return snap, nil
}

type fakePasteboard struct {
	mu          sync.Mutex
	changeCount int
	text        string
	concealed   bool
	writes      chan string
}

func (pb *fakePasteboard) set(text string, concealed bool) int {
	pb.mu.Lock()
	defer pb.mu.Unlock()
	pb.changeCount++
	pb.text = text
	pb.concealed = concealed
	return pb.changeCount
}

func (pb *fakePasteboard) ops() clipboardOps {
	return clipboardOps{
		changeCount: func(context.Context) (int, error) {
			pb.mu.Lock()
			defer pb.mu.Unlock()
			return pb.changeCount, nil
		},
		read: func(context.Context) (native.ClipboardSnapshotMeta, error) {
			pb.mu.Lock()
			defer pb.mu.Unlock()
			if pb.concealed {
				return native.ClipboardSnapshotMeta{
					ChangeCount: pb.changeCount,
					Concealed:   true,
				}, nil
			}
			return native.ClipboardSnapshotMeta{
				ChangeCount: pb.changeCount,
				Text:        pb.text,
				Concealed:   false,
			}, nil
		},
		write: func(_ context.Context, text string) (int, error) {
			pb.mu.Lock()
			pb.changeCount++
			pb.text = text
			pb.concealed = false
			cc := pb.changeCount
			pb.mu.Unlock()
			if pb.writes != nil {
				select {
				case pb.writes <- text:
				default:
				}
			}
			return cc, nil
		},
	}
}

func TestParseControlMirrorTouchBarClipboard(t *testing.T) {
	for _, raw := range []string{
		`{"type":"input-mirror-request"}`,
		`{"type":"input-mirror-edit","text":"hello world","selStart":0,"selEnd":5,"baseRev":3}`,
		`{"type":"input-mirror-edit","text":""}`,
		`{"type":"touchbar-action","kind":"ai","action":"polish_selection"}`,
		`{"type":"touchbar-action","kind":"ai","action":"translate_selection"}`,
		`{"type":"touchbar-action","kind":"ai","action":"summarize_selection"}`,
		`{"type":"touchbar-action","kind":"action","action":"voice"}`,
		`{"type":"touchbar-action","kind":"action","action":"screen"}`,
		`{"type":"clipboard-push","text":"copied text","originName":"iPhone","originPlatform":"ios","manual":true}`,
		`{"type":"clipboard-push","text":"from web","sha256":"` + strings.Repeat("a", 64) + `","originName":"Chrome","manual":false}`,
		`{"type":"clipboard-pull"}`,
		`{"type":"clipboard-set-mode","mode":"smart"}`,
		`{"type":"clipboard-set-mode","mode":"auto"}`,
		`{"type":"clipboard-set-mode","mode":"manual"}`,
		`{"type":"clipboard-set-mode","mode":"off"}`,
		`{"type":"clipboard-set-mode","mode":" AUTO "}`,
	} {
		if _, ok := parseControl([]byte(raw)); !ok {
			t.Errorf("rejected valid control packet: %s", raw)
		}
	}

	// Verify canonicalization of clipboard-set-mode.
	if cmd, ok := parseControl([]byte(`{"type":"clipboard-set-mode","mode":" Manual "}`)); !ok || cmd.ClipSyncMode != domain.ClipboardSyncManual {
		t.Fatalf("clipboard-set-mode canonicalization failed: ok=%v mode=%q", ok, cmd.ClipSyncMode)
	}

	for _, raw := range []string{
		`{"type":"input-mirror-request","extra":1}`,
		`{"type":"input-mirror-edit","text":"bad\u0000text"}`,
		`{"type":"input-mirror-edit","text":"abc","selStart":-1}`,
		`{"type":"input-mirror-edit","text":"abc","selEnd":-2}`,
		`{"type":"input-mirror-edit","text":"` + strings.Repeat("a", domain.MaxInputMirrorRunes+1) + `"}`,
		`{"type":"input-mirror-edit","text":"abc","extra":true}`,
		`{"type":"touchbar-action","kind":"key","action":"voice"}`,
		`{"type":"touchbar-action","kind":"ai","action":"drop_tables"}`,
		`{"type":"touchbar-action","kind":"action","action":"polish_selection"}`,
		`{"type":"touchbar-action","kind":"ai","action":"polish_selection","extra":1}`,
		`{"type":"clipboard-push","text":""}`,
		`{"type":"clipboard-push","text":"   \n\t  "}`,
		`{"type":"clipboard-push","text":"has\u0000nul"}`,
		`{"type":"clipboard-push","text":"` + strings.Repeat("x", domain.MaxClipboardSyncBytes+1) + `"}`,
		`{"type":"clipboard-push","text":"ok","unknownField":1}`,
		`{"type":"clipboard-pull","extra":1}`,
		`{"type":"clipboard-set-mode"}`,
		`{"type":"clipboard-set-mode","mode":""}`,
		`{"type":"clipboard-set-mode","mode":null}`,
		`{"type":"clipboard-set-mode","mode":"invalid"}`,
		`{"type":"clipboard-set-mode","mode":"smart","extra":1}`,
		`{"type":"clipboard-set-mode","mode":"smart","text":"injected"}`,
		`{"type":"clipboard-set-mode","mode":"smart","key":"a"}`,
		`{"type":"clipboard-set-mode","mode":"smart","action":"copy"}`,
		`{"type":"clipboard-set-mode","mode":"smart","modifiers":["cmd"]}`,
		// Normal command > 4096 bytes must still be rejected while extended clipboard-push up to 96KiB is accepted.
		`{"type":"text","text":"` + strings.Repeat("a", 4100) + `"}`,
		`{"type":"clipboard-set-mode","mode":"smart"` + strings.Repeat(" ", 4100) + `}`,
	} {
		if _, ok := parseControl([]byte(raw)); ok {
			t.Errorf("accepted invalid control packet: %s", raw)
		}
	}

	// Extended clipboard-push (> 4KB, within 64KB text / 96KB frame cap) must be accepted.
	largePush := fmt.Sprintf(`{"type":"clipboard-push","text":%q,"originPlatform":"android","manual":true}`, strings.Repeat("L", 16*1024))
	if cmd, ok := parseControl([]byte(largePush)); !ok || len(cmd.ClipPush.Text) != 16*1024 {
		t.Fatalf("expected 16KB clipboard-push to pass parseControl, ok=%v len=%d", ok, len(cmd.ClipPush.Text))
	}
}

func TestRemoteInputMirrorLoopback(t *testing.T) {
	loop := newLoopback(t)
	service := loop.svc
	service.remote.inputMirror.pollInterval = 20 * time.Millisecond
	service.remote.inputMirror.idlePollInterval = 40 * time.Millisecond
	service.remote.inputMirror.echoWindow = 30 * time.Millisecond
	service.remote.touchBar.resolver = touchbar.NewResolver(touchbar.WithMenuBarProber(nil))
	service.SetClipboardSyncSettings(domain.ClipboardSyncSettings{Mode: domain.ClipboardSyncOff})

	desk := &fakeMirrorTouchBarRemote{
		fakeRemote: fakeRemote{calls: make(chan string, 16), resume: make(chan struct{})},
		apps:       []domain.RemoteAppInfo{{PID: 100, BundleID: "com.apple.Notes", Name: "Notes", Active: true}},
		snap: domain.InputMirrorSnapshot{
			Active:   true,
			Editable: true,
			Text:     "hello",
			SelStart: 5,
			SelEnd:   5,
			AppName:  "Notes",
			BundleID: "com.apple.Notes",
			Role:     "AXTextArea",
		},
		writeCalls: make(chan domain.InputMirrorEdit, 8),
	}
	defer close(desk.resume)

	service.SetRemote(desk, nil)
	service.SetRemoteState(true, true)

	type mirrorPkt struct {
		Type     string `json:"type"`
		Code     string `json:"code"`
		Active   bool   `json:"active"`
		Editable bool   `json:"editable"`
		Text     string `json:"text"`
		SelStart int    `json:"selStart"`
		SelEnd   int    `json:"selEnd"`
		Revision uint64 `json:"revision"`
	}
	mirrorStates := make(chan mirrorPkt, 32)
	remoteErrs := make(chan string, 16)
	remoteStates := make(chan struct {
		InputMirror bool `json:"inputMirror"`
	}, 16)

	phone := newSender(t)
	phone.control.OnMessage(func(data webrtc.DataChannelMessage) {
		var pkt mirrorPkt
		if json.Unmarshal(data.Data, &pkt) != nil {
			return
		}
		switch pkt.Type {
		case "input-mirror-state":
			mirrorStates <- pkt
		case "remote-error":
			remoteErrs <- pkt.Code
		case "remote-state":
			var rs struct {
				InputMirror bool `json:"inputMirror"`
			}
			if json.Unmarshal(data.Data, &rs) == nil {
				remoteStates <- rs
			}
		}
	})

	loop.send(t, signalMessage{Type: "ready"})
	loop.negotiate(t, phone)
	waitState(t, loop.ctx, service, func(st domain.PhoneMicState) bool {
		return st.Control && st.RemoteEnabled
	})

	if rs := receive(t, loop.ctx, remoteStates); !rs.InputMirror {
		t.Fatalf("expected remote-state inputMirror=true, got %+v", rs)
	}

	// Initial mirror state pushed automatically on connect.
	initMirror := receive(t, loop.ctx, mirrorStates)
	if !initMirror.Active || !initMirror.Editable || initMirror.Text != "hello" || initMirror.Revision == 0 {
		t.Fatalf("unexpected initial input-mirror-state: %+v", initMirror)
	}

	// Client sends input-mirror-edit -> calls WriteFocusedInput and echoes authoritative state.
	editPayload := fmt.Sprintf(`{"type":"input-mirror-edit","text":"hello world","selStart":11,"selEnd":11,"baseRev":%d}`, initMirror.Revision)
	if err := phone.control.SendText(editPayload); err != nil {
		t.Fatal(err)
	}
	gotEdit := receive(t, loop.ctx, desk.writeCalls)
	if gotEdit.Text != "hello world" || gotEdit.SelStart != 11 || gotEdit.SelEnd != 11 || gotEdit.BaseRevision != initMirror.Revision {
		t.Fatalf("unexpected WriteFocusedInput edit: %+v", gotEdit)
	}
	afterEdit := receive(t, loop.ctx, mirrorStates)
	if afterEdit.Text != "hello world" || afterEdit.Revision <= initMirror.Revision {
		t.Fatalf("unexpected post-edit input-mirror-state: %+v", afterEdit)
	}

	// Client sends input-mirror-request -> triggers ForceSync and pushes authoritative state.
	if err := phone.control.SendText(`{"type":"input-mirror-request"}`); err != nil {
		t.Fatal(err)
	}
	synced := receive(t, loop.ctx, mirrorStates)
	if synced.Text != "hello world" || synced.Revision != afterEdit.Revision {
		t.Fatalf("unexpected forced input-mirror-state: %+v", synced)
	}

	// Losing accessibility stops mirroring and rejects edit/request with permission_required.
	service.SetRemoteState(true, false)
	if rs := receive(t, loop.ctx, remoteStates); rs.InputMirror {
		t.Fatalf("expected inputMirror=false without accessibility")
	}
	if err := phone.control.SendText(`{"type":"input-mirror-request"}`); err != nil {
		t.Fatal(err)
	}
	if code := receive(t, loop.ctx, remoteErrs); code != "permission_required" {
		t.Fatalf("expected permission_required on input-mirror-request, got %q", code)
	}
	if err := phone.control.SendText(`{"type":"input-mirror-edit","text":"blocked","selStart":7,"selEnd":7}`); err != nil {
		t.Fatal(err)
	}
	if code := receive(t, loop.ctx, remoteErrs); code != "permission_required" {
		t.Fatalf("expected permission_required on input-mirror-edit, got %q", code)
	}
}

func TestRemoteTouchBarStateSwitchAndActionDispatch(t *testing.T) {
	loop := newLoopback(t)
	service := loop.svc
	service.remote.touchBar.resolver = touchbar.NewResolver(touchbar.WithMenuBarProber(nil))
	service.SetClipboardSyncSettings(domain.ClipboardSyncSettings{Mode: domain.ClipboardSyncOff})

	desk := &fakeMirrorTouchBarRemote{
		fakeRemote: fakeRemote{calls: make(chan string, 16), resume: make(chan struct{})},
		apps: []domain.RemoteAppInfo{
			{PID: 101, BundleID: "com.apple.Safari", Name: "Safari", Active: true},
			{PID: 102, BundleID: "com.todesktop.230313mzl4w4u92", Name: "Cursor", Active: false},
		},
	}
	defer close(desk.resume)

	actions := make(chan string, 8)
	service.SetTouchBarActionHandler(func(_ context.Context, kind, action string) error {
		actions <- kind + ":" + action
		return nil
	})
	service.SetRemote(desk, nil)
	service.SetRemoteState(true, true)

	tbStates := make(chan touchBarStateMessage, 32)
	phone := newSender(t)
	phone.control.OnMessage(func(data webrtc.DataChannelMessage) {
		var pkt touchBarStateMessage
		if json.Unmarshal(data.Data, &pkt) == nil && pkt.Type == "touchbar-state" {
			tbStates <- pkt
		}
	})

	loop.send(t, signalMessage{Type: "ready"})
	loop.negotiate(t, phone)
	waitState(t, loop.ctx, service, func(st domain.PhoneMicState) bool {
		return st.Control && st.RemoteEnabled
	})

	// Initial Safari foreground app resolves to browser profile with empty non-nil MypelessItems.
	first := receive(t, loop.ctx, tbStates)
	if !first.Enabled || first.ProfileID != touchbar.ProfileBrowser || first.BundleID != "com.apple.Safari" || len(first.AppItems) == 0 || first.MypelessItems == nil || len(first.MypelessItems) != 0 {
		t.Fatalf("unexpected initial touchbar-state: %+v", first)
	}

	// RefreshRemoteApps with unchanged foreground app must NOT re-push duplicate touchbar-state.
	service.RefreshRemoteApps()
	select {
	case dup := <-tbStates:
		t.Fatalf("unexpected duplicate touchbar-state: %+v", dup)
	case <-time.After(60 * time.Millisecond):
	}

	// Foreground switches to Cursor -> automatically resolves to IDE profile.
	desk.setApps([]domain.RemoteAppInfo{
		{PID: 101, BundleID: "com.apple.Safari", Name: "Safari", Active: false},
		{PID: 102, BundleID: "com.todesktop.230313mzl4w4u92", Name: "Cursor", Active: true},
	})
	service.RefreshRemoteApps()
	second := receive(t, loop.ctx, tbStates)
	if !second.Enabled || second.ProfileID != touchbar.ProfileIDE || second.AppName != "Cursor" {
		t.Fatalf("unexpected IDE touchbar-state: %+v", second)
	}

	// Disabling Touch Bar via settings immediately pushes enabled:false.
	service.SetTouchBarSettings(domain.TouchBarSettings{Disabled: true})
	disabled := receive(t, loop.ctx, tbStates)
	if disabled.Enabled || len(disabled.AppItems) != 0 || len(disabled.MypelessItems) != 0 {
		t.Fatalf("expected disabled touchbar-state, got %+v", disabled)
	}

	// Re-enabling Touch Bar restores active profile state.
	service.SetTouchBarSettings(domain.TouchBarSettings{Disabled: false})
	restored := receive(t, loop.ctx, tbStates)
	if !restored.Enabled || restored.ProfileID != touchbar.ProfileIDE {
		t.Fatalf("expected restored IDE touchbar-state, got %+v", restored)
	}

	// Client triggers AI and Mypeless Touch Bar actions -> routed to TouchBarActionHandler.
	if err := phone.control.SendText(`{"type":"touchbar-action","kind":"ai","action":"polish_selection"}`); err != nil {
		t.Fatal(err)
	}
	if got := receive(t, loop.ctx, actions); got != "ai:polish_selection" {
		t.Fatalf("got action %q, want ai:polish_selection", got)
	}
	if err := phone.control.SendText(`{"type":"touchbar-action","kind":"action","action":"voice"}`); err != nil {
		t.Fatal(err)
	}
	if got := receive(t, loop.ctx, actions); got != "action:voice" {
		t.Fatalf("got action %q, want action:voice", got)
	}
}

func TestRemoteClipboardSyncSmartVsAutoAndConcealed(t *testing.T) {
	loop := newLoopback(t)
	service := loop.svc
	service.remote.touchBar.resolver = touchbar.NewResolver(touchbar.WithMenuBarProber(nil))

	pb := &fakePasteboard{
		changeCount: 1,
		text:        "initial-stale",
		writes:      make(chan string, 16),
	}
	service.remote.clipSync.ops = pb.ops()
	service.remote.clipSync.pollInterval = 15 * time.Millisecond

	desk := &fakeMirrorTouchBarRemote{
		fakeRemote: fakeRemote{calls: make(chan string, 16), resume: make(chan struct{})},
		apps:       []domain.RemoteAppInfo{{PID: 201, BundleID: "com.apple.TextEdit", Name: "TextEdit", Active: true}},
	}
	defer close(desk.resume)

	service.SetRemote(desk, nil)
	service.SetRemoteState(true, true)
	service.SetClipboardSyncSettings(domain.ClipboardSyncSettings{Mode: domain.ClipboardSyncSmart})

	connectPeer := func(clientID, deviceID, deviceName string) (*sender, chan clipboardSyncMessage, chan clipboardHistoryMessage) {
		t.Helper()
		syncCh := make(chan clipboardSyncMessage, 32)
		histCh := make(chan clipboardHistoryMessage, 32)
		client := newSender(t)
		client.control.OnMessage(func(data webrtc.DataChannelMessage) {
			var probe struct {
				Type string `json:"type"`
			}
			if json.Unmarshal(data.Data, &probe) != nil {
				return
			}
			switch probe.Type {
			case "clipboard-sync":
				var msg clipboardSyncMessage
				if json.Unmarshal(data.Data, &msg) == nil {
					syncCh <- msg
				}
			case "clipboard-history":
				var msg clipboardHistoryMessage
				if json.Unmarshal(data.Data, &msg) == nil {
					histCh <- msg
				}
			}
		})
		loop.send(t, signalMessage{Type: "ready", ClientID: clientID})
		loop.negotiateAs(t, client, signalMessage{
			ClientID:   clientID,
			DeviceID:   deviceID,
			DeviceName: deviceName,
		})
		return client, syncCh, histCh
	}

	// Controller is an iPhone; second peer is an Android phone.
	iosClient, iosSync, iosHist := connectPeer("c-ios", "dev-ios", "Evan's iPhone 16 Pro")
	waitState(t, loop.ctx, service, func(st domain.PhoneMicState) bool {
		return st.Control && st.RemoteEnabled
	})
	initHist := receive(t, loop.ctx, iosHist)
	if initHist.Mode != domain.ClipboardSyncSmart {
		t.Fatalf("initial clipboard-history mode = %q, want smart", initHist.Mode)
	}

	_, androidSync, androidHist := connectPeer("c-and", "dev-android", "Pixel 9 Pro")
	waitState(t, loop.ctx, service, func(st domain.PhoneMicState) bool {
		return st.ConnectedCount == 2
	})
	if h := receive(t, loop.ctx, androidHist); h.Mode != domain.ClipboardSyncSmart {
		t.Fatalf("observer clipboard-history mode = %q, want smart", h.Mode)
	}

	// Wait briefly so the watcher seeds initial changeCount=1 without pushing stale text.
	select {
	case stale := <-iosSync:
		t.Fatalf("watcher must not push stale pre-connect clipboard: %+v", stale)
	case <-time.After(45 * time.Millisecond):
	}

	// 1. Local Mac copy in SMART mode:
	//    - iPhone gets autoWrite=false (avoids Handoff conflict)
	//    - Android gets autoWrite=true
	pb.set("hello cross-platform", false)
	gotIOS := receive(t, loop.ctx, iosSync)
	gotAndroid := receive(t, loop.ctx, androidSync)
	if gotIOS.Text != "hello cross-platform" || gotIOS.Mode != domain.ClipboardSyncSmart || gotIOS.AutoWrite {
		t.Fatalf("smart mode iOS packet = %+v, want autoWrite=false", gotIOS)
	}
	if gotAndroid.Text != "hello cross-platform" || gotAndroid.Mode != domain.ClipboardSyncSmart || !gotAndroid.AutoWrite {
		t.Fatalf("smart mode Android packet = %+v, want autoWrite=true", gotAndroid)
	}

	// 2. Concealed / password manager entry must NEVER sync (zero packets).
	pb.set("1Password-Secret-XYZ!", true)
	select {
	case leaked := <-iosSync:
		t.Fatalf("concealed clipboard leaked to iOS: %+v", leaked)
	case leaked := <-androidSync:
		t.Fatalf("concealed clipboard leaked to Android: %+v", leaked)
	case <-time.After(60 * time.Millisecond):
	}

	// clipboard-pull while pasteboard is concealed must NOT leak the secret text,
	// and only returns existing safe history.
	if err := iosClient.control.SendText(`{"type":"clipboard-pull"}`); err != nil {
		t.Fatal(err)
	}
	pullHist := receive(t, loop.ctx, iosHist)
	for _, item := range pullHist.Items {
		if strings.Contains(item.Text, "1Password-Secret") {
			t.Fatalf("concealed secret appeared in clipboard-history: %+v", item)
		}
	}
	select {
	case leaked := <-iosSync:
		t.Fatalf("clipboard-pull leaked concealed entry: %+v", leaked)
	case <-time.After(40 * time.Millisecond):
	}

	// 3. Switch to AUTO mode -> both iPhone and Android receive autoWrite=true.
	service.SetClipboardSyncSettings(domain.ClipboardSyncSettings{Mode: domain.ClipboardSyncAuto})
	if h := receive(t, loop.ctx, iosHist); h.Mode != domain.ClipboardSyncAuto {
		t.Fatalf("expected auto history broadcast on iOS, got %+v", h)
	}
	if h := receive(t, loop.ctx, androidHist); h.Mode != domain.ClipboardSyncAuto {
		t.Fatalf("expected auto history broadcast on Android, got %+v", h)
	}

	pb.set("auto mode broadcast", false)
	gotIOSAuto := receive(t, loop.ctx, iosSync)
	gotAndroidAuto := receive(t, loop.ctx, androidSync)
	if gotIOSAuto.Text != "auto mode broadcast" || !gotIOSAuto.AutoWrite {
		t.Fatalf("auto mode iOS packet = %+v, want autoWrite=true", gotIOSAuto)
	}
	if gotAndroidAuto.Text != "auto mode broadcast" || !gotAndroidAuto.AutoWrite {
		t.Fatalf("auto mode Android packet = %+v, want autoWrite=true", gotAndroidAuto)
	}

	// 4. Switch back to SMART mode and test clipboard-push from iOS:
	//    - manual=false: does NOT auto-overwrite Mac pasteboard (Handoff protection),
	//      still forwards clipboard-sync to Android peer.
	service.SetClipboardSyncSettings(domain.ClipboardSyncSettings{Mode: domain.ClipboardSyncSmart})
	receive(t, loop.ctx, iosHist)
	receive(t, loop.ctx, androidHist)

	if err := iosClient.control.SendText(`{"type":"clipboard-push","text":"from iphone auto","originName":"iPhone","originPlatform":"ios","manual":false}`); err != nil {
		t.Fatal(err)
	}
	fwdAndroid := receive(t, loop.ctx, androidSync)
	if fwdAndroid.Text != "from iphone auto" || !fwdAndroid.AutoWrite {
		t.Fatalf("forwarded android packet = %+v, want text='from iphone auto' autoWrite=true", fwdAndroid)
	}
	select {
	case written := <-pb.writes:
		t.Fatalf("smart mode non-manual iOS push must not overwrite Mac pasteboard, wrote %q", written)
	case <-time.After(50 * time.Millisecond):
	}

	//    - manual=true: explicitly writes to Mac pasteboard and forwards to Android without echoing back to iOS.
	if err := iosClient.control.SendText(`{"type":"clipboard-push","text":"from iphone manual","originName":"iPhone","originPlatform":"ios","manual":true}`); err != nil {
		t.Fatal(err)
	}
	if written := receive(t, loop.ctx, pb.writes); written != "from iphone manual" {
		t.Fatalf("manual iOS push wrote %q, want 'from iphone manual'", written)
	}
	fwdAndroidManual := receive(t, loop.ctx, androidSync)
	if fwdAndroidManual.Text != "from iphone manual" {
		t.Fatalf("forwarded manual android packet = %+v", fwdAndroidManual)
	}
	// Watcher must suppress echo back to iOS.
	select {
	case echo := <-iosSync:
		t.Fatalf("unexpected echo back to sender after manual push: %+v", echo)
	case <-time.After(60 * time.Millisecond):
	}

	// 5. clipboard-pull reads current non-concealed Mac pasteboard and returns clipboard-sync + clipboard-history.
	pb.set("ready to pull", false)
	// Drain watcher broadcast first so we test explicit pull cleanly.
	receive(t, loop.ctx, iosSync)
	receive(t, loop.ctx, androidSync)

	if err := iosClient.control.SendText(`{"type":"clipboard-pull"}`); err != nil {
		t.Fatal(err)
	}
	pulled := receive(t, loop.ctx, iosSync)
	if pulled.Text != "ready to pull" || pulled.AutoWrite {
		t.Fatalf("clipboard-pull sync packet = %+v", pulled)
	}
	pulledHist := receive(t, loop.ctx, iosHist)
	if len(pulledHist.Items) == 0 || pulledHist.Items[0].Text != "ready to pull" {
		t.Fatalf("clipboard-pull history = %+v", pulledHist)
	}

	// 6. OFF mode stops syncing completely.
	service.SetClipboardSyncSettings(domain.ClipboardSyncSettings{Mode: domain.ClipboardSyncOff})
	receive(t, loop.ctx, iosHist)
	receive(t, loop.ctx, androidHist)
	pb.set("ignored while off", false)
	if err := iosClient.control.SendText(`{"type":"clipboard-push","text":"pushed while off","originPlatform":"android","manual":true}`); err != nil {
		t.Fatal(err)
	}
	select {
	case msg := <-iosSync:
		t.Fatalf("unexpected sync while off (iOS): %+v", msg)
	case msg := <-androidSync:
		t.Fatalf("unexpected sync while off (Android): %+v", msg)
	case written := <-pb.writes:
		t.Fatalf("unexpected pasteboard write while off: %q", written)
	case <-time.After(60 * time.Millisecond):
	}
}

func TestRemoteClipboardSetModeAndExtendedControlFrameCap(t *testing.T) {
	loop := newLoopback(t)
	service := loop.svc
	service.remote.touchBar.resolver = touchbar.NewResolver(touchbar.WithMenuBarProber(nil))

	pb := &fakePasteboard{
		changeCount: 1,
		text:        "seed",
		writes:      make(chan string, 16),
	}
	service.remote.clipSync.ops = pb.ops()
	service.remote.clipSync.pollInterval = 15 * time.Millisecond

	modeChanges := make(chan domain.ClipboardSyncMode, 16)
	service.SetClipboardSyncModeChangeHandler(func(mode domain.ClipboardSyncMode) error {
		modeChanges <- mode
		return nil
	})

	desk := &fakeMirrorTouchBarRemote{
		fakeRemote: fakeRemote{calls: make(chan string, 16), resume: make(chan struct{})},
		apps:       []domain.RemoteAppInfo{{PID: 301, BundleID: "com.apple.Notes", Name: "Notes", Active: true}},
	}
	defer close(desk.resume)

	service.SetRemote(desk, nil)
	service.SetRemoteState(true, true)
	service.SetClipboardSyncSettings(domain.ClipboardSyncSettings{Mode: domain.ClipboardSyncSmart})

	type peerChannels struct {
		client *sender
		syncCh chan clipboardSyncMessage
		histCh chan clipboardHistoryMessage
		errCh  chan string
	}
	connectPeer := func(clientID, deviceID, deviceName string) peerChannels {
		t.Helper()
		pc := peerChannels{
			client: newSender(t),
			syncCh: make(chan clipboardSyncMessage, 32),
			histCh: make(chan clipboardHistoryMessage, 32),
			errCh:  make(chan string, 16),
		}
		pc.client.control.OnMessage(func(data webrtc.DataChannelMessage) {
			var probe struct {
				Type string `json:"type"`
				Code string `json:"code"`
			}
			if json.Unmarshal(data.Data, &probe) != nil {
				return
			}
			switch probe.Type {
			case "clipboard-sync":
				var msg clipboardSyncMessage
				if json.Unmarshal(data.Data, &msg) == nil {
					pc.syncCh <- msg
				}
			case "clipboard-history":
				var msg clipboardHistoryMessage
				if json.Unmarshal(data.Data, &msg) == nil {
					pc.histCh <- msg
				}
			case "remote-error":
				pc.errCh <- probe.Code
			}
		})
		loop.send(t, signalMessage{Type: "ready", ClientID: clientID})
		loop.negotiateAs(t, pc.client, signalMessage{
			ClientID:   clientID,
			DeviceID:   deviceID,
			DeviceName: deviceName,
		})
		return pc
	}

	ctrlPeer := connectPeer("c-ctrl", "dev-ctrl", "iPhone 16 Pro")
	waitState(t, loop.ctx, service, func(st domain.PhoneMicState) bool {
		return st.Control && st.RemoteEnabled
	})
	if h := receive(t, loop.ctx, ctrlPeer.histCh); h.Mode != domain.ClipboardSyncSmart {
		t.Fatalf("initial controller history mode = %q, want smart", h.Mode)
	}

	obsPeer := connectPeer("c-obs", "dev-obs", "Pixel 9 Pro")
	waitState(t, loop.ctx, service, func(st domain.PhoneMicState) bool {
		return st.ConnectedCount == 2
	})
	if h := receive(t, loop.ctx, obsPeer.histCh); h.Mode != domain.ClipboardSyncSmart {
		t.Fatalf("initial observer history mode = %q, want smart", h.Mode)
	}

	// 1. Non-controller observer cannot change mode (receives not_controller).
	if err := obsPeer.client.control.SendText(`{"type":"clipboard-set-mode","mode":"off"}`); err != nil {
		t.Fatal(err)
	}
	if code := receive(t, loop.ctx, obsPeer.errCh); code != "not_controller" {
		t.Fatalf("expected observer clipboard-set-mode to get not_controller, got %q", code)
	}
	if gotMode := service.remote.clipSync.mode(); gotMode != domain.ClipboardSyncSmart {
		t.Fatalf("observer unexpectedly mutated clipboard mode to %q", gotMode)
	}

	// 2. Active controller switches mode to auto -> updates engine, invokes callback, broadcasts clipboard-history to all peers.
	if err := ctrlPeer.client.control.SendText(`{"type":"clipboard-set-mode","mode":"auto"}`); err != nil {
		t.Fatal(err)
	}
	if cbMode := receive(t, loop.ctx, modeChanges); cbMode != domain.ClipboardSyncAuto {
		t.Fatalf("persistence callback got %q, want auto", cbMode)
	}
	if h := receive(t, loop.ctx, ctrlPeer.histCh); h.Mode != domain.ClipboardSyncAuto {
		t.Fatalf("controller history broadcast mode = %q, want auto", h.Mode)
	}
	if h := receive(t, loop.ctx, obsPeer.histCh); h.Mode != domain.ClipboardSyncAuto {
		t.Fatalf("observer history broadcast mode = %q, want auto", h.Mode)
	}
	if gotMode := service.remote.clipSync.mode(); gotMode != domain.ClipboardSyncAuto {
		t.Fatalf("desktop engine mode = %q, want auto", gotMode)
	}

	// 3. Large clipboard-push (>4KB, 16KB payload) passes through signaling OnMessage cleanly!
	largeText := strings.Repeat("A", 16*1024)
	largePayload := fmt.Sprintf(`{"type":"clipboard-push","text":%q,"originName":"iPhone","originPlatform":"ios","manual":true}`, largeText)
	if len(largePayload) <= 4096 {
		t.Fatalf("test payload must exceed 4096 bytes, got %d", len(largePayload))
	}
	if err := ctrlPeer.client.control.SendText(largePayload); err != nil {
		t.Fatal(err)
	}
	if written := receive(t, loop.ctx, pb.writes); written != largeText {
		t.Fatalf("16KB clipboard-push wrote %d bytes, want %d", len(written), len(largeText))
	}
	if fwd := receive(t, loop.ctx, obsPeer.syncCh); fwd.Text != largeText || fwd.Mode != domain.ClipboardSyncAuto {
		t.Fatalf("16KB clipboard-push forwarded len=%d mode=%q, want len=%d mode=auto", len(fwd.Text), fwd.Mode, len(largeText))
	}

	// 4. Normal command > 4096 bytes (e.g. text injection padded > 4KB) is still rejected end-to-end.
	oversizedText := fmt.Sprintf(`{"type":"text","text":%q}`, strings.Repeat("z", 4200))
	if err := ctrlPeer.client.control.SendText(oversizedText); err != nil {
		t.Fatal(err)
	}
	select {
	case call := <-desk.calls:
		t.Fatalf("oversized normal command unexpectedly reached desktop: %s", call)
	case <-time.After(60 * time.Millisecond):
	}

	// 5. Switch to off -> watcher stops, callback invoked, all peers notified; then switch to manual -> watcher resumes.
	if err := ctrlPeer.client.control.SendText(`{"type":"clipboard-set-mode","mode":"off"}`); err != nil {
		t.Fatal(err)
	}
	if cbMode := receive(t, loop.ctx, modeChanges); cbMode != domain.ClipboardSyncOff {
		t.Fatalf("persistence callback got %q, want off", cbMode)
	}
	if h := receive(t, loop.ctx, ctrlPeer.histCh); h.Mode != domain.ClipboardSyncOff {
		t.Fatalf("controller history broadcast mode = %q, want off", h.Mode)
	}
	if h := receive(t, loop.ctx, obsPeer.histCh); h.Mode != domain.ClipboardSyncOff {
		t.Fatalf("observer history broadcast mode = %q, want off", h.Mode)
	}

	if err := ctrlPeer.client.control.SendText(`{"type":"clipboard-set-mode","mode":"manual"}`); err != nil {
		t.Fatal(err)
	}
	if cbMode := receive(t, loop.ctx, modeChanges); cbMode != domain.ClipboardSyncManual {
		t.Fatalf("persistence callback got %q, want manual", cbMode)
	}
	if h := receive(t, loop.ctx, ctrlPeer.histCh); h.Mode != domain.ClipboardSyncManual {
		t.Fatalf("controller history broadcast mode = %q, want manual", h.Mode)
	}
	if h := receive(t, loop.ctx, obsPeer.histCh); h.Mode != domain.ClipboardSyncManual {
		t.Fatalf("observer history broadcast mode = %q, want manual", h.Mode)
	}
	if gotMode := service.remote.clipSync.mode(); gotMode != domain.ClipboardSyncManual {
		t.Fatalf("desktop engine mode = %q, want manual", gotMode)
	}
}
