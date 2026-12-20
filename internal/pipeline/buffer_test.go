package pipeline

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ybbapp/mypeless/internal/buffer"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/storage"
)

// Compile-time contract assertion required by W25.
var _ domain.BufferController = (*Controller)(nil)

type fakeBufferNative struct {
	mu           sync.Mutex
	active       domain.ActiveAppContext
	frontmost    domain.ActiveAppContext
	peekSeq      []domain.ActiveAppContext
	peekCalls    int
	activeCalls  int
	activatePID  int
	activateBID  string
	activateErr  error
	activateCnt  int
	injected     []domain.InjectionRequest
	injectErr    error
	injectStatus domain.OutputStatus
}

func (n *fakeBufferNative) ActiveApp(_ context.Context) (domain.ActiveAppContext, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.activeCalls++
	return n.active, nil
}

func (n *fakeBufferNative) PeekActiveApp(_ context.Context) (domain.ActiveAppContext, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.peekCalls++
	if len(n.peekSeq) > 0 {
		app := n.peekSeq[0]
		if len(n.peekSeq) > 1 {
			n.peekSeq = n.peekSeq[1:]
		}
		n.frontmost = app
		return app, nil
	}
	return n.frontmost, nil
}

func (n *fakeBufferNative) ActivateApp(_ context.Context, pid int, bundleID string) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.activateCnt++
	n.activatePID = pid
	n.activateBID = bundleID
	return n.activateErr
}

func (n *fakeBufferNative) SelectedText(_ context.Context, _ domain.ActiveAppContext) (string, error) {
	return "", nil
}

func (n *fakeBufferNative) InjectText(_ context.Context, req domain.InjectionRequest) (domain.InjectionResult, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.injected = append(n.injected, req)
	if n.injectErr != nil {
		status := n.injectStatus
		if status == "" {
			status = domain.OutputFailed
		}
		return domain.InjectionResult{Status: status}, n.injectErr
	}
	return domain.InjectionResult{
		Status:  domain.OutputInserted,
		Message: domain.Message{Key: "history.outputStatus.inserted"},
	}, nil
}

func (n *fakeBufferNative) Permissions(_ context.Context) (domain.PermissionStatus, error) {
	return domain.PermissionStatus{
		Microphone:    domain.PermissionGranted,
		Accessibility: domain.PermissionGranted,
	}, nil
}

func (n *fakeBufferNative) RequestPermission(_ context.Context, _ domain.Permission) (domain.PermissionState, error) {
	return domain.PermissionGranted, nil
}

func (n *fakeBufferNative) OpenPermissionSettings(_ context.Context, _ domain.Permission) error {
	return nil
}

func (n *fakeBufferNative) ClipboardRead(_ context.Context) (string, error) { return "", nil }
func (n *fakeBufferNative) ClipboardWrite(_ context.Context, _ string) error { return nil }

type fakeBufferSTT struct {
	mu      sync.Mutex
	outputs []string
	idx     int
}

func (s *fakeBufferSTT) Engine(domain.STTProvider) (domain.STTEngine, error) { return s, nil }
func (s *fakeBufferSTT) Engines() []domain.STTEngine                         { return []domain.STTEngine{s} }
func (s *fakeBufferSTT) ID() domain.STTProvider                              { return domain.STTAppleSpeech }
func (s *fakeBufferSTT) Name() string                                        { return "fake-stt" }
func (s *fakeBufferSTT) RequiresAPIKey() bool                                { return false }
func (s *fakeBufferSTT) SupportedLanguages() []string                        { return nil }
func (s *fakeBufferSTT) TestConnection(context.Context, domain.STTConfig) error {
	return nil
}
func (s *fakeBufferSTT) Transcribe(_ context.Context, _ domain.AudioBuffer, _ domain.TranscribeOptions) (domain.Transcription, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.idx >= len(s.outputs) {
		return domain.Transcription{Text: ""}, domain.ErrNoSpeech
	}
	txt := s.outputs[s.idx]
	s.idx++
	return domain.Transcription{Text: txt, Language: "zh-CN"}, nil
}

type fakeBufferMerger struct {
	mu      sync.Mutex
	calls   []buffer.MergeRequest
	handler func(context.Context, buffer.MergeRequest) (buffer.MergeResult, error)
	closed  bool
}

func (m *fakeBufferMerger) Merge(ctx context.Context, req buffer.MergeRequest) (buffer.MergeResult, error) {
	m.mu.Lock()
	m.calls = append(m.calls, req)
	fn := m.handler
	m.mu.Unlock()
	if fn != nil {
		return fn(ctx, req)
	}
	return buffer.MergeResult{
		MergedText: req.CurrentDraft + " -> " + req.NewSpeech,
		Mode:       buffer.ModeRevise,
		Summary:    "已合并",
		Driver:     "codex",
		Model:      "GPT-6 Luna",
	}, nil
}

func (m *fakeBufferMerger) Close() error {
	m.mu.Lock()
	m.closed = true
	m.mu.Unlock()
	return nil
}

func waitBufferCond(t *testing.T, desc string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", desc)
}

func newTestBufferController(t *testing.T, bufMode bool, sttOut []string, native *fakeBufferNative, merger *fakeBufferMerger) (*Controller, *storage.SQLiteStore) {
	t.Helper()
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	settings := domain.DefaultSettings()
	settings.VoiceBufferMode = bufMode
	settings.AutoInject = true
	if err := store.SaveSettings(context.Background(), settings); err != nil {
		t.Fatalf("save settings: %v", err)
	}

	audio := &fakeAudio{stopBuf: domain.AudioBuffer{Samples: []float32{0.1, -0.1}, Duration: time.Second}}
	stt := &fakeBufferSTT{outputs: sttOut}
	var m buffer.Merger
	if merger != nil {
		m = merger
	}
	ctrl := NewController(Deps{
		Store:                   store,
		Audio:                   audio,
		Native:                  native,
		STT:                     stt,
		BufferMerger:            m,
		BufferMergeTimeout:      2 * time.Second,
		BufferFocusWaitTimeout:  200 * time.Millisecond,
		BufferFocusPollInterval: 10 * time.Millisecond,
		BufferFocusSettleDelay:  5 * time.Millisecond,
		BufferSelfPID:           99999,
		SuccessResetDelay:       50 * time.Millisecond,
		ErrorResetDelay:         50 * time.Millisecond,
		CancelResetDelay:        50 * time.Millisecond,
	})
	t.Cleanup(func() { _ = ctrl.Stop(context.Background()) })
	return ctrl, store
}

func TestFastModeUnchangedWhenBufferDisabled(t *testing.T) {
	cursor := domain.ActiveAppContext{BundleID: "com.cursor", AppName: "Cursor", ProcessID: 101, TargetToken: "tok-cursor"}
	native := &fakeBufferNative{active: cursor, frontmost: cursor}
	ctrl, _ := newTestBufferController(t, false, []string{"快速直出"}, native, nil)

	if err := ctrl.StartRecording(context.Background(), domain.HotkeyPTT); err != nil {
		t.Fatalf("start: %v", err)
	}
	if err := ctrl.StopRecording(context.Background()); err != nil {
		t.Fatalf("stop: %v", err)
	}
	waitBufferCond(t, "fast mode injection", func() bool {
		native.mu.Lock()
		defer native.mu.Unlock()
		return len(native.injected) == 1
	})
	if native.injected[0].Text != "快速直出" {
		t.Fatalf("expected direct injection text, got %q", native.injected[0].Text)
	}
	if ctrl.BufferSnapshot().Visible || ctrl.BufferSnapshot().Phase != domain.BufferClosed {
		t.Fatalf("fast mode must keep buffer closed: %+v", ctrl.BufferSnapshot())
	}
}

func TestVoiceBufferModeMultiRoundMergeSkipRetry(t *testing.T) {
	cursor := domain.ActiveAppContext{BundleID: "com.cursor", AppName: "Cursor", ProcessID: 101, TargetToken: "tok-cursor"}
	native := &fakeBufferNative{active: cursor, frontmost: cursor}
	var attempt int
	mergeGate := make(chan struct{})
	merger := &fakeBufferMerger{
		handler: func(ctx context.Context, req buffer.MergeRequest) (buffer.MergeResult, error) {
			attempt++
			switch attempt {
			case 1:
				return buffer.MergeResult{
					MergedText: "这个模块用方案 B 实现",
					Mode:       buffer.ModeRevise,
					Summary:    "方案 A 改为方案 B",
					Driver:     "codex",
					Model:      "GPT-6 Luna",
				}, nil
			case 2:
				return buffer.MergeResult{}, errors.New("network down")
			case 3:
				return buffer.MergeResult{
					MergedText: "方案 B 定稿并补测试",
					Mode:       buffer.ModeAppend,
					Summary:    "补充测试",
					Driver:     "codex",
				}, nil
			default:
				select {
				case <-mergeGate:
				case <-ctx.Done():
					return buffer.MergeResult{}, ctx.Err()
				}
				return buffer.MergeResult{MergedText: "should be skipped"}, nil
			}
		},
	}
	ctrl, _ := newTestBufferController(t, true, []string{
		"这个模块用方案 A 实现",
		"不对，方案 A 改为方案 B",
		"补充测试",
		"再说一句用于跳过",
	}, native, merger)

	// Round 1: enters BufferEditing without auto-injecting.
	if err := ctrl.StartRecording(context.Background(), domain.HotkeyPTT); err != nil {
		t.Fatalf("r1 start: %v", err)
	}
	if err := ctrl.StopRecording(context.Background()); err != nil {
		t.Fatalf("r1 stop: %v", err)
	}
	waitBufferCond(t, "round 1 editing", func() bool {
		s := ctrl.BufferSnapshot()
		return s.Phase == domain.BufferEditing && s.Visible && s.DraftText == "这个模块用方案 A 实现"
	})
	if len(native.injected) != 0 {
		t.Fatalf("buffer mode must not auto-inject")
	}

	// Round 2: AI merge succeeds and enables UndoAI.
	if err := ctrl.StartRecording(context.Background(), domain.HotkeyPTT); err != nil {
		t.Fatalf("r2 start: %v", err)
	}
	if err := ctrl.StopRecording(context.Background()); err != nil {
		t.Fatalf("r2 stop: %v", err)
	}
	waitBufferCond(t, "round 2 merged", func() bool {
		s := ctrl.BufferSnapshot()
		return s.Phase == domain.BufferEditing && s.DraftText == "这个模块用方案 B 实现"
	})
	snap := ctrl.BufferSnapshot()
	if !snap.CanUndo || snap.UndoLabelKey != "buffer.undoAI" || snap.LastSummary != "方案 A 改为方案 B" {
		t.Fatalf("unexpected round 2 snapshot: %+v", snap)
	}

	// Round 3: AI fails -> safe verbatim fallback, then RetryBufferMerge succeeds.
	if err := ctrl.StartRecording(context.Background(), domain.HotkeyPTT); err != nil {
		t.Fatalf("r3 start: %v", err)
	}
	if err := ctrl.StopRecording(context.Background()); err != nil {
		t.Fatalf("r3 stop: %v", err)
	}
	waitBufferCond(t, "round 3 fallback", func() bool {
		s := ctrl.BufferSnapshot()
		return s.Phase == domain.BufferEditing && s.Message.Key == "buffer.mergeFailed"
	})
	if !strings.Contains(ctrl.BufferSnapshot().DraftText, "补充测试") {
		t.Fatalf("fallback must preserve spoken text: %q", ctrl.BufferSnapshot().DraftText)
	}
	if err := ctrl.RetryBufferMerge(context.Background()); err != nil {
		t.Fatalf("retry: %v", err)
	}
	waitBufferCond(t, "round 3 retry ok", func() bool {
		s := ctrl.BufferSnapshot()
		return s.Phase == domain.BufferEditing && s.DraftText == "方案 B 定稿并补测试"
	})

	// Round 4: in-flight merge skipped -> verbatim append.
	if err := ctrl.StartRecording(context.Background(), domain.HotkeyPTT); err != nil {
		t.Fatalf("r4 start: %v", err)
	}
	if err := ctrl.StopRecording(context.Background()); err != nil {
		t.Fatalf("r4 stop: %v", err)
	}
	waitBufferCond(t, "round 4 merging", func() bool {
		return ctrl.BufferSnapshot().Phase == domain.BufferMerging
	})
	if err := ctrl.SkipBufferMerge(context.Background()); err != nil {
		t.Fatalf("skip: %v", err)
	}
	close(mergeGate)
	waitBufferCond(t, "round 4 skipped", func() bool {
		s := ctrl.BufferSnapshot()
		return s.Phase == domain.BufferEditing && strings.Contains(s.DraftText, "再说一句用于跳过")
	})
}

func TestPinDictationToBuffer(t *testing.T) {
	cursor := domain.ActiveAppContext{BundleID: "com.cursor", AppName: "Cursor", ProcessID: 101}
	native := &fakeBufferNative{active: cursor, frontmost: cursor}
	ctrl, _ := newTestBufferController(t, false, []string{"临时转缓冲"}, native, nil)

	if err := ctrl.StartRecording(context.Background(), domain.HotkeyPTT); err != nil {
		t.Fatalf("start: %v", err)
	}
	if err := ctrl.PinDictationToBuffer(context.Background()); err != nil {
		t.Fatalf("pin: %v", err)
	}
	if err := ctrl.StopRecording(context.Background()); err != nil {
		t.Fatalf("stop: %v", err)
	}
	waitBufferCond(t, "pinned into buffer", func() bool {
		s := ctrl.BufferSnapshot()
		return s.Phase == domain.BufferEditing && s.Visible && s.DraftText == "临时转缓冲"
	})
	if len(native.injected) != 0 {
		t.Fatalf("pinned dictation must not auto-inject")
	}
}

func TestCommitBufferSendFocusReturnAndFailurePreservesDraft(t *testing.T) {
	cursor := domain.ActiveAppContext{BundleID: "com.cursor", AppName: "Cursor", ProcessID: 101, TargetToken: "tok-cursor"}
	slack := domain.ActiveAppContext{BundleID: "com.slack", AppName: "Slack", ProcessID: 202}
	native := &fakeBufferNative{active: cursor, frontmost: cursor}
	ctrl, store := newTestBufferController(t, true, []string{"草稿内容"}, native, nil)

	// Record round 1 in Cursor.
	if err := ctrl.StartRecording(context.Background(), domain.HotkeyPTT); err != nil {
		t.Fatalf("start: %v", err)
	}
	if err := ctrl.StopRecording(context.Background()); err != nil {
		t.Fatalf("stop: %v", err)
	}
	waitBufferCond(t, "editing", func() bool { return ctrl.BufferSnapshot().Phase == domain.BufferEditing })

	// Case 1: User switched to Slack, then pinned back to Cursor -> ActivateApp called & polled.
	native.mu.Lock()
	native.frontmost = slack
	native.peekSeq = []domain.ActiveAppContext{slack}
	native.mu.Unlock()
	if err := ctrl.RefreshBufferActiveTarget(context.Background()); err != nil {
		t.Fatalf("refresh: %v", err)
	}
	if ctrl.BufferSnapshot().ActiveTarget.BundleID != "com.slack" {
		t.Fatalf("expected active target Slack, got %+v", ctrl.BufferSnapshot().ActiveTarget)
	}
	if err := ctrl.SetBufferTargetPinned(context.Background(), true); err != nil {
		t.Fatalf("pin target: %v", err)
	}
	if ctrl.BufferSnapshot().ActiveTarget.BundleID != "com.cursor" || !ctrl.BufferSnapshot().TargetPinned {
		t.Fatalf("expected pinned back to Cursor, got %+v", ctrl.BufferSnapshot().ActiveTarget)
	}

	// Simulate frontmost switching back to Cursor on poll after ActivateApp.
	native.mu.Lock()
	native.peekSeq = []domain.ActiveAppContext{slack, cursor}
	native.mu.Unlock()

	// Case 1a: InjectText fails (ErrSecureField) -> MUST preserve draft & stay visible in BufferError.
	native.mu.Lock()
	native.injectErr = domain.ErrSecureField
	native.mu.Unlock()
	if err := ctrl.CommitBufferSend(context.Background(), "草稿内容-终稿"); !errors.Is(err, domain.ErrSecureField) {
		t.Fatalf("expected ErrSecureField, got %v", err)
	}
	snap := ctrl.BufferSnapshot()
	if snap.Phase != domain.BufferError || !snap.Visible || snap.DraftText != "草稿内容-终稿" {
		t.Fatalf("failed send must keep draft and stay visible: %+v", snap)
	}
	if native.activateCnt != 1 || native.activatePID != 101 || native.activateBID != "com.cursor" {
		t.Fatalf("expected ActivateApp to Cursor (101), got cnt=%d pid=%d bid=%q", native.activateCnt, native.activatePID, native.activateBID)
	}

	// Case 1b: Retry succeeds when already frontmost on Cursor -> no extra ActivateApp needed.
	native.mu.Lock()
	native.injectErr = nil
	native.frontmost = cursor
	native.peekSeq = []domain.ActiveAppContext{cursor}
	native.mu.Unlock()
	if err := ctrl.CommitBufferSend(context.Background(), "草稿内容-终稿"); err != nil {
		t.Fatalf("retry send failed: %v", err)
	}
	snap = ctrl.BufferSnapshot()
	if snap.Phase != domain.BufferClosed || snap.Visible || snap.DraftText != "" {
		t.Fatalf("successful send should close and clear buffer: %+v", snap)
	}
	if native.activateCnt != 1 {
		t.Fatalf("expected no extra ActivateApp when already frontmost, got %d", native.activateCnt)
	}
	page, err := store.SearchHistory(context.Background(), domain.HistoryQuery{Limit: 5})
	if err != nil || len(page.Entries) != 1 || page.Entries[0].ProcessedText != "草稿内容-终稿" {
		t.Fatalf("expected sent text saved to history, err=%v entries=%+v", err, page.Entries)
	}
}

func TestCommitBufferSendUnpinnedSwitchedAppAndExitedTarget(t *testing.T) {
	cursor := domain.ActiveAppContext{BundleID: "com.cursor", AppName: "Cursor", ProcessID: 101, TargetToken: "tok-cursor"}
	slack := domain.ActiveAppContext{BundleID: "com.slack", AppName: "Slack", ProcessID: 202}
	native := &fakeBufferNative{active: cursor, frontmost: cursor}
	ctrl, _ := newTestBufferController(t, true, []string{"发给 Slack", "原应用已退出"}, native, nil)

	// Unpinned switch to Slack -> injects directly to Slack without ActivateApp.
	if err := ctrl.StartRecording(context.Background(), domain.HotkeyPTT); err != nil {
		t.Fatalf("r1 start: %v", err)
	}
	if err := ctrl.StopRecording(context.Background()); err != nil {
		t.Fatalf("r1 stop: %v", err)
	}
	waitBufferCond(t, "r1 editing", func() bool { return ctrl.BufferSnapshot().Phase == domain.BufferEditing })

	native.mu.Lock()
	native.frontmost = slack
	native.peekSeq = []domain.ActiveAppContext{slack}
	native.mu.Unlock()
	if err := ctrl.RefreshBufferActiveTarget(context.Background()); err != nil {
		t.Fatalf("refresh: %v", err)
	}
	if err := ctrl.CommitBufferSend(context.Background(), "发给 Slack"); err != nil {
		t.Fatalf("send to slack failed: %v", err)
	}
	if native.activateCnt != 0 {
		t.Fatalf("unpinned send to current frontmost Slack must not call ActivateApp, got %d", native.activateCnt)
	}
	if got := native.injected[0].Target; got.BundleID != "com.slack" || got.TargetToken != "" {
		t.Fatalf("expected switched target Slack with cleared TargetToken, got %+v", got)
	}

	// Pinned target exited (ActivateApp returns ErrNotFound) -> preserves draft & stays visible.
	native.mu.Lock()
	native.active = cursor
	native.frontmost = cursor
	native.peekSeq = nil
	native.mu.Unlock()
	if err := ctrl.StartRecording(context.Background(), domain.HotkeyPTT); err != nil {
		t.Fatalf("r2 start: %v", err)
	}
	if err := ctrl.StopRecording(context.Background()); err != nil {
		t.Fatalf("r2 stop: %v", err)
	}
	waitBufferCond(t, "r2 editing", func() bool { return ctrl.BufferSnapshot().Phase == domain.BufferEditing })

	native.mu.Lock()
	native.frontmost = slack
	native.activateErr = domain.ErrNotFound
	native.mu.Unlock()
	if err := ctrl.CommitBufferSend(context.Background(), "原应用已退出"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
	snap := ctrl.BufferSnapshot()
	if snap.Phase != domain.BufferError || !snap.Visible || snap.DraftText != "原应用已退出" {
		t.Fatalf("exited target must preserve draft and show error: %+v", snap)
	}
}

func TestPipelineEditDuringMergeTriggersConflictAndBusyGuard(t *testing.T) {
	cursor := domain.ActiveAppContext{BundleID: "com.cursor", AppName: "Cursor", ProcessID: 101}
	native := &fakeBufferNative{active: cursor, frontmost: cursor}
	gate := make(chan struct{})
	merger := &fakeBufferMerger{
		handler: func(ctx context.Context, req buffer.MergeRequest) (buffer.MergeResult, error) {
			<-gate
			return buffer.MergeResult{MergedText: "AI 改写", Summary: "AI 改", Driver: "codex"}, nil
		},
	}
	ctrl, _ := newTestBufferController(t, true, []string{"初稿", "追加"}, native, merger)

	_ = ctrl.StartRecording(context.Background(), domain.HotkeyPTT)
	_ = ctrl.StopRecording(context.Background())
	waitBufferCond(t, "editing", func() bool { return ctrl.BufferSnapshot().Phase == domain.BufferEditing })

	_ = ctrl.StartRecording(context.Background(), domain.HotkeyPTT)
	_ = ctrl.StopRecording(context.Background())
	waitBufferCond(t, "merging", func() bool { return ctrl.BufferSnapshot().Phase == domain.BufferMerging })

	// Concurrent StartBufferRecording while merging is rejected with ErrBusy.
	if err := ctrl.StartBufferRecording(context.Background()); !errors.Is(err, domain.ErrBusy) {
		t.Fatalf("expected ErrBusy while merging, got %v", err)
	}

	// User types during merge -> AI result triggers conflict without overwriting.
	_ = ctrl.ApplyBufferEdit(context.Background(), "用户手改")
	close(gate)
	waitBufferCond(t, "conflict", func() bool { return ctrl.BufferSnapshot().Conflict != nil })
	snap := ctrl.BufferSnapshot()
	if snap.DraftText != "用户手改" || snap.Conflict.Proposed != "AI 改写" {
		t.Fatalf("unexpected conflict state: %+v", snap)
	}
}
