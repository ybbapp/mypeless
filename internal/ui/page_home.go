package ui

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/egoist/mygo/style"
	mygoui "github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/stt"
)

func renderHomePage(s *appState, lang domain.Language) {
	mygoui.ScrollView().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
		mygoui.Column().Style(style.Width(style.Fill), style.Padding(22, 24), style.Gap(16)).Children(func() {
			// Missing local components one-click install banner (shared with Config Center)
			renderSyncMissingBanner(s, lang)

			// Hero Capsule Card (with transparency badges & live transcript preview)
			renderHomeCapsuleCard(s, lang)

			// 2x2 Responsive Local & Cloud Readiness Card
			renderHomeReadinessCard(s, lang)

			// Direct LAN Phone Microphone Card (gracefully hidden when PhoneMic == nil)
			if s.opts.PhoneMic != nil {
				renderPhoneMicPanel(s, lang, false, mygoui.NewSignal(false))
			}

			// 3 Metric Cards
			mygoui.Row().Style(style.Width(style.Fill), style.Direction(style.Horizontal), style.Gap(12)).Children(func() {
				renderMetricCard(
					t(s.tr, lang, "home.totalRecordings"),
					func() string { return strconv.Itoa(s.stats.Get().TotalRecordings) },
				)
				renderMetricCard(
					t(s.tr, lang, "home.totalWords"),
					func() string { return strconv.Itoa(s.stats.Get().TotalWords) },
				)
				renderMetricCard(
					t(s.tr, lang, "home.totalDuration"),
					func() string { return formatDurationShort(s.stats.Get().TotalDuration) },
				)
			})

			// Recent 5 History Entries
			renderHomeRecentHistory(s, lang)
		})
	})
}

func audioSourceSummary(s *appState, lang domain.Language) (string, badgeTone) {
	snap := s.snap.Get()
	if strings.EqualFold(snap.Capsule.AudioSource, "lan") {
		return t(s.tr, lang, "home.lanMic"), toneSuccess
	}
	if s.opts.PhoneMic != nil && s.phoneState.Get().Connected {
		selID := snap.Settings.AudioDeviceID
		for _, dev := range s.audioDevs.Get() {
			if dev.Remote && (dev.ID == selID || (selID == "" && dev.Default)) {
				return t(s.tr, lang, "home.lanMic"), toneSuccess
			}
		}
		if selID == "" && !hasPhysicalMic(s.audioDevs.Get()) {
			return t(s.tr, lang, "home.lanMic"), toneSuccess
		}
	}
	return t(s.tr, lang, "home.localMic"), toneSuccess
}

func sttRouteSummary(s *appState, lang domain.Language) (string, badgeTone) {
	snap := s.snap.Get()
	if strings.EqualFold(snap.Capsule.STTRoute, "cloud") {
		return t(s.tr, lang, "home.cloudSTT"), toneInfo
	}
	if strings.EqualFold(snap.Capsule.STTRoute, "local") {
		return t(s.tr, lang, "home.localSTT"), toneSuccess
	}
	if snap.Settings.STT.Provider == "" || snap.Settings.STT.Provider == domain.STTAppleSpeech || snap.Settings.STT.Provider == domain.STTSGLangOmni {
		return t(s.tr, lang, "home.localSTT"), toneSuccess
	}
	return t(s.tr, lang, "home.cloudSTT"), toneInfo
}

func effectiveRecognitionLangLabel(s *appState, lang domain.Language) string {
	snap := s.snap.Get()
	code := strings.TrimSpace(snap.Capsule.Language)
	if code == "" {
		code = strings.TrimSpace(snap.Settings.STT.Language)
	}
	return formatSTTLanguageShort(lang, code)
}

func resolveHomeModelBadge(snap domain.AppSnapshot) (label string, isAI bool) {
	cs := snap.Capsule
	aiActive := snap.Settings.AutoPolish || cs.Mode == domain.HotkeyTranslate || cs.Phase == domain.CapsulePolishing
	if aiActive {
		if m := strings.TrimSpace(cs.AIModel); m != "" {
			return domain.FormatModelWithProvider(cs.AIProvider, m, "", true), true
		}
	}
	if sttModel := strings.TrimSpace(cs.STTModel); sttModel != "" {
		return sttModel, false
	}
	return "", false
}

func renderHomeCapsuleCard(s *appState, lang domain.Language) {
	icons := getIcons()
	mygoui.Column().Style(cardStyle, style.Width(style.Fill), style.Gap(14)).Children(func() {
		mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Justify(style.SpaceBetween), style.Gap(12), style.Wrap(true)).Children(func() {
			mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(12), style.Grow(1), style.MinWidth(240)).Children(func() {
				mygoui.Box().Style(
					style.Width(44),
					style.Height(44),
					style.Radius(12),
					style.Align(style.Center),
					style.Justify(style.Center),
					style.NoShrink(true),
					style.Dynamic(func() style.Attr {
						fg, bg := toneColors(mygoui.Current().Theme().Dark, capsulePhaseTone(s.snap.Get().Capsule.Phase))
						return style.Of(style.Background(bg), style.TextColor(fg))
					}),
				).Children(func() {
					mygoui.Icon(icons.mic).Style(style.Width(20), style.Height(20))
				})

				mygoui.Column().Style(style.Gap(5), style.Grow(1), style.Width(0)).Children(func() {
					mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(8), style.Wrap(true)).Children(func() {
						mygoui.Text(func() string {
							return capsulePhaseLabel(s.tr, lang, s.snap.Get().Capsule)
						}).Style(style.FontSize(16), style.FontWeight(style.Semibold))

						mygoui.Show(func() bool {
							cs := s.snap.Get().Capsule
							return cs.Duration > 0
						}, func() {
							reactiveStatusBadge(
								func() string {
									return formatDurationShort(s.snap.Get().Capsule.Duration)
								},
								func() badgeTone { return capsulePhaseTone(s.snap.Get().Capsule.Phase) },
							)
						})

						reactiveStatusBadge(
							func() string {
								lbl, _ := audioSourceSummary(s, lang)
								return lbl
							},
							func() badgeTone {
								_, tn := audioSourceSummary(s, lang)
								return tn
							},
						)
						reactiveStatusBadge(
							func() string {
								lbl, _ := sttRouteSummary(s, lang)
								return lbl
							},
							func() badgeTone {
								_, tn := sttRouteSummary(s, lang)
								return tn
							},
						)
					})

					mygoui.Text(func() string {
						snap := s.snap.Get()
						ptt, _ := findHotkeyBinding(snap.Settings.Hotkeys, domain.HotkeyPTT)
						if ptt.DoubleTap {
							if snap.Settings.AutoStopOnSilence {
								return t(s.tr, lang, "home.descriptionDoubleTapAuto", formatHotkeyKeyOnly(ptt))
							}
							return t(s.tr, lang, "home.descriptionDoubleTap", formatHotkeyKeyOnly(ptt))
						}
						return t(s.tr, lang, "home.description", formatHotkeyBinding(ptt))
					}).Style(mutedTextStyle, style.Width(style.Fill))
				})
			})

			mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(8), style.NoShrink(true)).Children(func() {
				mygoui.ButtonBase().
					Label(t(s.tr, lang, "settings.cycleLanguage")).
					OnClick(s.cycleSTTLanguage).
					Style(
						style.Direction(style.Horizontal),
						style.Align(style.Center),
						style.Gap(5),
						style.Padding(6, 10),
						style.Radius(8),
						style.BorderWidth(1),
						style.BorderColor(style.Palette.Border),
						style.Background(style.LightDark(lightTokens.CardSubtleBg, darkTokens.CardSubtleBg)),
						style.Cursor(style.CursorPointer),
						style.Hover(style.Background(style.Palette.SurfaceHover)),
						style.NoShrink(true),
					).
					Children(func() {
						mygoui.Icon(icons.globe).Style(style.Width(13), style.Height(13), style.TextColor(style.Palette.TextMuted))
						mygoui.Text(func() string {
							return effectiveRecognitionLangLabel(s, lang)
						}).Style(style.FontSize(12), style.FontWeight(style.Medium), style.NoWrap(true))
					})

				mygoui.Show(func() bool {
					ph := s.snap.Get().Capsule.Phase
					return ph == domain.CapsuleListening || ph == domain.CapsuleTranscribing || ph == domain.CapsulePolishing
				}, func() {
					mygoui.Button(t(s.tr, lang, "common.cancel")).OnClick(s.cancelRecording)
				})

				mygoui.PrimaryButton(func() string {
					if s.snap.Get().Capsule.Phase == domain.CapsuleListening {
						return t(s.tr, lang, "home.stopRecording")
					}
					return t(s.tr, lang, "home.startRecording")
				}).OnClick(s.toggleRecording)
			})
		})

		// Live streaming transcript / AI polish preview when active
		mygoui.Show(func() bool {
			cs := s.snap.Get().Capsule
			hasText := strings.TrimSpace(cs.PartialText) != "" ||
				(cs.Phase == domain.CapsulePolishing && strings.TrimSpace(cs.PolishedText) != "")
			return hasText &&
				(cs.Phase == domain.CapsuleListening || cs.Phase == domain.CapsuleTranscribing || cs.Phase == domain.CapsulePolishing)
		}, func() {
			mygoui.Column().Style(
				subtleCardStyle,
				style.Width(style.Fill),
				style.Gap(6),
			).Children(func() {
				mygoui.Row().Style(
					style.Direction(style.Horizontal),
					style.Align(style.Center),
					style.Justify(style.SpaceBetween),
					style.Gap(8),
				).Children(func() {
					reactiveStatusBadge(func() string {
						cs := s.snap.Get().Capsule
						if cs.Phase == domain.CapsulePolishing {
							if strings.TrimSpace(cs.PolishedText) != "" {
								if cs.Mode == domain.HotkeyTranslate {
									return t(s.tr, lang, "capsule.aiTranslateTag")
								}
								return t(s.tr, lang, "capsule.aiPolishTag")
							}
							return t(s.tr, lang, "capsule.polishDraft")
						}
						return t(s.tr, lang, "capsule.liveTranscript")
					}, func() badgeTone {
						cs := s.snap.Get().Capsule
						if cs.Phase == domain.CapsulePolishing && strings.TrimSpace(cs.PolishedText) == "" {
							return toneInfo
						}
						return toneAccent
					})

					mygoui.Show(func() bool {
						lbl, _ := resolveHomeModelBadge(s.snap.Get())
						return lbl != ""
					}, func() {
						mygoui.Row().Style(
							pillBadgeBaseStyle,
							style.BorderWidth(1),
							style.Dynamic(func() style.Attr {
								_, isAI := resolveHomeModelBadge(s.snap.Get())
								tone := toneNeutral
								if isAI {
									tone = toneAccent
								}
								fg, bg := toneColors(mygoui.Current().Theme().Dark, tone)
								return style.Of(
									style.Background(bg),
									style.BorderColor(fg.Alpha(0.24)),
									style.TextColor(fg),
								)
							}),
						).Children(func() {
							mygoui.DynamicOn(func() bool {
								_, isAI := resolveHomeModelBadge(s.snap.Get())
								return isAI
							}, func(isAI bool) {
								if isAI {
									mygoui.Icon(icons.sparkle).Style(style.Width(11), style.Height(11), style.NoShrink(true))
								} else {
									mygoui.Icon(icons.mic).Style(style.Width(11), style.Height(11), style.NoShrink(true))
								}
							})
							mygoui.Text(func() string {
								lbl, _ := resolveHomeModelBadge(s.snap.Get())
								return lbl
							}).Style(
								style.FontSize(11),
								style.FontWeight(style.Medium),
								style.SingleLine(true),
								style.MaxLines(1),
								style.MaxWidth(260),
								style.Ellipsis("…"),
							)
						})
					})
				})

				mygoui.Text(func() string {
					cs := s.snap.Get().Capsule
					if cs.Phase == domain.CapsulePolishing && strings.TrimSpace(cs.PolishedText) != "" {
						return strings.TrimSpace(cs.PolishedText)
					}
					return strings.TrimSpace(cs.PartialText)
				}).Style(style.FontSize(13), style.LineHeight(1.4), style.MaxLines(3), style.Ellipsis("…"), style.Width(style.Fill))
			})
		})

		// Live audio waveform strip
		waveBox := mygoui.Box().Style(
			style.Width(style.Fill),
			style.Height(34),
			style.Radius(9),
			style.Background(style.LightDark(lightTokens.CardSubtleBg, darkTokens.CardSubtleBg)),
			style.BorderWidth(1),
			style.BorderColor(style.LightDark(lightTokens.BorderSubtle, darkTokens.BorderSubtle)),
		)
		mygoui.Effect(func() {
			_ = s.levels.Get()
			_ = s.snap.Get().Capsule.Phase
			waveBox.Repaint()
		})
		waveBox.Draw(func(p *mygoui.Painter, r mygoui.Rect) {
			snap := mygoui.Untrack(func() domain.AppSnapshot { return s.snap.Peek() })
			levels := s.levels.Peek()
			isLive := snap.Capsule.Phase == domain.CapsuleListening
			drawWave(p, r, levels, isLive)
		})
	})
}

func renderMetricCard(label string, valueFn func() string) {
	mygoui.Column().Style(
		cardStyle,
		style.Grow(1),
		style.Width(0),
		style.Gap(4),
		style.Padding(14, 16),
	).Children(func() {
		mygoui.Text(label).Style(smallLabelStyle)
		mygoui.Text(valueFn).Style(style.FontSize(24), style.FontWeight(style.Bold), style.FontFeatures("tnum"))
	})
}

type readinessCellSpec struct {
	title       string
	accessLabel string
	tagFn       func() (string, badgeTone)
	valueFn     func() string
	statusFn    func() string
	actionLabel func() string
	onAction    func()
	onClick     func()
}

func renderHomeReadinessCard(s *appState, lang domain.Language) {
	var initInstPtr *stt.OmniInstallerSnapshot
	var initStPtr *stt.OmniStatus
	if s.opts.Omni != nil {
		initInst := s.opts.Omni.InstallerSnapshot()
		initSt := s.opts.Omni.Status()
		initInstPtr = &initInst
		initStPtr = &initSt
	}
	omniInstSig := mygoui.NewSignal(initInstPtr)
	omniStatusSig := mygoui.NewSignal(initStPtr)

	if s.opts.Omni != nil {
		cCtx, cCancel := context.WithCancel(s.ctx)
		mygoui.OnCleanup(cCancel)
		if ch := s.opts.Omni.SubscribeInstaller(cCtx); ch != nil {
			s.runAsync(func() {
				for snap := range ch {
					cp := snap
					s.post(func() {
						if cCtx.Err() == nil {
							omniInstSig.Set(&cp)
						}
					})
				}
			})
		}
		if ch := s.opts.Omni.SubscribeStatus(cCtx); ch != nil {
			s.runAsync(func() {
				for st := range ch {
					cp := st
					s.post(func() {
						if cCtx.Err() == nil {
							omniStatusSig.Set(&cp)
						}
					})
				}
			})
		}
	}

	codexReady := s.opts.CodexAvailable != nil && s.opts.CodexAvailable()

	speechCell := readinessCellSpec{
		title:       t(s.tr, lang, "home.readiness.speech"),
		accessLabel: t(s.tr, lang, "settings.speechRecognition"),
		tagFn: func() (string, badgeTone) {
			cfg := s.snap.Get().Settings.STT
			switch {
			case cfg.Provider == domain.STTSGLangOmni:
				if inst := omniInstSig.Get(); inst != nil && !inst.RuntimeInstalled {
					return t(s.tr, lang, "home.readiness.notReadyTag"), toneWarning
				}
				return t(s.tr, lang, "home.readiness.localTag"), toneSuccess
			case cfg.Provider == "" || cfg.Provider == domain.STTAppleSpeech:
				return t(s.tr, lang, "home.readiness.systemTag"), toneNeutral
			default:
				return t(s.tr, lang, "home.readiness.cloudTag"), toneInfo
			}
		},
		valueFn: func() string {
			cfg := s.snap.Get().Settings.STT
			if cfg.Provider == domain.STTSGLangOmni {
				model := strings.TrimSpace(cfg.Model)
				if model == "" {
					model = "Qwen3-ASR-1.7B-4bit"
				}
				return "sglang-omni · " + strings.TrimPrefix(omniFriendlyModelName(model), "Qwen3-ASR ")
			}
			if cfg.ProviderID != "" {
				for _, p := range s.listProviders() {
					if p.ID == cfg.ProviderID {
						if cfg.Model != "" {
							return p.Name + " · " + cfg.Model
						}
						return p.Name
					}
				}
			}
			name := sttProviderName(s.tr, lang, cfg.Provider)
			if cfg.Model != "" {
				return fmt.Sprintf("%s · %s", name, cfg.Model)
			}
			return name
		},
		statusFn: func() string {
			cfg := s.snap.Get().Settings.STT
			if cfg.Provider == domain.STTSGLangOmni {
				if inst := omniInstSig.Get(); inst != nil && !inst.RuntimeInstalled {
					return t(s.tr, lang, "home.readiness.statusNotInstalled")
				}
				if st := omniStatusSig.Get(); st != nil {
					if st.Running || st.State == stt.OmniStateRunning {
						return t(s.tr, lang, "home.readiness.statusRunning")
					}
					if st.State == stt.OmniStateIdleUnloaded {
						return t(s.tr, lang, "home.readiness.statusIdle")
					}
				}
				return t(s.tr, lang, "home.readiness.statusStopped")
			}
			if cfg.Provider == "" || cfg.Provider == domain.STTAppleSpeech {
				return t(s.tr, lang, "home.readiness.statusOffline")
			}
			return t(s.tr, lang, "home.readiness.statusConfigured")
		},
		actionLabel: func() string {
			cfg := s.snap.Get().Settings.STT
			if cfg.Provider == domain.STTSGLangOmni {
				if inst := omniInstSig.Get(); inst != nil && !inst.RuntimeInstalled {
					return t(s.tr, lang, "home.readiness.installNow")
				}
			}
			return ""
		},
		onAction: func() { s.openConfigCenter(1, "") },
		onClick:  func() { s.openSound("engine") },
	}

	agentCell := readinessCellSpec{
		title: t(s.tr, lang, "home.readiness.localAgent"),
		tagFn: func() (string, badgeTone) {
			if codexReady {
				return t(s.tr, lang, "home.readiness.localTag"), toneSuccess
			}
			return t(s.tr, lang, "home.readiness.notReadyTag"), toneWarning
		},
		valueFn: func() string {
			if codexReady {
				return trBi(lang, "Codex · Auto", "Codex · 自动")
			}
			return t(s.tr, lang, "home.readiness.statusNotInstalled")
		},
		statusFn: func() string {
			if codexReady {
				return t(s.tr, lang, "settings.localAgent.codexCliReady")
			}
			return t(s.tr, lang, "settings.localAgent.codexMissingTitle")
		},
		actionLabel: func() string {
			if !codexReady {
				return t(s.tr, lang, "home.readiness.viewInstall")
			}
			return ""
		},
		onAction: func() { s.openConfigCenter(1, "") },
		onClick:  func() { s.openConfigCenter(1, "") },
	}

	polishCell := readinessCellSpec{
		title: t(s.tr, lang, "home.readiness.polish"),
		tagFn: func() (string, badgeTone) {
			cfg := s.snap.Get().Settings
			if !cfg.AutoPolish {
				return t(s.tr, lang, "home.readiness.systemTag"), toneNeutral
			}
			if cfg.LLM.IsCodex() {
				if !codexReady && s.opts.CodexAvailable != nil {
					return t(s.tr, lang, "home.readiness.notReadyTag"), toneWarning
				}
				return t(s.tr, lang, "home.readiness.localTag"), toneSuccess
			}
			return t(s.tr, lang, "home.readiness.cloudTag"), toneInfo
		},
		valueFn: func() string {
			cfg := s.snap.Get().Settings
			if !cfg.AutoPolish {
				return t(s.tr, lang, "home.readiness.polishOff")
			}
			if cfg.LLM.IsCodex() {
				return trBi(lang, "Codex (Local)", "Codex（本机）")
			}
			if cfg.LLM.ProviderID != "" {
				for _, p := range s.listProviders() {
					if p.ID == cfg.LLM.ProviderID {
						if m := strings.TrimSpace(cfg.LLM.Model); m != "" {
							return p.Name + " · " + m
						}
						return p.Name
					}
				}
			}
			if model := strings.TrimSpace(cfg.LLM.Model); model != "" {
				return domain.FormatModelWithProvider(cfg.LLM.Provider, model, "", true)
			}
			if cached := strings.TrimSpace(cfg.LLM.CachedModel); cached != "" {
				return domain.FormatModelWithProvider(cfg.LLM.Provider, cached, "", true)
			}
			if prov := domain.FormatProviderDisplayName(cfg.LLM.Provider); prov != "" {
				return prov
			}
			return t(s.tr, lang, "home.enabled")
		},
		statusFn: func() string {
			cfg := s.snap.Get().Settings
			if !cfg.AutoPolish {
				return t(s.tr, lang, "home.dictationOnly")
			}
			if n := len(cfg.LLM.Fallbacks); n > 0 {
				return t(s.tr, lang, "home.readiness.fallbackBadge", n)
			}
			if cfg.LLM.IsCodex() {
				return t(s.tr, lang, "settings.providers.keyOptional")
			}
			return t(s.tr, lang, "home.readiness.statusConfigured")
		},
		onClick: func() { s.openConfigCenter(0, "polish") },
	}

	micHotkeyCell := readinessCellSpec{
		title:       t(s.tr, lang, "home.readiness.micHotkey"),
		accessLabel: t(s.tr, lang, "settings.audioInput"),
		tagFn: func() (string, badgeTone) {
			if s.opts.PhoneMic != nil && s.phoneState.Get().Connected {
				return t(s.tr, lang, "home.readiness.lanTag"), toneSuccess
			}
			return t(s.tr, lang, "home.readiness.localTag"), toneSuccess
		},
		valueFn: func() string {
			snap := s.snap.Get()
			hk, _ := findHotkeyBinding(snap.Settings.Hotkeys, domain.HotkeyPTT)
			micName := t(s.tr, lang, "settings.systemDefault")
			devs := s.audioDevs.Get()
			selID := snap.Settings.AudioDeviceID
			if s.opts.PhoneMic != nil && s.phoneState.Get().Connected {
				for _, d := range devs {
					if d.Remote && (d.ID == selID || (selID == "" && (d.Default || !hasPhysicalMic(devs)))) {
						micName = t(s.tr, lang, "phoneMic.title")
						break
					}
				}
			} else if dev, ok := activeAudioDevice(devs, selID); ok {
				micName = audioDeviceName(s, lang, dev)
			}
			return fmt.Sprintf("%s · %s", micName, formatHotkeyBinding(hk))
		},
		statusFn: func() string {
			if s.opts.PhoneMic != nil && s.phoneState.Get().Connected {
				return t(s.tr, lang, "home.readiness.statusPhoneConnected")
			}
			return t(s.tr, lang, "home.readiness.statusMicReady")
		},
		onClick: s.openMicSettings,
	}

	mygoui.Column().Style(cardStyle, style.Width(style.Fill), style.Gap(12)).Children(func() {
		// Header row
		hRow(func() {
			hRow(func() {
				mygoui.Text(t(s.tr, lang, "home.readiness.title")).Style(sectionTitleStyle)
				reactiveStatusBadge(func() string {
					if n := len(s.depGaps.Get()); n > 0 {
						return t(s.tr, lang, "home.readiness.pendingCount", n)
					}
					return t(s.tr, lang, "home.readiness.allReady")
				}, func() badgeTone {
					if len(s.depGaps.Get()) > 0 {
						return toneWarning
					}
					return toneSuccess
				})
			}, style.Gap(8), style.Wrap(true))

			mygoui.Button(t(s.tr, lang, "home.readiness.allConfig")).
				Style(style.NoShrink(true)).
				OnClick(func() { s.openConfigCenter(0, "") })
		}, style.Justify(style.SpaceBetween), style.Wrap(true))

		// Responsive 2x2 grid (>= 620px content width) vs single-column 4-card stack (< 620px)
		mygoui.DynamicOn(func() bool {
			return contentWidth(s) >= 620
		}, func(wide bool) {
			if wide {
				mygoui.Column().Style(style.Width(style.Fill), style.Gap(10)).Children(func() {
					mygoui.Row().Style(style.Width(style.Fill), style.Direction(style.Horizontal), style.Align(style.Stretch), style.Gap(10)).Children(func() {
						renderReadinessCell(speechCell)
						renderReadinessCell(agentCell)
					})
					mygoui.Row().Style(style.Width(style.Fill), style.Direction(style.Horizontal), style.Align(style.Stretch), style.Gap(10)).Children(func() {
						renderReadinessCell(polishCell)
						renderReadinessCell(micHotkeyCell)
					})
				})
				return
			}
			mygoui.Column().Style(style.Width(style.Fill), style.Gap(8)).Children(func() {
				renderReadinessCell(speechCell)
				renderReadinessCell(agentCell)
				renderReadinessCell(polishCell)
				renderReadinessCell(micHotkeyCell)
			})
		})
	})
}

func renderReadinessCell(cell readinessCellSpec) {
	hover := mygoui.NewSignal(false)
	lbl := cell.accessLabel
	if lbl == "" {
		lbl = cell.title
	}
	mygoui.ButtonBase().
		Label(lbl).
		OnHover(hover.Set).
		OnClick(cell.onClick).
		Style(
			subtleCardStyle,
			style.Direction(style.Vertical),
			style.Align(style.Start),
			style.Justify(style.Start),
			style.Grow(1),
			style.Width(style.Fill),
			style.Padding(11, 13),
			style.Gap(6),
			style.Cursor(style.CursorPointer),
			style.Hover(style.Background(style.Palette.SurfaceHover)),
		).
		Children(func() {
			// Top row: capability title + domain badge
			mygoui.Row().Style(style.Width(style.Fill), style.Direction(style.Horizontal), style.Align(style.Center), style.Justify(style.SpaceBetween), style.Gap(6)).Children(func() {
				mygoui.Text(cell.title).Style(style.FontSize(11.5), style.FontWeight(style.Medium), style.TextColor(style.Palette.TextMuted))
				reactiveStatusBadge(func() string {
					lbl, _ := cell.tagFn()
					return lbl
				}, func() badgeTone {
					_, tn := cell.tagFn()
					return tn
				})
			})

			// Main value line
			mygoui.Text(cell.valueFn).Style(
				style.FontSize(13.5),
				style.FontWeight(style.Semibold),
				style.Width(style.Fill),
				style.SingleLine(true),
				style.MaxLines(1),
				style.Ellipsis("…"),
			)

			// Bottom micro row: status + optional action or hover chevron
			mygoui.Row().Style(style.Width(style.Fill), style.Direction(style.Horizontal), style.Align(style.Center), style.Justify(style.SpaceBetween), style.Gap(6)).Children(func() {
				mygoui.Text(cell.statusFn).Style(
					style.FontSize(11.5),
					style.TextColor(style.Palette.TextMuted),
					style.Grow(1),
					style.Width(0),
					style.SingleLine(true),
					style.MaxLines(1),
					style.Ellipsis("…"),
				)
				if cell.actionLabel != nil && cell.onAction != nil {
					mygoui.Show(func() bool { return cell.actionLabel() != "" }, func() {
						mygoui.Button(cell.actionLabel).
							Style(style.Padding(2, 8), style.FontSize(11), style.NoShrink(true)).
							OnClick(cell.onAction)
					}, func() {
						mygoui.Show(hover, func() {
							mygoui.Text("›").Style(style.FontSize(13), style.TextColor(style.Palette.TextMuted), style.NoShrink(true))
						})
					})
				} else {
					mygoui.Show(hover, func() {
						mygoui.Text("›").Style(style.FontSize(13), style.TextColor(style.Palette.TextMuted), style.NoShrink(true))
					})
				}
			})
		})
}

func renderHomeRecentHistory(s *appState, lang domain.Language) {
	mygoui.Column().Style(cardStyle, style.Width(style.Fill), style.Gap(10)).Children(func() {
		mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Justify(style.SpaceBetween)).Children(func() {
			mygoui.Text(t(s.tr, lang, "history.title")).Style(sectionTitleStyle)
			mygoui.Button(t(s.tr, lang, "capsule.menu.history")).OnClick(func() {
				s.page.Set(PageHistory)
			})
		})

		mygoui.Show(func() bool { return len(s.recentHistory.Get()) == 0 }, func() {
			mygoui.Column().Style(subtleCardStyle, style.Width(style.Fill), style.Align(style.Center), style.Padding(20)).Children(func() {
				mygoui.Text(t(s.tr, lang, "home.noHistory")).Style(mutedTextStyle)
			})
		}, func() {
			mygoui.Column().Style(style.Width(style.Fill), style.Gap(8)).Children(func() {
				mygoui.For(s.recentHistory, func(e domain.HistoryEntry) int64 { return e.ID }, func(entry domain.HistoryEntry) {
					polishStatus := entry.EffectivePolishStatus()
					display := historyDisplayText(entry, polishStatus)
					metaParts := make([]string, 0, 3)
					if ts := formatTimestamp(s.tr, lang, entry.CreatedAt, s.opts.Now()); ts != "" {
						metaParts = append(metaParts, ts)
					}
					if appName := strings.TrimSpace(entry.AppName); appName != "" {
						metaParts = append(metaParts, appName)
					}
					if sttShort := sttProviderShortName(s.tr, lang, entry.Provider); sttShort != "" {
						metaParts = append(metaParts, sttShort)
					}
					metaLine := strings.Join(metaParts, " · ")

					mygoui.Row().Style(
						subtleCardStyle,
						style.Width(style.Fill),
						style.Direction(style.Horizontal),
						style.Align(style.Center),
						style.Justify(style.SpaceBetween),
						style.Gap(12),
					).Children(func() {
						mygoui.Column().Style(style.Gap(4), style.Grow(1), style.Width(0)).Children(func() {
							mygoui.Text(display).Style(style.FontSize(13.5), style.LineHeight(1.45), style.MaxLines(2), style.Ellipsis("…"), style.Width(style.Fill))
							mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(8), style.Wrap(true)).Children(func() {
								if metaLine != "" {
									mygoui.Text(metaLine).Style(mutedTextStyle, style.FontFeatures("tnum"))
								}
								switch polishStatus {
								case domain.PolishFailed:
									renderHistoryPill(historyCardPill{
										label:    t(s.tr, lang, "history.polishStatus.failedShort"),
										tone:     toneWarning,
										dot:      true,
										bordered: true,
									})
								case domain.PolishSkipped:
									renderHistoryPill(historyCardPill{
										label: t(s.tr, lang, "history.polishStatus.skipped"),
										tone:  toneNeutral,
									})
								case domain.PolishDone:
									if entry.Mode == domain.HotkeyTranslate || entry.SceneID == string(domain.SceneTranslation) {
										renderHistoryPill(historyCardPill{
											label: t(s.tr, lang, "scenes.builtin.translation"),
											tone:  toneAccent,
										})
									} else if !isDefaultPolishScene(s.tr, entry.SceneID, entry.SceneName) {
										if name := localizedSceneName(s.tr, lang, entry.SceneID, entry.SceneName); name != "" {
											renderHistoryPill(historyCardPill{
												label: name,
												tone:  toneAccent,
											})
										}
									}
								}
							})
						})
						mygoui.Button(t(s.tr, lang, "common.copy")).Label(fmt.Sprintf("%s %d", t(s.tr, lang, "common.copy"), entry.ID)).Style(style.NoShrink(true)).OnClick(func() {
							s.copyText(display)
						})
					})
				})
			})
		})
	})
}

func drawWave(p *mygoui.Painter, r mygoui.Rect, levels []float32, isLive bool) {
	th := p.Theme()
	barW := float32(3.0)
	gap := float32(4.0)
	padX := float32(14)
	availW := max(r.W-2*padX, 0)
	barCount := int((availW + gap) / (barW + gap))
	if barCount < 16 {
		barCount = 16
	}
	totalW := float32(barCount)*barW + float32(barCount-1)*gap
	startX := r.X + (r.W-totalW)/2
	maxH := max(r.H-10, 4)

	for i := 0; i < barCount; i++ {
		lvl := float32(0.14)
		if len(levels) == 1 {
			lvl = max(0.12, min(1.0, levels[0]))
		} else if len(levels) > 1 {
			pos := float32(i) * float32(len(levels)-1) / float32(max(barCount-1, 1))
			lo := int(pos)
			hi := min(lo+1, len(levels)-1)
			frac := pos - float32(lo)
			v := levels[lo]*(1-frac) + levels[hi]*frac
			lvl = max(0.12, min(1.0, v))
		}
		normPos := float32(i) / float32(max(barCount-1, 1))
		edgeDist := min(normPos, 1-normPos)
		env := float32(0.55 + 0.45*min(1.0, edgeDist*5.0))
		bh := max(3.5, maxH*lvl*env)
		bx := startX + float32(i)*(barW+gap)
		by := r.Y + (r.H-bh)/2
		barRect := mygoui.Rect{X: bx, Y: by, W: barW, H: bh}
		if isLive {
			p.FillGradient(barRect, mygoui.LinearGradient{
				From:  style.Hex("#F97316").Alpha(0.45 + 0.55*lvl),
				To:    style.Hex("#F43F5E").Alpha(0.45 + 0.55*lvl),
				Angle: 180,
				Oklab: true,
			}, barW/2)
		} else if len(levels) > 0 {
			p.Fill(barRect, th.Accent.Alpha(0.28+0.42*lvl), barW/2)
		} else {
			p.Fill(barRect, th.Border, barW/2)
		}
	}
}
