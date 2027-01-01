package ui

import (
	"context"
	"errors"
	"fmt"
	"log"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	mygoui "github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/agentcli"
	"github.com/ybbapp/mypeless/internal/codexrpc"
	"github.com/ybbapp/mypeless/internal/displayctrl"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/i18n"
	"github.com/ybbapp/mypeless/internal/mobiledeploy"
	"github.com/ybbapp/mypeless/internal/phonemic"
	"github.com/ybbapp/mypeless/internal/pricing"
	"github.com/ybbapp/mypeless/internal/profile"
	"github.com/ybbapp/mypeless/internal/stt"
	"github.com/ybbapp/mypeless/internal/ui/overlay"
	"github.com/ybbapp/mypeless/internal/updater"
)

// UpdateFeed fans out background updater snapshots to UI windows and the tray.
type UpdateFeed struct {
	mu      sync.Mutex
	current updater.UpdateSnapshot
	subs    map[chan updater.UpdateSnapshot]struct{}
}

// NewUpdateFeed creates an empty UpdateFeed.
func NewUpdateFeed() *UpdateFeed {
	return &UpdateFeed{subs: make(map[chan updater.UpdateSnapshot]struct{})}
}

// Publish records the latest snapshot and notifies all active subscribers.
func (f *UpdateFeed) Publish(snap updater.UpdateSnapshot) {
	if f == nil {
		return
	}
	f.mu.Lock()
	f.current = snap
	for ch := range f.subs {
		select {
		case ch <- snap:
		default:
			select {
			case <-ch:
			default:
			}
			select {
			case ch <- snap:
			default:
			}
		}
	}
	f.mu.Unlock()
}

// Snapshot returns the most recent published UpdateSnapshot.
func (f *UpdateFeed) Snapshot() updater.UpdateSnapshot {
	if f == nil {
		return updater.UpdateSnapshot{}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.current
}

// Subscribe delivers update snapshots until ctx is canceled.
func (f *UpdateFeed) Subscribe(ctx context.Context) <-chan updater.UpdateSnapshot {
	ch := make(chan updater.UpdateSnapshot, 1)
	if f == nil {
		close(ch)
		return ch
	}
	f.mu.Lock()
	f.subs[ch] = struct{}{}
	// Seed the buffered channel before a concurrent Publish can fill it.
	ch <- f.current
	f.mu.Unlock()
	go func() {
		<-ctx.Done()
		f.mu.Lock()
		delete(f.subs, ch)
		f.mu.Unlock()
	}()
	return ch
}

// Page identifies a top-level destination in the main window sidebar.
type Page string

const (
	PageHome         Page = "home"
	PageHistory      Page = "history"
	PageScenes       Page = "scenes"
	PageSettings     Page = "settings"
	PagePolish       Page = "polish"
	PagePhonePairing Page = "phone_pairing"
	PageAgent        Page = "agent"
	PageSystem       Page = "system"
	PageDisplays     Page = "displays"
)

// Navigator allows external callers (such as the system tray) to switch
// pages on an already-mounted main view safely from any goroutine.
type Navigator struct {
	mu        sync.Mutex
	pending   *Page
	onPage    func(Page)
	onRefresh func(string, bool)
}

// Navigate switches the main window to page p.
func (n *Navigator) Navigate(p Page) {
	if n == nil {
		return
	}
	n.mu.Lock()
	fn := n.onPage
	if fn == nil {
		cp := p
		n.pending = &cp
	}
	n.mu.Unlock()
	if fn != nil {
		fn(p)
	}
}

func (n *Navigator) attach(fn func(Page)) {
	n.mu.Lock()
	n.onPage = fn
	pending := n.pending
	n.pending = nil
	n.mu.Unlock()
	if pending != nil {
		fn(*pending)
	}
}

func (n *Navigator) RefreshVocabulary(message string, failed bool) {
	n.mu.Lock()
	fn := n.onRefresh
	n.mu.Unlock()
	if fn != nil {
		fn(message, failed)
	}
}

func (n *Navigator) detach() {
	n.mu.Lock()
	n.onPage = nil
	n.onRefresh = nil
	n.mu.Unlock()
}

// MicLevelMonitor streams live normalized microphone RMS levels [0, 1] for
// interactive microphone testing without creating a dictation session.
type MicLevelMonitor interface {
	Start(ctx context.Context, deviceID string) (<-chan float32, error)
	Stop()
}

// HistoryAudioPlayer plays archived history audio files on demand.
type HistoryAudioPlayer interface {
	Play(path string, onEnded func()) error
	Stop()
}

// ContinuityDeviceStatus describes a discovered Apple device's mic readiness.
type ContinuityDeviceStatus string

const (
	ContinuityReady        ContinuityDeviceStatus = "ready"
	ContinuityUSBConnected ContinuityDeviceStatus = "usb_connected"
	ContinuityCameraOnly   ContinuityDeviceStatus = "camera_only"
	ContinuityKnownNearby  ContinuityDeviceStatus = "known_nearby"
)

// ContinuityDevice represents an iPhone/iPad discovered by the local scanner.
type ContinuityDevice struct {
	ID        string
	Name      string
	Model     string
	Status    ContinuityDeviceStatus
	Transport string
	Connected bool
	Suspended bool
}

// ContinuityScanReport holds real-time macOS wireless checks and discovered
// Continuity / nearby Apple devices.
type ContinuityScanReport struct {
	ScannedAt        time.Time
	BluetoothOn      *bool
	WiFiOn           *bool
	PhysicalMicCount int
	VirtualMicCount  int
	Devices          []ContinuityDevice
}

// OmniService manages local sglang-omni runtime/model installation and supervised server lifecycle.
type OmniService interface {
	InstallerSnapshot() stt.OmniInstallerSnapshot
	SubscribeInstaller(ctx context.Context) <-chan stt.OmniInstallerSnapshot
	Status() stt.OmniStatus
	SubscribeStatus(ctx context.Context) <-chan stt.OmniStatus
	EnsureAll(ctx context.Context, modelID string) (binaryPath, modelDir string, err error)
	CancelInstall()
	SaveConfig(cfg stt.OmniConfig) error
	Restart(ctx context.Context, modelID string) (stt.OmniEndpoint, error)
	Stop(ctx context.Context) error
	ResetCircuit()
	CancelAutoRecovery()
	OpenLogFile(path string) error
}

// ProfileService manages the local ~/.mypeless/ Markdown polish rules and vocabulary directory.
type ProfileService interface {
	Dir() string
	OpenDir() error
	Summary() profile.Summary
	Reload() (profile.Summary, error)
	AgentMaintenancePrompt(lang domain.Language) string
	MaintenanceStamp() (profile.MaintenanceStamp, error)
	RecordMaintenance(at time.Time, by string) error
	RecordAgentPreference(provider string) error
}

// AgentCLIService detects, launches, and runs local Agent CLIs without surfacing hard errors.
type AgentCLIService interface {
	Detect(cfg domain.AgentCLIConfig) agentcli.Detection
	Launch(ctx context.Context, cfg domain.AgentCLIConfig, req agentcli.LaunchRequest) agentcli.LaunchResult
	RunInApp(ctx context.Context, cfg domain.AgentCLIConfig, req agentcli.LaunchRequest, onDone func(agentcli.RunState)) (started, fallbackCopy bool)
	CancelRun()
	RunState() agentcli.RunState
	SubscribeRun(ctx context.Context) <-chan agentcli.RunState
	MaintenanceHistory() []agentcli.MaintenanceRecord
	PricingStatus(context.Context, string) (pricing.CatalogStatus, error)
	RefreshPricing(context.Context, string) (pricing.CatalogStatus, error)
}

func (a *agentCLIAdapter) PricingStatus(ctx context.Context, source string) (pricing.CatalogStatus, error) {
	return a.runner.PricingStatus(ctx, source)
}

func (a *agentCLIAdapter) RefreshPricing(ctx context.Context, source string) (pricing.CatalogStatus, error) {
	return a.runner.RefreshPricing(ctx, source)
}

type agentCLIAdapter struct {
	mgr    *agentcli.Manager
	runner *agentcli.Runner
}

// NewAgentCLIAdapter wraps an agentcli.Manager and shared agentcli.Runner for UI use.
func NewAgentCLIAdapter(mgr *agentcli.Manager, runner *agentcli.Runner) AgentCLIService {
	if mgr == nil && runner == nil {
		return nil
	}
	if runner == nil && mgr != nil {
		runner = mgr.Runner()
	}
	return &agentCLIAdapter{mgr: mgr, runner: runner}
}

func (a *agentCLIAdapter) Detect(cfg domain.AgentCLIConfig) agentcli.Detection {
	if a == nil || a.mgr == nil {
		return agentcli.Detection{}
	}
	return a.mgr.Detect(cfg)
}

func (a *agentCLIAdapter) Launch(ctx context.Context, cfg domain.AgentCLIConfig, req agentcli.LaunchRequest) agentcli.LaunchResult {
	if a == nil || a.mgr == nil {
		return agentcli.LaunchResult{FallbackCopy: true, Reason: "not_installed"}
	}
	return a.mgr.Launch(ctx, cfg, req)
}

func (a *agentCLIAdapter) RunInApp(ctx context.Context, cfg domain.AgentCLIConfig, req agentcli.LaunchRequest, onDone func(agentcli.RunState)) (started, fallbackCopy bool) {
	if a == nil || a.runner == nil {
		return false, true
	}
	return a.runner.Start(ctx, cfg, req, "manual", onDone)
}

func (a *agentCLIAdapter) CancelRun() {
	if a == nil || a.runner == nil {
		return
	}
	a.runner.Cancel()
}

func (a *agentCLIAdapter) RunState() agentcli.RunState {
	if a == nil || a.runner == nil {
		return agentcli.RunState{Status: "idle"}
	}
	return a.runner.State()
}

func (a *agentCLIAdapter) SubscribeRun(ctx context.Context) <-chan agentcli.RunState {
	if a == nil || a.runner == nil {
		ch := make(chan agentcli.RunState)
		close(ch)
		return ch
	}
	return a.runner.Subscribe(ctx)
}

func (a *agentCLIAdapter) MaintenanceHistory() []agentcli.MaintenanceRecord {
	if a == nil || a.runner == nil {
		return nil
	}
	return a.runner.History()
}

// DisplayControlService exposes local display topology, brightness, mode
// switching, color profile locking, and recovery operations to the desktop UI.
type DisplayControlService interface {
	Snapshot() displayctrl.Snapshot
	Watch(ctx context.Context) <-chan struct{}
	Refresh(ctx context.Context) error
	SetEnabled(ctx context.Context, id string, on bool) error
	SetBrightness(ctx context.Context, id string, v float32) error
	SetDimToZero(ctx context.Context, id string, dim bool) error
	SwitchMode(ctx context.Context, id string, modeID int32) (displayctrl.PendingModeSwitch, error)
	ConfirmModeSwitch(opID string) error
	RevertModeSwitch(opID string) error
	SetProfile(ctx context.Context, id, raw string) error
	RestoreFactoryProfile(ctx context.Context, id string) error
	SetProfileLocked(ctx context.Context, id string, locked bool) error
	RestoreAll(ctx context.Context) error
}

var _ DisplayControlService = (*displayctrl.Service)(nil)

// MainViewOptions configures optional dependencies and hooks for NewMainView
// and MainWindowOptions.
type MainViewOptions struct {
	AgentPresenter *overlay.AgentPresenter
	InitialPage    Page
	Trial          TrialRunner
	Setup          SetupPrompter
	// MountTrial installs the page handler and returns a phase publisher and release function.
	MountTrial           func(func(domain.RemoteDictationAction)) (func(string), func(), error)
	WarmLocalNetwork     func(context.Context) error
	ProbeLocalNetwork    func(context.Context) (domain.PermissionState, error)
	EnableGlobalShortcut func(context.Context) error
	RetryGlobalShortcut  func(context.Context) error
	// Read only. Only a confirmed tap creation failure returns false, nil.
	ProbeGlobalShortcut func(context.Context) (bool, error)
	Navigator           *Navigator
	PermissionService   PermissionService
	// GuidePermission launches the native drag-to-authorize guide for Accessibility
	// and Input Monitoring. Returning errors.ErrUnsupported falls back to
	// PermissionService.OpenSettings.
	GuidePermission       func(ctx context.Context, p domain.Permission, onGranted func()) (bool, error)
	MicMonitor            MicLevelMonitor
	HistoryAudioPlayer    HistoryAudioPlayer
	PhoneMic              PhoneMicService
	MobileDeploy          mobiledeploy.Service
	DisplayCtrl           DisplayControlService
	PairNotifier          *PairNotifier
	IsWindowVisible       func() bool
	Omni                  OmniService
	Profile               ProfileService
	AgentCLI              AgentCLIService
	CodexAvailable        func() bool                                          // optional probe for local codex binary
	CodexCatalog          func(context.Context) (codexrpc.ModelCatalog, error) // optional probe for local Codex text models & smart selection
	CLIExecutable         string                                               // optional desktop CLI for agent-assisted diagnostics
	DiagnosticReport      func(context.Context, domain.Language) string
	UsageSummary          func(context.Context, time.Time, int) (domain.UsageSummary, error)
	WatchAudioDevices     func(ctx context.Context) <-chan struct{}
	ScanContinuityDevices func(ctx context.Context) (ContinuityScanReport, error)
	OpenSoundSettings     func() error
	OpenBluetoothSettings func() error
	OpenExternalURL       func(string)
	ClipboardWriter       func(string)
	AppVersion            string
	Updater               *updater.Manager
	UpdateFeed            *UpdateFeed
	Now                   func() time.Time
}

type mainToast struct {
	undo    func()
	message string
	isError bool
}

type appState struct {
	agentTab            *mygoui.Signal[int]
	session             *mygoui.Signal[*overlay.AgentPresenterState]
	vocabRevision       *mygoui.Signal[int]
	vocabCardFilter     *mygoui.Signal[domain.VocabCard]
	agentLastChanged    *mygoui.Signal[[]string]
	dismissedResolution string

	ctrl   domain.Controller
	tr     *i18n.Translator
	opts   MainViewOptions
	perms  PermissionService
	uiCtx  *mygoui.Context
	ctx    context.Context
	cancel context.CancelFunc

	toasts      *mygoui.Signal[[]*mainToast]
	toastTimers map[string]func()

	snap           *mygoui.Signal[domain.AppSnapshot]
	levels         *mygoui.Signal[[]float32]
	page           *mygoui.Signal[Page]
	dirtyPage      Page
	soundTarget    string
	scenesTab      *mygoui.Signal[int]
	settingsTab    *mygoui.Signal[int]
	lang           *mygoui.Memo[domain.Language]
	theme          *mygoui.Memo[domain.Theme]
	onboarding     *mygoui.Memo[bool]
	onboardingStep *mygoui.Signal[int]

	shortcutHealthy *mygoui.Signal[bool]
	permStatus      *mygoui.Signal[domain.PermissionStatus]
	permGuideOpen   *mygoui.Signal[bool]
	permGuideStep   *mygoui.Signal[int]
	permCheckGen    atomic.Uint64
	stats           *mygoui.Signal[domain.HistoryStats]
	recentHistory   *mygoui.Signal[[]domain.HistoryEntry]
	historyList     *mygoui.Signal[[]domain.HistoryEntry]
	historyTotal    *mygoui.Signal[int]
	historyQuery    *mygoui.Signal[string]
	playingAudioID  *mygoui.Signal[int64]

	scenes          *mygoui.Signal[[]domain.Scene]
	appStyles       *mygoui.Signal[[]domain.AppStyleRule]
	audioDevs       *mygoui.Signal[[]domain.AudioDevice]
	audioScanFailed *mygoui.Signal[bool]
	audioDevsLoaded *mygoui.Signal[bool]
	audioQuery      atomic.Uint64

	deployState      *mygoui.Signal[*mobiledeploy.Snapshot]
	displaySnap      *mygoui.Signal[displayctrl.Snapshot]
	displayBusy      *mygoui.Signal[bool]
	phoneState       *mygoui.Signal[domain.PhoneMicState]
	phoneDevices     *mygoui.Signal[[]phonemic.Device]
	phoneBusy        *mygoui.Signal[bool]
	pairNotifier     *PairNotifier
	pendingPairItems *mygoui.Signal[[]PendingPairItem]
	pairBanner       *mygoui.Signal[*PendingPairItem]
	pairBannerTimer  func()

	micTesting    *mygoui.Signal[bool]
	micLevel      *mygoui.Signal[float32]
	micPeak       *mygoui.Signal[float32]
	micTestErr    *mygoui.Signal[string]
	micTestDone   <-chan struct{}
	micTestCancel context.CancelFunc

	continuityScanning  *mygoui.Signal[bool]
	continuityHasReport *mygoui.Signal[bool]
	continuityReport    *mygoui.Signal[ContinuityScanReport]
	continuityErr       *mygoui.Signal[string]

	settingsDraft    *mygoui.Signal[domain.Settings]
	settingsDirty    *mygoui.Signal[bool]
	settingsRevision *mygoui.Signal[int]
	saveRevision     uint64
	syncBusy         *mygoui.Signal[bool]
	syncPassphrase   *mygoui.Signal[string]
	sttKeyDraft      *mygoui.Signal[string]
	llmKeyDraft      *mygoui.Signal[string]

	configTab                *mygoui.Signal[int]
	expandProviderID         *mygoui.Signal[string]
	addProviderOpen          *mygoui.Signal[bool]
	addProviderPresetID      *mygoui.Signal[string]
	providersRev             *mygoui.Signal[int]
	depGaps                  *mygoui.Signal[[]domain.LocalDepGap]
	depGapsDismissed         *mygoui.Signal[bool]
	peerConfigs              *mygoui.Signal[[]domain.PeerConfigSummary]
	peerDiscoveryLoaded      *mygoui.Signal[bool]
	peerDismissed            *mygoui.Signal[bool]
	migrationNoticeDismissed *mygoui.Signal[bool]

	updateSnap      *mygoui.Signal[updater.UpdateSnapshot]
	updateDismissed *mygoui.Signal[string]

	lastLibRev uint64
	hasLibRev  bool
}

func newAppState(ctrl domain.Controller, tr *i18n.Translator, opts MainViewOptions, uiCtx *mygoui.Context) *appState {
	initial := domain.AppSnapshot{Settings: domain.DefaultSettings()}
	if ctrl != nil {
		initial = ctrl.Snapshot()
	}
	if initial.Settings.Language == "" {
		initial.Settings.Language = i18n.DetectUILanguage()
	}
	if initial.Settings.Theme == "" {
		initial.Settings.Theme = domain.ThemeSystem
	}

	startPage := opts.InitialPage
	startSoundTarget := ""
	startSettingsTab := 0
	if startPage == "" {
		startPage = PageHome
	} else if startPage == PagePolish {
		startPage = PageSettings
		startSoundTarget = "polish"
	} else if startPage == PagePhonePairing {
		startPage = PageSystem
		startSoundTarget = "phoneMic"
		startSettingsTab = 1
	} else if startPage == PageDisplays {
		startPage = PageSystem
		if opts.DisplayCtrl != nil {
			startSettingsTab = systemTabDisplays
		}
	}

	if opts.Trial == nil {
		opts.Trial, _ = ctrl.(TrialRunner)
	}
	if opts.Setup == nil {
		opts.Setup, _ = ctrl.(SetupPrompter)
	}
	perms := opts.PermissionService
	if perms == nil {
		perms = NewPermissionFlowService(ctrl)
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}

	ctx, cancel := context.WithCancel(context.Background())

	initialUpdate := updater.UpdateSnapshot{}
	if opts.UpdateFeed != nil {
		initialUpdate = opts.UpdateFeed.Snapshot()
	} else if opts.Updater != nil {
		initialUpdate = opts.Updater.Snapshot()
	}

	initialDisplaySnap := displayctrl.Snapshot{}
	if opts.DisplayCtrl != nil {
		initialDisplaySnap = opts.DisplayCtrl.Snapshot()
	}

	_, hasPeerSync := peerSync(ctrl)
	s := &appState{
		ctrl:          ctrl,
		tr:            tr,
		opts:          opts,
		perms:         perms,
		uiCtx:         uiCtx,
		ctx:           ctx,
		cancel:        cancel,
		agentTab:        mygoui.NewSignal(0),
		session:         mygoui.NewSignal(&overlay.AgentPresenterState{Mode: overlay.ModeHidden}),
		vocabRevision:   mygoui.NewSignal(0),
		vocabCardFilter: mygoui.NewSignal(domain.VocabCardNone),
		agentLastChanged: mygoui.NewSignalFunc([]string(nil), slices.Equal[[]string]),
		toasts:        mygoui.NewSignalFunc([]*mainToast(nil), nil),
		toastTimers:   make(map[string]func()),
		snap: mygoui.NewSignalFunc(initial, func(a, b domain.AppSnapshot) bool {
			// Publication numbers and sub-second ticks have no visible effect.
			a.Revision, b.Revision = 0, 0
			a.Capsule.Levels, b.Capsule.Levels = nil, nil
			a.Capsule.Duration = a.Capsule.Duration.Round(time.Second)
			b.Capsule.Duration = b.Capsule.Duration.Round(time.Second)
			return reflect.DeepEqual(a, b)
		}),
		levels:                   mygoui.NewSignalFunc(initial.Capsule.Levels, slices.Equal[[]float32]),
		page:                     mygoui.NewSignal(startPage),
		soundTarget:              startSoundTarget,
		scenesTab:                mygoui.NewSignal(0),
		settingsTab:              mygoui.NewSignal(startSettingsTab),
		configTab:                mygoui.NewSignal(0),
		expandProviderID:         mygoui.NewSignal(""),
		addProviderOpen:          mygoui.NewSignal(false),
		addProviderPresetID:      mygoui.NewSignal(""),
		providersRev:             mygoui.NewSignal(0),
		depGaps:                  mygoui.NewSignalFunc([]domain.LocalDepGap(nil), nil),
		depGapsDismissed:         mygoui.NewSignal(false),
		peerConfigs:              mygoui.NewSignalFunc([]domain.PeerConfigSummary(nil), nil),
		peerDiscoveryLoaded:      mygoui.NewSignal(!hasPeerSync),
		peerDismissed:            mygoui.NewSignal(false),
		migrationNoticeDismissed: mygoui.NewSignal(false),
		onboardingStep:           mygoui.NewSignal(0),
		shortcutHealthy:     mygoui.NewSignal(false),
		permStatus:          mygoui.NewSignal(initial.Permissions),
		permGuideOpen:       mygoui.NewSignal(false),
		permGuideStep:       mygoui.NewSignal(firstPermissionGuideStep(initial.Settings.STT.Provider, initial.Permissions)),
		stats:               mygoui.NewSignal(domain.HistoryStats{}),
		recentHistory:       mygoui.NewSignalFunc([]domain.HistoryEntry(nil), nil),
		historyList:         mygoui.NewSignalFunc([]domain.HistoryEntry(nil), nil),
		historyTotal:        mygoui.NewSignal(0),
		historyQuery:        mygoui.NewSignal(""),
		playingAudioID:      mygoui.NewSignal(int64(0)),
		scenes:              mygoui.NewSignalFunc([]domain.Scene(nil), nil),
		appStyles:           mygoui.NewSignalFunc([]domain.AppStyleRule(nil), nil),
		audioDevs:           mygoui.NewSignalFunc([]domain.AudioDevice(nil), nil),
		audioScanFailed:     mygoui.NewSignal(false),
		audioDevsLoaded:     mygoui.NewSignal(false),
		displaySnap:         mygoui.NewSignalFunc(initialDisplaySnap, func(a, b displayctrl.Snapshot) bool { return false }),
		displayBusy:         mygoui.NewSignal(false),
		phoneState:          mygoui.NewSignalFunc(domain.PhoneMicState{}, func(a, b domain.PhoneMicState) bool { return reflect.DeepEqual(a, b) }),
		phoneDevices:        mygoui.NewSignalFunc([]phonemic.Device(nil), slices.Equal[[]phonemic.Device]),
		phoneBusy:           mygoui.NewSignal(false),
		pendingPairItems:    mygoui.NewSignalFunc([]PendingPairItem(nil), pendingPairItemsEqual),
		pairBanner:          mygoui.NewSignalFunc((*PendingPairItem)(nil), func(a, b *PendingPairItem) bool { return a == b }),
		micTesting:          mygoui.NewSignal(false),
		micLevel:            mygoui.NewSignal(float32(0)),
		micPeak:             mygoui.NewSignal(float32(0)),
		micTestErr:          mygoui.NewSignal(""),
		continuityScanning:  mygoui.NewSignal(false),
		continuityHasReport: mygoui.NewSignal(false),
		continuityReport:    mygoui.NewSignalFunc(ContinuityScanReport{}, func(a, b ContinuityScanReport) bool { return false }),
		continuityErr:       mygoui.NewSignal(""),
		settingsDraft:       mygoui.NewSignalFunc(initial.Settings, func(a, b domain.Settings) bool { return false }),
		settingsDirty:       mygoui.NewSignal(false),
		settingsRevision:    mygoui.NewSignal(0),
		syncBusy:            mygoui.NewSignal(false),
		syncPassphrase:      mygoui.NewSignal(""),
		sttKeyDraft:         mygoui.NewSignal(""),
		llmKeyDraft:         mygoui.NewSignal(""),
		updateSnap:          mygoui.NewSignalFunc(initialUpdate, func(a, b updater.UpdateSnapshot) bool { return false }),
		updateDismissed:     mygoui.NewSignal(""),
		lastLibRev:          initial.LibraryRevision,
		hasLibRev:           true,
	}

	s.lang = mygoui.NewMemo(func() domain.Language {
		l := s.snap.Get().Settings.Language
		if l == "" {
			return i18n.DetectUILanguage()
		}
		return l
	})
	s.theme = mygoui.NewMemo(func() domain.Theme {
		th := s.snap.Get().Settings.Theme
		if th == "" {
			return domain.ThemeSystem
		}
		return th
	})
	s.onboarding = mygoui.NewMemo(func() bool {
		return !s.snap.Get().Settings.OnboardingComplete
	})

	return s
}

func (s *appState) appVersion() string {
	if v := strings.TrimSpace(s.opts.AppVersion); v != "" {
		return strings.TrimLeft(v, "vV")
	}
	if v := strings.TrimSpace(s.updateSnap.Peek().CurrentVersion); v != "" {
		return strings.TrimLeft(v, "vV")
	}
	return ""
}

func (s *appState) mount() {
	s.bindAgent()
	applyWindowTheme(s.uiCtx, s.snap.Peek().Settings.Theme)
	watchChange(s.uiCtx.WindowActive().Get, func(active bool) {
		if active {
			if s.page.Peek() == PageAgent && s.opts.AgentPresenter != nil {
				s.opts.AgentPresenter.SetPageVisible(true)
			}
			s.refreshPermissions()
		}
	})
	watchChange(s.page.Get, func(p Page) {
		s.clearSecretDrafts()
		if p == PagePolish {
			s.configTab.Set(0)
			s.soundTarget = "polish"
			s.page.Set(PageSettings)
			return
		}
		if p == PagePhonePairing {
			s.settingsTab.Set(1)
			s.soundTarget = "phoneMic"
			s.page.Set(PageSystem)
			return
		}
		if p == PageDisplays {
			if s.opts.DisplayCtrl != nil {
				s.settingsTab.Set(systemTabDisplays)
			}
			s.page.Set(PageSystem)
			return
		}
		if p == PageSystem && s.settingsTab.Peek() == 1 {
			s.dismissPairBanner()
		}
	})
	watchChange(s.settingsTab.Get, func(tab int) {
		if tab == 1 && s.page.Peek() == PageSystem {
			s.dismissPairBanner()
		}
	})
	watchChange(s.settingsDirty.Get, func(dirty bool) {
		if dirty {
			s.dirtyPage = s.page.Peek()
		}
	})
	mygoui.Watch(s.theme.Get, func(th, prev domain.Theme) {
		applyWindowTheme(s.uiCtx, th)
	})

	if s.opts.Navigator != nil {
		nav := s.opts.Navigator
		nav.mu.Lock()
		nav.onRefresh = func(key string, failed bool) {
			s.post(func() {
				s.refreshVocabulary()
				if key != "" {
					s.showToast(s.TPeek(key), failed)
				}
			})
		}
		nav.mu.Unlock()
		nav.attach(func(p Page) {
			s.post(func() {
				if p == PageAgent || p == PageAgentSettings {
					tab := 0
					if p == PageAgentSettings {
						tab = 1
					}
					s.page.Set(PageAgent)
					s.agentTab.Set(tab)
					return
				}
				if p == PagePolish {
					s.openConfigCenter(0, "polish")
					return
				}
				if p == PagePhonePairing {
					s.openPhonePairing()
					return
				}
				if p == PageDisplays {
					s.openDisplays()
					return
				}
				s.page.Set(p)
			})
		})
	}

	if s.opts.UpdateFeed != nil {
		upCh := s.opts.UpdateFeed.Subscribe(s.ctx)
		go func() {
			for {
				select {
				case <-s.ctx.Done():
					return
				case next, ok := <-upCh:
					if !ok {
						return
					}
					snap := next
					s.post(func() {
						if snap.Phase != updater.PhaseError && s.updateDismissed.Peek() == "error" {
							s.updateDismissed.Set("")
						}
						s.updateSnap.Set(snap)
					})
				}
			}
		}()
	}

	var unsubPair func()
	mygoui.OnCleanup(func() {
		if unsubPair != nil {
			unsubPair()
		}
		if s.pairBannerTimer != nil {
			s.pairBannerTimer()
			s.pairBannerTimer = nil
		}
		for _, cancel := range s.toastTimers {
			cancel()
		}
		clear(s.toastTimers)
		s.releaseMicTest()
		s.stopHistoryAudio()
		if s.opts.Navigator != nil {
			s.opts.Navigator.detach()
		}
		s.cancel()
	})

	s.watchPhoneMic()
	if svc := s.opts.MobileDeploy; svc != nil {
		events := svc.Watch(s.ctx)
		initial := svc.Snapshot()
		s.deployState = mygoui.NewSignal(&initial)
		go func() {
			for {
				select {
				case <-s.ctx.Done():
					return
				case _, ok := <-events:
					if !ok {
						return
					}
					s.post(s.refreshMobileDeploy)
				}
			}
		}()
	}
	if svc := s.opts.DisplayCtrl; svc != nil {
		events := svc.Watch(s.ctx)
		go func() {
			for {
				select {
				case <-s.ctx.Done():
					return
				case _, ok := <-events:
					if !ok {
						return
					}
					snap := svc.Snapshot()
					s.post(func() {
						s.displaySnap.Set(snap)
					})
				}
			}
		}()
	}
	if s.opts.PairNotifier != nil {
		s.pairNotifier = s.opts.PairNotifier
		unsubPair = s.pairNotifier.Subscribe(
			func(items []PendingPairItem) {
				s.post(func() { s.applyPendingPairItems(items) })
			},
			func(item PendingPairItem) {
				s.post(func() { s.handleFirstSeenPair(item) })
			},
		)
	} else if s.opts.PhoneMic != nil {
		s.pairNotifier = NewPairNotifier(PairNotifierOptions{
			PhoneMic:   s.opts.PhoneMic,
			Translator: s.tr,
			Language: func() domain.Language {
				if s.ctrl != nil {
					if l := s.ctrl.Snapshot().Settings.Language; l != "" {
						return l
					}
				}
				return i18n.DetectUILanguage()
			},
			Sink: noopPairNotificationSink{},
			Now:  s.opts.Now,
		})
		unsubPair = s.pairNotifier.Subscribe(
			func(items []PendingPairItem) {
				s.post(func() { s.applyPendingPairItems(items) })
			},
			func(item PendingPairItem) {
				s.post(func() { s.handleFirstSeenPair(item) })
			},
		)
		s.pairNotifier.Start(s.ctx)
	}

	if s.opts.WatchAudioDevices != nil {
		devCh := s.opts.WatchAudioDevices(s.ctx)
		go func() {
			for {
				select {
				case <-s.ctx.Done():
					return
				case _, ok := <-devCh:
					if !ok {
						return
					}
					s.refreshAudioDevices()
				}
			}
		}()
	}

	if s.ctrl != nil {
		ch := s.ctrl.Subscribe(s.ctx)
		go func() {
			for {
				select {
				case <-s.ctx.Done():
					return
				case snap, ok := <-ch:
					if !ok {
						return
					}
					s.post(func() {
						s.applySnapshot(snap)
					})
				}
			}
		}()
	}

	s.refreshLibrary()
	s.refreshPermissions()
	s.refreshAudioDevices()
	s.pollPermissions()
	s.refreshDepGaps()
	if !s.snap.Peek().Settings.OnboardingComplete {
		s.refreshPeerConfigs()
	}
}

func (s *appState) post(fn func()) {
	if s.ctx.Err() != nil || s.uiCtx == nil {
		return
	}
	s.uiCtx.Post(fn)
}

func (s *appState) applySnapshot(snap domain.AppSnapshot) {
	if snap.Settings.Language == "" {
		snap.Settings.Language = i18n.DetectUILanguage()
	}
	if snap.Settings.Theme == "" {
		snap.Settings.Theme = domain.ThemeSystem
	}
	prevSnap := s.snap.Peek()
	previous := prevSnap.Settings
	if !snap.Sync.Enabled || snap.Sync.CredentialState == domain.CredentialSyncUnlocked {
		s.syncPassphrase.Set("")
	}
	if !reflect.DeepEqual(previous, snap.Settings) {
		draft := s.settingsDraft.Peek()
		merged := snap.Settings
		if s.settingsDirty.Peek() {
			merged = mergeSettingsDraft(previous, draft, merged)
		}
		if s.sttKeyDraft.Peek() != "" && !reflect.DeepEqual(merged.STT, draft.STT) {
			merged.STT = draft.STT
			s.settingsDirty.Set(true)
		}
		if s.llmKeyDraft.Peek() != "" && !reflect.DeepEqual(merged.LLM, draft.LLM) {
			merged.LLM = draft.LLM
			s.settingsDirty.Set(true)
		}
		if !reflect.DeepEqual(merged, draft) {
			// The device selector follows the draft directly. Keep other controls mounted.
			draft.AudioDeviceID = merged.AudioDeviceID
			if reflect.DeepEqual(draft, merged) {
				s.settingsDraft.Set(merged)
			} else {
				s.replaceSettingsDraft(merged)
			}
		}
	}
	s.levels.Set(snap.Capsule.Levels)
	s.snap.Set(snap)
	if snap.Capsule.Phase == domain.CapsuleListening && s.micTesting.Peek() {
		s.stopMicTest()
	}
	if snap.Permissions != (domain.PermissionStatus{}) {
		// Drop an in-flight check so a slower refresh cannot overwrite this snapshot.
		s.permCheckGen.Add(1)
		s.notePermissionStatus(snap.Permissions)
	}
	if capsuleSuggestsPermissionIssue(snap.Capsule) && !capsuleSuggestsPermissionIssue(prevSnap.Capsule) {
		s.refreshPermissions()
	}
	if !s.hasLibRev || snap.LibraryRevision != s.lastLibRev {
		s.lastLibRev = snap.LibraryRevision
		s.hasLibRev = true
		s.refreshLibrary()
	}
}

func mergeSettingsDraft(previous, draft, incoming domain.Settings) domain.Settings {
	base, local, merged := reflect.ValueOf(previous), reflect.ValueOf(draft), reflect.ValueOf(&incoming).Elem()
	for index := range local.NumField() {
		if !reflect.DeepEqual(local.Field(index).Interface(), base.Field(index).Interface()) {
			merged.Field(index).Set(local.Field(index))
		}
	}
	return incoming
}

func (s *appState) clearSecretDrafts() {
	s.sttKeyDraft.Set("")
	s.llmKeyDraft.Set("")
	s.syncPassphrase.Set("")
}

func (s *appState) replaceSettingsDraft(settings domain.Settings) {
	s.settingsDraft.Set(settings)
	s.settingsRevision.Set(s.settingsRevision.Peek() + 1)
}

func (s *appState) T(key string, args ...any) string {
	return t(s.tr, s.lang.Get(), key, args...)
}

func (s *appState) TPeek(key string, args ...any) string {
	return t(s.tr, s.lang.Peek(), key, args...)
}

func (s *appState) writeClipboard(text string) {
	if text == "" {
		return
	}
	if s.opts.ClipboardWriter != nil {
		s.opts.ClipboardWriter(text)
	} else if s.uiCtx != nil {
		s.uiCtx.WriteClipboard(text)
	}
}

func (s *appState) copyText(text string) {
	if text == "" {
		return
	}
	s.writeClipboard(text)
	s.toast(s.TPeek("history.copied"))
}

// launchAgentOrFallback launches the configured local Agent CLI, or gently falls
// back to copying the prompt (and optionally opening ~/.mypeless/) without ever
// showing a red error toast.
func (s *appState) launchAgentOrFallback(lang domain.Language, req agentcli.LaunchRequest, openProfileDir bool) {
	fallback := func() {
		s.writeClipboard(req.Prompt)
		if openProfileDir && s.opts.Profile != nil {
			s.toast(t(s.tr, lang, "settings.agentCli.fallbackCopiedAndOpened"))
		} else {
			s.toast(t(s.tr, lang, "settings.agentCli.fallbackCopied"))
		}
	}
	if s.opts.AgentCLI == nil {
		if openProfileDir && s.opts.Profile != nil {
			s.runAsync(func() { _ = s.opts.Profile.OpenDir() })
		}
		fallback()
		return
	}
	cfg := s.settingsDraft.Peek().AgentCLI
	s.runAsync(func() {
		cfg = s.adaptAgentConfig(cfg)
		res := s.opts.AgentCLI.Launch(s.ctx, cfg, req)
		if !res.Launched && !res.FallbackCopy && res.Reason == "busy" {
			s.post(func() {
				s.toast(t(s.tr, lang, "settings.profile.agentBusy"))
			})
			return
		}
		if res.FallbackCopy || !res.Launched {
			if openProfileDir && s.opts.Profile != nil {
				_ = s.opts.Profile.OpenDir()
			}
			s.post(fallback)
			return
		}
		s.post(func() {
			if strings.TrimSpace(res.Terminal) == "" && (cfg.LaunchMode == "" || cfg.LaunchMode == "app") {
				s.toast(t(s.tr, lang, "settings.agentCli.launchedInAppToast",
					agentCLIProviderShortName(res.AgentProvider),
				))
				return
			}
			s.toast(t(s.tr, lang, "settings.agentCli.launchedToast",
				agentCLIProviderShortName(res.AgentProvider),
				agentCLITerminalLabel(lang, res.Terminal),
			))
		})
	})
}

func (s *appState) adaptAgentConfig(cfg domain.AgentCLIConfig) domain.AgentCLIConfig {
	if s.opts.AgentCLI == nil {
		return cfg
	}
	det := s.opts.AgentCLI.Detect(cfg)
	installed := make([]string, 0, len(det.Available))
	for _, agent := range det.Available {
		if agent.Provider != "" {
			installed = append(installed, agent.Provider)
		}
	}
	return agentcli.ResolveAgent(cfg, s.syncedAgentPreference(), installed)
}

func (s *appState) syncedAgentPreference() string {
	if s.opts.Profile == nil {
		return ""
	}
	stamp, err := s.opts.Profile.MaintenanceStamp()
	if err != nil {
		return ""
	}
	return stamp.PreferredAgent
}

func (s *appState) rememberAgentPreference(provider string) {
	if s.opts.Profile == nil || provider == "" || provider == "auto" || provider == "custom" {
		return
	}
	s.runAsync(func() { _ = s.opts.Profile.RecordAgentPreference(provider) })
}

func (s *appState) noteMaintenance(at time.Time, status string) {
	if s.opts.Profile == nil || status != "succeeded" {
		return
	}
	if at.IsZero() {
		at = time.Now()
	}
	by := profile.DeviceLabel()
	_ = s.opts.Profile.RecordMaintenance(at, by)
}

func (s *appState) toast(msg string) {
	s.showToast(msg, false)
}

func (s *appState) toastError(msg string) {
	s.showToast(msg, true)
}

func (s *appState) showToast(msg string, isError bool) {
	duration := 2600 * time.Millisecond
	if isError {
		duration = 4600 * time.Millisecond
	}
	s.pushToast(msg, isError, duration, nil)
}

func (s *appState) pushToast(msg string, isError bool, duration time.Duration, undo func()) {
	if s.uiCtx == nil || msg == "" || s.ctx.Err() != nil {
		return
	}
	stack := slices.DeleteFunc(slices.Clone(s.toasts.Peek()), func(toast *mainToast) bool {
		return toast.message == msg
	})
	s.cancelToastTimer(msg)
	if len(stack) >= 2 {
		for _, old := range stack[1:] {
			s.cancelToastTimer(old.message)
		}
		stack = stack[:1]
	}
	s.toasts.Set(append([]*mainToast{{message: msg, isError: isError, undo: undo}}, stack...))

	s.toastTimers[msg] = s.uiCtx.After(duration, func() { s.dismissToast(msg) })
}

func (s *appState) cancelToastTimer(msg string) {
	if cancel := s.toastTimers[msg]; cancel != nil {
		cancel()
		delete(s.toastTimers, msg)
	}
}

func (s *appState) dismissToast(msg string) {
	s.cancelToastTimer(msg)
	stack := slices.Clone(s.toasts.Peek())
	s.toasts.Set(slices.DeleteFunc(stack, func(toast *mainToast) bool {
		return toast.message == msg
	}))
}

func (s *appState) runAsync(fn func()) {
	go fn()
}

func (s *appState) refreshLibrary() {
	if s.ctrl == nil {
		return
	}
	query := s.historyQuery.Peek()
	revision := s.lastLibRev
	s.runAsync(func() {
		stats, statsErr := s.ctrl.HistoryStats(s.ctx, domain.HistoryQuery{})
		recent, recentErr := s.ctrl.SearchHistory(s.ctx, domain.HistoryQuery{Limit: 5})
		hist, histErr := s.ctrl.SearchHistory(s.ctx, domain.HistoryQuery{Search: query, Limit: 200})
		scenes, scenesErr := s.ctrl.ListScenes(s.ctx)
		styles, stylesErr := s.ctrl.ListAppStyleRules(s.ctx)

		s.post(func() {
			if revision != s.lastLibRev {
				return
			}
			if statsErr == nil {
				s.stats.Set(stats)
			}
			if recentErr == nil {
				s.recentHistory.Set(recent.Entries)
			}
			if histErr == nil && s.historyQuery.Peek() == query {
				s.historyList.Set(hist.Entries)
				s.historyTotal.Set(hist.Total)
			}
			if scenesErr == nil {
				s.scenes.Set(scenes)
			}
			if stylesErr == nil {
				s.appStyles.Set(styles)
			}
		})
	})
}

func (s *appState) refreshHistorySearch(query string) {
	if s.ctrl == nil {
		return
	}
	revision := s.lastLibRev
	s.runAsync(func() {
		page, err := s.ctrl.SearchHistory(s.ctx, domain.HistoryQuery{Search: query, Limit: 200})
		if err != nil {
			return
		}
		s.post(func() {
			if revision == s.lastLibRev && s.historyQuery.Peek() == query {
				s.historyList.Set(page.Entries)
				s.historyTotal.Set(page.Total)
			}
		})
	})
}

func (s *appState) refreshPermissions() {
	if s.perms == nil {
		return
	}
	gen := s.permCheckGen.Add(1)
	s.runAsync(func() {
		st, err := s.perms.CheckAll(s.ctx)
		if err != nil {
			return
		}
		s.post(func() {
			if gen != s.permCheckGen.Load() {
				return
			}
			s.notePermissionStatus(st)
		})
	})
}

func (s *appState) requestPermission(p domain.Permission) {
	if s.perms == nil {
		return
	}
	s.runAsync(func() {
		_, _ = s.perms.Request(s.ctx, p)
		gen := s.permCheckGen.Add(1)
		st, err := s.perms.CheckAll(s.ctx)
		s.post(func() {
			if err == nil && gen == s.permCheckGen.Load() {
				s.notePermissionStatus(st)
			}
		})
	})
}

func (s *appState) openPermissionSettings(p domain.Permission) {
	if s.opts.GuidePermission != nil && (p == domain.PermissionAccessibility || p == domain.PermissionInputMonitoring) {
		s.runAsync(func() {
			granted, err := s.opts.GuidePermission(s.ctx, p, func() {
				s.refreshPermissions()
			})
			if errors.Is(err, errors.ErrUnsupported) {
				if s.perms != nil {
					_ = s.perms.OpenSettings(s.ctx, p)
				}
				return
			}
			if granted || err == nil {
				s.refreshPermissions()
			}
		})
		return
	}
	if s.perms == nil {
		return
	}
	s.runAsync(func() {
		_ = s.perms.OpenSettings(s.ctx, p)
	})
}

func (s *appState) refreshAudioDevices() { s.queryAudioDevices(nil) }

func (s *appState) queryAudioDevices(after func()) {
	if s.ctrl == nil {
		s.audioDevsLoaded.Set(true)
		return
	}
	revision := s.audioQuery.Add(1)
	s.runAsync(func() {
		devs, err := s.ctrl.ListAudioDevices(s.ctx)
		if err != nil {
			log.Printf("list audio devices: %v", err)
			s.post(func() {
				if revision == s.audioQuery.Load() {
					s.audioScanFailed.Set(true)
					s.audioDevsLoaded.Set(true)
				}
			})
			return
		}
		s.post(func() {
			if revision != s.audioQuery.Load() {
				return
			}
			s.audioScanFailed.Set(false)
			prevPhys := hasPhysicalMic(s.audioDevs.Peek())
			wasLoaded := s.audioDevsLoaded.Peek()
			s.audioDevs.Set(devs)
			s.audioDevsLoaded.Set(true)
			if after != nil {
				after()
			}
			nowPhys := hasPhysicalMic(devs)
			if wasLoaded && !prevPhys && nowPhys {
				lang := s.lang.Peek()
				if dev, ok := firstPhysicalMic(devs); ok {
					if dev.Continuity {
						s.toast(trBi(lang, "iPhone Continuity microphone connected: "+dev.Name, "已检测到 iPhone 连续互通麦克风："+dev.Name))
					} else {
						name := audioDeviceName(s, lang, dev)
						s.toast(t(s.tr, lang, "trial.phone.micFound", name))
					}
				}
			}
			if len(devs) == 0 && s.micTesting.Peek() {
				s.stopMicTest()
			}
		})
	})
}

func (s *appState) scanContinuity(notify bool) {
	if s.opts.ScanContinuityDevices == nil {
		return
	}
	if s.continuityScanning.Peek() {
		return
	}
	s.continuityScanning.Set(true)
	s.continuityErr.Set("")
	s.runAsync(func() {
		var devs []domain.AudioDevice
		var devsErr error
		if s.ctrl != nil {
			devs, devsErr = s.ctrl.ListAudioDevices(s.ctx)
		}
		report, err := s.opts.ScanContinuityDevices(s.ctx)
		if err != nil {
			log.Printf("scan continuity devices: %v", err)
		}
		s.post(func() {
			s.continuityScanning.Set(false)
			if devsErr == nil && s.ctrl != nil {
				s.audioDevs.Set(devs)
				s.audioDevsLoaded.Set(true)
			}
			if err != nil {
				s.continuityErr.Set(formatConnectionError(trBi(s.lang.Peek(), "Scan failed", "扫描失败"), err))
				return
			}
			s.continuityReport.Set(report)
			s.continuityHasReport.Set(true)
			if notify {
				lang := s.lang.Peek()
				readyCount := 0
				for _, d := range report.Devices {
					if d.Status == ContinuityReady {
						readyCount++
					}
				}
				switch {
				case readyCount > 0:
					s.toast(trBi(lang, fmt.Sprintf("Found %d ready iPhone Continuity microphone(s)", readyCount), fmt.Sprintf("已发现 %d 个可用的 iPhone 连续互通麦克风", readyCount)))
				case len(report.Devices) > 0:
					s.toast(trBi(lang, fmt.Sprintf("Found %d Apple device(s) — wake iPhone Continuity to activate mic", len(report.Devices)), fmt.Sprintf("已扫描到 %d 台 Apple 设备，请唤醒连续互通麦克风", len(report.Devices))))
				default:
					s.toast(trBi(lang, "No nearby iPhone Continuity device found yet", "暂未扫描到附近的 iPhone 连续互通设备"))
				}
			}
		})
	})
}

func (s *appState) selectAudioDevice(devID, devName string) {
	next := s.snap.Peek().Settings
	next.AudioDeviceID = devID
	s.updateSettings(next, func() {
		lang := s.lang.Peek()
		s.toast(trBi(lang, "Switched microphone to "+devName, "已切换麦克风为："+devName))
	})
}

func (s *appState) toggleMicTest(deviceID string) {
	if s.micTesting.Peek() {
		s.stopMicTest()
		return
	}
	if s.opts.MicMonitor == nil {
		s.micTestErr.Set(trBi(s.lang.Peek(), "Microphone monitor is unavailable.", "当前环境不支持麦克风实时监测。"))
		return
	}
	if s.snap.Peek().Capsule.Phase == domain.CapsuleListening {
		s.micTestErr.Set(trBi(s.lang.Peek(), "Stop active dictation before testing the microphone.", "请先结束当前录音，再进行麦克风检测。"))
		return
	}

	s.micTestErr.Set("")
	s.micLevel.Set(0)
	s.micPeak.Set(0)

	monCtx, monCancel := context.WithCancel(s.ctx)
	// Serialize monitor starts and let the trial wait for capture release.
	previous := s.micTestDone
	done := make(chan struct{})
	s.micTestDone = done
	s.micTestCancel = monCancel
	s.micTesting.Set(true)
	s.runAsync(func() {
		defer close(done)
		if previous != nil {
			<-previous
		}
		if monCtx.Err() != nil {
			return
		}
		ch, err := s.opts.MicMonitor.Start(monCtx, deviceID)
		if err != nil {
			s.post(func() {
				if monCtx.Err() == nil {
					s.stopMicTest()
					s.micTestErr.Set(s.TPeek("trial.busy"))
				}
			})
			return
		}
		defer s.opts.MicMonitor.Stop()
		var peak float32
		lastPost := time.Time{}
		for {
			var lvl float32
			select {
			case <-monCtx.Done():
				return
			case next, ok := <-ch:
				if !ok {
					s.post(func() {
						if monCtx.Err() == nil {
							s.stopMicTest()
						}
					})
					return
				}
				lvl = next
			}

			if lvl > peak {
				peak = lvl
			}
			now := time.Now()
			if !lastPost.IsZero() && now.Sub(lastPost) < 40*time.Millisecond {
				continue
			}
			lastPost = now
			curLvl, curPeak := lvl, peak
			s.post(func() {
				if monCtx.Err() == nil && s.micTesting.Peek() {
					s.micLevel.Set(curLvl)
					s.micPeak.Set(curPeak)
				}
			})
		}
	})
}

func (s *appState) releaseMicTest() {
	if s.micTestCancel != nil {
		s.micTestCancel()
		s.micTestCancel = nil
	}
}

func (s *appState) stopMicTest() {
	s.releaseMicTest()
	if s.micTesting != nil && s.micTesting.Peek() {
		s.micTesting.Set(false)
	}
	if s.micLevel != nil && s.micLevel.Peek() != 0 {
		s.micLevel.Set(0)
	}
}

func (s *appState) openSoundSettings() {
	if s.opts.OpenSoundSettings == nil {
		return
	}
	s.runAsync(func() {
		if err := s.opts.OpenSoundSettings(); err != nil {
			log.Printf("open sound settings: %v", err)
			s.post(func() {
				s.toastError(trBi(s.lang.Peek(), "Could not open Sound Settings.", "无法打开系统声音设置。"))
			})
		}
	})
}

func (s *appState) openBluetoothSettings() {
	if s.opts.OpenBluetoothSettings == nil {
		return
	}
	s.runAsync(func() {
		if err := s.opts.OpenBluetoothSettings(); err != nil {
			log.Printf("open bluetooth settings: %v", err)
			s.post(func() {
				s.toastError(trBi(s.lang.Peek(), "Could not open Bluetooth Settings.", "无法打开系统蓝牙设置。"))
			})
		}
	})
}

func (s *appState) openScenes(tab int) {
	s.scenesTab.Set(tab)
	s.page.Set(PageScenes)
}

func (s *appState) openVocabPending() {
	s.vocabCardFilter.Set(domain.VocabCardYellow)
	s.scenesTab.Set(0)
	s.page.Set(PageScenes)
}

func (s *appState) vocabEditor() domain.VocabularyEditor {
	if provider, ok := s.ctrl.(interface {
		Vocabulary() domain.VocabularyEditor
	}); ok {
		return provider.Vocabulary()
	}
	return nil
}

func (s *appState) vocabDetailEditor() domain.VocabularyDetailEditor {
	editor := s.vocabEditor()
	if detail, ok := editor.(domain.VocabularyDetailEditor); ok {
		return detail
	}
	return nil
}

func (s *appState) vocabCorrectionsEditor() domain.VocabularyCorrectionsEditor {
	editor := s.vocabEditor()
	if corr, ok := editor.(domain.VocabularyCorrectionsEditor); ok {
		return corr
	}
	return nil
}

func (s *appState) vocabWordsSplit(editor domain.VocabularyEditor) (active, blocked []domain.VocabularyWord) {
	if editor == nil {
		return nil, nil
	}
	if detail, ok := editor.(domain.VocabularyDetailEditor); ok {
		all := detail.ListWords()
		blockedSeen := make(map[string]bool)
		for _, w := range all {
			if w.Card == domain.VocabCardRed {
				key := strings.ToLower(w.Text)
				if !blockedSeen[key] {
					blockedSeen[key] = true
					blocked = append(blocked, w)
				}
			} else {
				active = append(active, w)
			}
		}
		for _, w := range editor.ListBlocked() {
			key := strings.ToLower(w.Text)
			if !blockedSeen[key] {
				blockedSeen[key] = true
				blocked = append(blocked, w)
			}
		}
		return active, blocked
	}
	return editor.Words(), editor.ListBlocked()
}

func (s *appState) vocabCounts() (total, pending int) {
	_ = s.vocabRevision.Get()
	_ = s.snap.Get().LibraryRevision
	editor := s.vocabEditor()
	if editor == nil {
		return 0, 0
	}
	active, _ := s.vocabWordsSplit(editor)
	for _, w := range active {
		if w.Card == domain.VocabCardYellow {
			pending++
		}
	}
	return len(active), pending
}

func (s *appState) vocabCorrectionCount() int {
	_ = s.vocabRevision.Get()
	_ = s.snap.Get().LibraryRevision
	if corr := s.vocabCorrectionsEditor(); corr != nil {
		return len(corr.Corrections())
	}
	return 0
}

func (s *appState) openSystem(tab int) {
	s.settingsTab.Set(tab)
	s.page.Set(PageSystem)
}

func (s *appState) openDisplays() {
	if s.opts.DisplayCtrl != nil {
		s.settingsTab.Set(systemTabDisplays)
	}
	s.page.Set(PageSystem)
}

func (s *appState) openConfigCenter(tab int, target string) {
	s.soundTarget = target
	s.configTab.Set(tab)
	s.page.Set(PageSettings)
}

func (s *appState) openProviderEdit(providerID string) {
	s.expandProviderID.Set(providerID)
	s.configTab.Set(2)
	s.page.Set(PageSettings)
}

func (s *appState) openAddProviderDialog(presetID string) {
	s.addProviderPresetID.Set(presetID)
	s.addProviderOpen.Set(true)
}

func (s *appState) openSound(target string) {
	s.openConfigCenter(0, target)
}

func (s *appState) openMicSettings() { s.openSound("mic") }

func (s *appState) openPhonePairing() {
	s.dismissPairBanner()
	s.soundTarget = "phoneMic"
	s.settingsTab.Set(1)
	s.page.Set(PageSystem)
	// Bump settingsRevision so if the user is already on System -> Devices & Sync,
	// the phone pairing card still re-runs scroll-into-view and highlight.
	s.settingsRevision.Set(s.settingsRevision.Peek() + 1)
}

func (s *appState) markPairResolved(deviceID string) {
	if s.pairNotifier != nil {
		s.pairNotifier.MarkResolved(deviceID)
	}
	if cur := s.pairBanner.Peek(); cur != nil && cur.DeviceID == strings.TrimSpace(deviceID) {
		s.dismissPairBanner()
	}
}

func (s *appState) applyPendingPairItems(items []PendingPairItem) {
	s.pendingPairItems.Set(items)
	if cur := s.pairBanner.Peek(); cur != nil {
		found := false
		for _, it := range items {
			if it.DeviceID == cur.DeviceID {
				found = true
				break
			}
		}
		if !found {
			s.dismissPairBanner()
		}
	}
}

func (s *appState) handleFirstSeenPair(item PendingPairItem) {
	if s.uiCtx == nil || s.ctx.Err() != nil {
		return
	}
	visible := s.uiCtx.WindowActive().Peek()
	if s.opts.IsWindowVisible != nil {
		visible = s.opts.IsWindowVisible()
	}
	onPairingPage := s.page.Peek() == PageSystem && s.settingsTab.Peek() == 1
	if !visible || onPairingPage {
		return
	}
	cp := item
	if s.pairBannerTimer != nil {
		s.pairBannerTimer()
		s.pairBannerTimer = nil
	}
	s.pairBanner.Set(&cp)
	s.pairBannerTimer = s.uiCtx.After(8*time.Second, func() {
		if cur := s.pairBanner.Peek(); cur != nil && cur.DeviceID == cp.DeviceID {
			s.dismissPairBanner()
		}
	})
}

func (s *appState) dismissPairBanner() {
	if s.pairBannerTimer != nil {
		s.pairBannerTimer()
		s.pairBannerTimer = nil
	}
	if s.pairBanner.Peek() != nil {
		s.pairBanner.Set(nil)
	}
}

func (s *appState) listProviders() []domain.ProviderProfile {
	_ = s.providersRev.Get()
	snap := s.snap.Get()
	if len(snap.Settings.Providers) > 0 {
		return domain.CloneProviders(snap.Settings.Providers)
	}
	if s.ctrl != nil {
		if list := s.ctrl.ListProviders(); len(list) > 0 {
			return domain.CloneProviders(list)
		}
	}
	return nil
}

func (s *appState) peekProviders() []domain.ProviderProfile {
	snap := s.snap.Peek()
	if len(snap.Settings.Providers) > 0 {
		return domain.CloneProviders(snap.Settings.Providers)
	}
	if s.ctrl != nil {
		if list := s.ctrl.ListProviders(); len(list) > 0 {
			return domain.CloneProviders(list)
		}
	}
	return nil
}

func (s *appState) providerPlugins() ([]domain.ProviderPluginManifest, error) {
	if s.ctrl != nil {
		list, err := s.ctrl.ProviderPlugins()
		if len(list) > 0 || err != nil {
			return list, err
		}
	}
	return domain.BuiltinProviderPlugins(), nil
}

func (s *appState) refreshDepGaps() {
	ps, ok := peerSync(s.ctrl)
	if !ok {
		return
	}
	s.runAsync(func() {
		gaps := ps.DetectLocalDepGaps(s.ctx)
		s.post(func() {
			s.depGaps.Set(gaps)
			if len(gaps) == 0 {
				s.depGapsDismissed.Set(false)
			}
		})
	})
}

func (s *appState) refreshPeerConfigs() {
	ps, ok := peerSync(s.ctrl)
	if !ok {
		return
	}
	s.runAsync(func() {
		ctx, cancel := context.WithTimeout(s.ctx, 8*time.Second)
		defer cancel()
		peers, err := ps.DiscoverPeerConfigs(ctx)
		s.post(func() {
			if err == nil {
				s.peerConfigs.Set(peers)
			}
			s.peerDiscoveryLoaded.Set(true)
		})
	})
}

func (s *appState) dismissMigrationNotice() {
	s.migrationNoticeDismissed.Set(true)
	next := s.snap.Peek().Settings
	if strings.TrimSpace(next.MigrationNotice) == "" {
		return
	}
	next.MigrationNotice = ""
	s.settingsDraft.Update(func(c domain.Settings) domain.Settings {
		c.MigrationNotice = ""
		return c
	})
	s.updateSettings(next, nil)
}

func (s *appState) setLanguage(lang domain.Language) {
	s.settingsDraft.Update(func(cfg domain.Settings) domain.Settings {
		cfg.Language = lang
		return cfg
	})
	if s.ctrl == nil {
		s.snap.Update(func(sn domain.AppSnapshot) domain.AppSnapshot {
			sn.Settings.Language = lang
			return sn
		})
		return
	}
	s.runAsync(func() {
		if err := s.ctrl.SetLanguage(s.ctx, lang); err != nil {
			log.Printf("set language: %v", err)
			s.post(func() { s.toastError(s.saveFailedMessage(err)) })
		}
	})
}

func (s *appState) setTheme(th domain.Theme) {
	s.settingsDraft.Update(func(cfg domain.Settings) domain.Settings {
		cfg.Theme = th
		return cfg
	})
	if s.ctrl == nil {
		s.snap.Update(func(sn domain.AppSnapshot) domain.AppSnapshot {
			sn.Settings.Theme = th
			return sn
		})
		return
	}
	s.runAsync(func() {
		if err := s.ctrl.SetTheme(s.ctx, th); err != nil {
			log.Printf("set theme: %v", err)
			s.post(func() { s.toastError(s.saveFailedMessage(err)) })
		}
	})
}

func (s *appState) cycleSTTLanguage() {
	if s.ctrl == nil {
		return
	}
	s.runAsync(func() {
		if err := s.ctrl.CycleSTTLanguage(s.ctx); err != nil {
			log.Printf("cycle STT language: %v", err)
			s.post(func() { s.toastError(err.Error()) })
		}
	})
}

func (s *appState) saveFailedMessage(err error) string {
	base := s.TPeek("common.saveFailed")
	if err == nil {
		return base
	}
	detail := strings.TrimSpace(err.Error())
	if detail == "" {
		return base
	}
	if len(detail) > 140 {
		detail = detail[:140] + "…"
	}
	return fmt.Sprintf("%s (%s)", base, detail)
}

func (s *appState) updateSettings(next domain.Settings, onSuccess func()) {
	s.updateSettingsWithError(next, onSuccess, nil)
}

func (s *appState) updateSettingsWithError(next domain.Settings, onSuccess, onError func()) {
	s.saveRevision++
	revision, draft := s.saveRevision, s.settingsDraft.Peek()
	base := s.snap.Peek().Settings
	if s.ctrl == nil {
		s.snap.Update(func(sn domain.AppSnapshot) domain.AppSnapshot {
			sn.Settings = next
			return sn
		})
		s.settingsDraft.Set(next)
		s.settingsDirty.Set(false)
		if onSuccess != nil {
			onSuccess()
		}
		return
	}
	s.runAsync(func() {
		var err error
		if controller, ok := s.ctrl.(interface {
			UpdateSettingsDraft(context.Context, domain.Settings, domain.Settings) error
		}); ok {
			err = controller.UpdateSettingsDraft(s.ctx, base, next)
		} else {
			err = s.ctrl.UpdateSettings(s.ctx, next)
		}
		if err != nil {
			log.Printf("update settings: %v", err)
		}
		s.post(func() {
			if err != nil {
				s.toastError(s.saveFailedMessage(err))
				if onError != nil {
					onError()
				}
				return
			}
			// An immediate device change must not discard unrelated unsaved edits.
			savedDraft := !s.settingsDirty.Peek() || reflect.DeepEqual(next, draft)
			if revision == s.saveRevision && savedDraft && reflect.DeepEqual(draft, s.settingsDraft.Peek()) {
				s.settingsDraft.Set(s.ctrl.Snapshot().Settings)
				s.settingsDirty.Set(false)
			}
			if onSuccess != nil {
				onSuccess()
			}
		})
	})
}

func (s *appState) setPhoneRemoteEnabled(enabled bool, onError func()) {
	next := s.snap.Peek().Settings
	next.DisablePhoneRemote = !enabled
	if !s.settingsDirty.Peek() {
		s.updateSettingsWithError(next, nil, onError)
		return
	}
	// Preserve any unsaved settingsDraft edits and dirty flag while persisting DisablePhoneRemote immediately.
	if s.ctrl == nil {
		s.snap.Update(func(sn domain.AppSnapshot) domain.AppSnapshot {
			sn.Settings.DisablePhoneRemote = !enabled
			return sn
		})
		s.settingsDraft.Update(func(cfg domain.Settings) domain.Settings {
			cfg.DisablePhoneRemote = !enabled
			return cfg
		})
		return
	}
	s.runAsync(func() {
		err := s.ctrl.UpdateSettings(s.ctx, next)
		if err != nil {
			log.Printf("update phone remote setting: %v", err)
		}
		s.post(func() {
			if err != nil {
				s.toastError(s.saveFailedMessage(err))
				if onError != nil {
					onError()
				}
				return
			}
			s.settingsDraft.Update(func(cfg domain.Settings) domain.Settings {
				cfg.DisablePhoneRemote = !enabled
				return cfg
			})
		})
	})
}

func (s *appState) setPhoneTrackpadDrag(threeFinger, doubleTap bool, revert func()) {
	cfg := domain.RemoteTrackpadSettings{
		DragMode: domain.TrackpadDragModeFor(threeFinger, doubleTap),
	}.Normalized()
	next := s.snap.Peek().Settings
	if next.PhoneTrackpad.Normalized() == cfg {
		return
	}
	next.PhoneTrackpad = cfg
	if !s.settingsDirty.Peek() {
		s.updateSettingsWithError(next, nil, revert)
		return
	}
	// Preserve any unsaved settingsDraft edits and dirty flag while persisting PhoneTrackpad immediately.
	if s.ctrl == nil {
		s.snap.Update(func(sn domain.AppSnapshot) domain.AppSnapshot {
			sn.Settings.PhoneTrackpad = cfg
			return sn
		})
		s.settingsDraft.Update(func(draft domain.Settings) domain.Settings {
			draft.PhoneTrackpad = cfg
			return draft
		})
		return
	}
	s.runAsync(func() {
		err := s.ctrl.UpdateSettings(s.ctx, next)
		if err != nil {
			log.Printf("update phone trackpad drag setting: %v", err)
		}
		s.post(func() {
			if err != nil {
				s.toastError(s.saveFailedMessage(err))
				if revert != nil {
					revert()
				}
				return
			}
			s.settingsDraft.Update(func(draft domain.Settings) domain.Settings {
				draft.PhoneTrackpad = cfg
				return draft
			})
		})
	})
}

func (s *appState) setTouchBarEnabled(enabled bool, revert func()) {
	next := s.snap.Peek().Settings
	if next.TouchBar.Disabled == !enabled {
		return
	}
	next.TouchBar.Disabled = !enabled
	if !s.settingsDirty.Peek() {
		s.updateSettingsWithError(next, nil, revert)
		return
	}
	// Preserve any unsaved settingsDraft edits and dirty flag while persisting TouchBar immediately.
	if s.ctrl == nil {
		s.snap.Update(func(sn domain.AppSnapshot) domain.AppSnapshot {
			sn.Settings.TouchBar.Disabled = !enabled
			return sn
		})
		s.settingsDraft.Update(func(draft domain.Settings) domain.Settings {
			draft.TouchBar.Disabled = !enabled
			return draft
		})
		return
	}
	s.runAsync(func() {
		err := s.ctrl.UpdateSettings(s.ctx, next)
		if err != nil {
			log.Printf("update touch bar setting: %v", err)
		}
		s.post(func() {
			if err != nil {
				s.toastError(s.saveFailedMessage(err))
				if revert != nil {
					revert()
				}
				return
			}
			s.settingsDraft.Update(func(draft domain.Settings) domain.Settings {
				draft.TouchBar.Disabled = !enabled
				return draft
			})
		})
	})
}

func (s *appState) setClipboardSyncMode(mode domain.ClipboardSyncMode, revert func()) {
	cfg := domain.ClipboardSyncSettings{Mode: mode}.Normalized()
	next := s.snap.Peek().Settings
	if next.ClipboardSync.Normalized() == cfg {
		return
	}
	next.ClipboardSync = cfg
	if !s.settingsDirty.Peek() {
		s.updateSettingsWithError(next, nil, revert)
		return
	}
	// Preserve any unsaved settingsDraft edits and dirty flag while persisting ClipboardSync immediately.
	if s.ctrl == nil {
		s.snap.Update(func(sn domain.AppSnapshot) domain.AppSnapshot {
			sn.Settings.ClipboardSync = cfg
			return sn
		})
		s.settingsDraft.Update(func(draft domain.Settings) domain.Settings {
			draft.ClipboardSync = cfg
			return draft
		})
		return
	}
	s.runAsync(func() {
		err := s.ctrl.UpdateSettings(s.ctx, next)
		if err != nil {
			log.Printf("update clipboard sync setting: %v", err)
		}
		s.post(func() {
			if err != nil {
				s.toastError(s.saveFailedMessage(err))
				if revert != nil {
					revert()
				}
				return
			}
			s.settingsDraft.Update(func(draft domain.Settings) domain.Settings {
				draft.ClipboardSync = cfg
				return draft
			})
		})
	})
}

func (s *appState) toggleRecording() {
	if s.ctrl == nil {
		return
	}
	phase := s.snap.Peek().Capsule.Phase
	s.runAsync(func() {
		var err error
		if phase == domain.CapsuleListening {
			err = s.ctrl.StopRecording(s.ctx)
		} else {
			err = s.ctrl.StartRecording(s.ctx, domain.HotkeyPTT)
		}
		if err != nil {
			permissionErr := errors.Is(err, domain.ErrPermissionRequired)
			s.post(func() {
				s.toastError(err.Error())
				if permissionErr {
					s.refreshPermissions()
				}
			})
		}
	})
}

func (s *appState) cancelRecording() {
	if s.ctrl == nil {
		return
	}
	s.runAsync(func() {
		_ = s.ctrl.CancelRecording(s.ctx)
	})
}

func (s *appState) toggleHistoryAudio(entryID int64, path string) {
	if s.playingAudioID.Peek() == entryID {
		s.stopHistoryAudio()
		return
	}
	if s.opts.HistoryAudioPlayer == nil || strings.TrimSpace(path) == "" {
		return
	}
	s.playingAudioID.Set(entryID)
	err := s.opts.HistoryAudioPlayer.Play(path, func() {
		s.post(func() {
			if s.playingAudioID.Peek() == entryID {
				s.playingAudioID.Set(0)
			}
		})
	})
	if err != nil {
		if s.playingAudioID.Peek() == entryID {
			s.playingAudioID.Set(0)
		}
		s.toastError(t(s.tr, s.lang.Peek(), "history.failedToPlayAudio"))
	}
}

func (s *appState) stopHistoryAudio() {
	if s.opts.HistoryAudioPlayer != nil {
		s.opts.HistoryAudioPlayer.Stop()
	}
	if s.playingAudioID.Peek() != 0 {
		s.playingAudioID.Set(0)
	}
}

// watchChange subscribes to compute and runs fn only on subsequent changes,
// ignoring Watch's initial mount invocation where prev is the zero value.
func watchChange[T comparable](compute func() T, fn func(v T)) {
	first := true
	mygoui.Watch(compute, func(v, _ T) {
		if first {
			first = false
			return
		}
		fn(v)
	})
}
