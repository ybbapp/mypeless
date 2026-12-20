//go:build darwin && !ios

package native

import (
	"context"
	"math"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf16"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
	"github.com/egoist/mygo"
	"github.com/ybbapp/mypeless/internal/domain"
)

type dgPoint struct{ X, Y float64 }
type dgSize struct{ Width, Height float64 }
type dgRect struct {
	Origin dgPoint
	Size   dgSize
}
type dgRange struct {
	Location uint
	Length   uint
}
type dgEdgeInsets struct{ Top, Left, Bottom, Right float64 }

func (r DragGuideRect) dg() dgRect {
	return dgRect{dgPoint{r.X, r.Y}, dgSize{r.W, r.H}}
}

func fromDGRect(r dgRect) DragGuideRect {
	return DragGuideRect{X: r.Origin.X, Y: r.Origin.Y, W: r.Size.Width, H: r.Size.Height}
}

const (
	dgSettingsBundleID = "com.apple.systempreferences"

	dgWindowStyleBorderless         = 0
	dgWindowStyleNonactivatingPanel = 1 << 7
	dgBackingStoreBuffered          = 2
	dgFloatingWindowLevel           = 3
	dgCollectionCanJoinAllSpaces    = 1 << 0
	dgCollectionFullScreenAuxiliary = 1 << 8

	dgVisualEffectMaterialPopover      = 6
	dgVisualEffectMaterialHUDWindow    = 13
	dgVisualEffectBlendingBehindWindow = 0
	dgVisualEffectStateActive          = 1

	dgBoxCustom      = 4
	dgNoTitle        = 0
	dgImageOnly      = 1
	dgImageStretch   = 1

	dgDragOperationCopy     = 1
	dgDraggingFormationNone = 1

	dgTrackingMouseEnteredAndExited = 0x01
	dgTrackingActiveAlways          = 0x80
	dgTrackingInVisibleRect         = 0x200

	dgCGWindowListOnScreenOnly     = 1 << 0
	dgCGWindowListExcludeDesktop   = 1 << 4
	dgCGEventSourceStateCombined   = 0
	dgCGMouseButtonLeft            = 0
	dgNSFontWeightMedium           = 0.23
	dgNSFontWeightSemibold         = 0.30
	dgNSFontWeightBold             = 0.40
	dgNSWindowContentViewPadding   = 12.0
	dgPanelRadius                  = 16.0
	dgCardRadius                   = 10.0
	dgBackBtnSize                  = 32.0
	dgArrowSize                    = 24.0
	dgCardHeight                   = 48.0
	dgIconSize                     = 32.0
	dgDragIconSize                 = 56.0
	dgHoverLift                    = 1.0
	dgArrowBobAmp                  = 4.0
	dgArrowBobPeriodSec            = 1.4
	dgTrackInterval                = time.Second / 30
	dgPollInterval                 = 350 * time.Millisecond
	dgGrantedHold                  = 900 * time.Millisecond
	dgSettingsMissesLimit          = 12
)

type dragGuideNativeAPI struct {
	copyWindowList func(uint32, uint32) uintptr
	buttonState    func(uint32, uint32) bool
	cfRelease      func(uintptr)
}

var loadDragGuideAPI = sync.OnceValues(func() (*dragGuideNativeAPI, error) {
	if _, err := loadMacAPI(); err != nil {
		return nil, err
	}
	cg, err := loadFramework("CoreGraphics")
	if err != nil {
		return nil, err
	}
	cf, err := loadFramework("CoreFoundation")
	if err != nil {
		return nil, err
	}
	api := new(dragGuideNativeAPI)
	purego.RegisterLibFunc(&api.copyWindowList, cg, "CGWindowListCopyWindowInfo")
	purego.RegisterLibFunc(&api.buttonState, cg, "CGEventSourceButtonState")
	purego.RegisterLibFunc(&api.cfRelease, cf, "CFRelease")
	return api, nil
})

var (
	dgClassesOnce sync.Once
	dgClassesErr  error

	dgActive   *dragGuideFlow // main thread only
	dgDragging atomic.Bool

	dgFlowMu   sync.Mutex
	dgLastFlow *dragGuideFlow
)

var dgAppTypes = []string{
	"public.file-url",
	"public.url",
	"NSFilenamesPboardType",
	"com.apple.pasteboard.promised-file-url",
	"public.utf8-plain-text",
}

type dragGuideViews struct {
	effect       objc.ID
	tint         objc.ID
	border       objc.ID
	backBtn      objc.ID
	backBg       objc.ID
	arrowBg      objc.ID
	arrowIcon    objc.ID
	titleLabel   objc.ID
	hintLabel    objc.ID
	fallbackBtn  objc.ID
	cardBox      objc.ID
	iconView     objc.ID
	nameLabel    objc.ID
	dragView     objc.ID
	trackingArea objc.ID
	target       objc.ID
}

type dragGuideFlow struct {
	opts      PermissionDragGuideOptions
	api       *dragGuideNativeAPI
	macAPI    *macAPI
	sm        *DragGuideStateMachine
	stateMu   sync.Mutex
	stop      chan struct{}
	stopOnce  sync.Once
	grantOnce sync.Once
	appPath   string
	appName   string

	// Main thread only:
	panel      objc.ID
	views      dragGuideViews
	shown      bool
	isDark     bool
	hovered    bool
	arrowBase  dgPoint
	cardBase   DragGuideRect
	iconBase   DragGuideRect
	nameBase   DragGuideRect
	titleH     float64
	hintH      float64
	panelH     float64
	dragOrigin dgPoint
	dragBegan  bool
	bobStart   time.Time
	lastBobDY  float64
	targetHeld bool
}

func (f *dragGuideFlow) close() {
	f.stopOnce.Do(func() { close(f.stop) })
}

func (f *dragGuideFlow) state() DragGuideState {
	f.stateMu.Lock()
	defer f.stateMu.Unlock()
	return f.sm.State()
}

func (f *dragGuideFlow) transition(ev DragGuideEvent) DragGuideState {
	f.stateMu.Lock()
	defer f.stateMu.Unlock()
	return f.sm.Transition(ev)
}

func (f *dragGuideFlow) shouldAnimateArrow() bool {
	f.stateMu.Lock()
	defer f.stateMu.Unlock()
	return f.sm.ShouldAnimateArrow()
}

func (f *dragGuideFlow) canDrag() bool {
	f.stateMu.Lock()
	defer f.stateMu.Unlock()
	return f.sm.CanDrag()
}

func dgSel(name string) objc.SEL { return objc.RegisterName(name) }

func registerDragGuideClasses() error {
	dgClassesOnce.Do(func() {
		source := objc.GetProtocol("NSDraggingSource")
		var dragProtocols []*objc.Protocol
		if source != nil {
			dragProtocols = append(dragProtocols, source)
		}
		_, dgClassesErr = objc.RegisterClass("MypelessPermDragView", objc.GetClass("NSView"), dragProtocols, nil, []objc.MethodDef{
			{Cmd: dgSel("mouseDown:"), Fn: dgCardMouseDown},
			{Cmd: dgSel("mouseDragged:"), Fn: dgCardMouseDragged},
			{Cmd: dgSel("mouseUp:"), Fn: dgCardMouseUp},
			{Cmd: dgSel("mouseEntered:"), Fn: dgCardMouseEntered},
			{Cmd: dgSel("mouseExited:"), Fn: dgCardMouseExited},
			{Cmd: dgSel("updateTrackingAreas"), Fn: dgCardUpdateTrackingAreas},
			{Cmd: dgSel("acceptsFirstMouse:"), Fn: func(objc.ID, objc.SEL, objc.ID) bool { return true }},
			{Cmd: dgSel("mouseDownCanMoveWindow"), Fn: func(objc.ID, objc.SEL) bool { return false }},
			{Cmd: dgSel("resetCursorRects"), Fn: dgCardResetCursorRects},
			{Cmd: dgSel("draggingSession:sourceOperationMaskForDraggingContext:"), Fn: func(objc.ID, objc.SEL, objc.ID, int) uint { return dgDragOperationCopy }},
			{Cmd: dgSel("ignoreModifierKeysForDraggingSession:"), Fn: func(objc.ID, objc.SEL, objc.ID) bool { return true }},
			{Cmd: dgSel("draggingSession:endedAtPoint:operation:"), Fn: dgCardDraggingEnded},
		})
		if dgClassesErr != nil {
			return
		}

		writing := objc.GetProtocol("NSPasteboardWriting")
		var writerProtocols []*objc.Protocol
		if writing != nil {
			writerProtocols = append(writerProtocols, writing)
		}
		_, dgClassesErr = objc.RegisterClass("MypelessPermAppWriter", objc.GetClass("NSObject"), writerProtocols, nil, []objc.MethodDef{
			{Cmd: dgSel("writableTypesForPasteboard:"), Fn: dgWriterTypes},
			{Cmd: dgSel("pasteboardPropertyListForType:"), Fn: dgWriterPropertyList},
		})
		if dgClassesErr != nil {
			return
		}

		_, dgClassesErr = objc.RegisterClass("MypelessPermGuideTarget", objc.GetClass("NSObject"), nil, nil, []objc.MethodDef{
			{Cmd: dgSel("goBack:"), Fn: dgTargetGoBack},
			{Cmd: dgSel("reopenSettings:"), Fn: dgTargetReopenSettings},
		})
	})
	return dgClassesErr
}

func dgWriterTypes(_ objc.ID, _ objc.SEL, _ objc.ID) objc.ID {
	arr := send[objc.ID](class("NSMutableArray"), "array")
	for _, typ := range dgAppTypes {
		send[objc.ID](arr, "addObject:", nsString(typ))
	}
	return arr
}

func dgWriterPropertyList(_ objc.ID, _ objc.SEL, typ objc.ID) objc.ID {
	if dgActive == nil {
		return 0
	}
	path := dgActive.appPath
	switch goString(typ) {
	case "public.file-url", "public.url", "com.apple.pasteboard.promised-file-url":
		u := send[objc.ID](class("NSURL"), "fileURLWithPath:", nsString(path))
		if u == 0 {
			return 0
		}
		return send[objc.ID](u, "absoluteString")
	case "NSFilenamesPboardType":
		return send[objc.ID](class("NSArray"), "arrayWithObject:", nsString(path))
	case "public.utf8-plain-text":
		return nsString(path)
	}
	return 0
}

func dgTargetGoBack(_ objc.ID, _ objc.SEL, _ objc.ID) {
	f := dgActive
	if f == nil {
		return
	}
	f.close()
	app := send[objc.ID](class("NSApplication"), "sharedApplication")
	if app != 0 {
		send[objc.ID](app, "activateIgnoringOtherApps:", true)
	}
}

func dgTargetReopenSettings(_ objc.ID, _ objc.SEL, _ objc.ID) {
	f := dgActive
	if f == nil || f.opts.OnOpenSettings == nil {
		return
	}
	fn := f.opts.OnOpenSettings
	go func() { _ = fn() }()
}

func dgCardResetCursorRects(self objc.ID, _ objc.SEL) {
	if dgActive != nil && !dgActive.canDrag() {
		return
	}
	bounds := send[dgRect](self, "bounds")
	cursor := send[objc.ID](class("NSCursor"), "openHandCursor")
	send[objc.ID](self, "addCursorRect:cursor:", bounds, cursor)
}

func dgCardUpdateTrackingAreas(self objc.ID, _ objc.SEL) {
	f := dgActive
	if f == nil {
		return
	}
	if f.views.trackingArea != 0 {
		send[objc.ID](self, "removeTrackingArea:", f.views.trackingArea)
		send[objc.ID](f.views.trackingArea, "release")
		f.views.trackingArea = 0
	}
	opts := uint(dgTrackingMouseEnteredAndExited | dgTrackingActiveAlways | dgTrackingInVisibleRect)
	area := send[objc.ID](class("NSTrackingArea"), "alloc")
	area = send[objc.ID](area, "initWithRect:options:owner:userInfo:", dgRect{}, opts, self, objc.ID(0))
	send[objc.ID](self, "addTrackingArea:", area)
	f.views.trackingArea = area
}

func dgCardMouseEntered(_ objc.ID, _ objc.SEL, _ objc.ID) {
	if dgActive == nil || !dgActive.canDrag() {
		return
	}
	dgActive.setHovered(true)
}

func dgCardMouseExited(_ objc.ID, _ objc.SEL, _ objc.ID) {
	if dgActive == nil {
		return
	}
	dgActive.setHovered(false)
}

func dgCardMouseDown(_ objc.ID, _ objc.SEL, event objc.ID) {
	if dgActive == nil || !dgActive.canDrag() {
		return
	}
	dgActive.dragOrigin = send[dgPoint](event, "locationInWindow")
	dgActive.dragBegan = false
}

func dgCardMouseUp(_ objc.ID, _ objc.SEL, _ objc.ID) {
	if dgActive != nil {
		dgActive.dragBegan = false
	}
}

func dgCardDraggingEnded(_ objc.ID, _ objc.SEL, _ objc.ID, _ dgPoint, _ uint) {
	if dgActive != nil {
		dgActive.endDrag()
	}
}

func dgCardMouseDragged(self objc.ID, _ objc.SEL, event objc.ID) {
	f := dgActive
	if f == nil || f.dragBegan || !f.canDrag() {
		return
	}
	at := send[dgPoint](event, "locationInWindow")
	if math.Hypot(at.X-f.dragOrigin.X, at.Y-f.dragOrigin.Y) <= 4 {
		return
	}
	f.dragBegan = true
	f.setHovered(false)

	writer := send[objc.ID](send[objc.ID](class("MypelessPermAppWriter"), "alloc"), "init")
	item := send[objc.ID](send[objc.ID](class("NSDraggingItem"), "alloc"), "initWithPasteboardWriter:", writer)
	icon := send[objc.ID](workspace(), "iconForFile:", nsString(f.appPath))
	if icon != 0 {
		send[objc.ID](icon, "setSize:", dgSize{dgDragIconSize, dgDragIconSize})
	}
	p := send[dgPoint](self, "convertPoint:fromView:", at, objc.ID(0))
	dragFrame := dgRect{
		Origin: dgPoint{p.X - dgDragIconSize/2, p.Y - dgDragIconSize/2},
		Size:   dgSize{dgDragIconSize, dgDragIconSize},
	}
	send[objc.ID](item, "setDraggingFrame:contents:", dragFrame, icon)
	items := send[objc.ID](class("NSArray"), "arrayWithObject:", item)
	session := send[objc.ID](self, "beginDraggingSessionWithItems:event:source:", items, event, self)
	if session != 0 {
		send[objc.ID](session, "setAnimatesToStartingPositionsOnCancelOrFail:", true)
		send[objc.ID](session, "setDraggingFormation:", dgDraggingFormationNone)
	}
	send[objc.ID](item, "release")
	send[objc.ID](writer, "release")

	dgDragging.Store(true)
	f.transition(DragGuideEventDragStart)
	f.snapArrowToBase()
	if f.panel != 0 {
		send[objc.ID](f.panel, "setIgnoresMouseEvents:", true)
		send[objc.ID](f.panel, "setAlphaValue:", 0.65)
	}
}

func (f *dragGuideFlow) endDrag() {
	dgDragging.Store(false)
	f.dragBegan = false
	st := f.transition(DragGuideEventDragEnd)
	if f.panel != 0 && st != DragGuideGranted {
		send[objc.ID](f.panel, "setIgnoresMouseEvents:", false)
		send[objc.ID](f.panel, "setAlphaValue:", 1.0)
	}
}

func resolveBundlePath() string {
	var path string
	pool := autoreleasePool()
	bundle := send[objc.ID](class("NSBundle"), "mainBundle")
	if bundle != 0 {
		if url := send[objc.ID](bundle, "bundleURL"); url != 0 {
			path = goString(send[objc.ID](url, "path"))
		}
	}
	pool()
	if strings.HasSuffix(path, ".app") {
		return path
	}
	if exe, err := os.Executable(); err == nil && exe != "" {
		return exe
	}
	return path
}

func resolveBundleName(appPath, fallback string) string {
	if strings.HasSuffix(appPath, ".app") {
		var name string
		pool := autoreleasePool()
		bundle := send[objc.ID](class("NSBundle"), "mainBundle")
		if bundle != 0 {
			if info := send[objc.ID](bundle, "infoDictionary"); info != 0 {
				if v := send[objc.ID](info, "objectForKey:", nsString("CFBundleDisplayName")); v != 0 {
					name = strings.TrimSpace(goString(v))
				}
				if name == "" {
					if v := send[objc.ID](info, "objectForKey:", nsString("CFBundleName")); v != 0 {
						name = strings.TrimSpace(goString(v))
					}
				}
			}
		}
		pool()
		name = strings.TrimSuffix(name, ".app")
		if name != "" {
			return name
		}
		base := appPath
		if idx := strings.LastIndex(base, "/"); idx >= 0 {
			base = base[idx+1:]
		}
		if trimmed := strings.TrimSuffix(base, ".app"); trimmed != "" {
			return trimmed
		}
	}
	return fallback
}

// CurrentAppName returns the running .app bundle's display name (without .app),
// distinguishing Mypeless from Mypeless Beta automatically, and falls back to
// fallback when running outside an app bundle (such as go run).
func CurrentAppName(fallback string) string {
	if _, err := loadMacAPI(); err != nil {
		return fallback
	}
	return resolveBundleName(resolveBundlePath(), fallback)
}

// ShowPermissionDragGuide displays the non-activating floating drag guide
// panel below System Settings for Accessibility or Input Monitoring.
// Callers should run it on a background goroutine; ctx cancellation closes it.
func ShowPermissionDragGuide(ctx context.Context, opts PermissionDragGuideOptions) (bool, error) {
	api, err := loadDragGuideAPI()
	if err != nil {
		return false, err
	}
	mac, err := loadMacAPI()
	if err != nil {
		return false, err
	}
	if err := registerDragGuideClasses(); err != nil {
		return false, err
	}

	appPath := opts.AppPath
	if appPath == "" {
		appPath = resolveBundlePath()
	}
	appName := opts.AppName
	if appName == "" {
		appName = resolveBundleName(appPath, "Mypeless")
	}

	f := &dragGuideFlow{
		opts:     opts,
		api:      api,
		macAPI:   mac,
		sm:       NewDragGuideStateMachine(false),
		stop:     make(chan struct{}),
		appPath:  appPath,
		appName:  appName,
		bobStart: time.Now(),
	}

	dgFlowMu.Lock()
	if dgLastFlow != nil {
		dgLastFlow.close()
	}
	dgLastFlow = f
	dgFlowMu.Unlock()

	defer func() {
		dgFlowMu.Lock()
		if dgLastFlow == f {
			dgLastFlow = nil
		}
		dgFlowMu.Unlock()
		mygo.RunOnMain(f.destroy)
	}()

	isGranted := opts.CheckGranted
	if isGranted == nil {
		isGranted = func() bool {
			switch opts.Permission {
			case domain.PermissionAccessibility:
				return mac.axTrusted()
			case domain.PermissionInputMonitoring:
				return mac.preflightListen()
			default:
				return false
			}
		}
	}

	if isGranted() {
		f.notifyGranted()
		return true, nil
	}

	if opts.OnOpenSettings != nil {
		if err := opts.OnOpenSettings(); err != nil {
			return false, err
		}
	}

	// Show immediately in fallback position while System Settings finishes launching.
	var (
		ticker     = time.NewTicker(dgTrackInterval)
		lastPoll   = time.Now()
		seen       bool
		misses     int
		lastFrame  DragGuideRect
		lastHasWin bool
		lastShow   bool
		placedOnce bool
	)
	defer ticker.Stop()

	mygo.RunOnMain(func() {
		f.place(DragGuideRect{}, false, true)
	})
	lastShow = true
	placedOnce = true

	for {
		if time.Since(lastPoll) >= dgPollInterval {
			lastPoll = time.Now()
			if isGranted() {
				f.transition(DragGuideEventGrant)
				f.notifyGranted()
				mygo.RunOnMain(f.showGranted)
				timer := time.NewTimer(dgGrantedHold)
				select {
				case <-timer.C:
				case <-ctx.Done():
				case <-f.stop:
				}
				timer.Stop()
				return true, nil
			}
		}

		pid, frontmost := dgSettingsProcess()
		switch {
		case pid != 0:
			seen, misses = true, 0
		case seen:
			if misses++; misses >= dgSettingsMissesLimit {
				return isGranted(), nil
			}
		}

		if dgDragging.Load() && !api.buttonState(dgCGEventSourceStateCombined, dgCGMouseButtonLeft) {
			mygo.RunOnMain(f.endDrag)
		}

		var frame DragGuideRect
		var hasWin bool
		if pid != 0 {
			frame, hasWin = dgSettingsFrame(api, pid)
		}
		if hasWin {
			f.transition(DragGuideEventWindowFound)
		} else {
			f.transition(DragGuideEventWindowLost)
		}

		// Before System Settings is detected, keep showing at fallback position.
		// Once detected, hide when the user switches to another app unless dragging.
		show := true
		if seen && pid != 0 {
			show = frontmost || dgDragging.Load()
		}

		if !placedOnce || frame != lastFrame || hasWin != lastHasWin || show != lastShow {
			lastFrame, lastHasWin, lastShow, placedOnce = frame, hasWin, show, true
			fr, hw, sh := frame, hasWin, show
			mygo.RunOnMain(func() {
				f.place(fr, hw, sh)
			})
		} else if show && f.shouldAnimateArrow() {
			elapsed := time.Since(f.bobStart).Seconds()
			phase := math.Mod(elapsed, dgArrowBobPeriodSec) / dgArrowBobPeriodSec
			dy := dgArrowBobAmp * 0.5 * (1 - math.Cos(2*math.Pi*phase))
			if math.Abs(dy-f.lastBobDY) > 0.05 {
				f.lastBobDY = dy
				mygo.RunOnMain(func() { f.setArrowBob(dy) })
			}
		}

		select {
		case <-ctx.Done():
			return isGranted(), ctx.Err()
		case <-f.stop:
			return isGranted(), nil
		case <-ticker.C:
		}
	}
}

func (f *dragGuideFlow) notifyGranted() {
	if f.opts.OnGranted == nil {
		return
	}
	f.grantOnce.Do(func() {
		go f.opts.OnGranted()
	})
}

func dgSettingsProcess() (pid int32, frontmost bool) {
	pool := autoreleasePool()
	defer pool()
	apps := send[objc.ID](class("NSRunningApplication"), "runningApplicationsWithBundleIdentifier:", nsString(dgSettingsBundleID))
	if apps == 0 || send[uint](apps, "count") == 0 {
		return 0, false
	}
	app := send[objc.ID](apps, "firstObject")
	pid = int32(send[int](app, "processIdentifier"))
	front := send[objc.ID](workspace(), "frontmostApplication")
	frontmost = front != 0 && int32(send[int](front, "processIdentifier")) == pid
	return pid, frontmost
}

func dgSettingsFrame(api *dragGuideNativeAPI, pid int32) (DragGuideRect, bool) {
	pool := autoreleasePool()
	defer pool()
	listPtr := api.copyWindowList(dgCGWindowListOnScreenOnly|dgCGWindowListExcludeDesktop, 0)
	if listPtr == 0 {
		return DragGuideRect{}, false
	}
	defer api.cfRelease(listPtr)

	list := objc.ID(listPtr)
	kPID := nsString("kCGWindowOwnerPID")
	kLayer := nsString("kCGWindowLayer")
	kAlpha := nsString("kCGWindowAlpha")
	kBounds := nsString("kCGWindowBounds")
	kX := nsString("X")
	kY := nsString("Y")
	kW := nsString("Width")
	kH := nsString("Height")

	n := send[uint](list, "count")
	var windows []DragGuideWindow
	for i := range n {
		w := send[objc.ID](list, "objectAtIndex:", i)
		if w == 0 {
			continue
		}
		vPID := send[objc.ID](w, "objectForKey:", kPID)
		if vPID == 0 || int32(send[int](vPID, "integerValue")) != pid {
			continue
		}
		sw := DragGuideWindow{Alpha: 1}
		if v := send[objc.ID](w, "objectForKey:", kLayer); v != 0 {
			sw.Layer = send[int](v, "integerValue")
		}
		if v := send[objc.ID](w, "objectForKey:", kAlpha); v != 0 {
			sw.Alpha = send[float64](v, "doubleValue")
		}
		b := send[objc.ID](w, "objectForKey:", kBounds)
		if b == 0 {
			continue
		}
		num := func(k objc.ID) float64 {
			if v := send[objc.ID](b, "objectForKey:", k); v != 0 {
				return send[float64](v, "doubleValue")
			}
			return 0
		}
		sw.Bounds = DragGuideRect{X: num(kX), Y: num(kY), W: num(kW), H: num(kH)}
		windows = append(windows, sw)
	}
	return mainSettingsWindow(windows)
}

func (f *dragGuideFlow) place(cgFrame DragGuideRect, hasWin, show bool) {
	if !show {
		if f.panel != 0 && f.shown {
			send[objc.ID](f.panel, "orderOut:", objc.ID(0))
			f.shown = false
		}
		return
	}
	pool := autoreleasePool()
	defer pool()

	screens := send[objc.ID](class("NSScreen"), "screens")
	n := send[uint](screens, "count")
	if n == 0 {
		return
	}
	mainScreen := send[objc.ID](screens, "objectAtIndex:", uint(0))
	mainHeight := send[dgRect](mainScreen, "frame").Size.Height

	visible := make([]DragGuideRect, 0, n)
	for i := range n {
		s := send[objc.ID](screens, "objectAtIndex:", i)
		visible = append(visible, fromDGRect(send[dgRect](s, "visibleFrame")))
	}

	var settings DragGuideRect
	var screen DragGuideRect
	if hasWin {
		settings = flipRect(cgFrame, mainHeight)
		screen = screenOf(settings, visible)
	} else {
		screen = visible[0]
	}

	w := dragGuideWidth(settings, screen, hasWin)
	if f.panel == 0 {
		f.build(w)
	}
	dgActive = f

	dark := dgIsDarkAppearance(f.views.effect)
	if dark != f.isDark {
		f.isDark = dark
		f.applyPalette()
	}

	f.updateFallbackUI(!hasWin && f.state() != DragGuideGranted)
	f.layout(w, !hasWin)

	target := dragGuideFrame(settings, hasWin, screen, f.panelH)
	send[objc.ID](f.panel, "setFrame:display:", target.dg(), true)
	send[objc.ID](f.panel, "invalidateShadow")
	if !f.shown {
		send[objc.ID](f.panel, "orderFrontRegardless")
		f.shown = true
	}
}

func (f *dragGuideFlow) build(w float64) {
	styleMask := uint(dgWindowStyleBorderless | dgWindowStyleNonactivatingPanel)
	panel := send[objc.ID](class("NSPanel"), "alloc")
	panel = send[objc.ID](panel, "initWithContentRect:styleMask:backing:defer:",
		dgRect{Size: dgSize{w, dragGuideDefaultHeight}}, styleMask, uint(dgBackingStoreBuffered), false)
	send[objc.ID](panel, "setLevel:", int(dgFloatingWindowLevel))
	send[objc.ID](panel, "setReleasedWhenClosed:", false)
	send[objc.ID](panel, "setOpaque:", false)
	send[objc.ID](panel, "setBackgroundColor:", send[objc.ID](class("NSColor"), "clearColor"))
	send[objc.ID](panel, "setHasShadow:", true)
	send[objc.ID](panel, "setHidesOnDeactivate:", false)
	send[objc.ID](panel, "setCollectionBehavior:", uint(dgCollectionCanJoinAllSpaces|dgCollectionFullScreenAuxiliary))
	send[objc.ID](panel, "setMovableByWindowBackground:", false)

	effect := send[objc.ID](send[objc.ID](class("NSVisualEffectView"), "alloc"), "initWithFrame:", dgRect{})
	send[objc.ID](effect, "setMaterial:", int(dgVisualEffectMaterialPopover))
	send[objc.ID](effect, "setBlendingMode:", int(dgVisualEffectBlendingBehindWindow))
	send[objc.ID](effect, "setState:", int(dgVisualEffectStateActive))
	mask := dgRoundedMask(dgPanelRadius)
	send[objc.ID](effect, "setMaskImage:", mask)
	send[objc.ID](mask, "release")
	send[objc.ID](panel, "setContentView:", effect)
	send[objc.ID](effect, "release")

	f.isDark = dgIsDarkAppearance(effect)

	target := send[objc.ID](send[objc.ID](class("MypelessPermGuideTarget"), "alloc"), "init")
	f.targetHeld = true

	clear := send[objc.ID](class("NSColor"), "clearColor")
	tint := dgNewBox(clear, dgPanelRadius, 0)
	send[objc.ID](effect, "addSubview:", tint)
	send[objc.ID](tint, "release")

	border := dgNewBox(clear, dgPanelRadius, 1.0)
	send[objc.ID](effect, "addSubview:", border)
	send[objc.ID](border, "release")

	backBg := dgNewBox(clear, dgBackBtnSize/2, 1.0)
	send[objc.ID](effect, "addSubview:", backBg)
	send[objc.ID](backBg, "release")

	backBtn := send[objc.ID](send[objc.ID](class("NSButton"), "alloc"), "initWithFrame:", dgRect{})
	send[objc.ID](backBtn, "setBordered:", false)
	if img := dgSymbol("chevron.left", f.opts.BackLabel); img != 0 {
		send[objc.ID](backBtn, "setImagePosition:", int(dgImageOnly))
		send[objc.ID](backBtn, "setImage:", img)
	} else {
		send[objc.ID](backBtn, "setTitle:", nsString("‹"))
	}
	if f.opts.BackLabel != "" {
		send[objc.ID](backBtn, "setAccessibilityLabel:", nsString(f.opts.BackLabel))
		send[objc.ID](backBtn, "setToolTip:", nsString(f.opts.BackLabel))
	}
	send[objc.ID](backBtn, "setTarget:", target)
	send[objc.ID](backBtn, "setAction:", dgSel("goBack:"))
	send[objc.ID](effect, "addSubview:", backBtn)
	send[objc.ID](backBtn, "release")

	arrowBg := dgNewBox(clear, dgArrowSize/2, 0)
	send[objc.ID](effect, "addSubview:", arrowBg)
	send[objc.ID](arrowBg, "release")

	arrowIcon := send[objc.ID](send[objc.ID](class("NSImageView"), "alloc"), "initWithFrame:", dgRect{})
	if img := dgSymbol("arrow.up", "Up"); img != 0 {
		send[objc.ID](arrowIcon, "setImage:", img)
		send[objc.ID](arrowIcon, "setContentTintColor:", send[objc.ID](class("NSColor"), "whiteColor"))
	}
	send[objc.ID](effect, "addSubview:", arrowIcon)
	send[objc.ID](arrowIcon, "release")

	titleLabel := send[objc.ID](class("NSTextField"), "wrappingLabelWithString:", nsString(""))
	send[objc.ID](titleLabel, "setSelectable:", false)
	send[objc.ID](effect, "addSubview:", titleLabel)

	hintLabel := send[objc.ID](class("NSTextField"), "wrappingLabelWithString:", nsString(f.opts.Hint))
	send[objc.ID](hintLabel, "setSelectable:", false)
	send[objc.ID](hintLabel, "setFont:", send[objc.ID](class("NSFont"), "systemFontOfSize:", 11.5))
	send[objc.ID](effect, "addSubview:", hintLabel)

	fallbackBtn := send[objc.ID](send[objc.ID](class("NSButton"), "alloc"), "initWithFrame:", dgRect{})
	send[objc.ID](fallbackBtn, "setBordered:", false)
	send[objc.ID](fallbackBtn, "setTitle:", nsString(f.opts.FallbackLabel))
	send[objc.ID](fallbackBtn, "setFont:", send[objc.ID](class("NSFont"), "systemFontOfSize:", 11.5))
	send[objc.ID](fallbackBtn, "setAlignment:", int(0))
	send[objc.ID](fallbackBtn, "setTarget:", target)
	send[objc.ID](fallbackBtn, "setAction:", dgSel("reopenSettings:"))
	send[objc.ID](fallbackBtn, "setHidden:", true)
	send[objc.ID](effect, "addSubview:", fallbackBtn)
	send[objc.ID](fallbackBtn, "release")

	cardBox := dgNewBox(clear, dgCardRadius, 1.0)
	send[objc.ID](effect, "addSubview:", cardBox)
	send[objc.ID](cardBox, "release")

	icon := send[objc.ID](workspace(), "iconForFile:", nsString(f.appPath))
	iconView := send[objc.ID](class("NSImageView"), "imageViewWithImage:", icon)
	send[objc.ID](effect, "addSubview:", iconView)

	nameLabel := send[objc.ID](class("NSTextField"), "labelWithString:", nsString(f.appName))
	nameLabelFont := dgSystemFont(15.0, dgNSFontWeightMedium)
	send[objc.ID](nameLabel, "setFont:", nameLabelFont)
	send[objc.ID](effect, "addSubview:", nameLabel)

	dragView := send[objc.ID](send[objc.ID](class("MypelessPermDragView"), "alloc"), "initWithFrame:", dgRect{})
	send[objc.ID](effect, "addSubview:", dragView)
	send[objc.ID](dragView, "release")

	f.panel = panel
	f.views = dragGuideViews{
		effect:      effect,
		tint:        tint,
		border:      border,
		backBtn:     backBtn,
		backBg:      backBg,
		arrowBg:     arrowBg,
		arrowIcon:   arrowIcon,
		titleLabel:  titleLabel,
		hintLabel:   hintLabel,
		fallbackBtn: fallbackBtn,
		cardBox:     cardBox,
		iconView:    iconView,
		nameLabel:   nameLabel,
		dragView:    dragView,
		target:      target,
	}

	f.applyPalette()
}

func (f *dragGuideFlow) applyPalette() {
	v := &f.views
	if f.panel == 0 {
		return
	}
	granted := f.state() == DragGuideGranted
	if f.isDark {
		send[objc.ID](v.effect, "setMaterial:", int(dgVisualEffectMaterialHUDWindow))
		send[objc.ID](v.tint, "setFillColor:", dgRGBA(28/255.0, 31/255.0, 38/255.0, 0.72))
		send[objc.ID](v.border, "setBorderColor:", dgRGBA(1, 1, 1, 0.14))
		send[objc.ID](v.backBg, "setFillColor:", dgRGBA(1, 1, 1, 0.08))
		send[objc.ID](v.backBg, "setBorderColor:", dgRGBA(1, 1, 1, 0.12))
		send[objc.ID](v.backBtn, "setContentTintColor:", dgRGBA(0.95, 0.96, 0.98, 0.90))
		send[objc.ID](v.hintLabel, "setTextColor:", dgRGBA(0.72, 0.76, 0.84, 0.88))
		send[objc.ID](v.fallbackBtn, "setContentTintColor:", dgRGBA(0.38, 0.65, 0.98, 1.0))
		send[objc.ID](v.nameLabel, "setTextColor:", dgRGBA(0.97, 0.98, 0.99, 1.0))
		if granted {
			send[objc.ID](v.arrowBg, "setFillColor:", dgRGBA(52/255.0, 211/255.0, 153/255.0, 1.0))
		} else {
			send[objc.ID](v.arrowBg, "setFillColor:", dgRGBA(59/255.0, 130/255.0, 246/255.0, 1.0))
		}
	} else {
		send[objc.ID](v.effect, "setMaterial:", int(dgVisualEffectMaterialPopover))
		send[objc.ID](v.tint, "setFillColor:", dgRGBA(248/255.0, 250/255.0, 252/255.0, 0.68))
		send[objc.ID](v.border, "setBorderColor:", dgRGBA(15/255.0, 23/255.0, 42/255.0, 0.12))
		send[objc.ID](v.backBg, "setFillColor:", dgRGBA(15/255.0, 23/255.0, 42/255.0, 0.05))
		send[objc.ID](v.backBg, "setBorderColor:", dgRGBA(15/255.0, 23/255.0, 42/255.0, 0.10))
		send[objc.ID](v.backBtn, "setContentTintColor:", dgRGBA(15/255.0, 23/255.0, 42/255.0, 0.85))
		send[objc.ID](v.hintLabel, "setTextColor:", dgRGBA(71/255.0, 85/255.0, 105/255.0, 0.92))
		send[objc.ID](v.fallbackBtn, "setContentTintColor:", dgRGBA(37/255.0, 99/255.0, 235/255.0, 1.0))
		send[objc.ID](v.nameLabel, "setTextColor:", dgRGBA(15/255.0, 23/255.0, 42/255.0, 1.0))
		if granted {
			send[objc.ID](v.arrowBg, "setFillColor:", dgRGBA(4/255.0, 120/255.0, 87/255.0, 1.0))
		} else {
			send[objc.ID](v.arrowBg, "setFillColor:", dgRGBA(37/255.0, 99/255.0, 235/255.0, 1.0))
		}
	}
	f.applyCardColors()
	f.setTitleText(f.currentTitle(), granted)
}

func (f *dragGuideFlow) currentTitle() string {
	if f.state() == DragGuideGranted && f.opts.GrantedTitle != "" {
		return f.opts.GrantedTitle
	}
	return f.opts.Title
}

func (f *dragGuideFlow) setTitleText(title string, granted bool) {
	if f.views.titleLabel == 0 {
		return
	}
	textColor := dgRGBA(15/255.0, 23/255.0, 42/255.0, 1.0)
	if f.isDark {
		textColor = dgRGBA(0.97, 0.98, 0.99, 1.0)
	}
	if granted {
		if f.isDark {
			textColor = dgRGBA(52/255.0, 211/255.0, 153/255.0, 1.0)
		} else {
			textColor = dgRGBA(4/255.0, 120/255.0, 87/255.0, 1.0)
		}
	}
	regular := dgSystemFont(13.5, dgNSFontWeightMedium)
	bold := dgSystemFont(13.5, dgNSFontWeightBold)
	if granted {
		regular = dgSystemFont(14.0, dgNSFontWeightSemibold)
		bold = regular
	}
	attrs := send[objc.ID](class("NSMutableDictionary"), "dictionary")
	send[objc.ID](attrs, "setObject:forKey:", regular, nsString("NSFont"))
	send[objc.ID](attrs, "setObject:forKey:", textColor, nsString("NSColor"))
	mut := send[objc.ID](send[objc.ID](class("NSMutableAttributedString"), "alloc"), "initWithString:attributes:", nsString(title), attrs)
	if !granted {
		titleUTF16 := utf16.Encode([]rune(title))
		for _, term := range f.opts.HighlightTerms {
			term = strings.TrimSpace(term)
			if term == "" {
				continue
			}
			termUTF16 := utf16.Encode([]rune(term))
			for idx := 0; idx <= len(titleUTF16)-len(termUTF16); idx++ {
				matched := true
				for j := range termUTF16 {
					if titleUTF16[idx+j] != termUTF16[j] {
						matched = false
						break
					}
				}
				if matched {
					bAttrs := send[objc.ID](class("NSMutableDictionary"), "dictionary")
					send[objc.ID](bAttrs, "setObject:forKey:", bold, nsString("NSFont"))
					send[objc.ID](bAttrs, "setObject:forKey:", textColor, nsString("NSColor"))
					send[objc.ID](mut, "addAttributes:range:", bAttrs, dgRange{Location: uint(idx), Length: uint(len(termUTF16))})
					idx += len(termUTF16) - 1
				}
			}
		}
	}
	send[objc.ID](f.views.titleLabel, "setAttributedStringValue:", mut)
	send[objc.ID](mut, "release")
}

func (f *dragGuideFlow) applyCardColors() {
	v := &f.views
	if v.cardBox == 0 {
		return
	}
	if f.isDark {
		if f.hovered {
			send[objc.ID](v.cardBox, "setFillColor:", dgRGBA(1, 1, 1, 0.16))
			send[objc.ID](v.cardBox, "setBorderColor:", dgRGBA(1, 1, 1, 0.30))
		} else {
			send[objc.ID](v.cardBox, "setFillColor:", dgRGBA(1, 1, 1, 0.09))
			send[objc.ID](v.cardBox, "setBorderColor:", dgRGBA(1, 1, 1, 0.16))
		}
	} else {
		if f.hovered {
			send[objc.ID](v.cardBox, "setFillColor:", dgRGBA(1, 1, 1, 0.94))
			send[objc.ID](v.cardBox, "setBorderColor:", dgRGBA(15/255.0, 23/255.0, 42/255.0, 0.22))
		} else {
			send[objc.ID](v.cardBox, "setFillColor:", dgRGBA(1, 1, 1, 0.72))
			send[objc.ID](v.cardBox, "setBorderColor:", dgRGBA(15/255.0, 23/255.0, 42/255.0, 0.12))
		}
	}
}

func (f *dragGuideFlow) setHovered(hovered bool) {
	if f.hovered == hovered || f.panel == 0 {
		return
	}
	f.hovered = hovered
	f.applyCardColors()
	dy := 0.0
	if hovered {
		dy = dgHoverLift
	}
	if f.views.cardBox != 0 {
		r := f.cardBase
		r.Y += dy
		send[objc.ID](f.views.cardBox, "setFrame:", r.dg())
	}
	if f.views.iconView != 0 {
		r := f.iconBase
		r.Y += dy
		send[objc.ID](f.views.iconView, "setFrame:", r.dg())
	}
	if f.views.nameLabel != 0 {
		r := f.nameBase
		r.Y += dy
		send[objc.ID](f.views.nameLabel, "setFrame:", r.dg())
	}
}

func (f *dragGuideFlow) updateFallbackUI(showFallback bool) {
	v := &f.views
	if v.hintLabel == 0 || v.fallbackBtn == 0 {
		return
	}
	granted := f.state() == DragGuideGranted
	if granted {
		send[objc.ID](v.hintLabel, "setHidden:", true)
		send[objc.ID](v.fallbackBtn, "setHidden:", true)
		return
	}
	if showFallback && f.opts.FallbackLabel != "" {
		send[objc.ID](v.hintLabel, "setHidden:", true)
		send[objc.ID](v.fallbackBtn, "setHidden:", false)
	} else {
		send[objc.ID](v.fallbackBtn, "setHidden:", true)
		send[objc.ID](v.hintLabel, "setHidden:", strings.TrimSpace(f.opts.Hint) == "")
	}
}

func (f *dragGuideFlow) layout(w float64, showFallback bool) {
	v := &f.views
	const (
		pad      = dgNSWindowContentViewPadding
		leftGap  = 10.0
		arrowGap = 8.0
		rowGap   = 8.0
	)
	contentX := pad + dgBackBtnSize + leftGap
	contentW := math.Max(120, w-contentX-pad)
	textX := contentX + dgArrowSize + arrowGap
	textW := math.Max(100, w-textX-pad)

	send[objc.ID](v.titleLabel, "setPreferredMaxLayoutWidth:", textW)
	f.titleH = math.Max(20, math.Ceil(send[dgSize](v.titleLabel, "fittingSize").Height))

	subView := v.hintLabel
	subText := f.opts.Hint
	if showFallback && f.opts.FallbackLabel != "" {
		subView = v.fallbackBtn
		subText = f.opts.FallbackLabel
	}
	f.hintH = 0
	if strings.TrimSpace(subText) != "" && f.state() != DragGuideGranted {
		if subView == v.hintLabel {
			send[objc.ID](v.hintLabel, "setPreferredMaxLayoutWidth:", textW)
			f.hintH = math.Max(15, math.Ceil(send[dgSize](v.hintLabel, "fittingSize").Height))
		} else {
			f.hintH = 17
		}
	}

	topBlockH := f.titleH
	if f.hintH > 0 {
		topBlockH += 2 + f.hintH
	}
	if topBlockH < dgArrowSize {
		topBlockH = dgArrowSize
	}

	h := pad + dgCardHeight + rowGap + topBlockH + pad
	if h < dragGuideDefaultHeight {
		h = dragGuideDefaultHeight
	}
	f.panelH = h

	setFrame := func(view objc.ID, r DragGuideRect) {
		if view != 0 {
			send[objc.ID](view, "setFrame:", r.dg())
		}
	}

	setFrame(v.tint, DragGuideRect{X: 0, Y: 0, W: w, H: h})
	setFrame(v.border, DragGuideRect{X: 0, Y: 0, W: w, H: h})

	card := DragGuideRect{X: contentX, Y: pad, W: contentW, H: dgCardHeight}
	f.cardBase = card
	f.iconBase = DragGuideRect{X: card.X + 10, Y: card.Y + (dgCardHeight-dgIconSize)/2, W: dgIconSize, H: dgIconSize}
	f.nameBase = DragGuideRect{X: card.X + 10 + dgIconSize + 10, Y: card.Y + (dgCardHeight-22)/2, W: math.Max(60, card.W-dgIconSize-30), H: 22}

	dy := 0.0
	if f.hovered {
		dy = dgHoverLift
	}
	setFrame(v.cardBox, DragGuideRect{X: card.X, Y: card.Y + dy, W: card.W, H: card.H})
	setFrame(v.iconView, DragGuideRect{X: f.iconBase.X, Y: f.iconBase.Y + dy, W: f.iconBase.W, H: f.iconBase.H})
	setFrame(v.nameLabel, DragGuideRect{X: f.nameBase.X, Y: f.nameBase.Y + dy, W: f.nameBase.W, H: f.nameBase.H})
	setFrame(v.dragView, card)

	backRect := DragGuideRect{X: pad, Y: card.Y + (dgCardHeight-dgBackBtnSize)/2, W: dgBackBtnSize, H: dgBackBtnSize}
	setFrame(v.backBg, backRect)
	setFrame(v.backBtn, backRect)

	topAreaY := card.Y + dgCardHeight + rowGap
	topAreaH := h - pad - topAreaY
	titleY := topAreaY + (topAreaH-f.titleH)/2
	if f.hintH > 0 {
		titleY = topAreaY + topAreaH - f.titleH
		hintY := titleY - 2 - f.hintH
		setFrame(v.hintLabel, DragGuideRect{X: textX, Y: hintY, W: textW, H: f.hintH})
		setFrame(v.fallbackBtn, DragGuideRect{X: textX, Y: hintY, W: textW, H: f.hintH})
	}
	setFrame(v.titleLabel, DragGuideRect{X: textX, Y: titleY, W: textW, H: f.titleH})

	arrowY := titleY + (f.titleH-dgArrowSize)/2
	if arrowY < topAreaY {
		arrowY = topAreaY
	}
	f.arrowBase = dgPoint{X: contentX, Y: arrowY}
	f.setArrowBob(f.lastBobDY)

	send[objc.ID](f.panel, "invalidateCursorRectsForView:", v.dragView)
}

func (f *dragGuideFlow) setArrowBob(dy float64) {
	if f.views.arrowBg == 0 {
		return
	}
	if !f.shouldAnimateArrow() {
		dy = 0
	}
	ax, ay := f.arrowBase.X, f.arrowBase.Y+dy
	send[objc.ID](f.views.arrowBg, "setFrame:", dgRect{dgPoint{ax, ay}, dgSize{dgArrowSize, dgArrowSize}})
	if f.views.arrowIcon != 0 {
		const iconInset = 5.0
		send[objc.ID](f.views.arrowIcon, "setFrame:", dgRect{
			dgPoint{ax + iconInset, ay + iconInset},
			dgSize{dgArrowSize - 2*iconInset, dgArrowSize - 2*iconInset},
		})
	}
}

func (f *dragGuideFlow) snapArrowToBase() {
	f.lastBobDY = 0
	f.setArrowBob(0)
}

func (f *dragGuideFlow) showGranted() {
	if f.panel == 0 {
		return
	}
	pool := autoreleasePool()
	defer pool()
	dgDragging.Store(false)
	f.setHovered(false)
	f.snapArrowToBase()
	send[objc.ID](f.panel, "setIgnoresMouseEvents:", true)
	send[objc.ID](f.panel, "setAlphaValue:", 1.0)
	if f.views.arrowIcon != 0 {
		if img := dgSymbol("checkmark", "Allowed"); img != 0 {
			send[objc.ID](f.views.arrowIcon, "setImage:", img)
			send[objc.ID](f.views.arrowIcon, "setContentTintColor:", send[objc.ID](class("NSColor"), "whiteColor"))
		}
	}
	f.applyPalette()
	send[objc.ID](f.views.hintLabel, "setHidden:", true)
	send[objc.ID](f.views.fallbackBtn, "setHidden:", true)
	if f.views.cardBox != 0 {
		send[objc.ID](f.views.cardBox, "setAlphaValue:", 0.35)
	}
	if f.views.iconView != 0 {
		send[objc.ID](f.views.iconView, "setAlphaValue:", 0.35)
	}
	if f.views.nameLabel != 0 {
		send[objc.ID](f.views.nameLabel, "setAlphaValue:", 0.35)
	}
	f.layout(send[dgRect](f.panel, "frame").Size.Width, false)
	if !f.shown {
		send[objc.ID](f.panel, "orderFrontRegardless")
		f.shown = true
	}
}

func (f *dragGuideFlow) destroy() {
	pool := autoreleasePool()
	defer pool()
	if dgActive == f {
		dgActive = nil
		dgDragging.Store(false)
	}
	if f.views.dragView != 0 && f.views.trackingArea != 0 {
		send[objc.ID](f.views.dragView, "removeTrackingArea:", f.views.trackingArea)
		send[objc.ID](f.views.trackingArea, "release")
		f.views.trackingArea = 0
	}
	if f.views.backBtn != 0 {
		send[objc.ID](f.views.backBtn, "setTarget:", objc.ID(0))
	}
	if f.views.fallbackBtn != 0 {
		send[objc.ID](f.views.fallbackBtn, "setTarget:", objc.ID(0))
	}
	if f.targetHeld && f.views.target != 0 {
		send[objc.ID](f.views.target, "release")
		f.views.target = 0
		f.targetHeld = false
	}
	if f.panel != 0 {
		send[objc.ID](f.panel, "orderOut:", objc.ID(0))
		send[objc.ID](f.panel, "close")
		send[objc.ID](f.panel, "release")
		f.panel = 0
	}
	f.views = dragGuideViews{}
	f.shown = false
}

func dgIsDarkAppearance(view objc.ID) bool {
	var appearance objc.ID
	if view != 0 {
		appearance = send[objc.ID](view, "effectiveAppearance")
	}
	if appearance == 0 {
		if app := send[objc.ID](class("NSApplication"), "sharedApplication"); app != 0 {
			appearance = send[objc.ID](app, "effectiveAppearance")
		}
	}
	if appearance == 0 {
		return false
	}
	names := send[objc.ID](class("NSMutableArray"), "array")
	send[objc.ID](names, "addObject:", nsString("NSAppearanceNameAqua"))
	send[objc.ID](names, "addObject:", nsString("NSAppearanceNameDarkAqua"))
	match := send[objc.ID](appearance, "bestMatchFromAppearancesWithNames:", names)
	return match != 0 && goString(match) == "NSAppearanceNameDarkAqua"
}

func dgRGBA(r, g, b, a float64) objc.ID {
	return send[objc.ID](class("NSColor"), "colorWithRed:green:blue:alpha:", r, g, b, a)
}

func dgSystemFont(size, weight float64) objc.ID {
	return send[objc.ID](class("NSFont"), "systemFontOfSize:weight:", size, weight)
}

func dgNewBox(fill objc.ID, radius, borderWidth float64) objc.ID {
	box := send[objc.ID](send[objc.ID](class("NSBox"), "alloc"), "initWithFrame:", dgRect{})
	send[objc.ID](box, "setBoxType:", int(dgBoxCustom))
	send[objc.ID](box, "setTitlePosition:", int(dgNoTitle))
	send[objc.ID](box, "setBorderWidth:", borderWidth)
	send[objc.ID](box, "setCornerRadius:", radius)
	send[objc.ID](box, "setBorderColor:", send[objc.ID](class("NSColor"), "clearColor"))
	send[objc.ID](box, "setFillColor:", fill)
	return box
}

func dgRoundedMask(radius float64) objc.ID {
	side := 2*radius + 1
	img := send[objc.ID](send[objc.ID](class("NSImage"), "alloc"), "initWithSize:", dgSize{side, side})
	send[objc.ID](img, "lockFocus")
	send[objc.ID](send[objc.ID](class("NSColor"), "blackColor"), "set")
	path := send[objc.ID](class("NSBezierPath"), "bezierPathWithRoundedRect:xRadius:yRadius:", dgRect{Size: dgSize{side, side}}, radius, radius)
	send[objc.ID](path, "fill")
	send[objc.ID](img, "unlockFocus")
	send[objc.ID](img, "setCapInsets:", dgEdgeInsets{radius, radius, radius, radius})
	send[objc.ID](img, "setResizingMode:", int(dgImageStretch))
	return img
}

func dgSymbol(name, description string) objc.ID {
	imgClass := class("NSImage")
	sel := dgSel("imageWithSystemSymbolName:accessibilityDescription:")
	if !send[bool](imgClass, "respondsToSelector:", sel) {
		return 0
	}
	return send[objc.ID](imgClass, "imageWithSystemSymbolName:accessibilityDescription:", nsString(name), nsString(description))
}
