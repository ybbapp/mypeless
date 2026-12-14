package mobileapp

import (
	"math"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/mobile"
)

var accent = s.Hex("#3969e9")

func row(content func()) {
	ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center), s.NoShrink(true)).Children(content)
}

func button(title string, action func()) ui.Element {
	return ui.Box().Role(ui.RoleButton).Label(title).OnClick(action).Style(s.Height(44), s.Grow(1), s.Basis(0), s.Background(s.Palette.Surface), s.Radius(15), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
		ui.Text(title).Style(s.FontSize(15), s.FontWeight(s.Semibold), s.MaxLines(1))
	})
}

func primary(title string, action func()) {
	button(title, action).Style(s.Background(accent), s.TextColor(s.RGB(255, 255, 255)), s.Height(62), s.Radius(21))
}

func (remote *app) dynamic(render func()) { ui.DynamicOn(remote.revision.Get, func(int) { render() }) }

func (remote *app) view() {
	context := ui.Current()
	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(s.Palette.Background), s.Gap(9), s.Padding(12)).Children(func() {
		remote.dynamic(func() {
			name := "Mypeless Remote"
			if remote.connected {
				name = "●  已连接  " + remote.info.HostName
			}
			if remote.settings {
				name = "设置"
			}
			theme := "深色"
			if remote.dark {
				theme = "浅色"
			}
			mobile.TopBar(mobile.TopBarOptions{Title: name, Leading: func() {
				button(theme, func() {
					remote.dark = !remote.dark
					if remote.dark {
						context.SetTheme(ui.DarkTheme())
					} else {
						context.SetTheme(ui.LightTheme())
					}
					remote.refresh()
				}).Style(s.Width(52), s.Basis(52))
			}, Trailing: func() {
				if remote.connected {
					label := "设置"
					if remote.settings {
						label = "返回"
					}
					button(label, func() { remote.settings = !remote.settings; remote.refresh() }).Style(s.Width(52), s.Basis(52))
				}
			}})
			for _, message := range remote.versions.banners(remote.info) {
				ui.Text(message).Style(s.Width(s.Fill), s.FontSize(14), s.Padding(9), s.Background(s.Hex("#ffdf96")), s.TextColor(s.Hex("#573400")), s.Radius(12))
			}
			if remote.status != "" {
				ui.Text(remote.status).Style(s.TextColor(s.Palette.TextMuted), s.FontSize(14))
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
				remote.dynamic(remote.preferences)
			case "pad":
				remote.dynamic(remote.hostBar)
				remote.trackpad()
				remote.dynamic(remote.actions)
			}
		})
	})
}

func (remote *app) pairingPage() {
	if remote.connecting {
		ui.Text("正在连接电脑…")
		button("取消连接", remote.disconnect).Style(s.Grow(0), s.Basis(48))
		return
	}
	if remote.scanner != nil {
		ui.WebView(remote.scanner).Style(s.Width(s.Fill), s.Grow(1))
		row(func() { button("取消扫码", func() { remote.closeCamera(); remote.refresh() }) })
		return
	}
	ui.ScrollView().Style(s.Width(s.Fill), s.Grow(1)).Children(func() {
		ui.Column().Style(s.Gap(14), s.Padding(18, 4)).Children(func() {
			ui.Text("连接电脑").Style(s.FontSize(30), s.FontWeight(s.Bold))
			ui.Text("在同一局域网内，扫描电脑端的配对码。").Style(s.TextColor(s.Palette.TextMuted))
			ui.TextInput(remote.link).Placeholder("配对链接或房间码").OnSubmit(remote.pair).Label("房间码").Style(s.Width(s.Fill), s.Height(52))
			row(func() {
				button("粘贴", func() { remote.link.Set(ui.Current().Clipboard().Text()) })
				button("扫码", remote.scan)
			})
			row(func() { primary("连接", remote.pair) })
			if len(remote.recent) > 0 {
				ui.Text("最近连接").Style(s.FontWeight(s.Semibold))
			}
			for _, link := range remote.recent {
				room, err := parsePairing(link)
				if err != nil {
					continue
				}
				row(func() { button(room.origin+" · "+room.code[26:], func() { remote.link.Set(link); remote.pair() }) })
			}
			ui.Text("Mypeless Mobile v" + currentMobileVersion()).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
		})
	})
}

func (remote *app) preferences() {
	ui.Text(remote.info.HostName).Style(s.FontSize(24), s.FontWeight(s.Bold))
	ui.Text("当前连接  " + remote.info.ConnectedIP)
	ui.Text("局域网  " + strings.Join(remote.info.LocalIPs, " · "))
	ui.Text("手机端 v" + currentMobileVersion() + "   电脑端 " + remote.info.AppVersion)
	ui.Text("双指滚动或轻击右键 · 双击按住拖拽 · 长按左右滑动切换应用")
	row(func() { button("断开连接", remote.disconnect) })
}

func (remote *app) hostBar() {
	if !remote.cluster.Enabled || len(remote.cluster.Hosts) < 2 {
		return
	}
	row(func() {
		for _, item := range remote.cluster.Hosts {
			chip := button(item.Name, func() { remote.switchHost(item.ID, "manual") }).Disabled(!item.Online)
			if item.ID == remote.cluster.ActiveHostID {
				chip.Style(s.Background(accent), s.TextColor(s.RGB(255, 255, 255)))
			}
		}
	})
	row(func() {
		label := "体感指向 · 关"
		if remote.motion.enabled {
			label = "体感指向 · 开"
		}
		button(label, remote.toggleMotion)
		button("一键校准", func() { remote.motion.calibrate(); remote.pad.haptic.Selection(); remote.paint() }).Disabled(!remote.motion.enabled)
	})
}

func (remote *app) actions() {
	key := func(title, name string, modifiers ...string) {
		button(title, func() {
			remote.pad.send(command{Type: "key", Key: name, Modifiers: modifiers})
			remote.pad.haptic.Light()
		})
	}
	toggle := func(name string) {
		button(name, func() {
			if remote.tools == name {
				remote.tools = ""
			} else {
				remote.tools = name
			}
			remote.refresh()
		})
	}
	switch remote.tools {
	case "桌面":
		row(func() { key("⌃←", "left", "ctrl"); key("⌃↑", "up", "ctrl"); key("⌃→", "right", "ctrl") })
	case "音量":
		row(func() {
			for index, action := range []string{"play-pause", "vol-down", "vol-up", "mute"} {
				button([]string{"⏯", "🔉", "🔊", "🔇"}[index], func() { remote.pad.send(command{Type: "media", Action: action}) })
			}
		})
	case "⌨":
		row(func() {
			send := func() {
				text := []rune(strings.ReplaceAll(remote.text.Peek(), "\x00", ""))
				for len(text) > 0 {
					count := min(len(text), 512)
					remote.pad.send(command{Type: "text", Text: string(text[:count])})
					text = text[count:]
				}
				remote.text.Set("")
				remote.pad.haptic.Success()
			}
			ui.TextInput(remote.text).Placeholder("输入文字").OnSubmit(send).Label("文字").Style(s.Grow(3), s.Basis(0), s.Height(44))
			button("发送", send)
		})
	}
	row(func() {
		toggle("桌面")
		toggle("音量")
		key("⌫", "backspace")
		key("Esc", "escape")
		key("⌘Z", "z", "cmd")
		toggle("⌨")
	})
	row(func() {
		if remote.recording {
			button("取消", func() { remote.stopVoice("cancel") })
			button("停止", func() { remote.stopVoice("stop") })
			button("⚡立即上屏", func() { remote.stopVoice("quick-commit") }).Style(s.Grow(1.9), s.Height(62), s.Background(accent), s.TextColor(s.RGB(255, 255, 255)))
		} else if remote.starting {
			button("取消录音", func() { remote.stopVoice("cancel") })
		} else {
			primary("语音输入", remote.startVoice)
		}
		button("回车", func() { remote.pad.send(command{Type: "key", Key: "enter"}); remote.pad.haptic.Success() }).Style(s.Height(62), s.Radius(21))
	})
}

func (remote *app) trackpad() {
	context := ui.Current()
	pad := &remote.pad
	area := ui.Box().Label("触控板").Style(s.Width(s.Fill), s.Grow(1), s.Basis(0), s.Radius(28), s.Background(s.Palette.Surface), s.Overflow(s.Clip))
	loop := ui.OnFrame(func(frame ui.Frame) bool {
		more := pad.frame(frame.Now)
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
	remote.paint = func() { loop.Start(); area.Repaint() }
	ui.OnCleanup(func() {
		remote.paint = nil
		pad.release(context.Now(), true)
		pad.velocity = point{}
		pad.released = time.Time{}
	})
	area.OnPointer(func(input ui.PointerEvent) {
		now := context.Now()
		pos := point{float64(input.X), float64(input.Y)}
		switch input.Kind {
		case ui.PointerPress:
			bounds := area.Bounds()
			pad.size = point{float64(bounds.W), float64(bounds.H)}
			remote.lastCancel = time.Time{}
			pad.press(pos, now)
		case ui.PointerMove:
			if !pad.down {
				return
			}
			pad.move(pos, now)
		case ui.PointerRelease:
			pad.release(now, false)
		case ui.PointerCancel:
			remote.lastCancel = time.Now()
			pad.release(now, true)
		}
		remote.paint()
	})
	area.Draw(func(painter *ui.Painter, rect ui.Rect) {
		center := rect.Center()
		radius := min(rect.W, rect.H) * .38
		ink := s.Palette.TextMuted
		painter.StrokePath(new(ui.Path).Circle(center.X, center.Y, radius), 1.5, ink.Alpha(.22))
		for _, axis := range []ui.Point{{X: 1}, {X: -1}, {Y: 1}, {Y: -1}} {
			tip := ui.Point{X: center.X + axis.X*(radius+5), Y: center.Y + axis.Y*(radius+5)}
			base := ui.Point{X: tip.X - 9*axis.X, Y: tip.Y - 9*axis.Y}
			arrow := new(ui.Path).MoveTo(base.X-9*axis.Y, base.Y-9*axis.X).LineTo(tip.X, tip.Y).LineTo(base.X+9*axis.Y, base.Y+9*axis.X)
			painter.StrokePath(arrow, 3, ink)
		}
		painter.Fill(ui.Rect{X: rect.X + rect.W - 12, Y: center.Y - 46, W: 4, H: 92}, ink.Alpha(.35), 2)
		if pad.down {
			for step := 1; step <= 4; step++ {
				painter.FillPath(new(ui.Path).Circle(rect.X+float32(pad.last.x), rect.Y+float32(pad.last.y), float32(step*12)), accent.Alpha(.09))
			}
		} else if pad.velocity.length() > 0 {
			painter.FillPath(new(ui.Path).Circle(center.X, center.Y, 8), accent)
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
		if pad.switching {
			painter.Fill(ui.Rect{X: rect.X + 24, Y: center.Y - 32, W: rect.W - 48, H: 64}, accent, 20)
			layout := context.ShapeText("‹   "+pad.apps[pad.index].Name+"   ›", s.Of(s.FontSize(18), s.TextAlign(s.Center), s.MaxLines(1)), rect.W-64)
			painter.Text(layout, rect.X+32, center.Y-12, s.RGB(255, 255, 255))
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
