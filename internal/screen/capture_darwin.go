package screen

import (
	"context"
	"errors"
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
	return nil
})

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
			if value, ok := outputs.Load(self); ok {
				value.(*capture).fail(errCapture)
			}
		}},
	})
	captureAPI.delegate = objc.ID(delegate)
	return err
})

var errCapture = errors.New("screen: capture unavailable")

type streamer struct {
	mu      sync.Mutex
	current *capture
	initial zoomCamera
}

type capture struct {
	frames           sync.Mutex
	closed           bool
	owner            *streamer
	stream, delegate objc.ID
	queue            uintptr
	width, height    int
	capW, capH       int
	policy           adaptive
	status           domain.ScreenStreamStatus
	encoder          *encoder
	pixel            uintptr // last ready-to-encode buffer (outW x outH)
	rawPixel         uintptr // last captured source buffer (capW x capH)
	lens             *lensCompositor
	lastFrame        time.Time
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
	result := make(chan objc.ID)
	done := make(chan struct{})
	defer close(done)
	main := graphics.main()
	block := objc.NewBlock(func(_ objc.Block, content, failure objc.ID) {
		var display, fallback objc.ID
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
		select {
		case result <- display:
		case <-done:
			if display != 0 {
				release(display)
			}
		}
	})
	defer block.Release()
	send[objc.ID](class("SCShareableContent"), "getShareableContentExcludingDesktopWindows:onScreenWindowsOnly:completionHandler:", false, true, block)
	select {
	case display := <-result:
		if display == 0 {
			return 0, errCapture
		}
		return display, nil
	case <-ctx.Done():
		return 0, ctx.Err()
	}
}

func configureStream(status domain.ScreenStreamStatus, capW, capH int) objc.ID {
	config := send[objc.ID](class("SCStreamConfiguration"), "new")
	send[objc.ID](config, "setWidth:", capW)
	send[objc.ID](config, "setHeight:", capH)
	send[objc.ID](config, "setScalesToFit:", true)
	send[objc.ID](config, "setPixelFormat:", uint32(0x34323076))
	send[objc.ID](config, "setShowsCursor:", true)
	send[objc.ID](config, "setQueueDepth:", 3)
	send[objc.ID](config, "setMinimumFrameInterval:", cmTime{Value: 1, Scale: int32(status.FPS), Flags: 1})
	return config
}

func (run *capture) command(ctx context.Context, selector string, args ...any) error {
	result := make(chan error, 1)
	block := objc.NewBlock(func(_ objc.Block, failure objc.ID) {
		if failure != 0 {
			result <- errCapture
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

func (service *streamer) StartWithLevel(ctx context.Context, codec domain.ScreenCodec, level int, onSample func(domain.ScreenSample), onStatus func(domain.ScreenStreamStatus)) error {
	service.mu.Lock()
	defer service.mu.Unlock()
	if service.current != nil {
		return domain.ErrBusy
	}
	camera := service.initial
	service.initial = zoomCamera{}
	if codec != domain.ScreenCodecHEVC && codec != domain.ScreenCodecH264 || onSample == nil || onStatus == nil {
		return errCapture
	}
	if !service.HasPermission() {
		return domain.ErrPermissionRequired
	}
	if err := loadCapture(); err != nil {
		return err
	}
	defer autoreleasePool()()
	timeout, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	initialDisplayID := graphics.main()
	if pos, ok := globalCursorPosition(); ok {
		if active, found := displayForCursor(activeDisplays(), pos.X, pos.Y, initialDisplayID); found {
			initialDisplayID = active.ID
		}
	}
	display, err := shareableDisplay(timeout, initialDisplayID)
	if err != nil {
		return err
	}
	defer release(display)
	activeID := send[uint32](display, "displayID")
	run := &capture{owner: service, displayID: activeID, width: send[int](display, "width"), height: send[int](display, "height"), policy: newAdaptive(), onSample: onSample, onStatus: onStatus}
	run.tracker.Reset(activeID)
	if codec == domain.ScreenCodecH264 {
		run.policy.limitH264(level)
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
	run.capW, run.capH = captureSize(run.width, run.height, run.status.Width, run.status.Height, camera.cropped())
	run.encoder, err = newEncoder(run.status, run.onSample, run.fail)
	if err != nil {
		return err
	}
	run.encoder.idle = run.encoderIdle
	defer func() {
		if service.current != run {
			_ = run.close()
		}
	}()
	filter := send[objc.ID](send[objc.ID](class("SCContentFilter"), "alloc"), "initWithDisplay:excludingWindows:", display, send[objc.ID](class("NSArray"), "array"))
	defer release(filter)
	config := configureStream(run.status, run.capW, run.capH)
	defer release(config)
	run.delegate = send[objc.ID](captureAPI.delegate, "new")
	run.queue = captureAPI.queue("app.mypeless.screen", 0)
	run.stream = send[objc.ID](send[objc.ID](class("SCStream"), "alloc"), "initWithFilter:configuration:delegate:", filter, config, run.delegate)
	if run.stream == 0 || run.queue == 0 || !send[bool](run.stream, "addStreamOutput:type:sampleHandlerQueue:error:", run.delegate, 0, run.queue, uintptr(0)) {
		return errCapture
	}
	outputs.Store(run.delegate, run)
	run.started = true
	if err := run.command(timeout, "startCaptureWithCompletionHandler:"); err != nil {
		return err
	}
	service.current = run
	run.done = make(chan struct{})
	go run.watchDisplay()
	run.cancel = context.AfterFunc(ctx, func() { service.stop(run) })
	onStatus(run.status)
	return nil
}

func (run *capture) watchDisplay() {
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-run.done:
			return
		case now := <-ticker.C:
			displays := activeDisplays()
			if len(displays) < 2 {
				continue
			}
			pos, ok := globalCursorPosition()
			if !ok {
				continue
			}
			target, switched := run.tracker.Update(displays, pos.X, pos.Y, now)
			if !switched {
				continue
			}
			run.switchDisplay(target.ID)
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
	dispW, dispH := send[int](display, "width"), send[int](display, "height")
	bounds := graphics.bounds(resolvedID)
	filter := send[objc.ID](send[objc.ID](class("SCContentFilter"), "alloc"), "initWithDisplay:excludingWindows:", display, send[objc.ID](class("NSArray"), "array"))
	defer release(filter)

	run.frames.Lock()
	next := run.policy.status(run.status.Codec, dispW, dispH)
	next.Zoom, next.FollowCursor = run.status.Zoom, run.status.FollowCursor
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
	run.cacheRaw(0)
	if next.Width != run.status.Width || next.Height != run.status.Height {
		replacement, err := newEncoder(next, run.onSample, run.fail)
		if err != nil {
			run.frames.Unlock()
			run.fail(err)
			return
		}
		run.encoder.close()
		run.encoder = replacement
		run.encoder.idle = run.encoderIdle
		run.cache(0)
	} else if err := run.encoder.configure(next); err != nil {
		run.frames.Unlock()
		run.fail(err)
		return
	}
	run.status = next
	run.pending.Store(true)
	run.frames.Unlock()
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
	config := configureStream(status, capW, capH)
	defer release(config)
	return run.command(context.Background(), "updateConfiguration:completionHandler:", config)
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
	info := send[objc.ID](attachments, "firstObject")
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
	run.processFrameLocked(pixel, time.Now())
}

func (run *capture) processFrameLocked(srcPixel uintptr, now time.Time) {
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
					run.cache(rendered)
					run.submit()
					return
				}
			}
		}
	}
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
	if run.pixel == 0 || run.encoder.busy.Load() {
		return
	}
	if run.pending.Swap(false) {
		run.encoder.force.Store(true)
	}
	run.encoder.submit(run.pixel, time.Now(), run.status.FPS)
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
	run.encoder.close()
	return err
}

func (run *capture) fail(error)       { go run.owner.stop(run) }
func (service *streamer) Stop() error { return service.stop(nil) }
func (service *streamer) stop(expected *capture) error {
	service.mu.Lock()
	defer service.mu.Unlock()
	run := service.current
	if run == nil || expected != nil && expected != run {
		return nil
	}
	service.current = nil
	if run.done != nil {
		close(run.done)
	}
	err := run.close()
	run.onStatus(domain.ScreenStreamStatus{})
	return err
}

func (service *streamer) Status() domain.ScreenStreamStatus {
	service.mu.Lock()
	defer service.mu.Unlock()
	if service.current == nil {
		return domain.ScreenStreamStatus{}
	}
	return service.current.status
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
	if run := service.current; run != nil && run.policy.update(time.Now(), stats) {
		run.adjust()
	}
}

func (run *capture) adjust() {
	defer autoreleasePool()()
	run.frames.Lock()
	next := run.policy.status(run.status.Codec, run.width, run.height)
	next.Zoom, next.FollowCursor = run.status.Zoom, run.status.FollowCursor
	nextCapW, nextCapH := captureSize(run.width, run.height, next.Width, next.Height, run.camera.cropped())
	run.frames.Unlock()

	if err := run.reconfigure(next, nextCapW, nextCapH); err != nil {
		run.fail(err)
		return
	}
	run.frames.Lock()
	defer run.frames.Unlock()
	if run.closed {
		return
	}
	run.capW, run.capH = nextCapW, nextCapH
	if next.Width != run.status.Width || next.Height != run.status.Height {
		replacement, err := newEncoder(next, run.onSample, run.fail)
		if err != nil {
			run.fail(err)
			return
		}
		run.encoder.close()
		run.encoder = replacement
		run.encoder.idle = run.encoderIdle
		run.resizeCache(next)
	} else if err := run.encoder.configure(next); err != nil {
		run.fail(err)
		return
	}
	run.status = next
	run.pending.Store(true)
	run.submit()
	run.onStatus(next)
}
