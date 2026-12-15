package ui

import (
	"context"
	"fmt"
	"log"
	"math"
	"strings"
	"time"

	"github.com/egoist/mygo/style"
	mygoui "github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/agentcli"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/i18n"
	"github.com/ybbapp/mypeless/internal/profile"
	"github.com/ybbapp/mypeless/internal/updater"
)

func renderSettingsPage(s *appState, lang domain.Language) {
	activeTab := s.settingsTab
	if activeTab.Peek() < 0 || activeTab.Peek() > 3 {
		activeTab.Set(0)
	}
	tabs := []string{
		t(s.tr, lang, "settings.speechRecognition"),
		t(s.tr, lang, "settings.aiConfig"),
		t(s.tr, lang, "settings.basicAndPermissions"),
		t(s.tr, lang, "sync.title"),
	}

	mygoui.Column().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
		mygoui.Row().Style(
			style.Direction(style.Horizontal),
			style.Align(style.Center),
			style.Padding(8, 24),
			style.BorderWidth(0, 0, 1, 0),
			style.BorderColor(style.Palette.Border),
			style.Background(style.Palette.Surface),
			style.NoShrink(true),
		).Children(func() {
			mygoui.Tabs(activeTab, tabs...)
		})

		// Active settings tab content
		mygoui.ScrollView().Style(style.Grow(1), style.Width(style.Fill)).Children(func() {
			mygoui.Column().Style(style.Padding(20, 24), style.Gap(16)).Children(func() {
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
				type tabVersion struct{ tab, revision int }
				mygoui.DynamicOn(func() tabVersion {
					if activeTab.Get() == 3 {
						return tabVersion{tab: 3}
					}
					return tabVersion{activeTab.Get(), s.settingsRevision.Get()}
				}, func(version tabVersion) {
					switch version.tab {
					case 3:
						renderSyncCard(s, lang)
					case 1:
						renderSettingsAIConfig(s, lang)
					case 2:
						renderSettingsBasicsAndPermissions(s, lang)
					default:
						renderSettingsSpeech(s, lang)
					}
				})
			})
		})

		// Save bar
		mygoui.Row().Style(
			style.Direction(style.Horizontal),
			style.Align(style.Center),
			style.Justify(style.SpaceBetween),
			style.Padding(12, 24),
			style.BorderWidth(1, 0, 0, 0),
			style.BorderColor(style.Palette.Border),
			style.Background(style.Palette.Surface),
			style.NoShrink(true),
		).Children(func() {
			mygoui.Show(s.settingsDirty, func() {
				statusBadge(t(s.tr, lang, "settings.unsavedChanges"), toneWarning)
			}, func() {
				mygoui.Text(func() string {
					if status := s.snap.Get().Sync; status.Enabled {
						key, _ := syncStatus(status)
						return t(s.tr, lang, key)
					}
					return t(s.tr, lang, "settings.storedLocally")
				}).Style(mutedTextStyle)
			})

			mygoui.Row().Style(style.Direction(style.Horizontal), style.Gap(8)).Children(func() {
				mygoui.Button(t(s.tr, lang, "common.reset")).
					Disabled(func() bool { return !s.settingsDirty.Get() }).
					OnClick(func() {
						s.clearSecretDrafts()
						s.replaceSettingsDraft(s.snap.Peek().Settings)
						s.settingsDirty.Set(false)
					})
				mygoui.PrimaryButton(t(s.tr, lang, "common.save")).
					Label("Save Settings").
					Disabled(s.syncBusy.Get).
					OnClick(func() {
						s.updateSettings(s.settingsDraft.Peek(), func() {
							s.toast(t(s.tr, lang, "common.done"))
						})
					})
			})
		})
	})
}

// Tab 1 (index 0): Speech Recognition & Microphone
func renderSettingsSpeech(s *appState, lang domain.Language) {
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
	watchChange(devSelected.Get, func(name string) {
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
	mygoui.Column().Style(cardStyle, style.Gap(12)).Children(func() {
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
					Label("Test Microphone").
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

		// Show compact phone-mic pairing guide ONLY when neither a physical mic nor a connected phone mic exists.
		mygoui.Show(func() bool { return hasNoMicOrPhone(s) }, func() {
			mygoui.Row().Style(
				subtleCardStyle,
				style.Direction(style.Horizontal),
				style.Align(style.Center),
				style.Justify(style.SpaceBetween),
				style.Gap(12),
			).Children(func() {
				mygoui.Text(t(s.tr, lang, "settings.micNoDeviceGuide")).Style(mutedTextStyle, style.Grow(1), style.Width(0))
				mygoui.Button(t(s.tr, lang, "settings.goHomePairPhoneMic")).
					Label(t(s.tr, lang, "settings.goHomePairPhoneMic")).
					Style(style.NoShrink(true)).
					OnClick(func() { s.page.Set(PageHome) })
			})
		})
	})

	// Card 2: Speech-to-Text (Engine + Language + Model only; zero server/key forms)
	providers := []domain.STTProvider{
		domain.STTAppleSpeech,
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

	hasSTTKey := mygoui.NewSignal(false)
	sttKeyChecked := mygoui.NewSignal(s.ctrl == nil || !isCloudSTTProvider(draft.STT.Provider))

	checkSTTKey := func(prov domain.STTProvider, key string, markPending bool) {
		if s.ctrl == nil || !isCloudSTTProvider(prov) {
			if markPending {
				hasSTTKey.Set(false)
				sttKeyChecked.Set(true)
			}
			return
		}
		if key == "" {
			key = "stt." + string(prov)
		}
		if markPending {
			sttKeyChecked.Set(false)
		}
		s.runAsync(func() {
			ok, err := s.ctrl.HasCredential(s.ctx, key)
			s.post(func() {
				hasSTTKey.Set(err == nil && ok)
				sttKeyChecked.Set(true)
			})
		})
	}
	if isCloudSTTProvider(draft.STT.Provider) {
		checkSTTKey(draft.STT.Provider, draft.STT.CredentialKey, false)
	}

	watchChange(provSelected.Get, func(name string) {
		for i, n := range provNames {
			if n == name {
				p := providers[i]
				s.settingsDraft.Update(func(cfg domain.Settings) domain.Settings {
					applySTTProviderDefaults(&cfg.STT, p, lang)
					return cfg
				})
				nextSTT := s.settingsDraft.Peek().STT
				s.settingsDirty.Set(true)
				checkSTTKey(p, nextSTT.CredentialKey, true)
				break
			}
		}
	})
	watchChange(sttOnDeviceSig.Get, func(v bool) {
		s.settingsDraft.Update(func(c domain.Settings) domain.Settings { c.STT.RequireOnDevice = v; return c })
		s.settingsDirty.Set(true)
	})

	mygoui.Column().Style(cardStyle, style.Gap(12)).Children(func() {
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

				mygoui.Column().Style(subtleCardStyle, style.Gap(10)).Children(func() {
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
					renderOMLXRecommendationCallout(s, lang, func() {
						provSelected.Set(sttProviderName(s.tr, lang, domain.STTOMLX))
					})
				})
				return
			}

			if prov == domain.STTOMLX {
				renderOMLXSpeechPicker(s, lang)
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

				// Compact missing-key strip -> jumps straight to Tab 1 Cloud STT Keys
				mygoui.Show(func() bool { return sttKeyChecked.Get() && !hasSTTKey.Get() }, func() {
					mygoui.Divider()
					mygoui.Row().Style(
						style.Direction(style.Horizontal),
						style.Align(style.Center),
						style.Justify(style.SpaceBetween),
						style.Gap(10),
						style.Wrap(true),
					).Children(func() {
						statusBadge(t(s.tr, lang, "settings.sttKeyMissing"), toneWarning)
						mygoui.Button(t(s.tr, lang, "settings.sttGoConfigureKey")).
							Label(t(s.tr, lang, "settings.sttGoConfigureKey")).
							OnClick(func() { s.openAIConfigTab(true) })
					})
				})
			})
		})
	})

	// Card 3: AI Polish (behavior only; provider config lives on Tab 1 AI Config)
	renderSettingsAIPolishBehaviorCard(s, lang)

	// Card 4: Polish Rules & Personal Vocabulary (Markdown dir + Agent maintenance + quick vocab)
	renderSettingsProfileAndVocabCard(s, lang)
}

func renderSettingsAIPolishBehaviorCard(s *appState, lang domain.Language) {
	draft := s.settingsDraft.Peek()
	autoPolish := mygoui.NewSignal(draft.AutoPolish)
	fastPathEnabled := mygoui.NewSignal(!draft.DisablePolishFastPath)
	minCharsSig := mygoui.NewSignal(float64(draft.EffectivePolishMinChars()))

	watchChange(autoPolish.Get, func(v bool) {
		s.settingsDraft.Update(func(c domain.Settings) domain.Settings { c.AutoPolish = v; return c })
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

	icons := getIcons()
	mygoui.Column().Style(cardStyle, style.Gap(12)).Children(func() {
		// Top row: AI Polish + status badge + master switch
		mygoui.Row().Style(
			style.Direction(style.Horizontal),
			style.Align(style.Center),
			style.Justify(style.SpaceBetween),
			style.Gap(10),
			style.Wrap(true),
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
				reactiveStatusBadge(func() string {
					if autoPolish.Get() {
						return t(s.tr, lang, "home.enabled")
					}
					return t(s.tr, lang, "home.disabled")
				}, func() badgeTone {
					if autoPolish.Get() {
						return toneSuccess
					}
					return toneNeutral
				})
			})
			mygoui.Switch(autoPolish, t(s.tr, lang, "settings.enableAiPolish")).Label(t(s.tr, lang, "settings.enableAiPolish"))
		})

		mygoui.Show(autoPolish, func() {
			// Single-line current polish service summary + jump to Tab 1 AI Config
			mygoui.Row().Style(
				subtleCardStyle,
				style.Direction(style.Horizontal),
				style.Align(style.Center),
				style.Justify(style.SpaceBetween),
				style.Gap(10),
				style.Wrap(true),
			).Children(func() {
				mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(8), style.Grow(1), style.Wrap(true)).Children(func() {
					mygoui.Text(t(s.tr, lang, "settings.aiPolishCurrentService")).Style(smallLabelStyle)
					mygoui.Text(func() string {
						summary := formatLLMServiceSummary(lang, s.settingsDraft.Get().LLM)
						if summary == "" {
							return t(s.tr, lang, "settings.aiPolishNotConfigured")
						}
						return summary
					}).Style(style.FontSize(13), style.FontWeight(style.Medium))
				})
				mygoui.Button(t(s.tr, lang, "settings.aiPolishChangeConfig")).
					Label(t(s.tr, lang, "settings.aiPolishChangeConfig")).
					OnClick(func() { s.openAIConfigTab(false) })
			})

			// Conditional real-world pitfall warning: SenseVoiceSmall + local oMLX LLM
			mygoui.Show(func() bool {
				cfg := s.settingsDraft.Get()
				return cfg.STT.Provider == domain.STTOMLX &&
					strings.EqualFold(strings.TrimSpace(cfg.STT.Model), "SenseVoiceSmall") &&
					strings.EqualFold(strings.TrimSpace(cfg.LLM.Provider), "omlx")
			}, func() {
				mygoui.Row().Style(
					style.Direction(style.Horizontal),
					style.Align(style.Center),
					style.Padding(9, 12),
					style.Radius(8),
					style.BorderWidth(1),
					style.Gap(8),
					style.Dynamic(func() style.Attr {
						fg, bg := toneColors(mygoui.Current().Theme().Dark, toneWarning)
						return style.Of(style.Background(bg), style.BorderColor(fg.Alpha(0.32)), style.TextColor(fg))
					}),
				).Children(func() {
					mygoui.Text(t(s.tr, lang, "settings.aiPolishSenseVoiceLocalWarning")).Style(style.FontSize(12), style.Grow(1), style.Width(0))
				})
			})

			// Smart fast path switch + min-char threshold slider
			settingSwitchRow(
				t(s.tr, lang, "settings.polishFastPath"),
				t(s.tr, lang, "settings.polishFastPathDesc"),
				fastPathEnabled,
			)

			mygoui.Show(fastPathEnabled, func() {
				mygoui.Column().Style(subtleCardStyle, style.Padding(8, 12), style.Gap(5)).Children(func() {
					mygoui.Row().Style(
						style.Direction(style.Horizontal),
						style.Align(style.Center),
						style.Justify(style.SpaceBetween),
						style.Gap(10),
					).Children(func() {
						mygoui.Text(t(s.tr, lang, "settings.polishMinChars")).Style(style.FontSize(12.5), style.FontWeight(style.Medium))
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

			// Lightweight Space-to-skip callout strip
			mygoui.Row().Style(
				style.Direction(style.Horizontal),
				style.Align(style.Center),
				style.Padding(9, 12),
				style.Radius(8),
				style.BorderWidth(1),
				style.Gap(8),
				style.Dynamic(func() style.Attr {
					fg, bg := toneColors(mygoui.Current().Theme().Dark, toneAccent)
					return style.Of(style.Background(bg), style.BorderColor(fg.Alpha(0.24)))
				}),
			).Children(func() {
				settingsKeycapBadge("Space")
				mygoui.Text(t(s.tr, lang, "settings.aiPolishSkipTip")).Style(style.FontSize(12), style.Grow(1), style.Width(0))
			})
		}, func() {
			mygoui.Row().Style(subtleCardStyle, style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(10)).Children(func() {
				mygoui.Text(t(s.tr, lang, "settings.aiPolishOffHint")).Style(mutedTextStyle, style.Grow(1), style.Width(0))
			})
		})
	})
}

func renderSettingsProfileAndVocabCard(s *appState, lang domain.Language) {
	cardCtx, cardCancel := context.WithCancel(s.ctx)
	mygoui.OnCleanup(cardCancel)

	initSum := profile.Summary{}
	summarySig := mygoui.NewSignal(&initSum)
	summaryLoaded := mygoui.NewSignal(s.opts.Profile == nil)
	vocabRevision := mygoui.NewSignal(0)

	initRun := agentcli.RunState{Status: "idle"}
	if s.opts.AgentCLI != nil {
		initRun = s.opts.AgentCLI.RunState()
	}
	runStateSig := mygoui.NewSignal(&initRun)
	historySig := mygoui.NewSignalFunc([]agentcli.MaintenanceRecord(nil), nil)
	logsExpanded := mygoui.NewSignal(false)

	getRunState := func() agentcli.RunState {
		if ptr := runStateSig.Get(); ptr != nil {
			return *ptr
		}
		return agentcli.RunState{Status: "idle"}
	}
	peekRunState := func() agentcli.RunState {
		if ptr := runStateSig.Peek(); ptr != nil {
			return *ptr
		}
		return agentcli.RunState{Status: "idle"}
	}

	loadSummary := func(reload bool, notify bool) {
		if s.opts.Profile == nil {
			return
		}
		s.runAsync(func() {
			var sum profile.Summary
			var err error
			if reload {
				sum, err = s.opts.Profile.Reload()
			} else {
				sum = s.opts.Profile.Summary()
			}
			s.post(func() {
				if cardCtx.Err() != nil {
					return
				}
				cp := sum
				summarySig.Set(&cp)
				summaryLoaded.Set(true)
				if reload {
					vocabRevision.Set(vocabRevision.Peek() + 1)
					if notify {
						if err != nil {
							s.toast(t(s.tr, lang, "settings.profile.reloaded"))
						} else {
							s.toast(t(s.tr, lang, "settings.profile.reloaded"))
						}
					}
				}
			})
		})
	}
	if s.opts.Profile != nil {
		loadSummary(false, false)
	}

	if s.opts.AgentCLI != nil {
		runCh := s.opts.AgentCLI.SubscribeRun(cardCtx)
		if runCh != nil {
			go func() {
				var prevStatus string
				for {
					select {
					case <-cardCtx.Done():
						return
					case next, ok := <-runCh:
						if !ok {
							return
						}
						st := next
						finishedTransition := prevStatus == "running" && st.Status != "running" && st.Status != "idle" && st.Status != ""
						prevStatus = st.Status
						var hist []agentcli.MaintenanceRecord
						if finishedTransition || st.Status != "running" {
							hist = s.opts.AgentCLI.MaintenanceHistory()
						}
						s.post(func() {
							if cardCtx.Err() != nil {
								return
							}
							cp := st
							runStateSig.Set(&cp)
							if hist != nil || finishedTransition {
								historySig.Set(hist)
							}
							if finishedTransition {
								loadSummary(false, false)
							}
						})
					}
				}
			}()
		}
		s.runAsync(func() {
			hist := s.opts.AgentCLI.MaintenanceHistory()
			s.post(func() {
				if cardCtx.Err() != nil {
					return
				}
				historySig.Set(hist)
			})
		})
	}

	draft := s.settingsDraft.Peek()
	schedEnabledSig := mygoui.NewSignal(draft.ProfileMaintenance.Enabled)
	intervalOpts := profileMaintenanceIntervalOptions(lang)
	initInterval := strings.TrimSpace(draft.ProfileMaintenance.Interval)
	if initInterval == "" {
		initInterval = "daily"
	}
	schedIntervalSig := mygoui.NewSignal(labelForOption(intervalOpts, initInterval))

	watchChange(schedEnabledSig.Get, func(enabled bool) {
		s.settingsDraft.Update(func(c domain.Settings) domain.Settings {
			c.ProfileMaintenance.Enabled = enabled
			if enabled && strings.TrimSpace(c.ProfileMaintenance.Interval) == "" {
				c.ProfileMaintenance.Interval = "daily"
			}
			return c
		})
		s.settingsDirty.Set(true)
	})
	watchChange(schedIntervalSig.Get, func(lbl string) {
		val, ok := valueForOption(intervalOpts, lbl)
		if !ok {
			return
		}
		s.settingsDraft.Update(func(c domain.Settings) domain.Settings {
			c.ProfileMaintenance.Interval = val
			return c
		})
		s.settingsDirty.Set(true)
	})

	maintenancePrompt := func() string {
		if s.opts.Profile != nil {
			return s.opts.Profile.AgentMaintenancePrompt(lang)
		}
		return profile.AgentMaintenancePrompt(lang)
	}
	profileDir := func() string {
		if s.opts.Profile != nil {
			if d := strings.TrimSpace(s.opts.Profile.Dir()); d != "" {
				return d
			}
		}
		return ""
	}
	dirBadgeText := "~/.mypeless/"
	if d := profileDir(); d != "" {
		dirBadgeText = shortenHomeDir(d)
		if !strings.HasSuffix(dirBadgeText, "/") {
			dirBadgeText += "/"
		}
	}

	var vocabEditor domain.VocabularyEditor
	if provider, ok := s.ctrl.(interface {
		Vocabulary() domain.VocabularyEditor
	}); ok && provider.Vocabulary() != nil {
		vocabEditor = provider.Vocabulary()
	}

	startMaintenance := func() {
		req := agentcli.LaunchRequest{
			Title:   t(s.tr, lang, "settings.profile.agentTitle"),
			WorkDir: profileDir(),
			Prompt:  maintenancePrompt(),
		}
		cfg := s.settingsDraft.Peek().AgentCLI
		mode := strings.ToLower(strings.TrimSpace(cfg.LaunchMode))
		if mode != "" && mode != "app" {
			s.launchAgentOrFallback(lang, req, true)
			return
		}
		fallback := func() {
			s.writeClipboard(req.Prompt)
			if s.opts.Profile != nil {
				s.toast(t(s.tr, lang, "settings.agentCli.fallbackCopiedAndOpened"))
			} else {
				s.toast(t(s.tr, lang, "settings.agentCli.fallbackCopied"))
			}
		}
		if s.opts.AgentCLI == nil {
			if s.opts.Profile != nil {
				s.runAsync(func() { _ = s.opts.Profile.OpenDir() })
			}
			fallback()
			return
		}
		s.runAsync(func() {
			started, fallbackCopy := s.opts.AgentCLI.RunInApp(s.ctx, cfg, req, func(final agentcli.RunState) {
				if s.opts.Profile != nil {
					_, _ = s.opts.Profile.Reload()
				}
				if s.ctrl != nil && s.ctrl.Snapshot().Settings.Sync.Enabled {
					syncCtx, syncCancel := context.WithTimeout(s.ctx, 15*time.Second)
					_ = s.ctrl.TriggerSyncNow(syncCtx)
					syncCancel()
				}
				hist := s.opts.AgentCLI.MaintenanceHistory()
				s.post(func() {
					if cardCtx.Err() != nil {
						return
					}
					cp := final
					runStateSig.Set(&cp)
					historySig.Set(hist)
					loadSummary(false, false)
				})
			})
			if fallbackCopy {
				if s.opts.Profile != nil {
					_ = s.opts.Profile.OpenDir()
				}
				s.post(fallback)
				return
			}
			if !started {
				s.post(func() {
					s.toast(t(s.tr, lang, "settings.profile.agentBusy"))
				})
			}
		})
	}

	mygoui.Column().Style(cardStyle, style.Gap(10)).Children(func() {
		// Layer 1: Summary + Action bar
		mygoui.Row().Style(
			style.Direction(style.Horizontal),
			style.Align(style.Center),
			style.Justify(style.SpaceBetween),
			style.Gap(10),
			style.Wrap(true),
		).Children(func() {
			mygoui.Text(t(s.tr, lang, "settings.profile.title")).Style(sectionTitleStyle)
			statusBadge(dirBadgeText, toneNeutral)
		})

		mygoui.Text(func() string {
			if s.opts.Profile == nil {
				return t(s.tr, lang, "settings.profile.uninitialized")
			}
			if !summaryLoaded.Get() {
				return t(s.tr, lang, "settings.healthChecking")
			}
			ptr := summarySig.Get()
			if ptr == nil {
				return t(s.tr, lang, "settings.profile.uninitialized")
			}
			sum := *ptr
			if sum.PolishActive {
				return t(s.tr, lang, "settings.profile.summaryActive", sum.PinnedCount, sum.CorrectionCount, sum.LearnedCount, len(sum.SceneFiles))
			}
			return t(s.tr, lang, "settings.profile.summaryInactive", sum.PinnedCount, sum.CorrectionCount, sum.LearnedCount, len(sum.SceneFiles))
		}).Style(mutedTextStyle)

		mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(8), style.Wrap(true)).Children(func() {
			mygoui.PrimaryButton(t(s.tr, lang, "settings.profile.launchAgent")).
				Label(t(s.tr, lang, "settings.profile.launchAgent")).
				Disabled(func() bool { return getRunState().Status == "running" }).
				OnClick(startMaintenance)
			openBtn := mygoui.Button(t(s.tr, lang, "settings.profile.openDir")).
				Label(t(s.tr, lang, "settings.profile.openDir")).
				OnClick(func() {
					if s.opts.Profile == nil {
						return
					}
					s.runAsync(func() { _ = s.opts.Profile.OpenDir() })
				})
			if s.opts.Profile == nil {
				openBtn.Disabled(true)
			}
			mygoui.Button(t(s.tr, lang, "settings.profile.copyPrompt")).
				Label(t(s.tr, lang, "settings.profile.copyPrompt")).
				OnClick(func() {
					s.writeClipboard(maintenancePrompt())
					s.toast(t(s.tr, lang, "settings.profile.promptCopied"))
				})
			reloadBtn := mygoui.Button(t(s.tr, lang, "settings.profile.reload")).
				Label(t(s.tr, lang, "settings.profile.reload")).
				OnClick(func() { loadSummary(true, true) })
			if s.opts.Profile == nil {
				reloadBtn.Disabled(true)
			}
		})

		// Layer 2: Live Agent progress area (only visible while running or after completion)
		mygoui.Show(func() bool {
			st := getRunState().Status
			return st == "running" || st == "succeeded" || st == "failed" || st == "cancelled"
		}, func() {
			mygoui.DynamicOn(func() string {
				st := getRunState()
				return fmt.Sprintf("%s|%s|%s|%s|%d|%d|%d|%s",
					st.Status, st.AgentName, st.AgentProvider, st.LastLine,
					st.RulesChanged, st.WordsChanged, len(st.LogLines), strings.Join(st.ChangedFiles, ","))
			}, func(_ string) {
				st := peekRunState()
				renderAgentRunProgressStrip(s, lang, st, logsExpanded, func() {
					if s.opts.AgentCLI != nil {
						s.opts.AgentCLI.CancelRun()
					}
				})
			})
		})

		// Layer 3: Scheduled maintenance + Maintenance history
		mygoui.Divider()
		mygoui.Row().Style(
			style.Direction(style.Horizontal),
			style.Align(style.Center),
			style.Justify(style.SpaceBetween),
			style.Gap(10),
			style.Wrap(true),
		).Children(func() {
			mygoui.Switch(schedEnabledSig, t(s.tr, lang, "settings.profile.scheduledTitle")).
				Label(t(s.tr, lang, "settings.profile.scheduledTitle"))
			mygoui.Show(schedEnabledSig, func() {
				renderNextSchedule(s, lang)
			})
		})
		mygoui.Show(schedEnabledSig, func() {
			renderScheduleControls(s, lang, schedIntervalSig, intervalOpts)
		})

		mygoui.Show(func() bool { return len(historySig.Get()) > 0 }, func() {
			mygoui.Column().Style(style.Gap(6)).Children(func() {
				mygoui.Row().Style(style.Align(style.Center), style.Justify(style.SpaceBetween)).Children(func() {
					mygoui.Text(t(s.tr, lang, "settings.profile.historyTitle")).Style(smallLabelStyle)
					mygoui.DynamicOn(func() float64 {
						var total float64
						for _, record := range historySig.Get() {
							if record.Cost != nil {
								total += record.Cost.TotalUSD
							}
						}
						return total
					}, func(total float64) {
						if total > 0 {
							statusBadge(t(s.tr, lang, "settings.profile.totalCost", usd(total)), toneNeutral)
						}
					})
				})
				mygoui.DynamicOn(func() string {
					recs := historySig.Get()
					var b strings.Builder
					for i, r := range recs {
						if i >= 10 {
							break
						}
						fmt.Fprintf(&b, "%s|%s|%s|%d|%d|%s;", r.ID, r.Trigger, r.Status, r.RulesChanged, r.WordsChanged, strings.Join(r.ChangedFiles, ","))
						fmt.Fprintf(&b, "%v|%v;", r.Usage, r.Cost)
					}
					return b.String()
				}, func(_ string) {
					recs := historySig.Peek()
					now := s.opts.Now()
					limit := min(len(recs), 10)
					mygoui.Column().Style(style.Gap(4)).Children(func() {
						for _, rec := range recs[:limit] {
							renderMaintenanceHistoryRow(s, lang, rec, now)
						}
					})
				})
			})
		})

		// Compact quick-add vocabulary section (synced bidirectionally with vocabulary.md)
		if vocabEditor != nil {
			mygoui.Divider()
			renderQuickVocabularyControls(s, lang, vocabEditor, vocabRevision, func() {
				if s.opts.Profile != nil {
					loadSummary(false, false)
				}
			})
		}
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

func renderAgentRunProgressStrip(s *appState, lang domain.Language, st agentcli.RunState, logsExpanded *mygoui.Signal[bool], onCancel func()) {
	diffExpanded := mygoui.NewSignal(false)
	var badgeText string
	var tone badgeTone
	switch st.Status {
	case "running":
		name := strings.TrimSpace(st.AgentName)
		if name == "" && strings.TrimSpace(st.AgentProvider) != "" {
			name = agentCLIProviderShortName(st.AgentProvider)
		}
		if name != "" {
			badgeText = t(s.tr, lang, "settings.profile.runningWithAgent", name)
		} else {
			badgeText = t(s.tr, lang, "settings.profile.running")
		}
		tone = toneInfo
	case "succeeded":
		outcome, _ := maintenanceOutcome(s, lang, st.Record())
		badgeText = t(s.tr, lang, "settings.profile.doneSummary", outcome)
		tone = toneSuccess
	case "cancelled":
		badgeText = t(s.tr, lang, "settings.profile.doneCancelled")
		tone = toneNeutral
	default:
		badgeText = t(s.tr, lang, "settings.profile.doneFailed")
		tone = toneWarning
	}

	mygoui.Column().Style(subtleCardStyle, style.Gap(8)).Children(func() {
		mygoui.Row().Style(
			style.Direction(style.Horizontal),
			style.Align(style.Center),
			style.Justify(style.SpaceBetween),
			style.Gap(8),
			style.Wrap(true),
		).Children(func() {
			statusBadge(badgeText, tone)
			mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(6)).Children(func() {
				if len(st.Diffs) > 0 {
					mygoui.Button(func() string {
						if diffExpanded.Get() {
							return t(s.tr, lang, "settings.profile.hideDiff")
						}
						return t(s.tr, lang, "settings.profile.showDiff")
					}).Label(t(s.tr, lang, "settings.profile.showDiff")).OnClick(func() { diffExpanded.Set(!diffExpanded.Peek()) })
				}
				if len(st.LogLines) > 0 {
					mygoui.Button(func() string {
						if logsExpanded.Get() {
							return t(s.tr, lang, "settings.profile.hideLogs")
						}
						return t(s.tr, lang, "settings.profile.showLogs")
					}).Label(t(s.tr, lang, "settings.profile.toggleLogs")).OnClick(func() {
						logsExpanded.Set(!logsExpanded.Peek())
					})
				}
				if st.Status == "running" {
					mygoui.Button(t(s.tr, lang, "settings.profile.stopAgent")).
						Label(t(s.tr, lang, "settings.profile.stopAgent")).
						Style(dangerButtonStyle).
						OnClick(onCancel)
				}
			})
		})

		mygoui.Show(diffExpanded, func() { renderFileDiffs(s, lang, st.Diffs) })
		if st.Status == "running" {
			mygoui.ProgressBar(-1.0)
			line := strings.TrimSpace(st.LastLine)
			if line == "" {
				line = t(s.tr, lang, "settings.profile.startingAgent")
			}
			mygoui.Text(line).Style(mutedTextStyle, style.MaxLines(1))
		} else if len(st.ChangedFiles) > 0 {
			mygoui.Text(t(s.tr, lang, "settings.profile.changedFiles", strings.Join(st.ChangedFiles, ", "))).Style(mutedTextStyle, style.MaxLines(2))
		} else if st.Status == "failed" && strings.TrimSpace(st.LastLine) != "" {
			mygoui.Text(strings.TrimSpace(st.LastLine)).Style(mutedTextStyle, style.MaxLines(1))
		}

		if len(st.LogLines) > 0 {
			mygoui.Show(logsExpanded, func() {
				tail := st.LogLines
				if len(tail) > 12 {
					tail = tail[len(tail)-12:]
				}
				mygoui.Column().Style(
					style.Padding(8, 10),
					style.Radius(6),
					style.BorderWidth(1),
					style.BorderColor(style.Palette.Border),
					style.Background(style.Palette.Background),
					style.Gap(2),
				).Children(func() {
					for _, line := range tail {
						mygoui.Text(line).Style(style.FontSize(11), style.TextColor(style.Palette.TextMuted), style.MaxLines(1))
					}
				})
			})
		}
	})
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
	if rec.AgentName != "" {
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

func renderQuickVocabularyControls(s *appState, lang domain.Language, editor domain.VocabularyEditor, revision *mygoui.Signal[int], onChanged func()) {
	input := mygoui.NewSignal("")
	failed := mygoui.NewSignal(false)
	set := func(word string, pinned bool) {
		if err := editor.SetWord(strings.TrimSpace(word), pinned); err != nil {
			failed.Set(true)
			return
		}
		failed.Set(false)
		if pinned {
			input.Set("")
		}
		revision.Set(revision.Peek() + 1)
		if onChanged != nil {
			onChanged()
		}
	}
	mygoui.Column().Style(style.Gap(8)).Children(func() {
		mygoui.Row().Style(style.Direction(style.Horizontal), style.Gap(8)).Children(func() {
			label := t(s.tr, lang, "settings.vocab.input")
			mygoui.TextInput(input).Placeholder(label).Label(label).Style(style.Grow(1))
			mygoui.Button(t(s.tr, lang, "settings.vocab.add")).OnClick(func() { set(input.Peek(), true) })
		})
		mygoui.Show(failed, func() { statusBadge(t(s.tr, lang, "settings.vocab.error"), toneDanger) })
		mygoui.DynamicOn(func() [2]uint64 {
			return [2]uint64{uint64(revision.Get()), s.snap.Get().LibraryRevision}
		}, func([2]uint64) {
			words := editor.Words()
			for _, group := range []string{"settings.vocab.pinned", "settings.vocab.learned", "settings.vocab.seed"} {
				var names []string
				for _, word := range words {
					if word.Pinned == (group == "settings.vocab.pinned") && word.Seed == (group == "settings.vocab.seed") {
						names = append(names, word.Text)
					}
				}
				if len(names) == 0 {
					continue
				}
				mygoui.Text(t(s.tr, lang, group)).Style(smallLabelStyle)
				mygoui.Row().Style(style.Direction(style.Horizontal), style.Wrap(true), style.Gap(6)).Children(func() {
					for _, name := range names {
						wordText := name
						mygoui.Button(wordText + " ×").Label(t(s.tr, lang, "settings.vocab.block", wordText)).Style(style.Padding(3, 10)).OnClick(func() { set(wordText, false) })
					}
				})
			}
		})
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

// Tab 2 (index 1): AI Config (Local AI Engine oMLX + Polish LLM Service + Local Agent CLI + Cloud STT Keys)
func renderSettingsAIConfig(s *appState, lang domain.Language) {
	if s.opts.UsageSummary != nil {
		renderUsageCard(s, lang)
	}
	renderOMLXEngineCard(s, lang)
	renderSettingsLLMServiceCard(s, lang)
	renderSettingsAgentCLICard(s, lang)
	renderSettingsCloudSTTKeysCard(s, lang)
}

// Tab 1 Card 2: Polish Model Service (LLM Provider)
func renderSettingsLLMServiceCard(s *appState, lang domain.Language) {
	draft := s.settingsDraft.Peek()

	llmBaseURL := mygoui.NewSignal(draft.LLM.BaseURL)
	llmModel := mygoui.NewSignal(draft.LLM.Model)
	llmKeyInput := s.llmKeyDraft
	hasLLMKey := mygoui.NewSignal(false)
	llmTestMsg := mygoui.NewSignal("")
	llmTestOk := mygoui.NewSignal(false)
	fetchedModels := mygoui.NewSignalFunc([]string(nil), nil)

	initPresetID := detectLLMPresetIDForConfig(draft.LLM, lang)
	selectedPresetID := mygoui.NewSignal(initPresetID)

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

	watchChange(llmBaseURL.Get, func(v string) {
		s.settingsDraft.Update(func(c domain.Settings) domain.Settings { c.LLM.BaseURL = strings.TrimSpace(v); return c })
		s.settingsDirty.Set(true)
	})
	watchChange(llmModel.Get, func(v string) {
		s.settingsDraft.Update(func(c domain.Settings) domain.Settings { c.LLM.Model = strings.TrimSpace(v); return c })
		s.settingsDirty.Set(true)
	})

	llmPresets := llmProviderPresets(lang)
	llmPresetLabels := make([]string, len(llmPresets))
	for i, p := range llmPresets {
		llmPresetLabels[i] = p.Label
	}
	llmPresetSel := mygoui.NewSignal(detectLLMPresetLabelForConfig(draft.LLM, lang))
	watchChange(llmPresetSel.Get, func(lbl string) {
		llmKeyInput.Set("")
		fetchedModels.Set(nil)
		llmTestMsg.Set("")
		for _, p := range llmPresets {
			if p.Label == lbl {
				if p.ID == "omlx" {
					llmBaseURL.Set("")
					if isDefaultLLMModel(llmModel.Peek(), lang) {
						llmModel.Set("")
					}
				} else {
					if p.BaseURL != "" {
						llmBaseURL.Set(p.BaseURL)
					}
					if p.Model != "" && isDefaultLLMModel(llmModel.Peek(), lang) {
						llmModel.Set(p.Model)
					}
				}
				selectedPresetID.Set(p.ID)
				s.settingsDraft.Update(func(c domain.Settings) domain.Settings {
					c.LLM.Provider = p.ID
					if p.ID == "omlx" {
						c.LLM.BaseURL = ""
						c.LLM.CredentialKey = ""
					}
					return c
				})
				s.settingsDirty.Set(true)
				break
			}
		}
	})

	mygoui.Column().Style(cardStyle, style.Gap(12)).Children(func() {
		mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Justify(style.SpaceBetween), style.Gap(10)).Children(func() {
			mygoui.Text(t(s.tr, lang, "settings.llmService.title")).Style(sectionTitleStyle)
			mygoui.Select(llmPresetSel, llmPresetLabels).Label("LLM " + t(s.tr, lang, "settings.provider"))
		})

		// Local oMLX LLM selection tip (zero Base URL / API Key needed)
		mygoui.Show(func() bool { return selectedPresetID.Get() == "omlx" }, func() {
			mygoui.Text(t(s.tr, lang, "settings.llmOmlxTip")).Style(mutedTextStyle)
		})

		// Base URL — shown ONLY for Custom or local Ollama
		mygoui.Show(func() bool { return llmPresetNeedsBaseURL(selectedPresetID.Get()) }, func() {
			mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(10)).Children(func() {
				mygoui.Text(t(s.tr, lang, "settings.baseUrl")).Style(smallLabelStyle, style.Width(116))
				mygoui.TextInput(llmBaseURL).Placeholder("https://api.openai.com/v1").Label("LLM " + t(s.tr, lang, "settings.baseUrl")).Style(style.Grow(1))
			})
		})

		// Model + Fetch Models
		mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(10)).Children(func() {
			mygoui.Text(t(s.tr, lang, "settings.model")).Style(style.FontSize(13), style.FontWeight(style.Medium), style.Width(116))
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

		// API Key (Keychain) — hidden for oMLX (reuses Card 1 local oMLX automatically)
		mygoui.Show(func() bool { return llmPresetNeedsAPIKey(selectedPresetID.Get()) }, func() {
			mygoui.Column().Style(style.Gap(8)).Children(func() {
				mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(8)).Children(func() {
					mygoui.Text(t(s.tr, lang, "settings.apiKey")).Style(style.FontSize(13), style.FontWeight(style.Medium), style.Width(116))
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

				mygoui.Show(func() bool { return selectedPresetID.Get() == "ollama" }, func() {
					mygoui.Text(t(s.tr, lang, "settings.llmOllamaKeyHint")).Style(mutedTextStyle)
				})
			})
		})

		// Test Connection + Key Status
		mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(10), style.Wrap(true)).Children(func() {
			mygoui.Button(t(s.tr, lang, "onboarding.llm.testButton")).Label("Test LLM Connection").OnClick(func() {
				if s.ctrl == nil {
					return
				}
				cfg := s.settingsDraft.Peek().LLM
				if cfg.Provider != "omlx" && cfg.CredentialKey == "" && hasLLMKey.Peek() {
					cfg.CredentialKey = llmCredKey
				}
				llmTestMsg.Set(t(s.tr, lang, "settings.healthChecking"))
				s.runAsync(func() {
					err := s.ctrl.TestLLMConnection(context.Background(), cfg)
					if err != nil {
						log.Printf("test LLM connection (%s, model=%s): %v", cfg.BaseURL, cfg.Model, err)
					}
					s.post(func() {
						if err != nil {
							llmTestOk.Set(false)
							llmTestMsg.Set(formatConnectionError(t(s.tr, lang, "settings.connectionFailed"), err))
						} else {
							llmTestOk.Set(true)
							llmTestMsg.Set(t(s.tr, lang, "settings.connectionSuccess"))
						}
					})
				})
			})
			mygoui.Show(func() bool { return llmPresetNeedsAPIKey(selectedPresetID.Get()) && hasLLMKey.Get() }, func() {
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
}

// Tab 1 Card 3: Local Agent CLI (never errors; gentle neutral/info fallback when unavailable)
func renderSettingsAgentCLICard(s *appState, lang domain.Language) {
	cardCtx, cardCancel := context.WithCancel(s.ctx)
	mygoui.OnCleanup(cardCancel)

	draft := s.settingsDraft.Peek().AgentCLI
	provOpts := agentCLIProviderOptions(lang)
	launchModeOpts := agentCLILaunchModeOptions(lang)
	termOpts := agentCLITerminalOptions(lang)

	initLaunchMode := strings.ToLower(strings.TrimSpace(draft.LaunchMode))
	if initLaunchMode == "" {
		initLaunchMode = "app"
	}

	provSel := mygoui.NewSignal(labelForOption(provOpts, draft.Provider))
	launchModeSig := mygoui.NewSignal(initLaunchMode)
	launchModeSel := mygoui.NewSignal(labelForOption(launchModeOpts, initLaunchMode))
	termSel := mygoui.NewSignal(labelForOption(termOpts, draft.Terminal))
	cmdSig := mygoui.NewSignal(draft.Command)
	extraArgsSig := mygoui.NewSignal(draft.ExtraArgs)
	advancedOpen := mygoui.NewSignal(false)

	initDet := agentcli.Detection{}
	detSig := mygoui.NewSignal(&initDet)
	checkingSig := mygoui.NewSignal(s.opts.AgentCLI != nil)

	detectAsync := func(markChecking bool) {
		if s.opts.AgentCLI == nil {
			if markChecking {
				checkingSig.Set(false)
			}
			return
		}
		cfg := s.settingsDraft.Peek().AgentCLI
		if markChecking {
			checkingSig.Set(true)
		}
		s.runAsync(func() {
			det := s.opts.AgentCLI.Detect(cfg)
			s.post(func() {
				if cardCtx.Err() != nil {
					return
				}
				cp := det
				detSig.Set(&cp)
				checkingSig.Set(false)
			})
		})
	}
	if s.opts.AgentCLI != nil {
		detectAsync(false)
	}

	watchChange(provSel.Get, func(lbl string) {
		val, ok := valueForOption(provOpts, lbl)
		if !ok {
			return
		}
		s.settingsDraft.Update(func(c domain.Settings) domain.Settings {
			c.AgentCLI.Provider = val
			return c
		})
		s.settingsDirty.Set(true)
		if val == "custom" {
			advancedOpen.Set(true)
		}
		detectAsync(true)
	})
	watchChange(launchModeSel.Get, func(lbl string) {
		val, ok := valueForOption(launchModeOpts, lbl)
		if !ok {
			return
		}
		launchModeSig.Set(val)
		s.settingsDraft.Update(func(c domain.Settings) domain.Settings {
			c.AgentCLI.LaunchMode = val
			return c
		})
		s.settingsDirty.Set(true)
	})
	watchChange(termSel.Get, func(lbl string) {
		val, ok := valueForOption(termOpts, lbl)
		if !ok {
			return
		}
		s.settingsDraft.Update(func(c domain.Settings) domain.Settings {
			c.AgentCLI.Terminal = val
			return c
		})
		s.settingsDirty.Set(true)
	})
	watchChange(cmdSig.Get, func(v string) {
		s.settingsDraft.Update(func(c domain.Settings) domain.Settings {
			c.AgentCLI.Command = strings.TrimSpace(v)
			return c
		})
		s.settingsDirty.Set(true)
	})
	watchChange(extraArgsSig.Get, func(v string) {
		s.settingsDraft.Update(func(c domain.Settings) domain.Settings {
			c.AgentCLI.ExtraArgs = strings.TrimSpace(v)
			return c
		})
		s.settingsDirty.Set(true)
	})

	agentStatusInfo := func() (string, badgeTone) {
		if checkingSig.Get() {
			return t(s.tr, lang, "settings.agentCli.statusChecking"), toneNeutral
		}
		ptr := detSig.Get()
		if ptr == nil {
			return t(s.tr, lang, "settings.agentCli.statusNotFound"), toneNeutral
		}
		det := *ptr
		if det.Active != nil {
			name := det.Active.Name
			if strings.TrimSpace(name) == "" {
				name = agentCLIProviderShortName(det.Active.Provider)
			}
			return t(s.tr, lang, "settings.agentCli.statusReady", name), toneSuccess
		}
		if det.MissingConfigured {
			return t(s.tr, lang, "settings.agentCli.statusMissingConfigured"), toneInfo
		}
		return t(s.tr, lang, "settings.agentCli.statusNotFound"), toneNeutral
	}

	mygoui.Column().Style(cardStyle, style.Gap(12)).Children(func() {
		// Top row: Local Agent CLI + non-error semantic badge + Refresh
		mygoui.Row().Style(
			style.Direction(style.Horizontal),
			style.Align(style.Center),
			style.Justify(style.SpaceBetween),
			style.Gap(10),
			style.Wrap(true),
		).Children(func() {
			mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(8), style.Wrap(true)).Children(func() {
				mygoui.Text(t(s.tr, lang, "settings.agentCli.title")).Style(sectionTitleStyle)
				reactiveStatusBadge(func() string {
					txt, _ := agentStatusInfo()
					return txt
				}, func() badgeTone {
					_, tone := agentStatusInfo()
					return tone
				})
			})
			mygoui.Button(t(s.tr, lang, "settings.omlx.refresh")).Label("Refresh Agent CLI").OnClick(func() { detectAsync(true) })
		})

		// Agent Tool dropdown
		mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Justify(style.SpaceBetween), style.Gap(10)).Children(func() {
			mygoui.Text(t(s.tr, lang, "settings.agentCli.provider")).Style(style.FontSize(13), style.FontWeight(style.Medium))
			mygoui.Select(provSel, optionLabels(provOpts)).Label(t(s.tr, lang, "settings.agentCli.provider"))
		})

		// Launch Mode dropdown (In-app / Herdr / External Terminal)
		mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Justify(style.SpaceBetween), style.Gap(10)).Children(func() {
			mygoui.Text(t(s.tr, lang, "settings.agentCli.launchMode")).Style(style.FontSize(13), style.FontWeight(style.Medium))
			mygoui.Select(launchModeSel, optionLabels(launchModeOpts)).Label(t(s.tr, lang, "settings.agentCli.launchMode"))
		})

		// Launch Terminal dropdown — shown ONLY when Launch Mode == "terminal"
		mygoui.Show(func() bool { return launchModeSig.Get() == "terminal" }, func() {
			mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Justify(style.SpaceBetween), style.Gap(10)).Children(func() {
				mygoui.Text(t(s.tr, lang, "settings.agentCli.terminal")).Style(style.FontSize(13), style.FontWeight(style.Medium))
				mygoui.Select(termSel, optionLabels(termOpts)).Label(t(s.tr, lang, "settings.agentCli.terminal"))
			})
		})

		// Bottom row: collapsed Advanced Options toggle + Test Launch
		mygoui.Row().Style(
			style.Direction(style.Horizontal),
			style.Align(style.Center),
			style.Justify(style.SpaceBetween),
			style.Gap(10),
			style.Wrap(true),
		).Children(func() {
			mygoui.Button(func() string {
				if advancedOpen.Get() {
					return t(s.tr, lang, "settings.agentCli.advancedHide")
				}
				return t(s.tr, lang, "settings.agentCli.advancedShow")
			}).Label(t(s.tr, lang, "settings.agentCli.advancedLabel")).OnClick(func() {
				advancedOpen.Set(!advancedOpen.Peek())
			})

			mygoui.Button(t(s.tr, lang, "settings.agentCli.testLaunch")).
				Label(t(s.tr, lang, "settings.agentCli.testLaunch")).
				OnClick(func() {
					workDir := ""
					if s.opts.Profile != nil {
						workDir = s.opts.Profile.Dir()
					}
					s.launchAgentOrFallback(lang, agentcli.LaunchRequest{
						Title:   t(s.tr, lang, "settings.agentCli.testTitle"),
						WorkDir: workDir,
						Prompt:  t(s.tr, lang, "settings.agentCli.testPrompt"),
					}, false)
				})
		})

		// Collapsible Advanced Options (Command Path + Extra Args)
		mygoui.Show(advancedOpen, func() {
			mygoui.Column().Style(subtleCardStyle, style.Gap(8)).Children(func() {
				mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(10)).Children(func() {
					mygoui.Text(t(s.tr, lang, "settings.agentCli.command")).Style(smallLabelStyle, style.Width(100))
					mygoui.TextInput(cmdSig).
						Placeholder(t(s.tr, lang, "settings.agentCli.commandPlaceholder")).
						Label(t(s.tr, lang, "settings.agentCli.command")).
						Style(style.Grow(1))
				})
				mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(10)).Children(func() {
					mygoui.Text(t(s.tr, lang, "settings.agentCli.extraArgs")).Style(smallLabelStyle, style.Width(100))
					mygoui.TextInput(extraArgsSig).
						Placeholder(t(s.tr, lang, "settings.agentCli.extraArgsPlaceholder")).
						Label(t(s.tr, lang, "settings.agentCli.extraArgs")).
						Style(style.Grow(1))
				})
				renderPricingSource(s, lang)
			})
		})
	})
}

// Tab 1 Card 4: Cloud Speech API Keys (collapsed by default; auto-expanded if STT.Provider is cloud or navigated from Tab 0)
func renderSettingsCloudSTTKeysCard(s *appState, lang domain.Language) {
	draft := s.settingsDraft.Peek()
	initOpen := isCloudSTTProvider(draft.STT.Provider) || s.cloudSTTKeysExpanded.Peek()
	expanded := mygoui.NewSignal(initOpen)

	cloudProvs := cloudSTTProviders()
	cloudNames := make([]string, len(cloudProvs))
	for i, p := range cloudProvs {
		cloudNames[i] = sttProviderName(s.tr, lang, p)
	}
	initCloudProv := domain.STTOpenAI
	if isCloudSTTProvider(draft.STT.Provider) {
		initCloudProv = draft.STT.Provider
	}
	selectedProv := mygoui.NewSignal(initCloudProv)
	selectedProvName := mygoui.NewSignal(sttProviderName(s.tr, lang, initCloudProv))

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
	checkKey(initCloudProv)

	watchChange(selectedProvName.Get, func(name string) {
		sttKeyInput.Set("")
		sttTestMsg.Set("")
		for i, n := range cloudNames {
			if n == name {
				p := cloudProvs[i]
				selectedProv.Set(p)
				if p == domain.STTOpenAI && s.settingsDraft.Peek().STT.Provider == domain.STTOpenAI {
					sttBaseURLSig.Set(s.settingsDraft.Peek().STT.BaseURL)
				}
				checkKey(p)
				break
			}
		}
	})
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
		// Collapsible header row
		mygoui.Row().Style(
			style.Direction(style.Horizontal),
			style.Align(style.Center),
			style.Justify(style.SpaceBetween),
			style.Gap(10),
			style.Wrap(true),
		).Children(func() {
			mygoui.Button(func() string {
				if expanded.Get() {
					return t(s.tr, lang, "settings.cloudSttKeys.hide")
				}
				return t(s.tr, lang, "settings.cloudSttKeys.show")
			}).Label(t(s.tr, lang, "settings.cloudSttKeys.title")).OnClick(func() {
				expanded.Set(!expanded.Peek())
			})
			mygoui.Show(hasSTTKey, func() {
				statusBadge(t(s.tr, lang, "settings.credentialSaved"), toneSuccess)
			})
		})

		mygoui.Show(expanded, func() {
			mygoui.Column().Style(subtleCardStyle, style.Gap(10)).Children(func() {
				// Cloud STT provider picker
				mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Justify(style.SpaceBetween), style.Gap(10)).Children(func() {
					mygoui.Text(t(s.tr, lang, "settings.provider")).Style(smallLabelStyle)
					mygoui.Select(selectedProvName, cloudNames).Label("Cloud STT " + t(s.tr, lang, "settings.provider"))
				})

				mygoui.Show(func() bool { return selectedProv.Get() == domain.STTVolcengine }, func() {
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
						key := credKeyFor(selectedProv.Peek())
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
							key := credKeyFor(selectedProv.Peek())
							s.runAsync(func() {
								if err := s.ctrl.DeleteCredential(s.ctx, key); err == nil {
									s.post(func() { hasSTTKey.Set(false) })
								}
							})
						})
					})
				})

				// Optional Base URL for OpenAI-compatible proxy/self-hosted
				mygoui.Show(func() bool { return selectedProv.Get() == domain.STTOpenAI }, func() {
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
						prov := selectedProv.Peek()
						cfg := s.settingsDraft.Peek().STT
						if cfg.Provider != prov {
							cfg = domain.STTConfig{
								Provider:      prov,
								Model:         sttDefaultModel(prov),
								CredentialKey: credKeyFor(prov),
							}
							if prov == domain.STTOpenAI {
								cfg.BaseURL = strings.TrimSpace(sttBaseURLSig.Peek())
							}
						}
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
		})
	})
}

// Tab 3 (index 2): Basics & Permissions (Primary Hotkey + Appearance & Startup + macOS Permissions)
func renderSettingsBasicsAndPermissions(s *appState, lang domain.Language) {
	renderSettingsPrimaryHotkeyCard(s, lang)
	renderSettingsAppearanceCard(s, lang)
	renderSettingsPermissions(s, lang)
	renderSettingsAboutCard(s, lang)
}

func renderSettingsAboutCard(s *appState, lang domain.Language) {
	ver := s.appVersion()
	if ver == "" && s.opts.Updater == nil {
		return
	}
	mygoui.Column().Style(cardStyle, style.Gap(12)).Children(func() {
		mygoui.Text(t(s.tr, lang, "about.title")).Style(sectionTitleStyle)
		mygoui.Row().Style(
			style.Direction(style.Horizontal),
			style.Align(style.Center),
			style.Justify(style.SpaceBetween),
			style.Gap(12),
		).Children(func() {
			mygoui.Column().Style(style.Gap(3)).Children(func() {
				if ver != "" {
					mygoui.Text(t(s.tr, lang, "about.currentVersion", ver)).Style(
						style.FontSize(13.5),
						style.FontWeight(style.Semibold),
					)
				}
				if s.opts.Updater != nil {
					mygoui.Text(func() string {
						return TrayUpdateLabel(s.updateSnap.Get(), string(lang))
					}).Style(mutedTextStyle)
				}
			})
			if s.opts.Updater != nil {
				mygoui.Button(func() string {
					if s.updateSnap.Get().Phase == updater.PhaseReadyToRestart {
						return t(s.tr, lang, "about.restartUpdate")
					}
					return t(s.tr, lang, "about.checkUpdate")
				}).OnClick(func() {
					if s.updateSnap.Peek().Phase == updater.PhaseReadyToRestart {
						s.opts.Updater.RestartToApply()
						return
					}
					s.opts.Updater.CheckNow()
				})
			}
		})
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
	return []macOSHotkeyPreset{
		{
			id:      "control_double",
			label:   t(tr, lang, "settings.hotkeyPresetControlDouble"),
			binding: domain.HotkeyBinding{Mode: domain.HotkeyPTT, Modifiers: []domain.HotkeyModifier{domain.ModifierControl}, DoubleTap: true},
		},
		{
			id:      "fn_double",
			label:   t(tr, lang, "settings.hotkeyPresetFnDouble"),
			binding: domain.HotkeyBinding{Mode: domain.HotkeyPTT, Modifiers: []domain.HotkeyModifier{domain.ModifierFn}, DoubleTap: true},
		},
		{
			id:      "right_cmd_double",
			label:   t(tr, lang, "settings.hotkeyPresetRightCmdDouble"),
			binding: domain.HotkeyBinding{Mode: domain.HotkeyPTT, Key: "MetaRight", DoubleTap: true},
		},
		{
			id:      "left_cmd_double",
			label:   t(tr, lang, "settings.hotkeyPresetLeftCmdDouble"),
			binding: domain.HotkeyBinding{Mode: domain.HotkeyPTT, Key: "MetaLeft", DoubleTap: true},
		},
		{
			id:      "any_cmd_double",
			label:   t(tr, lang, "settings.hotkeyPresetAnyCmdDouble"),
			binding: domain.HotkeyBinding{Mode: domain.HotkeyPTT, Modifiers: []domain.HotkeyModifier{domain.ModifierCommand}, DoubleTap: true},
		},
		{
			id:    "custom",
			label: t(tr, lang, "settings.hotkeyPresetCustom"),
		},
	}
}

func matchMacOSHotkeyPresetID(b domain.HotkeyBinding) string {
	if !b.DoubleTap || b.DoubleTapHold || b.Toggle {
		return "custom"
	}
	switch {
	case b.Key == "" && len(b.Modifiers) == 1 && b.Modifiers[0] == domain.ModifierControl:
		return "control_double"
	case b.Key == "" && len(b.Modifiers) == 1 && b.Modifiers[0] == domain.ModifierFn:
		return "fn_double"
	case b.Key == "MetaRight" && len(b.Modifiers) == 0:
		return "right_cmd_double"
	case b.Key == "MetaLeft" && len(b.Modifiers) == 0:
		return "left_cmd_double"
	case b.Key == "" && len(b.Modifiers) == 1 && b.Modifiers[0] == domain.ModifierCommand:
		return "any_cmd_double"
	default:
		return "custom"
	}
}

func renderSettingsPrimaryHotkeyCard(s *appState, lang domain.Language) {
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

		// Primary macOS System Dictation-aligned shortcut selector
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

		// Single-line built-in controls explanation: Esc to cancel, Space to skip polish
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
				settingsKeycapBadge("2× Space")
				mygoui.Text(t(s.tr, lang, "settings.hotkeyQuickCommitShort")).Style(mutedTextStyle)
			})
			mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(6)).Children(func() {
				settingsKeycapBadge("Space")
				mygoui.Text(t(s.tr, lang, "settings.hotkeySpaceShort")).Style(mutedTextStyle)
			})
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
			t(s.tr, lang, "settings.showTrayIcon"),
			t(s.tr, lang, "settings.showTrayIconDesc"),
			showTrayIcon,
		)

		mygoui.Divider()

		settingSwitchRow(
			t(s.tr, lang, "settings.saveHistoryAudio"),
			t(s.tr, lang, "settings.saveHistoryAudioDesc"),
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

func renderPermissionList(s *appState, lang domain.Language) {
	renderPermissionItems(
		s,
		lang,
		domain.PermissionMicrophone,
		domain.PermissionAccessibility,
		domain.PermissionInputMonitoring,
		domain.PermissionSpeechRecognition,
	)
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
