package ui

import (
	"strings"

	"github.com/egoist/mygo/style"
	mygoui "github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/scenes"
)

func (s *appState) editDraft(edit func(*domain.Settings)) {
	next := s.settingsDraft.Peek()
	edit(&next)
	s.settingsDraft.Set(next)
	s.settingsDirty.Set(true)
}

func draftSwitch(s *appState, key string, value bool, apply func(*domain.Settings, bool)) {
	enabled := mygoui.NewSignal(value)
	watchChange(enabled.Get, func(v bool) { s.editDraft(func(cfg *domain.Settings) { apply(cfg, v) }) })
	label := s.TPeek(key)
	mygoui.Switch(enabled, label).Label(label)
}

func renderWritingOptions(s *appState, lang domain.Language) {
	cfg := s.settingsDraft.Peek()
	ctxAdapt := mygoui.NewSignal(cfg.ContextAdaptation)
	watchChange(ctxAdapt.Get, func(v bool) { s.editDraft(func(c *domain.Settings) { c.ContextAdaptation = v }) })
	settingSwitchRow(s.TPeek("settings.contextAdaptation"), "", ctxAdapt)

	selText := mygoui.NewSignal(cfg.UseSelectedText)
	watchChange(selText.Get, func(v bool) { s.editDraft(func(c *domain.Settings) { c.UseSelectedText = v }) })
	settingSwitchRow(s.TPeek("settings.selectedTextContext"), "", selText)

	instructions := mygoui.NewSignal(cfg.PolishInstructions)
	watchChange(instructions.Get, func(v string) { s.editDraft(func(c *domain.Settings) { c.PolishInstructions = v }) })
	title := s.TPeek("settings.customPolishInstructions")
	mygoui.Column().Style(style.Gap(6)).Children(func() {
		mygoui.Text(title).Style(style.FontSize(13), style.FontWeight(style.Medium))
		mygoui.TextArea(instructions).Lines(2, 4).Label(title).Style(style.Width(style.Fill))
	})

	opts := translationLanguageOptions(lang)
	target := cfg.TranslationLanguage
	if target == "" && len(cfg.TranslationTargets) > 0 {
		target = cfg.TranslationTargets[0]
	}
	selected := mygoui.NewSignal(labelForOption(opts, target))
	watchChange(selected.Get, func(label string) {
		if code, ok := valueForOption(opts, label); ok {
			s.editDraft(func(c *domain.Settings) { c.TranslationLanguage = code })
		}
	})
	mygoui.Row().Style(style.Justify(style.SpaceBetween), style.Align(style.Center), style.Gap(10)).Children(func() {
		title := s.TPeek("settings.targetLanguage")
		mygoui.Text(title).Style(style.FontSize(13), style.FontWeight(style.Medium))
		mygoui.Select(selected, optionLabels(opts)).Label(title)
	})
}

func renderOutputOptions(s *appState, lang domain.Language) {
 mygoui.Text(s.TPeek("settings.outputOptions")).Style(sectionTitleStyle)
	cfg := s.settingsDraft.Peek()
	binding, _ := findHotkeyBinding(cfg.Hotkeys, domain.HotkeyTranslate)
	shortcut := mygoui.NewSignal(bindingToKeyShortcut(binding))
	watchChange(shortcut.Get, func(ks mygoui.KeyShortcut) {
		next, ok := keyShortcutToBinding(ks, domain.HotkeyTranslate, binding.Toggle)
		if !ok {
			return
		}
		s.editDraft(func(c *domain.Settings) { c.Hotkeys = upsertHotkeyBinding(c.Hotkeys, next) })
	})
	mygoui.Row().Style(style.Justify(style.SpaceBetween), style.Align(style.Center)).Children(func() {
		label := s.TPeek("settings.translateHotkey")
		mygoui.Text(label)
		mygoui.ShortcutRecorder(shortcut).Label(label).Validate(func(ks mygoui.KeyShortcut) error {
			next, ok := keyShortcutToBinding(ks, domain.HotkeyTranslate, binding.Toggle)
			if !ok {
				return domain.ErrInvalidConfig
			}
			return validateShortcutForMode(s.settingsDraft.Peek().Hotkeys, domain.HotkeyTranslate, next, lang)
		}).Style(style.Width(200))
	})
	draftSwitch(s, "settings.autoInject", cfg.AutoInject, func(c *domain.Settings, v bool) { c.AutoInject = v })
	draftSwitch(s, "settings.restoreClipboardAfterPaste", cfg.ProtectClipboard, func(c *domain.Settings, v bool) { c.ProtectClipboard = v })
	draftSwitch(s, "settings.voiceBufferMode", cfg.VoiceBufferMode, func(c *domain.Settings, v bool) { c.VoiceBufferMode = v })
	mygoui.Show(func() bool { return s.settingsDraft.Get().VoiceBufferMode }, func() {
		mygoui.Column().Style(style.Padding(0, 0, 0, 18)).Children(func() {
			draftSwitch(s, "settings.bufferKeepOpenAfterSend", s.settingsDraft.Peek().BufferKeepOpenAfterSend, func(c *domain.Settings, v bool) { c.BufferKeepOpenAfterSend = v })
		})
	})
}

func renderSceneRules(s *appState, lang domain.Language) {
	mygoui.Column().Style(cardStyle, style.Gap(12)).Children(func() {
		mygoui.Text(s.TPeek("scenes.appWritingModes")).Style(sectionTitleStyle)
		mygoui.Dynamic(func() {
			scenes := s.scenes.Get()
			rules := s.appStyles.Get()
			opts := []selectOption{{Label: s.TPeek("settings.mappingNoScene")}}
			for _, sc := range scenes {
				opts = append(opts, selectOption{Label: localizedSceneName(s.tr, lang, sc.ID, sc.Name), Value: sc.ID})
			}
			defaultScene := mygoui.NewSignal(labelForOption(opts, s.settingsDraft.Peek().DefaultSceneID))
			watchChange(defaultScene.Get, func(label string) {
				if id, ok := valueForOption(opts, label); ok {
					s.editDraft(func(c *domain.Settings) { c.DefaultSceneID = id })
				}
			})
			mygoui.Row().Style(style.Justify(style.SpaceBetween), style.Align(style.Center)).Children(func() {
				title := s.TPeek("settings.defaultScene")
				mygoui.Text(title)
				mygoui.Select(defaultScene, optionLabels(opts)).Label(title)
			})
			if len(rules) == 0 {
				mygoui.Text(s.TPeek("appStyles.empty")).Style(mutedTextStyle, style.FontSize(13))
			}
			for _, rule := range rules {
				name := strings.TrimSpace(rule.AppName)
				if name == "" {
					name = strings.TrimSpace(rule.BundleID)
				}
				host := strings.TrimSpace(rule.Host)
				mygoui.Row().Style(style.Align(style.Center), style.Gap(8)).Children(func() {
					mygoui.Row().Style(style.Grow(1), style.Align(style.Center), style.Gap(6)).Children(func() {
						switch {
						case host != "" && name != "":
							mygoui.Text(host).Style(style.FontWeight(style.Medium))
							renderRuleBadge(name)
						case host != "":
							mygoui.Text(host).Style(style.FontWeight(style.Medium))
							renderRuleBadge(s.TPeek("appStyles.allBrowsers"))
						default:
							mygoui.Text(name)
						}
					})
					mygoui.Text(labelForOption(opts, rule.SceneID)).Style(mutedTextStyle)
					renderRuleEditor(s, opts, rule, name)
				})
			}
			renderRuleEditor(s, opts, domain.AppStyleRule{Enabled: true}, "")
		})
	})
}

func renderRuleBadge(text string) {
	mygoui.Box().Style(
		style.Padding(2, 7),
		style.Radius(999),
		style.Background(style.Palette.SurfaceHover),
		style.BorderWidth(1),
		style.BorderColor(style.Palette.Border),
		style.NoShrink(true),
	).Children(func() {
		mygoui.Text(text).Style(
			style.FontSize(11.5),
			style.TextColor(style.Palette.TextMuted),
			style.NoWrap(true),
		)
	})
}

func formatRuleTarget(appName, host string) string {
	appName = strings.TrimSpace(appName)
	host = strings.TrimSpace(host)
	switch {
	case appName != "" && host != "":
		return appName + " · " + host
	case host != "":
		return host
	default:
		return appName
	}
}

func renderRuleEditor(s *appState, opts []selectOption, rule domain.AppStyleRule, name string) {
	open := mygoui.NewSignal(false)
	app := mygoui.NewSignal(name)
	host := mygoui.NewSignal(rule.Host)
	instructions := mygoui.NewSignal(rule.Instructions)
	scene := mygoui.NewSignal(labelForOption(opts, rule.SceneID))
	busy := mygoui.NewSignal(false)
	confirmDelete := mygoui.NewSignal(false)

	resetDraft := func() {
		app.Set(name)
		host.Set(rule.Host)
		instructions.Set(rule.Instructions)
		scene.Set(labelForOption(opts, rule.SceneID))
		busy.Set(false)
		confirmDelete.Set(false)
	}

	label := s.TPeek("appStyles.add")
	if rule.ID != 0 {
		label = s.TPeek("common.edit")
	}
	mygoui.Button(label).Disabled(s.ctrl == nil).OnClick(func() {
		resetDraft()
		open.Set(true)
	})
	mygoui.Dialog(open, func(panel mygoui.Element) {
		panel.Style(style.Width(460), style.Gap(12), style.Padding(20))
		title := s.TPeek("appStyles.add")
		if rule.ID != 0 {
			title = formatRuleTarget(name, rule.Host)
		}
		mygoui.Text(title).Style(sectionTitleStyle)

		mygoui.Column().Style(style.Gap(4)).Children(func() {
			mygoui.Text(s.TPeek("appStyles.appName")).Style(style.FontSize(12.5), style.FontWeight(style.Medium))
			mygoui.TextInput(app).Placeholder(s.TPeek("appStyles.appNamePlaceholder")).Label(s.TPeek("appStyles.appName"))
		})

		mygoui.Column().Style(style.Gap(4)).Children(func() {
			mygoui.Text(s.TPeek("appStyles.host")).Style(style.FontSize(12.5), style.FontWeight(style.Medium))
			mygoui.TextInput(host).Placeholder(s.TPeek("appStyles.hostPlaceholder")).Label(s.TPeek("appStyles.host"))
			mygoui.Dynamic(func() {
				raw := strings.TrimSpace(host.Get())
				norm := scenes.NormalizeHost(raw)
				switch {
				case raw != "" && norm == "":
					mygoui.Text(s.TPeek("appStyles.hostInvalid")).Style(style.FontSize(12), style.TextColor(style.Palette.Danger))
				case raw != "" && norm != raw:
					mygoui.Text(s.TPeek("appStyles.hostPreview", norm)).Style(mutedTextStyle, style.FontSize(12))
				default:
					mygoui.Text(s.TPeek("appStyles.hostHint")).Style(mutedTextStyle, style.FontSize(12))
				}
			})
		})

		mygoui.Column().Style(style.Gap(4)).Children(func() {
			mygoui.Text(s.TPeek("appStyles.scene")).Style(style.FontSize(12.5), style.FontWeight(style.Medium))
			mygoui.Select(scene, optionLabels(opts)).Label(s.TPeek("appStyles.scene"))
		})

		mygoui.Column().Style(style.Gap(4)).Children(func() {
			mygoui.Text(s.TPeek("appStyles.instructions")).Style(style.FontSize(12.5), style.FontWeight(style.Medium))
			mygoui.TextArea(instructions).Lines(3, 6).Placeholder(s.TPeek("appStyles.instructions")).Label(s.TPeek("appStyles.instructions"))
		})

		mygoui.Row().Style(style.Align(style.Center), style.Gap(8), style.Padding(4, 0, 0, 0)).Children(func() {
			if rule.ID != 0 {
				mygoui.Dynamic(func() {
					if !confirmDelete.Get() {
						mygoui.Button(s.TPeek("common.delete")).Disabled(busy.Get).Style(dangerButtonStyle).OnClick(func() {
							confirmDelete.Set(true)
						})
						return
					}
					mygoui.Row().Style(style.Align(style.Center), style.Gap(6)).Children(func() {
						mygoui.Text(s.TPeek("appStyles.removeConfirm")).Style(style.FontSize(12), style.TextColor(style.Palette.Danger))
						mygoui.Button(s.TPeek("common.confirm")).Disabled(busy.Get).Style(dangerButtonStyle).OnClick(func() {
							busy.Set(true)
							s.runAsync(func() {
								err := s.ctrl.DeleteAppStyleRule(s.ctx, rule.ID)
								s.post(func() {
									busy.Set(false)
									if err != nil {
										s.toastError(s.TPeek("appStyles.failedToDelete"))
										return
									}
									confirmDelete.Set(false)
									open.Set(false)
									s.toast(s.TPeek("appStyles.deleted"))
								})
							})
						})
					})
				})
			}
			mygoui.Box().Style(style.Grow(1))
			mygoui.Button(s.TPeek("common.cancel")).Disabled(busy.Get).OnClick(func() {
				confirmDelete.Set(false)
				open.Set(false)
			})
			mygoui.PrimaryButton(s.TPeek("common.save")).Disabled(func() bool {
				if busy.Get() {
					return true
				}
				rawApp := strings.TrimSpace(app.Get())
				rawHost := strings.TrimSpace(host.Get())
				if rawApp == "" && rawHost == "" {
					return true
				}
				if rawHost != "" && scenes.NormalizeHost(rawHost) == "" {
					return true
				}
				return false
			}).OnClick(func() {
				rawHost := strings.TrimSpace(host.Peek())
				normHost := scenes.NormalizeHost(rawHost)
				if rawHost != "" && normHost == "" {
					s.toastError(s.TPeek("appStyles.hostInvalid"))
					return
				}
				next := rule
				next.AppName = strings.TrimSpace(app.Peek())
				if next.AppName == "" {
					next.BundleID = ""
				}
				next.Host = normHost
				next.Instructions = instructions.Peek()
				if scene.Peek() != labelForOption(opts, rule.SceneID) {
					next.SceneID, _ = valueForOption(opts, scene.Peek())
				}
				busy.Set(true)
				s.runAsync(func() {
					_, err := s.ctrl.SaveAppStyleRule(s.ctx, next)
					s.post(func() {
						busy.Set(false)
						if err != nil {
							s.toastError(s.TPeek("scenes.failedToSave"))
							return
						}
						open.Set(false)
						s.toast(s.TPeek("draft.saved"))
					})
				})
			})
		})
	})
}
