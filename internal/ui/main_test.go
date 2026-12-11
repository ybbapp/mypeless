package ui

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo"
	mygoui "github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/i18n"
)

type fakeController struct {
	mu           sync.Mutex
	snap         domain.AppSnapshot
	subs         map[int]chan domain.AppSnapshot
	nextSubID    int
	history      []domain.HistoryEntry
	nextHistID   int64
	dict         []domain.DictionaryEntry
	nextDictID   int64
	corrections  []domain.CorrectionRule
	nextCorrID   int64
	scenes       []domain.Scene
	appStyles    []domain.AppStyleRule
	nextStyleID  int64
	devices      []domain.AudioDevice
	secrets      map[string][]byte
	llmModels    []string
	sttTestErr   error
	llmTestErr   error

	// Recorded calls for assertions
	startedModes       []domain.HotkeyMode
	stoppedCount       int
	cancelledCount     int
	openAskCount       int
	languageCalls      []domain.Language
	themeCalls         []domain.Theme
	updateSettingsCall []domain.Settings
	requestedPerms     []domain.Permission
	openedPermSettings []domain.Permission
	testedSTT          []domain.STTConfig
	testedLLM          []domain.LLMConfig
}

func newFakeController(onboardingComplete bool) *fakeController {
	cfg := domain.DefaultSettings()
	cfg.OnboardingComplete = onboardingComplete
	cfg.LLM = domain.LLMConfig{
		Provider: "openai",
		BaseURL:  "https://api.openai.com/v1",
		Model:    "gpt-4o-mini",
	}
	cfg.AutoPolish = true

	now := time.Date(2026, 12, 11, 14, 30, 0, 0, time.UTC)

	return &fakeController{
		snap: domain.AppSnapshot{
			Revision:        1,
			LibraryRevision: 1,
			Settings:        cfg,
			Capsule: domain.CapsuleState{
				Phase:  domain.CapsuleIdle,
				Levels: []float32{0.1, 0.3, 0.6, 0.4, 0.2},
			},
			Permissions: domain.PermissionStatus{
				Microphone:        domain.PermissionGranted,
				Accessibility:     domain.PermissionNotDetermined,
				InputMonitoring:   domain.PermissionDenied,
				SpeechRecognition: domain.PermissionNotDetermined,
			},
		},
		subs: make(map[int]chan domain.AppSnapshot),
		history: []domain.HistoryEntry{
			{
				ID:            1,
				CreatedAt:     now.Add(-15 * time.Minute),
				RawText:       "um hey team let's ship the release today",
				ProcessedText: "Hey team, let's ship the release today.",
				Duration:      4 * time.Second,
				Mode:          domain.HotkeyPTT,
				Provider:      domain.STTAppleSpeech,
				AppName:       "Slack",
				SceneID:       string(domain.ScenePolish),
				SceneName:     "Polish",
				OutputStatus:  domain.OutputInserted,
			},
			{
				ID:            2,
				CreatedAt:     now.Add(-2 * time.Hour),
				RawText:       "please review the pr for auth middleware",
				ProcessedText: "Please review the PR for the authentication middleware.",
				Duration:      6 * time.Second,
				Mode:          domain.HotkeyPTT,
				Provider:      domain.STTOpenAI,
				AppName:       "Cursor",
				SceneID:       string(domain.SceneCodeComment),
				SceneName:     "Code Comments",
				OutputStatus:  domain.OutputCopied,
			},
		},
		nextHistID: 3,
		dict: []domain.DictionaryEntry{
			{ID: 1, Word: "Mypeless", Category: "Product", Weight: 1.5, Pronunciation: "my-puh-less", Aliases: []string{"mypless"}},
			{ID: 2, Word: "PureGo", Category: "Tech", Weight: 1.2},
		},
		nextDictID: 3,
		corrections: []domain.CorrectionRule{
			{ID: 1, Pattern: "my pay less", Replacement: "Mypeless", Enabled: true},
		},
		nextCorrID: 2,
		scenes: []domain.Scene{
			{ID: string(domain.ScenePolish), Kind: domain.ScenePolish, Name: "Polish", Builtin: true, Prompt: "Clean up fillers and punctuation."},
			{ID: string(domain.SceneEmail), Kind: domain.SceneEmail, Name: "Email", Builtin: true, Prompt: "Format as a clear email."},
			{ID: string(domain.SceneCodeComment), Kind: domain.SceneCodeComment, Name: "Code Comments", Builtin: true, Prompt: "Write concise technical comments."},
			{ID: string(domain.SceneTranslation), Kind: domain.SceneTranslation, Name: "Translation", Builtin: true, Prompt: "Translate naturally."},
			{ID: string(domain.SceneMeetingNotes), Kind: domain.SceneMeetingNotes, Name: "Meeting Notes", Builtin: true, Prompt: "Organize into decisions and actions."},
			{ID: string(domain.SceneSocialReply), Kind: domain.SceneSocialReply, Name: "Social Reply", Builtin: true, Prompt: "Conversational reply."},
		},
		appStyles: []domain.AppStyleRule{
			{ID: 1, AppName: "Slack", BundleID: "com.tinyspeck.slackmacgap", SceneID: string(domain.ScenePolish), Instructions: "Keep tone concise.", Enabled: true},
		},
		nextStyleID: 2,
		devices: []domain.AudioDevice{
			{ID: "builtin-mic", Name: "MacBook Pro Microphone", Default: true},
			{ID: "airpods", Name: "AirPods Pro"},
		},
		secrets:   make(map[string][]byte),
		llmModels: []string{"gpt-4o-mini", "gpt-4.1", "claude-sonnet-4"},
	}
}

func (f *fakeController) publishLocked(bumpLibrary bool) {
	f.snap.Revision++
	if bumpLibrary {
		f.snap.LibraryRevision++
	}
	snap := f.snap
	for _, ch := range f.subs {
		select {
		case ch <- snap:
		default:
			select {
			case <-ch:
			default:
			}
			ch <- snap
		}
	}
}

func (f *fakeController) Snapshot() domain.AppSnapshot {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.snap
}

func (f *fakeController) Subscribe(ctx context.Context) <-chan domain.AppSnapshot {
	f.mu.Lock()
	id := f.nextSubID
	f.nextSubID++
	ch := make(chan domain.AppSnapshot, 4)
	ch <- f.snap
	f.subs[id] = ch
	f.mu.Unlock()

	go func() {
		<-ctx.Done()
		f.mu.Lock()
		delete(f.subs, id)
		close(ch)
		f.mu.Unlock()
	}()
	return ch
}

func (f *fakeController) StartRecording(_ context.Context, mode domain.HotkeyMode) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.startedModes = append(f.startedModes, mode)
	f.snap.Capsule.Phase = domain.CapsuleListening
	f.snap.Capsule.Mode = mode
	f.snap.Capsule.Levels = []float32{0.4, 0.7, 0.9, 0.6}
	f.publishLocked(false)
	return nil
}

func (f *fakeController) StopRecording(_ context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stoppedCount++
	f.snap.Capsule.Phase = domain.CapsuleIdle
	f.publishLocked(false)
	return nil
}

func (f *fakeController) CancelRecording(_ context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cancelledCount++
	f.snap.Capsule.Phase = domain.CapsuleCancelled
	f.publishLocked(false)
	return nil
}

func (f *fakeController) OpenAsk(_ context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.openAskCount++
	return nil
}

func (f *fakeController) SubmitAsk(context.Context, string, string) error { return nil }
func (f *fakeController) CancelAsk(context.Context, string) error         { return nil }
func (f *fakeController) CloseAsk(context.Context, string) error          { return nil }
func (f *fakeController) ExecuteAskAction(context.Context, domain.AskActionRequest) (domain.InjectionResult, error) {
	return domain.InjectionResult{}, nil
}

func (f *fakeController) UpdateSettings(_ context.Context, settings domain.Settings) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.updateSettingsCall = append(f.updateSettingsCall, settings)
	f.snap.Settings = settings
	f.publishLocked(false)
	return nil
}

func (f *fakeController) SetLanguage(_ context.Context, language domain.Language) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.languageCalls = append(f.languageCalls, language)
	f.snap.Settings.Language = language
	f.publishLocked(false)
	return nil
}

func (f *fakeController) SetTheme(_ context.Context, theme domain.Theme) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.themeCalls = append(f.themeCalls, theme)
	f.snap.Settings.Theme = theme
	f.publishLocked(false)
	return nil
}

func (f *fakeController) ListAudioDevices(_ context.Context) ([]domain.AudioDevice, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.devices), nil
}

func (f *fakeController) HasCredential(_ context.Context, key string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	_, ok := f.secrets[key]
	return ok, nil
}

func (f *fakeController) SetCredential(_ context.Context, key string, value []byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.secrets[key] = slices.Clone(value)
	return nil
}

func (f *fakeController) DeleteCredential(_ context.Context, key string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.secrets, key)
	return nil
}

func (f *fakeController) TestSTTConnection(_ context.Context, config domain.STTConfig) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.testedSTT = append(f.testedSTT, config)
	return f.sttTestErr
}

func (f *fakeController) TestLLMConnection(_ context.Context, config domain.LLMConfig) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.testedLLM = append(f.testedLLM, config)
	return f.llmTestErr
}

func (f *fakeController) ListLLMModels(_ context.Context, _ domain.LLMConfig) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.llmModels), nil
}

func (f *fakeController) CheckPermissions(_ context.Context) (domain.PermissionStatus, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.snap.Permissions, nil
}

func (f *fakeController) RequestPermission(_ context.Context, p domain.Permission) (domain.PermissionState, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requestedPerms = append(f.requestedPerms, p)
	switch p {
	case domain.PermissionMicrophone:
		f.snap.Permissions.Microphone = domain.PermissionGranted
	case domain.PermissionAccessibility:
		f.snap.Permissions.Accessibility = domain.PermissionGranted
	case domain.PermissionInputMonitoring:
		f.snap.Permissions.InputMonitoring = domain.PermissionGranted
	case domain.PermissionSpeechRecognition:
		f.snap.Permissions.SpeechRecognition = domain.PermissionGranted
	}
	f.publishLocked(false)
	return domain.PermissionGranted, nil
}

func (f *fakeController) OpenPermissionSettings(_ context.Context, p domain.Permission) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.openedPermSettings = append(f.openedPermSettings, p)
	return nil
}

func (f *fakeController) CreateHistory(_ context.Context, entry domain.HistoryEntry) (domain.HistoryEntry, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	entry.ID = f.nextHistID
	f.nextHistID++
	f.history = append([]domain.HistoryEntry{entry}, f.history...)
	f.publishLocked(true)
	return entry, nil
}

func (f *fakeController) GetHistory(_ context.Context, id int64) (domain.HistoryEntry, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, h := range f.history {
		if h.ID == id {
			return h, nil
		}
	}
	return domain.HistoryEntry{}, domain.ErrNotFound
}

func (f *fakeController) UpdateHistory(_ context.Context, entry domain.HistoryEntry) (domain.HistoryEntry, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i, h := range f.history {
		if h.ID == entry.ID {
			f.history[i] = entry
			f.publishLocked(true)
			return entry, nil
		}
	}
	return domain.HistoryEntry{}, domain.ErrNotFound
}

func (f *fakeController) DeleteHistory(_ context.Context, id int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i, h := range f.history {
		if h.ID == id {
			f.history = slices.Delete(f.history, i, i+1)
			f.publishLocked(true)
			return nil
		}
	}
	return domain.ErrNotFound
}

func (f *fakeController) ClearHistory(_ context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.history = nil
	f.publishLocked(true)
	return nil
}

func (f *fakeController) SearchHistory(_ context.Context, query domain.HistoryQuery) (domain.HistoryPage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	q := strings.ToLower(strings.TrimSpace(query.Search))
	var matched []domain.HistoryEntry
	for _, h := range f.history {
		if q == "" || strings.Contains(strings.ToLower(h.RawText), q) || strings.Contains(strings.ToLower(h.ProcessedText), q) {
			matched = append(matched, h)
		}
	}
	total := len(matched)
	if query.Limit > 0 && len(matched) > query.Limit {
		matched = matched[:query.Limit]
	}
	return domain.HistoryPage{Entries: matched, Total: total}, nil
}

func (f *fakeController) HistoryStats(_ context.Context, _ domain.HistoryQuery) (domain.HistoryStats, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var stats domain.HistoryStats
	stats.TotalRecordings = len(f.history)
	for _, h := range f.history {
		txt := h.ProcessedText
		if txt == "" {
			txt = h.RawText
		}
		stats.TotalWords += len(strings.Fields(txt))
		stats.TotalDuration += h.Duration
	}
	return stats, nil
}

func (f *fakeController) ListDictionary(_ context.Context) ([]domain.DictionaryEntry, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.dict), nil
}

func (f *fakeController) GetDictionaryEntry(_ context.Context, id int64) (domain.DictionaryEntry, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, d := range f.dict {
		if d.ID == id {
			return d, nil
		}
	}
	return domain.DictionaryEntry{}, domain.ErrNotFound
}

func (f *fakeController) CreateDictionaryEntry(_ context.Context, entry domain.DictionaryEntry) (domain.DictionaryEntry, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	entry.ID = f.nextDictID
	f.nextDictID++
	f.dict = append(f.dict, entry)
	f.publishLocked(true)
	return entry, nil
}

func (f *fakeController) UpdateDictionaryEntry(_ context.Context, entry domain.DictionaryEntry) (domain.DictionaryEntry, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i, d := range f.dict {
		if d.ID == entry.ID {
			f.dict[i] = entry
			f.publishLocked(true)
			return entry, nil
		}
	}
	return domain.DictionaryEntry{}, domain.ErrNotFound
}

func (f *fakeController) DeleteDictionaryEntry(_ context.Context, id int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i, d := range f.dict {
		if d.ID == id {
			f.dict = slices.Delete(f.dict, i, i+1)
			f.publishLocked(true)
			return nil
		}
	}
	return domain.ErrNotFound
}

func (f *fakeController) ListCorrections(_ context.Context) ([]domain.CorrectionRule, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.corrections), nil
}

func (f *fakeController) GetCorrection(_ context.Context, id int64) (domain.CorrectionRule, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, c := range f.corrections {
		if c.ID == id {
			return c, nil
		}
	}
	return domain.CorrectionRule{}, domain.ErrNotFound
}

func (f *fakeController) CreateCorrection(_ context.Context, rule domain.CorrectionRule) (domain.CorrectionRule, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	rule.ID = f.nextCorrID
	f.nextCorrID++
	f.corrections = append(f.corrections, rule)
	f.publishLocked(true)
	return rule, nil
}

func (f *fakeController) UpdateCorrection(_ context.Context, rule domain.CorrectionRule) (domain.CorrectionRule, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i, c := range f.corrections {
		if c.ID == rule.ID {
			f.corrections[i] = rule
			f.publishLocked(true)
			return rule, nil
		}
	}
	return domain.CorrectionRule{}, domain.ErrNotFound
}

func (f *fakeController) DeleteCorrection(_ context.Context, id int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i, c := range f.corrections {
		if c.ID == id {
			f.corrections = slices.Delete(f.corrections, i, i+1)
			f.publishLocked(true)
			return nil
		}
	}
	return domain.ErrNotFound
}

func (f *fakeController) ImportDictionary(_ context.Context, format domain.DictionaryFormat, src io.Reader, preview bool) (domain.DictionaryImportReport, error) {
	raw, err := io.ReadAll(src)
	if err != nil {
		return domain.DictionaryImportReport{}, err
	}
	var rep domain.DictionaryImportReport
	f.mu.Lock()
	defer f.mu.Unlock()

	switch format {
	case domain.DictionaryJSON:
		var doc domain.DictionaryFile
		if err := json.Unmarshal(raw, &doc); err != nil {
			return rep, err
		}
		for _, w := range doc.Words {
			if strings.TrimSpace(w.Word) == "" {
				rep.SkippedInvalid++
				continue
			}
			rep.Accepted++
			if !preview {
				w.ID = f.nextDictID
				f.nextDictID++
				f.dict = append(f.dict, w)
			}
		}
	case domain.DictionaryTXT:
		for _, line := range strings.Split(string(raw), "\n") {
			w := strings.TrimSpace(line)
			if w == "" {
				continue
			}
			rep.Accepted++
			if !preview {
				f.dict = append(f.dict, domain.DictionaryEntry{ID: f.nextDictID, Word: w})
				f.nextDictID++
			}
		}
	default:
		return rep, errors.New("unsupported format")
	}
	if !preview && rep.Accepted > 0 {
		f.publishLocked(true)
	}
	return rep, nil
}

func (f *fakeController) ExportDictionary(_ context.Context, format domain.DictionaryFormat, dst io.Writer) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch format {
	case domain.DictionaryJSON:
		return json.NewEncoder(dst).Encode(domain.DictionaryFile{
			Version:     1,
			Words:       f.dict,
			Corrections: f.corrections,
		})
	case domain.DictionaryCSV:
		w := csv.NewWriter(dst)
		_ = w.Write([]string{"type", "word", "category"})
		for _, e := range f.dict {
			_ = w.Write([]string{"dictionary", e.Word, e.Category})
		}
		w.Flush()
		return w.Error()
	default:
		return errors.New("unsupported export format")
	}
}

func (f *fakeController) ListScenes(_ context.Context) ([]domain.Scene, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.scenes), nil
}

func (f *fakeController) GetScene(_ context.Context, id string) (domain.Scene, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, sc := range f.scenes {
		if sc.ID == id {
			return sc, nil
		}
	}
	return domain.Scene{}, domain.ErrNotFound
}

func (f *fakeController) SaveScene(_ context.Context, scene domain.Scene) (domain.Scene, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if scene.ID == "" {
		scene.ID = fmt.Sprintf("custom-%d", len(f.scenes)+1)
		scene.UpdatedAt = time.Now()
		f.scenes = append(f.scenes, scene)
		f.publishLocked(true)
		return scene, nil
	}
	for i, sc := range f.scenes {
		if sc.ID == scene.ID {
			scene.UpdatedAt = time.Now()
			f.scenes[i] = scene
			f.publishLocked(true)
			return scene, nil
		}
	}
	return domain.Scene{}, domain.ErrNotFound
}

func (f *fakeController) DeleteScene(_ context.Context, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i, sc := range f.scenes {
		if sc.ID == id {
			f.scenes = slices.Delete(f.scenes, i, i+1)
			f.publishLocked(true)
			return nil
		}
	}
	return domain.ErrNotFound
}

func (f *fakeController) ListAppStyleRules(_ context.Context) ([]domain.AppStyleRule, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.appStyles), nil
}

func (f *fakeController) GetAppStyleRule(_ context.Context, id int64) (domain.AppStyleRule, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, r := range f.appStyles {
		if r.ID == id {
			return r, nil
		}
	}
	return domain.AppStyleRule{}, domain.ErrNotFound
}

func (f *fakeController) SaveAppStyleRule(_ context.Context, rule domain.AppStyleRule) (domain.AppStyleRule, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if rule.ID == 0 {
		rule.ID = f.nextStyleID
		f.nextStyleID++
		f.appStyles = append(f.appStyles, rule)
		f.publishLocked(true)
		return rule, nil
	}
	for i, r := range f.appStyles {
		if r.ID == rule.ID {
			f.appStyles[i] = rule
			f.publishLocked(true)
			return rule, nil
		}
	}
	return domain.AppStyleRule{}, domain.ErrNotFound
}

func (f *fakeController) DeleteAppStyleRule(_ context.Context, id int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i, r := range f.appStyles {
		if r.ID == id {
			f.appStyles = slices.Delete(f.appStyles, i, i+1)
			f.publishLocked(true)
			return nil
		}
	}
	return domain.ErrNotFound
}

type fakeFileDialogs struct {
	openPath  string
	openData  []byte
	savedPath string
	written   map[string][]byte
}

func (d *fakeFileDialogs) OpenFile(string, []mygo.FileFilter) (string, error) {
	return d.openPath, nil
}
func (d *fakeFileDialogs) SaveFile(string, string, []mygo.FileFilter) (string, error) {
	return d.savedPath, nil
}
func (d *fakeFileDialogs) ReadFile(string) ([]byte, error) { return d.openData, nil }
func (d *fakeFileDialogs) WriteFile(p string, data []byte) error {
	if d.written == nil {
		d.written = make(map[string][]byte)
	}
	d.written[p] = slices.Clone(data)
	return nil
}

func waitFor(t *testing.T, tt *mygoui.Tester, desc string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		tt.Frame()
		if cond() {
			return
		}
		runtime.Gosched()
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s; visible texts: %q", desc, tt.Texts())
}

func assertNoReactiveBugs(t *testing.T, tt *mygoui.Tester) {
	t.Helper()
	if u := tt.Untracked(); len(u) > 0 {
		t.Errorf("untracked reads: %v", u)
	}
	if w := tt.OwnedWrites(); len(w) > 0 {
		t.Errorf("owned writes: %v", w)
	}
	if s := tt.StaticEffects(); len(s) > 0 {
		t.Errorf("static effects: %v", s)
	}
}

func newTestOptions(ctrl *fakeController, page Page, clip *[]string) MainViewOptions {
	return MainViewOptions{
		InitialPage:       page,
		PermissionService: NewControllerPermissionService(ctrl),
		FileDialogs: &fakeFileDialogs{
			openPath:  "import.json",
			openData:  []byte(`{"version":1,"words":[{"word":"Antigravity","category":"AI"}]}`),
			savedPath: "export.json",
		},
		ClipboardWriter: func(s string) {
			if clip != nil {
				*clip = append(*clip, s)
			}
		},
		Now: func() time.Time {
			return time.Date(2026, 12, 11, 14, 45, 0, 0, time.UTC)
		},
	}
}

func TestOnboardingFlowAndSkip(t *testing.T) {
	ctrl := newFakeController(false)
	tr := &i18n.Translator{}
	tt := mygoui.NewTester(NewMainView(ctrl, tr, newTestOptions(ctrl, PageHome, nil)), 980, 680)

	waitFor(t, tt, "welcome screen", func() bool {
		return tt.HasText("Welcome to Mypeless")
	})

	// Step 0 -> Step 1 (Permissions)
	if err := tt.Click("Next"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "permissions step", func() bool {
		return tt.HasText("System Permissions")
	})

	// Request Accessibility permission
	if err := tt.Click("Grant permission Accessibility"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "accessibility requested", func() bool {
		ctrl.mu.Lock()
		defer ctrl.mu.Unlock()
		return len(ctrl.requestedPerms) == 1 && ctrl.requestedPerms[0] == domain.PermissionAccessibility
	})

	// Step 1 -> Step 2 (STT & Hotkey)
	if err := tt.Click("Next"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "STT step", func() bool {
		return tt.HasText("Test Connection")
	})

	if err := tt.Click("Test Connection"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "STT connection ok", func() bool {
		return tt.HasText("Connection successful")
	})

	// Step 2 -> Step 3 (Complete)
	if err := tt.Click("Next"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "complete step", func() bool {
		return tt.HasText("You're all set!")
	})

	// Finish onboarding
	if err := tt.Click("Get Started"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "main workspace after onboarding", func() bool {
		return ctrl.Snapshot().Settings.OnboardingComplete && tt.HasText("Current Configuration")
	})

	// Also verify Skip flow on fresh controller
	ctrlSkip := newFakeController(false)
	ttSkip := mygoui.NewTester(NewMainView(ctrlSkip, tr, newTestOptions(ctrlSkip, PageHome, nil)), 980, 680)
	waitFor(t, ttSkip, "onboarding skip button", func() bool {
		return ttSkip.HasText("Skip")
	})
	if err := ttSkip.Click("Skip"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, ttSkip, "onboarding skipped", func() bool {
		return ctrlSkip.Snapshot().Settings.OnboardingComplete && ttSkip.HasText("Current Configuration")
	})

	assertNoReactiveBugs(t, tt)
	assertNoReactiveBugs(t, ttSkip)
}

func TestSidebarNavigationAndLanguageThemeSwitch(t *testing.T) {
	ctrl := newFakeController(true)
	tr := &i18n.Translator{}
	nav := &Navigator{}
	opts := newTestOptions(ctrl, PageHome, nil)
	opts.Navigator = nav
	tt := mygoui.NewTester(NewMainView(ctrl, tr, opts), 980, 680)

	waitFor(t, tt, "home metrics", func() bool {
		return tt.HasText("Current Configuration") && tt.HasText("Hey team, let's ship the release today.")
	})

	// Navigate via sidebar labels
	for _, tc := range []struct {
		navLabel string
		wantText string
	}{
		{"History", "Clear All History"},
		{"Dictionary", "Words"},
		{"Scenes", "Built-in Scenes"},
		{"Settings", "General"},
		{"Home", "Current Configuration"},
	} {
		if err := tt.Click(tc.navLabel); err != nil {
			t.Fatalf("click %s: %v", tc.navLabel, err)
		}
		waitFor(t, tt, tc.wantText, func() bool { return tt.HasText(tc.wantText) })
	}

	// External Navigator switch
	nav.Navigate(PageSettings)
	waitFor(t, tt, "settings via navigator", func() bool { return tt.HasText("Launch at Startup") })

	// Switch theme to Dark
	if err := tt.Click("Dark"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "dark theme saved", func() bool {
		return ctrl.Snapshot().Settings.Theme == domain.ThemeDark
	})

	// Switch language to Chinese
	if err := tt.Click("简体中文"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "chinese UI labels", func() bool {
		return ctrl.Snapshot().Settings.Language == domain.LanguageChinese && tt.HasText("历史记录") && tt.HasText("通用")
	})

	// Switch back to English via header quick toggle ("语言" is the accessible label in zh)
	if err := tt.Click("EN"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "english UI restored", func() bool {
		return ctrl.Snapshot().Settings.Language == domain.LanguageEnglish && tt.HasText("Settings")
	})

	assertNoReactiveBugs(t, tt)
}

func TestHistorySearchAndDelete(t *testing.T) {
	ctrl := newFakeController(true)
	tr := &i18n.Translator{}
	var copied []string
	tt := mygoui.NewTester(NewMainView(ctrl, tr, newTestOptions(ctrl, PageHistory, &copied)), 980, 680)

	waitFor(t, tt, "history entries", func() bool {
		return tt.HasText("Hey team, let's ship the release today.") && tt.HasText("Please review the PR for the authentication middleware.")
	})

	// Copy entry 1
	if err := tt.Click("Copy 1"); err != nil {
		t.Fatal(err)
	}
	if len(copied) != 1 || copied[0] != "Hey team, let's ship the release today." {
		t.Fatalf("unexpected copied content: %v", copied)
	}

	// Search filters results
	if err := tt.Click("Search history..."); err != nil {
		t.Fatal(err)
	}
	tt.Type("middleware")
	waitFor(t, tt, "filtered history", func() bool {
		return tt.HasText("Please review the PR for the authentication middleware.") && !tt.HasText("Hey team, let's ship the release today.")
	})

	// Clear search by pressing Escape
	tt.Key(0, mygoui.KeyEscape)
	waitFor(t, tt, "restored history", func() bool {
		return tt.HasText("Hey team, let's ship the release today.")
	})

	// Delete entry 1 with confirmation
	if err := tt.Click("Delete entry 1"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "delete confirmation dialog", func() bool {
		return tt.HasText("Delete this recording from history?")
	})
	if err := tt.Click("Delete"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "entry 1 deleted", func() bool {
		return !tt.HasText("Hey team, let's ship the release today.")
	})

	assertNoReactiveBugs(t, tt)
}

func TestDictionaryAddAndImportPreview(t *testing.T) {
	ctrl := newFakeController(true)
	tr := &i18n.Translator{}
	tt := mygoui.NewTester(NewMainView(ctrl, tr, newTestOptions(ctrl, PageDictionary, nil)), 980, 680)

	waitFor(t, tt, "dictionary words loaded", func() bool {
		return tt.HasText("Mypeless") && tt.HasText("PureGo")
	})

	// Add a word
	if err := tt.Click("Word"); err != nil {
		t.Fatal(err)
	}
	tt.Type("VoiceKit")
	if err := tt.Click("Category"); err != nil {
		t.Fatal(err)
	}
	tt.Type("Framework")
	if err := tt.Click("Add Word"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "VoiceKit word added", func() bool {
		return tt.HasText("VoiceKit")
	})

	// Import preview + confirm
	if err := tt.Click("Import dictionary"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "import dialog open", func() bool {
		return tt.HasText("Choose dictionary import file")
	})
	if err := tt.Click("Choose dictionary import file"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "import preview accepted", func() bool {
		return tt.HasText("Accepted: 1")
	})
	if err := tt.Click("Import"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "imported word visible", func() bool {
		return tt.HasText("Antigravity")
	})

	assertNoReactiveBugs(t, tt)
}

func TestSettingsUpdateCredentialsAndModels(t *testing.T) {
	ctrl := newFakeController(true)
	tr := &i18n.Translator{}
	tt := mygoui.NewTester(NewMainView(ctrl, tr, newTestOptions(ctrl, PageSettings, nil)), 980, 680)

	waitFor(t, tt, "settings general tab", func() bool {
		return tt.HasText("Launch at Startup")
	})

	// Toggle OpenAtLogin
	if err := tt.Click("Launch at Startup"); err != nil {
		t.Fatal(err)
	}

	// Switch to AI Polish tab
	if err := tt.Click("AI Polish"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "AI Polish tab visible", func() bool {
		return tt.HasText("Fetch available models")
	})

	// Save LLM API key
	if err := tt.Click("LLM API Key"); err != nil {
		t.Fatal(err)
	}
	tt.Type("sk-test-123456")
	if err := tt.Click("Save LLM Key"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "LLM key stored in fake keychain", func() bool {
		ok, _ := ctrl.HasCredential(context.Background(), "llm.api_key")
		return ok && tt.HasText("API key saved in Keychain")
	})

	// Fetch models & Test LLM Connection
	if err := tt.Click("Fetch available models"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "models listed", func() bool {
		return tt.HasText("gpt-4.1") && tt.HasText("claude-sonnet-4")
	})
	if err := tt.Click("gpt-4.1"); err != nil {
		t.Fatal(err)
	}

	if err := tt.Click("Test Connection"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "LLM test connection ok", func() bool {
		return tt.HasText("Connection successful")
	})

	// Save Settings
	if err := tt.Click("Save Settings"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "settings persisted", func() bool {
		s := ctrl.Snapshot().Settings
		return s.OpenAtLogin && s.LLM.Model == "gpt-4.1"
	})

	assertNoReactiveBugs(t, tt)
}

func TestSettingsShortcutRecorderAndAppleSpeechLocale(t *testing.T) {
	ctrl := newFakeController(true)
	tr := &i18n.Translator{}
	tt := mygoui.NewTester(NewMainView(ctrl, tr, newTestOptions(ctrl, PageSettings, nil)), 980, 680)

	// Switch to Shortcuts tab and record a shortcut by pressing keys directly.
	if err := tt.Click("Shortcuts"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "shortcuts tab visible", func() bool {
		return tt.HasText("Start dictation")
	})

	if err := tt.Click("Start dictation Shortcut"); err != nil {
		t.Fatal(err)
	}
	tt.KeyPress(mygoui.Super|mygoui.Shift, mygoui.KeyA)
	tt.Advance(100 * time.Millisecond)
	_ = os.MkdirAll("/tmp/mypeless-ui-main-screenshots", 0o755)
	var b1 bytes.Buffer
	_ = png.Encode(&b1, tt.Image())
	_ = os.WriteFile("/tmp/mypeless-ui-main-screenshots/settings-shortcuts-light.png", b1.Bytes(), 0o644)

	// Also verify switching to Speech Recognition sets a concrete Apple Speech locale automatically.
	if err := tt.Click("Speech Recognition"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "apple speech concrete locale shown", func() bool {
		return tt.HasText("English (United States) — en-US")
	})
	tt.Advance(100 * time.Millisecond)
	var b2 bytes.Buffer
	_ = png.Encode(&b2, tt.Image())
	_ = os.WriteFile("/tmp/mypeless-ui-main-screenshots/settings-stt-light.png", b2.Bytes(), 0o644)

	if err := tt.Click("Save Settings"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "recorded shortcut and apple locale saved", func() bool {
		s := ctrl.Snapshot().Settings
		if s.STT.Language != "en-US" || len(s.Hotkeys.Bindings) != 1 {
			return false
		}
		b := s.Hotkeys.Bindings[0]
		return b.Mode == domain.HotkeyPTT && b.Key == "KeyA" && len(b.Modifiers) == 2
	})

	assertNoReactiveBugs(t, tt)
}

type fakeMicMonitor struct {
	mu      sync.Mutex
	started int
	stopped int
	ch      chan float32
}

func (f *fakeMicMonitor) Start(_ context.Context, _ string) (<-chan float32, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.started++
	f.ch = make(chan float32, 8)
	return f.ch, nil
}

func (f *fakeMicMonitor) Stop() {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.ch != nil {
		close(f.ch)
		f.ch = nil
		f.stopped++
	}
}

func (f *fakeMicMonitor) push(level float32) {
	f.mu.Lock()
	ch := f.ch
	f.mu.Unlock()
	if ch != nil {
		ch <- level
	}
}

func TestMicMonitorAndIPhoneContinuityAssistant(t *testing.T) {
	ctrl := newFakeController(true)
	// Simulate Mac mini with only a virtual audio driver (eqMac Export) and zero physical mics.
	ctrl.devices = []domain.AudioDevice{
		{ID: "EQMOutputExport", Name: "eqMac Export ", Default: true, Virtual: true},
	}
	tr := &i18n.Translator{}

	devEvents := make(chan struct{}, 2)
	mon := &fakeMicMonitor{}
	soundOpened := 0
	btOpened := 0
	btOn := true
	wifiOn := true

	var scanMu sync.Mutex
	scanCalls := 0
	scanReport := ContinuityScanReport{
		ScannedAt:        time.Date(2026, 12, 12, 1, 25, 0, 0, time.UTC),
		BluetoothOn:      &btOn,
		WiFiOn:           &wifiOn,
		PhysicalMicCount: 0,
		VirtualMicCount:  1,
		Devices: []ContinuityDevice{
			{ID: "bt:1", Name: "鱼@iPhone", Model: "iPhone", Status: ContinuityKnownNearby, Transport: "bluetooth"},
			{ID: "bt:2", Name: "鱼@iPhoneSE", Model: "iPhone", Status: ContinuityKnownNearby, Transport: "bluetooth"},
		},
	}

	opts := newTestOptions(ctrl, PageHome, nil)
	opts.MicMonitor = mon
	opts.WatchAudioDevices = func(ctx context.Context) <-chan struct{} { return devEvents }
	opts.ScanContinuityDevices = func(ctx context.Context) (ContinuityScanReport, error) {
		scanMu.Lock()
		defer scanMu.Unlock()
		scanCalls++
		rep := scanReport
		rep.ScannedAt = rep.ScannedAt.Add(time.Duration(scanCalls) * time.Second)
		return rep, nil
	}
	opts.OpenSoundSettings = func() error { soundOpened++; return nil }
	opts.OpenBluetoothSettings = func() error { btOpened++; return nil }

	tt := mygoui.NewTester(NewMainView(ctrl, tr, opts), 980, 680)

	// Home should show the no-physical-mic banner even though a virtual device exists,
	// and automatically mention the scanned Apple devices.
	waitFor(t, tt, "no-mic banner with scanned devices on home", func() bool {
		return tt.HasText("No physical microphone detected — scan for your iPhone via Continuity") &&
			tt.HasText("Found 2 Apple device(s) nearby (鱼@iPhone). Open the Continuity scanner to connect.")
	})
	_ = os.MkdirAll("/tmp/mypeless-ui-main-screenshots", 0o755)
	var homeBuf bytes.Buffer
	_ = png.Encode(&homeBuf, tt.Image())
	_ = os.WriteFile("/tmp/mypeless-ui-main-screenshots/home-no-mic-light.png", homeBuf.Bytes(), 0o644)

	// Clicking "Set up iPhone Continuity" jumps straight to the Continuity Scanner in Settings.
	if err := tt.Click("Set up iPhone Continuity"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "continuity scanner and discovered devices visible", func() bool {
		return tt.HasText("iPhone Continuity Device Scanner") &&
			tt.HasText("Bluetooth: On") &&
			tt.HasText("Wi-Fi: On") &&
			tt.HasText("鱼@iPhone") &&
			tt.HasText("鱼@iPhoneSE")
	})
	var guideBuf bytes.Buffer
	_ = png.Encode(&guideBuf, tt.Image())
	_ = os.WriteFile("/tmp/mypeless-ui-main-screenshots/settings-mic-continuity-light.png", guideBuf.Bytes(), 0o644)

	// Sound and Bluetooth shortcut buttons work.
	if err := tt.Click("Continuity Open Sound Settings"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("Continuity Open Bluetooth Settings"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "sound and bluetooth settings opened", func() bool {
		return soundOpened == 1 && btOpened == 1
	})

	// Simulate iPhoneSE waking up as an active Continuity microphone and user clicking Scan Devices.
	ctrl.mu.Lock()
	ctrl.devices = []domain.AudioDevice{
		{ID: "iphone-cont-1", Name: "iPhoneSE Microphone", Default: true, Continuity: true},
	}
	ctrl.mu.Unlock()
	scanMu.Lock()
	scanReport.PhysicalMicCount = 1
	scanReport.VirtualMicCount = 0
	scanReport.Devices = []ContinuityDevice{
		{ID: "iphone-cont-1", Name: "iPhoneSE Microphone", Model: "iPhone Mic", Status: ContinuityReady, Transport: "continuity", Connected: true},
		{ID: "bt:1", Name: "鱼@iPhone", Model: "iPhone", Status: ContinuityKnownNearby, Transport: "bluetooth"},
	}
	scanMu.Unlock()

	if err := tt.Click("Scan Devices"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "iPhone Continuity mic detected as ready", func() bool {
		return tt.HasText("iPhone Continuity: iPhoneSE Microphone")
	})

	// Open scanner toggle when mic exists and verify one-click Use Microphone selects device.
	if err := tt.Click("Scan iPhone Continuity"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "Use Microphone button visible", func() bool {
		return tt.HasText("Use Microphone")
	})
	if err := tt.Click("Use iPhoneSE Microphone"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "AudioDeviceID saved to iPhoneSE", func() bool {
		return ctrl.Snapshot().Settings.AudioDeviceID == "iphone-cont-1"
	})

	// Start live microphone test and push speech-level audio energy.
	if err := tt.Click("Test Microphone"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "mic monitor started", func() bool {
		mon.mu.Lock()
		defer mon.mu.Unlock()
		return mon.started == 1
	})
	mon.push(0.18)
	waitFor(t, tt, "audio signal detected", func() bool {
		return tt.HasText("Audio signal detected — microphone is working properly.")
	})
	var testBuf bytes.Buffer
	_ = png.Encode(&testBuf, tt.Image())
	_ = os.WriteFile("/tmp/mypeless-ui-main-screenshots/settings-mic-live-test-light.png", testBuf.Bytes(), 0o644)

	// Stop live microphone test.
	if err := tt.Click("Stop Test"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "mic monitor stopped", func() bool {
		mon.mu.Lock()
		defer mon.mu.Unlock()
		return mon.stopped == 1
	})

	assertNoReactiveBugs(t, tt)
}

func TestScenesAndAppStyles(t *testing.T) {
	ctrl := newFakeController(true)
	tr := &i18n.Translator{}
	tt := mygoui.NewTester(NewMainView(ctrl, tr, newTestOptions(ctrl, PageScenes, nil)), 980, 680)

	waitFor(t, tt, "scenes loaded", func() bool {
		return tt.HasText("Built-in Scenes") && tt.HasText("Clean up speech while keeping its meaning.")
	})

	// Create custom scene
	if err := tt.Click("New scene"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("Scene name"); err != nil {
		t.Fatal(err)
	}
	tt.Type("Standup")
	if err := tt.Click("Instructions"); err != nil {
		t.Fatal(err)
	}
	tt.Type("Summarize yesterday, today, blockers.")
	if err := tt.Click("Save and activate"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "custom scene saved & activated", func() bool {
		return tt.HasText("Standup") && strings.HasPrefix(ctrl.Snapshot().Settings.DefaultSceneID, "custom-")
	})

	// Switch to App Styles tab
	if err := tt.Click("App Styles"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "app styles loaded", func() bool {
		return tt.HasText("com.tinyspeck.slackmacgap")
	})

	if err := tt.Click("App name"); err != nil {
		t.Fatal(err)
	}
	tt.Type("Linear")
	if err := tt.Click("Bundle ID"); err != nil {
		t.Fatal(err)
	}
	tt.Type("com.linear")
	if err := tt.Click("Save"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "new app style saved", func() bool {
		return tt.HasText("Linear") && tt.HasText("com.linear")
	})

	assertNoReactiveBugs(t, tt)
}

func TestTrayViewStateTransitions(t *testing.T) {
	tr := &i18n.Translator{}
	snap := domain.AppSnapshot{
		Settings: domain.DefaultSettings(),
		Capsule:  domain.CapsuleState{Phase: domain.CapsuleIdle},
	}

	vIdle := computeTrayView(tr, snap)
	if vIdle.RecordLabel != "Start dictation" || !vIdle.RecordEnable || vIdle.StatusLabel != "Ready to record" {
		t.Fatalf("unexpected idle tray view: %+v", vIdle)
	}

	snap.Capsule.Phase = domain.CapsuleListening
	vListen := computeTrayView(tr, snap)
	if vListen.RecordLabel != "Stop recording" || !vListen.RecordStop || vListen.StatusLabel != "Listening…" {
		t.Fatalf("unexpected listening tray view: %+v", vListen)
	}

	snap.Capsule.Phase = domain.CapsulePolishing
	snap.Settings.Language = domain.LanguageChinese
	vPolish := computeTrayView(tr, snap)
	if vPolish.RecordEnable || vPolish.StatusLabel != "正在润色…" || vPolish.QuitLabel != "退出 Mypeless" {
		t.Fatalf("unexpected polishing zh tray view: %+v", vPolish)
	}

	// Verify generated tray icon is a valid 32x32 PNG
	iconBytes := defaultTrayIconPNG()
	cfg, err := png.DecodeConfig(bytes.NewReader(iconBytes))
	if err != nil {
		t.Fatalf("decode tray icon: %v", err)
	}
	if cfg.Width != 32 || cfg.Height != 32 {
		t.Fatalf("unexpected tray icon size: %dx%d", cfg.Width, cfg.Height)
	}
}

func TestMainViewsScreenshots(t *testing.T) {
	outDir := "/tmp/mypeless-ui-main-screenshots"
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatal(err)
	}

	tr := &i18n.Translator{}

	cases := []struct {
		name       string
		onboarding bool
		page       Page
		dark       bool
		readyText  string
	}{
		{name: "home-light.png", onboarding: true, page: PageHome, dark: false, readyText: "Current Configuration"},
		{name: "home-dark.png", onboarding: true, page: PageHome, dark: true, readyText: "Current Configuration"},
		{name: "history-light.png", onboarding: true, page: PageHistory, dark: false, readyText: "Hey team, let's ship the release today."},
		{name: "dictionary-light.png", onboarding: true, page: PageDictionary, dark: false, readyText: "Mypeless"},
		{name: "scenes-light.png", onboarding: true, page: PageScenes, dark: false, readyText: "Built-in Scenes"},
		{name: "settings-light.png", onboarding: true, page: PageSettings, dark: false, readyText: "Launch at Startup"},
		{name: "onboarding-light.png", onboarding: false, page: PageHome, dark: false, readyText: "Welcome to Mypeless"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctrl := newFakeController(tc.onboarding)
			if tc.dark {
				ctrl.snap.Settings.Theme = domain.ThemeDark
			} else {
				ctrl.snap.Settings.Theme = domain.ThemeLight
			}

			var tt *mygoui.Tester
			if tc.dark {
				tt = mygoui.NewTesterWith(NewMainView(ctrl, tr, newTestOptions(ctrl, tc.page, nil)), 980, 680, mygoui.TesterOptions{Dark: true})
			} else {
				tt = mygoui.NewTester(NewMainView(ctrl, tr, newTestOptions(ctrl, tc.page, nil)), 980, 680)
			}

			waitFor(t, tt, tc.name+" content", func() bool {
				return tt.HasText(tc.readyText)
			})
			tt.Advance(200 * time.Millisecond)

			img := tt.Image()
			bounds := img.Bounds()
			if bounds.Dx() != 980 || bounds.Dy() != 680 {
				t.Fatalf("screenshot %s size = %dx%d, want 980x680", tc.name, bounds.Dx(), bounds.Dy())
			}

			// Verify non-blank multi-color render
			first := img.RGBAAt(0, 0)
			distinct := 0
			for y := 0; y < bounds.Dy(); y += 8 {
				for x := 0; x < bounds.Dx(); x += 8 {
					if img.RGBAAt(x, y) != first {
						distinct++
					}
				}
			}
			if distinct < 50 {
				t.Fatalf("screenshot %s looks blank/monochrome (distinct sampled pixels=%d)", tc.name, distinct)
			}

			dst := filepath.Join(outDir, tc.name)
			var buf bytes.Buffer
			if err := png.Encode(&buf, img); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(dst, buf.Bytes(), 0o644); err != nil {
				t.Fatal(err)
			}
			assertNoReactiveBugs(t, tt)
		})
	}
}
