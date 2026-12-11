package overlay

import (
	"context"
	"errors"
	"sync"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/i18n"
)

const (
	askWindowWidth     = 480
	askWindowHeight    = 520
	askWindowMinWidth  = 400
	askWindowMinHeight = 340
)

// AskWindowOptions returns the MyGo window configuration for the floating Ask panel.
func AskWindowOptions(ctrl domain.Controller, tr *i18n.Translator) mygo.WindowOptions {
	return mygo.WindowOptions{
		Title:             "Mypeless Ask",
		Width:             askWindowWidth,
		Height:            askWindowHeight,
		MinWidth:          askWindowMinWidth,
		MinHeight:         askWindowMinHeight,
		Panel:             true,
		Frameless:         true,
		Transparent:       true,
		DisableShadow:     true,
		AlwaysOnTop:       true,
		DisableFullScreen: true,
		SkipTaskbar:       true,
		Hidden:            true,
		Content:           ui.View(NewAskView(ctrl, tr)),
	}
}

// AskWindow manages the native floating Ask panel lifecycle, focus, and visibility.
type AskWindow struct {
	app  *mygo.Application
	ctrl domain.Controller
	tr   *i18n.Translator

	mu          sync.Mutex
	win         *mygo.Window
	cancel      context.CancelFunc
	offClose    func()
	offDisplays func()
	started     bool
	closing     bool
	closed      bool
	sessionID   string
}

// NewAskController creates an AskWindow wired to app, ctrl, and tr.
func NewAskController(app *mygo.Application, ctrl domain.Controller, tr *i18n.Translator) (*AskWindow, error) {
	if ctrl == nil {
		return nil, errors.New("overlay: controller is required")
	}
	if app == nil {
		app = mygo.App
	}
	tr = translatorOrDefault(tr)

	aw := &AskWindow{
		app:  app,
		ctrl: ctrl,
		tr:   tr,
	}

	if app.IsReady() {
		aw.ensureWindow()
	} else {
		app.WhenReady(func() {
			aw.ensureWindow()
		})
	}

	return aw, nil
}

func (aw *AskWindow) ensureWindow() *mygo.Window {
	aw.mu.Lock()
	if aw.closed {
		aw.mu.Unlock()
		return nil
	}
	if aw.win != nil {
		w := aw.win
		aw.mu.Unlock()
		return w
	}
	aw.mu.Unlock()

	opts := AskWindowOptions(aw.ctrl, aw.tr)
	w := mygo.NewWindow(opts)
	w.SetVisibleOnAllWorkspaces(true)
	positionAskCenter(w)

	offClose := w.OnClose(func(e *mygo.CloseEvent) {
		aw.mu.Lock()
		closing := aw.closing
		aw.mu.Unlock()
		if closing {
			return
		}
		e.PreventDefault()
		aw.Hide()
		if ask := aw.ctrl.Snapshot().Ask; ask != nil {
			sessionID := ask.ID
			go func() {
				_ = aw.ctrl.CloseAsk(context.Background(), sessionID)
			}()
		}
	})

	offDisplays := mygo.Screen.OnDisplaysChanged(func() {
		positionAskCenter(w)
	})

	aw.mu.Lock()
	if aw.closed {
		aw.mu.Unlock()
		offClose()
		offDisplays()
		w.Destroy()
		return nil
	}
	aw.win = w
	aw.offClose = offClose
	aw.offDisplays = offDisplays
	aw.mu.Unlock()

	aw.syncVisibility(aw.ctrl.Snapshot())
	return w
}

func positionAskCenter(w *mygo.Window) {
	if w == nil || w.IsDestroyed() {
		return
	}
	area, ok := primaryScreenWorkArea()
	if !ok {
		return
	}
	x := area.X + (area.Width-askWindowWidth)/2
	y := area.Y + max(48, (area.Height-askWindowHeight)/4)
	w.SetPosition(x, y)
}

// Start begins observing controller snapshots to auto-show/focus and hide Ask.
func (aw *AskWindow) Start(ctx context.Context) {
	if ctx == nil {
		ctx = context.Background()
	}

	aw.mu.Lock()
	if aw.closed || aw.started {
		aw.mu.Unlock()
		return
	}
	subCtx, cancel := context.WithCancel(ctx)
	aw.cancel = cancel
	aw.started = true
	aw.mu.Unlock()

	aw.syncVisibility(aw.ctrl.Snapshot())

	go func() {
		ch := aw.ctrl.Subscribe(subCtx)
		for {
			select {
			case <-subCtx.Done():
				return
			case snap, ok := <-ch:
				if !ok {
					return
				}
				aw.syncVisibility(snap)
			}
		}
	}()
}

func (aw *AskWindow) syncVisibility(snap domain.AppSnapshot) {
	var nextID string
	if snap.Ask != nil {
		nextID = snap.Ask.ID
	}

	aw.mu.Lock()
	if aw.win == nil || aw.sessionID == nextID {
		aw.mu.Unlock()
		return
	}
	aw.sessionID = nextID
	aw.mu.Unlock()

	if nextID == "" {
		aw.Hide()
	} else {
		aw.Show()
	}
}

// Show displays and focuses the Ask panel window.
func (aw *AskWindow) Show() {
	w := aw.window()
	if w == nil || w.IsDestroyed() {
		return
	}
	positionAskCenter(w)
	w.Show()
	w.Focus()
}

// Hide hides the Ask panel window.
func (aw *AskWindow) Hide() {
	w := aw.window()
	if w == nil || w.IsDestroyed() {
		return
	}
	w.Hide()
}

// Close stops snapshot observation and destroys the Ask panel window.
func (aw *AskWindow) Close() {
	aw.mu.Lock()
	if aw.closed {
		aw.mu.Unlock()
		return
	}
	aw.closed = true
	aw.closing = true
	cancel := aw.cancel
	aw.cancel = nil
	offClose := aw.offClose
	aw.offClose = nil
	offDisplays := aw.offDisplays
	aw.offDisplays = nil
	w := aw.win
	aw.win = nil
	aw.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if offClose != nil {
		offClose()
	}
	if offDisplays != nil {
		offDisplays()
	}
	if w != nil && !w.IsDestroyed() {
		w.Destroy()
	}
}

// Window returns the underlying MyGo window, or nil if not yet created or closed.
func (aw *AskWindow) Window() *mygo.Window {
	return aw.window()
}

func (aw *AskWindow) window() *mygo.Window {
	aw.mu.Lock()
	defer aw.mu.Unlock()
	return aw.win
}
