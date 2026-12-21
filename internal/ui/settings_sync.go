package ui

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/style"
	mygoui "github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/domain"
)

func (s *appState) runSync(command func(context.Context) error, failed func()) {
	if s.ctrl == nil || s.syncBusy.Peek() {
		return
	}
	s.syncBusy.Set(true)
	s.runAsync(func() {
		ctx, cancel := context.WithTimeout(s.ctx, 30*time.Second)
		defer cancel()
		err := command(ctx)
		s.post(func() {
			s.syncBusy.Set(false)
			if err == nil {
				return
			}
			if failed != nil {
				failed()
			}
			key := "sync.error"
			switch {
			case errors.Is(err, domain.ErrSyncPassphrase):
				key = "sync.passphraseIncorrect"
			case errors.Is(err, domain.ErrSyncDownloading):
				key = "sync.downloading"
			case errors.Is(err, domain.ErrSyncUnavailable):
				key = "sync.unavailable"
			case errors.Is(err, domain.ErrSyncInvalidData):
				key = "sync.invalidData"
			}
			s.toastError(s.TPeek(key))
		})
	})
}

func syncStatus(status domain.SyncSnapshot) (string, badgeTone) {
	if !status.Enabled {
		return "sync.disabled", toneNeutral
	}
	switch status.State {
	case domain.SyncIdle:
		return "sync.idle", toneSuccess
	case domain.SyncDownloading:
		return "sync.downloading", toneInfo
	case domain.SyncUnavailable:
		return "sync.unavailable", toneWarning
	case domain.SyncError:
		return "sync.error", toneDanger
	default:
		return "sync.running", toneInfo
	}
}

func renderSyncCard(s *appState, lang domain.Language) {
	label := func(key string) string { return t(s.tr, lang, key) }
	busy := func() bool { return s.syncBusy.Get() || s.snap.Get().Sync.State == domain.SyncRunning }
	mygoui.Column().Style(cardStyle, style.Width(style.Fill), style.Gap(12)).Children(func() {
		mygoui.Row().Style(style.Align(style.Center), style.Gap(10), style.Wrap(true)).Children(func() {
			mygoui.Text(label("sync.title")).Style(sectionTitleStyle, style.Grow(1), style.Width(0))
			reactiveStatusBadge(func() string {
				key, _ := syncStatus(s.snap.Get().Sync)
				return label(key)
			}, func() badgeTone {
				_, tone := syncStatus(s.snap.Get().Sync)
				return tone
			})
			mygoui.DynamicOn(func() bool { return s.snap.Get().Sync.Enabled }, func(enabled bool) {
				on := mygoui.NewSignal(enabled)
				watchChange(on.Get, func(next bool) {
					if next != enabled {
						s.runSync(func(ctx context.Context) error { return s.ctrl.SetSyncEnabled(ctx, next) }, func() { on.Set(enabled) })
					}
				})
				mygoui.Switch(on, "").Label(label("sync.enable")).Disabled(s.syncBusy.Get)
			})
		})
		mygoui.Text(label("sync.scope")).Style(mutedTextStyle, style.Width(style.Fill))
		mygoui.Row().Style(style.Align(style.Center), style.Gap(12), style.Wrap(true)).Children(func() {
			mygoui.Text(func() string {
				last := s.snap.Get().Sync.LastSyncAt
				if last.IsZero() {
					return label("sync.never")
				}
				return t(s.tr, lang, "sync.last", formatTimestamp(s.tr, lang, last, s.opts.Now()))
			}).Style(mutedTextStyle, style.FontFeatures("tnum"))
			mygoui.Text(func() string {
				return t(s.tr, lang, "sync.peers", s.snap.Get().Sync.PeerDeviceCount)
			}).Style(mutedTextStyle, style.FontFeatures("tnum"), style.Grow(1))
			mygoui.Button(label("sync.now")).Label(label("sync.now")).
				Style(style.NoShrink(true)).
				Disabled(func() bool { return !s.snap.Get().Sync.Enabled || busy() }).
				OnClick(func() { s.runSync(s.ctrl.TriggerSyncNow, nil) })
		})
		mygoui.Show(func() bool {
			status := s.snap.Get().Sync
			return status.PendingUploads+status.PendingDownloads > 0
		}, func() {
			mygoui.Text(func() string {
				status := s.snap.Get().Sync
				return t(s.tr, lang, "sync.pending", status.PendingUploads, status.PendingDownloads)
			}).Style(mutedTextStyle, style.FontFeatures("tnum"), style.Width(style.Fill))
		})
		mygoui.DynamicOn(func() string {
			status := s.snap.Get().Sync
			key, _ := syncStatus(status)
			if !status.Enabled || status.LastErrorKey == key {
				return ""
			}
			switch status.LastErrorKey {
			case "", "sync.passphraseIncorrect", "sync.invalidData", "sync.unavailable", "sync.downloading", "sync.downloadFailed", "sync.additionalPassphrase":
				return status.LastErrorKey
			default:
				return "sync.error"
			}
		}, func(key string) {
			if key != "" {
				statusBadge(label(key), toneDanger)
			}
		})
		mygoui.DynamicOn(func() domain.CredentialSyncState {
			status := s.snap.Get().Sync
			if !status.Enabled && status.CredentialState != domain.CredentialSyncUnlocked {
				return ""
			}
			return status.CredentialState
		}, func(state domain.CredentialSyncState) {
			if state != "" {
				renderSyncKeys(s, state, label, busy)
			}
		})
	})
}

func renderSyncKeys(s *appState, state domain.CredentialSyncState, label func(string) string, busy func() bool) {
	mygoui.Column().Style(subtleCardStyle, style.Width(style.Fill), style.Gap(10)).Children(func() {
		mygoui.Text(label("sync.keys")).Style(sectionTitleStyle)
		if state == domain.CredentialSyncUnlocked {
			mygoui.Text(label("sync.unlocked")).Style(mutedTextStyle, style.Width(style.Fill))
			mygoui.Button(label("sync.lock")).Label(label("sync.lock")).Disabled(busy).
				OnClick(func() { s.runSync(s.ctrl.LockSyncSecrets, nil) })
			return
		}
		setup := state == domain.CredentialSyncNotConfigured
		hint, action := "sync.unlockHint", "sync.unlock"
		if setup {
			hint, action = "sync.setupHint", "sync.setup"
		}
		mygoui.Text(label(hint)).Style(mutedTextStyle, style.Width(style.Fill))
		pass := s.syncPassphrase
		empty := func() bool { return strings.TrimSpace(pass.Get()) == "" }
		mygoui.TextInput(pass).Password(true).Placeholder(label("sync.passphrase")).Label(label("sync.passphrase")).Disabled(busy).Style(style.Width(style.Fill))
		mygoui.Row().Style(style.Align(style.Center), style.Gap(8), style.Wrap(true)).Children(func() {
			if setup {
				mygoui.Button(label("sync.generate")).Label(label("sync.generate")).Disabled(busy).
					OnClick(func() { pass.Set(domain.RecoveryCode()) })
				mygoui.Button(label("sync.copy")).Label(label("sync.copy")).Disabled(empty).
					OnClick(func() { s.copyText(pass.Peek()) })
			}
			mygoui.PrimaryButton(label(action)).Label(label(action)).Disabled(func() bool { return busy() || empty() }).
				OnClick(func() {
					value := pass.Peek()
					s.runSync(func(ctx context.Context) error {
						if setup {
							return s.ctrl.SetSyncPassphrase(ctx, value)
						}
						return s.ctrl.UnlockSyncSecrets(ctx, value)
					}, nil)
				})
		})
	})
}

func formatCountdownMMSS(d time.Duration) string {
	if d <= 0 {
		return "0:00"
	}
	secs := int(d.Round(time.Second).Seconds())
	if secs < 0 {
		secs = 0
	}
	return fmt.Sprintf("%d:%02d", secs/60, secs%60)
}

func renderLANPairingCard(s *appState, lang domain.Language) {
	ps, hasPeerSync := peerSync(s.ctrl)
	cardCtx, cardCancel := context.WithCancel(s.ctx)

	mode := mygoui.NewSignal("idle") // "idle" | "send" | "receive"
	shareCode := mygoui.NewSignal("")
	shareExpires := mygoui.NewSignal(time.Time{})
	countdownText := mygoui.NewSignal("")
	sendBusy := mygoui.NewSignal(false)
	sendErr := mygoui.NewSignal("")

	lanPeers := mygoui.NewSignalFunc([]domain.PeerConfigSummary(nil), nil)
	selectedPeerID := mygoui.NewSignal("")
	receiveCode := mygoui.NewSignal("")
	receivePass := mygoui.NewSignal("")
	receiveBusy := mygoui.NewSignal(false)
	receiveErr := mygoui.NewSignal("")

	var stopShare func()
	var stopTimer func()

	stopActiveShare := func() {
		if stopTimer != nil {
			stopTimer()
			stopTimer = nil
		}
		if stopShare != nil {
			stopShare()
			stopShare = nil
		}
	}
	mygoui.OnCleanup(func() {
		stopActiveShare()
		cardCancel()
	})

	var tickCountdown func()
	tickCountdown = func() {
		if cardCtx.Err() != nil || mode.Peek() != "send" {
			return
		}
		exp := shareExpires.Peek()
		rem := exp.Sub(s.opts.Now())
		if rem <= 0 {
			countdownText.Set("")
			return
		}
		countdownText.Set(formatCountdownMMSS(rem))
		if s.uiCtx != nil {
			stopTimer = s.uiCtx.After(time.Second, tickCountdown)
		}
	}

	startSending := func() {
		if !hasPeerSync || sendBusy.Peek() {
			return
		}
		stopActiveShare()
		sendBusy.Set(true)
		sendErr.Set("")
		mode.Set("send")
		s.runAsync(func() {
			code, expiresAt, stop, err := ps.StartLANShare(cardCtx)
			s.post(func() {
				if cardCtx.Err() != nil {
					if stop != nil {
						stop()
					}
					return
				}
				sendBusy.Set(false)
				if err != nil {
					sendErr.Set(t(s.tr, lang, "sync.pair.startFailed", err.Error()))
					return
				}
				stopShare = stop
				shareCode.Set(code)
				shareExpires.Set(expiresAt)
				tickCountdown()
			})
		})
	}

	discoverLAN := func() {
		if !hasPeerSync {
			return
		}
		s.runAsync(func() {
			ctx, cancel := context.WithTimeout(cardCtx, 8*time.Second)
			defer cancel()
			peers, err := ps.DiscoverPeerConfigs(ctx)
			if err != nil {
				return
			}
			var lan []domain.PeerConfigSummary
			for _, p := range peers {
				if p.Transport == domain.PeerLAN {
					lan = append(lan, p)
				}
			}
			s.post(func() {
				if cardCtx.Err() != nil {
					return
				}
				lanPeers.Set(lan)
				if len(lan) > 0 && selectedPeerID.Peek() == "" {
					selectedPeerID.Set(lan[0].DeviceID)
				}
			})
		})
	}

	mygoui.Column().Style(cardStyle, style.Width(style.Fill), style.Gap(12)).Children(func() {
		// Header
		hRow(func() {
			mygoui.Text(t(s.tr, lang, "sync.pair.title")).Style(sectionTitleStyle)
			mygoui.Show(func() bool {
				return mode.Get() == "send" || len(lanPeers.Get()) > 0
			}, func() {
				reactiveStatusBadge(func() string {
					if mode.Get() == "send" {
						return t(s.tr, lang, "sync.pair.waiting")
					}
					return t(s.tr, lang, "sync.pair.discoveredCount", len(lanPeers.Get()))
				}, func() badgeTone {
					if mode.Get() == "send" {
						return toneInfo
					}
					return toneSuccess
				})
			})
		}, style.Justify(style.SpaceBetween), style.Wrap(true))

		mygoui.Text(t(s.tr, lang, "sync.pair.subtitle")).Style(mutedTextStyle, style.Width(style.Fill))

		if !hasPeerSync {
			mygoui.Text(t(s.tr, lang, "sync.pair.unavailable")).Style(mutedTextStyle, style.Width(style.Fill))
			return
		}

		// Mode body
		mygoui.DynamicOn(mode.Get, func(curMode string) {
			switch curMode {
			case "send":
				mygoui.Column().Style(subtleCardStyle, style.Width(style.Fill), style.Align(style.Center), style.Padding(16, 18), style.Gap(10)).Children(func() {
					mygoui.Show(func() bool { return sendErr.Get() != "" }, func() {
						mygoui.Text(sendErr.Get).Style(style.FontSize(12.5), style.Width(style.Fill), style.Dynamic(func() style.Attr {
							fg, _ := toneColors(mygoui.Current().Theme().Dark, toneDanger)
							return style.TextColor(fg)
						}))
					})
					mygoui.Show(func() bool { return shareCode.Get() != "" }, func() {
						mygoui.Text(func() string { return formatPairingCodeSpaced(shareCode.Get()) }).Style(
							style.Font("Menlo"),
							style.FontSize(28),
							style.FontWeight(style.Bold),
							style.FontFeatures("tnum"),
							style.TextColor(style.Palette.Text),
						)
						mygoui.Text(func() string {
							cd := countdownText.Get()
							if cd == "" {
								return t(s.tr, lang, "sync.pair.codeExpired")
							}
							return t(s.tr, lang, "sync.pair.sendHint", cd)
						}).Style(mutedTextStyle, style.FontFeatures("tnum"), style.Width(style.Fill), style.TextAlign(style.Center))
					})
					hRow(func() {
						mygoui.Button(t(s.tr, lang, "sync.pair.refreshCode")).
							Disabled(sendBusy.Get).
							OnClick(startSending)
						mygoui.Button(t(s.tr, lang, "sync.pair.stopSend")).
							Style(quietDangerButtonStyle).
							OnClick(func() {
								stopActiveShare()
								shareCode.Set("")
								mode.Set("idle")
							})
					}, style.Justify(style.Center), style.Wrap(true))
				})

			case "receive":
				mygoui.Column().Style(subtleCardStyle, style.Width(style.Fill), style.Padding(14, 16), style.Gap(10)).Children(func() {
					mygoui.DynamicOn(func() int { return len(lanPeers.Get()) }, func(_ int) {
						peers := lanPeers.Peek()
						if len(peers) == 0 {
							hRow(func() {
								mygoui.Text(t(s.tr, lang, "sync.pair.noHostYet")).Style(mutedTextStyle, style.Grow(1), style.Width(0))
								mygoui.Button(t(s.tr, lang, "common.refresh")).
									Style(style.Padding(3, 10), style.NoShrink(true)).
									OnClick(discoverLAN)
							}, style.Justify(style.SpaceBetween), style.Wrap(true))
							return
						}
						mygoui.Column().Style(style.Width(style.Fill), style.Gap(6)).Children(func() {
							for _, peer := range peers {
								item := peer
								mygoui.ButtonBase().
									Label(item.DeviceName).
									OnClick(func() { selectedPeerID.Set(item.DeviceID) }).
									Style(
										style.Width(style.Fill),
										style.Padding(8, 10),
										style.Radius(8),
										style.BorderWidth(1),
										style.Direction(style.Horizontal),
										style.Align(style.Center),
										style.Justify(style.SpaceBetween),
										style.Cursor(style.CursorPointer),
										style.Dynamic(func() style.Attr {
											tk := TokensFor(mygoui.Current().Theme().Dark)
											if selectedPeerID.Get() == item.DeviceID {
												return style.Of(style.Background(tk.AccentSoft), style.BorderColor(tk.Accent))
											}
											return style.Of(style.Background(style.Palette.Surface), style.BorderColor(tk.Border))
										}),
									).
									Children(func() {
										mygoui.Text(t(s.tr, lang, "sync.pair.foundHost", item.DeviceName)).Style(style.FontSize(12.5), style.FontWeight(style.Medium), style.Grow(1), style.Width(0))
										if item.Address != "" {
											mygoui.Text(item.Address).Style(mutedTextStyle, style.Font("Menlo"), style.NoShrink(true))
										}
									})
							}
						})
					})

					// 6-digit code input + actions
					hRow(func() {
						mygoui.TextInput(receiveCode).
							Placeholder(t(s.tr, lang, "sync.found.codePlaceholder")).
							Label(t(s.tr, lang, "sync.pair.codeLabel")).
							Style(style.Font("Menlo"), style.FontSize(16), style.FontFeatures("tnum"), style.Width(176))
						mygoui.PrimaryButton(t(s.tr, lang, "sync.pair.connectImport")).
							Label(t(s.tr, lang, "sync.pair.connectImport")).
							Disabled(func() bool {
								return receiveBusy.Get() || len(strings.ReplaceAll(strings.TrimSpace(receiveCode.Get()), " ", "")) < 6
							}).
							OnClick(func() {
								if receiveBusy.Peek() {
									return
								}
								code := strings.ReplaceAll(strings.TrimSpace(receiveCode.Peek()), " ", "")
								peerID := selectedPeerID.Peek()
								if peerID == "" && len(lanPeers.Peek()) > 0 {
									peerID = lanPeers.Peek()[0].DeviceID
								}
								receiveBusy.Set(true)
								receiveErr.Set("")
								s.runAsync(func() {
									ctx, cancel := context.WithTimeout(cardCtx, 20*time.Second)
									defer cancel()
									res, err := ps.ReusePeerConfig(ctx, domain.PeerReuseRequest{
										Source:         domain.PeerLAN,
										PeerDeviceID:   peerID,
										PairingCode:    code,
										SyncPassphrase: strings.TrimSpace(receivePass.Peek()),
										KeepSynced:     true,
									})
									s.post(func() {
										if cardCtx.Err() != nil {
											return
										}
										receiveBusy.Set(false)
										if err != nil {
											receiveErr.Set(t(s.tr, lang, "sync.found.reuseFailed", err.Error()))
											return
										}
										receiveCode.Set("")
										receivePass.Set("")
										mode.Set("idle")
										s.depGaps.Set(res.Gaps)
										s.depGapsDismissed.Set(false)
										s.providersRev.Set(s.providersRev.Peek() + 1)
										s.toast(t(s.tr, lang, "sync.pair.importedToast"))
									})
								})
							})
						mygoui.Button(t(s.tr, lang, "common.cancel")).
							Disabled(receiveBusy.Get).
							OnClick(func() {
								receiveCode.Set("")
								receiveErr.Set("")
								mode.Set("idle")
							})
					}, style.Gap(8), style.Wrap(true))

					mygoui.Show(func() bool { return receiveErr.Get() != "" }, func() {
						mygoui.Text(receiveErr.Get).Style(style.FontSize(12), style.Width(style.Fill), style.Dynamic(func() style.Attr {
							fg, _ := toneColors(mygoui.Current().Theme().Dark, toneDanger)
							return style.TextColor(fg)
						}))
					})
				})

			default:
				hRow(func() {
					mygoui.PrimaryButton(t(s.tr, lang, "sync.pair.send")).
						Label(t(s.tr, lang, "sync.pair.send")).
						OnClick(startSending)
					mygoui.Button(t(s.tr, lang, "sync.pair.receive")).
						Label(t(s.tr, lang, "sync.pair.receive")).
						OnClick(func() {
							receiveErr.Set("")
							mode.Set("receive")
							discoverLAN()
						})
				}, style.Gap(8), style.Wrap(true))
			}
		})
	})
}
