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
	agentWindowWidth       = 404 // 380 card + 24 horizontal shadow margin
	agentCompactHeight     = 200 // 176 compact card + 24 vertical shadow margin
	agentExpandedHeight    = 404 // 380 expanded card + 24 vertical shadow margin
	agentScreenRightMargin = 14
	agentScreenTopMargin   = 12
)

// AgentFloatWindowOptions returns the MyGo window configuration for the non-activating
// floating Agent session window.
func AgentFloatWindowOptions(presenter *AgentPresenter, ctrl domain.Controller, tr *i18n.Translator) mygo.WindowOptions {
	return mygo.WindowOptions{
		Title:             "Mypeless Agent",
		Width:             agentWindowWidth,
		Height:            agentCompactHeight,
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
		Content:           ui.View(NewAgentFloatView(presenter, ctrl, tr)),
	}
}

// AgentFloatWindow manages the native non-activating floating Agent window lifecycle,
// top-right anchoring, drag memory, screen clamping, and height expansion.
type AgentFloatWindow struct {
	app       *mygo.Application
	presenter *AgentPresenter
	ctrl      domain.Controller
	tr        *i18n.Translator

	mu          sync.Mutex
	win         *mygo.Window
	placement   agentPlacement // accessed on the MyGo main thread
	cancel      context.CancelFunc
	offDisplays func()
	offMove     func()
	started     bool
	closed      bool
}

// NewAgentFloatWindow creates an AgentFloatWindow wired to app, presenter, ctrl, and tr.
func NewAgentFloatWindow(app *mygo.Application, presenter *AgentPresenter, ctrl domain.Controller, tr *i18n.Translator) (*AgentFloatWindow, error) {
	if presenter == nil {
		return nil, errors.New("overlay: agent presenter is required")
	}
	if app == nil {
		app = mygo.App
	}
	tr = translatorOrDefault(tr)

	aw := &AgentFloatWindow{
		app:       app,
		presenter: presenter,
		ctrl:      ctrl,
		tr:        tr,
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

func (aw *AgentFloatWindow) ensureWindow() *mygo.Window {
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

	opts := AgentFloatWindowOptions(aw.presenter, aw.ctrl, aw.tr)
	w := mygo.NewWindow(opts)
	w.SetVisibleOnAllWorkspaces(true)

	offMove := w.OnMove(func() {
		mygo.RunOnMain(func() {
			if aw.window() == w {
				x, y := w.Position()
				aw.placement.recordUserMove(x, y)
			}
		})
	})

	offDisplays := mygo.Screen.OnDisplaysChanged(func() {
		mygo.RunOnMain(func() {
			if aw.window() == w && aw.placement.visible {
				aw.placement.apply(w, true, 0, 0, primaryScreenWorkArea)
			}
		})
	})

	aw.mu.Lock()
	if aw.closed {
		aw.mu.Unlock()
		offMove()
		offDisplays()
		w.Destroy()
		return nil
	}
	aw.win = w
	aw.placement = agentPlacement{width: opts.Width, height: opts.Height}
	aw.offMove = offMove
	aw.offDisplays = offDisplays
	aw.mu.Unlock()

	aw.syncState(aw.presenter.State())
	return w
}

type agentNative interface {
	SetSize(int, int)
	SetPosition(int, int)
	ShowInactive()
	Hide()
}

type agentPlacement struct {
	width, height, x, y int
	positioned, visible bool
	hasCustomPos        bool
	customX, customY    int
	programmaticMove    bool
}

func (p *agentPlacement) recordUserMove(x, y int) {
	if p.programmaticMove || !p.visible {
		return
	}
	if p.positioned && x == p.x && y == p.y {
		return
	}
	p.x, p.y = x, y
	p.customX, p.customY = x, y
	p.hasCustomPos = true
	p.positioned = true
}

func (p *agentPlacement) apply(w agentNative, show bool, width, height int, workArea func() (mygo.Rectangle, bool)) {
	if !show {
		if p.visible {
			p.visible = false
			w.Hide()
		}
		return
	}

	if width > 0 && (width != p.width || height != p.height) {
		p.width, p.height = width, height
		w.SetSize(width, height)
	}

	if area, ok := workArea(); ok {
		var targetX, targetY int
		if p.hasCustomPos {
			targetX, targetY = clampToWorkArea(p.customX, p.customY, p.width, p.height, area)
		} else {
			defaultX := area.X + area.Width - p.width - agentScreenRightMargin
			defaultY := area.Y + agentScreenTopMargin
			targetX, targetY = clampToWorkArea(defaultX, defaultY, p.width, p.height, area)
		}
		if !p.positioned || targetX != p.x || targetY != p.y {
			p.x, p.y, p.positioned = targetX, targetY, true
			p.programmaticMove = true
			w.SetPosition(targetX, targetY)
			p.programmaticMove = false
		}
	}

	if !p.visible {
		p.visible = true
		w.ShowInactive()
	}
}

func clampToWorkArea(x, y, width, height int, area mygo.Rectangle) (int, int) {
	maxX := max(area.X, area.X+area.Width-width)
	maxY := max(area.Y, area.Y+area.Height-height)
	return clampInt(x, area.X, maxX), clampInt(y, area.Y, maxY)
}

func clampInt(v, low, high int) int {
	if v < low {
		return low
	}
	if v > high {
		return high
	}
	return v
}

// Start begins observing presenter state to manage floating window visibility and height.
func (aw *AgentFloatWindow) Start(ctx context.Context) {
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

	aw.syncState(aw.presenter.State())

	go func() {
		ch := aw.presenter.Subscribe(subCtx)
		for {
			select {
			case <-subCtx.Done():
				return
			case st, ok := <-ch:
				if !ok {
					return
				}
				aw.syncState(st)
			}
		}
	}()
}

func (aw *AgentFloatWindow) syncState(st AgentPresenterState) {
	shouldShow := st.Mode == ModeFloating
	height := agentCompactHeight
	if st.Expanded {
		height = agentExpandedHeight
	}
	aw.present(shouldShow, agentWindowWidth, height)
}

func (aw *AgentFloatWindow) present(show bool, width, height int) {
	if aw.window() == nil {
		return
	}
	mygo.RunOnMain(func() {
		w := aw.window()
		if w == nil || w.IsDestroyed() {
			return
		}
		p := &aw.placement
		if show == p.visible && (!show || (p.positioned && (width == 0 || (width == p.width && height == p.height)))) {
			return
		}
		p.apply(w, show, width, height, primaryScreenWorkArea)
	})
}

// Show displays the floating Agent window without stealing keyboard focus.
func (aw *AgentFloatWindow) Show() { aw.present(true, 0, 0) }

// Hide hides the floating Agent window.
func (aw *AgentFloatWindow) Hide() { aw.present(false, 0, 0) }

// Close stops presenter observation and destroys the floating Agent window.
func (aw *AgentFloatWindow) Close() {
	aw.mu.Lock()
	if aw.closed {
		aw.mu.Unlock()
		return
	}
	aw.closed = true
	cancel := aw.cancel
	aw.cancel = nil
	offMove := aw.offMove
	aw.offMove = nil
	offDisplays := aw.offDisplays
	aw.offDisplays = nil
	w := aw.win
	aw.win = nil
	aw.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if offMove != nil {
		offMove()
	}
	if offDisplays != nil {
		offDisplays()
	}
	if w != nil && !w.IsDestroyed() {
		w.Destroy()
	}
}

// Window returns the underlying MyGo window, or nil if not yet created or closed.
func (aw *AgentFloatWindow) Window() *mygo.Window {
	return aw.window()
}

func (aw *AgentFloatWindow) window() *mygo.Window {
	aw.mu.Lock()
	defer aw.mu.Unlock()
	return aw.win
}
