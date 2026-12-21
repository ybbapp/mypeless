package ui

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/egoist/mygo/style"
	mygoui "github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/i18n"
	"github.com/ybbapp/mypeless/internal/stt"
)

// renderLocalSTTRecommendationCallout renders a concise one-click banner on the
// Apple Speech card promoting sglang-omni with zero-download reuse detection.
func renderLocalSTTRecommendationCallout(s *appState, lang domain.Language, onSwitch func()) {
	hasReused := mygoui.NewSignal(false)
	if s.opts.Omni != nil {
		s.runAsync(func() {
			snap := s.opts.Omni.InstallerSnapshot()
			reused := omniHasReusableLocalModel(snap)
			s.post(func() { hasReused.Set(reused) })
		})
	}
	mygoui.Column().Style(style.Gap(4)).Children(func() {
		omniRow(func() {
			mygoui.Column().Style(style.Grow(1), style.Width(0), style.Gap(2)).Children(func() {
				omniRow(func() {
					mygoui.Text(t(s.tr, lang, "settings.omni.recommendTitle")).Style(style.FontSize(13), style.FontWeight(style.Semibold))
					reactiveStatusBadge(func() string {
						if hasReused.Get() {
							return t(s.tr, lang, "settings.omni.recommendReuseBadge")
						}
						return t(s.tr, lang, "settings.omni.recommendBadge")
					}, func() badgeTone {
						if hasReused.Get() {
							return toneSuccess
						}
						return toneInfo
					})
				}, style.Gap(6), style.Wrap(true))
				mygoui.Text(t(s.tr, lang, "settings.omni.recommendSubtitle")).Style(mutedTextStyle)
			})
			mygoui.Button(t(s.tr, lang, "settings.omni.switchButton")).
				Label(t(s.tr, lang, "settings.omni.switchButton")).
				OnClick(onSwitch)
		}, style.Justify(style.SpaceBetween))
	})
}

func omniHasReusableLocalModel(snap stt.OmniInstallerSnapshot) bool {
	for _, m := range snap.Models {
		if m.Installed && (m.Source == stt.OmniModelSourceOMLXShared || m.Source == stt.OmniModelSourceProdShared) {
			return true
		}
	}
	return false
}

type omniPanelController struct {
	s      *appState
	lang   domain.Language
	ctx    context.Context
	cancel context.CancelFunc

	instSig      *mygoui.Signal[*stt.OmniInstallerSnapshot]
	statusSig    *mygoui.Signal[*stt.OmniStatus]
	actionBusy   *mygoui.Signal[string]
	actionErr    *mygoui.Signal[string]
	advancedOpen *mygoui.Signal[bool]
	testMsg      *mygoui.Signal[string]
	testOk       *mygoui.Signal[bool]

	idleSelSig   *mygoui.Signal[string]
	mirrorSelSig *mygoui.Signal[string]
}

func newOmniPanelController(s *appState, lang domain.Language) *omniPanelController {
	panelCtx, panelCancel := context.WithCancel(s.ctx)
	mygoui.OnCleanup(panelCancel)

	initInst := defaultOmniInstallerSnapshot()
	initStatus := stt.OmniStatus{State: stt.OmniStateStopped}
	if s.opts.Omni != nil {
		initInst = s.opts.Omni.InstallerSnapshot()
		initStatus = s.opts.Omni.Status()
	}

	idleOpts := omniIdleTimeoutOptions(s.tr, lang)
	mirrorOpts := omniMirrorOptions(s.tr, lang)

	p := &omniPanelController{
		s:            s,
		lang:         lang,
		ctx:          panelCtx,
		cancel:       panelCancel,
		instSig:      mygoui.NewSignal(&initInst),
		statusSig:    mygoui.NewSignal(&initStatus),
		actionBusy:   mygoui.NewSignal(""),
		actionErr:    mygoui.NewSignal(""),
		advancedOpen: mygoui.NewSignal(false),
		testMsg:      mygoui.NewSignal(""),
		testOk:       mygoui.NewSignal(false),
		idleSelSig:   mygoui.NewSignal(labelForOption(idleOpts, omniIdleConfigValue(initInst.Config.IdleTimeoutSeconds))),
		mirrorSelSig: mygoui.NewSignal(labelForOption(mirrorOpts, omniMirrorConfigValue(initInst.Config.HFMirrorMode))),
	}

	watchChange(p.idleSelSig.Get, func(lbl string) {
		val, ok := valueForOption(idleOpts, lbl)
		if !ok || s.opts.Omni == nil {
			return
		}
		sec := omniParseIdleConfigValue(val)
		cfg := p.peekInst().Config
		if cfg.IdleTimeoutSeconds == sec {
			return
		}
		cfg.IdleTimeoutSeconds = sec
		p.saveConfig(cfg)
	})
	watchChange(p.mirrorSelSig.Get, func(lbl string) {
		val, ok := valueForOption(mirrorOpts, lbl)
		if !ok || s.opts.Omni == nil {
			return
		}
		cfg := p.peekInst().Config
		if omniMirrorConfigValue(cfg.HFMirrorMode) == val {
			return
		}
		cfg.HFMirrorMode = val
		p.saveConfig(cfg)
	})

	if s.opts.Omni != nil {
		if instCh := s.opts.Omni.SubscribeInstaller(panelCtx); instCh != nil {
			s.runAsync(func() {
				for snap := range instCh {
					cp := snap
					p.postUI(func() { p.instSig.Set(&cp) })
				}
			})
		}
		if statusCh := s.opts.Omni.SubscribeStatus(panelCtx); statusCh != nil {
			s.runAsync(func() {
				for st := range statusCh {
					cp := st
					p.postUI(func() { p.statusSig.Set(&cp) })
				}
			})
		}
	}
	return p
}

func defaultOmniInstallerSnapshot() stt.OmniInstallerSnapshot {
	specs := stt.OmniModels()
	models := make([]stt.OmniInstalledModel, len(specs))
	for i, spec := range specs {
		models[i] = stt.OmniInstalledModel{
			Spec:        spec,
			Recommended: spec.ID == "Qwen3-ASR-1.7B-4bit",
		}
	}
	return stt.OmniInstallerSnapshot{
		Models:           models,
		RecommendedModel: "Qwen3-ASR-1.7B-4bit",
		Progress:         stt.OmniInstallProgress{Stage: stt.OmniStageIdle},
	}
}

func (p *omniPanelController) postUI(fn func()) {
	p.s.post(func() {
		if p.ctx.Err() == nil {
			fn()
		}
	})
}

func (p *omniPanelController) getInst() stt.OmniInstallerSnapshot {
	if ptr := p.instSig.Get(); ptr != nil {
		return *ptr
	}
	return defaultOmniInstallerSnapshot()
}

func (p *omniPanelController) peekInst() stt.OmniInstallerSnapshot {
	if ptr := p.instSig.Peek(); ptr != nil {
		return *ptr
	}
	return defaultOmniInstallerSnapshot()
}

func (p *omniPanelController) getStatus() stt.OmniStatus {
	if ptr := p.statusSig.Get(); ptr != nil {
		return *ptr
	}
	return stt.OmniStatus{State: stt.OmniStateStopped}
}

func (p *omniPanelController) peekStatus() stt.OmniStatus {
	if ptr := p.statusSig.Peek(); ptr != nil {
		return *ptr
	}
	return stt.OmniStatus{State: stt.OmniStateStopped}
}

func (p *omniPanelController) activeModelID(draft domain.STTConfig, inst stt.OmniInstallerSnapshot) string {
	if m := strings.TrimSpace(draft.Model); m != "" {
		if _, ok := stt.LookupOmniModel(m); ok {
			return m
		}
	}
	if m := strings.TrimSpace(inst.Config.SelectedModel); m != "" {
		if _, ok := stt.LookupOmniModel(m); ok {
			return m
		}
	}
	if m := strings.TrimSpace(inst.RecommendedModel); m != "" {
		return m
	}
	return "Qwen3-ASR-1.7B-4bit"
}

func (p *omniPanelController) findModel(inst stt.OmniInstallerSnapshot, modelID string) (stt.OmniInstalledModel, bool) {
	for _, m := range inst.Models {
		if strings.EqualFold(m.Spec.ID, modelID) {
			return m, true
		}
	}
	return stt.OmniInstalledModel{}, false
}

func (p *omniPanelController) saveConfig(cfg stt.OmniConfig) {
	if p.s.opts.Omni == nil {
		return
	}
	p.s.runAsync(func() {
		err := p.s.opts.Omni.SaveConfig(cfg)
		snap := p.s.opts.Omni.InstallerSnapshot()
		p.postUI(func() {
			if err != nil {
				p.actionErr.Set(err.Error())
				p.s.toastError(err.Error())
				return
			}
			cp := snap
			p.instSig.Set(&cp)
		})
	})
}

func (p *omniPanelController) persistModelSelection(modelID string) {
	next := p.s.settingsDraft.Peek()
	next.STT.Provider = domain.STTSGLangOmni
	next.STT.Model = modelID
	next.STT.BaseURL = ""
	next.STT.CredentialKey = ""
	p.s.settingsDraft.Set(next)
	if p.s.ctrl != nil {
		p.s.updateSettingsWithError(next, func() {
			p.s.toast(t(p.s.tr, p.lang, "settings.omni.modelSwitched", omniFriendlyModelName(modelID)))
		}, nil)
	} else {
		p.s.settingsDirty.Set(true)
	}
	if p.s.opts.Omni != nil {
		cfg := p.peekInst().Config
		cfg.SelectedModel = modelID
		p.saveConfig(cfg)
		st := p.peekStatus()
		if st.Running && !strings.EqualFold(st.ModelID, modelID) {
			p.s.runAsync(func() {
				_, _ = p.s.opts.Omni.Restart(p.s.ctx, modelID)
			})
		}
	}
}

func (p *omniPanelController) ensureAndEnable(modelID string) {
	if p.s.opts.Omni == nil || p.actionBusy.Peek() != "" {
		return
	}
	p.actionErr.Set("")
	p.testMsg.Set("")
	p.actionBusy.Set("installing")
	p.s.runAsync(func() {
		_, _, err := p.s.opts.Omni.EnsureAll(p.s.ctx, modelID)
		snap := p.s.opts.Omni.InstallerSnapshot()
		st := p.s.opts.Omni.Status()
		p.postUI(func() {
			p.actionBusy.Set("")
			cp := snap
			p.instSig.Set(&cp)
			sp := st
			p.statusSig.Set(&sp)
			if err != nil {
				if errors.Is(err, context.Canceled) {
					p.s.toast(t(p.s.tr, p.lang, "settings.omni.downloadCanceled"))
				} else {
					p.actionErr.Set(t(p.s.tr, p.lang, "settings.omni.downloadFailed", err.Error()))
					p.s.toastError(err.Error())
				}
				return
			}
			cfg := snap.Config
			cfg.SelectedModel = modelID
			p.saveConfig(cfg)
			next := p.s.settingsDraft.Peek()
			next.STT.Provider = domain.STTSGLangOmni
			next.STT.Model = modelID
			next.STT.BaseURL = ""
			next.STT.CredentialKey = ""
			p.s.settingsDraft.Set(next)
			if p.s.ctrl != nil {
				p.s.updateSettingsWithError(next, func() {
					p.s.toast(t(p.s.tr, p.lang, "settings.omni.installSuccess"))
				}, nil)
			} else {
				p.s.toast(t(p.s.tr, p.lang, "settings.omni.installSuccess"))
			}
		})
	})
}

func (p *omniPanelController) cancelInstall() {
	if p.s.opts.Omni != nil {
		p.s.opts.Omni.CancelInstall()
	}
}

func (p *omniPanelController) restartService(resetCircuit bool) {
	if p.s.opts.Omni == nil || p.actionBusy.Peek() != "" {
		return
	}
	modelID := p.activeModelID(p.s.settingsDraft.Peek().STT, p.peekInst())
	p.actionErr.Set("")
	p.actionBusy.Set("restarting")
	p.s.runAsync(func() {
		if resetCircuit {
			p.s.opts.Omni.ResetCircuit()
		}
		_, err := p.s.opts.Omni.Restart(p.s.ctx, modelID)
		st := p.s.opts.Omni.Status()
		p.postUI(func() {
			p.actionBusy.Set("")
			cp := st
			p.statusSig.Set(&cp)
			if err != nil {
				p.actionErr.Set(err.Error())
				p.s.toastError(err.Error())
				return
			}
			p.s.toast(t(p.s.tr, p.lang, "settings.omni.serviceRestarted"))
		})
	})
}

func (p *omniPanelController) stopService() {
	if p.s.opts.Omni == nil || p.actionBusy.Peek() != "" {
		return
	}
	p.actionErr.Set("")
	p.actionBusy.Set("stopping")
	p.s.runAsync(func() {
		err := p.s.opts.Omni.Stop(p.s.ctx)
		st := p.s.opts.Omni.Status()
		p.postUI(func() {
			p.actionBusy.Set("")
			cp := st
			p.statusSig.Set(&cp)
			if err != nil {
				p.actionErr.Set(err.Error())
				p.s.toastError(err.Error())
				return
			}
			p.s.toast(t(p.s.tr, p.lang, "settings.omni.serviceStopped"))
		})
	})
}

func (p *omniPanelController) openLogs() {
	if p.s.opts.Omni == nil {
		return
	}
	logPath := strings.TrimSpace(p.peekStatus().LogPath)
	if logPath == "" {
		return
	}
	p.s.runAsync(func() {
		if err := p.s.opts.Omni.OpenLogFile(logPath); err != nil {
			p.postUI(func() { p.s.toastError(err.Error()) })
		}
	})
}

func (p *omniPanelController) testConnection() {
	if p.s.ctrl == nil {
		return
	}
	cfg := p.s.settingsDraft.Peek().STT
	cfg.Provider = domain.STTSGLangOmni
	if strings.TrimSpace(cfg.Model) == "" {
		cfg.Model = p.activeModelID(cfg, p.peekInst())
	}
	p.testMsg.Set(t(p.s.tr, p.lang, "settings.healthChecking"))
	p.s.runAsync(func() {
		err := p.s.ctrl.TestSTTConnection(context.Background(), cfg)
		p.postUI(func() {
			if err != nil {
				p.testOk.Set(false)
				p.testMsg.Set(formatConnectionError(t(p.s.tr, p.lang, "settings.connectionFailed"), err))
				return
			}
			p.testOk.Set(true)
			p.testMsg.Set(t(p.s.tr, p.lang, "settings.connectionSuccess"))
		})
	})
}

func renderOmniEngineCard(s *appState, lang domain.Language) {
	p := newOmniPanelController(s, lang)

	mygoui.Column().Style(cardStyle, style.Gap(12)).Children(func() {
		// Header: Title + lifecycle status badge
		omniRow(func() {
			mygoui.Text(t(s.tr, lang, "settings.omni.engineTitle")).Style(sectionTitleStyle)

			reactiveStatusBadge(func() string {
				txt, _ := omniStatusBadgeInfo(s.tr, lang, p.getInst(), p.getStatus(), p.actionBusy.Get())
				return txt
			}, func() badgeTone {
				_, tone := omniStatusBadgeInfo(s.tr, lang, p.getInst(), p.getStatus(), p.actionBusy.Get())
				return tone
			})
		}, style.Justify(style.SpaceBetween), style.Wrap(true))

		// Contextual strip: error/circuit open, active download, or one-click install
		mygoui.DynamicOn(func() string {
			inst := p.getInst()
			st := p.getStatus()
			draft := s.settingsDraft.Get().STT
			activeID := p.activeModelID(draft, inst)
			active, found := p.findModel(inst, activeID)
			return fmt.Sprintf("%t|%t|%t|%s|%s|%t|%s|%s|%s|%s",
				inst.RuntimeInstalled, inst.Busy, st.CircuitOpen, st.State, st.LastError,
				found && active.Installed, activeID, inst.LastError, p.actionErr.Get(), st.LastExitReason)
		}, func(_ string) {
			inst := p.peekInst()
			st := p.peekStatus()
			activeID := p.activeModelID(s.settingsDraft.Peek().STT, inst)
			activeModel, found := p.findModel(inst, activeID)
			modelReady := found && activeModel.Installed

			// 1. Downloading / installing live progress strip
			if inst.Busy {
				p.renderProgressStrip()
				return
			}

			// 2. Circuit breaker / runtime error strip
			if st.CircuitOpen || (st.LastError != "" && !st.Running && inst.RuntimeInstalled && modelReady) {
				p.renderErrorStrip(st)
				return
			}

			// 3. Installer error strip (when not busy)
			if errTxt := strings.TrimSpace(p.actionErr.Peek()); errTxt != "" {
				p.renderSimpleErrorStrip(errTxt, st.LogPath)
				return
			}
			if inst.LastError != "" && inst.Progress.Stage == stt.OmniStageFailed {
				p.renderSimpleErrorStrip(t(s.tr, lang, "settings.omni.downloadFailed", inst.LastError), st.LogPath)
				return
			}

			// 4. One-click install & reuse strip
			if !inst.RuntimeInstalled || !modelReady {
				p.renderInstallStrip(inst, activeID, activeModel, modelReady)
			}
		})

		mygoui.Divider()

		// Language & Models section (flat inside card, zero box-in-box)
		langOpts := omniLanguageOptions(s.tr, lang)
		curLang := s.settingsDraft.Peek().STT.Language
		langSel := mygoui.NewSignal(labelForOption(langOpts, curLang))
		watchChange(langSel.Get, func(lbl string) {
			if val, ok := valueForOption(langOpts, lbl); ok {
				s.settingsDraft.Update(func(c domain.Settings) domain.Settings { c.STT.Language = val; return c })
				s.settingsDirty.Set(true)
			}
		})

		omniRow(func() {
			mygoui.Text(t(s.tr, lang, "settings.omni.modelSection")).Style(style.FontSize(13), style.FontWeight(style.Semibold))
			mygoui.Select(langSel, optionLabels(langOpts)).Label(t(s.tr, lang, "settings.sttLanguage"))
		}, style.Justify(style.SpaceBetween), style.Wrap(true))

		p.renderModelCards()

		mygoui.Divider()

		// Bottom bar: Advanced toggle + Test Connection
		omniRow(func() {
			mygoui.Button(func() string {
				if p.advancedOpen.Get() {
					return t(s.tr, lang, "settings.omni.advancedHide")
				}
				return t(s.tr, lang, "settings.omni.advancedShow")
			}).Label(t(s.tr, lang, "settings.omni.advancedLabel")).OnClick(func() {
				p.advancedOpen.Set(!p.advancedOpen.Peek())
			})

			omniRow(func() {
				mygoui.Show(func() bool { return p.testMsg.Get() != "" }, func() {
					reactiveStatusBadge(p.testMsg.Get, func() badgeTone {
						if p.testOk.Get() {
							return toneSuccess
						}
						return toneDanger
					})
				})
				mygoui.Button(t(s.tr, lang, "onboarding.stt.testButton")).
					Label(t(s.tr, lang, "onboarding.stt.testButton")).
					Disabled(func() bool { return p.getInst().Busy }).
					OnClick(p.testConnection)
			}, style.Wrap(true))
		}, style.Justify(style.SpaceBetween), style.Wrap(true))

		// Collapsible Advanced Settings
		mygoui.Show(p.advancedOpen, func() {
			p.renderAdvancedSettings()
		})
	})
}

func (p *omniPanelController) renderProgressStrip() {
	mygoui.Column().Style(omniAccentBox(10, 12), style.Gap(6)).Children(func() {
		omniRow(func() {
			mygoui.Text(func() string {
				return omniProgressStageLabel(p.s.tr, p.lang, p.getInst().Progress.Stage)
			}).Style(style.FontSize(13), style.FontWeight(style.Semibold))

			mygoui.Button(t(p.s.tr, p.lang, "settings.omni.cancelDownload")).
				Label(t(p.s.tr, p.lang, "settings.omni.cancelDownload")).
				Style(dangerButtonStyle).
				OnClick(p.cancelInstall)
		}, style.Justify(style.SpaceBetween), style.Wrap(true))

		mygoui.DynamicOn(func() int {
			pr := p.getInst().Progress
			if pr.TotalBytes <= 0 {
				return 5
			}
			pct := int(float64(pr.DownloadedBytes) * 100 / float64(pr.TotalBytes))
			return min(100, max(2, pct))
		}, func(pct int) {
			mygoui.ProgressBar(float64(pct) / 100.0)
		})

		mygoui.Text(func() string {
			return omniProgressDetail(p.s.tr, p.lang, p.getInst().Progress)
		}).Style(mutedTextStyle)
	})
}

func (p *omniPanelController) renderErrorStrip(st stt.OmniStatus) {
	isCircuit := st.CircuitOpen
	titleKey := "settings.omni.errorTitle"
	if isCircuit {
		titleKey = "settings.omni.circuitOpenTitle"
	}
	mygoui.Column().Style(
		style.Padding(12, 14),
		style.Radius(8),
		style.BorderWidth(1),
		style.Gap(6),
		style.Dynamic(func() style.Attr {
			fg, bg := toneColors(mygoui.Current().Theme().Dark, toneDanger)
			return style.Of(style.Background(bg), style.BorderColor(fg.Alpha(0.24)))
		}),
	).Children(func() {
		mygoui.Text(t(p.s.tr, p.lang, titleKey)).Style(style.FontSize(13), style.FontWeight(style.Semibold), style.Dynamic(func() style.Attr {
			fg, _ := toneColors(mygoui.Current().Theme().Dark, toneDanger)
			return style.TextColor(fg)
		}))
		mygoui.Text(t(p.s.tr, p.lang, "settings.omni.circuitOpenDesc")).Style(mutedTextStyle)
		if friendly := omniFriendlyExitReason(p.s.tr, p.lang, st.LastExitReason, st.LastError); friendly != "" {
			mygoui.Text(t(p.s.tr, p.lang, "settings.omni.exitReason", friendly)).Style(style.FontSize(12), style.Dynamic(func() style.Attr {
				return style.TextColor(TokensFor(mygoui.Current().Theme().Dark).TextMuted)
			}))
		}
		omniRow(func() {
			mygoui.PrimaryButton(t(p.s.tr, p.lang, "settings.omni.restartService")).
				Label(t(p.s.tr, p.lang, "settings.omni.restartService")).
				Disabled(func() bool { return p.s.opts.Omni == nil || p.actionBusy.Get() != "" }).
				OnClick(func() { p.restartService(true) })
			if strings.TrimSpace(st.LogPath) != "" {
				mygoui.Button(t(p.s.tr, p.lang, "settings.omni.openLogs")).
					Label(t(p.s.tr, p.lang, "settings.omni.openLogs")).
					OnClick(p.openLogs)
			}
		}, style.Gap(8), style.Wrap(true))
	})
}

func (p *omniPanelController) renderSimpleErrorStrip(errText, logPath string) {
	mygoui.Column().Style(
		style.Padding(10, 12),
		style.Radius(8),
		style.BorderWidth(1),
		style.Gap(6),
		style.Dynamic(func() style.Attr {
			fg, bg := toneColors(mygoui.Current().Theme().Dark, toneDanger)
			return style.Of(style.Background(bg), style.BorderColor(fg.Alpha(0.32)))
		}),
	).Children(func() {
		mygoui.Text(errText).Style(style.FontSize(12.5), style.Dynamic(func() style.Attr {
			fg, _ := toneColors(mygoui.Current().Theme().Dark, toneDanger)
			return style.TextColor(fg)
		}))
		omniRow(func() {
			mygoui.Button(t(p.s.tr, p.lang, "common.retry")).
				OnClick(func() {
					activeID := p.activeModelID(p.s.settingsDraft.Peek().STT, p.peekInst())
					p.ensureAndEnable(activeID)
				})
			if strings.TrimSpace(logPath) != "" {
				mygoui.Button(t(p.s.tr, p.lang, "settings.omni.openLogs")).
					Label(t(p.s.tr, p.lang, "settings.omni.openLogs")).
					OnClick(p.openLogs)
			}
		}, style.Gap(8), style.Wrap(true))
	})
}

func (p *omniPanelController) renderInstallStrip(inst stt.OmniInstallerSnapshot, activeID string, activeModel stt.OmniInstalledModel, modelReady bool) {
	var title, hint string
	switch {
	case !inst.RuntimeInstalled && modelReady && (activeModel.Source == stt.OmniModelSourceOMLXShared || activeModel.Source == stt.OmniModelSourceProdShared):
		title = t(p.s.tr, p.lang, "settings.omni.installReuseTitle")
		hint = t(p.s.tr, p.lang, "settings.omni.installReuseHint")
	case !inst.RuntimeInstalled && omniHasReusableLocalModel(inst):
		title = t(p.s.tr, p.lang, "settings.omni.installReuseTitle")
		hint = t(p.s.tr, p.lang, "settings.omni.installReuseHint")
	case !inst.RuntimeInstalled:
		title = t(p.s.tr, p.lang, "settings.omni.installNeedAllTitle")
		hint = t(p.s.tr, p.lang, "settings.omni.installNeedAllHint")
	default:
		title = t(p.s.tr, p.lang, "settings.omni.installModelOnlyTitle", omniFriendlyModelName(activeID), formatOmniBytes(activeModel.Spec.SizeBytes))
		hint = t(p.s.tr, p.lang, "settings.omni.installModelOnlyHint")
	}

	mygoui.Column().Style(omniAccentBox(10, 12), style.Gap(8)).Children(func() {
		omniRow(func() {
			mygoui.Column().Style(style.Grow(1), style.Width(0), style.Gap(3)).Children(func() {
				mygoui.Text(title).Style(style.FontSize(13), style.FontWeight(style.Semibold))
				mygoui.Text(hint).Style(mutedTextStyle)
			})
			mygoui.PrimaryButton(t(p.s.tr, p.lang, "settings.omni.installAndEnable")).
				Label(t(p.s.tr, p.lang, "settings.omni.installAndEnable")).
				Disabled(func() bool { return p.s.opts.Omni == nil || p.actionBusy.Get() != "" }).
				OnClick(func() { p.ensureAndEnable(activeID) })
		}, style.Justify(style.SpaceBetween), style.Wrap(true))
	})
}

func (p *omniPanelController) renderModelCards() {
	mygoui.DynamicOn(func() string {
		inst := p.getInst()
		activeID := p.activeModelID(p.s.settingsDraft.Get().STT, inst)
		var b strings.Builder
		b.WriteString(activeID)
		b.WriteByte('|')
		if inst.RuntimeInstalled {
			b.WriteByte('R')
		}
		b.WriteByte('|')
		if inst.Busy {
			b.WriteByte('1')
		}
		b.WriteByte('|')
		b.WriteString(p.actionBusy.Get())
		for _, m := range inst.Models {
			fmt.Fprintf(&b, "|%s:%t:%s:%t", m.Spec.ID, m.Installed, m.Source, m.Recommended)
		}
		return b.String()
	}, func(_ string) {
		inst := p.peekInst()
		activeID := p.activeModelID(p.s.settingsDraft.Peek().STT, inst)
		disableDownload := p.s.opts.Omni == nil || inst.Busy || p.actionBusy.Peek() != ""

		mygoui.Column().Style(style.Gap(2)).Children(func() {
			for i, model := range inst.Models {
				item := model
				isSelected := strings.EqualFold(activeID, item.Spec.ID)
				isInUse := inst.RuntimeInstalled && item.Installed && isSelected
				name := omniFriendlyModelName(item.Spec.ID)

				if i > 0 {
					prevSelected := strings.EqualFold(activeID, inst.Models[i-1].Spec.ID)
					if !isSelected && !prevSelected {
						mygoui.Divider()
					}
				}

				rowAttrs := []style.Attr{
					style.Direction(style.Horizontal),
					style.Align(style.Center),
					style.Justify(style.SpaceBetween),
					style.Gap(12),
					style.Padding(10, 12),
					style.Radius(8),
				}
				if isSelected {
					rowAttrs = append(rowAttrs, style.Dynamic(func() style.Attr {
						tk := TokensFor(mygoui.Current().Theme().Dark)
						return style.Background(tk.AccentSoft)
					}))
				} else if item.Installed {
					rowAttrs = append(rowAttrs, style.Hover(style.Background(style.Palette.SurfaceHover)))
				}

				row := mygoui.Row().Style(rowAttrs...)
				row.Children(func() {
					leftAttrs := []style.Attr{style.Grow(1), style.Width(0), style.Gap(2)}
					if item.Installed && !isSelected {
						leftAttrs = append(leftAttrs, style.Cursor(style.CursorPointer))
					}
					left := mygoui.Column().Style(leftAttrs...)
					if item.Installed {
						left.Label(name).AccessSelected(isSelected).OnClick(func() {
							if !isSelected {
								p.persistModelSelection(item.Spec.ID)
							}
						})
					}
					left.Children(func() {
						omniRow(func() {
							mygoui.Text(name).Style(style.FontSize(13), style.FontWeight(style.Semibold))
							if item.Recommended {
								statusBadge(t(p.s.tr, p.lang, "settings.omni.recommendBadge"), toneAccent)
							}
							if item.Installed {
								metaKey := "settings.omni.installedLabel"
								if item.Source == stt.OmniModelSourceOMLXShared || item.Source == stt.OmniModelSourceProdShared {
									metaKey = "settings.omni.modelLocalReady"
								}
								mygoui.Text(t(p.s.tr, p.lang, metaKey)).Style(style.FontSize(12), style.Dynamic(func() style.Attr {
									return style.TextColor(TokensFor(mygoui.Current().Theme().Dark).TextMuted)
								}))
							} else if item.Spec.SizeBytes > 0 {
								mygoui.Text(t(p.s.tr, p.lang, "settings.omni.modelSizeApprox", formatOmniBytes(item.Spec.SizeBytes))).Style(style.FontSize(12), style.Dynamic(func() style.Attr {
									return style.TextColor(TokensFor(mygoui.Current().Theme().Dark).TextMuted)
								}))
							}
						}, style.Gap(6), style.Wrap(true))

						mygoui.Text(omniModelSpecText(p.s.tr, p.lang, item.Spec.ID)).Style(mutedTextStyle)
					})

					switch {
					case isInUse:
						statusBadge(t(p.s.tr, p.lang, "settings.omni.modelInUse"), toneAccent)
					case isSelected:
						mygoui.Text(t(p.s.tr, p.lang, "settings.omni.modelSelected")).Style(
							style.FontSize(12),
							style.FontWeight(style.Semibold),
							style.NoWrap(true),
							style.Dynamic(func() style.Attr {
								return style.TextColor(TokensFor(mygoui.Current().Theme().Dark).Accent)
							}),
						)
					case item.Installed:
						mygoui.Button(t(p.s.tr, p.lang, "settings.omni.useModel")).
							Label(t(p.s.tr, p.lang, "settings.omni.useModel") + " " + name).
							Disabled(func() bool { return p.actionBusy.Get() != "" }).
							OnClick(func() { p.persistModelSelection(item.Spec.ID) })
					default:
						btn := mygoui.Button(t(p.s.tr, p.lang, "settings.omni.downloadModel")).
							Label(t(p.s.tr, p.lang, "settings.omni.downloadModel") + " " + name).
							OnClick(func() { p.ensureAndEnable(item.Spec.ID) })
						if disableDownload {
							btn.Disabled(true)
						}
					}
				})
			}
		})
	})
}

func (p *omniPanelController) renderAdvancedSettings() {
	idleOpts := omniIdleTimeoutOptions(p.s.tr, p.lang)
	mirrorOpts := omniMirrorOptions(p.s.tr, p.lang)

	mygoui.Column().Style(
		style.Padding(12, 14),
		style.Radius(8),
		style.Gap(10),
		style.Dynamic(func() style.Attr {
			return style.Background(TokensFor(mygoui.Current().Theme().Dark).CardSubtleBg)
		}),
	).Children(func() {
		omniRow(func() {
			mygoui.Text(t(p.s.tr, p.lang, "settings.omni.idleLabel")).Style(smallLabelStyle, style.Width(116))
			mygoui.Select(p.idleSelSig, optionLabels(idleOpts)).Label(t(p.s.tr, p.lang, "settings.omni.idleLabel")).Style(style.Grow(1))
		}, style.Justify(style.SpaceBetween), style.Wrap(true))

		omniRow(func() {
			mygoui.Text(t(p.s.tr, p.lang, "settings.omni.mirrorLabel")).Style(smallLabelStyle, style.Width(116))
			mygoui.Select(p.mirrorSelSig, optionLabels(mirrorOpts)).Label(t(p.s.tr, p.lang, "settings.omni.mirrorLabel")).Style(style.Grow(1))
		}, style.Justify(style.SpaceBetween), style.Wrap(true))

		mygoui.Divider()

		omniRow(func() {
			omniRow(func() {
				mygoui.Button(t(p.s.tr, p.lang, "settings.omni.restartService")).
					Label(t(p.s.tr, p.lang, "settings.omni.restartService")).
					Disabled(func() bool { return p.s.opts.Omni == nil || p.actionBusy.Get() != "" || !p.getInst().RuntimeInstalled }).
					OnClick(func() { p.restartService(true) })
				mygoui.Show(func() bool { return p.getStatus().Running }, func() {
					mygoui.Button(t(p.s.tr, p.lang, "settings.omni.stopService")).
						Label(t(p.s.tr, p.lang, "settings.omni.stopService")).
						Style(dangerButtonStyle).
						Disabled(func() bool { return p.s.opts.Omni == nil || p.actionBusy.Get() != "" }).
						OnClick(p.stopService)
				})
				mygoui.Show(func() bool { return strings.TrimSpace(p.getStatus().LogPath) != "" }, func() {
					mygoui.Button(t(p.s.tr, p.lang, "settings.omni.openLogs")).
						Label(t(p.s.tr, p.lang, "settings.omni.openLogs")).
						OnClick(p.openLogs)
				})
			}, style.Gap(8), style.Wrap(true))

			mygoui.Show(func() bool {
				inst := p.getInst()
				return inst.RuntimeInstalled && omniDisplayVersion(inst.RuntimeTag) != ""
			}, func() {
				mygoui.Text(func() string {
					return t(p.s.tr, p.lang, "settings.omni.runtimeVersion", omniDisplayVersion(p.getInst().RuntimeTag))
				}).Style(style.FontSize(11.5), style.Dynamic(func() style.Attr {
					return style.TextColor(TokensFor(mygoui.Current().Theme().Dark).TextSubtle)
				}))
			})
		}, style.Justify(style.SpaceBetween), style.Wrap(true))
	})
}

func omniStatusBadgeInfo(tr *i18n.Translator, lang domain.Language, inst stt.OmniInstallerSnapshot, st stt.OmniStatus, busy string) (string, badgeTone) {
	switch {
	case inst.Busy:
		return t(tr, lang, "settings.omni.statusDownloading"), toneInfo
	case !inst.RuntimeInstalled:
		return t(tr, lang, "settings.omni.statusNotInstalled"), toneInfo
	case st.CircuitOpen:
		return t(tr, lang, "settings.omni.statusCircuitOpen"), toneDanger
	case busy == "restarting" || st.State == stt.OmniStateStarting || st.State == stt.OmniStateRecovering:
		return t(tr, lang, "settings.omni.statusStarting"), toneInfo
	case st.Running || st.State == stt.OmniStateRunning:
		return t(tr, lang, "settings.omni.statusRunning"), toneSuccess
	case st.State == stt.OmniStateIdleUnloaded:
		return t(tr, lang, "settings.omni.statusIdleUnloaded"), toneNeutral
	default:
		return t(tr, lang, "settings.omni.statusStopped"), toneNeutral
	}
}

func omniProgressStageLabel(tr *i18n.Translator, lang domain.Language, stage stt.OmniInstallStage) string {
	switch stage {
	case stt.OmniStageProbingSource:
		return t(tr, lang, "settings.omni.stageProbing")
	case stt.OmniStageDownloadingRuntime:
		return t(tr, lang, "settings.omni.stageDownloadingRuntime")
	case stt.OmniStageExtractingRuntime:
		return t(tr, lang, "settings.omni.stageExtractingRuntime")
	case stt.OmniStageDownloadingModel:
		return t(tr, lang, "settings.omni.stageDownloadingModel")
	case stt.OmniStageVerifying:
		return t(tr, lang, "settings.omni.stageVerifying")
	default:
		return t(tr, lang, "settings.omni.statusDownloading")
	}
}

func omniProgressDetail(tr *i18n.Translator, lang domain.Language, pr stt.OmniInstallProgress) string {
	var parts []string
	if pr.TotalBytes > 0 {
		dl := formatOmniBytes(pr.DownloadedBytes)
		tot := formatOmniBytes(pr.TotalBytes)
		if pr.FileCount > 1 && pr.FileIndex > 0 {
			parts = append(parts, t(tr, lang, "settings.omni.downloadProgressFiles", dl, tot, pr.FileIndex, pr.FileCount))
		} else {
			parts = append(parts, t(tr, lang, "settings.omni.downloadProgressSize", dl, tot))
		}
	}
	if pr.SpeedBPS > 0 {
		parts = append(parts, t(tr, lang, "settings.omni.downloadSpeed", formatOmniBytes(int64(pr.SpeedBPS))))
	}
	if pr.File != "" && len(parts) == 0 {
		parts = append(parts, pr.File)
	}
	return strings.Join(parts, " · ")
}

func omniDisplayVersion(tag string) string {
	v := strings.TrimSpace(tag)
	return strings.TrimPrefix(v, "voxt-")
}

func omniFriendlyExitReason(tr *i18n.Translator, lang domain.Language, lastExitReason, lastError string) string {
	combined := strings.ToLower(strings.TrimSpace(lastExitReason + " " + lastError))
	switch {
	case strings.Contains(combined, "stall") || strings.Contains(combined, "timeout") || strings.Contains(combined, "timed out"):
		return t(tr, lang, "settings.omni.exitReasonTimeout")
	case strings.Contains(combined, "startup") || strings.Contains(combined, "rollback"):
		return t(tr, lang, "settings.omni.exitReasonStartFailed")
	case strings.Contains(combined, "abort") || strings.Contains(combined, "sigabrt") || strings.Contains(combined, "sigkill") || strings.Contains(combined, "sigsegv") || strings.Contains(combined, "crash"):
		return t(tr, lang, "settings.omni.exitReasonAborted")
	default:
		return ""
	}
}

func omniFriendlyModelName(id string) string {
	switch strings.ToLower(strings.TrimSpace(id)) {
	case "qwen3-asr-1.7b-4bit":
		return "Qwen3-ASR 1.7B · 4-bit"
	case "qwen3-asr-1.7b-8bit":
		return "Qwen3-ASR 1.7B · 8-bit"
	case "qwen3-asr-0.6b-4bit":
		return "Qwen3-ASR 0.6B · 4-bit"
	case "qwen3-asr-0.6b-8bit":
		return "Qwen3-ASR 0.6B · 8-bit"
	default:
		return id
	}
}

func omniModelSpecText(tr *i18n.Translator, lang domain.Language, id string) string {
	switch strings.ToLower(strings.TrimSpace(id)) {
	case "qwen3-asr-1.7b-4bit":
		return t(tr, lang, "settings.omni.model17b4Spec")
	case "qwen3-asr-1.7b-8bit":
		return t(tr, lang, "settings.omni.model17b8Spec")
	case "qwen3-asr-0.6b-4bit":
		return t(tr, lang, "settings.omni.model06b4Spec")
	case "qwen3-asr-0.6b-8bit":
		return t(tr, lang, "settings.omni.model06b8Spec")
	default:
		return ""
	}
}

func omniLanguageOptions(tr *i18n.Translator, lang domain.Language) []selectOption {
	opts := append([]selectOption(nil), cloudSTTLanguageOptions(lang)...)
	if len(opts) > 0 {
		opts[0].Label = t(tr, lang, "settings.sttAutoMultilingual")
	}
	return opts
}

func omniIdleTimeoutOptions(tr *i18n.Translator, lang domain.Language) []selectOption {
	return []selectOption{
		{Label: t(tr, lang, "settings.omni.idle5m"), Value: "300"},
		{Label: t(tr, lang, "settings.omni.idle10m"), Value: "600"},
		{Label: t(tr, lang, "settings.omni.idle30m"), Value: "1800"},
		{Label: t(tr, lang, "settings.omni.idleNever"), Value: "-1"},
	}
}

func omniIdleConfigValue(seconds int) string {
	switch {
	case seconds < 0:
		return "-1"
	case seconds == 300:
		return "300"
	case seconds == 1800:
		return "1800"
	default:
		return "600"
	}
}

func omniParseIdleConfigValue(val string) int {
	switch val {
	case "300":
		return 300
	case "1800":
		return 1800
	case "-1":
		return -1
	default:
		return 600
	}
}

func omniMirrorOptions(tr *i18n.Translator, lang domain.Language) []selectOption {
	return []selectOption{
		{Label: t(tr, lang, "settings.omni.mirrorAuto"), Value: "auto"},
		{Label: t(tr, lang, "settings.omni.mirrorHF"), Value: "huggingface"},
		{Label: t(tr, lang, "settings.omni.mirrorMirror"), Value: "mirror"},
	}
}

func omniMirrorConfigValue(mode string) string {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "huggingface":
		return "huggingface"
	case "mirror":
		return "mirror"
	default:
		return "auto"
	}
}

func formatOmniBytes(n int64) string {
	if n <= 0 {
		return "0 B"
	}
	const (
		kb = 1024.0
		mb = kb * 1024.0
		gb = mb * 1024.0
	)
	f := float64(n)
	switch {
	case f >= gb:
		return fmt.Sprintf("%.1f GB", f/gb)
	case f >= mb:
		return fmt.Sprintf("%.1f MB", f/mb)
	case f >= kb:
		return fmt.Sprintf("%.0f KB", f/kb)
	default:
		return fmt.Sprintf("%d B", n)
	}
}

func omniRow(fn func(), attrs ...style.Attr) {
	base := []style.Attr{style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(8)}
	mygoui.Row().Style(append(base, attrs...)...).Children(fn)
}

func omniAccentBox(padV, padH float32) style.Attr {
	return style.Of(style.Padding(padV, padH), style.Radius(8), style.BorderWidth(1), style.Dynamic(func() style.Attr {
		tk := TokensFor(mygoui.Current().Theme().Dark)
		return style.Of(style.Background(tk.AccentSoft), style.BorderColor(tk.Accent.Alpha(0.28)))
	}))
}
