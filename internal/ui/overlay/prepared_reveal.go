package overlay

import (
	"fmt"
	"math"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/i18n"
)

const (
	preparedChunkMaxDots  = 5
	preparedChunkPulseDur = 560 * time.Millisecond
	finalRevealOpacityDur = 210 * time.Millisecond
	finalRevealSweepDur   = 250 * time.Millisecond
)

var (
	colorPreparedDot      = style.LightDark(style.Hex("#0D9488"), style.Hex("#2DD4BF"))
	colorPreparedDotGlow  = style.LightDark(style.Hex("#14B8A6"), style.Hex("#5EEAD4"))
	colorPreparedOverflow = style.LightDark(style.Hex("#0F766E"), style.Hex("#5EEAD4"))
	colorFinalRevealSweep = style.LightDark(style.RGBA(79, 70, 229, 0.14), style.RGBA(165, 180, 252, 0.22))
)

// preparedDotsSpec returns the number of micro-dots (1..5) and optional compact
// overflow suffix ("·6") for PreparedChunks > 5.
func preparedDotsSpec(count int) (dots int, overflow string) {
	if count <= 0 {
		return 0, ""
	}
	if count <= preparedChunkMaxDots {
		return count, ""
	}
	return preparedChunkMaxDots, fmt.Sprintf("·%d", count)
}

func preparedDotsWidth(count int) float32 {
	dots, overflow := preparedDotsSpec(count)
	if dots == 0 {
		return 0
	}
	w := float32(7) + float32(dots)*4.6 + float32(max(0, dots-1))*5.0 + float32(7)
	if overflow != "" {
		w += 18
		if count >= 10 {
			w += 5
		}
	}
	return w
}

// capsulePreparedChunksDots renders a restrained row of up to 5 luminous
// micro-dots inside the compact 46px listening pill whenever background
// pause-chunk pre-recognition completes a segment (default non-streaming mode).
// When PreparedChunkPulse increments, a one-shot 560ms timeline triggers a soft
// breathing halo bloom on the newest dot and a gentle sheen across the row.
func capsulePreparedChunksDots(
	tr *i18n.Translator,
	snapSig *ui.Signal[domain.AppSnapshot],
	lang func() domain.Language,
) {
	visible := func() bool {
		s := snapSig.Get()
		return s.Capsule.PreparedChunks > 0 && !s.Settings.LiveStreamingEnabled()
	}

	ui.Show(visible, func() {
		pulseTL := ui.NewTimeline(ui.TimelineOptions{Paused: true})
		pulseT := pulseTL.Tween(ui.Tween{
			From:     0,
			To:       1,
			Duration: preparedChunkPulseDur,
			Ease:     ui.Linear,
		})

		lastPulse := 0
		if initPulse := ui.Untrack(func() int { return snapSig.Get().Capsule.PreparedChunkPulse }); initPulse > 0 {
			lastPulse = initPulse
			pulseTL.Restart()
		}

		ui.Watch(func() int {
			return snapSig.Get().Capsule.PreparedChunkPulse
		}, func(next, _ int) {
			if next > lastPulse {
				lastPulse = next
				pulseTL.Restart()
			} else if next == 0 {
				lastPulse = 0
				pulseTL.Pause()
			}
		})

		el := ui.Box().
			Label(func() string {
				return tr.T(lang(), "capsule.preparedChunksLabel", snapSig.Get().Capsule.PreparedChunks)
			}).
			Style(
				style.Height(20),
				style.NoShrink(true),
				style.Dynamic(func() style.Attr {
					return style.Width(preparedDotsWidth(snapSig.Get().Capsule.PreparedChunks))
				}),
			)

		el.Draw(func(p *ui.Painter, r ui.Rect) {
			count := snapSig.Get().Capsule.PreparedChunks
			dots, overflow := preparedDotsSpec(count)
			if dots == 0 || r.W <= 0 || r.H <= 0 {
				return
			}

			t := pulseT.Get()
			pulsing := !pulseTL.Settled() && !p.ReduceMotion()
			dotCol := p.Theme().Resolve(colorPreparedDot)
			glowCol := p.Theme().Resolve(colorPreparedDotGlow)

			cy := r.Y + r.H/2
			dotDiam := float32(4.6)
			dotGap := float32(5.0)
			startX := r.X + 7

			// Soft horizontal sheen sweep across the micro-dots during pulse start.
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
								{Color: style.Transparent, At: 0},
								{Color: glowCol.Alpha(0.16 * env), At: 0.5},
								{Color: style.Transparent, At: 1},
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
					// Smooth ease-out expanding glow halo + gentle core pop (kept crisp inside 20px height).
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
					Style: style.Of(
						style.FontSize(9.5),
						style.FontWeight(style.Semibold),
						style.FontFeatures("tnum"),
					),
				}}
				layout := ui.ShapeRichText(spans, style.Attr{}, 0)
				p.TextSpans(layout, spans, tagX, cy-layout.Height/2, p.Theme().Resolve(colorPreparedOverflow).Alpha(0.88))
			}
		})

		ui.Effect(func() {
			_ = snapSig.Get().Capsule.PreparedChunks
			_ = snapSig.Get().Capsule.PreparedChunkPulse
			_ = pulseT.Get()
			el.Repaint()
		})
	})
}

// newFinalRevealTimeline builds a one-shot ~230ms visual reveal animation
// (opacity fade-in + subtle luminous sheen sweep) for non-streaming final text
// arrival. Purely visual—never delays or blocks actual text injection.
func newFinalRevealTimeline() (tl *ui.Timeline, opacity *ui.Memo[float32], sweep *ui.Memo[float32]) {
	tl = ui.NewTimeline(ui.TimelineOptions{Paused: true})
	opacity = tl.Tween(ui.Tween{
		From:     0.05,
		To:       1.0,
		Duration: finalRevealOpacityDur,
		Ease:     ui.EaseOut,
	})
	sweep = tl.Tween(ui.Tween{
		From:     0.0,
		To:       1.0,
		Duration: finalRevealSweepDur,
		Ease:     ui.Linear,
	}, ui.AtTime(0))
	return tl, opacity, sweep
}
