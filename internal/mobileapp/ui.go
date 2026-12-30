package mobileapp

import (
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/buildinfo"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/i18n"
)

var accent = s.Hex("#3B82F6")

func row(content func()) {
	ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center), s.NoShrink(true)).Children(content)
}

func button(title string, action func()) ui.Element {
	return ui.Box().Role(ui.RoleButton).Label(title).OnClick(action).Style(
		s.Height(44), s.Grow(1), s.Basis(0), s.Padding(0, 8),
		s.Background(slateControlBg), s.TextColor(slateText),
		s.BorderWidth(1), s.BorderColor(slateBorderSubtle),
		s.Radius(radiusControl),
		s.Align(s.Center), s.Justify(s.Center),
		s.FontSize(14.5), s.FontWeight(s.Semibold), s.TextAlign(s.Center), s.LineHeight(1.15),
		s.Pressed(s.Scale(.96)),
		ui.Animate(&ui.Transition{Pose: true, Animation: ui.Animation{Duration: 90 * time.Millisecond}}),
	).Children(func() {
		ui.Text(title).Style(s.MaxLines(1), s.TextAlign(s.Center))
	})
}

func primary(title string, action func()) {
	button(title, action).Style(
		s.Background(slateAccent), s.TextColor(s.RGB(255, 255, 255)),
		s.BorderWidth(0), s.Height(56), s.Radius(radiusPrimary), s.FontSize(16),
	)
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
	remote.after = context.After
	remote.uiLang = remote.resolveLocale(context)
	ui.Watch(func() domain.Language { return remote.resolveLocale(context) }, func(lang, _ domain.Language) {
		remote.uiLang = lang
	})
	remote.applyTheme(context)
	ui.Watch(func() bool { return context.Theme().Dark }, func(dark, _ bool) {
		remote.dark = dark
		remote.syncSystemBars(dark)
	})
	safeArea := context.SafeArea()
	// The system can hide its full-width docked IME while leaving the text client
	// focused. Use a tablet-aware threshold and never dismiss an actively focused
	// editor on iPad where floating or external hardware keyboards keep safeArea small.
	ui.Watch(func() bool {
		threshold := float32(90)
		if remote.desktop.isTablet() {
			threshold = 150
		}
		return safeArea.Get().Bottom > threshold
	}, func(covered, wasCovered bool) {
		if wasCovered && !covered && !remote.isBuiltinKeyboardActive() {
			if remote.desktop.isTablet() && remote.editor != nil && remote.editor.Focused() {
				return
			}
			remote.dismissKeyboard()
		}
	})
	watch(remote, func() bool { return remote.handset != nil }, func() {
		if remote.handset != nil {
			remote.handset.sheet()
		}
	})
	ui.DynamicOn(func() bool { remote.revision.Get(); return remote.blackout }, func(black bool) {
		if !black {
			size := context.Size()
			ui.Watch(size.Get, func(sz, _ ui.Size) {
				v := &remote.desktop
				prevEdge := remote.preferredMaxEdge()
				prevSuppress := remote.suppressProximitySensor()
				wasLandscape := v.isLandscape()
				v.viewportW, v.viewportH = sz.Width, sz.Height
				nowLandscape := v.isLandscape()
				if !nowLandscape && v.physicalOrientation != "landscape" {
					v.exitLandscape = false
				}
				if remote.suppressProximitySensor() != prevSuppress {
					remote.syncPower()
					remote.handset.sync()
				}
				// Rotating a phone into landscape triggers pure screen mode unless suppressed by exitLandscape.
				if !v.isTablet() && !wasLandscape && nowLandscape && !v.open && !v.exitLandscape && remote.canAutoOpenScreen() {
					remote.autoOpenScreen(true)
					return
				}
				if !v.open {
					remote.maybeAutoOpenScreen()
					if v.open {
						return
					}
				}
				if v.open {
					remote.syncFitViewport()
				}
				if v.open && v.state.Active && remote.preferredMaxEdge() != prevEdge {
					follow := false
					remote.pad.send(command{Type: "screen", Action: "zoom", Zoom: 1, Follow: &follow, MaxEdge: remote.preferredMaxEdge()})
				}
			})
			if sz := size.Get(); sz.Width > 0 && sz.Height > 0 {
				remote.desktop.viewportW, remote.desktop.viewportH = sz.Width, sz.Height
				remote.maybeAutoOpenScreen()
			}
			ui.DynamicOn(func() bool {
				remote.revision.Get()
				v := &remote.desktop
				bounds := size.Get()
				if bounds.Width <= bounds.Height && v.physicalOrientation != "landscape" {
					v.exitLandscape = false
				}
				return v.open
			}, func(screenOpen bool) {
				remote.dismissKeyboard()
				remote.setFullscreenSystemBars(screenOpen)
				if screenOpen {
					remote.fullscreenDesktop()
				} else {
					remote.content()
				}
			})
			remote.volumeHUDOverlay()
			remote.hostDropdown(size)
			remote.clipboardBannerOverlay()
			remote.attachSheetOverlay()
			remote.clipboardSheetOverlay()
			remote.screenQualityMenuOverlay()
			return
		}
		safe := context.SafeArea()
		ui.Box().Role(ui.RoleButton).Label("轻触唤醒").OnClick(func() {
			remote.blackout = false
			remote.suppressUntil = context.Now().Add(350 * time.Millisecond)
			remote.blackoutWakeUntil = context.Now().Add(350 * time.Millisecond)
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
	light, dark := slateUITheme(false), slateUITheme(true)
	switch remote.prefs.Theme {
	case "dark":
		context.SetTheme(dark)
	case "light":
		context.SetTheme(light)
	default:
		context.SetThemes(light, dark)
	}
	remote.dark = context.Theme().Dark
	remote.syncSystemBars(remote.dark)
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
	ui.Column().OnTouch(func(ui.Touch) { remote.lastActivity = context.Now() }).Style(s.Width(s.Fill), s.Height(s.Fill), s.Dynamic(func() s.Attr {
		gap, pad := float32(8), float32(10)
		if remote.keyboardOpen.Get() {
			gap, pad = 6, 8
		}
		th := remotePalette(context.Theme().Dark)
		return s.Of(s.Background(th.Canvas), s.Gap(gap), s.Padding(pad, 12))
	})).Children(func() {
		type header struct {
			connected, reconnecting, settings, debugDiagOpen, recent, dark, hover, control, menuOpen bool
			desktopAvail, desktopOpen, hasHandset                                                    bool
			host, status, banners, activeHost, ip                                                    string
		}
		watch(remote, func() header {
			return header{
				remote.connected, remote.reconnecting, remote.settings, remote.desktop.debugDiagOpen && remote.screenDiagnosticsAllowed(), len(remote.recent) > 0,
				context.Theme().Dark, remote.dropHover, remote.hasControl(), remote.hostMenuOpen,
				remote.desktop.state.Available && remote.hasControl(), remote.desktop.open, remote.handset != nil,
				remote.info.HostName, remote.status, strings.Join(remote.versions.banners(remote.info), "\x00"),
				remote.cluster.ActiveHostID, remote.info.ConnectedIP,
			}
		}, func() {
			dark := context.Theme().Dark
			th := remotePalette(dark)
			topIconBtn := func(label, icon string, fg, bg, border s.Color, action func()) ui.Element {
				return ui.Box().KeepFocus().Role(ui.RoleButton).Label(label).OnClick(action).Style(
					s.Width(36), s.Basis(36), s.Height(36), s.Grow(0), s.NoShrink(true),
					s.Radius(radiusControl), s.Background(bg),
					s.BorderWidth(1), s.BorderColor(border),
					s.Align(s.Center), s.Justify(s.Center),
					s.Pressed(s.Scale(.93)),
					ui.Animate(&ui.Transition{Pose: true, Animation: ui.Animation{Duration: 90 * time.Millisecond}}),
				).Draw(func(p *ui.Painter, r ui.Rect) {
					drawIcon(p, r, icon, fg)
				})
			}

			ui.Row().KeepFocus().Style(s.Width(s.Fill), s.Height(40), s.NoShrink(true), s.Align(s.Center), s.Gap(6)).Children(func() {
				if remote.settings {
					if remote.desktop.debugDiagOpen && remote.screenDiagnosticsAllowed() {
						lang := remote.resolveLocale(context)
						topIconBtn("返回", "back", th.Text, th.ControlBg, th.BorderSubtle, func() {
							remote.closeDebugDiagPage()
						})
						ui.Box().Style(s.Grow(1), s.Basis(0), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
							ui.Text(i18n.T(lang, "mobile.diag.title")).Style(s.TextAlign(s.Center), s.MaxLines(1), s.FontSize(17), s.FontWeight(s.Semibold), s.TextColor(th.Text))
						})
						ui.Box().Style(s.Width(36), s.Basis(36), s.Height(36), s.Grow(0), s.NoShrink(true))
						return
					}
					topIconBtn("返回", "back", th.Text, th.ControlBg, th.BorderSubtle, func() {
						remote.closeHostMenu()
						remote.closeDebugDiagPage()
						remote.closeScreen()
						remote.dismissKeyboard()
						remote.settings = false
						remote.refresh()
					})
					ui.Box().Style(s.Grow(1), s.Basis(0), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
						ui.Text("设置").Style(s.TextAlign(s.Center), s.MaxLines(1), s.FontSize(17), s.FontWeight(s.Semibold), s.TextColor(th.Text))
					})
					ui.Box().Style(s.Width(36), s.Basis(36), s.Height(36), s.Grow(0), s.NoShrink(true))
					return
				}

				showCapsule := remote.connected || len(remote.recent) > 0
				if !showCapsule {
					ui.Box().Style(s.Grow(1), s.Basis(0), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
						ui.Text("Mypeless Remote").Style(s.TextAlign(s.Center), s.MaxLines(1), s.FontSize(17), s.FontWeight(s.Semibold), s.TextColor(th.Text))
					})
					return
				}

				// Left: status capsule (left-aligned, clean single-row anchor).
				capsuleLabel := "未连接"
				capsuleText := "未连接"
				dotColor := th.TextMuted
				if remote.connected {
					capsuleLabel = "已连接"
					capsuleText = "已连接"
					if remote.info.HostName != "" {
						capsuleLabel = "已连接 · " + remote.info.HostName
						capsuleText = remote.info.HostName
					}
					dotColor = th.LiveHold
					if remote.reconnecting {
						capsuleLabel = "重连中…"
						capsuleText = "重连中…"
						dotColor = th.Warning
					}
				}
				pillBorder := th.BorderSubtle
				if remote.hostMenuOpen {
					pillBorder = th.Accent.Alpha(0.55)
				}
				rot := float32(0)
				if remote.hostMenuOpen {
					rot = 180
				}
				ui.Box().KeepFocus().Style(s.Grow(1), s.Basis(0), s.Align(s.Start), s.Justify(s.Center), s.MinWidth(0)).Children(func() {
					ui.Row().KeepFocus().Role(ui.RoleButton).Label(capsuleLabel).OnClick(func() {
						remote.lastActivity = context.Now()
						remote.toggleHostMenu()
					}).Style(
						s.Height(36), s.Padding(0, 12), s.Gap(6), s.MaxWidth(s.Fill),
						s.Radius(radiusPill), s.Background(th.ControlBg),
						s.BorderWidth(1), s.BorderColor(pillBorder),
						s.Align(s.Center), s.Justify(s.Center),
						s.Pressed(s.Scale(.96)),
						ui.Animate(&ui.Transition{Pose: true, Animation: ui.Animation{Duration: 90 * time.Millisecond}}),
					).Children(func() {
						ui.Box().Style(s.Width(7), s.Height(7), s.Radius(4), s.Background(dotColor), s.NoShrink(true))
						ui.Text(capsuleText).Style(s.FontSize(14), s.FontWeight(s.Semibold), s.TextColor(th.Text), s.MaxLines(1), s.SingleLine(true), s.Ellipsis("…"), s.Shrink(1))
						ui.Box().Style(s.Width(12), s.Height(12), s.NoShrink(true), s.Rotate(rot)).Draw(func(p *ui.Painter, r ui.Rect) {
							drawIcon(p, r, "chevron-down", th.TextMuted)
						})
					})
				})

				// Right: compact high-frequency action group (all 36pt tall on the exact same row).
				if remote.connected && remote.handset != nil {
					h := remote.handset
					watch(remote, h.buttonLabel, func() {
						label := h.buttonLabel()
						if !h.HandsetModeEnabled {
							ui.Box().KeepFocus().Role(ui.RoleButton).Label(label).OnClick(func() {
								remote.lastActivity = context.Now()
								h.toggle()
							}).Style(
								s.Width(36), s.Basis(36), s.Height(36), s.Grow(0), s.NoShrink(true),
								s.Radius(radiusControl), s.Background(th.ControlBg),
								s.BorderWidth(1), s.BorderColor(th.BorderSubtle),
								s.Align(s.Center), s.Justify(s.Center),
								s.Pressed(s.Scale(.93)),
								ui.Animate(&ui.Transition{Pose: true, Animation: ui.Animation{Duration: 90 * time.Millisecond}}),
							).Draw(func(p *ui.Painter, r ui.Rect) {
								drawRaiseIcon(p, r, th.Text)
							})
							return
						}
						short, state := h.topStatus()
						bg, border, fg := th.AccentSoft, th.Accent.Alpha(0.32), th.AccentText
						switch state {
						case "live":
							bg, border, fg = th.LiveLocked, s.Transparent, th.White
						case "arming":
							bg, border, fg = th.AccentSoft, th.Accent.Alpha(0.45), th.AccentText
						case "ready":
							bg, border, fg = th.SuccessSoft, th.LiveLocked.Alpha(0.35), th.SuccessText
						case "muted":
							bg, border, fg = th.WarningSoft, th.Warning.Alpha(0.38), th.WarningText
						}
						ui.Row().KeepFocus().Role(ui.RoleButton).Label(label).OnClick(func() {
							remote.lastActivity = context.Now()
							h.toggle()
						}).Style(
							s.Height(36), s.Padding(0, 10), s.Gap(4), s.NoShrink(true),
							s.Radius(radiusPill), s.Background(bg),
							s.BorderWidth(1), s.BorderColor(border),
							s.Align(s.Center), s.Justify(s.Center),
							s.Pressed(s.Scale(.95)),
							ui.Animate(&ui.Transition{Pose: true, Animation: ui.Animation{Duration: 90 * time.Millisecond}}),
						).Children(func() {
							ui.Box().Style(s.Width(16), s.Height(16), s.NoShrink(true)).Draw(func(p *ui.Painter, r ui.Rect) {
								drawRaiseIcon(p, r, fg)
							})
							ui.Text(short).Style(s.FontSize(12.5), s.FontWeight(s.Semibold), s.TextColor(fg), s.MaxLines(1))
						})
					})
				}

				if remote.connected && remote.desktop.state.Available && remote.hasControl() {
					fg, bg, border := th.Text, th.ControlBg, th.BorderSubtle
					if remote.desktop.open {
						fg, bg, border = th.AccentText, th.AccentSoft, th.Accent.Alpha(0.38)
					}
					lang := remote.resolveLocale(context)
					ui.Row().KeepFocus().Role(ui.RoleButton).Label(i18n.T(lang, "desktop.openMode")).OnClick(func() {
						remote.lastActivity = context.Now()
						if remote.desktop.open {
							remote.closeScreen()
						} else {
							remote.openScreen()
						}
					}).Style(
						s.Height(36), s.Padding(0, 9), s.Gap(4), s.NoShrink(true),
						s.Radius(radiusControl), s.Background(bg),
						s.BorderWidth(1), s.BorderColor(border),
						s.Align(s.Center), s.Justify(s.Center),
						s.Pressed(s.Scale(.95)),
						ui.Animate(&ui.Transition{Pose: true, Animation: ui.Animation{Duration: 90 * time.Millisecond}}),
					).Children(func() {
						ui.Box().Style(s.Width(14), s.Height(14), s.NoShrink(true)).Draw(func(p *ui.Painter, r ui.Rect) {
							drawIcon(p, r, "monitor", fg)
						})
						ui.Text(i18n.T(lang, "desktop.short")).Style(
							s.FontSize(12.5), s.FontWeight(s.Semibold), s.TextColor(fg), s.MaxLines(1),
						)
					})
				} else if remote.connected {
					topIconBtn("省电黑屏", "oled", th.Text, th.ControlBg, th.BorderSubtle, func() {
						remote.lastActivity = context.Now()
						remote.black()
					})
				}

				if remote.connected && remote.hasControl() {
					ui.DynamicOn(func() [3]int {
						remote.revision.Get()
						cl := 0
						if remote.clipTick != nil {
							cl = remote.clipTick.Get()
						}
						open := 0
						if remote.clip.sheetOpen {
							open = 1
						}
						dot := 0
						if remote.clip.banner != nil || len(remote.clip.history) > 0 {
							dot = 1
						}
						return [3]int{cl, open, dot}
					}, func([3]int) {
						fg, bg, border := th.Text, th.ControlBg, th.BorderSubtle
						if remote.clip.sheetOpen {
							fg, bg, border = th.AccentText, th.AccentSoft, th.Accent.Alpha(0.38)
						}
						hasDot := remote.clip.banner != nil || len(remote.clip.history) > 0
						ui.Box().KeepFocus().Role(ui.RoleButton).Label("跨端剪贴板").OnClick(func() {
							remote.lastActivity = context.Now()
							if remote.pad.haptic != nil {
								remote.pad.haptic.Selection()
							}
							remote.toggleClipboardSheet()
						}).Style(
							s.Width(36), s.Basis(36), s.Height(36), s.Grow(0), s.NoShrink(true),
							s.Radius(radiusControl), s.Background(bg),
							s.BorderWidth(1), s.BorderColor(border),
							s.Align(s.Center), s.Justify(s.Center),
							s.Pressed(s.Scale(.93)),
							ui.Animate(&ui.Transition{Pose: true, Animation: ui.Animation{Duration: 90 * time.Millisecond}}),
						).Draw(func(p *ui.Painter, r ui.Rect) {
							drawIcon(p, r, "clipboard", fg)
							if hasDot {
								p.FillPath(new(ui.Path).Circle(r.X+r.W-7.5, r.Y+7.5, 2.8), th.Accent)
							}
						})
					})
				}

				watch(remote, func() [2]bool {
					return [2]bool{remote.connected && remote.hasControl() && !remote.reconnecting, remote.muted}
				}, func() {
					if !remote.connected || !remote.hasControl() || remote.reconnecting {
						return
					}
					muteLabel, muteIcon := "静音", "mic"
					muteFg, muteBg, muteBorder := th.Text, th.ControlBg, th.BorderSubtle
					if remote.muted {
						muteLabel, muteIcon = "解除静音", "mic-off"
						muteFg, muteBg, muteBorder = th.White, th.Danger, s.Transparent
					}
					topIconBtn(muteLabel, muteIcon, muteFg, muteBg, muteBorder, func() {
						remote.lastActivity = context.Now()
						remote.setMuted(!remote.muted)
					})
				})

				topIconBtn("设置", "gear", th.Text, th.ControlBg, th.BorderSubtle, func() {
					remote.closeHostMenu()
					remote.stopLANDiscovery()
					remote.closeScreen()
					remote.dismissKeyboard()
					remote.settings = true
					remote.refreshNativeStatus()
					remote.refresh()
				})
			})
			if remote.reconnecting {
				ui.Text("连接中断，正在自动重连…").Style(s.TextColor(th.AccentText), s.FontWeight(s.Semibold), s.FontSize(13))
			}
			ui.Show(func() bool { return !remote.keyboardOpen.Get() }, func() {
				for _, message := range remote.versions.banners(remote.info) {
					ui.Text(message).Style(s.Width(s.Fill), s.FontSize(14), s.Padding(9), s.Background(s.Hex("#ffdf96")), s.TextColor(s.Hex("#573400")), s.Radius(radiusControl))
				}
			})
			remote.androidUpdateBanner()
			if remote.dropHover {
				title := "松手发送到电脑输入框"
				sub := "支持 iOS 截图悬浮窗、相册图片与文件（单文件最大 25 MB，单次最多 9 个）"
				bg := th.Accent
				if !remote.connected || remote.reconnecting {
					title = "请先连接电脑再拖入文件"
					sub = "连接后再将截图或文件拖入此页面"
					bg = s.Hex("#64748b")
				} else if !remote.hasControl() {
					title = "当前未持有控制权"
					sub = "请先点击「请求控制」后再拖入文件"
					bg = th.Warning
				}
				ui.Column().Style(s.Width(s.Fill), s.Padding(16, 14), s.Background(bg), s.Radius(radiusPrimary), s.Align(s.Center), s.Justify(s.Center), s.Gap(4), s.NoShrink(true)).Children(func() {
					ui.Text(title).Style(s.FontSize(16), s.FontWeight(s.Bold), s.TextColor(th.White), s.TextAlign(s.Center))
					ui.Text(sub).Style(s.FontSize(12), s.TextColor(th.White.Alpha(0.86)), s.TextAlign(s.Center))
				})
			}
			if remote.status != "" {
				ui.Text(remote.status).KeepFocus().Style(s.TextColor(th.TextMuted), s.Background(th.ControlBg), s.FontSize(13.5), s.Padding(6, 10), s.Radius(radiusControl), remote.statusPosition(52))
			}
		})
		ui.DynamicOn(func() string {
			remote.revision.Get()
			return remote.watchHostsKey()
		}, func(key string) {
			if key != "" {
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
				ui.ScrollView().Style(s.Width(s.Fill), s.Grow(1)).Children(func() {
					ui.Column().Style(s.Width(s.Fill), s.Gap(10), s.Padding(0, 0, 20, 0)).Children(func() {
						remote.dynamic(func() {
							if remote.desktop.debugDiagOpen && remote.screenDiagnosticsAllowed() {
								remote.debugDiagPage()
								return
							}
							remote.preferences()
						})
					})
				})
			case "pad":
				if remote.hasControl() && !remote.reconnecting {
					voiceGuideFor(remote).maybeShowFirst(context)
				}
				remote.sessionAlerts()
				remote.remoteStage()
				ui.DynamicOn(func() bool { remote.revision.Get(); return remote.prefs.OLEDAutoBlackout }, func(enabled bool) {
					if enabled {
						remote.autoBlackout()
					}
				})
				ui.Show(func() bool { remote.revision.Get(); return !remote.reconnecting && remote.hasControl() }, func() {
					ui.Show(func() bool { return !remote.keyboardOpen.Get() }, func() {
						remote.unifiedTouchBarDeck()
						remote.inputMirrorVoiceCapsule()
					})
					remote.remoteActions()
				})
			}
		})
		remote.debugFooter()
	})
}

func (remote *app) debugFooter() {
	ui.Show(func() bool {
		remote.revision.Get()
		return remote.screenDiagnosticsAllowed() && !remote.keyboardOpen.Get()
	}, func() {
		text := func() string {
			remote.captionTick.Get()
			remote.revision.Get()
			return remote.debugFooterText()
		}
		ui.Show(func() bool { return text() != "" }, func() {
			ui.Row().
				Label("debug-footer").
				PassThrough(true).
				Style(
					s.Position(s.Absolute),
					s.Left(12),
					s.Right(12),
					s.Bottom(0),
					s.Height(10),
					s.ZIndex(5),
					s.Align(s.Center),
					s.Justify(s.Center),
					s.NoShrink(true),
				).
				Children(func() {
					ui.Text(text).PassThrough(true).Style(
						s.FontSize(9),
						s.FontFeatures("tnum"),
						s.TextColor(s.Palette.TextMuted.Alpha(0.55)),
						s.SingleLine(true),
						s.MaxLines(1),
						s.Ellipsis("…"),
					)
				})
		})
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

func hostCompatBadge(lang domain.Language, status hostCompatStatus, th remoteTheme) {
	key := status.labelKey()
	if key == "" {
		return
	}
	bg, fg := th.WarningSoft, th.WarningText
	if status == hostCompatUpdateReady {
		bg, fg = th.AccentSoft, th.AccentText
	}
	ui.Box().Style(s.Padding(2, 6), s.Radius(radiusPill), s.Background(bg), s.NoShrink(true)).Children(func() {
		ui.Text(i18n.T(lang, key)).Style(s.FontSize(10.5), s.FontWeight(s.Semibold), s.TextColor(fg), s.MaxLines(1))
	})
}

func (remote *app) deviceList() {
	ctx := ui.Current()
	th := remotePalette(ctx.Theme().Dark)
	lang := remote.resolveLocale(ctx)
	if len(remote.recent) > 0 {
		ui.Text("可用设备").Style(s.FontSize(14), s.FontWeight(s.Semibold), s.TextColor(th.TextMuted))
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
				compat := remote.hostCompat(link)

				ui.Row().Style(
					s.Width(s.Fill), s.Padding(12, 12), s.Gap(10),
					s.Background(th.StageBg), s.BorderWidth(1), s.BorderColor(th.BorderSubtle),
					s.Radius(radiusPrimary), s.Align(s.Center), s.NoShrink(true),
				).Children(func() {
					ui.Row().Role(ui.RoleButton).Label(title).OnClick(func() {
						remote.openPairing(link)
					}).Style(s.Grow(1), s.Basis(0), s.Gap(12), s.Align(s.Center)).Children(func() {
						osIconBadge(osKind)
						ui.Column().Style(s.Grow(1), s.Basis(0), s.Gap(3)).Children(func() {
							ui.Text(title).Style(s.FontSize(16), s.FontWeight(s.Semibold), s.TextColor(th.Text), s.MaxLines(1))
							statusColor := th.TextMuted
							if remote.found[link].online {
								statusColor = th.AccentText
							}
							ui.Text(remote.hostStatus(link)).Style(s.FontSize(13), s.TextColor(statusColor), s.MaxLines(1))
							ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
								ui.Text(subtitle).Style(s.FontSize(12), s.TextColor(th.TextMuted), s.MaxLines(1), s.Shrink(1))
								if compat != hostCompatOK {
									hostCompatBadge(lang, compat, th)
								}
							})
						})
						ui.Box().Style(s.Height(30), s.Padding(0, 10), s.Radius(10), s.Background(th.AccentSoft), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Children(func() {
							action := "连接 ›"
							if link == remote.currentRoomLink() {
								if remote.connected {
									action = "当前"
								} else if remote.connecting {
									action = "连接中"
								}
							}
							ui.Text(action).Style(s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(th.AccentText), s.TextAlign(s.Center), s.LineHeight(1.15), s.MaxLines(1))
						})
					})
					if !remote.connected && !remote.connecting {
						button("✕", func() {
							remote.pad.haptic.Selection()
							remote.removeRecent(link)
						}).Style(s.Height(30), s.Width(30), s.Basis(30), s.Grow(0), s.Radius(10), s.FontSize(12), s.TextColor(th.TextMuted))
					}
				})
			}
		})
	}
}

func osPlatformPillLabel(osKind string) string {
	switch osKind {
	case "macos":
		return "Mac"
	case "windows":
		return "Windows"
	case "linux":
		return "Linux"
	default:
		return "电脑"
	}
}

func drawRadarIcon(painter *ui.Painter, rect ui.Rect, color s.Color) {
	cx := rect.X + rect.W/2
	cy := rect.Y + rect.H/2
	painter.FillPath(new(ui.Path).Circle(cx, cy, 2.0), color)
	for _, rad := range []float32{4.8, 7.6} {
		left := new(ui.Path).MoveTo(cx-rad*0.72, cy-rad*0.72).QuadTo(cx-rad*1.12, cy, cx-rad*0.72, cy+rad*0.72)
		right := new(ui.Path).MoveTo(cx+rad*0.72, cy-rad*0.72).QuadTo(cx+rad*1.12, cy, cx+rad*0.72, cy+rad*0.72)
		painter.StrokePath(left, 1.7, color)
		painter.StrokePath(right, 1.7, color)
	}
}

func lanEndpointText(dev lanDevice) string {
	if dev.Port > 0 && dev.Port != 19421 {
		return dev.IP + ":" + strconv.Itoa(dev.Port)
	}
	return dev.IP
}

func (remote *app) lanDiscoveryPanel() {
	ctx := ui.Current()
	th := remotePalette(ctx.Theme().Dark)
	devices := remote.lan.devices

	ui.Column().Style(
		s.Width(s.Fill), s.Padding(14, 14), s.Gap(10),
		s.Background(th.StageBg), s.BorderWidth(1), s.BorderColor(th.BorderSubtle),
		s.Radius(radiusStage), s.Shadow(th.ShadowSoft), s.NoShrink(true),
	).Children(func() {
		// Header row: scanning status + compact Refresh / Stop pills.
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
			ui.Column().Style(s.Grow(1), s.Basis(0), s.MinWidth(0), s.Gap(2)).Children(func() {
				ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
					dotColor := th.Accent
					if len(devices) > 0 {
						dotColor = th.LiveHold
					}
					ui.Box().Style(s.Width(7), s.Height(7), s.Radius(4), s.Background(dotColor), s.NoShrink(true))
					ui.Text("附近设备").Style(s.FontSize(15.5), s.FontWeight(s.Semibold), s.TextColor(th.Text), s.MaxLines(1))
				})
				sub := "正在扫描局域网 · 电脑端也可看见此手机"
				if remote.lan.pendingHost != "" {
					sub = "等待电脑端确认连接请求"
				} else if len(devices) > 0 {
					sub = fmt.Sprintf("已发现 %d 台电脑 · 点击即可发起连接", len(devices))
				}
				ui.Text(sub).Style(s.FontSize(12), s.TextColor(th.TextMuted), s.LineHeight(1.3), s.MaxLines(2))
			})
			ui.Row().Style(s.Gap(6), s.Align(s.Center), s.NoShrink(true)).Children(func() {
				ui.Box().Role(ui.RoleButton).Label("刷新查找").OnClick(func() {
					remote.pad.haptic.Selection()
					remote.refreshLANDiscovery()
				}).Style(
					s.Height(30), s.Padding(0, 10), s.Radius(radiusPill),
					s.Background(th.ControlActive), s.Align(s.Center), s.Justify(s.Center),
					s.Pressed(s.Scale(.95)),
					ui.Animate(&ui.Transition{Pose: true, Animation: ui.Animation{Duration: 90 * time.Millisecond}}),
				).Children(func() {
					ui.Text("刷新").Style(s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(th.Text), s.MaxLines(1))
				})
				ui.Box().Role(ui.RoleButton).Label("停止查找").OnClick(func() {
					remote.pad.haptic.Selection()
					remote.stopLANDiscovery()
				}).Style(
					s.Height(30), s.Padding(0, 10), s.Radius(radiusPill),
					s.Background(th.ControlActive), s.Align(s.Center), s.Justify(s.Center),
					s.Pressed(s.Scale(.95)),
					ui.Animate(&ui.Transition{Pose: true, Animation: ui.Animation{Duration: 90 * time.Millisecond}}),
				).Children(func() {
					ui.Text("停止").Style(s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(th.TextMuted), s.MaxLines(1))
				})
			})
		})

		ui.Box().Style(s.Width(s.Fill), s.Height(1), s.Background(th.BorderSubtle))

		if remote.lan.pendingHost != "" {
			ui.Column().Style(
				s.Width(s.Fill), s.Padding(14, 12), s.Gap(10),
				s.Background(th.AccentSoft), s.BorderWidth(1), s.BorderColor(th.Accent.Alpha(0.28)),
				s.Radius(radiusSubrow), s.Align(s.Center), s.NoShrink(true),
			).Children(func() {
				ui.Box().Style(s.Width(24), s.Height(24), s.NoShrink(true)).Draw(func(p *ui.Painter, r ui.Rect) {
					drawIcon(p, r, "loading", th.Accent)
				})
				ui.Text("等待「"+remote.lan.pendingHost+"」允许连接…").Style(
					s.FontSize(15), s.FontWeight(s.Semibold), s.TextColor(th.Text), s.TextAlign(s.Center),
				)
				ui.Text("请在电脑端 Mypeless 点击「允许连接」（60 秒内有效）").Style(
					s.FontSize(12.5), s.TextColor(th.TextMuted), s.TextAlign(s.Center), s.LineHeight(1.4),
				)
				ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
					ui.Box().Role(ui.RoleButton).Label("取消").OnClick(func() {
						remote.pad.haptic.Selection()
						remote.cancelLANPairRequest()
						remote.refresh()
					}).Style(
						s.Grow(1), s.Basis(0), s.Height(38), s.Radius(radiusControl),
						s.Background(th.ControlActive), s.Align(s.Center), s.Justify(s.Center),
						s.Pressed(s.Scale(.96)),
						ui.Animate(&ui.Transition{Pose: true, Animation: ui.Animation{Duration: 90 * time.Millisecond}}),
					).Children(func() {
						ui.Text("取消").Style(s.FontSize(13.5), s.FontWeight(s.Semibold), s.TextColor(th.Text), s.MaxLines(1))
					})
					ui.Box().Role(ui.RoleButton).Label("改用扫码").OnClick(func() {
						remote.pad.haptic.Selection()
						remote.scan()
					}).Style(
						s.Grow(1), s.Basis(0), s.Height(38), s.Radius(radiusControl),
						s.Background(th.Accent), s.Align(s.Center), s.Justify(s.Center),
						s.Pressed(s.Scale(.96)),
						ui.Animate(&ui.Transition{Pose: true, Animation: ui.Animation{Duration: 90 * time.Millisecond}}),
					).Children(func() {
						ui.Text("改用扫码").Style(s.FontSize(13.5), s.FontWeight(s.Semibold), s.TextColor(th.White), s.MaxLines(1))
					})
				})
			})
			return
		}

		if len(devices) == 0 {
			ui.Column().Style(s.Width(s.Fill), s.Padding(14, 8, 10, 8), s.Align(s.Center), s.Gap(8)).Children(func() {
				ui.Box().Style(s.Width(24), s.Height(24), s.NoShrink(true)).Draw(func(p *ui.Painter, r ui.Rect) {
					drawIcon(p, r, "loading", th.Accent)
				})
				ui.Text("暂未发现附近电脑").Style(s.FontSize(14.5), s.FontWeight(s.Semibold), s.TextColor(th.Text), s.TextAlign(s.Center))
				ui.Text("请确认手机与电脑在同一 Wi-Fi 且电脑已打开 Mypeless。也可使用上方「扫码配对」或下方「手动输入配对链接」。").Style(
					s.FontSize(12.5), s.TextColor(th.TextMuted), s.TextAlign(s.Center), s.LineHeight(1.4),
				)
			})
			return
		}

		for i, item := range devices {
			dev := item
			if i > 0 {
				ui.Box().Style(s.Width(s.Fill), s.Height(1), s.Background(th.BorderSubtle))
			}
			pairedLink := remote.lan.pairedLinks[dev.ID]
			isPaired := pairedLink != ""
			refreshed := isPaired && remote.lan.refreshedLinks[pairedLink]
			osKind := normalizeHostOS(dev.OS, dev.Host)
			displayName := lanDisplayName(dev)
			rowLabel := "请求连接 " + displayName
			if isPaired {
				rowLabel = "连接 " + displayName
			}

			endpoint := lanEndpointText(dev)
			if refreshed {
				endpoint += " · 地址已刷新"
			}

			pillLabel := "请求连接"
			pillBg := th.AccentSoft
			pillFg := th.AccentText
			if isPaired {
				pillLabel = "连接"
				pillBg = th.Accent
				pillFg = th.White
			}

			osPillBg := th.ControlActive
			osPillFg := th.TextMuted
			if osKind == "windows" {
				osPillBg = s.Hex("#0284c7").Alpha(0.14)
				osPillFg = s.Hex("#0284c7")
				if th.Dark {
					osPillFg = s.Hex("#38bdf8")
				}
			}

			ui.Row().Role(ui.RoleButton).Label(rowLabel).OnClick(func() {
				remote.pad.haptic.Selection()
				remote.selectLANDevice(dev)
			}).Style(
				s.Width(s.Fill), s.Padding(6, 2), s.Gap(10),
				s.Radius(radiusControl), s.Align(s.Center), s.NoShrink(true),
				s.Pressed(s.Scale(.98)),
				ui.Animate(&ui.Transition{Pose: true, Animation: ui.Animation{Duration: 90 * time.Millisecond}}),
			).Children(func() {
				osIconBadge(osKind)
				ui.Column().Style(s.Grow(1), s.Basis(0), s.MinWidth(0), s.Gap(4)).Children(func() {
					ui.Text(displayName).Style(
						s.FontSize(15), s.FontWeight(s.Semibold), s.TextColor(th.Text),
						s.MaxLines(1), s.SingleLine(true), s.Ellipsis("…"),
					)
					ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6)).Children(func() {
						ui.Box().Style(
							s.Padding(1, 6), s.Radius(radiusPill), s.Background(osPillBg),
							s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
						).Children(func() {
							ui.Text(osPlatformPillLabel(osKind)).Style(s.FontSize(10.5), s.FontWeight(s.Semibold), s.TextColor(osPillFg), s.MaxLines(1))
						})
						addrColor := th.TextMuted
						if refreshed {
							addrColor = th.LiveHold
						}
						ui.Text(endpoint).Style(
							s.FontSize(12), s.TextColor(addrColor),
							s.MaxLines(1), s.SingleLine(true), s.Ellipsis("…"), s.Shrink(1),
						)
					})
				})
				ui.Box().Style(
					s.Height(28), s.Padding(0, 10), s.Radius(radiusPill),
					s.Background(pillBg), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
				).Children(func() {
					ui.Text(pillLabel).Style(s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(pillFg), s.MaxLines(1))
				})
			})
		}
	})
}

func (remote *app) pairingPage() {
	ctx := ui.Current()
	th := remotePalette(ctx.Theme().Dark)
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
		ui.Column().Style(s.Gap(12), s.Padding(12, 4, 24, 4)).Children(func() {
			ui.Column().Style(s.Gap(4)).Children(func() {
				ui.Text("连接电脑").Style(s.FontSize(28), s.FontWeight(s.Bold), s.TextColor(th.Text))
				ui.Text("同一局域网内，点选已保存的电脑、查找附近设备或扫码配对。").Style(s.FontSize(13.5), s.TextColor(th.TextMuted), s.LineHeight(1.35))
			})
			if remote.prefs.KeepAlive {
				tip := "锁屏保持连接 · 断线自动重连"
				if remote.prefs.CallKitKeepAlive {
					tip = "通话期间保持连接 · 断线自动重连"
				}
				ui.Box().Style(
					s.Width(s.Fill), s.Padding(9, 12), s.Radius(radiusControl),
					s.Background(th.StageBg), s.BorderWidth(1), s.BorderColor(th.BorderSubtle),
					s.Align(s.Center), s.Justify(s.Center),
				).Children(func() {
					ui.Text(tip).Style(s.FontSize(12.5), s.FontWeight(s.Medium), s.TextColor(th.AccentText), s.TextAlign(s.Center))
				})
			}
			if remote.lan.guideHost != "" {
				ui.Column().Style(
					s.Width(s.Fill), s.Padding(12, 14), s.Gap(5),
					s.Background(th.AccentSoft), s.BorderWidth(1), s.BorderColor(th.Accent.Alpha(0.28)),
					s.Radius(radiusSubrow), s.NoShrink(true),
				).Children(func() {
					ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
						ui.Text("配对「"+remote.lan.guideHost+"」").Style(
							s.Grow(1), s.Basis(0), s.FontSize(14.5), s.FontWeight(s.Semibold), s.TextColor(th.AccentText),
							s.MaxLines(1), s.Ellipsis("…"),
						)
						ui.Box().Role(ui.RoleButton).Label("关闭配对提示").OnClick(func() {
							remote.lan.guideHost = ""
							remote.refresh()
						}).Style(s.Width(24), s.Height(24), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Draw(func(p *ui.Painter, r ui.Rect) {
							drawIcon(p, r, "close", th.AccentText)
						})
					})
					ui.Text("请在电脑端 Mypeless 打开配对二维码，点击「扫码配对」或下方手动输入 32 位房间码完成授权。").Style(
						s.FontSize(12.5), s.TextColor(th.Text), s.LineHeight(1.4),
					)
				})
			}
			row(func() {
				button("扫码配对", remote.scan).Style(
					s.Grow(12), s.Basis(0), s.Height(52), s.Radius(radiusPrimary),
					s.Background(th.Accent), s.TextColor(th.White), s.BorderWidth(0),
					s.FontSize(15.5), s.FontWeight(s.Semibold),
				)
				findBg, findBorder, findFg := th.ControlBg, th.BorderSubtle, th.Text
				findIcon := th.AccentText
				if remote.lan.open {
					findBg, findBorder, findFg = th.AccentSoft, th.Accent.Alpha(0.38), th.AccentText
					findIcon = th.AccentText
				}
				ui.Row().Role(ui.RoleButton).Label("查找设备").OnClick(func() {
					remote.pad.haptic.Selection()
					if remote.lan.open {
						remote.stopLANDiscovery()
					} else {
						remote.startLANDiscovery()
					}
				}).Style(
					s.Grow(10), s.Basis(0), s.Height(52), s.Padding(0, 12), s.Gap(7),
					s.Background(findBg), s.BorderWidth(1), s.BorderColor(findBorder),
					s.Radius(radiusPrimary), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
					s.Pressed(s.Scale(.96)),
					ui.Animate(&ui.Transition{Pose: true, Animation: ui.Animation{Duration: 90 * time.Millisecond}}),
				).Children(func() {
					ui.Box().Style(s.Width(18), s.Height(18), s.NoShrink(true)).Draw(func(p *ui.Painter, r ui.Rect) {
						drawRadarIcon(p, r, findIcon)
					})
					ui.Text("查找设备").Style(s.FontSize(15), s.FontWeight(s.Semibold), s.TextColor(findFg), s.MaxLines(1))
				})
			})
			if remote.lan.open {
				remote.lanDiscoveryPanel()
			}
			remote.deviceList()
			label := "手动输入配对链接"
			if remote.manualPair {
				label = "收起手动输入"
			}
			row(func() {
				button(label, func() { remote.manualPair = !remote.manualPair; remote.refresh() }).Style(s.FontSize(14), s.TextColor(th.TextMuted))
			})
			if remote.manualPair {
				ui.Column().Style(
					s.Width(s.Fill), s.Padding(14), s.Gap(10),
					s.Background(th.StageBg), s.BorderWidth(1), s.BorderColor(th.BorderSubtle),
					s.Radius(radiusSubrow), s.NoShrink(true),
				).Children(func() {
					autoPair := func() { remote.autoPair(remote.pair) }
					ui.TextInput(remote.link).OnChange(autoPair).Placeholder("配对链接或 32 位房间码").OnSubmit(remote.pair).Label("房间码").Style(s.Width(s.Fill), s.Height(48))
					row(func() {
						button("粘贴", func() {
							remote.link.Set(ui.Current().Clipboard().Text())
							autoPair()
						}).Style(s.Height(42), s.Background(th.ControlActive))
					})
					row(func() { primary("连接", remote.pair) })
				})
			}
			ui.Text("Mypeless Mobile v"+currentMobileVersion()).Style(s.FontSize(12), s.TextColor(th.TextMuted), s.TextAlign(s.Center), s.Width(s.Fill))
		})
	})
}

func (remote *app) themePicker() {
	context := ui.Current()
	th := remotePalette(context.Theme().Dark)
	current := remote.prefs.Theme
	if current != "light" && current != "dark" {
		current = "auto"
	}
	ui.Row().Style(
		s.Width(s.Fill), s.Height(36), s.Padding(3), s.Gap(4), s.NoShrink(true),
		s.Background(th.ControlBg), s.BorderWidth(1), s.BorderColor(th.BorderSubtle),
		s.Radius(radiusControl), s.Align(s.Center),
	).Children(func() {
		for _, opt := range []struct{ key, label string }{
			{"light", "浅色"},
			{"dark", "深色"},
			{"auto", "跟随系统"},
		} {
			k := opt.key
			selected := current == k
			bg := s.Transparent
			fg := th.TextMuted
			if selected {
				bg = th.AccentSoft
				fg = th.AccentText
			}
			ui.Box().Role(ui.RoleButton).Label(opt.label).OnClick(func() {
				remote.prefs.Theme = k
				remote.applyTheme(context)
				remote.savePreferences()
			}).Style(
				s.Grow(1), s.Basis(0), s.Height(28), s.Radius(9),
				s.Background(bg), s.Align(s.Center), s.Justify(s.Center),
				s.Pressed(s.Scale(.96)),
				ui.Animate(&ui.Transition{Pose: true, Animation: ui.Animation{Duration: 90 * time.Millisecond}}),
			).Children(func() {
				ui.Text(opt.label).Style(s.FontSize(13), s.FontWeight(s.Semibold), s.TextColor(fg), s.MaxLines(1))
			})
		}
	})
}

func (remote *app) debugDiagnosticsSettingsCard(th remoteTheme, lang domain.Language) {
	if !remote.screenDiagnosticsAllowed() {
		return
	}
	ui.Column().Style(
		s.Width(s.Fill), s.Padding(11, 14), s.Gap(7),
		s.Background(th.Surface), s.BorderWidth(1), s.BorderColor(th.BorderSubtle),
		s.Radius(radiusCard), s.NoShrink(true),
	).Children(func() {
		ui.Text(i18n.T(lang, "mobile.debug.section")).Style(s.FontSize(15), s.FontWeight(s.Bold), s.TextColor(th.Text))
		telemetryOn := !remote.captionTelemetryDisabled
		state := i18n.T(lang, "screen.toggle.off")
		if telemetryOn {
			state = i18n.T(lang, "screen.toggle.on")
		}
		hudOn := remote.metricsHUDOpen()
		hudState := i18n.T(lang, "screen.toggle.off")
		if hudOn {
			hudState = i18n.T(lang, "screen.toggle.on")
		}
		row(func() {
			capLabel := i18n.T(lang, "caption.telemetry.toggle")
			btn := button(capLabel+" · "+state, func() {
				remote.setCaptionTelemetryEnabled(!telemetryOn)
			}).Label(capLabel).Style(
				s.Height(35), s.FontSize(13), s.Radius(radiusControl), s.NoShrink(true),
				s.Background(cardControlBg(th)), s.BorderColor(th.BorderSubtle), s.TextColor(th.Text),
			)
			if telemetryOn {
				btn.Style(s.Background(th.AccentSoft), s.BorderColor(th.Accent.Alpha(0.32)), s.TextColor(th.AccentText))
			}
			mBtn := button(i18n.T(lang, "screen.metrics.title")+" · "+hudState, func() {
				remote.toggleMetricsHUD()
				remote.refresh()
			}).Label(i18n.T(lang, "screen.metrics.title")).Style(
				s.Height(35), s.FontSize(13), s.Radius(radiusControl), s.NoShrink(true),
				s.Background(cardControlBg(th)), s.BorderColor(th.BorderSubtle), s.TextColor(th.Text),
			)
			if hudOn {
				mBtn.Style(s.Background(th.AccentSoft), s.BorderColor(th.Accent.Alpha(0.32)), s.TextColor(th.AccentText))
			}
		})
		// Entry card button for Connection Diagnostics & Dual-Channel Speed Test
		entryTitle := i18n.T(lang, "mobile.diag.entry")
		ui.Row().Role(ui.RoleButton).Label(entryTitle).OnClick(func() {
			if remote.pad.haptic != nil {
				remote.pad.haptic.Selection()
			}
			remote.openDebugDiagPage()
		}).Style(
			s.Width(s.Fill), s.Padding(10, 12), s.Gap(8),
			s.Radius(radiusControl), s.Background(th.AccentSoft),
			s.BorderWidth(1), s.BorderColor(th.Accent.Alpha(0.32)),
			s.Align(s.Center), s.NoShrink(true),
			s.Pressed(s.Scale(.98)),
		).Children(func() {
			ui.Column().Style(s.Grow(1), s.Basis(0), s.MinWidth(0), s.Gap(2)).Children(func() {
				ui.Text(entryTitle).Style(s.FontSize(13.5), s.FontWeight(s.Semibold), s.TextColor(th.AccentText), s.MaxLines(1), s.Ellipsis("…"))
				ui.Text(i18n.T(lang, "mobile.diag.entrySub")).Style(s.FontSize(11), s.TextColor(th.TextMuted), s.MaxLines(1), s.Ellipsis("…"))
			})
			ui.Text("›").Style(s.FontSize(18), s.FontWeight(s.Semibold), s.TextColor(th.AccentText), s.NoShrink(true))
		})
		ui.Text("页面最底显示轻量引擎、延迟与内存微指标，全屏远控字幕可轻点展开详情。"+i18n.T(lang, "mobile.debug.screenMetricsHint")).Style(s.FontSize(11.5), s.TextColor(th.TextMuted), s.LineHeight(1.35))
		if !buildinfo.IsDebug() && !isMobileBetaChannel() && remote.prefs.DebugModeUnlocked {
			disableLabel := i18n.T(lang, "mobile.debug.disable")
			button(disableLabel, func() {
				if remote.prefs.DebugModeUnlocked {
					remote.toggleDebugMode(lang)
				}
			}).Label(disableLabel).Style(
				s.Width(s.Fill), s.Height(35), s.FontSize(13), s.Radius(radiusControl), s.NoShrink(true),
				s.Background(cardControlBg(th)), s.BorderColor(th.BorderSubtle), s.TextColor(th.TextMuted),
			)
		}
	})
}

const (
	mobileDebugLogoSilent   = 2 * time.Second
	mobileDebugLogoDuration = 10 * time.Second
	mobileDebugLogoSlop     = 12.0
	mobileDebugLogoTick     = 100 * time.Millisecond
	mobileDebugRingStrokeW  = float32(1.75)
)

var (
	mobileBrandSVGOnce sync.Once
	mobileBrandSVG     *ui.SVG
)

func getMobileBrandSVG() *ui.SVG {
	mobileBrandSVGOnce.Do(func() {
		mobileBrandSVG = ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" width="24" height="24" viewBox="0 0 24 24" fill="none">` +
				`<path d="M6.5 7.8 10.1 15.4" stroke="#7E8BA0" stroke-width="2.15" stroke-linecap="round"/>` +
				`<path d="M13.7 7.8 16.7 15.8" stroke="#748297" stroke-width="2.15" stroke-linecap="round"/>` +
				`<path d="M4.6 12.6 C6.6 9.3 8.9 9.4 11.4 12.8 C13.8 16.1 15.8 15.6 18.2 13.7" stroke="#5EEAD4" stroke-width="1.5" stroke-linecap="round"/>` +
				`<path d="M3.4 16.0 6.5 7.8" stroke="#F8FAFC" stroke-width="2.15" stroke-linecap="round"/>` +
				`<path d="M10.1 15.4 13.7 7.8" stroke="#F8FAFC" stroke-width="2.15" stroke-linecap="round"/>` +
				`<path d="M19.75 8.35 C19.75 7.55 21.45 7.55 21.45 8.35 L21.15 11.2 C21.1 11.7 20.1 11.7 20.05 11.2 Z" fill="#6EE7B7"/>` +
				`<circle cx="20.6" cy="13.3" r="0.98" fill="#4ADEBD"/>` +
				`</svg>`,
		))
	})
	return mobileBrandSVG
}

func mobileBrandBadge(boxSize, iconSize, radius float32) {
	ui.Box().Style(
		s.Width(boxSize),
		s.Height(boxSize),
		s.Radius(radius),
		s.Align(s.Center),
		s.Justify(s.Center),
		s.Background(s.Hex("#12151C")),
		s.BorderWidth(1),
		s.BorderColor(s.LightDark(s.RGBA(15, 23, 42, 0.14), s.RGBA(255, 255, 255, 0.12))),
	).Children(func() {
		ui.Image(getMobileBrandSVG()).Style(s.Width(iconSize), s.Height(iconSize))
	})
}

type mobileLogoHoldState struct {
	progress  *ui.Signal[float32]
	gen       uint64
	holding   bool
	startX    float32
	startY    float32
	startTime time.Time
	cancel    func()
	onTrigger func()
}

func (h *mobileLogoHoldState) reset() {
	h.gen++
	h.holding = false
	if h.cancel != nil {
		cancel := h.cancel
		h.cancel = nil
		cancel()
	}
	if h.progress.Peek() != 0 {
		h.progress.Set(0)
	}
}

func (h *mobileLogoHoldState) handlePointer(ctx *ui.Context, ev ui.PointerEvent) {
	switch ev.Kind {
	case ui.PointerPress:
		if ev.Button != 0 {
			return
		}
		h.reset()
		h.holding = true
		h.startX = ev.X
		h.startY = ev.Y
		h.startTime = ctx.Now()
		g := h.gen
		h.cancel = ctx.After(mobileDebugLogoSilent, func() {
			h.tick(ctx, g)
		})
	case ui.PointerMove:
		if !h.holding {
			return
		}
		if math.Hypot(float64(ev.X-h.startX), float64(ev.Y-h.startY)) > mobileDebugLogoSlop {
			h.reset()
		}
	case ui.PointerRelease, ui.PointerCancel:
		h.reset()
	}
}

func (h *mobileLogoHoldState) tick(ctx *ui.Context, g uint64) {
	if !h.holding || h.gen != g {
		return
	}
	h.cancel = nil
	elapsed := ctx.Now().Sub(h.startTime)
	if elapsed >= mobileDebugLogoDuration {
		trigger := h.onTrigger
		h.reset()
		if trigger != nil {
			trigger()
		}
		return
	}
	if elapsed >= mobileDebugLogoSilent {
		raw := float32(elapsed-mobileDebugLogoSilent) / float32(mobileDebugLogoDuration-mobileDebugLogoSilent)
		if raw < 0.01 {
			raw = 0.01
		}
		if raw > 1 {
			raw = 1
		}
		h.progress.Set(raw)
	}
	next := min(mobileDebugLogoTick, mobileDebugLogoDuration-elapsed)
	h.cancel = ctx.After(next, func() {
		h.tick(ctx, g)
	})
}

func drawMobileProgressRing(p *ui.Painter, r ui.Rect, progress float32, color s.Color) {
	if progress <= 0 || r.W <= 0 || r.H <= 0 {
		return
	}
	if progress > 1 {
		progress = 1
	}
	cx := r.X + r.W/2
	cy := r.Y + r.H/2
	radius := min(r.W, r.H)/2 - mobileDebugRingStrokeW/2
	if radius <= 1 {
		return
	}
	const segments = 64
	var path ui.Path
	for i := 0; i <= segments; i++ {
		angle := -math.Pi/2 + (2*math.Pi*float64(i))/segments
		x := cx + radius*float32(math.Cos(angle))
		y := cy + radius*float32(math.Sin(angle))
		if i == 0 {
			path.MoveTo(x, y)
		} else {
			path.LineTo(x, y)
		}
	}
	path.Close().Cap(ui.RoundCap).Trim(0, progress)
	p.StrokePath(&path, mobileDebugRingStrokeW, color)
}

func (remote *app) settingsBrandHeader(th remoteTheme, lang domain.Language) {
	ctx := ui.Current()
	hold := &mobileLogoHoldState{
		progress: ui.NewSignal(float32(0)),
		onTrigger: func() {
			remote.toggleDebugMode(lang)
		},
	}
	ui.OnCleanup(hold.reset)
	ui.Row().Style(
		s.Width(s.Fill), s.Padding(2, 4), s.Gap(10), s.Align(s.Center),
		s.NoShrink(true),
	).Children(func() {
		ui.Box().
			Label("Mypeless Logo").
			OnPointer(func(ev ui.PointerEvent) {
				hold.handlePointer(ctx, ev)
			}).
			Style(
				s.Width(48),
				s.Height(48),
				s.Align(s.Center),
				s.Justify(s.Center),
				s.NoShrink(true),
			).
			Draw(func(p *ui.Painter, r ui.Rect) {
				prog := hold.progress.Get()
				if prog <= 0 {
					return
				}
				ringColor := s.RGBA(15, 23, 42, 0.34)
				if ctx.Theme().Dark {
					ringColor = s.RGBA(248, 250, 252, 0.42)
				}
				drawMobileProgressRing(p, r, prog, ringColor)
			}).
			Children(func() {
				mobileBrandBadge(40, 26, 11)
			})
		ui.Column().Style(s.Grow(1), s.Basis(0), s.MinWidth(0), s.Gap(1)).Children(func() {
			ui.Text("Mypeless").Style(s.FontSize(16), s.FontWeight(s.Bold), s.TextColor(th.Text), s.MaxLines(1))
			ui.Text("Mobile v"+currentMobileVersion()).Style(s.FontSize(12), s.TextColor(th.TextMuted), s.MaxLines(1))
		})
	})
}

func (remote *app) versionTapFooter(th remoteTheme, lang domain.Language) {
	versionLabel := "Mypeless Mobile v" + currentMobileVersion()
	ui.Column().Style(s.Width(s.Fill), s.Padding(8, 0, 4, 0), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Children(func() {
		ui.Box().Role(ui.RoleButton).Label(versionLabel).OnClick(func() {
			remote.handleVersionTap(lang)
		}).Style(s.Padding(2, 8), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
			ui.Text(versionLabel).Style(s.FontSize(12), s.TextColor(th.TextMuted), s.TextAlign(s.Center))
		})
	})
}

func (remote *app) preferences() {
	context := ui.Current()
	th := remotePalette(context.Theme().Dark)
	lang := mobileLocale(context)
	remote.settingsBrandHeader(th, lang)
	remote.themePicker()
	if !remote.connected {
		remote.imeSettings()
		remote.androidUpdateSettings()
		remote.debugDiagnosticsSettingsCard(th, lang)
		remote.versionTapFooter(th, lang)
		return
	}
	ui.Row().Style(
		s.Width(s.Fill), s.Padding(10, 14), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8),
		s.Background(th.Surface), s.BorderWidth(1), s.BorderColor(th.BorderSubtle),
		s.Radius(radiusCard), s.NoShrink(true),
	).Children(func() {
		ui.Column().Style(s.Grow(1), s.Basis(0), s.MinWidth(0), s.Gap(2)).Children(func() {
			hostTitle := strings.TrimSpace(remote.info.HostName)
			if hostTitle == "" {
				hostTitle = "已连接电脑"
			}
			ui.Text(hostTitle).Style(s.FontSize(17), s.FontWeight(s.Bold), s.TextColor(th.Text), s.MaxLines(1), s.Ellipsis("…"))
			metaParts := []string{}
			if ip := strings.TrimSpace(remote.info.ConnectedIP); ip != "" {
				metaParts = append(metaParts, ip)
			}
			ver := "v" + currentMobileVersion()
			if remote.info.AppVersion != "" {
				ver += " / " + remote.info.AppVersion
			}
			metaParts = append(metaParts, ver)
			ui.Text(strings.Join(metaParts, " · ")).Style(s.FontSize(12), s.TextColor(th.TextMuted), s.MaxLines(1), s.Ellipsis("…"))
		})
		button("断开连接", func() {
			remote.userDisconnected = true
			remote.disconnect()
		}).Style(
			s.Height(34), s.Basis(82), s.Grow(0), s.NoShrink(true),
			s.Radius(radiusControl), s.FontSize(13),
			s.Background(th.DangerSoft), s.BorderColor(th.Danger.Alpha(0.28)), s.TextColor(th.DangerText),
		)
	})

	toggleBtn := func(label string, setting *bool) {
		state := "关"
		if *setting {
			state = "开"
		}
		btn := button(label+" · "+state, func() { *setting = !*setting; remote.savePreferences() }).Style(
			s.Height(35), s.FontSize(13), s.Radius(radiusControl), s.NoShrink(true),
			s.Background(cardControlBg(th)), s.BorderColor(th.BorderSubtle), s.TextColor(th.Text),
		)
		if *setting {
			btn.Style(s.Background(th.AccentSoft), s.BorderColor(th.Accent.Alpha(0.32)), s.TextColor(th.AccentText))
		}
	}

	ui.Column().Style(
		s.Width(s.Fill), s.Padding(11, 14), s.Gap(7),
		s.Background(th.Surface), s.BorderWidth(1), s.BorderColor(th.BorderSubtle),
		s.Radius(radiusCard), s.NoShrink(true),
	).Children(func() {
		if remote.handset != nil {
			h := remote.handset
			row(func() {
				btn := button(h.buttonLabel(), h.toggle).Style(
					s.Height(35), s.FontSize(13), s.Radius(radiusControl), s.NoShrink(true),
					s.Background(cardControlBg(th)), s.BorderColor(th.BorderSubtle), s.TextColor(th.Text),
				)
				if h.HandsetModeEnabled {
					_, state := h.topStatus()
					if state == "live" || state == "ready" {
						btn.Style(s.Background(th.SuccessSoft), s.BorderColor(th.LiveLocked.Alpha(0.35)), s.TextColor(th.SuccessText))
					} else {
						btn.Style(s.Background(th.AccentSoft), s.BorderColor(th.Accent.Alpha(0.32)), s.TextColor(th.AccentText))
					}
				}
			})
		}
		row(func() {
			toggleBtn("后台保持连接", &remote.prefs.KeepAlive)
			toggleBtn("通过通话保持连接", &remote.prefs.CallKitKeepAlive)
		})
		row(func() {
			toggleBtn("贴耳息屏收音", &remote.prefs.ProximityAudio)
			toggleBtn("屏幕常亮", &remote.prefs.KeepScreenOn)
		})
		vpadLang := mobileLocale(context)
		row(func() {
			toggleBtn("触控板边缘方向键", &remote.prefs.EdgeArrowsEnabled)
			toggleBtn(i18n.T(vpadLang, "mobile.vtrackpad.toggle"), &remote.prefs.FullscreenVirtualTrackpad)
		})
		ui.Text("边缘方向键：静置轻点四边发方向键；"+i18n.T(vpadLang, "mobile.vtrackpad.hint")).Style(s.FontSize(11.5), s.TextColor(th.TextMuted), s.LineHeight(1.35))
		row(func() {
			toggleBtn("默认使用系统键盘", &remote.prefs.PreferSystemKeyboard)
		})
		ui.Text("关闭时优先弹出内置拼音键盘（可随时在键盘栏一键切到系统键盘）。").Style(s.FontSize(11.5), s.TextColor(th.TextMuted), s.LineHeight(1.35))
		row(func() {
			toggleBtn("自然滚动", &remote.prefs.NaturalScroll)
			toggleBtn("触感反馈", &remote.prefs.HapticsEnabled)
		})
		row(func() {
			toggleBtn("30 秒无操作自动黑屏", &remote.prefs.OLEDAutoBlackout)
			button("省电黑屏", remote.black).Style(
				s.Height(35), s.Basis(88), s.Grow(0), s.NoShrink(true),
				s.FontSize(13), s.Radius(radiusControl),
				s.Background(cardControlBg(th)), s.BorderColor(th.BorderSubtle), s.TextColor(th.Text),
			)
		})
		row(func() {
			button("跨端剪贴板同步 · "+clipboardSyncModeLabel(remote.clip.mode), func() {
				remote.toggleClipboardSheet()
			}).Style(
				s.Height(35), s.FontSize(13), s.Radius(radiusControl), s.NoShrink(true),
				s.Background(cardControlBg(th)), s.BorderColor(th.BorderSubtle), s.TextColor(th.Text),
			)
		})
	})

	if remote.micModeSupported {
		ui.Row().Style(
			s.Width(s.Fill), s.Padding(10, 12), s.Gap(8),
			s.Background(th.Surface), s.BorderWidth(1), s.BorderColor(th.BorderSubtle),
			s.Radius(radiusCard), s.Align(s.Center), s.NoShrink(true),
		).Children(func() {
			profileText := "开放远场"
			if remote.audioProfile == "earpiece" {
				profileText = "贴耳近场"
			}
			ui.Column().Style(s.Grow(1), s.Basis(0), s.MinWidth(0), s.Gap(2)).Children(func() {
				ui.Text("苹果麦克风收音模式 · "+micModeDisplayLabel(remote.micModePreferred)).Style(s.FontSize(13.5), s.FontWeight(s.Semibold), s.TextColor(th.Text), s.MaxLines(1), s.Ellipsis("…"))
				ui.Text(profileText+" · 标准 / 语音突显 / 宽谱").Style(s.FontSize(11.5), s.TextColor(th.TextMuted), s.MaxLines(1), s.Ellipsis("…"))
			})
			button("调整苹果收音模式", remote.showSystemMicModes).Style(
				s.Height(34), s.Basis(110), s.Grow(0), s.NoShrink(true), s.Padding(0, 6),
				s.Radius(radiusControl), s.FontSize(12),
				s.Background(cardControlBg(th)), s.BorderColor(th.BorderSubtle), s.TextColor(th.Text),
			)
		})
	}

	remote.imeSettings()
	ui.Column().Style(
		s.Width(s.Fill), s.Padding(11, 14), s.Gap(7),
		s.Background(th.Surface), s.BorderWidth(1), s.BorderColor(th.BorderSubtle),
		s.Radius(radiusCard), s.NoShrink(true),
	).Children(func() {
		lang := mobileLocale(ui.Current())
		ui.Text(i18n.T(lang, "desktop.settings.section")).Style(s.FontSize(15), s.FontWeight(s.Bold), s.TextColor(th.Text))
		preset := remote.screenQualityPreset()
		qualityTitle := i18n.T(lang, "screen.quality") + " · " + remote.screenQualityLabel(lang)
		row(func() {
			qBtn := button(qualityTitle, remote.cycleScreenQuality).Label(i18n.T(lang, "screen.quality")).Style(
				s.Height(35), s.FontSize(13), s.Radius(radiusControl), s.NoShrink(true),
				s.Background(cardControlBg(th)), s.BorderColor(th.BorderSubtle), s.TextColor(th.Text),
			)
			if preset == screenQualityHD || preset == screenQualityUltra {
				qBtn.Style(s.Background(th.AccentSoft), s.BorderColor(th.Accent.Alpha(0.32)), s.TextColor(th.AccentText))
			}
			mirrorStateKey := "screen.toggle.off"
			if remote.prefs.FullscreenMirrorHand {
				mirrorStateKey = "screen.toggle.on"
			}
			mirrorTitle := i18n.T(lang, "screen.mirrorHand") + " · " + i18n.T(lang, mirrorStateKey)
			mBtn := button(mirrorTitle, func() {
				remote.prefs.FullscreenMirrorHand = !remote.prefs.FullscreenMirrorHand
				remote.savePreferences()
			}).Style(
				s.Height(35), s.FontSize(13), s.Radius(radiusControl), s.NoShrink(true),
				s.Background(cardControlBg(th)), s.BorderColor(th.BorderSubtle), s.TextColor(th.Text),
			)
			if remote.prefs.FullscreenMirrorHand {
				mBtn.Style(s.Background(th.AccentSoft), s.BorderColor(th.Accent.Alpha(0.32)), s.TextColor(th.AccentText))
			}
		})
		ui.Text(i18n.T(lang, "screen.mirrorHand.hint")).Style(s.FontSize(11.5), s.TextColor(th.TextMuted), s.LineHeight(1.35))
	})
	remote.debugDiagnosticsSettingsCard(th, lang)
	ui.Text("贴耳自动息屏并切近场收音，拿开自动亮屏并恢复开放拾音。").Style(s.FontSize(12), s.TextColor(th.TextMuted), s.LineHeight(1.4))

	if len(remote.control.Devices) > 0 {
		settingsCard(th, func() {
			ui.Text("在线设备").Style(s.FontSize(15), s.FontWeight(s.Bold), s.TextColor(th.Text))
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
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8), s.NoShrink(true)).Children(func() {
					ui.Box().Style(s.Width(7), s.Height(7), s.Radius(4), s.Background(th.Success), s.NoShrink(true))
					ui.Text(label).Style(s.FontSize(13.5), s.TextColor(th.Text), s.MaxLines(1), s.Ellipsis("…"))
				})
			}
		})
	}
	remote.androidUpdateSettings()
	remote.versionTapFooter(th, lang)
}

func (remote *app) black() {
	remote.hostMenuOpen = false
	remote.closeScreen()
	remote.dismissKeyboard()
	remote.releaseModifiers()
	now := time.Now()
	if remote.now != nil {
		now = remote.now()
	}
	remote.pad.release(now, true)
	remote.blackout = true
	remote.refresh()
}

func (remote *app) autoBlackout() {
	context := ui.Current()
	remote.lastActivity = context.Now()
	var cancel func()
	var check func()
	check = func() {
		now := context.Now()
		if remote.keyboardActive() {
			remote.lastActivity = now
			cancel = context.After(30*time.Second, check)
			return
		}
		wait := 30*time.Second - now.Sub(remote.lastActivity)
		if wait <= 0 && !remote.desktop.open && !remote.pad.down && remote.stopTransfer == nil {
			remote.black()
			return
		}
		cancel = context.After(max(time.Second, wait), check)
	}
	check()
	ui.OnCleanup(func() {
		if cancel != nil {
			cancel()
		}
	})
}

func (remote *app) statusPosition(top float32) s.Attr {
	return s.Dynamic(func() s.Attr {
		if remote.keyboardOpen.Get() {
			return s.Of(s.Position(s.Absolute), s.Top(top), s.Left(12), s.Right(12), s.ZIndex(2), s.MaxLines(1))
		}
		return s.Of()
	})
}

func (remote *app) standbyMicHintText(lang domain.Language) string {
	if remote == nil || !remote.isStandbyOff() {
		return ""
	}
	return i18n.T(lang, "mobile.standby.micOff")
}

func (remote *app) sessionAlerts() {
	context := ui.Current()
	blocked := func() string { remote.revision.Get(); return remote.micBlockedText() }
	ui.Show(func() bool {
		return remote.window != nil && blocked() != "" && (!remote.keyboardOpen.Get() || (!remote.muted && remote.micReason == "denied"))
	}, func() {
		ui.Box().Style(s.Width(s.Fill), s.Padding(8, 12), s.Radius(radiusControl), s.Background(s.Hex("#b45309")), remote.statusPosition(52)).Children(func() {
			ui.Text(blocked).Style(s.FontSize(13), s.FontWeight(s.Semibold), s.TextColor(s.RGB(255, 255, 255)), s.TextAlign(s.Center), s.MaxLines(2))
		})
	})
	type controlView struct {
		reconnecting, control, requester, motion, standbyMicOff bool
		name                                                    string
		count, seconds, cluster                                 int
		pending                                                 *controlRequest
		lang                                                    domain.Language
	}
	watch(remote, func() controlView {
		c := remote.control
		return controlView{
			reconnecting:  remote.reconnecting,
			control:       remote.hasControl(),
			requester:     c.IsRequester,
			motion:        remote.motion.enabled,
			standbyMicOff: remote.isStandbyOff(),
			name:          c.ControllerName,
			count:         c.ConnectedCount,
			seconds:       remote.remaining(context.Now()),
			cluster:       remote.clusterRevision,
			pending:       c.PendingRequest,
			lang:          remote.resolveLocale(context),
		}
	}, func() {
		if remote.reconnecting {
			row(func() {
				button("断开连接", func() {
					remote.userDisconnected = true
					remote.disconnect()
				})
			})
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
			ui.Text(fmt.Sprintf("当前由 %s 控制（共 %d 台在线）", name, state.ConnectedCount)).Style(s.FontWeight(s.Semibold), s.TextColor(slateText), s.MaxLines(2))
			if hint := remote.standbyMicHintText(remote.resolveLocale(context)); hint != "" {
				ui.Box().Style(s.Padding(4, 10), s.Radius(999), s.Background(slateControlBg), s.AlignSelf(s.Start)).Children(func() {
					ui.Text(hint).Style(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(slateText), s.MaxLines(1))
				})
			}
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
				ui.Text(fmt.Sprintf("%s 正在请求控制，%d 秒后自动切换", request.DeviceName, seconds)).Style(s.Grow(2), s.Basis(0), s.TextColor(slateText), s.MaxLines(2))
				button("立即让出", func() { remote.pad.send(command{Type: "yield-control"}) })
			})
		}
	})
}

func (a *app) remoteStage() {
	stage := ui.Column().KeepFocus().Style(s.Width(s.Fill), s.Grow(1), s.Basis(0), s.Overflow(s.Clip), s.Dynamic(func() s.Attr {
		if a.keyboardOpen.Get() {
			return s.Gap(0)
		}
		return s.Gap(8)
	}))
	size := stage.Size()
	stage.Children(func() {
		if a.handset != nil {
			ui.Show(func() bool { return !a.keyboardOpen.Get() || size.Get().Height >= 140 }, func() { a.dynamic(a.handset.banner) })
		}
		a.captionSlot(size)
		ui.Column().KeepFocus().Style(s.Width(s.Fill), s.Grow(1), s.Basis(0)).Children(func() {
			a.trackpad()
			a.trackpadModifierCapsule()
			a.voiceGuideOverlay()
		})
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
				ctx := ui.Current()
				stageSizeMemo := ui.NewMemoFunc(func() ui.Size {
					var sz ui.Size
					if stage != nil {
						sz = stage.Get()
					}
					if sz.Width <= 0 || sz.Height <= 0 {
						ws := ctx.Size().Get()
						if sz.Width <= 0 {
							sz.Width = ws.Width
						}
						if sz.Height <= 0 {
							sz.Height = ws.Height
						}
					}
					return sz
				}, func(a, b ui.Size) bool { return a == b })

				cardMaxW := ui.NewMemoFunc(func() float32 {
					return captionCardMaxWidth(stageSizeMemo.Get().Width)
				}, func(a, b float32) bool { return a == b })

				compactMaxLines := ui.NewMemoFunc(func() int {
					sz := stageSizeMemo.Get()
					return captionOverlayMaxLines(isCaptionTabletViewport(sz.Width, sz.Height), sz.Height)
				}, func(a, b int) bool { return a == b })

				compactCols := ui.NewMemoFunc(func() int {
					// Subtract horizontal card padding (14*2).
					return captionColsForWidth(cardMaxW.Get() - 28)
				}, func(a, b int) bool { return a == b })

				compactLines := ui.NewMemoFunc(func() []string {
					remote.captionTick.Get()
					lines := remote.captionAnim.baseLinesForCols(compactCols.Get())
					maxL := compactMaxLines.Get()
					if len(lines) > maxL {
						lines = lines[len(lines)-maxL:]
					}
					if len(lines) == 0 {
						lines = []string{remote.captionAnim.badgeLabel()}
					}
					return lines
				}, slices.Equal[[]string])

				showOverlayTel := func() bool {
					remote.captionTick.Get()
					return remote.captionTelemetryEnabled() && remote.captionAnim.telemetry != nil && !remote.captionAnim.telemetry.IsEmpty()
				}

				overlayWrap := ui.Box().PassThrough(true).Style(s.Dynamic(func() s.Attr {
					if stage == nil {
						return s.Of(s.Position(s.Absolute), s.Top(10), s.Left(12), s.Right(12), s.Align(s.Center))
					}
					if remote.desktop.open {
						return s.Of(s.Position(s.Absolute), s.Bottom(8), s.Left(12), s.Right(12), s.Align(s.Center))
					}
					if stage.Get().Height < 150 {
						return s.Of(s.Position(s.Absolute), s.Top(0), s.Left(0), s.Right(0), s.ZIndex(1), s.Align(s.Center))
					}
					return s.Of(s.Width(s.Fill), s.Align(s.Center), s.NoShrink(true))
				}))

				overlayWrap.Children(func() {
					ui.Column().PassThrough(true).Label("悬浮字幕卡片").Style(
						s.Padding(8, 14),
						s.Radius(14),
						s.Gap(4),
						s.Background(s.Hex("#081020").Alpha(.78)),
						s.BorderWidth(1),
						s.BorderColor(s.RGBA(255, 255, 255, 0.12)),
						s.Dynamic(func() s.Attr {
							return s.Of(s.MaxWidth(cardMaxW.Get()), s.Width(cardMaxW.Get()))
						}),
					).Children(func() {
						// Compact top row: status badge + clickable micro-metrics + optional skip button.
						ui.Row().PassThrough(true).Style(
							s.Width(s.Fill), s.Height(18), s.Gap(8), s.Align(s.Center), s.Justify(s.SpaceBetween), s.NoShrink(true),
						).Children(func() {
							ui.Row().PassThrough(true).Style(s.Gap(5), s.Align(s.Center), s.NoShrink(true)).Children(func() {
								ui.Box().PassThrough(true).Style(s.Width(6), s.Height(6), s.Radius(3), s.NoShrink(true), s.Dynamic(func() s.Attr {
									remote.captionTick.Get()
									col := s.Hex("#60A5FA")
									switch remote.captionAnim.phase {
									case "listening", "injecting", "success":
										col = s.Hex("#4ADE80")
									case "polishing":
										col = s.Hex("#FBBF24")
									case "error":
										col = s.Hex("#F87171")
									case "cancelled":
										col = s.RGBA(255, 255, 255, 0.45)
									}
									return s.Background(col)
								}))
								ui.Text(func() string {
									remote.captionTick.Get()
									return remote.captionAnim.badgeLabel()
								}).PassThrough(true).Style(s.FontSize(10.5), s.FontWeight(s.Semibold), s.TextColor(s.RGBA(255, 255, 255, 0.85)), s.MaxLines(1), s.NoWrap(true))
								remote.preparedChunksDots(true, 18)
							})

							ui.Row().PassThrough(true).Style(s.Gap(6), s.Align(s.Center), s.Shrink(1)).Children(func() {
								ui.Show(showOverlayTel, func() {
									ui.ButtonBase().Label("字幕性能指标").OnClick(func() {
										remote.captionTelemetryExpanded = !remote.captionTelemetryExpanded
										remote.bumpCaption()
									}).Style(
										s.Height(18), s.Padding(0, 2), s.Align(s.Center), s.Shrink(1),
									).Children(func() {
										ui.Text(func() string {
											remote.captionTick.Get()
											return formatMobileTelemetryCompact(remote.captionAnim.phase, remote.captionAnim.telemetry)
										}).Style(
											s.FontSize(10.5),
											s.FontFeatures("tnum"),
											s.SingleLine(true),
											s.MaxLines(1),
											s.Ellipsis("…"),
											s.Dynamic(func() s.Attr {
												remote.captionTick.Get()
												segs := formatMobileTelemetrySegments(remote.captionAnim.phase, remote.captionAnim.telemetry)
												for _, seg := range segs {
													if seg.warn {
														return s.TextColor(s.RGBA(251, 191, 36, 0.82))
													}
												}
												return s.TextColor(s.RGBA(255, 255, 255, 0.56))
											}),
										)
									})
								})
								ui.Show(func() bool {
									remote.captionTick.Get()
									return remote.captionAnim.canSkipPolish && remote.captionAnim.phase == "polishing"
								}, func() {
									ui.ButtonBase().Label("跳过润色").OnClick(func() {
										remote.pad.send(command{Type: "dictation", Action: "skip-polish"})
										remote.pad.haptic.Success()
									}).Style(
										s.Height(18), s.Padding(0, 7), s.Radius(9),
										s.Background(s.RGBA(255, 255, 255, 0.18)),
										s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
									).Children(func() {
										ui.Text("跳过").Style(s.FontSize(10.5), s.FontWeight(s.Semibold), s.TextColor(s.Hex("#ffffff")), s.MaxLines(1))
									})
								})
							})
						})

						// Subtitle body keeps PassThrough(true) so remote desktop touches never stall.
						ui.Text(func() string {
							return strings.Join(compactLines.Get(), "\n")
						}).PassThrough(true).KeepFocus().Style(
							s.FontSize(15),
							s.LineHeight(1.35),
							s.TextColor(s.Hex("#ffffff")),
							s.TextAlign(s.Center),
							s.Dynamic(func() s.Attr {
								return s.MaxLines(compactMaxLines.Get())
							}),
						)

						// Expanded diagnostics line when the user taps the micro-metrics strip.
						ui.Show(func() bool {
							return showOverlayTel() && remote.captionTelemetryExpanded
						}, func() {
							ui.Text(func() string {
								remote.captionTick.Get()
								return formatMobileTelemetryDetail(remote.captionAnim.telemetry)
							}).PassThrough(true).Style(
								s.FontSize(10),
								s.FontFeatures("tnum"),
								s.TextColor(s.RGBA(255, 255, 255, 0.56)),
								s.TextAlign(s.Center),
								s.SingleLine(true),
								s.MaxLines(1),
								s.Ellipsis("…"),
							)
						})
					})
				})
			} else {
				remote.captionBar(stage)
			}
		})
	})
}

func (remote *app) captionBar(stage ui.Reader[ui.Size]) {
	ctx := ui.Current()
	isTabletMemo := ui.NewMemoFunc(func() bool {
		ws := ctx.Size().Get()
		return isCaptionTabletViewport(ws.Width, ws.Height)
	}, func(a, b bool) bool { return a == b })

	colsMemo := ui.NewMemoFunc(func() int {
		var w float32
		if stage != nil {
			w = stage.Get().Width
		}
		if w <= 0 {
			w = ctx.Size().Get().Width - 24
		}
		// Subtract captionBar horizontal padding (12*2) + border (1*2).
		return captionColsForWidth(w - 26)
	}, func(a, b int) bool { return a == b })

	linesMemo := ui.NewMemoFunc(func() []string {
		remote.captionTick.Get()
		return remote.captionAnim.baseLinesForCols(colsMemo.Get())
	}, slices.Equal[[]string])

	lineIndices := ui.NewMemoFunc(func() []int {
		n := len(linesMemo.Get())
		out := make([]int, n)
		for i := range n {
			out[i] = i
		}
		return out
	}, slices.Equal[[]int])

	visibleLinesMemo := ui.NewMemoFunc(func() int {
		remote.captionTick.Get()
		vis, _ := captionLineBudget(isTabletMemo.Get(), remote.captionExpanded, len(linesMemo.Get()))
		return vis
	}, func(a, b int) bool { return a == b })

	viewportHeightMemo := ui.NewMemoFunc(func() float32 {
		lh := captionLineHeightFor(isTabletMemo.Get())
		vis := visibleLinesMemo.Get()
		return float32(vis)*lh + float32(max(0, vis-1))*captionLineGap
	}, func(a, b float32) bool { return a == b })

	scrollY := ui.AnimateTo(func() float32 {
		remote.captionTick.Get()
		if remote.captionExpanded {
			return 0
		}
		n := len(linesMemo.Get())
		vis := visibleLinesMemo.Get()
		if n <= vis {
			return 0
		}
		return float32(n-vis) * (captionLineHeightFor(isTabletMemo.Get()) + captionLineGap)
	}, ui.Smooth)

	ui.Column().Label("实时字幕栏").Style(s.Width(s.Fill), s.Padding(10, 12), s.Background(slateControlBg), s.BorderWidth(1), s.BorderColor(slateBorderSubtle), s.Radius(radiusSubrow), s.Gap(6), s.NoShrink(true)).Children(func() {

		cap := &remote.captionAnim
		badgeBg := s.Dynamic(func() s.Attr {
			remote.captionTick.Get()
			th := remotePalette(ctx.Theme().Dark)
			badgeBg := th.Accent
			switch cap.phase {
			case "listening", "injecting", "success":
				badgeBg = th.LiveHold
			case "polishing":
				badgeBg = th.SkipBg
			case "error":
				badgeBg = th.Danger
			case "cancelled":
				badgeBg = th.TextMuted
			}
			return s.Background(badgeBg)
		})
		ui.Row().Style(s.Width(s.Fill), s.Height(28), s.Gap(6), s.Align(s.Center), s.NoShrink(true)).Children(func() {
			ui.Box().Style(s.Height(26), s.Padding(0, 9), badgeBg, s.Radius(9), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Children(func() {
				ui.Text(func() string { remote.captionTick.Get(); return cap.badgeLabel() }).Style(s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(s.RGB(255, 255, 255)), s.TextAlign(s.Center), s.LineHeight(1.15), s.MaxLines(1))
			})
			remote.preparedChunksDots(false, 20)
			ui.Text(func() string { remote.captionTick.Get(); return cap.modelLabel() }).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted), s.Grow(1), s.SingleLine(true), s.MaxLines(1), s.Ellipsis("…"))
			ui.Show(func() bool {
				remote.captionTick.Get()
				n := len(linesMemo.Get())
				_, maxCollapsed := 0, 5
				if isTabletMemo.Get() {
					maxCollapsed = 6
				}
				return remote.captionExpanded || n > maxCollapsed
			}, func() {
				ui.ButtonBase().Label(func() string {
					remote.captionTick.Get()
					if remote.captionExpanded {
						return "收起字幕"
					}
					return "展开字幕"
				}).OnClick(func() {
					remote.captionExpanded = !remote.captionExpanded
					remote.bumpCaption()
				}).Style(
					s.Height(24), s.Padding(0, 8), s.Radius(8),
					s.Background(s.Palette.TextMuted.Alpha(0.12)),
					s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
				).Children(func() {
					ui.Text(func() string {
						remote.captionTick.Get()
						if remote.captionExpanded {
							return "收起"
						}
						return "展开"
					}).Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted), s.MaxLines(1))
				})
			})
			ui.Show(func() bool { remote.captionTick.Get(); return cap.canSkipPolish && cap.phase == "polishing" }, func() {
				button("跳过润色", func() {
					remote.pad.send(command{Type: "dictation", Action: "skip-polish"})
					remote.pad.haptic.Success()
				}).Style(s.Height(28), s.Basis(76), s.Grow(0), s.Radius(10), s.FontSize(12))
			})
		})

		renderLines := func() {
			ui.For(lineIndices, func(idx int) int { return idx }, func(idx int) {
				ui.Row().Style(
					s.Width(s.Fill),
					s.Align(s.Center),
					s.NoShrink(true),
					s.Dynamic(func() s.Attr {
						return s.Height(captionLineHeightFor(isTabletMemo.Get()))
					}),
				).Children(func() {
					ui.Text(func() string {
						lines := linesMemo.Get()
						if idx < len(lines) {
							return lines[idx]
						}
						return ""
					}).Style(
						s.LineHeight(1.38),
						s.SingleLine(true),
						s.MaxLines(1),
						s.Ellipsis("…"),
						s.Shrink(1),
						s.Dynamic(func() s.Attr {
							lines := linesMemo.Get()
							vis := visibleLinesMemo.Get()
							col := s.Palette.Text
							if len(lines) > vis && idx <= len(lines)-vis {
								col = s.Palette.TextMuted
							}
							return s.Of(s.FontSize(captionFontSizeFor(isTabletMemo.Get())), s.TextColor(col))
						}),
					)
					ui.Box().Style(
						s.Width(2.5),
						s.Height(15),
						s.Margin(0, 0, 0, 4),
						s.Radius(1.25),
						s.NoShrink(true),
						s.Dynamic(func() s.Attr {
							remote.captionTick.Get()
							lines := linesMemo.Get()
							if idx == len(lines)-1 && remote.captionAnim.isCursorVisible() {
								return s.Of(s.Background(s.Palette.Accent), s.Opacity(1))
							}
							return s.Of(s.Background(s.Palette.Accent), s.Opacity(0))
						}),
					)
				})
			})
		}

		// Adaptive subtitle viewport:
		//   Phone portrait: 3..5 lines (expandable to 8 lines scrollable)
		//   iPad:           4..6 lines (expandable to 10 lines scrollable)
		ui.DynamicOn(func() bool {
			remote.captionTick.Get()
			return remote.captionExpanded
		}, func(expanded bool) {
			if expanded {
				ui.ScrollView().Label("实时字幕区域").Style(
					s.Width(s.Fill),
					s.Align(s.Stretch),
					s.NoShrink(true),
					s.Dynamic(func() s.Attr {
						return s.Height(viewportHeightMemo.Get())
					}),
				).Children(func() {
					ui.Column().Style(s.Width(s.Fill), s.Align(s.Stretch), s.Gap(captionLineGap)).Children(renderLines)
				})
				return
			}
			ui.Box().Label("实时字幕区域").Style(
				s.Width(s.Fill),
				s.Overflow(s.Clip),
				s.Align(s.Stretch),
				s.NoShrink(true),
				s.Dynamic(func() s.Attr {
					return s.Height(viewportHeightMemo.Get())
				}),
			).Children(func() {
				ui.Column().Style(
					s.Width(s.Fill),
					s.Align(s.Stretch),
					s.Gap(captionLineGap),
					s.Dynamic(func() s.Attr {
						return s.Translate(0, -scrollY.Get())
					}),
				).Children(renderLines)
			})
		})
	})
}

var (
	colorPreparedDot      = s.LightDark(s.Hex("#0D9488"), s.Hex("#2DD4BF"))
	colorPreparedDotGlow  = s.LightDark(s.Hex("#14B8A6"), s.Hex("#5EEAD4"))
	colorPreparedOverflow = s.LightDark(s.Hex("#0F766E"), s.Hex("#5EEAD4"))
)

func (remote *app) preparedChunksDots(darkSurface bool, rowH float32) {
	ctx := ui.Current()
	cap := &remote.captionAnim
	ui.Show(func() bool {
		remote.captionTick.Get()
		return cap.showPreparedDots()
	}, func() {
		el := ui.Box().
			Label(func() string {
				remote.captionTick.Get()
				return cap.preparedDotsLabel(remote.resolveLocale(ctx))
			}).
			Style(
				s.Height(rowH),
				s.NoShrink(true),
				s.Dynamic(func() s.Attr {
					remote.captionTick.Get()
					return s.Width(preparedDotsWidth(cap.preparedChunks))
				}),
			)
		if darkSurface {
			el.PassThrough(true)
		}
		el.Draw(func(p *ui.Painter, r ui.Rect) {
			dots, overflow := preparedDotsSpec(cap.preparedChunks)
			if dots == 0 || r.W <= 0 || r.H <= 0 {
				return
			}
			now := p.Now()
			if !cap.lastStepNow.IsZero() && (now.IsZero() || cap.lastStepNow.After(now)) {
				now = cap.lastStepNow
			}
			t, pulsing := cap.preparedPulseProgress(now)
			if p.ReduceMotion() {
				pulsing = false
			}
			dotCol := p.Theme().Resolve(colorPreparedDot)
			glowCol := p.Theme().Resolve(colorPreparedDotGlow)
			ovCol := p.Theme().Resolve(colorPreparedOverflow)
			if darkSurface {
				dotCol = s.Hex("#2DD4BF")
				glowCol = s.Hex("#5EEAD4")
				ovCol = s.Hex("#5EEAD4")
			}

			cy := r.Y + r.H/2
			dotDiam := float32(4.6)
			dotGap := float32(5.0)
			startX := r.X + 4

			if pulsing && t < 0.58 {
				sweepT := t / 0.58
				bandW := float32(16)
				cx := r.X + (r.W+bandW)*sweepT - bandW/2
				env := float32(math.Sin(float64(sweepT) * math.Pi))
				p.Clip(r, 6, func() {
					p.FillGradient(
						ui.Rect{X: cx - bandW/2, Y: cy - 5, W: bandW, H: 10},
						ui.LinearGradient{
							Angle: 90,
							Stops: []ui.GradientStop{
								{Color: s.Transparent, At: 0},
								{Color: glowCol.Alpha(0.16 * env), At: 0.5},
								{Color: s.Transparent, At: 1},
							},
							Oklab: true,
						},
						5,
					)
				})
			}

			for i := range dots {
				cx := startX + float32(i)*(dotDiam+dotGap) + dotDiam/2
				isNewest := i == dots-1
				rad := dotDiam / 2
				alpha := float32(0.76)

				if isNewest && pulsing {
					u := 1 - t
					ease := 1 - u*u*u
					haloR := float32(2.6 + 4.2*ease)
					haloA := (1 - t) * 0.42
					p.Fill(
						ui.Rect{X: cx - haloR, Y: cy - haloR, W: haloR * 2, H: haloR * 2},
						glowCol.Alpha(haloA),
						haloR,
					)
					pop := float32(1.0 + 0.28*(1-min(t*2.0, 1)))
					rad *= pop
					alpha = 0.96
				} else if isNewest {
					alpha = 0.92
				}

				p.Fill(
					ui.Rect{X: cx - rad, Y: cy - rad, W: rad * 2, H: rad * 2},
					dotCol.Alpha(alpha),
					rad,
				)
			}

			if overflow != "" {
				tagX := startX + float32(dots)*(dotDiam+dotGap)
				spans := []ui.Span{{
					Text: overflow,
					Style: s.Of(
						s.FontSize(9.5),
						s.FontWeight(s.Semibold),
						s.FontFeatures("tnum"),
					),
				}}
				layout := ui.ShapeRichText(spans, s.Attr{}, 0)
				p.TextSpans(layout, spans, tagX, cy-layout.Height/2, ovCol.Alpha(0.88))
			}
		})
		ui.Watch(remote.captionTick.Get, func(_, _ int) { el.Repaint() })
	})
}

func hostDropdownTopInset(safeTop float32, keyboardOpen bool) float32 {
	contentPad := float32(10)
	if keyboardOpen {
		contentPad = 8
	}
	const topBarH float32 = 40
	const gap float32 = 6
	return max(float32(0), safeTop) + contentPad + topBarH + gap
}

func (remote *app) hostDropdown(size ui.Reader[ui.Size]) {
	ctx := ui.Current()
	safeArea := ctx.SafeArea()
	watch(remote, func() bool {
		return remote.hostMenuOpen && !remote.settings && !remote.blackout && !remote.desktop.open
	}, func() {
		if !remote.hostMenuOpen || remote.settings || remote.blackout || remote.desktop.open {
			return
		}
		enter := ui.NewAnimated(0, ui.Animation{Duration: 140 * time.Millisecond})
		enter.Set(1)
		ui.Box().KeepFocus().Style(
			s.Position(s.Absolute), s.Top(0), s.Bottom(0), s.Left(0), s.Right(0),
			s.ZIndex(40),
			s.Align(s.Start), s.Justify(s.Start),
			s.Dynamic(func() s.Attr {
				in := safeArea.Get()
				topPad := hostDropdownTopInset(in.Top, remote.keyboardOpen.Get())
				rightPad := max(float32(0), in.Right) + 12
				bottomPad := max(float32(12), in.Bottom+12)
				leftPad := max(float32(0), in.Left) + 12
				return s.Padding(topPad, rightPad, bottomPad, leftPad)
			}),
		).Children(func() {
			ui.Box().KeepFocus().Role(ui.RoleButton).Label("收起设备列表").OnClick(func() {
				remote.lastActivity = ctx.Now()
				remote.closeHostMenu()
			}).Style(
				s.Position(s.Absolute), s.Top(0), s.Bottom(0), s.Left(0), s.Right(0),
			)
			ui.Column().KeepFocus().Label("设备切换弹窗").Style(
				s.Width(s.Fill), s.MaxWidth(360),
				s.Padding(6), s.Radius(radiusSubrow), s.BorderWidth(1), s.Gap(2),
				s.Dynamic(func() s.Attr {
					th := remotePalette(ctx.Theme().Dark)
					v := enter.Get()
					in := safeArea.Get()
					topPad := hostDropdownTopInset(in.Top, remote.keyboardOpen.Get())
					bottomPad := max(float32(12), in.Bottom+12)
					maxH := float32(340)
					if availH := size.Get().Height - topPad - bottomPad; availH > 0 {
						maxH = max(120, min(maxH, availH))
					}
					return s.Of(s.Background(th.FloatingBg), s.BorderColor(th.BorderStrong), s.Shadow(th.ShadowFloat), s.MaxHeight(maxH), s.Opacity(v), s.Translate(0, -6*(1-v)))
				}),
			).Children(func() {
			ui.ScrollView().KeepFocus().Style(s.Width(s.Fill), s.Shrink(1)).Children(func() {
				ui.Column().KeepFocus().Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
					th := remotePalette(ctx.Theme().Dark)
					dividerColor := th.BorderSubtle
					activeBg := th.AccentSoft
					if len(remote.recent) == 0 && remote.connected {
						title := strings.TrimSpace(remote.info.HostName)
						if title == "" {
							title = "当前电脑"
						}
						lang := remote.resolveLocale(ctx)
						dotColor := th.LiveHold
						compat := remote.hostCompat(remote.currentRoomLink())
						ui.Row().KeepFocus().Role(ui.RoleButton).Label(title).OnClick(func() {
							remote.closeHostMenu()
						}).Style(s.Width(s.Fill), s.Height(50), s.Padding(0, 12), s.Gap(10), s.Radius(radiusControl), s.Background(activeBg), s.Align(s.Center)).Children(func() {
							ui.Box().Style(s.Width(8), s.Height(8), s.Radius(4), s.Background(dotColor), s.NoShrink(true))
							ui.Column().Style(s.Grow(1), s.Basis(0), s.Gap(1)).Children(func() {
								ui.Text(title).Style(s.FontSize(14.5), s.FontWeight(s.Semibold), s.TextColor(th.Text), s.MaxLines(1), s.Ellipsis("…"))
								statusText := "已连接"
								if remote.reconnecting {
									statusText = "重连中…"
								} else if ver := formatDisplayVersion(remote.info.AppVersion); ver != "" {
									statusText += " · " + ver
								}
								ui.Text(statusText).Style(s.FontSize(12), s.TextColor(dotColor), s.MaxLines(1))
							})
							if compat != hostCompatOK {
								hostCompatBadge(lang, compat, th)
							}
							ui.Box().Style(s.Width(16), s.Height(16), s.NoShrink(true)).Draw(func(p *ui.Painter, r ui.Rect) {
								drawIcon(p, r, "check", th.AccentText)
							})
						})
					} else {
						ui.DynamicOn(remote.routes.Get, func(int) {
							lang := remote.resolveLocale(ctx)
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
								dotColor := th.TextMuted.Alpha(.48)
								statusColor := th.TextMuted
								if route.online || (isCurrent && !remote.reconnecting) {
									dotColor = th.LiveHold
									statusColor = dotColor
								} else if !checked && remote.computeHost(link).IP != "" {
									dotColor = th.Warning
								}
								rowBg := s.Transparent
								if isCurrent {
									rowBg = activeBg
								}
								compat := remote.hostCompat(targetLink)
								ui.Row().KeepFocus().Role(ui.RoleButton).Label(title).OnClick(func() {
									remote.lastActivity = ctx.Now()
									remote.selectHostFromMenu(targetLink)
								}).Style(
									s.Width(s.Fill), s.Height(50), s.Padding(0, 12), s.Gap(10),
									s.Radius(radiusControl), s.Background(rowBg), s.Align(s.Center), s.NoShrink(true),
									s.Pressed(s.Scale(.98)),
									ui.Animate(&ui.Transition{Pose: true, Animation: ui.Animation{Duration: 90 * time.Millisecond}}),
								).Children(func() {
									ui.Box().Style(s.Width(8), s.Height(8), s.Radius(4), s.Background(dotColor), s.NoShrink(true))
									ui.Column().Style(s.Grow(1), s.Basis(0), s.Gap(1)).Children(func() {
										ui.Text(title).Style(s.FontSize(14.5), s.FontWeight(s.Semibold), s.TextColor(th.Text), s.MaxLines(1), s.Ellipsis("…"))
										ui.Text(remote.hostStatus(targetLink)).Style(s.FontSize(12), s.TextColor(statusColor), s.MaxLines(1))
									})
									if compat != hostCompatOK {
										hostCompatBadge(lang, compat, th)
									}
									if isCurrent {
										ui.Box().Style(s.Width(16), s.Height(16), s.NoShrink(true)).Draw(func(p *ui.Painter, r ui.Rect) {
											drawIcon(p, r, "check", th.AccentText)
										})
									} else if remote.isManualHost(targetLink) {
										ui.Box().Style(s.Padding(2, 6), s.Radius(radiusPill), s.Background(th.AccentSoft), s.NoShrink(true)).Children(func() {
											ui.Text(i18n.T(lang, "mobile.host.mode.manualShort")).Style(s.FontSize(10.5), s.FontWeight(s.Semibold), s.TextColor(th.AccentText), s.MaxLines(1))
										})
									}
								})
							}
						})
					}
					if len(remote.recent) > 0 {
						lang := remote.resolveLocale(ctx)
						ui.Box().Style(s.Width(s.Fill), s.Height(1), s.Margin(4, 6), s.Background(dividerColor))
						isAuto := remote.hostSelectionMode() == hostSelectModeAuto
						autoBg := s.Transparent
						if isAuto {
							autoBg = activeBg
						}
						autoLabel := i18n.T(lang, "mobile.host.mode.auto")
						autoSub := i18n.T(lang, "mobile.host.mode.autoHint")
						if !isAuto {
							autoSub = i18n.T(lang, "mobile.host.mode.manualShort") + " · " + i18n.T(lang, "mobile.host.mode.restoreAuto")
						}
						ui.Row().KeepFocus().Role(ui.RoleButton).Label(autoLabel).OnClick(func() {
							remote.lastActivity = ctx.Now()
							remote.pad.haptic.Selection()
							remote.restoreAutoHostSelection()
						}).Style(
							s.Width(s.Fill), s.Height(38), s.Padding(0, 12), s.Gap(8),
							s.Radius(radiusControl), s.Background(autoBg), s.Align(s.Center), s.NoShrink(true),
							s.Pressed(s.Scale(.98)),
							ui.Animate(&ui.Transition{Pose: true, Animation: ui.Animation{Duration: 90 * time.Millisecond}}),
						).Children(func() {
							dotCol := th.TextMuted.Alpha(.48)
							if isAuto {
								dotCol = th.Accent
							}
							ui.Box().Style(s.Width(8), s.Height(8), s.Radius(4), s.Background(dotCol), s.NoShrink(true))
							ui.Column().Style(s.Grow(1), s.Basis(0), s.Gap(1)).Children(func() {
								ui.Text(autoLabel).Style(s.FontSize(14), s.FontWeight(s.Semibold), s.TextColor(th.Text), s.MaxLines(1))
								ui.Text(autoSub).Style(s.FontSize(11.5), s.TextColor(th.TextMuted), s.MaxLines(1), s.Ellipsis("…"))
							})
							if isAuto {
								ui.Box().Style(s.Width(16), s.Height(16), s.NoShrink(true)).Draw(func(p *ui.Painter, r ui.Rect) {
									drawIcon(p, r, "check", th.AccentText)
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
									}).Style(s.Height(34), s.FontSize(13), s.Radius(radiusControl)).Disabled(!h.Online)
									if h.ID == remote.cluster.ActiveHostID {
										chip.Style(s.Background(th.AccentSoft), s.BorderColor(th.Accent.Alpha(.38)), s.TextColor(th.AccentText))
									}
								}
							})
							watch(remote, func() bool { return remote.motion.enabled }, func() {
								row(func() {
									label := "体感指向 · 关"
									if remote.motion.enabled {
										label = "体感指向 · 开"
									}
									button(label, remote.toggleMotion).Style(s.Height(34), s.FontSize(13), s.Radius(radiusControl))
									button("一键校准", func() {
										remote.motion.calibrate()
										remote.pad.haptic.Selection()
										if remote.padLoop != nil {
											remote.padLoop.Start()
										}
									}).Style(s.Height(34), s.FontSize(13), s.Radius(radiusControl)).Disabled(!remote.motion.enabled)
								})
							})
						})
					}
					ui.Box().Style(s.Width(s.Fill), s.Height(1), s.Margin(4, 6), s.Background(dividerColor))
					ui.Row().KeepFocus().Role(ui.RoleButton).Label("查找设备").OnClick(func() {
						remote.lastActivity = ctx.Now()
						remote.pad.haptic.Selection()
						remote.openLANDiscoveryFromMenu()
					}).Style(
						s.Width(s.Fill), s.Height(42), s.Padding(0, 12), s.Gap(8),
						s.Radius(radiusControl), s.Align(s.Center), s.NoShrink(true),
						s.Pressed(s.Scale(.98)),
						ui.Animate(&ui.Transition{Pose: true, Animation: ui.Animation{Duration: 90 * time.Millisecond}}),
					).Children(func() {
						ui.Box().Style(s.Width(16), s.Height(16), s.NoShrink(true)).Draw(func(p *ui.Painter, r ui.Rect) {
							drawRadarIcon(p, r, th.AccentText)
						})
						ui.Text("查找设备").Style(s.FontSize(14), s.FontWeight(s.Semibold), s.TextColor(th.Text), s.MaxLines(1))
					})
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
						s.Radius(radiusControl), s.Align(s.Center), s.NoShrink(true),
						s.Pressed(s.Scale(.98)),
						ui.Animate(&ui.Transition{Pose: true, Animation: ui.Animation{Duration: 90 * time.Millisecond}}),
					).Children(func() {
						ui.Box().Style(s.Width(16), s.Height(16), s.NoShrink(true)).Draw(func(p *ui.Painter, r ui.Rect) {
							drawIcon(p, r, "plus", th.AccentText)
						})
						ui.Text("配对新电脑").Style(s.FontSize(14), s.FontWeight(s.Semibold), s.TextColor(th.AccentText), s.MaxLines(1))
					})
				})
			})
		})
		})
	})
}

func (remote *app) attachSheetOverlay() {
	ctx := ui.Current()
	safeArea := ctx.SafeArea()
	size := ctx.Size()
	type sheetKey struct {
		open     bool
		blackout bool
		dark     bool
		lang     domain.Language
	}
	ui.DynamicOn(func() sheetKey {
		remote.revision.Get()
		open := remote.toolsSig != nil && remote.toolsSig.Get() == "传图/文件"
		return sheetKey{
			open:     open,
			blackout: remote.blackout,
			dark:     ctx.Theme().Dark,
			lang:     remote.resolveLocale(ctx),
		}
	}, func(st sheetKey) {
		if !st.open || st.blackout {
			return
		}
		t := composerStrings(ctx)
		th := remotePalette(st.dark)
		enter := ui.NewAnimated(0, ui.Animation{Duration: 150 * time.Millisecond})
		enter.Set(1)

		extraBottom := func() float32 {
			if remote.isBuiltinKeyboardActive() && remote.builtinKbdHeight != nil {
				return max(float32(0), remote.builtinKbdHeight.Get())
			}
			return 0
		}

		ui.Box().KeepFocus().Style(
			s.Position(s.Absolute), s.Top(0), s.Bottom(0), s.Left(0), s.Right(0),
			s.ZIndex(68),
			s.Background(s.Hex("#000000").Alpha(0.38)),
			s.Align(s.Center), s.Justify(s.End),
			s.Dynamic(func() s.Attr {
				top, right, bottom, left := standardBottomSheetInsets(safeArea.Get(), extraBottom())
				return s.Padding(top, right, bottom, left)
			}),
		).Children(func() {
			// Backdrop tap closes sheet without stealing keyboard focus.
			ui.Box().KeepFocus().Role(ui.RoleButton).Label("关闭传图选择").OnClick(func() {
				remote.lastActivity = ctx.Now()
				remote.setTools("")
				if remote.pad.haptic != nil {
					remote.pad.haptic.Selection()
				}
			}).Style(s.Position(s.Absolute), s.Top(0), s.Bottom(0), s.Left(0), s.Right(0))

			ui.Column().KeepFocus().Label("传图与文件面板").Style(
				s.Width(s.Fill), s.MaxWidth(420), s.Padding(14), s.Gap(10),
				s.Background(th.FloatingBg), s.BorderWidth(1), s.BorderColor(th.BorderStrong),
				s.Radius(radiusStage), s.Shadow(th.ShadowFloat),
				s.Dynamic(func() s.Attr {
					v := enter.Get()
					top, _, bottom, _ := standardBottomSheetInsets(safeArea.Get(), extraBottom())
					availH := size.Get().Height - top - bottom
					maxH := float32(320)
					if availH > 0 {
						maxH = min(maxH, max(float32(140), availH))
					}
					return s.Of(s.MaxHeight(maxH), s.Opacity(v), s.Translate(0, 12*(1-v)))
				}),
			).Children(func() {
				// Header row: title + close button.
				ui.Row().KeepFocus().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8), s.NoShrink(true)).Children(func() {
					ui.Text(t("attach")).Style(
						s.Grow(1), s.FontSize(15.5), s.FontWeight(s.Bold), s.TextColor(th.Text), s.MaxLines(1),
					)
					ui.Box().KeepFocus().Role(ui.RoleButton).Label(t("close")).OnClick(func() {
						remote.lastActivity = ctx.Now()
						remote.setTools("")
						if remote.pad.haptic != nil {
							remote.pad.haptic.Selection()
						}
					}).Style(
						s.Width(30), s.Height(30), s.Radius(radiusPill),
						s.Background(th.ControlActive), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
						s.Pressed(s.Scale(.92)),
						ui.Animate(&ui.Transition{Pose: true, Animation: ui.Animation{Duration: 90 * time.Millisecond}}),
					).Draw(func(p *ui.Painter, r ui.Rect) {
						drawIcon(p, r, "close", th.TextMuted)
					})
				})

				// Primary choice buttons: Photos & Files.
				actionRow := func(title, icon string, onClick func()) {
					ui.Row().KeepFocus().Role(ui.RoleButton).Label(title).OnClick(func() {
						remote.lastActivity = ctx.Now()
						remote.setTools("")
						onClick()
					}).Style(
						s.Width(s.Fill), s.Height(48), s.Padding(0, 12), s.Gap(10),
						s.Radius(radiusControl), s.Background(th.ControlBg),
						s.BorderWidth(1), s.BorderColor(th.BorderSubtle),
						s.Align(s.Center), s.NoShrink(true),
						s.Pressed(s.Scale(.98)),
						ui.Animate(&ui.Transition{Pose: true, Animation: ui.Animation{Duration: 90 * time.Millisecond}}),
					).Children(func() {
						ui.Box().Style(
							s.Width(32), s.Height(32), s.Radius(10),
							s.Background(th.AccentSoft), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
						).Draw(func(p *ui.Painter, r ui.Rect) {
							drawIcon(p, r, icon, th.AccentText)
						})
						ui.Text(title).Style(
							s.Grow(1), s.FontSize(15), s.FontWeight(s.Semibold), s.TextColor(th.Text), s.MaxLines(1),
						)
					})
				}

				ui.Column().KeepFocus().Style(s.Width(s.Fill), s.Gap(8), s.NoShrink(true)).Children(func() {
					actionRow(t("photos"), "photo", func() { remote.transfer(true) })
					actionRow(t("files"), "folder", func() { remote.transfer(false) })
				})
			})
		})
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

func (remote *app) trackpadModifierCapsule() {
	ctx := ui.Current()
	ui.DynamicOn(func() string {
		remote.revision.Get()
		if remote.composerModeValue() == "keyboard" || remote.reconnecting || !remote.hasControl() {
			return ""
		}
		if remote.toolsSig.Get() == "命令" {
			return ""
		}
		return remote.activeModifierGlyphs()
	}, func(glyphs string) {
		if glyphs == "" {
			return
		}
		label := glyphs + " 已按下 · 点此松开"
		ui.Box().PassThrough(true).Style(
			s.Position(s.Absolute), s.Top(10), s.Left(12), s.Right(12),
			s.Align(s.Center), s.Justify(s.Center), s.ZIndex(7),
		).Children(func() {
			ui.Row().KeepFocus().Role(ui.RoleButton).Label(label).OnClick(func() {
				remote.lastActivity = ctx.Now()
				remote.releaseModifiers()
				if remote.pad.haptic != nil {
					remote.pad.haptic.Selection()
				}
			}).Style(
				s.Height(28), s.Padding(0, 12), s.Gap(6),
				s.Radius(radiusPill), s.BorderWidth(1),
				s.Align(s.Center), s.Justify(s.Center), s.MaxWidth(s.Fill),
				s.Pressed(s.Scale(.95)),
				ui.Animate(&ui.Transition{Pose: true, Animation: ui.Animation{Duration: 90 * time.Millisecond}}),
				s.Dynamic(func() s.Attr {
					th := remotePalette(ctx.Theme().Dark)
					return s.Of(
						s.Background(th.AccentSoft),
						s.BorderColor(th.Accent.Alpha(0.45)),
						s.Shadow(th.ShadowSoft),
					)
				}),
			).Children(func() {
				ui.Box().PassThrough(true).Style(s.Width(6), s.Height(6), s.Radius(3), s.NoShrink(true), s.Dynamic(func() s.Attr {
					return s.Background(remotePalette(ctx.Theme().Dark).Accent)
				}))
				ui.Text(label).PassThrough(true).Style(
					s.FontSize(12), s.FontWeight(s.Semibold), s.MaxLines(1), s.SingleLine(true), s.Ellipsis("…"), s.Shrink(1),
					s.Dynamic(func() s.Attr {
						return s.TextColor(remotePalette(ctx.Theme().Dark).AccentText)
					}),
				)
			})
		})
	})
}

func (remote *app) volumeHUDOverlay() {
	ctx := ui.Current()
	safeArea := ctx.SafeArea()
	loop := ui.OnFrame(func(frame ui.Frame) bool {
		changed, more := remote.volumeHUD.step(frame.Now)
		if changed {
			remote.bumpVolumeHUD()
		}
		return more
	})
	remote.volumeHUDLoop = loop
	ui.OnCleanup(func() {
		if remote.volumeHUDLoop == loop {
			remote.volumeHUDLoop = nil
		}
	})
	if remote.volumeHUD.visible {
		loop.Start()
	}

	type volumeHUDKey struct {
		visible  bool
		hasLevel bool
		muted    bool
		action   string
		streak   int
		percent  int
		full     bool
		dark     bool
	}

	ui.DynamicOn(func() volumeHUDKey {
		remote.volumeHUDTick.Get()
		remote.revision.Get()
		if !remote.connected || remote.reconnecting || !remote.hasControl() || !remote.volumeHUD.visible {
			return volumeHUDKey{}
		}
		v := &remote.desktop
		full := v.open
		return volumeHUDKey{
			visible:  true,
			hasLevel: remote.volumeHUD.hasLevel,
			muted:    remote.volumeHUD.muted,
			action:   remote.volumeHUD.action,
			streak:   remote.volumeHUD.streak,
			percent:  remote.volumeHUD.percent(),
			full:     full,
			dark:     ctx.Theme().Dark,
		}
	}, func(key volumeHUDKey) {
		if !key.visible {
			return
		}
		useDark := key.dark || key.full
		th := remotePalette(useDark)
		topOffset := float32(56)
		if key.full {
			topOffset = 14
		}
		pillBg := s.Hex("#FFFFFF").Alpha(0.95)
		trackBg := s.Hex("#0F172A").Alpha(0.11)
		if useDark {
			pillBg = s.Hex("#151C28").Alpha(0.92)
			trackBg = s.Hex("#F8FAFC").Alpha(0.16)
		}
		isMuted := (key.hasLevel && key.muted) || (!key.hasLevel && key.action == "mute")
		pulseAccent := th.Accent
		if isMuted {
			pulseAccent = th.Danger
		}
		iconKind := remote.volumeHUD.iconKind()

		ui.Box().PassThrough(true).Style(
			s.Position(s.Absolute),
			s.Align(s.Center), s.Justify(s.Center), s.ZIndex(60),
			s.Dynamic(func() s.Attr {
				in := safeArea.Get()
				return s.Of(
					s.Top(max(float32(0), in.Top)+topOffset),
					s.Left(max(float32(0), in.Left)+16),
					s.Right(max(float32(0), in.Right)+16),
				)
			}),
		).Children(func() {
			ui.Row().PassThrough(true).Label("电脑音量").Style(
				s.Height(40), s.Padding(0, 14), s.Gap(10),
				s.Radius(radiusPill), s.BorderWidth(1),
				s.Align(s.Center), s.Justify(s.Center), s.MaxWidth(s.Fill),
				s.Background(pillBg), s.Shadow(th.ShadowFloat),
				s.Dynamic(func() s.Attr {
					remote.volumeHUDTick.Get()
					opacity := remote.volumeHUD.opacity
					pulse := remote.volumeHUD.pulse
					border := th.BorderStrong.MixOklab(pulseAccent.Alpha(0.62), pulse)
					return s.Of(
						s.BorderColor(border),
						s.Opacity(opacity),
						s.Scale(1+0.024*pulse),
						s.Translate(0, -4*(1-opacity)),
					)
				}),
			).Children(func() {
				iconBox := ui.Box().PassThrough(true).Style(s.Width(20), s.Height(20), s.NoShrink(true)).Draw(func(p *ui.Painter, r ui.Rect) {
					fg := th.Text.MixOklab(th.Accent, 0.25+0.55*remote.volumeHUD.pulse)
					if isMuted {
						fg = th.DangerText
					} else if !key.hasLevel {
						fg = th.AccentText
					} else if key.percent == 0 {
						fg = th.TextMuted
					}
					drawIcon(p, r, iconKind, fg)
				})
				ui.Watch(remote.volumeHUDTick.Get, func(_, _ int) { iconBox.Repaint() })

				if key.hasLevel {
					barBox := ui.Box().PassThrough(true).Label("电脑音量进度条").Style(s.Width(124), s.Height(6), s.Radius(3), s.NoShrink(true)).Draw(func(p *ui.Painter, r ui.Rect) {
						p.Fill(r, trackBg, r.H/2)
						if key.muted {
							return
						}
						frac := float32(max(0, min(1, remote.volumeHUD.level)))
						if frac <= 0 {
							return
						}
						fillW := min(r.W, max(r.H, r.W*frac))
						fillColor := th.Accent.MixOklab(th.White, 0.22*remote.volumeHUD.pulse)
						p.Fill(ui.Rect{X: r.X, Y: r.Y, W: fillW, H: r.H}, fillColor, r.H/2)
					})
					ui.Watch(remote.volumeHUDTick.Get, func(_, _ int) { barBox.Repaint() })

					textColor := th.Text
					if key.muted {
						textColor = th.DangerText
					}
					ui.Text(remote.volumeHUD.percentText()).PassThrough(true).Style(
						s.FontSize(13), s.FontWeight(s.Semibold), s.TextColor(textColor),
						s.MinWidth(34), s.TextAlign(s.End), s.MaxLines(1), s.NoShrink(true),
					)
					return
				}

				ui.Text(remote.volumeHUD.fallbackText()).PassThrough(true).Style(
					s.FontSize(13.5), s.FontWeight(s.Semibold), s.TextColor(th.Text),
					s.MaxLines(1), s.NoShrink(true),
				)
				if badge := remote.volumeHUD.streakBadge(); badge != "" {
					ui.Box().PassThrough(true).Style(
						s.Height(20), s.Padding(0, 7), s.Radius(radiusPill),
						s.Background(th.AccentSoft), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
					).Children(func() {
						ui.Text(badge).PassThrough(true).Style(
							s.FontSize(11.5), s.FontWeight(s.Bold), s.TextColor(th.AccentText), s.MaxLines(1),
						)
					})
				}
			})
		})
	})
}

func (remote *app) trackpad() {
	context := ui.Current()
	pad := &remote.pad
	pad.onMouseAction = remote.consumeOnceModifiers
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
	area := ui.Box().KeepFocus().Label("触控板").Style(
		s.Width(s.Fill), s.Grow(1), s.Basis(0),
		s.Radius(radiusStage), s.Background(slateStageBg),
		s.BorderWidth(1), s.BorderColor(slateBorderSubtle),
		s.Overflow(s.Clip),
	)
	loop := ui.OnFrame(func(frame ui.Frame) bool {
		more := pad.frame(frame.Now)
		if pad.directions {
			cooling := frame.Now.Before(pad.coolUntil) || pad.velocity.length() > 0 || pad.scrollVelocity.length() > 0 || pad.threeFingerDragging || (pad.down && (pad.moved || pad.dragging || pad.braking))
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
			if input.Kind == ui.PointerRelease || input.Kind == ui.PointerCancel {
				pad.release(now, true)
				remote.padLoop.Start()
			}
			return
		}
		pos := point{float64(input.X), float64(input.Y)}
		switch input.Kind {
		case ui.PointerPress:
			voiceGuideFor(remote).dismiss(true)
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
		if pad.size == (point{}) && rect.W > 0 && rect.H > 0 {
			pad.size = point{float64(rect.W), float64(rect.H)}
		}
		th := remotePalette(painter.Theme().Dark)
		usableW := max(float32(1), rect.W-padEdgeWidth)
		center := ui.Point{X: rect.X + usableW/2, Y: rect.Y + rect.H/2}

		ink := th.TextMuted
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
					painter.FillPath(new(ui.Path).Circle(tip.X, tip.Y, 12), th.Accent.Alpha(.22))
					painter.StrokePath(arrow, 2.5, th.Accent)
				} else {
					painter.StrokePath(arrow, 1.8, ink.Alpha(arrowAlpha))
				}
			}
		}
		edgeW := float32(pad.visualEdgeWidth())
		edgeRect := ui.Rect{X: rect.X + rect.W - edgeW, Y: rect.Y + 8, W: edgeW - 2, H: rect.H - 16}
		if pad.edgeScrolling() || edgeW > padEdgeWidth+1 {
			t := min(float32(1), (edgeW-padEdgeWidth)/float32(padEdgeExpandedWidth-padEdgeWidth))
			painter.Fill(edgeRect, th.Accent.Alpha(0.12+0.12*t), 14)
			barH := 88 + 52*t
			painter.Fill(ui.Rect{X: edgeRect.X + edgeRect.W/2 - 2, Y: center.Y - barH/2, W: 4, H: barH}, th.Accent.Alpha(0.78+0.22*t), 2)
		} else if !pad.switching && !pad.SwitchCancelActive {
			// Quiet, minimal right-edge scroll pill with no harsh full-height divider line.
			barHeight := min(float32(68), max(0, rect.H-36))
			if barHeight > 12 {
				painter.Fill(ui.Rect{X: rect.X + rect.W - 11, Y: center.Y - barHeight/2, W: 2.5, H: barHeight}, ink.Alpha(.24), 1.25)
			}
		}
		hud := ""
		if pad.threeFingerDragging {
			hud = "三指拖拽中 · 松开结束"
		} else if pad.dragging {
			hud = "拖拽中 · 松开结束"
		} else if pad.edgeScrolling() {
			hud = "右缘滚动"
		} else if !pad.twoFingerScrollUntil.IsZero() && painter.Now().Before(pad.twoFingerScrollUntil) {
			hud = "双指滚动"
		}
		if hud != "" {
			maxPillW := max(float32(136), usableW-24)
			layout := context.ShapeText(hud, s.Of(s.FontSize(12.5), s.FontWeight(s.Semibold), s.TextAlign(s.Center), s.MaxLines(1)), maxPillW-20)
			pillW := min(maxPillW, max(float32(136), layout.Width+24))
			pill := ui.Rect{X: center.X - pillW/2, Y: rect.Y + 12, W: pillW, H: 28}
			painter.Fill(pill, th.Accent.Alpha(0.92), 14)
			painter.Text(layout, pill.X+(pill.W-layout.Width)/2, pill.Y+(pill.H-layout.Height)/2, th.White)
		}
		if pad.down {
			for step := 1; step <= 4; step++ {
				painter.FillPath(new(ui.Path).Circle(rect.X+float32(pad.last.x), rect.Y+float32(pad.last.y), float32(step*12)), th.Accent.Alpha(.08))
			}
		} else if pad.velocity.length() > 0 {
			painter.FillPath(new(ui.Path).Circle(center.X, center.Y, 7), th.Accent)
		} else if !pad.switching && !pad.SwitchCancelActive && hud == "" && rect.H >= 120 && !pad.directions && voiceGuideFor(remote).activeKind.Peek() == "" {
			text := voiceGuideCopy(context, "padHint")
			hint := context.ShapeText(text, s.Of(s.FontSize(11), s.TextAlign(s.Center), s.MaxLines(1)), usableW-24)
			painter.Text(hint, rect.X+(usableW-hint.Width)/2, rect.Y+rect.H-hint.Height-11, ink.Alpha(.48))
		}
		if remote.motion.enabled {
			for angle := -60; angle <= 60; angle += 5 {
				radians := float64(angle) * math.Pi / 180
				dot := float32(1.6)
				if math.Abs(remote.motion.yaw-float64(angle)) <= 2.5 {
					dot = 5
				}
				painter.FillPath(new(ui.Path).Circle(center.X+float32(math.Sin(radians))*65, center.Y+32-float32(math.Cos(radians))*65, dot), th.Accent)
			}
		}
		remote.drawPadAppSwitcherOverlay(painter, context, rect)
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
				painter.Fill(bar, th.Accent.Alpha(1-progress), 5)
				painter.RepaintNext()
			}
		}
	})
}

// appSwitcherHUDState represents both the macOS system Cmd+Tab switcher state
// (5-dot step rail + directional arrows + smooth rose-red cancel gradient, never
// faking system app names) and the local 3-slot MRU fallback state.
type appSwitcherHUDState struct {
	systemMode     bool
	apps           []application
	index          int
	direction      int
	steps          int
	cancelActive   bool
	cancelProgress float64
}

func (remote *app) padAppSwitcherHUDState() (appSwitcherHUDState, bool) {
	pad := &remote.pad
	if !pad.switching && !pad.SwitchCancelActive {
		return appSwitcherHUDState{}, false
	}
	systemMode := pad.SystemSwitcherActive || (pad.SwitchCancelActive && pad.SystemSwitcherSupported)
	if !systemMode && len(pad.apps) == 0 {
		return appSwitcherHUDState{}, false
	}
	st := appSwitcherHUDState{
		systemMode:     systemMode,
		apps:           pad.apps,
		index:          pad.index,
		direction:      pad.SwitchDirection,
		steps:          pad.SwitchSteps,
		cancelActive:   pad.SwitchCancelActive,
		cancelProgress: pad.SwitchCancelProgress,
	}
	return st, true
}

func (remote *app) drawPadAppSwitcherOverlay(painter *ui.Painter, ctx *ui.Context, rect ui.Rect) {
	st, ok := remote.padAppSwitcherHUDState()
	if !ok {
		return
	}
	th := remotePalette(painter.Theme().Dark)
	if st.systemMode && len(st.apps) > 0 {
		drawSystemAppSwitcherTitleHUD(painter, ctx, rect, th, st)
		return
	}
	drawAppSwitcherHUD(painter, ctx, rect, th, st)
}

const (
	appSwitcherHUDMaxW float32 = 420
	appSwitcherHUDMinW float32 = 180
	appSwitcherHUDPad  float32 = 16
)

func appSwitcherHUDCardRect(rect ui.Rect, winSize ui.Size, safe ui.Insets, cardH float32) ui.Rect {
	minX := rect.X
	minY := rect.Y
	maxX := rect.X + rect.W
	maxY := rect.Y + rect.H
	if winSize.Width > 0 {
		safeMinX := max(float32(0), safe.Left)
		safeMaxX := winSize.Width - max(float32(0), safe.Right)
		if safeMaxX > safeMinX {
			minX = max(minX, safeMinX)
			maxX = min(maxX, safeMaxX)
		}
	}
	if winSize.Height > 0 {
		safeMinY := max(float32(0), safe.Top)
		safeMaxY := winSize.Height - max(float32(0), safe.Bottom)
		if safeMaxY > safeMinY {
			minY = max(minY, safeMinY)
			maxY = min(maxY, safeMaxY)
		}
	}
	if maxX <= minX {
		minX, maxX = rect.X, rect.X+rect.W
	}
	if maxY <= minY {
		minY, maxY = rect.Y, rect.Y+rect.H
	}

	safeW := max(float32(0), maxX-minX)
	safeH := max(float32(0), maxY-minY)
	availW := max(float32(0), safeW-appSwitcherHUDPad*2)
	availH := max(float32(0), safeH-appSwitcherHUDPad*2)

	cardW := min(appSwitcherHUDMaxW, availW)
	if cardW < appSwitcherHUDMinW && safeW > 0 {
		cardW = min(max(float32(0), safeW-8), max(cardW, min(appSwitcherHUDMinW, safeW)))
	}
	h := cardH
	if availH < cardH {
		h = min(cardH, max(float32(0), safeH-8))
	}
	return ui.Rect{
		X: minX + (safeW-cardW)/2,
		Y: minY + (safeH-h)/2,
		W: cardW,
		H: h,
	}
}

func drawAppSwitcherHUD(painter *ui.Painter, ctx *ui.Context, rect ui.Rect, th remoteTheme, st appSwitcherHUDState) {
	cancelP := float32(min(1, max(0, st.cancelProgress)))
	if st.cancelActive {
		cancelP = 1
	}
	ringColor := th.Accent.MixOklab(th.Danger, cancelP)
	badgeText := th.AccentText.MixOklab(th.DangerText, cancelP)
	pillBg := th.AccentSoft.MixOklab(th.DangerSoft, cancelP)
	cardBg := th.FloatingBg.MixOklab(th.DangerSoft, cancelP*0.28).Alpha(.96)

	// Highlight the trackpad perimeter while switcher mode is active.
	painter.Border(ui.Rect{X: rect.X + 1, Y: rect.Y + 1, W: rect.W - 2, H: rect.H - 2}, ringColor.Alpha(.72), 1.5, radiusStage-1)

	cardH := float32(90)
	var winSize ui.Size
	var safe ui.Insets
	if ctx != nil {
		if s := ctx.Size(); s != nil {
			winSize = s.Get()
		}
		if sa := ctx.SafeArea(); sa != nil {
			safe = sa.Get()
		}
	}
	card := appSwitcherHUDCardRect(rect, winSize, safe, cardH)
	// Frosted floating pill card.
	painter.Fill(card, cardBg, 18)
	painter.Border(card, ringColor.Alpha(.52), 1.2, 18)

	// Top row: ⌘ Tab keycap badge (left) + index/step counter (right).
	badgeRect := ui.Rect{X: card.X + 12, Y: card.Y + 10, W: 48, H: 19}
	painter.Fill(badgeRect, th.ControlBg, 6)
	painter.Border(badgeRect, th.BorderStrong.MixOklab(th.Danger.Alpha(.45), cancelP), 1, 6)
	badgeLayout := ctx.ShapeText("⌘ Tab", s.Of(s.FontSize(10.5), s.FontWeight(s.Semibold), s.MaxLines(1)), badgeRect.W-6)
	painter.Text(badgeLayout, badgeRect.X+(badgeRect.W-badgeLayout.Width)/2, badgeRect.Y+(badgeRect.H-badgeLayout.Height)/2, badgeText)

	counter := ""
	counterColor := th.TextMuted
	if st.systemMode {
		switch {
		case st.cancelActive:
			counter = voiceGuideCopy(ctx, "systemSwitcherCancelled")
			counterColor = th.DangerText
		case st.steps > 0:
			counter = fmt.Sprintf("+%d", st.steps)
			counterColor = ringColor
		case st.steps < 0:
			counter = fmt.Sprintf("%d", st.steps)
			counterColor = ringColor
		default:
			counter = voiceGuideCopy(ctx, "systemSwitcherReady")
		}
	} else if len(st.apps) > 0 {
		idx := ((st.index % len(st.apps)) + len(st.apps)) % len(st.apps)
		counter = fmt.Sprintf("%d / %d", idx+1, len(st.apps))
		if st.cancelActive {
			counterColor = th.DangerText
		}
	}
	if counter != "" {
		cntLayout := ctx.ShapeText(counter, s.Of(s.FontSize(11), s.FontWeight(s.Semibold), s.MaxLines(1)), 76)
		painter.Text(cntLayout, card.X+card.W-12-cntLayout.Width, card.Y+10+(19-cntLayout.Height)/2, counterColor)
	}

	// Middle row: system Cmd+Tab 5-dot step rail (never faking app names) or local 3-slot MRU strip.
	midY := card.Y + 48
	if !st.systemMode && len(st.apps) > 0 {
		idx := ((st.index % len(st.apps)) + len(st.apps)) % len(st.apps)
		curName := st.apps[idx].Name
		curLayout := ctx.ShapeText(curName, s.Of(s.FontSize(14.5), s.FontWeight(s.Bold), s.MaxLines(1)), card.W*0.52)
		pillW := min(card.W-48, max(float32(72), curLayout.Width+22))
		pillRect := ui.Rect{X: card.X + (card.W-pillW)/2, Y: midY - 13, W: pillW, H: 26}
		painter.Fill(pillRect, pillBg, 10)
		painter.Border(pillRect, ringColor.Alpha(.34), 1, 10)
		painter.Text(curLayout, pillRect.X+(pillRect.W-curLayout.Width)/2, pillRect.Y+(pillRect.H-curLayout.Height)/2, th.Text)

		if len(st.apps) > 1 {
			prevName := "‹ " + st.apps[(idx-1+len(st.apps))%len(st.apps)].Name
			nextName := st.apps[(idx+1)%len(st.apps)].Name + " ›"
			sideMax := max(float32(16), pillRect.X-card.X-16)
			if sideMax >= 24 {
				prevLayout := ctx.ShapeText(prevName, s.Of(s.FontSize(11.5), s.FontWeight(s.Medium), s.MaxLines(1)), sideMax)
				painter.Text(prevLayout, pillRect.X-8-prevLayout.Width, midY-prevLayout.Height/2, th.TextMuted.Alpha(.72))
				nextLayout := ctx.ShapeText(nextName, s.Of(s.FontSize(11.5), s.FontWeight(s.Medium), s.MaxLines(1)), sideMax)
				painter.Text(nextLayout, pillRect.X+pillRect.W+8, midY-nextLayout.Height/2, th.TextMuted.Alpha(.72))
			}
		}
	} else {
		// System Cmd+Tab dynamic 5-dot step rail (starting at center dot) with directional step arrows.
		activeDot := ((2+st.steps)%5 + 5) % 5
		cx := card.X + card.W/2
		leftCol := th.TextMuted.Alpha(.72)
		rightCol := th.TextMuted.Alpha(.72)
		if st.direction < 0 {
			leftCol = ringColor
		} else if st.direction > 0 {
			rightCol = ringColor
		}
		leftArr := ctx.ShapeText("‹", s.Of(s.FontSize(16), s.FontWeight(s.Bold), s.MaxLines(1)), 18)
		rightArr := ctx.ShapeText("›", s.Of(s.FontSize(16), s.FontWeight(s.Bold), s.MaxLines(1)), 18)
		painter.Text(leftArr, cx-54-leftArr.Width/2, midY-leftArr.Height/2, leftCol)
		painter.Text(rightArr, cx+54-rightArr.Width/2, midY-rightArr.Height/2, rightCol)
		for i := range 5 {
			dx := cx + float32(i-2)*16
			r := float32(3)
			col := th.TextMuted.Alpha(.38)
			if i == activeDot {
				painter.FillPath(new(ui.Path).Circle(dx, midY, 8.2), ringColor.Alpha(.22))
				r = 4.8
				col = ringColor
			}
			painter.FillPath(new(ui.Path).Circle(dx, midY, r), col)
		}
	}

	// Bottom row: spatial gesture hint.
	hintStr := voiceGuideCopy(ctx, "switcherHint")
	if st.systemMode {
		hintStr = voiceGuideCopy(ctx, "systemSwitcherHint")
	}
	if st.cancelActive || cancelP >= 0.85 {
		hintStr = voiceGuideCopy(ctx, "switcherCancel")
	}
	hintCol := th.TextMuted.Alpha(.85).MixOklab(th.DangerText, cancelP)
	hintLayout := ctx.ShapeText(hintStr, s.Of(s.FontSize(10.5), s.FontWeight(s.Medium), s.TextAlign(s.Center), s.MaxLines(1)), card.W-20)
	painter.Text(hintLayout, card.X+(card.W-hintLayout.Width)/2, card.Y+card.H-hintLayout.Height-8, hintCol)
}

func (a *app) fullscreenPad(area ui.Element) {
	pad := &a.pad
	ctx := ui.Current()
	hudVisible := false
	var pressGestureGen uint64
	var pressAccepted bool
	loop := ui.OnFrame(func(frame ui.Frame) bool {
		more := pad.frame(frame.Now)
		vpadRepaint, vpadMore := a.stepVirtualTrackpad(frame.Now)
		nowVisible := pad.switching || pad.SwitchCancelActive || pad.edgeScrolling() || pad.visualEdgeWidth() > padEdgeWidth+0.5
		if nowVisible || hudVisible || vpadRepaint {
			hudVisible = nowVisible
			area.Repaint()
		}
		return more || vpadMore
	})
	a.padLoop = loop
	ui.OnCleanup(func() {
		if a.padLoop == loop {
			a.padLoop = nil
		}
		a.desktop.vpad.reset()
		pad.release(ctx.Now(), true)
		pad.fullscreenCanvas = false
		pad.fullscreenEdgeScroll = false
		pad.fullscreenEdgeLeft = false
		pad.disallowHoldSwitcher = false
		pad.released = time.Time{}
		pad.velocity = point{}
		pad.scrollVelocity = point{}
		pad.scrollResidual = point{}
	})
	area.OnPointer(func(e ui.PointerEvent) {
		now := ctx.Now()
		a.lastActivity = now
		if !a.hasControl() || a.reconnecting || now.Before(a.blackoutWakeUntil) {
			if e.Kind == ui.PointerRelease || e.Kind == ui.PointerCancel {
				pressAccepted = false
				pad.release(now, true)
				a.desktop.vpad.reset()
				if hudVisible {
					hudVisible = false
					area.Repaint()
				}
				loop.Start()
			}
			return
		}
		// Touch-generation filtering replaces brute-force 180-300ms global
		// suppressUntil/blockUntil windows: only block while a multi-finger
		// gesture is actively down or if this press was superseded by one.
		multiActive := a.twoFinger.isActive() || pad.threeFingerDragging
		pos := point{float64(e.X), float64(e.Y)}
		localPt := ui.Point{X: e.X, Y: e.Y}
		switch e.Kind {
		case ui.PointerPress:
			if multiActive {
				pressAccepted = false
				return
			}
			pressAccepted = true
			pressGestureGen = a.gestureGen
			a.setTools("")
			bounds := area.Bounds()
			if bounds.W > 0 && bounds.H > 0 {
				pad.size = point{float64(bounds.W), float64(bounds.H)}
			}
			pad.fullscreenCanvas = true
			pad.fullscreenEdgeScroll = a.isPortraitDesktopEdgeScrollEnabled(bounds)
			if lens := a.desktop.activeLoupe(); lens != nil {
				stage := ui.Rect{W: bounds.W, H: bounds.H}
				if precise := a.loupePointerDelta(stage, pos, lens); precise != nil {
					pad.loupeDelta = precise
					pad.residual = point{}
				} else if a.desktop.viewScale > viewportPanThreshold {
					pad.panViewport = func(delta point) {
						a.desktop.panViewport(a.vpadStageRect(), delta.x, delta.y)
					}
				}
			}
			pad.fullscreenEdgeLeft = a.prefs.FullscreenMirrorHand
			pad.disallowHoldSwitcher = true
			pad.zoomScale = max(1, a.desktop.viewScale)
			direct := pad.loupeDelta != nil || pad.panViewport != nil
			if direct {
				pad.fullscreenEdgeScroll = false
			}
			pad.press(pos, now)
			pad.activeDir = ""
			if pad.edge || direct {
				// Dismiss any lingering virtual trackpad immediately so it never
				// competes visually or logically with edge scrolling.
				if a.desktop.vpad.phase != vpadIdle || a.desktop.vpad.alpha > 0 {
					a.desktop.vpad.reset()
					area.Repaint()
				}
			} else if !a.shouldHideVirtualTrackpad() {
				a.desktop.vpad.onPointerPress(localPt, ui.Rect{W: bounds.W, H: bounds.H}, a.desktop.isTablet(), pad.dragging, now)
				if a.desktop.vpad.alpha > 0 {
					area.Repaint()
				}
			}
		case ui.PointerMove:
			if !pressAccepted || multiActive || pressGestureGen != a.gestureGen {
				if pad.down {
					pad.release(now, true)
				}
				if !multiActive && a.desktop.vpad.fingerDown {
					a.desktop.vpad.onPointerRelease(true, now)
					area.Repaint()
				}
				pressAccepted = false
				return
			}
			if pad.down {
				bounds := area.Bounds()
				pad.zoomScale = max(1, a.desktop.viewScale)
				wasEdge := pad.edge
				pad.move(pos, now)
				if !pad.edge && pad.loupeDelta == nil && pad.panViewport == nil && !a.shouldHideVirtualTrackpad() {
					if wasEdge {
						// Clean horizontal escape from edge zone: seed vpad from
						// the original press anchor before delivering move events.
						a.desktop.vpad.onPointerPress(ui.Point{X: float32(pad.start.x), Y: float32(pad.start.y)}, ui.Rect{W: bounds.W, H: bounds.H}, a.desktop.isTablet(), pad.dragging, pad.pressed)
					}
					a.desktop.vpad.onPointerMove(localPt, ui.Rect{W: bounds.W, H: bounds.H}, a.desktop.isTablet(), pad.dragging, now)
					if a.desktop.vpad.phase == vpadVisible || a.desktop.vpad.alpha > 0 {
						area.Repaint()
					}
				}
			}
		case ui.PointerRelease, ui.PointerCancel:
			canceled := e.Kind == ui.PointerCancel || !pressAccepted || multiActive || pressGestureGen != a.gestureGen
			pressAccepted = false
			wasEdge := pad.edge
			if pad.down || canceled {
				pad.release(now, canceled)
			}
			if !wasEdge && (!multiActive || a.desktop.vpad.phase == vpadArmed) {
				a.desktop.vpad.onPointerRelease(canceled, now)
				if a.desktop.vpad.alpha > 0 || a.desktop.vpad.phase == vpadLinger {
					area.Repaint()
				}
			}
		}
		if pad.switching || pad.SwitchCancelActive || pad.edgeScrolling() || pad.visualEdgeWidth() > padEdgeWidth+0.5 || hudVisible {
			hudVisible = pad.switching || pad.SwitchCancelActive || pad.edgeScrolling() || pad.visualEdgeWidth() > padEdgeWidth+0.5
			area.Repaint()
		}
		loop.Start()
	})
}

// voiceVisualMode distinguishes idle, press-charge, hold-to-talk, drag-cancel,
// and tap-locked continuous dictation.
type voiceVisualMode int

const (
	voiceModeIdle voiceVisualMode = iota
	voiceModePressing
	voiceModeHold
	voiceModeCancel
	voiceModeLocked
)

func (a *app) remoteKeyboardToggleButton() ui.Element {
	ctx := ui.Current()
	t := composerStrings(ctx)
	kbdBtn := ui.Box().KeepFocus().Role(ui.RoleButton).Label(t("show")).OnClick(func() {
		a.lastActivity = ctx.Now()
		a.pad.haptic.Selection()
		a.setComposerMode("keyboard", true)
	}).Style(
		s.Height(34), s.Grow(1), s.Basis(0), s.MinWidth(34),
		s.Background(slateControlBg), s.BorderWidth(1), s.BorderColor(slateBorderSubtle),
		s.Radius(radiusControl),
		s.Align(s.Center), s.Justify(s.Center),
		s.Pressed(s.Scale(.94)),
		ui.Animate(&ui.Transition{Pose: true, Animation: ui.Animation{Duration: 90 * time.Millisecond}}),
	).Draw(func(p *ui.Painter, r ui.Rect) {
		th := remotePalette(p.Theme().Dark)
		drawIcon(p, r, "keyboard", th.Text)
		if a.text.Peek() != "" {
			cx := r.X + r.W/2 + 9
			cy := r.Y + r.H/2 - 6
			p.FillPath(new(ui.Path).Circle(cx, cy, 5), th.ControlBg)
			p.FillPath(new(ui.Path).Circle(cx, cy, 3.5), th.Accent)
		}
	})
	ui.Watch(func() bool { return a.text.Get() != "" }, func(_, _ bool) { kbdBtn.Repaint() })
	return kbdBtn
}

func drawDpadIcon(painter *ui.Painter, rect ui.Rect, color s.Color) {
	cx := rect.X + rect.W/2
	cy := rect.Y + rect.H/2
	strokeLine(painter, cx, cy-6.8, cx, cy+6.8, 1.75, color)
	strokeLine(painter, cx-6.8, cy, cx+6.8, cy, 1.75, color)
	painter.StrokePath(new(ui.Path).MoveTo(cx-2.7, cy-4.1).LineTo(cx, cy-6.8).LineTo(cx+2.7, cy-4.1), 1.75, color)
	painter.StrokePath(new(ui.Path).MoveTo(cx-2.7, cy+4.1).LineTo(cx, cy+6.8).LineTo(cx+2.7, cy+4.1), 1.75, color)
	painter.StrokePath(new(ui.Path).MoveTo(cx-4.1, cy-2.7).LineTo(cx-6.8, cy).LineTo(cx-4.1, cy+2.7), 1.75, color)
	painter.StrokePath(new(ui.Path).MoveTo(cx+4.1, cy-2.7).LineTo(cx+6.8, cy).LineTo(cx+4.1, cy+2.7), 1.75, color)
}

func (remote *app) remoteActions() {
	ctx := ui.Current()
	t := composerStrings(ctx)
	shortcut := s.Of(s.Width(34), s.NoShrink(true), s.Grow(0), s.Basis(34), s.Radius(radiusControl))
	sendKey := func(name string, modifiers ...string) {
		remote.lastActivity = ctx.Now()
		remote.pad.send(command{Type: "key", Key: name, Modifiers: modifiers})
		remote.pad.haptic.Light()
	}
	subKey := func(title string, action func()) ui.Element {
		return ui.Box().KeepFocus().Role(ui.RoleButton).Label(title).OnClick(func() {
			remote.lastActivity = ctx.Now()
			action()
		}).Style(
			s.Height(voiceSubrowKeyH), s.Grow(1), s.Basis(0), s.Padding(0, 4),
			s.Radius(radiusControl), s.Align(s.Center), s.Justify(s.Center),
			s.Background(slateControlActive), s.TextColor(slateText),
			s.FontSize(13), s.FontWeight(s.Semibold), s.TextAlign(s.Center), s.LineHeight(1.1),
			s.Pressed(s.Scale(.94)),
			ui.Animate(&ui.Transition{Pose: true, Animation: ui.Animation{Duration: 90 * time.Millisecond}}),
		).Children(func() {
			ui.Text(title).Style(s.MaxLines(1), s.TextAlign(s.Center))
		})
	}
	subIconText := func(title, icon string, grow float32, action func()) ui.Element {
		return ui.Box().KeepFocus().Role(ui.RoleButton).Label(title).OnClick(func() {
			remote.lastActivity = ctx.Now()
			action()
		}).Style(
			s.Height(voiceSubrowKeyH), s.Grow(grow), s.Basis(0), s.Padding(0, 6),
			s.Radius(radiusControl), s.Align(s.Center), s.Justify(s.Center),
			s.Background(slateControlActive), s.TextColor(slateText),
			s.Pressed(s.Scale(.94)),
			ui.Animate(&ui.Transition{Pose: true, Animation: ui.Animation{Duration: 90 * time.Millisecond}}),
		).Children(func() {
			ui.Row().Style(s.Align(s.Center), s.Justify(s.Center), s.Gap(4)).Children(func() {
				ui.Box().Style(s.Width(15), s.Height(15), s.NoShrink(true)).Draw(func(p *ui.Painter, r ui.Rect) {
					drawIcon(p, r, icon, remotePalette(p.Theme().Dark).Text)
				})
				ui.Text(title).Style(s.FontSize(12.5), s.FontWeight(s.Semibold), s.MaxLines(1))
			})
		})
	}
	subIconOnly := func(label, icon string, action func()) ui.Element {
		return ui.Box().KeepFocus().Role(ui.RoleButton).Label(label).OnClick(func() {
			remote.lastActivity = ctx.Now()
			action()
		}).Style(
			s.Height(voiceSubrowKeyH), s.Grow(1), s.Basis(0), s.Radius(radiusControl),
			s.Background(slateControlActive),
			s.Align(s.Center), s.Justify(s.Center),
			s.Pressed(s.Scale(.94)),
			ui.Animate(&ui.Transition{Pose: true, Animation: ui.Animation{Duration: 90 * time.Millisecond}}),
		).Draw(func(p *ui.Painter, r ui.Rect) {
			drawIcon(p, r, icon, remotePalette(p.Theme().Dark).Text)
		})
	}
	subClose := func() ui.Element {
		return ui.Box().KeepFocus().Role(ui.RoleButton).Label(t("close")).OnClick(func() {
			remote.lastActivity = ctx.Now()
			remote.setTools("")
			remote.pad.haptic.Selection()
		}).Style(
			s.Height(voiceSubrowKeyH), s.Width(34), s.Basis(34), s.Grow(0), s.NoShrink(true),
			s.Radius(radiusControl), s.Background(slateControlActive),
			s.Align(s.Center), s.Justify(s.Center),
			s.Pressed(s.Scale(.92)),
			ui.Animate(&ui.Transition{Pose: true, Animation: ui.Animation{Duration: 90 * time.Millisecond}}),
		).Draw(func(p *ui.Painter, r ui.Rect) {
			drawIcon(p, r, "close", remotePalette(p.Theme().Dark).TextMuted)
		})
	}
	kbdKey := func(title, name string) ui.Element {
		return button(title, func() {
			mods := remote.activeModifiers()
			if remote.pad.send(command{Type: "key", Key: name, Modifiers: mods}) {
				remote.pad.haptic.Selection()
				remote.consumeOnceModifiers()
			}
		}).Style(s.Height(34), s.Padding(0), s.MinWidth(34), s.Radius(radiusControl))
	}
	toggleNav := func() ui.Element {
		label := t("nav")
		btn := ui.Box().KeepFocus().Role(ui.RoleButton).Label(label).OnClick(func() {
			remote.lastActivity = ctx.Now()
			if remote.tools == "导航" {
				remote.setTools("")
			} else {
				remote.setTools("导航")
			}
			remote.pad.haptic.Selection()
		}).Style(
			s.Height(34), s.Grow(1), s.Basis(0),
			s.Radius(radiusControl), s.BorderWidth(1),
			s.Align(s.Center), s.Justify(s.Center),
			s.Pressed(s.Scale(.94)),
			ui.Animate(&ui.Transition{Pose: true, Animation: ui.Animation{Duration: 90 * time.Millisecond}}),
			s.Dynamic(func() s.Attr {
				th := remotePalette(ctx.Theme().Dark)
				if remote.toolsSig.Get() == "导航" {
					return s.Of(s.Background(th.AccentSoft), s.BorderColor(th.Accent.Alpha(0.42)))
				}
				return s.Of(s.Background(th.ControlBg), s.BorderColor(th.BorderSubtle))
			}),
		).Draw(func(p *ui.Painter, r ui.Rect) {
			th := remotePalette(p.Theme().Dark)
			fg := th.Text
			if remote.tools == "导航" {
				fg = th.AccentText
			}
			drawDpadIcon(p, r, fg)
		})
		ui.Watch(remote.toolsSig.Get, func(_, _ string) { btn.Repaint() })
		return btn
	}
	holdKeyButton := func(label, icon, subrow string, activeCheck func(string) bool, onTap func()) ui.Element {
		var (
			pressing    bool
			longPressed bool
			pointerUsed bool
			holdCancel  func()
		)
		stopHoldTimer := func() {
			if holdCancel != nil {
				holdCancel()
				holdCancel = nil
			}
		}
		ui.OnCleanup(stopHoldTimer)
		btn := ui.Box().KeepFocus().Role(ui.RoleButton).Label(label).OnPointer(func(e ui.PointerEvent) {
			remote.lastActivity = ctx.Now()
			switch e.Kind {
			case ui.PointerPress:
				pointerUsed = true
				stopHoldTimer()
				pressing = true
				longPressed = false
				holdCancel = ctx.After(toolbarHoldDelay, func() {
					holdCancel = nil
					if !pressing {
						return
					}
					longPressed = true
					if activeCheck(remote.tools) {
						remote.setTools("")
					} else {
						remote.setTools(subrow)
					}
					remote.pad.haptic.Medium()
				})
			case ui.PointerRelease:
				stopHoldTimer()
				if !pressing {
					return
				}
				wasLong := longPressed
				pressing = false
				longPressed = false
				if !wasLong {
					onTap()
				}
			case ui.PointerCancel:
				stopHoldTimer()
				pressing = false
				longPressed = false
			}
		}).OnClick(func() {
			if pointerUsed {
				pointerUsed = false
				return
			}
			remote.lastActivity = ctx.Now()
			onTap()
		}).Style(
			s.Height(34), s.Grow(1), s.Basis(0),
			s.Radius(radiusControl), s.BorderWidth(1),
			s.Align(s.Center), s.Justify(s.Center),
			s.Pressed(s.Scale(.94)),
			ui.Animate(&ui.Transition{Pose: true, Animation: ui.Animation{Duration: 90 * time.Millisecond}}),
			s.Dynamic(func() s.Attr {
				th := remotePalette(ctx.Theme().Dark)
				if activeCheck(remote.toolsSig.Get()) {
					return s.Of(s.Background(th.AccentSoft), s.BorderColor(th.Accent.Alpha(0.42)))
				}
				return s.Of(s.Background(th.ControlBg), s.BorderColor(th.BorderSubtle))
			}),
		).Draw(func(p *ui.Painter, r ui.Rect) {
			th := remotePalette(p.Theme().Dark)
			active := activeCheck(remote.tools)
			fg := th.Text
			if active {
				fg = th.AccentText
			}
			if icon != "" {
				drawIcon(p, r, icon, fg)
			} else {
				layout := ctx.ShapeText(label, s.Of(s.FontSize(13), s.FontWeight(s.Semibold), s.MaxLines(1)), r.W)
				p.Text(layout, r.X+(r.W-layout.Width)/2, r.Y+(r.H-layout.Height)/2, fg)
			}
			if !active {
				p.FillPath(new(ui.Path).Circle(r.X+r.W-holdDotInsetKey, r.Y+r.H-holdDotInsetKey, holdDotRadius), th.TextMuted.Alpha(holdDotAlpha))
			}
		})
		ui.Watch(remote.toolsSig.Get, func(_, _ string) { btn.Repaint() })
		return btn
	}
	cmdKeyButton := func() ui.Element {
		var (
			pressing    bool
			longPressed bool
			pointerUsed bool
			holdCancel  func()
		)
		stopHoldTimer := func() {
			if holdCancel != nil {
				holdCancel()
				holdCancel = nil
			}
		}
		ui.OnCleanup(stopHoldTimer)
		onTap := func() {
			remote.lastActivity = ctx.Now()
			remote.tapVoiceCommandKey()
		}
		btn := ui.Box().KeepFocus().Role(ui.RoleButton).Label("⌘").OnPointer(func(e ui.PointerEvent) {
			remote.lastActivity = ctx.Now()
			switch e.Kind {
			case ui.PointerPress:
				pointerUsed = true
				stopHoldTimer()
				pressing = true
				longPressed = false
				holdCancel = ctx.After(toolbarHoldDelay, func() {
					holdCancel = nil
					if !pressing {
						return
					}
					longPressed = true
					if remote.tools == "命令" {
						remote.setTools("")
					} else {
						remote.setTools("命令")
					}
					remote.pad.haptic.Medium()
				})
			case ui.PointerRelease:
				stopHoldTimer()
				if !pressing {
					return
				}
				wasLong := longPressed
				pressing = false
				longPressed = false
				if !wasLong {
					onTap()
				}
			case ui.PointerCancel:
				stopHoldTimer()
				pressing = false
				longPressed = false
			}
		}).OnClick(func() {
			if pointerUsed {
				pointerUsed = false
				return
			}
			onTap()
		}).Style(
			s.Height(34), s.Grow(1), s.Basis(0),
			s.Radius(radiusControl), s.BorderWidth(1),
			s.Align(s.Center), s.Justify(s.Center),
			s.FontSize(14), s.FontWeight(s.Semibold), s.TextAlign(s.Center), s.LineHeight(1.1),
			s.Pressed(s.Scale(.94)),
			ui.Animate(&ui.Transition{Pose: true, Animation: ui.Animation{Duration: 90 * time.Millisecond}}),
			s.Dynamic(func() s.Attr {
				remote.revision.Get()
				subOpen := remote.toolsSig.Get() == "命令"
				th := remotePalette(ctx.Theme().Dark)
				switch remote.modifierState("cmd") {
				case "locked":
					return s.Of(s.Background(th.Accent), s.BorderWidth(0), s.TextColor(th.White))
				case "once":
					return s.Of(s.Background(th.AccentSoft), s.BorderColor(th.Accent.Alpha(0.45)), s.TextColor(th.AccentText))
				default:
					if subOpen {
						return s.Of(s.Background(th.AccentSoft), s.BorderColor(th.Accent.Alpha(0.42)), s.TextColor(th.AccentText))
					}
					return s.Of(s.Background(th.ControlBg), s.BorderColor(th.BorderSubtle), s.TextColor(th.Text))
				}
			}),
		).Draw(func(p *ui.Painter, r ui.Rect) {
			if remote.tools == "命令" {
				return
			}
			th := remotePalette(p.Theme().Dark)
			dotColor := th.TextMuted.Alpha(holdDotAlpha)
			if remote.modifierState("cmd") == "locked" {
				dotColor = th.White.Alpha(0.55)
			}
			p.FillPath(new(ui.Path).Circle(r.X+r.W-holdDotInsetKey, r.Y+r.H-holdDotInsetKey, holdDotRadius), dotColor)
		}).Children(func() {
			watch(remote, func() string { return remote.modifierState("cmd") }, func() {
				title := "⌘"
				if remote.modifierState("cmd") == "locked" {
					title = "⌘·"
				}
				ui.Text(title).Style(s.MaxLines(1), s.TextAlign(s.Center))
			})
		})
		ui.Watch(remote.toolsSig.Get, func(_, _ string) { btn.Repaint() })
		return btn
	}
	ui.Column().KeepFocus().Style(s.Width(s.Fill), s.Height(36), s.NoShrink(true)).Children(func() {
		ui.DynamicOn(func() bool { return remote.composerModeValue() == "keyboard" }, func(open bool) {
			if open {
				ui.Row().Style(s.Width(s.Fill), s.Gap(5), s.Height(36), s.Align(s.Center), s.Overflow(s.ScrollX)).Children(func() {
					for i, mod := range modifierOrder {
						label := modifierGlyphs[i]
						watch(remote, func() string { return remote.modifierState(mod) }, func() {
							state := remote.modifierState(mod)
							title := label
							if state == "locked" {
								title += "·"
							}
							btn := button(title, func() { remote.tapModifier(mod) }).Label(label).Style(shortcut, s.MinWidth(34), s.Height(34), s.Padding(0))
							switch state {
							case "locked":
								btn.Style(s.Background(slateAccent), s.BorderWidth(0), s.TextColor(s.Hex("#FFFFFF")))
							case "once":
								btn.Style(s.Background(slateAccentSoft), s.TextColor(slateAccentText))
							}
						})
					}
					ui.Box().Style(s.Width(1), s.NoShrink(true), s.Height(18), s.Background(slateBorderStrong))
					kbdKey("Tab", "tab").Style(shortcut, s.FontSize(13))
					kbdKey("Esc", "escape").Style(shortcut, s.FontSize(13))
					remote.backspaceButton(false).Style(shortcut, s.Background(slateControlBg), s.BorderWidth(1), s.BorderColor(slateBorderSubtle))
					kbdKey("←", "left").Style(shortcut)
					kbdKey("↑", "up").Style(shortcut)
					kbdKey("↓", "down").Style(shortcut)
					kbdKey("→", "right").Style(shortcut)
				})
				return
			}
			// Voice mode high-frequency 5-key row: [ ⌨ ] [ ✛ ] [ ⌫· ] [ Esc· ] [ ⌘· ]
			ui.Row().Style(s.Width(s.Fill), s.Height(36), s.Gap(5), s.Align(s.Center)).Children(func() {
				remote.remoteKeyboardToggleButton()
				toggleNav()
				holdKeyButton("⌫", "backspace", "删除", func(tool string) bool { return tool == "删除" }, func() {
					sendKey("backspace")
				})
				holdKeyButton("Esc", "", "退出", func(tool string) bool { return tool == "退出" || tool == "音量" || tool == "桌面" }, func() {
					sendKey("escape")
				})
				cmdKeyButton()
			})
		})
		ui.DynamicOn(remote.toolsSig.Get, func(tool string) {
			if tool == "" || tool == "传图/文件" {
				return
			}
			enter := ui.NewAnimated(0, ui.Animation{Duration: 130 * time.Millisecond})
			enter.Set(1)
			isNav := tool == "导航"
			frameStyles := []s.Attr{
				s.Position(s.Absolute), s.Left(0), s.Right(0),
				s.BorderWidth(1), s.Justify(s.Center),
			}
			if isNav {
				frameStyles = append(frameStyles,
					s.Bottom(voiceSubrowBottom+4),
					s.Padding(8, 8, 9, 8),
					s.Radius(18),
					s.Gap(8),
				)
			} else {
				// Compact 40pt floating subrow aligned over the hidden appsBar so it never collides with trackpad hints.
				frameStyles = append(frameStyles,
					s.Bottom(voiceSubrowBottom),
					s.Height(voiceSubrowHeight),
					s.Padding(voiceSubrowPadding),
					s.Radius(radiusSubrow),
				)
			}
			frameStyles = append(frameStyles, s.Dynamic(func() s.Attr {
				th := remotePalette(ctx.Theme().Dark)
				v := enter.Get()
				bg := th.FloatingBg
				if isNav {
					if th.Dark {
						bg = s.Hex("#151B26").Alpha(0.95)
					} else {
						bg = s.Hex("#F8FAFC").Alpha(0.97)
					}
				}
				return s.Of(
					s.Background(bg),
					s.BorderColor(th.BorderStrong),
					s.Shadow(th.ShadowFloat),
					s.Opacity(v),
					s.Translate(0, 6*(1-v)),
				)
			}))
			ui.Column().KeepFocus().Style(frameStyles...).Children(func() {
				subRow := func(content func()) {
					ui.Row().KeepFocus().Style(s.Width(s.Fill), s.Gap(4), s.Align(s.Center), s.NoShrink(true)).Children(content)
				}
				switch tool {
				case "导航":
					dpadKeycapStyle := func(dark bool) s.Attr {
						if dark {
							return s.Of(
								s.Background(s.Hex("#263145")),
								s.TextColor(s.Hex("#F8FAFC")),
								s.BorderColor(s.Hex("#F8FAFC").Alpha(0.14)),
								s.Shadow(s.BoxShadow{Y: 2.5, Blur: 0.5, Color: s.Hex("#05080E").Alpha(0.85)}),
							)
						}
						return s.Of(
							s.Background(s.Hex("#FFFFFF")),
							s.TextColor(s.Hex("#0F172A")),
							s.BorderColor(s.Hex("#0F172A").Alpha(0.14)),
							s.Shadow(s.BoxShadow{Y: 2.5, Blur: 0.5, Color: s.Hex("#0F172A").Alpha(0.18)}),
						)
					}
					dpadArrow := func(id, title, key string, extra ...s.Attr) ui.Element {
						attrs := []s.Attr{
							s.Height(42), s.Grow(1), s.Basis(0), s.Padding(0, 4),
							s.Radius(radiusControl), s.BorderWidth(1),
							s.FontSize(18), s.FontWeight(s.Bold),
							s.Pressed(s.Scale(.95), s.Translate(0, 2)),
							ui.Animate(&ui.Transition{Pose: true, Animation: ui.Animation{Duration: 80 * time.Millisecond}}),
							s.Dynamic(func() s.Attr { return dpadKeycapStyle(ctx.Theme().Dark) }),
						}
						attrs = append(attrs, extra...)
						return remote.repeatKeyButton(id, title, key, false).KeepFocus().Style(attrs...)
					}
					// Row 1: compact [ Tab ] on left, elevated [ ↑ ] centered directly above [ ↓ ], transparent right spacer.
					ui.Row().KeepFocus().Style(s.Width(s.Fill), s.Gap(7), s.Align(s.End), s.NoShrink(true)).Children(func() {
						ui.Box().KeepFocus().Style(s.Grow(1), s.Basis(0), s.Align(s.Start), s.Justify(s.End)).Children(func() {
							ui.Box().KeepFocus().Role(ui.RoleButton).Label("Tab").OnClick(func() {
								sendKey("tab")
							}).Style(
								s.Height(34), s.MinWidth(56), s.Padding(0, 14),
								s.Radius(10), s.BorderWidth(1),
								s.Align(s.Center), s.Justify(s.Center),
								s.FontSize(12.5), s.FontWeight(s.Semibold), s.TextAlign(s.Center), s.LineHeight(1.1),
								s.Pressed(s.Scale(.95), s.Translate(0, 1.5)),
								ui.Animate(&ui.Transition{Pose: true, Animation: ui.Animation{Duration: 80 * time.Millisecond}}),
								s.Dynamic(func() s.Attr {
									dark := ctx.Theme().Dark
									if dark {
										return s.Of(
											s.Background(s.Hex("#1E2737")),
											s.TextColor(s.Hex("#CBD5E1")),
											s.BorderColor(s.Hex("#F8FAFC").Alpha(0.11)),
											s.Shadow(s.BoxShadow{Y: 2, Blur: 0.5, Color: s.Hex("#05080E").Alpha(0.70)}),
										)
									}
									return s.Of(
										s.Background(s.Hex("#EEF2F7")),
										s.TextColor(s.Hex("#334155")),
										s.BorderColor(s.Hex("#0F172A").Alpha(0.12)),
										s.Shadow(s.BoxShadow{Y: 2, Blur: 0.5, Color: s.Hex("#0F172A").Alpha(0.13)}),
									)
								}),
							).Children(func() {
								ui.Text("Tab").Style(s.MaxLines(1), s.TextAlign(s.Center))
							})
						})
						dpadArrow("nav-up", "↑", "up", s.Margin(0, 0, 2, 0))
						ui.Box().Style(s.Grow(1), s.Basis(0), s.Height(1))
					})
					// Row 2: 3 full-width physical arrow keycaps [ ← ] [ ↓ ] [ → ].
					ui.Row().KeepFocus().Style(s.Width(s.Fill), s.Gap(7), s.Align(s.Center), s.NoShrink(true)).Children(func() {
						dpadArrow("nav-left", "←", "left")
						dpadArrow("nav-down", "↓", "down")
						dpadArrow("nav-right", "→", "right")
					})
				case "删除":
					subRow(func() {
						styleSub := func(el ui.Element) ui.Element {
							return el.KeepFocus().Style(
								s.Height(voiceSubrowKeyH), s.Radius(radiusControl), s.FontSize(13), s.Padding(0, 4),
								s.Background(slateControlActive), s.TextColor(slateText),
								s.Pressed(s.Scale(.94)),
								ui.Animate(&ui.Transition{Pose: true, Animation: ui.Animation{Duration: 90 * time.Millisecond}}),
							)
						}
						styleSub(remote.repeatKeyButton("del-word", "⌥⌫", "backspace", false, "opt"))
						styleSub(remote.repeatKeyButton("del-line", "⌘⌫", "backspace", false, "cmd"))
						styleSub(remote.repeatKeyButton("del-fwd", "⌦", "delete", false))
						subKey(t("clear"), func() {
							remote.pad.send(command{Type: "key", Key: "a", Modifiers: []string{"cmd"}})
							remote.pad.send(command{Type: "key", Key: "backspace"})
							remote.pad.haptic.Medium()
						}).Style(s.TextColor(slateDangerText))
						subClose()
					})
				case "退出":
					subRow(func() {
						subKey("⌃C", func() { sendKey("c", "ctrl") }).Style(s.Grow(0.9))
						subIconText(t("volumeMore"), "volume", 1.25, func() {
							remote.setTools("音量")
							remote.pad.haptic.Selection()
						})
						subIconText(t("spacesMore"), "spaces", 1.25, func() {
							remote.setTools("桌面")
							remote.pad.haptic.Selection()
						})
						subClose()
					})
				case "命令":
					sendCmdSubKey := func(name string, modifiers ...string) {
						remote.lastActivity = ctx.Now()
						if remote.pad.send(command{Type: "key", Key: name, Modifiers: modifiers}) {
							remote.pad.haptic.Light()
							remote.consumeOnceModifiers()
						}
						remote.setTools("")
					}
					subRow(func() {
						subKey("⌘C", func() { sendCmdSubKey("c", "cmd") }).Style(s.FontSize(12.5), s.Padding(0, 2))
						subKey("⌘V", func() { sendCmdSubKey("v", "cmd") }).Style(s.FontSize(12.5), s.Padding(0, 2))
						subKey("⌘R", func() { sendCmdSubKey("r", "cmd") }).Style(s.FontSize(12.5), s.Padding(0, 2))
						subKey("⌘W", func() { sendCmdSubKey("w", "cmd") }).Style(s.FontSize(12.5), s.Padding(0, 2))
						subKey("⌘T", func() { sendCmdSubKey("t", "cmd") }).Style(s.FontSize(12.5), s.Padding(0, 2))
						subKey("⌘Z", func() { sendCmdSubKey("z", "cmd") }).Style(s.FontSize(12.5), s.Padding(0, 2))
					})
				case "回车":
					subRow(func() {
						subKey("⇧↵", func() { sendKey("enter", "shift") })
						subKey("⌘↵", func() { sendKey("enter", "cmd") })
						subKey("Tab", func() { sendKey("tab") })
						subClose()
					})
				case "桌面":
					subRow(func() {
						subKey("⌃←", func() { sendKey("left", "ctrl") })
						subKey("⌃↑", func() { sendKey("up", "ctrl") })
						subKey("⌃→", func() { sendKey("right", "ctrl") })
						subClose()
					})
				case "音量":
					subRow(func() {
						mediaItems := []struct{ label, icon, action string }{
							{"⏯", "play-pause", "play-pause"},
							{"🔉", "vol-down", "vol-down"},
							{"🔊", "vol-up", "vol-up"},
							{"🔇", "vol-mute", "mute"},
						}
						for _, item := range mediaItems {
							act := item.action
							subIconOnly(item.label, item.icon, func() {
								if act == "vol-up" || act == "vol-down" || act == "mute" {
									remote.triggerVolumeMedia(act)
								} else {
									remote.pad.send(command{Type: "media", Action: act})
								}
								remote.pad.haptic.Selection()
							})
						}
						subClose()
					})
				}
			})
		})
	})
	remote.remoteComposer()
	remote.builtinKeyboardSpacer()
}

func (a *app) remoteComposer() {
	ctx := ui.Current()
	t := composerStrings(ctx)
	send := func() { a.sendKeyboard(t("lost")) }
	size, insets := ctx.Size(), ctx.SafeArea()
	ui.Watch(a.keyboardOpen.Get, func(open, _ bool) {
		a.closeHostMenu()
		a.setTools("")
	})
	ui.Column().Style(s.Width(s.Fill), s.NoShrink(true), s.Dynamic(func() s.Attr {
		m := composerMetrics(size.Get())
		if a.composerModeValue() == "keyboard" {
			return s.Of(s.MinHeight(m.height), s.Padding(m.kbdPadTop, m.kbdPadRight, m.kbdPadBottom, m.kbdPadLeft))
		}
		// Voice mode: transparent borderless wrapper matching keyboard mode's exact height (0.00dp jump).
		vPad := float32(8)
		if m.height <= 80 {
			vPad = 6
		}
		return s.Of(s.Height(m.height), s.MinHeight(m.height), s.Padding(vPad, 0), s.Justify(s.Center))
	})).Children(func() {
		// Card backdrop is rendered ONLY in keyboard mode so voice mode has zero double-border noise.
		ui.Show(func() bool { return a.composerModeValue() == "keyboard" }, func() {
			ui.Box().KeepFocus().OnClick(func() { a.lastActivity = ctx.Now() }).Style(
				s.Position(s.Absolute), s.Top(0), s.Bottom(0), s.Left(0), s.Right(0),
				s.BorderWidth(1), s.Radius(radiusStage),
				s.Dynamic(func() s.Attr {
					th := remotePalette(ctx.Theme().Dark)
					border := th.BorderStrong
					shadow := th.ShadowSoft
					if a.keyboardOpen.Get() {
						border = th.Accent.Alpha(0.45)
						if th.Dark {
							border = s.Hex("#F8FAFC").Alpha(0.22)
						}
					}
					return s.Of(s.Background(th.FloatingBg), s.BorderColor(border), s.Shadow(shadow))
				}),
			)
		})
		ui.DynamicOn(a.composerModeValue, func(mode string) {
			if mode == "keyboard" {
				a.remoteKeyboardDeck(send, size, insets)
			} else {
				a.remoteVoiceDeck(size)
			}
		})
	})
}

func (a *app) remoteVoiceDeck(size ui.Reader[ui.Size]) {
	ctx := ui.Current()
	t := composerStrings(ctx)
	guide := voiceGuideFor(a)
	modeSig := ui.NewSignal(voiceModeIdle)
	dragSig := ui.NewSignal(float32(0))
	var (
		pressing     bool
		holding      bool
		cancelArmed  bool
		pressStarted bool
		pressTapOnly bool
		pointerUsed  bool
		startY       float32
		holdCancel   func()
	)
	stopHoldTimer := func() {
		if holdCancel != nil {
			holdCancel()
			holdCancel = nil
		}
	}
	ui.OnCleanup(stopHoldTimer)

	cancelVoice := func() {
		if a.voiceControls().recording || a.starting {
			a.stopVoice("cancel")
		} else {
			a.pad.send(command{Type: "dictation", Action: "cancel"})
		}
		a.pad.haptic.Light()
	}

	effectiveVoiceMode := func() voiceVisualMode {
		m := modeSig.Peek()
		if m == voiceModeCancel || m == voiceModeHold {
			return m
		}
		state := a.voiceControls()
		if state.recording || state.starting {
			return voiceModeLocked
		}
		return m
	}

	voiceStateLabel := func() string {
		a.revision.Get()
		switch modeSig.Get() {
		case voiceModeCancel:
			return t("releaseCancel")
		case voiceModeHold:
			return t("stop")
		}
		state := a.voiceControls()
		switch {
		case state.recording || state.starting:
			return t("stop")
		case state.skip:
			return t("skip")
		case state.busy:
			if a.caption.Phase == "injecting" {
				return t("inserting")
			}
			return t("transcribing")
		case a.muted:
			return t("mutedTap")
		case !a.hasControl():
			return t("blockedControl")
		case a.window != nil && !a.micLive && a.connected && !a.reconnecting:
			return t("blockedMic")
		default:
			return t("talk")
		}
	}

	ui.Row().KeepFocus().Style(s.Width(s.Fill), s.Align(s.Center), s.Dynamic(func() s.Attr {
		m := composerMetrics(size.Get())
		rowH := m.height - 16
		if m.height <= 80 {
			rowH = m.height - 12
		}
		return s.Of(s.Height(rowH), s.Gap(m.gap))
	})).Children(func() {
		// Left slot (idle only): dedicated 50pt attachment entry (hidden during recording/starting/cancellable).
		watch(a, func() bool {
			state := a.voiceControls()
			return state.recording || state.starting || state.cancellable
		}, func() {
			state := a.voiceControls()
			if state.recording || state.starting || state.cancellable {
				return
			}
			a.voiceAttachButton()
		})

		// Left soft-red Cancel button slides in ONLY during tap-locked or post-release cancellable states,
		// NEVER during hold-to-talk (so the button doesn't jump under the user's holding thumb).
		ui.DynamicOn(func() bool {
			a.revision.Get()
			m := modeSig.Get()
			if m == voiceModeHold || m == voiceModeCancel {
				return false
			}
			state := a.voiceControls()
			return state.recording || state.starting || state.cancellable
		}, func(showCancel bool) {
			if !showCancel {
				return
			}
			slide := ui.NewAnimated(0, ui.Animation{Duration: 150 * time.Millisecond})
			slide.Set(1)
			ui.Box().KeepFocus().Role(ui.RoleButton).Label(t("cancel")).OnClick(func() {
				a.lastActivity = ctx.Now()
				cancelVoice()
			}).Style(
				s.NoShrink(true),
				s.Pressed(s.Scale(.92)),
				ui.Animate(&ui.Transition{Pose: true, Animation: ui.Animation{Duration: 90 * time.Millisecond}}),
				s.Dynamic(func() s.Attr {
					m := composerMetrics(size.Get())
					v := slide.Get()
					return s.Of(s.Width(m.sideSize), s.Height(m.sideSize), s.Translate(-8*(1-v), 0), s.Scale(.78+.22*v))
				}),
			).Draw(func(p *ui.Painter, r ui.Rect) {
				th := remotePalette(p.Theme().Dark)
				p.Fill(r, th.DangerSoft, r.W/2)
				p.Border(r, th.DangerText.Alpha(0.24), 1, r.W/2)
				drawIcon(p, r, "close", th.DangerText)
			})
		})

		// Primary Voice CTA: sole solid brand-blue focal anchor in idle; distinct emerald hold vs teal locked.
		centerBtn := ui.Box().KeepFocus().Role(ui.RoleButton).Label(voiceStateLabel).OnPointer(func(e ui.PointerEvent) {
			a.lastActivity = ctx.Now()
			if e.Kind == ui.PointerPress {
				a.closeHostMenu()
				guide.dismiss(true)
			}
			switch e.Kind {
			case ui.PointerPress:
				pointerUsed = true
				stopHoldTimer()
				state := a.voiceControls()
				if state.busy && !state.skip && !state.recording && !state.starting {
					pressing = false
					return
				}
				pressing = true
				holding = false
				cancelArmed = false
				pressStarted = false
				pressTapOnly = state.recording || state.starting || state.skip
				dragSig.Set(0)
				startY = e.Window.Y
				if !pressTapOnly {
					modeSig.Set(voiceModePressing)
					holdCancel = ctx.After(voiceHoldDelay, func() {
						holdCancel = nil
						if !pressing || holding {
							return
						}
						holding = true
						modeSig.Set(voiceModeHold)
						if a.muted {
							a.setMuted(false)
						}
						a.startVoice()
						pressStarted = a.pendingStart || a.starting || a.voiceControls().recording
					})
				}
			case ui.PointerMove:
				if !pressing || !holding {
					return
				}
				dy := startY - e.Window.Y
				progress := max(float32(0), min(float32(1), dy/voiceCancelDragMin))
				dragSig.Set(progress)
				armed := dy >= voiceCancelDragMin
				if armed != cancelArmed {
					cancelArmed = armed
					if armed {
						modeSig.Set(voiceModeCancel)
						a.pad.haptic.Selection()
					} else {
						modeSig.Set(voiceModeHold)
					}
				}
			case ui.PointerRelease:
				stopHoldTimer()
				if !pressing {
					return
				}
				wasHolding := holding
				wasArmed := cancelArmed
				wasStarted := pressStarted
				wasTapOnly := pressTapOnly
				pressing = false
				holding = false
				cancelArmed = false
				pressStarted = false
				pressTapOnly = false
				dragSig.Set(0)
				modeSig.Set(voiceModeIdle)

				if wasTapOnly {
					state := a.voiceControls()
					switch {
					case state.recording:
						a.stopVoice("stop")
					case state.starting:
						cancelVoice()
					case state.skip:
						a.pad.send(command{Type: "dictation", Action: "skip-polish"})
						a.pad.haptic.Success()
					}
					return
				}
				if !wasHolding {
					guide.recordTapUsed()
					if a.muted {
						a.setMuted(false)
					}
					a.startVoice()
					return
				}
				if wasArmed {
					cancelVoice()
				} else if wasStarted || a.voiceControls().recording || a.starting {
					a.stopVoice("stop")
					guide.recordHoldSent(ctx)
				}
			case ui.PointerCancel:
				stopHoldTimer()
				wasHolding := holding
				wasStarted := pressStarted
				pressing = false
				holding = false
				cancelArmed = false
				pressStarted = false
				pressTapOnly = false
				dragSig.Set(0)
				modeSig.Set(voiceModeIdle)
				if wasHolding && (wasStarted || a.voiceControls().recording || a.starting) {
					cancelVoice()
				}
			}
		}).OnClick(func() {
			if pointerUsed {
				pointerUsed = false
				return
			}
			a.lastActivity = ctx.Now()
			guide.dismiss(true)
			state := a.voiceControls()
			switch {
			case state.recording:
				a.stopVoice("stop")
			case state.starting:
				cancelVoice()
			case state.skip:
				a.pad.send(command{Type: "dictation", Action: "skip-polish"})
				a.pad.haptic.Success()
			case state.busy:
				return
			default:
				guide.recordTapUsed()
				if a.muted {
					a.setMuted(false)
				}
				a.startVoice()
			}
		}).Style(
			s.Grow(1), s.Basis(0), s.Height(s.Fill), s.Radius(radiusPrimary),
			s.Pressed(s.Scale(.975)),
			ui.Animate(&ui.Transition{Pose: true, Animation: ui.Animation{Duration: 90 * time.Millisecond}}),
			s.Dynamic(func() s.Attr {
				a.revision.Get()
				th := remotePalette(ctx.Theme().Dark)
				m := modeSig.Get()
				state := a.voiceControls()
				var attrs []s.Attr
				if m == voiceModeHold || m == voiceModeCancel {
					attrs = append(attrs, s.Translate(0, -4*dragSig.Get()))
				} else if !state.recording && !state.starting && !state.busy && !a.muted && a.hasControl() {
					attrs = append(attrs, s.Shadow(th.ShadowAccent))
				}
				return s.Of(attrs...)
			}),
		).Draw(func(p *ui.Painter, r ui.Rect) {
			th := remotePalette(p.Theme().Dark)
			radius := radiusPrimary
			state := a.voiceControls()
			vMode := effectiveVoiceMode()
			dragP := dragSig.Peek()

			btnBg := th.Accent
			btnBorder := s.Transparent
			btnFg := th.White
			drawBorder := false
			showWave := false
			showStopSquare := false
			showUpArrow := false
			showBreathingRing := false
			showAmbientHalo := false
			var iconKind, mainText, subText string
			subAlpha := float32(0.76)

			switch {
			case vMode == voiceModeCancel:
				btnBg = th.Danger
				iconKind = "close"
				mainText = voiceGuideCopy(ctx, "releaseCancel")
				showAmbientHalo = true
			case vMode == voiceModeHold:
				btnBg = th.LiveHold.MixOklab(th.Danger, dragP)
				showWave = true
				showUpArrow = true
				showAmbientHalo = true
				mainText = voiceGuideCopy(ctx, "releaseSend")
				subText = voiceGuideCopy(ctx, "slideUpCancel")
				subAlpha = 0.86
			case vMode == voiceModeLocked:
				btnBg = th.LiveLocked
				showStopSquare = true
				showWave = true
				showBreathingRing = true
				mainText = voiceGuideCopy(ctx, "tapStop")
				if r.W >= 200 && r.H >= 64 {
					subText = voiceGuideCopy(ctx, "lockedSub")
					subAlpha = 0.78
				}
			case state.skip:
				btnBg = th.SkipBg
				iconKind = "skip"
				mainText = t("skip")
			case state.busy:
				btnBg = th.ControlBg
				btnBorder = th.BorderSubtle
				btnFg = th.Text
				drawBorder = true
				iconKind = "loading"
				if a.caption.Phase == "injecting" {
					mainText = t("inserting")
				} else {
					mainText = t("transcribing")
				}
			case a.muted:
				btnBg = th.DangerSoft
				btnBorder = th.DangerText.Alpha(0.28)
				btnFg = th.DangerText
				drawBorder = true
				iconKind = "mic-off"
				mainText = t("mutedTap")
			case !a.hasControl():
				btnBg = th.ControlBg
				btnBorder = th.DangerText.Alpha(0.38)
				btnFg = th.DangerText
				drawBorder = true
				iconKind = "mic-off"
				mainText = t("blockedControl")
			case a.window != nil && !a.micLive && a.connected && !a.reconnecting:
				btnBg = th.DangerSoft
				btnBorder = th.DangerText.Alpha(0.28)
				btnFg = th.DangerText
				drawBorder = true
				iconKind = "mic-off"
				mainText = t("blockedMic")
			default:
				if vMode == voiceModePressing {
					btnBg = th.AccentPressed
				}
				iconKind = "mic"
				mainText = voiceGuideCopy(ctx, "holdMain")
				if r.H >= 58 {
					subText = voiceGuideCopy(ctx, "holdSub")
					if guide.mastered() {
						subAlpha = 0.56
					}
				}
			}

			// Ambient glow / breathing rings behind the primary pill.
			if showBreathingRing {
				nowSec := float64(p.Now().UnixMilli()%60000) / 1000.0
				pulse := float32(0.5 + 0.5*math.Sin(nowSec*3.4))
				expand := 2.5 + 3.5*pulse
				p.Border(ui.Rect{X: r.X - expand, Y: r.Y - expand, W: r.W + expand*2, H: r.H + expand*2}, btnBg.Alpha(0.34-0.18*pulse), 1.8, radius+expand)
				p.Fill(ui.Rect{X: r.X - 2, Y: r.Y - 2, W: r.W + 4, H: r.H + 4}, btnBg.Alpha(0.18), radius+2)
				p.RepaintNext()
			} else if showAmbientHalo {
				p.Fill(ui.Rect{X: r.X - 3, Y: r.Y - 3, W: r.W + 6, H: r.H + 6}, btnBg.Alpha(0.22), radius+3)
			}

			p.Fill(r, btnBg, radius)
			if drawBorder {
				p.Border(r, btnBorder, 1, radius)
			}

			// Layout icon/stop-square + waveform + single/dual-line text block centered inside r.
			mainFont := s.Of(s.FontSize(15.5), s.FontWeight(s.Semibold), s.MaxLines(1))
			subFont := s.Of(s.FontSize(11), s.FontWeight(s.Medium), s.MaxLines(1))
			if r.W < 190 {
				mainFont = s.Of(s.FontSize(14.5), s.FontWeight(s.Semibold), s.MaxLines(1))
				subFont = s.Of(s.FontSize(10.5), s.FontWeight(s.Medium), s.MaxLines(1))
			}
			const iconSize = float32(20)
			const gap = float32(9)
			leadW := float32(0)
			if showStopSquare {
				leadW = 12 + gap
			} else if iconKind != "" {
				leadW = iconSize + gap
			}
			waveW := float32(0)
			if showWave {
				waveW = 5*3 + 4*3 + gap
			}
			maxTextW := max(float32(36), r.W-leadW-waveW-28)
			mainLayout := ctx.ShapeText(mainText, mainFont, maxTextW)
			textBlockW := mainLayout.Width
			subLayout := mainLayout
			var subArrowW float32
			if subText != "" {
				if showUpArrow {
					subArrowW = 13
				}
				subLayout = ctx.ShapeText(subText, subFont, max(float32(24), maxTextW-subArrowW))
				textBlockW = max(textBlockW, subArrowW+subLayout.Width)
			}

			totalW := leadW + waveW + textBlockW
			x := r.X + (r.W-totalW)/2
			cy := r.Y + r.H/2

			if showStopSquare {
				p.Fill(ui.Rect{X: x, Y: cy - 6, W: 12, H: 12}, btnFg, 3)
				x += 12 + gap
			} else if iconKind != "" {
				drawIcon(p, ui.Rect{X: x, Y: cy - iconSize/2, W: iconSize, H: iconSize}, iconKind, btnFg)
				x += iconSize + gap
			}

			if showWave {
				level := float32(0)
				if a.voiceLevel != nil {
					level = a.voiceLevel.Peek()
				}
				nowSec := float64(p.Now().UnixMilli()%60000) / 1000.0
				for i, w := range voiceWaveWeights {
					amp := float32(0)
					if level > 0.01 {
						shimmer := float32(0.8 + 0.2*math.Sin(nowSec*8.0+float64(i)*1.1))
						amp = min(1, level*w*shimmer)
					} else {
						amp = float32(0.24+0.62*math.Abs(math.Sin(nowSec*4.2+float64(i)*0.78))) * w
					}
					bh := 5 + amp*15
					p.Fill(ui.Rect{X: x + float32(i)*6, Y: cy - bh/2, W: 3, H: bh}, btnFg, 1.5)
				}
				x += waveW
				p.RepaintNext()
			}

			if subText == "" {
				p.Text(mainLayout, x, cy-mainLayout.Height/2, btnFg)
			} else {
				const lineGap = float32(2)
				blockH := mainLayout.Height + lineGap + subLayout.Height
				topY := cy - blockH/2
				p.Text(mainLayout, x, topY, btnFg)
				subY := topY + mainLayout.Height + lineGap
				subCol := btnFg.Alpha(subAlpha)
				subX := x
				if showUpArrow {
					drawIcon(p, ui.Rect{X: subX - 1, Y: subY + (subLayout.Height-11)/2, W: 11, H: 11}, "arrow-up", subCol)
					subX += subArrowW
				}
				p.Text(subLayout, subX, subY, subCol)
			}
		})
		ui.Watch(a.revision.Get, func(_, _ int) { centerBtn.Repaint() })
		ui.Watch(modeSig.Get, func(_, _ voiceVisualMode) { centerBtn.Repaint() })
		ui.Watch(dragSig.Get, func(_, _ float32) { centerBtn.Repaint() })
		if a.voiceLevel != nil {
			ui.Watch(a.voiceLevel.Get, func(_, _ float32) { centerBtn.Repaint() })
		}

		// Right slot: restrained neutral Enter key (~27% width, dimmer than the primary Voice CTA).
		watch(a, func() bool {
			state := a.voiceControls()
			return state.recording || state.starting || state.cancellable
		}, func() {
			state := a.voiceControls()
			if state.recording || state.starting || state.cancellable {
				return
			}
			var (
				pressing    bool
				longPressed bool
				pointerUsed bool
				holdCancel  func()
			)
			stopEnterHold := func() {
				if holdCancel != nil {
					holdCancel()
					holdCancel = nil
				}
			}
			ui.OnCleanup(stopEnterHold)
			sendEnter := func() {
				a.closeHostMenu()
				if a.pad.send(command{Type: "key", Key: "enter", Modifiers: a.activeModifiers()}) {
					a.consumeOnceModifiers()
				}
				a.pad.haptic.Light()
			}
			enterBtn := ui.Box().KeepFocus().Role(ui.RoleButton).Label(t("return")).OnPointer(func(e ui.PointerEvent) {
				a.lastActivity = ctx.Now()
				switch e.Kind {
				case ui.PointerPress:
					pointerUsed = true
					a.closeHostMenu()
					stopEnterHold()
					pressing = true
					longPressed = false
					holdCancel = ctx.After(toolbarHoldDelay, func() {
						holdCancel = nil
						if !pressing {
							return
						}
						longPressed = true
						if a.tools == "回车" {
							a.setTools("")
						} else {
							a.setTools("回车")
						}
						a.pad.haptic.Medium()
					})
				case ui.PointerRelease:
					stopEnterHold()
					if !pressing {
						return
					}
					wasLong := longPressed
					pressing = false
					longPressed = false
					if !wasLong {
						sendEnter()
					}
				case ui.PointerCancel:
					stopEnterHold()
					pressing = false
					longPressed = false
				}
			}).OnClick(func() {
				if pointerUsed {
					pointerUsed = false
					return
				}
				a.lastActivity = ctx.Now()
				sendEnter()
			}).Style(
				s.Width(76), s.Basis(76), s.Grow(0), s.NoShrink(true), s.Height(s.Fill),
				s.Pressed(s.Scale(.95)),
				ui.Animate(&ui.Transition{Pose: true, Animation: ui.Animation{Duration: 90 * time.Millisecond}}),
			).Draw(func(p *ui.Painter, r ui.Rect) {
				th := remotePalette(p.Theme().Dark)
				radius := radiusPrimary
				active := a.tools == "回车"
				bg := th.ControlBg
				fg := th.Text
				border := th.BorderSubtle
				if active {
					bg = th.AccentSoft
					fg = th.AccentText
					border = th.Accent.Alpha(0.42)
				}
				p.Fill(r, bg, radius)
				p.Border(r, border, 1, radius)
				drawIcon(p, r, "enter-lg", fg)
				if !active {
					p.FillPath(new(ui.Path).Circle(r.X+r.W-holdDotInsetEnter, r.Y+r.H-holdDotInsetEnter, holdDotRadius), th.TextMuted.Alpha(holdDotAlpha))
				}
			})
			ui.Watch(a.toolsSig.Get, func(_, _ string) { enterBtn.Repaint() })
		})
	})
}

func (a *app) voiceAttachButton() {
	ctx := ui.Current()
	t := composerStrings(ctx)
	type attachState struct {
		transferring bool
		index        int
		total        int
		activeTool   bool
		dark         bool
	}
	ui.DynamicOn(func() attachState {
		a.revision.Get()
		active, idx, total := a.transferProgress()
		toolOpen := a.toolsSig != nil && a.toolsSig.Get() == "传图/文件"
		return attachState{
			transferring: active,
			index:        idx,
			total:        total,
			activeTool:   toolOpen,
			dark:         ctx.Theme().Dark,
		}
	}, func(st attachState) {
		th := remotePalette(st.dark)
		if st.transferring {
			ui.Box().KeepFocus().Role(ui.RoleButton).Label("取消发送文件").OnClick(func() {
				a.lastActivity = ctx.Now()
				if a.pad.haptic != nil {
					a.pad.haptic.Selection()
				}
				a.cancelAllTransfers()
				a.refresh()
			}).Style(
				s.Width(50), s.Basis(50), s.Grow(0), s.NoShrink(true), s.Height(s.Fill),
				s.Radius(radiusPrimary), s.Background(th.AccentSoft),
				s.BorderWidth(1), s.BorderColor(th.Accent.Alpha(0.42)),
				s.Align(s.Center), s.Justify(s.Center),
				s.Pressed(s.Scale(.94)),
				ui.Animate(&ui.Transition{Pose: true, Animation: ui.Animation{Duration: 90 * time.Millisecond}}),
			).Children(func() {
				ui.Column().Style(s.Align(s.Center), s.Justify(s.Center), s.Gap(2)).Children(func() {
					ui.Box().Style(s.Width(16), s.Height(16), s.NoShrink(true)).Draw(func(p *ui.Painter, r ui.Rect) {
						drawIcon(p, r, "close", th.AccentText)
					})
					if st.total > 1 {
						ui.Text(fmt.Sprintf("%d/%d", max(1, st.index), st.total)).Style(
							s.FontSize(11), s.FontWeight(s.Bold), s.TextColor(th.AccentText), s.MaxLines(1),
						)
					}
				})
			})
			return
		}

		bg := th.ControlBg
		border := th.BorderSubtle
		fg := th.Text
		if st.activeTool {
			bg = th.AccentSoft
			border = th.Accent.Alpha(0.42)
			fg = th.AccentText
		}
		ui.Box().KeepFocus().Role(ui.RoleButton).Label(t("attach")).OnClick(func() {
			a.lastActivity = ctx.Now()
			a.closeHostMenu()
			if a.tools == "传图/文件" {
				a.setTools("")
			} else {
				a.setTools("传图/文件")
			}
			if a.pad.haptic != nil {
				a.pad.haptic.Selection()
			}
		}).Style(
			s.Width(50), s.Basis(50), s.Grow(0), s.NoShrink(true), s.Height(s.Fill),
			s.Radius(radiusPrimary), s.Background(bg),
			s.BorderWidth(1), s.BorderColor(border),
			s.Align(s.Center), s.Justify(s.Center),
			s.Pressed(s.Scale(.94)),
			ui.Animate(&ui.Transition{Pose: true, Animation: ui.Animation{Duration: 90 * time.Millisecond}}),
		).Draw(func(p *ui.Painter, r ui.Rect) {
			drawIcon(p, r, "paperclip", fg)
		})
	})
}

func (a *app) remoteKeyboardDeck(send func(), size ui.Reader[ui.Size], insets ui.Reader[ui.Insets]) {
	ui.Column().Style(s.Width(s.Fill), s.Align(s.Stretch)).Children(func() {
		ui.DynamicOn(a.activeKeyboardSource, func(source string) {
			if source == keyboardSourceBuiltin {
				a.remoteBuiltinKeyboardDeck(send, size, insets)
				return
			}
			a.remoteSystemKeyboardDeck(send, size, insets)
		})
	})
}

func (a *app) remoteBuiltinKeyboardDeck(send func(), size ui.Reader[ui.Size], insets ui.Reader[ui.Insets]) {
	ctx := ui.Current()
	t := composerStrings(ctx)
	a.inputMirrorKeyboardBar()
	notice := ui.NewSignal("")
	var cancel func()
	ui.OnCleanup(func() {
		if cancel != nil {
			cancel()
		}
	})
	paste := func() {
		a.lastActivity = ctx.Now()
		if a.isComposingInput() {
			return
		}
		if a.pad.haptic != nil {
			a.pad.haptic.Selection()
		}
		value := ctx.Clipboard().Text()
		if value == "" {
			notice.Set(t("empty"))
			if cancel != nil {
				cancel()
			}
			cancel = ctx.After(1600*time.Millisecond, func() { notice.Set("") })
			return
		}
		if a.isMirrorEditing() {
			a.builtinMirrorInsert(value)
			return
		}
		if a.sendDirectTextChunks(value) {
			a.setBuiltinLastSent(value)
			if a.pad.haptic != nil {
				a.pad.haptic.Success()
			}
		}
	}

	// Compact status / mirror preview strip (no OS keyboard focus).
	// When secure input or screen-locked banner is already shown above, suppress
	// the redundant secondary status text unless modifiers or preedit are active.
	statusStrip := ui.Box().KeepFocus().Style(s.Width(s.Fill), s.Align(s.Stretch), s.Justify(s.Center))
	a.attachSwipeDownDismiss(statusStrip)
	statusStrip.Children(func() {
		ui.DynamicOn(func() [5]string {
			a.revision.Get()
			if a.mirrorTick != nil {
				a.mirrorTick.Get()
			}
			preedit := ""
			if a.builtinPreedit != nil {
				preedit = a.builtinPreedit.Get()
			}
			lastSent := ""
			if a.builtinLastSent != nil {
				lastSent = a.builtinLastSent.Get()
			}
			mirrorText := ""
			mirrorState := "direct"
			if a.mirror.screenLocked {
				mirrorState = "locked"
			} else if a.isMirrorEditing() {
				mirrorState = "mirror"
				if a.text != nil {
					mirrorText = a.text.Get()
				}
			} else if a.isMirrorActive() && a.mirror.state.Secure {
				mirrorState = "secure"
			}
			return [5]string{mirrorState, mirrorText, preedit, lastSent, a.modifierHint()}
		}, func(st [5]string) {
			th := remotePalette(ctx.Theme().Dark)
			mirrorState, mirrorText, preedit, lastSent, mods := st[0], st[1], st[2], st[3], st[4]
			if (mirrorState == "secure" || mirrorState == "locked") && mods == "" && preedit == "" {
				return
			}
			ui.Box().KeepFocus().Style(s.Width(s.Fill), s.MinHeight(26), s.Padding(2, 2, 4, 2), s.Align(s.Stretch), s.Justify(s.Center)).Children(func() {
				switch {
				case mods != "":
					ui.Text(t("armed", mods)).Style(s.Width(s.Fill), s.FontSize(14), s.FontWeight(s.Semibold), s.TextColor(th.AccentText), s.MaxLines(1), s.SingleLine(true), s.Ellipsis("…"))
				case mirrorState == "mirror":
					display := mirrorText
					if preedit != "" {
						if display != "" {
							display += " " + preedit
						} else {
							display = preedit
						}
					}
					if display == "" {
						ui.Text(t("hint")).Style(s.Width(s.Fill), s.FontSize(15), s.TextColor(th.TextMuted), s.MaxLines(1))
					} else {
						ui.Text(display).Style(s.Width(s.Fill), s.FontSize(15), s.LineHeight(1.35), s.TextColor(th.Text), s.MaxLines(3), s.Ellipsis("…"))
					}
				case preedit != "":
					ui.Text(preedit).Style(s.Width(s.Fill), s.FontSize(15), s.FontWeight(s.Medium), s.TextColor(th.AccentText), s.MaxLines(1), s.SingleLine(true), s.Ellipsis("…"))
				case lastSent != "":
					ui.Text(t("directSent", lastSent)).Style(s.Width(s.Fill), s.FontSize(13.5), s.TextColor(th.TextMuted), s.MaxLines(1), s.SingleLine(true), s.Ellipsis("…"))
				default:
					ui.Text(t("directHint")).Style(s.Width(s.Fill), s.FontSize(13.5), s.TextColor(th.TextMuted), s.MaxLines(1))
				}
			})
		})
	})

	ui.Row().Style(s.Width(s.Fill), s.AlignSelf(s.Stretch), s.Align(s.Center), s.Dynamic(func() s.Attr {
		m := composerMetrics(size.Get())
		return s.Of(s.Margin(0, m.kbdMarginRight, m.kbdMarginBot, m.kbdMarginLeft), s.Height(m.kbdRowH))
	})).Children(func() {
		ui.Box().KeepFocus().Role(ui.RoleButton).Label(t("hide")).OnClick(func() {
			a.lastActivity = ctx.Now()
			a.dismissKeyboard()
			if a.pad.haptic != nil {
				a.pad.haptic.Selection()
			}
		}).Style(composerTarget()).Draw(func(p *ui.Painter, r ui.Rect) {
			th := remotePalette(p.Theme().Dark)
			p.Fill(ui.Rect{X: r.X + 2, Y: r.Y + 2, W: 40, H: 40}, th.AccentSoft, radiusControl)
			drawIcon(p, r, "keyboard-down", th.AccentText)
		})
		ui.Row().KeepFocus().Style(s.Grow(1), s.Basis(0), s.Height(44), s.Align(s.Center)).Children(func() {
			ui.DynamicOn(func() bool { return ctx.Theme().Dark }, func(dark bool) {
				th := remotePalette(dark)
				composerButton(t("paste"), "clipboard-paste", th.TextMuted, s.Transparent, paste)
				a.attachmentButton(th.TextMuted)
				composerButton(t("switchSystemKeyboard"), "globe", th.TextMuted, s.Transparent, func() {
					a.switchKeyboardSource(keyboardSourceSystem)
				})
				ui.Box().Style(s.Grow(1))
				a.micButtons(dark)
				ui.Box().Style(s.Width(4))
				white := s.Hex("#FFFFFF")
				ui.Box().Role(ui.RoleButton).Label(t("return")).OnClick(send).Style(composerTarget()).Draw(func(p *ui.Painter, r ui.Rect) {
					circle := ui.Rect{X: r.X + 2, Y: r.Y + 2, W: 40, H: 40}
					p.Fill(circle, composerColor(dark, "#4E7BF0", "#3969E9"), 20)
					drawIcon(p, r, "enter", white)
				})
			})
		})
	})
	ui.Show(func() bool { return notice.Get() != "" }, func() {
		ui.Text(notice.Get).KeepFocus().Style(
			s.Position(s.Absolute), s.Bottom(s.Percent(100)), s.Translate(0, -44), s.Left(12),
			s.FontSize(13), s.Padding(6, 10),
			s.Background(slateFloatingBg), s.TextColor(slateText),
			s.BorderWidth(1), s.BorderColor(slateBorderStrong), s.Radius(radiusControl),
		)
	})
}

func (a *app) remoteSystemKeyboardDeck(send func(), size ui.Reader[ui.Size], insets ui.Reader[ui.Insets]) {
	ctx := ui.Current()
	t := composerStrings(ctx)
	a.inputMirrorKeyboardBar()
	editor := ui.TextAreaBase(a.text).Lines(1, 4).Placeholder(func() string {
		if mods := a.modifierHint(); mods != "" {
			return t("armed", mods)
		}
		return t("hint")
	})
	a.editor = editor
	wantFocus := a.pendingKeyboardFocus
	a.pendingKeyboardFocus = false
	focus := ui.NewSignal(wantFocus)
	if a.isMirrorEditing() && a.mirror.hasSelection {
		start, end := clampRuneSelection(a.text.Peek(), a.mirror.state.SelStart, a.mirror.state.SelEnd)
		editor.SetTextSelection(start, end)
	} else if wantFocus {
		end := utf8.RuneCountInString(a.text.Peek())
		editor.SetTextSelection(end, end)
	}
	a.bindKeyboardFocus(ctx, editor, focus)
	pasting := false
	previous := a.text.Peek()
	ui.Watch(a.text.Get, func(text, _ string) {
		previous = text
		a.lastActivity = ctx.Now()
	})
	editor.OnChange(func() {
		a.lastActivity = ctx.Now()
		if !pasting {
			a.shortcut(previous)
		}
		a.onMirrorEditorChange(editor)
	}).OnPaste(func(string) bool {
		a.lastActivity = ctx.Now()
		return false
	}).OnSubmit(func() {
		a.lastActivity = ctx.Now()
		send()
	}).OnTextKey(func(key ui.TextKey) bool {
		a.lastActivity = ctx.Now()
		if key.Key == ui.KeyEnter && key.Mods&ui.Ctrl != 0 {
			send()
			return true
		}
		return false
	}).Label(t("field")).FocusBind(focus, true).FocusRing(false).Style(s.Width(s.Fill), s.MinHeight(28), s.FontSize(16), s.LineHeight(1.4), s.Dynamic(func() s.Attr {
		th := remotePalette(ctx.Theme().Dark)
		limit := float32(92)
		a.revision.Get()
		if a.desktop.open && a.keyboardOpen.Get() {
			in := insets.Get()
			const reserved = 40 + 36 + 66 + 34 + 132
			limit = max(28, min(limit, size.Get().Height-in.Top-in.Bottom-reserved))
		}
		return s.Of(s.MaxHeight(limit), s.TextColor(th.Text), s.PlaceholderColor(th.TextMuted))
	}))
	notice := ui.NewSignal("")
	var cancel func()
	ui.OnCleanup(func() {
		if cancel != nil {
			cancel()
		}
	})
	paste := func() {
		a.lastActivity = ctx.Now()
		if editor.Composing() {
			return
		}
		a.pad.haptic.Selection()
		value := ctx.Clipboard().Text()
		if value == "" {
			notice.Set(t("empty"))
			if cancel != nil {
				cancel()
			}
			cancel = ctx.After(1600*time.Millisecond, func() { notice.Set("") })
			return
		}
		start, end := editor.TextSelection()
		if !editor.Focused() {
			start = utf8.RuneCountInString(a.text.Peek())
			end = start
		}
		pasting = true
		editor.ReplaceText(start, end, value)
		pasting = false
	}
	ui.Row().Style(s.Width(s.Fill), s.AlignSelf(s.Stretch), s.Align(s.Center), s.Dynamic(func() s.Attr {
		m := composerMetrics(size.Get())
		return s.Of(s.Margin(0, m.kbdMarginRight, m.kbdMarginBot, m.kbdMarginLeft), s.Height(m.kbdRowH))
	})).Children(func() {
		ui.Box().KeepFocus().Role(ui.RoleButton).Label(func() string {
			if a.keyboardOpen.Get() {
				return t("hide")
			}
			return t("show")
		}).OnClick(func() {
			a.lastActivity = ctx.Now()
			if a.keyboardOpen.Peek() {
				a.dismissKeyboard()
			} else {
				editor.Focus()
			}
			a.pad.haptic.Selection()
		}).Style(composerTarget()).Draw(func(p *ui.Painter, r ui.Rect) {
			th := remotePalette(p.Theme().Dark)
			if !a.keyboardOpen.Get() {
				drawIcon(p, r, "keyboard", th.TextMuted)
				return
			}
			p.Fill(ui.Rect{X: r.X + 2, Y: r.Y + 2, W: 40, H: 40}, th.AccentSoft, radiusControl)
			drawIcon(p, r, "keyboard-down", th.AccentText)
		})
		ui.Row().KeepFocus().Style(s.Grow(1), s.Basis(0), s.Height(44), s.Align(s.Center)).Children(func() {
			ui.DynamicOn(func() bool { return ctx.Theme().Dark }, func(dark bool) {
				th := remotePalette(dark)
				composerButton(t("paste"), "clipboard-paste", th.TextMuted, s.Transparent, paste)
				a.attachmentButton(th.TextMuted)
				if a.builtinKeyboardSupported {
					composerButton(t("switchBuiltinKeyboard"), "globe", th.AccentText, th.AccentSoft, func() {
						a.switchKeyboardSource(keyboardSourceBuiltin)
					})
				}
				ui.Box().Style(s.Grow(1))
				a.micButtons(dark)
				ui.Box().Style(s.Width(4))
				a.primaryButton(editor, dark, send)
			})
		})
	})
	ui.Show(func() bool { return notice.Get() != "" }, func() {
		ui.Text(notice.Get).KeepFocus().Style(
			s.Position(s.Absolute), s.Bottom(s.Percent(100)), s.Translate(0, -44), s.Left(12),
			s.FontSize(13), s.Padding(6, 10),
			s.Background(slateFloatingBg), s.TextColor(slateText),
			s.BorderWidth(1), s.BorderColor(slateBorderStrong), s.Radius(radiusControl),
		)
	})
}
