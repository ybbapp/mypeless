package ui

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/style"
	mygoui "github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/domain"
)

func providerHasCapability(p domain.ProviderProfile, capName string) bool {
	return slices.Contains(p.Capabilities, capName)
}

func providerCredentialKey(p domain.ProviderProfile) string {
	if k := strings.TrimSpace(p.CredentialKey); k != "" {
		return k
	}
	if id := strings.TrimSpace(p.ID); id != "" {
		return "provider." + id + ".api_key"
	}
	return "provider.custom.api_key"
}

func providerUsageLabels(s *appState, lang domain.Language, p domain.ProviderProfile) []string {
	cfg := s.settingsDraft.Peek()
	var used []string
	if cfg.STT.ProviderID != "" && cfg.STT.ProviderID == p.ID {
		used = append(used, t(s.tr, lang, "settings.providers.inUseSpeech"))
	}
	if cfg.AutoPolish && cfg.LLM.ProviderID != "" && cfg.LLM.ProviderID == p.ID {
		used = append(used, t(s.tr, lang, "settings.providers.inUsePolish"))
	}
	for _, fb := range cfg.LLM.Fallbacks {
		if fb.ProviderID != "" && fb.ProviderID == p.ID {
			used = append(used, t(s.tr, lang, "settings.providers.inUseFallback"))
			break
		}
	}
	return used
}

func generateUniqueProviderID(baseID string, existing []domain.ProviderProfile) string {
	clean := strings.ToLower(strings.TrimSpace(baseID))
	var b strings.Builder
	for _, r := range clean {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_':
			b.WriteRune(r)
		case r == ' ':
			b.WriteByte('-')
		}
	}
	slug := strings.Trim(b.String(), "-_")
	if slug == "" {
		slug = "custom"
	}
	used := make(map[string]bool, len(existing))
	for _, p := range existing {
		used[strings.ToLower(strings.TrimSpace(p.ID))] = true
	}
	if !used[slug] {
		return slug
	}
	for i := 2; i < 100; i++ {
		cand := fmt.Sprintf("%s-%d", slug, i)
		if !used[cand] {
			return cand
		}
	}
	return fmt.Sprintf("%s-%d", slug, time.Now().Unix()%10000)
}

func renderConfigProvidersTab(s *appState, lang domain.Language) {
	mygoui.Column().Style(style.Width(style.Fill), style.Gap(14)).Children(func() {
		// Top header bar
		hRow(func() {
			mygoui.Column().Style(style.Grow(1), style.Width(0), style.Gap(3)).Children(func() {
				mygoui.Text(t(s.tr, lang, "settings.providers.title")).Style(sectionTitleStyle)
				mygoui.Text(t(s.tr, lang, "settings.providers.subtitle")).Style(mutedTextStyle, style.Width(style.Fill))
			})
			mygoui.PrimaryButton(t(s.tr, lang, "settings.providers.add")).
				Label(t(s.tr, lang, "settings.providers.add")).
				Style(style.NoShrink(true)).
				OnClick(func() { s.openAddProviderDialog("") })
		}, style.Justify(style.SpaceBetween), style.Wrap(true))

		mygoui.DynamicOn(func() string {
			providers := s.listProviders()
			var b strings.Builder
			fmt.Fprintf(&b, "%d|%s|", s.providersRev.Get(), s.expandProviderID.Get())
			for _, p := range providers {
				fmt.Fprintf(&b, "%s:%s:%t:%s:%s:%s;", p.ID, p.Name, p.Enabled, p.BaseURL, p.DefaultLLMModel, p.DefaultSTTModel)
			}
			return b.String()
		}, func(_ string) {
			providers := s.peekProviders()
			if len(providers) == 0 {
				renderProvidersEmptyCard(s, lang)
				return
			}
			mygoui.Column().Style(style.Width(style.Fill), style.Gap(10)).Children(func() {
				for _, prof := range providers {
					renderProviderItemCard(s, lang, prof)
				}
			})
		})
	})
}

func renderProvidersEmptyCard(s *appState, lang domain.Language) {
	mygoui.Column().Style(
		cardStyle,
		style.Width(style.Fill),
		style.Padding(28, 24),
		style.Align(style.Center),
		style.Gap(10),
	).Children(func() {
		mygoui.Text(t(s.tr, lang, "settings.providers.emptyTitle")).Style(sectionTitleStyle)
		mygoui.Text(t(s.tr, lang, "settings.providers.emptyHint")).Style(mutedTextStyle, style.Width(style.Fill), style.TextAlign(style.Center))
		hRow(func() {
			mygoui.Button("OpenAI").OnClick(func() { s.openAddProviderDialog("openai") })
			mygoui.Button("DeepSeek").OnClick(func() { s.openAddProviderDialog("deepseek") })
			mygoui.Button(t(s.tr, lang, "settings.providers.userPluginTag")).
				Label(trBi(lang, "Custom Compatible", "自定义兼容接口")).
				OnClick(func() { s.openAddProviderDialog("custom") })
		}, style.Justify(style.Center), style.Wrap(true))
	})
}

func renderProviderItemCard(s *appState, lang domain.Language, prof domain.ProviderProfile) {
	icons := getIcons()
	expanded := mygoui.NewSignal(s.expandProviderID.Peek() == prof.ID)
	confirmDelete := mygoui.NewSignal(false)

	nameSig := mygoui.NewSignal(prof.Name)
	baseURLSig := mygoui.NewSignal(prof.BaseURL)
	enabledSig := mygoui.NewSignal(prof.Enabled)
	capLLMSig := mygoui.NewSignal(providerHasCapability(prof, "llm"))
	capSTTSig := mygoui.NewSignal(providerHasCapability(prof, "stt"))
	defLLMSig := mygoui.NewSignal(prof.DefaultLLMModel)
	defSTTSig := mygoui.NewSignal(prof.DefaultSTTModel)

	keyInput := mygoui.NewSignal("")
	hasKey := mygoui.NewSignal(false)
	editingKey := mygoui.NewSignal(false)

	testMsg := mygoui.NewSignal("")
	testOk := mygoui.NewSignal(false)
	testingSig := mygoui.NewSignal(false)
	savingSig := mygoui.NewSignal(false)

	fetchedModels := mygoui.NewSignalFunc([]string(nil), nil)
	modelFilter := mygoui.NewSignal("")
	showAllModels := mygoui.NewSignal(false)

	credKey := providerCredentialKey(prof)
	if s.ctrl != nil {
		s.runAsync(func() {
			ok, err := s.ctrl.HasCredential(s.ctx, credKey)
			s.post(func() { hasKey.Set(err == nil && ok) })
		})
	}

	usage := providerUsageLabels(s, lang, prof)

	runTest := func() {
		if s.ctrl == nil || testingSig.Peek() {
			return
		}
		capName := "llm"
		if !providerHasCapability(prof, "llm") && providerHasCapability(prof, "stt") {
			capName = "stt"
		}
		testingSig.Set(true)
		testOk.Set(false)
		testMsg.Set(t(s.tr, lang, "settings.providers.testing"))
		s.runAsync(func() {
			ctx, cancel := context.WithTimeout(s.ctx, 15*time.Second)
			defer cancel()
			err := s.ctrl.TestProvider(ctx, prof.ID, capName)
			s.post(func() {
				testingSig.Set(false)
				if err != nil {
					testOk.Set(false)
					testMsg.Set(t(s.tr, lang, "settings.providers.testFailed", err.Error()))
				} else {
					testOk.Set(true)
					testMsg.Set(t(s.tr, lang, "settings.providers.testOk"))
				}
			})
		})
	}

	saveProfile := func() {
		if s.ctrl == nil || savingSig.Peek() {
			return
		}
		next := prof
		next.Name = strings.TrimSpace(nameSig.Peek())
		next.BaseURL = strings.TrimSpace(baseURLSig.Peek())
		next.Enabled = enabledSig.Peek()
		next.DefaultLLMModel = strings.TrimSpace(defLLMSig.Peek())
		next.DefaultSTTModel = strings.TrimSpace(defSTTSig.Peek())
		next.CredentialKey = credKey
		if prof.Protocol == domain.ProtocolOpenAICompatible {
			var caps []string
			if capLLMSig.Peek() {
				caps = append(caps, "llm")
			}
			if capSTTSig.Peek() {
				caps = append(caps, "stt")
			}
			next.Capabilities = caps
		}
		if err := next.Validate(); err != nil {
			s.toastError(t(s.tr, lang, "settings.providers.invalidForm"))
			return
		}
		savingSig.Set(true)
		s.runAsync(func() {
			err := s.ctrl.UpsertProvider(s.ctx, next)
			s.post(func() {
				savingSig.Set(false)
				if err != nil {
					s.toastError(s.saveFailedMessage(err))
					return
				}
				s.providersRev.Set(s.providersRev.Peek() + 1)
				s.refreshDepGaps()
				s.toast(t(s.tr, lang, "settings.providers.saved"))
			})
		})
	}

	deleteProfile := func() {
		if s.ctrl == nil {
			return
		}
		confirmDelete.Set(false)
		s.runAsync(func() {
			err := s.ctrl.DeleteProvider(s.ctx, prof.ID)
			s.post(func() {
				if err != nil {
					s.toastError(s.saveFailedMessage(err))
					return
				}
				if s.expandProviderID.Peek() == prof.ID {
					s.expandProviderID.Set("")
				}
				s.providersRev.Set(s.providersRev.Peek() + 1)
				s.refreshDepGaps()
				s.toast(t(s.tr, lang, "settings.providers.deleted", prof.Name))
			})
		})
	}

	mygoui.Column().Style(cardStyle, style.Width(style.Fill), style.Gap(10)).Children(func() {
		// Collapsed / Header row (~60px)
		hRow(func() {
			mygoui.Column().Style(style.Grow(1), style.Width(0), style.Gap(4), style.Cursor(style.CursorPointer)).
				Label(prof.Name).
				OnClick(func() {
					next := !expanded.Peek()
					expanded.Set(next)
					if next {
						s.expandProviderID.Set(prof.ID)
					} else if s.expandProviderID.Peek() == prof.ID {
						s.expandProviderID.Set("")
					}
				}).
				Children(func() {
					hRow(func() {
						mygoui.Text(prof.Name).Style(style.FontSize(14), style.FontWeight(style.Semibold), style.SingleLine(true), style.MaxLines(1), style.Ellipsis("…"))
						if providerHasCapability(prof, "llm") {
							statusBadge(t(s.tr, lang, "settings.providers.capLLM"), toneInfo)
						}
						if providerHasCapability(prof, "stt") {
							statusBadge(t(s.tr, lang, "settings.providers.capSTT"), toneSuccess)
						}
						if !prof.Enabled {
							statusBadge(t(s.tr, lang, "settings.providers.disabled"), toneNeutral)
						} else {
							reactiveStatusBadge(func() string {
								if hasKey.Get() {
									return t(s.tr, lang, "settings.providers.keySaved")
								}
								if !prof.RequiresAPIKey {
									return t(s.tr, lang, "settings.providers.keyOptional")
								}
								return t(s.tr, lang, "settings.providers.keyMissing")
							}, func() badgeTone {
								if hasKey.Get() {
									return toneSuccess
								}
								if !prof.RequiresAPIKey {
									return toneNeutral
								}
								return toneWarning
							})
						}
					}, style.Gap(6), style.Wrap(true))

					var meta []string
					if host := providerShortHost(prof.BaseURL); host != "" {
						meta = append(meta, host)
					}
					if prof.DefaultLLMModel != "" {
						meta = append(meta, prof.DefaultLLMModel)
					} else if prof.DefaultSTTModel != "" {
						meta = append(meta, prof.DefaultSTTModel)
					}
					if len(usage) > 0 {
						meta = append(meta, t(s.tr, lang, "settings.providers.inUse", strings.Join(usage, " · ")))
					}
					mygoui.Text(strings.Join(meta, " · ")).Style(
						mutedTextStyle,
						style.Width(style.Fill),
						style.SingleLine(true),
						style.MaxLines(1),
						style.Ellipsis("…"),
					)
				})

			hRow(func() {
				mygoui.Show(func() bool { return !expanded.Get() }, func() {
					mygoui.Button(t(s.tr, lang, "settings.providers.test")).
						Label(t(s.tr, lang, "settings.providers.test") + " " + prof.Name).
						Disabled(testingSig.Get).
						OnClick(runTest)
				})
				mygoui.Button(func() string {
					if expanded.Get() {
						return t(s.tr, lang, "common.collapse")
					}
					return t(s.tr, lang, "common.edit")
				}).
					Label(t(s.tr, lang, "common.edit") + " " + prof.Name).
					OnClick(func() {
						next := !expanded.Peek()
						expanded.Set(next)
						if next {
							s.expandProviderID.Set(prof.ID)
						} else if s.expandProviderID.Peek() == prof.ID {
							s.expandProviderID.Set("")
						}
					})
				mygoui.ButtonBase().
					Label(t(s.tr, lang, "common.delete")+" "+prof.Name).
					Style(
						quietDangerButtonStyle,
						style.Width(28),
						style.Height(28),
						style.Radius(7),
						style.BorderWidth(1),
						style.Align(style.Center),
						style.Justify(style.Center),
						style.Cursor(style.CursorPointer),
						style.NoShrink(true),
					).
					OnClick(func() { confirmDelete.Set(true) }).
					Children(func() {
						mygoui.Icon(icons.trash).Style(style.Width(13), style.Height(13))
					})
			}, style.Gap(6), style.NoShrink(true))
		}, style.Justify(style.SpaceBetween))

		mygoui.Show(func() bool { return !expanded.Get() && testMsg.Get() != "" }, func() {
			hRow(func() {
				reactiveStatusBadge(testMsg.Get, func() badgeTone {
					if testOk.Get() {
						return toneSuccess
					}
					if testingSig.Get() {
						return toneInfo
					}
					return toneDanger
				})
			})
		})

		// Expanded edit form
		mygoui.Show(expanded, func() {
			mygoui.Divider()
			mygoui.Column().Style(style.Width(style.Fill), style.Gap(10)).Children(func() {
				// Name
				hRow(func() {
					mygoui.Text(t(s.tr, lang, "settings.providers.name")).Style(smallLabelStyle, style.Width(96), style.NoShrink(true))
					mygoui.TextInput(nameSig).
						Placeholder(t(s.tr, lang, "settings.providers.namePlaceholder")).
						Label(t(s.tr, lang, "settings.providers.name")+" "+prof.ID).
						Style(style.Grow(1), style.Width(0))
				})

				// Base URL
				hRow(func() {
					mygoui.Text(t(s.tr, lang, "settings.providers.baseUrl")).Style(smallLabelStyle, style.Width(96), style.NoShrink(true))
					mygoui.TextInput(baseURLSig).
						Placeholder("https://api.example.com/v1").
						Label(t(s.tr, lang, "settings.providers.baseUrl")+" "+prof.ID).
						Style(style.Grow(1), style.Width(0))
				})

				// API Key (Keychain)
				hRow(func() {
					mygoui.Text(t(s.tr, lang, "settings.providers.apiKey")).Style(smallLabelStyle, style.Width(96), style.NoShrink(true))
					mygoui.Column().Style(style.Grow(1), style.Width(0), style.Gap(6)).Children(func() {
						mygoui.Show(func() bool { return hasKey.Get() && !editingKey.Get() }, func() {
							hRow(func() {
								statusBadge(t(s.tr, lang, "settings.providers.keyInKeychain"), toneSuccess)
								mygoui.Button(t(s.tr, lang, "settings.providers.changeKey")).
									Label(t(s.tr, lang, "settings.providers.changeKey") + " " + prof.ID).
									OnClick(func() { editingKey.Set(true) })
								mygoui.Button(t(s.tr, lang, "settings.providers.removeKey")).
									Label(t(s.tr, lang, "settings.providers.removeKey") + " " + prof.ID).
									Style(quietDangerButtonStyle).
									OnClick(func() {
										if s.ctrl == nil {
											return
										}
										s.runAsync(func() {
											if err := s.ctrl.DeleteCredential(s.ctx, credKey); err == nil {
												s.post(func() {
													hasKey.Set(false)
													editingKey.Set(false)
													s.refreshDepGaps()
												})
											}
										})
									})
							}, style.Wrap(true))
						}, func() {
							hRow(func() {
								ph := t(s.tr, lang, "settings.enterApiKey")
								if !prof.RequiresAPIKey {
									ph = t(s.tr, lang, "settings.providers.apiKeyOptionalPlaceholder")
								}
								mygoui.TextInput(keyInput).
									Password(true).
									Placeholder(ph).
									Label(t(s.tr, lang, "settings.providers.apiKey")+" "+prof.ID).
									Style(style.Grow(1), style.Width(0))
								mygoui.Button(t(s.tr, lang, "settings.providers.saveKey")).
									Label(t(s.tr, lang, "settings.providers.saveKey") + " " + prof.ID).
									Style(style.NoShrink(true)).
									OnClick(func() {
										val := strings.TrimSpace(keyInput.Peek())
										if val == "" || s.ctrl == nil {
											return
										}
										s.runAsync(func() {
											err := s.ctrl.SetCredential(s.ctx, credKey, []byte(val))
											s.post(func() {
												if err != nil {
													s.toastError(t(s.tr, lang, "settings.credentialSaveFailed", err.Error()))
													return
												}
												keyInput.Set("")
												hasKey.Set(true)
												editingKey.Set(false)
												s.refreshDepGaps()
												s.toast(t(s.tr, lang, "settings.credentialSaved"))
											})
										})
									})
							})
						})
					})
				})

				// Capabilities & Enabled
				if prof.Protocol == domain.ProtocolOpenAICompatible {
					hRow(func() {
						mygoui.Text(t(s.tr, lang, "settings.providers.capabilities")).Style(smallLabelStyle, style.Width(96), style.NoShrink(true))
						hRow(func() {
							mygoui.Switch(capSTTSig, t(s.tr, lang, "settings.providers.capSTT")).Label(t(s.tr, lang, "settings.providers.capSTT") + " " + prof.ID)
							mygoui.Switch(capLLMSig, t(s.tr, lang, "settings.providers.capLLM")).Label(t(s.tr, lang, "settings.providers.capLLM") + " " + prof.ID)
						}, style.Gap(16), style.Wrap(true))
					})
				}

				hRow(func() {
					mygoui.Text(t(s.tr, lang, "settings.providers.enabled")).Style(smallLabelStyle, style.Width(96), style.NoShrink(true))
					mygoui.Switch(enabledSig, "").Label(t(s.tr, lang, "settings.providers.enabled") + " " + prof.ID)
				})

				// Default models
				mygoui.Show(capLLMSig, func() {
					hRow(func() {
						mygoui.Text(t(s.tr, lang, "settings.providers.defaultLLMModel")).Style(smallLabelStyle, style.Width(96), style.NoShrink(true))
						mygoui.TextInput(defLLMSig).
							Placeholder("gpt-4o-mini").
							Label(t(s.tr, lang, "settings.providers.defaultLLMModel")+" "+prof.ID).
							Style(style.Grow(1), style.Width(0))
						mygoui.Button(t(s.tr, lang, "settings.providers.fetchModels")).
							Label(t(s.tr, lang, "settings.providers.fetchModels") + " " + prof.ID).
							Style(style.NoShrink(true)).
							OnClick(func() {
								if s.ctrl == nil {
									return
								}
								cfg := domain.LLMConfig{
									ProviderID:    prof.ID,
									Provider:      string(prof.Protocol),
									BaseURL:       strings.TrimSpace(baseURLSig.Peek()),
									CredentialKey: credKey,
								}
								s.runAsync(func() {
									models, err := s.ctrl.ListLLMModels(context.Background(), cfg)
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
				})

				mygoui.Show(capSTTSig, func() {
					hRow(func() {
						mygoui.Text(t(s.tr, lang, "settings.providers.defaultSTTModel")).Style(smallLabelStyle, style.Width(96), style.NoShrink(true))
						mygoui.TextInput(defSTTSig).
							Placeholder("whisper-1").
							Label(t(s.tr, lang, "settings.providers.defaultSTTModel")+" "+prof.ID).
							Style(style.Grow(1), style.Width(0))
					})
				})

				// Fetched model chips (with filter / collapse when > 12)
				mygoui.Show(func() bool { return len(fetchedModels.Get()) > 0 }, func() {
					mygoui.Column().Style(subtleCardStyle, style.Width(style.Fill), style.Gap(8)).Children(func() {
						mygoui.Show(func() bool { return len(fetchedModels.Get()) > 12 }, func() {
							mygoui.SearchField(modelFilter).
								Placeholder(t(s.tr, lang, "settings.providers.searchModels")).
								Style(style.Width(style.Fill))
						})
						mygoui.DynamicOn(func() string {
							return fmt.Sprintf("%d|%s|%t", len(fetchedModels.Get()), modelFilter.Get(), showAllModels.Get())
						}, func(_ string) {
							all := fetchedModels.Peek()
							q := strings.ToLower(strings.TrimSpace(modelFilter.Peek()))
							var filtered []string
							for _, m := range all {
								if q == "" || strings.Contains(strings.ToLower(m), q) {
									filtered = append(filtered, m)
								}
							}
							limit := len(filtered)
							if !showAllModels.Peek() && limit > 12 {
								limit = 12
							}
							mygoui.Row().Style(style.Direction(style.Horizontal), style.Wrap(true), style.Gap(6), style.Width(style.Fill)).Children(func() {
								for _, m := range filtered[:limit] {
									modelName := m
									mygoui.Button(modelName).Style(style.Padding(3, 10)).OnClick(func() {
										defLLMSig.Set(modelName)
									})
								}
							})
							if len(filtered) > 12 {
								mygoui.Button(func() string {
									if showAllModels.Get() {
										return t(s.tr, lang, "settings.providers.hideExtraModels")
									}
									return t(s.tr, lang, "settings.providers.showAllModels", len(filtered))
								}).Style(style.Padding(3, 10)).OnClick(func() {
									showAllModels.Set(!showAllModels.Peek())
								})
							}
						})
					})
				})

				// Bottom action row: Test + result badge + Save
				hRow(func() {
					hRow(func() {
						mygoui.Button(t(s.tr, lang, "settings.providers.testConnection")).
							Label(t(s.tr, lang, "settings.providers.testConnection") + " " + prof.ID).
							Disabled(testingSig.Get).
							OnClick(runTest)
						mygoui.Show(func() bool { return testMsg.Get() != "" }, func() {
							reactiveStatusBadge(testMsg.Get, func() badgeTone {
								if testOk.Get() {
									return toneSuccess
								}
								if testingSig.Get() {
									return toneInfo
								}
								return toneDanger
							})
						})
					}, style.Wrap(true), style.Grow(1), style.Width(0))

					mygoui.PrimaryButton(t(s.tr, lang, "common.save")).
						Label(t(s.tr, lang, "common.save") + " " + prof.ID).
						Disabled(savingSig.Get).
						Style(style.NoShrink(true)).
						OnClick(saveProfile)
				}, style.Justify(style.SpaceBetween), style.Wrap(true))
			})
		})

		// Delete confirmation dialog
		delBody := t(s.tr, lang, "settings.providers.deleteConfirmBody")
		if len(usage) > 0 {
			delBody = t(s.tr, lang, "settings.providers.deleteConfirmInUse", strings.Join(usage, " · "))
		}
		mygoui.AlertDialog(
			confirmDelete,
			t(s.tr, lang, "settings.providers.deleteConfirmTitle", prof.Name),
			delBody,
			mygoui.AlertButton{Label: t(s.tr, lang, "common.cancel")},
			mygoui.AlertButton{Label: t(s.tr, lang, "common.delete"), Destructive: true, OnClick: deleteProfile},
		)
	})
}

// renderAddProviderDialog renders the reusable "+ Add Provider" dialog used by
// both Config Center Tab 2 and Onboarding Step 1.
func renderAddProviderDialog(s *appState, lang domain.Language) {
	selectedTpl := mygoui.NewSignal((*domain.ProviderPluginManifest)(nil))
	nameSig := mygoui.NewSignal("")
	baseURLSig := mygoui.NewSignal("")
	apiKeySig := mygoui.NewSignal("")
	capLLMSig := mygoui.NewSignal(true)
	capSTTSig := mygoui.NewSignal(false)
	defLLMSig := mygoui.NewSignal("")
	defSTTSig := mygoui.NewSignal("")
	errMsg := mygoui.NewSignal("")
	busySig := mygoui.NewSignal(false)

	applyTemplate := func(m domain.ProviderPluginManifest) {
		cp := m
		selectedTpl.Set(&cp)
		nameSig.Set(m.Name)
		baseURLSig.Set(m.BaseURL)
		apiKeySig.Set("")
		capLLMSig.Set(slices.Contains(m.Capabilities, "llm"))
		capSTTSig.Set(slices.Contains(m.Capabilities, "stt"))
		defLLMSig.Set(m.DefaultLLMModel)
		defSTTSig.Set(m.DefaultSTTModel)
		errMsg.Set("")
	}

	watchChange(s.addProviderOpen.Get, func(open bool) {
		if !open {
			selectedTpl.Set(nil)
			errMsg.Set("")
			apiKeySig.Set("")
			busySig.Set(false)
			return
		}
		presetID := strings.TrimSpace(s.addProviderPresetID.Peek())
		if presetID != "" {
			plugins, _ := s.providerPlugins()
			for _, m := range plugins {
				if strings.EqualFold(m.ID, presetID) {
					applyTemplate(m)
					return
				}
			}
		}
		selectedTpl.Set(nil)
		errMsg.Set("")
	})

	mygoui.Dialog(s.addProviderOpen, func(panel mygoui.Element) {
		panel.Style(style.Width(540), style.Padding(22), style.Gap(14))

		// Top header
		hRow(func() {
			mygoui.Text(t(s.tr, lang, "settings.providers.addTitle")).Style(sectionTitleStyle)
			mygoui.Button(t(s.tr, lang, "common.close")).
				Style(style.Padding(3, 10)).
				OnClick(func() { s.addProviderOpen.Set(false) })
		}, style.Justify(style.SpaceBetween))

		mygoui.DynamicOn(selectedTpl.Get, func(tpl *domain.ProviderPluginManifest) {
			if tpl == nil {
				// Step 1: Template Grid (2 columns)
				plugins, _ := s.providerPlugins()
				mygoui.Text(t(s.tr, lang, "settings.providers.chooseTemplate")).Style(mutedTextStyle, style.Width(style.Fill))
				mygoui.ScrollView().Style(style.Width(style.Fill), style.MaxHeight(320)).Children(func() {
					mygoui.Column().Style(style.Width(style.Fill), style.Gap(8)).Children(func() {
						for i := 0; i < len(plugins); i += 2 {
							left := plugins[i]
							var right *domain.ProviderPluginManifest
							if i+1 < len(plugins) {
								cp := plugins[i+1]
								right = &cp
							}
							mygoui.Row().Style(style.Width(style.Fill), style.Direction(style.Horizontal), style.Gap(8), style.Align(style.Stretch)).Children(func() {
								renderProviderTemplateCell(s, lang, left, func() { applyTemplate(left) })
								if right != nil {
									r := *right
									renderProviderTemplateCell(s, lang, r, func() { applyTemplate(r) })
								} else {
									mygoui.Box().Style(style.Grow(1), style.Width(0))
								}
							})
						}
					})
				})
				return
			}

			// Step 2: Minimal form for chosen template
			m := *tpl
			hRow(func() {
				mygoui.Button(t(s.tr, lang, "settings.providers.changeTemplate")).
					Style(style.Padding(3, 10)).
					OnClick(func() { selectedTpl.Set(nil); errMsg.Set("") })
				if !m.Builtin {
					statusBadge(t(s.tr, lang, "settings.providers.userPluginTag"), toneAccent)
				}
			}, style.Justify(style.SpaceBetween))

			mygoui.Column().Style(style.Width(style.Fill), style.Gap(10)).Children(func() {
				hRow(func() {
					mygoui.Text(t(s.tr, lang, "settings.providers.name")).Style(smallLabelStyle, style.Width(96), style.NoShrink(true))
					mygoui.TextInput(nameSig).
						Placeholder(t(s.tr, lang, "settings.providers.namePlaceholder")).
						Label("Add "+t(s.tr, lang, "settings.providers.name")).
						Style(style.Grow(1), style.Width(0))
				})

				hRow(func() {
					mygoui.Text(t(s.tr, lang, "settings.providers.baseUrl")).Style(smallLabelStyle, style.Width(96), style.NoShrink(true))
					mygoui.TextInput(baseURLSig).
						Placeholder("https://api.example.com/v1").
						Label("Add "+t(s.tr, lang, "settings.providers.baseUrl")).
						Style(style.Grow(1), style.Width(0))
				})

				hRow(func() {
					mygoui.Text(t(s.tr, lang, "settings.providers.apiKey")).Style(smallLabelStyle, style.Width(96), style.NoShrink(true))
					ph := t(s.tr, lang, "settings.enterApiKey")
					if !m.RequiresAPIKey {
						ph = t(s.tr, lang, "settings.providers.apiKeyOptionalPlaceholder")
					}
					mygoui.TextInput(apiKeySig).
						Password(true).
						Placeholder(ph).
						Label("Add "+t(s.tr, lang, "settings.providers.apiKey")).
						Style(style.Grow(1), style.Width(0))
				})

				if m.Protocol == domain.ProtocolOpenAICompatible {
					hRow(func() {
						mygoui.Text(t(s.tr, lang, "settings.providers.capabilities")).Style(smallLabelStyle, style.Width(96), style.NoShrink(true))
						hRow(func() {
							mygoui.Switch(capLLMSig, t(s.tr, lang, "settings.providers.capLLM")).Label("Add " + t(s.tr, lang, "settings.providers.capLLM"))
							mygoui.Switch(capSTTSig, t(s.tr, lang, "settings.providers.capSTT")).Label("Add " + t(s.tr, lang, "settings.providers.capSTT"))
						}, style.Gap(16), style.Wrap(true))
					})
				}

				mygoui.Show(func() bool { return errMsg.Get() != "" }, func() {
					mygoui.Text(errMsg.Get).Style(
						style.FontSize(12),
						style.Width(style.Fill),
						style.Dynamic(func() style.Attr {
							fg, _ := toneColors(mygoui.Current().Theme().Dark, toneDanger)
							return style.TextColor(fg)
						}),
					)
				})
			})

			submit := func(runTest bool) {
				if s.ctrl == nil || busySig.Peek() {
					return
				}
				id := generateUniqueProviderID(m.ID, s.peekProviders())
				prof := m.Profile(id)
				prof.Name = strings.TrimSpace(nameSig.Peek())
				prof.BaseURL = strings.TrimSpace(baseURLSig.Peek())
				prof.DefaultLLMModel = strings.TrimSpace(defLLMSig.Peek())
				prof.DefaultSTTModel = strings.TrimSpace(defSTTSig.Peek())
				prof.CredentialKey = "provider." + id + ".api_key"
				if m.Protocol == domain.ProtocolOpenAICompatible {
					var caps []string
					if capLLMSig.Peek() {
						caps = append(caps, "llm")
					}
					if capSTTSig.Peek() {
						caps = append(caps, "stt")
					}
					prof.Capabilities = caps
				}
				if err := prof.Validate(); err != nil {
					errMsg.Set(t(s.tr, lang, "settings.providers.invalidForm"))
					return
				}
				rawKey := strings.TrimSpace(apiKeySig.Peek())
				busySig.Set(true)
				errMsg.Set("")
				s.runAsync(func() {
					if rawKey != "" {
						if err := s.ctrl.SetCredential(s.ctx, prof.CredentialKey, []byte(rawKey)); err != nil {
							s.post(func() {
								busySig.Set(false)
								errMsg.Set(t(s.tr, lang, "settings.credentialSaveFailed", err.Error()))
							})
							return
						}
					}
					if err := s.ctrl.UpsertProvider(s.ctx, prof); err != nil {
						s.post(func() {
							busySig.Set(false)
							errMsg.Set(s.saveFailedMessage(err))
						})
						return
					}
					if runTest {
						capName := "llm"
						if !providerHasCapability(prof, "llm") && providerHasCapability(prof, "stt") {
							capName = "stt"
						}
						ctx, cancel := context.WithTimeout(s.ctx, 15*time.Second)
						testErr := s.ctrl.TestProvider(ctx, prof.ID, capName)
						cancel()
						if testErr != nil {
							_ = s.ctrl.DeleteProvider(s.ctx, prof.ID)
							s.post(func() {
								busySig.Set(false)
								errMsg.Set(t(s.tr, lang, "settings.providers.testFailed", testErr.Error()))
							})
							return
						}
					}
					s.post(func() {
						busySig.Set(false)
						apiKeySig.Set("")
						s.providersRev.Set(s.providersRev.Peek() + 1)
						s.refreshDepGaps()
						s.addProviderOpen.Set(false)
						s.toast(t(s.tr, lang, "settings.providers.saved"))
					})
				})
			}

			hRow(func() {
				mygoui.Button(t(s.tr, lang, "common.cancel")).
					Disabled(busySig.Get).
					OnClick(func() { s.addProviderOpen.Set(false) })
				mygoui.Box().Style(style.Grow(1))
				mygoui.Button(t(s.tr, lang, "common.save")).
					Label("Save New Provider").
					Disabled(busySig.Get).
					OnClick(func() { submit(false) })
				mygoui.PrimaryButton(t(s.tr, lang, "settings.providers.testAndAdd")).
					Label(t(s.tr, lang, "settings.providers.testAndAdd")).
					Disabled(busySig.Get).
					OnClick(func() { submit(true) })
			}, style.Gap(8), style.Wrap(true))
		})
	})
}

func renderProviderTemplateCell(s *appState, lang domain.Language, m domain.ProviderPluginManifest, onClick func()) {
	hint := providerShortHost(m.BaseURL)
	if hint == "" {
		hint = t(s.tr, lang, "settings.providers.customTemplateDesc")
	}
	mygoui.ButtonBase().
		Label(m.Name).
		OnClick(onClick).
		Style(
			subtleCardStyle,
			style.Direction(style.Vertical),
			style.Align(style.Start),
			style.Justify(style.Start),
			style.Grow(1),
			style.Width(0),
			style.Padding(10, 12),
			style.Gap(5),
			style.Cursor(style.CursorPointer),
			style.Hover(style.Background(style.Palette.SurfaceHover)),
		).
		Children(func() {
			hRow(func() {
				mygoui.Text(m.Name).Style(style.FontSize(13), style.FontWeight(style.Semibold), style.SingleLine(true), style.MaxLines(1), style.Ellipsis("…"))
				if slices.Contains(m.Capabilities, "llm") {
					statusBadge(t(s.tr, lang, "settings.providers.capLLM"), toneInfo)
				}
				if slices.Contains(m.Capabilities, "stt") {
					statusBadge(t(s.tr, lang, "settings.providers.capSTT"), toneSuccess)
				}
				if !m.Builtin {
					statusBadge(t(s.tr, lang, "settings.providers.userPluginTag"), toneAccent)
				}
			}, style.Gap(5), style.Wrap(true))
			mygoui.Text(hint).Style(
				mutedTextStyle,
				style.Width(style.Fill),
				style.SingleLine(true),
				style.MaxLines(1),
				style.Ellipsis("…"),
			)
		})
}
