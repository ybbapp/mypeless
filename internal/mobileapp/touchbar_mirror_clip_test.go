package mobileapp

import (
	"encoding/json"
	"fmt"
	"slices"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/touchbar"
)

func receiveJSON(t *testing.T, a *app, raw string) {
	t.Helper()
	var msg event
	if err := json.Unmarshal([]byte(raw), &msg); err != nil {
		t.Fatalf("unmarshal event %q: %v", raw, err)
	}
	a.receive(msg)
}

func TestUnifiedSlateTouchBarDeckControlStripAndCollapse(t *testing.T) {
	var savedPrefs []byte
	v := render(t, func(remote *app) {
		remote.prefs.Theme = "light"
		remote.touchBar.savePrefsFn = func(data []byte) error {
			savedPrefs = append([]byte(nil), data...)
			return nil
		}
		remote.pad.apps = []application{
			{PID: 10, BundleID: "com.apple.Safari", Name: "Safari", Active: true},
			{PID: 20, BundleID: "com.apple.Terminal", Name: "Terminal"},
		}
	})
	a := v.remote

	// 1. Default/fallback renders App Switcher tabs + curated 5-item general actions + compact Control Strip + collapse toggle.
	for _, label := range []string{"Safari", "Terminal", "收起快捷栏", "聚焦", "查找", "保存", "AI 润色", "AI 翻译", "展开控制条", "播放/暂停", "系统静音", "截屏"} {
		v.bounds(label)
	}
	// Must NOT contain removed duplicate shortcuts or old mode-cycling clutter.
	for _, forbidden := range []string{"Touch Bar · 通用", "同步剪贴板", "看屏", "传图"} {
		if _, found := v.Find(forbidden); found {
			t.Fatalf("unexpected clutter item %q in Touch Bar", forbidden)
		}
	}

	// 3A: Light theme must render adaptive light Slate surface (NO harsh #0B0D10 pure-black brick).
	safariRect := v.bounds("Safari")
	spotRect := v.bounds("聚焦")
	if safariRect.Y >= spotRect.Y {
		t.Fatalf("expected app switcher tier above Touch Bar keys: safari=%+v spot=%+v", safariRect, spotRect)
	}
	deckPx := v.Image().RGBAAt(int(spotRect.X), int(safariRect.Y+safariRect.H+2))
	if deckPx.R < 200 || deckPx.G < 200 || deckPx.B < 200 {
		t.Fatalf("expected light Slate adaptive surface in light theme (no black OLED brick), got %+v", deckPx)
	}

	// Clicking app tab sends activate-app.
	v.click("Terminal")
	if got := v.last(); got.Type != "activate-app" || got.PID != 20 || got.BundleID != "com.apple.Terminal" {
		t.Fatalf("expected activate-app Terminal, got %+v", got)
	}

	// Clicking curated 聚焦 sends cmd+space; AI 润色 sends touchbar-action ai/polish_selection.
	v.click("聚焦")
	if got := v.last(); got.Type != "key" || got.Key != "space" || !slices.Equal(got.Modifiers, []string{"cmd"}) {
		t.Fatalf("expected cmd+space for 聚焦, got %+v", got)
	}
	v.click("AI 润色")
	if got := v.last(); got.Type != "touchbar-action" || got.Kind != "ai" || got.Action != domain.TouchBarAIPolishSelection {
		t.Fatalf("expected touchbar-action ai/polish_selection for AI 润色, got %+v", got)
	}

	// Compact Control Strip: 播放/暂停 -> media play-pause; 系统静音 -> triggerVolumeMedia("mute"); 截屏 -> cmd+shift+4.
	v.click("播放/暂停")
	if got := v.last(); got.Type != "media" || got.Action != "play-pause" {
		t.Fatalf("expected media play-pause, got %+v", got)
	}
	v.click("系统静音")
	if got := v.last(); got.Type != "media" || got.Action != "mute" {
		t.Fatalf("expected media mute, got %+v", got)
	}
	if !a.volumeHUD.visible || a.volumeHUD.action != "mute" {
		t.Fatalf("expected Volume HUD visible after mute button, got %+v", a.volumeHUD)
	}
	v.click("截屏")
	if got := v.last(); got.Type != "key" || got.Key != "4" || !slices.Equal(got.Modifiers, []string{"cmd", "shift"}) {
		t.Fatalf("expected cmd+shift+4 for 截屏, got %+v", got)
	}

	// 2. Apply remote touchbar-state for Safari.
	receiveJSON(t, a, `{
		"type":"touchbar-state",
		"enabled":true,
		"appName":"Safari",
		"bundleId":"com.apple.Safari",
		"profileId":"browser",
		"profileName":"浏览器",
		"appItems":[
			{"id":"browser.back","label":"后退","icon":"arrow-left","kind":"key","key":"[","modifiers":["cmd"]},
			{"id":"long-title","label":"超长标签名称测试","short":"短名","icon":"refresh-cw","kind":"key","key":"r","modifiers":["cmd"]}
		],
		"mypelessItems":[]
	}`)
	v.Frame()

	v.bounds("后退")
	v.bounds("超长标签名称测试")
	if !v.HasText("短名") {
		t.Fatalf("expected short label rendered for >6 rune title, texts=%v", v.Texts())
	}
	v.click("后退")
	if got := v.last(); got.Type != "key" || got.Key != "[" || !slices.Equal(got.Modifiers, []string{"cmd"}) {
		t.Fatalf("expected key cmd+[ for 后退, got %+v", got)
	}

	// 3. Expand native Mac Control Strip: Brightness / Volume (with live % sync) / Media Prev-Play-Next / System Controls.
	// Use a wide viewport so all 13 expanded Control Strip buttons are directly clickable without scrolling.
	v.Resize(900, 844)
	v.Frame()
	receiveJSON(t, a, `{"type":"volume-state","level":0.65,"muted":false}`)
	v.Frame()
	v.click("展开控制条")
	if !a.touchBar.stripExpanded {
		t.Fatal("expected stripExpanded=true after clicking 展开控制条")
	}
	if _, found := v.Find("后退"); found {
		t.Fatal("expanded Control Strip must replace app Touch Bar row")
	}
	if !v.HasText("65%") {
		t.Fatalf("expected live volume percentage 65%% in expanded Control Strip, texts=%v", v.Texts())
	}
	for _, label := range []string{"收起控制条", "亮度减", "亮度加", "音量减", "音量加", "系统静音", "上一曲", "播放/暂停", "下一曲", "调度", "⌃←", "⌃→", "截屏", "锁屏"} {
		v.bounds(label)
	}

	v.click("亮度减")
	if got := v.last(); got.Type != "media" || got.Action != string(domain.RemoteBrightnessDown) {
		t.Fatalf("expected media brightness_down, got %+v", got)
	}
	v.click("亮度加")
	if got := v.last(); got.Type != "media" || got.Action != string(domain.RemoteBrightnessUp) {
		t.Fatalf("expected media brightness_up, got %+v", got)
	}
	v.click("上一曲")
	if got := v.last(); got.Type != "media" || got.Action != string(domain.RemoteMediaPrev) {
		t.Fatalf("expected media prev, got %+v", got)
	}
	v.click("下一曲")
	if got := v.last(); got.Type != "media" || got.Action != string(domain.RemoteMediaNext) {
		t.Fatalf("expected media next, got %+v", got)
	}
	v.click("音量减")
	if got := v.last(); got.Type != "media" || got.Action != "vol-down" || !a.volumeHUD.visible || a.volumeHUD.action != "vol-down" {
		t.Fatalf("expected vol-down with Volume HUD, got cmd=%+v hud=%+v", got, a.volumeHUD)
	}
	v.click("音量加")
	if got := v.last(); got.Type != "media" || got.Action != "vol-up" || !a.volumeHUD.visible || a.volumeHUD.action != "vol-up" {
		t.Fatalf("expected vol-up with Volume HUD, got cmd=%+v hud=%+v", got, a.volumeHUD)
	}
	v.click("调度")
	if got := v.last(); got.Type != "key" || got.Key != "up" || !slices.Equal(got.Modifiers, []string{"ctrl"}) {
		t.Fatalf("expected ctrl+up for 调度, got %+v", got)
	}
	v.click("⌃←")
	if got := v.last(); got.Type != "key" || got.Key != "left" || !slices.Equal(got.Modifiers, []string{"ctrl"}) {
		t.Fatalf("expected ctrl+left, got %+v", got)
	}
	v.click("⌃→")
	if got := v.last(); got.Type != "key" || got.Key != "right" || !slices.Equal(got.Modifiers, []string{"ctrl"}) {
		t.Fatalf("expected ctrl+right, got %+v", got)
	}
	v.click("截屏")
	if got := v.last(); got.Type != "key" || got.Key != "4" || !slices.Equal(got.Modifiers, []string{"cmd", "shift"}) {
		t.Fatalf("expected cmd+shift+4 for 截屏, got %+v", got)
	}
	v.click("锁屏")
	if got := v.last(); got.Type != "key" || got.Key != "q" || !slices.Equal(got.Modifiers, []string{"cmd", "ctrl"}) {
		t.Fatalf("expected cmd+ctrl+q for 锁屏, got %+v", got)
	}

	// Collapse Control Strip back to app Touch Bar keys.
	v.click("收起控制条")
	if a.touchBar.stripExpanded {
		t.Fatal("expected stripExpanded=false after clicking 收起控制条")
	}
	v.bounds("后退")

	// 4. 2A One-tap Touch Bar collapse + persistence across sessions and resetPeer.
	v.click("收起快捷栏")
	if !a.touchBar.collapsed {
		t.Fatal("expected touchBar.collapsed=true after clicking 收起快捷栏")
	}
	if _, found := v.Find("后退"); found {
		t.Fatal("collapsed Touch Bar must hide lower action row")
	}
	if _, found := v.Find("展开控制条"); found {
		t.Fatal("collapsed Touch Bar must hide Control Strip")
	}
	v.bounds("Safari")
	v.bounds("展开快捷栏")
	if len(savedPrefs) == 0 {
		t.Fatal("expected collapse preference to be persisted")
	}

	// Reload persisted preference in a fresh app instance -> starts collapsed.
	v2 := render(t, func(remote *app) {
		remote.touchBar.loadPrefsFn = func() ([]byte, error) {
			return savedPrefs, nil
		}
		remote.pad.apps = []application{
			{PID: 10, BundleID: "com.apple.Safari", Name: "Safari", Active: true},
		}
	})
	if !v2.remote.touchBar.collapsed {
		t.Fatal("expected fresh app to restore collapsed=true from persisted prefs")
	}
	v2.bounds("展开快捷栏")
	if _, found := v2.Find("聚焦"); found {
		t.Fatal("restored collapsed Touch Bar must hide action row")
	}

	// Re-expand on original app.
	v.click("展开快捷栏")
	if a.touchBar.collapsed {
		t.Fatal("expected touchBar.collapsed=false after clicking 展开快捷栏")
	}
	v.bounds("后退")

	// 5. Disabled touchbar-state hides Touch Bar completely while keeping slim App Switcher row when apps exist.
	receiveJSON(t, a, `{"type":"touchbar-state","enabled":false,"appName":"Safari"}`)
	v.Frame()
	if _, found := v.Find("后退"); found {
		t.Fatal("disabled touchbar-state must hide Touch Bar keys")
	}
	if _, found := v.Find("展开控制条"); found {
		t.Fatal("disabled touchbar-state must hide Control Strip")
	}
	v.bounds("Safari")
	v.bounds("Terminal")

	// 6. Re-enable + expand, then resetPeer clears remote Touch Bar state & collapses Control Strip while preserving user collapse pref.
	receiveJSON(t, a, `{"type":"touchbar-state","enabled":true,"appName":"Safari","appItems":[{"id":"browser.back","label":"后退","icon":"arrow-left","kind":"key","key":"[","modifiers":["cmd"]}]}`)
	v.Frame()
	v.click("展开控制条")
	a.resetPeer()
	v.Frame()
	if a.touchBar.hasRemote || a.touchBar.stripExpanded {
		t.Fatalf("resetPeer must clear remote Touch Bar state and collapse Control Strip: %+v", a.touchBar)
	}
	v.bounds("聚焦")
	v.bounds("展开控制条")
}

func TestTouchBar100PercentVectorIconCoverage(t *testing.T) {
	// Collect every icon referenced across all 7 built-in scenes, IDE variants,
	// Mypeless AI/remote catalog, mobile fallback shortcuts, and Control Strip.
	var icons []string
	add := func(src, icon string) {
		if icon == "" {
			t.Errorf("%s has empty icon name", src)
			return
		}
		icons = append(icons, icon)
	}

	for _, p := range touchbar.BuiltinProfiles() {
		for _, item := range p.Items {
			add("profile:"+p.ID+"/"+item.ID, item.Icon)
		}
	}
	for variant, items := range touchbar.IDEVariantItems() {
		for _, item := range items {
			add("ide-variant:"+variant+"/"+item.ID, item.Icon)
		}
	}
	for _, item := range touchbar.DefaultMypelessItems() {
		add("mypeless:"+item.ID, item.Icon)
	}
	for _, item := range defaultTouchBarShortcuts {
		add("fallback:"+item.ID, item.Icon)
	}
	for _, stripIcon := range []string{
		"chevron-left", "chevron-up", "chevron-down", "close",
		"brightness-down", "brightness-up",
		"vol-down", "vol-up", "vol-mute",
		"skip-back", "play-pause", "skip-forward",
		"spaces", "arrow-left", "arrow-right", "screenshot", "lock",
		"command", "rotate-ccw", "redo", "arrow-right-to-line", "app-window", "arrow-down", "send",
	} {
		add("control-strip:"+stripIcon, stripIcon)
	}

	seen := map[string]bool{}
	for _, raw := range icons {
		mapped := mapTouchBarIcon(raw)
		if mapped == "" {
			t.Errorf("mapTouchBarIcon(%q) returned empty string (silent text fallback)", raw)
			continue
		}
		if seen[mapped] {
			continue
		}
		seen[mapped] = true

		// Empirically render each mapped icon into a 24x24 tester canvas and assert non-empty vector pixels.
		tester := ui.NewTester(func() {
			ui.Box().Style(s.Width(24), s.Height(24), s.Background(s.Hex("#000000"))).Draw(func(p *ui.Painter, r ui.Rect) {
				drawIcon(p, r, mapped, s.Hex("#FFFFFF"))
			})
		}, 24, 24)
		tester.Frame()
		img := tester.Image()
		painted := false
		for y := 0; y < 24 && !painted; y++ {
			for x := 0; x < 24; x++ {
				px := img.RGBAAt(x, y)
				if px.R > 20 || px.G > 20 || px.B > 20 {
					painted = true
					break
				}
			}
		}
		if !painted {
			t.Errorf("drawIcon(%q) (from %q) painted 0 pixels", mapped, raw)
		}
	}
}

func TestFullscreenTouchBarPreservesDualZoomAndSlateDarkTheme(t *testing.T) {
	v := render(t, func(remote *app) {
		remote.prefs.Theme = "light"
		remote.pad.apps = []application{
			{PID: 10, BundleID: "com.apple.Safari", Name: "Safari", Active: true},
			{PID: 11, BundleID: "com.microsoft.VSCode", Name: "Code"},
		}
	})
	v.Resize(1133, 820)
	v.Frame()
	v.message(availableScreen)
	v.message(`{"type":"screen-state","available":true,"permission":true,"active":true,"width":1280,"height":800,"fps":60,"tier":4,"codec":"hevc","zoom":2.2,"follow":true}`)
	v.Frame()

	// Dual zoom buttons ("缩放" + "2.2×") must remain intact and distinct.
	zoomToggle := v.bounds("缩放")
	zoomLevel := v.bounds("2.2×")
	if zoomToggle.X+zoomToggle.W > zoomLevel.X+0.5 {
		t.Fatalf("dual zoom controls regressed: toggle=%+v level=%+v", zoomToggle, zoomLevel)
	}

	// Collapsing Touch Bar in fullscreen shrinks the bottom deck height to prioritize desktop canvas.
	barBefore := v.bounds("全屏底栏")
	// Even when phone theme is "light", fullscreen Touch Bar harmonizes with dark desktop backdrop in cool Slate (#11161F).
	fsDeckPx := v.Image().RGBAAt(int(barBefore.X+12), int(barBefore.Y+10))
	if fsDeckPx.R > 45 || fsDeckPx.G > 50 || fsDeckPx.B < fsDeckPx.R {
		t.Fatalf("expected cool Dark Slate fullscreen Touch Bar deck, got %+v", fsDeckPx)
	}
	v.click("收起快捷栏")
	barAfter := v.bounds("全屏底栏")
	if barAfter.H >= barBefore.H-20 {
		t.Fatalf("expected collapsing Touch Bar in fullscreen to reclaim >=20pt height: before=%.1f after=%.1f", barBefore.H, barAfter.H)
	}
	v.click("展开快捷栏")
	v.bounds("展开控制条")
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
	if !v.HasText("🔒 密码") {
		t.Fatalf("expected compact secure micro-badge 🔒 密码, got texts=%v", v.Texts())
	}
	if badge := v.bounds("键盘状态徽章"); badge.W > 96 {
		t.Fatalf("expected compact portrait secure micro-badge width <=96pt, got %.1f (%+v)", badge.W, badge)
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
	v.bounds("复制剪贴板")
	v.click("复制剪贴板")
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

	// 4. Open clipboard sheet via top-bar 跨端剪贴板 icon button, verify 4-mode switcher, manual push & pull commands.
	topBtn := v.bounds("跨端剪贴板")
	if topBtn.W != 36 || topBtn.H != 36 {
		t.Fatalf("expected 36x36 top-bar clipboard button, got %+v", topBtn)
	}
	v.click("跨端剪贴板")
	if !a.clip.sheetOpen || !v.HasText("智能防冲突") {
		t.Fatalf("expected clipboard sheet open with smart badge, open=%v texts=%v", a.clip.sheetOpen, v.Texts())
	}

	// Test all 4 interactive clipboard sync mode buttons: 自动 / 手动 / 关闭 / 智能.
	for _, tc := range []struct {
		label string
		mode  domain.ClipboardSyncMode
		badge string
	}{
		{"自动", domain.ClipboardSyncAuto, "全自动"},
		{"手动", domain.ClipboardSyncManual, "仅手动"},
		{"关闭", domain.ClipboardSyncOff, "已关闭"},
		{"智能", domain.ClipboardSyncSmart, "智能防冲突"},
	} {
		v.messages = nil
		v.click(tc.label)
		if a.clip.mode != tc.mode {
			t.Fatalf("after clicking %s: expected mode=%s got=%s", tc.label, tc.mode, a.clip.mode)
		}
		if !v.HasText(tc.badge) {
			t.Fatalf("after clicking %s: expected badge %q, texts=%v", tc.label, tc.badge, v.Texts())
		}
		if len(v.messages) != 1 || v.messages[0].Type != "clipboard-set-mode" || v.messages[0].Mode != string(tc.mode) {
			t.Fatalf("after clicking %s: expected clipboard-set-mode(%s), got %+v", tc.label, tc.mode, v.messages)
		}
		ch, encoded := v.messages[0].encode()
		if ch != "control" || string(encoded) != fmt.Sprintf(`{"type":"clipboard-set-mode","mode":%q}`, string(tc.mode)) {
			t.Fatalf("unexpected wire encoding for clipboard-set-mode: ch=%s payload=%s", ch, encoded)
		}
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

func TestSingleUnifiedAttachEntryVoiceAndKeyboard(t *testing.T) {
	v := render(t, nil)
	a := v.remote

	// Voice mode: strictly ONE 传图或文件 button (left of Voice CTA).
	voiceAttach := v.bounds("传图或文件")
	voiceCTA := v.bounds("轻点说话")
	if voiceAttach.W != 50 || voiceAttach.X+voiceAttach.W >= voiceCTA.X {
		t.Fatalf("expected 50pt attach button left of voice CTA: attach=%+v voice=%+v", voiceAttach, voiceCTA)
	}
	v.click("传图或文件")
	if a.tools != "传图/文件" {
		t.Fatalf("expected attach chooser open, tools=%q", a.tools)
	}
	v.bounds("照片")
	v.bounds("文件")
	v.click("关闭")
	if a.tools != "" {
		t.Fatalf("expected attach chooser closed, tools=%q", a.tools)
	}

	// Switch to keyboard mode: still strictly ONE 传图或文件 button in the keyboard toolbar.
	v.click("展开键盘")
	if a.composerModeValue() != "keyboard" {
		t.Fatalf("expected keyboard mode, got %s", a.composerModeValue())
	}
	kbdAttach := v.bounds("传图或文件")
	if kbdAttach.W < 44 || kbdAttach.H < 44 {
		t.Fatalf("unexpected keyboard attach target: %+v", kbdAttach)
	}
	v.click("传图或文件")
	if a.tools != "传图/文件" {
		t.Fatalf("expected keyboard attach chooser open, tools=%q", a.tools)
	}
	v.bounds("照片")
	v.bounds("文件")
}

func TestPortraitDesktopRestoresDualTouchBarAndKeepsBottomFiveKeys(t *testing.T) {
	v := render(t, func(a *app) {
		a.pad.apps = []application{
			{PID: 10, BundleID: "com.apple.Safari", Name: "Safari", Active: true},
			{PID: 11, BundleID: "com.microsoft.VSCode", Name: "Code"},
		}
	})
	v.Resize(402, 874)
	v.SetInsets(59, 0, 34, 0)
	v.Frame()
	v.message(availableScreen)
	v.message(`{"type":"screen-state","available":true,"permission":true,"active":true,"width":1920,"height":1200,"fps":60,"tier":3,"codec":"hevc","zoom":2.2,"follow":true}`)
	v.Frame()

	// 1. Bottom 5-key row + voice bar remain 100% intact.
	for _, want := range []string{"展开键盘", "导航", "⌫", "Esc", "⌘", "传图或文件", "轻点说话", "回车"} {
		v.bounds(want)
	}
	// 2. Full 2-tier Touch Bar Deck is explicitly visible above the 5-key row (apps + Touch Bar + Control Strip).
	v.bounds("Safari")
	v.bounds("Code")
	v.bounds("聚焦")
	v.bounds("查找")
	v.bounds("展开控制条")
	v.bounds("截屏")

	// Expanding System Control Strip works in place.
	v.click("展开控制条")
	v.Frame()
	v.bounds("亮度加")
	v.bounds("锁屏")
	v.click("收起控制条")
	v.Frame()

	// 3. Collapsing Touch Bar reclaims ~40pt directly back into the flexible desktop stage!
	stageBefore := v.bounds("桌面画面")
	barBefore := v.bounds("全屏底栏")
	v.click("收起快捷栏")
	v.Frame()
	stageAfter := v.bounds("桌面画面")
	barAfter := v.bounds("全屏底栏")
	if barAfter.H >= barBefore.H-28 {
		t.Fatalf("expected portrait Touch Bar collapse to shrink deck >=28pt: before=%.1f after=%.1f", barBefore.H, barAfter.H)
	}
	if stageAfter.H <= stageBefore.H+28 {
		t.Fatalf("expected collapsing Touch Bar to return height to flexible stage: before=%.1f after=%.1f", stageBefore.H, stageAfter.H)
	}

	// Expanding restores the full 2-tier Touch Bar Deck.
	v.click("展开快捷栏")
	v.Frame()
	v.bounds("查找")
	v.bounds("展开控制条")
}
