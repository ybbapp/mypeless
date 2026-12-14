//go:build darwin

package audio

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
)

var loadAVFoundationForPlayback = sync.OnceValue(func() bool {
	_, err := purego.Dlopen("/System/Library/Frameworks/AVFoundation.framework/AVFoundation", purego.RTLD_LAZY|purego.RTLD_LOCAL)
	return err == nil
})

type nativePlayer struct {
	mu       sync.Mutex
	gen      uint64
	avPlayer objc.ID
	stopCh   chan struct{}
	onEnded  func()
}

func newNativePlayer() *nativePlayer {
	return &nativePlayer{}
}

func (p *nativePlayer) Play(path string, onEnded func()) error {
	trimmed := strings.TrimSpace(path)
	if trimmed == "" {
		return errors.New("empty audio path")
	}
	if _, err := os.Stat(trimmed); err != nil {
		return err
	}
	if !loadAVFoundationForPlayback() {
		return errors.New("AVFoundation framework unavailable")
	}

	p.Stop()

	player, err := createAVAudioPlayer(trimmed)
	if err != nil {
		return err
	}

	var started bool
	withAutoreleasePool(func() {
		_ = objc.Send[bool](player, sel("prepareToPlay"))
		started = objc.Send[bool](player, sel("play"))
	})
	if !started {
		releaseAVAudioPlayer(player)
		return fmt.Errorf("failed to start audio playback for %q", trimmed)
	}

	stopCh := make(chan struct{})
	p.mu.Lock()
	p.gen++
	gen := p.gen
	p.avPlayer = player
	p.stopCh = stopCh
	p.onEnded = onEnded
	p.mu.Unlock()

	go p.watchPlayback(gen, player, stopCh)
	return nil
}

func (p *nativePlayer) Stop() {
	p.mu.Lock()
	player := p.avPlayer
	stopCh := p.stopCh
	onEnded := p.onEnded
	p.avPlayer = 0
	p.stopCh = nil
	p.onEnded = nil
	p.gen++
	p.mu.Unlock()

	if stopCh != nil {
		close(stopCh)
	}
	if player != 0 {
		stopAndReleaseAVAudioPlayer(player)
	}
	if onEnded != nil {
		onEnded()
	}
}

func (p *nativePlayer) watchPlayback(gen uint64, player objc.ID, stopCh <-chan struct{}) {
	ticker := time.NewTicker(80 * time.Millisecond)
	defer ticker.Stop()

	for {
		select {
		case <-stopCh:
			return
		case <-ticker.C:
			p.mu.Lock()
			if p.gen != gen || p.avPlayer != player {
				p.mu.Unlock()
				return
			}
			playing := isAVAudioPlayerPlaying(player)
			if playing {
				p.mu.Unlock()
				continue
			}
			onEnded := p.onEnded
			p.avPlayer = 0
			p.stopCh = nil
			p.onEnded = nil
			p.mu.Unlock()

			releaseAVAudioPlayer(player)
			if onEnded != nil {
				onEnded()
			}
			return
		}
	}
}

func createAVAudioPlayer(path string) (objc.ID, error) {
	var (
		player objc.ID
		errMsg string
	)
	withAutoreleasePool(func() {
		urlCls := objc.GetClass("NSURL")
		playerCls := objc.GetClass("AVAudioPlayer")
		if urlCls == 0 || playerCls == 0 {
			errMsg = "AVAudioPlayer unavailable"
			return
		}
		url := objc.ID(urlCls).Send(sel("fileURLWithPath:"), makeNSString(path))
		if url == 0 {
			errMsg = "invalid audio file URL"
			return
		}
		var nsErr objc.ID
		inst := objc.ID(playerCls).Send(sel("alloc")).
			Send(sel("initWithContentsOfURL:error:"), url, uintptr(unsafe.Pointer(&nsErr)))
		if inst == 0 {
			if nsErr != 0 {
				desc := nsErr.Send(sel("localizedDescription"))
				errMsg = readNSString(desc)
			}
			if errMsg == "" {
				errMsg = "could not open audio file"
			}
			return
		}
		player = inst
	})
	if player == 0 {
		return 0, errors.New(errMsg)
	}
	return player, nil
}

func isAVAudioPlayerPlaying(player objc.ID) bool {
	var playing bool
	withAutoreleasePool(func() {
		playing = objc.Send[bool](player, sel("isPlaying"))
	})
	return playing
}

func stopAndReleaseAVAudioPlayer(player objc.ID) {
	withAutoreleasePool(func() {
		player.Send(sel("stop"))
		player.Send(sel("release"))
	})
}

func releaseAVAudioPlayer(player objc.ID) {
	withAutoreleasePool(func() {
		player.Send(sel("release"))
	})
}

func probeAudioFileDuration(path string) (float64, error) {
	if !loadAVFoundationForPlayback() {
		return 0, errors.New("AVFoundation unavailable")
	}
	player, err := createAVAudioPlayer(path)
	if err != nil {
		return 0, err
	}
	defer releaseAVAudioPlayer(player)

	var duration float64
	withAutoreleasePool(func() {
		duration = objc.Send[float64](player, sel("duration"))
	})
	return duration, nil
}
