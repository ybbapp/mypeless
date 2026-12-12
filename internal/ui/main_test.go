package ui

import (
	"bytes"
	"context"
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	mygoui "github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/i18n"
)

type fakeController struct {
	mu          sync.Mutex
	snap        domain.AppSnapshot
	subs        map[int]chan domain.AppSnapshot
	nextSubID   int
	history     []domain.HistoryEntry
	nextHistID  int64
	scenes      []domain.Scene
	appStyles   []domain.AppStyleRule
	nextStyleID int64
	devices     []domain.AudioDevice
	secrets     map[string][]byte
	llmModels   []string
	sttTestErr  error
	llmTestErr  error

	// Recorded calls for assertions
	startedModes       []domain.HotkeyMode
	stoppedCount       int
	cancelledCount     int
	languageCalls      []domain.Language
	themeCalls         []domain.Theme
	updateSettingsCall []domain.Settings
	requestedPerms     []domain.Permission
	openedPermSettings []domain.Permission
	testedSTT          []domain.STTConfig
	testedLLM          []domain.LLMConfig
	skipPolishCount    int
	cycleLangCount     int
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

func (f *fakeController) SkipPolish(context.Context) error {
	f.mu.Lock()
	f.skipPolishCount++
	f.mu.Unlock()
	return nil
}

func (f *fakeController) CycleSTTLanguage(context.Context) error {
	f.mu.Lock()
	f.cycleLangCount++
	f.mu.Unlock()
	return nil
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

type fakePhoneMicService struct {
	mu           sync.Mutex
	state        domain.PhoneMicState
	subs         []chan struct{}
	connectCalls []string
	disconnects  int
	muteCalls    []bool
}

func newFakePhoneMicService(initial domain.PhoneMicState) *fakePhoneMicService {
	return &fakePhoneMicService{state: initial}
}

func (f *fakePhoneMicService) notifyLocked() {
	for _, ch := range f.subs {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

func (f *fakePhoneMicService) setState(fn func(*domain.PhoneMicState)) {
	f.mu.Lock()
	fn(&f.state)
	f.notifyLocked()
	f.mu.Unlock()
}

func (f *fakePhoneMicService) Connect(deviceID string) error {
	f.mu.Lock()
	f.connectCalls = append(f.connectCalls, deviceID)
	f.state.Waiting = true
	f.state.Opening = false
	if f.state.DeviceID == "" {
		if deviceID != "" {
			f.state.DeviceID = deviceID
		} else {
			f.state.DeviceID = "mp-studio-01"
		}
	}
	f.state.Invite = "http://192.168.1.24:54810/mic?id=" + f.state.DeviceID
	f.state.QR = sampleTestQRMatrix()
	f.notifyLocked()
	f.mu.Unlock()
	return nil
}

func (f *fakePhoneMicService) Disconnect() {
	f.mu.Lock()
	f.disconnects++
	f.state.Connected = false
	f.state.Waiting = false
	f.state.Opening = false
	f.state.Invite = ""
	f.state.PeerIP = ""
	f.state.Level = 0
	f.notifyLocked()
	f.mu.Unlock()
}

func (f *fakePhoneMicService) Snapshot() domain.PhoneMicState {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.state
}

func (f *fakePhoneMicService) Watch(ctx context.Context) <-chan struct{} {
	ch := make(chan struct{}, 4)
	f.mu.Lock()
	f.subs = append(f.subs, ch)
	f.mu.Unlock()
	go func() {
		<-ctx.Done()
		f.mu.Lock()
		for i, s := range f.subs {
			if s == ch {
				f.subs = slices.Delete(f.subs, i, i+1)
				break
			}
		}
		close(ch)
		f.mu.Unlock()
	}()
	return ch
}

func (f *fakePhoneMicService) SetMuted(muted bool) error {
	f.mu.Lock()
	f.muteCalls = append(f.muteCalls, muted)
	f.state.Muted = muted
	f.notifyLocked()
	f.mu.Unlock()
	return nil
}

func sampleTestQRMatrix() [][]bool {
	const n = 21
	m := make([][]bool, n)
	for r := range n {
		m[r] = make([]bool, n)
	}
	drawFinder := func(r0, c0 int) {
		for dr := range 7 {
			for dc := range 7 {
				edge := dr == 0 || dr == 6 || dc == 0 || dc == 6
				inner := dr >= 2 && dr <= 4 && dc >= 2 && dc <= 4
				m[r0+dr][c0+dc] = edge || inner
			}
		}
	}
	drawFinder(1, 1)
	drawFinder(1, n-8)
	drawFinder(n-8, 1)
	for r := 9; r < n-2; r++ {
		for c := 9; c < n-2; c++ {
			m[r][c] = (r*3+c*5)%2 == 0
		}
	}
	return m
}

func TestPhoneMicLANPanelAndTopRightToast(t *testing.T) {
	ctrl := newFakeController(true)
	ctrl.snap.Settings.PhoneMicID = "mp-mac-09"
	ctrl.devices = append(ctrl.devices, domain.AudioDevice{
		ID:     "phone-lan-1",
		Name:   "LAN Phone Mic",
		Remote: true,
	})
	tr := &i18n.Translator{}
	phone := newFakePhoneMicService(domain.PhoneMicState{
		DeviceID: "mp-mac-09",
	})

	var copied []string
	opts := newTestOptions(ctrl, PageHome, &copied)
	opts.PhoneMic = phone

	tt := mygoui.NewTester(NewMainView(ctrl, tr, opts), 1040, 760)
	waitFor(t, tt, "phone mic card visible on home", func() bool {
		return tt.HasText("LAN Phone Microphone") && tt.HasText("Direct LAN · Audio Stays Local") && tt.HasText("mp-mac-09")
	})

	// Expand and click Enable LAN Pairing -> calls Connect with fixed ID.
	if err := tt.Click("Show"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "enable LAN pairing visible", func() bool {
		return tt.HasText("Enable LAN Pairing")
	})
	if err := tt.Click("Enable LAN Pairing"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "QR invite and copy link visible", func() bool {
		return tt.HasText("Copy Link") && tt.HasText("http://192.168.1.24:54810/mic?id=mp-mac-09")
	})
	if len(phone.connectCalls) != 1 || phone.connectCalls[0] != "mp-mac-09" {
		t.Fatalf("unexpected Connect calls: %v", phone.connectCalls)
	}

	// Ensure no redundant LAN-only toggle or renew QR button exists.
	if tt.HasText("LAN only") || tt.HasText("New QR") {
		t.Fatalf("unexpected redundant phone mic controls in texts: %q", tt.Texts())
	}

	// Copy Link triggers clipboard write AND top-right floating toast.
	if err := tt.Click("Copy Link"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "top-right floating toast shown", func() bool {
		return tt.HasText("Copied") && len(copied) == 1 && copied[0] == "http://192.168.1.24:54810/mic?id=mp-mac-09"
	})

	// Click toast dismisses it cleanly.
	if err := tt.Click("Copied"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "toast dismissed on click", func() bool {
		return !tt.HasText("Copied")
	})

	// Transition PhoneMic to Connected -> shows Peer IP, Mute, Disconnect.
	phone.setState(func(st *domain.PhoneMicState) {
		st.Waiting = false
		st.Connected = true
		st.Route = "lan"
		st.PeerIP = "192.168.1.88"
		st.Rate = 16000
		st.Packets = 1240
		st.Level = 0.42
		st.Control = true
	})
	waitFor(t, tt, "phone mic connected details visible", func() bool {
		return tt.HasText("Connected") && tt.HasText("Peer IP 192.168.1.88") && tt.HasText("Mute")
	})

	if err := tt.Click("Mute"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "phone mic muted", func() bool {
		return tt.HasText("Unmute")
	})

	if err := tt.Click("Disconnect"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "phone mic disconnected", func() bool {
		return tt.HasText("Offline")
	})

	assertNoReactiveBugs(t, tt)
}

func TestSettingsMultilingualCandidatesAndAutoPolish(t *testing.T) {
	ctrl := newFakeController(true)
	ctrl.snap.Settings.Language = domain.LanguageChinese
	ctrl.snap.Settings.STT.Provider = domain.STTAppleSpeech
	ctrl.snap.Settings.STT.Language = "zh-CN"
	ctrl.snap.Settings.STT.Languages = []string{"zh-CN", "en-US"}

	tr := &i18n.Translator{}
	tt := mygoui.NewTester(NewMainView(ctrl, tr, newTestOptions(ctrl, PageSettings, nil)), 1040, 760)

	// Navigate to Speech Recognition tab in Chinese.
	if err := tt.Click("语音识别"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "quick-switch languages visible", func() bool {
		return tt.HasText("快捷切换语种列表") && tt.HasText("切换语种")
	})

	// Toggle ja-JP candidate chip and cycle language.
	if err := tt.Click("Toggle language ja-JP"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("切换语种"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "cycle language invoked", func() bool {
		ctrl.mu.Lock()
		defer ctrl.mu.Unlock()
		return ctrl.cycleLangCount == 1
	})

	// Save settings and verify Settings.STT.Languages contains ja-JP.
	if err := tt.Click("Save Settings"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "multilingual candidates saved", func() bool {
		langs := ctrl.Snapshot().Settings.STT.Languages
		return slices.Contains(langs, "zh-CN") && slices.Contains(langs, "en-US") && slices.Contains(langs, "ja-JP")
	})

	// Verify AI Polish tab shows Space-to-skip callout and hides LLM config when toggled off.
	if err := tt.Click("AI 润色"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "AI polish Space skip tip visible", func() bool {
		return tt.HasText("Space") && tt.HasText("跳过润色直接上屏") && tt.HasText("默认润色风格 / 场景")
	})

	// Advanced Output & Context Options should be collapsed by default.
	if tt.HasText("粘贴后还原原剪贴板") {
		t.Fatalf("expected advanced output options to be collapsed by default")
	}

	// Expand Advanced Output & Context Options and verify plain-language controls appear.
	if err := tt.Click("Toggle Advanced Output Options"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "advanced output options expanded", func() bool {
		return tt.HasText("自动插入文本") &&
			tt.HasText("文字写入方式") &&
			tt.HasText("粘贴后还原原剪贴板") &&
			tt.HasText("根据当前应用调整写作风格") &&
			tt.HasText("润色时附带当前选中文本") &&
			tt.HasText("始终翻译输出")
	})

	// Toggle AI Polish OFF -> LLM fields collapse and pure-dictation message shows.
	if err := tt.Click("开启 AI 润色"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "AI polish off hides LLM config", func() bool {
		return tt.HasText("当前为纯听写模式") && !tt.HasText("获取可用模型")
	})

	// Verify Hotkeys tab shows hold vs tap mode hint and global Esc / Space controls.
	if err := tt.Click("快捷键"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "hotkeys tab shows global controls and hold hint", func() bool {
		return tt.HasText("按住说话") && tt.HasText("Esc") && tt.HasText("Space") && tt.HasText("听写并翻译")
	})

	assertNoReactiveBugs(t, tt)
}

func TestSettingsPolishFastPathToggle(t *testing.T) {
	ctrl := newFakeController(true)
	ctrl.snap.Settings.Language = domain.LanguageChinese
	ctrl.snap.Settings.AutoPolish = true
	ctrl.snap.Settings.DisablePolishFastPath = false

	tr := &i18n.Translator{}
	tt := mygoui.NewTester(NewMainView(ctrl, tr, newTestOptions(ctrl, PageSettings, nil)), 1040, 780)

	// Open AI Polish tab.
	if err := tt.Click("AI 润色"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "fast path switch visible in AI Polish settings", func() bool {
		return tt.HasText("自动快速通道") &&
			tt.HasText("短句或已经很清晰的口述直接零延迟上屏，不再等待 AI 润色。")
	})

	// Default is DisablePolishFastPath == false (toggle ON), settings should be clean.
	if ctrl.Snapshot().Settings.DisablePolishFastPath {
		t.Fatalf("expected DisablePolishFastPath to default to false")
	}
	if tt.HasText("你有未保存的更改") {
		t.Fatalf("expected settings to start clean before toggling fast path")
	}

	// Toggle "自动快速通道" OFF -> marks dirty and saves DisablePolishFastPath: true.
	if err := tt.Click("自动快速通道"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "settings marked dirty after toggling fast path", func() bool {
		return tt.HasText("你有未保存的更改")
	})

	if err := tt.Click("Save Settings"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "DisablePolishFastPath saved as true", func() bool {
		return ctrl.Snapshot().Settings.DisablePolishFastPath && !tt.HasText("你有未保存的更改")
	})

	// Toggle back ON -> marks dirty and saves DisablePolishFastPath: false.
	if err := tt.Click("自动快速通道"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "settings marked dirty after re-enabling fast path", func() bool {
		return tt.HasText("你有未保存的更改")
	})
	if err := tt.Click("Save Settings"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "DisablePolishFastPath saved as false again", func() bool {
		return !ctrl.Snapshot().Settings.DisablePolishFastPath && !tt.HasText("你有未保存的更改")
	})

	// Turn AI Polish OFF -> fast path switch hides cleanly.
	if err := tt.Click("开启 AI 润色"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "fast path switch hidden when AI polish is off", func() bool {
		return !tt.HasText("自动快速通道") && tt.HasText("当前为纯听写模式")
	})

	assertNoReactiveBugs(t, tt)
}

func TestVisualReviewScreenshots(t *testing.T) {
	outDir := "/tmp/mypeless-ui-shots"
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatal(err)
	}

	savePNG := func(name string, tt *mygoui.Tester) {
		t.Helper()
		img := tt.Image()
		var buf bytes.Buffer
		if err := png.Encode(&buf, img); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(outDir, name), buf.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	tr := &i18n.Translator{}

	// 1. Home with Connected LAN Phone Mic (Light, Chinese)
	{
		ctrl := newFakeController(true)
		ctrl.snap.Settings.Language = domain.LanguageChinese
		ctrl.snap.Settings.Theme = domain.ThemeLight
		ctrl.snap.Settings.PhoneMicID = "mp-office-01"
		ctrl.snap.Settings.STT.Languages = []string{"zh-CN", "en-US", "ja-JP"}
		ctrl.snap.Capsule = domain.CapsuleState{
			Phase:       domain.CapsuleListening,
			Mode:        domain.HotkeyPTT,
			Levels:      []float32{0.2, 0.45, 0.85, 0.65, 0.92, 0.55, 0.35, 0.78},
			Duration:    12 * time.Second,
			PartialText: "大家好，正在测试新版 Mypeless 的局域网手机麦和实时流式字幕功能。",
			Language:    "zh-CN",
			AudioSource: "lan",
			STTRoute:    "local",
		}
		ctrl.devices = append(ctrl.devices, domain.AudioDevice{ID: "phone-lan-1", Name: "LAN Phone", Remote: true, Default: true})
		phone := newFakePhoneMicService(domain.PhoneMicState{
			DeviceID:  "mp-office-01",
			Connected: true,
			Route:     "lan",
			PeerIP:    "192.168.1.42",
			Rate:      16000,
			Packets:   2480,
			Level:     0.58,
			Control:   true,
		})
		opts := newTestOptions(ctrl, PageHome, nil)
		opts.PhoneMic = phone
		tt := mygoui.NewTester(NewMainView(ctrl, tr, opts), 1040, 760)
		waitFor(t, tt, "home connected lan phone mic", func() bool {
			return tt.HasText("局域网直连 · 音频不出内网") && tt.HasText("对端 IP 192.168.1.42")
		})
		tt.Advance(150 * time.Millisecond)
		savePNG("main-home-phonemic-connected-light.png", tt)
		assertNoReactiveBugs(t, tt)
	}

	// 2. Home with LAN Phone Mic QR Invite (Dark, Chinese)
	{
		ctrl := newFakeController(true)
		ctrl.snap.Settings.Language = domain.LanguageChinese
		ctrl.snap.Settings.Theme = domain.ThemeDark
		ctrl.snap.Settings.PhoneMicID = "mp-desk-07"
		phone := newFakePhoneMicService(domain.PhoneMicState{
			DeviceID: "mp-desk-07",
			Waiting:  true,
			Invite:   "http://192.168.1.24:54810/mic?id=mp-desk-07",
			QR:       sampleTestQRMatrix(),
		})
		opts := newTestOptions(ctrl, PageHome, nil)
		opts.PhoneMic = phone
		tt := mygoui.NewTesterWith(NewMainView(ctrl, tr, opts), 1040, 760, mygoui.TesterOptions{Dark: true})
		waitFor(t, tt, "home qr dark", func() bool {
			return tt.HasText("复制链接") && tt.HasText("等待手机扫码…")
		})
		tt.Advance(150 * time.Millisecond)
		savePNG("main-home-phonemic-qr-dark.png", tt)
		assertNoReactiveBugs(t, tt)
	}

	// 3. Settings General (Light, Chinese)
	{
		ctrl := newFakeController(true)
		ctrl.snap.Settings.Language = domain.LanguageChinese
		ctrl.snap.Settings.Theme = domain.ThemeLight
		tt := mygoui.NewTester(NewMainView(ctrl, tr, newTestOptions(ctrl, PageSettings, nil)), 1040, 780)
		waitFor(t, tt, "settings general", func() bool {
			return tt.HasText("平时隐藏悬浮胶囊") && tt.HasText("听写历史记录")
		})
		tt.Advance(120 * time.Millisecond)
		savePNG("main-settings-general-light.png", tt)
		assertNoReactiveBugs(t, tt)
	}

	// 4. Settings Hotkeys (Light, Chinese)
	{
		ctrl := newFakeController(true)
		ctrl.snap.Settings.Language = domain.LanguageChinese
		ctrl.snap.Settings.Theme = domain.ThemeLight
		tt := mygoui.NewTester(NewMainView(ctrl, tr, newTestOptions(ctrl, PageSettings, nil)), 1040, 820)
		if err := tt.Click("快捷键"); err != nil {
			t.Fatal(err)
		}
		waitFor(t, tt, "settings hotkeys", func() bool {
			return tt.HasText("全局控制键（内置，无需设置）") && tt.HasText("听写并翻译")
		})
		tt.Advance(120 * time.Millisecond)
		savePNG("main-settings-hotkeys-light.png", tt)
		assertNoReactiveBugs(t, tt)
	}

	// 5. Settings Speech Recognition & Multilingual (Light, Chinese)
	{
		ctrl := newFakeController(true)
		ctrl.snap.Settings.Language = domain.LanguageChinese
		ctrl.snap.Settings.Theme = domain.ThemeLight
		ctrl.snap.Settings.STT.Provider = domain.STTAppleSpeech
		ctrl.snap.Settings.STT.Language = "zh-CN"
		ctrl.snap.Settings.STT.Languages = []string{"zh-CN", "en-US", "ja-JP"}
		tt := mygoui.NewTester(NewMainView(ctrl, tr, newTestOptions(ctrl, PageSettings, nil)), 1040, 820)
		if err := tt.Click("语音识别"); err != nil {
			t.Fatal(err)
		}
		waitFor(t, tt, "settings stt multilingual", func() bool {
			return tt.HasText("快捷切换语种列表") && tt.HasText("仅本机离线识别")
		})
		tt.Advance(120 * time.Millisecond)
		savePNG("main-settings-stt-multilingual-light.png", tt)
		assertNoReactiveBugs(t, tt)
	}

	// 6. Settings Cloud STT Auto-Multilingual (Dark, Chinese)
	{
		ctrl := newFakeController(true)
		ctrl.snap.Settings.Language = domain.LanguageChinese
		ctrl.snap.Settings.Theme = domain.ThemeDark
		ctrl.snap.Settings.STT.Provider = domain.STTOpenAI
		ctrl.snap.Settings.STT.Model = "whisper-1"
		ctrl.snap.Settings.STT.Language = ""
		ctrl.snap.Settings.STT.Languages = []string{"zh-CN", "en-US"}
		tt := mygoui.NewTesterWith(NewMainView(ctrl, tr, newTestOptions(ctrl, PageSettings, nil)), 1040, 820, mygoui.TesterOptions{Dark: true})
		if err := tt.Click("语音识别"); err != nil {
			t.Fatal(err)
		}
		waitFor(t, tt, "settings cloud stt auto multilingual", func() bool {
			return tt.HasText("自动多语言 / 中英混说（推荐）") && tt.HasText("使用自建 / 代理接口地址（高级）")
		})
		tt.Advance(120 * time.Millisecond)
		savePNG("main-settings-stt-cloud-dark.png", tt)
		assertNoReactiveBugs(t, tt)
	}

	// 7. Settings AI Polish OFF (Light, Chinese)
	{
		ctrl := newFakeController(true)
		ctrl.snap.Settings.Language = domain.LanguageChinese
		ctrl.snap.Settings.Theme = domain.ThemeLight
		ctrl.snap.Settings.AutoPolish = false
		tt := mygoui.NewTester(NewMainView(ctrl, tr, newTestOptions(ctrl, PageSettings, nil)), 1040, 760)
		if err := tt.Click("AI 润色"); err != nil {
			t.Fatal(err)
		}
		waitFor(t, tt, "settings ai polish off", func() bool {
			return tt.HasText("当前为纯听写模式") && tt.HasText("高级输出与上下文选项")
		})
		tt.Advance(120 * time.Millisecond)
		savePNG("main-settings-aipolish-off-light.png", tt)
		assertNoReactiveBugs(t, tt)
	}

	// 8. Settings AI Polish ON + Top-Right Floating Toast (Light, Chinese)
	{
		ctrl := newFakeController(true)
		ctrl.snap.Settings.Language = domain.LanguageChinese
		ctrl.snap.Settings.Theme = domain.ThemeLight
		ctrl.snap.Settings.AutoPolish = true
		tt := mygoui.NewTester(NewMainView(ctrl, tr, newTestOptions(ctrl, PageSettings, nil)), 1040, 780)
		if err := tt.Click("AI 润色"); err != nil {
			t.Fatal(err)
		}
		waitFor(t, tt, "settings ai polish tab", func() bool {
			return tt.HasText("跳过润色直接上屏")
		})
		if err := tt.Click("Save Settings"); err != nil {
			t.Fatal(err)
		}
		waitFor(t, tt, "top right toast visible", func() bool {
			return tt.HasText("完成")
		})
		tt.Advance(120 * time.Millisecond)
		savePNG("main-settings-aipolish-toast-light.png", tt)
		assertNoReactiveBugs(t, tt)
	}

	// 9. Settings AI Polish ON + Expanded Advanced Output & Context Options (Light, Chinese)
	{
		ctrl := newFakeController(true)
		ctrl.snap.Settings.Language = domain.LanguageChinese
		ctrl.snap.Settings.Theme = domain.ThemeLight
		ctrl.snap.Settings.AutoPolish = true
		tt := mygoui.NewTester(NewMainView(ctrl, tr, newTestOptions(ctrl, PageSettings, nil)), 1040, 1280)
		if err := tt.Click("AI 润色"); err != nil {
			t.Fatal(err)
		}
		waitFor(t, tt, "settings ai polish ready for advanced expand", func() bool {
			return tt.HasText("高级输出与上下文选项")
		})
		if err := tt.Click("Toggle Advanced Output Options"); err != nil {
			t.Fatal(err)
		}
		waitFor(t, tt, "settings ai polish advanced expanded", func() bool {
			return tt.HasText("自动插入文本") && tt.HasText("始终翻译输出")
		})
		tt.Advance(120 * time.Millisecond)
		savePNG("main-settings-aipolish-advanced-light.png", tt)
		assertNoReactiveBugs(t, tt)
	}
}
