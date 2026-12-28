package screen

import (
	"strings"
	"testing"
	"time"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
	"github.com/ybbapp/mypeless/internal/domain"
)

func TestStreamConfiguration(t *testing.T) {
	if err := loadCapture(); err != nil {
		t.Fatal(err)
	}
	defer autoreleasePool()()
	policy := newAdaptive()
	status := policy.status("hevc", 1920, 1080)
	for _, showsCursor := range []bool{true, false} {
		config := configureStream(status, status.Width, status.Height, showsCursor)
		interval := send[cmTime](config, "minimumFrameInterval")
		gotW := send[int](config, "width")
		gotH := send[int](config, "height")
		gotCursor := send[bool](config, "showsCursor")
		release(config)
		if interval.Value != 1 || interval.Scale != 45 || interval.Flags != 1 || interval.Epoch != 0 || gotW != 1600 || gotH != 900 || gotCursor != showsCursor {
			t.Fatalf("showsCursor=%v: interval=%+v size=%dx%d gotCursor=%v", showsCursor, interval, gotW, gotH, gotCursor)
		}
	}
}

func TestLensCompositorDarwin(t *testing.T) {
	if err := loadCapture(); err != nil {
		t.Fatal(err)
	}
	if err := loadCoreImage(); err != nil {
		t.Fatal(err)
	}
	defer autoreleasePool()()

	var (
		lockBase    func(uintptr, uint64) int32
		unlockBase  func(uintptr, uint64) int32
		baseAddress func(uintptr) unsafe.Pointer
		bytesPerRow func(uintptr) int
	)
	purego.RegisterLibFunc(&lockBase, purego.RTLD_DEFAULT, "CVPixelBufferLockBaseAddress")
	purego.RegisterLibFunc(&unlockBase, purego.RTLD_DEFAULT, "CVPixelBufferUnlockBaseAddress")
	purego.RegisterLibFunc(&baseAddress, purego.RTLD_DEFAULT, "CVPixelBufferGetBaseAddress")
	purego.RegisterLibFunc(&bytesPerRow, purego.RTLD_DEFAULT, "CVPixelBufferGetBytesPerRow")

	// Build a 640x360 BGRA synthetic desktop:
	//   Top-left quadrant = RED, Top-right = GREEN, Bottom-left = BLUE, Bottom-right = YELLOW.
	const capW, capH = 640, 360
	const outW, outH = 320, 180
	var src uintptr
	if code := captureAPI.createPixel(0, capW, capH, pixelFormatBGRA, 0, &src); code != 0 || src == 0 {
		t.Fatalf("createPixel src failed: %d", code)
	}
	defer vt.release(src)

	lockBase(src, 0)
	srcPtr := baseAddress(src)
	srcStride := bytesPerRow(src)
	for y := 0; y < capH; y++ {
		row := unsafe.Slice((*byte)(unsafe.Add(srcPtr, y*srcStride)), capW*4)
		for x := 0; x < capW; x++ {
			var b, g, r byte
			switch {
			case x < capW/2 && y < capH/2:
				r = 240 // top-left RED
			case x >= capW/2 && y < capH/2:
				g = 240 // top-right GREEN
			case x < capW/2 && y >= capH/2:
				b = 240 // bottom-left BLUE
			default:
				r, g = 240, 240 // bottom-right YELLOW
			}
			row[x*4+0], row[x*4+1], row[x*4+2], row[x*4+3] = b, g, r, 255
		}
	}
	unlockBase(src, 0)

	comp, err := newLensCompositor(outW, outH)
	if err != nil {
		t.Fatal(err)
	}
	defer comp.close()

	// Place cursor in top-left RED quadrant (120, 70 on 1920x1080 display).
	cam := zoomCamera{width: 1920, height: 1080}
	cam.setZoom(2.5, true)
	layout := cam.ComputeLens(120, 70, capW, capH, outW, outH, 0)
	if !layout.Active {
		t.Fatal("expected active lens")
	}

	start := time.Now()
	out1, err := comp.Render(src, layout)
	cold := time.Since(start)
	if err != nil || out1 == 0 {
		t.Fatalf("Render failed: %v", err)
	}
	warmStart := time.Now()
	out, err := comp.Render(src, layout)
	warm := time.Since(warmStart)
	if err != nil || out == 0 {
		t.Fatalf("Warm Render failed: %v", err)
	}
	if out == out1 {
		t.Fatalf("expected lensCompositor to rotate across distinct CVPixelBuffers to avoid encoder race, got same buffer %#x", out)
	}
	t.Logf("Metal GPU lens render %dx%d -> %dx%d cold=%s warm=%s (dest=%+v)", capW, capH, outW, outH, cold, warm, layout.Dest)

	lockBase(out, 1)
	defer unlockBase(out, 1)
	outPtr := baseAddress(out)
	outStride := bytesPerRow(out)
	sample := func(x, y int) (r, g, b byte) {
		p := (*[4]byte)(unsafe.Add(outPtr, y*outStride+x*4))
		return p[2], p[1], p[0]
	}

	// Inside the floating lens center: should be bright RED (un-dimmed magnified top-left quadrant).
	lx := int(layout.Dest.X + layout.Dest.Width/2)
	ly := int(layout.Dest.Y + layout.Dest.Height/2)
	r, g, b := sample(lx, ly)
	if r < 180 || g > 40 || b > 40 {
		t.Fatalf("lens center (%d,%d) expected bright RED, got RGB(%d,%d,%d)", lx, ly, r, g, b)
	}

	// Far bottom-right corner outside the lens: should show dimmed YELLOW desktop background.
	brR, brG, brB := sample(outW-4, outH-4)
	if brR < 90 || brG < 90 || brR > 210 || brB > 40 {
		t.Fatalf("background corner expected dimmed YELLOW, got RGB(%d,%d,%d)", brR, brG, brB)
	}
}

func TestPowerBindingsAndNSErrorDetail(t *testing.T) {
	if err := loadPowerAPI(); err != nil {
		t.Fatalf("loadPowerAPI failed: %v", err)
	}
	if powerAPI.declareActivity == nil || powerAPI.createAssertion == nil || powerAPI.releaseAssert == nil {
		t.Fatalf("expected IOKit assertion symbols bound: declare=%v create=%v release=%v",
			powerAPI.declareActivity != nil, powerAPI.createAssertion != nil, powerAPI.releaseAssert != nil)
	}
	if got := nsErrorDetail(0); got != "" {
		t.Fatalf("nsErrorDetail(0) = %q, want empty", got)
	}
	defer autoreleasePool()()
	userInfo := send[objc.ID](class("NSDictionary"), "dictionaryWithObject:forKey:", nsStr("display asleep"), nsStr("NSLocalizedDescription"))
	nsErr := send[objc.ID](class("NSError"), "errorWithDomain:code:userInfo:", nsStr("com.apple.ScreenCaptureKit"), -3807, userInfo)
	detail := nsErrorDetail(nsErr)
	if !strings.Contains(detail, "com.apple.ScreenCaptureKit") || !strings.Contains(detail, "-3807") || !strings.Contains(detail, "display asleep") {
		t.Fatalf("nsErrorDetail unexpected output: %q", detail)
	}
}

func TestInitialHEVCProfileAndHotSwitchGrace(t *testing.T) {
	if got := initialHEVCProfile(domain.ScreenCodecHEVC, true); got != HEVCMain10 {
		t.Fatalf("expected HEVCMain10 when client supports Main10, got %v", got)
	}
	if got := initialHEVCProfile(domain.ScreenCodecHEVC, false); got != HEVCMain8 {
		t.Fatalf("expected HEVCMain8 when client lacks Main10, got %v", got)
	}
	if got := initialHEVCProfile(domain.ScreenCodecH264, true); got != HEVCMain8 {
		t.Fatalf("expected default HEVCMain8 for H264, got %v", got)
	}

	policy := newAdaptive()
	policy.tier = 3
	run := &capture{
		policy:       policy,
		status:       domain.ScreenStreamStatus{Active: true, Codec: domain.ScreenCodecHEVC, Tier: 3},
		videoProfile: HEVCMain8,
	}
	now := time.Now()
	for frame := range 40 {
		run.policy.sent.record(now.Add(-time.Duration(frame) * time.Second / 20))
	}
	badStats := domain.ScreenClientStats{FPS: 6, Dropped: 5, RTTMs: 150, HEVCMain10: true}
	switchCalls := 0
	switched, action := applyStatsUpdate(run, badStats, now, func(want HEVCProfile) (bool, bool) {
		switchCalls++
		if want != HEVCMain10 {
			t.Fatalf("expected switch to HEVCMain10, got %v", want)
		}
		run.videoProfile = HEVCMain10
		return true, false
	})
	if !switched || action != adaptiveNone || switchCalls != 1 {
		t.Fatalf("expected hot switch to skip step(), got switched=%v action=%v calls=%d", switched, action, switchCalls)
	}
	if run.policy.tier != 3 || run.policy.bitrateScale != 1.0 || !run.policy.inGrace(now) {
		t.Fatalf("expected tier=3 scale=1.0 and grace active after profile switch, got tier=%d scale=%.2f grace=%v",
			run.policy.tier, run.policy.bitrateScale, run.policy.inGrace(now))
	}
	// Within the 1.8s grace window, extreme congestion (Dropped>=5) may trim
	// bitrate smoothly in-place but must hold tier steady.
	withinGrace := now.Add(1200 * time.Millisecond)
	for frame := range 40 {
		run.policy.sent.record(withinGrace.Add(-time.Duration(frame) * time.Second / 20))
	}
	if switched, action = applyStatsUpdate(run, badStats, withinGrace, func(HEVCProfile) (bool, bool) {
		t.Fatal("unexpected second profile switch")
		return false, false
	}); switched || action != adaptiveBitrateOnly || run.policy.tier != 3 || run.policy.bitrateScale >= 1.0 {
		t.Fatalf("expected tier hold with smooth bitrate trim during grace window, got switched=%v action=%v tier=%d scale=%.2f", switched, action, run.policy.tier, run.policy.bitrateScale)
	}
	// After the 1.8s grace window, active severe stats downgrade normally.
	afterGrace := now.Add(1900 * time.Millisecond)
	for frame := range 40 {
		run.policy.sent.record(afterGrace.Add(-time.Duration(frame) * time.Second / 20))
	}
	if switched, action = applyStatsUpdate(run, badStats, afterGrace, func(HEVCProfile) (bool, bool) {
		t.Fatal("unexpected profile switch after grace")
		return false, false
	}); switched || action != adaptiveTierChanged || run.policy.tier != 2 {
		t.Fatalf("expected downgrade after grace window, got switched=%v action=%v tier=%d", switched, action, run.policy.tier)
	}

	// Unsupported Main10 must only be attempted once per capture session.
	run2 := &capture{
		policy:       newAdaptive(),
		status:       domain.ScreenStreamStatus{Active: true, Codec: domain.ScreenCodecHEVC, Tier: 2},
		videoProfile: HEVCMain8,
	}
	attempts := 0
	for range 3 {
		applyStatsUpdate(run2, domain.ScreenClientStats{HEVCMain10: true}, now, func(HEVCProfile) (bool, bool) {
			attempts++
			return false, true
		})
	}
	if attempts != 1 || !run2.hevcMain10Unsupported {
		t.Fatalf("expected single Main10 attempt when unsupported, got attempts=%d flag=%v", attempts, run2.hevcMain10Unsupported)
	}
}
