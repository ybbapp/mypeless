package mobileapp

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"reflect"
	"runtime"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/i18n"
)

const (
	inputMirrorDebounce       = 90 * time.Millisecond
	inputMirrorEchoGuard      = 250 * time.Millisecond
	secureAutoDismissWindow   = 1500 * time.Millisecond
	focusBannerIdleDimDelay   = 3 * time.Second
	keyboardSwipeDismissMinPt = float32(36)

	touchBarPrefKey         = "mobile-touchbar-prefs"
	clipboardHistoryLimit   = 10
	clipboardBannerDuration = 8 * time.Second
)

type touchBarPrefs struct {
	Collapsed bool `json:"collapsed,omitempty"`
}

type touchBarState struct {
	hasRemote          bool
	stripExpanded      bool
	collapsed          bool
	singleRowCollapsed bool
	prefsLoaded        bool
	singleRowMode      string // "apps" or "bar" in single-row fullscreen bar
	state              domain.TouchBarState
	loadPrefsFn        func() ([]byte, error)
	savePrefsFn        func([]byte) error
}

type inputMirrorState struct {
	seen              bool
	state             domain.InputMirrorSnapshot
	screenLocked      bool
	secureSubmitAt    time.Time
	hasSelection      bool
	applyingRemote    bool
	hasSavedDraft     bool
	savedDraft        string
	dirty             bool
	lastLocalEditAt   time.Time
	lastSentAt        time.Time
	lastSentBaseRev   uint64
	lastKnownText     string
	lastKnownSelStart int
	lastKnownSelEnd   int
	debounceCancel    func()
	pendingRemote     *domain.InputMirrorSnapshot
}

type clipboardSyncState struct {
	mode            domain.ClipboardSyncMode
	history         []domain.ClipboardSyncItem
	banner          *domain.ClipboardSyncItem
	bannerAutoWrite bool
	bannerCancel    func()
	sheetOpen       bool
}

// Curated default Touch Bar actions shown when the desktop host has not yet
// pushed an app-specific touchbar-state (mirrors the cleaned general scene with
// zero overlap against the bottom 5-key bar and System Control Strip).
var defaultTouchBarShortcuts = []domain.TouchBarItem{
	{
		ID:        "mac-spotlight",
		Label:     "聚焦",
		Short:     "聚焦",
		Icon:      "search",
		Kind:      domain.TouchBarKindKey,
		Key:       "space",
		Modifiers: []domain.RemoteModifier{domain.RemoteCmd},
		Group:     domain.TouchBarGroupApp,
	},
	{
		ID:        "mac-find",
		Label:     "查找",
		Short:     "查找",
		Icon:      "file-search",
		Kind:      domain.TouchBarKindKey,
		Key:       "f",
		Modifiers: []domain.RemoteModifier{domain.RemoteCmd},
		Group:     domain.TouchBarGroupApp,
	},
	{
		ID:        "mac-save",
		Label:     "保存",
		Short:     "保存",
		Icon:      "save",
		Kind:      domain.TouchBarKindKey,
		Key:       "s",
		Modifiers: []domain.RemoteModifier{domain.RemoteCmd},
		Group:     domain.TouchBarGroupApp,
	},
	{
		ID:     "mac-ai-polish",
		Label:  "AI 润色",
		Short:  "润色",
		Icon:   "sparkles",
		Kind:   domain.TouchBarKindAI,
		Action: domain.TouchBarAIPolishSelection,
		Accent: true,
		Group:  domain.TouchBarGroupApp,
	},
	{
		ID:     "mac-ai-translate",
		Label:  "AI 翻译",
		Short:  "翻译",
		Icon:   "languages",
		Kind:   domain.TouchBarKindAI,
		Action: domain.TouchBarAITranslateSelection,
		Accent: true,
		Group:  domain.TouchBarGroupApp,
	},
}

func (a *app) currentTime() time.Time {
	if a.now != nil {
		return a.now()
	}
	return time.Now()
}

func (a *app) scheduleTimer(d time.Duration, fn func()) func() {
	if fn == nil {
		return nil
	}
	if a.after != nil {
		return a.after(d, fn)
	}
	if a.window != nil {
		t := time.AfterFunc(d, func() {
			if a.window != nil {
				a.window.Update(fn)
			}
		})
		return func() { t.Stop() }
	}
	return nil
}

func (a *app) bumpTouchBar() {
	if a.touchBarTick != nil {
		a.touchBarTick.Set(a.touchBarTick.Peek() + 1)
	}
}

func (a *app) bumpMirror() {
	if a.mirrorTick != nil {
		a.mirrorTick.Set(a.mirrorTick.Peek() + 1)
	}
}

func (a *app) bumpClipboard() {
	if a.clipTick != nil {
		a.clipTick.Set(a.clipTick.Peek() + 1)
	}
}

func (a *app) resetTouchBarAndMirror() {
	a.touchBar.hasRemote = false
	a.touchBar.stripExpanded = false
	a.touchBar.state = domain.TouchBarState{}
	a.bumpTouchBar()

	a.resetInputMirrorState()

	// Preserve the 10-item clipboard history ring across reconnects,
	// only clearing transient banner and floating sheet UI.
	a.dismissClipboardBanner()
	a.closeClipboardSheet()
}

// ---------- 1. Dynamic Touch Bar ----------

func sanitizeMobileTouchBarItem(item domain.TouchBarItem, defaultGroup string) (domain.TouchBarItem, bool) {
	if clean, ok := domain.SanitizeTouchBarItem(item, defaultGroup); ok {
		return clean, true
	}
	// Accept forward-compatible AI/action items emitted by newer desktop builds
	// as long as label and action token are non-empty and free of NUL bytes.
	out := domain.TouchBarItem{
		ID:     strings.TrimSpace(item.ID),
		Label:  strings.TrimSpace(item.Label),
		Short:  strings.TrimSpace(item.Short),
		Icon:   strings.TrimSpace(item.Icon),
		Kind:   domain.TouchBarItemKind(strings.ToLower(strings.TrimSpace(string(item.Kind)))),
		Action: strings.ToLower(strings.TrimSpace(item.Action)),
		Accent: item.Accent,
		Group:  strings.ToLower(strings.TrimSpace(item.Group)),
	}
	if out.Group == "" {
		out.Group = defaultGroup
	}
	if out.Label == "" || strings.ContainsRune(out.Label, 0) || strings.ContainsRune(out.Action, 0) {
		return domain.TouchBarItem{}, false
	}
	if out.ID == "" {
		out.ID = string(out.Kind) + "-" + out.Action
	}
	switch out.Kind {
	case domain.TouchBarKindAI, domain.TouchBarKindAction:
		if out.Action == "" {
			return domain.TouchBarItem{}, false
		}
		return out, true
	default:
		return domain.TouchBarItem{}, false
	}
}

func sanitizeTouchBarList(items []domain.TouchBarItem, defaultGroup string) []domain.TouchBarItem {
	if len(items) == 0 {
		return nil
	}
	out := make([]domain.TouchBarItem, 0, min(len(items), 16))
	for _, raw := range items {
		clean, ok := sanitizeMobileTouchBarItem(raw, defaultGroup)
		if !ok {
			continue
		}
		out = append(out, clean)
		if len(out) >= 16 {
			break
		}
	}
	return out
}

func (a *app) receiveTouchBarState(incoming *domain.TouchBarState) {
	if incoming == nil {
		return
	}
	a.touchBar.hasRemote = true
	a.touchBar.state = domain.TouchBarState{
		Enabled:       incoming.Enabled,
		AppName:       strings.TrimSpace(incoming.AppName),
		BundleID:      strings.TrimSpace(incoming.BundleID),
		ProfileID:     strings.TrimSpace(incoming.ProfileID),
		ProfileName:   strings.TrimSpace(incoming.ProfileName),
		AppItems:      sanitizeTouchBarList(incoming.AppItems, domain.TouchBarGroupApp),
		MypelessItems: sanitizeTouchBarList(incoming.MypelessItems, domain.TouchBarGroupMypeless),
	}
	a.bumpTouchBar()
}

func (a *app) touchBarVisible() bool {
	if a.touchBar.hasRemote && !a.touchBar.state.Enabled {
		return false
	}
	return true
}

func (a *app) touchBarItemsForDisplay() []domain.TouchBarItem {
	var items []domain.TouchBarItem
	if a.touchBar.hasRemote && len(a.touchBar.state.AppItems) > 0 {
		items = a.touchBar.state.AppItems
	} else {
		items = defaultTouchBarShortcuts
	}
	if !a.desktop.open {
		return items
	}
	filtered := make([]domain.TouchBarItem, 0, len(items))
	for _, item := range items {
		if item.Kind == domain.TouchBarKindAction && item.Action == domain.TouchBarActionScreen {
			continue
		}
		filtered = append(filtered, item)
	}
	return filtered
}

func (a *app) ensureTouchBarPrefsLoaded() {
	if a.touchBar.prefsLoaded {
		return
	}
	a.touchBar.prefsLoaded = true
	var (
		data []byte
		err  error
	)
	if a.touchBar.loadPrefsFn != nil {
		data, err = a.touchBar.loadPrefsFn()
	} else if a.window != nil {
		data, err = mygo.Secrets.Get(touchBarPrefKey)
	}
	if err != nil || len(data) == 0 {
		return
	}
	var p touchBarPrefs
	if json.Unmarshal(data, &p) == nil {
		a.touchBar.collapsed = p.Collapsed
	}
}

func (a *app) setTouchBarCollapsed(collapsed bool) {
	a.touchBar.prefsLoaded = true
	a.touchBar.collapsed = collapsed
	if collapsed {
		a.touchBar.stripExpanded = false
	}
	data, _ := json.Marshal(touchBarPrefs{Collapsed: collapsed})
	if a.touchBar.savePrefsFn != nil {
		_ = a.touchBar.savePrefsFn(data)
	} else if a.window != nil {
		_ = mygo.Secrets.Set(touchBarPrefKey, data)
	}
	a.bumpTouchBar()
}

func (a *app) touchBarCollapsed() bool {
	a.ensureTouchBarPrefsLoaded()
	return a.touchBar.collapsed
}

func mapTouchBarIcon(icon string) string {
	switch strings.ToLower(strings.TrimSpace(icon)) {
	case "copy":
		return "copy"
	case "clipboard-paste", "paste":
		return "clipboard-paste"
	case "clipboard":
		return "clipboard"
	case "undo":
		return "undo"
	case "redo":
		return "redo"
	case "search":
		return "search"
	case "file-search":
		return "file-search"
	case "spaces", "layout-grid":
		return "spaces"
	case "plus":
		return "plus"
	case "x", "close":
		return "close"
	case "refresh", "refresh-cw":
		return "refresh"
	case "rotate-ccw":
		return "rotate-ccw"
	case "play":
		return "play"
	case "play-pause":
		return "play-pause"
	case "skip-back", "prev":
		return "skip-back"
	case "skip-forward", "next":
		return "skip-forward"
	case "rewind":
		return "rewind"
	case "fast-forward":
		return "fast-forward"
	case "vol-up", "volume", "volume-2":
		return "vol-up"
	case "vol-down", "volume-1":
		return "vol-down"
	case "vol-mute", "mute", "volume-x":
		return "vol-mute"
	case "brightness-down", "sun-dim":
		return "brightness-down"
	case "brightness-up", "sun":
		return "brightness-up"
	case "arrow-left":
		return "arrow-left"
	case "arrow-right":
		return "arrow-right"
	case "arrow-up":
		return "arrow-up"
	case "arrow-down":
		return "arrow-down"
	case "arrow-right-to-line":
		return "arrow-right-to-line"
	case "corner-down-left", "enter":
		return "enter"
	case "send":
		return "send"
	case "globe":
		return "globe"
	case "command":
		return "command"
	case "code":
		return "code"
	case "terminal":
		return "terminal"
	case "square-stop", "stop":
		return "stop"
	case "eraser":
		return "eraser"
	case "delete", "backspace":
		return "backspace"
	case "folder":
		return "folder"
	case "folder-plus":
		return "folder-plus"
	case "pencil":
		return "pencil"
	case "app-window":
		return "app-window"
	case "check-square":
		return "check-square"
	case "maximize":
		return "maximize"
	case "trash":
		return "trash"
	case "sparkles":
		return "sparkles"
	case "languages":
		return "languages"
	case "eye":
		return "eye"
	case "save":
		return "save"
	case "panel-left":
		return "panel-left"
	case "share":
		return "share"
	case "mic":
		return "mic"
	case "monitor":
		return "monitor"
	case "upload":
		return "upload"
	case "screenshot", "crop":
		return "screenshot"
	case "lock":
		return "lock"
	case "chevron-up":
		return "chevron-up"
	case "chevron-down":
		return "chevron-down"
	case "chevron-left":
		return "chevron-left"
	case "chevron-right":
		return "chevron-right"
	default:
		return ""
	}
}

func (a *app) executeTouchBarItem(item domain.TouchBarItem) bool {
	a.lastActivity = a.currentTime()
	if a.pad.haptic != nil {
		a.pad.haptic.Light()
	}
	switch item.Kind {
	case domain.TouchBarKindKey:
		if !a.canControl() {
			return false
		}
		mods := make([]string, 0, len(item.Modifiers))
		for _, m := range item.Modifiers {
			mods = append(mods, string(m))
		}
		return a.pad.send(command{Type: "key", Key: item.Key, Modifiers: mods})
	case domain.TouchBarKindMedia:
		if !a.canControl() {
			return false
		}
		if item.Action == "vol-up" || item.Action == "vol-down" || item.Action == "mute" {
			return a.triggerVolumeMedia(item.Action)
		}
		return a.pad.send(command{Type: "media", Action: item.Action})
	case domain.TouchBarKindAI:
		if !a.canControl() {
			return false
		}
		return a.pad.send(command{Type: "touchbar-action", Kind: "ai", Action: item.Action})
	case domain.TouchBarKindAction:
		switch item.Action {
		case domain.TouchBarActionVoice:
			state := a.voiceControls()
			if state.recording || state.starting {
				a.stopVoice("stop")
			} else {
				if a.muted {
					a.setMuted(false)
				}
				a.startVoice()
			}
			return true
		case domain.TouchBarActionScreen:
			if a.desktop.open {
				a.closeScreen()
			} else {
				a.openScreen()
			}
			return true
		case domain.TouchBarActionFileDrop:
			if a.tools == "传图/文件" {
				a.setTools("")
			} else {
				a.setTools("传图/文件")
			}
			return true
		case domain.TouchBarActionClipboardSync:
			a.toggleClipboardSheet()
			return true
		case domain.TouchBarActionInputMirror:
			a.openKeyboardFromMirror()
			return true
		default:
			if !a.canControl() {
				return false
			}
			return a.pad.send(command{Type: "touchbar-action", Kind: "action", Action: item.Action})
		}
	default:
		return false
	}
}

type touchBarPalette struct {
	deckBg        s.Color
	deckBorder    s.Color
	keyBg         s.Color
	keyPressedBg  s.Color
	keyBorder     s.Color
	keyFg         s.Color
	keyIconFg     s.Color
	accentBg      s.Color
	accentBorder  s.Color
	accentFg      s.Color
	dangerBg      s.Color
	dangerBorder  s.Color
	dangerFg      s.Color
	warningBg     s.Color
	warningBorder s.Color
	warningFg     s.Color
	recessedBg    s.Color
	recessedFg    s.Color
	tabActiveBg   s.Color
	tabActiveBd   s.Color
	tabActiveFg   s.Color
	tabInactiveFg s.Color
	hairline      s.Color
	accentDot     s.Color
}

func makeTouchBarPalette(dark bool) touchBarPalette {
	th := remotePalette(dark)
	if dark {
		return touchBarPalette{
			deckBg:        th.StageBg,
			deckBorder:    th.BorderStrong,
			keyBg:         th.ControlBg,
			keyPressedBg:  th.ControlActive,
			keyBorder:     th.BorderSubtle,
			keyFg:         th.Text,
			keyIconFg:     s.Hex("#CBD5E1"),
			accentBg:      th.AccentSoft,
			accentBorder:  th.Accent.Alpha(0.36),
			accentFg:      th.AccentText,
			dangerBg:      th.DangerSoft,
			dangerBorder:  th.Danger.Alpha(0.38),
			dangerFg:      th.DangerText,
			warningBg:     th.WarningSoft,
			warningBorder: th.Warning.Alpha(0.42),
			warningFg:     th.WarningText,
			recessedBg:    th.FloatingBg,
			recessedFg:    th.TextMuted,
			tabActiveBg:   th.AccentSoft,
			tabActiveBd:   th.Accent.Alpha(0.34),
			tabActiveFg:   th.AccentText,
			tabInactiveFg: th.TextMuted,
			hairline:      th.BorderSubtle,
			accentDot:     th.Accent,
		}
	}
	return touchBarPalette{
		deckBg:        th.Surface,
		deckBorder:    th.BorderStrong,
		keyBg:         th.Canvas,
		keyPressedBg:  th.ControlActive,
		keyBorder:     th.BorderSubtle,
		keyFg:         th.Text,
		keyIconFg:     s.Hex("#334155"),
		accentBg:      th.AccentSoft,
		accentBorder:  th.Accent.Alpha(0.28),
		accentFg:      th.AccentText,
		dangerBg:      th.DangerSoft,
		dangerBorder:  th.Danger.Alpha(0.30),
		dangerFg:      th.DangerText,
		warningBg:     th.WarningSoft,
		warningBorder: th.Warning.Alpha(0.36),
		warningFg:     th.WarningText,
		recessedBg:    th.ControlActive,
		recessedFg:    th.TextMuted,
		tabActiveBg:   th.AccentSoft,
		tabActiveBd:   th.Accent.Alpha(0.28),
		tabActiveFg:   th.AccentText,
		tabInactiveFg: th.TextMuted,
		hairline:      th.BorderSubtle,
		accentDot:     th.Accent,
	}
}

func (a *app) renderTouchBarDisplayPills(compact bool, pal touchBarPalette) {
	displays := a.desktop.state.Displays
	if len(displays) < 2 {
		return
	}
	pillH := float32(32)
	fontSize := float32(12)
	padH := float32(10)
	divH := float32(20)
	if compact {
		pillH = 28
		fontSize = 11.5
		padH = 8
		divH = 16
	}
	for _, raw := range displays {
		d := raw
		title := d.Name
		if title == "" {
			title = fmt.Sprintf("屏%d", d.ID)
		}
		bg := pal.keyBg
		border := pal.keyBorder
		fg := pal.keyFg
		if d.Active {
			bg = pal.accentBg
			border = pal.accentBorder
			fg = pal.accentFg
		} else if !d.Enabled {
			bg = pal.recessedBg
			border = pal.hairline
			fg = pal.recessedFg
			title += "·关"
		}
		ui.Box().KeepFocus().Role(ui.RoleButton).Label(title).OnClick(func() {
			a.selectDisplay(d.ID)
		}).Style(
			s.Height(pillH), s.Padding(0, padH), s.NoShrink(true),
			s.Radius(radiusControl), s.Background(bg),
			s.BorderWidth(1), s.BorderColor(border),
			s.Align(s.Center), s.Justify(s.Center),
			s.Pressed(s.Scale(.94)),
			ui.Animate(&ui.Transition{Pose: true, Animation: ui.Animation{Duration: 90 * time.Millisecond}}),
		).Children(func() {
			ui.Text(title).Style(s.FontSize(fontSize), s.FontWeight(s.Semibold), s.TextColor(fg), s.MaxLines(1))
		})
	}
	if a.hasDisabledDisplays() {
		ui.Box().KeepFocus().Role(ui.RoleButton).Label("恢复多屏").OnClick(func() {
			a.restoreDisplays()
		}).Style(
			s.Height(pillH), s.Padding(0, padH), s.NoShrink(true),
			s.Radius(radiusControl),
			s.Background(pal.warningBg),
			s.BorderWidth(1), s.BorderColor(pal.warningBorder),
			s.Align(s.Center), s.Justify(s.Center),
			s.Pressed(s.Scale(.94)),
			ui.Animate(&ui.Transition{Pose: true, Animation: ui.Animation{Duration: 90 * time.Millisecond}}),
		).Children(func() {
			ui.Text("恢复多屏").Style(s.FontSize(fontSize), s.FontWeight(s.Semibold), s.TextColor(pal.warningFg), s.MaxLines(1))
		})
	} else if a.desktop.soloConfirmArmed {
		ui.Box().KeepFocus().Role(ui.RoleButton).Label("确认仅此屏").OnClick(func() {
			a.soloDisplay(a.activeDisplayID())
		}).Style(
			s.Height(pillH), s.Padding(0, padH), s.NoShrink(true),
			s.Radius(radiusControl),
			s.Background(pal.dangerBg),
			s.BorderWidth(1), s.BorderColor(pal.dangerBorder),
			s.Align(s.Center), s.Justify(s.Center),
			s.Pressed(s.Scale(.94)),
			ui.Animate(&ui.Transition{Pose: true, Animation: ui.Animation{Duration: 90 * time.Millisecond}}),
		).Children(func() {
			ui.Text("确认仅此屏").Style(s.FontSize(fontSize), s.FontWeight(s.Semibold), s.TextColor(pal.dangerFg), s.MaxLines(1))
		})
		ui.Box().KeepFocus().Role(ui.RoleButton).Label("取消仅此屏").OnClick(func() {
			a.cancelSoloDisplayConfirm()
		}).Style(
			s.Height(pillH), s.Padding(0, padH), s.NoShrink(true),
			s.Radius(radiusControl),
			s.Background(pal.recessedBg),
			s.BorderWidth(1), s.BorderColor(pal.keyBorder),
			s.Align(s.Center), s.Justify(s.Center),
			s.Pressed(s.Scale(.94)),
			ui.Animate(&ui.Transition{Pose: true, Animation: ui.Animation{Duration: 90 * time.Millisecond}}),
		).Children(func() {
			ui.Text("取消").Style(s.FontSize(fontSize), s.FontWeight(s.Semibold), s.TextColor(pal.recessedFg), s.MaxLines(1))
		})
	} else {
		ui.Box().KeepFocus().Role(ui.RoleButton).Label("仅此屏").OnClick(func() {
			a.armSoloDisplayConfirm()
		}).Style(
			s.Height(pillH), s.Padding(0, padH), s.NoShrink(true),
			s.Radius(radiusControl),
			s.Background(pal.recessedBg),
			s.BorderWidth(1), s.BorderColor(pal.keyBorder),
			s.Align(s.Center), s.Justify(s.Center),
			s.Pressed(s.Scale(.94)),
			ui.Animate(&ui.Transition{Pose: true, Animation: ui.Animation{Duration: 90 * time.Millisecond}}),
		).Children(func() {
			ui.Text("仅此屏").Style(s.FontSize(fontSize), s.FontWeight(s.Semibold), s.TextColor(pal.keyFg), s.MaxLines(1))
		})
	}
	ui.Box().Style(s.Width(1), s.Height(divH), s.Background(pal.hairline), s.NoShrink(true))
}

func (a *app) sendTouchBarMedia(ctx *ui.Context, action string) {
	a.lastActivity = ctx.Now()
	if a.canControl() {
		a.pad.send(command{Type: "media", Action: action})
	}
	if a.pad.haptic != nil {
		a.pad.haptic.Light()
	}
}

func (a *app) sendTouchBarSystemKey(ctx *ui.Context, key string, mods ...string) {
	a.lastActivity = ctx.Now()
	if a.canControl() {
		a.pad.send(command{Type: "key", Key: key, Modifiers: mods})
	}
	if a.pad.haptic != nil {
		a.pad.haptic.Light()
	}
}

func (a *app) renderControlStripExpanded(
	ctx *ui.Context,
	pal touchBarPalette,
	compact bool,
	volHasLevel bool,
	volPct int,
	volMuted bool,
) {
	lang := mobileLocale(ctx)
	keyH := float32(32)
	rowH := float32(36)
	iconW := float32(34)
	closeW := float32(30)
	divH := float32(18)
	fontSize := float32(12)
	iconBox := float32(14)
	if compact {
		keyH = 28
		rowH = 28
		iconW = 30
		closeW = 28
		divH = 16
		fontSize = 11.5
		iconBox = 12.5
	}

	stripIconBtn := func(label, icon string, width float32, bg, border, fg s.Color, radius float32, action func()) {
		ui.Box().KeepFocus().Role(ui.RoleButton).Label(label).OnClick(func() {
			a.lastActivity = ctx.Now()
			action()
		}).Style(
			s.Width(width), s.Basis(width), s.Height(keyH), s.Grow(0), s.NoShrink(true),
			s.Radius(radius), s.Background(bg),
			s.BorderWidth(1), s.BorderColor(border),
			s.Align(s.Center), s.Justify(s.Center),
			s.Pressed(s.Scale(.94), s.Background(pal.keyPressedBg)),
			ui.Animate(&ui.Transition{Pose: true, Animation: ui.Animation{Duration: 90 * time.Millisecond}}),
		).Draw(func(p *ui.Painter, r ui.Rect) {
			drawIcon(p, r, icon, fg)
		})
	}

	stripTextBtn := func(label, text, icon string, bg, border, fg s.Color, action func()) {
		ui.Box().KeepFocus().Role(ui.RoleButton).Label(label).OnClick(func() {
			a.lastActivity = ctx.Now()
			action()
		}).Style(
			s.Height(keyH), s.Padding(0, 9), s.NoShrink(true),
			s.Radius(radiusControl), s.Background(bg),
			s.BorderWidth(1), s.BorderColor(border),
			s.Align(s.Center), s.Justify(s.Center),
			s.Pressed(s.Scale(.95), s.Background(pal.keyPressedBg)),
			ui.Animate(&ui.Transition{Pose: true, Animation: ui.Animation{Duration: 90 * time.Millisecond}}),
		).Children(func() {
			ui.Row().Style(s.Align(s.Center), s.Gap(4)).Children(func() {
				if icon != "" {
					ui.Box().Style(s.Width(iconBox), s.Height(iconBox), s.NoShrink(true)).Draw(func(p *ui.Painter, r ui.Rect) {
						drawIcon(p, r, icon, fg)
					})
				}
				ui.Text(text).Style(s.FontSize(fontSize), s.FontWeight(s.Semibold), s.TextColor(fg), s.MaxLines(1))
			})
		})
	}

	divider := func() {
		ui.Box().Style(s.Width(1), s.Height(divH), s.Background(pal.hairline), s.NoShrink(true))
	}

	stripIconBtn(i18n.T(lang, "touchbar.stripCollapse"), "close", closeW, pal.accentBg, pal.accentBorder, pal.accentFg, radiusPill, func() {
		a.touchBar.stripExpanded = false
		if a.pad.haptic != nil {
			a.pad.haptic.Selection()
		}
		a.bumpTouchBar()
	})

	ui.Row().KeepFocus().Style(
		s.Grow(1), s.Basis(0), s.MinWidth(0), s.Height(rowH), s.Gap(4),
		s.Align(s.Center), s.Overflow(s.ScrollX),
	).Children(func() {
		// 1. Brightness controls (macOS NX_KEYTYPE_BRIGHTNESS_DOWN / UP).
		stripIconBtn(i18n.T(lang, "touchbar.brightnessDown"), "brightness-down", iconW, pal.keyBg, pal.keyBorder, pal.keyIconFg, radiusControl, func() {
			a.sendTouchBarMedia(ctx, string(domain.RemoteBrightnessDown))
		})
		stripIconBtn(i18n.T(lang, "touchbar.brightnessUp"), "brightness-up", iconW, pal.keyBg, pal.keyBorder, pal.keyIconFg, radiusControl, func() {
			a.sendTouchBarMedia(ctx, string(domain.RemoteBrightnessUp))
		})
		divider()

		// 2. Volume controls (synced with live desktop volume percentage & mute state).
		stripIconBtn(i18n.T(lang, "touchbar.volumeDown"), "vol-down", iconW, pal.keyBg, pal.keyBorder, pal.keyIconFg, radiusControl, func() {
			a.triggerVolumeMedia(string(domain.RemoteVolumeDown))
			if a.pad.haptic != nil {
				a.pad.haptic.Light()
			}
		})
		stripIconBtn(i18n.T(lang, "touchbar.volumeUp"), "vol-up", iconW, pal.keyBg, pal.keyBorder, pal.keyIconFg, radiusControl, func() {
			a.triggerVolumeMedia(string(domain.RemoteVolumeUp))
			if a.pad.haptic != nil {
				a.pad.haptic.Light()
			}
		})
		muteBg, muteBd, muteFg := pal.keyBg, pal.keyBorder, pal.keyIconFg
		if volMuted {
			muteBg, muteBd, muteFg = pal.dangerBg, pal.dangerBorder, pal.dangerFg
		}
		muteLabel := i18n.T(lang, "touchbar.volumeMute")
		if volHasLevel && !volMuted {
			stripTextBtn(muteLabel, fmt.Sprintf("%d%%", volPct), "vol-mute", muteBg, muteBd, muteFg, func() {
				a.triggerVolumeMedia(string(domain.RemoteMute))
				if a.pad.haptic != nil {
					a.pad.haptic.Light()
				}
			})
		} else {
			stripIconBtn(muteLabel, "vol-mute", iconW, muteBg, muteBd, muteFg, radiusControl, func() {
				a.triggerVolumeMedia(string(domain.RemoteMute))
				if a.pad.haptic != nil {
					a.pad.haptic.Light()
				}
			})
		}
		divider()

		// 3. Media transport controls (Previous / Play-Pause / Next).
		stripIconBtn(i18n.T(lang, "touchbar.mediaPrev"), "skip-back", iconW, pal.keyBg, pal.keyBorder, pal.keyIconFg, radiusControl, func() {
			a.sendTouchBarMedia(ctx, string(domain.RemoteMediaPrev))
		})
		stripIconBtn(i18n.T(lang, "touchbar.mediaPlayPause"), "play-pause", iconW, pal.keyBg, pal.keyBorder, pal.keyIconFg, radiusControl, func() {
			a.sendTouchBarMedia(ctx, string(domain.RemotePlayPause))
		})
		stripIconBtn(i18n.T(lang, "touchbar.mediaNext"), "skip-forward", iconW, pal.keyBg, pal.keyBorder, pal.keyIconFg, radiusControl, func() {
			a.sendTouchBarMedia(ctx, string(domain.RemoteMediaNext))
		})
		divider()

		// 4. Native macOS system controls (Mission Control, Spaces, Area Screenshot, Lock Screen).
		mission := i18n.T(lang, "touchbar.missionControl")
		stripTextBtn(mission, mission, "spaces", pal.keyBg, pal.keyBorder, pal.keyFg, func() {
			a.sendTouchBarSystemKey(ctx, "up", "ctrl")
		})
		stripTextBtn("⌃←", "⌃←", "arrow-left", pal.keyBg, pal.keyBorder, pal.keyFg, func() {
			a.sendTouchBarSystemKey(ctx, "left", "ctrl")
		})
		stripTextBtn("⌃→", "⌃→", "arrow-right", pal.keyBg, pal.keyBorder, pal.keyFg, func() {
			a.sendTouchBarSystemKey(ctx, "right", "ctrl")
		})
		shot := i18n.T(lang, "touchbar.screenshot")
		stripTextBtn(shot, shot, "screenshot", pal.keyBg, pal.keyBorder, pal.keyFg, func() {
			a.sendTouchBarSystemKey(ctx, "4", "cmd", "shift")
		})
		lock := i18n.T(lang, "touchbar.lockScreen")
		stripTextBtn(lock, lock, "lock", pal.keyBg, pal.keyBorder, pal.keyFg, func() {
			a.sendTouchBarSystemKey(ctx, "q", "cmd", "ctrl")
		})
	})
}

func (a *app) renderControlStripCompact(
	ctx *ui.Context,
	pal touchBarPalette,
	compact bool,
	volMuted bool,
) {
	lang := mobileLocale(ctx)
	keyH := float32(32)
	btnW := float32(28)
	expandW := float32(22)
	divH := float32(20)
	if compact {
		keyH = 28
		btnW = 26
		expandW = 22
		divH = 16
	}

	stripIconBtn := func(label, icon string, width float32, bg, border, fg s.Color, radius float32, action func()) {
		ui.Box().KeepFocus().Role(ui.RoleButton).Label(label).OnClick(func() {
			a.lastActivity = ctx.Now()
			action()
		}).Style(
			s.Width(width), s.Basis(width), s.Height(keyH), s.Grow(0), s.NoShrink(true),
			s.Radius(radius), s.Background(bg),
			s.BorderWidth(1), s.BorderColor(border),
			s.Align(s.Center), s.Justify(s.Center),
			s.Pressed(s.Scale(.94), s.Background(pal.keyPressedBg)),
			ui.Animate(&ui.Transition{Pose: true, Animation: ui.Animation{Duration: 90 * time.Millisecond}}),
		).Draw(func(p *ui.Painter, r ui.Rect) {
			drawIcon(p, r, icon, fg)
		})
	}

	// Crisp hairline separating App Scene Actions from System Control Strip.
	ui.Box().Style(s.Width(1), s.Height(divH), s.Background(pal.hairline), s.NoShrink(true))

	ui.Row().KeepFocus().Style(s.Gap(4), s.Align(s.Center), s.NoShrink(true)).Children(func() {
		stripIconBtn(i18n.T(lang, "touchbar.stripExpand"), "chevron-left", expandW, pal.recessedBg, pal.keyBorder, pal.recessedFg, radiusPill, func() {
			a.touchBar.stripExpanded = true
			if a.pad.haptic != nil {
				a.pad.haptic.Selection()
			}
			a.bumpTouchBar()
		})
		stripIconBtn(i18n.T(lang, "touchbar.mediaPlayPause"), "play-pause", btnW, pal.keyBg, pal.keyBorder, pal.keyIconFg, radiusControl, func() {
			a.sendTouchBarMedia(ctx, string(domain.RemotePlayPause))
		})
		muteBg, muteBd, muteFg := pal.keyBg, pal.keyBorder, pal.keyIconFg
		if volMuted {
			muteBg, muteBd, muteFg = pal.dangerBg, pal.dangerBorder, pal.dangerFg
		}
		stripIconBtn(i18n.T(lang, "touchbar.volumeMute"), "vol-mute", btnW, muteBg, muteBd, muteFg, radiusControl, func() {
			a.triggerVolumeMedia(string(domain.RemoteMute))
			if a.pad.haptic != nil {
				a.pad.haptic.Light()
			}
		})
		if !compact {
			stripIconBtn(i18n.T(lang, "touchbar.screenshot"), "screenshot", btnW, pal.keyBg, pal.keyBorder, pal.keyIconFg, radiusControl, func() {
				a.sendTouchBarSystemKey(ctx, "4", "cmd", "shift")
			})
		}
	})
}

func (a *app) unifiedTouchBarDeck() {
	a.renderTouchBarDeck(false)
}

func (a *app) renderTouchBarDeck(forceDark bool) {
	ctx := ui.Current()
	type deckStateKey struct {
		apps          [8]application
		tbTick        int
		volHasLevel   bool
		volPct        int
		volMuted      bool
		collapsed     bool
		stripExpanded bool
		dark          bool
	}
	ui.DynamicOn(func() deckStateKey {
		a.revision.Get()
		var apps [8]application
		copy(apps[:], a.pad.apps)
		tb := 0
		if a.touchBarTick != nil {
			tb = a.touchBarTick.Get()
		}
		if a.volumeHUDTick != nil {
			a.volumeHUDTick.Get()
		}
		volPct := int(a.volumeHUD.level*100 + 0.5)
		dark := forceDark || ctx.Theme().Dark
		return deckStateKey{
			apps:          apps,
			tbTick:        tb,
			volHasLevel:   a.volumeHUD.hasLevel,
			volPct:        volPct,
			volMuted:      a.volumeHUD.hasLevel && a.volumeHUD.muted,
			collapsed:     a.touchBarCollapsed(),
			stripExpanded: a.touchBar.stripExpanded,
			dark:          dark,
		}
	}, func(st deckStateKey) {
		showApps := len(a.pad.apps) > 0
		showTouchBar := a.touchBarVisible()
		if !showApps && !showTouchBar {
			return
		}

		fadeAttr := s.Dynamic(func() s.Attr {
			if !forceDark && a.toolsSig != nil && a.toolsSig.Get() != "" {
				return s.Opacity(0)
			}
			return s.Opacity(1)
		})

		lang := mobileLocale(ctx)
		pal := makeTouchBarPalette(st.dark)
		limit := min(len(a.pad.apps), 8)

		renderAppTabs := func() {
			for _, item := range a.pad.apps[:limit] {
				appItem := item
				tabBg := s.Transparent
				tabBorder := s.Transparent
				tabFg := pal.tabInactiveFg
				borderW := float32(0)
				if appItem.Active {
					tabBg = pal.tabActiveBg
					tabBorder = pal.tabActiveBd
					tabFg = pal.tabActiveFg
					borderW = 1
				}
				ui.Box().KeepFocus().Role(ui.RoleButton).Label(appItem.Name).OnClick(func() {
					a.lastActivity = ctx.Now()
					a.pad.send(command{Type: "activate-app", PID: appItem.PID, BundleID: appItem.BundleID})
					if a.pad.haptic != nil {
						a.pad.haptic.Selection()
					}
				}).Style(
					s.Height(26), s.Padding(0, 10),
					s.Background(tabBg), s.BorderWidth(borderW), s.BorderColor(tabBorder),
					s.Radius(radiusControl), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
					s.Pressed(s.Scale(.96)),
					ui.Animate(&ui.Transition{Pose: true, Animation: ui.Animation{Duration: 90 * time.Millisecond}}),
				).Children(func() {
					ui.Row().Style(s.Align(s.Center), s.Gap(5)).Children(func() {
						if appItem.Active {
							ui.Box().Style(s.Width(4), s.Height(4), s.Radius(radiusPill), s.Background(pal.accentDot), s.NoShrink(true))
						}
						ui.Text(appItem.Name).Style(s.FontSize(11.5), s.FontWeight(s.Semibold), s.TextColor(tabFg), s.MaxLines(1))
					})
				})
			}
		}

		// When Touch Bar is explicitly disabled on Mac, render ONLY the slim App Switcher row cleanly.
		if !showTouchBar {
			ui.Row().KeepFocus().Style(
				s.Width(s.Fill), s.Height(30), s.Gap(4), s.Align(s.Center),
				s.Overflow(s.ScrollX), s.NoShrink(true), fadeAttr,
			).Children(renderAppTabs)
			return
		}

		renderCollapseToggle := func(expanded bool) {
			label := i18n.T(lang, "touchbar.collapse")
			icon := "chevron-up"
			bg := pal.recessedBg
			border := pal.keyBorder
			fg := pal.recessedFg
			if !expanded {
				label = i18n.T(lang, "touchbar.expand")
				icon = "chevron-down"
				bg = pal.accentBg
				border = pal.accentBorder
				fg = pal.accentFg
			}
			ui.Box().KeepFocus().Role(ui.RoleButton).Label(label).OnClick(func() {
				a.lastActivity = ctx.Now()
				a.setTouchBarCollapsed(expanded)
				if a.pad.haptic != nil {
					a.pad.haptic.Selection()
				}
			}).Style(
				s.Height(24), s.Padding(0, 8), s.NoShrink(true),
				s.Radius(radiusPill), s.Background(bg),
				s.BorderWidth(1), s.BorderColor(border),
				s.Align(s.Center), s.Justify(s.Center),
				s.Pressed(s.Scale(.94)),
				ui.Animate(&ui.Transition{Pose: true, Animation: ui.Animation{Duration: 90 * time.Millisecond}}),
			).Children(func() {
				ui.Row().Style(s.Align(s.Center), s.Gap(4)).Children(func() {
					ui.Box().Style(s.Width(12), s.Height(12), s.NoShrink(true)).Draw(func(p *ui.Painter, r ui.Rect) {
						drawIcon(p, r, icon, fg)
					})
					if !expanded {
						ui.Text(i18n.T(lang, "touchbar.modeBar")).Style(
							s.FontSize(11), s.FontWeight(s.Semibold), s.TextColor(fg), s.MaxLines(1),
						)
					}
				})
			})
		}

		// Adaptive Slate Capsule Deck (3A): follows Light/Dark Slate palette with 16/12/999 radii.
		ui.Column().KeepFocus().Style(
			s.Width(s.Fill), s.Padding(4, 6), s.Gap(4), s.NoShrink(true),
			s.Background(pal.deckBg), s.Radius(radiusSubrow),
			s.BorderWidth(1), s.BorderColor(pal.deckBorder),
			fadeAttr,
		).Children(func() {
			// Upper Tier: App Switcher Tabs + One-Tap Touch Bar Collapse/Expand Toggle (2A).
			if showApps {
				ui.Row().KeepFocus().Style(
					s.Width(s.Fill), s.Height(28), s.Gap(6), s.Align(s.Center), s.NoShrink(true),
				).Children(func() {
					ui.Row().KeepFocus().Style(
						s.Grow(1), s.Basis(0), s.MinWidth(0), s.Height(28), s.Gap(4),
						s.Align(s.Center), s.Overflow(s.ScrollX),
					).Children(renderAppTabs)
					renderCollapseToggle(!st.collapsed)
				})
				if st.collapsed {
					return
				}
				ui.Box().Style(s.Width(s.Fill), s.Height(1), s.Background(pal.hairline), s.NoShrink(true))
			} else if st.collapsed {
				// Collapsed without app tabs: compact single-row expand bar.
				ui.Row().KeepFocus().Style(
					s.Width(s.Fill), s.Height(28), s.Gap(6), s.Align(s.Center), s.Justify(s.SpaceBetween), s.NoShrink(true),
				).Children(func() {
					title := a.touchBar.state.ProfileName
					if title == "" {
						title = i18n.T(lang, "touchbar.modeBar")
					}
					ui.Text(title).Style(
						s.FontSize(11.5), s.FontWeight(s.Semibold), s.TextColor(pal.tabInactiveFg),
						s.Padding(0, 4), s.MaxLines(1),
					)
					renderCollapseToggle(false)
				})
				return
			}

			// Lower Tier: Scene Action Capsules | Expandable Native Mac System Control Strip.
			ui.Row().KeepFocus().Style(
				s.Width(s.Fill), s.Height(36), s.Gap(5), s.Align(s.Center), s.NoShrink(true),
			).Children(func() {
				if st.stripExpanded {
					a.renderControlStripExpanded(ctx, pal, false, st.volHasLevel, st.volPct, st.volMuted)
					return
				}

				if !showApps {
					renderCollapseToggle(true)
				}

				// Left/Main Region: Multi-display quick switcher (when >=2 monitors) + Curated Scene Actions.
				items := a.touchBarItemsForDisplay()
				ui.Row().KeepFocus().Style(
					s.Grow(1), s.Basis(0), s.MinWidth(0), s.Height(36), s.Gap(5),
					s.Align(s.Center), s.Overflow(s.ScrollX),
				).Children(func() {
					a.renderTouchBarDisplayPills(false, pal)
					for _, raw := range items {
						item := raw
						display := item.Label
						if item.Short != "" && utf8.RuneCountInString(item.Label) > 4 {
							display = item.Short
						}
						tbIcon := mapTouchBarIcon(item.Icon)
						bg, border, fg, iconFg := pal.keyBg, pal.keyBorder, pal.keyFg, pal.keyIconFg
						if item.Accent {
							bg, border, fg, iconFg = pal.accentBg, pal.accentBorder, pal.accentFg, pal.accentFg
						}
						ui.Box().KeepFocus().Role(ui.RoleButton).Label(item.Label).OnClick(func() {
							a.executeTouchBarItem(item)
						}).Style(
							s.Height(32), s.Padding(0, 8),
							s.Background(bg), s.BorderWidth(1), s.BorderColor(border),
							s.Radius(radiusControl), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
							s.Pressed(s.Scale(.95), s.Background(pal.keyPressedBg)),
							ui.Animate(&ui.Transition{Pose: true, Animation: ui.Animation{Duration: 90 * time.Millisecond}}),
						).Children(func() {
							ui.Row().Style(s.Align(s.Center), s.Gap(4)).Children(func() {
								if tbIcon != "" {
									ui.Box().Style(s.Width(13), s.Height(13), s.NoShrink(true)).Draw(func(p *ui.Painter, r ui.Rect) {
										drawIcon(p, r, tbIcon, iconFg)
									})
								}
								ui.Text(display).Style(s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(fg), s.MaxLines(1))
							})
						})
					}
				})

				// Right-Pinned Compact System Control Strip: [ < ] [ ⏯ ] [ 🔇 ] [ 截屏 ]
				a.renderControlStripCompact(ctx, pal, false, st.volMuted)
			})
		})
	})
}

// fullscreenSingleRowOLEDDeck renders a single slim 34pt Slate bar for
// landscape viewports whose center vertical slack is 28-71pt (e.g. iPhone 17
// landscape), prioritizing canvas height while keeping one-tap switching
// between Apps, Scene Actions, and the expandable Mac Control Strip.
func (a *app) fullscreenSingleRowOLEDDeck() {
	ctx := ui.Current()
	type deckStateKey struct {
		apps          [8]application
		tbTick        int
		volHasLevel   bool
		volPct        int
		volMuted      bool
		stripExpanded bool
		rowMode       string
		rowCollapsed  bool
	}
	ui.DynamicOn(func() deckStateKey {
		a.revision.Get()
		var apps [8]application
		copy(apps[:], a.pad.apps)
		tb := 0
		if a.touchBarTick != nil {
			tb = a.touchBarTick.Get()
		}
		if a.volumeHUDTick != nil {
			a.volumeHUDTick.Get()
		}
		volPct := int(a.volumeHUD.level*100 + 0.5)
		return deckStateKey{
			apps:          apps,
			tbTick:        tb,
			volHasLevel:   a.volumeHUD.hasLevel,
			volPct:        volPct,
			volMuted:      a.volumeHUD.hasLevel && a.volumeHUD.muted,
			stripExpanded: a.touchBar.stripExpanded,
			rowMode:       a.touchBar.singleRowMode,
			rowCollapsed:  a.touchBar.singleRowCollapsed,
		}
	}, func(st deckStateKey) {
		showApps := len(a.pad.apps) > 0
		showTouchBar := a.touchBarVisible()
		if !showApps && !showTouchBar {
			return
		}

		lang := mobileLocale(ctx)
		pal := makeTouchBarPalette(true)

		// Collapsed state: ultra-slim centered pull-tab [⌃ 快捷] that returns vertical space to the desktop stage.
		if st.rowCollapsed {
			ui.Row().KeepFocus().Style(
				s.Width(s.Fill), s.Height(20), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
			).Children(func() {
				ui.Box().KeepFocus().Role(ui.RoleButton).Label(i18n.T(lang, "touchbar.expand")).OnClick(func() {
					a.lastActivity = ctx.Now()
					a.touchBar.singleRowCollapsed = false
					if a.pad.haptic != nil {
						a.pad.haptic.Selection()
					}
					a.bumpTouchBar()
				}).Style(
					s.Height(18), s.Padding(0, 10), s.NoShrink(true),
					s.Radius(radiusPill), s.Background(pal.deckBg),
					s.BorderWidth(1), s.BorderColor(pal.accentBorder),
					s.Align(s.Center), s.Justify(s.Center),
					s.Pressed(s.Scale(.94)),
				).Children(func() {
					ui.Row().Style(s.Align(s.Center), s.Gap(4)).Children(func() {
						ui.Box().Style(s.Width(10), s.Height(10), s.NoShrink(true)).Draw(func(p *ui.Painter, r ui.Rect) {
							drawIcon(p, r, "chevron-up", pal.accentFg)
						})
						ui.Text(i18n.T(lang, "touchbar.modeBar")).Style(
							s.FontSize(10.5), s.FontWeight(s.Semibold), s.TextColor(pal.accentFg), s.MaxLines(1),
						)
					})
				})
			})
			return
		}

		// Default to "bar" so Touch Bar actions + system Control Strip show immediately.
		activeMode := st.rowMode
		if activeMode != "apps" && activeMode != "bar" {
			if showTouchBar {
				activeMode = "bar"
			} else {
				activeMode = "apps"
			}
		}
		if activeMode == "apps" && !showApps {
			activeMode = "bar"
		}
		if activeMode == "bar" && !showTouchBar {
			activeMode = "apps"
		}

		renderSingleRowCollapseBtn := func() {
			ui.Box().KeepFocus().Role(ui.RoleButton).Label(i18n.T(lang, "touchbar.collapse")).OnClick(func() {
				a.lastActivity = ctx.Now()
				a.touchBar.singleRowCollapsed = true
				a.touchBar.stripExpanded = false
				if a.pad.haptic != nil {
					a.pad.haptic.Selection()
				}
				a.bumpTouchBar()
			}).Style(
				s.Width(24), s.Basis(24), s.Height(28), s.Grow(0), s.NoShrink(true),
				s.Radius(radiusPill), s.Background(pal.recessedBg),
				s.BorderWidth(1), s.BorderColor(pal.keyBorder),
				s.Align(s.Center), s.Justify(s.Center),
				s.Pressed(s.Scale(.94)),
			).Draw(func(p *ui.Painter, r ui.Rect) {
				drawIcon(p, r, "chevron-down", pal.recessedFg)
			})
		}

		ui.Row().KeepFocus().Style(
			s.Width(s.Fill), s.Height(34), s.Padding(3, 5), s.Gap(5),
			s.Align(s.Center), s.NoShrink(true),
			s.Background(pal.deckBg), s.Radius(radiusControl),
			s.BorderWidth(1), s.BorderColor(pal.deckBorder),
		).Children(func() {
			if showApps && showTouchBar {
				modeLabel := i18n.T(lang, "touchbar.switchToBar")
				modeText := i18n.T(lang, "touchbar.modeBar")
				nextMode := "bar"
				if activeMode == "bar" {
					modeLabel = i18n.T(lang, "touchbar.switchToApps")
					modeText = i18n.T(lang, "touchbar.modeApps")
					nextMode = "apps"
				}
				ui.Box().KeepFocus().Role(ui.RoleButton).Label(modeLabel).OnClick(func() {
					a.lastActivity = ctx.Now()
					a.touchBar.singleRowMode = nextMode
					if nextMode == "apps" {
						a.touchBar.stripExpanded = false
					}
					if a.pad.haptic != nil {
						a.pad.haptic.Selection()
					}
					a.bumpTouchBar()
				}).Style(
					s.Height(28), s.Padding(0, 9), s.NoShrink(true),
					s.Radius(radiusControl), s.Background(pal.accentBg),
					s.BorderWidth(1), s.BorderColor(pal.accentBorder),
					s.Align(s.Center), s.Justify(s.Center),
					s.Pressed(s.Scale(.94)),
					ui.Animate(&ui.Transition{Pose: true, Animation: ui.Animation{Duration: 90 * time.Millisecond}}),
				).Children(func() {
					ui.Text(modeText).Style(s.FontSize(11), s.FontWeight(s.Semibold), s.TextColor(pal.accentFg), s.MaxLines(1))
				})
				ui.Box().Style(s.Width(1), s.Height(18), s.Background(pal.hairline), s.NoShrink(true))
			}

			if activeMode == "apps" {
				limit := min(len(a.pad.apps), 8)
				ui.Row().KeepFocus().Style(
					s.Grow(1), s.Basis(0), s.MinWidth(0), s.Height(28), s.Gap(4),
					s.Align(s.Center), s.Overflow(s.ScrollX),
				).Children(func() {
					for _, item := range a.pad.apps[:limit] {
						appItem := item
						tabBg := s.Transparent
						tabBorder := s.Transparent
						tabFg := pal.tabInactiveFg
						borderW := float32(0)
						if appItem.Active {
							tabBg = pal.tabActiveBg
							tabBorder = pal.tabActiveBd
							tabFg = pal.tabActiveFg
							borderW = 1
						}
						ui.Box().KeepFocus().Role(ui.RoleButton).Label(appItem.Name).OnClick(func() {
							a.lastActivity = ctx.Now()
							a.pad.send(command{Type: "activate-app", PID: appItem.PID, BundleID: appItem.BundleID})
							if a.pad.haptic != nil {
								a.pad.haptic.Selection()
							}
						}).Style(
							s.Height(26), s.Padding(0, 9),
							s.Background(tabBg), s.BorderWidth(borderW), s.BorderColor(tabBorder),
							s.Radius(radiusControl), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
							s.Pressed(s.Scale(.96)),
							ui.Animate(&ui.Transition{Pose: true, Animation: ui.Animation{Duration: 90 * time.Millisecond}}),
						).Children(func() {
							ui.Row().Style(s.Align(s.Center), s.Gap(4)).Children(func() {
								if appItem.Active {
									ui.Box().Style(s.Width(4), s.Height(4), s.Radius(radiusPill), s.Background(pal.accentDot), s.NoShrink(true))
								}
								ui.Text(appItem.Name).Style(s.FontSize(11.5), s.FontWeight(s.Semibold), s.TextColor(tabFg), s.MaxLines(1))
							})
						})
					}
				})
				renderSingleRowCollapseBtn()
				return
			}

			if st.stripExpanded {
				a.renderControlStripExpanded(ctx, pal, true, st.volHasLevel, st.volPct, st.volMuted)
				return
			}

			items := a.touchBarItemsForDisplay()
			ui.Row().KeepFocus().Style(
				s.Grow(1), s.Basis(0), s.MinWidth(0), s.Height(28), s.Gap(4),
				s.Align(s.Center), s.Overflow(s.ScrollX),
			).Children(func() {
				a.renderTouchBarDisplayPills(true, pal)
				for _, raw := range items {
					item := raw
					display := item.Label
					if item.Short != "" && utf8.RuneCountInString(item.Label) > 5 {
						display = item.Short
					}
					tbIcon := mapTouchBarIcon(item.Icon)
					bg, border, fg, iconFg := pal.keyBg, pal.keyBorder, pal.keyFg, pal.keyIconFg
					if item.Accent {
						bg, border, fg, iconFg = pal.accentBg, pal.accentBorder, pal.accentFg, pal.accentFg
					}
					ui.Box().KeepFocus().Role(ui.RoleButton).Label(item.Label).OnClick(func() {
						a.executeTouchBarItem(item)
					}).Style(
						s.Height(28), s.Padding(0, 9), s.NoShrink(true),
						s.Radius(radiusControl), s.Background(bg),
						s.BorderWidth(1), s.BorderColor(border),
						s.Align(s.Center), s.Justify(s.Center),
						s.Pressed(s.Scale(.95), s.Background(pal.keyPressedBg)),
						ui.Animate(&ui.Transition{Pose: true, Animation: ui.Animation{Duration: 90 * time.Millisecond}}),
					).Children(func() {
						ui.Row().Style(s.Align(s.Center), s.Gap(4)).Children(func() {
							if tbIcon != "" {
								ui.Box().Style(s.Width(12.5), s.Height(12.5), s.NoShrink(true)).Draw(func(p *ui.Painter, r ui.Rect) {
									drawIcon(p, r, tbIcon, iconFg)
								})
							}
							ui.Text(display).Style(s.FontSize(11.5), s.FontWeight(s.Semibold), s.TextColor(fg), s.MaxLines(1))
						})
					})
				}
			})
			a.renderControlStripCompact(ctx, pal, true, st.volMuted)
			renderSingleRowCollapseBtn()
		})
	})
}

// ---------- 2. Apple TV-Style Input Mirror ----------

func clampRuneSelection(text string, start, end int) (int, int) {
	total := utf8.RuneCountInString(text)
	if start < 0 {
		start = 0
	}
	if start > total {
		start = total
	}
	if end < start {
		end = start
	}
	if end > total {
		end = total
	}
	return start, end
}

func (a *app) cancelInputMirrorDebounce() {
	if a.mirror.debounceCancel != nil {
		a.mirror.debounceCancel()
		a.mirror.debounceCancel = nil
	}
}

func (a *app) isMirrorActive() bool {
	return a.mirror.state.Active && a.mirror.state.Editable
}

func (a *app) isMirrorEditing() bool {
	return a.mirror.state.Active && a.mirror.state.Editable && !a.mirror.state.Secure
}

func (a *app) canRequestInputMirror() bool {
	return a.canControl() && (a.mirror.seen || a.remoteAccessibility || a.peer != nil)
}

func (a *app) requestInputMirrorIfSupported() bool {
	if !a.canRequestInputMirror() {
		return false
	}
	return a.pad.send(command{Type: "input-mirror-request"})
}

func (a *app) openKeyboardFromMirror() {
	if a.pad.haptic != nil {
		a.pad.haptic.Selection()
	}
	a.setComposerMode("keyboard", true)
}

func (a *app) applyMirrorTextToEditor(text string, selStart, selEnd int) {
	selStart, selEnd = clampRuneSelection(text, selStart, selEnd)
	a.mirror.applyingRemote = true
	a.mirror.lastKnownText = text
	a.mirror.lastKnownSelStart = selStart
	a.mirror.lastKnownSelEnd = selEnd
	a.mirror.hasSelection = true
	if a.text != nil && a.text.Peek() != text {
		a.text.Set(text)
	}
	if a.editor != nil {
		a.editor.SetTextSelection(selStart, selEnd)
	}
	a.mirror.applyingRemote = false
}

func (a *app) restoreSavedDraftIfNeeded() {
	if !a.mirror.hasSavedDraft {
		return
	}
	draft := a.mirror.savedDraft
	a.mirror.hasSavedDraft = false
	a.mirror.savedDraft = ""
	a.mirror.applyingRemote = true
	if a.text != nil && a.text.Peek() != draft {
		a.text.Set(draft)
	}
	if a.editor != nil {
		end := utf8.RuneCountInString(draft)
		a.editor.SetTextSelection(end, end)
	}
	a.mirror.applyingRemote = false
}

func (a *app) resetInputMirrorState() {
	a.cancelInputMirrorDebounce()
	a.restoreSavedDraftIfNeeded()
	a.mirror = inputMirrorState{}
	a.bumpMirror()
}

func mobileLocale(ctx *ui.Context) domain.Language {
	if ctx != nil {
		if raw := strings.TrimSpace(ctx.Locale()); raw != "" {
			return domain.MatchUILanguage(raw)
		}
	}
	return domain.LanguageChinese
}

func (a *app) resolveLocale(ctx *ui.Context) domain.Language {
	lang := mobileLocale(ctx)
	if a != nil {
		a.uiLang = lang
	}
	return lang
}

func (a *app) currentLang() domain.Language {
	if a != nil && a.uiLang != "" {
		return a.uiLang
	}
	return domain.LanguageChinese
}

func snapshotScreenLocked(snap *domain.InputMirrorSnapshot) bool {
	if snap == nil {
		return false
	}
	v := reflect.ValueOf(snap).Elem()
	if f := v.FieldByName("ScreenLocked"); f.IsValid() && f.Kind() == reflect.Bool && f.Bool() {
		return true
	}
	if strings.EqualFold(strings.TrimSpace(snap.Role), "screen_locked") ||
		strings.EqualFold(strings.TrimSpace(snap.BundleID), "com.apple.loginwindow") {
		return true
	}
	return false
}

func decodeInputMirrorPayload(raw []byte) (*domain.InputMirrorSnapshot, bool, error) {
	var snap domain.InputMirrorSnapshot
	if err := json.Unmarshal(raw, &snap); err != nil {
		return nil, false, err
	}
	var extra struct {
		ScreenLocked bool `json:"screenLocked"`
	}
	_ = json.Unmarshal(raw, &extra)
	return &snap, extra.ScreenLocked || snapshotScreenLocked(&snap), nil
}

func (a *app) receiveInputMirrorJSON(raw []byte) error {
	snap, locked, err := decodeInputMirrorPayload(raw)
	if err != nil {
		return err
	}
	a.applyInputMirrorState(snap, locked)
	return nil
}

func (a *app) setMirrorScreenLocked(locked bool) {
	if a.mirror.screenLocked == locked {
		return
	}
	a.mirror.screenLocked = locked
	a.bumpMirror()
}

// handleRemoteInputSecurityError handles Mac remote-error codes emitted when
// macOS blocks remote typing on the lock screen or during secure input.
func (a *app) handleRemoteInputSecurityError(code string) bool {
	var key string
	switch code {
	case "screen_locked":
		key = "mobile.remote.errorScreenLocked"
		a.setMirrorScreenLocked(true)
	case "secure_input":
		key = "mobile.remote.errorSecureInput"
	case "secure_field":
		key = "mobile.remote.errorSecureField"
	default:
		return false
	}
	msg := i18n.T(a.currentLang(), key)
	a.status = msg
	if a.desktop.open {
		a.showScreenToast(msg)
	}
	return true
}

func (a *app) noteSecureFieldSubmit() {
	if a.isMirrorActive() && a.mirror.state.Secure && a.isBuiltinKeyboardActive() {
		a.mirror.secureSubmitAt = a.currentTime()
	}
}

func (a *app) clearSecureFieldSubmit() {
	a.mirror.secureSubmitAt = time.Time{}
}

func (a *app) maybeAutoDismissAfterSecureExit(now time.Time, wasSecure bool, next domain.InputMirrorSnapshot) {
	if !wasSecure || (next.Active && next.Editable && next.Secure) {
		return
	}
	if a.mirror.secureSubmitAt.IsZero() {
		return
	}
	elapsed := now.Sub(a.mirror.secureSubmitAt)
	a.mirror.secureSubmitAt = time.Time{}
	if elapsed >= 0 && elapsed <= secureAutoDismissWindow && a.isBuiltinKeyboardActive() {
		a.dismissKeyboard()
	}
}

func (a *app) receiveInputMirrorState(incoming *domain.InputMirrorSnapshot) {
	if incoming == nil {
		return
	}
	a.applyInputMirrorState(incoming, snapshotScreenLocked(incoming))
}

func (a *app) applyInputMirrorState(incoming *domain.InputMirrorSnapshot, screenLocked bool) {
	if incoming == nil {
		return
	}
	a.mirror.seen = true
	now := a.currentTime()
	wasSecure := a.mirror.state.Active && a.mirror.state.Editable && a.mirror.state.Secure
	a.mirror.screenLocked = screenLocked

	snap := *incoming
	snap.AppName = strings.TrimSpace(snap.AppName)
	snap.BundleID = strings.TrimSpace(snap.BundleID)
	if snap.Secure {
		// Security invariant: never store or render plaintext for secure fields.
		snap.Text = ""
		snap.SelStart = 0
		snap.SelEnd = 0
		snap.Truncated = false
	} else {
		snap.Text = strings.ReplaceAll(snap.Text, "\x00", "")
		snap.SelStart, snap.SelEnd = clampRuneSelection(snap.Text, snap.SelStart, snap.SelEnd)
	}

	// Inactive or non-editable: transition back to normal draft mode without clobbering user draft.
	if !snap.Active || !snap.Editable {
		a.cancelInputMirrorDebounce()
		a.mirror.dirty = false
		a.mirror.pendingRemote = nil
		a.mirror.hasSelection = false
		wasMirror := a.mirror.state.Active && a.mirror.state.Editable
		a.mirror.state = snap
		if wasMirror {
			a.restoreSavedDraftIfNeeded()
		}
		a.maybeAutoDismissAfterSecureExit(now, wasSecure, snap)
		a.bumpMirror()
		a.syncBuiltinKeyboardState()
		return
	}

	// Secure password field: immediately drop any mirrored plaintext and never auto-fill.
	if snap.Secure {
		a.cancelInputMirrorDebounce()
		a.mirror.dirty = false
		a.mirror.pendingRemote = nil
		if !a.mirror.hasSavedDraft && a.text != nil {
			a.mirror.savedDraft = a.text.Peek()
			a.mirror.hasSavedDraft = true
		}
		a.mirror.state = snap
		a.applyMirrorTextToEditor("", 0, 0)
		a.mirror.hasSelection = false
		a.bumpMirror()
		a.syncBuiltinKeyboardState()
		return
	}

	// Editable non-secure input field.
	a.maybeAutoDismissAfterSecureExit(now, wasSecure, snap)
	wasMirrorEditing := a.isMirrorEditing()
	appSwitched := wasMirrorEditing && a.mirror.state.BundleID != "" && snap.BundleID != "" && a.mirror.state.BundleID != snap.BundleID

	if !wasMirrorEditing {
		if !a.mirror.hasSavedDraft && a.text != nil {
			a.mirror.savedDraft = a.text.Peek()
			a.mirror.hasSavedDraft = true
		}
		a.cancelInputMirrorDebounce()
		a.mirror.dirty = false
		a.mirror.pendingRemote = nil
		a.mirror.state = snap
		a.applyMirrorTextToEditor(snap.Text, snap.SelStart, snap.SelEnd)
		a.bumpMirror()
		a.syncBuiltinKeyboardState()
		return
	}

	if appSwitched {
		a.cancelInputMirrorDebounce()
		a.mirror.dirty = false
		a.mirror.pendingRemote = nil
		a.mirror.state = snap
		a.applyMirrorTextToEditor(snap.Text, snap.SelStart, snap.SelEnd)
		a.bumpMirror()
		a.syncBuiltinKeyboardState()
		return
	}

	// Do not clobber active IME composition.
	if a.isComposingInput() {
		copied := snap
		a.mirror.pendingRemote = &copied
		a.bumpMirror()
		return
	}

	// Self-edit echo guard: within 250ms of a local edit (or while debounce is armed),
	// ignore stale revisions so older desktop snapshots never overwrite local typing.
	withinEchoGuard := !a.mirror.lastLocalEditAt.IsZero() && now.Sub(a.mirror.lastLocalEditAt) < inputMirrorEchoGuard
	if a.mirror.debounceCancel != nil {
		if snap.Revision > a.mirror.state.Revision {
			a.mirror.state.Revision = snap.Revision
		}
		a.mirror.state.AppName = snap.AppName
		a.mirror.state.BundleID = snap.BundleID
		a.bumpMirror()
		return
	}
	if withinEchoGuard && (snap.Revision <= a.mirror.state.Revision || snap.Revision <= a.mirror.lastSentBaseRev) {
		return
	}

	// Exact echo of current local text during echo guard: advance revision silently without cursor jump.
	if withinEchoGuard && a.text != nil && snap.Text == a.text.Peek() {
		a.mirror.state.Revision = max(a.mirror.state.Revision, snap.Revision)
		a.mirror.state.AppName = snap.AppName
		a.mirror.state.BundleID = snap.BundleID
		a.mirror.state.Truncated = snap.Truncated
		a.mirror.dirty = false
		a.bumpMirror()
		return
	}

	a.mirror.dirty = false
	a.mirror.pendingRemote = nil
	a.mirror.state = snap
	a.applyMirrorTextToEditor(snap.Text, snap.SelStart, snap.SelEnd)
	a.bumpMirror()
	a.syncBuiltinKeyboardState()
}

func (a *app) onMirrorEditorChange(editor *ui.TextAreaElement) {
	if !a.isMirrorEditing() || a.mirror.applyingRemote {
		return
	}
	if editor != nil && editor.Composing() {
		a.cancelInputMirrorDebounce()
		return
	}
	text := ""
	if a.text != nil {
		text = strings.ReplaceAll(a.text.Peek(), "\x00", "")
	}
	selStart, selEnd := utf8.RuneCountInString(text), utf8.RuneCountInString(text)
	if editor != nil {
		selStart, selEnd = editor.TextSelection()
		selStart, selEnd = clampRuneSelection(text, selStart, selEnd)
	}
	if text == a.mirror.lastKnownText && selStart == a.mirror.lastKnownSelStart && selEnd == a.mirror.lastKnownSelEnd {
		if a.mirror.pendingRemote != nil {
			queued := a.mirror.pendingRemote
			a.mirror.pendingRemote = nil
			a.receiveInputMirrorState(queued)
		}
		return
	}
	a.mirror.lastKnownText = text
	a.mirror.lastKnownSelStart = selStart
	a.mirror.lastKnownSelEnd = selEnd
	a.mirror.lastLocalEditAt = a.currentTime()
	a.mirror.dirty = true
	a.mirror.pendingRemote = nil

	a.cancelInputMirrorDebounce()
	cancel := a.scheduleTimer(inputMirrorDebounce, func() {
		a.mirror.debounceCancel = nil
		a.flushInputMirrorEdit()
	})
	if cancel != nil {
		a.mirror.debounceCancel = cancel
	} else {
		a.flushInputMirrorEdit()
	}
}

func (a *app) flushInputMirrorEdit() bool {
	a.cancelInputMirrorDebounce()
	if !a.isMirrorEditing() || !a.canControl() {
		return false
	}
	if a.isComposingInput() {
		return false
	}
	text := ""
	if a.text != nil {
		text = strings.ReplaceAll(a.text.Peek(), "\x00", "")
	}
	runes := []rune(text)
	if len(runes) > domain.MaxInputMirrorRunes {
		text = string(runes[:domain.MaxInputMirrorRunes])
	}
	selStart, selEnd := utf8.RuneCountInString(text), utf8.RuneCountInString(text)
	if a.editor != nil {
		selStart, selEnd = a.editor.TextSelection()
		selStart, selEnd = clampRuneSelection(text, selStart, selEnd)
	} else if a.mirror.hasSelection {
		selStart, selEnd = clampRuneSelection(text, a.mirror.state.SelStart, a.mirror.state.SelEnd)
	}
	baseRev := a.mirror.state.Revision
	ok := a.pad.send(command{
		Type:     "input-mirror-edit",
		Text:     text,
		SelStart: selStart,
		SelEnd:   selEnd,
		BaseRev:  baseRev,
	})
	if ok {
		a.mirror.lastSentAt = a.currentTime()
		a.mirror.lastSentBaseRev = baseRev
		a.mirror.dirty = false
	}
	return ok
}

func (a *app) inputMirrorVoiceCapsule() {
	ctx := ui.Current()
	type voiceCapKey struct {
		rev    int
		mirror int
		lang   domain.Language
	}
	ui.DynamicOn(func() voiceCapKey {
		rev := a.revision.Get()
		mirror := 0
		if a.mirrorTick != nil {
			mirror = a.mirrorTick.Get()
		}
		return voiceCapKey{rev: rev, mirror: mirror, lang: a.resolveLocale(ctx)}
	}, func(k voiceCapKey) {
		if a.composerModeValue() == "keyboard" {
			return
		}
		lang := k.lang
		th := remotePalette(ctx.Theme().Dark)
		if a.mirror.screenLocked {
			label := i18n.T(lang, "mobile.remote.screenLockedBanner")
			ui.Box().KeepFocus().Role(ui.RoleButton).Label(label).OnClick(func() {
				a.lastActivity = ctx.Now()
				a.openKeyboardFromMirror()
			}).Style(
				s.AlignSelf(s.Center), s.Height(28), s.Padding(0, 12),
				s.Radius(radiusPill), s.Background(th.WarningSoft),
				s.BorderWidth(1), s.BorderColor(th.Warning.Alpha(0.35)),
				s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
				s.Pressed(s.Scale(.97)),
				ui.Animate(&ui.Transition{Pose: true, Animation: ui.Animation{Duration: 90 * time.Millisecond}}),
			).Children(func() {
				ui.Text(label).Style(s.FontSize(11.5), s.FontWeight(s.Semibold), s.TextColor(th.WarningText), s.MaxLines(1), s.SingleLine(true), s.Ellipsis("…"))
			})
			return
		}
		if !a.isMirrorActive() {
			return
		}
		appName := a.mirror.state.AppName
		if appName == "" {
			appName = "电脑"
		}
		label := fmt.Sprintf("🔗 %s 输入框已同步 · 点此输入", appName)
		bg := th.AccentSoft
		border := th.Accent.Alpha(0.32)
		fg := th.AccentText
		if a.mirror.state.Secure {
			label = fmt.Sprintf("🔒 %s 密码框 · 点此安全输入", appName)
			bg = th.WarningSoft
			border = th.Warning.Alpha(0.35)
			fg = th.WarningText
		}
		ui.Box().KeepFocus().Role(ui.RoleButton).Label(label).OnClick(func() {
			a.lastActivity = ctx.Now()
			a.openKeyboardFromMirror()
		}).Style(
			s.Width(s.Fill), s.Height(30), s.Padding(0, 12),
			s.Radius(radiusPill), s.Background(bg),
			s.BorderWidth(1), s.BorderColor(border),
			s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
			s.Pressed(s.Scale(.98)),
			ui.Animate(&ui.Transition{Pose: true, Animation: ui.Animation{Duration: 90 * time.Millisecond}}),
		).Children(func() {
			ui.Text(label).Style(s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(fg), s.MaxLines(1), s.SingleLine(true), s.Ellipsis("…"))
		})
	})
}

func (a *app) inputMirrorBannerInfo(ctx *ui.Context, compact bool) (text string, isWarning, visible bool) {
	lang := a.resolveLocale(ctx)
	if a.mirror.screenLocked {
		return i18n.T(lang, "mobile.remote.screenLockedCompact"), true, true
	}
	if !a.isMirrorActive() {
		return "", false, false
	}
	if a.mirror.state.Secure {
		return i18n.T(lang, "mobile.secure.compactBadge"), true, true
	}
	appName := a.mirror.state.AppName
	if appName != "" {
		text = i18n.T(lang, "mobile.remote.mirrorSyncedApp", appName)
	} else {
		text = i18n.T(lang, "mobile.remote.mirrorSynced")
	}
	if !compact && a.mirror.state.Truncated {
		text += " · " + i18n.T(lang, "mobile.remote.mirrorPartial")
	}
	return text, false, true
}

func (a *app) inputMirrorKeyboardBar() {
	ctx := ui.Current()
	type barKey struct {
		rev    int
		mirror int
		lang   domain.Language
	}
	ui.DynamicOn(func() barKey {
		rev := a.revision.Get()
		mirror := 0
		if a.mirrorTick != nil {
			mirror = a.mirrorTick.Get()
		}
		return barKey{rev: rev, mirror: mirror, lang: a.resolveLocale(ctx)}
	}, func(barKey) {
		text, isWarning, visible := a.inputMirrorBannerInfo(ctx, false)
		if !visible {
			return
		}
		th := remotePalette(ctx.Theme().Dark)
		if isWarning {
			ui.Row().KeepFocus().Style(
				s.Width(s.Fill), s.Margin(0, 0, 4, 0),
				s.Align(s.Center), s.Justify(s.Start), s.NoShrink(true),
			).Children(func() {
				ui.Box().KeepFocus().Label("键盘状态徽章").Style(
					s.Height(24), s.Padding(0, 9), s.NoShrink(true),
					s.Radius(radiusPill), s.Background(th.WarningSoft),
					s.BorderWidth(1), s.BorderColor(th.Warning.Alpha(0.32)),
					s.Align(s.Center), s.Justify(s.Center),
				).Children(func() {
					ui.Text(text).Style(
						s.FontSize(11.5), s.FontWeight(s.Semibold), s.TextColor(th.WarningText),
						s.MaxLines(1), s.SingleLine(true), s.Ellipsis("…"),
					)
				})
			})
			return
		}
		ui.Row().KeepFocus().Style(
			s.Width(s.Fill), s.MinHeight(24), s.Padding(3, 10), s.Margin(0, 0, 6, 0),
			s.Radius(radiusPill), s.Background(th.AccentSoft),
			s.BorderWidth(1), s.BorderColor(th.Accent.Alpha(0.28)),
			s.Align(s.Center), s.Justify(s.SpaceBetween), s.NoShrink(true),
		).Children(func() {
			ui.Text(text).Style(s.FontSize(11.5), s.FontWeight(s.Semibold), s.TextColor(th.AccentText), s.MaxLines(2), s.Ellipsis("…"))
		})
	})
}

func (a *app) fullscreenKeyboardOpen() bool {
	if a.builtinKbdHeight != nil {
		a.builtinKbdHeight.Get()
	}
	return (a.keyboardOpen != nil && a.keyboardOpen.Get()) ||
		a.builtinKeyboardVisible || a.composerModeValue() == "keyboard"
}

func (a *app) fullscreenFocusBanner() {
	ctx := ui.Current()
	type focusKey struct {
		locked   bool
		active   bool
		secure   bool
		kbdOpen  bool
		lang     domain.Language
		appName  string
		revision uint64
	}
	ui.DynamicOn(func() focusKey {
		a.revision.Get()
		if a.mirrorTick != nil {
			a.mirrorTick.Get()
		}

		return focusKey{
			locked:   a.mirror.screenLocked,
			active:   a.isMirrorActive(),
			secure:   a.mirror.state.Secure,
			kbdOpen:  a.fullscreenKeyboardOpen(),
			lang:     a.resolveLocale(ctx),
			appName:  a.mirror.state.AppName,
			revision: a.mirror.state.Revision,
		}
	}, func(k focusKey) {
		// Never render any stage overlay while the keyboard is open; keep 100%
		// of the desktop stream (including the Mac lock-screen password field) unobstructed.
		if k.kbdOpen || (!k.locked && !k.active) {
			return
		}
		lang := k.lang
		if k.locked {
			msg := i18n.T(lang, "mobile.remote.screenLockedBanner")
			ui.Box().PassThrough(true).Label("全屏锁屏浮标").Style(
				s.Position(s.Absolute), s.Top(8), s.Right(10),
				s.Align(s.End), s.Justify(s.Start),
			).Children(func() {
				ui.Box().KeepFocus().Role(ui.RoleButton).Label(msg).OnClick(func() {
					a.lastActivity = ctx.Now()
					a.openKeyboardFromMirror()
				}).Style(
					s.Height(28), s.Padding(0, 10), s.MaxWidth(150), s.Radius(radiusPill),
					s.Background(s.Hex("#1E1B10").Alpha(0.88)),
					s.BorderWidth(1), s.BorderColor(s.Hex("#FBBF24").Alpha(0.42)),
					s.Align(s.Center), s.Justify(s.Center),
					s.Pressed(s.Scale(.96)),
					ui.Animate(&ui.Transition{Pose: true, Animation: ui.Animation{Duration: 90 * time.Millisecond}}),
				).Children(func() {
					ui.Text(msg).Style(
						s.FontSize(11.5), s.FontWeight(s.Semibold),
						s.TextColor(s.Hex("#FDE68A")), s.MaxLines(1), s.SingleLine(true), s.Ellipsis("…"),
					)
				})
			})
			return
		}

		dimmed := ui.NewSignal(false)
		dimCancel := ctx.After(focusBannerIdleDimDelay, func() {
			dimmed.Set(true)
		})
		ui.OnCleanup(func() {
			if dimCancel != nil {
				dimCancel()
			}
		})

		ui.Box().PassThrough(true).Label("全屏焦点浮条").Style(
			s.Position(s.Absolute), s.Bottom(10), s.Left(12), s.Right(12),
			s.Align(s.Center), s.Justify(s.Center),
		).Children(func() {
			label := i18n.T(lang, "mobile.remote.focusInputPrompt")
			bg := s.Hex("#0F172A").Alpha(0.90)
			border := s.Hex("#60A5FA").Alpha(0.42)
			fg := s.Hex("#BFDBFE")
			if k.secure {
				label = i18n.T(lang, "mobile.remote.focusPasswordPrompt")
				bg = s.Hex("#1E1B10").Alpha(0.92)
				border = s.Hex("#FBBF24").Alpha(0.45)
				fg = s.Hex("#FDE68A")
			}
			ui.Box().KeepFocus().Role(ui.RoleButton).Label(label).OnClick(func() {
				a.lastActivity = ctx.Now()
				a.openKeyboardFromMirror()
			}).Style(
				s.Height(32), s.Padding(0, 14), s.Radius(radiusPill),
				s.Background(bg), s.BorderWidth(1), s.BorderColor(border),
				s.Align(s.Center), s.Justify(s.Center),
				s.Pressed(s.Scale(.96)),
				ui.Animate(&ui.Transition{Pose: true, Animation: ui.Animation{Duration: 90 * time.Millisecond}}),
				s.Dynamic(func() s.Attr {
					if dimmed.Get() {
						return s.Opacity(0.58)
					}
					return s.Opacity(1)
				}),
			).Children(func() {
				ui.Text(label).Style(s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(fg), s.MaxLines(1))
			})
		})
	})
}

// ---------- 3. Cross-Device Clipboard Sync ----------

func clipboardSyncModeLabel(mode domain.ClipboardSyncMode) string {
	switch mode.Normalized() {
	case domain.ClipboardSyncAuto:
		return "全自动"
	case domain.ClipboardSyncManual:
		return "仅手动"
	case domain.ClipboardSyncOff:
		return "已关闭"
	default:
		return "智能防冲突"
	}
}

func clipboardOriginPlatform() string {
	switch runtime.GOOS {
	case "android":
		return "android"
	default:
		return "ios"
	}
}

func clipboardOriginName() string {
	if runtime.GOOS == "ios" || runtime.GOOS == "android" {
		if name := sanitizeDeviceName(platformDeviceName()); name != "" {
			return name
		}
	}
	return "Mypeless " + clipboardOriginPlatform()
}

func normalizeClipboardItem(item domain.ClipboardSyncItem) (domain.ClipboardSyncItem, bool) {
	item.Text = strings.ReplaceAll(item.Text, "\x00", "")
	item.OriginName = strings.TrimSpace(item.OriginName)
	item.OriginDeviceID = strings.TrimSpace(item.OriginDeviceID)
	item.OriginPlatform = domain.NormalizeClipboardPlatform(item.OriginPlatform)
	if item.Preview == "" && item.Text != "" {
		item.Preview = domain.ClipboardPreview(item.Text, 120)
	} else {
		item.Preview = domain.ClipboardPreview(item.Preview, 120)
	}
	item.SHA256 = strings.ToLower(strings.TrimSpace(item.SHA256))
	if item.SHA256 == "" && item.Text != "" {
		sum := sha256.Sum256([]byte(item.Text))
		item.SHA256 = hex.EncodeToString(sum[:])
	}
	if item.SHA256 == "" || (item.Text == "" && item.Preview == "") {
		return domain.ClipboardSyncItem{}, false
	}
	if item.ID == "" {
		prefix := item.SHA256
		if len(prefix) > 12 {
			prefix = prefix[:12]
		}
		item.ID = "clip_" + prefix
	}
	if item.ByteLen <= 0 && item.Text != "" {
		item.ByteLen = len(item.Text)
	}
	return item, true
}

func (a *app) upsertClipboardHistory(item domain.ClipboardSyncItem) domain.ClipboardSyncItem {
	idx := -1
	for i, existing := range a.clip.history {
		if existing.SHA256 == item.SHA256 {
			idx = i
			break
		}
	}
	if idx >= 0 {
		existing := a.clip.history[idx]
		if item.Text == "" {
			item.Text = existing.Text
		}
		if item.Preview == "" {
			item.Preview = existing.Preview
		}
		if item.OriginName == "" {
			item.OriginName = existing.OriginName
		}
		if item.ByteLen <= 0 {
			item.ByteLen = existing.ByteLen
		}
		a.clip.history = append(a.clip.history[:idx], a.clip.history[idx+1:]...)
	}
	a.clip.history = append([]domain.ClipboardSyncItem{item}, a.clip.history...)
	if len(a.clip.history) > clipboardHistoryLimit {
		a.clip.history = a.clip.history[:clipboardHistoryLimit]
	}
	return item
}

func (a *app) notifyNativeSyncedClipboard(item domain.ClipboardSyncItem, autoWrite bool) {
	payload := map[string]any{
		"id":          item.ID,
		"sha256":      item.SHA256,
		"text":        item.Text,
		"preview":     item.Preview,
		"originName":  item.OriginName,
		"createdAtMs": item.CreatedAtMs,
		"autoWrite":   autoWrite,
	}
	if a.setSyncedClipboardFn != nil {
		a.setSyncedClipboardFn(payload)
		return
	}
	if a.window != nil {
		go mygo.Native("remoteinput").Call(context.Background(), "setSyncedClipboard", payload, nil)
	}
}

func (a *app) dismissClipboardBanner() {
	if a.clip.bannerCancel != nil {
		a.clip.bannerCancel()
		a.clip.bannerCancel = nil
	}
	if a.clip.banner != nil {
		a.clip.banner = nil
		a.clip.bannerAutoWrite = false
		a.bumpClipboard()
	}
}

func (a *app) toggleClipboardSheet() {
	a.closeHostMenu()
	a.setTools("")
	a.clip.sheetOpen = !a.clip.sheetOpen
	a.bumpClipboard()
}

func (a *app) closeClipboardSheet() {
	if !a.clip.sheetOpen {
		return
	}
	a.clip.sheetOpen = false
	a.bumpClipboard()
}

func (a *app) receiveClipboardSync(msg *clipboardSyncEvent) {
	if msg == nil {
		return
	}
	if msg.Mode != "" {
		a.clip.mode = msg.Mode.Normalized()
	}
	item, ok := normalizeClipboardItem(msg.ClipboardSyncItem)
	if !ok {
		return
	}
	stored := a.upsertClipboardHistory(item)
	a.notifyNativeSyncedClipboard(stored, msg.AutoWrite)

	if !a.blackout {
		copied := stored
		a.clip.banner = &copied
		a.clip.bannerAutoWrite = msg.AutoWrite
		if a.clip.bannerCancel != nil {
			a.clip.bannerCancel()
			a.clip.bannerCancel = nil
		}
		a.clip.bannerCancel = a.scheduleTimer(clipboardBannerDuration, func() {
			a.clip.bannerCancel = nil
			if a.clip.banner != nil && a.clip.banner.SHA256 == copied.SHA256 {
				a.clip.banner = nil
				a.clip.bannerAutoWrite = false
				a.bumpClipboard()
			}
		})
	}
	a.bumpClipboard()
}

func (a *app) receiveClipboardHistory(msg *clipboardHistoryEvent) {
	if msg == nil {
		return
	}
	if msg.Mode != "" {
		a.clip.mode = msg.Mode.Normalized()
	}
	next := make([]domain.ClipboardSyncItem, 0, min(len(msg.Items), clipboardHistoryLimit))
	seen := make(map[string]struct{}, clipboardHistoryLimit)
	for _, raw := range msg.Items {
		item, ok := normalizeClipboardItem(raw)
		if !ok {
			continue
		}
		if _, dup := seen[item.SHA256]; dup {
			continue
		}
		seen[item.SHA256] = struct{}{}
		next = append(next, item)
		if len(next) >= clipboardHistoryLimit {
			break
		}
	}
	a.clip.history = next
	a.bumpClipboard()
}

func (a *app) copyClipboardItemToLocal(item domain.ClipboardSyncItem) bool {
	if item.Text == "" {
		return false
	}
	if a.writeClipboardFn != nil {
		if err := a.writeClipboardFn(item.Text); err != nil {
			a.status = "写入手机剪贴板失败"
			a.refresh()
			return false
		}
	} else if a.window != nil {
		text := item.Text
		go mygo.Native("remoteinput").Call(context.Background(), "writeClipboard", map[string]any{"text": text}, nil)
	}
	if a.pad.haptic != nil {
		a.pad.haptic.Success()
	}
	a.dismissClipboardBanner()
	a.status = "已复制到手机剪贴板"
	a.refresh()
	return true
}

func (a *app) pushClipboardTextToDesktop(text string) bool {
	if !a.canControl() {
		return false
	}
	if !domain.ValidClipboardSyncText(text) {
		a.status = "手机剪贴板为空"
		a.refresh()
		return false
	}
	platform := clipboardOriginPlatform()
	originName := clipboardOriginName()
	ok := a.pad.send(command{
		Type:           "clipboard-push",
		Text:           text,
		OriginName:     originName,
		OriginPlatform: platform,
		Manual:         true,
	})
	if !ok {
		return false
	}
	if item, valid := normalizeClipboardItem(domain.ClipboardSyncItem{
		Text:           text,
		OriginName:     originName,
		OriginPlatform: platform,
		CreatedAtMs:    a.currentTime().UnixMilli(),
		ByteLen:        len(text),
	}); valid {
		a.upsertClipboardHistory(item)
	}
	if a.pad.haptic != nil {
		a.pad.haptic.Success()
	}
	a.status = "已发送剪贴板到电脑"
	a.bumpClipboard()
	a.refresh()
	return true
}

func (a *app) pushPhoneClipboardToDesktop() {
	if a.readClipboardFn != nil {
		text, err := a.readClipboardFn()
		if err != nil {
			a.status = "读取手机剪贴板失败"
			a.refresh()
			return
		}
		a.pushClipboardTextToDesktop(text)
		return
	}
	if a.window == nil {
		a.status = "手机剪贴板为空"
		a.refresh()
		return
	}
	go func() {
		var resp struct {
			Text string `json:"text"`
		}
		err := mygo.Native("remoteinput").Call(context.Background(), "readClipboard", nil, &resp)
		a.window.Update(func() {
			if err != nil {
				a.status = "读取手机剪贴板失败"
				a.refresh()
				return
			}
			a.pushClipboardTextToDesktop(resp.Text)
		})
	}()
}

func (a *app) pullDesktopClipboard() bool {
	if !a.canControl() {
		return false
	}
	if a.pad.haptic != nil {
		a.pad.haptic.Selection()
	}
	return a.pad.send(command{Type: "clipboard-pull"})
}

func (a *app) setClipboardSyncMode(mode domain.ClipboardSyncMode) bool {
	normalized := mode.Normalized()
	a.clip.mode = normalized
	if a.pad.haptic != nil {
		a.pad.haptic.Selection()
	}
	a.bumpClipboard()
	a.refresh()
	if !a.canControl() {
		return false
	}
	return a.pad.send(command{
		Type: "clipboard-set-mode",
		Mode: string(normalized),
	})
}

func (a *app) clipboardBannerOverlay() {
	ctx := ui.Current()
	safeArea := ctx.SafeArea()
	size := ctx.Size()
	ui.DynamicOn(func() int {
		a.revision.Get()
		if a.clipTick != nil {
			return a.clipTick.Get()
		}
		return 0
	}, func(int) {
		if a.blackout || !a.connected || a.reconnecting || a.clip.banner == nil {
			return
		}
		item := *a.clip.banner
		th := remotePalette(ctx.Theme().Dark)
		origin := item.OriginName
		if origin == "" {
			origin = strings.TrimSpace(a.info.HostName)
		}
		if origin == "" {
			origin = "电脑"
		}
		preview := item.Preview
		if preview == "" {
			preview = domain.ClipboardPreview(item.Text, 80)
		}
		title := fmt.Sprintf("📋 来自 %s: %s", origin, preview)

		ui.Row().KeepFocus().Label("剪贴板横幅").Style(
			s.Position(s.Absolute), s.ZIndex(55),
			s.Padding(8, 10), s.Gap(8), s.Align(s.Center),
			s.Background(th.FloatingBg), s.BorderWidth(1), s.BorderColor(th.BorderStrong),
			s.Radius(radiusSubrow), s.Shadow(th.ShadowFloat),
			s.Dynamic(func() s.Attr {
				a.revision.Get()
				in := safeArea.Get()
				sz := size.Get()
				full := a.desktop.open
				topOffset := float32(56)
				leftInset := max(float32(0), in.Left)
				rightInset := max(float32(0), in.Right)
				if full {
					_, rightInset, _, leftInset = fullscreenOuterInsets(sz.Width, sz.Height, in.Top, in.Right, in.Bottom, in.Left)
					if sz.Width > sz.Height {
						topOffset = 10
					} else {
						topOffset = fullscreenTopBarH + 6
					}
				}
				return s.Of(
					s.Top(max(float32(0), in.Top)+topOffset),
					s.Left(leftInset+12),
					s.Right(rightInset+12),
				)
			}),
		).Children(func() {
			ui.Text(title).Style(
				s.Grow(1), s.Basis(0), s.MinWidth(0),
				s.FontSize(12.5), s.FontWeight(s.Semibold), s.TextColor(th.Text),
				s.MaxLines(1), s.SingleLine(true), s.Ellipsis("…"),
			)
			ui.Box().KeepFocus().Role(ui.RoleButton).Label("复制剪贴板").OnClick(func() {
				a.lastActivity = ctx.Now()
				a.copyClipboardItemToLocal(item)
			}).Style(
				s.Height(28), s.Padding(0, 10), s.Radius(radiusPill),
				s.Background(th.AccentSoft), s.BorderWidth(1), s.BorderColor(th.Accent.Alpha(0.30)),
				s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
				s.Pressed(s.Scale(.95)),
				ui.Animate(&ui.Transition{Pose: true, Animation: ui.Animation{Duration: 90 * time.Millisecond}}),
			).Children(func() {
				ui.Text("复制").Style(s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(th.AccentText), s.MaxLines(1))
			})
			ui.Box().KeepFocus().Role(ui.RoleButton).Label("关闭剪贴板横幅").OnClick(func() {
				a.lastActivity = ctx.Now()
				a.dismissClipboardBanner()
			}).Style(
				s.Width(28), s.Height(28), s.Radius(radiusPill),
				s.Background(th.ControlActive), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
				s.Pressed(s.Scale(.92)),
				ui.Animate(&ui.Transition{Pose: true, Animation: ui.Animation{Duration: 90 * time.Millisecond}}),
			).Children(func() {
				ui.Text("×").Style(s.FontSize(15), s.FontWeight(s.Semibold), s.TextColor(th.TextMuted), s.MaxLines(1))
			})
		})
	})
}

func (a *app) clipboardSheetOverlay() {
	ctx := ui.Current()
	safeArea := ctx.SafeArea()
	size := ctx.Size()
	ui.DynamicOn(func() int {
		a.revision.Get()
		if a.clipTick != nil {
			return a.clipTick.Get()
		}
		return 0
	}, func(int) {
		if !a.clip.sheetOpen || a.blackout {
			return
		}
		th := remotePalette(ctx.Theme().Dark)
		modeBadge := clipboardSyncModeLabel(a.clip.mode)

		sheetPads := func(in ui.Insets) (top, right, bottom, left float32) {
			return max(float32(16), in.Top+16),
				max(float32(14), in.Right+12),
				max(float32(16), in.Bottom+12),
				max(float32(14), in.Left+12)
		}

		ui.Box().Style(
			s.Position(s.Absolute), s.Top(0), s.Bottom(0), s.Left(0), s.Right(0),
			s.ZIndex(70),
			s.Background(s.Hex("#000000").Alpha(0.38)),
			s.Align(s.Center), s.Justify(s.End),
			s.Dynamic(func() s.Attr {
				top, right, bottom, left := sheetPads(safeArea.Get())
				return s.Padding(top, right, bottom, left)
			}),
		).Children(func() {
			// Backdrop tap target behind the card.
			ui.Box().Role(ui.RoleButton).Label("关闭剪贴板背景").OnClick(func() {
				a.closeClipboardSheet()
			}).Style(s.Position(s.Absolute), s.Top(0), s.Bottom(0), s.Left(0), s.Right(0))

			ui.Column().Label("剪贴板面板").Style(
				s.Width(s.Fill), s.MaxWidth(560), s.Padding(14), s.Gap(10),
				s.Background(th.FloatingBg), s.BorderWidth(1), s.BorderColor(th.BorderStrong),
				s.Radius(radiusStage), s.Shadow(th.ShadowFloat),
				s.Dynamic(func() s.Attr {
					top, _, bottom, _ := sheetPads(safeArea.Get())
					availH := size.Get().Height - top - bottom
					maxH := float32(460)
					if availH > 0 {
						maxH = min(maxH, max(float32(200), availH))
					}
					return s.MaxHeight(maxH)
				}),
			).Children(func() {
				// Header row: title + mode badge + close button.
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8), s.NoShrink(true)).Children(func() {
					ui.Text("跨端剪贴板").Style(s.FontSize(16), s.FontWeight(s.Bold), s.TextColor(th.Text), s.MaxLines(1))
					ui.Box().Style(
						s.Height(24), s.Padding(0, 8), s.Radius(radiusPill),
						s.Background(th.AccentSoft), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
					).Children(func() {
						ui.Text(modeBadge).Style(s.FontSize(11.5), s.FontWeight(s.Semibold), s.TextColor(th.AccentText), s.MaxLines(1))
					})
					ui.Box().Style(s.Grow(1))
					ui.Box().Role(ui.RoleButton).Label("关闭剪贴板面板").OnClick(func() {
						a.closeClipboardSheet()
					}).Style(
						s.Width(30), s.Height(30), s.Radius(radiusPill),
						s.Background(th.ControlActive), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
					).Children(func() {
						ui.Text("×").Style(s.FontSize(16), s.FontWeight(s.Semibold), s.TextColor(th.TextMuted))
					})
				})

				// Interactive 4-mode clipboard sync segmented control (智能 / 自动 / 手动 / 关闭).
				currentMode := a.clip.mode.Normalized()
				ui.Row().Style(
					s.Width(s.Fill), s.Height(36), s.Padding(3), s.Gap(4), s.NoShrink(true),
					s.Background(th.ControlBg), s.BorderWidth(1), s.BorderColor(th.BorderSubtle),
					s.Radius(radiusControl), s.Align(s.Center),
				).Children(func() {
					for _, opt := range []struct {
						mode  domain.ClipboardSyncMode
						label string
					}{
						{domain.ClipboardSyncSmart, "智能"},
						{domain.ClipboardSyncAuto, "自动"},
						{domain.ClipboardSyncManual, "手动"},
						{domain.ClipboardSyncOff, "关闭"},
					} {
						m := opt.mode
						selected := currentMode == m
						bg := s.Transparent
						fg := th.TextMuted
						if selected {
							bg = th.AccentSoft
							fg = th.AccentText
						}
						ui.Box().Role(ui.RoleButton).Label(opt.label).OnClick(func() {
							a.lastActivity = ctx.Now()
							a.setClipboardSyncMode(m)
						}).Style(
							s.Grow(1), s.Basis(0), s.Height(28), s.Radius(9),
							s.Background(bg), s.Align(s.Center), s.Justify(s.Center),
							s.Pressed(s.Scale(.96)),
							ui.Animate(&ui.Transition{Pose: true, Animation: ui.Animation{Duration: 90 * time.Millisecond}}),
						).Children(func() {
							ui.Text(opt.label).Style(s.FontSize(13), s.FontWeight(s.Semibold), s.TextColor(fg), s.MaxLines(1))
						})
					}
				})

				// Action row: push phone clipboard + pull desktop clipboard.
				ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.NoShrink(true)).Children(func() {
					ui.Box().Role(ui.RoleButton).Label("发送手机剪贴板到电脑").OnClick(func() {
						a.lastActivity = ctx.Now()
						a.pushPhoneClipboardToDesktop()
					}).Style(
						s.Grow(1), s.Basis(0), s.Height(38), s.Padding(0, 10),
						s.Radius(radiusControl), s.Background(th.Accent),
						s.Align(s.Center), s.Justify(s.Center),
						s.Pressed(s.Scale(.97)),
						ui.Animate(&ui.Transition{Pose: true, Animation: ui.Animation{Duration: 90 * time.Millisecond}}),
					).Children(func() {
						ui.Text("发送手机剪贴板到电脑").Style(s.FontSize(12.5), s.FontWeight(s.Semibold), s.TextColor(th.White), s.MaxLines(1))
					})
					ui.Box().Role(ui.RoleButton).Label("拉取电脑剪贴板").OnClick(func() {
						a.lastActivity = ctx.Now()
						a.pullDesktopClipboard()
					}).Style(
						s.Grow(0), s.NoShrink(true), s.Height(38), s.Padding(0, 12),
						s.Radius(radiusControl), s.Background(th.ControlActive),
						s.BorderWidth(1), s.BorderColor(th.BorderSubtle),
						s.Align(s.Center), s.Justify(s.Center),
						s.Pressed(s.Scale(.97)),
						ui.Animate(&ui.Transition{Pose: true, Animation: ui.Animation{Duration: 90 * time.Millisecond}}),
					).Children(func() {
						ui.Text("拉取电脑剪贴板").Style(s.FontSize(12.5), s.FontWeight(s.Semibold), s.TextColor(th.Text), s.MaxLines(1))
					})
				})

				ui.Box().Style(s.Width(s.Fill), s.Height(1), s.Background(th.BorderSubtle), s.NoShrink(true))

				if len(a.clip.history) == 0 {
					ui.Box().Style(s.Width(s.Fill), s.Padding(20, 8), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
						ui.Text("暂无同步记录 · 复制电脑文字或点击上方按钮即可同步").Style(s.FontSize(12.5), s.TextColor(th.TextMuted), s.TextAlign(s.Center))
					})
					return
				}

				ui.ScrollView().Style(s.Width(s.Fill), s.Grow(1), s.Shrink(1), s.Dynamic(func() s.Attr {
					top, _, bottom, _ := sheetPads(safeArea.Get())
					availH := size.Get().Height - top - bottom
					maxListH := float32(290)
					if availH > 0 {
						maxListH = min(maxListH, max(float32(80), availH-170))
					}
					return s.MaxHeight(maxListH)
				})).Children(func() {
					ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
						for i, raw := range a.clip.history {
							item := raw
							origin := item.OriginName
							if origin == "" {
								origin = "电脑"
							}
							meta := fmt.Sprintf("%s · %d B", origin, item.ByteLen)
							preview := item.Preview
							if preview == "" {
								preview = domain.ClipboardPreview(item.Text, 120)
							}
							ui.Row().Style(
								s.Width(s.Fill), s.Padding(10, 10), s.Gap(8),
								s.Background(cardControlBg(th)), s.BorderWidth(1), s.BorderColor(th.BorderSubtle),
								s.Radius(radiusControl), s.Align(s.Center), s.NoShrink(true),
							).Children(func() {
								ui.Column().Style(s.Grow(1), s.Basis(0), s.MinWidth(0), s.Gap(2)).Children(func() {
									ui.Text(preview).Style(s.FontSize(13), s.FontWeight(s.Medium), s.TextColor(th.Text), s.MaxLines(2), s.Ellipsis("…"))
									ui.Text(meta).Style(s.FontSize(11), s.TextColor(th.TextMuted), s.MaxLines(1))
								})
								ui.Row().Style(s.Gap(4), s.NoShrink(true)).Children(func() {
									ui.Box().Role(ui.RoleButton).Label(fmt.Sprintf("复制历史 %d", i+1)).OnClick(func() {
										a.lastActivity = ctx.Now()
										a.copyClipboardItemToLocal(item)
									}).Style(
										s.Height(28), s.Padding(0, 8), s.Radius(8),
										s.Background(th.AccentSoft), s.Align(s.Center), s.Justify(s.Center),
									).Children(func() {
										ui.Text("复制").Style(s.FontSize(11.5), s.FontWeight(s.Semibold), s.TextColor(th.AccentText))
									})
									ui.Box().Role(ui.RoleButton).Label(fmt.Sprintf("发送历史 %d", i+1)).OnClick(func() {
										a.lastActivity = ctx.Now()
										a.pushClipboardTextToDesktop(item.Text)
									}).Style(
										s.Height(28), s.Padding(0, 8), s.Radius(8),
										s.Background(th.ControlActive), s.Align(s.Center), s.Justify(s.Center),
									).Children(func() {
										ui.Text("发电脑").Style(s.FontSize(11.5), s.FontWeight(s.Semibold), s.TextColor(th.Text))
									})
								})
							})
						}
					})
				})
			})
		})
	})
}
