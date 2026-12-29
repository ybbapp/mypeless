package overlay

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/domain"
)

type fakeController struct {
	domain.ProviderCommands
	domain.SyncCommands
	mu      sync.Mutex
	snap    domain.AppSnapshot
	subs    map[int]chan domain.AppSnapshot
	nextSub int

	startCalls           []domain.HotkeyMode
	visualSelectExits    int
	stopCalls            int
	cancelCalls          int
	skipPolishCall       int
	resetCanvasCall      int
	cycleLangCall        int
	copyResultCall       int
	insertHereCall       int
	returnTargetCall     int
	insertOriginalCall   int
	copyRecoveryCalls    int
	dismissRecoveryCalls int
	insertRecoveryCalls  int
	copiedRecoveryText   string
}

func newFakeController(initial domain.AppSnapshot) *fakeController {
	if initial.Settings.Language == "" {
		initial.Settings = domain.DefaultSettings()
	}
	if initial.Capsule.Phase == "" {
		initial.Capsule.Phase = domain.CapsuleIdle
	}
	return &fakeController{
		snap: initial,
		subs: make(map[int]chan domain.AppSnapshot),
	}
}

func (f *fakeController) Snapshot() domain.AppSnapshot {
	f.mu.Lock()
	defer f.mu.Unlock()
	return cloneSnapshot(f.snap)
}

func (f *fakeController) Subscribe(ctx context.Context) <-chan domain.AppSnapshot {
	ch := make(chan domain.AppSnapshot, 8)
	f.mu.Lock()
	id := f.nextSub
	f.nextSub++
	f.subs[id] = ch
	initial := cloneSnapshot(f.snap)
	f.mu.Unlock()

	ch <- initial

	go func() {
		<-ctx.Done()
		f.mu.Lock()
		if sub, ok := f.subs[id]; ok {
			delete(f.subs, id)
			close(sub)
		}
		f.mu.Unlock()
	}()

	return ch
}

func (f *fakeController) Publish(update func(*domain.AppSnapshot)) {
	f.mu.Lock()
	update(&f.snap)
	f.snap.Revision++
	published := cloneSnapshot(f.snap)
	subs := make([]chan domain.AppSnapshot, 0, len(f.subs))
	for _, ch := range f.subs {
		subs = append(subs, ch)
	}
	f.mu.Unlock()

	for _, ch := range subs {
		select {
		case ch <- published:
		default:
			// Drop stale buffered item and send latest, matching controller contract.
			select {
			case <-ch:
			default:
			}
			select {
			case ch <- published:
			default:
			}
		}
	}
}

func cloneSnapshot(s domain.AppSnapshot) domain.AppSnapshot {
	if s.Capsule.Levels != nil {
		lv := make([]float32, len(s.Capsule.Levels))
		copy(lv, s.Capsule.Levels)
		s.Capsule.Levels = lv
	}
	return s
}

func (f *fakeController) StartRecording(_ context.Context, mode domain.HotkeyMode) error {
	f.mu.Lock()
	f.startCalls = append(f.startCalls, mode)
	f.mu.Unlock()
	return nil
}

func (f *fakeController) ExitVisualSelect() {
	f.Publish(func(snap *domain.AppSnapshot) {
		f.visualSelectExits++
		snap.Capsule.VisualSelect = nil
	})
}

func (f *fakeController) StopRecording(_ context.Context) error {
	f.mu.Lock()
	f.stopCalls++
	f.mu.Unlock()
	return nil
}

func (f *fakeController) CancelRecording(_ context.Context) error {
	f.mu.Lock()
	f.cancelCalls++
	f.mu.Unlock()
	return nil
}

func (f *fakeController) SkipPolish(context.Context) error {
	f.mu.Lock()
	f.skipPolishCall++
	f.mu.Unlock()
	return nil
}

func (f *fakeController) ResetCanvasSession(context.Context) error {
	f.mu.Lock()
	f.resetCanvasCall++
	f.mu.Unlock()
	return nil
}

func (f *fakeController) CopyCapsuleResult(context.Context) error {
	f.mu.Lock()
	f.copyResultCall++
	f.mu.Unlock()
	return nil
}

func (f *fakeController) InsertCapsuleResultHere(context.Context) error {
	f.mu.Lock()
	f.insertHereCall++
	f.mu.Unlock()
	return nil
}

func (f *fakeController) ReturnToTargetApp(context.Context) error {
	f.mu.Lock()
	f.returnTargetCall++
	f.mu.Unlock()
	return nil
}

func (f *fakeController) InsertCapsuleResultIntoOriginal(context.Context) error {
	f.mu.Lock()
	f.insertOriginalCall++
	f.mu.Unlock()
	return nil
}

func (f *fakeController) CopyRecoveryResult(context.Context) error {
	f.mu.Lock()
	f.copyRecoveryCalls++
	f.copiedRecoveryText = f.snap.Recovery.Text
	f.mu.Unlock()
	return nil
}

func (f *fakeController) DismissRecovery(context.Context) error {
	f.mu.Lock()
	f.dismissRecoveryCalls++
	f.mu.Unlock()
	f.Publish(func(s *domain.AppSnapshot) {
		s.Recovery = domain.RecoveryState{}
	})
	return nil
}

func (f *fakeController) InsertRecoveryIntoOrigin(context.Context) error {
	f.mu.Lock()
	f.insertRecoveryCalls++
	f.mu.Unlock()
	return nil
}

func (f *fakeController) CycleSTTLanguage(context.Context) error {
	f.mu.Lock()
	f.cycleLangCall++
	f.mu.Unlock()
	return nil
}

func (f *fakeController) UpdateSettings(_ context.Context, settings domain.Settings) error {
	f.Publish(func(s *domain.AppSnapshot) { s.Settings = settings })
	return nil
}

func (f *fakeController) SetLanguage(_ context.Context, language domain.Language) error {
	f.Publish(func(s *domain.AppSnapshot) { s.Settings.Language = language })
	return nil
}

func (f *fakeController) SetTheme(_ context.Context, theme domain.Theme) error {
	f.Publish(func(s *domain.AppSnapshot) { s.Settings.Theme = theme })
	return nil
}

func (f *fakeController) ListAudioDevices(context.Context) ([]domain.AudioDevice, error) {
	return nil, nil
}
func (f *fakeController) HasCredential(context.Context, string) (bool, error) { return false, nil }
func (f *fakeController) SetCredential(context.Context, string, []byte) error { return nil }
func (f *fakeController) DeleteCredential(context.Context, string) error      { return nil }
func (f *fakeController) TestSTTConnection(context.Context, domain.STTConfig) error {
	return nil
}
func (f *fakeController) TestLLMConnection(context.Context, domain.LLMConfig) error {
	return nil
}
func (f *fakeController) ListLLMModels(context.Context, domain.LLMConfig) ([]string, error) {
	return nil, nil
}
func (f *fakeController) CheckPermissions(context.Context) (domain.PermissionStatus, error) {
	return domain.PermissionStatus{}, nil
}
func (f *fakeController) RequestPermission(context.Context, domain.Permission) (domain.PermissionState, error) {
	return domain.PermissionGranted, nil
}
func (f *fakeController) OpenPermissionSettings(context.Context, domain.Permission) error {
	return nil
}

func (f *fakeController) CreateHistory(context.Context, domain.HistoryEntry) (domain.HistoryEntry, error) {
	return domain.HistoryEntry{}, nil
}
func (f *fakeController) GetHistory(context.Context, int64) (domain.HistoryEntry, error) {
	return domain.HistoryEntry{}, domain.ErrNotFound
}
func (f *fakeController) UpdateHistory(context.Context, domain.HistoryEntry) (domain.HistoryEntry, error) {
	return domain.HistoryEntry{}, nil
}
func (f *fakeController) DeleteHistory(context.Context, int64) error { return nil }
func (f *fakeController) ClearHistory(context.Context) error         { return nil }
func (f *fakeController) SearchHistory(context.Context, domain.HistoryQuery) (domain.HistoryPage, error) {
	return domain.HistoryPage{}, nil
}
func (f *fakeController) HistoryStats(context.Context, domain.HistoryQuery) (domain.HistoryStats, error) {
	return domain.HistoryStats{}, nil
}

func (f *fakeController) ListScenes(context.Context) ([]domain.Scene, error) { return nil, nil }
func (f *fakeController) GetScene(context.Context, string) (domain.Scene, error) {
	return domain.Scene{}, domain.ErrNotFound
}
func (f *fakeController) SaveScene(context.Context, domain.Scene) (domain.Scene, error) {
	return domain.Scene{}, nil
}
func (f *fakeController) DeleteScene(context.Context, string) error { return nil }
func (f *fakeController) ResetScene(context.Context, string) error  { return nil }

func (f *fakeController) ListAppStyleRules(context.Context) ([]domain.AppStyleRule, error) {
	return nil, nil
}
func (f *fakeController) GetAppStyleRule(context.Context, int64) (domain.AppStyleRule, error) {
	return domain.AppStyleRule{}, domain.ErrNotFound
}
func (f *fakeController) SaveAppStyleRule(context.Context, domain.AppStyleRule) (domain.AppStyleRule, error) {
	return domain.AppStyleRule{}, nil
}
func (f *fakeController) DeleteAppStyleRule(context.Context, int64) error { return nil }

func (f *fakeController) CancelCalls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.cancelCalls
}

func (f *fakeController) SkipPolishCalls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.skipPolishCall
}

func (f *fakeController) CycleSTTLanguageCalls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.cycleLangCall
}

func (f *fakeController) CopyResultCalls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.copyResultCall
}

func (f *fakeController) InsertHereCalls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.insertHereCall
}

func (f *fakeController) ReturnTargetCalls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.returnTargetCall
}

func (f *fakeController) InsertOriginalCalls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.insertOriginalCall
}

func waitUntil(t *testing.T, tester *ui.Tester, timeout time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		tester.Frame()
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	tester.Frame()
	if !cond() {
		t.Fatalf("condition not met within %v (texts=%q)", timeout, tester.Texts())
	}
}

func waitCond(t *testing.T, timeout time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	if !cond() {
		t.Fatalf("async condition not met within %v", timeout)
	}
}

func assertCleanReactivity(t *testing.T, tester *ui.Tester) {
	t.Helper()
	if got := tester.Untracked(); len(got) > 0 {
		t.Errorf("unexpected untracked signal reads: %v", got)
	}
	if got := tester.OwnedWrites(); len(got) > 0 {
		t.Errorf("unexpected owned writes: %v", got)
	}
	if got := tester.StaticEffects(); len(got) > 0 {
		t.Errorf("unexpected static effects/watches: %v", got)
	}
}
