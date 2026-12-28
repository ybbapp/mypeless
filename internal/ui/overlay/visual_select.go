package overlay

import (
	"fmt"
	"math"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/hotkey"
	"github.com/ybbapp/mypeless/internal/i18n"
	"github.com/ybbapp/mypeless/internal/screen"
)

const (
	visualPulseWindowSize     = 180
	visualPulseDuration       = 400 * time.Millisecond
	visualSelectArmTimeout    = 4 * time.Second
	visualSelectFadeTail      = 400 * time.Millisecond
	visualSelectIntroDuration = 320 * time.Millisecond
	visualSelectMinDragSize   = 12.0
	visualShimmerDuration     = 180 * time.Millisecond
)

// VisualSelectPhase describes the lifecycle phase of the zero-dim box-select overlay.
type VisualSelectPhase int

const (
	VisualSelectArmed VisualSelectPhase = iota
	VisualSelectDragging
	VisualSelectCompleted
	VisualSelectCancelled
)

// VisualSelectConfig configures a zero-dim interactive box-selection session.
type VisualSelectConfig struct {
	Bounds      screen.Rect
	Cursor      screen.Point
	HasCursor   bool
	NextSeq     int
	MinDragSize float64
	Timeout     time.Duration
	ArmedAt     time.Time
	OnDragStart func()
	OnSelect    func(globalRect screen.Rect)
	OnCancel    func()
}

// VisualSelectState holds the pure, testable state machine for the zero-dim
// box-selection overlay (1A: click or <12px drag silently cancels).
type VisualSelectState struct {
	mu          sync.Mutex
	bounds      screen.Rect
	cursor      screen.Point
	hasCursor   bool
	start       screen.Point
	current     screen.Point
	phase       VisualSelectPhase
	nextSeq     int
	minDragSize float64
	timeout     time.Duration
	armedAt     time.Time
	onDragStart func()
	onSelect    func(screen.Rect)
	onCancel    func()
	onChange    func()
}

// NewVisualSelectState constructs a VisualSelectState starting in VisualSelectArmed.
func NewVisualSelectState(cfg VisualSelectConfig) *VisualSelectState {
	minSize := cfg.MinDragSize
	if minSize <= 0 {
		minSize = visualSelectMinDragSize
	}
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = visualSelectArmTimeout
	}
	armedAt := cfg.ArmedAt
	if armedAt.IsZero() {
		armedAt = time.Now()
	}
	seq := cfg.NextSeq
	if seq <= 0 {
		seq = 1
	}
	hasCur := cfg.HasCursor || cfg.Cursor.X != 0 || cfg.Cursor.Y != 0
	return &VisualSelectState{
		bounds:      cfg.Bounds,
		cursor:      cfg.Cursor,
		hasCursor:   hasCur,
		phase:       VisualSelectArmed,
		nextSeq:     seq,
		minDragSize: minSize,
		timeout:     timeout,
		armedAt:     armedAt,
		onDragStart: cfg.OnDragStart,
		onSelect:    cfg.OnSelect,
		onCancel:    cfg.OnCancel,
	}
}

func (s *VisualSelectState) setOnChange(fn func()) {
	s.mu.Lock()
	s.onChange = fn
	s.mu.Unlock()
}

func (s *VisualSelectState) Phase() VisualSelectPhase {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.phase
}

func (s *VisualSelectState) SelectionRect() screen.Rect {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.phase != VisualSelectDragging && s.phase != VisualSelectCompleted {
		return screen.Rect{}
	}
	return normalizedRect(s.start, s.current)
}

func (s *VisualSelectState) PointerDown(localX, localY float64) {
	s.mu.Lock()
	if s.phase != VisualSelectArmed {
		s.mu.Unlock()
		return
	}
	pt := screen.Point{X: localX, Y: localY}
	s.start = pt
	s.current = pt
	s.cursor = screen.Point{X: s.bounds.X + localX, Y: s.bounds.Y + localY}
	s.hasCursor = true
	s.phase = VisualSelectDragging
	dragFn := s.onDragStart
	changeFn := s.onChange
	s.mu.Unlock()

	if dragFn != nil {
		dragFn()
	}
	if changeFn != nil {
		changeFn()
	}
}

func (s *VisualSelectState) PointerMove(localX, localY float64) {
	s.mu.Lock()
	if s.phase == VisualSelectCompleted || s.phase == VisualSelectCancelled {
		s.mu.Unlock()
		return
	}
	s.cursor = screen.Point{X: s.bounds.X + localX, Y: s.bounds.Y + localY}
	s.hasCursor = true
	if s.phase == VisualSelectDragging {
		s.current = screen.Point{X: localX, Y: localY}
	}
	changeFn := s.onChange
	s.mu.Unlock()
	if changeFn != nil {
		changeFn()
	}
}

// PointerUp completes a drag selection or silently cancels when width/height < MinDragSize (1A).
func (s *VisualSelectState) PointerUp(localX, localY float64) {
	s.mu.Lock()
	if s.phase != VisualSelectDragging {
		s.mu.Unlock()
		return
	}
	s.current = screen.Point{X: localX, Y: localY}
	rect := normalizedRect(s.start, s.current)
	if rect.Width < s.minDragSize || rect.Height < s.minDragSize {
		s.phase = VisualSelectCancelled
		cancelFn := s.onCancel
		changeFn := s.onChange
		s.mu.Unlock()
		if changeFn != nil {
			changeFn()
		}
		if cancelFn != nil {
			cancelFn()
		}
		return
	}
	globalRect := screen.Rect{
		X:      s.bounds.X + rect.X,
		Y:      s.bounds.Y + rect.Y,
		Width:  rect.Width,
		Height: rect.Height,
	}
	s.phase = VisualSelectCompleted
	selectFn := s.onSelect
	changeFn := s.onChange
	s.mu.Unlock()
	if changeFn != nil {
		changeFn()
	}
	if selectFn != nil {
		selectFn(globalRect)
	}
}

// Cancel immediately cancels the selection session (idempotent).
func (s *VisualSelectState) Cancel() bool {
	s.mu.Lock()
	if s.phase == VisualSelectCompleted || s.phase == VisualSelectCancelled {
		s.mu.Unlock()
		return false
	}
	s.phase = VisualSelectCancelled
	cancelFn := s.onCancel
	changeFn := s.onChange
	s.mu.Unlock()
	if changeFn != nil {
		changeFn()
	}
	if cancelFn != nil {
		cancelFn()
	}
	return true
}

// Expire cancels an armed session if timeout elapsed at now.
func (s *VisualSelectState) Expire(now time.Time) bool {
	s.mu.Lock()
	if s.phase != VisualSelectArmed || now.Sub(s.armedAt) < s.timeout {
		s.mu.Unlock()
		return false
	}
	s.phase = VisualSelectCancelled
	cancelFn := s.onCancel
	changeFn := s.onChange
	s.mu.Unlock()
	if changeFn != nil {
		changeFn()
	}
	if cancelFn != nil {
		cancelFn()
	}
	return true
}

func (s *VisualSelectState) renderSnapshot() (phase VisualSelectPhase, localCur screen.Point, hasCur bool, rect screen.Rect, nextSeq int, armedAt time.Time, timeout time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	phase = s.phase
	hasCur = s.hasCursor
	localCur = screen.Point{X: s.cursor.X - s.bounds.X, Y: s.cursor.Y - s.bounds.Y}
	if phase == VisualSelectDragging || phase == VisualSelectCompleted {
		rect = normalizedRect(s.start, s.current)
	}
	nextSeq = s.nextSeq
	armedAt = s.armedAt
	timeout = s.timeout
	return
}

func normalizedRect(a, b screen.Point) screen.Rect {
	x1 := min(a.X, b.X)
	y1 := min(a.Y, b.Y)
	x2 := max(a.X, b.X)
	y2 := max(a.Y, b.Y)
	return screen.Rect{X: x1, Y: y1, Width: x2 - x1, Height: y2 - y1}
}

// VisualSelectWindowOptions returns the MyGo window configuration for the
// zero-dim full-display selection panel. ShowInactive prevents activating
// Mypeless so the target application never loses focus (zero FocusDrifted).
func VisualSelectWindowOptions(bounds screen.Rect, state *VisualSelectState, tr *i18n.Translator, lang func() domain.Language) mygo.WindowOptions {
	return mygo.WindowOptions{
		Title:             "Mypeless Visual Select",
		X:                 int(math.Round(bounds.X)),
		Y:                 int(math.Round(bounds.Y)),
		Width:             max(1, int(math.Round(bounds.Width))),
		Height:            max(1, int(math.Round(bounds.Height))),
		Frameless:         true,
		Transparent:       true,
		DisableShadow:     true,
		AlwaysOnTop:       true,
		Panel:             true,
		DisableFocus:      false,
		DisableResize:     true,
		DisableMinimize:   true,
		DisableMaximize:   true,
		DisableFullScreen: true,
		SkipTaskbar:       true,
		Hidden:            true,
		Content:           ui.View(NewVisualSelectView(state, tr, lang)),
	}
}

// NewVisualSelectView renders the 0% dim interactive box-selection overlay.
func NewVisualSelectView(state *VisualSelectState, tr *i18n.Translator, lang func() domain.Language) func() {
	tr = translatorOrDefault(tr)
	if lang == nil {
		lang = func() domain.Language { return domain.LanguageEnglish }
	}
	return func() {
		rev := ui.NewSignal(0)
		state.setOnChange(func() {
			rev.Set(rev.Peek() + 1)
		})

		var overlayEl ui.Element
		overlayEl = ui.Box().
			Label("visual-select-overlay").
			Style(
				style.Width(style.Fill),
				style.Height(style.Fill),
				style.Background(style.Transparent),
				style.Cursor(style.CursorCrosshair),
			).
			OnKey(func(e ui.KeyEvent) bool {
				if e.Key == ui.KeyEscape {
					state.Cancel()
					return true
				}
				return false
			}).
			OnPointer(func(e ui.PointerEvent) {
				switch e.Kind {
				case ui.PointerPress:
					if e.Button == 1 {
						state.Cancel()
						return
					}
					state.PointerDown(float64(e.X), float64(e.Y))
					overlayEl.Repaint()
				case ui.PointerMove:
					state.PointerMove(float64(e.X), float64(e.Y))
					overlayEl.Repaint()
				case ui.PointerRelease:
					state.PointerUp(float64(e.X), float64(e.Y))
					overlayEl.Repaint()
				}
			})

		overlayEl.Draw(func(p *ui.Painter, r ui.Rect) {
			phase, cur, hasCur, rect, nextSeq, armedAt, timeout := state.renderSnapshot()
			now := p.Now()

			if phase == VisualSelectCancelled || phase == VisualSelectCompleted {
				return
			}

			// 0% dim backdrop across all phases!
			if phase == VisualSelectArmed {
				elapsed := now.Sub(armedAt)
				alpha := float32(1.0)
				if remaining := timeout - elapsed; remaining < visualSelectFadeTail {
					if remaining <= 0 {
						return
					}
					alpha = float32(remaining) / float32(visualSelectFadeTail)
				}

				cx, cy := float32(cur.X), float32(cur.Y)
				if !hasCur {
					cx, cy = r.W/2, r.H/2
				}

				// 320ms sky-blue wake halo converging onto the crosshair.
				if elapsed < visualSelectIntroDuration {
					t := float32(elapsed) / float32(visualSelectIntroDuration)
					inv := 1 - t
					eased := 1 - inv*inv*inv
					haloR := 36 - 22*eased
					p.Border(
						ui.Rect{X: cx - haloR, Y: cy - haloR, W: haloR * 2, H: haloR * 2},
						style.RGBA(56, 189, 248, (0.85-0.35*eased)*alpha),
						2.2-0.8*eased,
						haloR,
					)
				}

				// Crisp white-outlined sky-blue crosshair arms + center dot.
				arm := float32(10)
				gap := float32(4)
				outer := style.RGBA(255, 255, 255, 0.85*alpha)
				inner := style.RGBA(56, 189, 248, 0.98*alpha)
				drawArm := func(x1, y1, x2, y2 float32) {
					p.Line(x1, y1, x2, y2, 3.0, outer)
					p.Line(x1, y1, x2, y2, 1.5, inner)
				}
				drawArm(cx-gap-arm, cy, cx-gap, cy)
				drawArm(cx+gap, cy, cx+gap+arm, cy)
				drawArm(cx, cy-gap-arm, cx, cy-gap)
				drawArm(cx, cy+gap, cx, cy+gap+arm)
				p.Fill(ui.Rect{X: cx - 1.5, Y: cy - 1.5, W: 3, H: 3}, inner, 1.5)
				p.AnimationFrame()
				return
			}

			// VisualSelectDragging: pure transparent exterior + light sky-blue interior.
			box := clampRectToBounds(ui.Rect{
				X: float32(rect.X),
				Y: float32(rect.Y),
				W: float32(rect.Width),
				H: float32(rect.Height),
			}, r)
			if box.W < 1 || box.H < 1 {
				return
			}
			p.Fill(box, style.RGBA(56, 189, 248, 0.08), 3)
			p.Border(box, style.RGBA(56, 189, 248, 0.95), 1.5, 3)

			// Four 10px x 2px viewfinder corner brackets.
			arm := float32(min(10, min(box.W, box.H)/2))
			stroke := float32(2.0)
			cornerCol := style.RGBA(224, 242, 254, 0.98)
			l, t, ri, b := box.X, box.Y, box.X+box.W, box.Y+box.H
			p.Line(l, t, l+arm, t, stroke, cornerCol)
			p.Line(l, t, l, t+arm, stroke, cornerCol)
			p.Line(ri-arm, t, ri, t, stroke, cornerCol)
			p.Line(ri, t, ri, t+arm, stroke, cornerCol)
			p.Line(l, b, l+arm, b, stroke, cornerCol)
			p.Line(l, b-arm, l, b, stroke, cornerCol)
			p.Line(ri-arm, b, ri, b, stroke, cornerCol)
			p.Line(ri, b-arm, ri, b, stroke, cornerCol)

			// Keep unused nextSeq referenced for badge child.
			_ = nextSeq
		}).Children(func() {
			// Cursor-following tiny translucent hint pill (hidden immediately on PointerDown).
			ui.Show(func() bool {
				_ = rev.Get()
				phase, _, _, _, _, _, _ := state.renderSnapshot()
				return phase == VisualSelectArmed
			}, func() {
				ui.Row().
					Label("visual-select-hint").
					PassThrough(true).
					Style(style.Dynamic(func() style.Attr {
						_ = rev.Get()
						_, cur, hasCur, _, _, _, _ := state.renderSnapshot()
						state.mu.Lock()
						bw, bh := float32(state.bounds.Width), float32(state.bounds.Height)
						state.mu.Unlock()
						x, y := float32(cur.X)+16, float32(cur.Y)+18
						if !hasCur {
							x, y = bw/2+16, bh/2+18
						}
						const estW, estH = float32(190), float32(24)
						if bw > 0 && x+estW > bw-8 {
							x = max(8, float32(cur.X)-estW-12)
						}
						if bh > 0 && y+estH > bh-8 {
							y = max(8, float32(cur.Y)-estH-12)
						}
						return style.Of(
							style.Position(style.Absolute),
							style.Left(x),
							style.Top(y),
							style.Padding(3, 8),
							style.Radius(999),
							style.Background(style.RGBA(15, 23, 42, 0.78)),
							style.BorderWidth(1),
							style.BorderColor(style.RGBA(56, 189, 248, 0.35)),
						)
					})).
					Children(func() {
						ui.Text(func() string {
							return tr.T(lang(), "screen.select.hint")
						}).Style(
							style.FontSize(11),
							style.FontWeight(style.Medium),
							style.TextColor(style.RGBA(241, 245, 249, 0.96)),
							style.NoWrap(true),
						)
					})
			})

			// Live size & marker badge hugging the bottom-right corner while dragging.
			ui.Show(func() bool {
				_ = rev.Get()
				phase, _, _, rect, _, _, _ := state.renderSnapshot()
				return phase == VisualSelectDragging && (rect.Width >= 4 || rect.Height >= 4)
			}, func() {
				ui.Row().
					Label("visual-select-badge").
					PassThrough(true).
					Style(style.Dynamic(func() style.Attr {
						_ = rev.Get()
						_, _, _, rect, _, _, _ := state.renderSnapshot()
						state.mu.Lock()
						bw, bh := float32(state.bounds.Width), float32(state.bounds.Height)
						state.mu.Unlock()
						x := float32(rect.X + rect.Width) - 86
						y := float32(rect.Y + rect.Height) + 6
						if x < 6 {
							x = 6
						}
						if bw > 0 && x+92 > bw-6 {
							x = max(6, bw-98)
						}
						if bh > 0 && y+22 > bh-6 {
							y = max(6, float32(rect.Y)-24)
						}
						return style.Of(
							style.Position(style.Absolute),
							style.Left(x),
							style.Top(y),
							style.Padding(2, 6),
							style.Radius(6),
							style.Background(style.RGBA(15, 23, 42, 0.84)),
							style.BorderWidth(1),
							style.BorderColor(style.RGBA(56, 189, 248, 0.55)),
						)
					})).
					Children(func() {
						ui.Text(func() string {
							_ = rev.Get()
							_, _, _, rect, nextSeq, _, _ := state.renderSnapshot()
							return fmt.Sprintf("%s · %d×%d", domain.VisualMarker(nextSeq), int(math.Round(rect.Width)), int(math.Round(rect.Height)))
						}).Style(
							style.FontSize(10.5),
							style.FontWeight(style.Semibold),
							style.FontFeatures("tnum"),
							style.TextColor(style.RGBA(186, 230, 253, 1)),
							style.NoWrap(true),
						)
					})
			})
		})
	}
}

func clampRectToBounds(box, bounds ui.Rect) ui.Rect {
	x1 := max(bounds.X, min(bounds.X+bounds.W, box.X))
	y1 := max(bounds.Y, min(bounds.Y+bounds.H, box.Y))
	x2 := max(x1, min(bounds.X+bounds.W, box.X+box.W))
	y2 := max(y1, min(bounds.Y+bounds.H, box.Y+box.H))
	return ui.Rect{X: x1, Y: y1, W: x2 - x1, H: y2 - y1}
}

// VisualPulseState tracks the progress of the lightweight click-through
// confirmation shimmer rendered after a screenshot capture.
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
			inv := 1 - progress
			eased := 1 - inv*inv*inv
			fade := inv * inv

			cx := r.X + r.W/2
			cy := r.Y + r.H/2

			ringRadius := float32(28 + 52*eased)
			ringAlpha := float32(0.72 * fade)
			ringWidth := float32(2.6 - 1.4*eased)
			if ringAlpha > 0.01 {
				p.Border(
					ui.Rect{X: cx - ringRadius, Y: cy - ringRadius, W: ringRadius * 2, H: ringRadius * 2},
					style.RGBA(56, 189, 248, ringAlpha),
					max(1, ringWidth),
					ringRadius,
				)
			}

			halfBox := float32(22 + 24*eased)
			arm := float32(13 + 5*eased)
			stroke := float32(2.6)
			bracketColor := style.RGBA(224, 242, 254, float32(0.95*inv))
			left, right := cx-halfBox, cx+halfBox
			top, bottom := cy-halfBox, cy+halfBox
			p.Line(left, top, left+arm, top, stroke, bracketColor)
			p.Line(left, top, left, top+arm, stroke, bracketColor)
			p.Line(right-arm, top, right, top, stroke, bracketColor)
			p.Line(right, top, right, top+arm, stroke, bracketColor)
			p.Line(left, bottom, left+arm, bottom, stroke, bracketColor)
			p.Line(left, bottom-arm, left, bottom, stroke, bracketColor)
			p.Line(right-arm, bottom, right, bottom, stroke, bracketColor)
			p.Line(right, bottom-arm, right, bottom, stroke, bracketColor)

			if progress < 0.45 {
				t := progress / 0.45
				dotRadius := float32(6 * (1 - 0.5*t))
				dotAlpha := float32(0.88 * (1 - t))
				p.Fill(
					ui.Rect{X: cx - dotRadius, Y: cy - dotRadius, W: dotRadius * 2, H: dotRadius * 2},
					style.RGBA(255, 255, 255, dotAlpha),
					dotRadius,
				)
			}

			p.AnimationFrame()
		})
	}
}

// VisualRectShimmerView renders the 180ms click-through confirmation shimmer
// over a captured rectangle with a light [img_N] badge.
func VisualRectShimmerView(state *VisualPulseState, seq int) func() {
	if state == nil {
		state = NewVisualPulseState(time.Time{}, visualShimmerDuration)
	}
	badge := domain.VisualMarker(seq)
	return func() {
		el := ui.Box().
			Label("visual-capture-shimmer").
			Style(
				style.Width(style.Fill),
				style.Height(style.Fill),
				style.Background(style.Transparent),
				style.Align(style.Center),
				style.Justify(style.Center),
			)
		el.Draw(func(p *ui.Painter, r ui.Rect) {
			progress := state.Progress(p.Now())
			if progress >= 1 {
				return
			}
			inv := 1 - progress
			inset := float32(6 * progress)
			box := ui.Rect{
				X: r.X + inset,
				Y: r.Y + inset,
				W: max(0, r.W-inset*2),
				H: max(0, r.H-inset*2),
			}
			p.Fill(box, style.RGBA(56, 189, 248, float32(0.14*inv)), 6)
			p.Border(box, style.RGBA(125, 211, 252, float32(0.95*inv)), 2.0, 6)
			p.AnimationFrame()
		}).Children(func() {
			ui.Row().Style(
				style.Padding(2, 8),
				style.Radius(999),
				style.Background(style.RGBA(14, 165, 233, 0.88)),
			).Children(func() {
				ui.Text(badge).Style(
					style.FontSize(11),
					style.FontWeight(style.Semibold),
					style.TextColor(style.RGBA(255, 255, 255, 1)),
					style.NoWrap(true),
				)
			})
		})
	}
}

// VisualSelectOverlay manages both the zero-dim interactive box-selection
// overlay and the lightweight click-through confirmation shimmer.
type VisualSelectOverlay struct {
	app       *mygo.Application
	tr        *i18n.Translator
	lang      func() domain.Language
	onCapture func(screen.Rect)

	mu           sync.Mutex
	selectWin    *mygo.Window
	selectState  *VisualSelectState
	armTimer     *time.Timer
	selectOpen   bool
	selectGen    uint64
	shimmerWin   *mygo.Window
	shimmerTimer *time.Timer
	shimmerGen   uint64
}

// NewVisualSelectOverlay creates a VisualSelectOverlay bound to app.
func NewVisualSelectOverlay(app *mygo.Application, tr *i18n.Translator, lang func() domain.Language, onCapture func(screen.Rect)) *VisualSelectOverlay {
	if app == nil {
		app = mygo.App
	}
	return &VisualSelectOverlay{
		app:       app,
		tr:        translatorOrDefault(tr),
		lang:      lang,
		onCapture: onCapture,
	}
}

// IsOpen reports whether the interactive box-selection overlay is open.
func (o *VisualSelectOverlay) IsOpen() bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.selectOpen
}

// HandleEsc is wired into hotkey.SetVisualSelectEscInterceptor.
// When the box-selection overlay is open, it cancels only the overlay and
// returns true so Escape never cancels the active voice recording.
func (o *VisualSelectOverlay) HandleEsc() bool {
	o.mu.Lock()
	open := o.selectOpen
	state := o.selectState
	o.mu.Unlock()
	if !open || state == nil {
		return false
	}
	return state.Cancel()
}

// BeginSelect opens the zero-dim box-selection overlay on the cursor's display.
// Mouse shake detection is suspended until the overlay closes.
func (o *VisualSelectOverlay) BeginSelect(nextSeq int, onDragStart func(), onSelect func(screen.Rect)) {
	cur, ok := screen.CursorLocation()
	bounds := screen.DisplayBoundsAt(cur)
	if bounds.Width <= 0 || bounds.Height <= 0 {
		bounds = screen.Rect{X: 0, Y: 0, Width: 1440, Height: 900}
	}
	if !ok {
		cur = screen.Point{X: bounds.X + bounds.Width/2, Y: bounds.Y + bounds.Height/2}
	}
	if onSelect == nil {
		onSelect = o.onCapture
	}

	o.mu.Lock()
	prevWin := o.selectWin
	prevTimer := o.armTimer
	o.selectWin = nil
	o.armTimer = nil
	o.selectOpen = true
	o.selectGen++
	gen := o.selectGen
	o.mu.Unlock()

	if prevTimer != nil {
		prevTimer.Stop()
	}
	hotkey.SetMouseShakeSuspended(true)

	closeOverlay := func(afterClose func()) {
		o.mu.Lock()
		if o.selectGen != gen {
			o.mu.Unlock()
			return
		}
		w := o.selectWin
		t := o.armTimer
		o.selectWin = nil
		o.armTimer = nil
		o.selectState = nil
		o.selectOpen = false
		o.mu.Unlock()

		if t != nil {
			t.Stop()
		}
		hotkey.SetMouseShakeSuspended(false)

		mygo.RunOnMain(func() {
			if w != nil && !w.IsDestroyed() {
				w.Destroy()
			}
			if afterClose != nil {
				go afterClose()
			}
		})
	}

	state := NewVisualSelectState(VisualSelectConfig{
		Bounds:      bounds,
		Cursor:      cur,
		HasCursor:   true,
		NextSeq:     nextSeq,
		MinDragSize: visualSelectMinDragSize,
		Timeout:     visualSelectArmTimeout,
		ArmedAt:     time.Now(),
		OnDragStart: onDragStart,
		OnSelect: func(globalRect screen.Rect) {
			// Critical ordering: close/hide the overlay window FIRST, then let
			// the compositor drop a frame (~16ms) before capturing clean pixels.
			closeOverlay(func() {
				if onSelect != nil {
					time.Sleep(16 * time.Millisecond)
					onSelect(globalRect)
				}
			})
		},
		OnCancel: func() {
			closeOverlay(nil)
		},
	})

	o.mu.Lock()
	o.selectState = state
	o.mu.Unlock()

	mygo.RunOnMain(func() {
		if prevWin != nil && !prevWin.IsDestroyed() {
			prevWin.Destroy()
		}
		o.mu.Lock()
		if !o.selectOpen || o.selectGen != gen {
			o.mu.Unlock()
			return
		}
		o.mu.Unlock()

		win := mygo.NewWindow(VisualSelectWindowOptions(bounds, state, o.tr, o.lang))
		win.SetVisibleOnAllWorkspaces(true)
		win.ShowInactive()

		armTimer := time.AfterFunc(visualSelectArmTimeout, func() {
			state.Expire(time.Now())
		})

		o.mu.Lock()
		if !o.selectOpen || o.selectGen != gen {
			o.mu.Unlock()
			armTimer.Stop()
			if !win.IsDestroyed() {
				win.Destroy()
			}
			return
		}
		o.selectWin = win
		o.armTimer = armTimer
		o.mu.Unlock()
	})
}

// Show displays a lightweight 180x180 click-through pulse window centered at
// the cursor and automatically destroys it after ~400ms.
func (o *VisualSelectOverlay) Show() {
	cur, ok := screen.CursorLocation()
	if !ok {
		bounds := screen.DisplayBoundsAt(cur)
		if bounds.Width <= 0 || bounds.Height <= 0 {
			bounds = screen.Rect{X: 0, Y: 0, Width: 1440, Height: 900}
		}
		cur = screen.Point{X: bounds.X + bounds.Width/2, Y: bounds.Y + bounds.Height/2}
	}
	o.showShimmerWindow(VisualPulseWindowOptions(cur, NewVisualPulseState(time.Now(), visualPulseDuration)), visualPulseDuration)
}

// ShowRect displays a 180ms click-through confirmation shimmer over rect with
// an [img_N] badge.
func (o *VisualSelectOverlay) ShowRect(rect screen.Rect, seq int) {
	if rect.Width < 16 || rect.Height < 16 {
		o.Show()
		return
	}
	state := NewVisualPulseState(time.Now(), visualShimmerDuration)
	opts := mygo.WindowOptions{
		Title:             "Mypeless Capture Confirm",
		X:                 int(math.Round(rect.X)),
		Y:                 int(math.Round(rect.Y)),
		Width:             int(math.Round(rect.Width)),
		Height:            int(math.Round(rect.Height)),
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
		Content:           ui.View(VisualRectShimmerView(state, seq)),
	}
	o.showShimmerWindow(opts, visualShimmerDuration)
}

func (o *VisualSelectOverlay) showShimmerWindow(opts mygo.WindowOptions, duration time.Duration) {
	o.mu.Lock()
	prevWin := o.shimmerWin
	prevTimer := o.shimmerTimer
	o.shimmerWin = nil
	o.shimmerTimer = nil
	o.shimmerGen++
	gen := o.shimmerGen
	o.mu.Unlock()

	if prevTimer != nil {
		prevTimer.Stop()
	}

	mygo.RunOnMain(func() {
		if prevWin != nil && !prevWin.IsDestroyed() {
			prevWin.Destroy()
		}
		o.mu.Lock()
		if o.shimmerGen != gen {
			o.mu.Unlock()
			return
		}
		o.mu.Unlock()

		win := mygo.NewWindow(opts)
		win.SetIgnoreMouseEvents(true)
		win.SetVisibleOnAllWorkspaces(true)
		win.ShowInactive()

		timer := time.AfterFunc(duration+20*time.Millisecond, func() {
			o.mu.Lock()
			if o.shimmerGen != gen {
				o.mu.Unlock()
				return
			}
			w := o.shimmerWin
			o.shimmerWin = nil
			o.shimmerTimer = nil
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
		if o.shimmerGen != gen {
			o.mu.Unlock()
			timer.Stop()
			if !win.IsDestroyed() {
				win.Destroy()
			}
			return
		}
		o.shimmerWin = win
		o.shimmerTimer = timer
		o.mu.Unlock()
	})
}

// Close hides and destroys any open selection or confirmation shimmer window.
func (o *VisualSelectOverlay) Close() {
	o.mu.Lock()
	selWin := o.selectWin
	armTimer := o.armTimer
	wasOpen := o.selectOpen
	o.selectWin = nil
	o.armTimer = nil
	o.selectState = nil
	o.selectOpen = false
	o.selectGen++

	shimWin := o.shimmerWin
	shimTimer := o.shimmerTimer
	o.shimmerWin = nil
	o.shimmerTimer = nil
	o.shimmerGen++
	o.mu.Unlock()

	if armTimer != nil {
		armTimer.Stop()
	}
	if shimTimer != nil {
		shimTimer.Stop()
	}
	if wasOpen {
		hotkey.SetMouseShakeSuspended(false)
	}
	if selWin != nil || shimWin != nil {
		mygo.RunOnMain(func() {
			if selWin != nil && !selWin.IsDestroyed() {
				selWin.Destroy()
			}
			if shimWin != nil && !shimWin.IsDestroyed() {
				shimWin.Destroy()
			}
		})
	}
}
