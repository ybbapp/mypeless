package ui

import (
	"context"
	"fmt"
	"log"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/style"
	mygoui "github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/domain"
)

func renderSettingsPage(s *appState, lang domain.Language) {
	activeTab := s.settingsTab
	tabs := []string{
		t(s.tr, lang, "settings.general"),
		t(s.tr, lang, "settings.hotkey"),
		t(s.tr, lang, "settings.speechRecognition"),
		t(s.tr, lang, "settings.aiPolish"),
		t(s.tr, lang, "nav.permissions"),
	}

	mygoui.Column().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
		// Tab bar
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
				mygoui.DynamicOn(activeTab.Get, func(tab int) {
					switch tab {
					case 1:
						renderSettingsHotkeys(s, lang)
					case 2:
						renderSettingsAudioSTT(s, lang)
					case 3:
						renderSettingsLLMOutput(s, lang)
					case 4:
						renderSettingsPermissions(s, lang)
					default:
						renderSettingsGeneral(s, lang)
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
				mygoui.Text(t(s.tr, lang, "settings.storedLocally")).Style(mutedTextStyle)
			})

			mygoui.Row().Style(style.Direction(style.Horizontal), style.Gap(8)).Children(func() {
				mygoui.Button(t(s.tr, lang, "common.reset")).
					Disabled(func() bool { return !s.settingsDirty.Get() }).
					OnClick(func() {
						s.settingsDraft.Set(s.snap.Peek().Settings)
						s.settingsDirty.Set(false)
					})
				mygoui.PrimaryButton(t(s.tr, lang, "common.save")).
					Label("Save Settings").
					OnClick(func() {
						s.updateSettings(s.settingsDraft.Peek(), func() {
							s.toast(t(s.tr, lang, "common.done"))
						})
					})
			})
		})
	})
}

func renderSettingsGeneral(s *appState, lang domain.Language) {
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
	startMin := mygoui.NewSignal(draft.StartMinimized)
	hideIdle := mygoui.NewSignal(draft.HideCapsuleWhenIdle)

	watchChange(openLogin.Get, func(v bool) {
		s.settingsDraft.Update(func(c domain.Settings) domain.Settings { c.OpenAtLogin = v; return c })
		s.settingsDirty.Set(true)
	})
	watchChange(startMin.Get, func(v bool) {
		s.settingsDraft.Update(func(c domain.Settings) domain.Settings { c.StartMinimized = v; return c })
		s.settingsDirty.Set(true)
	})
	watchChange(hideIdle.Get, func(v bool) {
		s.settingsDraft.Update(func(c domain.Settings) domain.Settings { c.HideCapsuleWhenIdle = v; return c })
		s.settingsDirty.Set(true)
	})

	mygoui.Column().Style(cardStyle, style.Gap(14)).Children(func() {
		mygoui.Text(t(s.tr, lang, "settings.general")).Style(sectionTitleStyle)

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
	})

	mygoui.Column().Style(cardStyle, style.Gap(12)).Children(func() {
		mygoui.Text(t(s.tr, lang, "settings.other")).Style(sectionTitleStyle)

		settingSwitchRow(t(s.tr, lang, "settings.launchAtStartup"), "", openLogin)
		mygoui.Divider()
		settingSwitchRow(t(s.tr, lang, "settings.startMinimized"), "", startMin)
		mygoui.Divider()
		settingSwitchRow(t(s.tr, lang, "settings.hideCapsuleWhenIdle"), "", hideIdle)
	})
}

func renderSettingsHotkeys(s *appState, lang domain.Language) {
	modes := []struct {
		mode  domain.HotkeyMode
		label string
		hint  string
	}{
		{domain.HotkeyPTT, t(s.tr, lang, "settings.dictationHotkey"), trBi(lang, "Click the recorder and press any shortcut, or pick a single modifier key below.", "点击录制框直接按下组合键，或直接选择下方单修饰键（如 Fn / 右 ⌥）。")},
		{domain.HotkeyTranslate, t(s.tr, lang, "settings.hotkey.translate"), trBi(lang, "Dictates and translates directly into your target language.", "听写后直接翻译为目标语言并注入。")},
	}

	singleKeyPresets := []struct {
		label string
		key   string
		mod   domain.HotkeyModifier
	}{
		{label: "Fn", mod: domain.ModifierFn},
		{label: trBi(lang, "Right ⌥", "右 ⌥"), key: "AltRight"},
		{label: trBi(lang, "Right ⌘", "右 ⌘"), key: "MetaRight"},
	}

	mygoui.Column().Style(cardStyle, style.Gap(14)).Children(func() {
		mygoui.Text(t(s.tr, lang, "settings.hotkey")).Style(sectionTitleStyle)
		mygoui.Text(trBi(lang, "Press a shortcut directly in the recorder field — no manual key names needed.", "直接点击录制框按下快捷键即可完成设置，无需手动输入键名。")).Style(mutedTextStyle)

		for _, item := range modes {
			m := item
			binding, _ := findHotkeyBinding(s.settingsDraft.Peek().Hotkeys, m.mode)
			recSig := mygoui.NewSignal(bindingToKeyShortcut(binding))
			toggleSig := mygoui.NewSignal(binding.Toggle)

			// Keep recorder signal synchronized when presets clear or replace the binding.
			watchChange(recSig.Get, func(ks mygoui.KeyShortcut) {
				cur, _ := findHotkeyBinding(s.settingsDraft.Peek().Hotkeys, m.mode)
				// Ignore clearing recSig if it was cleared programmatically to switch to a modifier-only preset.
				if ks.IsZero() && bindingToKeyShortcut(cur).IsZero() {
					return
				}
				next, ok := keyShortcutToBinding(ks, m.mode, cur.Toggle)
				if !ok {
					return
				}
				s.settingsDraft.Update(func(cfg domain.Settings) domain.Settings {
					cfg.Hotkeys = upsertHotkeyBinding(cfg.Hotkeys, next)
					return cfg
				})
				s.settingsDirty.Set(true)
			})
			watchChange(toggleSig.Get, func(tog bool) {
				s.settingsDraft.Update(func(cfg domain.Settings) domain.Settings {
					b, _ := findHotkeyBinding(cfg.Hotkeys, m.mode)
					b.Toggle = tog
					cfg.Hotkeys = upsertHotkeyBinding(cfg.Hotkeys, b)
					return cfg
				})
				s.settingsDirty.Set(true)
			})

			mygoui.Column().Style(subtleCardStyle, style.Gap(10)).Children(func() {
				mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Justify(style.SpaceBetween), style.Gap(10)).Children(func() {
					mygoui.Column().Style(style.Gap(2), style.Grow(1), style.Width(0)).Children(func() {
						mygoui.Text(m.label).Style(style.FontSize(13), style.FontWeight(style.Semibold))
						mygoui.Text(m.hint).Style(mutedTextStyle)
					})
					reactiveStatusBadge(func() string {
						b, _ := findHotkeyBinding(s.settingsDraft.Get().Hotkeys, m.mode)
						return formatHotkeyBinding(b)
					}, func() badgeTone { return toneAccent })
				})

				mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(8), style.Wrap(true)).Children(func() {
					mygoui.ShortcutRecorder(recSig).
						Label(m.label + " Shortcut").
						Validate(func(ks mygoui.KeyShortcut) error {
							cur, _ := findHotkeyBinding(s.settingsDraft.Peek().Hotkeys, m.mode)
							cand, ok := keyShortcutToBinding(ks, m.mode, cur.Toggle)
							if !ok {
								return fmt.Errorf("%s", trBi(lang, "Unsupported key", "不支持该按键"))
							}
							return validateShortcutForMode(s.settingsDraft.Peek().Hotkeys, m.mode, cand, lang)
						}).
						Style(style.Width(210))

					for _, preset := range singleKeyPresets {
						pr := preset
						mygoui.Button(pr.label).
							Label(fmt.Sprintf("%s %s", m.label, pr.label)).
							Style(style.Padding(5, 10), style.Dynamic(func() style.Attr {
								b, _ := findHotkeyBinding(s.settingsDraft.Get().Hotkeys, m.mode)
								if isModifierOnlyPreset(b, pr.key, pr.mod) {
									tk := TokensFor(mygoui.Current().Theme().Dark)
									return style.Of(style.Background(tk.Accent), style.TextColor(style.RGB(255, 255, 255)), style.BorderColor(tk.Accent))
								}
								return style.Attr{}
							})).
							OnClick(func() {
								cur, _ := findHotkeyBinding(s.settingsDraft.Peek().Hotkeys, m.mode)
								next := domain.HotkeyBinding{Mode: m.mode, Toggle: cur.Toggle}
								if pr.key != "" {
									next.Key = pr.key
								} else {
									next.Modifiers = []domain.HotkeyModifier{pr.mod}
								}
								if err := validateShortcutForMode(s.settingsDraft.Peek().Hotkeys, m.mode, next, lang); err != nil {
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
						Label(m.label + " Clear").
						Style(style.Padding(5, 10)).
						OnClick(func() {
							s.settingsDraft.Update(func(cfg domain.Settings) domain.Settings {
								cfg.Hotkeys = upsertHotkeyBinding(cfg.Hotkeys, domain.HotkeyBinding{Mode: m.mode})
								return cfg
							})
							recSig.Set(mygoui.KeyShortcut{})
							s.settingsDirty.Set(true)
						})

					mygoui.Spacer()
					mygoui.Switch(toggleSig, t(s.tr, lang, "settings.toggleOnOff")).
						Label(m.label + " " + t(s.tr, lang, "settings.toggleOnOff"))
				})
			})
		}
	})
}

func renderSettingsAudioSTT(s *appState, lang domain.Language) {
	draft := s.settingsDraft.Peek()

	// Audio device options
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

	// Max recording duration presets
	durLabels := []string{
		t(s.tr, lang, "settings.autoDetect"),
		t(s.tr, lang, "recordingLimits.durationSeconds", 30),
		t(s.tr, lang, "recordingLimits.durationMinute", 1),
		t(s.tr, lang, "recordingLimits.durationMinutes", 2),
		t(s.tr, lang, "recordingLimits.durationMinutes", 5),
	}
	durValues := []time.Duration{0, 30 * time.Second, time.Minute, 2 * time.Minute, 5 * time.Minute}
	durLabelFor := func(d time.Duration) string {
		for i, v := range durValues {
			if v == d {
				return durLabels[i]
			}
		}
		return durLabels[0]
	}
	durSelected := mygoui.NewSignal(durLabelFor(draft.MaxRecordingDuration))
	watchChange(durSelected.Get, func(lbl string) {
		for i, l := range durLabels {
			if l == lbl {
				s.settingsDraft.Update(func(cfg domain.Settings) domain.Settings { cfg.MaxRecordingDuration = durValues[i]; return cfg })
				s.settingsDirty.Set(true)
				break
			}
		}
	})

	mygoui.Column().Style(cardStyle, style.Gap(12)).Children(func() {
		mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Justify(style.SpaceBetween)).Children(func() {
			mygoui.Text(t(s.tr, lang, "settings.audioInput")).Style(sectionTitleStyle)
			mygoui.Button(t(s.tr, lang, "scenes.refresh")).OnClick(s.refreshAudioDevices)
		})
		mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Justify(style.SpaceBetween)).Children(func() {
			mygoui.Text(t(s.tr, lang, "settings.audioInput")).Style(smallLabelStyle)
			mygoui.Select(devSelected, devOptions).Label(t(s.tr, lang, "settings.audioInput"))
		})
		mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Justify(style.SpaceBetween)).Children(func() {
			mygoui.Text(t(s.tr, lang, "settings.maxRecordingDuration")).Style(smallLabelStyle)
			mygoui.Select(durSelected, durLabels).Label(t(s.tr, lang, "settings.maxRecordingDuration"))
		})
		renderMicMonitorPanel(s, lang, func() string { return s.settingsDraft.Peek().AudioDeviceID })
	})

	// Fixed-ID Pure LAN Phone Microphone Card (when PhoneMic service is injected)
	if s.opts.PhoneMic != nil {
		renderPhoneMicPanel(s, lang, true)
	}

	// STT Provider card
	providers := []domain.STTProvider{
		domain.STTAppleSpeech,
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
	sttBaseURLSig := mygoui.NewSignal(draft.STT.BaseURL)
	sttOnDeviceSig := mygoui.NewSignal(draft.STT.RequireOnDevice)
	showSTTAdvanced := mygoui.NewSignal(strings.TrimSpace(draft.STT.BaseURL) != "")

	sttKeyInput := mygoui.NewSignal("")
	hasSTTKey := mygoui.NewSignal(false)
	sttTestMsg := mygoui.NewSignal("")
	sttTestOk := mygoui.NewSignal(false)

	checkSTTKey := func(prov domain.STTProvider, key string) {
		if s.ctrl == nil || prov == domain.STTAppleSpeech || prov == "" {
			if hasSTTKey.Peek() {
				hasSTTKey.Set(false)
			}
			return
		}
		if key == "" {
			key = "stt." + string(prov)
		}
		s.runAsync(func() {
			ok, err := s.ctrl.HasCredential(s.ctx, key)
			s.post(func() { hasSTTKey.Set(err == nil && ok) })
		})
	}
	if draft.STT.Provider != "" && draft.STT.Provider != domain.STTAppleSpeech {
		checkSTTKey(draft.STT.Provider, draft.STT.CredentialKey)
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
				sttBaseURLSig.Set(nextSTT.BaseURL)
				showSTTAdvanced.Set(strings.TrimSpace(nextSTT.BaseURL) != "")
				s.settingsDirty.Set(true)
				sttTestMsg.Set("")
				checkSTTKey(p, nextSTT.CredentialKey)
				break
			}
		}
	})
	watchChange(sttBaseURLSig.Get, func(v string) {
		s.settingsDraft.Update(func(c domain.Settings) domain.Settings { c.STT.BaseURL = strings.TrimSpace(v); return c })
		s.settingsDirty.Set(true)
	})
	watchChange(sttOnDeviceSig.Get, func(v bool) {
		s.settingsDraft.Update(func(c domain.Settings) domain.Settings { c.STT.RequireOnDevice = v; return c })
		s.settingsDirty.Set(true)
	})

	mygoui.Column().Style(cardStyle, style.Gap(12)).Children(func() {
		mygoui.Text(t(s.tr, lang, "settings.speechRecognition")).Style(sectionTitleStyle)

		mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Justify(style.SpaceBetween)).Children(func() {
			mygoui.Text(t(s.tr, lang, "settings.provider")).Style(smallLabelStyle)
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
					mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Justify(style.SpaceBetween), style.Gap(10)).Children(func() {
						mygoui.Text(t(s.tr, lang, "settings.sttLanguage")).Style(smallLabelStyle)
						mygoui.Select(appleLangSel, optionLabels(appleLangs)).Label(t(s.tr, lang, "settings.sttLanguage"))
					})
					mygoui.Text(trBi(lang,
						"Apple Speech recognizes one fixed language at a time. Choose your default language and quick-switch candidates below.",
						"Apple 语音识别单次识别一种语言；在此选择默认语言，并勾选下方常用语种以便在胶囊中一键切换。")).Style(mutedTextStyle)
					mygoui.Divider()
					renderSTTQuickLanguagesSection(s, lang)
					mygoui.Divider()
					settingSwitchRow(t(s.tr, lang, "settings.onDeviceOnly"), t(s.tr, lang, "settings.onDeviceOnlyHint"), sttOnDeviceSig)
				})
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
				mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Justify(style.SpaceBetween), style.Gap(10)).Children(func() {
					mygoui.Text(t(s.tr, lang, "settings.sttLanguage")).Style(smallLabelStyle)
					mygoui.Select(cloudLangSel, optionLabels(cloudLangs)).Label(t(s.tr, lang, "settings.sttLanguage"))
				})
				mygoui.Divider()
				renderSTTQuickLanguagesSection(s, lang)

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
					mygoui.Text(t(s.tr, lang, "settings.volcengineSttKeyHint")).Style(mutedTextStyle)
				}

				// Keychain API Key row
				mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(8)).Children(func() {
					mygoui.Text(t(s.tr, lang, "settings.apiKey")).Style(smallLabelStyle, style.Width(110))
					mygoui.TextInput(sttKeyInput).Password(true).Placeholder(t(s.tr, lang, "settings.enterApiKey")).Label("STT " + t(s.tr, lang, "settings.apiKey")).Style(style.Grow(1))
					mygoui.Button(trBi(lang, "Save Key", "保存密钥")).Label("Save STT Key").OnClick(func() {
						val := sttKeyInput.Peek()
						if val == "" || s.ctrl == nil {
							return
						}
						key := s.settingsDraft.Peek().STT.CredentialKey
						if key == "" {
							key = "stt." + string(prov)
						}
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
						mygoui.Button(t(s.tr, lang, "settings.removeCredential")).Style(dangerButtonStyle).OnClick(func() {
							if s.ctrl == nil {
								return
							}
							key := s.settingsDraft.Peek().STT.CredentialKey
							if key == "" {
								key = "stt." + string(prov)
							}
							s.runAsync(func() {
								if err := s.ctrl.DeleteCredential(s.ctx, key); err == nil {
									s.post(func() { hasSTTKey.Set(false) })
								}
							})
						})
					})
				})
				mygoui.Show(hasSTTKey, func() {
					statusBadge(t(s.tr, lang, "settings.credentialSaved"), toneSuccess)
				})

				// Optional custom endpoint (collapsed by default so users don't have to fill URLs)
				settingSwitchRow(
					trBi(lang, "Custom endpoint URL (optional)", "自定义接口地址（可选）"),
					trBi(lang, "Leave off to use the official endpoint automatically.", "保持关闭将自动使用官方默认接口，仅自建或代理服务需要填写。"),
					showSTTAdvanced,
				)
				mygoui.Show(showSTTAdvanced, func() {
					mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(10)).Children(func() {
						mygoui.Text(t(s.tr, lang, "settings.baseUrl")).Style(smallLabelStyle, style.Width(110))
						mygoui.TextInput(sttBaseURLSig).Placeholder("https://api.openai.com/v1").Label("STT " + t(s.tr, lang, "settings.baseUrl")).Style(style.Grow(1))
					})
				})
			})
		})

		mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(10)).Children(func() {
			mygoui.Button(t(s.tr, lang, "onboarding.stt.testButton")).OnClick(func() {
				if s.ctrl == nil {
					return
				}
				cfg := s.settingsDraft.Peek().STT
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
}

func renderSettingsLLMOutput(s *appState, lang domain.Language) {
	draft := s.settingsDraft.Peek()

	autoPolish := mygoui.NewSignal(draft.AutoPolish)
	llmBaseURL := mygoui.NewSignal(draft.LLM.BaseURL)
	llmModel := mygoui.NewSignal(draft.LLM.Model)
	llmKeyInput := mygoui.NewSignal("")
	hasLLMKey := mygoui.NewSignal(false)
	llmTestMsg := mygoui.NewSignal("")
	llmTestOk := mygoui.NewSignal(false)
	fetchedModels := mygoui.NewSignalFunc([]string(nil), nil)

	polishInstr := mygoui.NewSignal(draft.PolishInstructions)
	ctxAdapt := mygoui.NewSignal(draft.ContextAdaptation)
	useSelected := mygoui.NewSignal(draft.UseSelectedText)
	transLang := mygoui.NewSignal(draft.TranslationLanguage)

	autoInject := mygoui.NewSignal(draft.AutoInject)
	protectClip := mygoui.NewSignal(draft.ProtectClipboard)
	saveHist := mygoui.NewSignal(draft.History.Enabled)
	histDays := mygoui.NewSignal(strconv.Itoa(draft.History.MaxAgeDays))
	histEntries := mygoui.NewSignal(strconv.Itoa(draft.History.MaxEntries))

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

	watchChange(autoPolish.Get, func(v bool) {
		s.settingsDraft.Update(func(c domain.Settings) domain.Settings { c.AutoPolish = v; return c })
		s.settingsDirty.Set(true)
	})
	watchChange(llmBaseURL.Get, func(v string) {
		s.settingsDraft.Update(func(c domain.Settings) domain.Settings { c.LLM.BaseURL = strings.TrimSpace(v); return c })
		s.settingsDirty.Set(true)
	})
	watchChange(llmModel.Get, func(v string) {
		s.settingsDraft.Update(func(c domain.Settings) domain.Settings { c.LLM.Model = strings.TrimSpace(v); return c })
		s.settingsDirty.Set(true)
	})
	watchChange(polishInstr.Get, func(v string) {
		s.settingsDraft.Update(func(c domain.Settings) domain.Settings { c.PolishInstructions = v; return c })
		s.settingsDirty.Set(true)
	})
	watchChange(ctxAdapt.Get, func(v bool) {
		s.settingsDraft.Update(func(c domain.Settings) domain.Settings { c.ContextAdaptation = v; return c })
		s.settingsDirty.Set(true)
	})
	watchChange(useSelected.Get, func(v bool) {
		s.settingsDraft.Update(func(c domain.Settings) domain.Settings { c.UseSelectedText = v; return c })
		s.settingsDirty.Set(true)
	})
	watchChange(transLang.Get, func(v string) {
		s.settingsDraft.Update(func(c domain.Settings) domain.Settings { c.TranslationLanguage = strings.TrimSpace(v); return c })
		s.settingsDirty.Set(true)
	})
	watchChange(autoInject.Get, func(v bool) {
		s.settingsDraft.Update(func(c domain.Settings) domain.Settings { c.AutoInject = v; return c })
		s.settingsDirty.Set(true)
	})
	watchChange(protectClip.Get, func(v bool) {
		s.settingsDraft.Update(func(c domain.Settings) domain.Settings { c.ProtectClipboard = v; return c })
		s.settingsDirty.Set(true)
	})
	watchChange(saveHist.Get, func(v bool) {
		s.settingsDraft.Update(func(c domain.Settings) domain.Settings { c.History.Enabled = v; return c })
		s.settingsDirty.Set(true)
	})
	watchChange(histDays.Get, func(v string) {
		n, _ := strconv.Atoi(strings.TrimSpace(v))
		s.settingsDraft.Update(func(c domain.Settings) domain.Settings { c.History.MaxAgeDays = max(0, n); return c })
		s.settingsDirty.Set(true)
	})
	watchChange(histEntries.Get, func(v string) {
		n, _ := strconv.Atoi(strings.TrimSpace(v))
		s.settingsDraft.Update(func(c domain.Settings) domain.Settings { c.History.MaxEntries = max(0, n); return c })
		s.settingsDirty.Set(true)
	})

	// Default scene selector
	sceneOptions := mygoui.NewMemoFunc(func() []string {
		list := s.scenes.Get()
		out := make([]string, 0, len(list))
		for _, sc := range list {
			out = append(out, sceneDisplayName(s.tr, lang, sc))
		}
		return out
	}, nil)
	sceneNameForID := func(id string) string {
		for _, sc := range s.scenes.Peek() {
			if sc.ID == id {
				return sceneDisplayName(s.tr, lang, sc)
			}
		}
		return id
	}
	sceneSelected := mygoui.NewSignal(sceneNameForID(draft.DefaultSceneID))
	watchChange(sceneSelected.Get, func(name string) {
		for _, sc := range s.scenes.Peek() {
			if sceneDisplayName(s.tr, lang, sc) == name {
				s.settingsDraft.Update(func(c domain.Settings) domain.Settings { c.DefaultSceneID = sc.ID; return c })
				s.settingsDirty.Set(true)
				break
			}
		}
	})

	// Output method selector
	outMethods := []domain.OutputMethod{
		domain.OutputAuto,
		domain.OutputKeyboard,
		domain.OutputClipboardPaste,
		domain.OutputClipboardOnly,
	}
	outLabels := make([]string, len(outMethods))
	for i, m := range outMethods {
		outLabels[i] = outputMethodLabel(s.tr, lang, m)
	}
	outSelected := mygoui.NewSignal(outputMethodLabel(s.tr, lang, draft.OutputMethod))
	watchChange(outSelected.Get, func(lbl string) {
		for i, l := range outLabels {
			if l == lbl {
				s.settingsDraft.Update(func(c domain.Settings) domain.Settings { c.OutputMethod = outMethods[i]; return c })
				s.settingsDirty.Set(true)
				break
			}
		}
	})

	// LLM Provider preset selector
	llmPresets := llmProviderPresets(lang)
	llmPresetLabels := make([]string, len(llmPresets))
	for i, p := range llmPresets {
		llmPresetLabels[i] = p.Label
	}
	llmPresetSel := mygoui.NewSignal(detectLLMPresetLabel(draft.LLM.BaseURL, lang))
	watchChange(llmPresetSel.Get, func(lbl string) {
		for _, p := range llmPresets {
			if p.Label == lbl {
				if p.BaseURL != "" {
					llmBaseURL.Set(p.BaseURL)
				}
				if p.Model != "" && strings.TrimSpace(llmModel.Peek()) == "" {
					llmModel.Set(p.Model)
				}
				s.settingsDraft.Update(func(c domain.Settings) domain.Settings {
					c.LLM.Provider = p.ID
					return c
				})
				s.settingsDirty.Set(true)
				break
			}
		}
	})

	// Translation language dropdown
	transOpts := translationLanguageOptions(lang)
	curTrans := strings.TrimSpace(draft.TranslationLanguage)
	if curTrans == "" {
		if lang == domain.LanguageChinese {
			curTrans = "en"
		} else {
			curTrans = "zh-Hans"
		}
	}
	transSel := mygoui.NewSignal(labelForOption(transOpts, curTrans))
	watchChange(transSel.Get, func(lbl string) {
		if val, ok := valueForOption(transOpts, lbl); ok {
			transLang.Set(val)
		}
	})

	// History retention dropdowns
	daysOpts := historyRetentionDaysOptions(lang)
	daysSel := mygoui.NewSignal(labelForOption(daysOpts, strconv.Itoa(draft.History.MaxAgeDays)))
	watchChange(daysSel.Get, func(lbl string) {
		if val, ok := valueForOption(daysOpts, lbl); ok {
			histDays.Set(val)
		}
	})
	entriesOpts := historyMaxEntriesOptions(lang)
	entriesSel := mygoui.NewSignal(labelForOption(entriesOpts, strconv.Itoa(draft.History.MaxEntries)))
	watchChange(entriesSel.Get, func(lbl string) {
		if val, ok := valueForOption(entriesOpts, lbl); ok {
			histEntries.Set(val)
		}
	})

	// Prominent AI Polish Toggle Hero Card
	icons := getIcons()
	mygoui.Column().Style(cardStyle, style.Gap(12)).Children(func() {
		mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Justify(style.SpaceBetween), style.Gap(10)).Children(func() {
			mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(8)).Children(func() {
				mygoui.Box().Style(
					style.Width(30),
					style.Height(30),
					style.Radius(9),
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
					mygoui.Icon(icons.sparkle).Style(style.Width(16), style.Height(16))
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
		})

		settingSwitchRow(t(s.tr, lang, "settings.enableAiPolish"), t(s.tr, lang, "settings.enableAiPolishDesc"), autoPolish)

		// Highlighted Space-to-skip callout strip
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
			mygoui.Box().Style(
				style.Padding(2, 7),
				style.Radius(5),
				style.Background(style.Palette.Surface),
				style.BorderWidth(1),
				style.BorderColor(style.Palette.Border),
				style.NoShrink(true),
			).Children(func() {
				mygoui.Text("Space").Style(style.FontSize(11), style.FontWeight(style.Semibold), style.NoWrap(true))
			})
			mygoui.Text(t(s.tr, lang, "settings.aiPolishSkipTip")).Style(style.FontSize(12), style.Grow(1), style.Width(0))
		})

		mygoui.Divider()

		mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Justify(style.SpaceBetween), style.Gap(10)).Children(func() {
			mygoui.Text(t(s.tr, lang, "settings.provider")).Style(smallLabelStyle)
			mygoui.Select(llmPresetSel, llmPresetLabels).Label("LLM " + t(s.tr, lang, "settings.provider"))
		})

		mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(10)).Children(func() {
			mygoui.Text(t(s.tr, lang, "settings.baseUrl")).Style(smallLabelStyle, style.Width(110))
			mygoui.TextInput(llmBaseURL).Placeholder("https://api.openai.com/v1").Label("LLM " + t(s.tr, lang, "settings.baseUrl")).Style(style.Grow(1))
		})

		mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(10)).Children(func() {
			mygoui.Text(t(s.tr, lang, "settings.model")).Style(smallLabelStyle, style.Width(110))
			mygoui.TextInput(llmModel).Placeholder(t(s.tr, lang, "settings.llmModelPlaceholder")).Label("LLM " + t(s.tr, lang, "settings.model")).Style(style.Grow(1))
			mygoui.Button(t(s.tr, lang, "settings.fetchModels")).OnClick(func() {
				if s.ctrl == nil {
					return
				}
				cfg := s.settingsDraft.Peek().LLM
				if cfg.CredentialKey == "" && hasLLMKey.Peek() {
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

		mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(8)).Children(func() {
			mygoui.Text(t(s.tr, lang, "settings.apiKey")).Style(smallLabelStyle, style.Width(110))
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

		mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(10)).Children(func() {
			mygoui.Button(t(s.tr, lang, "onboarding.llm.testButton")).OnClick(func() {
				if s.ctrl == nil {
					return
				}
				cfg := s.settingsDraft.Peek().LLM
				if cfg.CredentialKey == "" && hasLLMKey.Peek() {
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
			mygoui.Show(hasLLMKey, func() {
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

		mygoui.Divider()

		mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Justify(style.SpaceBetween)).Children(func() {
			mygoui.Text(t(s.tr, lang, "settings.defaultScene")).Style(smallLabelStyle)
			mygoui.Select(sceneSelected, sceneOptions).Label(t(s.tr, lang, "settings.defaultScene"))
		})

		mygoui.Column().Style(style.Gap(4)).Children(func() {
			mygoui.Text(t(s.tr, lang, "settings.customPolishInstructions")).Style(smallLabelStyle)
			mygoui.TextArea(polishInstr).Placeholder(t(s.tr, lang, "settings.customPolishInstructionsPlaceholder")).Label(t(s.tr, lang, "settings.customPolishInstructions")).Style(style.Height(72))
		})

		mygoui.Divider()
		settingSwitchRow(t(s.tr, lang, "settings.contextAdaptation"), t(s.tr, lang, "settings.contextAdaptationHint"), ctxAdapt)
		mygoui.Divider()
		settingSwitchRow(t(s.tr, lang, "settings.selectedTextContext"), t(s.tr, lang, "settings.selectedTextContextDesc"), useSelected)
		mygoui.Divider()

		mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Justify(style.SpaceBetween)).Children(func() {
			mygoui.Text(t(s.tr, lang, "settings.targetLanguage")).Style(smallLabelStyle)
			mygoui.Select(transSel, optionLabels(transOpts)).Label(t(s.tr, lang, "settings.targetLanguage"))
		})
	})

	// Output & History Retention Card
	mygoui.Column().Style(cardStyle, style.Gap(12)).Children(func() {
		mygoui.Text(t(s.tr, lang, "settings.outputMode")).Style(sectionTitleStyle)
		settingSwitchRow(t(s.tr, lang, "settings.autoInject"), "", autoInject)
		mygoui.Divider()

		mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Justify(style.SpaceBetween)).Children(func() {
			mygoui.Text(t(s.tr, lang, "settings.insertionStrategy")).Style(smallLabelStyle)
			mygoui.Select(outSelected, outLabels).Label(t(s.tr, lang, "settings.insertionStrategy"))
		})
		mygoui.Divider()
		settingSwitchRow(t(s.tr, lang, "settings.restoreClipboardAfterPaste"), t(s.tr, lang, "settings.restoreClipboardTextOnlyHint"), protectClip)
		mygoui.Divider()

		mygoui.Text(t(s.tr, lang, "settings.historyPrivacy")).Style(sectionTitleStyle)
		settingSwitchRow(t(s.tr, lang, "settings.saveHistory"), t(s.tr, lang, "settings.historyPrivacyHint"), saveHist)
		mygoui.Row().Style(style.Direction(style.Horizontal), style.Gap(12)).Children(func() {
			mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Justify(style.SpaceBetween), style.Grow(1), style.Width(0)).Children(func() {
				mygoui.Text(t(s.tr, lang, "settings.historyRetentionDays")).Style(smallLabelStyle)
				mygoui.Select(daysSel, optionLabels(daysOpts)).Label(t(s.tr, lang, "settings.historyRetentionDays"))
			})
			mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Justify(style.SpaceBetween), style.Grow(1), style.Width(0)).Children(func() {
				mygoui.Text(t(s.tr, lang, "settings.historyMaxEntries")).Style(smallLabelStyle)
				mygoui.Select(entriesSel, optionLabels(entriesOpts)).Label(t(s.tr, lang, "settings.historyMaxEntries"))
			})
		})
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
		renderPermissionList(s, lang)
	})
}

func renderPermissionList(s *appState, lang domain.Language) {
	perms := []domain.Permission{
		domain.PermissionMicrophone,
		domain.PermissionAccessibility,
		domain.PermissionInputMonitoring,
		domain.PermissionSpeechRecognition,
	}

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
					Label("Toggle language " + item.Value).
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
