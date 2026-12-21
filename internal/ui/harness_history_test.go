package ui

import (
	"bytes"
	"context"
	"encoding/json"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/style"
	mygoui "github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/i18n"
)

type fakeHarnessController struct {
	*fakeController
	hmu       sync.Mutex
	sessions  []domain.HarnessSession
	turnsByID map[string][]domain.HarnessTurn
	listCalls int
	turnCalls map[string]int
	listErr   error
}

var _ domain.HarnessHistoryReader = (*fakeHarnessController)(nil)

func newFakeHarnessController(sessions []domain.HarnessSession, turns map[string][]domain.HarnessTurn) *fakeHarnessController {
	base := newFakeController(true)
	base.snap.Settings.Language = domain.LanguageChinese
	base.snap.Settings.Theme = domain.ThemeLight
	return &fakeHarnessController{
		fakeController: base,
		sessions:       sessions,
		turnsByID:      turns,
		turnCalls:      make(map[string]int),
	}
}

func (f *fakeHarnessController) ListHarnessSessions(_ context.Context, limit, offset int) ([]domain.HarnessSession, error) {
	f.hmu.Lock()
	defer f.hmu.Unlock()
	f.listCalls++
	if f.listErr != nil {
		return nil, f.listErr
	}
	if offset >= len(f.sessions) {
		return nil, nil
	}
	end := len(f.sessions)
	if limit > 0 && offset+limit < end {
		end = offset + limit
	}
	out := make([]domain.HarnessSession, end-offset)
	copy(out, f.sessions[offset:end])
	return out, nil
}

func (f *fakeHarnessController) GetHarnessSessionTurns(_ context.Context, sessionID string) ([]domain.HarnessTurn, error) {
	f.hmu.Lock()
	defer f.hmu.Unlock()
	f.turnCalls[sessionID]++
	src := f.turnsByID[sessionID]
	out := make([]domain.HarnessTurn, len(src))
	copy(out, src)
	return out, nil
}

// newHarnessShellView mounts renderHarnessHistoryPage inside a realistic
// main-window frame (232px sidebar + top header + 3-tab History bar) so the
// responsive contentW = windowWidth - sidebarWidth matches production geometry.
func newHarnessShellView(
	ctrl domain.Controller,
	tr *i18n.Translator,
	opts MainViewOptions,
	initialTab int,
	stateOut **appState,
) func() {
	if tr == nil {
		tr = &i18n.Translator{}
	}
	return func() {
		uiCtx := mygoui.Current()
		optsCopy := opts
		optsCopy.InitialPage = PageHistory
		s := newAppState(ctrl, tr, optsCopy, uiCtx)
		if stateOut != nil {
			*stateOut = s
		}
		s.mount()

		tab := mygoui.NewSignal(initialTab)
		icons := getIcons()

		mygoui.DynamicOn(s.lang.Get, func(lang domain.Language) {
			mygoui.Row().Style(
				style.Width(style.Fill),
				style.Height(style.Fill),
				style.Background(style.Palette.Background),
			).Children(func() {
				// Realistic 232px left sidebar matching renderWorkspace.
				mygoui.Column().Style(
					style.Width(sidebarWidth),
					style.Height(style.Fill),
					style.NoShrink(true),
					style.Background(style.LightDark(lightTokens.SidebarBg, darkTokens.SidebarBg)),
					style.BorderWidth(0, 1, 0, 0),
					style.BorderColor(style.Palette.Border),
					style.Padding(20, 16),
					style.Gap(14),
				).Children(func() {
					mygoui.Row().Style(style.Align(style.Center), style.Gap(10)).Children(func() {
						brandBadge(32, 22, 9)
						mygoui.Text(t(s.tr, lang, "app.name")).Style(style.FontSize(14), style.FontWeight(style.Bold))
					})
					sbItem := func(icon *mygoui.SVG, label string, active bool) {
						bg := style.Transparent
						fg := style.Palette.TextMuted
						if active {
							bg = style.LightDark(lightTokens.AccentSoft, darkTokens.AccentSoft)
							fg = style.Palette.Accent
						}
						mygoui.Row().Style(
							style.Width(style.Fill),
							style.Align(style.Center),
							style.Gap(9),
							style.Padding(7, 10),
							style.Radius(8),
							style.Background(bg),
						).Children(func() {
							mygoui.Icon(icon).Style(style.Width(15), style.Height(15), style.TextColor(fg))
							mygoui.Text(label).Style(style.FontSize(13), style.FontWeight(style.Medium), style.TextColor(fg))
						})
					}
					sbItem(icons.home, t(s.tr, lang, "nav.home"), false)
					sbItem(icons.history, t(s.tr, lang, "nav.history"), true)
					sbItem(icons.scenes, t(s.tr, lang, "nav.words"), false)
					sbItem(icons.sparkle, harnessT(s.tr, lang, "nav.configCenter", "配置中心", "Setup"), false)
					sbItem(icons.settings, t(s.tr, lang, "nav.system"), false)
				})

				// Main content area
				mygoui.Column().Style(
					style.Grow(1),
					style.Width(0),
					style.Height(style.Fill),
				).Children(func() {
					// Top header bar
					mygoui.Row().Style(
						style.Width(style.Fill),
						style.Align(style.Center),
						style.Justify(style.SpaceBetween),
						style.Padding(12, 20),
						style.BorderWidth(0, 0, 1, 0),
						style.BorderColor(style.Palette.Border),
						style.Background(style.Palette.Surface),
						style.NoShrink(true),
					).Children(func() {
						mygoui.Text(t(s.tr, lang, "nav.history")).Style(style.FontSize(16), style.FontWeight(style.Semibold))
					})

					// 3-Tab History bar: 听写记录 | Agent 会话 | 用量
					mygoui.Tabs(
						tab,
						t(s.tr, lang, "nav.records"),
						harnessT(s.tr, lang, "nav.harnessHistory", "Agent 会话", "Agent Sessions"),
						t(s.tr, lang, "usage.title"),
					).Style(style.Padding(8, 20), style.NoShrink(true))

					mygoui.Box().Style(style.Grow(1), style.Width(style.Fill), style.Height(0)).Children(func() {
						mygoui.DynamicOn(tab.Get, func(idx int) {
							switch idx {
							case 0:
								renderHistoryPage(s, lang)
							case 1:
								renderHarnessHistoryPage(s, lang)
							default:
								mygoui.Column().Style(style.Width(style.Fill), style.Padding(20, 24)).Children(func() {
									mygoui.Text(t(s.tr, lang, "usage.empty")).Style(mutedTextStyle)
								})
							}
						})
					})
				})
			})
		})
	}
}

func sampleHarnessFixtures(now time.Time) ([]domain.HarnessSession, map[string][]domain.HarnessTurn) {
	sessions := []domain.HarnessSession{
		{
			ID:                 "sess-active-luna",
			ThreadID:           "th_8a3f9c2e14b0",
			Harness:            "codex",
			Provider:           "codex",
			Model:              "happen/gpt-6-luna",
			ReasoningEffort:    "low",
			StartedAt:          now.Add(-14 * time.Minute),
			UpdatedAt:          now.Add(-3 * time.Minute),
			TurnCount:          3,
			TotalInputTokens:   13200,
			TotalCachedTokens:  10800,
			TotalOutputTokens:  480,
			LastRotationReason: "reuse",
			Preview:            "帮我把这段 SQLite 单连接池的注释改得更清晰一点，重点写清楚内存库连接复用",
		},
		{
			ID:                 "sess-context-limit",
			ThreadID:           "th_5c91e7aa0912",
			Harness:            "codex",
			Provider:           "codex",
			Model:              "openai/gpt-5.4",
			ReasoningEffort:    "medium",
			StartedAt:          now.Add(-48 * time.Minute),
			UpdatedAt:          now.Add(-22 * time.Minute),
			EndedAt:            now.Add(-21 * time.Minute),
			TurnCount:          2,
			TotalInputTokens:   64800,
			TotalCachedTokens:  52400,
			TotalOutputTokens:  920,
			LastRotationReason: "token_limit",
			Preview:            "整理一下发版前清单，确认代码签名证书和更新日志都已经核对完成",
		},
		{
			ID:                 "sess-buffer-idle",
			ThreadID:           "th_2d19bf88001a",
			Harness:            "codex",
			Provider:           "codex",
			Model:              "gpt-5.4-mini",
			ReasoningEffort:    "none",
			StartedAt:          now.Add(-3 * time.Hour),
			UpdatedAt:          now.Add(-2 * time.Hour),
			EndedAt:            now.Add(-110 * time.Minute),
			TurnCount:          1,
			TotalInputTokens:   3600,
			TotalCachedTokens:  2160,
			TotalOutputTokens:  210,
			LastRotationReason: "idle_expired",
			Preview:            "合并刚才两段口述草稿，保留项目里程碑和负责人的名字",
		},
	}

	turns := map[string][]domain.HarnessTurn{
		"sess-active-luna": {
			{
				ID:             "sess-active-luna:1",
				SessionID:      "sess-active-luna",
				TurnIndex:      1,
				Kind:           "live_canvas",
				DictationID:    501,
				AppName:        "Cursor",
				SceneID:        string(domain.SceneCodeComment),
				RawInput:       "呃帮我把这个函数加个注释说明一下为什么 SQLite 必须用单连接池",
				ContextSummary: "Active scene: code_comment\nApp: Cursor\nVocab terms: SQLite, purego, Mypeless",
				PromptDelta:    "<delta epoch=\"4\" seg=\"s1\">呃帮我把这个函数加个注释说明一下为什么 SQLite 必须用单连接池</delta>",
				OutputText:     "为该函数补充注释，说明 SQLite 采用单连接池的原因。",
				ToolCallsJSON:  `[{"Tool":"subtitle_patch","Arguments":{"seg_id":"s1","op":"replace"},"Response":{"applied":true},"OK":true}]`,
				InputTokens:    3800,
				CachedTokens:   2800,
				OutputTokens:   140,
				DurationMS:     520,
				EarlyExit:      true,
				RotationReason: "cold_start",
				CreatedAt:      now.Add(-14 * time.Minute),
			},
			{
				ID:             "sess-active-luna:2",
				SessionID:      "sess-active-luna",
				TurnIndex:      2,
				Kind:           "final_canvas",
				DictationID:    502,
				AppName:        "Cursor",
				SceneID:        string(domain.SceneCodeComment),
				RawInput:       "再补一句不然内存库在并发测试里会丢表状态",
				ContextSummary: "Active scene: code_comment\nApp: Cursor",
				PromptDelta:    "<delta final=\"true\" seg=\"s2\">再补一句不然内存库在并发测试里会丢表状态</delta>",
				OutputText:     "为该函数补充注释，说明 SQLite 采用单连接池的原因：避免并发测试中内存数据库丢失表状态。",
				ToolCallsJSON:  `[{"Tool":"subtitle_patch","Arguments":{"seg_id":"s2","op":"merge"},"Response":{"applied":true,"final":true},"OK":true}]`,
				InputTokens:    4600,
				CachedTokens:   3900,
				OutputTokens:   165,
				DurationMS:     610,
				EarlyExit:      false,
				RotationReason: "reuse",
				CreatedAt:      now.Add(-8 * time.Minute),
			},
			{
				ID:             "sess-active-luna:3",
				SessionID:      "sess-active-luna",
				TurnIndex:      3,
				Kind:           "direct_polish",
				DictationID:    503,
				AppName:        "Cursor",
				SceneID:        string(domain.SceneCodeComment),
				RawInput:       "帮我把这段 SQLite 单连接池的注释改得更清晰一点，重点写清楚内存库连接复用",
				ContextSummary: "Active scene: code_comment\nApp: Cursor",
				PromptDelta:    "<transcript>帮我把这段 SQLite 单连接池的注释改得更清晰一点，重点写清楚内存库连接复用</transcript>",
				OutputText:     "SQLite 使用单连接池，确保内存数据库在整个会话与并发测试期间复用同一连接而不丢失表状态。",
				ToolCallsJSON:  `[]`,
				InputTokens:    4800,
				CachedTokens:   4100,
				OutputTokens:   175,
				DurationMS:     490,
				EarlyExit:      false,
				RotationReason: "reuse",
				CreatedAt:      now.Add(-3 * time.Minute),
			},
		},
		"sess-context-limit": {
			{
				ID:             "sess-context-limit:1",
				SessionID:      "sess-context-limit",
				TurnIndex:      1,
				Kind:           "direct_polish",
				DictationID:    498,
				AppName:        "Notion",
				SceneID:        string(domain.SceneMeetingNotes),
				RawInput:       "把今天评审的三个风险点按优先级列出来，第一是签名证书，第二是更新日志",
				ContextSummary: "Active scene: meeting_notes\nApp: Notion",
				PromptDelta:    "<transcript>把今天评审的三个风险点按优先级列出来</transcript>",
				OutputText:     "本次发版评审风险按优先级排序：1. 确认 macOS 代码签名证书有效；2. 核对更新日志完整准确。",
				ToolCallsJSON:  `[]`,
				InputTokens:    61200,
				CachedTokens:   50200,
				OutputTokens:   460,
				DurationMS:     890,
				EarlyExit:      false,
				RotationReason: "reuse",
				CreatedAt:      now.Add(-35 * time.Minute),
			},
			{
				ID:             "sess-context-limit:2",
				SessionID:      "sess-context-limit",
				TurnIndex:      2,
				Kind:           "final_canvas",
				DictationID:    499,
				AppName:        "Notion",
				SceneID:        string(domain.SceneMeetingNotes),
				RawInput:       "整理一下发版前清单，确认代码签名证书和更新日志都已经核对完成",
				ContextSummary: "Active scene: meeting_notes\nApp: Notion",
				PromptDelta:    "<delta final=\"true\">整理一下发版前清单</delta>",
				OutputText:     "发版前检查清单：已确认代码签名证书与更新日志全部核对完成。",
				ToolCallsJSON:  `[{"Tool":"subtitle_patch","Arguments":{"op":"finalize"},"Response":{"ok":true},"OK":true}]`,
				InputTokens:    64800,
				CachedTokens:   52400,
				OutputTokens:   460,
				DurationMS:     940,
				EarlyExit:      false,
				RotationReason: "token_limit",
				CreatedAt:      now.Add(-22 * time.Minute),
			},
		},
		"sess-buffer-idle": {
			{
				ID:             "sess-buffer-idle:1",
				SessionID:      "sess-buffer-idle",
				TurnIndex:      1,
				Kind:           "buffer_merge",
				DictationID:    485,
				AppName:        "Notes",
				SceneID:        string(domain.ScenePolish),
				RawInput:       "合并刚才两段口述草稿，保留项目里程碑和负责人的名字",
				ContextSummary: "App: Notes\nMode: buffer_merge",
				PromptDelta:    "<buffer_merge>合并刚才两段口述草稿</buffer_merge>",
				OutputText:     "已合并两段口述草稿，完整保留各里程碑节点及对应负责人。",
				ToolCallsJSON:  `[{"Tool":"buffer_update","Arguments":{"mode":"merge"},"Response":{"ok":true},"OK":true}]`,
				InputTokens:    3600,
				CachedTokens:   2160,
				OutputTokens:   210,
				DurationMS:     620,
				EarlyExit:      false,
				RotationReason: "idle_expired",
				CreatedAt:      now.Add(-2 * time.Hour),
			},
		},
	}
	return sessions, turns
}

func boundaryHarnessFixtures(now time.Time) ([]domain.HarnessSession, map[string][]domain.HarnessTurn) {
	sessions := []domain.HarnessSession{
		{
			ID:                 "sess-cache-unknown",
			ThreadID:           "th_unk_001",
			Harness:            "codex",
			Provider:           "deepseek",
			Model:              "deepseek-chat",
			StartedAt:          now.Add(-18 * time.Minute),
			UpdatedAt:          now.Add(-5 * time.Minute),
			EndedAt:            now.Add(-4 * time.Minute),
			TurnCount:          2,
			TotalInputTokens:   4200,
			TotalCachedTokens:  -1,
			TotalOutputTokens:  310,
			LastRotationReason: "timeout",
			Preview:            "上游未返回 cachedInputTokens 时的未知缓存展示与超时轮换",
		},
		{
			ID:                 "sess-cache-zero",
			ThreadID:           "th_zero_002",
			Harness:            "codex",
			Provider:           "codex",
			Model:              "gpt-5.4",
			StartedAt:          now.Add(-32 * time.Minute),
			UpdatedAt:          now.Add(-12 * time.Minute),
			EndedAt:            now.Add(-11 * time.Minute),
			TurnCount:          1,
			TotalInputTokens:   64200,
			TotalCachedTokens:  0,
			TotalOutputTokens:  240,
			LastRotationReason: "token_limit",
			Preview:            "实测命中为 0 的首次冷启请求（0% 不是未知）与达上下文上限",
		},
		{
			ID:                 "sess-turn-limit",
			ThreadID:           "th_turn_003",
			Harness:            "codex",
			Provider:           "codex",
			Model:              "gpt-6-luna",
			StartedAt:          now.Add(-50 * time.Minute),
			UpdatedAt:          now.Add(-28 * time.Minute),
			EndedAt:            now.Add(-27 * time.Minute),
			TurnCount:          128,
			TotalInputTokens:   98000,
			TotalCachedTokens:  84200,
			TotalOutputTokens:  4100,
			LastRotationReason: "turn_limit",
			Preview:            "达到 128 轮上限后自动轮换线程",
		},
		{
			ID:                 "sess-config-changed",
			ThreadID:           "th_cfg_004",
			Harness:            "codex",
			Provider:           "codex",
			Model:              "gpt-5.4-mini",
			StartedAt:          now.Add(-75 * time.Minute),
			UpdatedAt:          now.Add(-60 * time.Minute),
			EndedAt:            now.Add(-59 * time.Minute),
			TurnCount:          3,
			TotalInputTokens:   5400,
			TotalCachedTokens:  2400,
			TotalOutputTokens:  320,
			LastRotationReason: "config_changed",
			Preview:            "切换思考强度或模型配置后重建线程",
		},
		{
			ID:                 "sess-error-recovery",
			ThreadID:           "th_err_005",
			Harness:            "codex",
			Provider:           "codex",
			Model:              "gpt-6-luna",
			StartedAt:          now.Add(-90 * time.Minute),
			UpdatedAt:          now.Add(-82 * time.Minute),
			EndedAt:            now.Add(-81 * time.Minute),
			TurnCount:          2,
			TotalInputTokens:   2900,
			TotalCachedTokens:  400,
			TotalOutputTokens:  95,
			LastRotationReason: "error_recovery",
			Preview:            "线程异常中断后触发重置恢复",
		},
		{
			ID:                 "sess-manual-reset",
			ThreadID:           "th_man_006",
			Harness:            "codex",
			Provider:           "codex",
			Model:              "gpt-5.4",
			StartedAt:          now.Add(-120 * time.Minute),
			UpdatedAt:          now.Add(-115 * time.Minute),
			EndedAt:            now.Add(-114 * time.Minute),
			TurnCount:          2,
			TotalInputTokens:   3100,
			TotalCachedTokens:  2100,
			TotalOutputTokens:  180,
			LastRotationReason: "manual_reset",
			Preview:            "用户手动重置多轮会话上下文",
		},
	}

	turns := map[string][]domain.HarnessTurn{
		"sess-cache-unknown": {
			{
				ID:             "sess-cache-unknown:1",
				SessionID:      "sess-cache-unknown",
				TurnIndex:      1,
				Kind:           "direct_polish",
				DictationID:    610,
				AppName:        "Slack",
				SceneID:        string(domain.ScenePolish),
				RawInput:       "上游接口没有返回缓存字段时必须明确显示未知而不是零",
				ContextSummary: "App: Slack · Provider: DeepSeek",
				PromptDelta:    "<transcript>上游接口没有返回缓存字段时必须明确显示未知而不是零</transcript>",
				OutputText:     "当上游接口未返回缓存统计字段时，界面应明确标示「未知」，避免误导为 0%。",
				ToolCallsJSON:  `[]`,
				InputTokens:    2200,
				CachedTokens:   -1,
				OutputTokens:   160,
				DurationMS:     740,
				RotationReason: "cold_start",
				CreatedAt:      now.Add(-18 * time.Minute),
			},
			{
				ID:             "sess-cache-unknown:2",
				SessionID:      "sess-cache-unknown",
				TurnIndex:      2,
				Kind:           "live_canvas",
				DictationID:    611,
				AppName:        "Slack",
				SceneID:        string(domain.ScenePolish),
				RawInput:       "如果请求超时了也要记下来并且把报错和轮换原因写清楚",
				ContextSummary: "App: Slack",
				PromptDelta:    "<delta>如果请求超时了也要记下来</delta>",
				OutputText:     "",
				ToolCallsJSON:  `[]`,
				InputTokens:    2000,
				CachedTokens:   -1,
				OutputTokens:   0,
				DurationMS:     15000,
				RotationReason: "timeout",
				ErrorMessage:   "timeout",
				CreatedAt:      now.Add(-5 * time.Minute),
			},
		},
		"sess-cache-zero": {
			{
				ID:             "sess-cache-zero:1",
				SessionID:      "sess-cache-zero",
				TurnIndex:      1,
				Kind:           "direct_polish",
				DictationID:    609,
				AppName:        "Cursor",
				SceneID:        string(domain.SceneCodeComment),
				RawInput:       "实测命中为 0 的请求要老老实实显示 0%，并提示已触及 64k 上限",
				ContextSummary: "App: Cursor · Context near 64k cap",
				PromptDelta:    "<transcript>实测命中为 0 的请求要老老实实显示 0%</transcript>",
				OutputText:     "实测缓存命中为 0 时直接显示 0%，并在水位触及 64k 上限时展示上下文上限提示。",
				ToolCallsJSON:  `[]`,
				InputTokens:    64200,
				CachedTokens:   0,
				OutputTokens:   240,
				DurationMS:     1180,
				RotationReason: "token_limit",
				CreatedAt:      now.Add(-12 * time.Minute),
			},
		},
		"sess-turn-limit": {
			{
				ID:             "sess-turn-limit:1",
				SessionID:      "sess-turn-limit",
				TurnIndex:      1,
				Kind:           "final_canvas",
				AppName:        "Herdr",
				RawInput:       "达到 128 轮上限后自动轮换线程",
				OutputText:     "已达到单线程 128 轮上限，下一句将自动切换新线程。",
				InputTokens:    9800,
				CachedTokens:   8420,
				OutputTokens:   110,
				DurationMS:     540,
				RotationReason: "turn_limit",
				CreatedAt:      now.Add(-28 * time.Minute),
			},
		},
		"sess-config-changed": {
			{
				ID:             "sess-config-changed:1",
				SessionID:      "sess-config-changed",
				TurnIndex:      1,
				Kind:           "direct_polish",
				AppName:        "Notes",
				RawInput:       "切换思考强度或模型配置后重建线程",
				OutputText:     "配置更新后已自动切换至新线程。",
				InputTokens:    1800,
				CachedTokens:   800,
				OutputTokens:   90,
				DurationMS:     480,
				RotationReason: "config_changed",
				CreatedAt:      now.Add(-60 * time.Minute),
			},
		},
		"sess-error-recovery": {
			{
				ID:             "sess-error-recovery:1",
				SessionID:      "sess-error-recovery",
				TurnIndex:      1,
				Kind:           "live_canvas",
				AppName:        "Cursor",
				RawInput:       "线程异常中断后触发重置恢复",
				OutputText:     "",
				InputTokens:    1500,
				CachedTokens:   200,
				OutputTokens:   0,
				DurationMS:     920,
				RotationReason: "error_recovery",
				ErrorMessage:   "codex_error",
				CreatedAt:      now.Add(-82 * time.Minute),
			},
		},
		"sess-manual-reset": {
			{
				ID:             "sess-manual-reset:1",
				SessionID:      "sess-manual-reset",
				TurnIndex:      1,
				Kind:           "buffer_merge",
				AppName:        "Notion",
				RawInput:       "用户手动重置多轮会话上下文",
				OutputText:     "已手动重置会话上下文。",
				InputTokens:    1550,
				CachedTokens:   1050,
				OutputTokens:   85,
				DurationMS:     410,
				RotationReason: "manual_reset",
				CreatedAt:      now.Add(-115 * time.Minute),
			},
		},
	}
	return sessions, turns
}

func TestHarnessHelpersAndSemanticBadges(t *testing.T) {
	tr := &i18n.Translator{}

	// harnessT uses existing catalog key when present and falls back cleanly otherwise.
	if got := harnessT(tr, domain.LanguageChinese, "common.refresh", "兜底刷新", "Fallback"); got == "common.refresh" || got == "" {
		t.Fatalf("expected catalog translation for common.refresh, got %q", got)
	}
	if got := harnessT(tr, domain.LanguageChinese, "history.harness.nonexistentKeyForTest", "测试 %[1]v 轮", "Test %[1]v turns", 6); got != "测试 6 轮" {
		t.Fatalf("zh fallback = %q", got)
	}
	if got := harnessT(tr, domain.LanguageEnglish, "history.harness.nonexistentKeyForTest", "测试 %[1]v 轮", "Test %[1]v turns", 6); got != "Test 6 turns" {
		t.Fatalf("en fallback = %q", got)
	}

	// Strictly distinguish unknown cache vs measured 0% vs normal hit rate.
	if known, pct := turnCacheState(domain.HarnessTurn{InputTokens: 0, CachedTokens: 0}); known || pct != -1 {
		t.Fatalf("0 input tokens must be unknown, got known=%v pct=%d", known, pct)
	}
	if known, pct := turnCacheState(domain.HarnessTurn{InputTokens: 2000, CachedTokens: -1}); known || pct != -1 {
		t.Fatalf("negative cached tokens must be unknown, got known=%v pct=%d", known, pct)
	}
	if known, pct := turnCacheState(domain.HarnessTurn{InputTokens: 2000, CachedTokens: 0}); !known || pct != 0 {
		t.Fatalf("measured 0 cached tokens must be 0%%, got known=%v pct=%d", known, pct)
	}
	if known, pct := turnCacheState(domain.HarnessTurn{InputTokens: 2000, CachedTokens: 1600}); !known || pct != 80 {
		t.Fatalf("normal hit rate = known=%v pct=%d, want true 80", known, pct)
	}

	// Verify all rotation reason badges.
	rotCases := []struct {
		reason string
		ended  bool
		wantZH string
		tone   badgeTone
	}{
		{"reuse", false, "活跃", toneSuccess},
		{"token_limit", true, "达上下文上限", toneWarning},
		{"context_limit", true, "达上下文上限", toneWarning},
		{"turn_limit", true, "达轮次上限", toneInfo},
		{"idle_expired", true, "空闲轮换", toneNeutral},
		{"idle", true, "空闲轮换", toneNeutral},
		{"config_changed", true, "配置变更", toneInfo},
		{"rules", true, "规则变更", toneInfo},
		{"error_recovery", true, "异常重置", toneDanger},
		{"dirty", true, "异常重置", toneDanger},
		{"timeout", true, "超时轮换", toneDanger},
		{"interrupt", true, "中断轮换", toneDanger},
		{"manual_reset", true, "手动重置", toneNeutral},
		{"reset", true, "手动重置", toneNeutral},
	}
	for _, tc := range rotCases {
		got, tone := harnessRotationBadge(tr, domain.LanguageChinese, tc.reason, tc.ended)
		if got != tc.wantZH || tone != tc.tone {
			t.Errorf("rotation(%q, ended=%v) = (%q, %v), want (%q, %v)", tc.reason, tc.ended, got, tone, tc.wantZH, tc.tone)
		}
	}

	// Verify all turn action kind badges.
	kindCases := map[string]string{
		"live_canvas":   "实时字幕",
		"final_canvas":  "最终润色",
		"direct_polish": "直出润色",
		"buffer_merge":  "草稿合并",
	}
	for kind, want := range kindCases {
		got, _, ok := harnessTurnKindBadge(tr, domain.LanguageChinese, kind)
		if !ok || got != want {
			t.Errorf("kind(%q) = (%q, %v), want (%q, true)", kind, got, ok, want)
		}
	}

	// Verify summary stats omits cache percentage when all sessions have unknown cache.
	unkView := buildHarnessSessionView(domain.HarnessSession{
		ID: "u1", TurnCount: 2, TotalInputTokens: 0, TotalCachedTokens: 0,
	}, nil, false)
	if stats := harnessSummaryStatsText(tr, domain.LanguageChinese, []harnessSessionView{unkView}); strings.Contains(stats, "0%") || strings.Contains(stats, "缓存") {
		t.Fatalf("summary stats leaked fake cache percent for unknown session: %q", stats)
	}
}

func TestHarnessHistoryWideInteractions(t *testing.T) {
	cst := time.FixedZone("CST", 8*3600)
	now := time.Date(2026, 12, 21, 14, 30, 0, 0, cst)
	sessions, turns := sampleHarnessFixtures(now)
	ctrl := newFakeHarnessController(sessions, turns)

	var copied []string
	opts := newTestOptions(ctrl.fakeController, PageHistory, &copied)
	opts.Now = func() time.Time { return now }

	tt := mygoui.NewTester(newHarnessShellView(ctrl, &i18n.Translator{}, opts, 1, nil), 1040, 920)
	waitFor(t, tt, "harness sessions loaded", func() bool {
		return tt.HasText("GPT-6 Luna") && tt.HasText("4.8k tok") && tt.HasText("多轮上下文时间轴")
	})

	// Left list + right KPI + turns are visible in wide mode.
	for _, want := range []string{
		"GPT-6 Luna",
		"GPT-5.4",
		"GPT-5.4 Mini",
		"活跃",
		"达上下文上限",
		"空闲轮换",
		"缓存 82%",
		"实时字幕",
		"最终润色",
		"直出润色",
		"早退",
		"含 1 次早退",
	} {
		if !tt.HasText(want) {
			t.Fatalf("wide view missing %q; texts=%q", want, tt.Texts())
		}
	}

	// Expand session system context summary.
	if err := tt.Click("查看会话系统上下文"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "system context expanded", func() bool {
		return tt.HasText("收起本会话系统上下文") && tt.HasText("Vocab terms: SQLite, purego, Mypeless")
	})

	// Expand turn 1 call details -> shows PromptDelta, ToolCallsJSON, DictationID.
	if err := tt.Click("查看调用明细 1"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "turn 1 call details expanded", func() bool {
		return tt.HasText("收起调用明细") && tt.HasText("dictation_id=#501") && tt.HasText("subtitle_patch")
	})

	// Copy turn 1 output -> clipboard updated & in-place "已复制" feedback resets after 1.5s.
	if err := tt.Click("复制输出 1"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "turn output copied", func() bool {
		return len(copied) == 1 && tt.HasText("已复制")
	})
	if copied[0] != "为该函数补充注释，说明 SQLite 采用单连接池的原因。" {
		t.Fatalf("copied output = %q", copied[0])
	}
	tt.Advance(1600 * time.Millisecond)
	tt.Frame()

	// Copy full session JSON.
	if err := tt.Click("复制会话 JSON"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "session JSON copied", func() bool { return len(copied) == 2 })
	var parsed map[string]any
	if err := json.Unmarshal([]byte(copied[1]), &parsed); err != nil {
		t.Fatalf("copied JSON invalid: %v", err)
	}

	// Switch to second session in wide mode -> detail updates to GPT-5.4 / Notion / 64.8k tok.
	if err := tt.Click("会话 sess-context-limit"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "switched to sess-context-limit", func() bool {
		return tt.HasText("64.8k tok") && tt.HasText("发版前检查清单：已确认代码签名证书与更新日志全部核对完成。")
	})

	// Refresh button triggers a fresh ListHarnessSessions call.
	beforeCalls := ctrl.listCalls
	if err := tt.Click("刷新会话列表"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "refresh completed", func() bool {
		ctrl.hmu.Lock()
		defer ctrl.hmu.Unlock()
		return ctrl.listCalls > beforeCalls
	})

	assertNoReactiveBugs(t, tt)
}

func TestHarnessHistoryNarrowDrilldown(t *testing.T) {
	cst := time.FixedZone("CST", 8*3600)
	now := time.Date(2026, 12, 21, 14, 30, 0, 0, cst)
	sessions, turns := sampleHarnessFixtures(now)
	ctrl := newFakeHarnessController(sessions, turns)

	opts := newTestOptions(ctrl.fakeController, PageHistory, nil)
	opts.Now = func() time.Time { return now }

	// 760px window -> contentW = 760 - 232 = 528 < 680 -> narrow drill-down mode.
	tt := mygoui.NewTester(newHarnessShellView(ctrl, &i18n.Translator{}, opts, 1, nil), 760, 720)
	waitFor(t, tt, "narrow list rendered", func() bool {
		return tt.HasText("GPT-6 Luna") && tt.HasText("GPT-5.4")
	})

	// Initially on list screen: back button and timeline must NOT be shown.
	if tt.HasText("← 返回列表") || tt.HasText("多轮上下文时间轴") {
		t.Fatalf("narrow mode should start on list, got %q", tt.Texts())
	}

	// Click session -> drills down to detail with back bar.
	if err := tt.Click("会话 sess-active-luna"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "narrow detail opened", func() bool {
		return tt.HasText("← 返回列表") && tt.HasText("多轮上下文时间轴") && tt.HasText("4.8k tok")
	})

	// Click back -> returns to session list.
	if err := tt.Click("← 返回列表"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "returned to narrow list", func() bool {
		return !tt.HasText("← 返回列表") && tt.HasText("GPT-5.4")
	})

	assertNoReactiveBugs(t, tt)
}

func TestHarnessHistoryBoundarySemantics(t *testing.T) {
	cst := time.FixedZone("CST", 8*3600)
	now := time.Date(2026, 12, 21, 14, 30, 0, 0, cst)
	sessions, turns := boundaryHarnessFixtures(now)
	ctrl := newFakeHarnessController(sessions, turns)

	opts := newTestOptions(ctrl.fakeController, PageHistory, nil)
	opts.Now = func() time.Time { return now }

	tt := mygoui.NewTester(newHarnessShellView(ctrl, &i18n.Translator{}, opts, 1, nil), 1040, 820)
	waitFor(t, tt, "boundary sessions loaded", func() bool {
		return tt.HasText("缓存 未知") && tt.HasText("缓存 0%") && tt.HasText("超时轮换")
	})

	// All boundary badges visible in left list & right detail.
	for _, want := range []string{
		"缓存 未知",
		"缓存 0%",
		"超时轮换",
		"达上下文上限",
		"达轮次上限",
		"配置变更",
		"异常重置",
		"手动重置",
		"入 4.2k · 缓 未知 · 出 160",
		"报错",
	} {
		if !tt.HasText(want) {
			t.Fatalf("boundary view missing %q; texts=%q", want, tt.Texts())
		}
	}

	// Select measured-0% session -> must explicitly show 缓 0 (0%), NOT 未知.
	if err := tt.Click("会话 sess-cache-zero"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "zero cache detail rendered", func() bool {
		return tt.HasText("入 64.2k · 缓 0 (0%) · 出 240") && tt.HasText("实测未命中缓存")
	})

	assertNoReactiveBugs(t, tt)
}

func TestHarnessHistoryEmptyStateAndTabRegression(t *testing.T) {
	cst := time.FixedZone("CST", 8*3600)
	now := time.Date(2026, 12, 21, 14, 30, 0, 0, cst)
	ctrl := newFakeHarnessController(nil, nil)

	var st *appState
	opts := newTestOptions(ctrl.fakeController, PageHistory, nil)
	opts.Now = func() time.Time { return now }

	tt := mygoui.NewTester(newHarnessShellView(ctrl, &i18n.Translator{}, opts, 1, &st), 980, 680)
	waitFor(t, tt, "empty state rendered", func() bool {
		return tt.HasText("还没有 Agent 会话记录") && tt.HasText("前往配置中心")
	})

	// Verify no AI-speak words leaked.
	for _, forbidden := range []string{"赋能", "生态", "无缝", "智能引擎", "一站式", "丝滑"} {
		if tt.HasText(forbidden) {
			t.Fatalf("forbidden AI-speak %q found", forbidden)
		}
	}

	// Verify zero regression switching to Tab 0 (转写记录) and Tab 2 (用量与费用) and back.
	if err := tt.Click("转写记录"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "tab 0 dictation records", func() bool {
		return tt.HasText("Hey team, let's ship the release today.")
	})
	if err := tt.Click("用量与费用"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "tab 2 usage", func() bool {
		return !tt.HasText("Hey team, let's ship the release today.")
	})
	if err := tt.Click("Agent 会话"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "back to tab 1 empty state", func() bool {
		return tt.HasText("还没有 Agent 会话记录")
	})

	// Clicking "前往配置中心" navigates to PageSettings Tab 0.
	if err := tt.Click("前往配置中心"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "navigated to settings", func() bool {
		return st != nil && st.page.Peek() == PageSettings && st.settingsTab.Peek() == 0
	})

	assertNoReactiveBugs(t, tt)
}

func TestHarnessHistoryScreenshots(t *testing.T) {
	outDir := os.Getenv("MYPELESS_HARNESS_SHOTS_DIR")
	if outDir == "" {
		outDir = t.TempDir()
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatal(err)
	}

	cst := time.FixedZone("CST", 8*3600)
	now := time.Date(2026, 12, 21, 14, 30, 0, 0, cst)

	saveShot := func(t *testing.T, name string, tt *mygoui.Tester, w, h int) {
		t.Helper()
		tt.Advance(150 * time.Millisecond)
		img := tt.Image()
		b := img.Bounds()
		if b.Dx() != w || b.Dy() != h {
			t.Fatalf("%s size = %dx%d, want %dx%d", name, b.Dx(), b.Dy(), w, h)
		}
		first := img.RGBAAt(0, 0)
		distinct := 0
		for y := 0; y < b.Dy(); y += 8 {
			for x := 0; x < b.Dx(); x += 8 {
				if img.RGBAAt(x, y) != first {
					distinct++
				}
			}
		}
		if distinct < 50 {
			t.Fatalf("%s appears blank (distinct=%d)", name, distinct)
		}
		var buf bytes.Buffer
		if err := png.Encode(&buf, img); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(outDir, name), buf.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
		assertNoReactiveBugs(t, tt)
	}

	// 1. 1040px light wide master-detail
	t.Run("01-wide-light-1040", func(t *testing.T) {
		sessions, turns := sampleHarnessFixtures(now)
		ctrl := newFakeHarnessController(sessions, turns)
		opts := newTestOptions(ctrl.fakeController, PageHistory, nil)
		opts.Now = func() time.Time { return now }

		tt := mygoui.NewTester(newHarnessShellView(ctrl, &i18n.Translator{}, opts, 1, nil), 1040, 760)
		waitFor(t, tt, "wide light ready", func() bool {
			return tt.HasText("GPT-6 Luna") && tt.HasText("4.8k tok") && tt.HasText("多轮上下文时间轴")
		})
		saveShot(t, "01-wide-light-1040.png", tt, 1040, 760)
	})

	// 2. 980px dark wide master-detail with system context & turn call details expanded
	t.Run("02-wide-dark-980-details", func(t *testing.T) {
		sessions, turns := sampleHarnessFixtures(now)
		ctrl := newFakeHarnessController(sessions, turns)
		ctrl.snap.Settings.Theme = domain.ThemeDark
		opts := newTestOptions(ctrl.fakeController, PageHistory, nil)
		opts.Now = func() time.Time { return now }

		tt := mygoui.NewTesterWith(newHarnessShellView(ctrl, &i18n.Translator{}, opts, 1, nil), 980, 1060, mygoui.TesterOptions{Dark: true})
		waitFor(t, tt, "wide dark ready", func() bool {
			return tt.HasText("GPT-6 Luna") && tt.HasText("查看调用明细")
		})
		if err := tt.Click("查看会话系统上下文"); err != nil {
			t.Fatal(err)
		}
		if err := tt.Click("查看调用明细 1"); err != nil {
			t.Fatal(err)
		}
		waitFor(t, tt, "details expanded", func() bool {
			return tt.HasText("收起调用明细") && tt.HasText("subtitle_patch")
		})
		saveShot(t, "02-wide-dark-980-details.png", tt, 980, 1060)
	})

	// 3. 760px light narrow drill-down (verify list state & capture detail drilldown with back bar)
	t.Run("03-narrow-light-760-drilldown", func(t *testing.T) {
		sessions, turns := sampleHarnessFixtures(now)
		sessions[0].Model = "happen/gpt-6-luna-enterprise-long-model-preview"
		turns["sess-active-luna"][0].RawInput = "这是一段用于测试 760px 窄屏钻取布局的长口语输入，验证左侧会话列表项与右侧详情卡片在长模型名与多行文本下都不会发生水平溢出或文字裁切重叠。"
		ctrl := newFakeHarnessController(sessions, turns)
		opts := newTestOptions(ctrl.fakeController, PageHistory, nil)
		opts.Now = func() time.Time { return now }

		tt := mygoui.NewTester(newHarnessShellView(ctrl, &i18n.Translator{}, opts, 1, nil), 760, 740)
		waitFor(t, tt, "narrow list ready", func() bool {
			return tt.HasText("GPT-5.4") && !tt.HasText("← 返回列表")
		})
		if err := tt.Click("会话 sess-active-luna"); err != nil {
			t.Fatal(err)
		}
		waitFor(t, tt, "narrow detail ready", func() bool {
			return tt.HasText("← 返回列表") && tt.HasText("多轮上下文时间轴")
		})
		saveShot(t, "03-narrow-light-760-drilldown.png", tt, 760, 740)
	})

	// 4. Boundary semantic states: unknown cache, 0% cache, timeout rotation, context limit, turn limit, etc.
	t.Run("04-boundary-semantics", func(t *testing.T) {
		sessions, turns := boundaryHarnessFixtures(now)
		ctrl := newFakeHarnessController(sessions, turns)
		opts := newTestOptions(ctrl.fakeController, PageHistory, nil)
		opts.Now = func() time.Time { return now }

		tt := mygoui.NewTester(newHarnessShellView(ctrl, &i18n.Translator{}, opts, 1, nil), 1040, 820)
		waitFor(t, tt, "boundary ready", func() bool {
			return tt.HasText("缓存 未知") && tt.HasText("缓存 0%") && tt.HasText("超时轮换") && tt.HasText("达上下文上限")
		})
		saveShot(t, "04-boundary-semantics.png", tt, 1040, 820)
	})

	// 5. Empty state
	t.Run("05-empty-light-980", func(t *testing.T) {
		ctrl := newFakeHarnessController(nil, nil)
		opts := newTestOptions(ctrl.fakeController, PageHistory, nil)
		opts.Now = func() time.Time { return now }

		tt := mygoui.NewTester(newHarnessShellView(ctrl, &i18n.Translator{}, opts, 1, nil), 980, 680)
		waitFor(t, tt, "empty state ready", func() bool {
			return tt.HasText("还没有 Agent 会话记录") && tt.HasText("前往配置中心")
		})
		saveShot(t, "05-empty-light-980.png", tt, 980, 680)
	})

	// 6. Real PageHistory 3-tab shell switched to Agent Sessions tab (end-to-end hook check)
	t.Run("06-real-page-history-3tab-light-1040", func(t *testing.T) {
		sessions, turns := sampleHarnessFixtures(now)
		ctrl := newFakeHarnessController(sessions, turns)
		opts := newTestOptions(ctrl.fakeController, PageHistory, nil)
		opts.Now = func() time.Time { return now }

		tt := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 1040, 760)
		waitFor(t, tt, "real page history tab 0 ready", func() bool {
			return tt.HasText("转写记录") && tt.HasText("Agent 会话") && tt.HasText("用量与费用")
		})
		syncClick(t, tt, "Agent 会话")
		waitFor(t, tt, "real page history tab 1 harness ready", func() bool {
			return tt.HasText("GPT-6 Luna") && tt.HasText("4.8k tok") && tt.HasText("多轮上下文时间轴")
		})
		saveShot(t, "06-real-page-history-3tab-light-1040.png", tt, 1040, 760)
	})
}

func TestPageHistoryRealThreeTabEndToEnd(t *testing.T) {
	cst := time.FixedZone("CST", 8*3600)
	now := time.Date(2026, 12, 21, 14, 30, 0, 0, cst)
	sessions, turns := sampleHarnessFixtures(now)
	ctrl := newFakeHarnessController(sessions, turns)

	opts := newTestOptions(ctrl.fakeController, PageHistory, nil)
	opts.Now = func() time.Time { return now }

	// Mount the real production MainView on PageHistory (using the init()-registered hook).
	tt := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 1040, 760)

	// Tab 0 (转写记录): dictation history loads cleanly.
	waitFor(t, tt, "tab 0 dictation history loaded", func() bool {
		return tt.HasText("转写记录") &&
			tt.HasText("Agent 会话") &&
			tt.HasText("用量与费用") &&
			tt.HasText("Hey team, let's ship the release today.")
	})

	// Switch to Tab 1 (Agent 会话): real renderHarnessHistoryPage renders sessions and turns.
	syncClick(t, tt, "Agent 会话")
	waitFor(t, tt, "tab 1 real harness sessions and details rendered", func() bool {
		return tt.HasText("GPT-6 Luna") &&
			tt.HasText("GPT-5.4") &&
			tt.HasText("4.8k tok") &&
			tt.HasText("多轮上下文时间轴") &&
			tt.HasText("SQLite 使用单连接池，确保内存数据库在整个会话与并发测试期间复用同一连接而不丢失表状态。")
	})

	// Select second session inside the real PageHistory view and confirm detail updates.
	if err := tt.Click("会话 sess-context-limit"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "second session detail rendered in real PageHistory", func() bool {
		return tt.HasText("64.8k tok") &&
			tt.HasText("发版前检查清单：已确认代码签名证书与更新日志全部核对完成。")
	})

	// Switch to Tab 2 (用量与费用): renders cleanly with zero regression.
	syncClick(t, tt, "用量与费用")
	waitFor(t, tt, "tab 2 usage rendered", func() bool {
		return tt.HasText("还没有用量记录。") && !tt.HasText("多轮上下文时间轴")
	})

	// Switch back to Tab 0 (转写记录): dictation list still renders cleanly.
	syncClick(t, tt, "转写记录")
	waitFor(t, tt, "returned to tab 0 dictation history", func() bool {
		return tt.HasText("Hey team, let's ship the release today.")
	})

	assertNoReactiveBugs(t, tt)
}
