package ui

import (
	"fmt"
	"math"

	"github.com/egoist/mygo/style"
	mygoui "github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/domain"
)

func hasPhysicalMic(devs []domain.AudioDevice) bool {
	for _, d := range devs {
		if !d.Virtual {
			return true
		}
	}
	return false
}

func firstPhysicalMic(devs []domain.AudioDevice) (domain.AudioDevice, bool) {
	for _, d := range devs {
		if !d.Virtual && d.Default {
			return d, true
		}
	}
	for _, d := range devs {
		if !d.Virtual {
			return d, true
		}
	}
	return domain.AudioDevice{}, false
}

func isPhoneMicConnected(s *appState) bool {
	return s.opts.PhoneMic != nil && s.phoneState.Get().Connected
}

func hasNoMicOrPhone(s *appState) bool {
	return s.audioDevsLoaded.Get() && !hasPhysicalMic(s.audioDevs.Get()) && !isPhoneMicConnected(s)
}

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
	if dev.Virtual {
		return trBi(lang, "Virtual device only: "+dev.Name, "仅检测到虚拟设备："+dev.Name), toneWarning
	}
	return trBi(lang, "Ready: "+dev.Name, "已就绪："+dev.Name), toneSuccess
}

// renderNoMicHomeBanner shows a compact warning banner at the top of Home
// only when no physical microphone is detected and no LAN phone mic is connected.
func renderNoMicHomeBanner(s *appState, lang domain.Language) {
	mygoui.Show(func() bool {
		return hasNoMicOrPhone(s)
	}, func() {
		mygoui.Row().Style(
			cardStyle,
			style.Direction(style.Horizontal),
			style.Align(style.Center),
			style.Justify(style.SpaceBetween),
			style.Gap(12),
			style.Dynamic(func() style.Attr {
				fg, bg := toneColors(mygoui.Current().Theme().Dark, toneWarning)
				return style.Of(style.Background(bg), style.BorderColor(fg.Alpha(0.35)))
			}),
		).Children(func() {
			mygoui.Column().Style(style.Gap(3), style.Grow(1), style.Width(0)).Children(func() {
				mygoui.Text(trBi(lang,
					"No physical microphone detected",
					"未检测到实体麦克风")).Style(style.FontSize(14), style.FontWeight(style.Semibold))
				mygoui.Text(trBi(lang,
					"Pair your phone as a LAN microphone below, or connect a microphone in macOS Sound Settings.",
					"可在下方将手机配对为局域网无线麦克风，或在系统声音设置中连接麦克风。")).Style(mutedTextStyle)
			})

			mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(8), style.NoShrink(true)).Children(func() {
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

// renderMicLevelMeter renders the live real-time segmented microphone level bar
// while microphone testing is active.
func renderMicLevelMeter(s *appState, lang domain.Language) {
	mygoui.Show(func() bool { return s.micTesting.Get() }, func() {
		mygoui.Column().Style(subtleCardStyle, style.Gap(6)).Children(func() {
			meterBox := mygoui.Box().Style(
				style.Width(style.Fill),
				style.Height(24),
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
					return trBi(lang, "Listening… speak into your microphone to verify input level.", "正在试音，请对着麦克风说几句话…")
				}).Style(mutedTextStyle)
				mygoui.Text(func() string {
					pct := int(math.Round(float64(min(1, max(0, s.micLevel.Get()*4))) * 100))
					return fmt.Sprintf("%d%%", pct)
				}).Style(style.FontSize(11), style.FontWeight(style.Medium), style.TextColor(style.Palette.TextMuted))
			})
		})
	})

	mygoui.Show(func() bool { return s.micTestErr.Get() != "" }, func() {
		reactiveStatusBadge(s.micTestErr.Get, func() badgeTone { return toneDanger })
	})
}

// renderMicMonitorPanel renders a compact live microphone status & test toggle
// strip for onboarding.
func renderMicMonitorPanel(s *appState, lang domain.Language, deviceIDFn func() string) {
	mygoui.OnCleanup(func() {
		s.stopMicTest()
	})

	mygoui.Column().Style(subtleCardStyle, style.Gap(10)).Children(func() {
		mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Justify(style.SpaceBetween), style.Gap(10)).Children(func() {
			mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(8), style.Grow(1), style.Width(0)).Children(func() {
				mygoui.Text(t(s.tr, lang, "settings.audioInput")).Style(style.FontSize(13), style.FontWeight(style.Semibold))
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

			mygoui.Button(func() string {
				if s.micTesting.Get() {
					return t(s.tr, lang, "settings.micTestStop")
				}
				return t(s.tr, lang, "settings.micTestStart")
			}).
				Label("Test Microphone").
				Disabled(func() bool {
					return !s.micTesting.Get() && (!s.audioDevsLoaded.Get() || len(s.audioDevs.Get()) == 0)
				}).
				OnClick(func() {
					s.toggleMicTest(deviceIDFn())
				})
		})

		renderMicLevelMeter(s, lang)
	})
}
