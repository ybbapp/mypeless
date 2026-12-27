package touchbar

import (
	"context"
	"encoding/json"
	"os"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ybbapp/mypeless/internal/domain"
)

func TestBuiltinCatalogValidityAndDefensiveCopy(t *testing.T) {
	profiles := BuiltinProfiles()
	if len(profiles) != 7 {
		t.Fatalf("len(BuiltinProfiles()) = %d, want 7", len(profiles))
	}

	wantIDs := []string{
		ProfileBrowser,
		ProfileIDE,
		ProfileTerminal,
		ProfileFinder,
		ProfileChat,
		ProfileMedia,
		ProfileGeneral,
	}
	gotIDs := make([]string, len(profiles))
	for i, p := range profiles {
		gotIDs[i] = p.ID
		if strings.TrimSpace(p.Name) == "" {
			t.Fatalf("profile %q has empty Name", p.ID)
		}
		if len(p.Items) == 0 {
			t.Fatalf("profile %q has no items", p.ID)
		}
		seenID := map[string]bool{}
		seenSig := map[string]bool{}
		for _, item := range p.Items {
			if !domain.ValidTouchBarItem(item) {
				t.Fatalf("profile %q item %+v failed ValidTouchBarItem", p.ID, item)
			}
			if item.Group != domain.TouchBarGroupApp {
				t.Fatalf("profile %q item %q group = %q, want %q", p.ID, item.ID, item.Group, domain.TouchBarGroupApp)
			}
			if seenID[item.ID] {
				t.Fatalf("profile %q duplicate item ID %q", p.ID, item.ID)
			}
			seenID[item.ID] = true
			sig := touchBarItemSignature(item)
			if seenSig[sig] {
				t.Fatalf("profile %q duplicate item signature %q", p.ID, sig)
			}
			seenSig[sig] = true
		}
	}
	if !slices.Equal(gotIDs, wantIDs) {
		t.Fatalf("builtin profile IDs = %v, want %v", gotIDs, wantIDs)
	}

	// Mutating returned profiles must not corrupt subsequent calls.
	profiles[0].Name = "MUTATED"
	profiles[0].Items[0].Label = "MUTATED"
	if len(profiles[0].Items[0].Modifiers) > 0 {
		profiles[0].Items[0].Modifiers[0] = domain.RemoteShift
	}
	fresh := BuiltinProfiles()
	if fresh[0].Name == "MUTATED" || fresh[0].Items[0].Label == "MUTATED" {
		t.Fatalf("BuiltinProfiles() leaked mutable slice state")
	}

	mypeless := DefaultMypelessItems()
	if len(mypeless) != 6 {
		t.Fatalf("len(DefaultMypelessItems()) = %d, want 6", len(mypeless))
	}
	wantActions := []string{
		domain.TouchBarActionVoice,
		domain.TouchBarAIPolishSelection,
		domain.TouchBarAITranslateSelection,
		domain.TouchBarActionClipboardSync,
		domain.TouchBarActionScreen,
		domain.TouchBarActionFileDrop,
	}
	for i, item := range mypeless {
		if !domain.ValidTouchBarItem(item) {
			t.Fatalf("mypeless[%d] %+v invalid", i, item)
		}
		if item.Group != domain.TouchBarGroupMypeless {
			t.Fatalf("mypeless[%d] group = %q, want %q", i, item.Group, domain.TouchBarGroupMypeless)
		}
		if item.Action != wantActions[i] {
			t.Fatalf("mypeless[%d] action = %q, want %q", i, item.Action, wantActions[i])
		}
	}
	if !mypeless[0].Accent {
		t.Fatalf("voice item must have Accent=true")
	}
	mypeless[0].Label = "MUTATED"
	if DefaultMypelessItems()[0].Label == "MUTATED" {
		t.Fatalf("DefaultMypelessItems() leaked mutable state")
	}
}

func TestResolveAllSevenScenesAndCrossPlatformMatching(t *testing.T) {
	r := NewResolver(WithMenuBarProber(nil))
	ctx := context.Background()

	cases := []struct {
		name        string
		appName     string
		bundleID    string
		wantProfile string
	}{
		// 1. Browser
		{name: "macOS Safari bundleID", appName: "Safari", bundleID: "com.apple.Safari", wantProfile: ProfileBrowser},
		{name: "macOS Chrome Canary prefix", appName: "Google Chrome Canary", bundleID: "com.google.Chrome.canary", wantProfile: ProfileBrowser},
		{name: "Arc bundleID", appName: "Arc", bundleID: "company.thebrowser.Browser", wantProfile: ProfileBrowser},
		{name: "Zen Browser", appName: "Zen Browser", bundleID: "app.zen-browser.zen", wantProfile: ProfileBrowser},
		{name: "Firefox uppercase", appName: "FIREFOX", bundleID: "", wantProfile: ProfileBrowser},
		{name: "Windows Edge exe", appName: `C:\Program Files (x86)\Microsoft\Edge\Application\msedge.exe`, bundleID: "", wantProfile: ProfileBrowser},
		{name: "Brave Windows exe", appName: "brave.exe", bundleID: "", wantProfile: ProfileBrowser},
		{name: "Dia browser", appName: "Dia", bundleID: "company.thebrowser.dia", wantProfile: ProfileBrowser},
		{name: "Orion browser", appName: "Orion", bundleID: "com.kagi.kagimacOS", wantProfile: ProfileBrowser},

		// 2. IDE
		{name: "VS Code macOS", appName: "Code", bundleID: "com.microsoft.VSCode", wantProfile: ProfileIDE},
		{name: "VS Code Windows exe", appName: `C:\Users\dev\AppData\Local\Programs\Microsoft VS Code\Code.exe`, bundleID: "", wantProfile: ProfileIDE},
		{name: "Cursor", appName: "Cursor", bundleID: "com.todesktop.230313mzl4w4u92", wantProfile: ProfileIDE},
		{name: "Xcode", appName: "Xcode", bundleID: "com.apple.dt.Xcode", wantProfile: ProfileIDE},
		{name: "Zed Preview", appName: "Zed Preview", bundleID: "dev.zed.Zed-Preview", wantProfile: ProfileIDE},
		{name: "Windsurf", appName: "Windsurf", bundleID: "com.exafunction.windsurf", wantProfile: ProfileIDE},
		{name: "JetBrains GoLand prefix", appName: "GoLand", bundleID: "com.jetbrains.goland", wantProfile: ProfileIDE},
		{name: "Windows PyCharm exe", appName: "pycharm64.exe", bundleID: "", wantProfile: ProfileIDE},
		{name: "IntelliJ IDEA Ultimate", appName: "IntelliJ IDEA Ultimate", bundleID: "", wantProfile: ProfileIDE},
		{name: "WebStorm", appName: "WebStorm", bundleID: "com.jetbrains.WebStorm", wantProfile: ProfileIDE},

		// 3. Terminal
		{name: "Herdr bundleID", appName: "Herdr", bundleID: "dev.herdr.app", wantProfile: ProfileTerminal},
		{name: "macOS Terminal", appName: "Terminal", bundleID: "com.apple.Terminal", wantProfile: ProfileTerminal},
		{name: "iTerm2", appName: "iTerm2", bundleID: "com.googlecode.iterm2", wantProfile: ProfileTerminal},
		{name: "Ghostty", appName: "Ghostty", bundleID: "com.mitchellh.ghostty", wantProfile: ProfileTerminal},
		{name: "Warp", appName: "Warp", bundleID: "dev.warp.Warp-Stable", wantProfile: ProfileTerminal},
		{name: "WezTerm", appName: "wezterm-gui.exe", bundleID: "", wantProfile: ProfileTerminal},
		{name: "Alacritty", appName: "Alacritty", bundleID: "org.alacritty", wantProfile: ProfileTerminal},
		{name: "Kitty", appName: "kitty", bundleID: "net.kovidgoyal.kitty", wantProfile: ProfileTerminal},
		{name: "Windows Terminal", appName: "WindowsTerminal.exe", bundleID: "", wantProfile: ProfileTerminal},

		// 4. Finder
		{name: "macOS Finder", appName: "Finder", bundleID: "com.apple.finder", wantProfile: ProfileFinder},
		{name: "macOS Finder localized", appName: "访达", bundleID: "", wantProfile: ProfileFinder},
		{name: "Windows Explorer", appName: `C:\Windows\explorer.exe`, bundleID: "", wantProfile: ProfileFinder},

		// 5. Chat
		{name: "WeChat macOS", appName: "WeChat", bundleID: "com.tencent.xinWeChat", wantProfile: ProfileChat},
		{name: "WeChat Chinese", appName: "微信", bundleID: "", wantProfile: ProfileChat},
		{name: "Feishu Chinese", appName: "飞书", bundleID: "", wantProfile: ProfileChat},
		{name: "Lark bundleID", appName: "Lark", bundleID: "com.electron.lark", wantProfile: ProfileChat},
		{name: "Slack", appName: "Slack", bundleID: "com.tinyspeck.slackmacgap", wantProfile: ProfileChat},
		{name: "Discord Windows", appName: "Discord.exe", bundleID: "", wantProfile: ProfileChat},
		{name: "Messages", appName: "Messages", bundleID: "com.apple.MobileSMS", wantProfile: ProfileChat},
		{name: "Telegram", appName: "Telegram", bundleID: "ru.keepcoder.Telegram", wantProfile: ProfileChat},
		{name: "WhatsApp", appName: "WhatsApp", bundleID: "net.whatsapp.WhatsApp", wantProfile: ProfileChat},

		// 6. Media
		{name: "Apple Music", appName: "Music", bundleID: "com.apple.Music", wantProfile: ProfileMedia},
		{name: "Spotify", appName: "Spotify.exe", bundleID: "", wantProfile: ProfileMedia},
		{name: "IINA", appName: "IINA", bundleID: "com.colliderli.iina", wantProfile: ProfileMedia},
		{name: "VLC", appName: "VLC media player", bundleID: "org.videolan.vlc", wantProfile: ProfileMedia},
		{name: "QuickTime", appName: "QuickTime Player", bundleID: "com.apple.QuickTimePlayerX", wantProfile: ProfileMedia},
		{name: "Podcasts", appName: "Podcasts", bundleID: "com.apple.podcasts", wantProfile: ProfileMedia},

		// 7. General fallback (also checks no false match for "obsidian" vs "dia")
		{name: "Unknown app Obsidian", appName: "Obsidian", bundleID: "md.obsidian", wantProfile: ProfileGeneral},
		{name: "Unknown empty app", appName: "", bundleID: "", wantProfile: ProfileGeneral},
		{name: "Unknown diagram app not matched by dia", appName: "DiagramEditor", bundleID: "com.example.diagram", wantProfile: ProfileGeneral},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			state := r.Resolve(ctx, tc.appName, tc.bundleID, 0, domain.TouchBarSettings{})
			if !state.Enabled {
				t.Fatalf("Enabled = false, want true")
			}
			if state.ProfileID != tc.wantProfile {
				t.Fatalf("ProfileID = %q, want %q (app=%q bundle=%q)", state.ProfileID, tc.wantProfile, tc.appName, tc.bundleID)
			}
			if len(state.AppItems) == 0 {
				t.Fatalf("AppItems is empty for profile %q", tc.wantProfile)
			}
			if state.MypelessItems == nil || len(state.MypelessItems) != 0 {
				t.Fatalf("MypelessItems = %#v, want non-nil empty slice", state.MypelessItems)
			}
		})
	}

	// Verify curated scene budgets (<=5 items per scene, zero overlap with Control Strip),
	// non-null empty mypelessItems JSON wire format, and corrected shortcuts.
	safari := r.Resolve(ctx, "Safari", "com.apple.Safari", 0, domain.TouchBarSettings{})
	wantBrowserIDs := []string{
		"browser.back", "browser.forward", "browser.address_bar", "browser.find", "browser.reopen_tab",
	}
	gotBrowserIDs := make([]string, len(safari.AppItems))
	for i, item := range safari.AppItems {
		gotBrowserIDs[i] = item.ID
	}
	if !slices.Equal(gotBrowserIDs, wantBrowserIDs) {
		t.Fatalf("browser AppItems IDs = %v, want %v", gotBrowserIDs, wantBrowserIDs)
	}
	rawSafari, err := json.Marshal(safari)
	if err != nil {
		t.Fatalf("json.Marshal(safari): %v", err)
	}
	if !strings.Contains(string(rawSafari), `"mypelessItems":[]`) {
		t.Fatalf("expected non-null empty mypelessItems JSON array, got: %s", string(rawSafari))
	}

	media := r.Resolve(ctx, "Music", "com.apple.Music", 0, domain.TouchBarSettings{})
	wantMediaIDs := []string{
		"media.fullscreen", "media.seek_back", "media.seek_forward", "media.search",
	}
	gotMediaIDs := make([]string, len(media.AppItems))
	for i, item := range media.AppItems {
		gotMediaIDs[i] = item.ID
	}
	if !slices.Equal(gotMediaIDs, wantMediaIDs) {
		t.Fatalf("media AppItems IDs = %v, want %v", gotMediaIDs, wantMediaIDs)
	}
	// Verify media fullscreen shortcut is fixed to Ctrl+Cmd+F (not Cmd+F).
	if media.AppItems[0].Key != "f" || !slices.Equal(media.AppItems[0].Modifiers, []domain.RemoteModifier{domain.RemoteCmd, domain.RemoteCtrl}) {
		t.Fatalf("media.fullscreen = %+v, want key=f mods=[cmd ctrl]", media.AppItems[0])
	}

	// Verify IDE shortcut specialization: VS Code vs Xcode vs JetBrains.
	vscode := r.Resolve(ctx, "Code", "com.microsoft.VSCode", 0, domain.TouchBarSettings{})
	if vscode.AppItems[0].ID != "ide.find_file" || vscode.AppItems[0].Key != "p" || !slices.Equal(vscode.AppItems[0].Modifiers, []domain.RemoteModifier{domain.RemoteCmd}) {
		t.Fatalf("VS Code find_file = %+v, want Cmd+P", vscode.AppItems[0])
	}
	xcode := r.Resolve(ctx, "Xcode", "com.apple.dt.Xcode", 0, domain.TouchBarSettings{})
	if xcode.ProfileID != ProfileIDE || xcode.ProfileName != "Xcode" || len(xcode.AppItems) != 5 {
		t.Fatalf("Xcode state = %+v", xcode)
	}
	if xcode.AppItems[0].ID != "xcode.open_quickly" || xcode.AppItems[0].Key != "o" || !slices.Equal(xcode.AppItems[0].Modifiers, []domain.RemoteModifier{domain.RemoteCmd, domain.RemoteShift}) {
		t.Fatalf("Xcode open_quickly = %+v, want Cmd+Shift+O", xcode.AppItems[0])
	}
	for _, it := range xcode.AppItems {
		if it.Key == "p" && slices.Equal(it.Modifiers, []domain.RemoteModifier{domain.RemoteCmd}) {
			t.Fatalf("Xcode must never bind Cmd+P (Print): %+v", it)
		}
	}
	jb := r.Resolve(ctx, "GoLand", "com.jetbrains.goland", 0, domain.TouchBarSettings{})
	if jb.ProfileID != ProfileIDE || jb.ProfileName != "JetBrains" || len(jb.AppItems) != 5 {
		t.Fatalf("JetBrains state = %+v", jb)
	}
	if jb.AppItems[0].ID != "jetbrains.find_file" || jb.AppItems[0].Key != "o" || !slices.Equal(jb.AppItems[0].Modifiers, []domain.RemoteModifier{domain.RemoteCmd, domain.RemoteShift}) {
		t.Fatalf("JetBrains find_file = %+v, want Cmd+Shift+O", jb.AppItems[0])
	}
	if jb.AppItems[1].ID != "jetbrains.find_action" || jb.AppItems[1].Key != "a" || !slices.Equal(jb.AppItems[1].Modifiers, []domain.RemoteModifier{domain.RemoteCmd, domain.RemoteShift}) {
		t.Fatalf("JetBrains find_action = %+v, want Cmd+Shift+A", jb.AppItems[1])
	}
}

func TestCuratedSceneBudgetsAndZeroControlStripOverlap(t *testing.T) {
	// Control Strip owns all media/volume/brightness + Mission Control / Screenshot / Lock Screen actions.
	controlStripSigs := map[string]bool{
		"media:play-pause":      true,
		"media:mute":            true,
		"media:vol-down":        true,
		"media:vol-up":          true,
		"media:prev":            true,
		"media:next":            true,
		"media:brightness_down": true,
		"media:brightness_up":   true,
		"key:ctrl+up":           true,
		"key:cmd+shift+4":       true,
		"key:cmd+ctrl+q":        true,
	}

	checkItems := func(scene string, items []domain.TouchBarItem) {
		t.Helper()
		if len(items) < 4 || len(items) > 5 {
			t.Fatalf("scene %q has %d items, want 4..5 curated actions", scene, len(items))
		}
		for _, item := range items {
			if strings.TrimSpace(item.Icon) == "" {
				t.Fatalf("scene %q item %q missing icon", scene, item.ID)
			}
			sig := touchBarItemSignature(item)
			if controlStripSigs[sig] {
				t.Fatalf("scene %q item %q (%s) duplicates System Control Strip", scene, item.ID, sig)
			}
		}
	}

	for _, p := range BuiltinProfiles() {
		checkItems(p.ID, p.Items)
	}
	for variant, items := range IDEVariantItems() {
		checkItems("ide-"+variant, items)
	}
}

func TestDefaultResolverDisablesAutomaticAXMenuBarProbing(t *testing.T) {
	r := NewResolver()
	if r.probeMenuBar != nil {
		t.Fatal("default NewResolver() must disable automatic AXMenuBar blind probing")
	}
	state := r.Resolve(context.Background(), "Safari", "com.apple.Safari", 12345, domain.TouchBarSettings{})
	if len(state.AppItems) != 5 {
		t.Fatalf("default Resolve(Safari, pid=12345) returned %d items, want 5 curated items only: %+v", len(state.AppItems), state.AppItems)
	}
	for _, item := range state.AppItems {
		if strings.HasPrefix(item.ID, "menu.") {
			t.Fatalf("main Touch Bar must not auto-append AXMenuBar item: %+v", item)
		}
	}
}

func TestResolveCustomProfileOverrides(t *testing.T) {
	probeCalled := false
	r := NewResolver(WithMenuBarProber(func(_ context.Context, _ int) []domain.TouchBarItem {
		probeCalled = true
		return []domain.TouchBarItem{
			{ID: "menu.extra", Label: "Extra", Kind: domain.TouchBarKindKey, Key: "k", Modifiers: []domain.RemoteModifier{domain.RemoteCmd}},
		}
	}))

	settings := domain.TouchBarSettings{
		CustomProfiles: []domain.TouchBarProfile{
			{
				ID:        "custom.safari",
				Name:      "My Safari",
				MatchApps: []string{"com.apple.Safari"},
				Items: []domain.TouchBarItem{
					{ID: "my.reload", Label: "Reload Now", Kind: domain.TouchBarKindKey, Key: "R", Modifiers: []domain.RemoteModifier{domain.RemoteShift, domain.RemoteCmd}},
					{ID: "my.voice", Label: "Voice", Kind: domain.TouchBarKindAction, Action: domain.TouchBarActionVoice},
				},
			},
			{
				// Override built-in "terminal" by ID with empty MatchApps
				ID:   ProfileTerminal,
				Name: "Custom Terminal",
				Items: []domain.TouchBarItem{
					{ID: "term.stop", Label: "Stop", Kind: domain.TouchBarKindKey, Key: "c", Modifiers: []domain.RemoteModifier{domain.RemoteCtrl}},
				},
			},
			{
				// Override built-in "general" fallback by ID
				ID:   ProfileGeneral,
				Name: "Minimal General",
				Items: []domain.TouchBarItem{
					{ID: "gen.copy", Label: "Copy", Kind: domain.TouchBarKindKey, Key: "c", Modifiers: []domain.RemoteModifier{domain.RemoteCmd}},
				},
			},
		},
	}

	// 1. Explicit MatchApps overrides built-in browser and skips AXMenuBar probing.
	gotSafari := r.Resolve(context.Background(), "Safari", "com.apple.Safari", 4242, settings)
	if gotSafari.ProfileID != "custom.safari" || gotSafari.ProfileName != "My Safari" {
		t.Fatalf("got profile (%q, %q), want custom.safari", gotSafari.ProfileID, gotSafari.ProfileName)
	}
	if probeCalled {
		t.Fatalf("expected menu bar prober not to be called when custom profile matches")
	}
	if len(gotSafari.AppItems) != 2 {
		t.Fatalf("len(AppItems) = %d, want 2", len(gotSafari.AppItems))
	}
	// Modifiers canonicalized to [cmd, shift], key lowercased to "r".
	if gotSafari.AppItems[0].Key != "r" || !slices.Equal(gotSafari.AppItems[0].Modifiers, []domain.RemoteModifier{domain.RemoteCmd, domain.RemoteShift}) {
		t.Fatalf("got first item %+v, want key=r mods=[cmd shift]", gotSafari.AppItems[0])
	}

	// 2. Built-in ID override for terminal.
	gotTerm := r.Resolve(context.Background(), "Ghostty", "com.mitchellh.ghostty", 0, settings)
	if gotTerm.ProfileID != ProfileTerminal || gotTerm.ProfileName != "Custom Terminal" || len(gotTerm.AppItems) != 1 {
		t.Fatalf("terminal override failed: %+v", gotTerm)
	}

	// 3. Built-in ID override for general fallback.
	gotGen := r.Resolve(context.Background(), "UnknownApp", "com.unknown.app", 0, settings)
	if gotGen.ProfileID != ProfileGeneral || gotGen.ProfileName != "Minimal General" || len(gotGen.AppItems) != 1 {
		t.Fatalf("general override failed: %+v", gotGen)
	}
}

func TestResolveDisabledAndNonNilJSONSlices(t *testing.T) {
	probeCalled := false
	r := NewResolver(WithMenuBarProber(func(_ context.Context, _ int) []domain.TouchBarItem {
		probeCalled = true
		return nil
	}))

	state := r.Resolve(context.Background(), "Safari", "com.apple.Safari", 1234, domain.TouchBarSettings{Disabled: true})
	if state.Enabled {
		t.Fatalf("Disabled state must have Enabled=false")
	}
	if probeCalled {
		t.Fatalf("Disabled state must not call menu bar prober")
	}
	if state.AppItems == nil || state.MypelessItems == nil {
		t.Fatalf("Disabled slices must be non-nil, got AppItems=%#v MypelessItems=%#v", state.AppItems, state.MypelessItems)
	}

	raw, err := json.Marshal(state)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	jsonStr := string(raw)
	if !strings.Contains(jsonStr, `"appItems":[]`) || !strings.Contains(jsonStr, `"mypelessItems":[]`) {
		t.Fatalf("expected non-null empty JSON arrays, got: %s", jsonStr)
	}

	// Custom profile with all invalid items still serializes appItems as [] (not null).
	badCustom := r.Resolve(context.Background(), "BadApp", "com.bad.app", 0, domain.TouchBarSettings{
		CustomProfiles: []domain.TouchBarProfile{
			{
				ID:        "bad",
				Name:      "Bad",
				MatchApps: []string{"com.bad.app"},
				Items: []domain.TouchBarItem{
					{ID: "x", Label: "Bad Key", Kind: domain.TouchBarKindKey, Key: "F13"},
				},
			},
		},
	})
	if badCustom.AppItems == nil || len(badCustom.AppItems) != 0 {
		t.Fatalf("expected non-nil empty AppItems, got %#v", badCustom.AppItems)
	}
	rawBad, err := json.Marshal(badCustom)
	if err != nil {
		t.Fatalf("json.Marshal(badCustom): %v", err)
	}
	if !strings.Contains(string(rawBad), `"appItems":[]`) {
		t.Fatalf("expected appItems:[], got %s", string(rawBad))
	}
}

func TestDeduplicationAndDomainValidation(t *testing.T) {
	r := NewResolver(WithMenuBarProber(nil))
	settings := domain.TouchBarSettings{
		CustomProfiles: []domain.TouchBarProfile{
			{
				ID:        "custom.validation",
				Name:      "Validation",
				MatchApps: []string{"testapp"},
				Items: []domain.TouchBarItem{
					// Valid item 1
					{ID: "a1", Label: "Save", Kind: domain.TouchBarKindKey, Key: "S", Modifiers: []domain.RemoteModifier{domain.RemoteCmd}},
					// Duplicate ID (case-insensitive) -> dropped
					{ID: "A1", Label: "Other", Kind: domain.TouchBarKindKey, Key: "d", Modifiers: []domain.RemoteModifier{domain.RemoteCmd}},
					// Duplicate shortcut signature with reversed modifier order -> dropped
					{ID: "a2", Label: "Save Again", Kind: domain.TouchBarKindKey, Key: "s", Modifiers: []domain.RemoteModifier{domain.RemoteCmd}},
					// Valid item 2 with reversed modifier order
					{ID: "a3", Label: "Command Palette", Kind: domain.TouchBarKindKey, Key: "p", Modifiers: []domain.RemoteModifier{domain.RemoteShift, domain.RemoteCmd}},
					// Duplicate of a3 with different modifier order -> dropped
					{ID: "a4", Label: "Command Palette Dup", Kind: domain.TouchBarKindKey, Key: "p", Modifiers: []domain.RemoteModifier{domain.RemoteCmd, domain.RemoteShift}},
					// Invalid key -> dropped
					{ID: "bad.key", Label: "F1", Kind: domain.TouchBarKindKey, Key: "f1"},
					// Invalid modifier -> dropped
					{ID: "bad.mod", Label: "Meta", Kind: domain.TouchBarKindKey, Key: "k", Modifiers: []domain.RemoteModifier{"meta"}},
					// Duplicate modifier in single item -> dropped
					{ID: "dup.mod", Label: "DupMod", Kind: domain.TouchBarKindKey, Key: "k", Modifiers: []domain.RemoteModifier{domain.RemoteCmd, domain.RemoteCmd}},
					// Key item with unexpected action -> dropped
					{ID: "key.with.action", Label: "Mixed", Kind: domain.TouchBarKindKey, Key: "k", Action: "voice"},
					// Invalid media action -> dropped
					{ID: "bad.media", Label: "Eject", Kind: domain.TouchBarKindMedia, Action: "eject"},
					// Valid media prev/next
					{ID: "ok.media", Label: "Next", Kind: domain.TouchBarKindMedia, Action: domain.TouchBarMediaNext},
					// Duplicate media action -> dropped
					{ID: "dup.media", Label: "Next 2", Kind: domain.TouchBarKindMedia, Action: domain.TouchBarMediaNext},
					// Invalid AI action -> dropped
					{ID: "bad.ai", Label: "Hack", Kind: domain.TouchBarKindAI, Action: "rm_rf"},
					// Valid AI summarize
					{ID: "ok.ai", Label: "Summarize", Kind: domain.TouchBarKindAI, Action: domain.TouchBarAISummarizeSelection},
					// Invalid action -> dropped
					{ID: "bad.act", Label: "Nope", Kind: domain.TouchBarKindAction, Action: "unknown"},
					// Valid action input_mirror
					{ID: "ok.act", Label: "Mirror", Kind: domain.TouchBarKindAction, Action: domain.TouchBarActionInputMirror},
					// Empty label -> dropped
					{ID: "empty.label", Label: "   ", Kind: domain.TouchBarKindKey, Key: "a"},
					// NUL byte in label -> dropped
					{ID: "nul.label", Label: "hi\x00there", Kind: domain.TouchBarKindKey, Key: "b"},
					// Invalid group -> dropped
					{ID: "bad.group", Label: "BadGroup", Kind: domain.TouchBarKindKey, Key: "b", Group: "other"},
				},
			},
		},
	}

	got := r.Resolve(context.Background(), "TestApp", "", 0, settings)
	wantIDs := []string{"a1", "a3", "ok.media", "ok.ai", "ok.act"}
	gotIDs := make([]string, len(got.AppItems))
	for i, item := range got.AppItems {
		gotIDs[i] = item.ID
		if !domain.ValidTouchBarItem(item) {
			t.Fatalf("output item %+v is not valid", item)
		}
	}
	if !slices.Equal(gotIDs, wantIDs) {
		t.Fatalf("sanitized AppItems IDs = %v, want %v", gotIDs, wantIDs)
	}
}

func TestMenuBarSupplementationAndDedupe(t *testing.T) {
	r := NewResolver(WithMenuBarProber(func(_ context.Context, pid int) []domain.TouchBarItem {
		if pid != 999 {
			t.Fatalf("unexpected pid %d", pid)
		}
		return []domain.TouchBarItem{
			// Duplicates general's Cmd+F -> must be deduped away.
			{ID: "menu.cmd_f", Label: "Find", Kind: domain.TouchBarKindKey, Key: "f", Modifiers: []domain.RemoteModifier{domain.RemoteCmd}},
			// Unique high-value discovered actions -> kept.
			{ID: "menu.cmd_b", Label: "Build", Kind: domain.TouchBarKindKey, Key: "b", Modifiers: []domain.RemoteModifier{domain.RemoteCmd}},
			{ID: "menu.cmd_shift_e", Label: "Export", Kind: domain.TouchBarKindKey, Key: "e", Modifiers: []domain.RemoteModifier{domain.RemoteShift, domain.RemoteCmd}},
			// Invalid probed item -> dropped.
			{ID: "menu.bad", Label: "Bad", Kind: domain.TouchBarKindKey, Key: "badkey", Modifiers: []domain.RemoteModifier{domain.RemoteCmd}},
		}
	}))

	state := r.Resolve(context.Background(), "Keynote", "com.apple.iWork.Keynote", 999, domain.TouchBarSettings{})
	if state.ProfileID != ProfileGeneral {
		t.Fatalf("ProfileID = %q, want %q", state.ProfileID, ProfileGeneral)
	}
	// General has 5 curated items + 2 unique valid probed items = 7 (when explicitly opted in via WithMenuBarProber).
	if len(state.AppItems) != 7 {
		t.Fatalf("len(AppItems) = %d, want 7: %+v", len(state.AppItems), state.AppItems)
	}
	if state.AppItems[5].ID != "menu.cmd_b" || state.AppItems[6].ID != "menu.cmd_shift_e" {
		t.Fatalf("expected appended probed items at tail, got %+v", state.AppItems[5:])
	}
}

func TestEqualTouchBarState(t *testing.T) {
	r := NewResolver(WithMenuBarProber(nil))
	a := r.Resolve(context.Background(), "Safari", "com.apple.Safari", 0, domain.TouchBarSettings{})
	b := r.Resolve(context.Background(), "Safari", "com.apple.Safari", 0, domain.TouchBarSettings{})
	if !Equal(a, b) {
		t.Fatalf("identical states should be Equal")
	}

	b.AppItems[0].Label = "Changed"
	if Equal(a, b) {
		t.Fatalf("mutated item label should not be Equal")
	}

	c := r.Resolve(context.Background(), "Safari", "com.apple.Safari", 0, domain.TouchBarSettings{})
	c.AppItems[0].Modifiers = []domain.RemoteModifier{domain.RemoteOpt}
	if Equal(a, c) {
		t.Fatalf("mutated item modifiers should not be Equal")
	}

	d := r.Resolve(context.Background(), "Code", "com.microsoft.VSCode", 0, domain.TouchBarSettings{})
	if Equal(a, d) {
		t.Fatalf("different profiles should not be Equal")
	}
}

func TestProbeMenuBarSafetyGuards(t *testing.T) {
	// Invalid PID, self PID, and canceled context must immediately return non-nil empty slice without blocking.
	start := time.Now()
	for _, pid := range []int{-1, 0, os.Getpid()} {
		got := ProbeMenuBar(context.Background(), pid)
		if got == nil || len(got) != 0 {
			t.Fatalf("ProbeMenuBar(pid=%d) = %#v, want non-nil empty slice", pid, got)
		}
	}
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if got := ProbeMenuBar(canceled, 12345); got == nil || len(got) != 0 {
		t.Fatalf("ProbeMenuBar(canceled) = %#v, want non-nil empty slice", got)
	}
	if elapsed := time.Since(start); elapsed > 100*time.Millisecond {
		t.Fatalf("ProbeMenuBar guard checks took %v, expected immediate return", elapsed)
	}

	if runtime.GOOS == "darwin" {
		// Non-existent high PID should also return quickly within budget (<= 100ms cushion).
		t0 := time.Now()
		got := ProbeMenuBar(context.Background(), 9999999)
		if got == nil {
			t.Fatalf("ProbeMenuBar(non-existent pid) returned nil")
		}
		if d := time.Since(t0); d > 150*time.Millisecond {
			t.Fatalf("ProbeMenuBar(non-existent pid) exceeded safe bound: %v", d)
		}
	}
}

func TestAXMenuBarDecodingAndFiltering(t *testing.T) {
	// AXMenuItemModifiers bitmask decoding (Cmd is enabled unless bit 3 NoCommand is set).
	modCases := []struct {
		mask uint32
		want []domain.RemoteModifier
	}{
		{0, []domain.RemoteModifier{domain.RemoteCmd}},
		{axMenuModShift, []domain.RemoteModifier{domain.RemoteCmd, domain.RemoteShift}},
		{axMenuModOption | axMenuModShift, []domain.RemoteModifier{domain.RemoteCmd, domain.RemoteOpt, domain.RemoteShift}},
		{axMenuModNoCommand, []domain.RemoteModifier{}},
		{axMenuModNoCommand | axMenuModControl, []domain.RemoteModifier{domain.RemoteCtrl}},
		{axMenuModShift | axMenuModOption | axMenuModControl, []domain.RemoteModifier{domain.RemoteCmd, domain.RemoteOpt, domain.RemoteCtrl, domain.RemoteShift}},
	}
	for _, tc := range modCases {
		got := decodeAXMenuModifiers(tc.mask)
		if !slices.Equal(got, tc.want) {
			t.Fatalf("decodeAXMenuModifiers(%#x) = %v, want %v", tc.mask, got, tc.want)
		}
	}

	// AXMenu key decoding (cmdChar takes precedence; fallback to virtual key).
	if k, ok := decodeAXMenuKey("R", 0, false); !ok || k != "r" {
		t.Fatalf("decodeAXMenuKey(R) = (%q, %v), want (r, true)", k, ok)
	}
	if k, ok := decodeAXMenuKey("", 49, true); !ok || k != "space" {
		t.Fatalf("decodeAXMenuKey(vkey 49) = (%q, %v), want (space, true)", k, ok)
	}
	if k, ok := decodeAXMenuKey("", 126, true); !ok || k != "up" {
		t.Fatalf("decodeAXMenuKey(vkey 126) = (%q, %v), want (up, true)", k, ok)
	}
	if _, ok := decodeAXMenuKey("", 999, true); ok {
		t.Fatalf("decodeAXMenuKey(unknown vkey) should fail")
	}

	// Top menu skipping.
	for _, skip := range []string{"Apple", "\uf8ff", "Help", "帮助"} {
		if !shouldSkipTopMenuTitle(skip) {
			t.Fatalf("shouldSkipTopMenuTitle(%q) = false, want true", skip)
		}
	}
	for _, keep := range []string{"File", "Edit", "View", "Product"} {
		if shouldSkipTopMenuTitle(keep) {
			t.Fatalf("shouldSkipTopMenuTitle(%q) = true, want false", keep)
		}
	}

	// Build high-value item & filter disruptive lifecycle shortcuts.
	if _, ok := buildMenuBarItem("Quit App", "q", []domain.RemoteModifier{domain.RemoteCmd}); ok {
		t.Fatalf("Cmd+Q should be skipped")
	}
	if _, ok := buildMenuBarItem("Hide Others", "h", []domain.RemoteModifier{domain.RemoteCmd, domain.RemoteOpt}); ok {
		t.Fatalf("Opt+Cmd+H should be skipped")
	}
	if _, ok := buildMenuBarItem("Unmodified", "x", nil); ok {
		t.Fatalf("unmodified shortcut should be skipped")
	}
	item, ok := buildMenuBarItem("Export PDF…", "e", []domain.RemoteModifier{domain.RemoteShift, domain.RemoteCmd})
	if !ok {
		t.Fatalf("expected Export PDF menu item to build cleanly")
	}
	if item.Label != "Export PDF" || item.Short != "Export" || item.Icon != "share" || item.ID != "menu.cmd_shift_e" {
		t.Fatalf("unexpected built menu item: %+v", item)
	}
	if !domain.ValidTouchBarItem(item) {
		t.Fatalf("built menu item failed domain.ValidTouchBarItem: %+v", item)
	}
}

func TestResolverConcurrentRaceSafety(t *testing.T) {
	r := NewResolver(WithMenuBarProber(func(_ context.Context, pid int) []domain.TouchBarItem {
		return []domain.TouchBarItem{
			{ID: "menu.build", Label: "Build", Kind: domain.TouchBarKindKey, Key: "b", Modifiers: []domain.RemoteModifier{domain.RemoteCmd}},
		}
	}))

	settings := domain.TouchBarSettings{
		CustomProfiles: []domain.TouchBarProfile{
			{
				ID:        "custom.figma",
				Name:      "Figma",
				MatchApps: []string{"com.figma.desktop", "figma"},
				Items: []domain.TouchBarItem{
					{ID: "figma.frame", Label: "Frame", Kind: domain.TouchBarKindKey, Key: "f"},
					{ID: "figma.group", Label: "Group", Kind: domain.TouchBarKindKey, Key: "g", Modifiers: []domain.RemoteModifier{domain.RemoteCmd}},
				},
			},
		},
	}

	inputs := []struct {
		app    string
		bundle string
		pid    int
		off    bool
	}{
		{"Safari", "com.apple.Safari", 101, false},
		{"Code.exe", "", 0, false},
		{"Ghostty", "com.mitchellh.ghostty", 102, false},
		{"Finder", "com.apple.finder", 0, false},
		{"微信", "com.tencent.xinWeChat", 103, false},
		{"Spotify", "com.spotify.client", 0, false},
		{"Figma", "com.figma.desktop", 104, false},
		{"Unknown", "com.unknown.app", 105, false},
		{"Safari", "com.apple.Safari", 106, true},
	}

	var wg sync.WaitGroup
	for g := 0; g < 16; g++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for i := 0; i < 100; i++ {
				in := inputs[(worker+i)%len(inputs)]
				st := settings
				st.Disabled = in.off
				res := r.Resolve(context.Background(), in.app, in.bundle, in.pid, st)
				if res.AppItems == nil || res.MypelessItems == nil {
					t.Errorf("worker %d got nil slices", worker)
					return
				}
				// Mutate returned slices aggressively to detect any shared backing arrays.
				if len(res.AppItems) > 0 {
					res.AppItems[0].Label = "mutated"
					if len(res.AppItems[0].Modifiers) > 0 {
						res.AppItems[0].Modifiers[0] = domain.RemoteOpt
					}
				}
				if len(res.MypelessItems) > 0 {
					res.MypelessItems[0].Label = "mutated"
				}
				// Compare against a fresh resolve to verify immutability.
				fresh := r.Resolve(context.Background(), in.app, in.bundle, in.pid, st)
				if !in.off && len(fresh.AppItems) > 0 && fresh.AppItems[0].Label == "mutated" {
					t.Errorf("worker %d detected shared slice mutation!", worker)
					return
				}
			}
		}(g)
	}
	wg.Wait()
}
