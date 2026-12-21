package ui

import (
	"context"
	"errors"
	"fmt"
	"log"
	"math"
	"strings"
	"time"

	"github.com/egoist/mygo/style"
	mygoui "github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/agentcli"
	"github.com/ybbapp/mypeless/internal/codexrpc"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/i18n"
	"github.com/ybbapp/mypeless/internal/updater"
)

func renderSettingsPage(s *appState, lang domain.Language, page Page) {
	label := func(key string) string { return t(s.tr, lang, key) }
	tab := mygoui.NewSignal(0)
	qrExpanded := mygoui.NewSignal(false)
	mygoui.Column().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
		if page == PageAgent {
			tab = s.agentTab
			mygoui.Tabs(tab, label("agent.session"), label("agent.schedule")).Style(style.Padding(8, 24))
		}
		if page == PageSystem {
			tab = s.settingsTab
			mygoui.Tabs(tab, label("nav.general"), label("nav.permissions"), label("nav.sync")).Style(style.Padding(8, 24))
		}
		if page == PageHistory {
			mygoui.Tabs(tab, label("nav.records"), label("usage.title")).Style(style.Padding(8, 24))
		}
		mygoui.DynamicOn(tab.Get, func(index int) {
			if page == PageHistory && index == 0 {
				renderHistoryPage(s, lang)
				return
			}
			mygoui.ScrollView().Style(style.Width(style.Fill), style.Grow(1)).Children(func() {
				mygoui.Column().Style(style.Width(style.Fill), style.Padding(20, 24, 84, 24), style.Gap(16)).Children(func() {
					if page == PageSystem && index == 2 {
						mygoui.Show(func() bool { return s.snap.Get().Sync.EndpointPending }, func() {
							mygoui.Text(func() string {
								settings := s.snap.Get().Settings
								return t(s.tr, lang, "sync.endpointPending", settings.STT.BaseURL, settings.LLM.BaseURL)
							}).Style(mutedTextStyle)
							mygoui.Button(t(s.tr, lang, "sync.approve")).OnClick(func() {
								reviewed := s.snap.Peek().Settings
								if controller, ok := s.ctrl.(interface {
									ApproveEndpoints(context.Context, domain.Settings) error
								}); ok {
									s.runSync(func(ctx context.Context) error { return controller.ApproveEndpoints(ctx, reviewed) }, nil)
								}
							})
						})
						renderSyncCard(s, lang)
						renderSettingsAboutCard(s, lang)
						return
					}
					if page == PageHistory {
						if s.opts.UsageSummary != nil {
							renderUsageCard(s, lang)
						} else {
							mygoui.Text(label("usage.empty")).Style(mutedTextStyle)
						}
						return
					}
					mygoui.DynamicOn(s.settingsRevision.Get, func(int) {
						switch page {
						case PageSystem:
							if index == 1 {
								renderSettingsPermissions(s, lang)
							} else {
								renderSettingsPrimaryHotkeyCard(s, lang)
								renderSettingsAppearanceCard(s, lang)
								mygoui.Column().Style(cardStyle, style.Gap(12)).Children(func() { renderOutputOptions(s, lang) })
							}
						case PagePolish:
							renderSettingsAIPolishCard(s, lang)
						case PageAgent:
							renderAgentPage(s, lang, index)
						case PageScenes:
							renderSettingsProfileAndVocabCard(s, lang)
							renderSceneRules(s, lang)
						default:
							renderSettingsSpeech(s, lang, qrExpanded)
						}
					})
				})
			})
		})
	})
}

func renderSavePill(s *appState, lang domain.Language) {
	mygoui.Show(s.settingsDirty, func() {
		save := func() {
			if !s.syncBusy.Peek() && s.settingsDirty.Peek() {
				s.syncBusy.Set(true)
				s.updateSettingsWithError(s.settingsDraft.Peek(), func() {
					s.syncBusy.Set(false)
					s.toast(t(s.tr, lang, "draft.saved"))
				}, func() { s.syncBusy.Set(false) })
			}
		}
		mygoui.Shortcut(mygoui.Cmd, mygoui.KeyS, save)
		mygoui.Row().Style(style.Position(style.Absolute), style.Bottom(16), style.Left(0), style.Right(0), style.Justify(style.Center)).Children(func() {
			mygoui.Row().Style(cardStyle, style.MaxWidth(500), style.Radius(12), style.Shadow(toastFloatingShadows), style.Padding(6, 10), style.Gap(8), style.Align(style.Center)).Children(func() {
				mygoui.Box().Style(style.Width(7), style.Height(7), style.Radius(4), style.Background(currentTokens().Warning))
				mygoui.Text(func() string {
					if s.page.Get() != s.dirtyPage {
						return t(s.tr, lang, "draft.page", pageTitleFor(s.tr, lang, s.dirtyPage))
					}
					return t(s.tr, lang, "settings.unsavedChanges")
				}).Style(style.FontSize(12), style.SingleLine(true), style.Cursor(style.CursorPointer)).OnClick(func() { s.page.Set(s.dirtyPage) })
				mygoui.Button(t(s.tr, lang, "draft.discard")).Disabled(s.syncBusy.Get).OnClick(func() {
					s.clearSecretDrafts()
					s.replaceSettingsDraft(s.snap.Peek().Settings)
					s.settingsDirty.Set(false)
				})
				mygoui.PrimaryButton(t(s.tr, lang, "draft.save")).Label(s.TPeek("accessibility.saveSettings")).Disabled(s.syncBusy.Get).OnClick(save)
			})
		})
	})
}

func soundCard(s *appState, target string) mygoui.Element {
	card := mygoui.Column().Style(cardStyle, style.Gap(12))
	if s.soundTarget == target {
		s.soundTarget = ""
		card.ScrollIntoView(mygoui.ScrollIntoViewOptions{Align: style.Start})
		highlight := mygoui.NewSignal(true)
		mygoui.OnCleanup(s.uiCtx.After(1100*time.Millisecond, func() { highlight.Set(false) }))
		card.Style(style.Dynamic(func() style.Attr {
			if highlight.Get() {
				return style.BorderColor(style.Palette.Accent)
			}
			return style.BorderColor(style.Palette.Border)
		}))
	}
	return card
}

func renderSettingsSpeech(s *appState, lang domain.Language, qrExpanded *mygoui.Signal[bool]) {
	draft := s.settingsDraft.Peek()

	mygoui.OnCleanup(func() {
		s.stopMicTest()
	})

	// Audio device selector
	devNameForID := func(id string) string {
		if id == "" {
			return t(s.tr, lang, "settings.systemDefault")
		}
		for _, d := range s.audioDevs.Peek() {
			if d.ID == id {
				return audioDeviceName(s, lang, d)
			}
		}
		return id
	}
	devOptions := mygoui.NewMemoFunc(func() []string {
		devs := s.audioDevs.Get()
		out := []string{t(s.tr, lang, "settings.systemDefault")}
		for _, d := range devs {
			out = append(out, audioDeviceName(s, lang, d))
		}
		return out
	}, nil)
	devSelected := mygoui.NewSignal(devNameForID(draft.AudioDeviceID))
	watchChange(func() string {
		_ = s.audioDevs.Get()
		return devNameForID(s.settingsDraft.Get().AudioDeviceID)
	}, devSelected.Set)
	watchChange(devSelected.Get, func(name string) {
		if name == devNameForID(s.settingsDraft.Peek().AudioDeviceID) {
			return
		}
		id := ""
		if name != t(s.tr, lang, "settings.systemDefault") {
			for _, d := range s.audioDevs.Peek() {
				if audioDeviceName(s, lang, d) == name {
					id = d.ID
					break
				}
			}
		}
		s.settingsDraft.Update(func(cfg domain.Settings) domain.Settings { cfg.AudioDeviceID = id; return cfg })
		s.settingsDirty.Set(true)
	})

	// Card 1: Minimal Microphone Card
	soundCard(s, "mic").Children(func() {
		mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Justify(style.SpaceBetween), style.Gap(10)).Children(func() {
			mygoui.Text(t(s.tr, lang, "settings.audioInput")).Style(sectionTitleStyle)
			mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(8), style.NoShrink(true)).Children(func() {
				mygoui.Select(devSelected, devOptions).Label(t(s.tr, lang, "settings.audioInput"))
				mygoui.Button(t(s.tr, lang, "scenes.refresh")).OnClick(s.refreshAudioDevices)
				mygoui.Button(func() string {
					if s.micTesting.Get() {
						return t(s.tr, lang, "settings.micTestStop")
					}
					return t(s.tr, lang, "settings.micTestStart")
				}).
					Label(s.TPeek("accessibility.testMic")).
					Disabled(func() bool {
						return !s.micTesting.Get() && (!s.audioDevsLoaded.Get() || len(s.audioDevs.Get()) == 0)
					}).
					Style(style.Dynamic(func() style.Attr {
						if s.micTesting.Get() {
							tk := TokensFor(mygoui.Current().Theme().Dark)
							return style.Of(style.Background(tk.AccentSoft), style.BorderColor(tk.Accent), style.TextColor(tk.Accent))
						}
						return style.Attr{}
					})).
					OnClick(func() {
						s.toggleMicTest(s.settingsDraft.Peek().AudioDeviceID)
					})
			})
		})

		renderMicLevelMeter(s, lang)
		draftSwitch(s, "settings.autoStopOnSilence", draft.AutoStopOnSilence, func(c *domain.Settings, v bool) { c.AutoStopOnSilence = v })
	})

	renderPhoneMicPanel(s, lang, true, qrExpanded)

	// Card 2: Speech-to-Text (Engine + Language + Model only; zero server/key forms)
	providers := []domain.STTProvider{
		domain.STTAppleSpeech,
		domain.STTSGLangOmni,
		domain.STTOMLX,
		domain.STTOpenAI,
		domain.STTDeepgram,
		domain.STTAssemblyAI,
		domain.STTAliyun,
		domain.STTVolcengine,
	}
	provNames := make([]string, len(providers))
	for i, p := range providers {
		provNames[i] = sttProviderName(s.tr, lang, p)
	}
	provSelected := mygoui.NewSignal(sttProviderName(s.tr, lang, draft.STT.Provider))
	sttOnDeviceSig := mygoui.NewSignal(draft.STT.RequireOnDevice)

	watchChange(provSelected.Get, func(name string) {
		for i, n := range provNames {
			if n == name {
				p := providers[i]
				s.settingsDraft.Update(func(cfg domain.Settings) domain.Settings {
					applySTTProviderDefaults(&cfg.STT, p, lang)
					return cfg
				})
				s.sttKeyDraft.Set("")
				s.settingsDirty.Set(true)

				break
			}
		}
	})
	watchChange(sttOnDeviceSig.Get, func(v bool) {
		s.settingsDraft.Update(func(c domain.Settings) domain.Settings { c.STT.RequireOnDevice = v; return c })
		s.settingsDirty.Set(true)
	})

	soundCard(s, "engine").Children(func() {
		mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Justify(style.SpaceBetween), style.Gap(10)).Children(func() {
			mygoui.Text(t(s.tr, lang, "settings.speechToText")).Style(sectionTitleStyle)
			mygoui.Select(provSelected, provNames).Label(t(s.tr, lang, "settings.provider"))
		})

		mygoui.DynamicOn(func() domain.STTProvider { return s.settingsDraft.Get().STT.Provider }, func(prov domain.STTProvider) {
			if prov == domain.STTAppleSpeech || prov == "" {
				appleLangs := appleSpeechLanguageOptions(lang)
				curLoc := normalizeAppleSpeechLocale(s.settingsDraft.Peek().STT.Language, lang)
				appleLangSel := mygoui.NewSignal(labelForOption(appleLangs, curLoc))
				watchChange(appleLangSel.Get, func(lbl string) {
					if val, ok := valueForOption(appleLangs, lbl); ok {
						s.settingsDraft.Update(func(c domain.Settings) domain.Settings { c.STT.Language = val; return c })
						s.settingsDirty.Set(true)
					}
				})

				mygoui.Column().Style(style.Gap(10)).Children(func() {
					mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(8)).Children(func() {
						statusBadge(t(s.tr, lang, "settings.sttAppleBadge"), toneSuccess)
						mygoui.Text(t(s.tr, lang, "settings.sttAppleSummary")).Style(mutedTextStyle, style.Grow(1), style.Width(0))
					})
					mygoui.Divider()
					mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Justify(style.SpaceBetween), style.Gap(10)).Children(func() {
						mygoui.Text(t(s.tr, lang, "settings.sttLanguage")).Style(smallLabelStyle)
						mygoui.Select(appleLangSel, optionLabels(appleLangs)).Label(t(s.tr, lang, "settings.sttLanguage"))
					})
					mygoui.Divider()
					renderSTTQuickLanguagesSection(s, lang)
					mygoui.Divider()
					settingSwitchRow(t(s.tr, lang, "settings.onDeviceOnly"), t(s.tr, lang, "settings.onDeviceOnlyHint"), sttOnDeviceSig)
					mygoui.Divider()
					renderLocalSTTRecommendationCallout(s, lang, func() {
						provSelected.Set(sttProviderName(s.tr, lang, domain.STTSGLangOmni))
					})
				})
				return
			}

			if prov == domain.STTSGLangOmni {
				mygoui.Text(t(s.tr, lang, "settings.omni.engineSummary")).Style(mutedTextStyle)
				return
			}

			if prov == domain.STTOMLX {

				return
			}

			cloudLangs := cloudSTTLanguageOptions(lang)
			cloudLangSel := mygoui.NewSignal(labelForOption(cloudLangs, s.settingsDraft.Peek().STT.Language))
			watchChange(cloudLangSel.Get, func(lbl string) {
				if val, ok := valueForOption(cloudLangs, lbl); ok {
					s.settingsDraft.Update(func(c domain.Settings) domain.Settings { c.STT.Language = val; return c })
					s.settingsDirty.Set(true)
				}
			})

			mygoui.Column().Style(subtleCardStyle, style.Gap(10)).Children(func() {
				// Language (defaults to auto multilingual / mixed CN-EN)
				mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Justify(style.SpaceBetween), style.Gap(10)).Children(func() {
					mygoui.Text(t(s.tr, lang, "settings.sttLanguage")).Style(smallLabelStyle)
					mygoui.Select(cloudLangSel, optionLabels(cloudLangs)).Label(t(s.tr, lang, "settings.sttLanguage"))
				})

				// Model
				if modelOpts := sttModelOptions(prov); len(modelOpts) > 0 {
					curModel := s.settingsDraft.Peek().STT.Model
					if strings.TrimSpace(curModel) == "" {
						curModel = sttDefaultModel(prov)
					}
					modelSel := mygoui.NewSignal(labelForOption(modelOpts, curModel))
					watchChange(modelSel.Get, func(lbl string) {
						if val, ok := valueForOption(modelOpts, lbl); ok {
							s.settingsDraft.Update(func(c domain.Settings) domain.Settings { c.STT.Model = val; return c })
							s.settingsDirty.Set(true)
						}
					})
					mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Justify(style.SpaceBetween), style.Gap(10)).Children(func() {
						mygoui.Text(t(s.tr, lang, "settings.model")).Style(smallLabelStyle)
						mygoui.Select(modelSel, optionLabels(modelOpts)).Label("STT " + t(s.tr, lang, "settings.model"))
					})
				}

				// Provider-specific required selector: Aliyun region / Volcengine resource ID
				if prov == domain.STTAliyun {
					regionOpts := aliyunRegionOptions(lang)
					curRegion := s.settingsDraft.Peek().STT.Region
					if strings.TrimSpace(curRegion) == "" {
						curRegion = "cn-beijing"
					}
					regionSel := mygoui.NewSignal(labelForOption(regionOpts, curRegion))
					watchChange(regionSel.Get, func(lbl string) {
						if val, ok := valueForOption(regionOpts, lbl); ok {
							s.settingsDraft.Update(func(c domain.Settings) domain.Settings { c.STT.Region = val; return c })
							s.settingsDirty.Set(true)
						}
					})
					mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Justify(style.SpaceBetween), style.Gap(10)).Children(func() {
						mygoui.Text(t(s.tr, lang, "settings.aliyunQwenRegion")).Style(smallLabelStyle)
						mygoui.Select(regionSel, optionLabels(regionOpts)).Label(t(s.tr, lang, "settings.aliyunQwenRegion"))
					})
				}

				if prov == domain.STTVolcengine {
					resOpts := volcengineResourceOptions(lang)
					curRes := s.settingsDraft.Peek().STT.ResourceID
					if strings.TrimSpace(curRes) == "" {
						curRes = "volc.seedasr.auc"
					}
					resSel := mygoui.NewSignal(labelForOption(resOpts, curRes))
					watchChange(resSel.Get, func(lbl string) {
						if val, ok := valueForOption(resOpts, lbl); ok {
							s.settingsDraft.Update(func(c domain.Settings) domain.Settings { c.STT.ResourceID = val; return c })
							s.settingsDirty.Set(true)
						}
					})
					mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Justify(style.SpaceBetween), style.Gap(10)).Children(func() {
						mygoui.Text(t(s.tr, lang, "settings.volcengineResourceId")).Style(smallLabelStyle)
						mygoui.Select(resSel, optionLabels(resOpts)).Label(t(s.tr, lang, "settings.volcengineResourceId"))
					})
				}

			})
		})
	})
	mygoui.DynamicOn(func() domain.STTProvider { return s.settingsDraft.Get().STT.Provider }, func(provider domain.STTProvider) {
		if provider == domain.STTSGLangOmni {
			renderOmniEngineCard(s, lang)
		} else if provider == domain.STTOMLX {
			renderOMLXEngineCard(s, lang)
		} else if isCloudSTTProvider(provider) {
			renderSettingsCloudSTTKeysCard(s, lang)
		}
	})
}

func formatLLMConnectionError(tr *i18n.Translator, lang domain.Language, err error) string {
	switch {
	case errors.Is(err, codexrpc.ErrCodexIsolationFailed):
		return t(tr, lang, "settings.llmCodexIsolationError")
	case errors.Is(err, codexrpc.ErrCodexUnavailable):
		return t(tr, lang, "settings.llmCodexUnavailableError")
	default:
		return formatConnectionError(t(tr, lang, "settings.connectionFailed"), err)
	}
}

func codexEffortLabel(tr *i18n.Translator, lang domain.Language, effort string) string {
	switch strings.ToLower(strings.TrimSpace(effort)) {
	case "none":
		return t(tr, lang, "settings.llmCodexEffortNone")
	case "minimal":
		return t(tr, lang, "settings.llmCodexEffortMinimal")
	case "low":
		return t(tr, lang, "settings.llmCodexEffortLow")
	case "medium":
		return t(tr, lang, "settings.llmCodexEffortMedium")
	case "high":
		return t(tr, lang, "settings.llmCodexEffortHigh")
	default:
		return strings.TrimSpace(effort)
	}
}

func codexCatalogLabelMap(catalog codexrpc.ModelCatalog, extraModel string) map[string]string {
	type item struct {
		key         string
		id          string
		displayName string
		base        string
	}
	items := make([]item, 0, len(catalog.Models)+2)
	seen := make(map[string]bool, len(catalog.Models)+2)
	add := func(id, displayName string) {
		id = strings.TrimSpace(id)
		if id == "" || strings.EqualFold(id, string(domain.LLMCodex)) {
			return
		}
		key := strings.ToLower(id)
		if seen[key] {
			return
		}
		seen[key] = true
		base := domain.FormatModelDisplayName(id, displayName)
		items = append(items, item{
			key:         key,
			id:          id,
			displayName: displayName,
			base:        base,
		})
	}
	for _, m := range catalog.Models {
		add(m.ID, m.DisplayName)
	}
	add(extraModel, "")
	add(catalog.SelectedModel, catalog.SelectedDisplayName)

	baseCounts := make(map[string]int, len(items))
	for _, it := range items {
		if it.base != "" {
			baseCounts[strings.ToLower(it.base)]++
		}
	}

	labels := make(map[string]string, len(items))
	for _, it := range items {
		lbl := it.base
		if lbl != "" && baseCounts[strings.ToLower(lbl)] > 1 {
			if prefix, rest, ok := strings.Cut(it.id, "/"); ok && strings.TrimSpace(prefix) != "" && strings.TrimSpace(rest) != "" {
				prov := domain.FormatProviderDisplayName(prefix)
				if prov == "" {
					prov = strings.TrimSpace(prefix)
				}
				if prov != "" && !strings.EqualFold(prov, lbl) {
					lbl = lbl + " · " + prov
				}
			}
		}
		labels[it.key] = lbl
	}
	return labels
}

func codexDisplayNameForModel(catalog codexrpc.ModelCatalog, modelID string) string {
	id := strings.TrimSpace(modelID)
	labels := codexCatalogLabelMap(catalog, id)
	if id == "" || strings.EqualFold(id, string(domain.LLMCodex)) {
		if sm := strings.TrimSpace(catalog.SelectedModel); sm != "" {
			if lbl := labels[strings.ToLower(sm)]; lbl != "" {
				return lbl
			}
		}
		if dn := strings.TrimSpace(catalog.SelectedDisplayName); dn != "" {
			return domain.FormatModelDisplayName(catalog.SelectedModel, dn)
		}
		if sm := strings.TrimSpace(catalog.SelectedModel); sm != "" {
			return domain.FormatModelDisplayName(sm, "")
		}
		return ""
	}
	if lbl := labels[strings.ToLower(id)]; lbl != "" {
		return lbl
	}
	return domain.FormatModelDisplayName(id, "")
}

func codexReadySummaryText(tr *i18n.Translator, lang domain.Language, cfg domain.Settings, catalog codexrpc.ModelCatalog) string {
	canvasOn := !cfg.CodexDisableLiveCanvas
	policyTag := t(tr, lang, "settings.llmCodexPolicyTagReuse")
	if cfg.EffectiveCodexContextPolicy() == domain.CodexContextPerDictation {
		policyTag = t(tr, lang, "settings.llmCodexPolicyTagFresh")
	}
	explicitModel := strings.TrimSpace(cfg.LLM.Model)
	if strings.EqualFold(explicitModel, string(domain.LLMCodex)) {
		explicitModel = ""
	}
	if explicitModel != "" {
		name := codexDisplayNameForModel(catalog, explicitModel)
		if canvasOn {
			return t(tr, lang, "settings.llmCodexReadyCustom", name, policyTag)
		}
		return t(tr, lang, "settings.llmCodexReadyCustomNoCanvas", name)
	}
	autoName := codexDisplayNameForModel(catalog, "")
	if autoName != "" {
		if canvasOn {
			return t(tr, lang, "settings.llmCodexReadyAuto", autoName, policyTag)
		}
		return t(tr, lang, "settings.llmCodexReadyAutoNoCanvas", autoName)
	}
	if canvasOn {
		return t(tr, lang, "settings.llmCodexReadyPending", policyTag)
	}
	return t(tr, lang, "settings.llmCodexReadyPendingNoCanvas")
}

func codexContextPolicyOptions(tr *i18n.Translator, lang domain.Language) []selectOption {
	return []selectOption{
		{Label: t(tr, lang, "settings.llmCodexContextReuse"), Value: string(domain.CodexContextReuse)},
		{Label: t(tr, lang, "settings.llmCodexContextPerDictation"), Value: string(domain.CodexContextPerDictation)},
	}
}

func codexModelSelectOptions(tr *i18n.Translator, lang domain.Language, catalog codexrpc.ModelCatalog, currentModel string) []selectOption {
	cur := strings.TrimSpace(currentModel)
	if strings.EqualFold(cur, string(domain.LLMCodex)) {
		cur = ""
	}
	labels := codexCatalogLabelMap(catalog, cur)
	autoName := codexDisplayNameForModel(catalog, "")
	autoLabel := t(tr, lang, "settings.llmCodexAutoPlain")
	if autoName != "" {
		autoLabel = t(tr, lang, "settings.llmCodexAutoOption", autoName)
	}
	opts := []selectOption{{Label: autoLabel, Value: ""}}
	seen := map[string]bool{}
	for _, m := range catalog.Models {
		id := strings.TrimSpace(m.ID)
		key := strings.ToLower(id)
		if id == "" || seen[key] {
			continue
		}
		seen[key] = true
		lbl := labels[key]
		if lbl == "" {
			lbl = domain.FormatModelDisplayName(m.ID, m.DisplayName)
		}
		opts = append(opts, selectOption{
			Label: lbl,
			Value: id,
		})
	}
	if cur != "" && !seen[strings.ToLower(cur)] {
		lbl := labels[strings.ToLower(cur)]
		if lbl == "" {
			lbl = domain.FormatModelDisplayName(cur, "")
		}
		opts = append(opts, selectOption{
			Label: lbl,
			Value: cur,
		})
	}
	return opts
}

func codexEffortSelectOptions(tr *i18n.Translator, lang domain.Language, catalog codexrpc.ModelCatalog, currentModel string) []selectOption {
	autoEffort := strings.TrimSpace(catalog.SelectedEffort)
	curModel := strings.TrimSpace(currentModel)
	if curModel != "" && !strings.EqualFold(curModel, string(domain.LLMCodex)) {
		for _, m := range catalog.Models {
			if strings.EqualFold(m.ID, curModel) {
				autoEffort = ""
				for _, cand := range []string{"none", "minimal", "low"} {
					for _, sup := range m.SupportedEfforts {
						if strings.EqualFold(sup, cand) {
							autoEffort = cand
							break
						}
					}
					if autoEffort != "" {
						break
					}
				}
				if autoEffort == "" {
					autoEffort = m.DefaultReasoningEffort
				}
				break
			}
		}
	}
	autoLabel := t(tr, lang, "settings.llmCodexAutoPlain")
	if autoEffort != "" {
		autoLabel = t(tr, lang, "settings.llmCodexAutoOption", codexEffortLabel(tr, lang, autoEffort))
	}
	return []selectOption{
		{Label: autoLabel, Value: ""},
		{Label: t(tr, lang, "settings.llmCodexEffortNone"), Value: "none"},
		{Label: t(tr, lang, "settings.llmCodexEffortLow"), Value: "low"},
		{Label: t(tr, lang, "settings.llmCodexEffortMedium"), Value: "medium"},
		{Label: t(tr, lang, "settings.llmCodexEffortHigh"), Value: "high"},
	}
}

func renderSettingsAIPolishCard(s *appState, lang domain.Language) {
	draft := s.settingsDraft.Peek()
	codexAvailable := s.opts.CodexAvailable != nil && s.opts.CodexAvailable()

	autoPolish := mygoui.NewSignal(draft.AutoPolish)
	liveCanvas := mygoui.NewSignal(draft.LiveCanvas)
	codexLiveCanvas := mygoui.NewSignal(!draft.CodexDisableLiveCanvas)
	fastPathEnabled := mygoui.NewSignal(!draft.DisablePolishFastPath)
	minCharsSig := mygoui.NewSignal(float64(draft.EffectivePolishMinChars()))
	advancedOpen := mygoui.NewSignal(false)

	llmBaseURL := mygoui.NewSignal(draft.LLM.BaseURL)
	llmModel := mygoui.NewSignal(draft.LLM.Model)
	llmKeyInput := s.llmKeyDraft
	hasLLMKey := mygoui.NewSignal(false)
	llmTestMsg := mygoui.NewSignal("")
	llmTestOk := mygoui.NewSignal(false)
	fetchedModels := mygoui.NewSignalFunc([]string(nil), nil)
	codexCatalog := mygoui.NewSignalFunc(codexrpc.ModelCatalog{}, func(a, b codexrpc.ModelCatalog) bool { return false })
	codexCatalogRev := mygoui.NewSignal(0)
	codexProbed := false

	initPresetID := detectLLMPresetIDForConfig(draft.LLM, lang)
	selectedPresetID := mygoui.NewSignal(initPresetID)
	lastThirdParty := domain.LLMConfig{}
	if !draft.LLM.IsCodex() && (strings.TrimSpace(draft.LLM.Provider) != "" || strings.TrimSpace(draft.LLM.BaseURL) != "") {
		lastThirdParty = draft.LLM
	}

	probeCodex := func() {
		if codexProbed || !codexAvailable || s.opts.CodexCatalog == nil {
			return
		}
		codexProbed = true
		s.runAsync(func() {
			ctx, cancel := context.WithTimeout(s.ctx, 5*time.Second)
			defer cancel()
			cat, err := s.opts.CodexCatalog(ctx)
			if err != nil {
				log.Printf("probe codex catalog: %v", err)
				return
			}
			s.post(func() {
				codexCatalog.Set(cat)
				codexCatalogRev.Set(codexCatalogRev.Peek() + 1)
			})
		})
	}
	hasCodexFallback := func(list []domain.LLMConfig) bool {
		for _, fb := range list {
			if fb.IsCodex() {
				return true
			}
		}
		return false
	}
	if initPresetID == string(domain.LLMCodex) || hasCodexFallback(draft.LLM.Fallbacks) {
		probeCodex()
	}

	llmCredKey := draft.LLM.CredentialKey
	if llmCredKey == "" {
		llmCredKey = "llm.api_key"
	}
	if s.ctrl != nil {
		s.runAsync(func() {
			ok, err := s.ctrl.HasCredential(s.ctx, llmCredKey)
			s.post(func() { hasLLMKey.Set(err == nil && ok) })
		})
	}

	watchChange(autoPolish.Get, func(v bool) {
		s.settingsDraft.Update(func(c domain.Settings) domain.Settings { c.AutoPolish = v; return c })
		s.settingsDirty.Set(true)
	})
	watchChange(liveCanvas.Get, func(v bool) {
		s.settingsDraft.Update(func(c domain.Settings) domain.Settings { c.LiveCanvas = v; return c })
		s.settingsDirty.Set(true)
	})
	watchChange(codexLiveCanvas.Get, func(v bool) {
		s.settingsDraft.Update(func(c domain.Settings) domain.Settings { c.CodexDisableLiveCanvas = !v; return c })
		s.settingsDirty.Set(true)
	})
	watchChange(fastPathEnabled.Get, func(v bool) {
		s.settingsDraft.Update(func(c domain.Settings) domain.Settings { c.DisablePolishFastPath = !v; return c })
		s.settingsDirty.Set(true)
	})
	watchChange(minCharsSig.Get, func(v float64) {
		n := int(math.Round(v))
		if n <= 0 {
			n = -1
		}
		s.settingsDraft.Update(func(c domain.Settings) domain.Settings { c.PolishMinChars = n; return c })
		s.settingsDirty.Set(true)
	})
	watchChange(llmBaseURL.Get, func(v string) {
		if selectedPresetID.Peek() == string(domain.LLMCodex) {
			return
		}
		trimmed := strings.TrimSpace(v)
		lastThirdParty.BaseURL = trimmed
		s.settingsDraft.Update(func(c domain.Settings) domain.Settings { c.LLM.BaseURL = trimmed; return c })
		s.settingsDirty.Set(true)
	})
	watchChange(llmModel.Get, func(v string) {
		if selectedPresetID.Peek() == string(domain.LLMCodex) {
			return
		}
		trimmed := strings.TrimSpace(v)
		lastThirdParty.Model = trimmed
		s.settingsDraft.Update(func(c domain.Settings) domain.Settings { c.LLM.Model = trimmed; return c })
		s.settingsDirty.Set(true)
	})

	llmPresets := llmProviderPresetsWithCodex(lang, codexAvailable)
	llmPresetLabels := make([]string, len(llmPresets))
	for i, p := range llmPresets {
		llmPresetLabels[i] = p.Label
	}
	llmPresetSel := mygoui.NewSignal(detectLLMPresetLabelForConfigWithCodex(draft.LLM, lang, codexAvailable))

	applyPreset := func(p llmPreset) {
		llmKeyInput.Set("")
		fetchedModels.Set(nil)
		llmTestMsg.Set("")
		llmTestOk.Set(false)

		prevID := selectedPresetID.Peek()
		if prevID != string(domain.LLMCodex) {
			cur := s.settingsDraft.Peek().LLM
			if !cur.IsCodex() {
				lastThirdParty = cur
			}
		}

		selectedPresetID.Set(p.ID)
		switch {
		case p.ID == string(domain.LLMCodex):
			llmBaseURL.Set("")
			llmModel.Set("")
			s.settingsDraft.Update(func(c domain.Settings) domain.Settings {
				c.LLM.Provider = string(domain.LLMCodex)
				c.LLM.BaseURL = ""
				c.LLM.Model = ""
				c.LLM.ReasoningEffort = ""
				// Keep CredentialKey and LiveCanvas untouched so switching back
				// to a third-party provider preserves existing config.
				return c
			})
			probeCodex()
		case p.ID == "omlx":
			nextModel := ""
			if lastThirdParty.Provider == "omlx" && strings.TrimSpace(lastThirdParty.Model) != "" {
				nextModel = lastThirdParty.Model
			}
			llmBaseURL.Set("")
			llmModel.Set(nextModel)
			s.settingsDraft.Update(func(c domain.Settings) domain.Settings {
				c.LLM.Provider = "omlx"
				c.LLM.BaseURL = ""
				c.LLM.Model = nextModel
				c.LLM.ReasoningEffort = ""
				if c.LLM.CredentialKey == "" && lastThirdParty.CredentialKey != "" {
					c.LLM.CredentialKey = lastThirdParty.CredentialKey
				}
				return c
			})
		default:
			nextBaseURL := p.BaseURL
			nextModel := p.Model
			restoreSaved := strings.EqualFold(detectLLMPresetIDForConfig(lastThirdParty, lang), p.ID)
			if restoreSaved {
				if strings.TrimSpace(lastThirdParty.BaseURL) != "" {
					nextBaseURL = lastThirdParty.BaseURL
				}
				if strings.TrimSpace(lastThirdParty.Model) != "" {
					nextModel = lastThirdParty.Model
				}
			} else if p.ID == "custom" {
				nextBaseURL = ""
				nextModel = ""
			}
			llmBaseURL.Set(nextBaseURL)
			llmModel.Set(nextModel)
			s.settingsDraft.Update(func(c domain.Settings) domain.Settings {
				c.LLM.Provider = p.ID
				c.LLM.BaseURL = nextBaseURL
				c.LLM.Model = nextModel
				c.LLM.ReasoningEffort = ""
				if c.LLM.CredentialKey == "" && lastThirdParty.CredentialKey != "" {
					c.LLM.CredentialKey = lastThirdParty.CredentialKey
				}
				return c
			})
		}
		s.settingsDirty.Set(true)
	}

	watchChange(llmPresetSel.Get, func(lbl string) {
		for _, p := range llmPresets {
			if p.Label == lbl {
				applyPreset(p)
				break
			}
		}
	})

	runTestConnection := func(isCodex bool) {
		if s.ctrl == nil {
			return
		}
		cfg := s.settingsDraft.Peek().LLM
		if isCodex {
			cfg.Provider = string(domain.LLMCodex)
			cfg.BaseURL = ""
			if strings.EqualFold(strings.TrimSpace(cfg.Model), string(domain.LLMCodex)) {
				cfg.Model = ""
			}
		} else if cfg.Provider != "omlx" && cfg.CredentialKey == "" && hasLLMKey.Peek() {
			cfg.CredentialKey = llmCredKey
		}
		llmTestOk.Set(false)
		llmTestMsg.Set(t(s.tr, lang, "settings.healthChecking"))
		s.runAsync(func() {
			err := s.ctrl.TestLLMConnection(context.Background(), cfg)
			if err != nil {
				log.Printf("test LLM connection (%s, model=%s): %v", cfg.Provider, cfg.Model, err)
			}
			s.post(func() {
				if err != nil {
					llmTestOk.Set(false)
					llmTestMsg.Set(formatLLMConnectionError(s.tr, lang, err))
				} else {
					llmTestOk.Set(true)
					if isCodex {
						llmTestMsg.Set(t(s.tr, lang, "settings.llmCodexConnected"))
					} else {
						llmTestMsg.Set(t(s.tr, lang, "settings.connectionSuccess"))
					}
				}
			})
		})
	}

	switchAwayFromCodex := func() {
		targetID := "openai"
		if !lastThirdParty.IsCodex() && strings.TrimSpace(lastThirdParty.Provider) != "" {
			if candidate := detectLLMPresetIDForConfig(lastThirdParty, lang); candidate != string(domain.LLMCodex) {
				targetID = candidate
			}
		}
		for _, p := range llmPresets {
			if p.ID == targetID {
				llmPresetSel.Set(p.Label)
				return
			}
		}
		for _, p := range llmPresets {
			if p.ID != string(domain.LLMCodex) {
				llmPresetSel.Set(p.Label)
				return
			}
		}
	}

	icons := getIcons()
	mygoui.Column().Style(cardStyle, style.Width(style.Fill), style.Gap(14)).Children(func() {
		// Header row: icon + "AI Polish" + pure switch (no duplicate status badge or label)
		mygoui.Row().Style(
			style.Direction(style.Horizontal),
			style.Align(style.Center),
			style.Justify(style.SpaceBetween),
			style.Gap(10),
		).Children(func() {
			mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(8)).Children(func() {
				mygoui.Box().Style(
					style.Width(28),
					style.Height(28),
					style.Radius(8),
					style.Align(style.Center),
					style.Justify(style.Center),
					style.NoShrink(true),
					style.Dynamic(func() style.Attr {
						tone := toneNeutral
						if autoPolish.Get() {
							tone = toneAccent
						}
						fg, bg := toneColors(mygoui.Current().Theme().Dark, tone)
						return style.Of(style.Background(bg), style.TextColor(fg))
					}),
				).Children(func() {
					mygoui.Icon(icons.sparkle).Style(style.Width(15), style.Height(15))
				})
				mygoui.Text(t(s.tr, lang, "settings.aiPolish")).Style(sectionTitleStyle)
			})
			mygoui.Switch(autoPolish, "").Label(t(s.tr, lang, "settings.enableAiPolish"))
		})

		mygoui.Show(autoPolish, func() {
			mygoui.Divider()

			// 1. Unified AI Service selector + on-demand provider section
			mygoui.Column().Style(style.Gap(10)).Children(func() {
				mygoui.Row().Style(
					style.Direction(style.Horizontal),
					style.Align(style.Center),
					style.Justify(style.SpaceBetween),
					style.Gap(12),
				).Children(func() {
					mygoui.Text(t(s.tr, lang, "settings.llmService.provider")).Style(style.FontSize(13.5), style.FontWeight(style.Medium))
					mygoui.Select(llmPresetSel, llmPresetLabels).Label(t(s.tr, lang, "settings.llmService.provider"))
				})

				mygoui.DynamicOn(selectedPresetID.Get, func(presetID string) {
					if presetID == string(domain.LLMCodex) {
						if codexAvailable {
							// Minimal Codex ready state: built-in capability summary + Test Connection button
							mygoui.Row().Style(
								style.Direction(style.Horizontal),
								style.Align(style.Center),
								style.Justify(style.SpaceBetween),
								style.Gap(10),
								style.Wrap(true),
							).Children(func() {
								mygoui.Text(func() string {
									_ = codexCatalogRev.Get()
									return codexReadySummaryText(s.tr, lang, s.settingsDraft.Get(), codexCatalog.Peek())
								}).Style(mutedTextStyle, style.Grow(1), style.Width(0))
								mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(8), style.NoShrink(true)).Children(func() {
									mygoui.Show(func() bool { return llmTestMsg.Get() != "" && llmTestOk.Get() }, func() {
										reactiveStatusBadge(llmTestMsg.Get, func() badgeTone { return toneSuccess })
									})
									mygoui.Show(func() bool { return !advancedOpen.Get() }, func() {
										mygoui.Button(t(s.tr, lang, "settings.llmCodexChangeModel")).OnClick(func() {
											advancedOpen.Set(true)
										})
									})
									mygoui.Button(t(s.tr, lang, "onboarding.llm.testButton")).Label("Test LLM Connection").OnClick(func() {
										runTestConnection(true)
									})
								})
							})
							mygoui.Show(func() bool { return llmTestMsg.Get() != "" && !llmTestOk.Get() }, func() {
								mygoui.Text(llmTestMsg.Get).Style(
									style.FontSize(12),
									style.Dynamic(func() style.Attr {
										if llmTestMsg.Get() == t(s.tr, lang, "settings.healthChecking") {
											return style.TextColor(style.Palette.TextMuted)
										}
										fg, _ := toneColors(mygoui.Current().Theme().Dark, toneDanger)
										return style.TextColor(fg)
									}),
								)
							})
							return
						}

						// Codex selected but missing locally: gentle warning line + lightweight Switch button
						mygoui.Row().Style(
							style.Direction(style.Horizontal),
							style.Align(style.Center),
							style.Justify(style.SpaceBetween),
							style.Gap(12),
							style.Wrap(true),
						).Children(func() {
							mygoui.Text(t(s.tr, lang, "settings.llmCodexMissingHint")).Style(
								style.FontSize(12.5),
								style.Grow(1),
								style.Width(0),
								style.Dynamic(func() style.Attr {
									fg, _ := toneColors(mygoui.Current().Theme().Dark, toneWarning)
									return style.TextColor(fg)
								}),
							)
							mygoui.Button(t(s.tr, lang, "settings.llmCodexSwitchService")).OnClick(switchAwayFromCodex)
						})
						return
					}

					// Third-party provider inline configuration (zero outer box)
					mygoui.Column().Style(style.Gap(10)).Children(func() {
						if presetID == "omlx" {
							mygoui.Text(t(s.tr, lang, "settings.llmOmlxTip")).Style(mutedTextStyle)
						}

						if llmPresetNeedsBaseURL(presetID) {
							mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(10)).Children(func() {
								mygoui.Text(t(s.tr, lang, "settings.baseUrl")).Style(smallLabelStyle, style.Width(104))
								mygoui.TextInput(llmBaseURL).Placeholder("https://api.openai.com/v1").Label("LLM " + t(s.tr, lang, "settings.baseUrl")).Style(style.Grow(1))
							})
						}

						// Model + Fetch Models
						mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(10)).Children(func() {
							mygoui.Text(t(s.tr, lang, "settings.model")).Style(style.FontSize(13), style.FontWeight(style.Medium), style.Width(104))
							mygoui.TextInput(llmModel).
								Placeholder(func() string {
									return llmModelInputPlaceholder(s, lang)
								}).
								Label("LLM " + t(s.tr, lang, "settings.model")).
								Style(style.Grow(1))
							mygoui.Button(t(s.tr, lang, "settings.fetchModels")).OnClick(func() {
								if s.ctrl == nil {
									return
								}
								cfg := s.settingsDraft.Peek().LLM
								if cfg.Provider != "omlx" && cfg.CredentialKey == "" && hasLLMKey.Peek() {
									cfg.CredentialKey = llmCredKey
								}
								s.runAsync(func() {
									models, err := s.ctrl.ListLLMModels(context.Background(), cfg)
									if err != nil {
										log.Printf("fetch LLM models (%s): %v", cfg.BaseURL, err)
									}
									s.post(func() {
										if err != nil {
											s.toastError(err.Error())
											return
										}
										fetchedModels.Set(models)
										s.toast(t(s.tr, lang, "settings.modelsAvailable", len(models)))
									})
								})
							})
						})

						mygoui.Show(func() bool { return len(fetchedModels.Get()) > 0 }, func() {
							mygoui.Row().Style(style.Direction(style.Horizontal), style.Wrap(true), style.Gap(6)).Children(func() {
								mygoui.For(fetchedModels, func(m string) string { return m }, func(m string) {
									modelName := m
									mygoui.Button(modelName).Style(style.Padding(3, 10)).OnClick(func() {
										llmModel.Set(modelName)
									})
								})
							})
						})

						// API Key (Keychain) — hidden for oMLX and Codex
						if llmPresetNeedsAPIKey(presetID) {
							mygoui.Column().Style(style.Gap(6)).Children(func() {
								mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(8)).Children(func() {
									mygoui.Text(t(s.tr, lang, "settings.apiKey")).Style(style.FontSize(13), style.FontWeight(style.Medium), style.Width(104))
									mygoui.TextInput(llmKeyInput).Password(true).Placeholder(t(s.tr, lang, "settings.enterApiKey")).Label("LLM " + t(s.tr, lang, "settings.apiKey")).Style(style.Grow(1))
									mygoui.Button(trBi(lang, "Save Key", "保存密钥")).Label("Save LLM Key").OnClick(func() {
										val := llmKeyInput.Peek()
										if val == "" || s.ctrl == nil {
											return
										}
										key := s.settingsDraft.Peek().LLM.CredentialKey
										if key == "" {
											key = "llm.api_key"
											s.settingsDraft.Update(func(c domain.Settings) domain.Settings { c.LLM.CredentialKey = key; return c })
											s.settingsDirty.Set(true)
										}
										s.runAsync(func() {
											err := s.ctrl.SetCredential(s.ctx, key, []byte(val))
											s.post(func() {
												if err != nil {
													s.toastError(t(s.tr, lang, "settings.credentialSaveFailed", err.Error()))
													return
												}
												llmKeyInput.Set("")
												hasLLMKey.Set(true)
												s.toast(t(s.tr, lang, "settings.credentialSaved"))
											})
										})
									})
									mygoui.Show(hasLLMKey, func() {
										mygoui.Button(t(s.tr, lang, "settings.removeCredential")).Label("Remove LLM Key").Style(dangerButtonStyle).OnClick(func() {
											if s.ctrl == nil {
												return
											}
											key := s.settingsDraft.Peek().LLM.CredentialKey
											if key == "" {
												key = "llm.api_key"
											}
											s.runAsync(func() {
												if err := s.ctrl.DeleteCredential(s.ctx, key); err == nil {
													s.post(func() { hasLLMKey.Set(false) })
												}
											})
										})
									})
								})
								if presetID == "ollama" {
									mygoui.Text(t(s.tr, lang, "settings.llmOllamaKeyHint")).Style(mutedTextStyle)
								}
							})
						}

						// Test Connection + Key Status
						mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(10), style.Wrap(true)).Children(func() {
							mygoui.Button(t(s.tr, lang, "onboarding.llm.testButton")).Label("Test LLM Connection").OnClick(func() {
								runTestConnection(false)
							})
							mygoui.Show(func() bool { return llmPresetNeedsAPIKey(presetID) && hasLLMKey.Get() }, func() {
								statusBadge(t(s.tr, lang, "settings.credentialSaved"), toneSuccess)
							})
							mygoui.Show(func() bool { return llmTestMsg.Get() != "" }, func() {
								reactiveStatusBadge(llmTestMsg.Get, func() badgeTone {
									if llmTestOk.Get() {
										return toneSuccess
									}
									return toneDanger
								})
							})
						})
					})
				})

				// Lightweight inline warning for SenseVoiceSmall + local oMLX LLM (zero nested box)
				mygoui.Show(func() bool {
					cfg := s.settingsDraft.Get()
					return cfg.STT.Provider == domain.STTOMLX &&
						strings.EqualFold(strings.TrimSpace(cfg.STT.Model), "SenseVoiceSmall") &&
						strings.EqualFold(strings.TrimSpace(cfg.LLM.Provider), "omlx")
				}, func() {
					mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(6)).Children(func() {
						mygoui.Box().Style(
							style.Width(6),
							style.Height(6),
							style.Radius(3),
							style.NoShrink(true),
							style.Dynamic(func() style.Attr {
								fg, _ := toneColors(mygoui.Current().Theme().Dark, toneWarning)
								return style.Background(fg)
							}),
						)
						mygoui.Text(t(s.tr, lang, "settings.aiPolishSenseVoiceLocalWarning")).Style(
							style.FontSize(12),
							style.Grow(1),
							style.Width(0),
							style.Dynamic(func() style.Attr {
								fg, _ := toneColors(mygoui.Current().Theme().Dark, toneWarning)
								return style.TextColor(fg)
							}),
						)
					})
				})
			})

			// 2. Fallback models & priority failover
			mygoui.Divider()
			renderSettingsAIFallbackSection(s, lang, codexAvailable, codexCatalog, codexCatalogRev, probeCodex)

			// 3. Live caption calibration switch on main card ONLY for third-party providers.
			// For Codex, live calibration is a built-in default capability (toggle lives in Advanced).
			mygoui.Show(func() bool { return selectedPresetID.Get() != string(domain.LLMCodex) }, func() {
				mygoui.Column().Style(style.Gap(14)).Children(func() {
					mygoui.Divider()
					settingSwitchRow(
						t(s.tr, lang, "settings.liveCanvas"),
						t(s.tr, lang, "settings.liveCanvasDesc"),
						liveCanvas,
					)
				})
			})

			// 3. Restrained collapsible Advanced Settings (flat layout, zero box-in-box)
			mygoui.Divider()
			mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center)).Children(func() {
				mygoui.ButtonBase().
					Label(t(s.tr, lang, "settings.advancedPolishSettings")).
					OnClick(func() { advancedOpen.Set(!advancedOpen.Peek()) }).
					Style(
						style.Direction(style.Horizontal),
						style.Align(style.Center),
						style.Gap(4),
						style.Padding(2, 0),
						style.Cursor(style.CursorPointer),
					).
					Children(func() {
						mygoui.Text(func() string {
							if advancedOpen.Get() {
								return t(s.tr, lang, "settings.advancedPolishSettings") + " ▾"
							}
							return t(s.tr, lang, "settings.advancedPolishSettings") + " ▸"
						}).Style(style.FontSize(12.5), style.FontWeight(style.Medium), style.TextColor(style.Palette.TextMuted))
					})
			})

			mygoui.Show(advancedOpen, func() {
				mygoui.Column().Style(style.Gap(12), style.Padding(2, 0, 0, 0)).Children(func() {
					if codexAvailable {
						mygoui.Show(func() bool { return selectedPresetID.Get() == string(domain.LLMCodex) }, func() {
							mygoui.DynamicOn(func() int { return codexCatalogRev.Get() }, func(int) {
								cat := codexCatalog.Peek()
								curDraft := s.settingsDraft.Peek()
								modelOpts := codexModelSelectOptions(s.tr, lang, cat, curDraft.LLM.Model)
								curModelVal := strings.TrimSpace(curDraft.LLM.Model)
								if strings.EqualFold(curModelVal, string(domain.LLMCodex)) {
									curModelVal = ""
								}
								modelSel := mygoui.NewSignal(labelForOption(modelOpts, curModelVal))
								watchChange(modelSel.Get, func(lbl string) {
									if val, ok := valueForOption(modelOpts, lbl); ok {
										cur := strings.TrimSpace(s.settingsDraft.Peek().LLM.Model)
										if strings.EqualFold(cur, string(domain.LLMCodex)) {
											cur = ""
										}
										if val == cur {
											return
										}
										s.settingsDraft.Update(func(c domain.Settings) domain.Settings { c.LLM.Model = val; return c })
										s.settingsDirty.Set(true)
										codexCatalogRev.Set(codexCatalogRev.Peek() + 1)
									}
								})

								effortOpts := codexEffortSelectOptions(s.tr, lang, cat, curModelVal)
								curEffortVal := strings.ToLower(strings.TrimSpace(curDraft.LLM.ReasoningEffort))
								if curEffortVal == "auto" {
									curEffortVal = ""
								}
								effortSel := mygoui.NewSignal(labelForOption(effortOpts, curEffortVal))
								watchChange(effortSel.Get, func(lbl string) {
									if val, ok := valueForOption(effortOpts, lbl); ok {
										cur := strings.ToLower(strings.TrimSpace(s.settingsDraft.Peek().LLM.ReasoningEffort))
										if cur == "auto" {
											cur = ""
										}
										if val == cur {
											return
										}
										s.settingsDraft.Update(func(c domain.Settings) domain.Settings { c.LLM.ReasoningEffort = val; return c })
										s.settingsDirty.Set(true)
									}
								})

								policyOpts := codexContextPolicyOptions(s.tr, lang)
								policySel := mygoui.NewSignal(labelForOption(policyOpts, string(curDraft.EffectiveCodexContextPolicy())))
								watchChange(policySel.Get, func(lbl string) {
									if val, ok := valueForOption(policyOpts, lbl); ok {
										next := domain.CodexContextPolicy(val)
										if next == s.settingsDraft.Peek().EffectiveCodexContextPolicy() {
											return
										}
										s.settingsDraft.Update(func(c domain.Settings) domain.Settings { c.CodexContextPolicy = next; return c })
										s.settingsDirty.Set(true)
									}
								})

								mygoui.Column().Style(style.Gap(12)).Children(func() {
									mygoui.Row().Style(
										style.Direction(style.Horizontal),
										style.Align(style.Center),
										style.Justify(style.SpaceBetween),
										style.Gap(12),
									).Children(func() {
										mygoui.Text(t(s.tr, lang, "settings.llmCodexModel")).Style(style.FontSize(13), style.FontWeight(style.Medium))
										mygoui.Select(modelSel, optionLabels(modelOpts)).Label(t(s.tr, lang, "settings.llmCodexModel"))
									})
									mygoui.Row().Style(
										style.Direction(style.Horizontal),
										style.Align(style.Center),
										style.Justify(style.SpaceBetween),
										style.Gap(12),
									).Children(func() {
										mygoui.Text(t(s.tr, lang, "settings.llmCodexEffort")).Style(style.FontSize(13), style.FontWeight(style.Medium))
										mygoui.Select(effortSel, optionLabels(effortOpts)).Label(t(s.tr, lang, "settings.llmCodexEffort"))
									})
									mygoui.Row().Style(
										style.Direction(style.Horizontal),
										style.Align(style.Center),
										style.Justify(style.SpaceBetween),
										style.Gap(12),
									).Children(func() {
										mygoui.Text(t(s.tr, lang, "settings.llmCodexContextPolicy")).Style(style.FontSize(13), style.FontWeight(style.Medium), style.NoShrink(true))
										mygoui.Select(policySel, optionLabels(policyOpts)).Label(t(s.tr, lang, "settings.llmCodexContextPolicy"))
									})
									settingSwitchRow(
										t(s.tr, lang, "settings.liveCanvas"),
										t(s.tr, lang, "settings.liveCanvasDesc"),
										codexLiveCanvas,
									)
									mygoui.Divider()
								})
							})
						})
					}

					settingSwitchRow(
						t(s.tr, lang, "settings.polishFastPath"),
						t(s.tr, lang, "settings.polishFastPathDesc"),
						fastPathEnabled,
					)

					mygoui.Show(fastPathEnabled, func() {
						mygoui.Column().Style(style.Gap(5)).Children(func() {
							mygoui.Row().Style(
								style.Direction(style.Horizontal),
								style.Align(style.Center),
								style.Justify(style.SpaceBetween),
								style.Gap(10),
							).Children(func() {
								mygoui.Text(t(s.tr, lang, "settings.polishMinChars")).Style(style.FontSize(13), style.FontWeight(style.Medium))
								reactiveStatusBadge(func() string {
									n := int(math.Round(minCharsSig.Get()))
									if n <= 0 {
										return t(s.tr, lang, "settings.polishMinCharsOff")
									}
									return t(s.tr, lang, "settings.polishMinCharsValue", n)
								}, func() badgeTone {
									if int(math.Round(minCharsSig.Get())) <= 0 {
										return toneNeutral
									}
									return toneAccent
								})
							})
							mygoui.StepSlider(minCharsSig, 0, 100, 5).
								Label(t(s.tr, lang, "settings.polishMinChars")).
								Style(style.Width(style.Fill))
							mygoui.Row().Style(
								style.Direction(style.Horizontal),
								style.Align(style.Center),
								style.Justify(style.SpaceBetween),
							).Children(func() {
								mygoui.Text(t(s.tr, lang, "settings.polishMinCharsScaleMin")).Style(style.FontSize(10.5), style.TextColor(style.Palette.TextMuted))
								mygoui.Text(t(s.tr, lang, "settings.polishMinCharsScaleDefault", domain.DefaultPolishMinChars)).Style(style.FontSize(10.5), style.TextColor(style.Palette.TextMuted))
								mygoui.Text(t(s.tr, lang, "settings.polishMinCharsScaleMax")).Style(style.FontSize(10.5), style.TextColor(style.Palette.TextMuted))
							})
						})
					})

					mygoui.Divider()
					renderWritingOptions(s, lang)
				})
			})
		}, func() {
			mygoui.Text(t(s.tr, lang, "settings.aiPolishOffHint")).Style(mutedTextStyle)
		})
	})
}

const maxFallbackModels = 4

type llmCooldownController interface {
	ModelCooldowns() []domain.LLMModelCooldown
	ClearModelCooldown(key string)
	ClearAllModelCooldowns()
}

func fallbackLLMPresets(lang domain.Language, codexAvailable bool) []llmPreset {
	codexLbl := "Codex"
	if !codexAvailable {
		codexLbl = trBi(lang, "Codex (Missing)", "Codex（未安装）")
	}
	return []llmPreset{
		{ID: string(domain.LLMCodex), Label: codexLbl},
		{ID: "omlx", Label: "oMLX", Model: "Qwen3.5-4B"},
		{ID: "openai", Label: "OpenAI", BaseURL: "https://api.openai.com/v1", Model: "gpt-4o-mini"},
		{ID: "deepseek", Label: "DeepSeek", BaseURL: "https://api.deepseek.com/v1", Model: "deepseek-chat"},
		{ID: "openrouter", Label: "OpenRouter", BaseURL: "https://openrouter.ai/api/v1", Model: "openai/gpt-4o-mini"},
		{ID: "gemini", Label: "Gemini", BaseURL: "https://generativelanguage.googleapis.com/v1beta/openai", Model: "gemini-2.5-flash"},
		{ID: "custom", Label: trBi(lang, "Custom", "自定义")},
	}
}

func detectFallbackPresetID(cfg domain.LLMConfig) string {
	if cfg.IsCodex() {
		return string(domain.LLMCodex)
	}
	prov := strings.ToLower(strings.TrimSpace(cfg.Provider))
	switch prov {
	case "omlx", "openai", "deepseek", "openrouter", "gemini":
		return prov
	}
	normURL := strings.TrimRight(strings.ToLower(strings.TrimSpace(cfg.BaseURL)), "/")
	switch {
	case strings.Contains(normURL, "api.openai.com"):
		return "openai"
	case strings.Contains(normURL, "api.deepseek.com"):
		return "deepseek"
	case strings.Contains(normURL, "openrouter.ai"):
		return "openrouter"
	case strings.Contains(normURL, "generativelanguage.googleapis.com"):
		return "gemini"
	default:
		return "custom"
	}
}

func fallbackPresetByID(presets []llmPreset, id string) llmPreset {
	for _, p := range presets {
		if strings.EqualFold(p.ID, id) {
			return p
		}
	}
	return presets[len(presets)-1]
}

func fallbackCredentialSlot(fb, primary domain.LLMConfig, idx int) string {
	if k := strings.TrimSpace(fb.CredentialKey); k != "" {
		return k
	}
	pid := detectFallbackPresetID(fb)
	if !llmPresetNeedsAPIKey(pid) {
		return ""
	}
	if strings.EqualFold(strings.TrimSpace(primary.Provider), pid) && strings.TrimSpace(primary.CredentialKey) != "" {
		return strings.TrimSpace(primary.CredentialKey)
	}
	if pid == "custom" {
		return fmt.Sprintf("llm.fallback.%d", idx+2)
	}
	return "llm." + pid
}

func fallbackSaveCredentialSlot(fb, primary domain.LLMConfig, existing []domain.LLMConfig, idx int) string {
	slot := fallbackCredentialSlot(fb, primary, idx)
	rank := idx + 2
	shared := slot == ""
	if !shared {
		primarySlot := strings.TrimSpace(primary.CredentialKey)
		if primarySlot == "" && llmPresetNeedsAPIKey(detectFallbackPresetID(primary)) {
			primarySlot = "llm.api_key"
		}
		if primarySlot != "" && strings.EqualFold(primarySlot, slot) {
			shared = true
		}
	}
	if !shared {
		for j, other := range existing {
			if j == idx {
				continue
			}
			otherSlot := fallbackCredentialSlot(other, primary, j)
			if otherSlot != "" && strings.EqualFold(otherSlot, slot) {
				shared = true
				break
			}
		}
	}
	if !shared {
		return slot
	}
	used := map[string]bool{}
	if k := strings.TrimSpace(primary.CredentialKey); k != "" {
		used[strings.ToLower(k)] = true
	}
	for j, other := range existing {
		if j == idx {
			continue
		}
		if k := fallbackCredentialSlot(other, primary, j); k != "" {
			used[strings.ToLower(k)] = true
		}
	}
	base := fmt.Sprintf("llm.fallback.%d", rank)
	if !used[strings.ToLower(base)] {
		return base
	}
	for n := 2; n <= 16; n++ {
		cand := fmt.Sprintf("llm.fallback.%d.%d", rank, n)
		if !used[strings.ToLower(cand)] {
			return cand
		}
	}
	return base
}

func pickDistinctCodexFallbackModel(catalog codexrpc.ModelCatalog, primary domain.LLMConfig, existing []domain.LLMConfig, skipIdx int) string {
	used := map[string]bool{}
	mark := func(cfg domain.LLMConfig) {
		if !cfg.IsCodex() {
			return
		}
		m := strings.TrimSpace(cfg.Model)
		if strings.EqualFold(m, string(domain.LLMCodex)) {
			m = ""
		}
		if m == "" {
			used[""] = true
			if sm := strings.TrimSpace(catalog.SelectedModel); sm != "" {
				used[strings.ToLower(sm)] = true
			}
			return
		}
		used[strings.ToLower(m)] = true
	}
	mark(primary)
	for i, fb := range existing {
		if i == skipIdx {
			continue
		}
		mark(fb)
	}
	if primary.IsCodex() || used[""] {
		for _, m := range catalog.Models {
			id := strings.TrimSpace(m.ID)
			if id == "" || strings.EqualFold(id, string(domain.LLMCodex)) {
				continue
			}
			if !used[strings.ToLower(id)] {
				return id
			}
		}
	}
	return ""
}

func nextDefaultFallbackPreset(presets []llmPreset, primary domain.LLMConfig, existing []domain.LLMConfig, codexAvailable bool) llmPreset {
	used := map[string]bool{
		strings.ToLower(strings.TrimSpace(detectFallbackPresetID(primary))): true,
	}
	for _, fb := range existing {
		used[strings.ToLower(strings.TrimSpace(detectFallbackPresetID(fb)))] = true
	}
	order := []string{"deepseek", "openai", "openrouter", "gemini", "omlx", string(domain.LLMCodex), "custom"}
	for _, id := range order {
		if id == string(domain.LLMCodex) && !codexAvailable {
			continue
		}
		if !used[id] {
			return fallbackPresetByID(presets, id)
		}
	}
	return fallbackPresetByID(presets, "custom")
}

func fallbackCooldownOptions(tr *i18n.Translator, lang domain.Language) []selectOption {
	return []selectOption{
		{Label: t(tr, lang, "settings.aiFallbackCooldown1m"), Value: "60"},
		{Label: t(tr, lang, "settings.aiFallbackCooldown3m"), Value: "180"},
		{Label: t(tr, lang, "settings.aiFallbackCooldown5m"), Value: "300"},
		{Label: t(tr, lang, "settings.aiFallbackCooldown15m"), Value: "900"},
	}
}

func fallbackCooldownOptionValue(seconds int) string {
	switch {
	case seconds <= 0:
		return "300"
	case seconds <= 90:
		return "60"
	case seconds <= 240:
		return "180"
	case seconds <= 600:
		return "300"
	default:
		return "900"
	}
}

func formatCooldownRemaining(tr *i18n.Translator, lang domain.Language, d time.Duration) string {
	secs := int(math.Ceil(d.Seconds()))
	if secs < 1 {
		secs = 1
	}
	if secs < 60 {
		return t(tr, lang, "settings.aiFallbackDurationSeconds", secs)
	}
	mins := secs / 60
	remSecs := secs % 60
	if mins < 60 {
		if remSecs == 0 {
			return t(tr, lang, "settings.aiFallbackDurationMinutesExact", mins)
		}
		return t(tr, lang, "settings.aiFallbackDurationMinutes", mins, remSecs)
	}
	hours := mins / 60
	remMins := mins % 60
	return t(tr, lang, "settings.aiFallbackDurationHours", hours, remMins)
}

func formatCooldownModelName(cd domain.LLMModelCooldown) string {
	if label := domain.FormatModelWithProvider(cd.Provider, cd.Model, "", true); label != "" {
		return label
	}
	return cd.Key
}

func renderSettingsAIFallbackSection(
	s *appState,
	lang domain.Language,
	codexAvailable bool,
	codexCatalog *mygoui.Signal[codexrpc.ModelCatalog],
	codexCatalogRev *mygoui.Signal[int],
	probeCodex func(),
) {
	draft := s.settingsDraft.Peek()
	cooldownOpts := fallbackCooldownOptions(s.tr, lang)
	cooldownSel := mygoui.NewSignal(labelForOption(cooldownOpts, fallbackCooldownOptionValue(draft.LLM.FallbackCooldownSeconds)))
	watchChange(cooldownSel.Get, func(lbl string) {
		val, ok := valueForOption(cooldownOpts, lbl)
		if !ok {
			return
		}
		var secs int
		switch val {
		case "60":
			secs = 60
		case "180":
			secs = 180
		case "900":
			secs = 900
		default:
			secs = 300
		}
		cur := s.settingsDraft.Peek().LLM.FallbackCooldownSeconds
		if cur <= 0 {
			cur = domain.DefaultFallbackCooldownSeconds
		}
		if cur == secs {
			return
		}
		s.settingsDraft.Update(func(c domain.Settings) domain.Settings {
			c.LLM.FallbackCooldownSeconds = secs
			return c
		})
		s.settingsDirty.Set(true)
	})

	cdCtrl, hasCDCtrl := s.ctrl.(llmCooldownController)
	var initialCooldowns []domain.LLMModelCooldown
	if hasCDCtrl {
		initialCooldowns = cdCtrl.ModelCooldowns()
	}
	cooldownsSig := mygoui.NewSignalFunc(initialCooldowns, nil)
	cooldownRev := mygoui.NewSignal(0)
	var stopRefresh func()
	var scheduleCooldownRefresh func()
	scheduleCooldownRefresh = func() {
		if stopRefresh != nil {
			stopRefresh()
			stopRefresh = nil
		}
		if !hasCDCtrl || s.uiCtx == nil || len(cooldownsSig.Peek()) == 0 {
			return
		}
		stopRefresh = s.uiCtx.After(time.Second, func() {
			stopRefresh = nil
			next := cdCtrl.ModelCooldowns()
			cooldownsSig.Set(next)
			cooldownRev.Set(cooldownRev.Peek() + 1)
			if len(next) > 0 {
				scheduleCooldownRefresh()
			}
		})
	}
	scheduleCooldownRefresh()
	mygoui.OnCleanup(func() {
		if stopRefresh != nil {
			stopRefresh()
			stopRefresh = nil
		}
	})

	fallbackRev := mygoui.NewSignal(0)
	presets := fallbackLLMPresets(lang, codexAvailable)
	presetLabels := make([]string, len(presets))
	for i, p := range presets {
		presetLabels[i] = p.Label
	}

	mygoui.Column().Style(style.Width(style.Fill), style.Gap(10)).Children(func() {
		// Section header + default cooldown selector
		mygoui.Row().Style(
			style.Width(style.Fill),
			style.Direction(style.Horizontal),
			style.Align(style.Center),
			style.Justify(style.SpaceBetween),
			style.Gap(10),
			style.Wrap(true),
		).Children(func() {
			mygoui.Text(t(s.tr, lang, "settings.aiFallbackTitle")).Style(style.FontSize(13.5), style.FontWeight(style.Medium))
			mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(8), style.NoShrink(true)).Children(func() {
				mygoui.Text(t(s.tr, lang, "settings.aiFallbackCooldownLabel")).Style(smallLabelStyle)
				mygoui.Select(cooldownSel, optionLabels(cooldownOpts)).Label(t(s.tr, lang, "settings.aiFallbackCooldownLabel"))
			})
		})

		mygoui.Text(t(s.tr, lang, "settings.aiFallbackDesc")).Style(mutedTextStyle, style.Width(style.Fill))

		// Active cooldown amber status strip (only visible when at least one model is cooling down)
		mygoui.DynamicOn(cooldownRev.Get, func(int) {
			active := cooldownsSig.Peek()
			if len(active) == 0 {
				return
			}
			mygoui.Column().Style(
				style.Width(style.Fill),
				style.Padding(10, 12),
				style.Radius(8),
				style.BorderWidth(1),
				style.Gap(8),
				style.Dynamic(func() style.Attr {
					tk := TokensFor(mygoui.Current().Theme().Dark)
					return style.Of(style.Background(tk.WarningSoft), style.BorderColor(tk.WarningBorder))
				}),
			).Children(func() {
				for _, item := range active {
					cd := item
					sourceKey := "settings.aiFallbackSourceDefault"
					sourceTone := toneNeutral
					if cd.FromAPI {
						sourceKey = "settings.aiFallbackSourceAPI"
						sourceTone = toneWarning
					}
					mygoui.Row().Style(
						style.Width(style.Fill),
						style.Direction(style.Horizontal),
						style.Align(style.Center),
						style.Justify(style.SpaceBetween),
						style.Gap(10),
						style.Wrap(true),
					).Children(func() {
						mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(8), style.Grow(1), style.Wrap(true)).Children(func() {
							mygoui.Box().Style(
								style.Width(7),
								style.Height(7),
								style.Radius(4),
								style.NoShrink(true),
								style.Dynamic(func() style.Attr {
									tk := TokensFor(mygoui.Current().Theme().Dark)
									return style.Background(tk.Warning)
								}),
							)
							mygoui.Text(formatCooldownModelName(cd)).Style(style.FontSize(12.5), style.FontWeight(style.Medium))
							mygoui.Text(t(s.tr, lang, "settings.aiFallbackCooldownActive", formatCooldownRemaining(s.tr, lang, cd.Remaining))).Style(mutedTextStyle)
							statusBadge(t(s.tr, lang, sourceKey), sourceTone)
						})
						if hasCDCtrl {
							key := cd.Key
							mygoui.Button(t(s.tr, lang, "settings.aiFallbackRecoverNow")).
								Label(t(s.tr, lang, "settings.aiFallbackRecoverNow") + " " + formatCooldownModelName(cd)).
								Style(style.Padding(3, 10), style.NoShrink(true)).
								OnClick(func() {
									cdCtrl.ClearModelCooldown(key)
									cooldownsSig.Set(cdCtrl.ModelCooldowns())
									cooldownRev.Set(cooldownRev.Peek() + 1)
									scheduleCooldownRefresh()
								})
						}
					})
				}
			})
		})

		// Ordered fallback list (#2, #3...) + Add button
		mygoui.DynamicOn(fallbackRev.Get, func(int) {
			curLLM := s.settingsDraft.Peek().LLM
			fallbacks := curLLM.Fallbacks
			if codexAvailable && probeCodex != nil {
				for _, fb := range fallbacks {
					if fb.IsCodex() {
						probeCodex()
						break
					}
				}
			}
			mygoui.Column().Style(style.Width(style.Fill), style.Gap(8)).Children(func() {
				for i := range fallbacks {
					idx := i
					rank := i + 2
					fb := fallbacks[idx]
					presetID := detectFallbackPresetID(fb)
					preset := fallbackPresetByID(presets, presetID)

					provSel := mygoui.NewSignal(preset.Label)
					modelSig := mygoui.NewSignal(fb.Model)
					urlSig := mygoui.NewSignal(fb.BaseURL)
					keyDraft := mygoui.NewSignal("")
					hasKey := mygoui.NewSignal(false)
					editingKey := mygoui.NewSignal(false)

					credSlot := fallbackCredentialSlot(fb, curLLM, idx)
					needsKey := llmPresetNeedsAPIKey(presetID)
					if needsKey && credSlot != "" && s.ctrl != nil {
						slot := credSlot
						s.runAsync(func() {
							ok, err := s.ctrl.HasCredential(s.ctx, slot)
							s.post(func() { hasKey.Set(err == nil && ok) })
						})
					}

					watchChange(provSel.Get, func(lbl string) {
						var chosen llmPreset
						found := false
						for _, p := range presets {
							if p.Label == lbl {
								chosen = p
								found = true
								break
							}
						}
						if !found {
							return
						}
						if chosen.ID == string(domain.LLMCodex) && codexAvailable && probeCodex != nil {
							probeCodex()
						}
						s.settingsDraft.Update(func(c domain.Settings) domain.Settings {
							if idx >= len(c.LLM.Fallbacks) {
								return c
							}
							next := domain.LLMConfig{
								Provider: chosen.ID,
								BaseURL:  chosen.BaseURL,
								Model:    chosen.Model,
							}
							if chosen.ID == string(domain.LLMCodex) && codexCatalog != nil {
								next.Model = pickDistinctCodexFallbackModel(codexCatalog.Peek(), c.LLM, c.LLM.Fallbacks, idx)
							}
							if llmPresetNeedsAPIKey(chosen.ID) {
								next.CredentialKey = fallbackCredentialSlot(next, c.LLM, idx)
							}
							c.LLM.Fallbacks = append([]domain.LLMConfig(nil), c.LLM.Fallbacks...)
							c.LLM.Fallbacks[idx] = next
							return c
						})
						s.settingsDirty.Set(true)
						fallbackRev.Set(fallbackRev.Peek() + 1)
					})

					watchChange(modelSig.Get, func(v string) {
						trimmed := strings.TrimSpace(v)
						s.settingsDraft.Update(func(c domain.Settings) domain.Settings {
							if idx >= len(c.LLM.Fallbacks) || c.LLM.Fallbacks[idx].Model == trimmed {
								return c
							}
							c.LLM.Fallbacks = append([]domain.LLMConfig(nil), c.LLM.Fallbacks...)
							c.LLM.Fallbacks[idx].Model = trimmed
							return c
						})
						s.settingsDirty.Set(true)
					})

					watchChange(urlSig.Get, func(v string) {
						trimmed := strings.TrimSpace(v)
						s.settingsDraft.Update(func(c domain.Settings) domain.Settings {
							if idx >= len(c.LLM.Fallbacks) || c.LLM.Fallbacks[idx].BaseURL == trimmed {
								return c
							}
							c.LLM.Fallbacks = append([]domain.LLMConfig(nil), c.LLM.Fallbacks...)
							c.LLM.Fallbacks[idx].BaseURL = trimmed
							return c
						})
						s.settingsDirty.Set(true)
					})

					renderMoveRemoveButtons := func() {
						mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(4), style.NoShrink(true)).Children(func() {
							mygoui.Button("↑").
								Label(t(s.tr, lang, "settings.aiFallbackMoveUp", rank)).
								Disabled(idx == 0).
								Style(style.Padding(4, 8)).
								OnClick(func() {
									if idx <= 0 {
										return
									}
									s.settingsDraft.Update(func(c domain.Settings) domain.Settings {
										if idx >= len(c.LLM.Fallbacks) {
											return c
										}
										list := append([]domain.LLMConfig(nil), c.LLM.Fallbacks...)
										list[idx-1], list[idx] = list[idx], list[idx-1]
										c.LLM.Fallbacks = list
										return c
									})
									s.settingsDirty.Set(true)
									fallbackRev.Set(fallbackRev.Peek() + 1)
								})
							mygoui.Button("↓").
								Label(t(s.tr, lang, "settings.aiFallbackMoveDown", rank)).
								Disabled(idx >= len(fallbacks)-1).
								Style(style.Padding(4, 8)).
								OnClick(func() {
									if idx >= len(fallbacks)-1 {
										return
									}
									s.settingsDraft.Update(func(c domain.Settings) domain.Settings {
										if idx+1 >= len(c.LLM.Fallbacks) {
											return c
										}
										list := append([]domain.LLMConfig(nil), c.LLM.Fallbacks...)
										list[idx], list[idx+1] = list[idx+1], list[idx]
										c.LLM.Fallbacks = list
										return c
									})
									s.settingsDirty.Set(true)
									fallbackRev.Set(fallbackRev.Peek() + 1)
								})
							mygoui.Button("×").
								Label(t(s.tr, lang, "settings.aiFallbackRemove", rank)).
								Style(quietDangerButtonStyle, style.Padding(4, 8)).
								OnClick(func() {
									s.settingsDraft.Update(func(c domain.Settings) domain.Settings {
										if idx >= len(c.LLM.Fallbacks) {
											return c
										}
										list := make([]domain.LLMConfig, 0, len(c.LLM.Fallbacks)-1)
										list = append(list, c.LLM.Fallbacks[:idx]...)
										list = append(list, c.LLM.Fallbacks[idx+1:]...)
										c.LLM.Fallbacks = list
										return c
									})
									s.settingsDirty.Set(true)
									fallbackRev.Set(fallbackRev.Peek() + 1)
								})
						})
					}

					mygoui.Column().Style(subtleCardStyle, style.Width(style.Fill), style.Padding(10, 12), style.Gap(8)).Children(func() {
						if presetID == string(domain.LLMCodex) {
							if codexAvailable {
								slotRev := mygoui.NewSignal(0)
								mygoui.DynamicOn(func() int {
									catRev := 0
									if codexCatalogRev != nil {
										catRev = codexCatalogRev.Get()
									}
									return catRev*1000 + slotRev.Get()
								}, func(int) {
									var cat codexrpc.ModelCatalog
									if codexCatalog != nil {
										cat = codexCatalog.Peek()
									}
									curFB := fb
									if latest := s.settingsDraft.Peek().LLM.Fallbacks; idx < len(latest) {
										curFB = latest[idx]
									}
									curModelVal := strings.TrimSpace(curFB.Model)
									if strings.EqualFold(curModelVal, string(domain.LLMCodex)) {
										curModelVal = ""
									}
									modelOpts := codexModelSelectOptions(s.tr, lang, cat, curModelVal)
									codexModelSel := mygoui.NewSignal(labelForOption(modelOpts, curModelVal))
									watchChange(codexModelSel.Get, func(lbl string) {
										val, ok := valueForOption(modelOpts, lbl)
										if !ok {
											return
										}
										changed := false
										s.settingsDraft.Update(func(c domain.Settings) domain.Settings {
											if idx >= len(c.LLM.Fallbacks) {
												return c
											}
											cur := strings.TrimSpace(c.LLM.Fallbacks[idx].Model)
											if strings.EqualFold(cur, string(domain.LLMCodex)) {
												cur = ""
											}
											if cur == val {
												return c
											}
											changed = true
											c.LLM.Fallbacks = append([]domain.LLMConfig(nil), c.LLM.Fallbacks...)
											c.LLM.Fallbacks[idx].Model = val
											return c
										})
										if changed {
											s.settingsDirty.Set(true)
											slotRev.Set(slotRev.Peek() + 1)
										}
									})

									effortOpts := codexEffortSelectOptions(s.tr, lang, cat, curModelVal)
									curEffortVal := strings.ToLower(strings.TrimSpace(curFB.ReasoningEffort))
									if curEffortVal == "auto" {
										curEffortVal = ""
									}
									codexEffortSel := mygoui.NewSignal(labelForOption(effortOpts, curEffortVal))
									watchChange(codexEffortSel.Get, func(lbl string) {
										val, ok := valueForOption(effortOpts, lbl)
										if !ok {
											return
										}
										changed := false
										s.settingsDraft.Update(func(c domain.Settings) domain.Settings {
											if idx >= len(c.LLM.Fallbacks) {
												return c
											}
											cur := strings.ToLower(strings.TrimSpace(c.LLM.Fallbacks[idx].ReasoningEffort))
											if cur == "auto" {
												cur = ""
											}
											if cur == val {
												return c
											}
											changed = true
											c.LLM.Fallbacks = append([]domain.LLMConfig(nil), c.LLM.Fallbacks...)
											c.LLM.Fallbacks[idx].ReasoningEffort = val
											return c
										})
										if changed {
											s.settingsDirty.Set(true)
										}
									})

									mygoui.Column().Style(style.Width(style.Fill), style.Gap(8)).Children(func() {
										// Row 1: #rank + Provider + Codex model selector + Up/Down/Remove
										mygoui.Row().Style(
											style.Width(style.Fill),
											style.Direction(style.Horizontal),
											style.Align(style.Center),
											style.Gap(8),
										).Children(func() {
											statusBadge(fmt.Sprintf("#%d", rank), toneAccent)
											mygoui.Select(provSel, presetLabels).Label(t(s.tr, lang, "settings.aiFallbackProviderLabel", rank))
											mygoui.Select(codexModelSel, optionLabels(modelOpts)).
												Label(t(s.tr, lang, "settings.aiFallbackModelLabel", rank)).
												Style(style.Grow(1), style.MinWidth(0))
											renderMoveRemoveButtons()
										})
										// Row 2: Reasoning effort selector + compact no-API-key note
										mygoui.Row().Style(
											style.Width(style.Fill),
											style.Direction(style.Horizontal),
											style.Align(style.Center),
											style.Justify(style.SpaceBetween),
											style.Gap(8),
											style.Wrap(true),
										).Children(func() {
											mygoui.Row().Style(
												style.Direction(style.Horizontal),
												style.Align(style.Center),
												style.Gap(8),
												style.Wrap(true),
											).Children(func() {
												mygoui.Text(t(s.tr, lang, "settings.llmCodexEffort")).Style(smallLabelStyle)
												mygoui.Select(codexEffortSel, optionLabels(effortOpts)).
													Label(t(s.tr, lang, "settings.aiFallbackEffortLabel", rank))
											})
											mygoui.Text(t(s.tr, lang, "settings.aiFallbackCodexNoKey")).Style(mutedTextStyle)
										})
									})
								})
							} else {
								// Local Codex not installed: keep provider switchable + clear amber warning
								mygoui.Row().Style(
									style.Width(style.Fill),
									style.Direction(style.Horizontal),
									style.Align(style.Center),
									style.Justify(style.SpaceBetween),
									style.Gap(8),
									style.Wrap(true),
								).Children(func() {
									mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(8)).Children(func() {
										statusBadge(fmt.Sprintf("#%d", rank), toneAccent)
										mygoui.Select(provSel, presetLabels).Label(t(s.tr, lang, "settings.aiFallbackProviderLabel", rank))
									})
									renderMoveRemoveButtons()
								})
								mygoui.Row().Style(style.Width(style.Fill), style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(6)).Children(func() {
									mygoui.Box().Style(
										style.Width(6),
										style.Height(6),
										style.Radius(3),
										style.NoShrink(true),
										style.Dynamic(func() style.Attr {
											fg, _ := toneColors(mygoui.Current().Theme().Dark, toneWarning)
											return style.Background(fg)
										}),
									)
									mygoui.Text(t(s.tr, lang, "settings.aiFallbackCodexMissing")).Style(
										style.FontSize(12),
										style.Grow(1),
										style.Width(0),
										style.Dynamic(func() style.Attr {
											fg, _ := toneColors(mygoui.Current().Theme().Dark, toneWarning)
											return style.TextColor(fg)
										}),
									)
								})
							}
							return
						}

						// Non-Codex primary row: #rank badge + Provider + Model + Up/Down/Remove
						mygoui.Row().Style(style.Width(style.Fill), style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(8)).Children(func() {
							statusBadge(fmt.Sprintf("#%d", rank), toneAccent)
							mygoui.Select(provSel, presetLabels).Label(t(s.tr, lang, "settings.aiFallbackProviderLabel", rank))
							phModel := preset.Model
							if phModel == "" {
								phModel = "gpt-4o-mini"
							}
							mygoui.TextInput(modelSig).
								Placeholder(t(s.tr, lang, "settings.aiFallbackModelPlaceholder", phModel)).
								Label(t(s.tr, lang, "settings.aiFallbackModelLabel", rank)).
								Style(style.Grow(1))
							renderMoveRemoveButtons()
						})

						// Optional secondary details: BaseURL for Custom, tip for oMLX, compact Keychain slot for remote providers
						if presetID == "custom" {
							mygoui.TextInput(urlSig).
								Placeholder("https://api.example.com/v1").
								Label(t(s.tr, lang, "settings.aiFallbackBaseURLLabel", rank)).
								Style(style.Width(style.Fill))
						}
						if presetID == "omlx" {
							mygoui.Text(t(s.tr, lang, "settings.aiFallbackOmlxHint")).Style(mutedTextStyle, style.Width(style.Fill))
						}
						if needsKey {
							mygoui.Show(func() bool { return hasKey.Get() && !editingKey.Get() }, func() {
								mygoui.Row().Style(style.Width(style.Fill), style.Direction(style.Horizontal), style.Align(style.Center), style.Justify(style.SpaceBetween), style.Gap(8)).Children(func() {
									statusBadge(t(s.tr, lang, "settings.aiFallbackKeySaved"), toneSuccess)
									mygoui.Button(t(s.tr, lang, "settings.aiFallbackKeyChange")).
										Label(t(s.tr, lang, "settings.aiFallbackKeyChange") + fmt.Sprintf(" #%d", rank)).
										Style(style.Padding(2, 8)).
										OnClick(func() { editingKey.Set(true) })
								})
							}, func() {
								mygoui.Row().Style(style.Width(style.Fill), style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(8)).Children(func() {
									mygoui.TextInput(keyDraft).
										Password(true).
										Placeholder(t(s.tr, lang, "settings.aiFallbackKeyPlaceholder")).
										Label(t(s.tr, lang, "settings.aiFallbackAPIKeyLabel", rank)).
										Style(style.Grow(1))
									mygoui.Button(t(s.tr, lang, "settings.aiFallbackKeySave")).
										Label(t(s.tr, lang, "settings.aiFallbackKeySave") + fmt.Sprintf(" #%d", rank)).
										Style(style.Padding(4, 10)).
										OnClick(func() {
											val := strings.TrimSpace(keyDraft.Peek())
											if val == "" || s.ctrl == nil {
												return
											}
											var slot string
											s.settingsDraft.Update(func(c domain.Settings) domain.Settings {
												if idx >= len(c.LLM.Fallbacks) {
													return c
												}
												slot = fallbackSaveCredentialSlot(c.LLM.Fallbacks[idx], c.LLM, c.LLM.Fallbacks, idx)
												c.LLM.Fallbacks = append([]domain.LLMConfig(nil), c.LLM.Fallbacks...)
												c.LLM.Fallbacks[idx].CredentialKey = slot
												return c
											})
											if slot == "" {
												slot = fmt.Sprintf("llm.fallback.%d", rank)
											}
											s.settingsDirty.Set(true)
											s.runAsync(func() {
												err := s.ctrl.SetCredential(s.ctx, slot, []byte(val))
												s.post(func() {
													if err != nil {
														s.toastError(t(s.tr, lang, "settings.credentialSaveFailed", err.Error()))
														return
													}
													keyDraft.Set("")
													hasKey.Set(true)
													editingKey.Set(false)
													s.toast(t(s.tr, lang, "settings.credentialSaved"))
												})
											})
										})
								})
							})
						}
					})
				}

				if len(fallbacks) < maxFallbackModels {
					mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center)).Children(func() {
						mygoui.Button(t(s.tr, lang, "settings.aiFallbackAdd")).OnClick(func() {
							var addedCodex bool
							s.settingsDraft.Update(func(c domain.Settings) domain.Settings {
								if len(c.LLM.Fallbacks) >= maxFallbackModels {
									return c
								}
								chosen := nextDefaultFallbackPreset(presets, c.LLM, c.LLM.Fallbacks, codexAvailable)
								fb := domain.LLMConfig{
									Provider: chosen.ID,
									BaseURL:  chosen.BaseURL,
									Model:    chosen.Model,
								}
								if chosen.ID == string(domain.LLMCodex) {
									addedCodex = true
									if codexCatalog != nil {
										fb.Model = pickDistinctCodexFallbackModel(codexCatalog.Peek(), c.LLM, c.LLM.Fallbacks, -1)
									}
								}
								if llmPresetNeedsAPIKey(chosen.ID) {
									fb.CredentialKey = fallbackCredentialSlot(fb, c.LLM, len(c.LLM.Fallbacks))
								}
								c.LLM.Fallbacks = append(append([]domain.LLMConfig(nil), c.LLM.Fallbacks...), fb)
								return c
							})
							if addedCodex && codexAvailable && probeCodex != nil {
								probeCodex()
							}
							s.settingsDirty.Set(true)
							fallbackRev.Set(fallbackRev.Peek() + 1)
						})
					})
				} else {
					mygoui.Text(t(s.tr, lang, "settings.aiFallbackMaxHint")).Style(mutedTextStyle, style.Width(style.Fill))
				}
			})
		})
	})
}

func formatMaintenanceOutcome(tr *i18n.Translator, lang domain.Language, status string, rulesChanged, wordsChanged int) string {
	switch status {
	case "cancelled":
		return t(tr, lang, "settings.profile.statusCancelled")
	case "failed":
		return t(tr, lang, "settings.profile.statusFailed")
	case "skipped":
		return t(tr, lang, "settings.profile.statusSkipped")
	default:
		if rulesChanged > 0 || wordsChanged > 0 {
			return t(tr, lang, "settings.profile.updatedCounts", rulesChanged, wordsChanged)
		}
		return t(tr, lang, "settings.profile.noChanges")
	}
}

func formatMaintenanceTimestamp(tr *i18n.Translator, lang domain.Language, at, now time.Time) string {
	if at.IsZero() {
		return ""
	}
	if now.IsZero() {
		now = time.Now()
	}
	loc := now.Location()
	if loc == nil {
		loc = time.Local
	}
	at = at.In(loc)
	now = now.In(loc)
	y1, m1, d1 := at.Date()
	y2, m2, d2 := now.Date()
	if y1 == y2 && m1 == m2 && d1 == d2 {
		return at.Format("15:04")
	}
	yesterday := now.AddDate(0, 0, -1)
	yy, ym, yd := yesterday.Date()
	if y1 == yy && m1 == ym && d1 == yd {
		return fmt.Sprintf("%s %s", t(tr, lang, "history.yesterday"), at.Format("15:04"))
	}
	if y1 == y2 {
		return at.Format("01-02 15:04")
	}
	return at.Format("2006-01-02 15:04")
}

func renderMaintenanceHistoryRow(s *appState, lang domain.Language, rec agentcli.MaintenanceRecord, now time.Time) {
	at := rec.FinishedAt
	if at.IsZero() {
		at = rec.StartedAt
	}
	timeText := formatMaintenanceTimestamp(s.tr, lang, at.In(now.Location()), now)
	triggerText := t(s.tr, lang, "settings.profile.triggerManual")
	if strings.EqualFold(strings.TrimSpace(rec.Trigger), "scheduled") {
		triggerText = t(s.tr, lang, "settings.profile.triggerScheduled")
	}
	outcome, tone := maintenanceOutcome(s, lang, rec)
	parts := make([]string, 0, 3)
	if timeText != "" {
		parts = append(parts, timeText)
	}
	parts = append(parts, triggerText)
	if rec.FallbackNote != "" {
		parts = append(parts, rec.FallbackNote)
	} else if rec.AgentName != "" {
		parts = append(parts, rec.AgentName)
	} else if rec.AgentProvider != "" {
		parts = append(parts, agentCLIProviderShortName(rec.AgentProvider))
	}
	if rec.DurationMS > 0 {
		parts = append(parts, fmt.Sprintf("%.1fs", float64(rec.DurationMS)/1000))
	}
	summary := strings.Join(parts, " · ")
	expanded := mygoui.NewSignal(false)

	mygoui.Row().Style(
		style.Direction(style.Horizontal),
		style.Align(style.Center),
		style.Justify(style.SpaceBetween),
		style.Gap(8),
		style.Padding(5, 8),
		style.Radius(6),
		style.Background(style.LightDark(lightTokens.CardSubtleBg, darkTokens.CardSubtleBg)),
		style.Wrap(true),
	).Label(summary).OnClick(func() { expanded.Set(!expanded.Peek()) }).Children(func() {
		mygoui.Text(func() string {
			if expanded.Get() {
				return "▾"
			}
			return "▸"
		})
		mygoui.Text(summary).Style(style.FontSize(12), style.Grow(1))
		if label := maintenancePrice(s, lang, rec); label != "" {
			statusBadge(label, toneNeutral)
		}
		statusBadge(outcome, tone)
	})
	mygoui.Show(expanded, func() {
		if detail := maintenanceCostDetail(s, lang, rec); detail != "" {
			mygoui.Text(detail).Style(mutedTextStyle)
		}
		renderFileDiffs(s, lang, rec.Diffs)
		if len(rec.Diffs) == 0 || rec.Status == "failed" || rec.Status == "cancelled" {
			detail := rec.Summary
			if rec.Status == "skipped" || detail == "" {
				detail = outcome
			}
			mygoui.Text(detail).Style(mutedTextStyle)
			for _, line := range rec.LogTail {
				mygoui.Text(line).Style(mutedTextStyle)
			}
		}
	})
}

func llmModelInputPlaceholderFor(tr *i18n.Translator, lang domain.Language, draftLLM, snapLLM domain.LLMConfig) string {
	sameEndpoint := strings.TrimSpace(draftLLM.BaseURL) == strings.TrimSpace(snapLLM.BaseURL) &&
		strings.EqualFold(strings.TrimSpace(draftLLM.Provider), strings.TrimSpace(snapLLM.Provider))
	cached := ""
	if sameEndpoint {
		cached = strings.TrimSpace(snapLLM.CachedModel)
		if cached == "" {
			cached = strings.TrimSpace(draftLLM.CachedModel)
		}
	} else if c := strings.TrimSpace(draftLLM.CachedModel); c != "" && c != strings.TrimSpace(snapLLM.CachedModel) {
		cached = c
	}
	if cached != "" {
		return t(tr, lang, "settings.llmCachedModelPlaceholder", cached)
	}
	return t(tr, lang, "settings.llmModelPlaceholder")
}

func llmModelInputPlaceholder(s *appState, lang domain.Language) string {
	return llmModelInputPlaceholderFor(s.tr, lang, s.settingsDraft.Get().LLM, s.snap.Get().Settings.LLM)
}

func renderSettingsCloudSTTKeysCard(s *appState, lang domain.Language) {
	draft := s.settingsDraft.Peek()
	provider := draft.STT.Provider
	initBaseURL := ""
	if draft.STT.Provider == domain.STTOpenAI {
		initBaseURL = draft.STT.BaseURL
	}
	sttBaseURLSig := mygoui.NewSignal(initBaseURL)
	sttKeyInput := s.sttKeyDraft
	hasSTTKey := mygoui.NewSignal(false)
	sttTestMsg := mygoui.NewSignal("")
	sttTestOk := mygoui.NewSignal(false)

	credKeyFor := func(p domain.STTProvider) string {
		cur := s.settingsDraft.Peek().STT
		if cur.Provider == p && strings.TrimSpace(cur.CredentialKey) != "" {
			return cur.CredentialKey
		}
		return "stt." + string(p)
	}
	checkKey := func(p domain.STTProvider) {
		if s.ctrl == nil {
			hasSTTKey.Set(false)
			return
		}
		key := credKeyFor(p)
		s.runAsync(func() {
			ok, err := s.ctrl.HasCredential(s.ctx, key)
			s.post(func() { hasSTTKey.Set(err == nil && ok) })
		})
	}
	checkKey(provider)
	watchChange(sttBaseURLSig.Get, func(v string) {
		trimmed := strings.TrimSpace(v)
		s.settingsDraft.Update(func(c domain.Settings) domain.Settings {
			if c.STT.Provider == domain.STTOpenAI {
				c.STT.BaseURL = trimmed
			}
			return c
		})
		s.settingsDirty.Set(true)
		sttTestMsg.Set("")
	})

	mygoui.Column().Style(cardStyle, style.Gap(12)).Children(func() {
		mygoui.Row().Style(style.Gap(8)).Children(func() {
			mygoui.Text(t(s.tr, lang, "settings.cloudSttKeys.title")).Style(sectionTitleStyle)
			mygoui.Show(hasSTTKey, func() {
				statusBadge(t(s.tr, lang, "settings.credentialSaved"), toneSuccess)
			})
		})

		mygoui.Show(func() bool { return provider == domain.STTVolcengine }, func() {
			mygoui.Text(t(s.tr, lang, "settings.volcengineSttKeyHint")).Style(mutedTextStyle)
		})

		// API Key row
		mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(8)).Children(func() {
			mygoui.Text(t(s.tr, lang, "settings.apiKey")).Style(smallLabelStyle, style.Width(116))
			mygoui.TextInput(sttKeyInput).Password(true).Placeholder(t(s.tr, lang, "settings.enterApiKey")).Label("STT " + t(s.tr, lang, "settings.apiKey")).Style(style.Grow(1))
			mygoui.Button(trBi(lang, "Save Key", "保存密钥")).Label("Save STT Key").OnClick(func() {
				val := sttKeyInput.Peek()
				if val == "" || s.ctrl == nil {
					return
				}
				key := credKeyFor(provider)
				s.runAsync(func() {
					err := s.ctrl.SetCredential(s.ctx, key, []byte(val))
					s.post(func() {
						if err != nil {
							s.toastError(t(s.tr, lang, "settings.credentialSaveFailed", err.Error()))
							return
						}
						sttKeyInput.Set("")
						hasSTTKey.Set(true)
						s.toast(t(s.tr, lang, "settings.credentialSaved"))
					})
				})
			})
			mygoui.Show(hasSTTKey, func() {
				mygoui.Button(t(s.tr, lang, "settings.removeCredential")).Label("Remove STT Key").Style(dangerButtonStyle).OnClick(func() {
					if s.ctrl == nil {
						return
					}
					key := credKeyFor(provider)
					s.runAsync(func() {
						if err := s.ctrl.DeleteCredential(s.ctx, key); err == nil {
							s.post(func() { hasSTTKey.Set(false) })
						}
					})
				})
			})
		})

		// Optional Base URL for OpenAI-compatible proxy/self-hosted
		mygoui.Show(func() bool { return provider == domain.STTOpenAI }, func() {
			mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(8)).Children(func() {
				mygoui.Text(t(s.tr, lang, "settings.sttCustomBaseUrlOptional")).Style(smallLabelStyle, style.Width(116))
				mygoui.TextInput(sttBaseURLSig).
					Placeholder(t(s.tr, lang, "settings.sttCustomBaseUrlPlaceholder")).
					Label("STT " + t(s.tr, lang, "settings.baseUrl")).
					Style(style.Grow(1))
			})
		})

		// Test Connection & status
		mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(10), style.Wrap(true)).Children(func() {
			mygoui.Button(t(s.tr, lang, "onboarding.stt.testButton")).Label("Test Cloud STT Connection").OnClick(func() {
				if s.ctrl == nil {
					return
				}
				cfg := s.settingsDraft.Peek().STT
				sttTestMsg.Set(t(s.tr, lang, "settings.healthChecking"))
				s.runAsync(func() {
					err := s.ctrl.TestSTTConnection(context.Background(), cfg)
					if err != nil {
						log.Printf("test STT connection (%s): %v", cfg.Provider, err)
					}
					s.post(func() {
						if err != nil {
							sttTestOk.Set(false)
							sttTestMsg.Set(formatConnectionError(t(s.tr, lang, "settings.connectionFailed"), err))
						} else {
							sttTestOk.Set(true)
							sttTestMsg.Set(t(s.tr, lang, "settings.connectionSuccess"))
						}
					})
				})
			})
			mygoui.Show(func() bool { return sttTestMsg.Get() != "" }, func() {
				reactiveStatusBadge(sttTestMsg.Get, func() badgeTone {
					if sttTestOk.Get() {
						return toneSuccess
					}
					return toneDanger
				})
			})
		})
	})
}

func renderSettingsAboutCard(s *appState, lang domain.Language) {
	if s.opts.Updater == nil {
		return
	}
	mygoui.Row().Style(cardStyle, style.Align(style.Center), style.Gap(12)).Children(func() {
		mygoui.Text(t(s.tr, lang, "about.title")).Style(sectionTitleStyle, style.Grow(1))
		mygoui.Text(func() string {
			snap := s.updateSnap.Get()
			switch snap.Phase {
			case updater.PhaseReadyToRestart:
				return t(s.tr, lang, "update.ready", updateVersion(snap.TargetVersion))
			case updater.PhaseIdle:
				if snap.Manual {
					return t(s.tr, lang, "about.upToDate")
				}
			case updater.PhaseError:
				if snap.Manual {
					return t(s.tr, lang, "update.failed")
				}
			case updater.PhaseChecking, updater.PhaseDownloading:
				return TrayUpdateLabel(snap, string(lang))
			}
			return ""
		}).Style(mutedTextStyle)
		mygoui.Button(func() string {
			if s.updateSnap.Get().Phase == updater.PhaseReadyToRestart {
				return t(s.tr, lang, "about.restartUpdate")
			}
			return t(s.tr, lang, "about.checkUpdate")
		}).OnClick(func() { runUpdateAction(s.opts.Updater) })
	})
}

func hotkeyTriggerModeIndex(b domain.HotkeyBinding) int {
	if b.DoubleTap {
		return 0
	}
	if b.DoubleTapHold {
		return 2
	}
	if b.Toggle {
		return 3
	}
	return 1
}

type macOSHotkeyPreset struct {
	id      string
	label   string
	binding domain.HotkeyBinding
}

func macOSHotkeyPresets(tr *i18n.Translator, lang domain.Language) []macOSHotkeyPreset {
	preset := func(id, key string) macOSHotkeyPreset {
		binding, _ := domain.DictationPreset(id)
		return macOSHotkeyPreset{id: id, label: t(tr, lang, "settings.hotkeyPreset"+key), binding: binding}
	}
	return []macOSHotkeyPreset{
		preset("control_double", "ControlDouble"),
		preset("fn_double", "FnDouble"),
		preset("right_cmd_double", "RightCmdDouble"),
		preset("left_cmd_double", "LeftCmdDouble"),
		preset("any_cmd_double", "AnyCmdDouble"),
		preset("custom", "Custom"),
	}
}

func matchMacOSHotkeyPresetID(b domain.HotkeyBinding) string { return domain.DictationPresetID(b) }

func renderSettingsPrimaryHotkeyCard(s *appState, lang domain.Language) {
	pttLabel := t(s.tr, lang, "settings.dictationHotkey")
	mygoui.Column().Style(cardStyle, style.Gap(12)).Children(func() {
		mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Justify(style.SpaceBetween), style.Gap(10)).Children(func() {
			mygoui.Column().Style(style.Gap(2), style.Grow(1), style.Width(0)).Children(func() {
				mygoui.Text(pttLabel).Style(sectionTitleStyle)
				mygoui.Text(t(s.tr, lang, "settings.hotkeyPrimaryDesc")).Style(mutedTextStyle)
			})
			reactiveStatusBadge(func() string {
				b, _ := findHotkeyBinding(s.settingsDraft.Get().Hotkeys, domain.HotkeyPTT)
				return formatHotkeyBinding(b)
			}, func() badgeTone { return toneAccent })
		})

		draftSwitch(s, "intro.global", s.settingsDraft.Peek().GlobalDictation == domain.IntentEnabled, func(cfg *domain.Settings, on bool) {
			cfg.GlobalDictation = domain.IntentLater
			if on {
				cfg.GlobalDictation = domain.IntentEnabled
			}
		})
		renderDictationHotkeyControls(s, lang)

		// Built-in controls: Esc cancels, Space skips polish. No live quick-commit shortcut.
		mygoui.Row().Style(
			subtleCardStyle,
			style.Direction(style.Horizontal),
			style.Align(style.Center),
			style.Gap(14),
			style.Wrap(true),
			style.Padding(8, 12),
		).Children(func() {
			mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(6)).Children(func() {
				settingsKeycapBadge("Esc")
				mygoui.Text(t(s.tr, lang, "settings.hotkeyEscShort")).Style(mutedTextStyle)
			})
			mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(6)).Children(func() {
				settingsKeycapBadge("Space")
				mygoui.Text(t(s.tr, lang, "settings.hotkeySpaceShort")).Style(mutedTextStyle)
			})
		})
	})
}

func renderDictationHotkeyControls(s *appState, lang domain.Language) {
	singleKeyPresets := []struct {
		label string
		key   string
		mod   domain.HotkeyModifier
	}{
		{label: "Fn", mod: domain.ModifierFn},
		{label: "Control", mod: domain.ModifierControl},
		{label: trBi(lang, "Left ⌘", "左 ⌘"), key: "MetaLeft"},
		{label: trBi(lang, "Right ⌘", "右 ⌘"), key: "MetaRight"},
		{label: trBi(lang, "Right ⌥", "右 ⌥"), key: "AltRight"},
	}

	pttLabel := t(s.tr, lang, "settings.dictationHotkey")
	binding, _ := findHotkeyBinding(s.settingsDraft.Peek().Hotkeys, domain.HotkeyPTT)
	presets := macOSHotkeyPresets(s.tr, lang)
	presetOpts := make([]selectOption, len(presets))
	presetByID := make(map[string]macOSHotkeyPreset, len(presets))
	for i, p := range presets {
		presetOpts[i] = selectOption{Value: p.id, Label: p.label}
		presetByID[p.id] = p
	}
	initPresetID := matchMacOSHotkeyPresetID(binding)
	presetSel := mygoui.NewSignal(labelForOption(presetOpts, initPresetID))
	isCustom := mygoui.NewSignal(initPresetID == "custom")
	recSig := mygoui.NewSignal(bindingToKeyShortcut(binding))
	triggerModeIdx := mygoui.NewSignal(hotkeyTriggerModeIndex(binding))
	autoStopOnSilence := mygoui.NewSignal(s.settingsDraft.Peek().AutoStopOnSilence)

	watchChange(autoStopOnSilence.Get, func(enabled bool) {
		s.settingsDraft.Update(func(cfg domain.Settings) domain.Settings {
			cfg.AutoStopOnSilence = enabled
			return cfg
		})
		s.settingsDirty.Set(true)
	})

	watchChange(presetSel.Get, func(lbl string) {
		val, ok := valueForOption(presetOpts, lbl)
		if !ok {
			return
		}
		if val == "custom" {
			isCustom.Set(true)
			return
		}
		pr, exists := presetByID[val]
		if !exists {
			return
		}
		if err := validateShortcutForMode(s.settingsDraft.Peek().Hotkeys, domain.HotkeyPTT, pr.binding, lang); err != nil {
			s.toastError(err.Error())
			return
		}
		isCustom.Set(false)
		s.settingsDraft.Update(func(cfg domain.Settings) domain.Settings {
			cfg.Hotkeys = upsertHotkeyBinding(cfg.Hotkeys, pr.binding)
			return cfg
		})
		recSig.Set(mygoui.KeyShortcut{})
		triggerModeIdx.Set(hotkeyTriggerModeIndex(pr.binding))
		s.settingsDirty.Set(true)
	})

	watchChange(recSig.Get, func(ks mygoui.KeyShortcut) {
		cur, _ := findHotkeyBinding(s.settingsDraft.Peek().Hotkeys, domain.HotkeyPTT)
		if ks.IsZero() && bindingToKeyShortcut(cur).IsZero() {
			return
		}
		next, ok := keyShortcutToBinding(ks, domain.HotkeyPTT, cur.Toggle)
		if !ok {
			return
		}
		next.DoubleTap = cur.DoubleTap
		next.DoubleTapHold = cur.DoubleTapHold
		s.settingsDraft.Update(func(cfg domain.Settings) domain.Settings {
			cfg.Hotkeys = upsertHotkeyBinding(cfg.Hotkeys, next)
			return cfg
		})
		s.settingsDirty.Set(true)
	})
	watchChange(triggerModeIdx.Get, func(idx int) {
		s.settingsDraft.Update(func(cfg domain.Settings) domain.Settings {
			b, _ := findHotkeyBinding(cfg.Hotkeys, domain.HotkeyPTT)
			switch idx {
			case 0:
				b.DoubleTap = true
				b.DoubleTapHold = false
				b.Toggle = false
			case 2:
				b.DoubleTap = false
				b.DoubleTapHold = true
				b.Toggle = false
			case 3:
				b.DoubleTap = false
				b.DoubleTapHold = false
				b.Toggle = true
			default:
				b.DoubleTap = false
				b.DoubleTapHold = false
				b.Toggle = false
			}
			cfg.Hotkeys = upsertHotkeyBinding(cfg.Hotkeys, b)
			return cfg
		})
		s.settingsDirty.Set(true)
	})

	// Preset dropdown, custom recorder, 4-mode trigger, and silence auto-stop.
	mygoui.Row().Style(
		style.Direction(style.Horizontal),
		style.Align(style.Center),
		style.Justify(style.SpaceBetween),
		style.Gap(12),
		style.Wrap(true),
	).Children(func() {
		mygoui.Text(t(s.tr, lang, "settings.hotkey")).Style(style.FontSize(13), style.FontWeight(style.Medium))
		mygoui.Select(presetSel, optionLabels(presetOpts)).Label(pttLabel + " Preset")
	})

	// Expandable Custom shortcut panel (only shown when "Custom…" is selected)
	mygoui.Show(isCustom.Get, func() {
		mygoui.Column().Style(subtleCardStyle, style.Gap(12), style.Padding(12, 14)).Children(func() {
			mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(8), style.Wrap(true)).Children(func() {
				mygoui.ShortcutRecorder(recSig).
					Label(pttLabel + " Shortcut").
					Validate(func(ks mygoui.KeyShortcut) error {
						cur, _ := findHotkeyBinding(s.settingsDraft.Peek().Hotkeys, domain.HotkeyPTT)
						cand, ok := keyShortcutToBinding(ks, domain.HotkeyPTT, cur.Toggle)
						if !ok {
							return fmt.Errorf("%s", trBi(lang, "Unsupported key", "不支持该按键"))
						}
						cand.DoubleTap = cur.DoubleTap
						cand.DoubleTapHold = cur.DoubleTapHold
						return validateShortcutForMode(s.settingsDraft.Peek().Hotkeys, domain.HotkeyPTT, cand, lang)
					}).
					Style(style.Width(210))

				for _, preset := range singleKeyPresets {
					pr := preset
					mygoui.Button(pr.label).
						Label(fmt.Sprintf("%s %s", pttLabel, pr.label)).
						Style(style.Padding(5, 10), style.Dynamic(func() style.Attr {
							b, _ := findHotkeyBinding(s.settingsDraft.Get().Hotkeys, domain.HotkeyPTT)
							if isModifierOnlyPreset(b, pr.key, pr.mod) {
								tk := TokensFor(mygoui.Current().Theme().Dark)
								return style.Of(style.Background(tk.Accent), style.TextColor(style.RGB(255, 255, 255)), style.BorderColor(tk.Accent))
							}
							return style.Attr{}
						})).
						OnClick(func() {
							cur, _ := findHotkeyBinding(s.settingsDraft.Peek().Hotkeys, domain.HotkeyPTT)
							next := domain.HotkeyBinding{
								Mode:          domain.HotkeyPTT,
								Toggle:        cur.Toggle,
								DoubleTap:     cur.DoubleTap,
								DoubleTapHold: cur.DoubleTapHold,
							}
							if pr.key != "" {
								next.Key = pr.key
							} else {
								next.Modifiers = []domain.HotkeyModifier{pr.mod}
							}
							if err := validateShortcutForMode(s.settingsDraft.Peek().Hotkeys, domain.HotkeyPTT, next, lang); err != nil {
								s.toastError(err.Error())
								return
							}
							s.settingsDraft.Update(func(cfg domain.Settings) domain.Settings {
								cfg.Hotkeys = upsertHotkeyBinding(cfg.Hotkeys, next)
								return cfg
							})
							recSig.Set(mygoui.KeyShortcut{})
							s.settingsDirty.Set(true)
						})
				}

				mygoui.Button(trBi(lang, "Clear", "清除")).
					Label(pttLabel + " Clear").
					Style(style.Padding(5, 10)).
					OnClick(func() {
						s.settingsDraft.Update(func(cfg domain.Settings) domain.Settings {
							cfg.Hotkeys = upsertHotkeyBinding(cfg.Hotkeys, domain.HotkeyBinding{Mode: domain.HotkeyPTT})
							return cfg
						})
						recSig.Set(mygoui.KeyShortcut{})
						s.settingsDirty.Set(true)
					})
			})

			mygoui.Divider()

			// Custom trigger mode selector: Double-press / Hold / Double-Tap & Hold / Tap Toggle
			mygoui.Column().Style(style.Gap(6)).Children(func() {
				mygoui.Row().Style(
					style.Direction(style.Horizontal),
					style.Align(style.Center),
					style.Justify(style.SpaceBetween),
					style.Gap(12),
					style.Wrap(true),
				).Children(func() {
					mygoui.Text(t(s.tr, lang, "settings.dictationMode")).Style(style.FontSize(13), style.FontWeight(style.Medium))
					mygoui.Segmented(
						triggerModeIdx,
						t(s.tr, lang, "settings.hotkeyModeDoubleTap"),
						t(s.tr, lang, "settings.hotkeyModeHold"),
						t(s.tr, lang, "settings.hotkeyModeDoubleTapHold"),
						t(s.tr, lang, "settings.hotkeyModeToggle"),
					).Label(t(s.tr, lang, "settings.dictationMode"))
				})
				mygoui.Text(func() string {
					switch triggerModeIdx.Get() {
					case 0:
						return t(s.tr, lang, "settings.hotkeyDoubleTapHint")
					case 2:
						return t(s.tr, lang, "settings.hotkeyDoubleTapHoldHint")
					case 3:
						return t(s.tr, lang, "settings.hotkeyTapModeHint")
					default:
						return t(s.tr, lang, "settings.hotkeyHoldModeHint")
					}
				}).Style(mutedTextStyle)
			})
		})
	})

	mygoui.Show(func() bool {
		b, _ := findHotkeyBinding(s.settingsDraft.Get().Hotkeys, domain.HotkeyPTT)
		return b.DoubleTap || b.Toggle
	}, func() {
		mygoui.Row().Style(
			style.Direction(style.Horizontal),
			style.Align(style.Center),
			style.Justify(style.SpaceBetween),
			style.Gap(12),
		).Children(func() {
			mygoui.Column().Style(style.Gap(2), style.Grow(1), style.Width(0)).Children(func() {
				mygoui.Text(t(s.tr, lang, "settings.autoStopOnSilence")).Style(style.FontSize(13), style.FontWeight(style.Medium))
				mygoui.Text(func() string {
					if autoStopOnSilence.Get() {
						return t(s.tr, lang, "settings.autoStopOnSilenceDescOn")
					}
					return t(s.tr, lang, "settings.autoStopOnSilenceDescOff")
				}).Style(mutedTextStyle)
			})
			mygoui.Switch(autoStopOnSilence, "").Label(t(s.tr, lang, "settings.autoStopOnSilence"))
		})
	})
}

func renderSettingsAppearanceCard(s *appState, lang domain.Language) {
	draft := s.settingsDraft.Peek()

	initLangIdx := 0
	if lang == domain.LanguageChinese {
		initLangIdx = 1
	}
	langIdx := mygoui.NewSignal(initLangIdx)
	watchChange(langIdx.Get, func(idx int) {
		if idx == 1 {
			s.setLanguage(domain.LanguageChinese)
		} else {
			s.setLanguage(domain.LanguageEnglish)
		}
	})

	initThemeIdx := 0
	switch draft.Theme {
	case domain.ThemeLight:
		initThemeIdx = 1
	case domain.ThemeDark:
		initThemeIdx = 2
	}
	themeIdx := mygoui.NewSignal(initThemeIdx)
	watchChange(themeIdx.Get, func(idx int) {
		switch idx {
		case 1:
			s.setTheme(domain.ThemeLight)
		case 2:
			s.setTheme(domain.ThemeDark)
		default:
			s.setTheme(domain.ThemeSystem)
		}
	})

	openLogin := mygoui.NewSignal(draft.OpenAtLogin)
	watchChange(openLogin.Get, func(v bool) {
		s.settingsDraft.Update(func(c domain.Settings) domain.Settings { c.OpenAtLogin = v; return c })
		s.settingsDirty.Set(true)
	})

	showTrayIcon := mygoui.NewSignal(!draft.HideTrayIcon)
	watchChange(showTrayIcon.Get, func(v bool) {
		s.settingsDraft.Update(func(c domain.Settings) domain.Settings { c.HideTrayIcon = !v; return c })
		s.settingsDirty.Set(true)
	})

	startMinimized := mygoui.NewSignal(draft.StartMinimized)
	watchChange(startMinimized.Get, func(v bool) {
		s.settingsDraft.Update(func(c domain.Settings) domain.Settings { c.StartMinimized = v; return c })
		s.settingsDirty.Set(true)
	})

	saveHistoryAudio := mygoui.NewSignal(draft.History.SaveAudio())
	watchChange(saveHistoryAudio.Get, func(v bool) {
		s.settingsDraft.Update(func(c domain.Settings) domain.Settings { c.History.DisableAudio = !v; return c })
		s.settingsDirty.Set(true)
	})

	mygoui.Column().Style(cardStyle, style.Gap(12)).Children(func() {
		mygoui.Text(t(s.tr, lang, "settings.appearanceAndStartup")).Style(sectionTitleStyle)

		mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Justify(style.SpaceBetween)).Children(func() {
			mygoui.Text(t(s.tr, lang, "settings.language")).Style(style.FontSize(13), style.FontWeight(style.Medium))
			mygoui.Segmented(langIdx, "English", "简体中文").Label(t(s.tr, lang, "settings.language"))
		})

		mygoui.Divider()

		mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Justify(style.SpaceBetween)).Children(func() {
			mygoui.Text(t(s.tr, lang, "settings.theme")).Style(style.FontSize(13), style.FontWeight(style.Medium))
			mygoui.Segmented(
				themeIdx,
				t(s.tr, lang, "settings.theme.system"),
				t(s.tr, lang, "settings.theme.light"),
				t(s.tr, lang, "settings.theme.dark"),
			).Label(t(s.tr, lang, "settings.theme"))
		})

		mygoui.Divider()

		settingSwitchRow(
			t(s.tr, lang, "settings.launchAtStartup"),
			t(s.tr, lang, "settings.launchAtStartupDesc"),
			openLogin,
		)

		mygoui.Divider()

		settingSwitchRow(
			t(s.tr, lang, "settings.startMinimized"),
			t(s.tr, lang, "settings.startMinimizedDesc"),
			startMinimized,
		)

		mygoui.Divider()

		settingSwitchRow(
			t(s.tr, lang, "settings.showTrayIcon"),
			t(s.tr, lang, "settings.showTrayIconDesc"),
			showTrayIcon,
		)

		mygoui.Show(func() bool {
			draft := s.settingsDraft.Get()
			return draft.StartMinimized && draft.HideTrayIcon
		}, func() {
			mygoui.Row().Style(
				style.Padding(9, 12),
				style.Radius(8),
				style.BorderWidth(1),
				style.Gap(8),
				style.Dynamic(func() style.Attr {
					fg, bg := toneColors(mygoui.Current().Theme().Dark, toneWarning)
					return style.Of(style.Background(bg), style.BorderColor(fg.Alpha(0.35)))
				}),
			).Children(func() {
				mygoui.Text(t(s.tr, lang, "settings.launchNoEntry")).Style(style.FontSize(12), style.Grow(1), style.Width(0))
			})
		})

		mygoui.Divider()

		settingSwitchRow(
			t(s.tr, lang, "settings.saveHistoryAudio"),
			t(s.tr, lang, "history.replayStorage"),
			saveHistoryAudio,
		)
	})
}

func renderSettingsPermissions(s *appState, lang domain.Language) {
	mygoui.Column().Style(cardStyle, style.Gap(12)).Children(func() {
		mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Justify(style.SpaceBetween)).Children(func() {
			mygoui.Column().Style(style.Gap(4), style.Grow(1)).Children(func() {
				mygoui.Text(t(s.tr, lang, "permissions.title")).Style(sectionTitleStyle)
				mygoui.Text(t(s.tr, lang, "permissions.description")).Style(mutedTextStyle)
			})
			mygoui.Button(t(s.tr, lang, "permissions.recheck")).OnClick(s.refreshPermissions)
		})
		renderPermissionItems(
			s,
			lang,
			domain.PermissionMicrophone,
			domain.PermissionAccessibility,
			domain.PermissionInputMonitoring,
			domain.PermissionSpeechRecognition,
			domain.PermissionScreenRecording,
		)
	})
}

func renderPermissionItems(s *appState, lang domain.Language, perms ...domain.Permission) {
	mygoui.Column().Style(style.Gap(10)).Children(func() {
		for _, p := range perms {
			perm := p
			title := permissionTitle(s.tr, lang, perm)
			desc := permissionDesc(s.tr, lang, perm)

			mygoui.Row().Style(
				subtleCardStyle,
				style.Direction(style.Horizontal),
				style.Align(style.Center),
				style.Justify(style.SpaceBetween),
				style.Gap(12),
			).Children(func() {
				mygoui.Column().Style(style.Gap(4), style.Grow(1), style.Width(0)).Children(func() {
					mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(8)).Children(func() {
						mygoui.Text(title).Style(style.FontSize(13), style.FontWeight(style.Semibold))
						if perm == domain.PermissionScreenRecording {
							statusBadge(t(s.tr, lang, "permissions.optional"), toneNeutral)
						}
						reactiveStatusBadge(
							func() string {
								lbl, _ := permissionStateLabel(s.tr, lang, permissionStateFromStatus(s.permStatus.Get(), perm))
								return lbl
							},
							func() badgeTone {
								_, tn := permissionStateLabel(s.tr, lang, permissionStateFromStatus(s.permStatus.Get(), perm))
								return tn
							},
						)
					})
					mygoui.Text(desc).Style(mutedTextStyle)
				})

				mygoui.Row().Style(style.Direction(style.Horizontal), style.Gap(8), style.NoShrink(true)).Children(func() {
					mygoui.Button(t(s.tr, lang, "permissions.request")).
						Label(fmt.Sprintf("%s %s", t(s.tr, lang, "permissions.request"), title)).
						Disabled(func() bool {
							return permissionStateFromStatus(s.permStatus.Get(), perm) == domain.PermissionGranted
						}).
						OnClick(func() { s.requestPermission(perm) })

					mygoui.Button(t(s.tr, lang, "permissions.openSettings")).
						Label(fmt.Sprintf("%s %s", t(s.tr, lang, "permissions.openSettings"), title)).
						OnClick(func() { s.openPermissionSettings(perm) })
				})
			})
		}
	})
}

func formatConnectionError(prefix string, err error) string {
	if err == nil {
		return prefix
	}
	detail := strings.TrimSpace(err.Error())
	if detail == "" {
		return prefix
	}
	if len(detail) > 120 {
		detail = detail[:120] + "…"
	}
	return fmt.Sprintf("%s: %s", prefix, detail)
}

func settingSwitchRow(title, desc string, sig *mygoui.Signal[bool]) {
	mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Justify(style.SpaceBetween), style.Gap(12)).Children(func() {
		mygoui.Column().Style(style.Gap(2), style.Grow(1), style.Width(0)).Children(func() {
			mygoui.Text(title).Style(style.FontSize(13), style.FontWeight(style.Medium))
			if desc != "" {
				mygoui.Text(desc).Style(mutedTextStyle)
			}
		})
		mygoui.Switch(sig, "").Label(title)
	})
}

func settingsKeycapBadge(label string) {
	mygoui.Box().Style(
		style.Padding(2, 8),
		style.MinWidth(44),
		style.Radius(6),
		style.Align(style.Center),
		style.Justify(style.Center),
		style.Background(style.Palette.Surface),
		style.BorderWidth(1),
		style.BorderColor(style.Palette.Border),
		style.NoShrink(true),
	).Children(func() {
		mygoui.Text(label).Style(style.FontSize(11), style.FontWeight(style.Semibold), style.NoWrap(true))
	})
}

func renderSTTQuickLanguagesSection(s *appState, lang domain.Language) {
	candidates := sttQuickLanguageOptions(lang)
	mygoui.Column().Style(style.Gap(8)).Children(func() {
		mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Justify(style.SpaceBetween), style.Gap(8)).Children(func() {
			mygoui.Column().Style(style.Gap(2), style.Grow(1), style.Width(0)).Children(func() {
				mygoui.Text(t(s.tr, lang, "settings.sttQuickLanguages")).Style(style.FontSize(12.5), style.FontWeight(style.Semibold))
				mygoui.Text(t(s.tr, lang, "settings.sttQuickLanguagesHint")).Style(mutedTextStyle)
			})
			mygoui.Button(t(s.tr, lang, "settings.cycleLanguage")).
				Label(t(s.tr, lang, "settings.cycleLanguage")).
				Style(style.Padding(4, 10), style.NoShrink(true)).
				OnClick(s.cycleSTTLanguage)
		})

		mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(6), style.Wrap(true)).Children(func() {
			for _, opt := range candidates {
				item := opt
				mygoui.ButtonBase().
					Label("Toggle language "+item.Value).
					OnClick(func() {
						s.settingsDraft.Update(func(c domain.Settings) domain.Settings {
							c.STT.Languages = toggleSTTCandidateLanguage(c.STT.Languages, item.Value)
							return c
						})
						s.settingsDirty.Set(true)
					}).
					Style(
						style.Direction(style.Horizontal),
						style.Align(style.Center),
						style.Gap(5),
						style.Padding(5, 10),
						style.Radius(999),
						style.BorderWidth(1),
						style.Cursor(style.CursorPointer),
						style.Dynamic(func() style.Attr {
							tk := TokensFor(mygoui.Current().Theme().Dark)
							if containsSTTLanguage(s.settingsDraft.Get().STT.Languages, item.Value) {
								return style.Of(
									style.Background(tk.AccentSoft),
									style.BorderColor(tk.Accent),
									style.TextColor(tk.Accent),
								)
							}
							return style.Of(
								style.Background(style.Palette.Surface),
								style.BorderColor(tk.Border),
								style.TextColor(tk.TextMuted),
							)
						}),
					).
					Children(func() {
						mygoui.Text(func() string {
							if containsSTTLanguage(s.settingsDraft.Get().STT.Languages, item.Value) {
								return "✓ " + item.Label
							}
							return item.Label
						}).Style(style.FontSize(11.5), style.FontWeight(style.Medium), style.NoWrap(true))
					})
			}
		})
	})
}
