package mobileapp

import (
	"encoding/json"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/ybbapp/mypeless/internal/domain"
)

func receiveJSON(t *testing.T, a *app, raw string) {
	t.Helper()
	var msg event
	if err := json.Unmarshal([]byte(raw), &msg); err != nil {
		t.Fatalf("unmarshal event %q: %v", raw, err)
	}
	a.receive(msg)
}

func TestTouchBarFallbackAndRemoteActions(t *testing.T) {
	v := render(t, nil)
	a := v.remote

	// Fallback Touch Bar renders built-in items before desktop sends touchbar-state.
	for _, label := range []string{"Touch Bar · 通用", "AI 润色", "AI 翻译", "同步剪贴板", "看屏", "传图"} {
		v.bounds(label)
	}

	// Clicking fallback AI item sends touchbar-action.
	v.click("AI 润色")
	if got := v.last(); got.Type != "touchbar-action" || got.Kind != "ai" || got.Action != domain.TouchBarAIPolishSelection {
		t.Fatalf("unexpected fallback AI command: %+v", got)
	}

	// Clicking fallback 同步剪贴板 opens clipboard sheet locally without sending wire traffic.
	before := len(v.messages)
	v.click("同步剪贴板")
	if !a.clip.sheetOpen || len(v.messages) != before {
		t.Fatalf("expected clipboard sheet open locally: open=%v msgs=%+v", a.clip.sheetOpen, v.messages[before:])
	}
	v.click("关闭剪贴板面板")
	if a.clip.sheetOpen {
		t.Fatal("expected clipboard sheet closed")
	}

	// Apply remote touchbar-state for Safari with key, media, ai, and action items.
	receiveJSON(t, a, `{
		"type":"touchbar-state",
		"enabled":true,
		"appName":"Safari",
		"bundleId":"com.apple.Safari",
		"profileId":"browser",
		"profileName":"浏览器",
		"appItems":[
			{"id":"new-tab","label":"新标签","kind":"key","key":"t","modifiers":["cmd"]},
			{"id":"play","label":"播放暂停","kind":"media","action":"play-pause"}
		],
		"mypelessItems":[
			{"id":"ai-tr","label":"翻译选中","kind":"ai","action":"translate_selection","accent":true},
			{"id":"clip","label":"剪贴板","kind":"action","action":"clipboard_sync"},
			{"id":"custom","label":"自定义动作","kind":"action","action":"custom_ping"}
		]
	}`)
	v.Frame()

	v.bounds("Touch Bar · Safari")
	v.bounds("新标签")
	v.bounds("播放暂停")

	// 1. Key item -> {"type":"key","key":"t","modifiers":["cmd"]}
	v.click("新标签")
	if got := v.last(); got.Type != "key" || got.Key != "t" || !slices.Equal(got.Modifiers, []string{"cmd"}) {
		t.Fatalf("expected key cmd+t, got %+v", got)
	}

	// 2. Media item -> {"type":"media","action":"play-pause"}
	v.click("播放暂停")
	if got := v.last(); got.Type != "media" || got.Action != "play-pause" {
		t.Fatalf("expected media play-pause, got %+v", got)
	}

	// Switch to Mypeless AI row via left capsule.
	v.click("Touch Bar · Safari")
	v.bounds("翻译选中")
	v.bounds("剪贴板")
	v.bounds("自定义动作")

	// 3. AI item -> {"type":"touchbar-action","kind":"ai","action":"translate_selection"}
	v.click("翻译选中")
	if got := v.last(); got.Type != "touchbar-action" || got.Kind != "ai" || got.Action != "translate_selection" {
		t.Fatalf("expected touchbar-action ai, got %+v", got)
	}

	// 4. Local action clipboard_sync toggles clipboard panel.
	before = len(v.messages)
	v.click("剪贴板")
	if !a.clip.sheetOpen || len(v.messages) != before {
		t.Fatalf("expected clipboard sheet open on clipboard_sync: open=%v msgs=%+v", a.clip.sheetOpen, v.messages[before:])
	}
	v.click("关闭剪贴板面板")

	// 5. Unknown/remote action -> {"type":"touchbar-action","kind":"action","action":"custom_ping"}
	v.click("自定义动作")
	if got := v.last(); got.Type != "touchbar-action" || got.Kind != "action" || got.Action != "custom_ping" {
		t.Fatalf("expected touchbar-action action, got %+v", got)
	}

	// Switch to dual-row mode and verify both rows render together.
	v.click("Touch Bar · Safari")
	v.bounds("新标签")
	v.bounds("翻译选中")

	// Disabled touchbar-state hides Touch Bar completely.
	receiveJSON(t, a, `{"type":"touchbar-state","enabled":false,"appName":"Safari"}`)
	v.Frame()
	if _, found := v.Find("Touch Bar · Safari"); found {
		t.Fatal("disabled touchbar-state must hide Touch Bar")
	}

	// Re-enable then resetPeer clears remote Touch Bar state back to fallback.
	receiveJSON(t, a, `{"type":"touchbar-state","enabled":true,"appName":"Safari","appItems":[{"id":"new-tab","label":"新标签","kind":"key","key":"t","modifiers":["cmd"]}]}`)
	v.Frame()
	a.resetPeer()
	v.Frame()
	if a.touchBar.hasRemote {
		t.Fatal("resetPeer must clear remote Touch Bar state")
	}
	v.bounds("Touch Bar · 通用")
}

func TestInputMirrorSyncDebounceEchoGuardSecureAndFallback(t *testing.T) {
	v := render(t, nil)
	a := v.remote

	// User already has an unsent draft in normal mode.
	a.text.Set("未发草稿")
	v.Frame()

	// 1. Receive active editable input-mirror-state while in voice mode.
	receiveJSON(t, a, `{
		"type":"input-mirror-state",
		"active":true,
		"editable":true,
		"secure":false,
		"text":"你好世界",
		"selStart":1,
		"selEnd":3,
		"appName":"Notes",
		"bundleId":"com.apple.Notes",
		"revision":5
	}`)
	v.Frame()

	// Voice mode displays clickable sync capsule; clicking opens keyboard & sends input-mirror-request.
	v.click("🔗 Notes 输入框已同步 · 点此输入")
	if a.composerModeValue() != "keyboard" || !a.keyboardOpen.Peek() || a.editor == nil {
		t.Fatalf("expected keyboard open after clicking mirror capsule: mode=%s open=%v editor=%p", a.composerModeValue(), a.keyboardOpen.Peek(), a.editor)
	}
	if len(v.messages) != 1 || v.messages[0].Type != "input-mirror-request" {
		t.Fatalf("expected input-mirror-request on keyboard open, got %+v", v.messages)
	}
	if !v.HasText("🔗 已同步 · Notes") {
		t.Fatalf("expected mirror status bar in keyboard mode, got texts=%v", v.Texts())
	}
	// Text and selection range were synced into a.text and a.editor.
	if a.text.Peek() != "你好世界" {
		t.Fatalf("expected mirrored text '你好世界', got %q", a.text.Peek())
	}
	selStart, selEnd := a.editor.TextSelection()
	if selStart != 1 || selEnd != 3 {
		t.Fatalf("expected synced selection [1,3], got [%d,%d]", selStart, selEnd)
	}

	// 2. Typing in mobile editor debounces ~90ms before sending input-mirror-edit,
	//    and rapid edits within the window coalesce into a single edit.
	//    Note: ui.Tester.Type ends with Frame (+16ms) and Advance(d) ends with Frame (+16ms).
	v.messages = nil
	v.Type("！")
	if len(v.messages) != 0 {
		t.Fatalf("expected debounce before 90ms, got %+v", v.messages)
	}
	v.Advance(30 * time.Millisecond) // 16 + 30 + 16 = 62ms < 90ms
	if len(v.messages) != 0 {
		t.Fatalf("expected no send at 62ms, got %+v", v.messages)
	}
	v.Advance(40 * time.Millisecond) // 62 + 40 + 16 = 118ms >= 90ms
	if len(v.messages) != 1 {
		t.Fatalf("expected 1 debounced input-mirror-edit after 90ms, got %+v", v.messages)
	}
	edit := v.messages[0]
	if edit.Type != "input-mirror-edit" || edit.Text != "你！界" || edit.SelStart != 2 || edit.SelEnd != 2 || edit.BaseRev != 5 {
		t.Fatalf("unexpected input-mirror-edit payload: %+v", edit)
	}

	// 3. Self-edit echo guard: within 250ms, stale revision (<=5) must NOT clobber local text.
	v.Advance(50 * time.Millisecond) // 118 + 50 + 16 = 184ms since local edit (<250ms)
	receiveJSON(t, a, `{
		"type":"input-mirror-state",
		"active":true,
		"editable":true,
		"secure":false,
		"text":"你好世界",
		"selStart":0,
		"selEnd":0,
		"appName":"Notes",
		"bundleId":"com.apple.Notes",
		"revision":5
	}`)
	v.Frame() // 200ms < 250ms
	if a.text.Peek() != "你！界" {
		t.Fatalf("echo guard failed: stale revision overwrote local text to %q", a.text.Peek())
	}

	// After 250ms echo guard expires, a newer desktop snapshot updates cleanly.
	v.Advance(100 * time.Millisecond) // >250ms since local edit
	receiveJSON(t, a, `{
		"type":"input-mirror-state",
		"active":true,
		"editable":true,
		"secure":false,
		"text":"桌面更新",
		"selStart":2,
		"selEnd":4,
		"appName":"Notes",
		"bundleId":"com.apple.Notes",
		"revision":6
	}`)
	v.Frame()
	if a.text.Peek() != "桌面更新" {
		t.Fatalf("expected newer desktop update after echo guard, got %q", a.text.Peek())
	}
	selStart, selEnd = a.editor.TextSelection()
	if selStart != 2 || selEnd != 4 {
		t.Fatalf("expected updated selection [2,4], got [%d,%d]", selStart, selEnd)
	}

	// 4. Secure password field: NEVER populate plaintext and display lock banner.
	receiveJSON(t, a, `{
		"type":"input-mirror-state",
		"active":true,
		"editable":true,
		"secure":true,
		"text":"SuperSecretPassword123",
		"selStart":0,
		"selEnd":22,
		"appName":"Keychain",
		"bundleId":"com.apple.keychainaccess",
		"revision":7
	}`)
	v.Frame()
	if a.text.Peek() != "" || a.mirror.state.Text != "" {
		t.Fatalf("secure field leaked plaintext: text=%q state=%+v", a.text.Peek(), a.mirror.state)
	}
	if !v.HasText("🔒 电脑密码框 · 安全输入") {
		t.Fatalf("expected secure banner, got texts=%v", v.Texts())
	}
	// Typing into secure field does NOT emit input-mirror-edit.
	v.messages = nil
	v.Type("pw")
	v.Advance(150 * time.Millisecond)
	for _, msg := range v.messages {
		if msg.Type == "input-mirror-edit" {
			t.Fatalf("secure field must never emit input-mirror-edit: %+v", v.messages)
		}
	}

	// 5. Desktop input blur (active=false) seamlessly restores prior unsent draft mode.
	receiveJSON(t, a, `{
		"type":"input-mirror-state",
		"active":false,
		"editable":false,
		"revision":8
	}`)
	v.Frame()
	if a.text.Peek() != "未发草稿" {
		t.Fatalf("expected unsent draft '未发草稿' restored after mirror blur, got %q", a.text.Peek())
	}
	// Further active=false notifications must NOT overwrite new user draft edits.
	v.Type("追加")
	v.Frame()
	receiveJSON(t, a, `{"type":"input-mirror-state","active":false,"editable":false,"revision":9}`)
	v.Frame()
	if a.text.Peek() != "未发草稿追加" {
		t.Fatalf("repeated inactive mirror state must not clobber user draft, got %q", a.text.Peek())
	}
}

func TestClipboardSyncRingNativeHookBannerAndManualPush(t *testing.T) {
	v := render(t, nil)
	a := v.remote

	var nativeCalls []map[string]any
	a.setSyncedClipboardFn = func(payload map[string]any) {
		nativeCalls = append(nativeCalls, payload)
	}
	var writtenLocal []string
	a.writeClipboardFn = func(text string) error {
		writtenLocal = append(writtenLocal, text)
		return nil
	}
	phoneClip := "来自手机的剪贴板内容"
	a.readClipboardFn = func() (string, error) {
		return phoneClip, nil
	}

	// 1. Push 12 unique clipboard-sync items -> ring caps at 10, latest on top,
	//    and each invokes setSyncedClipboardFn with matching autoWrite flag.
	for i := 1; i <= 12; i++ {
		autoWrite := i%2 == 0
		receiveJSON(t, a, fmt.Sprintf(`{
			"type":"clipboard-sync",
			"mode":"smart",
			"autoWrite":%t,
			"id":"clip-%d",
			"sha256":"%064x",
			"text":"clip text %d",
			"preview":"clip text %d",
			"originDeviceId":"mac-1",
			"originName":"Studio Mac",
			"originPlatform":"macos",
			"createdAtMs":%d,
			"byteLen":%d
		}`, autoWrite, i, i, i, i, 1700000000+i, len(fmt.Sprintf("clip text %d", i))))
	}
	v.Frame()

	if len(a.clip.history) != 10 {
		t.Fatalf("expected 10-item history ring, got %d", len(a.clip.history))
	}
	if a.clip.history[0].ID != "clip-12" || a.clip.history[9].ID != "clip-3" {
		t.Fatalf("unexpected ring order: first=%s last=%s", a.clip.history[0].ID, a.clip.history[9].ID)
	}
	if len(nativeCalls) != 12 {
		t.Fatalf("expected 12 setSyncedClipboard calls, got %d", len(nativeCalls))
	}
	if got, _ := nativeCalls[10]["autoWrite"].(bool); got != false {
		t.Fatalf("expected item 11 autoWrite=false, got %v", nativeCalls[10])
	}
	if got, _ := nativeCalls[11]["autoWrite"].(bool); got != true {
		t.Fatalf("expected item 12 autoWrite=true, got %v", nativeCalls[11])
	}

	// 2. Duplicate sha256 (item 5) promotes to front without growing past 10.
	receiveJSON(t, a, fmt.Sprintf(`{
		"type":"clipboard-sync",
		"mode":"smart",
		"autoWrite":false,
		"id":"clip-5-dup",
		"sha256":"%064x",
		"text":"clip text 5",
		"preview":"clip text 5",
		"originDeviceId":"mac-1",
		"originName":"Studio Mac",
		"originPlatform":"macos",
		"createdAtMs":1700009999,
		"byteLen":11
	}`, 5))
	v.Frame()

	if len(a.clip.history) != 10 || a.clip.history[0].Text != "clip text 5" {
		t.Fatalf("expected deduped item 5 promoted to top with len=10, got len=%d top=%+v", len(a.clip.history), a.clip.history[0])
	}

	// 3. Top non-blocking banner renders and dismisses on click × and auto-hides after 8s.
	if !v.HasText("📋 来自 Studio Mac: clip text 5") {
		t.Fatalf("expected clipboard banner visible, texts=%v", v.Texts())
	}
	v.click("关闭剪贴板横幅")
	if a.clip.banner != nil || v.HasText("📋 来自 Studio Mac: clip text 5") {
		t.Fatalf("expected banner dismissed on × click")
	}

	// Trigger another sync, verify 复制 writes to local clipboard and dismisses banner.
	receiveJSON(t, a, `{
		"type":"clipboard-sync",
		"mode":"auto",
		"autoWrite":true,
		"id":"clip-copy-test",
		"sha256":"ffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff",
		"text":"copy me",
		"preview":"copy me",
		"originName":"MacBook",
		"originPlatform":"macos",
		"createdAtMs":1700010000,
		"byteLen":7
	}`)
	v.Frame()
	v.bounds("复制")
	v.click("复制")
	if !slices.Equal(writtenLocal, []string{"copy me"}) || a.clip.banner != nil {
		t.Fatalf("expected writeClipboard('copy me') and banner closed, got written=%v banner=%+v", writtenLocal, a.clip.banner)
	}

	// Verify 8-second auto-dismiss timer when user doesn't interact with banner.
	receiveJSON(t, a, `{
		"type":"clipboard-sync",
		"mode":"smart",
		"autoWrite":false,
		"id":"clip-timer",
		"sha256":"eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee",
		"text":"auto hide me",
		"preview":"auto hide me",
		"originName":"MacBook",
		"originPlatform":"macos",
		"createdAtMs":1700010001,
		"byteLen":12
	}`)
	v.Frame()
	if a.clip.banner == nil {
		t.Fatal("expected banner visible before timeout")
	}
	v.Advance(clipboardBannerDuration + 100*time.Millisecond)
	if a.clip.banner != nil {
		t.Fatal("expected banner auto-dismissed after 8s")
	}

	// 4. Open clipboard sheet, verify mode badge, manual push & pull commands.
	v.click("同步剪贴板")
	if !a.clip.sheetOpen || !v.HasText("智能防冲突") {
		t.Fatalf("expected clipboard sheet open with smart badge, open=%v texts=%v", a.clip.sheetOpen, v.Texts())
	}
	v.messages = nil
	v.click("发送手机剪贴板到电脑")
	if len(v.messages) != 1 || v.messages[0].Type != "clipboard-push" || v.messages[0].Text != phoneClip || !v.messages[0].Manual || (v.messages[0].OriginPlatform != "ios" && v.messages[0].OriginPlatform != "android") {
		t.Fatalf("unexpected clipboard-push command: %+v", v.messages)
	}

	v.click("拉取电脑剪贴板")
	if got := v.last(); got.Type != "clipboard-pull" {
		t.Fatalf("expected clipboard-pull command, got %+v", got)
	}

	// 5. resetPeer preserves the 10-item clipboard history ring while closing transient UI.
	a.resetPeer()
	v.Frame()
	if a.clip.sheetOpen || a.clip.banner != nil {
		t.Fatalf("expected resetPeer to close sheet and banner")
	}
	if len(a.clip.history) != 10 {
		t.Fatalf("expected resetPeer to preserve 10-item clipboard history ring, got %d", len(a.clip.history))
	}
}
