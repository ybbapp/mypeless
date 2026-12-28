//go:build darwin

package overlay

import (
	"fmt"
	"math"
	"runtime"
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
)

type cursorNSPoint struct {
	X float64
	Y float64
}

type cursorNSSize struct {
	Width  float64
	Height float64
}

type cursorNSRect struct {
	Origin cursorNSPoint
	Size   cursorNSSize
}

const (
	// kCGImageAlphaPremultipliedLast (1) | kCGBitmapByteOrder32Big (4 << 12)
	cursorCGBitmapInfoRGBA = 1 | (4 << 12)
	// kCGInterpolationHigh (3)
	cursorCGInterpolationHigh = 3
	// Cursor rasterization scale (2x Retina for crisp contours).
	cursorCaptureScale = 2.0
	// Hard upper bound on rasterized cursor dimension to guard against anomalous cursor images.
	cursorMaxRasterDim = 256

	// NSWindowStyleMaskTitled causes AppKit's constrainFrameRect:toScreen: to
	// push full-display windows below the menu bar (~31-38pt) even when
	// Frameless/FullSizeContentView is set. Clearing it on overlay panels lets
	// them anchor at true display origin (Y = display.Y).
	nsWindowStyleMaskTitled = uintptr(1 << 0)
	// NSStatusWindowLevel sits right above NSMainMenuWindowLevel (24) so the
	// transparent selection overlay covers the full display including menu bar.
	nsStatusWindowLevel = uintptr(25)
)

var cursorDarwinAPI struct {
	poolPush            func() uintptr
	poolPop             func(uintptr)
	imageGetWidth       func(uintptr) uintptr
	imageGetHeight      func(uintptr) uintptr
	colorSpaceDeviceRGB func() uintptr
	colorSpaceRelease   func(uintptr)
	bitmapContextCreate func(unsafe.Pointer, uintptr, uintptr, uintptr, uintptr, uintptr, uint32) uintptr
	contextSetInterp    func(uintptr, int32)
	contextDrawImage    func(uintptr, cursorNSRect, uintptr)
	contextRelease      func(uintptr)
	nsAppLoad           func() bool

	clsNSCursor          objc.ID
	clsNSGraphicsContext objc.ID
	clsNSColor           objc.ID

	selCurrentSystemCursor objc.SEL
	selHotSpot             objc.SEL
	selImage               objc.SEL
	selSize                objc.SEL
	selCGImageForProposed  objc.SEL
	selGCWithCGContext     objc.SEL
	selSaveGraphicsState   objc.SEL
	selSetCurrentContext   objc.SEL
	selRestoreGraphics     objc.SEL
	selDrawInRect          objc.SEL

	selClearColor         objc.SEL
	selStyleMask          objc.SEL
	selSetStyleMask       objc.SEL
	selSetLevel           objc.SEL
	selSetOpaque          objc.SEL
	selSetHasShadow       objc.SEL
	selSetBackgroundColor objc.SEL
	selContentView        objc.SEL
	selSubviews           objc.SEL
	selCount              objc.SEL
	selObjectAtIndex      objc.SEL
	selMakeFirstResponder objc.SEL
}

var loadCursorDarwinAPI = sync.OnceValue(func() error {
	objcLib, err := purego.Dlopen("/usr/lib/libobjc.A.dylib", purego.RTLD_NOW|purego.RTLD_GLOBAL)
	if err != nil {
		return fmt.Errorf("cursor contour: dlopen libobjc: %w", err)
	}
	appKit, err := purego.Dlopen("/System/Library/Frameworks/AppKit.framework/AppKit", purego.RTLD_NOW|purego.RTLD_GLOBAL)
	if err != nil {
		return fmt.Errorf("cursor contour: dlopen AppKit: %w", err)
	}
	cg, err := purego.Dlopen("/System/Library/Frameworks/CoreGraphics.framework/CoreGraphics", purego.RTLD_NOW|purego.RTLD_GLOBAL)
	if err != nil {
		return fmt.Errorf("cursor contour: dlopen CoreGraphics: %w", err)
	}

	purego.RegisterLibFunc(&cursorDarwinAPI.poolPush, objcLib, "objc_autoreleasePoolPush")
	purego.RegisterLibFunc(&cursorDarwinAPI.poolPop, objcLib, "objc_autoreleasePoolPop")
	purego.RegisterLibFunc(&cursorDarwinAPI.nsAppLoad, appKit, "NSApplicationLoad")

	purego.RegisterLibFunc(&cursorDarwinAPI.imageGetWidth, cg, "CGImageGetWidth")
	purego.RegisterLibFunc(&cursorDarwinAPI.imageGetHeight, cg, "CGImageGetHeight")
	purego.RegisterLibFunc(&cursorDarwinAPI.colorSpaceDeviceRGB, cg, "CGColorSpaceCreateDeviceRGB")
	purego.RegisterLibFunc(&cursorDarwinAPI.colorSpaceRelease, cg, "CGColorSpaceRelease")
	purego.RegisterLibFunc(&cursorDarwinAPI.bitmapContextCreate, cg, "CGBitmapContextCreate")
	purego.RegisterLibFunc(&cursorDarwinAPI.contextSetInterp, cg, "CGContextSetInterpolationQuality")
	purego.RegisterLibFunc(&cursorDarwinAPI.contextDrawImage, cg, "CGContextDrawImage")
	purego.RegisterLibFunc(&cursorDarwinAPI.contextRelease, cg, "CGContextRelease")

	cursorDarwinAPI.clsNSCursor = objc.ID(objc.GetClass("NSCursor"))
	cursorDarwinAPI.clsNSGraphicsContext = objc.ID(objc.GetClass("NSGraphicsContext"))
	cursorDarwinAPI.clsNSColor = objc.ID(objc.GetClass("NSColor"))
	if cursorDarwinAPI.clsNSCursor == 0 {
		return fmt.Errorf("cursor contour: NSCursor class unavailable")
	}

	cursorDarwinAPI.selCurrentSystemCursor = objc.RegisterName("currentSystemCursor")
	cursorDarwinAPI.selHotSpot = objc.RegisterName("hotSpot")
	cursorDarwinAPI.selImage = objc.RegisterName("image")
	cursorDarwinAPI.selSize = objc.RegisterName("size")
	cursorDarwinAPI.selCGImageForProposed = objc.RegisterName("CGImageForProposedRect:context:hints:")
	cursorDarwinAPI.selGCWithCGContext = objc.RegisterName("graphicsContextWithCGContext:flipped:")
	cursorDarwinAPI.selSaveGraphicsState = objc.RegisterName("saveGraphicsState")
	cursorDarwinAPI.selSetCurrentContext = objc.RegisterName("setCurrentContext:")
	cursorDarwinAPI.selRestoreGraphics = objc.RegisterName("restoreGraphicsState")
	cursorDarwinAPI.selDrawInRect = objc.RegisterName("drawInRect:")

	cursorDarwinAPI.selClearColor = objc.RegisterName("clearColor")
	cursorDarwinAPI.selStyleMask = objc.RegisterName("styleMask")
	cursorDarwinAPI.selSetStyleMask = objc.RegisterName("setStyleMask:")
	cursorDarwinAPI.selSetLevel = objc.RegisterName("setLevel:")
	cursorDarwinAPI.selSetOpaque = objc.RegisterName("setOpaque:")
	cursorDarwinAPI.selSetHasShadow = objc.RegisterName("setHasShadow:")
	cursorDarwinAPI.selSetBackgroundColor = objc.RegisterName("setBackgroundColor:")
	cursorDarwinAPI.selContentView = objc.RegisterName("contentView")
	cursorDarwinAPI.selSubviews = objc.RegisterName("subviews")
	cursorDarwinAPI.selCount = objc.RegisterName("count")
	cursorDarwinAPI.selObjectAtIndex = objc.RegisterName("objectAtIndex:")
	cursorDarwinAPI.selMakeFirstResponder = objc.RegisterName("makeFirstResponder:")

	return nil
})

// prepareVisualSelectWindow configures a MyGo NSPanel on macOS so AppKit's
// constrainFrameRect:toScreen: does not push it below the menu bar (~31-38pt).
// Must be called on the main thread before SetBounds/ShowInactive.
func prepareVisualSelectWindow(handle uintptr) {
	if handle == 0 {
		return
	}
	if err := loadCursorDarwinAPI(); err != nil {
		return
	}
	withCursorAutoreleasePool(func() {
		nsWin := objc.ID(handle)
		oldMask := objc.Send[uintptr](nsWin, cursorDarwinAPI.selStyleMask)
		if oldMask&nsWindowStyleMaskTitled != 0 {
			objc.Send[uintptr](nsWin, cursorDarwinAPI.selSetStyleMask, oldMask&^nsWindowStyleMaskTitled)
		}
		objc.Send[uintptr](nsWin, cursorDarwinAPI.selSetHasShadow, uintptr(0))
		objc.Send[uintptr](nsWin, cursorDarwinAPI.selSetOpaque, uintptr(0))
		if cursorDarwinAPI.clsNSColor != 0 {
			clearCol := objc.Send[objc.ID](cursorDarwinAPI.clsNSColor, cursorDarwinAPI.selClearColor)
			if clearCol != 0 {
				objc.Send[uintptr](nsWin, cursorDarwinAPI.selSetBackgroundColor, uintptr(clearCol))
			}
		}
		objc.Send[uintptr](nsWin, cursorDarwinAPI.selSetLevel, nsStatusWindowLevel)
		// Restore the surface view as first responder in case setStyleMask: cleared it.
		if cv := objc.Send[objc.ID](nsWin, cursorDarwinAPI.selContentView); cv != 0 {
			if subs := objc.Send[objc.ID](cv, cursorDarwinAPI.selSubviews); subs != 0 &&
				objc.Send[int](subs, cursorDarwinAPI.selCount) > 0 {
				if sv := objc.Send[objc.ID](subs, cursorDarwinAPI.selObjectAtIndex, uintptr(0)); sv != 0 {
					objc.Send[uintptr](nsWin, cursorDarwinAPI.selMakeFirstResponder, uintptr(sv))
				}
			}
		}
	})
}

func withCursorAutoreleasePool(fn func()) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	pool := cursorDarwinAPI.poolPush()
	defer cursorDarwinAPI.poolPop(pool)
	fn()
}

// Reusable scratch buffers for rasterizing NSCursor images with zero per-poll
// heap allocations once warmed up.
var cursorRasterScratch struct {
	mu    sync.Mutex
	rgba  []byte
	alpha []uint8
}

// captureSystemCursorMask reads the live macOS system cursor via
// [NSCursor currentSystemCursor] and returns its rasterized 2x Retina alpha
// mask and logical hotSpot (top-left origin, in points).
func captureSystemCursorMask() (cursorAlphaMask, bool) {
	if err := loadCursorDarwinAPI(); err != nil {
		return cursorAlphaMask{}, false
	}

	var result cursorAlphaMask
	var ok bool
	withCursorAutoreleasePool(func() {
		cur := objc.Send[objc.ID](cursorDarwinAPI.clsNSCursor, cursorDarwinAPI.selCurrentSystemCursor)
		if cur == 0 {
			return
		}
		_, result, _, ok = extractNSCursorMask(cur, nil)
	})
	return result, ok
}

// captureSystemCursorSprite reads the live macOS system cursor and checks
// lookup(signature) before copying any pixel slice, avoiding per-frame
// allocations whenever the cursor shape has not changed.
func captureSystemCursorSprite(lookup func(sig uint64) (*cursorGlowSprite, bool)) (*cursorGlowSprite, cursorAlphaMask, uint64, bool) {
	if err := loadCursorDarwinAPI(); err != nil {
		return nil, cursorAlphaMask{}, 0, false
	}

	var cached *cursorGlowSprite
	var mask cursorAlphaMask
	var sig uint64
	var ok bool
	withCursorAutoreleasePool(func() {
		cur := objc.Send[objc.ID](cursorDarwinAPI.clsNSCursor, cursorDarwinAPI.selCurrentSystemCursor)
		if cur == 0 {
			return
		}
		cached, mask, sig, ok = extractNSCursorMask(cur, lookup)
	})
	return cached, mask, sig, ok
}

// captureNamedSystemCursorMask reads a named AppKit NSCursor class method
// (e.g. "arrowCursor", "IBeamCursor", "pointingHandCursor") for verification.
func captureNamedSystemCursorMask(selector string) (cursorAlphaMask, bool) {
	if err := loadCursorDarwinAPI(); err != nil {
		return cursorAlphaMask{}, false
	}
	var result cursorAlphaMask
	var ok bool
	withCursorAutoreleasePool(func() {
		sel := objc.RegisterName(selector)
		cur := objc.Send[objc.ID](cursorDarwinAPI.clsNSCursor, sel)
		if cur == 0 && cursorDarwinAPI.nsAppLoad != nil {
			cursorDarwinAPI.nsAppLoad()
			cur = objc.Send[objc.ID](cursorDarwinAPI.clsNSCursor, sel)
		}
		if cur == 0 {
			return
		}
		_, result, _, ok = extractNSCursorMask(cur, nil)
	})
	return result, ok
}

func extractNSCursorMask(cur objc.ID, lookup func(sig uint64) (*cursorGlowSprite, bool)) (*cursorGlowSprite, cursorAlphaMask, uint64, bool) {
	if cur == 0 {
		return nil, cursorAlphaMask{}, 0, false
	}
	img := objc.Send[objc.ID](cur, cursorDarwinAPI.selImage)
	if img == 0 {
		return nil, cursorAlphaMask{}, 0, false
	}
	hotSpot := objc.Send[cursorNSPoint](cur, cursorDarwinAPI.selHotSpot)
	sz := objc.Send[cursorNSSize](img, cursorDarwinAPI.selSize)
	if sz.Width <= 0 || sz.Height <= 0 || math.IsNaN(sz.Width) || math.IsNaN(sz.Height) ||
		math.IsInf(sz.Width, 0) || math.IsInf(sz.Height, 0) {
		return nil, cursorAlphaMask{}, 0, false
	}

	// Rasterize on a 2x Retina grid (clamped to cursorMaxRasterDim).
	scale := cursorCaptureScale
	maxPt := max(sz.Width, sz.Height)
	if maxPt*scale > cursorMaxRasterDim {
		scale = float64(cursorMaxRasterDim) / maxPt
	}
	pixW := max(1, int(math.Ceil(sz.Width*scale)))
	pixH := max(1, int(math.Ceil(sz.Height*scale)))
	scaleX := float64(pixW) / sz.Width
	scaleY := float64(pixH) / sz.Height

	// Ask NSImage for a CGImage suitable for the 2x Retina target rectangle.
	// Note: -[NSImage CGImageForProposedRect:context:hints:] returns an
	// autoreleased/non-owned CGImageRef; never call CGImageRelease on it.
	proposed := cursorNSRect{
		Origin: cursorNSPoint{X: 0, Y: 0},
		Size:   cursorNSSize{Width: float64(pixW), Height: float64(pixH)},
	}
	cgImg := objc.Send[uintptr](
		img,
		cursorDarwinAPI.selCGImageForProposed,
		unsafe.Pointer(&proposed),
		objc.ID(0),
		objc.ID(0),
	)
	if cgImg == 0 {
		cgImg = objc.Send[uintptr](
			img,
			cursorDarwinAPI.selCGImageForProposed,
			uintptr(0),
			objc.ID(0),
			objc.ID(0),
		)
	}

	cs := cursorDarwinAPI.colorSpaceDeviceRGB()
	if cs == 0 {
		return nil, cursorAlphaMask{}, 0, false
	}
	defer cursorDarwinAPI.colorSpaceRelease(cs)

	stride := pixW * 4
	needed := stride * pixH
	pixCount := pixW * pixH

	cursorRasterScratch.mu.Lock()
	defer cursorRasterScratch.mu.Unlock()
	if cap(cursorRasterScratch.rgba) < needed {
		cursorRasterScratch.rgba = make([]byte, needed)
	}
	buf := cursorRasterScratch.rgba[:needed]
	clear(buf)

	ctx := cursorDarwinAPI.bitmapContextCreate(
		unsafe.Pointer(&buf[0]),
		uintptr(pixW),
		uintptr(pixH),
		8,
		uintptr(stride),
		cs,
		cursorCGBitmapInfoRGBA,
	)
	if ctx == 0 {
		return nil, cursorAlphaMask{}, 0, false
	}
	defer cursorDarwinAPI.contextRelease(ctx)

	cursorDarwinAPI.contextSetInterp(ctx, cursorCGInterpolationHigh)

	drew := false
	if cgImg != 0 && cursorDarwinAPI.imageGetWidth(cgImg) > 0 && cursorDarwinAPI.imageGetHeight(cgImg) > 0 {
		dstRect := cursorNSRect{
			Origin: cursorNSPoint{X: 0, Y: 0},
			Size:   cursorNSSize{Width: float64(pixW), Height: float64(pixH)},
		}
		cursorDarwinAPI.contextDrawImage(ctx, dstRect, cgImg)
		drew = true
	} else if cursorDarwinAPI.clsNSGraphicsContext != 0 {
		// Fallback for vector/custom NSImages that don't expose a CGImage directly.
		nsCtx := objc.Send[objc.ID](cursorDarwinAPI.clsNSGraphicsContext, cursorDarwinAPI.selGCWithCGContext, ctx, false)
		if nsCtx != 0 {
			objc.Send[uintptr](cursorDarwinAPI.clsNSGraphicsContext, cursorDarwinAPI.selSaveGraphicsState)
			objc.Send[uintptr](cursorDarwinAPI.clsNSGraphicsContext, cursorDarwinAPI.selSetCurrentContext, nsCtx)
			dstRect := cursorNSRect{
				Origin: cursorNSPoint{X: 0, Y: 0},
				Size:   cursorNSSize{Width: float64(pixW), Height: float64(pixH)},
			}
			objc.Send[uintptr](img, cursorDarwinAPI.selDrawInRect, dstRect)
			objc.Send[uintptr](cursorDarwinAPI.clsNSGraphicsContext, cursorDarwinAPI.selRestoreGraphics)
			drew = true
		}
	}
	runtime.KeepAlive(buf)
	if !drew {
		return nil, cursorAlphaMask{}, 0, false
	}

	if cap(cursorRasterScratch.alpha) < pixCount {
		cursorRasterScratch.alpha = make([]uint8, pixCount)
	}
	scratchAlpha := cursorRasterScratch.alpha[:pixCount]
	nonZero := false
	for i := 0; i < pixCount; i++ {
		a := buf[i*4+3]
		scratchAlpha[i] = a
		if a > 0 {
			nonZero = true
		}
	}
	if !nonZero {
		return nil, cursorAlphaMask{}, 0, false
	}

	sig := cursorMaskSignature(pixW, pixH, sz.Width, sz.Height, hotSpot.X, hotSpot.Y, true, scratchAlpha)
	if lookup != nil {
		if hit, ok := lookup(sig); ok && hit != nil {
			return hit, cursorAlphaMask{}, sig, true
		}
	}

	alphaCopy := make([]uint8, pixCount)
	copy(alphaCopy, scratchAlpha)
	return nil, cursorAlphaMask{
		Width:          pixW,
		Height:         pixH,
		WidthPt:        sz.Width,
		HeightPt:       sz.Height,
		HotSpotX:       hotSpot.X,
		HotSpotY:       hotSpot.Y,
		Scale:          0.5 * (scaleX + scaleY),
		Alpha:          alphaCopy,
		FromSystemIcon: true,
	}, sig, true
}
