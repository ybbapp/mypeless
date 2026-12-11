package overlay

import (
	"math"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const waveformBarCount = 20

// WaveformView renders an animated multi-bar audio waveform that smoothly
// interpolates toward the latest normalized energy samples.
func WaveformView(levels func() []float32, active func() bool, accent func() style.Color) ui.Element {
	el := ui.Box().
		Label("Waveform").
		Style(style.Width(128), style.Height(24), style.NoShrink(true))

	smoothed := make([]float32, waveformBarCount)
	targets := make([]float32, waveformBarCount)
	var lastFrame time.Time
	isActive := false
	barColor := colorModePTT

	el.Draw(func(p *ui.Painter, r ui.Rect) {
		now := p.Now()
		dt := float32(0.016)
		if !lastFrame.IsZero() {
			elapsed := float32(now.Sub(lastFrame).Seconds())
			if elapsed > 0 && elapsed < 0.25 {
				dt = elapsed
			}
		}
		lastFrame = now

		// Exponential smoothing factor independent of frame rate.
		alpha := float32(1.0 - math.Exp(float64(-dt*18.0)))
		if p.ReduceMotion() {
			alpha = 1
		}

		moving := false
		for i := range waveformBarCount {
			target := targets[i]
			if isActive && !p.ReduceMotion() {
				// Subtle organic micro-motion when audio is quiet so listening feels alive.
				phase := float64(now.UnixMilli())*0.006 + float64(i)*0.45
				floor := float32(0.08 + 0.04*math.Sin(phase))
				if target < floor {
					target = floor
				}
			}
			diff := target - smoothed[i]
			if math.Abs(float64(diff)) > 0.004 {
				smoothed[i] += diff * alpha
				moving = true
			} else {
				smoothed[i] = target
			}
		}

		if (isActive || moving) && !p.ReduceMotion() {
			p.AnimationFrame()
		}

		if r.W <= 0 || r.H <= 0 {
			return
		}

		gap := float32(2.5)
		totalGap := gap * float32(waveformBarCount-1)
		barW := (r.W - totalGap) / float32(waveformBarCount)
		if barW < 2 {
			barW = 2
		}
		minBarH := float32(3.5)
		maxBarH := max(r.H-2, minBarH)
		centerY := r.Y + r.H/2
		resolved := p.Theme().Resolve(barColor)

		for i := range waveformBarCount {
			amp := clamp01(smoothed[i])
			// Gentle center-weighted envelope for a refined capsule silhouette.
			pos := float64(i) / float64(waveformBarCount-1)
			env := float32(0.72 + 0.28*math.Sin(pos*math.Pi))
			h := minBarH + (maxBarH-minBarH)*amp*env
			x := r.X + float32(i)*(barW+gap)
			y := centerY - h/2

			barOpacity := float32(0.45 + 0.55*amp)
			p.Fill(ui.Rect{X: x, Y: y, W: barW, H: h}, resolved.Alpha(barOpacity), barW/2)
		}
	})

	ui.Effect(func() {
		raw := levels()
		isActive = active()
		barColor = accent()
		resampleLevels(raw, targets)
		el.Repaint()
	})

	return el
}

func resampleLevels(src, dst []float32) {
	n := len(dst)
	if n == 0 {
		return
	}
	if len(src) == 0 {
		for i := range dst {
			dst[i] = 0.08
		}
		return
	}
	if len(src) == 1 {
		v := clamp01(src[0])
		for i := range dst {
			dst[i] = v
		}
		return
	}
	// Take the latest window if src has more samples than bars so recent audio drives the wave.
	if len(src) > n {
		src = src[len(src)-n:]
	}
	last := len(src) - 1
	for i := range dst {
		pos := float32(i) * float32(last) / float32(n-1)
		lo := int(pos)
		hi := lo + 1
		if hi > last {
			hi = last
		}
		frac := pos - float32(lo)
		v := src[lo]*(1-frac) + src[hi]*frac
		dst[i] = clamp01(v)
	}
}

func clamp01(v float32) float32 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

// PulseDot draws an active recording dot with an animated outer pulse ring.
func PulseDot(color func() style.Color, active func() bool) ui.Element {
	el := ui.Box().Style(style.Width(16), style.Height(16), style.NoShrink(true))
	dotColor := colorModePTT
	isActive := false

	el.Draw(func(p *ui.Painter, r ui.Rect) {
		cx, cy := r.X+r.W/2, r.Y+r.H/2
		c := p.Theme().Resolve(dotColor)

		pulse := float32(0.5)
		if isActive && !p.ReduceMotion() {
			p.AnimationFrame()
			phase := float64(p.Now().UnixMilli()%1200) / 1200.0
			pulse = float32(0.5 - 0.5*math.Cos(phase*2*math.Pi))
		}

		ringRadius := 4.5 + 3.0*pulse
		ringAlpha := float32(0.32 * (1.0 - 0.65*pulse))
		p.Fill(
			ui.Rect{X: cx - ringRadius, Y: cy - ringRadius, W: ringRadius * 2, H: ringRadius * 2},
			c.Alpha(ringAlpha),
			ringRadius,
		)

		coreR := float32(4.0)
		p.Fill(
			ui.Rect{X: cx - coreR, Y: cy - coreR, W: coreR * 2, H: coreR * 2},
			c,
			coreR,
		)
	})

	ui.Effect(func() {
		dotColor = color()
		isActive = active()
		el.Repaint()
	})

	return el
}

// ActivityDots draws a smooth three-dot animated progress indicator.
func ActivityDots(c style.Color) ui.Element {
	el := ui.Box().Style(style.Width(28), style.Height(14), style.NoShrink(true))

	el.Draw(func(p *ui.Painter, r ui.Rect) {
		resolved := p.Theme().Resolve(c)
		phase := 0.0
		if !p.ReduceMotion() {
			p.AnimationFrame()
			phase = float64(p.Now().UnixMilli()%1000) / 1000.0 * 2 * math.Pi
		}

		cy := r.Y + r.H/2
		spacing := float32(8.0)
		startX := r.X + r.W/2 - spacing
		for i := range 3 {
			wave := float32(0.5 + 0.5*math.Sin(phase-float64(i)*0.85))
			rad := float32(2.2 + 0.9*wave)
			alpha := float32(0.35 + 0.65*wave)
			cx := startX + float32(i)*spacing
			p.Fill(ui.Rect{X: cx - rad, Y: cy - rad, W: rad * 2, H: rad * 2}, resolved.Alpha(alpha), rad)
		}
	})

	return el
}

type iconKind uint8

const (
	iconMic iconKind = iota
	iconCheck
	iconAlert
	iconCancelled
	iconClose
	iconStop
	iconSend
	iconCopy
	iconReplace
	iconInsert
	iconSparkle
	iconChevronDown
	iconChevronUp
)

func drawIcon(kind iconKind, size float32, c style.Color) ui.Element {
	el := ui.Box().Style(style.Width(size), style.Height(size), style.NoShrink(true))

	el.Draw(func(p *ui.Painter, r ui.Rect) {
		col := p.Theme().Resolve(c)
		var path ui.Path
		w, h := r.W, r.H
		x, y := r.X, r.Y
		strokeW := max(size*0.12, 1.4)

		switch kind {
		case iconMic:
			// Capsule mic head + stand arc + stem.
			mw, mh := w*0.36, h*0.52
			mx, my := x+(w-mw)/2, y+h*0.12
			p.Fill(ui.Rect{X: mx, Y: my, W: mw, H: mh}, col, mw/2)
			path.MoveTo(x+w*0.24, y+h*0.46).
				QuadTo(x+w*0.24, y+h*0.76, x+w*0.5, y+h*0.76).
				QuadTo(x+w*0.76, y+h*0.76, x+w*0.76, y+h*0.46)
			path.MoveTo(x+w*0.5, y+h*0.76).LineTo(x+w*0.5, y+h*0.9)
			path.MoveTo(x+w*0.34, y+h*0.9).LineTo(x+w*0.66, y+h*0.9)
			p.StrokePath(&path, strokeW, col)

		case iconCheck:
			path.MoveTo(x+w*0.20, y+h*0.52).
				LineTo(x+w*0.42, y+h*0.74).
				LineTo(x+w*0.80, y+h*0.28)
			p.StrokePath(&path, strokeW*1.15, col)

		case iconAlert:
			// Exclamation mark inside subtle circle.
			p.Border(r, col, strokeW*0.9, min(w, h)/2)
			path.MoveTo(x+w*0.5, y+h*0.28).LineTo(x+w*0.5, y+h*0.56)
			p.StrokePath(&path, strokeW, col)
			dotR := strokeW * 0.65
			p.Fill(ui.Rect{X: x + w*0.5 - dotR, Y: y + h*0.72 - dotR, W: dotR * 2, H: dotR * 2}, col, dotR)

		case iconCancelled:
			p.Border(r, col, strokeW*0.9, min(w, h)/2)
			path.MoveTo(x+w*0.30, y+h*0.70).LineTo(x+w*0.70, y+h*0.30)
			p.StrokePath(&path, strokeW, col)

		case iconClose:
			path.MoveTo(x+w*0.24, y+h*0.24).LineTo(x+w*0.76, y+h*0.76)
			path.MoveTo(x+w*0.76, y+h*0.24).LineTo(x+w*0.24, y+h*0.76)
			p.StrokePath(&path, strokeW, col)

		case iconStop:
			pad := w * 0.24
			p.Fill(ui.Rect{X: x + pad, Y: y + pad, W: w - 2*pad, H: h - 2*pad}, col, 2)

		case iconSend:
			path.MoveTo(x+w*0.5, y+h*0.80).LineTo(x+w*0.5, y+h*0.22)
			path.MoveTo(x+w*0.24, y+h*0.46).LineTo(x+w*0.5, y+h*0.20).LineTo(x+w*0.76, y+h*0.46)
			p.StrokePath(&path, strokeW*1.1, col)

		case iconCopy:
			p.Border(ui.Rect{X: x + w*0.32, Y: y + h*0.16, W: w * 0.52, H: h * 0.56}, col, strokeW*0.85, 2)
			path.MoveTo(x+w*0.20, y+h*0.34).LineTo(x+w*0.20, y+h*0.84).LineTo(x+w*0.68, y+h*0.84)
			p.StrokePath(&path, strokeW*0.85, col)

		case iconReplace:
			path.MoveTo(x+w*0.22, y+h*0.34).LineTo(x+w*0.76, y+h*0.34)
			path.MoveTo(x+w*0.60, y+h*0.18).LineTo(x+w*0.78, y+h*0.34).LineTo(x+w*0.60, y+h*0.50)
			path.MoveTo(x+w*0.78, y+h*0.68).LineTo(x+w*0.24, y+h*0.68)
			path.MoveTo(x+w*0.40, y+h*0.52).LineTo(x+w*0.22, y+h*0.68).LineTo(x+w*0.40, y+h*0.84)
			p.StrokePath(&path, strokeW*0.9, col)

		case iconInsert:
			path.MoveTo(x+w*0.5, y+h*0.18).LineTo(x+w*0.5, y+h*0.82)
			path.MoveTo(x+w*0.34, y+h*0.18).LineTo(x+w*0.66, y+h*0.18)
			path.MoveTo(x+w*0.34, y+h*0.82).LineTo(x+w*0.66, y+h*0.82)
			p.StrokePath(&path, strokeW*0.95, col)

		case iconSparkle:
			cx, cy := x+w*0.5, y+h*0.5
			rOuter := w * 0.42
			rInner := w * 0.14
			path.MoveTo(cx, cy-rOuter).
				QuadTo(cx+rInner, cy-rInner, cx+rOuter, cy).
				QuadTo(cx+rInner, cy+rInner, cx, cy+rOuter).
				QuadTo(cx-rInner, cy+rInner, cx-rOuter, cy).
				QuadTo(cx-rInner, cy-rInner, cx, cy-rOuter).
				Close()
			p.FillPath(&path, col)

		case iconChevronDown:
			path.MoveTo(x+w*0.22, y+h*0.36).LineTo(x+w*0.5, y+h*0.66).LineTo(x+w*0.78, y+h*0.36)
			p.StrokePath(&path, strokeW, col)

		case iconChevronUp:
			path.MoveTo(x+w*0.22, y+h*0.64).LineTo(x+w*0.5, y+h*0.34).LineTo(x+w*0.78, y+h*0.64)
			p.StrokePath(&path, strokeW, col)
		}
	})

	return el
}
