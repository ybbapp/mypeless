package mobileapp

import (
	"math"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func strokeLine(painter *ui.Painter, x1, y1, x2, y2, width float32, color s.Color) {
	painter.StrokePath(new(ui.Path).MoveTo(x1, y1).LineTo(x2, y2), width, color)
}

func drawIcon(painter *ui.Painter, rect ui.Rect, kind string, color s.Color) {
	cx := rect.X + rect.W/2
	cy := rect.Y + rect.H/2
	switch kind {
	case "sun":
		painter.StrokePath(new(ui.Path).Circle(cx, cy, 4.2), 1.8, color)
		for i := range 8 {
			a := float64(i) * math.Pi / 4
			cos, sin := float32(math.Cos(a)), float32(math.Sin(a))
			strokeLine(painter, cx+cos*6.8, cy+sin*6.8, cx+cos*9.2, cy+sin*9.2, 1.8, color)
		}
	case "moon":
		p := new(ui.Path).MoveTo(cx+1.5, cy-8).
			CubeTo(cx-6.5, cy-7, cx-9, cy+1.5, cx-3, cy+7).
			CubeTo(cx+2, cy+10, cx+8, cy+6.5, cx+8.5, cy+1.5).
			CubeTo(cx+3.5, cy+3.5, cx-1.5, cy-0.5, cx+1.5, cy-8).Close()
		painter.StrokePath(p, 1.8, color)
	case "oled":
		// Screen blackout icon: rounded mobile screen with diagonal off-slash
		painter.Border(ui.Rect{X: cx - 5.5, Y: cy - 8.5, W: 11, H: 17}, color, 1.8, 2.8)
		painter.Fill(ui.Rect{X: cx - 2.2, Y: cy + 5.2, W: 4.4, H: 1.4}, color, 0.7)
		strokeLine(painter, cx-8, cy+7.5, cx+8, cy-7.5, 2.0, color)
	case "gear":
		painter.StrokePath(new(ui.Path).Circle(cx, cy, 3.2), 1.8, color)
		painter.StrokePath(new(ui.Path).Circle(cx, cy, 6.8), 1.8, color)
		for i := range 6 {
			a := float64(i) * math.Pi / 3
			cos, sin := float32(math.Cos(a)), float32(math.Sin(a))
			strokeLine(painter, cx+cos*6.8, cy+sin*6.8, cx+cos*9.2, cy+sin*9.2, 2.2, color)
		}
	case "back":
		p := new(ui.Path).MoveTo(cx+3, cy-6.5).LineTo(cx-3.5, cy).LineTo(cx+3, cy+6.5)
		painter.StrokePath(p, 2.2, color)
	case "phone-wave":
		// Compact phone handset + signal wave arc
		p := new(ui.Path).MoveTo(cx-6.5, cy-5.5).
			QuadTo(cx-7, cy+3, cx+1, cy+6.5).
			LineTo(cx+4.5, cy+4).LineTo(cx+2, cy+1.5).LineTo(cx-0.5, cy+2.5).
			QuadTo(cx-3.5, cy+0.5, cx-3, cy-2.5).LineTo(cx-2, cy-4.5).LineTo(cx-4.5, cy-6.5).Close()
		painter.FillPath(p, color)
		w1 := new(ui.Path).MoveTo(cx+2.5, cy-6.5).QuadTo(cx+6.5, cy-5.5, cx+7.5, cy-1.5)
		painter.StrokePath(w1, 1.8, color)
	case "mic", "mic-off":
		painter.Border(ui.Rect{X: cx - 3.2, Y: cy - 8.5, W: 6.4, H: 10}, color, 1.8, 3.2)
		arc := new(ui.Path).MoveTo(cx-6.2, cy-1).QuadTo(cx-6.2, cy+4.8, cx, cy+4.8).QuadTo(cx+6.2, cy+4.8, cx+6.2, cy-1)
		painter.StrokePath(arc, 1.8, color)
		painter.Line(cx, cy+4.8, cx, cy+8.5, 1.8, color)
		painter.Line(cx-3.2, cy+8.5, cx+3.2, cy+8.5, 1.8, color)
		if kind == "mic-off" {
			strokeLine(painter, cx-8, cy-8, cx+8, cy+8, 2.1, color)
		}
	case "spaces":
		painter.Border(ui.Rect{X: cx - 8.5, Y: cy - 7, W: 7.5, H: 6}, color, 1.7, 1.8)
		painter.Border(ui.Rect{X: cx + 1, Y: cy - 7, W: 7.5, H: 6}, color, 1.7, 1.8)
		painter.Border(ui.Rect{X: cx - 8.5, Y: cy + 1, W: 17, H: 6}, color, 1.7, 1.8)
	case "nav":
		strokeLine(painter, cx-3.6, cy+5.8, cx-3.6, cy-5.8, 1.8, color)
		painter.StrokePath(new(ui.Path).MoveTo(cx-6.6, cy-2.8).LineTo(cx-3.6, cy-5.8).LineTo(cx-0.6, cy-2.8), 1.8, color)
		strokeLine(painter, cx+3.6, cy-5.8, cx+3.6, cy+5.8, 1.8, color)
		painter.StrokePath(new(ui.Path).MoveTo(cx+0.6, cy+2.8).LineTo(cx+3.6, cy+5.8).LineTo(cx+6.6, cy+2.8), 1.8, color)
	case "volume", "vol-up", "vol-down", "vol-mute":
		spk := new(ui.Path).MoveTo(cx-8, cy-2.5).LineTo(cx-4.5, cy-2.5).LineTo(cx-0.5, cy-6.5).LineTo(cx-0.5, cy+6.5).LineTo(cx-4.5, cy+2.5).LineTo(cx-8, cy+2.5).Close()
		painter.FillPath(spk, color)
		switch kind {
		case "vol-mute":
			strokeLine(painter, cx+2.5, cy-3.5, cx+8.5, cy+3.5, 1.9, color)
			strokeLine(painter, cx+8.5, cy-3.5, cx+2.5, cy+3.5, 1.9, color)
		case "vol-down":
			w1 := new(ui.Path).MoveTo(cx+2.8, cy-3.5).QuadTo(cx+5.5, cy, cx+2.8, cy+3.5)
			painter.StrokePath(w1, 1.8, color)
		default:
			w1 := new(ui.Path).MoveTo(cx+2.5, cy-3.5).QuadTo(cx+5.2, cy, cx+2.5, cy+3.5)
			w2 := new(ui.Path).MoveTo(cx+5.2, cy-6).QuadTo(cx+9.2, cy, cx+5.2, cy+6)
			painter.StrokePath(w1, 1.8, color)
			painter.StrokePath(w2, 1.8, color)
		}
	case "play-pause":
		tri := new(ui.Path).MoveTo(cx-7.5, cy-5.5).LineTo(cx-0.5, cy).LineTo(cx-7.5, cy+5.5).Close()
		painter.FillPath(tri, color)
		painter.Fill(ui.Rect{X: cx + 2.2, Y: cy - 5.5, W: 2.2, H: 11}, color, 1)
		painter.Fill(ui.Rect{X: cx + 6, Y: cy - 5.5, W: 2.2, H: 11}, color, 1)
	case "backspace":
		body := new(ui.Path).MoveTo(cx-4, cy-6.5).LineTo(cx+8.5, cy-6.5).LineTo(cx+8.5, cy+6.5).LineTo(cx-4, cy+6.5).LineTo(cx-9.5, cy).Close()
		painter.StrokePath(body, 1.8, color)
		strokeLine(painter, cx-1, cy-2.8, cx+4.6, cy+2.8, 1.8, color)
		strokeLine(painter, cx+4.6, cy-2.8, cx-1, cy+2.8, 1.8, color)
	case "undo":
		arc := new(ui.Path).MoveTo(cx-6.5, cy-2).LineTo(cx+1.5, cy-2).QuadTo(cx+7.5, cy-2, cx+7.5, cy+2.5).QuadTo(cx+7.5, cy+6.5, cx+1.5, cy+6.5).LineTo(cx-3, cy+6.5)
		painter.StrokePath(arc, 1.9, color)
		head := new(ui.Path).MoveTo(cx-3, cy-5.8).LineTo(cx-7, cy-2).LineTo(cx-3, cy+1.8)
		painter.StrokePath(head, 1.9, color)
	case "clipboard-paste":
		painter.Border(ui.Rect{X: cx - 8, Y: cy - 5, W: 11, H: 14}, color, 1.8, 2)
		painter.StrokePath(new(ui.Path).MoveTo(cx-3, cy-7).QuadTo(cx-3, cy-9, cx-1, cy-9).LineTo(cx+6, cy-9).QuadTo(cx+8, cy-9, cx+8, cy-7).LineTo(cx+8, cy+3).QuadTo(cx+8, cy+5, cx+5, cy+5), 1.8, color)
		painter.StrokePath(new(ui.Path).MoveTo(cx-2, cy-5).LineTo(cx-2, cy).LineTo(cx+3, cy), 1.8, color)
	case "skip":
		for _, x := range []float32{cx - 7, cx} {
			painter.StrokePath(new(ui.Path).MoveTo(x, cy-6).LineTo(x+6, cy).LineTo(x, cy+6), 2, color)
		}
	case "loading":
		angle := float64(painter.Now().UnixMilli()%900) * 2 * math.Pi / 900
		arc := new(ui.Path).MoveTo(cx+9*float32(math.Cos(angle)), cy+9*float32(math.Sin(angle)))
		for range 36 {
			angle += math.Pi / 24
			arc.LineTo(cx+9*float32(math.Cos(angle)), cy+9*float32(math.Sin(angle)))
		}
		painter.StrokePath(arc, 2, color)
		painter.RepaintNext()
	case "keyboard", "keyboard-down":
		if kind == "keyboard-down" {
			painter.StrokePath(new(ui.Path).MoveTo(cx-4, cy+6).LineTo(cx, cy+9).LineTo(cx+4, cy+6), 1.8, color)
			cy -= 3
		}
		painter.Border(ui.Rect{X: cx - 9, Y: cy - 6, W: 18, H: 12}, color, 1.8, 2.6)
		for _, dx := range []float32{-5, -1.7, 1.7, 5} {
			painter.Fill(ui.Rect{X: cx + dx - 1, Y: cy - 3.2, W: 2, H: 2}, color, 0.7)
		}
		painter.Fill(ui.Rect{X: cx - 4.5, Y: cy + 1.2, W: 9, H: 2}, color, 1)
	case "globe":
		painter.StrokePath(new(ui.Path).Circle(cx, cy, 8), 1.7, color)
		strokeLine(painter, cx-7.8, cy, cx+7.8, cy, 1.5, color)
		strokeLine(painter, cx, cy-7.8, cx, cy+7.8, 1.5, color)
		leftMeridian := new(ui.Path).MoveTo(cx, cy-8).QuadTo(cx-5.5, cy, cx, cy+8)
		rightMeridian := new(ui.Path).MoveTo(cx, cy-8).QuadTo(cx+5.5, cy, cx, cy+8)
		painter.StrokePath(leftMeridian, 1.4, color)
		painter.StrokePath(rightMeridian, 1.4, color)
	case "paperclip":
		p := new(ui.Path).MoveTo(cx+5.5, cy-2.5).
			LineTo(cx-1.5, cy+4.5).
			QuadTo(cx-5, cy+8, cx-7.5, cy+5.5).
			QuadTo(cx-10, cy+3, cx-6.5, cy-0.5).
			LineTo(cx+1.5, cy-8.5).
			QuadTo(cx+4, cy-11, cx+6, cy-9).
			QuadTo(cx+8, cy-7, cx+5.5, cy-4.5).
			LineTo(cx-2, cy+3).
			QuadTo(cx-3.2, cy+4.2, cx-4.2, cy+3.2).
			QuadTo(cx-5.2, cy+2.2, cx-4, cy+1).
			LineTo(cx+2.2, cy-5.2)
		painter.StrokePath(p, 1.8, color)
	case "send":
		painter.Line(cx, cy+6.5, cx, cy-6, 2.2, color)
		head := new(ui.Path).MoveTo(cx-5, cy-1.5).LineTo(cx, cy-6.5).LineTo(cx+5, cy-1.5)
		painter.StrokePath(head, 2.2, color)
	case "arrow-up":
		painter.Line(cx, cy+4.5, cx, cy-4.2, 1.8, color)
		head := new(ui.Path).MoveTo(cx-3.4, cy-0.8).LineTo(cx, cy-4.4).LineTo(cx+3.4, cy-0.8)
		painter.StrokePath(head, 1.8, color)
	case "enter":
		shaft := new(ui.Path).MoveTo(cx+7, cy-5.5).LineTo(cx+7, cy+1.5).LineTo(cx-6.5, cy+1.5)
		painter.StrokePath(shaft, 2.2, color)
		head := new(ui.Path).MoveTo(cx-2.5, cy-2.8).LineTo(cx-7, cy+1.5).LineTo(cx-2.5, cy+5.8)
		painter.StrokePath(head, 2.2, color)
	case "enter-lg":
		shaft := new(ui.Path).MoveTo(cx+10, cy-7.5).LineTo(cx+10, cy+2).LineTo(cx-9, cy+2)
		painter.StrokePath(shaft, 2.6, color)
		head := new(ui.Path).MoveTo(cx-3.2, cy-3.8).LineTo(cx-9.5, cy+2).LineTo(cx-3.2, cy+7.8)
		painter.StrokePath(head, 2.6, color)
	case "chevron-down":
		p := new(ui.Path).MoveTo(cx-4.5, cy-2).LineTo(cx, cy+2.5).LineTo(cx+4.5, cy-2)
		painter.StrokePath(p, 1.9, color)
	case "check":
		p := new(ui.Path).MoveTo(cx-5.5, cy+0.4).LineTo(cx-1.6, cy+4.2).LineTo(cx+5.8, cy-3.6)
		painter.StrokePath(p, 2.2, color)
	case "plus":
		strokeLine(painter, cx-5.5, cy, cx+5.5, cy, 2.0, color)
		strokeLine(painter, cx, cy-5.5, cx, cy+5.5, 2.0, color)
	case "stop":
		painter.Fill(ui.Rect{X: cx - 5.5, Y: cy - 5.5, W: 11, H: 11}, color, 2.5)
	case "close":
		strokeLine(painter, cx-5, cy-5, cx+5, cy+5, 2.0, color)
		strokeLine(painter, cx+5, cy-5, cx-5, cy+5, 2.0, color)
	case "bolt":
		p := new(ui.Path).MoveTo(cx+1.5, cy-8).LineTo(cx-6, cy+1).LineTo(cx-0.5, cy+1).LineTo(cx-1.5, cy+8).LineTo(cx+6, cy-1).LineTo(cx+0.5, cy-1).Close()
		painter.FillPath(p, color)
	case "clipboard":
		// Clean clipboard outline with top clip bar and two subtle text lines.
		painter.Border(ui.Rect{X: cx - 6.5, Y: cy - 6.5, W: 13, H: 15.5}, color, 1.75, 2.2)
		painter.Border(ui.Rect{X: cx - 3.2, Y: cy - 9, W: 6.4, H: 3.8}, color, 1.7, 1.2)
		strokeLine(painter, cx-3.4, cy-0.8, cx+3.4, cy-0.8, 1.6, color)
		strokeLine(painter, cx-3.4, cy+3.0, cx+1.8, cy+3.0, 1.6, color)
	case "chevron-left":
		p := new(ui.Path).MoveTo(cx+2.2, cy-4.8).LineTo(cx-2.4, cy).LineTo(cx+2.2, cy+4.8)
		painter.StrokePath(p, 1.9, color)
	case "search":
		painter.StrokePath(new(ui.Path).Circle(cx-1.2, cy-1.2, 4.2), 1.7, color)
		strokeLine(painter, cx+1.9, cy+1.9, cx+5.6, cy+5.6, 1.8, color)
	case "copy":
		painter.Border(ui.Rect{X: cx - 4.8, Y: cy - 2.6, W: 7.4, H: 8.6}, color, 1.6, 1.6)
		p := new(ui.Path).MoveTo(cx-2.2, cy-4.8).LineTo(cx+3.6, cy-4.8).QuadTo(cx+5.2, cy-4.8, cx+5.2, cy-3.2).LineTo(cx+5.2, cy+3.2)
		painter.StrokePath(p, 1.6, color)
	case "refresh", "refresh-cw":
		arc := new(ui.Path).MoveTo(cx+4.5, cy-2.2).
			CubeTo(cx+3.4, cy-5.2, cx-1.8, cy-6, cx-4.4, cy-2.8).
			CubeTo(cx-6.2, cy+0.2, cx-4.8, cy+4.6, cx-0.8, cy+5.2).
			CubeTo(cx+2.2, cy+5.6, cx+4.6, cy+3.6, cx+5.0, cy+1.2)
		painter.StrokePath(arc, 1.65, color)
		head := new(ui.Path).MoveTo(cx+1.6, cy-2.2).LineTo(cx+4.9, cy-2.0).LineTo(cx+4.6, cy-5.2)
		painter.StrokePath(head, 1.65, color)
	case "arrow-left":
		strokeLine(painter, cx+4.8, cy, cx-4.6, cy, 1.75, color)
		head := new(ui.Path).MoveTo(cx-1.2, cy-3.6).LineTo(cx-4.8, cy).LineTo(cx-1.2, cy+3.6)
		painter.StrokePath(head, 1.75, color)
	case "arrow-right":
		strokeLine(painter, cx-4.8, cy, cx+4.6, cy, 1.75, color)
		head := new(ui.Path).MoveTo(cx+1.2, cy-3.6).LineTo(cx+4.8, cy).LineTo(cx+1.2, cy+3.6)
		painter.StrokePath(head, 1.75, color)
	case "play":
		tri := new(ui.Path).MoveTo(cx-3.4, cy-4.8).LineTo(cx+4.6, cy).LineTo(cx-3.4, cy+4.8).Close()
		painter.FillPath(tri, color)
	case "trash":
		strokeLine(painter, cx-5.2, cy-3.6, cx+5.2, cy-3.6, 1.65, color)
		strokeLine(painter, cx-2.0, cy-5.6, cx+2.0, cy-5.6, 1.65, color)
		painter.Border(ui.Rect{X: cx - 3.8, Y: cy - 3.6, W: 7.6, H: 9.2}, color, 1.6, 1.4)
	case "sparkles":
		p := new(ui.Path).MoveTo(cx, cy-5.8).
			QuadTo(cx+0.8, cy-0.8, cx+5.8, cy).
			QuadTo(cx+0.8, cy+0.8, cx, cy+5.8).
			QuadTo(cx-0.8, cy+0.8, cx-5.8, cy).
			QuadTo(cx-0.8, cy-0.8, cx, cy-5.8).Close()
		painter.FillPath(p, color)
	case "eye":
		p := new(ui.Path).MoveTo(cx-6, cy).QuadTo(cx, cy-5.2, cx+6, cy).QuadTo(cx, cy+5.2, cx-6, cy).Close()
		painter.StrokePath(p, 1.65, color)
		painter.FillPath(new(ui.Path).Circle(cx, cy, 1.9), color)
	case "save":
		painter.Border(ui.Rect{X: cx - 5.2, Y: cy - 5.2, W: 10.4, H: 10.4}, color, 1.6, 1.8)
		painter.Border(ui.Rect{X: cx - 2.6, Y: cy - 5.2, W: 5.2, H: 3.4}, color, 1.5, 0.8)
		painter.Border(ui.Rect{X: cx - 2.8, Y: cy + 0.6, W: 5.6, H: 4.6}, color, 1.5, 0.8)
	case "panel-left":
		painter.Border(ui.Rect{X: cx - 5.6, Y: cy - 4.8, W: 11.2, H: 9.6}, color, 1.6, 1.8)
		strokeLine(painter, cx-1.8, cy-4.6, cx-1.8, cy+4.6, 1.55, color)
	case "share":
		strokeLine(painter, cx, cy+1.5, cx, cy-5.2, 1.65, color)
		head := new(ui.Path).MoveTo(cx-2.8, cy-2.4).LineTo(cx, cy-5.4).LineTo(cx+2.8, cy-2.4)
		painter.StrokePath(head, 1.65, color)
		tray := new(ui.Path).MoveTo(cx-4.8, cy-0.5).LineTo(cx-4.8, cy+4.2).QuadTo(cx-4.8, cy+5.2, cx-3.8, cy+5.2).LineTo(cx+3.8, cy+5.2).QuadTo(cx+4.8, cy+5.2, cx+4.8, cy+4.2).LineTo(cx+4.8, cy-0.5)
		painter.StrokePath(tray, 1.65, color)
	case "photo":
		painter.Border(ui.Rect{X: cx - 8.5, Y: cy - 6.5, W: 17, H: 13}, color, 1.8, 2.5)
		painter.FillPath(new(ui.Path).Circle(cx-3.5, cy-2, 1.7), color)
		hill := new(ui.Path).MoveTo(cx-7, cy+5).LineTo(cx-1.5, cy-0.5).LineTo(cx+2, cy+3).LineTo(cx+4.5, cy+0.5).LineTo(cx+7.5, cy+5)
		painter.StrokePath(hill, 1.7, color)
	case "folder":
		p := new(ui.Path).MoveTo(cx-8.5, cy-5.5).LineTo(cx-2, cy-5.5).LineTo(cx, cy-3.2).LineTo(cx+8.5, cy-3.2).LineTo(cx+8.5, cy+6).LineTo(cx-8.5, cy+6).Close()
		painter.StrokePath(p, 1.8, color)
	case "arrow-down":
		painter.Line(cx, cy-4.5, cx, cy+4.2, 1.8, color)
		head := new(ui.Path).MoveTo(cx-3.4, cy+0.8).LineTo(cx, cy+4.4).LineTo(cx+3.4, cy+0.8)
		painter.StrokePath(head, 1.8, color)
	case "chevron-up":
		p := new(ui.Path).MoveTo(cx-4.5, cy+2).LineTo(cx, cy-2.5).LineTo(cx+4.5, cy+2)
		painter.StrokePath(p, 1.9, color)
	case "chevron-right":
		p := new(ui.Path).MoveTo(cx-2.2, cy-4.8).LineTo(cx+2.4, cy).LineTo(cx-2.2, cy+4.8)
		painter.StrokePath(p, 1.9, color)
	case "rotate-ccw":
		arc := new(ui.Path).MoveTo(cx-4.5, cy-2.2).
			CubeTo(cx-3.4, cy-5.2, cx+1.8, cy-6, cx+4.4, cy-2.8).
			CubeTo(cx+6.2, cy+0.2, cx+4.8, cy+4.6, cx+0.8, cy+5.2).
			CubeTo(cx-2.2, cy+5.6, cx-4.6, cy+3.6, cx-5.0, cy+1.2)
		painter.StrokePath(arc, 1.65, color)
		head := new(ui.Path).MoveTo(cx-1.6, cy-2.2).LineTo(cx-4.9, cy-2.0).LineTo(cx-4.6, cy-5.2)
		painter.StrokePath(head, 1.65, color)
	case "file-search":
		painter.Border(ui.Rect{X: cx - 5.4, Y: cy - 5.8, W: 7.8, H: 10.6}, color, 1.55, 1.6)
		painter.StrokePath(new(ui.Path).Circle(cx+2.2, cy+2.0, 2.5), 1.55, color)
		strokeLine(painter, cx+4.0, cy+3.8, cx+6.0, cy+5.8, 1.65, color)
	case "command":
		painter.Border(ui.Rect{X: cx - 2.0, Y: cy - 2.0, W: 4.0, H: 4.0}, color, 1.45, 0.5)
		painter.Border(ui.Rect{X: cx - 5.4, Y: cy - 5.4, W: 3.4, H: 3.4}, color, 1.45, 1.7)
		painter.Border(ui.Rect{X: cx + 2.0, Y: cy - 5.4, W: 3.4, H: 3.4}, color, 1.45, 1.7)
		painter.Border(ui.Rect{X: cx - 5.4, Y: cy + 2.0, W: 3.4, H: 3.4}, color, 1.45, 1.7)
		painter.Border(ui.Rect{X: cx + 2.0, Y: cy + 2.0, W: 3.4, H: 3.4}, color, 1.45, 1.7)
	case "code":
		left := new(ui.Path).MoveTo(cx-2.6, cy-3.6).LineTo(cx-5.8, cy).LineTo(cx-2.6, cy+3.6)
		right := new(ui.Path).MoveTo(cx+2.6, cy-3.6).LineTo(cx+5.8, cy).LineTo(cx+2.6, cy+3.6)
		painter.StrokePath(left, 1.65, color)
		painter.StrokePath(right, 1.65, color)
		strokeLine(painter, cx+1.0, cy-4.4, cx-1.0, cy+4.4, 1.55, color)
	case "terminal":
		prompt := new(ui.Path).MoveTo(cx-5.4, cy-3.4).LineTo(cx-1.8, cy).LineTo(cx-5.4, cy+3.4)
		painter.StrokePath(prompt, 1.75, color)
		strokeLine(painter, cx+0.4, cy+3.6, cx+5.6, cy+3.6, 1.75, color)
	case "redo":
		arc := new(ui.Path).MoveTo(cx+6.5, cy-2).LineTo(cx-1.5, cy-2).QuadTo(cx-7.5, cy-2, cx-7.5, cy+2.5).QuadTo(cx-7.5, cy+6.5, cx-1.5, cy+6.5).LineTo(cx+3, cy+6.5)
		painter.StrokePath(arc, 1.9, color)
		head := new(ui.Path).MoveTo(cx+3, cy-5.8).LineTo(cx+7, cy-2).LineTo(cx+3, cy+1.8)
		painter.StrokePath(head, 1.9, color)
	case "eraser":
		body := new(ui.Path).MoveTo(cx-1.6, cy-4.8).LineTo(cx+5.2, cy-0.6).LineTo(cx+1.6, cy+4.6).LineTo(cx-4.2, cy+4.6).LineTo(cx-5.4, cy+1.8).Close()
		painter.StrokePath(body, 1.6, color)
		strokeLine(painter, cx-5.2, cy+4.8, cx+5.4, cy+4.8, 1.6, color)
	case "arrow-right-to-line":
		strokeLine(painter, cx-5.6, cy, cx+2.0, cy, 1.7, color)
		head := new(ui.Path).MoveTo(cx-0.8, cy-3.2).LineTo(cx+2.4, cy).LineTo(cx-0.8, cy+3.2)
		painter.StrokePath(head, 1.7, color)
		strokeLine(painter, cx+5.0, cy-4.2, cx+5.0, cy+4.2, 1.75, color)
	case "folder-plus":
		p := new(ui.Path).MoveTo(cx-5.8, cy-4.0).LineTo(cx-1.5, cy-4.0).LineTo(cx, cy-2.4).LineTo(cx+5.8, cy-2.4).LineTo(cx+5.8, cy+4.6).LineTo(cx-5.8, cy+4.6).Close()
		painter.StrokePath(p, 1.55, color)
		strokeLine(painter, cx-2.2, cy+1.1, cx+2.2, cy+1.1, 1.55, color)
		strokeLine(painter, cx, cy-1.1, cx, cy+3.3, 1.55, color)
	case "pencil":
		strokeLine(painter, cx-4.8, cy+4.8, cx+3.8, cy-3.8, 1.75, color)
		strokeLine(painter, cx+1.8, cy-4.8, cx+4.8, cy-1.8, 1.65, color)
		tip := new(ui.Path).MoveTo(cx-5.2, cy+5.2).LineTo(cx-2.4, cy+4.4).LineTo(cx-4.4, cy+2.4).Close()
		painter.FillPath(tip, color)
	case "app-window":
		painter.Border(ui.Rect{X: cx - 5.8, Y: cy - 4.8, W: 11.6, H: 9.6}, color, 1.6, 1.8)
		strokeLine(painter, cx-5.6, cy-1.8, cx+5.6, cy-1.8, 1.45, color)
	case "check-square":
		painter.Border(ui.Rect{X: cx - 5.2, Y: cy - 5.2, W: 10.4, H: 10.4}, color, 1.6, 2.0)
		chk := new(ui.Path).MoveTo(cx-2.8, cy+0.2).LineTo(cx-0.6, cy+2.4).LineTo(cx+3.0, cy-2.2)
		painter.StrokePath(chk, 1.7, color)
	case "skip-back":
		painter.Fill(ui.Rect{X: cx - 6.2, Y: cy - 4.8, W: 2.0, H: 9.6}, color, 0.9)
		tri := new(ui.Path).MoveTo(cx+5.4, cy-4.8).LineTo(cx-2.2, cy).LineTo(cx+5.4, cy+4.8).Close()
		painter.FillPath(tri, color)
	case "skip-forward":
		tri := new(ui.Path).MoveTo(cx-5.4, cy-4.8).LineTo(cx+2.2, cy).LineTo(cx-5.4, cy+4.8).Close()
		painter.FillPath(tri, color)
		painter.Fill(ui.Rect{X: cx + 4.2, Y: cy - 4.8, W: 2.0, H: 9.6}, color, 0.9)
	case "rewind":
		t1 := new(ui.Path).MoveTo(cx-0.4, cy-4.4).LineTo(cx-6.0, cy).LineTo(cx-0.4, cy+4.4).Close()
		t2 := new(ui.Path).MoveTo(cx+5.8, cy-4.4).LineTo(cx+0.2, cy).LineTo(cx+5.8, cy+4.4).Close()
		painter.FillPath(t1, color)
		painter.FillPath(t2, color)
	case "fast-forward":
		t1 := new(ui.Path).MoveTo(cx-5.8, cy-4.4).LineTo(cx-0.2, cy).LineTo(cx-5.8, cy+4.4).Close()
		t2 := new(ui.Path).MoveTo(cx+0.4, cy-4.4).LineTo(cx+6.0, cy).LineTo(cx+0.4, cy+4.4).Close()
		painter.FillPath(t1, color)
		painter.FillPath(t2, color)
	case "maximize":
		tl := new(ui.Path).MoveTo(cx-5.2, cy-1.8).LineTo(cx-5.2, cy-5.2).LineTo(cx-1.8, cy-5.2)
		tr := new(ui.Path).MoveTo(cx+1.8, cy-5.2).LineTo(cx+5.2, cy-5.2).LineTo(cx+5.2, cy-1.8)
		bl := new(ui.Path).MoveTo(cx-5.2, cy+1.8).LineTo(cx-5.2, cy+5.2).LineTo(cx-1.8, cy+5.2)
		br := new(ui.Path).MoveTo(cx+1.8, cy+5.2).LineTo(cx+5.2, cy+5.2).LineTo(cx+5.2, cy+1.8)
		painter.StrokePath(tl, 1.65, color)
		painter.StrokePath(tr, 1.65, color)
		painter.StrokePath(bl, 1.65, color)
		painter.StrokePath(br, 1.65, color)
	case "languages":
		// Compact 文 / A translation glyph
		strokeLine(painter, cx-5.8, cy-3.6, cx-0.2, cy-3.6, 1.55, color)
		strokeLine(painter, cx-3.0, cy-5.4, cx-3.0, cy-3.6, 1.55, color)
		strokeLine(painter, cx-1.2, cy-3.6, cx-5.2, cy+2.4, 1.5, color)
		strokeLine(painter, cx-4.6, cy-1.4, cx-0.8, cy+2.4, 1.5, color)
		aGlyph := new(ui.Path).MoveTo(cx+0.4, cy+5.2).LineTo(cx+3.2, cy-1.6).LineTo(cx+6.0, cy+5.2)
		painter.StrokePath(aGlyph, 1.55, color)
		strokeLine(painter, cx+1.5, cy+2.8, cx+4.9, cy+2.8, 1.45, color)
	case "monitor":
		painter.Border(ui.Rect{X: cx - 5.8, Y: cy - 4.8, W: 11.6, H: 7.8}, color, 1.6, 1.6)
		strokeLine(painter, cx, cy+3.0, cx, cy+5.2, 1.6, color)
		strokeLine(painter, cx-3.2, cy+5.2, cx+3.2, cy+5.2, 1.6, color)
	case "upload":
		strokeLine(painter, cx, cy+1.8, cx, cy-5.0, 1.65, color)
		head := new(ui.Path).MoveTo(cx-2.8, cy-2.2).LineTo(cx, cy-5.2).LineTo(cx+2.8, cy-2.2)
		painter.StrokePath(head, 1.65, color)
		tray := new(ui.Path).MoveTo(cx-4.8, cy+0.8).LineTo(cx-4.8, cy+4.2).QuadTo(cx-4.8, cy+5.2, cx-3.8, cy+5.2).LineTo(cx+3.8, cy+5.2).QuadTo(cx+4.8, cy+5.2, cx+4.8, cy+4.2).LineTo(cx+4.8, cy+0.8)
		painter.StrokePath(tray, 1.65, color)
	case "brightness-down":
		painter.StrokePath(new(ui.Path).Circle(cx, cy, 2.7), 1.65, color)
		for i := range 8 {
			a := float64(i) * math.Pi / 4
			cos, sin := float32(math.Cos(a)), float32(math.Sin(a))
			strokeLine(painter, cx+cos*4.6, cy+sin*4.6, cx+cos*5.8, cy+sin*5.8, 1.6, color)
		}
	case "brightness-up":
		painter.StrokePath(new(ui.Path).Circle(cx, cy, 3.6), 1.75, color)
		for i := range 8 {
			a := float64(i) * math.Pi / 4
			cos, sin := float32(math.Cos(a)), float32(math.Sin(a))
			strokeLine(painter, cx+cos*5.6, cy+sin*5.6, cx+cos*8.0, cy+sin*8.0, 1.75, color)
		}
	case "screenshot":
		tl := new(ui.Path).MoveTo(cx-6.0, cy-2.2).LineTo(cx-6.0, cy-5.2).LineTo(cx-3.0, cy-5.2)
		tr := new(ui.Path).MoveTo(cx+3.0, cy-5.2).LineTo(cx+6.0, cy-5.2).LineTo(cx+6.0, cy-2.2)
		bl := new(ui.Path).MoveTo(cx-6.0, cy+2.2).LineTo(cx-6.0, cy+5.2).LineTo(cx-3.0, cy+5.2)
		br := new(ui.Path).MoveTo(cx+3.0, cy+5.2).LineTo(cx+6.0, cy+5.2).LineTo(cx+6.0, cy+2.2)
		painter.StrokePath(tl, 1.65, color)
		painter.StrokePath(tr, 1.65, color)
		painter.StrokePath(bl, 1.65, color)
		painter.StrokePath(br, 1.65, color)
		painter.StrokePath(new(ui.Path).Circle(cx, cy, 2.0), 1.5, color)
	case "lock":
		painter.Border(ui.Rect{X: cx - 4.8, Y: cy - 0.8, W: 9.6, H: 6.8}, color, 1.65, 1.8)
		shackle := new(ui.Path).MoveTo(cx-2.8, cy-0.8).LineTo(cx-2.8, cy-3.2).
			CubeTo(cx-2.8, cy-5.8, cx+2.8, cy-5.8, cx+2.8, cy-3.2).
			LineTo(cx+2.8, cy-0.8)
		painter.StrokePath(shackle, 1.65, color)
		painter.FillPath(new(ui.Path).Circle(cx, cy+2.5, 1.1), color)
	case "activity":
		// Crisp diagnostic pulse / telemetry waveform glyph.
		p := new(ui.Path).
			MoveTo(cx-7.5, cy+0.5).
			LineTo(cx-4.2, cy+0.5).
			LineTo(cx-2.2, cy-5.2).
			LineTo(cx+1.2, cy+5.4).
			LineTo(cx+3.6, cy-1.8).
			LineTo(cx+5.0, cy+0.5).
			LineTo(cx+7.5, cy+0.5)
		painter.StrokePath(p, 1.75, color)
	}
}

func iconButton(label, icon string, color s.Color, action func()) ui.Element {
	return ui.Box().Role(ui.RoleButton).Label(label).OnClick(action).Style(
		s.Height(44), s.Grow(1), s.Basis(0),
		s.Background(s.Palette.Surface), s.Radius(15),
		s.Align(s.Center), s.Justify(s.Center),
	).Draw(func(painter *ui.Painter, rect ui.Rect) {
		drawIcon(painter, rect, icon, color)
	})
}
