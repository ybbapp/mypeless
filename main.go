package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/ybbapp/mypeless/internal/agentcli"
	"github.com/ybbapp/mypeless/internal/audio"
	"github.com/ybbapp/mypeless/internal/cli"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/hotkey"
	"github.com/ybbapp/mypeless/internal/i18n"
	"github.com/ybbapp/mypeless/internal/llm"
	"github.com/ybbapp/mypeless/internal/native"
	"github.com/ybbapp/mypeless/internal/phonemic"
	"github.com/ybbapp/mypeless/internal/pipeline"
	"github.com/ybbapp/mypeless/internal/profile"
	"github.com/ybbapp/mypeless/internal/screen"
	"github.com/ybbapp/mypeless/internal/storage"
	"github.com/ybbapp/mypeless/internal/stt"
	cloudsync "github.com/ybbapp/mypeless/internal/sync"
	"github.com/ybbapp/mypeless/internal/ui"
	"github.com/ybbapp/mypeless/internal/ui/overlay"
	"github.com/ybbapp/mypeless/internal/updater"
)

const (
	appVersion      = "0.3.0"
	hostProtocolVer = 2
)

func main() {
	args := os.Args[1:]
	if len(args) == 1 && isVersionFlag(args) {
		fmt.Printf("Mypeless v%s\n", appVersion)
		return
	}
	if isCLIInvocation(args) {
		i18n.SetPreferredLanguageSource(native.PreferredLanguages)
		opts := cli.Options{Version: appVersion, Language: i18n.DetectUILanguage(), DatabasePath: databasePath}
		os.Exit(cli.Run(context.Background(), opts, args, os.Stdout, os.Stderr))
	}
	closeLog := setupLogging()
	defer closeLog()
	if err := run(mygo.App); err != nil {
		log.Fatal(err)
	}
}

func isCLIInvocation(args []string) bool {
	if len(args) == 0 {
		return false
	}
	// Finder and Launch Services may supply a process serial number or
	// Cocoa defaults when restoring a normal interactive session.
	return !strings.HasPrefix(args[0], "-psn_") && !strings.HasPrefix(args[0], "-NS") && !strings.HasPrefix(args[0], "-Apple")
}

func isVersionFlag(args []string) bool {
	for _, arg := range args {
		switch arg {
		case "-v", "--version", "version":
			return true
		}
	}
	return false
}

func run(app *mygo.Application) error {
	if !app.RequestSingleInstanceLock() {
		return nil
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var startupErr error
	app.WhenReady(func() {
		startupErr = startDesktop(ctx, app)
		if startupErr != nil {
			app.Quit()
		}
	})
	return errors.Join(app.Run(), startupErr)
}

func databasePath() (string, error) {
	if path := os.Getenv("MYPELESS_DB_PATH"); path != "" {
		return path, nil
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("locate application data directory: %w", err)
	}
	return filepath.Join(dir, "Mypeless", "mypeless.db"), nil
}

func startDesktop(parent context.Context, app *mygo.Application) error {
	native.InstallSystemProxy()
	i18n.SetPreferredLanguageSource(native.PreferredLanguages)
	path, err := databasePath()
	if err != nil {
		return err
	}
	server, err := cli.ListenForDesktop(parent, path)
	if errors.Is(err, domain.ErrBusy) {
		return fmt.Errorf("settings still locked by another process: %w", err)
	}
	if err != nil {
		log.Printf("CLI unavailable: %v", err)
	}
	store, err := storage.NewSQLiteStore(path)
	if err != nil {
		server.Close()
		return err
	}

	ctx, cancel := context.WithCancel(parent)
	secrets := native.NewKeychainSecretStore(app)
	_, discard, err := store.FinishSetup(ctx, "", domain.SetupRestoreAll)
	if err == nil {
		err = deleteSetupKeys(ctx, secrets, discard)
	}
	if err != nil {
		cancel()
		store.Close()
		server.Close()
		return fmt.Errorf("recover setup: %w", err)
	}
	phoneMic := phonemic.NewService(phonemic.WithSecretStore(secrets),
		phonemic.WithDeviceStore(filepath.Join(filepath.Dir(path), "phone-devices.json")))
	phoneMic.SetScreenStreamer(screen.NewStreamer())
	bridge := native.NewNativeBridge()
	localAudio := audio.NewRecorder()
	historyAudio := audio.NewArchiveStore(store.AudioDir())
	var vocabulary domain.Vocabulary
	var vocabStore *stt.Vocabulary
	if words, err := stt.OpenVocabulary(filepath.Join(filepath.Dir(path), "vocabulary.json")); err != nil {
		log.Printf("vocabulary unavailable: %v", err)
	} else {
		vocabulary = words
		vocabStore = words
	}
	profileStore := profile.NewStore("")
	settings, settingsErr := store.LoadSettings(ctx)
	if settingsErr == nil {
		if stored, err := store.HasSettings(ctx); err != nil {
			log.Printf("check saved settings: %v", err)
		} else if next := i18n.ApplyInstallLanguage(settings, stored); next.Language != settings.Language {
			settings = next
			if err := store.SaveSettings(ctx, settings); err != nil {
				log.Printf("persist system language: %v", err)
			}
		}
	}
	rules, rulesErr := store.ListAppStyleRules(ctx)
	if settingsErr != nil || rulesErr != nil || vocabStore == nil {
		log.Printf("skip profile migration: settings=%v rules=%v vocabulary available=%t", settingsErr, rulesErr, vocabStore != nil)
		profileStore = nil
	} else if err := profileStore.EnsureInitialized(settings.PolishInstructions, vocabStore, rules); err != nil {
		log.Printf("profile unavailable: %v", err)
	}
	engine := cloudsync.NewEngine(store, cloudsync.NewFS(""), secrets, cloudsync.WithProfile(profileStore))
	agentMgr := agentcli.NewManager()
	agentRunner := agentMgr.Runner()
	ctrl := pipeline.NewController(pipeline.Deps{
		Usage:          store,
		Pricing:        agentRunner.PricingCatalog(),
		Profile:        profileStore,
		Vocabulary:     vocabulary,
		TailDrainDelay: 150 * time.Millisecond,
		Store:          store, Secrets: secrets,
		Audio:   phonemic.NewRouterRecorder(localAudio, phoneMic),
		Hotkeys: hotkey.NewManager(),
		Native:  bridge,
		STT:     stt.NewRegistry(secrets),
		LLM: llm.NewOpenAIClient(secrets, llm.WithOMLXMode(func(ctx context.Context) string {
			current, _ := store.LoadSettings(ctx)
			return current.STT.OMLXMode
		})),
		SaveHistoryAudio: historyAudio.Save,
		OnOpenAtLoginChanged: func(enabled bool) error {
			return setOpenAtLogin(app, enabled)
		},
	}, pipeline.WithSyncEngine(engine))
	phoneMic.SetHostVersion(appVersion, hostProtocolVer)
	phoneMic.SetCompute(ctrl)
	phoneMic.SetRemote(bridge.(domain.RemoteDesktop), phoneDictation(ctrl))
	syncPhoneRemote(ctrl.Snapshot(), phoneMic)
	go refreshHostScreen(ctx, bridge, phoneMic)
	if vocabStore != nil {
		go syncPersonalVocabularyLoop(ctx, ctrl, vocabStore)
	}
	updateFeed := ui.NewUpdateFeed()
	streamBaseURL := os.Getenv("MYPELESS_STREAM_URL")
	if streamBaseURL == "" {
		streamBaseURL = "https://mypeless.ybbapp.com"
	}
	updateMgr := updater.NewManager(updater.Options{
		CurrentVersion:  appVersion,
		CurrentProtocol: hostProtocolVer,
		BaseURL:         streamBaseURL,
		OnChange: func(snap updater.UpdateSnapshot) {
			updateFeed.Publish(snap)
			if snap.Phase == updater.PhaseReadyToRestart && snap.TargetVersion != "" {
				phoneMic.SetUpdateReadyVersion(snap.TargetVersion)
			}
		},
		OnReady: func(snap updater.UpdateSnapshot) {
			log.Printf("updater: version %s downloaded and ready to restart", snap.TargetVersion)
		},
	})
	updateMgr.Start(ctx)
	go streamPhoneCaptions(ctrl.Subscribe(ctx), phoneMic)
	go pollPhoneRemote(ctx, ctrl, phoneMic)
	app.OnWillQuit(func(*mygo.QuitEvent) {
		cancel()
		server.Stop()
		defer server.Close()
		phoneMic.Close()
		stopErr := ctrl.Stop(context.Background())
		if errors.Is(stopErr, context.DeadlineExceeded) {
			log.Printf("sync shutdown timed out; leaving database open until exit")
			return
		}
		if err := errors.Join(stopErr, store.Close()); err != nil {
			log.Printf("shut down Mypeless: %v", err)
		}
	})

	quitting := false
	app.OnBeforeQuit(func(*mygo.QuitEvent) { quitting = true })
	app.OnQuitCanceled(func() { quitting = false })

	tr := &i18n.Translator{}
	capsule, err := overlay.NewCapsuleController(app, ctrl, tr)
	if err != nil {
		return err
	}
	app.OnBeforeQuit(func(*mygo.QuitEvent) { capsule.Close() })
	capsule.Start(ctx)

	navigator := &ui.Navigator{}
	presenter := overlay.NewAgentPresenter()
	agentWindow, err := overlay.NewAgentFloatWindow(app, presenter, ctrl, tr)
	if err != nil {
		return fmt.Errorf("create agent window: %w", err)
	}
	agentWindow.Start(ctx)
	app.OnBeforeQuit(func(*mygo.QuitEvent) { agentWindow.Close() })
	if profileStore != nil {
		agentRunner.Reload = func() error { _, err := profileStore.Reload(); return err }
	}
	runs := agentRunner.Subscribe(ctx)
	go func() {
		for state := range runs {
			presenter.UpdateFromRunState(state)
		}
	}()
	localMonitor := audio.NewLevelMonitor()
	micMonitor := phonemic.NewRouterLevelMonitor(localMonitor, phoneMic)
	historyPlayer := audio.NewPlayer()
	omlxMgr := stt.NewOMLXManager(secrets)
	agentRunner.OnUsage = func(state agentcli.RunState) {
		event := state.UsageEvent()
		if _, err := store.RecordUsage(context.WithoutCancel(ctx), event); err != nil {
			log.Printf("record maintenance usage: %v", err)
		}
	}
	app.OnBeforeQuit(func(*mygo.QuitEvent) {
		agentRunner.Cancel()
		omlxMgr.Close()
		micMonitor.Stop()
		historyPlayer.Stop()
	})
	var profileSvc ui.ProfileService
	if profileStore != nil {
		profileSvc = profileStore
	}
	cliExecutable, _ := os.Executable()
	setup := &desktopSetup{ctrl: ctrl, store: store, secrets: secrets, manager: omlxMgr, executable: cliExecutable}
	desktopCLI := cli.Desktop{Controller: ctrl, Store: store, Version: appVersion, VerifiedOMLX: omlxMgr.VerifiedOMLX}
	if server != nil {
		setup.SetupCoordinator, err = cli.NewSetupCoordinator(path, setup.snapshot)
		if err != nil {
			return err
		}
		desktopCLI.Setup = setup.SetupCoordinator
	}
	opts := ui.MainWindowOptions(ctrl, tr, ui.MainViewOptions{
		Navigator:           navigator,
		AgentPresenter:      presenter,
		Trial:               trialRunner{ctrl},
		ProbeGlobalShortcut: func(ctx context.Context) (bool, error) { return probeShortcut(ctx, ctrl) },
		Setup:               setup,
		PermissionService:   ui.NewPermissionFlowService(ctrl),
		MicMonitor:          micMonitor,
		HistoryAudioPlayer:  historyPlayer,
		PhoneMic:            phoneMic,
		OMLX:                omlxMgr,
		Profile:             profileSvc,
		AgentCLI:            ui.NewAgentCLIAdapter(agentMgr, agentRunner),
		CLIExecutable:       cliExecutable,
		DiagnosticReport:    desktopCLI.DoctorJSON,
		UsageSummary:        store.UsageSummary,
		WatchAudioDevices: func(watchCtx context.Context) <-chan struct{} {
			return watchMicrophones(watchCtx, audio.WatchDevices(watchCtx), phoneMic.WatchDevices(watchCtx))
		},
		ScanContinuityDevices: scanContinuityForUI,
		OpenSoundSettings:     native.OpenSoundSettings,
		OpenBluetoothSettings: native.OpenBluetoothSettings,
		AppVersion:            appVersion,
		Updater:               updateMgr,
		UpdateFeed:            updateFeed,
	})
	opts.Hidden = true
	window := mygo.NewWindow(opts)
	window.OnClose(func(event *mygo.CloseEvent) {
		historyPlayer.Stop()
		if !quitting {
			event.PreventDefault()
			window.Hide()
		}
	})

	showMain := func() {
		if !quitting {
			if window.IsMinimized() {
				window.Restore()
			}
			window.Show()
		}
	}
	openPage := func(page ui.Page) func() {
		return func() {
			navigator.Navigate(page)
			showMain()
		}
	}

	window.OnHide(func() { presenter.SetPageVisible(false) })
	presenter.SetCallbacks(overlay.AgentPresenterCallbacks{
		OnDock:         openPage(ui.PageAgent),
		OnOpenSettings: func() { presenter.Hide(); openPage(ui.PageAgentSettings)() },
		OnStop:         agentRunner.Cancel,
		OnCancelQueued: func() { agentRunner.CancelQueued() },
		OnRetry: func() {
			go func() {
				if err := agentRunner.Retry(ctx); err != nil {
					navigator.RefreshVocabulary("agent.retryFailed", true)
				}
			}()
		},
		OnRevert: func() {
			go func() {
				if err := agentRunner.RevertLastRun(); err != nil {
					navigator.RefreshVocabulary("agent.undoFailed", true)
					return
				}
				navigator.RefreshVocabulary("agent.undone", false)
			}()
		},
	})
	if _, err := ui.SetupTray(app, ctrl, tr, ui.TrayActions{
		Agent:            presenter,
		Updater:          updateMgr,
		UpdateFeed:       updateFeed,
		OnOpenMainWindow: showMain,
		OnHideMainWindow: window.Hide,
		OnOpenHistory:    openPage(ui.PageHistory),
		OnOpenSettings:   openPage(ui.PageSettings),
		OnQuit:           app.Quit,
	}); err != nil {
		return fmt.Errorf("set up menu bar: %w", err)
	}

	startHotkeys := func() {
		if quitting {
			return
		}
		err := ctrl.Start(ctx)
		if err != nil && !errors.Is(err, domain.ErrBusy) && !errors.Is(err, domain.ErrPermissionRequired) {
			log.Printf("start global hotkeys: %v", err)
		}
	}
	app.OnDidBecomeActive(func() {
		if quitting {
			return
		}
		startHotkeys()
		_, _ = ctrl.CheckPermissions(ctx)
	})
	app.OnActivate(func(bool) { showMain() })
	app.OnSecondInstance(func([]string, string) { showMain() })

	startHotkeys()
	if server != nil {
		server.Serve(ctx, desktopCLI)
	}
	agentcli.NewScheduler(agentcli.ScheduleDeps{
		TodayCloudCostUSD: store.TodayCloudCostUSD,
		Runner:            agentRunner,
		LoadSettings:      func(context.Context) (domain.Settings, error) { return ctrl.Snapshot().Settings, nil },
		CountNewHistory: func(c context.Context, sinceUnix int64) (int, error) {
			query := domain.HistoryQuery{Limit: 1}
			if sinceUnix > 0 {
				query.From = time.Unix(sinceUnix+1, 0).UTC()
			}
			page, err := store.SearchHistory(c, query)
			if err != nil {
				return 0, err
			}
			return page.Total, nil
		},
		CapsulePhase: func() domain.CapsulePhase { return ctrl.Snapshot().Capsule.Phase },
		PendingYellowCount: func() int {
			if profileStore == nil {
				return 0
			}
			return profileStore.Summary().PendingYellowCount
		},
		IsPresenting: native.IsFullScreenOrPresenting,
		AutoPopFloat: presenter.ShowForSchedule,
		BuildRequest: func(cfg domain.Settings) agentcli.LaunchRequest {
			lang := cfg.Language
			if lang == "" {
				lang = domain.LanguageEnglish
			}
			workDir := ""
			prompt := profile.AgentMaintenancePrompt(lang)
			if profileStore != nil {
				workDir = profileStore.Dir()
				prompt = profileStore.AgentMaintenancePrompt(lang)
			}
			return agentcli.LaunchRequest{
				Title:   tr.T(lang, "settings.profile.agentTitle"),
				WorkDir: workDir,
				Prompt:  prompt,
				Source:  agentcli.SourceMaintenance,
			}
		},
		OnCompleted: func(c context.Context, state agentcli.RunState) {
			navigator.RefreshVocabulary("", false)
			finished := state.FinishedAt
			if finished.IsZero() {
				finished = time.Now()
			}
			if state.Status == "succeeded" && profileStore != nil {
				if err := profileStore.RecordMaintenance(finished, profile.DeviceLabel()); err != nil {
					log.Printf("record maintenance stamp: %v", err)
				}
			}
			if cur, err := store.LoadSettings(c); err == nil {
				cur.ProfileMaintenance.LastRunAt = finished.Unix()
				cur.ProfileMaintenance.LastRunSummary = state.Summary
				if err := ctrl.UpdateSettings(c, cur); err != nil {
					log.Printf("persist profile maintenance state: %v", err)
				}
			}
			if ctrl.Snapshot().Settings.Sync.Enabled {
				if err := ctrl.TriggerSyncNow(c); err != nil {
					log.Printf("sync profile after scheduled maintenance: %v", err)
				}
			}
		},
		PeerMaintained: func(interval string, now time.Time) bool {
			if profileStore == nil {
				return false
			}
			stamp, err := profileStore.MaintenanceStamp()
			return err == nil && stamp.Covers(interval, now)
		},
		SyncedAgent: func() string {
			if profileStore == nil {
				return ""
			}
			stamp, err := profileStore.MaintenanceStamp()
			if err != nil {
				return ""
			}
			return stamp.PreferredAgent
		},
	}).Start(ctx)
	go func() {
		if err := phoneMic.Connect(""); err != nil {
			log.Printf("auto-start phone microphone room: %v", err)
		}
	}()
	if shouldShowMainWindowOnLaunch(ctrl.Snapshot().Settings) {
		showMain()
	}
	if speech := ctrl.Snapshot().Settings.STT; speech.Provider == domain.STTOMLX && speech.EffectiveOMLXMode() == domain.OMLXModeManaged {
		go func() {
			if !omlxMgr.ManagedConfig().AutoStart {
				return
			}
			status := omlxMgr.Detect(ctx, "", speech.CredentialKey)
			if status.CLIPath != "" && !status.ManagedRunning {
				if _, err := omlxMgr.StartManagedServer(ctx); err != nil {
					log.Printf("auto-start managed oMLX: %v", err)
				}
			}
		}()
	}
	return nil
}

func shouldShowMainWindowOnLaunch(settings domain.Settings) bool {
	return !settings.OnboardingComplete || !settings.StartMinimized
}

func refreshHostScreen(ctx context.Context, bridge domain.NativeBridge, phoneMic *phonemic.Service) {
	geom, ok := bridge.(domain.ScreenGeometryDesktop)
	if !ok {
		return
	}
	update := func() {
		rects, err := geom.DisplayRects(ctx)
		if err != nil || len(rects) == 0 {
			return
		}
		var targetW, targetH float64
		if len(rects) > 1 {
			if cx, cy, curErr := geom.CursorPos(ctx); curErr == nil {
				for _, r := range rects {
					if cx >= r.X && cx < r.X+r.Width && cy >= r.Y && cy < r.Y+r.Height {
						targetW, targetH = r.Width, r.Height
						break
					}
				}
			}
		}
		if targetW == 0 || targetH == 0 {
			for _, r := range rects {
				if r.Primary {
					targetW, targetH = r.Width, r.Height
					break
				}
				if r.Width > targetW {
					targetW = r.Width
				}
				if r.Height > targetH {
					targetH = r.Height
				}
			}
		}
		if targetW > 0 && targetH > 0 {
			phoneMic.SetHostScreen(int(targetW), int(targetH))
		}
	}
	update()
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			update()
		}
	}
}

func syncPersonalVocabularyLoop(ctx context.Context, ctrl domain.Controller, vocab *stt.Vocabulary) {
	syncOnce := func() {
		if !ctrl.Snapshot().Settings.Sync.Enabled {
			return
		}
		dir, err := native.ICloudDrivePath()
		if err != nil || dir == "" {
			return
		}
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return
		}
		if err := vocab.SyncFile(filepath.Join(dir, "personal-vocab.json")); err != nil {
			log.Printf("sync personal vocabulary: %v", err)
		}
	}
	syncOnce()
	ticker := time.NewTicker(2 * time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			syncOnce()
		}
	}
}

func phoneDictation(ctrl domain.Controller) func(context.Context, domain.RemoteDictationAction) error {
	return func(ctx context.Context, action domain.RemoteDictationAction) error {
		switch action {
		case domain.RemoteStart:
			return ctrl.StartRecording(ctx, domain.HotkeyPTT)
		case domain.RemoteStop:
			return ctrl.StopRecording(ctx)
		case domain.RemoteCancel:
			return ctrl.CancelRecording(ctx)
		case domain.RemoteSkipPolish:
			return ctrl.SkipPolish(ctx)
		case domain.RemoteQuickCommit:
			// Older Web/App clients still send quick-commit. Treat it as a normal stop
			// so they keep working after the immediate-commit shortcut is removed.
			return ctrl.StopRecording(ctx)
		default:
			return domain.ErrInvalidConfig
		}
	}
}

func pollPhoneRemote(ctx context.Context, ctrl domain.Controller, phoneMic *phonemic.Service) {
	ticker := time.NewTicker(1000 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if phoneMic.Snapshot().Control {
				_, _ = ctrl.CheckPermissions(ctx)
				phoneMic.RefreshRemoteApps()
			}
		}
	}
}

func syncPhoneRemote(snapshot domain.AppSnapshot, phoneMic *phonemic.Service) {
	phoneMic.SetRemoteState(!snapshot.Settings.DisablePhoneRemote, snapshot.Permissions.Accessibility == domain.PermissionGranted)
	phoneMic.SetScreenPermission(snapshot.Permissions.ScreenRecording == domain.PermissionGranted)
}

func streamPhoneCaptions(snapshots <-chan domain.AppSnapshot, phoneMic *phonemic.Service) {
	var previous phonemic.CaptionUpdate
	var delivered bool
	for snapshot := range snapshots {
		syncPhoneRemote(snapshot, phoneMic)
		state := snapshot.Capsule
		update := phonemic.CaptionUpdate{
			Phase:         string(state.Phase),
			Mode:          string(state.Mode),
			PartialText:   state.PartialText,
			PolishedText:  state.PolishedText,
			AIModel:       state.AIModel,
			AIProvider:    state.AIProvider,
			STTModel:      state.STTModel,
			AutoPolish:    snapshot.Settings.AutoPolish,
			CanSkipPolish: state.CanSkipPolish,
		}
		if !delivered || update != previous {
			delivered = phoneMic.SendCaption(update) == nil
			if delivered {
				previous = update
			}
		}
	}
}

func scanContinuityForUI(ctx context.Context) (ui.ContinuityScanReport, error) {
	raw, err := audio.ScanContinuityDevices(ctx)
	if err != nil {
		return ui.ContinuityScanReport{}, err
	}
	out := ui.ContinuityScanReport{
		ScannedAt:        raw.ScannedAt,
		BluetoothOn:      raw.BluetoothOn,
		WiFiOn:           raw.WiFiOn,
		PhysicalMicCount: raw.PhysicalMicCount,
		VirtualMicCount:  raw.VirtualMicCount,
		Devices:          make([]ui.ContinuityDevice, len(raw.Devices)),
	}
	for i, d := range raw.Devices {
		out.Devices[i] = ui.ContinuityDevice{
			ID:        d.ID,
			Name:      d.Name,
			Model:     d.Model,
			Status:    ui.ContinuityDeviceStatus(d.Status),
			Transport: d.Transport,
			Connected: d.Connected,
			Suspended: d.Suspended,
		}
	}
	return out, nil
}

// watchMicrophones coalesces notifications from local and LAN phone microphones.
func watchMicrophones(ctx context.Context, local, phone <-chan struct{}) <-chan struct{} {
	out := make(chan struct{}, 1)
	go func() {
		defer close(out)
		for local != nil || phone != nil {
			select {
			case <-ctx.Done():
				return
			case _, ok := <-local:
				if !ok {
					local = nil
					continue
				}
			case _, ok := <-phone:
				if !ok {
					phone = nil
					continue
				}
			}
			select {
			case out <- struct{}{}:
			default:
			}
		}
	}()
	return out
}
