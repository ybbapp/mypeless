package ui

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/style"
	mygoui "github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/stt"
)

func omlxModelInstalled(status stt.OMLXStatus, modelID string) bool {
	for _, item := range status.AllModels {
		if strings.EqualFold(strings.TrimSpace(item.ID), strings.TrimSpace(modelID)) {
			return true
		}
	}
	return false
}

func omlxDownloadForRepo(status stt.OMLXStatus, repoID string) (stt.OMLXDownloadTask, bool) {
	var best stt.OMLXDownloadTask
	found := false
	for _, task := range status.Downloads {
		if !strings.EqualFold(strings.TrimSpace(task.RepoID), strings.TrimSpace(repoID)) {
			continue
		}
		if !found || isActiveOMLXDownload(task.Status) {
			best = task
			found = true
		}
	}
	return best, found
}

func isActiveOMLXDownload(status string) bool {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "downloading", "pending", "queued", "retrying":
		return true
	default:
		return false
	}
}

func hasAnyActiveOMLXDownload(status stt.OMLXStatus) bool {
	for _, task := range status.Downloads {
		if isActiveOMLXDownload(task.Status) {
			return true
		}
	}
	return false
}

func omlxDownloadsFingerprint(status stt.OMLXStatus) string {
	if len(status.Downloads) == 0 {
		return ""
	}
	var b strings.Builder
	for _, task := range status.Downloads {
		fmt.Fprintf(&b, "%s:%s:%.1f:%d:%s;", task.RepoID, task.Status, task.Progress, task.DownloadedSize, task.Error)
	}
	return b.String()
}

func formatOMLXDownloadDetail(lang domain.Language, task stt.OMLXDownloadTask) string {
	status := strings.ToLower(strings.TrimSpace(task.Status))
	if status == "pending" || status == "queued" {
		return trBi(lang, "Queued for download...", "排队等待下载中...")
	}
	var parts []string
	parts = append(parts, fmt.Sprintf("%.0f%%", task.Progress))
	if task.TotalSize > 0 {
		doneMB := float64(task.DownloadedSize) / (1024 * 1024)
		totalMB := float64(task.TotalSize) / (1024 * 1024)
		parts = append(parts, fmt.Sprintf("%.0f / %.0f MB", doneMB, totalMB))
	}
	if task.SpeedBPS > 1024 {
		parts = append(parts, fmt.Sprintf("%.1f MB/s", task.SpeedBPS/(1024*1024)))
	}
	if task.ETASeconds != nil && *task.ETASeconds > 0 {
		secs := int(*task.ETASeconds)
		if secs >= 60 {
			parts = append(parts, fmt.Sprintf("~%dm%ds", secs/60, secs%60))
		} else {
			parts = append(parts, fmt.Sprintf("~%ds", secs))
		}
	}
	return strings.Join(parts, " · ")
}

func repoForOMLXModel(modelID string) string {
	for _, rec := range stt.OMLXRecommendedModels() {
		if strings.EqualFold(rec.ID, strings.TrimSpace(modelID)) {
			return rec.RepoID
		}
	}
	trimmed := strings.TrimSpace(modelID)
	if trimmed == "" {
		return "mlx-community/Qwen3-ASR-1.7B-4bit"
	}
	if strings.Contains(trimmed, "/") {
		return trimmed
	}
	return "mlx-community/" + trimmed
}

// renderOMLXRecommendationCallout explains honestly why local oMLX is recommended
// alongside Apple Speech (privacy + local Apple Silicon compute + benchmark results)
// and offers a one-click switch.
func renderOMLXRecommendationCallout(s *appState, lang domain.Language, onSwitch func()) {
	detectedRunning := mygoui.NewSignal(false)
	detectedChecked := mygoui.NewSignal(false)
	if s.opts.OMLX != nil {
		s.runAsync(func() {
			st := s.opts.OMLX.Detect(s.ctx, "", "stt.omlx")
			s.post(func() {
				detectedRunning.Set(st.Running)
				detectedChecked.Set(true)
			})
		})
	}

	mygoui.Column().Style(
		style.Padding(10, 12),
		style.Radius(8),
		style.BorderWidth(1),
		style.Dynamic(func() style.Attr {
			tk := TokensFor(mygoui.Current().Theme().Dark)
			return style.Of(style.Background(tk.AccentSoft), style.BorderColor(tk.Accent.Alpha(0.28)))
		}),
		style.Gap(6),
	).Children(func() {
		mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Justify(style.SpaceBetween), style.Gap(8)).Children(func() {
			mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(8)).Children(func() {
				mygoui.Text(t(s.tr, lang, "settings.omlx.recommendTitle")).Style(style.FontSize(13), style.FontWeight(style.Semibold))
				mygoui.Show(func() bool { return detectedChecked.Get() && detectedRunning.Get() }, func() {
					statusBadge(t(s.tr, lang, "settings.omlx.detectedBadge"), toneSuccess)
				})
			})
			mygoui.PrimaryButton(t(s.tr, lang, "settings.omlx.switchButton")).Label(t(s.tr, lang, "settings.omlx.switchButton")).OnClick(onSwitch)
		})
		mygoui.Text(t(s.tr, lang, "settings.omlx.recommendReason")).Style(mutedTextStyle)
	})
}

// renderOMLXPanel renders the full local oMLX detection, automated installer,
// AI-assistant prompt helper, benchmark-backed recommended models, and custom model picker.
func renderOMLXPanel(
	s *appState,
	lang domain.Language,
	sttBaseURLSig *mygoui.Signal[string],
	sttKeyInput *mygoui.Signal[string],
	hasSTTKey *mygoui.Signal[bool],
	sttTestMsg *mygoui.Signal[string],
	sttTestOk *mygoui.Signal[bool],
	checkSTTKey func(domain.STTProvider, string),
	compact bool,
) {
	initStatus := stt.OMLXStatus{SupportedPlatform: true}
	statusSig := mygoui.NewSignal(&initStatus)
	getStatus := func() stt.OMLXStatus {
		if ptr := statusSig.Get(); ptr != nil {
			return *ptr
		}
		return stt.OMLXStatus{}
	}
	peekStatus := func() stt.OMLXStatus {
		if ptr := statusSig.Peek(); ptr != nil {
			return *ptr
		}
		return stt.OMLXStatus{}
	}
	setStatus := func(st stt.OMLXStatus) {
		cp := st
		statusSig.Set(&cp)
	}
	checkingSig := mygoui.NewSignal(s.opts.OMLX != nil)
	busySig := mygoui.NewSignal(false)
	progressTextSig := mygoui.NewSignal("")
	progressPctSig := mygoui.NewSignal(-1.0)
	pendingRepoSig := mygoui.NewSignal("")
	actionErrSig := mygoui.NewSignal("")
	pollingSig := mygoui.NewSignal(false)

	curModel := strings.TrimSpace(s.settingsDraft.Peek().STT.Model)
	if curModel == "" {
		curModel = sttDefaultModel(domain.STTOMLX)
	}
	customModelSig := mygoui.NewSignal(curModel)
	watchChange(customModelSig.Get, func(val string) {
		trimmed := strings.TrimSpace(val)
		if trimmed == "" || trimmed == strings.TrimSpace(s.settingsDraft.Peek().STT.Model) {
			return
		}
		s.settingsDraft.Update(func(c domain.Settings) domain.Settings {
			c.STT.Model = trimmed
			return c
		})
		s.settingsDirty.Set(true)
	})

	selectModel := func(modelID string) {
		modelID = strings.TrimSpace(modelID)
		if modelID == "" {
			return
		}
		s.settingsDraft.Update(func(c domain.Settings) domain.Settings {
			c.STT.Model = modelID
			return c
		})
		customModelSig.Set(modelID)
		s.settingsDirty.Set(true)
	}

	var startPollDownloads func()
	fetchStatus := func() {
		if s.opts.OMLX == nil {
			return
		}
		cfg := s.settingsDraft.Peek().STT
		credKey := cfg.CredentialKey
		if credKey == "" {
			credKey = "stt.omlx"
		}
		s.runAsync(func() {
			st := s.opts.OMLX.Detect(s.ctx, cfg.BaseURL, credKey)
			s.post(func() {
				setStatus(st)
				checkingSig.Set(false)
				if pending := pendingRepoSig.Peek(); pending != "" {
					if _, ok := omlxDownloadForRepo(st, pending); ok || !st.Running {
						pendingRepoSig.Set("")
					}
				}
				if st.Running && hasAnyActiveOMLXDownload(st) {
					startPollDownloads()
				}
			})
		})
	}
	refreshStatus := func() {
		if s.opts.OMLX == nil {
			checkingSig.Set(false)
			return
		}
		checkingSig.Set(true)
		fetchStatus()
	}

	startPollDownloads = func() {
		if pollingSig.Peek() || s.opts.OMLX == nil {
			return
		}
		pollingSig.Set(true)
		s.runAsync(func() {
			defer s.post(func() { pollingSig.Set(false) })
			ticker := time.NewTicker(1 * time.Second)
			defer ticker.Stop()
			for {
				select {
				case <-s.ctx.Done():
					return
				case <-ticker.C:
					cfg := s.settingsDraft.Peek().STT
					if cfg.Provider != domain.STTOMLX {
						return
					}
					credKey := cfg.CredentialKey
					if credKey == "" {
						credKey = "stt.omlx"
					}
					st := s.opts.OMLX.Detect(s.ctx, cfg.BaseURL, credKey)
					s.post(func() {
						setStatus(st)
						if pending := pendingRepoSig.Peek(); pending != "" {
							if _, ok := omlxDownloadForRepo(st, pending); ok {
								pendingRepoSig.Set("")
							}
						}
					})
					if !st.Running || (!hasAnyActiveOMLXDownload(st) && pendingRepoSig.Peek() == "") {
						return
					}
				}
			}
		})
	}

	triggerDownload := func(rec stt.OMLXRecommendedModel) {
		selectModel(rec.ID)
		if s.opts.OMLX == nil {
			return
		}
		st := peekStatus()
		if !st.Running {
			return
		}
		actionErrSig.Set("")
		pendingRepoSig.Set(rec.RepoID)
		cfg := s.settingsDraft.Peek().STT
		credKey := cfg.CredentialKey
		if credKey == "" {
			credKey = "stt.omlx"
		}
		s.runAsync(func() {
			err := s.opts.OMLX.DownloadModel(s.ctx, cfg.BaseURL, credKey, rec.RepoID)
			s.post(func() {
				if err != nil {
					pendingRepoSig.Set("")
					actionErrSig.Set(err.Error())
					s.toastError(err.Error())
					return
				}
				s.toast(t(s.tr, lang, "settings.omlx.downloadStarted", rec.Name))
				fetchStatus()
				startPollDownloads()
			})
		})
	}

	copyAIPrompt := func() {
		modelID := strings.TrimSpace(s.settingsDraft.Peek().STT.Model)
		if modelID == "" {
			modelID = sttDefaultModel(domain.STTOMLX)
		}
		prompt := stt.OMLXAISetupPrompt(lang, modelID, repoForOMLXModel(modelID))
		if s.opts.ClipboardWriter != nil {
			s.opts.ClipboardWriter(prompt)
		} else if s.uiCtx != nil {
			s.uiCtx.WriteClipboard(prompt)
		}
		s.toast(t(s.tr, lang, "settings.omlx.aiPromptCopied"))
	}

	if s.opts.OMLX != nil {
		fetchStatus()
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
		// Why oMLX header
		mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(8)).Children(func() {
			statusBadge(t(s.tr, lang, "settings.omlx.badge"), toneSuccess)
			mygoui.Text(t(s.tr, lang, "settings.omlx.summary")).Style(mutedTextStyle, style.Grow(1), style.Width(0))
		})
		mygoui.Divider()

		// Auto-detection & setup status block
		mygoui.DynamicOn(func() string {
			st := getStatus()
			return fmt.Sprintf("%v|%v|%v|%v|%v|%v|%v|%d",
				checkingSig.Get(), busySig.Get(), st.Installed, st.Running, st.PortConflict, st.NeedsAPIKey, st.BaseURL, len(st.STTModels))
		}, func(_ string) {
			st := peekStatus()
			checking := checkingSig.Peek()
			busy := busySig.Peek()

			mygoui.Column().Style(style.Gap(8)).Children(func() {
				mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Justify(style.SpaceBetween), style.Gap(8)).Children(func() {
					mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(8)).Children(func() {
						switch {
						case checking && !st.Running && !st.Installed:
							statusBadge(t(s.tr, lang, "settings.omlx.statusChecking"), toneNeutral)
						case st.Running && !st.NeedsAPIKey:
							statusBadge(t(s.tr, lang, "settings.omlx.statusRunning"), toneSuccess)
							if st.BaseURL != "" {
								mygoui.Text(st.BaseURL).Style(mutedTextStyle)
							}
						case st.Running && st.NeedsAPIKey:
							statusBadge(t(s.tr, lang, "settings.omlx.statusNeedsKey"), toneWarning)
						case st.PortConflict && !st.Installed:
							statusBadge(t(s.tr, lang, "settings.omlx.statusPortConflict"), toneWarning)
						case st.Installed:
							statusBadge(t(s.tr, lang, "settings.omlx.statusInstalledStopped"), toneWarning)
						default:
							statusBadge(t(s.tr, lang, "settings.omlx.statusNotInstalled"), toneInfo)
						}
					})
					mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(6)).Children(func() {
						mygoui.Button(t(s.tr, lang, "settings.omlx.copyAIPrompt")).Label(t(s.tr, lang, "settings.omlx.copyAIPrompt")).OnClick(copyAIPrompt)
						mygoui.Button(t(s.tr, lang, "settings.omlx.redetect")).Label(t(s.tr, lang, "settings.omlx.redetect")).OnClick(refreshStatus)
					})
				})

				if st.PortConflict {
					mygoui.Text(t(s.tr, lang, "settings.omlx.portConflictHint", st.BaseURL)).Style(mutedTextStyle)
				}

				// Not installed -> launch built-in official installer & setup flow + AI prompt hint
				if !st.Installed && !st.Running {
					mygoui.Column().Style(
						style.Padding(10, 12),
						style.Radius(8),
						style.BorderWidth(1),
						style.BorderColor(style.Palette.Border),
						style.Background(style.Palette.Surface),
						style.Gap(8),
					).Children(func() {
						mygoui.Text(t(s.tr, lang, "settings.omlx.setupGuideTitle")).Style(style.FontSize(13), style.FontWeight(style.Semibold))
						mygoui.Text(t(s.tr, lang, "settings.omlx.setupGuideHint")).Style(mutedTextStyle)
						mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(8)).Children(func() {
							btn := mygoui.PrimaryButton(t(s.tr, lang, "settings.omlx.installAndConfigure")).Label(t(s.tr, lang, "settings.omlx.installAndConfigure"))
							if busy || s.opts.OMLX == nil {
								btn.Disabled(true)
							}
							btn.OnClick(func() {
								if busySig.Peek() || s.opts.OMLX == nil {
									return
								}
								busySig.Set(true)
								actionErrSig.Set("")
								progressPctSig.Set(2)
								progressTextSig.Set(t(s.tr, lang, "settings.omlx.installing"))
								cfg := s.settingsDraft.Peek().STT
								credKey := cfg.CredentialKey
								if credKey == "" {
									credKey = "stt.omlx"
								}
								targetRepo := repoForOMLXModel(cfg.Model)
								s.runAsync(func() {
									err := s.opts.OMLX.InstallAndConfigure(s.ctx, cfg.BaseURL, credKey, targetRepo, func(p stt.OMLXProgress) {
										s.post(func() {
											if p.Detail != "" {
												progressTextSig.Set(p.Detail)
											}
											if p.Percent >= 0 {
												progressPctSig.Set(p.Percent)
											}
										})
									})
									s.post(func() {
										busySig.Set(false)
										if err != nil {
											actionErrSig.Set(err.Error())
											progressTextSig.Set("")
											progressPctSig.Set(-1)
											s.toastError(t(s.tr, lang, "settings.omlx.installFailed", err.Error()))
											return
										}
										progressTextSig.Set("")
										progressPctSig.Set(-1)
										s.toast(t(s.tr, lang, "settings.omlx.installSuccess"))
										fetchStatus()
										startPollDownloads()
									})
								})
							})
							mygoui.Text(t(s.tr, lang, "settings.omlx.aiPromptHint")).Style(mutedTextStyle, style.Grow(1), style.Width(0))
						})
					})
				} else if st.Installed && !st.Running {
					// Installed but stopped -> 1-click launch
					mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(8)).Children(func() {
						btn := mygoui.PrimaryButton(t(s.tr, lang, "settings.omlx.startServer")).Label(t(s.tr, lang, "settings.omlx.startServer"))
						if busy || s.opts.OMLX == nil {
							btn.Disabled(true)
						}
						btn.OnClick(func() {
							if busySig.Peek() || s.opts.OMLX == nil {
								return
							}
							busySig.Set(true)
							actionErrSig.Set("")
							progressPctSig.Set(30)
							progressTextSig.Set(t(s.tr, lang, "settings.omlx.startingServer"))
							cfg := s.settingsDraft.Peek().STT
							credKey := cfg.CredentialKey
							if credKey == "" {
								credKey = "stt.omlx"
							}
							s.runAsync(func() {
								err := s.opts.OMLX.StartServer(s.ctx, cfg.BaseURL, credKey)
								s.post(func() {
									busySig.Set(false)
									progressTextSig.Set("")
									progressPctSig.Set(-1)
									if err != nil {
										actionErrSig.Set(err.Error())
										s.toastError(err.Error())
										return
									}
									s.toast(t(s.tr, lang, "settings.omlx.serverStarted"))
									fetchStatus()
								})
							})
						})
						mygoui.Text(t(s.tr, lang, "settings.omlx.installedPathHint", st.InstallPath)).Style(mutedTextStyle, style.Grow(1), style.Width(0))
					})
				}
			})
		})

		// Live installation / startup progress bar
		mygoui.Show(func() bool { return progressTextSig.Get() != "" }, func() {
			mygoui.Column().Style(
				style.Padding(10, 12),
				style.Radius(8),
				style.Dynamic(func() style.Attr {
					tk := TokensFor(mygoui.Current().Theme().Dark)
					return style.Of(style.Background(tk.InfoSoft))
				}),
				style.Gap(6),
			).Children(func() {
				mygoui.Text(progressTextSig.Get).Style(style.FontSize(12.5), style.FontWeight(style.Medium))
				mygoui.DynamicOn(func() int { return int(progressPctSig.Get()) }, func(pct int) {
					if pct >= 0 {
						mygoui.ProgressBar(float64(min(100, pct)) / 100.0)
					}
				})
			})
		})
		mygoui.Show(func() bool { return actionErrSig.Get() != "" }, func() {
			reactiveStatusBadge(actionErrSig.Get, func() badgeTone { return toneDanger })
		})

		mygoui.Divider()

		// Recommended 3 benchmarked models with live download progress bars
		mygoui.Text(t(s.tr, lang, "settings.omlx.recommendedModels")).Style(smallLabelStyle)
		mygoui.DynamicOn(func() string {
			st := getStatus()
			return fmt.Sprintf("%s|%v|%d|%s|%s",
				s.settingsDraft.Get().STT.Model, st.Running, len(st.AllModels), omlxDownloadsFingerprint(st), pendingRepoSig.Get())
		}, func(_ string) {
			st := peekStatus()
			activeModel := strings.TrimSpace(s.settingsDraft.Peek().STT.Model)
			if activeModel == "" {
				activeModel = sttDefaultModel(domain.STTOMLX)
			}
			pendingRepo := pendingRepoSig.Peek()
			mygoui.Column().Style(style.Gap(8)).Children(func() {
				for _, rec := range stt.OMLXRecommendedModels() {
					item := rec
					isSelected := strings.EqualFold(activeModel, item.ID)
					installed := st.Running && omlxModelInstalled(st, item.ID)
					dlTask, hasDl := omlxDownloadForRepo(st, item.RepoID)
					downloading := hasDl && isActiveOMLXDownload(dlTask.Status)
					dlFailed := hasDl && strings.EqualFold(strings.TrimSpace(dlTask.Status), "failed") && !installed
					requesting := !downloading && !installed && strings.EqualFold(pendingRepo, item.RepoID)

					badgeTxt := trBi(lang, item.BadgeEN, item.BadgeZH)
					benchTxt := trBi(lang, item.BenchSummaryEN, item.BenchSummaryZH)
					noteTxt := trBi(lang, item.NoteEN, item.NoteZH)

					mygoui.Column().Style(
						style.Padding(10, 12),
						style.Radius(8),
						style.BorderWidth(1),
						style.Dynamic(func() style.Attr {
							tk := TokensFor(mygoui.Current().Theme().Dark)
							if isSelected {
								return style.Of(style.Background(tk.AccentSoft), style.BorderColor(tk.Accent))
							}
							return style.Of(style.Background(tk.CardBg), style.BorderColor(tk.Border))
						}),
						style.Gap(5),
					).Children(func() {
						mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Justify(style.SpaceBetween), style.Gap(8)).Children(func() {
							mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(6)).Children(func() {
								mygoui.Text(item.Name).Style(style.FontSize(13), style.FontWeight(style.Semibold))
								statusBadge(badgeTxt, func() badgeTone {
									if item.NeedsPolish {
										return toneWarning
									}
									return toneInfo
								}())
								mygoui.Text(item.SizeLabel).Style(mutedTextStyle)
							})
							mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(6)).Children(func() {
								switch {
								case requesting:
									statusBadge(t(s.tr, lang, "settings.omlx.startingDownload"), toneInfo)
								case downloading:
									statusBadge(t(s.tr, lang, "settings.omlx.downloadingPct", fmt.Sprintf("%.0f", dlTask.Progress)), toneInfo)
								case installed && isSelected:
									statusBadge(t(s.tr, lang, "settings.omlx.modelActive"), toneSuccess)
								case installed:
									mygoui.Button(t(s.tr, lang, "settings.omlx.useModel")).Label("Use " + item.ID).OnClick(func() {
										selectModel(item.ID)
									})
								case st.Running:
									label := t(s.tr, lang, "settings.omlx.downloadAndUse")
									if dlFailed {
										label = t(s.tr, lang, "settings.omlx.retryDownload")
									}
									mygoui.Button(label).Label("Download " + item.ID).OnClick(func() {
										triggerDownload(item)
									})
								case isSelected:
									statusBadge(t(s.tr, lang, "settings.omlx.selectedForSetup"), toneInfo)
								default:
									mygoui.Button(t(s.tr, lang, "settings.omlx.selectForSetup")).Label("Select " + item.ID).OnClick(func() {
										selectModel(item.ID)
									})
								}
							})
						})
						if requesting {
							mygoui.ProgressBar(0.02)
						} else if downloading {
							mygoui.Column().Style(style.Gap(4)).Children(func() {
								mygoui.ProgressBar(max(0.02, min(1.0, dlTask.Progress/100.0)))
								mygoui.Text(formatOMLXDownloadDetail(lang, dlTask)).Style(mutedTextStyle)
							})
						} else if dlFailed && strings.TrimSpace(dlTask.Error) != "" {
							statusBadge(dlTask.Error, toneDanger)
						}
						mygoui.Text(benchTxt).Style(mutedTextStyle)
						if !compact {
							mygoui.Text(noteTxt).Style(mutedTextStyle)
						}
					})
				}
			})
		})

		mygoui.Divider()

		// Other oMLX models picker + custom model ID input
		mygoui.DynamicOn(func() string {
			st := getStatus()
			return fmt.Sprintf("%s|%d|%d", s.settingsDraft.Get().STT.Model, len(st.STTModels), len(st.AllModels))
		}, func(_ string) {
			st := peekStatus()
			cur := strings.TrimSpace(s.settingsDraft.Peek().STT.Model)
			if cur == "" {
				cur = sttDefaultModel(domain.STTOMLX)
			}
			opts := make([]selectOption, 0, len(st.STTModels)+1)
			seen := map[string]bool{}
			for _, m := range st.STTModels {
				id := strings.TrimSpace(m.ID)
				if id != "" && !seen[strings.ToLower(id)] {
					seen[strings.ToLower(id)] = true
					opts = append(opts, selectOption{Label: id, Value: id})
				}
			}
			if cur != "" && !seen[strings.ToLower(cur)] {
				opts = append(opts, selectOption{Label: cur, Value: cur})
			}

			mygoui.Column().Style(style.Gap(8)).Children(func() {
				if len(opts) > 0 {
					otherSel := mygoui.NewSignal(labelForOption(opts, cur))
					watchChange(otherSel.Get, func(lbl string) {
						if val, ok := valueForOption(opts, lbl); ok {
							selectModel(val)
						}
					})
					mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Justify(style.SpaceBetween), style.Gap(10)).Children(func() {
						mygoui.Text(t(s.tr, lang, "settings.omlx.otherModels")).Style(smallLabelStyle)
						mygoui.Select(otherSel, optionLabels(opts)).Label(t(s.tr, lang, "settings.omlx.otherModels"))
					})
				}
				mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(8)).Children(func() {
					mygoui.Text(t(s.tr, lang, "settings.omlx.customModelId")).Style(smallLabelStyle, style.Width(116))
					mygoui.TextInput(customModelSig).
						Placeholder(t(s.tr, lang, "settings.omlx.customModelPlaceholder")).
						Label(t(s.tr, lang, "settings.omlx.customModelId")).
						Style(style.Grow(1))
				})
			})
		})

		if !compact {
			mygoui.Divider()

			// Recognition language (defaults to Auto Multilingual / Mixed CN-EN)
			mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Justify(style.SpaceBetween), style.Gap(10)).Children(func() {
				mygoui.Text(t(s.tr, lang, "settings.sttLanguage")).Style(smallLabelStyle)
				mygoui.Select(cloudLangSel, optionLabels(cloudLangs)).Label(t(s.tr, lang, "settings.sttLanguage"))
			})

			// Optional local endpoint & optional API key override
			mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(8)).Children(func() {
				mygoui.Text(t(s.tr, lang, "settings.sttCustomBaseUrlOptional")).Style(smallLabelStyle, style.Width(116))
				mygoui.TextInput(sttBaseURLSig).
					Placeholder(t(s.tr, lang, "settings.omlx.baseUrlPlaceholder")).
					Label("STT " + t(s.tr, lang, "settings.baseUrl")).
					Style(style.Grow(1))
			})

			if sttKeyInput != nil && hasSTTKey != nil {
				mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(8)).Children(func() {
					mygoui.Text(t(s.tr, lang, "settings.omlx.apiKeyOptional")).Style(smallLabelStyle, style.Width(116))
					mygoui.TextInput(sttKeyInput).Password(true).
						Placeholder(t(s.tr, lang, "settings.omlx.apiKeyPlaceholder")).
						Label("STT " + t(s.tr, lang, "settings.apiKey")).
						Style(style.Grow(1))
					mygoui.Button(trBi(lang, "Save Key", "保存密钥")).Label("Save STT Key").OnClick(func() {
						val := sttKeyInput.Peek()
						if val == "" || s.ctrl == nil {
							return
						}
						key := s.settingsDraft.Peek().STT.CredentialKey
						if key == "" {
							key = "stt.omlx"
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
								refreshStatus()
							})
						})
					})
					mygoui.Show(hasSTTKey, func() {
						mygoui.Button(t(s.tr, lang, "settings.removeCredential")).Label("Remove STT Key").Style(dangerButtonStyle).OnClick(func() {
							if s.ctrl == nil {
								return
							}
							key := s.settingsDraft.Peek().STT.CredentialKey
							if key == "" {
								key = "stt.omlx"
							}
							s.runAsync(func() {
								if err := s.ctrl.DeleteCredential(s.ctx, key); err == nil {
									s.post(func() {
										hasSTTKey.Set(false)
										if checkSTTKey != nil {
											checkSTTKey(domain.STTOMLX, key)
										}
										refreshStatus()
									})
								}
							})
						})
					})
				})
			}

			// Test connection
			if sttTestMsg != nil && sttTestOk != nil {
				mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(10)).Children(func() {
					mygoui.Button(t(s.tr, lang, "onboarding.stt.testButton")).OnClick(func() {
						if s.ctrl == nil {
							return
						}
						cfg := s.settingsDraft.Peek().STT
						sttTestMsg.Set(t(s.tr, lang, "settings.healthChecking"))
						s.runAsync(func() {
							err := s.ctrl.TestSTTConnection(context.Background(), cfg)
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
			}
		}
	})
}
