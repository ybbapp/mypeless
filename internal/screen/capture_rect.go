package screen

import (
	"bytes"
	"errors"
	"image"
	"image/jpeg"
	"math"
)

const (
	MaxCaptureLongEdge        = 1024
	DefaultCaptureJPEGQuality = 80
)

var (
	ErrCaptureUnavailable       = errors.New("screen capture unavailable")
	ErrScreenPermissionRequired = errors.New("screen capture permission required")
)

// EncodeImageJPEG downscales img so its longest edge is at most maxLongEdge
// (preserving aspect ratio) and encodes it as an in-memory JPEG.
func EncodeImageJPEG(img image.Image, maxLongEdge, quality int) ([]byte, int, int, error) {
	if img == nil {
		return nil, 0, 0, ErrCaptureUnavailable
	}
	b := img.Bounds()
	srcW, srcH := b.Dx(), b.Dy()
	if srcW <= 0 || srcH <= 0 {
		return nil, 0, 0, ErrCaptureUnavailable
	}
	if quality <= 0 || quality > 100 {
		quality = DefaultCaptureJPEGQuality
	}
	outImg := img
	outW, outH := srcW, srcH
	if maxLongEdge > 0 && (srcW > maxLongEdge || srcH > maxLongEdge) {
		scale := float64(maxLongEdge) / float64(max(srcW, srcH))
		outW = max(1, int(math.Round(float64(srcW)*scale)))
		outH = max(1, int(math.Round(float64(srcH)*scale)))
		outImg = downscaleBilinear(img, outW, outH)
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, outImg, &jpeg.Options{Quality: quality}); err != nil {
		return nil, 0, 0, err
	}
	return buf.Bytes(), outW, outH, nil
}

func downscaleBilinear(src image.Image, dstW, dstH int) *image.RGBA {
	sb := src.Bounds()
	srcW, srcH := sb.Dx(), sb.Dy()
	dst := image.NewRGBA(image.Rect(0, 0, dstW, dstH))
	rgba, isRGBA := src.(*image.RGBA)
	for y := 0; y < dstH; y++ {
		sy := (float64(y)+0.5)*float64(srcH)/float64(dstH) - 0.5
		if sy < 0 {
			sy = 0
		}
		y0 := int(sy)
		y1 := min(y0+1, srcH-1)
		fy := sy - float64(y0)
		for x := 0; x < dstW; x++ {
			sx := (float64(x)+0.5)*float64(srcW)/float64(dstW) - 0.5
			if sx < 0 {
				sx = 0
			}
			x0 := int(sx)
			x1 := min(x0+1, srcW-1)
			fx := sx - float64(x0)

			var r00, g00, b00, a00 float64
			var r10, g10, b10, a10 float64
			var r01, g01, b01, a01 float64
			var r11, g11, b11, a11 float64

			if isRGBA {
				o00 := rgba.PixOffset(sb.Min.X+x0, sb.Min.Y+y0)
				o10 := rgba.PixOffset(sb.Min.X+x1, sb.Min.Y+y0)
				o01 := rgba.PixOffset(sb.Min.X+x0, sb.Min.Y+y1)
				o11 := rgba.PixOffset(sb.Min.X+x1, sb.Min.Y+y1)
				r00, g00, b00, a00 = float64(rgba.Pix[o00]), float64(rgba.Pix[o00+1]), float64(rgba.Pix[o00+2]), float64(rgba.Pix[o00+3])
				r10, g10, b10, a10 = float64(rgba.Pix[o10]), float64(rgba.Pix[o10+1]), float64(rgba.Pix[o10+2]), float64(rgba.Pix[o10+3])
				r01, g01, b01, a01 = float64(rgba.Pix[o01]), float64(rgba.Pix[o01+1]), float64(rgba.Pix[o01+2]), float64(rgba.Pix[o01+3])
				r11, g11, b11, a11 = float64(rgba.Pix[o11]), float64(rgba.Pix[o11+1]), float64(rgba.Pix[o11+2]), float64(rgba.Pix[o11+3])
			} else {
				cr00, cg00, cb00, ca00 := src.At(sb.Min.X+x0, sb.Min.Y+y0).RGBA()
				cr10, cg10, cb10, ca10 := src.At(sb.Min.X+x1, sb.Min.Y+y0).RGBA()
				cr01, cg01, cb01, ca01 := src.At(sb.Min.X+x0, sb.Min.Y+y1).RGBA()
				cr11, cg11, cb11, ca11 := src.At(sb.Min.X+x1, sb.Min.Y+y1).RGBA()
				r00, g00, b00, a00 = float64(cr00>>8), float64(cg00>>8), float64(cb00>>8), float64(ca00>>8)
				r10, g10, b10, a10 = float64(cr10>>8), float64(cg10>>8), float64(cb10>>8), float64(ca10>>8)
				r01, g01, b01, a01 = float64(cr01>>8), float64(cg01>>8), float64(cb01>>8), float64(ca01>>8)
				r11, g11, b11, a11 = float64(cr11>>8), float64(cg11>>8), float64(cb11>>8), float64(ca11>>8)
			}

			w00 := (1 - fx) * (1 - fy)
			w10 := fx * (1 - fy)
			w01 := (1 - fx) * fy
			w11 := fx * fy
			do := dst.PixOffset(x, y)
			dst.Pix[do] = uint8(r00*w00 + r10*w10 + r01*w01 + r11*w11 + 0.5)
			dst.Pix[do+1] = uint8(g00*w00 + g10*w10 + g01*w01 + g11*w11 + 0.5)
			dst.Pix[do+2] = uint8(b00*w00 + b10*w10 + b01*w01 + b11*w11 + 0.5)
			dst.Pix[do+3] = uint8(a00*w00 + a10*w10 + a01*w01 + a11*w11 + 0.5)
		}
	}
	return dst
}
