package overlay

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/i18n"
)

const (
	capsuleWindowWidth         = 600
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
		count = domain.SplitTypewriterDocument(text, capsuleTranscriptMaxCols, capsuleTranscriptMaxLines).TotalLines
	}
	if count <= 1 {
		return 1
	}
	return count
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
	h := desiredTypewriterCapsuleHeight(capsuleSubtitleLineCount(cs))
	if len(cs.VisualThumbs) > 0 {
		h += capsuleThumbStripHeight
	}
	if cs.Phase == domain.CapsuleListening {
		if cs.VisualSelect != nil {
			h += capsuleVisualSelectHeight
		}
		if cs.VisualNotice.Key != "" {
			h += 30
		}
	}
	if capsuleShowsTelemetryBar(cs) {
		h += capsuleTelemetryBarH
	}
	return capsuleWindowWidth, h
}

func desiredCapsuleSizeForSnapshot(snap domain.AppSnapshot) (width, height int) {
	w, h := desiredCapsuleSize(snap.Capsule)
	if capsuleShowsTelemetryBar(snap.Capsule) {
		h -= capsuleTelemetryBarH
	}
	if snap.Settings.CaptionTelemetryEnabled() && capsuleShowsTelemetryBarForSettings(snap.Settings, snap.Capsule) {
		h += capsuleTelemetryBarH
	}
	return w, h
}

// CapsuleWindowOptions returns the MyGo window configuration for the floating
// Capsule. Panel:true with DisableFocus:false creates a non-activating NSPanel
// on macOS (and topmost non-taskbar tool window on Windows): showing it via
// ShowInactive never steals focus from the user's active app, while clicking
// the upper typewriter paper sheet allows direct keyboard & CJK IME editing
// without activating Mypeless.
func CapsuleWindowOptions(ctrl domain.Controller, tr *i18n.Translator, hooks ...CapsuleViewHooks) mygo.WindowOptions {
	var h CapsuleViewHooks
	if len(hooks) > 0 {
		h = hooks[0]
	}
	return mygo.WindowOptions{
		Title:             "Mypeless Capsule",
		Width:             capsuleWindowWidth,
		Height:            capsuleCompactHeight,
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
		Content:           ui.View(NewCapsuleView(ctrl, tr, h)),
	}
}

// CapsuleWindow manages the native floating Capsule window lifecycle, size, and visibility.
type CapsuleWindow struct {
	app  *mygo.Application
	ctrl domain.Controller
	tr   *i18n.Translator

	mu           sync.Mutex
	win          *mygo.Window
	placement    capsulePlacement // accessed on the MyGo main thread
	bannerShown  bool             // accessed on the MyGo main thread
	bannerClose  *time.Timer      // accessed on the MyGo main thread
	paperEditing bool
	cancel       context.CancelFunc
	offDisplays  func()
	started      bool
	closed       bool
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

	opts := CapsuleWindowOptions(cw.ctrl, cw.tr, CapsuleViewHooks{
		OnPaperEditChanged: cw.setPaperEditing,
	})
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

type capsuleBoundsNative interface {
	SetBounds(mygo.Rectangle)
}

type capsulePlacement struct {
	width, height, x, y int
	positioned, visible bool
}

// computeBottomAnchoredBounds returns the centered X, bottom-anchored Y, and
// safe-area-clamped height for a capsule inside work area. As height grows,
// the bottom edge (y + height) stays anchored at area.Y + area.Height -
// capsuleScreenBottomMargin while clamping the top edge to area.Y so the
// capsule never intrudes into the menu bar.
func computeBottomAnchoredBounds(width, height int, area mygo.Rectangle) mygo.Rectangle {
	effH := height
	if area.Height > 0 && effH > area.Height {
		effH = area.Height
	}
	x := area.X + (area.Width-width)/2
	y := max(area.Y, area.Y+area.Height-effH-capsuleScreenBottomMargin)
	return mygo.Rectangle{X: x, Y: y, Width: width, Height: effH}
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

	targetW, targetH := p.width, p.height
	if width > 0 {
		targetW, targetH = width, height
	}

	if area, ok := workArea(); ok {
		bounds := computeBottomAnchoredBounds(targetW, targetH, area)
		sizeChanged := bounds.Width != p.width || bounds.Height != p.height
		posChanged := !p.positioned || bounds.X != p.x || bounds.Y != p.y
		p.width, p.height = bounds.Width, bounds.Height
		p.x, p.y, p.positioned = bounds.X, bounds.Y, true

		if sizeChanged || posChanged {
			if bw, hasAtomic := w.(capsuleBoundsNative); hasAtomic {
				// Atomic frame update guarantees the bottom anchor never twitches
				// downward for a frame as the typewriter paper sheet grows upward.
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

func (cw *CapsuleWindow) setPaperEditing(editing bool) {
	cw.mu.Lock()
	cw.paperEditing = editing
	cw.mu.Unlock()
}

// IsPaperEditing reports whether the user is currently editing the upper
// typewriter paper sheet inside the floating capsule.
func (cw *CapsuleWindow) IsPaperEditing() bool {
	cw.mu.Lock()
	defer cw.mu.Unlock()
	return cw.paperEditing
}

func (cw *CapsuleWindow) syncVisibility(snap domain.AppSnapshot) {
	if snap.Capsule.Phase != domain.CapsuleListening {
		cw.setPaperEditing(false)
	}
	show := shouldShowCapsuleWindow(snap)
	width, height := desiredCapsuleSizeForSnapshot(snap)
	mygo.RunOnMain(func() {
		if cw.window() == nil {
			return
		}
		listening := show && snap.Capsule.Phase == domain.CapsuleListening && snap.Capsule.Stage != domain.StageStoppingAudio
		active := listening && snap.Capsule.VisualSelect != nil
		if listening && !active && cw.bannerShown {
			var closing *time.Timer
			closing = time.AfterFunc(capsuleVisualSelectMotion+32*time.Millisecond, func() {
				mygo.RunOnMain(func() {
					if cw.bannerClose == closing {
						cw.bannerClose = nil
						cw.syncVisibility(cw.ctrl.Snapshot())
					}
				})
			})
			cw.bannerClose = closing
		}
		if cw.bannerClose != nil {
			if active || !listening {
				cw.bannerClose.Stop()
				cw.bannerClose = nil
			} else {
				height += capsuleVisualSelectHeight
			}
		}
		cw.bannerShown = active
		cw.present(show, width, height)
	})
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

// RaiseForVisualSelect keeps the visible capsule above the selection panel.
func (cw *CapsuleWindow) RaiseForVisualSelect() {
	mygo.RunOnMain(func() {
		if w := cw.window(); w != nil && cw.placement.visible && !w.IsDestroyed() {
			w.ShowInactive()
		}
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
