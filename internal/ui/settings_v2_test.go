package ui

import (
	"bytes"
	"context"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/style"
	mygoui "github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/agentcli"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/i18n"
	"github.com/ybbapp/mypeless/internal/pricing"
	"github.com/ybbapp/mypeless/internal/profile"
	"github.com/ybbapp/mypeless/internal/stt"
)

type fakeProfileService struct {
	mu          sync.Mutex
	dir         string
	summary     profile.Summary
	openCalls   int
	reloadCalls int
}

func usageTester(test *testing.T, theme domain.Theme) (*mygoui.Tester, *fakeController) {
	test.Helper()
	ctrl := newFakeController(true)
	ctrl.snap.Settings.Language = domain.LanguageChinese
	ctrl.snap.Settings.Theme = theme
	entry := &ctrl.history[0]
	entry.LLMFeature = domain.UsageFeaturePolish
	entry.LLMInputTokens, entry.LLMOutputTokens = 100, 24
	entry.LLMTokensPerSec, entry.LLMCostUSD = 48, 0.0000264
	opts := newTestOptions(ctrl, PageHistory, nil)
	initialRevision := ctrl.Snapshot().LibraryRevision
	opts.UsageSummary = func(ctx context.Context, now time.Time, limit int) (domain.UsageSummary, error) {
		data := domain.UsageSummary{TotalCalls30d: 128, LocalCalls: 94, TotalTokens: 1000000, LocalFreeTokens: 680000, CloudCacheTokens: 200000, AvgTokensPerSec: 42.5, AvgTTFTMS: 186, CacheHitRatio: 0.32, LocalFreeSavedUSD: 0.62, CacheSavings30dUSD: 0.44, TotalSavedUSD: 1.06, TodayCloudCostUSD: 0.51, TodayCostUSD: 0.51, WeekCostUSD: 0.74, MonthCostUSD: 0.91, ActiveDays7d: 6}
		for index, count := range []int64{24000, 0, 57500, 31600, 72000, 46500, 63400} {
			day := domain.DailyUsageBucket{Date: now.AddDate(0, 0, index-6).Format(time.DateOnly), TotalTokens: count, LocalFreeTokens: count * int64(index+2) / 10, CloudCacheTokens: count / 6}
			day.CloudTokens = count - day.LocalFreeTokens
			if count > 0 {
				day.Calls = 5
			}
			data.Daily = append(data.Daily, day)
		}
		data.TodayTokens = data.Daily[6].TotalTokens
		if ctrl.Snapshot().LibraryRevision != initialRevision {
			data.MonthCostUSD = 1.25
		}
		data.AvgDurationMS = 823
		for index, feature := range []domain.UsageFeature{domain.UsageFeaturePolish, domain.UsageFeatureLivePolish, domain.UsageFeatureTranslate, domain.UsageFeatureMaintenance} {
			data.ByFeature = append(data.ByFeature, domain.FeatureUsageSummary{Feature: feature, Calls: []int{54, 40, 27, 7}[index], InputTokens: []int64{430000, 250000, 220000, 100000}[index], AvgTokensPerSec: []float64{51.8, 48.2, 35.6, 29.4}[index], LocalFree: index == 1, CostUSD: []float64{0.07, 0, 0.28, 0.56}[index]})
		}
		data.Recent = []domain.UsageEvent{{CreatedAt: now, Feature: domain.UsageFeaturePolish, Model: "example-local", InputTokens: 810, CacheReadTokens: 40, OutputTokens: 30, DurationMS: 750, TokensPerSec: 40, LocalFree: true}}
		return data, nil
	}
	view := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 1040, 1050)
	waitFor(test, view, "usage summary", func() bool { return view.HasText("近 30 天 API 预估费用 $0.91") && view.HasText("Slack") })
	return view, ctrl
}

func TestHistoryUsage(test *testing.T) {
	view, ctrl := usageTester(test, domain.ThemeLight)
	if view.HasText("已为你省下") || view.HasText("缓存省") || view.HasText("Polish") || !slices.Contains(view.Texts(), "润色") {
		test.Fatal(view.Texts())
	}
	for _, text := range []string{"用量与费用", "累计 1.0M tokens · 128 次 AI 处理", "平均 42.5 tok/s · 首字 186 ms", "近 7 天 Token 趋势", "近 7 天活跃 6 天", "12/5", "12/6", "12/7", "12/8", "12/9", "12/10", "今天", "近 30 天 Token 构成", "本地免费 68%", "云端缓存 20%", "云端计费 12%", "今日费用", "今日 63.4k tok", "$0.5100", "$0.7400", "$0.9100", "42.5 tok/s", "缓存命中 32%", "极速响应", "听写润色", "实时流式润色", "翻译", "Agent 文档与笔记整理", "$0.0700", "$0.5600", "听写润色 · 124 tok · 48 tok/s · API 预估 $0.000026", "$1.00"} {
		if !view.HasText(text) {
			test.Fatal(text, view.Texts())
		}
	}
	if err := view.Click("每日云端费用上限"); err != nil {
		test.Fatal(err)
	}
	waitFor(test, view, "switch persisted", func() bool { return ctrl.Snapshot().Settings.CostSafety.DailyBudgetEnabled })
	for _, name := range []string{"每日预算", "$0.50", "最近 20 条消耗明细"} {
		if err := view.Click(name); err != nil {
			test.Fatalf("%s: %v", name, err)
		}
	}
	waitFor(test, view, "details and warning", func() bool {
		return view.HasText("example-local") && view.HasText("750 ms") && view.HasText("今日已达预算上限")
	})
	waitFor(test, view, "budget persisted", func() bool {
		cfg := ctrl.Snapshot().Settings.CostSafety
		return cfg.DailyBudgetEnabled && cfg.DailyBudgetUSD == 0.5
	})
	assertNoReactiveBugs(test, view)
}

func TestHistoryUsageInteractions(test *testing.T) {
	view, ctrl := usageTester(test, domain.ThemeLight)
	click := func(name string) {
		test.Helper()
		if err := view.Click(name); err != nil {
			test.Fatal(err)
		}
	}
	click("收起")
	if !view.HasText("近 30 天 $0.91 · 1.0M tok · 42.5 tok/s") || view.HasText("每日预算") {
		test.Fatal(view.Texts())
	}
	click("展开")
	click("搜索历史记录...")
	view.Type("middleware")
	waitFor(test, view, "compact search results", func() bool { return view.HasText("展开") && !view.HasText("Slack") && view.HasText("代码注释") })
	ctrl.mu.Lock()
	ctrl.publishLocked(true)
	ctrl.updateSettingsErr = context.Canceled
	ctrl.mu.Unlock()
	waitFor(test, view, "refreshed cost", func() bool { return view.HasText("近 30 天 $1.25") })
	view.Key(0, mygoui.KeyEscape)
	waitFor(test, view, "expanded", func() bool { return view.HasText("近 30 天 API 预估费用 $1.25") })
	click("每日预算")
	click("$2.00")
	waitFor(test, view, "budget rollback", func() bool { return view.HasText("设置保存失败") && view.HasText("$1.00") })
	click("设置")
	click("AI 配置")
	if view.HasText("用量与费用") || view.HasText("每日云端费用上限") {
		test.Fatal(view.Texts())
	}
	assertNoReactiveBugs(test, view)
}

func (f *fakeProfileService) Dir() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.dir
}

func (f *fakeProfileService) OpenDir() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.openCalls++
	return nil
}

func (f *fakeProfileService) Summary() profile.Summary {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.summary
}

func (f *fakeProfileService) Reload() (profile.Summary, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reloadCalls++
	return f.summary, nil
}

func (f *fakeProfileService) AgentMaintenancePrompt(lang domain.Language) string {
	return profile.AgentMaintenancePrompt(lang)
}

func (f *fakeProfileService) MaintenanceStamp() (profile.MaintenanceStamp, error) {
	return profile.MaintenanceStamp{}, nil
}

func (f *fakeProfileService) RecordMaintenance(time.Time, string) error { return nil }

func (f *fakeProfileService) RecordAgentPreference(string) error { return nil }

type fakeAgentCLIService struct {
	detectFn        func(domain.AgentCLIConfig) agentcli.Detection
	mu              sync.Mutex
	detection       agentcli.Detection
	launchRes       agentcli.LaunchResult
	runFallbackCopy bool
	runBusy         bool
	runState        agentcli.RunState
	history         []agentcli.MaintenanceRecord
	subs            map[chan agentcli.RunState]struct{}
	activeOnDone    func(agentcli.RunState)
	detectCalls     []domain.AgentCLIConfig
	launchCalls     []struct {
		cfg domain.AgentCLIConfig
		req agentcli.LaunchRequest
	}
	runInAppCalls []struct {
		cfg domain.AgentCLIConfig
		req agentcli.LaunchRequest
	}
	cancelCalls int
}

func (f *fakeAgentCLIService) Detect(cfg domain.AgentCLIConfig) agentcli.Detection {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.detectCalls = append(f.detectCalls, cfg)
	if f.detectFn != nil {
		return f.detectFn(cfg)
	}
	return f.detection
}

func agentCardTester(test *testing.T, theme domain.Theme) (*mygoui.Tester, *appState) {
	test.Helper()
	ctrl := newFakeController(true)
	ctrl.snap.Settings.Language = domain.LanguageChinese
	ctrl.snap.Settings.Theme = theme
	opts := newTestOptions(ctrl, PageSettings, nil)
	opts.CLIExecutable = "/Applications/Mypeless.app/Contents/MacOS/Mypeless"
	opts.DiagnosticReport = func(context.Context, domain.Language) string { return "report" }
	opts.AgentCLI = &fakeAgentCLIService{detectFn: func(cfg domain.AgentCLIConfig) agentcli.Detection {
		var det agentcli.Detection
		for _, provider := range agentcli.NormalizePriorityOrder(cfg.PriorityOrder) {
			agent := agentcli.DetectedAgent{Provider: provider, Name: agentCLIProviderShortName(provider)}
			switch provider {
			case "agy", "codex", "pi":
				agent.Installed = true
				agent.Path = "/opt/homebrew/bin/" + provider
				det.Available = append(det.Available, agent)
				if det.Active == nil || cfg.Provider == provider {
					det.Active = &agent
				}
			default:
				det.NotInstalled = append(det.NotInstalled, agent)
			}
		}
		return det
	}}
	var state *appState
	view := mygoui.NewTester(func() {
		state = newAppState(ctrl, &i18n.Translator{}, opts, mygoui.Current())
		applyWindowTheme(mygoui.Current(), theme)
		mygoui.Column().Style(style.Padding(16), style.Background(style.Palette.Background), style.Height(style.Fill)).Children(func() { renderSettingsAgentCLICard(state, domain.LanguageChinese) })
	}, 740, 642)
	test.Cleanup(state.cancel)
	waitFor(test, view, "available agents", func() bool {
		return view.HasText("已检测到可用") && view.HasText("3 个可用") && view.HasText("Antigravity → Codex → Pi") && !view.HasText("支持但未安装") && !view.HasText("Claude Code (claude)") && !view.HasText("Gemini CLI")
	})
	return view, state
}

func TestAgentDiagnostics(t *testing.T) {
	ctrl := newFakeController(true)
	ctrl.snap.Settings.Language = domain.LanguageChinese
	ctrl.snap.Settings.PolishInstructions = "private instructions"
	var copied []string
	opts := newTestOptions(ctrl, PageSettings, &copied)
	opts.CLIExecutable = "/Applications/Jo's Apps/Mypeless.app/Contents/MacOS/Mypeless"
	opts.DiagnosticReport = func(context.Context, domain.Language) string { return "report" }
	svc := &fakeAgentCLIService{launchRes: agentcli.LaunchResult{Launched: true, AgentProvider: "codex"}}
	opts.AgentCLI = svc
	view := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 980, 2200)
	if err := view.Click("AI 配置"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, view, "diagnostics available", func() bool { return view.HasText("让 AI 检查配置") })
	if err := view.Click("复制脱敏报告"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, view, "only the report was copied", func() bool { return len(copied) == 1 && copied[0] == "report" })
	copied = nil
	if err := view.Click("复制排查指令"); err != nil {
		t.Fatal(err)
	}
	if len(copied) != 1 {
		t.Fatal(copied)
	}
	for _, command := range []string{"doctor --json", "schema --json", "config show --json"} {
		if !strings.Contains(copied[0], agentcli.ShellQuote(opts.CLIExecutable)+" "+command) {
			t.Fatal(copied)
		}
	}
	if strings.Contains(copied[0], "private instructions") || !strings.Contains(copied[0], "--dry-run") {
		t.Fatal(copied)
	}
	if err := view.Click("让 AI 检查配置"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, view, "launch diagnostics only", func() bool {
		svc.mu.Lock()
		defer svc.mu.Unlock()
		return len(svc.launchCalls) == 1 && svc.launchCalls[0].req.Source == agentcli.SourceDiagnosis && svc.launchCalls[0].req.WorkDir == "" && svc.launchCalls[0].req.Prompt == copied[0]
	})
	svc.mu.Lock()
	svc.runState.Source = agentcli.SourceDiagnosis
	svc.mu.Unlock()
	svc.emitProgress("diagnostic-ready")
	waitFor(t, view, "console at diagnostic action", func() bool { return view.HasText("diagnostic-ready") && view.HasText("停止") })
	assertNoReactiveBugs(t, view)
}

func TestAgentCardPriority(t *testing.T) {
	view, state := agentCardTester(t, domain.ThemeLight)
	click := func(label string) {
		t.Helper()
		if err := view.Click(label); err != nil {
			t.Fatal(err)
		}
	}
	click("↑ codex")
	waitFor(t, view, "move up", func() bool { return view.HasText("Codex → Antigravity → Pi") })
	cfg := state.settingsDraft.Peek().AgentCLI
	if cfg.Provider != "" || cfg.PriorityOrder[0] != "codex" || !state.settingsDirty.Peek() {
		t.Fatal(cfg)
	}
	click("↓ agy")
	waitFor(t, view, "move down", func() bool { return view.HasText("Codex → Pi → Antigravity") })
	click("Pi (pi)")
	waitFor(t, view, "lock", func() bool {
		return state.settingsDraft.Peek().AgentCLI.Provider == "pi" && view.HasText("将使用 Pi (pi)")
	})
	click("✦ 自动按优先级（推荐）")
	waitFor(t, view, "auto", func() bool {
		return state.settingsDraft.Peek().AgentCLI.Provider == "auto" && view.HasText("将使用 Codex (codex)")
	})
	click("自动回退")
	waitFor(t, view, "disable fallback", func() bool { return !state.settingsDraft.Peek().AgentCLI.AutoFallback() })
	assertNoReactiveBugs(t, view)
}

func TestAgentCardScreenshots(t *testing.T) {
	if os.Getenv("MYPELESS_UI_SHOTS") != "1" {
		t.Skip("MYPELESS_UI_SHOTS=1")
	}
	const dir = "/tmp/mypeless-ui-shots"
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	for _, theme := range []domain.Theme{domain.ThemeDark, domain.ThemeLight} {
		view, _ := agentCardTester(t, theme)
		view.Advance(150 * time.Millisecond)
		assertNoReactiveBugs(t, view)
		var buf bytes.Buffer
		if err := png.Encode(&buf, view.Image()); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "agent-cli-"+string(theme)+".png"), buf.Bytes(), 0644); err != nil {
			t.Fatal(err)
		}
	}
}

func (f *fakeAgentCLIService) Launch(_ context.Context, cfg domain.AgentCLIConfig, req agentcli.LaunchRequest) agentcli.LaunchResult {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.launchCalls = append(f.launchCalls, struct {
		cfg domain.AgentCLIConfig
		req agentcli.LaunchRequest
	}{cfg: cfg, req: req})
	return f.launchRes
}

func (f *fakeAgentCLIService) RunInApp(_ context.Context, cfg domain.AgentCLIConfig, req agentcli.LaunchRequest, onDone func(agentcli.RunState)) (started, fallbackCopy bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.runInAppCalls = append(f.runInAppCalls, struct {
		cfg domain.AgentCLIConfig
		req agentcli.LaunchRequest
	}{cfg: cfg, req: req})
	if f.runFallbackCopy {
		return false, true
	}
	if f.runBusy {
		return false, false
	}
	f.activeOnDone = onDone
	agentProvider, agentName := "pi", "Pi (pi)"
	if f.detection.Active != nil {
		agentProvider = f.detection.Active.Provider
		agentName = f.detection.Active.Name
	}
	f.runState = agentcli.RunState{
		Status:        "running",
		Trigger:       "manual",
		Source:        req.Source,
		Stage:         "starting",
		AgentProvider: agentProvider,
		AgentName:     agentName,
		StartedAt:     time.Date(2026, 12, 11, 14, 44, 0, 0, time.UTC),
	}
	f.publishRunLocked()
	return true, false
}

func (f *fakeAgentCLIService) CancelRun() {
	f.mu.Lock()
	f.cancelCalls++
	onDone := f.activeOnDone
	f.activeOnDone = nil
	f.runState.Status = "cancelled"
	f.runState.Stage = "cancelled"
	f.runState.FinishedAt = time.Date(2026, 12, 11, 14, 44, 30, 0, time.UTC)
	final := f.runState
	f.publishRunLocked()
	f.mu.Unlock()
	if onDone != nil {
		go onDone(final)
	}
}

func (f *fakeAgentCLIService) RunState() agentcli.RunState {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.runState.Status == "" {
		return agentcli.RunState{Status: "idle"}
	}
	return f.runState
}

func (f *fakeAgentCLIService) SubscribeRun(ctx context.Context) <-chan agentcli.RunState {
	ch := make(chan agentcli.RunState, 8)
	f.mu.Lock()
	if f.subs == nil {
		f.subs = make(map[chan agentcli.RunState]struct{})
	}
	f.subs[ch] = struct{}{}
	cur := f.runState
	if cur.Status == "" {
		cur.Status = "idle"
	}
	ch <- cur
	f.mu.Unlock()
	go func() {
		<-ctx.Done()
		f.mu.Lock()
		delete(f.subs, ch)
		close(ch)
		f.mu.Unlock()
	}()
	return ch
}

func (f *fakeAgentCLIService) PricingStatus(context.Context, string) (pricing.CatalogStatus, error) {
	return pricing.CatalogStatus{ModelCount: 2}, nil
}
func (f *fakeAgentCLIService) RefreshPricing(_ context.Context, url string) (pricing.CatalogStatus, error) {
	if url != "https://example.invalid/prices" {
		return pricing.CatalogStatus{}, context.Canceled
	}
	return pricing.CatalogStatus{ModelCount: 1820}, nil
}

func (f *fakeAgentCLIService) MaintenanceHistory() []agentcli.MaintenanceRecord {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.history)
}

func (f *fakeAgentCLIService) publishRunLocked() {
	st := f.runState
	st.LogLines = slices.Clone(st.LogLines)
	st.ChangedFiles = slices.Clone(st.ChangedFiles)
	for ch := range f.subs {
		select {
		case ch <- st:
		default:
			select {
			case <-ch:
			default:
			}
			ch <- st
		}
	}
}

func (f *fakeAgentCLIService) emitProgress(lastLine string, logs ...string) {
	f.mu.Lock()
	f.runState.Status = "running"
	f.runState.Stage = "running"
	f.runState.LastLine = lastLine
	f.runState.LogLines = append(slices.Clone(logs), lastLine)
	f.publishRunLocked()
	f.mu.Unlock()
}

func (f *fakeAgentCLIService) completeRun(final agentcli.RunState, rec agentcli.MaintenanceRecord) {
	f.mu.Lock()
	f.runState = final
	f.history = append([]agentcli.MaintenanceRecord{rec}, f.history...)
	onDone := f.activeOnDone
	f.activeOnDone = nil
	f.publishRunLocked()
	f.mu.Unlock()
	if onDone != nil {
		go onDone(final)
	}
}

func TestSettingsV2FourTabsLayoutAndCrossNavigation(t *testing.T) {
	ctrl := newFakeController(true)
	ctrl.snap.Settings.Language = domain.LanguageChinese
	ctrl.snap.Settings.AutoPolish = true
	ctrl.snap.Settings.STT = domain.STTConfig{
		Provider: domain.STTOMLX,
		OMLXMode: "managed",
		Model:    "Qwen3-ASR-1.7B-4bit",
	}
	ctrl.snap.Settings.LLM = domain.LLMConfig{
		Provider: "deepseek",
		BaseURL:  "https://api.deepseek.com/v1",
		Model:    "deepseek-chat",
	}

	mc := stt.OMLXManagedConfig{Port: 18765, APIKey: "k-1234", ModelDir: "/Users/tester/.omlx/models", IdleTimeoutSeconds: 60, AutoStart: true}
	omlx := &fakeOMLXService{
		managedCfg: mc,
		status: stt.OMLXStatus{
			SupportedPlatform: true,
			Installed:         true,
			CLIPath:           "/Applications/oMLX.app/Contents/MacOS/omlx-cli",
			ManagedRunning:    true,
			ManagedPID:        10001,
			ManagedBaseURL:    "http://127.0.0.1:18765/v1",
			ManagedConfig:     mc,
			Running:           true,
			BaseURL:           "http://127.0.0.1:18765/v1",
			STTModels: []stt.OMLXModelInfo{
				{ID: "Qwen3-ASR-1.7B-4bit", ModelType: "audio_stt", Loaded: true, SizeBytes: 1610612736},
			},
			AllModels: []stt.OMLXModelInfo{
				{ID: "Qwen3-ASR-1.7B-4bit", ModelType: "audio_stt", Loaded: true, SizeBytes: 1610612736},
				{ID: "Qwen3.5-4B-MLX-4bit", ModelType: "llm", Loaded: false, SizeBytes: 2684354560},
			},
		},
	}
	prof := &fakeProfileService{
		dir: "/Users/tester/.mypeless",
		summary: profile.Summary{
			Dir:             "/Users/tester/.mypeless",
			PolishActive:    true,
			PolishRuleLines: 4,
			PinnedCount:     3,
			CorrectionCount: 2,
			LearnedCount:    5,
			SceneFiles:      []string{"email.md", "code_comment.md"},
		},
	}
	agentSvc := &fakeAgentCLIService{
		detection: agentcli.Detection{
			Active: &agentcli.DetectedAgent{Provider: "pi", Name: "Pi (pi)", Path: "/opt/homebrew/bin/pi", Installed: true},
		},
		launchRes: agentcli.LaunchResult{Launched: true, AgentProvider: "pi", Terminal: "herdr"},
	}

	var clip []string
	opts := newTestOptions(ctrl, PageSettings, &clip)
	opts.OMLX = omlx
	opts.Profile = prof
	opts.AgentCLI = agentSvc

	tt := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 1060, 2200)

	// 1. Tab 0 shows all 4 new tab titles, Speech-to-Text, AI Polish behavior, and Markdown Rules & Vocabulary summary.
	waitFor(t, tt, "Tab 0 v2 cards ready", func() bool {
		return tt.HasText("语音识别") &&
			tt.HasText("AI 配置") &&
			tt.HasText("按键与权限") &&
			tt.HasText("iCloud 同步") &&
			tt.HasText("语音转文字") &&
			tt.HasText("● 本地 AI 就绪 :18765") &&
			tt.HasText("DeepSeek · deepseek-chat") &&
			tt.HasText("更换 / 配置 →") &&
			tt.HasText("规则与词库") &&
			tt.HasText("润色规则已生效 · 固定 3 词 · 纠错 2 条 · 候选 5 词 · 2 个场景") &&
			tt.HasText("启动 Agent 维护")
	})

	// Copy maintenance prompt & Reload on Tab 0.
	if err := tt.Click("复制指令"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "maintenance prompt copied", func() bool {
		return len(clip) > 0 && strings.Contains(clip[len(clip)-1], "AGENTS.md")
	})
	if err := tt.Click("重载"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "profile reloaded", func() bool {
		prof.mu.Lock()
		defer prof.mu.Unlock()
		return prof.reloadCalls == 1
	})

	// 2. Click "更换 / 配置 →" -> jumps to Tab 1 AI Config.
	if err := tt.Click("更换 / 配置 →"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "Tab 1 AI Config ready", func() bool {
		return tt.HasText("本地 AI 引擎 · oMLX") &&
			tt.HasText("语音模型（STT）") &&
			tt.HasText("对话 / 润色模型（LLM）") &&
			tt.HasText("Qwen3.5-4B-MLX-4bit") &&
			tt.HasText("设为润色") &&
			tt.HasText("润色模型服务") &&
			tt.HasText("本地 Agent CLI") &&
			tt.HasText("将使用 Pi (pi)") &&
			tt.HasText("▸ 云端语音识别密钥")
	})

	// Verify oMLX is the first LLM preset and does not need Base URL or API key.
	presets := llmProviderPresets(domain.LanguageChinese)
	if len(presets) == 0 || presets[0].ID != "omlx" || presets[0].Label != "oMLX（本地 AI）" {
		t.Fatalf("expected oMLX as first LLM preset, got %+v", presets)
	}
	if llmPresetNeedsBaseURL("omlx") || llmPresetNeedsAPIKey("omlx") {
		t.Fatalf("expected oMLX LLM preset to require neither BaseURL nor APIKey")
	}

	// 3. Click "设为润色" on Qwen3.5-4B-MLX-4bit -> sets LLM to omlx + Qwen3.5-4B-MLX-4bit, shows oMLX LLM tip, hides API Key.
	if err := tt.Click("Use LLM Qwen3.5-4B-MLX-4bit"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "oMLX polish model applied and synced to Card 2", func() bool {
		saved := ctrl.Snapshot().Settings.LLM
		return saved.Provider == "omlx" &&
			saved.Model == "Qwen3.5-4B-MLX-4bit" &&
			tt.HasText("✓ 润色中") &&
			tt.HasText("实测建议 ≥ 4B 本地模型") &&
			!tt.HasText("Save LLM Key")
	})

	// 4. Switch back to Tab 0 -> Current polish service reflects oMLX（本地 AI）· Qwen3.5-4B-MLX-4bit.
	if err := tt.Click("语音识别"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "Tab 0 reflects oMLX polish service", func() bool {
		return tt.HasText("oMLX（本地 AI）· Qwen3.5-4B-MLX-4bit")
	})
	assertNoReactiveBugs(t, tt)
}

func TestSettingsV2SenseVoiceLocalLLMPitfallWarning(t *testing.T) {
	ctrl := newFakeController(true)
	ctrl.snap.Settings.Language = domain.LanguageChinese
	ctrl.snap.Settings.AutoPolish = true
	ctrl.snap.Settings.STT = domain.STTConfig{
		Provider: domain.STTOMLX,
		OMLXMode: "managed",
		Model:    "Qwen3-ASR-1.7B-4bit",
	}
	ctrl.snap.Settings.LLM = domain.LLMConfig{
		Provider: "omlx",
		Model:    "Qwen3.5-4B-MLX-4bit",
	}

	mc := stt.OMLXManagedConfig{Port: 18765, ModelDir: "/Users/tester/.omlx/models", IdleTimeoutSeconds: 60, AutoStart: true}
	omlx := &fakeOMLXService{
		managedCfg: mc,
		status: stt.OMLXStatus{
			SupportedPlatform: true,
			Installed:         true,
			CLIPath:           "/Applications/oMLX.app/Contents/MacOS/omlx-cli",
			ManagedRunning:    true,
			ManagedBaseURL:    "http://127.0.0.1:18765/v1",
			ManagedConfig:     mc,
			Running:           true,
			STTModels: []stt.OMLXModelInfo{
				{ID: "Qwen3-ASR-1.7B-4bit", ModelType: "audio_stt"},
				{ID: "SenseVoiceSmall", ModelType: "audio_stt"},
			},
		},
	}

	opts := newTestOptions(ctrl, PageSettings, nil)
	opts.OMLX = omlx
	tt := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 1040, 1800)

	// Not shown when using Qwen3-ASR 1.7B.
	waitFor(t, tt, "tab 0 loaded without SenseVoice warning", func() bool {
		return tt.HasText("Qwen3-ASR 1.7B") && tt.HasText("oMLX（本地 AI）· Qwen3.5-4B-MLX-4bit")
	})
	if tt.HasText("SenseVoiceSmall 不自带标点，本地小模型润色易漂移或代答") {
		t.Fatalf("expected SenseVoice warning to be hidden when using Qwen3-ASR 1.7B")
	}

	// No "使用" button on installed rows; click the SenseVoiceSmall row directly -> pitfall warning appears immediately.
	if tt.HasExactText("使用") {
		t.Fatalf("expected no '使用' button on installed oMLX speech cards")
	}
	if err := tt.Click("SenseVoiceSmall"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "SenseVoice + local oMLX pitfall warning shown", func() bool {
		return tt.HasText("SenseVoiceSmall 不自带标点，本地小模型润色易漂移或代答")
	})

	// Switch LLM to cloud DeepSeek -> pitfall warning disappears.
	ctrl.mu.Lock()
	ctrl.snap.Settings.LLM = domain.LLMConfig{Provider: "deepseek", BaseURL: "https://api.deepseek.com/v1", Model: "deepseek-chat"}
	ctrl.publishLocked(false)
	ctrl.mu.Unlock()
	waitFor(t, tt, "warning disappears with cloud LLM", func() bool {
		return tt.HasText("DeepSeek · deepseek-chat") && !tt.HasText("SenseVoiceSmall 不自带标点，本地小模型润色易漂移或代答")
	})
	assertNoReactiveBugs(t, tt)
}

func TestSettingsV2AgentCLIZeroErrorAndGracefulFallback(t *testing.T) {
	// Case 1: No local Agent CLI installed -> neutral status, Launch Agent Maintenance gracefully copies prompt + opens dir.
	{
		ctrl := newFakeController(true)
		ctrl.snap.Settings.Language = domain.LanguageChinese
		prof := &fakeProfileService{
			dir: "/Users/tester/.mypeless",
			summary: profile.Summary{
				Dir:          "/Users/tester/.mypeless",
				PolishActive: true,
			},
		}
		agentSvc := &fakeAgentCLIService{
			detection:       agentcli.Detection{Active: nil},
			launchRes:       agentcli.LaunchResult{Launched: false, FallbackCopy: true, Reason: "not_installed"},
			runFallbackCopy: true,
		}
		var clip []string
		var clipMu sync.Mutex
		opts := newTestOptions(ctrl, PageSettings, nil)
		opts.Profile = prof
		opts.AgentCLI = agentSvc
		opts.ClipboardWriter = func(s string) {
			clipMu.Lock()
			clip = append(clip, s)
			clipMu.Unlock()
		}
		tt := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 1040, 1800)

		waitFor(t, tt, "launch agent maintenance button ready", func() bool {
			return tt.HasText("启动 Agent 维护")
		})
		if err := tt.Click("启动 Agent 维护"); err != nil {
			t.Fatal(err)
		}
		waitFor(t, tt, "graceful fallback copy + open dir + neutral toast", func() bool {
			clipMu.Lock()
			copied := len(clip) > 0 && strings.Contains(clip[len(clip)-1], "AGENTS.md")
			clipMu.Unlock()
			prof.mu.Lock()
			opened := prof.openCalls == 1
			prof.mu.Unlock()
			return copied && opened && tt.HasText("本地 Agent CLI 不可用，已复制维护指令并打开目录。")
		})

		// Switch to Tab 1 -> neutral "未检测到" badge, never an error.
		if err := tt.Click("AI 配置"); err != nil {
			t.Fatal(err)
		}
		waitFor(t, tt, "agent CLI shows neutral not detected", func() bool {
			return tt.HasText("本地 Agent CLI") && tt.HasText("未检测到可用") && tt.HasText("这台 Mac 还没有可用的 Agent") && !tt.HasText("支持但未安装")
		})
		assertNoReactiveBugs(t, tt)
	}

	// Case 2: Configured Agent CLI was uninstalled (MissingConfigured: true) -> gentle notice, never error; Test Launch copies prompt.
	{
		ctrl := newFakeController(true)
		ctrl.snap.Settings.Language = domain.LanguageChinese
		ctrl.snap.Settings.AgentCLI = domain.AgentCLIConfig{Provider: "pi", Terminal: "herdr"}
		agentSvc := &fakeAgentCLIService{
			detection: agentcli.Detection{
				Active:             nil,
				MissingConfigured:  true,
				ConfiguredProvider: "pi",
			},
			launchRes: agentcli.LaunchResult{Launched: false, FallbackCopy: true, Reason: "not_installed"},
		}
		var clip []string
		var clipMu sync.Mutex
		opts := newTestOptions(ctrl, PageSettings, nil)
		opts.AgentCLI = agentSvc
		opts.ClipboardWriter = func(s string) {
			clipMu.Lock()
			clip = append(clip, s)
			clipMu.Unlock()
		}
		tt := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 1040, 1800)

		if err := tt.Click("AI 配置"); err != nil {
			t.Fatal(err)
		}
		waitFor(t, tt, "missing configured shows gentle fallback notice", func() bool {
			return tt.HasText("已选工具未检测到（将自动复制指令）")
		})
		if err := tt.Click("测试启动"); err != nil {
			t.Fatal(err)
		}
		waitFor(t, tt, "test launch falls back to copy with gentle toast", func() bool {
			clipMu.Lock()
			copied := len(clip) > 0 && strings.Contains(clip[len(clip)-1], "Mypeless")
			clipMu.Unlock()
			return copied && tt.HasText("本地 Agent CLI 不可用，已复制指令到剪贴板。")
		})
		assertNoReactiveBugs(t, tt)
	}

	// Case 3: AgentCLI == nil -> Launch Agent Maintenance still copies prompt & opens dir gracefully.
	{
		ctrl := newFakeController(true)
		ctrl.snap.Settings.Language = domain.LanguageEnglish
		prof := &fakeProfileService{dir: "/Users/tester/.mypeless", summary: profile.Summary{Dir: "/Users/tester/.mypeless"}}
		var clip []string
		var clipMu sync.Mutex
		opts := newTestOptions(ctrl, PageSettings, nil)
		opts.Profile = prof
		opts.AgentCLI = nil
		opts.ClipboardWriter = func(s string) {
			clipMu.Lock()
			clip = append(clip, s)
			clipMu.Unlock()
		}
		tt := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 1040, 1800)
		waitFor(t, tt, "english launch agent button", func() bool {
			return tt.HasText("Launch Agent Maintenance")
		})
		if err := tt.Click("Launch Agent Maintenance"); err != nil {
			t.Fatal(err)
		}
		waitFor(t, tt, "nil agent service falls back gracefully", func() bool {
			clipMu.Lock()
			copied := len(clip) > 0 && strings.Contains(clip[len(clip)-1], "AGENTS.md")
			clipMu.Unlock()
			prof.mu.Lock()
			opened := prof.openCalls == 1
			prof.mu.Unlock()
			return copied && opened && tt.HasText("Local Agent CLI unavailable. Copied maintenance prompt and opened folder.")
		})
		assertNoReactiveBugs(t, tt)
	}
}

func TestSettingsV2PricingSource(t *testing.T) {
	ctrl := newFakeController(true)
	ctrl.snap.Settings.Language = domain.LanguageChinese
	opts := newTestOptions(ctrl, PageSettings, nil)
	opts.AgentCLI = &fakeAgentCLIService{}
	tt := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 1060, 2200)
	for _, label := range []string{"AI 配置", "Agent CLI 高级参数"} {
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
	}
	waitFor(t, tt, "price status", func() bool { return tt.HasText("已缓存 2 个模型价格") })
	if err := tt.Click("价格数据源"); err != nil {
		t.Fatal(err)
	}
	tt.Type("https://example.invalid/prices")
	if err := tt.Click("刷新价格表"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "prices refreshed", func() bool { return tt.HasText("已缓存 1820 个模型价格") })
	if err := tt.Click("Save Settings"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "price source persisted", func() bool {
		return ctrl.Snapshot().Settings.AgentCLI.PricingSourceURL == "https://example.invalid/prices"
	})
	assertNoReactiveBugs(t, tt)
}

func consoleFixture() agentcli.RunState {
	return agentcli.RunState{Status: "running", StartedAt: time.Now().Add(-8 * time.Second), AgentName: "Codex (codex)", AgentProvider: "codex", CommandLine: "$ codex exec --no-daemon --json <prompt>", Logs: []agentcli.LogEntry{
		{Kind: agentcli.LogKindSystem, Text: "Starting Antigravity (agy) · ~/.mypeless"},
		{Kind: agentcli.LogKindError, Text: "agy: start failed"},
		{Kind: agentcli.LogKindFallback, Text: "agy → codex"},
		{Kind: agentcli.LogKindCommand, Text: "codex exec --no-daemon --json <prompt>"},
		{Kind: agentcli.LogKindSystem, Text: "Session started"},
		{Kind: agentcli.LogKindTool, Text: "Read polish.md"},
		{Kind: agentcli.LogKindThinking, Text: "检查近期听写记录，合并重复的词条。"},
		{Kind: agentcli.LogKindCommand, Text: "wc -l vocabulary.md"},
		{Kind: agentcli.LogKindOutput, Text: "  42 vocabulary.md"},
		{Kind: agentcli.LogKindTool, Text: "update vocabulary.md"},
	}}
}

func TestAgentConsoleScreenshots(t *testing.T) {
	if os.Getenv("MYPELESS_UI_SHOTS") != "1" {
		t.Skip("MYPELESS_UI_SHOTS=1")
	}
	const dir = "/tmp/mypeless-ui-shots"
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	for _, theme := range []domain.Theme{domain.ThemeDark, domain.ThemeLight} {
		ctrl := newFakeController(true)
		ctrl.snap.Settings.Theme = theme
		ctrl.snap.Settings.Language = domain.LanguageChinese
		opts := newTestOptions(ctrl, PageSettings, nil)
		var state *appState
		view := mygoui.NewTester(func() {
			state = newAppState(ctrl, &i18n.Translator{}, opts, mygoui.Current())
			applyWindowTheme(mygoui.Current(), theme)
			fixture := consoleFixture()
			mygoui.Column().Style(style.Padding(16), style.Background(style.Palette.Background), style.Height(style.Fill)).Children(func() {
				mygoui.Column().Style(cardStyle, style.Gap(12)).Children(func() {
					mygoui.Text("规则与词库").Style(sectionTitleStyle)
					renderAgentConsole(state, domain.LanguageChinese, mygoui.NewSignal(&fixture), mygoui.NewSignal(true), mygoui.NewSignal(false))
				})
			})
		}, 780, 368)
		t.Cleanup(state.cancel)
		view.Advance(200 * time.Millisecond)
		assertNoReactiveBugs(t, view)
		var buf bytes.Buffer
		if err := png.Encode(&buf, view.Image()); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "agent-console-"+string(theme)+".png"), buf.Bytes(), 0644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestSettingsV2AgentInAppProgressCancelAndHistory(t *testing.T) {
	ctrl := newFakeController(true)
	ctrl.SyncCommands = &fakeSyncCommands{ctrl: ctrl}
	ctrl.snap.Settings.Language = domain.LanguageChinese
	ctrl.snap.Settings.Sync.Enabled = true
	ctrl.snap.Sync.Enabled = true

	prof := &fakeProfileService{
		dir: "/Users/tester/.mypeless",
		summary: profile.Summary{
			Dir:             "/Users/tester/.mypeless",
			PolishActive:    true,
			PinnedCount:     3,
			CorrectionCount: 2,
			LearnedCount:    5,
			SceneFiles:      []string{"email.md"},
		},
	}
	yesterday := time.Date(2026, 12, 10, 21, 15, 0, 0, time.UTC)
	agentSvc := &fakeAgentCLIService{
		detection: agentcli.Detection{
			Active: &agentcli.DetectedAgent{Provider: "pi", Name: "Pi (pi)", Path: "/opt/homebrew/bin/pi", Installed: true},
		},
		history: []agentcli.MaintenanceRecord{
			{
				ID:            "hist-yesterday",
				Cost:          &pricing.CostEstimate{TotalUSD: 0.0718},
				StartedAt:     yesterday.Add(-time.Minute),
				FinishedAt:    yesterday,
				Trigger:       "scheduled",
				Status:        "succeeded",
				AgentProvider: "pi",
				AgentName:     "Pi (pi)",
			},
		},
	}

	var clipboard []string
	opts := newTestOptions(ctrl, PageSettings, &clipboard)
	opts.Profile = prof
	opts.AgentCLI = agentSvc

	tt := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 1060, 2200)

	// Initial state: idle progress is hidden; yesterday's scheduled history entry is visible.
	waitFor(t, tt, "initial rules card and yesterday history ready", func() bool {
		return tt.HasText("启动 Agent 维护") &&
			tt.HasText("执行记录") &&
			tt.HasText("昨天 21:15 · 定时 · Pi (pi)") && tt.HasText("无内容变更") &&
			!tt.HasText("● 正在维护")
	})

	// 1. Click "启动 Agent 维护" in default app mode -> invokes RunInApp (not Launch).
	if err := tt.Click("启动 Agent 维护"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "in-app run started", func() bool {
		agentSvc.mu.Lock()
		started := len(agentSvc.runInAppCalls) == 1 && len(agentSvc.launchCalls) == 0
		agentSvc.mu.Unlock()
		return started && tt.HasText("▍ 运行中…") && tt.HasText("停止")
	})

	agentSvc.mu.Lock()
	agentSvc.runState = consoleFixture()
	agentSvc.publishRunLocked()
	agentSvc.mu.Unlock()
	waitFor(t, tt, "structured console", func() bool {
		return tt.HasText("$ wc -l vocabulary.md") && tt.HasText("⚙ Read polish.md") && tt.HasText("💭 检查近期听写记录") && tt.HasText("↺ agy → codex") && tt.HasText("✗ agy: start failed")
	})
	if err := tt.Click("复制"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "copy console", func() bool {
		return len(clipboard) == 1 && strings.Contains(clipboard[0], "Starting Antigravity") && strings.HasSuffix(clipboard[0], "update vocabulary.md") && tt.HasText("已复制终端日志。")
	})
	if err := tt.Click("收起"); err != nil {
		t.Fatal(err)
	}
	agentSvc.mu.Lock()
	agentSvc.runState.Logs = nil
	agentSvc.runState.CommandLine = "$ next"
	agentSvc.mu.Unlock()
	agentSvc.emitProgress("Updating vocabulary.md with 5 terms...", "Reading history...", "Checking polish.md...")
	waitFor(t, tt, "collapsed during updates", func() bool { return tt.HasText("$ next") && tt.HasText("展开") && !tt.HasText("Reading history...") })
	if err := tt.Click("展开"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "tail log lines expanded", func() bool {
		return tt.HasText("收起") && tt.HasText("Reading history...")
	})
	if err := tt.Click("收起"); err != nil {
		t.Fatal(err)
	}

	// 3. Click "停止" -> calls CancelRun() and shows cancelled state.
	if err := tt.Click("停止"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "cancel invoked and cancelled badge shown", func() bool {
		agentSvc.mu.Lock()
		cancelled := agentSvc.cancelCalls == 1
		agentSvc.mu.Unlock()
		return cancelled && tt.HasText("已取消维护")
	})

	// 4. Start again and complete with 2 rules & 5 words changed -> reloads profile, triggers sync, updates badge & history.
	if err := tt.Click("启动 Agent 维护"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "second run started", func() bool {
		agentSvc.mu.Lock()
		n := len(agentSvc.runInAppCalls)
		agentSvc.mu.Unlock()
		return n == 2 && tt.HasText("▍ 运行中…")
	})

	now := time.Date(2026, 12, 11, 14, 45, 0, 0, time.UTC)
	diffs := []agentcli.FileDiff{{Path: "scenes/chat.md", Status: "modified", Added: 1, Removed: 1, Lines: []string{"- old rule", "+ new rule"}}}
	agentSvc.completeRun(
		agentcli.RunState{
			RulesAdded: 1, RulesRemoved: 1, WordsAdded: 4, WordsRemoved: 1,
			Diffs:         diffs,
			Status:        "succeeded",
			Trigger:       "manual",
			AgentProvider: "pi",
			AgentName:     "Pi (pi)",
			RulesChanged:  2,
			WordsChanged:  5,
			ChangedFiles:  []string{"polish.md", "vocabulary.md"},
			StartedAt:     now.Add(-30 * time.Second),
			FinishedAt:    now,
		},
		agentcli.MaintenanceRecord{
			Diffs: diffs, DurationMS: 8200, RulesAdded: 1, RulesRemoved: 1, WordsAdded: 4, WordsRemoved: 1,
			ID:            "hist-now",
			Usage:         &pricing.TokenUsage{Model: "gpt-6.3-astra", InputTokens: 12400, CacheReadTokens: 10100, CacheWriteTokens: 90, OutputTokens: 640},
			Cost:          &pricing.CostEstimate{TotalUSD: 0.0124, MatchedModel: "openai/gpt-6.3-astra", CacheSavingsUSD: 0.0768},
			StartedAt:     now.Add(-30 * time.Second),
			FinishedAt:    now,
			Trigger:       "manual",
			Status:        "succeeded",
			AgentProvider: "pi",
			AgentName:     "Pi (pi)",
			RulesChanged:  2,
			WordsChanged:  5,
			ChangedFiles:  []string{"polish.md", "vocabulary.md"},
		},
	)

	waitFor(t, tt, "completion summary, history entry, profile reload, and sync triggered", func() bool {
		prof.mu.Lock()
		reloaded := prof.reloadCalls >= 1
		prof.mu.Unlock()
		synced := ctrl.Snapshot().Sync.PeerDeviceCount >= 1
		return reloaded &&
			synced &&
			tt.HasText("✓ 维护完成 · +1/-1 规则 · +4/-1 词") &&
			tt.HasText("累计 $0.0842") && tt.HasText("$0.0124") &&
			tt.HasText("14:45 · 手动 · Pi (pi) · 8.2s") && tt.HasText("+1/-1 规则 · +4/-1 词") &&
			tt.HasText("polish.md, vocabulary.md")
	})
	for _, label := range []string{"14:45 · 手动 · Pi (pi) · 8.2s", "查看变更"} {
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
		waitFor(t, tt, "diff expanded", func() bool {
			return tt.HasText("scenes/chat.md") && tt.HasText("- old rule") && tt.HasText("+ new rule")
		})
		if label == "查看变更" {
			agentSvc.mu.Lock()
			agentSvc.runState.LogLines = []string{"late log"}
			agentSvc.publishRunLocked()
			agentSvc.mu.Unlock()
			waitFor(t, tt, "diff retained", func() bool { return tt.HasText("late log") && tt.HasText("+ new rule") })
			label = "收起变更"
		} else if !tt.HasText("模型 gpt-6.3-astra · 匹配 openai/gpt-6.3-astra · 输入 12.4k（缓存读 10.1k / 写 90）· 输出 640 · 费用 $0.0124 · 缓存省 $0.0768") {
			t.Fatal("missing price detail")
		}
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
		waitFor(t, tt, "diff collapsed", func() bool { return !tt.HasText("+ new rule") })
	}
	assertNoReactiveBugs(t, tt)
}

func TestSettingsV2FailedAndSkippedMaintenance(t *testing.T) {
	ctrl := newFakeController(true)
	ctrl.snap.Settings.Language = domain.LanguageChinese
	opts := newTestOptions(ctrl, PageSettings, nil)
	opts.AgentCLI = &fakeAgentCLIService{history: []agentcli.MaintenanceRecord{
		{ID: "failed", StartedAt: opts.Now(), Status: "failed", AgentName: "Codex", Summary: "exit 1", LogTail: []string{"fixture log tail"}},
		{ID: "skipped", StartedAt: opts.Now(), Trigger: "scheduled", Status: "skipped", Summary: "skipped: 2/5 new entries"},
	}}
	tester := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 980, 1950)
	waitFor(t, tester, "collapsed failed record", func() bool {
		return tester.HasText("已跳过（2/5 条）") && tester.HasText("失败") && !tester.HasText("fixture log tail")
	})
	if err := tester.Click("14:45 · 手动 · Codex"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tester, "expanded failed record", func() bool { return tester.HasText("exit 1") && tester.HasText("fixture log tail") })
	assertNoReactiveBugs(t, tester)
}

func TestSettingsV2ScheduledMaintenanceAndLaunchMode(t *testing.T) {
	ctrl := newFakeController(true)
	ctrl.snap.Settings.Language = domain.LanguageChinese
	agentSvc := &fakeAgentCLIService{
		detection: agentcli.Detection{
			Active: &agentcli.DetectedAgent{Provider: "codex", Name: "Codex (codex)", Path: "/opt/homebrew/bin/codex", Installed: true},
		},
		launchRes: agentcli.LaunchResult{Launched: true, AgentProvider: "codex", Terminal: "herdr"},
	}

	opts := newTestOptions(ctrl, PageSettings, nil)
	opts.AgentCLI = agentSvc

	tt := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 1060, 2200)

	// 1. Tab 0: Scheduled maintenance switch starts OFF and interval dropdown is hidden.
	waitFor(t, tt, "scheduled maintenance switch visible", func() bool {
		return tt.HasText("定时维护") && !tt.HasText("每天")
	})

	// Toggle ON -> interval select defaults to "每天".
	if err := tt.Click("自动定时维护"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "interval dropdown shown when scheduled maintenance enabled", func() bool {
		return tt.HasText("每天") && tt.HasText("你有未保存的更改") && tt.HasText("下次：今天 22:00") && tt.HasText("至少 5 条新听写")
	})
	for _, label := range []string{"维护时间", "08:30", "触发条件", "至少 3 条新听写"} {
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
	}
	waitFor(t, tt, "tomorrow preview", func() bool { return tt.HasText("下次：明天 08:30") })

	// Switch interval to "每 3 天" -> Save -> verify Settings.ProfileMaintenance.
	if err := tt.Click("维护周期"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("每 3 天"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("Save Settings"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "every_3_days persisted", func() bool {
		pm := ctrl.Snapshot().Settings.ProfileMaintenance
		return pm.Enabled && pm.Interval == "every_3_days" && pm.ScheduleTime == "08:30" && pm.MinNewEntries == 3
	})

	// Switch interval to "每周" -> Save -> verify weekly persisted.
	if err := tt.Click("维护周期"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("每周"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "weekly preview", func() bool { return tt.HasText("星期") && tt.HasText("下次：周日 08:30") })
	if err := tt.Click("星期"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("周二"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("Save Settings"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "weekly persisted", func() bool {
		pm := ctrl.Snapshot().Settings.ProfileMaintenance
		return pm.Enabled && pm.Interval == "weekly" && pm.Weekday == 2
	})

	// 2. Tab 1 AI Config: Launch Mode defaults to In-app and hides Launch Terminal dropdown.
	if err := tt.Click("AI 配置"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "launch mode defaults to in-app and hides terminal picker", func() bool {
		return tt.HasText("运行方式") &&
			tt.HasText("应用内执行（默认，显示进度）") &&
			!tt.HasText("启动终端")
	})

	// Switch to Herdr -> terminal picker stays hidden.
	if err := tt.Click("运行方式"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("Herdr（支持多会话 Tab）"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "herdr mode hides terminal picker", func() bool {
		return tt.HasText("Herdr（支持多会话 Tab）") && !tt.HasText("启动终端")
	})

	// Switch to External Terminal -> terminal picker appears.
	if err := tt.Click("运行方式"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("外部终端"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "external terminal mode reveals terminal picker", func() bool {
		return tt.HasText("外部终端") && tt.HasText("启动终端")
	})

	// Save and verify AgentCLI.LaunchMode == "terminal".
	if err := tt.Click("Save Settings"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "launchMode terminal persisted", func() bool {
		return ctrl.Snapshot().Settings.AgentCLI.LaunchMode == "terminal"
	})

	// Switch back to In-app -> terminal picker hides again.
	if err := tt.Click("运行方式"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("应用内执行（默认，显示进度）"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "back to in-app hides terminal picker again", func() bool {
		return tt.HasText("应用内执行（默认，显示进度）") && !tt.HasText("启动终端")
	})
	assertNoReactiveBugs(t, tt)
}

func TestAgentTestLaunchStaysOnAgentCard(t *testing.T) {
	ctrl := newFakeController(true)
	ctrl.snap.Settings.Language = domain.LanguageChinese
	agentSvc := &fakeAgentCLIService{
		detection: agentcli.Detection{
			Available: []agentcli.DetectedAgent{{Provider: "codex", Name: "Codex (codex)", Path: "/opt/homebrew/bin/codex", Installed: true}},
			Active:    &agentcli.DetectedAgent{Provider: "codex", Name: "Codex (codex)", Installed: true},
		},
		launchRes: agentcli.LaunchResult{Launched: true, AgentProvider: "codex"},
	}
	opts := newTestOptions(ctrl, PageSettings, nil)
	opts.AgentCLI = agentSvc
	tt := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 1060, 2200)
	if err := tt.Click("AI 配置"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "test launch button", func() bool { return tt.HasText("测试启动") && !tt.HasText("支持但未安装") })
	if err := tt.Click("测试启动"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "test launch tagged", func() bool {
		agentSvc.mu.Lock()
		defer agentSvc.mu.Unlock()
		return len(agentSvc.launchCalls) == 1 && agentSvc.launchCalls[0].req.Source == agentcli.SourceTest
	})
	agentSvc.mu.Lock()
	agentSvc.runState.Source = agentcli.SourceTest
	agentSvc.runState.AgentName = "Codex (codex)"
	agentSvc.mu.Unlock()
	agentSvc.emitProgress("test-anchor-ready")
	waitFor(t, tt, "test console under agent card", func() bool {
		return tt.HasText("test-anchor-ready") && tt.HasText("停止") && tt.HasText("测试启动")
	})
	if err := tt.Click("停止"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "stop reaches the test run", func() bool {
		agentSvc.mu.Lock()
		defer agentSvc.mu.Unlock()
		return agentSvc.cancelCalls == 1
	})
	if err := tt.Click("语音识别"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "test output does not jump to rules card", func() bool {
		return tt.HasText("启动 Agent 维护") && tt.HasText("同一周期内只整理一次") && !tt.HasText("test-anchor-ready") && !tt.HasText("停止")
	})
	if err := tt.Click("启动 Agent 维护"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "maintenance run started in rules card", func() bool {
		agentSvc.mu.Lock()
		started := len(agentSvc.runInAppCalls) == 1 && agentSvc.runInAppCalls[0].req.Source == agentcli.SourceMaintenance
		agentSvc.mu.Unlock()
		return started && tt.HasText("▍ 运行中…")
	})
	agentSvc.emitProgress("maintenance-anchor-ready")
	waitFor(t, tt, "maintenance console stays in rules card", func() bool {
		return tt.HasText("maintenance-anchor-ready") && tt.HasText("启动 Agent 维护")
	})
	if err := tt.Click("AI 配置"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "maintenance console does not jump to agent card", func() bool {
		return tt.HasText("测试启动") && !tt.HasText("maintenance-anchor-ready")
	})
	assertNoReactiveBugs(t, tt)
}

func TestSettingsLaunchHidesWindowAndTrayRecovery(t *testing.T) {
	ctrl := newFakeController(true)
	ctrl.snap.Settings.Language = domain.LanguageChinese
	tt := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, newTestOptions(ctrl, PageSettings, nil)), 1040, 1400)
	if err := tt.Click("按键与权限"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "launch controls expanded", func() bool {
		return tt.HasText("外观与启动") &&
			tt.HasText("开机自启") &&
			tt.HasText("启动时隐藏主窗口") &&
			tt.HasText("不会弹出主窗口") &&
			tt.HasText("显示菜单栏图标") &&
			tt.HasText("Spotlight") &&
			!tt.HasText("主窗口和菜单栏图标都会隐藏")
	})
	if err := tt.Click("启动时隐藏主窗口"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("显示菜单栏图标"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "hidden entry warning", func() bool {
		return tt.HasText("主窗口和菜单栏图标都会隐藏") && tt.HasText("你有未保存的更改")
	})
	if err := tt.Click("Save Settings"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "launch flags persisted", func() bool {
		settings := ctrl.Snapshot().Settings
		return settings.StartMinimized && settings.HideTrayIcon && !tt.HasText("你有未保存的更改")
	})
	if err := tt.Click("显示菜单栏图标"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "warning clears when tray returns", func() bool {
		return !tt.HasText("主窗口和菜单栏图标都会隐藏")
	})
	assertNoReactiveBugs(t, tt)
}
