package scenes

import (
	"strings"
	"testing"

	"github.com/ybbapp/mypeless/internal/domain"
)

func TestNormalizeHost(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"", ""},
		{"   ", ""},
		{"github.com", "github.com"},
		{"GitHub.COM.", "github.com"},
		{"https://github.com/org/repo?tab=1#top", "github.com"},
		{"HTTP://Docs.Feishu.CN:8443/wiki/abc.", "docs.feishu.cn"},
		{"github.com/org/repo", "github.com"},
		{"github.com:443", "github.com"},
		{"*.feishu.cn", "*.feishu.cn"},
		{"*.Feishu.CN.", "*.feishu.cn"},
		{"https://*.feishu.cn/docs", "*.feishu.cn"},
		{"http://localhost:3000/app", "localhost"},
		{"*", ""},
		{"*.", ""},
		{"*..", ""},
		{"foo.*.bar", ""},
		{"file:///Users/me/doc.html", ""},
		{"chrome://settings", ""},
		{"ftp://example.com", ""},
		{"about:blank", ""},
		{"javascript:alert(1)", ""},
		{"not a host", ""},
	}
	for _, tc := range cases {
		if got := NormalizeHost(tc.in); got != tc.want {
			t.Errorf("NormalizeHost(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestResolveHostPriorityTiers(t *testing.T) {
	allScenes := Builtins()

	// All 6 tiers plus longer wildcard suffix tiebreak.
	rules := []domain.AppStyleRule{
		{ID: 1, AppName: "Google Chrome", SceneID: "polish", Instructions: "tier1-appname", Enabled: true},
		{ID: 2, BundleID: "com.google.Chrome", SceneID: "email", Instructions: "tier2-bundleid", Enabled: true},
		{ID: 3, Host: "*.cn", SceneID: "meeting_notes", Instructions: "tier3-short-wildcard", Enabled: true},
		{ID: 4, Host: "*.feishu.cn", SceneID: "social_reply", Instructions: "tier3-long-wildcard", Enabled: true},
		{ID: 5, BundleID: "com.google.Chrome", Host: "*.feishu.cn", SceneID: "meeting_notes", Instructions: "tier4-bundle-wildcard", Enabled: true},
		{ID: 6, Host: "github.com", SceneID: "code_comment", Instructions: "tier5-exact-host", Enabled: true},
		{ID: 7, AppName: "Google Chrome", Host: "docs.feishu.cn", SceneID: "email", Instructions: "tier6-appname-exact-host", Enabled: true},
		{ID: 8, BundleID: "com.google.Chrome", Host: "github.com", SceneID: "meeting_notes", Instructions: "tier6-bundle-exact-host", Enabled: true},
		{ID: 9, BundleID: "com.apple.Safari", Host: "github.com", SceneID: "social_reply", Instructions: "disabled", Enabled: false},
	}

	tests := []struct {
		name      string
		app       domain.ActiveAppContext
		wantScene string
		wantExtra string
	}{
		{
			name:      "tier 1 bundle+exact host overrides exact host",
			app:       domain.ActiveAppContext{BundleID: "com.google.Chrome", AppName: "Google Chrome", Host: "GitHub.COM."},
			wantScene: "meeting_notes",
			wantExtra: "tier6-bundle-exact-host",
		},
		{
			name:      "tier 1 appname+exact host overrides bundle+wildcard",
			app:       domain.ActiveAppContext{BundleID: "com.google.Chrome", AppName: "Google Chrome", Host: "docs.feishu.cn"},
			wantScene: "email",
			wantExtra: "tier6-appname-exact-host",
		},
		{
			name:      "tier 2 exact host shared across Safari (disabled override ignored)",
			app:       domain.ActiveAppContext{BundleID: "com.apple.Safari", AppName: "Safari", Host: "https://github.com/org/repo"},
			wantScene: "code_comment",
			wantExtra: "tier5-exact-host",
		},
		{
			name:      "tier 3 bundle+wildcard host overrides wildcard host only",
			app:       domain.ActiveAppContext{BundleID: "com.google.Chrome", AppName: "Google Chrome", Host: "wiki.feishu.cn"},
			wantScene: "meeting_notes",
			wantExtra: "tier4-bundle-wildcard",
		},
		{
			name:      "tier 4 longer wildcard suffix wins across browsers",
			app:       domain.ActiveAppContext{BundleID: "com.apple.Safari", AppName: "Safari", Host: "docs.feishu.cn"},
			wantScene: "social_reply",
			wantExtra: "tier3-long-wildcard",
		},
		{
			name:      "tier 4 shorter wildcard still matches other subdomains",
			app:       domain.ActiveAppContext{BundleID: "com.apple.Safari", AppName: "Safari", Host: "news.sina.com.cn"},
			wantScene: "meeting_notes",
			wantExtra: "tier3-short-wildcard",
		},
		{
			name:      "tier 5 bundleid legacy rule matches when host empty",
			app:       domain.ActiveAppContext{BundleID: "com.google.Chrome", AppName: "Google Chrome", Host: ""},
			wantScene: "email",
			wantExtra: "tier2-bundleid",
		},
		{
			name:      "tier 6 appname legacy rule matches when bundleid missing",
			app:       domain.ActiveAppContext{AppName: "google chrome", Host: ""},
			wantScene: "polish",
			wantExtra: "tier1-appname",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			scene, extra := Resolve(tc.app, string(domain.ScenePolish), allScenes, rules, false)
			if scene.ID != tc.wantScene || extra != tc.wantExtra {
				t.Fatalf("got scene=%q extra=%q, want scene=%q extra=%q", scene.ID, extra, tc.wantScene, tc.wantExtra)
			}
		})
	}
}

func TestBuildPolishPromptIncludesHostInAppContext(t *testing.T) {
	sys, usr := BuildPolishPrompt(domain.PolishRequest{
		StructuredPrompt: true,
		Scene:            DefaultScene(),
		App: domain.ActiveAppContext{
			AppName:  "Google Chrome",
			BundleID: "com.google.Chrome",
			Host:     "https://GitHub.com/org/repo",
		},
		Text: "fix the typo",
	})
	if strings.Contains(sys, "github.com") {
		t.Fatalf("dynamic host leaked into system prompt:\n%s", sys)
	}
	if !strings.Contains(usr, "Host: github.com") {
		t.Fatalf("expected normalized Host in <app_context>:\n%s", usr)
	}
}
