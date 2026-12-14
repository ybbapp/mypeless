//go:build darwin

package audio

import (
	"context"
	"fmt"
	"runtime"
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/ybbapp/mypeless/internal/domain"
)

const (
	audioFileM4AType         = 0x6d346166 // 'm4af'
	audioFormatMPEG4AAC      = 0x61616320 // 'aac '
	audioFormatLinearPCM     = 0x6c70636d // 'lpcm'
	audioFileFlagsEraseFile     = 1
	audioFileFlagsDontPageAlign = 2
	extAudioPropAudioFile    = 0x6166696c // 'afil'
	extAudioPropClientFormat = 0x63666d74 // 'cfmt'
	extAudioPropConverter    = 0x61636e76 // 'acnv'
	extAudioPropConvConfig   = 0x61636366 // 'accf'
	audioConvPropBitRate     = 0x62726174 // 'brat'
	audioFilePropReserveDur  = 0x72737276 // 'rsrv'

	pcmFloatPackedFlags = 1 | 8 // kAudioFormatFlagIsFloat | kAudioFormatFlagIsPacked
	archiveChunkFrames  = 4096
)

type extAudioToolbox struct {
	createURL    func(allocator uintptr, buf *byte, bufLen int, isDir bool) uintptr
	release      func(uintptr)
	createFile   func(url uintptr, fileType uint32, desc *streamDescription, layout unsafe.Pointer, flags uint32, out *uintptr) int32
	setProperty  func(file uintptr, prop uint32, size uint32, data unsafe.Pointer) int32
	getProperty  func(file uintptr, prop uint32, size *uint32, data unsafe.Pointer) int32
	setConvProp  func(conv uintptr, prop uint32, size uint32, data unsafe.Pointer) int32
	setFileProp  func(audioFile uintptr, prop uint32, size uint32, data unsafe.Pointer) int32
	writeFrames  func(file uintptr, frames uint32, data *audioBufferList) int32
	disposeFile  func(file uintptr) int32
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
	purego.RegisterLibFunc(&t.createURL, cf, "CFURLCreateFromFileSystemRepresentation")
	purego.RegisterLibFunc(&t.release, cf, "CFRelease")
	purego.RegisterLibFunc(&t.createFile, au, "ExtAudioFileCreateWithURL")
	purego.RegisterLibFunc(&t.setProperty, au, "ExtAudioFileSetProperty")
	purego.RegisterLibFunc(&t.getProperty, au, "ExtAudioFileGetProperty")
	purego.RegisterLibFunc(&t.setConvProp, au, "AudioConverterSetProperty")
	purego.RegisterLibFunc(&t.setFileProp, au, "AudioFileSetProperty")
	purego.RegisterLibFunc(&t.writeFrames, au, "ExtAudioFileWrite")
	purego.RegisterLibFunc(&t.disposeFile, au, "ExtAudioFileDispose")
	return t, nil
})

func archiveExtension() string {
	return ".m4a"
}

func encodeArchiveFile(ctx context.Context, path string, buf domain.AudioBuffer) error {
	tb, err := getExtAudioToolbox()
	if err != nil {
		return fmt.Errorf("load AudioToolbox: %w", err)
	}

	pathBytes := []byte(path)
	if len(pathBytes) == 0 {
		return fmt.Errorf("%w: empty audio output path", domain.ErrInvalidConfig)
	}
	url := tb.createURL(0, &pathBytes[0], len(pathBytes), false)
	runtime.KeepAlive(pathBytes)
	if url == 0 {
		return fmt.Errorf("create CFURL for %q", path)
	}
	defer tb.release(url)

	outDesc := streamDescription{
		rate:     archiveSampleRate,
		id:       audioFormatMPEG4AAC,
		channels: 1,
	}
	var extFile uintptr
	if st := tb.createFile(url, audioFileM4AType, &outDesc, nil, audioFileFlagsEraseFile|audioFileFlagsDontPageAlign, &extFile); st != 0 {
		return audioStatus("create m4a archive", st)
	}

	dispose := func() error {
		if extFile == 0 {
			return nil
		}
		f := extFile
		extFile = 0
		return audioStatus("close m4a archive", tb.disposeFile(f))
	}
	defer func() { _ = dispose() }()

	var audioFile uintptr
	afSize := uint32(unsafe.Sizeof(audioFile))
	if st := tb.getProperty(extFile, extAudioPropAudioFile, &afSize, unsafe.Pointer(&audioFile)); st == 0 && audioFile != 0 {
		reserve := float64(0)
		_ = tb.setFileProp(audioFile, audioFilePropReserveDur, uint32(unsafe.Sizeof(reserve)), unsafe.Pointer(&reserve))
	}

	channels := uint32(buf.Format.Channels)
	clientDesc := streamDescription{
		rate:            float64(buf.Format.SampleRate),
		id:              audioFormatLinearPCM,
		flags:           pcmFloatPackedFlags,
		bytesPerPacket:  4 * channels,
		framesPerPacket: 1,
		bytesPerFrame:   4 * channels,
		channels:        channels,
		bitsPerChannel:  32,
	}
	if st := tb.setProperty(extFile, extAudioPropClientFormat, uint32(unsafe.Sizeof(clientDesc)), unsafe.Pointer(&clientDesc)); st != 0 {
		return audioStatus("configure archive client format", st)
	}

	// Tune AAC bitrate for compact speech archiving (best effort).
	var conv uintptr
	convSize := uint32(unsafe.Sizeof(conv))
	if st := tb.getProperty(extFile, extAudioPropConverter, &convSize, unsafe.Pointer(&conv)); st == 0 && conv != 0 {
		bitRate := uint32(archiveBitRate)
		if tb.setConvProp(conv, audioConvPropBitRate, uint32(unsafe.Sizeof(bitRate)), unsafe.Pointer(&bitRate)) == 0 {
			var nilCfg uintptr
			_ = tb.setProperty(extFile, extAudioPropConvConfig, uint32(unsafe.Sizeof(nilCfg)), unsafe.Pointer(&nilCfg))
		}
	}

	totalFrames := len(buf.Samples) / buf.Format.Channels
	for offset := 0; offset < totalFrames; offset += archiveChunkFrames {
		if err := ctx.Err(); err != nil {
			return err
		}
		frames := min(archiveChunkFrames, totalFrames-offset)
		chunk := buf.Samples[offset*buf.Format.Channels : (offset+frames)*buf.Format.Channels]
		abl := audioBufferList{
			count: 1,
			buffer: audioBuffer{
				channels: channels,
				size:     uint32(len(chunk) * 4),
				data:     unsafe.Pointer(&chunk[0]),
			},
		}
		st := tb.writeFrames(extFile, uint32(frames), &abl)
		runtime.KeepAlive(chunk)
		if st != 0 {
			return audioStatus("write m4a frames", st)
		}
	}

	return dispose()
}
