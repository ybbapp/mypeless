//go:build !darwin

package audio

import "errors"

type nativePlayer struct{}

func newNativePlayer() *nativePlayer {
	return &nativePlayer{}
}

func (p *nativePlayer) Play(string, func()) error {
	return errors.New("audio playback is only supported on macOS")
}

func (p *nativePlayer) Stop() {}
