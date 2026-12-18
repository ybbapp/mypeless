package ui

import (
	"time"

	"github.com/egoist/mygo/style"
	mygoui "github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/phonemic"
)

func trialLink(text string, click func()) {
	mygoui.Button(text).Style(style.Background(style.Transparent), style.BorderWidth(0), style.Padding(5, 6), style.FontSize(12), style.TextColor(style.Palette.TextMuted), style.Hover(style.TextColor(style.Palette.Accent))).OnClick(click)
}

func trialPeer(s *appState, lang domain.Language) string {
	name := s.phoneState.Get().ControllerName
	if name == "" {
		return t(s.tr, lang, "trial.phone.connectedFallback")
	}
	if runes := []rune(name); len(runes) > 16 {
		return string(runes[:15]) + "…"
	}
	return name
}

func renderTrialHeader(s *appState, lang domain.Language, switching, success *mygoui.Signal[bool], lost *mygoui.Signal[string], local func() bool, phase *mygoui.Signal[string]) {
	label := func(key string) string { return t(s.tr, lang, key) }
	mygoui.Row().Style(style.Align(style.Center), style.Gap(6)).Children(func() {
		introTitle(label("trial.title"))
		mygoui.Box().Style(style.Grow(1))
		mygoui.Show(func() bool { return s.phoneState.Get().Connected }, func() {
			reactiveStatusBadge(func() string {
				key := "trial.phone.connectedBadge"
				if local() {
					key = "trial.phonePromo.activeInput"
				}
				return "● " + t(s.tr, lang, key, trialPeer(s, lang))
			}, func() badgeTone { return toneSuccess })
			mygoui.Show(func() bool { return !local() && phase.Get() != "listening" && phase.Get() != "processing" }, func() { trialLink(label("trial.phone.switchDevice"), func() { switching.Set(true) }) })
		}, func() {
			mygoui.Show(func() bool { return success.Get() && lost.Get() != "" }, func() { trialLink(label("trial.phone.reconnect"), func() { switching.Set(true) }) })
		})
	})
}

func renderTrialRecheck(s *appState, lang domain.Language, switching *mygoui.Signal[bool]) {
	checked := mygoui.NewSignal(false)
	mygoui.Row().Style(style.Justify(style.Center), style.Align(style.Center)).Children(func() {
		mygoui.Show(switching, func() { trialLink(t(s.tr, lang, "trial.phone.back"), func() { switching.Set(false) }) }, func() {
			trialLink(t(s.tr, lang, "trial.phone.recheckMic"), func() {
				s.queryAudioDevices(func() {
					if !hasTrialMic(s.audioDevs.Peek()) && s.onboardingStep.Peek() == 1 {
						checked.Set(true)
						s.toast(t(s.tr, lang, "trial.phone.stillNoMic"))
					}
				})
			})
			mygoui.Show(checked, func() { trialLink(t(s.tr, lang, "dock.sound"), s.openSoundSettings) })
		})
	})
}

func renderTrialPromo(s *appState, lang domain.Language, expanded, success *mygoui.Signal[bool], lost *mygoui.Signal[string]) {
	label := func(key string) string { return t(s.tr, lang, "trial.phonePromo."+key) }
	mygoui.Column().Style(style.Width(style.Fill), style.Padding(10, 16), style.Gap(10), style.Radius(12), style.Background(currentTokens().CardSubtleBg), style.BorderWidth(1), style.Dynamic(func() style.Attr {
		if success.Get() {
			return style.BorderColor(style.Palette.Accent.Alpha(.3))
		}
		return style.BorderColor(currentTokens().BorderSubtle)
	})).Children(func() {
		mygoui.Show(func() bool { return s.phoneState.Get().Connected }, func() {
			mygoui.Row().Style(style.Align(style.Center)).Children(func() {
				mygoui.Text(func() string { return "✓ " + t(s.tr, lang, "trial.phonePromo.connectedBar", trialPeer(s, lang)) }).Style(style.TextColor(currentTokens().Success), style.Grow(1), style.Width(0))
				trialLink(t(s.tr, lang, "phoneMic.disconnect"), s.disconnectPhoneMic)
			})
		}, func() {
			mygoui.Row().Style(style.Align(style.Center), style.Gap(10)).Children(func() {
				mygoui.Icon(getIcons().phone).Style(style.Width(18), style.Height(18), style.TextColor(style.Palette.Accent))
				mygoui.Column().Style(style.Width(0), style.Grow(1), style.Gap(3)).Children(func() {
					mygoui.Text(func() string {
						if expanded.Get() {
							return label("titleExpanded")
						}
						return label("title")
					}).Style(style.FontWeight(style.Medium))
					mygoui.Show(func() bool { return !expanded.Get() }, func() {
						mygoui.Text(func() string {
							if lost.Get() != "" {
								return t(s.tr, lang, lost.Get())
							}
							return label("desc")
						}).Style(mutedTextStyle)
					})
				})
				mygoui.DynamicOn(expanded.Get, func(open bool) {
					key, arrow := "expand", getIcons().chevronDown
					if open {
						key, arrow = "collapse", getIcons().chevronUp
					}
					mygoui.Button("").Label(label(key)).Style(style.Background(style.Transparent), style.BorderWidth(0), style.TextColor(style.Palette.Accent)).OnClick(func() { expanded.Set(!open) }).Children(func() {
						mygoui.Row().Style(style.Align(style.Center), style.Gap(4)).Children(func() {
							mygoui.Text(label(key)).Style(style.TextColor(style.Palette.Accent))
							mygoui.Icon(arrow).Style(style.Width(16), style.Height(16), style.TextColor(style.Palette.Accent))
						})
					})
				})
			})
			mygoui.Show(expanded, func() { renderTrialPairing(s, lang, true, lost) })
		})
	})
}

const trialQRSize float32 = 132

func renderTrialPairing(s *appState, lang domain.Language, compact bool, lost *mygoui.Signal[string]) {
	label := func(key string) string { return t(s.tr, lang, "trial.phone."+key) }
	msg := func(key string, args ...any) string { return t(s.tr, lang, "phoneMic."+key, args...) }
	size := trialQRSize
	if compact {
		size = 104
	}
	st := s.opts.PhoneMic.Snapshot()
	if !st.Connected && !st.Waiting && !st.Opening && st.ErrorKey == "" && !s.phoneBusy.Peek() {
		s.post(func() {
			if s.onboardingStep.Peek() == 1 {
				s.connectPhoneMic()
			}
		})
	}
	zoom, confirm, slow := mygoui.NewSignal(false), mygoui.NewSignal(false), mygoui.NewSignal(false)
	renderPhoneMicQRDialog(s, msg, zoom)
	rotate := func() {
		if rotator, ok := s.phoneMicRotator(); ok {
			s.phoneAction("phoneMic.connectError", func() error {
				err := rotator.Rotate()
				if err == nil {
					s.post(func() { s.toast(label("qrRefreshed")) })
				}
				return err
			})
		}
	}
	mygoui.AlertDialog(confirm, msg("refreshQR"), msg("resetWarning"), mygoui.AlertButton{Label: t(s.tr, lang, "common.cancel")}, mygoui.AlertButton{Label: msg("confirmReset"), Destructive: true, OnClick: rotate})
	mygoui.DynamicOn(func() bool { return s.phoneState.Get().Opening }, func(open bool) {
		if slow.Peek() {
			s.post(func() { slow.Set(false) })
		}
		if open {
			mygoui.OnCleanup(s.uiCtx.After(5*time.Second, func() { slow.Set(true) }))
		}
	})
	state := func() string {
		st := s.phoneState.Get()
		if st.ErrorKey == "phoneMic.secretError" || st.ErrorKey == "phoneMic.deviceError" {
			return st.ErrorKey
		}
		if len(st.LocalIPs) == 0 {
			return "noLan"
		}
		if slow.Get() || st.ErrorKey == "phoneMic.signalError" {
			return "offline"
		}
		if st.Opening || st.Invite == "" || len(st.QR) == 0 {
			return "opening"
		}
		return "waiting"
	}
	mygoui.DynamicOn(state, func(mode string) {
		ready := mode == "waiting"
		if !ready && zoom.Peek() {
			s.post(func() { zoom.Set(false) })
		}
		mygoui.Row().Style(style.Gap(18), style.Align(style.Center), mygoui.Animate(&mygoui.Transition{Animation: mygoui.Snappy, Opacity: true}), style.Enter(style.Opacity(0))).Children(func() {
			mygoui.Column().Style(style.Align(style.Center), style.Gap(4), style.NoShrink(true)).Children(func() {
				if ready {
					mygoui.ButtonBase().Label(msg("qr")).OnClick(func() { zoom.Set(true) }).Style(style.Padding(10), style.Background(style.Hex("#FFFFFF")), style.Radius(12), style.BorderWidth(1), style.BorderColor(style.LightDark(style.RGBA(15, 23, 42, .08), style.RGBA(255, 255, 255, .14))), style.Hover(style.Scale(1.02), style.BorderColor(style.Palette.Accent))).Children(func() { renderPhoneQR(s, "", size) })
					if !compact {
						mygoui.Text(msg("clickToEnlarge")).Style(style.FontSize(11), style.TextColor(style.Palette.TextMuted))
					}
				} else {
					mygoui.Box().Style(style.Width(size), style.Height(size), style.Align(style.Center), style.Justify(style.Center)).Draw(func(p *mygoui.Painter, r mygoui.Rect) { p.StrokeDashed(r, style.Palette.Border, 12, 1) }).Children(func() {
						mygoui.Icon(getIcons().globe).Style(style.Width(28), style.Height(28), style.TextColor(style.Palette.TextMuted))
					})
				}
			})
			mygoui.Column().Style(style.Grow(1), style.Width(0), style.Gap(8), style.Align(style.Start)).Children(func() {
				switch mode {
				case "noLan", "offline":
					mygoui.Text(label(mode + "Title")).Style(style.TextColor(currentTokens().Warning))
					mygoui.Text(label(mode + "Desc")).Style(mutedTextStyle)
				case "phoneMic.secretError", "phoneMic.deviceError":
					mygoui.Text(t(s.tr, lang, mode)).Style(style.TextColor(currentTokens().Danger), style.Background(currentTokens().DangerSoft), style.Padding(6))
				default:
					mygoui.Row().Style(style.Width(style.Fill), style.Gap(7), style.Align(style.Center)).Children(func() {
						pulse := mygoui.NewTimeline(mygoui.TimelineOptions{Repeat: mygoui.RepeatForever, Alternate: true})
						opacity := pulse.Tween(mygoui.Tween{From: 0.55, To: 1, Duration: 900 * time.Millisecond})
						mygoui.Box().Style(style.Width(7), style.Height(7), style.Radius(4), style.Background(style.Palette.Accent), style.Dynamic(func() style.Attr { return style.Opacity(opacity.Get()) }))
						mygoui.Text(func() string {
							if lost.Get() != "" {
								return t(s.tr, lang, lost.Get())
							}
							return label(mode)
						}).Style(style.FontWeight(style.Medium), style.Width(0), style.Grow(1))
					})
					if compact {
						mygoui.Text(t(s.tr, lang, "trial.phonePromo.qrNote")).Style(mutedTextStyle)
					} else {
						mygoui.Text(label("lanNote")).Style(mutedTextStyle)
						mygoui.Text(func() string { return msg("localHost", formatPhoneMicHostInfo(s.phoneState.Get())) }).Style(mutedTextStyle, style.MaxLines(1))
					}
				}
				if !ready {
					if mode != "opening" {
						key := "common.retry"
						if mode == "noLan" {
							key = "permissions.recheck"
						}
						mygoui.Button(t(s.tr, lang, key)).Disabled(s.phoneBusy.Get).OnClick(s.connectPhoneMic)
					}
					return
				}
				if access, ok := s.opts.PhoneMic.(phoneAccess); ok {
					mygoui.DynamicOn(func() phonemic.Device {
						for _, d := range s.phoneDevices.Get() {
							if d.Status == phonemic.Pending {
								return d
							}
						}
						return phonemic.Device{}
					}, func(d phonemic.Device) {
						if d.Status != phonemic.Pending {
							return
						}
						mygoui.Row().Style(style.Width(style.Fill), style.Align(style.Center)).Children(func() {
							mygoui.Text(t(s.tr, lang, "trial.phone.pendingRequest", formatPhoneDeviceLabel(d, msg))).Style(style.Width(0), style.Grow(1), style.MaxLines(2))
							mygoui.PrimaryButton(msg("approve")).Disabled(s.phoneBusy.Get).OnClick(func() {
								s.phoneAction("phoneMic.deviceError", func() error { return access.ApproveDevice(d.DeviceID) })
							})
						})
					})
				}
				mygoui.Row().Style(style.Gap(8), style.Align(style.Center)).Children(func() {
					mygoui.Button(msg("copy")).OnClick(func() { s.writeClipboard(s.phoneState.Peek().Invite); s.toast(label("copied")) })
					if compact {
						trialLink(msg("clickToEnlarge"), func() { zoom.Set(true) })
					} else if _, ok := s.phoneMicRotator(); ok {
						trialLink(label("refreshQR"), func() {
							if len(s.phoneDevices.Peek()) > 0 || s.phoneState.Peek().Connected {
								confirm.Set(true)
							} else {
								rotate()
							}
						})
					}
					mygoui.Show(func() bool { return lost.Get() == "trial.phone.disconnectedDuring" }, func() { trialLink(label("rescan"), func() { lost.Set(""); zoom.Set(true) }) })
				})
			})
		})
	})
}
