package overlay

import (
	"math"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const waveformBarCount = 22

// WaveformView renders a refined multi-bar spectrum waveform with smooth
// asymmetric attack/decay interpolation and an Oklab vertical gradient per bar.
func WaveformView(
	levels func() []float32,
	active func() bool,
	gradient func() (style.Color, style.Color),
) ui.Element {
	el := ui.Box().
		Label("Waveform").
		Style(style.Width(106), style.Height(24), style.NoShrink(true))

	smoothed := make([]float32, waveformBarCount)
	targets := make([]float32, waveformBarCount)
	var lastFrame time.Time
	isActive := false
	gradStart := colorModePTTStart
	gradEnd := colorModePTTEnd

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

		// Faster attack than release gives a tactile, responsive voice meter feel.
		alphaUp := float32(1.0 - math.Exp(float64(-dt*24.0)))
		alphaDown := float32(1.0 - math.Exp(float64(-dt*11.5)))
		if p.ReduceMotion() {
			alphaUp, alphaDown = 1, 1
		}

		moving := false
		for i := range waveformBarCount {
			target := targets[i]
			diff := target - smoothed[i]
			if math.Abs(float64(diff)) > 0.003 {
				alpha := alphaDown
				if diff > 0 {
					alpha = alphaUp
				}
				smoothed[i] += diff * alpha
				moving = true
			} else {
				smoothed[i] = target
			}
		}

		if isActive && moving && r.W > 0 && r.H > 0 && !p.ReduceMotion() {
			p.AnimationFrame()
		}

		if r.W <= 0 || r.H <= 0 {
			return
		}

		gap := float32(2.3)
		totalGap := gap * float32(waveformBarCount-1)
		barW := (r.W - totalGap) / float32(waveformBarCount)
		if barW < 2.2 {
			barW = 2.2
		}
		minBarH := float32(3.5)
		maxBarH := max(r.H-2, minBarH)
		centerY := r.Y + r.H/2

		cStart := p.Theme().Resolve(gradStart)
		cEnd := p.Theme().Resolve(gradEnd)

		for i := range waveformBarCount {
			amp := clamp01(smoothed[i])
			pos := float64(i) / float64(waveformBarCount-1)
			// Tapered bell silhouette reminiscent of Dynamic Island voice bars.
			env := float32(0.56 + 0.44*math.Pow(math.Sin(pos*math.Pi), 0.75))
			h := minBarH + (maxBarH-minBarH)*amp*env
			x := r.X + float32(i)*(barW+gap)
			y := centerY - h/2

			opacity := float32(0.42 + 0.58*amp)
			// Blend horizontal position subtly across the spectrum gradient.
			barRect := ui.Rect{X: x, Y: y, W: barW, H: h}
			p.FillGradient(barRect, ui.LinearGradient{
				From:  cEnd.Alpha(opacity),
				To:    cStart.Alpha(opacity * 0.92),
				Angle: 180,
				Oklab: true,
			}, barW/2)
		}
	})

	ui.Effect(func() {
		isActive = active()
		var raw []float32
		if isActive {
			raw = levels()
		}
		gradStart, gradEnd = gradient()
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
		v := displayWaveformLevel(src[0])
		for i := range dst {
			dst[i] = v
		}
		return
	}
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
		dst[i] = displayWaveformLevel(v)
	}
}

const (
	waveformFloorDB = -48.0
	waveformGamma   = 1.25
)

// displayWaveformLevel maps linear microphone RMS [0, 1] onto a perceptual
// dBFS curve so un-AGC'd speech (e.g. Android VOICE_RECOGNITION or distant Mac
// mics at 0.02–0.08 RMS) animates visibly while room noise stays calm and loud
// peaks retain contour without flattening at 1.0.
func displayWaveformLevel(raw float32) float32 {
	if raw != raw || raw <= 0 {
		return 0
	}
	v := clamp01(raw)
	db := 20.0 * math.Log10(float64(v))
	if db <= waveformFloorDB {
		return 0
	}
	norm := clamp01(float32((db - waveformFloorDB) / (-waveformFloorDB)))
	return clamp01(float32(math.Pow(float64(norm), waveformGamma)))
}

func clamp01(v float32) float32 {
	if v != v || v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

// PulseDot draws an active recording indicator with a soft dual-layer breathing aura.
func PulseDot(color func() style.Color, active func() bool) ui.Element {
	el := ui.Box().Style(style.Width(16), style.Height(16), style.NoShrink(true))
	dotColor := colorModePTT
	isActive := false

	el.Draw(func(p *ui.Painter, r ui.Rect) {
		cx, cy := r.X+r.W/2, r.Y+r.H/2
		c := p.Theme().Resolve(dotColor)

		pulse := float32(0.55)
		if isActive && !p.ReduceMotion() {
			p.AnimationFrame()
			phase := float64(p.Now().UnixMilli()%1400) / 1400.0
			pulse = float32(0.5 - 0.5*math.Cos(phase*2*math.Pi))
		}

		// Soft outer ambient halo.
		outerR := 4.8 + 3.1*pulse
		outerAlpha := float32(0.26 * (1.0 - 0.58*pulse))
		p.Fill(
			ui.Rect{X: cx - outerR, Y: cy - outerR, W: outerR * 2, H: outerR * 2},
			c.Alpha(outerAlpha),
			outerR,
		)

		// Tight inner glow ring.
		midR := float32(4.6 + 0.9*pulse)
		p.Fill(
			ui.Rect{X: cx - midR, Y: cy - midR, W: midR * 2, H: midR * 2},
			c.Alpha(0.24),
			midR,
		)

		// Crisp core dot.
		coreR := float32(3.6)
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

// SparklePulse draws a softly breathing AI sparkle badge for the Polishing phase.
func SparklePulse() ui.Element {
	el := ui.Box().Style(style.Width(20), style.Height(20), style.NoShrink(true))

	el.Draw(func(p *ui.Painter, r ui.Rect) {
		cx, cy := r.X+r.W/2, r.Y+r.H/2
		accent := p.Theme().Resolve(colorPolishAccent)
		glow := p.Theme().Resolve(colorPolishGlow)

		pulse := float32(0.55)
		if !p.ReduceMotion() {
			p.AnimationFrame()
			phase := float64(p.Now().UnixMilli()%1600) / 1600.0
			pulse = float32(0.5 - 0.5*math.Cos(phase*2*math.Pi))
		}

		// Soft aurora glow disc behind the star.
		auraR := float32(7.0 + 2.4*pulse)
		p.Fill(
			ui.Rect{X: cx - auraR, Y: cy - auraR, W: auraR * 2, H: auraR * 2},
			glow.Alpha(0.18+0.12*pulse),
			auraR,
		)

		// 4-point star sparkle path.
		rOuter := float32(5.4 + 0.8*pulse)
		rInner := float32(1.75)
		var path ui.Path
		path.MoveTo(cx, cy-rOuter).
			QuadTo(cx+rInner, cy-rInner, cx+rOuter, cy).
			QuadTo(cx+rInner, cy+rInner, cx, cy+rOuter).
			QuadTo(cx-rInner, cy+rInner, cx-rOuter, cy).
			QuadTo(cx-rInner, cy-rInner, cx, cy-rOuter).
			Close()
		p.FillPath(&path, accent)
	})

	return el
}

// ActivityDots draws a smooth three-dot floating wave progress indicator.
func ActivityDots(c style.Color) ui.Element {
	el := ui.Box().Style(style.Width(24), style.Height(14), style.NoShrink(true))

	el.Draw(func(p *ui.Painter, r ui.Rect) {
		resolved := p.Theme().Resolve(c)
		phase := 0.0
		if !p.ReduceMotion() {
			p.AnimationFrame()
			phase = float64(p.Now().UnixMilli()%1050) / 1050.0 * 2 * math.Pi
		}

		baseY := r.Y + r.H/2
		spacing := float32(7.0)
		startX := r.X + r.W/2 - spacing
		for i := range 3 {
			wave := float32(0.5 + 0.5*math.Sin(phase-float64(i)*0.9))
			rad := float32(1.9 + 0.7*wave)
			alpha := float32(0.32 + 0.68*wave)
			cx := startX + float32(i)*spacing
			cy := baseY - 1.6*(wave-0.5)
			p.Fill(ui.Rect{X: cx - rad, Y: cy - rad, W: rad * 2, H: rad * 2}, resolved.Alpha(alpha), rad)
		}
	})

	return el
}

// StreamingCursor draws a softly breathing vertical caret appended to the active
// line during AI streaming output, respecting ReduceMotion.
func StreamingCursor(color func() style.Color) ui.Element {
	el := ui.Box().
		Label("Streaming cursor").
		Style(style.Width(2.5), style.Height(14), style.NoShrink(true))

	cursorColor := colorPolishAccent

	el.Draw(func(p *ui.Painter, r ui.Rect) {
		col := p.Theme().Resolve(cursorColor)
		alpha := float32(0.82)
		if !p.ReduceMotion() {
			p.AnimationFrame()
			phase := float64(p.Now().UnixMilli()%960) / 960.0
			wave := float32(0.5 - 0.5*math.Cos(phase*2*math.Pi))
			alpha = 0.22 + 0.78*wave
		}
		p.Fill(r, col.Alpha(alpha), r.W/2)
	})

	ui.Effect(func() {
		if color != nil {
			cursorColor = color()
		}
		el.Repaint()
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
	iconSparkle
	iconGlobe
	iconShield
	iconArrowRight
	iconBolt
	iconFastForward
	iconCopy
	iconInsert
	iconReturn
	iconReset
	iconImage
)

func drawIcon(kind iconKind, size float32, c style.Color) ui.Element {
	el := ui.Box().Style(style.Width(size), style.Height(size), style.NoShrink(true))

	el.Draw(func(p *ui.Painter, r ui.Rect) {
		col := p.Theme().Resolve(c)
		var path ui.Path
		w, h := r.W, r.H
		x, y := r.X, r.Y
		strokeW := max(size*0.12, 1.3)

		switch kind {
		case iconMic:
			mw, mh := w*0.34, h*0.50
			mx, my := x+(w-mw)/2, y+h*0.12
			p.Fill(ui.Rect{X: mx, Y: my, W: mw, H: mh}, col, mw/2)
			path.MoveTo(x+w*0.24, y+h*0.46).
				QuadTo(x+w*0.24, y+h*0.76, x+w*0.5, y+h*0.76).
				QuadTo(x+w*0.76, y+h*0.76, x+w*0.76, y+h*0.46)
			path.MoveTo(x+w*0.5, y+h*0.76).LineTo(x+w*0.5, y+h*0.90)
			path.MoveTo(x+w*0.34, y+h*0.90).LineTo(x+w*0.66, y+h*0.90)
			p.StrokePath(&path, strokeW, col)

		case iconCheck:
			path.MoveTo(x+w*0.20, y+h*0.52).
				LineTo(x+w*0.42, y+h*0.74).
				LineTo(x+w*0.80, y+h*0.28)
			p.StrokePath(&path, strokeW*1.2, col)

		case iconAlert:
			path.MoveTo(x+w*0.5, y+h*0.22).LineTo(x+w*0.5, y+h*0.56)
			p.StrokePath(&path, strokeW*1.15, col)
			dotR := strokeW * 0.72
			p.Fill(ui.Rect{X: x + w*0.5 - dotR, Y: y + h*0.76 - dotR, W: dotR * 2, H: dotR * 2}, col, dotR)

		case iconCancelled:
			p.Border(r, col, strokeW*0.9, min(w, h)/2)
			path.MoveTo(x+w*0.30, y+h*0.70).LineTo(x+w*0.70, y+h*0.30)
			p.StrokePath(&path, strokeW, col)

		case iconClose:
			path.MoveTo(x+w*0.25, y+h*0.25).LineTo(x+w*0.75, y+h*0.75)
			path.MoveTo(x+w*0.75, y+h*0.25).LineTo(x+w*0.25, y+h*0.75)
			p.StrokePath(&path, strokeW*1.05, col)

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

		case iconGlobe:
			p.Border(ui.Rect{X: x + w*0.10, Y: y + h*0.10, W: w * 0.80, H: h * 0.80}, col, strokeW*0.85, w*0.40)
			path.MoveTo(x+w*0.12, y+h*0.50).LineTo(x+w*0.88, y+h*0.50)
			path.MoveTo(x+w*0.50, y+h*0.12).
				QuadTo(x+w*0.30, y+h*0.50, x+w*0.50, y+h*0.88)
			path.MoveTo(x+w*0.50, y+h*0.12).
				QuadTo(x+w*0.70, y+h*0.50, x+w*0.50, y+h*0.88)
			p.StrokePath(&path, strokeW*0.80, col)

		case iconShield:
			path.MoveTo(x+w*0.50, y+h*0.12).
				LineTo(x+w*0.82, y+h*0.26).
				LineTo(x+w*0.82, y+h*0.54).
				QuadTo(x+w*0.82, y+h*0.78, x+w*0.50, y+h*0.90).
				QuadTo(x+w*0.18, y+h*0.78, x+w*0.18, y+h*0.54).
				LineTo(x+w*0.18, y+h*0.26).
				Close()
			p.StrokePath(&path, strokeW*0.90, col)

		case iconArrowRight:
			path.MoveTo(x+w*0.22, y+h*0.50).LineTo(x+w*0.76, y+h*0.50)
			path.MoveTo(x+w*0.54, y+h*0.28).LineTo(x+w*0.78, y+h*0.50).LineTo(x+w*0.54, y+h*0.72)
			p.StrokePath(&path, strokeW, col)

		case iconBolt:
			path.MoveTo(x+w*0.58, y+h*0.08).
				LineTo(x+w*0.18, y+h*0.56).
				LineTo(x+w*0.48, y+h*0.56).
				LineTo(x+w*0.40, y+h*0.92).
				LineTo(x+w*0.82, y+h*0.42).
				LineTo(x+w*0.52, y+h*0.42).
				Close()
			p.FillPath(&path, col)

		case iconFastForward:
			path.MoveTo(x+w*0.14, y+h*0.24).
				LineTo(x+w*0.50, y+h*0.50).
				LineTo(x+w*0.14, y+h*0.76).
				Close()
			path.MoveTo(x+w*0.52, y+h*0.24).
				LineTo(x+w*0.88, y+h*0.50).
				LineTo(x+w*0.52, y+h*0.76).
				Close()
			p.FillPath(&path, col)

		case iconCopy:
			p.Border(ui.Rect{X: x + w*0.36, Y: y + h*0.34, W: w * 0.50, H: h * 0.54}, col, strokeW*0.90, w*0.12)
			path.MoveTo(x+w*0.26, y+h*0.66).
				LineTo(x+w*0.18, y+h*0.66).
				QuadTo(x+w*0.12, y+h*0.66, x+w*0.12, y+h*0.58).
				LineTo(x+w*0.12, y+h*0.20).
				QuadTo(x+w*0.12, y+h*0.12, x+w*0.20, y+h*0.12).
				LineTo(x+w*0.58, y+h*0.12).
				QuadTo(x+w*0.66, y+h*0.12, x+w*0.66, y+h*0.18).
				LineTo(x+w*0.66, y+h*0.24)
			p.StrokePath(&path, strokeW*0.90, col)

		case iconInsert:
			path.MoveTo(x+w*0.76, y+h*0.20).
				LineTo(x+w*0.76, y+h*0.50).
				QuadTo(x+w*0.76, y+h*0.60, x+w*0.64, y+h*0.60).
				LineTo(x+w*0.24, y+h*0.60)
			path.MoveTo(x+w*0.42, y+h*0.42).
				LineTo(x+w*0.22, y+h*0.60).
				LineTo(x+w*0.42, y+h*0.78)
			p.StrokePath(&path, strokeW*0.95, col)

		case iconReturn:
			path.MoveTo(x+w*0.36, y+h*0.22).
				LineTo(x+w*0.18, y+h*0.38).
				LineTo(x+w*0.36, y+h*0.54)
			path.MoveTo(x+w*0.20, y+h*0.38).
				LineTo(x+w*0.60, y+h*0.38).
				QuadTo(x+w*0.82, y+h*0.38, x+w*0.82, y+h*0.58).
				QuadTo(x+w*0.82, y+h*0.78, x+w*0.60, y+h*0.78).
				LineTo(x+w*0.36, y+h*0.78)
			p.StrokePath(&path, strokeW*0.95, col)

		case iconReset:
			path.MoveTo(x+w*0.24, y+h*0.38).
				QuadTo(x+w*0.36, y+h*0.14, x+w*0.62, y+h*0.19).
				QuadTo(x+w*0.86, y+h*0.26, x+w*0.85, y+h*0.54).
				QuadTo(x+w*0.84, y+h*0.83, x+w*0.54, y+h*0.85).
				QuadTo(x+w*0.28, y+h*0.86, x+w*0.19, y+h*0.62)
			path.MoveTo(x+w*0.21, y+h*0.18).
				LineTo(x+w*0.22, y+h*0.41).
				LineTo(x+w*0.43, y+h*0.36)
			p.StrokePath(&path, strokeW*0.95, col)

		case iconImage:
			// Crisp monochrome image-frame icon matching iconGlobe / iconCopy line weight.
			p.Border(ui.Rect{X: x + w*0.10, Y: y + h*0.16, W: w * 0.80, H: h * 0.68}, col, strokeW*0.90, w*0.14)
			dotR := max(strokeW*0.60, 0.9)
			p.Fill(ui.Rect{X: x + w*0.33 - dotR, Y: y + h*0.37 - dotR, W: dotR * 2, H: dotR * 2}, col, dotR)
			path.MoveTo(x+w*0.16, y+h*0.76).
				LineTo(x+w*0.42, y+h*0.52).
				LineTo(x+w*0.58, y+h*0.64).
				LineTo(x+w*0.72, y+h*0.48).
				LineTo(x+w*0.86, y+h*0.76)
			p.StrokePath(&path, strokeW*0.85, col)
		}
	})

	return el
}
