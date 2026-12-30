package overlay

import (
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const (
	finalRevealOpacityDur = 210 * time.Millisecond
	finalRevealSweepDur   = 250 * time.Millisecond
)

var colorFinalRevealSweep = style.LightDark(style.RGBA(79, 70, 229, 0.14), style.RGBA(165, 180, 252, 0.22))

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
