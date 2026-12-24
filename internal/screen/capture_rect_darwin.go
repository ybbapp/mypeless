//go:build darwin

package screen

import (
	"image"
	"math"
	"runtime"
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"
)

const (
	cgWindowListOptionOnScreenOnly = 1
	cgNullWindowID                 = 0
	cgWindowImageDefault           = 0

	// kCGImageAlphaPremultipliedLast (1) | kCGBitmapByteOrder32Big (4 << 12)
	cgBitmapInfoRGBA = 1 | (4 << 12)
)

var rectCaptureAPI struct {
	windowListCreateImage  func(cgRect, uint32, uint32, uint32) uintptr
	imageGetWidth          func(uintptr) uintptr
	imageGetHeight         func(uintptr) uintptr
	imageRelease           func(uintptr)
	colorSpaceDeviceRGB    func() uintptr
	colorSpaceRelease      func(uintptr)
	bitmapContextCreate    func(unsafe.Pointer, uintptr, uintptr, uintptr, uintptr, uintptr, uint32) uintptr
	bitmapContextCreateImg func(uintptr) uintptr
	contextDrawImage       func(uintptr, cgRect, uintptr)
	contextRelease         func(uintptr)
	cfRelease              func(uintptr)
}

var loadRectCapture = sync.OnceValue(func() error {
	if err := loadGraphics(); err != nil {
		return err
	}
	cg, err := framework("CoreGraphics")
	if err != nil {
		return err
	}
	purego.RegisterLibFunc(&rectCaptureAPI.windowListCreateImage, cg, "CGWindowListCreateImage")
	purego.RegisterLibFunc(&rectCaptureAPI.imageGetWidth, cg, "CGImageGetWidth")
	purego.RegisterLibFunc(&rectCaptureAPI.imageGetHeight, cg, "CGImageGetHeight")
	purego.RegisterLibFunc(&rectCaptureAPI.imageRelease, cg, "CGImageRelease")
	purego.RegisterLibFunc(&rectCaptureAPI.colorSpaceDeviceRGB, cg, "CGColorSpaceCreateDeviceRGB")
	purego.RegisterLibFunc(&rectCaptureAPI.colorSpaceRelease, cg, "CGColorSpaceRelease")
	purego.RegisterLibFunc(&rectCaptureAPI.bitmapContextCreate, cg, "CGBitmapContextCreate")
	purego.RegisterLibFunc(&rectCaptureAPI.bitmapContextCreateImg, cg, "CGBitmapContextCreateImage")
	purego.RegisterLibFunc(&rectCaptureAPI.contextDrawImage, cg, "CGContextDrawImage")
	purego.RegisterLibFunc(&rectCaptureAPI.contextRelease, cg, "CGContextRelease")
	if cf, cfErr := framework("CoreFoundation"); cfErr == nil {
		purego.RegisterLibFunc(&rectCaptureAPI.cfRelease, cf, "CFRelease")
	}
	return nil
})

// HasScreenCapturePermission reports whether Screen Recording permission is
// already granted without prompting the user.
func HasScreenCapturePermission() bool {
	if err := loadGraphics(); err != nil {
		return false
	}
	return graphics.preflight()
}

// CursorLocation returns the current global cursor position in Quartz display
// coordinates (top-left origin, points).
func CursorLocation() (Point, bool) {
	if err := loadRectCapture(); err != nil {
		return Point{}, false
	}
	ev := graphics.event(0)
	if ev == 0 {
		return Point{}, false
	}
	if rectCaptureAPI.cfRelease != nil {
		defer rectCaptureAPI.cfRelease(ev)
	}
	pt := graphics.location(ev)
	return Point{X: pt.X, Y: pt.Y}, true
}

// DisplayBoundsAt returns the bounds of the active display containing p, or
// the main display bounds if none match.
func DisplayBoundsAt(p Point) Rect {
	if err := loadGraphics(); err != nil {
		return Rect{}
	}
	var ids [16]uint32
	var count uint32
	if graphics.displays(uint32(len(ids)), &ids[0], &count) == 0 && count > 0 {
		for _, id := range ids[:count] {
			b := graphics.bounds(id)
			if p.X >= b.X && p.X < b.X+b.Width && p.Y >= b.Y && p.Y < b.Y+b.Height {
				return Rect{X: b.X, Y: b.Y, Width: b.Width, Height: b.Height}
			}
		}
	}
	b := graphics.bounds(graphics.main())
	return Rect{X: b.X, Y: b.Y, Width: b.Width, Height: b.Height}
}

// VirtualScreenBounds returns the bounding box union of all active displays.
func VirtualScreenBounds() Rect {
	if err := loadGraphics(); err != nil {
		return Rect{}
	}
	var ids [16]uint32
	var count uint32
	if graphics.displays(uint32(len(ids)), &ids[0], &count) != 0 || count == 0 {
		b := graphics.bounds(graphics.main())
		return Rect{X: b.X, Y: b.Y, Width: b.Width, Height: b.Height}
	}
	first := graphics.bounds(ids[0])
	minX, minY := first.X, first.Y
	maxX, maxY := first.X+first.Width, first.Y+first.Height
	for _, id := range ids[1:count] {
		b := graphics.bounds(id)
		minX = math.Min(minX, b.X)
		minY = math.Min(minY, b.Y)
		maxX = math.Max(maxX, b.X+b.Width)
		maxY = math.Max(maxY, b.Y+b.Height)
	}
	return Rect{X: minX, Y: minY, Width: maxX - minX, Height: maxY - minY}
}

// CaptureRectImage captures the screen region in global Quartz point
// coordinates and returns an RGBA image at native Retina resolution.
// It never triggers a permission dialog and never writes to disk.
func CaptureRectImage(rect Rect) (*image.RGBA, error) {
	if rect.Width <= 0 || rect.Height <= 0 {
		return nil, ErrCaptureUnavailable
	}
	if err := loadRectCapture(); err != nil {
		return nil, err
	}
	if !graphics.preflight() {
		return nil, ErrScreenPermissionRequired
	}
	cgR := cgRect{X: rect.X, Y: rect.Y, Width: rect.Width, Height: rect.Height}
	cgImg := rectCaptureAPI.windowListCreateImage(cgR, cgWindowListOptionOnScreenOnly, cgNullWindowID, cgWindowImageDefault)
	if cgImg == 0 {
		return nil, ErrCaptureUnavailable
	}
	defer rectCaptureAPI.imageRelease(cgImg)
	return cgImageToRGBA(cgImg)
}

func cgImageToRGBA(cgImg uintptr) (*image.RGBA, error) {
	w := int(rectCaptureAPI.imageGetWidth(cgImg))
	h := int(rectCaptureAPI.imageGetHeight(cgImg))
	if w <= 0 || h <= 0 {
		return nil, ErrCaptureUnavailable
	}
	cs := rectCaptureAPI.colorSpaceDeviceRGB()
	if cs == 0 {
		return nil, ErrCaptureUnavailable
	}
	defer rectCaptureAPI.colorSpaceRelease(cs)

	rgba := image.NewRGBA(image.Rect(0, 0, w, h))
	ctx := rectCaptureAPI.bitmapContextCreate(
		unsafe.Pointer(&rgba.Pix[0]),
		uintptr(w), uintptr(h),
		8, uintptr(rgba.Stride),
		cs, cgBitmapInfoRGBA,
	)
	if ctx == 0 {
		return nil, ErrCaptureUnavailable
	}
	defer rectCaptureAPI.contextRelease(ctx)
	rectCaptureAPI.contextDrawImage(ctx, cgRect{X: 0, Y: 0, Width: float64(w), Height: float64(h)}, cgImg)
	runtime.KeepAlive(rgba.Pix)
	return rgba, nil
}

// CaptureRect captures the requested screen region and encodes it as an
// in-memory JPEG scaled so its longest edge is at most MaxCaptureLongEdge.
func CaptureRect(rect Rect) ([]byte, int, int, error) {
	rgba, err := CaptureRectImage(rect)
	if err != nil {
		return nil, 0, 0, err
	}
	return EncodeImageJPEG(rgba, MaxCaptureLongEdge, DefaultCaptureJPEGQuality)
}

// CaptureAroundCursor captures a region of size.Width x size.Height centered
// on the current cursor position, clamped to the display containing the cursor.
func CaptureAroundCursor(size Rect) ([]byte, int, int, error) {
	w, h := size.Width, size.Height
	if w <= 0 {
		w = 800
	}
	if h <= 0 {
		h = 500
	}
	pt, ok := CursorLocation()
	if !ok {
		return nil, 0, 0, ErrCaptureUnavailable
	}
	bounds := DisplayBoundsAt(pt)
	target := Rect{X: pt.X - w/2, Y: pt.Y - h/2, Width: w, Height: h}
	if bounds.Width > 0 && bounds.Height > 0 {
		target = ClampRect(target, bounds)
	}
	return CaptureRect(target)
}
