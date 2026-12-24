package screen

import (
	"errors"
	"sync"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
)

const pixelFormatBGRA uint32 = 0x42475241

var ciAPI struct {
	createColorSpace  func() uintptr
	releaseColorSpace func(uintptr)
	createPixel       func(uintptr, int, int, uint32, uintptr, *uintptr) int32
	width, height     func(uintptr) int
	iosurfaceKey      objc.ID
}

var loadCoreImage = sync.OnceValue(func() error {
	if err := loadVideo(); err != nil {
		return err
	}
	if _, err := framework("CoreImage"); err != nil {
		return err
	}
	cg, err := framework("CoreGraphics")
	if err != nil {
		return err
	}
	cv, err := framework("CoreVideo")
	if err != nil {
		return err
	}
	purego.RegisterLibFunc(&ciAPI.createColorSpace, cg, "CGColorSpaceCreateDeviceRGB")
	purego.RegisterLibFunc(&ciAPI.releaseColorSpace, cg, "CGColorSpaceRelease")
	purego.RegisterLibFunc(&ciAPI.createPixel, purego.RTLD_DEFAULT, "CVPixelBufferCreate")
	purego.RegisterLibFunc(&ciAPI.width, purego.RTLD_DEFAULT, "CVPixelBufferGetWidth")
	purego.RegisterLibFunc(&ciAPI.height, purego.RTLD_DEFAULT, "CVPixelBufferGetHeight")
	ciAPI.iosurfaceKey, err = constant(cv, "kCVPixelBufferIOSurfacePropertiesKey")
	return err
})

func nsString(value string) objc.ID {
	return send[objc.ID](class("NSString"), "stringWithUTF8String:", value)
}

func nsNumberFloat(value float64) objc.ID {
	return send[objc.ID](class("NSNumber"), "numberWithDouble:", value)
}

func ciVectorRect(r rect) objc.ID {
	return send[objc.ID](class("CIVector"), "vectorWithX:Y:Z:W:", r.X, r.Y, r.Width, r.Height)
}

func ciColorRGBA(r, g, b, a float64) objc.ID {
	return send[objc.ID](class("CIColor"), "colorWithRed:green:blue:alpha:", r, g, b, a)
}

func ciFilter(name string) objc.ID {
	return send[objc.ID](class("CIFilter"), "filterWithName:", nsString(name))
}

func ciSet(filter objc.ID, key string, value objc.ID) {
	send[objc.ID](filter, "setValue:forKey:", value, nsString(key))
}

func ciOutput(filter objc.ID) objc.ID {
	return send[objc.ID](filter, "outputImage")
}

func ciCrop(img objc.ID, r rect) objc.ID {
	return send[objc.ID](img, "imageByCroppingToRect:", cgRect(r))
}

func ciCompositeOver(top, bottom objc.ID) objc.ID {
	return send[objc.ID](top, "imageByCompositingOverImage:", bottom)
}

func ciTransform(img objc.ID, scaleX, scaleY, translateX, translateY float64) objc.ID {
	tr := send[objc.ID](class("NSAffineTransform"), "transform")
	// NSAffineTransform applies translate then scale -> p' = scale * p + translate.
	send[objc.ID](tr, "translateXBy:yBy:", translateX, translateY)
	send[objc.ID](tr, "scaleXBy:yBy:", scaleX, scaleY)
	f := ciFilter("CIAffineTransform")
	ciSet(f, "inputImage", img)
	ciSet(f, "inputTransform", tr)
	return ciOutput(f)
}

func ciRoundedRect(r rect, radius float64, color objc.ID) objc.ID {
	f := ciFilter("CIRoundedRectangleGenerator")
	ciSet(f, "inputExtent", ciVectorRect(r))
	ciSet(f, "inputRadius", nsNumberFloat(radius))
	ciSet(f, "inputColor", color)
	return ciOutput(f)
}

const lensPoolSize = 4

type lensCompositor struct {
	ctx        objc.ID
	colorSpace uintptr
	outPixels  [lensPoolSize]uintptr
	outNext    int
	outW, outH int
}

func newLensCompositor(outW, outH int) (*lensCompositor, error) {
	if err := loadCoreImage(); err != nil {
		return nil, err
	}
	defer autoreleasePool()()
	ctx := send[objc.ID](class("CIContext"), "context")
	if ctx == 0 {
		return nil, errors.New("screen: CIContext unavailable")
	}
	send[objc.ID](ctx, "retain")
	comp := &lensCompositor{
		ctx:        ctx,
		colorSpace: ciAPI.createColorSpace(),
	}
	if err := comp.resize(outW, outH); err != nil {
		comp.close()
		return nil, err
	}
	return comp, nil
}

func (c *lensCompositor) resize(outW, outH int) error {
	if c.outPixels[0] != 0 && c.outW == outW && c.outH == outH {
		return nil
	}
	for i := range c.outPixels {
		if c.outPixels[i] != 0 {
			vt.release(c.outPixels[i])
			c.outPixels[i] = 0
		}
	}
	emptyDict := send[objc.ID](class("NSDictionary"), "dictionary")
	attrs := send[objc.ID](class("NSDictionary"), "dictionaryWithObject:forKey:", emptyDict, ciAPI.iosurfaceKey)
	for i := range c.outPixels {
		var pixel uintptr
		if code := ciAPI.createPixel(0, outW, outH, pixelFormatBGRA, uintptr(attrs), &pixel); code != 0 || pixel == 0 {
			for j := 0; j < i; j++ {
				vt.release(c.outPixels[j])
				c.outPixels[j] = 0
			}
			return errors.New("screen: failed to allocate lens output buffer")
		}
		c.outPixels[i] = pixel
	}
	c.outNext = 0
	c.outW, c.outH = outW, outH
	return nil
}

func (c *lensCompositor) close() {
	if c == nil {
		return
	}
	for i := range c.outPixels {
		if c.outPixels[i] != 0 {
			vt.release(c.outPixels[i])
			c.outPixels[i] = 0
		}
	}
	if c.colorSpace != 0 {
		ciAPI.releaseColorSpace(c.colorSpace)
		c.colorSpace = 0
	}
	if c.ctx != 0 {
		release(c.ctx)
		c.ctx = 0
	}
}

// Render composites the full desktop as a softly dimmed background with a
// floating shadowed, glass-bordered Retina magnifier lens around the cursor.
// It rotates across a ring of IOSurface buffers so VideoToolbox never encodes
// from a buffer being overwritten by CoreImage.
func (c *lensCompositor) Render(srcPixel uintptr, layout lensLayout) (uintptr, error) {
	if c == nil || c.ctx == 0 || c.outPixels[0] == 0 || srcPixel == 0 || !layout.Active {
		return 0, errors.New("screen: invalid lens render state")
	}
	capW, capH := float64(ciAPI.width(srcPixel)), float64(ciAPI.height(srcPixel))
	outW, outH := float64(c.outW), float64(c.outH)
	if capW <= 0 || capH <= 0 || outW <= 0 || outH <= 0 {
		return 0, errors.New("screen: empty pixel buffer")
	}

	full := send[objc.ID](class("CIImage"), "imageWithCVPixelBuffer:", srcPixel)
	if full == 0 {
		return 0, errors.New("screen: CIImage creation failed")
	}
	frameRect := rect{0, 0, outW, outH}

	// 1. Dimmed full-desktop backdrop so spatial orientation is always clear.
	bg := ciCrop(ciTransform(full, outW/capW, outH/capH, 0, 0), frameRect)
	dimVeil := ciCrop(send[objc.ID](class("CIImage"), "imageWithColor:", ciColorRGBA(0.03, 0.05, 0.09, 0.34)), frameRect)
	composed := ciCompositeOver(dimVeil, bg)

	// Convert top-left coordinates into CoreImage bottom-left coordinates.
	ciDstY := outH - (layout.Dest.Y + layout.Dest.Height)
	dstCI := rect{layout.Dest.X, ciDstY, layout.Dest.Width, layout.Dest.Height}

	// 2. Soft drop shadow underneath the floating magnifier lens.
	shadowOffsetY := max(4.0, layout.ShadowBlur*0.35)
	shadowRect := rect{dstCI.X, dstCI.Y - shadowOffsetY, dstCI.Width, dstCI.Height}
	shadowShape := ciRoundedRect(shadowRect, layout.Radius, ciColorRGBA(0, 0, 0, 0.62))
	blur := ciFilter("CIGaussianBlur")
	ciSet(blur, "inputImage", shadowShape)
	ciSet(blur, "inputRadius", nsNumberFloat(layout.ShadowBlur))
	composed = ciCompositeOver(ciCrop(ciOutput(blur), frameRect), composed)

	// 3. Crisp glass border rim framing the magnified viewport.
	b := layout.Border
	borderRect := rect{dstCI.X - b, dstCI.Y - b, dstCI.Width + 2*b, dstCI.Height + 2*b}
	borderImg := ciCrop(ciRoundedRect(borderRect, layout.Radius+b, ciColorRGBA(0.92, 0.96, 1.0, 0.92)), frameRect)
	composed = ciCompositeOver(borderImg, composed)

	// 4. Razor-sharp magnified patch cropped from Retina capture around cursor.
	ciSrcY := capH - (layout.Source.Y + layout.Source.Height)
	srcCI := rect{layout.Source.X, ciSrcY, layout.Source.Width, layout.Source.Height}
	sx := dstCI.Width / srcCI.Width
	sy := dstCI.Height / srcCI.Height
	tx := dstCI.X - sx*srcCI.X
	ty := dstCI.Y - sy*srcCI.Y
	patch := ciCrop(ciTransform(ciCrop(full, srcCI), sx, sy, tx, ty), dstCI)
	mask := ciRoundedRect(dstCI, layout.Radius, ciColorRGBA(1, 1, 1, 1))

	blend := ciFilter("CIBlendWithAlphaMask")
	ciSet(blend, "inputImage", patch)
	ciSet(blend, "inputBackgroundImage", composed)
	ciSet(blend, "inputMaskImage", mask)
	finalImg := ciCrop(ciOutput(blend), frameRect)

	dstPixel := c.outPixels[c.outNext]
	c.outNext = (c.outNext + 1) % len(c.outPixels)
	send[objc.ID](c.ctx, "render:toCVPixelBuffer:bounds:colorSpace:", finalImg, dstPixel, cgRect(frameRect), c.colorSpace)
	return dstPixel, nil
}
