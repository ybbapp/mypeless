package overlay

import (
	"image"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/agentcli"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/i18n"
)

type fakeTimer struct {
	delay  time.Duration
	fn     func()
	active bool
}

func (t *fakeTimer) Stop() bool {
	was := t.active
	t.active = false
	return was
}

type fakeTimerClock struct {
	timers []*fakeTimer
}

func (c *fakeTimerClock) afterFunc(d time.Duration, fn func()) timerHandle {
	t := &fakeTimer{delay: d, fn: fn, active: true}
	c.timers = append(c.timers, t)
	return t
}

func (c *fakeTimerClock) lastActive() *fakeTimer {
	for i := len(c.timers) - 1; i >= 0; i-- {
		if c.timers[i].active {
			return c.timers[i]
		}
	}
	return nil
}

func (c *fakeTimerClock) fireLast() {
	if t := c.lastActive(); t != nil {
		t.active = false
		t.fn()
	}
}

func TestAgentFloatWindowOptions(t *testing.T) {
	p := NewAgentPresenter()
	ctrl := newFakeController(domain.AppSnapshot{})
	opts := AgentFloatWindowOptions(p, ctrl, &i18n.Translator{})

	if !opts.Frameless || !opts.Transparent || !opts.DisableShadow || !opts.AlwaysOnTop || !opts.DisableFocus || !opts.SkipTaskbar || !opts.Hidden {
		t.Fatalf("unexpected window flags: %+v", opts)
	}
	if opts.Width != agentWindowWidth || opts.Height != agentCompactHeight {
		t.Fatalf("unexpected window size: %dx%d", opts.Width, opts.Height)
	}
	if opts.Content == nil {
		t.Fatal("expected Content to be configured")
	}
}

func TestAgentPlacementAnchorDragClampAndExpand(t *testing.T) {
	var w windowCalls
	p := agentPlacement{width: agentWindowWidth, height: agentCompactHeight}
	area := mygo.Rectangle{X: 0, Y: 25, Width: 1440, Height: 875}
	screen := func() (mygo.Rectangle, bool) { return area, true }

	// Default top-right anchor.
	p.apply(&w, true, agentWindowWidth, agentCompactHeight, screen)
	wantX := 1440 - agentWindowWidth - agentScreenRightMargin
	wantY := 25 + agentScreenTopMargin
	if p.x != wantX || p.y != wantY || !p.visible {
		t.Fatalf("unexpected default anchor: pos=(%d,%d) want=(%d,%d) visible=%v", p.x, p.y, wantX, wantY, p.visible)
	}

	// Expanding locks top coordinate (x, y) and only increases height.
	p.apply(&w, true, agentWindowWidth, agentExpandedHeight, screen)
	if p.x != wantX || p.y != wantY || p.height != agentExpandedHeight {
		t.Fatalf("expected top coordinate locked on expand: pos=(%d,%d) height=%d", p.x, p.y, p.height)
	}

	// User drag is remembered across updates and clamped to screen safe bounds.
	p.recordUserMove(900, 120)
	p.apply(&w, true, agentWindowWidth, agentCompactHeight, screen)
	if p.x != 900 || p.y != 120 {
		t.Fatalf("expected dragged position (900,120), got (%d,%d)", p.x, p.y)
	}

	// Display shrinks -> position is clamped inside safe area.
	smallArea := mygo.Rectangle{X: 0, Y: 25, Width: 800, Height: 600}
	p.apply(&w, true, agentWindowWidth, agentCompactHeight, func() (mygo.Rectangle, bool) { return smallArea, true })
	if p.x != 800-agentWindowWidth || p.y != 120 {
		t.Fatalf("expected clamped x=%d y=120, got (%d,%d)", 800-agentWindowWidth, p.x, p.y)
	}
}

func TestAgentPresenterAutoHideAndHoverPause(t *testing.T) {
	clock := &fakeTimerClock{}
	p := NewAgentPresenter()
	p.afterFunc = clock.afterFunc

	var hideCalls int
	p.SetCallbacks(AgentPresenterCallbacks{
		OnHide: func() { hideCalls++ },
	})

	// 1. Scheduled run without changes -> 6s auto-hide.
	p.ShowForSchedule()
	p.SetTask(AgentTaskState{Status: "running", Trigger: "schedule"})
	if p.State().AutoHideActive {
		t.Fatal("auto-hide should not be active while running")
	}
	p.SetTask(AgentTaskState{Status: "succeeded", HasChanges: false})
	st := p.State()
	if !st.AutoHideActive || st.AutoHideDuration != 6*time.Second {
		t.Fatalf("expected 6s auto-hide for no-change run, got active=%v dur=%v", st.AutoHideActive, st.AutoHideDuration)
	}
	clock.fireLast()
	if p.Mode() != ModeHidden || p.State().Unread || hideCalls != 1 {
		t.Fatalf("expected hidden without unread after 6s, mode=%s unread=%v hideCalls=%d", p.Mode(), p.State().Unread, hideCalls)
	}

	// 2. Scheduled run with changes -> 12s auto-hide, hover pauses, leave resets to 4s.
	p.ShowForSchedule()
	p.SetTask(AgentTaskState{Status: "succeeded", HasChanges: true})
	st = p.State()
	if !st.AutoHideActive || st.AutoHideDuration != 12*time.Second {
		t.Fatalf("expected 12s auto-hide for changes, got active=%v dur=%v", st.AutoHideActive, st.AutoHideDuration)
	}
	p.SetHovered(true)
	if p.State().AutoHideActive || clock.lastActive() != nil {
		t.Fatal("expected hover to pause auto-hide timer")
	}
	p.SetHovered(false)
	st = p.State()
	if !st.AutoHideActive || st.AutoHideDuration != 4*time.Second {
		t.Fatalf("expected 4s reset after hover leave, got active=%v dur=%v", st.AutoHideActive, st.AutoHideDuration)
	}
	clock.fireLast()
	if p.Mode() != ModeHidden || !p.State().Unread {
		t.Fatalf("expected hidden with unread=true after changes auto-hide, mode=%s unread=%v", p.Mode(), p.State().Unread)
	}

	// 3. Scheduled failed run -> 15s auto-hide and marks unread.
	p.ShowForSchedule()
	p.SetTask(AgentTaskState{Status: "failed", ErrorMessage: "连接受限"})
	st = p.State()
	if !st.AutoHideActive || st.AutoHideDuration != 15*time.Second {
		t.Fatalf("expected 15s auto-hide for failure, got active=%v dur=%v", st.AutoHideActive, st.AutoHideDuration)
	}
	clock.fireLast()
	if p.Mode() != ModeHidden || !p.State().Unread {
		t.Fatalf("expected hidden with unread=true after failed auto-hide, mode=%s unread=%v", p.Mode(), p.State().Unread)
	}

	// 4. Manual Float() or expanding details cancels auto-hide.
	p.ShowForSchedule()
	p.SetTask(AgentTaskState{Status: "succeeded", HasChanges: true})
	p.ShowDiff()
	if p.State().AutoHideActive || clock.lastActive() != nil {
		t.Fatal("expected ShowDiff to cancel auto-hide")
	}

	p.ShowForSchedule()
	p.SetTask(AgentTaskState{Status: "succeeded", HasChanges: false})
	p.Float()
	if p.State().AutoHideActive || clock.lastActive() != nil {
		t.Fatal("expected manual Float to cancel auto-hide")
	}
}

func TestAgentFloatViewFourStatesAndInteractions(t *testing.T) {
	settings := domain.DefaultSettings()
	settings.Language = domain.LanguageChinese
	settings.Theme = domain.ThemeLight
	ctrl := newFakeController(domain.AppSnapshot{Settings: settings})

	p := NewAgentPresenter()
	var dockCalls, hideCalls, stopCalls, retryCalls, revertCalls, cancelQueueCalls int
	p.SetCallbacks(AgentPresenterCallbacks{
		OnDock:         func() { dockCalls++ },
		OnHide:         func() { hideCalls++ },
		OnStop:         func() { stopCalls++ },
		OnRetry:        func() { retryCalls++ },
		OnRevert:       func() { revertCalls++ },
		OnCancelQueued: func() { cancelQueueCalls++ },
	})

	p.Float()
	p.SetTask(AgentTaskState{
		Status:       "running",
		TaskTitle:    "定时整理",
		AgentName:    "Claude",
		StageSummary: "正在排查 2 个黄牌词",
		CompactLines: []string{
			"⚙ 查阅近期听写记录（麦普斯）",
			"· 推断“麦普斯”对应 Mypeless",
			"⚙ 更新 vocabulary.md",
		},
		Logs: []agentcli.LogEntry{
			{Kind: agentcli.LogKindTool, Text: "查阅近期听写记录（麦普斯）"},
			{Kind: agentcli.LogKindOutput, Text: "推断“麦普斯”对应 Mypeless"},
		},
		StartedAt: time.Now().Add(-18 * time.Second),
	})
	p.SetQueued(&AgentQueueItem{Source: "diagnose", Label: "配置诊断"})

	tester := ui.NewTester(NewAgentFloatView(p, ctrl, &i18n.Translator{}), agentWindowWidth, agentExpandedHeight)

	// 1. Running compact state + queued micro-bar.
	waitUntil(t, tester, time.Second, func() bool {
		return tester.HasText("定时整理 · Claude") &&
			tester.HasText("正在排查 2 个黄牌词") &&
			tester.HasText("排队中：配置诊断")
	})

	// Click cancel queue, expand details, collapse details, stop.
	if err := tester.Click("取消"); err != nil {
		t.Fatalf("click cancel queue: %v", err)
	}
	waitCond(t, time.Second, func() bool { return cancelQueueCalls == 1 })
	p.SetQueued(nil)

	if err := tester.Click("展开详情 ▾"); err != nil {
		t.Fatalf("click expand details: %v", err)
	}
	waitUntil(t, tester, time.Second, func() bool {
		return tester.HasText("收起详情 ▴") && tester.HasText("⚙ 查阅近期听写记录（麦普斯）")
	})

	if err := tester.Click("收起详情 ▴"); err != nil {
		t.Fatalf("click collapse details: %v", err)
	}
	waitUntil(t, tester, time.Second, func() bool {
		return tester.HasText("展开详情 ▾")
	})

	if err := tester.Click("停止"); err != nil {
		t.Fatalf("click stop: %v", err)
	}
	waitCond(t, time.Second, func() bool { return stopCalls == 1 })

	// 2. Completed state with changes + diff view + undo + dock.
	now := time.Now()
	p.SetTask(AgentTaskState{
		Status:         "succeeded",
		Summary:        "修正 2 个黄牌词 · 新增 1 条规则",
		ChangePreviews: []string{"麦普斯 → Mypeless", "科德克斯 → Codex"},
		HasChanges:     true,
		CanRevert:      true,
		TokenSummary:   "1.2k / 0.4k tok · $0.012",
		Diffs: []agentcli.FileDiff{
			{
				Path:   "vocabulary.md",
				Status: "modified",
				Lines: []string{
					"- - 麦普斯",
					"+ - 麦普斯 -> Mypeless",
				},
			},
		},
		StartedAt:  now.Add(-14200 * time.Millisecond),
		FinishedAt: now,
	})
	waitUntil(t, tester, time.Second, func() bool {
		return tester.HasText("整理完成 · 14.2s") &&
			tester.HasText("修正 2 个黄牌词 · 新增 1 条规则") &&
			tester.HasText("· 麦普斯 → Mypeless")
	})

	// Expand diff view.
	if err := tester.Click("查看变更"); err != nil {
		t.Fatalf("click view changes: %v", err)
	}
	waitUntil(t, tester, time.Second, func() bool {
		return tester.HasText("收起变更") &&
			tester.HasText("vocabulary.md") &&
			tester.HasText("+ - 麦普斯 -> Mypeless") &&
			tester.HasText("1.2k / 0.4k tok · $0.012")
	})

	// Undo click.
	if err := tester.Click("撤销"); err != nil {
		t.Fatalf("click undo: %v", err)
	}
	waitCond(t, time.Second, func() bool { return revertCalls == 1 })

	// 3. Failed state + view logs + retry.
	p.SetExpanded(false)
	p.SetTask(AgentTaskState{
		Status:       "failed",
		ErrorMessage: "助手未能完成整理（已尝试 Claude、Codex）",
		CanRetry:     true,
		Logs: []agentcli.LogEntry{
			{Kind: agentcli.LogKindError, Text: "Claude 请求超时"},
		},
	})
	waitUntil(t, tester, time.Second, func() bool {
		return tester.HasText("整理未完成") &&
			tester.HasText("助手未能完成整理（已尝试 Claude、Codex）") &&
			tester.HasText("重试")
	})

	if err := tester.Click("查看日志"); err != nil {
		t.Fatalf("click view logs: %v", err)
	}
	waitUntil(t, tester, time.Second, func() bool {
		return tester.HasText("收起日志") && tester.HasText("✗ Claude 请求超时")
	})

	if err := tester.Click("重试"); err != nil {
		t.Fatalf("click retry: %v", err)
	}
	waitCond(t, time.Second, func() bool { return retryCalls == 1 })

	// 4. Top-bar Dock and Hide buttons + Light/Dark theme switching.
	if err := tester.Click("放回应用"); err != nil {
		t.Fatalf("click dock: %v", err)
	}
	waitCond(t, time.Second, func() bool {
		return dockCalls == 1 && p.Mode() == ModeDocked
	})

	p.Float()
	waitUntil(t, tester, time.Second, func() bool {
		return tester.HasText("整理未完成")
	})

	// Switch to Dark theme and verify non-blank rendering.
	ctrl.Publish(func(s *domain.AppSnapshot) {
		s.Settings.Theme = domain.ThemeDark
	})
	tester.Advance(120 * time.Millisecond)
	assertNonBlankImage(t, tester.Image())
	assertCleanReactivity(t, tester)

	if err := tester.Click("关闭"); err != nil {
		t.Fatalf("click close: %v", err)
	}
	waitCond(t, time.Second, func() bool {
		return hideCalls == 1 && p.Mode() == ModeHidden
	})
}

func assertNonBlankImage(t *testing.T, img *image.RGBA) {
	t.Helper()
	b := img.Bounds()
	if b.Dx() <= 0 || b.Dy() <= 0 {
		t.Fatalf("empty image bounds: %v", b)
	}
	first := img.RGBAAt(b.Min.X, b.Min.Y)
	nonTransparent, diffPixels := 0, 0
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			px := img.RGBAAt(x, y)
			if px.A > 0 {
				nonTransparent++
			}
			if px != first {
				diffPixels++
			}
		}
	}
	if nonTransparent == 0 || diffPixels < 100 {
		t.Fatalf("image appears blank or flat (nonTransparent=%d diffPixels=%d)", nonTransparent, diffPixels)
	}
}
