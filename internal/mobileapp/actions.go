package mobileapp

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (remote *app) actions() {
	t := composerStrings(ui.Current())
	ctx := ui.Current()
	shortcut := s.Of(s.Width(34), s.NoShrink(true), s.Grow(0), s.Basis(34), s.Dynamic(func() s.Attr {
		if ctx.Theme().Dark {
			return s.Of()
		}
		return s.Of(s.BorderWidth(1), s.BorderColor(s.Hex("#0F172A").Alpha(.12)))
	}))
	key := func(title, name string, modifiers ...string) {
		button(title, func() {
			remote.pad.send(command{Type: "key", Key: name, Modifiers: modifiers})
			remote.pad.haptic.Light()
		})
	}
	kbdKey := func(title, name string) ui.Element {
		return button(title, func() {
			mods := remote.activeModifiers()
			remote.pad.send(command{Type: "key", Key: name, Modifiers: mods})
			remote.pad.haptic.Selection()
			remote.consumeOnceModifiers()
		}).Style(s.Height(34), s.Padding(0), s.MinWidth(34), s.Radius(10))
	}
	toggleIcon := func(name, icon string) ui.Element {
		btn := ui.Box().Role(ui.RoleButton).Label(name).OnClick(func() {
			if remote.tools == name {
				remote.setTools("")
			} else {
				remote.setTools(name)
			}
			remote.pad.haptic.Selection()
		}).Style(
			s.Height(34), s.Grow(1), s.Basis(0),
			s.Background(s.Palette.Surface), s.Radius(10),
			s.Align(s.Center), s.Justify(s.Center),
		)
		btn.Style(s.Dynamic(func() s.Attr {
			if remote.toolsSig.Get() == name {
				return s.Background(accent)
			}
			return s.Of()
		}))
		btn.Draw(func(painter *ui.Painter, rect ui.Rect) {
			fg := s.Palette.Text
			if remote.tools == name {
				fg = s.RGB(255, 255, 255)
			}
			drawIcon(painter, rect, icon, fg)
		})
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
			ui.Row().Style(s.Width(s.Fill), s.Height(36), s.Gap(5), s.Align(s.Center)).Children(func() {
				toggleIcon("桌面", "spaces")
				toggleIcon("音量", "volume")
				remote.keyboardToggleButton()
				remote.backspaceButton(true)
				kbdKey("Esc", "escape")
				iconButton("⌘Z", "undo", s.Palette.Text, func() {
					remote.pad.send(command{Type: "key", Key: "z", Modifiers: []string{"cmd"}})
					remote.pad.haptic.Light()
				}).Style(s.Height(34), s.Radius(10))
			})
		})
		ui.DynamicOn(remote.toolsSig.Get, func(tool string) {
			if tool == "" {
				return
			}
			ui.Column().KeepFocus().Style(s.Position(s.Absolute), s.Bottom(40), s.Left(0), s.Right(0), s.Padding(4), s.Radius(16), s.Background(s.Palette.Background)).Children(func() {
				switch tool {
				case "桌面":
					row(func() {
						key("⌃←", "left", "ctrl")
						key("⌃↑", "up", "ctrl")
						key("⌃→", "right", "ctrl")
						iconButton("✕", "close", s.Palette.TextMuted, func() { remote.setTools(""); remote.pad.haptic.Selection() }).Style(s.Basis(44), s.Grow(0))
					})
				case "传图/文件":
					row(func() {
						button(t("photos"), func() { remote.transfer(true) })
						button(t("files"), func() { remote.transfer(false) })
						iconButton(t("close"), "close", s.Palette.TextMuted, func() { remote.setTools("") }).Style(s.Basis(44), s.Grow(0))
					})
				case "删除":
					row(func() {
						remote.repeatKeyButton("del-word", "删词", "backspace", false, "opt")
						remote.repeatKeyButton("del-line", "删行", "backspace", false, "cmd")
						remote.repeatKeyButton("del-fwd", "⌦", "delete", false)
						button("清空", func() {
							remote.lastActivity = remote.now()
							remote.pad.send(command{Type: "key", Key: "a", Modifiers: []string{"cmd"}})
							remote.pad.send(command{Type: "key", Key: "backspace"})
							remote.pad.haptic.Medium()
						}).Style(s.TextColor(s.Hex("#dc2626")))
						iconButton("✕", "close", s.Palette.TextMuted, func() { remote.setTools(""); remote.pad.haptic.Selection() }).Style(s.Basis(44), s.Grow(0))
					})
				case "音量":
					row(func() {
						mediaItems := []struct{ label, icon, action string }{
							{"⏯", "play-pause", "play-pause"},
							{"🔉", "vol-down", "vol-down"},
							{"🔊", "vol-up", "vol-up"},
							{"🔇", "vol-mute", "mute"},
						}
						for _, item := range mediaItems {
							act := item.action
							iconButton(item.label, item.icon, s.Palette.Text, func() {
								remote.pad.send(command{Type: "media", Action: act})
								remote.pad.haptic.Selection()
							})
						}
						iconButton("✕", "close", s.Palette.TextMuted, func() { remote.setTools(""); remote.pad.haptic.Selection() }).Style(s.Basis(44), s.Grow(0))
					})

				}
			})
		})
	})
	remote.composer()
}
