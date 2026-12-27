package ui

import (
	"github.com/egoist/mygo/style"
	mygoui "github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/i18n"
)

const sidebarWidth = 232

func renderMainShell(s *appState) {
	mygoui.Box().Style(
		style.Width(style.Fill),
		style.Height(style.Fill),
		style.Background(style.Palette.Background),
	).Children(func() {
		mygoui.Show(
			s.onboarding,
			func() { renderOnboarding(s) },
			func() {
				mygoui.Show(
					s.permGuideOpen,
					func() { renderPermissionGuide(s) },
					func() { renderWorkspace(s) },
				)
			},
		)
		renderSetupReview(s)
		renderMainToasts(s)
	})
}

func renderMainToasts(s *appState) {
	mygoui.Show(func() bool { return len(s.toasts.Get()) > 0 }, func() {
		mygoui.Column().
			Label(s.TPeek("accessibility.notifications")).
			Style(
				style.Position(style.Absolute),
				style.Dynamic(func() style.Attr {
					if s.onboarding.Get() || s.permGuideOpen.Get() {
						return style.Of(style.Left(20), style.Bottom(72))
					}
					var bottom float32 = 16
					if s.settingsDirty.Get() {
						bottom = 72
					}
					return style.Of(style.Left(sidebarWidth+12), style.Bottom(bottom))
				}),
				style.ZIndex(200),
				style.Align(style.Start),
				style.Gap(8),
			).
			Children(func() {
				mygoui.For(s.toasts, func(toast *mainToast) *mainToast { return toast }, func(toast *mainToast) {
					tItem := toast
					mygoui.ButtonBase().
						Label(tItem.message).
						OnClick(func() { s.dismissToast(tItem.message) }).
						Style(
							style.Direction(style.Horizontal),
							style.Align(style.Center),
							style.Padding(9, 13),
							style.Gap(9),
							style.MaxWidth(430),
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
							if tItem.undo != nil {
								mygoui.Button(s.TPeek("agent.float.undo")).OnClick(func() { s.dismissToast(tItem.message); tItem.undo() })
							}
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
		sbSelected := mygoui.NewSignal(string(canonicalSidebarPage(s.page.Peek())))
		mygoui.Watch(s.page.Get, func(p, _ Page) {
			cp := string(canonicalSidebarPage(p))
			if sbSelected.Peek() != cp {
				sbSelected.Set(cp)
			}
		})
		mygoui.Watch(sbSelected.Get, func(v, _ string) {
			p := Page(v)
			if p != "" && canonicalSidebarPage(s.page.Peek()) != p {
				s.page.Set(p)
			}
		})

		mygoui.Row().Style(
			style.Width(style.Fill),
			style.Height(style.Fill),
		).Children(func() {
			// Left macOS-style sidebar
			mygoui.Column().Style(
				style.Width(sidebarWidth),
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
						})
					})
				})

				mygoui.Sidebar(sbSelected, func() {
					item := func(page Page, icon *mygoui.SVG) mygoui.Element {
						return mygoui.SidebarItem(string(page), icon, pageTitleFor(s.tr, lang, page))
					}
					mygoui.SidebarSection(t(s.tr, lang, "nav.daily"), nil, func() {
						item(PageHome, icons.home)
						item(PageHistory, icons.history)
					})
					divider := func() {
						mygoui.Box().Style(style.Margin(8, 6), style.Height(1), style.Background(style.LightDark(lightTokens.TextMuted.Alpha(.21), darkTokens.TextMuted.Alpha(.21))))
					}
					divider()
					renderAgentItem(s, item(PageAgent, icons.sparkle))
					divider()
					mygoui.SidebarSection(t(s.tr, lang, "nav.personal"), nil, func() { item(PageScenes, icons.scenes) })
					mygoui.SidebarSection(t(s.tr, lang, "nav.config"), nil, func() { item(PageSettings, icons.mic); item(PageSystem, icons.settings) })
				}).Label(t(s.tr, lang, "nav.mainNavigation")).Style(
					style.Grow(1),
					style.Width(style.Fill),
					style.Background(style.Transparent),
					style.Padding(6, 10),
				)

				renderDock(s, lang)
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
						mygoui.Show(func() bool { return s.page.Get() == PageHome && s.snap.Get().Capsule.Phase != domain.CapsuleListening }, func() {
							open := mygoui.NewSignal(false)
							mygoui.Button(t(s.tr, lang, "intro.start")).OnClick(func() { open.Set(true) })
							mygoui.Dialog(open, func(panel mygoui.Element) {
								panel.Style(style.Width(512), style.Padding(24), style.Gap(18))
								mygoui.Text(t(s.tr, lang, "trial.title")).Style(sectionTitleStyle)
								renderTrial(s, lang, mygoui.NewSignal(false))
								mygoui.Button(t(s.tr, lang, "common.close")).OnClick(func() { open.Set(false) })
							})
						}, func() {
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
						})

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

				// Active page body
				mygoui.Box().Style(
					style.Grow(1),
					style.Width(style.Fill),
					style.Height(0),
				).Children(func() {
					mygoui.DynamicOn(s.page.Get, func(p Page) {
						if p == PageHome {
							renderHomePage(s, lang)
						} else {
							renderSettingsPage(s, lang, p)
						}
					})
				})
				renderSavePill(s, lang)
				renderDebugFooter(s)
			})
		})
		renderAddProviderDialog(s, lang)
	})
}

func canonicalSidebarPage(p Page) Page {
	if p == PagePolish {
		return PageSettings
	}
	return p
}

func pageTitleFor(tr *i18n.Translator, lang domain.Language, p Page) string {
	key := map[Page]string{
		PageHome:     "nav.home",
		PageHistory:  "nav.history",
		PageScenes:   "nav.words",
		PagePolish:   "nav.configCenter",
		PageSettings: "nav.configCenter",
		PageSystem:   "nav.system",
		PageAgent:    "nav.agent",
	}[p]
	return t(tr, lang, key)
}
