package ui

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/style"
	mygoui "github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/stt"
)

// renderOMLXRecommendationCallout renders a concise one-click banner on the Apple Speech page.
func renderOMLXRecommendationCallout(s *appState, lang domain.Language, onSwitch func()) {
	detectedRunning, detectedChecked := mygoui.NewSignal(false), mygoui.NewSignal(false)
	if s.opts.OMLX != nil {
		s.runAsync(func() {
			st := s.opts.OMLX.Detect(s.ctx, "", "stt.omlx")
			s.post(func() {
				detectedRunning.Set(st.Running || st.ManagedRunning || st.SystemOMLXDetected)
				detectedChecked.Set(true)
			})
		})
	}
	mygoui.Column().Style(omlxAccentBox(10, 12), style.Gap(4)).Children(func() {
		omlxRow(func() {
			omlxRow(func() {
				mygoui.Text(t(s.tr, lang, "settings.omlx.recommendTitle")).Style(style.FontSize(13), style.FontWeight(style.Semibold))
				reactiveStatusBadge(func() string {
					if detectedChecked.Get() && detectedRunning.Get() {
						return t(s.tr, lang, "settings.omlx.detectedBadge")
					}
					return t(s.tr, lang, "settings.omlx.recommendBadge")
				}, func() badgeTone {
					if detectedChecked.Get() && detectedRunning.Get() {
						return toneSuccess
					}
					return toneInfo
				})
			}, style.Wrap(true))
			mygoui.PrimaryButton(t(s.tr, lang, "settings.omlx.switchButton")).Label(t(s.tr, lang, "settings.omlx.switchButton")).OnClick(onSwitch)
		}, style.Justify(style.SpaceBetween))
		mygoui.Text(t(s.tr, lang, "settings.omlx.recommendReason")).Style(mutedTextStyle)
	})
}

// renderOMLXPanel renders the streamlined 3-block oMLX panel:
//  1. Single-row mode toggle + semantic status badge (+ contextual strip only when needed)
//  2. Speech models visual hero with inline language picker
//  3. Bottom bar with collapsed Advanced Settings toggle and Test Connection
func renderOMLXPanel(
	s *appState,
	lang domain.Language,
	sttBaseURLSig, sttKeyInput *mygoui.Signal[string],
	hasSTTKey *mygoui.Signal[bool],
	sttTestMsg *mygoui.Signal[string],
	sttTestOk *mygoui.Signal[bool],
	checkSTTKey func(domain.STTProvider, string),
	compact bool,
) {
	panelCtx, panelCancel := context.WithCancel(s.ctx)
	mygoui.OnCleanup(panelCancel)

	postUI := func(fn func()) {
		s.post(func() {
			if panelCtx.Err() == nil {
				fn()
			}
		})
	}
	clearTestStatus := func() {
		if sttTestMsg != nil && sttTestMsg.Peek() != "" {
			sttTestMsg.Set("")
		}
	}

	initDraft := s.settingsDraft.Peek().STT
	initModeIdx, lastExternalBaseURL := 0, ""
	if effectiveOMLXMode(initDraft) == omlxModeExternal {
		initModeIdx, lastExternalBaseURL = 1, strings.TrimSpace(initDraft.BaseURL)
	}
	modeIdxSig := mygoui.NewSignal(initModeIdx)

	initStatus := stt.OMLXStatus{SupportedPlatform: true}
	statusSig := mygoui.NewSignal(&initStatus)
	getStatus := func() stt.OMLXStatus {
		if ptr := statusSig.Get(); ptr != nil {
			return *ptr
		}
		return stt.OMLXStatus{}
	}
	peekStatus := func() stt.OMLXStatus {
		if ptr := statusSig.Peek(); ptr != nil {
			return *ptr
		}
		return stt.OMLXStatus{}
	}
	setStatus := func(st stt.OMLXStatus) { cp := st; statusSig.Set(&cp) }

	checkingSig := mygoui.NewSignal(s.opts.OMLX != nil)
	busyActionSig := mygoui.NewSignal("") // "", "starting", "restarting", "stopping", "installing", "saving", "importing"
	modelActionBusySig := mygoui.NewSignal("")
	progressTextSig := mygoui.NewSignal("")
	progressPctSig := mygoui.NewSignal(-1.0)
	pendingRepoSig := mygoui.NewSignal("")
	actionErrSig := mygoui.NewSignal("")
	startFailedSig := mygoui.NewSignal(false)
	pollingSig := mygoui.NewSignal(false)
	advancedOpen := mygoui.NewSignal(false)
	busyDisabled := func() bool { busy := busyActionSig.Get() != ""; return s.opts.OMLX == nil || busy }

	// Plain UI-thread flags (never read during render) guarding auto-start without retry loops.
	autoStartAttempted, userStopped := false, false

	// Managed config form state (rendered only inside Advanced Settings).
	var loadedManagedCfg stt.OMLXManagedConfig
	if s.opts.OMLX != nil {
		loadedManagedCfg = s.opts.OMLX.ManagedConfig()
	}
	managedFormLoaded := omlxHasManagedConfig(loadedManagedCfg)
	managedPortSig := mygoui.NewSignal(omlxFormatPort(loadedManagedCfg.Port))
	managedModelDirSig := mygoui.NewSignal(loadedManagedCfg.ModelDir)
	managedAPIKeySig := mygoui.NewSignal(loadedManagedCfg.APIKey)
	showManagedKeySig := mygoui.NewSignal(false)
	managedHFEndpointSig := mygoui.NewSignal(loadedManagedCfg.HFEndpoint)
	managedHTTPProxySig := mygoui.NewSignal(loadedManagedCfg.HTTPProxy)
	managedIdleTimeoutSig := mygoui.NewSignal(omlxFormatIdle(loadedManagedCfg))
	managedAutoStartSig := mygoui.NewSignal(loadedManagedCfg.AutoStart)
	customModelSig := mygoui.NewSignal("")

	applyManagedConfigToForm := func(mc stt.OMLXManagedConfig) {
		if !omlxHasManagedConfig(mc) {
			return
		}
		loadedManagedCfg, managedFormLoaded = mc, true
		for _, p := range []struct {
			sig *mygoui.Signal[string]
			val string
		}{
			{managedPortSig, omlxFormatPort(mc.Port)}, {managedModelDirSig, mc.ModelDir},
			{managedAPIKeySig, mc.APIKey}, {managedHFEndpointSig, mc.HFEndpoint},
			{managedHTTPProxySig, mc.HTTPProxy}, {managedIdleTimeoutSig, omlxFormatIdle(mc)},
		} {
			if p.sig.Peek() != p.val {
				p.sig.Set(p.val)
			}
		}
		if managedAutoStartSig.Peek() != mc.AutoStart {
			managedAutoStartSig.Set(mc.AutoStart)
		}
	}

	detectNow := func(ctx context.Context, cfg domain.STTConfig, mode string) stt.OMLXStatus {
		detectURL := omlxActiveEndpoint(mode, cfg.BaseURL, peekStatus(), loadedManagedCfg.Port)
		if mode == omlxModeManaged && detectURL == "" {
			if mc := s.opts.OMLX.ManagedConfig(); mc.Port > 0 {
				detectURL = omlxManagedURLForPort(mc.Port)
			}
		}
		return s.opts.OMLX.Detect(ctx, detectURL, omlxCredKey(cfg))
	}

	persistOMLXSettings := func(next domain.Settings, successToast string) {
		s.settingsDraft.Set(next)
		s.settingsDirty.Set(true)
		if compact || s.ctrl == nil {
			return
		}
		s.updateSettingsWithError(next, func() {
			if successToast != "" {
				s.toast(successToast)
			}
		}, nil)
	}

	selectAndSaveModel := func(modelID string) {
		if modelID = strings.TrimSpace(modelID); modelID != "" {
			clearTestStatus()
			persistOMLXSettings(omlxNormalizeSettings(s.settingsDraft.Peek(), modelID), t(s.tr, lang, "settings.omlx.modelApplied", modelID))
		}
	}

	var fetchStatus, startPollDownloads func()

	runManagedOp := func(busyTag string, markStartErr, toastOnErr bool, fn func() (stt.OMLXManagedConfig, error), onOK func(stt.OMLXManagedConfig)) {
		if busyActionSig.Peek() != "" || s.opts.OMLX == nil {
			return
		}
		clearTestStatus()
		actionErrSig.Set("")
		startFailedSig.Set(false)
		busyActionSig.Set(busyTag)
		s.runAsync(func() {
			mc, err := fn()
			postUI(func() {
				busyActionSig.Set("")
				if err != nil {
					if markStartErr {
						startFailedSig.Set(true)
					}
					actionErrSig.Set(err.Error())
					if toastOnErr {
						s.toastError(err.Error())
					}
					return
				}
				if onOK != nil {
					onOK(mc)
				}
				fetchStatus()
			})
		})
	}

	runManagedUpdate := func(fn func() (stt.OMLXManagedConfig, error), onOK func(stt.OMLXManagedConfig, bool)) {
		wasRunning := peekStatus().ManagedRunning
		busyTag := "saving"
		if wasRunning {
			busyTag = "restarting"
		}
		runManagedOp(busyTag, false, true, func() (stt.OMLXManagedConfig, error) {
			updated, err := fn()
			if err == nil && wasRunning {
				restarted, rErr := s.opts.OMLX.RestartManagedServer(s.ctx)
				if rErr != nil {
					return stt.OMLXManagedConfig{}, rErr
				}
				if omlxHasManagedConfig(restarted) {
					updated = restarted
				}
			}
			return updated, err
		}, func(updated stt.OMLXManagedConfig) { onOK(updated, wasRunning) })
	}

	startManaged := func(auto bool) {
		userStopped = false
		runManagedOp("starting", true, !auto, func() (stt.OMLXManagedConfig, error) {
			return s.opts.OMLX.StartManagedServer(s.ctx)
		}, func(mc stt.OMLXManagedConfig) {
			applyManagedConfigToForm(mc)
			next := omlxNormalizeSettings(s.settingsDraft.Peek(), "")
			next.STT.OMLXMode, next.STT.BaseURL = omlxModeManaged, ""
			if sttBaseURLSig != nil && sttBaseURLSig.Peek() != "" {
				sttBaseURLSig.Set("")
			}
			curSaved := s.snap.Peek().Settings.STT
			if !auto || curSaved.Provider != domain.STTOMLX || effectiveOMLXMode(curSaved) != omlxModeManaged || strings.TrimSpace(curSaved.BaseURL) != "" {
				toastMsg := ""
				if !auto {
					toastMsg = t(s.tr, lang, "settings.omlx.serverStarted")
				}
				persistOMLXSettings(next, toastMsg)
			} else {
				s.settingsDraft.Set(next)
			}
		})
	}

	fetchStatus = func() {
		if s.opts.OMLX == nil {
			return
		}
		cfg := s.settingsDraft.Peek().STT
		mode := effectiveOMLXMode(cfg)
		s.runAsync(func() {
			st := detectNow(s.ctx, cfg, mode)
			postUI(func() {
				setStatus(st)
				checkingSig.Set(false)
				if !advancedOpen.Peek() || !managedFormLoaded {
					applyManagedConfigToForm(st.ManagedConfig)
				}
				curMode := effectiveOMLXMode(s.settingsDraft.Peek().STT)
				if curMode == omlxModeManaged && omlxCLIReady(st) && !st.ManagedRunning && !st.SystemOMLXDetected && !userStopped && !autoStartAttempted && busyActionSig.Peek() == "" {
					autoStartAttempted = true
					startManaged(true)
					return
				}
				if st.ManagedRunning {
					startFailedSig.Set(false)
				}
				running := omlxIsModeRunning(curMode, st)
				if pending := pendingRepoSig.Peek(); pending != "" {
					if _, ok := omlxDownloadForRepo(st, pending); ok || !running {
						pendingRepoSig.Set("")
					}
				}
				if running && hasAnyActiveOMLXDownload(st) {
					startPollDownloads()
				}
			})
		})
	}

	refreshStatus := func() {
		clearTestStatus()
		if s.opts.OMLX == nil {
			checkingSig.Set(false)
			return
		}
		checkingSig.Set(true)
		fetchStatus()
	}

	startPollDownloads = func() {
		if pollingSig.Peek() || s.opts.OMLX == nil {
			return
		}
		pollingSig.Set(true)
		s.runAsync(func() {
			defer postUI(func() { pollingSig.Set(false) })
			ticker := time.NewTicker(time.Second)
			defer ticker.Stop()
			for {
				select {
				case <-panelCtx.Done():
					return
				case <-ticker.C:
					cfg := s.settingsDraft.Peek().STT
					if cfg.Provider != domain.STTOMLX {
						return
					}
					mode := effectiveOMLXMode(cfg)
					st := detectNow(panelCtx, cfg, mode)
					if panelCtx.Err() != nil {
						return
					}
					postUI(func() {
						setStatus(st)
						if pending := pendingRepoSig.Peek(); pending != "" {
							if _, ok := omlxDownloadForRepo(st, pending); ok {
								pendingRepoSig.Set("")
							}
						}
					})
					if !omlxIsModeRunning(mode, st) || (!hasAnyActiveOMLXDownload(st) && pendingRepoSig.Peek() == "") {
						return
					}
				}
			}
		})
	}

	switchMode := func(targetMode string) {
		clearTestStatus()
		actionErrSig.Set("")
		startFailedSig.Set(false)
		nextIdx, nextURL := 0, ""
		if targetMode == omlxModeManaged {
			userStopped, autoStartAttempted = false, false
			if sttBaseURLSig != nil && strings.TrimSpace(sttBaseURLSig.Peek()) != "" {
				lastExternalBaseURL = strings.TrimSpace(sttBaseURLSig.Peek())
			}
		} else {
			nextIdx, nextURL = 1, lastExternalBaseURL
		}
		s.settingsDraft.Update(func(c domain.Settings) domain.Settings {
			c.STT.Provider, c.STT.OMLXMode, c.STT.BaseURL, c.STT.CredentialKey = domain.STTOMLX, targetMode, nextURL, omlxCredKey(c.STT)
			return c
		})
		if sttBaseURLSig != nil && sttBaseURLSig.Peek() != nextURL {
			sttBaseURLSig.Set(nextURL)
		}
		if modeIdxSig.Peek() != nextIdx {
			modeIdxSig.Set(nextIdx)
		}
		s.settingsDirty.Set(true)
		refreshStatus()
	}

	watchChange(modeIdxSig.Get, func(idx int) {
		target := omlxModeManaged
		if idx == 1 {
			target = omlxModeExternal
		}
		if target != effectiveOMLXMode(s.settingsDraft.Peek().STT) {
			switchMode(target)
		}
	})

	importSystemConfig := func(switchAndSave bool) {
		if s.opts.OMLX == nil || busyActionSig.Peek() != "" {
			return
		}
		clearTestStatus()
		actionErrSig.Set("")
		busyActionSig.Set("importing")
		s.runAsync(func() {
			baseURL, apiKey, err := s.opts.OMLX.ImportSystemOMLX(s.ctx)
			var credErr error
			if err == nil && strings.TrimSpace(apiKey) != "" && s.ctrl != nil {
				credErr = s.ctrl.SetCredential(s.ctx, "stt.omlx", []byte(strings.TrimSpace(apiKey)))
			}
			postUI(func() {
				busyActionSig.Set("")
				if err != nil {
					actionErrSig.Set(err.Error())
					s.toastError(t(s.tr, lang, "settings.omlx.importSystemFailed", err.Error()))
					return
				}
				if credErr != nil {
					s.toastError(t(s.tr, lang, "settings.credentialSaveFailed", credErr.Error()))
				} else if key := strings.TrimSpace(apiKey); key != "" {
					if s.ctrl != nil {
						if hasSTTKey != nil {
							hasSTTKey.Set(true)
						}
						if sttKeyInput != nil {
							sttKeyInput.Set("")
						}
					} else if sttKeyInput != nil {
						sttKeyInput.Set(key)
					}
				}
				baseURL = strings.TrimSpace(baseURL)
				lastExternalBaseURL = baseURL
				next := s.settingsDraft.Peek()
				next.STT.Provider, next.STT.OMLXMode, next.STT.BaseURL, next.STT.CredentialKey = domain.STTOMLX, omlxModeExternal, baseURL, omlxCredKey(next.STT)
				next = omlxNormalizeSettings(next, "")
				s.settingsDraft.Set(next)
				if sttBaseURLSig != nil && sttBaseURLSig.Peek() != baseURL {
					sttBaseURLSig.Set(baseURL)
				}
				if modeIdxSig.Peek() != 1 {
					modeIdxSig.Set(1)
				}
				if switchAndSave {
					persistOMLXSettings(next, t(s.tr, lang, "settings.omlx.importedSystemToast"))
				} else {
					s.settingsDirty.Set(true)
					s.toast(t(s.tr, lang, "settings.omlx.importedSystemToast"))
				}
				refreshStatus()
			})
		})
	}

	runModelAction := func(tag string, clearTest bool, fn func(endpoint, credKey string) error, okToast string, onOK func()) {
		if s.opts.OMLX == nil || modelActionBusySig.Peek() != "" {
			return
		}
		cfg := s.settingsDraft.Peek().STT
		endpoint := omlxActiveEndpoint(effectiveOMLXMode(cfg), cfg.BaseURL, peekStatus(), loadedManagedCfg.Port)
		actionErrSig.Set("")
		if clearTest {
			clearTestStatus()
		}
		modelActionBusySig.Set(tag)
		s.runAsync(func() {
			err := fn(endpoint, omlxCredKey(cfg))
			postUI(func() {
				modelActionBusySig.Set("")
				if err != nil {
					actionErrSig.Set(err.Error())
					s.toastError(err.Error())
					return
				}
				if onOK != nil {
					onOK()
				}
				if okToast != "" {
					s.toast(okToast)
				}
				fetchStatus()
			})
		})
	}

	triggerDownload := func(repoID, displayName string) {
		if s.opts.OMLX == nil {
			return
		}
		cfg := s.settingsDraft.Peek().STT
		mode, st := effectiveOMLXMode(cfg), peekStatus()
		needAutoStart := mode == omlxModeManaged && !st.ManagedRunning
		if (needAutoStart && !omlxCLIReady(st)) || (!needAutoStart && !omlxIsModeRunning(mode, st)) {
			return
		}
		actionErrSig.Set("")
		startFailedSig.Set(false)
		clearTestStatus()
		pendingRepoSig.Set(repoID)
		credKey, endpoint := omlxCredKey(cfg), omlxActiveEndpoint(mode, cfg.BaseURL, st, loadedManagedCfg.Port)
		if needAutoStart {
			userStopped = false
			busyActionSig.Set("starting")
		}
		s.runAsync(func() {
			var startedMC stt.OMLXManagedConfig
			if needAutoStart {
				mc, err := s.opts.OMLX.StartManagedServer(s.ctx)
				if err != nil {
					postUI(func() {
						busyActionSig.Set("")
						pendingRepoSig.Set("")
						startFailedSig.Set(true)
						actionErrSig.Set(err.Error())
						s.toastError(err.Error())
					})
					return
				}
				startedMC = mc
				if u := omlxManagedURLForPort(mc.Port); u != "" {
					endpoint = u
				}
			}
			err := s.opts.OMLX.DownloadModel(s.ctx, endpoint, credKey, repoID)
			postUI(func() {
				if needAutoStart {
					busyActionSig.Set("")
					applyManagedConfigToForm(startedMC)
					next := omlxNormalizeSettings(s.settingsDraft.Peek(), "")
					next.STT.OMLXMode, next.STT.BaseURL = omlxModeManaged, ""
					s.settingsDraft.Set(next)
				}
				if err != nil {
					pendingRepoSig.Set("")
					actionErrSig.Set(err.Error())
					s.toastError(err.Error())
					return
				}
				s.toast(t(s.tr, lang, "settings.omlx.downloadStarted", displayName))
				fetchStatus()
				startPollDownloads()
			})
		})
	}

	triggerRetryDownload := func(task stt.OMLXDownloadTask, repoID, displayName string) {
		cfg := s.settingsDraft.Peek().STT
		mode, st := effectiveOMLXMode(cfg), peekStatus()
		if strings.TrimSpace(task.TaskID) == "" || (mode == omlxModeManaged && !st.ManagedRunning) {
			triggerDownload(repoID, displayName)
			return
		}
		if !omlxIsModeRunning(mode, st) {
			return
		}
		pendingRepoSig.Set(repoID)
		runModelAction("retry:"+task.TaskID, true, func(ep, ck string) error {
			err := s.opts.OMLX.RetryDownload(s.ctx, ep, ck, task.TaskID)
			if err != nil {
				postUI(func() { pendingRepoSig.Set("") })
			}
			return err
		}, t(s.tr, lang, "settings.omlx.downloadStarted", displayName), startPollDownloads)
	}

	installSystemAndStart := func() {
		if busyActionSig.Peek() != "" || s.opts.OMLX == nil {
			return
		}
		userStopped, autoStartAttempted = false, true
		clearTestStatus()
		actionErrSig.Set("")
		startFailedSig.Set(false)
		busyActionSig.Set("installing")
		progressPctSig.Set(2)
		progressTextSig.Set(t(s.tr, lang, "settings.omlx.installing"))
		s.runAsync(func() {
			err := s.opts.OMLX.InstallSystemOMLX(s.ctx, func(p stt.OMLXProgress) {
				postUI(func() {
					if p.Detail != "" {
						progressTextSig.Set(p.Detail)
					}
					if p.Percent >= 0 {
						progressPctSig.Set(p.Percent)
					}
				})
			})
			var mc stt.OMLXManagedConfig
			if err == nil {
				postUI(func() { progressTextSig.Set(t(s.tr, lang, "settings.omlx.startingServer")); progressPctSig.Set(92) })
				mc, err = s.opts.OMLX.StartManagedServer(s.ctx)
			}
			postUI(func() {
				busyActionSig.Set("")
				progressTextSig.Set("")
				progressPctSig.Set(-1)
				if err != nil {
					startFailedSig.Set(true)
					actionErrSig.Set(err.Error())
					s.toastError(t(s.tr, lang, "settings.omlx.installFailed", err.Error()))
					return
				}
				applyManagedConfigToForm(mc)
				next := omlxNormalizeSettings(s.settingsDraft.Peek(), "")
				next.STT.OMLXMode, next.STT.BaseURL = omlxModeManaged, ""
				persistOMLXSettings(next, t(s.tr, lang, "settings.omlx.installSuccess"))
				fetchStatus()
			})
		})
	}

	saveManagedConfig := func() {
		fail := func(key string) { msg := t(s.tr, lang, key); actionErrSig.Set(msg); s.toastError(msg) }
		port, err := strconv.Atoi(strings.TrimSpace(managedPortSig.Peek()))
		if err != nil || port < 1 || port > 65535 {
			fail("settings.omlx.managedPortInvalid")
			return
		}
		idleTimeout, err := strconv.Atoi(strings.TrimSpace(managedIdleTimeoutSig.Peek()))
		if err != nil || idleTimeout < 0 {
			fail("settings.omlx.managedIdleTimeoutInvalid")
			return
		}
		modelDir := expandHomeDir(managedModelDirSig.Peek())
		if modelDir == "" || !filepath.IsAbs(modelDir) {
			fail("settings.omlx.managedModelDirInvalid")
			return
		}
		apiKey := strings.TrimSpace(managedAPIKeySig.Peek())
		if apiKey == "" {
			apiKey = strings.TrimSpace(loadedManagedCfg.APIKey)
		}
		cfgToSave := stt.OMLXManagedConfig{
			Port: port, APIKey: apiKey, ModelDir: modelDir,
			HFEndpoint: strings.TrimSpace(managedHFEndpointSig.Peek()), HTTPProxy: strings.TrimSpace(managedHTTPProxySig.Peek()),
			IdleTimeoutSeconds: idleTimeout, AutoStart: managedAutoStartSig.Peek(),
		}
		runManagedUpdate(func() (stt.OMLXManagedConfig, error) {
			if cfgToSave.APIKey == "" {
				cfgToSave.APIKey = s.opts.OMLX.ManagedConfig().APIKey
			}
			return s.opts.OMLX.SaveManagedConfig(cfgToSave)
		}, func(saved stt.OMLXManagedConfig, restarted bool) {
			applyManagedConfigToForm(saved)
			if restarted {
				s.toast(t(s.tr, lang, "settings.omlx.managedConfigSavedRestarted"))
			} else {
				s.toast(t(s.tr, lang, "settings.omlx.managedConfigSaved"))
			}
		})
	}

	testConnection := func() {
		if s.ctrl == nil {
			return
		}
		cfg := omlxNormalizeSettings(s.settingsDraft.Peek(), "").STT
		sttTestMsg.Set(t(s.tr, lang, "settings.healthChecking"))
		runTest := func() {
			s.runAsync(func() {
				err := s.ctrl.TestSTTConnection(context.Background(), cfg)
				postUI(func() {
					if err != nil {
						sttTestOk.Set(false)
						if errors.Is(err, domain.ErrEndpointApprovalRequired) {
							sttTestMsg.Set(t(s.tr, lang, "settings.omlx.saveBeforeTestHint"))
						} else {
							sttTestMsg.Set(formatConnectionError(t(s.tr, lang, "settings.connectionFailed"), err))
						}
						return
					}
					sttTestOk.Set(true)
					sttTestMsg.Set(t(s.tr, lang, "settings.connectionSuccess"))
				})
			})
		}
		if cfg.OMLXMode == omlxModeExternal && s.settingsDirty.Peek() && isNonLoopbackURL(cfg.BaseURL) {
			draft := s.settingsDraft.Peek()
			draft.STT = cfg
			s.updateSettingsWithError(draft, runTest, func() {
				if panelCtx.Err() == nil {
					sttTestOk.Set(false)
					sttTestMsg.Set(t(s.tr, lang, "settings.omlx.saveBeforeTestHint"))
				}
			})
			return
		}
		runTest()
	}

	saveExternalKey := func() {
		if val := sttKeyInput.Peek(); val != "" && s.ctrl != nil {
			key := omlxCredKey(s.settingsDraft.Peek().STT)
			clearTestStatus()
			s.runAsync(func() {
				err := s.ctrl.SetCredential(s.ctx, key, []byte(val))
				postUI(func() {
					if err != nil {
						s.toastError(t(s.tr, lang, "settings.credentialSaveFailed", err.Error()))
						return
					}
					sttKeyInput.Set("")
					hasSTTKey.Set(true)
					s.toast(t(s.tr, lang, "settings.credentialSaved"))
					refreshStatus()
				})
			})
		}
	}

	clearExternalKey := func() {
		if s.ctrl == nil {
			return
		}
		key := omlxCredKey(s.settingsDraft.Peek().STT)
		clearTestStatus()
		s.runAsync(func() {
			if err := s.ctrl.DeleteCredential(s.ctx, key); err == nil {
				postUI(func() {
					hasSTTKey.Set(false)
					if checkSTTKey != nil {
						checkSTTKey(domain.STTOMLX, key)
					}
					refreshStatus()
				})
			}
		})
	}

	copyAIPrompt := func() {
		modelID := strings.TrimSpace(s.settingsDraft.Peek().STT.Model)
		if modelID == "" {
			modelID = sttDefaultModel(domain.STTOMLX)
		}
		prompt := stt.OMLXAISetupPrompt(lang, modelID, repoForOMLXModel(modelID))
		if s.opts.ClipboardWriter != nil {
			s.opts.ClipboardWriter(prompt)
		} else if s.uiCtx != nil {
			s.uiCtx.WriteClipboard(prompt)
		}
		s.toast(t(s.tr, lang, "settings.omlx.aiPromptCopied"))
	}

	if s.opts.OMLX != nil {
		fetchStatus()
	}

	langOpts := omlxLanguageOptions(s.tr, lang)
	langSel := mygoui.NewSignal(labelForOption(langOpts, initDraft.Language))
	watchChange(langSel.Get, func(lbl string) {
		if val, ok := valueForOption(langOpts, lbl); ok {
			s.settingsDraft.Update(func(c domain.Settings) domain.Settings { c.STT.Language = val; return c })
			s.settingsDirty.Set(true)
		}
	})

	mygoui.Column().Style(subtleCardStyle, style.Gap(10)).Children(func() {
		// ======================== BLOCK 1: Mode Switcher + Status + Contextual Strip ========================
		omlxRow(func() {
			mygoui.Segmented(modeIdxSig, t(s.tr, lang, "settings.omlx.modeManaged"), t(s.tr, lang, "settings.omlx.modeExternal")).
				Label(t(s.tr, lang, "settings.omlx.modeLabel"))
			omlxRow(func() {
				reactiveStatusBadge(func() string {
					txt, _ := omlxStatusBadgeInfo(s.tr, lang, modeIdxSig.Get(), getStatus(), checkingSig.Get(), busyActionSig.Get(), startFailedSig.Get())
					return txt
				}, func() badgeTone {
					_, tone := omlxStatusBadgeInfo(s.tr, lang, modeIdxSig.Get(), getStatus(), checkingSig.Get(), busyActionSig.Get(), startFailedSig.Get())
					return tone
				})
				mygoui.Button(t(s.tr, lang, "settings.omlx.refresh")).Label(t(s.tr, lang, "settings.omlx.refresh")).OnClick(refreshStatus)
			}, style.Gap(6))
		}, style.Justify(style.SpaceBetween), style.Wrap(true))

		// Contextual strip A: Install card (managed mode & dependency not installed)
		mygoui.Show(func() bool {
			st := getStatus()
			return modeIdxSig.Get() == 0 && st.SupportedPlatform && !omlxCLIReady(st) && (!checkingSig.Get() || busyActionSig.Get() == "installing")
		}, func() {
			mygoui.Column().Style(omlxSurfaceBox(10, 12), style.Gap(8)).Children(func() {
				mygoui.Text(t(s.tr, lang, "settings.omlx.installTitle")).Style(style.FontSize(13), style.FontWeight(style.Semibold))
				mygoui.Text(t(s.tr, lang, "settings.omlx.installHint")).Style(mutedTextStyle)
				omlxRow(func() {
					mygoui.PrimaryButton(t(s.tr, lang, "settings.omlx.installButton")).Label(t(s.tr, lang, "settings.omlx.installButton")).
						Disabled(busyDisabled).OnClick(installSystemAndStart)
					mygoui.Button(t(s.tr, lang, "settings.omlx.learnMoreButton")).Label(t(s.tr, lang, "settings.omlx.learnMoreButton")).
						OnClick(func() { openOMLXLearnMoreURL(s) })
				}, style.Wrap(true))
				mygoui.Show(func() bool { return progressTextSig.Get() != "" }, func() {
					mygoui.Column().Style(style.Gap(4)).Children(func() {
						mygoui.DynamicOn(func() int { return int(progressPctSig.Get()) }, func(pct int) {
							if pct >= 0 {
								mygoui.ProgressBar(float64(min(100, pct)) / 100.0)
							}
						})
						mygoui.Text(progressTextSig.Get).Style(mutedTextStyle)
					})
				})
			})
		})

		// Contextual strip B: Existing system oMLX reuse bar (managed mode, managed not running, system detected)
		mygoui.Show(func() bool {
			st := getStatus()
			return modeIdxSig.Get() == 0 && !st.ManagedRunning && st.SystemOMLXDetected
		}, func() {
			omlxRow(func() {
				mygoui.Text(func() string {
					return t(s.tr, lang, "settings.omlx.systemDetected", omlxShortAddr(getStatus().SystemOMLXBaseURL, 8000))
				}).Style(style.FontSize(12.5), style.FontWeight(style.Medium))
				mygoui.PrimaryButton(t(s.tr, lang, "settings.omlx.reuseButton")).Label(t(s.tr, lang, "settings.omlx.reuseButton")).
					Disabled(busyDisabled).OnClick(func() { importSystemConfig(true) })
			}, style.Justify(style.SpaceBetween), omlxAccentBox(8, 12))
		})

		// Contextual strip C: External mode compact 2-row form (outside status DynamicOn so inputs keep focus)
		mygoui.Show(func() bool { return modeIdxSig.Get() == 1 }, func() {
			mygoui.Column().Style(style.Gap(8)).Children(func() {
				if sttBaseURLSig != nil {
					omlxRow(func() {
						mygoui.Text(t(s.tr, lang, "settings.omlx.addressLabel")).Style(smallLabelStyle, style.Width(44))
						mygoui.TextInput(sttBaseURLSig).Placeholder(t(s.tr, lang, "settings.omlx.addressPlaceholder")).Label("STT " + t(s.tr, lang, "settings.baseUrl")).Style(style.Grow(1))
						if s.opts.OMLX != nil {
							mygoui.Show(func() bool { st := getStatus(); return st.SystemOMLXDetected || st.SystemOMLXHasKey }, func() {
								mygoui.Button(t(s.tr, lang, "settings.omlx.importSystemButton")).Label(t(s.tr, lang, "settings.omlx.importSystemButton")).
									Disabled(busyDisabled).OnClick(func() { importSystemConfig(false) })
							})
						}
					})
				}
				if !compact && sttKeyInput != nil && hasSTTKey != nil {
					omlxRow(func() {
						mygoui.Text(t(s.tr, lang, "settings.omlx.apiKeyLabel")).Style(smallLabelStyle, style.Width(44))
						mygoui.TextInput(sttKeyInput).Password(true).Placeholder(t(s.tr, lang, "settings.omlx.apiKeyPlaceholder")).Label("STT " + t(s.tr, lang, "settings.apiKey")).Style(style.Grow(1))
						mygoui.Button(t(s.tr, lang, "settings.omlx.saveKey")).Label("Save STT Key").OnClick(saveExternalKey)
						mygoui.Show(hasSTTKey, func() {
							mygoui.Button(t(s.tr, lang, "settings.omlx.clearKey")).Label("Remove STT Key").Style(dangerButtonStyle).OnClick(clearExternalKey)
						})
					})
				}
				mygoui.Show(func() bool { return getStatus().PortConflict }, func() {
					statusBadge(t(s.tr, lang, "settings.omlx.portConflictBadge"), toneWarning)
				})
			})
		})

		mygoui.Show(func() bool { return actionErrSig.Get() != "" }, func() {
			reactiveStatusBadge(actionErrSig.Get, func() badgeTone { return toneDanger })
		})

		mygoui.Divider()

		// ======================== BLOCK 2: Speech Models (Visual Hero) ========================
		omlxRow(func() {
			mygoui.Text(t(s.tr, lang, "settings.omlx.modelsTitle")).Style(style.FontSize(13), style.FontWeight(style.Semibold))
			mygoui.Select(langSel, optionLabels(langOpts)).Label(t(s.tr, lang, "settings.sttLanguage"))
		}, style.Justify(style.SpaceBetween))

		mygoui.DynamicOn(func() string {
			st, modeIdx := getStatus(), modeIdxSig.Get()
			running := (modeIdx == 0 && st.ManagedRunning) || (modeIdx == 1 && st.Running)
			return fmt.Sprintf("%d|%s|%v|%v|%s|%s|%s|%s|%s|%s",
				modeIdx, s.settingsDraft.Get().STT.Model, running, omlxCLIReady(st), busyActionSig.Get(),
				omlxModelsFingerprint(st.AllModels), omlxModelsFingerprint(st.STTModels), omlxDownloadsFingerprint(st),
				pendingRepoSig.Get(), modelActionBusySig.Get())
		}, func(_ string) {
			st, modeIdx := peekStatus(), modeIdxSig.Peek()
			running := (modeIdx == 0 && st.ManagedRunning) || (modeIdx == 1 && st.Running)
			activeModel := strings.TrimSpace(s.settingsDraft.Peek().STT.Model)
			if activeModel == "" {
				activeModel = sttDefaultModel(domain.STTOMLX)
			}
			pendingRepo, actionBusy := pendingRepoSig.Peek(), modelActionBusySig.Peek()
			canTriggerDownload := s.opts.OMLX != nil && busyActionSig.Peek() == "" && ((modeIdx == 0 && omlxCLIReady(st)) || (modeIdx == 1 && st.Running))

			mygoui.Column().Style(style.Gap(6)).Children(func() {
				for _, rec := range stt.OMLXRecommendedModels() {
					item, meta := rec, omlxCardMeta(s.tr, lang, rec)
					isSelected := strings.EqualFold(activeModel, item.ID)
					modelInfo, foundModel := omlxFindModel(st, item.ID)
					installed := running && foundModel
					dlTask, hasDl := omlxDownloadForRepo(st, item.RepoID)
					downloading := hasDl && isActiveOMLXDownload(dlTask.Status)
					dlFailed := hasDl && strings.EqualFold(strings.TrimSpace(dlTask.Status), "failed") && !installed
					requesting := !downloading && !installed && strings.EqualFold(pendingRepo, item.RepoID)
					sizeTxt := item.SizeLabel
					if installed && modelInfo.SizeBytes > 0 {
						sizeTxt = formatOMLXByteSize(modelInfo.SizeBytes)
					}

					mygoui.Column().Style(omlxCardBox(installed && isSelected, 9, 12), style.Gap(4)).Children(func() {
						omlxRow(func() {
							omlxRow(func() {
								mygoui.Text(meta.Name).Style(style.FontSize(13), style.FontWeight(style.Semibold))
								statusBadge(meta.Badge, meta.Tone)
								if sizeTxt != "" {
									mygoui.Text(sizeTxt).Style(mutedTextStyle)
								}
							}, style.Gap(6), style.Wrap(true))
							switch {
							case installed && isSelected:
								statusBadge(t(s.tr, lang, "settings.omlx.modelInUse"), toneSuccess)
							case installed:
								mygoui.Button(t(s.tr, lang, "settings.omlx.useModel")).Label("Use " + item.ID).OnClick(func() { selectAndSaveModel(item.ID) })
							case downloading && dlTask.TaskID != "":
								cancelBtn := mygoui.Button(t(s.tr, lang, "settings.omlx.cancel")).Label("Cancel " + item.ID).Style(dangerButtonStyle).OnClick(func() {
									runModelAction("cancel:"+dlTask.TaskID, false, func(ep, ck string) error {
										return s.opts.OMLX.CancelDownload(s.ctx, ep, ck, dlTask.TaskID)
									}, t(s.tr, lang, "settings.omlx.downloadCancelled"), func() { pendingRepoSig.Set("") })
								})
								if actionBusy != "" || s.opts.OMLX == nil {
									cancelBtn.Disabled(true)
								}
							case requesting || downloading:
								statusBadge(t(s.tr, lang, "settings.omlx.startingDownload"), toneInfo)
							case dlFailed:
								retryBtn := mygoui.Button(t(s.tr, lang, "settings.omlx.retry")).Label("Retry " + item.ID).OnClick(func() { triggerRetryDownload(dlTask, item.RepoID, meta.Name) })
								if !canTriggerDownload || actionBusy != "" {
									retryBtn.Disabled(true)
								}
							default:
								dlBtn := mygoui.Button(t(s.tr, lang, "settings.omlx.download")).Label("Download " + item.ID).OnClick(func() { triggerDownload(item.RepoID, meta.Name) })
								if !canTriggerDownload {
									dlBtn.Disabled(true)
								}
							}
						}, style.Justify(style.SpaceBetween))

						mygoui.Text(meta.Spec).Style(mutedTextStyle)

						if requesting {
							mygoui.ProgressBar(0.02)
						} else if downloading {
							mygoui.ProgressBar(max(0.02, min(1.0, dlTask.Progress/100.0)))
							mygoui.Text(formatOMLXDownloadDetail(s.tr, lang, dlTask)).Style(mutedTextStyle)
						} else if dlFailed {
							errTxt := strings.TrimSpace(dlTask.Error)
							if errTxt == "" {
								errTxt = t(s.tr, lang, "settings.omlx.downloadFailed")
							}
							statusBadge(errTxt, toneDanger)
						}
					})
				}

				if otherModels := omlxDownloadedModels(st, true, activeModel); running && len(otherModels) > 0 {
					mygoui.Text(t(s.tr, lang, "settings.omlx.otherModels")).Style(smallLabelStyle)
					for _, m := range otherModels {
						model := m
						isSelected := strings.EqualFold(activeModel, model.ID)
						omlxRow(func() {
							omlxRow(func() {
								mygoui.Text(model.ID).Style(style.FontSize(12.5), style.FontWeight(style.Medium))
								if sz := formatOMLXByteSize(model.SizeBytes); sz != "" {
									mygoui.Text(sz).Style(mutedTextStyle)
								}
							}, style.Gap(6))
							if isSelected {
								statusBadge(t(s.tr, lang, "settings.omlx.modelInUse"), toneSuccess)
							} else {
								mygoui.Button(t(s.tr, lang, "settings.omlx.useModel")).Label("Use " + model.ID).OnClick(func() { selectAndSaveModel(model.ID) })
							}
						}, style.Justify(style.SpaceBetween), omlxCardBox(isSelected, 7, 12))
					}
				}
			})
		})

		// ======================== BLOCK 3: Bottom Bar + Collapsible Advanced Settings ========================
		if !compact {
			mygoui.Divider()

			omlxRow(func() {
				mygoui.Button(func() string {
					if advancedOpen.Get() {
						return t(s.tr, lang, "settings.omlx.advancedHide")
					}
					return t(s.tr, lang, "settings.omlx.advancedShow")
				}).Label(t(s.tr, lang, "settings.omlx.advancedLabel")).OnClick(func() { advancedOpen.Set(!advancedOpen.Peek()) })

				if sttTestMsg != nil && sttTestOk != nil {
					omlxRow(func() {
						mygoui.Show(func() bool { return sttTestMsg.Get() != "" }, func() {
							reactiveStatusBadge(sttTestMsg.Get, func() badgeTone {
								if sttTestOk.Get() {
									return toneSuccess
								}
								return toneDanger
							})
						})
						mygoui.Button(t(s.tr, lang, "onboarding.stt.testButton")).OnClick(testConnection)
					}, style.Wrap(true))
				}
			}, style.Justify(style.SpaceBetween), style.Wrap(true))

			mygoui.Show(advancedOpen, func() {
				mygoui.Column().Style(omlxSurfaceBox(12, 14), style.Gap(10)).Children(func() {
					// 1. Managed server lifecycle & configuration (managed mode only)
					mygoui.Show(func() bool { return modeIdxSig.Get() == 0 }, func() {
						mygoui.Column().Style(style.Gap(8)).Children(func() {
							mygoui.DynamicOn(func() string {
								st := getStatus()
								return fmt.Sprintf("%v|%s|%v|%d|%s|%s", st.Installed, st.CLIPath, st.ManagedRunning, st.ManagedPID, st.ManagedBaseURL, busyActionSig.Get())
							}, func(_ string) {
								st, busy := peekStatus(), busyActionSig.Peek() != ""
								omlxRow(func() {
									omlxRow(func() {
										mygoui.Text(t(s.tr, lang, "settings.omlx.managedSection")).Style(style.FontSize(12.5), style.FontWeight(style.Semibold))
										if st.ManagedBaseURL != "" {
											mygoui.Text(st.ManagedBaseURL).Style(mutedTextStyle)
										}
										if st.ManagedPID > 0 {
											statusBadge(t(s.tr, lang, "settings.omlx.managedPid", st.ManagedPID), toneNeutral)
										}
									}, style.Wrap(true))
									if omlxCLIReady(st) {
										omlxRow(func() {
											if st.ManagedRunning {
												rBtn := mygoui.Button(t(s.tr, lang, "settings.omlx.restartManaged")).Label(t(s.tr, lang, "settings.omlx.restartManaged")).OnClick(func() {
													userStopped = false
													runManagedOp("restarting", true, true, func() (stt.OMLXManagedConfig, error) {
														return s.opts.OMLX.RestartManagedServer(s.ctx)
													}, func(mc stt.OMLXManagedConfig) {
														applyManagedConfigToForm(mc)
														s.toast(t(s.tr, lang, "settings.omlx.serverRestarted"))
													})
												})
												sBtn := mygoui.Button(t(s.tr, lang, "settings.omlx.stopManaged")).Label(t(s.tr, lang, "settings.omlx.stopManaged")).Style(dangerButtonStyle).OnClick(func() {
													userStopped = true
													runManagedOp("stopping", false, true, func() (stt.OMLXManagedConfig, error) {
														return stt.OMLXManagedConfig{}, s.opts.OMLX.StopManagedServer(s.ctx)
													}, func(stt.OMLXManagedConfig) { s.toast(t(s.tr, lang, "settings.omlx.serverStopped")) })
												})
												if busy || s.opts.OMLX == nil {
													rBtn.Disabled(true)
													sBtn.Disabled(true)
												}
											} else {
												btn := mygoui.PrimaryButton(t(s.tr, lang, "settings.omlx.startManaged")).Label(t(s.tr, lang, "settings.omlx.startManaged")).OnClick(func() { startManaged(false) })
												if busy || s.opts.OMLX == nil {
													btn.Disabled(true)
												}
											}
										}, style.Gap(6))
									}
								}, style.Justify(style.SpaceBetween), style.Wrap(true))
							})

							omlxRow(func() {
								omlxRow(func() {
									mygoui.Text(t(s.tr, lang, "settings.omlx.managedPort")).Style(smallLabelStyle, style.Width(84))
									mygoui.TextInput(managedPortSig).Placeholder("18765").Label(t(s.tr, lang, "settings.omlx.managedPort")).Style(style.Grow(1))
								}, style.Grow(1))
								omlxRow(func() {
									mygoui.Text(t(s.tr, lang, "settings.omlx.managedIdleTimeout")).Style(smallLabelStyle, style.Width(96))
									mygoui.TextInput(managedIdleTimeoutSig).Placeholder("60").Label(t(s.tr, lang, "settings.omlx.managedIdleTimeout")).Style(style.Grow(1))
								}, style.Grow(1))
							}, style.Gap(10), style.Wrap(true))

							omlxFieldInput(t(s.tr, lang, "settings.omlx.managedModelDir"), 84, managedModelDirSig, "~/.omlx/models")

							omlxRow(func() {
								mygoui.Text(t(s.tr, lang, "settings.omlx.managedApiKey")).Style(smallLabelStyle, style.Width(84))
								mygoui.Box().Style(style.Padding(5, 10), style.Radius(6), style.BorderWidth(1), style.BorderColor(style.Palette.Border), style.Background(style.Palette.Background), style.Grow(1)).Children(func() {
									mygoui.Text(func() string {
										k := managedAPIKeySig.Get()
										if showManagedKeySig.Get() {
											if strings.TrimSpace(k) == "" {
												return "—"
											}
											return k
										}
										return maskOMLXKey(k)
									}).Style(style.FontSize(12))
								})
								mygoui.Button(func() string {
									if showManagedKeySig.Get() {
										return t(s.tr, lang, "settings.omlx.hideKey")
									}
									return t(s.tr, lang, "settings.omlx.showKey")
								}).Label("Toggle Managed API Key").OnClick(func() { showManagedKeySig.Set(!showManagedKeySig.Peek()) })
								mygoui.Button(t(s.tr, lang, "settings.omlx.copyKey")).Label("Copy Managed Key").OnClick(func() { s.copyText(managedAPIKeySig.Peek()) })
								mygoui.Button(t(s.tr, lang, "settings.omlx.regenerateKey")).Label("Reset Managed Key").Disabled(busyDisabled).OnClick(func() {
									if s.opts.OMLX == nil {
										return
									}
									runManagedUpdate(s.opts.OMLX.RegenerateManagedAPIKey, func(updated stt.OMLXManagedConfig, _ bool) {
										loadedManagedCfg.APIKey = updated.APIKey
										managedAPIKeySig.Set(updated.APIKey)
										s.toast(t(s.tr, lang, "settings.omlx.keyRegenerated"))
									})
								})
							}, style.Wrap(true))

							omlxFieldInput(t(s.tr, lang, "settings.omlx.managedHfEndpoint"), 84, managedHFEndpointSig, t(s.tr, lang, "settings.omlx.managedHfEndpointPlaceholder"))
							omlxFieldInput(t(s.tr, lang, "settings.omlx.managedHttpProxy"), 84, managedHTTPProxySig, t(s.tr, lang, "settings.omlx.managedHttpProxyPlaceholder"))
							settingSwitchRow(t(s.tr, lang, "settings.omlx.managedAutoStart"), "", managedAutoStartSig)

							omlxRow(func() {
								mygoui.PrimaryButton(func() string {
									if getStatus().ManagedRunning {
										return t(s.tr, lang, "settings.omlx.saveManagedConfigAndRestart")
									}
									return t(s.tr, lang, "settings.omlx.saveManagedConfig")
								}).Label("Save Managed Config").Disabled(busyDisabled).OnClick(saveManagedConfig)
								mygoui.Show(func() bool { return strings.TrimSpace(getStatus().ManagedLogPath) != "" }, func() {
									mygoui.Text(func() string { return t(s.tr, lang, "settings.omlx.managedLogPath", getStatus().ManagedLogPath) }).Style(mutedTextStyle)
								})
							}, style.Justify(style.SpaceBetween), style.Wrap(true))
							mygoui.Divider()
						})
					})

					// 2. Advanced model management (custom repo download + unload/delete downloaded models)
					mygoui.Column().Style(style.Gap(8)).Children(func() {
						mygoui.Text(t(s.tr, lang, "settings.omlx.modelsAdvancedSection")).Style(style.FontSize(12.5), style.FontWeight(style.Semibold))
						omlxRow(func() {
							mygoui.TextInput(customModelSig).Placeholder(t(s.tr, lang, "settings.omlx.customModelPlaceholder")).Label(t(s.tr, lang, "settings.omlx.customModelLabel")).Style(style.Grow(1))
							mygoui.Button(t(s.tr, lang, "settings.omlx.download")).Label("Download Custom Model").Disabled(func() bool {
								st, modeIdx := getStatus(), modeIdxSig.Get()
								busy, text := busyActionSig.Get() != "", strings.TrimSpace(customModelSig.Get())
								return s.opts.OMLX == nil || busy || text == "" || !((modeIdx == 0 && omlxCLIReady(st)) || (modeIdx == 1 && st.Running))
							}).OnClick(func() {
								if raw := strings.TrimSpace(customModelSig.Peek()); raw != "" {
									triggerDownload(repoForOMLXModel(raw), modelIDFromInput(raw))
								}
							})
						})

						mygoui.DynamicOn(func() string {
							st, modeIdx := getStatus(), modeIdxSig.Get()
							running := (modeIdx == 0 && st.ManagedRunning) || (modeIdx == 1 && st.Running)
							return fmt.Sprintf("%d|%v|%s|%s|%s|%s", modeIdx, running, omlxModelsFingerprint(st.AllModels), omlxModelsFingerprint(st.STTModels), omlxDownloadsFingerprint(st), modelActionBusySig.Get())
						}, func(_ string) {
							st, modeIdx, actionBusy := peekStatus(), modeIdxSig.Peek(), modelActionBusySig.Peek()
							running := (modeIdx == 0 && st.ManagedRunning) || (modeIdx == 1 && st.Running)

							mygoui.Column().Style(style.Gap(6)).Children(func() {
								for _, task := range omlxCustomDownloads(st) {
									dl, modelID := task, modelIDFromInput(task.RepoID)
									mygoui.Column().Style(style.Gap(4)).Children(func() {
										omlxRow(func() {
											mygoui.Text(dl.RepoID).Style(style.FontSize(12), style.FontWeight(style.Medium))
											if isActiveOMLXDownload(dl.Status) && dl.TaskID != "" {
												btn := mygoui.Button(t(s.tr, lang, "settings.omlx.cancel")).Label("Cancel " + modelID).Style(dangerButtonStyle).OnClick(func() {
													runModelAction("cancel:"+dl.TaskID, false, func(ep, ck string) error {
														return s.opts.OMLX.CancelDownload(s.ctx, ep, ck, dl.TaskID)
													}, t(s.tr, lang, "settings.omlx.downloadCancelled"), func() { pendingRepoSig.Set("") })
												})
												if actionBusy != "" || s.opts.OMLX == nil {
													btn.Disabled(true)
												}
											} else if !isActiveOMLXDownload(dl.Status) {
												btn := mygoui.Button(t(s.tr, lang, "settings.omlx.retry")).Label("Retry " + modelID).OnClick(func() { triggerRetryDownload(dl, dl.RepoID, modelID) })
												if !running || actionBusy != "" || s.opts.OMLX == nil {
													btn.Disabled(true)
												}
											}
										}, style.Justify(style.SpaceBetween))
										if isActiveOMLXDownload(dl.Status) {
											mygoui.ProgressBar(max(0.02, min(1.0, dl.Progress/100.0)))
											mygoui.Text(formatOMLXDownloadDetail(s.tr, lang, dl)).Style(mutedTextStyle)
										} else if strings.TrimSpace(dl.Error) != "" {
											statusBadge(dl.Error, toneDanger)
										}
									})
								}

								if running {
									for _, m := range omlxDownloadedModels(st, false, "") {
										model := m
										omlxRow(func() {
											omlxRow(func() {
												mygoui.Text(model.ID).Style(style.FontSize(12))
												if sz := formatOMLXByteSize(model.SizeBytes); sz != "" {
													mygoui.Text(sz).Style(mutedTextStyle)
												}
												if model.Loaded {
													statusBadge(t(s.tr, lang, "settings.omlx.modelLoaded"), toneSuccess)
												}
											}, style.Gap(6))
											omlxRow(func() {
												if model.Loaded {
													btn := mygoui.Button(t(s.tr, lang, "settings.omlx.unloadModel")).Label("Unload " + model.ID).OnClick(func() {
														runModelAction("unload:"+model.ID, false, func(ep, ck string) error {
															return s.opts.OMLX.UnloadModel(s.ctx, ep, ck, model.ID)
														}, t(s.tr, lang, "settings.omlx.modelUnloaded", model.ID), nil)
													})
													if actionBusy != "" || s.opts.OMLX == nil {
														btn.Disabled(true)
													}
												}
												btn := mygoui.Button(t(s.tr, lang, "settings.omlx.deleteModel")).Label("Delete " + model.ID).Style(dangerButtonStyle).OnClick(func() {
													runModelAction("delete:"+model.ID, true, func(ep, ck string) error {
														return s.opts.OMLX.DeleteModel(s.ctx, ep, ck, model.ID)
													}, t(s.tr, lang, "settings.omlx.modelDeleted", model.ID), nil)
												})
												if actionBusy != "" || s.opts.OMLX == nil {
													btn.Disabled(true)
												}
											}, style.Gap(6))
										}, style.Justify(style.SpaceBetween))
									}
								}
							})
						})
					})

					mygoui.Divider()

					// 3. Troubleshooting helper
					omlxRow(func() {
						mygoui.Button(t(s.tr, lang, "settings.omlx.copyAIInstallPrompt")).Label(t(s.tr, lang, "settings.omlx.copyAIInstallPrompt")).OnClick(copyAIPrompt)
					})
				})
			})
		}
	})
}
