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

	"github.com/egoist/mygo/style"
	mygoui "github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/agentcli"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/i18n"
	"github.com/ybbapp/mypeless/internal/stt"
	"github.com/ybbapp/mypeless/internal/ui/overlay"
	"github.com/ybbapp/mypeless/internal/updater"
)

type fakeController struct {
	domain.ProviderCommands
	domain.SyncCommands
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

	providerPlugins []domain.ProviderPluginManifest
	providerTestErr error
	testedProviders []string

	// Recorded calls for assertions
	startedModes       []domain.HotkeyMode
	stoppedCount       int
	cancelledCount     int
	languageCalls      []domain.Language
	themeCalls         []domain.Theme
	updateSettingsCall []domain.Settings
	updateSettingsErr  error
	requestedPerms     []domain.Permission
	openedPermSettings []domain.Permission
	permChecks         int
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
				Accessibility:     domain.PermissionGranted,
				InputMonitoring:   domain.PermissionGranted,
				SpeechRecognition: domain.PermissionGranted,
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

func (f *fakeController) ResetCanvasSession(context.Context) error { return nil }

func (f *fakeController) CopyCapsuleResult(context.Context) error { return domain.ErrNotFound }

func (f *fakeController) InsertCapsuleResultHere(context.Context) error { return domain.ErrNotFound }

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
	if f.updateSettingsErr != nil {
		return f.updateSettingsErr
	}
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
	f.permChecks++
	return f.snap.Permissions, nil
}

func (f *fakeController) setPermissions(st domain.PermissionStatus) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.snap.Permissions = st
	f.publishLocked(false)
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
	case domain.PermissionScreenRecording:
		f.snap.Permissions.ScreenRecording = domain.PermissionGranted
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

func (f *fakeController) ProviderPlugins() ([]domain.ProviderPluginManifest, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.ProviderCommands != nil {
		return f.ProviderCommands.ProviderPlugins()
	}
	if len(f.providerPlugins) > 0 {
		return slices.Clone(f.providerPlugins), nil
	}
	return domain.BuiltinProviderPlugins(), nil
}

func (f *fakeController) ListProviders() []domain.ProviderProfile {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.ProviderCommands != nil {
		return f.ProviderCommands.ListProviders()
	}
	return domain.CloneProviders(f.snap.Settings.Providers)
}

func (f *fakeController) UpsertProvider(ctx context.Context, p domain.ProviderProfile) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.ProviderCommands != nil {
		return f.ProviderCommands.UpsertProvider(ctx, p)
	}
	if err := p.Validate(); err != nil {
		return err
	}
	replaced := false
	for i := range f.snap.Settings.Providers {
		if f.snap.Settings.Providers[i].ID == p.ID {
			f.snap.Settings.Providers[i] = p
			replaced = true
			break
		}
	}
	if !replaced {
		f.snap.Settings.Providers = append(f.snap.Settings.Providers, p)
	}
	f.publishLocked(false)
	return nil
}

func (f *fakeController) DeleteProvider(ctx context.Context, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.ProviderCommands != nil {
		return f.ProviderCommands.DeleteProvider(ctx, id)
	}
	for i, p := range f.snap.Settings.Providers {
		if p.ID == id {
			f.snap.Settings.Providers = slices.Delete(f.snap.Settings.Providers, i, i+1)
			f.publishLocked(false)
			return nil
		}
	}
	return domain.ErrNotFound
}

func (f *fakeController) TestProvider(ctx context.Context, id, capability string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.ProviderCommands != nil {
		return f.ProviderCommands.TestProvider(ctx, id, capability)
	}
	f.testedProviders = append(f.testedProviders, id+":"+capability)
	return f.providerTestErr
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

func (f *fakeController) ResetScene(ctx context.Context, id string) error {
	return f.DeleteScene(ctx, id)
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

func TestSidebarNavigationAndLanguageThemeSwitch(t *testing.T) {
	ctrl := newFakeController(true)
	tr := &i18n.Translator{}
	nav := &Navigator{}
	opts := newTestOptions(ctrl, PageHome, nil)
	opts.Navigator = nav
	tt := mygoui.NewTester(NewMainView(ctrl, tr, opts), 980, 680)

	waitFor(t, tt, "home metrics", func() bool {
		return tt.HasText("Voice & Polish") && tt.HasText("Hey team, let's ship the release today.")
	})

	// Minimal 4-item sidebar has no redundant group headers and no header language toggle.
	for _, removed := range []string{"Daily Use", "Personalization", "Settings", "中文"} {
		if tt.HasText(removed) {
			t.Fatalf("expected removed chrome %q to be absent", removed)
		}
	}
	for _, tc := range []struct {
		navLabel string
		wantText string
	}{
		{"Voice & Models", "On-device offline only"},
		{"Words & Rules", "Vocabulary"},
		{"System & Devices", "Start dictation"},
		{"Home", "Voice & Polish"},
	} {
		if err := tt.Click(tc.navLabel); err != nil {
			t.Fatalf("click %s: %v", tc.navLabel, err)
		}
		waitFor(t, tt, tc.wantText, func() bool { return tt.HasText(tc.wantText) })
	}

	// History & AI Assistant open as full-width subpages from Home with "‹ Home" return.
	syncClick(t, tt, "All History & Usage ›")
	waitFor(t, tt, "history subpage", func() bool { return tt.HasText("Clear All History") && tt.HasText("‹ Home") })
	syncClick(t, tt, "Back to Home")
	waitFor(t, tt, "returned home from history", func() bool { return tt.HasText("Voice & Polish") })

	syncClick(t, tt, "AI Assistant")
	waitFor(t, tt, "agent subpage", func() bool { return tt.HasText("Review words & rules") && tt.HasText("‹ Home") })
	syncClick(t, tt, "Back to Home")
	waitFor(t, tt, "returned home from agent", func() bool { return tt.HasText("Voice & Polish") })

	// Clicking Home's Voice & Polish tile jumps straight to Voice & Models -> Voice & Polish.
	if err := tt.Click("Voice & Polish"); err != nil {
		t.Fatalf("click Home Voice & Polish tile: %v", err)
	}
	waitFor(t, tt, "jumped to Voice & Polish tab", func() bool {
		return tt.HasText("Enable AI Polish") && tt.HasText("AI Service") && tt.HasText("Output pace")
	})

	if err := tt.Click("Home"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "back on home", func() bool { return tt.HasText("Voice & Polish") })

	// External Navigator switch to System & Devices -> General & Permissions.
	nav.Navigate(PageSystem)
	waitFor(t, tt, "system page via navigator", func() bool { return tt.HasText("General & Permissions") })
	syncClick(t, tt, "General & Permissions")
	waitFor(t, tt, "general tab via navigator", func() bool { return tt.HasText("Launch at Startup") })

	// Switch theme to Dark
	if err := tt.Click("Dark"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "dark theme saved", func() bool {
		return ctrl.Snapshot().Settings.Theme == domain.ThemeDark
	})

	// Switch language to Chinese (unique location in System & Devices -> General & Permissions)
	if err := tt.Click("简体中文"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "chinese UI labels", func() bool {
		return ctrl.Snapshot().Settings.Language == domain.LanguageChinese &&
			tt.HasText("词库与规则") &&
			tt.HasText("语音与模型") &&
			tt.HasText("系统与设备")
	})

	// Switch back to English via the single Interface Language segmented control
	if err := tt.Click("English"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "english UI restored", func() bool {
		return ctrl.Snapshot().Settings.Language == domain.LanguageEnglish && tt.HasText("System & Devices")
	})

	assertNoReactiveBugs(t, tt)
}

func TestUsageHistoryBadge(t *testing.T) {
	ctrl := newFakeController(true)
	for index := range ctrl.history {
		entry := &ctrl.history[index]
		entry.PolishStatus = domain.PolishDone
		entry.LLMFeature = domain.UsageFeaturePolish
		entry.LLMModel = "gpt-4o-mini"
		entry.LLMInputTokens = 800
		entry.LLMOutputTokens = 40
		entry.LLMTokensPerSec = 42
		entry.LLMCostUSD = 0.0012
		entry.LLMLocalFree = index == 0
	}
	view := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, newTestOptions(ctrl, PageHistory, nil)), 1040, 900)
	waitFor(t, view, "compact footer usage", func() bool {
		return view.HasText("Apple Speech") && view.HasText("Whisper") && view.HasText("gpt-4o-mini") && view.HasText("$0.0012")
	})
	if view.HasText("Unknown") || view.HasText("Est. API") || view.HasText("Free local") || view.HasText("Processed text") {
		t.Fatalf("unexpected verbose/noisy history text: %q", view.Texts())
	}
	assertNoReactiveBugs(t, view)
}

func TestHistoryUsageScreenshots(t *testing.T) {
	if os.Getenv("MYPELESS_UI_SHOTS") != "1" {
		t.Skip("MYPELESS_UI_SHOTS=1")
	}
	const dir = "/tmp/mypeless-ui-shots"
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	for _, theme := range []domain.Theme{domain.ThemeDark, domain.ThemeLight} {
		view, _ := usageTester(t, theme)
		view.Advance(150 * time.Millisecond)
		assertNoReactiveBugs(t, view)
		var buf bytes.Buffer
		if err := png.Encode(&buf, view.Image()); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "history-usage-"+string(theme)+".png"), buf.Bytes(), 0644); err != nil {
			t.Fatal(err)
		}
	}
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
	// Seed non-UI legacy fields to verify they pass through untouched on Save.
	ctrl.snap.Settings.DefaultSceneID = string(domain.SceneEmail)
	ctrl.snap.Settings.OutputMethod = domain.OutputClipboardPaste
	ctrl.snap.Settings.ProtectClipboard = true
	ctrl.snap.Settings.ContextAdaptation = true

	tr := &i18n.Translator{}
	tt := mygoui.NewTester(NewMainView(ctrl, tr, newTestOptions(ctrl, PageSettings, nil)), 980, 1280)

	// Settings defaults straight to Voice & Polish tab (Tab 0).
	waitFor(t, tt, "settings default voice and polish tab", func() bool {
		return tt.HasText("On-device offline only") && tt.HasText("System & Devices")
	})

	// Switch to System & Devices -> General & Permissions and toggle OpenAtLogin.
	if err := tt.Click("System & Devices"); err != nil {
		t.Fatal(err)
	}
	syncClick(t, tt, "General & Permissions")
	waitFor(t, tt, "general and permissions tab", func() bool {
		return tt.HasText("Launch at Startup") && tt.HasText("System Permissions")
	})
	if err := tt.Click("Launch at Startup"); err != nil {
		t.Fatal(err)
	}

	// Switch back to Voice & Models -> Voice & Polish to select model & test.
	if err := tt.Click("Voice & Models"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "Setup Capabilities tab visible", func() bool {
		return tt.HasText("AI Service") && tt.HasText("Fetch available models")
	})
	// Tab 0 has zero Base URL / API Key inputs.
	if tt.HasText("Endpoint URL (Base URL)") || tt.HasText("Save LLM Key") {
		t.Fatalf("expected Base URL and API Key inputs to be absent on Tab 0")
	}

	// Fetch models & select gpt-4.1
	if err := tt.Click("Fetch available models"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "models listed", func() bool {
		return tt.HasText("gpt-4.1") && tt.HasText("claude-sonnet-4")
	})
	tt.Scroll(mygoui.Point{X: 600, Y: 400}, 0, 240)
	tt.Advance(200 * time.Millisecond)
	if err := tt.Click("gpt-4.1"); err != nil {
		t.Fatal(err)
	}

	tt.Scroll(mygoui.Point{X: 600, Y: 400}, 0, 800)
	tt.Advance(400 * time.Millisecond)
	tt.Advance(3 * time.Second)
	if err := tt.Click("Test LLM Connection"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "LLM test connection ok", func() bool {
		return tt.HasText("Connection successful")
	})

	// Save Settings and verify both updated fields and untouched legacy fields persist cleanly.
	if err := tt.Click("Save Settings"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "settings persisted", func() bool {
		s := ctrl.Snapshot().Settings
		return s.OpenAtLogin &&
			s.LLM.Model == "gpt-4.1" &&
			s.DefaultSceneID == string(domain.SceneEmail) &&
			s.OutputMethod == domain.OutputClipboardPaste &&
			s.ProtectClipboard &&
			s.ContextAdaptation
	})

	assertNoReactiveBugs(t, tt)
}

type vocabController struct {
	*fakeController
	words []domain.VocabularyWord
}

func (ctrl *vocabController) Vocabulary() domain.VocabularyEditor { return ctrl }
func (ctrl *vocabController) Words() []domain.VocabularyWord      { return ctrl.words }
func (c *vocabController) FlagWord(word string) error {
	for i, w := range c.words {
		if w.Text == word {
			c.words[i].Card = domain.VocabCardYellow
		}
	}
	return nil
}
func (*vocabController) UnflagWord(string) error                 { return nil }
func (c *vocabController) RejectWord(word string) error          { return c.SetWord(word, false) }
func (*vocabController) RestoreWord(string) error                { return nil }
func (*vocabController) ListBlocked() []domain.VocabularyWord    { return nil }
func (*vocabController) LastResolution() *domain.VocabResolution { return nil }
func (ctrl *vocabController) SetWord(word string, pinned bool) error {
	ctrl.words = slices.DeleteFunc(ctrl.words, func(item domain.VocabularyWord) bool { return item.Text == word })
	if pinned {
		ctrl.words = append(ctrl.words, domain.VocabularyWord{Text: word, Pinned: true})
	}
	return nil
}

func TestSettingsVocabulary(t *testing.T) {
	ctrl := &vocabController{newFakeController(true), []domain.VocabularyWord{{Text: "WDGT"}}}
	tt := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, newTestOptions(ctrl.fakeController, PageScenes, nil)), 1100, 1500)
	waitFor(t, tt, "learned vocabulary", func() bool { return tt.HasText("Learned from dictation") })
	if err := tt.Click("New term"); err != nil {
		t.Fatal(err)
	}
	tt.Type("COS")
	if err := tt.Click("Pin term"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "pinned term", func() bool { return tt.HasText("Pinned") && len(ctrl.words) == 2 && ctrl.words[1].Text == "COS" })
	syncClick(t, tt, "WDGT")
	waitFor(t, tt, "detail bar opened", func() bool { return tt.HasText("Flag for review") && tt.HasText("Block term") })
	syncClick(t, tt, "Flag for review")
	waitFor(t, tt, "flagged term", func() bool { return tt.HasText("Flagged 1") })
	syncClick(t, tt, "Block term")
	waitFor(t, tt, "blocked term", func() bool { return !tt.HasText("Learned from dictation") && len(ctrl.words) == 1 })
	assertNoReactiveBugs(t, tt)
}

func TestSettingsShortcutRecorderAndAppleSpeechLocale(t *testing.T) {
	ctrl := newFakeController(true)
	tr := &i18n.Translator{}
	tt := mygoui.NewTester(NewMainView(ctrl, tr, newTestOptions(ctrl, PageSettings, nil)), 980, 1280)

	// Default tab is Speech Recognition and shows concrete Apple Speech locale immediately.
	waitFor(t, tt, "apple speech concrete locale shown on default tab", func() bool {
		return tt.HasText("English (United States) — en-US")
	})

	// Switch to System & Devices -> Shortcuts & Output: starts on macOS-style "Double-press Fn (Function)" preset.
	if err := tt.Click("System & Devices"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "basics tab primary hotkey visible", func() bool {
		return tt.HasText("Start dictation") && tt.HasText("Double-press Fn (Function)") && !tt.HasText("Esc") && tt.HasText("Space")
	})
	if !tt.HasText("Dictate & translate") {
		t.Fatalf("missing translation shortcut")
	}

	// Switch to Custom… to reveal the shortcut recorder and record ⌘⇧A.
	if err := tt.Click("Start dictation Preset"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("Custom…"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "custom shortcut recorder visible", func() bool {
		return tt.HasText("Double-press") && tt.HasText("Hold to talk")
	})

	if err := tt.Click("Start dictation Shortcut"); err != nil {
		t.Fatal(err)
	}
	tt.KeyPress(mygoui.Super|mygoui.Shift, mygoui.KeyA)
	tt.Advance(100 * time.Millisecond)

	if err := tt.Click("Save Settings"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "recorded shortcut saved without writing display-only locale", func() bool {
		s := ctrl.Snapshot().Settings
		if s.STT.Language != "" || len(s.Hotkeys.Bindings) != 1 {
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

func TestMicMonitorAndNoMicPhoneGuide(t *testing.T) {
	ctrl := newFakeController(true)
	// Simulate Mac mini with only a virtual audio driver (eqMac Export) and zero physical mics.
	ctrl.devices = []domain.AudioDevice{
		{ID: "EQMOutputExport", Name: "eqMac Export ", Default: true, Virtual: true},
	}
	tr := &i18n.Translator{}

	devEvents := make(chan struct{}, 2)
	mon := &fakeMicMonitor{}
	phone := newFakePhoneMicService(domain.PhoneMicState{DeviceID: "mp-mini-01"})

	opts := newTestOptions(ctrl, PagePhonePairing, nil)
	opts.MicMonitor = mon
	opts.PhoneMic = phone
	opts.WatchAudioDevices = func(ctx context.Context) <-chan struct{} { return devEvents }

	tt := mygoui.NewTester(NewMainView(ctrl, tr, opts), 980, 740)

	waitFor(t, tt, "phone pairing in devices & sync", func() bool {
		return tt.HasText("Start Phone Mic")
	})
	if tt.HasText("Max recording length") || tt.HasText("Scan iPhone Continuity") {
		t.Fatalf("expected removed mic controls not to appear; texts: %q", tt.Texts())
	}

	if err := tt.Click("Start Phone Mic"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "devices tab invite", func() bool { return tt.HasText("LAN phone microphone QR code") })

	ctrl.mu.Lock()
	ctrl.devices = []domain.AudioDevice{
		{ID: "usb-mic-1", Name: "USB Studio Mic", Default: true},
	}
	ctrl.mu.Unlock()
	syncClick(t, tt, "Voice & Models")
	if err := tt.Click("Refresh"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "physical mic detected in voice & models", func() bool {
		return tt.HasText("Microphone detected: USB Studio Mic")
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
	snap.Settings.HideTrayIcon = true
	vPolish := computeTrayView(tr, snap)
	if vPolish.RecordEnable || vPolish.StatusLabel != "正在润色…" || vPolish.QuitLabel != "退出 Mypeless" || !vPolish.Hidden {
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
		{name: "home-light.png", onboarding: true, page: PageHome, dark: false, readyText: "Voice & Polish"},
		{name: "home-dark.png", onboarding: true, page: PageHome, dark: true, readyText: "Voice & Polish"},
		{name: "history-light.png", onboarding: true, page: PageHistory, dark: false, readyText: "Hey team, let's ship the release today."},
		{name: "settings-light.png", onboarding: true, page: PageSettings, dark: false, readyText: "On-device offline only"},
		{name: "onboarding-light.png", onboarding: false, page: PageHome, dark: false, readyText: "Click anywhere to continue"},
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
	mu             sync.Mutex
	state          domain.PhoneMicState
	subs           []chan struct{}
	connectCalls   []string
	disconnects    int
	muteCalls      []bool
	lastSnapInvite string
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
	f.state.Invite = "http://192.168.1.24:54810/mic?t=initial-token"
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
	f.lastSnapInvite = f.state.Invite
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

type fakeRotatingPhoneMicService struct {
	*fakePhoneMicService
	rotateCalls int
}

func newFakeRotatingPhoneMicService(initial domain.PhoneMicState) *fakeRotatingPhoneMicService {
	return &fakeRotatingPhoneMicService{fakePhoneMicService: newFakePhoneMicService(initial)}
}

func (f *fakeRotatingPhoneMicService) Rotate() error {
	f.mu.Lock()
	f.rotateCalls++
	f.state.Waiting = true
	f.state.Opening = false
	f.state.Invite = fmt.Sprintf("http://192.168.1.24:54810/mic?t=rotated-%d", f.rotateCalls)
	f.state.QR = sampleTestQRMatrix()
	f.notifyLocked()
	f.mu.Unlock()
	return nil
}

func assertNoPhoneMicIDOrCodeText(t *testing.T, tt *mygoui.Tester, forbiddenExtra ...string) {
	t.Helper()
	forbidden := []string{
		"固定设备 ID",
		"配对码",
		"Device ID",
		"Pairing Code",
		"ID ·",
	}
	forbidden = append(forbidden, forbiddenExtra...)
	texts := tt.Texts()
	for _, txt := range texts {
		for _, bad := range forbidden {
			if bad != "" && strings.Contains(txt, bad) {
				t.Fatalf("unexpected legacy phone mic text %q matched %q; all texts: %q", txt, bad, texts)
			}
		}
	}
}

func TestPhoneMicLANPanelAndBottomLeftToast(t *testing.T) {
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
		HostName: "elm.local",
		LocalIPs: []string{"192.168.1.10"},
	})

	var copied []string
	opts := newTestOptions(ctrl, PagePhonePairing, &copied)
	opts.PhoneMic = phone

	tt := mygoui.NewTester(NewMainView(ctrl, tr, opts), 1040, 960)
	waitFor(t, tt, "phone mic card visible in devices & sync", func() bool {
		return tt.HasText("LAN Phone Microphone") &&
			tt.HasText("Direct LAN · Audio Stays Local") &&
			tt.HasText("This Mac: elm.local · 192.168.1.10") &&
			tt.HasText("Offline") &&
			tt.HasText("Start Phone Mic")
	})
	assertNoPhoneMicIDOrCodeText(t, tt, "mp-mac-09")

	if err := tt.Click("Start Phone Mic"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "QR invite and copy link visible", func() bool {
		return tt.HasText("Ready to scan") && tt.HasText("Copy Link") && tt.HasText("Stop Listening")
	})
	if len(phone.connectCalls) != 1 || phone.connectCalls[0] != "" {
		t.Fatalf("expected Connect(\"\"), got: %v", phone.connectCalls)
	}
	assertNoPhoneMicIDOrCodeText(t, tt, "mp-mac-09", "http://192.168.1.24:54810/mic?t=initial-token")

	// Non-rotating service does not render Refresh QR, and no legacy buttons exist.
	if tt.HasText("Refresh QR") || tt.HasText("LAN only") || tt.HasText("New QR") {
		t.Fatalf("unexpected phone mic controls in texts: %q", tt.Texts())
	}

	// Copy Link triggers clipboard write AND bottom-left floating toast.
	if err := tt.Click("Copy Link"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "bottom-left floating toast shown", func() bool {
		return tt.HasText("Copied") && len(copied) == 1 && copied[0] == "http://192.168.1.24:54810/mic?t=initial-token"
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
		return tt.HasText("Connected") && tt.HasText("Peer IP 192.168.1.88") && tt.HasText("Mute") && tt.HasText("Disconnect")
	})
	assertNoPhoneMicIDOrCodeText(t, tt, "mp-mac-09")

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
	assertNoPhoneMicIDOrCodeText(t, tt, "mp-mac-09")

	assertNoReactiveBugs(t, tt)
}

func TestSettingsMultilingualCandidatesAndMinimalTabs(t *testing.T) {
	ctrl := newFakeController(true)
	ctrl.snap.Settings.Language = domain.LanguageChinese
	ctrl.snap.Settings.STT.Provider = domain.STTAppleSpeech
	ctrl.snap.Settings.STT.Language = "zh-CN"
	ctrl.snap.Settings.STT.Languages = []string{"zh-CN", "en-US"}

	tr := &i18n.Translator{}
	tt := mygoui.NewTester(NewMainView(ctrl, tr, newTestOptions(ctrl, PageSettings, nil)), 1040, 820)

	// Opening Settings lands directly on Tab 0: Speech Recognition.
	waitFor(t, tt, "quick-switch languages visible on default tab", func() bool {
		return tt.HasText("快捷切换语种列表") && tt.HasText("切换语种") && tt.HasText("仅本机离线识别")
	})
	if tt.HasText("单次最长录音") || tt.HasText("扫描 iPhone 连续互通设备") || tt.HasExactText("场景") {
		t.Fatalf("unexpected removed settings or sidebar controls on Speech tab: %q", tt.Texts())
	}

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
	if err := tt.Click("保存设置"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "multilingual candidates saved", func() bool {
		langs := ctrl.Snapshot().Settings.STT.Languages
		return slices.Contains(langs, "zh-CN") && slices.Contains(langs, "en-US") && slices.Contains(langs, "ja-JP")
	})

	waitFor(t, tt, "AI polish minimal controls visible on Tab 0", func() bool {
		return tt.HasText("AI 服务") && tt.HasText("出稿方式") && tt.HasText("说完快出") && tt.HasText("边说边写") && tt.HasText("高级设置 ▸")
	})

	for _, forbidden := range []string{
		"高级输出与上下文选项",
		"默认润色风格 / 场景",
		"自动插入文本",
		"文字写入方式",
		"粘贴后还原原剪贴板",
		"根据当前应用调整写作风格",
		"润色时附带当前选中文本",
		"始终翻译输出",
		"翻译目标语言",
		"接口地址（Base URL）",
	} {
		if tt.HasText(forbidden) {
			t.Fatalf("expected %q to be absent on minimal Speech Recognition tab", forbidden)
		}
	}

	// Toggle AI Polish OFF -> behavior fields collapse to a single pure-dictation line.
	if err := tt.Click("开启 AI 润色"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "AI polish off hides polish behavior config", func() bool {
		return tt.HasText("纯听写模式，说完直接上屏。") && !tt.HasText("AI 服务") && !tt.HasText("出稿方式") && !tt.HasText("实时字幕校准")
	})
	if err := tt.Click("系统与设备"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "shortcuts and output tab shows core cards", func() bool {
		return tt.HasText("开始听写") &&
			!tt.HasText("Esc") &&
			tt.HasText("Space") &&
			tt.HasText("翻译目标语言") &&
			tt.HasText("常规与权限")
	})
	syncClick(t, tt, "常规与权限")
	waitFor(t, tt, "general and permissions tab shows appearance and startup", func() bool {
		return tt.HasText("外观与启动") && tt.HasText("开机自启") && tt.HasText("系统权限")
	})
	for _, forbidden := range []string{
		"启动时最小化到菜单栏",
		"平时隐藏悬浮胶囊",
		"听写历史记录",
	} {
		if tt.HasText(forbidden) {
			t.Fatalf("expected %q to be absent on Basics & Permissions tab", forbidden)
		}
	}

	assertNoReactiveBugs(t, tt)
}

func TestSettingsCloudSTTAndLLMOllamaURLVisibility(t *testing.T) {
	// Cloud STT (OpenAI) on Tab 0 shows language/model + Edit Provider link with zero duplicate key/URL forms.
	{
		ctrl := newFakeController(true)
		ctrl.snap.Settings.Language = domain.LanguageChinese
		ctrl.snap.Settings.STT.Provider = domain.STTOpenAI
		ctrl.snap.Settings.STT.Model = "whisper-1"
		ctrl.snap.Settings.STT.Language = ""

		tr := &i18n.Translator{}
		tt := mygoui.NewTester(NewMainView(ctrl, tr, newTestOptions(ctrl, PageSettings, nil)), 1040, 1200)
		waitFor(t, tt, "openai cloud stt shows language and edit provider link on Tab 0", func() bool {
			return tt.HasText("自动多语言 / 中英混说（推荐）") &&
				tt.HasText("凭据由「API 供应商」统一管理") &&
				tt.HasText("编辑该供应商 ›") &&
				!tt.HasText("云端语音识别密钥")
		})
		assertNoReactiveBugs(t, tt)
	}

	// API Providers tab (Tab 2) manages Base URL and optional local key centrally for Ollama.
	{
		ctrl := newFakeController(true)
		ctrl.snap.Settings.Language = domain.LanguageChinese
		ctrl.snap.Settings.Providers = []domain.ProviderProfile{
			{
				ID: "ollama", PluginID: "ollama", Name: "Ollama",
				Protocol: domain.ProtocolOpenAICompatible, BaseURL: "http://127.0.0.1:11434/v1",
				CredentialKey: "provider.ollama.api_key", Capabilities: []string{"llm"},
				Enabled: true, RequiresAPIKey: false, DefaultLLMModel: "llama3.2",
			},
		}
		tr := &i18n.Translator{}
		tt := mygoui.NewTester(NewMainView(ctrl, tr, newTestOptions(ctrl, PageSettings, nil)), 1040, 1200)
		syncClick(t, tt, "API 供应商")
		syncClick(t, tt, "编辑 Ollama")
		waitFor(t, tt, "ollama shows base url and optional key in API Providers tab", func() bool {
			return tt.HasText("接口地址") && tt.HasText("免密钥")
		})
		assertNoReactiveBugs(t, tt)
	}
}

func TestSettingsPolishFastPathToggle(t *testing.T) {
	ctrl := newFakeController(true)
	ctrl.snap.Settings.Language = domain.LanguageChinese
	ctrl.snap.Settings.AutoPolish = true
	ctrl.snap.Settings.DisablePolishFastPath = false

	tr := &i18n.Translator{}
	tt := mygoui.NewTester(NewMainView(ctrl, tr, newTestOptions(ctrl, PagePolish, nil)), 1040, 1400)

	// AI Polish fast path controls now live under collapsible Advanced Settings.
	waitFor(t, tt, "advanced toggle visible in AI Polish card", func() bool {
		return tt.HasText("高级设置 ▸")
	})
	if tt.HasText("自动快速通道") {
		t.Fatalf("expected fast path controls collapsed by default under Advanced Settings")
	}
	if err := tt.Click("高级设置"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "fast path switch visible after expanding Advanced Settings", func() bool {
		return tt.HasText("自动快速通道") &&
			tt.HasText("短文本直接上屏，不等待 AI 润色。") &&
			tt.HasText("短文本跳过字数") &&
			tt.HasText("少于 20 字跳过")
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

	if err := tt.Click("保存设置"); err != nil {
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
	if err := tt.Click("保存设置"); err != nil {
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
		return !tt.HasText("自动快速通道") && tt.HasText("纯听写模式，说完直接上屏。")
	})

	assertNoReactiveBugs(t, tt)
}

func TestSettingsHotkeyDoubleTapHoldAndTrayIconToggle(t *testing.T) {
	ctrl := newFakeController(true)
	ctrl.snap.Settings.Language = domain.LanguageChinese
	ctrl.snap.Settings.Theme = domain.ThemeLight

	tr := &i18n.Translator{}
	tt := mygoui.NewTester(NewMainView(ctrl, tr, newTestOptions(ctrl, PageSettings, nil)), 1040, 1080)

	if err := tt.Click("系统与设备"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "shortcuts tab macOS dictation preset visible", func() bool {
		return tt.HasText("连按两下 Fn (Function) 键") &&
			tt.HasText("2× Fn") &&
			tt.HasText("翻译与文字插入") &&
			tt.HasText("说完停顿自动发送") &&
			tt.HasText("常规与权限")
	})

	// Select macOS preset "连按两下 Control 键" and toggle ON "说完停顿自动发送" (default OFF).
	if err := tt.Click("开始听写 Preset"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("连按两下 Control 键"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("说完停顿自动发送"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "Control double-tap badge and auto-stop desc shown", func() bool {
		return tt.HasText("2× ⌃") &&
			!tt.HasText("2× Space") &&
			!tt.HasText("听写中立即上屏") &&
			tt.HasText("跳过润色直接上屏") &&
			tt.HasText("已开启：说完停顿约 1.6 秒自动结束并上屏") &&
			tt.HasText("你有未保存的更改")
	})
	if err := tt.Click("保存设置"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "Control DoubleTap and AutoStopOnSilence persisted", func() bool {
		s := ctrl.Snapshot().Settings
		if !s.AutoStopOnSilence || len(s.Hotkeys.Bindings) == 0 || tt.HasText("你有未保存的更改") {
			return false
		}
		b := s.Hotkeys.Bindings[0]
		return b.DoubleTap && !b.DoubleTapHold && !b.Toggle && b.Key == "" &&
			len(b.Modifiers) == 1 && b.Modifiers[0] == domain.ModifierControl
	})

	// Switch preset to "自定义…" -> reveals 4-mode trigger selector.
	if err := tt.Click("开始听写 Preset"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("自定义…"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "custom 4-mode hotkey selector visible", func() bool {
		return tt.HasText("连按两下") &&
			tt.HasText("按住说话") &&
			tt.HasText("双击并按住") &&
			tt.HasText("点按开关")
	})

	// Select "双击并按住" -> updates hint and saves DoubleTapHold: true, DoubleTap: false, Toggle: false.
	if err := tt.Click("双击并按住"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "double-tap-hold hint shown", func() bool {
		return tt.HasText("快速连按两下并在第二下按住说话")
	})

	// Switch to General & Permissions to turn OFF "显示菜单栏图标" -> saves HideTrayIcon: true.
	syncClick(t, tt, "常规与权限")
	if err := tt.Click("显示菜单栏图标"); err != nil {
		t.Fatal(err)
	}

	if err := tt.Click("保存设置"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "DoubleTapHold and HideTrayIcon persisted", func() bool {
		s := ctrl.Snapshot().Settings
		if !s.HideTrayIcon || len(s.Hotkeys.Bindings) == 0 || tt.HasText("你有未保存的更改") {
			return false
		}
		b := s.Hotkeys.Bindings[0]
		return b.DoubleTapHold && !b.DoubleTap && !b.Toggle
	})

	// Return to Shortcuts & Output and switch to "点按开关" -> saves Toggle: true, DoubleTap: false, DoubleTapHold: false.
	syncClick(t, tt, "快捷键与输出")
	if err := tt.Click("点按开关"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "tap toggle hint shown", func() bool {
		return tt.HasText("按一下开始录音，再按一下结束并上屏") && tt.HasText("你有未保存的更改")
	})
	if err := tt.Click("保存设置"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "Toggle saved and DoubleTap/DoubleTapHold cleared", func() bool {
		s := ctrl.Snapshot().Settings
		if len(s.Hotkeys.Bindings) == 0 || tt.HasText("你有未保存的更改") {
			return false
		}
		b := s.Hotkeys.Bindings[0]
		return b.Toggle && !b.DoubleTap && !b.DoubleTapHold
	})

	assertNoReactiveBugs(t, tt)
}

func TestPhoneMicSmartCollapseRotateAndNoID(t *testing.T) {
	t.Run("local mic waiting defaults collapsed, supports rotate, auto expands on connect", func(t *testing.T) {
		ctrl := newFakeController(true)
		ctrl.snap.Settings.Language = domain.LanguageChinese
		ctrl.snap.Settings.PhoneMicID = "legacy-id-should-not-render"
		tr := &i18n.Translator{}

		phone := newFakeRotatingPhoneMicService(domain.PhoneMicState{
			DeviceID: "legacy-id-should-not-render",
			HostName: "elm.local",
			LocalIPs: []string{"192.168.1.10"},
			Waiting:  true,
			Invite:   "http://192.168.1.10:54810/mic?t=auto-listen",
			QR:       sampleTestQRMatrix(),
		})

		var copied []string
		opts := newTestOptions(ctrl, PagePhonePairing, &copied)
		opts.PhoneMic = phone

		var st *appState
		tt := mygoui.NewTester(func() {
			st = newAppState(ctrl, tr, opts, mygoui.Current())
			st.mount()
			mygoui.Column().Style(style.Width(style.Fill), style.Padding(16)).Children(func() {
				renderPhoneMicPanel(st, domain.LanguageChinese, false, mygoui.NewSignal(false))
			})
		}, 1040, 1180)
		t.Cleanup(func() {
			if st != nil {
				st.cancel()
			}
		})
		// With local mic present and phone Waiting (not yet Connected), card defaults to collapsed single-row.
		waitFor(t, tt, "collapsed waiting card visible", func() bool {
			return tt.HasText("局域网手机麦") &&
				tt.HasText("局域网直连 · 音频不出内网") &&
				tt.HasText("本机：elm.local · 192.168.1.10") &&
				tt.HasText("等待扫码") &&
				tt.HasText("展开二维码")
		})
		if tt.HasText("复制链接") || tt.HasText("刷新二维码") || tt.HasText("停止监听") {
			t.Fatalf("expected QR body collapsed when local mic exists and phone is waiting; texts: %q", tt.Texts())
		}
		assertNoPhoneMicIDOrCodeText(t, tt, "legacy-id-should-not-render", "http://192.168.1.10:54810/mic?t=auto-listen")

		if err := tt.Click("展开二维码"); err != nil {
			t.Fatal(err)
		}
		waitFor(t, tt, "QR invite expanded", func() bool {
			return tt.HasText("收起") &&
				tt.HasText("复制链接") &&
				tt.HasText("安全与高级") && !tt.HasText("重置连接 ID") &&
				tt.HasText("停止监听") &&
				tt.HasText("同一 Wi-Fi 下手机扫码即连，添加到主屏幕后下次打开自动直连。")
		})
		assertNoPhoneMicIDOrCodeText(t, tt, "legacy-id-should-not-render", "http://192.168.1.10:54810/mic?t=auto-listen")

		for _, label := range []string{"安全与高级", "重置连接 ID", "取消", "重置连接 ID", "确认重置"} {
			waitFor(t, tt, label, func() bool { return tt.HasText(label) })
			if err := tt.Click(label); err != nil {
				t.Fatal(err)
			}
			for tt.Animating() {
				tt.Frame()
			}
		}
		waitFor(t, tt, "rotate applied to UI state", func() bool {
			phone.mu.Lock()
			defer phone.mu.Unlock()
			return phone.rotateCalls == 1 && phone.lastSnapInvite == "http://192.168.1.24:54810/mic?t=rotated-1"
		})
		if err := tt.Click("复制链接"); err != nil {
			t.Fatal(err)
		}
		waitFor(t, tt, "rotated invite copied", func() bool {
			return len(copied) == 1 && copied[0] == "http://192.168.1.24:54810/mic?t=rotated-1"
		})

		// Collapse back before phone connects.
		if err := tt.Click("收起"); err != nil {
			t.Fatal(err)
		}
		waitFor(t, tt, "QR collapsed again", func() bool {
			return tt.HasText("展开二维码") && !tt.HasText("复制链接")
		})

		// Phone connects -> automatically expands even while user had it collapsed.
		phone.setState(func(st *domain.PhoneMicState) {
			st.Waiting = false
			st.Connected = true
			st.Route = "lan"
			st.PeerIP = "192.168.1.42"
			st.Rate = 16000
			st.Packets = 1200
			st.Level = 0.55
			st.Control = true
		})
		waitFor(t, tt, "auto expanded on connected", func() bool {
			return tt.HasText("已连接") &&
				tt.HasText("对端 IP 192.168.1.42") &&
				tt.HasText("静音") &&
				tt.HasText("断开连接") &&
				!tt.HasText("展开二维码") &&
				!tt.HasText("收起")
		})
		assertNoPhoneMicIDOrCodeText(t, tt, "legacy-id-should-not-render")

		// Disconnect -> returns to collapsed (since expanded was false); expand to check disconnected state & Connect("").
		if err := tt.Click("断开连接"); err != nil {
			t.Fatal(err)
		}
		waitFor(t, tt, "disconnected collapsed", func() bool {
			return tt.HasText("未连接") && tt.HasText("展开二维码")
		})
		if err := tt.Click("展开二维码"); err != nil {
			t.Fatal(err)
		}
		waitFor(t, tt, "start phone mic visible in disconnected state", func() bool {
			return tt.HasText("开启手机麦")
		})
		assertNoPhoneMicIDOrCodeText(t, tt, "legacy-id-should-not-render")

		if err := tt.Click("开启手机麦"); err != nil {
			t.Fatal(err)
		}
		waitFor(t, tt, "connect called with empty device id", func() bool {
			phone.mu.Lock()
			defer phone.mu.Unlock()
			return len(phone.connectCalls) == 1 && phone.connectCalls[0] == "" && tt.HasText("等待扫码")
		})
		if got := ctrl.Snapshot().Settings.PhoneMicID; got != "legacy-id-should-not-render" {
			t.Fatalf("expected Settings.PhoneMicID untouched, got %q", got)
		}
		assertNoReactiveBugs(t, tt)
	})

	t.Run("no local mic auto expands waiting", func(t *testing.T) {
		ctrl := newFakeController(true)
		ctrl.snap.Settings.Language = domain.LanguageChinese
		ctrl.devices = []domain.AudioDevice{
			{ID: "virtual-only", Name: "Virtual Bus", Default: true, Virtual: true},
		}
		tr := &i18n.Translator{}
		phone := newFakeRotatingPhoneMicService(domain.PhoneMicState{
			HostName: "mac-mini.local",
			LocalIPs: []string{"192.168.1.20"},
			Waiting:  true,
			Invite:   "http://192.168.1.20:54810/mic?t=mini",
			QR:       sampleTestQRMatrix(),
		})
		opts := newTestOptions(ctrl, PagePhonePairing, nil)
		opts.PhoneMic = phone

		var st *appState
		tt := mygoui.NewTester(func() {
			st = newAppState(ctrl, tr, opts, mygoui.Current())
			st.mount()
			mygoui.Column().Style(style.Width(style.Fill), style.Padding(16)).Children(func() {
				renderPhoneMicPanel(st, domain.LanguageChinese, false, mygoui.NewSignal(false))
			})
		}, 1040, 1180)
		t.Cleanup(func() {
			if st != nil {
				st.cancel()
			}
		})
		waitFor(t, tt, "waiting QR auto-expanded without local mic", func() bool {
			return tt.HasText("复制链接") &&
				tt.HasText("安全与高级") && !tt.HasText("重置连接 ID") &&
				tt.HasText("停止监听") &&
				!tt.HasText("展开二维码") &&
				!tt.HasText("收起")
		})
		assertNoPhoneMicIDOrCodeText(t, tt)
		assertNoReactiveBugs(t, tt)
	})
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
	{
		ctrl := newFakeController(false)
		ctrl.snap.Settings.Language = domain.LanguageChinese
		opts := newTestOptions(ctrl, PageHome, nil)
		opts.Trial = trialFake{ctrl}
		opts.AgentCLI = &fakeAgentCLIService{detection: agentcli.Detection{Available: []agentcli.DetectedAgent{{Name: "Codex", Provider: "codex"}, {Name: "Claude Code", Provider: "claude"}}}}
		tt := mygoui.NewTester(NewMainView(ctrl, tr, opts), 860, 580)
		advanceOnboardingSplash(t, tt)
		savePNG("intro-access.png", tt)
		syncClick(t, tt, "下一步")
		tt.Frame()
		savePNG("intro-local.png", tt)
		syncClick(t, tt, "下一步：试说一句")
		tt.Frame()
		savePNG("intro-trial.png", tt)
		assertNoReactiveBugs(t, tt)
	}

	// 1. Minimal Home with 6-item Sidebar & 2x2 Readiness Card (Light, Chinese)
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
			PartialText: "大家好，正在测试极简版 Mypeless 的三栏导航与语音输入体验。",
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
		tt := mygoui.NewTester(NewMainView(ctrl, tr, opts), 1040, 1180)
		waitFor(t, tt, "home minimal light", func() bool {
			return tt.HasText("语音与润色") && tt.HasText("手机连接") && tt.HasText("词库与规则") && !tt.HasText("展开二维码")
		})
		tt.Advance(150 * time.Millisecond)
		savePNG("main-home-minimal-light.png", tt)
		assertNoReactiveBugs(t, tt)
	}

	// 2. Minimal Settings Tab 0: Capabilities (Light, Chinese)
	{
		ctrl := newFakeController(true)
		ctrl.snap.Settings.Language = domain.LanguageChinese
		ctrl.snap.Settings.Theme = domain.ThemeLight
		ctrl.snap.Settings.STT.Provider = domain.STTAppleSpeech
		ctrl.snap.Settings.STT.Language = "zh-CN"
		ctrl.snap.Settings.STT.Languages = []string{"zh-CN", "en-US", "ja-JP"}
		tt := mygoui.NewTester(NewMainView(ctrl, tr, newTestOptions(ctrl, PageSettings, nil)), 1040, 760)
		waitFor(t, tt, "settings stt minimal", func() bool {
			return tt.HasText("快捷切换语种列表") && tt.HasText("仅本机离线识别") && tt.HasText("试音")
		})
		tt.Advance(120 * time.Millisecond)
		savePNG("main-settings-stt-minimal-light.png", tt)
		assertNoReactiveBugs(t, tt)
	}

	// 3. Minimal Settings Tab 0: AI Polish card via PagePolish alias (Light, Chinese)
	{
		ctrl := newFakeController(true)
		ctrl.snap.Settings.Language = domain.LanguageChinese
		ctrl.snap.Settings.Theme = domain.ThemeLight
		ctrl.snap.Settings.AutoPolish = true
		tt := mygoui.NewTester(NewMainView(ctrl, tr, newTestOptions(ctrl, PagePolish, nil)), 1040, 1200)
		waitFor(t, tt, "settings ai config minimal", func() bool {
			return tt.HasText("开启 AI 润色") && tt.HasText("AI 服务")
		})
		tt.Advance(120 * time.Millisecond)
		savePNG("main-settings-ai-minimal-light.png", tt)
		assertNoReactiveBugs(t, tt)
	}

	// 4. Minimal Settings Tab 3: Basics & Permissions — macOS Dictation Preset (Light, Chinese)
	{
		ctrl := newFakeController(true)
		ctrl.snap.Settings.Language = domain.LanguageChinese
		ctrl.snap.Settings.Theme = domain.ThemeLight
		ctrl.snap.Settings.Hotkeys.Bindings[0] = domain.HotkeyBinding{
			Mode:      domain.HotkeyPTT,
			Modifiers: []domain.HotkeyModifier{domain.ModifierControl},
			DoubleTap: true,
		}
		tt := mygoui.NewTester(NewMainView(ctrl, tr, newTestOptions(ctrl, PageSettings, nil)), 1040, 1020)
		if err := tt.Click("系统与设备"); err != nil {
			t.Fatal(err)
		}
		waitFor(t, tt, "settings basic macOS preset", func() bool {
			return tt.HasText("开始听写") &&
				tt.HasText("连按两下 Control 键") &&
				tt.HasText("2× ⌃") &&
				tt.HasText("翻译目标语言") &&
				tt.HasText("常规与权限")
		})
		tt.Advance(120 * time.Millisecond)
		savePNG("main-settings-basic-minimal-light.png", tt)
		assertNoReactiveBugs(t, tt)
	}

	// 4a. Minimal Settings Tab 3: Basics & Permissions — Custom Hotkey Expanded (Light, Chinese)
	{
		ctrl := newFakeController(true)
		ctrl.snap.Settings.Language = domain.LanguageChinese
		ctrl.snap.Settings.Theme = domain.ThemeLight
		ctrl.snap.Settings.Hotkeys.Bindings[0] = domain.HotkeyBinding{
			Mode:          domain.HotkeyPTT,
			Modifiers:     []domain.HotkeyModifier{domain.ModifierFn},
			DoubleTapHold: true,
		}
		tt := mygoui.NewTester(NewMainView(ctrl, tr, newTestOptions(ctrl, PageSettings, nil)), 1040, 1140)
		if err := tt.Click("系统与设备"); err != nil {
			t.Fatal(err)
		}
		waitFor(t, tt, "settings basic custom expanded", func() bool {
			return tt.HasText("开始听写") &&
				tt.HasText("自定义…") &&
				tt.HasText("双击并按住")
		})
		tt.Advance(120 * time.Millisecond)
		savePNG("main-settings-hotkey-custom-light.png", tt)
		assertNoReactiveBugs(t, tt)
	}

	// 4b. System -> Devices & Sync with Connected LAN Phone Mic + HostName & LocalIPs (Light, Chinese)
	{
		ctrl := newFakeController(true)
		ctrl.snap.Settings.Language = domain.LanguageChinese
		ctrl.snap.Settings.Theme = domain.ThemeLight
		ctrl.devices = append(ctrl.devices, domain.AudioDevice{ID: "phone-lan-1", Name: "LAN Phone", Remote: true, Default: true})
		phone := newFakeRotatingPhoneMicService(domain.PhoneMicState{
			HostName:  "elm.local",
			LocalIPs:  []string{"192.168.1.10"},
			Connected: true,
			Route:     "lan",
			PeerIP:    "192.168.1.42",
			Rate:      16000,
			Packets:   3240,
			Level:     0.64,
			Control:   true,
		})
		opts := newTestOptions(ctrl, PagePhonePairing, nil)
		opts.PhoneMic = phone
		tt := mygoui.NewTester(NewMainView(ctrl, tr, opts), 1040, 1180)
		waitFor(t, tt, "phonemic connected light", func() bool {
			return tt.HasText("本机：elm.local · 192.168.1.10") &&
				tt.HasText("对端 IP 192.168.1.42") &&
				tt.HasText("当前输入设备") &&
				tt.HasText("静音") &&
				tt.HasText("断开连接")
		})
		assertNoPhoneMicIDOrCodeText(t, tt)
		tt.Advance(150 * time.Millisecond)
		savePNG("main-home-phonemic-connected-light.png", tt)
		assertNoReactiveBugs(t, tt)
	}

	// 4c. System -> Devices & Sync with LAN Phone Mic QR Invite (Light, Chinese)
	{
		ctrl := newFakeController(true)
		ctrl.snap.Settings.Language = domain.LanguageChinese
		ctrl.snap.Settings.Theme = domain.ThemeLight
		phone := newFakeRotatingPhoneMicService(domain.PhoneMicState{
			HostName: "elm.local",
			LocalIPs: []string{"192.168.1.10"},
			Waiting:  true,
			Invite:   "http://192.168.1.10:54810/mic?t=shot-collapsed",
			QR:       sampleTestQRMatrix(),
		})
		opts := newTestOptions(ctrl, PagePhonePairing, nil)
		opts.PhoneMic = phone
		tt := mygoui.NewTester(NewMainView(ctrl, tr, opts), 1040, 960)
		waitFor(t, tt, "phonemic qr light", func() bool {
			return tt.HasText("本机：elm.local · 192.168.1.10") &&
				tt.HasText("等待扫码") &&
				tt.HasText("复制链接") && tt.HasText("安全与高级") && tt.HasText("停止监听")
		})
		assertNoPhoneMicIDOrCodeText(t, tt)
		tt.Advance(150 * time.Millisecond)
		savePNG("main-home-phonemic-qr-light.png", tt)
		assertNoReactiveBugs(t, tt)
	}

	// 5. System -> Devices & Sync with LAN Phone Mic QR Invite (Dark, Chinese)
	{
		ctrl := newFakeController(true)
		ctrl.snap.Settings.Language = domain.LanguageChinese
		ctrl.snap.Settings.Theme = domain.ThemeDark
		phone := newFakeRotatingPhoneMicService(domain.PhoneMicState{
			HostName: "elm.local",
			LocalIPs: []string{"192.168.1.10"},
			Waiting:  true,
			Invite:   "http://192.168.1.10:54810/mic?t=shot-dark",
			QR:       sampleTestQRMatrix(),
		})
		opts := newTestOptions(ctrl, PagePhonePairing, nil)
		opts.PhoneMic = phone
		tt := mygoui.NewTesterWith(NewMainView(ctrl, tr, opts), 1040, 960, mygoui.TesterOptions{Dark: true})
		waitFor(t, tt, "qr dark expanded", func() bool {
			return tt.HasText("等待扫码") && tt.HasText("复制链接") && tt.HasText("安全与高级") && tt.HasText("停止监听")
		})
		assertNoPhoneMicIDOrCodeText(t, tt)
		tt.Advance(150 * time.Millisecond)
		savePNG("main-home-phonemic-qr-dark.png", tt)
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
		tt := mygoui.NewTesterWith(NewMainView(ctrl, tr, newTestOptions(ctrl, PageSettings, nil)), 1040, 900, mygoui.TesterOptions{Dark: true})
		waitFor(t, tt, "settings cloud stt auto multilingual", func() bool {
			return tt.HasText("自动多语言 / 中英混说（推荐）") && tt.HasText("编辑该供应商 ›")
		})
		tt.Advance(120 * time.Millisecond)
		savePNG("main-settings-stt-cloud-dark.png", tt)
		assertNoReactiveBugs(t, tt)
	}

	// 7. Settings AI Polish OFF on Tab 0 (Light, Chinese)
	{
		ctrl := newFakeController(true)
		ctrl.snap.Settings.Language = domain.LanguageChinese
		ctrl.snap.Settings.Theme = domain.ThemeLight
		ctrl.snap.Settings.AutoPolish = false
		tt := mygoui.NewTester(NewMainView(ctrl, tr, newTestOptions(ctrl, PagePolish, nil)), 1040, 1080)
		waitFor(t, tt, "settings ai polish off", func() bool {
			return tt.HasText("纯听写模式，说完直接上屏。")
		})
		tt.Advance(120 * time.Millisecond)
		savePNG("main-settings-aipolish-off-light.png", tt)
		assertNoReactiveBugs(t, tt)
	}
}

func TestHomeStreamingPreviewAndCachedModelFallback(t *testing.T) {
	tr := &i18n.Translator{}
	ctrl := newFakeController(true)
	ctrl.snap.Settings.Language = domain.LanguageChinese
	ctrl.snap.Settings.AutoPolish = true
	ctrl.snap.Settings.LLM = domain.LLMConfig{
		Provider:    "deepseek",
		BaseURL:     "https://api.deepseek.com/v1",
		Model:       "",
		CachedModel: "deepseek-chat",
	}
	ctrl.snap.Capsule = domain.CapsuleState{
		Phase:       domain.CapsulePolishing,
		Mode:        domain.HotkeyPTT,
		PartialText: "嗯那个明天我们把流式润色合并上线",
		AIProvider:  "deepseek",
		AIModel:     "deepseek-chat",
	}

	tt := mygoui.NewTester(NewMainView(ctrl, tr, newTestOptions(ctrl, PageHome, nil)), 1040, 820)

	// 1. Config summary falls back to LLM.CachedModel when LLM.Model is empty;
	// live preview shows Draft before PolishedText starts streaming + model badge.
	waitFor(t, tt, "home cached model and draft preview", func() bool {
		return tt.HasExactText("DeepSeek Chat · DeepSeek") &&
			tt.HasText("DeepSeek Chat · DeepSeek") &&
			tt.HasText("原稿") &&
			tt.HasText("嗯那个明天我们把流式润色合并上线")
	})

	// 2. Once PolishedText streams in, Home switches to AI Polish tag and streaming text.
	ctrl.mu.Lock()
	ctrl.snap.Capsule.PolishedText = "明天我们把流式润色功能合并上线。"
	ctrl.publishLocked(false)
	ctrl.mu.Unlock()

	waitFor(t, tt, "home streaming polished text", func() bool {
		return tt.HasText("AI 润色") &&
			tt.HasText("明天我们把流式润色功能合并上线。") &&
			!tt.HasText("嗯那个明天我们把流式润色合并上线")
	})

	// 3. Explicit LLM.Model takes precedence over CachedModel in config summary.
	ctrl.mu.Lock()
	ctrl.snap.Settings.LLM.Model = "deepseek-reasoner"
	ctrl.publishLocked(false)
	ctrl.mu.Unlock()

	waitFor(t, tt, "home explicit model overrides cached", func() bool {
		return tt.HasText("DeepSeek Reasoner · DeepSeek")
	})

	assertNoReactiveBugs(t, tt)
}

func TestSettingsCachedModelPlaceholder(t *testing.T) {
	tr := &i18n.Translator{}

	// 1. Direct placeholder resolution tests (Chinese, English, endpoint change, empty fallback).
	cachedCfg := domain.LLMConfig{
		Provider:    "openai",
		BaseURL:     "https://api.openai.com/v1",
		Model:       "",
		CachedModel: "gpt-4o-mini",
	}
	if got := llmModelInputPlaceholderFor(tr, domain.LanguageChinese, cachedCfg, cachedCfg); got != "默认：gpt-4o-mini（已缓存）" {
		t.Fatalf("zh cached placeholder = %q, want %q", got, "默认：gpt-4o-mini（已缓存）")
	}
	if got := llmModelInputPlaceholderFor(tr, domain.LanguageEnglish, cachedCfg, cachedCfg); got != "Default: gpt-4o-mini (cached)" {
		t.Fatalf("en cached placeholder = %q, want %q", got, "Default: gpt-4o-mini (cached)")
	}
	// Changing BaseURL in draft ignores stale CachedModel from the previous endpoint.
	changedURL := cachedCfg
	changedURL.BaseURL = "https://api.deepseek.com/v1"
	if got := llmModelInputPlaceholderFor(tr, domain.LanguageEnglish, changedURL, cachedCfg); got != "e.g. gpt-4o-mini" {
		t.Fatalf("changed endpoint placeholder = %q, want %q", got, "e.g. gpt-4o-mini")
	}
	// Empty CachedModel falls back to default example placeholder.
	emptyCfg := domain.LLMConfig{Provider: "openai", BaseURL: "https://api.openai.com/v1"}
	if got := llmModelInputPlaceholderFor(tr, domain.LanguageChinese, emptyCfg, emptyCfg); got != "例如 gpt-4o-mini" {
		t.Fatalf("empty cached placeholder = %q, want %q", got, "例如 gpt-4o-mini")
	}

	// 2. Render Settings AI Config tab with empty Model + CachedModel and confirm clean rendering
	// and visual placeholder difference compared to empty CachedModel.
	ctrl := newFakeController(true)
	ctrl.snap.Settings.Language = domain.LanguageChinese
	ctrl.snap.Settings.AutoPolish = true
	ctrl.snap.Settings.LLM = cachedCfg

	tt := mygoui.NewTester(NewMainView(ctrl, tr, newTestOptions(ctrl, PagePolish, nil)), 1040, 1280)
	waitFor(t, tt, "settings ai config tab ready", func() bool {
		return tt.HasText("LLM 模型") && tt.HasText("获取可用模型")
	})
	tt.Advance(100 * time.Millisecond)
	imgWithCached := tt.Image()

	ctrlEmpty := newFakeController(true)
	ctrlEmpty.snap.Settings.Language = domain.LanguageChinese
	ctrlEmpty.snap.Settings.AutoPolish = true
	ctrlEmpty.snap.Settings.LLM = emptyCfg

	ttEmpty := mygoui.NewTester(NewMainView(ctrlEmpty, tr, newTestOptions(ctrlEmpty, PagePolish, nil)), 1040, 1280)
	waitFor(t, ttEmpty, "settings ai config tab empty ready", func() bool {
		return ttEmpty.HasText("LLM 模型") && ttEmpty.HasText("获取可用模型")
	})
	ttEmpty.Advance(100 * time.Millisecond)
	imgWithoutCached := ttEmpty.Image()

	if bytes.Equal(imgWithCached.Pix, imgWithoutCached.Pix) {
		t.Fatal("expected Settings model input placeholder render to reflect CachedModel")
	}

	assertNoReactiveBugs(t, tt)
	assertNoReactiveBugs(t, ttEmpty)
}

type fakeHistoryAudioPlayer struct {
	mu      sync.Mutex
	played  []string
	stops   int
	onEnded func()
	playErr error
}

func (f *fakeHistoryAudioPlayer) Play(path string, onEnded func()) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.playErr != nil {
		return f.playErr
	}
	f.played = append(f.played, path)
	f.onEnded = onEnded
	return nil
}

func (f *fakeHistoryAudioPlayer) Stop() {
	f.mu.Lock()
	f.stops++
	f.onEnded = nil
	f.mu.Unlock()
}

func (f *fakeHistoryAudioPlayer) finish() {
	f.mu.Lock()
	cb := f.onEnded
	f.onEnded = nil
	f.mu.Unlock()
	if cb != nil {
		cb()
	}
}

func TestHistoryAudioPlaybackControls(t *testing.T) {
	ctrl := newFakeController(true)
	ctrl.history = []domain.HistoryEntry{
		{
			ID:            101,
			CreatedAt:     time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC),
			RawText:       "entry with audio",
			ProcessedText: "Entry with audio.",
			Duration:      3 * time.Second,
			AudioPath:     "/tmp/audio/101.m4a",
			OutputStatus:  domain.OutputInserted,
		},
		{
			ID:            102,
			CreatedAt:     time.Date(2026, 12, 14, 11, 0, 0, 0, time.UTC),
			RawText:       "entry without audio",
			ProcessedText: "Entry without audio.",
			Duration:      2 * time.Second,
			OutputStatus:  domain.OutputInserted,
		},
	}

	player := &fakeHistoryAudioPlayer{}
	opts := newTestOptions(ctrl, PageHistory, nil)
	opts.HistoryAudioPlayer = player
	tt := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 1040, 760)

	waitFor(t, tt, "history audio play button visible", func() bool {
		return tt.HasText("Entry with audio.") && tt.HasText("Play")
	})

	// Entry without audio should not render a play button.
	if err := tt.Click("Play 102"); err == nil {
		t.Fatal("expected no Play button for entry without audio")
	}

	// Clicking Play starts playback and flips button text to Stop.
	if err := tt.Click("Play 101"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "playing state toggles button to Stop", func() bool {
		return tt.HasText("Stop")
	})
	player.mu.Lock()
	if len(player.played) != 1 || player.played[0] != "/tmp/audio/101.m4a" {
		t.Fatalf("played = %v, want [/tmp/audio/101.m4a]", player.played)
	}
	player.mu.Unlock()

	// Natural playback end resets button back to Play.
	player.finish()
	waitFor(t, tt, "finished playback restores Play button", func() bool {
		return tt.HasText("Play") && !tt.HasText("Stop")
	})

	// Clicking Play then clicking again stops playback.
	if err := tt.Click("Play 101"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "second play active", func() bool { return tt.HasText("Stop") })
	if err := tt.Click("Play 101"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "manual stop restores Play", func() bool { return tt.HasText("Play") && !tt.HasText("Stop") })
	player.mu.Lock()
	if player.stops == 0 {
		t.Fatal("expected player.Stop() to be called")
	}
	player.mu.Unlock()

	assertNoReactiveBugs(t, tt)
}

func TestSettingsSaveHistoryAudioToggle(t *testing.T) {
	ctrl := newFakeController(true)
	tr := &i18n.Translator{}
	tt := mygoui.NewTester(NewMainView(ctrl, tr, newTestOptions(ctrl, PageSettings, nil)), 1040, 1100)

	if err := tt.Click("System & Devices"); err != nil {
		t.Fatal(err)
	}
	syncClick(t, tt, "General & Permissions")
	waitFor(t, tt, "save history audio setting visible", func() bool {
		return tt.HasText("Save history audio")
	})
	if !ctrl.Snapshot().Settings.History.SaveAudio() {
		t.Fatal("expected history audio saving enabled by default")
	}

	if err := tt.Click("Save history audio"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("Save Settings"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "disable audio persisted", func() bool {
		return ctrl.Snapshot().Settings.History.DisableAudio
	})

	assertNoReactiveBugs(t, tt)
}

func TestVersionDisplayInMainSidebarAndSettings(t *testing.T) {
	ctrl := newFakeController(true)
	ctrl.snap.Settings.Language = domain.LanguageEnglish
	opts := newTestOptions(ctrl, PageSettings, nil)
	opts.AppVersion = "v0.2.5"
	opts.Updater = updater.NewManager(updater.Options{})
	tester := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 1040, 2200)
	if !tester.HasText("v0.2.5") || tester.HasText("Check for Updates") {
		t.Fatal(tester.Texts())
	}
	syncClick(t, tester, "System & Devices")
	syncClick(t, tester, "General & Permissions")
	if strings.Count(strings.Join(tester.Texts(), " "), "v0.2.5") != 1 || !tester.HasText("Check for Updates") {
		t.Fatal(tester.Texts())
	}
}

func TestReadySettingsAfterBannerDismissal(t *testing.T) {
	ctrl := newFakeController(true)
	ctrl.snap.Settings.Language = domain.LanguageEnglish
	opts := newTestOptions(ctrl, PageSettings, nil)
	opts.Updater = updater.NewManager(updater.Options{})
	opts.UpdateFeed = NewUpdateFeed()
	opts.UpdateFeed.Publish(updater.UpdateSnapshot{Phase: updater.PhaseReadyToRestart, CurrentVersion: "0.2.5", TargetVersion: "0.2.6"})
	tester := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 1040, 2200)
	if err := tester.Click("Later"); err != nil {
		t.Fatal(err)
	}
	if tester.HasText("Restart to update") {
		t.Fatal("banner still visible")
	}
	if err := tester.Click("System & Devices"); err != nil {
		t.Fatal(err)
	}
	syncClick(t, tester, "General & Permissions")
	if !tester.HasText("Restart to Update") || !tester.HasText("Update v0.2.6 has been downloaded.") {
		t.Fatal(tester.Texts())
	}
}

func TestSmallUsageTotals(t *testing.T) {
	label := func(key string, args ...any) string { return key }
	data := &domain.UsageSummary{MonthCostUSD: 0.0000264}
	if got := usageTotal(label, data); got != "$0.000026" {
		t.Fatal(got)
	}
	data.UnpricedCalls = 1
	if got := usageTotal(label, data); got != "≥$0.000026" {
		t.Fatal(got)
	}
	data.MonthCostUSD = 0
	if got := usageTotal(label, data); got != "unknown" {
		t.Fatal(got)
	}
}

func TestWritingOptionsAndAppScene(t *testing.T) {
	ctrl := newFakeController(true)
	tt := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, newTestOptions(ctrl, PageScenes, nil)), 1060, 1600)
	syncClick(t, tt, "Writing Rules")
	waitFor(t, tt, "existing app rule and writing context", func() bool {
		return tt.HasText("Slack") && tt.HasText("Custom polish instructions")
	})
	syncClick(t, tt, "Custom polish instructions")
	tt.Type("Keep acronyms")
	syncClick(t, tt, "Add app style")
	syncClick(t, tt, "App name")
	tt.Type("Messages")
	syncClick(t, tt, "Writing instructions")
	tt.Type("Keep it short")
	syncClick(t, tt, "Save")
	waitFor(t, tt, "rule saved separately", func() bool {
		if _, editing := tt.Find("Writing instructions"); editing {
			return false
		}
		rules, _ := ctrl.ListAppStyleRules(t.Context())
		return len(rules) == 2 && rules[1].Instructions == "Keep it short" && ctrl.Snapshot().Settings.PolishInstructions == "" && tt.HasText("Save Settings")
	})
	syncClick(t, tt, "Save Settings")
	waitFor(t, tt, "polish instructions", func() bool { return ctrl.Snapshot().Settings.PolishInstructions == "Keep acronyms" })
	assertNoReactiveBugs(t, tt)
}

type cardController struct {
	*fakeController
	editor domain.VocabularyEditor
}

func (c *cardController) Vocabulary() domain.VocabularyEditor { return c.editor }

func TestVocabularyUndoAndRestore(t *testing.T) {
	words, err := stt.OpenVocabulary(filepath.Join(t.TempDir(), "vocabulary.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := words.SetWord("MyGo", true); err != nil {
		t.Fatal(err)
	}
	c := &cardController{newFakeController(true), words}
	view := mygoui.NewTester(NewMainView(c, &i18n.Translator{}, newTestOptions(c.fakeController, PageScenes, nil)), 1050, 900)
	syncClick(t, view, "MyGo")
	waitFor(t, view, "detail bar shown", func() bool { return view.HasText("Flag for review") && view.HasText("Block term") })
	syncClick(t, view, "Flag for review")
	waitFor(t, view, "flagged", func() bool { return view.HasText("Flagged 1") })
	syncClick(t, view, "Block term")
	waitFor(t, view, "blocked", func() bool { return len(words.ListBlocked()) == 1 })
	syncClick(t, view, "Undo")
	waitFor(t, view, "undo restored yellow card", func() bool {
		ws := words.ListWords()
		return len(ws) > 0 && ws[0].Text == "MyGo" && ws[0].Card == domain.VocabCardYellow && ws[0].Pinned
	})
	syncClick(t, view, "MyGo")
	syncClick(t, view, "Unflag")
	waitFor(t, view, "unflagged", func() bool {
		ws := words.ListWords()
		return len(ws) > 0 && ws[0].Card == domain.VocabCardNone && ws[0].Pinned
	})
	syncClick(t, view, "Block term")
	waitFor(t, view, "blocked again", func() bool { return len(words.ListBlocked()) == 1 && view.HasText("Blocked 1") })
	syncClick(t, view, "Blocked 1")
	waitFor(t, view, "blocked attribution shown", func() bool { return view.HasText("Blocked manually") && view.HasText("Restore MyGo") || view.HasText("Restore") })
	syncClick(t, view, "Restore MyGo")
	waitFor(t, view, "restored", func() bool { return len(words.ListBlocked()) == 0 && words.Words()[0].Pinned })
	assertNoReactiveBugs(t, view)
}

func TestAgentSessionMovesBetweenWindows(t *testing.T) {
	c := newFakeController(true)
	opts := newTestOptions(c, PageAgent, nil)
	p := overlay.NewAgentPresenter()
	opts.AgentPresenter = p
	run := consoleFixture()
	p.UpdateFromRunState(run)
	opts.AgentCLI = &fakeAgentCLIService{runState: run}
	view := mygoui.NewTester(NewMainView(c, &i18n.Translator{}, opts), 1050, 800)
	syncClick(t, view, "Pop out ↗")
	waitFor(t, view, "floating", func() bool { return view.HasText("Session open in floating window") && !view.HasText("Read polish.md") })
	syncClick(t, view, "Dock to app")
	waitFor(t, view, "docked", func() bool { return p.Mode() == overlay.ModeDocked && view.HasText("Read polish.md") })
	syncClick(t, view, "Back to Home")
	waitFor(t, view, "background", func() bool { return p.Mode() == overlay.ModeHidden })
	assertNoReactiveBugs(t, view)
}

type replayController struct {
	*fakeController
	retranscribe func(context.Context, int64) (domain.Transcription, error)
}

func (c replayController) RetranscribeHistory(ctx context.Context, id int64) (domain.Transcription, error) {
	if c.retranscribe != nil {
		return c.retranscribe(ctx, id)
	}
	if id != 101 {
		return domain.Transcription{}, domain.ErrNotFound
	}
	return domain.Transcription{Text: "Complete new transcript"}, nil
}

func TestHistoryRetranscribe(t *testing.T) {
	longReplay := strings.Repeat("Complete new transcript from the original lossless recording with every sentence preserved cleanly. ", 5)
	attempts := 0
	ctrl := newFakeController(true)
	ctrl.snap.Settings.STT.Provider = domain.STTOMLX
	ctrl.history = []domain.HistoryEntry{
		{ID: 101, AudioPath: "/tmp/test.caf", RawText: "Original recording", Duration: 10 * time.Minute, CreatedAt: time.Now()},
	}
	var copied []string
	opts := newTestOptions(ctrl, PageHistory, &copied)
	opts.HistoryAudioPlayer = &fakeHistoryAudioPlayer{}
	rc := replayController{
		fakeController: ctrl,
		retranscribe: func(_ context.Context, id int64) (domain.Transcription, error) {
			if id != 101 {
				return domain.Transcription{}, domain.ErrNotFound
			}
			attempts++
			if attempts == 1 {
				return domain.Transcription{}, fmt.Errorf("engine unavailable")
			}
			return domain.Transcription{Text: longReplay}, nil
		},
	}

	tt := mygoui.NewTester(NewMainView(rc, &i18n.Translator{}, opts), 780, 680)
	waitFor(t, tt, "retranscribe button", func() bool { return tt.HasText("Re-transcribe") })

	// First attempt fails -> inline error with Try Again button.
	if err := tt.Click("Re-transcribe 101"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "inline error", func() bool {
		return tt.HasText("Couldn’t re-transcribe. Check your speech settings and try again.") && tt.HasText("Try Again")
	})

	// Retry succeeds -> shows comparison result with engine name while keeping original text.
	if err := tt.Click("Try Again 101"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "both transcripts", func() bool {
		return tt.HasText("New transcript · oMLX") && tt.HasText("Original recording") && tt.HasText("Show more")
	})

	// Copy new transcript while collapsed still copies full text.
	if err := tt.Click("Copy New transcript 101"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "copied new transcript", func() bool { return len(copied) == 1 && tt.HasText("Copied") })
	if copied[0] != strings.TrimSpace(longReplay) {
		t.Fatalf("copied = %q, want full replay text", copied[0])
	}

	// Dismiss new transcript cleanly.
	if err := tt.Click("Close New transcript 101"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "dismissed", func() bool { return !tt.HasText("New transcript · oMLX") })
	assertNoReactiveBugs(t, tt)
}

func TestHistoryRetranscribeScreenshots(t *testing.T) {
	outDir := os.Getenv("MYPELESS_RETRANSCRIBE_SHOTS_DIR")
	if outDir == "" {
		outDir = t.TempDir()
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatal(err)
	}

	cst := time.FixedZone("CST", 8*3600)
	now := time.Date(2026, 12, 21, 10, 30, 0, 0, cst)

	makeHistory := func() []domain.HistoryEntry {
		return []domain.HistoryEntry{
			{
				ID:            601,
				CreatedAt:     time.Date(2026, 12, 21, 2, 18, 0, 0, time.UTC),
				RawText:       "今天我们把长语音流式识别的后半段截断问题查清楚了，但是刚才只录进来了前半句。",
				ProcessedText: "今天我们把长语音流式识别的后半段截断问题查清楚了，但是刚才只录进来了前半句。",
				Duration:      6*time.Minute + 42*time.Second,
				Provider:      domain.STTSGLangOmni,
				AppName:       "Cursor",
				OutputStatus:  domain.OutputInserted,
				PolishStatus:  domain.PolishNone,
				AudioPath:     "/tmp/audio/601.caf",
			},
			{
				ID:            602,
				CreatedAt:     time.Date(2026, 12, 21, 2, 5, 0, 0, time.UTC),
				RawText:       "呃等下发版前记得核对签名证书和历史录音的无损归档路径",
				ProcessedText: "发版前请核对签名证书与历史录音归档路径。",
				Duration:      1*time.Minute + 15*time.Second,
				Provider:      domain.STTOMLX,
				AppName:       "Visual Studio Code Insiders",
				SceneID:       string(domain.SceneEmail),
				SceneName:     "Email",
				OutputStatus:  domain.OutputInserted,
				PolishStatus:  domain.PolishDone,
				LLMModel:      "Qwen3-8B",
				LLMLocalFree:  true,
				AudioPath:     "/tmp/audio/602.caf",
			},
			{
				ID:            603,
				CreatedAt:     time.Date(2026, 12, 21, 1, 40, 0, 0, time.UTC),
				RawText:       "这段在弱网下试着重新识别一下看报错提示是否清晰。",
				ProcessedText: "这段在弱网下试着重新识别一下看报错提示是否清晰。",
				Duration:      38 * time.Second,
				Provider:      domain.STTOpenAI,
				AppName:       "Notes",
				OutputStatus:  domain.OutputInserted,
				PolishStatus:  domain.PolishFailed,
				PolishMessage: domain.Message{Key: "history.polishReason.timeout"},
				AudioPath:     "/tmp/audio/603.caf",
			},
		}
	}

	saveShot := func(t *testing.T, name string, tt *mygoui.Tester) {
		t.Helper()
		tt.Advance(150 * time.Millisecond)
		img := tt.Image()
		var buf bytes.Buffer
		if err := png.Encode(&buf, img); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(outDir, name), buf.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
		assertNoReactiveBugs(t, tt)
	}

	cases := []struct {
		name string
		dark bool
		w, h float32
		lang domain.Language
	}{
		{name: "retranscribe-dark-980-zh.png", dark: true, w: 980, h: 780, lang: domain.LanguageChinese},
		{name: "retranscribe-light-980-zh.png", dark: false, w: 980, h: 780, lang: domain.LanguageChinese},
		{name: "retranscribe-dark-780-narrow-zh.png", dark: true, w: 780, h: 860, lang: domain.LanguageChinese},
		{name: "retranscribe-dark-780-narrow-en.png", dark: true, w: 780, h: 860, lang: domain.LanguageEnglish},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctrl := newFakeController(true)
			ctrl.snap.Settings.Language = tc.lang
			ctrl.snap.Settings.STT.Provider = domain.STTOMLX
			if tc.dark {
				ctrl.snap.Settings.Theme = domain.ThemeDark
			} else {
				ctrl.snap.Settings.Theme = domain.ThemeLight
			}
			ctrl.history = makeHistory()

			busyGate := make(chan struct{})
			defer close(busyGate)

			rc := replayController{
				fakeController: ctrl,
				retranscribe: func(ctx context.Context, id int64) (domain.Transcription, error) {
					switch id {
					case 601:
						return domain.Transcription{
							Text: "今天我们把长语音流式识别的后半段截断问题查清楚了：当流式终稿明显短于中间预览时，自动回退到完整原录音重新识别，确保十分钟以上的口述也不会丢字漏句。",
						}, nil
					case 602:
						select {
						case <-busyGate:
						case <-ctx.Done():
						}
						return domain.Transcription{}, context.Canceled
					default:
						return domain.Transcription{}, fmt.Errorf("speech engine offline")
					}
				},
			}

			opts := newTestOptions(ctrl, PageHistory, nil)
			opts.Now = func() time.Time { return now }
			opts.HistoryAudioPlayer = &fakeHistoryAudioPlayer{}

			var tt *mygoui.Tester
			if tc.dark {
				tt = mygoui.NewTesterWith(NewMainView(rc, &i18n.Translator{}, opts), tc.w, tc.h, mygoui.TesterOptions{Dark: true})
			} else {
				tt = mygoui.NewTester(NewMainView(rc, &i18n.Translator{}, opts), tc.w, tc.h)
			}

			retransLabel := "重新识别"
			playLabel := "播放"
			busyText := "识别中…"
			errText := "重新识别失败，请检查语音设置后重试。"
			if tc.lang == domain.LanguageEnglish {
				retransLabel = "Re-transcribe"
				playLabel = "Play"
				busyText = "Transcribing…"
				errText = "Couldn’t re-transcribe. Check your speech settings and try again."
			}
			waitFor(t, tt, "history rendered", func() bool { return tt.HasText(retransLabel) })

			// Trigger 603 (error) and 602 (busy) before 601 expands the top card.
			if err := tt.Click(fmt.Sprintf("%s 603", retransLabel)); err != nil {
				t.Fatal(err)
			}
			waitFor(t, tt, "603 error", func() bool { return tt.HasText(errText) })

			if err := tt.Click(fmt.Sprintf("%s 602", retransLabel)); err != nil {
				t.Fatal(err)
			}
			waitFor(t, tt, "602 busy", func() bool { return tt.HasText(busyText) })

			if err := tt.Click(fmt.Sprintf("%s 601", playLabel)); err != nil {
				t.Fatal(err)
			}
			if err := tt.Click(fmt.Sprintf("%s 601", retransLabel)); err != nil {
				t.Fatal(err)
			}
			waitFor(t, tt, "601 retranscribed", func() bool { return tt.HasText("确保十分钟以上的口述也不会丢字漏句") })

			saveShot(t, tc.name, tt)
		})
	}

	// Settings -> General screenshot to verify history.replayStorage copy.
	t.Run("settings-general-audio-dark.png", func(t *testing.T) {
		ctrl := newFakeController(true)
		ctrl.snap.Settings.Language = domain.LanguageChinese
		ctrl.snap.Settings.Theme = domain.ThemeDark
		opts := newTestOptions(ctrl, PageSystem, nil)
		tt := mygoui.NewTesterWith(NewMainView(ctrl, &i18n.Translator{}, opts), 980, 920, mygoui.TesterOptions{Dark: true})
		syncClick(t, tt, "常规与权限")
		waitFor(t, tt, "save history audio setting", func() bool { return tt.HasText("保留历史记录音频") })
		saveShot(t, "settings-general-audio-dark.png", tt)
	})
}
