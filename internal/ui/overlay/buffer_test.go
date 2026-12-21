package overlay

import (
	"context"
	"image/png"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/i18n"
)

type fakeBufferController struct {
	*fakeController

	mu               sync.Mutex
	startBufRecCalls int
	edits            []string
	undoCalls        int
	conflictRes      []bool
	clearCalls       int
	closeCalls       int
	pinCalls         []bool
	retryMergeCalls  int
	skipMergeCalls   int
	sentTexts        []string
	pinDictation     int
	sendErr          error
}

func newFakeBufferController(initial domain.AppSnapshot) *fakeBufferController {
	return &fakeBufferController{
		fakeController: newFakeController(initial),
	}
}

func (f *fakeBufferController) BufferSnapshot() domain.BufferSnapshot {
	return f.Snapshot().Buffer
}

func (f *fakeBufferController) StartBufferRecording(context.Context) error {
	f.mu.Lock()
	f.startBufRecCalls++
	f.mu.Unlock()
	return nil
}

func (f *fakeBufferController) ApplyBufferEdit(_ context.Context, text string) error {
	f.mu.Lock()
	f.edits = append(f.edits, text)
	f.mu.Unlock()
	return nil
}

func (f *fakeBufferController) UndoBufferRevision(context.Context) error {
	f.mu.Lock()
	f.undoCalls++
	f.mu.Unlock()
	return nil
}

func (f *fakeBufferController) ResolveBufferConflict(_ context.Context, apply bool) error {
	f.mu.Lock()
	f.conflictRes = append(f.conflictRes, apply)
	f.mu.Unlock()
	return nil
}

func (f *fakeBufferController) ClearBuffer(context.Context) error {
	f.mu.Lock()
	f.clearCalls++
	f.mu.Unlock()
	return nil
}

func (f *fakeBufferController) CloseBuffer(context.Context) error {
	f.mu.Lock()
	f.closeCalls++
	f.mu.Unlock()
	return nil
}

func (f *fakeBufferController) SetBufferTargetPinned(_ context.Context, pinned bool) error {
	f.mu.Lock()
	f.pinCalls = append(f.pinCalls, pinned)
	f.mu.Unlock()
	return nil
}

func (f *fakeBufferController) RetryBufferMerge(context.Context) error {
	f.mu.Lock()
	f.retryMergeCalls++
	f.mu.Unlock()
	return nil
}

func (f *fakeBufferController) SkipBufferMerge(context.Context) error {
	f.mu.Lock()
	f.skipMergeCalls++
	f.mu.Unlock()
	return nil
}

func (f *fakeBufferController) CommitBufferSend(_ context.Context, finalText string) error {
	f.mu.Lock()
	f.sentTexts = append(f.sentTexts, finalText)
	err := f.sendErr
	f.mu.Unlock()
	return err
}

func (f *fakeBufferController) PinDictationToBuffer(context.Context) error {
	f.mu.Lock()
	f.pinDictation++
	f.mu.Unlock()
	return nil
}

type recordedBufferWin struct {
	sizes     int
	positions []mygo.Point
	shows     int
	hides     int
}

func (w *recordedBufferWin) SetSize(int, int) { w.sizes++ }
func (w *recordedBufferWin) SetPosition(x, y int) {
	w.positions = append(w.positions, mygo.Point{X: x, Y: y})
}
func (w *recordedBufferWin) ShowInactive() { w.shows++ }
func (w *recordedBufferWin) Hide()         { w.hides++ }

func zhBufferSettings(theme domain.Theme) domain.Settings {
	s := domain.DefaultSettings()
	s.Language = domain.LanguageChinese
	s.Theme = theme
	s.HideCapsuleWhenIdle = false
	return s
}

func TestBufferWindowOptions(t *testing.T) {
	ctrl := newFakeBufferController(domain.AppSnapshot{})
	opts := BufferWindowOptions(ctrl, &i18n.Translator{})
	if !opts.Panel {
		t.Fatalf("expected Panel=true")
	}
	if opts.DisableFocus {
		t.Fatalf("expected DisableFocus=false for TextArea & IME input")
	}
	if !opts.Frameless || !opts.Transparent || !opts.DisableShadow || !opts.AlwaysOnTop || !opts.SkipTaskbar || !opts.Hidden {
		t.Fatalf("unexpected window flags: %+v", opts)
	}
	if opts.Width != bufferWindowWidth {
		t.Fatalf("width = %d, want %d", opts.Width, bufferWindowWidth)
	}
}

func TestBufferPlacementDragMemoryAndMultiScreenClamp(t *testing.T) {
	var w recordedBufferWin
	p := bufferPlacement{width: bufferWindowWidth, height: bufferDefaultHeight}
	primary := mygo.Rectangle{X: 0, Y: 0, Width: 1440, Height: 900}
	secondary := mygo.Rectangle{X: 1440, Y: 0, Width: 1920, Height: 1080}
	areas := []mygo.Rectangle{primary, secondary}
	provider := func() []mygo.Rectangle { return areas }

	// Default bottom-center placement on primary screen.
	p.apply(&w, true, bufferWindowWidth, bufferDefaultHeight, provider)
	wantDefault := mygo.Point{X: (1440 - bufferWindowWidth) / 2, Y: 900 - bufferDefaultHeight - bufferScreenBottomMargin}
	if len(w.positions) != 1 || w.positions[0] != wantDefault {
		t.Fatalf("default pos = %v, want %v", w.positions, wantDefault)
	}
	if w.shows != 1 {
		t.Fatalf("shows = %d, want 1", w.shows)
	}

	// Simulate programmatic move event echo: must NOT turn into custom pos.
	p.programmaticMove = true
	p.recordUserMove(100, 100)
	p.programmaticMove = false
	if p.hasCustomPos {
		t.Fatalf("programmatic move must not set hasCustomPos")
	}

	// User drags to secondary display.
	p.recordUserMove(2000, 300)
	if !p.hasCustomPos || p.customX != 2000 || p.customY != 300 {
		t.Fatalf("custom pos not recorded: %+v", p)
	}

	// Re-apply with taller height keeps user position on secondary display.
	p.apply(&w, true, bufferWindowWidth, bufferMaxHeight, provider)
	if p.x != 2000 || p.y != 300 {
		t.Fatalf("user pos lost on resize: (%d,%d)", p.x, p.y)
	}

	// Disconnect secondary display -> clamps back into primary work area!
	areas = []mygo.Rectangle{primary}
	p.apply(&w, true, bufferWindowWidth, bufferMaxHeight, provider)
	if p.x < primary.X || p.x+bufferWindowWidth > primary.X+primary.Width {
		t.Fatalf("x=%d not clamped to primary %+v", p.x, primary)
	}
	if p.y < primary.Y || p.y+bufferMaxHeight > primary.Y+primary.Height {
		t.Fatalf("y=%d not clamped to primary %+v", p.y, primary)
	}

	// Hide while already hidden is a no-op; hide while visible hides once.
	p.apply(&w, false, 0, 0, provider)
	p.apply(&w, false, 0, 0, provider)
	if w.hides != 1 {
		t.Fatalf("hides = %d, want 1", w.hides)
	}
}

func bufferEditorValue(t *testing.T, tester *ui.Tester) string {
	t.Helper()
	info, ok := tester.AccessNamed("语音缓冲")
	if !ok {
		t.Fatalf("missing TextArea labeled 语音缓冲")
	}
	return info.Value
}

func TestBufferViewEmptyAndActionsAndUndoClear(t *testing.T) {
	ctrl := newFakeBufferController(domain.AppSnapshot{
		Settings: zhBufferSettings(domain.ThemeDark),
		Buffer: domain.BufferSnapshot{
			SessionID:     "s1",
			Phase:         domain.BufferEditing,
			Visible:       true,
			DraftRev:      1,
			DraftText:     "",
			InitialTarget: domain.ActiveAppContext{ProcessID: 100, AppName: "Cursor", BundleID: "com.todesktop.230313mzl4w4u92"},
			ActiveTarget:  domain.ActiveAppContext{ProcessID: 100, AppName: "Cursor", BundleID: "com.todesktop.230313mzl4w4u92"},
		},
	})
	tester := ui.NewTester(NewBufferView(ctrl, &i18n.Translator{}), bufferWindowWidth, bufferDefaultHeight)
	waitUntil(t, tester, time.Second, func() bool {
		return tester.HasText("→ Cursor") && tester.HasText("发送 ⌘↵")
	})

	// Empty state disables send.
	_ = tester.Click("发送 ⌘↵")
	tester.Frame()
	ctrl.mu.Lock()
	sentCount := len(ctrl.sentTexts)
	ctrl.mu.Unlock()
	if sentCount != 0 {
		t.Fatalf("empty draft must not send, got %d calls", sentCount)
	}

	// Typing triggers ApplyBufferEdit callback.
	if err := tester.Focus("语音缓冲"); err != nil {
		t.Fatalf("focus textarea: %v", err)
	}
	tester.Type("你好世界")
	tester.Frame()
	waitCond(t, time.Second, func() bool {
		ctrl.mu.Lock()
		defer ctrl.mu.Unlock()
		return len(ctrl.edits) > 0 && ctrl.edits[len(ctrl.edits)-1] == "你好世界"
	})

	// Audio level churn must not disturb draft text.
	ctrl.Publish(func(s *domain.AppSnapshot) {
		s.Capsule.Levels = []float32{0.2, 0.7, 0.9, 0.4}
		s.Capsule.Duration = 1250 * time.Millisecond
	})
	tester.Frame()
	if got := bufferEditorValue(t, tester); got != "你好世界" {
		t.Fatalf("audio level tick changed local draft: got %q, want %q", got, "你好世界")
	}

	// Continue speaking button.
	if err := tester.Click("继续说"); err != nil {
		t.Fatalf("click 继续说: %v", err)
	}
	waitCond(t, time.Second, func() bool {
		ctrl.mu.Lock()
		defer ctrl.mu.Unlock()
		return ctrl.startBufRecCalls == 1
	})

	// Send via button works when non-empty.
	if err := tester.Click("发送 ⌘↵"); err != nil {
		t.Fatalf("click 发送: %v", err)
	}
	waitCond(t, time.Second, func() bool {
		ctrl.mu.Lock()
		defer ctrl.mu.Unlock()
		return len(ctrl.sentTexts) == 1 && ctrl.sentTexts[0] == "你好世界"
	})

	// Publish AI-modified draft with undo enabled, click Undo AI edit.
	ctrl.Publish(func(s *domain.AppSnapshot) {
		s.Buffer.DraftRev = 2
		s.Buffer.DraftText = "这个模块改成方案 B 实现。"
		s.Buffer.CanUndo = true
		s.Buffer.UndoLabelKey = "buffer.undoAI"
	})
	waitUntil(t, tester, time.Second, func() bool {
		return tester.HasText("撤销 AI 改写") && bufferEditorValue(t, tester) == "这个模块改成方案 B 实现。"
	})
	if err := tester.Click("撤销 AI 改写"); err != nil {
		t.Fatalf("click 撤销 AI 改写: %v", err)
	}
	waitCond(t, time.Second, func() bool {
		ctrl.mu.Lock()
		defer ctrl.mu.Unlock()
		return ctrl.undoCalls == 1
	})

	// Click Clear, then backend switches undo label to Undo clear.
	if err := tester.Click("清空"); err != nil {
		t.Fatalf("click 清空: %v", err)
	}
	waitCond(t, time.Second, func() bool {
		ctrl.mu.Lock()
		defer ctrl.mu.Unlock()
		return ctrl.clearCalls == 1
	})
	ctrl.Publish(func(s *domain.AppSnapshot) {
		s.Buffer.DraftRev = 3
		s.Buffer.DraftText = ""
		s.Buffer.CanUndo = true
		s.Buffer.UndoLabelKey = "buffer.undoClear"
	})
	waitUntil(t, tester, time.Second, func() bool {
		return tester.HasText("撤销清空")
	})
	if err := tester.Click("撤销清空"); err != nil {
		t.Fatalf("click 撤销清空: %v", err)
	}
	waitCond(t, time.Second, func() bool {
		ctrl.mu.Lock()
		defer ctrl.mu.Unlock()
		return ctrl.undoCalls == 2
	})
}

func TestBufferViewConflictTargetSwitchErrorAndIMEGuard(t *testing.T) {
	ctrl := newFakeBufferController(domain.AppSnapshot{
		Settings: zhBufferSettings(domain.ThemeDark),
		Buffer: domain.BufferSnapshot{
			SessionID:     "s2",
			Phase:         domain.BufferEditing,
			Visible:       true,
			DraftRev:      4,
			DraftText:     "这个模块先按方案 B 推进，明天发灰度。",
			InitialTarget: domain.ActiveAppContext{ProcessID: 100, AppName: "Cursor"},
			ActiveTarget:  domain.ActiveAppContext{ProcessID: 200, AppName: "Slack"},
			Conflict: &domain.BufferConflict{
				BaseRev:  3,
				Proposed: "这个模块改为方案 C 推进。",
				Summary:  "方案 B → 方案 C",
			},
		},
	})
	tester := ui.NewTester(NewBufferView(ctrl, &i18n.Translator{}), bufferWindowWidth, bufferMaxHeight)
	waitUntil(t, tester, time.Second, func() bool {
		return tester.HasText("→ Slack") && tester.HasText("回 Cursor") && tester.HasText("草稿刚有改动")
	})

	// IME composition must block Cmd+Enter send and Esc close.
	if err := tester.Focus("语音缓冲"); err != nil {
		t.Fatalf("focus textarea: %v", err)
	}
	tester.Compose("fangan", 6)
	tester.Key(ui.Cmd, ui.KeyEnter)
	tester.Key(0, ui.KeyEscape)
	tester.Frame()
	time.Sleep(30 * time.Millisecond)
	ctrl.mu.Lock()
	if len(ctrl.sentTexts) != 0 || ctrl.closeCalls != 0 {
		ctrl.mu.Unlock()
		t.Fatalf("IME composing must block Cmd+Enter and Esc (sent=%d close=%d)", len(ctrl.sentTexts), ctrl.closeCalls)
	}
	ctrl.mu.Unlock()

	// Clear composition: Cmd+Enter sends.
	tester.Compose("", 0)
	tester.Key(ui.Cmd, ui.KeyEnter)
	waitCond(t, time.Second, func() bool {
		ctrl.mu.Lock()
		defer ctrl.mu.Unlock()
		return len(ctrl.sentTexts) == 1
	})

	// Return to original app button.
	if err := tester.Click("回 Cursor"); err != nil {
		t.Fatalf("click 回 Cursor: %v", err)
	}
	waitCond(t, time.Second, func() bool {
		ctrl.mu.Lock()
		defer ctrl.mu.Unlock()
		return len(ctrl.pinCalls) == 1 && ctrl.pinCalls[0]
	})

	// Conflict strip two choices.
	if err := tester.Click("应用 AI 版本"); err != nil {
		t.Fatalf("click 应用 AI 版本: %v", err)
	}
	waitCond(t, time.Second, func() bool {
		ctrl.mu.Lock()
		defer ctrl.mu.Unlock()
		return len(ctrl.conflictRes) == 1 && ctrl.conflictRes[0]
	})
	if err := tester.Click("保留我的"); err != nil {
		t.Fatalf("click 保留我的: %v", err)
	}
	waitCond(t, time.Second, func() bool {
		ctrl.mu.Lock()
		defer ctrl.mu.Unlock()
		return len(ctrl.conflictRes) == 2 && ctrl.conflictRes[0] && !ctrl.conflictRes[1]
	})

	// Error state preserves draft and exposes retry.
	ctrl.Publish(func(s *domain.AppSnapshot) {
		s.Buffer.Conflict = nil
		s.Buffer.Phase = domain.BufferError
		s.Buffer.Message = domain.Message{Key: "buffer.sendFailed"}
	})
	waitUntil(t, tester, time.Second, func() bool {
		return tester.HasText("发送失败，草稿已保留，可复制或重试") &&
			bufferEditorValue(t, tester) == "这个模块先按方案 B 推进，明天发灰度。" &&
			tester.HasText("重试")
	})
	if err := tester.Click("重试"); err != nil {
		t.Fatalf("click 重试: %v", err)
	}
	waitCond(t, time.Second, func() bool {
		ctrl.mu.Lock()
		defer ctrl.mu.Unlock()
		return len(ctrl.sentTexts) == 2
	})
}

func TestCapsuleYieldsWhenBufferVisibleAndPinsDictation(t *testing.T) {
	ctrl := newFakeBufferController(domain.AppSnapshot{
		Settings: zhBufferSettings(domain.ThemeDark),
		Capsule: domain.CapsuleState{
			Phase:       domain.CapsuleListening,
			Mode:        domain.HotkeyPTT,
			Duration:    5 * time.Second,
			AudioSource: "local",
			STTRoute:    "local",
			Levels:      []float32{0.3, 0.7, 0.5},
		},
	})
	tester := ui.NewTester(NewCapsuleView(ctrl, &i18n.Translator{}), capsuleWindowWidth, capsuleCompactHeight)
	waitUntil(t, tester, time.Second, func() bool {
		return tester.HasText("00:05")
	})

	// Pin button transfers current dictation to buffer.
	if err := tester.Click("转入缓冲"); err != nil {
		t.Fatalf("click 转入缓冲: %v", err)
	}
	waitCond(t, time.Second, func() bool {
		ctrl.mu.Lock()
		defer ctrl.mu.Unlock()
		return ctrl.pinDictation == 1
	})

	// When Buffer.Visible becomes true, capsule hides itself to yield the screen.
	ctrl.Publish(func(s *domain.AppSnapshot) {
		s.Buffer.Visible = true
		s.Buffer.Phase = domain.BufferEditing
	})
	waitUntil(t, tester, time.Second, func() bool {
		return !tester.HasText("00:05")
	})
}

func TestBufferViewScreenshots(t *testing.T) {
	const outDir = "/tmp/w25-buffer-screenshots"
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", outDir, err)
	}

	saveShot := func(name string, snap domain.AppSnapshot, ready string) {
		t.Helper()
		h := desiredBufferHeight(snap.Buffer, snap)
		ctrl := newFakeBufferController(snap)
		tester := ui.NewTester(NewBufferView(ctrl, &i18n.Translator{}), bufferWindowWidth, float32(h))
		waitUntil(t, tester, time.Second, func() bool {
			return tester.HasText(ready)
		})
		tester.Advance(140 * time.Millisecond)

		img := tester.Image()
		path := filepath.Join(outDir, name)
		f, err := os.Create(path)
		if err != nil {
			t.Fatalf("create %s: %v", path, err)
		}
		if err := png.Encode(f, img); err != nil {
			_ = f.Close()
			t.Fatalf("encode %s: %v", path, err)
		}
		if err := f.Close(); err != nil {
			t.Fatalf("close %s: %v", path, err)
		}
	}

	// 1. Dark editing state with AI rewrite summary & diff highlights.
	saveShot("01-dark-editing-summary.png", domain.AppSnapshot{
		Settings: zhBufferSettings(domain.ThemeDark),
		Buffer: domain.BufferSnapshot{
			SessionID:   "shot1",
			Phase:       domain.BufferEditing,
			Visible:     true,
			DraftRev:    2,
			DraftText:   "这个语音缓冲模块先按方案 B 推进，明天下午发灰度并观察首字延迟。",
			LastSummary: "方案 A → 方案 B",
			CanUndo:     true,
			UndoLabelKey: "buffer.undoAI",
			DiffHighlights: []domain.CanvasSpan{
				{Text: "方案 B", Kind: "correction"},
			},
			InitialTarget: domain.ActiveAppContext{ProcessID: 100, AppName: "Cursor"},
			ActiveTarget:  domain.ActiveAppContext{ProcessID: 100, AppName: "Cursor"},
		},
	}, "方案 A → 方案 B")

	// 2. Dark conflict banner + switched app badge + return-to-initial button.
	saveShot("02-dark-conflict-switched.png", domain.AppSnapshot{
		Settings: zhBufferSettings(domain.ThemeDark),
		Buffer: domain.BufferSnapshot{
			SessionID:     "shot2",
			Phase:         domain.BufferEditing,
			Visible:       true,
			DraftRev:      3,
			DraftText:     "我刚把接口字段改成了 bufferRev，确认没问题的话今天合并。",
			CanUndo:       true,
			UndoLabelKey:  "buffer.undoAI",
			InitialTarget: domain.ActiveAppContext{ProcessID: 100, AppName: "Cursor"},
			ActiveTarget:  domain.ActiveAppContext{ProcessID: 200, AppName: "Slack"},
			Conflict: &domain.BufferConflict{
				BaseRev:  2,
				Proposed: "接口字段已统一为 draftRev，确认没问题今天合并。",
				Summary:  "bufferRev → draftRev",
			},
		},
	}, "草稿刚有改动")

	// 3. Dark append recording state (round 2 with faded draft summary + live transcript).
	saveShot("03-dark-append-recording.png", domain.AppSnapshot{
		Settings: zhBufferSettings(domain.ThemeDark),
		Capsule: domain.CapsuleState{
			Phase:       domain.CapsuleListening,
			Mode:        domain.HotkeyPTT,
			Duration:    9 * time.Second,
			Language:    "zh-CN",
			PartialText: "不对，把灰度时间改到后天上午十点，同时保留手动编辑的内容。",
			Levels:      []float32{0.2, 0.45, 0.78, 0.92, 0.65, 0.85, 0.55, 0.70, 0.40, 0.82, 0.60, 0.35},
		},
		Buffer: domain.BufferSnapshot{
			SessionID:     "shot3",
			Phase:         domain.BufferRecording,
			Visible:       true,
			DraftRev:      1,
			RoundCount:    2,
			DraftText:     "这个语音缓冲模块先按方案 B 推进，明天下午发灰度并观察首字延迟。",
			InitialTarget: domain.ActiveAppContext{ProcessID: 100, AppName: "Cursor"},
			ActiveTarget:  domain.ActiveAppContext{ProcessID: 100, AppName: "Cursor"},
		},
	}, "00:09")

	// 4. Light editing state.
	saveShot("04-light-editing.png", domain.AppSnapshot{
		Settings: zhBufferSettings(domain.ThemeLight),
		Buffer: domain.BufferSnapshot{
			SessionID:     "shot4",
			Phase:         domain.BufferEditing,
			Visible:       true,
			DraftRev:      2,
			DraftText:     "这个语音缓冲模块先按方案 B 推进，明天下午发灰度并观察首字延迟。",
			LastSummary:   "方案 A → 方案 B",
			CanUndo:       true,
			UndoLabelKey:  "buffer.undoAI",
			DiffHighlights: []domain.CanvasSpan{
				{Text: "方案 B", Kind: "correction"},
			},
			InitialTarget: domain.ActiveAppContext{ProcessID: 100, AppName: "Cursor"},
			ActiveTarget:  domain.ActiveAppContext{ProcessID: 100, AppName: "Cursor"},
		},
	}, "方案 A → 方案 B")
}
