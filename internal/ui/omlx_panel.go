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
	"github.com/ybbapp/mypeless/internal/agentcli"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/stt"
)

// renderOMLXRecommendationCallout renders a concise one-click banner on the Apple Speech card.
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

type omlxPanelViewMode int

const (
	omlxViewSpeechPicker omlxPanelViewMode = iota // Tab 0: pure model picker, zero server config
	omlxViewEngineCard                            // Tab 1: local AI engine, model repo, advanced settings
	omlxViewOnboarding                            // Onboarding compact panel
)

type omlxPanelController struct {
	s       *appState
	lang    domain.Language
	view    omlxPanelViewMode
	ctx     context.Context
	cancel  context.CancelFunc
	baseURL *mygoui.Signal[string]
	keyIn   *mygoui.Signal[string]
	hasKey  *mygoui.Signal[bool]
	testMsg *mygoui.Signal[string]
	testOk  *mygoui.Signal[bool]
	checkFn func(domain.STTProvider, string)

	modeIdxSig         *mygoui.Signal[int]
	statusSig          *mygoui.Signal[*stt.OMLXStatus]
	checkingSig        *mygoui.Signal[bool]
	busyActionSig      *mygoui.Signal[string]
	modelActionBusySig *mygoui.Signal[string]
	progressTextSig    *mygoui.Signal[string]
	progressPctSig     *mygoui.Signal[float64]
	pendingRepoSig     *mygoui.Signal[string]
	actionErrSig       *mygoui.Signal[string]
	startFailedSig     *mygoui.Signal[bool]
	pollingSig         *mygoui.Signal[bool]
	advancedOpen       *mygoui.Signal[bool]

	loadedManagedCfg      stt.OMLXManagedConfig
	managedFormLoaded     bool
	managedPortSig        *mygoui.Signal[string]
	managedModelDirSig    *mygoui.Signal[string]
	managedAPIKeySig      *mygoui.Signal[string]
	showManagedKeySig     *mygoui.Signal[bool]
	managedHFEndpointSig  *mygoui.Signal[string]
	managedHTTPProxySig   *mygoui.Signal[string]
	managedIdleTimeoutSig *mygoui.Signal[string]
	managedAutoStartSig   *mygoui.Signal[bool]
	customModelSig        *mygoui.Signal[string]
	agentRunSig           *mygoui.Signal[*agentcli.RunState]
	agentConsoleOpen      *mygoui.Signal[bool]
	agentDiffOpen         *mygoui.Signal[bool]

	lastExternalBaseURL string
}

func newOMLXPanelController(
	s *appState,
	lang domain.Language,
	view omlxPanelViewMode,
	baseURLSig, keyInput *mygoui.Signal[string],
	hasKey *mygoui.Signal[bool],
	testMsg *mygoui.Signal[string],
	testOk *mygoui.Signal[bool],
	checkKey func(domain.STTProvider, string),
) *omlxPanelController {
	panelCtx, panelCancel := context.WithCancel(s.ctx)
	mygoui.OnCleanup(panelCancel)

	initDraft := s.settingsDraft.Peek().STT
	initModeIdx, lastExtURL := 0, ""
	if effectiveOMLXMode(initDraft) == omlxModeExternal {
		initModeIdx = 1
		if initDraft.Provider == domain.STTOMLX || baseURLSig == nil {
			lastExtURL = strings.TrimSpace(initDraft.BaseURL)
		} else {
			lastExtURL = strings.TrimSpace(baseURLSig.Peek())
		}
	}

	initStatus := stt.OMLXStatus{SupportedPlatform: true}
	initRun := agentcli.RunState{Status: "idle"}
	if s.opts.AgentCLI != nil {
		initRun = s.opts.AgentCLI.RunState()
	}
	var loadedMC stt.OMLXManagedConfig
	if s.opts.OMLX != nil {
		loadedMC = s.opts.OMLX.ManagedConfig()
	}

	p := &omlxPanelController{
		s:                     s,
		lang:                  lang,
		view:                  view,
		ctx:                   panelCtx,
		cancel:                panelCancel,
		baseURL:               baseURLSig,
		keyIn:                 keyInput,
		hasKey:                hasKey,
		testMsg:               testMsg,
		testOk:                testOk,
		checkFn:               checkKey,
		modeIdxSig:            mygoui.NewSignal(initModeIdx),
		statusSig:             mygoui.NewSignal(&initStatus),
		checkingSig:           mygoui.NewSignal(s.opts.OMLX != nil),
		busyActionSig:         mygoui.NewSignal(""),
		modelActionBusySig:    mygoui.NewSignal(""),
		progressTextSig:       mygoui.NewSignal(""),
		progressPctSig:        mygoui.NewSignal(-1.0),
		pendingRepoSig:        mygoui.NewSignal(""),
		actionErrSig:          mygoui.NewSignal(s.omlxStartErr),
		startFailedSig:        mygoui.NewSignal(s.omlxStartFailed),
		pollingSig:            mygoui.NewSignal(false),
		advancedOpen:          mygoui.NewSignal(false),
		loadedManagedCfg:      loadedMC,
		managedFormLoaded:     omlxHasManagedConfig(loadedMC),
		managedPortSig:        mygoui.NewSignal(omlxFormatPort(loadedMC.Port)),
		managedModelDirSig:    mygoui.NewSignal(loadedMC.ModelDir),
		managedAPIKeySig:      mygoui.NewSignal(loadedMC.APIKey),
		showManagedKeySig:     mygoui.NewSignal(false),
		managedHFEndpointSig:  mygoui.NewSignal(loadedMC.HFEndpoint),
		managedHTTPProxySig:   mygoui.NewSignal(loadedMC.HTTPProxy),
		managedIdleTimeoutSig: mygoui.NewSignal(omlxFormatIdle(loadedMC)),
		managedAutoStartSig:   mygoui.NewSignal(loadedMC.AutoStart),
		customModelSig:        mygoui.NewSignal(""),
		agentRunSig:           mygoui.NewSignal(&initRun),
		agentConsoleOpen:      mygoui.NewSignal(true),
		agentDiffOpen:         mygoui.NewSignal(false),
		lastExternalBaseURL:   lastExtURL,
	}
	subscribeAgentRun(s, panelCtx, p.agentRunSig)

	watchChange(p.modeIdxSig.Get, func(idx int) {
		target := omlxModeManaged
		if idx == 1 {
			target = omlxModeExternal
		}
		if target != p.currentMode() {
			p.switchMode(target)
		}
	})

	if s.opts.OMLX != nil {
		p.fetchStatus()
	}
	return p
}

func (p *omlxPanelController) postUI(fn func()) {
	p.s.post(func() {
		if p.ctx.Err() == nil {
			fn()
		}
	})
}

func (p *omlxPanelController) getStatus() stt.OMLXStatus {
	if ptr := p.statusSig.Get(); ptr != nil {
		return *ptr
	}
	return stt.OMLXStatus{}
}

func (p *omlxPanelController) peekStatus() stt.OMLXStatus {
	if ptr := p.statusSig.Peek(); ptr != nil {
		return *ptr
	}
	return stt.OMLXStatus{}
}

func (p *omlxPanelController) setStatus(st stt.OMLXStatus) {
	cp := st
	p.statusSig.Set(&cp)
}

func (p *omlxPanelController) busyDisabled() bool {
	busy := p.busyActionSig.Get() != ""
	return p.s.opts.OMLX == nil || busy
}

func (p *omlxPanelController) clearTestStatus() {
	if p.testMsg != nil && p.testMsg.Peek() != "" {
		p.testMsg.Set("")
	}
}

func (p *omlxPanelController) currentMode() string {
	return effectiveOMLXMode(p.s.settingsDraft.Peek().STT)
}

func (p *omlxPanelController) currentExternalBaseURL() string {
	if p.baseURL != nil {
		return strings.TrimSpace(p.baseURL.Peek())
	}
	cfg := p.s.settingsDraft.Peek().STT
	if cfg.Provider == domain.STTOMLX {
		return strings.TrimSpace(cfg.BaseURL)
	}
	return ""
}

func (p *omlxPanelController) omlxCredKeyForDraft() string {
	cfg := p.s.settingsDraft.Peek().STT
	if cfg.Provider == domain.STTOMLX {
		return omlxCredKey(cfg)
	}
	return "stt.omlx"
}

func (p *omlxPanelController) applyManagedConfigToForm(mc stt.OMLXManagedConfig) {
	if !omlxHasManagedConfig(mc) {
		return
	}
	p.loadedManagedCfg, p.managedFormLoaded = mc, true
	for _, pair := range []struct {
		sig *mygoui.Signal[string]
		val string
	}{
		{p.managedPortSig, omlxFormatPort(mc.Port)}, {p.managedModelDirSig, mc.ModelDir},
		{p.managedAPIKeySig, mc.APIKey}, {p.managedHFEndpointSig, mc.HFEndpoint},
		{p.managedHTTPProxySig, mc.HTTPProxy}, {p.managedIdleTimeoutSig, omlxFormatIdle(mc)},
	} {
		if pair.sig.Peek() != pair.val {
			pair.sig.Set(pair.val)
		}
	}
	if p.managedAutoStartSig.Peek() != mc.AutoStart {
		p.managedAutoStartSig.Set(mc.AutoStart)
	}
}

func (p *omlxPanelController) detectNow(ctx context.Context, mode string) stt.OMLXStatus {
	detectURL := omlxActiveEndpoint(mode, p.currentExternalBaseURL(), p.peekStatus(), p.loadedManagedCfg.Port)
	if mode == omlxModeManaged && detectURL == "" {
		if mc := p.s.opts.OMLX.ManagedConfig(); mc.Port > 0 {
			detectURL = omlxManagedURLForPort(mc.Port)
		}
	}
	return p.s.opts.OMLX.Detect(ctx, detectURL, p.omlxCredKeyForDraft())
}

func (p *omlxPanelController) persistSettings(next domain.Settings, successToast string) {
	p.s.settingsDraft.Set(next)
	p.s.settingsDirty.Set(true)
	if p.view == omlxViewOnboarding || p.s.ctrl == nil {
		return
	}
	p.s.updateSettingsWithError(next, func() {
		if successToast != "" {
			p.s.toast(successToast)
		}
	}, nil)
}

func (p *omlxPanelController) selectAndSaveSTTModel(modelID string) {
	if modelID = strings.TrimSpace(modelID); modelID != "" {
		p.clearTestStatus()
		p.persistSettings(omlxNormalizeSettings(p.s.settingsDraft.Peek(), modelID), t(p.s.tr, p.lang, "settings.omlx.modelApplied", modelID))
	}
}

func (p *omlxPanelController) selectAndSavePolishModel(modelID string) {
	modelID = strings.TrimSpace(modelID)
	if modelID == "" {
		return
	}
	next := p.s.settingsDraft.Peek()
	next.LLM = domain.LLMConfig{
		Provider: "omlx",
		BaseURL:  "",
		Model:    modelID,
	}
	p.s.replaceSettingsDraft(next)
	p.s.settingsDirty.Set(true)
	toastMsg := t(p.s.tr, p.lang, "settings.omlx.polishModelApplied", modelID)
	if p.s.ctrl == nil {
		p.s.toast(toastMsg)
		return
	}
	p.s.updateSettingsWithError(next, func() {
		p.s.toast(toastMsg)
	}, nil)
}

func (p *omlxPanelController) runManagedOp(busyTag string, markStartErr, toastOnErr bool, fn func() (stt.OMLXManagedConfig, error), onOK func(stt.OMLXManagedConfig)) {
	if p.busyActionSig.Peek() != "" || p.s.opts.OMLX == nil {
		return
	}
	p.clearTestStatus()
	p.actionErrSig.Set("")
	p.startFailedSig.Set(false)
	p.s.omlxStartFailed = false
	p.s.omlxStartErr = ""
	p.busyActionSig.Set(busyTag)
	p.s.runAsync(func() {
		mc, err := fn()
		p.s.post(func() {
			if err != nil && markStartErr {
				p.s.omlxStartFailed = true
				p.s.omlxStartErr = err.Error()
			}
			if p.ctx.Err() != nil {
				return
			}
			p.busyActionSig.Set("")
			if err != nil {
				if markStartErr {
					p.startFailedSig.Set(true)
				}
				p.actionErrSig.Set(err.Error())
				if toastOnErr {
					p.s.toastError(err.Error())
				}
				return
			}
			if onOK != nil {
				onOK(mc)
			}
			p.fetchStatus()
		})
	})
}

func (p *omlxPanelController) runManagedUpdate(fn func() (stt.OMLXManagedConfig, error), onOK func(stt.OMLXManagedConfig, bool)) {
	wasRunning := p.peekStatus().ManagedRunning
	busyTag := "saving"
	if wasRunning {
		busyTag = "restarting"
	}
	p.runManagedOp(busyTag, false, true, func() (stt.OMLXManagedConfig, error) {
		updated, err := fn()
		if err == nil && wasRunning {
			restarted, rErr := p.s.opts.OMLX.RestartManagedServer(p.s.ctx)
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

func (p *omlxPanelController) startManaged(auto bool) {
	p.s.omlxUserStopped = false
	p.runManagedOp("starting", true, !auto, func() (stt.OMLXManagedConfig, error) {
		return p.s.opts.OMLX.StartManagedServer(p.s.ctx)
	}, func(mc stt.OMLXManagedConfig) {
		p.applyManagedConfigToForm(mc)
		cur := p.s.settingsDraft.Peek()
		if cur.STT.Provider == domain.STTOMLX || p.view != omlxViewEngineCard {
			next := omlxNormalizeSettings(cur, "")
			next.STT.OMLXMode, next.STT.BaseURL = omlxModeManaged, ""
			if p.baseURL != nil && p.baseURL.Peek() != "" {
				p.baseURL.Set("")
			}
			curSaved := p.s.snap.Peek().Settings.STT
			if !auto || curSaved.Provider != domain.STTOMLX || effectiveOMLXMode(curSaved) != omlxModeManaged || strings.TrimSpace(curSaved.BaseURL) != "" {
				toastMsg := ""
				if !auto {
					toastMsg = t(p.s.tr, p.lang, "settings.omlx.serverStarted")
				}
				p.persistSettings(next, toastMsg)
			} else {
				p.s.settingsDraft.Set(next)
			}
			return
		}
		// Engine-only start when STT provider is not oMLX.
		cur.STT.OMLXMode = omlxModeManaged
		if !auto {
			p.persistSettings(cur, t(p.s.tr, p.lang, "settings.omlx.serverStarted"))
		} else {
			p.s.settingsDraft.Set(cur)
		}
	})
}

func (p *omlxPanelController) fetchStatus() {
	if p.s.opts.OMLX == nil {
		return
	}
	mode := p.currentMode()
	p.s.runAsync(func() {
		st := p.detectNow(p.s.ctx, mode)
		p.postUI(func() {
			p.setStatus(st)
			p.checkingSig.Set(false)
			if !p.advancedOpen.Peek() || !p.managedFormLoaded {
				p.applyManagedConfigToForm(st.ManagedConfig)
			}
			curMode := p.currentMode()
			if curMode == omlxModeManaged && omlxCLIReady(st) && !st.ManagedRunning && !st.SystemOMLXDetected && !p.s.omlxUserStopped && !p.s.omlxAutoStartAttempted && p.busyActionSig.Peek() == "" {
				p.s.omlxAutoStartAttempted = true
				p.startManaged(true)
				return
			}
			if st.ManagedRunning {
				p.startFailedSig.Set(false)
				p.s.omlxStartFailed = false
				p.s.omlxStartErr = ""
			} else if p.s.omlxStartFailed {
				p.startFailedSig.Set(true)
				if p.actionErrSig.Peek() == "" && p.s.omlxStartErr != "" {
					p.actionErrSig.Set(p.s.omlxStartErr)
				}
			}
			running := omlxIsModeRunning(curMode, st)
			if pending := p.pendingRepoSig.Peek(); pending != "" {
				if _, ok := omlxDownloadForRepo(st, pending); ok || !running {
					p.pendingRepoSig.Set("")
				}
			}
			if running && hasAnyActiveOMLXDownload(st) {
				p.startPollDownloads()
			}
		})
	})
}

func (p *omlxPanelController) refreshStatus() {
	p.clearTestStatus()
	if p.s.opts.OMLX == nil {
		p.checkingSig.Set(false)
		return
	}
	p.checkingSig.Set(true)
	p.fetchStatus()
}

func (p *omlxPanelController) startPollDownloads() {
	if p.pollingSig.Peek() || p.s.opts.OMLX == nil {
		return
	}
	p.pollingSig.Set(true)
	p.s.runAsync(func() {
		defer p.postUI(func() { p.pollingSig.Set(false) })
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-p.ctx.Done():
				return
			case <-ticker.C:
				if p.view == omlxViewSpeechPicker && p.s.settingsDraft.Peek().STT.Provider != domain.STTOMLX {
					return
				}
				mode := p.currentMode()
				st := p.detectNow(p.ctx, mode)
				if p.ctx.Err() != nil {
					return
				}
				p.postUI(func() {
					p.setStatus(st)
					if pending := p.pendingRepoSig.Peek(); pending != "" {
						if _, ok := omlxDownloadForRepo(st, pending); ok {
							p.pendingRepoSig.Set("")
						}
					}
				})
				if !omlxIsModeRunning(mode, st) || (!hasAnyActiveOMLXDownload(st) && p.pendingRepoSig.Peek() == "") {
					return
				}
			}
		}
	})
}

func (p *omlxPanelController) switchMode(targetMode string) {
	p.clearTestStatus()
	p.actionErrSig.Set("")
	p.startFailedSig.Set(false)
	p.s.omlxStartFailed = false
	p.s.omlxStartErr = ""
	nextIdx, nextURL := 0, ""
	if targetMode == omlxModeManaged {
		p.s.omlxUserStopped, p.s.omlxAutoStartAttempted = false, false
		if p.baseURL != nil && strings.TrimSpace(p.baseURL.Peek()) != "" {
			p.lastExternalBaseURL = strings.TrimSpace(p.baseURL.Peek())
		}
	} else {
		nextIdx, nextURL = 1, p.lastExternalBaseURL
	}
	p.s.settingsDraft.Update(func(c domain.Settings) domain.Settings {
		c.STT.OMLXMode = targetMode
		if c.STT.Provider == domain.STTOMLX || p.view != omlxViewEngineCard {
			c.STT.Provider = domain.STTOMLX
			c.STT.BaseURL = nextURL
			c.STT.CredentialKey = omlxCredKey(c.STT)
		}
		return c
	})
	if p.baseURL != nil && p.baseURL.Peek() != nextURL {
		p.baseURL.Set(nextURL)
	}
	if p.modeIdxSig.Peek() != nextIdx {
		p.modeIdxSig.Set(nextIdx)
	}
	p.s.settingsDirty.Set(true)
	p.refreshStatus()
}

func (p *omlxPanelController) importSystemConfig(switchAndSave bool) {
	if p.s.opts.OMLX == nil || p.busyActionSig.Peek() != "" {
		return
	}
	p.clearTestStatus()
	p.actionErrSig.Set("")
	p.busyActionSig.Set("importing")
	p.s.runAsync(func() {
		baseURL, apiKey, err := p.s.opts.OMLX.ImportSystemOMLX(p.s.ctx)
		var credErr error
		if err == nil && strings.TrimSpace(apiKey) != "" && p.s.ctrl != nil {
			credErr = p.s.ctrl.SetCredential(p.s.ctx, "stt.omlx", []byte(strings.TrimSpace(apiKey)))
		}
		p.postUI(func() {
			p.busyActionSig.Set("")
			if err != nil {
				p.actionErrSig.Set(err.Error())
				p.s.toastError(t(p.s.tr, p.lang, "settings.omlx.importSystemFailed", err.Error()))
				return
			}
			if credErr != nil {
				p.s.toastError(t(p.s.tr, p.lang, "settings.credentialSaveFailed", credErr.Error()))
			} else if key := strings.TrimSpace(apiKey); key != "" {
				if p.s.ctrl != nil {
					if p.hasKey != nil {
						p.hasKey.Set(true)
					}
					if p.keyIn != nil {
						p.keyIn.Set("")
					}
				} else if p.keyIn != nil {
					p.keyIn.Set(key)
				}
			}
			baseURL = strings.TrimSpace(baseURL)
			p.lastExternalBaseURL = baseURL
			next := p.s.settingsDraft.Peek()
			next.STT.OMLXMode = omlxModeExternal
			if next.STT.Provider == domain.STTOMLX || p.view != omlxViewEngineCard {
				next.STT.Provider = domain.STTOMLX
				next.STT.BaseURL = baseURL
				next.STT.CredentialKey = omlxCredKey(next.STT)
				next = omlxNormalizeSettings(next, "")
			}
			p.s.settingsDraft.Set(next)
			if p.baseURL != nil && p.baseURL.Peek() != baseURL {
				p.baseURL.Set(baseURL)
			}
			if p.modeIdxSig.Peek() != 1 {
				p.modeIdxSig.Set(1)
			}
			if switchAndSave {
				p.persistSettings(next, t(p.s.tr, p.lang, "settings.omlx.importedSystemToast"))
			} else {
				p.s.settingsDirty.Set(true)
				p.s.toast(t(p.s.tr, p.lang, "settings.omlx.importedSystemToast"))
			}
			p.refreshStatus()
		})
	})
}

func (p *omlxPanelController) runModelAction(tag string, clearTest bool, fn func(endpoint, credKey string) error, okToast string, onOK func()) {
	if p.s.opts.OMLX == nil || p.modelActionBusySig.Peek() != "" {
		return
	}
	endpoint := omlxActiveEndpoint(p.currentMode(), p.currentExternalBaseURL(), p.peekStatus(), p.loadedManagedCfg.Port)
	credKey := p.omlxCredKeyForDraft()
	p.actionErrSig.Set("")
	if clearTest {
		p.clearTestStatus()
	}
	p.modelActionBusySig.Set(tag)
	p.s.runAsync(func() {
		err := fn(endpoint, credKey)
		p.postUI(func() {
			p.modelActionBusySig.Set("")
			if err != nil {
				p.actionErrSig.Set(err.Error())
				p.s.toastError(err.Error())
				return
			}
			if onOK != nil {
				onOK()
			}
			if okToast != "" {
				p.s.toast(okToast)
			}
			p.fetchStatus()
		})
	})
}

func (p *omlxPanelController) triggerDownload(repoID, displayName string) {
	if p.s.opts.OMLX == nil {
		return
	}
	mode, st := p.currentMode(), p.peekStatus()
	needAutoStart := mode == omlxModeManaged && !st.ManagedRunning
	if (needAutoStart && !omlxCLIReady(st)) || (!needAutoStart && !omlxIsModeRunning(mode, st)) {
		return
	}
	p.actionErrSig.Set("")
	p.startFailedSig.Set(false)
	p.clearTestStatus()
	p.pendingRepoSig.Set(repoID)
	credKey := p.omlxCredKeyForDraft()
	endpoint := omlxActiveEndpoint(mode, p.currentExternalBaseURL(), st, p.loadedManagedCfg.Port)
	if needAutoStart {
		p.s.omlxUserStopped = false
		p.busyActionSig.Set("starting")
	}
	p.s.runAsync(func() {
		var startedMC stt.OMLXManagedConfig
		if needAutoStart {
			mc, err := p.s.opts.OMLX.StartManagedServer(p.s.ctx)
			if err != nil {
				p.postUI(func() {
					p.busyActionSig.Set("")
					p.pendingRepoSig.Set("")
					p.startFailedSig.Set(true)
					p.actionErrSig.Set(err.Error())
					p.s.toastError(err.Error())
				})
				return
			}
			startedMC = mc
			if u := omlxManagedURLForPort(mc.Port); u != "" {
				endpoint = u
			}
		}
		err := p.s.opts.OMLX.DownloadModel(p.s.ctx, endpoint, credKey, repoID)
		p.postUI(func() {
			if needAutoStart {
				p.busyActionSig.Set("")
				p.applyManagedConfigToForm(startedMC)
				cur := p.s.settingsDraft.Peek()
				if cur.STT.Provider == domain.STTOMLX || p.view != omlxViewEngineCard {
					next := omlxNormalizeSettings(cur, "")
					next.STT.OMLXMode, next.STT.BaseURL = omlxModeManaged, ""
					p.s.settingsDraft.Set(next)
				}
			}
			if err != nil {
				p.pendingRepoSig.Set("")
				p.actionErrSig.Set(err.Error())
				p.s.toastError(err.Error())
				return
			}
			p.s.toast(t(p.s.tr, p.lang, "settings.omlx.downloadStarted", displayName))
			p.fetchStatus()
			p.startPollDownloads()
		})
	})
}

func (p *omlxPanelController) triggerRetryDownload(task stt.OMLXDownloadTask, repoID, displayName string) {
	mode, st := p.currentMode(), p.peekStatus()
	if strings.TrimSpace(task.TaskID) == "" || (mode == omlxModeManaged && !st.ManagedRunning) {
		p.triggerDownload(repoID, displayName)
		return
	}
	if !omlxIsModeRunning(mode, st) {
		return
	}
	p.pendingRepoSig.Set(repoID)
	p.runModelAction("retry:"+task.TaskID, true, func(ep, ck string) error {
		err := p.s.opts.OMLX.RetryDownload(p.s.ctx, ep, ck, task.TaskID)
		if err != nil {
			p.postUI(func() { p.pendingRepoSig.Set("") })
		}
		return err
	}, t(p.s.tr, p.lang, "settings.omlx.downloadStarted", displayName), p.startPollDownloads)
}

func (p *omlxPanelController) installSystemAndStart() {
	if p.busyActionSig.Peek() != "" || p.s.opts.OMLX == nil {
		return
	}
	p.s.omlxUserStopped, p.s.omlxAutoStartAttempted = false, true
	p.clearTestStatus()
	p.actionErrSig.Set("")
	p.startFailedSig.Set(false)
	p.busyActionSig.Set("installing")
	p.progressPctSig.Set(2)
	p.progressTextSig.Set(t(p.s.tr, p.lang, "settings.omlx.installing"))
	p.s.runAsync(func() {
		err := p.s.opts.OMLX.InstallSystemOMLX(p.s.ctx, func(pr stt.OMLXProgress) {
			p.postUI(func() {
				if pr.Detail != "" {
					p.progressTextSig.Set(pr.Detail)
				}
				if pr.Percent >= 0 {
					p.progressPctSig.Set(pr.Percent)
				}
			})
		})
		var mc stt.OMLXManagedConfig
		if err == nil {
			p.postUI(func() {
				p.progressTextSig.Set(t(p.s.tr, p.lang, "settings.omlx.startingServer"))
				p.progressPctSig.Set(92)
			})
			mc, err = p.s.opts.OMLX.StartManagedServer(p.s.ctx)
		}
		p.postUI(func() {
			p.busyActionSig.Set("")
			p.progressTextSig.Set("")
			p.progressPctSig.Set(-1)
			if err != nil {
				p.startFailedSig.Set(true)
				p.actionErrSig.Set(err.Error())
				p.s.toastError(t(p.s.tr, p.lang, "settings.omlx.installFailed", err.Error()))
				return
			}
			p.applyManagedConfigToForm(mc)
			cur := p.s.settingsDraft.Peek()
			if cur.STT.Provider == domain.STTOMLX || p.view != omlxViewEngineCard {
				next := omlxNormalizeSettings(cur, "")
				next.STT.OMLXMode, next.STT.BaseURL = omlxModeManaged, ""
				p.persistSettings(next, t(p.s.tr, p.lang, "settings.omlx.installSuccess"))
			} else {
				cur.STT.OMLXMode = omlxModeManaged
				p.persistSettings(cur, t(p.s.tr, p.lang, "settings.omlx.installSuccess"))
			}
			p.fetchStatus()
		})
	})
}

func (p *omlxPanelController) saveManagedConfig() {
	fail := func(key string) { msg := t(p.s.tr, p.lang, key); p.actionErrSig.Set(msg); p.s.toastError(msg) }
	port, err := strconv.Atoi(strings.TrimSpace(p.managedPortSig.Peek()))
	if err != nil || port < 1 || port > 65535 {
		fail("settings.omlx.managedPortInvalid")
		return
	}
	idleTimeout, err := strconv.Atoi(strings.TrimSpace(p.managedIdleTimeoutSig.Peek()))
	if err != nil || idleTimeout < 0 {
		fail("settings.omlx.managedIdleTimeoutInvalid")
		return
	}
	modelDir := expandHomeDir(p.managedModelDirSig.Peek())
	if modelDir == "" || !filepath.IsAbs(modelDir) {
		fail("settings.omlx.managedModelDirInvalid")
		return
	}
	apiKey := strings.TrimSpace(p.managedAPIKeySig.Peek())
	if apiKey == "" {
		apiKey = strings.TrimSpace(p.loadedManagedCfg.APIKey)
	}
	cfgToSave := stt.OMLXManagedConfig{
		Port: port, APIKey: apiKey, ModelDir: modelDir,
		HFEndpoint: strings.TrimSpace(p.managedHFEndpointSig.Peek()), HTTPProxy: strings.TrimSpace(p.managedHTTPProxySig.Peek()),
		IdleTimeoutSeconds: idleTimeout, AutoStart: p.managedAutoStartSig.Peek(),
	}
	p.runManagedUpdate(func() (stt.OMLXManagedConfig, error) {
		if cfgToSave.APIKey == "" {
			cfgToSave.APIKey = p.s.opts.OMLX.ManagedConfig().APIKey
		}
		return p.s.opts.OMLX.SaveManagedConfig(cfgToSave)
	}, func(saved stt.OMLXManagedConfig, restarted bool) {
		p.applyManagedConfigToForm(saved)
		st := p.peekStatus()
		st.ManagedConfig = saved
		if u := omlxManagedURLForPort(saved.Port); u != "" {
			st.ManagedBaseURL = u
		}
		p.setStatus(st)
		if restarted {
			p.s.toast(t(p.s.tr, p.lang, "settings.omlx.managedConfigSavedRestarted"))
		} else {
			p.s.toast(t(p.s.tr, p.lang, "settings.omlx.managedConfigSaved"))
		}
	})
}

func (p *omlxPanelController) testConnection() {
	if p.s.ctrl == nil || p.testMsg == nil || p.testOk == nil {
		return
	}
	draft := p.s.settingsDraft.Peek()
	mode := p.currentMode()
	cfg := omlxNormalizeSettings(draft, "").STT
	cfg.OMLXMode = mode
	if mode == omlxModeExternal {
		cfg.BaseURL = p.currentExternalBaseURL()
	} else {
		cfg.BaseURL = ""
	}
	p.testMsg.Set(t(p.s.tr, p.lang, "settings.healthChecking"))
	runTest := func() {
		p.s.runAsync(func() {
			err := p.s.ctrl.TestSTTConnection(context.Background(), cfg)
			p.postUI(func() {
				if err != nil {
					p.testOk.Set(false)
					if errors.Is(err, domain.ErrEndpointApprovalRequired) {
						p.testMsg.Set(t(p.s.tr, p.lang, "settings.omlx.saveBeforeTestHint"))
					} else {
						p.testMsg.Set(formatConnectionError(t(p.s.tr, p.lang, "settings.connectionFailed"), err))
					}
					return
				}
				p.testOk.Set(true)
				p.testMsg.Set(t(p.s.tr, p.lang, "settings.connectionSuccess"))
			})
		})
	}
	if cfg.OMLXMode == omlxModeExternal && p.s.settingsDirty.Peek() && isNonLoopbackURL(cfg.BaseURL) && draft.STT.Provider == domain.STTOMLX {
		draft.STT = cfg
		p.s.updateSettingsWithError(draft, runTest, func() {
			if p.ctx.Err() == nil {
				p.testOk.Set(false)
				p.testMsg.Set(t(p.s.tr, p.lang, "settings.omlx.saveBeforeTestHint"))
			}
		})
		return
	}
	runTest()
}

func (p *omlxPanelController) saveExternalKey() {
	if p.keyIn == nil || p.hasKey == nil || p.s.ctrl == nil {
		return
	}
	val := p.keyIn.Peek()
	if val == "" {
		return
	}
	key := p.omlxCredKeyForDraft()
	p.clearTestStatus()
	p.s.runAsync(func() {
		err := p.s.ctrl.SetCredential(p.s.ctx, key, []byte(val))
		p.postUI(func() {
			if err != nil {
				p.s.toastError(t(p.s.tr, p.lang, "settings.credentialSaveFailed", err.Error()))
				return
			}
			p.keyIn.Set("")
			p.hasKey.Set(true)
			p.s.toast(t(p.s.tr, p.lang, "settings.credentialSaved"))
			p.refreshStatus()
		})
	})
}

func (p *omlxPanelController) clearExternalKey() {
	if p.hasKey == nil || p.s.ctrl == nil {
		return
	}
	key := p.omlxCredKeyForDraft()
	p.clearTestStatus()
	p.s.runAsync(func() {
		if err := p.s.ctrl.DeleteCredential(p.s.ctx, key); err == nil {
			p.postUI(func() {
				p.hasKey.Set(false)
				if p.checkFn != nil {
					p.checkFn(domain.STTOMLX, key)
				}
				p.refreshStatus()
			})
		}
	})
}

func (p *omlxPanelController) aiSetupPrompt() string {
	modelID := strings.TrimSpace(p.s.settingsDraft.Peek().STT.Model)
	if modelID == "" {
		modelID = sttDefaultModel(domain.STTOMLX)
	}
	return stt.OMLXAISetupPrompt(p.lang, modelID, repoForOMLXModel(modelID))
}

func (p *omlxPanelController) copyAIPrompt() {
	p.s.writeClipboard(p.aiSetupPrompt())
	p.s.toast(t(p.s.tr, p.lang, "settings.omlx.aiPromptCopied"))
}

func (p *omlxPanelController) launchAgentTroubleshoot() {
	p.s.launchAgentOrFallback(p.lang, agentcli.LaunchRequest{
		Title:  t(p.s.tr, p.lang, "settings.omlx.agentTroubleshootTitle"),
		Prompt: p.aiSetupPrompt(),
		Source: agentcli.SourceTroubleshoot,
	}, false)
}

func (p *omlxPanelController) renderSpeechModelList() {
	mygoui.DynamicOn(func() string {
		st, modeIdx := p.getStatus(), p.modeIdxSig.Get()
		running := (modeIdx == 0 && st.ManagedRunning) || (modeIdx == 1 && st.Running)
		return fmt.Sprintf("%d|%s|%v|%v|%s|%s|%s|%s|%s|%s",
			modeIdx, p.s.settingsDraft.Get().STT.Model, running, omlxCLIReady(st), p.busyActionSig.Get(),
			omlxModelsFingerprint(st.AllModels), omlxModelsFingerprint(st.STTModels), omlxDownloadsFingerprint(st),
			p.pendingRepoSig.Get(), p.modelActionBusySig.Get())
	}, func(_ string) {
		st, modeIdx := p.peekStatus(), p.modeIdxSig.Peek()
		running := (modeIdx == 0 && st.ManagedRunning) || (modeIdx == 1 && st.Running)
		activeModel := strings.TrimSpace(p.s.settingsDraft.Peek().STT.Model)
		if activeModel == "" {
			activeModel = sttDefaultModel(domain.STTOMLX)
		}
		pendingRepo, actionBusy := p.pendingRepoSig.Peek(), p.modelActionBusySig.Peek()
		canTriggerDownload := p.s.opts.OMLX != nil && p.busyActionSig.Peek() == "" && ((modeIdx == 0 && omlxCLIReady(st)) || (modeIdx == 1 && st.Running))

		mygoui.Column().Style(style.Gap(6)).Children(func() {
			for _, rec := range stt.OMLXRecommendedModels() {
				item, meta := rec, omlxCardMeta(p.s.tr, p.lang, rec)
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

				cardAttrs := []style.Attr{omlxCardBox(installed && isSelected, 9, 12), style.Gap(4)}
				if installed && !isSelected {
					cardAttrs = append(cardAttrs, style.Cursor(style.CursorPointer), style.Hover(style.Background(style.Palette.SurfaceHover)))
				}
				card := mygoui.Column().Style(cardAttrs...)
				if installed {
					card.Label(meta.Name).AccessSelected(isSelected).OnClick(func() {
						if !isSelected {
							p.selectAndSaveSTTModel(item.ID)
						}
					})
				}
				card.Children(func() {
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
							statusBadge(t(p.s.tr, p.lang, "settings.omlx.modelInUse"), toneSuccess)
						case installed:
							// Whole row/card is clickable to select; no extra action button.
						case downloading && dlTask.TaskID != "":
							cancelBtn := mygoui.Button(t(p.s.tr, p.lang, "settings.omlx.cancel")).Label("Cancel " + item.ID).Style(dangerButtonStyle).OnClick(func() {
								p.runModelAction("cancel:"+dlTask.TaskID, false, func(ep, ck string) error {
									return p.s.opts.OMLX.CancelDownload(p.s.ctx, ep, ck, dlTask.TaskID)
								}, t(p.s.tr, p.lang, "settings.omlx.downloadCancelled"), func() { p.pendingRepoSig.Set("") })
							})
							if actionBusy != "" || p.s.opts.OMLX == nil {
								cancelBtn.Disabled(true)
							}
						case requesting || downloading:
							statusBadge(t(p.s.tr, p.lang, "settings.omlx.startingDownload"), toneInfo)
						case dlFailed:
							retryBtn := mygoui.Button(t(p.s.tr, p.lang, "settings.omlx.retry")).Label("Retry " + item.ID).OnClick(func() { p.triggerRetryDownload(dlTask, item.RepoID, meta.Name) })
							if !canTriggerDownload || actionBusy != "" {
								retryBtn.Disabled(true)
							}
						default:
							dlBtn := mygoui.Button(t(p.s.tr, p.lang, "settings.omlx.download")).Label("Download " + item.ID).OnClick(func() { p.triggerDownload(item.RepoID, meta.Name) })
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
						mygoui.Text(formatOMLXDownloadDetail(p.s.tr, p.lang, dlTask)).Style(mutedTextStyle)
					} else if dlFailed {
						errTxt := strings.TrimSpace(dlTask.Error)
						if errTxt == "" {
							errTxt = t(p.s.tr, p.lang, "settings.omlx.downloadFailed")
						}
						statusBadge(errTxt, toneDanger)
					}
				})
			}

			if otherModels := omlxDownloadedModels(st, true, activeModel); running && len(otherModels) > 0 {
				mygoui.Text(t(p.s.tr, p.lang, "settings.omlx.otherModels")).Style(smallLabelStyle)
				for _, m := range otherModels {
					model := m
					isSelected := strings.EqualFold(activeModel, model.ID)
					rowAttrs := []style.Attr{
						style.Direction(style.Horizontal),
						style.Align(style.Center),
						style.Gap(8),
						style.Justify(style.SpaceBetween),
						omlxCardBox(isSelected, 7, 12),
					}
					if !isSelected {
						rowAttrs = append(rowAttrs, style.Cursor(style.CursorPointer), style.Hover(style.Background(style.Palette.SurfaceHover)))
					}
					mygoui.Row().
						Label(model.ID).
						AccessSelected(isSelected).
						Style(rowAttrs...).
						OnClick(func() {
							if !isSelected {
								p.selectAndSaveSTTModel(model.ID)
							}
						}).
						Children(func() {
							omlxRow(func() {
								mygoui.Text(model.ID).Style(style.FontSize(12.5), style.FontWeight(style.Medium))
								if sz := formatOMLXByteSize(model.SizeBytes); sz != "" {
									mygoui.Text(sz).Style(mutedTextStyle)
								}
							}, style.Gap(6))
							if isSelected {
								statusBadge(t(p.s.tr, p.lang, "settings.omlx.modelInUse"), toneSuccess)
							}
						})
				}
			}
		})
	})
}

func (p *omlxPanelController) renderContextualStrips(showExternalKey bool) {
	// Contextual strip A: Install card (managed mode & dependency not installed)
	mygoui.Show(func() bool {
		st := p.getStatus()
		return p.modeIdxSig.Get() == 0 && st.SupportedPlatform && !omlxCLIReady(st) && (!p.checkingSig.Get() || p.busyActionSig.Get() == "installing")
	}, func() {
		mygoui.Column().Style(omlxSurfaceBox(10, 12), style.Gap(8)).Children(func() {
			mygoui.Text(t(p.s.tr, p.lang, "settings.omlx.installTitle")).Style(style.FontSize(13), style.FontWeight(style.Semibold))
			mygoui.Text(t(p.s.tr, p.lang, "settings.omlx.installHint")).Style(mutedTextStyle)
			omlxRow(func() {
				mygoui.PrimaryButton(t(p.s.tr, p.lang, "settings.omlx.installButton")).Label(t(p.s.tr, p.lang, "settings.omlx.installButton")).
					Disabled(p.busyDisabled).OnClick(p.installSystemAndStart)
				mygoui.Button(t(p.s.tr, p.lang, "settings.omlx.learnMoreButton")).Label(t(p.s.tr, p.lang, "settings.omlx.learnMoreButton")).
					OnClick(func() { openOMLXLearnMoreURL(p.s) })
			}, style.Wrap(true))
			mygoui.Show(func() bool { return p.progressTextSig.Get() != "" }, func() {
				mygoui.Column().Style(style.Gap(4)).Children(func() {
					mygoui.DynamicOn(func() int { return int(p.progressPctSig.Get()) }, func(pct int) {
						if pct >= 0 {
							mygoui.ProgressBar(float64(min(100, pct)) / 100.0)
						}
					})
					mygoui.Text(p.progressTextSig.Get).Style(mutedTextStyle)
				})
			})
		})
	})

	// Contextual strip B: Existing system oMLX reuse bar
	mygoui.Show(func() bool {
		st := p.getStatus()
		return p.modeIdxSig.Get() == 0 && !st.ManagedRunning && st.SystemOMLXDetected
	}, func() {
		omlxRow(func() {
			mygoui.Text(func() string {
				return t(p.s.tr, p.lang, "settings.omlx.systemDetected", omlxShortAddr(p.getStatus().SystemOMLXBaseURL, 8000))
			}).Style(style.FontSize(12.5), style.FontWeight(style.Medium))
			mygoui.PrimaryButton(t(p.s.tr, p.lang, "settings.omlx.reuseButton")).Label(t(p.s.tr, p.lang, "settings.omlx.reuseButton")).
				Disabled(p.busyDisabled).OnClick(func() { p.importSystemConfig(true) })
		}, style.Justify(style.SpaceBetween), omlxAccentBox(8, 12))
	})

	// Contextual strip C: External mode compact 2-row form
	mygoui.Show(func() bool { return p.modeIdxSig.Get() == 1 }, func() {
		mygoui.Column().Style(style.Gap(8)).Children(func() {
			if p.baseURL != nil {
				omlxRow(func() {
					mygoui.Text(t(p.s.tr, p.lang, "settings.omlx.addressLabel")).Style(smallLabelStyle, style.Width(44))
					mygoui.TextInput(p.baseURL).Placeholder(t(p.s.tr, p.lang, "settings.omlx.addressPlaceholder")).Label("STT " + t(p.s.tr, p.lang, "settings.baseUrl")).Style(style.Grow(1))
					if p.s.opts.OMLX != nil {
						mygoui.Show(func() bool { st := p.getStatus(); return st.SystemOMLXDetected || st.SystemOMLXHasKey }, func() {
							mygoui.Button(t(p.s.tr, p.lang, "settings.omlx.importSystemButton")).Label(t(p.s.tr, p.lang, "settings.omlx.importSystemButton")).
								Disabled(p.busyDisabled).OnClick(func() { p.importSystemConfig(false) })
						})
					}
				})
			}
			if showExternalKey && p.keyIn != nil && p.hasKey != nil {
				omlxRow(func() {
					mygoui.Text(t(p.s.tr, p.lang, "settings.omlx.apiKeyLabel")).Style(smallLabelStyle, style.Width(44))
					mygoui.TextInput(p.keyIn).Password(true).Placeholder(t(p.s.tr, p.lang, "settings.omlx.apiKeyPlaceholder")).Label("STT " + t(p.s.tr, p.lang, "settings.apiKey")).Style(style.Grow(1))
					mygoui.Button(t(p.s.tr, p.lang, "settings.omlx.saveKey")).Label("Save STT Key").OnClick(p.saveExternalKey)
					mygoui.Show(p.hasKey, func() {
						mygoui.Button(t(p.s.tr, p.lang, "settings.omlx.clearKey")).Label("Remove STT Key").Style(dangerButtonStyle).OnClick(p.clearExternalKey)
					})
				})
			}
			mygoui.Show(func() bool { return p.getStatus().PortConflict }, func() {
				statusBadge(t(p.s.tr, p.lang, "settings.omlx.portConflictBadge"), toneWarning)
			})
		})
	})

	mygoui.Show(func() bool { return p.actionErrSig.Get() != "" }, func() {
		reactiveStatusBadge(p.actionErrSig.Get, func() badgeTone { return toneDanger })
	})
}

// renderOMLXSpeechPicker renders Tab 0's ultra-clean oMLX speech model picker:
// zero server ports/keys/proxies/advanced forms — just status + link to AI Config + flat model cards.
func renderOMLXSpeechPicker(s *appState, lang domain.Language) {
	p := newOMLXPanelController(s, lang, omlxViewSpeechPicker, nil, nil, nil, nil, nil, nil)

	langOpts := omlxLanguageOptions(s.tr, lang)
	langSel := mygoui.NewSignal(labelForOption(langOpts, s.settingsDraft.Peek().STT.Language))
	watchChange(langSel.Get, func(lbl string) {
		if val, ok := valueForOption(langOpts, lbl); ok {
			s.settingsDraft.Update(func(c domain.Settings) domain.Settings { c.STT.Language = val; return c })
			s.settingsDirty.Set(true)
		}
	})

	mygoui.Column().Style(subtleCardStyle, style.Gap(10)).Children(func() {
		// Top 1-line status bar + language + jump to Tab 1 AI Config
		omlxRow(func() {
			reactiveStatusBadge(func() string {
				mode := effectiveOMLXMode(s.settingsDraft.Get().STT)
				txt, _ := omlxReadyBadgeInfo(s.tr, lang, mode, p.getStatus(), p.checkingSig.Get(), p.busyActionSig.Get(), p.startFailedSig.Get())
				return txt
			}, func() badgeTone {
				mode := effectiveOMLXMode(s.settingsDraft.Get().STT)
				_, tone := omlxReadyBadgeInfo(s.tr, lang, mode, p.getStatus(), p.checkingSig.Get(), p.busyActionSig.Get(), p.startFailedSig.Get())
				return tone
			})
			omlxRow(func() {
				mygoui.Select(langSel, optionLabels(langOpts)).Label(t(s.tr, lang, "settings.sttLanguage"))
				mygoui.Button(func() string {
					st := p.getStatus()
					if effectiveOMLXMode(s.settingsDraft.Get().STT) == omlxModeManaged && !omlxCLIReady(st) && !st.ManagedRunning && !p.checkingSig.Get() {
						return t(s.tr, lang, "settings.omlx.enableInAIConfig")
					}
					return t(s.tr, lang, "settings.omlx.manageAIConfig")
				}).Label("Manage Local AI Config").OnClick(func() { s.openAIConfigTab(false) })
			}, style.Gap(6), style.Wrap(true))
		}, style.Justify(style.SpaceBetween), style.Wrap(true))

		// System oMLX reuse bar when detected on :8000 (managed not running)
		mygoui.Show(func() bool {
			st := p.getStatus()
			return p.modeIdxSig.Get() == 0 && !st.ManagedRunning && st.SystemOMLXDetected
		}, func() {
			omlxRow(func() {
				mygoui.Text(func() string {
					return t(s.tr, lang, "settings.omlx.systemDetected", omlxShortAddr(p.getStatus().SystemOMLXBaseURL, 8000))
				}).Style(style.FontSize(12.5), style.FontWeight(style.Medium))
				mygoui.PrimaryButton(t(s.tr, lang, "settings.omlx.reuseButton")).Label(t(s.tr, lang, "settings.omlx.reuseButton")).
					Disabled(p.busyDisabled).OnClick(func() { p.importSystemConfig(true) })
			}, style.Justify(style.SpaceBetween), omlxAccentBox(8, 12))
		})

		mygoui.Show(func() bool { return p.actionErrSig.Get() != "" }, func() {
			reactiveStatusBadge(p.actionErrSig.Get, func() badgeTone { return toneDanger })
		})

		p.renderSpeechModelList()
	})
}

// renderOMLXEngineCard renders Tab 1 Card 1: Local AI Engine · oMLX, local model repository (STT + LLM),
// custom model download, and collapsible Advanced Settings.
func renderOMLXEngineCard(s *appState, lang domain.Language) {
	draft := s.settingsDraft.Peek()
	initExtURL := ""
	if draft.STT.Provider == domain.STTOMLX {
		initExtURL = draft.STT.BaseURL
	}
	omlxBaseURLSig := mygoui.NewSignal(initExtURL)
	omlxKeyInput := mygoui.NewSignal("")
	hasOMLXKey := mygoui.NewSignal(false)
	omlxTestMsg := mygoui.NewSignal("")
	omlxTestOk := mygoui.NewSignal(false)

	checkOMLXKey := func(_ domain.STTProvider, key string) {
		if s.ctrl == nil {
			return
		}
		if key == "" {
			key = "stt.omlx"
		}
		s.runAsync(func() {
			ok, err := s.ctrl.HasCredential(s.ctx, key)
			s.post(func() { hasOMLXKey.Set(err == nil && ok) })
		})
	}
	checkOMLXKey(domain.STTOMLX, "stt.omlx")

	watchChange(omlxBaseURLSig.Get, func(v string) {
		trimmed := strings.TrimSpace(v)
		s.settingsDraft.Update(func(c domain.Settings) domain.Settings {
			if c.STT.Provider == domain.STTOMLX {
				c.STT.BaseURL = trimmed
			}
			return c
		})
		s.settingsDirty.Set(true)
		omlxTestMsg.Set("")
	})

	p := newOMLXPanelController(s, lang, omlxViewEngineCard, omlxBaseURLSig, omlxKeyInput, hasOMLXKey, omlxTestMsg, omlxTestOk, checkOMLXKey)

	mygoui.Column().Style(cardStyle, style.Gap(12)).Children(func() {
		// Header row: Local AI Engine · oMLX + Mode switcher + Status badge + Refresh
		omlxRow(func() {
			mygoui.Text(t(s.tr, lang, "settings.omlx.engineTitle")).Style(sectionTitleStyle)
			omlxRow(func() {
				mygoui.Segmented(p.modeIdxSig, t(s.tr, lang, "settings.omlx.modeManaged"), t(s.tr, lang, "settings.omlx.modeExternal")).
					Label(t(s.tr, lang, "settings.omlx.modeLabel"))
				reactiveStatusBadge(func() string {
					txt, _ := omlxStatusBadgeInfo(s.tr, lang, p.modeIdxSig.Get(), p.getStatus(), p.checkingSig.Get(), p.busyActionSig.Get(), p.startFailedSig.Get())
					return txt
				}, func() badgeTone {
					_, tone := omlxStatusBadgeInfo(s.tr, lang, p.modeIdxSig.Get(), p.getStatus(), p.checkingSig.Get(), p.busyActionSig.Get(), p.startFailedSig.Get())
					return tone
				})
				mygoui.Button(t(s.tr, lang, "settings.omlx.refresh")).Label(t(s.tr, lang, "settings.omlx.refresh")).OnClick(p.refreshStatus)
			}, style.Gap(6), style.Wrap(true))
		}, style.Justify(style.SpaceBetween), style.Wrap(true))

		p.renderContextualStrips(true)

		// Local Model Repository (~/.omlx/models) — visible when engine is running
		mygoui.Show(func() bool {
			st, modeIdx := p.getStatus(), p.modeIdxSig.Get()
			return (modeIdx == 0 && st.ManagedRunning) || (modeIdx == 1 && st.Running)
		}, func() {
			mygoui.Divider()
			mygoui.Column().Style(style.Gap(8)).Children(func() {
				mygoui.Text(func() string {
					dir := strings.TrimSpace(p.getStatus().ManagedConfig.ModelDir)
					if dir == "" {
						dir = "~/.omlx/models"
					} else {
						dir = shortenHomeDir(dir)
					}
					return t(s.tr, lang, "settings.omlx.repoTitle", dir)
				}).Style(style.FontSize(13), style.FontWeight(style.Semibold))

				mygoui.DynamicOn(func() string {
					st, modeIdx := p.getStatus(), p.modeIdxSig.Get()
					running := (modeIdx == 0 && st.ManagedRunning) || (modeIdx == 1 && st.Running)
					llmCfg := s.settingsDraft.Get().LLM
					return fmt.Sprintf("%d|%v|%s|%s|%s|%s|%s|%s",
						modeIdx, running, llmCfg.Provider, llmCfg.Model,
						omlxModelsFingerprint(st.AllModels), omlxModelsFingerprint(st.STTModels),
						omlxDownloadsFingerprint(st), p.modelActionBusySig.Get())
				}, func(_ string) {
					st, actionBusy := p.peekStatus(), p.modelActionBusySig.Peek()
					llmCfg := s.settingsDraft.Peek().LLM
					sttModels, llmModels, otherModels := omlxClassifyRepoModels(st)

					renderRepoRow := func(model stt.OMLXModelInfo, allowSetPolish bool) {
						m := model
						isPolishActive := allowSetPolish && strings.EqualFold(strings.TrimSpace(llmCfg.Provider), "omlx") && strings.EqualFold(strings.TrimSpace(llmCfg.Model), m.ID)
						omlxRow(func() {
							omlxRow(func() {
								mygoui.Text(m.ID).Style(style.FontSize(12.5), style.FontWeight(style.Medium))
								if sz := formatOMLXByteSize(m.SizeBytes); sz != "" {
									mygoui.Text(sz).Style(mutedTextStyle)
								}
								if m.Loaded {
									statusBadge(t(s.tr, lang, "settings.omlx.modelLoaded"), toneSuccess)
								}
							}, style.Gap(6), style.Wrap(true))
							omlxRow(func() {
								if allowSetPolish {
									if isPolishActive {
										statusBadge(t(s.tr, lang, "settings.omlx.polishInUse"), toneAccent)
									} else {
										mygoui.Button(t(s.tr, lang, "settings.omlx.setAsPolish")).Label("Use LLM " + m.ID).OnClick(func() {
											p.selectAndSavePolishModel(m.ID)
										})
									}
								}
								if m.Loaded {
									btn := mygoui.Button(t(s.tr, lang, "settings.omlx.unloadModel")).Label("Unload " + m.ID).OnClick(func() {
										p.runModelAction("unload:"+m.ID, false, func(ep, ck string) error {
											return s.opts.OMLX.UnloadModel(s.ctx, ep, ck, m.ID)
										}, t(s.tr, lang, "settings.omlx.modelUnloaded", m.ID), nil)
									})
									if actionBusy != "" || s.opts.OMLX == nil {
										btn.Disabled(true)
									}
								}
								delBtn := mygoui.Button(t(s.tr, lang, "settings.omlx.deleteModel")).Label("Delete " + m.ID).Style(dangerButtonStyle).OnClick(func() {
									p.runModelAction("delete:"+m.ID, true, func(ep, ck string) error {
										return s.opts.OMLX.DeleteModel(s.ctx, ep, ck, m.ID)
									}, t(s.tr, lang, "settings.omlx.modelDeleted", m.ID), nil)
								})
								if actionBusy != "" || s.opts.OMLX == nil {
									delBtn.Disabled(true)
								}
							}, style.Gap(6))
						}, style.Justify(style.SpaceBetween), style.Wrap(true), omlxSurfaceBox(7, 10))
					}

					mygoui.Column().Style(style.Gap(8)).Children(func() {
						if len(sttModels) > 0 {
							mygoui.Text(t(s.tr, lang, "settings.omlx.repoSTTGroup")).Style(smallLabelStyle)
							for _, m := range sttModels {
								renderRepoRow(m, false)
							}
						}
						if len(llmModels) > 0 {
							mygoui.Text(t(s.tr, lang, "settings.omlx.repoLLMGroup")).Style(smallLabelStyle)
							for _, m := range llmModels {
								renderRepoRow(m, true)
							}
						}
						if len(otherModels) > 0 {
							mygoui.Text(t(s.tr, lang, "settings.omlx.repoOtherGroup")).Style(smallLabelStyle)
							for _, m := range otherModels {
								renderRepoRow(m, false)
							}
						}

						// Active / failed downloads
						for _, task := range st.Downloads {
							if !isActiveOMLXDownload(task.Status) && !strings.EqualFold(strings.TrimSpace(task.Status), "failed") {
								continue
							}
							dl, modelID := task, modelIDFromInput(task.RepoID)
							mygoui.Column().Style(omlxSurfaceBox(7, 10), style.Gap(4)).Children(func() {
								omlxRow(func() {
									mygoui.Text(dl.RepoID).Style(style.FontSize(12), style.FontWeight(style.Medium))
									if isActiveOMLXDownload(dl.Status) && dl.TaskID != "" {
										btn := mygoui.Button(t(s.tr, lang, "settings.omlx.cancel")).Label("Cancel " + modelID).Style(dangerButtonStyle).OnClick(func() {
											p.runModelAction("cancel:"+dl.TaskID, false, func(ep, ck string) error {
												return s.opts.OMLX.CancelDownload(s.ctx, ep, ck, dl.TaskID)
											}, t(s.tr, lang, "settings.omlx.downloadCancelled"), func() { p.pendingRepoSig.Set("") })
										})
										if actionBusy != "" || s.opts.OMLX == nil {
											btn.Disabled(true)
										}
									} else if !isActiveOMLXDownload(dl.Status) {
										btn := mygoui.Button(t(s.tr, lang, "settings.omlx.retry")).Label("Retry " + modelID).OnClick(func() { p.triggerRetryDownload(dl, dl.RepoID, modelID) })
										if actionBusy != "" || s.opts.OMLX == nil {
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
					})
				})

				// Single-line "+ Download other model"
				omlxRow(func() {
					mygoui.TextInput(p.customModelSig).
						Placeholder(t(s.tr, lang, "settings.omlx.downloadOtherPlaceholder")).
						Label(t(s.tr, lang, "settings.omlx.customModelLabel")).
						Style(style.Grow(1))
					mygoui.Button(t(s.tr, lang, "settings.omlx.download")).Label("Download Custom Model").Disabled(func() bool {
						st, modeIdx := p.getStatus(), p.modeIdxSig.Get()
						busy, text := p.busyActionSig.Get() != "", strings.TrimSpace(p.customModelSig.Get())
						return s.opts.OMLX == nil || busy || text == "" || !((modeIdx == 0 && omlxCLIReady(st)) || (modeIdx == 1 && st.Running))
					}).OnClick(func() {
						if raw := strings.TrimSpace(p.customModelSig.Peek()); raw != "" {
							p.triggerDownload(repoForOMLXModel(raw), modelIDFromInput(raw))
						}
					})
				})
			})
		})

		mygoui.Divider()

		// Bottom bar: Advanced Settings toggle (collapsed by default) + Test Connection
		omlxRow(func() {
			mygoui.Button(func() string {
				if p.advancedOpen.Get() {
					return t(s.tr, lang, "settings.omlx.advancedHide")
				}
				return t(s.tr, lang, "settings.omlx.advancedShow")
			}).Label(t(s.tr, lang, "settings.omlx.advancedLabel")).OnClick(func() { p.advancedOpen.Set(!p.advancedOpen.Peek()) })

			omlxRow(func() {
				mygoui.Show(func() bool { return omlxTestMsg.Get() != "" }, func() {
					reactiveStatusBadge(omlxTestMsg.Get, func() badgeTone {
						if omlxTestOk.Get() {
							return toneSuccess
						}
						return toneDanger
					})
				})
				mygoui.Button(t(s.tr, lang, "onboarding.stt.testButton")).Label("Test oMLX Connection").OnClick(p.testConnection)
			}, style.Wrap(true))
		}, style.Justify(style.SpaceBetween), style.Wrap(true))

		// Collapsible Advanced Settings
		mygoui.Show(p.advancedOpen, func() {
			mygoui.Column().Style(omlxSurfaceBox(12, 14), style.Gap(10)).Children(func() {
				// Managed server lifecycle & configuration (managed mode only)
				mygoui.Show(func() bool { return p.modeIdxSig.Get() == 0 }, func() {
					mygoui.Column().Style(style.Gap(8)).Children(func() {
						mygoui.DynamicOn(func() string {
							st := p.getStatus()
							return fmt.Sprintf("%v|%s|%v|%d|%s|%s", st.Installed, st.CLIPath, st.ManagedRunning, st.ManagedPID, st.ManagedBaseURL, p.busyActionSig.Get())
						}, func(_ string) {
							st, busy := p.peekStatus(), p.busyActionSig.Peek() != ""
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
												p.s.omlxUserStopped = false
												p.runManagedOp("restarting", true, true, func() (stt.OMLXManagedConfig, error) {
													return s.opts.OMLX.RestartManagedServer(s.ctx)
												}, func(mc stt.OMLXManagedConfig) {
													p.applyManagedConfigToForm(mc)
													s.toast(t(s.tr, lang, "settings.omlx.serverRestarted"))
												})
											})
											sBtn := mygoui.Button(t(s.tr, lang, "settings.omlx.stopManaged")).Label(t(s.tr, lang, "settings.omlx.stopManaged")).Style(dangerButtonStyle).OnClick(func() {
												p.s.omlxUserStopped = true
												p.runManagedOp("stopping", false, true, func() (stt.OMLXManagedConfig, error) {
													return stt.OMLXManagedConfig{}, s.opts.OMLX.StopManagedServer(s.ctx)
												}, func(stt.OMLXManagedConfig) { s.toast(t(s.tr, lang, "settings.omlx.serverStopped")) })
											})
											if busy || s.opts.OMLX == nil {
												rBtn.Disabled(true)
												sBtn.Disabled(true)
											}
										} else {
											btn := mygoui.PrimaryButton(t(s.tr, lang, "settings.omlx.startManaged")).Label(t(s.tr, lang, "settings.omlx.startManaged")).OnClick(func() { p.startManaged(false) })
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
								mygoui.TextInput(p.managedPortSig).Placeholder("18765").Label(t(s.tr, lang, "settings.omlx.managedPort")).Style(style.Grow(1))
							}, style.Grow(1))
							omlxRow(func() {
								mygoui.Text(t(s.tr, lang, "settings.omlx.managedIdleTimeout")).Style(smallLabelStyle, style.Width(96))
								mygoui.TextInput(p.managedIdleTimeoutSig).Placeholder("60").Label(t(s.tr, lang, "settings.omlx.managedIdleTimeout")).Style(style.Grow(1))
							}, style.Grow(1))
						}, style.Gap(10), style.Wrap(true))

						omlxFieldInput(t(s.tr, lang, "settings.omlx.managedModelDir"), 84, p.managedModelDirSig, "~/.omlx/models")

						omlxRow(func() {
							mygoui.Text(t(s.tr, lang, "settings.omlx.managedApiKey")).Style(smallLabelStyle, style.Width(84))
							mygoui.Box().Style(style.Padding(5, 10), style.Radius(6), style.BorderWidth(1), style.BorderColor(style.Palette.Border), style.Background(style.Palette.Background), style.Grow(1)).Children(func() {
								mygoui.Text(func() string {
									k := p.managedAPIKeySig.Get()
									if p.showManagedKeySig.Get() {
										if strings.TrimSpace(k) == "" {
											return "—"
										}
										return k
									}
									return maskOMLXKey(k)
								}).Style(style.FontSize(12))
							})
							mygoui.Button(func() string {
								if p.showManagedKeySig.Get() {
									return t(s.tr, lang, "settings.omlx.hideKey")
								}
								return t(s.tr, lang, "settings.omlx.showKey")
							}).Label("Toggle Managed API Key").OnClick(func() { p.showManagedKeySig.Set(!p.showManagedKeySig.Peek()) })
							mygoui.Button(t(s.tr, lang, "settings.omlx.copyKey")).Label("Copy Managed Key").OnClick(func() { s.copyText(p.managedAPIKeySig.Peek()) })
							mygoui.Button(t(s.tr, lang, "settings.omlx.regenerateKey")).Label("Reset Managed Key").Disabled(p.busyDisabled).OnClick(func() {
								if s.opts.OMLX == nil {
									return
								}
								p.runManagedUpdate(s.opts.OMLX.RegenerateManagedAPIKey, func(updated stt.OMLXManagedConfig, _ bool) {
									p.loadedManagedCfg.APIKey = updated.APIKey
									p.managedAPIKeySig.Set(updated.APIKey)
									s.toast(t(s.tr, lang, "settings.omlx.keyRegenerated"))
								})
							})
						}, style.Wrap(true))

						omlxFieldInput(t(s.tr, lang, "settings.omlx.managedHfEndpoint"), 84, p.managedHFEndpointSig, t(s.tr, lang, "settings.omlx.managedHfEndpointPlaceholder"))
						omlxFieldInput(t(s.tr, lang, "settings.omlx.managedHttpProxy"), 84, p.managedHTTPProxySig, t(s.tr, lang, "settings.omlx.managedHttpProxyPlaceholder"))
						settingSwitchRow(t(s.tr, lang, "settings.omlx.managedAutoStart"), "", p.managedAutoStartSig)

						omlxRow(func() {
							mygoui.PrimaryButton(func() string {
								if p.getStatus().ManagedRunning {
									return t(s.tr, lang, "settings.omlx.saveManagedConfigAndRestart")
								}
								return t(s.tr, lang, "settings.omlx.saveManagedConfig")
							}).Label("Save Managed Config").Disabled(p.busyDisabled).OnClick(p.saveManagedConfig)
							mygoui.Show(func() bool { return strings.TrimSpace(p.getStatus().ManagedLogPath) != "" }, func() {
								mygoui.Text(func() string { return t(s.tr, lang, "settings.omlx.managedLogPath", p.getStatus().ManagedLogPath) }).Style(mutedTextStyle)
							})
						}, style.Justify(style.SpaceBetween), style.Wrap(true))
						mygoui.Divider()
					})
				})

				// Troubleshooting helpers: Launch Agent Troubleshoot + Copy AI Install Instructions
				omlxRow(func() {
					mygoui.Button(t(s.tr, lang, "settings.omlx.launchAgentTroubleshoot")).
						Label(t(s.tr, lang, "settings.omlx.launchAgentTroubleshoot")).
						OnClick(p.launchAgentTroubleshoot)
					mygoui.Button(t(s.tr, lang, "settings.omlx.copyAIInstallPrompt")).
						Label(t(s.tr, lang, "settings.omlx.copyAIInstallPrompt")).
						OnClick(p.copyAIPrompt)
				}, style.Wrap(true))
				renderAnchoredConsole(s, lang, p.agentRunSig, agentcli.SourceTroubleshoot, p.agentConsoleOpen, p.agentDiffOpen)
			})
		})
	})
}

// renderOMLXPanel renders the compact onboarding oMLX panel (mode switcher, install/reuse/external address, and speech models).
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
	p := newOMLXPanelController(s, lang, omlxViewOnboarding, sttBaseURLSig, sttKeyInput, hasSTTKey, sttTestMsg, sttTestOk, checkSTTKey)

	langOpts := omlxLanguageOptions(s.tr, lang)
	langSel := mygoui.NewSignal(labelForOption(langOpts, s.settingsDraft.Peek().STT.Language))
	watchChange(langSel.Get, func(lbl string) {
		if val, ok := valueForOption(langOpts, lbl); ok {
			s.settingsDraft.Update(func(c domain.Settings) domain.Settings { c.STT.Language = val; return c })
			s.settingsDirty.Set(true)
		}
	})

	mygoui.Column().Style(subtleCardStyle, style.Gap(10)).Children(func() {
		omlxRow(func() {
			mygoui.Segmented(p.modeIdxSig, t(s.tr, lang, "settings.omlx.modeManaged"), t(s.tr, lang, "settings.omlx.modeExternal")).
				Label(t(s.tr, lang, "settings.omlx.modeLabel"))
			omlxRow(func() {
				reactiveStatusBadge(func() string {
					txt, _ := omlxStatusBadgeInfo(s.tr, lang, p.modeIdxSig.Get(), p.getStatus(), p.checkingSig.Get(), p.busyActionSig.Get(), p.startFailedSig.Get())
					return txt
				}, func() badgeTone {
					_, tone := omlxStatusBadgeInfo(s.tr, lang, p.modeIdxSig.Get(), p.getStatus(), p.checkingSig.Get(), p.busyActionSig.Get(), p.startFailedSig.Get())
					return tone
				})
				mygoui.Button(t(s.tr, lang, "settings.omlx.refresh")).Label(t(s.tr, lang, "settings.omlx.refresh")).OnClick(p.refreshStatus)
			}, style.Gap(6))
		}, style.Justify(style.SpaceBetween), style.Wrap(true))

		p.renderContextualStrips(!compact)

		mygoui.Divider()

		omlxRow(func() {
			mygoui.Text(t(s.tr, lang, "settings.omlx.modelsTitle")).Style(style.FontSize(13), style.FontWeight(style.Semibold))
			mygoui.Select(langSel, optionLabels(langOpts)).Label(t(s.tr, lang, "settings.sttLanguage"))
		}, style.Justify(style.SpaceBetween))

		p.renderSpeechModelList()
	})
}
