package ui

import (
	"math"
	"time"

	"github.com/egoist/mygo/style"
	mygoui "github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/domain"
)

const (
	outputPacePreviewHeight = 84
	outputPaceCycleDuration = 4800 * time.Millisecond
)

// outputPaceStage identifies the semantic phase of the settings preview loop.
type outputPaceStage string

const (
	outputPaceStageFastListening outputPaceStage = "fast-listening"
	outputPaceStageFastReveal    outputPaceStage = "fast-reveal"
	outputPaceStageLiveStreaming outputPaceStage = "live-streaming"
	outputPaceStageLivePolishing outputPaceStage = "live-polishing"
)

type outputPaceFrame struct {
	Stage         outputPaceStage
	LitDots       int     // 0..3 background prepared dots in fast mode
	SweepProgress float32 // 0..1 when shimmer sweep is active, -1 otherwise
	FinalOpacity  float32 // 0..1 opacity of final clean text
	DraftRunes    int     // number of revealed runes in live draft mode
	ShowPolished  bool    // whether live mode has switched to polished text
}

func outputPaceFrameAt(live bool, progress float32, draftLen int) outputPaceFrame {
	p := clamp01f(progress)
	if !live {
		f := outputPaceFrame{
			Stage:         outputPaceStageFastListening,
			SweepProgress: -1,
		}
		switch {
		case p >= 0.46:
			f.LitDots = 3
		case p >= 0.34:
			f.LitDots = 2
		case p >= 0.18:
			f.LitDots = 1
		}
		if p >= 0.54 {
			f.Stage = outputPaceStageFastReveal
		}
		if p >= 0.54 && p <= 0.70 {
			f.SweepProgress = (p - 0.54) / 0.16
		}
		if p >= 0.60 {
			fadeIn := smoothstepf(0.60, 0.68, p)
			fadeOut := 1 - smoothstepf(0.93, 0.99, p)
			f.FinalOpacity = fadeIn * fadeOut
		}
		return f
	}

	f := outputPaceFrame{
		Stage:         outputPaceStageLiveStreaming,
		SweepProgress: -1,
	}
	if p >= 0.54 {
		f.Stage = outputPaceStageLivePolishing
	}
	if p < 0.58 {
		tStream := clamp01f((p - 0.04) / 0.46)
		f.DraftRunes = int(math.Round(float64(draftLen) * float64(tStream)))
		if f.DraftRunes < 1 && draftLen > 0 && p >= 0.04 {
			f.DraftRunes = 1
		}
		if f.DraftRunes > draftLen {
			f.DraftRunes = draftLen
		}
	} else {
		f.ShowPolished = true
		f.DraftRunes = draftLen
		fadeOut := 1 - smoothstepf(0.92, 0.99, p)
		f.FinalOpacity = smoothstepf(0.58, 0.65, p) * fadeOut
	}
	if p >= 0.52 && p <= 0.68 {
		f.SweepProgress = (p - 0.52) / 0.16
	}
	return f
}

var (
	previewStageBg       = style.LightDark(style.Hex("#F5F7FB"), style.Hex("#131720"))
	previewStageBorder   = style.LightDark(style.RGBA(15, 23, 42, 0.08), style.RGBA(255, 255, 255, 0.09))
	previewPillBg        = style.LightDark(style.RGBA(255, 255, 255, 0.98), style.RGBA(24, 28, 38, 0.97))
	previewPillBorder    = style.LightDark(style.RGBA(15, 23, 42, 0.11), style.RGBA(255, 255, 255, 0.14))
	previewPillListenBdr = style.LightDark(style.RGBA(239, 68, 68, 0.28), style.RGBA(251, 113, 133, 0.36))
	previewPillDoneBdr   = style.LightDark(style.RGBA(13, 148, 136, 0.32), style.RGBA(45, 212, 191, 0.38))
	previewPillLiveBdr   = style.LightDark(style.RGBA(79, 70, 229, 0.26), style.RGBA(129, 140, 248, 0.36))
	previewPillShadow    = style.LightDark(style.RGBA(15, 23, 42, 0.10), style.RGBA(0, 0, 0, 0.42))
	previewPillRim       = style.LightDark(style.RGBA(255, 255, 255, 0.92), style.RGBA(255, 255, 255, 0.09))
	previewDivider       = style.LightDark(style.RGBA(15, 23, 42, 0.09), style.RGBA(255, 255, 255, 0.10))
	previewRecDot        = style.LightDark(style.Hex("#EF4444"), style.Hex("#FB7185"))
	previewWaveFrom      = style.LightDark(style.Hex("#F43F5E"), style.Hex("#FB7185"))
	previewWaveTo        = style.LightDark(style.Hex("#F97316"), style.Hex("#FBBF24"))
	previewChunkDot      = style.LightDark(style.Hex("#0D9488"), style.Hex("#2DD4BF"))
	previewChunkIdle     = style.LightDark(style.RGBA(15, 23, 42, 0.14), style.RGBA(248, 250, 252, 0.18))
	previewDoneBg        = style.LightDark(style.RGBA(13, 148, 136, 0.12), style.RGBA(45, 212, 191, 0.16))
	previewDoneFg        = style.LightDark(style.Hex("#0F766E"), style.Hex("#5EEAD4"))
	previewLiveTagBg     = style.LightDark(style.RGBA(239, 68, 68, 0.10), style.RGBA(244, 63, 94, 0.18))
	previewLiveTagFg     = style.LightDark(style.Hex("#DC2626"), style.Hex("#FDA4AF"))
	previewPolishBg      = style.LightDark(style.RGBA(79, 70, 229, 0.12), style.RGBA(129, 140, 248, 0.20))
	previewPolishFg      = style.LightDark(style.Hex("#4338CA"), style.Hex("#C7D2FE"))
	previewTextPrimary   = style.LightDark(style.Hex("#0F172A"), style.Hex("#F8FAFC"))
	previewTextDraft     = style.LightDark(style.Hex("#475569"), style.Hex("#CBD5E1"))
	previewShimmerTint   = style.LightDark(style.RGBA(79, 70, 229, 0.14), style.RGBA(165, 180, 252, 0.20))
	previewReviseWash    = style.LightDark(style.RGBA(79, 70, 229, 0.10), style.RGBA(129, 140, 248, 0.16))
)

// renderOutputPacePreview draws a compact looping mini-capsule animation that
// demonstrates the difference between fast after-speaking output and live
// streaming output without walls of technical prose.
func renderOutputPacePreview(s *appState, lang domain.Language, isLive func() bool) {
	tl := mygoui.NewTimeline(mygoui.TimelineOptions{
		Repeat:    mygoui.RepeatForever,
		NonMotion: false,
	})
	progress := tl.Tween(mygoui.Tween{
		From:     0,
		To:       1,
		Duration: outputPaceCycleDuration,
		Ease:     mygoui.Linear,
	})

	mygoui.Watch(isLive, func(next, prev bool) {
		if next != prev {
			tl.Restart()
		}
	})

	fastResult := t(s.tr, lang, "settings.outputPace.previewFastResult")
	liveDraft := t(s.tr, lang, "settings.outputPace.previewLiveDraft")
	liveFinal := t(s.tr, lang, "settings.outputPace.previewLiveFinal")
	badgeDone := t(s.tr, lang, "settings.outputPace.previewBadgeDone")
	badgeLive := t(s.tr, lang, "settings.outputPace.previewBadgeLive")
	badgePolished := t(s.tr, lang, "settings.outputPace.previewBadgePolished")
	draftRunes := []rune(liveDraft)

	el := mygoui.Box().
		Label(t(s.tr, lang, "settings.outputPace.previewLabel")).
		Style(
			style.Width(style.Fill),
			style.Height(outputPacePreviewHeight),
			style.Radius(11),
			style.BorderWidth(1),
			style.BorderColor(previewStageBorder),
			style.Background(previewStageBg),
			style.Overflow(style.Clip),
		)

	el.Draw(func(p *mygoui.Painter, r mygoui.Rect) {
		if r.W <= 0 || r.H <= 0 {
			return
		}
		live := isLive()
		prog := progress.Get()
		if p.ReduceMotion() {
			// Representative crisp resting frame when system Reduce Motion is active.
			if live {
				prog = 0.76
			} else {
				prog = 0.76
			}
		}

		// Subtle ambient backdrop glow centered behind the floating mini capsule.
		glowCol := p.Theme().Resolve(previewChunkDot).Alpha(0.065)
		if live {
			glowCol = p.Theme().Resolve(previewPolishFg).Alpha(0.075)
		}
		p.FillRadialGradient(r, mygoui.RadialGradient{
			Center: mygoui.Point{X: 0.5, Y: 0.5},
			Radius: r.W * 0.42,
			Stops: []mygoui.GradientStop{
				{Color: glowCol, At: 0},
				{Color: style.Transparent, At: 1},
			},
			Oklab: true,
		}, 11)

		if !live {
			drawFastModeMiniCapsule(p, r, prog, badgeDone, fastResult)
		} else {
			drawLiveModeMiniCapsule(p, r, prog, badgeLive, badgePolished, draftRunes, liveFinal)
		}
	})

	mygoui.Effect(func() {
		_ = isLive()
		_ = progress.Get()
		el.Repaint()
	})
}

func drawFastModeMiniCapsule(p *mygoui.Painter, r mygoui.Rect, prog float32, badgeDone, resultText string) {
	frame := outputPaceFrameAt(false, prog, 0)

	// Measure final pill content so the expanded pill hugs both ZH and EN text symmetrically.
	badgeStyle := style.Of(style.FontSize(10), style.FontWeight(style.Semibold))
	badgeSpans := []mygoui.Span{{Text: badgeDone, Style: badgeStyle}}
	badgeLayout := mygoui.ShapeRichText(badgeSpans, style.Attr{}, 0)
	badgeW := badgeLayout.Width + 14

	maxExpandedW := min(r.W-32, float32(360))
	textStyle := style.Of(style.FontSize(12.5), style.FontWeight(style.Medium))
	textSpans := []mygoui.Span{{Text: resultText, Style: textStyle}}
	textLayout := mygoui.ShapeRichText(textSpans, style.Attr{}, max(60, maxExpandedW-badgeW-36))
	expandedW := min(maxExpandedW, max(float32(236), badgeW+9+textLayout.Width+28))

	// Morph cleanly from symmetric compact listening pill (w=192, h=36) to content-hugging final pill.
	expandT := smoothstepf(0.54, 0.65, prog) * (1 - smoothstepf(0.94, 1.00, prog))
	compactW := min(r.W-36, float32(192))
	pillW := lerpf(compactW, expandedW, expandT)
	pillH := lerpf(36, 40, expandT)
	pillR := pillH / 2
	pill := mygoui.Rect{
		X: r.X + (r.W-pillW)/2,
		Y: r.Y + (r.H-pillH)/2,
		W: pillW,
		H: pillH,
	}

	bdrCol := mixColor(p.Theme().Resolve(previewPillListenBdr), p.Theme().Resolve(previewPillDoneBdr), expandT)
	drawMiniCapsuleShell(p, pill, pillR, bdrCol)

	p.Clip(pill, pillR, func() {
		// Phase 1: Compact recording waveform + silent background chunk micro-dots (horizontally balanced).
		listenAlpha := (1 - smoothstepf(0.52, 0.59, prog)) * smoothstepf(0.00, 0.05, prog)
		if prog < 0.05 && prog == 0 {
			listenAlpha = 1
		}
		if listenAlpha > 0.01 {
			cy := pill.Y + pill.H/2
			recCol := p.Theme().Resolve(previewRecDot)

			// Content group total width = 160px, centered symmetrically inside pill.
			contentX := pill.X + (pill.W-160)/2

			// Breathing recording dot.
			dotPulse := float32(0.5 - 0.5*math.Cos(float64(prog)*2*math.Pi*4.5))
			dotX := contentX + 4
			haloR := float32(4.2 + 2.0*dotPulse)
			p.Fill(mygoui.Rect{X: dotX - haloR, Y: cy - haloR, W: haloR * 2, H: haloR * 2}, recCol.Alpha(0.22*listenAlpha), haloR)
			p.Fill(mygoui.Rect{X: dotX - 3.0, Y: cy - 3.0, W: 6.0, H: 6.0}, recCol.Alpha(listenAlpha), 3.0)

			// 11-bar tapered waveform with two quiet speech pauses matching chunk triggers.
			drawMiniWaveform(p, contentX+18, cy, 86, 18, 11, prog, listenAlpha, true)

			// Subtle vertical divider.
			divX := contentX + 114
			p.Fill(mygoui.Rect{X: divX, Y: cy - 7, W: 1, H: 14}, p.Theme().Resolve(previewDivider).Alpha(listenAlpha), 0.5)

			// 3 subtle luminous pre-recognition dots lighting up on pauses.
			dotThresholds := [3]float32{0.18, 0.34, 0.46}
			chunkCol := p.Theme().Resolve(previewChunkDot)
			idleCol := p.Theme().Resolve(previewChunkIdle)
			startX := divX + 14
			for i := range 3 {
				cx := startX + float32(i)*13
				litAt := dotThresholds[i]
				if prog >= litAt {
					age := clamp01f((prog - litAt) / 0.11)
					// Expanding soft glow ring on fresh chunk arrival.
					if age < 1 {
						ringR := float32(2.8 + 5.0*easeOutCubic(age))
						ringA := (1 - age) * 0.44 * listenAlpha
						p.Fill(mygoui.Rect{X: cx - ringR, Y: cy - ringR, W: ringR * 2, H: ringR * 2}, chunkCol.Alpha(ringA), ringR)
					}
					pop := float32(1.0 + 0.30*(1-easeOutCubic(min(age*1.8, 1))))
					rad := 2.6 * pop
					p.Fill(mygoui.Rect{X: cx - rad, Y: cy - rad, W: rad * 2, H: rad * 2}, chunkCol.Alpha(0.92*listenAlpha), rad)
				} else {
					rad := float32(2.1)
					p.Fill(mygoui.Rect{X: cx - rad, Y: cy - rad, W: rad * 2, H: rad * 2}, idleCol.Alpha(listenAlpha), rad)
				}
			}
		}

		// Phase 2: One-shot clean final text glide-in (zero mid-sentence rewrites).
		if frame.FinalOpacity > 0.01 {
			alpha := frame.FinalOpacity
			yOffset := (1 - easeOutCubic(clamp01f((prog-0.60)/0.08))) * 3.0
			cy := pill.Y + pill.H/2 + yOffset

			// Compact "Done" / "成稿" pill badge + complete sentence centered cleanly inside pill.
			totalContentW := badgeW + 9 + textLayout.Width
			badgeH := float32(20)
			badgeX := pill.X + max(12, (pill.W-totalContentW)/2)
			badgeY := cy - badgeH/2
			p.Fill(mygoui.Rect{X: badgeX, Y: badgeY, W: badgeW, H: badgeH}, p.Theme().Resolve(previewDoneBg).Alpha(alpha), 10)
			p.TextSpans(badgeLayout, badgeSpans, badgeX+7, badgeY+(badgeH-badgeLayout.Height)/2, p.Theme().Resolve(previewDoneFg).Alpha(alpha))

			textX := badgeX + badgeW + 9
			p.TextSpans(textLayout, textSpans, textX, cy-textLayout.Height/2, p.Theme().Resolve(previewTextPrimary).Alpha(alpha))
		}

		// Soft shimmer light sweep across the pill during transition.
		if frame.SweepProgress >= 0 {
			drawShimmerSweep(p, pill, frame.SweepProgress, p.Theme().Resolve(previewShimmerTint))
		}
	})
}

func drawLiveModeMiniCapsule(p *mygoui.Painter, r mygoui.Rect, prog float32, badgeLive, badgePolished string, draftRunes []rune, finalText string) {
	frame := outputPaceFrameAt(true, prog, len(draftRunes))

	pillW := min(r.W-32, float32(364))
	pillH := float32(62)
	pillR := float32(14)
	pill := mygoui.Rect{
		X: r.X + (r.W-pillW)/2,
		Y: r.Y + (r.H-pillH)/2,
		W: pillW,
		H: pillH,
	}

	bdrCol := p.Theme().Resolve(previewPillLiveBdr)
	drawMiniCapsuleShell(p, pill, pillR, bdrCol)

	p.Clip(pill, pillR, func() {
		// Top compact control bar (24px).
		topCy := pill.Y + 12.5
		isPolishing := frame.ShowPolished || prog >= 0.54

		// Left: recording pulse dot + compact live waveform.
		recCol := p.Theme().Resolve(previewRecDot)
		if isPolishing {
			recCol = p.Theme().Resolve(previewPolishFg)
		}
		dotPulse := float32(0.5 - 0.5*math.Cos(float64(prog)*2*math.Pi*5.0))
		dotX := pill.X + 14
		haloR := float32(3.6 + 1.8*dotPulse)
		p.Fill(mygoui.Rect{X: dotX - haloR, Y: topCy - haloR, W: haloR * 2, H: haloR * 2}, recCol.Alpha(0.22), haloR)
		p.Fill(mygoui.Rect{X: dotX - 2.6, Y: topCy - 2.6, W: 5.2, H: 5.2}, recCol, 2.6)

		waveEnergy := float32(1.0)
		if isPolishing {
			waveEnergy = 0.25
		}
		drawMiniWaveform(p, pill.X+25, topCy, 56, 12, 8, prog, waveEnergy, false)

		// Right: status micro-badge ("实时" -> "已润色").
		badgeTxt := badgeLive
		badgeBg := p.Theme().Resolve(previewLiveTagBg)
		badgeFg := p.Theme().Resolve(previewLiveTagFg)
		if isPolishing {
			badgeTxt = badgePolished
			badgeBg = p.Theme().Resolve(previewPolishBg)
			badgeFg = p.Theme().Resolve(previewPolishFg)
		}
		badgeStyle := style.Of(style.FontSize(9.5), style.FontWeight(style.Semibold))
		badgeSpans := []mygoui.Span{{Text: badgeTxt, Style: badgeStyle}}
		badgeLayout := mygoui.ShapeRichText(badgeSpans, style.Attr{}, 0)
		badgeW := badgeLayout.Width + 12
		badgeH := float32(16)
		badgeX := pill.X + pill.W - badgeW - 10
		badgeY := topCy - badgeH/2
		p.Fill(mygoui.Rect{X: badgeX, Y: badgeY, W: badgeW, H: badgeH}, badgeBg, 8)
		p.TextSpans(badgeLayout, badgeSpans, badgeX+6, badgeY+(badgeH-badgeLayout.Height)/2, badgeFg)

		// Internal hairline divider.
		divY := pill.Y + 25
		p.Fill(mygoui.Rect{X: pill.X + 10, Y: divY, W: pill.W - 20, H: 1}, p.Theme().Resolve(previewDivider), 0.5)

		// Lower live subtitle row (36px).
		subRect := mygoui.Rect{X: pill.X + 12, Y: divY + 1, W: pill.W - 24, H: pill.H - 26}
		subCy := subRect.Y + subRect.H/2
		textStyle := style.Of(style.FontSize(12.5), style.FontWeight(style.Medium))

		if !frame.ShowPolished {
			if frame.DraftRunes > 0 {
				shown := string(draftRunes[:frame.DraftRunes])
				spans := []mygoui.Span{{Text: shown, Style: textStyle}}
				layout := mygoui.ShapeRichText(spans, style.Attr{}, subRect.W-6)
				ty := subCy - layout.Height/2
				p.TextSpans(layout, spans, subRect.X, ty, p.Theme().Resolve(previewTextDraft))

				// Breathing vertical streaming caret.
				caretAlpha := float32(0.35 + 0.65*(0.5-0.5*math.Cos(float64(prog)*2*math.Pi*8.0)))
				caretX := min(subRect.X+layout.Width+2.5, subRect.X+subRect.W-3)
				p.Fill(mygoui.Rect{X: caretX, Y: subCy - 7, W: 2, H: 14}, p.Theme().Resolve(previewPolishFg).Alpha(caretAlpha), 1)
			}
		} else {
			alpha := frame.FinalOpacity
			if alpha > 0.01 {
				spans := []mygoui.Span{{Text: finalText, Style: textStyle}}
				layout := mygoui.ShapeRichText(spans, style.Attr{}, subRect.W)
				ty := subCy - layout.Height/2

				// Brief luminous highlight wash signifying live revision.
				washA := (1 - smoothstepf(0.60, 0.80, prog)) * alpha
				if washA > 0.01 {
					p.Fill(
						mygoui.Rect{X: subRect.X - 3, Y: ty - 2, W: min(layout.Width+6, subRect.W+4), H: layout.Height + 4},
						p.Theme().Resolve(previewReviseWash).Alpha(washA),
						5,
					)
				}
				p.TextSpans(layout, spans, subRect.X, ty, p.Theme().Resolve(previewTextPrimary).Alpha(alpha))
			}
		}

		// Soft shimmer sweep across lower subtitle lane when live polish runs.
		if frame.SweepProgress >= 0 {
			drawShimmerSweep(p, mygoui.Rect{X: pill.X, Y: divY, W: pill.W, H: pill.H - 25}, frame.SweepProgress, p.Theme().Resolve(previewShimmerTint))
		}
	})
}

func drawMiniCapsuleShell(p *mygoui.Painter, pill mygoui.Rect, radius float32, borderCol style.Color) {
	p.Shadow(pill, radius, 0, 3, 10, -2, p.Theme().Resolve(previewPillShadow))
	p.Fill(pill, p.Theme().Resolve(previewPillBg), radius)
	p.InsetShadow(pill, radius, 0, 1, 0, 0, p.Theme().Resolve(previewPillRim))
	p.Border(pill, borderCol, 1, radius)
}

func drawMiniWaveform(p *mygoui.Painter, x, cy, width, maxH float32, count int, prog, alpha float32, withPauses bool) {
	if count <= 0 || alpha <= 0.01 {
		return
	}
	gap := float32(2.6)
	barW := max(2.2, (width-gap*float32(count-1))/float32(count))
	cFrom := p.Theme().Resolve(previewWaveFrom)
	cTo := p.Theme().Resolve(previewWaveTo)

	pauseDip := float32(1.0)
	if withPauses {
		// Soft dips right around the two pause moments (0.18 and 0.34) so the
		// viewer feels the natural pause -> subtle chunk dot cadence.
		d1 := float32(math.Abs(float64(prog - 0.175)))
		d2 := float32(math.Abs(float64(prog - 0.335)))
		if d1 < 0.045 {
			pauseDip = min(pauseDip, 0.24+0.76*(d1/0.045))
		}
		if d2 < 0.045 {
			pauseDip = min(pauseDip, 0.24+0.76*(d2/0.045))
		}
	}

	for i := range count {
		pos := float64(i) / float64(max(1, count-1))
		env := float32(0.45 + 0.55*math.Sin(pos*math.Pi))
		wave := float32(0.32 + 0.68*(0.5+0.5*math.Sin(float64(prog)*2*math.Pi*5.2+float64(i)*0.85)))
		amp := clamp01f(wave * env * pauseDip)
		h := float32(3.2) + (maxH-3.2)*amp
		bx := x + float32(i)*(barW+gap)
		barRect := mygoui.Rect{X: bx, Y: cy - h/2, W: barW, H: h}
		barA := (0.48 + 0.52*amp) * alpha
		p.FillGradient(barRect, mygoui.LinearGradient{
			From:  cTo.Alpha(barA),
			To:    cFrom.Alpha(barA * 0.94),
			Angle: 180,
			Oklab: true,
		}, barW/2)
	}
}

func drawShimmerSweep(p *mygoui.Painter, area mygoui.Rect, t float32, tint style.Color) {
	bandW := max(54, area.W*0.34)
	cx := area.X - bandW*0.5 + (area.W+bandW)*easeOutCubic(clamp01f(t))
	band := mygoui.Rect{X: cx - bandW/2, Y: area.Y, W: bandW, H: area.H}
	envelope := float32(math.Sin(float64(clamp01f(t)) * math.Pi))
	col := tint.Alpha(envelope)
	p.FillGradient(band, mygoui.LinearGradient{
		Angle: 90,
		Stops: []mygoui.GradientStop{
			{Color: style.Transparent, At: 0},
			{Color: col, At: 0.5},
			{Color: style.Transparent, At: 1},
		},
		Oklab: true,
	}, 0)
}

func clamp01f(v float32) float32 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

func lerpf(a, b, t float32) float32 {
	return a + (b-a)*t
}

func smoothstepf(edge0, edge1, x float32) float32 {
	if edge1 <= edge0 {
		if x >= edge1 {
			return 1
		}
		return 0
	}
	t := clamp01f((x - edge0) / (edge1 - edge0))
	return t * t * (3 - 2*t)
}

func easeOutCubic(t float32) float32 {
	u := 1 - clamp01f(t)
	return 1 - u*u*u
}

func mixColor(a, b style.Color, t float32) style.Color {
	k := clamp01f(t)
	return style.Color{
		R: uint8(math.Round(float64(lerpf(float32(a.R), float32(b.R), k)))),
		G: uint8(math.Round(float64(lerpf(float32(a.G), float32(b.G), k)))),
		B: uint8(math.Round(float64(lerpf(float32(a.B), float32(b.B), k)))),
		A: uint8(math.Round(float64(lerpf(float32(a.A), float32(b.A), k)))),
	}
}
