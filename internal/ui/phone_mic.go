package ui

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"log"
	"math"
	"strings"

	"github.com/egoist/mygo/style"
	mygoui "github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/domain"
)

// PhoneMicService is the direct, LAN-only phone microphone control surface
// injected into MainViewOptions. It may be nil when disabled or in headless tests.
type PhoneMicService interface {
	Connect(deviceID string) error
	Disconnect()
	Snapshot() domain.PhoneMicState
	Watch(context.Context) <-chan struct{}
	SetMuted(bool) error
}

func (s *appState) watchPhoneMic() {
	if s.opts.PhoneMic == nil {
		return
	}
	events := s.opts.PhoneMic.Watch(s.ctx)
	s.post(func() { s.phoneState.Set(s.opts.PhoneMic.Snapshot()) })
	if events == nil {
		return
	}
	go func() {
		for {
			select {
			case <-s.ctx.Done():
				return
			case _, ok := <-events:
				if !ok {
					return
				}
				s.post(func() {
					if !s.phoneBusy.Peek() {
						s.phoneState.Set(s.opts.PhoneMic.Snapshot())
					}
				})
			}
		}
	}()
}

func (s *appState) phoneAction(errorKey string, run func() error) {
	if s.opts.PhoneMic == nil || s.phoneBusy.Peek() {
		return
	}
	s.phoneBusy.Set(true)
	s.runAsync(func() {
		err := run()
		s.post(func() {
			s.phoneState.Set(s.opts.PhoneMic.Snapshot())
			s.phoneBusy.Set(false)
			if err != nil && errorKey != "" {
				s.toastError(s.TPeek(errorKey))
			}
		})
	})
}

func generatePhoneMicID() (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(raw[:]), nil
}

func formatPhoneMicHostInfo(st domain.PhoneMicState) string {
	host := strings.TrimSpace(st.HostName)
	var ips []string
	for _, ip := range st.LocalIPs {
		if trimmed := strings.TrimSpace(ip); trimmed != "" {
			ips = append(ips, trimmed)
		}
	}
	var parts []string
	if host != "" {
		parts = append(parts, host)
	}
	if len(ips) > 0 {
		parts = append(parts, strings.Join(ips, ", "))
	}
	return strings.Join(parts, " · ")
}

func (s *appState) persistPhoneMicID(deviceID string) {
	deviceID = strings.TrimSpace(deviceID)
	if deviceID == "" {
		return
	}
	cur := s.snap.Peek()
	if strings.TrimSpace(cur.Settings.PhoneMicID) == deviceID {
		return
	}
	s.settingsDraft.Update(func(cfg domain.Settings) domain.Settings {
		cfg.PhoneMicID = deviceID
		return cfg
	})
	if s.ctrl == nil {
		s.snap.Update(func(sn domain.AppSnapshot) domain.AppSnapshot {
			sn.Settings.PhoneMicID = deviceID
			return sn
		})
		return
	}
	next := cur.Settings
	next.PhoneMicID = deviceID
	s.runAsync(func() {
		if err := s.ctrl.UpdateSettings(s.ctx, next); err != nil {
			log.Printf("persist phone mic id: %v", err)
		}
	})
}

func (s *appState) connectPhoneMicWithID(deviceID string) {
	if s.opts.PhoneMic == nil || s.phoneBusy.Peek() {
		return
	}
	s.phoneBusy.Set(true)
	s.runAsync(func() {
		err := s.opts.PhoneMic.Connect(deviceID)
		st := s.opts.PhoneMic.Snapshot()
		s.post(func() {
			s.phoneState.Set(st)
			s.phoneBusy.Set(false)
			if err != nil {
				s.toastError(s.TPeek("phoneMic.connectError"))
				return
			}
			s.persistPhoneMicID(st.DeviceID)
		})
	})
}

func (s *appState) connectPhoneMic() {
	deviceID := strings.TrimSpace(s.phoneState.Peek().DeviceID)
	if deviceID == "" {
		deviceID = strings.TrimSpace(s.snap.Peek().Settings.PhoneMicID)
	}
	s.connectPhoneMicWithID(deviceID)
}

func (s *appState) rotatePhoneMicID() {
	newID, err := generatePhoneMicID()
	if err != nil {
		log.Printf("generate phone mic id: %v", err)
		s.toastError(s.TPeek("phoneMic.connectError"))
		return
	}
	s.connectPhoneMicWithID(newID)
}

func (s *appState) disconnectPhoneMic() {
	s.phoneAction("", func() error {
		s.opts.PhoneMic.Disconnect()
		return nil
	})
}

func (s *appState) setPhoneMicMuted(muted bool) {
	s.phoneAction("phoneMic.controlError", func() error {
		return s.opts.PhoneMic.SetMuted(muted)
	})
}

func audioDeviceName(s *appState, lang domain.Language, device domain.AudioDevice) string {
	if device.Remote {
		return t(s.tr, lang, "phoneMic.title")
	}
	return device.Name
}

// renderPhoneMicPanel renders the enterprise-clean, fixed-ID direct LAN phone
// microphone card for Home (collapsible when idle with a local mic) and Settings.
func renderPhoneMicPanel(s *appState, lang domain.Language, alwaysExpanded bool) {
	if s.opts.PhoneMic == nil {
		return
	}
	icons := getIcons()
	msg := func(key string, args ...any) string { return t(s.tr, lang, "phoneMic."+key, args...) }

	hasLocalMic := mygoui.NewMemo(func() bool {
		for _, device := range s.audioDevs.Get() {
			if !device.Remote && !device.Virtual {
				return true
			}
		}
		return false
	})
	expanded := mygoui.NewSignal(alwaysExpanded)

	shouldShowBody := func() bool {
		if alwaysExpanded || expanded.Get() || !hasLocalMic.Get() {
			return true
		}
		st := s.phoneState.Get()
		return st.Connected || st.Opening || st.Waiting || st.Invite != ""
	}

	effectiveDeviceID := func() string {
		if id := strings.TrimSpace(s.phoneState.Get().DeviceID); id != "" {
			return id
		}
		return strings.TrimSpace(s.snap.Get().Settings.PhoneMicID)
	}
	peekDeviceID := func() string {
		if id := strings.TrimSpace(s.phoneState.Peek().DeviceID); id != "" {
			return id
		}
		return strings.TrimSpace(s.snap.Peek().Settings.PhoneMicID)
	}

	mygoui.Column().Style(cardStyle, style.Gap(12)).Children(func() {
		// Card header: Icon + Title + Enterprise LAN Security Badge + Status + Optional Collapse Toggle
		mygoui.Row().Style(
			style.Direction(style.Horizontal),
			style.Align(style.Center),
			style.Justify(style.SpaceBetween),
			style.Gap(10),
		).Children(func() {
			mygoui.Row().Style(
				style.Direction(style.Horizontal),
				style.Align(style.Center),
				style.Gap(10),
				style.Grow(1),
				style.Width(0),
				style.Wrap(true),
			).Children(func() {
				mygoui.Box().Style(
					style.Width(34),
					style.Height(34),
					style.Radius(10),
					style.Align(style.Center),
					style.Justify(style.Center),
					style.NoShrink(true),
					style.Dynamic(func() style.Attr {
						tone := toneAccent
						if s.phoneState.Get().Connected {
							tone = toneSuccess
						}
						fg, bg := toneColors(mygoui.Current().Theme().Dark, tone)
						return style.Of(style.Background(bg), style.TextColor(fg))
					}),
				).Children(func() {
					mygoui.Icon(icons.phone).Style(style.Width(17), style.Height(17))
				})

				mygoui.Column().Style(style.Gap(3)).Children(func() {
					mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(8), style.Wrap(true)).Children(func() {
						mygoui.Text(msg("title")).Style(style.FontSize(14), style.FontWeight(style.Semibold))

						// Enterprise LAN-only security badge
						mygoui.Row().Style(
							pillBadgeBaseStyle,
							style.Dynamic(func() style.Attr {
								fg, bg := toneColors(mygoui.Current().Theme().Dark, toneSuccess)
								return style.Of(style.Background(bg), style.TextColor(fg))
							}),
						).Children(func() {
							mygoui.Icon(icons.shield).Style(style.Width(11), style.Height(11))
							mygoui.Text(msg("lanBadge")).Style(style.FontSize(11), style.FontWeight(style.Semibold), style.NoWrap(true))
						})
					})

					// Local host name & LAN IP info (e.g. "本机：elm.local · 192.168.1.10")
					mygoui.Show(func() bool { return formatPhoneMicHostInfo(s.phoneState.Get()) != "" }, func() {
						mygoui.Text(func() string {
							return msg("localHost", formatPhoneMicHostInfo(s.phoneState.Get()))
						}).Style(style.FontSize(11.5), style.FontFeatures("tnum"), style.TextColor(style.Palette.TextMuted))
					})

					// Fixed Device ID subtitle chip
					mygoui.Show(func() bool { return effectiveDeviceID() != "" }, func() {
						mygoui.Text(func() string {
							return msg("deviceId") + ": " + effectiveDeviceID()
						}).Style(style.FontSize(11.5), style.FontFeatures("tnum"), style.TextColor(style.Palette.TextMuted))
					})
				})
			})

			mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(8), style.NoShrink(true)).Children(func() {
				reactiveStatusBadge(func() string {
					st := s.phoneState.Get()
					switch {
					case st.Connected:
						return msg("connected")
					case st.Opening:
						return msg("opening")
					case st.Waiting || st.Invite != "":
						return msg("waiting")
					default:
						return msg("offline")
					}
				}, func() badgeTone {
					st := s.phoneState.Get()
					switch {
					case st.Connected:
						return toneSuccess
					case st.Opening || st.Waiting || st.Invite != "":
						return toneAccent
					default:
						return toneNeutral
					}
				})

				if !alwaysExpanded {
					mygoui.Show(func() bool {
						st := s.phoneState.Get()
						return hasLocalMic.Get() && !st.Connected && !st.Opening && !st.Waiting && st.Invite == ""
					}, func() {
						mygoui.Button(func() string {
							if expanded.Get() {
								return msg("hide")
							}
							return msg("show")
						}).Style(style.Padding(4, 10)).OnClick(func() {
							expanded.Set(!expanded.Peek())
						})
					})
				}
			})
		})

		mygoui.Show(shouldShowBody, func() {
			mygoui.Show(func() bool { return s.phoneState.Get().Connected }, func() {
				renderPhoneMicConnected(s, lang, msg, effectiveDeviceID, peekDeviceID)
			}, func() {
				mygoui.Show(func() bool { return s.phoneState.Get().Invite != "" }, func() {
					renderPhoneMicInvite(s, msg, effectiveDeviceID, peekDeviceID)
				}, func() {
					renderPhoneMicDisconnected(s, msg, effectiveDeviceID, peekDeviceID)
				})
			})

			mygoui.Show(func() bool { return s.phoneState.Get().ErrorKey != "" }, func() {
				mygoui.Row().Style(
					style.Padding(8, 12),
					style.Radius(8),
					style.BorderWidth(1),
					style.Dynamic(func() style.Attr {
						fg, bg := toneColors(mygoui.Current().Theme().Dark, toneDanger)
						return style.Of(style.Background(bg), style.BorderColor(fg.Alpha(0.35)))
					}),
				).Children(func() {
					mygoui.Text(func() string {
						return t(s.tr, lang, s.phoneState.Get().ErrorKey)
					}).Style(
						style.FontSize(12),
						style.FontWeight(style.Medium),
						style.TextColor(style.LightDark(lightTokens.Danger, darkTokens.Danger)),
					)
				})
			})
		})
	})
}

func renderPhoneMicDisconnected(s *appState, msg func(string, ...any) string, effectiveDeviceID, peekDeviceID func() string) {
	mygoui.Row().Style(
		subtleCardStyle,
		style.Direction(style.Horizontal),
		style.Align(style.Center),
		style.Justify(style.SpaceBetween),
		style.Gap(12),
		style.Wrap(true),
	).Children(func() {
		mygoui.Text(msg("disconnectedHint")).Style(mutedTextStyle, style.Grow(1), style.Width(0))
		mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(8), style.NoShrink(true)).Children(func() {
			mygoui.Show(func() bool { return effectiveDeviceID() != "" }, func() {
				mygoui.Button(msg("copyCode")).
					Label(msg("copyCode")).
					Style(style.Padding(5, 10)).
					OnClick(func() { s.copyText(peekDeviceID()) })
				mygoui.Button(msg("resetCode")).
					Label(msg("resetCode")).
					Style(style.Padding(5, 10)).
					Disabled(s.phoneBusy.Get).
					OnClick(s.rotatePhoneMicID)
			})
			mygoui.PrimaryButton(msg("connect")).
				Label(msg("connect")).
				Disabled(s.phoneBusy.Get).
				OnClick(s.connectPhoneMic)
		})
	})
}

func renderPhoneMicInvite(s *appState, msg func(string, ...any) string, effectiveDeviceID, peekDeviceID func() string) {
	mygoui.Row().Style(
		subtleCardStyle,
		style.Direction(style.Horizontal),
		style.Align(style.Center),
		style.Padding(14, 16),
		style.Gap(18),
	).Children(func() {
		// Crisp white rounded card frame around QR code
		mygoui.Box().Style(
			style.Padding(8),
			style.Radius(12),
			style.Background(style.Hex("#FFFFFF")),
			style.BorderWidth(1),
			style.BorderColor(style.LightDark(style.RGBA(15, 23, 42, 0.08), style.RGBA(255, 255, 255, 0.14))),
			style.NoShrink(true),
		).Children(func() {
			renderPhoneQR(s, msg("qr"))
		})

		mygoui.Column().Style(style.Grow(1), style.Width(0), style.Gap(10), style.Align(style.Start)).Children(func() {
			mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(8), style.Wrap(true)).Children(func() {
				mygoui.Show(func() bool { return effectiveDeviceID() != "" }, func() {
					reactiveStatusBadge(func() string {
						return "ID · " + effectiveDeviceID()
					}, func() badgeTone { return toneNeutral })
				})
				mygoui.Show(func() bool { return strings.TrimSpace(s.phoneState.Get().PeerIP) != "" }, func() {
					reactiveStatusBadge(func() string {
						return msg("peerIp", s.phoneState.Get().PeerIP)
					}, func() badgeTone { return toneInfo })
				})
			})

			mygoui.Text(msg("scanHint")).Style(mutedTextStyle)

			// Compact read-only LAN URL preview
			mygoui.Box().Style(
				style.Width(style.Fill),
				style.Padding(7, 10),
				style.Radius(7),
				style.Background(style.Palette.Surface),
				style.BorderWidth(1),
				style.BorderColor(style.Palette.Border),
			).Children(func() {
				mygoui.Text(func() string {
					return s.phoneState.Get().Invite
				}).Style(
					style.FontSize(11.5),
					style.FontFeatures("tnum"),
					style.TextColor(style.Palette.TextMuted),
					style.SingleLine(true),
					style.Ellipsis("…"),
				)
			})

			mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(8), style.Wrap(true)).Children(func() {
				mygoui.PrimaryButton(msg("copy")).
					Label(msg("copy")).
					OnClick(func() { s.copyText(s.phoneState.Peek().Invite) })
				mygoui.Show(func() bool { return effectiveDeviceID() != "" }, func() {
					mygoui.Button(msg("copyCode")).
						Label(msg("copyCode")).
						Style(style.Padding(5, 10)).
						OnClick(func() { s.copyText(peekDeviceID()) })
				})
				mygoui.Button(msg("resetCode")).
					Label(msg("resetCode")).
					Style(style.Padding(5, 10)).
					Disabled(s.phoneBusy.Get).
					OnClick(s.rotatePhoneMicID)
				mygoui.Button(msg("stop")).
					Label(msg("stop")).
					Disabled(s.phoneBusy.Get).
					OnClick(s.disconnectPhoneMic)
			})
		})
	})
}

func renderPhoneQR(s *appState, label string) {
	box := mygoui.Box().Label(label).Style(style.Width(136), style.Height(136), style.NoShrink(true))
	mygoui.Effect(func() {
		_ = s.phoneState.Get().Invite
		box.Repaint()
	})
	box.Draw(func(p *mygoui.Painter, rect mygoui.Rect) {
		p.Fill(rect, style.Hex("#FFFFFF"), 0)
		matrix := s.phoneState.Peek().QR
		if len(matrix) == 0 {
			return
		}
		cell := float32(math.Floor(float64(min(rect.W, rect.H) / float32(len(matrix)))))
		if cell < 1 {
			cell = 1
		}
		size := cell * float32(len(matrix))
		x := float32(math.Floor(float64(rect.X + (rect.W-size)/2)))
		y := float32(math.Floor(float64(rect.Y + (rect.H-size)/2)))
		ink := style.Hex("#0F172A")
		for row, modules := range matrix {
			for col, dark := range modules {
				if dark {
					p.Fill(mygoui.Rect{X: x + float32(col)*cell, Y: y + float32(row)*cell, W: cell, H: cell}, ink, 0)
				}
			}
		}
	})
}

func renderPhoneMicConnected(
	s *appState,
	lang domain.Language,
	msg func(string, ...any) string,
	effectiveDeviceID func() string,
	peekDeviceID func() string,
) {
	selected := mygoui.NewMemo(func() bool {
		devices := s.audioDevs.Get()
		id := s.snap.Get().Settings.AudioDeviceID
		for _, device := range devices {
			if device.Remote && (device.ID == id || (id == "" && device.Default)) {
				return true
			}
		}
		return false
	})

	mygoui.Column().Style(subtleCardStyle, style.Padding(12, 14), style.Gap(10)).Children(func() {
		// Peer LAN IP + Device ID + Stats row
		mygoui.Row().Style(
			style.Direction(style.Horizontal),
			style.Align(style.Center),
			style.Justify(style.SpaceBetween),
			style.Gap(8),
			style.Wrap(true),
		).Children(func() {
			mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(6), style.Wrap(true)).Children(func() {
				mygoui.Show(func() bool { return strings.TrimSpace(s.phoneState.Get().PeerIP) != "" }, func() {
					reactiveStatusBadge(func() string {
						return msg("peerIp", s.phoneState.Get().PeerIP)
					}, func() badgeTone { return toneInfo })
				})
				mygoui.Show(func() bool { return effectiveDeviceID() != "" }, func() {
					reactiveStatusBadge(func() string {
						return "ID · " + effectiveDeviceID()
					}, func() badgeTone { return toneNeutral })
				})
			})

			mygoui.Text(func() string {
				st := s.phoneState.Get()
				return msg("stats", st.Rate, st.Packets, int(math.Round(float64(st.Level)*100)))
			}).Style(style.FontSize(11.5), style.FontFeatures("tnum"), style.TextColor(style.Palette.TextMuted))
		})

		// Real-time segmented input level bar
		meterBox := mygoui.Box().
			Label(msg("inputLevel")).
			Style(
				style.Width(style.Fill),
				style.Height(24),
				style.Radius(7),
				style.Background(style.Palette.Surface),
				style.BorderWidth(1),
				style.BorderColor(style.Palette.Border),
			)
		mygoui.Effect(func() {
			_ = s.phoneState.Get().Level
			_ = s.phoneState.Get().Muted
			meterBox.Repaint()
		})
		meterBox.Draw(func(p *mygoui.Painter, r mygoui.Rect) {
			st := mygoui.Untrack(func() domain.PhoneMicState { return s.phoneState.Peek() })
			lvl := st.Level
			if st.Muted {
				lvl = 0
			}
			display := float32(math.Pow(float64(min(1, max(0, lvl))), 0.72))
			th := p.Theme()
			tk := TokensFor(th.Dark)
			const segs = 28
			gap := float32(3)
			padX := float32(8)
			padY := float32(5)
			availW := max(r.W-2*padX, 0)
			segW := max((availW-float32(segs-1)*gap)/float32(segs), 2)
			segH := max(r.H-2*padY, 4)
			lit := int(math.Round(float64(display) * segs))
			for i := 0; i < segs; i++ {
				col := th.Border
				if i < lit {
					switch {
					case i >= segs-4:
						col = tk.Danger
					case i >= segs-9:
						col = tk.Warning
					default:
						col = tk.Success
					}
				}
				x := r.X + padX + float32(i)*(segW+gap)
				p.Fill(mygoui.Rect{X: x, Y: r.Y + padY, W: segW, H: segH}, col, 2)
			}
		})

		// Action row: Use as Microphone / Active badge + Mute + Disconnect
		mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Justify(style.SpaceBetween), style.Gap(8), style.Wrap(true)).Children(func() {
			mygoui.Show(selected.Get, func() {
				statusBadge(msg("selected"), toneSuccess)
			}, func() {
				mygoui.PrimaryButton(msg("use")).
					Label(msg("use")).
					OnClick(func() {
						for _, device := range s.audioDevs.Peek() {
							if device.Remote {
								s.selectAudioDevice(device.ID, msg("title"))
								return
							}
						}
					})
			})

			mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(8), style.Wrap(true)).Children(func() {
				mygoui.Show(func() bool { return effectiveDeviceID() != "" }, func() {
					mygoui.Button(msg("copyCode")).
						Label(msg("copyCode")).
						Style(style.Padding(5, 10)).
						OnClick(func() { s.copyText(peekDeviceID()) })
				})
				mygoui.Button(msg("resetCode")).
					Label(msg("resetCode")).
					Style(style.Padding(5, 10)).
					Disabled(s.phoneBusy.Get).
					OnClick(s.rotatePhoneMicID)
				mygoui.Button(func() string {
					if s.phoneState.Get().Muted {
						return msg("unmute")
					}
					return msg("mute")
				}).
					Label(func() string {
						if s.phoneState.Get().Muted {
							return msg("unmute")
						}
						return msg("mute")
					}).
					Disabled(func() bool {
						return s.phoneBusy.Get() || !s.phoneState.Get().Control
					}).
					OnClick(func() {
						s.setPhoneMicMuted(!s.phoneState.Peek().Muted)
					})

				mygoui.Button(msg("disconnect")).
					Label(msg("disconnect")).
					Style(dangerButtonStyle).
					Disabled(s.phoneBusy.Get).
					OnClick(s.disconnectPhoneMic)
			})
		})
	})
}
