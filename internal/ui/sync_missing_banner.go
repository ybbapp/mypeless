package ui

import (
	"context"
	"errors"
	"strings"

	"github.com/egoist/mygo/style"
	mygoui "github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/stt"
)

func renderSyncMissingBanner(s *appState, lang domain.Language) {
	icons := getIcons()
	var initInstPtr *stt.OmniInstallerSnapshot
	initBusy := false
	if s.opts.Omni != nil {
		init := s.opts.Omni.InstallerSnapshot()
		initInstPtr = &init
		initBusy = init.Busy
	}
	installing := mygoui.NewSignal(initBusy)
	codexCmdOpen := mygoui.NewSignal(false)
	instSnap := mygoui.NewSignal(initInstPtr)

	if s.opts.Omni != nil {
		bCtx, bCancel := context.WithCancel(s.ctx)
		mygoui.OnCleanup(bCancel)
		if ch := s.opts.Omni.SubscribeInstaller(bCtx); ch != nil {
			s.runAsync(func() {
				for snap := range ch {
					cp := snap
					s.post(func() {
						if bCtx.Err() == nil {
							instSnap.Set(&cp)
							installing.Set(cp.Busy)
						}
					})
				}
			})
		}
	}

	mygoui.Show(func() bool {
		return !s.depGapsDismissed.Get() && len(s.depGaps.Get()) > 0
	}, func() {
		mygoui.DynamicOn(func() int {
			return len(s.depGaps.Get())
		}, func(_ int) {
			gaps := s.depGaps.Peek()
			if len(gaps) == 0 {
				return
			}

			var omniGap *domain.LocalDepGap
			var hasOmniRuntimeGap bool
			var hasOmniModelGap bool
			var codexGap *domain.LocalDepGap
			var platformGap *domain.LocalDepGap
			var keyGaps []domain.LocalDepGap
			for i := range gaps {
				g := gaps[i]
				switch g.Kind {
				case domain.GapOmniRuntime, domain.GapOmniModel:
					if g.Kind == domain.GapOmniRuntime {
						hasOmniRuntimeGap = true
					} else {
						hasOmniModelGap = true
					}
					if omniGap == nil {
						cp := g
						omniGap = &cp
					} else if omniGap.SuggestedModel == "" && g.SuggestedModel != "" {
						omniGap.SuggestedModel = g.SuggestedModel
					}
				case domain.GapOmniPlatform:
					cp := g
					platformGap = &cp
				case domain.GapCodexCLI:
					cp := g
					codexGap = &cp
				case domain.GapMissingAPIKey:
					keyGaps = append(keyGaps, g)
				}
			}

			displayCount := len(keyGaps)
			if omniGap != nil {
				displayCount++
			}
			if platformGap != nil {
				displayCount++
			}
			if codexGap != nil {
				displayCount++
			}

			targetOmniModel := strings.TrimSpace(s.snap.Peek().Settings.STT.Model)
			if omniGap != nil && strings.TrimSpace(omniGap.SuggestedModel) != "" {
				targetOmniModel = strings.TrimSpace(omniGap.SuggestedModel)
			}
			if targetOmniModel == "" {
				targetOmniModel = "Qwen3-ASR-1.7B-4bit"
			}
			isLowMemDowngrade := omniGap != nil && strings.Contains(strings.ToLower(strings.TrimSpace(omniGap.SuggestedModel)), "0.6b")

			startOmniInstall := func() {
				if s.opts.Omni == nil || installing.Peek() {
					return
				}
				installing.Set(true)
				modelID := targetOmniModel
				s.runAsync(func() {
					_, _, err := s.opts.Omni.EnsureAll(s.ctx, modelID)
					s.post(func() {
						installing.Set(false)
						if err != nil {
							if !errors.Is(err, context.Canceled) {
								s.toastError(err.Error())
							}
							return
						}
						next := s.snap.Peek().Settings
						next.STT.Provider = domain.STTSGLangOmni
						next.STT.Model = modelID
						s.updateSettings(next, func() {
							s.toast(t(s.tr, lang, "settings.omni.installSuccess"))
							s.refreshDepGaps()
						})
					})
				})
			}

			switchToAppleSpeech := func() {
				next := s.snap.Peek().Settings
				applySTTProviderDefaults(&next.STT, domain.STTAppleSpeech, lang)
				s.updateSettings(next, func() {
					s.toast(t(s.tr, lang, "sync.missing.switchedAppleToast"))
					s.refreshDepGaps()
				})
			}

			mygoui.Column().Style(
				warningBox(14, 16),
				style.Width(style.Fill),
				style.Radius(12),
				style.Gap(10),
			).Children(func() {
				// Top row: indicator dot + title + dismiss button
				hRow(func() {
					hRow(func() {
						mygoui.Box().Style(
							style.Width(8),
							style.Height(8),
							style.Radius(4),
							style.NoShrink(true),
							style.Dynamic(func() style.Attr {
								return style.Background(TokensFor(mygoui.Current().Theme().Dark).Warning)
							}),
						)
						mygoui.Text(t(s.tr, lang, "sync.missing.title", displayCount)).Style(
							style.FontSize(13.5),
							style.FontWeight(style.Semibold),
							style.Grow(1),
							style.Width(0),
						)
					}, style.Grow(1), style.Width(0))

					mygoui.ButtonBase().
						Label(t(s.tr, lang, "sync.missing.dismissLabel")).
						Style(
							style.Width(24),
							style.Height(24),
							style.Radius(6),
							style.Align(style.Center),
							style.Justify(style.Center),
							style.Cursor(style.CursorPointer),
							style.Hover(style.Background(style.Palette.SurfaceHover)),
							style.NoShrink(true),
						).
						OnClick(func() { s.depGapsDismissed.Set(true) }).
						Children(func() {
							mygoui.Icon(icons.close).Style(style.Width(13), style.Height(13), style.TextColor(style.Palette.TextMuted))
						})
				}, style.Justify(style.SpaceBetween))

				// Missing component lines (flat, no nested boxes)
				mygoui.Column().Style(style.Width(style.Fill), style.Gap(6)).Children(func() {
					if omniGap != nil {
						mygoui.Show(installing, func() {
							mygoui.Column().Style(style.Width(style.Fill), style.Gap(5)).Children(func() {
								hRow(func() {
									mygoui.Text(func() string {
										if snap := instSnap.Get(); snap != nil {
											return omniProgressStageLabel(s.tr, lang, snap.Progress.Stage)
										}
										return t(s.tr, lang, "settings.omni.statusDownloading")
									}).Style(style.FontSize(12.5), style.FontWeight(style.Medium), style.Grow(1), style.Width(0))
									mygoui.Button(t(s.tr, lang, "settings.omni.cancelDownload")).
										Style(dangerButtonStyle, style.Padding(3, 9), style.NoShrink(true)).
										OnClick(func() {
											if s.opts.Omni != nil {
												s.opts.Omni.CancelInstall()
											}
										})
								}, style.Justify(style.SpaceBetween))
								mygoui.DynamicOn(func() int {
									snap := instSnap.Get()
									if snap == nil || snap.Progress.TotalBytes <= 0 {
										return 10
									}
									pct := int(float64(snap.Progress.DownloadedBytes) * 100 / float64(snap.Progress.TotalBytes))
									return min(100, max(2, pct))
								}, func(pct int) {
									mygoui.ProgressBar(float64(pct) / 100.0)
								})
								mygoui.Text(func() string {
									if snap := instSnap.Get(); snap != nil {
										return omniProgressDetail(s.tr, lang, snap.Progress)
									}
									return ""
								}).Style(mutedTextStyle, style.FontFeatures("tnum"), style.Width(style.Fill))
							})
						}, func() {
							var line string
							if hasOmniRuntimeGap && !hasOmniModelGap {
								line = t(s.tr, lang, "sync.missing.omniRuntimeOnly", omniFriendlyModelName(targetOmniModel))
							} else {
								line = t(s.tr, lang, "sync.missing.omniItem", omniFriendlyModelName(targetOmniModel))
								if isLowMemDowngrade {
									line += t(s.tr, lang, "sync.missing.omniLowMemHint")
								}
							}
							mygoui.Text(line).Style(style.FontSize(12.5), style.Width(style.Fill))
						})
					}

					if platformGap != nil {
						mygoui.Text(t(s.tr, lang, "sync.missing.omniPlatform")).Style(style.FontSize(12.5), style.Width(style.Fill))
					}

					if codexGap != nil {
						hRow(func() {
							mygoui.Text(t(s.tr, lang, "sync.missing.codexItem")).Style(style.FontSize(12.5), style.Grow(1), style.Width(0))
							mygoui.Button(t(s.tr, lang, "common.copyCommand")).
								Style(style.Padding(3, 10), style.NoShrink(true)).
								OnClick(func() {
									s.writeClipboard(codexInstallCommand)
									s.toast(t(s.tr, lang, "settings.localAgent.installCmdCopied"))
								})
						}, style.Justify(style.SpaceBetween), style.Wrap(true))

						mygoui.Show(codexCmdOpen, func() {
							hRow(func() {
								mygoui.Text(codexInstallCommand).Style(
									style.Font("Menlo"),
									style.FontSize(12),
									style.Grow(1),
									style.Width(0),
								)
								mygoui.Button(t(s.tr, lang, "settings.localAgent.recheck")).
									Style(style.Padding(3, 9), style.NoShrink(true)).
									OnClick(s.refreshDepGaps)
							}, style.Padding(6, 10), style.Radius(7), style.Background(style.Palette.Surface), style.BorderWidth(1), style.BorderColor(style.Palette.Border))
						})
					}

					for _, kg := range keyGaps {
						item := kg
						hRow(func() {
							mygoui.Text(t(s.tr, lang, "sync.missing.apiKeyItem", item.Provider)).Style(style.FontSize(12.5), style.Grow(1), style.Width(0))
							mygoui.Button(t(s.tr, lang, "sync.missing.fillKey")).
								Style(style.Padding(3, 10), style.NoShrink(true)).
								OnClick(func() { s.openConfigCenter(2, "") })
						}, style.Justify(style.SpaceBetween), style.Wrap(true))
					}
				})

				// Bottom action row
				hRow(func() {
					if omniGap != nil || codexGap != nil {
						mygoui.PrimaryButton(t(s.tr, lang, "sync.missing.installAll")).
							Label(t(s.tr, lang, "sync.missing.installAll")).
							Disabled(installing.Get).
							OnClick(func() {
								if codexGap != nil {
									codexCmdOpen.Set(true)
								}
								if omniGap != nil {
									if s.opts.Omni != nil {
										startOmniInstall()
									} else {
										s.openConfigCenter(1, "")
									}
								}
							})
					}
					if omniGap != nil || platformGap != nil {
						mygoui.Button(t(s.tr, lang, "sync.missing.fallbackApple")).
							Label(t(s.tr, lang, "sync.missing.fallbackApple")).
							OnClick(switchToAppleSpeech)
					}
				}, style.Gap(8), style.Wrap(true))
			})
		})
	})
}
