package ui

import (
	"context"
	"strings"
	"time"

	"github.com/egoist/mygo/style"
	mygoui "github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/domain"
)

const (
	onboardingSplashIn       = 250 * time.Millisecond
	onboardingSplashHold     = 500 * time.Millisecond
	onboardingSplashOut      = 250 * time.Millisecond
	onboardingSplashDuration = onboardingSplashIn + onboardingSplashHold + onboardingSplashOut
	onboardingLastStep       = 3
)

func renderOnboarding(s *appState) {
	splash := mygoui.NewSignal(true)
	mygoui.DynamicOn(s.lang.Get, func(lang domain.Language) {
		mygoui.Show(splash.Get, func() {
			renderOnboardingSplash(s, lang, func() { splash.Set(false) })
		}, func() {
			renderOnboardingFlow(s, lang)
		})
	})
}

func renderOnboardingSplash(s *appState, lang domain.Language, dismiss func()) {
	// One timeline owns the frame loop. It stops when the splash settles
	// or when a click unmounts this branch.
	tl := mygoui.NewTimeline(mygoui.TimelineOptions{NonMotion: true})
	_ = tl.Tween(mygoui.Tween{From: 0, To: 1, Duration: onboardingSplashDuration})
	mygoui.Watch(func() bool { return tl.Settled() }, func(done, prev bool) {
		if done && !prev {
			dismiss()
		}
	})

	mygoui.ButtonBase().
		Label(t(s.tr, lang, "onboarding.splash.skip")).
		OnClick(dismiss).
		Style(
			style.Width(style.Fill),
			style.Height(style.Fill),
			style.Background(style.Palette.Background),
			style.Align(style.Center),
			style.Justify(style.Center),
		).
		Children(func() {
			mygoui.Column().Style(
				style.Align(style.Center),
				style.Gap(16),
				style.Dynamic(func() style.Attr {
					opacity, scale, _ := splashPose(tl.Time())
					return style.Of(style.Opacity(opacity), style.Scale(scale))
				}),
			).Children(func() {
				mygoui.Box().Style(
					style.Width(168),
					style.Height(168),
					style.Radius(84),
					style.Align(style.Center),
					style.Justify(style.Center),
					style.Dynamic(func() style.Attr {
						_, _, glow := splashPose(tl.Time())
						return style.Of(
							style.Background(style.Palette.Accent.Alpha(0.045+0.05*glow)),
							style.Scale(0.94+0.08*glow),
						)
					}),
				).Children(func() {
					mygoui.Box().Style(
						style.Dynamic(func() style.Attr {
							_, _, glow := splashPose(tl.Time())
							accent := style.Palette.Accent
							return style.Shadow([]style.BoxShadow{
								{Blur: 22 + 10*glow, Spread: 1, Color: accent.Alpha(0.16)},
								{Blur: 56 + 16*glow, Spread: 6, Color: accent.Alpha(0.08)},
							})
						}),
					).Children(func() {
						brandBadge(72, 50, 18)
					})
				})
				mygoui.Text("Mypeless").Style(
					style.FontSize(28),
					style.FontWeight(style.Semibold),
					style.TextColor(style.Palette.Text),
				)
				mygoui.Text(t(s.tr, lang, "onboarding.speakToWrite")).Style(
					style.FontSize(13),
					style.TextAlign(style.Center),
					style.MaxWidth(520),
					style.TextColor(style.Palette.TextMuted),
				)
			})
			mygoui.Row().Style(
				style.Position(style.Absolute),
				style.Bottom(28),
				style.Left(0),
				style.Right(0),
				style.Justify(style.Center),
				style.Dynamic(func() style.Attr {
					opacity, _, _ := splashPose(tl.Time())
					return style.Opacity(opacity * 0.85)
				}),
			).Children(func() {
				mygoui.Text(t(s.tr, lang, "onboarding.splash.hint")).Style(
					style.FontSize(12),
					style.TextColor(style.Palette.TextMuted),
				)
			})
		})
}

// splashPose is the splash timeline: 0–250ms fade and scale in, 250–750ms
// hold with a soft glow, 750–1000ms fade out. Callers stop the frame loop
// once the timeline settles.
func splashPose(elapsed time.Duration) (opacity, scale, glow float32) {
	if elapsed < 0 {
		elapsed = 0
	}
	switch {
	case elapsed <= onboardingSplashIn:
		p := mygoui.EaseOut(float32(elapsed) / float32(onboardingSplashIn))
		return p, 0.94 + 0.06*p, 0.72 + 0.28*p
	case elapsed < onboardingSplashIn+onboardingSplashHold:
		p := float32(elapsed-onboardingSplashIn) / float32(onboardingSplashHold)
		return 1, 1, 1 + 0.06*mygoui.EaseInOut(p)
	default:
		out := elapsed - onboardingSplashIn - onboardingSplashHold
		if out > onboardingSplashOut {
			out = onboardingSplashOut
		}
		p := mygoui.EaseIn(float32(out) / float32(onboardingSplashOut))
		return 1 - p, 1 + 0.02*p, 1.06 + 0.08*p
	}
}

func renderOnboardingFlow(s *appState, lang domain.Language) {
	c := mygoui.Current()
	titleBar := c.TitleBar()
	sttTestStatus := mygoui.NewSignal("")
	sttTestOk := mygoui.NewSignal(false)
	apiKeyInput := mygoui.NewSignal("")

	stepTitles := []string{
		t(s.tr, lang, "onboarding.steps.permissions"),
		t(s.tr, lang, "onboarding.steps.speechRecognition"),
		t(s.tr, lang, "onboarding.steps.vocabulary"),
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
				brandBadge(28, 19, 8)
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
							renderOnboardingPermissions(s, lang)
						case 1:
							renderOnboardingSTTAndHotkey(s, lang, apiKeyInput, sttTestStatus, sttTestOk)
						case 2:
							renderOnboardingVocabulary(s, lang)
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
				mygoui.Show(func() bool { return s.onboardingStep.Get() < onboardingLastStep }, func() {
					mygoui.PrimaryButton(t(s.tr, lang, "onboarding.layout.next")).OnClick(func() {
						s.onboardingStep.Update(func(v int) int { return min(onboardingLastStep, v+1) })
					})
				}, func() {
					mygoui.PrimaryButton(t(s.tr, lang, "onboarding.steps.getStarted")).OnClick(completeOnboarding)
				})
			})
		})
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
		domain.STTOMLX,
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
				mygoui.Divider()
				renderOMLXRecommendationCallout(s, lang, func() {
					selectedName.Set(sttProviderName(s.tr, lang, domain.STTOMLX))
				})
			})
		} else if prov == domain.STTOMLX {
			baseURLSig := mygoui.NewSignal(s.settingsDraft.Peek().STT.BaseURL)
			watchChange(baseURLSig.Get, func(v string) {
				s.settingsDraft.Update(func(c domain.Settings) domain.Settings { c.STT.BaseURL = strings.TrimSpace(v); return c })
				s.settingsDirty.Set(true)
				sttTestStatus.Set("")
			})
			renderOMLXPanel(s, lang, baseURLSig, nil, nil, sttTestStatus, sttTestOk, nil, true)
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

	// Same shortcut editor as Settings, without the settings card shell.
	mygoui.Column().Style(style.Gap(10)).Children(func() {
		mygoui.Row().Style(style.Align(style.Center), style.Justify(style.SpaceBetween)).Children(func() {
			mygoui.Text(t(s.tr, lang, "settings.dictationHotkey")).Style(style.FontSize(13), style.FontWeight(style.Medium))
			reactiveStatusBadge(func() string {
				b, _ := findHotkeyBinding(s.settingsDraft.Get().Hotkeys, domain.HotkeyPTT)
				return formatHotkeyBinding(b)
			}, func() badgeTone { return toneAccent })
		})
		renderDictationHotkeyControls(s, lang)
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
