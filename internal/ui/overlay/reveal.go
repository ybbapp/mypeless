package overlay

import (
	"math"
	"time"

	"github.com/egoist/mygo/ui"
)

const (
	// RevealFrame is the ~30 FPS step interval for smooth streaming text reveal.
	RevealFrame = 33 * time.Millisecond
	// revealMinRate and revealMaxRate bound the live streaming pace in runes/sec.
	revealMinRate = 30.0
	revealMaxRate = 160.0
	// revealCatchUp is the target catch-up window for backlog draining.
	revealCatchUp = time.Second
	// revealInstantAppend avoids delaying tiny incremental updates or short phrases.
	revealInstantAppend = 4
)

// RevealRunes returns how many runes of a total-rune draft should be visible
// dt after shown runes were visible. When live is false (stream ended), no
// upper rate cap holds back the remaining text so it catches up within ~1s.
func RevealRunes(shown, total int, dt time.Duration, live bool) int {
	left := total - shown
	if left <= 0 {
		return total
	}
	if dt <= 0 {
		return shown
	}
	rate := min(max(float64(left)/revealCatchUp.Seconds(), revealMinRate), revealMaxRate)
	if !live {
		rate = max(2*float64(left)/revealCatchUp.Seconds(), revealMaxRate)
	}
	step := max(1, int(math.Round(rate*dt.Seconds())))
	return min(total, shown+step)
}

// Revealer paces streaming text updates at rune granularity so sudden bursts
// appear smoothly without splitting multi-byte UTF-8 or CJK characters.
type Revealer struct {
	target []rune
	shown  int
	live   bool
}

// NewRevealer returns an empty Revealer.
func NewRevealer() *Revealer {
	return &Revealer{}
}

// Set updates the target text and live state. It preserves the visible prefix
// when the model appends to existing text and safely clamps to the longest
// common rune prefix if the model revises earlier text.
func (r *Revealer) Set(text string, live bool) {
	next := []rune(text)
	prefix := commonRunePrefix(r.target, next)
	wasCaughtUp := r.shown == len(r.target)
	r.target = next
	r.live = live
	if r.shown > prefix {
		r.shown = prefix
	}
	// Do not artificially delay tiny incremental appends or short completions.
	if wasCaughtUp && len(next)-prefix <= revealInstantAppend {
		r.shown = len(next)
	}
}

// SetImmediate updates the target text and displays all of it immediately.
func (r *Revealer) SetImmediate(text string, live bool) {
	r.target = []rune(text)
	r.shown = len(r.target)
	r.live = live
}

// Advance moves the visible rune count forward by dt and returns the visible text.
func (r *Revealer) Advance(dt time.Duration) string {
	r.shown = RevealRunes(r.shown, len(r.target), dt, r.live)
	return string(r.target[:r.shown])
}

// Flush immediately reveals the full target text and returns it.
func (r *Revealer) Flush() string {
	r.shown = len(r.target)
	return string(r.target)
}

// Reset clears both target and visible state.
func (r *Revealer) Reset() {
	r.target = nil
	r.shown = 0
	r.live = false
}

// Visible returns the currently revealed text.
func (r *Revealer) Visible() string {
	if r.shown <= 0 || len(r.target) == 0 {
		return ""
	}
	return string(r.target[:min(r.shown, len(r.target))])
}

// Target returns the full target text.
func (r *Revealer) Target() string {
	return string(r.target)
}

// Pending reports whether there are still unrevealed runes remaining.
func (r *Revealer) Pending() bool {
	return r.shown < len(r.target)
}

func commonRunePrefix(a, b []rune) int {
	n := min(len(a), len(b))
	for i := range n {
		if a[i] != b[i] {
			return i
		}
	}
	return n
}

// bindRevealedText adapts a reactive text signal into a smoothly paced signal
// driven by c.After ONLY while unrevealed runes remain. Zero idle timers run
// when caught up or after the view unmounts. Uses a pure Memo so Effects never
// write owned signals during render/flush.
func bindRevealedText(c *ui.Context, sourceFn func() string, liveFn func() bool) func() string {
	rev := NewRevealer()
	tick := ui.NewSignal(0)
	initialized := false
	var cancel func()
	var lastTick time.Time
	var lastSeq int

	stopTimer := func() {
		if cancel != nil {
			cancel()
			cancel = nil
		}
	}

	var schedule func()
	schedule = func() {
		if cancel != nil || !rev.Pending() {
			return
		}
		lastTick = c.Now()
		cancel = c.After(RevealFrame, func() {
			cancel = nil
			tick.Set(tick.Get() + 1)
		})
	}

	ui.OnCleanup(stopTimer)

	visible := ui.NewMemo(func() string {
		text := sourceFn()
		live := true
		if liveFn != nil {
			live = liveFn()
		}
		seq := tick.Get()
		if !initialized {
			initialized = true
			lastSeq = seq
			rev.SetImmediate(text, live)
			return rev.Visible()
		}
		if seq != lastSeq {
			lastSeq = seq
			now := c.Now()
			dt := now.Sub(lastTick)
			if dt <= 0 {
				dt = RevealFrame
			}
			lastTick = now
			rev.Set(text, live)
			return rev.Advance(dt)
		}
		rev.Set(text, live)
		return rev.Visible()
	})

	ui.Effect(func() {
		_ = sourceFn()
		if liveFn != nil {
			_ = liveFn()
		}
		_ = tick.Get()
		_ = visible.Get()
		if rev.Pending() {
			schedule()
		} else {
			stopTimer()
		}
	})

	return visible.Get
}
