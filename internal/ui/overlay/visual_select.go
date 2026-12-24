package overlay

import (
	"math"
	"sync"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/i18n"
	"github.com/ybbapp/mypeless/internal/screen"
)

const visualSelectPadding = 12

// VisualSelectOptions configures the transparent full-screen selection overlay.
type VisualSelectOptions struct {
	Bounds      screen.Rect
	Cursor      screen.Point
	Language    func() domain.Language
	OnSelect    func(screen.Rect)
	OnCancel    func()
	Translator  *i18n.Translator
	MinDragSize float64
}

// VisualSelectState holds the reactive state for drawing a lasso or box
// selection and is directly usable in headless ui.Tester tests.
type VisualSelectState struct {
	mu          sync.Mutex
	bounds      screen.Rect
	cursor      screen.Point
	points      []screen.Point
	dragging    bool
	minDragSize float64
	onSelect    func(screen.Rect)
	onCancel    func()
	cancelled   bool
	completed   bool
}

// NewVisualSelectState constructs a VisualSelectState.
func NewVisualSelectState(opts VisualSelectOptions) *VisualSelectState {
	minSize := opts.MinDragSize
	if minSize <= 0 {
		minSize = 12
	}
	return &VisualSelectState{
		bounds:      opts.Bounds,
		cursor:      opts.Cursor,
		minDragSize: minSize,
		onSelect:    opts.OnSelect,
		onCancel:    opts.OnCancel,
	}
}

func (s *VisualSelectState) Reset(bounds screen.Rect, cursor screen.Point) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.bounds = bounds
	s.cursor = cursor
	s.points = nil
	s.dragging = false
	s.cancelled = false
	s.completed = false
}

func (s *VisualSelectState) PointerDown(localX, localY float64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.dragging = true
	s.points = []screen.Point{{X: localX, Y: localY}}
}

func (s *VisualSelectState) PointerMove(localX, localY float64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cursor = screen.Point{X: s.bounds.X + localX, Y: s.bounds.Y + localY}
	if !s.dragging {
		return
	}
	if n := len(s.points); n > 0 {
		prev := s.points[n-1]
		if math.Hypot(localX-prev.X, localY-prev.Y) < 2 {
			return
		}
	}
	s.points = append(s.points, screen.Point{X: localX, Y: localY})
}

func (s *VisualSelectState) PointerUp(localX, localY float64) (screen.Rect, bool) {
	s.mu.Lock()
	if !s.dragging {
		s.mu.Unlock()
		return screen.Rect{}, false
	}
	s.dragging = false
	s.points = append(s.points, screen.Point{X: localX, Y: localY})
	pts := append([]screen.Point(nil), s.points...)
	bounds := s.bounds
	minSize := s.minDragSize
	onSelect := s.onSelect
	onCancel := s.onCancel
	s.mu.Unlock()

	localRect := screen.Bounds(pts, visualSelectPadding)
	if localRect.Width < minSize+2*visualSelectPadding || localRect.Height < minSize+2*visualSelectPadding {
		s.mu.Lock()
		s.points = nil
		s.cancelled = true
		s.mu.Unlock()
		if onCancel != nil {
			onCancel()
		}
		return screen.Rect{}, false
	}
	globalRect := screen.Rect{
		X:      bounds.X + localRect.X,
		Y:      bounds.Y + localRect.Y,
		Width:  localRect.Width,
		Height: localRect.Height,
	}
	if bounds.Width > 0 && bounds.Height > 0 {
		globalRect = screen.ClampRect(globalRect, bounds)
	}
	s.mu.Lock()
	s.completed = true
	s.mu.Unlock()
	if onSelect != nil {
		onSelect(globalRect)
	}
	return globalRect, true
}

func (s *VisualSelectState) Cancel() {
	s.mu.Lock()
	if s.cancelled || s.completed {
		s.mu.Unlock()
		return
	}
	s.cancelled = true
	s.dragging = false
	s.points = nil
	onCancel := s.onCancel
	s.mu.Unlock()
	if onCancel != nil {
		onCancel()
	}
}

func (s *VisualSelectState) Snapshot() (points []screen.Point, localCursor screen.Point, dragging bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	pts := make([]screen.Point, len(s.points))
	copy(pts, s.points)
	return pts, screen.Point{X: s.cursor.X - s.bounds.X, Y: s.cursor.Y - s.bounds.Y}, s.dragging
}

// NewVisualSelectView returns a declarative UI view for the transparent
// selection overlay.
func NewVisualSelectView(state *VisualSelectState, tr *i18n.Translator, lang func() domain.Language) func() {
	tr = translatorOrDefault(tr)
	if lang == nil {
		lang = func() domain.Language { return domain.LanguageEnglish }
	}
	return func() {
		var overlayEl ui.Element
		overlayEl = ui.Box().
			Label("visual-select-overlay").
			Style(
				style.Width(style.Fill),
				style.Height(style.Fill),
				style.Background(style.RGBA(8, 12, 22, 0.22)),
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
				case ui.PointerMove:
					state.PointerMove(float64(e.X), float64(e.Y))
				case ui.PointerRelease:
					state.PointerUp(float64(e.X), float64(e.Y))
				}
			})

		overlayEl.Draw(func(p *ui.Painter, r ui.Rect) {
			pts, cur, dragging := state.Snapshot()
			if !dragging && len(pts) == 0 {
				cx, cy := float32(cur.X), float32(cur.Y)
				if cx <= 0 && cy <= 0 {
					cx, cy = r.W/2, r.H/2
				}
				p.Border(ui.Rect{X: cx - 44, Y: cy - 44, W: 88, H: 88}, style.RGBA(96, 165, 250, 0.35), 8, 44)
				p.Border(ui.Rect{X: cx - 30, Y: cy - 30, W: 60, H: 60}, style.RGBA(56, 189, 248, 0.85), 2.5, 30)
				p.Fill(ui.Rect{X: cx - 4, Y: cy - 4, W: 8, H: 8}, style.RGBA(255, 255, 255, 0.9), 4)
				return
			}
			if len(pts) >= 2 {
				br := screen.Bounds(pts, visualSelectPadding)
				box := ui.Rect{X: float32(br.X), Y: float32(br.Y), W: float32(br.Width), H: float32(br.Height)}
				p.Fill(box, style.RGBA(56, 189, 248, 0.12), 8)
				p.Border(box, style.RGBA(56, 189, 248, 0.55), 1.5, 8)
				poly := make([][2]float32, len(pts))
				for i, pt := range pts {
					poly[i] = [2]float32{float32(pt.X), float32(pt.Y)}
				}
				p.StrokePolyline(poly, 8, style.RGBA(56, 189, 248, 0.35))
				p.StrokePolyline(poly, 2.5, style.RGBA(224, 242, 254, 0.95))
			}
		}).Children(func() {
			ui.Row().Style(
				style.Position(style.Absolute),
				style.Top(32),
				style.Left(0),
				style.Right(0),
				style.Justify(style.Center),
			).Children(func() {
				ui.Row().Style(
					style.Padding(8, 16),
					style.Radius(999),
					style.Background(style.RGBA(15, 23, 42, 0.88)),
					style.BorderWidth(1),
					style.BorderColor(style.RGBA(96, 165, 250, 0.45)),
				).Children(func() {
					ui.Text(func() string {
						return tr.T(lang(), "screen.select.hint")
					}).Style(
						style.FontSize(13),
						style.FontWeight(style.Medium),
						style.TextColor(style.RGBA(241, 245, 249, 1)),
						style.NoWrap(true),
					)
				})
			})
		})
	}
}

// VisualSelectOverlay manages the native transparent always-on-top selection window.
type VisualSelectOverlay struct {
	app *mygo.Application
	tr  *i18n.Translator

	mu        sync.Mutex
	win       *mygo.Window
	state     *VisualSelectState
	showing   bool
	onCapture func(screen.Rect)
	lang      func() domain.Language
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

// Show displays the transparent selection overlay spanning the display
// containing the cursor. Calling Show while already visible is a no-op.
func (o *VisualSelectOverlay) Show() {
	o.mu.Lock()
	if o.showing {
		o.mu.Unlock()
		return
	}
	o.showing = true
	o.mu.Unlock()

	cur, ok := screen.CursorLocation()
	bounds := screen.DisplayBoundsAt(cur)
	if !ok || bounds.Width <= 0 || bounds.Height <= 0 {
		bounds = screen.Rect{X: 0, Y: 0, Width: 1440, Height: 900}
		cur = screen.Point{X: bounds.Width / 2, Y: bounds.Height / 2}
	}

	mygo.RunOnMain(func() {
		state := NewVisualSelectState(VisualSelectOptions{
			Bounds:     bounds,
			Cursor:     cur,
			Translator: o.tr,
			Language:   o.lang,
			OnSelect: func(rect screen.Rect) {
				o.Close()
				if o.onCapture != nil {
					go o.onCapture(rect)
				}
			},
			OnCancel: func() {
				o.Close()
			},
		})
		win := mygo.NewWindow(mygo.WindowOptions{
			Title:             "Mypeless Visual Select",
			X:                 int(bounds.X),
			Y:                 int(bounds.Y),
			Width:             int(bounds.Width),
			Height:            int(bounds.Height),
			Frameless:         true,
			Transparent:       true,
			DisableShadow:     true,
			AlwaysOnTop:       true,
			Panel:             true,
			DisableResize:     true,
			DisableMinimize:   true,
			DisableMaximize:   true,
			DisableFullScreen: true,
			SkipTaskbar:       true,
			Content:           ui.View(NewVisualSelectView(state, o.tr, o.lang)),
		})
		win.SetVisibleOnAllWorkspaces(true)
		win.Show()
		o.mu.Lock()
		o.win = win
		o.state = state
		o.mu.Unlock()
	})
}

// Close hides and destroys the selection overlay window if open.
func (o *VisualSelectOverlay) Close() {
	o.mu.Lock()
	win := o.win
	o.win = nil
	o.state = nil
	o.showing = false
	o.mu.Unlock()
	if win != nil {
		mygo.RunOnMain(func() {
			win.Destroy()
		})
	}
}
