package screen

import (
	"bytes"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/pion/rtp"
	"github.com/pion/rtp/codecs"
	"github.com/ybbapp/mypeless/internal/domain"
)

func TestHardwareEncoder(t *testing.T) {
	video, err := framework("CoreVideo")
	if err != nil {
		t.Fatal(err)
	}
	var create func(uintptr, int, int, uint32, uintptr, *uintptr) int32
	var lock, unlock func(uintptr, uintptr) int32
	var base func(uintptr) *byte
	var stride func(uintptr) int
	purego.RegisterLibFunc(&create, video, "CVPixelBufferCreate")
	purego.RegisterLibFunc(&lock, video, "CVPixelBufferLockBaseAddress")
	purego.RegisterLibFunc(&unlock, video, "CVPixelBufferUnlockBaseAddress")
	purego.RegisterLibFunc(&base, video, "CVPixelBufferGetBaseAddress")
	purego.RegisterLibFunc(&stride, video, "CVPixelBufferGetBytesPerRow")
	for _, codec := range []domain.ScreenCodec{domain.ScreenCodecH264, domain.ScreenCodecHEVC} {
		t.Run(string(codec), func(t *testing.T) {
			if !(&streamer{}).SupportsCodec(codec) {
				t.Skip("hardware encoder unavailable")
			}
			policy := newAdaptive()
			status := policy.status(codec, 640, 360)
			samples := make(chan domain.ScreenSample, 1)
			fail := make(chan error, 1)
			enc, err := newEncoder(status, func(sample domain.ScreenSample) { samples <- sample }, func(err error) { fail <- err })
			if err != nil {
				t.Fatal(err)
			}
			defer enc.close()
			defer autoreleasePool()()
			var packetizer rtp.Payloader = &codecs.H264Payloader{}
			if codec == domain.ScreenCodecHEVC {
				packetizer = &codecs.H265Payloader{}
			}
			for frame := range 5 {
				var pixel uintptr
				if code := create(0, status.Width, status.Height, 0x42475241, 0, &pixel); code != 0 {
					t.Fatal(code)
				}
				defer vt.release(pixel)
				if lock(pixel, 0) != 0 {
					t.Fatal("lock")
				}
				pixels := unsafe.Slice(base(pixel), stride(pixel)*status.Height)
				for index := range pixels {
					pixels[index] = byte(index/17 + frame*8)
				}
				if unlock(pixel, 0) != 0 {
					t.Fatal("unlock")
				}
				if frame == 3 {
					enc.force.Store(true)
					status.FPS = 18
					status.Tier = 1
					if err := enc.configure(status); err != nil {
						t.Fatal(err)
					}
				}
				stamp := enc.started.Add(time.Duration(frame) * 100 * time.Millisecond)
				if frame >= 2 {
					stamp = stamp.Add(10 * time.Second)
				}
				enc.submit(pixel, stamp, status.FPS)
				select {
				case err := <-fail:
					t.Fatal(err)
				case <-time.After(5 * time.Second):
					t.Fatal("missing hardware frame")
				case sample := <-samples:
					if sample.Duration != time.Second/time.Duration(status.FPS) {
						t.Fatal("unexpected duration after idle", sample.Duration)
					}
					if frame == 0 || frame == 3 {
						types := map[int]bool{}
						for _, nal := range bytes.Split(sample.Data, []byte{0, 0, 0, 1})[1:] {
							types[nalType(codec, nal)] = true
						}
						if !sample.Keyframe || codec == domain.ScreenCodecHEVC && !(types[32] && types[33] && types[34] && (types[19] || types[20])) || codec == domain.ScreenCodecH264 && !(types[7] && types[8] && types[5]) {
							t.Fatalf("missing parameter sets/IDR: %v", types)
						}
					}
					packets := packetizer.Payload(1200, sample.Data)
					if len(packets) == 0 || sample.Keyframe && len(packets) < 2 {
						t.Fatal("missing RTP fragments")
					}
					for _, packet := range packets {
						if len(packet) == 0 || len(packet) > 1200 {
							t.Fatal(len(packet))
						}
					}
					t.Logf("frame %d: key=%t bytes=%d RTP fragments=%d", frame, sample.Keyframe, len(sample.Data), len(packets))
				}
				deadline := time.Now().Add(time.Second)
				for enc.busy.Load() && time.Now().Before(deadline) {
					time.Sleep(time.Millisecond)
				}
			}
		})
	}
}

func TestHEVCMain10EncoderFallback(t *testing.T) {
	if !(&streamer{}).SupportsCodec(domain.ScreenCodecHEVC) {
		t.Skip("hardware encoder unavailable")
	}
	policy := newAdaptive()
	status := policy.status(domain.ScreenCodecHEVC, 640, 360)
	enc, err := newEncoderWithFallback(status, func(domain.ScreenSample) {}, func(error) {}, HEVCMain10)
	if err != nil {
		t.Fatal(err)
	}
	defer enc.close()
	if enc.profile != profileMain10 && enc.profile != profileMain8 && enc.codec != domain.ScreenCodecH264 {
		t.Fatalf("unexpected fallback profile %v codec %s", enc.profile, enc.codec)
	}
}

func TestCachedKeyframe(t *testing.T) {
	if err := loadCapture(); err != nil {
		t.Fatal(err)
	}
	defer autoreleasePool()()
	policy := newAdaptive()
	status := policy.status(domain.ScreenCodecH264, 640, 360)
	samples := make(chan domain.ScreenSample, 3)
	failures := make(chan error, 1)
	enc, err := newEncoder(status, func(sample domain.ScreenSample) { samples <- sample }, func(err error) { failures <- err })
	if err != nil {
		t.Fatal(err)
	}
	run := &capture{encoder: enc, policy: policy, status: status, onStatus: func(domain.ScreenStreamStatus) {}}
	service := &streamer{current: run}
	defer service.Stop()
	enc.setIdle(run.encoderIdle)
	var pixel uintptr
	if code := captureAPI.createPixel(0, 1280, 720, 0x34323076, 0, &pixel); code != 0 {
		t.Fatal(code)
	}
	run.cache(pixel)
	vt.release(pixel)
	run.resizeCache(status)
	if run.pixel == 0 || captureAPI.width(run.pixel) != status.Width || captureAPI.height(run.pixel) != status.Height {
		t.Fatal("cached frame was not resized")
	}
	run.submit()
	service.RequestKeyframe()
	for range 2 {
		select {
		case sample := <-samples:
			if !sample.Keyframe {
				t.Fatal("expected IDR")
			}
		case err := <-failures:
			t.Fatal(err)
		case <-time.After(3 * time.Second):
			t.Fatal("missing cached keyframe")
		}
	}
	if err := service.Stop(); err != nil || run.pixel != 0 {
		t.Fatal("cache survived stop", err)
	}
	service.RequestKeyframe()
}

func TestEncoderCloseAndPostCloseCallsAreSafe(t *testing.T) {
	if !(&streamer{}).SupportsCodec(domain.ScreenCodecH264) {
		t.Skip("hardware encoder unavailable")
	}
	policy := newAdaptive()
	status := policy.status(domain.ScreenCodecH264, 640, 360)
	enc, err := newEncoder(status, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	// Closing twice and calling mutators after close must be safe no-ops.
	enc.close()
	enc.close()
	if err := enc.updateBitrate(2_000_000); err != nil {
		t.Fatalf("updateBitrate after close: %v", err)
	}
	if err := enc.configureRate(status, 2_000_000, false); err != nil {
		t.Fatalf("configureRate after close: %v", err)
	}
	enc.submit(0, time.Now(), status.FPS)
	// Invoking encodedFrame with nil callbacks must not panic.
	encoders.Store(enc.id, enc)
	defer encoders.Delete(enc.id)
	encodedFrame(enc.id, uintptr(time.Second/30), 0, 2, 0)
	encodedFrame(enc.id, uintptr(time.Second/30), -12903, 0, 0)
}

func TestApplyBWEFromEncoderCallbackDoesNotDeadlock(t *testing.T) {
	if err := loadCapture(); err != nil {
		t.Fatal(err)
	}
	defer autoreleasePool()()
	policy := newAdaptive()
	status := policy.status(domain.ScreenCodecHEVC, 640, 360)
	if !(&streamer{}).SupportsCodec(domain.ScreenCodecHEVC) {
		status = policy.status(domain.ScreenCodecH264, 640, 360)
	}
	service := &streamer{}
	gotSample := make(chan struct{}, 8)
	enc, err := newEncoder(status, func(domain.ScreenSample) {
		// Simulate internal/phonemic/screen.go calling ApplyBWE inline from
		// vtencoder-callback-queue while Stop() may concurrently close the encoder.
		service.ApplyBWE(3_000_000)
		service.ApplyBWE(2_000_000)
		select {
		case gotSample <- struct{}{}:
		default:
		}
	}, func(err error) {
		t.Errorf("encoder failed: %v", err)
	})
	if err != nil {
		t.Fatal(err)
	}
	run := &capture{owner: service, encoder: enc, policy: policy, status: status, onStatus: func(domain.ScreenStreamStatus) {}}
	service.current = run
	enc.setIdle(run.encoderIdle)
	var pixel uintptr
	if code := captureAPI.createPixel(0, status.Width, status.Height, 0x34323076, 0, &pixel); code != 0 {
		t.Fatal(code)
	}
	run.cache(pixel)
	vt.release(pixel)
	run.submit()
	select {
	case <-gotSample:
	case <-time.After(3 * time.Second):
		t.Fatal("missing encoded frame")
	}
	if err := service.Stop(); err != nil {
		t.Fatal(err)
	}
}

func TestStressVTEncoderReconfigureAndBWE(t *testing.T) {
	if err := loadCapture(); err != nil {
		t.Fatal(err)
	}
	if !(&streamer{}).SupportsCodec(domain.ScreenCodecHEVC) && !(&streamer{}).SupportsCodec(domain.ScreenCodecH264) {
		t.Skip("hardware encoder unavailable")
	}
	codec := domain.ScreenCodecHEVC
	if !(&streamer{}).SupportsCodec(codec) {
		codec = domain.ScreenCodecH264
	}
	defer autoreleasePool()()

	var mu sync.Mutex
	var samples atomic.Int64
	service := &streamer{}
	policy := newAdaptive()
	status := policy.status(codec, 1600, 900)
	onSample := func(s domain.ScreenSample) {
		samples.Add(1)
		// Simulate internal/phonemic/screen.go work on vtencoder-callback-queue.
		mu.Lock()
		_ = len(s.Data)
		mu.Unlock()
		service.ApplyBWE(2_500_000 + int(samples.Load()%5)*500_000)
	}
	onFail := func(err error) {
		t.Logf("stress encoder callback error: %v", err)
	}
	enc, err := newEncoder(status, onSample, onFail)
	if err != nil {
		t.Fatal(err)
	}
	run := &capture{owner: service, encoder: enc, policy: policy, status: status, width: 1600, height: 900, onSample: onSample, onStatus: func(domain.ScreenStreamStatus) {}}
	service.current = run
	enc.setIdle(run.encoderIdle)

	var pixel uintptr
	if code := captureAPI.createPixel(0, status.Width, status.Height, 0x34323076, 0, &pixel); code != 0 {
		t.Fatal(code)
	}
	run.cache(pixel)
	vt.release(pixel)

	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := range 50 {
			service.ApplyBWE(1_500_000 + (i%6)*800_000)
			if i%5 == 0 {
				next := status
				if i%10 == 0 {
					next.Width, next.Height, next.Tier = 1280, 720, 1
				} else {
					next.Width, next.Height, next.Tier = 1600, 900, 2
				}
				var nextPixel uintptr
				if code := captureAPI.createPixel(0, next.Width, next.Height, 0x34323076, 0, &nextPixel); code == 0 {
					rep, err := newEncoderWithFallback(next, run.onSample, run.fail, run.videoProfile)
					if err == nil {
						run.frames.Lock()
						old := run.encoder
						rep.setIdle(run.encoderIdle)
						run.encoder = rep
						run.status = next
						run.cache(nextPixel)
						vt.release(nextPixel)
						run.submit()
						run.frames.Unlock()
						old.close()
					} else {
						vt.release(nextPixel)
					}
				}
			}
			time.Sleep(5 * time.Millisecond)
		}
	}()

	for range 120 {
		run.frames.Lock()
		if !run.closed && run.encoder != nil {
			run.submit()
		}
		run.frames.Unlock()
		time.Sleep(2 * time.Millisecond)
	}
	<-done
	if err := service.Stop(); err != nil {
		t.Fatal(err)
	}
	if samples.Load() == 0 {
		t.Fatal("expected at least one encoded frame during stress test")
	}
}

// Regression test for the live deadlock where caller locks (Service.remote.mu /
// streamer.mu) are held across enc.close() while the output worker is already
// inside enc.output() waiting on the same caller lock.
func TestEncoderCloseDoesNotDeadlockWhenOutputHoldsCallerLock(t *testing.T) {
	var callerMu sync.Mutex
	inOutput := make(chan struct{})
	outputDone := make(chan struct{})

	enc := &encoder{
		output: func(domain.ScreenSample) {
			close(inOutput)
			callerMu.Lock()
			callerMu.Unlock()
			close(outputDone)
		},
	}
	enc.startOutputWorker()
	enc.enqueueEvent(encodedEvent{sample: domain.ScreenSample{Data: []byte{1, 2, 3}}, hasSample: true})

	// Hold callerMu before output callback runs, reproducing the exact cycle
	// from crash.log goroutines 4076 <-> 7710.
	callerMu.Lock()
	<-inOutput

	closed := make(chan struct{})
	go func() {
		enc.close()
		close(closed)
	}()

	select {
	case <-closed:
	case <-time.After(2 * time.Second):
		callerMu.Unlock()
		t.Fatal("enc.close() deadlocked waiting for output worker blocked on callerMu")
	}
	callerMu.Unlock()

	select {
	case <-outputDone:
	case <-time.After(2 * time.Second):
		t.Fatal("output callback did not resume after callerMu unlocked")
	}
	select {
	case <-enc.outDone:
	case <-time.After(2 * time.Second):
		t.Fatal("output worker did not exit after close()")
	}
}
