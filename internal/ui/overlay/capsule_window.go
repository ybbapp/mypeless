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
)

const (
	capsuleWindowWidth        = 520
	capsuleCompactHeight      = 84
	capsuleWindowHeight       = 200
	capsuleManualCopyHeight   = 200
	capsuleScreenBottomMargin = 10
)

// capsuleNeedsManualCopy reports whether the capsule should present the
// interactive manual-copy popover after target window focus changed.
func capsuleNeedsManualCopy(cs domain.CapsuleState) bool {
	return cs.NeedsManualCopy && strings.TrimSpace(cs.ResultText) != ""
}

// capsuleHasSubtitleArea reports whether the capsule needs vertical space for
// live streaming subtitles, a polishing draft preview, or streaming AI output.
func capsuleHasSubtitleArea(cs domain.CapsuleState) bool {
	switch cs.Phase {
	case domain.CapsuleListening, domain.CapsuleTranscribing:
		return strings.TrimSpace(cs.PartialText) != ""
	case domain.CapsulePolishing:
		return strings.TrimSpace(cs.PolishedText) != "" || strings.TrimSpace(cs.PartialText) != ""
	default:
		return false
	}
}

func desiredCapsuleSize(cs domain.CapsuleState) (width, height int) {
	if capsuleNeedsManualCopy(cs) {
		return capsuleWindowWidth, capsuleManualCopyHeight
	}
	if capsuleHasSubtitleArea(cs) {
		return capsuleWindowWidth, capsuleWindowHeight
	}
	return capsuleWindowWidth, capsuleCompactHeight
}

// CapsuleWindowOptions returns the MyGo window configuration for the floating Capsule.
func CapsuleWindowOptions(ctrl domain.Controller, tr *i18n.Translator) mygo.WindowOptions {
	return mygo.WindowOptions{
		Title:             "Mypeless Capsule",
		Width:             capsuleWindowWidth,
		Height:            capsuleCompactHeight,
		Frameless:         true,
		Transparent:       true,
		DisableShadow:     true,
		AlwaysOnTop:       true,
		DisableFocus:      true,
		DisableResize:     true,
		DisableMinimize:   true,
		DisableMaximize:   true,
		DisableFullScreen: true,
		SkipTaskbar:       true,
		Hidden:            true,
		Content:           ui.View(NewCapsuleView(ctrl, tr)),
	}
}

// CapsuleWindow manages the native floating Capsule window lifecycle, size, and visibility.
type CapsuleWindow struct {
	app  *mygo.Application
	ctrl domain.Controller
	tr   *i18n.Translator

	mu          sync.Mutex
	win         *mygo.Window
	curW        int
	curH        int
	cancel      context.CancelFunc
	offDisplays func()
	started     bool
	closed      bool
}

// NewCapsuleController creates a CapsuleWindow wired to app, ctrl, and tr.
func NewCapsuleController(app *mygo.Application, ctrl domain.Controller, tr *i18n.Translator) (*CapsuleWindow, error) {
	if ctrl == nil {
		return nil, errors.New("overlay: controller is required")
	}
	if app == nil {
		app = mygo.App
	}
	tr = translatorOrDefault(tr)

	cw := &CapsuleWindow{
		app:  app,
		ctrl: ctrl,
		tr:   tr,
	}

	if app.IsReady() {
		cw.ensureWindow()
	} else {
		app.WhenReady(func() {
			cw.ensureWindow()
		})
	}

	return cw, nil
}

func (cw *CapsuleWindow) ensureWindow() *mygo.Window {
	cw.mu.Lock()
	if cw.closed {
		cw.mu.Unlock()
		return nil
	}
	if cw.win != nil {
		w := cw.win
		cw.mu.Unlock()
		return w
	}
	cw.mu.Unlock()

	opts := CapsuleWindowOptions(cw.ctrl, cw.tr)
	w := mygo.NewWindow(opts)
	w.SetVisibleOnAllWorkspaces(true)
	positionCapsuleBottomCenter(w, opts.Width, opts.Height)

	offDisplays := mygo.Screen.OnDisplaysChanged(func() {
		cw.mu.Lock()
		rw, rh := cw.curW, cw.curH
		cw.mu.Unlock()
		if rw <= 0 || rh <= 0 {
			rw, rh = opts.Width, opts.Height
		}
		positionCapsuleBottomCenter(w, rw, rh)
	})

	cw.mu.Lock()
	if cw.closed {
		cw.mu.Unlock()
		offDisplays()
		w.Destroy()
		return nil
	}
	cw.win = w
	cw.curW = opts.Width
	cw.curH = opts.Height
	cw.offDisplays = offDisplays
	cw.mu.Unlock()

	cw.syncVisibility(cw.ctrl.Snapshot())
	return w
}

func positionCapsuleBottomCenter(w *mygo.Window, width, height int) {
	if w == nil || w.IsDestroyed() {
		return
	}
	area, ok := primaryScreenWorkArea()
	if !ok {
		return
	}
	x := area.X + (area.Width-width)/2
	y := area.Y + area.Height - height - capsuleScreenBottomMargin
	if y < area.Y {
		y = area.Y
	}
	w.SetPosition(x, y)
}

// Start begins observing controller snapshots to manage Capsule visibility and geometry.
func (cw *CapsuleWindow) Start(ctx context.Context) {
	if ctx == nil {
		ctx = context.Background()
	}

	cw.mu.Lock()
	if cw.closed || cw.started {
		cw.mu.Unlock()
		return
	}
	subCtx, cancel := context.WithCancel(ctx)
	cw.cancel = cancel
	cw.started = true
	cw.mu.Unlock()

	cw.syncVisibility(cw.ctrl.Snapshot())

	go func() {
		ch := cw.ctrl.Subscribe(subCtx)
		for {
			select {
			case <-subCtx.Done():
				return
			case snap, ok := <-ch:
				if !ok {
					return
				}
				cw.syncVisibility(snap)
			}
		}
	}()
}

func (cw *CapsuleWindow) syncVisibility(snap domain.AppSnapshot) {
	shouldShow := snap.Capsule.Phase != domain.CapsuleIdle || !snap.Settings.HideCapsuleWhenIdle || capsuleNeedsManualCopy(snap.Capsule)
	if !shouldShow {
		cw.Hide()
		return
	}
	w := cw.window()
	if w == nil || w.IsDestroyed() {
		return
	}
	wantW, wantH := desiredCapsuleSize(snap.Capsule)
	cw.mu.Lock()
	resized := cw.curW != wantW || cw.curH != wantH
	cw.curW = wantW
	cw.curH = wantH
	cw.mu.Unlock()

	if resized {
		w.SetSize(wantW, wantH)
	}
	positionCapsuleBottomCenter(w, wantW, wantH)
	w.ShowInactive()
}

// Show displays the Capsule window without stealing keyboard focus.
func (cw *CapsuleWindow) Show() {
	w := cw.window()
	if w == nil || w.IsDestroyed() {
		return
	}
	cw.mu.Lock()
	rw, rh := cw.curW, cw.curH
	cw.mu.Unlock()
	if rw <= 0 || rh <= 0 {
		rw, rh = capsuleWindowWidth, capsuleCompactHeight
	}
	positionCapsuleBottomCenter(w, rw, rh)
	w.ShowInactive()
}

// Hide hides the Capsule window.
func (cw *CapsuleWindow) Hide() {
	w := cw.window()
	if w == nil || w.IsDestroyed() {
		return
	}
	w.Hide()
}

// Close stops snapshot observation and destroys the Capsule window.
func (cw *CapsuleWindow) Close() {
	cw.mu.Lock()
	if cw.closed {
		cw.mu.Unlock()
		return
	}
	cw.closed = true
	cancel := cw.cancel
	cw.cancel = nil
	offDisplays := cw.offDisplays
	cw.offDisplays = nil
	w := cw.win
	cw.win = nil
	cw.mu.Unlock()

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
func (cw *CapsuleWindow) Window() *mygo.Window {
	return cw.window()
}

func (cw *CapsuleWindow) window() *mygo.Window {
	cw.mu.Lock()
	defer cw.mu.Unlock()
	return cw.win
}
