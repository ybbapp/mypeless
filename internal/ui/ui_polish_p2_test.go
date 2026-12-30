package ui

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	mygoui "github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/agentcli"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/i18n"
	"github.com/ybbapp/mypeless/internal/profile"
	"github.com/ybbapp/mypeless/internal/ui/overlay"
)

type richVocabController struct {
	*fakeController
	mu          sync.Mutex
	words       []domain.VocabularyWord
	blocked     []domain.VocabularyWord
	corrections []domain.VocabularyCorrection

	metaCalls   []metaUpdateCall
	tagCalls    []tagUpdateCall
	addCalls    [][2]string
	updateCalls [][3]string
	removeCalls []string
}

type metaUpdateCall struct {
	text     string
	aliases  []string
	category string
}

type tagUpdateCall struct {
	text    string
	aliases []string
	tags    []string
}

var (
	_ domain.VocabularyDetailEditor      = (*richVocabController)(nil)
	_ domain.VocabularyTagsEditor        = (*richVocabController)(nil)
	_ domain.VocabularyCorrectionsEditor = (*richVocabController)(nil)
)

func (c *richVocabController) Vocabulary() domain.VocabularyEditor { return c }

func (c *richVocabController) Words() []domain.VocabularyWord {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.words) > 100 {
		return slices.Clone(c.words[:100])
	}
	return slices.Clone(c.words)
}

func (c *richVocabController) ListWords() []domain.VocabularyWord {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]domain.VocabularyWord, 0, len(c.words)+len(c.blocked))
	out = append(out, c.words...)
	out = append(out, c.blocked...)
	return out
}

func (c *richVocabController) SetWord(word string, pinned bool) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	for i := range c.words {
		if strings.EqualFold(c.words[i].Text, word) {
			c.words[i].Pinned = pinned
			return nil
		}
	}
	if pinned {
		c.words = append([]domain.VocabularyWord{{Text: word, Pinned: true}}, c.words...)
	}
	return nil
}

func (c *richVocabController) FlagWord(word string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	for i := range c.words {
		if strings.EqualFold(c.words[i].Text, word) {
			c.words[i].Card = domain.VocabCardYellow
		}
	}
	return nil
}

func (c *richVocabController) UnflagWord(word string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	for i := range c.words {
		if strings.EqualFold(c.words[i].Text, word) {
			c.words[i].Card = domain.VocabCardNone
		}
	}
	return nil
}

func (c *richVocabController) RejectWord(word string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	idx := slices.IndexFunc(c.words, func(w domain.VocabularyWord) bool { return strings.EqualFold(w.Text, word) })
	if idx < 0 {
		return nil
	}
	w := c.words[idx]
	c.words = slices.Delete(c.words, idx, idx+1)
	w.Card = domain.VocabCardRed
	w.RejectedBy = "user"
	if w.Pinned {
		w.PrevGroup = "pinned"
	} else {
		w.PrevGroup = "learned"
	}
	c.blocked = append(c.blocked, w)
	return nil
}

func (c *richVocabController) RestoreWord(word string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	idx := slices.IndexFunc(c.blocked, func(w domain.VocabularyWord) bool { return strings.EqualFold(w.Text, word) })
	if idx < 0 {
		return nil
	}
	w := c.blocked[idx]
	c.blocked = slices.Delete(c.blocked, idx, idx+1)
	w.Card = domain.VocabCardNone
	w.RejectedBy = ""
	c.words = append(c.words, w)
	return nil
}

func (c *richVocabController) ListBlocked() []domain.VocabularyWord {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.blocked)
}

func (c *richVocabController) LastResolution() *domain.VocabResolution { return nil }

func (c *richVocabController) UpdateWordMeta(text string, aliases []string, category string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.metaCalls = append(c.metaCalls, metaUpdateCall{text: text, aliases: slices.Clone(aliases), category: category})
	for i := range c.words {
		if strings.EqualFold(c.words[i].Text, text) {
			c.words[i].Aliases = slices.Clone(aliases)
			c.words[i].Category = category
			if category == "" {
				c.words[i].Tags = nil
			} else {
				c.words[i].Tags = []string{category}
			}
			return nil
		}
	}
	return domain.ErrNotFound
}

func (c *richVocabController) UpdateWordTags(text string, aliases []string, tags []string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.tagCalls = append(c.tagCalls, tagUpdateCall{text: text, aliases: slices.Clone(aliases), tags: slices.Clone(tags)})
	for i := range c.words {
		if strings.EqualFold(c.words[i].Text, text) {
			c.words[i].Aliases = slices.Clone(aliases)
			c.words[i].Tags = slices.Clone(tags)
			if len(tags) > 0 {
				c.words[i].Category = tags[0]
			} else {
				c.words[i].Category = ""
			}
			return nil
		}
	}
	return domain.ErrNotFound
}

func (c *richVocabController) Corrections() []domain.VocabularyCorrection {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.corrections)
}

func (c *richVocabController) AddCorrection(from, to string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.addCalls = append(c.addCalls, [2]string{from, to})
	for i := range c.corrections {
		if c.corrections[i].From == from {
			c.corrections[i].To = to
			c.corrections[i].Pinned = true
			c.corrections[i].Source = "manual"
			return nil
		}
	}
	c.corrections = append([]domain.VocabularyCorrection{{From: from, To: to, Pinned: true, Source: "manual"}}, c.corrections...)
	return nil
}

func (c *richVocabController) UpdateCorrection(oldFrom, newFrom, newTo string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.updateCalls = append(c.updateCalls, [3]string{oldFrom, newFrom, newTo})
	for i := range c.corrections {
		if c.corrections[i].From == oldFrom {
			c.corrections[i].From = newFrom
			c.corrections[i].To = newTo
			c.corrections[i].Source = "manual"
			return nil
		}
	}
	return domain.ErrNotFound
}

func (c *richVocabController) RemoveCorrection(from string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.removeCalls = append(c.removeCalls, from)
	c.corrections = slices.DeleteFunc(c.corrections, func(item domain.VocabularyCorrection) bool { return item.From == from })
	return nil
}

func TestWordDiffAndSuggestCorrectionPair(t *testing.T) {
	segs := computeWordDiff("我用麦佩勒斯测试 SQLite", "我用 Mypeless 测试 SQLite")
	var rawRebuilt, polRebuilt strings.Builder
	hasDel, hasIns := false, false
	for _, seg := range segs {
		switch seg.Op {
		case diffEqual:
			rawRebuilt.WriteString(seg.Text)
			polRebuilt.WriteString(seg.Text)
		case diffDelete:
			hasDel = true
			rawRebuilt.WriteString(seg.Text)
		case diffInsert:
			hasIns = true
			polRebuilt.WriteString(seg.Text)
		}
	}
	if !hasDel || !hasIns {
		t.Fatalf("expected delete & insert segments, got %+v", segs)
	}
	if rawRebuilt.String() != "我用麦佩勒斯测试 SQLite" {
		t.Fatalf("raw rebuilt mismatch: %q", rawRebuilt.String())
	}
	if polRebuilt.String() != "我用 Mypeless 测试 SQLite" {
		t.Fatalf("polished rebuilt mismatch: %q", polRebuilt.String())
	}

	from, to := suggestCorrectionPair("今天用麦佩勒斯写文档", "今天用Mypeless写文档")
	if from != "麦佩勒斯" || to != "Mypeless" {
		t.Fatalf("suggestCorrectionPair = (%q, %q), want (麦佩勒斯, Mypeless)", from, to)
	}

	// Pure punctuation change should not suggest a bogus correction.
	if f, tt := suggestCorrectionPair("今天开会", "今天开会。"); f != "" || tt != "" {
		t.Fatalf("punctuation-only change suggested (%q, %q)", f, tt)
	}
}

func TestPhase2AIAssistantOverviewAndLastChange(t *testing.T) {
	cst := time.FixedZone("CST", 8*3600)
	now := time.Date(2026, 12, 30, 14, 0, 0, 0, cst)

	base := newFakeController(true)
	base.snap.Settings.Language = domain.LanguageChinese
	base.snap.Settings.ProfileMaintenance = domain.ProfileMaintenanceConfig{
		Enabled:      true,
		Interval:     "daily",
		ScheduleTime: "22:00",
	}
	base.snap.Settings.AgentCLI = domain.AgentCLIConfig{
		PriorityOrder: []string{"agy", "codex", "claude"},
	}

	ctrl := &richVocabController{
		fakeController: base,
		words: []domain.VocabularyWord{
			{Text: "Mypeless", Pinned: true, Category: "产品", Count: 24},
			{Text: "purego", Card: domain.VocabCardYellow, FlagContext: "使用 purego 调用系统接口"},
			{Text: "sglang-omni", Card: domain.VocabCardYellow, FlagContext: "本地 sglang-omni 模型"},
		},
		corrections: []domain.VocabularyCorrection{
			{From: "迈佩勒斯", To: "Mypeless", Source: "manual"},
			{From: "派尔够", To: "purego", Source: "learned"},
		},
	}

	reverted := false
	presenter := overlay.NewAgentPresenter()
	presenter.SetCallbacks(overlay.AgentPresenterCallbacks{
		OnRevert: func() { reverted = true },
	})

	agentSvc := &fakeAgentCLIService{
		runState: agentcli.RunState{
			Status:    "idle",
			CanRevert: true,
		},
		detection: agentcli.Detection{
			Active: &agentcli.DetectedAgent{Provider: "agy", Name: "Antigravity (agy)", Path: "/opt/homebrew/bin/agy", Installed: true},
			Available: []agentcli.DetectedAgent{
				{Provider: "agy", Name: "Antigravity (agy)", Installed: true},
				{Provider: "codex", Name: "Codex (codex)", Installed: true},
			},
		},
		history: []agentcli.MaintenanceRecord{
			{
				ID:           "rec-1",
				Status:       "succeeded",
				Trigger:      "scheduled",
				FinishedAt:   now.Add(-16 * time.Hour),
				WordsAdded:   16,
				WordsRemoved: 1,
				RulesChanged: 3,
				ChangedFiles: []string{"vocabulary.md", "scenes/dev_agent.md"},
				Diffs: []agentcli.FileDiff{
					{Path: "vocabulary.md", Status: "modified", Added: 16, Removed: 1, Lines: []string{"+ - purego", "- - 派尔够"}},
				},
			},
			{
				ID:         "rec-2",
				Status:     "succeeded",
				Trigger:    "manual",
				FinishedAt: now.Add(-40 * time.Hour),
			},
			{
				ID:         "rec-3",
				Status:     "cancelled",
				Trigger:    "manual",
				FinishedAt: now.Add(-64 * time.Hour),
			},
			{
				ID:         "rec-4",
				Status:     "failed",
				Trigger:    "manual",
				FinishedAt: now.Add(-88 * time.Hour),
				Summary:    "auth expired",
			},
		},
	}

	prof := &fakeProfileService{
		dir: "/Users/tester/.mypeless",
		summary: profile.Summary{
			Dir:             "/Users/tester/.mypeless",
			PolishActive:    true,
			GlobalPrompt:    "保留原意，修正口误。",
			PinnedCount:     154,
			LearnedCount:    150,
			CorrectionCount: 203,
			SceneFiles:      []string{"dev.md", "chat.md", "email.md"},
		},
	}

	opts := newTestOptions(base, PageAgent, nil)
	opts.Now = func() time.Time { return now }
	opts.AgentCLI = agentSvc
	opts.Profile = prof
	opts.AgentPresenter = presenter
	opts.CLIExecutable = "/Applications/Mypeless.app/Contents/MacOS/Mypeless"

	tt := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 1080, 1400)

	// 1. Guard Overview 3 tiles + dynamic pending button + Check Setup + Latest Update card + status pills
	waitFor(t, tt, "AI Assistant overview & latest update ready", func() bool {
		return tt.HasText("接管范围") &&
			tt.HasText("全局规则已生效") &&
			tt.HasText("2 个待排查 ›") &&
			tt.HasText("定时守护") &&
			tt.HasText("已开启") &&
			tt.HasText("每天 22:00") &&
			tt.HasText("执行引擎") &&
			tt.HasText("Antigravity (agy)") &&
			tt.HasText("自动回退 Codex") &&
			tt.HasText("整理并排查 2 个词") &&
			tt.HasText("配置体检") &&
			tt.HasText("最近一次变动") &&
			tt.HasText("新增 16 词、删 1 词，调整 3 条规则") &&
			tt.HasText("vocabulary.md") &&
			tt.HasText("scenes/dev_agent.md") &&
			tt.HasText("有变更") &&
			tt.HasText("无变更") &&
			tt.HasText("已取消") &&
			tt.HasText("失败")
	})

	// 2. View Diff expands inline file diff in Latest Update card
	syncClick(t, tt, "查看 Diff")
	waitFor(t, tt, "latest update diff expanded", func() bool {
		return tt.HasText("+ - purego") && tt.HasText("收起 Diff")
	})

	// 3. Undo Run calls presenter.Revert
	syncClick(t, tt, "撤销本次")
	if !reverted {
		t.Fatal("expected Undo Run to invoke presenter.Revert")
	}

	// 4. View Active Rules jumps straight to Tab 3 (Writing Rules)
	syncClick(t, tt, "查看生效规则")
	waitFor(t, tt, "jumped to Writing Rules tab 3", func() bool {
		return tt.HasText("当前生效的写作规则") && tt.HasText("所有应用通用")
	})

	// 5. Return to AI Assistant and click "2 个待排查 ›" -> jumps straight to Vocabulary -> Pending
	syncClick(t, tt, "首页")
	syncClick(t, tt, "AI 助手")
	waitFor(t, tt, "back on AI Assistant", func() bool { return tt.HasText("2 个待排查 ›") })
	syncClick(t, tt, "2 个待排查 ›")
	waitFor(t, tt, "jumped directly to vocab pending view", func() bool {
		return tt.HasText("使用 purego 调用系统接口") && tt.HasText("本地 sglang-omni 模型")
	})

	// 6. Schedule shortcut switches to Schedule tab; Priority link jumps to Voice & Models -> Local Engine & Agent
	syncClick(t, tt, "首页")
	syncClick(t, tt, "AI 助手")
	waitFor(t, tt, "schedule link visible", func() bool { return tt.HasText("定时设置 ›") })
	syncClick(t, tt, "定时设置 ›")
	waitFor(t, tt, "switched to schedule tab", func() bool { return tt.HasText("自动定时维护") })
	syncClick(t, tt, "概览与记录")
	waitFor(t, tt, "priority link visible", func() bool { return tt.HasText("调整优先级 ›") })
	syncClick(t, tt, "调整优先级 ›")
	waitFor(t, tt, "jumped to local engine & agent tab", func() bool { return tt.HasText("本地引擎与 Agent") && tt.HasText("本地 Agent") })

	assertNoReactiveBugs(t, tt)
}

func TestPhase2HistoryFiltersDateGroupsDiffAndCorrectionLoop(t *testing.T) {
	cst := time.FixedZone("CST", 8*3600)
	now := time.Date(2026, 12, 30, 15, 0, 0, 0, cst)

	base := newFakeController(true)
	base.snap.Settings.Language = domain.LanguageChinese
	base.history = []domain.HistoryEntry{
		{
			ID:            101,
			CreatedAt:     time.Date(2026, 12, 30, 6, 30, 0, 0, time.UTC), // Today 14:30 CST
			RawText:       "今天用迈佩勒斯整理词库",
			ProcessedText: "今天用Mypeless整理词库",
			Duration:      6 * time.Second,
			Provider:      domain.STTSGLangOmni,
			AppName:       "Cursor",
			AudioPath:     "/tmp/101.m4a",
			PolishStatus:  domain.PolishDone,
		},
		{
			ID:            102,
			CreatedAt:     time.Date(2026, 12, 29, 8, 0, 0, 0, time.UTC), // Yesterday 16:00 CST
			RawText:       "润色超时的口语原稿",
			ProcessedText: "润色超时的口语原稿",
			Duration:      9 * time.Second,
			Provider:      domain.STTOMLX,
			AppName:       "Herdr",
			PolishStatus:  domain.PolishFailed,
			PolishMessage: domain.Message{Key: "history.polishReason.timeout"},
		},
		{
			ID:            103,
			CreatedAt:     time.Date(2026, 12, 15, 5, 0, 0, 0, time.UTC), // 12-15 13:00 CST
			RawText:       "请帮我确认发布时间",
			ProcessedText: "Please confirm the release time.",
			Duration:      5 * time.Second,
			Provider:      domain.STTAppleSpeech,
			AppName:       "Slack",
			Mode:          domain.HotkeyTranslate,
			SceneID:       string(domain.SceneTranslation),
			PolishStatus:  domain.PolishDone,
		},
	}

	ctrl := &richVocabController{fakeController: base}
	opts := newTestOptions(base, PageHistory, nil)
	opts.Now = func() time.Time { return now }
	opts.HistoryAudioPlayer = &fakeHistoryAudioPlayer{}

	tt := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 1060, 1100)

	// 1. Date group headers (今天 / 昨天 / 12-15) and all 3 cards rendered
	waitFor(t, tt, "date groups and cards ready", func() bool {
		return tt.HasText("今天") && tt.HasText("昨天") && tt.HasText("12-15") &&
			tt.HasText("今天用Mypeless整理词库") &&
			tt.HasText("润色超时的口语原稿") &&
			tt.HasText("Please confirm the release time.")
	})

	// 2. Filter pills: Has Audio, Polish Issue, Translated, All
	syncClick(t, tt, "有录音")
	waitFor(t, tt, "audio filter active", func() bool {
		return tt.HasText("今天用Mypeless整理词库") && !tt.HasText("润色超时的口语原稿") && !tt.HasText("Please confirm the release time.")
	})
	syncClick(t, tt, "润色异常")
	waitFor(t, tt, "polish issue filter active", func() bool {
		return tt.HasText("润色超时的口语原稿") && !tt.HasText("今天用Mypeless整理词库")
	})
	syncClick(t, tt, "已翻译")
	waitFor(t, tt, "translated filter active", func() bool {
		return tt.HasText("Please confirm the release time.") && !tt.HasText("润色超时的口语原稿")
	})

	// 3. App filter dropdown combined with "已翻译" -> empty state + "清除筛选" resets
	syncClick(t, tt, "按应用筛选")
	syncClick(t, tt, "Cursor")
	waitFor(t, tt, "empty filter state shown", func() bool {
		return tt.HasText("当前筛选条件下暂无记录") && tt.HasText("清除筛选")
	})
	syncClick(t, tt, "清除筛选")
	waitFor(t, tt, "filters cleared", func() bool {
		return tt.HasText("今天用Mypeless整理词库") && tt.HasText("润色超时的口语原稿") && tt.HasText("Please confirm the release time.")
	})

	// 4. Expand raw transcript diff on card 101
	syncClick(t, tt, "查看原始转写 101")
	waitFor(t, tt, "raw word diff expanded", func() bool {
		return tt.HasText("原始转写 · 改动对比") && tt.HasText("今天用迈佩勒斯整理词库") && tt.HasText("润色后")
	})

	// 5. One-click "记为纠错" auto-prefills 迈佩勒斯 -> Mypeless and calls AddCorrection on save
	syncClick(t, tt, "记为纠错 101")
	waitFor(t, tt, "inline correction form opened with prefill", func() bool {
		return tt.HasText("保存") && tt.HasText("取消")
	})
	syncClick(t, tt, "保存 记为纠错 101")
	waitFor(t, tt, "AddCorrection called and toast shown", func() bool {
		ctrl.mu.Lock()
		defer ctrl.mu.Unlock()
		return len(ctrl.addCalls) == 1 &&
			ctrl.addCalls[0] == [2]string{"迈佩勒斯", "Mypeless"} &&
			tt.HasText("已加入纠错映射：迈佩勒斯 → Mypeless")
	})

	assertNoReactiveBugs(t, tt)
}

func TestPhase3VocabularyFullAttributionAndCorrections(t *testing.T) {
	cst := time.FixedZone("CST", 8*3600)
	now := time.Date(2026, 12, 30, 15, 0, 0, 0, cst)

	words := make([]domain.VocabularyWord, 0, 165)
	words = append(words,
		domain.VocabularyWord{
			Text:     "Mypeless",
			Pinned:   true,
			Category: "产品",
			Tags:     []string{"产品", "桌面", "macOS"},
			Count:    18,
			LastUsed: now.Add(-2 * time.Hour),
			DeviceID: "MacBook-Pro",
			Aliases:  []string{"mypless", "迈佩勒斯"},
		},
		domain.VocabularyWord{
			Text:     "purego",
			Pinned:   true,
			Category: "开发",
			Count:    9,
		},
		domain.VocabularyWord{
			Text: "sglang-omni",
		},
		domain.VocabularyWord{
			Text: "Claude",
			Seed: true,
		},
	)
	for i := 1; i <= 161; i++ {
		words = append(words, domain.VocabularyWord{
			Text: fmt.Sprintf("AutoTerm%03d", i),
		})
	}

	corrections := make([]domain.VocabularyCorrection, 0, 203)
	corrections = append(corrections,
		domain.VocabularyCorrection{From: "迈佩勒斯", To: "Mypeless", Source: "manual", Pinned: true, Count: 12},
		domain.VocabularyCorrection{From: "派尔够", To: "purego", Source: "learned", Count: 4},
	)
	for i := 1; i <= 201; i++ {
		corrections = append(corrections, domain.VocabularyCorrection{
			From:   fmt.Sprintf("错词%03d", i),
			To:     fmt.Sprintf("正词%03d", i),
			Source: "manual",
			Pinned: true,
		})
	}

	base := newFakeController(true)
	base.snap.Settings.Language = domain.LanguageChinese
	ctrl := &richVocabController{
		fakeController: base,
		words:          words,
		blocked: []domain.VocabularyWord{
			{Text: "NoiseWord", Card: domain.VocabCardRed, RejectedBy: "agent", PrevGroup: "learned"},
			{Text: "OldTerm", Card: domain.VocabCardRed, RejectedBy: "user", PrevGroup: "pinned"},
		},
		corrections: corrections,
	}

	opts := newTestOptions(base, PageScenes, nil)
	opts.Now = func() time.Time { return now }

	tt := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 1120, 1400)

	// 1. 3 Tabs with full counts (165 active terms, 203 corrections — NOT truncated at 100!)
	// Chip for Mypeless has 3 tags -> shows max 2 badges + "+1"
	waitFor(t, tt, "full vocab list and 3 tabs rendered", func() bool {
		return tt.HasText("热词词库") &&
			tt.HasText("纠错映射") &&
			tt.HasText("写作规则") &&
			tt.HasText("全部活跃 165") &&
			tt.HasText("203") &&
			tt.HasText("Mypeless") &&
			tt.HasText("+1") &&
			tt.HasText("×18") &&
			tt.HasText("≈2") &&
			tt.HasText("无标签 / 通用") &&
			!tt.HasText("未分类") &&
			tt.HasText("显示全部（共 165 个）")
	})

	// 2. Expanding all reveals term #160 (proving >150 terms are never truncated)
	syncClick(t, tt, "显示全部（共 165 个）")
	waitFor(t, tt, "term beyond 150 rendered", func() bool {
		return tt.HasText("AutoTerm160")
	})

	// 3. Tag filter ("开发") filters strictly to matching tag
	syncClick(t, tt, "开发")
	waitFor(t, tt, "tag filter shows only Dev terms", func() bool {
		return tt.HasText("purego") && !tt.HasText("×18") && !tt.HasText("AutoTerm160")
	})
	syncClick(t, tt, "全部标签")
	waitFor(t, tt, "tag filter cleared", func() bool { return tt.HasText("×18") })

	// 4. Source filter ("内置热词") filters to seed terms
	syncClick(t, tt, "内置热词")
	waitFor(t, tt, "seed source filter active", func() bool {
		return tt.HasText("Claude") && !tt.HasText("purego")
	})
	syncClick(t, tt, "全部来源")
	waitFor(t, tt, "all sources restored", func() bool { return tt.HasText("purego") })

	// 5. Click term -> open single lightweight detail bar -> multi-select preset + remove tag + custom comma tags -> UpdateWordTags
	syncClick(t, tt, "Mypeless")
	waitFor(t, tt, "word detail bar opened with readonly attribution metadata", func() bool {
		return tt.HasText("命中 18 次") && tt.HasText("来源 MacBook-Pro") && tt.HasText("保存标签")
	})
	syncClick(t, tt, "移除标签 macOS")
	syncClick(t, tt, "开发") // multi-select preset adds 开发 alongside 产品 + Mypeless
	syncClick(t, tt, "标签")
	tt.Type("语音,核心")
	syncClick(t, tt, "添加标签")
	syncClick(t, tt, "误识别别名")
	tt.Type(", mypeless-app")
	syncClick(t, tt, "保存标签")
	waitFor(t, tt, "UpdateWordTags invoked", func() bool {
		ctrl.mu.Lock()
		defer ctrl.mu.Unlock()
		if len(ctrl.tagCalls) != 1 {
			return false
		}
		call := ctrl.tagCalls[0]
		want := []string{"产品", "桌面", "开发", "语音", "核心"}
		return call.text == "Mypeless" && slices.Equal(call.tags, want) && slices.Contains(call.aliases, "mypeless-app")
	})

	// 6. Smart Add "错词新 -> 正词新" routes directly to AddCorrection
	syncClick(t, tt, "新热词")
	tt.Type("错词新 -> 正词新")
	syncClick(t, tt, "固定热词")
	waitFor(t, tt, "smart add routed to correction", func() bool {
		ctrl.mu.Lock()
		defer ctrl.mu.Unlock()
		return len(ctrl.addCalls) == 1 && ctrl.addCalls[0] == [2]string{"错词新", "正词新"} && tt.HasText("已加入纠错映射：错词新 → 正词新")
	})

	// 7. Blocked view shows clear attribution ("AI 整理屏蔽 · 原属自动学习" / "手动屏蔽 · 原属固定词表") and restores
	syncClick(t, tt, "已屏蔽 2")
	waitFor(t, tt, "blocked attribution visible", func() bool {
		return tt.HasText("AI 整理屏蔽 · 原属自动学习") && tt.HasText("手动屏蔽 · 原属固定词表")
	})
	syncClick(t, tt, "恢复 NoiseWord")
	waitFor(t, tt, "blocked word restored", func() bool {
		return !tt.HasText("NoiseWord") && tt.HasText("已屏蔽 1")
	})

	// 8. Switch to Tab 2 "纠错映射": shows 204 entries, supports add, inline edit (UpdateCorrection), delete (RemoveCorrection)
	syncClick(t, tt, "纠错映射")
	waitFor(t, tt, "corrections tab loaded", func() bool {
		return tt.HasText("共 204 条纠错映射") && tt.HasText("迈佩勒斯") && tt.HasText("派尔够")
	})

	// Inline edit "派尔够"
	syncClick(t, tt, "编辑 派尔够")
	waitFor(t, tt, "inline correction edit open", func() bool { return tt.HasText("保存") && tt.HasText("取消") })
	syncClick(t, tt, "改为 / 正词 派尔够")
	tt.Type("-go")
	syncClick(t, tt, "保存")
	waitFor(t, tt, "UpdateCorrection invoked", func() bool {
		ctrl.mu.Lock()
		defer ctrl.mu.Unlock()
		return len(ctrl.updateCalls) == 1 && ctrl.updateCalls[0][0] == "派尔够"
	})

	// Delete "迈佩勒斯"
	syncClick(t, tt, "删除 迈佩勒斯")
	waitFor(t, tt, "RemoveCorrection invoked", func() bool {
		ctrl.mu.Lock()
		defer ctrl.mu.Unlock()
		return len(ctrl.removeCalls) == 1 && ctrl.removeCalls[0] == "迈佩勒斯" && tt.HasText("共 203 条纠错映射")
	})

	assertNoReactiveBugs(t, tt)
}

func TestPhase2Phase3VisualScreenshots(t *testing.T) {
	dir := os.Getenv("MYPELESS_P2_SHOTS_DIR")
	if dir == "" {
		dir = t.TempDir()
	}

	cst := time.FixedZone("CST", 8*3600)
	now := time.Date(2026, 12, 30, 15, 0, 0, 0, cst)

	buildTester := func(dark bool, page Page) *mygoui.Tester {
		base := newFakeController(true)
		base.snap.Settings.Language = domain.LanguageChinese
		if dark {
			base.snap.Settings.Theme = domain.ThemeDark
		} else {
			base.snap.Settings.Theme = domain.ThemeLight
		}
		base.snap.Settings.ProfileMaintenance = domain.ProfileMaintenanceConfig{
			Enabled:      true,
			Interval:     "daily",
			ScheduleTime: "22:00",
		}
		base.snap.Settings.AgentCLI = domain.AgentCLIConfig{
			PriorityOrder: []string{"agy", "codex", "claude"},
		}
		base.history = []domain.HistoryEntry{
			{
				ID:            201,
				CreatedAt:     time.Date(2026, 12, 30, 6, 42, 0, 0, time.UTC),
				RawText:       "今天我们用迈佩勒斯把 Mac 端的词库热词归属和两百条纠错映射都做出来了",
				ProcessedText: "今天我们用 Mypeless 把 Mac 端的词库热词归属和 203 条纠错映射都做出来了。",
				Duration:      11 * time.Second,
				Provider:      domain.STTSGLangOmni,
				AppName:       "Cursor",
				AudioPath:     "/tmp/201.m4a",
				PolishStatus:  domain.PolishDone,
				LLMModel:      "gpt-5.4-mini",
				LLMCostUSD:    0.0008,
			},
			{
				ID:            202,
				CreatedAt:     time.Date(2026, 12, 29, 10, 15, 0, 0, time.UTC),
				RawText:       "请帮我检查一下今天的云端接口有没有超时",
				ProcessedText: "请帮我检查一下今天的云端接口有没有超时",
				Duration:      7 * time.Second,
				Provider:      domain.STTOMLX,
				AppName:       "Herdr",
				PolishStatus:  domain.PolishFailed,
				PolishMessage: domain.Message{Key: "history.polishReason.timeout"},
			},
			{
				ID:            203,
				CreatedAt:     time.Date(2026, 12, 26, 3, 20, 0, 0, time.UTC),
				RawText:       "我们下周二下午两点同步发布进度",
				ProcessedText: "Let's sync on the release progress next Tuesday at 2 PM.",
				Duration:      5 * time.Second,
				Provider:      domain.STTAppleSpeech,
				AppName:       "Slack",
				Mode:          domain.HotkeyTranslate,
				SceneID:       string(domain.SceneTranslation),
				PolishStatus:  domain.PolishDone,
				LLMModel:      "Qwen3-8B",
				LLMLocalFree:  true,
			},
		}

		words := []domain.VocabularyWord{
			{Text: "Mypeless", Pinned: true, Category: "产品", Count: 42, LastUsed: now.Add(-30 * time.Minute), DeviceID: "MacBook-Pro", Aliases: []string{"迈佩勒斯", "mypless"}},
			{Text: "sglang-omni", Pinned: true, Category: "开发", Count: 19, LastUsed: now.Add(-2 * time.Hour), Aliases: []string{"sglang"}},
			{Text: "purego", Pinned: true, Category: "开发", Count: 14},
			{Text: "Herdr", Pinned: true, Category: "产品", Count: 11},
			{Text: "Keychain", Pinned: true, Category: "开发", Count: 7},
			{Text: "OKR", Pinned: true, Category: "沟通", Count: 6},
			{Text: "CoreAudio", Count: 8, Category: "开发"},
			{Text: "Continuity", Count: 5, Category: "产品"},
			{Text: "MCP", Card: domain.VocabCardYellow, FlagContext: "接入 MCP 工具测试一下"},
			{Text: "oMLX", Card: domain.VocabCardYellow, FlagContext: "本地 oMLX 延迟测试"},
			{Text: "Claude", Seed: true},
			{Text: "Cursor", Seed: true},
		}
		for i := 1; i <= 140; i++ {
			words = append(words, domain.VocabularyWord{Text: fmt.Sprintf("Term%03d", i), Count: i % 5})
		}

		corrections := []domain.VocabularyCorrection{
			{From: "迈佩勒斯", To: "Mypeless", Source: "manual", Pinned: true, Count: 18},
			{From: "派尔够", To: "purego", Source: "manual", Pinned: true, Count: 7},
			{From: "赫德尔", To: "Herdr", Source: "learned", Count: 5},
			{From: "艾斯队列", To: "SQLite", Source: "manual", Pinned: true, Count: 9},
			{From: "思朗欧姆尼", To: "sglang-omni", Source: "learned", Count: 3},
		}
		for i := 1; i <= 198; i++ {
			corrections = append(corrections, domain.VocabularyCorrection{
				From:   fmt.Sprintf("口误词%03d", i),
				To:     fmt.Sprintf("规范词%03d", i),
				Source: "manual",
				Pinned: true,
			})
		}

		ctrl := &richVocabController{
			fakeController: base,
			words:          words,
			blocked: []domain.VocabularyWord{
				{Text: "呃那个", Card: domain.VocabCardRed, RejectedBy: "agent", PrevGroup: "learned"},
				{Text: "旧项目名", Card: domain.VocabCardRed, RejectedBy: "user", PrevGroup: "pinned"},
			},
			corrections: corrections,
		}

		presenter := overlay.NewAgentPresenter()
		agentSvc := &fakeAgentCLIService{
			runState: agentcli.RunState{Status: "idle", CanRevert: true},
			detection: agentcli.Detection{
				Active: &agentcli.DetectedAgent{Provider: "agy", Name: "Antigravity (agy)", Installed: true},
				Available: []agentcli.DetectedAgent{
					{Provider: "agy", Name: "Antigravity (agy)", Installed: true},
					{Provider: "codex", Name: "Codex (codex)", Installed: true},
				},
			},
			history: []agentcli.MaintenanceRecord{
				{
					ID:           "m1",
					Status:       "succeeded",
					Trigger:      "scheduled",
					FinishedAt:   now.Add(-17 * time.Hour),
					DurationMS:   14200,
					WordsAdded:   16,
					WordsRemoved: 1,
					RulesChanged: 3,
					ChangedFiles: []string{"vocabulary.md", "scenes/dev_agent.md"},
					Diffs: []agentcli.FileDiff{
						{Path: "vocabulary.md", Status: "modified", Added: 2, Removed: 1, Lines: []string{"+ - purego", "+ - sglang-omni", "- - 派尔够"}},
					},
				},
				{ID: "m2", Status: "succeeded", Trigger: "manual", FinishedAt: now.Add(-41 * time.Hour), DurationMS: 6400},
				{ID: "m3", Status: "cancelled", Trigger: "manual", FinishedAt: now.Add(-65 * time.Hour), DurationMS: 3200},
				{ID: "m4", Status: "failed", Trigger: "scheduled", FinishedAt: now.Add(-89 * time.Hour), Summary: "network timeout"},
			},
		}

		prof := &fakeProfileService{
			dir: "/Users/tester/.mypeless",
			summary: profile.Summary{
				Dir:             "/Users/tester/.mypeless",
				PolishActive:    true,
				GlobalPrompt:    "保留原意，修正口误与标点。",
				PinnedCount:     154,
				LearnedCount:    150,
				CorrectionCount: 203,
				SceneFiles:      []string{"dev.md", "chat.md", "email.md", "notes.md", "code.md", "social.md"},
			},
		}

		opts := newTestOptions(base, page, nil)
		opts.Now = func() time.Time { return now }
		opts.AgentCLI = agentSvc
		opts.Profile = prof
		opts.AgentPresenter = presenter
		opts.HistoryAudioPlayer = &fakeHistoryAudioPlayer{}
		opts.CLIExecutable = "/Applications/Mypeless.app/Contents/MacOS/Mypeless"

		if dark {
			return mygoui.NewTesterWith(NewMainView(ctrl, &i18n.Translator{}, opts), 1080, 820, mygoui.TesterOptions{Dark: true})
		}
		return mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 1080, 820)
	}

	// 1. AI Assistant Light & Dark
	for _, dark := range []bool{false, true} {
		tt := buildTester(dark, PageAgent)
		waitFor(t, tt, "agent shot ready", func() bool { return tt.HasText("接管范围") && tt.HasText("最近一次变动") })
		tt.Advance(150 * time.Millisecond)
		name := "01-agent-overview-light.png"
		if dark {
			name = "01-agent-overview-dark.png"
		}
		saveUITestPNG(t, tt, dir, name)
	}

	// 2. History with expanded word diff + inline correction form (Light & Dark)
	for _, dark := range []bool{false, true} {
		tt := buildTester(dark, PageHistory)
		waitFor(t, tt, "history shot ready", func() bool { return tt.HasText("今天") && tt.HasText("昨天") })
		syncClick(t, tt, "查看原始转写 201")
		syncClick(t, tt, "记为纠错 201")
		waitFor(t, tt, "history diff & correction form ready", func() bool { return tt.HasText("原始转写 · 改动对比") && tt.HasText("保存") })
		tt.Advance(150 * time.Millisecond)
		name := "02-history-diff-correction-light.png"
		if dark {
			name = "02-history-diff-correction-dark.png"
		}
		saveUITestPNG(t, tt, dir, name)
	}

	// 3. Vocabulary with attribution tags + opened detail editor (Light & Dark)
	for _, dark := range []bool{false, true} {
		tt := buildTester(dark, PageScenes)
		waitFor(t, tt, "vocab shot ready", func() bool { return tt.HasText("Mypeless") && tt.HasText("纠错映射") })
		syncClick(t, tt, "Mypeless")
		waitFor(t, tt, "vocab detail bar ready", func() bool { return tt.HasText("保存标签") && tt.HasText("命中 42 次") })
		tt.Advance(150 * time.Millisecond)
		name := "03-vocab-attribution-light.png"
		if dark {
			name = "03-vocab-attribution-dark.png"
		}
		saveUITestPNG(t, tt, dir, name)
	}

	// 4. Corrections Tab + Blocked attribution view (Light)
	{
		tt := buildTester(false, PageScenes)
		waitFor(t, tt, "vocab ready for tabs", func() bool { return tt.HasText("纠错映射") })
		syncClick(t, tt, "纠错映射")
		waitFor(t, tt, "corrections tab ready", func() bool { return tt.HasText("共 203 条纠错映射") && tt.HasText("迈佩勒斯") })
		tt.Advance(150 * time.Millisecond)
		saveUITestPNG(t, tt, dir, "04-vocab-corrections-light.png")

		syncClick(t, tt, "热词词库")
		syncClick(t, tt, "已屏蔽 2")
		waitFor(t, tt, "blocked attribution ready", func() bool { return tt.HasText("AI 整理屏蔽 · 原属自动学习") })
		tt.Advance(150 * time.Millisecond)
		saveUITestPNG(t, tt, dir, "05-vocab-blocked-light.png")
	}
}

func TestHomeHeaderNoDuplicateRecordButtonAndLocalizedShortcutPlaceholder(t *testing.T) {
	ctrl := newFakeController(true)
	ctrl.snap.Settings.Language = domain.LanguageChinese
	ctrl.snap.Settings.Hotkeys = domain.HotkeyConfig{
		Bindings: []domain.HotkeyBinding{
			{Mode: domain.HotkeyPTT, Modifiers: []domain.HotkeyModifier{domain.ModifierFn}, DoubleTap: true},
		},
	}

	tt := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, newTestOptions(ctrl, PageHome, nil)), 1080, 760)
	waitFor(t, tt, "home idle loaded", func() bool { return tt.HasText("开始录音") })
	if tt.HasText("开始试说") {
		t.Fatal("home idle header must not duplicate recording button with '开始试说'")
	}

	// While actively listening, the top bar shows the stop control.
	ctrl.mu.Lock()
	ctrl.snap.Capsule.Phase = domain.CapsuleListening
	ctrl.publishLocked(false)
	ctrl.mu.Unlock()
	waitFor(t, tt, "listening shows stop button in header", func() bool { return tt.HasText("停止录音") })

	ctrl.mu.Lock()
	ctrl.snap.Capsule.Phase = domain.CapsuleIdle
	ctrl.publishLocked(false)
	ctrl.mu.Unlock()
	waitFor(t, tt, "idle returns to start button", func() bool { return tt.HasText("开始录音") && !tt.HasText("停止录音") })

	// Navigate to System & Devices -> Shortcuts & Output where translate shortcut recorder has no binding.
	syncClick(t, tt, "系统与设备")
	waitFor(t, tt, "translate shortcut recorder visible", func() bool { return tt.HasText("听写并翻译快捷键") })
	if tt.HasText("Record Shortcut") {
		t.Fatal("Chinese UI must not show English 'Record Shortcut' placeholder on shortcut recorder")
	}
	if !tt.HasText("录制快捷键") {
		t.Fatal("Chinese UI must show localized '录制快捷键' placeholder on empty shortcut recorder")
	}
	assertNoReactiveBugs(t, tt)
}

func TestVocabPanelZeroNoiseWhenNoTags(t *testing.T) {
	base := newFakeController(true)
	base.snap.Settings.Language = domain.LanguageChinese
	ctrl := &richVocabController{
		fakeController: base,
		words: []domain.VocabularyWord{
			{Text: "Mypeless", Pinned: true, Count: 12},
			{Text: "PDF", Seed: true},
		},
	}
	tt := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, newTestOptions(base, PageScenes, nil)), 1040, 800)
	waitFor(t, tt, "untagged vocab rendered without tag filter noise", func() bool {
		return tt.HasText("Mypeless") &&
			tt.HasText("PDF") &&
			!tt.HasText("全部标签") &&
			!tt.HasText("无标签 / 通用") &&
			!tt.HasText("未分类")
	})
	assertNoReactiveBugs(t, tt)
}
