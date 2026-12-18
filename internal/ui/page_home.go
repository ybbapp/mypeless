package ui

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/egoist/mygo/style"
	mygoui "github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/domain"
)

func renderHomePage(s *appState, lang domain.Language) {
	mygoui.ScrollView().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
		mygoui.Column().Style(style.Padding(22, 24), style.Gap(16)).Children(func() {
			// Hero Capsule Card (with enterprise transparency badges & live transcript preview)
			renderHomeCapsuleCard(s, lang)

			// Direct LAN Phone Microphone Card (gracefully hidden when PhoneMic == nil)
			if s.opts.PhoneMic != nil {
				renderPhoneMicPanel(s, lang, false, mygoui.NewSignal(false))
			}

			// 3 Metric Cards
			mygoui.Row().Style(style.Direction(style.Horizontal), style.Gap(12)).Children(func() {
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

			// Current Configuration Summary
			renderHomeConfigCard(s, lang)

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
		// If the user explicitly selected a remote device or phone is default, highlight Direct LAN.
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
	if snap.Settings.STT.Provider == "" || snap.Settings.STT.Provider == domain.STTAppleSpeech || snap.Settings.STT.Provider == domain.STTSGLangOmni || snap.Settings.STT.Provider == domain.STTOMLX {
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

func formatHomeAIProviderName(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	switch strings.ToLower(trimmed) {
	case "custom":
		return ""
	case "openai", "api.openai.com":
		return "OpenAI"
	case "deepseek", "api.deepseek.com":
		return "DeepSeek"
	case "groq", "api.groq.com":
		return "Groq"
	case "openrouter", "openrouter.ai":
		return "OpenRouter"
	case "ollama":
		return "Ollama"
	case "anthropic", "api.anthropic.com":
		return "Anthropic"
	default:
		return trimmed
	}
}

func resolveHomeModelBadge(snap domain.AppSnapshot) (label string, isAI bool) {
	cs := snap.Capsule
	aiActive := snap.Settings.AutoPolish || cs.Mode == domain.HotkeyTranslate || cs.Phase == domain.CapsulePolishing
	if aiActive {
		if m := strings.TrimSpace(cs.AIModel); m != "" {
			if p := formatHomeAIProviderName(cs.AIProvider); p != "" && !strings.EqualFold(p, m) {
				return p + " · " + m, true
			}
			return m, true
		}
	}
	if stt := strings.TrimSpace(cs.STTModel); stt != "" {
		return stt, false
	}
	return "", false
}

func renderHomeCapsuleCard(s *appState, lang domain.Language) {
	icons := getIcons()
	mygoui.Column().Style(cardStyle, style.Gap(14)).Children(func() {
		mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Justify(style.SpaceBetween), style.Gap(12)).Children(func() {
			mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(12), style.Grow(1)).Children(func() {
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

						// Enterprise transparency pills: audio source & recognition route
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
					}).Style(mutedTextStyle)
				})
			})

			mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(8), style.NoShrink(true)).Children(func() {
				// Quick recognition language switcher button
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
				}).Style(style.FontSize(13), style.LineHeight(1.4), style.MaxLines(3), style.Ellipsis("…"))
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

func renderHomeConfigCard(s *appState, lang domain.Language) {
	mygoui.Column().Style(cardStyle, style.Gap(12)).Children(func() {
		mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Justify(style.SpaceBetween)).Children(func() {
			mygoui.Text(t(s.tr, lang, "home.currentConfig")).Style(sectionTitleStyle)

		})

		mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Stretch), style.Gap(12)).Children(func() {
			renderConfigSummaryCell(
				t(s.tr, lang, "settings.audioInput"),
				func() string {
					selID := s.snap.Get().Settings.AudioDeviceID
					devs := s.audioDevs.Get()
					if s.opts.PhoneMic != nil && s.phoneState.Get().Connected {
						for _, d := range devs {
							if d.Remote && (d.ID == selID || (selID == "" && (d.Default || !hasPhysicalMic(devs)))) {
								return t(s.tr, lang, "phoneMic.title")
							}
						}
					}
					if dev, ok := activeAudioDevice(devs, selID); ok {
						return audioDeviceName(s, lang, dev)
					}
					return t(s.tr, lang, "settings.systemDefault")
				},
				s.openMicSettings,
			)
			renderConfigSummaryCell(
				t(s.tr, lang, "settings.speechRecognition"),
				func() string {
					cfg := s.snap.Get().Settings.STT
					name := sttProviderName(s.tr, lang, cfg.Provider)
					if cfg.Model != "" {
						return fmt.Sprintf("%s · %s", name, cfg.Model)
					}
					if (cfg.Provider == domain.STTAppleSpeech || cfg.Provider == "") && cfg.RequireOnDevice {
						return fmt.Sprintf("%s (%s)", name, trBi(lang, "On-device", "离线"))
					}
					return name
				},
				func() { s.openSound("engine") },
			)
			renderConfigSummaryCell(
				t(s.tr, lang, "settings.aiPolish"),
				func() string {
					cfg := s.snap.Get().Settings
					if !cfg.AutoPolish {
						return t(s.tr, lang, "home.dictationOnly")
					}
					if cfg.LLM.IsCodex() {
						return trBi(lang, "Codex (Local)", "Codex（本机）")
					}
					if model := strings.TrimSpace(cfg.LLM.Model); model != "" {
						return model
					}
					if cached := strings.TrimSpace(cfg.LLM.CachedModel); cached != "" {
						return cached
					}
					if cfg.LLM.Provider != "" {
						return cfg.LLM.Provider
					}
					return t(s.tr, lang, "home.enabled")
				},
				func() { s.page.Set(PagePolish) },
			)
			renderConfigSummaryCell(
				t(s.tr, lang, "settings.hotkey"),
				func() string {
					hk := s.snap.Get().Settings.Hotkeys
					ptt, _ := findHotkeyBinding(hk, domain.HotkeyPTT)
					return formatHotkeyBinding(ptt)
				},
				func() { s.openSystem(0) },
			)
		})
	})
}

func renderConfigSummaryCell(label string, valueFn func() string, onClick func()) {
	hover := mygoui.NewSignal(false)
	mygoui.ButtonBase().
		Label(label).OnHover(hover.Set).
		OnClick(onClick).
		Style(
			subtleCardStyle,
			style.Direction(style.Vertical),
			style.Align(style.Start),
			style.Justify(style.Start),
			style.Grow(1),
			style.Width(0),
			style.Gap(4),
			style.Cursor(style.CursorPointer),
			style.Hover(style.Background(style.Palette.SurfaceHover)),
		).
		Children(func() {
			mygoui.Show(hover, func() {
				mygoui.Text("›").Style(style.Position(style.Absolute), style.Top(6), style.Right(10), style.TextColor(style.Palette.TextMuted))
			})
			mygoui.Text(label).Style(style.FontSize(11), style.TextColor(style.Palette.TextMuted))
			mygoui.Text(valueFn).Style(style.FontSize(13), style.FontWeight(style.Medium), style.MaxLines(2))
		})
}

func renderHomeRecentHistory(s *appState, lang domain.Language) {
	mygoui.Column().Style(cardStyle, style.Gap(10)).Children(func() {
		mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Justify(style.SpaceBetween)).Children(func() {
			mygoui.Text(t(s.tr, lang, "history.title")).Style(sectionTitleStyle)
			mygoui.Button(t(s.tr, lang, "capsule.menu.history")).OnClick(func() {
				s.page.Set(PageHistory)
			})
		})

		mygoui.Show(func() bool { return len(s.recentHistory.Get()) == 0 }, func() {
			mygoui.Column().Style(subtleCardStyle, style.Align(style.Center), style.Padding(20)).Children(func() {
				mygoui.Text(t(s.tr, lang, "home.noHistory")).Style(mutedTextStyle)
			})
		}, func() {
			mygoui.Column().Style(style.Gap(8)).Children(func() {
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
						style.Direction(style.Horizontal),
						style.Align(style.Center),
						style.Justify(style.SpaceBetween),
						style.Gap(12),
					).Children(func() {
						mygoui.Column().Style(style.Gap(4), style.Grow(1), style.Width(0)).Children(func() {
							mygoui.Text(display).Style(style.FontSize(13.5), style.LineHeight(1.45), style.MaxLines(2), style.Ellipsis("…"))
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
						mygoui.Button(t(s.tr, lang, "common.copy")).Label(fmt.Sprintf("%s %d", t(s.tr, lang, "common.copy"), entry.ID)).OnClick(func() {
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
		// Gentle tapered ends so the strip looks fluid and balanced.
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
