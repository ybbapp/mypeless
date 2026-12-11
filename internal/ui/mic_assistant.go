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

// renderNoMicHomeBanner shows a prominent actionable banner at the top of Home
// when no physical input microphone is detected (including Macs that only have
// virtual audio loopback devices like eqMac or BlackHole).
func renderNoMicHomeBanner(s *appState, lang domain.Language) {
	mygoui.Show(func() bool {
		return s.audioDevsLoaded.Get() && !hasPhysicalMic(s.audioDevs.Get())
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
					mygoui.Text(func() string {
						if len(s.audioDevs.Get()) > 0 {
							return trBi(lang,
								"No physical microphone detected — scan for your iPhone via Continuity",
								"未检测到实体麦克风（仅有虚拟音频设备）— 扫描连接 iPhone 连续互通")
						}
						return trBi(lang,
							"No microphone detected — scan for your iPhone via Continuity",
							"未检测到可用麦克风 — 扫描连接 iPhone 连续互通")
					}).Style(style.FontSize(14), style.FontWeight(style.Semibold))

					mygoui.Text(func() string {
						if s.continuityHasReport.Get() {
							rep := s.continuityReport.Get()
							if len(rep.Devices) > 0 {
								return trBi(lang,
									fmt.Sprintf("Found %d Apple device(s) nearby (%s). Open the Continuity scanner to connect.", len(rep.Devices), rep.Devices[0].Name),
									fmt.Sprintf("已扫描到 %d 台 Apple 设备（如 %s），点击下方打开设备扫描器快速连接。", len(rep.Devices), rep.Devices[0].Name))
							}
						}
						return trBi(lang,
							"Scan nearby iPhone/iPad Continuity microphones or check macOS Sound Input settings.",
							"可实时扫描附近可连续互通的 iPhone / iPad，或打开系统声音设置唤醒麦克风。")
					}).Style(mutedTextStyle)
				})
				statusBadge(trBi(lang, "No Mic", "无实体麦克风"), toneWarning)
			})

			mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(8), style.Wrap(true)).Children(func() {
				mygoui.PrimaryButton(trBi(lang, "Scan iPhone Continuity", "扫描 iPhone 连续互通")).
					Label("Set up iPhone Continuity").
					OnClick(func() {
						s.openMicSettings()
						s.scanContinuity(false)
					})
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

// renderMicMonitorPanel renders live microphone health status, interactive
// real-time input level meter, and the live iPhone Continuity device scanner.
func renderMicMonitorPanel(s *appState, lang domain.Language, deviceIDFn func() string) {
	showScannerWhenMicExists := mygoui.NewSignal(false)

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

		// Real-time input level meter bar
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

		// Automatically show the interactive Continuity scanner when no physical mic exists
		mygoui.Show(func() bool {
			return s.audioDevsLoaded.Get() && !hasPhysicalMic(s.audioDevs.Get())
		}, func() {
			renderContinuityScannerPanel(s, lang)
		}, func() {
			mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Justify(style.SpaceBetween)).Children(func() {
				mygoui.Text(trBi(lang, "Use an iPhone or iPad as a Continuity wireless microphone", "使用 iPhone / iPad 连续互通麦克风")).Style(mutedTextStyle)
				mygoui.Button(func() string {
					if showScannerWhenMicExists.Get() {
						return trBi(lang, "Hide Scanner", "收起扫描器")
					}
					return trBi(lang, "Scan iPhone Continuity", "扫描 iPhone 连续互通设备")
				}).Label("Toggle Continuity Scanner").Style(style.Padding(4, 10)).OnClick(func() {
					next := !showScannerWhenMicExists.Peek()
					showScannerWhenMicExists.Set(next)
					if next {
						s.scanContinuity(false)
					}
				})
			})
			mygoui.Show(showScannerWhenMicExists, func() {
				renderContinuityScannerPanel(s, lang)
			})
		})
	})
}

func renderContinuityScannerPanel(s *appState, lang domain.Language) {
	showSteps := mygoui.NewSignal(false)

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
		// Header + Scan action bar
		mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Justify(style.SpaceBetween), style.Gap(8), style.Wrap(true)).Children(func() {
			mygoui.Column().Style(style.Gap(2), style.Grow(1), style.Width(0)).Children(func() {
				mygoui.Text(trBi(lang, "iPhone Continuity Device Scanner", "iPhone 连续互通设备扫描")).Style(style.FontSize(13), style.FontWeight(style.Semibold))
				mygoui.Text(func() string {
					if s.continuityScanning.Get() {
						return trBi(lang, "Scanning AVFoundation, CoreAudio, USB & Bluetooth devices…", "正在扫描连续互通音频、USB 与附近 Apple 设备…")
					}
					if s.continuityHasReport.Get() {
						rep := s.continuityReport.Get()
						return trBi(lang,
							fmt.Sprintf("Last scan %s · %d Apple device(s) found", rep.ScannedAt.Format("15:04:05"), len(rep.Devices)),
							fmt.Sprintf("上次扫描 %s · 发现 %d 台 Apple 设备", rep.ScannedAt.Format("15:04:05"), len(rep.Devices)))
					}
					return trBi(lang, "Scan this Mac to find ready or nearby iPhone Continuity microphones.", "点击扫描实时检测附近或已连接的 iPhone 连续互通设备。")
				}).Style(mutedTextStyle)
			})

			mygoui.PrimaryButton(func() string {
				if s.continuityScanning.Get() {
					return trBi(lang, "Scanning…", "扫描中…")
				}
				return trBi(lang, "Scan Devices", "扫描附近设备")
			}).
				Label("Scan Continuity Devices").
				Disabled(func() bool { return s.continuityScanning.Get() }).
				OnClick(func() { s.scanContinuity(true) })
		})

		// Live hardware prerequisite pills (Bluetooth, Wi-Fi, Physical Mic count)
		mygoui.Show(func() bool { return s.continuityHasReport.Get() }, func() {
			mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(8), style.Wrap(true)).Children(func() {
				reactiveStatusBadge(func() string {
					bt := s.continuityReport.Get().BluetoothOn
					if bt == nil {
						return trBi(lang, "Bluetooth: Unknown", "蓝牙：未知")
					}
					if *bt {
						return trBi(lang, "Bluetooth: On", "蓝牙：已开启")
					}
					return trBi(lang, "Bluetooth: Off", "蓝牙：未开启")
				}, func() badgeTone {
					bt := s.continuityReport.Get().BluetoothOn
					if bt == nil {
						return toneNeutral
					}
					if *bt {
						return toneSuccess
					}
					return toneDanger
				})

				reactiveStatusBadge(func() string {
					wf := s.continuityReport.Get().WiFiOn
					if wf == nil {
						return trBi(lang, "Wi-Fi: Unknown", "Wi-Fi：未知")
					}
					if *wf {
						return trBi(lang, "Wi-Fi: On", "Wi-Fi：已开启")
					}
					return trBi(lang, "Wi-Fi: Off", "Wi-Fi：未开启")
				}, func() badgeTone {
					wf := s.continuityReport.Get().WiFiOn
					if wf == nil {
						return toneNeutral
					}
					if *wf {
						return toneSuccess
					}
					return toneDanger
				})

				reactiveStatusBadge(func() string {
					rep := s.continuityReport.Get()
					if rep.PhysicalMicCount > 0 {
						return trBi(lang, fmt.Sprintf("Physical mics: %d", rep.PhysicalMicCount), fmt.Sprintf("实体麦克风：%d 个", rep.PhysicalMicCount))
					}
					if rep.VirtualMicCount > 0 {
						return trBi(lang, fmt.Sprintf("Physical mics: 0 (%d virtual)", rep.VirtualMicCount), fmt.Sprintf("实体麦克风：0（仅有 %d 个虚拟设备）", rep.VirtualMicCount))
					}
					return trBi(lang, "Physical mics: 0", "实体麦克风：0 个")
				}, func() badgeTone {
					if s.continuityReport.Get().PhysicalMicCount > 0 {
						return toneSuccess
					}
					return toneWarning
				})
			})
		})

		mygoui.Show(func() bool { return s.continuityErr.Get() != "" }, func() {
			reactiveStatusBadge(s.continuityErr.Get, func() badgeTone { return toneDanger })
		})

		// Discovered devices list
		mygoui.DynamicOn(func() int {
			if !s.continuityHasReport.Get() {
				return -1
			}
			// Re-render whenever scan timestamp or device count changes.
			rep := s.continuityReport.Get()
			return len(rep.Devices)*100000 + int(rep.ScannedAt.UnixNano()%99999)
		}, func(sig int) {
			if sig < 0 {
				return
			}
			rep := s.continuityReport.Peek()
			if len(rep.Devices) == 0 {
				mygoui.Column().Style(
					style.Padding(10, 12),
					style.Radius(6),
					style.Background(style.Palette.Surface),
					style.BorderWidth(1),
					style.BorderColor(style.Palette.Border),
					style.Gap(4),
				).Children(func() {
					mygoui.Text(trBi(lang, "No iPhone or iPad detected yet", "暂未扫描到 iPhone / iPad 设备")).Style(style.FontSize(12), style.FontWeight(style.Semibold))
					mygoui.Text(trBi(lang,
						"Make sure Continuity Camera is enabled on your iPhone, keep it locked nearby (or plug in via USB), then click Scan Devices again.",
						"请确认 iPhone 已开启「连续互通相机」并锁屏靠近 Mac（或直接插上 USB 数据线），再点击「扫描附近设备」。")).Style(mutedTextStyle)
				})
				return
			}

			mygoui.Column().Style(style.Gap(6)).Children(func() {
				for _, dev := range rep.Devices {
					d := dev
					statusText, statusTone, subHint := continuityDeviceDisplay(d, lang)

					mygoui.Row().Style(
						style.Direction(style.Horizontal),
						style.Align(style.Center),
						style.Justify(style.SpaceBetween),
						style.Gap(10),
						style.Padding(8, 12),
						style.Radius(7),
						style.Background(style.Palette.Surface),
						style.BorderWidth(1),
						style.BorderColor(style.Palette.Border),
					).Children(func() {
						mygoui.Column().Style(style.Gap(2), style.Grow(1), style.Width(0)).Children(func() {
							mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(8)).Children(func() {
								mygoui.Text(d.Name).Style(style.FontSize(13), style.FontWeight(style.Semibold))
								statusBadge(statusText, statusTone)
							})
							mygoui.Text(subHint).Style(mutedTextStyle)
						})

						mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(6), style.NoShrink(true)).Children(func() {
							if d.Status == ContinuityReady {
								mygoui.PrimaryButton(trBi(lang, "Use Microphone", "使用此麦克风")).
									Label("Use " + d.Name).
									Style(style.Padding(4, 10)).
									OnClick(func() {
										s.selectAudioDevice(d.ID, d.Name)
									})
							} else if s.opts.OpenSoundSettings != nil {
								mygoui.Button(trBi(lang, "Wake in Sound", "声音设置唤醒")).
									Label("Wake " + d.Name).
									Style(style.Padding(4, 10)).
									OnClick(s.openSoundSettings)
							}
						})
					})
				}
			})
		})

		// Action row + collapsible troubleshooting steps
		mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Justify(style.SpaceBetween), style.Gap(8), style.Wrap(true)).Children(func() {
			mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(8), style.Wrap(true)).Children(func() {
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

			mygoui.Button(func() string {
				if showSteps.Get() {
					return trBi(lang, "Hide Setup Tips", "收起排查步骤")
				}
				return trBi(lang, "Setup Tips", "排查步骤")
			}).Label("Toggle Continuity Tips").Style(style.Padding(4, 10)).OnClick(func() {
				showSteps.Set(!showSteps.Peek())
			})
		})

		mygoui.Show(showSteps, func() {
			renderContinuitySetupSteps(lang)
		})
	})
}

func continuityDeviceDisplay(d ContinuityDevice, lang domain.Language) (string, badgeTone, string) {
	switch d.Status {
	case ContinuityReady:
		return trBi(lang, "Ready", "已就绪可用"), toneSuccess,
			trBi(lang, "Continuity microphone active — click Use Microphone to switch immediately.", "连续互通麦克风已就绪，点击「使用此麦克风」立即切换。")
	case ContinuityUSBConnected:
		return trBi(lang, "USB Connected", "USB 已连接 · 待激活"), toneWarning,
			trBi(lang, "Detected via USB cable. Open Sound Settings → Input to activate as microphone, then re-scan.", "已检测到 USB 连接，在系统「声音 → 输入」选中即可激活，随后点击重新扫描。")
	case ContinuityCameraOnly:
		return trBi(lang, "Camera Only", "仅检测到相机"), toneWarning,
			trBi(lang, "Continuity Camera is visible; open Sound Settings → Input to wake audio input.", "已发现连续互通相机，打开「声音 → 输入」即可唤醒麦克风。")
	default:
		return trBi(lang, "Known Device · Standby", "已知设备 · 待唤醒"), toneNeutral,
			trBi(lang, "Paired Apple device. Lock iPhone nearby (or connect USB) with Continuity Camera on, then scan again.", "已关联的 Apple 设备：请确认开启「连续互通相机」，锁屏靠近 Mac（或插 USB）后重新扫描。")
	}
}

func renderContinuitySetupSteps(lang domain.Language) {
	steps := []struct {
		num   string
		title string
		desc  string
	}{
		{
			num:   "1",
			title: trBi(lang, "Same Apple Account, Wi-Fi & Bluetooth", "同一 Apple 账号 + Wi-Fi 与蓝牙"),
			desc:  trBi(lang, "Sign in to the same Apple Account on Mac and iPhone, with Wi-Fi and Bluetooth on.", "Mac 与 iPhone 登录同一 Apple 账号（开启双重认证），两台设备均开启 Wi-Fi 和蓝牙。"),
		},
		{
			num:   "2",
			title: trBi(lang, "Enable Continuity Camera on iPhone", "在 iPhone 开启「连续互通相机」"),
			desc:  trBi(lang, "iPhone: Settings → General → AirPlay & Continuity → Continuity Camera ON.", "在 iPhone「设置 → 通用 → 隔空播放与连续互通」中开启「连续互通相机」。"),
		},
		{
			num:   "3",
			title: trBi(lang, "Lock iPhone nearby or plug in USB", "锁屏靠近 Mac 或 USB 直连"),
			desc:  trBi(lang, "Keep iPhone locked and stationary near Mac, or connect via USB cable for instant discovery.", "将 iPhone 锁屏静置在 Mac 附近，或直接插 USB 数据线连接 Mac（最稳定）。"),
		},
	}

	mygoui.Column().Style(
		style.Padding(10, 12),
		style.Radius(6),
		style.Background(style.Palette.Surface),
		style.BorderWidth(1),
		style.BorderColor(style.Palette.Border),
		style.Gap(8),
	).Children(func() {
		for _, st := range steps {
			item := st
			mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Start), style.Gap(8)).Children(func() {
				mygoui.Box().Style(
					style.Width(18),
					style.Height(18),
					style.Radius(9),
					style.Align(style.Center),
					style.Justify(style.Center),
					style.NoShrink(true),
					style.Background(style.Palette.Accent),
				).Children(func() {
					mygoui.Text(item.num).Style(style.FontSize(10), style.FontWeight(style.Bold), style.TextColor(style.Palette.AccentText))
				})
				mygoui.Column().Style(style.Gap(1), style.Grow(1), style.Width(0)).Children(func() {
					mygoui.Text(item.title).Style(style.FontSize(12), style.FontWeight(style.Semibold))
					mygoui.Text(item.desc).Style(mutedTextStyle)
				})
			})
		}
	})
}
