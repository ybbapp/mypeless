package overlay

import (
	"fmt"
	"math"
	"strings"
	"sync"
	"sync/atomic"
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
	visualPulseWindowSize           = 180
	visualPulseDuration             = 400 * time.Millisecond
	visualSelectArmTimeout          = 4500 * time.Millisecond
	visualSelectFadeTail            = 500 * time.Millisecond
	visualSelectIntroDuration       = 260 * time.Millisecond
	visualSelectWavePeriod          = 1500 * time.Millisecond
	visualSelectWaveCount           = 3
	visualSelectMinDragSize         = 12.0
	visualSelectMaxUnconsumedShakes = 3
	visualShimmerDuration           = 180 * time.Millisecond
	visualCaptureSettleDelay        = 16 * time.Millisecond
)

// prepareTransparentOverlayView clears MyGo's implicit root element background.
// Without this, MyGo's ui.engine initializes e.root with Palette.Background
// (#18181b dark charcoal grey in DarkTheme, #ffffff in LightTheme) and paints
// an opaque full-window fill before any child view runs, veiling the entire
// screen even when WindowOptions.Transparent is true.
func prepareTransparentOverlayView(c *ui.Context) {
	configureOverlayThemes(c)
	c.Root().Style(style.Background(style.Transparent))
}

func compactVisualSelectHint(tr *i18n.Translator, lang domain.Language) string {
	full := strings.TrimSpace(translatorOrDefault(tr).T(lang, "screen.select.hint"))
	if head, _, ok := strings.Cut(full, " · "); ok && strings.TrimSpace(head) != "" {
		return strings.TrimSpace(head)
	}
	return full
}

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
	Bounds          screen.Rect
	Cursor          screen.Point
	HasCursor       bool
	CursorPosFn     func() (screen.Point, bool)
	OnCursorOutside func(globalCursor screen.Point) (screen.Rect, bool)
	NextSeq         int
	HintSeen        bool
	MinDragSize     float64
	Timeout         time.Duration
	ArmedAt         time.Time
	OnDragStart     func()
	OnSelect        func(globalRect screen.Rect)
	OnCancel        func()
}

// VisualSelectState holds the pure, testable state machine for the zero-dim
// box-selection overlay (1A: click or <12px drag silently cancels).
type VisualSelectState struct {
	mu              sync.Mutex
	bounds          screen.Rect
	cursor          screen.Point
	hasCursor       bool
	cursorPosFn     func() (screen.Point, bool)
	onCursorOutside func(screen.Point) (screen.Rect, bool)
	start           screen.Point
	current         screen.Point
	phase           VisualSelectPhase
	nextSeq         int
	hintSeen        bool
	minDragSize     float64
	timeout         time.Duration
	armedAt         time.Time
	onDragStart     func()
	onSelect        func(screen.Rect)
	onCancel        func()
	onChange        func()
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
	cur := cfg.Cursor
	hasCur := cfg.HasCursor || cfg.Cursor.X != 0 || cfg.Cursor.Y != 0
	if !hasCur && cfg.CursorPosFn != nil {
		if pt, ok := cfg.CursorPosFn(); ok {
			cur = pt
			hasCur = true
		}
	}
	return &VisualSelectState{
		bounds:          cfg.Bounds,
		cursor:          cur,
		hasCursor:       hasCur,
		cursorPosFn:     cfg.CursorPosFn,
		onCursorOutside: cfg.OnCursorOutside,
		phase:           VisualSelectArmed,
		nextSeq:         seq,
		hintSeen:        cfg.HintSeen,
		minDragSize:     minSize,
		timeout:         timeout,
		armedAt:         armedAt,
		onDragStart:     cfg.OnDragStart,
		onSelect:        cfg.OnSelect,
		onCancel:        cfg.OnCancel,
	}
}

// SetBounds updates the overlay window's global display bounds (for example
// when following the cursor across displays while armed).
func (s *VisualSelectState) SetBounds(bounds screen.Rect) {
	if bounds.Width <= 0 || bounds.Height <= 0 {
		return
	}
	s.mu.Lock()
	if s.bounds == bounds {
		s.mu.Unlock()
		return
	}
	s.bounds = bounds
	changeFn := s.onChange
	s.mu.Unlock()
	if changeFn != nil {
		changeFn()
	}
}

// PollCursor refreshes the live global cursor position from CursorPosFn while
// in VisualSelectArmed (before dragging). This ensures the cursor glow tracks
// at 60fps even on macOS where inactive Panel windows do not continuously
// receive PointerMove events.
func (s *VisualSelectState) PollCursor() bool {
	s.mu.Lock()
	if s.phase != VisualSelectArmed || s.cursorPosFn == nil {
		s.mu.Unlock()
		return false
	}
	posFn := s.cursorPosFn
	outsideFn := s.onCursorOutside
	bounds := s.bounds
	s.mu.Unlock()

	cur, ok := posFn()
	if !ok {
		return false
	}

	var nextBounds screen.Rect
	boundsSwitched := false
	if outsideFn != nil && bounds.Width > 0 && bounds.Height > 0 && !rectContainsPoint(bounds, cur) {
		if nb, switched := outsideFn(cur); switched && nb.Width > 0 && nb.Height > 0 {
			nextBounds = nb
			boundsSwitched = true
		}
	}

	s.mu.Lock()
	if s.phase != VisualSelectArmed {
		s.mu.Unlock()
		return false
	}
	changed := !s.hasCursor || s.cursor != cur
	s.cursor = cur
	s.hasCursor = true
	if boundsSwitched && s.bounds != nextBounds {
		s.bounds = nextBounds
		changed = true
	}
	changeFn := s.onChange
	s.mu.Unlock()

	if changed && changeFn != nil {
		changeFn()
	}
	return changed
}

func rectContainsPoint(r screen.Rect, p screen.Point) bool {
	return p.X >= r.X && p.X < r.X+r.Width && p.Y >= r.Y && p.Y < r.Y+r.Height
}

func clampFloat32(v, lo, hi float32) float32 {
	if hi < lo {
		return lo
	}
	return max(lo, min(hi, v))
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

func (s *VisualSelectState) ShouldShowHint() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.phase == VisualSelectArmed && !s.hintSeen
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

func (s *VisualSelectState) renderSnapshot() (phase VisualSelectPhase, localCur screen.Point, hasCur bool, rect screen.Rect, nextSeq int, hintSeen bool, armedAt time.Time, timeout time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	phase = s.phase
	hasCur = s.hasCursor
	localCur = screen.Point{X: s.cursor.X - s.bounds.X, Y: s.cursor.Y - s.bounds.Y}
	if phase == VisualSelectDragging || phase == VisualSelectCompleted {
		rect = normalizedRect(s.start, s.current)
	}
	nextSeq = s.nextSeq
	hintSeen = s.hintSeen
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

func circleRect(cx, cy, r float32) ui.Rect {
	return ui.Rect{X: cx - r, Y: cy - r, W: r * 2, H: r * 2}
}

// drawArmedCursorHalo paints the 0%-dim continuous cursor light-ripple halo:
// soft ambient glow + 3 staggered outward-feathering ripples + 4 delicate
// breathing viewfinder corners + luminous ice-blue/white center core.
func drawArmedCursorHalo(p *ui.Painter, cx, cy float32, elapsed, timeout time.Duration) bool {
	if elapsed < 0 {
		elapsed = 0
	}
	remaining := timeout - elapsed
	if remaining <= 0 {
		return false
	}

	// Smooth fade-in on wake (starts softly visible at frame 0 so wake feels instant).
	introAlpha := float32(1.0)
	if elapsed < visualSelectIntroDuration {
		t := float32(elapsed) / float32(visualSelectIntroDuration)
		introAlpha = 0.22 + 0.78*(t*t*(3-2*t))
	}

	// Soft shrink + fade-out during the exit tail.
	tailAlpha := float32(1.0)
	tailScale := float32(1.0)
	if remaining < visualSelectFadeTail {
		u := float32(remaining) / float32(visualSelectFadeTail)
		tailAlpha = u * u
		tailScale = 0.72 + 0.28*u
	}

	alpha := introAlpha * tailAlpha
	if alpha <= 0.005 {
		return true
	}

	sec := elapsed.Seconds()
	breath := float32(0.5 + 0.5*math.Sin(sec*2*math.Pi/1.35))

	// 1. Soft, luminous radial aura centered under the pointer (Gaussian-like
	// falloff so the cursor visibly glows on both light and dark screens without
	// obstructing nearby text).
	auraR := (34 + 4.5*breath) * tailScale
	p.FillRadialGradient(circleRect(cx, cy, auraR), ui.RadialGradient{
		Stops: []ui.GradientStop{
			{Color: style.RGBA(56, 189, 248, (0.20+0.06*breath)*alpha), At: 0},
			{Color: style.RGBA(125, 211, 252, (0.115+0.035*breath)*alpha), At: 0.34},
			{Color: style.RGBA(56, 189, 248, (0.038+0.014*breath)*alpha), At: 0.68},
			{Color: style.Transparent, At: 1},
		},
	}, auraR)

	// 2. Three staggered continuous expanding light ripples (12px -> 50px).
	periodSec := visualSelectWavePeriod.Seconds()
	for i := range visualSelectWaveCount {
		phase := math.Mod(sec/periodSec+float64(i)/float64(visualSelectWaveCount), 1.0)
		inv := 1.0 - phase
		eased := 1.0 - inv*inv*inv
		radius := float32(12.0+38.0*eased) * tailScale

		fadeIn := 1.0
		if phase < 0.16 {
			fadeIn = math.Sin((phase / 0.16) * (math.Pi / 2))
		}
		fadeOut := math.Pow(inv, 1.75)
		waveAlpha := float32(fadeIn*fadeOut) * alpha
		if waveAlpha <= 0.01 {
			continue
		}

		ring := circleRect(cx, cy, radius)
		// Soft feathered sky-blue outer halo.
		outerW := max(1.0, float32(3.2-1.7*eased))
		p.Border(ring, style.RGBA(56, 189, 248, 0.28*waveAlpha), outerW, radius)
		// Crisp luminous ice-white inner wave crest.
		innerW := max(0.7, float32(1.45-0.72*eased))
		p.Border(ring, style.RGBA(224, 242, 254, 0.82*waveAlpha), innerW, radius)
	}

	// 3. Four delicate breathing viewfinder micro-corners around the pointer.
	half := (13.0 + 1.6*breath) * tailScale
	arm := 4.8 * tailScale
	shadowCol := style.RGBA(15, 23, 42, 0.26*alpha)
	cornerCol := style.RGBA(240, 249, 255, 0.90*alpha)
	drawTick := func(x1, y1, x2, y2 float32) {
		p.Line(x1, y1, x2, y2, 2.2, shadowCol)
		p.Line(x1, y1, x2, y2, 1.25, cornerCol)
	}
	l, t, ri, b := cx-half, cy-half, cx+half, cy+half
	drawTick(l, t, l+arm, t)
	drawTick(l, t, l, t+arm)
	drawTick(ri-arm, t, ri, t)
	drawTick(ri, t, ri, t+arm)
	drawTick(l, b, l+arm, b)
	drawTick(l, b-arm, l, b)
	drawTick(ri-arm, b, ri, b)
	drawTick(ri, b-arm, ri, b)

	// 4. Luminous sky-blue center glow with crisp specular nucleus.
	bloomR := 10.5 * tailScale
	p.FillRadialGradient(circleRect(cx, cy, bloomR), ui.RadialGradient{
		Stops: []ui.GradientStop{
			{Color: style.RGBA(125, 211, 252, 0.44*alpha), At: 0},
			{Color: style.RGBA(56, 189, 248, 0.14*alpha), At: 0.5},
			{Color: style.Transparent, At: 1},
		},
	}, bloomR)
	contrastR := 3.6 * tailScale
	p.Fill(circleRect(cx, cy, contrastR), style.RGBA(15, 23, 42, 0.22*alpha), contrastR)
	coreR := 2.7 * tailScale
	p.Fill(circleRect(cx, cy, coreR), style.RGBA(56, 189, 248, 0.92*alpha), coreR)
	specR := 1.3 * tailScale
	p.Fill(circleRect(cx, cy, specR), style.RGBA(255, 255, 255, 0.98*alpha), specR)

	return true
}

// NewVisualSelectView renders the 0% dim interactive box-selection overlay.
func NewVisualSelectView(state *VisualSelectState, tr *i18n.Translator, lang func() domain.Language) func() {
	tr = translatorOrDefault(tr)
	if lang == nil {
		lang = func() domain.Language { return domain.LanguageEnglish }
	}
	return func() {
		prepareTransparentOverlayView(ui.Current())

		rev := ui.NewSignal(0)
		state.setOnChange(func() {
			rev.Set(rev.Peek() + 1)
		})
		ui.OnCleanup(func() {
			state.setOnChange(nil)
		})

		var animOrigin time.Time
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

		// Poll live system cursor position every display frame while armed so the
		// halo and hint pill smoothly follow the hardware pointer at 60fps even
		// when macOS does not deliver PointerMove to an inactive Panel window.
		ui.OnFrame(func(ui.Frame) bool {
			if state.Phase() != VisualSelectArmed {
				return false
			}
			if state.PollCursor() {
				overlayEl.Repaint()
			}
			return true
		})

		overlayEl.Draw(func(p *ui.Painter, r ui.Rect) {
			phase, cur, hasCur, rect, nextSeq, _, armedAt, timeout := state.renderSnapshot()
			now := p.Now()

			if phase == VisualSelectCancelled || phase == VisualSelectCompleted {
				return
			}

			// 0% dim backdrop across all phases — every pixel outside the cursor
			// halo or selection box stays strictly RGBA(0, 0, 0, 0).
			if phase == VisualSelectArmed {
				if animOrigin.IsZero() {
					if !armedAt.IsZero() && !now.Before(armedAt) && now.Sub(armedAt) < timeout {
						animOrigin = armedAt
					} else {
						animOrigin = now
					}
				}
				elapsed := now.Sub(animOrigin)
				cx, cy := float32(cur.X), float32(cur.Y)
				if !hasCur {
					cx, cy = r.W/2, r.H/2
				} else {
					cx = clampFloat32(cx, 0, r.W)
					cy = clampFloat32(cy, 0, r.H)
				}
				if drawArmedCursorHalo(p, cx, cy, elapsed, timeout) {
					p.AnimationFrame()
				}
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
			p.Fill(box, style.RGBA(56, 189, 248, 0.07), 3)
			// Subtle luminous halo border + crisp primary border.
			p.Border(box, style.RGBA(56, 189, 248, 0.24), 3.5, 3)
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

			_ = nextSeq
		}).Children(func() {
			// First-time minimal hint pill near the cursor ripple; hidden immediately
			// on PointerDown and never shown again once VisualSelectHintSeen is true.
			ui.Show(func() bool {
				_ = rev.Get()
				return state.ShouldShowHint()
			}, func() {
				ui.Row().
					Label("visual-select-hint").
					PassThrough(true).
					Style(style.Dynamic(func() style.Attr {
						_ = rev.Get()
						_, cur, hasCur, _, _, _, _, _ := state.renderSnapshot()
						state.mu.Lock()
						bw, bh := float32(state.bounds.Width), float32(state.bounds.Height)
						state.mu.Unlock()
						localX, localY := float32(cur.X), float32(cur.Y)
						if bw > 0 {
							localX = clampFloat32(localX, 0, bw)
						}
						if bh > 0 {
							localY = clampFloat32(localY, 0, bh)
						}
						x, y := localX+26, localY+26
						if !hasCur {
							x, y = bw/2+26, bh/2+26
						}
						const estW, estH = float32(124), float32(22)
						if bw > 0 && x+estW > bw-8 {
							x = max(8, localX-estW-22)
						}
						if bh > 0 && y+estH > bh-8 {
							y = max(8, localY-estH-22)
						}
						return style.Of(
							style.Position(style.Absolute),
							style.Left(x),
							style.Top(y),
							style.Padding(2.5, 8),
							style.Radius(999),
							style.Background(style.RGBA(15, 23, 42, 0.76)),
							style.BorderWidth(1),
							style.BorderColor(style.RGBA(125, 211, 252, 0.36)),
						)
					})).
					Children(func() {
						ui.Text(func() string {
							return compactVisualSelectHint(tr, lang())
						}).Style(
							style.FontSize(11),
							style.FontWeight(style.Medium),
							style.TextColor(style.RGBA(248, 250, 252, 0.96)),
							style.NoWrap(true),
						)
					})
			})

			// Live size & marker badge hugging the bottom-right corner while dragging.
			ui.Show(func() bool {
				_ = rev.Get()
				phase, _, _, rect, _, _, _, _ := state.renderSnapshot()
				return phase == VisualSelectDragging && (rect.Width >= 4 || rect.Height >= 4)
			}, func() {
				ui.Row().
					Label("visual-select-badge").
					PassThrough(true).
					Style(style.Dynamic(func() style.Attr {
						_ = rev.Get()
						_, _, _, rect, _, _, _, _ := state.renderSnapshot()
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
							_, _, _, rect, nextSeq, _, _, _ := state.renderSnapshot()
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
		prepareTransparentOverlayView(ui.Current())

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
		prepareTransparentOverlayView(ui.Current())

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

type overlayWindow interface {
	SetBounds(mygo.Rectangle)
	SetIgnoreMouseEvents(bool)
	SetVisibleOnAllWorkspaces(bool)
	ShowInactive()
	Destroy()
	IsDestroyed() bool
}

// VisualSelectOverlay manages both the zero-dim interactive box-selection
// overlay and the lightweight click-through confirmation shimmer.
type VisualSelectOverlay struct {
	app       *mygo.Application
	tr        *i18n.Translator
	lang      func() domain.Language
	onCapture func(screen.Rect)

	mu               sync.Mutex
	hintSeen         func() bool
	hintMarked       atomic.Bool
	cursorPosFn      func() (screen.Point, bool)
	displayBoundsFn  func(screen.Point) screen.Rect
	newWindowFn      func(mygo.WindowOptions) overlayWindow
	runOnMainFn      func(func())
	armTimeout       time.Duration
	captureSettle    time.Duration
	unconsumedShakes int
	selectWin        overlayWindow
	selectState      *VisualSelectState
	armTimer         *time.Timer
	selectOpen       bool
	selectGen        uint64
	shimmerWin       overlayWindow
	shimmerTimer     *time.Timer
	shimmerGen       uint64
}

// NewVisualSelectOverlay creates a VisualSelectOverlay bound to app.
func NewVisualSelectOverlay(app *mygo.Application, tr *i18n.Translator, lang func() domain.Language, onCapture func(screen.Rect)) *VisualSelectOverlay {
	if app == nil {
		app = mygo.App
	}
	return &VisualSelectOverlay{
		app:             app,
		tr:              translatorOrDefault(tr),
		lang:            lang,
		onCapture:       onCapture,
		cursorPosFn:     screen.CursorLocation,
		displayBoundsFn: screen.DisplayBoundsAt,
		newWindowFn: func(opts mygo.WindowOptions) overlayWindow {
			return mygo.NewWindow(opts)
		},
		runOnMainFn:   mygo.RunOnMain,
		armTimeout:    visualSelectArmTimeout,
		captureSettle: visualCaptureSettleDelay,
	}
}

func (o *VisualSelectOverlay) cursorLocation() (screen.Point, bool) {
	o.mu.Lock()
	fn := o.cursorPosFn
	o.mu.Unlock()
	if fn == nil {
		return screen.CursorLocation()
	}
	return fn()
}

func (o *VisualSelectOverlay) displayBoundsAt(p screen.Point) screen.Rect {
	o.mu.Lock()
	fn := o.displayBoundsFn
	o.mu.Unlock()
	if fn == nil {
		return screen.DisplayBoundsAt(p)
	}
	return fn(p)
}

func (o *VisualSelectOverlay) createWindow(opts mygo.WindowOptions) overlayWindow {
	o.mu.Lock()
	fn := o.newWindowFn
	o.mu.Unlock()
	if fn == nil {
		return mygo.NewWindow(opts)
	}
	return fn(opts)
}

func (o *VisualSelectOverlay) dispatchMain(fn func()) {
	o.mu.Lock()
	run := o.runOnMainFn
	o.mu.Unlock()
	if run == nil {
		mygo.RunOnMain(fn)
		return
	}
	run(fn)
}

func (o *VisualSelectOverlay) effectiveArmTimeout() time.Duration {
	o.mu.Lock()
	d := o.armTimeout
	o.mu.Unlock()
	if d <= 0 {
		return visualSelectArmTimeout
	}
	return d
}

func (o *VisualSelectOverlay) effectiveCaptureSettle() time.Duration {
	o.mu.Lock()
	d := o.captureSettle
	o.mu.Unlock()
	if d < 0 {
		return 0
	}
	return d
}

// ResetSession clears per-recording anti-disturbance state so the next
// dictation starts with shake wake enabled normally.
func (o *VisualSelectOverlay) ResetSession() {
	o.mu.Lock()
	o.unconsumedShakes = 0
	o.mu.Unlock()
}

// UnconsumedShakes returns the count of consecutive shake-triggered overlays
// in the current recording that ended without a capture.
func (o *VisualSelectOverlay) UnconsumedShakes() int {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.unconsumedShakes
}

// IsShakeSuppressed reports whether mouse-shake wake is silently muted for the
// rest of the current recording after reaching the unconsumed-shake limit.
func (o *VisualSelectOverlay) IsShakeSuppressed() bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.unconsumedShakes >= visualSelectMaxUnconsumedShakes
}

// SetHintSeenProvider wires a reader for the persisted VisualSelectHintSeen setting.
func (o *VisualSelectOverlay) SetHintSeenProvider(fn func() bool) {
	o.mu.Lock()
	o.hintSeen = fn
	o.mu.Unlock()
}

// MarkHintSeen immediately suppresses future armed hints in-memory once a
// capture succeeds, complementing persisted settings updates.
func (o *VisualSelectOverlay) MarkHintSeen() {
	o.hintMarked.Store(true)
}

func (o *VisualSelectOverlay) isHintSeen() bool {
	if o.hintMarked.Load() {
		return true
	}
	o.mu.Lock()
	fn := o.hintSeen
	o.mu.Unlock()
	return fn != nil && fn()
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

// closeBeforeCapture guarantees the overlay window is torn down BEFORE
// capturing clean screen pixels underneath it.
func closeBeforeCapture(closeWindow func(afterClose func()), settle time.Duration, capture func(screen.Rect), rect screen.Rect) {
	closeWindow(func() {
		if capture == nil {
			return
		}
		if settle > 0 {
			time.Sleep(settle)
		}
		capture(rect)
	})
}

// BeginSelect opens the zero-dim box-selection overlay on the cursor's display.
// Mouse shake detection is suspended until the overlay closes. After 3
// consecutive unconsumed shakes in the same recording, subsequent calls are
// silently ignored until a capture completes or Close/ResetSession ends the
// recording (without affecting Option+double-tap quick capture via Show).
func (o *VisualSelectOverlay) BeginSelect(nextSeq int, onDragStart func(), onSelect func(screen.Rect)) {
	o.mu.Lock()
	if o.unconsumedShakes >= visualSelectMaxUnconsumedShakes {
		o.mu.Unlock()
		return
	}
	o.mu.Unlock()

	cur, ok := o.cursorLocation()
	bounds := o.displayBoundsAt(cur)
	if bounds.Width <= 0 || bounds.Height <= 0 {
		bounds = screen.Rect{X: 0, Y: 0, Width: 1440, Height: 900}
	}
	if !ok {
		cur = screen.Point{X: bounds.X + bounds.Width/2, Y: bounds.Y + bounds.Height/2}
	}
	if onSelect == nil {
		onSelect = o.onCapture
	}
	armTimeout := o.effectiveArmTimeout()
	captureSettle := o.effectiveCaptureSettle()

	o.mu.Lock()
	if o.unconsumedShakes >= visualSelectMaxUnconsumedShakes {
		o.mu.Unlock()
		return
	}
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
		if !o.selectOpen || o.selectGen != gen {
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

		o.dispatchMain(func() {
			if w != nil && !w.IsDestroyed() {
				w.Destroy()
			}
			if afterClose != nil {
				go afterClose()
			}
		})
	}

	targetBounds := bounds
	state := NewVisualSelectState(VisualSelectConfig{
		Bounds:      bounds,
		Cursor:      cur,
		HasCursor:   true,
		CursorPosFn: o.cursorLocation,
		OnCursorOutside: func(globalCursor screen.Point) (screen.Rect, bool) {
			nextBounds := o.displayBoundsAt(globalCursor)
			if nextBounds.Width <= 0 || nextBounds.Height <= 0 {
				return screen.Rect{}, false
			}
			o.mu.Lock()
			if !o.selectOpen || o.selectGen != gen || o.selectWin == nil || targetBounds == nextBounds {
				o.mu.Unlock()
				return screen.Rect{}, false
			}
			targetBounds = nextBounds
			w := o.selectWin
			st := o.selectState
			o.mu.Unlock()

			o.dispatchMain(func() {
				o.mu.Lock()
				active := o.selectOpen && o.selectGen == gen && o.selectWin == w
				o.mu.Unlock()
				if !active || w.IsDestroyed() {
					return
				}
				w.SetBounds(mygo.Rectangle{
					X:      int(math.Round(nextBounds.X)),
					Y:      int(math.Round(nextBounds.Y)),
					Width:  max(1, int(math.Round(nextBounds.Width))),
					Height: max(1, int(math.Round(nextBounds.Height))),
				})
				if st != nil {
					st.SetBounds(nextBounds)
				}
			})
			return screen.Rect{}, false
		},
		NextSeq:     nextSeq,
		HintSeen:    o.isHintSeen(),
		MinDragSize: visualSelectMinDragSize,
		Timeout:     armTimeout,
		ArmedAt:     time.Now(),
		OnDragStart: onDragStart,
		OnSelect: func(globalRect screen.Rect) {
			o.mu.Lock()
			if o.selectOpen && o.selectGen == gen {
				o.unconsumedShakes = 0
			}
			o.mu.Unlock()
			// Critical ordering: close/hide the overlay window FIRST, then let
			// the compositor drop a frame (~16ms) before capturing clean pixels.
			closeBeforeCapture(closeOverlay, captureSettle, onSelect, globalRect)
		},
		OnCancel: func() {
			o.mu.Lock()
			if o.selectOpen && o.selectGen == gen {
				o.unconsumedShakes++
			}
			o.mu.Unlock()
			closeOverlay(nil)
		},
	})

	o.mu.Lock()
	o.selectState = state
	o.mu.Unlock()

	o.dispatchMain(func() {
		if prevWin != nil && !prevWin.IsDestroyed() {
			prevWin.Destroy()
		}
		o.mu.Lock()
		if !o.selectOpen || o.selectGen != gen {
			o.mu.Unlock()
			return
		}
		o.mu.Unlock()

		win := o.createWindow(VisualSelectWindowOptions(bounds, state, o.tr, o.lang))
		win.SetVisibleOnAllWorkspaces(true)
		win.ShowInactive()

		armTimer := time.AfterFunc(armTimeout, func() {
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
	cur, ok := o.cursorLocation()
	if !ok {
		bounds := o.displayBoundsAt(cur)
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

	o.dispatchMain(func() {
		if prevWin != nil && !prevWin.IsDestroyed() {
			prevWin.Destroy()
		}
		o.mu.Lock()
		if o.shimmerGen != gen {
			o.mu.Unlock()
			return
		}
		o.mu.Unlock()

		win := o.createWindow(opts)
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
				o.dispatchMain(func() {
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

// Close hides and destroys any open selection or confirmation shimmer window
// and resets the per-recording anti-disturbance shake counter.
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
	o.unconsumedShakes = 0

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
		o.dispatchMain(func() {
			if selWin != nil && !selWin.IsDestroyed() {
				selWin.Destroy()
			}
			if shimWin != nil && !shimWin.IsDestroyed() {
				shimWin.Destroy()
			}
		})
	}
}
