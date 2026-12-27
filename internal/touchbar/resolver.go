package touchbar

import (
	"context"
	"strings"
	"unicode"

	"github.com/ybbapp/mypeless/internal/domain"
)

const (
	defaultMaxAppItems = 12

	axMenuModShift     uint32 = 1 << 0
	axMenuModOption    uint32 = 1 << 1
	axMenuModControl   uint32 = 1 << 2
	axMenuModNoCommand uint32 = 1 << 3
)

// MenuBarProbeFunc optionally discovers enabled menu shortcuts for a running app PID.
type MenuBarProbeFunc func(ctx context.Context, pid int) []domain.TouchBarItem

// Option configures a Resolver instance.
type Option func(*Resolver)

// WithMenuBarProber overrides the platform menu bar prober (useful for testing
// or disabling menu probing by passing nil).
func WithMenuBarProber(fn MenuBarProbeFunc) Option {
	return func(r *Resolver) {
		r.probeMenuBar = fn
	}
}

// WithMaxAppItems sets the upper bound on AppItems returned by Resolve.
func WithMaxAppItems(limit int) Option {
	return func(r *Resolver) {
		if limit > 0 {
			r.maxAppItems = limit
		}
	}
}

// Resolver builds app-aware dynamic Touch Bar states from foreground app metadata,
// built-in scene profiles, user custom profiles, and optional macOS AXMenuBar discovery.
// Resolver is safe for concurrent use by multiple goroutines.
type Resolver struct {
	builtins     []domain.TouchBarProfile
	general      domain.TouchBarProfile
	mypeless     []domain.TouchBarItem
	probeMenuBar MenuBarProbeFunc
	maxAppItems  int
}

// NewResolver constructs a Resolver initialized with the 7 curated built-in
// scene profiles. Automatic AXMenuBar probing is disabled by default so the
// main Touch Bar never fills with low-value File/App menu noise; ProbeMenuBar
// remains available as an opt-in candidate pool via WithMenuBarProber.
func NewResolver(opts ...Option) *Resolver {
	all := BuiltinProfiles()
	specific := make([]domain.TouchBarProfile, 0, len(all))
	var general domain.TouchBarProfile
	for _, p := range all {
		if p.ID == ProfileGeneral {
			general = p
			continue
		}
		specific = append(specific, p)
	}
	r := &Resolver{
		builtins:     specific,
		general:      general,
		mypeless:     []domain.TouchBarItem{},
		probeMenuBar: nil,
		maxAppItems:  defaultMaxAppItems,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(r)
		}
	}
	return r
}

// Resolve resolves the active TouchBarState for the foreground application.
// Priority:
//  1. Disabled setting -> Enabled=false with empty non-nil item slices.
//  2. User CustomProfiles matching MatchApps (or overriding a matched built-in profile ID).
//  3. Built-in scene catalog (browser, ide, terminal, finder, chat, media).
//  4. Built-in general fallback profile.
//
// When not overridden by a custom profile and pid > 0, optional menu bar
// discovery supplements AppItems with unique, validated shortcuts.
func (r *Resolver) Resolve(
	ctx context.Context,
	appName string,
	bundleID string,
	pid int,
	settings domain.TouchBarSettings,
) domain.TouchBarState {
	cleanApp := strings.TrimSpace(appName)
	cleanBundle := strings.TrimSpace(bundleID)

	if settings.Disabled {
		return domain.TouchBarState{
			Enabled:       false,
			AppName:       cleanApp,
			BundleID:      cleanBundle,
			ProfileID:     "",
			ProfileName:   "",
			AppItems:      []domain.TouchBarItem{},
			MypelessItems: []domain.TouchBarItem{},
		}
	}

	profile, isCustom := r.selectProfile(cleanApp, cleanBundle, settings.CustomProfiles)

	candidates := cloneItems(profile.Items)
	if !isCustom && pid > 0 && r.probeMenuBar != nil && (ctx == nil || ctx.Err() == nil) {
		if probed := r.probeMenuBar(ctx, pid); len(probed) > 0 {
			candidates = append(candidates, probed...)
		}
	}

	appItems := sanitizeAndDedupeItems(candidates, domain.TouchBarGroupApp, r.maxAppItems)
	mypelessItems := sanitizeAndDedupeItems(r.mypeless, domain.TouchBarGroupMypeless, 0)

	profileID := strings.TrimSpace(profile.ID)
	profileName := strings.TrimSpace(profile.Name)
	if profileID == "" {
		profileID = ProfileGeneral
	}
	if profileName == "" {
		profileName = profileID
	}

	return domain.TouchBarState{
		Enabled:       true,
		AppName:       cleanApp,
		BundleID:      cleanBundle,
		ProfileID:     profileID,
		ProfileName:   profileName,
		AppItems:      appItems,
		MypelessItems: mypelessItems,
	}
}

// Equal reports whether two TouchBarState values are equivalent, enabling
// upper layers to push touchbar-state over WebRTC only on meaningful changes.
func Equal(a, b domain.TouchBarState) bool {
	return a.Equal(b)
}

func (r *Resolver) selectProfile(appName, bundleID string, custom []domain.TouchBarProfile) (domain.TouchBarProfile, bool) {
	normBundle := normalizeBundleID(bundleID)
	normApp := normalizeAppName(appName)

	// 1. Custom profiles with explicit MatchApps take highest priority.
	for _, cp := range custom {
		if len(cp.MatchApps) == 0 {
			continue
		}
		if matchesAnyApp(cp.MatchApps, normBundle, normApp) {
			return cp, true
		}
	}

	// 2. Match against specific built-in scene profiles.
	matched := r.general
	for _, bp := range r.builtins {
		if matchesAnyApp(bp.MatchApps, normBundle, normApp) {
			matched = bp
			break
		}
	}

	// 3. Allow a custom profile with matching ID and empty MatchApps to override
	// the matched built-in scene (including "general").
	for _, cp := range custom {
		if len(cp.MatchApps) == 0 && strings.EqualFold(strings.TrimSpace(cp.ID), matched.ID) {
			return cp, true
		}
	}

	if matched.ID == ProfileIDE {
		matched = specializedIDEProfile(matched, normBundle, normApp)
	}

	return matched, false
}

func normalizeBundleID(bundleID string) string {
	return strings.ToLower(strings.TrimSpace(bundleID))
}

func stripSingleExtension(s string) string {
	s = strings.TrimSuffix(s, ".exe")
	if strings.HasSuffix(s, ".app") && strings.Count(s, ".") == 1 {
		s = strings.TrimSuffix(s, ".app")
	}
	return strings.TrimSpace(s)
}

func normalizeAppName(appName string) string {
	s := strings.ToLower(strings.TrimSpace(appName))
	if idx := strings.LastIndexAny(s, `/\`); idx >= 0 {
		s = s[idx+1:]
	}
	return stripSingleExtension(s)
}

func normalizeMatchPattern(pattern string) string {
	s := strings.ToLower(strings.TrimSpace(pattern))
	if idx := strings.LastIndexAny(s, `/\`); idx >= 0 {
		s = s[idx+1:]
	}
	return stripSingleExtension(s)
}

func matchesAnyApp(patterns []string, normBundle, normApp string) bool {
	for _, raw := range patterns {
		pat := normalizeMatchPattern(raw)
		if pat == "" {
			continue
		}
		if strings.Contains(pat, ".") {
			if normBundle != "" && strings.HasPrefix(normBundle, pat) {
				return true
			}
			if normApp != "" && normApp == pat {
				return true
			}
			continue
		}
		if normApp != "" && matchAppNameToken(normApp, pat) {
			return true
		}
		if normBundle != "" && normBundle == pat {
			return true
		}
	}
	return false
}

func matchAppNameToken(normApp, pat string) bool {
	if normApp == pat {
		return true
	}
	if len(pat) >= 3 && (strings.HasPrefix(normApp, pat+" ") || strings.HasPrefix(normApp, pat+"-")) {
		return true
	}
	return false
}

func sanitizeAndDedupeItems(items []domain.TouchBarItem, defaultGroup string, limit int) []domain.TouchBarItem {
	out := make([]domain.TouchBarItem, 0, len(items))
	seenID := make(map[string]struct{}, len(items))
	seenSig := make(map[string]struct{}, len(items))

	for _, raw := range items {
		item, ok := domain.SanitizeTouchBarItem(raw, defaultGroup)
		if !ok {
			continue
		}
		idKey := strings.ToLower(item.ID)
		sig := touchBarItemSignature(item)
		if _, dup := seenID[idKey]; dup {
			continue
		}
		if _, dup := seenSig[sig]; dup {
			continue
		}
		seenID[idKey] = struct{}{}
		seenSig[sig] = struct{}{}
		out = append(out, item)
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out
}

func touchBarItemSignature(item domain.TouchBarItem) string {
	switch item.Kind {
	case domain.TouchBarKindKey:
		if len(item.Modifiers) == 0 {
			return "key:" + item.Key
		}
		var b strings.Builder
		b.WriteString("key:")
		for i, mod := range item.Modifiers {
			if i > 0 {
				b.WriteByte('+')
			}
			b.WriteString(string(mod))
		}
		b.WriteByte('+')
		b.WriteString(item.Key)
		return b.String()
	default:
		return string(item.Kind) + ":" + item.Action
	}
}

var axVirtualKeyMap = map[int64]string{
	36:  "enter",
	48:  "tab",
	49:  "space",
	51:  "backspace",
	53:  "escape",
	115: "home",
	116: "pageup",
	117: "delete",
	119: "end",
	121: "pagedown",
	123: "left",
	124: "right",
	125: "down",
	126: "up",
}

func decodeAXMenuKey(cmdChar string, virtualKey int64, hasVirtualKey bool) (string, bool) {
	if cmdChar != "" {
		if k, ok := domain.NormalizeTouchBarKey(cmdChar); ok {
			return k, true
		}
	}
	if hasVirtualKey {
		if k, ok := axVirtualKeyMap[virtualKey]; ok {
			return k, true
		}
	}
	return "", false
}

// decodeAXMenuModifiers decodes macOS AXMenuItemModifiers where Command is
// enabled by default unless kAXMenuItemModifierNoCommand (1<<3) is set.
func decodeAXMenuModifiers(mask uint32) []domain.RemoteModifier {
	mods := make([]domain.RemoteModifier, 0, 4)
	if mask&axMenuModNoCommand == 0 {
		mods = append(mods, domain.RemoteCmd)
	}
	if mask&axMenuModOption != 0 {
		mods = append(mods, domain.RemoteOpt)
	}
	if mask&axMenuModControl != 0 {
		mods = append(mods, domain.RemoteCtrl)
	}
	if mask&axMenuModShift != 0 {
		mods = append(mods, domain.RemoteShift)
	}
	return mods
}

func shouldSkipTopMenuTitle(title string) bool {
	t := strings.ToLower(strings.TrimSpace(title))
	switch t {
	case "apple", "\uf8ff", "help", "帮助":
		return true
	}
	return false
}

func shouldSkipMenuShortcut(key string, mods []domain.RemoteModifier) bool {
	if len(mods) == 0 {
		return true
	}
	// Avoid destructive or disruptive app-lifecycle shortcuts in dynamic discovery.
	if len(mods) == 1 && mods[0] == domain.RemoteCmd {
		switch key {
		case "q", "h", "m", ",":
			return true
		}
	}
	if len(mods) == 2 && mods[0] == domain.RemoteCmd && mods[1] == domain.RemoteOpt && key == "h" {
		return true
	}
	return false
}

func buildMenuBarItem(title, key string, mods []domain.RemoteModifier) (domain.TouchBarItem, bool) {
	clean := cleanMenuLabel(title)
	if clean == "" || shouldSkipMenuShortcut(key, mods) {
		return domain.TouchBarItem{}, false
	}
	normMods, ok := domain.NormalizeTouchBarModifiers(mods)
	if !ok || len(normMods) == 0 {
		return domain.TouchBarItem{}, false
	}
	id := "menu." + shortcutIDSlug(key, normMods)
	candidate := domain.TouchBarItem{
		ID:        id,
		Label:     clean,
		Short:     abbreviateMenuLabel(clean),
		Icon:      inferMenuIcon(clean, key),
		Kind:      domain.TouchBarKindKey,
		Key:       key,
		Modifiers: normMods,
		Group:     domain.TouchBarGroupApp,
	}
	return domain.SanitizeTouchBarItem(candidate, domain.TouchBarGroupApp)
}

func cleanMenuLabel(title string) string {
	s := strings.TrimSpace(title)
	s = strings.TrimSuffix(s, "...")
	s = strings.TrimSuffix(s, "…")
	s = strings.TrimSpace(s)
	if s == "" || strings.ContainsRune(s, 0) {
		return ""
	}
	// Cap label length to keep mobile Touch Bar buttons legible.
	runes := []rune(s)
	if len(runes) > 24 {
		s = strings.TrimSpace(string(runes[:24]))
	}
	return s
}

func abbreviateMenuLabel(label string) string {
	runes := []rune(label)
	if len(runes) <= 6 {
		return label
	}
	// Prefer first word for English labels when short enough.
	if idx := strings.IndexFunc(label, unicode.IsSpace); idx > 0 {
		first := []rune(label[:idx])
		if len(first) >= 2 && len(first) <= 8 {
			return string(first)
		}
	}
	return string(runes[:6])
}

func shortcutIDSlug(key string, mods []domain.RemoteModifier) string {
	var b strings.Builder
	for _, m := range mods {
		b.WriteString(string(m))
		b.WriteByte('_')
	}
	for _, r := range key {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		} else {
			b.WriteString(punctuationSlug(r))
		}
	}
	return b.String()
}

func punctuationSlug(r rune) string {
	switch r {
	case '[':
		return "lbracket"
	case ']':
		return "rbracket"
	case '/':
		return "slash"
	case '\\':
		return "backslash"
	case '-':
		return "minus"
	case '=':
		return "equal"
	case ';':
		return "semi"
	case '\'':
		return "quote"
	case ',':
		return "comma"
	case '.':
		return "dot"
	case '`':
		return "grave"
	default:
		return "key"
	}
}

func inferMenuIcon(label, key string) string {
	lower := strings.ToLower(label)
	switch {
	case strings.Contains(lower, "search") || strings.Contains(lower, "find") || strings.Contains(lower, "查找") || strings.Contains(lower, "搜索"):
		return "search"
	case strings.Contains(lower, "save") || strings.Contains(lower, "保存"):
		return "save"
	case strings.Contains(lower, "new") || strings.Contains(lower, "新建") || strings.Contains(lower, "添加"):
		return "plus"
	case strings.Contains(lower, "close") || strings.Contains(lower, "关闭"):
		return "x"
	case strings.Contains(lower, "reload") || strings.Contains(lower, "refresh") || strings.Contains(lower, "刷新"):
		return "refresh-cw"
	case strings.Contains(lower, "build") || strings.Contains(lower, "run") || strings.Contains(lower, "运行") || strings.Contains(lower, "播放"):
		return "play"
	case strings.Contains(lower, "sidebar") || strings.Contains(lower, "侧边栏") || strings.Contains(lower, "panel"):
		return "panel-left"
	case strings.Contains(lower, "export") || strings.Contains(lower, "share") || strings.Contains(lower, "导出") || strings.Contains(lower, "分享"):
		return "share"
	case key == "f":
		return "search"
	default:
		return "command"
	}
}
