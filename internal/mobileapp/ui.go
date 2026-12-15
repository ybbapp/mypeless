package mobileapp

import (
	"fmt"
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
	remote.now = context.Now
	remote.applyTheme(context)
	ui.DynamicOn(func() bool { remote.revision.Get(); return remote.blackout }, func(black bool) {
		if !black {
			remote.content()
			return
		}
		safe := context.SafeArea()
		ui.Box().Role(ui.RoleButton).Label("轻触唤醒").OnClick(func() { remote.blackout = false; remote.refresh() }).Style(s.Grow(1), s.Background(s.Hex("#000000")), s.Align(s.Center), s.Justify(s.Center), s.Dynamic(func() s.Attr { in := safe.Get(); return s.Margin(-in.Top, -in.Right, -in.Bottom, -in.Left) })).Children(func() {
			remote.dynamic(func() {
				label := "已连接"
				if remote.reconnecting {
					label = "重连中"
				}
				ui.Text(label+" · 轻触唤醒").Style(s.TextColor(s.Hex("#404040")), s.FontSize(13))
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

func (remote *app) content() {
	context := ui.Current()
	remote.lastActivity = context.Now()
	ui.Column().OnTouch(func(ui.Touch) { remote.lastActivity = context.Now() }).Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(s.Palette.Background), s.Gap(9), s.Padding(12)).Children(func() {
		remote.dynamic(func() {
			name := "Mypeless Remote"
			if remote.connected {
				name = "●  已连接  " + remote.info.HostName
				if remote.reconnecting {
					name = "重连中"
				}
			}
			if remote.settings {
				name = "设置"
			}
			theme := "深色"
			if context.Theme().Dark {
				theme = "浅色"
			}
			mobile.TopBar(mobile.TopBarOptions{Title: name, Leading: func() {
				button(theme, func() {
					remote.prefs.Theme = "dark"
					if context.Theme().Dark {
						remote.prefs.Theme = "light"
					}
					remote.applyTheme(context)
					remote.savePreferences()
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
			if remote.reconnecting {
				ui.Text("连接中断，正在自动重连…").Style(s.TextColor(accent), s.FontWeight(s.Semibold))
			}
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
				ui.ScrollView().Style(s.Width(s.Fill), s.Grow(1)).Children(func() { ui.Column().Style(s.Gap(10)).Children(func() { remote.dynamic(remote.preferences) }) })
			case "pad":
				remote.dynamic(remote.sessionBar)
				ui.DynamicOn(func() bool { remote.revision.Get(); return remote.prefs.OLEDAutoBlackout }, func(enabled bool) {
					if enabled {
						remote.autoBlackout()
					}
				})
				remote.trackpad()
				remote.dynamic(func() {
					if !remote.reconnecting && remote.hasControl() {
						remote.appsBar()
						ui.DynamicOn(remote.caption.Get, remote.captionBar)
						remote.actions()
					}
				})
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
			if remote.prefs.KeepAlive {
				ui.Text("锁屏保持连接 · 断线自动重连").Style(s.FontSize(14), s.TextColor(accent), s.Padding(10), s.Radius(16), s.Background(s.Palette.Surface))
			}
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
			ui.Text("Mypeless Mobile v"+currentMobileVersion()).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
		})
	})
}

func (remote *app) preferences() {
	context := ui.Current()
	ui.Text(remote.info.HostName).Style(s.FontSize(24), s.FontWeight(s.Bold))
	ui.Text("当前连接  " + remote.info.ConnectedIP)
	ui.Text("局域网  " + strings.Join(remote.info.LocalIPs, " · "))
	ui.Text("手机端 v" + currentMobileVersion() + "   电脑端 " + remote.info.AppVersion)
	ui.Text("双指滚动或轻击右键 · 双击按住拖拽 · 长按左右滑动切换应用")
	row(func() { button("断开连接", remote.disconnect) })
	row(func() {
		button("省电黑屏", remote.black)
		button("跟随系统", func() { remote.prefs.Theme = "auto"; remote.applyTheme(context); remote.savePreferences() }).Disabled(remote.prefs.Theme == "auto")
	})
	toggle := func(label string, setting *bool) {
		state := "关"
		if *setting {
			state = "开"
		}
		row(func() { button(label+" · "+state, func() { *setting = !*setting; remote.savePreferences() }) })
	}
	toggle("后台保活", &remote.prefs.KeepAlive)
	toggle("屏幕常亮", &remote.prefs.KeepScreenOn)
	toggle("自然滚动", &remote.prefs.NaturalScroll)
	toggle("触感反馈", &remote.prefs.HapticsEnabled)
	toggle("30 秒无操作自动黑屏", &remote.prefs.OLEDAutoBlackout)
	ui.Text("后台保活会增加耗电。省电黑屏仅让画面变黑，不会结束连接或录音。").Style(s.TextColor(s.Palette.TextMuted), s.FontSize(13))
	for _, device := range remote.control.Devices {
		ui.Text("●  " + device.DeviceName)
	}
}

func (remote *app) black() { remote.blackout = true; remote.refresh() }

func (remote *app) autoBlackout() {
	context := ui.Current()
	remote.lastActivity = context.Now()
	var cancel func()
	var check func()
	check = func() {
		wait := 30*time.Second - context.Now().Sub(remote.lastActivity)
		if wait <= 0 && !remote.pad.down && remote.stopTransfer == nil {
			remote.black()
			return
		}
		cancel = context.After(max(time.Second, wait), check)
	}
	check()
	ui.OnCleanup(func() { cancel() })
}

func (remote *app) sessionBar() {
	context := ui.Current()
	row(func() {
		label := "保活已关闭"
		if remote.prefs.KeepAlive {
			label = "● 保活已开启"
			if remote.powerFailed {
				label = "保活不可用"
			}
		}
		ui.Text(label).Style(s.Grow(1), s.FontSize(13), s.Padding(8), s.Background(s.Palette.Surface), s.Radius(16))
		button("省电黑屏", remote.black).Style(s.Basis(78), s.Grow(0))
		if remote.hasControl() && !remote.reconnecting {
			label = "麦克风静音"
			if remote.muted {
				label = "解除静音"
			}
			button(label, func() { remote.setMuted(!remote.muted) }).Style(s.Basis(94), s.Grow(0))
		}
	})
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
	remote.hostBar()
}

func (remote *app) captionBar(caption *event) {
	if caption == nil || caption.Phase == "" || caption.Phase == "idle" {
		return
	}
	label := map[string]string{"listening": "识别中", "transcribing": "转写中", "polishing": "润色中", "injecting": "上屏中"}[caption.Phase]
	model := caption.STTModel
	if caption.Phase == "polishing" {
		model = caption.AIModel
	}
	text := caption.PolishedText
	if text == "" {
		text = caption.PartialText
	}
	runes := []rune(text)
	if len(runes) > 66 {
		text = "…" + string(runes[len(runes)-66:])
	}
	row(func() {
		ui.Text(label+" "+model+"  "+text).Style(s.Grow(2.5), s.Basis(0), s.MaxLines(3), s.FontSize(14))
		if caption.CanSkipPolish {
			button("跳过润色", func() { remote.pad.send(command{Type: "dictation", Action: "skip-polish"}) })
		}
	})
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

func (remote *app) appsBar() {
	if len(remote.pad.apps) == 0 {
		return
	}
	limit := min(len(remote.pad.apps), 5)
	row(func() {
		for _, item := range remote.pad.apps[:limit] {
			appItem := item
			chip := button(appItem.Name, func() {
				remote.lastActivity = remote.now()
				remote.pad.send(command{Type: "activate-app", PID: appItem.PID, BundleID: appItem.BundleID})
				remote.pad.haptic.Selection()
			}).Style(s.Height(34), s.Radius(12))
			if appItem.Active {
				chip.Style(s.Background(accent), s.TextColor(s.RGB(255, 255, 255)))
			}
		}
	})
}

func (remote *app) actions() {
	key := func(title, name string, modifiers ...string) {
		button(title, func() {
			remote.pad.send(command{Type: "key", Key: name, Modifiers: modifiers})
			remote.pad.haptic.Light()
		})
	}
	toggle := func(name string) ui.Element {
		btn := button(name, func() {
			if remote.tools == name {
				remote.tools = ""
			} else {
				remote.tools = name
			}
			remote.refresh()
		})
		if remote.tools == name {
			btn.Style(s.Background(accent), s.TextColor(s.RGB(255, 255, 255)))
		}
		return btn
	}
	switch remote.tools {
	case "桌面":
		row(func() {
			key("⌃←", "left", "ctrl")
			key("⌃↑", "up", "ctrl")
			key("⌃→", "right", "ctrl")
			button("✕", func() { remote.tools = ""; remote.refresh() }).Style(s.Basis(44), s.Grow(0))
		})
	case "传图/文件":
		row(func() {
			if remote.stopTransfer != nil {
				button("取消发送", func() { remote.finishTransfer(""); remote.refresh() })
				return
			}
			button("相册", func() { remote.transfer(true) })
			button("文件", func() { remote.transfer(false) })
			button("✕", func() { remote.tools = ""; remote.refresh() }).Style(s.Basis(44), s.Grow(0))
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
			})
			button("✕", func() { remote.tools = ""; remote.refresh() }).Style(s.Basis(44), s.Grow(0))
		})
	case "音量":
		row(func() {
			for index, action := range []string{"play-pause", "vol-down", "vol-up", "mute"} {
				button([]string{"⏯", "🔉", "🔊", "🔇"}[index], func() { remote.pad.send(command{Type: "media", Action: action}) })
			}
			button("✕", func() { remote.tools = ""; remote.refresh() }).Style(s.Basis(44), s.Grow(0))
		})
	case "⌨":
		row(func() {
			for _, item := range []struct{ label, mod string }{{"⌘", "cmd"}, {"⌥", "opt"}, {"⌃", "ctrl"}, {"⇧", "shift"}} {
				m := item.mod
				btn := button(item.label, func() { remote.toggleModifier(m) }).Style(s.Height(36))
				if remote.hasModifier(m) {
					btn.Style(s.Background(accent), s.TextColor(s.RGB(255, 255, 255)))
				}
			}
			key("Tab", "tab")
			key("空格", "space")
		})
		row(func() {
			key("⌘C", "c", "cmd")
			key("⌘V", "v", "cmd")
			key("⌘A", "a", "cmd")
			key("⌘X", "x", "cmd")
			button("✕", func() { remote.tools = ""; remote.mods = nil; remote.refresh() }).Style(s.Basis(44), s.Grow(0))
		})
		row(func() {
			send := func() {
				raw := strings.ReplaceAll(remote.text.Peek(), "\x00", "")
				if len(remote.mods) > 0 && len([]rune(raw)) == 1 {
					ch := strings.ToLower(raw)
					remote.pad.send(command{Type: "key", Key: ch, Modifiers: append([]string(nil), remote.mods...)})
					remote.mods = nil
					remote.text.Set("")
					remote.pad.haptic.Success()
					remote.refresh()
					return
				}
				text := []rune(raw)
				for len(text) > 0 {
					count := min(len(text), 512)
					remote.pad.send(command{Type: "text", Text: string(text[:count])})
					text = text[count:]
				}
				remote.text.Set("")
				remote.pad.haptic.Success()
			}
			ui.TextInput(remote.text).Placeholder("输入文字或配合修饰键").OnChange(func() { remote.lastActivity = remote.now() }).OnSubmit(send).Label("文字").Style(s.Grow(3), s.Basis(0), s.Height(44))
			button("发送", send)
		})
	}
	row(func() {
		toggle("桌面")
		toggle("音量")
		toggle("传图/文件").Style(s.Basis(74), s.Grow(0))
		remote.backspaceButton()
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

func (remote *app) backspaceButton() {
	remote.repeatKeyButton("main-backspace", "⌫", "backspace", true)
}

func (remote *app) repeatKeyButton(id, title, key string, openDeleteTools bool, mods ...string) {
	context := ui.Current()
	btn := ui.Box().Role(ui.RoleButton).Label(title).Style(
		s.Height(44), s.Grow(1), s.Basis(0), s.Background(s.Palette.Surface),
		s.Radius(15), s.Align(s.Center), s.Justify(s.Center),
	)
	if (remote.backspace.active && remote.backspace.id == id) || (openDeleteTools && remote.tools == "删除") {
		btn.Style(s.Background(accent), s.TextColor(s.RGB(255, 255, 255)))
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
			remote.pressRepeatKey(context.Now(), id, key, mods...)
			if remote.backspace.active {
				loop.Start()
			}
		case ui.PointerRelease:
			remote.releaseBackspace()
			if openDeleteTools && remote.tools != "删除" {
				remote.tools = "删除"
				remote.refresh()
			}
		case ui.PointerCancel:
			remote.releaseBackspace()
		}
	})
	btn.OnClick(func() {
		if remote.repeatPointer == id {
			remote.repeatPointer = ""
			return
		}
		remote.sendRepeatKey(key, mods, 1)
		if openDeleteTools && remote.tools != "删除" {
			remote.tools = "删除"
			remote.refresh()
		}
	})
	btn.Children(func() {
		ui.Text(title).Style(s.FontSize(15), s.FontWeight(s.Semibold), s.MaxLines(1))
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
		remote.lastActivity = now
		if remote.reconnecting || !remote.hasControl() || now.Before(remote.suppressUntil) {
			return
		}
		pos := point{float64(input.X), float64(input.Y)}
		switch input.Kind {
		case ui.PointerPress:
			if remote.tools != "" {
				remote.tools = ""
				remote.refresh()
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
		edgeW := float32(pad.visualEdgeWidth())
		edgeRect := ui.Rect{X: rect.X + rect.W - edgeW, Y: rect.Y + 6, W: edgeW, H: rect.H - 12}
		if pad.edgeScrolling() || edgeW > padEdgeWidth+1 {
			t := min(float32(1), (edgeW-padEdgeWidth)/float32(padEdgeExpandedWidth-padEdgeWidth))
			painter.Fill(edgeRect, accent.Alpha(0.14+0.12*t), 16)
			painter.Fill(ui.Rect{X: edgeRect.X, Y: edgeRect.Y + 8, W: 2, H: edgeRect.H - 16}, accent.Alpha(0.55+0.35*t), 1)
			barH := 92 + 48*t
			painter.Fill(ui.Rect{X: edgeRect.X + edgeW/2 - 2.5, Y: center.Y - barH/2, W: 5, H: barH}, accent.Alpha(0.75+0.25*t), 2.5)
		} else {
			painter.Fill(ui.Rect{X: rect.X + rect.W - 12, Y: center.Y - 46, W: 4, H: 92}, ink.Alpha(.35), 2)
		}
		if pad.dragging || pad.edgeScrolling() {
			hud := "右缘滚动"
			if pad.dragging {
				hud = "拖拽中 · 松开结束"
			}
			pill := ui.Rect{X: center.X - 68, Y: rect.Y + 12, W: 136, H: 28}
			painter.Fill(pill, accent.Alpha(0.9), 14)
			layout := context.ShapeText(hud, s.Of(s.FontSize(13), s.FontWeight(s.Semibold), s.TextAlign(s.Center), s.MaxLines(1)), pill.W-12)
			painter.Text(layout, pill.X+6, pill.Y+5, s.RGB(255, 255, 255))
		}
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
