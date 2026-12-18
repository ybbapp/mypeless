package mobileapp

import (
	"context"
	"encoding/json"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/mobile"
)

type handsetPreferences struct {
	HandsetModeEnabled bool
	GuideAccepted      bool
	FirstSuccess       bool
}

type handsetGate struct {
	connected, control, muted, ready, micLive bool
	manual, busy, practice                    bool
}

type handsetEvent struct {
	Epoch                       int
	Ready, Available, ScreenOff bool
	Near                        *bool
	Posture                     string
}

// Call all methods and timer callbacks on the UI thread. Epochs fence off
// both queued native samples and deadlines from a previous connection.
type handsetController struct {
	handsetPreferences
	gate                                  handsetGate
	epoch                                 int
	watching, known, available, screenOff bool
	farSeen, near, automatic              bool
	posture                               string
	started                               time.Time
	pending                               func()
	timerID                               int
	awaitingResult, celebrating           bool
	practiced                             bool
	now                                   func() time.Time
	after                                 func(time.Duration, func()) func()
	monitor                               func(epoch int, practice bool)
	send                                  func(string) bool
	vibrate                               func(string)
	refresh                               func()
}

func (h *handsetController) update(g handsetGate) {
	previous := h.gate
	h.gate = g
	eligible := h.HandsetModeEnabled && g.connected && g.control && !g.muted && g.ready
	wanted := !g.manual && (g.practice || (eligible && (!g.busy || h.automatic)))
	if !eligible || g.manual || g.practice {
		h.awaitingResult = false
	}
	if wanted != h.watching || previous.practice != g.practice {
		h.clearTimer()
		h.practiced = false
		h.epoch++
		h.watching = wanted
		h.farSeen, h.near, h.known, h.available, h.posture = false, false, false, false, ""
		if h.automatic {
			h.automatic = false
			if !previous.practice && !g.manual {
				h.send("cancel")
			}
			h.vibrate("cancel")
		}
		if wanted {
			h.monitor(h.epoch, g.practice)
		} else {
			h.monitor(0, false)
		}
	}
	h.debounce()
}

// The manual button or a terminal desktop caption already ended this round.
func (h *handsetController) ended() {
	h.clearTimer()
	h.automatic = false
	h.farSeen = !h.near
}

func (h *handsetController) sample(name string, e handsetEvent) {
	if !h.watching || e.Epoch != h.epoch {
		return
	}
	switch name {
	case "proximityAvailable":
		h.known, h.available, h.screenOff = true, e.Available, e.ScreenOff
		if !e.Available {
			if h.automatic {
				h.finish("cancel")
			}
			h.farSeen = false
		}
	case "posture":
		h.posture = e.Posture
	case "proximity":
		if e.Near == nil || !h.available {
			return
		}
		h.near = *e.Near
		if !h.near {
			h.farSeen = true
		}
	}
	h.debounce()
	h.refresh()
}

func (h *handsetController) clearTimer() {
	if h.pending != nil {
		h.pending()
		h.pending = nil
		h.timerID++
	}
}

func (h *handsetController) debounce() {
	delay := 250 * time.Millisecond
	if h.automatic {
		if h.near {
			h.clearTimer()
			return
		}
		delay = 300 * time.Millisecond
	} else {
		// A blocked gesture needs a fresh far edge, even if the phone rotates.
		if h.near && h.posture != "" && h.posture != "upright" {
			h.farSeen = false
		}
		if !h.available || !h.farSeen || !h.near || h.posture != "upright" || (!h.gate.practice && !h.gate.micLive) {
			h.clearTimer()
			return
		}
	}
	if h.pending != nil {
		return
	}
	h.timerID++
	id := h.timerID
	h.pending = h.after(delay, func() {
		if id != h.timerID {
			return
		}
		h.pending = nil
		if h.automatic {
			action := "stop"
			if h.now().Sub(h.started) < 450*time.Millisecond {
				action = "cancel"
			}
			h.finish(action)
		} else {
			h.awaitingResult = false
			h.started = h.now()
			h.farSeen = false
			h.automatic = true
			if h.gate.practice || h.send("start") {
				h.vibrate("start")
			} else {
				h.automatic = false
				h.vibrate("cancel")
			}
		}
		h.refresh()
	})
}

func (h *handsetController) finish(action string) {
	h.automatic = false
	if h.gate.practice {
		h.practiced = action == "stop"
	} else {
		if !h.send(action) {
			action = "cancel"
		}
		h.awaitingResult = action == "stop" && !h.FirstSuccess
	}
	h.vibrate(action)
}

// Call with incoming desktop phases, never infer successful insertion from stop.
func (h *handsetController) caption(phase string) {
	if !h.awaitingResult || !isCaptionTerminal(phase) {
		return
	}
	h.awaitingResult = false
	if phase != "success" {
		return
	}
	h.FirstSuccess, h.celebrating = true, true
	h.after(2500*time.Millisecond, func() { h.celebrating = false; h.refresh() })
	h.refresh()
}

func (h *handsetController) hint() string {
	switch {
	case !h.HandsetModeEnabled && !h.gate.practice:
		return ""
	case h.gate.muted && !h.gate.practice:
		return "话筒模式 · 已静音"
	case h.celebrating && !h.gate.practice:
		return "✓ 已上屏，以后随时贴耳就能说"
	case !h.watching:
		return "话筒模式 · 已暂停"
	case h.known && !h.available:
		return "这台手机无法感应贴耳，请用按钮听写"
	case h.gate.practice && h.automatic:
		return "已感应贴耳，拿开试试"
	case h.gate.practice && h.practiced:
		return "✓ 已感应拿开 · 演练完成"
	case h.gate.practice:
		return "贴耳试一下 · 仅演练，不发送文字"
	case h.automatic || h.awaitingResult || h.FirstSuccess:
		return ""
	case !h.farSeen:
		return "请先拿开手机，再贴近耳边"
	case !h.screenOff:
		return "可以贴耳说话 · 此设备不会自动息屏"
	case !h.gate.micLive:
		return "正在准备麦克风"
	default:
		return "已待命 · 把手机贴近耳边说一句试试"
	}
}

// Mount after creating the window, close on quit, call sync from refresh
// and caption from the caption event. Render sheet outside dynamic subtrees.
type handsetMode struct {
	handsetController
	remote                           *app
	generation                       int
	open                             *ui.Signal[bool]
	practice, ready, sending, closed bool
	saved                            handsetPreferences
	off                              []func()
}

func newHandsetMode(r *app) *handsetMode {
	h := &handsetMode{remote: r, open: ui.NewSignal(false)}
	if raw, err := mygo.Secrets.Get("mobile-handset"); err == nil {
		if json.Unmarshal(raw, &h.saved) != nil {
			h.saved = handsetPreferences{}
		}
	}
	h.handsetPreferences = h.saved
	h.now, h.refresh = r.now, r.refresh
	h.after = func(d time.Duration, run func()) func() {
		timer := time.AfterFunc(d, func() {
			r.window.Update(func() {
				if !h.closed {
					run()
				}
			})
		})
		return func() { timer.Stop() }
	}
	plugin := mygo.Native("remoteinput")
	h.monitor = func(epoch int, practice bool) {
		r.queueMic(func() {
			err := plugin.Call(context.Background(), "handset", map[string]any{"epoch": epoch, "practice": practice}, nil)
			if err != nil && epoch != 0 {
				r.window.Update(func() { h.sample("proximityAvailable", handsetEvent{Epoch: epoch}) })
			}
		})
	}
	h.vibrate = func(action string) {
		if r.prefs.HapticsEnabled {
			go plugin.Call(context.Background(), "handsetHaptic", map[string]string{"action": action}, nil)
		}
	}
	h.send = func(action string) bool {
		h.sending = true
		driver := r.pad.haptic
		r.pad.haptic = silentHaptics{}
		defer func() { h.sending = false; r.pad.haptic = driver }()
		if action == "start" {
			if !r.acceptPCM() || !r.micLive || r.voiceControls().recording || r.starting {
				return false
			}
			r.startVoice()
			return r.voiceControls().recording
		}
		active := r.voiceControls().recording
		r.stopVoice(action)
		return active && r.pendingStop && r.connected && r.hasControl()
	}
	for _, name := range []string{"keepAliveReady", "proximityAvailable", "proximity", "posture"} {
		h.off = append(h.off, plugin.On(name, func(raw []byte) {
			var e handsetEvent
			if h.closed || json.Unmarshal(raw, &e) != nil {
				return
			}
			if name == "keepAliveReady" {
				h.ready = e.Ready
				r.refresh()
			} else {
				h.sample(name, e)
			}
		}))
	}
	return h
}

func (h *handsetMode) close() {
	h.closed = true
	for _, off := range h.off {
		off()
	}
	h.update(handsetGate{})
}

func (h *handsetMode) sync() {
	if h == nil || h.closed || h.sending {
		return
	}
	r := h.remote
	if h.generation != r.generation {
		h.generation = r.generation
		h.practice = false
		h.update(handsetGate{})
	}
	voice := r.voiceControls()
	if h.automatic && !h.gate.practice && !voice.recording {
		if !r.hasControl() || r.muted || !h.ready {
			h.vibrate("cancel")
		}
		h.ended()
	}
	if h.practice && (!h.open.Peek() || r.backgrounded || !r.connected || r.reconnecting) {
		h.practice = false
	}
	h.update(handsetGate{
		connected: r.connected && !r.reconnecting && r.peer != nil, control: r.hasControl(), muted: r.muted,
		ready: h.ready && r.prefs.KeepAlive && !r.powerFailed, micLive: r.micLive && r.acceptPCM(),
		manual: voice.starting || (voice.recording && (!h.automatic || h.gate.practice)),
		busy:   voice.busy, practice: h.practice,
	})
	if h.saved != h.handsetPreferences {
		raw, _ := json.Marshal(h.handsetPreferences)
		if mygo.Secrets.Set("mobile-handset", raw) != nil {
			r.status = "话筒模式设置未能保存"
		}
		h.saved = h.handsetPreferences
	}
}

func (h *handsetMode) enable() {
	h.open.Set(false)
	h.practice = false
	h.GuideAccepted, h.HandsetModeEnabled = true, true
	r := h.remote
	r.prefs.KeepAlive, r.prefs.CallKitKeepAlive, r.prefs.ProximityAudio = true, true, true
	r.savePreferences()
}

func (h *handsetMode) toggle() {
	if h.HandsetModeEnabled {
		h.HandsetModeEnabled = false
		h.refresh()
		return
	}
	if !h.GuideAccepted {
		h.remote.dismissKeyboard()
		h.open.Set(true)
		return
	}
	h.enable()
}

func (h *handsetMode) buttonLabel() string {
	label := "话筒模式"
	switch {
	case !h.HandsetModeEnabled:
	case h.gate.muted:
		label += " · 已静音"
	case h.automatic && !h.gate.practice:
		label += " · 听写中"
	case h.watching && h.available && h.gate.micLive && h.farSeen && !h.gate.practice:
		label += " · 待命"
	default:
		label += " · 已暂停"
	}
	return label
}

func (h *handsetMode) button() {
	watch(h.remote, h.buttonLabel, func() {
		label := h.buttonLabel()
		fg, bg := s.Palette.TextMuted, s.Palette.Surface
		if label == "话筒模式 · 待命" || label == "话筒模式 · 听写中" {
			fg, bg = s.Hex("#ffffff"), s.Hex("#087954")
		}
		ui.Row().Role(ui.RoleButton).Label(label).OnClick(h.toggle).Style(
			s.Grow(1), s.Basis(0), s.Height(36), s.Padding(0, 6), s.Gap(4), s.Background(bg), s.Radius(18), s.Align(s.Center), s.Justify(s.Center),
		).Children(func() {
			ui.Box().Style(s.Width(18), s.Height(18)).Draw(func(p *ui.Painter, r ui.Rect) { drawIcon(p, r, "phone-wave", fg) })
			ui.Text(label).Style(s.TextColor(fg), s.FontSize(13), s.MaxLines(1), s.FontWeight(s.Semibold))
		})
	})
}

func (h *handsetMode) sheet() {
	mobile.Sheet(h.open, mobile.SheetOptions{Label: "话筒模式", Detents: []float32{0.55, 0.92}, NoDismiss: true}, func() {
		ui.ScrollView().Style(s.Width(s.Fill), s.Grow(1)).Children(func() {
			h.remote.dynamic(func() {
				hint := ""
				if h.practice {
					hint = h.hint()
				}
				handsetGuide(hint, h.enable, func() { h.practice = false; h.open.Set(false); h.refresh() }, func() { h.practice = !h.practice; h.refresh() })
			})
		})
	})
}

func (h *handsetMode) banner() {
	if hint := h.hint(); hint != "" {
		ui.Text(hint).Style(s.Width(s.Fill), s.TextAlign(s.Center), s.FontSize(14), s.TextColor(s.Palette.Text), s.Padding(10), s.Background(s.Palette.Surface), s.Radius(14))
	}
}

func handsetGuide(hint string, enable, decline, practice func()) {
	ui.Column().Style(s.Width(s.Fill), s.Padding(12, 18), s.Gap(10), s.Align(s.Center), s.TextColor(s.Palette.Text)).Children(func() {
		ui.Text("话筒模式").Style(s.FontSize(22), s.FontWeight(s.Bold))
		ui.Text("贴耳即说，拿开即上屏").Style(s.FontSize(15), s.TextColor(s.Palette.TextMuted))
		row(func() {
			handsetPanel(true, "贴近 · 开始", "轻震两下再说话")
			ui.Text("→").Style(s.FontSize(21))
			handsetPanel(false, "拿开 · 上屏", "震一下，发送到电脑")
		})
		ui.Text("贴耳时屏幕可能变黑。连接时声音可能持续传到电脑，点静音可停传。").Style(s.FontSize(13), s.TextColor(s.Palette.TextMuted), s.Width(s.Fill))
		trial := "试一下"
		if hint != "" {
			trial = "结束演练"
			ui.Text(hint).Style(s.FontSize(14))
		}
		row(func() {
			button(trial, practice)
			button("开启话筒模式", enable).Style(s.Grow(2), s.Background(s.Hex("#087954")), s.TextColor(s.Hex("#ffffff")))
		})
		row(func() { button("暂不开启", decline).Style(s.Background(s.Palette.Background)) })
	})
}

func handsetPanel(near bool, title, detail string) {
	ui.Column().Style(s.Grow(1), s.Basis(0), s.Padding(10, 2), s.Gap(4), s.Align(s.Center), s.Background(s.Palette.Surface), s.Radius(18)).Children(func() {
		ui.Box().Style(s.Width(90), s.Height(62)).Draw(func(p *ui.Painter, r ui.Rect) {
			x, y := r.X+45, r.Y+31
			ink := s.Palette.Text
			mint := s.Hex("#19b585")
			p.Border(ui.Rect{X: x - 25, Y: y - 17, W: 22, H: 39}, ink, 2, 5)
			p.Line(x-18, y+17, x-10, y+17, 2, ink)
			if near {
				ear := new(ui.Path).MoveTo(x+9, y-8).CubeTo(x+10, y-30, x+44, y-20, x+29, y+1).QuadTo(x+25, y+5, x+24, y+13).CubeTo(x+23, y+21, x+12, y+20, x+12, y+11)
				p.StrokePath(ear, 2, ink)
				p.StrokePath(new(ui.Path).MoveTo(x+16, y-7).CubeTo(x+19, y-17, x+32, y-7, x+19, y+2), 2, ink)
				for _, dx := range []float32{1, 6} {
					p.StrokePath(new(ui.Path).MoveTo(x+dx, y-5).QuadTo(x+dx+4, y, x+dx, y+5), 2, mint)
				}
			} else {
				p.Border(ui.Rect{X: x + 3, Y: y - 24, W: 32, H: 20}, mint, 2, 6)
				p.Line(x+10, y-14, x+28, y-14, 2, mint)
				p.StrokePath(new(ui.Path).MoveTo(x+8, y+19).LineTo(x+23, y+4).LineTo(x+23, y+14).MoveTo(x+23, y+4).LineTo(x+13, y+4), 2, ink)
			}
		})
		ui.Text(title).Style(s.FontSize(16), s.FontWeight(s.Semibold))
		ui.Text(detail).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
	})
}
