//go:build darwin

package audio

import (
	"context"
	"fmt"
	"runtime"
	"sync"
	"time"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/ybbapp/mypeless/internal/domain"
)

const (
	audioFormatLinearPCM     = 0x6c70636d
	extAudioPropClientFormat = 0x63666d74
	pcmFloatPackedFlags      = 1 | 8
	archiveChunkFrames       = 4096
)

type extAudioToolbox struct {
	openFile    func(uintptr, *uintptr) int32
	readFrames  func(uintptr, *uint32, *audioBufferList) int32
	createURL   func(allocator uintptr, buf *byte, bufLen int, isDir bool) uintptr
	release     func(uintptr)
	setProperty func(file uintptr, prop uint32, size uint32, data unsafe.Pointer) int32
	disposeFile func(file uintptr) int32
}

var getExtAudioToolbox = sync.OnceValues(func() (*extAudioToolbox, error) {
	const root = "/System/Library/Frameworks/"
	au, err := purego.Dlopen(root+"AudioToolbox.framework/AudioToolbox", purego.RTLD_LAZY|purego.RTLD_LOCAL)
	if err != nil {
		return nil, err
	}
	cf, err := purego.Dlopen(root+"CoreFoundation.framework/CoreFoundation", purego.RTLD_LAZY|purego.RTLD_LOCAL)
	if err != nil {
		return nil, err
	}
	t := &extAudioToolbox{}
	purego.RegisterLibFunc(&t.openFile, au, "ExtAudioFileOpenURL")
	purego.RegisterLibFunc(&t.readFrames, au, "ExtAudioFileRead")
	purego.RegisterLibFunc(&t.createURL, cf, "CFURLCreateFromFileSystemRepresentation")
	purego.RegisterLibFunc(&t.release, cf, "CFRelease")
	purego.RegisterLibFunc(&t.setProperty, au, "ExtAudioFileSetProperty")
	purego.RegisterLibFunc(&t.disposeFile, au, "ExtAudioFileDispose")
	return t, nil
})

// Existing AAC archives were encoded at 16 kHz mono.
func loadLegacyArchive(ctx context.Context, path string) (domain.AudioBuffer, error) {
	var buf domain.AudioBuffer
	tb, err := getExtAudioToolbox()
	if err != nil {
		return buf, err
	}
	name := []byte(path)
	url := tb.createURL(0, &name[0], len(name), false)
	runtime.KeepAlive(name)
	if url == 0 {
		return buf, fmt.Errorf("open archive URL")
	}
	defer tb.release(url)
	var file uintptr
	if st := tb.openFile(url, &file); st != 0 {
		return buf, audioStatus("open archive", st)
	}
	defer tb.disposeFile(file)
	desc := streamDescription{rate: 16000, id: audioFormatLinearPCM, flags: pcmFloatPackedFlags, bytesPerPacket: 4, framesPerPacket: 1, bytesPerFrame: 4, channels: 1, bitsPerChannel: 32}
	if st := tb.setProperty(file, extAudioPropClientFormat, uint32(unsafe.Sizeof(desc)), unsafe.Pointer(&desc)); st != 0 {
		return buf, audioStatus("decode archive", st)
	}
	buf.Format = domain.AudioFormat{SampleRate: 16000, Channels: 1}
	chunk := make([]float32, archiveChunkFrames)
	for {
		if err := ctx.Err(); err != nil {
			return domain.AudioBuffer{}, err
		}
		frames := uint32(len(chunk))
		list := audioBufferList{count: 1, buffer: audioBuffer{channels: 1, size: frames * 4, data: unsafe.Pointer(&chunk[0])}}
		if st := tb.readFrames(file, &frames, &list); st != 0 {
			return domain.AudioBuffer{}, audioStatus("read archive", st)
		}
		if frames == 0 {
			break
		}
		buf.Samples = append(buf.Samples, chunk[:frames]...)
	}
	buf.Duration = time.Duration(len(buf.Samples)) * time.Second / 16000
	return buf, validateAudioBuffer(buf)
}
