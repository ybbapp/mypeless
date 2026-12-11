package ui

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/style"
	mygoui "github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/domain"
)

func renderScenesPage(s *appState, lang domain.Language) {
	subTab := mygoui.NewSignal(0) // 0 = Scenes, 1 = App Styles

	mygoui.Column().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
		// Header segmented bar
		mygoui.Row().Style(
			style.Direction(style.Horizontal),
			style.Align(style.Center),
			style.Justify(style.SpaceBetween),
			style.Padding(14, 24),
			style.BorderWidth(0, 0, 1, 0),
			style.BorderColor(style.Palette.Border),
			style.Background(style.Palette.Surface),
			style.NoShrink(true),
		).Children(func() {
			mygoui.Segmented(subTab,
				t(s.tr, lang, "scenes.title"),
				t(s.tr, lang, "appStyles.title"),
			).Label(t(s.tr, lang, "scenes.title"))

			mygoui.Text(func() string {
				if subTab.Get() == 1 {
					return t(s.tr, lang, "appStyles.description")
				}
				defID := s.snap.Get().Settings.DefaultSceneID
				for _, sc := range s.scenes.Get() {
					if sc.ID == defID {
						return t(s.tr, lang, "scenes.activeScene", sceneDisplayName(s.tr, lang, sc))
					}
				}
				return t(s.tr, lang, "scenes.systemSceneDescription")
			}).Style(mutedTextStyle)
		})

		mygoui.Box().Style(style.Grow(1), style.Width(style.Fill), style.Height(0)).Children(func() {
			mygoui.DynamicOn(subTab.Get, func(tab int) {
				if tab == 1 {
					renderAppStylesSection(s, lang)
				} else {
					renderScenesMasterDetail(s, lang)
				}
			})
		})
	})
}

func renderScenesMasterDetail(s *appState, lang domain.Language) {
	selectedSceneID := mygoui.NewSignal("")
	creatingNew := mygoui.NewSignal(false)

	editName := mygoui.NewSignal("")
	editDesc := mygoui.NewSignal("")
	editPrompt := mygoui.NewSignal("")
	editTerms := mygoui.NewSignal("")
	editBuiltin := mygoui.NewSignal(false)
	editKind := mygoui.NewSignal(domain.SceneCustom)

	loadEditor := func(sc domain.Scene) {
		creatingNew.Set(false)
		selectedSceneID.Set(sc.ID)
		editName.Set(sceneDisplayName(s.tr, lang, sc))
		editDesc.Set(sceneDisplayDesc(s.tr, lang, sc))
		editPrompt.Set(sc.Prompt)
		editTerms.Set(strings.Join(sc.DictionaryTerms, ", "))
		editBuiltin.Set(sc.Builtin)
		editKind.Set(sc.Kind)
	}

	// Auto-select first scene when scenes load and nothing selected
	mygoui.WatchFunc(s.scenes.Get, func(list, _ []domain.Scene) {
		if creatingNew.Peek() {
			return
		}
		curID := selectedSceneID.Peek()
		for _, sc := range list {
			if sc.ID == curID {
				return
			}
		}
		if len(list) > 0 {
			loadEditor(list[0])
		}
	}, nil)

	saveScene := func(activate bool) {
		if s.ctrl == nil {
			return
		}
		name := strings.TrimSpace(editName.Peek())
		if name == "" {
			return
		}
		var terms []string
		for _, part := range strings.Split(editTerms.Peek(), ",") {
			if trm := strings.TrimSpace(part); trm != "" {
				terms = append(terms, trm)
			}
		}
		id := selectedSceneID.Peek()
		if creatingNew.Peek() {
			id = ""
		}
		sc := domain.Scene{
			ID:              id,
			Kind:            editKind.Peek(),
			Name:            name,
			Description:     strings.TrimSpace(editDesc.Peek()),
			Prompt:          editPrompt.Peek(),
			DictionaryTerms: terms,
			Builtin:         editBuiltin.Peek(),
		}
		s.runAsync(func() {
			saved, err := s.ctrl.SaveScene(s.ctx, sc)
			if err != nil {
				s.post(func() { s.toastError(t(s.tr, lang, "scenes.failedToSave")) })
				return
			}
			if activate {
				cfg := s.snap.Peek().Settings
				cfg.DefaultSceneID = saved.ID
				_ = s.ctrl.UpdateSettings(s.ctx, cfg)
			}
			s.post(func() {
				loadEditor(saved)
				s.toast(t(s.tr, lang, "common.done"))
			})
		})
	}

	mygoui.Row().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
		// Left scene list
		mygoui.Column().Style(
			style.Width(300),
			style.Height(style.Fill),
			style.NoShrink(true),
			style.BorderWidth(0, 1, 0, 0),
			style.BorderColor(style.Palette.Border),
			style.Background(style.LightDark(lightTokens.CardSubtleBg, darkTokens.CardSubtleBg)),
		).Children(func() {
			mygoui.Row().Style(
				style.Direction(style.Horizontal),
				style.Align(style.Center),
				style.Justify(style.SpaceBetween),
				style.Padding(12, 16),
				style.BorderWidth(0, 0, 1, 0),
				style.BorderColor(style.Palette.Border),
			).Children(func() {
				mygoui.Text(t(s.tr, lang, "scenes.builtInScenes")).Style(smallLabelStyle)
				mygoui.PrimaryButton(t(s.tr, lang, "scenes.newScene")).Style(style.Padding(4, 10)).OnClick(func() {
					creatingNew.Set(true)
					selectedSceneID.Set("")
					editName.Set("")
					editDesc.Set("")
					editPrompt.Set("")
					editTerms.Set("")
					editBuiltin.Set(false)
					editKind.Set(domain.SceneCustom)
				})
			})

			mygoui.ScrollView().Style(style.Grow(1), style.Width(style.Fill)).Children(func() {
				mygoui.Column().Style(style.Padding(10), style.Gap(6)).Children(func() {
					mygoui.Show(func() bool { return len(s.scenes.Get()) == 0 }, func() {
						mygoui.Text(t(s.tr, lang, "scenes.noScenes")).Style(mutedTextStyle, style.Padding(12))
					}, func() {
						mygoui.For(s.scenes, func(sc domain.Scene) string { return sc.ID }, func(sc domain.Scene) {
							mygoui.Column().Style(
								style.Padding(10, 12),
								style.Radius(8),
								style.BorderWidth(1),
								style.Gap(4),
								style.Cursor(style.CursorPointer),
								style.Dynamic(func() style.Attr {
									tk := TokensFor(mygoui.Current().Theme().Dark)
									if !creatingNew.Get() && selectedSceneID.Get() == sc.ID {
										return style.Of(style.Background(tk.AccentSoft), style.BorderColor(tk.Accent))
									}
									return style.Of(style.Background(tk.CardBg), style.BorderColor(tk.Border))
								}),
							).OnClick(func() { loadEditor(sc) }).Children(func() {
								mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Justify(style.SpaceBetween), style.Gap(6)).Children(func() {
									mygoui.Text(sceneDisplayName(s.tr, lang, sc)).Style(style.FontSize(13), style.FontWeight(style.Semibold), style.Grow(1), style.SingleLine(true))
									mygoui.Show(func() bool { return s.snap.Get().Settings.DefaultSceneID == sc.ID }, func() {
										statusBadge(t(s.tr, lang, "scenes.active"), toneSuccess)
									})
								})
								if desc := sceneDisplayDesc(s.tr, lang, sc); desc != "" {
									mygoui.Text(desc).Style(mutedTextStyle, style.MaxLines(2))
								}
							})
						})
					})
				})
			})
		})

		// Right scene editor
		mygoui.ScrollView().Style(style.Grow(1), style.Width(0), style.Height(style.Fill)).Children(func() {
			mygoui.Column().Style(style.Padding(22, 24), style.Gap(14)).Children(func() {
				mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Justify(style.SpaceBetween)).Children(func() {
					mygoui.Text(func() string {
						if creatingNew.Get() {
							return t(s.tr, lang, "scenes.newScene")
						}
						return t(s.tr, lang, "scenes.edit")
					}).Style(pageTitleStyle)

					mygoui.Show(func() bool { return !creatingNew.Get() && !editBuiltin.Get() && selectedSceneID.Get() != "" }, func() {
						mygoui.Button(t(s.tr, lang, "scenes.delete")).Style(dangerButtonStyle).OnClick(func() {
							id := selectedSceneID.Peek()
							if id == "" || s.ctrl == nil {
								return
							}
							s.runAsync(func() {
								if err := s.ctrl.DeleteScene(s.ctx, id); err == nil {
									s.post(func() {
										selectedSceneID.Set("")
									})
								}
							})
						})
					})
				})

				mygoui.Column().Style(cardStyle, style.Gap(12)).Children(func() {
					mygoui.Column().Style(style.Gap(4)).Children(func() {
						mygoui.Text(t(s.tr, lang, "scenes.sceneName")).Style(smallLabelStyle)
						mygoui.TextInput(editName).Label(t(s.tr, lang, "scenes.sceneName"))
					})
					mygoui.Column().Style(style.Gap(4)).Children(func() {
						mygoui.Text(t(s.tr, lang, "scenes.sceneDescription")).Style(smallLabelStyle)
						mygoui.TextInput(editDesc).Label(t(s.tr, lang, "scenes.sceneDescription"))
					})
					mygoui.Column().Style(style.Gap(4)).Children(func() {
						mygoui.Text(t(s.tr, lang, "scenes.prompt")).Style(smallLabelStyle)
						mygoui.TextArea(editPrompt).Label(t(s.tr, lang, "scenes.prompt")).Style(style.Height(150))
					})
					mygoui.Column().Style(style.Gap(4)).Children(func() {
						mygoui.Text(t(s.tr, lang, "dictionary.words")).Style(smallLabelStyle)
						mygoui.TextInput(editTerms).Placeholder(t(s.tr, lang, "dictionary.aliasesHint")).Label(t(s.tr, lang, "dictionary.words"))
					})

					mygoui.Row().Style(style.Direction(style.Horizontal), style.Justify(style.End), style.Gap(8)).Children(func() {
						mygoui.Button(t(s.tr, lang, "common.save")).OnClick(func() { saveScene(false) })
						mygoui.PrimaryButton(t(s.tr, lang, "scenes.saveAndActivate")).OnClick(func() { saveScene(true) })
					})
				})
			})
		})
	})
}

func renderAppStylesSection(s *appState, lang domain.Language) {
	editingRuleID := mygoui.NewSignal(int64(0))
	appNameSig := mygoui.NewSignal("")
	bundleIDSig := mygoui.NewSignal("")
	sceneSelectSig := mygoui.NewSignal("")
	instrSig := mygoui.NewSignal("")
	enabledSig := mygoui.NewSignal(true)

	resetRuleForm := func() {
		editingRuleID.Set(0)
		appNameSig.Set("")
		bundleIDSig.Set("")
		sceneSelectSig.Set("")
		instrSig.Set("")
		enabledSig.Set(true)
	}

	sceneOptions := mygoui.NewMemoFunc(func() []string {
		list := s.scenes.Get()
		out := make([]string, 0, len(list)+1)
		out = append(out, t(s.tr, lang, "settings.mappingNoScene"))
		for _, sc := range list {
			out = append(out, sceneDisplayName(s.tr, lang, sc))
		}
		return out
	}, nil)

	sceneIDForDisplay := func(display string) string {
		for _, sc := range s.scenes.Peek() {
			if sceneDisplayName(s.tr, lang, sc) == display {
				return sc.ID
			}
		}
		return ""
	}
	displayForSceneID := func(id string) string {
		if id == "" {
			return t(s.tr, lang, "settings.mappingNoScene")
		}
		for _, sc := range s.scenes.Peek() {
			if sc.ID == id {
				return sceneDisplayName(s.tr, lang, sc)
			}
		}
		return id
	}

	mygoui.ScrollView().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
		mygoui.Column().Style(style.Padding(20, 24), style.Gap(16)).Children(func() {
			// Add / Edit App Style card
			mygoui.Column().Style(cardStyle, style.Gap(10)).Children(func() {
				mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Justify(style.SpaceBetween)).Children(func() {
					mygoui.Text(func() string {
						if editingRuleID.Get() > 0 {
							return t(s.tr, lang, "settings.editAppMappingTitle")
						}
						return t(s.tr, lang, "appStyles.add")
					}).Style(sectionTitleStyle)
					mygoui.Show(func() bool { return editingRuleID.Get() > 0 }, func() {
						mygoui.Button(t(s.tr, lang, "common.cancel")).OnClick(resetRuleForm)
					})
				})

				mygoui.Row().Style(style.Direction(style.Horizontal), style.Gap(10)).Children(func() {
					mygoui.Column().Style(style.Gap(4), style.Grow(1), style.Width(0)).Children(func() {
						mygoui.Text(t(s.tr, lang, "appStyles.appName")).Style(smallLabelStyle)
						mygoui.TextInput(appNameSig).Placeholder("Slack").Label(t(s.tr, lang, "appStyles.appName"))
					})
					mygoui.Column().Style(style.Gap(4), style.Grow(1), style.Width(0)).Children(func() {
						mygoui.Text(t(s.tr, lang, "appStyles.bundleID")).Style(smallLabelStyle)
						mygoui.TextInput(bundleIDSig).Placeholder("com.tinyspeck.slackmacgap").Label(t(s.tr, lang, "appStyles.bundleID"))
					})
					mygoui.Column().Style(style.Gap(4), style.Width(200)).Children(func() {
						mygoui.Text(t(s.tr, lang, "appStyles.scene")).Style(smallLabelStyle)
						mygoui.Select(sceneSelectSig, sceneOptions).Label(t(s.tr, lang, "appStyles.scene"))
					})
				})

				mygoui.Column().Style(style.Gap(4)).Children(func() {
					mygoui.Text(t(s.tr, lang, "appStyles.instructions")).Style(smallLabelStyle)
					mygoui.TextArea(instrSig).Placeholder(t(s.tr, lang, "settings.customPolishInstructionsPlaceholder")).Label(t(s.tr, lang, "appStyles.instructions")).Style(style.Height(72))
				})

				mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Justify(style.SpaceBetween)).Children(func() {
					mygoui.Switch(enabledSig, t(s.tr, lang, "settings.mappingEnabled"))
					mygoui.PrimaryButton(t(s.tr, lang, "settings.mappingSave")).OnClick(func() {
						if s.ctrl == nil {
							return
						}
						if strings.TrimSpace(appNameSig.Peek()) == "" && strings.TrimSpace(bundleIDSig.Peek()) == "" {
							return
						}
						rule := domain.AppStyleRule{
							ID:           editingRuleID.Peek(),
							AppName:      strings.TrimSpace(appNameSig.Peek()),
							BundleID:     strings.TrimSpace(bundleIDSig.Peek()),
							SceneID:      sceneIDForDisplay(sceneSelectSig.Peek()),
							Instructions: strings.TrimSpace(instrSig.Peek()),
							Enabled:      enabledSig.Peek(),
						}
						s.runAsync(func() {
							_, err := s.ctrl.SaveAppStyleRule(s.ctx, rule)
							s.post(func() {
								if err != nil {
									s.toastError(err.Error())
									return
								}
								resetRuleForm()
								s.toast(t(s.tr, lang, "common.done"))
							})
						})
					})
				})
			})

			// Rules list
			mygoui.Show(func() bool { return len(s.appStyles.Get()) == 0 }, func() {
				mygoui.Column().Style(cardStyle, style.Align(style.Center), style.Padding(28)).Children(func() {
					mygoui.Text(t(s.tr, lang, "appStyles.empty")).Style(mutedTextStyle)
				})
			}, func() {
				mygoui.Column().Style(style.Gap(8)).Children(func() {
					mygoui.For(s.appStyles, func(r domain.AppStyleRule) int64 { return r.ID }, func(rule domain.AppStyleRule) {
						rowEn := mygoui.NewSignal(rule.Enabled)
						watchChange(rowEn.Get, func(en bool) {
							if s.ctrl == nil {
								return
							}
							updated := rule
							updated.Enabled = en
							s.runAsync(func() {
								_, _ = s.ctrl.SaveAppStyleRule(s.ctx, updated)
							})
						})

						mygoui.Row().Style(
							cardStyle,
							style.Padding(12, 16),
							style.Direction(style.Horizontal),
							style.Align(style.Center),
							style.Justify(style.SpaceBetween),
							style.Gap(12),
						).Children(func() {
							mygoui.Column().Style(style.Gap(4), style.Grow(1), style.Width(0)).Children(func() {
								mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(8)).Children(func() {
									title := rule.AppName
									if title == "" {
										title = rule.BundleID
									}
									mygoui.Text(title).Style(style.FontSize(14), style.FontWeight(style.Semibold))
									if rule.BundleID != "" && rule.AppName != "" {
										statusBadge(rule.BundleID, toneNeutral)
									}
									if rule.SceneID != "" {
										statusBadge(displayForSceneID(rule.SceneID), toneAccent)
									}
								})
								if rule.Instructions != "" {
									mygoui.Text(rule.Instructions).Style(mutedTextStyle, style.MaxLines(2))
								}
							})

							mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(8), style.NoShrink(true)).Children(func() {
								mygoui.Switch(rowEn, "").Label(fmt.Sprintf("%s %d", t(s.tr, lang, "settings.mappingEnabled"), rule.ID))
								mygoui.Button(t(s.tr, lang, "settings.mappingEdit")).
									Label(fmt.Sprintf("%s %d", t(s.tr, lang, "settings.mappingEdit"), rule.ID)).
									OnClick(func() {
										editingRuleID.Set(rule.ID)
										appNameSig.Set(rule.AppName)
										bundleIDSig.Set(rule.BundleID)
										sceneSelectSig.Set(displayForSceneID(rule.SceneID))
										instrSig.Set(rule.Instructions)
										enabledSig.Set(rule.Enabled)
									})
								mygoui.Button(t(s.tr, lang, "settings.mappingDelete")).
									Label(fmt.Sprintf("%s %d", t(s.tr, lang, "settings.mappingDelete"), rule.ID)).
									Style(dangerButtonStyle).
									OnClick(func() {
										if s.ctrl == nil {
											return
										}
										id := rule.ID
										s.runAsync(func() {
											_ = s.ctrl.DeleteAppStyleRule(s.ctx, id)
										})
									})
							})
						})
					})
				})
			})
		})
	})
}
