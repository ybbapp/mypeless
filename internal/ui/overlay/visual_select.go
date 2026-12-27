package overlay

import (
	"math"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/i18n"
	"github.com/ybbapp/mypeless/internal/screen"
)

const (
	visualPulseWindowSize = 180
	visualPulseDuration   = 400 * time.Millisecond
)

// VisualPulseState tracks the progress of the lightweight click-through
// viewfinder pulse rendered around the cursor after a shake capture.
type VisualPulseState struct {
	mu        sync.Mutex
	startedAt time.Time
	duration  time.Duration
}

// NewVisualPulseState constructs a VisualPulseState starting at now.
func NewVisualPulseState(now time.Time, duration time.Duration) *VisualPulseState {
	if duration <= 0 {
		duration = visualPulseDuration
	}
	return &VisualPulseState{
		startedAt: now,
		duration:  duration,
	}
}

// Reset restarts the pulse animation at now.
func (s *VisualPulseState) Reset(now time.Time) {
	s.mu.Lock()
	s.startedAt = now
	s.mu.Unlock()
}

// Progress returns the normalized animation progress in [0, 1] at now.
func (s *VisualPulseState) Progress(now time.Time) float64 {
	s.mu.Lock()
	started := s.startedAt
	dur := s.duration
	s.mu.Unlock()
	if dur <= 0 {
		return 1
	}
	if started.IsZero() {
		return 0
	}
	elapsed := now.Sub(started)
	if elapsed <= 0 {
		return 0
	}
	if elapsed >= dur {
		return 1
	}
	return float64(elapsed) / float64(dur)
}

// Done reports whether the pulse animation has finished at now.
func (s *VisualPulseState) Done(now time.Time) bool {
	return s.Progress(now) >= 1
}

// VisualPulseWindowOptions returns the MyGo window configuration for the
// compact, non-activating, click-through capture pulse overlay centered at cur.
func VisualPulseWindowOptions(cur screen.Point, state *VisualPulseState) mygo.WindowOptions {
	half := visualPulseWindowSize / 2
	return mygo.WindowOptions{
		Title:             "Mypeless Capture Pulse",
		X:                 int(math.Round(cur.X)) - half,
		Y:                 int(math.Round(cur.Y)) - half,
		Width:             visualPulseWindowSize,
		Height:            visualPulseWindowSize,
		Frameless:         true,
		Transparent:       true,
		DisableShadow:     true,
		AlwaysOnTop:       true,
		Panel:             true,
		DisableFocus:      true,
		IgnoreMouseEvents: true,
		DisableResize:     true,
		DisableMinimize:   true,
		DisableMaximize:   true,
		DisableFullScreen: true,
		SkipTaskbar:       true,
		Hidden:            true,
		Content:           ui.View(NewVisualPulseView(state)),
	}
}

// NewVisualPulseView renders only a transparent viewfinder pulse (expanding
// halo ring + four animated corner brackets + brief center flash) with no
// backdrop dim mask and no pointer/key handlers.
func NewVisualPulseView(state *VisualPulseState) func() {
	if state == nil {
		state = NewVisualPulseState(time.Time{}, visualPulseDuration)
	}
	return func() {
		pulseEl := ui.Box().
			Label("visual-capture-pulse").
			Style(
				style.Width(style.Fill),
				style.Height(style.Fill),
				style.Background(style.Transparent),
			)
		pulseEl.Draw(func(p *ui.Painter, r ui.Rect) {
			now := p.Now()
			progress := state.Progress(now)
			if progress >= 1 {
				return
			}
			// Ease-out cubic for crisp initial snap and soft decay.
			inv := 1 - progress
			eased := 1 - inv*inv*inv
			fade := inv * inv

			cx := r.X + r.W/2
			cy := r.Y + r.H/2

			// 1. Expanding outer halo ring.
			ringRadius := float32(28 + 52*eased)
			ringAlpha := float32(0.72 * fade)
			ringWidth := float32(2.6 - 1.4*eased)
			if ringAlpha > 0.01 {
				p.Border(
					ui.Rect{
						X: cx - ringRadius,
						Y: cy - ringRadius,
						W: ringRadius * 2,
						H: ringRadius * 2,
					},
					style.RGBA(56, 189, 248, ringAlpha),
					max(1, ringWidth),
					ringRadius,
				)
			}

			// 2. Four corner viewfinder brackets.
			halfBox := float32(22 + 24*eased)
			arm := float32(13 + 5*eased)
			stroke := float32(2.6)
			bracketColor := style.RGBA(224, 242, 254, float32(0.95*inv))
			left, right := cx-halfBox, cx+halfBox
			top, bottom := cy-halfBox, cy+halfBox
			// Top-left
			p.Line(left, top, left+arm, top, stroke, bracketColor)
			p.Line(left, top, left, top+arm, stroke, bracketColor)
			// Top-right
			p.Line(right-arm, top, right, top, stroke, bracketColor)
			p.Line(right, top, right, top+arm, stroke, bracketColor)
			// Bottom-left
			p.Line(left, bottom, left+arm, bottom, stroke, bracketColor)
			p.Line(left, bottom-arm, left, bottom, stroke, bracketColor)
			// Bottom-right
			p.Line(right-arm, bottom, right, bottom, stroke, bracketColor)
			p.Line(right, bottom-arm, right, bottom, stroke, bracketColor)

			// 3. Brief center shutter shimmer in the first 45% of the animation.
			if progress < 0.45 {
				t := progress / 0.45
				dotRadius := float32(6 * (1 - 0.5*t))
				dotAlpha := float32(0.88 * (1 - t))
				p.Fill(
					ui.Rect{
						X: cx - dotRadius,
						Y: cy - dotRadius,
						W: dotRadius * 2,
						H: dotRadius * 2,
					},
					style.RGBA(255, 255, 255, dotAlpha),
					dotRadius,
				)
			}

			p.AnimationFrame()
		})
	}
}

// VisualSelectOverlay manages the lightweight click-through cursor pulse
// window shown after a shake-triggered screenshot capture.
type VisualSelectOverlay struct {
	app *mygo.Application
	tr  *i18n.Translator

	mu      sync.Mutex
	win     *mygo.Window
	timer   *time.Timer
	showing bool
	gen     uint64
	lang    func() domain.Language
}

// NewVisualSelectOverlay creates a VisualSelectOverlay bound to app.
// The onCapture callback parameter is retained for caller compatibility.
func NewVisualSelectOverlay(app *mygo.Application, tr *i18n.Translator, lang func() domain.Language, _ func(screen.Rect)) *VisualSelectOverlay {
	if app == nil {
		app = mygo.App
	}
	return &VisualSelectOverlay{
		app:  app,
		tr:   translatorOrDefault(tr),
		lang: lang,
	}
}

// Show displays a lightweight 180x180 click-through pulse window centered at
// the cursor and automatically destroys it after ~400ms. Calling Show again
// replaces any in-flight pulse cleanly.
func (o *VisualSelectOverlay) Show() {
	cur, ok := screen.CursorLocation()
	if !ok {
		bounds := screen.DisplayBoundsAt(cur)
		if bounds.Width <= 0 || bounds.Height <= 0 {
			bounds = screen.Rect{X: 0, Y: 0, Width: 1440, Height: 900}
		}
		cur = screen.Point{X: bounds.X + bounds.Width/2, Y: bounds.Y + bounds.Height/2}
	}

	o.mu.Lock()
	prevWin := o.win
	prevTimer := o.timer
	o.win = nil
	o.timer = nil
	o.showing = true
	o.gen++
	gen := o.gen
	o.mu.Unlock()

	if prevTimer != nil {
		prevTimer.Stop()
	}

	mygo.RunOnMain(func() {
		if prevWin != nil && !prevWin.IsDestroyed() {
			prevWin.Destroy()
		}
		o.mu.Lock()
		if !o.showing || o.gen != gen {
			o.mu.Unlock()
			return
		}
		o.mu.Unlock()

		state := NewVisualPulseState(time.Now(), visualPulseDuration)
		win := mygo.NewWindow(VisualPulseWindowOptions(cur, state))
		win.SetIgnoreMouseEvents(true)
		win.SetVisibleOnAllWorkspaces(true)
		win.ShowInactive()

		timer := time.AfterFunc(visualPulseDuration+20*time.Millisecond, func() {
			o.mu.Lock()
			if o.gen != gen {
				o.mu.Unlock()
				return
			}
			w := o.win
			o.win = nil
			o.timer = nil
			o.showing = false
			o.mu.Unlock()
			if w != nil {
				mygo.RunOnMain(func() {
					if !w.IsDestroyed() {
						w.Destroy()
					}
				})
			}
		})

		o.mu.Lock()
		if !o.showing || o.gen != gen {
			o.mu.Unlock()
			timer.Stop()
			if !win.IsDestroyed() {
				win.Destroy()
			}
			return
		}
		o.win = win
		o.timer = timer
		o.mu.Unlock()
	})
}

// Close hides and destroys the pulse overlay window if open.
func (o *VisualSelectOverlay) Close() {
	o.mu.Lock()
	win := o.win
	timer := o.timer
	o.win = nil
	o.timer = nil
	o.showing = false
	o.gen++
	o.mu.Unlock()
	if timer != nil {
		timer.Stop()
	}
	if win != nil {
		mygo.RunOnMain(func() {
			if !win.IsDestroyed() {
				win.Destroy()
			}
		})
	}
}
