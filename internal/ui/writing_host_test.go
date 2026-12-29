package ui

import (
	"testing"

	mygoui "github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/i18n"
)

func TestAppStyleHostRulesCreateAndDisplay(t *testing.T) {
	ctrl := newFakeController(true)
	tt := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, newTestOptions(ctrl, PagePolish, nil)), 1060, 1400)
	syncClick(t, tt, "Words & Rules")
	syncClick(t, tt, "Writing Rules")
	waitFor(t, tt, "existing app rule", func() bool { return tt.HasText("Slack") })

	// 1. Live validation & preview + draft reset on Cancel.
	syncClick(t, tt, "Add app style")
	syncClick(t, tt, "Website")
	tt.Type("bad host!!")
	tt.Frame()
	if !tt.HasText("Enter a valid domain, e.g. github.com or *.feishu.cn") {
		t.Fatalf("expected invalid host error hint, got %v", tt.Texts())
	}
	// Cancel and reopen -> draft must be reset cleanly (no stale invalid text).
	syncClick(t, tt, "Cancel")
	syncClick(t, tt, "Add app style")
	if tt.HasText("Enter a valid domain, e.g. github.com or *.feishu.cn") {
		t.Fatal("reopening dialog must reset previous unsaved draft")
	}

	// 2. Paste full URL -> shows normalized preview and saves normalized pure-Host rule with "All browsers" badge.
	syncClick(t, tt, "Website")
	tt.Type("https://github.com/org/repo")
	tt.Frame()
	if !tt.HasText("Will match github.com") {
		t.Fatalf("expected normalized host preview 'Will match github.com', got %v", tt.Texts())
	}
	syncClick(t, tt, "Writing instructions")
	tt.Type("Direct PR comments")
	syncClick(t, tt, "Save")
	waitFor(t, tt, "pure host rule saved", func() bool {
		if _, editing := tt.Find("Writing instructions"); editing {
			return false
		}
		rules, _ := ctrl.ListAppStyleRules(t.Context())
		return len(rules) == 2 && rules[1].AppName == "" && rules[1].Host == "github.com" && rules[1].Instructions == "Direct PR comments" && tt.HasText("github.com") && tt.HasText("All browsers")
	})

	// 3. Create an App + wildcard Host rule.
	syncClick(t, tt, "Add app style")
	syncClick(t, tt, "App name")
	tt.Type("Google Chrome")
	syncClick(t, tt, "Website")
	tt.Type("*.feishu.cn")
	syncClick(t, tt, "Writing instructions")
	tt.Type("Use bullet points")
	syncClick(t, tt, "Save")
	waitFor(t, tt, "app+host rule saved", func() bool {
		if _, editing := tt.Find("Writing instructions"); editing {
			return false
		}
		rules, _ := ctrl.ListAppStyleRules(t.Context())
		return len(rules) == 3 && rules[2].AppName == "Google Chrome" && rules[2].Host == "*.feishu.cn" && tt.HasText("*.feishu.cn") && tt.HasText("Google Chrome")
	})

	// 4. Delete all rules in match-priority order (exact Host > app+wildcard Host > app only) via Edit -> Delete -> Confirm and verify empty state is rendered.
	for i, target := range []string{"github.com", "*.feishu.cn", "Slack"} {
		syncClick(t, tt, "Edit")
		syncClick(t, tt, "Delete")
		if !tt.HasText("Delete this app style?") {
			t.Fatalf("expected delete confirmation prompt, got %v", tt.Texts())
		}
		syncClick(t, tt, "Confirm")
		wantLen := 2 - i
		waitFor(t, tt, "rule deleted", func() bool {
			if _, editing := tt.Find("Writing instructions"); editing {
				return false
			}
			if tt.HasText(target) {
				return false
			}
			rules, _ := ctrl.ListAppStyleRules(t.Context())
			return len(rules) == wantLen
		})
	}
	if !tt.HasText("No app styles yet.") {
		t.Fatalf("expected empty state after deleting all rules, got %v", tt.Texts())
	}

	assertNoReactiveBugs(t, tt)
}
