package screen

import (
	"fmt"
	"runtime"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
	"github.com/ybbapp/mypeless/internal/domain"
)

type cmTime struct {
	Value int64
	Scale int32
	Flags uint32
	Epoch int64
}

type parameterFunc func(uintptr, int, **byte, *int, *int, *int32) int32

var vt struct {
	create              func(uintptr, int32, int32, uint32, objc.ID, uintptr, uintptr, uintptr, uintptr, *uintptr) int32
	encode              func(uintptr, uintptr, cmTime, cmTime, objc.ID, uintptr, *uint32) int32
	set                 func(uintptr, objc.ID, objc.ID) int32
	invalidate, release func(uintptr)
	retain              func(uintptr) uintptr
	data, format, image func(uintptr) uintptr
	length              func(uintptr) int
	copyData            func(uintptr, int, int, *byte) int32
	h264, hevc          parameterFunc
	callback            uintptr
	keys                map[string]objc.ID
}

type encoderProfile uint8

const (
	profileMain444 encoderProfile = iota
	profileMain10
	profileMain8
	profileH264
)

func nextEncoderProfile(p encoderProfile) encoderProfile {
	if p >= profileH264 {
		return profileH264
	}
	return p + 1
}

func framework(name string) (uintptr, error) {
	return purego.Dlopen("/System/Library/Frameworks/"+name+".framework/"+name, purego.RTLD_NOW|purego.RTLD_GLOBAL)
}

func send[Result any](object objc.ID, selector string, args ...any) Result {
	return objc.Send[Result](object, objc.RegisterName(selector), args...)
}

func class(name string) objc.ID { return objc.ID(objc.GetClass(name)) }

func autoreleasePool() func() {
	runtime.LockOSThread()
	pool := send[objc.ID](class("NSAutoreleasePool"), "new")
	return func() { send[objc.ID](pool, "drain"); runtime.UnlockOSThread() }
}

func constant(handle uintptr, name string) (objc.ID, error) {
	address, err := purego.Dlsym(handle, name)
	if err != nil {
		return 0, err
	}
	var read func(*objc.ID, uintptr, uintptr) uintptr
	purego.RegisterLibFunc(&read, purego.RTLD_DEFAULT, "memcpy")
	var value objc.ID
	read(&value, address, unsafe.Sizeof(value))
	return value, nil
}

var loadVideo = sync.OnceValue(func() error {
	video, err := framework("VideoToolbox")
	if err != nil {
		return err
	}
	media, err := framework("CoreMedia")
	if err != nil {
		return err
	}
	purego.RegisterLibFunc(&vt.create, video, "VTCompressionSessionCreate")
	purego.RegisterLibFunc(&vt.encode, video, "VTCompressionSessionEncodeFrame")
	purego.RegisterLibFunc(&vt.set, video, "VTSessionSetProperty")
	purego.RegisterLibFunc(&vt.invalidate, video, "VTCompressionSessionInvalidate")
	purego.RegisterLibFunc(&vt.release, purego.RTLD_DEFAULT, "CFRelease")
	purego.RegisterLibFunc(&vt.retain, purego.RTLD_DEFAULT, "CFRetain")
	purego.RegisterLibFunc(&vt.data, media, "CMSampleBufferGetDataBuffer")
	purego.RegisterLibFunc(&vt.image, media, "CMSampleBufferGetImageBuffer")
	purego.RegisterLibFunc(&vt.format, media, "CMSampleBufferGetFormatDescription")
	purego.RegisterLibFunc(&vt.length, media, "CMBlockBufferGetDataLength")
	purego.RegisterLibFunc(&vt.copyData, media, "CMBlockBufferCopyDataBytes")
	purego.RegisterLibFunc(&vt.h264, media, "CMVideoFormatDescriptionGetH264ParameterSetAtIndex")
	purego.RegisterLibFunc(&vt.hevc, media, "CMVideoFormatDescriptionGetHEVCParameterSetAtIndex")
	vt.keys = make(map[string]objc.ID)
	for _, key := range []string{"RealTime", "AllowFrameReordering", "ProfileLevel", "MaxKeyFrameInterval", "MaxKeyFrameIntervalDuration", "AverageBitRate", "DataRateLimits", "ExpectedFrameRate", "Quality", "kVTProfileLevel_H264_High_AutoLevel", "kVTProfileLevel_HEVC_Main_AutoLevel", "kVTProfileLevel_HEVC_Main10_AutoLevel", "kVTProfileLevel_HEVC_Main444_AutoLevel", "kVTVideoEncoderSpecification_RequireHardwareAcceleratedVideoEncoder", "kVTEncodeFrameOptionKey_ForceKeyFrame"} {
		symbol := key
		if key[0] != 'k' {
			symbol = "kVTCompressionPropertyKey_" + key
		}
		vt.keys[key], err = constant(video, symbol)
		if err != nil && key != "kVTProfileLevel_HEVC_Main10_AutoLevel" && key != "kVTProfileLevel_HEVC_Main444_AutoLevel" {
			return err
		}
	}
	vt.callback = purego.NewCallback(encodedFrame)
	return nil
})

var encoders sync.Map
var nextEncoder atomic.Uint64

var supportsHEVC = sync.OnceValue(func() bool {
	policy := newAdaptive()
	enc, err := newEncoder(policy.status(domain.ScreenCodecHEVC, 1280, 720), nil, nil)
	if err != nil {
		return false
	}
	enc.close()
	return true
})

func (*streamer) SupportsCodec(codec domain.ScreenCodec) bool {
	return codec == domain.ScreenCodecH264 || codec == domain.ScreenCodecHEVC && supportsHEVC()
}

const maxEncoderInFlight = 2

type encodedEvent struct {
	sample    domain.ScreenSample
	err       error
	hasSample bool
}

type encoder struct {
	session, id   uintptr
	codec         domain.ScreenCodec
	profile       encoderProfile
	inFlight      atomic.Int32
	busy, force   atomic.Bool
	closed        atomic.Bool
	idleFn        atomic.Pointer[func()]
	started, last time.Time
	output        func(domain.ScreenSample)
	failed        func(error)
	outCh         chan encodedEvent
	idleCh        chan struct{}
	stopOut       chan struct{}
	outDone       chan struct{}
	mu            sync.Mutex
}

func (enc *encoder) startOutputWorker() {
	enc.outCh = make(chan encodedEvent, 16)
	enc.idleCh = make(chan struct{}, 1)
	enc.stopOut = make(chan struct{})
	enc.outDone = make(chan struct{})
	go func() {
		defer close(enc.outDone)
		for {
			select {
			case <-enc.stopOut:
				return
			case ev := <-enc.outCh:
				if enc.closed.Load() {
					return
				}
				select {
				case <-enc.stopOut:
					return
				default:
				}
				if ev.err != nil {
					if enc.failed != nil {
						enc.failed(ev.err)
					}
					continue
				}
				if ev.hasSample && enc.output != nil {
					enc.output(ev.sample)
				}
			case <-enc.idleCh:
				if enc.closed.Load() {
					return
				}
				select {
				case <-enc.stopOut:
					return
				default:
				}
				if idlePtr := enc.idleFn.Load(); idlePtr != nil && *idlePtr != nil {
					(*idlePtr)()
				}
			}
		}
	}()
}

func (enc *encoder) enqueueEvent(ev encodedEvent) {
	if enc.outCh == nil {
		return
	}
	select {
	case enc.outCh <- ev:
	default:
		if ev.hasSample {
			enc.force.Store(true)
		}
	}
}

func (enc *encoder) signalIdle() {
	if enc.idleCh == nil {
		return
	}
	select {
	case enc.idleCh <- struct{}{}:
	default:
	}
}

func (enc *encoder) setIdle(fn func()) {
	if fn == nil {
		enc.idleFn.Store(nil)
		return
	}
	enc.idleFn.Store(&fn)
}

func (enc *encoder) profileToHEVC() HEVCProfile {
	switch enc.profile {
	case profileMain444:
		return HEVCMain444
	case profileMain10:
		return HEVCMain10
	default:
		return HEVCMain8
	}
}

func (enc *encoder) saturated() bool {
	return enc.inFlight.Load() >= maxEncoderInFlight
}

func boolean(value bool) objc.ID { return send[objc.ID](class("NSNumber"), "numberWithBool:", value) }
func option(key string) objc.ID {
	return send[objc.ID](class("NSDictionary"), "dictionaryWithObject:forKey:", boolean(true), vt.keys[key])
}

func newEncoder(status domain.ScreenStreamStatus, output func(domain.ScreenSample), failed func(error), requested ...HEVCProfile) (*encoder, error) {
	if err := loadVideo(); err != nil {
		return nil, err
	}
	defer autoreleasePool()()
	codec, profile := uint32(0x61766331), "kVTProfileLevel_H264_High_AutoLevel"
	videoProfile := profileH264
	if status.Codec == domain.ScreenCodecHEVC {
		codec, profile, videoProfile = 0x68766331, "kVTProfileLevel_HEVC_Main_AutoLevel", profileMain8
		if len(requested) > 0 {
			switch requested[0] {
			case HEVCMain444:
				profile, videoProfile = "kVTProfileLevel_HEVC_Main444_AutoLevel", profileMain444
			case HEVCMain10:
				profile, videoProfile = "kVTProfileLevel_HEVC_Main10_AutoLevel", profileMain10
			}
		}
	}
	enc := &encoder{id: uintptr(nextEncoder.Add(1)), codec: status.Codec, profile: videoProfile, started: time.Now(), output: output, failed: failed}
	spec := option("kVTVideoEncoderSpecification_RequireHardwareAcceleratedVideoEncoder")
	if code := vt.create(0, int32(status.Width), int32(status.Height), codec, spec, 0, 0, vt.callback, enc.id, &enc.session); code != 0 {
		return nil, fmt.Errorf("VTCompressionSessionCreate: %d", code)
	}
	for key, value := range map[string]objc.ID{"RealTime": boolean(true), "AllowFrameReordering": boolean(false), "ProfileLevel": vt.keys[profile], "MaxKeyFrameIntervalDuration": send[objc.ID](class("NSNumber"), "numberWithDouble:", 2.0)} {
		if code := vt.set(enc.session, vt.keys[key], value); code != 0 {
			enc.close()
			return nil, fmt.Errorf("VT %s: %d", key, code)
		}
	}
	if err := enc.configure(status); err != nil {
		enc.close()
		return nil, err
	}
	enc.force.Store(true)
	enc.startOutputWorker()
	encoders.Store(enc.id, enc)
	return enc, nil
}

// newEncoderWithFallback tries the negotiated profile and immediately steps
// down through Main10, Main8, and H.264 when VideoToolbox rejects a profile.
func newEncoderWithFallback(status domain.ScreenStreamStatus, output func(domain.ScreenSample), failed func(error), requested HEVCProfile) (*encoder, error) {
	if status.Codec != domain.ScreenCodecHEVC {
		return newEncoder(status, output, failed)
	}
	profiles := []HEVCProfile{requested, HEVCMain10, HEVCMain8}
	seen := map[HEVCProfile]bool{}
	for _, profile := range profiles {
		if seen[profile] {
			continue
		}
		seen[profile] = true
		enc, err := newEncoder(status, output, failed, profile)
		if err == nil {
			return enc, nil
		}
	}
	h264 := status
	h264.Codec = domain.ScreenCodecH264
	return newEncoder(h264, output, failed)
}

// updateBitrate adjusts AverageBitRate and DataRateLimits in-place without
// touching Quality/MaxKeyFrameInterval so VideoToolbox never stalls mid-scroll.
func (enc *encoder) updateBitrate(targetBps int) error {
	if enc == nil || enc.closed.Load() || targetBps <= 0 {
		return nil
	}
	defer autoreleasePool()()
	enc.mu.Lock()
	defer enc.mu.Unlock()
	if enc.closed.Load() || enc.session == 0 {
		return nil
	}
	number := send[objc.ID](class("NSNumber"), "numberWithInt:", int32(targetBps))
	if code := vt.set(enc.session, vt.keys["AverageBitRate"], number); code != 0 {
		return fmt.Errorf("VT AverageBitRate: %d", code)
	}
	const windowSec = 0.5
	bytesLimit := max(80_000, int64(float64(targetBps)/8.0*1.75*windowSec))
	limits := send[objc.ID](class("NSMutableArray"), "arrayWithCapacity:", 2)
	send[objc.ID](limits, "addObject:", send[objc.ID](class("NSNumber"), "numberWithLongLong:", bytesLimit))
	send[objc.ID](limits, "addObject:", send[objc.ID](class("NSNumber"), "numberWithDouble:", windowSec))
	_ = vt.set(enc.session, vt.keys["DataRateLimits"], limits)
	return nil
}

func (enc *encoder) configure(status domain.ScreenStreamStatus) error {
	return enc.configureRate(status, bitrate(status), false)
}

func (enc *encoder) configureRate(status domain.ScreenStreamStatus, targetBps int, settle bool) error {
	if enc == nil || enc.closed.Load() {
		return nil
	}
	defer autoreleasePool()()
	enc.mu.Lock()
	defer enc.mu.Unlock()
	if enc.closed.Load() || enc.session == 0 {
		return nil
	}
	if targetBps <= 0 {
		targetBps = bitrate(status)
	}
	for key, value := range map[string]int{"AverageBitRate": targetBps, "ExpectedFrameRate": status.FPS, "MaxKeyFrameInterval": status.FPS * 2} {
		number := send[objc.ID](class("NSNumber"), "numberWithInt:", int32(value))
		if code := vt.set(enc.session, vt.keys[key], number); code != 0 {
			return fmt.Errorf("VT %s: %d", key, code)
		}
	}
	const windowSec = 0.5
	burstMult := 1.75
	if settle {
		burstMult = 2.00
	}
	bytesLimit := max(80_000, int64(float64(targetBps)/8.0*burstMult*windowSec))
	limits := send[objc.ID](class("NSMutableArray"), "arrayWithCapacity:", 2)
	send[objc.ID](limits, "addObject:", send[objc.ID](class("NSNumber"), "numberWithLongLong:", bytesLimit))
	send[objc.ID](limits, "addObject:", send[objc.ID](class("NSNumber"), "numberWithDouble:", windowSec))
	_ = vt.set(enc.session, vt.keys["DataRateLimits"], limits)

	quality := 0.78
	switch {
	case status.Tier >= 5:
		quality = 0.90
	case status.Tier >= 4:
		quality = 0.86
	case status.Tier >= 3:
		quality = 0.82
	}
	_ = vt.set(enc.session, vt.keys["Quality"], send[objc.ID](class("NSNumber"), "numberWithDouble:", quality))
	return nil
}

func (enc *encoder) close() {
	if enc == nil || !enc.closed.CompareAndSwap(false, true) {
		return
	}
	encoders.Delete(enc.id)
	// Clear session under enc.mu so in-flight submit/set calls finish before
	// VTCompressionSessionInvalidate/CFRelease, without holding enc.mu across
	// invalidate (which waits for vtencoder-callback-queue).
	enc.mu.Lock()
	session := enc.session
	enc.session = 0
	enc.mu.Unlock()
	if session != 0 {
		vt.invalidate(session)
		vt.release(session)
	}
	if enc.stopOut != nil {
		// Do not wait for <-enc.outDone here: close() can be called while
		// holding caller locks (e.g. Service.remote.mu / streamer.mu) that an
		// in-flight enc.output callback may also attempt to acquire.
		close(enc.stopOut)
	}
}

func (enc *encoder) submit(pixel uintptr, now time.Time, fps int) {
	if enc == nil || enc.closed.Load() || fps <= 0 {
		return
	}
	defer autoreleasePool()()
	enc.mu.Lock()
	if enc.closed.Load() || enc.session == 0 || enc.saturated() || (!enc.force.Load() && skipFrame(enc.last, now, fps, false)) {
		enc.mu.Unlock()
		return
	}
	enc.inFlight.Add(1)
	enc.busy.Store(true)
	var options objc.ID
	if enc.force.Swap(false) {
		options = option("kVTEncodeFrameOptionKey_ForceKeyFrame")
	}
	elapsed := time.Second / time.Duration(fps)
	enc.last = now
	pts := cmTime{Value: now.Sub(enc.started).Nanoseconds(), Scale: 1000000000, Flags: 1}
	duration := cmTime{Value: 1, Scale: int32(fps), Flags: 1}
	var flags uint32
	code := vt.encode(enc.session, pixel, pts, duration, options, uintptr(elapsed), &flags)
	enc.mu.Unlock()
	if code != 0 {
		if enc.inFlight.Add(-1) <= 0 {
			enc.inFlight.Store(0)
			enc.busy.Store(false)
		}
		if enc.failed != nil {
			enc.failed(fmt.Errorf("VT encode: %d", code))
		}
	} else if flags&2 != 0 {
		enc.force.Store(true)
		if enc.inFlight.Add(-1) <= 0 {
			enc.inFlight.Store(0)
			enc.busy.Store(false)
		}
	}
}

func encodedFrame(id, elapsed uintptr, code int32, flags uint32, buffer uintptr) {
	value, ok := encoders.Load(id)
	if !ok {
		return
	}
	enc := value.(*encoder)
	if enc.closed.Load() {
		return
	}
	defer func() {
		if enc.inFlight.Add(-1) <= 0 {
			enc.inFlight.Store(0)
			enc.busy.Store(false)
		}
		enc.signalIdle()
	}()
	if code != 0 {
		enc.enqueueEvent(encodedEvent{err: fmt.Errorf("VT output: %d", code)})
		return
	}
	if flags&2 != 0 || buffer == 0 {
		enc.force.Store(true)
		return
	}
	sample, err := enc.unpack(buffer)
	if err != nil {
		enc.enqueueEvent(encodedEvent{err: err})
		return
	}
	sample.Duration = time.Duration(elapsed)
	enc.enqueueEvent(encodedEvent{sample: sample, hasSample: true})
}

func (enc *encoder) unpack(buffer uintptr) (domain.ScreenSample, error) {
	block, format := vt.data(buffer), vt.format(buffer)
	if block == 0 || format == 0 {
		return domain.ScreenSample{}, invalidNAL
	}
	data := make([]byte, vt.length(block))
	if len(data) == 0 || vt.copyData(block, 0, len(data), &data[0]) != 0 {
		return domain.ScreenSample{}, invalidNAL
	}
	get, count := vt.h264, 2
	if enc.codec == domain.ScreenCodecHEVC {
		get, count = vt.hevc, 3
	}
	var parameters [][]byte
	for index := range count {
		var pointer *byte
		var size int
		var length int32
		if get(format, index, &pointer, &size, nil, &length) != 0 || pointer == nil || length != 4 {
			return domain.ScreenSample{}, invalidNAL
		}
		parameters = append(parameters, unsafe.Slice(pointer, size))
	}
	return annexB(enc.codec, data, parameters)
}
