package mobileapp

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"runtime"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/domain"
)

const (
	touchBarModeApp       = "app"
	touchBarModeAI        = "ai"
	touchBarModeDual      = "dual"
	touchBarModeCollapsed = "collapsed"

	inputMirrorDebounce  = 90 * time.Millisecond
	inputMirrorEchoGuard = 250 * time.Millisecond

	clipboardHistoryLimit   = 10
	clipboardBannerDuration = 8 * time.Second
)

type touchBarState struct {
	hasRemote bool
	mode      string
	state     domain.TouchBarState
}

type inputMirrorState struct {
	seen              bool
	state             domain.InputMirrorSnapshot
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

var fallbackTouchBarItems = []domain.TouchBarItem{
	{
		ID:     "fallback-ai-polish",
		Label:  "AI 润色",
		Kind:   domain.TouchBarKindAI,
		Action: domain.TouchBarAIPolishSelection,
		Accent: true,
		Group:  domain.TouchBarGroupMypeless,
	},
	{
		ID:     "fallback-ai-translate",
		Label:  "AI 翻译",
		Kind:   domain.TouchBarKindAI,
		Action: domain.TouchBarAITranslateSelection,
		Accent: true,
		Group:  domain.TouchBarGroupMypeless,
	},
	{
		ID:     "fallback-clipboard-sync",
		Label:  "同步剪贴板",
		Kind:   domain.TouchBarKindAction,
		Action: domain.TouchBarActionClipboardSync,
		Group:  domain.TouchBarGroupMypeless,
	},
	{
		ID:     "fallback-screen",
		Label:  "看屏",
		Kind:   domain.TouchBarKindAction,
		Action: domain.TouchBarActionScreen,
		Group:  domain.TouchBarGroupMypeless,
	},
	{
		ID:     "fallback-file-drop",
		Label:  "传图",
		Kind:   domain.TouchBarKindAction,
		Action: domain.TouchBarActionFileDrop,
		Group:  domain.TouchBarGroupMypeless,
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
	a.touchBar.state = domain.TouchBarState{}
	if a.touchBar.mode == touchBarModeDual || a.touchBar.mode == touchBarModeApp {
		a.touchBar.mode = ""
	}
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
	wasRemote := a.touchBar.hasRemote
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
	if !wasRemote || a.touchBar.mode == "" {
		if len(a.touchBar.state.AppItems) > 0 {
			a.touchBar.mode = touchBarModeApp
		} else {
			a.touchBar.mode = touchBarModeAI
		}
	}
	a.bumpTouchBar()
}

func (a *app) touchBarVisible() bool {
	if a.touchBar.hasRemote && !a.touchBar.state.Enabled {
		return false
	}
	return true
}

func (a *app) touchBarActiveMode() string {
	if a.touchBar.mode == touchBarModeCollapsed {
		return touchBarModeCollapsed
	}
	if !a.touchBar.hasRemote {
		return touchBarModeAI
	}
	hasApp := len(a.touchBar.state.AppItems) > 0
	hasAI := len(a.touchBar.state.MypelessItems) > 0
	switch a.touchBar.mode {
	case touchBarModeDual:
		if hasApp && hasAI {
			return touchBarModeDual
		}
	case touchBarModeAI:
		if hasAI {
			return touchBarModeAI
		}
	case touchBarModeApp:
		if hasApp {
			return touchBarModeApp
		}
	}
	if hasApp {
		return touchBarModeApp
	}
	if hasAI {
		return touchBarModeAI
	}
	return touchBarModeCollapsed
}

func (a *app) cycleTouchBarMode() {
	if !a.touchBar.hasRemote {
		if a.touchBar.mode == touchBarModeCollapsed {
			a.touchBar.mode = touchBarModeAI
		} else {
			a.touchBar.mode = touchBarModeCollapsed
		}
		a.bumpTouchBar()
		return
	}
	hasApp := len(a.touchBar.state.AppItems) > 0
	hasAI := len(a.touchBar.state.MypelessItems) > 0
	cur := a.touchBarActiveMode()
	switch {
	case hasApp && hasAI:
		switch cur {
		case touchBarModeApp:
			a.touchBar.mode = touchBarModeAI
		case touchBarModeAI:
			a.touchBar.mode = touchBarModeDual
		case touchBarModeDual:
			a.touchBar.mode = touchBarModeCollapsed
		default:
			a.touchBar.mode = touchBarModeApp
		}
	case hasApp:
		if cur == touchBarModeCollapsed {
			a.touchBar.mode = touchBarModeApp
		} else {
			a.touchBar.mode = touchBarModeCollapsed
		}
	case hasAI:
		if cur == touchBarModeCollapsed {
			a.touchBar.mode = touchBarModeAI
		} else {
			a.touchBar.mode = touchBarModeCollapsed
		}
	default:
		a.touchBar.mode = touchBarModeCollapsed
	}
	a.bumpTouchBar()
}

func (a *app) touchBarAppLabel() string {
	if !a.touchBar.hasRemote {
		return "通用"
	}
	if name := strings.TrimSpace(a.touchBar.state.AppName); name != "" {
		return name
	}
	if prof := strings.TrimSpace(a.touchBar.state.ProfileName); prof != "" {
		return prof
	}
	return "通用"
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
				a.startScreen()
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

func (a *app) touchBarStrip() {
	ctx := ui.Current()
	ui.DynamicOn(func() [2]int {
		a.revision.Get()
		tb := 0
		if a.touchBarTick != nil {
			tb = a.touchBarTick.Get()
		}
		cl := 0
		if a.clipTick != nil {
			cl = a.clipTick.Get()
		}
		return [2]int{tb, cl}
	}, func([2]int) {
		if !a.touchBarVisible() {
			return
		}
		th := remotePalette(ctx.Theme().Dark)
		mode := a.touchBarActiveMode()
		appLabel := a.touchBarAppLabel()

		renderItems := func(items []domain.TouchBarItem) {
			for _, raw := range items {
				item := raw
				display := item.Label
				if item.Short != "" && utf8.RuneCountInString(item.Label) > 6 {
					display = item.Short
				}
				bg := th.ControlBg
				border := th.BorderSubtle
				fg := th.Text
				if item.Accent || item.Kind == domain.TouchBarKindAI {
					bg = th.AccentSoft
					border = th.Accent.Alpha(0.28)
					fg = th.AccentText
				}
				hasClipBadge := item.Kind == domain.TouchBarKindAction &&
					item.Action == domain.TouchBarActionClipboardSync &&
					len(a.clip.history) > 0

				ui.Box().KeepFocus().Role(ui.RoleButton).Label(item.Label).OnClick(func() {
					a.executeTouchBarItem(item)
				}).Style(
					s.Height(32), s.Padding(0, 10),
					s.Background(bg), s.BorderWidth(1), s.BorderColor(border),
					s.Radius(radiusControl), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
					s.Pressed(s.Scale(.95)),
					ui.Animate(&ui.Transition{Pose: true, Animation: ui.Animation{Duration: 90 * time.Millisecond}}),
				).Children(func() {
					ui.Row().Style(s.Align(s.Center), s.Gap(4)).Children(func() {
						ui.Text(display).Style(s.FontSize(12.5), s.FontWeight(s.Semibold), s.TextColor(fg), s.MaxLines(1))
						if hasClipBadge {
							ui.Box().Style(s.Width(6), s.Height(6), s.Radius(3), s.Background(th.Accent), s.NoShrink(true))
						}
					})
				})
			}
		}

		capsuleText := appLabel
		switch mode {
		case touchBarModeAI:
			if a.touchBar.hasRemote {
				capsuleText = "AI"
			}
		case touchBarModeDual:
			capsuleText = appLabel + " · 双排"
		case touchBarModeCollapsed:
			capsuleText = appLabel + " ▸"
		}
		capsuleBg := th.ControlActive
		capsuleBorder := th.BorderStrong
		capsuleFg := th.Text
		if mode == touchBarModeAI && a.touchBar.hasRemote {
			capsuleBg = th.AccentSoft
			capsuleBorder = th.Accent.Alpha(0.32)
			capsuleFg = th.AccentText
		}

		capsule := func() {
			ui.Box().KeepFocus().Role(ui.RoleButton).Label("Touch Bar · "+appLabel).OnClick(func() {
				a.lastActivity = ctx.Now()
				if a.pad.haptic != nil {
					a.pad.haptic.Selection()
				}
				a.cycleTouchBarMode()
			}).Style(
				s.Height(32), s.Padding(0, 10),
				s.Background(capsuleBg), s.BorderWidth(1), s.BorderColor(capsuleBorder),
				s.Radius(radiusPill), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
				s.Pressed(s.Scale(.95)),
				ui.Animate(&ui.Transition{Pose: true, Animation: ui.Animation{Duration: 90 * time.Millisecond}}),
			).Children(func() {
				ui.Text(capsuleText).Style(s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(capsuleFg), s.MaxLines(1))
			})
		}

		fadeAttr := s.Dynamic(func() s.Attr {
			if a.toolsSig != nil && a.toolsSig.Get() != "" {
				return s.Opacity(0)
			}
			return s.Opacity(1)
		})

		if mode == touchBarModeDual && a.touchBar.hasRemote {
			ui.Column().KeepFocus().Style(s.Width(s.Fill), s.Gap(4), s.NoShrink(true), fadeAttr).Children(func() {
				ui.Row().KeepFocus().Style(s.Width(s.Fill), s.Height(34), s.Gap(6), s.Align(s.Center), s.Overflow(s.ScrollX), s.NoShrink(true)).Children(func() {
					capsule()
					renderItems(a.touchBar.state.AppItems)
				})
				ui.Row().KeepFocus().Style(s.Width(s.Fill), s.Height(34), s.Gap(6), s.Align(s.Center), s.Overflow(s.ScrollX), s.NoShrink(true)).Children(func() {
					ui.Box().Style(s.Height(28), s.Padding(0, 8), s.Radius(radiusPill), s.Background(th.AccentSoft), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Children(func() {
						ui.Text("AI").Style(s.FontSize(11.5), s.FontWeight(s.Semibold), s.TextColor(th.AccentText), s.MaxLines(1))
					})
					renderItems(a.touchBar.state.MypelessItems)
				})
			})
			return
		}

		ui.Row().KeepFocus().Style(s.Width(s.Fill), s.Height(36), s.Gap(6), s.Align(s.Center), s.Overflow(s.ScrollX), s.NoShrink(true), fadeAttr).Children(func() {
			capsule()
			if mode == touchBarModeCollapsed {
				return
			}
			if !a.touchBar.hasRemote {
				renderItems(fallbackTouchBarItems)
				return
			}
			if mode == touchBarModeAI {
				renderItems(a.touchBar.state.MypelessItems)
				return
			}
			renderItems(a.touchBar.state.AppItems)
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

func (a *app) receiveInputMirrorState(incoming *domain.InputMirrorSnapshot) {
	if incoming == nil {
		return
	}
	a.mirror.seen = true
	now := a.currentTime()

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
		a.bumpMirror()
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
		return
	}

	// Editable non-secure input field.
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
		return
	}

	if appSwitched {
		a.cancelInputMirrorDebounce()
		a.mirror.dirty = false
		a.mirror.pendingRemote = nil
		a.mirror.state = snap
		a.applyMirrorTextToEditor(snap.Text, snap.SelStart, snap.SelEnd)
		a.bumpMirror()
		return
	}

	// Do not clobber active IME composition.
	if a.editor != nil && a.editor.Composing() {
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
	if a.editor != nil && a.editor.Composing() {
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
	ui.DynamicOn(func() int {
		a.revision.Get()
		if a.mirrorTick != nil {
			return a.mirrorTick.Get()
		}
		return 0
	}, func(int) {
		if !a.isMirrorActive() || a.composerModeValue() == "keyboard" {
			return
		}
		th := remotePalette(ctx.Theme().Dark)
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

func (a *app) inputMirrorKeyboardBar() {
	ctx := ui.Current()
	ui.DynamicOn(func() int {
		a.revision.Get()
		if a.mirrorTick != nil {
			return a.mirrorTick.Get()
		}
		return 0
	}, func(int) {
		if !a.isMirrorActive() {
			return
		}
		th := remotePalette(ctx.Theme().Dark)
		appName := a.mirror.state.AppName
		text := "🔗 已同步"
		if appName != "" {
			text = "🔗 已同步 · " + appName
		}
		if a.mirror.state.Truncated {
			text += " · 部分内容"
		}
		bg := th.AccentSoft
		border := th.Accent.Alpha(0.28)
		fg := th.AccentText
		if a.mirror.state.Secure {
			text = "🔒 电脑密码框 · 安全输入"
			bg = th.WarningSoft
			border = th.Warning.Alpha(0.32)
			fg = th.WarningText
		}
		ui.Row().KeepFocus().Style(
			s.Width(s.Fill), s.Height(24), s.Padding(0, 10), s.Margin(0, 0, 6, 0),
			s.Radius(radiusPill), s.Background(bg),
			s.BorderWidth(1), s.BorderColor(border),
			s.Align(s.Center), s.Justify(s.SpaceBetween), s.NoShrink(true),
		).Children(func() {
			ui.Text(text).Style(s.FontSize(11.5), s.FontWeight(s.Semibold), s.TextColor(fg), s.MaxLines(1), s.SingleLine(true), s.Ellipsis("…"))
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

func (a *app) clipboardBannerOverlay() {
	ctx := ui.Current()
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

		ui.Row().KeepFocus().Style(
			s.Position(s.Absolute), s.Top(54), s.Left(12), s.Right(12),
			s.Padding(8, 10), s.Gap(8), s.Align(s.Center),
			s.Background(th.FloatingBg), s.BorderWidth(1), s.BorderColor(th.BorderStrong),
			s.Radius(radiusSubrow), s.Shadow(th.ShadowFloat),
		).Children(func() {
			ui.Text(title).Style(
				s.Grow(1), s.Basis(0), s.MinWidth(0),
				s.FontSize(12.5), s.FontWeight(s.Semibold), s.TextColor(th.Text),
				s.MaxLines(1), s.SingleLine(true), s.Ellipsis("…"),
			)
			ui.Box().KeepFocus().Role(ui.RoleButton).Label("复制").OnClick(func() {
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

		ui.Box().Style(
			s.Position(s.Absolute), s.Top(0), s.Bottom(0), s.Left(0), s.Right(0),
			s.Background(s.Hex("#000000").Alpha(0.38)),
			s.Padding(72, 14, 24, 14), s.Align(s.Center), s.Justify(s.End),
		).Children(func() {
			// Backdrop tap target behind the card.
			ui.Box().Role(ui.RoleButton).Label("关闭剪贴板背景").OnClick(func() {
				a.closeClipboardSheet()
			}).Style(s.Position(s.Absolute), s.Top(0), s.Bottom(0), s.Left(0), s.Right(0))

			ui.Column().Style(
				s.Width(s.Fill), s.MaxHeight(460), s.Padding(14), s.Gap(10),
				s.Background(th.FloatingBg), s.BorderWidth(1), s.BorderColor(th.BorderStrong),
				s.Radius(radiusStage), s.Shadow(th.ShadowFloat),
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

				ui.ScrollView().Style(s.Width(s.Fill), s.Grow(1), s.MaxHeight(290)).Children(func() {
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
