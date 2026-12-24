package mobileapp

import "github.com/egoist/mygo/native"

// ScreenTexture decodes an access unit directly into a CVPixelBuffer backed by
// an IOSurface and presents it to the Go texture without a CPU pixel copy.
//mygo:native
type ScreenTexture interface {
	Decode(tex *native.Texture, input *native.Buffer, length int, hevc bool, width, height int) int64
}
