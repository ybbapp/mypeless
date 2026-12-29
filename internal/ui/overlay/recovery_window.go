package overlay

import (
	"context"
	"errors"
	"strings"
	"sync"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/i18n"
	"github.com/ybbapp/mypeless/internal/screen"
)

const (
	recoveryCardWidth          = 340
	recoveryShadowPad          = 12
	recoveryWindowWidth        = recoveryCardWidth + 2*recoveryShadowPad // 364
	recoveryCompact1LineHeight = 160
	recoveryCompact2LineHeight = 178
	recoveryCompact3LineHeight = 196
	recoveryExpandedHeight     = 304
	recoveryScreenLeftMargin   = 20
	recoveryScreenBottomMargin = 24
	recoveryPreviewMaxCols     = 42
	recoveryPreviewMaxLines    = 3
)

// RecoveryViewHooks lets RecoveryWindow track expand/collapse toggles so the
// native window resizes upward while staying anchored to the bottom-left corner.
type RecoveryViewHooks struct {
	OnExpandChanged func(expanded bool)
}

func recoveryIsActive(rec domain.RecoveryState) bool {
	return rec.Visible && strings.TrimSpace(rec.Text) != ""
}

func recoveryWrappedLineCount(text string) int {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return 0
	}
	paragraphs := strings.Split(strings.ReplaceAll(trimmed, "\r\n", "\n"), "\n")
	total := 0
	for _, p := range paragraphs {
		p = strings.TrimSpace(p)
		if p == "" {
			total++
			continue
		}
		lines := wrapTranscriptLines(p, recoveryPreviewMaxCols)
		if len(lines) == 0 {
			total++
		} else {
			total += len(lines)
		}
	}
	return total
}

func recoveryCanExpand(text string) bool {
	return recoveryWrappedLineCount(text) > recoveryPreviewMaxLines
}

func desiredRecoveryWindowSize(rec domain.RecoveryState, expanded bool) (width, height int) {
	extraH := 0
	if strings.TrimSpace(rec.Message.Key) != "" {
		extraH = 22
	}
	if expanded && recoveryCanExpand(rec.Text) {
		return recoveryWindowWidth, recoveryExpandedHeight + extraH
	}
	lines := recoveryWrappedLineCount(rec.Text)
	switch {
	case lines <= 1:
		return recoveryWindowWidth, recoveryCompact1LineHeight + extraH
	case lines == 2:
		return recoveryWindowWidth, recoveryCompact2LineHeight + extraH
	default:
		return recoveryWindowWidth, recoveryCompact3LineHeight + extraH
	}
}

// RecoveryWindowOptions returns the MyGo window configuration for the
// independent bottom-left recovery dock. Panel:true with DisableFocus:true and
// ShowInactive guarantees clicking buttons never steals foreground app focus.
func RecoveryWindowOptions(ctrl domain.Controller, tr *i18n.Translator, hooks ...RecoveryViewHooks) mygo.WindowOptions {
	var h RecoveryViewHooks
	if len(hooks) > 0 {
		h = hooks[0]
	}
	return mygo.WindowOptions{
		Title:             "Mypeless Recovery",
		Width:             recoveryWindowWidth,
		Height:            recoveryCompact2LineHeight,
		Frameless:         true,
		Transparent:       true,
		DisableShadow:     true,
		AlwaysOnTop:       true,
		Panel:             true,
		DisableFocus:      true,
		DisableResize:     true,
		DisableMinimize:   true,
		DisableMaximize:   true,
		DisableFullScreen: true,
		SkipTaskbar:       true,
		Hidden:            true,
		Content:           ui.View(NewRecoveryView(ctrl, tr, h)),
	}
}

// RecoveryWindow manages the independent bottom-left anti-loss recovery panel.
// It stays visible across new dictation rounds until the user copies or closes it.
type RecoveryWindow struct {
	app  *mygo.Application
	ctrl domain.Controller
	tr   *i18n.Translator

	mu          sync.Mutex
	win         *mygo.Window
	placement   recoveryPlacement // accessed on the MyGo main thread
	expanded    bool
	lastID      uint64
	cancel      context.CancelFunc
	offDisplays func()
	started     bool
	closed      bool
}

// NewRecoveryWindow creates a RecoveryWindow wired to app, ctrl, and tr.
func NewRecoveryWindow(app *mygo.Application, ctrl domain.Controller, tr *i18n.Translator) (*RecoveryWindow, error) {
	if ctrl == nil {
		return nil, errors.New("overlay: controller is required")
	}
	if app == nil {
		app = mygo.App
	}
	tr = translatorOrDefault(tr)

	rw := &RecoveryWindow{
		app:  app,
		ctrl: ctrl,
		tr:   tr,
	}

	if app.IsReady() {
		rw.ensureWindow()
	} else {
		app.WhenReady(func() {
			rw.ensureWindow()
		})
	}

	return rw, nil
}

func (rw *RecoveryWindow) ensureWindow() *mygo.Window {
	rw.mu.Lock()
	if rw.closed {
		rw.mu.Unlock()
		return nil
	}
	if rw.win != nil {
		w := rw.win
		rw.mu.Unlock()
		return w
	}
	rw.mu.Unlock()

	opts := RecoveryWindowOptions(rw.ctrl, rw.tr, RecoveryViewHooks{
		OnExpandChanged: rw.setExpanded,
	})
	w := mygo.NewWindow(opts)
	w.SetVisibleOnAllWorkspaces(true)

	offDisplays := mygo.Screen.OnDisplaysChanged(func() {
		mygo.RunOnMain(func() {
			if rw.window() == w && rw.placement.visible {
				rw.placement.apply(w, true, 0, 0, activeCursorScreenWorkArea)
			}
		})
	})

	rw.mu.Lock()
	if rw.closed {
		rw.mu.Unlock()
		offDisplays()
		w.Destroy()
		return nil
	}
	rw.win = w
	rw.placement = recoveryPlacement{width: opts.Width, height: opts.Height}
	rw.offDisplays = offDisplays
	rw.mu.Unlock()

	rw.syncSnapshot(rw.ctrl.Snapshot())
	return w
}

type recoveryPlacement struct {
	width, height, x, y int
	positioned, visible bool
}

// computeBottomLeftAnchoredBounds places the recovery card in the bottom-left
// safe area of the display's work area (automatically clear of the macOS Dock)
// and keeps its bottom edge fixed as the card expands upward.
func computeBottomLeftAnchoredBounds(width, height int, area mygo.Rectangle) mygo.Rectangle {
	effH := height
	if area.Height > 0 && effH > area.Height {
		effH = area.Height
	}
	x := area.X + recoveryScreenLeftMargin - recoveryShadowPad
	y := area.Y + area.Height - effH - recoveryScreenBottomMargin + recoveryShadowPad
	x, y = clampToWorkArea(x, y, width, effH, area)
	return mygo.Rectangle{X: x, Y: y, Width: width, Height: effH}
}

func (p *recoveryPlacement) apply(w capsuleNative, show bool, width, height int, workArea func() (mygo.Rectangle, bool)) {
	if !show {
		if p.visible {
			p.visible = false
			w.Hide()
		}
		return
	}

	targetW, targetH := p.width, p.height
	if width > 0 {
		targetW, targetH = width, height
	}

	if area, ok := workArea(); ok {
		bounds := computeBottomLeftAnchoredBounds(targetW, targetH, area)
		sizeChanged := bounds.Width != p.width || bounds.Height != p.height
		posChanged := !p.positioned || bounds.X != p.x || bounds.Y != p.y
		p.width, p.height = bounds.Width, bounds.Height
		p.x, p.y, p.positioned = bounds.X, bounds.Y, true

		if sizeChanged || posChanged {
			if bw, hasAtomic := w.(capsuleBoundsNative); hasAtomic {
				bw.SetBounds(bounds)
			} else {
				if sizeChanged {
					w.SetSize(bounds.Width, bounds.Height)
				}
				if posChanged {
					w.SetPosition(bounds.X, bounds.Y)
				}
			}
		}
	} else if width > 0 && (width != p.width || height != p.height) {
		p.width, p.height = width, height
		w.SetSize(width, height)
	}

	if !p.visible {
		p.visible = true
		w.ShowInactive()
	}
}

func displayWorkAreaForPoint(px, py float64, displays []mygo.Display) (mygo.Rectangle, bool) {
	for _, d := range displays {
		b := d.Bounds
		if b.Width <= 0 || b.Height <= 0 {
			continue
		}
		if px >= float64(b.X) && px < float64(b.X+b.Width) && py >= float64(b.Y) && py < float64(b.Y+b.Height) {
			if d.WorkArea.Width > 0 && d.WorkArea.Height > 0 {
				return d.WorkArea, true
			}
			return b, true
		}
	}
	return mygo.Rectangle{}, false
}

// activeCursorScreenWorkArea resolves the work area of the display containing
// the current mouse cursor, falling back to the primary display.
func activeCursorScreenWorkArea() (mygo.Rectangle, bool) {
	if !mygo.App.IsReady() {
		return mygo.Rectangle{}, false
	}
	if pt, ok := screen.CursorLocation(); ok {
		if area, found := displayWorkAreaForPoint(pt.X, pt.Y, mygo.Screen.Displays()); found {
			return area, true
		}
	}
	return primaryScreenWorkArea()
}

// Start begins observing controller snapshots to manage recovery window visibility.
func (rw *RecoveryWindow) Start(ctx context.Context) {
	if ctx == nil {
		ctx = context.Background()
	}

	rw.mu.Lock()
	if rw.closed || rw.started {
		rw.mu.Unlock()
		return
	}
	subCtx, cancel := context.WithCancel(ctx)
	rw.cancel = cancel
	rw.started = true
	rw.mu.Unlock()

	rw.syncSnapshot(rw.ctrl.Snapshot())

	go func() {
		ch := rw.ctrl.Subscribe(subCtx)
		for {
			select {
			case <-subCtx.Done():
				return
			case snap, ok := <-ch:
				if !ok {
					return
				}
				rw.syncSnapshot(snap)
			}
		}
	}()
}

func (rw *RecoveryWindow) setExpanded(expanded bool) {
	rw.mu.Lock()
	rw.expanded = expanded
	rw.mu.Unlock()
	rw.syncSnapshot(rw.ctrl.Snapshot())
}

func (rw *RecoveryWindow) syncSnapshot(snap domain.AppSnapshot) {
	rec := snap.Recovery
	show := recoveryIsActive(rec)

	rw.mu.Lock()
	if !show || rec.ID != rw.lastID {
		rw.expanded = false
		rw.lastID = rec.ID
	}
	expanded := rw.expanded
	rw.mu.Unlock()

	width, height := desiredRecoveryWindowSize(rec, expanded)
	rw.present(show, width, height)
}

func (rw *RecoveryWindow) present(show bool, width, height int) {
	if rw.window() == nil {
		return
	}
	mygo.RunOnMain(func() {
		w := rw.window()
		if w == nil || w.IsDestroyed() {
			return
		}
		p := &rw.placement
		if show == p.visible && (!show || (p.positioned && (width == 0 || (width == p.width && height == p.height)))) {
			return
		}
		p.apply(w, show, width, height, activeCursorScreenWorkArea)
	})
}

// Close stops snapshot observation and destroys the recovery window.
func (rw *RecoveryWindow) Close() {
	rw.mu.Lock()
	if rw.closed {
		rw.mu.Unlock()
		return
	}
	rw.closed = true
	cancel := rw.cancel
	rw.cancel = nil
	offDisplays := rw.offDisplays
	rw.offDisplays = nil
	w := rw.win
	rw.win = nil
	rw.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if offDisplays != nil {
		offDisplays()
	}
	if w != nil && !w.IsDestroyed() {
		w.Destroy()
	}
}

// Window returns the underlying MyGo window, or nil if not yet created or closed.
func (rw *RecoveryWindow) Window() *mygo.Window {
	return rw.window()
}

func (rw *RecoveryWindow) window() *mygo.Window {
	rw.mu.Lock()
	defer rw.mu.Unlock()
	return rw.win
}
