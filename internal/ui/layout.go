package ui

import (
	"github.com/egoist/mygo/style"
	mygoui "github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/i18n"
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
						mygoui.Box().Style(
							style.Width(32),
							style.Height(32),
							style.Radius(9),
							style.Align(style.Center),
							style.Justify(style.Center),
							style.Background(style.Palette.Accent),
							style.TextColor(style.Palette.AccentText),
						).Children(func() {
							mygoui.Icon(icons.brand).Style(style.Width(18), style.Height(18), style.TextColor(style.Palette.AccentText))
						})
						mygoui.Column().Style(style.Gap(1)).Children(func() {
							mygoui.Text(t(s.tr, lang, "app.name")).Style(style.FontSize(14), style.FontWeight(style.Bold))
							mygoui.Text(t(s.tr, lang, "app.tagline")).Style(style.FontSize(11), style.TextColor(style.Palette.TextMuted))
						})
					})
				})

				mygoui.Sidebar(sbSelected, func() {
					mygoui.SidebarItem(string(PageHome), icons.home, t(s.tr, lang, "nav.home"))
					mygoui.SidebarItem(string(PageHistory), icons.history, t(s.tr, lang, "nav.history"))
					mygoui.SidebarItem(string(PageDictionary), icons.dictionary, t(s.tr, lang, "nav.dictionary"))
					mygoui.SidebarItem(string(PageScenes), icons.scenes, t(s.tr, lang, "nav.scenes"))
					mygoui.SidebarItem(string(PageSettings), icons.settings, t(s.tr, lang, "nav.settings"))
				}).Label(t(s.tr, lang, "nav.mainNavigation")).Style(
					style.Grow(1),
					style.Width(style.Fill),
					style.Background(style.Transparent),
					style.Padding(6, 10),
				)

				// Sidebar footer: live capsule status & Ask trigger
				mygoui.Column().Style(
					style.Padding(12),
					style.Gap(8),
					style.BorderWidth(1, 0, 0, 0),
					style.BorderColor(style.Palette.Border),
				).Children(func() {
					mygoui.Row().Style(
						style.Direction(style.Horizontal),
						style.Align(style.Center),
						style.Gap(8),
						style.Padding(8, 10),
						style.Radius(8),
						style.Background(style.Palette.Surface),
						style.BorderWidth(1),
						style.BorderColor(style.Palette.Border),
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
						}).Style(style.FontSize(12), style.FontWeight(style.Medium), style.Grow(1), style.SingleLine(true))
					})

					mygoui.Show(func() bool { return s.snap.Get().Settings.AskEnabled }, func() {
						mygoui.Button(t(s.tr, lang, "nav.ask")).
							Style(style.Width(style.Fill)).
							OnClick(s.openAsk)
					})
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
						case PageDictionary:
							renderDictionaryPage(s, lang)
						case PageScenes:
							renderScenesPage(s, lang)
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
	case PageDictionary:
		return t(tr, lang, "dictionary.title")
	case PageScenes:
		return t(tr, lang, "scenes.title")
	case PageSettings:
		return t(tr, lang, "settings.title")
	default:
		return t(tr, lang, "nav.home")
	}
}
