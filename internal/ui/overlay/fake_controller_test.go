package overlay

import (
	"context"
	"io"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/domain"
)

type fakeSubmitCall struct {
	SessionID string
	Question  string
}

type fakeController struct {
	mu       sync.Mutex
	snap     domain.AppSnapshot
	subs     map[int]chan domain.AppSnapshot
	nextSub  int
	actionFn func(ctx context.Context, req domain.AskActionRequest) (domain.InjectionResult, error)

	startCalls   []domain.HotkeyMode
	stopCalls    int
	cancelCalls  int
	openAskCalls int
	submitCalls  []fakeSubmitCall
	cancelAskIDs []string
	closeAskIDs  []string
	actionCalls  []domain.AskActionRequest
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
	if s.Ask != nil {
		askCopy := *s.Ask
		if s.Ask.Messages != nil {
			askCopy.Messages = make([]domain.AskMessage, len(s.Ask.Messages))
			copy(askCopy.Messages, s.Ask.Messages)
		}
		if s.Ask.Actions != nil {
			askCopy.Actions = make([]domain.AskAction, len(s.Ask.Actions))
			copy(askCopy.Actions, s.Ask.Actions)
		}
		s.Ask = &askCopy
	}
	return s
}

func (f *fakeController) StartRecording(_ context.Context, mode domain.HotkeyMode) error {
	f.mu.Lock()
	f.startCalls = append(f.startCalls, mode)
	f.mu.Unlock()
	return nil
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

func (f *fakeController) OpenAsk(_ context.Context) error {
	f.mu.Lock()
	f.openAskCalls++
	f.mu.Unlock()
	return nil
}

func (f *fakeController) SubmitAsk(_ context.Context, sessionID, question string) error {
	f.mu.Lock()
	f.submitCalls = append(f.submitCalls, fakeSubmitCall{SessionID: sessionID, Question: question})
	f.mu.Unlock()
	return nil
}

func (f *fakeController) CancelAsk(_ context.Context, sessionID string) error {
	f.mu.Lock()
	f.cancelAskIDs = append(f.cancelAskIDs, sessionID)
	f.mu.Unlock()
	return nil
}

func (f *fakeController) CloseAsk(_ context.Context, sessionID string) error {
	f.mu.Lock()
	f.closeAskIDs = append(f.closeAskIDs, sessionID)
	f.mu.Unlock()
	return nil
}

func (f *fakeController) ExecuteAskAction(ctx context.Context, request domain.AskActionRequest) (domain.InjectionResult, error) {
	f.mu.Lock()
	f.actionCalls = append(f.actionCalls, request)
	fn := f.actionFn
	f.mu.Unlock()
	if fn != nil {
		return fn(ctx, request)
	}
	return domain.InjectionResult{Status: domain.OutputCopied}, nil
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
func (f *fakeController) DeleteCredential(context.Context, string) error    { return nil }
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

func (f *fakeController) ListDictionary(context.Context) ([]domain.DictionaryEntry, error) {
	return nil, nil
}
func (f *fakeController) GetDictionaryEntry(context.Context, int64) (domain.DictionaryEntry, error) {
	return domain.DictionaryEntry{}, domain.ErrNotFound
}
func (f *fakeController) CreateDictionaryEntry(context.Context, domain.DictionaryEntry) (domain.DictionaryEntry, error) {
	return domain.DictionaryEntry{}, nil
}
func (f *fakeController) UpdateDictionaryEntry(context.Context, domain.DictionaryEntry) (domain.DictionaryEntry, error) {
	return domain.DictionaryEntry{}, nil
}
func (f *fakeController) DeleteDictionaryEntry(context.Context, int64) error { return nil }
func (f *fakeController) ListCorrections(context.Context) ([]domain.CorrectionRule, error) {
	return nil, nil
}
func (f *fakeController) GetCorrection(context.Context, int64) (domain.CorrectionRule, error) {
	return domain.CorrectionRule{}, domain.ErrNotFound
}
func (f *fakeController) CreateCorrection(context.Context, domain.CorrectionRule) (domain.CorrectionRule, error) {
	return domain.CorrectionRule{}, nil
}
func (f *fakeController) UpdateCorrection(context.Context, domain.CorrectionRule) (domain.CorrectionRule, error) {
	return domain.CorrectionRule{}, nil
}
func (f *fakeController) DeleteCorrection(context.Context, int64) error { return nil }
func (f *fakeController) ImportDictionary(context.Context, domain.DictionaryFormat, io.Reader, bool) (domain.DictionaryImportReport, error) {
	return domain.DictionaryImportReport{}, nil
}
func (f *fakeController) ExportDictionary(context.Context, domain.DictionaryFormat, io.Writer) error {
	return nil
}

func (f *fakeController) ListScenes(context.Context) ([]domain.Scene, error) { return nil, nil }
func (f *fakeController) GetScene(context.Context, string) (domain.Scene, error) {
	return domain.Scene{}, domain.ErrNotFound
}
func (f *fakeController) SaveScene(context.Context, domain.Scene) (domain.Scene, error) {
	return domain.Scene{}, nil
}
func (f *fakeController) DeleteScene(context.Context, string) error { return nil }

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

func (f *fakeController) SubmitCalls() []fakeSubmitCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]fakeSubmitCall(nil), f.submitCalls...)
}

func (f *fakeController) CancelAskCalls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.cancelAskIDs...)
}

func (f *fakeController) CloseAskCalls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.closeAskIDs...)
}

func (f *fakeController) ActionCalls() []domain.AskActionRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]domain.AskActionRequest(nil), f.actionCalls...)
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
