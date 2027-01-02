package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"log"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"
	"unicode"

	"github.com/egoist/mygo"
	"github.com/ybbapp/mypeless/internal/agentcli"
	"github.com/ybbapp/mypeless/internal/audio"
	"github.com/ybbapp/mypeless/internal/buffer"
	"github.com/ybbapp/mypeless/internal/buildinfo"
	"github.com/ybbapp/mypeless/internal/canvas"
	"github.com/ybbapp/mypeless/internal/cli"
	"github.com/ybbapp/mypeless/internal/codexrpc"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/hotkey"
	"github.com/ybbapp/mypeless/internal/i18n"
	"github.com/ybbapp/mypeless/internal/imepack"
	"github.com/ybbapp/mypeless/internal/imepack/importer"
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
	"github.com/ybbapp/mypeless/internal/unattended"
	"github.com/ybbapp/mypeless/internal/updater"
)

const (
	defaultAppVersion = "0.3.230"
	hostProtocolVer   = 2
)

var appVersion = buildinfo.ResolveVersion(defaultAppVersion)

func main() {
	args := os.Args[1:]
	if len(args) == 1 && isVersionFlag(args) {
		fmt.Printf("%s v%s\n", buildinfo.AppName, appVersion)
		return
	}
	if len(args) == 1 && args[0] == unattended.FlagDaemon {
		closeLog := setupLogging()
		defer closeLog()
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		installSIGHUPGuard(ctx)
		if err := unattended.RunDaemon(ctx, unattended.DefaultConfig()); err != nil {
			log.Fatal(err)
		}
		return
	}
	if len(args) == 1 && args[0] == unattended.FlagAgent {
		closeLog := setupLogging()
		defer closeLog()
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		installSIGHUPGuard(ctx)
		if err := unattended.RunAgent(ctx, unattended.DefaultConfig(), newHeadlessUnattendedService); err != nil {
			log.Fatal(err)
		}
		return
	}
	if isCLIInvocation(args) {
		i18n.SetPreferredLanguageSource(native.PreferredLanguages)
		opts := cli.Options{Version: appVersion, Language: i18n.DetectUILanguage(), DatabasePath: buildinfo.DefaultDBPath}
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
	installSIGHUPGuard(ctx)

	var startupErr error
	app.OnNotificationClick(dispatchPairNotificationClick)
	app.WhenReady(func() {
		startupErr = startDesktop(ctx, app)
		if startupErr != nil {
			app.Quit()
		}
	})
	return errors.Join(app.Run(), startupErr)
}

func startDesktop(parent context.Context, app *mygo.Application) error {
	native.InstallSystemProxy()
	i18n.SetPreferredLanguageSource(native.PreferredLanguages)
	path, err := buildinfo.DefaultDBPath()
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
	phoneDeviceStorePath := filepath.Join(filepath.Dir(path), "phone-devices.json")
	phoneMic := phonemic.NewService(phonemic.WithSecretStore(secrets),
		phonemic.WithBaseURL(buildinfo.DefaultStreamURL()),
		phonemic.WithDeviceStore(phoneDeviceStorePath))
	imeBaseStore := phonemic.NewIMEBasePackStore(phonemic.WithIMEBaseContext(ctx))
	phoneMic.SetIMEBasePackStore(imeBaseStore)
	imeBaseStore.Start(ctx)
	phoneMic.SetScreenStreamer(screen.NewStreamer())
	go startUnattendedGUILease(ctx, phoneDeviceStorePath)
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
		phoneMic.EnableIME(filepath.Dir(path), words.ExportSnapshot)
		words.SetOnChange(phoneMic.NotifyIMEUpdated)
	}
	var userDicts domain.UserDictionaryManager
	if readingTable := loadBundledReadingTable(); true {
		if ud, err := importer.NewUserDomainStore(filepath.Join(filepath.Dir(path), "ime", "domains"), readingTable); err != nil {
			log.Printf("user domain dictionaries unavailable: %v", err)
		} else {
			ud.SetOnChange(phoneMic.NotifyIMEUpdated)
			phoneMic.SetIMEUserDomainsStore(ud)
			userDicts = phonemic.NewIMEUserDomainsStore(ud)
		}
	}
	profileStore := profile.NewStore("")
	settings, settingsErr := store.LoadSettings(ctx)
	if settingsErr == nil {
		if stored, err := store.HasSettings(ctx); err != nil {
			log.Printf("check saved settings: %v", err)
		} else if !stored {
			settings = i18n.ApplyInstallLanguage(settings, false)
			settings.STT = domain.DesktopSTT()
			if err := store.SaveSettings(ctx, settings); err != nil {
				log.Printf("persist desktop defaults: %v", err)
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
	omniInst := stt.NewOmniInstaller()
	probe := localEnvProbe{ctx, secrets, omniInst}
	engine := desktopSync{cloudsync.NewEngine(store, cloudsync.NewFS(""), secrets, cloudsync.WithProfile(profileStore), cloudsync.WithLocalEnvProbe(probe)), probe}
	agentMgr := agentcli.NewManager()
	agentRunner := agentMgr.Runner()
	omniMgr := stt.NewOmniManager(stt.WithOmniManagerInstaller(omniInst))
	closeOmniOnEarlyReturn := true
	defer func() {
		if closeOmniOnEarlyReturn {
			omniMgr.Close()
		}
	}()
	openaiClient := llm.NewOpenAIClient(secrets)
	codexPool := codexrpc.NewCodexPool(codexrpc.CodexConfig{FindBinary: agentcli.FindBinary})
	codexClient := llm.NewCodexClient(codexPool)
	llmClient := llm.NewRouterClient(openaiClient, codexClient)
	var recordingVisualSelect atomic.Pointer[overlay.VisualSelectOverlay]
	ctrl := pipeline.NewController(pipeline.Deps{
		Usage:          store,
		Pricing:        agentRunner.PricingCatalog(),
		Profile:        profileStore,
		Vocabulary:     vocabulary,
		TailDrainDelay: 150 * time.Millisecond,
		Store:          store, Secrets: secrets,
		Audio:          phonemic.NewRouterRecorder(localAudio, phoneMic),
		Hotkeys:        hotkey.NewManager(),
		Native:         bridge,
		STT:            stt.NewRegistry(secrets, stt.WithOmniManager(omniMgr), stt.WithOmniInstaller(omniInst)),
		LLM:            llmClient,
		CodexAvailable: codexPool.Available,
		CanvasDriverProvider: func(llmCfg domain.LLMConfig) canvas.DriverFactory {
			if llmCfg.IsCodex() {
				return canvas.NewDriverFactory(canvas.FactoryConfig{
					Driver:     domain.CanvasDriverCodex,
					CodexPool:  codexPool,
					LLMConfig:  llmCfg,
					FindBinary: agentcli.FindBinary,
				})
			}
			return canvas.NewDriverFactory(canvas.FactoryConfig{
				Driver:    domain.CanvasDriverAPI,
				LLMClient: openaiClient,
				LLMConfig: llmCfg,
			})
		},
		BufferMergerProvider: func(llmCfg domain.LLMConfig) buffer.Merger {
			if llmCfg.IsCodex() {
				var opts []buffer.CodexOption
				if model := strings.TrimSpace(llmCfg.Model); model != "" && !strings.EqualFold(model, string(domain.LLMCodex)) {
					opts = append(opts, buffer.WithCodexModel(model))
				}
				if effort := strings.TrimSpace(llmCfg.ReasoningEffort); effort != "" && !strings.EqualFold(effort, "auto") {
					opts = append(opts, buffer.WithCodexEffort(effort))
				}
				return buffer.NewCodexMerger(codexPool, opts...)
			}
			return buffer.NewAPIMerger(openaiClient, openaiClient, llmCfg)
		},
		SaveHistoryAudio: historyAudio.Save,
		LoadHistoryAudio: historyAudio.Load,
		ScreenOCR: func(ocrCtx context.Context, focusedRole string) (string, error) {
			return screen.RecognizeScreenContext(ocrCtx, focusedRole, 500)
		},
		OnRecordingActive: func(active bool) {
			hotkey.SetMouseShakeActive(active)
			if sel := recordingVisualSelect.Load(); !active && sel != nil {
				sel.Close()
			}
		},
		OnOpenAtLoginChanged: func(enabled bool) error {
			return setOpenAtLogin(app, enabled)
		},
	}, pipeline.WithSyncEngine(engine))
	omniMgr.SetManagedNeeded(func() bool {
		return ctrl.Snapshot().Settings.STT.Provider == domain.STTSGLangOmni
	})
	go watchManagedOmniIntent(ctx, ctrl.Subscribe(ctx), omniMgr)
	phoneMic.SetHostVersion(appVersion, hostProtocolVer)
	var _ domain.IMEPredictBackend = ctrl
	phoneMic.SetCompute(ctrl)
	trials := &trialRouter{reserve: ctrl.ReserveTrialPage, ordinary: phoneDictation(ctrl), send: phoneMic.SendCaption}
	phoneMic.SetRemote(bridge.(domain.RemoteDesktop), trials.dispatch)
	phoneMic.SetTouchBarActionHandler(phoneTouchBarAction(ctrl, bridge, llmClient, trials.dispatch))
	phoneMic.SetClipboardSyncModeChangeHandler(func(mode domain.ClipboardSyncMode) error {
		mode = mode.Normalized()
		settings := ctrl.Snapshot().Settings
		if settings.ClipboardSync.Normalized().Mode == mode {
			return nil
		}
		settings.ClipboardSync = domain.ClipboardSyncSettings{Mode: mode}
		if err := ctrl.UpdateSettings(ctx, settings); err != nil {
			log.Printf("persist clipboard sync mode %s: %v", mode, err)
			return err
		}
		return nil
	})
	syncPhoneRemote(ctrl.Snapshot(), phoneMic)
	go refreshHostScreen(ctx, bridge, phoneMic)
	if vocabStore != nil {
		go syncPersonalVocabularyLoop(ctx, ctrl, vocabStore)
	}
	updateFeed := ui.NewUpdateFeed()
	updateMgr := updater.NewManager(updater.Options{
		CurrentVersion:  appVersion,
		CurrentProtocol: hostProtocolVer,
		BaseURL:         buildinfo.DefaultStreamURL(),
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
	mobileDeploy, deployErr := newMobileDeploy(secrets)
	if deployErr != nil {
		log.Printf("mobile updates unavailable: %v", deployErr)
	} else if mobileDeploy != nil {
		mobileDeploy.Start(ctx)
	}
	displayCtrl := newDisplayControl()
	if displayCtrl != nil {
		if err := displayCtrl.Start(ctx); err != nil {
			log.Printf("display control unavailable: %v", err)
			displayCtrl = nil
		}
	}
	closeDisplayOnEarlyReturn := displayCtrl != nil
	defer func() {
		if closeDisplayOnEarlyReturn && displayCtrl != nil {
			if err := displayCtrl.Close(); err != nil {
				log.Printf("restore display control on early exit: %v", err)
			}
		}
	}()
	go streamPhoneCaptions(ctrl.Subscribe(ctx), phoneMic, trials)
	go pollPhoneRemote(ctx, ctrl, phoneMic)
	app.OnWillQuit(func(*mygo.QuitEvent) {
		if displayCtrl != nil {
			if err := displayCtrl.Close(); err != nil {
				log.Printf("restore display control on quit: %v", err)
			}
		}
		cancel()
		server.Stop()
		defer server.Close()
		if mobileDeploy != nil {
			mobileDeploy.Close()
		}
		phoneMic.Close()
		stopErr := ctrl.Stop(context.Background())
		_ = codexPool.Close()
		omniMgr.Close()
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

	recoveryWindow, err := overlay.NewRecoveryWindow(app, ctrl, tr)
	if err != nil {
		return err
	}
	app.OnBeforeQuit(func(*mygo.QuitEvent) { recoveryWindow.Close() })
	recoveryWindow.Start(ctx)

	visualSelect := overlay.NewVisualSelectOverlay()
	recordingVisualSelect.Store(visualSelect)
	ctrl.SetVisualSelectExit(func() { visualSelect.HandleCancel() })
	hotkey.SetVisualSelectEscInterceptor(visualSelect.HandleCancel)
	hotkey.SetMouseShakeHandler(func() {
		selection := ctrl.VisualSelection()
		if selection == nil {
			return
		}
		captured, nextSeq := selection.Progress()
		if nextSeq == 0 {
			return
		}
		if captured >= domain.MaxVisualCaptures {
			selection.Notify(domain.Message{Key: "screen.select.limitReached"})
				return
			}
		visualSelect.BeginSelect(overlay.VisualSelectSession{
			Captured: captured, NextSeq: nextSeq, Anchor: selection.Anchor,
			SetBanner: selection.SetBanner, RaiseCapsule: capsule.RaiseForVisualSelect,
			Capture: func(captureCtx context.Context, rect screen.Rect, anchor domain.VisualAnchor) (int, int) {
				data, w, h, err := screen.CaptureRect(rect)
				if captureCtx.Err() != nil {
					return 0, 0
			}
			if err != nil {
				log.Printf("visual capture failed: %v", err)
					selection.Notify(domain.Message{Key: "screen.select.captureFailed"})
					return 0, 0
			}
				if !selection.Attach(captureCtx, data, w, h, anchor) {
					if captureCtx.Err() == nil {
						selection.Notify(domain.Message{Key: "screen.select.limitReached"})
			}
					return 0, 0
					}
				count, next := selection.Progress()
				if count >= domain.MaxVisualCaptures {
					selection.Notify(domain.Message{Key: "screen.select.attached", Args: []any{count}})
					}
				return count, next
			},
		})
	})
	hotkey.SetQuickCaptureHandler(func() {
		if !ctrl.HasActiveRecording() {
			return
		}
		if ctrl.VisualCaptureFull() {
			ctrl.NotifyVisualNotice(domain.Message{Key: "screen.select.limitReached"})
			return
		}
		anchor := ctrl.SnapshotVisualAnchor()
		data, w, h, err := screen.CaptureAroundCursor(screen.Rect{Width: 800, Height: 500})
		if err != nil {
			log.Printf("quick visual capture failed: %v", err)
			ctrl.NotifyVisualNotice(domain.Message{Key: "screen.select.captureFailed"})
			return
		}
		if !ctrl.AddVisualCaptureWithAnchor(data, "image/jpeg", w, h, anchor) {
			ctrl.NotifyVisualNotice(domain.Message{Key: "screen.select.limitReached"})
			return
		}
		visualSelect.Show()
	})
	phoneMic.SetScreenSelectHandler(func(x, y, w, h float64) {
		if !ctrl.HasActiveRecording() {
			return
		}
		if ctrl.VisualCaptureFull() {
			ctrl.NotifyVisualNotice(domain.Message{Key: "screen.select.limitReached"})
			return
		}
		cur, _ := screen.CursorLocation()
		bounds := screen.DisplayBoundsAt(cur)
		if bounds.Width <= 0 || bounds.Height <= 0 {
			return
		}
		rect := screen.ClampRect(screen.Rect{
			X:      bounds.X + x*bounds.Width,
			Y:      bounds.Y + y*bounds.Height,
			Width:  w * bounds.Width,
			Height: h * bounds.Height,
		}, bounds)
		anchor := ctrl.SnapshotVisualAnchor()
		data, iw, ih, err := screen.CaptureRect(rect)
		if err != nil {
			log.Printf("remote visual capture failed: %v", err)
			ctrl.NotifyVisualNotice(domain.Message{Key: "screen.select.captureFailed"})
			return
		}
		if !ctrl.AddVisualCaptureWithAnchor(data, "image/jpeg", iw, ih, anchor) {
			ctrl.NotifyVisualNotice(domain.Message{Key: "screen.select.limitReached"})
		}
	})
	phoneMic.SetIncomingImageHandler(func(_ context.Context, path, mime string) (bool, error) {
		return attachIncomingPhoneImage(ctrl, path, mime)
	})
	app.OnBeforeQuit(func(*mygo.QuitEvent) {
		hotkey.SetVisualSelectEscInterceptor(nil)
		hotkey.SetMouseShakeActive(false)
		visualSelect.Close()
	})

	bufferWindow, err := overlay.NewBufferWindow(app, ctrl, tr)
	if err != nil {
		return err
	}
	if peeker, ok := bridge.(domain.ActiveAppPeeker); ok {
		bufferWindow.SetActiveAppPeeker(peeker.PeekActiveApp, func(domain.ActiveAppContext) {
			if err := ctrl.RefreshBufferActiveTarget(ctx); err != nil {
				log.Printf("refresh buffer active target: %v", err)
			}
		})
	}
	app.OnBeforeQuit(func(*mygo.QuitEvent) { bufferWindow.Close() })
	bufferWindow.Start(ctx)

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
	agentRunner.OnUsage = func(state agentcli.RunState) {
		event := state.UsageEvent()
		if _, err := store.RecordUsage(context.WithoutCancel(ctx), event); err != nil {
			log.Printf("record maintenance usage: %v", err)
		}
	}
	closeOmniOnEarlyReturn = false
	closeDisplayOnEarlyReturn = false
	app.OnBeforeQuit(func(*mygo.QuitEvent) {
		agentRunner.Cancel()
		micMonitor.Stop()
		historyPlayer.Stop()
	})
	var profileSvc ui.ProfileService
	if profileStore != nil {
		profileSvc = profileStore
	}
	cliExecutable, _ := os.Executable()
	setup := &desktopSetup{ctrl: ctrl, store: store, secrets: secrets, executable: cliExecutable}
	desktopCLI := cli.Desktop{Controller: ctrl, Store: store, Version: appVersion}
	if server != nil {
		setup.SetupCoordinator, err = cli.NewSetupCoordinator(path, setup.snapshot)
		if err != nil {
			return err
		}
		desktopCLI.Setup = setup.SetupCoordinator
	}
	var mainWindowRef atomic.Pointer[mygo.Window]
	pairNotifier := ui.NewPairNotifier(ui.PairNotifierOptions{
		PhoneMic:   phoneMic,
		Translator: tr,
		Language: func() domain.Language {
			if lang := ctrl.Snapshot().Settings.Language; lang != "" {
				return lang
			}
			return i18n.DetectUILanguage()
		},
		AsyncShow: true,
	})
	var uiCtrl domain.Controller = ctrl
	if userDicts != nil {
		uiCtrl = desktopUIController{Controller: ctrl, userDicts: userDicts}
	}
	var displayCtrlUI ui.DisplayControlService
	if displayCtrl != nil {
		displayCtrlUI = displayCtrl
	}
	opts := ui.MainWindowOptions(uiCtrl, tr, ui.MainViewOptions{
		AgentPresenter:       presenter,
		Navigator:            navigator,
		Trial:                trialRunner{ctrl},
		MountTrial:           trials.mount,
		WarmLocalNetwork:     native.WarmLocalNetwork,
		ProbeLocalNetwork:    native.ProbeLocalNetwork,
		EnableGlobalShortcut: func(ctx context.Context) error { return enableShortcut(ctx, ctrl) },
		RetryGlobalShortcut:  func(ctx context.Context) error { return retryShortcut(ctx, ctrl) },
		ProbeGlobalShortcut:  func(ctx context.Context) (bool, error) { return probeShortcut(ctx, ctrl) },
		Setup:                setup,
		PermissionService:    ui.NewPermissionFlowService(ctrl),
		GuidePermission: func(guideCtx context.Context, p domain.Permission, onGranted func()) (bool, error) {
			lang := ctrl.Snapshot().Settings.Language
			if lang == "" {
				lang = i18n.DetectUILanguage()
			}
			appName := native.CurrentAppName(buildinfo.AppName)
			titleKey := "permissions.drag.accessibility.title"
			permTitleKey := "permissions.accessibility"
			hint := tr.T(lang, "permissions.drag.hintToggle")
			if p == domain.PermissionInputMonitoring {
				titleKey = "permissions.drag.input_monitoring.title"
				permTitleKey = "permissions.input_monitoring"
				hint = tr.T(lang, "permissions.drag.hintRestart", appName)
			}
			permTitle := tr.T(lang, permTitleKey)
			return native.ShowPermissionDragGuide(guideCtx, native.PermissionDragGuideOptions{
				Permission:     p,
				AppName:        appName,
				Title:          tr.T(lang, titleKey, appName),
				Hint:           hint,
				GrantedTitle:   tr.T(lang, "permissions.drag.granted", permTitle),
				BackLabel:      tr.T(lang, "permissions.drag.back"),
				FallbackLabel:  tr.T(lang, "permissions.drag.openSettingsFallback"),
				HighlightTerms: []string{appName, permTitle},
				OnGranted:      onGranted,
				OnOpenSettings: func() error { return bridge.OpenPermissionSettings(guideCtx, p) },
			})
		},
		MicMonitor:         micMonitor,
		HistoryAudioPlayer: historyPlayer,
		PhoneMic:           phoneMic,
		MobileDeploy:       mobileDeploy,
		DisplayCtrl:        displayCtrlUI,
		PairNotifier:       pairNotifier,
		IsWindowVisible: func() bool {
			w := mainWindowRef.Load()
			return w != nil && w.IsVisible() && !w.IsMinimized()
		},
		Omni:               &omniServiceAdapter{inst: omniInst, mgr: omniMgr},
		Profile:            profileSvc,
		AgentCLI:           ui.NewAgentCLIAdapter(agentMgr, agentRunner),
		CodexAvailable:     func() bool { return agentcli.FindBinary("codex") != "" },
		CodexCatalog:       codexPool.ProbeCatalog,
		CLIExecutable:      cliExecutable,
		DiagnosticReport:   desktopCLI.DoctorJSON,
		UsageSummary:       store.UsageSummary,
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
	mainWindowRef.Store(window)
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
	attachPairNotificationTarget(navigator, showMain)
	pairNotifier.Start(ctx)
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
	var onOpenDisplays, onRestoreDisplays func()
	if displayCtrl != nil {
		onOpenDisplays = openPage(ui.PageDisplays)
		onRestoreDisplays = func() {
			go func() {
				restoreCtx, restoreCancel := context.WithTimeout(context.Background(), 15*time.Second)
				defer restoreCancel()
				if err := displayCtrl.RestoreAll(restoreCtx); err != nil {
					log.Printf("restore all displays from tray: %v", err)
				}
			}()
		}
	}
	if _, err := ui.SetupTray(app, ctrl, tr, ui.TrayActions{
		Agent:             presenter,
		Updater:           updateMgr,
		UpdateFeed:        updateFeed,
		OnOpenMainWindow:  showMain,
		OnHideMainWindow:  window.Hide,
		OnOpenHistory:     openPage(ui.PageHistory),
		OnOpenSettings:    openPage(ui.PageSettings),
		OnOpenDisplays:    onOpenDisplays,
		OnRestoreDisplays: onRestoreDisplays,
		OnQuit:            app.Quit,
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
	var activeRefreshInFlight atomic.Bool
	app.OnDidBecomeActive(func() {
		if quitting || !activeRefreshInFlight.CompareAndSwap(false, true) {
			return
		}
		go func() {
			defer activeRefreshInFlight.Store(false)
			if ctx.Err() != nil {
				return
			}
			err := ctrl.Start(ctx)
			if err != nil && !errors.Is(err, domain.ErrBusy) && !errors.Is(err, domain.ErrPermissionRequired) {
				log.Printf("start global hotkeys: %v", err)
			}
			if ctx.Err() != nil {
				return
			}
			_, _ = ctrl.CheckPermissions(ctx)
		}()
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
	return nil
}

const maxIncomingVisualBytes = 12 << 20

func attachIncomingPhoneImage(ctrl *pipeline.Controller, path, _ string) (bool, error) {
	if ctrl == nil || !ctrl.HasActiveRecording() || ctrl.VisualCaptureFull() {
		return false, nil
	}
	info, err := os.Stat(path)
	if err != nil || info.IsDir() || info.Size() <= 0 || info.Size() > maxIncomingVisualBytes {
		return false, nil
	}
	data, err := os.ReadFile(path)
	if err != nil || len(data) == 0 || len(data) > maxIncomingVisualBytes {
		return false, nil
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 {
		return false, nil
	}
	var mime string
	switch format {
	case "jpeg":
		mime = "image/jpeg"
	case "png":
		mime = "image/png"
	case "gif":
		mime = "image/gif"
	default:
		return false, nil
	}
	anchor := ctrl.SnapshotVisualAnchor()
	if !ctrl.AddVisualCaptureWithAnchor(data, mime, cfg.Width, cfg.Height, anchor) {
		return false, nil
	}
	return true, nil
}

type pairClickTarget struct {
	nav      *ui.Navigator
	showMain func()
}

var (
	pairNotifTarget  atomic.Pointer[pairClickTarget]
	pairNotifPending atomic.Pointer[string]
)

func dispatchPairNotificationClick(id string) {
	if _, ok := ui.ParsePairNotificationID(id); !ok {
		return
	}
	if target := pairNotifTarget.Load(); target != nil {
		ui.HandlePairNotificationClick(id, target.nav, target.showMain)
		return
	}
	cp := id
	pairNotifPending.Store(&cp)
	if target := pairNotifTarget.Load(); target != nil {
		if pending := pairNotifPending.Swap(nil); pending != nil {
			ui.HandlePairNotificationClick(*pending, target.nav, target.showMain)
		}
	}
}

func attachPairNotificationTarget(nav *ui.Navigator, showMain func()) {
	pairNotifTarget.Store(&pairClickTarget{nav: nav, showMain: showMain})
	if pending := pairNotifPending.Swap(nil); pending != nil {
		ui.HandlePairNotificationClick(*pending, nav, showMain)
	}
}

func watchManagedOmniIntent(ctx context.Context, snapshots <-chan domain.AppSnapshot, mgr *stt.OmniManager) {
	if mgr == nil {
		return
	}
	for {
		select {
		case <-ctx.Done():
			return
		case snap, ok := <-snapshots:
			if !ok {
				return
			}
			if snap.Settings.STT.Provider != domain.STTSGLangOmni {
				mgr.CancelAutoRecovery()
			}
		}
	}
}

type omniServiceAdapter struct {
	inst *stt.OmniInstaller
	mgr  *stt.OmniManager
}

var _ ui.OmniService = (*omniServiceAdapter)(nil)

func (a *omniServiceAdapter) InstallerSnapshot() stt.OmniInstallerSnapshot {
	return a.inst.Snapshot()
}

func (a *omniServiceAdapter) SubscribeInstaller(ctx context.Context) <-chan stt.OmniInstallerSnapshot {
	return a.inst.Subscribe(ctx)
}

func (a *omniServiceAdapter) Status() stt.OmniStatus {
	return a.mgr.Status()
}

func (a *omniServiceAdapter) SubscribeStatus(ctx context.Context) <-chan stt.OmniStatus {
	return a.mgr.SubscribeStatus(ctx)
}

func (a *omniServiceAdapter) EnsureAll(ctx context.Context, modelID string) (string, string, error) {
	return a.inst.EnsureAll(ctx, modelID)
}

func (a *omniServiceAdapter) CancelInstall() {
	a.inst.Cancel()
}

func (a *omniServiceAdapter) SaveConfig(cfg stt.OmniConfig) error {
	if err := a.inst.SetConfig(cfg); err != nil {
		return err
	}
	a.mgr.SetIdleTimeout(cfg.EffectiveIdleTimeout())
	return nil
}

func (a *omniServiceAdapter) Restart(ctx context.Context, modelID string) (stt.OmniEndpoint, error) {
	return a.mgr.Restart(ctx, modelID)
}

func (a *omniServiceAdapter) Stop(ctx context.Context) error {
	return a.mgr.Stop(ctx)
}

func (a *omniServiceAdapter) ResetCircuit() {
	a.mgr.ResetCircuit()
}

func (a *omniServiceAdapter) CancelAutoRecovery() {
	a.mgr.CancelAutoRecovery()
}

func (a *omniServiceAdapter) OpenLogFile(path string) error {
	path = strings.TrimSpace(path)
	if path == "" {
		return errors.New("log path unavailable")
	}
	if _, err := os.Stat(path); err == nil {
		return exec.Command("open", "-t", path).Start()
	}
	return exec.Command("open", filepath.Dir(path)).Start()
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

func phoneTouchBarAction(
	ctrl *pipeline.Controller,
	bridge domain.NativeBridge,
	llmClient domain.LLMClient,
	dictate func(context.Context, domain.RemoteDictationAction) error,
) func(context.Context, string, string) error {
	return func(ctx context.Context, kind, action string) error {
		switch domain.TouchBarItemKind(kind) {
		case domain.TouchBarKindAction:
			switch action {
			case domain.TouchBarActionVoice:
				if dictate == nil {
					return domain.ErrInvalidConfig
				}
				if ctrl != nil && ctrl.Snapshot().Capsule.Phase == domain.CapsuleListening {
					return dictate(ctx, domain.RemoteStop)
				}
				return dictate(ctx, domain.RemoteStart)
			case domain.TouchBarActionScreen, domain.TouchBarActionFileDrop,
				domain.TouchBarActionClipboardSync, domain.TouchBarActionInputMirror:
				return nil
			default:
				return domain.ErrInvalidConfig
			}
		case domain.TouchBarKindAI:
			if ctrl == nil || bridge == nil {
				return domain.ErrInvalidConfig
			}
			target, err := bridge.ActiveApp(ctx)
			if err != nil {
				return err
			}
			selected, err := bridge.SelectedText(ctx, target)
			if err != nil {
				return err
			}
			selected = strings.TrimSpace(selected)
			if selected == "" {
				return nil
			}
			settings := ctrl.Snapshot().Settings
			llmCfg, err := settings.ResolveLLM(settings.LLM)
			if err != nil {
				llmCfg = settings.LLM
			}
			var out string
			switch action {
			case domain.TouchBarAIPolishSelection:
				res, err := ctrl.RemoteCompute(ctx, domain.ComputeRequest{
					Text:           selected,
					AppName:        target.AppName,
					ExplicitPolish: true,
				})
				if err != nil {
					return err
				}
				out = strings.TrimSpace(res.FinalText)
				if out == "" {
					out = strings.TrimSpace(res.PolishedText)
				}
			case domain.TouchBarAITranslateSelection:
				if llmClient == nil {
					return domain.ErrInvalidConfig
				}
				targetLang := strings.TrimSpace(settings.TranslationLanguage)
				if targetLang == "" {
					if containsHan(selected) {
						targetLang = "en"
					} else {
						targetLang = "zh-Hans"
					}
				}
				out, err = llmClient.Translate(ctx, llmCfg, domain.TranslateRequest{
					Text:           selected,
					TargetLanguage: targetLang,
				})
				if err != nil {
					return err
				}
			case domain.TouchBarAISummarizeSelection:
				if llmClient == nil {
					return domain.ErrInvalidConfig
				}
				out, err = llmClient.Complete(ctx, llmCfg, domain.CompletionRequest{
					Instructions: "Summarize the selected text concisely in its original language. Output ONLY the summary without extra framing.",
					Messages: []domain.CompletionMessage{{
						Role: domain.CompletionRoleUser,
						Text: selected,
					}},
				})
				if err != nil {
					return err
				}
			default:
				return domain.ErrInvalidConfig
			}
			out = strings.TrimSpace(out)
			if out == "" {
				return nil
			}
			_, err = bridge.InjectText(ctx, domain.InjectionRequest{
				Target:           target,
				Text:             out,
				Mode:             domain.InjectReplaceSelection,
				Method:           settings.OutputMethod,
				ProtectClipboard: settings.ProtectClipboard,
			})
			return err
		default:
			return domain.ErrInvalidConfig
		}
	}
}

func containsHan(s string) bool {
	for _, r := range s {
		if unicode.Is(unicode.Han, r) {
			return true
		}
	}
	return false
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
	phoneMic.SetRemoteTrackpad(snapshot.Settings.PhoneTrackpad)
	phoneMic.SetTouchBarSettings(snapshot.Settings.TouchBar)
	phoneMic.SetClipboardSyncSettings(snapshot.Settings.ClipboardSync)
	phoneMic.SetScreenPermission(snapshot.Permissions.ScreenRecording == domain.PermissionGranted)
}

func streamPhoneCaptions(snapshots <-chan domain.AppSnapshot, phoneMic *phonemic.Service, trials *trialRouter) {
	for snapshot := range snapshots {
		syncPhoneRemote(snapshot, phoneMic)
		state := snapshot.Capsule
		update := phonemic.CaptionUpdate{
			Phase:              string(state.Phase),
			Mode:               string(state.Mode),
			PartialText:        state.PartialText,
			PolishedText:       state.PolishedText,
			AIModel:            state.AIModel,
			AIProvider:         state.AIProvider,
			STTModel:           state.STTModel,
			AutoPolish:         snapshot.Settings.AutoPolish,
			CanSkipPolish:      state.CanSkipPolish,
			PreparedChunks:     state.PreparedChunks,
			PreparedChunkPulse: state.PreparedChunkPulse,
			Canvas:             state.Canvas,
			Telemetry:          state.Telemetry,
		}
		trials.capsule(update)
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

type desktopSync struct {
	*cloudsync.Engine
	probe localEnvProbe
}

func (s desktopSync) StartLANShare(ctx context.Context) (string, time.Time, func(), error) {
	share, err := s.Engine.StartLANShare(ctx)
	if err != nil {
		return "", time.Time{}, nil, err
	}
	return share.Code, share.ExpiresAt, share.Close, nil
}

func (s desktopSync) DetectLocalDepGaps(ctx context.Context, settings domain.Settings) []domain.LocalDepGap {
	s.probe.ctx = ctx
	return cloudsync.DetectLocalDepGaps(settings, s.probe)
}

type localEnvProbe struct {
	ctx     context.Context
	secrets domain.SecretStore
	omni    *stt.OmniInstaller
}

func (p localEnvProbe) Platform() (string, string) { return runtime.GOOS, runtime.GOARCH }
func (p localEnvProbe) MemoryGB() int {
	if runtime.GOOS != "darwin" {
		return 0
	}
	data, err := exec.CommandContext(p.ctx, "/usr/sbin/sysctl", "-n", "hw.memsize").Output()
	if err != nil {
		return 0
	}
	totalRAMBytes, _ := strconv.ParseUint(strings.TrimSpace(string(data)), 10, 64)
	return int(totalRAMBytes >> 30)
}
func (p localEnvProbe) HasOmniRuntime() bool { return p.omni.RuntimeInstalled() }
func (p localEnvProbe) HasOmniModel(model string) bool {
	if model == "" {
		model = p.omni.RecommendedModel()
	}
	_, ok := p.omni.ResolveModel(model)
	return ok
}
func (p localEnvProbe) CodexReady() bool {
	return agentcli.FindBinary("codex") != ""
}
func (p localEnvProbe) HasAPIKey(slot string) bool {
	key, err := p.secrets.Get(p.ctx, slot)
	return err == nil && len(key) > 0
}

func startUnattendedGUILease(ctx context.Context, deviceStorePath string) {
	cfg := unattended.DefaultConfig()
	if !cfg.IsInstalled() {
		return
	}
	pid := os.Getpid()
	uid := os.Getuid()
	binPath, _ := os.Executable()
	leases := unattended.NewLeaseStore(cfg.SharedLeasePath())
	writeLease := func() {
		if err := leases.WriteGUILease(unattended.Lease{
			PID:        pid,
			UID:        uid,
			Session:    unattended.SessionAqua,
			Port:       19421,
			BinaryPath: binPath,
			UpdatedAt:  time.Now().UTC(),
		}); err != nil && !errors.Is(err, os.ErrNotExist) {
			log.Printf("unattended gui lease: %v", err)
		}
		if err := unattended.SyncApprovedDevices(deviceStorePath, cfg.SharedApprovedDevicesPath()); err != nil {
			log.Printf("unattended sync approved devices: %v", err)
		}
	}
	writeLease()
	ticker := time.NewTicker(unattended.DefaultHeartbeatInterval)
	defer ticker.Stop()
	defer func() { _ = leases.RemoveGUILease(pid) }()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			writeLease()
		}
	}
}

func newHeadlessUnattendedService(ctx context.Context, approvedDevicesPath string) (func(), error) {
	svc := phonemic.NewService(
		phonemic.WithBaseURL(buildinfo.DefaultStreamURL()),
		phonemic.WithDeviceStore(approvedDevicesPath),
	)
	svc.SetHostVersion(appVersion, hostProtocolVer)
	svc.SetScreenStreamer(screen.NewStreamer())
	bridge := native.NewNativeBridge()
	if remote, ok := bridge.(domain.RemoteDesktop); ok {
		svc.SetRemote(remote, nil)
	}
	svc.SetRemoteState(true, true)
	svc.SetScreenPermission(true)
	if err := svc.Connect(""); err != nil {
		log.Printf("unattended agent connect: %v", err)
	}
	stopped := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			svc.Close()
		case <-stopped:
		}
	}()
	return func() {
		close(stopped)
		svc.Close()
	}, nil
}

type desktopUIController struct {
	*pipeline.Controller
	userDicts domain.UserDictionaryManager
}

func (c desktopUIController) UserDictionaries() domain.UserDictionaryManager {
	return c.userDicts
}

func loadBundledReadingTable() *imepack.ReadingTable {
	exe, err := os.Executable()
	if err != nil {
		return nil
	}
	resources := filepath.Dir(exe)
	if runtime.GOOS == "darwin" {
		resources = filepath.Join(resources, "..", "Resources")
	}
	data, err := os.ReadFile(filepath.Join(resources, "ime", "readings.tsv"))
	if err != nil {
		return nil
	}
	tbl, err := imepack.LoadReadingTable(data)
	if err != nil {
		log.Printf("load IME readings table: %v", err)
		return nil
	}
	return tbl
}
