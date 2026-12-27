package domain

import (
	"slices"
	"strings"
)

type TouchBarItemKind string

const (
	TouchBarKindKey    TouchBarItemKind = "key"    // 发送快捷键 (Key + Modifiers)
	TouchBarKindMedia  TouchBarItemKind = "media"  // 媒体控制 (Action: play-pause/vol-up/vol-down/mute/prev/next)
	TouchBarKindAI     TouchBarItemKind = "ai"     // Mypeless 专属 AI 能力 (polish_selection / translate_selection / summarize_selection)
	TouchBarKindAction TouchBarItemKind = "action" // Mypeless 远控能力 (voice / screen / file_drop / clipboard_sync / input_mirror)
)

const (
	TouchBarGroupApp      = "app"
	TouchBarGroupMypeless = "mypeless"

	TouchBarMediaPrev = "prev"
	TouchBarMediaNext = "next"

	TouchBarAIPolishSelection    = "polish_selection"
	TouchBarAITranslateSelection = "translate_selection"
	TouchBarAISummarizeSelection = "summarize_selection"

	TouchBarActionVoice         = "voice"
	TouchBarActionScreen        = "screen"
	TouchBarActionFileDrop      = "file_drop"
	TouchBarActionClipboardSync = "clipboard_sync"
	TouchBarActionInputMirror   = "input_mirror"
)

type TouchBarItem struct {
	ID        string           `json:"id"`
	Label     string           `json:"label"`
	Short     string           `json:"short,omitempty"` // 窄屏缩写
	Icon      string           `json:"icon,omitempty"`  // 语义图标名（三端映射矢量图标）
	Kind      TouchBarItemKind `json:"kind"`
	Key       string           `json:"key,omitempty"`
	Modifiers []RemoteModifier `json:"modifiers,omitempty"`
	Action    string           `json:"action,omitempty"`
	Accent    bool             `json:"accent,omitempty"`
	Group     string           `json:"group,omitempty"` // "app" | "mypeless"
}

type TouchBarProfile struct {
	ID        string         `json:"id"`
	Name      string         `json:"name"`
	MatchApps []string       `json:"matchApps,omitempty"` // bundleID 前缀或小写应用名
	Items     []TouchBarItem `json:"items"`
}

type TouchBarSettings struct {
	Disabled       bool              `json:"disabled,omitempty"`
	CustomProfiles []TouchBarProfile `json:"customProfiles,omitempty"`
}

type TouchBarState struct {
	Enabled       bool           `json:"enabled"`
	AppName       string         `json:"appName,omitempty"`
	BundleID      string         `json:"bundleId,omitempty"`
	ProfileID     string         `json:"profileId"`
	ProfileName   string         `json:"profileName"`
	AppItems      []TouchBarItem `json:"appItems"`
	MypelessItems []TouchBarItem `json:"mypelessItems"`
}

var touchBarModifierOrder = [...]RemoteModifier{
	RemoteCmd,
	RemoteOpt,
	RemoteCtrl,
	RemoteShift,
}

// ValidTouchBarKey reports whether key is a canonical remote key accepted by
// desktop key injection backends.
func ValidTouchBarKey(key string) bool {
	switch key {
	case "enter", "backspace", "delete", "escape", "tab", "space",
		"up", "down", "left", "right", "home", "end", "pageup", "pagedown":
		return true
	}
	return len(key) == 1 && strings.Contains("abcdefghijklmnopqrstuvwxyz0123456789-=[]\\;',./`", key)
}

// NormalizeTouchBarKey normalizes common key casing/aliases and validates the result.
func NormalizeTouchBarKey(key string) (string, bool) {
	if key == " " {
		return "space", true
	}
	k := strings.ToLower(strings.TrimSpace(key))
	switch k {
	case "return":
		k = "enter"
	case "esc":
		k = "escape"
	case "del":
		k = "delete"
	}
	if !ValidTouchBarKey(k) {
		return "", false
	}
	return k, true
}

// ValidTouchBarModifiers reports whether every modifier is a supported
// RemoteModifier with no duplicates.
func ValidTouchBarModifiers(mods []RemoteModifier) bool {
	if len(mods) > len(touchBarModifierOrder) {
		return false
	}
	for i, mod := range mods {
		switch mod {
		case RemoteCmd, RemoteOpt, RemoteCtrl, RemoteShift:
		default:
			return false
		}
		if slices.Contains(mods[:i], mod) {
			return false
		}
	}
	return true
}

// NormalizeTouchBarModifiers validates modifiers (rejecting unknown or duplicate
// entries) and returns a fresh slice in canonical order [cmd, opt, ctrl, shift].
func NormalizeTouchBarModifiers(mods []RemoteModifier) ([]RemoteModifier, bool) {
	if len(mods) == 0 {
		return nil, true
	}
	if len(mods) > len(touchBarModifierOrder) {
		return nil, false
	}
	seen := make(map[RemoteModifier]struct{}, len(mods))
	for _, raw := range mods {
		mod := RemoteModifier(strings.ToLower(strings.TrimSpace(string(raw))))
		switch mod {
		case RemoteCmd, RemoteOpt, RemoteCtrl, RemoteShift:
		default:
			return nil, false
		}
		if _, dup := seen[mod]; dup {
			return nil, false
		}
		seen[mod] = struct{}{}
	}
	ordered := make([]RemoteModifier, 0, len(seen))
	for _, mod := range touchBarModifierOrder {
		if _, ok := seen[mod]; ok {
			ordered = append(ordered, mod)
		}
	}
	return ordered, true
}

// ValidTouchBarMediaAction reports whether action is a supported Touch Bar media action.
func ValidTouchBarMediaAction(action string) bool {
	switch action {
	case string(RemotePlayPause), string(RemoteVolumeUp), string(RemoteVolumeDown), string(RemoteMute),
		TouchBarMediaPrev, TouchBarMediaNext,
		string(RemoteBrightnessUp), string(RemoteBrightnessDown):
		return true
	}
	return false
}

// ValidTouchBarAIAction reports whether action is a supported Mypeless AI action.
func ValidTouchBarAIAction(action string) bool {
	switch action {
	case TouchBarAIPolishSelection, TouchBarAITranslateSelection, TouchBarAISummarizeSelection:
		return true
	}
	return false
}

// ValidTouchBarAction reports whether action is a supported Mypeless remote action.
func ValidTouchBarAction(action string) bool {
	switch action {
	case TouchBarActionVoice, TouchBarActionScreen, TouchBarActionFileDrop,
		TouchBarActionClipboardSync, TouchBarActionInputMirror:
		return true
	}
	return false
}

// ValidTouchBarGroup reports whether group is empty or one of "app" / "mypeless".
func ValidTouchBarGroup(group string) bool {
	return group == "" || group == TouchBarGroupApp || group == TouchBarGroupMypeless
}

func validTouchBarText(s string) bool {
	return s != "" && !strings.ContainsRune(s, 0)
}

// SanitizeTouchBarItem trims, canonicalizes, and validates a TouchBarItem.
// If item.Group is empty, defaultGroup is applied.
func SanitizeTouchBarItem(item TouchBarItem, defaultGroup string) (TouchBarItem, bool) {
	out := TouchBarItem{
		ID:     strings.TrimSpace(item.ID),
		Label:  strings.TrimSpace(item.Label),
		Short:  strings.TrimSpace(item.Short),
		Icon:   strings.TrimSpace(item.Icon),
		Kind:   TouchBarItemKind(strings.ToLower(strings.TrimSpace(string(item.Kind)))),
		Accent: item.Accent,
		Group:  strings.ToLower(strings.TrimSpace(item.Group)),
	}
	if !validTouchBarText(out.ID) || !validTouchBarText(out.Label) {
		return TouchBarItem{}, false
	}
	if strings.ContainsRune(out.Short, 0) || strings.ContainsRune(out.Icon, 0) {
		return TouchBarItem{}, false
	}
	if out.Group == "" {
		out.Group = defaultGroup
	}
	if !ValidTouchBarGroup(out.Group) {
		return TouchBarItem{}, false
	}

	rawAction := strings.ToLower(strings.TrimSpace(item.Action))
	rawKey := strings.TrimSpace(item.Key)

	switch out.Kind {
	case TouchBarKindKey:
		if rawAction != "" {
			return TouchBarItem{}, false
		}
		key, ok := NormalizeTouchBarKey(item.Key)
		if !ok {
			return TouchBarItem{}, false
		}
		mods, ok := NormalizeTouchBarModifiers(item.Modifiers)
		if !ok {
			return TouchBarItem{}, false
		}
		out.Key = key
		out.Modifiers = mods
	case TouchBarKindMedia:
		if rawKey != "" || len(item.Modifiers) > 0 || !ValidTouchBarMediaAction(rawAction) {
			return TouchBarItem{}, false
		}
		out.Action = rawAction
	case TouchBarKindAI:
		if rawKey != "" || len(item.Modifiers) > 0 || !ValidTouchBarAIAction(rawAction) {
			return TouchBarItem{}, false
		}
		out.Action = rawAction
	case TouchBarKindAction:
		if rawKey != "" || len(item.Modifiers) > 0 || !ValidTouchBarAction(rawAction) {
			return TouchBarItem{}, false
		}
		out.Action = rawAction
	default:
		return TouchBarItem{}, false
	}
	return out, true
}

// ValidTouchBarItem reports whether item is already valid without modification.
func ValidTouchBarItem(item TouchBarItem) bool {
	if !validTouchBarText(item.ID) || !validTouchBarText(item.Label) {
		return false
	}
	if strings.ContainsRune(item.Short, 0) || strings.ContainsRune(item.Icon, 0) || !ValidTouchBarGroup(item.Group) {
		return false
	}
	switch item.Kind {
	case TouchBarKindKey:
		return item.Action == "" && ValidTouchBarKey(item.Key) && ValidTouchBarModifiers(item.Modifiers)
	case TouchBarKindMedia:
		return item.Key == "" && len(item.Modifiers) == 0 && ValidTouchBarMediaAction(item.Action)
	case TouchBarKindAI:
		return item.Key == "" && len(item.Modifiers) == 0 && ValidTouchBarAIAction(item.Action)
	case TouchBarKindAction:
		return item.Key == "" && len(item.Modifiers) == 0 && ValidTouchBarAction(item.Action)
	default:
		return false
	}
}

// Equal reports whether two TouchBarItem values are structurally identical.
func (a TouchBarItem) Equal(b TouchBarItem) bool {
	return a.ID == b.ID &&
		a.Label == b.Label &&
		a.Short == b.Short &&
		a.Icon == b.Icon &&
		a.Kind == b.Kind &&
		a.Key == b.Key &&
		a.Action == b.Action &&
		a.Accent == b.Accent &&
		a.Group == b.Group &&
		slices.Equal(a.Modifiers, b.Modifiers)
}

// Equal reports whether two TouchBarState values are structurally identical.
func (a TouchBarState) Equal(b TouchBarState) bool {
	return a.Enabled == b.Enabled &&
		a.AppName == b.AppName &&
		a.BundleID == b.BundleID &&
		a.ProfileID == b.ProfileID &&
		a.ProfileName == b.ProfileName &&
		slices.EqualFunc(a.AppItems, b.AppItems, func(x, y TouchBarItem) bool { return x.Equal(y) }) &&
		slices.EqualFunc(a.MypelessItems, b.MypelessItems, func(x, y TouchBarItem) bool { return x.Equal(y) })
}
