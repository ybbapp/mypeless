package mobileapp

import (
	"sync"
	"time"
)

const defaultStandbyMicTimeout = 15 * time.Minute

type standbyMicState struct {
	mu      sync.Mutex
	timeout time.Duration
	off     bool
	gen     uint64
	stop    func()
}

func (remote *app) ensureStandbyMic() *standbyMicState {
	if remote.standbyMic == nil {
		remote.standbyMic = &standbyMicState{}
	}
	return remote.standbyMic
}

func (remote *app) standbyMicDuration() time.Duration {
	if remote == nil || remote.standbyMic == nil {
		return defaultStandbyMicTimeout
	}
	st := remote.standbyMic
	st.mu.Lock()
	d := st.timeout
	st.mu.Unlock()
	if d > 0 {
		return d
	}
	return defaultStandbyMicTimeout
}

// isStandbyMicOff reports whether this non-controller device has automatically
// released its microphone keep-alive after sitting idle for standbyMicTimeout.
func (remote *app) isStandbyMicOff() bool {
	if remote == nil || remote.standbyMic == nil {
		return false
	}
	st := remote.standbyMic
	st.mu.Lock()
	off := st.off
	st.mu.Unlock()
	return off
}

func (remote *app) isStandbyOff() bool {
	return remote.connected && !remote.reconnecting && !remote.hasControl() && remote.isStandbyMicOff()
}

func (remote *app) isStandbyMicActiveRecording() bool {
	return remote.micLive || remote.pendingStart || remote.starting || remote.caption.Phase == "listening"
}

func (remote *app) scheduleStandbyMicTimer(d time.Duration, gen uint64) func() {
	if remote.after != nil {
		return remote.after(d, func() {
			remote.expireStandbyMic(gen, true)
		})
	}
	win := remote.window
	t := time.AfterFunc(d, func() {
		if win != nil {
			win.Update(func() {
				remote.expireStandbyMic(gen, true)
			})
			return
		}
		remote.expireStandbyMic(gen, false)
	})
	return func() { t.Stop() }
}

func (remote *app) cancelStandbyMic(clearOff bool) bool {
	st := remote.standbyMic
	if st == nil {
		return false
	}
	st.mu.Lock()
	st.gen++
	stop := st.stop
	st.stop = nil
	wasOff := st.off
	if clearOff {
		st.off = false
	}
	st.mu.Unlock()
	if stop != nil {
		stop()
	}
	return clearOff && wasOff
}

func (remote *app) startStandbyMicTimer() {
	d := remote.standbyMicDuration()
	st := remote.ensureStandbyMic()
	st.mu.Lock()
	st.gen++
	gen := st.gen
	prevStop := st.stop
	st.stop = nil
	st.mu.Unlock()
	if prevStop != nil {
		prevStop()
	}
	stop := remote.scheduleStandbyMicTimer(d, gen)
	if stop == nil {
		return
	}
	st.mu.Lock()
	if st.gen == gen && st.stop == nil {
		st.stop = stop
		st.mu.Unlock()
		return
	}
	st.mu.Unlock()
	stop()
}

// syncStandbyMicTimer keeps the 15-minute non-controller standby timer aligned
// with connection and controller role state. Controllers never start a standby
// timer and always clear any prior standby-off state.
func (remote *app) syncStandbyMicTimer() {
	if !remote.connected || remote.reconnecting || remote.hasControl() {
		if remote.cancelStandbyMic(true) {
			remote.syncPower()
		}
		return
	}
	st := remote.ensureStandbyMic()
	st.mu.Lock()
	alreadyRunning := st.stop != nil
	alreadyOff := st.off
	st.mu.Unlock()
	if alreadyOff || alreadyRunning {
		return
	}
	remote.startStandbyMicTimer()
}

// noteVoiceActivity resets the non-controller standby countdown and restores
// microphone keep-alive if it had timed out.
func (remote *app) noteVoiceActivity() {
	if !remote.connected || remote.reconnecting || remote.hasControl() {
		if remote.cancelStandbyMic(true) {
			remote.syncPower()
		}
		return
	}
	st := remote.ensureStandbyMic()
	st.mu.Lock()
	wasOff := st.off
	st.off = false
	st.mu.Unlock()
	remote.startStandbyMicTimer()
	if wasOff {
		remote.syncPower()
		remote.syncMic()
		remote.refresh()
	}
}

func (remote *app) expireStandbyMic(gen uint64, onUIThread bool) {
	st := remote.standbyMic
	if st == nil {
		return
	}
	st.mu.Lock()
	if st.gen != gen {
		st.mu.Unlock()
		return
	}
	st.stop = nil
	st.mu.Unlock()

	if !remote.connected || remote.reconnecting || remote.hasControl() {
		remote.cancelStandbyMic(true)
		return
	}
	if remote.isStandbyMicActiveRecording() {
		remote.startStandbyMicTimer()
		return
	}

	st.mu.Lock()
	if st.gen != gen || st.off {
		st.mu.Unlock()
		return
	}
	st.off = true
	st.mu.Unlock()

	logConn("standby mic timeout: releasing mic keep-alive on non-controller (keeping connection)")
	remote.syncPower()
	if onUIThread {
		remote.syncMic()
		remote.refresh()
	}
}
