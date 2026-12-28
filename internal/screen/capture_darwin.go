package screen

import (
	"context"
	"errors"
	"fmt"
	"log"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
	"github.com/ybbapp/mypeless/internal/domain"
)

type cgRect struct{ X, Y, Width, Height float64 }
type cgPoint struct{ X, Y float64 }

var graphics struct {
	preflight, request func() bool
	main               func() uint32
	displays           func(uint32, *uint32, *uint32) int32
	event              func(uintptr) uintptr
	location           func(uintptr) cgPoint
	bounds             func(uint32) cgRect
	copyMode           func(uint32) uintptr
	modePixelW         func(uintptr) uintptr
	modePixelH         func(uintptr) uintptr
	modeRefresh        func(uintptr) float64
	releaseMode        func(uintptr)
}

var loadGraphics = sync.OnceValue(func() error {
	handle, err := framework("CoreGraphics")
	if err != nil {
		return err
	}
	purego.RegisterLibFunc(&graphics.preflight, handle, "CGPreflightScreenCaptureAccess")
	purego.RegisterLibFunc(&graphics.request, handle, "CGRequestScreenCaptureAccess")
	purego.RegisterLibFunc(&graphics.main, handle, "CGMainDisplayID")
	purego.RegisterLibFunc(&graphics.displays, handle, "CGGetActiveDisplayList")
	purego.RegisterLibFunc(&graphics.event, handle, "CGEventCreate")
	purego.RegisterLibFunc(&graphics.location, handle, "CGEventGetLocation")
	purego.RegisterLibFunc(&graphics.bounds, handle, "CGDisplayBounds")
	purego.RegisterLibFunc(&graphics.copyMode, handle, "CGDisplayCopyDisplayMode")
	purego.RegisterLibFunc(&graphics.modePixelW, handle, "CGDisplayModeGetPixelWidth")
	purego.RegisterLibFunc(&graphics.modePixelH, handle, "CGDisplayModeGetPixelHeight")
	purego.RegisterLibFunc(&graphics.modeRefresh, handle, "CGDisplayModeGetRefreshRate")
	purego.RegisterLibFunc(&graphics.releaseMode, handle, "CGDisplayModeRelease")
	return nil
})

func displayPixelSize(displayID uint32, fallbackW, fallbackH int) (int, int) {
	if graphics.copyMode != nil {
		if mode := graphics.copyMode(displayID); mode != 0 {
			defer graphics.releaseMode(mode)
			pw, ph := int(graphics.modePixelW(mode)), int(graphics.modePixelH(mode))
			if pw > 0 && ph > 0 {
				return pw, ph
			}
		}
	}
	return fallbackW, fallbackH
}

func displayRefreshHz(displayID uint32) int {
	if graphics.copyMode != nil && graphics.modeRefresh != nil {
		if mode := graphics.copyMode(displayID); mode != 0 {
			defer graphics.releaseMode(mode)
			hz := int(graphics.modeRefresh(mode) + 0.5)
			if hz >= 30 && hz <= 240 {
				return hz
			}
		}
	}
	return 60
}

var captureAPI struct {
	queue                 func(string, uintptr) uintptr
	release               func(uintptr)
	attachments           func(uintptr, bool) objc.ID
	ready                 func(uintptr) bool
	width, height         func(uintptr) int
	createPixel           func(uintptr, int, int, uint32, uintptr, *uintptr) int32
	createTransfer        func(uintptr, *uintptr) int32
	transfer              func(uintptr, uintptr, uintptr) int32
	frameStatus, delegate objc.ID
}
var outputs sync.Map

var loadCapture = sync.OnceValue(func() error {
	if err := loadVideo(); err != nil {
		return err
	}
	handle, err := framework("ScreenCaptureKit")
	if err != nil {
		return err
	}
	captureAPI.frameStatus, err = constant(handle, "SCStreamFrameInfoStatus")
	if err != nil {
		return err
	}
	purego.RegisterLibFunc(&captureAPI.queue, purego.RTLD_DEFAULT, "dispatch_queue_create")
	purego.RegisterLibFunc(&captureAPI.release, purego.RTLD_DEFAULT, "dispatch_release")
	purego.RegisterLibFunc(&captureAPI.attachments, purego.RTLD_DEFAULT, "CMSampleBufferGetSampleAttachmentsArray")
	purego.RegisterLibFunc(&captureAPI.ready, purego.RTLD_DEFAULT, "CMSampleBufferDataIsReady")
	purego.RegisterLibFunc(&captureAPI.width, purego.RTLD_DEFAULT, "CVPixelBufferGetWidth")
	purego.RegisterLibFunc(&captureAPI.height, purego.RTLD_DEFAULT, "CVPixelBufferGetHeight")
	purego.RegisterLibFunc(&captureAPI.createPixel, purego.RTLD_DEFAULT, "CVPixelBufferCreate")
	purego.RegisterLibFunc(&captureAPI.createTransfer, purego.RTLD_DEFAULT, "VTPixelTransferSessionCreate")
	purego.RegisterLibFunc(&captureAPI.transfer, purego.RTLD_DEFAULT, "VTPixelTransferSessionTransferImage")
	delegate, err := objc.RegisterClass("MypelessScreenOutput", objc.GetClass("NSObject"), []*objc.Protocol{objc.GetProtocol("SCStreamOutput"), objc.GetProtocol("SCStreamDelegate")}, nil, []objc.MethodDef{
		{Cmd: objc.RegisterName("stream:didOutputSampleBuffer:ofType:"), Fn: screenFrame},
		{Cmd: objc.RegisterName("stream:didStopWithError:"), Fn: func(self objc.ID, _ objc.SEL, stream, failure objc.ID) {
			detail := nsErrorDetail(failure)
			if detail != "" {
				log.Printf("screen: stream didStopWithError: %s", detail)
			} else {
				log.Printf("screen: stream didStopWithError: (nil NSError)")
			}
			if value, ok := outputs.Load(self); ok {
				err := errCapture
				if detail != "" {
					err = fmt.Errorf("%w: %s", errCapture, detail)
				}
				value.(*capture).fail(err)
			}
		}},
	})
	captureAPI.delegate = objc.ID(delegate)
	return err
})

var errCapture = errors.New("screen: capture unavailable")

func nsErrorDetail(failure objc.ID) string {
	if failure == 0 {
		return ""
	}
	domain := goString(send[objc.ID](failure, "domain"))
	code := send[int](failure, "code")
	desc := goString(send[objc.ID](failure, "localizedDescription"))
	return fmt.Sprintf("domain=%q code=%d desc=%q", domain, code, desc)
}

type streamer struct {
	mu               sync.Mutex
	current          *capture
	initial          zoomCamera
	initialMaxEdge   int
	initialManual    bool
	disabledDisplays map[uint32]domain.ScreenDisplay
	wakeLimiter      wakeRateLimiter
	activityMu       sync.Mutex
	activityID       uint32
	sleepAssertion   displaySleepAssertion
	stopWake         func()
	cursorSep        atomic.Bool
	onCursor         atomic.Pointer[func(domain.ScreenCursorState)]
	pendingBWE       atomic.Int64
	bweQueued        atomic.Bool
	clientCapsSet    bool
	clientZeroCopy   bool
	clientRefreshHz  int
	clientHEVCMain10 bool
}

type capture struct {
	frames                sync.Mutex
	closed                bool
	owner                 *streamer
	stream, delegate      objc.ID
	queue                 uintptr
	width, height         int
	capW, capH            int
	policy                adaptive
	status                domain.ScreenStreamStatus
	videoProfile          HEVCProfile
	hevcMain10Unsupported bool
	encoder               *encoder
	pixel            uintptr // last ready-to-encode buffer (outW x outH)
	rawPixel         uintptr // last captured source buffer (capW x capH)
	lens             *lensCompositor
	lastLens         *domain.ScreenCursorLens // lens coordinates of the last rendered video frame
	lastFrame        time.Time
	lastContentAt    time.Time
	lastEncodedAt    time.Time
	settleStep       int
	pending          atomic.Bool
	onSample         func(domain.ScreenSample)
	onStatus         func(domain.ScreenStreamStatus)
	cancel           func() bool
	started          bool
	camera           zoomCamera
	origin           cgPoint
	displayID        uint32
	tracker          displayTracker
	done             chan struct{}
}

func NewStreamer() domain.ScreenStreamer  { return &streamer{} }
func (*streamer) HasPermission() bool     { return loadGraphics() == nil && graphics.preflight() }
func (*streamer) RequestPermission() bool { return loadGraphics() == nil && graphics.request() }

func release(object objc.ID) { send[objc.ID](object, "release") }

func activeDisplays() []displayInfo {
	var ids [64]uint32
	var count uint32
	if graphics.displays == nil || graphics.displays(uint32(len(ids)), &ids[0], &count) != 0 || count == 0 {
		main := graphics.main()
		b := graphics.bounds(main)
		return []displayInfo{{ID: main, Bounds: rect(b)}}
	}
	out := make([]displayInfo, 0, count)
	for _, id := range ids[:count] {
		b := graphics.bounds(id)
		if b.Width > 0 && b.Height > 0 {
			out = append(out, displayInfo{ID: id, Bounds: rect(b)})
		}
	}
	return out
}

func globalCursorPosition() (cgPoint, bool) {
	if graphics.event == nil {
		return cgPoint{}, false
	}
	event := graphics.event(0)
	if event == 0 {
		return cgPoint{}, false
	}
	pos := graphics.location(event)
	vt.release(event)
	return pos, true
}

func shareableDisplay(ctx context.Context, targetID uint32) (objc.ID, error) {
	type shareableResult struct {
		display objc.ID
		err     error
	}
	result := make(chan shareableResult, 1)
	done := make(chan struct{})
	defer close(done)
	main := graphics.main()
	block := objc.NewBlock(func(_ objc.Block, content, failure objc.ID) {
		if failure != 0 {
			detail := nsErrorDetail(failure)
			log.Printf("screen: SCShareableContent error (target=%d main=%d): %s", targetID, main, detail)
			select {
			case result <- shareableResult{err: fmt.Errorf("%w: %s", errCapture, detail)}:
			case <-done:
			}
			return
		}
		var display, fallback objc.ID
		if content != 0 {
			displays := send[objc.ID](content, "displays")
			for index := range send[int](displays, "count") {
				item := send[objc.ID](displays, "objectAtIndex:", index)
				id := send[uint32](item, "displayID")
				if targetID != 0 && id == targetID {
					display = send[objc.ID](item, "retain")
					break
				}
				if id == main && fallback == 0 {
					fallback = item
				}
			}
			if display == 0 && fallback != 0 {
				display = send[objc.ID](fallback, "retain")
			}
		}
		var err error
		if display == 0 {
			err = fmt.Errorf("%w: no shareable display found (target=%d main=%d)", errCapture, targetID, main)
		}
		select {
		case result <- shareableResult{display: display, err: err}:
		case <-done:
			if display != 0 {
				release(display)
			}
		}
	})
	defer block.Release()
	send[objc.ID](class("SCShareableContent"), "getShareableContentExcludingDesktopWindows:onScreenWindowsOnly:completionHandler:", false, true, block)
	select {
	case res := <-result:
		if res.err != nil {
			return 0, res.err
		}
		if res.display == 0 {
			return 0, errCapture
		}
		return res.display, nil
	case <-ctx.Done():
		return 0, ctx.Err()
	}
}

func configureStream(status domain.ScreenStreamStatus, capW, capH int, showsCursor bool) objc.ID {
	config := send[objc.ID](class("SCStreamConfiguration"), "new")
	send[objc.ID](config, "setWidth:", capW)
	send[objc.ID](config, "setHeight:", capH)
	send[objc.ID](config, "setScalesToFit:", true)
	send[objc.ID](config, "setPixelFormat:", uint32(0x34323076))
	send[objc.ID](config, "setShowsCursor:", showsCursor)
	send[objc.ID](config, "setQueueDepth:", 3)
	send[objc.ID](config, "setMinimumFrameInterval:", cmTime{Value: 1, Scale: int32(status.FPS), Flags: 1})
	return config
}

func (run *capture) command(ctx context.Context, selector string, args ...any) error {
	result := make(chan error, 1)
	block := objc.NewBlock(func(_ objc.Block, failure objc.ID) {
		if failure != 0 {
			detail := nsErrorDetail(failure)
			log.Printf("screen: %s error: %s", selector, detail)
			result <- fmt.Errorf("%w: %s", errCapture, detail)
		} else {
			result <- nil
		}
	})
	defer block.Release()
	send[objc.ID](run.stream, selector, append(args, block)...)
	select {
	case err := <-result:
		return err
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(3 * time.Second):
		return context.DeadlineExceeded
	}
}

func (service *streamer) Start(ctx context.Context, codec domain.ScreenCodec, onSample func(domain.ScreenSample), onStatus func(domain.ScreenStreamStatus)) error {
	return service.StartWithLevel(ctx, codec, 40, onSample, onStatus)
}

func initialHEVCProfile(codec domain.ScreenCodec, clientMain10 bool) HEVCProfile {
	if codec == domain.ScreenCodecHEVC && clientMain10 {
		return HEVCMain10
	}
	return HEVCMain8
}

func applyStatsUpdate(run *capture, stats domain.ScreenClientStats, now time.Time, switchProfile func(HEVCProfile) (switched bool, unsupported bool)) (bool, adaptiveAction) {
	if run.status.Codec == domain.ScreenCodecHEVC && !run.hevcMain10Unsupported {
		want := chooseProfile(stats, false, stats.HEVCMain10)
		if want == H264Fallback {
			want = HEVCMain8
		}
		if want != run.videoProfile {
			switched, unsupported := switchProfile(want)
			if unsupported && want == HEVCMain10 {
				run.hevcMain10Unsupported = true
			}
			if switched {
				run.policy.resetGrace(now)
				return true, adaptiveNone
			}
		}
	}
	return false, run.policy.step(now, stats)
}

func (service *streamer) StartWithLevel(ctx context.Context, codec domain.ScreenCodec, level int, onSample func(domain.ScreenSample), onStatus func(domain.ScreenStreamStatus)) error {
	service.mu.Lock()
	defer service.mu.Unlock()
	if service.current != nil {
		return domain.ErrBusy
	}
	service.pendingBWE.Store(0)
	camera := service.initial
	service.initial = zoomCamera{}
	maxEdge := service.initialMaxEdge
	manualQuality := service.initialManual
	service.initialMaxEdge = 0
	service.initialManual = false
	if codec != domain.ScreenCodecHEVC && codec != domain.ScreenCodecH264 || onSample == nil || onStatus == nil {
		return errCapture
	}
	if !service.HasPermission() {
		return domain.ErrPermissionRequired
	}
	if err := loadCapture(); err != nil {
		log.Printf("screen: loadCapture failed: %v", err)
		return err
	}
	defer autoreleasePool()()
	timeout, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	resolveTargetDisplay := func() uint32 {
		id := graphics.main()
		if pos, ok := globalCursorPosition(); ok {
			if active, found := displayForCursor(activeDisplays(), pos.X, pos.Y, id); found {
				id = active.ID
			}
		}
		return id
	}
	initialDisplayID := resolveTargetDisplay()
	display, err := waitForDisplay(
		timeout,
		defaultDisplayWakeWaitBudget,
		defaultDisplayWakePoll,
		isAnyDisplayAsleep,
		service.wakeDisplayForce,
		func(fetchCtx context.Context) (objc.ID, error) {
			initialDisplayID = resolveTargetDisplay()
			return shareableDisplay(fetchCtx, initialDisplayID)
		},
		func(id objc.ID) bool { return id == 0 },
	)
	if err != nil {
		log.Printf("screen: shareableDisplay(id=%d) failed: %v", initialDisplayID, err)
		return err
	}
	defer release(display)
	activeID := send[uint32](display, "displayID")
	physW, physH := displayPixelSize(activeID, send[int](display, "width"), send[int](display, "height"))
	initialProfile := initialHEVCProfile(codec, service.clientHEVCMain10)
	run := &capture{owner: service, displayID: activeID, width: physW, height: physH, policy: newAdaptive(), onSample: onSample, onStatus: onStatus, settleStep: len(postStopSettleDelays), videoProfile: initialProfile}
	run.policy.setDisplayHz(displayRefreshHz(activeID))
	if service.clientCapsSet {
		run.policy.setClientVideoCaps(service.clientZeroCopy, service.clientRefreshHz)
	}
	run.policy.resetGrace(time.Now())
	run.tracker.Reset(activeID)
	if codec == domain.ScreenCodecH264 {
		run.policy.limitH264(level)
	}
	if maxEdge > 0 {
		run.policy.applyMaxEdgeWithMode(maxEdge, manualQuality)
	}
	run.onSample = func(sample domain.ScreenSample) {
		onSample(sample)
		run.policy.sent.record(time.Now())
	}
	run.status = run.policy.status(codec, run.width, run.height)
	bounds := graphics.bounds(activeID)
	run.origin = cgPoint{bounds.X, bounds.Y}
	camera.width, camera.height = bounds.Width, bounds.Height
	if camera.zoom == 0 {
		camera.setZoom(1, false)
	}
	run.camera = camera
	run.status.Zoom, run.status.FollowCursor = camera.zoom, camera.follow
	run.status.CursorSep = service.cursorSep.Load()
	run.status.Displays = service.listDisplaysLocked(activeID)
	run.capW, run.capH = captureSize(run.width, run.height, run.status.Width, run.status.Height, camera.cropped())
	run.encoder, err = newEncoderWithFallback(run.status, run.onSample, run.fail, run.videoProfile)
	if err != nil {
		log.Printf("screen: newEncoderWithFallback(codec=%s profile=%s size=%dx%d fps=%d tier=%d) failed: %v", run.status.Codec, run.videoProfile, run.status.Width, run.status.Height, run.status.FPS, run.status.Tier, err)
		return err
	}
	run.videoProfile = run.encoder.profileToHEVC()
	if initialProfile == HEVCMain10 && run.videoProfile != HEVCMain10 {
		run.hevcMain10Unsupported = true
	}
	log.Printf("screen: start display=%d codec=%s profile=%s size=%dx%d fps=%d tier=%d cap=%dx%d", activeID, run.status.Codec, run.videoProfile, run.status.Width, run.status.Height, run.status.FPS, run.status.Tier, run.capW, run.capH)
	run.encoder.setIdle(run.encoderIdle)
	defer func() {
		if service.current != run {
			_ = run.close()
		}
	}()
	filter := send[objc.ID](send[objc.ID](class("SCContentFilter"), "alloc"), "initWithDisplay:excludingWindows:", display, send[objc.ID](class("NSArray"), "array"))
	defer release(filter)
	config := configureStream(run.status, run.capW, run.capH, !run.status.CursorSep)
	defer release(config)
	run.delegate = send[objc.ID](captureAPI.delegate, "new")
	run.queue = captureAPI.queue("app.mypeless.screen", 0)
	run.stream = send[objc.ID](send[objc.ID](class("SCStream"), "alloc"), "initWithFilter:configuration:delegate:", filter, config, run.delegate)
	if run.stream == 0 || run.queue == 0 || !send[bool](run.stream, "addStreamOutput:type:sampleHandlerQueue:error:", run.delegate, 0, run.queue, uintptr(0)) {
		log.Printf("screen: SCStream setup failed (stream=%v queue=%v)", run.stream != 0, run.queue != 0)
		return errCapture
	}
	outputs.Store(run.delegate, run)
	run.started = true
	if err := run.command(timeout, "startCaptureWithCompletionHandler:"); err != nil {
		log.Printf("screen: startCaptureWithCompletionHandler failed (display=%d): %v", activeID, err)
		return err
	}
	service.current = run
	service.acquireSleepAssertionLocked()
	service.ensureWakeObserverLocked()
	run.done = make(chan struct{})
	go run.watchDisplay()
	go run.watchCursor()
	go run.settleZoom()
	run.cancel = context.AfterFunc(ctx, func() { service.stop(run) })
	onStatus(run.status)
	return nil
}

// After desktop motion stops, ScreenCaptureKit emits no more frames, leaving
// the viewer on a motion-quantized P-frame. Re-encoding 2 lightweight static
// refinement frames (without mutating VideoToolbox session properties!) lets
// the encoder spend its full residual budget to sharpen text/UI cleanly.
var postStopSettleDelays = [...]time.Duration{
	60 * time.Millisecond,
	150 * time.Millisecond,
}

func (run *capture) settleZoom() {
	ticker := time.NewTicker(16 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-run.done:
			return
		case now := <-ticker.C:
			if !run.frames.TryLock() {
				continue
			}
			if run.closed || run.rawPixel == 0 {
				run.frames.Unlock()
				continue
			}
			// 1. Zoom lens centering settle.
			if run.camera.cropped() && run.camera.follow {
				if run.lastFrame.IsZero() || now.Sub(run.lastFrame) >= 15*time.Millisecond {
					cursor := run.cursorPosition()
					if run.camera.needsSettle(cursor.X, cursor.Y, run.status.Width, run.status.Height) {
						func() {
							defer autoreleasePool()()
							run.processFrameLocked(run.rawPixel, now)
						}()
						run.frames.Unlock()
						continue
					}
				}
			}
			// 2. Post-stop sharpness settle: sharpen static desktop text cleanly
			// without mutating VideoToolbox properties (zero scroll-resume stall).
			if run.settleStep < len(postStopSettleDelays) && !run.lastContentAt.IsZero() &&
				now.Sub(run.lastContentAt) >= postStopSettleDelays[run.settleStep] &&
				run.encoder != nil && !run.encoder.saturated() {
				run.settleStep++
				func() {
					defer autoreleasePool()()
					run.processFrameLocked(run.rawPixel, now)
				}()
				run.frames.Unlock()
				continue
			}
			// 3. Static lock-screen keepalive: ScreenCaptureKit emits only
			// SCFrameStatusIdle when nothing changes. Re-submit the cached
			// pixel buffer every ~2s (tiny P-frame, negligible CPU/bandwidth)
			// so idle lock-screen views never appear stalled or drop.
			if run.pixel != 0 && run.encoder != nil && !run.encoder.saturated() &&
				shouldSendStaticKeepalive(run.lastEncodedAt, now, defaultStaticKeepaliveInterval) {
				func() {
					defer autoreleasePool()()
					run.submit()
				}()
			}
			run.frames.Unlock()
		}
	}
}

func (run *capture) watchDisplay() {
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	var cached []displayInfo
	var cachedAt time.Time
	const displayCacheTTL = 500 * time.Millisecond
	pointInAny := func(list []displayInfo, x, y float64) bool {
		for _, d := range list {
			b := d.Bounds
			if x >= b.X && x <= b.X+b.Width && y >= b.Y && y <= b.Y+b.Height {
				return true
			}
		}
		return false
	}
	for {
		select {
		case <-run.done:
			return
		case now := <-ticker.C:
			pos, ok := globalCursorPosition()
			if len(cached) == 0 || now.Sub(cachedAt) >= displayCacheTTL || (ok && !pointInAny(cached, pos.X, pos.Y)) {
				cached = activeDisplays()
				cachedAt = now
			}
			if len(cached) < 2 || !ok {
				continue
			}
			target, switched := run.tracker.Update(cached, pos.X, pos.Y, now)
			if !switched {
				continue
			}
			run.switchDisplay(target.ID)
		}
	}
}

func (run *capture) watchCursor() {
	ticker := time.NewTicker(defaultCursorEmitInterval)
	defer ticker.Stop()
	var emitter cursorEmitter
	var lastDisplayID uint32
	var lastPos cgPoint
	var hasLastPos bool
	var lastShape domain.ScreenCursorShape = domain.ScreenCursorArrow
	var lastShapeAt time.Time
	const idleShapePollInterval = 48 * time.Millisecond
	for {
		select {
		case <-run.done:
			return
		case now := <-ticker.C:
			if !run.owner.cursorSep.Load() {
				emitter.reset()
				hasLastPos = false
				continue
			}
			cbPtr := run.owner.onCursor.Load()
			if cbPtr == nil || *cbPtr == nil {
				continue
			}
			pos, ok := globalCursorPosition()
			if !ok {
				continue
			}
			if !run.frames.TryLock() {
				continue
			}
			if run.closed {
				run.frames.Unlock()
				return
			}
			dispID := run.displayID
			bounds := rect{X: run.origin.X, Y: run.origin.Y, Width: run.camera.width, Height: run.camera.height}
			var lens *domain.ScreenCursorLens
			if run.camera.cropped() {
				// Use the exact lens geometry of the most recently rendered
				// video frame so the simulated cursor stays locked to the image
				// instead of drifting against stale/updated camera coordinates.
				lens = cloneCursorLens(run.lastLens)
			}
			run.frames.Unlock()

			if dispID != lastDisplayID {
				lastDisplayID = dispID
				emitter.reset()
				hasLastPos = false
			}
			moved := !hasLastPos || pos.X != lastPos.X || pos.Y != lastPos.Y
			if moved || lastShapeAt.IsZero() || now.Sub(lastShapeAt) >= idleShapePollInterval {
				lastShape = currentCursorShape()
				lastShapeAt = now
				lastPos = pos
				hasLastPos = true
			}
			nx, ny, visible := normalizeCursorPos(pos.X, pos.Y, bounds)
			state := domain.ScreenCursorState{
				DisplayID: dispID,
				X:         nx,
				Y:         ny,
				Visible:   visible,
				Shape:     lastShape,
				Lens:      lens,
			}
			if emitter.shouldEmit(state, now) {
				(*cbPtr)(state)
			}
		}
	}
}

func (run *capture) switchDisplay(targetID uint32) {
	run.owner.mu.Lock()
	defer run.owner.mu.Unlock()
	if run.owner.current != run || run.displayID == targetID {
		return
	}
	defer autoreleasePool()()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	display, err := shareableDisplay(ctx, targetID)
	if err != nil {
		return
	}
	defer release(display)
	resolvedID := send[uint32](display, "displayID")
	if resolvedID == run.displayID {
		return
	}
	dispW, dispH := displayPixelSize(resolvedID, send[int](display, "width"), send[int](display, "height"))
	bounds := graphics.bounds(resolvedID)
	filter := send[objc.ID](send[objc.ID](class("SCContentFilter"), "alloc"), "initWithDisplay:excludingWindows:", display, send[objc.ID](class("NSArray"), "array"))
	defer release(filter)

	run.frames.Lock()
	run.policy.setDisplayHz(displayRefreshHz(resolvedID))
	next := preserveStreamStatus(run.policy.status(run.status.Codec, dispW, dispH), run.status, run.owner.cursorSep.Load())
	nextCapW, nextCapH := captureSize(dispW, dispH, next.Width, next.Height, run.camera.cropped())
	run.frames.Unlock()

	if err := run.command(ctx, "updateContentFilter:completionHandler:", filter); err != nil {
		log.Printf("screen: switch display filter (%d -> %d): %v", run.displayID, resolvedID, err)
		return
	}
	if err := run.reconfigure(next, nextCapW, nextCapH); err != nil {
		log.Printf("screen: switch display config (%d -> %d): %v", run.displayID, resolvedID, err)
		run.fail(err)
		return
	}

	run.frames.Lock()
	if run.closed {
		run.frames.Unlock()
		return
	}
	run.displayID = resolvedID
	run.width, run.height = dispW, dispH
	run.capW, run.capH = nextCapW, nextCapH
	run.origin = cgPoint{bounds.X, bounds.Y}
	run.camera.width, run.camera.height = bounds.Width, bounds.Height
	run.camera.initialized = false
	run.lastLens = nil
	run.cacheRaw(0)
	var oldEnc *encoder
	if next.Width != run.status.Width || next.Height != run.status.Height {
		replacement, err := newEncoderWithFallback(next, run.onSample, run.fail, run.videoProfile)
		if err != nil {
			run.frames.Unlock()
			run.fail(err)
			return
		}
		oldEnc = run.encoder
		replacement.setIdle(run.encoderIdle)
		run.encoder = replacement
		run.cache(0)
	} else if err := run.encoder.configure(next); err != nil {
		run.frames.Unlock()
		run.fail(err)
		return
	}
	next.Displays = run.owner.listDisplaysLocked(resolvedID)
	run.status = next
	run.policy.resetGrace(time.Now())
	run.pending.Store(true)
	run.frames.Unlock()
	if oldEnc != nil {
		oldEnc.close()
	}
	run.onStatus(next)
}

func (run *capture) cursorPosition() cgPoint {
	if event := graphics.event(0); event != 0 {
		pos := graphics.location(event)
		vt.release(event)
		return cgPoint{pos.X - run.origin.X, pos.Y - run.origin.Y}
	}
	return cgPoint{run.camera.width / 2, run.camera.height / 2}
}

func (run *capture) reconfigure(status domain.ScreenStreamStatus, capW, capH int) error {
	defer autoreleasePool()()
	config := configureStream(status, capW, capH, !run.owner.cursorSep.Load())
	defer release(config)
	return run.command(context.Background(), "updateConfiguration:completionHandler:", config)
}

func (service *streamer) SetCursorSeparation(enabled bool) {
	prev := service.cursorSep.Swap(enabled)
	if prev == enabled {
		return
	}
	service.mu.Lock()
	run := service.current
	service.mu.Unlock()
	if run == nil {
		return
	}
	run.frames.Lock()
	if run.closed {
		run.frames.Unlock()
		return
	}
	run.status.CursorSep = enabled
	status := run.status
	capW, capH := run.capW, run.capH
	run.frames.Unlock()
	if err := run.reconfigure(status, capW, capH); err != nil {
		log.Printf("screen: toggle cursor separation (%v): %v", enabled, err)
		return
	}
	run.onStatus(status)
}

func (service *streamer) SetCursorCallback(fn func(domain.ScreenCursorState)) {
	if fn == nil {
		service.onCursor.Store(nil)
		return
	}
	service.onCursor.Store(&fn)
}

func (service *streamer) SetQuality(maxEdge int) {
	service.SetQualityMode(maxEdge, true)
}

func (service *streamer) SetQualityMode(maxEdge int, manual bool) {
	if maxEdge <= 0 {
		return
	}
	service.mu.Lock()
	defer service.mu.Unlock()
	run := service.current
	if run == nil {
		service.initialMaxEdge = maxEdge
		service.initialManual = manual
		return
	}
	if run.policy.applyMaxEdgeWithMode(maxEdge, manual) {
		run.adjust()
	}
}

func (service *streamer) SetZoom(zoom float64, follow bool) {
	service.mu.Lock()
	defer service.mu.Unlock()
	run := service.current
	if run == nil {
		service.initial.setZoom(zoom, follow)
		return
	}
	run.frames.Lock()
	run.camera.setZoom(zoom, follow)
	if !run.camera.cropped() {
		run.lastLens = nil
	}
	run.status.Zoom, run.status.FollowCursor = run.camera.zoom, follow
	nextCapW, nextCapH := captureSize(run.width, run.height, run.status.Width, run.status.Height, run.camera.cropped())
	needReconfig := nextCapW != run.capW || nextCapH != run.capH
	status := run.status
	run.frames.Unlock()

	if needReconfig {
		if err := run.reconfigure(status, nextCapW, nextCapH); err != nil {
			run.fail(err)
			return
		}
		run.frames.Lock()
		if !run.closed {
			run.capW, run.capH = nextCapW, nextCapH
		}
		run.frames.Unlock()
	} else {
		// Re-composite the cached high-res frame immediately so toggling 2.2x <-> 3x
		// updates right away even when the desktop is completely still.
		run.frames.Lock()
		if !run.closed && run.rawPixel != 0 {
			defer autoreleasePool()()
			run.processFrameLocked(run.rawPixel, time.Now())
		}
		run.frames.Unlock()
	}
	run.onStatus(status)
}

func screenFrame(self objc.ID, _ objc.SEL, stream objc.ID, buffer uintptr, kind int) {
	value, ok := outputs.Load(self)
	if !ok || kind != 0 || buffer == 0 {
		return
	}
	run := value.(*capture)
	if !run.frames.TryLock() {
		return
	}
	defer run.frames.Unlock()
	if run.closed || !captureAPI.ready(buffer) {
		return
	}
	defer autoreleasePool()()
	attachments := captureAPI.attachments(buffer, false)
	if attachments == 0 {
		return
	}
	info := send[objc.ID](attachments, "firstObject")
	if info == 0 {
		return
	}
	status := send[objc.ID](info, "objectForKey:", captureAPI.frameStatus)
	if status == 0 || send[int](status, "integerValue") != 0 {
		return
	}
	pixel := vt.image(buffer)
	if pixel == 0 {
		return
	}
	pw, ph := captureAPI.width(pixel), captureAPI.height(pixel)
	if pw != run.capW || ph != run.capH {
		// Accept exact encoder-sized frames during zoom transitions to avoid gaps.
		if pw != run.status.Width || ph != run.status.Height {
			return
		}
	}
	run.cacheRaw(pixel)
	now := time.Now()
	run.lastContentAt = now
	run.settleStep = 0
	run.processFrameLocked(pixel, now)
}

func (run *capture) processFrameLocked(srcPixel uintptr, now time.Time) {
	if run.encoder != nil && run.encoder.saturated() {
		return
	}
	pw, ph := captureAPI.width(srcPixel), captureAPI.height(srcPixel)
	outW, outH := run.status.Width, run.status.Height
	dt := time.Duration(0)
	if !run.lastFrame.IsZero() {
		dt = min(200*time.Millisecond, max(0, now.Sub(run.lastFrame)))
	}
	run.lastFrame = now

	if run.camera.cropped() {
		cursor := run.cursorPosition()
		layout := run.camera.ComputeLens(cursor.X, cursor.Y, pw, ph, outW, outH, dt)
		if layout.Active {
			if run.lens == nil {
				comp, err := newLensCompositor(outW, outH)
				if err == nil {
					run.lens = comp
				}
			} else if err := run.lens.resize(outW, outH); err != nil {
				run.lens.close()
				run.lens = nil
			}
			if run.lens != nil {
				if rendered, err := run.lens.Render(srcPixel, layout); err == nil && rendered != 0 {
					run.lastLens = normalizedLens(layout, pw, ph, outW, outH)
					run.cache(rendered)
					run.submit()
					return
				}
			}
		}
	}
	run.lastLens = nil
	if pw == outW && ph == outH {
		run.cache(srcPixel)
		run.submit()
		return
	}
	// Downscale fallback if compositor was unavailable while capture > encoder size.
	var transfer, scaled uintptr
	if captureAPI.createTransfer(0, &transfer) == 0 {
		defer vt.release(transfer)
		if captureAPI.createPixel(0, outW, outH, 0x34323076, 0, &scaled) == 0 {
			defer vt.release(scaled)
			if captureAPI.transfer(transfer, srcPixel, scaled) == 0 {
				run.cache(scaled)
				run.submit()
			}
		}
	}
}

func (run *capture) cache(pixel uintptr) {
	if pixel != 0 {
		vt.retain(pixel)
	}
	if run.pixel != 0 {
		vt.release(run.pixel)
	}
	run.pixel = pixel
}

func (run *capture) cacheRaw(pixel uintptr) {
	if pixel != 0 {
		vt.retain(pixel)
	}
	if run.rawPixel != 0 {
		vt.release(run.rawPixel)
	}
	run.rawPixel = pixel
}

func (run *capture) resizeCache(next domain.ScreenStreamStatus) {
	if run.pixel == 0 {
		return
	}
	var transfer, scaled uintptr
	if captureAPI.createTransfer(0, &transfer) == 0 {
		defer vt.release(transfer)
		if captureAPI.createPixel(0, next.Width, next.Height, 0x34323076, 0, &scaled) == 0 {
			defer vt.release(scaled)
			if captureAPI.transfer(transfer, run.pixel, scaled) == 0 {
				run.cache(scaled)
				return
			}
		}
	}
	run.cache(0)
}

func (run *capture) submit() {
	if run.pixel == 0 || run.encoder == nil || run.encoder.saturated() {
		return
	}
	if run.pending.Swap(false) {
		run.encoder.force.Store(true)
	}
	now := time.Now()
	run.lastEncodedAt = now
	run.encoder.submit(run.pixel, now, run.status.FPS)
}

func (run *capture) encoderIdle() {
	if run.pending.Load() {
		go run.flushKeyframe()
	}
}

func (run *capture) flushKeyframe() {
	run.frames.Lock()
	defer run.frames.Unlock()
	if !run.closed && run.pending.Load() {
		defer autoreleasePool()()
		run.submit()
	}
}

func (run *capture) close() error {
	defer autoreleasePool()()
	if run.cancel != nil {
		run.cancel()
	}
	outputs.Delete(run.delegate)
	run.frames.Lock()
	run.closed = true
	run.lastLens = nil
	run.cache(0)
	run.cacheRaw(0)
	if run.lens != nil {
		run.lens.close()
		run.lens = nil
	}
	run.frames.Unlock()
	var err error
	if run.started {
		err = run.command(context.Background(), "stopCaptureWithCompletionHandler:")
		if err != nil {
			log.Printf("screen: stopCapture: %v", err)
		}
		send[bool](run.stream, "removeStreamOutput:type:error:", run.delegate, 0, uintptr(0))
	}
	release(run.stream)
	release(run.delegate)
	if run.queue != 0 {
		captureAPI.release(run.queue)
	}
	if run.encoder != nil {
		run.encoder.close()
	}
	return err
}

func (run *capture) fail(err error) {
	log.Printf("screen: capture/encoder failed: %v", err)
	go run.owner.stop(run)
}
func (service *streamer) Stop() error { return service.stop(nil) }
func (service *streamer) stop(expected *capture) error {
	service.mu.Lock()
	run := service.current
	if run == nil || expected != nil && expected != run {
		service.mu.Unlock()
		return nil
	}
	service.current = nil
	service.pendingBWE.Store(0)
	service.releaseSleepAssertionLocked()
	hasDisabled := len(service.disabledDisplays) > 0
	service.mu.Unlock()
	if run.done != nil {
		close(run.done)
	}
	err := run.close()
	if hasDisabled {
		_ = service.RestoreAllDisplays()
	}
	service.mu.Lock()
	service.stopWakeObserverLocked()
	service.mu.Unlock()
	run.onStatus(domain.ScreenStreamStatus{})
	return err
}

func (service *streamer) Status() domain.ScreenStreamStatus {
	service.mu.Lock()
	defer service.mu.Unlock()
	if service.current == nil {
		return domain.ScreenStreamStatus{Displays: service.listDisplaysLocked(0)}
	}
	st := service.current.status
	st.Displays = service.listDisplaysLocked(service.current.displayID)
	return st
}

func (service *streamer) RequestKeyframe() {
	service.mu.Lock()
	defer service.mu.Unlock()
	if run := service.current; run != nil {
		if run.policy.loss(time.Now()) {
			run.adjust()
		} else {
			run.pending.Store(true)
			run.flushKeyframe()
		}
	}
}

func (service *streamer) UpdateStats(stats domain.ScreenClientStats) {
	service.mu.Lock()
	defer service.mu.Unlock()
	service.clientCapsSet = true
	service.clientZeroCopy = stats.ZeroCopy
	service.clientRefreshHz = stats.MaxRefreshHz
	service.clientHEVCMain10 = stats.HEVCMain10
	run := service.current
	if run == nil {
		return
	}
	now := time.Now()
	switchedProfile, action := applyStatsUpdate(run, stats, now, func(want HEVCProfile) (bool, bool) {
		var oldEnc *encoder
		switched, unsupported := false, false
		run.frames.Lock()
		if !run.closed {
			if replacement, err := newEncoderWithFallback(run.status, run.onSample, run.fail, want); err == nil {
				oldEnc = run.encoder
				prevProfile := run.videoProfile
				replacement.setIdle(run.encoderIdle)
				run.encoder = replacement
				run.videoProfile = replacement.profileToHEVC()
				if run.videoProfile != prevProfile {
					switched = true
					log.Printf("screen: switched HEVC profile %s -> %s (size=%dx%d fps=%d)", prevProfile, run.videoProfile, run.status.Width, run.status.Height, run.status.FPS)
				} else {
					unsupported = true
				}
				run.pending.Store(true)
				run.submit()
			} else {
				unsupported = true
				log.Printf("screen: HEVC profile %s unavailable, retaining previous encoder: %v", want, err)
			}
		}
		run.frames.Unlock()
		if oldEnc != nil {
			oldEnc.close()
		}
		return switched, unsupported
	})
	if switchedProfile {
		return
	}
	switch action {
	case adaptiveTierChanged:
		run.adjust()
	case adaptiveBitrateOnly:
		run.frames.Lock()
		if !run.closed && run.encoder != nil {
			_ = run.encoder.updateBitrate(run.policy.targetBitrate(run.status))
		}
		run.frames.Unlock()
	}
}

// ApplyBWE coalesces bitrate estimates and applies them asynchronously so
// VideoToolbox callbacks (vtencoder-callback-queue) never re-enter
// VTSessionSetProperty or acquire service/frame locks inline.
func (service *streamer) ApplyBWE(bps int) {
	if bps <= 0 {
		return
	}
	service.pendingBWE.Store(int64(bps))
	if service.bweQueued.CompareAndSwap(false, true) {
		go service.drainBWE()
	}
}

func (service *streamer) drainBWE() {
	for {
		bps := int(service.pendingBWE.Swap(0))
		if bps > 0 {
			service.applyBWESync(bps)
		}
		if service.pendingBWE.Load() == 0 {
			service.bweQueued.Store(false)
			if service.pendingBWE.Load() == 0 || !service.bweQueued.CompareAndSwap(false, true) {
				return
			}
		}
	}
}

func (service *streamer) applyBWESync(bps int) {
	service.mu.Lock()
	defer service.mu.Unlock()
	run := service.current
	if run == nil || bps <= 0 {
		return
	}
	now := time.Now()
	if !run.policy.applyBWE(now, bps, run.policy.sent.fps(now)) {
		return
	}
	run.frames.Lock()
	defer run.frames.Unlock()
	if !run.closed && run.encoder != nil {
		_ = run.encoder.updateBitrate(run.policy.targetBitrate(run.status))
	}
}

func (service *streamer) SetClientVideoCaps(zeroCopy bool, maxRefreshHz int) {
	service.mu.Lock()
	defer service.mu.Unlock()
	service.clientCapsSet = true
	service.clientZeroCopy = zeroCopy
	service.clientRefreshHz = maxRefreshHz
	if service.current != nil {
		service.current.policy.setClientVideoCaps(zeroCopy, maxRefreshHz)
	}
}

func (service *streamer) SetClientCaps(stats domain.ScreenClientStats) {
	service.mu.Lock()
	defer service.mu.Unlock()
	service.clientCapsSet = true
	service.clientZeroCopy = stats.ZeroCopy
	service.clientRefreshHz = stats.MaxRefreshHz
	service.clientHEVCMain10 = stats.HEVCMain10
	if service.current != nil {
		service.current.policy.setClientVideoCaps(stats.ZeroCopy, stats.MaxRefreshHz)
	}
}

func (run *capture) adjust() {
	defer autoreleasePool()()
	run.frames.Lock()
	next := preserveStreamStatus(run.policy.status(run.status.Codec, run.width, run.height), run.status, run.owner.cursorSep.Load())
	nextCapW, nextCapH := captureSize(run.width, run.height, next.Width, next.Height, run.camera.cropped())
	run.frames.Unlock()

	if err := run.reconfigure(next, nextCapW, nextCapH); err != nil {
		run.fail(err)
		return
	}
	var oldEnc *encoder
	run.frames.Lock()
	if run.closed {
		run.frames.Unlock()
		return
	}
	run.capW, run.capH = nextCapW, nextCapH
	prev := run.status
	targetBps := run.policy.targetBitrate(next)
	if next.Width != run.status.Width || next.Height != run.status.Height {
		replacement, err := newEncoderWithFallback(next, run.onSample, run.fail, run.videoProfile)
		if err != nil {
			run.frames.Unlock()
			run.fail(err)
			return
		}
		oldEnc = run.encoder
		replacement.setIdle(run.encoderIdle)
		run.encoder = replacement
		run.videoProfile = replacement.profileToHEVC()
		_ = run.encoder.configureRate(next, targetBps, false)
		run.resizeCache(next)
	} else if err := run.encoder.configureRate(next, targetBps, false); err != nil {
		run.frames.Unlock()
		run.fail(err)
		return
	}
	run.status = next
	run.policy.resetGrace(time.Now())
	run.pending.Store(true)
	run.submit()
	run.frames.Unlock()
	if oldEnc != nil {
		oldEnc.close()
	}
	log.Printf("screen: switched tier=%d->%d size=%dx%d->%dx%d fps=%d codec=%s profile=%s bitrate=%d", prev.Tier, next.Tier, prev.Width, prev.Height, next.Width, next.Height, next.FPS, next.Codec, run.videoProfile, targetBps)
	run.onStatus(next)
}
