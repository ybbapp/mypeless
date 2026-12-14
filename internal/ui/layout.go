package ui

import (
	"github.com/egoist/mygo/style"
	mygoui "github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/i18n"
	"github.com/ybbapp/mypeless/internal/updater"
)

func renderMainShell(s *appState) {
	mygoui.Box().Style(
		style.Width(style.Fill),
		style.Height(style.Fill),
		style.Background(style.Palette.Background),
	).Children(func() {
		mygoui.Show(
			s.onboarding,
			func() { renderOnboarding(s) },
			func() { renderWorkspace(s) },
		)
		renderMainToasts(s)
	})
}

// renderMainToasts displays refined, non-intrusive floating notifications in
// the top-right corner of the main window.
func renderMainToasts(s *appState) {
	mygoui.Show(func() bool { return len(s.toasts.Get()) > 0 }, func() {
		mygoui.Column().
			Label("Notifications").
			Style(
				style.Position(style.Absolute),
				style.Top(58),
				style.Right(20),
				style.ZIndex(200),
				style.Align(style.End),
				style.Gap(8),
			).
			Children(func() {
				mygoui.For(s.toasts, func(toast mainToast) mainToast { return toast }, func(toast mainToast) {
					tItem := toast
					mygoui.ButtonBase().
						Label(tItem.message).
						OnClick(func() { s.dismissToast(tItem.message) }).
						Style(
							style.Direction(style.Horizontal),
							style.Align(style.Center),
							style.Padding(9, 13),
							style.Gap(9),
							style.MaxWidth(340),
							style.Radius(11),
							style.BorderWidth(1),
							style.Background(style.LightDark(style.RGBA(255, 255, 255, 0.97), style.RGBA(26, 30, 39, 0.96))),
							style.Shadow(toastFloatingShadows),
							style.Cursor(style.CursorPointer),
							style.Hover(style.Background(style.Palette.SurfaceHover)),
							style.Dynamic(func() style.Attr {
								tk := TokensFor(mygoui.Current().Theme().Dark)
								if tItem.isError {
									return style.BorderColor(tk.Danger.Alpha(0.38))
								}
								return style.BorderColor(tk.Border)
							}),
						).
						Children(func() {
							// Semantic indicator ring + dot.
							mygoui.Box().Style(
								style.Width(18),
								style.Height(18),
								style.Radius(9),
								style.Align(style.Center),
								style.Justify(style.Center),
								style.NoShrink(true),
								style.Dynamic(func() style.Attr {
									tone := toneSuccess
									if tItem.isError {
										tone = toneDanger
									}
									_, bg := toneColors(mygoui.Current().Theme().Dark, tone)
									return style.Background(bg)
								}),
							).Children(func() {
								mygoui.Box().Style(
									style.Width(7),
									style.Height(7),
									style.Radius(3.5),
									style.Dynamic(func() style.Attr {
										tone := toneSuccess
										if tItem.isError {
											tone = toneDanger
										}
										fg, _ := toneColors(mygoui.Current().Theme().Dark, tone)
										return style.Background(fg)
									}),
								)
							})

							mygoui.Text(tItem.message).Style(
								style.FontSize(12.5),
								style.FontWeight(style.Medium),
								style.TextColor(style.Palette.Text),
								style.MaxLines(3),
							)
						})
				})
			})
	})
}

func renderWorkspace(s *appState) {
	icons := getIcons()
	c := mygoui.Current()
	titleBar := c.TitleBar()

	mygoui.DynamicOn(s.lang.Get, func(lang domain.Language) {
		sbSelected := mygoui.NewSignal(string(s.page.Peek()))
		mygoui.Watch(s.page.Get, func(p, _ Page) {
			if sbSelected.Peek() != string(p) {
				sbSelected.Set(string(p))
			}
		})
		mygoui.Watch(sbSelected.Get, func(v, _ string) {
			p := Page(v)
			if p != "" && s.page.Peek() != p {
				s.page.Set(p)
			}
		})

		mygoui.Row().Style(
			style.Width(style.Fill),
			style.Height(style.Fill),
		).Children(func() {
			// Left macOS-style sidebar
			mygoui.Column().Style(
				style.Width(226),
				style.Height(style.Fill),
				style.NoShrink(true),
				style.Background(style.LightDark(lightTokens.SidebarBg, darkTokens.SidebarBg)),
				style.BorderWidth(0, 1, 0, 0),
				style.BorderColor(style.Palette.Border),
			).Children(func() {
				// Titlebar safe area + brand header (draggable)
				mygoui.Column().DragWindow().Style(
					style.Dynamic(func() style.Attr {
						tb := titleBar.Get()
						topPad := max(tb.Bottom+8, 16)
						return style.Of(style.Padding(topPad, 16, 12, 16), style.Gap(10))
					}),
				).Children(func() {
					mygoui.Row().Style(style.Align(style.Center), style.Gap(10)).Children(func() {
						brandBadge(32, 22, 9)
						mygoui.Column().Style(style.Gap(1)).Children(func() {
							mygoui.Text(t(s.tr, lang, "app.name")).Style(style.FontSize(14), style.FontWeight(style.Bold))
							mygoui.Text(t(s.tr, lang, "app.tagline")).Style(style.FontSize(11), style.TextColor(style.Palette.TextMuted))
						})
					})
				})

				mygoui.Sidebar(sbSelected, func() {
					mygoui.SidebarItem(string(PageHome), icons.home, t(s.tr, lang, "nav.home"))
					mygoui.SidebarItem(string(PageHistory), icons.history, t(s.tr, lang, "nav.history"))
					mygoui.SidebarItem(string(PageSettings), icons.settings, t(s.tr, lang, "nav.settings"))
				}).Label(t(s.tr, lang, "nav.mainNavigation")).Style(
					style.Grow(1),
					style.Width(style.Fill),
					style.Background(style.Transparent),
					style.Padding(6, 10),
				)

				// Sidebar footer: live capsule status & transparent route
				mygoui.Column().Style(
					style.Padding(12),
					style.Gap(8),
					style.BorderWidth(1, 0, 0, 0),
					style.BorderColor(style.Palette.Border),
				).Children(func() {
					mygoui.Column().Style(
						style.Padding(9, 11),
						style.Radius(10),
						style.Background(style.Palette.Surface),
						style.BorderWidth(1),
						style.BorderColor(style.Palette.Border),
						style.Gap(4),
					).Children(func() {
						mygoui.Row().Style(
							style.Direction(style.Horizontal),
							style.Align(style.Center),
							style.Gap(8),
						).Children(func() {
							mygoui.Box().Style(
								style.Width(8),
								style.Height(8),
								style.Radius(4),
								style.NoShrink(true),
								style.Dynamic(func() style.Attr {
									fg, _ := toneColors(mygoui.Current().Theme().Dark, capsulePhaseTone(s.snap.Get().Capsule.Phase))
									return style.Background(fg)
								}),
							)
							mygoui.Text(func() string {
								return capsulePhaseLabel(s.tr, lang, s.snap.Get().Capsule)
							}).Style(style.FontSize(12), style.FontWeight(style.Semibold), style.Grow(1), style.SingleLine(true))
						})

						mygoui.Text(func() string {
							src, _ := audioSourceSummary(s, lang)
							stt, _ := sttRouteSummary(s, lang)
							return src + " · " + stt
						}).Style(style.FontSize(10.5), style.TextColor(style.Palette.TextMuted), style.SingleLine(true))
					})

					if ver := s.appVersion(); ver != "" {
						mygoui.Row().Style(
							style.Direction(style.Horizontal),
							style.Align(style.Center),
							style.Justify(style.SpaceBetween),
							style.Padding(0, 4),
							style.Gap(6),
						).Children(func() {
							mygoui.Text("v"+ver).Style(
								style.FontSize(11),
								style.FontWeight(style.Medium),
								style.TextColor(style.Palette.TextMuted),
								style.SingleLine(true),
							)
							if s.opts.Updater != nil {
								mygoui.Button(func() string {
									if s.updateSnap.Get().Phase == updater.PhaseReadyToRestart {
										return t(s.tr, lang, "about.restartUpdate")
									}
									return t(s.tr, lang, "about.checkUpdate")
								}).Style(
									style.FontSize(10.5),
									style.Padding(2, 7),
								).OnClick(func() {
									if s.updateSnap.Peek().Phase == updater.PhaseReadyToRestart {
										s.opts.Updater.RestartToApply()
										return
									}
									s.opts.Updater.CheckNow()
								})
							}
						})
					}
				})
			})

			// Right main content area
			mygoui.Column().Style(
				style.Grow(1),
				style.Width(0),
				style.Height(style.Fill),
				style.Background(style.Palette.Background),
			).Children(func() {
				// Top header bar (draggable)
				mygoui.Row().DragWindow().Style(
					style.Direction(style.Horizontal),
					style.Align(style.Center),
					style.Justify(style.SpaceBetween),
					style.Padding(14, 24),
					style.BorderWidth(0, 0, 1, 0),
					style.BorderColor(style.Palette.Border),
					style.Background(style.Palette.Surface),
					style.NoShrink(true),
				).Children(func() {
					mygoui.Text(func() string {
						return pageTitleFor(s.tr, lang, s.page.Get())
					}).Style(style.FontSize(16), style.FontWeight(style.Semibold))

					mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(8)).Children(func() {
						mygoui.Button(func() string {
							if s.snap.Get().Capsule.Phase == domain.CapsuleListening {
								return t(s.tr, lang, "home.stopRecording")
							}
							return t(s.tr, lang, "home.startRecording")
						}).Style(
							style.Padding(5, 12),
							style.Dynamic(func() style.Attr {
								if s.snap.Get().Capsule.Phase == domain.CapsuleListening {
									return style.Of(style.Background(style.Palette.Danger), style.TextColor(style.RGB(255, 255, 255)), style.BorderColor(style.Palette.Danger))
								}
								return style.Attr{}
							}),
						).OnClick(s.toggleRecording)

						mygoui.Button(func() string {
							if lang == domain.LanguageChinese {
								return "EN"
							}
							return "中文"
						}).Label(t(s.tr, lang, "settings.language")).Style(style.Padding(5, 10)).OnClick(func() {
							if lang == domain.LanguageChinese {
								s.setLanguage(domain.LanguageEnglish)
							} else {
								s.setLanguage(domain.LanguageChinese)
							}
						})
					})
				})

				// Background update / compatibility notice banner
				mygoui.Dynamic(func() {
					up := s.updateSnap.Get()
					dismissed := s.updateDismissed.Get()
					if up.Phase == updater.PhaseReadyToRestart && dismissed != "" && dismissed == up.TargetVersion {
						return
					}
					UpdateBanner(
						UpdateBannerState{UpdateSnapshot: up, Lang: string(lang)},
						func() {
							if s.opts.Updater != nil {
								s.opts.Updater.RestartToApply()
							}
						},
						func() {
							if s.opts.Updater != nil {
								s.opts.Updater.CheckNow()
							}
						},
						func() {
							s.updateDismissed.Set(up.TargetVersion)
						},
					)
				})

				// Active page body
				mygoui.Box().Style(
					style.Grow(1),
					style.Width(style.Fill),
					style.Height(0),
				).Children(func() {
					mygoui.DynamicOn(s.page.Get, func(p Page) {
						switch p {
						case PageHistory:
							renderHistoryPage(s, lang)
						case PageSettings:
							renderSettingsPage(s, lang)
						default:
							renderHomePage(s, lang)
						}
					})
				})
			})
		})
	})
}

func pageTitleFor(tr *i18n.Translator, lang domain.Language, p Page) string {
	switch p {
	case PageHistory:
		return t(tr, lang, "history.title")
	case PageSettings:
		return t(tr, lang, "settings.title")
	default:
		return t(tr, lang, "nav.home")
	}
}
