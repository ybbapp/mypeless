package ui

import (
	"testing"

	mygoui "github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/i18n"
)

func TestAppStyleHostRulesCreateAndDisplay(t *testing.T) {
	ctrl := newFakeController(true)
	tt := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, newTestOptions(ctrl, PagePolish, nil)), 1060, 1400)
	syncClick(t, tt, "Vocabulary & Scenes")
	waitFor(t, tt, "existing app rule", func() bool { return tt.HasText("Slack") })

	// 1. Create a pure-Host rule (no App name).
	syncClick(t, tt, "Add app style")
	syncClick(t, tt, "Website host")
	tt.Type("github.com")
	syncClick(t, tt, "Writing instructions")
	tt.Type("Direct PR comments")
	syncClick(t, tt, "Save")
	waitFor(t, tt, "pure host rule saved", func() bool {
		if _, editing := tt.Find("Writing instructions"); editing {
			return false
		}
		rules, _ := ctrl.ListAppStyleRules(t.Context())
		return len(rules) == 2 && rules[1].AppName == "" && rules[1].Host == "github.com" && rules[1].Instructions == "Direct PR comments" && tt.HasText("github.com")
	})

	// 2. Create an App + wildcard Host rule.
	syncClick(t, tt, "Add app style")
	syncClick(t, tt, "App name")
	tt.Type("Google Chrome")
	syncClick(t, tt, "Website host")
	tt.Type("*.feishu.cn")
	syncClick(t, tt, "Writing instructions")
	tt.Type("Use bullet points")
	syncClick(t, tt, "Save")
	waitFor(t, tt, "app+host rule saved", func() bool {
		if _, editing := tt.Find("Writing instructions"); editing {
			return false
		}
		rules, _ := ctrl.ListAppStyleRules(t.Context())
		return len(rules) == 3 && rules[2].AppName == "Google Chrome" && rules[2].Host == "*.feishu.cn" && tt.HasText("Google Chrome · *.feishu.cn")
	})

	assertNoReactiveBugs(t, tt)
}
