package ui

import (
	"fmt"
	"math"

	"github.com/egoist/mygo/style"
	mygoui "github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/domain"
)

func activeAudioDevice(devs []domain.AudioDevice, selectedID string) (domain.AudioDevice, bool) {
	if len(devs) == 0 {
		return domain.AudioDevice{}, false
	}
	if selectedID != "" {
		for _, d := range devs {
			if d.ID == selectedID {
				return d, true
			}
		}
	}
	for _, d := range devs {
		if d.Default {
			return d, true
		}
	}
	return devs[0], true
}

func micStatusSummary(devs []domain.AudioDevice, loaded bool, selectedID string, lang domain.Language) (string, badgeTone) {
	if !loaded {
		return trBi(lang, "Checking microphones…", "正在检测麦克风…"), toneNeutral
	}
	dev, ok := activeAudioDevice(devs, selectedID)
	if !ok {
		return trBi(lang, "No microphone detected", "未检测到麦克风"), toneWarning
	}
	if dev.Continuity {
		return trBi(lang, "iPhone Continuity: "+dev.Name, "iPhone 连续互通："+dev.Name), toneSuccess
	}
	return trBi(lang, "Ready: "+dev.Name, "已就绪："+dev.Name), toneSuccess
}

// renderNoMicHomeBanner shows a prominent actionable banner at the top of Home
// when no input microphone is detected (common on Mac mini / Mac Studio),
// guiding the user to connect their iPhone via Apple Continuity.
func renderNoMicHomeBanner(s *appState, lang domain.Language) {
	mygoui.Show(func() bool {
		return s.audioDevsLoaded.Get() && len(s.audioDevs.Get()) == 0
	}, func() {
		mygoui.Column().Style(
			cardStyle,
			style.Gap(10),
			style.Dynamic(func() style.Attr {
				fg, bg := toneColors(mygoui.Current().Theme().Dark, toneWarning)
				return style.Of(style.Background(bg), style.BorderColor(fg.Alpha(0.35)))
			}),
		).Children(func() {
			mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Justify(style.SpaceBetween), style.Gap(10)).Children(func() {
				mygoui.Column().Style(style.Gap(3), style.Grow(1), style.Width(0)).Children(func() {
					mygoui.Text(trBi(lang,
						"No microphone detected — use your iPhone via Continuity",
						"未检测到可用麦克风 — 可使用 iPhone 连续互通作为麦克风")).
						Style(style.FontSize(14), style.FontWeight(style.Semibold))
					mygoui.Text(trBi(lang,
						"No audio input device was found on this Mac. Connect a microphone or enable iPhone Continuity Camera to dictate right away.",
						"当前 Mac 没有可用的音频输入设备（常见于 Mac mini / Mac Studio）。可按引导开启 iPhone 连续互通麦克风，连接后将自动识别。")).
						Style(mutedTextStyle)
				})
				statusBadge(trBi(lang, "No Mic", "无麦克风"), toneWarning)
			})

			mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(8), style.Wrap(true)).Children(func() {
				mygoui.PrimaryButton(trBi(lang, "Set up iPhone Continuity", "使用 iPhone 连续互通")).
					Label("Set up iPhone Continuity").
					OnClick(s.openMicSettings)
				if s.opts.OpenSoundSettings != nil {
					mygoui.Button(trBi(lang, "Open Sound Settings", "打开声音设置")).
						Label("Open Sound Settings").
						OnClick(s.openSoundSettings)
				}
				mygoui.Button(trBi(lang, "Re-check Microphones", "重新检测")).
					Label("Re-check Microphones").
					OnClick(s.refreshAudioDevices)
			})
		})
	})
}

// renderMicMonitorPanel renders the live microphone health status, interactive
// real-time input level meter, and the iPhone Continuity setup assistant when
// no microphone is detected (or when the user opens the Continuity guide).
func renderMicMonitorPanel(s *appState, lang domain.Language, deviceIDFn func() string) {
	showGuideWhenMicExists := mygoui.NewSignal(false)

	mygoui.OnCleanup(func() {
		s.stopMicTest()
	})

	mygoui.Column().Style(subtleCardStyle, style.Gap(10)).Children(func() {
		// Status header + monitor toggle
		mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Justify(style.SpaceBetween), style.Gap(10)).Children(func() {
			mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(8), style.Grow(1), style.Width(0)).Children(func() {
				mygoui.Text(trBi(lang, "Microphone Status", "麦克风监测")).Style(style.FontSize(13), style.FontWeight(style.Semibold))
				reactiveStatusBadge(
					func() string {
						lbl, _ := micStatusSummary(s.audioDevs.Get(), s.audioDevsLoaded.Get(), deviceIDFn(), lang)
						return lbl
					},
					func() badgeTone {
						_, tn := micStatusSummary(s.audioDevs.Get(), s.audioDevsLoaded.Get(), deviceIDFn(), lang)
						return tn
					},
				)
			})

			mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(8), style.NoShrink(true)).Children(func() {
				mygoui.Button(func() string {
					if s.micTesting.Get() {
						return trBi(lang, "Stop Test", "停止监测")
					}
					return trBi(lang, "Test Microphone", "测试麦克风")
				}).
					Label("Test Microphone").
					Disabled(func() bool {
						return !s.micTesting.Get() && (!s.audioDevsLoaded.Get() || len(s.audioDevs.Get()) == 0)
					}).
					OnClick(func() {
						s.toggleMicTest(deviceIDFn())
					})
			})
		})

		// Real-time input level meter bar (shown when monitoring is active or has an error)
		mygoui.Show(func() bool { return s.micTesting.Get() }, func() {
			meterBox := mygoui.Box().Style(
				style.Width(style.Fill),
				style.Height(26),
				style.Radius(6),
				style.Background(style.Palette.Surface),
				style.BorderWidth(1),
				style.BorderColor(style.Palette.Border),
			)
			mygoui.Effect(func() {
				_ = s.micLevel.Get()
				meterBox.Repaint()
			})
			meterBox.Draw(func(p *mygoui.Painter, r mygoui.Rect) {
				lvl := mygoui.Untrack(func() float32 { return s.micLevel.Peek() })
				// Boost perceptual responsiveness for speech RMS values (typical speech RMS is 0.02–0.25).
				display := float32(math.Sqrt(float64(min(1, max(0, lvl*3.5)))))
				th := p.Theme()
				tk := TokensFor(th.Dark)
				const segs = 24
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

			mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Justify(style.SpaceBetween)).Children(func() {
				mygoui.Text(func() string {
					if s.micPeak.Get() >= 0.015 {
						return trBi(lang, "Audio signal detected — microphone is working properly.", "已检测到声音输入，麦克风工作正常。")
					}
					return trBi(lang, "Listening… speak into your microphone to verify input level.", "正在监测，请对着麦克风说几句话测试收音…")
				}).Style(mutedTextStyle)
				mygoui.Text(func() string {
					pct := int(math.Round(float64(min(1, max(0, s.micLevel.Get()*4))) * 100))
					return fmt.Sprintf("%d%%", pct)
				}).Style(style.FontSize(11), style.FontWeight(style.Medium), style.TextColor(style.Palette.TextMuted))
			})
		})

		mygoui.Show(func() bool { return s.micTestErr.Get() != "" }, func() {
			reactiveStatusBadge(s.micTestErr.Get, func() badgeTone { return toneDanger })
		})

		// Automatic iPhone Continuity setup assistant when no mic is found
		mygoui.Show(func() bool {
			return s.audioDevsLoaded.Get() && len(s.audioDevs.Get()) == 0
		}, func() {
			renderContinuityGuideContent(s, lang)
		}, func() {
			// When a microphone is already available, offer an unobtrusive toggle to view iPhone Continuity tips
			mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Justify(style.SpaceBetween)).Children(func() {
				mygoui.Text(trBi(lang, "Want to use your iPhone as a wireless microphone?", "想使用 iPhone 连续互通作为无线麦克风？")).Style(mutedTextStyle)
				mygoui.Button(func() string {
					if showGuideWhenMicExists.Get() {
						return trBi(lang, "Hide Guide", "收起引导")
					}
					return trBi(lang, "iPhone Continuity Guide", "查看 iPhone 连续互通引导")
				}).Style(style.Padding(4, 10)).OnClick(func() {
					showGuideWhenMicExists.Set(!showGuideWhenMicExists.Peek())
				})
			})
			mygoui.Show(showGuideWhenMicExists, func() {
				renderContinuityGuideContent(s, lang)
			})
		})
	})
}

func renderContinuityGuideContent(s *appState, lang domain.Language) {
	steps := []struct {
		num   string
		title string
		desc  string
	}{
		{
			num:   "1",
			title: trBi(lang, "Same Apple Account, Wi-Fi & Bluetooth", "登录同一 Apple 账号并开启 Wi-Fi 与蓝牙"),
			desc:  trBi(lang, "Sign in to the same Apple Account on both Mac and iPhone, and turn on Wi-Fi and Bluetooth on both devices.", "确保 Mac 与 iPhone 登录同一个 Apple 账号（开启双重认证），并同时打开两台设备的 Wi-Fi 和蓝牙。"),
		},
		{
			num:   "2",
			title: trBi(lang, "Enable Continuity Camera on iPhone", "在 iPhone 开启「连续互通相机」"),
			desc:  trBi(lang, "On iPhone, open Settings → General → AirPlay & Continuity → turn on Continuity Camera.", "在 iPhone 打开「设置 → 通用 → 隔空播放与连续互通」，开启「连续互通相机」。"),
		},
		{
			num:   "3",
			title: trBi(lang, "Place iPhone nearby (or plug in USB)", "将 iPhone 靠近 Mac 放稳（或用 USB 直连）"),
			desc:  trBi(lang, "Lock your iPhone and keep it stationary near your Mac, or connect via USB cable for an instant, rock-solid link.", "将 iPhone 锁屏静置在 Mac 附近（横向更易唤醒），或直接用 USB 数据线连接 Mac，连接最稳定且不耗电。"),
		},
		{
			num:   "4",
			title: trBi(lang, "Select iPhone in Sound Input & Re-check", "在系统声音输入中选择 iPhone 并重新检测"),
			desc:  trBi(lang, "Open macOS Sound Settings → Input to wake and select your iPhone microphone, then click Re-check below.", "点击下方「打开声音设置 → 输入」选中你的 iPhone 麦克风（可触发唤醒），Mypeless 会自动检测到它。"),
		},
	}

	mygoui.Column().Style(
		style.Padding(12, 14),
		style.Radius(8),
		style.BorderWidth(1),
		style.Gap(10),
		style.Dynamic(func() style.Attr {
			fg, bg := toneColors(mygoui.Current().Theme().Dark, toneAccent)
			return style.Of(style.Background(bg), style.BorderColor(fg.Alpha(0.3)))
		}),
	).Children(func() {
		mygoui.Text(trBi(lang,
			"How to use iPhone Continuity Microphone",
			"如何使用 iPhone 连续互通麦克风")).Style(style.FontSize(13), style.FontWeight(style.Semibold))

		mygoui.Column().Style(style.Gap(8)).Children(func() {
			for _, st := range steps {
				item := st
				mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Start), style.Gap(10)).Children(func() {
					mygoui.Box().Style(
						style.Width(20),
						style.Height(20),
						style.Radius(10),
						style.Align(style.Center),
						style.Justify(style.Center),
						style.NoShrink(true),
						style.Background(style.Palette.Accent),
						style.TextColor(style.Palette.AccentText),
					).Children(func() {
						mygoui.Text(item.num).Style(style.FontSize(11), style.FontWeight(style.Bold), style.TextColor(style.Palette.AccentText))
					})
					mygoui.Column().Style(style.Gap(2), style.Grow(1), style.Width(0)).Children(func() {
						mygoui.Text(item.title).Style(style.FontSize(12), style.FontWeight(style.Semibold))
						mygoui.Text(item.desc).Style(mutedTextStyle)
					})
				})
			}
		})

		mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(8), style.Wrap(true)).Children(func() {
			mygoui.PrimaryButton(trBi(lang, "Re-check Microphones", "重新检测麦克风")).
				Label("Continuity Re-check Microphones").
				OnClick(s.refreshAudioDevices)
			if s.opts.OpenSoundSettings != nil {
				mygoui.Button(trBi(lang, "Open Sound Settings", "打开声音设置")).
					Label("Continuity Open Sound Settings").
					OnClick(s.openSoundSettings)
			}
			if s.opts.OpenBluetoothSettings != nil {
				mygoui.Button(trBi(lang, "Open Bluetooth Settings", "打开蓝牙设置")).
					Label("Continuity Open Bluetooth Settings").
					OnClick(s.openBluetoothSettings)
			}
		})
	})
}
