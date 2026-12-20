package overlay

import (
	"context"
	"errors"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/i18n"
)

const (
	bufferWindowWidth        = 580 // 540 card + 20 horizontal shadow margin on each side
	bufferCardMaxWidth       = 540
	bufferMinHeight          = 168
	bufferDefaultHeight      = 240
	bufferMaxHeight          = 380
	bufferScreenBottomMargin = 10
	bufferPeekInterval       = 400 * time.Millisecond
)

// BufferViewHooks allows BufferWindow to coordinate non-activating hide/restore
// timing around CommitBufferSend without coupling the view directly to *mygo.Window.
type BufferViewHooks struct {
	BeforeSend func()
	AfterSend  func(err error)
}

// BufferWindowOptions returns the MyGo window configuration for the persistent
// editable floating voice buffer. Panel:true with DisableFocus:false produces a
// non-activating NSPanel that stays visible across apps and Spaces, yet accepts
// keyboard input and CJK IME when the user clicks inside its TextArea.
func BufferWindowOptions(ctrl domain.Controller, tr *i18n.Translator, hooks ...BufferViewHooks) mygo.WindowOptions {
	var h BufferViewHooks
	if len(hooks) > 0 {
		h = hooks[0]
	}
	return mygo.WindowOptions{
		Title:             "Mypeless Voice Buffer",
		Width:             bufferWindowWidth,
		Height:            bufferDefaultHeight,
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
		Content:           ui.View(NewBufferView(ctrl, tr, h)),
	}
}

// desiredBufferHeight computes the adaptive height for the buffer window while
// keeping it strictly within [bufferMinHeight, bufferMaxHeight].
func desiredBufferHeight(buf domain.BufferSnapshot, snap domain.AppSnapshot) int {
	switch buf.Phase {
	case domain.BufferClosed:
		return bufferMinHeight
	case domain.BufferRecording:
		draftLines := min(len(wrapTranscriptLines(buf.DraftText, 64)), 2)
		live := strings.TrimSpace(buf.PendingSpeech)
		if live == "" && snap.Capsule.Canvas != nil {
			live = strings.TrimSpace(canvasPlainText(snap.Capsule.Canvas))
		}
		if live == "" {
			live = strings.TrimSpace(snap.Capsule.PartialText)
		}
		liveLines := min(len(wrapTranscriptLines(live, 60)), 3)
		bodyH := 20 + draftLines*18 + liveLines*20
		if draftLines > 0 && liveLines > 0 {
			bodyH += 8
		}
		if bodyH < 64 {
			bodyH = 64
		}
		// Header (40) + dividers (2) + body + footer (42) + shadow padding (28).
		return clampInt(112+bodyH, bufferMinHeight, bufferMaxHeight)
	case domain.BufferMerging:
		lines := len(wrapTranscriptLines(buf.DraftText, 64))
		h := 196 + max(lines-2, 0)*22
		if strings.TrimSpace(buf.PendingSpeech) != "" {
			h += 28
		}
		return clampInt(h, bufferMinHeight, bufferMaxHeight)
	default:
		lines := len(wrapTranscriptLines(buf.DraftText, 64))
		if lines < 3 {
			lines = 3
		}
		// Header (38) + editor padding (20) + lines*21 + footer (42) + shadow padding (28).
		h := 128 + lines*21
		if strings.TrimSpace(buf.LastSummary) != "" {
			h += 24
		}
		if buf.Conflict != nil {
			h += 42
		}
		if buf.Phase == domain.BufferError || buf.Message.Key == "buffer.mergeFailed" {
			h += 38
		}
		return clampInt(h, bufferMinHeight, bufferMaxHeight)
	}
}

// BufferWindow manages the native floating voice buffer window lifecycle,
// drag memory, multi-display work-area clamping, send-before-hide timing, and
// lightweight 400ms frontmost-app probing while visible and idle/editing.
type BufferWindow struct {
	app  *mygo.Application
	ctrl domain.Controller
	tr   *i18n.Translator

	mu            sync.Mutex
	win           *mygo.Window
	placement     bufferPlacement // accessed on the MyGo main thread
	hiddenForSend bool
	lastSnap      domain.AppSnapshot
	cancel        context.CancelFunc
	offDisplays   func()
	offMove       func()
	started       bool
	closed        bool

	peekActiveApp func(context.Context) (domain.ActiveAppContext, error)
	onActiveApp   func(domain.ActiveAppContext)
	lastSeenPID   int
	lastSeenBID   string
}

// NewBufferWindow creates a BufferWindow wired to app, ctrl, and tr.
func NewBufferWindow(app *mygo.Application, ctrl domain.Controller, tr *i18n.Translator) (*BufferWindow, error) {
	if ctrl == nil {
		return nil, errors.New("overlay: controller is required")
	}
	if app == nil {
		app = mygo.App
	}
	tr = translatorOrDefault(tr)

	bw := &BufferWindow{
		app:  app,
		ctrl: ctrl,
		tr:   tr,
	}

	if app.IsReady() {
		bw.ensureWindow()
	} else {
		app.WhenReady(func() {
			bw.ensureWindow()
		})
	}

	return bw, nil
}

// SetActiveAppPeeker configures optional 400ms read-only frontmost app probing
// while the buffer window is visible and not recording.
func (bw *BufferWindow) SetActiveAppPeeker(
	peeker func(context.Context) (domain.ActiveAppContext, error),
	onSwitch func(domain.ActiveAppContext),
) {
	bw.mu.Lock()
	bw.peekActiveApp = peeker
	bw.onActiveApp = onSwitch
	bw.lastSeenPID = 0
	bw.lastSeenBID = ""
	bw.mu.Unlock()
}

func (bw *BufferWindow) ensureWindow() *mygo.Window {
	bw.mu.Lock()
	if bw.closed {
		bw.mu.Unlock()
		return nil
	}
	if bw.win != nil {
		w := bw.win
		bw.mu.Unlock()
		return w
	}
	bw.mu.Unlock()

	hooks := BufferViewHooks{
		BeforeSend: bw.hideForSend,
		AfterSend:  bw.handleAfterSend,
	}
	opts := BufferWindowOptions(bw.ctrl, bw.tr, hooks)
	w := mygo.NewWindow(opts)
	w.SetVisibleOnAllWorkspaces(true)

	offMove := w.OnMove(func() {
		mygo.RunOnMain(func() {
			if bw.window() == w {
				x, y := w.Position()
				bw.placement.recordUserMove(x, y)
			}
		})
	})

	offDisplays := mygo.Screen.OnDisplaysChanged(func() {
		mygo.RunOnMain(func() {
			if bw.window() == w && bw.placement.visible {
				bw.placement.apply(w, true, 0, 0, allScreenWorkAreas)
			}
		})
	})

	bw.mu.Lock()
	if bw.closed {
		bw.mu.Unlock()
		offMove()
		offDisplays()
		w.Destroy()
		return nil
	}
	bw.win = w
	bw.placement = bufferPlacement{width: opts.Width, height: opts.Height}
	bw.offMove = offMove
	bw.offDisplays = offDisplays
	bw.mu.Unlock()

	bw.syncState(bw.ctrl.Snapshot())
	return w
}

type bufferNative interface {
	SetSize(int, int)
	SetPosition(int, int)
	ShowInactive()
	Hide()
}

type bufferPlacement struct {
	width, height, x, y int
	positioned, visible bool
	hasCustomPos        bool
	customX, customY    int
	programmaticMove    bool
}

func (p *bufferPlacement) recordUserMove(x, y int) {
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

func (p *bufferPlacement) apply(w bufferNative, show bool, width, height int, workAreas func() []mygo.Rectangle) {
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

	if areas := workAreas(); len(areas) > 0 {
		var targetX, targetY int
		if p.hasCustomPos {
			targetX, targetY = clampToWorkAreas(p.customX, p.customY, p.width, p.height, areas)
		} else {
			area := areas[0]
			defaultX := area.X + (area.Width-p.width)/2
			defaultY := area.Y + area.Height - p.height - bufferScreenBottomMargin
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

// clampToWorkAreas picks the connected display that best matches the window's
// current position (center containment first, then largest intersection area,
// falling back to the primary display at index 0) and clamps inside its bounds.
func clampToWorkAreas(x, y, width, height int, areas []mygo.Rectangle) (int, int) {
	if len(areas) == 0 {
		return x, y
	}
	cx := x + width/2
	cy := y + height/2
	best := areas[0]
	foundCenter := false
	bestOverlap := -1

	for _, area := range areas {
		if area.Width <= 0 || area.Height <= 0 {
			continue
		}
		if cx >= area.X && cx < area.X+area.Width && cy >= area.Y && cy < area.Y+area.Height {
			best = area
			foundCenter = true
			break
		}
		ow := min(x+width, area.X+area.Width) - max(x, area.X)
		oh := min(y+height, area.Y+area.Height) - max(y, area.Y)
		overlap := 0
		if ow > 0 && oh > 0 {
			overlap = ow * oh
		}
		if overlap > bestOverlap {
			bestOverlap = overlap
			best = area
		}
	}
	if !foundCenter && bestOverlap <= 0 {
		best = areas[0]
	}
	return clampToWorkArea(x, y, width, height, best)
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

func allScreenWorkAreas() []mygo.Rectangle {
	if !mygo.App.IsReady() {
		return nil
	}
	primary, ok := primaryScreenWorkArea()
	displays := mygo.Screen.Displays()
	areas := make([]mygo.Rectangle, 0, len(displays)+1)
	if ok {
		areas = append(areas, primary)
	}
	for _, d := range displays {
		r := d.WorkArea
		if r.Width <= 0 || r.Height <= 0 {
			r = d.Bounds
		}
		if r.Width <= 0 || r.Height <= 0 {
			continue
		}
		if ok && r == primary {
			continue
		}
		areas = append(areas, r)
	}
	return areas
}

// Start begins observing controller snapshots and optional frontmost-app probes.
func (bw *BufferWindow) Start(ctx context.Context) {
	if ctx == nil {
		ctx = context.Background()
	}

	bw.mu.Lock()
	if bw.closed || bw.started {
		bw.mu.Unlock()
		return
	}
	subCtx, cancel := context.WithCancel(ctx)
	bw.cancel = cancel
	bw.started = true
	bw.mu.Unlock()

	bw.syncState(bw.ctrl.Snapshot())

	go func() {
		ch := bw.ctrl.Subscribe(subCtx)
		for {
			select {
			case <-subCtx.Done():
				return
			case snap, ok := <-ch:
				if !ok {
					return
				}
				bw.syncState(snap)
			}
		}
	}()

	go bw.pollActiveAppLoop(subCtx)
}

func (bw *BufferWindow) pollActiveAppLoop(ctx context.Context) {
	ticker := time.NewTicker(bufferPeekInterval)
	defer ticker.Stop()
	selfPID := os.Getpid()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			bw.mu.Lock()
			peeker := bw.peekActiveApp
			onSwitch := bw.onActiveApp
			buf := bw.lastSnap.Buffer
			hidden := bw.hiddenForSend
			lastPID := bw.lastSeenPID
			lastBID := bw.lastSeenBID
			bw.mu.Unlock()

			if peeker == nil || onSwitch == nil {
				continue
			}
			if !buf.Visible || hidden || buf.Phase == domain.BufferRecording || buf.Phase == domain.BufferClosed || buf.Phase == domain.BufferSending {
				continue
			}
			app, err := peeker(ctx)
			if err != nil || app.ProcessID <= 0 || app.ProcessID == selfPID {
				continue
			}
			if app.ProcessID == lastPID && app.BundleID == lastBID {
				continue
			}
			bw.mu.Lock()
			bw.lastSeenPID = app.ProcessID
			bw.lastSeenBID = app.BundleID
			bw.mu.Unlock()
			onSwitch(app)
		}
	}
}

func (bw *BufferWindow) hideForSend() {
	bw.mu.Lock()
	bw.hiddenForSend = true
	bw.mu.Unlock()
	bw.present(false, 0, 0)
}

func (bw *BufferWindow) handleAfterSend(err error) {
	if err == nil {
		return
	}
	bw.mu.Lock()
	bw.hiddenForSend = false
	snap := bw.lastSnap
	bw.mu.Unlock()

	if snap.Buffer.Visible || snap.Buffer.Phase == domain.BufferError || strings.TrimSpace(snap.Buffer.DraftText) != "" {
		height := desiredBufferHeight(snap.Buffer, snap)
		bw.present(true, bufferWindowWidth, height)
	}
}

func (bw *BufferWindow) syncState(snap domain.AppSnapshot) {
	buf := snap.Buffer
	bw.mu.Lock()
	bw.lastSnap = snap
	if !buf.Visible || buf.Phase == domain.BufferClosed || buf.Phase == domain.BufferError || buf.Phase == domain.BufferEditing {
		bw.hiddenForSend = false
	}
	if !buf.Visible || buf.Phase == domain.BufferClosed {
		bw.lastSeenPID = 0
		bw.lastSeenBID = ""
	} else if buf.ActiveTarget.ProcessID > 0 && bw.lastSeenPID == 0 {
		bw.lastSeenPID = buf.ActiveTarget.ProcessID
		bw.lastSeenBID = buf.ActiveTarget.BundleID
	}
	hiddenForSend := bw.hiddenForSend
	bw.mu.Unlock()

	shouldShow := buf.Visible && buf.Phase != domain.BufferClosed && buf.Phase != domain.BufferSending && !hiddenForSend
	height := desiredBufferHeight(buf, snap)
	bw.present(shouldShow, bufferWindowWidth, height)
}

func (bw *BufferWindow) present(show bool, width, height int) {
	if bw.window() == nil {
		return
	}
	mygo.RunOnMain(func() {
		w := bw.window()
		if w == nil || w.IsDestroyed() {
			return
		}
		p := &bw.placement
		if show == p.visible && (!show || (p.positioned && (width == 0 || (width == p.width && height == p.height)))) {
			return
		}
		p.apply(w, show, width, height, allScreenWorkAreas)
	})
}

// Show displays the BufferWindow without stealing keyboard focus.
func (bw *BufferWindow) Show() { bw.present(true, 0, 0) }

// Hide hides the BufferWindow.
func (bw *BufferWindow) Hide() { bw.present(false, 0, 0) }

// Close stops observation and destroys the BufferWindow.
func (bw *BufferWindow) Close() {
	bw.mu.Lock()
	if bw.closed {
		bw.mu.Unlock()
		return
	}
	bw.closed = true
	cancel := bw.cancel
	bw.cancel = nil
	offMove := bw.offMove
	bw.offMove = nil
	offDisplays := bw.offDisplays
	bw.offDisplays = nil
	w := bw.win
	bw.win = nil
	bw.mu.Unlock()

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
func (bw *BufferWindow) Window() *mygo.Window {
	return bw.window()
}

func (bw *BufferWindow) window() *mygo.Window {
	bw.mu.Lock()
	defer bw.mu.Unlock()
	return bw.win
}
