//go:build darwin

package screen

import (
	"context"
	"errors"
	"image"
	"image/draw"
	"runtime"
	"strings"
	"sync"
	"unsafe"

	"github.com/ebitengine/purego/objc"
)

const vnRequestTextRecognitionLevelFast = 1

var loadVision = sync.OnceValue(func() error {
	if err := loadRectCapture(); err != nil {
		return err
	}
	if _, err := framework("Foundation"); err != nil {
		return err
	}
	if _, err := framework("Vision"); err != nil {
		return err
	}
	return nil
})

func imageToRGBA(img image.Image) *image.RGBA {
	if rgba, ok := img.(*image.RGBA); ok {
		return rgba
	}
	b := img.Bounds()
	dst := image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	draw.Draw(dst, dst.Bounds(), img, b.Min, draw.Src)
	return dst
}

func cgImageFromRGBA(rgba *image.RGBA) (uintptr, error) {
	if rgba == nil || rgba.Bounds().Dx() <= 0 || rgba.Bounds().Dy() <= 0 {
		return 0, ErrCaptureUnavailable
	}
	if err := loadRectCapture(); err != nil {
		return 0, err
	}
	cs := rectCaptureAPI.colorSpaceDeviceRGB()
	if cs == 0 {
		return 0, ErrCaptureUnavailable
	}
	defer rectCaptureAPI.colorSpaceRelease(cs)

	w := rgba.Bounds().Dx()
	h := rgba.Bounds().Dy()
	ctx := rectCaptureAPI.bitmapContextCreate(
		unsafe.Pointer(&rgba.Pix[0]),
		uintptr(w), uintptr(h),
		8, uintptr(rgba.Stride),
		cs, cgBitmapInfoRGBA,
	)
	if ctx == 0 {
		return 0, ErrCaptureUnavailable
	}
	defer rectCaptureAPI.contextRelease(ctx)
	cgImg := rectCaptureAPI.bitmapContextCreateImg(ctx)
	runtime.KeepAlive(rgba.Pix)
	if cgImg == 0 {
		return 0, ErrCaptureUnavailable
	}
	return cgImg, nil
}

// RecognizeTextFromImage runs Apple Vision fast text recognition (zh-Hans, en-US)
// on an in-memory image and returns cleaned, deduplicated text capped to maxRunes.
func RecognizeTextFromImage(ctx context.Context, img image.Image, maxRunes int) (string, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return "", err
		}
	}
	if img == nil {
		return "", errors.New("screen: nil image for OCR")
	}
	if maxRunes <= 0 {
		maxRunes = 500
	}
	if err := loadVision(); err != nil {
		return "", err
	}
	rgba := imageToRGBA(img)
	cgImg, err := cgImageFromRGBA(rgba)
	if err != nil {
		return "", err
	}
	defer rectCaptureAPI.imageRelease(cgImg)

	done := autoreleasePool()
	defer done()

	reqClass := class("VNRecognizeTextRequest")
	handlerClass := class("VNImageRequestHandler")
	nsArrayClass := class("NSArray")
	nsDictClass := class("NSDictionary")
	if reqClass == 0 || handlerClass == 0 || nsArrayClass == 0 || nsDictClass == 0 {
		return "", errors.New("screen: Vision classes unavailable")
	}

	req := send[objc.ID](send[objc.ID](reqClass, "alloc"), "init")
	if req == 0 {
		return "", errors.New("screen: failed to create VNRecognizeTextRequest")
	}
	defer send[objc.ID](req, "release")

	send[uintptr](req, "setRecognitionLevel:", uintptr(vnRequestTextRecognitionLevelFast))
	send[uintptr](req, "setUsesLanguageCorrection:", false)

	langZH := nsString("zh-Hans")
	langEN := nsString("en-US")
	langs := [2]objc.ID{langZH, langEN}
	langArr := send[objc.ID](nsArrayClass, "arrayWithObjects:count:", uintptr(unsafe.Pointer(&langs[0])), uintptr(len(langs)))
	send[uintptr](req, "setRecognitionLanguages:", langArr)

	opts := send[objc.ID](nsDictClass, "dictionary")
	handler := send[objc.ID](send[objc.ID](handlerClass, "alloc"), "initWithCGImage:options:", cgImg, opts)
	if handler == 0 {
		return "", errors.New("screen: failed to create VNImageRequestHandler")
	}
	defer send[objc.ID](handler, "release")

	reqArr := send[objc.ID](nsArrayClass, "arrayWithObject:", req)
	var nsErr objc.ID
	ok := send[bool](handler, "performRequests:error:", reqArr, uintptr(unsafe.Pointer(&nsErr)))
	if !ok {
		return "", errors.New("screen: Vision OCR request failed")
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return "", err
		}
	}

	results := send[objc.ID](req, "results")
	if results == 0 {
		return "", nil
	}
	count := int(send[uintptr](results, "count"))
	if count == 0 {
		return "", nil
	}
	var lines []string
	for i := 0; i < count; i++ {
		obs := send[objc.ID](results, "objectAtIndex:", uintptr(i))
		if obs == 0 {
			continue
		}
		cands := send[objc.ID](obs, "topCandidates:", uintptr(1))
		if cands == 0 || send[uintptr](cands, "count") == 0 {
			continue
		}
		top := send[objc.ID](cands, "objectAtIndex:", uintptr(0))
		if top == 0 {
			continue
		}
		strObj := send[objc.ID](top, "string")
		if strObj == 0 {
			continue
		}
		if s := goString(strObj); s != "" {
			lines = append(lines, s)
		}
	}
	return CleanOCRText(strings.Join(lines, "\n"), maxRunes), nil
}

// RecognizeScreenContext captures a region around the cursor and runs fast
// Vision OCR, skipping secure/password fields immediately.
func RecognizeScreenContext(ctx context.Context, focusedRole string, maxRunes int) (string, error) {
	if IsSecureOCRField(focusedRole) {
		return "", nil
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return "", err
		}
	}
	pt, ok := CursorLocation()
	if !ok {
		return "", ErrCaptureUnavailable
	}
	bounds := DisplayBoundsAt(pt)
	target := Rect{X: pt.X - 480, Y: pt.Y - 300, Width: 960, Height: 600}
	if bounds.Width > 0 && bounds.Height > 0 {
		target = ClampRect(target, bounds)
	}
	rgba, err := CaptureRectImage(target)
	if err != nil {
		return "", err
	}
	return RecognizeTextFromImage(ctx, rgba, maxRunes)
}

func goString(nsStr objc.ID) string {
	if nsStr == 0 {
		return ""
	}
	ptr := send[*byte](nsStr, "UTF8String")
	if ptr == nil {
		return ""
	}
	n := send[uintptr](nsStr, "lengthOfBytesUsingEncoding:", uintptr(4)) // NSUTF8StringEncoding = 4
	if n == 0 {
		return ""
	}
	return string(unsafe.Slice(ptr, int(n)))
}
