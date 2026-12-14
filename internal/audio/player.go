package audio

// Player plays archived history audio files one at a time.
type Player struct {
	impl *nativePlayer
}

// NewPlayer creates a native audio file player.
func NewPlayer() *Player {
	return &Player{impl: newNativePlayer()}
}

// Play stops any current playback and plays the audio file at path.
// onEnded is invoked asynchronously if playback finishes naturally.
func (p *Player) Play(path string, onEnded func()) error {
	if p == nil || p.impl == nil {
		return nil
	}
	return p.impl.Play(path, onEnded)
}

// Stop stops any active playback.
func (p *Player) Stop() {
	if p == nil || p.impl == nil {
		return
	}
	p.impl.Stop()
}
