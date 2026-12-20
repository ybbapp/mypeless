package mobileapp

import (
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

var accent = s.Hex("#3969e9")

func row(content func()) {
	ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center), s.NoShrink(true)).Children(content)
}

func button(title string, action func()) ui.Element {
	return ui.Box().Role(ui.RoleButton).Label(title).OnClick(action).Style(
		s.Height(44), s.Grow(1), s.Basis(0), s.Padding(0, 6),
		s.Background(s.Palette.Surface), s.Radius(15),
		s.Align(s.Center), s.Justify(s.Center),
		s.FontSize(15), s.FontWeight(s.Semibold), s.TextAlign(s.Center), s.LineHeight(1.15),
	).Children(func() {
		ui.Text(title).Style(s.MaxLines(1), s.TextAlign(s.Center))
	})
}

func primary(title string, action func()) {
	button(title, action).Style(s.Background(accent), s.TextColor(s.RGB(255, 255, 255)), s.Height(62), s.Radius(21), s.FontSize(16))
}

// Rebuild only the controls whose structure changed. A mic update also
// increments revision while a finger may still be holding a key.
func watch[K comparable](remote *app, key func() K, render func()) {
	ui.DynamicOn(func() K { remote.revision.Get(); return key() }, func(K) { render() })
}

func (remote *app) dynamic(render func()) { ui.DynamicOn(remote.revision.Get, func(int) { render() }) }

func (remote *app) view() {
	context := ui.Current()
	remote.now = context.Now
	remote.applyTheme(context)
	safeArea := context.SafeArea()
	// The system can hide its IME while leaving the text client focused.
	ui.Watch(func() bool { return safeArea.Get().Bottom > 90 }, func(covered, wasCovered bool) {
		if wasCovered && !covered {
			remote.dismissKeyboard()
		}
	})
	if remote.handset != nil {
		remote.handset.sheet()
	}
	ui.DynamicOn(func() bool { remote.revision.Get(); return remote.blackout }, func(black bool) {
		if !black {
			size := context.Size()
			ui.DynamicOn(func() bool {
				remote.revision.Get()
				v := &remote.desktop
				bounds := size.Get()
				if bounds.Width <= bounds.Height {
					v.exitLandscape = false
				}
				return v.open && (v.full || (bounds.Width > bounds.Height && !v.exitLandscape))
			}, func(full bool) {
				remote.dismissKeyboard()
				if full {
					remote.desktopViewport(true, nil)
				} else {
					remote.content()
				}
			})
			return
		}
		safe := context.SafeArea()
		ui.Box().Role(ui.RoleButton).Label("轻触唤醒").OnClick(func() {
			remote.blackout = false
			remote.suppressUntil = context.Now().Add(350 * time.Millisecond)
			remote.refresh()
		}).Style(s.Grow(1), s.Background(s.Hex("#000000")), s.Align(s.Center), s.Justify(s.Center), s.Dynamic(func() s.Attr { in := safe.Get(); return s.Margin(-in.Top, -in.Right, -in.Bottom, -in.Left) })).Children(func() {
			remote.dynamic(func() {
				ui.Column().Style(s.Align(s.Center), s.Gap(8)).Children(func() {
					label := "● 正在收音 · 局域网直连"
					if text := remote.micBlockedText(); text != "" {
						label = "● " + text
					} else if remote.reconnecting {
						label = "● 正在重连…"
					} else if remote.muted {
						label = "● 已静音"
					}
					ui.Text(label).Style(s.TextColor(s.Hex("#525252")), s.FontSize(14), s.FontWeight(s.Semibold))
					hostLabel := remote.info.HostName
					if remote.info.ConnectedIP != "" {
						if hostLabel != "" {
							hostLabel += " · " + remote.info.ConnectedIP
						} else {
							hostLabel = remote.info.ConnectedIP
						}
					}
					if hostLabel != "" {
						ui.Text(hostLabel).Style(s.TextColor(s.Hex("#3d3d3d")), s.FontSize(12))
					}
					ui.Text("轻点任意位置唤醒").Style(s.TextColor(s.Hex("#333333")), s.FontSize(12))
				})
			})
		})
	})
}

func (remote *app) applyTheme(context *ui.Context) {
	switch remote.prefs.Theme {
	case "dark":
		context.SetTheme(ui.DarkTheme())
	case "light":
		context.SetTheme(ui.LightTheme())
	default:
		context.SetTheme(nil)
	}
	remote.dark = context.Theme().Dark
}

func (remote *app) closeHostMenu() {
	if !remote.hostMenuOpen {
		return
	}
	remote.hostMenuOpen = false
	remote.refresh()
}

func (remote *app) toggleHostMenu() {
	if remote.hostMenuOpen {
		remote.hostMenuOpen = false
		remote.pad.haptic.Selection()
		remote.refresh()
		return
	}
	remote.dismissKeyboard()
	remote.setTools("")
	remote.hostMenuOpen = true
	remote.pad.haptic.Selection()
	remote.refresh()
}

func (remote *app) content() {
	context := ui.Current()
	remote.lastActivity = context.Now()
	size := context.Size()
	ui.Column().OnTouch(func(ui.Touch) { remote.lastActivity = context.Now() }).Style(s.Width(s.Fill), s.Height(s.Fill), s.Dynamic(func() s.Attr {
		gap, pad := float32(8), float32(10)
		if remote.keyboardOpen.Get() {
			gap, pad = 2, 2
		}
		return s.Of(s.Background(composerColor(context.Theme().Dark, "#0B0F14", "#F3F6F9")), s.Gap(gap), s.Padding(pad, 12))
	})).Children(func() {
		type header struct {
			connected, reconnecting, settings, recent, dark, hover, control, menuOpen bool
			host, status, banners, activeHost, ip                                     string
		}
		watch(remote, func() header {
			return header{remote.connected, remote.reconnecting, remote.settings, len(remote.recent) > 0, context.Theme().Dark, remote.dropHover, remote.hasControl(), remote.hostMenuOpen, remote.info.HostName, remote.status, strings.Join(remote.versions.banners(remote.info), "\x00"), remote.cluster.ActiveHostID, remote.info.ConnectedIP}
		}, func() {
			name := "Mypeless Remote"
			if remote.connected {
				name = "已连接 · " + remote.info.HostName
				if remote.info.HostName == "" {
					name = "已连接"
				}
				if remote.reconnecting {
					name = "重连中…"
				}
			} else if len(remote.recent) > 0 {
				name = "未连接"
			}
			if remote.settings {
				name = "设置"
			}
			theme := "深色"
			themeIcon := "moon"
			if context.Theme().Dark {
				theme = "浅色"
				themeIcon = "sun"
			}
			showRight := remote.connected || len(remote.recent) > 0 || remote.settings
			showCapsule := !remote.settings && (remote.connected || len(remote.recent) > 0)
			ui.Row().KeepFocus().Style(s.Width(s.Fill), s.Height(40), s.NoShrink(true), s.Align(s.Center), s.Gap(8)).Children(func() {
				iconButton(theme, themeIcon, s.Palette.Text, func() {
					remote.prefs.Theme = "dark"
					if context.Theme().Dark {
						remote.prefs.Theme = "light"
					}
					remote.applyTheme(context)
					remote.savePreferences()
				}).Style(s.Width(38), s.Basis(38), s.Height(36), s.Grow(0), s.Radius(12))
				ui.Box().KeepFocus().Style(s.Grow(1), s.Basis(0), s.Align(s.Center), s.Justify(s.Center), s.MinWidth(0)).Children(func() {
					if !showCapsule {
						ui.Text(name).Style(s.TextAlign(s.Center), s.MaxLines(1), s.FontSize(17), s.FontWeight(s.Semibold))
						return
					}
					dark := context.Theme().Dark
					dotColor := composerColor(dark, "#94A3B8", "#64748B")
					if remote.reconnecting {
						dotColor = composerColor(dark, "#F59E0B", "#D97706")
					} else if remote.connected {
						dotColor = composerColor(dark, "#10B981", "#059669")
					}
					pillBg := composerColor(dark, "#181C24", "#FFFFFF")
					pillBorder := composerColor(dark, "#F8FAFC", "#0F172A").Alpha(.11)
					if remote.hostMenuOpen {
						pillBorder = accent.Alpha(.50)
					}
					rot := float32(0)
					if remote.hostMenuOpen {
						rot = 180
					}
					ui.Row().KeepFocus().Role(ui.RoleButton).Label(name).OnClick(func() {
						remote.lastActivity = context.Now()
						remote.toggleHostMenu()
					}).Style(
						s.Height(34), s.Padding(0, 12), s.Gap(6), s.MaxWidth(s.Fill),
						s.Radius(17), s.Background(pillBg), s.BorderWidth(1), s.BorderColor(pillBorder),
						s.Align(s.Center), s.Justify(s.Center),
						s.Pressed(s.Scale(.96)),
						ui.Animate(&ui.Transition{Pose: true, Animation: ui.Animation{Duration: 90 * time.Millisecond}}),
					).Children(func() {
						ui.Box().Style(s.Width(7), s.Height(7), s.Radius(4), s.Background(dotColor), s.NoShrink(true))
						ui.Text(name).Style(s.FontSize(14), s.FontWeight(s.Semibold), s.MaxLines(1), s.SingleLine(true), s.Ellipsis("…"), s.Shrink(1))
						ui.Box().Style(s.Width(12), s.Height(12), s.NoShrink(true), s.Rotate(rot)).Draw(func(p *ui.Painter, r ui.Rect) {
							drawIcon(p, r, "chevron-down", s.Palette.TextMuted)
						})
					})
				})
				if showRight {
					label, icon := "设置", "gear"
					if remote.settings {
						label, icon = "返回", "back"
					}
					iconButton(label, icon, s.Palette.Text, func() {
						remote.closeHostMenu()
						remote.closeScreen()
						remote.dismissKeyboard()
						remote.settings = !remote.settings
						if remote.settings {
							remote.refreshNativeStatus()
						}
						remote.refresh()
					}).Style(s.Width(38), s.Basis(38), s.Height(36), s.Grow(0), s.Radius(12))
				} else {
					ui.Box().Style(s.Width(38), s.Basis(38), s.Height(36), s.Grow(0))
				}
			})
			if remote.reconnecting {
				ui.Text("连接中断，正在自动重连…").Style(s.TextColor(accent), s.FontWeight(s.Semibold))
			}
			ui.Show(func() bool { return !remote.keyboardOpen.Get() }, func() {
				for _, message := range remote.versions.banners(remote.info) {
					ui.Text(message).Style(s.Width(s.Fill), s.FontSize(14), s.Padding(9), s.Background(s.Hex("#ffdf96")), s.TextColor(s.Hex("#573400")), s.Radius(12))
				}
			})
			if remote.dropHover {
				title := "松手发送到电脑输入框"
				sub := "支持 iOS 截图悬浮窗、相册图片与文件（单文件最大 25 MB）"
				bg := accent
				if !remote.connected || remote.reconnecting {
					title = "请先连接电脑再拖入文件"
					sub = "连接后再将截图或文件拖入此页面"
					bg = s.Hex("#64748b")
				} else if !remote.hasControl() {
					title = "当前未持有控制权"
					sub = "请先点击「请求控制」后再拖入文件"
					bg = s.Hex("#d97706")
				}
				ui.Column().Style(s.Width(s.Fill), s.Padding(16, 14), s.Background(bg), s.Radius(18), s.Align(s.Center), s.Justify(s.Center), s.Gap(4), s.NoShrink(true)).Children(func() {
					ui.Text(title).Style(s.FontSize(16), s.FontWeight(s.Bold), s.TextColor(s.RGB(255, 255, 255)), s.TextAlign(s.Center))
					ui.Text(sub).Style(s.FontSize(12), s.TextColor(s.RGB(255, 255, 255).Alpha(0.86)), s.TextAlign(s.Center))
				})
			}
			if remote.status != "" {
				ui.Text(remote.status).KeepFocus().Style(s.TextColor(s.Palette.TextMuted), s.Background(s.Palette.Surface), s.FontSize(14), remote.statusPosition(82))
			}
		})
		ui.DynamicOn(func() string {
			remote.revision.Get()
			if remote.settings || remote.backgrounded || remote.scanner != nil || (remote.connected && !remote.hostMenuOpen) {
				return ""
			}
			return strings.Join(remote.recent, "\n")
		}, func(links string) {
			if links != "" {
				remote.watchHosts()
			}
		})
		ui.DynamicOn(func() string {
			remote.revision.Get()
			if remote.settings {
				return "settings"
			}
			if remote.connected {
				return "pad"
			}
			return "pair"
		}, func(page string) {
			switch page {
			case "pair":
				remote.dynamic(remote.pairingPage)
			case "settings":
				ui.ScrollView().Style(s.Width(s.Fill), s.Grow(1)).Children(func() { ui.Column().Style(s.Gap(10)).Children(func() { remote.dynamic(remote.preferences) }) })
			case "pad":
				ui.Column().KeepFocus().Style(s.Width(s.Fill), s.NoShrink(true), s.Gap(4)).Children(remote.sessionBar)
				remote.stage()
				ui.DynamicOn(func() bool { remote.revision.Get(); return remote.prefs.OLEDAutoBlackout }, func(enabled bool) {
					if enabled {
						remote.autoBlackout()
					}
				})
				ui.Show(func() bool { remote.revision.Get(); return !remote.reconnecting && remote.hasControl() }, func() {
					ui.Show(func() bool { return !remote.keyboardOpen.Get() }, func() {
						watch(remote, func() [8]application { var apps [8]application; copy(apps[:], remote.pad.apps); return apps }, remote.appsBar)
					})
					remote.actions()
				})
			}
		})
		remote.hostDropdown(size)
	})
}

func osIconBadge(osKind string) {
	tint := accent
	bg := accent.Alpha(0.14)
	if osKind == "windows" {
		tint = s.Hex("#0284c7")
		bg = tint.Alpha(0.14)
	} else if osKind == "linux" {
		tint = s.Hex("#ea580c")
		bg = tint.Alpha(0.14)
	}
	ui.Box().Style(s.Width(42), s.Height(42), s.Radius(13), s.Background(bg), s.NoShrink(true)).Draw(func(painter *ui.Painter, rect ui.Rect) {
		cx := rect.X + rect.W/2
		cy := rect.Y + rect.H/2
		switch osKind {
		case "windows":
			// Clean 4-pane Windows logo grid.
			gap := float32(2.5)
			cell := float32(7.5)
			left := cx - cell - gap/2
			top := cy - cell - gap/2
			painter.Fill(ui.Rect{X: left, Y: top, W: cell, H: cell}, tint, 1.5)
			painter.Fill(ui.Rect{X: cx + gap/2, Y: top, W: cell, H: cell}, tint, 1.5)
			painter.Fill(ui.Rect{X: left, Y: cy + gap/2, W: cell, H: cell}, tint, 1.5)
			painter.Fill(ui.Rect{X: cx + gap/2, Y: cy + gap/2, W: cell, H: cell}, tint, 1.5)
		case "macos":
			// Sleek MacBook / Mac display silhouette.
			screen := ui.Rect{X: cx - 10, Y: cy - 8, W: 20, H: 13}
			painter.Border(screen, tint, 2, 2.5)
			painter.Fill(ui.Rect{X: cx - 13, Y: cy + 6.5, W: 26, H: 2.2}, tint, 1.1)
		default:
			// Clean desktop monitor + stand silhouette.
			screen := ui.Rect{X: cx - 10, Y: cy - 9, W: 20, H: 13}
			painter.Border(screen, tint, 2, 2.5)
			painter.Fill(ui.Rect{X: cx - 1.2, Y: cy + 4, W: 2.4, H: 3.5}, tint, 1)
			painter.Fill(ui.Rect{X: cx - 6, Y: cy + 7.5, W: 12, H: 2}, tint, 1)
		}
	})
}

func osDisplayLabel(osKind string) string {
	switch osKind {
	case "macos":
		return "macOS"
	case "windows":
		return "Windows"
	case "linux":
		return "Linux"
	default:
		return "局域网电脑"
	}
}

func (remote *app) devicePicker() {
	ui.ScrollView().Style(s.Width(s.Fill), s.Grow(1)).Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.Gap(10)).Children(func() { remote.dynamic(remote.deviceList) })
	})
}

func (remote *app) deviceList() {
	if len(remote.recent) > 0 {
		ui.Text("可用设备").Style(s.FontSize(14), s.FontWeight(s.Semibold), s.TextColor(s.Palette.TextMuted))
		ui.DynamicOn(remote.routes.Get, func(int) {
			for _, link := range remote.sortedHosts() {
				room, err := parsePairing(link)
				if err != nil {
					continue
				}
				meta := remote.hostsMeta[link]
				osKind := normalizeHostOS(meta.OS, meta.HostName)
				title := strings.TrimSpace(meta.HostName)
				if title == "" {
					title = strings.TrimPrefix(strings.TrimPrefix(room.origin, "https://"), "http://")
				}
				shortCode := room.code[26:]
				parts := []string{osDisplayLabel(osKind)}
				if meta.ConnectedIP != "" {
					parts = append(parts, meta.ConnectedIP)
				} else {
					parts = append(parts, "#"+shortCode)
				}
				subtitle := strings.Join(parts, " · ")

				ui.Row().Style(
					s.Width(s.Fill), s.Padding(12, 12), s.Gap(10),
					s.Background(s.Palette.Surface), s.Radius(18), s.Align(s.Center), s.NoShrink(true),
				).Children(func() {
					ui.Row().Role(ui.RoleButton).Label(title).OnClick(func() {
						remote.openPairing(link)
					}).Style(s.Grow(1), s.Basis(0), s.Gap(12), s.Align(s.Center)).Children(func() {
						osIconBadge(osKind)
						ui.Column().Style(s.Grow(1), s.Basis(0), s.Gap(3)).Children(func() {
							ui.Text(title).Style(s.FontSize(16), s.FontWeight(s.Semibold), s.MaxLines(1))
							statusColor := s.Palette.TextMuted
							if remote.found[link].online {
								statusColor = accent
							}
							ui.Text(remote.hostStatus(link)).Style(s.FontSize(13), s.TextColor(statusColor))
							ui.Text(subtitle).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted), s.MaxLines(1))
						})
						ui.Box().Style(s.Height(30), s.Padding(0, 10), s.Radius(10), s.Background(accent.Alpha(0.14)), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Children(func() {
							action := "连接 ›"
							if link == remote.currentRoomLink() {
								if remote.connected {
									action = "当前"
								} else if remote.connecting {
									action = "连接中"
								}
							}
							ui.Text(action).Style(s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(accent), s.TextAlign(s.Center), s.LineHeight(1.15), s.MaxLines(1))
						})
					})
					if !remote.connected && !remote.connecting {
						button("✕", func() {
							remote.pad.haptic.Selection()
							remote.removeRecent(link)
						}).Style(s.Height(30), s.Width(30), s.Basis(30), s.Grow(0), s.Radius(10), s.FontSize(12), s.TextColor(s.Palette.TextMuted))
					}
				})
			}
		})
	}
}

func (remote *app) pairingPage() {
	if remote.connecting {
		ui.Text("正在连接电脑…")
		button("取消连接", remote.disconnect).Style(s.Grow(0), s.Basis(48))
		remote.devicePicker()
		return
	}
	if remote.scanner != nil {
		ui.WebView(remote.scanner).Style(s.Width(s.Fill), s.Grow(1))
		row(func() { button("取消扫码", func() { remote.closeCamera(); remote.refresh() }) })
		return
	}
	ui.ScrollView().Style(s.Width(s.Fill), s.Grow(1)).Children(func() {
		ui.Column().Style(s.Gap(14), s.Padding(12, 4, 24, 4)).Children(func() {
			ui.Column().Style(s.Gap(4)).Children(func() {
				ui.Text("连接电脑").Style(s.FontSize(28), s.FontWeight(s.Bold))
				ui.Text("同一局域网内，点选已保存的电脑或扫码配对。").Style(s.FontSize(14), s.TextColor(s.Palette.TextMuted))
			})
			if remote.prefs.KeepAlive {
				tip := "锁屏保持连接 · 断线自动重连"
				if remote.prefs.CallKitKeepAlive {
					tip = "通话期间保持连接 · 断线自动重连"
				}
				ui.Box().Style(s.Width(s.Fill), s.Padding(10, 12), s.Radius(14), s.Background(s.Palette.Surface), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
					ui.Text(tip).Style(s.FontSize(13), s.FontWeight(s.Medium), s.TextColor(accent), s.TextAlign(s.Center))
				})
			}
			row(func() { primary("扫码配对", remote.scan) })
			remote.deviceList()
			label := "手动输入配对链接"
			if remote.manualPair {
				label = "收起手动输入"
			}
			row(func() {
				button(label, func() { remote.manualPair = !remote.manualPair; remote.refresh() }).Style(s.FontSize(14), s.TextColor(s.Palette.TextMuted))
			})
			if remote.manualPair {
				ui.Column().Style(s.Width(s.Fill), s.Padding(14), s.Gap(10), s.Background(s.Palette.Surface), s.Radius(18), s.NoShrink(true)).Children(func() {
					autoPair := func() { remote.autoPair(remote.pair) }
					ui.TextInput(remote.link).OnChange(autoPair).Placeholder("配对链接或 32 位房间码").OnSubmit(remote.pair).Label("房间码").Style(s.Width(s.Fill), s.Height(48))
					row(func() {
						button("粘贴", func() {
							remote.link.Set(ui.Current().Clipboard().Text())
							autoPair()
						}).Style(s.Height(42), s.Background(s.Palette.Background))
					})
					row(func() { primary("连接", remote.pair) })
				})
			}
			ui.Text("Mypeless Mobile v"+currentMobileVersion()).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted), s.TextAlign(s.Center), s.Width(s.Fill))
		})
	})
}

func (remote *app) preferences() {
	if !remote.connected {
		remote.imeSettings()
		return
	}
	context := ui.Current()
	ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8)).Children(func() {
		ui.Column().Style(s.Grow(1), s.Basis(0), s.Gap(2)).Children(func() {
			ui.Text(remote.info.HostName).Style(s.FontSize(20), s.FontWeight(s.Bold), s.MaxLines(1))
			ui.Text(remote.info.ConnectedIP+" · v"+currentMobileVersion()+" / "+remote.info.AppVersion).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted), s.MaxLines(1))
		})
		button("断开连接", remote.disconnect).Style(s.Height(36), s.Basis(86), s.Grow(0), s.Radius(12), s.FontSize(13))
	})
	toggleBtn := func(label string, setting *bool) {
		state := "关"
		if *setting {
			state = "开"
		}
		btn := button(label+" · "+state, func() { *setting = !*setting; remote.savePreferences() }).Style(s.Height(40), s.FontSize(13), s.Radius(13))
		if *setting {
			btn.Style(s.Background(accent.Alpha(0.14)), s.TextColor(accent))
		}
	}
	row(func() {
		toggleBtn("后台保持连接", &remote.prefs.KeepAlive)
		toggleBtn("通过通话保持连接", &remote.prefs.CallKitKeepAlive)
	})
	row(func() {
		toggleBtn("贴耳息屏收音", &remote.prefs.ProximityAudio)
		toggleBtn("屏幕常亮", &remote.prefs.KeepScreenOn)
	})
	row(func() {
		toggleBtn("触控板边缘方向键", &remote.prefs.EdgeArrowsEnabled)
	})
	ui.Text("开启后，静置轻点四边发送方向键；刚滑完鼠标时自动防误触").Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
	row(func() {
		toggleBtn("自然滚动", &remote.prefs.NaturalScroll)
		toggleBtn("触感反馈", &remote.prefs.HapticsEnabled)
	})
	row(func() {
		toggleBtn("30 秒无操作自动黑屏", &remote.prefs.OLEDAutoBlackout)
		button("省电黑屏", remote.black).Style(s.Height(40), s.Basis(84), s.Grow(0), s.FontSize(13), s.Radius(13))
		button("跟随系统", func() { remote.prefs.Theme = "auto"; remote.applyTheme(context); remote.savePreferences() }).Style(s.Height(40), s.Basis(76), s.Grow(0), s.FontSize(13), s.Radius(13)).Disabled(remote.prefs.Theme == "auto")
	})
	if remote.micModeSupported {
		ui.Row().Style(s.Width(s.Fill), s.Padding(10, 12), s.Gap(8), s.Background(s.Palette.Surface), s.Radius(16), s.Align(s.Center), s.NoShrink(true)).Children(func() {
			profileText := "开放远场"
			if remote.audioProfile == "earpiece" {
				profileText = "贴耳近场"
			}
			ui.Column().Style(s.Grow(1), s.Basis(0), s.Gap(2)).Children(func() {
				ui.Text("苹果麦克风收音模式 · "+micModeDisplayLabel(remote.micModePreferred)).Style(s.FontSize(14), s.FontWeight(s.Semibold), s.MaxLines(1))
				ui.Text("当前："+profileText+" · 可切标准 / 语音突显 / 宽谱").Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted), s.MaxLines(1))
			})
			button("调整苹果收音模式", remote.showSystemMicModes).Style(s.Height(36), s.Basis(126), s.Grow(0), s.Radius(12), s.FontSize(12), s.Background(s.Palette.Background))
		})
	}
	remote.imeSettings()
	ui.Text("贴耳自动息屏并切近场收音，拿开自动亮屏并切回开放拾音，保持电脑端实时逐字字幕。").Style(s.TextColor(s.Palette.TextMuted), s.FontSize(12))
	names, ids := make([]string, len(remote.control.Devices)), make([]string, len(remote.control.Devices))
	for i, device := range remote.control.Devices {
		names[i], ids[i] = device.DeviceName, device.DeviceID
	}
	labels := formatDeviceNames(names, ids)
	for i := range remote.control.Devices {
		name := names[i]
		if name == "" {
			name = ids[i]
		}
		label := labels[i]
		if label == "" {
			label = name
		}
		ui.Text("●  " + label).Style(s.FontSize(13))
	}
}

func (remote *app) black() {
	remote.hostMenuOpen = false
	remote.closeScreen()
	remote.dismissKeyboard()
	remote.blackout = true
	remote.refresh()
}

func (remote *app) autoBlackout() {
	context := ui.Current()
	remote.lastActivity = context.Now()
	var cancel func()
	var check func()
	check = func() {
		wait := 30*time.Second - context.Now().Sub(remote.lastActivity)
		if wait <= 0 && !remote.desktop.open && !remote.pad.down && remote.stopTransfer == nil {
			remote.black()
			return
		}
		cancel = context.After(max(time.Second, wait), check)
	}
	check()
	ui.OnCleanup(func() { cancel() })
}

func (remote *app) statusPosition(top float32) s.Attr {
	return s.Dynamic(func() s.Attr {
		if remote.keyboardOpen.Get() {
			return s.Of(s.Position(s.Absolute), s.Top(top), s.Left(12), s.Right(12), s.ZIndex(2), s.MaxLines(1))
		}
		return s.Of()
	})
}

func (remote *app) sessionBar() {
	context := ui.Current()
	row(func() {
		if remote.handset != nil {
			remote.handset.button()
		}
		watch(remote, func() [2]bool {
			return [2]bool{remote.desktop.state.Available && remote.hasControl(), remote.desktop.open}
		}, func() {
			if !remote.desktop.state.Available || !remote.hasControl() {
				return
			}
			bg, fg := s.Palette.Surface, s.Palette.Text
			if remote.desktop.open {
				bg, fg = accent, s.Hex("#ffffff")
			}
			iconButton("看桌面", "photo", fg, func() {
				if remote.desktop.open {
					remote.closeScreen()
				} else {
					remote.startScreen()
				}
			}).Style(s.Height(36), s.Basis(40), s.Grow(0), s.Background(bg), s.Radius(12))
		})
		iconButton("省电黑屏", "oled", s.Palette.Text, remote.black).Style(s.Height(36), s.Basis(44), s.Width(44), s.Grow(0), s.Radius(12))
		watch(remote, func() [2]bool { return [2]bool{remote.hasControl() && !remote.reconnecting, remote.muted} }, func() {
			if remote.hasControl() && !remote.reconnecting {
				muteLabel, muteIcon, muteBg, muteFg := "静音", "mic", s.Palette.Surface, s.Palette.Text
				if remote.muted {
					muteLabel, muteIcon, muteBg, muteFg = "解除静音", "mic-off", s.Hex("#dc2626"), s.RGB(255, 255, 255)
				}
				iconButton(muteLabel, muteIcon, muteFg, func() { remote.setMuted(!remote.muted) }).Style(s.Height(36), s.Basis(44), s.Width(44), s.Grow(0), s.Radius(12), s.Background(muteBg))
			}
		})
	})
	blocked := func() string { remote.revision.Get(); return remote.micBlockedText() }
	ui.Show(func() bool {
		return remote.window != nil && blocked() != "" && (!remote.keyboardOpen.Get() || (!remote.muted && remote.micReason == "denied"))
	}, func() {
		ui.Box().Style(s.Width(s.Fill), s.Padding(8, 12), s.Radius(12), s.Background(s.Hex("#b45309")), remote.statusPosition(38)).Children(func() {
			ui.Text(blocked).Style(s.FontSize(13), s.FontWeight(s.Semibold), s.TextColor(s.RGB(255, 255, 255)), s.TextAlign(s.Center), s.MaxLines(2))
		})
	})
	type controlView struct {
		reconnecting, control, requester, motion bool
		name                                     string
		count, seconds, cluster                  int
		pending                                  *controlRequest
	}
	watch(remote, func() controlView {
		c := remote.control
		return controlView{remote.reconnecting, remote.hasControl(), c.IsRequester, remote.motion.enabled, c.ControllerName, c.ConnectedCount, remote.remaining(context.Now()), remote.clusterRevision, c.PendingRequest}
	}, func() {
		if remote.reconnecting {
			row(func() { button("断开连接", remote.disconnect) })
			return
		}
		state := remote.control
		seconds := remote.remaining(context.Now())
		if state.PendingRequest != nil && seconds > 0 {
			wait := remote.deadline.Sub(context.Now()) - time.Duration(seconds-1)*time.Second
			ui.OnCleanup(context.After(max(time.Millisecond, wait), remote.refresh))
		}
		if !remote.hasControl() {
			name := state.ControllerName
			if name == "" {
				name = "其他设备"
			}
			ui.Text(fmt.Sprintf("当前由 %s 控制（共 %d 台在线）", name, state.ConnectedCount)).Style(s.FontWeight(s.Semibold), s.MaxLines(2))
			label := "请求控制"
			if state.IsRequester {
				label = fmt.Sprintf("%d 秒后接管控制…（点击取消）", seconds)
				if seconds == 0 {
					label = "等待电脑确认…（点击取消）"
				}
			}
			row(func() { primary(label, func() { remote.requestControl(context.Now()) }) })
			return
		}
		if request := state.PendingRequest; request != nil {
			row(func() {
				ui.Text(fmt.Sprintf("%s 正在请求控制，%d 秒后自动切换", request.DeviceName, seconds)).Style(s.Grow(2), s.Basis(0), s.MaxLines(2))
				button("立即让出", func() { remote.pad.send(command{Type: "yield-control"}) })
			})
		}
	})
}

func (remote *app) captionSlot(stage ui.Reader[ui.Size]) {
	loop := ui.OnFrame(func(frame ui.Frame) bool {
		changed, more := remote.captionAnim.step(frame.Now)
		if changed {
			remote.bumpCaption()
		}
		return more
	})
	remote.captionLoop = loop
	ui.OnCleanup(func() {
		if remote.captionLoop == loop {
			remote.captionLoop = nil
		}
	})
	if remote.captionAnim.visible {
		loop.Start()
	}
	visible := func() bool {
		remote.captionTick.Get()
		remote.revision.Get()
		return !remote.reconnecting && remote.hasControl() && remote.captionAnim.visible
	}
	ui.Show(visible, func() {
		ui.DynamicOn(remote.keyboardOpen.Get, func(open bool) {
			if remote.desktop.open || open {
				ui.DynamicOn(remote.captionTick.Get, func(int) {
					lines := remote.captionAnim.displayLines()
					if len(lines) > 2 {
						lines = lines[len(lines)-2:]
					}
					if len(lines) == 0 {
						lines = []string{remote.captionAnim.badgeLabel()}
					}
					label := ui.Text(strings.Join(lines, "\n")).KeepFocus().Style(s.MaxLines(2), s.FontSize(14), s.Padding(7), s.Radius(12), s.Background(s.Hex("#081020").Alpha(.74)), s.TextColor(s.Hex("#ffffff")), s.TextAlign(s.Center))
					label.Style(s.Dynamic(func() s.Attr {
						if stage == nil {
							return s.Of(s.Position(s.Absolute), s.Top(48), s.Left(12), s.Right(12))
						}
						if remote.desktop.open {
							return s.Of(s.Position(s.Absolute), s.Bottom(6), s.Left(12), s.Right(12))
						}
						if stage.Get().Height < 150 {
							return s.Of(s.Position(s.Absolute), s.Top(0), s.Left(0), s.Right(0), s.ZIndex(1))
						}
						return s.Of(s.Width(s.Fill), s.Height(68), s.NoShrink(true))
					}))
				})
			} else {
				remote.captionBar()
			}
		})
	})
}

func (remote *app) captionBar() {
	linesMemo := ui.NewMemoFunc(func() []string {
		remote.captionTick.Get()
		return remote.captionAnim.displayLines()
	}, slices.Equal[[]string])

	lineIndices := ui.NewMemoFunc(func() []int {
		n := len(linesMemo.Get())
		out := make([]int, n)
		for i := range n {
			out[i] = i
		}
		return out
	}, slices.Equal[[]int])

	scrollY := ui.AnimateTo(func() float32 {
		n := len(linesMemo.Get())
		if n <= captionMaxLines {
			return 0
		}
		return float32(n-captionMaxLines) * (captionLineH + captionLineGap)
	}, ui.Smooth)

	ui.Column().Style(s.Width(s.Fill), s.Padding(10, 12), s.Background(s.Palette.Surface), s.Radius(16), s.Gap(6), s.NoShrink(true)).Children(func() {

		cap := &remote.captionAnim
		badgeBg := s.Dynamic(func() s.Attr {
			remote.captionTick.Get()
			badgeBg := accent
			switch cap.phase {
			case "listening", "injecting", "success":
				badgeBg = s.Hex("#16a34a")
			case "polishing":
				badgeBg = s.Hex("#7c3aed")
			case "error":
				badgeBg = s.Hex("#dc2626")
			case "cancelled":
				badgeBg = s.Hex("#64748b")
			}
			return s.Background(badgeBg)
		})
		row(func() {
			ui.Box().Style(s.Height(26), s.Padding(0, 9), badgeBg, s.Radius(9), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Children(func() {
				ui.Text(func() string { remote.captionTick.Get(); return cap.badgeLabel() }).Style(s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(s.RGB(255, 255, 255)), s.TextAlign(s.Center), s.LineHeight(1.15), s.MaxLines(1))
			})
			ui.Text(func() string { remote.captionTick.Get(); return cap.modelLabel() }).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted), s.Grow(1), s.MaxLines(1))
			ui.Show(func() bool { remote.captionTick.Get(); return cap.canSkipPolish && cap.phase == "polishing" }, func() {
				button("跳过润色", func() {
					remote.pad.send(command{Type: "dictation", Action: "skip-polish"})
					remote.pad.haptic.Success()
				}).Style(s.Height(28), s.Basis(76), s.Grow(0), s.Radius(10), s.FontSize(12))
			})
		})
		// Smoothly scrolling 3-line subtitle viewport matching macOS capsule:
		// lines wrap deterministically and glide upward one line at a time via TranslateY.
		ui.Box().Style(
			s.Width(s.Fill),
			s.Overflow(s.Clip),
			s.Align(s.Stretch),
			s.Dynamic(func() s.Attr {
				n := min(len(linesMemo.Get()), captionMaxLines)
				if n <= 0 {
					return s.Height(0)
				}
				return s.Height(float32(n)*captionLineH + float32(n-1)*captionLineGap)
			}),
		).Children(func() {
			ui.Column().Style(
				s.Width(s.Fill),
				s.Align(s.Stretch),
				s.Gap(captionLineGap),
				s.Dynamic(func() s.Attr {
					return s.Translate(0, -scrollY.Get())
				}),
			).Children(func() {
				ui.For(lineIndices, func(idx int) int { return idx }, func(idx int) {
					ui.Row().Style(
						s.Width(s.Fill),
						s.Align(s.Center),
						s.Height(captionLineH),
						s.NoShrink(true),
					).Children(func() {
						ui.Text(func() string {
							lines := linesMemo.Get()
							if idx < len(lines) {
								return lines[idx]
							}
							return ""
						}).Style(
							s.FontSize(15),
							s.LineHeight(1.35),
							s.SingleLine(true),
							s.MaxLines(1),
							s.Ellipsis("…"),
							s.Shrink(1),
							s.Dynamic(func() s.Attr {
								lines := linesMemo.Get()
								if len(lines) > captionMaxLines && idx <= len(lines)-captionMaxLines {
									return s.TextColor(s.Palette.TextMuted)
								}
								return s.TextColor(s.Palette.Text)
							}),
						)
					})
				})
			})
		})
	})
}

func (remote *app) hostDropdown(size ui.Reader[ui.Size]) {
	ctx := ui.Current()
	watch(remote, func() bool {
		return remote.hostMenuOpen && !remote.settings && !remote.blackout
	}, func() {
		if !remote.hostMenuOpen || remote.settings || remote.blackout {
			return
		}
		ui.Box().KeepFocus().Label("收起设备列表").OnClick(func() {
			remote.lastActivity = ctx.Now()
			remote.closeHostMenu()
		}).Style(
			s.Position(s.Absolute), s.Top(0), s.Bottom(0), s.Left(0), s.Right(0),
			s.ZIndex(30),
		)
		enter := ui.NewAnimated(0, ui.Animation{Duration: 140 * time.Millisecond})
		enter.Set(1)
		ui.Column().KeepFocus().Style(
			s.Position(s.Absolute), s.Top(56), s.Left(12), s.Right(12),
			s.ZIndex(40), s.Padding(6), s.Radius(18), s.BorderWidth(1), s.Gap(2),
			s.Dynamic(func() s.Attr {
				dark := ctx.Theme().Dark
				bg := composerColor(dark, "#181C24", "#FFFFFF")
				border := composerColor(dark, "#F8FAFC", "#0F172A").Alpha(.12)
				shadow := s.BoxShadow{Y: 8, Blur: 24, Color: s.Hex("#0F172A").Alpha(.14)}
				if dark {
					shadow = s.BoxShadow{Y: 10, Blur: 28, Color: s.Hex("#000000").Alpha(.48)}
				}
				v := enter.Get()
				maxH := float32(340)
				if h := size.Get().Height; h > 0 {
					maxH = max(140, min(maxH, h-90))
				}
				return s.Of(s.Background(bg), s.BorderColor(border), s.Shadow(shadow), s.MaxHeight(maxH), s.Opacity(v), s.Translate(0, -6*(1-v)))
			}),
		).Children(func() {
			ui.ScrollView().KeepFocus().Style(s.Width(s.Fill), s.Shrink(1)).Children(func() {
				ui.Column().KeepFocus().Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
					dark := ctx.Theme().Dark
					dividerColor := composerColor(dark, "#F8FAFC", "#0F172A").Alpha(.08)
					activeBg := accent.Alpha(.10)
					if dark {
						activeBg = accent.Alpha(.16)
					}
					if len(remote.recent) == 0 && remote.connected {
						title := strings.TrimSpace(remote.info.HostName)
						if title == "" {
							title = "当前电脑"
						}
						dotColor := composerColor(dark, "#10B981", "#059669")
						ui.Row().KeepFocus().Role(ui.RoleButton).Label(title).OnClick(func() {
							remote.closeHostMenu()
						}).Style(s.Width(s.Fill), s.Height(50), s.Padding(0, 12), s.Gap(10), s.Radius(12), s.Background(activeBg), s.Align(s.Center)).Children(func() {
							ui.Box().Style(s.Width(8), s.Height(8), s.Radius(4), s.Background(dotColor), s.NoShrink(true))
							ui.Column().Style(s.Grow(1), s.Basis(0), s.Gap(1)).Children(func() {
								ui.Text(title).Style(s.FontSize(14.5), s.FontWeight(s.Semibold), s.MaxLines(1), s.Ellipsis("…"))
								statusText := "已连接"
								if remote.reconnecting {
									statusText = "重连中…"
								}
								ui.Text(statusText).Style(s.FontSize(12), s.TextColor(dotColor), s.MaxLines(1))
							})
							ui.Box().Style(s.Width(16), s.Height(16), s.NoShrink(true)).Draw(func(p *ui.Painter, r ui.Rect) {
								drawIcon(p, r, "check", accent)
							})
						})
					} else {
						ui.DynamicOn(remote.routes.Get, func(int) {
							currentLink := remote.currentRoomLink()
							for _, link := range remote.sortedHosts() {
								room, err := parsePairing(link)
								if err != nil {
									continue
								}
								targetLink := link
								meta := remote.hostsMeta[link]
								title := strings.TrimSpace(meta.HostName)
								if title == "" {
									title = strings.TrimPrefix(strings.TrimPrefix(room.origin, "https://"), "http://")
								}
								isCurrent := remote.connected && link == currentLink
								route, checked := remote.found[link]
								dotColor := composerColor(dark, "#94A3B8", "#94A3B8").Alpha(.48)
								statusColor := s.Palette.TextMuted
								if route.online || (isCurrent && !remote.reconnecting) {
									dotColor = composerColor(dark, "#10B981", "#059669")
									statusColor = dotColor
								} else if !checked && remote.computeHost(link).IP != "" {
									dotColor = composerColor(dark, "#F59E0B", "#D97706")
								}
								rowBg := s.Transparent
								if isCurrent {
									rowBg = activeBg
								}
								ui.Row().KeepFocus().Role(ui.RoleButton).Label(title).OnClick(func() {
									remote.lastActivity = ctx.Now()
									remote.hostMenuOpen = false
									if isCurrent && !remote.reconnecting {
										remote.refresh()
										return
									}
									remote.openPairing(targetLink)
								}).Style(
									s.Width(s.Fill), s.Height(50), s.Padding(0, 12), s.Gap(10),
									s.Radius(12), s.Background(rowBg), s.Align(s.Center), s.NoShrink(true),
									s.Pressed(s.Scale(.98)),
									ui.Animate(&ui.Transition{Pose: true, Animation: ui.Animation{Duration: 90 * time.Millisecond}}),
								).Children(func() {
									ui.Box().Style(s.Width(8), s.Height(8), s.Radius(4), s.Background(dotColor), s.NoShrink(true))
									ui.Column().Style(s.Grow(1), s.Basis(0), s.Gap(1)).Children(func() {
										ui.Text(title).Style(s.FontSize(14.5), s.FontWeight(s.Semibold), s.MaxLines(1), s.Ellipsis("…"))
										ui.Text(remote.hostStatus(targetLink)).Style(s.FontSize(12), s.TextColor(statusColor), s.MaxLines(1))
									})
									if isCurrent {
										ui.Box().Style(s.Width(16), s.Height(16), s.NoShrink(true)).Draw(func(p *ui.Painter, r ui.Rect) {
											drawIcon(p, r, "check", accent)
										})
									}
								})
							}
						})
					}
					if remote.connected && remote.cluster.Enabled && len(remote.cluster.Hosts) >= 2 {
						ui.Box().Style(s.Width(s.Fill), s.Height(1), s.Margin(4, 6), s.Background(dividerColor))
						ui.Column().KeepFocus().Style(s.Width(s.Fill), s.Gap(6), s.Padding(4, 6)).Children(func() {
							row(func() {
								for _, item := range remote.cluster.Hosts {
									h := item
									chip := button(h.Name, func() {
										remote.hostMenuOpen = false
										remote.switchHost(h.ID, "manual")
										remote.refresh()
									}).Style(s.Height(34), s.FontSize(13), s.Radius(10)).Disabled(!h.Online)
									if h.ID == remote.cluster.ActiveHostID {
										chip.Style(s.Background(accent), s.TextColor(s.RGB(255, 255, 255)))
									}
								}
							})
							watch(remote, func() bool { return remote.motion.enabled }, func() {
								row(func() {
									label := "体感指向 · 关"
									if remote.motion.enabled {
										label = "体感指向 · 开"
									}
									button(label, remote.toggleMotion).Style(s.Height(34), s.FontSize(13), s.Radius(10))
									button("一键校准", func() {
										remote.motion.calibrate()
										remote.pad.haptic.Selection()
										if remote.padLoop != nil {
											remote.padLoop.Start()
										}
									}).Style(s.Height(34), s.FontSize(13), s.Radius(10)).Disabled(!remote.motion.enabled)
								})
							})
						})
					}
					ui.Box().Style(s.Width(s.Fill), s.Height(1), s.Margin(4, 6), s.Background(dividerColor))
					ui.Row().KeepFocus().Role(ui.RoleButton).Label("配对新电脑").OnClick(func() {
						remote.lastActivity = ctx.Now()
						remote.hostMenuOpen = false
						if remote.connected || remote.connecting {
							remote.disconnect()
						} else {
							remote.manualPair = false
							remote.refresh()
						}
					}).Style(
						s.Width(s.Fill), s.Height(42), s.Padding(0, 12), s.Gap(8),
						s.Radius(12), s.Align(s.Center), s.NoShrink(true),
						s.Pressed(s.Scale(.98)),
						ui.Animate(&ui.Transition{Pose: true, Animation: ui.Animation{Duration: 90 * time.Millisecond}}),
					).Children(func() {
						ui.Box().Style(s.Width(16), s.Height(16), s.NoShrink(true)).Draw(func(p *ui.Painter, r ui.Rect) {
							drawIcon(p, r, "plus", accent)
						})
						ui.Text("配对新电脑").Style(s.FontSize(14), s.FontWeight(s.Semibold), s.TextColor(accent), s.MaxLines(1))
					})
				})
			})
		})
	})
}

func (remote *app) appsBar() {
	if len(remote.pad.apps) == 0 {
		return
	}
	limit := min(len(remote.pad.apps), 8)
	ui.Row().Style(s.Width(s.Fill), s.Height(36), s.Gap(6), s.Align(s.Center), s.Overflow(s.ScrollX), s.NoShrink(true), s.Dynamic(func() s.Attr {
		if remote.toolsSig.Get() != "" {
			return s.Opacity(0)
		}
		return s.Opacity(1)
	})).Children(func() {
		for _, item := range remote.pad.apps[:limit] {
			appItem := item
			chip := ui.Box().Role(ui.RoleButton).Label(appItem.Name).OnClick(func() {
				remote.lastActivity = remote.now()
				remote.pad.send(command{Type: "activate-app", PID: appItem.PID, BundleID: appItem.BundleID})
				remote.pad.haptic.Selection()
			}).Style(s.Height(34), s.Padding(0, 12), s.Background(s.Palette.Surface), s.Radius(12), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true))
			if appItem.Active {
				chip.Style(s.Background(accent), s.TextColor(s.RGB(255, 255, 255)))
			}
			chip.Children(func() {
				ui.Text(appItem.Name).Style(s.FontSize(13), s.FontWeight(s.Semibold), s.MaxLines(1))
			})
		}
	})
}

func (remote *app) backspaceButton(openDeleteTools bool) ui.Element {
	return remote.repeatKeyButton("main-backspace", "⌫", "backspace", openDeleteTools)
}

func (remote *app) repeatKeyButton(id, title, key string, openDeleteTools bool, mods ...string) ui.Element {
	context := ui.Current()
	btn := ui.Box().Role(ui.RoleButton).Label(title).Style(
		s.Height(44), s.Grow(1), s.Basis(0), s.Padding(0, 6), s.Background(s.Palette.Surface),
		s.Radius(15), s.Align(s.Center), s.Justify(s.Center),
		s.FontSize(15), s.FontWeight(s.Semibold), s.TextAlign(s.Center), s.LineHeight(1.15),
	)
	if title == "⌫" || title == "⌦" {
		btn.Style(s.FontSize(18))
	}
	mainBackspace := id == "main-backspace"
	if mainBackspace {
		btn.Style(s.MinWidth(34), s.Height(34), s.Radius(10))
		btn.Style(s.Dynamic(func() s.Attr {
			if remote.toolsSig.Get() == "删除" {
				return s.Background(accent)
			}
			return s.Of()
		}))
		btn.Draw(func(painter *ui.Painter, rect ui.Rect) {
			fg := s.Palette.Text
			if remote.tools == "删除" {
				fg = s.RGB(255, 255, 255)
			}
			drawIcon(painter, rect, "backspace", fg)
		})
	} else {
		btn.Children(func() {
			ui.Text(title).Style(s.MaxLines(1), s.TextAlign(s.Center))
		})
	}
	loop := ui.OnFrame(func(frame ui.Frame) bool {
		if !remote.backspace.active || remote.backspace.id != id {
			return false
		}
		if fired, count := remote.backspace.step(frame.Now); fired {
			remote.sendRepeatKey(remote.backspace.key, remote.backspace.mods, count)
		}
		return remote.backspace.active && remote.backspace.id == id
	})
	ui.OnCleanup(func() {
		if remote.backspace.id == id {
			remote.backspace.release()
		}
	})
	btn.OnPointer(func(input ui.PointerEvent) {
		switch input.Kind {
		case ui.PointerPress:
			remote.repeatPointer = id
			if mainBackspace {
				mods = remote.activeModifiers()
			}
			remote.pressRepeatKey(context.Now(), id, key, mods...)
			if mainBackspace {
				remote.consumeOnceModifiers()
			}
			if openDeleteTools {
				// toolsSig only updates the sub-row above, never unmounting this button.
				remote.setTools("删除")
			}
			if remote.backspace.active {
				loop.Start()
			}
		case ui.PointerRelease:
			remote.releaseBackspace()
		case ui.PointerCancel:
			remote.releaseBackspace()
		}
	})
	btn.OnClick(func() {
		if remote.repeatPointer == id {
			remote.repeatPointer = ""
			return
		}
		if mainBackspace {
			mods = remote.activeModifiers()
		}
		remote.sendRepeatKey(key, mods, 1)
		if mainBackspace {
			remote.consumeOnceModifiers()
		}
		if openDeleteTools {
			remote.setTools("删除")
		}
	})
	return btn
}

func (remote *app) trackpad() {
	context := ui.Current()
	pad := &remote.pad
	if remote.prefs.EdgeArrowsEnabled {
		ui.Show(func() bool { return !remote.keyboardOpen.Get() }, func() {
			watch(remote, func() bool { return pad.directions }, func() {
				label := "方向键 · 暂停"
				if pad.directions {
					label = "方向键 · 开"
				}
				row(func() {
					button(label, func() { pad.directions = !pad.directions; remote.refresh(); remote.padLoop.Start() }).Style(s.Height(26), s.Basis(98), s.Grow(0), s.FontSize(12))
				})
			})
		})
	}
	arrowAlpha := float32(.26)
	var lastFrame time.Time
	area := ui.Box().KeepFocus().Label("触控板").Style(s.Width(s.Fill), s.Grow(1), s.Basis(0), s.Radius(28), s.Dynamic(func() s.Attr {
		if context.Theme().Dark {
			return s.Background(s.Palette.Surface)
		}
		return s.Background(s.Hex("#FFFFFF"))
	}), s.Overflow(s.Clip))
	loop := ui.OnFrame(func(frame ui.Frame) bool {
		more := pad.frame(frame.Now)
		if pad.directions {
			cooling := frame.Now.Before(pad.coolUntil) || pad.velocity.length() > 0 || pad.scrollVelocity.length() > 0 || (pad.down && (pad.moved || pad.dragging || pad.braking))
			elapsed := frame.Now.Sub(lastFrame).Seconds()
			if lastFrame.IsZero() {
				elapsed = 0
			}
			lastFrame = frame.Now
			if cooling {
				arrowAlpha = max(.05, arrowAlpha-float32(elapsed/.1)*.21)
			} else {
				arrowAlpha = min(.26, arrowAlpha+float32(elapsed/.18)*.21)
			}
			more = more || cooling || arrowAlpha < .26
			if !more {
				lastFrame = time.Time{}
			}
		}
		if remote.edge != "" {
			if remote.transition.IsZero() {
				remote.transition = frame.Now
			}
			elapsed := frame.Now.Sub(remote.transition)
			if remote.impact && elapsed >= 85*time.Millisecond {
				pad.haptic.Medium()
				remote.impact = false
			}
			if elapsed >= 280*time.Millisecond {
				remote.edge = ""
			}
		}
		area.Repaint()
		return more || remote.edge != ""
	})
	remote.padLoop = loop
	ui.OnCleanup(func() {
		if remote.padLoop == loop {
			remote.padLoop = nil
		}
		pad.release(context.Now(), true)
		pad.velocity = point{}
		pad.released = time.Time{}
	})
	area.OnPointer(func(input ui.PointerEvent) {
		now := context.Now()
		remote.lastActivity = now
		if remote.reconnecting || !remote.hasControl() || now.Before(remote.suppressUntil) {
			return
		}
		pos := point{float64(input.X), float64(input.Y)}
		switch input.Kind {
		case ui.PointerPress:
			if remote.hostMenuOpen {
				remote.closeHostMenu()
				return
			}
			if remote.tools != "" {
				remote.setTools("")
			}
			bounds := area.Bounds()
			pad.size = point{float64(bounds.W), float64(bounds.H)}
			pad.press(pos, now)
		case ui.PointerMove:
			if !pad.down {
				return
			}
			pad.move(pos, now)
		case ui.PointerRelease:
			pad.release(now, false)
		case ui.PointerCancel:
			pad.release(now, true)
		}
		remote.padLoop.Start()
	})
	area.Draw(func(painter *ui.Painter, rect ui.Rect) {
		usableW := max(float32(1), rect.W-padEdgeWidth)
		center := ui.Point{X: rect.X + usableW/2, Y: rect.Y + rect.H/2}

		ink := s.Palette.TextMuted
		if pad.directions && rect.H >= 140 {
			highlightedDir := pad.activeDir
			if highlightedDir == "" {
				highlightedDir = pad.flashDir
			}
			for _, d := range []struct {
				name string
				axis ui.Point
			}{{"right", ui.Point{X: 1}}, {"left", ui.Point{X: -1}}, {"down", ui.Point{Y: 1}}, {"up", ui.Point{Y: -1}}} {
				tip := ui.Point{X: center.X + d.axis.X*(usableW/2-16), Y: center.Y + d.axis.Y*(rect.H/2-16)}
				base := ui.Point{X: tip.X - 5*d.axis.X, Y: tip.Y - 5*d.axis.Y}
				arrow := new(ui.Path).MoveTo(base.X-5*d.axis.Y, base.Y-5*d.axis.X).LineTo(tip.X, tip.Y).LineTo(base.X+5*d.axis.Y, base.Y+5*d.axis.X)
				if highlightedDir == d.name {
					painter.FillPath(new(ui.Path).Circle(tip.X, tip.Y, 12), accent.Alpha(.22))
					painter.StrokePath(arrow, 2.5, accent)
				} else {
					painter.StrokePath(arrow, 1.8, ink.Alpha(arrowAlpha))
				}
			}
		}
		edgeW := float32(pad.visualEdgeWidth())
		edgeRect := ui.Rect{X: rect.X + rect.W - edgeW, Y: rect.Y + 6, W: edgeW, H: rect.H - 12}
		if pad.edgeScrolling() || edgeW > padEdgeWidth+1 {
			t := min(float32(1), (edgeW-padEdgeWidth)/float32(padEdgeExpandedWidth-padEdgeWidth))
			painter.Fill(edgeRect, accent.Alpha(0.14+0.12*t), 16)
			painter.Fill(ui.Rect{X: edgeRect.X, Y: edgeRect.Y + 8, W: 2, H: edgeRect.H - 16}, accent.Alpha(0.55+0.35*t), 1)
			barH := 92 + 56*t
			painter.Fill(ui.Rect{X: edgeRect.X + edgeW/2 - 2.5, Y: center.Y - barH/2, W: 5, H: barH}, accent.Alpha(0.78+0.22*t), 2.5)
		} else {
			painter.Fill(ui.Rect{X: rect.X + rect.W - padEdgeWidth, Y: rect.Y + 14, W: 1, H: rect.H - 28}, ink.Alpha(.18), 0.5)
			barHeight := min(float32(92), max(0, rect.H-28))
			painter.Fill(ui.Rect{X: rect.X + rect.W - padEdgeWidth/2 - 2, Y: center.Y - barHeight/2, W: 4, H: barHeight}, ink.Alpha(.34), 2)
		}
		hud := ""
		if pad.dragging {
			hud = "拖拽中 · 松开结束"
		} else if pad.edgeScrolling() {
			hud = "右缘滚动"
		} else if !pad.twoFingerScrollUntil.IsZero() && painter.Now().Before(pad.twoFingerScrollUntil) {
			hud = "双指滚动"
		}
		if hud != "" {
			pill := ui.Rect{X: center.X - 68, Y: rect.Y + 12, W: 136, H: 28}
			painter.Fill(pill, accent.Alpha(0.92), 14)
			layout := context.ShapeText(hud, s.Of(s.FontSize(13), s.FontWeight(s.Semibold), s.TextAlign(s.Center), s.MaxLines(1)), pill.W-12)
			painter.Text(layout, pill.X+(pill.W-layout.Width)/2, pill.Y+(pill.H-layout.Height)/2, s.RGB(255, 255, 255))
		}
		if pad.down {
			for step := 1; step <= 4; step++ {
				painter.FillPath(new(ui.Path).Circle(rect.X+float32(pad.last.x), rect.Y+float32(pad.last.y), float32(step*12)), accent.Alpha(.09))
			}
		} else if pad.velocity.length() > 0 {
			painter.FillPath(new(ui.Path).Circle(center.X, center.Y, 8), accent)
		} else if !pad.switching && hud == "" && rect.H >= 120 && !pad.directions {
			text := "滑动移鼠标 · 轻点左键 · 长按切 App · 右缘滚动"
			hint := context.ShapeText(text, s.Of(s.FontSize(11), s.TextAlign(s.Center), s.MaxLines(1)), usableW-24)
			painter.Text(hint, rect.X+(usableW-hint.Width)/2, rect.Y+rect.H-hint.Height-10, ink.Alpha(.55))
		}
		if remote.motion.enabled {
			for angle := -60; angle <= 60; angle += 5 {
				radians := float64(angle) * math.Pi / 180
				dot := float32(1.6)
				if math.Abs(remote.motion.yaw-float64(angle)) <= 2.5 {
					dot = 5
				}
				painter.FillPath(new(ui.Path).Circle(center.X+float32(math.Sin(radians))*65, center.Y+32-float32(math.Cos(radians))*65, dot), accent)
			}
		}
		if pad.switching && len(pad.apps) > 0 {
			card := ui.Rect{X: rect.X + 16, Y: center.Y - 48, W: rect.W - 32, H: 96}
			painter.Fill(card, accent, 20)
			head := fmt.Sprintf("切换应用   %d / %d", pad.index+1, len(pad.apps))
			headLayout := context.ShapeText(head, s.Of(s.FontSize(12), s.FontWeight(s.Semibold), s.TextAlign(s.Center), s.MaxLines(1)), card.W-24)
			painter.Text(headLayout, card.X+(card.W-headLayout.Width)/2, card.Y+12, s.RGB(255, 255, 255).Alpha(.82))
			curName := pad.apps[pad.index].Name
			prevName, nextName := "", ""
			if len(pad.apps) > 1 {
				prevName = pad.apps[(pad.index-1+len(pad.apps))%len(pad.apps)].Name
				nextName = pad.apps[(pad.index+1)%len(pad.apps)].Name
			}
			strip := curName
			if prevName != "" || nextName != "" {
				strip = "‹ " + prevName + "   |   " + curName + "   |   " + nextName + " ›"
			}
			stripLayout := context.ShapeText(strip, s.Of(s.FontSize(16), s.FontWeight(s.Bold), s.TextAlign(s.Center), s.MaxLines(1)), card.W-20)
			painter.Text(stripLayout, card.X+(card.W-stripLayout.Width)/2, card.Y+(card.H-stripLayout.Height)/2, s.RGB(255, 255, 255))
			hintLayout := context.ShapeText("左右滑动选择 · 松手切换", s.Of(s.FontSize(11), s.TextAlign(s.Center), s.MaxLines(1)), card.W-24)
			painter.Text(hintLayout, card.X+(card.W-hintLayout.Width)/2, card.Y+card.H-hintLayout.Height-11, s.RGB(255, 255, 255).Alpha(.78))
		}
		if remote.edge != "" && !remote.transition.IsZero() {
			progress := float32(painter.Now().Sub(remote.transition).Seconds() / .28)
			if progress < 1 {
				bar := ui.Rect{X: rect.X, Y: rect.Y, W: 10, H: rect.H}
				switch remote.edge {
				case "left":
					bar.X += (rect.W - 10) * (1 - progress)
				case "top", "up", "bottom", "down":
					bar.H, bar.W = 10, rect.W
					if remote.edge == "top" || remote.edge == "up" {
						bar.Y += (rect.H - 10) * (1 - progress)
					} else {
						bar.Y += (rect.H - 10) * progress
					}
				default:
					bar.X += (rect.W - 10) * progress
				}
				painter.Fill(bar, accent.Alpha(1-progress), 5)
				painter.RepaintNext()
			}
		}
	})
}

func (a *app) desktopViewport(full bool, stage ui.Reader[ui.Size]) {
	ctx := ui.Current()
	size := ctx.Size()
	v := &a.desktop
	ratio := ui.NewSignal(float32(.4))
	box := ui.Column().Style(s.Width(s.Fill), s.Background(s.Hex("#070b14")), s.Overflow(s.Clip), s.Align(s.Center), s.Justify(s.Center))
	if full {
		box.Style(s.Height(s.Fill))
	} else {
		box.Style(s.Radius(17), s.Dynamic(func() s.Attr {
			if a.keyboardOpen.Get() {
				if stage.Get().Height < 220 {
					return s.Height(s.Fill)
				}
				return s.Of(s.Height(145), s.NoShrink(true))
			}
			return s.Height(s.Percent(100 * ratio.Get()))
		}))
	}
	box.Children(func() {
		controls := ui.NewSignal(float32(1))
		var touched time.Time
		fade := ui.OnFrame(func(frame ui.Frame) bool {
			alpha := max(0, min(1, float32((2700*time.Millisecond-frame.Now.Sub(touched)).Seconds()*5)))
			controls.Set(alpha)
			return alpha > 0
		})
		reveal := func() {
			touched = ctx.Now()
			controls.Set(1)
			if !full {
				fade.Start()
			}
		}
		reveal()
		var pan, origin, initial point
		var lastTap time.Time
		var moved bool
		localZoom := ui.NewSignal(1.0)
		zoom := func(z float64) {
			pan = point{}
			localZoom.Set(1)
			a.screenZoom("zoom", z)
			reveal()
		}
		area := ui.Box().KeepFocus().Label("桌面画面").Style(s.Position(s.Absolute), s.Top(0), s.Left(0), s.Bottom(0), s.Right(0))
		v.surface = &area
		ui.OnCleanup(func() {
			if v.surface == &area {
				v.surface = nil
				v.touching = false
			}
		})
		area.Draw(func(p *ui.Painter, r ui.Rect) {
			if v.bitmap == nil {
				return
			}
			z := float32(localZoom.Peek())
			r.X += float32(pan.x) - r.W*(z-1)/2
			r.Y += float32(pan.y) - r.H*(z-1)/2
			r.W *= z
			r.H *= z
			p.Image(v.bitmap, r, ui.Contain)
		})
		area.OnPinch(func(p ui.Pinch) {
			v.blockUntil = ctx.Now().Add(300 * time.Millisecond)
			if full {
				a.pad.release(ctx.Now(), true)
			}
			zoom(max(localZoom.Peek(), v.zoom) * float64(p.Scale))
		})
		if full {
			a.fullscreenPad(area)
		} else {
			area.OnPointer(func(e ui.PointerEvent) {
				now := ctx.Now()
				pos := point{float64(e.X), float64(e.Y)}
				switch e.Kind {
				case ui.PointerPress:
					reveal()
					v.touching = true
					origin = pos
					initial = pan
					moved = false
				case ui.PointerMove:
					delta := pos.sub(origin)
					if !v.touching || v.notice != "" || delta.length() < 5 {
						return
					}
					moved = true
					// The host only accepts cursor-follow zoom. Pan a local crop of
					// the whole desktop until the user restores follow mode.
					if localZoom.Peek() == 1 && v.zoom > 1 {
						localZoom.Set(v.zoom)
						a.screenZoom("zoom", 1)
					}
					limit := (localZoom.Peek() - 1) / 2
					bounds := area.Bounds()
					x, y := float64(bounds.W)*limit, float64(bounds.H)*limit
					pan = point{max(-x, min(x, initial.x+delta.x)), max(-y, min(y, initial.y+delta.y))}
					area.Repaint()
				case ui.PointerRelease, ui.PointerCancel:
					v.touching = false
					v.blockUntil = now.Add(200 * time.Millisecond)
					if !moved && e.Kind == ui.PointerRelease {
						if now.Sub(lastTap) < 320*time.Millisecond {
							zoom(2.2)
							lastTap = time.Time{}
						} else {
							lastTap = now
						}
					}
				}
			})
		}
		watch(a, func() string { return v.notice }, func() {
			if v.notice == "" {
				return
			}
			ui.Column().KeepFocus().Style(s.Gap(8), s.Padding(18), s.Align(s.Center)).Children(func() {
				ui.Text(v.notice).Style(s.TextColor(s.Hex("#ffffff")), s.FontSize(14), s.TextAlign(s.Center))
				button("重试", a.startScreen).Style(s.Grow(0), s.Basis(36), s.Width(88))
			})
		})
		a.captionSlot(stage)
		if full {
			a.screenCapsule()
			return
		}
		ui.Show(func() bool { return controls.Get() > 0 }, func() {
			ui.Row().Style(s.Position(s.Absolute), s.Top(6), s.Left(6), s.Right(6), s.Gap(5), s.Dynamic(func() s.Attr { return s.Opacity(controls.Get()) })).Children(func() {
				watch(a, func() float64 { return max(localZoom.Get(), v.zoom) }, func() {
					z := max(localZoom.Peek(), v.zoom)
					button(fmt.Sprintf("%.2g×", z), func() {
						for _, level := range []float64{1, 2.2, 3, 4} {
							if level > z+.001 {
								zoom(level)
								return
							}
						}
						zoom(1)
					}).Style(s.Height(34), s.Basis(58), s.Grow(0))
				})
				button("跟随", func() { zoom(2.2) }).Style(s.Height(34), s.Basis(54), s.Grow(0))
				ui.Box().Style(s.Grow(1))
				button("全屏", func() { a.dismissKeyboard(); v.full = true; v.exitLandscape = false; a.refresh() }).Style(s.Height(34), s.Basis(54), s.Grow(0))
				iconButton("关闭桌面", "close", s.Palette.Text, a.closeScreen).Style(s.Height(34), s.Basis(36), s.Grow(0))
			})
		})
	})
	if !full {
		var y, start float32
		ui.Box().Label("调整画面高度").Style(s.Dynamic(func() s.Attr {
			if a.keyboardOpen.Get() {
				return s.Height(0)
			}
			return s.Height(12)
		}), s.Width(s.Fill), s.Overflow(s.Clip), s.Align(s.Center), s.Justify(s.Center)).OnPointer(func(e ui.PointerEvent) {
			switch e.Kind {
			case ui.PointerPress:
				y = e.Window.Y
				start = ratio.Peek()
			case ui.PointerMove:
				ratio.Set(max(.25, min(.55, start+(e.Window.Y-y)/max(1, size.Get().Height))))
			}
		}).Children(func() { ui.Box().Style(s.Width(46), s.Height(4), s.Radius(2), s.Background(s.Palette.TextMuted)) })
	}
}

func (a *app) fullscreenPad(area ui.Element) {
	pad := &a.pad
	ctx := ui.Current()
	loop := ui.OnFrame(func(frame ui.Frame) bool { return pad.frame(frame.Now) })
	a.padLoop = loop
	ui.OnCleanup(func() {
		if a.padLoop == loop {
			a.padLoop = nil
		}
		pad.release(ctx.Now(), true)
		pad.released = time.Time{}
		pad.velocity = point{}
		pad.scrollVelocity = point{}
	})
	area.OnPointer(func(e ui.PointerEvent) {
		now := ctx.Now()
		a.lastActivity = now
		if !a.hasControl() || a.reconnecting || now.Before(a.suppressUntil) || a.desktop.blockScroll(now) {
			return
		}
		pos := point{float64(e.X), float64(e.Y)}
		switch e.Kind {
		case ui.PointerPress:
			a.setTools("")
			bounds := area.Bounds()
			pad.size = point{float64(bounds.W), float64(bounds.H)}
			pad.press(pos, now)
			pad.activeDir = ""
			pad.edge = false
		case ui.PointerMove:
			if pad.down {
				pad.move(pos, now)
			}
		case ui.PointerRelease, ui.PointerCancel:
			pad.release(now, e.Kind == ui.PointerCancel)
		}
		loop.Start()
	})
}

func (a *app) screenCapsule() {
	size := ui.Current().Size()
	left, collapsed := ui.NewSignal(false), ui.NewSignal(false)
	// Retain the draggable handle. Sliding the controls out of view keeps
	// the same editor mounted while the desktop occupies the whole screen.
	ui.Row().KeepFocus().Style(s.Position(s.Absolute), s.Top(6), s.Background(s.Hex("#101829").Alpha(.8)), s.Radius(20), s.Dynamic(func() s.Attr {
		if left.Get() {
			return s.Left(8)
		}
		return s.Right(8)
	})).Children(func() {
		ui.Box().Role(ui.RoleButton).Label("收起或展开浮控").OnClick(func() {
			if !a.keyboardOpen.Peek() {
				collapsed.Set(!collapsed.Peek())
			}
		}).OnPointer(func(e ui.PointerEvent) {
			if e.Kind == ui.PointerMove {
				left.Set(e.Window.X < size.Get().Width/2)
			}
		}).Style(s.Width(40), s.Height(40), s.Align(s.Center), s.Justify(s.Center)).Children(func() { ui.Text("●").Style(s.TextColor(s.Hex("#ffffff"))) })
		iconButton("退出全屏", "back", s.Hex("#ffffff"), func() {
			a.dismissKeyboard()
			a.desktop.full = false
			a.desktop.exitLandscape = size.Get().Width > size.Get().Height
			a.refresh()
		}).Style(s.Width(40), s.Basis(40), s.Height(40), s.Grow(0), s.Background(s.Transparent))
	})
	ui.Column().Style(s.Position(s.Absolute), s.Left(10), s.Right(10), s.Bottom(6), s.Gap(4), s.Dynamic(func() s.Attr {
		if collapsed.Get() && !a.keyboardOpen.Get() {
			return s.Translate(0, size.Get().Height)
		}
		return s.Of()
	})).Children(a.actions)
}
