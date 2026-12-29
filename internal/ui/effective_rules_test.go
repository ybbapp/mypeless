package ui

import (
	"strings"
	"testing"
	"time"

	mygoui "github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/agentcli"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/i18n"
	"github.com/ybbapp/mypeless/internal/profile"
)

func TestPageScenesMergedEffectiveRulesAndExpand(t *testing.T) {
	ctrl := newFakeController(true)
	longPrompt := "第一行：保持自然口语，不要添加生硬的书面语。\n第二行：完整规则原文：保留专有名词与数字格式，避免过度改写。"
	prof := &fakeProfileService{
		dir: "/Users/tester/.mypeless",
		summary: profile.Summary{
			Dir:          "/Users/tester/.mypeless",
			PolishActive: true,
			GlobalPrompt: "保留原意，修正口误与标点。",
			SceneFiles:   []string{"wechat.md", "github.md", "email.md", "old.md"},
			SceneRules: []profile.SceneRuleSummary{
				{
					File:          "wechat.md",
					Path:          "scenes/wechat.md",
					Scene:         "social_reply",
					Apps:          []string{"微信", "com.tencent.xinWeChat"},
					Priority:      20,
					InheritGlobal: false,
					Enabled:       true,
					Prompt:        longPrompt,
				},
				{
					File:          "github.md",
					Path:          "scenes/github.md",
					Scene:         "code_comment",
					Titles:        []string{"GitHub"},
					Priority:      10,
					InheritGlobal: true,
					Enabled:       true,
					Prompt:        "直奔重点。",
				},
				{
					File:          "email.md",
					Path:          "scenes/email.md",
					Scene:         "",
					Priority:      10,
					InheritGlobal: true,
					Enabled:       true,
					Prompt:        "段落清楚，礼貌简洁。",
				},
				{
					File:          "old.md",
					Path:          "scenes/old.md",
					Scene:         "email",
					Apps:          []string{"OldMail"},
					Priority:      10,
					InheritGlobal: true,
					Enabled:       false,
					Prompt:        "已停用的旧规则内容。",
				},
			},
		},
	}
	agentSvc := &fakeAgentCLIService{
		history: []agentcli.MaintenanceRecord{
			{
				ID:           "m1",
				Status:       "succeeded",
				FinishedAt:   time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC),
				ChangedFiles: []string{"scenes/wechat.md"},
			},
		},
	}

	opts := newTestOptions(ctrl, PageScenes, nil)
	opts.Profile = prof
	opts.AgentCLI = agentSvc
	tt := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 1100, 1800)
	syncClick(t, tt, "Writing Rules")

	waitFor(t, tt, "merged rules rendered", func() bool {
		return tt.HasText("Active writing rules") &&
			tt.HasText("All apps") &&
			tt.HasText("微信") &&
			tt.HasText("Title contains \"GitHub\"") &&
			tt.HasText("Slack") &&
			tt.HasText("Email") &&
			tt.HasText("AI updated") &&
			tt.HasText("Replaces global rule") &&
			tt.HasText("Disabled (1)")
	})

	// Bare BundleID and engineering jargon must not appear in main UI.
	for _, forbidden := range []string{"com.tencent.xinWeChat", "frontmatter", "BundleID", "priority: 20", "inherit_global"} {
		if tt.HasText(forbidden) {
			t.Fatalf("unexpected engineering term %q in UI: %v", forbidden, tt.Texts())
		}
	}

	// Disabled rule is collapsed by default and visible after expanding Disabled section.
	if tt.HasText("OldMail") {
		t.Fatalf("disabled rule should be collapsed by default: %v", tt.Texts())
	}
	syncClick(t, tt, "Disabled (1)")
	waitFor(t, tt, "disabled rule expanded", func() bool { return tt.HasText("OldMail") })

	// Click rule row to expand full Prompt text, click again to collapse.
	if tt.HasText(longPrompt) {
		t.Fatalf("full multiline prompt should be collapsed initially: %v", tt.Texts())
	}
	syncClick(t, tt, "微信")
	waitFor(t, tt, "full prompt expanded", func() bool {
		return tt.HasText(longPrompt) && tt.HasText("Writing instructions")
	})
	syncClick(t, tt, "微信")
	waitFor(t, tt, "full prompt collapsed", func() bool {
		return !tt.HasText(longPrompt)
	})

	assertNoReactiveBugs(t, tt)
}

func TestPageScenesAskAIToAdjustAndReload(t *testing.T) {
	ctrl := newFakeController(true)
	ctrl.snap.Settings.Language = domain.LanguageChinese
	ctrl.snap.Settings.Sync.Enabled = false
	prof := &fakeProfileService{
		dir: "/Users/tester/.mypeless",
		summary: profile.Summary{
			Dir:          "/Users/tester/.mypeless",
			PolishActive: false,
			SceneFiles:   []string{"wechat.md"},
			SceneRules: []profile.SceneRuleSummary{
				{
					File:          "wechat.md",
					Path:          "scenes/wechat.md",
					Scene:         "social_reply",
					Apps:          []string{"微信"},
					Priority:      20,
					InheritGlobal: true,
					Enabled:       true,
					Prompt:        "保持礼貌回复。",
				},
			},
		},
	}
	agentSvc := &fakeAgentCLIService{}
	opts := newTestOptions(ctrl, PageScenes, nil)
	opts.Profile = prof
	opts.AgentCLI = agentSvc
	tt := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 1100, 1400)
	syncClick(t, tt, "写作规则")

	waitFor(t, tt, "wechat rule ready", func() bool {
		return tt.HasText("微信") && tt.HasText("让 AI 调整")
	})
	if tt.HasText("AI 刚调整") {
		t.Fatal("AI 刚调整 badge should not appear before any maintenance change")
	}

	syncClick(t, tt, "让 AI 调整")
	waitFor(t, tt, "inline adjust input shown", func() bool {
		_, ok := tt.Find("修改意见")
		return ok
	})
	syncClick(t, tt, "修改意见")
	tt.Type("更口语一点，不要加句号")
	syncClick(t, tt, "提交调整")

	waitFor(t, tt, "runner invoked with rule path and feedback", func() bool {
		agentSvc.mu.Lock()
		defer agentSvc.mu.Unlock()
		if len(agentSvc.runInAppCalls) != 1 {
			return false
		}
		req := agentSvc.runInAppCalls[0].req
		return req.Source == agentcli.SourceMaintenance &&
			strings.Contains(req.Prompt, "scenes/wechat.md") &&
			strings.Contains(req.Prompt, "保持礼貌回复。") &&
			strings.Contains(req.Prompt, "更口语一点，不要加句号")
	})

	// Completing the run reloads Profile and highlights the updated rule.
	finishedAt := time.Date(2026, 12, 29, 10, 5, 0, 0, time.UTC)
	agentSvc.completeRun(
		agentcli.RunState{
			Status:       "succeeded",
			Source:       agentcli.SourceMaintenance,
			FinishedAt:   finishedAt,
			ChangedFiles: []string{"scenes/wechat.md"},
		},
		agentcli.MaintenanceRecord{
			ID:           "m-adjust",
			Status:       "succeeded",
			FinishedAt:   finishedAt,
			ChangedFiles: []string{"scenes/wechat.md"},
		},
	)
	waitFor(t, tt, "profile reloaded and badge highlighted", func() bool {
		prof.mu.Lock()
		reloads := prof.reloadCalls
		prof.mu.Unlock()
		return reloads >= 1 && tt.HasText("AI 刚调整")
	})

	assertNoReactiveBugs(t, tt)
}

func TestPageAgentUpdatedCopyAndViewRulesLink(t *testing.T) {
	ctrl := newFakeController(true)
	ctrl.snap.Settings.Language = domain.LanguageChinese
	prof := &fakeProfileService{
		dir: "/Users/tester/.mypeless",
		summary: profile.Summary{
			Dir:          "/Users/tester/.mypeless",
			PolishActive: true,
			GlobalPrompt: "保留原意。",
		},
	}
	agentSvc := &fakeAgentCLIService{
		history: []agentcli.MaintenanceRecord{
			{
				ID:           "m-hist",
				Status:       "succeeded",
				FinishedAt:   time.Date(2026, 12, 29, 9, 0, 0, 0, time.UTC),
				ChangedFiles: []string{"polish.md"},
			},
		},
	}
	opts := newTestOptions(ctrl, PageAgent, nil)
	opts.Profile = prof
	opts.AgentCLI = agentSvc
	tt := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 1100, 1400)

	waitFor(t, tt, "updated copy and view rules entry", func() bool {
		return tt.HasText("立即整理词库与规则") && tt.HasText("查看生效规则")
	})

	syncClick(t, tt, "查看生效规则")
	waitFor(t, tt, "navigated to PageScenes rules overview", func() bool {
		return tt.HasText("当前生效的写作规则") && tt.HasText("所有应用通用") && tt.HasText("AI 刚调整")
	})

	assertNoReactiveBugs(t, tt)
}
