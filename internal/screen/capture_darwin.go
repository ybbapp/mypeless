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

var graphics struct {
	preflight, request func() bool
	main               func() uint32
}

var loadGraphics = sync.OnceValue(func() error {
	handle, err := framework("CoreGraphics")
	if err != nil {
		return err
	}
	purego.RegisterLibFunc(&graphics.preflight, handle, "CGPreflightScreenCaptureAccess")
	purego.RegisterLibFunc(&graphics.request, handle, "CGRequestScreenCaptureAccess")
	purego.RegisterLibFunc(&graphics.main, handle, "CGMainDisplayID")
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
}

type capture struct {
	frames           sync.Mutex
	closed           bool
	owner            *streamer
	stream, delegate objc.ID
	queue            uintptr
	width, height    int
	policy           adaptive
	status           domain.ScreenStreamStatus
	encoder          *encoder
	pixel            uintptr
	pending          atomic.Bool
	onSample         func(domain.ScreenSample)
	onStatus         func(domain.ScreenStreamStatus)
	cancel           func() bool
	started          bool
}

func NewStreamer() domain.ScreenStreamer  { return &streamer{} }
func (*streamer) HasPermission() bool     { return loadGraphics() == nil && graphics.preflight() }
func (*streamer) RequestPermission() bool { return loadGraphics() == nil && graphics.request() }

func release(object objc.ID) { send[objc.ID](object, "release") }

func mainDisplay(ctx context.Context) (objc.ID, error) {
	result := make(chan objc.ID)
	done := make(chan struct{})
	defer close(done)
	main := graphics.main()
	block := objc.NewBlock(func(_ objc.Block, content, failure objc.ID) {
		var display objc.ID
		displays := send[objc.ID](content, "displays")
		for index := range send[int](displays, "count") {
			item := send[objc.ID](displays, "objectAtIndex:", index)
			if send[uint32](item, "displayID") == main {
				display = send[objc.ID](item, "retain")
				break
			}
		}
		select {
		case result <- display:
		case <-done:
			release(display)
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

func configureStream(status domain.ScreenStreamStatus) objc.ID {
	config := send[objc.ID](class("SCStreamConfiguration"), "new")
	send[objc.ID](config, "setWidth:", status.Width)
	send[objc.ID](config, "setHeight:", status.Height)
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
	display, err := mainDisplay(timeout)
	if err != nil {
		return err
	}
	defer release(display)
	run := &capture{owner: service, width: send[int](display, "width"), height: send[int](display, "height"), policy: newAdaptive(), onSample: onSample, onStatus: onStatus}
	if codec == domain.ScreenCodecH264 {
		run.policy.limitH264(level)
	}
	run.onSample = func(sample domain.ScreenSample) {
		onSample(sample)
		run.policy.sent.record(time.Now())
	}
	run.status = run.policy.status(codec, run.width, run.height)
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
	config := configureStream(run.status)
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
	run.cancel = context.AfterFunc(ctx, func() { service.stop(run) })
	onStatus(run.status)
	return nil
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
	if pixel == 0 || captureAPI.width(pixel) != run.status.Width || captureAPI.height(pixel) != run.status.Height {
		return
	}
	run.cache(pixel)
	run.submit()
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
	defer run.frames.Unlock()
	next := run.policy.status(run.status.Codec, run.width, run.height)
	config := configureStream(next)
	defer release(config)
	if err := run.command(context.Background(), "updateConfiguration:completionHandler:", config); err != nil {
		run.fail(err)
		return
	}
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
