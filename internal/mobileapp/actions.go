package mobileapp

import (
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const toolbarHoldDelay = 320 * time.Millisecond

func (remote *app) actions() {
	t := composerStrings(ui.Current())
	ctx := ui.Current()
	keyBorder := func() s.Attr {
		if ctx.Theme().Dark {
			return s.Of()
		}
		return s.Of(s.BorderWidth(1), s.BorderColor(s.Hex("#0F172A").Alpha(.10)))
	}
	shortcut := s.Of(s.Width(34), s.NoShrink(true), s.Grow(0), s.Basis(34), s.Dynamic(keyBorder))
	subKeyBg := func() s.Color {
		return composerColor(ctx.Theme().Dark, "#262E3D", "#EEF2F7")
	}
	subKeyFg := func() s.Color {
		return composerColor(ctx.Theme().Dark, "#F1F5F9", "#0F172A")
	}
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
			s.Height(38), s.Grow(1), s.Basis(0), s.Padding(0, 4),
			s.Radius(11), s.Align(s.Center), s.Justify(s.Center),
			s.FontSize(13.5), s.FontWeight(s.Semibold), s.TextAlign(s.Center), s.LineHeight(1.1),
			s.Pressed(s.Scale(.94)),
			ui.Animate(&ui.Transition{Pose: true, Animation: ui.Animation{Duration: 90 * time.Millisecond}}),
			s.Dynamic(func() s.Attr {
				return s.Of(s.Background(subKeyBg()), s.TextColor(subKeyFg()))
			}),
		).Children(func() {
			ui.Text(title).Style(s.MaxLines(1), s.TextAlign(s.Center))
		})
	}
	subIconText := func(title, icon string, grow float32, action func()) ui.Element {
		return ui.Box().KeepFocus().Role(ui.RoleButton).Label(title).OnClick(func() {
			remote.lastActivity = ctx.Now()
			action()
		}).Style(
			s.Height(38), s.Grow(grow), s.Basis(0), s.Padding(0, 6),
			s.Radius(11), s.Align(s.Center), s.Justify(s.Center),
			s.Pressed(s.Scale(.94)),
			ui.Animate(&ui.Transition{Pose: true, Animation: ui.Animation{Duration: 90 * time.Millisecond}}),
			s.Dynamic(func() s.Attr {
				return s.Of(s.Background(subKeyBg()), s.TextColor(subKeyFg()))
			}),
		).Children(func() {
			ui.Row().Style(s.Align(s.Center), s.Justify(s.Center), s.Gap(4)).Children(func() {
				ui.Box().Style(s.Width(16), s.Height(16), s.NoShrink(true)).Draw(func(p *ui.Painter, r ui.Rect) {
					drawIcon(p, r, icon, subKeyFg())
				})
				ui.Text(title).Style(s.FontSize(13), s.FontWeight(s.Semibold), s.MaxLines(1))
			})
		})
	}
	subIconOnly := func(label, icon string, action func()) ui.Element {
		return ui.Box().KeepFocus().Role(ui.RoleButton).Label(label).OnClick(func() {
			remote.lastActivity = ctx.Now()
			action()
		}).Style(
			s.Height(38), s.Grow(1), s.Basis(0), s.Radius(11),
			s.Align(s.Center), s.Justify(s.Center),
			s.Pressed(s.Scale(.94)),
			ui.Animate(&ui.Transition{Pose: true, Animation: ui.Animation{Duration: 90 * time.Millisecond}}),
			s.Dynamic(func() s.Attr {
				return s.Of(s.Background(subKeyBg()))
			}),
		).Draw(func(p *ui.Painter, r ui.Rect) {
			drawIcon(p, r, icon, subKeyFg())
		})
	}
	subClose := func() ui.Element {
		return ui.Box().KeepFocus().Role(ui.RoleButton).Label(t("close")).OnClick(func() {
			remote.lastActivity = ctx.Now()
			remote.setTools("")
			remote.pad.haptic.Selection()
		}).Style(
			s.Height(38), s.Width(38), s.Basis(38), s.Grow(0), s.NoShrink(true),
			s.Radius(11), s.Align(s.Center), s.Justify(s.Center),
			s.Pressed(s.Scale(.92)),
			ui.Animate(&ui.Transition{Pose: true, Animation: ui.Animation{Duration: 90 * time.Millisecond}}),
			s.Dynamic(func() s.Attr {
				return s.Of(s.Background(subKeyBg()))
			}),
		).Draw(func(p *ui.Painter, r ui.Rect) {
			drawIcon(p, r, "close", s.Palette.TextMuted)
		})
	}
	kbdKey := func(title, name string) ui.Element {
		return button(title, func() {
			mods := remote.activeModifiers()
			if remote.pad.send(command{Type: "key", Key: name, Modifiers: mods}) {
				remote.pad.haptic.Selection()
				remote.consumeOnceModifiers()
			}
		}).Style(s.Height(34), s.Padding(0), s.MinWidth(34), s.Radius(10))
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
			s.Radius(10), s.Align(s.Center), s.Justify(s.Center),
			s.Pressed(s.Scale(.94)),
			ui.Animate(&ui.Transition{Pose: true, Animation: ui.Animation{Duration: 90 * time.Millisecond}}),
			s.Dynamic(func() s.Attr {
				if remote.toolsSig.Get() == "导航" {
					return s.Of(s.Background(accent))
				}
				return s.Of(s.Background(s.Palette.Surface), keyBorder())
			}),
		).Draw(func(p *ui.Painter, r ui.Rect) {
			fg := s.Palette.Text
			if remote.tools == "导航" {
				fg = s.RGB(255, 255, 255)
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
			s.Radius(10), s.Align(s.Center), s.Justify(s.Center),
			s.Pressed(s.Scale(.94)),
			ui.Animate(&ui.Transition{Pose: true, Animation: ui.Animation{Duration: 90 * time.Millisecond}}),
			s.Dynamic(func() s.Attr {
				if activeCheck(remote.toolsSig.Get()) {
					return s.Of(s.Background(accent))
				}
				return s.Of(s.Background(s.Palette.Surface), keyBorder())
			}),
		).Draw(func(p *ui.Painter, r ui.Rect) {
			active := activeCheck(remote.tools)
			fg := s.Palette.Text
			if active {
				fg = s.RGB(255, 255, 255)
			}
			if icon != "" {
				drawIcon(p, r, icon, fg)
			} else {
				layout := ctx.ShapeText(label, s.Of(s.FontSize(13), s.FontWeight(s.Semibold), s.MaxLines(1)), r.W)
				p.Text(layout, r.X+(r.W-layout.Width)/2, r.Y+(r.H-layout.Height)/2, fg)
			}
			if !active {
				p.FillPath(new(ui.Path).Circle(r.X+r.W-5.5, r.Y+r.H-5.5, 1.35), s.Palette.TextMuted.Alpha(.42))
			}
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
							btn := button(title, func() { remote.tapModifier(mod) }).Label(label).Style(shortcut, s.MinWidth(34), s.Height(34), s.Padding(0), s.Radius(10))
							switch state {
							case "locked":
								btn.Style(s.Background(accent), s.TextColor(s.Hex("#ffffff")))
							case "once":
								btn.Style(s.Background(accent.Alpha(.2)), s.TextColor(composerColor(ui.Current().Theme().Dark, "#7D9EFF", "#3969E9")))
							}
						})
					}
					ui.Box().Style(s.Width(1), s.NoShrink(true), s.Height(18), s.Background(s.Palette.TextMuted.Alpha(.4)))
					kbdKey("Tab", "tab").Style(shortcut, s.FontSize(13))
					kbdKey("Esc", "escape").Style(shortcut, s.FontSize(13))
					remote.backspaceButton(false).Style(shortcut)
					kbdKey("←", "left").Style(shortcut)
					kbdKey("↑", "up").Style(shortcut)
					kbdKey("↓", "down").Style(shortcut)
					kbdKey("→", "right").Style(shortcut)
				})
				return
			}
			// Voice mode high-frequency 5-key row: [ ⌨ ] [ ✛ ] [ ⌫· ] [ Esc· ] [ ⌘ ]
			ui.Row().Style(s.Width(s.Fill), s.Height(36), s.Gap(5), s.Align(s.Center)).Children(func() {
				remote.keyboardToggleButton().Style(s.Dynamic(keyBorder))
				toggleNav()
				holdKeyButton("⌫", "backspace", "删除", func(tool string) bool { return tool == "删除" }, func() {
					sendKey("backspace")
				})
				holdKeyButton("Esc", "", "退出", func(tool string) bool { return tool == "退出" || tool == "音量" || tool == "桌面" }, func() {
					sendKey("escape")
				})
				ui.Box().KeepFocus().Role(ui.RoleButton).Label("⌘").OnClick(func() {
					remote.lastActivity = ctx.Now()
					remote.tapVoiceCommandKey()
				}).Style(
					s.Height(34), s.Grow(1), s.Basis(0),
					s.Radius(10), s.Align(s.Center), s.Justify(s.Center),
					s.FontSize(14), s.FontWeight(s.Semibold), s.TextAlign(s.Center), s.LineHeight(1.1),
					s.Pressed(s.Scale(.94)),
					ui.Animate(&ui.Transition{Pose: true, Animation: ui.Animation{Duration: 90 * time.Millisecond}}),
					s.Dynamic(func() s.Attr {
						remote.revision.Get()
						switch remote.modifierState("cmd") {
						case "locked":
							return s.Of(s.Background(accent), s.TextColor(s.Hex("#ffffff")))
						case "once":
							return s.Of(s.Background(accent.Alpha(.2)), s.TextColor(composerColor(ctx.Theme().Dark, "#7D9EFF", "#3969E9")))
						default:
							return s.Of(s.Background(s.Palette.Surface), s.TextColor(s.Palette.Text), keyBorder())
						}
					}),
				).Children(func() {
					watch(remote, func() string { return remote.modifierState("cmd") }, func() {
						title := "⌘"
						if remote.modifierState("cmd") == "locked" {
							title = "⌘·"
						}
						ui.Text(title).Style(s.MaxLines(1), s.TextAlign(s.Center))
					})
				})
			})
		})
		ui.DynamicOn(remote.toolsSig.Get, func(tool string) {
			if tool == "" {
				return
			}
			enter := ui.NewAnimated(0, ui.Animation{Duration: 130 * time.Millisecond})
			enter.Set(1)
			ui.Column().KeepFocus().Style(
				s.Position(s.Absolute), s.Bottom(42), s.Left(0), s.Right(0),
				s.Padding(5), s.Radius(16), s.BorderWidth(1),
				s.Dynamic(func() s.Attr {
					dark := ctx.Theme().Dark
					bg := composerColor(dark, "#1B2029", "#FFFFFF")
					border := composerColor(dark, "#F8FAFC", "#0F172A").Alpha(.11)
					shadow := s.BoxShadow{Y: 4, Blur: 16, Color: s.Hex("#0F172A").Alpha(.12)}
					if dark {
						shadow = s.BoxShadow{Y: 6, Blur: 20, Color: s.Hex("#000000").Alpha(.42)}
					}
					v := enter.Get()
					return s.Of(s.Background(bg), s.BorderColor(border), s.Shadow(shadow), s.Opacity(v), s.Translate(0, 8*(1-v)))
				}),
			).Children(func() {
				subRow := func(content func()) {
					ui.Row().KeepFocus().Style(s.Width(s.Fill), s.Gap(5), s.Align(s.Center), s.NoShrink(true)).Children(content)
				}
				switch tool {
				case "导航":
					subRow(func() {
						subKey("←", func() { sendKey("left") })
						subKey("↑", func() { sendKey("up") })
						subKey("↓", func() { sendKey("down") })
						subKey("→", func() { sendKey("right") })
						subKey("Tab", func() { sendKey("tab") })
						subClose()
					})
				case "删除":
					subRow(func() {
						styleSub := func(el ui.Element) ui.Element {
							return el.KeepFocus().Style(
								s.Height(38), s.Radius(11), s.FontSize(13.5), s.Padding(0, 4),
								s.Pressed(s.Scale(.94)),
								ui.Animate(&ui.Transition{Pose: true, Animation: ui.Animation{Duration: 90 * time.Millisecond}}),
								s.Dynamic(func() s.Attr {
									return s.Of(s.Background(subKeyBg()), s.TextColor(subKeyFg()))
								}),
							)
						}
						styleSub(remote.repeatKeyButton("del-word", "⌥⌫", "backspace", false, "opt"))
						styleSub(remote.repeatKeyButton("del-line", "⌘⌫", "backspace", false, "cmd"))
						styleSub(remote.repeatKeyButton("del-fwd", "⌦", "delete", false))
						subKey(t("clear"), func() {
							remote.pad.send(command{Type: "key", Key: "a", Modifiers: []string{"cmd"}})
							remote.pad.send(command{Type: "key", Key: "backspace"})
							remote.pad.haptic.Medium()
						}).Style(s.Dynamic(func() s.Attr {
							return s.TextColor(composerColor(ctx.Theme().Dark, "#FB7185", "#DC2626"))
						}))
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
					}
					subRow(func() {
						subKey("⌘C", func() { sendCmdSubKey("c", "cmd") }).Style(s.FontSize(12.5), s.Padding(0, 2))
						subKey("⌘V", func() { sendCmdSubKey("v", "cmd") }).Style(s.FontSize(12.5), s.Padding(0, 2))
						subKey("⌘A", func() { sendCmdSubKey("a", "cmd") }).Style(s.FontSize(12.5), s.Padding(0, 2))
						subKey("⌘Z", func() { sendCmdSubKey("z", "cmd") }).Style(s.FontSize(12.5), s.Padding(0, 2))
						subKey("⇧⌘Z", func() { sendCmdSubKey("z", "shift", "cmd") }).Style(s.Grow(1.22), s.FontSize(12), s.Padding(0, 2))
						subKey("⌘W", func() { sendCmdSubKey("w", "cmd") }).Style(s.FontSize(12.5), s.Padding(0, 2))
						subClose()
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
								remote.pad.send(command{Type: "media", Action: act})
								remote.pad.haptic.Selection()
							})
						}
						subClose()
					})
				case "传图/文件":
					row(func() {
						button(t("photos"), func() { remote.transfer(true) })
						button(t("files"), func() { remote.transfer(false) })
						subClose()
					})
				}
			})
		})
	})
	remote.composer()
}
