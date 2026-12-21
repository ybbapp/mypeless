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
	capsuleWindowWidth         = 520
	capsuleCompactHeight       = 78
	capsuleSubtitle1LineHeight = 138
	capsuleSubtitle2LineHeight = 160
	capsuleSubtitle3LineHeight = 182
	capsuleWindowHeight        = capsuleSubtitle3LineHeight
	capsuleRecovery1LineHeight = 140
	capsuleManualCopyHeight    = 160
	capsuleScreenBottomMargin  = 10
)

// capsuleNeedsManualCopy reports whether the capsule should present the
// interactive recovery bar after output could not be inserted automatically.
func capsuleNeedsManualCopy(cs domain.CapsuleState) bool {
	return cs.NeedsManualCopy && strings.TrimSpace(cs.ResultText) != ""
}

// capsuleHasSubtitleArea reports whether the capsule needs vertical space for
// live streaming subtitles, a polishing draft preview, or streaming AI output.
func capsuleHasSubtitleArea(cs domain.CapsuleState) bool {
	if hasCanvasContent(cs.Canvas) {
		switch cs.Phase {
		case domain.CapsuleListening, domain.CapsuleTranscribing, domain.CapsulePolishing:
			return true
		}
	}
	switch cs.Phase {
	case domain.CapsuleListening, domain.CapsuleTranscribing:
		return strings.TrimSpace(cs.PartialText) != ""
	case domain.CapsulePolishing:
		return strings.TrimSpace(cs.PolishedText) != "" || strings.TrimSpace(cs.PartialText) != ""
	default:
		return false
	}
}

func capsuleSubtitleLineCount(cs domain.CapsuleState) int {
	if !capsuleHasSubtitleArea(cs) {
		return 0
	}
	var count int
	if cs.Canvas != nil && hasCanvasContent(cs.Canvas) {
		count = len(wrapCanvasSpans(flattenCanvasSpans(cs.Canvas), capsuleTranscriptMaxCols))
	} else {
		text := cs.PartialText
		if cs.Phase == domain.CapsulePolishing && strings.TrimSpace(cs.PolishedText) != "" {
			text = cs.PolishedText
		}
		count = len(wrapTranscriptLines(text, capsuleTranscriptMaxCols))
	}
	if count <= 1 {
		return 1
	}
	return min(count, capsuleTranscriptMaxLines)
}

func capsuleRecoveryLineCount(cs domain.CapsuleState) int {
	preview := formatManualCopyPreview(cs.ResultText)
	if preview == "" {
		return 1
	}
	n := len(wrapTranscriptLines(preview, 56))
	if n <= 1 {
		return 1
	}
	return 2
}

func desiredCapsuleSize(cs domain.CapsuleState) (width, height int) {
	if capsuleNeedsManualCopy(cs) {
		if capsuleRecoveryLineCount(cs) <= 1 {
			return capsuleWindowWidth, capsuleRecovery1LineHeight
		}
		return capsuleWindowWidth, capsuleManualCopyHeight
	}
	switch capsuleSubtitleLineCount(cs) {
	case 1:
		return capsuleWindowWidth, capsuleSubtitle1LineHeight
	case 2:
		return capsuleWindowWidth, capsuleSubtitle2LineHeight
	case 3:
		return capsuleWindowWidth, capsuleSubtitle3LineHeight
	default:
		return capsuleWindowWidth, capsuleCompactHeight
	}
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
	placement   capsulePlacement // accessed on the MyGo main thread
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
	offDisplays := mygo.Screen.OnDisplaysChanged(func() {
		mygo.RunOnMain(func() {
			if cw.window() == w && cw.placement.visible {
				cw.placement.apply(w, true, 0, 0, primaryScreenWorkArea)
			}
		})
	})

	cw.mu.Lock()
	if cw.closed {
		cw.mu.Unlock()
		offDisplays()
		w.Destroy()
		return nil
	}
	cw.win = w
	cw.placement = capsulePlacement{width: opts.Width, height: opts.Height}
	cw.offDisplays = offDisplays
	cw.mu.Unlock()

	cw.syncVisibility(cw.ctrl.Snapshot())
	return w
}

type capsuleNative interface {
	SetSize(int, int)
	SetPosition(int, int)
	ShowInactive()
	Hide()
}

type capsulePlacement struct {
	width, height, x, y int
	positioned, visible bool
}

// Zero dimensions preserve the last size for explicit Show and display changes.
func (p *capsulePlacement) apply(w capsuleNative, show bool, width, height int, workArea func() (mygo.Rectangle, bool)) {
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
		x := area.X + (area.Width-p.width)/2
		y := max(area.Y, area.Y+area.Height-p.height-capsuleScreenBottomMargin)
		if !p.positioned || x != p.x || y != p.y {
			p.x, p.y, p.positioned = x, y, true
			w.SetPosition(x, y)
		}
	}
	if !p.visible {
		p.visible = true
		w.ShowInactive()
	}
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

func shouldShowCapsuleWindow(snap domain.AppSnapshot) bool {
	return (snap.Capsule.Phase != domain.CapsuleIdle || !snap.Settings.HideCapsuleWhenIdle || capsuleNeedsManualCopy(snap.Capsule)) && !snap.Buffer.Visible
}

func (cw *CapsuleWindow) syncVisibility(snap domain.AppSnapshot) {
	shouldShow := shouldShowCapsuleWindow(snap)
	width, height := desiredCapsuleSize(snap.Capsule)
	cw.present(shouldShow, width, height)
}

func (cw *CapsuleWindow) present(show bool, width, height int) {
	if cw.window() == nil {
		return
	}
	mygo.RunOnMain(func() {
		w := cw.window()
		if w == nil || w.IsDestroyed() {
			return
		}
		p := &cw.placement
		// Screen changes have their own callback. Skip screen queries on audio ticks.
		if show == p.visible && (!show || (p.positioned && (width == 0 || (width == p.width && height == p.height)))) {
			return
		}
		p.apply(w, show, width, height, primaryScreenWorkArea)
	})
}

// Show displays the Capsule window without stealing keyboard focus.
func (cw *CapsuleWindow) Show() { cw.present(true, 0, 0) }

// Hide hides the Capsule window.
func (cw *CapsuleWindow) Hide() { cw.present(false, 0, 0) }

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
