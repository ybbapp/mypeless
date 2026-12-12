package ui

import (
	"context"
	"strings"

	"github.com/egoist/mygo/style"
	mygoui "github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/domain"
)

func renderOnboarding(s *appState) {
	icons := getIcons()
	c := mygoui.Current()
	titleBar := c.TitleBar()

	mygoui.DynamicOn(s.lang.Get, func(lang domain.Language) {
		sttTestStatus := mygoui.NewSignal("")
		sttTestOk := mygoui.NewSignal(false)
		apiKeyInput := mygoui.NewSignal("")

		stepTitles := []string{
			t(s.tr, lang, "onboarding.steps.welcome"),
			t(s.tr, lang, "onboarding.steps.permissions"),
			t(s.tr, lang, "onboarding.steps.speechRecognition"),
			t(s.tr, lang, "onboarding.steps.setupComplete"),
		}

		completeOnboarding := func() {
			next := s.settingsDraft.Peek()
			next.OnboardingComplete = true
			s.updateSettings(next, func() {
				s.page.Set(PageHome)
			})
		}

		mygoui.Column().Style(
			style.Width(style.Fill),
			style.Height(style.Fill),
			style.Background(style.Palette.Background),
		).Children(func() {
			// Draggable top strip + step progress bar
			mygoui.Row().DragWindow().Style(
				style.Direction(style.Horizontal),
				style.Align(style.Center),
				style.Justify(style.SpaceBetween),
				style.Dynamic(func() style.Attr {
					tb := titleBar.Get()
					topPad := max(tb.Bottom+6, 16)
					return style.Padding(topPad, 28, 12, 28)
				}),
				style.BorderWidth(0, 0, 1, 0),
				style.BorderColor(style.Palette.Border),
				style.Background(style.Palette.Surface),
				style.NoShrink(true),
			).Children(func() {
				mygoui.Row().Style(style.Align(style.Center), style.Gap(10)).Children(func() {
					mygoui.Box().Style(
						style.Width(28),
						style.Height(28),
						style.Radius(8),
						style.Align(style.Center),
						style.Justify(style.Center),
						style.Background(style.Palette.Accent),
					).Children(func() {
						mygoui.Icon(icons.brand).Style(style.Width(16), style.Height(16), style.TextColor(style.Palette.AccentText))
					})
					mygoui.Text(t(s.tr, lang, "onboarding.title")).Style(style.FontSize(15), style.FontWeight(style.Semibold))
				})

				// Step pills
				mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(8)).Children(func() {
					for i, title := range stepTitles {
						idx := i
						label := title
						mygoui.Box().Style(
							style.Padding(4, 10),
							style.Radius(999),
							style.Dynamic(func() style.Attr {
								cur := s.onboardingStep.Get()
								tk := TokensFor(mygoui.Current().Theme().Dark)
								switch {
								case cur == idx:
									return style.Of(style.Background(tk.Accent), style.TextColor(style.RGB(255, 255, 255)))
								case cur > idx:
									return style.Of(style.Background(tk.SuccessSoft), style.TextColor(tk.Success))
								default:
									return style.Of(style.Background(tk.Border.Alpha(0.5)), style.TextColor(tk.TextMuted))
								}
							}),
						).Children(func() {
							mygoui.Text(label).Style(style.FontSize(11), style.FontWeight(style.Medium), style.NoWrap(true))
						})
					}
				})

				mygoui.Button(t(s.tr, lang, "onboarding.layout.skip")).OnClick(completeOnboarding)
			})

			// Step content centered
			mygoui.ScrollView().Style(style.Grow(1), style.Width(style.Fill)).Children(func() {
				mygoui.Column().Style(
					style.Width(style.Fill),
					style.Align(style.Center),
					style.Padding(28, 32),
				).Children(func() {
					mygoui.Column().Style(
						cardStyle,
						style.Width(style.Fill),
						style.MaxWidth(640),
						style.Padding(24),
						style.Gap(16),
					).Children(func() {
						mygoui.DynamicOn(s.onboardingStep.Get, func(step int) {
							switch step {
							case 0:
								renderOnboardingWelcome(s, lang)
							case 1:
								renderOnboardingPermissions(s, lang)
							case 2:
								renderOnboardingSTTAndHotkey(s, lang, apiKeyInput, sttTestStatus, sttTestOk)
							default:
								renderOnboardingComplete(s, lang)
							}
						})
					})
				})
			})

			// Bottom navigation bar
			mygoui.Row().Style(
				style.Direction(style.Horizontal),
				style.Align(style.Center),
				style.Justify(style.SpaceBetween),
				style.Padding(14, 28),
				style.BorderWidth(1, 0, 0, 0),
				style.BorderColor(style.Palette.Border),
				style.Background(style.Palette.Surface),
				style.NoShrink(true),
			).Children(func() {
				mygoui.Show(func() bool { return s.onboardingStep.Get() > 0 }, func() {
					mygoui.Button(t(s.tr, lang, "onboarding.layout.back")).OnClick(func() {
						s.onboardingStep.Update(func(v int) int { return max(0, v-1) })
					})
				}, func() {
					mygoui.Box()
				})

				mygoui.Row().Style(style.Direction(style.Horizontal), style.Gap(10)).Children(func() {
					mygoui.Show(func() bool { return s.onboardingStep.Get() < 3 }, func() {
						mygoui.PrimaryButton(t(s.tr, lang, "onboarding.layout.next")).OnClick(func() {
							s.onboardingStep.Update(func(v int) int { return min(3, v+1) })
						})
					}, func() {
						mygoui.PrimaryButton(t(s.tr, lang, "onboarding.steps.getStarted")).OnClick(completeOnboarding)
					})
				})
			})
		})
	})
}

func renderOnboardingWelcome(s *appState, lang domain.Language) {
	icons := getIcons()
	mygoui.Row().Style(style.Align(style.Center), style.Gap(14)).Children(func() {
		mygoui.Box().Style(
			style.Width(48),
			style.Height(48),
			style.Radius(14),
			style.Align(style.Center),
			style.Justify(style.Center),
			style.Background(style.Palette.Accent),
		).Children(func() {
			mygoui.Icon(icons.brand).Style(style.Width(26), style.Height(26), style.TextColor(style.Palette.AccentText))
		})
		mygoui.Column().Style(style.Gap(4), style.Grow(1)).Children(func() {
			mygoui.Text(t(s.tr, lang, "home.welcome")).Style(pageTitleStyle)
			mygoui.Text(t(s.tr, lang, "onboarding.speakToWrite")).Style(style.FontSize(13), style.TextColor(style.Palette.TextMuted))
		})
	})

	mygoui.Divider()

	// Privacy commitment
	mygoui.Column().Style(subtleCardStyle).Children(func() {
		mygoui.Text(trBi(lang, "Local-First Privacy", "本地优先隐私承诺")).Style(style.FontSize(13), style.FontWeight(style.Semibold))
		mygoui.Text(t(s.tr, lang, "settings.storedLocally")).Style(mutedTextStyle)
	})

	// Language selector
	mygoui.Column().Style(style.Gap(8)).Children(func() {
		mygoui.Text(t(s.tr, lang, "onboarding.selectLanguage")).Style(sectionTitleStyle)
		mygoui.Text(t(s.tr, lang, "onboarding.selectLanguageDesc")).Style(mutedTextStyle)
		initLangIdx := 0
		if lang == domain.LanguageChinese {
			initLangIdx = 1
		}
		langIdx := mygoui.NewSignal(initLangIdx)
		mygoui.Watch(langIdx.Get, func(idx, prev int) {
			if idx == prev {
				return
			}
			if idx == 1 {
				s.setLanguage(domain.LanguageChinese)
			} else {
				s.setLanguage(domain.LanguageEnglish)
			}
		})
		mygoui.Segmented(langIdx, "English", "简体中文").Label(t(s.tr, lang, "settings.language")).Style(style.AlignSelf(style.Start))
	})
}

func renderOnboardingPermissions(s *appState, lang domain.Language) {
	mygoui.Row().Style(style.Align(style.Center), style.Justify(style.SpaceBetween)).Children(func() {
		mygoui.Column().Style(style.Gap(4), style.Grow(1)).Children(func() {
			mygoui.Text(t(s.tr, lang, "permissions.title")).Style(pageTitleStyle)
			mygoui.Text(t(s.tr, lang, "onboarding.permissions.subtitle")).Style(mutedTextStyle)
		})
		mygoui.Button(t(s.tr, lang, "permissions.recheck")).OnClick(s.refreshPermissions)
	})

	mygoui.Column().Style(style.Gap(10)).Children(func() {
		renderPermissionList(s, lang)
	})
}

func renderOnboardingSTTAndHotkey(
	s *appState,
	lang domain.Language,
	apiKeyInput *mygoui.Signal[string],
	sttTestStatus *mygoui.Signal[string],
	sttTestOk *mygoui.Signal[bool],
) {
	mygoui.Text(t(s.tr, lang, "onboarding.steps.speechRecognition")).Style(pageTitleStyle)
	mygoui.Text(t(s.tr, lang, "onboarding.stt.providerHint")).Style(mutedTextStyle)

	renderMicMonitorPanel(s, lang, func() string { return s.settingsDraft.Peek().AudioDeviceID })

	providers := []domain.STTProvider{
		domain.STTAppleSpeech,
		domain.STTOpenAI,
		domain.STTDeepgram,
		domain.STTAssemblyAI,
		domain.STTAliyun,
		domain.STTVolcengine,
	}
	providerNames := make([]string, len(providers))
	for i, p := range providers {
		providerNames[i] = sttProviderName(s.tr, lang, p)
	}

	curDraft := s.settingsDraft.Peek()
	selectedName := mygoui.NewSignal(sttProviderName(s.tr, lang, curDraft.STT.Provider))
	watchChange(selectedName.Get, func(name string) {
		for i, n := range providerNames {
			if n == name {
				s.settingsDraft.Update(func(cfg domain.Settings) domain.Settings {
					applySTTProviderDefaults(&cfg.STT, providers[i], lang)
					return cfg
				})
				s.settingsDirty.Set(true)
				sttTestStatus.Set("")
				break
			}
		}
	})

	mygoui.Row().Style(style.Align(style.Center), style.Justify(style.SpaceBetween)).Children(func() {
		mygoui.Text(t(s.tr, lang, "onboarding.stt.serviceLabel")).Style(smallLabelStyle)
		mygoui.Select(selectedName, providerNames).Label(t(s.tr, lang, "onboarding.stt.serviceLabel"))
	})

	mygoui.DynamicOn(func() domain.STTProvider {
		return s.settingsDraft.Get().STT.Provider
	}, func(prov domain.STTProvider) {
		if prov == domain.STTAppleSpeech || prov == "" {
			appleLangs := appleSpeechLanguageOptions(lang)
			curLoc := normalizeAppleSpeechLocale(s.settingsDraft.Peek().STT.Language, lang)
			appleLangSel := mygoui.NewSignal(labelForOption(appleLangs, curLoc))
			watchChange(appleLangSel.Get, func(lbl string) {
				if val, ok := valueForOption(appleLangs, lbl); ok {
					s.settingsDraft.Update(func(cfg domain.Settings) domain.Settings {
						cfg.STT.Language = val
						return cfg
					})
					s.settingsDirty.Set(true)
				}
			})

			onDev := mygoui.NewSignal(s.settingsDraft.Peek().STT.RequireOnDevice)
			watchChange(onDev.Get, func(v bool) {
				s.settingsDraft.Update(func(cfg domain.Settings) domain.Settings {
					cfg.STT.RequireOnDevice = v
					return cfg
				})
				s.settingsDirty.Set(true)
			})
			mygoui.Column().Style(subtleCardStyle, style.Gap(10)).Children(func() {
				mygoui.Row().Style(style.Align(style.Center), style.Justify(style.SpaceBetween)).Children(func() {
					mygoui.Text(t(s.tr, lang, "settings.sttLanguage")).Style(smallLabelStyle)
					mygoui.Select(appleLangSel, optionLabels(appleLangs)).Label(t(s.tr, lang, "settings.sttLanguage"))
				})
				mygoui.Row().Style(style.Align(style.Center), style.Justify(style.SpaceBetween)).Children(func() {
					mygoui.Text(t(s.tr, lang, "settings.onDeviceOnly")).Style(style.FontSize(13), style.FontWeight(style.Medium))
					mygoui.Switch(onDev, "").Label(t(s.tr, lang, "settings.onDeviceOnly"))
				})
				mygoui.Text(t(s.tr, lang, "onboarding.stt.appleHint")).Style(mutedTextStyle)
			})
		} else {
			mygoui.Column().Style(subtleCardStyle, style.Gap(10)).Children(func() {
				if modelOpts := sttModelOptions(prov); len(modelOpts) > 0 {
					curModel := s.settingsDraft.Peek().STT.Model
					if strings.TrimSpace(curModel) == "" {
						curModel = sttDefaultModel(prov)
					}
					modelSel := mygoui.NewSignal(labelForOption(modelOpts, curModel))
					watchChange(modelSel.Get, func(lbl string) {
						if val, ok := valueForOption(modelOpts, lbl); ok {
							s.settingsDraft.Update(func(cfg domain.Settings) domain.Settings {
								cfg.STT.Model = val
								return cfg
							})
							s.settingsDirty.Set(true)
						}
					})
					mygoui.Row().Style(style.Align(style.Center), style.Justify(style.SpaceBetween), style.Gap(10)).Children(func() {
						mygoui.Text(t(s.tr, lang, "settings.model")).Style(smallLabelStyle)
						mygoui.Select(modelSel, optionLabels(modelOpts)).Label(t(s.tr, lang, "settings.model"))
					})
				}
				mygoui.Row().Style(style.Align(style.Center), style.Gap(10)).Children(func() {
					mygoui.Text(t(s.tr, lang, "onboarding.stt.apiKeyLabel")).Style(smallLabelStyle, style.Width(100))
					mygoui.TextInput(apiKeyInput).Password(true).Placeholder(t(s.tr, lang, "onboarding.stt.apiKeyPlaceholder")).Label(t(s.tr, lang, "onboarding.stt.apiKeyLabel")).Style(style.Grow(1))
					mygoui.Button(t(s.tr, lang, "common.save")).OnClick(func() {
						key := s.settingsDraft.Peek().STT.CredentialKey
						if key == "" {
							key = "stt." + string(prov)
						}
						val := apiKeyInput.Peek()
						if val == "" || s.ctrl == nil {
							return
						}
						s.runAsync(func() {
							err := s.ctrl.SetCredential(s.ctx, key, []byte(val))
							s.post(func() {
								if err != nil {
									s.toastError(t(s.tr, lang, "settings.credentialSaveFailed", err.Error()))
								} else {
									apiKeyInput.Set("")
									s.toast(t(s.tr, lang, "settings.credentialSaved"))
								}
							})
						})
					})
				})
			})
		}
	})

	// Test STT Connection
	mygoui.Row().Style(style.Align(style.Center), style.Gap(10)).Children(func() {
		mygoui.Button(t(s.tr, lang, "onboarding.stt.testButton")).OnClick(func() {
			if s.ctrl == nil {
				return
			}
			cfg := s.settingsDraft.Peek().STT
			sttTestStatus.Set(t(s.tr, lang, "settings.healthChecking"))
			s.runAsync(func() {
				err := s.ctrl.TestSTTConnection(context.Background(), cfg)
				s.post(func() {
					if err != nil {
						sttTestOk.Set(false)
						sttTestStatus.Set(t(s.tr, lang, "onboarding.stt.connectionFail"))
					} else {
						sttTestOk.Set(true)
						sttTestStatus.Set(t(s.tr, lang, "onboarding.stt.connectionOk"))
					}
				})
			})
		})
		mygoui.Show(func() bool { return sttTestStatus.Get() != "" }, func() {
			reactiveStatusBadge(sttTestStatus.Get, func() badgeTone {
				if sttTestOk.Get() {
					return toneSuccess
				}
				return toneWarning
			})
		})
	})

	mygoui.Divider()

	// Quick Hotkey recorder & toggle
	pttBinding, _ := findHotkeyBinding(s.settingsDraft.Peek().Hotkeys, domain.HotkeyPTT)
	pttRecSig := mygoui.NewSignal(bindingToKeyShortcut(pttBinding))
	toggleMode := mygoui.NewSignal(pttBinding.Toggle)

	watchChange(pttRecSig.Get, func(ks mygoui.KeyShortcut) {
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
	watchChange(toggleMode.Get, func(tog bool) {
		s.settingsDraft.Update(func(cfg domain.Settings) domain.Settings {
			b, _ := findHotkeyBinding(cfg.Hotkeys, domain.HotkeyPTT)
			if b.Key == "" && len(b.Modifiers) == 0 {
				b.Modifiers = []domain.HotkeyModifier{domain.ModifierFn}
			}
			b.Toggle = tog
			if tog {
				b.DoubleTap = false
				b.DoubleTapHold = false
			}
			cfg.Hotkeys = upsertHotkeyBinding(cfg.Hotkeys, b)
			return cfg
		})
		s.settingsDirty.Set(true)
	})

	mygoui.Column().Style(style.Gap(8)).Children(func() {
		mygoui.Row().Style(style.Align(style.Center), style.Justify(style.SpaceBetween)).Children(func() {
			mygoui.Text(t(s.tr, lang, "settings.dictationHotkey")).Style(style.FontSize(13), style.FontWeight(style.Medium))
			reactiveStatusBadge(func() string {
				b, _ := findHotkeyBinding(s.settingsDraft.Get().Hotkeys, domain.HotkeyPTT)
				return formatHotkeyBinding(b)
			}, func() badgeTone { return toneAccent })
		})
		mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(8)).Children(func() {
			mygoui.ShortcutRecorder(pttRecSig).
				Label("Onboarding Dictation Shortcut").
				Style(style.Width(210))
			mygoui.Button("Fn").Style(style.Padding(5, 10)).OnClick(func() {
				cur, _ := findHotkeyBinding(s.settingsDraft.Peek().Hotkeys, domain.HotkeyPTT)
				s.settingsDraft.Update(func(cfg domain.Settings) domain.Settings {
					cfg.Hotkeys = upsertHotkeyBinding(cfg.Hotkeys, domain.HotkeyBinding{
						Mode:          domain.HotkeyPTT,
						Modifiers:     []domain.HotkeyModifier{domain.ModifierFn},
						Toggle:        cur.Toggle,
						DoubleTap:     cur.DoubleTap,
						DoubleTapHold: cur.DoubleTapHold,
					})
					return cfg
				})
				pttRecSig.Set(mygoui.KeyShortcut{})
				s.settingsDirty.Set(true)
			})
			mygoui.Button("Control").Style(style.Padding(5, 10)).OnClick(func() {
				cur, _ := findHotkeyBinding(s.settingsDraft.Peek().Hotkeys, domain.HotkeyPTT)
				s.settingsDraft.Update(func(cfg domain.Settings) domain.Settings {
					cfg.Hotkeys = upsertHotkeyBinding(cfg.Hotkeys, domain.HotkeyBinding{
						Mode:          domain.HotkeyPTT,
						Modifiers:     []domain.HotkeyModifier{domain.ModifierControl},
						Toggle:        cur.Toggle,
						DoubleTap:     cur.DoubleTap,
						DoubleTapHold: cur.DoubleTapHold,
					})
					return cfg
				})
				pttRecSig.Set(mygoui.KeyShortcut{})
				s.settingsDirty.Set(true)
			})
			mygoui.Button(trBi(lang, "Right ⌥", "右 ⌥")).Style(style.Padding(5, 10)).OnClick(func() {
				cur, _ := findHotkeyBinding(s.settingsDraft.Peek().Hotkeys, domain.HotkeyPTT)
				s.settingsDraft.Update(func(cfg domain.Settings) domain.Settings {
					cfg.Hotkeys = upsertHotkeyBinding(cfg.Hotkeys, domain.HotkeyBinding{
						Mode:          domain.HotkeyPTT,
						Key:           "AltRight",
						Toggle:        cur.Toggle,
						DoubleTap:     cur.DoubleTap,
						DoubleTapHold: cur.DoubleTapHold,
					})
					return cfg
				})
				pttRecSig.Set(mygoui.KeyShortcut{})
				s.settingsDirty.Set(true)
			})
		})
		mygoui.Row().Style(style.Align(style.Center), style.Justify(style.SpaceBetween)).Children(func() {
			mygoui.Text(t(s.tr, lang, "settings.toggleOnOff")).Style(mutedTextStyle)
			mygoui.Switch(toggleMode, "").Label(t(s.tr, lang, "settings.toggleOnOff"))
		})
	})
}

func renderOnboardingComplete(s *appState, lang domain.Language) {
	mygoui.Text(t(s.tr, lang, "onboarding.done.title")).Style(pageTitleStyle)
	mygoui.Text(t(s.tr, lang, "onboarding.done.capsuleAppearsWhenRecording")).Style(mutedTextStyle)

	tips := []struct{ title, sub string }{
		{t(s.tr, lang, "onboarding.done.holdPress"), t(s.tr, lang, "onboarding.done.holdPressSub")},
		{t(s.tr, lang, "onboarding.done.appWritingModes"), t(s.tr, lang, "onboarding.done.appWritingModesSub")},
	}
	mygoui.Column().Style(style.Gap(10)).Children(func() {
		for _, tip := range tips {
			tp := tip
			mygoui.Column().Style(subtleCardStyle).Children(func() {
				mygoui.Text(tp.title).Style(style.FontSize(13), style.FontWeight(style.Semibold))
				mygoui.Text(tp.sub).Style(mutedTextStyle)
			})
		}
	})
}
